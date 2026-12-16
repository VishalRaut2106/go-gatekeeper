package metrics

import (
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Metrics holds Prometheus collectors on an isolated registry for safe testing and runtime scraping.
type Metrics struct {
	Registry                   *prometheus.Registry
	ActiveRooms                prometheus.Gauge
	ActiveConnections          *prometheus.GaugeVec
	WSUpgradesTotal            *prometheus.CounterVec
	WSHandshakeDurationSeconds prometheus.Histogram
	RateLimitDropsTotal        prometheus.Counter
	SlowConsumerDropsTotal     prometheus.Counter
	HistoryReplayedFramesTotal prometheus.Counter
	MessagesRelayedTotal       *prometheus.CounterVec
	RoomDurationSeconds        prometheus.Histogram
	HTTPRequestsTotal          *prometheus.CounterVec
	HTTPRequestDurationSeconds *prometheus.HistogramVec
	BrokerErrorsTotal          *prometheus.CounterVec
}

// New creates and registers all relay server Prometheus metrics on a dedicated registry.
func New() *Metrics {
	reg := prometheus.NewRegistry()

	m := &Metrics{
		Registry: reg,
		ActiveRooms: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "gatekeeper_active_rooms",
			Help: "Current number of active relay rooms hosted on this instance.",
		}),
		ActiveConnections: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "gatekeeper_active_connections",
			Help: "Current number of active WebSocket connections by client role.",
		}, []string{"role"}),
		WSUpgradesTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gatekeeper_ws_upgrades_total",
			Help: "Total WebSocket upgrade attempts partitioned by role and outcome.",
		}, []string{"role", "outcome"}),
		WSHandshakeDurationSeconds: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "gatekeeper_ws_handshake_duration_seconds",
			Help:    "WebSocket upgrade handshake duration in seconds.",
			Buckets: []float64{0.0005, 0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1},
		}),
		RateLimitDropsTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "gatekeeper_ratelimit_drops_total",
			Help: "Total WebSocket upgrade requests rejected by the per-IP rate limiter.",
		}),
		SlowConsumerDropsTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "gatekeeper_slow_consumer_drops_total",
			Help: "Total guest connections disconnected because their outbound buffer filled.",
		}),
		HistoryReplayedFramesTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "gatekeeper_history_replayed_frames_total",
			Help: "Total buffered stdout/stderr frames replayed to connecting guests.",
		}),
		MessagesRelayedTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gatekeeper_messages_relayed_total",
			Help: "Total E2EE message envelopes relayed partitioned by message type.",
		}, []string{"type"}),
		RoomDurationSeconds: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "gatekeeper_room_duration_seconds",
			Help:    "Lifetime duration of relay rooms in seconds.",
			Buckets: prometheus.ExponentialBuckets(1, 2, 14),
		}),
		HTTPRequestsTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gatekeeper_http_requests_total",
			Help: "Total HTTP requests handled by path, method, and status code.",
		}, []string{"path", "method", "status"}),
		HTTPRequestDurationSeconds: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "gatekeeper_http_request_duration_seconds",
			Help:    "HTTP request latency in seconds (excluding upgraded long-lived WebSocket streams).",
			Buckets: prometheus.DefBuckets,
		}, []string{"path", "method"}),
		BrokerErrorsTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gatekeeper_broker_errors_total",
			Help: "Total errors communicating with the room state/pubsub broker.",
		}, []string{"operation"}),
	}

	reg.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		m.ActiveRooms,
		m.ActiveConnections,
		m.WSUpgradesTotal,
		m.WSHandshakeDurationSeconds,
		m.RateLimitDropsTotal,
		m.SlowConsumerDropsTotal,
		m.HistoryReplayedFramesTotal,
		m.MessagesRelayedTotal,
		m.RoomDurationSeconds,
		m.HTTPRequestsTotal,
		m.HTTPRequestDurationSeconds,
		m.BrokerErrorsTotal,
	)

	// Pre-initialize label series so dashboards see zero values on startup.
	m.ActiveConnections.WithLabelValues("host").Set(0)
	m.ActiveConnections.WithLabelValues("guest").Set(0)

	return m
}

// Handler returns the Prometheus HTTP scrape handler backed by this registry.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.Registry, promhttp.HandlerOpts{
		EnableOpenMetrics: true,
	})
}
