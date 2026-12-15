package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/wiebe-xyz/bugbarn/internal/tracing"
)

// CLI request instruments. Built once from the global meter (a valid no-op
// until tracing.Init wires a real MeterProvider), matching the construction
// pattern used elsewhere (see internal/ingestproc/metrics.go) rather than
// recreating instruments per call.
var (
	requestCounter  metric.Int64Counter
	requestDuration metric.Float64Histogram
)

func init() {
	m := tracing.Meter()
	requestCounter, _ = m.Int64Counter(
		"bugbarn.cli.request",
		metric.WithDescription("CLI requests made to the BugBarn API, by method and outcome."),
		metric.WithUnit("{request}"),
	)
	requestDuration, _ = m.Float64Histogram(
		"bugbarn.cli.request.duration",
		metric.WithDescription("Wall-clock time for a CLI request to the BugBarn API."),
		metric.WithUnit("ms"),
	)
}

type Client struct {
	base    string
	http    *http.Client
	config  Config
	project string // project slug → X-BugBarn-Project header
	group   string // group slug → X-BugBarn-Group header (overrides project)
}

func newClient() (*Client, error) {
	cfg, err := loadConfig()
	if err != nil {
		return nil, err
	}
	return &Client{
		base:   strings.TrimRight(cfg.URL, "/"),
		http:   &http.Client{Timeout: 30 * time.Second},
		config: cfg,
	}, nil
}

// withProject returns a copy of the client scoped to a single project, or — for
// an empty slug — an unscoped copy. A project scope always clears the group
// scope: setRequestHeaders prefers the group header, so leaving it in place
// would silently ignore the project the caller just picked.
func (c *Client) withProject(slug string) *Client {
	scoped := *c
	scoped.project = slug
	scoped.group = ""
	return &scoped
}

func (c *Client) get(path string) (json.RawMessage, error) {
	return c.do("GET", path, nil)
}

func (c *Client) post(path string, body any) (json.RawMessage, error) {
	return c.do("POST", path, body)
}

func (c *Client) patch(path string, body any) (json.RawMessage, error) {
	return c.do("PATCH", path, body)
}

func (c *Client) do(method, path string, body any) (json.RawMessage, error) {
	return c.doRetry(context.Background(), method, path, body, false)
}

// recordRequestMetrics records the CLI request counter and duration
// histogram for a completed request, classifying it by method and outcome.
func recordRequestMetrics(ctx context.Context, method string, start time.Time, err error) {
	outcome := "success"
	if err != nil {
		outcome = "error"
	}
	requestCounter.Add(ctx, 1, metric.WithAttributes(
		attribute.String("method", method),
		attribute.String("outcome", outcome),
	))
	requestDuration.Record(ctx, float64(time.Since(start).Milliseconds()),
		metric.WithAttributes(attribute.String("method", method)))
}

// buildRequest marshals the request body (if any), constructs the HTTP
// request, sets the standard headers, and injects the trace context so the
// server side correlates with this client span.
func (c *Client) buildRequest(ctx context.Context, method, path string, body any) (*http.Request, error) {
	var bodyReader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("marshal request: %w", err)
		}
		bodyReader = bytes.NewReader(data)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.base+path, bodyReader)
	if err != nil {
		return nil, err
	}
	c.setRequestHeaders(req, method, body != nil)

	// Propagate the client span's trace context to the server so this request
	// correlates with the server-side trace (extracted in tracing.Middleware).
	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(req.Header))

	return req, nil
}

// response is one completed HTTP exchange: the status, the cookies the server
// set and the whole body. It is not judged: a 4xx or 5xx status is data here.
type response struct {
	status  int
	cookies []*http.Cookie
	body    []byte
}

// startSpan opens the client span every CLI request runs under.
func startSpan(ctx context.Context, method, path string) (context.Context, trace.Span) {
	target, _, _ := strings.Cut(path, "?")
	return tracing.Tracer().Start(ctx, "cli.Request",
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(
			attribute.String("http.method", method),
			attribute.String("http.target", target),
		),
	)
}

// roundTrip sends one request under a span and reads the whole response. The
// error covers building and transport only; HTTP statuses come back in the
// response. Login and the JSON commands share it.
func (c *Client) roundTrip(ctx context.Context, method, path string, body any) (response, error) {
	ctx, span := startSpan(ctx, method, path)
	defer span.End()

	req, err := c.buildRequest(ctx, method, path, body)
	if err != nil {
		span.SetStatus(codes.Error, err.Error())
		return response{}, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		span.SetStatus(codes.Error, err.Error())
		return response{}, fault(fmt.Errorf("request failed: %w", err))
	}
	defer func() { _ = resp.Body.Close() }()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		span.SetStatus(codes.Error, err.Error())
		return response{}, fault(fmt.Errorf("read response: %w", err))
	}
	span.SetAttributes(attribute.Int("http.status_code", resp.StatusCode))
	if resp.StatusCode >= 400 {
		span.SetStatus(codes.Error, fmt.Sprintf("HTTP %d", resp.StatusCode))
	}
	return response{status: resp.StatusCode, cookies: resp.Cookies(), body: data}, nil
}

