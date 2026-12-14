package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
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

// Every route that names a project, group or alias by path refuses a key bound to
// one project when it asks for another project's data. A read key stops at the
// method, an ingest key at the endpoint list, and a GET answers with a result
// confined to the key's own project. The patterns come from the route table, so a
// route added later is covered without an edit here.
func TestBoundKeysAreRefusedEveryProjectRoute(t *testing.T) {
	t.Parallel()

	store := mustOpenStore(t)
	defer store.Close()
	ctx := context.Background()

	home, err := store.ProjectBySlug(ctx, "default")
	if err != nil {
		t.Fatal(err)
	}
	alpha, err := store.CreateProject(ctx, "Alpha", "alpha")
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
	keys := map[string]string{
		"read":   addKey("alpha-read", alpha.ID, domain.APIKeyScopeRead),
		"ingest": addKey("alpha-ingest", alpha.ID, domain.APIKeyScopeIngest),
	}

	authorizer := auth.New("").WithDBLookup(store.ValidAPIKeySHA256, store.TouchAPIKey)
	userAuth, _ := auth.NewUserAuthenticator("admin", "pass", "")
	sessions := auth.NewSessionManager("secret", time.Hour)
	server := NewServerWithAuth(ingest.NewHandler(authorizer, nil, 1<<20), store, userAuth, sessions, nil, nil)

	filler := strings.NewReplacer("{slug}", home.Slug, "{project}", home.Slug)
	checked := 0
	for _, pattern := range server.routePatterns() {
		method, path, _ := strings.Cut(pattern, " ")
		if !strings.HasPrefix(path, "/api/v1/projects/") && !strings.HasPrefix(path, "/api/v1/groups/") &&
			!strings.HasPrefix(path, "/api/v1/aliases/") {
			continue
		}
		if path == "/api/v1/projects/pending-count" {
			continue // confined by its own handler: TestBoundKeyIsConfinedToItsProject
		}
		checked++
		for name, key := range keys {
			rr := httptest.NewRecorder()
			req := httptest.NewRequest(method, filler.Replace(path), strings.NewReader("{}"))
			req.Header.Set("x-bugbarn-api-key", key)
			server.ServeHTTP(rr, req)
			if method == http.MethodGet && name == "read" {
				// A GET shows a confined result or is refused, never the
				// default project's own data.
				if rr.Code != http.StatusOK && rr.Code != http.StatusForbidden && rr.Code != http.StatusNotFound {
					t.Errorf("%s with a bound %s key = %d, want a confined result or a refusal", pattern, name, rr.Code)
				}
				if strings.Contains(rr.Body.String(), `"slug":"`+home.Slug+`"`) {
					t.Errorf("%s with a bound %s key shows the default project: %s", pattern, name, rr.Body.String())
				}
				continue
			}
			if rr.Code != http.StatusForbidden {
				t.Errorf("%s with a bound %s key = %d, want 403 (%s)", pattern, name, rr.Code, rr.Body.String())
			}
		}
	}
	if checked < 15 {
		t.Fatalf("only %d project, group and alias routes were checked, the route table lost some", checked)
	}
}

// inProjectScope guards the handler itself, so the wrapper holds when a route is
// reached by a caller whose key scope would let it through.
func TestInProjectScopeRefusesAnotherProjectBeforeTheHandler(t *testing.T) {
	t.Parallel()

	store := mustOpenStore(t)
	defer store.Close()
	ctx := context.Background()
	alpha, err := store.CreateProject(ctx, "Alpha", "alpha")
	if err != nil {
		t.Fatal(err)
	}
	server := NewServerWithAuth(ingest.NewHandler(auth.New(""), nil, 1<<20), store, nil, nil, nil, nil)

	for _, tc := range []struct {
		name     string
		slug     string
		confined bool
		want     int
		called   bool
	}{
		{"own project", "alpha", true, http.StatusNoContent, true},
		{"another project", "default", true, http.StatusForbidden, false},
		{"a slug no project has", "nowhere", true, http.StatusForbidden, false},
		{"unconfined caller", "default", false, http.StatusNoContent, true},
	} {
		called := false
		handler := server.inProjectScope(func(w http.ResponseWriter, _ *http.Request) {
			called = true
			w.WriteHeader(http.StatusNoContent)
		})
		req := httptest.NewRequest(http.MethodDelete, "/api/v1/projects/"+tc.slug, http.NoBody)
		req.SetPathValue("slug", tc.slug)
		if tc.confined {
			req = req.WithContext(withBoundProject(req.Context(), alpha.ID))
		}
		rr := httptest.NewRecorder()
		handler(rr, req)
		if rr.Code != tc.want || called != tc.called {
			t.Errorf("%s: status %d handler called %v, want %d and %v", tc.name, rr.Code, called, tc.want, tc.called)
		}
	}
}
