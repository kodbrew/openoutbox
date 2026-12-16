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

## Resume

A stop lifts by itself when all of these hold:

- the application has been stopped for at least 2 hours,
- its 24-hour rates are no longer over the stop lines, and
- the two hourly windows before the last hour were clean: under the resume lines of 2% bounces and 0.05% complaints.

An application is resumed automatically at most once in 7 days. After that an operator must lift the stop with
`admin reputation-reset -app <slug>` or with **Reset reputation** in the admin UI.

Per-application bounce rate, complaint rate and the stopped state are exported as metrics (see
[Observability](/openoutbox/operations/observability/)).
