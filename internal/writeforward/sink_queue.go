package writeforward

import (
	"context"
	"log/slog"
	"net/url"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/wiebe-xyz/bugbarn/internal/queue"
)

// queueSink publishes each spooled request to the Redis write queue as a
// queue.Item. An item carries a project slug and a body, not the request, so
// what the writer would have resolved from the key (project, environment) is
// settled before the publish.
type queueSink struct {
	queue  *queue.RedisQueue
	logger *slog.Logger

	// resolveEnvironment maps an ingest API key to the environment it is bound
	// to, or "". A queue item carries no key, so what a bound key sent is
	// stamped before it is published. Optional.
	resolveEnvironment func(ctx context.Context, apiKey string) (string, error)
}

// refuse turns away a log request with no project. Logs need a project to land
// in; accepted with a 202 the batch would be dropped by the consumer, which
// loses the data silently. This mirrors the direct (non-queue) path, which 400s
// on the same condition. Events pass: they fall back to the Default Project.
func (q *queueSink) refuse(path string, headers map[string]string) string {
	if kindForPath(path) == queue.KindLog && headers[projectHeader] == "" {
		return "project required: provide X-BugBarn-Project header or use a project-scoped API key"
	}
	return ""
}

// send converts a spooled ingest request into a queue.Item and LPUSHes it.
// Returning nil acks the record (cursor advances); returning an error retries.
func (q *queueSink) send(ctx context.Context, rec spooledRequest) error {
	if strings.HasPrefix(rec.Path, "/api/v1/alertmanager") {
		return q.publishAlertmanager(ctx, rec)
	}
	kind := kindForPath(rec.Path)
	if kind == "" {
		// Not an ingest path we route through the queue — drop and advance.
		q.logger.Warn("spool record has no queue kind, dropping", "path", rec.Path)
		return nil
	}
	bodyBase64, err := q.stampEnvironment(ctx, rec, kind)
	if err != nil {
		return err
	}
	return q.publish(ctx, []queue.Item{{
		Kind:        kind,
		ReceivedAt:  rec.ReceivedAt,
		ContentType: rec.Headers["Content-Type"],
		ProjectSlug: projectSlug(rec, kind),
		BodyBase64:  bodyBase64,
	}})
}

// projectSlug is the project the item goes to. The page view snippet cannot
// set a header and names its project in the query.
func projectSlug(rec spooledRequest, kind string) string {
	if slug := rec.Headers[projectHeader]; slug != "" || kind != queue.KindPageView {
		return slug
	}
	u, err := url.ParseRequestURI(rec.Path)
	if err != nil {
		return ""
	}
	return u.Query().Get("project")
}

// publish pushes the items and counts the attempt by outcome.
func (q *queueSink) publish(ctx context.Context, items []queue.Item) error {
	err := q.queue.Publish(ctx, items)
	outcome := "success"
	if err != nil {
		outcome = "error"
	}
	produceCounter.Add(ctx, 1, metric.WithAttributes(attribute.String("outcome", outcome)))
	return err
}
