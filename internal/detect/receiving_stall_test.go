package detect

import (
	"context"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/hostmetrics"
)

// The writer's VM froze on 2026-11-18 and every server was reported silent
// (#295). While nothing at all arrives, the fault is on the receiving side.
func TestHeartbeatHoldsWhileNothingArrives(t *testing.T) {
	ctx := context.Background()
	now := t0
	e := testEngine(t, []Rule{rule(t, "host-silent")}, now)
	e.now = func() time.Time { return now }
	report := func(at time.Time, hosts ...string) {
		infos := make([]hostmetrics.HostInfo, len(hosts))
		for i, h := range hosts {
			infos[i] = hostmetrics.HostInfo{Host: h, LastSeen: at}
		}
		e.ObserveMetrics(ctx, nil, infos)
	}
	expect := func(step string, want ...string) {
		t.Helper()
		e.CheckHeartbeats(ctx)
		got := drain(e)
		if len(got) != len(want) {
			t.Fatalf("%s: detections = %+v, want %v", step, got, want)
		}
		for i := range want {
			if got[i].GroupKey() != "host="+want[i] {
				t.Fatalf("%s: detections = %+v, want %v", step, got, want)
			}
		}
	}

	report(t0, "layer7-prod", "k3s1", "k3s2")
	now = t0.Add(6 * time.Minute)
	expect("nothing arrives")
	expect("still nothing arrives")

	// Receiving resumes; the other hosts' reports are still queued.
	now = t0.Add(12 * time.Minute)
	report(now, "layer7-prod")
	expect("first report after the stall")

	// k3s2 never comes back and is reported one window after the stall ended.
	now = t0.Add(18 * time.Minute)
	report(now, "layer7-prod", "k3s1")
	expect("k3s2 stayed away", "k3s2")
}
