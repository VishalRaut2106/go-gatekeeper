package config

import (
	"testing"
	"time"
)

func TestLoadDefaultsAndTrustedProxies(t *testing.T) {
	t.Setenv("PORT", "")
	t.Setenv("MAX_ROOMS", "")
	t.Setenv("ROOM_IDLE_TTL", "")
	t.Setenv("TRUSTED_PROXIES", "")

	cfg := Load()
	if cfg.Port != "8080" {
		t.Fatalf("expected default port 8080, got %q", cfg.Port)
	}
	if cfg.MaxRooms != 500 {
		t.Fatalf("expected default MaxRooms 500, got %d", cfg.MaxRooms)
	}
	if cfg.RoomIdleTTL != 30*time.Minute {
		t.Fatalf("expected default RoomIdleTTL 30m, got %s", cfg.RoomIdleTTL)
	}
	if !cfg.IsTrustedProxy("127.0.0.1:54321") {
		t.Errorf("expected loopback to be trusted proxy by default")
	}
	if !cfg.IsTrustedProxy("10.1.2.3:8080") {
		t.Errorf("expected RFC1918 private network to be trusted proxy by default")
	}
	if cfg.IsTrustedProxy("203.0.113.50:443") {
		t.Errorf("expected public internet IP not to be trusted proxy by default")
	}
}

func TestLoadCustomOverrides(t *testing.T) {
	t.Setenv("PORT", "10000")
	t.Setenv("MAX_ROOMS", "42")
	t.Setenv("MAX_GUESTS_PER_ROOM", "7")
	t.Setenv("ROOM_IDLE_TTL", "5m")
	t.Setenv("ALLOWED_ORIGINS", "example.com, custom.dev ")
	t.Setenv("METRICS_TOKEN", "secret-token")
	t.Setenv("ROOM_HISTORY_FRAMES", "128")
	t.Setenv("ROOM_HISTORY_BYTES", "131072")

	cfg := Load()
	if cfg.Port != "10000" || cfg.MaxRooms != 42 || cfg.MaxGuestsPerRoom != 7 {
		t.Fatalf("unexpected overrides: %+v", cfg)
	}
	if cfg.MaxHistoryFrames != 128 || cfg.MaxHistoryBytes != 131072 {
		t.Fatalf("unexpected history overrides: frames=%d bytes=%d", cfg.MaxHistoryFrames, cfg.MaxHistoryBytes)
	}
	if cfg.RoomIdleTTL != 5*time.Minute {
		t.Fatalf("expected 5m idle TTL, got %s", cfg.RoomIdleTTL)
	}
	if cfg.MetricsToken != "secret-token" {
		t.Fatalf("expected metrics token, got %q", cfg.MetricsToken)
	}
	if len(cfg.AllowedOrigins) != 2 || cfg.AllowedOrigins[0] != "example.com" || cfg.AllowedOrigins[1] != "custom.dev" {
		t.Fatalf("unexpected allowed origins: %+v", cfg.AllowedOrigins)
	}
}
