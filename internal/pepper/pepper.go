// Package pepper resolves the server's token pepper: the HMAC key of tokens and addresses and the source of the
// at-rest encryption keys (package secretbox).
//
// The pepper is either given explicitly (OPENOUTBOX_TOKEN_PEPPER or its _FILE form) or kept in a file in the data
// directory (OPENOUTBOX_DATA_DIR, default /var/lib/openoutbox). Only serve generates that file, on a database that has
// never seen a pepper. The database keeps a fingerprint of the pepper, HMAC-SHA256(pepper, "openoutbox-pepper-check"),
// never the pepper itself, and every start, by serve or by an operator command, checks the pepper against it: a
// pepper that does not match is refused before anything uses it, because a wrong pepper breaks every token and every
// sealed secret without an error of its own.
package pepper

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// MinLen is the shortest pepper accepted, in characters (bytes).
	MinLen = 32
	// FileName is the generated pepper's file in the data directory.
	FileName = "token_pepper"
	// DefaultDataDir is the data directory when OPENOUTBOX_DATA_DIR is not set (a volume in the image).
	DefaultDataDir = "/var/lib/openoutbox"

	checkLabel = "openoutbox-pepper-check"
	lockKey    = "openoutbox:pepper"
)

var (
	// ErrMismatch: the pepper in use is not the one this database was set up with.
	ErrMismatch = errors.New("the token pepper does not match the one this database was set up with: " +
		"restore the original pepper file or secret; a different pepper would break every token and sealed secret")
	// ErrMissing: the database was set up with a pepper, and this process has neither the explicit pepper nor the file.
	ErrMissing = errors.New("this database was set up with a token pepper, but this server has none: " +
		"restore the original pepper file in the data directory, or set OPENOUTBOX_TOKEN_PEPPER (or _FILE) to it; " +
		"a new pepper is never generated for a database that already has one")
	// ErrNone: no pepper anywhere and this command may not generate one (operator commands).
	ErrNone = errors.New("no token pepper: set OPENOUTBOX_TOKEN_PEPPER (or _FILE), " +
		"or start the server once so that it generates one in the data directory")
	// ErrExistingData: no pepper and no fingerprint, but the database already holds data keyed by a pepper (an install
	// from before the fingerprint, whose operator dropped OPENOUTBOX_TOKEN_PEPPER). A generated pepper would break it.
	ErrExistingData = errors.New("this database already has tokens or other data keyed by a token pepper, " +
		"but no pepper is set: set OPENOUTBOX_TOKEN_PEPPER (or _FILE) to the pepper it was set up with; " +
		"a new pepper is never generated for a database that is already in use")
	// ErrNotMigrated: the fingerprint table does not exist yet.
	ErrNotMigrated = errors.New("the database schema is not up to date: run `openoutbox migrate` first")
)

// Options say where the pepper comes from.
type Options struct {
	// Explicit is the configured pepper (OPENOUTBOX_TOKEN_PEPPER or _FILE); empty when none is set.
	Explicit string
	// Dir is the data directory that holds the generated pepper's file.
	Dir string
	// Generate lets Resolve create a pepper when there is none and the database has no fingerprint. Only serve sets it.
	Generate bool
	// Log receives the INFO lines about generation and the fingerprint (nil: slog.Default()).
	Log *slog.Logger
}

// Fingerprint is what the database keeps of a pepper.
func Fingerprint(pepper []byte) []byte {
	m := hmac.New(sha256.New, pepper)
	m.Write([]byte(checkLabel))
	return m.Sum(nil)
}

// Resolve returns the pepper to use, checked against the database's fingerprint (written when the database has none).
// It runs after the migrations: without the fingerprint table it returns ErrNotMigrated. It never overwrites a pepper
// file or a fingerprint.
func Resolve(ctx context.Context, pool *pgxpool.Pool, o Options) ([]byte, error) {
	log := o.Log
	if log == nil {
		log = slog.Default()
	}
	if o.Explicit != "" {
		if len(o.Explicit) < MinLen {
			return nil, fmt.Errorf("OPENOUTBOX_TOKEN_PEPPER (or _FILE) of %d+ characters is required", MinLen)
		}
		p := []byte(o.Explicit)
		return p, verify(ctx, pool, p, log)
	}
	path := filepath.Join(o.Dir, FileName)
	p, err := readFile(path)
	if err != nil {
		return nil, err
	}
	if p != nil {
		return p, verify(ctx, pool, p, log)
	}
	// No pepper here. A database that has a fingerprint was set up with a pepper this process lacks.
	fp, err := fingerprint(ctx, pool)
	if err != nil {
		return nil, err
	}
	if fp != nil {
		// A start sharing this directory may have generated the pepper between the file read above and this
		// fingerprint read. It writes the file before it commits the fingerprint, so read the file once more.
		if p, err = readFile(path); err != nil {
			return nil, err
		}
		if p != nil {
			return p, match(fp, p)
		}
		return nil, ErrMissing
	}
	if !o.Generate {
		return nil, ErrNone
	}
	return generate(ctx, pool, path, log)
}

