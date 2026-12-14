package projects

import (
	"context"
	"errors"
	"log/slog"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/wiebe-xyz/bugbarn/internal/apperr"
	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/tracing"
)

// call describes one repository call a Service method makes: the span it runs
// under, the line logged when it fails, and the attributes both carry.
type call struct {
	span  string               // span name after "service.projects."
	msg   string               // failure log message
	attrs []attribute.KeyValue // span attributes
	args  []any                // extra attributes on the failure log line
}

// traced runs fn under a span of its own. A failure marks the span and is logged
// once by classifyFailure; the caller returns the error unchanged. fn gets the
// span's context, so a success log written inside it correlates to the span.
func traced[T any](ctx context.Context, s *Service, c call, fn func(ctx context.Context) (T, error)) (T, error) {
	ctx, span := tracing.Tracer().Start(ctx, "service.projects."+c.span, trace.WithAttributes(c.attrs...))
	defer span.End()
	v, err := fn(ctx)
	if err != nil {
		tracing.SetError(span, err)
		s.logFailure(ctx, c, err)
	}
	return v, err
}

// tracedDo is traced for a call that returns only an error.
func tracedDo(ctx context.Context, s *Service, c call, fn func(ctx context.Context) error) error {
	_, err := traced(ctx, s, c, func(ctx context.Context) (struct{}, error) { return struct{}{}, fn(ctx) })
	return err
}

// logFailure logs a failed call. A reader that could not read the database even
// after its retries (SQLITE_READONLY_RECOVERY, #261) failed its request with a
// 503: ERROR lets selflog file it, and the line names the caller so the source
// can be found (#230). A retry that recovered is counted in storage and logs
// nothing. Every other failure follows apperr.LogFailure. A call whose context
// ended logs at WARN, since the failure follows from that.
func (s *Service) logFailure(ctx context.Context, c call, err error) {
	if !errors.Is(err, apperr.ErrUnavailable) {
		apperr.LogFailure(ctx, s.logger, c.msg, err, c.args...)
		return
	}
	level := slog.LevelError
	if ctx.Err() != nil {
		level = slog.LevelWarn
	}
	info := domain.RequestInfoFromContext(ctx)
	args := append(append([]any{}, c.args...), "route", info.Route, "user_agent", info.UserAgent, "error", err)
	s.logger.Log(ctx, level, c.msg+": database unavailable on this reader", args...)
}
