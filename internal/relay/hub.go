package relay

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"golang.org/x/time/rate"

	"go-gatekeeper/internal/config"
	"go-gatekeeper/internal/metrics"
)

const (
	MaxMessageSize = 32 * 1024
	WriteWait      = 10 * time.Second
	PongWait       = 60 * time.Second
	PingPeriod     = (PongWait * 9) / 10
)

var defaultTrustedDomains = []string{
	"onrender.com",
	"render.com",
	"railway.app",
	"ngrok",
	"fly.dev",
	"koyeb.app",
	"vishalraut2106.github.io",
}

// Client represents a connected host or guest WebSocket participant.
type Client struct {
	room      *Room
	conn      *websocket.Conn
	send      chan Message
	role      string // "host" or "guest"
	closeOnce sync.Once
}

func (c *Client) closeSend() {
	c.closeOnce.Do(func() {
		close(c.send)
	})
}

// Room coordinates one host and zero or more guests (locally or bridged via Broker).
type Room struct {
	Code         string
	hub          *Hub
	Host         *Client
	Guests       map[*Client]bool
	hasLocalHost bool
	history      *RingBuffer
	broadcast    chan Message
	remoteIn     chan Envelope
	register     chan *Client
	unregister   chan *Client
	done         chan struct{}
	closeOnce    sync.Once
	cancelSub    func()
	createdAt    time.Time
	lastActiveNs atomic.Int64

	mu         sync.Mutex
	GuestCount int
}

func (r *Room) touch() {
	r.lastActiveNs.Store(time.Now().UnixNano())
}

func (r *Room) lastActive() time.Time {
	return time.Unix(0, r.lastActiveNs.Load())
}

// Hub owns room state, rate limiters, metrics, structured logging, and shutdown coordination.
type Hub struct {
	cfg            config.Config
	metrics        *metrics.Metrics
	logger         *slog.Logger
	broker         Broker
	instanceID     string
	cryptoRandRead func([]byte) (int, error)

	roomsMu     sync.RWMutex
	rooms       map[string]*Room
	ipLimiters  sync.Map
	totalConns  atomic.Int64
	ready       atomic.Bool
	wg          sync.WaitGroup
	serverStart time.Time
	upgrader    websocket.Upgrader
}

// NewHub builds a Hub with the supplied configuration, metrics registry, logger, and broker.
func NewHub(cfg config.Config, m *metrics.Metrics, logger *slog.Logger, broker Broker) *Hub {
	if logger == nil {
		logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}
	if m == nil {
		m = metrics.New()
	}
	if broker == nil {
		broker = NewInMemoryBroker()
	}

	instBytes := make([]byte, 4)
	_, _ = rand.Read(instBytes)

	h := &Hub{
		cfg:            cfg,
		metrics:        m,
		logger:         logger,
		broker:         broker,
		instanceID:     hex.EncodeToString(instBytes),
		cryptoRandRead: rand.Read,
		rooms:          make(map[string]*Room),
		serverStart:    time.Now(),
	}
	h.ready.Store(true)
	h.upgrader = websocket.Upgrader{
		ReadBufferSize:  8192,
		WriteBufferSize: 8192,
		CheckOrigin: func(r *http.Request) bool {
			return IsAllowedOrigin(r.Header.Get("Origin"), cfg.AllowedOrigins)
		},
	}
	return h
}

// SetCryptoRandReader injects a custom CSPRNG reader (for testing failure paths).
func (h *Hub) SetCryptoRandReader(fn func([]byte) (int, error)) {
	h.cryptoRandRead = fn
}

// InstanceID returns the unique pod/process identifier used to deduplicate Pub/Sub frames.
func (h *Hub) InstanceID() string {
	return h.instanceID
}

// IsReady reports whether the server is accepting new traffic.
func (h *Hub) IsReady() bool {
	return h.ready.Load()
}

