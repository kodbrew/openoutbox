---
description: Apply the schema and upgrade to a new version.
---

# Migrations and upgrading

## Migrations

The schema lives in `deploy/migrations` and is **embedded in the binary**. It is managed with
[goose](https://github.com/pressly/goose).

```sh
openoutbox migrate
```

- It applies every pending migration and needs only `OPENOUTBOX_DATABASE_URL`.
- It uses a **direct** database connection, not a pooler.
- `serve` migrates by itself only with `OPENOUTBOX_AUTO_MIGRATE=true`, which suits a single machine. With several
  replicas, run `migrate` once as a separate step.

<!-- ASSUMES: OPENOUTBOX_AUTO_MIGRATE (product decision a). Today `serve` never migrates. -->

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

## Compatibility

- `OPENOUTBOX_` variables are preferred. `KBMAIL_` ones are still read.
- Tokens with the `kbmk_` and `kbms_` prefixes keep working.
- The API is also served under the earlier `kodbrew.mail.v1` service names.
