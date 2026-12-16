package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// OIDCConfig configures the OIDC client.
type OIDCConfig struct {
	Issuer       string
	ClientID     string
	ClientSecret string
	RedirectURL  string
	Scopes       []string
	GroupsClaim  string
	SecureCookie bool
	FlowPath     string // the flow cookie's path on plain http: the start and callback URLs' common prefix
}

// OIDC performs the authorization code flow with PKCE.
type OIDC struct {
	cfg OIDCConfig

	mu       sync.Mutex
	provider *oidc.Provider
	oauth    *oauth2.Config
	verifier *oidc.IDTokenVerifier
}

// NewOIDC returns a client; provider discovery happens on first use.
func NewOIDC(cfg OIDCConfig) *OIDC { return &OIDC{cfg: cfg} }

func (o *OIDC) init(ctx context.Context) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.provider != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	p, err := oidc.NewProvider(ctx, o.cfg.Issuer)
	if err != nil {
		return fmt.Errorf("oidc discovery: %w", err)
	}
	scopes := o.cfg.Scopes
	if len(scopes) == 0 {
		scopes = []string{oidc.ScopeOpenID, "email", "profile"}
	}
	o.provider = p
	o.oauth = &oauth2.Config{
		ClientID: o.cfg.ClientID, ClientSecret: o.cfg.ClientSecret, RedirectURL: o.cfg.RedirectURL,
		Endpoint: p.Endpoint(), Scopes: scopes,
	}
	o.verifier = p.Verifier(&oidc.Config{ClientID: o.cfg.ClientID})
	return nil
}

// flowCookie is the cookie that carries a sign-in's state, nonce and PKCE verifier from Start to Finish (an empty
// value and maxAge -1 clear it). On https it has the __Host- prefix (Secure, host-only, Path=/, enforced by the
// browser); on plain http it is a host-only cookie on the flow's own path.
func (o *OIDC) flowCookie(value string, maxAge int) *http.Cookie {
	c := &http.Cookie{Name: "oob_oidc_flow", Value: value, Path: o.cfg.FlowPath, MaxAge: maxAge, HttpOnly: true,
		SameSite: http.SameSiteLaxMode}
	if o.cfg.SecureCookie {
		c.Name, c.Path, c.Secure = "__Host-oob_oidc_flow", "/", true
	}
	return c
}

type flowState struct {
	State    string `json:"s"`
	Nonce    string `json:"n"`
	Verifier string `json:"v"`
	Return   string `json:"r"`
}

// Start redirects the browser to the identity provider.
func (o *OIDC) Start(w http.ResponseWriter, r *http.Request, returnTo string) error {
	if err := o.init(r.Context()); err != nil {
		return err
	}
	fs := flowState{State: RandomToken(24), Nonce: RandomToken(24), Verifier: oauth2.GenerateVerifier(), Return: returnTo}
	b, _ := json.Marshal(fs)
	http.SetCookie(w, o.flowCookie(base64.RawURLEncoding.EncodeToString(b), 600))
	url := o.oauth.AuthCodeURL(fs.State, oidc.Nonce(fs.Nonce), oauth2.S256ChallengeOption(fs.Verifier))
	http.Redirect(w, r, url, http.StatusFound)
	return nil
}

// Identity is the verified result of a login.
type Identity struct {
	Issuer        string
	Subject       string
	Email         string
	EmailVerified bool
	Name          string
	Groups        []string
	Return        string
}

// ErrFlow means the login flow was invalid (expired, replayed or forged).
var ErrFlow = errors.New("oidc: invalid login flow")

// Finish validates the callback and returns the identity.
func (o *OIDC) Finish(w http.ResponseWriter, r *http.Request) (Identity, error) {
	if err := o.init(r.Context()); err != nil {
		return Identity{}, err
	}
	gone := o.flowCookie("", -1)
	c, err := r.Cookie(gone.Name)
	http.SetCookie(w, gone)
	if err != nil {
		return Identity{}, ErrFlow
	}
	raw, err := base64.RawURLEncoding.DecodeString(c.Value)
	if err != nil {
		return Identity{}, ErrFlow
	}
	var fs flowState
	if json.Unmarshal(raw, &fs) != nil || fs.State == "" {
		return Identity{}, ErrFlow
	}
	if e := r.URL.Query().Get("error"); e != "" {
		return Identity{}, fmt.Errorf("oidc: provider returned %q", e)
	}
	if r.URL.Query().Get("state") != fs.State {
		return Identity{}, ErrFlow
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	tok, err := o.oauth.Exchange(ctx, r.URL.Query().Get("code"), oauth2.VerifierOption(fs.Verifier))
	if err != nil {
		return Identity{}, fmt.Errorf("oidc: code exchange: %w", err)
	}
	rawID, ok := tok.Extra("id_token").(string)
	if !ok {
		return Identity{}, errors.New("oidc: no id_token in response")
	}
	idt, err := o.verifier.Verify(ctx, rawID)
	if err != nil {
		return Identity{}, fmt.Errorf("oidc: id_token: %w", err)
	}
	if idt.Nonce != fs.Nonce {
		return Identity{}, ErrFlow
	}
	var claims map[string]any
	if err := idt.Claims(&claims); err != nil {
		return Identity{}, err
	}
	id := Identity{Issuer: idt.Issuer, Subject: idt.Subject, Return: fs.Return}
	id.Email, _ = claims["email"].(string)
	id.EmailVerified, _ = claims["email_verified"].(bool)
	id.Name, _ = claims["name"].(string)
	if id.Name == "" {
		id.Name, _ = claims["preferred_username"].(string)
	}
	// Some providers only put groups in the userinfo response.
	groups := claims[o.cfg.GroupsClaim]
	if groups == nil {
		if ui, err := o.provider.UserInfo(ctx, oauth2.StaticTokenSource(tok)); err == nil {
			var uc map[string]any
			if ui.Claims(&uc) == nil {
				groups = uc[o.cfg.GroupsClaim]
				if id.Email == "" {
					id.Email = ui.Email
					id.EmailVerified = ui.EmailVerified
				}
			}
		}
	}
	if gs, ok := groups.([]any); ok {
		for _, g := range gs {
			if s, ok := g.(string); ok {
				id.Groups = append(id.Groups, s)
			}
		}
	}
	return id, nil
}
