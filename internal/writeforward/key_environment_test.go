package writeforward

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wiebe-xyz/bugbarn/internal/queue"
)

// Queue items carry no key, so the reader stamps the bound environment when it
// publishes (#282).
func TestRedisSpoolStampsTheKeyEnvironment(t *testing.T) {
	sf, q := newTestRedisForwarder(t)
	sf.SetEnvironmentResolver(func(_ context.Context, key string) (string, error) {
		if key == "bound" {
			return "staging", nil
		}
		return "", nil
	})

	send := func(path, key, body string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(apiKeyHeader, key)
		req.Header.Set(projectHeader, "svc")
		rec := httptest.NewRecorder()
		sf.Forward(rec, req)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("%s: status %d %s", path, rec.Code, rec.Body.String())
		}
	}
	send("/api/v1/events", "bound", `{"message":"e","attributes":{"environment":"dev"}}`)
	send("/api/v1/logs", "bound", `{"logs":[{"message":"l"}]}`)
	send("/api/v1/alertmanager", "bound", `{"alerts":[{"labels":{"alertname":"A"},"annotations":{"summary":"s"}}]}`)
	send("/api/v1/events", "other", `{"message":"e","attributes":{"environment":"dev"}}`)

	if err := sf.DrainOnce(context.Background()); err != nil {
		t.Fatalf("DrainOnce: %v", err)
	}
	var bodies []string
	for len(bodies) < 4 {
		items, err := q.Consume(context.Background())
		if err != nil || len(items) == 0 {
			t.Fatalf("Consume after %d items: %v", len(bodies), err)
		}
		for _, item := range items {
			body, err := base64.StdEncoding.DecodeString(item.BodyBase64)
			if err != nil {
				t.Fatal(err)
			}
			bodies = append(bodies, string(body))
		}
	}
	for i, body := range bodies[:3] {
		if !strings.Contains(body, `"environment":"staging"`) || strings.Contains(body, `"dev"`) {
			t.Errorf("item %d = %s, want environment staging", i, body)
		}
	}
	if bodies[3] != `{"message":"e","attributes":{"environment":"dev"}}` {
		t.Errorf("unbound key: body = %s, want it as sent", bodies[3])
	}
}

// A failed lookup must not publish the record unstamped.
func TestStampEnvironmentReportsAFailedLookup(t *testing.T) {
	sf, _ := newTestRedisForwarder(t)
	want := errors.New("store busy")
	sf.SetEnvironmentResolver(func(context.Context, string) (string, error) { return "", want })

	for _, rec := range []spooledRequest{
		{Path: "/api/v1/events", BodyBase64: base64.StdEncoding.EncodeToString([]byte(`{"message":"e"}`))},
		{Path: "/api/v1/alertmanager", BodyBase64: base64.StdEncoding.EncodeToString(
			[]byte(`{"alerts":[{"labels":{"alertname":"A"}}]}`))},
	} {
		if err := sf.sink.send(context.Background(), rec); !errors.Is(err, want) {
			t.Errorf("%s: err = %v, want the lookup error", rec.Path, err)
		}
	}
	// Telemetry kinds carry no environment, so no lookup happens for them.
	body, err := sf.sink.(*queueSink).stampEnvironment(context.Background(), spooledRequest{BodyBase64: "eA=="}, queue.KindSecurity)
	if err != nil || body != "eA==" {
		t.Errorf("security: %q %v", body, err)
	}
}

func TestStampEnvironmentKeepsACorruptRecord(t *testing.T) {
	sf, _ := newTestRedisForwarder(t)
	sf.SetEnvironmentResolver(func(context.Context, string) (string, error) { return "staging", nil })
	body, err := sf.sink.(*queueSink).stampEnvironment(context.Background(), spooledRequest{BodyBase64: "%%%"}, queue.KindEvent)
	if err != nil || body != "%%%" {
		t.Errorf("corrupt record: %q %v", body, err)
	}
}
