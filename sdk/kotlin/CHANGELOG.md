# Changelog

Changes to the Kotlin/JVM SDK, `com.kodbrew:openoutbox` (this directory). It has its own version and its own tag, `sdk-kotlin-vX.Y.Z`.

## 0.3.0 (unreleased)

Aligned with the TypeScript and Go SDKs, which move to 0.3.0 at the same time.

### Breaking

- Java: `OpenOutboxException.getUnavailable()` is now `isUnavailable()`. Kotlin code still reads `e.unavailable`.
- `Identity.mode` is a `Mode` enum (`LIVE`, `TEST`, `UNKNOWN`) instead of a `String`.
- An HTTP error without a Connect error body maps like connect-go, with reason `http_<status>`: 400 `internal`, 401
  `unauthenticated`, 403 `permission_denied`, 404 `unimplemented`, 429/502/503/504 `unavailable` (retried), anything
  else `unknown` (retried). It used to be code `http_<status>`, or `unavailable` for 5xx. A 3xx stays
  `http_<status>` and is not retried.
- An answer larger than 16 MB is `internal` / `response_too_large` and is no longer retried.
- A `send` answer without a message id is `internal` / `invalid_response`.
- A blocking call whose thread is interrupted no longer counts as `unavailable` / `unreachable` and is no longer
  retried: it throws `OpenOutboxException` with code `canceled`, reason `interrupted`, and the thread's interrupt flag
  stays set.

### Changed

- Retry backoff has ±20 % jitter, the same policy in every SDK.
- `STATUS_UNSPECIFIED` reads as `QUEUED`, like an absent status.
- Error messages about `baseUrl` leave out a `user:password@` part.
- One timeout per attempt (`timeoutMillis`, covering the whole attempt including the body) instead of two.
- The User-Agent is `openoutbox-kotlin/<version>`; `OpenOutbox.VERSION` holds the version.
- The plain-http error message is the same in every SDK and says how to opt in with `allowInsecureHttp = true`.
  Messages of `IllegalArgumentException` from the constructor start with `openoutbox:`.

## 0.1.0

First release. Kotlin and Java, Java 11 or newer.

- `OpenOutbox`, the server client, with `send`, `getMessage`, `listEvents`, `getSuppression`, `removeSuppression` and `getIdentity` as `suspend` functions, and `blocking()` with the same calls for Java. `Message.builder()` for Java.
- The same behaviour as the TypeScript SDK: the Connect protocol's JSON form, a generated idempotency key when none is given, one attempt timeout of 10 s, 3 retries with backoff from 200 ms for network errors, timeouts and `unavailable`, `deadline_exceeded`, `unknown` and `aborted`, with the same idempotency key.
- One exception type, `OpenOutboxException` (`code`, `reason`, `unavailable`), also for network errors and timeouts.
- `https` only, except for `localhost`, `127.0.0.1` and `::1` or with `allowInsecureHttp`; redirects are never followed. Tokens must start with `oobs_live_` or `oobs_test_` (`kbms_` accepted).
- It never logs; `Message.toString()` hides addresses and bodies.