// SetReady sets the server readiness state (e.g., false when draining on SIGTERM).
func (h *Hub) SetReady(ready bool) {
	h.ready.Store(ready)
}

// RoomCount returns the number of active rooms tracked by this instance.
func (h *Hub) RoomCount() int {
	h.roomsMu.RLock()
	defer h.roomsMu.RUnlock()
	return len(h.rooms)
}

// ResetLimiters clears the per-IP rate limiter cache (primarily for tests).
func (h *Hub) ResetLimiters() {
	h.ipLimiters = sync.Map{}
}

// IsAllowedOrigin validates browser Origin headers against trusted hosting domains and localhost.
func IsAllowedOrigin(origin string, extraDomains []string) bool {
	if origin == "" {
		return true
	}
	if origin == "null" {
		return false
	}

	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return false
	}
	if host == "localhost" || host == "127.0.0.1" {
		return true
	}

	for _, domain := range defaultTrustedDomains {
		if host == domain || strings.HasSuffix(host, "."+domain) {
			return true
		}
	}
	for _, domain := range extraDomains {
		if domain != "" && (host == domain || strings.HasSuffix(host, "."+domain)) {
			return true
		}
	}
	return false
}

// GenerateCode produces a 10-character uppercase hex room code from 5 CSPRNG bytes.
func (h *Hub) GenerateCode() string {
	b := make([]byte, 5)
	if _, err := h.cryptoRandRead(b); err != nil {
		h.logger.Error("crypto/rand unavailable", "error", err)
		os.Exit(1)
	}
	return strings.ToUpper(hex.EncodeToString(b))
}

// ClientIP extracts the caller IP, trusting X-Forwarded-For / X-Real-IP only from trusted proxies.
func (h *Hub) ClientIP(r *http.Request) string {
	remoteHost, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		remoteHost = r.RemoteAddr
	}
	if h.cfg.IsTrustedProxy(r.RemoteAddr) {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			first := strings.TrimSpace(strings.Split(xff, ",")[0])
			if first != "" {
				return first
			}
		}
		if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
			return xri
		}
	}
	return remoteHost
}

// GuestURL builds the guest URL preserving HTTPS behind TLS terminators and reverse proxies.
func (h *Hub) GuestURL(code string, r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	} else if h.cfg.IsTrustedProxy(r.RemoteAddr) {
		if proto := strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0])); proto == "https" {
			scheme = "https"
		}
	}
	if scheme == "http" {
		host := strings.ToLower(r.Host)
		for _, domain := range defaultTrustedDomains {
			if strings.Contains(host, domain) {
				scheme = "https"
				break
			}
		}
	}
	return fmt.Sprintf("%s://%s/%s", scheme, r.Host, code)
}

func (h *Hub) allowConnection(ip string) bool {
	perMin := h.cfg.RateLimitPerMin
	if perMin <= 0 {
		perMin = 10
	}
	burst := h.cfg.RateLimitBurst
	if burst <= 0 {
		burst = 10
	}
	interval := time.Minute / time.Duration(perMin)
	limiterI, _ := h.ipLimiters.LoadOrStore(ip, rate.NewLimiter(rate.Every(interval), burst))
	limiter := limiterI.(*rate.Limiter)
	return limiter.Allow()
}

// StartBackground launches periodic cleanup goroutines that terminate cleanly when ctx is cancelled.
func (h *Hub) StartBackground(ctx context.Context) {
	h.wg.Add(2)
	go func() {
		defer h.wg.Done()
		ticker := time.NewTicker(10 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				burst := float64(h.cfg.RateLimitBurst)
				if burst <= 0 {
					burst = 10
				}
				h.ipLimiters.Range(func(key, value interface{}) bool {
					limiter := value.(*rate.Limiter)
					if limiter.Tokens() >= burst {
						h.ipLimiters.Delete(key)
					}
					return true
				})
			}
		}
	}()

	go func() {
		defer h.wg.Done()
		ticker := time.NewTicker(1 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				h.evictIdleRooms()
			}
		}
	}()
}

