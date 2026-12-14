package writeforward

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"log/slog"
	"net/http"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/wiebe-xyz/bugbarn/internal/tracing"
)

// httpSink replays each spooled request, API key included, against the writer.
// The writer resolves the project and the environment itself, so nothing is
// stamped here and nothing is refused at the door.
type httpSink struct {
	writerURL string
	client    *http.Client
	logger    *slog.Logger
}

func (h *httpSink) refuse(string, map[string]string) string { return "" }

func (h *httpSink) send(ctx context.Context, rec spooledRequest) error {
	ctx, span := tracing.Tracer().Start(ctx, "forwarder.ForwardOne",
		trace.WithAttributes(
			attribute.String("http.target", h.writerURL+rec.Path),
			attribute.String("http.method", rec.Method),
		),
	)
	defer span.End()

	body, err := base64.StdEncoding.DecodeString(rec.BodyBase64)
	if err != nil {
		// Record is corrupt — drop it so we don't get stuck.
		h.logger.Error("spool record corrupt, dropping", "error", err, "path", rec.Path)
		return nil
	}
	url := h.writerURL + rec.Path
	req, err := http.NewRequestWithContext(ctx, rec.Method, url, bytes.NewReader(body))
	if err != nil {
		span.SetStatus(codes.Error, err.Error())
		return err
	}
	for k, v := range rec.Headers {
		req.Header.Set(k, v)
	}
	resp, err := h.client.Do(req)
	if err != nil {
		span.SetStatus(codes.Error, err.Error())
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, resp.Body)
	span.SetAttributes(attribute.Int("http.status_code", resp.StatusCode))
	if resp.StatusCode >= 500 {
		err := fmt.Errorf("writer returned %d", resp.StatusCode)
		span.SetStatus(codes.Error, err.Error())
		return err
	}
	// 4xx is a permanent failure for this record — drop and advance.
	if resp.StatusCode >= 400 {
		h.logger.Warn("writer rejected spooled request", "status", resp.StatusCode, "path", rec.Path)
	}
	return nil
}
