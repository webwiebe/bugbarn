package ingestproc

import (
	"context"
	"encoding/base64"
	"log/slog"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/apperr"
	"github.com/wiebe-xyz/bugbarn/internal/queue"
	monitorsvc "github.com/wiebe-xyz/bugbarn/internal/service/monitors"
)

type fakeRecorder struct {
	errs []error
	got  []monitorsvc.CheckInInput
}

func (f *fakeRecorder) CheckIn(_ context.Context, _ int64, in monitorsvc.CheckInInput) (monitorsvc.CheckInResult, error) {
	f.got = append(f.got, in)
	var err error
	if len(f.errs) > 0 {
		err, f.errs = f.errs[0], f.errs[1:]
	}
	return monitorsvc.CheckInResult{}, err
}

func TestPersistCheckInOutcomes(t *testing.T) {
	t.Parallel()
	sent := time.Date(2027, 1, 2, 6, 22, 30, 0, time.UTC)
	item := func(body string) queue.Item {
		return queue.Item{Kind: queue.KindCheckIn, ReceivedAt: sent, BodyBase64: base64.StdEncoding.EncodeToString([]byte(body))}
	}
	good := item(`{"projectId":7,"slug":"job","status":"ok","interval":"1h","grace":"5m"}`)
	busy := apperr.Busy("locked", nil)
	run := func(rec *fakeRecorder, it queue.Item) itemOutcome {
		p := &itemPersister{logger: slog.New(slog.DiscardHandler)}
		if rec != nil {
			p.checkIns = rec
		}
		return p.persistCheckIn(context.Background(), it)
	}

	rec := &fakeRecorder{errs: []error{busy}}
	if got := run(rec, good); got != outcomeSuccess || len(rec.got) != 2 {
		t.Fatalf("busy then stored = %s after %d calls", got, len(rec.got))
	}
	if in := rec.got[1]; !in.At.Equal(sent) || in.Interval == nil || *in.Interval != time.Hour || *in.Grace != 5*time.Minute {
		t.Fatalf("recorded %+v, want the send time and timings", in)
	}
	cases := map[string]struct {
		rec  *fakeRecorder
		item queue.Item
		want itemOutcome
	}{
		"no recorder":  {nil, good, outcomeDropped},
		"bad body":     {&fakeRecorder{}, item(`{`), outcomeDecodeError},
		"bad duration": {&fakeRecorder{}, item(`{"slug":"job","interval":"soon"}`), outcomeDecodeError},
		"refused":      {&fakeRecorder{errs: []error{apperr.NotFound("no monitor", nil)}}, good, outcomeDropped},
		"store error":  {&fakeRecorder{errs: []error{apperr.Internal("disk", nil)}}, good, outcomePersistError},
		"stays busy":   {&fakeRecorder{errs: []error{busy, busy, busy, busy, busy}}, good, outcomeRetryExhausted},
	}
	for name, c := range cases {
		if got := run(c.rec, c.item); got != c.want {
			t.Errorf("%s = %s, want %s", name, got, c.want)
		}
	}
}
