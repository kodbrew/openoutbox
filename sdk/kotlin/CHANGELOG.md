# Changelog

Changes to the Kotlin/JVM SDK, `com.kodbrew:openoutbox` (this directory). It has its own version and its own tag, `sdk-kotlin-vX.Y.Z`.

## 0.1.0 (unreleased)

First release. Kotlin and Java, Java 11 or newer.

- `OpenOutbox`, the server client, with `send`, `getMessage`, `listEvents`, `getSuppression`, `removeSuppression` and `getIdentity` as `suspend` functions, and `blocking()` with the same calls for Java. `Message.builder()` for Java.
- The same behaviour as the TypeScript SDK: the Connect protocol's JSON form, a generated idempotency key when none is given, one attempt timeout of 10 s, 3 retries with backoff from 200 ms for network errors, timeouts and `unavailable`, `deadline_exceeded`, `unknown` and `aborted`, with the same idempotency key.
- One exception type, `OpenOutboxException` (`code`, `reason`, `unavailable`), also for network errors and timeouts.
- `https` only, except for `localhost`, `127.0.0.1` and `::1` or with `allowInsecureHttp`; redirects are never followed. Tokens must start with `oobs_live_` or `oobs_test_` (`kbms_` accepted).
- It never logs; `Message.toString()` hides addresses and bodies.
