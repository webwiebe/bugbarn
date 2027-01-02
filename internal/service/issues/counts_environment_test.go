package issues

import (
	"context"
	"testing"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

// Counts are cached per project and environment, so one environment's numbers
// are never served for another.
func TestCountsScopeKeyNamesTheEnvironment(t *testing.T) {
	t.Parallel()

	project := domain.WithProjectID(context.Background(), 7)
	all := scopeKey(project)
	inTesting := scopeKey(domain.WithEnvironment(project, "testing"))
	production := scopeKey(domain.WithEnvironment(project, "production"))
	if all != "project:7" || inTesting == all || inTesting == production {
		t.Fatalf("keys = %q, %q, %q", all, inTesting, production)
	}
}
