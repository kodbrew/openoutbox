---
title: Applications
description: An application is the unit that owns sender rules, limits, tokens and reputation.
---

Every piece of software that sends mail through OpenOutbox is an **application**. You create one with
[`admin app-create`](/openoutbox/admin-commands/). An application has:

| Setting | Meaning |
|---|---|
| Slug and name | The slug is the identifier used in commands, logs and metrics. |
| Max priority | The highest class the application may use: 1 critical, 2 transactional, 3 bulk. A request above it is lowered to it. |
| Default priority | The class used when a request names none. |
| Weight | The application's weight in the [fair queue](/openoutbox/concepts/priorities/). Default 1. |
| Hourly limit | Messages per hour. Default 1000. |
| Daily limit | Messages per day. Default 10000. |
| Acts for | Other applications this one may send on behalf of (a platform application). |

## Sender rules

An application may only send from addresses its rules allow. A rule is `local@domain` (one address) or `*@domain` (the
whole domain). Add one with `admin rule-add`.

A message is refused when the sender is not allowed (`sender_not_allowed`). Three more things can stop it:

- **Reserved addresses.** `admin reserve` gives an address to one application, so no other application can use it
  (`sender_reserved`).
- **Domain not ready.** The sender domain must be `ready`. Other states are `pending`, `verifying`, `broken` and
  `external` (`domain_not_ready`).
- **Limits.** When the hourly or daily limit is reached, `Send` answers `hourly_limit` or `daily_limit`.

## Platform applications

An application with `acts-for` may set `on_behalf_of` on a message to send for another application. Quotas, events and
bounce rates are then counted for that other application. A platform application with the `domains:write` scope and an
allowed zone (`admin zone-allow`) can also register sender addresses through the `DomainService`; OpenOutbox then
creates the SES identity and, when a Cloudflare token is configured, writes the DNS records. It never overwrites a
record that differs.
