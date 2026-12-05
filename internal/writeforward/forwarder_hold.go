package writeforward

import (
	"context"
	"net/http"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

const (
	// writerRestartHold is how long a detached forward keeps dialing a writer
	// that refuses connections. The single writer is replaced on every deploy
	// and was unreachable for about 27 seconds in the one measured on 12-04.
	writerRestartHold = 60 * time.Second
	// redialInterval is the pause between two dials of a held request.
	redialInterval = time.Second
	// maxHeldRequests and maxHeldBody bound the memory held requests take. A
	// request over either limit is answered at once, as before.
	maxHeldRequests = 256
	maxHeldBody     = 64 << 10
	// detachedPoll is how often WaitDetached looks again.
	detachedPoll = 20 * time.Millisecond
)

// send does one forward. A perAttempt above zero selects the held redial of a
// detached forward. The returned cancel is never nil.
func (f *Proxy) send(req *http.Request, perAttempt time.Duration) (*http.Response, context.CancelFunc, error) {
	if perAttempt > 0 {
		return f.doHeld(req, perAttempt)
	}
	resp, err := f.client.Do(req)
	return resp, func() {}, err
}

// doHeld sends req and, while the writer cannot be dialed, sends it again for
// up to f.hold. Only a failed dial is repeated: the request never left this pod.
// Each attempt gets its own deadline of perAttempt. The returned cancel releases
// the last attempt and must be called after the response body is read.
func (f *Proxy) doHeld(req *http.Request, perAttempt time.Duration) (*http.Response, context.CancelFunc, error) {
	base := req.Context()
	attempt := func() (*http.Response, context.CancelFunc, error) {
		ctx, cancel := context.WithTimeout(base, perAttempt)
		out := req.Clone(ctx)
		if req.GetBody != nil {
			body, err := req.GetBody()
			if err != nil {
				return nil, cancel, err
			}
			out.Body = body
		}
		resp, err := f.client.Do(out)
		return resp, cancel, err
	}

	deadline := time.Now().Add(f.hold)
	resp, cancel, err := attempt()
	if !neverLeft(err) || req.GetBody == nil || req.ContentLength > maxHeldBody {
		return resp, cancel, err
	}
	select {
	case f.held <- struct{}{}:
		defer func() { <-f.held }()
	default:
		return resp, cancel, err
	}

	redials := 0
	for neverLeft(err) && time.Now().Before(deadline) && base.Err() == nil {
		cancel()
		time.Sleep(f.redial)
		redials++
		resp, cancel, err = attempt()
	}
	trace.SpanFromContext(base).SetAttributes(attribute.Int("forward.redials", redials))
	return resp, cancel, err
}

// WaitDetached blocks until no detached forward is running, or ctx ends. A
// reader calls it after its server stopped taking requests, so the check-ins it
// holds reach the new writer before the process exits.
func (f *Proxy) WaitDetached(ctx context.Context) error {
	for f.detached.Load() > 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(detachedPoll):
		}
	}
	return nil
}

func neverLeft(err error) bool {
	if err == nil {
		return false
	}
	_, neverSent := classifyForwardError(err)
	return neverSent
}
