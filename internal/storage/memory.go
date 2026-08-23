package storage

import (
	"context"
	"sort"
	"strconv"
	"sync"

	"config-center/pkg/types"
)

// memoryStore is the default Store implementation. It keeps bundles and their
// historical snapshots in maps guarded by a single RWMutex, with the
// composite key "appID/env" (and "appID/env#version" for snapshots). The
// manager layer is responsible for immutability invariants; the store is a
// dumb key-value holder.
type memoryStore struct {
	mu       sync.RWMutex
	current  map[string]*types.AppConfig // key: appID/env
	versions map[string]*types.AppConfig // key: appID/env#version
	history  []types.ConfigHistory
	rules    map[string][]types.ValidationRule // key: appID/env
	tokens   map[string]types.Token            // key: token
}

// NewMemory returns a Store backed entirely by in-memory maps. Callers pair
// it with disk persistence via the disk.go layer.
func NewMemory() Store {
	return &memoryStore{
		current:  make(map[string]*types.AppConfig),
		versions: make(map[string]*types.AppConfig),
		rules:    make(map[string][]types.ValidationRule),
		tokens:   make(map[string]types.Token),
	}
}

func bundleKey(appID, env string) string { return appID + "/" + env }

func versionKey(appID, env string, version int) string {
	return bundleKey(appID, env) + "#" + strconv.Itoa(version)
}

// cloneBundle returns a deep copy so callers cannot mutate store internals via
// the returned pointer. The configs map is copied; ConfigValue is a value type.
func cloneBundle(b *types.AppConfig) *types.AppConfig {
	if b == nil {
		return nil
	}
	cp := *b
	cp.Configs = make(map[string]types.ConfigValue, len(b.Configs))
	for k, v := range b.Configs {
		cp.Configs[k] = v
	}
	return &cp
}

// bundleVersions collects stored snapshots for a bundle sorted ascending.
func (m *memoryStore) bundleVersions(appID, env string) []*types.AppConfig {
	prefix := bundleKey(appID, env) + "#"
	var out []*types.AppConfig
	for k, b := range m.versions {
		if len(k) > len(prefix) && k[:len(prefix)] == prefix {
			out = append(out, b)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version < out[j].Version })
	return out
}

// latestUpdatedBy returns the operator of the most recently touched entry.
func latestUpdatedBy(b *types.AppConfig) string {
	var who string
	var latest int64
	for _, v := range b.Configs {
		if v.UpdatedAt.UnixNano() > latest {
			latest = v.UpdatedAt.UnixNano()
			who = v.UpdatedBy
		}
	}
	return who
}

// --- ReadStore ---

func (m *memoryStore) GetBundle(_ context.Context, appID, env string) (*types.AppConfig, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	b, ok := m.current[bundleKey(appID, env)]
	if !ok {
		return nil, ErrNotFound
	}
	return cloneBundle(b), nil
}

func (m *memoryStore) GetVersion(_ context.Context, appID, env string, version int) (*types.AppConfig, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	b, ok := m.versions[versionKey(appID, env, version)]
	if !ok {
		return nil, ErrNotFound
	}
	return cloneBundle(b), nil
}

func (m *memoryStore) ListVersions(_ context.Context, appID, env string) ([]types.VersionInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	bundles := m.bundleVersions(appID, env)
	out := make([]types.VersionInfo, 0, len(bundles))
	for _, b := range bundles {
		out = append(out, types.VersionInfo{
			Version:    b.Version,
			CreatedAt:  b.CreatedAt,
			UpdatedBy:  latestUpdatedBy(b),
			EntryCount: len(b.Configs),
		})
	}
	return out, nil
}

func (m *memoryStore) GetHistory(_ context.Context, appID, env string) ([]types.ConfigHistory, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]types.ConfigHistory, 0)
	for _, h := range m.history {
		if h.AppID == appID && h.Env == env {
			out = append(out, h)
		}
	}
	return out, nil
}

func (m *memoryStore) GetRules(_ context.Context, appID, env string) ([]types.ValidationRule, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return append([]types.ValidationRule(nil), m.rules[bundleKey(appID, env)]...), nil
}

