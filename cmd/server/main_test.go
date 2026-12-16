package main

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"go-gatekeeper/internal/config"
)

func TestNewLoggerFormatsJSONAndText(t *testing.T) {
	cfg := config.Load()
	cfg.LogLevel = slog.LevelDebug
	cfg.LogFormat = "json"
	if l := newLogger(cfg); l == nil {
		t.Fatal("expected non-nil json logger")
	}

	cfg.LogFormat = "text"
	if l := newLogger(cfg); l == nil {
		t.Fatal("expected non-nil text logger")
	}
}

func TestRunHealthcheck(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("parse url: %v", err)
	}
	if code := runHealthcheck(u.Port()); code != 0 {
		t.Fatalf("expected exit code 0 from healthy server, got %d", code)
	}

	srv.Close()
	if code := runHealthcheck(u.Port()); code != 1 {
		t.Fatalf("expected exit code 1 when server unreachable, got %d", code)
	}
}
