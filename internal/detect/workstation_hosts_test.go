package detect

import (
	"context"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/hostmetrics"
)

// Laptops and the CI minis sleep, reboot and run builds, so the generic host rules
// skip them (bugbarn#238). Servers keep every rule, and the workstation data volume
// has its own rule at 97.5%.
var workstations = []string{"MacBookPro.localdomain", "MacBook-Pro-2.local", "macbook-pro-2.ison-bass.ts.net", "mini.localdomain", "mini.local", "e2e-check"}

func TestWorkstationsSkipGenericHostRules(t *testing.T) {
	e := testEngine(t, []Rule{rule(t, "load-high"), rule(t, "disk-full")}, t0.Add(time.Hour))
	ctx := context.Background()
	for m := range 11 {
		at := t0.Add(time.Duration(m) * time.Minute)
		var batch []hostmetrics.Sample
		for _, h := range append(workstations, "k3s1") {
			batch = append(batch, sample(h, "fs./.used_pct", at, 95), sample(h, "load5", at, 100))
		}
		e.ObserveMetrics(ctx, batch, []hostmetrics.HostInfo{})
	}
	for _, d := range drain(e) {
		if got := d.GroupKey(); got != "host=k3s1,metric=fs./.used_pct" && got != "host=k3s1,metric=load5" {
			t.Errorf("unexpected detection %s", got)
		}
	}
}

func TestHostSilentSkipsWorkstations(t *testing.T) {
	now := t0
	e := testEngine(t, []Rule{rule(t, "host-silent")}, t0)
	e.now = func() time.Time { return now }
	ctx := context.Background()
	var infos []hostmetrics.HostInfo
	for _, h := range append(workstations, "k3s1") {
		infos = append(infos, hostmetrics.HostInfo{Host: h, LastSeen: t0})
	}
	e.ObserveMetrics(ctx, nil, infos)
	now = t0.Add(6 * time.Minute)
	// One server keeps reporting, so the others are silent and ingest is fine.
	e.ObserveMetrics(ctx, nil, []hostmetrics.HostInfo{{Host: "k3s2", LastSeen: now}})
	e.CheckHeartbeats(ctx)
	if got := drain(e); len(got) != 1 || got[0].GroupKey() != "host=k3s1" {
		t.Fatalf("detections = %+v, want one for k3s1 only", got)
	}
}

func TestWorkstationDataVolumeKeepsItsRule(t *testing.T) {
	e := testEngine(t, []Rule{rule(t, "disk-full"), rule(t, "disk-full-ci-host")}, t0.Add(time.Hour))
	for m := range 11 {
		at := t0.Add(time.Duration(m) * time.Minute)
		e.ObserveMetrics(context.Background(), []hostmetrics.Sample{
			sample("mini.localdomain", "fs./System/Volumes/Data.used_pct", at, 98),
			sample("mini.localdomain", "fs./.used_pct", at, 98),
		}, nil)
	}
	got := drain(e)
	if len(got) != 1 || got[0].Rule.ID != "disk-full-ci-host" {
		t.Fatalf("mini at 98%% = %+v, want one disk-full-ci-host detection", got)
	}
}
