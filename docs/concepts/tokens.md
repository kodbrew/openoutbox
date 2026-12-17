---
description: Token ids and secrets, live and test mode, and scopes.
---

# Tokens

An application authenticates with a token. A token is a pair:

| Part | Shape | Use |
|---|---|---|
| **Id** | `oobk_<mode>_<16 hex>` | Not a secret. Used as the SMTP user name and in logs (shortened). |
| **Secret** | `oobs_<mode>_<43 characters>` | Shown once. Sent as `Authorization: Bearer <secret>` or as the SMTP password. |

`<mode>` is `live` or `test`, and it must match the mode stored for the token.

Tokens issued by earlier releases have the prefixes `kbmk_` (id) and `kbms_` (secret). They have the same structure, are
still accepted, and keep working. New tokens always get `oobk_` and `oobs_`.

Only an HMAC-SHA256 of the secret, under the server's `OPENOUTBOX_TOKEN_PEPPER`, is stored. A lost secret cannot be
recovered: create a new token and revoke the old one with `admin token-revoke`.

![The API keys page filtered to the application shop, with revoked keys shown: each key has its label, id, application, mode (test or live), scopes, when it was last used and created, and a Revoke button. One key is revoked.](/screenshots/application-api-keys.webp)

The API keys of one application, with a revoked key shown. {.oo-caption}

## Live and test

- A **live** token sends real mail.
- A **test** token sends for real only when every recipient is on the allowlist: the four SES mailbox simulator
  addresses plus the addresses in `OPENOUTBOX_TEST_ALLOW`. Otherwise the message is recorded with status `test` and
  is not sent. This holds for SMTP too.

## Scopes

Scopes are given when the token is created (`-scopes`, comma separated). The default is `send,read`.

| Scope | Allows |
|---|---|
| `send` | `MailService.Send`, and SMTP submission |
| `read` | `GetMessage`, `ListEvents`, `GetSuppression`, `GetIdentity`, `GetSender`, `ListSenders` |
| `suppressions:write` | `RemoveSuppression` (also needs a live token) |
| `domains:write` | `DomainService.RegisterSender` |
| `relay` | [SMTP relay](/sending/smtp-relay/) |

A call without the needed scope fails with `missing_scope_<scope>`.
