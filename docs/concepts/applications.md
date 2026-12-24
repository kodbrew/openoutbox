---
description: An application is the unit that owns sender rules, limits, tokens and reputation.
---

# Applications

Every piece of software that sends mail through OpenOutbox is an **application**. You create one with
[`admin app-create`](/admin-commands/). An application has:

| Setting | Meaning |
|---|---|
| Slug and name | The slug is the identifier used in commands, logs and metrics. |
| Max priority | The highest class the application may use: 1 critical, 2 transactional, 3 bulk. A request above it is lowered to it. |
| Default priority | The class used when a request names none. |
| Weight | The application's weight in the [fair queue](/concepts/priorities/). Default 1. |
| Hourly limit | Messages per hour. Default 1000. |
| Daily limit | Messages per day. Default 10000. |
| Acts for | Other applications this one may send on behalf of (a platform application). |
| Default From | The address used when a request has no From address. Empty: none. |
| Default display name | The name used when a request's From, or an SMTP message's `From` header, has no name. |
| Reply-To mode | Which Reply-To addresses requests may set: `any`, `sender_domains` (default), `domains` or `none`. |

A display name is sent only when the encoded `From` value fits 320 characters; a longer one goes out as the bare
address. Letters such as `ş` or `é` take six characters each when encoded, so keep a name with many of them under about
35 characters.

The default From, the display name (also with [`admin app-from-name`](/admin-commands/)) and the Reply-To mode are set in the admin UI (the application's page) or with the
admin API (`PATCH /admin/api/apps/<slug>`), and every change is in the audit log.

![The Applications page: four applications (accounts, billing, newsletter and shop) with their sender addresses, hourly and daily limits, highest priority and 24-hour reputation. Newsletter is marked stopped.](/screenshots/applications-list.webp)

The applications with their limits, priorities and 24-hour reputation. {.oo-caption}

## Sender rules

An application may only send from addresses its rules allow. A rule has one of three forms:

| Rule | Allows |
|---|---|
| `local@domain` | That one address. |
| `*@domain` | Every address of the domain (not its subdomains). |
| `prefix*@domain` | Every address of the domain whose local part starts with the prefix, for example `noreply-*@example.com` allows `noreply-orders@example.com` and `noreply-@example.com`, not `noreply@example.com`. |

A prefix is not empty, starts with a letter or a digit and uses only letters, digits and `.` `_` `+` `-`. A `*` anywhere
else is refused. Rules are not case-sensitive. Add one with `admin rule-add` or on the application's page in the admin
UI.

A message is refused when the sender is not allowed (`sender_not_allowed`). Three more things can stop it:

- **Reserved addresses.** `admin reserve` gives an address to one application, so no other application can use it
  (`sender_reserved`), whichever of its rules matches the address: exact, domain or prefix. The admin UI and API do not
  add an exact rule for an address another application reserved (`sender_reserved`), and do not move a reservation
  from one application to another (`reserved_by_other`: release it first). A domain or prefix rule that matches
  another application's reserved address is allowed; the application's page lists such overlaps on both sides.
- **Domain not ready.** The sender domain must be `ready`. Other states are `pending`, `verifying`, `broken` and
  `external` (`domain_not_ready`).
- **Priority.** A rule may allow only some priorities; the most specific rule matching the address decides
  (`priority_not_allowed_for_sender`). See [Priorities per sender rule](/concepts/priorities/#priorities-per-sender-rule).
- **Limits.** When the hourly or daily limit is reached, `Send` answers `hourly_limit` or `daily_limit`.

## Test email

An admin can send a test email from the application's page, or from a domain's page (choosing among the applications
with a rule for it): from one of the application's addresses to one address typed in the dialog. It is a live message
through the same path as the application's own mail: sender rules, reserved addresses, the domain's readiness, the
priority limits, the hourly and daily limits, then the queue. So it proves that path, and a refusal names the same
reason a request would get. The message is tagged `kbmail_via=admin_test` and shows `admin-test` as its token.

Every attempt is in the audit log as `app.test_send`: the admin, the `From` and its domain, the recipient masked
(`m***@example.net`), the priority and the result (queued with the message id, or refused with the reason). An admin may
send at most 5 test emails in a rolling hour. The limit is per admin and counted in the audit log, so it holds across
replicas; the sixth gets `429 test_send_limit` and is neither sent nor audited. The admin API call is
`POST /admin/api/apps/<slug>/test-send` with `{"from", "to", "priority"}` (`from` empty: the default From; `priority` 0:
the default); a refusal answers `422` with the reason as the error code.

## Default From

With a default From, a request may leave out `from`: the message goes out from the default address with the default
display name. A request with an address but no name gets the default name, over the API and over SMTP submission.
The default address must still pass the sender rules every time a message uses it, like any other sender: if no rule
allows it any more, or another application reserved it since, a request that relies on it is refused with
`default_from_not_allowed` (a request with its own From is not affected). The admin UI and API check it when it is set
(`default_from_not_allowed` too), so set the sender rules first, and they flag an application whose default is no longer
allowed (`default_from_issue` in the admin API). Over SMTP the default address never applies: a submitted message always
has its own `From`. The policies that
apply are those of the token's application, also when it sends `on_behalf_of` another one.

## Reply-To policy

The Reply-To mode decides which `reply_to` addresses an application may set:

| Mode | A Reply-To may be |
|---|---|
| `sender_domains` | An address on a domain of the application's sender rules (exact domains: `*@example.com` allows `help@example.com`, not `help@eu.example.com`). The default for new applications. |
| `domains` | An address on one of the domains you list (exact domains, up to 50). |
| `none` | Nothing: a request with a Reply-To is refused. |
| `any` | Any address. |

A request that breaks it is refused with `reply_to_not_allowed` (API: `permission_denied`; SMTP: `550 5.7.1`). A
message without a Reply-To is always accepted. Over the [SMTP relay](/sending/smtp-relay/) every address in
the `Reply-To`, `Mail-Reply-To` and `Mail-Followup-To` headers is checked the same way; a relay application that carries
people's own mail may need `any`. Submitted messages and API requests cannot carry `Mail-Reply-To` or
`Mail-Followup-To` (submission drops them, the API refuses them as extra headers).

A stricter mode limits what a leaked token can do: without it, mail from your domain could ask its readers to reply to
any address.

::: info Upgrading
Applications that existed before this setting are on `any`, so they keep working as before. The admin UI marks them
and recommends a stricter mode; `sender_domains` suits most. Applications created afterwards (admin UI, admin API or
`admin app-create`) start on `sender_domains`.
:::

## Platform applications

An application with `acts-for` may set `on_behalf_of` on a message to send for another application. Quotas, events and
bounce rates are then counted for that other application. A platform application with the `domains:write` scope and an
allowed zone (`admin zone-allow`) can also register sender addresses through the `DomainService`. With a Cloudflare
token configured (and `OPENOUTBOX_SENDER=ses`), OpenOutbox then creates the SES identity and writes the DNS records. It
never overwrites a record that differs. Without the token, a registered domain stays `pending` until you set it up
[by hand](/aws-setup/#option-a-by-hand).
