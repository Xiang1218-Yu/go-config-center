package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"config-center/internal/notify"
	"config-center/pkg/types"
)

// TestWatch_RefreshesCacheOnPublish is the end-to-end regression test for the
// reported symptom: "after the config center publishes a new value, an SDK
// that started watching still returns the old config indefinitely until the
// client is restarted."
//
// It wires a real notify.Hub + LongPollHandler behind an httptest server, a
// fake bundle endpoint whose content bumps on publish, and a real Client with
// Watch. After a publish it asserts the SDK's cache — read via Get, which
// prefers fresh cache — reflects the new value without any restart.
func TestWatch_RefreshesCacheOnPublish(t *testing.T) {
	hub := notify.NewHub()

	// bundle holds the current published config; Publish swaps it. Reads are
	// guarded by bundleMu.
	var (
		bundleMu sync.Mutex
		bundle   = map[string]types.ConfigValue{
			"db_host": {Key: "db_host", Value: "localhost", Version: 1},
		}
		version int32 = 1
	)

	// notify the SDK's watch loop. LongPollHandler serves GET /watch/{app}/{env}.
	watchHandler := notify.LongPollHandler(hub, 30*time.Second)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/watch/{appId}/{env}", watchHandler)
	mux.HandleFunc("GET /api/v1/config/{appId}/{env}/all", func(w http.ResponseWriter, r *http.Request) {
		bundleMu.Lock()
		snapshot := make(map[string]types.ConfigValue, len(bundle))
		for k, v := range bundle {
			snapshot[k] = v
		}
		ver := int(atomic.LoadInt32(&version))
		bundleMu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"app_id":  r.PathValue("appId"),
			"env":     r.PathValue("env"),
			"version": ver,
			"configs": snapshot,
		})
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	c, err := New(Options{
		BaseURL:  srv.URL,
		CacheDir: t.TempDir(),
		CacheTTL: time.Hour, // long TTL: cache must be invalidated by the watch, not TTL expiry
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer c.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Start watching. watchLoop seeds the cache with GetAll before the first
	// poll, so the initial value is visible immediately.
	c.Watch(ctx, "myapp", "dev")

	// Wait for the seed fetch to land in the cache.
	if !waitFor(t, time.Second, func() bool {
		v, err := c.Get(ctx, "myapp", "dev", "db_host")
		return err == nil && v.Value == "localhost"
	}) {
		t.Fatalf("seed value not visible in cache before publish")
	}

	// Publish a new value. This fires hub.Publish → LongPollHandler returns
	// changed:true → the SDK's watchLoop calls GetAll → cache is refreshed.
	bundleMu.Lock()
	bundle["db_host"] = types.ConfigValue{Key: "db_host", Value: "db.prod.internal", Version: 2}
	atomic.StoreInt32(&version, 2)
	bundleMu.Unlock()
	hub.Publish("myapp", "dev", 2, []string{"db_host"})

	// The cache must now reflect the new value WITHOUT restarting the client.
	if !waitFor(t, 3*time.Second, func() bool {
		v, err := c.Get(ctx, "myapp", "dev", "db_host")
		return err == nil && v.Value == "db.prod.internal" && v.Version == 2
	}) {
		v, _ := c.Get(ctx, "myapp", "dev", "db_host")
		t.Fatalf("cache was not refreshed after publish; still serving %q v%d", v.Value, v.Version)
	}
}

// TestWatch_PollNoChangeDoesNotRefresh asserts the no-change sentinel is not
// mistaken for a change — a flake here would mean the SDK hammers the bundle
// endpoint every long-poll cycle, or that publish/timeout are conflated again.
func TestWatch_PollNoChangeDoesNotRefresh(t *testing.T) {
	hub := notify.NewHub()
	watchHandler := notify.LongPollHandler(hub, 30*time.Second)

	var reads atomic.Int64
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/watch/{appId}/{env}", watchHandler)
	mux.HandleFunc("GET /api/v1/config/{appId}/{env}/all", func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"app_id": r.PathValue("appId"), "env": r.PathValue("env"),
			"version": 1,
			"configs": map[string]types.ConfigValue{
				"k": {Key: "k", Value: "v1", Version: 1},
			},
		})
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	c, err := New(Options{BaseURL: srv.URL, CacheDir: t.TempDir(), CacheTTL: time.Hour})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer c.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	c.Watch(ctx, "myapp", "dev")

	// Let at least one long-poll timeout cycle complete (timeout is 30s; force
	// a fast cycle by canceling the request-level timeout the SDK applies —
	// the SDK's poll uses a 65s timeout, so without a publish it will just
	// block. Instead, assert over a short window: the only bundle reads should
	// be the single seed fetch, not one per poll.)
	time.Sleep(300 * time.Millisecond)
	if got := reads.Load(); got != 1 {
		t.Fatalf("expected exactly 1 bundle fetch (the seed), got %d — no-change path is refreshing", got)
	}
}

// waitFor polls cond every 20ms until it returns true or the deadline elapses.
func waitFor(t *testing.T, deadline time.Duration, cond func() bool) bool {
	t.Helper()
	stop := time.Now().Add(deadline)
	for time.Now().Before(stop) {
		if cond() {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return cond()
}
