package writeforward

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A reader that restarts with records on disk must count them as pending: the
// drain takes a record off the count as it forwards it, and a count that started
// at zero went negative (row 17, lead 10).
func TestPendingStartsAtTheBacklogAfterARestart(t *testing.T) {
	dir := t.TempDir()
	first, err := NewSpool(dir, "http://writer.invalid", 1<<20, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		spoolRecord(t, first)
	}
	_ = first.Close()

	second, err := NewSpool(dir, "http://writer.invalid", 1<<20, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = second.Close() })
	if got := second.Pending(); got != 3 {
		t.Fatalf("pending after a restart = %d, want 3", got)
	}
	second.sink = &failAfterSink{ok: 3}
	if err := second.DrainOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := second.Pending(); got != 0 {
		t.Errorf("pending after the drain = %d, want 0", got)
	}
}

// The drain reads the spool in batches, so a backlog is never decoded whole.
func TestDrainReadsTheBacklogInBatches(t *testing.T) {
	sf := newTestSpool(t, "http://writer.invalid")
	total := drainBatchRecords*2 + 7
	for i := 0; i < total; i++ {
		spoolRecord(t, sf)
	}
	recs, _, err := readRecordsLimit(sf.path, 0, drainBatchRecords)
	if err != nil || len(recs) != drainBatchRecords {
		t.Fatalf("one read returned %d records, %v; want %d", len(recs), err, drainBatchRecords)
	}
	sink := &failAfterSink{ok: total}
	sf.sink = sink
	if err := sf.DrainOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(sink.sent) != total {
		t.Errorf("forwarded %d records, want %d", len(sink.sent), total)
	}
}

// Past the backlog cap the reader refuses with the retryable 429 instead of
// growing the file without bound while the writer is away.
func TestForwardRefusesPastTheBacklogCap(t *testing.T) {
	sf := newTestSpool(t, "http://writer.invalid")
	spoolRecord(t, sf)
	info, err := sf.file.Stat()
	if err != nil {
		t.Fatal(err)
	}
	sf.maxBacklog = info.Size() + 1

	spoolRecord(t, sf) // still under the cap when it arrives
	req := httptest.NewRequest(http.MethodPost, "/api/v1/events", strings.NewReader(`{"message":"boom"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	sf.Forward(rec, req)
	if rec.Code != http.StatusTooManyRequests || !strings.Contains(rec.Body.String(), "spool_full") {
		t.Fatalf("Forward past the cap = %d %q, want 429 spool_full", rec.Code, rec.Body.String())
	}

	// Draining frees room.
	sf.sink = &failAfterSink{ok: 10}
	if err := sf.DrainOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	sf.maxBacklog = info.Size() * 2
	spoolRecord(t, sf)
}