func (h *Hub) evictIdleRooms() {
	ttl := h.cfg.RoomIdleTTL
	if ttl <= 0 {
		return
	}
	cutoff := time.Now().Add(-ttl)

	h.roomsMu.RLock()
	var stale []*Room
	for _, r := range h.rooms {
		if r.lastActive().Before(cutoff) {
			stale = append(stale, r)
		}
	}
	h.roomsMu.RUnlock()

	for _, r := range stale {
		h.logger.Info("evicting idle room", "room", r.Code, "idle_ttl", ttl.String())
		r.destroy("\nSession closed due to inactivity.\n", true)
	}
}

// NewRoom creates and starts a host-owned Room (exported for unit tests and internal use).
func (h *Hub) NewRoom() *Room {
	return h.createRoom("", true)
}

func (h *Hub) createRoom(fixedCode string, localHost bool) *Room {
	code := fixedCode
	if code == "" {
		for {
			candidate := h.GenerateCode()
			h.roomsMu.RLock()
			_, exists := h.rooms[candidate]
			h.roomsMu.RUnlock()
			if !exists {
				code = candidate
				break
			}
		}
	} else {
		h.roomsMu.RLock()
		existing, exists := h.rooms[code]
		h.roomsMu.RUnlock()
		if exists {
			return existing
		}
	}

	var cancelSub func()
	if h.broker.Enabled() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		if localHost {
			if err := h.broker.RegisterRoom(ctx, code, h.cfg.RoomIdleTTL); err != nil {
				h.metrics.BrokerErrorsTotal.WithLabelValues("register_room").Inc()
				h.logger.Warn("failed to register room in broker", "room", code, "error", err)
			}
		}
		// Buffer remoteIn so any early Pub/Sub deliveries wait cleanly until r.run() starts.
		cancel()
	}

	now := time.Now()
	r := &Room{
		Code:         code,
		hub:          h,
		Guests:       make(map[*Client]bool),
		hasLocalHost: localHost,
		history:      NewRingBuffer(h.cfg.MaxHistoryFrames, h.cfg.MaxHistoryBytes),
		broadcast:    make(chan Message, 64),
		remoteIn:     make(chan Envelope, 64),
		register:     make(chan *Client, 16),
		unregister:   make(chan *Client, 16),
		done:         make(chan struct{}),
		createdAt:    now,
	}
	r.lastActiveNs.Store(now.UnixNano())

	if h.broker.Enabled() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		if !localHost {
			if hist, err := h.broker.GetHistory(ctx, code); err != nil {
				h.metrics.BrokerErrorsTotal.WithLabelValues("get_history").Inc()
				h.logger.Warn("failed to load room history from broker", "room", code, "error", err)
			} else {
				for _, m := range hist {
					r.history.Push(m)
				}
			}
		}
		unsub, err := h.broker.Subscribe(ctx, code, func(env Envelope) {
			select {
			case r.remoteIn <- env:
			case <-r.done:
			}
		})
		cancel()
		if err != nil {
			h.metrics.BrokerErrorsTotal.WithLabelValues("subscribe").Inc()
			h.logger.Warn("failed to subscribe room to broker", "room", code, "error", err)
		} else {
			cancelSub = unsub
			r.cancelSub = cancelSub
		}
	}

	h.roomsMu.Lock()
	if existing, exists := h.rooms[code]; exists {
		h.roomsMu.Unlock()
		if cancelSub != nil {
			cancelSub()
		}
		return existing
	}
	h.rooms[code] = r
	h.metrics.ActiveRooms.Inc()
	h.wg.Add(1)
	h.roomsMu.Unlock()

	go func() {
		defer h.wg.Done()
		r.run()
	}()

	h.logger.Info("room created", "room", code, "local_host", localHost)
	return r
}

