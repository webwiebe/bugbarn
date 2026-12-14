package storage

import (
	"context"
	"strings"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

// issueScope is the project scope of an issue query: the projects of a group,
// one project, or every project. The list, the status counts and the facet join
// all read it from here, so they cannot disagree on what the request covers.
// A group wins over a project, as it does in the request pipeline.
type issueScope struct {
	projectID int64
	groupIDs  []int64
}

// issueScopeFromContext reads the scope of ctx. A context without a project
// falls back to defaultProjectID.
func issueScopeFromContext(ctx context.Context, defaultProjectID int64) issueScope {
	projectID, ok := domain.ProjectIDFromContext(ctx)
	if !ok {
		projectID = defaultProjectID
	}
	groupIDs, _ := domain.ProjectIDsFromContext(ctx)
	return issueScope{projectID: projectID, groupIDs: groupIDs}
}

func (s issueScope) hasGroup() bool    { return len(s.groupIDs) > 0 }
func (s issueScope) allProjects() bool { return s.projectID == 0 }

// condition is the predicate that confines column to the scope, with its bound
// values. It reports false for every project, which needs no predicate.
func (s issueScope) condition(column string) (string, []any, bool) {
	switch {
	case s.hasGroup():
		args := make([]any, len(s.groupIDs))
		placeholders := make([]string, len(s.groupIDs))
		for i, id := range s.groupIDs {
			placeholders[i] = "?"
			args[i] = id
		}
		return column + " IN (" + strings.Join(placeholders, ",") + ")", args, true
	case !s.allProjects():
		return column + " = ?", []any{s.projectID}, true
	}
	return "", nil, false
}
