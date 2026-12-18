package com.kodbrew.openoutbox

// Times are RFC 3339 strings in UTC, as the server sends them. Field names match
// the TypeScript and Go SDKs.

/** How urgent a message is. The server lowers it to the token's ceiling when it is above it. */
public enum class Priority(internal val wire: String) {
    /** Password reset, invitation, sign-in code. */
    CRITICAL("PRIORITY_CRITICAL"),

    /** Receipt, failed payment, trial ending. */
    TRANSACTIONAL("PRIORITY_TRANSACTIONAL"),

    /** Bulk notification; sent from spare capacity only. */
    BULK("PRIORITY_BULK"),
    ;

    internal companion object {
        // Like the TypeScript SDK: anything else counts as transactional.
        fun fromWire(s: String?): Priority = when (s) {
            CRITICAL.wire -> CRITICAL
            BULK.wire -> BULK
            else -> TRANSACTIONAL
        }
    }
}

/** A message's state. */
public enum class Status {
    QUEUED,
    SENDING,

    /** Accepted by SES. */
    SENT,
    DELIVERED,
    BOUNCED,
    COMPLAINED,

    /** The recipient is on the suppression list; never sent. */
    SUPPRESSED,

    /** SES rejected the message; not retried. */
    REJECTED,

    /** Retries exhausted, or the outcome is unknown. */
    FAILED,

    /** Test token: recorded, not sent. */
    TEST,

    /** A state this version of the SDK does not know. */
    UNKNOWN,
    ;

    internal companion object {
        // An absent status is the zero value, queued, and a status this version does not know is UNKNOWN: the same
        // in every SDK.
        fun fromWire(s: String?): Status {
            if (s == null || s == "STATUS_UNSPECIFIED") return QUEUED
            val name = s.removePrefix("STATUS_")
            return entries.firstOrNull { it.name == name && it != UNKNOWN } ?: UNKNOWN
        }
    }
}

/** A sender domain's state, as [OpenOutbox.getIdentity] reports it. */
public enum class DomainStatus {
    /** The domain was never registered; the sender's detail is then `domain_not_registered`. */
    NOT_REGISTERED,

    /** Registered, setup not started. */
    PENDING,

    /** SES identity and DNS records created, waiting for SES. */
    VERIFYING,

    /** Verified: mail may be sent. */
    READY,

    /** Was ready, a check failed; sending stops. */
    BROKEN,

    /** The domain is not in the configured Cloudflare account. */
    EXTERNAL,

    /** A state this version of the SDK does not know. */
    UNKNOWN,
    ;

    internal companion object {
        fun fromWire(s: String?): DomainStatus {
            if (s == null || s == "DOMAIN_STATUS_UNSPECIFIED") return NOT_REGISTERED
            val name = s.removePrefix("DOMAIN_STATUS_")
            return entries.firstOrNull { it.name == name && it != NOT_REGISTERED && it != UNKNOWN } ?: UNKNOWN
        }
    }
}

/** An email address with an optional display name. */
public data class Address @JvmOverloads public constructor(
    val email: String,
    val name: String = "",
) {
    public companion object {
        private val ANGLE = Regex("""^\s*(.*?)\s*<([^<>\s]+)>\s*$""")

        /** Parses `"Name <a@b.c>"` or `"a@b.c"`. Quotes around the name are removed. */
        @JvmStatic
        public fun parse(s: String): Address {
            val m = ANGLE.matchEntire(s) ?: return Address(s.trim())
            val name = m.groupValues[1].let { if (it.length >= 2 && it.startsWith('"') && it.endsWith('"')) it.substring(1, it.length - 1) else it }
            return Address(m.groupValues[2], name)
        }
    }
}

/** A file attached to a message. All attachments of a message together may be 5 MB at most. */
public class Attachment(
    public val filename: String,
    public val contentType: String,
    public val content: ByteArray,
) {
    override fun equals(other: Any?): Boolean =
        other is Attachment && filename == other.filename && contentType == other.contentType && content.contentEquals(other.content)

    override fun hashCode(): Int = (filename.hashCode() * 31 + contentType.hashCode()) * 31 + content.contentHashCode()

    override fun toString(): String = "Attachment(filename=$filename, contentType=$contentType, ${content.size} bytes)"
}

