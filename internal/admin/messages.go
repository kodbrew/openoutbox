package admin

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kodbrew/openoutbox/internal/policy"
	"github.com/kodbrew/openoutbox/internal/sendctl"
	"github.com/kodbrew/openoutbox/internal/store"
)

// ---- messages ----

type eventView struct {
	ID           int64     `json:"id"`
	Type         string    `json:"type"`
	Detail       string    `json:"detail"`
	DetailHidden bool      `json:"detail_hidden,omitempty"`
	OccurredAt   time.Time `json:"occurred_at"`
}

type messageView struct {
	ID                string            `json:"id"`
	App               string            `json:"app"`
	CallerApp         string            `json:"caller_app"`
	TokenID           string            `json:"token_id"`
	Mode              string            `json:"mode"`
	Kind              string            `json:"kind"`
	Priority          int               `json:"priority"`
	Status            string            `json:"status"`
	FromAddr          string            `json:"from"`
	RecipientDomain   string            `json:"recipient_domain"`
	RecipientCount    int               `json:"recipient_count"`
	Tags              map[string]string `json:"tags"`
	Attempts          int               `json:"attempts"`
	SESMessageID      string            `json:"ses_message_id"`
	CreatedAt         time.Time         `json:"created_at"`
	SentAt            *time.Time        `json:"sent_at"`
	UpdatedAt         time.Time         `json:"updated_at"`
	ContentPurged     bool              `json:"content_purged"`
	AddressesReduced  bool              `json:"addresses_reduced"`
	BypassSuppression bool              `json:"bypass_suppression"`
	SubjectPreview    string            `json:"subject_preview,omitempty"` // admin list only
	DailyShare        *float64          `json:"daily_share,omitempty"`     // see getMessage
	Events            []eventView       `json:"events,omitempty"`
}

func viewMessage(m store.MessageMeta) messageView {
	return messageView{ID: m.ID.String(), App: m.App, CallerApp: m.CallerApp, TokenID: m.TokenID, Mode: m.Mode, Kind: m.Kind,
		Priority: m.Priority, Status: m.Status, FromAddr: m.FromAddr, RecipientDomain: m.RecipientDomain,
		RecipientCount: m.RecipientCount, Tags: m.Tags, Attempts: m.Attempts, SESMessageID: m.SESMessageID,
		CreatedAt: m.CreatedAt, SentAt: m.SentAt, UpdatedAt: m.UpdatedAt, ContentPurged: m.ContentPurged,
		AddressesReduced: m.AddressesReduced, BypassSuppression: m.BypassSuppression, SubjectPreview: m.SubjectPreview}
}

// A message list cursor is the last row's created_at and id.
func encodeCursor(m store.MessageMeta) string {
	return base64.RawURLEncoding.EncodeToString([]byte(m.CreatedAt.UTC().Format(time.RFC3339Nano) + "|" + m.ID.String()))
}

func decodeCursor(c string) (time.Time, uuid.UUID, error) {
	raw, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil {
		return time.Time{}, uuid.Nil, errInvalid("bad cursor")
	}
	ts, id, ok := strings.Cut(string(raw), "|")
	t, terr := time.Parse(time.RFC3339Nano, ts)
	u, uerr := uuid.Parse(id)
	if !ok || terr != nil || uerr != nil {
		return time.Time{}, uuid.Nil, errInvalid("bad cursor")
	}
	return t, u, nil
}

