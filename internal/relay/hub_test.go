package relay

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gorilla/websocket"

	"go-gatekeeper/internal/config"
	"go-gatekeeper/internal/metrics"
)

func newTestHub(t *testing.T, mutate func(*config.Config), broker Broker) *Hub {
	t.Helper()
	cfg := config.Load()
	if mutate != nil {
		mutate(&cfg)
	}
	return NewHub(cfg, metrics.New(), nil, broker)
}

func countGoroutines() int {
	runtime.GC()
	time.Sleep(20 * time.Millisecond)
	return runtime.NumGoroutine()
}

func waitForGoroutineCount(t *testing.T, want int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var last int
	for time.Now().Before(deadline) {
		last = countGoroutines()
		if last <= want {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("goroutine leak: want <= %d, got %d after %s", want, last, timeout)
}

func TestNoGoroutineLeakOnHostDisconnectWithGuestConnected(t *testing.T) {
	hub := newTestHub(t, nil, nil)
	srv := httptest.NewServer(hub.Handler())
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"
	baseline := countGoroutines()

	hostConn, _, err := websocket.DefaultDialer.Dial(wsURL+"?role=host", nil)
	if err != nil {
		t.Fatalf("host dial: %v", err)
	}

	var roomInfo Message
	if err := hostConn.ReadJSON(&roomInfo); err != nil {
		t.Fatalf("host read room_info: %v", err)
	}
	if roomInfo.RoomCode == "" {
		t.Fatalf("expected room code in room_info, got %+v", roomInfo)
	}

	guestURL := fmt.Sprintf("%s?role=guest&code=%s", wsURL, roomInfo.RoomCode)
	guestConn, _, err := websocket.DefaultDialer.Dial(guestURL, nil)
	if err != nil {
		t.Fatalf("guest dial: %v", err)
	}

	time.Sleep(100 * time.Millisecond)
	_ = hostConn.Close()

	go func() {
		for {
			if _, _, err := guestConn.ReadMessage(); err != nil {
				return
			}
		}
	}()

	waitForGoroutineCount(t, baseline+2, 2*time.Second)
	_ = guestConn.Close()
	hub.Shutdown(context.Background())
}

func TestRateLimitRejectsExcessRequests(t *testing.T) {
	hub := newTestHub(t, nil, nil)
	srv := httptest.NewServer(hub.Handler())
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws?role=guest&code=doesnotmatter"
	var rejected int
	for i := 0; i < 11; i++ {
		conn, resp, err := websocket.DefaultDialer.Dial(wsURL, nil)
		if err == nil {
			_ = conn.Close()
			continue
		}
		if resp != nil && resp.StatusCode == http.StatusTooManyRequests {
			rejected++
		}
	}
	if rejected == 0 {
		t.Fatalf("expected at least one 429 after 11 rapid requests, got none")
	}
}

func TestIsAllowedOrigin(t *testing.T) {
	cases := []struct {
		name   string
		origin string
		want   bool
	}{
		{"empty origin", "", true},
		{"render.com exact", "https://gatekeeper-relay.onrender.com", true},
		{"onrender.com subdomain", "https://staging.gatekeeper-relay.onrender.com", true},
		{"railway.app", "https://myapp.railway.app", true},
		{"github pages", "https://vishalraut2106.github.io", true},
		{"localhost", "http://localhost:3000", true},
		{"127.0.0.1", "http://127.0.0.1:3000", true},
		{"spoofed lookalike", "https://evilrender.com", false},
		{"spoofed suffix", "https://sub.render.com.attacker.net", false},
		{"unrelated domain", "https://attacker.com", false},
		{"malformed origin", "not a url", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsAllowedOrigin(tc.origin, nil); got != tc.want {
				t.Errorf("IsAllowedOrigin(%q) = %v, want %v", tc.origin, got, tc.want)
			}
		})
	}
}

func TestClientIPRejectsUntrustedForwardedHeaders(t *testing.T) {
	hub := newTestHub(t, func(c *config.Config) {
		c.TrustAllProxies = false
	}, nil)

	directReq := httptest.NewRequest("GET", "/ws", nil)
	directReq.RemoteAddr = "198.51.100.42:51000"
	directReq.Header.Set("X-Forwarded-For", "1.2.3.4")
	if got := hub.ClientIP(directReq); got != "198.51.100.42" {
		t.Fatalf("expected untrusted X-Forwarded-For to be ignored, got %q", got)
	}

	proxyReq := httptest.NewRequest("GET", "/ws", nil)
	proxyReq.RemoteAddr = "10.0.0.5:41000"
	proxyReq.Header.Set("X-Forwarded-For", "203.0.113.9, 10.0.0.5")
	if got := hub.ClientIP(proxyReq); got != "203.0.113.9" {
		t.Fatalf("expected trusted proxy X-Forwarded-For first hop, got %q", got)
	}
}

func TestGuestURLUsesForwardedProtoFromTrustedProxy(t *testing.T) {
	hub := newTestHub(t, nil, nil)
	req := httptest.NewRequest("GET", "/ws", nil)
	req.Host = "relay.example.com"
	req.RemoteAddr = "127.0.0.1:12345"
	req.Header.Set("X-Forwarded-Proto", "https")

	if got := hub.GuestURL("ABCDE12345", req); got != "https://relay.example.com/ABCDE12345" {
		t.Fatalf("expected https guestURL, got %q", got)
	}
}

func TestStatsDoesNotExposeRoomCode(t *testing.T) {
	hub := newTestHub(t, nil, nil)
	r := hub.NewRoom()
	defer r.destroy("", false)

	req := httptest.NewRequest("GET", "/stats", nil)
	w := httptest.NewRecorder()
	hub.HandleStats(w, req)

	body := w.Body.String()
	if strings.Contains(body, `"code"`) || strings.Contains(body, r.Code) {
		t.Fatalf("/stats response must not contain room code, got: %s", body)
	}
}

func TestGenerateCodeEntropyAndFailFast(t *testing.T) {
	if os.Getenv("GO_GATEKEEPER_RAND_FAILURE") == "1" {
		hub := NewHub(config.Load(), metrics.New(), slog.New(slog.NewTextHandler(os.Stderr, nil)), nil)
		hub.SetCryptoRandReader(func([]byte) (int, error) {
			return 0, errors.New("simulated CSPRNG failure")
		})
		hub.GenerateCode()
		os.Exit(0)
	}

	hub := newTestHub(t, nil, nil)
	if code := hub.GenerateCode(); len(code) != 10 {
		t.Fatalf("expected 10-char code, got %d (%q)", len(code), code)
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestGenerateCodeEntropyAndFailFast$")
	cmd.Env = append(os.Environ(), "GO_GATEKEEPER_RAND_FAILURE=1")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatal("expected GenerateCode to exit non-zero on CSPRNG failure")
	}
	if !strings.Contains(string(out), "crypto/rand unavailable") {
		t.Fatalf("expected CSPRNG failure log, got: %s", out)
	}
}

func TestMetricsAndHealthAndReadinessDrain(t *testing.T) {
	hub := newTestHub(t, func(c *config.Config) {
		c.MetricsToken = "prom-secret"
	}, nil)
	srv := httptest.NewServer(hub.Handler())
	defer srv.Close()

	// Unauthenticated /metrics rejected when METRICS_TOKEN is configured.
	resp, err := http.Get(srv.URL + "/metrics")
	if err != nil {
		t.Fatalf("get /metrics: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated /metrics, got %d", resp.StatusCode)
	}

	req, _ := http.NewRequest("GET", srv.URL+"/metrics", nil)
	req.Header.Set("Authorization", "Bearer prom-secret")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("get authenticated /metrics: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for authenticated /metrics, got %d", resp.StatusCode)
	}

	// /readyz -> 200 before shutdown, 503 after SetReady(false)
	readyResp, err := http.Get(srv.URL + "/readyz")
	if err != nil {
		t.Fatalf("get /readyz: %v", err)
	}
	_ = readyResp.Body.Close()
	if readyResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from /readyz, got %d", readyResp.StatusCode)
	}

	hub.SetReady(false)
	drainResp, err := http.Get(srv.URL + "/readyz")
	if err != nil {
		t.Fatalf("get draining /readyz: %v", err)
	}
	_ = drainResp.Body.Close()
	if drainResp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 from /readyz when draining, got %d", drainResp.StatusCode)
	}
	hub.Shutdown(context.Background())
}

