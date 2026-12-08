package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// reported runs a command line and returns how many errors it reported.
func reported(t *testing.T, args ...string) int {
	t.Helper()
	count := 0
	old := captureError
	captureError = func(error) { count++ }
	t.Cleanup(func() { captureError = old })
	code := 0
	quiet(t, func() { code = runCommand(append([]string{"bb"}, args...)) })
	if code == 0 {
		t.Fatalf("bb %v succeeded, the case needs a failure", args)
	}
	return count
}

// The mistakes below were all filed as errors in the bb-cli project.
func TestCallerMistakesAreNotReported(t *testing.T) {
	newHarness(t)
	inEmptyDir(t)
	for name, args := range map[string][]string{
		"unknown flag":      {"issues", "--no-color"},
		"missing argument":  {"issue"},
		"unknown project":   {"issues", "--project", "nope"},
		"limit too high":    {"issues", "--limit", "9999"},
		"issue not found":   {"issue", "NOPE-1"},
		"resolve not found": {"resolve", "NOPE-1"},
	} {
		if n := reported(t, args...); n != 0 {
			t.Errorf("%s: reported %d errors, want 0", name, n)
		}
	}
}

func TestServerAndTransportFaultsAreReported(t *testing.T) {
	inEmptyDir(t)
	answer := func(status int, body string) string {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}))
		t.Cleanup(srv.Close)
		return srv.URL
	}
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()

	cases := []struct {
		name string
		url  string
		args []string
	}{
		{"5xx", answer(http.StatusInternalServerError, "boom"), []string{"issue", "BUG-1"}},
		{"no connection", closed.URL, []string{"issue", "BUG-1"}},
		{"unreadable project list", answer(http.StatusOK, "<html>"), []string{"issues", "--project", "p"}},
		{"change not applied", answer(http.StatusOK, `{"issue":{"status":"unresolved"}}`), []string{"mute", "BUG-1"}},
		{"5xx on the log stream", answer(http.StatusBadGateway, ""), []string{"logs", "-f"}},
		{"5xx on a key request", answer(http.StatusBadGateway, ""),
			[]string{"key-request", "p", "--label", "l", "--output-secret"}},
	}
	for _, tc := range cases {
		useConfig(t, Config{URL: tc.url, Auth: AuthConfig{Type: "apikey", APIKey: "k"}})
		if n := reported(t, tc.args...); n != 1 {
			t.Errorf("%s: reported %d errors, want 1", tc.name, n)
		}
	}
}

func TestTelemetryEnvironment(t *testing.T) {
	old := Version
	t.Cleanup(func() { Version = old })

	t.Setenv("BUGBARN_ENVIRONMENT", "")
	Version = "dev"
	if got := telemetryEnvironment(); got != "dev" {
		t.Errorf("local build = %q, want dev", got)
	}
	Version = "v1.2.3"
	if got := telemetryEnvironment(); got != "production" {
		t.Errorf("released build = %q, want production", got)
	}
	t.Setenv("BUGBARN_ENVIRONMENT", "staging")
	if got := telemetryEnvironment(); got != "staging" {
		t.Errorf("with the variable = %q, want staging", got)
	}
}
