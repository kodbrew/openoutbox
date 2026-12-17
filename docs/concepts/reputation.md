---
description: How OpenOutbox stops an application whose bounce or complaint rate gets too high, and how it resumes.
---

# Reputation gate

SES reviews an account at about 5% bounces or 0.1% complaints. OpenOutbox watches each application earlier and stops the
one that causes trouble, so it does not put the whole account at risk.

<ReputationGate />

## Stop

Every 5 minutes the leader looks at each application's live mail sent in the last 24 hours. With at least 100 messages
sent, an application is stopped when:

- its bounce rate is **over 4%**, or
- its complaint rate is **over 0.08%**.

Bounces here are permanent bounces; soft bounces don't count. Messages are counted, not recipients, and mail sent
through the SMTP relay counts too.

While stopped, all of its mail except `critical` is held in the queue, and the relay answers `451` for it. Other
applications are not affected.

The stop keeps what the gate saw at that moment: the 24-hour sent, bounced and complained counts, both rates, and the
lines that applied. The admin UI shows these as they were ("Stopped on 16 Dec, 14:05 at bounce 6.1% of 820 sent"),
next to the live rates, which keep moving. The snapshot goes when the stop lifts.

## Resume

A stop lifts by itself when all of these hold:

- the application has been stopped for at least 2 hours,
- its 24-hour rates are back under the stop lines, and
- the two hourly windows before the last hour were clean: bounce rate under 2% and complaint rate under 0.05%.

An application is resumed automatically at most once in 7 days. A second stop within 7 days of an automatic resume stays
until an operator lifts it with `admin reputation-reset -app <slug>` or with **Reset reputation** in the admin UI.

The lower lines (2% and 0.05%) only decide when a stop may lift. There is no separate warning; watch the rates on your
dashboards instead. The thresholds are fixed, not settings.

![The page of the application newsletter, stopped by the reputation gate: a red banner says it was stopped at complaints 0.12% of 840 sent in 24 hours (stop line 0.08%), with a Reset reputation button. Below it, the live 24-hour bounce and complaint rates with their stop lines.](/screenshots/application-reputation-stopped.webp)

An application stopped for its complaint rate: the snapshot of the stop at the top, the live rates below. {.oo-caption}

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
[Priorities per sender rule](/concepts/priorities/#priorities-per-sender-rule)). Set it on the domain's page or
with `PUT /admin/api/domains/<domain>/purpose` (`domain.purpose` in the audit log).

## Needs the event queue

The gate is computed from the SES events, so it runs only when the [event queue](/aws-setup/#_3-feedback-events-configuration-set-sns-and-sqs)
is configured. Without it, no application is ever stopped.

Per-application bounce rate, complaint rate and the stopped state are exported as metrics (see
[Observability](/operations/observability/)), and `reputation.paused` and `reputation.resumed` are logged.
