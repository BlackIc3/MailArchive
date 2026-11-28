package jobs

import "sync"

// Event is published on the bus and streamed to the UI via SSE.
type Event struct {
	Type string    `json:"type"` // "job", "accounts", "settings"
	Job  *Snapshot `json:"job,omitempty"`
}

// Bus is a simple fan-out pub/sub. Slow subscribers drop events rather than
// blocking publishers; the UI re-fetches state on reconnect anyway.
type Bus struct {
	mu   sync.Mutex
	subs map[chan Event]struct{}
}

func NewBus() *Bus { return &Bus{subs: map[chan Event]struct{}{}} }

func (b *Bus) Subscribe() (<-chan Event, func()) {
	ch := make(chan Event, 64)
	b.mu.Lock()
	b.subs[ch] = struct{}{}
	b.mu.Unlock()
	return ch, func() {
		b.mu.Lock()
		if _, ok := b.subs[ch]; ok {
			delete(b.subs, ch)
			close(ch)
		}
		b.mu.Unlock()
	}
}

func (b *Bus) Publish(e Event) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for ch := range b.subs {
		select {
		case ch <- e:
		default:
		}
	}
}
