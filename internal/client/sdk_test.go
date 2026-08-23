package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"config-center/pkg/types"
)

// readCacheFile reads the raw on-disk cache file for a bundle; ok=false when it
// does not exist. Used to assert the watch loop evicted it on deletion.
func readCacheFile(t *testing.T, dir, appID, env string) (cacheFile, bool) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, appID+"_"+env+".json"))
	if err != nil {
		return cacheFile{}, false
	}
	var cf cacheFile
	if err := json.Unmarshal(data, &cf); err != nil {
		return cacheFile{}, false
	}
	return cf, true
}

// newTestClient builds a Client backed by a temp cache dir against a base URL.
func newTestClient(t *testing.T, baseURL string) (*Client, string) {
	t.Helper()
	dir := t.TempDir()
	c, err := New(Options{
		BaseURL:  baseURL,
		CacheDir: dir,
		CacheTTL: 5 * time.Minute,
	})
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	return c, dir
}

// fakeServer returns an httptest.Server whose handler dispatches on a path
// prefix map. The single-config GET returns the value when the key exists and
// 404 otherwise; /all returns the whole map or 404 when deleted. The watch
// endpoint streams queued responses so the deletion signal is deterministic.
type fakeState struct {
	mu       map[string]map[string]types.ConfigValue // appID/env -> key -> value
	deleted  map[string]bool                         // appID/env -> deleted
	watchRes []map[string]any                        // queued watch responses
}

