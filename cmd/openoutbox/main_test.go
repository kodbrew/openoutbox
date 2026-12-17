package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kodbrew/openoutbox/internal/api"
)

func TestAdminServerTimeouts(t *testing.T) {
	s := newAdminServer(":8081", http.NotFoundHandler())
	if s.ReadHeaderTimeout != 10*time.Second || s.ReadTimeout != 30*time.Second || s.WriteTimeout != 60*time.Second ||
		s.IdleTimeout != 120*time.Second || s.MaxHeaderBytes != 64<<10 {
		t.Fatalf("admin server: header %v read %v write %v idle %v max header %d", s.ReadHeaderTimeout, s.ReadTimeout,
			s.WriteTimeout, s.IdleTimeout, s.MaxHeaderBytes)
	}
}

// TestAPIListenerHasNoAdminRoutes: the first-run setup (and the rest of the admin UI) is served on the admin listener
// only; the API listener answers 404.
func TestAPIListenerHasNoAdminRoutes(t *testing.T) {
	mux := apiMux(&api.Server{})
	for _, rq := range []struct{ method, path, body string }{
		{"GET", "/admin/api/first-run", ""},
		{"POST", "/admin/api/first-run", `{"email":"a@example.org","name":"","password":"a long enough password","password_confirm":"a long enough password"}`},
		{"GET", "/admin/", ""},
		{"POST", "/admin/api/session/login", `{}`},
	} {
		r := httptest.NewRequest(rq.method, "http://127.0.0.1:8080"+rq.path, strings.NewReader(rq.body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != http.StatusNotFound {
			t.Errorf("%s %s on the API listener: %d, want 404", rq.method, rq.path, w.Code)
		}
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "http://127.0.0.1:8080/healthz", nil))
	if w.Code != http.StatusNoContent {
		t.Fatalf("healthz: %d", w.Code)
	}
}

func TestUserCommandIsPasswordLinkOnly(t *testing.T) {
	for _, args := range [][]string{nil, {"create", "-email", "a@example.org", "-admin"}} {
		err := userCmd(t.Context(), args, &strings.Builder{})
		if err == nil || !strings.Contains(err.Error(), "usage: openoutbox user password-link") {
			t.Errorf("user %v: %v", args, err)
		}
	}
}
