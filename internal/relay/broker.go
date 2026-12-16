package relay

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// Broker abstracts optional multi-replica room discovery and message fanout.
type Broker interface {
	Enabled() bool
	RegisterRoom(ctx context.Context, code string, ttl time.Duration) error
	RefreshRoom(ctx context.Context, code string, ttl time.Duration) error
	UnregisterRoom(ctx context.Context, code string) error
	RoomExists(ctx context.Context, code string) (bool, error)
	Publish(ctx context.Context, env Envelope) error
	Subscribe(ctx context.Context, code string, handler func(Envelope)) (func(), error)
	AppendHistory(ctx context.Context, code string, msg Message, maxFrames int, ttl time.Duration) error
	GetHistory(ctx context.Context, code string) ([]Message, error)
	Ping(ctx context.Context) error
	Close() error
}

// InMemoryBroker is the zero-dependency default broker for single-instance deployments (e.g., Render Free Tier).
type InMemoryBroker struct{}

func NewInMemoryBroker() *InMemoryBroker { return &InMemoryBroker{} }

func (b *InMemoryBroker) Enabled() bool { return false }

func (b *InMemoryBroker) RegisterRoom(context.Context, string, time.Duration) error { return nil }
func (b *InMemoryBroker) RefreshRoom(context.Context, string, time.Duration) error  { return nil }
func (b *InMemoryBroker) UnregisterRoom(context.Context, string) error              { return nil }
func (b *InMemoryBroker) RoomExists(context.Context, string) (bool, error)          { return false, nil }
func (b *InMemoryBroker) Publish(context.Context, Envelope) error                   { return nil }
func (b *InMemoryBroker) Subscribe(context.Context, string, func(Envelope)) (func(), error) {
	return func() {}, nil
}
func (b *InMemoryBroker) AppendHistory(context.Context, string, Message, int, time.Duration) error {
	return nil
}
func (b *InMemoryBroker) GetHistory(context.Context, string) ([]Message, error) { return nil, nil }
func (b *InMemoryBroker) Ping(context.Context) error                             { return nil }
func (b *InMemoryBroker) Close() error               { return nil }

// RedisBroker enables stateless horizontal scaling across multiple Go relay pods via Redis Pub/Sub.
type RedisBroker struct {
	client     *redis.Client
	instanceID string
	logger     *slog.Logger
}

// NewRedisBroker parses redisURL, verifies connectivity, and returns a configured RedisBroker.
func NewRedisBroker(redisURL, instanceID string, logger *slog.Logger) (*RedisBroker, error) {
	if instanceID == "" {
		b := make([]byte, 8)
		_, _ = rand.Read(b)
		instanceID = hex.EncodeToString(b)
	}
	opts, err := redis.ParseURL(redisURL)
	if err != nil {
		return nil, fmt.Errorf("parse REDIS_URL: %w", err)
	}
	client := redis.NewClient(opts)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := client.Ping(ctx).Err(); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("redis ping failed: %w", err)
	}

	return &RedisBroker{
		client:     client,
		instanceID: instanceID,
		logger:     logger,
	}, nil
}

func (b *RedisBroker) Enabled() bool { return true }

func roomKey(code string) string     { return "gatekeeper:room:" + code }
func roomChannel(code string) string { return "gatekeeper:ch:" + code }
func roomHistKey(code string) string { return "gatekeeper:hist:" + code }

func (b *RedisBroker) RegisterRoom(ctx context.Context, code string, ttl time.Duration) error {
	if ttl <= 0 {
		ttl = 30 * time.Minute
	}
	return b.client.Set(ctx, roomKey(code), b.instanceID, ttl).Err()
}

func (b *RedisBroker) RefreshRoom(ctx context.Context, code string, ttl time.Duration) error {
	if ttl <= 0 {
		ttl = 30 * time.Minute
	}
	return b.client.Expire(ctx, roomKey(code), ttl).Err()
}

func (b *RedisBroker) UnregisterRoom(ctx context.Context, code string) error {
	return b.client.Del(ctx, roomKey(code), roomHistKey(code)).Err()
}

func (b *RedisBroker) AppendHistory(ctx context.Context, code string, msg Message, maxFrames int, ttl time.Duration) error {
	if maxFrames <= 0 {
		return nil
	}
	payload, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	if ttl <= 0 {
		ttl = 30 * time.Minute
	}
	key := roomHistKey(code)
	pipe := b.client.Pipeline()
	pipe.RPush(ctx, key, payload)
	pipe.LTrim(ctx, key, -int64(maxFrames), -1)
	pipe.Expire(ctx, key, ttl)
	_, err = pipe.Exec(ctx)
	return err
}

func (b *RedisBroker) GetHistory(ctx context.Context, code string) ([]Message, error) {
	rawItems, err := b.client.LRange(ctx, roomHistKey(code), 0, -1).Result()
	if err != nil {
		return nil, err
	}
	out := make([]Message, 0, len(rawItems))
	for _, item := range rawItems {
		var msg Message
		if err := json.Unmarshal([]byte(item), &msg); err != nil {
			continue
		}
		out = append(out, msg)
	}
	return out, nil
}

func (b *RedisBroker) RoomExists(ctx context.Context, code string) (bool, error) {
	n, err := b.client.Exists(ctx, roomKey(code)).Result()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

func (b *RedisBroker) Publish(ctx context.Context, env Envelope) error {
	env.SourceInstance = b.instanceID
	payload, err := json.Marshal(env)
	if err != nil {
		return err
	}
	return b.client.Publish(ctx, roomChannel(env.RoomCode), payload).Err()
}

func (b *RedisBroker) Subscribe(ctx context.Context, code string, handler func(Envelope)) (func(), error) {
	pubsub := b.client.Subscribe(ctx, roomChannel(code))
	if _, err := pubsub.Receive(ctx); err != nil {
		_ = pubsub.Close()
		return nil, err
	}

	ch := pubsub.Channel()
	var once sync.Once
	done := make(chan struct{})

	go func() {
		defer close(done)
		for msg := range ch {
			var env Envelope
			if err := json.Unmarshal([]byte(msg.Payload), &env); err != nil {
				if b.logger != nil {
					b.logger.Warn("redis envelope decode failed", "room", code, "error", err)
				}
				continue
			}
			// Ignore messages originated by this exact pod to avoid duplicate delivery.
			if env.SourceInstance == b.instanceID {
				continue
			}
			handler(env)
		}
	}()

	cancel := func() {
		once.Do(func() {
			_ = pubsub.Close()
			<-done
		})
	}
	return cancel, nil
}

func (b *RedisBroker) Ping(ctx context.Context) error {
	if b.client == nil {
		return errors.New("redis client not initialized")
	}
	return b.client.Ping(ctx).Err()
}

func (b *RedisBroker) Close() error {
	if b.client != nil {
		return b.client.Close()
	}
	return nil
}
