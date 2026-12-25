---
description: Apply the schema and upgrade to a new version.
---

# Migrations and upgrading

## Migrations

The schema lives in `deploy/migrations` and is **embedded in the binary**. It is managed with
[goose](https://github.com/pressly/goose).

```sh
openoutbox migrate
```

- It applies every pending migration and needs only `OPENOUTBOX_DATABASE_URL`.
- It uses a **direct** database connection, not a pooler.
- `serve` migrates by itself only with `OPENOUTBOX_AUTO_MIGRATE=true`, which suits a single machine. It runs the same
  migrations as `migrate`, before anything else, and also needs a direct connection: it is refused together with
  `OPENOUTBOX_DB_POOLER=1`. With several replicas, run `migrate` once as a separate step.
- Both hold a PostgreSQL advisory lock while they migrate, so two runs at once apply each migration only once; the
  second waits and then finds nothing to do. The log line `applied migrations` (`event` `db.migrated`) gives the
  version before and after and the number applied, `0` when the schema was current.
- Without `OPENOUTBOX_AUTO_MIGRATE`, `serve` against a database that is not migrated yet stops with "run
  `openoutbox migrate` first".

## Released images

Each release is published to GitHub Container Registry for `linux/amd64` and `linux/arm64`, with an SBOM and a
provenance attestation, and signed with cosign. There is no `latest` tag: pin a version.

```sh
docker pull ghcr.io/kodbrew/openoutbox:0.3.0
```

Check that an image was built by this repository's release workflow before you run it. This needs cosign v3 or later;
v2 cannot read the signature format and reports "no signatures found".

```sh
cosign verify ghcr.io/kodbrew/openoutbox:0.3.0 \
  --certificate-identity-regexp '^https://github.com/kodbrew/openoutbox/.github/workflows/release-image.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

## Upgrading

1. Take a backup of the database, and keep the token pepper with it.
2. Run the new version's `openoutbox migrate`.
3. Roll the replicas to the new version, one at a time.
4. Run `openoutbox admin noop` to check the image, the secrets and the database (optional).

With several replicas, a rolling restart is safe: a stopping leader releases its lease and another replica takes over.
Mail queued during the restart waits in PostgreSQL.

Read the release notes before you upgrade: a migration may need to run before the new code starts.

### Upgrading from 0.1.0 to 0.2.0

0.2.0 brings everything in the three sections below. Before them:

- **Back up the token pepper together with the database.** 0.2.0 keeps a fingerprint of the pepper in the database and
  refuses to start with a pepper that does not match it. A database backup is only usable with the pepper it was made
  with.
- **Keep `OPENOUTBOX_TOKEN_PEPPER` (or `_FILE`) set, unchanged.** The first start of 0.2.0 records its fingerprint
  (`pepper fingerprint recorded`). Do not remove the variable: on a database that already has tokens, suppressions or
  ACME keys, `serve` then refuses to start rather than generate a new pepper that would break them.
- Run `openoutbox migrate` with the 0.2.0 image (migrations `00012` to `00026`), or set `OPENOUTBOX_AUTO_MIGRATE=true`
  on a single machine.
- Then create the first admin on port 8081, as described below. Passwords need at least 12 characters.
- No variable is renamed or removed; `KBMAIL_` names are still read. The new ones are in
  [Configuration](/configuration/).
- To go back to 0.1.0, restore the database backup taken before the upgrade.

### Upgrading to the release with the admin UI

- `openoutbox serve` now also listens on `:8081` (`OPENOUTBOX_ADMIN_LISTEN`) for the admin UI. Check that nothing
  else on the host uses that port.
- The panel is reachable only where you publish that port. The shipped `compose.yaml` publishes it on `127.0.0.1`
  only; a firewall or your own compose file decides the rest. Publish it beyond the host only behind TLS or on a
  network you trust (see [Admin UI](/configuration/#admin-ui)).
- There is no default user and no default password. Open the panel within 15 minutes of starting the new release and
  create the first admin on its first-run screen (see the [quick start](/quick-start/#_3-create-the-first-admin)); if
  the time has passed, restart the container to open the screen again. Keep port 8081 private until then: anyone
  who reaches it first can create that admin.
- Run `openoutbox migrate` first: the panel's tables (users, sessions, audit log, settings) come with this release.
- **Domain checks now run on every install that sends through SES**, with or without `CLOUDFLARE_TOKEN` (earlier
  releases checked domains only with a token). Migration `00025` keeps every domain that is `ready` at the upgrade
  as it is: it becomes **check-only**. OpenOutbox never creates or changes its SES identity and writes no DNS record
  for it, and its status follows SES alone. So these setups stay ready: an identity with its own DKIM key (BYODKIM),
  Deterministic Easy DKIM, a legacy identity verified without DKIM, and a subdomain that sends under a verified
  parent domain's identity. A domain set ready by hand later (`admin domain-set` or the panel) becomes check-only
  too.
- A check-only domain becomes `broken` only when SES itself stops it: no identity for it or a parent domain
  (`identity_missing`), DKIM failed, or a MAIL FROM that makes SES refuse to send (`mail_from_rejects`, below).
- **MAIL FROM set to REJECT_MESSAGE.** An identity whose custom MAIL FROM has not succeeded and whose "behavior on MX
  failure" is REJECT_MESSAGE makes SES refuse every send. Such a domain is not `ready` (`mail_from_rejects`). On the
  identities OpenOutbox manages (Cloudflare mode) it sets USE_DEFAULT_VALUE; on the others, publish the MAIL FROM
  domain's MX record or change the setting in SES.
- Before the upgrade, `openoutbox admin domain-dns -domain <domain>` lists the records the checks look up for a
  domain.

### Upgrading to the release with the Reply-To policy

Migrations `00016` to `00020` add the MAIL FROM label, the default From, the Reply-To policy, and the MAIL FROM state
and conflicts of each domain. Nothing changes for existing applications until you change these settings:

- **Reply-To.** Every existing application is on the Reply-To mode `any`, so its requests are accepted as before. The
  admin UI marks these applications (`Reply-To: any`) and recommends a stricter mode; `sender_domains` suits most. New
  applications start on `sender_domains`: a request whose Reply-To is on another domain is refused with
  `reply_to_not_allowed`. See [Reply-To policy](/concepts/applications/#reply-to-policy).
- **MAIL FROM.** Every domain keeps `send.<DOMAIN>`. A manual domain whose existing SES identity uses another single
  label, or no custom MAIL FROM, gets that as its setting. Nothing is sent to SES by the upgrade.
- **MAIL FROM no longer holds a domain back.** A domain is `ready` once SES verified it and DKIM succeeded; a MAIL FROM
  that is pending, failing or failed no longer makes it `pending` or `broken` (SES sends with its own MAIL FROM domain
  meanwhile, unless the identity is set to REJECT_MESSAGE: see the admin UI notes above), and a manual domain no longer waits for its MAIL FROM records. So at the first check after the upgrade a
  domain that was held back only by its MAIL FROM (detail `mail_from_pending`, or a missing MAIL FROM record) becomes
  `ready` and sends again. Its MAIL FROM state shows as a badge; a `failed` one has a retry. See
  [MAIL FROM domain](/aws-setup/#while-ses-checks-it).
- **MAIL FROM names in use.** On Cloudflare, OpenOutbox no longer adds its SPF record at a MAIL FROM name that already
  has another SPF record, or anything at a name with another `MX` record; the domain's page names those records. A
  Cloudflare conflict there used to make the domain `broken` (`dns_conflict:<name>`); now only DKIM conflicts do.
- **Default From.** No application has one until you set it. A request that relies on a default the sender rules no
  longer allow is refused with `default_from_not_allowed`.
- **Sender rules.** A rule may now be `prefix*@domain`. A stored rule with a `*` at the end of its local part, which
  earlier releases read as an exact address, is read as a prefix rule.
- **Admin API.** Reserving an address that another application reserved is refused (`reserved_by_other`) instead of
  moving it; release it first. An exact rule for another application's reserved address is refused
  (`sender_reserved`). A rule that does not parse answers `invalid_rule`. The `admin reserve` command still moves a
  reservation.

### Upgrading to the release with rule priorities and test emails

Migrations `00021` to `00024` change nothing for existing applications until an admin uses the new settings:

- **Idempotency keys after 24 hours** (`00021`). A key is remembered for 24 hours, as documented. A key reused later now
  queues a new message; before, it failed with `unavailable`, which clients retried forever. The earlier message keeps
  its row without the key (`messages.idempotency_key` may now be empty).
- **Rule priorities** (`00022`). Every existing sender rule allows all three priorities. Once an admin limits one, a
  message the deciding rule does not allow is refused with `priority_not_allowed_for_sender` (SMTP `550 5.7.1`).
- **Stop snapshot** (`00023`). A reputation stop keeps the rates it saw. An application stopped before the upgrade has
  none; the panel shows its reason as before.
- **Domain purpose** (`00024`). No domain has one until an admin sets it; it only drives the panel's guidance.
- **Test email.** Admins can send test emails from the panel (at most 5 per admin per hour). They are live mail and
  count against the application's limits and reputation like its own.

### Upgrading from 0.2.x to 0.3.0

Migration `00027` adds the SES account's sending rate to the shared state, and `00028` the limits an admin sets by hand.
Run `openoutbox migrate` first, as always: replicas of the release before keep working next to the new schema.

- **The rate comes from SES.** Without `OPENOUTBOX_MAX_RATE`, the queue sent 12 recipients per second. Now queue and
  relay together send at the account's own rate, which may be higher or lower.
- **`OPENOUTBOX_MAX_RATE` covers the relay too, and never exceeds SES.** It was the queue's rate alone, with the relay's
  2 per second on top. Now it is the total, and a value above the SES rate is lowered to it.
- **`ses:GetAccount` is needed for the rate.** The documented policy has had it all along. Without the permission and
  without `OPENOUTBOX_MAX_RATE`, sending stays at **1 per second**. With the setting, the configured value is used as it
  is and the log has a warning. Until the new leader has read the account once, about 10 seconds after it starts to lead,
  the same rules apply.
- **Admins can set both limits by hand** under [Sending and limits](/concepts/ses-limits/#set-a-limit-by-hand). A manual
  value goes before the environment and never above SES. Nothing is set by the upgrade.
- **The daily limit is the SES quota as it is.** The 3% safety margin is gone.
- **Without the SMTP relay nothing is set aside for it.** If `OPENOUTBOX_SMTP_LISTEN` is not set, the queue's daily share
  grows by `OPENOUTBOX_RELAY_DAILY` (5000 by default). With the relay on, its share is now at most half of each limit.
- **Bulk waits at 80%.** Once the queue has used 80% of its daily share, bulk mail waits, and critical and
  transactional mail go on.
- **`OPENOUTBOX_MAX_RATE=0` stops the start.** Before, a rate of 0 stopped the queue. The same goes for any value of 0 or
  less, also of `OPENOUTBOX_ACCOUNT_DAILY`. Remove such a setting [in this order](#a-rate-or-daily-limit-of-0), or
  waiting mail goes out. The check runs before `OPENOUTBOX_AUTO_MIGRATE` changes the database. A value that is not a
  number is ignored as before, now with a warning.
- **Messages larger than the daily limit wait.** A message to more recipients than the queue's whole daily share stays
  queued until the limit is raised, and the others go on. Its page in the admin UI says why.
- **Dashboards and alerts:** every replica now reports `queue.depth` and `sender.state`. Take the maximum over the
  replicas, not the sum. See [Observability](/operations/observability/).
- While replicas of both releases run, the old ones keep their own fixed rates. Keep the rolling update short, or set
  `OPENOUTBOX_MAX_RATE` below the account's rate until it is done.

#### A rate or daily limit of 0

If `OPENOUTBOX_MAX_RATE` or `OPENOUTBOX_ACCOUNT_DAILY` is 0 or less, the server does not start. To remove the setting
without releasing the mail that waits, use the new version's image in this order:

1. `openoutbox migrate`
2. `openoutbox admin pause -by <name> -reason <text>`. It works with the setting still in place.
3. Remove the setting and start the server. Sending stays paused.
4. When the mail may go out, resume in the admin UI or with `openoutbox admin resume -by <name> -reason <text>`.

If nothing has to wait, remove the setting and start.

## Compatibility

- `OPENOUTBOX_` variables are preferred. `KBMAIL_` ones are still read.
- Tokens with the `kbmk_` and `kbms_` prefixes keep working.
- The API is also served under the earlier `kodbrew.mail.v1` service names.
