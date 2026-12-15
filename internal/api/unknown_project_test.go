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
