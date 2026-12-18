package com.kodbrew.openoutbox

import kotlinx.coroutines.runBlocking
import org.junit.jupiter.api.Assertions.assertEquals
import org.junit.jupiter.api.Assertions.assertFalse
import org.junit.jupiter.api.Assertions.assertNotNull
import org.junit.jupiter.api.Assertions.assertThrows
import org.junit.jupiter.api.Assertions.assertTrue
import org.junit.jupiter.api.Assumptions.assumeTrue
import org.junit.jupiter.api.Test
import java.util.UUID

/**
 * Runs against a live server: OPENOUTBOX_IT_URL and OPENOUTBOX_IT_KEY (a test token with the scopes send and read),
 * and OPENOUTBOX_IT_FROM, an address the token's application may send from (its domain ready). Skipped when they are
 * not set, so a plain `gradle test` runs only the unit tests. CI starts a server from source for it.
 */
class IntegrationTest {
    private val url: String? = System.getenv("OPENOUTBOX_IT_URL")
    private val key: String? = System.getenv("OPENOUTBOX_IT_KEY")
    private val from: String? = System.getenv("OPENOUTBOX_IT_FROM")

    private fun client(): OpenOutbox {
        assumeTrue(!url.isNullOrEmpty() && !key.isNullOrEmpty() && !from.isNullOrEmpty(), "OPENOUTBOX_IT_* is not set")
        return OpenOutbox(url!!, key!!)
    }

    private fun message(idempotencyKey: String? = null) = Message(
        from = Address(from!!, "Kotlin SDK"),
        to = listOf(Address("someone@example.com")),
        subject = "Kotlin SDK integration test",
        text = "Hello from the Kotlin SDK.",
        html = "<p>Hello from the Kotlin SDK.</p>",
        priority = Priority.TRANSACTIONAL,
        tags = mapOf("suite" to "kotlin_it"),
        idempotencyKey = idempotencyKey,
    )

    @Test
    fun `getIdentity describes the test token`() = runBlocking {
        val id = client().getIdentity()
        assertEquals(Mode.TEST, id.mode)
        assertTrue(id.app.slug.isNotEmpty())
        assertTrue("send" in id.scopes && "read" in id.scopes, id.scopes.toString())
        val sender = id.senders.firstOrNull { it.pattern == from || it.pattern == "*@" + from!!.substringAfter('@') }
        assertNotNull(sender, "no sender rule for the test From address")
        assertEquals(DomainStatus.READY, sender!!.status)
        assertTrue(sender.sendable)
    }

    @Test
    fun `send queues a test message that getMessage and listEvents report`() = runBlocking {
        val mail = client()
        val start = mail.listEvents("", 500)
        var cursor = start.nextCursor
        // Page to the end, so the new message's events come after the cursor.
        while (true) {
            val page = mail.listEvents(cursor, 500)
            if (page.events.isEmpty()) break
            cursor = page.nextCursor
        }

        val key = "kotlin-it-${UUID.randomUUID()}"
        val res = mail.send(message(key))
        assertTrue(res.messageId.isNotEmpty())
        assertEquals(Status.TEST, res.status)
        assertEquals(Priority.TRANSACTIONAL, res.priority)

        // The same key returns the same message instead of queueing a second one.
        assertEquals(res.messageId, mail.send(message(key)).messageId)

        val info = mail.getMessage(res.messageId)
        assertEquals(res.messageId, info.messageId)
        assertEquals(Status.TEST, info.status)
        assertEquals("example.com", info.recipientDomain)
        assertEquals(mapOf("suite" to "kotlin_it"), info.tags)
        assertTrue(info.createdAt.isNotEmpty())

        val events = mail.listEvents(cursor, 500).events
        assertTrue(events.any { it.messageId == res.messageId }, "no event for the new message after $cursor")
    }

    @Test
    fun `getSuppression is empty for an address that never bounced`() = runBlocking {
        assertTrue(client().getSuppression("never-bounced-${UUID.randomUUID()}@example.com").isEmpty())
    }

    @Test
    fun `server errors keep their code and reason`() {
        val mail = client()
        val notAllowed = assertThrows(OpenOutboxException::class.java) {
            runBlocking { mail.send(message().copy(from = Address("someone@not-allowed.example"))) }
        }
        assertEquals("permission_denied", notAllowed.code)
        assertEquals("sender_not_allowed", notAllowed.reason)
        assertFalse(notAllowed.unavailable)

        val missing = assertThrows(OpenOutboxException::class.java) { runBlocking { mail.getMessage(UUID.randomUUID().toString()) } }
        assertEquals("not_found", missing.code)
        assertEquals("message_not_found", missing.reason)

        val badToken = OpenOutbox(url!!, "oobs_test_wrong")
        val unauth = assertThrows(OpenOutboxException::class.java) { runBlocking { badToken.getIdentity() } }
        assertEquals("unauthenticated", unauth.code)
        assertFalse(unauth.unavailable)
    }
}
