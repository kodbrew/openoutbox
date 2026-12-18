# OpenOutbox Kotlin/JVM SDK

Server-side client for [OpenOutbox](https://github.com/kodbrew/openoutbox#readme), a self-hosted mail sending service on Amazon SES, in Kotlin and Java. Use it to queue mail, read a message's status and events, check suppressions and see which senders a token may use.

```kotlin
// build.gradle.kts
dependencies {
    implementation("com.kodbrew:openoutbox:0.3.0")
}
```

```xml
<!-- Maven -->
<dependency>
  <groupId>com.kodbrew</groupId>
  <artifactId>openoutbox</artifactId>
  <version>0.3.0</version>
</dependency>
```

Version 0.3.0 appears on Maven Central once it is released; until then use 0.1.0, the current release.

Java 11 or newer. It uses the JDK's `java.net.http` client. Dependencies: `kotlinx-serialization-json` and `kotlinx-coroutines-core`.

**Server-side only.** The token can send mail as your application. Keep it on your server and never put it in a mobile, desktop or browser app.

## Send (Kotlin)

```kotlin
import com.kodbrew.openoutbox.*

val mail = OpenOutbox("https://mail.example.com", System.getenv("OPENOUTBOX_API_KEY")) // oobs_live_... or oobs_test_...

val res = mail.send(
    Message(
        from = Address.parse("Shop <no-reply@example.com>"), // optional when the application has a default From
        to = listOf(Address("veli@example.com")),
        replyTo = Address("support@example.com"),
        subject = "Your receipt",
        html = html,
        text = text,
        priority = Priority.TRANSACTIONAL,
        tags = mapOf("kind" to "receipt"),
        idempotencyKey = "receipt-$orderId", // optional; generated when null
    ),
)
println("${res.messageId} ${res.status}") // QUEUED, TEST or SUPPRESSED
```

All calls are `suspend` functions. `Message` also takes `attachments` (`Attachment(filename, contentType, bytes)`, 5 MB in total), `onBehalfOf` (platform applications only), `headers` (`List-Unsubscribe`, `List-Unsubscribe-Post`, `List-Id`) and `bypassSuppression` (only with `Priority.CRITICAL`). Do not put personal data in `tags`: every admin UI user sees them.

## Send (Java)

From Java, `blocking()` gives the same calls as plain methods, and `Message.builder()` builds a message. Address arguments take `"Name <a@b.c>"` or `"a@b.c"`.

```java
import com.kodbrew.openoutbox.*;

OpenOutbox.Blocking mail = new OpenOutbox("https://mail.example.com", System.getenv("OPENOUTBOX_API_KEY")).blocking();

try {
    SendResult res = mail.send(Message.builder()
            .from("Shop <no-reply@example.com>")
            .to("veli@example.com")
            .subject("Your receipt")
            .html(html)
            .text(text)
            .priority(Priority.TRANSACTIONAL)
            .idempotencyKey("receipt-" + orderId)
            .build());
    System.out.println(res.getMessageId() + " " + res.getStatus());
} catch (OpenOutboxException e) {
    if (e.isUnavailable()) {
        // the service could not be reached: try again later with the same idempotency key
    } else if (e.getReason().equals("hourly_limit")) {
        // try again later
    }
}
```

## Read

```kotlin
val info = mail.getMessage(res.messageId)        // status, priority, recipient domain, tags, events
val page = mail.listEvents(savedCursor, 100)     // events after the cursor, oldest first
saveCursor(page.nextCursor)

val entries = mail.getSuppression("veli@example.com") // empty when the address is not suppressed (scope read)
val removed = mail.removeSuppression("veli@example.com") // live token with scope suppressions:write

val id = mail.getIdentity() // the token's application, mode, scopes, default From and senders
val usable = id.senders.filter { it.sendable }
```

Times are RFC 3339 strings, as the server sends them. `getSuppression` and `removeSuppression` cover only the application's own sender domains.

## Errors and retries

Every failure of a call is an `OpenOutboxException` with:
- `code`: the Connect code, such as `invalid_argument`, `permission_denied`, `resource_exhausted` or `unavailable`;
- `reason`: the service's machine-readable reason, such as `sender_not_allowed`, `domain_not_ready` or `hourly_limit` (see the [API errors](https://kodbrew.github.io/openoutbox/sending/api/#errors));
- `unavailable` (`isUnavailable()` from Java): true when the service could not be reached, or kept answering with a retryable code, after the retries. Nothing was queued twice; try again later.

Network errors and timeouts are wrapped too: `code` is `unavailable` (reason `unreachable`) or `deadline_exceeded` (reason `timeout`), and `cause` holds the original exception. There is no separate `IOException`. An answer the SDK cannot decode is `internal` / `invalid_response`, one larger than 16 MB `internal` / `response_too_large`; neither is retried. An HTTP error without a Connect error body maps like connect-go, with reason `http_<status>`: 400 `internal`, 401 `unauthenticated`, 403 `permission_denied`, 404 `unimplemented`, 429/502/503/504 `unavailable` (retried), anything else `unknown` (retried). A blocking call whose thread is interrupted throws `canceled` / `interrupted`, keeps the thread's interrupt flag set and is not retried; a cancelled coroutine is cancelled as usual.

Each attempt times out after 10 seconds. Network errors, timeouts and the codes `unavailable`, `deadline_exceeded`, `unknown` and `aborted` are retried 3 times, after about 200 ms, then 800 ms, then 3.2 s (±20 % jitter, so clients do not retry in step). Other codes are never retried. A retry of `send` sends the same idempotency key, so a message is queued at most once. Change the defaults with the constructor's `timeoutMillis`, `retries` and `retryBaseMillis`.

The constructor throws `IllegalArgumentException` for a token that does not start with `oobs_live_` or `oobs_test_` (the `kbms_` secrets of earlier releases are accepted too), and for a `baseUrl` it does not accept (see below). `send` throws `OpenOutboxException` (`invalid_argument` / `invalid_idempotency_key`) before sending when the idempotency key is not 1 to 128 printable ASCII characters.

## https only

`baseUrl` must use `https`: the token travels in the `Authorization` header of every request. Plain `http` is refused unless the host is `localhost`, `127.0.0.1` or `::1`, or you opt in with `allowInsecureHttp = true` (for example for `http://openoutbox:8080` on a private container network). The TypeScript and Go SDKs follow the same rule, with `allowInsecureHttp` and `AllowInsecureHTTP`. Redirects are never followed: a 3xx answer is an error, so the token never goes to another URL.

## Privacy

The client never logs. `Message.toString()` shows neither addresses nor bodies.

## Development

```sh
./gradlew build test
```

The unit tests use a local stub server. `IntegrationTest` runs only when `OPENOUTBOX_IT_URL`, `OPENOUTBOX_IT_KEY` (a test token with the scopes `send` and `read`) and `OPENOUTBOX_IT_FROM` (an address the token may send from) are set; CI starts a server from source for it.

License: Apache-2.0.
