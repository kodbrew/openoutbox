package main

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kodbrew/openoutbox/internal/api"
	"github.com/kodbrew/openoutbox/internal/pepper"
	"github.com/kodbrew/openoutbox/internal/testdb"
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

// A pepper under 32 characters is refused before the database is opened, for serve and the operator commands alike.
func TestShortPepperRefused(t *testing.T) {
	t.Setenv("OPENOUTBOX_DATABASE_URL", "postgres://openoutbox@127.0.0.1:1/none?connect_timeout=1")
	t.Setenv("OPENOUTBOX_TOKEN_PEPPER", "short")
	t.Setenv("OPENOUTBOX_DATA_DIR", t.TempDir())
	for _, generate := range []bool{true, false} {
		_, _, _, err := openStore(t.Context(), generate, cmdLogger())
		if err == nil || !strings.Contains(err.Error(), "OPENOUTBOX_TOKEN_PEPPER (or _FILE) of 32+ characters is required") {
			t.Fatalf("generate=%v: %v", generate, err)
		}
	}
}

// serve and the operator commands resolve the pepper through openStore: only serve generates it, and a command then
// reads the same file from OPENOUTBOX_DATA_DIR.
func TestOpenStorePepper(t *testing.T) {
	pool := testdb.New(t)
	t.Setenv("OPENOUTBOX_DATABASE_URL", pool.Config().ConnString())
	for _, v := range []string{"OPENOUTBOX_TOKEN_PEPPER", "OPENOUTBOX_TOKEN_PEPPER_FILE", "KBMAIL_TOKEN_PEPPER", "KBMAIL_TOKEN_PEPPER_FILE"} {
		t.Setenv(v, "")
	}
	dir := t.TempDir()
	t.Setenv("OPENOUTBOX_DATA_DIR", dir)
	if _, _, _, err := openStore(t.Context(), false, cmdLogger()); !errors.Is(err, pepper.ErrNone) {
		t.Fatalf("command before the first start: %v, want ErrNone", err)
	}
	_, served, closeServe, err := openStore(t.Context(), true, cmdLogger())
	if err != nil {
		t.Fatal(err)
	}
	closeServe()
	if _, err := os.Stat(filepath.Join(dir, pepper.FileName)); err != nil {
		t.Fatal(err)
	}
	_, cmd, closeCmd, err := openStore(t.Context(), false, cmdLogger())
	if err != nil {
		t.Fatal(err)
	}
	closeCmd()
	if !bytes.Equal(served, cmd) {
		t.Fatal("the command resolved another pepper")
	}
}