/**
 * A message to send. From Java, use [Message.builder].
 *
 * @property from Optional when the application has a default From address; a From without a name gets the default name.
 * @property to 1 to 50 recipients.
 * @property html,text At least one is required.
 * @property priority Null uses the token's default.
 * @property tags Shown in the admin UI and in events, never sent to the recipient. Do not put personal data in tags.
 * @property idempotencyKey 1 to 128 printable ASCII characters. Pass your own event id to make retries across process
 *   restarts safe. Generated when null.
 * @property onBehalfOf Platform applications only: the application the message belongs to.
 * @property headers Allow-listed extra headers: `List-Unsubscribe`, `List-Unsubscribe-Post`
 *   (`List-Unsubscribe=One-Click`) and `List-Id`.
 * @property bypassSuppression Send even to suppressed recipients. Only with [Priority.CRITICAL].
 */
public data class Message(
    val to: List<Address>,
    val subject: String,
    val html: String? = null,
    val text: String? = null,
    val from: Address? = null,
    val replyTo: Address? = null,
    val attachments: List<Attachment> = emptyList(),
    val priority: Priority? = null,
    val tags: Map<String, String> = emptyMap(),
    val idempotencyKey: String? = null,
    val onBehalfOf: String? = null,
    val headers: Map<String, String> = emptyMap(),
    val bypassSuppression: Boolean = false,
) {
    // Bodies and addresses never reach a log line through toString.
    override fun toString(): String =
        "Message(to=${to.size} recipient(s), priority=$priority, idempotencyKey=$idempotencyKey)"

    public companion object {
        /** A builder, mainly for Java. */
        @JvmStatic
        public fun builder(): Builder = Builder()
    }

    /** Builds a [Message] step by step. Address arguments take `"Name <a@b.c>"` or `"a@b.c"`. */
    public class Builder internal constructor() {
        private val to = mutableListOf<Address>()
        private var subject: String = ""
        private var html: String? = null
        private var text: String? = null
        private var from: Address? = null
        private var replyTo: Address? = null
        private val attachments = mutableListOf<Attachment>()
        private var priority: Priority? = null
        private val tags = linkedMapOf<String, String>()
        private var idempotencyKey: String? = null
        private var onBehalfOf: String? = null
        private val headers = linkedMapOf<String, String>()
        private var bypassSuppression: Boolean = false

        public fun to(address: String): Builder = apply { to += Address.parse(address) }
        public fun to(address: Address): Builder = apply { to += address }
        public fun subject(subject: String): Builder = apply { this.subject = subject }
        public fun html(html: String?): Builder = apply { this.html = html }
        public fun text(text: String?): Builder = apply { this.text = text }
        public fun from(address: String): Builder = apply { from = Address.parse(address) }
        public fun from(address: Address?): Builder = apply { from = address }
        public fun replyTo(address: String): Builder = apply { replyTo = Address.parse(address) }
        public fun replyTo(address: Address?): Builder = apply { replyTo = address }
        public fun attachment(attachment: Attachment): Builder = apply { attachments += attachment }
        public fun priority(priority: Priority?): Builder = apply { this.priority = priority }
        public fun tag(key: String, value: String): Builder = apply { tags[key] = value }
        public fun idempotencyKey(key: String?): Builder = apply { idempotencyKey = key }
        public fun onBehalfOf(app: String?): Builder = apply { onBehalfOf = app }
        public fun header(name: String, value: String): Builder = apply { headers[name] = value }
        public fun bypassSuppression(bypass: Boolean): Builder = apply { bypassSuppression = bypass }

        public fun build(): Message = Message(
            to = to.toList(), subject = subject, html = html, text = text, from = from, replyTo = replyTo,
            attachments = attachments.toList(), priority = priority, tags = tags.toMap(),
            idempotencyKey = idempotencyKey, onBehalfOf = onBehalfOf, headers = headers.toMap(),
            bypassSuppression = bypassSuppression,
        )
    }
}