// searchMessages lists messages, newest first. The filters come in the body: a recipient address searched for stays
// out of URLs and access logs. It matches the plain address and, after the address window, its HMAC.
//
// An admin also gets the first 40 characters of each subject. That list is read in the same transaction as one audit
// row per query (who, which filters, how many rows), so no subject leaves without its audit row. The role is the one
// locked in the transaction, not the session's copy.
//
// A search by recipient is limited per user (limitSearches per 10 minutes) and audited for every role with the fact
// that an address was searched for, never the address: for an admin in the message.list_subjects row, for a viewer
// in a message.search_recipient row.
func (s *Server) searchMessages(w http.ResponseWriter, r *http.Request) error {
	var b struct {
		App       string    `json:"app"`
		Status    string    `json:"status"`
		Priority  int       `json:"priority"`
		Kind      string    `json:"kind"`
		From      time.Time `json:"from"`
		To        time.Time `json:"to"`
		Recipient string    `json:"recipient"`
		Cursor    string    `json:"cursor"`
		Limit     int       `json:"limit"`
	}
	if err := decode(r, &b); err != nil {
		return err
	}
	if b.Priority < 0 || b.Priority > 3 {
		return errInvalid("priority must be 1, 2 or 3")
	}
	if b.Recipient != "" {
		if _, err := policy.NormalizeAddress(b.Recipient); err != nil {
			return errInvalid("recipient must be one exact address")
		}
	}
	f := store.MessageFilter{App: b.App, Status: b.Status, Priority: b.Priority, Kind: b.Kind, From: b.From, To: b.To,
		Recipient: b.Recipient, Limit: clampLimit(b.Limit, 50, 200)}
	if b.Cursor != "" {
		var err error
		if f.BeforeAt, f.BeforeID, err = decodeCursor(b.Cursor); err != nil {
			return err
		}
	}
	var ms []store.MessageMeta
	a := actorOf(r)
	if b.Recipient != "" && !s.searches.allow(a.user.ID.String()) {
		return errTooManySearches()
	}
	err := s.Store.InTx(r.Context(), func(tx *store.Store) error {
		role, err := tx.LockActor(r.Context(), a.user.ID, a.user.AuthEpoch)
		if err != nil {
			return err
		}
		f.WithSubject = role == store.RoleAdmin
		if ms, err = tx.ListMessages(r.Context(), f); err != nil {
			return err
		}
		action := "message.list_subjects"
		if !f.WithSubject {
			if b.Recipient == "" {
				return nil
			}
			action = "message.search_recipient"
		}
		id := a.user.ID
		return tx.Audit(r.Context(), store.AuditEntry{UserID: &id, Actor: a.user.Email, Action: action,
			After: map[string]any{"filters": map[string]any{"app": b.App, "status": b.Status, "priority": b.Priority,
				"kind": b.Kind, "from": b.From, "to": b.To, "recipient": b.Recipient != "", "cursor": b.Cursor != ""},
				"count": len(ms)}})
	})
	if err != nil {
		return err
	}
	out := make([]messageView, 0, len(ms))
	for _, m := range ms {
		out = append(out, viewMessage(m))
	}
	next := ""
	if len(ms) == f.Limit {
		next = encodeCursor(ms[len(ms)-1])
	}
	return ok(w, map[string]any{"messages": out, "next_cursor": next})
}

func messageID(r *http.Request) (uuid.UUID, error) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		return uuid.Nil, errNotFound("message")
	}
	return id, nil
}

// hidesDetail: the detail of failed / rejected events can echo an address (an SES error text).
func hidesDetail(e store.Event) bool {
	return (e.Type == store.StatusFailed || e.Type == store.StatusRejected) && e.Detail != ""
}

// getMessage returns a message's metadata and events. The detail of a failed / rejected event is hidden for every
// role: an admin reads it in the content view, which is audited. daily_share is set when the message waits because it
// goes to more recipients than the queue may send to in 24 hours: it is that number.
func (s *Server) getMessage(w http.ResponseWriter, r *http.Request) error {
	id, err := messageID(r)
	if err != nil {
		return err
	}
	m, err := s.Store.MessageByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		return errNotFound("message")
	}
	if err != nil {
		return err
	}
	v := viewMessage(m)
	if m.Status == store.StatusQueued {
		row, _, err := s.Control.Current(r.Context(), s.now())
		if share := s.Control.Settings.Daily(row).Queue; err == nil && float64(m.RecipientCount) > share {
			v.DailyShare = &share
		}
	}
	v.Events = []eventView{}
	for _, e := range m.Events {
		ev := eventView{ID: e.ID, Type: e.Type, Detail: e.Detail, OccurredAt: e.OccurredAt}
		if hidesDetail(e) {
			ev.Detail, ev.DetailHidden = "", true
		}
		v.Events = append(v.Events, ev)
	}
	return ok(w, map[string]any{"message": v})
}

// messageContent returns what retention kept of a message's content, with the failed / rejected events' detail.
// Admin only, and a POST under the CSRF rules (it writes an audit row); every view is written to the audit log in the
// same transaction as the read, so no content leaves without its audit row.
func (s *Server) messageContent(w http.ResponseWriter, r *http.Request) error {
	id, err := messageID(r)
	if err != nil {
		return err
	}
	var c store.MessageContent
	details := []eventView{}
	err = s.change(r, func(tx *store.Store) (audit, error) {
		var err error
		if c, err = tx.MessageContentByID(r.Context(), id); errors.Is(err, store.ErrNotFound) {
			return audit{}, errNotFound("message")
		} else if err != nil {
			return audit{}, err
		}
		if c.ContentPurged && c.AddressesReduced {
			return audit{}, newErr(http.StatusGone, "content_purged", "the content is past its retention window")
		}
		m, err := tx.MessageByID(r.Context(), id)
		if err != nil {
			return audit{}, err
		}
		for _, e := range m.Events {
			if hidesDetail(e) {
				details = append(details, eventView{ID: e.ID, Type: e.Type, Detail: e.Detail, OccurredAt: e.OccurredAt})
			}
		}
		return audit{action: "message.content_view", target: id.String()}, nil
	})
	if err != nil {
		return err
	}
	type att struct {
		Filename    string `json:"filename"`
		ContentType string `json:"content_type"`
		Size        int    `json:"size"`
	}
	atts := make([]att, 0, len(c.Attachments))
	for _, a := range c.Attachments {
		atts = append(atts, att{a.Filename, a.ContentType, a.Size})
	}
	return ok(w, map[string]any{"content": map[string]any{
		"subject": c.Subject, "from_name": c.FromName, "reply_to": c.ReplyTo, "recipients": c.Recipients,
		"html": c.HTML, "text": c.Text, "headers": c.Headers, "last_error": c.LastError, "attachments": atts,
		"content_purged": c.ContentPurged, "addresses_reduced": c.AddressesReduced, "event_details": details,
	}})
}

