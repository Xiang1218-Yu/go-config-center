package storage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"config-center/internal/utils"
)

// DiskStore wraps a Store with periodic, atomic on-disk persistence. It owns
// exactly one job: snapshot the store to a JSON file on an interval and on
// shutdown, and load it on startup. It deliberately does not intercept reads
// or writes — the in-memory store remains the system of record.
type DiskStore struct {
	store    Store
	path     string        // absolute path to the snapshot file
	interval time.Duration // cadence of automatic saves

	stopOnce sync.Once
	stopCh   chan struct{}
	doneCh   chan struct{}
}

// NewDisk wraps store with disk persistence writing to path. Call Load once at
// startup to restore state, then Start to begin the periodic saver, then Close
// at shutdown to flush a final snapshot.
func NewDisk(store Store, dataDir string, interval time.Duration) (*DiskStore, error) {
	if err := utils.EnsureDir(dataDir); err != nil {
		return nil, err
	}
	return &DiskStore{
		store:    store,
		path:     filepath.Join(dataDir, "state.json"),
		interval: interval,
		stopCh:   make(chan struct{}),
		doneCh:   make(chan struct{}),
	}, nil
}

// Path returns the snapshot file path (for health/metrics reporting).
func (d *DiskStore) Path() string { return d.path }

// Load restores store state from the snapshot file. A missing file is treated
// as a first boot (no error). A corrupt file is returned as-is so the caller
// can decide whether to proceed empty or fail.
func (d *DiskStore) Load(ctx context.Context) error {
	var snap Snapshot
	if err := utils.ReadJSONFile(d.path, &snap); err != nil {
		if errors.Is(err, utils.ErrFileNotFound) {
			return nil
		}
		return err
	}
	return d.store.Restore(ctx, &snap)
}

// Start launches the background periodic saver goroutine.
func (d *DiskStore) Start(ctx context.Context) {
	go d.loop(ctx)
}

// loop saves on the configured interval until Close is called or ctx is done.
// An interval of 0 disables the periodic saver — the loop then just waits for
// shutdown, which still flushes a final snapshot via Close. (A zero interval
// cannot be passed to NewTicker, which panics on non-positive values.)
func (d *DiskStore) loop(ctx context.Context) {
	defer close(d.doneCh)
	if d.interval <= 0 {
		// Periodic saving disabled: wait for shutdown without a ticker.
		select {
		case <-ctx.Done():
		case <-d.stopCh:
		}
		return
	}
	t := time.NewTicker(d.interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-d.stopCh:
			return
		case <-t.C:
			// A save error here is non-fatal: the next tick retries. We log
			// via stderr because the logger is wired at server level, but disk
			// failures should surface — fall back to os.Stderr.
			if err := d.save(ctx); err != nil {
				_, _ = os.Stderr.WriteString("disk save failed: " + err.Error() + "\n")
			}
		}
	}
}

// Save persists a snapshot to disk immediately.
func (d *DiskStore) Save(ctx context.Context) error { return d.save(ctx) }

func (d *DiskStore) save(ctx context.Context) error {
	snap, err := d.store.Snapshot(ctx)
	if err != nil {
		return err
	}
	return utils.AtomicWriteJSON(d.path, snap)
}

// Close stops the background saver and flushes a final snapshot. It blocks
// until the saver goroutine has exited or the context is canceled.
func (d *DiskStore) Close(ctx context.Context) error {
	d.stopOnce.Do(func() { close(d.stopCh) })
	select {
	case <-d.doneCh:
	case <-ctx.Done():
		return ctx.Err()
	}
	return d.save(ctx)
}
