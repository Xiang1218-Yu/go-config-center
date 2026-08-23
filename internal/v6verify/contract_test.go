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

func TestSDKWatchRefreshesCacheAfterPublish(t *testing.T) {
	hub := notify.NewHub()
	var value atomic.Value
	value.Store("old")

	mux := http.NewServeMux()
	mux.Handle("GET /api/v1/config/{appID}/{env}/all", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"app_id":  "demo",
			"env":     "prod",
			"version": 2,
			"configs": map[string]types.ConfigValue{
				"feature": {Key: "feature", Value: value.Load().(string), Version: 2},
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

	value.Store("new")
	hub.Publish("demo", "prod", 2, []string{"feature"})

	waitFor(t, 2*time.Second, func() bool {
		got, err := sdk.Get(ctx, "demo", "prod", "feature")
		return err == nil && got.Value == "new"
	})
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
