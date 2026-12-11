package logparse

import (
	"strings"
	"testing"
)

func TestStampEnvironmentOnLogBodies(t *testing.T) {
	t.Parallel()

	body := StampEnvironment([]byte(`{"logs":[{"msg":"a","environment":"dev"},{"msg":"b"}]}`), "application/json", "staging")
	entries, err := DecodeJSONBody(body)
	if err != nil || len(entries) != 2 {
		t.Fatalf("decode: %v %d", err, len(entries))
	}
	for _, e := range entries {
		if e["environment"] != "staging" {
			t.Errorf("entry %v: want environment staging", e)
		}
	}

	nd := string(StampEnvironment([]byte("{\"msg\":\"a\"}\nbroken\n\n"), "application/x-ndjson", "staging"))
	want := "{\"environment\":\"staging\",\"msg\":\"a\"}\nbroken\n\n"
	if nd != want {
		t.Errorf("ndjson = %q, want %q", nd, want)
	}
}

func TestStampEnvironmentKeepsWhatItCannotStamp(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct{ body, env string }{
		"unbound key": {`{"logs":[{"msg":"a"}]}`, ""},
		"bad body":    {`{"logs":"x"}`, "staging"},
	} {
		if got := string(StampEnvironment([]byte(c.body), "application/json", c.env)); got != c.body {
			t.Errorf("%s: got %q, want it unchanged", name, got)
		}
	}
	SetEnvironment([]map[string]any{nil}, "staging") // a null entry must not panic
	if strings.Contains(string(StampEnvironment([]byte("null"), "application/x-ndjson", "x")), "environment") {
		t.Error("a null line must stay as it is")
	}
}
