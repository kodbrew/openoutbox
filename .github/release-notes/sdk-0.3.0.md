OpenOutbox SDKs 0.3.0: the npm package `@openoutbox/node`, the Go SDK and the Kotlin/JVM SDK `com.kodbrew:openoutbox`
now share names, error reasons, the retry policy and the `https` rule. The server does not change. This release has
breaking changes for SDK users; read the upgrade notes before you update.

Full list of changes and the old → new tables: [CHANGELOG.md](https://github.com/kodbrew/openoutbox/blob/master/CHANGELOG.md)
(Kotlin: [sdk/kotlin/CHANGELOG.md](https://github.com/kodbrew/openoutbox/blob/master/sdk/kotlin/CHANGELOG.md)).

## Security

- Go SDK before 0.3.0 followed redirects. On a same-host https→http redirect, or a redirect to a subdomain, it sent the API key (and on 307/308 the message body) in cleartext. Upgrade. 0.3.0 refuses every redirect in all SDKs.
- `baseUrl` must use `https`, except for `localhost`, `127.0.0.1` and `::1`, or with an explicit opt-in
  (`allowInsecureHttp` / `AllowInsecureHTTP`).
- Go: `Config` hides the API key from `fmt`, `encoding/json` and `log/slog`.

## Highlights

- npm: `OpenOutbox` and `OpenOutboxError` (were `Mail` and `MailError`), `listEvents` with `nextCursor`,
  `getMessage`, a `signal` on every call.
- Go: `Headers`, `BypassSuppression`, `GetMessage`, `ListEvents` returning `EventPage`; `New` returns an error; a
  cancelled context is `canceled` and never retried.
- Kotlin: an interrupt stops a blocking call; `isUnavailable()` from Java; `Identity.mode` is an enum.
- Every SDK: redirects are refused, HTTP errors map like connect-go, ±20 % retry jitter, a versioned User-Agent.
