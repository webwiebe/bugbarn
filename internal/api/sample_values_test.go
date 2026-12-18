package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFormExampleValuesAreRefused(t *testing.T) {
	t.Parallel()

	store := mustOpenStore(t)
	defer store.Close()
	server := NewServer(nil, store, nil)

	post := func(path, body string) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		server.ServeHTTP(rr, req)
		return rr
	}

	cases := []struct {
		name, path, body string
		want             int
	}{
		{"release with the example commit", "/api/v1/releases", `{"name":"v9","environment":"production","commitSha":"abc123"}`, http.StatusBadRequest},
		{"release with the example url", "/api/v1/releases", `{"name":"v9","environment":"production","url":"https://example.com/release-notes"}`, http.StatusBadRequest},
		{"release with empty optional fields", "/api/v1/releases", `{"name":"v9","environment":"production","commitSha":"","url":""}`, http.StatusOK},
		{"alert with the example email", "/api/v1/alerts", `{"name":"a","condition":"new_issue","email_to":"you@example.com"}`, http.StatusBadRequest},
		{"alert with the example webhook", "/api/v1/alerts", "{\"name\":\"a\",\"condition\":\"new_issue\",\"webhook_url\":\"https://hooks.slack.com/…\"}", http.StatusBadRequest},
		{"alert with empty delivery fields", "/api/v1/alerts", `{"name":"a","condition":"new_issue","email_to":"","webhook_url":""}`, http.StatusOK},
	}
	for _, tc := range cases {
		if rr := post(tc.path, tc.body); rr.Code != tc.want {
			t.Errorf("%s: status = %d, want %d, body=%q", tc.name, rr.Code, tc.want, rr.Body.String())
		}
	}
}
