package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kodbrew/openoutbox/internal/policy"
)

// MessageFilter selects messages for the admin list. Recipient is an exact address: it matches the plain address
// before the address window and its HMAC ("h:" + hex, what retention leaves) after it.
type MessageFilter struct {
	App       string // the owner application's slug
	Status    string
	Priority  int
	Kind      string
	From, To  time.Time // created_at range [From, To)
	Recipient string
	// Keyset paging, newest first: rows strictly older than (BeforeAt, BeforeID).
	BeforeAt time.Time
	BeforeID uuid.UUID
	Limit    int
	// WithSubject adds the first SubjectPreviewLen characters of the subject (admin only; the caller audits it).
	WithSubject bool
}

// SubjectPreviewLen is how much of the subject the admin message list shows.
const SubjectPreviewLen = 40

// MessageMeta is what any admin UI user may see of a message: no subject, body, recipients or error text. The one
// exception is SubjectPreview, filled only when the filter asks for it (the admin list).
type MessageMeta struct {
	ID                uuid.UUID
	App               string // owner (for_app_id)
	CallerApp         string // the token's application
	TokenID           string
	Mode              string
	Kind              string
	Priority          int
	Status            string
	FromAddr          string
	RecipientDomain   string
	RecipientCount    int
	Tags              map[string]string
	Attempts          int
	SESMessageID      string
	CreatedAt         time.Time
	SentAt            *time.Time
	UpdatedAt         time.Time
	ContentPurged     bool
	AddressesReduced  bool
	BypassSuppression bool
	SubjectPreview    string  // only with MessageFilter.WithSubject; empty once retention cleared the subject
	Events            []Event // only in MessageByID
}

const messageMetaCols = `m.id, a.slug, c.slug, m.token_id, m.mode, m.kind, m.priority, m.status, m.from_addr, m.recipient_domain,
	m.recipient_count, m.tags, m.attempts, m.ses_message_id, m.created_at, m.sent_at, m.updated_at, m.content_purged,
	m.addresses_reduced, m.bypass_suppression`

const messageJoins = ` FROM messages m JOIN apps a ON a.id = m.for_app_id JOIN apps c ON c.id = m.app_id `

func scanMessageMeta(r pgx.Row) (MessageMeta, error) {
	var m MessageMeta
	var tags []byte
	err := r.Scan(&m.ID, &m.App, &m.CallerApp, &m.TokenID, &m.Mode, &m.Kind, &m.Priority, &m.Status, &m.FromAddr,
		&m.RecipientDomain, &m.RecipientCount, &tags, &m.Attempts, &m.SESMessageID, &m.CreatedAt, &m.SentAt, &m.UpdatedAt,
		&m.ContentPurged, &m.AddressesReduced, &m.BypassSuppression)
	if errors.Is(err, pgx.ErrNoRows) {
		return m, ErrNotFound
	}
	if err != nil {
		return m, err
	}
	m.Tags = map[string]string{}
	return m, json.Unmarshal(tags, &m.Tags)
}

// ListMessages returns matching messages, newest first.
func (s *Store) ListMessages(ctx context.Context, f MessageFilter) ([]MessageMeta, error) {
	var plain, hashed *string
	if f.Recipient != "" {
		a, err := policy.NormalizeAddress(f.Recipient)
		if err != nil {
			return nil, err
		}
		h := s.hashedAddress(a)
		plain, hashed = &a, &h
	}
	opt := func(t time.Time) *time.Time {
		if t.IsZero() {
			return nil
		}
		return &t
	}
	var beforeID *uuid.UUID
	if f.BeforeID != uuid.Nil {
		beforeID = &f.BeforeID
	}
	preview := `''`
	if f.WithSubject {
		preview = fmt.Sprintf(`left(m.subject, %d)`, SubjectPreviewLen)
	}
	rows, err := s.db.Query(ctx, `SELECT `+messageMetaCols+`, `+preview+messageJoins+`
		WHERE ($1 = '' OR a.slug = $1) AND ($2 = '' OR m.status = $2) AND ($3 = 0 OR m.priority = $3)
			AND ($4 = '' OR m.kind = $4)
			AND ($5::timestamptz IS NULL OR m.created_at >= $5) AND ($6::timestamptz IS NULL OR m.created_at < $6)
			AND ($7::text IS NULL OR m.recipients @> ARRAY[$7::text] OR m.recipients @> ARRAY[$8::text])
			AND ($9::timestamptz IS NULL OR (m.created_at, m.id) < ($9, $10::uuid))
		ORDER BY m.created_at DESC, m.id DESC LIMIT $11`,
		f.App, f.Status, f.Priority, f.Kind, opt(f.From), opt(f.To), plain, hashed, opt(f.BeforeAt), beforeID, f.Limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (MessageMeta, error) {
		var m MessageMeta
		var tags []byte
		if err := r.Scan(&m.ID, &m.App, &m.CallerApp, &m.TokenID, &m.Mode, &m.Kind, &m.Priority, &m.Status, &m.FromAddr,
			&m.RecipientDomain, &m.RecipientCount, &tags, &m.Attempts, &m.SESMessageID, &m.CreatedAt, &m.SentAt,
			&m.UpdatedAt, &m.ContentPurged, &m.AddressesReduced, &m.BypassSuppression, &m.SubjectPreview); err != nil {
			return m, err
		}
		m.Tags = map[string]string{}
		return m, json.Unmarshal(tags, &m.Tags)
	})
}

