package relay

import (
	"fmt"
	"sync"
	"testing"
)

func TestRingBufferFrameCapEviction(t *testing.T) {
	rb := NewRingBuffer(3, 4096)
	for i := 1; i <= 5; i++ {
		rb.Push(Message{Type: "stdout", Data: fmt.Sprintf("line-%d", i)})
	}

	snap := rb.Snapshot()
	if len(snap) != 3 {
		t.Fatalf("expected 3 frames, got %d", len(snap))
	}
	want := []string{"line-3", "line-4", "line-5"}
	for i, w := range want {
		if snap[i].Data != w {
			t.Errorf("frame %d = %q, want %q", i, snap[i].Data, w)
		}
	}
	count, bytes := rb.Stats()
	if count != 3 || bytes <= 0 {
		t.Fatalf("unexpected stats: count=%d bytes=%d", count, bytes)
	}
}

func TestRingBufferByteCapEviction(t *testing.T) {
	// Each frame: len("stdout")=6 + len(Data)=4 -> 10 bytes. Max 25 bytes allows 2 frames max.
	rb := NewRingBuffer(16, 25)
	rb.Push(Message{Type: "stdout", Data: "aaaa"})
	rb.Push(Message{Type: "stdout", Data: "bbbb"})
	rb.Push(Message{Type: "stdout", Data: "cccc"})

	snap := rb.Snapshot()
	if len(snap) != 2 {
		t.Fatalf("expected 2 frames under 25-byte cap, got %d", len(snap))
	}
	if snap[0].Data != "bbbb" || snap[1].Data != "cccc" {
		t.Fatalf("unexpected remaining frames: %+v", snap)
	}
	_, bytes := rb.Stats()
	if bytes > 25 {
		t.Fatalf("totalBytes %d exceeded maxBytes 25", bytes)
	}
}

func TestRingBufferOversizedAndDisabled(t *testing.T) {
	rb := NewRingBuffer(4, 10)
	rb.Push(Message{Type: "stdout", Data: "small"}) // 11 bytes > 10
	if count, _ := rb.Stats(); count != 0 {
		t.Fatalf("expected oversized frame to be skipped, got count=%d", count)
	}

	disabled := NewRingBuffer(0, 1024)
	disabled.Push(Message{Type: "stdout", Data: "hello"})
	if snap := disabled.Snapshot(); len(snap) != 0 {
		t.Fatalf("expected disabled ring buffer to stay empty, got %d frames", len(snap))
	}
}

func TestRingBufferConcurrentAccess(t *testing.T) {
	rb := NewRingBuffer(32, 4096)
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				rb.Push(Message{Type: "stdout", Data: fmt.Sprintf("g%d-%d", id, i)})
				_ = rb.Snapshot()
			}
		}(g)
	}
	wg.Wait()
	count, bytes := rb.Stats()
	if count > 32 || bytes > 4096 {
		t.Fatalf("bounds violated: count=%d bytes=%d", count, bytes)
	}
}