func newFakeServer(t *testing.T) (*httptest.Server, *fakeState) {
	t.Helper()
	st := &fakeState{
		mu:      map[string]map[string]types.ConfigValue{},
		deleted: map[string]bool{},
	}
	key := func(appID, env string) string { return appID + "/" + env }

	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/watch/", func(w http.ResponseWriter, r *http.Request) {
		// Pop the next queued response; default to no-change.
		var body map[string]any
		if len(st.watchRes) > 0 {
			body, st.watchRes = st.watchRes[0], st.watchRes[1:]
		} else {
			body = map[string]any{"changed": false}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(body)
	})
	mux.HandleFunc("/api/v1/config/", func(w http.ResponseWriter, r *http.Request) {
		// Path: /api/v1/config/{appId}/{env}[/{key}]
		rest := strings.TrimPrefix(r.URL.Path, "/api/v1/config/")
		parts := strings.Split(rest, "/")
		if len(parts) < 2 {
			http.Error(w, "bad path", http.StatusBadRequest)
			return
		}
		appID, env := parts[0], parts[1]
		k := key(appID, env)
		if st.deleted[k] {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		m, ok := st.mu[k]
		if !ok {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		// /all or trailing absent -> whole bundle
		if len(parts) == 2 || (len(parts) == 3 && parts[2] == "all") {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"configs": m, "version": 1})
			return
		}
		// single key
		cv, ok := m[parts[2]]
		if !ok {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(cv)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, st
}

// TestWatchLoop_EvictsCacheOnDeletedSignal reproduces the bug: after the server
// reports a bundle deletion, the SDK must drop the cached bundle file instead
// of leaving pre-deletion values for callers.
func TestWatchLoop_EvictsCacheOnDeletedSignal(t *testing.T) {
	srv, st := newFakeServer(t)
	c, dir := newTestClient(t, srv.URL)

	st.mu["myapp/dev"] = map[string]types.ConfigValue{
		"db_host": {Key: "db_host", Value: "localhost", Format: "properties", Version: 1},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Prime the cache with a value the server still serves.
	if _, err := c.Get(ctx, "myapp", "dev", "db_host"); err != nil {
		t.Fatalf("prime get: %v", err)
	}
	if _, ok := readCacheFile(t, dir, "myapp", "dev"); !ok {
		t.Fatal("expected cache file after prime get")
	}

	// Queue a deletion signal the next watch poll will receive, then mark the
	// bundle gone on the server so the subsequent GetAll would 404 (the trap
	// the old code fell into: it called GetAll, got 404, and left stale cache).
	st.watchRes = append(st.watchRes, map[string]any{"changed": false, "deleted": true})
	st.deleted["myapp/dev"] = true

	go c.Watch(ctx, "myapp", "dev")

	// The watch loop should evict the cache file on the deleted signal.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := readCacheFile(t, dir, "myapp", "dev"); !ok {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, ok := readCacheFile(t, dir, "myapp", "dev"); ok {
		t.Fatal("cache file still present after deleted signal; stale values would be served")
	}

	cancel() // stop the watch loop

	// And a direct Get must now surface the deletion rather than the stale value.
	_, err := c.Get(context.Background(), "myapp", "dev", "db_host")
	if !IsNotFound(err) {
		t.Fatalf("expected ErrNotFound after deletion, got %v", err)
	}
}

// TestGet_NotFoundDoesNotServeStale asserts that a 404 from the server (bundle
// gone) is not masked by the stale-cache fallback. Forces a refetch by
// expiring the cache; a fresh cache hit returns immediately by design — the
// watch loop owns eviction on the deleted signal (see TestWatchLoop_*).
func TestGet_NotFoundDoesNotServeStale(t *testing.T) {
	srv, st := newFakeServer(t)
	c, _ := newTestClient(t, srv.URL)

	st.mu["myapp/dev"] = map[string]types.ConfigValue{
		"db_host": {Key: "db_host", Value: "localhost", Format: "properties", Version: 1},
	}

	ctx := context.Background()
	if _, err := c.Get(ctx, "myapp", "dev", "db_host"); err != nil {
		t.Fatalf("prime: %v", err)
	}

	// Expire the cached entry so Get refetches instead of returning the fresh
	// hit (fresh hits skip the server by design).
	c.cache.ttl = 0

	// Bundle deleted centrally.
	st.deleted["myapp/dev"] = true

	_, err := c.Get(ctx, "myapp", "dev", "db_host")
	if !IsNotFound(err) {
		t.Fatalf("expected IsNotFound, got %v", err)
	}
}

// TestGet_TransientErrorFallsBackToStale keeps the outage fallback intact: a
// network error (not 404) should still return the stale cached value.
func TestGet_TransientErrorFallsBackToStale(t *testing.T) {
	srv, st := newFakeServer(t)
	c, _ := newTestClient(t, srv.URL)

	st.mu["myapp/dev"] = map[string]types.ConfigValue{
		"db_host": {Key: "db_host", Value: "localhost", Format: "properties", Version: 1},
	}
	ctx := context.Background()
	if _, err := c.Get(ctx, "myapp", "dev", "db_host"); err != nil {
		t.Fatalf("prime: %v", err)
	}

	// Kill the server — fetch will fail with a transport error, not 404.
	srv.Close()
	// Short timeout so the test doesn't wait the default 10s per attempt.
	c.http.Timeout = 200 * time.Millisecond

	// Bypass the in-TTL cache to force a refetch that fails.
	c.cache.ttl = 0
	v, err := c.Get(ctx, "myapp", "dev", "db_host")
	if err != nil {
		t.Fatalf("expected stale fallback, got err=%v", err)
	}
	if v.Value != "localhost" {
		t.Fatalf("expected stale value localhost, got %q", v.Value)
	}
}

// TestPoll_DecodedDeleted confirms the watch poll maps {deleted:true} to the
// changeDeleted result the watch loop evicts on.
func TestPoll_DecodedDeleted(t *testing.T) {
	srv, st := newFakeServer(t)
	c, _ := newTestClient(t, srv.URL)
	st.watchRes = append(st.watchRes, map[string]any{"changed": false, "deleted": true})

	res, err := c.poll(context.Background(), "myapp", "dev")
	if err != nil {
		t.Fatalf("poll: %v", err)
	}
	if res != changeDeleted {
		t.Fatalf("expected changeDeleted, got %v", res)
	}
}

// TestIsNotFound covers the error classifier.
func TestIsNotFound(t *testing.T) {
	if !IsNotFound(ErrNotFound) {
		t.Fatal("ErrNotFound should be not-found")
	}
	if !IsNotFound(&statusError{code: http.StatusNotFound, path: "/x", body: "nope"}) {
		t.Fatal("404 statusError should be not-found")
	}
	if IsNotFound(&statusError{code: http.StatusInternalServerError, path: "/x", body: "boom"}) {
		t.Fatal("500 statusError should not be not-found")
	}
	if IsNotFound(errors.New("network down")) {
		t.Fatal("transport error should not be not-found")
	}
	if IsNotFound(nil) {
		t.Fatal("nil should not be not-found")
	}
	// wrapped statusError must unwrap
	wrapped := fmt.Errorf("wrap: %w", &statusError{code: http.StatusNotFound, path: "/x"})
	if !IsNotFound(wrapped) {
		t.Fatal("wrapped 404 should be not-found")
	}
}
