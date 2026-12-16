package admin

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kodbrew/openoutbox/internal/auth"
	"github.com/kodbrew/openoutbox/internal/retention"
	"github.com/kodbrew/openoutbox/internal/store"
)

// ---- settings ----

type settingView struct {
	Key       string     `json:"key"`
	Value     string     `json:"value"`  // effective
	Source    string     `json:"source"` // db or env
	EnvValue  string     `json:"env_value"`
	Unit      string     `json:"unit"` // days, or "" for the mode
	Min       int        `json:"min,omitempty"`
	Max       int        `json:"max,omitempty"`
	Options   []string   `json:"options,omitempty"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
	UpdatedBy *uuid.UUID `json:"updated_by,omitempty"`
}

func (s *Server) settingViews(stored map[string]store.Setting) []settingView {
	eff, src := retention.Effective(stored, s.Retention)
	var out []settingView
	for _, k := range retention.Keys() {
		v := settingView{Key: k, Value: eff.Value(k), Source: src[k], EnvValue: s.Retention.Value(k)}
		if k == retention.KeyMode {
			v.Options = []string{string(retention.Off), string(retention.DryRun), string(retention.On)}
		}
		for _, b := range retention.Bounds {
			if b.Key == k {
				v.Unit, v.Min, v.Max = "days", b.Min, b.Max
			}
		}
		if st, ok := stored[k]; ok && src[k] == retention.SourceDB {
			v.UpdatedAt, v.UpdatedBy = &st.UpdatedAt, st.UpdatedBy
		}
		out = append(out, v)
	}
	return out
}

// getSettings returns every runtime setting's effective value and where it comes from.
func (s *Server) getSettings(w http.ResponseWriter, r *http.Request) error {
	stored, err := s.Store.Settings(r.Context())
	if err != nil {
		return err
	}
	return ok(w, map[string]any{"settings": s.settingViews(stored)})
}

// updateSettings sets values ({"retention.content_days": 10}) or, with null, removes the stored value so the
// environment's applies again. Every key is validated before anything is written; each change is one audit row.
// The retention job reads the new values at its next run.
func (s *Server) updateSettings(w http.ResponseWriter, r *http.Request) error {
	var body map[string]json.RawMessage
	if err := decode(r, &body); err != nil {
		return err
	}
	if len(body) == 0 {
		return errInvalid("no settings given")
	}
	keys := retention.Keys()
	want := map[string]*string{}
	for k, raw := range body {
		if !slices.Contains(keys, k) {
			return errInvalid("unknown setting %q", k)
		}
		if string(raw) == "null" {
			want[k] = nil
			continue
		}
		var v any
		if err := json.Unmarshal(raw, &v); err != nil {
			return errInvalid("%s: %v", k, err)
		}
		var str string
		switch x := v.(type) {
		case string:
			str = x
		case float64:
			str = strconv.FormatFloat(x, 'f', -1, 64)
		default:
			return errInvalid("%s must be a string or a number", k)
		}
		norm, err := retention.Validate(k, str)
		if err != nil {
			return errInvalid("%s", err.Error())
		}
		want[k] = &norm
	}
	var stored map[string]store.Setting
	err := s.Store.InTx(r.Context(), func(tx *store.Store) error {
		before, err := tx.Settings(r.Context())
		if err != nil {
			return err
		}
		effBefore, srcBefore := retention.Effective(before, s.Retention)
		for _, k := range keys {
			v, ok := want[k]
			if !ok {
				continue
			}
			k := k
			if err := s.changeIn(r, tx, func(tx *store.Store) (audit, error) {
				uid := actorOf(r).user.ID
				if v == nil {
					if err := tx.DeleteSetting(r.Context(), k); err != nil {
						return audit{}, err
					}
				} else if err := tx.SetSetting(r.Context(), k, *v, &uid); err != nil {
					return audit{}, err
				}
				after := map[string]string{"value": s.Retention.Value(k), "source": retention.SourceEnv}
				if v != nil {
					after = map[string]string{"value": *v, "source": retention.SourceDB}
				}
				return audit{action: "settings.update", target: k,
					before: map[string]string{"value": effBefore.Value(k), "source": srcBefore[k]}, after: after}, nil
			}); err != nil {
				return err
			}
		}
		stored, err = tx.Settings(r.Context())
		return err
	})
	if err != nil {
		return err
	}
	return ok(w, map[string]any{"settings": s.settingViews(stored)})
}

// ---- users ----

func (s *Server) listUsers(w http.ResponseWriter, r *http.Request) error {
	us, err := s.Store.ListUsers(r.Context())
	if err != nil {
		return err
	}
	out := make([]userView, 0, len(us))
	for _, u := range us {
		out = append(out, viewUser(u))
	}
	return ok(w, map[string]any{"users": out})
}

func validRole(role string) bool { return role == store.RoleAdmin || role == store.RoleViewer }

// passLink is a password link as the API returns it (once, to the admin who asked): the panel path with the token in
// its fragment, and the full URL when the panel's public URL is configured (otherwise the browser prefixes its own
// origin).
type passLink struct {
	path, url string
	expires   time.Time
}

// newLink stores a fresh password link for the user.
func (s *Server) newLink(r *http.Request, tx *store.Store, id uuid.UUID, purpose string) (passLink, error) {
	tok := auth.RandomToken(32)
	if err := tx.SetPasswordLink(r.Context(), id, auth.HashToken(tok), purpose, LinkTTL); err != nil {
		return passLink{}, err
	}
	return passLink{path: SetupPath(tok), url: SetupURL(s.Cfg.PublicURL, tok), expires: s.now().Add(LinkTTL)}, nil
}

// inviteUser creates a user. With password sign-in on, the answer carries a one-time setup link (valid 7 days) for
// the admin to hand over; with single sign-on only, the user signs in there (matched by verified email).
func (s *Server) inviteUser(w http.ResponseWriter, r *http.Request) error {
	var b struct {
		Email string `json:"email"`
		Name  string `json:"name"`
		Role  string `json:"role"`
	}
	if err := decode(r, &b); err != nil {
		return err
	}
	if b.Role == "" {
		b.Role = store.RoleViewer
	}
	if !validRole(b.Role) {
		return errInvalid("role must be admin or viewer")
	}
	if e := store.NormalizeEmail(b.Email); !strings.Contains(e, "@") || len(e) > 254 {
		return errInvalid("email is not valid")
	}
	var u store.User
	var link passLink
	err := s.change(r, func(tx *store.Store) (audit, error) {
		var err error
		if u, err = tx.CreateUser(r.Context(), b.Email, b.Name, b.Role, ""); err != nil {
			return audit{}, err
		}
		if s.Cfg.LocalAuth {
			if link, err = s.newLink(r, tx, u.ID, "setup"); err != nil {
				return audit{}, err
			}
		}
		return audit{action: "user.create", target: u.Email, after: map[string]any{"email": u.Email, "name": u.Name, "role": u.Role,
			"setup_link": link.path != ""}}, nil
	})
	if err != nil {
		return err
	}
	resp := map[string]any{"user": viewUser(u)}
	if link.path != "" {
		resp["setup_path"], resp["link_expires_at"] = link.path, link.expires
		if link.url != "" {
			resp["setup_link"] = link.url
		}
	}
	writeJSON(w, http.StatusCreated, resp)
	return nil
}

func targetUser(r *http.Request) (uuid.UUID, error) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		return uuid.Nil, errNotFound("user")
	}
	return id, nil
}

// updateUser changes a user's role or disables / enables the account. Nobody changes their own role or account,
// and the last enabled admin stays.
func (s *Server) updateUser(w http.ResponseWriter, r *http.Request) error {
	id, err := targetUser(r)
	if err != nil {
		return err
	}
	var b struct {
		Role     *string `json:"role"`
		Disabled *bool   `json:"disabled"`
	}
	if err := decode(r, &b); err != nil {
		return err
	}
	if b.Role == nil && b.Disabled == nil {
		return errInvalid("nothing to change")
	}
	if b.Role != nil && !validRole(*b.Role) {
		return errInvalid("role must be admin or viewer")
	}
	if id == actorOf(r).user.ID {
		return errForbidden("you cannot change your own role or account")
	}
	var out store.User
	err = s.change(r, func(tx *store.Store) (audit, error) {
		before, err := tx.LockUser(r.Context(), id)
		if errors.Is(err, store.ErrNotFound) {
			return audit{}, errNotFound("user")
		}
		if err != nil {
			return audit{}, err
		}
		losesAdmin := before.Role == store.RoleAdmin && before.DisabledAt == nil &&
			((b.Role != nil && *b.Role != store.RoleAdmin) || (b.Disabled != nil && *b.Disabled))
		if losesAdmin {
			n, err := tx.CountActiveAdmins(r.Context())
			if err != nil {
				return audit{}, err
			}
			if n <= 1 {
				return audit{}, newErr(http.StatusConflict, "last_admin", "the last admin cannot be demoted or disabled")
			}
		}
		if b.Role != nil && *b.Role != before.Role {
			if err := tx.SetUserRole(r.Context(), id, *b.Role); err != nil {
				return audit{}, err
			}
		}
		if b.Disabled != nil && *b.Disabled != (before.DisabledAt != nil) {
			if err := tx.SetUserDisabled(r.Context(), id, *b.Disabled); err != nil {
				return audit{}, err
			}
		}
		if out, err = tx.UserByID(r.Context(), id); err != nil {
			return audit{}, err
		}
		return audit{action: "user.update", target: before.Email,
			before: map[string]any{"role": before.Role, "disabled": before.DisabledAt != nil},
			after:  map[string]any{"role": out.Role, "disabled": out.DisabledAt != nil}}, nil
	})
	if err != nil {
		return err
	}
	return ok(w, map[string]any{"user": viewUser(out)})
}

// passwordLink issues a reset link (valid 7 days) for a password user; the earlier link stops working.
func (s *Server) passwordLink(w http.ResponseWriter, r *http.Request) error {
	if !s.Cfg.LocalAuth {
		return errForbidden("password sign-in is disabled")
	}
	id, err := targetUser(r)
	if err != nil {
		return err
	}
	var link passLink
	err = s.change(r, func(tx *store.Store) (audit, error) {
		u, err := tx.LockUser(r.Context(), id)
		if errors.Is(err, store.ErrNotFound) {
			return audit{}, errNotFound("user")
		}
		if err != nil {
			return audit{}, err
		}
		if u.SSO() {
			return audit{}, newErr(http.StatusConflict, "sso_user", "this account signs in with single sign-on")
		}
		if u.DisabledAt != nil {
			return audit{}, newErr(http.StatusConflict, "disabled", "this account is disabled")
		}
		purpose := "reset"
		if !u.HasPassword() {
			purpose = "setup"
		}
		if link, err = s.newLink(r, tx, id, purpose); err != nil {
			return audit{}, err
		}
		return audit{action: "user.password_link", target: u.Email, after: map[string]any{"purpose": purpose}}, nil
	})
	if err != nil {
		return err
	}
	resp := map[string]any{"path": link.path, "expires_at": link.expires}
	if link.url != "" {
		resp["link"] = link.url
	}
	return ok(w, resp)
}

// ---- audit log ----

func (s *Server) listAudit(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	f := store.AuditFilter{Action: q.Get("action"), Target: q.Get("target")}
	if v := q.Get("user_id"); v != "" {
		id, err := uuid.Parse(v)
		if err != nil {
			return errInvalid("user_id must be a user id")
		}
		f.UserID = &id
	}
	var err error
	if f.From, err = queryTime(r, "from"); err != nil {
		return err
	}
	if f.To, err = queryTime(r, "to"); err != nil {
		return err
	}
	if v := q.Get("before"); v != "" {
		if f.BeforeID, err = strconv.ParseInt(v, 10, 64); err != nil || f.BeforeID < 1 {
			return errInvalid("before must be an audit id")
		}
	}
	limit, err := queryInt(r, "limit", 50, 1, 200)
	if err != nil {
		return err
	}
	f.Limit = limit
	es, err := s.Store.ListAudit(r.Context(), f)
	if err != nil {
		return err
	}
	var next int64
	if len(es) == limit {
		next = es[len(es)-1].ID
	}
	return ok(w, map[string]any{"entries": es, "next_before": next})
}
