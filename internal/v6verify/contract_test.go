package v6verify

import (
	"context"
	"testing"

	"config-center/internal/manager"
	"config-center/internal/storage"
	"config-center/pkg/types"
)

func TestBatchReadDoesNotMutateCurrentOrHistory(t *testing.T) {
	ctx := context.Background()
	store := storage.NewMemory()
	mgr := manager.New(store, manager.NewValidator(), nil)

	for _, value := range []string{"alpha", "beta"} {
		if _, err := mgr.Upsert(ctx, manager.UpsertInput{
			AppID: "demo", Env: "prod", Key: value, Value: value, Format: types.FormatProperties,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := mgr.Publish(ctx, "demo", "prod", "test"); err != nil {
		t.Fatal(err)
	}

	batch, err := mgr.GetBatch(ctx, "demo", "prod", []string{"alpha"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(batch) != 1 || batch["alpha"].Value != "alpha" {
		t.Fatalf("unexpected batch result: %#v", batch)
	}

	current, _, err := mgr.GetAll(ctx, "demo", "prod", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(current) != 2 || current["beta"].Value != "beta" {
		t.Fatalf("batch read changed current state: %#v", current)
	}

	history, _, err := mgr.GetAll(ctx, "demo", "prod", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 2 || history["beta"].Value != "beta" {
		t.Fatalf("batch read changed historical state: %#v", history)
	}
}
