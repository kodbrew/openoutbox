package sendctl_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"math"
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

var limits = limiter.Config{WarmupStart: 1, WarmupStep: 30 * time.Second, CooldownBase: time.Minute, CooldownMax: 15 * time.Minute}

var settings = sendctl.Settings{SES: true, AccountDaily: 50000, Relay: true, RelayRate: 2, RelayDaily: 5000}

// replicas returns two Shared views of one database (two service replicas), running as the production app role.
func replicas(t *testing.T) (a, b *sendctl.Shared, owner *store.Store, logs *logBuf) {
	t.Helper()
	ownerPool, appPool := testdb.NewApp(t)
	pepper := []byte("test-pepper-test-pepper-test-pep")
	st := store.New(appPool, pepper)
	logs = &logBuf{}
	mk := func() *sendctl.Shared {
		return &sendctl.Shared{Store: st, Limits: limits, CacheFor: time.Nanosecond, LockTimeout: 200 * time.Millisecond,
			Log: slog.New(slog.NewJSONHandler(logs, nil)), Settings: settings}
	}
	return mk(), mk(), store.New(ownerPool, pepper), logs
}

func TestOneThrottleSeenByEveryReplica(t *testing.T) {
	a, b, _, _ := replicas(t)
	ctx := context.Background()
	now := time.Now()
	if _, err := a.Throttle(ctx, now); err != nil {
		t.Fatal(err)
	}
	row, c, err := b.Current(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if c.State != limiter.Paused || b.RateNow(row, c, now) != 0 {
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

// A replica vanishes in the middle of a change, holding the row: the others get it after a moment, not when TCP gives up.
func TestVanishedReplicaLetsGoOfTheRow(t *testing.T) {
	a, b, owner, _ := replicas(t)
	b.LockTimeout = 0 // the service's own
	locked, end := make(chan struct{}), make(chan struct{})
	defer close(end)
	go func() {
		_, _ = owner.UpdateSendControl(context.Background(), time.Second, func(*store.SendControl) error {
			close(locked)
			<-end
			return nil
		})
	}()
	<-locked
	start := time.Now()
	if _, err := b.Throttle(context.Background(), time.Now()); err != nil {
		t.Fatalf("after %s: %v", time.Since(start), err)
	}
	if row := current(t, a); row.State != string(limiter.Paused) {
		t.Fatalf("state %q", row.State)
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
	daily, rate float64
	err         error
}

func (f fakeAccount) GetAccount(context.Context, *sesv2.GetAccountInput, ...func(*sesv2.Options)) (*sesv2.GetAccountOutput, error) {
	if f.err != nil {
		return nil, f.err
	}
	return &sesv2.GetAccountOutput{SendQuota: &types.SendQuota{Max24HourSend: f.daily, MaxSendRate: f.rate}}, nil
}

func current(t *testing.T, s *sendctl.Shared) store.SendControl {
	t.Helper()
	row, _, err := s.Current(context.Background(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return row
}

func TestRefreshAccountReachesEveryReplica(t *testing.T) {
	a, b, _, _ := replicas(t)
	ctx := context.Background()
	if l := settings.Rate(current(t, b)); l.Applied != 1 || l.Source != sendctl.SourceNotRead || !l.ReadAt.IsZero() {
		t.Fatalf("before the first read: %+v", l)
	}
	for _, rate := range []float64{14, 3, 80} { // both directions, without a restart
		if err := a.RefreshAccount(ctx, fakeAccount{daily: 200000, rate: rate}, time.Now()); err != nil {
			t.Fatal(err)
		}
		row := current(t, b)
		if l := settings.Rate(row); l.Applied != rate || l.Source != sendctl.SourceSES || l.ReadAt.IsZero() || !l.FailedAt.IsZero() {
			t.Fatalf("rate %v on the other replica: %+v", rate, l)
		}
		if l := settings.Daily(row); l.Applied != 200000 || l.Queue != 195000 {
			t.Fatalf("daily: %+v", l)
		}
	}
}

func TestRefreshAccountFailures(t *testing.T) {
	a, b, _, logs := replicas(t)
	ctx := context.Background()
	denied := fakeAccount{err: errors.New("AccessDenied")}
	t0 := time.Now()
	// The first read fails, and fails again: still unread, logged once.
	for i := range 3 {
		if err := a.RefreshAccount(ctx, denied, t0.Add(time.Duration(i)*time.Minute)); err == nil {
			t.Fatal("a failed read returned nil")
		}
	}
	if l := settings.Rate(current(t, b)); l.Applied != 1 || l.Source != sendctl.SourceNotRead || l.FailedAt.IsZero() {
		t.Fatalf("after failed first reads: %+v", l)
	}
	if n := strings.Count(logs.String(), `"event":"sender.account_read_failed"`); n != 1 {
		t.Fatalf("%d warnings for three failures in a row", n)
	}
	// A good read, then a failure: the last value stays, with both times.
	if err := a.RefreshAccount(ctx, fakeAccount{daily: 50000, rate: 14}, t0.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := a.RefreshAccount(ctx, denied, t0.Add(20*time.Minute)); err == nil {
		t.Fatal("a failed read returned nil")
	}
	row := current(t, b)
	for name, l := range map[string]sendctl.Limit{"rate": settings.Rate(row), "daily": settings.Daily(row)} {
		if l.Applied != map[string]float64{"rate": 14, "daily": 50000}[name] || l.Source != sendctl.SourceSES ||
			!l.ReadAt.Equal(t0.Add(5*time.Minute).Truncate(time.Microsecond)) || !l.FailedAt.After(l.ReadAt) {
			t.Errorf("%s after a later failure: %+v", name, l)
		}
	}
	if n := strings.Count(logs.String(), `"event":"sender.account_read_failed"`); n != 2 {
		t.Fatalf("%d warnings, want one per state change (2)", n)
	}
}

type hangingAccount struct{}

func (hangingAccount) GetAccount(ctx context.Context, _ *sesv2.GetAccountInput, _ ...func(*sesv2.Options)) (*sesv2.GetAccountOutput, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// A call to SES that never answers is recorded like any other failure.
func TestRefreshAccountThatHangs(t *testing.T) {
	a, b, _, _ := replicas(t)
	a.SESTimeout = 100 * time.Millisecond
	if err := a.RefreshAccount(context.Background(), hangingAccount{}, time.Now()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if l := settings.Rate(current(t, b)); l.FailedAt.IsZero() {
		t.Fatalf("the failure was not stored: %+v", l)
	}
}

// When the result cannot be stored, the log says what is really in force.
func TestRefreshAccountNotStored(t *testing.T) {
	a, _, owner, logs := replicas(t)
	ctx := context.Background()
	if err := a.RefreshAccount(ctx, fakeAccount{daily: 50000, rate: 14}, time.Now()); err != nil {
		t.Fatal(err)
	}
	tx, err := owner.Pool().Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, `SELECT 1 FROM send_control FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	if err := a.RefreshAccount(ctx, fakeAccount{daily: 50000, rate: 20}, time.Now()); err == nil {
		t.Fatal("a value that was not stored is not an error")
	}
	if got := logs.String(); !strings.Contains(got, `"event":"sender.account_read_failed"`) || !strings.Contains(got, `"rate":14,"rate_source":"ses"`) {
		t.Fatalf("log = %s", got)
	}
}

func TestRefreshAccountConfiguredButNeverRead(t *testing.T) {
	a, _, _, logs := replicas(t)
	a.Settings.MaxRate = 12
	for range 2 {
		_ = a.RefreshAccount(context.Background(), fakeAccount{err: errors.New("AccessDenied")}, time.Now())
	}
	if l := a.Settings.Rate(current(t, a)); l.Applied != 12 || l.Source != sendctl.SourceSetting || l.FailedAt.IsZero() {
		t.Fatalf("limit = %+v", l)
	}
	if got := logs.String(); strings.Count(got, "the configured rate is used as it is") != 1 || !strings.Contains(got, `"level":"WARN"`) {
		t.Fatalf("log = %s", got)
	}
}

// The two values are independent: one that is missing does not stop the other.
func TestRefreshAccountIndependentValues(t *testing.T) {
	a, _, _, _ := replicas(t)
	ctx := context.Background()
	// Unlimited daily quota: SES's documented -1. Not a failure.
	if err := a.RefreshAccount(ctx, fakeAccount{daily: -1, rate: 90}, time.Now()); err != nil {
		t.Fatalf("unlimited quota: %v", err)
	}
	row := current(t, a)
	if d := settings.Daily(row); !math.IsInf(d.Applied, 1) || !math.IsInf(d.Queue, 1) || d.Relay != 5000 || d.Source != sendctl.SourceSES {
		t.Fatalf("unlimited quota: %+v", d)
	}
	if l := settings.Rate(row); l.Applied != 90 {
		t.Fatalf("rate next to an unlimited quota: %+v", l)
	}
	if err := a.RefreshAccount(ctx, fakeAccount{rate: 20}, time.Now()); err == nil {
		t.Error("a missing quota was not reported")
	}
	if row = current(t, a); row.AccountMaxRate != 20 || row.AccountMax24h != -1 ||
		!settings.Rate(row).FailedAt.IsZero() || settings.Daily(row).FailedAt.IsZero() {
		t.Errorf("rate without a quota: %+v", row)
	}
	for _, bad := range []float64{0, -1, math.NaN(), math.Inf(1)} {
		if err := a.RefreshAccount(ctx, fakeAccount{daily: 70000, rate: bad}, time.Now()); err == nil {
			t.Errorf("rate %v was not reported", bad)
		}
		if row = current(t, a); row.AccountMaxRate != 20 || row.AccountMax24h != 70000 ||
			settings.Rate(row).FailedAt.IsZero() || !settings.Daily(row).FailedAt.IsZero() {
			t.Errorf("quota without a rate (%v): %+v", bad, row)
		}
	}
}

// A changed account rate keeps the shared pause: the cooldown and the warm-up go on as they were.
func TestRateChangeKeepsTheSharedState(t *testing.T) {
	a, b, _, _ := replicas(t)
	ctx := context.Background()
	t0 := time.Now().Truncate(time.Microsecond)
	set := func(rate float64, at time.Time) {
		t.Helper()
		if err := a.RefreshAccount(ctx, fakeAccount{daily: 50000, rate: rate}, at); err != nil {
			t.Fatal(err)
		}
	}
	set(14, t0)
	paused, err := a.Throttle(ctx, t0)
	if err != nil {
		t.Fatal(err)
	}
	for i, rate := range []float64{2, 100} {
		at := t0.Add(time.Duration(i+1) * 10 * time.Second)
		set(rate, at)
		if _, c, err := b.Current(ctx, at); err != nil || c.State != limiter.Paused || !c.ResumeAt.Equal(paused.ResumeAt) || c.Cooldown != paused.Cooldown {
			t.Fatalf("rate %v during the cooldown: %+v, %v", rate, c, err)
		}
	}
	warm := paused.ResumeAt.Add(65 * time.Second) // 4/s
	for _, tc := range []struct{ ses, want float64 }{{100, 4}, {3, 3}, {100, 4}} {
		warm = warm.Add(2 * time.Second) // past the other replica's cache
		set(tc.ses, warm)
		row, c, err := b.Current(ctx, warm)
		if err != nil {
			t.Fatal(err)
		}
		if got := b.RateNow(row, c, warm); got != tc.want {
			t.Fatalf("SES rate %v during the warm-up: sending at %v, want %v", tc.ses, got, tc.want)
		}
	}
	if _, err := a.Pause(ctx, warm, "operator", "test"); err != nil {
		t.Fatal(err)
	}
	warm = warm.Add(2 * time.Second)
	set(5, warm)
	if _, c, _ := b.Current(ctx, warm); c.State != limiter.Manual {
		t.Fatalf("a rate change ended a manual pause: %+v", c)
	}
}

// A manual value reaches the other replica at runtime, a change made on an outdated view is refused, and going back to
// automatic brings the account's value back. The sending state does not move.
func TestSetManual(t *testing.T) {
	a, b, _, _ := replicas(t)
	ctx := context.Background()
	now := time.Now()
	if err := a.RefreshAccount(ctx, fakeAccount{daily: 50000, rate: 14}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Throttle(ctx, now); err != nil {
		t.Fatal(err)
	}
	rev := func() *int64 { r := current(t, a).LimitsRevision; return &r }
	v := func(f float64) *float64 { return &f }
	seen := rev()
	if _, _, err := a.SetManual(ctx, now, sendctl.LimitRate, v(5), seen); err != nil {
		t.Fatal(err)
	}
	row, c, err := b.Current(ctx, now)
	if err != nil || settings.Rate(row).Applied != 5 || settings.Daily(row).Applied != 50000 || c.State != limiter.Paused {
		t.Fatalf("the other replica: %+v %+v %v", row, c, err)
	}
	// A second admin saves on the same view: nothing is written, not even for the other limit.
	if _, _, err := b.SetManual(ctx, now, sendctl.LimitDaily, v(1000), seen); !errors.Is(err, sendctl.ErrLimitsChanged) {
		t.Fatalf("an outdated change: %v", err)
	}
	if row = current(t, b); row.ManualDaily != 0 || row.ManualRate != 5 {
		t.Fatalf("after the refused change: %+v", row)
	}
	if _, _, err := b.SetManual(ctx, now, sendctl.LimitDaily, v(1000), rev()); err != nil {
		t.Fatal(err)
	}
	// SES goes below the manual rate, and back.
	for _, tc := range []struct{ ses, want float64 }{{3, 3}, {14, 5}} {
		if err := a.RefreshAccount(ctx, fakeAccount{daily: 50000, rate: tc.ses}, now); err != nil {
			t.Fatal(err)
		}
		if l := settings.Rate(current(t, b)); l.Applied != tc.want || l.Manual != 5 {
			t.Fatalf("SES at %v: %+v", tc.ses, l)
		}
	}
	before, after, err := a.SetManual(ctx, now, sendctl.LimitRate, nil, rev())
	if err != nil || before.ManualRate != 5 || after.ManualRate != 0 {
		t.Fatalf("back to automatic: %+v %+v %v", before, after, err)
	}
	if row = current(t, b); settings.Rate(row).Applied != 14 || settings.Rate(row).Source != sendctl.SourceSES || settings.Daily(row).Applied != 1000 {
		t.Fatalf("automatic again: %+v", row)
	}
	if _, _, err := a.SetManual(ctx, now, sendctl.LimitRate, v(math.NaN()), nil); !errors.Is(err, sendctl.ErrLimitValue) {
		t.Fatalf("NaN: %v", err)
	}
}

// Two admins save at the same time on the same view: exactly one wins.
func TestSetManualAtOnce(t *testing.T) {
	a, b, _, _ := replicas(t)
	rev := current(t, a).LimitsRevision
	errs := make(chan error, 2)
	for i, s := range []*sendctl.Shared{a, b} {
		go func() {
			v := float64(i + 2)
			s.LockTimeout = 5 * time.Second
			_, _, err := s.SetManual(context.Background(), time.Now(), sendctl.LimitRate, &v, &rev)
			errs <- err
		}()
	}
	e1, e2 := <-errs, <-errs
	if (e1 == nil) == (e2 == nil) || !errors.Is(errors.Join(e1, e2), sendctl.ErrLimitsChanged) {
		t.Fatalf("errors %v, %v: want one winner", e1, e2)
	}
}
