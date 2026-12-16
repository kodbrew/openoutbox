# Backlog

Known gaps, in no fixed order.

- **Compose runs the app as the database owner.** `compose.yaml` gives `migrate` and `openoutbox` the same Postgres
  superuser URL. Add an init script that creates an app role with `CONNECT` on the database, `USAGE` on the schema and
  `SELECT, INSERT, UPDATE, DELETE` on tables and `USAGE, SELECT` on sequences (the grants `internal/testdb/testdb.go`
  uses), and pass the owner URL only to `migrate`.
- **SMTP AUTH PLAIN without a user name.** An empty user name authenticates by the secret alone
  (`internal/store/store.go` token lookup, `internal/smtpsrv/smtpsrv.go` `Auth`). Require the token id as the user
  name.
- **Manual domains next to the Cloudflare automation.** With a Cloudflare token and `OPENOUTBOX_SENDER=ses`, every
  domain outside the token's Cloudflare account is marked `external` and stops sending, even when set to `ready` by
  hand. Allow manually managed domains alongside the automation.
- **Old product name in compatibility strings.** The sealed-secret line prefix `KBMAIL-SECRET-AGE` and the vault name
  `<app>.kbmail_<mode>_token` keep the earlier name so existing deploy scripts still work. Revisit with a migration
  path at P2.
