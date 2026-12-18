package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/auth"
	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/ingest"
	"github.com/wiebe-xyz/bugbarn/internal/spool"
)

// A key made from the dashboard is shown once, stored as a hash, and never
// listed with its value.
func TestCreateAPIKeyShowsValueOnce(t *testing.T) {
	t.Parallel()

	store := mustOpenStore(t)
	defer store.Close()
	ctx := t.Context()
	home, err := store.ProjectBySlug(ctx, "default")
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("admin-secret"))
	if _, err := store.CreateAPIKey(ctx, "admin", home.ID, hex.EncodeToString(sum[:]), domain.APIKeyScopeFull); err != nil {
		t.Fatal(err)
	}
	eventSpool, err := spool.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer eventSpool.Close()
	authorizer := auth.New("").WithDBIdentityLookup(store.LookupAPIKeySHA256, nil)
	userAuth, _ := auth.NewUserAuthenticator("admin", "pass", "")
	server := NewServerWithAuth(ingest.NewHandler(authorizer, eventSpool, 1<<20), store,
		userAuth, auth.NewSessionManager("secret", time.Hour), nil, nil)
	do := func(key, method, path, body string) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("x-bugbarn-api-key", key)
		req.Header.Set("Content-Type", "application/json")
		server.ServeHTTP(rr, req)
		return rr
	}

	for name, body := range map[string]string{
		"no name":       `{"project":"default"}`,
		"blank name":    `{"name":"  ","project":"default"}`,
		"long name":     `{"name":"` + strings.Repeat("a", 81) + `","project":"default"}`,
		"bad scope":     `{"name":"x","project":"default","scope":"root"}`,
		"not json":      `nope`,
		"unknown scope": `{"name":"x","project":"default","scope":"admin"}`,
	} {
		if rr := do("admin-secret", http.MethodPost, "/api/v1/apikeys", body); rr.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400, body %s", name, rr.Code, rr.Body.String())
		}
	}
	if rr := do("admin-secret", http.MethodPost, "/api/v1/apikeys", `{"name":"x","project":"nope"}`); rr.Code != http.StatusNotFound {
		t.Errorf("unknown project: status %d, want 404", rr.Code)
	}

	rr := do("admin-secret", http.MethodPost, "/api/v1/apikeys", `{"name":" web ","project":"default","scope":"ingest"}`)
	if rr.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rr.Code, rr.Body.String())
	}
	var created struct {
		ID    int64  `json:"id"`
		Name  string `json:"name"`
		Scope string `json:"scope"`
		Key   string `json:"key"`
		Hint  string `json:"hint"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Name != "web" || created.Scope != "ingest" || len(created.Key) != 64 {
		t.Fatalf("created = %+v", created)
	}

	if want := created.Key[:4] + "…" + created.Key[60:]; created.Hint != want {
		t.Errorf("hint = %q, want %q", created.Hint, want)
	}
	list := do("admin-secret", http.MethodGet, "/api/v1/apikeys", "")
	if !strings.Contains(list.Body.String(), `"hint":"`+created.Hint+`"`) {
		t.Errorf("the listing lacks the hint: %s", list.Body.String())
	}
	if strings.Contains(list.Body.String(), created.Key) {
		t.Errorf("the listing shows the key value: %s", list.Body.String())
	}
	if !strings.Contains(list.Body.String(), `"name":"web"`) {
		t.Errorf("the listing lacks the new key: %s", list.Body.String())
	}
	stored, err := store.APIKeyByID(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := sha256.Sum256([]byte(created.Key))
	if stored.KeySHA256 != hex.EncodeToString(want[:]) {
		t.Errorf("stored hash %q is not sha256 of the key", stored.KeySHA256)
	}
	// The new ingest key works for ingest and cannot create keys.
	if rr := do(created.Key, http.MethodPost, "/api/v1/apikeys", `{"name":"y","project":"default"}`); rr.Code != http.StatusForbidden {
		t.Errorf("ingest key creating a key: %d, want 403", rr.Code)
	}
	// Revoke it again.
	if rr := do("admin-secret", http.MethodDelete, "/api/v1/apikeys/"+strconv.FormatInt(created.ID, 10), ""); rr.Code != http.StatusOK {
		t.Errorf("delete: %d", rr.Code)
	}
}
