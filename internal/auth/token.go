// Package auth implements API token authentication, per-app/env scope
// enforcement, and an access audit log. token.go owns credentials and scope;
// audit.go owns the append-only access trail.
package auth

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"config-center/internal/storage"
	"config-center/internal/utils"
	"config-center/pkg/types"
)

// TokenManager owns the lifecycle of API tokens. It reads/writes them through
// the storage layer so tokens persist across restarts alongside config state.
type TokenManager struct {
	store storage.Store
}

// NewTokenManager returns a TokenManager backed by store.
func NewTokenManager(store storage.Store) *TokenManager {
	return &TokenManager{store: store}
}

// well-known errors
var (
	ErrNoToken      = errors.New("missing bearer token")
	ErrInvalidToken = errors.New("invalid or inactive token")
)

// Subject is the authenticated caller derived from a request token. It is the
// single value passed through middleware into handlers and the audit logger.
type Subject struct {
	Token       string
	AppID       string // scope: empty = all
	Env         string // empty = all
	Apps        []string
	Admin       bool
	Description string
}

// FromRequest extracts the bearer token from the Authorization header. It does
// not validate the token — Authenticate does.
func FromRequest(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if h == "" {
		return ""
	}
	const prefix = "Bearer "
	if !strings.HasPrefix(h, prefix) {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(h, prefix))
}

// Authenticate validates a raw token string and returns the Subject, or an
// error wrapping ErrInvalidToken/ErrNoToken.
func (tm *TokenManager) Authenticate(ctx context.Context, token string) (Subject, error) {
	if token == "" {
		return Subject{}, ErrNoToken
	}
	t, ok := tm.store.LookupToken(ctx, token)
	if !ok {
		return Subject{}, ErrInvalidToken
	}
	return Subject{
		Token: t.Token, AppID: t.AppID, Env: t.Env, Apps: t.Apps,
		Admin: t.Admin, Description: t.Description,
	}, nil
}

// CanAccess reports whether a subject may read or write the (appID, env)
// bundle. Admins pass everything; otherwise the token's scope must include
// the requested app+env, or its explicit app allowlist must contain appID.
func (s Subject) CanAccess(appID, env string) bool {
	if s.Admin {
		return true
	}
	if s.AppID != "" && s.AppID != appID {
		return false
	}
	if s.Env != "" && s.Env != env {
		return false
	}
	if len(s.Apps) > 0 {
		found := false
		for _, a := range s.Apps {
			if a == appID {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// CreateInput is the payload for Create.
type CreateInput struct {
	AppID       string
	Env         string
	Apps        []string
	Admin       bool
	Description string
	Active      bool
}

// Create mints a new random token with the given scope and persists it. The
// returned Token.Token is the only chance to see the raw credential; later
// lookups are by exact match against the stored value.
func (tm *TokenManager) Create(ctx context.Context, in CreateInput) (types.Token, error) {
	t := types.Token{
		Token:       utils.NewToken(),
		AppID:       in.AppID,
		Env:         in.Env,
		Apps:        in.Apps,
		Admin:       in.Admin,
		Active:      in.Active,
		Description: in.Description,
		CreatedAt:   utils.Now(),
	}
	if err := tm.store.UpsertToken(ctx, t); err != nil {
		return types.Token{}, err
	}
	return t, nil
}

// List returns every persisted token.
func (tm *TokenManager) List(ctx context.Context) ([]types.Token, error) {
	tokens, err := tm.store.ListTokens(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]types.Token, 0, len(tokens))
	for _, token := range tokens {
		out = append(out, token.Public())
	}
	return out, nil
}

// SetActive toggles a token's active flag without changing its value. A
// deactivated token is invisible to LookupToken, so this uses GetToken (which
// ignores active state) to allow reactivation.
func (tm *TokenManager) SetActive(ctx context.Context, token string, active bool) error {
	t, err := tm.store.GetToken(ctx, token)
	if err != nil {
		return err
	}
	t.Active = active
	return tm.store.UpsertToken(ctx, t)
}

// Revoke permanently deletes a token.
func (tm *TokenManager) Revoke(ctx context.Context, token string) error {
	return tm.store.DeleteToken(ctx, token)
}

// EnsureBootstrapAdmin creates a single admin token with the given value if no
// tokens exist yet. It returns the token and whether it was newly created. Used
// at first boot so the operator has a credential to mint scoped tokens with.
func (tm *TokenManager) EnsureBootstrapAdmin(ctx context.Context, token string) (types.Token, bool, error) {
	existing, err := tm.store.ListTokens(ctx)
	if err != nil {
		return types.Token{}, false, err
	}
	if len(existing) > 0 {
		// already have tokens; don't clobber
		for _, t := range existing {
			if t.Admin {
				return t, false, nil
			}
		}
	}
	if token == "" {
		token = utils.NewToken()
	}
	t := types.Token{
		Token: token, Admin: true, Active: true,
		Description: "bootstrap admin",
		CreatedAt:   utils.Now(),
	}
	if err := tm.store.UpsertToken(ctx, t); err != nil {
		return types.Token{}, false, err
	}
	return t, true, nil
}
