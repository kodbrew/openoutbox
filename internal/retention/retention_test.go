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
	dry bool
	err error
}

func (f *fakeStore) Retention(_ context.Context, _ time.Time, dryRun bool) (store.RetentionCounts, error) {
	f.dry = dryRun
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
