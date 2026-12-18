package com.kodbrew.openoutbox

import kotlinx.coroutines.runBlocking
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import org.junit.jupiter.api.Assertions.assertEquals
import org.junit.jupiter.api.Assertions.assertFalse
import org.junit.jupiter.api.Assertions.assertNull
import org.junit.jupiter.api.Assertions.assertThrows
import org.junit.jupiter.api.Assertions.assertTrue
import org.junit.jupiter.api.Test
import java.io.IOException
import java.net.ServerSocket
import java.util.concurrent.atomic.AtomicInteger

const val SEND_OK = """{"messageId":"m1","status":"STATUS_QUEUED","priority":"PRIORITY_CRITICAL","newField":1}"""

const val MESSAGE = """{"message":{"messageId":"m1","status":"STATUS_DELIVERED","priority":"PRIORITY_BULK",
"from":"no-reply@acme.example","recipientDomain":"example.com","tags":{"kind":"receipt"},
"createdAt":"2026-12-01T10:00:00Z","sentAt":"2026-12-01T10:00:01Z","sesMessageId":"ses-1",
"events":[{"eventId":"e1","messageId":"m1","type":"queued","occurredAt":"2026-12-01T10:00:00Z"},
{"eventId":"e2","messageId":"m1","type":"delivered","detail":"","occurredAt":"2026-12-01T10:00:02Z"}]}}"""

const val IDENTITY = """{"app":{"slug":"shop","name":"Shop"},"mode":"live","scopes":["send","read"],
"defaultFrom":{"address":"no-reply@shop.example","name":"Shop"},
"senders":[{"pattern":"*@shop.example","domain":"shop.example","status":"DOMAIN_STATUS_READY","sendable":true},
{"pattern":"news@mail.shop.example","domain":"mail.shop.example","status":"DOMAIN_STATUS_VERIFYING","detail":"dkim_pending"},
{"pattern":"a@other.example","domain":"other.example","detail":"domain_not_registered"},
{"pattern":"b@new.example","domain":"new.example","status":"DOMAIN_STATUS_SOMETHING_NEW"}]}"""

const val UNAVAILABLE = """{"code":"unavailable","message":"store unavailable"}"""

class OpenOutboxTest {
    private fun body(r: StubServer.Req): JsonObject = Json.parseToJsonElement(r.body).jsonObject

    private fun client(srv: StubServer, retries: Int = 3, timeoutMillis: Long = 10_000) =
        OpenOutbox(srv.url, "oobs_test_x", timeoutMillis = timeoutMillis, retries = retries, retryBaseMillis = 1)

    @Test
    fun `send posts Connect JSON with every field and decodes the answer`() = runBlocking {
        StubServer { StubServer.Reply(200, SEND_OK) }.use { srv ->
            val mail = OpenOutbox(srv.url + "/", "oobs_live_secret")
            val res = mail.send(
                Message(
                    from = Address.parse("Acme <no-reply@acme.example>"),
                    to = listOf(Address("a@example.com"), Address.parse("\"Bee\" <b@example.com>")),
                    replyTo = Address("help@acme.example"),
                    subject = "Reset",
                    html = "<p>hi</p>",
                    text = "hi",
                    attachments = listOf(Attachment("a.txt", "text/plain", "hello".toByteArray())),
                    priority = Priority.CRITICAL,
                    tags = mapOf("kind" to "reset"),
                    idempotencyKey = "reset-1",
                    onBehalfOf = "child",
                    headers = mapOf("List-Id" to "news.acme.example"),
                    bypassSuppression = true,
                ),
            )
            val req = srv.requests.single()
            assertEquals("POST", req.method)
            assertEquals("/openoutbox.v1.MailService/Send", req.path)
            assertEquals("Bearer oobs_live_secret", req.header("Authorization"))
            assertEquals("application/json", req.header("Content-Type"))
            assertEquals("1", req.header("Connect-Protocol-Version"))
            assertTrue(req.header("User-Agent")!!.startsWith("openoutbox-kotlin/"))
            val want = Json.parseToJsonElement(
                """{"idempotencyKey":"reset-1","to":[{"email":"a@example.com"},{"email":"b@example.com","name":"Bee"}],
                "subject":"Reset","from":{"email":"no-reply@acme.example","name":"Acme"},"replyTo":{"email":"help@acme.example"},
                "html":"<p>hi</p>","text":"hi","priority":"PRIORITY_CRITICAL","tags":{"kind":"reset"},"onBehalfOf":"child",
                "headers":{"List-Id":"news.acme.example"},"bypassSuppression":true,
                "attachments":[{"filename":"a.txt","contentType":"text/plain","content":"aGVsbG8="}]}""",
            )
            assertEquals(want, body(req))
            assertEquals(SendResult("m1", Status.QUEUED, Priority.CRITICAL), res)
        }
    }

