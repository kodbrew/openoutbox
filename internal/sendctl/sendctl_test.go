package sendctl_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/sesv2"
	"github.com/aws/aws-sdk-go-v2/service/sesv2/types"

	"github.com/kodbrew/openoutbox/internal/limiter"
	"github.com/kodbrew/openoutbox/internal/sendctl"
	"github.com/kodbrew/openoutbox/internal/store"
	"github.com/kodbrew/openoutbox/internal/testdb"
)

type logBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuf) Write(p []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.b.Write(p) }
func (l *logBuf) String() string              { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

var limits = limiter.Config{MaxRate: 12, WarmupStart: 1, WarmupStep: 30 * time.Second, CooldownBase: time.Minute, CooldownMax: 15 * time.Minute}

// replicas returns two Shared views of one database (two service replicas), running as the production app role.
func replicas(t *testing.T) (a, b *sendctl.Shared, owner *store.Store, logs *logBuf) {
	t.Helper()
	ownerPool, appPool := testdb.NewApp(t)
	pepper := []byte("test-pepper-test-pepper-test-pep")
	st := store.New(appPool, pepper)
	logs = &logBuf{}
	mk := func() *sendctl.Shared {
		return &sendctl.Shared{Store: st, Limits: limits, CacheFor: time.Nanosecond, LockTimeout: 200 * time.Millisecond,
			Log: slog.New(slog.NewJSONHandler(logs, nil)), Shares: sendctl.Shares{Margin: 0.03, RelayDaily: 5000, FallbackAccount: 50000}}
	}
	return mk(), mk(), store.New(ownerPool, pepper), logs
}

func TestShares(t *testing.T) {
	s := sendctl.Shares{Margin: 0.03, RelayDaily: 5000, FallbackAccount: 50000}
	if got := s.App(store.SendControl{}); got != 43500 { // 50000 × 0.97 − 5000
		t.Errorf("app share before the first read = %d", got)
	}
	if got := s.App(store.SendControl{AccountMax24h: 200000}); got != 189000 {
		t.Errorf("app share at 200k = %d", got)
	}
	if got := s.App(store.SendControl{AccountMax24h: 200}); got != 0 {
		t.Errorf("app share below the relay's = %d, want 0", got)
	}
}

func TestOneThrottleSeenByEveryReplica(t *testing.T) {
	a, b, _, _ := replicas(t)
	ctx := context.Background()
	now := time.Now()
	if _, err := a.Throttle(ctx, now); err != nil {
		t.Fatal(err)
	}
	_, c, err := b.Current(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if c.State != limiter.Paused || b.RateFactor(c, now) != 0 {
		t.Fatalf("replica b sees %+v", c)
	}
	// A throttle on b while paused doubles the shared cooldown.
	if c, err = b.Throttle(ctx, now.Add(time.Second)); err != nil || c.Cooldown != 2*time.Minute {
		t.Fatalf("second throttle: %+v, %v", c, err)
	}
}

func TestManualPauseNeedsWhoAndWhy(t *testing.T) {
	a, b, _, logs := replicas(t)
	ctx := context.Background()
	now := time.Now()
	if _, err := a.Pause(ctx, now, "", "maintenance"); err == nil {
		t.Fatal("pause without who")
	}
	if _, err := a.Pause(ctx, now, "operator", ""); err == nil {
		t.Fatal("pause without why")
	}
	if _, err := a.Pause(ctx, now, "operator", "SES review"); err != nil {
		t.Fatal(err)
	}
	row, c, err := b.Current(ctx, now)
	if err != nil || c.State != limiter.Manual || row.ManualBy != "operator" || row.ManualReason != "SES review" {
		t.Fatalf("after pause: %+v %+v %v", row, c, err)
	}
	if _, err := b.Resume(ctx, now.Add(time.Minute), "operator", "review done"); err != nil {
		t.Fatal(err)
	}
	if _, c, _ = a.Current(ctx, now.Add(time.Minute)); c.State != limiter.Warmup {
		t.Fatalf("after resume: %s", c.State)
	}
	for _, ev := range []string{`"event":"sender.manual_pause"`, `"by":"operator"`, `"event":"sender.manual_resume"`, `"reason":"review done"`} {
		if !strings.Contains(logs.String(), ev) {
			t.Errorf("audit line missing %s", ev)
		}
	}
}

func TestLockWaitIsBoundedAndFailsClosed(t *testing.T) {
	a, _, owner, _ := replicas(t)
	ctx := context.Background()
	// Another session holds the row lock (a stuck replica).
	tx, err := owner.Pool().Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, `SELECT 1 FROM send_control WHERE id = 1 FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err = a.Throttle(ctx, time.Now())
	if !errors.Is(err, sendctl.ErrUnreadable) {
		t.Fatalf("throttle under a held lock = %v, want ErrUnreadable", err)
	}
	if waited := time.Since(start); waited > 2*time.Second {
		t.Fatalf("waited %s for the lock (lock_timeout 200ms)", waited)
	}
	// Reading does not wait for the lock.
	start = time.Now()
	if _, _, err := a.Current(ctx, time.Now()); err != nil || time.Since(start) > time.Second {
		t.Fatalf("read under a held lock: %v after %s", err, time.Since(start))
	}
}

func TestUnreadableRowIsAnError(t *testing.T) {
	a, _, owner, _ := replicas(t)
	ctx := context.Background()
	if _, err := owner.Pool().Exec(ctx, `ALTER TABLE send_control RENAME TO send_control_gone`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.Current(ctx, time.Now()); !errors.Is(err, sendctl.ErrUnreadable) {
		t.Fatalf("Current = %v, want ErrUnreadable", err)
	}
}

type fakeAccount struct {
	max float64
	err error
}

func (f fakeAccount) GetAccount(context.Context, *sesv2.GetAccountInput, ...func(*sesv2.Options)) (*sesv2.GetAccountOutput, error) {
	if f.err != nil {
		return nil, f.err
	}
	return &sesv2.GetAccountOutput{SendQuota: &types.SendQuota{Max24HourSend: f.max}}, nil
}

func TestRefreshAccount(t *testing.T) {
	a, b, _, logs := replicas(t)
	ctx := context.Background()
	if err := a.RefreshAccount(ctx, fakeAccount{max: 200000}, time.Now()); err != nil {
		t.Fatal(err)
	}
	row, _, err := b.Current(ctx, time.Now())
	if err != nil || row.AccountMax24h != 200000 || b.Shares.App(row) != 189000 {
		t.Fatalf("after read: %+v %v", row, err)
	}
	// A failed read keeps the last value and says so.
	if err := a.RefreshAccount(ctx, fakeAccount{err: errors.New("AccessDenied")}, time.Now()); err == nil {
		t.Fatal("failed read returned nil")
	}
	if err := a.RefreshAccount(ctx, fakeAccount{max: 0}, time.Now()); err == nil {
		t.Fatal("a zero quota was accepted")
	}
	if row, _, _ = b.Current(ctx, time.Now()); row.AccountMax24h != 200000 {
		t.Fatalf("value after failed reads = %v", row.AccountMax24h)
	}
	if !strings.Contains(logs.String(), `"event":"sender.account_read_failed"`) {
		t.Error("no sender.account_read_failed line")
	}
}
