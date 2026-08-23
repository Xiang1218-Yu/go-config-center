package notify

import (
	"sync"
	"sync/atomic"

	"config-center/internal/utils"
)

// Hub is the in-memory pub/sub registry. It tracks outstanding subscribers and
// fans published changes out to matching subscribers. It implements
// manager.Notifier via Publish.
//
// The hub is concurrency-safe. Subscribers are removed atomically on
// unsubscribe, so a publish never races a disconnect.
type Hub struct {
	mu   sync.RWMutex
	next uint64
	subs map[uint64]*Subscriber // keyed by subscriber id
}

// NewHub returns an empty Hub.
func NewHub() *Hub {
	return &Hub{subs: make(map[uint64]*Subscriber)}
}

// Subscribe registers a new subscriber for (appID, env) and returns it along
// with an id to pass to Unsubscribe. The caller owns the resulting subscriber's
// Wait lifecycle.
func (h *Hub) Subscribe(appID, env string) (*Subscriber, uint64) {
	id := atomic.AddUint64(&h.next, 1)
	s := newSubscriber(appID, env)
	h.mu.Lock()
	h.subs[id] = s
	h.mu.Unlock()
	return s, id
}

// Unsubscribe removes a subscriber by id. It is idempotent. The subscriber's
// channel is closed so any blocked Wait returns immediately.
func (h *Hub) Unsubscribe(id uint64) {
	var s *Subscriber
	h.mu.Lock()
	if current, ok := h.subs[id]; ok {
		delete(h.subs, id)
		s = current
	}
	h.mu.Unlock()
	if s != nil {
		s.done()
	}
}

// Publish fans a change out to every matching subscriber. Non-blocking: a
// subscriber whose buffer is full is skipped (it will pick up the next change
// on its current long-poll cycle). At is stamped at publish time so clients
// can filter with ?since.
func (h *Hub) Publish(appID, env string, version int, changedKeys []string) {
	c := Change{
		AppID: appID, Env: env, Version: version,
		ChangedKeys: changedKeys, At: utils.Now().UnixNano(),
	}
	var targets []*Subscriber
	h.mu.RLock()
	for _, s := range h.subs {
		if s.matches(appID, env) {
			targets = append(targets, s)
		}
	}
	h.mu.RUnlock()
	for _, s := range targets {
		s.deliver(c)
	}
}

// Count returns the number of outstanding subscribers, for health/metrics.
func (h *Hub) Count() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.subs)
}

// CloseAll terminates every subscriber (e.g. on shutdown). Idempotent.
func (h *Hub) CloseAll() {
	h.mu.Lock()
	for _, s := range h.subs {
		s.done()
	}
	h.subs = make(map[uint64]*Subscriber)
	h.mu.Unlock()
}
