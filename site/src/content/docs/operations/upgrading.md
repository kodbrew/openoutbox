---
title: Migrations and upgrading
description: Apply the schema and upgrade to a new version.
---

## Migrations

The schema lives in `deploy/migrations` and is **embedded in the binary**. It is managed with
[goose](https://github.com/pressly/goose).

```sh
openoutbox migrate
```

- It applies every pending migration and needs only `OPENOUTBOX_DATABASE_URL`.
- It uses a **direct** database connection, not a pooler.
- `serve` does **not** migrate by itself. Run `migrate` as a separate step.

## Upgrading

1. Take a backup of the database.
2. Run the new version's `openoutbox migrate`.
3. Roll the replicas to the new version, one at a time.
4. Run `openoutbox admin noop` to check the image, the secrets and the database (optional).

With several replicas, a rolling restart is safe: a stopping leader releases its lease and another replica takes over.
Mail queued during the restart waits in PostgreSQL.

Read the release notes before you upgrade: a migration may need to run before the new code starts.

## Compatibility

- `OPENOUTBOX_` variables are preferred. `KBMAIL_` ones are still read.
- Tokens with the `kbmk_` and `kbms_` prefixes keep working.
- The API is also served under the earlier `kodbrew.mail.v1` service names.
