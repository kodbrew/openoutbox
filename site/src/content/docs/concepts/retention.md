---
title: Retention
description: How long OpenOutbox keeps message content, addresses and rows.
---

| After | What happens |
|---|---|
| 7 days | Message bodies, extra headers and attachments are purged. |
| 30 days | Recipient and reply-to addresses are replaced by keyed hashes, and the subject and the last error are cleared. The recipient domain stays. |
| 13 months | The message row and its events are deleted. |
| 3 years | A suppression is deleted when the address has had no bounce or complaint for that long. |

The subject stays until the addresses are hashed so operators can identify a message in the history; only admins see
it (and the full addresses), and each such view is written to the audit log.

These are the defaults. Each period can be changed within limits, with `OPENOUTBOX_RETENTION_*_DAYS` (see
[Configuration](/openoutbox/configuration/#data-and-secrets)) or at runtime in the admin UI, which overrides the
environment; the job reads the effective values at every run.

Also, a streak of soft bounces older than 30 days is forgotten, and a temporary suppression ends at its expiry.

A message that is still `queued` or `sending` keeps everything, so a paused application can hold mail for a while.

The job runs on the leader every hour and has three modes (`OPENOUTBOX_RETENTION`): `off`, `dry-run` (the default) and
`on`. **The default only counts. Set `OPENOUTBOX_RETENTION=on` to delete data** (the example `compose.yaml` sets
it). See [Retention jobs](/openoutbox/operations/retention-jobs/).