func (r *Room) destroy(notice string, notifyBroker bool) {
	r.closeOnce.Do(func() {
		r.hub.roomsMu.Lock()
		if cur, ok := r.hub.rooms[r.Code]; ok && cur == r {
			delete(r.hub.rooms, r.Code)
			r.hub.metrics.ActiveRooms.Dec()
		}
		r.hub.roomsMu.Unlock()

		r.hub.metrics.RoomDurationSeconds.Observe(time.Since(r.createdAt).Seconds())

		if r.cancelSub != nil {
			r.cancelSub()
		}

		if notifyBroker && r.hasLocalHost && r.hub.broker.Enabled() {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			if err := r.hub.broker.Publish(ctx, Envelope{
				RoomCode:       r.Code,
				Target:         "guests",
				SourceInstance: r.hub.instanceID,
				Closed:         true,
				Msg:            Message{Type: "stderr", Data: notice},
			}); err != nil {
				r.hub.metrics.BrokerErrorsTotal.WithLabelValues("publish_close").Inc()
			}
			if err := r.hub.broker.UnregisterRoom(ctx, r.Code); err != nil {
				r.hub.metrics.BrokerErrorsTotal.WithLabelValues("unregister_room").Inc()
			}
			cancel()
		}

		r.mu.Lock()
		if r.Host != nil {
			if notice != "" {
				select {
				case r.Host.send <- Message{Type: "stderr", Data: notice}:
				default:
				}
			}
			r.Host.closeSend()
			r.hub.metrics.ActiveConnections.WithLabelValues("host").Dec()
			r.Host = nil
		}
		for guest := range r.Guests {
			if notice != "" {
				select {
				case guest.send <- Message{Type: "stderr", Data: notice}:
				default:
				}
			}
			guest.closeSend()
			delete(r.Guests, guest)
			r.hub.metrics.ActiveConnections.WithLabelValues("guest").Dec()
		}
		r.mu.Unlock()

		close(r.done)
		r.hub.logger.Info("room destroyed", "room", r.Code)
	})
}

func isGuestToHostType(msgType string) bool {
	return msgType == "submit_command" || msgType == "complete" || msgType == "approval_request"
}

func isOutputFrame(msgType string) bool {
	return msgType == "stdout" || msgType == "stderr"
}

func (r *Room) deliverToGuests(msg Message) {
	if isOutputFrame(msg.Type) && r.history != nil {
		r.history.Push(msg)
	}
	r.mu.Lock()
	for guest := range r.Guests {
		select {
		case guest.send <- msg:
		default:
			guest.closeSend()
			delete(r.Guests, guest)
			r.hub.metrics.ActiveConnections.WithLabelValues("guest").Dec()
			r.hub.metrics.SlowConsumerDropsTotal.Inc()
			r.hub.logger.Warn("dropped slow guest consumer", "room", r.Code)
		}
	}
	r.mu.Unlock()
}

