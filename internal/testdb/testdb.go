// Package testdb gives each test its own migrated Postgres database.
//
// With OPENOUTBOX_TEST_DATABASE_URL (or KBMAIL_TEST_DATABASE_URL) set (CI: a postgres:18-alpine service, superuser URL) that server is used; otherwise
// one testcontainers Postgres is started per test package. A migrated template is built once per package and every
// test clones it with CREATE DATABASE ... TEMPLATE.
package testdb

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/kodbrew/openoutbox/internal/db"
	"github.com/kodbrew/openoutbox/internal/env"
	"github.com/kodbrew/openoutbox/internal/store"
)

// EnvURL is the variable suffix of the test server's superuser URL (see package env).
const EnvURL = "TEST_DATABASE_URL"

type server struct {
	adminURL string
	template string
	err      error
}

var (
	once sync.Once
	srv  server
)

func suffix() string {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func withDatabase(raw, name string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	u.Path = "/" + name
	return u.String(), nil
}

func quote(s string) string { return pgx.Identifier{s}.Sanitize() }

func setup() server {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	adminURL := env.Get(EnvURL)
	if adminURL == "" {
		ctr, err := tcpostgres.Run(ctx, "postgres:18-alpine",
			tcpostgres.WithDatabase("openoutbox_test"),
			tcpostgres.WithUsername("openoutbox"),
			tcpostgres.WithPassword("openoutbox-test"),
			testcontainers.WithCmd("postgres", "-c", "fsync=off", "-c", "max_connections=200"),
			testcontainers.WithWaitStrategy(wait.ForLog("database system is ready to accept connections").WithOccurrence(2).WithStartupTimeout(2*time.Minute)),
		)
		if err != nil {
			return server{err: fmt.Errorf("testdb: start postgres (is Docker running? or set %s): %w", EnvURL, err)}
		}
		adminURL, err = ctr.ConnectionString(ctx, "sslmode=disable")
		if err != nil {
			return server{err: err}
		}
	}
	admin, err := pgxpool.New(ctx, adminURL)
	if err != nil {
		return server{err: err}
	}
	defer admin.Close()
	tmpl := "oob_tmpl_" + suffix()
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+quote(tmpl)); err != nil {
		return server{err: err}
	}
	tmplURL, err := withDatabase(adminURL, tmpl)
	if err != nil {
		return server{err: err}
	}
	tp, err := db.Open(ctx, tmplURL)
	if err != nil {
		return server{err: err}
	}
	err = db.MigrateUp(ctx, tp)
	tp.Close()
	if err != nil {
		return server{err: err}
	}
	return server{adminURL: adminURL, template: tmpl}
}

// New returns a pool (4 connections) on a fresh migrated database dropped when the test ends.
func New(t testing.TB) *pgxpool.Pool {
	t.Helper()
	once.Do(func() { srv = setup() })
	if srv.err != nil {
		t.Fatal(srv.err)
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, srv.adminURL)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	name := "oob_t_" + suffix()
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+quote(name)+" TEMPLATE "+quote(srv.template)); err != nil {
		t.Fatal(err)
	}
	var pool *pgxpool.Pool
	t.Cleanup(func() {
		if pool != nil {
			pool.Close()
		}
		cctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		ap, err := pgxpool.New(cctx, srv.adminURL)
		if err != nil {
			t.Errorf("testdb: cleanup: %v", err)
			return
		}
		defer ap.Close()
		_, _ = ap.Exec(cctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1 AND pid <> pg_backend_pid()`, name)
		if _, err := ap.Exec(cctx, "DROP DATABASE IF EXISTS "+quote(name)); err != nil {
			t.Errorf("testdb: drop: %v", err)
		}
	})
	dsn, err := withDatabase(srv.adminURL, name)
	if err != nil {
		t.Fatal(err)
	}
	pool, err = db.Open(ctx, dsn, db.WithMaxConns(4))
	if err != nil {
		t.Fatal(err)
	}
	return pool
}

// NewApp returns a fresh migrated database like New (owner pool), plus a pool connected as a role with the production
// application role's privileges: CONNECT, DML on every table, sequences; no TEMPORARY,
// no CREATE, not the owner. A test that runs the store through it catches privilege mistakes a superuser hides.
func NewApp(t testing.TB) (owner, app *pgxpool.Pool) {
	t.Helper()
	once.Do(func() { srv = setup() })
	if srv.err != nil {
		t.Fatal(srv.err)
	}
	role := "oob_app_t_" + suffix()
	pass := suffix() + suffix()
	// Registered before New, so it runs after New's cleanup has dropped the database (cleanups run last-in first-out);
	// the role's grants live in that database, so only then can the role go.
	t.Cleanup(func() {
		cctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		ap, err := pgxpool.New(cctx, srv.adminURL)
		if err != nil {
			t.Errorf("testdb: cleanup role: %v", err)
			return
		}
		defer ap.Close()
		if _, err := ap.Exec(cctx, "DROP ROLE IF EXISTS "+quote(role)); err != nil {
			t.Errorf("testdb: drop role: %v", err)
		}
	})
	owner = New(t)
	ctx := context.Background()
	var dbName string
	if err := owner.QueryRow(ctx, `SELECT current_database()`).Scan(&dbName); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		"CREATE ROLE " + quote(role) + " LOGIN PASSWORD '" + pass + "'",
		"REVOKE ALL ON DATABASE " + quote(dbName) + " FROM PUBLIC", // PUBLIC has TEMPORARY by default; production does not
		"GRANT CONNECT ON DATABASE " + quote(dbName) + " TO " + quote(role),
		"REVOKE CREATE ON SCHEMA public FROM PUBLIC",
		"GRANT USAGE ON SCHEMA public TO " + quote(role),
		"GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO " + quote(role),
		"GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO " + quote(role),
	} {
		if _, err := owner.Exec(ctx, q); err != nil {
			t.Fatalf("testdb: %s: %v", q, err)
		}
	}
	u, err := url.Parse(srv.adminURL)
	if err != nil {
		t.Fatal(err)
	}
	u.User = url.UserPassword(role, pass)
	u.Path = "/" + dbName
	app, err = db.Open(ctx, u.String(), db.WithMaxConns(4))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close) // first: before the database drop
	return owner, app
}

// ClaimNext claims the oldest due message of an application in one class, as the sender does.
func ClaimNext(ctx context.Context, st *store.Store, priority int, app uuid.UUID) (store.Outgoing, error) {
	heads, err := st.Heads(ctx, store.AnySize, store.AnySize)
	if err != nil {
		return store.Outgoing{}, err
	}
	for _, h := range heads {
		if h.Priority == priority && h.AppID == app {
			return st.Claim(ctx, h.ID)
		}
	}
	return store.Outgoing{}, store.ErrNotFound
}
