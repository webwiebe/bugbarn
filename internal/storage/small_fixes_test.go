package storage

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/event"
)

// A second first event for a new slug loses the insert race and must get the
// project the first one created, not a Conflict.
func TestEnsureReturnsTheProjectAConcurrentCallCreated(t *testing.T) {
	store := mustOpenStore(t)
	ctx := context.Background()
	got, err := store.ensure(ctx, "racy", func() (domain.Project, error) {
		if _, err := store.CreateProject(ctx, "racy", "racy"); err != nil { // the winner
			t.Fatal(err)
		}
		return store.CreateProject(ctx, "racy", "racy") // our insert hits UNIQUE
	})
	if err != nil {
		t.Fatalf("ensure after losing the race: %v", err)
	}
	if got.Slug != "racy" {
		t.Fatalf("got project %q", got.Slug)
	}
}

// A title cut at 512 bytes keeps whole characters.
func TestIssueTitleIsCutOnARuneBoundary(t *testing.T) {
	msg := strings.Repeat("a", 511) + "é" + "tail" // é is two bytes: 511 and 512
	title, normalized, _ := issueDetails(event.Event{Exception: event.Exception{Message: msg}})
	if !utf8.ValidString(title) || !utf8.ValidString(normalized) {
		t.Fatalf("invalid UTF-8 stored: title valid=%v normalized valid=%v", utf8.ValidString(title), utf8.ValidString(normalized))
	}
	if len(title) > 512 || len(normalized) > 512 {
		t.Fatalf("lengths %d and %d exceed 512", len(title), len(normalized))
	}
	if short := truncateBytes("héllo", 10); short != "héllo" {
		t.Fatalf("a short value changed: %q", short)
	}
}
