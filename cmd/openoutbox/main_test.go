package main

import (
	"net/http"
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
