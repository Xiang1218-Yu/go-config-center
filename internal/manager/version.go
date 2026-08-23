package manager

import (
	"config-center/internal/utils"
	"config-center/pkg/types"
)

// nextVersion returns version+1, treating 0 (unpublished) as the base so the
// first publish yields version 1.
func nextVersion(version int) int {
	if version < 0 {
		return 1
	}
	return version + 1
}

// snapshotBundle clones a bundle, stamps it with the given version and a fresh
// creation time, and returns the copy. It is the immutable snapshot stored as a
// historical version on publish/rollback.
func snapshotBundle(b *types.AppConfig, version int, note string) *types.AppConfig {
	cp := *b
	cp.Version = version
	cp.Configs = make(map[string]types.ConfigValue, len(b.Configs))
	now := utils.Now()
	for k, v := range b.Configs {
		v.Version = b.Version
		cp.Configs[k] = v
	}
	cp.CreatedAt = now
	cp.UpdatedAt = now
	return &cp
}

// diffEntries compares old vs new configs and produces the set of per-key
// history records describing add/update/delete transitions for operator.
// Keys present in both with equal values are skipped (no-op).
func diffEntries(old, new_ map[string]types.ConfigValue, appID, env string, version int, operator string) []types.ConfigHistory {
	now := utils.Now()
	var out []types.ConfigHistory
	seen := make(map[string]bool, len(new_))

	for k, nv := range new_ {
		seen[k] = true
		ov, existed := old[k]
		switch {
		case !existed:
			out = append(out, types.ConfigHistory{
				ID: utils.NewID(), AppID: appID, Env: env, Version: version,
				Operation: types.OpAdd, Key: k, OldValue: "", NewValue: nv.Value,
				Operator: operator, CreatedAt: now,
			})
		case ov.Value != nv.Value || ov.Format != nv.Format:
			out = append(out, types.ConfigHistory{
				ID: utils.NewID(), AppID: appID, Env: env, Version: version,
				Operation: types.OpUpdate, Key: k, OldValue: ov.Value, NewValue: nv.Value,
				Operator: operator, CreatedAt: now,
			})
		}
	}
	for k, ov := range old {
		if !seen[k] {
			out = append(out, types.ConfigHistory{
				ID: utils.NewID(), AppID: appID, Env: env, Version: version,
				Operation: types.OpDelete, Key: k, OldValue: ov.Value, NewValue: "",
				Operator: operator, CreatedAt: now,
			})
		}
	}
	return out
}

// historyEntry is a single-operation convenience constructor.
func historyEntry(appID, env string, version int, op, key, oldVal, newVal, operator string) types.ConfigHistory {
	return types.ConfigHistory{
		ID: utils.NewID(), AppID: appID, Env: env, Version: version,
		Operation: op, Key: key, OldValue: oldVal, NewValue: newVal,
		Operator: operator, CreatedAt: utils.Now(),
	}
}
