package normalize

import (
	"strings"
	"testing"
	"time"
)

// A bound key's environment replaces every spelling the sender used (#282).
func TestStampEnvironmentOverridesTheSender(t *testing.T) {
	t.Parallel()

	raw := []byte(`{"message":"boom","attributes":{"environment":"dev","n":12345678901234567890},` +
		`"resource":{"deployment.environment":"dev","service.name":"api"}}`)
	out := StampEnvironment(raw, "staging")

	ev, err := Normalize(out, "id-1", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string]any{
		"attributes.environment":            ev.Attributes["environment"],
		"attributes.deployment.environment": ev.Attributes["deployment.environment"],
		"resource.deployment.environment":   ev.Resource["deployment.environment"],
	} {
		if got != "staging" {
			t.Errorf("%s = %v, want staging", name, got)
		}
	}
	if !strings.Contains(string(out), "12345678901234567890") {
		t.Errorf("a large number must survive the rewrite: %s", out)
	}
}

func TestStampEnvironmentLeavesOtherBodiesAlone(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct{ body, env string }{
		"unbound key": {`{"message":"boom"}`, ""},
		"not json":    {`nope`, "staging"},
		"null":        {`null`, "staging"},
		"array":       {`[1]`, "staging"},
	} {
		if got := string(StampEnvironment([]byte(c.body), c.env)); got != c.body {
			t.Errorf("%s: got %q, want it unchanged", name, got)
		}
	}
}
