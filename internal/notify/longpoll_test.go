package notify

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// decodeBody mirrors the SDK's poll() decoder: it reads only the fields a real
// client relies on to decide whether to refresh.
func decodeBody(t *testing.T, body []byte) (changed bool, version int) {
	t.Helper()
	var v struct {
		Changed bool `json:"changed"`
		Version int  `json:"version"`
	}
	if err := json.Unmarshal(body, &v); err != nil {
		t.Fatalf("decode body %q: %v", body, err)
	}
	return v.Changed, v.Version
}

// TestLongPoll_PublishReportsChanged is the regression test for the original
// bug: Hub.Publish built a Change whose Changed field was its zero value
// (false), and writeChange's anonymous struct redeclared a sibling Changed
// field that shadowed Change.Changed on marshal. Together the on-wire
// response for a real publish was indistinguishable from the no-change
// timeout sentinel — so subscribers never refreshed.
//
// A publish must produce {"changed":true,...,"version":N,...}, and the
// no-change timeout must produce {"changed":false}. A subscriber decoding
// only {"changed","version"} must be able to tell them apart.
func TestLongPoll_PublishReportsChanged(t *testing.T) {
	hub := NewHub()

	// Stand up the long-poll handler. A short timeout keeps the no-change
	// case fast without a real long wait.
	h := LongPollHandler(hub, 50*time.Millisecond)

	srv := httptest.NewServer(h)
	defer srv.Close()

	// Subscriber A: subscribe, then publish, then expect the change.
	subA, idA := hub.Subscribe("myapp", "dev")
	defer hub.Unsubscribe(idA)

	// Publish from another goroutine after the long-poll is in flight. The
	// subscriber's buffer is size 1, so delivery does not need the poll to be
	// blocked yet — but waiting a beat avoids the publish racing ahead of the
	// request.
	published := make(chan struct{})
	go func() {
		time.Sleep(10 * time.Millisecond)
		hub.Publish("myapp", "dev", 3, []string{"db_host"})
		close(published)
	}()

	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("long-poll request: %v", err)
	}
	defer resp.Body.Close()

	// Drain the subscriber we consumed from so the channel state is clean for
	// assertions below; the handler already did via Wait.
	_ = subA

	body := make([]byte, 4096)
	n, _ := resp.Body.Read(body)
	changed, version := decodeBody(t, body[:n])

	if !changed {
		t.Fatalf("publish response did not report changed=true; got body=%q (changed=%v version=%d)",
			body[:n], changed, version)
	}
	if version != 3 {
		t.Fatalf("publish response version: want 3, got %d (body=%q)", version, body[:n])
	}

	<-published
}

// TestLongPoll_NoChangeReportsFalse confirms the timeout path stays
// {"changed":false} so a publish and a timeout remain distinguishable.
func TestLongPoll_NoChangeReportsFalse(t *testing.T) {
	hub := NewHub()
	h := LongPollHandler(hub, 20*time.Millisecond)
	srv := httptest.NewServer(h)
	defer srv.Close()

	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("long-poll request: %v", err)
	}
	defer resp.Body.Close()

	body := make([]byte, 4096)
	n, _ := resp.Body.Read(body)
	changed, version := decodeBody(t, body[:n])
	if changed {
		t.Fatalf("no-change timeout reported changed=true (want false); body=%q", body[:n])
	}
	if version != 0 {
		t.Fatalf("no-change timeout reported version=%d (want 0); body=%q", version, body[:n])
	}
}

// TestLongPoll_DeleteBundleTriggersRefresh locks in the fix for the
// version-0 publish that a bundle deletion emits: the response still carries
// changed=true even though version is 0, so an SDK gating refresh on
// "version>0" would wrongly drop it. (The client test asserts the SDK side;
// here we assert the wire side.)
func TestLongPoll_DeleteBundleTriggersRefresh(t *testing.T) {
	hub := NewHub()
	h := LongPollHandler(hub, 50*time.Millisecond)
	srv := httptest.NewServer(h)
	defer srv.Close()

	_, id := hub.Subscribe("myapp", "dev")
	defer hub.Unsubscribe(id)

	go func() {
		time.Sleep(10 * time.Millisecond)
		hub.Publish("myapp", "dev", 0, nil) // delete-bundle notification
	}()

	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("long-poll request: %v", err)
	}
	defer resp.Body.Close()
	body := make([]byte, 4096)
	n, _ := resp.Body.Read(body)
	changed, version := decodeBody(t, body[:n])
	if !changed {
		t.Fatalf("delete-bundle notification did not report changed=true; body=%q (version=%d)", body[:n], version)
	}
}

// TestHub_PublishNonBlockingSkipsFullBuffer documents the intended
// non-blocking delivery: a second publish while the subscriber has not
// consumed the first is dropped, not delivered. The subscriber catches the
// next cycle. This is by design (see Subscriber.deliver) and unaffected by
// the sentinel fix, but it guards against a regression to a blocking
// deliver that could stall the publisher.
func TestHub_PublishNonBlockingSkipsFullBuffer(t *testing.T) {
	hub := NewHub()
	_, id := hub.Subscribe("myapp", "dev")
	defer hub.Unsubscribe(id)

	// First deliver fills the size-1 buffer.
	if !hub.subs[id].deliver(Change{Changed: true, Version: 1}) {
		t.Fatal("first deliver should succeed on an empty buffer")
	}
	// Second deliver is dropped (buffer full), not blocked.
	if hub.subs[id].deliver(Change{Changed: true, Version: 2}) {
		t.Fatal("second deliver should be dropped when buffer is full")
	}
}

// TestHub_PublishSetsChangedTrue asserts the Change delivered to a subscriber
// carries Changed=true — the field Hub.Publish is responsible for. This is
// the server-side half of the bug: the zero value meant even a correct
// writeChange would marshal changed:false.
func TestHub_PublishSetsChangedTrue(t *testing.T) {
	hub := NewHub()
	sub, id := hub.Subscribe("myapp", "dev")
	defer hub.Unsubscribe(id)

	hub.Publish("myapp", "dev", 2, []string{"k"})

	select {
	case c := <-sub.ch:
		if !c.Changed {
			t.Fatalf("delivered Change.Changed = false; want true (the publish sentinel)")
		}
		if c.Version != 2 {
			t.Fatalf("delivered Change.Version = %d; want 2", c.Version)
		}
	case <-time.After(time.Second):
		t.Fatal("subscriber did not receive the published change")
	}
}
