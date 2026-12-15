package api

import (
	"context"
	"testing"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

func TestInScopeFiltersListsForAConfinedCaller(t *testing.T) {
	aliases := []domain.ProjectAlias{{AliasSlug: "a", ProjectID: 1}, {AliasSlug: "b", ProjectID: 2}}
	groups := []domain.ProjectGroup{{ID: 1, Slug: "g"}}
	confined := withBoundProject(context.Background(), 2)

	if got := aliasesInScope(confined, aliases); len(got) != 1 || got[0].AliasSlug != "b" {
		t.Errorf("confined aliases = %v, want only b", got)
	}
	if got := groupsInScope(confined, groups); got == nil || len(got) != 0 {
		t.Errorf("confined groups = %#v, want an empty list", got)
	}
	free := context.Background()
	if got := aliasesInScope(free, aliases); len(got) != 2 {
		t.Errorf("unconfined aliases = %v, want both", got)
	}
	if got := groupsInScope(free, groups); len(got) != 1 {
		t.Errorf("unconfined groups = %v, want the group", got)
	}
}
