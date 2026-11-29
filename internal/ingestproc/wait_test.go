package ingestproc

import (
	"testing"
	"time"
)

// hangLimit only bounds a test whose consumer never reaches the state it waits
// for. It is not a performance budget: a slow host reaches the state later and
// the test still passes. Do not shorten it to speed up a failing run.
const hangLimit = 2 * time.Minute

// waitUntil polls cond until it reports done. cond returns a description of the
// current state, which the failure message shows when the wait hangs.
func waitUntil(t *testing.T, what string, cond func() (done bool, state string)) {
	t.Helper()
	limit := time.Now().Add(hangLimit)
	for {
		done, state := cond()
		if done {
			return
		}
		if time.Now().After(limit) {
			t.Fatalf("%s never happened: %s", what, state)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
