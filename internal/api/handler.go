package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"config-center/internal/auth"
	"config-center/internal/manager"
	"config-center/internal/notify"
	"config-center/internal/storage"
	"config-center/pkg/types"
)

// Handlers owns the API endpoint logic. It depends on the manager (config
// operations), the notify hub (long polling), the auth token manager (token
// admin endpoints), the audit log (audit endpoint), the metrics supplier, and
// the manual disk saver. It embeds mwDeps so the router can compose the
// middleware chain.
type Handlers struct {
	mwDeps
	mgr      *manager.Manager
	hub      *notify.Hub
	tokens   *auth.TokenManager
	audit    *auth.Audit
	disk     diskInfo
	metrics  metricsSupplier
	saver    manualSaver
	longPoll time.Duration
}

// diskInfo reports persistence status for the health endpoint.
type diskInfo interface {
	Path() string
}

// metricsSupplier provides runtime counters for the metrics endpoint.
type metricsSupplier interface {
	Stats(ctx context.Context) storage.Stats
	Subscribers() int
	Uptime() time.Duration
	QPS() float64
	MemBytes() uint64
}

// manualSaver is the disk flush interface for the admin save endpoint.
type manualSaver interface {
	Save(ctx context.Context) error
}

// Deps wires the handler dependencies.
type Deps struct {
	Manager  *manager.Manager
	Hub      *notify.Hub
	Tokens   *auth.TokenManager
	Audit    *auth.Audit
	Disk     diskInfo
	Metrics  metricsSupplier
	Saver    manualSaver
	LongPoll time.Duration
	Logger   *log.Logger
	AuthOn   bool
}

// NewHandlers builds the handler set from Deps.
func NewHandlers(d Deps) *Handlers {
	logger := d.Logger
	if logger == nil {
		logger = log.New(os.Stderr, "", log.LstdFlags)
	}
	return &Handlers{
		mwDeps: mwDeps{
			tokens: d.Tokens,
			audit:  d.Audit,
			log:    logger,
			enable: d.AuthOn,
		},
		mgr:      d.Manager,
		hub:      d.Hub,
		tokens:   d.Tokens,
		audit:    d.Audit,
		disk:     d.Disk,
		metrics:  d.Metrics,
		saver:    d.Saver,
		longPoll: d.LongPoll,
	}
}

// --- read handlers ---

// GetConfig handles GET /api/v1/config/{appId}/{env}/{key}.
func (h *Handlers) GetConfig(w http.ResponseWriter, r *http.Request) {
	appID := r.PathValue("appId")
	env := r.PathValue("env")
	key := r.PathValue("key")
	version := parseVersion(r.URL.Query().Get("version"))

	cv, err := h.mgr.Get(r.Context(), appID, env, key, version)
	if err != nil {
		handleStoreErr(w, err)
		return
	}
	// cv.Version already reflects the bundle version the entry belongs to
	// (current or the requested historical one). Do NOT overwrite it with the
	// request's ?version=, which is 0 for "current" and would misreport.
	if acceptYAML(r) && cv.Format == types.FormatYAML {
		writeText(w, http.StatusOK, cv.Value)
		return
	}
	writeJSON(w, http.StatusOK, cv)
}

// GetEnvConfig handles GET /api/v1/config/{appId}/{env}. It accepts an optional
// ?keys=k1,k2 to fetch a subset; absent, it returns the whole bundle.
func (h *Handlers) GetEnvConfig(w http.ResponseWriter, r *http.Request) {
	appID := r.PathValue("appId")
	env := r.PathValue("env")
	version := parseVersion(r.URL.Query().Get("version"))

	keysParam := r.URL.Query().Get("keys")
	if keysParam != "" {
		keys := splitCSV(keysParam)
		batch, ver, err := h.mgr.GetBatch(r.Context(), appID, env, keys, version)
		if err != nil {
			handleStoreErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"app_id": appID, "env": env, "version": ver,
			"configs": batch,
		})
		return
	}

	configs, ver, err := h.mgr.GetAll(r.Context(), appID, env, version)
	if err != nil {
		handleStoreErr(w, err)
		return
	}
	if acceptYAML(r) {
		out, err := toYAML(configs)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "yaml conversion: "+err.Error())
			return
		}
		writeText(w, http.StatusOK, out)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"app_id": appID, "env": env, "version": ver,
		"configs": configs,
	})
}

