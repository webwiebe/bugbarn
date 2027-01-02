package domain

import (
	"context"
	"testing"
)

func TestEnvironmentFromContext(t *testing.T) {
	t.Parallel()

	if got := EnvironmentFromContext(context.Background()); got != "" {
		t.Fatalf("unset = %q", got)
	}
	if got := EnvironmentFromContext(WithEnvironment(context.Background(), "testing")); got != "testing" {
		t.Fatalf("set = %q", got)
	}
}
