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

## Released images

Each release is published to GitHub Container Registry for `linux/amd64` and `linux/arm64`, with an SBOM and a
provenance attestation, and signed with cosign. There is no `latest` tag: pin a version.

```sh
docker pull ghcr.io/kodbrew/openoutbox:0.1.0
```

Check that an image was built by this repository's release workflow before you run it. This needs cosign v3 or later;
v2 cannot read the signature format and reports "no signatures found".

```sh
cosign verify ghcr.io/kodbrew/openoutbox:0.1.0 \
  --certificate-identity-regexp '^https://github.com/kodbrew/openoutbox/.github/workflows/release-image.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

## Upgrading

1. Take a backup of the database.
2. Run the new version's `openoutbox migrate`.
3. Roll the replicas to the new version, one at a time.
4. Run `openoutbox admin noop` to check the image, the secrets and the database (optional).

With several replicas, a rolling restart is safe: a stopping leader releases its lease and another replica takes over.
Mail queued during the restart waits in PostgreSQL.

Read the release notes before you upgrade: a migration may need to run before the new code starts.

### Upgrading to the release with the admin UI

- `openoutbox serve` now also listens on `:8081` (`OPENOUTBOX_ADMIN_LISTEN`) for the admin UI. Check that nothing
  else on the host uses that port.
- The panel is reachable only where you publish that port. The shipped `compose.yaml` publishes it on `127.0.0.1`
  only; a firewall or your own compose file decides the rest. Publish it beyond the host only behind TLS or on a
  network you trust (see [Admin UI](/openoutbox/configuration/#admin-ui)).
- There is no default user and no default password. Make the first admin with
  `openoutbox user create -email you@example.com -admin -password-link` and open the link it prints.
- Run `openoutbox migrate` first: the panel's tables (users, sessions, audit log, settings) come with this release.

## Compatibility

- `OPENOUTBOX_` variables are preferred. `KBMAIL_` ones are still read.
- Tokens with the `kbmk_` and `kbms_` prefixes keep working.
- The API is also served under the earlier `kodbrew.mail.v1` service names.
