package v6verify

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"config-center/internal/storage"
)

func TestCorruptStateSnapshotIsReported(t *testing.T) {
	dataDir := t.TempDir()
	statePath := filepath.Join(dataDir, "state.json")
	if err := os.WriteFile(statePath, []byte(`{"current":`), 0o600); err != nil {
		t.Fatal(err)
	}

	disk, err := storage.NewDisk(storage.NewMemory(), dataDir, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := disk.Load(context.Background()); err == nil {
		t.Fatal("corrupt state snapshot was silently accepted")
	}
}
