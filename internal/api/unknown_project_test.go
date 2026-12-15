package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/auth"
	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/ingest"
	"github.com/wiebe-xyz/bugbarn/internal/writeforward"
)

// A read that names a project nobody has answers 404. It used to fall back to
// the default project (or to every project for a session), so a typo showed
// another project's data, and the lookup created the project as a side effect.
func TestUnknownProjectSlugAnswers404OnReads(t *testing.T) {
	t.Parallel()
	store := mustOpenStore(t)
	defer store.Close()

	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		t.Fatal(err)
	}
	plain := hex.EncodeToString(raw[:])
	sum := sha256.Sum256([]byte(plain))
	def, err := store.ProjectBySlug(context.Background(), "default")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateAPIKey(context.Background(), "full", def.ID, hex.EncodeToString(sum[:]), domain.APIKeyScopeFull); err != nil {
		t.Fatal(err)
	}
	authorizer := auth.New("").WithDBLookup(store.ValidAPIKeySHA256, store.TouchAPIKey)
	userAuth, _ := auth.NewUserAuthenticator("admin", "pass", "")
	server := NewServerWithAuth(ingest.NewHandler(authorizer, nil, 1<<20), store, userAuth,
		auth.NewSessionManager("secret", time.Hour), nil, nil)

	get := func(path, slug string) int {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("x-bugbarn-api-key", plain)
		if slug != "" {
			req.Header.Set("X-BugBarn-Project", slug)
		}
		rr := httptest.NewRecorder()
		server.ServeHTTP(rr, req)
		return rr.Code
	}

	if got := get("/api/v1/issues", "no-such-project"); got != http.StatusNotFound {
		t.Errorf("issues with an unknown project header: got %d want 404", got)
	}
	if got := get("/api/v1/issues?project_slug=no-such-project", ""); got != http.StatusNotFound {
		t.Errorf("issues with an unknown project_slug: got %d want 404", got)
	}
	if got := get("/api/v1/projects", "no-such-project"); got != http.StatusOK {
		t.Errorf("project list with an unknown header must still answer: got %d want 200", got)
	}
	if got := get("/api/v1/issues?project_slug=default", ""); got != http.StatusOK {
		t.Errorf("issues with a known project_slug: got %d want 200", got)
	}
	if got := get("/api/v1/issues", "default"); got != http.StatusOK {
		t.Errorf("issues with a known project: got %d want 200", got)
	}
	if err := store.CreateAlias(context.Background(), "old-name", def.ID); err != nil {
		t.Fatal(err)
	}
	if got := get("/api/v1/issues", "old-name"); got != http.StatusOK {
		t.Errorf("issues through an alias: got %d want 200", got)
	}
	if _, err := store.ProjectBySlug(context.Background(), "no-such-project"); err == nil {
		t.Error("a read created the project")
	}
}

// A failed project lookup is a retryable 503, never the default project; a
// reader leaves the write to the writer it forwards to.
func TestProjectLookupFailureIsRetryable(t *testing.T) {
	t.Parallel()
	store := mustOpenStore(t)
	userAuth, _ := auth.NewUserAuthenticator("admin", "pass", "")
	server := NewServerWithAuth(ingest.NewHandler(auth.New(""), nil, 1<<20), store, userAuth,
		auth.NewSessionManager("secret", time.Hour), nil, nil)
	store.Close()

	for _, method := range []string{http.MethodGet, http.MethodPost} {
		req := httptest.NewRequest(method, "/api/v1/issues", nil)
		req.Header.Set("X-BugBarn-Project", "anything")
		rr := httptest.NewRecorder()
		if _, ok := server.resolveProjectScope(rr, req, false, true, 0); ok {
			t.Errorf("%s: a failed lookup went on", method)
		}
		if rr.Code != http.StatusServiceUnavailable || rr.Header().Get("Retry-After") == "" {
			t.Errorf("%s: got %d retry-after %q, want 503 with Retry-After", method, rr.Code, rr.Header().Get("Retry-After"))
		}
	}

	server.SetWriteForwarder(writeforward.NewProxy("http://writer.invalid"))
	req := httptest.NewRequest(http.MethodPost, "/api/v1/issues", nil)
	req.Header.Set("X-BugBarn-Project", "anything")
	if id, err := server.headerProjectID(req, "anything"); err != nil || id != 0 {
		t.Errorf("a reader write: id %d, %v; want 0 and no error", id, err)
	}
}

// An unknown slug on a read answers 404 through resolveProjectScope.
func TestUnknownProjectReadIs404(t *testing.T) {
	t.Parallel()
	store := mustOpenStore(t)
	defer store.Close()
	userAuth, _ := auth.NewUserAuthenticator("admin", "pass", "")
	server := NewServerWithAuth(ingest.NewHandler(auth.New(""), nil, 1<<20), store, userAuth,
		auth.NewSessionManager("secret", time.Hour), nil, nil)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/issues", nil)
	req.Header.Set("X-BugBarn-Project", "nope")
	rr := httptest.NewRecorder()
	if _, ok := server.resolveProjectScope(rr, req, false, true, 0); ok || rr.Code != http.StatusNotFound {
		t.Errorf("got ok=%v status %d, want a 404", ok, rr.Code)
	}
}