    @Test
    fun `send leaves out empty fields and generates an idempotency key`() = runBlocking {
        StubServer { StubServer.Reply(200, """{"messageId":"m2","status":"STATUS_TEST","priority":"PRIORITY_TRANSACTIONAL"}""") }.use { srv ->
            val res = client(srv).send(Message(to = listOf(Address("a@example.com")), subject = "Hi", text = "Hello", html = ""))
            val b = body(srv.requests.single())
            assertEquals(setOf("idempotencyKey", "to", "subject", "text"), b.keys)
            val key = b["idempotencyKey"]!!.jsonPrimitive.content
            assertTrue(key.startsWith("sdk-") && key.length == 40, key)
            assertEquals(SendResult("m2", Status.TEST, Priority.TRANSACTIONAL), res)
        }
    }

    @Test
    fun `priorities map both ways`() = runBlocking {
        val wire = listOf("PRIORITY_CRITICAL", "PRIORITY_TRANSACTIONAL", "PRIORITY_BULK")
        var answer = ""
        StubServer { StubServer.Reply(200, """{"messageId":"m","status":"STATUS_QUEUED"$answer}""") }.use { srv ->
            val mail = client(srv)
            Priority.entries.forEachIndexed { i, p ->
                answer = ""","priority":"${wire[i]}""""
                val res = mail.send(Message(to = listOf(Address("a@example.com")), subject = "s", text = "t", priority = p))
                assertEquals(wire[i], body(srv.requests.last())["priority"]!!.jsonPrimitive.content)
                assertEquals(p, res.priority)
            }
            // The zero value is left out of the answer; like the TypeScript SDK it reads as transactional.
            answer = ""
            assertEquals(Priority.TRANSACTIONAL, mail.send(Message(listOf(Address("a@example.com")), "s", text = "t")).priority)
        }
    }

    @Test
    fun `statuses map from the wire`() {
        assertEquals(Status.QUEUED, Status.fromWire(null))
        assertEquals(Status.QUEUED, Status.fromWire("STATUS_UNSPECIFIED"))
        assertEquals(Mode.LIVE, Mode.fromWire("live"))
        assertEquals(Mode.UNKNOWN, Mode.fromWire("staging"))
        assertEquals(Mode.UNKNOWN, Mode.fromWire(""))
        assertEquals(Status.SUPPRESSED, Status.fromWire("STATUS_SUPPRESSED"))
        assertEquals(Status.TEST, Status.fromWire("STATUS_TEST"))
        assertEquals(Status.UNKNOWN, Status.fromWire("STATUS_NEW_ONE"))
        assertEquals(Status.UNKNOWN, Status.fromWire("STATUS_UNKNOWN"))
        assertEquals(DomainStatus.NOT_REGISTERED, DomainStatus.fromWire(null))
        assertEquals(DomainStatus.NOT_REGISTERED, DomainStatus.fromWire("DOMAIN_STATUS_UNSPECIFIED"))
        assertEquals(DomainStatus.BROKEN, DomainStatus.fromWire("DOMAIN_STATUS_BROKEN"))
        assertEquals(DomainStatus.UNKNOWN, DomainStatus.fromWire("DOMAIN_STATUS_NOT_REGISTERED"))
    }