func TestRoomCapacityLimitEnforced(t *testing.T) {
	hub := newTestHub(t, func(c *config.Config) {
		c.MaxRooms = 1
	}, nil)
	srv := httptest.NewServer(hub.Handler())
	defer srv.Close()
	defer hub.Shutdown(context.Background())

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws?role=host"
	c1, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("first host dial: %v", err)
	}
	defer func() { _ = c1.Close() }()

	_, resp, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err == nil {
		t.Fatalf("expected second host to be rejected at capacity")
	}
	if resp == nil || resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 at room capacity, got %+v", resp)
	}
}

func TestIdleRoomEviction(t *testing.T) {
	hub := newTestHub(t, func(c *config.Config) {
		c.RoomIdleTTL = 40 * time.Millisecond
	}, nil)
	r := hub.NewRoom()
	if hub.RoomCount() != 1 {
		t.Fatalf("expected 1 active room")
	}
	time.Sleep(80 * time.Millisecond)
	hub.evictIdleRooms()
	if hub.RoomCount() != 0 {
		t.Fatalf("expected idle room %s to be evicted, got %d rooms", r.Code, hub.RoomCount())
	}
}

func TestShutdownDrainsActiveRooms(t *testing.T) {
	hub := newTestHub(t, nil, nil)
	r := hub.NewRoom()
	host := &Client{room: r, send: make(chan Message, 4), role: "host"}
	guest := &Client{room: r, send: make(chan Message, 4), role: "guest"}

	r.mu.Lock()
	r.Host = host
	r.Guests[guest] = true
	r.mu.Unlock()

	hub.Shutdown(context.Background())

	if msg := <-host.send; msg.Data == "" {
		t.Errorf("expected shutdown notice for host")
	}
	if msg := <-guest.send; msg.Data == "" {
		t.Errorf("expected shutdown notice for guest")
	}
	if hub.RoomCount() != 0 {
		t.Errorf("expected all rooms drained on shutdown")
	}
}