func (r *Room) run() {
	for {
		select {
		case client := <-r.register:
			r.touch()
			if client.role == "guest" {
				history := r.history.Snapshot()
				replayed := 0
				for _, histMsg := range history {
					select {
					case client.send <- histMsg:
						replayed++
					default:
					}
				}
				if replayed > 0 {
					r.hub.metrics.HistoryReplayedFramesTotal.Add(float64(replayed))
				}

				r.mu.Lock()
				r.Guests[client] = true
				r.GuestCount++
				r.mu.Unlock()
				r.hub.metrics.ActiveConnections.WithLabelValues("guest").Inc()
				r.hub.logger.Info("guest connected", "room", r.Code, "replayed_frames", replayed)
			} else {
				r.mu.Lock()
				r.Host = client
				r.mu.Unlock()
				r.hub.metrics.ActiveConnections.WithLabelValues("host").Inc()
				r.hub.logger.Info("host connected", "room", r.Code)
			}

		case client := <-r.unregister:
			r.touch()
			if client.role == "guest" {
				r.mu.Lock()
				_, ok := r.Guests[client]
				if ok {
					delete(r.Guests, client)
					client.closeSend()
					r.hub.metrics.ActiveConnections.WithLabelValues("guest").Dec()
					r.hub.logger.Info("guest disconnected", "room", r.Code)
				}
				emptyShadow := !r.hasLocalHost && len(r.Guests) == 0
				r.mu.Unlock()
				if emptyShadow {
					r.destroy("", false)
					return
				}
			} else if client.role == "host" {
				r.hub.logger.Info("host disconnected", "room", r.Code)
				r.destroy("\nHost disconnected — session ended.\n", true)
				return
			}

		case message := <-r.broadcast:
			r.touch()
			r.hub.metrics.MessagesRelayedTotal.WithLabelValues(message.Type).Inc()

			if isGuestToHostType(message.Type) {
				r.mu.Lock()
				host := r.Host
				r.mu.Unlock()
				if host != nil {
					select {
					case host.send <- message:
					default:
					}
				} else if r.hub.broker.Enabled() {
					ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
					if err := r.hub.broker.Publish(ctx, Envelope{
						RoomCode:       r.Code,
						Target:         "host",
						SourceInstance: r.hub.instanceID,
						Msg:            message,
					}); err != nil {
						r.hub.metrics.BrokerErrorsTotal.WithLabelValues("publish_host").Inc()
					}
					cancel()
				}
			} else {
				r.deliverToGuests(message)
				if r.hasLocalHost && r.hub.broker.Enabled() {
					ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
					if isOutputFrame(message.Type) && r.hub.cfg.MaxHistoryFrames > 0 {
						if err := r.hub.broker.AppendHistory(ctx, r.Code, message, r.hub.cfg.MaxHistoryFrames, r.hub.cfg.RoomIdleTTL); err != nil {
							r.hub.metrics.BrokerErrorsTotal.WithLabelValues("append_history").Inc()
						}
					}
					if err := r.hub.broker.Publish(ctx, Envelope{
						RoomCode:       r.Code,
						Target:         "guests",
						SourceInstance: r.hub.instanceID,
						Msg:            message,
					}); err != nil {
						r.hub.metrics.BrokerErrorsTotal.WithLabelValues("publish_guests").Inc()
					}
					cancel()
				}
			}

			if r.hasLocalHost && r.hub.broker.Enabled() && r.hub.cfg.RoomIdleTTL > 0 {
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				_ = r.hub.broker.RefreshRoom(ctx, r.Code, r.hub.cfg.RoomIdleTTL)
				cancel()
			}

		case env := <-r.remoteIn:
			r.touch()
			if env.Closed {
				notice := env.Msg.Data
				if notice == "" {
					notice = "\nHost disconnected — session ended.\n"
				}
				r.destroy(notice, false)
				return
			}
			if env.Target == "host" {
				r.mu.Lock()
				host := r.Host
				r.mu.Unlock()
				if host != nil {
					select {
					case host.send <- env.Msg:
					default:
					}
				}
			} else {
				r.deliverToGuests(env.Msg)
			}

		case <-r.done:
			return
		}
	}
}

func (c *Client) readPump() {
	c.conn.SetReadLimit(MaxMessageSize)
	_ = c.conn.SetReadDeadline(time.Now().Add(PongWait))
	c.conn.SetPongHandler(func(string) error {
		_ = c.conn.SetReadDeadline(time.Now().Add(PongWait))
		return nil
	})
	defer func() {
		select {
		case c.room.unregister <- c:
		case <-c.room.done:
		}
		if c.conn != nil {
			_ = c.conn.Close()
		}
	}()
	for {
		var msg Message
		if err := c.conn.ReadJSON(&msg); err != nil {
			break
		}
		select {
		case c.room.broadcast <- msg:
		case <-c.room.done:
			return
		}
	}
}

