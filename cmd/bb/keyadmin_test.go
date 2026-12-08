package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
)

func fileKeyRequest(t *testing.T, h *harness) string {
	t.Helper()
	resp, err := http.Post(h.URL+"/api/v1/setup/default/key-requests", "application/json",
		bytes.NewReader([]byte(`{"label":"admin test"}`)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out struct{ ID string }
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || resp.StatusCode != http.StatusAccepted {
		t.Fatalf("file key request: %d %v", resp.StatusCode, err)
	}
	return out.ID
}

func TestKeyRequestsListApproveDeny(t *testing.T) {
	h := newHarness(t)
	inEmptyDir(t)
	approveID, denyID := fileKeyRequest(t, h), fileKeyRequest(t, h)

	out, err := runCmd(t, cmdKeyRequests)
	if err != nil || !strings.Contains(out, approveID) || !strings.Contains(out, "admin test") {
		t.Fatalf("list: %v\n%s", err, out)
	}
	// An API key may list but never decide.
	if _, err := runCmd(t, cmdKeyRequests, "approve", approveID); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("approve with an API key must be refused: %v", err)
	}

	session, csrf, err := loginWithPassword(t.Context(), h.URL, harnessUser, harnessPassword)
	if err != nil {
		t.Fatal(err)
	}
	useConfig(t, Config{URL: h.URL, Auth: AuthConfig{Type: "session", SessionToken: session, CSRFToken: csrf}})
	out, err = runCmd(t, cmdKeyRequests, "approve", approveID)
	if err != nil || strings.TrimSpace(out) != "approved key request "+approveID {
		t.Fatalf("approve: %v\n%s", err, out)
	}
	out, err = runCmd(t, cmdKeyRequests, "deny", denyID)
	if err != nil || strings.TrimSpace(out) != "denied key request "+denyID {
		t.Fatalf("deny: %v\n%s", err, out)
	}
	if _, err := runCmd(t, cmdKeyRequests, "bogus", denyID); err == nil {
		t.Error("an unknown verb must fail")
	}
	if _, err := runCmd(t, cmdKeyRequests, "approve"); err == nil {
		t.Error("a verb without an id must fail")
	}
}

func TestAPIKeysRevoke(t *testing.T) {
	h := newHarness(t)
	inEmptyDir(t)
	keys, err := h.Store.ListAPIKeys(t.Context())
	if err != nil || len(keys) == 0 {
		t.Fatalf("seeded keys: %v %d", err, len(keys))
	}
	id := keys[0].ID
	out, err := runCmd(t, cmdAPIKeys, "revoke", strconv.FormatInt(id, 10))
	if err != nil || !strings.Contains(out, "revoked api key") {
		t.Fatalf("revoke: %v\n%s", err, out)
	}
}

func TestAPIKeysEnvironment(t *testing.T) {
	h := newHarness(t)
	inEmptyDir(t)
	keys, err := h.Store.ListAPIKeys(t.Context())
	if err != nil || len(keys) == 0 {
		t.Fatalf("seeded keys: %v %d", err, len(keys))
	}
	id := strconv.FormatInt(keys[0].ID, 10)

	session, csrf, err := loginWithPassword(t.Context(), h.URL, harnessUser, harnessPassword)
	if err != nil {
		t.Fatal(err)
	}
	useConfig(t, Config{URL: h.URL, Auth: AuthConfig{Type: "session", SessionToken: session, CSRFToken: csrf}})
	for env, want := range map[string]string{"staging": "bound api key", "": "released"} {
		out, err := runCmd(t, cmdAPIKeys, "env", id, env)
		if err != nil || !strings.Contains(out, want) {
			t.Fatalf("env %q: %v\n%s", env, err, out)
		}
		got, err := h.Store.APIKeyByID(t.Context(), keys[0].ID)
		if err != nil || got.Environment != env {
			t.Fatalf("stored environment = %q (%v), want %q", got.Environment, err, env)
		}
	}
	if _, err := runCmd(t, cmdAPIKeys, "env", id); err == nil {
		t.Error("env without an environment argument must fail")
	}
}

func TestKeyAdminCommandErrors(t *testing.T) {
	inEmptyDir(t)
	srv := newScripted(t, http.StatusInternalServerError, `{}`)
	useConfig(t, apiKeyConfig(srv.URL))
	for name, run := range map[string]func() error{
		"list":   func() error { _, err := runCmd(t, cmdKeyRequests); return err },
		"decide": func() error { _, err := runCmd(t, cmdKeyRequests, "deny", "x"); return err },
		"revoke": func() error { _, err := runCmd(t, cmdAPIKeys, "revoke", "1"); return err },
		"env":    func() error { _, err := runCmd(t, cmdAPIKeys, "env", "1", "staging"); return err },
		"env id": func() error { _, err := runCmd(t, cmdAPIKeys, "env", "x", "staging"); return err },
		"flag":   func() error { _, err := runCmd(t, cmdKeyRequests, "--bogus"); return err },
	} {
		if err := run(); err == nil {
			t.Errorf("%s: a failing server or bad flag must fail the command", name)
		}
	}

	bad := t.TempDir() + "/cli.json"
	if err := os.WriteFile(bad, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BB_CONFIG", bad)
	if _, err := runCmd(t, cmdKeyRequests); err == nil {
		t.Error("list with an unreadable config must fail")
	}
	if _, err := runCmd(t, cmdAPIKeys, "revoke", "1"); err == nil {
		t.Error("revoke with an unreadable config must fail")
	}
	if _, err := runCmd(t, cmdAPIKeys, "env", "1", "staging"); err == nil {
		t.Error("env with an unreadable config must fail")
	}
}
