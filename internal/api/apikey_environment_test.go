package api

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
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

// A bound key puts its environment on events and logs over whatever the sender
// wrote (#282), and only a full key or a session may bind one.
func TestAPIKeyEnvironmentBindsIngest(t *testing.T) {
	t.Parallel()

	store := mustOpenStore(t)
	defer store.Close()
	ctx := context.Background()
	home, err := store.ProjectBySlug(ctx, "default")
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]int64{}
	addKey := func(name, scope string) string {
		plain := name + "-secret"
		sum := sha256.Sum256([]byte(plain))
		key, err := store.CreateAPIKey(ctx, name, home.ID, hex.EncodeToString(sum[:]), scope)
		if err != nil {
			t.Fatal(err)
		}
		ids[name] = key.ID
		return plain
	}
	full := addKey("full", domain.APIKeyScopeFull)
	sender := addKey("sender", domain.APIKeyScopeIngest)

	dir := t.TempDir()
	eventSpool, err := spool.New(dir)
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
	envPath := "/api/v1/apikeys/" + strconv.FormatInt(ids["sender"], 10) + "/environment"

	for name, c := range map[string]struct {
		key, path, body string
		want            int
	}{
		"ingest key":  {sender, envPath, `{"environment":"staging"}`, http.StatusForbidden},
		"bad name":    {full, envPath, `{"environment":"not a name!"}`, http.StatusBadRequest},
		"no field":    {full, envPath, `{}`, http.StatusBadRequest},
		"not json":    {full, envPath, `nope`, http.StatusBadRequest},
		"bad id":      {full, "/api/v1/apikeys/x/environment", `{"environment":"a"}`, http.StatusBadRequest},
		"unknown key": {full, "/api/v1/apikeys/9999/environment", `{"environment":"a"}`, http.StatusNotFound},
	} {
		if rr := do(c.key, http.MethodPut, c.path, c.body); rr.Code != c.want {
			t.Errorf("%s: status %d, want %d, body %s", name, rr.Code, c.want, rr.Body.String())
		}
	}
	if rr := do(full, http.MethodPut, envPath, `{"environment":"staging"}`); rr.Code != http.StatusOK {
		t.Fatalf("bind: %d %s", rr.Code, rr.Body.String())
	}
	if rr := do(full, http.MethodGet, "/api/v1/apikeys", ""); !strings.Contains(rr.Body.String(), `"environment":"staging"`) {
		t.Errorf("list does not show the binding: %s", rr.Body.String())
	}

	rr := do(sender, http.MethodPost, "/api/v1/events", `{"message":"boom","attributes":{"environment":"dev"}}`)
	if rr.Code != http.StatusAccepted {
		t.Fatalf("event: %d %s", rr.Code, rr.Body.String())
	}
	records, err := spool.ReadRecords(spool.Path(dir))
	if err != nil || len(records) != 1 {
		t.Fatalf("spool: %v %d", err, len(records))
	}
	body, err := base64.StdEncoding.DecodeString(records[0].BodyBase64)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `"environment":"staging"`) || strings.Contains(string(body), `"dev"`) {
		t.Errorf("spooled event = %s, want environment staging", body)
	}

	rr = do(sender, http.MethodPost, "/api/v1/logs", `{"logs":[{"message":"hi","environment":"dev"}]}`)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("log: %d %s", rr.Code, rr.Body.String())
	}
	var env string
	if err := store.DB().QueryRowContext(ctx,
		`SELECT json_extract(data_json, '$.environment') FROM log_entries WHERE message = 'hi'`).Scan(&env); err != nil {
		t.Fatal(err)
	}
	if env != "staging" {
		t.Errorf("log environment = %q, want staging", env)
	}
}
