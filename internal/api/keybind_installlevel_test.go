package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/auth"
	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/ingest"
)

// Telemetry and detection rules belong to the whole install. A key bound to one
// project is refused every one of those routes; a full-scope key is not.
func TestBoundKeysAreRefusedInstallLevelRoutes(t *testing.T) {
	t.Parallel()

	store := mustOpenStore(t)
	defer store.Close()
	ctx := context.Background()
	alpha, err := store.CreateProject(ctx, "Alpha", "alpha")
	if err != nil {
		t.Fatal(err)
	}
	addKey := func(name string, scope string) string {
		plain := name + "-secret"
		sum := sha256.Sum256([]byte(plain))
		if _, err := store.CreateAPIKey(ctx, name, alpha.ID, hex.EncodeToString(sum[:]), scope); err != nil {
			t.Fatal(err)
		}
		return plain
	}
	read := addKey("alpha-read", domain.APIKeyScopeRead)
	full := addKey("alpha-full", domain.APIKeyScopeFull)

	authorizer := auth.New("").WithDBLookup(store.ValidAPIKeySHA256, store.TouchAPIKey)
	userAuth, _ := auth.NewUserAuthenticator("admin", "pass", "")
	sessions := auth.NewSessionManager("secret", time.Hour)
	server := NewServerWithAuth(ingest.NewHandler(authorizer, nil, 1<<20), store, userAuth, sessions, nil, nil)

	filler := strings.NewReplacer("{host}", "h1", "{id}", "rule-1")
	checked := 0
	for _, pattern := range server.routePatterns() {
		method, path, _ := strings.Cut(pattern, " ")
		if !strings.HasPrefix(path, "/api/v1/telemetry/") && !strings.HasPrefix(path, "/api/v1/detection/") {
			continue
		}
		if method == http.MethodPost {
			continue // the telemetry ingest POSTs are key-authenticated ingest routes
		}
		checked++
		do := func(key string) int {
			rr := httptest.NewRecorder()
			req := httptest.NewRequest(method, filler.Replace(path), strings.NewReader("{}"))
			req.Header.Set("x-bugbarn-api-key", key)
			server.ServeHTTP(rr, req)
			return rr.Code
		}
		if code := do(read); code != http.StatusForbidden {
			t.Errorf("%s with a bound read key = %d, want 403", pattern, code)
		}
		if code := do(full); code == http.StatusForbidden || code == http.StatusUnauthorized {
			t.Errorf("%s with a full-scope key = %d, want it to reach the handler", pattern, code)
		}
	}
	if checked < 6 {
		t.Fatalf("only %d telemetry and detection routes were checked, the route table lost some", checked)
	}
}
