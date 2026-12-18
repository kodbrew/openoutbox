---
description: Send mail from Kotlin or Java with the com.kodbrew:openoutbox library.
---

# Kotlin SDK

The Kotlin/JVM SDK is the Maven package `com.kodbrew:openoutbox` (source: `sdk/kotlin`). It works from Kotlin and Java,
needs Java 11 or newer, and is licensed under Apache 2.0. It is for server code only: never put a token in a mobile,
desktop or browser app.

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

It speaks the Connect protocol's JSON form over the JDK's `java.net.http` client and behaves like the
[TypeScript SDK](/sending/typescript-sdk/): it retries network errors and `unavailable` / `deadline_exceeded` /
`unknown` / `aborted` answers with the same idempotency key, and throws one exception type. It never logs.

## Send

```kotlin
import com.kodbrew.openoutbox.*

val mail = OpenOutbox("https://mail.example.com", System.getenv("OPENOUTBOX_API_KEY")) // oobs_live_... or oobs_test_...

val result = mail.send(
    Message(
        from = Address.parse("Shop <no-reply@example.com>"),
        to = listOf(Address("veli@example.com")),
        replyTo = Address("support@example.com"),
        subject = "Your receipt",
        html = html,
        text = text,
        priority = Priority.TRANSACTIONAL,
        idempotencyKey = "receipt-$orderId", // optional; generated when null
    ),
)
println("${result.messageId} ${result.status}") // QUEUED, TEST or SUPPRESSED
```

The calls are `suspend` functions. From Java, `blocking()` gives the same calls as plain methods, and
`Message.builder()` builds a message:

```java
OpenOutbox.Blocking mail = new OpenOutbox("https://mail.example.com", System.getenv("OPENOUTBOX_API_KEY")).blocking();
SendResult result = mail.send(Message.builder()
        .from("Shop <no-reply@example.com>")
        .to("veli@example.com")
        .subject("Your receipt")
        .text(text)
        .build());
```

## Options

| Constructor argument | Default |
|---|---|
| `baseUrl` | required. Must be `https`, except for `localhost`, `127.0.0.1` and `::1`. |
| `apiKey` | required. `oobs_` or `kbms_` secret; anything else throws `IllegalArgumentException`. |
| `timeoutMillis` | 10000 (one attempt) |
| `allowInsecureHttp` | `false`. `true` allows plain `http` to any host, for example `http://openoutbox:8080` on a private container network. |
| `retries` | 3 extra attempts |
| `retryBaseMillis` | 200, then multiplied by 4 each time, with ±20 % jitter |

Redirects are never followed, so the token never goes to another URL.

## Message fields

`from`, `to`, `replyTo`, `subject`, `html`, `text`, `attachments` (`Attachment(filename, contentType, bytes)`),
`priority` (`CRITICAL`, `TRANSACTIONAL`, `BULK`), `tags`, `idempotencyKey`, `onBehalfOf`, `headers`
(`List-Unsubscribe`, `List-Unsubscribe-Post`, `List-Id`), `bypassSuppression` (only with `CRITICAL`).

Do not put personal data in `tags`: every admin UI user sees them, and they are kept longer than addresses (see
[the API fields](/sending/api/)).

## Messages, events and suppression

```kotlin
val info = mail.getMessage(result.messageId) // status, priority, recipient domain, tags, events

val page = mail.listEvents(savedCursor, 100) // events after the cursor, oldest first
saveCursor(page.nextCursor)

// why an address gets no mail: empty when it is not suppressed (scope read)
val entries = mail.getSuppression("veli@example.com")

// needs a live token with the suppressions:write scope
val removed = mail.removeSuppression("veli@example.com")
```

## Identity

```kotlin
// who the token is and which From addresses its application may use (scope read; test tokens work too)
val id = mail.getIdentity()
val usable = id.senders.filter { it.sendable }
```

`mode` is `Mode.LIVE` or `Mode.TEST` (`Mode.UNKNOWN` for a mode this version does not know). `defaultFrom` is `null`
when the application has no default. A sender's `status` is `NOT_REGISTERED` for a domain
that was never registered. See [Identity](/sending/api/#identity).

## Errors

Every failure throws `OpenOutboxException` with `code` (the Connect code), `reason` (see the
[API errors](/sending/api/#errors)) and `unavailable` (true when the service could not be reached after the retries;
nothing was queued twice; from Java, `isUnavailable()`). Network errors and timeouts are wrapped too, as
`unavailable` / `unreachable` or `deadline_exceeded` / `timeout`, with the original exception as `cause`. A blocking
call whose thread is interrupted throws `canceled` / `interrupted`, keeps the interrupt flag set and is not retried.

```kotlin
try {
    mail.send(message)
} catch (e: OpenOutboxException) {
    if (e.reason == "hourly_limit") {
        // try again later
    }
    throw e
}
```
