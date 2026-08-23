// Package manager is the application core: it coordinates the storage, version,
// validation and notification subsystems to implement the config lifecycle
// (add/update/delete/publish/rollback/history). It is the only layer that
// mutates config state, keeping the store dumb and the API thin.
package manager

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"config-center/internal/storage"
	"config-center/internal/utils"
	"config-center/pkg/types"
)

// Notifier is the manager's view of the notify hub. Publish fans a change
// notification out to all long-polling subscribers for a bundle.
type Notifier interface {
	Publish(appID, env string, version int, changedKeys []string)
}

// Manager holds the store, validator and an optional notifier. All mutating
// operations take a single bundle lock (mu) so config edits serialize per
// process — the store's own lock still guards map access, but the manager lock
// makes read-modify-write of a bundle atomic.
type Manager struct {
	store     storage.Store
	validator *Validator
	notify    Notifier

	mu sync.Mutex // serializes bundle read-modify-write
}

// New returns a Manager backed by store. notifier may be nil (notifications
// disabled, e.g. in tests or the SDK).
func New(store storage.Store, validator *Validator, notifier Notifier) *Manager {
	return &Manager{
		store:     store,
		validator: validator,
		notify:    notifier,
	}
}

// well-known errors
var (
	ErrEmptyKey      = errors.New("config key must not be empty")
	ErrInvalidFormat = errors.New("unsupported config format")
	ErrValidation    = errors.New("config validation failed")
)

// validFormat reports whether f is one of the supported payload formats.
func validFormat(f string) bool {
	switch f {
	case types.FormatJSON, types.FormatYAML, types.FormatProperties, "":
		return true
	}
	return false
}

// Get returns the value of key in the currently published bundle, optionally at
// a specific version when version > 0.
func (m *Manager) Get(ctx context.Context, appID, env, key string, version int) (types.ConfigValue, error) {
	b, err := m.bundleForRead(ctx, appID, env, version)
	if err != nil {
		return types.ConfigValue{}, err
	}
	v, ok := b.Configs[key]
	if !ok {
		return types.ConfigValue{}, storage.ErrNotFound
	}
	return v, nil
}

// GetBatch returns the values for the requested keys in the currently
// published bundle (or a specific version). Missing keys are omitted from the
// result rather than erroring. The returned version is the bundle version the
// values belong to (current or the requested historical one).
func (m *Manager) GetBatch(ctx context.Context, appID, env string, keys []string, version int) (map[string]types.ConfigValue, int, error) {
	b, err := m.bundleForRead(ctx, appID, env, version)
	if err != nil {
		return nil, 0, err
	}
	out := make(map[string]types.ConfigValue, len(keys))
	for _, k := range keys {
		if v, ok := b.Configs[k]; ok {
			out[k] = v
		}
	}
	return out, b.Version, nil
}

// GetAll returns every entry in the currently published bundle (or a specific
// version) as a map keyed by config key.
func (m *Manager) GetAll(ctx context.Context, appID, env string, version int) (map[string]types.ConfigValue, int, error) {
	b, err := m.bundleForRead(ctx, appID, env, version)
	if err != nil {
		return nil, 0, err
	}
	return b.Configs, b.Version, nil
}

// bundleForRead resolves the bundle to read from, honoring an optional version.
func (m *Manager) bundleForRead(ctx context.Context, appID, env string, version int) (*types.AppConfig, error) {
	if version > 0 {
		return m.store.GetVersion(ctx, appID, env, version)
	}
	return m.store.GetBundle(ctx, appID, env)
}

// UpsertInput is the payload for Upsert.
type UpsertInput struct {
	AppID    string
	Env      string
	Key      string
	Value    string
	Format   string
	Operator string
}