    @Test
    fun `an invalid idempotency key is refused before anything is sent`() {
        StubServer { StubServer.Reply(200, SEND_OK) }.use { srv ->
            val mail = client(srv)
            for (key in listOf("", "has space", "ü", "x".repeat(129))) {
                val e = assertThrows(OpenOutboxException::class.java) {
                    runBlocking { mail.send(Message(listOf(Address("a@example.com")), "s", text = "t", idempotencyKey = key)) }
                }
                assertEquals("invalid_argument", e.code)
                assertEquals("invalid_idempotency_key", e.reason)
                assertFalse(e.unavailable)
            }
            assertTrue(srv.requests.isEmpty())
            runBlocking { mail.send(Message(listOf(Address("a@example.com")), "s", text = "t", idempotencyKey = "~".repeat(128))) }
            assertEquals(1, srv.requests.size)
        }
    }

    @Test
    fun `getMessage sends the id and decodes the message`() = runBlocking {
        StubServer { StubServer.Reply(200, MESSAGE) }.use { srv ->
            val m = client(srv).getMessage("m1")
            val req = srv.requests.single()
            assertEquals("/openoutbox.v1.MailService/GetMessage", req.path)
            assertEquals("""{"messageId":"m1"}""", req.body)
            assertEquals(
                MessageInfo(
                    messageId = "m1", status = Status.DELIVERED, priority = Priority.BULK, from = "no-reply@acme.example",
                    recipientDomain = "example.com", onBehalfOf = "", tags = mapOf("kind" to "receipt"),
                    createdAt = "2026-12-01T10:00:00Z", sentAt = "2026-12-01T10:00:01Z", sesMessageId = "ses-1",
                    events = listOf(
                        MailEvent("e1", "m1", "queued", "", "2026-12-01T10:00:00Z"),
                        MailEvent("e2", "m1", "delivered", "", "2026-12-01T10:00:02Z"),
                    ),
                ),
                m,
            )
        }
    }

    @Test
    fun `listEvents sends the cursor and limit and returns the next cursor`() = runBlocking {
        StubServer { r ->
            if (r.body.contains("\"after\":\"\"")) {
                StubServer.Reply(200, """{"events":[{"eventId":"e1","messageId":"m1","type":"test","occurredAt":"t"}],"nextCursor":"e1"}""")
            } else {
                StubServer.Reply(200, "{}")
            }
        }.use { srv ->
            val mail = client(srv)
            val first = mail.listEvents()
            assertEquals("/openoutbox.v1.MailService/ListEvents", srv.requests[0].path)
            assertEquals("""{"after":"","limit":100}""", srv.requests[0].body)
            assertEquals(EventPage(listOf(MailEvent("e1", "m1", "test", "", "t")), "e1"), first)

            val next = mail.listEvents(first.nextCursor, 5)
            assertEquals("""{"after":"e1","limit":5}""", srv.requests[1].body)
            assertEquals(EventPage(emptyList(), "e1"), next)
        }
    }

    @Test
    fun `suppression calls send the address and decode the answer`() = runBlocking {
        StubServer { r ->
            if (r.path.endsWith("/GetSuppression")) {
                StubServer.Reply(
                    200,
                    """{"suppressions":[{"senderDomain":"acme.example","reason":"bounce","createdAt":"2026-12-01T10:00:00Z"}]}""",
                )
            } else {
                StubServer.Reply(200, """{"removed":2}""")
            }
        }.use { srv ->
            val mail = client(srv)
            assertEquals(
                listOf(Suppression("acme.example", "bounce", "2026-12-01T10:00:00Z", "")),
                mail.getSuppression("a@example.com"),
            )
            assertEquals("""{"address":"a@example.com"}""", srv.requests[0].body)
            assertEquals(2, mail.removeSuppression("a@example.com"))
            assertEquals("/openoutbox.v1.MailService/RemoveSuppression", srv.requests[1].path)
            assertEquals("""{"address":"a@example.com"}""", srv.requests[1].body)
        }
        StubServer { StubServer.Reply(200, "{}") }.use { srv ->
            assertEquals(emptyList<Suppression>(), client(srv).getSuppression("a@example.com"))
            assertEquals(0, client(srv).removeSuppression("a@example.com"))
        }
    }