// ---- stats ----

// MaxStatsWindow is the longest range one volume query may cover.
const MaxStatsWindow = 90 * 24 * time.Hour

// volume aggregates messages into hour or day buckets (SQL only). Default: the last 24 hours by hour.
func (s *Server) volume(w http.ResponseWriter, r *http.Request) error {
	from, err := queryTime(r, "from")
	if err != nil {
		return err
	}
	to, err := queryTime(r, "to")
	if err != nil {
		return err
	}
	if to.IsZero() {
		to = s.now()
	}
	if from.IsZero() {
		from = to.Add(-24 * time.Hour)
	}
	if !from.Before(to) {
		return errInvalid("from must be before to")
	}
	if to.Sub(from) > MaxStatsWindow {
		return newErr(http.StatusBadRequest, "window_too_large", "the window may span at most 90 days")
	}
	bucket := r.URL.Query().Get("bucket")
	switch bucket {
	case "":
		bucket = "hour"
		if to.Sub(from) > 48*time.Hour {
			bucket = "day"
		}
	case "hour", "day":
	default:
		return errInvalid("bucket must be hour or day")
	}
	rows, err := s.Store.Volume(r.Context(), from, to, bucket, r.URL.Query().Get("app"))
	if err != nil {
		return err
	}
	type row struct {
		Bucket     time.Time `json:"bucket"`
		App        string    `json:"app"`
		Priority   int       `json:"priority"`
		Status     string    `json:"status"`
		Kind       string    `json:"kind"`
		Messages   int       `json:"messages"`
		Recipients int       `json:"recipients"`
	}
	out := make([]row, 0, len(rows))
	for _, v := range rows {
		out = append(out, row{v.Bucket.UTC(), v.App, v.Priority, v.Status, v.Kind, v.Messages, v.Recipients})
	}
	return ok(w, map[string]any{"from": from.UTC(), "to": to.UTC(), "bucket": bucket, "rows": out})
}

// optTime and optNumber are JSON null for "none" (a number: 0 or no limit).
func optTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func optNumber(v float64) *float64 {
	if v <= 0 || math.IsInf(v, 0) {
		return nil
	}
	return &v
}

// limitView is one sending limit: what SES allows, what is configured, and what applies and why. A null applied or
// queue value is "no limit".
type limitView struct {
	SES       *float64       `json:"ses"`           // null: never read, or unlimited
	Unlimited bool           `json:"ses_unlimited"` // SES gives the account no 24-hour limit
	Manual    *float64       `json:"manual"`        // an admin's value; null: automatic
	Setting   *float64       `json:"setting"`       // the environment's value
	Applied   *float64       `json:"applied"`
	Source    sendctl.Source `json:"source"`
	Capped    bool           `json:"capped"` // the source's value is above the account's: the account's applies
	Queue     *float64       `json:"queue"`  // the queue's part of applied
	Relay     float64        `json:"relay"`  // the relay's part
	ReadAt    *time.Time     `json:"read_at"`
	FailedAt  *time.Time     `json:"failed_at"` // a read after read_at failed
}

func viewLimit(l sendctl.Limit) limitView {
	return limitView{SES: optNumber(l.SES), Unlimited: l.SES == sendctl.SESUnlimited, Manual: optNumber(l.Manual), Setting: optNumber(l.Setting),
		Applied: optNumber(l.Applied), Source: l.Source, Capped: l.Capped, Queue: optNumber(l.Queue), Relay: l.Relay,
		ReadAt: optTime(l.ReadAt), FailedAt: optTime(l.FailedAt)}
}

// viewLimits is both limits, with the revision a change of them must name.
func (s *Server) viewLimits(row store.SendControl) map[string]any {
	set := s.Control.Settings
	return map[string]any{"revision": row.LimitsRevision, "rate": viewLimit(set.Rate(row)), "daily": viewLimit(set.Daily(row))}
}

