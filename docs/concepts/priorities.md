---
description: The three priority classes and how the sender picks the next message.
---

# Priorities and fair queueing

## Classes

| Class | Value | Meant for |
|---|---|---|
| Critical | 1 | Password reset, invitation, sign-in code. |
| Transactional | 2 | Receipt, failed payment, trial ending. |
| Bulk | 3 | Bulk notification. Sent from spare capacity only. |

A request that names no priority uses the application's default. A request above the application's ceiling is lowered
to the ceiling, and the message is tagged so you can see it.

## Priorities per sender rule

A sender rule may allow only some priorities: for example `news-*@example.com` bulk only, `security@example.com`
critical only. Of the rules that match the `From` address, the most specific one decides: an exact address, then the
prefix rule with the longest prefix, then `*@domain`. So `news-*@example.com` limited to bulk holds next to
`*@example.com` with every priority. The priority checked is the one the message gets, after the ceiling above lowered
it.

A message whose priority the deciding rule does not allow is refused with `priority_not_allowed_for_sender`
(`permission_denied`; over SMTP `550 5.7.1`). An SMTP client cannot choose a priority: a submitted message has the
application's default priority and a relayed one the relay priority (the default, lowered to the ceiling), so over SMTP
the rule must allow that one.

Every rule allows all three priorities until an admin limits it, on the application's page in the admin UI or with
`PATCH /admin/api/apps/<slug>/rules/<rule>` and `{"priorities": [3]}` (audited as `app.rule_priorities`). The panel warns
when a limit leaves out the application's default priority, or every priority the application can use.

## Order of sending

<FairQueue />

The leader picks the next message like this:

1. The highest class that has queued mail wins.
2. Inside a class, applications are served in **smooth weighted round-robin**, using each application's weight.
3. Inside an application, the oldest message goes first.
4. **Starvation protection:** when the oldest message of a lower class has waited more than 10 minutes, it is served at
   most once per second ahead of higher classes.

An application that is weighted 3 gets three turns for every one of an application weighted 1, while both have mail in
the same class. An application with nothing queued drops out of the rotation and comes back level with the others.
An application stopped by the [reputation gate](/concepts/reputation/) sends only its critical mail.

## Bulk share

Bulk mail may use at most 30% of the queue's [daily share](/concepts/ses-limits/#daily-limit) in a rolling 24 hours. Past that, bulk waits while the other
classes keep going.

Bulk also waits first when the day runs short: once the queue, all classes together, has used 80% of its daily share,
no bulk goes out. Critical and transactional mail go on to the full share.

In both cases bulk resumes by itself as the 24-hour window frees room, and starvation protection does not let it through
earlier.
