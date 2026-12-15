package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wiebe-xyz/bugbarn/internal/auth"
	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/spool"
)

// A project-bound key files under its own project when the request names none.
// The direct path (single process, writer ingest) used to record only the
// header, so the event landed in the default project; a reader already stamps
// the key's project.
func TestBoundKeyWithoutAHeaderFilesUnderItsProject(t *testing.T) {
	for _, tc := range []struct {
		name      string
		projectID int64
		header    string
		resolve   func(context.Context, int64) (string, error)
		wantCode  int
		wantSlug  string
	}{
		{"bound key, no header", 7, "", slugOf("alpha"), http.StatusAccepted, "alpha"},
		{"the header wins", 7, "beta", slugOf("alpha"), http.StatusAccepted, "beta"},
		{"the header names the key's own project", 7, "alpha", slugOf("alpha"), http.StatusAccepted, "alpha"},
		{"unbound key, no header", 0, "", slugOf("alpha"), http.StatusAccepted, ""},
		{"no resolver wired", 7, "", nil, http.StatusAccepted, ""},
		{"lookup fails, the client retries", 7, "", func(context.Context, int64) (string, error) { return "", errors.New("store busy") }, http.StatusServiceUnavailable, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, path := range []string{"/api/v1/events", "/api/v1/alertmanager"} {
				dir := t.TempDir()
				eventSpool, err := spool.New(dir)
				if err != nil {
					t.Fatal(err)
				}
				defer eventSpool.Close()
				lookup := func(context.Context, string) (int64, string, bool, error) {
					return tc.projectID, domain.APIKeyScopeIngest, true, nil
				}
				h := NewHandler(auth.New("").WithDBLookup(lookup, func(context.Context, string) error { return nil }), eventSpool, 1<<20)
				if tc.resolve != nil {
					h.SetProjectSlugResolver(tc.resolve)
				}

				body := `{"message":"boom"}`
				serve := h.ServeHTTP
				if path == "/api/v1/alertmanager" {
					body = `{"alerts":[{"status":"firing","labels":{"alertname":"A"},"annotations":{}}]}`
					serve = h.ServeAlertmanagerHTTP
				}
				req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
				req.Header.Set(auth.HeaderAPIKey, "key")
				req.Header.Set("Content-Type", "application/json")
				if tc.header != "" {
					req.Header.Set("x-bugbarn-project", tc.header)
				}
				rr := httptest.NewRecorder()
				serve(rr, req)
				if rr.Code != tc.wantCode {
					t.Fatalf("%s: status %d, want %d (%s)", path, rr.Code, tc.wantCode, rr.Body.String())
				}
				raw := mustReadFileIfAny(filepath.Join(dir, spool.DefaultFileName))
				if tc.wantCode != http.StatusAccepted {
					if len(raw) != 0 {
						t.Fatalf("%s: a refused request reached the spool: %s", path, raw)
					}
					continue
				}
				var record spool.Record
				if err := json.Unmarshal([]byte(strings.SplitN(string(raw), "\n", 2)[0]), &record); err != nil {
					t.Fatalf("%s: decode spool record %q: %v", path, raw, err)
				}
				if record.ProjectSlug != tc.wantSlug {
					t.Errorf("%s: spooled slug %q, want %q", path, record.ProjectSlug, tc.wantSlug)
				}
			}
		})
	}
}

func slugOf(slug string) func(context.Context, int64) (string, error) {
	return func(context.Context, int64) (string, error) { return slug, nil }
}

func mustReadFileIfAny(path string) []byte {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return raw
}
