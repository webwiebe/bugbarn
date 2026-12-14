package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wiebe-xyz/bugbarn/internal/api"
	"github.com/wiebe-xyz/bugbarn/internal/auth"
	"github.com/wiebe-xyz/bugbarn/internal/config"
	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/storage"
)

// The runtime-config endpoint is public, so the dashboard only ever gets an
// ingest key.
func TestShareSelfReportKeyOnlySharesAnIngestKey(t *testing.T) {
	store, err := storage.Open(filepath.Join(t.TempDir(), "bugbarn.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	for name, scope := range map[string]string{"ingest": domain.APIKeyScopeIngest, "full": domain.APIKeyScopeFull} {
		sum := sha256.Sum256([]byte(name + "-secret"))
		if _, err := store.CreateAPIKey(context.Background(), name, store.DefaultProjectID(),
			hex.EncodeToString(sum[:]), scope); err != nil {
			t.Fatal(err)
		}
	}
	authorizer := auth.New("").WithDBIdentityLookup(store.LookupAPIKeySHA256, nil)

	runtimeConfig := func(key, endpoint string) string {
		server := api.NewServer(nil, store, nil)
		cfg := config.Config{Self: config.SelfReport{Endpoint: endpoint, APIKey: key, Project: "bugbarn"}, Environment: "staging"}
		shareSelfReportKey(context.Background(), server, authorizer, cfg, slog.New(slog.DiscardHandler))
		rr := httptest.NewRecorder()
		server.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/v1/runtime-config", nil))
		return rr.Body.String()
	}

	shared := runtimeConfig("ingest-secret", "https://bugbarn.test")
	for _, want := range []string{"ingest-secret", `"environment":"staging"`} {
		if !strings.Contains(shared, want) {
			t.Errorf("runtime-config %s lacks %s", shared, want)
		}
	}
	for name, body := range map[string]string{
		"full key":          runtimeConfig("full-secret", "https://bugbarn.test"),
		"unknown key":       runtimeConfig("nobody-secret", "https://bugbarn.test"),
		"no self reporting": runtimeConfig("ingest-secret", ""),
	} {
		if strings.Contains(body, "-secret") {
			t.Errorf("%s: runtime-config leaks the key: %s", name, body)
		}
	}
}
