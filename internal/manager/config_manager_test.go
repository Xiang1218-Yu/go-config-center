package manager_test

import (
	"context"
	"errors"
	"testing"

	"config-center/internal/manager"
	"config-center/internal/storage"
	"config-center/pkg/types"
)

// newMgr builds a manager over a fresh in-memory store (no notifier, no
// persistence) so tests exercise the versioning invariants directly.
func newMgr(t *testing.T) *manager.Manager {
	t.Helper()
	return manager.New(storage.NewMemory(), manager.NewValidator(), nil)
}

func mustUpsert(t *testing.T, m *manager.Manager, app, env, key, val string) {
	t.Helper()
	if _, err := m.Upsert(context.Background(), manager.UpsertInput{
		AppID: app, Env: env, Key: key, Value: val, Format: types.FormatProperties,
	}); err != nil {
		t.Fatalf("upsert %s=%s: %v", key, val, err)
	}
}

// TestPublishVersionConsistency reproduces the original symptom: after several
// publishes of the same config, the management version list, the current read,
// and reads-by-version must all agree. Before the fix the snapshot was saved
// under the prior version number, so /versions trailed the current read by one,
// reading the just-published version by number failed, and a later publish
// overwrote an earlier snapshot's slot.
func TestPublishVersionConsistency(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	const app, env, key = "myapp", "dev", "db_host"
	m := newMgr(t)

	// Publish three times, changing the value each time.
	mustUpsert(t, m, app, env, key, "v1")
	v1, err := m.Publish(ctx, app, env, "op")
	if err != nil {
		t.Fatalf("publish #1: %v", err)
	}
	mustUpsert(t, m, app, env, key, "v2")
	v2, err := m.Publish(ctx, app, env, "op")
	if err != nil {
		t.Fatalf("publish #2: %v", err)
	}
	mustUpsert(t, m, app, env, key, "v3")
	v3, err := m.Publish(ctx, app, env, "op")
	if err != nil {
		t.Fatalf("publish #3: %v", err)
	}
	if v1 != 1 || v2 != 2 || v3 != 3 {
		t.Fatalf("versions should be 1,2,3 got %d,%d,%d", v1, v2, v3)
	}

	// 1) Current read returns the latest version number and value.
	got, err := m.Get(ctx, app, env, key, 0)
	if err != nil {
		t.Fatalf("get current: %v", err)
	}
	if got.Version != v3 {
		t.Errorf("current entry.Version = %d, want %d (latest publish)", got.Version, v3)
	}
	if got.Value != "v3" {
		t.Errorf("current value = %q, want %q", got.Value, "v3")
	}

	// 2) The versions list includes the just-published version and is ordered.
	vers, err := m.Versions(ctx, app, env)
	if err != nil {
		t.Fatalf("list versions: %v", err)
	}
	if len(vers) != 3 {
		t.Fatalf("len(versions) = %d, want 3", len(vers))
	}
	if vers[len(vers)-1].Version != v3 {
		t.Errorf("highest listed version = %d, want %d", vers[len(vers)-1].Version, v3)
	}

	// 3) Each published version is readable BY that version number and holds
	// the exact value published at that step. This is the read-by-version case
	// that used to return "not found" for the latest publish and a wrong/stale
	// snapshot for earlier ones.
	for ver, want := range map[int]string{v1: "v1", v2: "v2", v3: "v3"} {
		g, err := m.Get(ctx, app, env, key, ver)
		if err != nil {
			t.Errorf("get version %d: %v (want value %q)", ver, err, want)
			continue
		}
		if g.Value != want {
			t.Errorf("get version %d value = %q, want %q", ver, g.Value, want)
		}
		if g.Version != ver {
			t.Errorf("get version %d reports entry.Version=%d, want %d", ver, g.Version, ver)
		}
	}
}

// TestGetAllReportsCurrentVersion checks the whole-bundle read surfaces the
// current version (not 0, and not one behind).
func TestGetAllReportsCurrentVersion(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	const app, env = "myapp", "dev"
	m := newMgr(t)

	mustUpsert(t, m, app, env, "k", "first")
	v, err := m.Publish(ctx, app, env, "op")
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	configs, ver, err := m.GetAll(ctx, app, env, 0)
	if err != nil {
		t.Fatalf("getall current: %v", err)
	}
	if ver != v {
		t.Errorf("GetAll version = %d, want %d", ver, v)
	}
	if c := configs["k"]; c.Version != v {
		t.Errorf("GetAll entry version = %d, want %d", c.Version, v)
	}
}

// TestRollbackPreservesConsistency ensures rollback (which itself creates a new
// version) keeps the snapshot/live/history in sync, and the rolled-back state is
// readable by the returned version number.
func TestRollbackPreservesConsistency(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	const app, env, key = "myapp", "dev", "k"
	m := newMgr(t)

	mustUpsert(t, m, app, env, key, "a")
	v1, _ := m.Publish(ctx, app, env, "op")
	mustUpsert(t, m, app, env, key, "b")
	v2, _ := m.Publish(ctx, app, env, "op")

	// Roll back to v1; the manager returns the new version it created.
	newVer, err := m.Rollback(ctx, app, env, v1, "op")
	if err != nil {
		t.Fatalf("rollback: %v", err)
	}
	if newVer <= v2 {
		t.Fatalf("rollback version %d should be > current %d", newVer, v2)
	}

	// Current read reflects the rolled-back value and the new version.
	got, err := m.Get(ctx, app, env, key, 0)
	if err != nil {
		t.Fatalf("get current after rollback: %v", err)
	}
	if got.Value != "a" {
		t.Errorf("after rollback value = %q, want %q", got.Value, "a")
	}
	if got.Version != newVer {
		t.Errorf("after rollback entry.Version = %d, want %d", got.Version, newVer)
	}

	// The rollback's own version is readable by number with the restored value.
	g, err := m.Get(ctx, app, env, key, newVer)
	if err != nil {
		t.Fatalf("get rollback version %d: %v", newVer, err)
	}
	if g.Value != "a" {
		t.Errorf("rollback version value = %q, want %q", g.Value, "a")
	}
}

// TestReadByNonExistentVersionStillErrors makes sure the fix did not silently
// invent snapshots for versions that were never published.
func TestReadByNonExistentVersionStillErrors(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	const app, env, key = "myapp", "dev", "k"
	m := newMgr(t)
	mustUpsert(t, m, app, env, key, "only")
	if _, err := m.Publish(ctx, app, env, "op"); err != nil {
		t.Fatalf("publish: %v", err)
	}
	// v1 exists; v2 was never published.
	_, err := m.Get(ctx, app, env, key, 2)
	if !errors.Is(err, storage.ErrNotFound) {
		t.Errorf("get missing version 2: err = %v, want ErrNotFound", err)
	}
}
