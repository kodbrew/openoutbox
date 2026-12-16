package retention_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/kodbrew/openoutbox/internal/retention"
	"github.com/kodbrew/openoutbox/internal/store"
)

type fakeStore struct {
	dry   bool
	w     store.RetentionWindows
	calls int
	err   error
}

func (f *fakeStore) RetentionWith(_ context.Context, _ time.Time, w store.RetentionWindows, dryRun bool) (store.RetentionCounts, error) {
	f.dry, f.w = dryRun, w
	f.calls++
	return store.RetentionCounts{ContentPurged: 3, AddressesReduced: 2, MessagesDeleted: 1}, f.err
}

func lines(t *testing.T, b *bytes.Buffer) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, l := range bytes.Split(bytes.TrimSpace(b.Bytes()), []byte("\n")) {
		if len(l) == 0 {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal(l, &m); err != nil {
			t.Fatal(err)
		}
		out = append(out, m)
	}
	return out
}

func TestParseMode(t *testing.T) {
	for in, want := range map[string]retention.Mode{"": retention.DryRun, "dry-run": retention.DryRun, "on": retention.On, "off": retention.Off} {
		if got, err := retention.ParseMode(in); err != nil || got != want {
			t.Errorf("ParseMode(%q) = %q, %v", in, got, err)
		}
	}
	if _, err := retention.ParseMode("yes"); err == nil {
		t.Error("ParseMode(yes) accepted")
	}
}

func TestRunOnceLogsOneSummaryLine(t *testing.T) {
	for _, mode := range []retention.Mode{retention.DryRun, retention.On} {
		var buf bytes.Buffer
		fs := &fakeStore{}
		j := &retention.Job{Store: fs, Log: slog.New(slog.NewJSONHandler(&buf, nil)), Mode: mode}
		if err := j.RunOnce(context.Background()); err != nil {
			t.Fatal(err)
		}
		if fs.dry != (mode == retention.DryRun) {
			t.Errorf("%s: dryRun = %v", mode, fs.dry)
		}
		ls := lines(t, &buf)
		if len(ls) != 1 || ls[0]["event"] != "retention.run" || ls[0]["mode"] != string(mode) ||
			ls[0]["content_purged"] != float64(3) || ls[0]["addresses_reduced"] != float64(2) || ls[0]["messages_deleted"] != float64(1) {
			t.Errorf("%s: lines = %v", mode, ls)
		}
	}
}

func TestRunOnceLogsError(t *testing.T) {
	var buf bytes.Buffer
	j := &retention.Job{Store: &fakeStore{err: errors.New("db down")}, Log: slog.New(slog.NewJSONHandler(&buf, nil)), Mode: retention.On}
	if err := j.RunOnce(context.Background()); err == nil {
		t.Fatal("no error")
	}
	if ls := lines(t, &buf); len(ls) != 1 || ls[0]["event"] != "retention.error" {
		t.Errorf("lines = %v", ls)
	}
}

func TestRunOnceReadsSettingsEveryRun(t *testing.T) {
	var buf bytes.Buffer
	fs := &fakeStore{}
	cfg := retention.Config{Mode: retention.On, ContentDays: 3, HashDays: 10, RowsDays: 100, SuppressionDays: 400}
	j := &retention.Job{Store: fs, Log: slog.New(slog.NewJSONHandler(&buf, nil)),
		Settings: func(context.Context) (retention.Config, error) { return cfg, nil }}
	if err := j.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if fs.dry || fs.w.Content != 3*24*time.Hour || fs.w.Address != 10*24*time.Hour || fs.w.Message != 100*24*time.Hour ||
		fs.w.Suppression != 400*24*time.Hour {
		t.Fatalf("windows = %+v, dry %v", fs.w, fs.dry)
	}
	// A change between runs applies at the next run; off skips it.
	cfg.Mode = retention.Off
	if err := j.RunOnce(context.Background()); err != nil || fs.calls != 1 {
		t.Fatalf("off: calls %d, %v", fs.calls, err)
	}
	cfg.Mode, cfg.ContentDays = retention.DryRun, 5
	if err := j.RunOnce(context.Background()); err != nil || !fs.dry || fs.w.Content != 5*24*time.Hour {
		t.Fatalf("dry-run: %+v, %v", fs.w, err)
	}
}

func TestSettingBounds(t *testing.T) {
	for _, c := range []struct {
		key, value string
		ok         bool
	}{
		{retention.KeyMode, "on", true}, {retention.KeyMode, "dry-run", true}, {retention.KeyMode, "", false},
		{retention.KeyMode, "yes", false},
		{retention.KeyContentDays, "1", true}, {retention.KeyContentDays, "30", true},
		{retention.KeyContentDays, "0", false}, {retention.KeyContentDays, "31", false}, {retention.KeyContentDays, "7.5", false},
		{retention.KeyHashDays, "90", true}, {retention.KeyHashDays, "91", false},
		{retention.KeyRowsDays, "730", true}, {retention.KeyRowsDays, "731", false}, {retention.KeyRowsDays, "29", false},
		{retention.KeySuppressionDays, "365", true}, {retention.KeySuppressionDays, "364", false},
		{"retention.other", "1", false},
	} {
		if _, err := retention.Validate(c.key, c.value); (err == nil) != c.ok {
			t.Errorf("Validate(%s, %q) = %v, want ok %v", c.key, c.value, err, c.ok)
		}
	}
}

func TestEffectivePrefersStored(t *testing.T) {
	t.Setenv("OPENOUTBOX_RETENTION", "on")
	t.Setenv("OPENOUTBOX_RETENTION_HASH_DAYS", "20")
	envCfg, err := retention.FromEnv()
	if err != nil || envCfg.Mode != retention.On || envCfg.HashDays != 20 || envCfg.ContentDays != 7 {
		t.Fatalf("FromEnv = %+v, %v", envCfg, err)
	}
	stored := map[string]store.Setting{
		retention.KeyContentDays: {Value: "3"},
		retention.KeyRowsDays:    {Value: "9999"}, // no longer valid: ignored
	}
	c, src := retention.Effective(stored, envCfg)
	if c.ContentDays != 3 || src[retention.KeyContentDays] != retention.SourceDB || c.HashDays != 20 ||
		src[retention.KeyHashDays] != retention.SourceEnv || c.RowsDays != 396 || src[retention.KeyRowsDays] != retention.SourceEnv {
		t.Fatalf("Effective = %+v %v", c, src)
	}
	t.Setenv("OPENOUTBOX_RETENTION_CONTENT_DAYS", "45")
	if _, err := retention.FromEnv(); err == nil {
		t.Fatal("an out-of-bounds environment value was accepted")
	}
}
