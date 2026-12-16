package relay

import "sync"

type ringEntry struct {
	msg   Message
	bytes int
}

// RingBuffer stores a mutex-guarded circular window of encrypted stdout/stderr frames
// bounded by both maximum frame count and maximum total byte budget.
type RingBuffer struct {
	mu         sync.Mutex
	maxFrames  int
	maxBytes   int
	frames     []ringEntry
	head       int
	count      int
	totalBytes int
}

// NewRingBuffer creates a bounded circular buffer. Setting maxFrames <= 0 or maxBytes <= 0 disables buffering.
func NewRingBuffer(maxFrames, maxBytes int) *RingBuffer {
	if maxFrames <= 0 || maxBytes <= 0 {
		return &RingBuffer{}
	}
	return &RingBuffer{
		maxFrames: maxFrames,
		maxBytes:  maxBytes,
		frames:    make([]ringEntry, maxFrames),
	}
}

func frameByteSize(msg Message) int {
	return len(msg.Type) + len(msg.Data)
}

// Push appends msg, evicting the oldest entries as needed to stay within maxFrames and maxBytes.
func (rb *RingBuffer) Push(msg Message) {
	if rb == nil || rb.maxFrames <= 0 || rb.maxBytes <= 0 {
		return
	}
	size := frameByteSize(msg)
	if size > rb.maxBytes {
		return
	}

	rb.mu.Lock()
	defer rb.mu.Unlock()

	if rb.count == rb.maxFrames {
		rb.evictOldestLocked()
	}
	for rb.count > 0 && rb.totalBytes+size > rb.maxBytes {
		rb.evictOldestLocked()
	}

	tail := (rb.head + rb.count) % rb.maxFrames
	rb.frames[tail] = ringEntry{msg: msg, bytes: size}
	rb.count++
	rb.totalBytes += size
}

func (rb *RingBuffer) evictOldestLocked() {
	rb.totalBytes -= rb.frames[rb.head].bytes
	rb.frames[rb.head] = ringEntry{}
	rb.head = (rb.head + 1) % rb.maxFrames
	rb.count--
}

// Snapshot returns a chronological copy of currently buffered frames.
func (rb *RingBuffer) Snapshot() []Message {
	if rb == nil || rb.maxFrames <= 0 {
		return nil
	}
	rb.mu.Lock()
	defer rb.mu.Unlock()

	if rb.count == 0 {
		return nil
	}
	out := make([]Message, rb.count)
	for i := 0; i < rb.count; i++ {
		out[i] = rb.frames[(rb.head+i)%rb.maxFrames].msg
	}
	return out
}

// Stats returns the current frame count and byte usage stored in the buffer.
func (rb *RingBuffer) Stats() (int, int) {
	if rb == nil {
		return 0, 0
	}
	rb.mu.Lock()
	defer rb.mu.Unlock()
	return rb.count, rb.totalBytes
}
