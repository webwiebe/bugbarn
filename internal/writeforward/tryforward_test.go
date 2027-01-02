package writeforward

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestTryForwardRelaysAnAnswerAndReportsAWriterThatGivesNone(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	writer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/hang":
			<-release
		case "/busy":
			w.WriteHeader(http.StatusServiceUnavailable)
		case "/refused":
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(writer.Close)
	t.Cleanup(func() { close(release) })

	try := func(url, path string, timeout time.Duration) (bool, *httptest.ResponseRecorder) {
		rr := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader("{}"))
		return NewProxy(url).TryForward(rr, req, timeout), rr
	}
	if ok, rr := try(writer.URL, "/refused", 10*time.Second); !ok || rr.Code != http.StatusNotFound {
		t.Errorf("writer answer = %v %d, want it relayed", ok, rr.Code)
	}
	for path, timeout := range map[string]time.Duration{"/busy": 10 * time.Second, "/hang": 50 * time.Millisecond} {
		if ok, rr := try(writer.URL, path, timeout); ok || rr.Body.Len() != 0 {
			t.Errorf("%s = %v %q, want no answer written", path, ok, rr.Body)
		}
	}
	if ok, _ := try("http://127.0.0.1:1", "/", time.Second); ok {
		t.Error("refused connection reported as answered")
	}
	if ok, _ := try("://bad", "/", time.Second); ok {
		t.Error("bad writer URL reported as answered")
	}
}