// verify checks p against the stored fingerprint, and records p's fingerprint when there is none (a fresh database,
// or an existing install upgrading with an explicit pepper).
func verify(ctx context.Context, pool *pgxpool.Pool, p []byte, log *slog.Logger) error {
	fp, err := fingerprint(ctx, pool)
	if err != nil {
		return err
	}
	if fp != nil {
		return match(fp, p)
	}
	return withLock(ctx, pool, func(tx pgx.Tx) error {
		fp, err := fingerprint(ctx, tx) // READ COMMITTED: sees what the lock's previous holder committed
		if err != nil {
			return err
		}
		if fp != nil {
			return match(fp, p)
		}
		return record(ctx, tx, p, log)
	})
}

// generate creates the pepper under the lock, unless a parallel start did first: then it reads that start's state.
func generate(ctx context.Context, pool *pgxpool.Pool, path string, log *slog.Logger) ([]byte, error) {
	var out []byte
	err := withLock(ctx, pool, func(tx pgx.Tx) error {
		fp, err := fingerprint(ctx, tx)
		if err != nil {
			return err
		}
		p, err := readFile(path) // a start sharing this directory may have written it meanwhile
		if err != nil {
			return err
		}
		switch {
		case fp != nil && p == nil:
			return ErrMissing
		case fp != nil:
			out = p
			return match(fp, p)
		case p != nil: // a file without a fingerprint (an earlier start failed between the two): keep the file
			out = p
			return record(ctx, tx, p, log)
		}
		used, err := pepperedData(ctx, tx)
		if err != nil {
			return err
		}
		if used {
			return ErrExistingData
		}
		b := make([]byte, 32)
		if _, err := rand.Read(b); err != nil {
			return err
		}
		p = []byte(base64.RawURLEncoding.EncodeToString(b))
		if err := writeFile(path, p); err != nil {
			return err
		}
		log.InfoContext(ctx, "generated a new token pepper", slog.String("file", path), slog.String("event", "pepper.generated"))
		out = p
		return record(ctx, tx, p, log)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func match(fp, p []byte) error {
	if !hmac.Equal(fp, Fingerprint(p)) {
		return ErrMismatch
	}
	return nil
}

type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// fingerprint returns the stored fingerprint, or nil when there is none.

// pepperedData reports whether the database holds anything keyed or sealed with a pepper: token hashes, suppression
// and soft-bounce address hashes, or ACME keys. Such a database predates the fingerprint and needs its old pepper.
func pepperedData(ctx context.Context, q querier) (bool, error) {
	var used bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tokens) OR EXISTS (SELECT 1 FROM suppressions)
		OR EXISTS (SELECT 1 FROM transient_bounces) OR EXISTS (SELECT 1 FROM acme_account)
		OR EXISTS (SELECT 1 FROM acme_certs)`).Scan(&used)
	if err != nil {
		return false, schemaErr(err)
	}
	return used, nil
}
func fingerprint(ctx context.Context, q querier) ([]byte, error) {
	var fp []byte
	err := q.QueryRow(ctx, `SELECT fingerprint FROM pepper_check WHERE id`).Scan(&fp)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, schemaErr(err)
	}
	return fp, nil
}

func record(ctx context.Context, tx pgx.Tx, p []byte, log *slog.Logger) error {
	if _, err := tx.Exec(ctx, `INSERT INTO pepper_check (id, fingerprint) VALUES (true, $1)`, Fingerprint(p)); err != nil {
		return schemaErr(err)
	}
	log.InfoContext(ctx, "pepper fingerprint recorded", slog.String("event", "pepper.fingerprint_recorded"))
	return nil
}

// withLock runs fn in a transaction holding the pepper's advisory lock (transaction scoped, so it works behind a
// transaction pooler too). Parallel starts on a fresh database queue on it: one sets the pepper up, the next ones see
// its committed state.
func withLock(ctx context.Context, pool *pgxpool.Pool, fn func(pgx.Tx) error) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // a no-op after Commit
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, lockKey); err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func schemaErr(err error) error {
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "42P01" { // undefined_table
		return ErrNotMigrated
	}
	return err
}

// readFile returns the pepper in path, or nil when the file does not exist.
func readFile(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the token pepper file %s: %w", path, err)
	}
	p := strings.TrimSpace(string(b))
	if len(p) < MinLen {
		return nil, fmt.Errorf("the token pepper file %s holds fewer than %d characters: restore the original file", path, MinLen)
	}
	return []byte(p), nil
}

// writeFile writes p to path atomically with mode 0600: a temporary file in the same directory, fsync, rename, then
// fsync of the directory, so a crash leaves either no file or the whole one.
func writeFile(path string, p []byte) (err error) {
	dir := filepath.Dir(path)
	fail := func(err error) error {
		return fmt.Errorf("write the token pepper to %s: %w (mount a writable volume there, or set OPENOUTBOX_TOKEN_PEPPER)", path, err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fail(err)
	}
	f, err := os.CreateTemp(dir, "."+FileName+"-*")
	if err != nil {
		return fail(err)
	}
	tmp := f.Name()
	defer func() {
		if err != nil {
			_ = os.Remove(tmp)
		}
	}()
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return fail(err)
	}
	if _, err := f.Write(append(append([]byte{}, p...), '\n')); err != nil {
		f.Close()
		return fail(err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return fail(err)
	}
	if err := f.Close(); err != nil {
		return fail(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fail(err)
	}
	d, err := os.Open(dir)
	if err != nil {
		return fail(err)
	}
	defer d.Close()
	if err := d.Sync(); err != nil {
		return fail(err)
	}
	return nil
}
