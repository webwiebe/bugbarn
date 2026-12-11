package auth

import (
	"context"
	"errors"
	"testing"
)

func TestIdentityForKeyErrCarriesTheEnvironment(t *testing.T) {
	t.Parallel()

	lookupErr := error(nil)
	a := New("").WithDBIdentityLookup(
		func(context.Context, string) (int64, int64, string, string, bool, error) {
			if lookupErr != nil {
				return 0, 0, "", "", false, lookupErr
			}
			return 7, 3, "ingest", "staging", true, nil
		},
		func(context.Context, string) error { t.Error("a lookup must not touch the key"); return nil },
	)
	id, ok, err := a.IdentityForKeyErr(context.Background(), "some-key")
	if err != nil || !ok || id.Environment != "staging" || id.ID != 7 || id.ProjectID != 3 {
		t.Fatalf("identity = %+v ok=%v err=%v", id, ok, err)
	}
	lookupErr = errors.New("busy")
	if _, ok, err := a.IdentityForKeyErr(context.Background(), "some-key"); ok || !errors.Is(err, ErrKeyLookup) {
		t.Fatalf("failed lookup: ok=%v err=%v", ok, err)
	}
}
