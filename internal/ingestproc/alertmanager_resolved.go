package ingestproc

import (
	"context"
	"strings"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/event"
)

// alertmanagerResolved reports whether ev is an Alertmanager notice that says
// the alert resolved (see ingest.AlertmanagerEvents, which sets the status).
func alertmanagerResolved(ev event.Event) bool {
	am, ok := ev.Attributes["alertmanager"].(map[string]any)
	if !ok {
		return false
	}
	status, _ := am["status"].(string)
	return strings.EqualFold(status, "resolved")
}

// resolveNotice closes the issue that carries fingerprint. The notice is no
// occurrence, so no event is stored and a resolved issue is not regressed by
// it. A notice with no matching issue is a success: a retry cannot change it.
func (p *Processor) resolveNotice(ctx context.Context, res Result, fingerprint string) Result {
	if _, err := p.store.ResolveIssueByFingerprint(ctx, fingerprint); err != nil {
		return failed(res, err)
	}
	if pid, ok := domain.ProjectIDFromContext(ctx); ok {
		res.ProjectID = pid
	}
	res.Outcome = OutcomeSuccess
	return res
}
