package writeforward

import (
	"context"
	"encoding/base64"

	"github.com/wiebe-xyz/bugbarn/internal/ingest"
	"github.com/wiebe-xyz/bugbarn/internal/normalize"
	"github.com/wiebe-xyz/bugbarn/internal/queue"
)

// publishAlertmanager expands a webhook envelope only when a reader drains it
// into Redis. HTTP forwarding preserves the envelope for the writer to expand.
func (q *queueSink) publishAlertmanager(ctx context.Context, rec spooledRequest) error {
	body, err := base64.StdEncoding.DecodeString(rec.BodyBase64)
	if err != nil {
		return nil // corrupt local spool record; dropping avoids blocking all ingest
	}
	payloads, err := ingest.AlertmanagerEvents(body)
	if err != nil {
		return nil // malformed input is permanently rejected by the writer
	}
	env, err := q.keyEnvironment(ctx, rec)
	if err != nil {
		return err
	}
	items := make([]queue.Item, 0, len(payloads))
	for _, payload := range payloads {
		payload = normalize.StampEnvironment(payload, env)
		items = append(items, queue.Item{
			Kind: queue.KindEvent, ReceivedAt: rec.ReceivedAt,
			ContentType: "application/json", ProjectSlug: rec.Headers[projectHeader],
			BodyBase64: base64.StdEncoding.EncodeToString(payload),
		})
	}
	return q.publish(ctx, items)
}