    @Test
    fun `getIdentity decodes the token's application and senders`() = runBlocking {
        StubServer { StubServer.Reply(200, IDENTITY) }.use { srv ->
            val id = client(srv).getIdentity()
            assertEquals("/openoutbox.v1.MailService/GetIdentity", srv.requests.single().path)
            assertEquals("{}", srv.requests.single().body)
            assertEquals(App("shop", "Shop"), id.app)
            assertEquals(Mode.LIVE, id.mode)
            assertEquals(listOf("send", "read"), id.scopes)
            assertEquals(DefaultFrom("no-reply@shop.example", "Shop"), id.defaultFrom)
            assertEquals(
                listOf(
                    IdentitySender("*@shop.example", "shop.example", DomainStatus.READY, "", true),
                    IdentitySender("news@mail.shop.example", "mail.shop.example", DomainStatus.VERIFYING, "dkim_pending", false),
                    IdentitySender("a@other.example", "other.example", DomainStatus.NOT_REGISTERED, "domain_not_registered", false),
                    IdentitySender("b@new.example", "new.example", DomainStatus.UNKNOWN, "", false),
                ),
                id.senders,
            )
        }
        StubServer { StubServer.Reply(200, """{"app":{"slug":"s"},"mode":"test"}""") }.use { srv ->
            val id = client(srv).getIdentity()
            assertNull(id.defaultFrom)
            assertEquals(Mode.TEST, id.mode)
            assertTrue(id.senders.isEmpty())
        }
    }

    @Test
    fun `retryable codes are retried with backoff and the same idempotency key`() = runBlocking {
        val calls = AtomicInteger()
        StubServer {
            when (calls.incrementAndGet()) {
                1 -> StubServer.Reply(503, UNAVAILABLE)
                2 -> StubServer.Reply(500, """{"code":"unknown","message":"x"}""")
                3 -> StubServer.Reply(409, """{"code":"aborted","message":"x"}""")
                4 -> StubServer.Reply(504, """{"code":"deadline_exceeded","message":"x"}""")
                else -> StubServer.Reply(200, SEND_OK)
            }
        }.use { srv ->
            val mail = OpenOutbox(srv.url, "oobs_test_x", retries = 4, retryBaseMillis = 5)
            val started = System.nanoTime()
            val res = mail.send(Message(listOf(Address("a@example.com")), "s", text = "t"))
            val tookMs = (System.nanoTime() - started) / 1_000_000
            assertEquals("m1", res.messageId)
            assertEquals(5, srv.requests.size)
            val keys = srv.requests.map { body(it)["idempotencyKey"]!!.jsonPrimitive.content }.toSet()
            assertEquals(1, keys.size)
            assertEquals(1, srv.requests.map { it.body }.toSet().size)
            // 5 + 20 + 80 + 320 ms of backoff.
            assertTrue(tookMs >= 425, "took $tookMs ms")
        }
    }

    @Test
    fun `after the retries a retryable failure is unavailable`() {
        StubServer { StubServer.Reply(503, UNAVAILABLE) }.use { srv ->
            val e = assertThrows(OpenOutboxException::class.java) { runBlocking { client(srv, retries = 2).getIdentity() } }
            assertEquals("unavailable", e.code)
            assertEquals("store unavailable", e.reason)
            assertTrue(e.unavailable)
            assertEquals("openoutbox: unavailable: store unavailable", e.message)
            assertEquals(3, srv.requests.size)
        }
        StubServer { StubServer.Reply(503, UNAVAILABLE) }.use { srv ->
            assertThrows(OpenOutboxException::class.java) { runBlocking { client(srv).getIdentity() } }
            assertEquals(4, srv.requests.size)
        }
    }

    @Test
    fun `other codes are not retried and keep the server's reason`() {
        val cases = listOf(
            403 to """{"code":"permission_denied","message":"sender_not_allowed"}""",
            429 to """{"code":"resource_exhausted","message":"hourly_limit"}""",
            400 to """{"code":"invalid_argument","message":"invalid_to"}""",
            401 to """{"code":"unauthenticated","message":"invalid_token"}""",
            404 to """{"code":"not_found","message":"message_not_found"}""",
        )
        for ((status, reply) in cases) {
            StubServer { StubServer.Reply(status, reply) }.use { srv ->
                val e = assertThrows(OpenOutboxException::class.java) {
                    runBlocking { client(srv).send(Message(listOf(Address("a@example.com")), "s", text = "t")) }
                }
                val want = Json.parseToJsonElement(reply).jsonObject
                assertEquals(want["code"]!!.jsonPrimitive.content, e.code)
                assertEquals(want["message"]!!.jsonPrimitive.content, e.reason)
                assertFalse(e.unavailable)
                assertEquals(1, srv.requests.size)
            }
        }
    }

