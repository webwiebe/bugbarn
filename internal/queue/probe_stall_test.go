package queue

import (
	"context"
	"strings"
	"testing"
	"time"
)

// A depth probe (llen, lindex) that stays unreachable for its whole retry
// backoff costs nothing: it reads, and the commands that carry events have
// their own report. Only probes that give up in 3 separate hours within 24 h
// count as stalls out of hand (spec 007 FR-725).

func giveUp(s *stallTracker, op string) {
	s.gaveUp(context.Background(), op, 6*time.Second, timeoutErr{})
}

func TestAProbeThatGivesUpOnlyCounts(t *testing.T) {
	for _, op := range []string{"llen", "lindex"} {
		buf := captureErrors(t)
		s := newStallTracker()
		fakeClock(s)
		giveUp(s, op)
		giveUp(s, op)
		if buf.Len() != 0 {
			t.Fatalf("%s gave up in one hour, nothing is logged, got:\n%s", op, buf)
		}
	}
}

func TestProbesThatGiveUpInThreeSeparateHoursReport(t *testing.T) {
	buf := captureErrors(t)
	s := newStallTracker()
	now := fakeClock(s)
	giveUp(s, "llen")
	*now = now.Add(70 * time.Minute)
	giveUp(s, "lindex")
	if strings.Contains(buf.String(), "level=ERROR") {
		t.Fatalf("two hours must not report:\n%s", buf)
	}
	*now = now.Add(70 * time.Minute)
	giveUp(s, "llen")
	if got := strings.Count(buf.String(), "level=ERROR"); got != 1 || !strings.Contains(buf.String(), "probes gave up in 3 separate hours") {
		t.Fatalf("the third hour must report once with its reason, got %d:\n%s", got, buf)
	}
	giveUp(s, "llen")
	if got := strings.Count(buf.String(), "level=ERROR"); got != 1 {
		t.Fatalf("a second give-up in the same hour must not report again within the hour (%d records)", got)
	}
}

func TestManyProbeGiveUpsInOneHourAreOneHour(t *testing.T) {
	buf := captureErrors(t)
	s := newStallTracker()
	now := fakeClock(s)
	for i := 0; i < 20; i++ {
		*now = now.Add(time.Minute)
		giveUp(s, "llen")
	}
	if buf.Len() != 0 {
		t.Fatalf("20 give-ups inside one hour are one hour:\n%s", buf)
	}
}

func TestProbeGiveUpsSpreadOverMoreThanADayDoNotReport(t *testing.T) {
	buf := captureErrors(t)
	s := newStallTracker()
	now := fakeClock(s)
	for i := 0; i < 6; i++ {
		giveUp(s, "llen")
		*now = now.Add(13 * time.Hour) // never 3 hours inside 24 h
	}
	if buf.Len() != 0 {
		t.Fatalf("hours more than a day apart must not report:\n%s", buf)
	}
}

func TestProbeTimeoutsDoNotFeedTheTimeoutRule(t *testing.T) {
	buf := captureErrors(t)
	s := newStallTracker()
	now := fakeClock(s)
	for i := 0; i < 3*timeoutLimit; i++ {
		*now = now.Add(time.Second)
		s.observe(context.Background(), "llen", 6*time.Second, timeoutErr{}, false)
	}
	if buf.Len() != 0 {
		t.Fatalf("timeouts of read-only probes stay counters:\n%s", buf)
	}
}

func TestAWriteThatGivesUpStillReportsAtOnce(t *testing.T) {
	buf := captureErrors(t)
	s := newStallTracker()
	fakeClock(s)
	s.gaveUp(context.Background(), "lpush", 6*time.Second, timeoutErr{})
	if !strings.Contains(buf.String(), "failed after all its retries") {
		t.Fatalf("a publish that gives up reports at once:\n%s", buf)
	}
}
