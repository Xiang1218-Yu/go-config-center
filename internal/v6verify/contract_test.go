package v6verify

import (
	"context"
	"testing"

	"config-center/internal/manager"
	"config-center/internal/storage"
	"config-center/pkg/types"
)

func TestRuleOrderingPreservesTheSubmittedValidationSemantics(t *testing.T) {
	ctx := context.Background()
	store := storage.NewMemory()
	mgr := manager.New(store, manager.NewValidator(), nil)

	min := 10.0
	rules := []types.ValidationRule{
		{Key: "port", Kind: manager.RuleRange, Min: &min},
		{Key: "port", Kind: manager.RuleEnum, Enum: []string{"7"}},
	}
	if err := mgr.SetRules(ctx, "demo", "prod", rules); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Upsert(ctx, manager.UpsertInput{
		AppID: "demo", Env: "prod", Key: "port", Value: "7", Format: types.FormatProperties,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Publish(ctx, "demo", "prod", "test"); err != nil {
		t.Fatalf("publish rejected a value accepted by the effective final rule: %v", err)
	}
}
