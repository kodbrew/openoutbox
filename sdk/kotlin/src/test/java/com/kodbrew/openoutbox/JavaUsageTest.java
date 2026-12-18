package com.kodbrew.openoutbox;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.junit.jupiter.api.Assertions.fail;

import java.nio.charset.StandardCharsets;
import java.util.List;
import org.junit.jupiter.api.Test;

/** The library as a Java caller sees it: a builder for messages and blocking methods. */
class JavaUsageTest {
    @Test
    void sendAndReadFromJava() throws Exception {
        try (StubServer srv = new StubServer(r -> {
            if (r.getPath().endsWith("/Send")) {
                return new StubServer.Reply(200, OpenOutboxTestKt.SEND_OK);
            }
            if (r.getPath().endsWith("/GetMessage")) {
                return new StubServer.Reply(200, OpenOutboxTestKt.MESSAGE);
            }
            if (r.getPath().endsWith("/ListEvents")) {
                return new StubServer.Reply(200, "{\"events\":[],\"nextCursor\":\"e9\"}");
            }
            if (r.getPath().endsWith("/GetSuppression")) {
                return new StubServer.Reply(200, "{}");
            }
            if (r.getPath().endsWith("/RemoveSuppression")) {
                return new StubServer.Reply(200, "{\"removed\":1}");
            }
            return new StubServer.Reply(200, OpenOutboxTestKt.IDENTITY);
        })) {
            OpenOutbox.Blocking mail = new OpenOutbox(srv.getUrl(), "oobs_test_x").blocking();

            Message message = Message.builder()
                    .from("Acme <no-reply@acme.example>")
                    .to("someone@example.com")
                    .to(new Address("other@example.com", "Other"))
                    .subject("Your receipt")
                    .text("Thanks.")
                    .html("<p>Thanks.</p>")
                    .priority(Priority.CRITICAL)
                    .tag("kind", "receipt")
                    .attachment(new Attachment("r.txt", "text/plain", "r".getBytes(StandardCharsets.UTF_8)))
                    .idempotencyKey("receipt-1042")
                    .build();
            assertEquals(2, message.getTo().size());
            assertEquals(new Address("no-reply@acme.example", "Acme"), message.getFrom());

            SendResult res = mail.send(message);
            assertEquals("m1", res.getMessageId());
            assertEquals(Status.QUEUED, res.getStatus());
            assertEquals(Priority.CRITICAL, res.getPriority());

            MessageInfo info = mail.getMessage(res.getMessageId());
            assertEquals(Status.DELIVERED, info.getStatus());
            assertEquals(2, info.getEvents().size());

            EventPage page = mail.listEvents();
            assertTrue(page.getEvents().isEmpty());
            assertEquals("e9", page.getNextCursor());
            assertEquals("e9", mail.listEvents("e9", 10).getNextCursor());

            List<Suppression> entries = mail.getSuppression("someone@example.com");
            assertTrue(entries.isEmpty());
            assertEquals(1, mail.removeSuppression("someone@example.com"));

            Identity id = mail.getIdentity();
            assertEquals("shop", id.getApp().getSlug());
            assertEquals(DomainStatus.READY, id.getSenders().get(0).getStatus());
            assertTrue(id.getSenders().get(0).getSendable());
            assertEquals(7, srv.getRequests().size());
        }
    }

    @Test
    void errorsFromJava() throws Exception {
        try (StubServer srv = new StubServer(r ->
                new StubServer.Reply(403, "{\"code\":\"permission_denied\",\"message\":\"sender_not_allowed\"}"))) {
            OpenOutbox.Blocking mail = new OpenOutbox(srv.getUrl(), "oobs_test_x", 1000L).blocking();
            try {
                mail.send(Message.builder().to("someone@example.com").subject("Hi").text("Hello").build());
                fail("expected an OpenOutboxException");
            } catch (OpenOutboxException e) {
                assertEquals("permission_denied", e.getCode());
                assertEquals("sender_not_allowed", e.getReason());
                assertFalse(e.getUnavailable());
                assertNull(e.getCause());
            }
        }
    }

    @Test
    void constructorChecksFromJava() {
        try {
            new OpenOutbox("http://mail.example.com", "oobs_test_x");
            fail("plain http must be refused");
        } catch (IllegalArgumentException e) {
            assertTrue(e.getMessage().contains("https"));
        }
        new OpenOutbox("http://openoutbox:8080", "oobs_test_x", 5000L, true);
        assertEquals(new Address("a@b.c", "Name"), Address.parse("Name <a@b.c>"));
    }
}