func (c *Client) writePump() {
	ticker := time.NewTicker(PingPeriod)
	defer func() {
		ticker.Stop()
		if c.conn != nil {
			_ = c.conn.Close()
		}
	}()
	for {
		select {
		case msg, ok := <-c.send:
			_ = c.conn.SetWriteDeadline(time.Now().Add(WriteWait))
			if !ok {
				_ = c.conn.WriteMessage(websocket.CloseMessage, []byte{})
				return
			}
			if err := c.conn.WriteJSON(msg); err != nil {
				return
			}
		case <-ticker.C:
			_ = c.conn.SetWriteDeadline(time.Now().Add(WriteWait))
			if err := c.conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		}
	}
}

// HandleWebSocket handles WebSocket upgrade and room wiring for hosts and guests.
func (h *Hub) HandleWebSocket(w http.ResponseWriter, req *http.Request) {
	role := req.URL.Query().Get("role")
	if role != "host" {
		role = "guest"
	}

	if !h.ready.Load() {
		h.metrics.WSUpgradesTotal.WithLabelValues(role, "draining").Inc()
		http.Error(w, "Server is shutting down", http.StatusServiceUnavailable)
		return
	}

	if !IsAllowedOrigin(req.Header.Get("Origin"), h.cfg.AllowedOrigins) {
		h.metrics.WSUpgradesTotal.WithLabelValues(role, "origin_rejected").Inc()
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}

	ip := h.ClientIP(req)
	if !h.allowConnection(ip) {
		h.metrics.RateLimitDropsTotal.Inc()
		h.metrics.WSUpgradesTotal.WithLabelValues(role, "rate_limited").Inc()
		http.Error(w, "Too Many Requests", http.StatusTooManyRequests)
		h.logger.Warn("rate limit exceeded", "ip", ip, "role", role)
		return
	}

	if role == "host" && h.cfg.MaxRooms > 0 && h.RoomCount() >= h.cfg.MaxRooms {
		h.metrics.WSUpgradesTotal.WithLabelValues("host", "capacity_exceeded").Inc()
		http.Error(w, "Relay capacity reached", http.StatusServiceUnavailable)
		h.logger.Warn("room capacity reached", "max_rooms", h.cfg.MaxRooms)
		return
	}

	h.totalConns.Add(1)

	upgradeStart := time.Now()
	conn, err := h.upgrader.Upgrade(w, req, nil)
	if err != nil {
		h.metrics.WSUpgradesTotal.WithLabelValues(role, "upgrade_failed").Inc()
		h.logger.Warn("websocket upgrade failed", "role", role, "error", err)
		return
	}
	h.metrics.WSHandshakeDurationSeconds.Observe(time.Since(upgradeStart).Seconds())

	if role == "host" {
		r := h.NewRoom()
		client := &Client{room: r, conn: conn, send: make(chan Message, 256), role: "host"}
		r.register <- client

		client.send <- Message{
			Type:     "room_info",
			RoomCode: r.Code,
			GuestURL: h.GuestURL(r.Code, req),
		}

		h.metrics.WSUpgradesTotal.WithLabelValues("host", "accepted").Inc()
		h.spawnPumps(client)
		return
	}

	code := strings.TrimSpace(req.URL.Query().Get("code"))
	if code == "" {
		h.metrics.WSUpgradesTotal.WithLabelValues("guest", "invalid_code").Inc()
		_ = conn.WriteJSON(Message{Type: "stderr", Data: "Invalid or expired session code."})
		_ = conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(4001, "invalid code"))
		_ = conn.Close()
		return
	}

	h.roomsMu.RLock()
	r, ok := h.rooms[code]
	h.roomsMu.RUnlock()

	if !ok && h.broker.Enabled() {
		ctx, cancel := context.WithTimeout(req.Context(), 3*time.Second)
		exists, err := h.broker.RoomExists(ctx, code)
		cancel()
		if err != nil {
			h.metrics.BrokerErrorsTotal.WithLabelValues("room_exists").Inc()
		} else if exists {
			r = h.createRoom(code, false)
			ok = true
		}
	}

	if !ok {
		h.metrics.WSUpgradesTotal.WithLabelValues("guest", "invalid_code").Inc()
		_ = conn.WriteJSON(Message{Type: "stderr", Data: "Invalid or expired session code."})
		_ = conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(4001, "invalid code"))
		_ = conn.Close()
		return
	}

	if h.cfg.MaxGuestsPerRoom > 0 {
		r.mu.Lock()
		guestCount := len(r.Guests)
		r.mu.Unlock()
		if guestCount >= h.cfg.MaxGuestsPerRoom {
			h.metrics.WSUpgradesTotal.WithLabelValues("guest", "capacity_exceeded").Inc()
			_ = conn.WriteJSON(Message{Type: "stderr", Data: "Session room is full."})
			_ = conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(4003, "room full"))
			_ = conn.Close()
			return
		}
	}

	sendCap := 256
	if h.cfg.MaxHistoryFrames+64 > sendCap {
		sendCap = h.cfg.MaxHistoryFrames + 64
	}
	client := &Client{room: r, conn: conn, send: make(chan Message, sendCap), role: "guest"}
	select {
	case r.register <- client:
		h.metrics.WSUpgradesTotal.WithLabelValues("guest", "accepted").Inc()
		h.spawnPumps(client)
	case <-r.done:
		h.metrics.WSUpgradesTotal.WithLabelValues("guest", "room_closed").Inc()
		_ = conn.WriteJSON(Message{Type: "stderr", Data: "Host disconnected — session ended."})
		_ = conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(4002, "room closed"))
		_ = conn.Close()
	}
}

