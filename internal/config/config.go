package config

import (
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// DefaultVersion can be overridden at build time via -ldflags="-X go-gatekeeper/internal/config.DefaultVersion=..."
var DefaultVersion = "2.2.0"

// Config holds runtime configuration for the Gatekeeper relay server.
type Config struct {
	Port             string
	WebDir           string
	Version          string
	MaxRooms         int
	MaxGuestsPerRoom int
	MaxHistoryFrames int
	MaxHistoryBytes  int
	RoomIdleTTL      time.Duration
	RateLimitPerMin  int
	RateLimitBurst   int
	TrustedProxies   []*net.IPNet
	TrustAllProxies  bool
	AllowedOrigins   []string
	MetricsToken     string
	LogFormat        string
	LogLevel         slog.Level
	RedisURL         string
	ShutdownTimeout  time.Duration
}

// Load reads configuration from environment variables with safe production defaults.
func Load() Config {
	version := strings.TrimSpace(os.Getenv("APP_VERSION"))
	if version == "" {
		version = DefaultVersion
	}

	port := strings.TrimSpace(os.Getenv("PORT"))
	if port == "" {
		port = "8080"
	}

	webDir := strings.TrimSpace(os.Getenv("WEB_DIR"))
	if webDir == "" {
		webDir = detectWebDir()
	}

	trustedRaw := os.Getenv("TRUSTED_PROXIES")
	if strings.TrimSpace(trustedRaw) == "" {
		trustedRaw = "127.0.0.0/8,::1/128,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,100.64.0.0/10"
	}
	trustAll, nets := parseTrustedProxies(trustedRaw)

	logFormat := strings.ToLower(strings.TrimSpace(os.Getenv("LOG_FORMAT")))
	if logFormat != "text" {
		logFormat = "json"
	}

	return Config{
		Port:             port,
		WebDir:           webDir,
		Version:          version,
		MaxRooms:         envInt("MAX_ROOMS", 500),
		MaxGuestsPerRoom: envInt("MAX_GUESTS_PER_ROOM", 25),
		MaxHistoryFrames: envNonNegativeInt("ROOM_HISTORY_FRAMES", 64),
		MaxHistoryBytes:  envNonNegativeInt("ROOM_HISTORY_BYTES", 64*1024),
		RoomIdleTTL:      envDuration("ROOM_IDLE_TTL", 30*time.Minute),
		RateLimitPerMin:  envInt("RATE_LIMIT_PER_MIN", 10),
		RateLimitBurst:   envInt("RATE_LIMIT_BURST", 10),
		TrustedProxies:   nets,
		TrustAllProxies:  trustAll,
		AllowedOrigins:   parseCSV(os.Getenv("ALLOWED_ORIGINS")),
		MetricsToken:     strings.TrimSpace(os.Getenv("METRICS_TOKEN")),
		LogFormat:        logFormat,
		LogLevel:         parseLogLevel(os.Getenv("LOG_LEVEL")),
		RedisURL:         strings.TrimSpace(os.Getenv("REDIS_URL")),
		ShutdownTimeout:  envDuration("SHUTDOWN_TIMEOUT", 10*time.Second),
	}
}

// IsTrustedProxy reports whether remoteAddr belongs to a configured reverse proxy CIDR.
func (c Config) IsTrustedProxy(remoteAddr string) bool {
	if c.TrustAllProxies {
		return true
	}
	host := remoteAddr
	if h, _, err := net.SplitHostPort(remoteAddr); err == nil {
		host = h
	}
	ip := net.ParseIP(strings.TrimSpace(host))
	if ip == nil {
		return false
	}
	for _, network := range c.TrustedProxies {
		if network.Contains(ip) {
			return true
		}
	}
	return false
}

func detectWebDir() string {
	if p, err := os.Executable(); err == nil {
		candidate := filepath.Join(filepath.Dir(p), "web")
		if info, statErr := os.Stat(candidate); statErr == nil && info.IsDir() {
			return candidate
		}
	}
	return filepath.Join(".", "web")
}

func envInt(key string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v <= 0 {
		return fallback
	}
	return v
}

func envNonNegativeInt(key string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < 0 {
		return fallback
	}
	return v
}

func envDuration(key string, fallback time.Duration) time.Duration {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return fallback
	}
	return d
}

func parseCSV(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		trimmed := strings.ToLower(strings.TrimSpace(p))
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func parseTrustedProxies(raw string) (bool, []*net.IPNet) {
	if strings.TrimSpace(raw) == "*" {
		return true, nil
	}
	var nets []*net.IPNet
	for _, item := range strings.Split(raw, ",") {
		entry := strings.TrimSpace(item)
		if entry == "" {
			continue
		}
		if !strings.Contains(entry, "/") {
			ip := net.ParseIP(entry)
			if ip == nil {
				continue
			}
			bits := 32
			if ip.To4() == nil {
				bits = 128
			}
			nets = append(nets, &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)})
			continue
		}
		if _, cidr, err := net.ParseCIDR(entry); err == nil {
			nets = append(nets, cidr)
		}
	}
	return false, nets
}

func parseLogLevel(raw string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}
