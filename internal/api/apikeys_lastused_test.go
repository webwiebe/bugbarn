package api

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// A key that was never used has no lastUsedAt; the zero time must not reach
// the client as 0001-01-01 (the settings table shows it as a date).
func TestSafeKeyOmitsZeroLastUsedAt(t *testing.T) {
	t.Parallel()

	raw, err := json.Marshal(safeKey{Name: "k"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "lastUsedAt") {
		t.Fatalf("never-used key serialises lastUsedAt: %s", raw)
	}
	raw, err = json.Marshal(safeKey{Name: "k", LastUsedAt: time.Unix(1700000000, 0).UTC()})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "lastUsedAt") {
		t.Fatalf("used key lacks lastUsedAt: %s", raw)
	}
}
