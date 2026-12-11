package api

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/auth"
	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/ingest"
)

// A signed-in request that carries no API key is let in by its session, so it
// is no refused key. A key that is presented and fails is still reported.
func TestOnlyARefusedKeyIsLoggedAsDenied(t *testing.T) {
	cases := []struct {
		name     string
		session  bool
		key      string
		wantCode int
		wantLog  bool
	}{
		{name: "session without a key", session: true, wantCode: http.StatusOK},
		{name: "session with a wrong key", session: true, key: "wrong", wantCode: http.StatusOK, wantLog: true},
		{name: "no session and no key", wantCode: http.StatusUnauthorized, wantLog: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := mustOpenStore(t)
			t.Cleanup(func() { store.Close() })
			var logs bytes.Buffer
			prev := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
			handler := ingest.NewHandler(auth.New("secret"), nil, 1024)
			slog.SetDefault(prev)
			userAuth, err := auth.NewUserAuthenticator("admin", "change-me", "")
			if err != nil {
				t.Fatal(err)
			}
			sessions := auth.NewSessionManager("test-secret", 12*time.Hour)
			server := NewServerWithAuth(handler, store, userAuth, sessions, nil, nil)

			req := httptest.NewRequest(http.MethodGet, "/api/v1/issues", nil)
			if tc.session {
				req.AddCookie(insertSessionCookie(t, store, domain.WebSession{
					Username: "admin", AuthMethod: domain.WebSessionAuthLocal,
				}))
			}
			if tc.key != "" {
				req.Header.Set(auth.HeaderAPIKey, tc.key)
			}
			rr := httptest.NewRecorder()
			server.ServeHTTP(rr, req)

			if rr.Code != tc.wantCode {
				t.Fatalf("status = %d, want %d, body %q", rr.Code, tc.wantCode, rr.Body.String())
			}
			if got := strings.Contains(logs.String(), "ingest api key denied"); got != tc.wantLog {
				t.Fatalf("denied key logged = %v, want %v, logs %q", got, tc.wantLog, logs.String())
			}
		})
	}
}
