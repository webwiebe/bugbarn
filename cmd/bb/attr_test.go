package main

import (
	"strings"
	"testing"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

func TestAttrFlagReachesTheAPI(t *testing.T) {
	h := newHarness(t)
	inEmptyDir(t)
	issue := h.seedIssue(t, "source timed out")
	h.seedLogs(t,
		domain.LogEntry{Level: "warn", LevelNum: 40, Message: "from acme", Data: map[string]any{"source": "acme"}},
		domain.LogEntry{Level: "warn", LevelNum: 40, Message: "from other", Data: map[string]any{"source": "other"}},
	)

	out, err := runCmd(t, cmdLogs, "--no-color", "--attr", "source=acme")
	if err != nil || !strings.Contains(out, "from acme") || strings.Contains(out, "from other") {
		t.Fatalf("logs: %v\n%s", err, out)
	}
	out, err = runCmd(t, cmdEvents, "--attr", "source=nobody", issue.ID)
	if err != nil || strings.Contains(out, "source timed out") {
		t.Fatalf("events: %v\n%s", err, out)
	}
	if _, err := runCmd(t, cmdEvents, "--attr", "source", issue.ID); err == nil {
		t.Fatal("want an error for --attr without =")
	}
	if _, err := runCmd(t, cmdLogs, "-f", "--attr", "source=acme"); err == nil {
		t.Fatal("want an error for --attr with --follow")
	}
}