    @Test
    fun `an answer without a Connect error body maps like connect-go`() {
        // status, content type, body, code, retried
        val cases = listOf(
            listOf(400, "text/html", "<p>bad</p>", "internal", false),
            listOf(400, "application/json", "{}", "internal", false),
            listOf(401, "text/plain", "no", "unauthenticated", false),
            listOf(403, "text/plain", "no", "permission_denied", false),
            listOf(404, "text/plain", "not here", "unimplemented", false),
            listOf(429, "text/plain", "slow down", "unavailable", true),
            listOf(500, "text/plain", "oops", "unknown", true),
            listOf(502, "text/html", "<html>bad gateway</html>", "unavailable", true),
            listOf(503, "text/plain", "down", "unavailable", true),
            listOf(504, "text/plain", "slow", "unavailable", true),
            listOf(418, "text/plain", "teapot", "unknown", true),
        )
        for ((status, type, body, code, retried) in cases) {
            StubServer { StubServer.Reply(status as Int, body as String, contentType = type as String) }.use { srv ->
                val e = assertThrows(OpenOutboxException::class.java) { runBlocking { client(srv, retries = 1).getIdentity() } }
                assertEquals(code, e.code, "$status")
                assertEquals("http_$status", e.reason, "$status")
                assertEquals(retried, e.unavailable, "$status")
                assertEquals(if (retried == true) 2 else 1, srv.requests.size, "$status")
            }
        }
    }

    @Test
    fun `redirects of every kind are not followed and not retried`() {
        StubServer { StubServer.Reply(200, SEND_OK) }.use { target ->
            for ((status, location) in listOf(302 to target.url, 307 to target.url, 308 to "http://api.localhost:1")) {
                StubServer { StubServer.Reply(status, headers = mapOf("Location" to location + "/x")) }.use { srv ->
                    val e = assertThrows(OpenOutboxException::class.java) {
                        runBlocking { client(srv).send(Message(listOf(Address("a@example.com")), "s", text = "t")) }
                    }
                    assertEquals("http_$status", e.code)
                    assertEquals("http_$status", e.reason)
                    assertFalse(e.unavailable)
                    assertEquals(1, srv.requests.size)
                }
            }
            assertEquals(0, target.requests.size)
        }
    }

    @Test
    fun `an oversized answer is not retried`() {
        val big = "{\"messageId\":\"" + "x".repeat((16 shl 20) + 10) + "\"}"
        StubServer { StubServer.Reply(200, big) }.use { srv ->
            val e = assertThrows(OpenOutboxException::class.java) {
                runBlocking { client(srv).send(Message(listOf(Address("a@example.com")), "s", text = "t")) }
            }
            assertEquals("internal", e.code)
            assertEquals("response_too_large", e.reason)
            assertFalse(e.unavailable)
            assertEquals(1, srv.requests.size)
        }
    }

    @Test
    fun `a send answer without messageId is invalid_response`() {
        StubServer { StubServer.Reply(200, """{"status":"STATUS_QUEUED"}""") }.use { srv ->
            val e = assertThrows(OpenOutboxException::class.java) {
                runBlocking { client(srv).send(Message(listOf(Address("a@example.com")), "s", text = "t")) }
            }
            assertEquals("internal", e.code)
            assertEquals("invalid_response", e.reason)
            assertEquals(1, srv.requests.size)
        }
    }

    @Test
    fun `errors do not echo the userinfo of baseUrl`() {
        for (url in listOf("http://user:pa55@openoutbox:8080", "ftp://user:pa55@mail.example.com")) {
            val e = assertThrows(IllegalArgumentException::class.java) { OpenOutbox(url, "oobs_test_x") }
            assertFalse(e.message!!.contains("pa55") || e.message!!.contains("user"), e.message)
        }
    }

