package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/kodbrew/openoutbox/deploy"
	"github.com/kodbrew/openoutbox/internal/db"
	"github.com/kodbrew/openoutbox/internal/store"
	"github.com/kodbrew/openoutbox/internal/testdb"
)

// The migrations of the MAIL FROM label (00016), the default From (00017), the Reply-To policy (00018) and the rule
// priorities (00022) keep what existing rows did: they are rolled back, rows are written as before, and they run again.
func TestMigrationDefaults(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	goose.SetBaseFS(deploy.Migrations)
	if err := goose.SetDialect("postgres"); err != nil {
		t.Fatal(err)
	}
	goose.SetLogger(goose.NopLogger())
	sqlDB := stdlib.OpenDBFromPool(pool)
	defer sqlDB.Close()
	if err := goose.DownToContext(ctx, sqlDB, "migrations", 15); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO apps (slug, name) VALUES ('old', 'Old')`,
		`INSERT INTO sender_rules (app_id, rule) SELECT id, '*@old.example' FROM apps WHERE slug = 'old'`,
		// auto, set up by OpenOutbox: keeps send.
		`INSERT INTO domains (domain, dns_mode, identity_origin, mail_from) VALUES ('auto.example', 'auto', 'created', 'send.auto.example')`,
		// manual, existing identity with another single label: the setting says what SES has.
		`INSERT INTO domains (domain, dns_mode, identity_origin, mail_from) VALUES ('bounce.example', 'manual', 'existing', 'bounce.bounce.example')`,
		// manual, existing identity without a custom MAIL FROM: off.
		`INSERT INTO domains (domain, dns_mode, identity_origin, mail_from) VALUES ('off.example', 'manual', 'existing', '')`,
		// manual, existing identity whose MAIL FROM is deeper than one label: the setting cannot say it; send.
		`INSERT INTO domains (domain, dns_mode, identity_origin, mail_from) VALUES ('deep.example', 'manual', 'existing', 'a.b.deep.example')`,
		// manual, identity created by OpenOutbox, MAIL FROM not set yet (an interrupted creation): send, as before.
		`INSERT INTO domains (domain, dns_mode, identity_origin, mail_from) VALUES ('created.example', 'manual', 'created', '')`,
		// manual, existing identity whose MAIL FROM is under another domain: send.
		`INSERT INTO domains (domain, dns_mode, identity_origin, mail_from) VALUES ('other.example', 'manual', 'existing', 'mf.elsewhere.example')`,
		// never checked.
		`INSERT INTO domains (domain) VALUES ('new.example')`,
	} {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}
	var mode, from, name string
	var domains []string
	if err := pool.QueryRow(ctx, `SELECT reply_to_mode, reply_to_domains, default_from, default_from_name FROM apps WHERE slug = 'old'`).
		Scan(&mode, &domains, &from, &name); err != nil {
		t.Fatal(err)
	}
	if mode != "any" || len(domains) != 0 || from != "" || name != "" {
		t.Fatalf("existing application: mode %q domains %v from %q name %q", mode, domains, from, name)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO apps (slug, name) VALUES ('fresh', 'Fresh')`); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT reply_to_mode FROM apps WHERE slug = 'fresh'`).Scan(&mode); err != nil || mode != "sender_domains" {
		t.Fatalf("new application: mode %q, %v", mode, err)
	}
	for domain, want := range map[string]string{
		"auto.example": "send", "bounce.example": "bounce", "off.example": "", "deep.example": "send",
		"created.example": "send", "other.example": "send", "new.example": "send",
	} {
		var label string
		if err := pool.QueryRow(ctx, `SELECT mail_from_label FROM domains WHERE domain = $1`, domain).Scan(&label); err != nil {
			t.Fatal(err)
		}
		if label != want {
			t.Errorf("%s: label %q, want %q", domain, label, want)
		}
	}
	if _, err := pool.Exec(ctx, `UPDATE domains SET mail_from_label = 'a.b' WHERE domain = 'new.example'`); err == nil {
		t.Error("a label with a dot was stored")
	}
	// 00019, 00020: no MAIL FROM state or conflict until the next check reads them; only SES's states are stored.
	var states int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM domains WHERE mail_from_status <> '' OR mail_from_conflict <> ''`).Scan(&states); err != nil || states != 0 {
		t.Fatalf("existing domains with a MAIL FROM state: %d, %v", states, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE domains SET mail_from_status = 'broken' WHERE domain = 'new.example'`); err == nil {
		t.Error("an unknown MAIL FROM state was stored")
	}
	// 00022: an existing sender rule allows every priority; a rule allows at least one, and only 1 to 3.
	var prios []int
	if err := pool.QueryRow(ctx, `SELECT priorities FROM sender_rules WHERE rule = '*@old.example'`).Scan(&prios); err != nil ||
		len(prios) != 3 || prios[0] != 1 || prios[2] != 3 {
		t.Fatalf("existing rule priorities %v, %v", prios, err)
	}
	// 00024: no domain has a purpose until an admin gives it one.
	var purposes int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM domains WHERE purpose <> ''`).Scan(&purposes); err != nil || purposes != 0 {
		t.Fatalf("existing domains with a purpose: %d, %v", purposes, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE domains SET purpose = 'spam' WHERE domain = 'new.example'`); err == nil {
		t.Error("an unknown purpose was stored")
	}
	for _, bad := range []string{`'{}'`, `'{4}'`, `'{0,1}'`} {
		if _, err := pool.Exec(ctx, `UPDATE sender_rules SET priorities = `+bad+` WHERE rule = '*@old.example'`); err == nil {
			t.Errorf("rule priorities %s were stored", bad)
		}
	}
}

// 00025: the domains that are ready when the release with the admin UI is installed are kept as they are (check
// only); the others are set up as before. Earlier releases had no dns_mode or identity_origin (00011 is the last
// migration they shipped).
func TestMigrationKeepsReadyDomains(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	goose.SetBaseFS(deploy.Migrations)
	if err := goose.SetDialect("postgres"); err != nil {
		t.Fatal(err)
	}
	goose.SetLogger(goose.NopLogger())
	sqlDB := stdlib.OpenDBFromPool(pool)
	defer sqlDB.Close()
	if err := goose.DownToContext(ctx, sqlDB, "migrations", 11); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO domains (domain, status) VALUES ('ready.example', 'ready')`,
		`INSERT INTO domains (domain, status) VALUES ('pending.example', 'pending')`,
		`INSERT INTO domains (domain, status, dkim_tokens) VALUES ('broken.example', 'broken', '{a,b,c}')`,
	} {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}
	rows, err := pool.Query(ctx, `SELECT domain, check_only FROM domains ORDER BY domain`)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for rows.Next() {
		var d string
		var keep bool
		if err := rows.Scan(&d, &keep); err != nil {
			t.Fatal(err)
		}
		got[d] = keep
	}
	if !got["ready.example"] || got["pending.example"] || got["broken.example"] {
		t.Fatalf("check_only after the upgrade: %v", got)
	}
	if _, err := pool.Exec(ctx, `UPDATE domains SET identity_origin = 'parent' WHERE domain = 'pending.example'`); err != nil {
		t.Fatalf("identity_origin parent: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE domains SET identity_origin = 'other' WHERE domain = 'pending.example'`); err == nil {
		t.Error("an unknown identity origin was stored")
	}
}

// 00027 and 00028: a rolling update. The row keeps its pause and quota, the rate counts as never read until the new leader reads
// it, and the statements of the release before still work next to the new one's without losing the new values.
func TestMigrationSESRateDuringARollingUpdate(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	goose.SetBaseFS(deploy.Migrations)
	if err := goose.SetDialect("postgres"); err != nil {
		t.Fatal(err)
	}
	goose.SetLogger(goose.NopLogger())
	sqlDB := stdlib.OpenDBFromPool(pool)
	defer sqlDB.Close()
	if err := goose.DownToContext(ctx, sqlDB, "migrations", 26); err != nil {
		t.Fatal(err)
	}
	const oldUpdate = `UPDATE send_control SET state = $1, resume_at = now() + interval '1 minute', cooldown_ms = $2, changed_at = now(),
		manual_by = '', manual_reason = '', account_max24h = $3, account_read_at = now() WHERE id = 1`
	if _, err := pool.Exec(ctx, oldUpdate, "paused", 60000, 70000.0); err != nil {
		t.Fatal(err)
	}
	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}
	st := store.New(pool, []byte("test-pepper-test-pepper-test-pep"))
	row, err := st.ReadSendControl(ctx)
	if err != nil || row.State != "paused" || row.Cooldown != time.Minute || row.AccountMax24h != 70000 || row.AccountMaxRate != 0 ||
		row.ManualRate != 0 || row.ManualDaily != 0 || row.LimitsRevision != 0 ||
		!row.AccountRateReadAt.IsZero() || !row.AccountFailedAt.IsZero() {
		t.Fatalf("after the migration: %+v, %v", row, err)
	}
	now := time.Now()
	if _, err := st.UpdateSendControl(ctx, time.Second, func(r *store.SendControl) error {
		r.AccountMaxRate, r.AccountRateReadAt, r.ManualRate, r.ManualDaily, r.LimitsRevision = 14, now, 5, 20000, 2
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, oldUpdate, "paused", 120000, 70000.0); err != nil { // a replica of the old release
		t.Fatal(err)
	}
	if row, err = st.ReadSendControl(ctx); err != nil || row.AccountMaxRate != 14 || row.Cooldown != 2*time.Minute || row.AccountRateReadAt.IsZero() ||
		row.ManualRate != 5 || row.ManualDaily != 20000 || row.LimitsRevision != 2 {
		t.Fatalf("after a write of the old release: %+v, %v", row, err)
	}
}
