---
title: Retention jobs
description: Turn the retention job on, check it, and watch it.
---

The leader runs the retention job once soon after it becomes leader, and then every hour. What it removes is described in
[Retention](/openoutbox/concepts/retention/).

## Modes

Set `OPENOUTBOX_RETENTION`:

| Value | Effect |
|---|---|
| `dry-run` (default) | Runs the same SQL in one transaction and rolls it back. It counts, and it proves the database role has the needed rights. |
| `on` | Applies the windows. |
| `off` | The job does not run. |
| anything else | The service does not start. |

**The binary default deletes nothing.** The example `compose.yaml` sets `on`. On an existing database, you can run in
`dry-run` first, read the counts, then set `on`.

Each run handles at most 2000 rows per class, so a large backlog is cleared over several runs.

## The log line

Every run writes one line with `event=retention.run`: the mode and the number of rows per class (`content_purged`,
`addresses_reduced`, `messages_deleted`, `suppressions_expired`, `suppressions_aged`, `suppressions_dated`,
`transient_cleared`) and `duration_ms`. A failure writes `retention.error`; the job tries again after 10 minutes.

Alert on `retention.error`, and on no `retention.run` for 25 hours.