func TestReadPumpEnforcesMessageSizeLimit(t *testing.T) {
	hub := newTestHub(t, nil, nil)
	srv := httptest.NewServer(hub.Handler())
	defer srv.Close()
	defer hub.Shutdown(context.Background())

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws?role=host"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close() }()

	var roomInfo Message
	if err := conn.ReadJSON(&roomInfo); err != nil {
		t.Fatalf("read room_info: %v", err)
	}

	oversized := Message{Type: "stdout", Data: strings.Repeat("A", MaxMessageSize+1024)}
	if err := conn.WriteJSON(oversized); err != nil {
		t.Fatalf("write oversized: %v", err)
	}

	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, _, err := conn.ReadMessage(); err == nil {
		t.Fatalf("expected connection close after oversized message")
	}
}

func TestRedisMultiReplicaRelay(t *testing.T) {
	mr := miniredis.RunT(t)
	redisURL := "redis://" + mr.Addr()

	b1, err := NewRedisBroker(redisURL, "pod-a", nil)
	if err != nil {
		t.Fatalf("broker1: %v", err)
	}
	b2, err := NewRedisBroker(redisURL, "pod-b", nil)
	if err != nil {
		t.Fatalf("broker2: %v", err)
	}

	hubA := newTestHub(t, nil, b1)
	hubB := newTestHub(t, nil, b2)

	srvA := httptest.NewServer(hubA.Handler())
	defer srvA.Close()
	defer hubA.Shutdown(context.Background())

	srvB := httptest.NewServer(hubB.Handler())
	defer srvB.Close()
	defer hubB.Shutdown(context.Background())

	wsA := "ws" + strings.TrimPrefix(srvA.URL, "http") + "/ws"
	wsB := "ws" + strings.TrimPrefix(srvB.URL, "http") + "/ws"

	hostConn, _, err := websocket.DefaultDialer.Dial(wsA+"?role=host", nil)
	if err != nil {
		t.Fatalf("host dial pod A: %v", err)
	}
	defer func() { _ = hostConn.Close() }()

	var roomInfo Message
	if err := hostConn.ReadJSON(&roomInfo); err != nil {
		t.Fatalf("host room_info: %v", err)
	}

	// Guest connects to Pod B using room code created on Pod A!
	guestConn, _, err := websocket.DefaultDialer.Dial(fmt.Sprintf("%s?role=guest&code=%s", wsB, roomInfo.RoomCode), nil)
	if err != nil {
		t.Fatalf("guest dial pod B: %v", err)
	}
	defer func() { _ = guestConn.Close() }()

	time.Sleep(100 * time.Millisecond)

	// 1. Guest on Pod B submits command -> arrives at Host on Pod A.
	if err := guestConn.WriteJSON(Message{Type: "submit_command", Command: "cipher-ls"}); err != nil {
		t.Fatalf("guest write: %v", err)
	}
	_ = hostConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	var hostRecv Message
	if err := hostConn.ReadJSON(&hostRecv); err != nil {
		t.Fatalf("host read cross-pod command: %v", err)
	}
	if hostRecv.Type != "submit_command" || hostRecv.Command != "cipher-ls" {
		t.Fatalf("unexpected host message: %+v", hostRecv)
	}

	// 2. Host on Pod A emits stdout -> arrives at Guest on Pod B.
	if err := hostConn.WriteJSON(Message{Type: "stdout", Data: "cipher-out"}); err != nil {
		t.Fatalf("host write: %v", err)
	}
	_ = guestConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	var guestRecv Message
	if err := guestConn.ReadJSON(&guestRecv); err != nil {
		t.Fatalf("guest read cross-pod stdout: %v", err)
	}
	if guestRecv.Type != "stdout" || guestRecv.Data != "cipher-out" {
		t.Fatalf("unexpected guest message: %+v", guestRecv)
	}
}

