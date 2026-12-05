package silence

import (
	"context"
	"time"
)

// A quiet project and a broken sender look the same in the error list. The log
// rule plus the ingest key tells them apart: a project that ships logs all the
// time, has stopped, and whose key has not been used since is not sending. That
// one case is mailed to the owner. Quiet error streams are never mailed.

// keyUseSlack covers the delay before a reader's key use is stored.
const keyUseSlack = time.Hour

// Notifier tells the owner that a project's sender stopped.
type Notifier interface {
	NotifyStopped(ctx context.Context, slug string, gap time.Duration) error
}

// State persists which projects the owner was told about, so each stop is
// mailed once and a restart repeats nothing.
type State interface {
	SilenceAlerted(ctx context.Context) (map[int64]bool, error)
	SetSilenceAlerted(ctx context.Context, projectID int64, alerted bool) error
}

// WithNotifier sets who is told about a stopped sender, in every mode but off.
func (r *Rules) WithNotifier(n Notifier, s State) *Rules {
	r.notifier, r.state = n, s
	return r
}

// tellOwner notifies once per stop when the log rule fires and the key is
// silent too. A failed read or delivery is tried again on the next sweep.
func (r *Rules) tellOwner(ctx context.Context, now time.Time, p Project, f Finding) {
	if r.notifier == nil || f.Rule != RuleLogs {
		return
	}
	used, ok, err := r.src.NewestKeyUse(ctx, p.ID)
	if err != nil {
		r.log.Warn("silence rules: key use", "project", p.Slug, "error", err)
		return
	}
	// A key used after the last log row means the app is still sending.
	if ok && used.After(now.Add(-f.Gap).Add(keyUseSlack)) {
		return
	}
	alerted, err := r.state.SilenceAlerted(ctx)
	if err != nil {
		r.log.Warn("silence rules: read reported projects", "error", err)
		return
	}
	if alerted[p.ID] {
		return
	}
	if err := r.notifier.NotifyStopped(ctx, p.Slug, f.Gap); err != nil {
		r.log.Warn("silence rules: stopped-sender mail not sent", "project", p.Slug, "error", err)
		return
	}
	r.log.Info("stopped-sender mail sent", "project", p.Slug, "gap", f.Gap.Round(time.Minute).String())
	r.remember(ctx, p, true)
}

// forget ends a reported stop once the log stream is back.
func (r *Rules) forget(ctx context.Context, p Project, rule string) {
	if r.notifier == nil || rule != RuleLogs {
		return
	}
	alerted, err := r.state.SilenceAlerted(ctx)
	if err != nil {
		r.log.Warn("silence rules: read reported projects", "error", err)
		return
	}
	if alerted[p.ID] {
		r.remember(ctx, p, false)
	}
}

func (r *Rules) remember(ctx context.Context, p Project, alerted bool) {
	if err := r.state.SetSilenceAlerted(ctx, p.ID, alerted); err != nil {
		r.log.Error("silence rules: store reported project", "project", p.Slug, "error", err)
	}
}
