package relay

// Message represents the JSON envelope exchanged over WebSockets between host, relay, and guests.
// Sensitive command/stdout payloads remain E2EE encrypted client-side.
type Message struct {
	Type     string   `json:"type"`
	Data     string   `json:"data,omitempty"`
	Command  string   `json:"command,omitempty"`
	Msg      string   `json:"msg,omitempty"`
	Hits     []string `json:"hits,omitempty"`
	Prefix   string   `json:"prefix,omitempty"`
	RoomCode string   `json:"roomCode,omitempty"`
	GuestURL string   `json:"guestURL,omitempty"`
	Queue    int      `json:"queue,omitempty"`
}

// Envelope wraps a Message for cross-instance Pub/Sub routing when Redis scaling is enabled.
type Envelope struct {
	RoomCode       string  `json:"roomCode"`
	Target         string  `json:"target"` // "host" or "guests"
	SourceInstance string  `json:"sourceInstance"`
	Closed         bool    `json:"closed,omitempty"`
	Msg            Message `json:"msg"`
}