// GetAllConfig handles GET /api/v1/config/{appId}/{env}/all — same as the env
// endpoint but explicit, always returning the full bundle.
func (h *Handlers) GetAllConfig(w http.ResponseWriter, r *http.Request) {
	h.GetEnvConfig(w, r)
}

// GetHistory handles GET /api/v1/config/{appId}/{env}/history.
func (h *Handlers) GetHistory(w http.ResponseWriter, r *http.Request) {
	appID := r.PathValue("appId")
	env := r.PathValue("env")
	hist, err := h.mgr.History(r.Context(), appID, env)
	if err != nil {
		handleStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"app_id": appID, "env": env, "history": hist,
	})
}

// GetVersions handles GET /api/v1/config/{appId}/{env}/versions.
func (h *Handlers) GetVersions(w http.ResponseWriter, r *http.Request) {
	appID := r.PathValue("appId")
	env := r.PathValue("env")
	vers, err := h.mgr.Versions(r.Context(), appID, env)
	if err != nil {
		handleStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"app_id": appID, "env": env, "versions": vers,
	})
}

// --- write handlers ---

// upsertRequest is the body for POST /api/v1/config.
type upsertRequest struct {
	AppID  string `json:"app_id"`
	Env    string `json:"env"`
	Key    string `json:"key"`
	Value  string `json:"value"`
	Format string `json:"format"`
}

// UpsertConfig handles POST /api/v1/config (add or update a config entry).
func (h *Handlers) UpsertConfig(w http.ResponseWriter, r *http.Request) {
	var req upsertRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body: "+err.Error())
		return
	}
	if req.AppID == "" || req.Env == "" || req.Key == "" {
		writeError(w, http.StatusBadRequest, "app_id, env and key are required")
		return
	}
	subj := subjectFrom(r)
	if !subj.CanAccess(req.AppID, req.Env) {
		writeError(w, http.StatusForbidden, "token scope does not cover "+req.AppID+"/"+req.Env)
		return
	}
	cv, err := h.mgr.Upsert(r.Context(), manager.UpsertInput{
		AppID: req.AppID, Env: req.Env, Key: req.Key,
		Value: req.Value, Format: req.Format, Operator: operatorFrom(r),
	})
	if err != nil {
		handleManagerErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, cv)
}

// DeleteConfig handles DELETE /api/v1/config/{appId}/{env}/{key}.
func (h *Handlers) DeleteConfig(w http.ResponseWriter, r *http.Request) {
	appID := r.PathValue("appId")
	env := r.PathValue("env")
	key := r.PathValue("key")
	err := h.mgr.Delete(r.Context(), appID, env, key, operatorFrom(r))
	if err != nil {
		handleStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "key": key})
}

// DeleteBundleConfig handles DELETE /api/v1/config/{appId}/{env} — removes the
// whole bundle, its versions, history, and rules.
func (h *Handlers) DeleteBundleConfig(w http.ResponseWriter, r *http.Request) {
	appID := r.PathValue("appId")
	env := r.PathValue("env")
	if err := h.mgr.DeleteBundle(r.Context(), appID, env, operatorFrom(r)); err != nil {
		handleStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "app_id": appID, "env": env})
}

// PublishConfig handles POST /api/v1/config/{appId}/{env}/publish.
func (h *Handlers) PublishConfig(w http.ResponseWriter, r *http.Request) {
	appID := r.PathValue("appId")
	env := r.PathValue("env")
	ver, err := h.mgr.Publish(r.Context(), appID, env, operatorFrom(r))
	if err != nil {
		handleManagerErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"app_id": appID, "env": env, "version": ver})
}

