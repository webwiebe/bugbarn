package writeforward

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/wiebe-xyz/bugbarn/internal/spool"
)

const spooledLine = `{"receivedAt":"2026-01-01T00:00:00Z","method":"POST","path":"/api/v1/events","bodyBase64":""}` + "\n"

// The drain loop reads while requests are being appended, so a read can end in
// the middle of a line. That line belongs to the next read (bugbarn#296).
func TestReadersLeaveAnUnfinishedLineForTheNextRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "spool.ndjson")
	half := len(spooledLine) / 2
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	write(spooledLine + spooledLine[:half])
	recs, end, err := readRecords(path, 0)
	if err != nil || len(recs) != 1 || end != int64(len(spooledLine)) {
		t.Fatalf("readRecords = %d records, end %d, %v; want 1, %d", len(recs), end, err, len(spooledLine))
	}
	entries, err := spool.ReadRecordsFrom(path, 0)
	if err != nil || len(entries) != 1 || entries[0].EndOffset != end {
		t.Fatalf("ReadRecordsFrom = %+v, %v", entries, err)
	}

	write(spooledLine + spooledLine)
	recs, end, err = readRecords(path, end)
	if err != nil || len(recs) != 1 || end != int64(2*len(spooledLine)) {
		t.Fatalf("second read = %d records, end %d, %v", len(recs), end, err)
	}
}

// A request appended after the drain loop's read has been answered with 202, so
// rotation must keep the file (bugbarn#296).
func TestRotationKeepsARecordAppendedAfterTheRead(t *testing.T) {
	sf := newTestSpool(t, "http://writer.invalid")
	sf.rotateBytes = 1
	spoolRecord(t, sf)
	_, end, err := readRecords(sf.path, 0)
	if err != nil {
		t.Fatal(err)
	}

	spoolRecord(t, sf)
	if err := sf.maybeRotateLocked(end); err != nil {
		t.Fatal(err)
	}

	recs, end, err := readRecords(sf.path, end)
	if err != nil || len(recs) != 1 {
		t.Fatalf("records after rotation = %d, %v; want the appended one", len(recs), err)
	}

	// With everything read, the file does rotate.
	if err := sf.maybeRotateLocked(end); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(sf.path); err != nil || info.Size() != 0 {
		t.Fatalf("spool after rotation = %v, %v; want empty", info, err)
	}
}
