---
description: Call MailService and DomainService over HTTP with JSON, gRPC or gRPC-Web.
---

# HTTP and Connect API

The API is defined in `proto/openoutbox/v1/mail.proto`. One endpoint serves **gRPC, gRPC-Web and the Connect protocol**
(JSON or binary over plain HTTP). The listen address is `OPENOUTBOX_LISTEN` (default `:8080`).

The service names are `openoutbox.v1.MailService` and `openoutbox.v1.DomainService`. The earlier names
`kodbrew.mail.v1.*` are still served at their old paths for compatibility.

## Calling with JSON

A call is a `POST` to `/<package>.<Service>/<Method>`:

```sh
curl -sS http://localhost:8080/openoutbox.v1.MailService/Send \
  -H 'Content-Type: application/json' \
  -H 'Connect-Protocol-Version: 1' \
  -H "Authorization: Bearer $OOBS_SECRET" \
  -d '{
    "idempotencyKey": "order-1042-receipt",
    "from": {"email": "no-reply@example.com", "name": "Shop"},
    "to": [{"email": "veli@example.com"}],
    "subject": "Your receipt",
    "html": "<p>Thanks for your order.</p>",
    "text": "Thanks for your order.",
    "priority": "PRIORITY_TRANSACTIONAL",
    "tags": {"kind": "receipt"}
  }'
```

Field names are `camelCase` in JSON. Enums are written by name (`PRIORITY_CRITICAL`, `STATUS_QUEUED`). Every call needs
`Authorization: Bearer <token secret>`.

## MailService

