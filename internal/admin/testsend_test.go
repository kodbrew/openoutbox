package admin

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/kodbrew/openoutbox/internal/api"
	"github.com/kodbrew/openoutbox/internal/auth"
	"github.com/kodbrew/openoutbox/internal/store"
)

// A test send goes through the application's rules and the queue, is audited with its result (a refusal too, the
// recipient masked), and is limited to five per admin per hour across replicas (the audit log counts).
func TestTestSend(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.srv.TestSend = (&api.Server{Store: e.st, Log: discard()}).SubmitWith
	s := e.login("root@example.org")
	path := "/admin/api/apps/acme/test-send"

	w := e.do(s, "POST", path, map[string]any{"from": "noreply@acme.example", "to": "Me@Example.net"})
	if w.Code != 200 {
		t.Fatalf("test send: %d %s", w.Code, w.Body)
	}
	var res struct {
		MessageID string `json:"message_id"`
		Status    string `json:"status"`
		Priority  int    `json:"priority"`
	}
	decodeBody(t, w, &res)
	if res.MessageID == "" || res.Status != store.StatusQueued || res.Priority != 2 {
		t.Fatalf("result = %+v", res)
	}
	var tokenID, via string
	var rcpts []string
	if err := e.st.Pool().QueryRow(ctx, `SELECT token_id, tags->>'kbmail_via', recipients FROM messages WHERE id = $1`, res.MessageID).
		Scan(&tokenID, &via, &rcpts); err != nil {
		t.Fatal(err)
	}
	if tokenID != "admin-test" || via != "admin_test" || len(rcpts) != 1 || rcpts[0] != "me@example.net" {
		t.Fatalf("queued message: token %q via %q recipients %v", tokenID, via, rcpts)
	}

	// The rules decide as for the application's own mail: a priority the sender rule does not allow is refused, and
	// the refusal is audited.
	if w := e.do(s, "PATCH", "/admin/api/apps/acme/rules/*@acme.example", map[string]any{"priorities": []int{3}}); w.Code != 200 {
		t.Fatalf("limit priorities: %d %s", w.Code, w.Body)
	}
	w = e.do(s, "POST", path, map[string]any{"from": "noreply@acme.example", "to": "me@example.net", "priority": 2})
	if w.Code != http.StatusUnprocessableEntity || errCode(t, w) != "priority_not_allowed_for_sender" ||
		!strings.Contains(w.Body.String(), "transactional") {
		t.Fatalf("priority refused: %d %s", w.Code, w.Body)
	}
	w = e.do(s, "POST", path, map[string]any{"from": "noreply@else.example", "to": "me@example.net", "priority": 3})
	if w.Code != http.StatusUnprocessableEntity || errCode(t, w) != "sender_not_allowed" {
		t.Fatalf("sender refused: %d %s", w.Code, w.Body)
	}
	if w := e.do(s, "POST", path, map[string]any{"from": "noreply@acme.example", "to": "not an address"}); w.Code != 400 {
		t.Fatalf("bad recipient: %d %s", w.Code, w.Body)
	}
	var after []string
	rows, err := e.st.Pool().Query(ctx, `SELECT after::text FROM audit_log WHERE action = 'app.test_send' AND target = 'acme' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			t.Fatal(err)
		}
		after = append(after, a)
	}
	if len(after) != 3 || !strings.Contains(after[0], `"result": "queued"`) || !strings.Contains(after[0], `"to": "m***@example.net"`) ||
		!strings.Contains(after[1], `"reason": "priority_not_allowed_for_sender"`) || !strings.Contains(after[2], `"result": "refused"`) {
		t.Fatalf("audit rows: %v", after)
	}
	if strings.Contains(strings.Join(after, " "), "me@example.net") {
		t.Fatal("the recipient's address reached the audit log")
	}

	// Two more make five in the hour; the sixth is refused, not sent and not audited.
	for i := 0; i < 2; i++ {
		if w := e.do(s, "POST", path, map[string]any{"from": "news@acme.example", "to": "me@example.net", "priority": 3}); w.Code != 200 {
			t.Fatalf("send %d: %d %s", i, w.Code, w.Body)
		}
	}
	before := e.auditCount()
	w = e.do(s, "POST", path, map[string]any{"from": "news@acme.example", "to": "me@example.net", "priority": 3})
	if w.Code != http.StatusTooManyRequests || errCode(t, w) != "test_send_limit" || !strings.Contains(w.Body.String(), "try again in") {
		t.Fatalf("sixth send: %d %s", w.Code, w.Body)
	}
	if e.auditCount() != before {
		t.Fatal("a refused-by-limit send was audited")
	}
	var queued int
	_ = e.st.Pool().QueryRow(ctx, `SELECT count(*) FROM messages WHERE token_id = 'admin-test'`).Scan(&queued)
	if queued != 3 {
		t.Fatalf("queued test messages = %d, want 3", queued)
	}
	// The limit is per admin: another admin still may.
	if _, err := e.st.CreateUser(ctx, "second@example.org", "", store.RoleAdmin, auth.HashPassword("correct horse battery")); err != nil {
		t.Fatal(err)
	}
	if w := e.do(e.login("second@example.org"), "POST", path, map[string]any{"from": "news@acme.example", "to": "me@example.net",
		"priority": 3}); w.Code != 200 {
		t.Fatalf("another admin: %d %s", w.Code, w.Body)
	}
	// An hour later the first admin may again.
	if _, err := e.st.Pool().Exec(ctx, `UPDATE audit_log SET at = at - interval '61 minutes' WHERE action = 'app.test_send'`); err != nil {
		t.Fatal(err)
	}
	if w := e.do(s, "POST", path, map[string]any{"from": "news@acme.example", "to": "me@example.net", "priority": 3}); w.Code != 200 {
		t.Fatalf("after an hour: %d %s", w.Code, w.Body)
	}
}

// Without a send path (tests, or a server built without one) a test send is refused.
func TestTestSendOff(t *testing.T) {
	e := newEnv(t)
	w := e.do(e.login("root@example.org"), "POST", "/admin/api/apps/acme/test-send", map[string]any{"to": "me@example.net"})
	if w.Code != http.StatusConflict || errCode(t, w) != "test_send_off" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}