// MessageByID returns a message's metadata and its events (any application's: the admin view).
func (s *Store) MessageByID(ctx context.Context, id uuid.UUID) (MessageMeta, error) {
	m, err := scanMessageMeta(s.db.QueryRow(ctx, `SELECT `+messageMetaCols+messageJoins+` WHERE m.id = $1`, id))
	if err != nil {
		return m, err
	}
	rows, err := s.db.Query(ctx, `SELECT id, message_id, type, detail, occurred_at FROM events WHERE message_id = $1 ORDER BY id`, id)
	if err != nil {
		return m, err
	}
	m.Events, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Event, error) {
		var e Event
		err := r.Scan(&e.ID, &e.MessageID, &e.Type, &e.Detail, &e.OccurredAt)
		return e, err
	})
	return m, err
}

// AttachmentInfo describes an attachment without its bytes.
type AttachmentInfo struct {
	Filename    string
	ContentType string
	Size        int
}

// MessageContent is what retention keeps of a message's content: body and headers for the content window, subject,
// recipients, reply-to and the last error for the address window (then recipients are HMACs and the rest is empty).
type MessageContent struct {
	Subject          string
	FromName         string
	ReplyTo          string
	Recipients       []string
	HTML             string
	Text             string
	Headers          map[string]string
	LastError        string
	Attachments      []AttachmentInfo
	ContentPurged    bool
	AddressesReduced bool
}

// MessageContentByID reads a message's content (the admin API's audited content view).
func (s *Store) MessageContentByID(ctx context.Context, id uuid.UUID) (MessageContent, error) {
	var c MessageContent
	var headers []byte
	err := s.db.QueryRow(ctx, `SELECT subject, from_name, reply_to, recipients, html, body_text, headers, last_error,
		content_purged, addresses_reduced FROM messages WHERE id = $1`, id).Scan(&c.Subject, &c.FromName, &c.ReplyTo,
		&c.Recipients, &c.HTML, &c.Text, &headers, &c.LastError, &c.ContentPurged, &c.AddressesReduced)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, ErrNotFound
	}
	if err != nil {
		return c, err
	}
	c.Headers = map[string]string{}
	if err := json.Unmarshal(headers, &c.Headers); err != nil {
		return c, err
	}
	rows, err := s.db.Query(ctx, `SELECT filename, content_type, length(content) FROM message_attachments
		WHERE message_id = $1 ORDER BY idx`, id)
	if err != nil {
		return c, err
	}
	c.Attachments, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (AttachmentInfo, error) {
		var a AttachmentInfo
		err := r.Scan(&a.Filename, &a.ContentType, &a.Size)
		return a, err
	})
	return c, err
}

// VolumeRow is one bucket of the message volume: messages and recipients by owner application, class, status, kind.
type VolumeRow struct {
	Bucket     time.Time
	App        string
	Priority   int
	Status     string
	Kind       string
	Messages   int
	Recipients int
}

// Volume aggregates messages created in [from, to) into hour or day buckets (UTC). app "" = every application.
func (s *Store) Volume(ctx context.Context, from, to time.Time, bucket, app string) ([]VolumeRow, error) {
	if bucket != "hour" && bucket != "day" {
		return nil, errors.New("store: bucket must be hour or day")
	}
	rows, err := s.db.Query(ctx, `SELECT date_trunc($1, m.created_at, 'UTC'), a.slug, m.priority, m.status, m.kind,
			count(*), coalesce(sum(m.recipient_count), 0)
		FROM messages m JOIN apps a ON a.id = m.for_app_id
		WHERE m.created_at >= $2 AND m.created_at < $3 AND ($4 = '' OR a.slug = $4)
		GROUP BY 1, 2, 3, 4, 5 ORDER BY 1, 2, 3, 4, 5`, bucket, from, to, app)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (VolumeRow, error) {
		var v VolumeRow
		err := r.Scan(&v.Bucket, &v.App, &v.Priority, &v.Status, &v.Kind, &v.Messages, &v.Recipients)
		return v, err
	})
}
