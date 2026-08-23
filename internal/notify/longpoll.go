package notify

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"time"
)

// LongPollHandler returns an http.HandlerFunc that implements the
// GET /api/v1/watch/{appId}/{env} endpoint. It subscribes to the hub, blocks up
// to timeout for a matching change, then responds with the change (or a
// "no change" sentinel). The timeout is configurable per server.
//
// If the client supplies ?since=<unix-nanos>, the handler returns immediately
// with any change newer than that timestamp; otherwise it long-polls.
func LongPollHandler(hub *Hub, timeout time.Duration) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		appID := r.PathValue("appId")
		env := r.PathValue("env")

		// since: if supplied, only wait for changes after this time. We still
		// subscribe first so no change between subscribe and the since-check is
		// lost; in practice the channel is empty until a publish fires.
		since := parseSince(r.URL.Query().Get("since"))

		sub, id := hub.Subscribe(appID, env)
		defer hub.Unsubscribe(id)

		ctx, cancel := context.WithTimeout(r.Context(), timeout)
		defer cancel()

		change, ok := sub.Wait(ctx, timeout)
		if ok && change.At > since {
			writeChange(w, change)
			return
		}
		// No matching change within the window: return a no-change response so
		// the client knows to reconnect immediately.
		writeNoChange(w)
	}
}

// parseSince parses a unix-nanoseconds timestamp; 0 means "no since".
func parseSince(s string) int64 {
	if s == "" {
		return 0
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// writeChange emits a change payload as JSON. The payload is the Change itself,
// whose Changed field Hub.Publish sets to true so the on-wire sentinel for "a
// change arrived" is distinct from the writeNoChange timeout response.
//
// We embed *Change rather than the value Change plus a sibling Changed field.
// An earlier version declared a sibling `Changed bool json:"changed"` field
// alongside the embedded Change: because Change also has a Changed field with
// the same JSON tag, encoding/json resolves the duplicate by nesting depth and
// the shallow sibling shadows Change.Changed on both marshal and unmarshal —
// so the sentinel serialized as false even when Publish set it true. A pointer
// embed has no sibling field, so Change.Changed is the sole "changed" key.
func writeChange(w http.ResponseWriter, c Change) {
	w.Header().Set("Content-Type", "application/json")
	payload := struct {
		*Change
	}{
		Change: &c,
	}
	_ = json.NewEncoder(w).Encode(payload)
}

// writeNoChange emits the no-change sentinel.
func writeNoChange(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"changed":false}`))
}