// rollbackRequest is the body for POST /api/v1/config/{appId}/{env}/rollback.
type rollbackRequest struct {
	Version int `json:"version"`
}

// RollbackConfig handles POST /api/v1/config/{appId}/{env}/rollback.
func (h *Handlers) RollbackConfig(w http.ResponseWriter, r *http.Request) {
	appID := r.PathValue("appId")
	env := r.PathValue("env")
	var req rollbackRequest
	_ = decodeJSON(r, &req) // body optional; version may come from query
	if req.Version == 0 {
		req.Version = parseVersion(r.URL.Query().Get("version"))
	}
	if req.Version == 0 {
		writeError(w, http.StatusBadRequest, "target version required")
		return
	}
	ver, err := h.mgr.Rollback(r.Context(), appID, env, req.Version, operatorFrom(r))
	if err != nil {
		handleStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"app_id": appID, "env": env, "version": ver, "rolled_back_to": req.Version})
}

// rulesRequest is the body for PUT /api/v1/config/{appId}/{env}/rules.
type rulesRequest struct {
	Rules []types.ValidationRule `json:"rules"`
}

// SetRules handles PUT /api/v1/config/{appId}/{env}/rules.
func (h *Handlers) SetRules(w http.ResponseWriter, r *http.Request) {
	appID := r.PathValue("appId")
	env := r.PathValue("env")
	var req rulesRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body: "+err.Error())
		return
	}
	if err := h.mgr.SetRules(r.Context(), appID, env, req.Rules); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"app_id": appID, "env": env, "rules": len(req.Rules)})
}

// GetRules handles GET /api/v1/config/{appId}/{env}/rules.
func (h *Handlers) GetRules(w http.ResponseWriter, r *http.Request) {
	appID := r.PathValue("appId")
	env := r.PathValue("env")
	rules, err := h.mgr.GetRules(r.Context(), appID, env)
	if err != nil {
		handleStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"app_id": appID, "env": env, "rules": rules})
}

// --- token admin handlers ---

// createTokenRequest is the body for POST /api/v1/tokens.
type createTokenRequest struct {
	AppID       string   `json:"app_id"`
	Env         string   `json:"env"`
	Apps        []string `json:"apps"`
	Admin       bool     `json:"admin"`
	Description string   `json:"description"`
}

// CreateToken handles POST /api/v1/tokens (admin only).
func (h *Handlers) CreateToken(w http.ResponseWriter, r *http.Request) {
	subj := subjectFrom(r)
	if !subj.Admin {
		writeError(w, http.StatusForbidden, "admin token required")
		return
	}
	var req createTokenRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body: "+err.Error())
		return
	}
	t, err := h.tokens.Create(r.Context(), auth.CreateInput{
		AppID: req.AppID, Env: req.Env, Apps: req.Apps,
		Admin: req.Admin, Description: req.Description, Active: true,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, t)
}

// ListTokens handles GET /api/v1/tokens (admin only).
func (h *Handlers) ListTokens(w http.ResponseWriter, r *http.Request) {
	subj := subjectFrom(r)
	if !subj.Admin {
		writeError(w, http.StatusForbidden, "admin token required")
		return
	}
	ts, err := h.tokens.List(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, ts)
}

// RevokeToken handles DELETE /api/v1/tokens/{token} (admin only).
func (h *Handlers) RevokeToken(w http.ResponseWriter, r *http.Request) {
	subj := subjectFrom(r)
	if !subj.Admin {
		writeError(w, http.StatusForbidden, "admin token required")
		return
	}
	token := r.PathValue("token")
	if err := h.tokens.Revoke(r.Context(), token); err != nil {
		handleStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"revoked": true})
}

