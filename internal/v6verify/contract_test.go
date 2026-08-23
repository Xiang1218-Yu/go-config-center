package v6verify

import (
	"testing"

	"config-center/internal/auth"
)

func TestScopedSubjectCannotCrossEnvironmentBoundary(t *testing.T) {
	subject := auth.Subject{
		AppID: "demo",
		Env:   "prod",
		Apps:  []string{"demo"},
	}
	if !subject.CanAccess("demo", "prod") {
		t.Fatal("subject should access its authorized environment")
	}
	if subject.CanAccess("demo", "test") {
		t.Fatal("subject crossed the environment scope")
	}
	if subject.CanAccess("other", "prod") {
		t.Fatal("subject crossed the application scope")
	}
}
