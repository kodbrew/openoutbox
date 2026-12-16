---
title: Reputation gate
description: How OpenOutbox stops an application whose bounce or complaint rate gets too high.
---

SES reviews an account at about 5% bounces or 0.1% complaints. OpenOutbox watches each application earlier and stops the
one that causes trouble, so it does not put the whole account at risk.

## Stop

Over the last 24 hours, with at least 100 sent messages, an application is stopped when:

- its bounce rate is higher than **4%**, or
- its complaint rate is higher than **0.08%**.

There is no separate warning level: below these lines an application sends normally.

While stopped, all of its mail except `critical` is held back. Other applications are not affected.

The stop keeps what the gate saw at that moment: the 24-hour sent, bounced and complained counts, both rates, and the
lines that applied. The admin UI shows these as they were ("Stopped on 16 Dec, 14:05 at bounce 6.1% of 820 sent"),
next to the live rates, which keep moving. The snapshot goes when the stop lifts.

## Resume

A stop lifts by itself when all of these hold:

- the application has been stopped for at least 2 hours,
- its 24-hour rates are no longer over the stop lines, and
- the two hourly windows before the last hour were clean: under the resume lines of 2% bounces and 0.05% complaints.

An application is resumed automatically at most once in 7 days. After that an operator must lift the stop with
`admin reputation-reset -app <slug>` or with **Reset reputation** in the admin UI.

## Rates per domain

A domain's page in the admin UI shows the same sample for the mail sent from that domain: live mail with a `From`
address on it, sent in the last 24 hours, and the bounce and complaint rates among it, against the gate's lines. The
gate judges applications, not domains; the domain figures show which domain an application's trouble comes from.

## Domain purpose

An admin can say what a domain sends: transactional, marketing or mixed. It changes nothing in sending; the domain's
page turns it into guidance. Marketing mail on a main domain is better sent from a subdomain of its own (for example
`news.example.com`), so complaints about a campaign stay off the reputation the domain's other mail shares. A mixed
domain is warned that a poor campaign can delay its password resets. The page also checks the rules on the domain
against the purpose: bulk allowed on a transactional domain, or more than bulk on a marketing one (see
[Priorities per sender rule](/openoutbox/concepts/priorities/#priorities-per-sender-rule)). Set it on the domain's page or
with `PUT /admin/api/domains/<domain>/purpose` (`domain.purpose` in the audit log).

Per-application bounce rate, complaint rate and the stopped state are exported as metrics (see
[Observability](/openoutbox/operations/observability/)).
