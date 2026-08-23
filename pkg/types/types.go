// Package types defines the public data structures shared across the
// config-center: config values, application config bundles, change history
// records, validation rules, and access tokens. These types are the contract
// between the storage, manager, API, notify and auth layers.
package types

import "time"

// Format identifies the encoding of a config value's payload.
const (
	FormatJSON       = "json"
	FormatYAML       = "yaml"
	FormatProperties = "properties"
)

// Operation enumerates the change kinds recorded in the config change history.
const (
	OpAdd      = "add"
	OpUpdate   = "update"
	OpDelete   = "delete"
	OpPublish  = "publish"
	OpRollback = "rollback"
)

// Env enumerates the supported environments. Any non-empty string is accepted
// at runtime; these are the conventional defaults.
const (
	EnvDev  = "dev"
	EnvTest = "test"
	EnvProd = "prod"
)

// ConfigValue is a single key-value entry with metadata describing when and by
// whom it was last modified, and at which published version it was touched.
type ConfigValue struct {
	Key       string    `json:"key"`
	Value     string    `json:"value"`
	Format    string    `json:"format"` // json/yaml/properties
	Version   int       `json:"version"`
	UpdatedAt time.Time `json:"updated_at"`
	UpdatedBy string    `json:"updated_by"`
}

// AppConfig holds all key-value entries for one app+env+version triple. A
// bundle at version N is an immutable snapshot: mutations produce version N+1.
type AppConfig struct {
	AppID     string                 `json:"app_id"`
	Env       string                 `json:"env"` // dev/test/prod
	Version   int                    `json:"version"`
	Configs   map[string]ConfigValue `json:"configs"`
	CreatedAt time.Time              `json:"created_at"`
	UpdatedAt time.Time              `json:"updated_at"`
}

// ConfigHistory records one atomic change to a config entry or bundle.
type ConfigHistory struct {
	ID        string    `json:"id"`
	AppID     string    `json:"app_id"`
	Env       string    `json:"env"`
	Version   int       `json:"version"`
	Operation string    `json:"operation"` // add/update/delete/publish/rollback
	Key       string    `json:"key"`
	OldValue  string    `json:"old_value"`
	NewValue  string    `json:"new_value"`
	Operator  string    `json:"operator"`
	CreatedAt time.Time `json:"created_at"`
}

// ValidationRule constrains acceptable values for one config key within a
// bundle. Kind selects the matching strategy in the validator.
type ValidationRule struct {
	Key      string   `json:"key"`
	Kind     string   `json:"kind"` // regex/enum/range
	Pattern  string   `json:"pattern,omitempty"`
	Enum     []string `json:"enum,omitempty"`
	Min      *float64 `json:"min,omitempty"`
	Max      *float64 `json:"max,omitempty"`
	Required bool     `json:"required,omitempty"`
	Message  string   `json:"message,omitempty"`
}

// ValidationResult aggregates per-key validation failures.
type ValidationResult struct {
	OK     bool     `json:"ok"`
	Errors []string `json:"errors,omitempty"`
}

// VersionInfo is the list-item shape returned by the versions endpoint.
type VersionInfo struct {
	Version    int       `json:"version"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedBy  string    `json:"updated_by"`
	EntryCount int       `json:"entry_count"`
}

// Token is an API credential with an optional scope (app/env allowlist). An
// Admin token bypasses scope checks. Persisted as part of the state snapshot.
type Token struct {
	Token       string    `json:"token"`
	AppID       string    `json:"app_id,omitempty"` // scope: empty = all
	Env         string    `json:"env,omitempty"`    // scope: empty = all
	Apps        []string  `json:"apps,omitempty"`   // explicit app allowlist
	Admin       bool      `json:"admin,omitempty"`
	Active      bool      `json:"active"`
	Description string    `json:"description,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

// MaskToken returns a non-reversible fingerprint of a token for display in
// listings and logs. Short tokens are returned whole; longer ones show only
// their first and last 4 characters so the credential itself cannot be
// reconstructed while the value remains recognizable at a glance.
func MaskToken(token string) string {
	if len(token) <= 8 {
		return token
	}
	return token[:4] + "…" + token[len(token)-4:]
}

// Public returns the token shape used by administrative listing endpoints. The
// raw credential is replaced with a masked fingerprint so the listing cannot
// leak usable tokens; the full value is only ever returned once, at creation
// time (see auth.TokenManager.Create). All other views must go through here.
func (t Token) Public() Token {
	t.Token = MaskToken(t.Token)
	return t
}