func (h *Hub) spawnPumps(client *Client) {
	h.wg.Add(2)
	go func() {
		defer h.wg.Done()
		client.writePump()
	}()
	go func() {
		defer h.wg.Done()
		client.readPump()
	}()
}

// HandleHealth serves the liveness endpoint (/health and /healthz).
func (h *Hub) HandleHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"status":      "ok",
		"uptime":      time.Since(h.serverStart).String(),
		"activeRooms": h.RoomCount(),
		"totalConns":  h.totalConns.Load(),
		"version":     h.cfg.Version,
	})
}

// HandleReady serves the readiness endpoint (/readyz), returning 503 during shutdown or broker failure.
func (h *Hub) HandleReady(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if !h.ready.Load() {
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]string{
			"status": "draining",
		})
		return
	}
	if h.broker.Enabled() {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		err := h.broker.Ping(ctx)
		cancel()
		if err != nil {
			h.metrics.BrokerErrorsTotal.WithLabelValues("ping").Inc()
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]string{
				"status": "broker_unavailable",
			})
			return
		}
	}
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"status": "ready",
	})
}

// HandleStats returns aggregate room statistics without leaking room codes.
func (h *Hub) HandleStats(w http.ResponseWriter, r *http.Request) {
	h.roomsMu.RLock()
	type roomInfo struct {
		Guests     int `json:"guests"`
		GuestCount int `json:"totalGuests"`
	}
	infos := make([]roomInfo, 0, len(h.rooms))
	for _, room := range h.rooms {
		room.mu.Lock()
		infos = append(infos, roomInfo{
			Guests:     len(room.Guests),
			GuestCount: room.GuestCount,
		})
		room.mu.Unlock()
	}
	h.roomsMu.RUnlock()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"rooms":  infos,
		"uptime": time.Since(h.serverStart).String(),
	})
}

