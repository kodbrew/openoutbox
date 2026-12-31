# Changelog

All notable changes to OpenOutbox are listed here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow [Semantic Versioning](https://semver.org/).

The server image (`ghcr.io/kodbrew/openoutbox`), the Go SDK (`github.com/kodbrew/openoutbox/sdk/openoutbox`) and the
npm package (`@openoutbox/node`) are listed here; the Kotlin SDK has its own [changelog](sdk/kotlin/CHANGELOG.md). Each
has its own tag and may be released on its own; see [Releasing](docs/development/releasing.md).

## [Unreleased]

## [0.3.1] - 2026-12-31

Server only: the 0.3.0 server built with a newer Go. No migrations and no changed settings. The SDKs do not change.

### Security

- The image is built with Go 1.27.5 instead of 1.27.4, which fixes six vulnerabilities in the standard library:
  [GO-2026-7037](https://pkg.go.dev/vuln/GO-2026-7037), [GO-2026-7038](https://pkg.go.dev/vuln/GO-2026-7038),
  [GO-2026-7039](https://pkg.go.dev/vuln/GO-2026-7039), [GO-2026-7049](https://pkg.go.dev/vuln/GO-2026-7049),
  [GO-2026-7051](https://pkg.go.dev/vuln/GO-2026-7051) and [GO-2026-7052](https://pkg.go.dev/vuln/GO-2026-7052).
  They are in `net/http`, `net/http/httputil`, `mime/multipart` and `encoding/json`; most let crafted input use too much
  memory or CPU.

### Changed

- The AWS SDK for Go and the panel's build image (Node 26.15.1) are updated.

## [0.3.0] - 2026-12-25

Server: the sending rate and the daily limit come from the SES account, and admins can set both by hand; a replica that
hangs no longer stops the queue; the admin panel works on a phone. Upgrading from 0.2.x needs two migrations (`00027`,
`00028`), and some settings work differently: read
[Upgrading](docs/operations/upgrading.md#upgrading-from-02x-to-030) first. The SDKs do not change.

### Changed

- **The sending rate comes from the SES account.** The leader reads it with the 24-hour quota (`ses:GetAccount`, every
  15 minutes) and every replica applies it without a restart. Without `OPENOUTBOX_MAX_RATE`, the rate was a fixed 12 and
  is now the account's own; **without the `ses:GetAccount` permission it stays at 1 per second**. With the setting, the
  value is now an upper cap for queue and relay together, and never goes above a known SES rate.
- **Queue and relay share one rate, and take turns.** On all replicas together they stay within the SES rate in any
  single second, also while the leader changes. Before, each had its own bucket with bursts, and their sum could pass the
  rate. A message books its turn when it asks, so neither a busy queue nor a large message can hold the other side up.
- **The daily limit is the SES quota as it is**, without the 3% margin. An unlimited quota (`-1`) sets no limit.
- The relay's shares (`OPENOUTBOX_RELAY_RATE`, `OPENOUTBOX_RELAY_DAILY`) are taken out only when the relay is on
  (`OPENOUTBOX_SMTP_LISTEN`), and are at most half of each limit. Without the relay, the queue's daily share grows by
  `OPENOUTBOX_RELAY_DAILY`.
- Bulk mail also waits once the queue has used 80% of its daily share.
- A warm-up lasts at least 30 seconds, also at a rate of 1 per second or less.
- **`OPENOUTBOX_MAX_RATE` or `OPENOUTBOX_ACCOUNT_DAILY` of 0 or less stops the start**, before any migration. In earlier
  releases a rate of 0 stopped the queue. To keep that mail waiting, run `openoutbox migrate`, then
  `openoutbox admin pause`, and only then remove the setting and start. A value that is not a number is ignored, now with
  a warning.
- When little is left of the daily limit, only messages that do not fit wait; smaller ones go on, also before a more
  urgent one that does not fit. A message to more recipients than the whole daily share waits until the limit is raised,
  and its page in the admin UI says so.
- A message that waited more than 24 hours for a limit or a pause still gets its retries when SES fails for now.
- The relay's bounce reports wait for their turn and count in the daily limit.
- `queue.depth` and `sender.state` are reported by every replica and not only by the leader, every 15 seconds. The names
  and attributes stay; **take the maximum over the replicas, not the sum**. A replica that cannot read them reports
  nothing. Before, a former leader went on reporting its last values.
- `GET /admin/api/sending` describes both limits under `limits` and the use under `usage`; `max_rate`, `rate_factor` and
  `quota` are gone.

### Added

- **Limits set by hand.** Admins can set the rate and the daily limit under **Sending and limits**, or with
  `openoutbox admin limit-set`, and go back to automatic. A manual value applies on every replica without a restart, goes
  before the environment, and never above a known SES limit. Changes are audited (`sending.limit`).
- **Sending and limits** shows the SES limit, the value that applies and why, and the last read from SES, also when it
  failed.
- Metric `queue.oldest_age`: how long the oldest message of a priority has been due and not finished, in seconds. Every
  replica reports it, also when the sender hangs. The docs have an example alert.
- A warning in the log, `message.sent_not_recorded`, when SES took a message that had been marked `failed` before that
  could be recorded, or that had already gone out under another SES id.
- Metrics `sender.daily_usage`, `sender.daily_used` and `sender.daily_limit`, with an example alert at 80%.

### Fixed

- A message that has to wait longer than two seconds for the rate no longer goes back and forth between the queue and
  the sender in a tight loop.
- A message is no longer lost when the database goes away while it waits for the rate, or right after SES refused it for
  now. It stayed in `sending` and failed five minutes later, although it was never sent; a relayed one was answered `250`
  on the mail server's next try. For relayed mail one case remains: the server stops, or the database stays away for more
  than five minutes, right after SES refused it.
- A leader that was frozen for longer than its lease no longer puts a message back that the new leader is sending, which
  sent it twice.
- **A replica that froze or lost its network while it recorded a message as sent could stop the whole queue** five minutes
  later, for as long as its connection lived: the leader waited for the locked row, and so did the next one. The record is
  now one statement, the sweep and the sender pass by a message that someone holds, and every database call of the sender
  has a time limit. This was also in earlier releases.
- **A very long queue, or very much mail in the last 24 hours, no longer slows down every message.** The sender read the
  whole queue and the whole day again for each one. Now it looks up only the message that is next, by application and
  priority, and reads the day once. When a lookup is still too slow, the other priorities go on.
- A message whose delivery event came before the sender had recorded it as sent now counts in the daily use.
- When the database does not answer while a relayed message is recorded as sent, the mail server gets its `250` after 5
  seconds at most, and the record is tried again for 5 minutes, as long as the server runs. Before, both waited without a
  limit.
- The docs said that a message is never sent twice. OpenOutbox sends at least once: a call to SES that gets no answer
  within 30 seconds, or during which the process was frozen, is tried again, and SES may get the message twice. The
  behaviour did not change; see [Retries](docs/concepts/retries.md#at-least-once).
- A replica that vanishes while it changes the shared sending state no longer blocks the others until its connection
  times out.

### Admin panel

- Every page works on a phone. Tables turn into cards when there is no room for their columns, with every value and its
  label; before, tables ran out of the screen, and on "Sending and limits" the whole page did.
- Long addresses, domains and ids wrap instead of running out of their box, in panels, dialogs and lists.
- On touch screens, buttons, menus, lists and pagers are at least 40 px high, and text fields have 16 px text, so iOS
  does not zoom the page. On a low screen, such as a phone on its side with its keyboard open, the whole dialog scrolls.
- On a wide screen a row's state (status, reputation, mode, reason) is near the front and in view without scrolling
  sideways, also with long names. Tables with values of ordinary length fit from 1280 px.
- An address breaks before its "@" when a line of it does not fit instead of being cut.
- When a list or a page cannot be read again, after a change or with "Load older", its rows and open forms stay, with the
  error above them or beside the button. Before, the error replaced them.
- A closed dialog gives the keyboard focus back to the button that opened it, and in a low dialog the control that gets
  the focus scrolls into view.
- A message without a subject says so in the list ("No subject", "Subject cleared"), and its subject is the link.
- The volume chart no longer cuts numbers of six digits on its axis.
- CI opens every page and dialog in a browser from 360 px to 1440 px and fails when something does not fit, a table
  loses a value on a phone, or a row's state is out of view.

## [0.2.3] - 2026-12-25

Server: recipients see the sender's display name again. Upgrading from 0.2.2 needs no migration and no configuration
change: roll out the new image. The SDKs do not change.

### Fixed

- **The sender's display name reaches the recipient.** The message had it, but the SES request named the bare address
  only, and SES replaces the message's `From` header with the address in the request. Mail sent through the API, over
  SMTP submission and through the relay arrived with an address and no name. Applications change nothing.

### Changed

- **Relay: the `From` address of the message is kept.** For the same reason, a relayed message whose `From` address
  differs from its envelope sender (`MAIL FROM`) arrived with the envelope sender as `From`. Now the recipient sees the
  `From` the client wrote. Both addresses still have to pass the application's sender rules. SES checks the `From`
  address too: its domain must be verified in SES, or SES refuses the message.

### Added

- `openoutbox admin app-from-name -app <slug> -name <name>` sets an application's default display name without the admin
  UI, for example from a deployment job. The name is used when a request, or an SMTP message, names none.

## [0.2.2] - 2026-12-19

Server: the domain checks can resolve DNS over HTTPS (`OPENOUTBOX_DNS_DOH_URL`), for hosts whose only way out is an
HTTPS proxy. Upgrading from 0.2.1 needs no migration and no configuration change: roll out the new image. The SDKs
0.3.0 and the Kotlin SDK, released the same day, are listed in this section too.

### SDKs 0.3.0 (Go, npm, Kotlin)

The three SDKs now share names, defaults, error reasons, the retry policy and the `https` rule. The npm package and the
Go SDK go from 0.2.1 to 0.3.0, the Kotlin SDK from 0.1.0 to 0.3.0 (its own [changelog](sdk/kotlin/CHANGELOG.md)). The
server does not change. These are breaking changes for SDK users; the API on the wire is the same.

> **Security:** Go SDK before 0.3.0 followed redirects. On a same-host https→http redirect, or a redirect to a subdomain, it sent the API key (and on 307/308 the message body) in cleartext. Upgrade. 0.3.0 refuses every redirect in all SDKs.

#### Breaking: `https` only, unless you opt in

`baseUrl` must use `https`, because the token travels in the `Authorization` header of every request. Plain `http` is
accepted only for `localhost`, `127.0.0.1` and `::1`, or with an explicit opt-in, the same rule the Kotlin SDK already
had. **If you call OpenOutbox over plain `http` on a private network** (for example `http://openoutbox:8080` on a
container network), add the opt-in or the client refuses to start:

- npm: `new OpenOutbox({ apiKey, baseUrl: 'http://openoutbox:8080', allowInsecureHttp: true })`
- Go: `openoutbox.New(openoutbox.Config{APIKey: key, BaseURL: "http://openoutbox:8080", AllowInsecureHTTP: true})`
- Kotlin: `OpenOutbox("http://openoutbox:8080", key, allowInsecureHttp = true)` (unchanged)

The error says so: `openoutbox: baseUrl must use https, got "http://openoutbox:8080". Plain http is allowed only for
localhost, 127.0.0.1 and ::1, or when you opt in with allowInsecureHttp: true (for a private network only).` `baseUrl`
is now required in the npm package and the Go SDK; the old default `http://openoutbox:8080` is gone.

#### Breaking: npm package `@openoutbox/node`

- Needs Node.js 20.3 or newer (was 20): the `signal` option uses `AbortSignal.any`.

| 0.2.x | 0.3.0 |
|---|---|
| `Mail` | `OpenOutbox` |
| `MailError` (`name` `'MailError'`) | `OpenOutboxError` (`name` `'OpenOutboxError'`) |
| `MailOptions` | `OpenOutboxOptions` |
| `DEFAULT_BASE_URL` | removed; `baseUrl` is required |
| `mail.events(cursor, limit)` returning `{ events, cursor }` | `mail.listEvents(cursor, limit)` returning `EventPage` `{ events, nextCursor }` |
| options were not checked | `timeoutMs` must be finite and above 0, `retries` a whole number ≥ 0, `retryBaseMs` finite and ≥ 0; otherwise `invalid_argument` / `invalid_config` |
| an unknown status leaked as a raw string | `Status` has `'unknown'`; an absent status is `'queued'` |
| a `send` answer without `messageId` counted as success | `internal` / `invalid_response`, not retried |

`parseAddress`, `AddressInput`, `Message`, `SendResult`, `MailEvent` and the other types keep their names.

#### Breaking: Go SDK

| 0.2.x | 0.3.0 |
|---|---|
| `New(cfg) *Client` | `New(cfg) (*Client, error)`: it checks the API key's shape and `BaseURL` up front |
| `Config.BaseURL` default `http://openoutbox:8080` | required |
| `Retries: -1` (undocumented) to switch retries off | `DisableRetries: true`; a negative `Retries` is an error |
| `DefaultBaseURL` | removed |
| `Result` | `SendResult` |
| `Events(ctx, cursor, limit) ([]Event, string, error)` | `ListEvents(ctx, cursor, limit) (EventPage, error)` with `Events` and `NextCursor` |
| `Event.ID` | `Event.EventID` |
| `ListEvents` error returned an empty cursor | the error comes with `EventPage{NextCursor: cursor}`, the cursor you passed |
| an unknown or zero status was `""` | zero is `"queued"`, unknown is `"unknown"` |
| a time that did not parse became the zero time | `internal` / `invalid_response` |
| a `Send` answer without a message id counted as success | `internal` / `invalid_response`, not retried |
| network error: `Reason` was the raw Go error text | `Code` `unavailable`, `Reason` `unreachable`; an `HTTPClient` timeout is `deadline_exceeded` / `timeout` |
| the caller's `ctx` ending looked like an outage (`unavailable`, `Unavailable` true) | `Code` `canceled`, `Reason` `canceled` or `deadline_exceeded`, never retried, `errors.Is(err, context.Canceled)` holds |

#### Breaking: every SDK

- **Redirects are never followed.** A 3xx answer is an error with code and reason `http_<status>` (for example
  `http_307`) and is not retried. The npm package used to follow them (resending the body on 307/308, and a 302 that
  ended in `{}` counted as a success); the Go SDK too (see the Security note). Kotlin never followed them.
- **HTTP errors without a Connect error body** map the way connect-go maps them, with reason `http_<status>`: 400
  `internal`, 401 `unauthenticated`, 403 `permission_denied`, 404 `unimplemented`, 429/502/503/504 `unavailable`
  (retried), anything else `unknown` (retried). The npm package and the Kotlin SDK used to give code `http_<status>`
  (or `unavailable` for 5xx).

#### Added

- npm: `getMessage(messageId)`, like the Kotlin SDK. `VERSION`. Every call takes `{ signal }` (`CallOptions`): an
  aborted signal ends the call and its retries with `canceled` / `canceled` (or `deadline_exceeded` for an
  `AbortSignal.timeout` signal), like a cancelled context in Go.
- Go: `Message.Headers` (`List-Unsubscribe`, `List-Unsubscribe-Post`, `List-Id`) and `Message.BypassSuppression`, so
  Go applications can send one-click unsubscribe headers; `GetMessage(ctx, messageID)`; `Version`,
  `DefaultRetries`, `DefaultRetryBase`, `DefaultTimeout`; doc comments on every exported name.
- Every SDK sends `User-Agent: openoutbox-node/<version>`, `openoutbox-go/<version>` or `openoutbox-kotlin/<version>`.

#### Fixed

- npm: `listEvents` (formerly `events`) fills a field the server leaves out (such as an empty `detail`) with `''`
  instead of returning `undefined`, as its types always said.
- npm: a 2xx answer that is not JSON (a proxy's page, a wrong `baseUrl`) is `internal` / `invalid_response` and is not
  retried. It used to be retried four times and reported as `unavailable` / `unreachable`.
- Go: `ListEvents` returns the cursor you passed when there are no new events, like the other SDKs.
- Retry backoff has ±20 % jitter in every SDK, so clients that failed together do not retry in step.
- npm: attachments are base64-encoded with `Buffer` when it is there (faster for large files).
- npm: CI type-checks the tests too (`npm run typecheck`).
- Error messages about `baseUrl` leave out a `user:password@` part in every SDK.

#### Security

- Go SDK before 0.3.0 followed redirects. On a same-host https→http redirect, or a redirect to a subdomain, it sent the API key (and on 307/308 the message body) in cleartext. Upgrade. 0.3.0 refuses every redirect in all SDKs.
- Go: `Config` hides the API key from `fmt` (`%v`, `%+v`, `%#v`, `%s`), `encoding/json` (`json:"-"`) and `log/slog`
  (`LogValue`), and `Client` no longer keeps it in a field. fmt cannot call methods on unexported fields, so a
  `Config` kept in an unexported field of your own struct is still printed as is by `%v`.
- npm and Go refuse a plain `http` `baseUrl` unless the host is loopback or you opt in (see above).

#### npm package `openoutbox`

The old unscoped name stays a stub that throws on import. Its description and deprecation text are now "Moved to
@openoutbox/node".

### Added

- Server: `OPENOUTBOX_DNS_DOH_URL` sends the domain checks' DNS lookups (TXT, CNAME, MX) to a DNS-over-HTTPS server
  through `HTTPS_PROXY`, for hosts without direct DNS. Unset, the system's resolver is used as before. See
  [Running without direct DNS](docs/operations/production.md#running-without-direct-dns).
- **Kotlin/JVM SDK**, `com.kodbrew:openoutbox` (`sdk/kotlin`), for Kotlin and Java on Java 11 or newer: `send`,
  `getMessage`, `listEvents`, `getSuppression`, `removeSuppression` and `getIdentity`, with a blocking client for Java.
  It behaves like the TypeScript SDK (retries with the same idempotency key, one exception type) and accepts only
  `https` outside localhost. It has its own version and tag, `sdk-kotlin-vX.Y.Z`; 0.1.0 is on Maven Central.

### Fixed

- Server: on a host whose only way out is an HTTPS proxy, a domain's page said "The DNS lookup failed; try again"
  because the record lookups needed direct DNS. Set `OPENOUTBOX_DNS_DOH_URL`. The reason of a failed lookup is now
  logged (`domain.dns_lookup_failed`).

## [0.2.1] - 2026-12-18

Two read calls for integrations, `GetSuppression` and `GetIdentity`, and a fix for the admin setup-link preview.
Upgrading from 0.2.0 needs no migration and no configuration change: roll out the new image.

### Added

- **`MailService.GetSuppression`**: tells an application whether an address is suppressed and why, so it can show
  "suppressed, and why" in its own admin. One entry per sender domain with `sender_domain`, `reason`, `created_at`
  and `expires_at` (RFC 3339; empty when permanent); an empty list when the address is not suppressed. Scope `read`,
  test or live token. It covers only the caller's own sender domains, the same ones `RemoveSuppression` may touch:
  entries of shared domains and of other applications are never returned. Expired temporary entries are left out.
  The Go SDK has `GetSuppression`, the npm package `getSuppression`.
- **`MailService.GetIdentity`**: tells an integration who its token is, so a settings page can show the application
  and let an operator pick a From address. It returns the application (`slug`, `name`), the token's `mode` (`live` or
  `test`) and `scopes` (as stored), the application's `default_from` (unset when there is none) and its `senders`:
  every sender rule, exact and `*@domain` or prefix rules, with the domain's `status` and `detail` and `sendable`
  (the domain is ready and the rule allows the address: the same check `Send` makes). An exact address reserved for
  another application is left out. Scope `read`, test or live token; only the token's own application is described.
  The Go SDK has `GetIdentity`, the npm package `getIdentity`.
- **Go SDK `RemoveSuppression`**: the Go client now has the call the npm package already had (`removeSuppression`),
  so both SDKs cover reading and lifting a suppression. Needs a live token with scope `suppressions:write`.

### Security

- Admin UI: the setup-link preview (`POST /admin/api/session/setup/peek`) answers 403 when password sign-in is off,
  like the setup itself, and a wrong link counts against the client and the link (10 per link, 30 per client per
  10 minutes). A valid link is not counted, so reloading the setup page does not use it up.

## [0.2.0] - 2026-12-17

The release with the admin panel. It also adds a generated token pepper, automatic migrations, manual-DNS sender
domains, a Reply-To policy and per-rule priorities, and publishes the SDKs as their own packages.

### Upgrading from 0.1.0

Read this before you roll out 0.2.0. The full text is in
[Migrations and upgrading](docs/operations/upgrading.md).

1. **Back up the database, and the token pepper together with it.** From 0.2.0 on, the database keeps a fingerprint of
   the pepper, and a server whose pepper does not match it refuses to start. A database backup is only usable together
   with the pepper it was made with, so store and restore them as a pair.
2. **Keep `OPENOUTBOX_TOKEN_PEPPER` (or `_FILE`) set, unchanged.** On the first start of 0.2.0 the server records the
   fingerprint of the pepper it was given (log line `pepper fingerprint recorded`, event
   `pepper.fingerprint_recorded`). Do not remove the variable: generation is meant for new installs only. If it is
   removed on a database that already has tokens, suppressions or ACME keys, `serve` refuses to start instead of
   generating a new pepper that would break them; set the variable again.
3. **Run the migrations** (`00012` to `00026`) before the new code starts: `openoutbox migrate` with the 0.2.0 image,
   once, over a direct database connection. Or set `OPENOUTBOX_AUTO_MIGRATE=true` and let `serve` apply them at start,
   under a database lock (single machine; refused together with `OPENOUTBOX_DB_POOLER=1`). Without either, 0.2.0 stops
   with "run `openoutbox migrate` first".
4. **Port 8081 is new.** `serve` now always opens the admin panel on its own listener, `:8081`
   (`OPENOUTBOX_ADMIN_LISTEN`). Check that nothing else on the host uses that port. Publish it on `127.0.0.1` only,
   or keep it behind a VPN or SSH tunnel, until the first admin exists. The shipped `compose.yaml` does this.
5. **Create the first admin on the first-run screen.** There is no default user and no default password. Within 15
   minutes of the start, open `http://<server>:8081/admin/`. A server without users shows **Create the first admin**.
   Until that admin exists, anyone who reaches port 8081 can create it. The screen opens only by an IP address,
   `localhost` or over `https`. After 15 minutes it says "Setup timed out"; restart the container to open it again.
   On Docker Swarm, see "First admin on Docker Swarm" in [Running in production](docs/operations/production.md).
6. **Passwords need at least 12 characters**, for the first admin and every later user.
7. **Environment variables.** Nothing is renamed or removed. The `KBMAIL_` prefix and `KB_ENV=development` are still
   accepted. `OPENOUTBOX_` wins when both are set. The new variables are listed under "Added".
8. **Check what changes for your domains and applications** (listed under "Changed"). If you send through SES, domain
   checks now also run without a Cloudflare token. Domains that are `ready` at the upgrade become check-only and stay
   ready. New applications start on a stricter Reply-To policy. Sender rules ending in `*` are now prefix rules.
9. **Optional:** mount a volume on `/var/lib/openoutbox` (`OPENOUTBOX_DATA_DIR`). It is needed only when the server
   generates its own pepper. An install that sets the pepper explicitly does not need it. The shipped `compose.yaml`
   now declares the `openoutbox-data` volume.

To go back to 0.1.0, restore the database backup you took before the upgrade. The 0.1.0 binary does not know the new
schema.

### Added

- **Admin panel** on `:8081` (`/admin/`). It has pages for applications, sender rules and reserved addresses, sender
  domains with their DNS records, tokens, messages with their events, reputation and suppressions, sending
  pause/resume, retention settings, users and the audit log. There are two roles, admin and viewer. Every change is
  audited. The JSON API behind it is at `/admin/api/`.
- **First-run setup screen.** The first admin is created in the browser. No command is needed.
- **Single sign-on** for the panel with any OpenID Connect provider (`OPENOUTBOX_OIDC_*`). It can map an admin group,
  create users at their first sign-in and turn off password sign-in (`OPENOUTBOX_ADMIN_AUTH_LOCAL=false`).
- **Test emails** from the panel (**Send test email** on an application's page, at most 5 per admin per hour). They are
  live mail and count against the application's limits and reputation.
- **Generated token pepper.** Without `OPENOUTBOX_TOKEN_PEPPER`, `serve` generates one on its first start against a
  fresh database. It keeps the pepper in `OPENOUTBOX_DATA_DIR/token_pepper` (mode 0600). The database keeps only a
  fingerprint, and every start (`serve` and the admin commands) checks the pepper against it.
- **`OPENOUTBOX_AUTO_MIGRATE=true`**: `serve` applies pending migrations before it starts. Migrations, whether by
  `migrate` or at start, now hold a PostgreSQL advisory lock, so replicas starting together apply each one once.
- **Manual DNS mode for sender domains.** Domains outside the Cloudflare token's account are checked too. OpenOutbox
  creates the SES identity and shows the records you publish. `openoutbox admin domain-dns -domain <d>` prints them,
  with what public DNS has for each.
- **MAIL FROM label per domain** (default `send`, or off), with its state and conflicts shown in the panel.
- **Default From and default display name per application**, used when a request or an SMTP message has none.
- **Reply-To policy per application**: `any`, `sender_domains`, `domains` or `none`. It applies to the API and to the
  SMTP relay (`Reply-To`, `Mail-Reply-To`, `Mail-Followup-To`).
- **Allowed priorities per sender rule.** A message the deciding rule does not allow is refused with
  `priority_not_allowed_for_sender` (SMTP `550 5.7.1`).
- **Prefix sender rules**: `prefix*@domain`.
- **Domain purpose** (panel guidance only), and a snapshot of the rates that caused a reputation stop.
- **Retention settings at runtime.** The panel can override the retention mode and the four periods. The new variables
  `OPENOUTBOX_RETENTION_CONTENT_DAYS`, `_HASH_DAYS`, `_ROWS_DAYS` and `_SUPPRESSION_DAYS` set the periods; their
  defaults are the 0.1.0 periods.
- **`openoutbox user password-link -email <e>`** prints a one-time link to set or reset a user's password, for a sole
  admin who is locked out.
- **Go SDK as its own module**, `github.com/kodbrew/openoutbox/sdk/openoutbox`, tagged `sdk/openoutbox/vX.Y.Z`. The
  import path is unchanged.
- **TypeScript SDK on npm as `@openoutbox/node`.** The unscoped name `openoutbox` is a deprecated stub that points to
  it.
- In both SDKs, `from` is optional when the application has a default From.
- New environment variables: `OPENOUTBOX_AUTO_MIGRATE`, `OPENOUTBOX_DATA_DIR`, `OPENOUTBOX_ADMIN_LISTEN`,
  `OPENOUTBOX_ADMIN_PUBLIC_URL`, `OPENOUTBOX_ADMIN_SESSION_TTL`, `OPENOUTBOX_ADMIN_AUTH_LOCAL`,
  `OPENOUTBOX_ADMIN_TRUSTED_PROXIES`, `OPENOUTBOX_OIDC_ISSUER`, `OPENOUTBOX_OIDC_CLIENT_ID`,
  `OPENOUTBOX_OIDC_CLIENT_SECRET`, `OPENOUTBOX_OIDC_SCOPES`, `OPENOUTBOX_OIDC_GROUPS_CLAIM`,
  `OPENOUTBOX_OIDC_ADMIN_GROUP`, `OPENOUTBOX_OIDC_AUTO_CREATE`, `OPENOUTBOX_OIDC_LINK_EXISTING`,
  `OPENOUTBOX_OIDC_BUTTON_LABEL`, `OPENOUTBOX_RETENTION_CONTENT_DAYS`, `OPENOUTBOX_RETENTION_HASH_DAYS`,
  `OPENOUTBOX_RETENTION_ROWS_DAYS`, `OPENOUTBOX_RETENTION_SUPPRESSION_DAYS`. Each also has the `_FILE` form and the
  `KBMAIL_` prefix. See [Configuration](docs/configuration.md).
- New log events: `admin.*` (sign-in, first run, audit), `db.migrated`, `pepper.generated`,
  `pepper.fingerprint_recorded`, `domain.identity_*`, `domain.mail_from_*`, `dns.mail_from_in_use`.

### Changed

- **Domain checks run on every install that sends through SES**, with or without `OPENOUTBOX_CLOUDFLARE_TOKEN`. In
  0.1.0 they ran only with a token. For a registered domain that is not ready, the leader now creates a missing SES
  identity. Migration `00025` makes every domain that is `ready` at the upgrade **check-only**: OpenOutbox never
  creates or changes its identity and writes no DNS record for it, and it stays ready while SES keeps it verified.
  This covers BYODKIM, Deterministic Easy DKIM, a legacy identity without DKIM and a subdomain under a verified parent.
- **A domain is ready once SES verified it and DKIM succeeded.** A pending or failed MAIL FROM no longer holds it back.
  A domain held back only by its MAIL FROM becomes `ready` at the first check after the upgrade. The exception is an
  identity whose MAIL FROM is set to REJECT_MESSAGE on MX failure: it is not ready (`mail_from_rejects`).
- On Cloudflare, OpenOutbox no longer writes its SPF or MX record at a MAIL FROM name that already has another one. A
  conflict there no longer makes the domain `broken`; only DKIM conflicts do.
- **Reply-To.** Existing applications are set to `any`, so they behave as before. New applications start on
  `sender_domains`: a Reply-To on another domain is refused with `reply_to_not_allowed`.
- **Sender rules.** A stored rule whose local part ends in `*` was an exact address in 0.1.0 and is now a prefix rule.
- **Idempotency keys expire after 24 hours, as documented.** A key reused later now queues a new message. In 0.1.0 it
  failed with `unavailable`, which clients and SMTP relay retries repeated forever.
- The image exposes `8080`, `8081` and `587`, and has `/var/lib/openoutbox` (owned by uid 65532, mode 0700) for the
  data directory.
- The TypeScript SDK's package name is `@openoutbox/node`. Change `import ... from 'openoutbox'` to
  `'@openoutbox/node'`.
- Go SDK users who depended on the root module `github.com/kodbrew/openoutbox` for the SDK package now get it from
  the SDK module: `go get github.com/kodbrew/openoutbox/sdk/openoutbox@v0.2.0`. If `go` reports an ambiguous import,
  remove the root module from your `go.mod` or upgrade it.
- The image is built with Go 1.27.4, with updated Go dependencies.

### Fixed

- A reused idempotency key older than 24 hours no longer fails forever with `unavailable` (#11).
- A domain no longer stays `pending` or `broken` because of its MAIL FROM alone.

### Security

- **Pepper check at every start.** A pepper that does not match the database's fingerprint is refused before
  anything uses it, so a wrong pepper can no longer silently break every token and sealed secret.
- **No new pepper over existing data.** A database that already holds tokens, suppressions or ACME keys but no
  fingerprint never gets a generated pepper: the start is refused until the original one is set.
- The first-run screen is guarded against DNS rebinding. It answers only over `https`, through a trusted proxy, or to
  an IP address or `localhost` host. It accepts one admin only, within 15 minutes of the start, and is rate limited
  per client address. It logs at `WARN` when it opens and when the admin is created.
- Panel sessions: `__Host-` `Secure` cookies over `https`, an idle timeout (`OPENOUTBOX_ADMIN_SESSION_TTL`), a hard
  cap of 30 days with a password and 12 hours with single sign-on, same-origin checks on every change, and a sign-in
  rate limit. `X-Forwarded-*` headers are trusted only from `OPENOUTBOX_ADMIN_TRUSTED_PROXIES`.
- Release images, the Go SDK and the npm package are built and published by tag-triggered workflows. Only admins can
  create those tags, and nobody can move or delete them. npm releases after the first use trusted publishing with
  provenance.

### Docs

- The documentation site moved to VitePress, with drawn diagrams. Its URLs are unchanged. It now deploys only from a
  release tag, so it always describes the released image.
- New quick start: run the published image, create the first admin, an application and a token, and queue a first
  message, without an AWS account.
- New pages: Running in production (including the first admin on Docker Swarm), Troubleshooting (pepper, first run,
  locked-out admin), Releasing and Repository settings. The Go and TypeScript SDK guides cover the new packages.
- The configuration reference lists every variable above. The upgrading page covers 0.1.0 to 0.2.0.

## [0.1.0] - 2026-12-16

First public release: a self-hosted mail sending service on Amazon SES, with a gRPC/JSON API, SMTP submission and
relay, per-application sender rules, limits and reputation stops, feedback through SNS and SQS, suppressions,
retention, and OpenTelemetry. Image `ghcr.io/kodbrew/openoutbox:0.1.0`, multi-platform, signed with cosign, with an
SBOM and a provenance attestation.

[Unreleased]: https://github.com/kodbrew/openoutbox/compare/v0.3.1...HEAD
[0.3.1]: https://github.com/kodbrew/openoutbox/compare/v0.3.0...v0.3.1
[0.3.0]: https://github.com/kodbrew/openoutbox/compare/v0.2.3...v0.3.0
[0.2.3]: https://github.com/kodbrew/openoutbox/compare/v0.2.2...v0.2.3
[0.2.2]: https://github.com/kodbrew/openoutbox/compare/v0.2.1...v0.2.2
[0.2.1]: https://github.com/kodbrew/openoutbox/compare/v0.2.0...v0.2.1
[0.2.0]: https://github.com/kodbrew/openoutbox/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/kodbrew/openoutbox/releases/tag/v0.1.0
