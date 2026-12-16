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

Bulk mail may use at most 30% of the queue's [daily share](/concepts/ses-limits/#daily-quota) in a rolling 24 hours. Past that, bulk waits while the other
classes keep going.
