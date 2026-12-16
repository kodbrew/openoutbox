package auth

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

// provider is a discovery document whose token endpoint refuses every code.
func provider(t *testing.T) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]any{"issuer": srv.URL, "authorization_endpoint": srv.URL + "/auth",
				"token_endpoint": srv.URL + "/token", "jwks_uri": srv.URL + "/jwks",
				"id_token_signing_alg_values_supported": []string{"RS256"}})
		default:
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestFlowCookie: on https the flow cookie has the __Host- prefix (Secure, Path=/, no Domain); on plain http it is a
// host-only cookie on the flow path. Either way Finish reads the cookie Start set.
func TestFlowCookie(t *testing.T) {
	idp := provider(t)
	for _, c := range []struct {
		secure     bool
		name, path string
	}{{true, "__Host-oob_oidc_flow", "/"}, {false, "oob_oidc_flow", "/admin/auth/oidc"}} {
		o := NewOIDC(OIDCConfig{Issuer: idp.URL, ClientID: "outbox", ClientSecret: "test-only",
			RedirectURL: "https://outbox.example/admin/auth/oidc/callback", SecureCookie: c.secure, FlowPath: "/admin/auth/oidc"})
		w := httptest.NewRecorder()
		if err := o.Start(w, httptest.NewRequest("GET", "/admin/auth/oidc/start", nil), "/admin/"); err != nil {
			t.Fatal(err)
		}
		cs := w.Result().Cookies()
		if len(cs) != 1 || cs[0].Name != c.name || cs[0].Path != c.path || cs[0].Secure != c.secure || cs[0].Domain != "" ||
			!cs[0].HttpOnly || cs[0].SameSite != http.SameSiteLaxMode || cs[0].MaxAge != 600 {
			t.Fatalf("secure=%v: flow cookie %+v", c.secure, cs)
		}
		loc, err := url.Parse(w.Header().Get("Location"))
		if err != nil {
			t.Fatal(err)
		}
		callback := "/admin/auth/oidc/callback?code=x&state=" + url.QueryEscape(loc.Query().Get("state"))

		// Without the cookie the flow is unknown.
		if _, err := o.Finish(httptest.NewRecorder(), httptest.NewRequest("GET", callback, nil)); !errors.Is(err, ErrFlow) {
			t.Fatalf("secure=%v: no cookie: %v", c.secure, err)
		}
		// With it the state matches and the code goes to the provider (which refuses it); the cookie is cleared.
		r := httptest.NewRequest("GET", callback, nil)
		r.AddCookie(cs[0])
		w = httptest.NewRecorder()
		if _, err := o.Finish(w, r); err == nil || errors.Is(err, ErrFlow) {
			t.Fatalf("secure=%v: with the cookie: %v", c.secure, err)
		}
		if gone := w.Result().Cookies(); len(gone) != 1 || gone[0].Name != c.name || gone[0].Path != c.path || gone[0].MaxAge >= 0 {
			t.Fatalf("secure=%v: cleared cookie %+v", c.secure, gone)
		}
	}
}
