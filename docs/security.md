---
description: How OpenOutbox handles tokens, addresses, logs and stored data.
---

# Security and privacy

## Reporting a problem

Read the [security policy](https://github.com/kodbrew/openoutbox/blob/master/SECURITY.md) (`SECURITY.md` in the repository) for
how to report a vulnerability.

## Tokens

- A token secret is shown once, when it is created. The database stores only an **HMAC-SHA256** of the secret under the
  server-side `OPENOUTBOX_TOKEN_PEPPER`. The service cannot show you a secret again.
- In production, `admin token-create` does not print the secret. It seals it to the age recipients in
  `OPENOUTBOX_VAULT_AGE_RECIPIENTS`. Only a development run (`OPENOUTBOX_ENV=development`) prints it in plain text.
- Tokens have scopes, a mode (live or test) and can be revoked. See [Tokens](/concepts/tokens/).
- The pepper is also the source of the keys that encrypt the ACME certificate data at rest. Treat it like a master
  secret and use the `_FILE` form so it does not sit in an environment listing. A generated pepper is kept in
  `/var/lib/openoutbox/token_pepper` with mode 0600; the database keeps only a fingerprint of it
  (HMAC-SHA256 of a fixed label under the pepper), and neither value is ever logged.

## Addresses in logs and data

- Logs are one JSON line per event. A log field whose name suggests a secret or personal data (token, password,
  authorization, email, body, and similar) has its value replaced by `[Filtered]`. Message content and recipient lists
  are never logged. Email addresses and IP addresses found inside log text are replaced by `[email]` and `[ip]`.
- Logs name a recipient by its **domain** and a count, not by its address. Token ids are shortened in logs.
- The suppression list keeps an address HMAC, the sender domain and a masked form such as `v***@example.com`.
- The API never returns a full recipient address: a message shows only the recipient domain.
- Message events carry no addresses.

## Retention

With `OPENOUTBOX_RETENTION=on`, content is purged after 7 days, addresses are replaced by keyed hashes after 30 days,
and rows are deleted after 13 months. The example `compose.yaml` sets it. The binary default is `dry-run`, which only
counts and deletes nothing. See [Retention](/concepts/retention/).

## Network

- SMTP submission requires STARTTLS (TLS 1.2 or newer) before `AUTH`. A connection is closed after three failed
  `AUTH` attempts.
- The HTTP listener speaks plain HTTP (and HTTP/2 cleartext). Put it behind a TLS-terminating proxy or keep it on a
  private network.
- `HTTPS_PROXY` is honoured for outgoing calls to AWS, so you can force egress through a proxy.