// Upsert adds or updates a single config entry in the current draft bundle and
// records the change in history. It does NOT publish — the entry is live in the
// current bundle immediately, and publish snapshots a new version on demand.
func (m *Manager) Upsert(ctx context.Context, in UpsertInput) (types.ConfigValue, error) {
	if in.Key == "" {
		return types.ConfigValue{}, ErrEmptyKey
	}
	if !validFormat(in.Format) {
		return types.ConfigValue{}, fmt.Errorf("%w: %q", ErrInvalidFormat, in.Format)
	}
	if in.Format == "" {
		in.Format = types.FormatProperties
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	b, err := m.currentOrNew(ctx, in.AppID, in.Env)
	if err != nil {
		return types.ConfigValue{}, err
	}

	old, existed := b.Configs[in.Key]
	op := types.OpAdd
	if existed {
		op = types.OpUpdate
	}

	now := utils.Now()
	cv := types.ConfigValue{
		Key: in.Key, Value: in.Value, Format: in.Format,
		Version: b.Version, UpdatedAt: now, UpdatedBy: in.Operator,
	}
	b.Configs[in.Key] = cv
	b.UpdatedAt = now

	if err := m.store.SaveBundle(ctx, b); err != nil {
		return types.ConfigValue{}, err
	}

	oldVal := ""
	if existed {
		oldVal = old.Value
	}
	_ = m.store.AppendHistory(ctx, historyEntry(in.AppID, in.Env, b.Version, op, in.Key, oldVal, in.Value, in.Operator))
	if m.notify != nil {
		m.notify.Publish(in.AppID, in.Env, b.Version, []string{in.Key})
	}
	return cv, nil
}

// Delete removes a config entry from the current bundle. It is a no-op (returns
// ErrNotFound) when the key is absent.
func (m *Manager) Delete(ctx context.Context, appID, env, key, operator string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	b, err := m.store.GetBundle(ctx, appID, env)
	if err != nil {
		return err
	}
	old, existed := b.Configs[key]
	if !existed {
		return storage.ErrNotFound
	}
	delete(b.Configs, key)
	b.UpdatedAt = utils.Now()
	if err := m.store.SaveBundle(ctx, b); err != nil {
		return err
	}
	_ = m.store.AppendHistory(ctx, historyEntry(appID, env, b.Version, types.OpDelete, key, old.Value, "", operator))
	if m.notify != nil {
		m.notify.Publish(appID, env, b.Version, []string{key})
	}
	return nil
}

// Publish validates the current bundle against its rules, then snapshots it as
// a new immutable version and records a publish history entry. Returns the new
// version number. Validation failure returns ErrValidation with details.
func (m *Manager) Publish(ctx context.Context, appID, env, operator string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	b, err := m.store.GetBundle(ctx, appID, env)
	if err != nil {
		return 0, err
	}
	rules, _ := m.store.GetRules(ctx, appID, env)
	res := m.validator.Validate(rules, b)
	if !res.OK {
		return 0, fmt.Errorf("%w: %v", ErrValidation, res.Errors)
	}

	newVer := nextVersion(b.Version)
	// Snapshot the live bundle under the NEW version number. Saving it under
	// the prior version (b.Version) left /versions trailing the current read
	// by one, made reads-by-version miss the just-published version, and let a
	// later publish overwrite the slot of an earlier one — so a version read
	// could return the wrong snapshot. The snapshot, the live bundle, and the
	// history entry must all agree on newVer.
	snap := snapshotBundle(b, newVer, "")
	if err := m.store.SaveVersion(ctx, snap); err != nil {
		return 0, err
	}
	// Bump the live bundle's version and re-stamp every entry so single-key
	// reads (which surface entry.Version) agree with whole-bundle reads (which
	// surface bundle.Version).
	b.Version = newVer
	b.UpdatedAt = utils.Now()
	for k, v := range b.Configs {
		v.Version = newVer
		b.Configs[k] = v
	}
	if err := m.store.SaveBundle(ctx, b); err != nil {
		return 0, err
	}
	_ = m.store.AppendHistory(ctx, historyEntry(appID, env, newVer, types.OpPublish, "", "", fmt.Sprintf("version %d", newVer), operator))
	if m.notify != nil {
		m.notify.Publish(appID, env, newVer, allKeys(b.Configs))
	}
	return newVer, nil
}

// Rollback restores the current bundle to a prior published version. The
// restored state is itself saved as a new version (so rollback is auditable and
// never loses history). Returns the new version number.
func (m *Manager) Rollback(ctx context.Context, appID, env string, targetVersion int, operator string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	target, err := m.store.GetVersion(ctx, appID, env, targetVersion)
	if err != nil {
		return 0, err
	}
	current, _ := m.store.GetBundle(ctx, appID, env)

	// New version number is one past whatever the current bundle reports.
	baseVer := 0
	if current != nil {
		baseVer = current.Version
	}
	newVer := nextVersion(baseVer)
	restored := snapshotBundle(target, newVer, fmt.Sprintf("rollback to %d", targetVersion))
	if err := m.store.SaveVersion(ctx, restored); err != nil {
		return 0, err
	}
	if err := m.store.SaveBundle(ctx, restored); err != nil {
		return 0, err
	}

	// Record per-key diffs against the prior current state, then a rollback
	// summary entry.
	var prior map[string]types.ConfigValue
	if current != nil {
		prior = current.Configs
	}
	for _, h := range diffEntries(prior, restored.Configs, appID, env, newVer, operator) {
		_ = m.store.AppendHistory(ctx, h)
	}
	_ = m.store.AppendHistory(ctx, historyEntry(appID, env, newVer, types.OpRollback, "", fmt.Sprintf("v%d", baseVer), fmt.Sprintf("v%d (from %d)", newVer, targetVersion), operator))
	if m.notify != nil {
		m.notify.Publish(appID, env, newVer, allKeys(restored.Configs))
	}
	return newVer, nil
}

// History returns the change history for a bundle, oldest first.
func (m *Manager) History(ctx context.Context, appID, env string) ([]types.ConfigHistory, error) {
	return m.store.GetHistory(ctx, appID, env)
}

// Versions returns metadata for every published version of a bundle.
func (m *Manager) Versions(ctx context.Context, appID, env string) ([]types.VersionInfo, error) {
	return m.store.ListVersions(ctx, appID, env)
}

// SetRules replaces the validation rules for a bundle.
func (m *Manager) SetRules(ctx context.Context, appID, env string, rules []types.ValidationRule) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.store.SetRules(ctx, appID, env, rules)
}