func (m *memoryStore) ListTokens(_ context.Context) ([]types.Token, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]types.Token, 0, len(m.tokens))
	for _, t := range m.tokens {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

func (m *memoryStore) LookupToken(_ context.Context, token string) (types.Token, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	t, ok := m.tokens[token]
	if !ok || !t.Active {
		return types.Token{}, false
	}
	return t, true
}

func (m *memoryStore) GetToken(_ context.Context, token string) (types.Token, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	t, ok := m.tokens[token]
	if !ok {
		return types.Token{}, ErrNotFound
	}
	return t, nil
}

func (m *memoryStore) Snapshot(_ context.Context) (*Snapshot, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	snap := &Snapshot{
		Current:  make(map[string]*types.AppConfig, len(m.current)),
		Versions: make(map[string]*types.AppConfig, len(m.versions)),
		History:  append([]types.ConfigHistory(nil), m.history...),
		Rules:    make(map[string][]types.ValidationRule, len(m.rules)),
		Tokens:   make(map[string]types.Token, len(m.tokens)),
	}
	for k, b := range m.current {
		snap.Current[k] = cloneBundle(b)
	}
	for k, b := range m.versions {
		snap.Versions[k] = cloneBundle(b)
	}
	for k, r := range m.rules {
		snap.Rules[k] = append([]types.ValidationRule(nil), r...)
	}
	for k, t := range m.tokens {
		snap.Tokens[k] = t
	}
	return snap, nil
}

func (m *memoryStore) Stats(_ context.Context) Stats {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return Stats{
		Bundles:      len(m.current),
		Versions:     len(m.versions),
		HistoryItems: len(m.history),
		Rules:        len(m.rules),
		Tokens:       len(m.tokens),
	}
}

// --- WriteStore ---

func (m *memoryStore) SaveBundle(_ context.Context, bundle *types.AppConfig) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.current[bundleKey(bundle.AppID, bundle.Env)] = cloneBundle(bundle)
	return nil
}

func (m *memoryStore) SaveVersion(_ context.Context, bundle *types.AppConfig) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.versions[versionKey(bundle.AppID, bundle.Env, bundle.Version)] = cloneBundle(bundle)
	return nil
}

func (m *memoryStore) DeleteBundle(_ context.Context, appID, env string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	bk := bundleKey(appID, env)
	delete(m.current, bk)
	prefix := bk + "#"
	for k := range m.versions {
		if len(k) > len(prefix) && k[:len(prefix)] == prefix {
			delete(m.versions, k)
		}
	}
	m.history = filterHistory(m.history, appID, env)
	delete(m.rules, bk)
	return nil
}

// filterHistory returns history entries NOT matching the given app/env, used
// when a bundle is deleted to prune its trail.
func filterHistory(h []types.ConfigHistory, appID, env string) []types.ConfigHistory {
	out := make([]types.ConfigHistory, 0, len(h))
	for _, e := range h {
		if e.AppID != appID || e.Env != env {
			out = append(out, e)
		}
	}
	return out
}

func (m *memoryStore) AppendHistory(_ context.Context, h types.ConfigHistory) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.history = append(m.history, h)
	return nil
}

func (m *memoryStore) SetRules(_ context.Context, appID, env string, rules []types.ValidationRule) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(rules) == 0 {
		delete(m.rules, bundleKey(appID, env))
		return nil
	}
	unique := make([]types.ValidationRule, 0, len(rules))
	seen := make(map[string]struct{}, len(rules))
	for _, rule := range rules {
		if _, ok := seen[rule.Key]; ok {
			continue
		}
		seen[rule.Key] = struct{}{}
		unique = append(unique, rule)
	}
	m.rules[bundleKey(appID, env)] = unique
	return nil
}

func (m *memoryStore) UpsertToken(_ context.Context, t types.Token) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tokens[t.Token] = t
	return nil
}

func (m *memoryStore) DeleteToken(_ context.Context, token string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.tokens, token)
	return nil
}

func (m *memoryStore) Restore(_ context.Context, snap *Snapshot) error {
	if snap == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.current = make(map[string]*types.AppConfig, len(snap.Current))
	for k, b := range snap.Current {
		m.current[k] = cloneBundle(b)
	}
	m.versions = make(map[string]*types.AppConfig, len(snap.Versions))
	for k, b := range snap.Versions {
		m.versions[k] = cloneBundle(b)
	}
	m.history = append([]types.ConfigHistory(nil), snap.History...)
	m.rules = make(map[string][]types.ValidationRule, len(snap.Rules))
	for k, r := range snap.Rules {
		m.rules[k] = append([]types.ValidationRule(nil), r...)
	}
	m.tokens = make(map[string]types.Token, len(snap.Tokens))
	for k, t := range snap.Tokens {
		m.tokens[k] = t
	}
	return nil
}