// openStream opens a long-lived GET (the log stream) under a span and hands the
// open body to the caller, who must close it. A status other than 200 is an
// error. The stream runs on a copy of the client without the request timeout:
// that timeout covers reading the body, so it would end a followed stream after
// 30 seconds.
func (c *Client) openStream(ctx context.Context, path string) (io.ReadCloser, error) {
	ctx, span := startSpan(ctx, http.MethodGet, path)
	defer span.End()

	req, err := c.buildRequest(ctx, http.MethodGet, path, nil)
	if err != nil {
		span.SetStatus(codes.Error, err.Error())
		return nil, err
	}
	streamHTTP := *c.http
	streamHTTP.Timeout = 0
	resp, err := streamHTTP.Do(req)
	if err != nil {
		span.SetStatus(codes.Error, err.Error())
		return nil, fault(fmt.Errorf("stream connect: %w", err))
	}
	span.SetAttributes(attribute.Int("http.status_code", resp.StatusCode))
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		span.SetStatus(codes.Error, fmt.Sprintf("HTTP %d", resp.StatusCode))
		return nil, statusError(resp.StatusCode, fmt.Errorf("stream: HTTP %d", resp.StatusCode))
	}
	return resp.Body, nil
}

func (c *Client) doRetry(ctx context.Context, method, path string, body any, retried bool) (result json.RawMessage, err error) {
	start := time.Now()
	defer func() { recordRequestMetrics(ctx, method, start, err) }()

	resp, err := c.roundTrip(ctx, method, path, body)
	if err != nil {
		return nil, err
	}

	if result, retriedResp, err := c.reauthAndRetry(ctx, method, path, body, retried, resp.status); retriedResp {
		return result, err
	}

	if resp.status >= 400 {
		msg := string(resp.body)
		if len(msg) > 200 {
			msg = msg[:200]
		}
		return nil, statusError(resp.status, fmt.Errorf("HTTP %d: %s", resp.status, strings.TrimSpace(msg)))
	}

	return json.RawMessage(resp.body), nil
}

// setRequestHeaders sets the content-type, project/group scoping, and auth
// headers (API key, session cookie, CSRF token) on an outgoing request.
func (c *Client) setRequestHeaders(req *http.Request, method string, hasBody bool) {
	if hasBody {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.group != "" {
		req.Header.Set("X-BugBarn-Group", c.group)
	} else if c.project != "" {
		req.Header.Set("X-BugBarn-Project", c.project)
	}

	switch c.config.Auth.Type {
	case "apikey":
		req.Header.Set("X-BugBarn-API-Key", c.config.Auth.APIKey)
	case "session":
		req.AddCookie(&http.Cookie{Name: "bugbarn_session", Value: c.config.Auth.SessionToken})
		if c.config.Auth.CSRFToken != "" && method != "GET" {
			req.Header.Set("X-BugBarn-CSRF", c.config.Auth.CSRFToken)
		}
	}
}

// reauthAndRetry re-authenticates with the configured username/password and
// replays the request once when a session-authenticated call comes back
// unauthorized. The bool return reports whether it handled (attempted) the
// retry at all; callers should return its result whenever it does.
func (c *Client) reauthAndRetry(
	ctx context.Context, method, path string, body any, retried bool, statusCode int,
) (json.RawMessage, bool, error) {
	if statusCode != http.StatusUnauthorized || retried || c.config.Auth.Type != "session" ||
		c.config.Auth.Username == "" || c.config.Auth.Password == "" {
		return nil, false, nil
	}

	session, csrf, err := loginWithPassword(ctx, c.base, c.config.Auth.Username, c.config.Auth.Password)
	if err != nil {
		return nil, false, nil
	}
	c.config.Auth.SessionToken = session
	c.config.Auth.CSRFToken = csrf
	if err := saveConfig(c.config); err != nil {
		// Best-effort: the refreshed session/CSRF token still works for the
		// rest of this run, it just won't be persisted to disk for next time.
		slog.Warn("cli: failed to persist refreshed session config", "error", err)
	}
	result, err := c.doRetry(ctx, method, path, body, true)
	return result, true, err
}
