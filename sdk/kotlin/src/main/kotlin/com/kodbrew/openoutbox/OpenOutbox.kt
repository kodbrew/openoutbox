package com.kodbrew.openoutbox

import kotlinx.coroutines.runBlocking
import kotlinx.serialization.KSerializer
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonArray
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlinx.serialization.json.putJsonObject
import java.util.Base64

/**
 * Server-side client for OpenOutbox, a self-hosted mail sending service on Amazon SES, with an application token
 * (`oobs_live_…` or `oobs_test_…`; the `kbms_` secrets of earlier releases work too). Keep the token on your server:
 * never put it in a mobile or browser app.
 *
 * ```
 * val mail = OpenOutbox("https://mail.example.com", System.getenv("OPENOUTBOX_API_KEY"))
 * val res = mail.send(Message(to = listOf(Address("veli@example.com")), subject = "Your receipt", text = "Thanks."))
 * ```
 *
 * The client speaks the Connect protocol's JSON form over `java.net.http`. Each attempt times out after
 * [timeoutMillis] (default 10 000). Network errors, timeouts and the codes `unavailable`, `deadline_exceeded`,
 * `unknown` and `aborted` are retried [retries] times (default 3), after [retryBaseMillis] (default 200), then four
 * times longer each time, with ±20 % jitter. A retry of [send] reuses the idempotency key, so a message is queued at
 * most once. Every failure is an [OpenOutboxException]. The client never logs. From Java, use [blocking].
 *
 * [baseUrl] must use https; plain http is refused unless the host is localhost, 127.0.0.1 or ::1, or
 * [allowInsecureHttp] is true. Redirects are never followed. A blocking call whose thread is interrupted throws
 * [OpenOutboxException] with code `canceled` and reason `interrupted`, keeps the thread's interrupt flag and is not
 * retried.
 *
 * @throws IllegalArgumentException when [baseUrl] or [apiKey] is not valid.
 */
