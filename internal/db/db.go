// Package db opens the Postgres pool and runs migrations.
package db

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/kodbrew/openoutbox/deploy"
)

// Option adjusts the pool configuration.
type Option func(*pgxpool.Config)

// WithMaxConns sets the pool size.
func WithMaxConns(n int32) Option { return func(c *pgxpool.Config) { c.MaxConns = n } }

// WithPooler makes the pool safe behind PgBouncer transaction pooling: no server-side prepared statement cache beyond
// what PgBouncer tracks (max_prepared_statements).
func WithPooler() Option {
	return func(c *pgxpool.Config) {
		c.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeCacheDescribe
	}
}

// WithTracer sets the pgx query tracer (obs.DBTracer: parameterised SQL spans).
func WithTracer(t pgx.QueryTracer) Option {
	return func(c *pgxpool.Config) { c.ConnConfig.Tracer = t }
}

// Open connects and pings. application_name (shown in Postgres logs and pg_stat_activity) defaults to "openoutbox"
// unless the URL or PGAPPNAME sets it.
func Open(ctx context.Context, url string, opts ...Option) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("db: parse url: %w", err)
	}
	if cfg.ConnConfig.RuntimeParams["application_name"] == "" {
		cfg.ConnConfig.RuntimeParams["application_name"] = "openoutbox"
	}
	for _, o := range opts {
		o(cfg)
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("db: connect: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("db: ping: %w", err)
	}
	return pool, nil
}

// MigrationResult is what one Migrate call did: the schema version before and after, and how many migrations ran.
type MigrationResult struct {
	From, To int64
	Applied  int
}

// migrateLockKey is the advisory lock that serialises migrations across processes (goose's package-level Up, used
// here, takes no lock of its own; only its Provider API offers one).
const migrateLockKey = "openoutbox:migrate"

var (
	gooseOnce sync.Once
	gooseErr  error
	// gooseMu serialises migrations within one process: goose's package-level state is not safe for parallel use, and
	// the advisory lock orders processes, not goroutines (for the race detector).
	gooseMu sync.Mutex
)

// MigrateUp applies every pending migration.
func MigrateUp(ctx context.Context, pool *pgxpool.Pool) error {
	_, err := Migrate(ctx, pool)
	return err
}

// Migrate applies every pending migration while holding a session advisory lock on a dedicated connection of pool, so
// that several processes migrating one database at once (replicas starting with OPENOUTBOX_AUTO_MIGRATE, or a migrate
// job beside them) run one after another: the first applies, the next ones find nothing to do. A session lock needs a
// direct connection: it does not hold through PgBouncer in transaction pooling mode.
func Migrate(ctx context.Context, pool *pgxpool.Pool) (MigrationResult, error) {
	gooseOnce.Do(func() {
		goose.SetBaseFS(deploy.Migrations)
		goose.SetLogger(goose.NopLogger())
		gooseErr = goose.SetDialect("postgres")
	})
	if gooseErr != nil {
		return MigrationResult{}, gooseErr
	}
	gooseMu.Lock()
	defer gooseMu.Unlock()

	conn, err := pool.Acquire(ctx)
	if err != nil {
		return MigrationResult{}, fmt.Errorf("db: migrate: %w", err)
	}
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(hashtextextended($1, 0))`, migrateLockKey); err != nil {
		conn.Release()
		return MigrationResult{}, fmt.Errorf("db: migrate lock: %w", err)
	}
	defer func() {
		uctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := conn.Exec(uctx, `SELECT pg_advisory_unlock(hashtextextended($1, 0))`, migrateLockKey); err != nil {
			_ = conn.Hijack().Close(uctx) // closing the session releases its locks
			return
		}
		conn.Release()
	}()

	sqlDB := stdlib.OpenDBFromPool(pool)
	defer sqlDB.Close()
	var r MigrationResult
	if r.From, err = goose.GetDBVersionContext(ctx, sqlDB); err != nil {
		return r, fmt.Errorf("db: migrate: %w", err)
	}
	if err := goose.UpContext(ctx, sqlDB, "migrations"); err != nil {
		return r, fmt.Errorf("db: migrate: %w", err)
	}
	if r.To, err = goose.GetDBVersionContext(ctx, sqlDB); err != nil {
		return r, fmt.Errorf("db: migrate: %w", err)
	}
	if r.To > r.From {
		ms, err := goose.CollectMigrations("migrations", r.From, r.To) // versions in (From, To]
		if err != nil {
			return r, fmt.Errorf("db: migrate: %w", err)
		}
		r.Applied = len(ms)
	}
	return r, nil
}