// setLimit sets one limit by hand ({"value": 12, "revision": 3}) or, with a null value, puts it back to automatic.
// revision is the one the change was made on: when someone changed a limit since, nothing is written.
func (s *Server) setLimit(w http.ResponseWriter, r *http.Request) error {
	name := sendctl.LimitName(r.PathValue("limit"))
	if name != sendctl.LimitRate && name != sendctl.LimitDaily {
		return errNotFound("limit")
	}
	var b struct {
		Value    json.RawMessage `json:"value"`
		Revision *int64          `json:"revision"`
	}
	if err := decode(r, &b); err != nil {
		return err
	}
	if b.Value == nil || b.Revision == nil {
		return errInvalid("value (a number, or null for automatic) and revision are required")
	}
	var value *float64
	if string(b.Value) != "null" {
		// Anything but a number, or one too large for a float, is refused with the same words as one out of range.
		v := math.NaN()
		if err := json.Unmarshal(b.Value, &v); err != nil {
			v = math.NaN()
		}
		value = &v
	}
	var after store.SendControl
	err := s.change(r, func(tx *store.Store) (audit, error) {
		ctl := s.controlOn(tx)
		before, now, err := ctl.SetManual(r.Context(), s.now(), name, value, b.Revision)
		if err != nil {
			return audit{}, err
		}
		after = now
		return audit{action: "sending.limit", target: string(name), before: sendctl.ManualAudit(before, name), after: sendctl.ManualAudit(now, name)}, nil
	})
	if err != nil {
		return err
	}
	s.Control.Forget()
	return ok(w, map[string]any{"limits": s.viewLimits(after)})
}

// controlOn is the sending state on a transaction, with this server's limits.
func (s *Server) controlOn(tx *store.Store) *sendctl.Shared {
	return &sendctl.Shared{Store: tx, Limits: s.Control.Limits, Settings: s.Control.Settings,
		LockTimeout: s.Control.LockTimeout, Log: s.Control.Log}
}

// sending is the shared sending state, the two limits (rate and rolling 24 hours) and how much of the daily one each
// path used.
func (s *Server) sending(w http.ResponseWriter, r *http.Request) error {
	now := s.now()
	row, ctl, err := s.Control.Current(r.Context(), now)
	if err != nil {
		return err
	}
	used, err := s.Store.SentUsage(r.Context(), now)
	if err != nil {
		return err
	}
	set := s.Control.Settings
	return ok(w, map[string]any{
		"state": ctl.State, "resume_at": optTime(ctl.ResumeAt), "warm_start": optTime(ctl.WarmStart), "changed_at": row.ChangedAt,
		"manual_by": row.ManualBy, "manual_reason": row.ManualReason,
		"ses_sender": set.SES, "relay_enabled": set.Relay, "relay_daily": max(set.RelayDaily, 0), "rate_now": s.Control.RateNow(row, ctl, now),
		"limits": s.viewLimits(row),
		"usage": map[string]any{
			"app_sent_24h": used.App, "relay_sent_24h": used.Relay,
			"app_window_frees_at": optTime(used.AppFrees), "relay_window_frees_at": optTime(used.RelayFrees),
		},
	})
}

// pause / resume stop or restart all sending (queue and relay, every replica), like admin pause / resume. The row
// keeps "user:<id>" as who; the audit log has the user.
func (s *Server) pause(w http.ResponseWriter, r *http.Request) error { return s.sendingOp(w, r, true) }
func (s *Server) resume(w http.ResponseWriter, r *http.Request) error {
	return s.sendingOp(w, r, false)
}

func (s *Server) sendingOp(w http.ResponseWriter, r *http.Request, pause bool) error {
	var b struct {
		Reason string `json:"reason"`
	}
	if err := decode(r, &b); err != nil {
		return err
	}
	b.Reason = strings.TrimSpace(b.Reason)
	if b.Reason == "" || len(b.Reason) > 200 {
		return errInvalid("a reason (up to 200 characters, no personal data) is required")
	}
	by := "user:" + actorOf(r).user.ID.String()
	var state string
	err := s.change(r, func(tx *store.Store) (audit, error) {
		before, err := tx.ReadSendControl(r.Context())
		if err != nil {
			return audit{}, err
		}
		ctl := s.controlOn(tx)
		op, action := ctl.Pause, "sending.pause"
		if !pause {
			op, action = ctl.Resume, "sending.resume"
		}
		c, err := op(r.Context(), s.now(), by, b.Reason)
		if err != nil {
			return audit{}, err
		}
		state = string(c.State)
		return audit{action: action, target: "send_control", before: map[string]any{"state": before.State},
			after: map[string]any{"state": state, "reason": b.Reason}}, nil
	})
	if err != nil {
		return err
	}
	return ok(w, map[string]any{"state": state})
}
