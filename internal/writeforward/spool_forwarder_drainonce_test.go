package writeforward

import (
	"context"
	"errors"
	"testing"
)

// failAfterSink takes the first ok records and fails every later one.
type failAfterSink struct {
	ok   int
	sent []string
}

func (f *failAfterSink) send(_ context.Context, rec spooledRequest) error {
	if len(f.sent) >= f.ok {
		return errors.New("writer unavailable")
	}
	f.sent = append(f.sent, rec.Path)
	return nil
}

func (f *failAfterSink) refuse(string, map[string]string) string { return "" }

// A shutdown flush that fails on a record must keep the cursor over the records the
// writer already took. Without it, the next attempt sends them a second time
// (row 14, lead 1 and H65).
func TestDrainOnceKeepsTheCursorOverDeliveredRecordsWhenALaterOneFails(t *testing.T) {
	sf := newTestSpool(t, "http://writer.invalid")
	for i := 0; i < 3; i++ {
		spoolRecord(t, sf)
	}
	sink := &failAfterSink{ok: 2}
	sf.sink = sink

	if err := sf.DrainOnce(context.Background()); err == nil {
		t.Fatal("DrainOnce succeeded although the third record failed")
	}
	if len(sink.sent) != 2 {
		t.Fatalf("first flush delivered %d records, want 2", len(sink.sent))
	}

	sink.ok = 3
	if err := sf.DrainOnce(context.Background()); err != nil {
		t.Fatalf("second flush: %v", err)
	}
	if len(sink.sent) != 3 {
		t.Errorf("the writer received %d records in total, want 3: the two delivered ones were sent again", len(sink.sent))
	}
	if got := sf.Pending(); got != 0 {
		t.Errorf("pending = %d after both flushes, want 0", got)
	}
}
