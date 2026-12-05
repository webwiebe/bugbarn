package main

import (
	"errors"
	"flag"
	"strings"
	"testing"
)

// A flag written after the issue id must count. The flag package stops at the
// first positional argument, so these were dropped without a message.
func TestIssueCommandsReadFlagsAfterTheID(t *testing.T) {
	h := newHarness(t)
	inEmptyDir(t)
	issue := h.seedIssue(t, "alpha failure")

	out, err := runCmd(t, cmdMute, issue.ID, "--mode", "forever")
	if err != nil || !strings.Contains(out, `"mute_mode": "forever"`) {
		t.Fatalf("mute: err=%v, want mute_mode forever in\n%s", err, out)
	}
	if _, err := runCmd(t, cmdUnmute, issue.ID, "--project", "default"); err != nil {
		t.Fatalf("unmute: %v", err)
	}
	for name, cmd := range map[string]func([]string) error{
		"resolve": cmdResolve, "reopen": cmdReopen, "unmute": cmdUnmute,
	} {
		if _, err := runCmd(t, cmd, issue.ID, "--project", "no-such-project"); err == nil {
			t.Errorf("%s: --project after the id was ignored", name)
		}
	}
	if _, err := runCmd(t, cmdEvents, issue.ID, "--limit", "many"); err == nil {
		t.Error("events: --limit after the id was ignored")
	}
}

func TestIssueCommandsPrintHelpAndRefuseASecondID(t *testing.T) {
	h := newHarness(t)
	inEmptyDir(t)
	issue := h.seedIssue(t, "alpha failure")

	for name, cmd := range map[string]func([]string) error{
		"issue": cmdIssue, "events": cmdEvents, "resolve": cmdResolve,
		"reopen": cmdReopen, "mute": cmdMute, "unmute": cmdUnmute,
	} {
		for _, help := range []string{"--help", "-h"} {
			if _, err := runCmd(t, cmd, help); !errors.Is(err, flag.ErrHelp) {
				t.Errorf("%s %s: err = %v, want flag.ErrHelp", name, help, err)
			}
		}
		if _, err := runCmd(t, cmd, issue.ID, "second-id"); err == nil || !strings.Contains(err.Error(), "usage:") {
			t.Errorf("%s with two ids: err = %v, want the usage line", name, err)
		}
	}
}
