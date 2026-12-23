package api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/oidctest"
)

// browserCallback is a callback navigation: it sends the Accept header a
// browser sends.
func browserCallback(path string, cookies ...*http.Cookie) *http.Request {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	for _, c := range cookies {
		req.AddCookie(c)
	}
	return req
}

func locationOf(t *testing.T, rr *httptest.ResponseRecorder) *url.URL {
	t.Helper()
	if rr.Code != http.StatusFound {
		t.Fatalf("status %d, want 302, body %q", rr.Code, rr.Body.String())
	}
	loc, err := url.Parse(rr.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func TestStaleCallbackRestartsSignInOnce(t *testing.T) {
	server, _, _ := newOIDCServer(t)
	_, cookies := startOIDCLogin(t, server, "?return_to=%2Fapp%2F%23%2Fissues")

	// First stale callback: sign-in restarts and keeps the wanted page.
	rr := httptest.NewRecorder()
	server.ServeHTTP(rr, browserCallback("/api/v1/oidc/callback?code=c&state=stale", cookies...))
	loc := locationOf(t, rr)
	if loc.Path != "/api/v1/oidc/login" || loc.Query().Get("return_to") != "/app/#/issues" {
		t.Fatalf("first failure -> %s, want a restart that keeps the page", loc)
	}
	retry := cookieValue(rr.Result().Cookies(), oidcRetryCookie)
	if retry == "" {
		t.Fatal("no retry cookie set")
	}

	// Second stale callback with the retry cookie: the sign-in page, no loop.
	rr = httptest.NewRecorder()
	again := append([]*http.Cookie{{Name: oidcRetryCookie, Value: retry}}, cookies...)
	server.ServeHTTP(rr, browserCallback("/api/v1/oidc/callback?code=c&state=stale", again...))
	loc = locationOf(t, rr)
	if loc.Path != "/app/" || loc.Query().Get("oidc_error") != "expired" {
		t.Fatalf("second failure -> %s, want /app/?oidc_error=expired", loc)
	}
	if cookieValue(rr.Result().Cookies(), oidcRetryCookie) != "" {
		t.Error("retry cookie must be cleared on the final failure")
	}
}

func TestStaleCallbackWithSessionGoesToThePage(t *testing.T) {
	server, _, store := newOIDCServer(t)
	session := insertSessionCookie(t, store, domain.WebSession{Username: "alice", AuthMethod: domain.WebSessionAuthLocal})
	_, cookies := startOIDCLogin(t, server, "?return_to=%2Fapp%2F%23%2Flogs")
	rr := httptest.NewRecorder()
	server.ServeHTTP(rr, browserCallback("/api/v1/oidc/callback?code=c&state=stale", append(cookies, session)...))
	loc := locationOf(t, rr)
	if loc.String() != "/app/#/logs" {
		t.Fatalf("stale callback with a session -> %s, want the wanted page, no error", loc)
	}
}

func TestStaleCallbackKeepsPlainAnswerForAPIClients(t *testing.T) {
	server, _, _ := newOIDCServer(t)
	_, cookies := startOIDCLogin(t, server, "")
	req := httptest.NewRequest(http.MethodGet, "/api/v1/oidc/callback?code=c&state=stale", nil)
	req.Header.Set("Accept", "application/json")
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rr := httptest.NewRecorder()
	server.ServeHTTP(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("API client got %d, want 400", rr.Code)
	}
}

func TestBrowserCallbackFailuresEndOnTheSignInPage(t *testing.T) {
	server, idp, _ := newOIDCServer(t)
	cases := map[string]struct {
		query, drop, want string
	}{
		"missing code":  {query: "", drop: "", want: "failed"},
		"missing nonce": {query: "?code=c", drop: oidcNonceCookie, want: "expired"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			authorize, cookies := startOIDCLogin(t, server, "")
			path := "/api/v1/oidc/callback" + tc.query
			sep := "?"
			if tc.query != "" {
				sep = "&"
			}
			path += sep + "state=" + url.QueryEscape(authorize.Query().Get("state"))
			var kept []*http.Cookie
			for _, c := range cookies {
				if c.Name != tc.drop {
					kept = append(kept, c)
				}
			}
			rr := httptest.NewRecorder()
			server.ServeHTTP(rr, browserCallback(path, kept...))
			loc := locationOf(t, rr)
			if tc.want == "expired" {
				// a missing nonce is a stale flow: it restarts once first.
				if loc.Path != "/api/v1/oidc/login" {
					t.Fatalf("-> %s, want a restart", loc)
				}
				return
			}
			if loc.Path != "/app/" || loc.Query().Get("oidc_error") != tc.want {
				t.Fatalf("-> %s, want /app/?oidc_error=%s", loc, tc.want)
			}
		})
	}

	t.Run("failed exchange", func(t *testing.T) {
		authorize, cookies := startOIDCLogin(t, server, "")
		idp.SetTokenHandler(func(w http.ResponseWriter, _ *http.Request) {
			oidctest.WriteTokenError(w, http.StatusBadRequest, "invalid_grant")
		})
		rr := httptest.NewRecorder()
		server.ServeHTTP(rr, browserCallback("/api/v1/oidc/callback?code=bad&state="+url.QueryEscape(authorize.Query().Get("state")), cookies...))
		loc := locationOf(t, rr)
		if loc.Path != "/app/" || loc.Query().Get("oidc_error") != "failed" {
			t.Fatalf("-> %s, want /app/?oidc_error=failed", loc)
		}
	})
}

func TestProviderTextNeverReachesTheURL(t *testing.T) {
	server, _, _ := newOIDCServer(t)
	authorize, cookies := startOIDCLogin(t, server, "")
	rr := httptest.NewRecorder()
	server.ServeHTTP(rr, browserCallback("/api/v1/oidc/callback?error=%3Cscript%3E&error_description=evil&state="+url.QueryEscape(authorize.Query().Get("state")), cookies...))
	loc := locationOf(t, rr)
	if loc.Query().Get("oidc_error") != "failed" || loc.Query().Get("error_description") != "" {
		t.Fatalf("-> %s, want only the fixed code", loc)
	}
}

func TestForeignReturnPathStaysOnTheSite(t *testing.T) {
	server, _, _ := newOIDCServer(t)
	_, cookies := startOIDCLogin(t, server, "?return_to=https%3A%2F%2Fevil.example%2F")
	rr := httptest.NewRecorder()
	server.ServeHTTP(rr, browserCallback("/api/v1/oidc/callback?code=c&state=stale", cookies...))
	loc := locationOf(t, rr)
	if loc.Path != "/api/v1/oidc/login" || loc.Host != "" || loc.Query().Get("return_to") != "" {
		t.Fatalf("-> %s, want a local restart with no foreign return path", loc)
	}
}

func TestSanitizeReturnToRejectsHostEscapes(t *testing.T) {
	for _, raw := range []string{"/\t/host", "/\n/host", "//host", `/\host`, `/\\host`, "/\x00/host", "https://host/", "host"} {
		if got := sanitizeReturnTo(raw); got != "/" {
			t.Errorf("sanitizeReturnTo(%q) = %q, want /", raw, got)
		}
	}
	for _, raw := range []string{"/", "/app/issues?x=1", "/%09/host"} {
		if got := sanitizeReturnTo(raw); got != raw {
			t.Errorf("sanitizeReturnTo(%q) = %q, want it kept", raw, got)
		}
	}
}
