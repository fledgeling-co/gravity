package shell

import (
	"fmt"
	"sync"
	"unicode/utf8"
)

// MaxCaptureBytes bounds the command output held in memory: per foreground
// run, and per unread window of a background job (SHELL-5). A command that
// writes more keeps its first and most recent bytes with an omission marker in
// between, so a runaway producer (e.g. `yes`) cannot exhaust Gravity's memory
// before the output is shaped.
const MaxCaptureBytes = 4 << 20

// captureBuffer is an io.Writer that retains at most limit bytes of what is
// written to it: the first limit/2 bytes and the most recent limit/2 bytes.
// Everything in between is counted and dropped. It is safe for concurrent use.
type captureBuffer struct {
	mu    sync.Mutex
	limit int
	head  []byte
	// tail accumulates bytes after head is full. Only its last tailCap bytes are
	// retained logically; it is compacted once it reaches 2*tailCap so trimming
	// stays amortised O(1) per written byte.
	tail  []byte
	total int64
}

func newCaptureBuffer(limit int) *captureBuffer {
	if limit < 2 {
		limit = MaxCaptureBytes
	}
	return &captureBuffer{limit: limit}
}

func (b *captureBuffer) headCap() int { return b.limit / 2 }
func (b *captureBuffer) tailCap() int { return b.limit - b.limit/2 }

// Write records p, never failing, so the producing command is never blocked or
// broken by the capture limit.
func (b *captureBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)
	b.total += int64(n)
	if room := b.headCap() - len(b.head); room > 0 {
		take := min(room, len(p))
		b.head = append(b.head, p[:take]...)
		p = p[take:]
	}
	if len(p) == 0 {
		return n, nil
	}
	tc := b.tailCap()
	if len(p) >= tc {
		b.tail = append(b.tail[:0], p[len(p)-tc:]...)
		return n, nil
	}
	b.tail = append(b.tail, p...)
	if len(b.tail) >= 2*tc {
		b.tail = append(b.tail[:0], b.tail[len(b.tail)-tc:]...)
	}
	return n, nil
}

// Len reports how many bytes have been written since the last Reset,
// including any that were dropped by the cap.
func (b *captureBuffer) Len() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.total
}

// String returns the retained output. When bytes were dropped, a marker naming
// how many replaces them between the retained head and tail.
func (b *captureBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	tail := b.tail
	if tc := b.tailCap(); len(tail) > tc {
		tail = tail[len(tail)-tc:]
	}
	dropped := b.total - int64(len(b.head)) - int64(len(tail))
	if dropped <= 0 {
		return string(b.head) + string(tail)
	}
	head := b.head
	// Cut on rune boundaries so the marker never splits a UTF-8 sequence.
	for k := len(head) - 1; k >= 0 && k >= len(head)-utf8.UTFMax; k-- {
		if utf8.RuneStart(head[k]) {
			if !utf8.FullRune(head[k:]) {
				dropped += int64(len(head) - k)
				head = head[:k]
			}
			break
		}
	}
	for i := 0; i < utf8.UTFMax && len(tail) > 0 && !utf8.RuneStart(tail[0]); i++ {
		tail = tail[1:]
		dropped++
	}
	return fmt.Sprintf("%s\n… %d bytes of output omitted (capture limit %d bytes) …\n%s", head, dropped, b.limit, tail)
}

// Reset discards all captured output, releasing its memory.
func (b *captureBuffer) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.head, b.tail, b.total = nil, nil, 0
}