func TestReconnectingGuestReceivesBufferedHistoryAndHandshakeMetric(t *testing.T) {
	hub := newTestHub(t, func(c *config.Config) {
		c.MaxHistoryFrames = 10
		c.MaxHistoryBytes = 4096
	}, nil)
	srv := httptest.NewServer(hub.Handler())
	defer srv.Close()
	defer hub.Shutdown(context.Background())

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"

	hostConn, _, err := websocket.DefaultDialer.Dial(wsURL+"?role=host", nil)
	if err != nil {
		t.Fatalf("host dial: %v", err)
	}
	defer func() { _ = hostConn.Close() }()

	var roomInfo Message
	if err := hostConn.ReadJSON(&roomInfo); err != nil {
		t.Fatalf("read room_info: %v", err)
	}

	// Emit 3 output frames before guest connects (plus status, which should not be replayed).
	for _, m := range []Message{
		{Type: "stdout", Data: "enc-line-1"},
		{Type: "stderr", Data: "enc-err-2"},
		{Type: "status", Msg: "enc-status"},
		{Type: "stdout", Data: "enc-line-3"},
	} {
		if err := hostConn.WriteJSON(m); err != nil {
			t.Fatalf("host write: %v", err)
		}
	}
	time.Sleep(80 * time.Millisecond)

	guestConn, _, err := websocket.DefaultDialer.Dial(fmt.Sprintf("%s?role=guest&code=%s", wsURL, roomInfo.RoomCode), nil)
	if err != nil {
		t.Fatalf("guest dial: %v", err)
	}
	defer func() { _ = guestConn.Close() }()

	want := []Message{
		{Type: "stdout", Data: "enc-line-1"},
		{Type: "stderr", Data: "enc-err-2"},
		{Type: "stdout", Data: "enc-line-3"},
	}
	for i, exp := range want {
		_ = guestConn.SetReadDeadline(time.Now().Add(2 * time.Second))
		var got Message
		if err := guestConn.ReadJSON(&got); err != nil {
			t.Fatalf("guest read replay %d: %v", i, err)
		}
		if got.Type != exp.Type || got.Data != exp.Data {
			t.Fatalf("replay[%d] = %+v, want %+v", i, got, exp)
		}
	}

	resp, err := http.Get(srv.URL + "/metrics")
	if err != nil {
		t.Fatalf("get /metrics: %v", err)
	}
	bodyBytes, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	body := string(bodyBytes)
	if !strings.Contains(body, "gatekeeper_ws_handshake_duration_seconds_count 2") {
		t.Fatalf("expected handshake duration count 2 in metrics, got:\n%s", body)
	}
	if !strings.Contains(body, "gatekeeper_history_replayed_frames_total 3") {
		t.Fatalf("expected history replayed count 3 in metrics, got:\n%s", body)
	}
}