    @Test
    fun `a 2xx answer that does not decode is an error and is not retried`() {
        StubServer { StubServer.Reply(200, "not json", contentType = "text/plain") }.use { srv ->
            val e = assertThrows(OpenOutboxException::class.java) { runBlocking { client(srv).getIdentity() } }
            assertEquals("internal", e.code)
            assertEquals("invalid_response", e.reason)
            assertFalse(e.unavailable)
            assertEquals(1, srv.requests.size)
        }
    }

    @Test
    fun `timeouts are retried and end as deadline_exceeded`() {
        StubServer { StubServer.Reply(200, SEND_OK, delayMillis = 2_000) }.use { srv ->
            val started = System.nanoTime()
            val e = assertThrows(OpenOutboxException::class.java) {
                runBlocking { client(srv, retries = 1, timeoutMillis = 200).send(Message(listOf(Address("a@example.com")), "s", text = "t")) }
            }
            val tookMs = (System.nanoTime() - started) / 1_000_000
            assertEquals("deadline_exceeded", e.code)
            assertEquals("timeout", e.reason)
            assertTrue(e.unavailable)
            assertEquals(2, srv.requests.size)
            assertEquals(1, srv.requests.map { body(it)["idempotencyKey"] }.toSet().size)
            assertTrue(tookMs < 1_500, "took $tookMs ms")
        }
    }

    @Test
    fun `a refused connection is unavailable after the retries`() {
        val port = ServerSocket(0).use { it.localPort }
        val mail = OpenOutbox("http://127.0.0.1:$port", "oobs_test_x", timeoutMillis = 1_000, retries = 2, retryBaseMillis = 1)
        val e = assertThrows(OpenOutboxException::class.java) { runBlocking { mail.getIdentity() } }
        assertEquals("unavailable", e.code)
        assertEquals("unreachable", e.reason)
        assertTrue(e.unavailable)
        assertTrue(e.cause is IOException, "cause ${e.cause}")
    }

    @Test
    fun `a redirect is not followed and fails as an error`() {
        StubServer { req ->
            if (req.path.startsWith("/elsewhere")) {
                StubServer.Reply(200, SEND_OK)
            } else {
                StubServer.Reply(307, headers = mapOf("Location" to "/elsewhere"))
            }
        }.use { srv ->
            val e = assertThrows(OpenOutboxException::class.java) {
                runBlocking { client(srv).send(Message(listOf(Address("a@example.com")), "s", text = "t")) }
            }
            assertEquals("http_307", e.code)
            assertFalse(e.unavailable)
            assertEquals(1, srv.requests.size)
            assertTrue(srv.requests.none { it.path.startsWith("/elsewhere") })
        }
    }

    @Test
    fun `plain http is refused except for loopback or with the opt-in`() {
        val err = assertThrows(IllegalArgumentException::class.java) { OpenOutbox("http://mail.example.com", "oobs_test_x") }
        assertEquals(
            "openoutbox: baseUrl must use https, got \"http://mail.example.com\". Plain http is allowed only for " +
                "localhost, 127.0.0.1 and ::1, or when you opt in with allowInsecureHttp = true (for a private network only).",
            err.message,
        )
        assertThrows(IllegalArgumentException::class.java) { OpenOutbox("http://openoutbox:8080", "oobs_test_x") }
        assertThrows(IllegalArgumentException::class.java) { OpenOutbox("ftp://mail.example.com", "oobs_test_x") }
        assertThrows(IllegalArgumentException::class.java) { OpenOutbox("mail.example.com", "oobs_test_x") }
        assertThrows(IllegalArgumentException::class.java) { OpenOutbox("https://", "oobs_test_x") }

        OpenOutbox("https://mail.example.com", "oobs_test_x")
        OpenOutbox("http://localhost:8080", "oobs_test_x")
        OpenOutbox("http://127.0.0.1:8080/", "oobs_test_x")
        OpenOutbox("http://[::1]:8080", "oobs_test_x")
        OpenOutbox("http://openoutbox:8080", "oobs_test_x", allowInsecureHttp = true)
    }

