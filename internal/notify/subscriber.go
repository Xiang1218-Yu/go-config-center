// Package notify implements config-change push via long polling. Clients
// connect to GET /api/v1/watch/{appId}/{env} and the request blocks until a
// relevant change is published or the long-poll timeout elapses. The hub
// matches each subscriber against (appID, env) filters and delivers a compact
// change summary.
package notify

import (
	"context"
	"time"
)

// Change is the payload delivered to a long-poll subscriber when a matching
// change fires.
type Change struct {
	Changed     bool     `json:"changed"`
	AppID       string   `json:"app_id"`
	Env         string   `json:"env"`
	Version     int      `json:"version"`
	ChangedKeys []string `json:"changed_keys"`
	At          int64    `json:"at"` // unix nanoseconds
}

// Subscriber is one outstanding long-poll connection (or an internal listener).
// A subscriber blocks on ch until a Change is delivered, ctx is canceled, or
// the caller times out and removes it.
type Subscriber struct {
	appID string
	env   string
	ch    chan Change
}

// newSubscriber constructs a subscriber with a buffered channel sized 1 so a
// publish never blocks on a slow receiver.
func newSubscriber(appID, env string) *Subscriber {
	return &Subscriber{appID: appID, env: env, ch: make(chan Change, 1)}
}

// matches reports whether a published change for (appID, env) is relevant to
// this subscriber. An empty filter field means "all".
func (s *Subscriber) matches(appID, env string) bool {
	return (s.appID == "" || s.appID == appID) && (s.env == "" || s.env == env)
}

// deliver sends a change to the subscriber. It is non-blocking: if the buffer
// is full (a previous change was not consumed), the change is dropped rather
// than stalling the publisher. Returns whether the change was queued.
func (s *Subscriber) deliver(c Change) bool {
	select {
	case s.ch <- c:
		return true
	default:
		return false
	}
}

// Wait blocks until a change is delivered, ctx is canceled, or timeout elapses.
// It returns the change (if any) and a flag indicating whether one arrived.
func (s *Subscriber) Wait(ctx context.Context, timeout time.Duration) (Change, bool) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case c, ok := <-s.ch:
		return c, ok
	case <-ctx.Done():
		return Change{}, false
	case <-timer.C:
		return Change{}, false
	}
}

// done closes the subscriber's channel, signaling waiters that no more changes
// will arrive (e.g. on server shutdown).
func (s *Subscriber) done() {
	close(s.ch)
}