// GetRules returns the validation rules for a bundle.
func (m *Manager) GetRules(ctx context.Context, appID, env string) ([]types.ValidationRule, error) {
	return m.store.GetRules(ctx, appID, env)
}

// DeleteBundle removes the bundle entirely: its current published version, all
// historical snapshots, its change history, and its validation rules. It is a
// no-op (returns nil) when the bundle never existed.
func (m *Manager) DeleteBundle(ctx context.Context, appID, env, operator string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.store.DeleteBundle(ctx, appID, env); err != nil {
		return err
	}
	if m.notify != nil {
		m.notify.Publish(appID, env, 0, nil)
	}
	return nil
}

// currentOrNew returns the live bundle, creating an empty one if absent. The
// returned pointer is the store's clone, safe to mutate before SaveBundle.
func (m *Manager) currentOrNew(ctx context.Context, appID, env string) (*types.AppConfig, error) {
	b, err := m.store.GetBundle(ctx, appID, env)
	if err == nil {
		return b, nil
	}
	if !storage.IsNotFound(err) {
		return nil, err
	}
	now := utils.Now()
	return &types.AppConfig{
		AppID: appID, Env: env, Version: 0,
		Configs:   make(map[string]types.ConfigValue),
		CreatedAt: now, UpdatedAt: now,
	}, nil
}

// allKeys returns the keys of a config map as a slice, for change notifications.
func allKeys(configs map[string]types.ConfigValue) []string {
	keys := make([]string, 0, len(configs))
	for k := range configs {
		keys = append(keys, k)
	}
	return keys
}
