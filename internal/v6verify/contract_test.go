package v6verify

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"testing"
	"time"

	"config-center/internal/storage"
)

func TestZeroPersistenceIntervalDoesNotCrash(t *testing.T) {
	if os.Getenv("V6_ZERO_PERSISTENCE_HELPER") == "1" {
		disk, err := storage.NewDisk(storage.NewMemory(), t.TempDir(), 0)
		if err != nil {
			os.Exit(2)
		}
		ctx, cancel := context.WithCancel(context.Background())
		disk.Start(ctx)
		time.Sleep(50 * time.Millisecond)
		cancel()
		closeCtx, closeCancel := context.WithTimeout(context.Background(), time.Second)
		defer closeCancel()
		if err := disk.Close(closeCtx); err != nil {
			os.Exit(3)
		}
		return
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestZeroPersistenceIntervalDoesNotCrash$", "-test.v")
	cmd.Env = append(os.Environ(), "V6_ZERO_PERSISTENCE_HELPER=1")
	var output bytes.Buffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	if err := cmd.Run(); err != nil {
		t.Fatalf("zero persistence interval crashed: %v\n%s", err, output.String())
	}
}
