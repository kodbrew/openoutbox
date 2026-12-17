package db_test

import (
	"context"
	"io/fs"
	"testing"
	"time"

	"github.com/pressly/goose/v3"

	"github.com/kodbrew/openoutbox/deploy"
	"github.com/kodbrew/openoutbox/internal/db"
	"github.com/kodbrew/openoutbox/internal/testdb"
)

func latest(t *testing.T) int64 {
	t.Helper()
	files, err := fs.Glob(deploy.Migrations, "migrations/*.sql")
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	v, err := goose.NumericComponent(files[len(files)-1])
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// Migrate waits for the advisory lock another process holds, then finds the schema current and applies nothing.
func TestMigrateWaitsForTheLock(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	other, err := pool.Acquire(ctx) // "another process" holding the migration lock
	if err != nil {
		t.Fatal(err)
	}
	defer other.Release()
	if _, err := other.Exec(ctx, `SELECT pg_advisory_lock(hashtextextended('openoutbox:migrate', 0))`); err != nil {
		t.Fatal(err)
	}
	type result struct {
		r   db.MigrationResult
		err error
	}
	done := make(chan result, 1)
	go func() {
		r, err := db.Migrate(ctx, pool)
		done <- result{r, err}
	}()
	select {
	case res := <-done:
		t.Fatalf("Migrate ran while the lock was held: %+v", res)
	case <-time.After(500 * time.Millisecond):
	}
	if _, err := other.Exec(ctx, `SELECT pg_advisory_unlock(hashtextextended('openoutbox:migrate', 0))`); err != nil {
		t.Fatal(err)
	}
	select {
	case res := <-done:
		if res.err != nil {
			t.Fatal(res.err)
		}
		if want := latest(t); res.r.From != want || res.r.To != want || res.r.Applied != 0 {
			t.Fatalf("result %+v, want version %d and nothing applied", res.r, want)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("Migrate did not finish after the lock was released")
	}
	// The lock is released afterwards: it can be taken at once.
	var got bool
	if err := other.QueryRow(ctx, `SELECT pg_try_advisory_lock(hashtextextended('openoutbox:migrate', 0))`).Scan(&got); err != nil || !got {
		t.Fatalf("lock still held after Migrate: %v %v", got, err)
	}
}
