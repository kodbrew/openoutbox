package pepper_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kodbrew/openoutbox/internal/pepper"
	"github.com/kodbrew/openoutbox/internal/testdb"
)

const explicitA = "explicit-pepper-explicit-pepper-A"

func storedFingerprint(t *testing.T, pool *pgxpool.Pool) []byte {
	t.Helper()
	var fps [][]byte
	rows, err := pool.Query(context.Background(), `SELECT fingerprint FROM pepper_check`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var fp []byte
		if err := rows.Scan(&fp); err != nil {
			t.Fatal(err)
		}
		fps = append(fps, fp)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	switch len(fps) {
	case 0:
		return nil
	case 1:
		return fps[0]
	}
	t.Fatalf("%d fingerprints, want at most one", len(fps))
	return nil
}

func entries(t *testing.T, dir string) []string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range es {
		names = append(names, e.Name())
	}
	return names
}

// 1. A fresh install without a pepper generates the file (0600) and records the fingerprint; the next start reuses it.
func TestFreshInstallGenerates(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	dir := t.TempDir()
	p, err := pepper.Resolve(ctx, pool, pepper.Options{Dir: dir, Generate: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(p) < pepper.MinLen {
		t.Fatalf("generated pepper of %d characters", len(p))
	}
	path := filepath.Join(dir, pepper.FileName)
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("pepper file mode %v, want 0600", fi.Mode().Perm())
	}
	if got := entries(t, dir); len(got) != 1 {
		t.Fatalf("data directory holds %v, want only the pepper file", got)
	}
	b, _ := os.ReadFile(path)
	if strings.TrimSpace(string(b)) != string(p) {
		t.Fatal("the file does not hold the returned pepper")
	}
	if !bytes.Equal(storedFingerprint(t, pool), pepper.Fingerprint(p)) {
		t.Fatal("fingerprint not recorded")
	}
	if bytes.Contains(storedFingerprint(t, pool), p) {
		t.Fatal("the database holds the pepper")
	}

	again, err := pepper.Resolve(ctx, pool, pepper.Options{Dir: dir, Generate: true})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(again, p) {
		t.Fatal("second start returned another pepper")
	}
	// An operator command (no generation) reads the same file.
	cmd, err := pepper.Resolve(ctx, pool, pepper.Options{Dir: dir})
	if err != nil || !bytes.Equal(cmd, p) {
		t.Fatalf("operator command: %v", err)
	}
}

// 2. An explicit pepper on a fresh database records the fingerprint and creates no file.
func TestExplicitPepperFreshDatabase(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	dir := t.TempDir()
	p, err := pepper.Resolve(ctx, pool, pepper.Options{Explicit: explicitA, Dir: dir, Generate: true})
	if err != nil {
		t.Fatal(err)
	}
	if string(p) != explicitA {
		t.Fatal("explicit pepper not used")
	}
	if !bytes.Equal(storedFingerprint(t, pool), pepper.Fingerprint([]byte(explicitA))) {
		t.Fatal("fingerprint not recorded")
	}
	if got := entries(t, dir); len(got) != 0 {
		t.Fatalf("data directory holds %v, want nothing", got)
	}
	// The same pepper again (an operator command): accepted.
	if _, err := pepper.Resolve(ctx, pool, pepper.Options{Explicit: explicitA, Dir: dir}); err != nil {
		t.Fatal(err)
	}
}

// 3. An explicit pepper that differs from the recorded one is refused; nothing is written.
func TestExplicitPepperMismatch(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	dir := t.TempDir()
	if _, err := pepper.Resolve(ctx, pool, pepper.Options{Explicit: explicitA, Dir: dir, Generate: true}); err != nil {
		t.Fatal(err)
	}
	other := "another-pepper-another-pepper-B-00"
	_, err := pepper.Resolve(ctx, pool, pepper.Options{Explicit: other, Dir: dir, Generate: true})
	if !errors.Is(err, pepper.ErrMismatch) {
		t.Fatalf("err %v, want ErrMismatch", err)
	}
	if strings.Contains(err.Error(), other) || strings.Contains(err.Error(), explicitA) {
		t.Fatal("the error shows a pepper")
	}
	if !bytes.Equal(storedFingerprint(t, pool), pepper.Fingerprint([]byte(explicitA))) {
		t.Fatal("fingerprint changed")
	}
	if got := entries(t, dir); len(got) != 0 {
		t.Fatalf("data directory holds %v, want nothing", got)
	}
}

// 4. A pepper file that differs from the fingerprint (the file was replaced) is refused and left as it is.
func TestFilePepperMismatch(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	dir := t.TempDir()
	orig, err := pepper.Resolve(ctx, pool, pepper.Options{Dir: dir, Generate: true})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, pepper.FileName)
	replaced := []byte("replaced-pepper-replaced-pepper-C\n")
	if err := os.WriteFile(path, replaced, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, gen := range []bool{true, false} {
		if _, err := pepper.Resolve(ctx, pool, pepper.Options{Dir: dir, Generate: gen}); !errors.Is(err, pepper.ErrMismatch) {
			t.Fatalf("generate=%v: err %v, want ErrMismatch", gen, err)
		}
	}
	if b, _ := os.ReadFile(path); !bytes.Equal(b, replaced) {
		t.Fatal("the replaced file was overwritten")
	}
	if !bytes.Equal(storedFingerprint(t, pool), pepper.Fingerprint(orig)) {
		t.Fatal("fingerprint changed")
	}
}

// 5. A fingerprint exists, but there is no file and no explicit pepper: refused, and nothing is generated.
func TestFingerprintWithoutPepper(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	if _, err := pepper.Resolve(ctx, pool, pepper.Options{Dir: t.TempDir(), Generate: true}); err != nil {
		t.Fatal(err)
	}
	fp := storedFingerprint(t, pool)
	lost := t.TempDir() // the volume was lost, or another replica's
	for _, gen := range []bool{true, false} {
		if _, err := pepper.Resolve(ctx, pool, pepper.Options{Dir: lost, Generate: gen}); !errors.Is(err, pepper.ErrMissing) {
			t.Fatalf("generate=%v: err %v, want ErrMissing", gen, err)
		}
	}
	if got := entries(t, lost); len(got) != 0 {
		t.Fatalf("data directory holds %v, want nothing", got)
	}
	if !bytes.Equal(storedFingerprint(t, pool), fp) {
		t.Fatal("fingerprint changed")
	}
}

// An install from before the fingerprint, upgraded without its OPENOUTBOX_TOKEN_PEPPER: serve must not generate a
// new pepper over data keyed by the old one. With the old pepper set again, the start records its fingerprint.
func TestExistingDataNeverGetsANewPepper(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	if _, err := pool.Exec(ctx, `INSERT INTO suppressions (address_hash, sender_domain, masked, reason)
		VALUES ('\x01', 'example.com', 'v***@example.com', 'bounce')`); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if _, err := pepper.Resolve(ctx, pool, pepper.Options{Dir: dir, Generate: true}); !errors.Is(err, pepper.ErrExistingData) {
		t.Fatalf("err %v, want ErrExistingData", err)
	}
	if got := entries(t, dir); len(got) != 0 {
		t.Fatalf("data directory holds %v, want nothing", got)
	}
	if storedFingerprint(t, pool) != nil {
		t.Fatal("fingerprint recorded")
	}
	if _, err := pepper.Resolve(ctx, pool, pepper.Options{Explicit: explicitA, Dir: dir, Generate: true}); err != nil {
		t.Fatalf("with the old pepper set: %v", err)
	}
	if storedFingerprint(t, pool) == nil {
		t.Fatal("fingerprint not recorded")
	}
}

// An operator command never generates: with no pepper and no fingerprint it fails and writes nothing.
func TestCommandNeverGenerates(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	dir := t.TempDir()
	if _, err := pepper.Resolve(ctx, pool, pepper.Options{Dir: dir}); !errors.Is(err, pepper.ErrNone) {
		t.Fatalf("err %v, want ErrNone", err)
	}
	if got := entries(t, dir); len(got) != 0 {
		t.Fatalf("data directory holds %v, want nothing", got)
	}
	if storedFingerprint(t, pool) != nil {
		t.Fatal("fingerprint recorded")
	}
}

// 6. Parallel starts on a fresh database. Sharing one directory, they end with one pepper, one fingerprint, and all
// agree. With a directory each, exactly one generates; the others find a fingerprint without a pepper and are refused
// (ErrMissing), so no replica ever runs with a pepper of its own.
func TestConcurrentStarts(t *testing.T) {
	const n = 5
	run := func(t *testing.T, dirs []string) ([][]byte, []error, *pgxpool.Pool) {
		ctx := context.Background()
		pool := testdb.New(t)
		pools := make([]*pgxpool.Pool, n)
		for i := range pools {
			p, err := pgxpool.New(ctx, pool.Config().ConnString()) // one pool per "replica"
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(p.Close)
			pools[i] = p
		}
		peppers, errs := make([][]byte, n), make([]error, n)
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := range n {
			wg.Go(func() {
				<-start
				peppers[i], errs[i] = pepper.Resolve(ctx, pools[i], pepper.Options{Dir: dirs[i], Generate: true})
			})
		}
		close(start)
		wg.Wait()
		return peppers, errs, pool
	}

	t.Run("shared directory", func(t *testing.T) {
		dir := t.TempDir()
		dirs := make([]string, n)
		for i := range dirs {
			dirs[i] = dir
		}
		peppers, errs, pool := run(t, dirs)
		for i, err := range errs {
			if err != nil {
				t.Fatalf("start %d: %v", i, err)
			}
			if !bytes.Equal(peppers[i], peppers[0]) {
				t.Fatalf("start %d has another pepper", i)
			}
		}
		if got := entries(t, dir); len(got) != 1 {
			t.Fatalf("data directory holds %v, want one file", got)
		}
		if !bytes.Equal(storedFingerprint(t, pool), pepper.Fingerprint(peppers[0])) {
			t.Fatal("fingerprint does not match the pepper")
		}
	})

	t.Run("a directory each", func(t *testing.T) {
		dirs := make([]string, n)
		for i := range dirs {
			dirs[i] = t.TempDir()
		}
		peppers, errs, pool := run(t, dirs)
		winner := -1
		for i, err := range errs {
			switch {
			case err == nil:
				if winner >= 0 {
					t.Fatalf("starts %d and %d both succeeded", winner, i)
				}
				winner = i
			case !errors.Is(err, pepper.ErrMissing):
				t.Fatalf("start %d: %v, want ErrMissing", i, err)
			}
		}
		if winner < 0 {
			t.Fatal("no start succeeded")
		}
		for i, d := range dirs {
			want := 0
			if i == winner {
				want = 1
			}
			if got := entries(t, d); len(got) != want {
				t.Fatalf("start %d's directory holds %v", i, got)
			}
		}
		if !bytes.Equal(storedFingerprint(t, pool), pepper.Fingerprint(peppers[winner])) {
			t.Fatal("fingerprint does not match the winner's pepper")
		}
	})
}

// 7. An explicit pepper under 32 characters is refused, as before, and nothing is written.
func TestShortExplicitPepper(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	dir := t.TempDir()
	_, err := pepper.Resolve(ctx, pool, pepper.Options{Explicit: "too-short", Dir: dir, Generate: true})
	if err == nil || !strings.Contains(err.Error(), "32+ characters") {
		t.Fatalf("err %v", err)
	}
	if storedFingerprint(t, pool) != nil || len(entries(t, dir)) != 0 {
		t.Fatal("something was written")
	}
}

// A short pepper file is refused rather than used.
func TestShortPepperFile(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, pepper.FileName), []byte("short\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := pepper.Resolve(ctx, pool, pepper.Options{Dir: dir, Generate: true}); err == nil {
		t.Fatal("short pepper file accepted")
	}
	if storedFingerprint(t, pool) != nil {
		t.Fatal("fingerprint recorded")
	}
}

// Without the fingerprint table (migrations not applied) the start fails with the migrate hint, writing nothing.
func TestNotMigrated(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	if _, err := pool.Exec(ctx, `DROP TABLE pepper_check`); err != nil {
		t.Fatal(err)
	}
	for _, o := range []pepper.Options{{Dir: t.TempDir(), Generate: true}, {Explicit: explicitA, Dir: t.TempDir()}} {
		if _, err := pepper.Resolve(ctx, pool, o); !errors.Is(err, pepper.ErrNotMigrated) {
			t.Fatalf("err %v, want ErrNotMigrated", err)
		}
		if got := entries(t, o.Dir); len(got) != 0 {
			t.Fatalf("data directory holds %v, want nothing", got)
		}
	}
}