public class OpenOutbox @JvmOverloads public constructor(
    baseUrl: String,
    apiKey: String,
    timeoutMillis: Long = DEFAULT_TIMEOUT_MILLIS,
    allowInsecureHttp: Boolean = false,
    retries: Int = DEFAULT_RETRIES,
    retryBaseMillis: Long = DEFAULT_RETRY_BASE_MILLIS,
) {
    private val http: Transport

    public companion object {
        /** This SDK's version. It is sent in the User-Agent header. */
        public const val VERSION: String = "0.3.0"
    }

    init {
        checkApiKey(apiKey)
        http = Transport(baseUrl, apiKey, timeoutMillis, retries, retryBaseMillis, allowInsecureHttp)
    }

    /**
     * Validates the message against the token's sender rules and queues it; delivery is asynchronous. An idempotency
     * key is generated when [Message.idempotencyKey] is null. The same key within 24 hours returns the original message
     * instead of queueing a second one.
     */
    public suspend fun send(message: Message): SendResult {
        val key = message.idempotencyKey ?: newKey()
        if (!validIdempotencyKey(key)) throw OpenOutboxException("invalid_argument", "invalid_idempotency_key", false)
        val body = buildJsonObject {
            put("idempotencyKey", key)
            put("to", buildJsonArray { message.to.forEach { add(address(it)) } })
            put("subject", message.subject)
            message.from?.let { put("from", address(it)) }
            message.replyTo?.let { put("replyTo", address(it)) }
            if (!message.html.isNullOrEmpty()) put("html", message.html)
            if (!message.text.isNullOrEmpty()) put("text", message.text)
            message.priority?.let { put("priority", it.wire) }
            if (message.tags.isNotEmpty()) putJsonObject("tags") { message.tags.forEach { (k, v) -> put(k, v) } }
            if (!message.onBehalfOf.isNullOrEmpty()) put("onBehalfOf", message.onBehalfOf)
            if (message.headers.isNotEmpty()) putJsonObject("headers") { message.headers.forEach { (k, v) -> put(k, v) } }
            if (message.bypassSuppression) put("bypassSuppression", true)
            if (message.attachments.isNotEmpty()) {
                put(
                    "attachments",
                    buildJsonArray {
                        message.attachments.forEach { a ->
                            add(
                                buildJsonObject {
                                    put("filename", a.filename)
                                    put("contentType", a.contentType)
                                    put("content", Base64.getEncoder().encodeToString(a.content))
                                },
                            )
                        }
                    },
                )
            }
        }
        val r = call("Send", body, WireSendResponse.serializer())
        if (r.messageId.isEmpty()) throw OpenOutboxException("internal", "invalid_response", false)
        return SendResult(r.messageId, Status.fromWire(r.status), Priority.fromWire(r.priority))
    }

    /** The current status and the event history of one message sent with the same application. Needs scope read. */
    public suspend fun getMessage(messageId: String): MessageInfo {
        val r = call("GetMessage", buildJsonObject { put("messageId", messageId) }, WireGetMessageResponse.serializer())
        val m = r.message ?: WireMessage()
        return MessageInfo(
            messageId = m.messageId,
            status = Status.fromWire(m.status),
            priority = Priority.fromWire(m.priority),
            from = m.from,
            recipientDomain = m.recipientDomain,
            onBehalfOf = m.onBehalfOf,
            tags = m.tags,
            createdAt = m.createdAt,
            sentAt = m.sentAt,
            sesMessageId = m.sesMessageId,
            events = m.events.map { it.toEvent() },
        )
    }

    /**
     * The application's message events after [cursor] (empty: from the oldest kept), oldest first, and the cursor to
     * pass next time. [limit] is 1 to 500. Needs scope read.
     */
    public suspend fun listEvents(cursor: String = "", limit: Int = 100): EventPage {
        val body = buildJsonObject {
            put("after", cursor)
            put("limit", limit)
        }
        val r = call("ListEvents", body, WireListEventsResponse.serializer())
        return EventPage(r.events.map { it.toEvent() }, r.nextCursor ?: cursor)
    }

    /**
     * Whether an address is suppressed for this application's own sender domains, and why: one entry per sender
     * domain, an empty list when it is not suppressed. Needs scope read (test tokens work too). Shared domains and
     * other applications' domains are never reported.
     */
    public suspend fun getSuppression(address: String): List<Suppression> {
        val r = call("GetSuppression", buildJsonObject { put("address", address) }, WireGetSuppressionResponse.serializer())
        return r.suppressions.map { Suppression(it.senderDomain, it.reason, it.createdAt, it.expiresAt) }
    }

    /**
     * Lifts an address's bounce suppression for this application's own sender domains (the user's "resume delivery")
     * and returns how many entries were removed, one per sender domain. Needs a live token with scope
     * suppressions:write; complaints are lifted only by an operator. Safe to retry.
     */
    public suspend fun removeSuppression(address: String): Int =
        call("RemoveSuppression", buildJsonObject { put("address", address) }, WireRemoveSuppressionResponse.serializer()).removed

    /**
     * Who the token is: its application, mode and scopes, the application's default From, and the application's
     * sender rules with their domain's state and whether Send would take them now. Needs scope read (test tokens work
     * too). Only the token's own application is returned.
     */
    public suspend fun getIdentity(): Identity {
        val r = call("GetIdentity", JsonObject(emptyMap()), WireGetIdentityResponse.serializer())
        return Identity(
            app = App(r.app?.slug ?: "", r.app?.name ?: ""),
            mode = Mode.fromWire(r.mode),
            scopes = r.scopes,
            defaultFrom = r.defaultFrom?.let { DefaultFrom(it.address, it.name) },
            senders = r.senders.map {
                IdentitySender(it.pattern, it.domain, DomainStatus.fromWire(it.status), it.detail, it.sendable)
            },
        )
    }

    private suspend fun <T> call(method: String, body: JsonObject, serializer: KSerializer<T>): T {
        val text = http.call(method, body)
        return try {
            json.decodeFromString(serializer, text.ifEmpty { "{}" })
        } catch (e: IllegalArgumentException) {
            // SerializationException is an IllegalArgumentException. Not retried: the server did answer.
            throw OpenOutboxException("internal", "invalid_response", false, e)
        }
    }

    /** The same calls as plain blocking methods, for Java. Call them off the UI thread. */
    public fun blocking(): Blocking = Blocking()

    /**
     * Blocking versions of the [OpenOutbox] calls. Each method waits for the answer, including the retries, and throws
     * what the suspend call throws.
     */
    public inner class Blocking internal constructor() {
        /** See [OpenOutbox.send]. */
        @Throws(OpenOutboxException::class)
        public fun send(message: Message): SendResult = block { this@OpenOutbox.send(message) }

        /** See [OpenOutbox.getMessage]. */
        @Throws(OpenOutboxException::class)
        public fun getMessage(messageId: String): MessageInfo = block { this@OpenOutbox.getMessage(messageId) }

        /** See [OpenOutbox.listEvents]. */
        @JvmOverloads
        @Throws(OpenOutboxException::class)
        public fun listEvents(cursor: String = "", limit: Int = 100): EventPage =
            block { this@OpenOutbox.listEvents(cursor, limit) }

        /** See [OpenOutbox.getSuppression]. */
        @Throws(OpenOutboxException::class)
        public fun getSuppression(address: String): List<Suppression> = block { this@OpenOutbox.getSuppression(address) }

        /** See [OpenOutbox.removeSuppression]. */
        @Throws(OpenOutboxException::class)
        public fun removeSuppression(address: String): Int = block { this@OpenOutbox.removeSuppression(address) }

        /** See [OpenOutbox.getIdentity]. */
        @Throws(OpenOutboxException::class)
        public fun getIdentity(): Identity = block { this@OpenOutbox.getIdentity() }

        // runBlocking throws InterruptedException when the waiting thread is interrupted. Report it as one
        // OpenOutboxException (Java callers catch only that) and set the interrupt flag again on this, the caller's,
        // thread; the same for an interrupt the transport reported.
        private fun <T> block(f: suspend () -> T): T = try {
            runBlocking { f() }
        } catch (e: InterruptedException) {
            Thread.currentThread().interrupt()
            throw interrupted(e)
        } catch (e: OpenOutboxException) {
            if (e.cause is InterruptedException) Thread.currentThread().interrupt()
            throw e
        }
    }
}

