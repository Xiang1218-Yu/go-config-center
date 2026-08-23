package api

import (
	"net/http"

	"config-center/internal/notify"
)

// Router builds the configured http.ServeMux wrapped in the middleware chain.
// Public endpoints (health) skip authentication; all other endpoints run auth.
// Routes whose path carries {appId}/{env} additionally run requireScope; the
// POST /config route carries app/env in the body and is scope-checked inside
// the handler.
//
// net/http's ServeMux resolves static-before-param conflicts correctly (the
// reason httprouter, listed in the spec, was replaced — see README): routes
// like /all, /history, /versions, /rules at the same level as /{key} work.
func (h *Handlers) Router() http.Handler {
	mux := http.NewServeMux()

	// --- protected config routes (auth + path scope) ---
	mux.Handle("GET /api/v1/config/{appId}/{env}/{key}", h.protected(h.scoped(http.HandlerFunc(h.GetConfig))))
	mux.Handle("GET /api/v1/config/{appId}/{env}/all", h.protected(h.scoped(http.HandlerFunc(h.GetAllConfig))))
	mux.Handle("GET /api/v1/config/{appId}/{env}/history", h.protected(h.scoped(http.HandlerFunc(h.GetHistory))))
	mux.Handle("GET /api/v1/config/{appId}/{env}/versions", h.protected(h.scoped(http.HandlerFunc(h.GetVersions))))
	mux.Handle("GET /api/v1/config/{appId}/{env}/rules", h.protected(h.scoped(http.HandlerFunc(h.GetRules))))
	mux.Handle("GET /api/v1/config/{appId}/{env}", h.protected(h.scoped(http.HandlerFunc(h.GetEnvConfig))))

	mux.Handle("POST /api/v1/config", h.protected(http.HandlerFunc(h.UpsertConfig)))
	mux.Handle("DELETE /api/v1/config/{appId}/{env}", h.protected(h.scoped(http.HandlerFunc(h.DeleteBundleConfig))))
	mux.Handle("DELETE /api/v1/config/{appId}/{env}/{key}", h.protected(h.scoped(http.HandlerFunc(h.DeleteConfig))))
	mux.Handle("POST /api/v1/config/{appId}/{env}/publish", h.protected(h.scoped(http.HandlerFunc(h.PublishConfig))))
	mux.Handle("POST /api/v1/config/{appId}/{env}/rollback", h.protected(h.scoped(http.HandlerFunc(h.RollbackConfig))))
	mux.Handle("PUT /api/v1/config/{appId}/{env}/rules", h.protected(h.scoped(http.HandlerFunc(h.SetRules))))

	// Long-poll watch endpoint.
	mux.Handle("GET /api/v1/watch/{appId}/{env}", h.protected(h.scoped(notify.LongPollHandler(h.hub, h.longPoll))))

	// Token admin (admin-only enforced inside handlers).
	mux.Handle("GET /api/v1/tokens", h.protected(http.HandlerFunc(h.ListTokens)))
	mux.Handle("POST /api/v1/tokens", h.protected(http.HandlerFunc(h.CreateToken)))
	mux.Handle("DELETE /api/v1/tokens/{token}", h.protected(http.HandlerFunc(h.RevokeToken)))
	mux.Handle("POST /api/v1/tokens/{token}/{action}", h.protected(http.HandlerFunc(h.ToggleToken)))

	// System endpoints. Health is public; the rest are protected.
	mux.Handle("GET /api/v1/health", http.HandlerFunc(h.Health))
	mux.Handle("GET /api/v1/audit", h.protected(http.HandlerFunc(h.Audit)))
	mux.Handle("GET /api/v1/metrics", h.protected(http.HandlerFunc(h.Metrics)))
	mux.Handle("POST /api/v1/admin/save", h.protected(http.HandlerFunc(h.Save)))

	return h.chain(mux)
}

// chain composes the global middleware: panic recovery, request id, and the
// access-log/audit recorder. Auth is applied per-route via protected()/scoped()
// so the public health endpoint can bypass it.
func (h *Handlers) chain(inner http.Handler) http.Handler {
	return h.accessLog(requestID(recoverPanic(inner)))
}

// protected wraps a handler with authentication. Use for every non-public route.
func (h *Handlers) protected(inner http.Handler) http.Handler {
	return h.authenticate(inner)
}

// scoped adds a path-based scope check on top of an already-authenticated
// handler, for routes carrying {appId}/{env}.
func (h *Handlers) scoped(inner http.Handler) http.Handler {
	return requireScope(inner)
}
