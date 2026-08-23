package v6verify

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"config-center/internal/auth"
	"config-center/internal/storage"
)

func TestTokenListDoesNotExposeUsableCredentials(t *testing.T) {
	ctx := context.Background()
	manager := auth.NewTokenManager(storage.NewMemory())
	created, err := manager.Create(ctx, auth.CreateInput{
		AppID: "demo", Env: "prod", Description: "scoped", Active: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	list, err := manager.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(list)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), created.Token) {
		t.Fatalf("token list exposed the raw credential: %s", data)
	}
}
