package api

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

// A field added to domain.Project must reach the project list without a second
// edit, so every json key of the domain type appears in a list row (H11).
func TestProjectListRowCarriesEveryDomainField(t *testing.T) {
	t.Parallel()
	days := 14
	p := domain.Project{ID: 3, Name: "n", Slug: "s", RetentionDays: &days, CreatedAt: time.Date(2026, 12, 1, 8, 30, 15, 123456789, time.UTC)}
	raw, err := json.Marshal(newProjectWithUsage(p))
	if err != nil {
		t.Fatal(err)
	}
	var row map[string]any
	if err := json.Unmarshal(raw, &row); err != nil {
		t.Fatal(err)
	}
	typ := reflect.TypeOf(p)
	for i := 0; i < typ.NumField(); i++ {
		key := strings.Split(typ.Field(i).Tag.Get("json"), ",")[0]
		if _, ok := row[key]; !ok {
			t.Errorf("list row lacks %q: %s", key, raw)
		}
	}
	if row["created_at"] != "2026-12-01T08:30:15Z" {
		t.Errorf("created_at = %v, want the second-resolution form", row["created_at"])
	}
	if _, ok := row["issue_count"]; ok {
		t.Errorf("a row without usage must omit issue_count: %s", raw)
	}
}
