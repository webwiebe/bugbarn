package writeforward

import (
	"context"
	"encoding/base64"

	"github.com/wiebe-xyz/bugbarn/internal/logparse"
	"github.com/wiebe-xyz/bugbarn/internal/normalize"
	"github.com/wiebe-xyz/bugbarn/internal/queue"
)

// SetEnvironmentResolver wires the API-key → environment lookup used on the
// queue path. The HTTP path replays the key, so the writer resolves it itself.
func (s *Spool) SetEnvironmentResolver(fn func(ctx context.Context, apiKey string) (string, error)) {
	if q, ok := s.sink.(*queueSink); ok {
		q.resolveEnvironment = fn
	}
}

// keyEnvironment returns the environment the record's key is bound to. An error
// keeps the record in the spool, so a bound key is never published unstamped.
func (q *queueSink) keyEnvironment(ctx context.Context, rec spooledRequest) (string, error) {
	if q.resolveEnvironment == nil {
		return "", nil
	}
	return q.resolveEnvironment(ctx, rec.Headers[apiKeyHeader])
}

// stampEnvironment returns the body to publish for an event or log record: the
// spooled one, rewritten when its key is bound to an environment.
func (q *queueSink) stampEnvironment(ctx context.Context, rec spooledRequest, kind string) (string, error) {
	if kind != queue.KindEvent && kind != queue.KindLog {
		return rec.BodyBase64, nil
	}
	env, err := q.keyEnvironment(ctx, rec)
	if err != nil || env == "" {
		return rec.BodyBase64, err
	}
	body, err := base64.StdEncoding.DecodeString(rec.BodyBase64)
	if err != nil {
		// A corrupt record goes on as it is; the consumer drops it.
		return rec.BodyBase64, nil
	}
	if kind == queue.KindLog {
		body = logparse.StampEnvironment(body, rec.Headers["Content-Type"], env)
	} else {
		body = normalize.StampEnvironment(body, env)
	}
	return base64.StdEncoding.EncodeToString(body), nil
}