func TestRedisMultiReplicaHistoryReplay(t *testing.T) {
	mr := miniredis.RunT(t)
	redisURL := "redis://" + mr.Addr()

	b1, err := NewRedisBroker(redisURL, "pod-a", nil)
	if err != nil {
		t.Fatalf("broker1: %v", err)
	}
	b2, err := NewRedisBroker(redisURL, "pod-b", nil)
	if err != nil {
		t.Fatalf("broker2: %v", err)
	}

	hubA := newTestHub(t, nil, b1)
	hubB := newTestHub(t, nil, b2)

	srvA := httptest.NewServer(hubA.Handler())
	defer srvA.Close()
	defer hubA.Shutdown(context.Background())

	srvB := httptest.NewServer(hubB.Handler())
	defer srvB.Close()
	defer hubB.Shutdown(context.Background())

	wsA := "ws" + strings.TrimPrefix(srvA.URL, "http") + "/ws"
	wsB := "ws" + strings.TrimPrefix(srvB.URL, "http") + "/ws"

	hostConn, _, err := websocket.DefaultDialer.Dial(wsA+"?role=host", nil)
	if err != nil {
		t.Fatalf("host dial pod A: %v", err)
	}
	defer func() { _ = hostConn.Close() }()

	var roomInfo Message
	if err := hostConn.ReadJSON(&roomInfo); err != nil {
		t.Fatalf("read room_info: %v", err)
	}

	// Host streams output BEFORE any guest connects to Pod B.
	if err := hostConn.WriteJSON(Message{Type: "stdout", Data: "prior-output-1"}); err != nil {
		t.Fatalf("host write 1: %v", err)
	}
	if err := hostConn.WriteJSON(Message{Type: "stderr", Data: "prior-error-2"}); err != nil {
		t.Fatalf("host write 2: %v", err)
	}
	time.Sleep(100 * time.Millisecond)

	guestConn, _, err := websocket.DefaultDialer.Dial(fmt.Sprintf("%s?role=guest&code=%s", wsB, roomInfo.RoomCode), nil)
	if err != nil {
		t.Fatalf("guest dial pod B: %v", err)
	}
	defer func() { _ = guestConn.Close() }()

	for i, exp := range []struct{ typ, data string }{
		{"stdout", "prior-output-1"},
		{"stderr", "prior-error-2"},
	} {
		_ = guestConn.SetReadDeadline(time.Now().Add(2 * time.Second))
		var got Message
		if err := guestConn.ReadJSON(&got); err != nil {
			t.Fatalf("guest read cross-pod history %d: %v", i, err)
		}
		if got.Type != exp.typ || got.Data != exp.data {
			t.Fatalf("cross-pod history[%d] = %+v, want %+v", i, got, exp)
		}
	}
}
