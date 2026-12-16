package main

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestAdminServerTimeouts(t *testing.T) {
	s := newAdminServer(":8081", http.NotFoundHandler())
	if s.ReadHeaderTimeout != 10*time.Second || s.ReadTimeout != 30*time.Second || s.WriteTimeout != 60*time.Second ||
		s.IdleTimeout != 120*time.Second || s.MaxHeaderBytes != 64<<10 {
		t.Fatalf("admin server: header %v read %v write %v idle %v max header %d", s.ReadHeaderTimeout, s.ReadTimeout,
			s.WriteTimeout, s.IdleTimeout, s.MaxHeaderBytes)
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
