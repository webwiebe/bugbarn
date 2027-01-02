package ingestproc

import (
	"context"
	"encoding/base64"
	"log/slog"
	"testing"

	"github.com/wiebe-xyz/bugbarn/internal/analytics"
	"github.com/wiebe-xyz/bugbarn/internal/apperr"
	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/queue"
)

type fakePageViews struct {
	ensureErr error
	errs      []error
	stored    []analytics.PageView
}

func (f *fakePageViews) EnsureProject(context.Context, string) (domain.Project, error) {
	return domain.Project{ID: 7}, f.ensureErr
}

func (f *fakePageViews) DefaultProjectID() int64 { return 1 }

func (f *fakePageViews) InsertPageView(_ context.Context, pv analytics.PageView) error {
	var err error
	if len(f.errs) > 0 {
		err, f.errs = f.errs[0], f.errs[1:]
	}
	if err == nil {
		f.stored = append(f.stored, pv)
	}
	return err
}

func TestPersistPageViewOutcomes(t *testing.T) {
	t.Parallel()
	item := func(slug, body string) queue.Item {
		return queue.Item{Kind: queue.KindPageView, ProjectSlug: slug, BodyBase64: base64.StdEncoding.EncodeToString([]byte(body))}
	}
	good := item("geo", `{"pathname":"/p"}`)
	busy := apperr.Busy("locked", nil)
	run := func(store *fakePageViews, it queue.Item) itemOutcome {
		p := &itemPersister{logger: slog.New(slog.DiscardHandler)}
		if store != nil {
			p.pageViews = store
		}
		return p.persistPageView(context.Background(), it)
	}

	store := &fakePageViews{errs: []error{busy}}
	if got := run(store, good); got != outcomeSuccess || len(store.stored) != 1 || store.stored[0].ProjectID != 7 {
		t.Fatalf("busy then stored = %s, %+v", got, store.stored)
	}
	if got := run(store, item("", `{"pathname":"/p"}`)); got != outcomeSuccess || store.stored[1].ProjectID != 1 {
		t.Fatalf("no project = %s, %+v, want the default project", got, store.stored)
	}
	cases := map[string]struct {
		store *fakePageViews
		item  queue.Item
		want  itemOutcome
	}{
		"no store":    {nil, good, outcomeDropped},
		"bad body":    {&fakePageViews{}, item("geo", `{`), outcomeDecodeError},
		"refused":     {&fakePageViews{ensureErr: apperr.InvalidInput("bad slug", nil)}, good, outcomeDropped},
		"store error": {&fakePageViews{errs: []error{apperr.Internal("disk", nil)}}, good, outcomePersistError},
		"stays busy":  {&fakePageViews{errs: []error{busy, busy, busy, busy, busy}}, good, outcomeRetryExhausted},
	}
	for name, c := range cases {
		if got := run(c.store, c.item); got != c.want {
			t.Errorf("%s = %s, want %s", name, got, c.want)
		}
	}
}
