// Package storage owns the persistence layer: an in-memory store backed by a
// disk snapshot. store.go defines the abstract Store contract plus the
// ReadStore/WriteStore sub-interfaces consumed by different layers.
package storage

import (
	"context"
	"errors"

	"config-center/pkg/types"
)

// Store is the read/write contract the manager layer depends on. It is keyed
// by (AppID, Env); versioning within a bundle is the manager's concern, so
// Store deals in version snapshots only.
type Store interface {
	ReadStore
	WriteStore
}

// ReadStore is the read side. Split out so read-only consumers (the API read
// handlers, the client SDK) cannot accidentally mutate state.
type ReadStore interface {
	// GetBundle returns the currently published bundle for appId/env, or
	// (nil, ErrNotFound) when none exists.
	GetBundle(ctx context.Context, appID, env string) (*types.AppConfig, error)

	// GetVersion returns a historical snapshot by version, or
	// (nil, ErrNotFound) when that version does not exist.
	GetVersion(ctx context.Context, appID, env string, version int) (*types.AppConfig, error)

	// ListVersions returns metadata for every stored version of a bundle,
	// ordered by version ascending.
	ListVersions(ctx context.Context, appID, env string) ([]types.VersionInfo, error)

	// GetHistory returns the change history for a bundle, oldest first.
	GetHistory(ctx context.Context, appID, env string) ([]types.ConfigHistory, error)

	// GetRules returns the validation rules for a bundle, or nil.
	GetRules(ctx context.Context, appID, env string) ([]types.ValidationRule, error)

	// ListTokens returns all API tokens.
	ListTokens(ctx context.Context) ([]types.Token, error)

	// LookupToken returns the token record for a raw token string, or
	// (zero, false) when unknown or deactivated. Used for auth checks.
	LookupToken(ctx context.Context, token string) (types.Token, bool)

	// GetToken returns the token record regardless of active state, or
	// ErrNotFound. Used by token-admin mutations that must act on inactive
	// tokens (e.g. reactivation).
	GetToken(ctx context.Context, token string) (types.Token, error)

	// Snapshot returns the full store contents for disk persistence.
	Snapshot(ctx context.Context) (*Snapshot, error)

	// Stats reports counts for health/metrics endpoints.
	Stats(ctx context.Context) Stats
}

// WriteStore is the write side. Split out so the manager owns all mutations.
type WriteStore interface {
	// SaveBundle persists the given bundle, creating or replacing the current
	// published version. Version bumps and snapshot history are the caller's
	// responsibility before calling SaveBundle.
	SaveBundle(ctx context.Context, bundle *types.AppConfig) error

	// SaveVersion persists a historical snapshot for later rollback/lookup.
	SaveVersion(ctx context.Context, bundle *types.AppConfig) error

	// DeleteBundle removes the current published bundle and all its versions.
	DeleteBundle(ctx context.Context, appID, env string) error

	// AppendHistory records a change entry under the store lock.
	AppendHistory(ctx context.Context, h types.ConfigHistory) error

	// SetRules replaces the validation rules for a bundle.
	SetRules(ctx context.Context, appID, env string, rules []types.ValidationRule) error

	// UpsertToken creates or updates a token record.
	UpsertToken(ctx context.Context, t types.Token) error

	// DeleteToken removes a token.
	DeleteToken(ctx context.Context, token string) error

	// Restore replaces all in-memory data with a snapshot loaded from disk.
	Restore(ctx context.Context, snap *Snapshot) error
}

// Snapshot is the serializable image of the store: current bundles keyed by
// "appID/env", their historical snapshots keyed by "appID/env#version", the
// full audit trail, validation rules and tokens.
type Snapshot struct {
	Current  map[string]*types.AppConfig       `json:"current"`
	Versions map[string]*types.AppConfig       `json:"versions"`
	History  []types.ConfigHistory             `json:"history"`
	Rules    map[string][]types.ValidationRule `json:"rules"`
	Tokens   map[string]types.Token            `json:"tokens"`
}

// Stats reports store cardinalities for the health/metrics endpoints.
type Stats struct {
	Bundles      int `json:"bundles"`
	Versions     int `json:"versions"`
	HistoryItems int `json:"history_items"`
	Rules        int `json:"rules"`
	Tokens       int `json:"tokens"`
}

// ErrNotFound is the sentinel returned for missing bundles/versions/keys.
var ErrNotFound = errors.New("not found")

// IsNotFound reports whether err wraps or equals the store's not-found
// sentinel.
func IsNotFound(err error) bool { return errors.Is(err, ErrNotFound) }