| Method | Scope | What it does |
|---|---|---|
| `Send` | `send` | Validates the message and queues it. Delivery is asynchronous. |
| `GetMessage` | `read` | Status and event history of one message of the same application. |
| `ListEvents` | `read` | The application's events after a cursor, oldest first. |
| `RemoveSuppression` | `suppressions:write` | Lifts a bounce suppression for the caller's own sender domains. Needs a live token. |
| `GetSuppression` | `read` | Whether an address is suppressed for the caller's own sender domains, and why: one entry per domain (`sender_domain`, `reason`, `created_at`, `expires_at`, empty when permanent). Not suppressed is an empty list. |
| `GetIdentity` | `read` | Who the token is and which senders its application may use. See [Identity](#identity). |

### Send request

| Field | Notes |
|---|---|
| `idempotency_key` | Required. 1 to 128 printable ASCII characters. See [Retries and idempotency](/concepts/retries/). |
| `from` | `{email, name}`. The address must be allowed by the application's sender rules. Name up to 100 characters. Optional when the application has a default From: without `email` the default address is used, without `name` the default display name. |
| `to` | 1 to 50 recipients. |
| `reply_to` | Optional address. It must pass the application's [Reply-To policy](/concepts/applications/#reply-to-policy), otherwise `reply_to_not_allowed`. |
| `subject` | Required. Up to 400 characters, one line. |
| `html`, `text` | At least one is required. Together up to 1 MiB. |
| `attachments` | Up to 10, 5 MB in total. Each has `filename`, `content_type`, `content` (base64 in JSON). |
| `priority` | `PRIORITY_CRITICAL`, `PRIORITY_TRANSACTIONAL`, `PRIORITY_BULK`. Unset uses the token's default. Lowered to the token's ceiling when above it. The [sender rule](/concepts/priorities/#priorities-per-sender-rule) for the From address may allow only some priorities (`priority_not_allowed_for_sender`). |
| `tags` | Up to 10. Keys `[a-z0-9_]`, up to 32 characters. Values up to 128 characters. Shown in events and to every admin UI user (viewers too), never sent to the recipient. Do not put personal data in tags (addresses, names, numbers that identify a person): tags are kept with the message record until it is deleted, longer than the addresses and the subject. |
| `on_behalf_of` | Platform applications only. The application the message belongs to. |
| `headers` | Only `List-Unsubscribe`, `List-Unsubscribe-Post` (must be `List-Unsubscribe=One-Click`) and `List-Id`. Others are refused. |
| `bypass_suppression` | Send even to a suppressed recipient. Only with `PRIORITY_CRITICAL`. |

The response has `message_id`, `status` and the `priority` the message was queued with. A new message is `QUEUED`,
`TEST` or `SUPPRESSED`. A repeat of an earlier request (same idempotency key, same request) returns that message's
current status, for example `SENT` or `DELIVERED`.

### Events

`ListEvents` takes `after` (the `event_id` of the last event you saw; empty for the oldest kept) and `limit` (1 to 500,
default 100). It returns `events` and `next_cursor`. Pass `next_cursor` as `after` next time. Event types are `queued`,
`sending` (relay), `sent`, `delivered`, `bounced`, `complained`, `suppressed`, `rejected`, `failed`, `test`, plus
`delivery_delay` and `ses_accepted` from SES. Any other SES event type is recorded under its own name in lower case.

### Identity

`GetIdentity` takes no fields. An integration calls it with the token it was given, to show which application the token
belongs to and to let an operator pick a From address. Test and live tokens both work and get the same answer apart from
`mode` and `scopes`. Only the token's own application is described.

| Field | Notes |
|---|---|
| `app` | `slug` and `name` of the token's application. |
| `mode` | `live` or `test`. |
| `scopes` | The token's scopes, exactly as stored and in the same order. |
| `default_from` | `address` and `name` used by a request without a From address or display name. Unset when the application has neither; `address` is empty when only a default name is set. |
| `senders` | The application's sender rules, in byte order of `pattern`. |

Each sender has:

| Field | Notes |
|---|---|
| `pattern` | The rule as stored: an address (`no-reply@acme.example`), every address of a domain (`*@acme.example`) or the addresses with a prefix (`noreply-*@acme.example`). |
| `domain` | The rule's domain. |
| `status` | The domain's state, as in [DomainService](#domainservice). `DOMAIN_STATUS_UNSPECIFIED` when the domain was never registered; `detail` is then `domain_not_registered`. |
| `detail` | Machine-readable reason when the domain is not ready. |
| `sendable` | `Send` takes a From address of this rule now: the domain is `READY` and the rule allows the address. It is the same check `Send` makes. A paused application (reputation stop, sending paused) still has its senders `sendable`: `Send` accepts and queues, and the queue holds the message. A rule's [priority limits](/concepts/priorities/#priorities-per-sender-rule) still apply per message. |

An exact address that another application [reserved](/concepts/applications/) is left out: `Send` refuses it with
`sender_reserved` whatever the rule says. An address reserved for the caller is listed as usual. A domain or prefix rule
is listed even when another application reserved a single address under it; `Send` refuses that one address.

```sh
curl -sS http://localhost:8080/openoutbox.v1.MailService/GetIdentity \
  -H 'Content-Type: application/json' -H 'Connect-Protocol-Version: 1' \
  -H "Authorization: Bearer $OOBS_SECRET" -d '{}'
```

```json
{
  "app": {"slug": "shop", "name": "Shop"},
  "mode": "live",
  "scopes": ["send", "read"],
  "defaultFrom": {"address": "no-reply@shop.example", "name": "Shop"},
  "senders": [
    {"pattern": "*@shop.example", "domain": "shop.example", "status": "DOMAIN_STATUS_READY", "sendable": true},
    {"pattern": "news@mail.shop.example", "domain": "mail.shop.example", "status": "DOMAIN_STATUS_VERIFYING", "detail": "dkim_pending"}
  ]
}
```

In JSON, fields with their default value are left out (`sendable` false, an empty `detail`).

## DomainService

For a platform application with the `domains:write` scope. The user enters an address. With a Cloudflare token configured, OpenOutbox
creates the SES identity (Easy DKIM, custom MAIL FROM), writes the DNS records on Cloudflare, and checks them again
regularly. Without the token the domain stays `PENDING` until an operator sets it up by hand.

| Method | Scope | What it does |
|---|---|---|
| `RegisterSender` | `domains:write` | Registers `address`. Only in zones allowed with `admin zone-allow`. |
| `GetSender` | `read` | One sender with its status. |
| `ListSenders` | `read` | All senders of the application. |

A sender's status is `PENDING`, `VERIFYING`, `READY`, `BROKEN` or `EXTERNAL`. When it is not ready, `detail` holds a
machine-readable reason.

## Errors

An error carries a Connect code and a machine-readable **reason** as its message. The reason is stable and meant for
code to read.

| Code | Reasons |
|---|---|
| `unauthenticated` | `missing_token`, `invalid_token` |
| `permission_denied` | `missing_scope_<scope>`, `sender_not_allowed`, `sender_reserved`, `default_from_not_allowed` (the request had no From and the application's default is no longer allowed), `reply_to_not_allowed`, `priority_not_allowed_for_sender` (the sender rule that decides for the From address does not allow the message's priority), `on_behalf_of_not_allowed`, `live_token_required`, `zone_not_allowed` |
| `failed_precondition` | `domain_not_ready` |
| `invalid_argument` | `invalid_idempotency_key`, `invalid_from`, `invalid_from_name`, `invalid_recipient_count`, `invalid_to`, `invalid_reply_to`, `invalid_subject`, `missing_body`, `invalid_body`, `too_many_attachments`, `invalid_attachment`, `attachments_too_large`, `too_many_tags`, `invalid_tag`, `header_not_allowed`, `invalid_header_value`, `bypass_requires_critical`, `invalid_message_id`, `invalid_cursor`, `invalid_limit`, `invalid_address` |
| `already_exists` | `idempotency_key_reused` |
| `resource_exhausted` | `hourly_limit`, `daily_limit` |
| `not_found` | `message_not_found`, `sender_not_found` |
| `unavailable` | The store could not be reached. Retry with the same key. |

Retry `unavailable`, `deadline_exceeded`, `unknown` and `aborted`. Do not retry the others.