// ToggleToken handles POST /api/v1/tokens/{token}/{action} where action is
// activate or deactivate (admin only).
func (h *Handlers) ToggleToken(w http.ResponseWriter, r *http.Request) {
	subj := subjectFrom(r)
	if !subj.Admin {
		writeError(w, http.StatusForbidden, "admin token required")
		return
	}
	token := r.PathValue("token")
	action := r.PathValue("action")
	active := false
	switch action {
	case "activate":
		active = true
	case "deactivate":
		active = false
	default:
		writeError(w, http.StatusBadRequest, "action must be activate or deactivate")
		return
	}
	if err := h.tokens.SetActive(r.Context(), token, active); err != nil {
		handleStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"token": token, "active": active})
}

// --- system handlers ---

// Health handles GET /api/v1/health.
func (h *Handlers) Health(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok",
		"time":   time.Now().UTC().Format(time.RFC3339),
	})
}

// Metrics handles GET /api/v1/metrics.
func (h *Handlers) Metrics(w http.ResponseWriter, r *http.Request) {
	if h.metrics == nil {
		writeError(w, http.StatusServiceUnavailable, "metrics unavailable")
		return
	}
	stats := h.metrics.Stats(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"bundles":       stats.Bundles,
		"versions":      stats.Versions,
		"history_items": stats.HistoryItems,
		"rules":         stats.Rules,
		"tokens":        stats.Tokens,
		"subscribers":   h.metrics.Subscribers(),
		"uptime_sec":    int64(h.metrics.Uptime().Seconds()),
		"qps":           h.metrics.QPS(),
		"mem_bytes":     h.metrics.MemBytes(),
		"disk_path":     h.diskPath(),
	})
}

// diskPath returns the configured snapshot path or "" when persistence is off.
func (h *Handlers) diskPath() string {
	if h.disk == nil {
		return ""
	}
	return h.disk.Path()
}

// Audit handles GET /api/v1/audit (admin only).
func (h *Handlers) Audit(w http.ResponseWriter, r *http.Request) {
	subj := subjectFrom(r)
	if !subj.Admin {
		writeError(w, http.StatusForbidden, "admin token required")
		return
	}
	n := parseVersion(r.URL.Query().Get("n"))
	if n == 0 {
		n = 100
	}
	events := h.audit.Recent(n)
	writeJSON(w, http.StatusOK, map[string]any{"events": events, "count": h.audit.Count()})
}

// Save handles POST /api/v1/admin/save (admin only) — manual disk flush.
func (h *Handlers) Save(w http.ResponseWriter, r *http.Request) {
	subj := subjectFrom(r)
	if !subj.Admin {
		writeError(w, http.StatusForbidden, "admin token required")
		return
	}
	if h.saver == nil {
		writeError(w, http.StatusServiceUnavailable, "persistence unavailable")
		return
	}
	if err := h.saver.Save(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "save failed: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"saved": true})
}

// --- helpers ---

// handleStoreErr maps storage/manager errors to HTTP codes.
func handleStoreErr(w http.ResponseWriter, err error) {
	if storage.IsNotFound(err) {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeError(w, http.StatusInternalServerError, err.Error())
}

// handleManagerErr maps manager-level validation errors to 422.
func handleManagerErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, manager.ErrValidation):
		writeError(w, http.StatusUnprocessableEntity, err.Error())
	case errors.Is(err, manager.ErrEmptyKey), errors.Is(err, manager.ErrInvalidFormat):
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

// decodeJSON reads and decodes a JSON body into v. An empty body is tolerated
// (leaves v at its zero value) so optional-body endpoints work.
func decodeJSON(r *http.Request, v any) error {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20)) // 1MiB cap
	if err != nil {
		return err
	}
	if len(body) == 0 {
		return nil
	}
	return json.Unmarshal(body, v)
}

// parseVersion parses a ?version= integer; 0 means "current".
func parseVersion(s string) int {
	if s == "" {
		return 0
	}
	var n int
	_, _ = fmt.Sscanf(s, "%d", &n)
	return n
}

// splitCSV splits a comma-separated query value, trimming spaces and empties.
func splitCSV(s string) []string {
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// writeText sends a text/plain response.
func writeText(w http.ResponseWriter, code int, body string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(code)
	_, _ = w.Write([]byte(body))
}