    @Test
    fun `a blocking call on an interrupted thread is canceled, keeps the flag and is not retried`() {
        StubServer { StubServer.Reply(503, UNAVAILABLE) }.use { srv ->
            val mail = client(srv).blocking()
            var error: Throwable? = null
            var flag = false
            val t = Thread {
                Thread.currentThread().interrupt()
                error = runCatching { mail.getIdentity() }.exceptionOrNull()
                flag = Thread.currentThread().isInterrupted
            }
            t.start()
            t.join(5_000)
            val e = error as? OpenOutboxException ?: throw AssertionError("expected OpenOutboxException, got $error")
            assertEquals("canceled", e.code)
            assertEquals("interrupted", e.reason)
            assertFalse(e.unavailable)
            assertTrue(e.cause is InterruptedException, "cause ${e.cause}")
            assertTrue(flag, "the interrupt flag was cleared")
            assertTrue(srv.requests.size <= 1, "retried after the interrupt: ${srv.requests.size} requests")
        }
    }

    @Test
    fun `interrupting a blocking call in flight stops it without a retry`() {
        StubServer { StubServer.Reply(200, SEND_OK, delayMillis = 3_000) }.use { srv ->
            val mail = client(srv).blocking()
            var error: Throwable? = null
            var flag = false
            val t = Thread {
                error = runCatching { mail.send(Message(listOf(Address("a@example.com")), "s", text = "t")) }.exceptionOrNull()
                flag = Thread.currentThread().isInterrupted
            }
            t.start()
            val deadline = System.nanoTime() + 5_000_000_000
            while (srv.requests.isEmpty() && System.nanoTime() < deadline) Thread.sleep(5)
            t.interrupt()
            t.join(5_000)
            assertFalse(t.isAlive, "the call did not stop")
            val e = error as? OpenOutboxException ?: throw AssertionError("expected OpenOutboxException, got $error")
            assertEquals("canceled", e.code)
            assertTrue(flag, "the interrupt flag was cleared")
            assertEquals(1, srv.requests.size)
        }
    }

    @Test
    fun `the User-Agent carries the SDK name and the build version`() = runBlocking {
        assertEquals(System.getProperty("openoutbox.version"), OpenOutbox.VERSION)
        StubServer { StubServer.Reply(200, "{}") }.use { srv ->
            client(srv).removeSuppression("a@example.com")
            assertEquals("openoutbox-kotlin/${OpenOutbox.VERSION}", srv.requests[0].header("User-Agent"))
        }
    }

    @Test
    fun `the API key needs an oobs_ or kbms_ live or test prefix`() {
        for (key in listOf("oobs_live_a", "oobs_test_a", "kbms_live_a", "kbms_test_a")) {
            OpenOutbox("https://mail.example.com", key)
        }
        for (key in listOf("", "oobs_", "oobs_prod_a", "sk_live_a", "OOBS_LIVE_a", " oobs_live_a")) {
            val e = assertThrows(IllegalArgumentException::class.java) { OpenOutbox("https://mail.example.com", key) }
            assertTrue(e.message!!.contains("api_key_format"), e.message)
        }
    }

    @Test
    fun `invalid options are refused`() {
        assertThrows(IllegalArgumentException::class.java) { OpenOutbox("https://mail.example.com", "oobs_test_x", timeoutMillis = 0) }
        assertThrows(IllegalArgumentException::class.java) { OpenOutbox("https://mail.example.com", "oobs_test_x", retries = -1) }
    }

    @Test
    fun `addresses parse like the TypeScript SDK`() {
        assertEquals(Address("a@b.c", "Name"), Address.parse("Name <a@b.c>"))
        assertEquals(Address("a@b.c", "Two Words"), Address.parse("\"Two Words\" <a@b.c>"))
        assertEquals(Address("a@b.c"), Address.parse("<a@b.c>"))
        assertEquals(Address("a@b.c"), Address.parse("  a@b.c "))
    }

    @Test
    fun `toString never shows addresses or bodies`() {
        val m = Message(listOf(Address("secret@example.com")), "Secret subject", text = "secret body", from = Address("from@example.com"))
        val s = m.toString()
        assertFalse(s.contains("secret") || s.contains("from@") || s.contains("Secret"), s)
        assertFalse(Attachment("f", "text/plain", "secret".toByteArray()).toString().contains("secret"))
    }
}
