package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/auth"
	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/ingest"
)

// A bound read key reads its own project's silence rule and nothing of another
// project's: the rule of another project is refused, and a group lists only the
// caller's own project among its members.
func TestBoundReadKeyIsRefusedAnotherProjectsRoutes(t *testing.T) {
	t.Parallel()

	store := mustOpenStore(t)
	defer store.Close()
	ctx := context.Background()

	if _, err := store.ProjectBySlug(ctx, "default"); err != nil {
		t.Fatal(err)
	}
	alpha, err := store.CreateProject(ctx, "Alpha", "alpha")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateGroup(ctx, "Shared", "shared"); err != nil {
		t.Fatal(err)
	}
	for _, slug := range []string{"alpha", "default"} {
		if err := store.AssignProjectToGroup(ctx, slug, "shared"); err != nil {
			t.Fatal(err)
		}
	}
	home, err := store.ProjectBySlug(ctx, "default")
	if err != nil {
		t.Fatal(err)
	}

	addKey := func(name string, projectID int64, scope string) string {
		plain := name + "-secret"
		sum := sha256.Sum256([]byte(plain))
		if _, err := store.CreateAPIKey(ctx, name, projectID, hex.EncodeToString(sum[:]), scope); err != nil {
			t.Fatal(err)
		}
		return plain
	}
	alphaRead := addKey("alpha-read", alpha.ID, domain.APIKeyScopeRead)
	fullKey := addKey("home-full", home.ID, domain.APIKeyScopeFull)

	authorizer := auth.New("").WithDBLookup(store.ValidAPIKeySHA256, store.TouchAPIKey)
	userAuth, _ := auth.NewUserAuthenticator("admin", "pass", "")
	sessions := auth.NewSessionManager("secret", time.Hour)
	server := NewServerWithAuth(ingest.NewHandler(authorizer, nil, 1<<20), store, userAuth, sessions, nil, nil)

	get := func(key, path string) (int, []byte) {
		rr := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path, http.NoBody)
		req.Header.Set("x-bugbarn-api-key", key)
		server.ServeHTTP(rr, req)
		return rr.Code, rr.Body.Bytes()
	}

	for _, tc := range []struct {
		name string
		key  string
		path string
		want int
	}{
		{"bound key, own silence rule", alphaRead, "/api/v1/projects/alpha/silence-watch", http.StatusOK},
		{"bound key, foreign silence rule", alphaRead, "/api/v1/projects/default/silence-watch", http.StatusForbidden},
		{"bound key, unknown project", alphaRead, "/api/v1/projects/nowhere/silence-watch", http.StatusForbidden},
		{"full key, any silence rule", fullKey, "/api/v1/projects/default/silence-watch", http.StatusOK},
		{"full key, other project", fullKey, "/api/v1/projects/alpha/silence-watch", http.StatusOK},
	} {
		if code, body := get(tc.key, tc.path); code != tc.want {
			t.Errorf("%s: GET %s = %d, want %d (%s)", tc.name, tc.path, code, tc.want, body)
		}
	}

	members := func(key string) int {
		code, body := get(key, "/api/v1/groups/shared/projects")
		if code != http.StatusOK {
			t.Fatalf("GET group projects = %d %s", code, body)
		}
		var resp struct {
			Projects []any `json:"projects"`
		}
		if err := json.Unmarshal(body, &resp); err != nil || resp.Projects == nil {
			t.Fatalf("group projects body: %v %s", err, body)
		}
		return len(resp.Projects)
	}
	if n := members(alphaRead); n != 1 {
		t.Errorf("bound key lists %d group members, want only its own project", n)
	}
	if n := members(fullKey); n != 2 {
		t.Errorf("full-scope key lists %d group members, want 2", n)
	}
}
