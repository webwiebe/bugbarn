package storage

import (
	"context"
	"testing"

	"github.com/wiebe-xyz/bugbarn/internal/apperr"
	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

// A delete that matches no row used to report success, so the SPA told the
// user an alert of another project was gone while it stayed in place.
func TestDeleteAlertThatMatchesNoRowIsNotFound(t *testing.T) {
	t.Parallel()
	s := openTemp(t)
	defaultCtx := domain.WithProjectID(context.Background(), s.DefaultProjectID())
	a, err := s.CreateAlert(defaultCtx, domain.Alert{Name: "keep", Enabled: true, Condition: "new_issue"})
	if err != nil {
		t.Fatal(err)
	}

	other, err := s.CreateProject(defaultCtx, "Other", "other")
	if err != nil {
		t.Fatal(err)
	}
	otherCtx := domain.WithProjectID(context.Background(), other.ID)

	wantKind(t, s.DeleteAlert(otherCtx, a.ID), apperr.ErrNotFound)
	if _, err := s.GetAlert(defaultCtx, a.ID); err != nil {
		t.Fatalf("the alert of the default project must survive a delete scoped to another project: %v", err)
	}

	wantKind(t, s.DeleteAlert(defaultCtx, "alert-999999"), apperr.ErrNotFound)

	if err := s.DeleteAlert(defaultCtx, a.ID); err != nil {
		t.Fatalf("delete in its own project: %v", err)
	}
	wantKind(t, s.DeleteAlert(defaultCtx, a.ID), apperr.ErrNotFound)
}
