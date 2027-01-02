package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/wiebe-xyz/bugbarn/internal/queue"
	"github.com/wiebe-xyz/bugbarn/internal/writeforward"
)

type fakeCheckInQueue struct {
	items []queue.Item
	err   error
}

func (f *fakeCheckInQueue) Publish(_ context.Context, items []queue.Item) error {
	if f.err != nil {
		return f.err
	}
	f.items = append(f.items, items...)
	return nil
}

func TestReaderQueuesACheckInTheWriterDoesNotTake(t *testing.T) {
	t.Parallel()
	h := newMonitorHarness(t)
	writer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(writer.Close)
	q := &fakeCheckInQueue{}
	h.server.SetWriteForwarder(writeforward.NewProxy(writer.URL))
	h.server.SetCheckInQueue(q)

	rr := h.post("job", h.key, `{"status":"error","message":"boom","interval":"1h","grace":"5m"}`)
	if rr.Code != http.StatusAccepted || len(q.items) != 1 {
		t.Fatalf("beat = %d with %d queued, want 202 and 1: %s", rr.Code, len(q.items), rr.Body)
	}
	raw, err := base64.StdEncoding.DecodeString(q.items[0].BodyBase64)
	if err != nil {
		t.Fatal(err)
	}
	var got queue.CheckIn
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	geo, err := h.store.ProjectBySlug(context.Background(), "geo")
	if err != nil {
		t.Fatal(err)
	}
	want := queue.CheckIn{ProjectID: geo.ID, Slug: "job", Status: "error", Message: "boom", Interval: "1h", Grace: "5m"}
	if got != want || q.items[0].Kind != queue.KindCheckIn || q.items[0].ReceivedAt.IsZero() {
		t.Fatalf("queued %+v %+v, want %+v", q.items[0], got, want)
	}

	// What the writer would refuse is not accepted into the queue; the writer
	// answers for it, here with its 503.
	for _, body := range []string{`{"status":"maybe"}`, `{`, `{"status":"ok","interval":"soon"}`, `{"status":"ok","grace":"soon"}`} {
		if rr := h.post("job", h.key, body); rr.Code != http.StatusServiceUnavailable {
			t.Errorf("%s = %d, want the writer's 503", body, rr.Code)
		}
	}
	if rr := h.post("job", h.other, `{"status":"ok"}`); rr.Code != http.StatusServiceUnavailable {
		t.Errorf("beat without a project = %d, want the writer's 503", rr.Code)
	}
	q.err = errors.New("redis down")
	if rr := h.post("job", h.key, `{"status":"ok"}`); rr.Code != http.StatusServiceUnavailable {
		t.Errorf("beat with the queue down = %d, want the writer's 503", rr.Code)
	}
	if len(q.items) != 1 {
		t.Fatalf("%d queued, want only the first", len(q.items))
	}
}
