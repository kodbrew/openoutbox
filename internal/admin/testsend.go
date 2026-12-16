package admin

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"connectrpc.com/connect"

	mailv1 "github.com/kodbrew/openoutbox/gen/openoutbox/v1"
	"github.com/kodbrew/openoutbox/internal/policy"
	"github.com/kodbrew/openoutbox/internal/ses"
	"github.com/kodbrew/openoutbox/internal/store"
	"github.com/kodbrew/openoutbox/internal/token"
)

// TestSender queues a message on st as the API does (api.Server.SubmitWith): the same checks, the same queue.
type TestSender func(ctx context.Context, st *store.Store, p store.Principal, m *mailv1.SendRequest) (*mailv1.SendResponse, error)

// Test sends: at most testSendLimit per admin in testSendWindow, counted in the audit log (so across every replica).
const (
	testSendLimit  = 5
	testSendWindow = time.Hour
	testSendAction = "app.test_send"
	// testSendToken stands in for a token id on a test send's message (the panel shows it as the caller).
	testSendToken = "admin-test"
	testSendVia   = "admin_test"
)

// testSendReasons are the API's refusals a test send can meet, in the panel's words.
var testSendReasons = map[string]string{
	"invalid_from":                    "the From address is not valid",
	"sender_not_allowed":              "no sender rule of this application allows %[1]s",
	"sender_reserved":                 "%[1]s is reserved for another application",
	"default_from_not_allowed":        "the application's default From address is no longer allowed by its sender rules",
	"domain_not_ready":                "the domain of %[1]s is not ready, so nothing is sent from it yet",
	"priority_not_allowed_for_sender": "the sender rule for %[1]s does not allow the %[2]s priority",
	"hourly_limit":                    "the application reached its hourly limit",
	"daily_limit":                     "the application reached its daily limit",
}

var priorityNames = map[int]string{1: "critical", 2: "transactional", 3: "bulk"}

func randomKey() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return "admin-test-" + hex.EncodeToString(b)
}

// testSend sends a test email from one of the application's addresses to an address the admin types: through the
// application's sender rules, priority limits, limits and the queue, as a live request would. It is audited
// (app.test_send: who, the From and its domain, the masked recipient, the priority and the result, a refusal too) and
// limited to testSendLimit per admin per hour. A refusal answers 422 with the API's reason as the code.
func (s *Server) testSend(w http.ResponseWriter, r *http.Request) error {
	if s.TestSend == nil {
		return newErr(http.StatusConflict, "test_send_off", "this server cannot send test emails")
	}
	var b struct {
		From     string `json:"from"`
		To       string `json:"to"`
		Priority int    `json:"priority"`
	}
	if err := decode(r, &b); err != nil {
		return err
	}
	to, err := policy.NormalizeAddress(b.To)
	if err != nil {
		return newErr(http.StatusBadRequest, "invalid_to", "the recipient must be one bare address, like you@example.com")
	}
	if b.Priority < 0 || b.Priority > 3 {
		return errInvalid("priority must be 1 (critical), 2 (transactional) or 3 (bulk), or 0 for the application's default")
	}
	from := strings.ToLower(strings.TrimSpace(b.From))
	actor := actorOf(r)
	type result struct {
		MessageID string `json:"message_id"`
		Status    string `json:"status"`
		Priority  int    `json:"priority"`
		From      string `json:"from"`
	}
	var out result
	var refused *apiError
	err = s.change(r, func(tx *store.Store) (audit, error) {
		a, err := tx.AppInfoBySlug(r.Context(), r.PathValue("slug"))
		if err != nil {
			return audit{}, err
		}
		n, oldest, err := tx.RecentActions(r.Context(), actor.user.ID, testSendAction, testSendWindow)
		if err != nil {
			return audit{}, err
		}
		if n >= testSendLimit {
			wait := time.Minute
			if oldest != nil {
				wait = max(time.Minute, time.Until(oldest.Add(testSendWindow)))
			}
			return audit{}, newErr(http.StatusTooManyRequests, "test_send_limit",
				"you sent %d test emails in the last hour, the most an admin may; try again in %d minutes",
				testSendLimit, int(math.Ceil(wait.Minutes())))
		}
		now := s.now().UTC()
		effFrom := from
		if effFrom == "" {
			effFrom = a.DefaultFrom
		}
		prioName := priorityNames[b.Priority]
		if b.Priority == 0 {
			prioName = priorityNames[max(a.DefaultPriority, a.MaxPriority)]
		}
		req := &mailv1.SendRequest{
			IdempotencyKey: randomKey(),
			From:           &mailv1.Address{Email: from},
			To:             []*mailv1.Address{{Email: to}},
			Subject:        "OpenOutbox test email",
			Text: fmt.Sprintf("This is a test email from the OpenOutbox admin panel, sent by %s.\n\n"+
				"Application: %s\nFrom: %s\nPriority: %s\nQueued at: %s\n\n"+
				"It went through the application's sender rules, limits and the queue, as its own mail does. "+
				"Nothing else needs to be done.\n", actor.user.Email, a.Slug, effFrom, prioName, now.Format(time.RFC3339)),
			Priority: mailv1.Priority(b.Priority),
			Tags:     map[string]string{ses.TagVia: testSendVia},
		}
		p := store.Principal{TokenID: testSendToken, AppID: a.ID, AppSlug: a.Slug, Mode: token.Live, Scopes: []string{"send"},
			MaxPriority: a.MaxPriority, DefaultPriority: a.DefaultPriority}
		res, err := s.TestSend(r.Context(), tx, p, req)
		entry := map[string]any{"from": effFrom, "domain": policy.DomainOf(effFrom), "to": store.Mask(to),
			"priority": b.Priority}
		var ce *connect.Error
		switch {
		case err == nil:
			out = result{MessageID: res.GetMessageId(), Status: strings.ToLower(strings.TrimPrefix(res.GetStatus().String(), "STATUS_")),
				Priority: int(res.GetPriority()), From: effFrom}
			entry["result"], entry["message_id"], entry["status"], entry["priority"] = "queued", out.MessageID, out.Status, out.Priority
		case errors.As(err, &ce) && ce.Code() != connect.CodeUnavailable && ce.Code() != connect.CodeInternal:
			reason := ce.Message()
			msg, ok := testSendReasons[reason]
			if !ok {
				msg = "the message was refused: %[3]s"
			}
			refused = newErr(http.StatusUnprocessableEntity, reason, msg, effFrom, prioName, reason)
			entry["result"], entry["reason"] = "refused", reason
		default:
			return audit{}, err
		}
		return audit{action: testSendAction, target: a.Slug, after: entry}, nil
	})
	if err != nil {
		return err
	}
	if refused != nil {
		return refused
	}
	return ok(w, out)
}
