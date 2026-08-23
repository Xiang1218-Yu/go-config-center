package v6verify

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"config-center/internal/client"
	"config-center/internal/notify"
	"config-center/pkg/types"
)

func TestSDKCacheIsInvalidatedAfterBundleDeletion(t *testing.T) {
	hub := notify.NewHub()
	var deleted atomic.Bool
	mux := http.NewServeMux()
	mux.Handle("GET /api/v1/config/{appID}/{env}/all", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if deleted.Load() {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"app_id":  "demo",
			"env":     "prod",
			"version": 1,
			"configs": map[string]types.ConfigValue{
				"feature": {Key: "feature", Value: "old", Version: 1},
			},
		})
	}))
	mux.Handle("GET /api/v1/watch/{appID}/{env}", notify.LongPollHandler(hub, 2*time.Second))
	server := httptest.NewServer(mux)
	defer server.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sdk, err := client.New(client.Options{
		BaseURL:  server.URL,
		CacheDir: t.TempDir(),
		Timeout:  3 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sdk.Close()
	if _, err := sdk.GetAll(ctx, "demo", "prod"); err != nil {
		t.Fatal(err)
	}

	sdk.Watch(ctx, "demo", "prod")
	waitFor(t, 2*time.Second, func() bool { return hub.Count() == 1 })
	deleted.Store(true)
	hub.Publish("demo", "prod", 0, nil)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := sdk.Get(ctx, "demo", "prod", "feature"); err != nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("deleted bundle remained readable from the SDK cache")
}

func waitFor(t *testing.T, timeout time.Duration, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition was not met before timeout")
}
