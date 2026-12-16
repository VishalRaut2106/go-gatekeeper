package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"go-gatekeeper/internal/config"
	"go-gatekeeper/internal/metrics"
	"go-gatekeeper/internal/relay"
)

func newLogger(cfg config.Config) *slog.Logger {
	opts := &slog.HandlerOptions{Level: cfg.LogLevel}
	if cfg.LogFormat == "text" {
		return slog.New(slog.NewTextHandler(os.Stdout, opts))
	}
	return slog.New(slog.NewJSONHandler(os.Stdout, opts))
}

func runHealthcheck(port string) int {
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get("http://127.0.0.1:" + port + "/healthz")
	if err != nil {
		return 1
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}

func main() {
	healthcheck := flag.Bool("healthcheck", false, "probe local /healthz endpoint and exit")
	flag.Parse()

	cfg := config.Load()
	if *healthcheck {
		os.Exit(runHealthcheck(cfg.Port))
	}

	logger := newLogger(cfg)
	slog.SetDefault(logger)

	m := metrics.New()

	var broker relay.Broker = relay.NewInMemoryBroker()
	if cfg.RedisURL != "" {
		rb, err := relay.NewRedisBroker(cfg.RedisURL, "", logger)
		if err != nil {
			logger.Error("failed to initialize redis broker, aborting startup", "error", err)
			os.Exit(1)
		}
		broker = rb
		logger.Info("redis pub/sub broker enabled")
	}

	hub := relay.NewHub(cfg, m, logger, broker)

	bgCtx, bgCancel := context.WithCancel(context.Background())
	hub.StartBackground(bgCtx)

	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           hub.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20, // 1 MiB
	}

	logger.Info("gatekeeper relay server starting",
		"port", cfg.Port,
		"version", cfg.Version,
		"max_rooms", cfg.MaxRooms,
		"max_guests_per_room", cfg.MaxGuestsPerRoom,
		"room_idle_ttl", cfg.RoomIdleTTL.String(),
		"redis_enabled", broker.Enabled(),
	)

	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("http server listen failed", "error", err)
			os.Exit(1)
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)
	sig := <-sigCh

	logger.Info("shutdown signal received, draining server", "signal", sig.String())
	hub.SetReady(false)

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Warn("http server shutdown error", "error", err)
	}
	bgCancel()
	hub.Shutdown(shutdownCtx)
	logger.Info("server exited cleanly")
}
