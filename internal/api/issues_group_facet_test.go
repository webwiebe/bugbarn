package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/auth"
	"github.com/wiebe-xyz/bugbarn/internal/event"
)

func TestIssueListInAGroupAppliesFacetFilter(t *testing.T) {
	t.Parallel()
	store := mustOpenStore(t)
	defer store.Close()
	ctx := context.Background()
	if _, err := store.CreateGroup(ctx, "Team", "team"); err != nil {
		t.Fatal(err)
	}
	if err := store.AssignProjectToGroup(ctx, "default", "team"); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	for _, host := range []string{"web-01", "web-02"} {
		mustPersistProcessedEvent(t, store, event.ProcessedEvent{
			Fingerprint: "fp-" + host,
			Event: event.Event{
				ReceivedAt: at, ObservedAt: at, Severity: "ERROR", Message: "error on " + host,
				Exception: event.Exception{Type: "Error", Message: "error on " + host},
				Resource:  map[string]any{"host.name": host},
			},
		})
	}
	userAuth, err := auth.NewUserAuthenticator("admin", "change-me", "")
	if err != nil {
		t.Fatal(err)
	}
	server := NewServerWithAuth(nil, store, userAuth, auth.NewSessionManager("test-secret", time.Hour), nil, nil)

	login := httptest.NewRecorder()
	server.ServeHTTP(login, httptest.NewRequest(http.MethodPost, "/api/v1/login", strings.NewReader(`{"username":"admin","password":"change-me"}`)))
	var session *http.Cookie
	for _, c := range login.Result().Cookies() {
		if c.Name == "bugbarn_session" {
			session = c
		}
	}
	if session == nil {
		t.Fatalf("login gave no session cookie: %d %q", login.Code, login.Body.String())
	}

	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/issues?host.name=web-01", nil)
	req.AddCookie(session)
	req.Header.Set("X-BugBarn-Group", "team")
	server.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d body=%q", rr.Code, rr.Body.String())
	}
	var body struct {
		Issues []struct {
			Title string `json:"title"`
		} `json:"issues"`
	}
	decodeResponse(t, rr, &body)
	if len(body.Issues) != 1 || body.Issues[0].Title != "Error: error on web-01" {
		t.Fatalf("group list filtered by host.name=web-01 = %+v, want the web-01 issue only", body.Issues)
	}
}
