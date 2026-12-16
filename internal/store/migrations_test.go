package store_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/kodbrew/openoutbox/deploy"
	"github.com/kodbrew/openoutbox/internal/db"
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