// HandleMetrics serves Prometheus metrics, enforcing optional bearer token auth when METRICS_TOKEN is set.
func (h *Hub) HandleMetrics(w http.ResponseWriter, r *http.Request) {
	if h.cfg.MetricsToken != "" {
		const prefix = "Bearer "
		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(auth, prefix) {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		provided := strings.TrimPrefix(auth, prefix)
		if subtle.ConstantTimeCompare([]byte(provided), []byte(h.cfg.MetricsToken)) != 1 {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
	}
	h.metrics.Handler().ServeHTTP(w, r)
}

// Shutdown marks the hub unready, drains active rooms, waits for background/pump goroutines, and closes the broker.
func (h *Hub) Shutdown(ctx context.Context) {
	h.ready.Store(false)

	h.roomsMu.RLock()
	active := make([]*Room, 0, len(h.rooms))
	for _, r := range h.rooms {
		active = append(active, r)
	}
	h.roomsMu.RUnlock()

	notice := "\nServer is restarting, please reconnect shortly.\n"
	for _, r := range active {
		r.destroy(notice, true)
	}

	done := make(chan struct{})
	go func() {
		h.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-ctx.Done():
		h.logger.Warn("shutdown wait timed out before all goroutines exited")
	}

	if err := h.broker.Close(); err != nil {
		h.logger.Warn("broker close error", "error", err)
	}
	h.logger.Info("shutdown drained active rooms", "drained_rooms", len(active))
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (sr *statusRecorder) WriteHeader(code int) {
	sr.status = code
	sr.ResponseWriter.WriteHeader(code)
}

// Hijack preserves http.Hijacker for gorilla/websocket upgrades passing through RequestMiddleware.
func (sr *statusRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hj, ok := sr.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, fmt.Errorf("underlying ResponseWriter does not implement http.Hijacker")
	}
	return hj.Hijack()
}

// Handler builds the complete HTTP mux wrapped with request ID, access logging, and Prometheus HTTP metrics.
func (h *Hub) Handler() http.Handler {
	mux := http.NewServeMux()
	fs := http.FileServer(http.Dir(h.cfg.WebDir))

	mux.HandleFunc("/health", h.HandleHealth)
	mux.HandleFunc("/healthz", h.HandleHealth)
	mux.HandleFunc("/readyz", h.HandleReady)
	mux.HandleFunc("/stats", h.HandleStats)
	mux.HandleFunc("/metrics", h.HandleMetrics)
	mux.HandleFunc("/ws", h.HandleWebSocket)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" || filepath.Ext(r.URL.Path) != "" {
			fs.ServeHTTP(w, r)
			return
		}
		http.ServeFile(w, r, filepath.Join(h.cfg.WebDir, "index.html"))
	})

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqID := strings.TrimSpace(r.Header.Get("X-Request-ID"))
		if reqID == "" {
			b := make([]byte, 8)
			_, _ = rand.Read(b)
			reqID = hex.EncodeToString(b)
		}
		w.Header().Set("X-Request-ID", reqID)

		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		mux.ServeHTTP(rec, r)

		routePath := normalizeMetricPath(r.URL.Path)
		if r.URL.Path != "/ws" {
			h.metrics.HTTPRequestsTotal.WithLabelValues(routePath, r.Method, strconv.Itoa(rec.status)).Inc()
			h.metrics.HTTPRequestDurationSeconds.WithLabelValues(routePath, r.Method).Observe(time.Since(start).Seconds())
		}
		if r.URL.Path != "/health" && r.URL.Path != "/healthz" && r.URL.Path != "/readyz" && r.URL.Path != "/metrics" {
			h.logger.Info("http request",
				"request_id", reqID,
				"method", r.Method,
				"path", routePath,
				"status", rec.status,
				"duration_ms", time.Since(start).Milliseconds(),
			)
		}
	})
}

func normalizeMetricPath(p string) string {
	switch p {
	case "/health", "/healthz", "/readyz", "/stats", "/metrics", "/ws", "/":
		return p
	default:
		if filepath.Ext(p) != "" {
			return "/static"
		}
		return "/room"
	}
}
