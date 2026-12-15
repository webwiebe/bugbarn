package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/auth"
	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/ingest"
)

func analyticsTestServer(t *testing.T) (*Server, func()) {
	t.Helper()
	store := mustOpenStore(t)
	userAuth, _ := auth.NewUserAuthenticator("admin", "pass", "")
	server := NewServerWithAuth(ingest.NewHandler(auth.New(""), nil, 1<<20), store, userAuth,
		auth.NewSessionManager("secret", time.Hour), nil, nil)
	return server, func() { store.Close() }
}

// A page view that names a project the store cannot resolve is a retryable
// error. It used to fall back to the default project and count there.
func TestPageViewWithAnUnresolvableProjectIsRetryable(t *testing.T) {
	t.Parallel()
	server, closeStore := analyticsTestServer(t)
	closeStore()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/analytics/collect", strings.NewReader(`{"pathname":"/x"}`))
	req.Header.Set("X-BugBarn-Project", "anything")
	rr := httptest.NewRecorder()
	server.collectPageView(rr, req)
	if rr.Code != http.StatusServiceUnavailable || rr.Header().Get("Retry-After") == "" {
		t.Fatalf("got %d retry-after %q, want 503 with Retry-After", rr.Code, rr.Header().Get("Retry-After"))
	}
}

// A page view that names a project the store can resolve is filed under it.
func TestPageViewNamingAProjectIsAccepted(t *testing.T) {
	t.Parallel()
	server, closeStore := analyticsTestServer(t)
	defer closeStore()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/analytics/collect", strings.NewReader(`{"pathname":"/x"}`))
	req.Header.Set("X-BugBarn-Project", "site")
	rr := httptest.NewRecorder()
	server.collectPageView(rr, req)
	if rr.Code != http.StatusAccepted {
		t.Fatalf("got %d, want 202", rr.Code)
	}
}

// The analytics reads take the project the pipeline resolved, and a request
// with no project falls back to the default one.
func TestAnalyticsReadUsesTheResolvedProject(t *testing.T) {
	t.Parallel()
	server, closeStore := analyticsTestServer(t)
	defer closeStore()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/analytics/overview", nil)
	req.Header.Set("X-BugBarn-Project", "named")
	req = req.WithContext(domain.WithProjectID(req.Context(), 42))
	if got := server.resolveAnalyticsProjectID(req); got != 42 {
		t.Errorf("resolved project %d, want the pipeline's 42", got)
	}
	bare := httptest.NewRequest(http.MethodGet, "/api/v1/analytics/overview", nil)
	if got := server.resolveAnalyticsProjectID(bare); got != server.projects.DefaultProjectID() {
		t.Errorf("no project: got %d, want the default", got)
	}
}
