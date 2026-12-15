package api

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/auth"
	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/ingest"
	"github.com/wiebe-xyz/bugbarn/internal/oidctest"
)

// An OIDC-only deployment has no local users, and the backup route used to skip
// its session check there, so any API key (even a read key bound to one project)
// downloaded the whole database. Only a signed-in session may.
func TestDBBackupOnAnOIDCOnlyDeploymentNeedsASession(t *testing.T) {
	t.Parallel()

	store := mustOpenStore(t)
	defer store.Close()
	ctx := t.Context()

	home, err := store.ProjectBySlug(ctx, "default")
	if err != nil {
		t.Fatal(err)
	}
	addKey := func(name, scope string) string {
		plain := name + "-secret"
		sum := sha256.Sum256([]byte(plain))
		if _, err := store.CreateAPIKey(ctx, name, home.ID, hex.EncodeToString(sum[:]), scope); err != nil {
			t.Fatal(err)
		}
		return plain
	}
	readKey := addKey("home-read", domain.APIKeyScopeRead)
	fullKey := addKey("home-full", domain.APIKeyScopeFull)
	ingestKey := addKey("home-ingest", domain.APIKeyScopeIngest)

	idp, err := oidctest.New("bugbarn-test")
	if err != nil {
		t.Fatal(err)
	}
	defer idp.Close()

	noLocalUsers, err := auth.NewUserAuthenticator("", "", "")
	if err != nil {
		t.Fatal(err)
	}
	authorizer := auth.New("").WithDBLookup(store.ValidAPIKeySHA256, store.TouchAPIKey)
	server := NewServerWithAuth(ingest.NewHandler(authorizer, nil, 1<<20), store, noLocalUsers,
		auth.NewSessionManager("test-secret", time.Hour), nil, nil)
	server.SetOIDCClient(auth.NewOIDCClient(auth.OIDCConfig{
		Issuer:       idp.Issuer(),
		ClientID:     "bugbarn-test",
		ClientSecret: "sek",
		RedirectURL:  "http://bugbarn.example.com/api/v1/oidc/callback",
	}))
	dbFile := filepath.Join(t.TempDir(), "bugbarn.db")
	if err := os.WriteFile(dbFile, []byte("SQLite format 3\x00fake"), 0o600); err != nil {
		t.Fatal(err)
	}
	server.SetDBPath(dbFile)

	get := func(mutate func(*http.Request)) int {
		rr := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/internal/v1/db-backup", http.NoBody)
		mutate(req)
		server.ServeHTTP(rr, req)
		return rr.Code
	}

	if got := get(func(*http.Request) {}); got != http.StatusUnauthorized {
		t.Errorf("no credentials = %d, want 401", got)
	}
	for name, key := range map[string]string{"read key": readKey, "full key": fullKey, "ingest key": ingestKey} {
		if got := get(func(r *http.Request) { r.Header.Set("x-bugbarn-api-key", key) }); got != http.StatusForbidden {
			t.Errorf("%s = %d, want 403", name, got)
		}
	}
	cookie := insertSessionCookie(t, store, domain.WebSession{
		Username: "alice", AuthMethod: domain.WebSessionAuthOIDC, IdpSub: "sub-1", IdpSid: "sid-1",
		AccessExpiresAt: time.Now().Add(time.Hour),
	})
	if got := get(func(r *http.Request) { r.AddCookie(cookie) }); got != http.StatusOK {
		t.Errorf("signed-in session = %d, want 200", got)
	}
}