/** The answer to [OpenOutbox.send]. */
public data class SendResult(
    val messageId: String,
    /** [Status.QUEUED], [Status.TEST] (test token: recorded, not sent) or [Status.SUPPRESSED]; a repeat of an earlier request returns that message's current status. */
    val status: Status,
    /** The priority the message was queued with. */
    val priority: Priority,
)

/** One event of a message. */
public data class MailEvent(
    /** Also the cursor for [OpenOutbox.listEvents]. */
    val eventId: String,
    val messageId: String,
    /** queued, sent, delivered, bounced, complained, suppressed, rejected, failed, test, … */
    val type: String,
    /** For example the bounce type; never an address. */
    val detail: String,
    /** RFC 3339. */
    val occurredAt: String,
)

/** A page of events and the cursor to pass next time. */
public data class EventPage(
    val events: List<MailEvent>,
    /** Pass as the cursor next time; equals the cursor you passed when there are no new events. */
    val nextCursor: String,
)

/** A message's current state and event history, as [OpenOutbox.getMessage] returns it. */
public data class MessageInfo(
    val messageId: String,
    val status: Status,
    val priority: Priority,
    val from: String,
    /** The recipient's domain; the full address is not returned. */
    val recipientDomain: String,
    val onBehalfOf: String,
    val tags: Map<String, String>,
    /** RFC 3339. */
    val createdAt: String,
    /** RFC 3339; empty until sent. */
    val sentAt: String,
    val sesMessageId: String,
    val events: List<MailEvent>,
)

/** One suppression entry of an address for one of the application's own sender domains. */
public data class Suppression(
    val senderDomain: String,
    /** bounce, transient, complaint or manual. */
    val reason: String,
    /** RFC 3339. */
    val createdAt: String,
    /** RFC 3339; empty when permanent. */
    val expiresAt: String,
)

/** An application, as [OpenOutbox.getIdentity] names it. */
public data class App(val slug: String, val name: String)

/** The application's default From. */
public data class DefaultFrom(
    /** Used by a request without a From address; empty when only a default name is set. */
    val address: String,
    /** Used by a request without a display name. */
    val name: String,
)

/** One sender rule of the application. */
public data class IdentitySender(
    /** The rule as stored: an address, every address of a domain (`*@acme.example`) or a prefix (`noreply-*@acme.example`). */
    val pattern: String,
    val domain: String,
    val status: DomainStatus,
    /** Machine-readable reason when not ready. */
    val detail: String,
    /** Send takes a From address of this rule now: the domain is ready and the rule allows the address. */
    val sendable: Boolean,
)

/** A token's mode. */
public enum class Mode {
    /** Sends mail. */
    LIVE,

    /** Records messages without sending them. */
    TEST,

    /** A mode this version of the SDK does not know. */
    UNKNOWN,
    ;

    internal companion object {
        fun fromWire(s: String?): Mode = when (s) {
            "live" -> LIVE
            "test" -> TEST
            else -> UNKNOWN
        }
    }
}

/** Who the token is and which senders its application may use. */
public data class Identity(
    val app: App,
    val mode: Mode,
    /** The token's scopes, as stored. */
    val scopes: List<String>,
    /** Null when the application has no default From. */
    val defaultFrom: DefaultFrom?,
    val senders: List<IdentitySender>,
)

/**
 * Every failure of a call. [code] is the Connect code (`invalid_argument`, `permission_denied`, `unavailable`, …),
 * [reason] the service's machine-readable reason (`sender_not_allowed`, `domain_not_ready`, `hourly_limit`, …).
 * [unavailable] is true when the service could not be reached, or kept answering with a retryable code, after the
 * retries: the caller may try again later, and a message is never queued twice.
 *
 * Network errors and timeouts are wrapped too (code `unavailable` or `deadline_exceeded`), with the original
 * exception as [cause]. An interrupted blocking call is code `canceled`, reason `interrupted`. From Java, read
 * [unavailable] with `isUnavailable()`.
 */
public class OpenOutboxException @JvmOverloads public constructor(
    public val code: String,
    public val reason: String,
    @get:JvmName("isUnavailable")
    public val unavailable: Boolean,
    cause: Throwable? = null,
) : Exception("openoutbox: $code: $reason", cause)
