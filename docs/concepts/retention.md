---
description: How long OpenOutbox keeps message content, addresses, rows and suppressions.
---

# Retention

<RetentionTimeline />

| After | What happens |
|---|---|
| 7 days | Message content is purged: the HTML and text bodies, the extra headers, and the attachments. |
| 30 days | Recipient and Reply-To addresses are replaced by keyed hashes, and the subject and error details are cleared. The recipient domain and count stay. |
| 13 months | The message row and its events are deleted. |
| 3 years | A suppression is deleted when the address has had no bounce or complaint for that long. |

Also, a streak of soft bounces older than 30 days is forgotten, and a temporary suppression ends at its expiry.

A message that is still `queued` or `sending` keeps everything, so a paused application can hold mail for a while.

The windows are fixed. The job runs on the leader every hour and has three modes (`OPENOUTBOX_RETENTION`): `off`,
`dry-run` (the default) and `on`. **The default only counts. Set `OPENOUTBOX_RETENTION=on` to delete data.** See
[Retention jobs](/operations/retention-jobs/).
