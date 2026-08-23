package v6verify

import (
	"context"
	"testing"

	"config-center/internal/manager"
	"config-center/internal/storage"
	"config-center/pkg/types"
)

func TestPublishKeepsVersionMetadataConsistent(t *testing.T) {
	ctx := context.Background()
	store := storage.NewMemory()
	mgr := manager.New(store, manager.NewValidator(), nil)

	_, err := mgr.Upsert(ctx, manager.UpsertInput{
		AppID: "demo", Env: "prod", Key: "feature", Value: "one", Format: types.FormatProperties,
	})
	if err != nil {
		t.Fatal(err)
	}
	if version, err := mgr.Publish(ctx, "demo", "prod", "test"); err != nil || version != 1 {
		t.Fatalf("first publish: version=%d err=%v", version, err)
	}
	assertVersion(t, mgr, 1, "one")

	_, err = mgr.Upsert(ctx, manager.UpsertInput{
		AppID: "demo", Env: "prod", Key: "feature", Value: "two", Format: types.FormatProperties,
	})
	if err != nil {
		t.Fatal(err)
	}
	if version, err := mgr.Publish(ctx, "demo", "prod", "test"); err != nil || version != 2 {
		t.Fatalf("second publish: version=%d err=%v", version, err)
	}
	assertVersion(t, mgr, 1, "one")
	assertVersion(t, mgr, 2, "two")

	all, currentVersion, err := mgr.GetAll(ctx, "demo", "prod", 0)
	if err != nil {
		t.Fatal(err)
	}
	if currentVersion != 2 || all["feature"].Value != "two" || all["feature"].Version != 2 {
		t.Fatalf("current metadata mismatch: version=%d value=%+v", currentVersion, all["feature"])
	}
}

func assertVersion(t *testing.T, mgr *manager.Manager, version int, want string) {
	t.Helper()
	all, gotVersion, err := mgr.GetAll(context.Background(), "demo", "prod", version)
	if err != nil {
		t.Fatalf("read version %d: %v", version, err)
	}
	if gotVersion != version || all["feature"].Value != want || all["feature"].Version != version {
		t.Fatalf("version %d mismatch: gotVersion=%d value=%+v", version, gotVersion, all["feature"])
	}
}
