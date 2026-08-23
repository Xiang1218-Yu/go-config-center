package storage

import (
	"context"
	"testing"
	"time"

	"config-center/internal/utils"
	"config-center/pkg/types"
)

// newSeededStore returns a memory store holding one published bundle, so a
// snapshot has non-trivial contents to persist.
func newSeededStore(t *testing.T) Store {
	t.Helper()
	store := NewMemory()
	bundle := &types.AppConfig{
		AppID:   "myapp",
		Env:     types.EnvDev,
		Version: 1,
		Configs: map[string]types.ConfigValue{"db_host": {Value: "localhost"}},
	}
	if err := store.SaveBundle(context.Background(), bundle); err != nil {
		t.Fatalf("seed store: %v", err)
	}
	return store
}

// TestDiskIntervalZeroDoesNotPanic guards the regression: a PersistInterval of
// 0 means "disable periodic saves", and Start must not panic on a zero
// interval (time.NewTicker panics on non-positive values).
func TestDiskIntervalZeroDoesNotPanic(t *testing.T) {
	store := newSeededStore(t)
	d, err := NewDisk(store, t.TempDir(), 0)
	if err != nil {
		t.Fatalf("NewDisk: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Previously this panicked inside the loop goroutine, crashing the process.
	d.Start(ctx)

	// Give the saver goroutine time to misbehave if it were going to.
	time.Sleep(50 * time.Millisecond)

	// No periodic save should have been written while running with saves off.
	if err := utils.ReadJSONFile(d.Path(), &Snapshot{}); err == nil {
		t.Fatal("expected no snapshot file while running with interval=0, but one exists")
	} else if !isFileNotFound(err) {
		t.Fatalf("unexpected error reading snapshot: %v", err)
	}

	// Graceful shutdown must still flush a final snapshot even when periodic
	// saving is disabled.
	shutCtx, shutCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer shutCancel()
	if err := d.Close(shutCtx); err != nil {
		t.Fatalf("Close: %v", err)
	}

	var snap Snapshot
	if err := utils.ReadJSONFile(d.Path(), &snap); err != nil {
		t.Fatalf("expected final snapshot on close, got %v", err)
	}
	if len(snap.Current) != 1 {
		t.Fatalf("final snapshot has %d bundles, want 1", len(snap.Current))
	}
}

// TestDiskIntervalZeroRoundTrips confirms a snapshot flushed on shutdown with
// interval=0 can be loaded back into a fresh store.
func TestDiskIntervalZeroRoundTrips(t *testing.T) {
	store := newSeededStore(t)
	dir := t.TempDir()
	d, err := NewDisk(store, dir, 0)
	if err != nil {
		t.Fatalf("NewDisk: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d.Start(ctx)
	time.Sleep(20 * time.Millisecond)

	shutCtx, shutCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer shutCancel()
	if err := d.Close(shutCtx); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Load into a fresh store backed by the same directory.
	fresh := NewMemory()
	d2, err := NewDisk(fresh, dir, 0)
	if err != nil {
		t.Fatalf("NewDisk (reload): %v", err)
	}
	if err := d2.Load(context.Background()); err != nil {
		t.Fatalf("Load: %v", err)
	}
	got, err := fresh.GetBundle(context.Background(), "myapp", types.EnvDev)
	if err != nil {
		t.Fatalf("GetBundle after reload: %v", err)
	}
	if got.Version != 1 {
		t.Fatalf("reloaded version = %d, want 1", got.Version)
	}
}

func isFileNotFound(err error) bool { return err == utils.ErrFileNotFound }