private fun address(a: Address): JsonObject = buildJsonObject {
    put("email", a.email)
    if (a.name.isNotEmpty()) put("name", a.name)
}

// Wire shapes of the Connect JSON answers. Fields with their default value are left out by the server.

@Serializable
internal class WireSendResponse(val messageId: String = "", val status: String? = null, val priority: String? = null)

@Serializable
internal class WireEvent(
    val eventId: String = "",
    val messageId: String = "",
    val type: String = "",
    val detail: String = "",
    val occurredAt: String = "",
) {
    fun toEvent(): MailEvent = MailEvent(eventId, messageId, type, detail, occurredAt)
}

@Serializable
internal class WireMessage(
    val messageId: String = "",
    val status: String? = null,
    val priority: String? = null,
    val from: String = "",
    val recipientDomain: String = "",
    val onBehalfOf: String = "",
    val tags: Map<String, String> = emptyMap(),
    val createdAt: String = "",
    val sentAt: String = "",
    val sesMessageId: String = "",
    val events: List<WireEvent> = emptyList(),
)

@Serializable
internal class WireGetMessageResponse(val message: WireMessage? = null)

@Serializable
internal class WireListEventsResponse(val events: List<WireEvent> = emptyList(), val nextCursor: String? = null)

@Serializable
internal class WireSuppression(
    val senderDomain: String = "",
    val reason: String = "",
    val createdAt: String = "",
    val expiresAt: String = "",
)

@Serializable
internal class WireGetSuppressionResponse(val suppressions: List<WireSuppression> = emptyList())

@Serializable
internal class WireRemoveSuppressionResponse(val removed: Int = 0)

@Serializable
internal class WireApp(val slug: String = "", val name: String = "")

@Serializable
internal class WireDefaultFrom(val address: String = "", val name: String = "")

@Serializable
internal class WireIdentitySender(
    val pattern: String = "",
    val domain: String = "",
    val status: String? = null,
    val detail: String = "",
    val sendable: Boolean = false,
)

@Serializable
internal class WireGetIdentityResponse(
    val app: WireApp? = null,
    val mode: String = "",
    val scopes: List<String> = emptyList(),
    val defaultFrom: WireDefaultFrom? = null,
    val senders: List<WireIdentitySender> = emptyList(),
)
