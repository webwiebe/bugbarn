package projects

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/wiebe-xyz/bugbarn/internal/apperr"
	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

// recordSpans installs an in-memory tracer provider for one test. The tests that
// use it do not run in parallel: the provider is a process global.
func recordSpans(t *testing.T) *tracetest.InMemoryExporter {
	t.Helper()
	exporter := tracetest.NewInMemoryExporter()
	prev := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter)))
	t.Cleanup(func() { otel.SetTracerProvider(prev) })
	return exporter
}

func logLines(t *testing.T, buf *bytes.Buffer) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, raw := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if raw == "" {
			continue
		}
		var line map[string]any
		if err := json.Unmarshal([]byte(raw), &line); err != nil {
			t.Fatalf("log line %q: %v", raw, err)
		}
		out = append(out, line)
	}
	return out
}

// Every call on the repository goes through traced, so a reader that could not
// read the database logs the caller on each of them, not on BySlug alone (#230).
func TestEveryCallLogsAnUnavailableReadWithItsCaller(t *testing.T) {
	calls := map[string]func(context.Context, *Service) error{
		"List":          func(ctx context.Context, s *Service) error { _, err := s.List(ctx); return err },
		"Ensure":        func(ctx context.Context, s *Service) error { _, err := s.Ensure(ctx, "p"); return err },
		"BySlug":        func(ctx context.Context, s *Service) error { _, err := s.BySlug(ctx, "p"); return err },
		"ListAliases":   func(ctx context.Context, s *Service) error { _, err := s.ListAliases(ctx); return err },
		"ListGroups":    func(ctx context.Context, s *Service) error { _, err := s.ListGroups(ctx); return err },
		"GetSettings":   func(ctx context.Context, s *Service) error { _, err := s.GetSettings(ctx); return err },
		"ListAPIKeys":   func(ctx context.Context, s *Service) error { _, err := s.ListAPIKeys(ctx); return err },
		"SilenceWatch":  func(ctx context.Context, s *Service) error { _, err := s.SilenceWatch(ctx, "p"); return err },
		"ValidAPIKey":   func(ctx context.Context, s *Service) error { _, _, _, err := s.ValidAPIKeySHA256(ctx, "h"); return err },
		"ListRevokedKs": func(ctx context.Context, s *Service) error { _, err := s.ListSetupKeyRevocations(ctx); return err },
	}
	info := domain.RequestInfo{Route: "GET /api/v1/projects", UserAgent: "bugbarn-go/1.0"}
	for name, run := range calls {
		var buf bytes.Buffer
		svc := New(&fakeRepo{err: apperr.Unavailable("db", errors.New("(264)"))}, slog.New(slog.NewJSONHandler(&buf, nil)))
		if err := run(domain.WithRequestInfo(context.Background(), info), svc); !errors.Is(err, apperr.ErrUnavailable) {
			t.Fatalf("%s: err = %v, want ErrUnavailable", name, err)
		}
		lines := logLines(t, &buf)
		if len(lines) != 1 {
			t.Fatalf("%s logged %d lines, want 1: %s", name, len(lines), buf.String())
		}
		line := lines[0]
		msg, _ := line["msg"].(string)
		if line["level"] != "ERROR" || !strings.HasSuffix(msg, ": database unavailable on this reader") ||
			line["route"] != info.Route || line["user_agent"] != info.UserAgent {
			t.Errorf("%s logged %v, want an ERROR naming the caller", name, line)
		}
	}
}

// A call whose context ended failed because of that, so it logs at WARN and files
// no bug against ourselves.
func TestUnavailableReadOfACancelledCallLogsWarn(t *testing.T) {
	var buf bytes.Buffer
	svc := New(&fakeRepo{err: apperr.Unavailable("db", errors.New("(264)"))}, slog.New(slog.NewJSONHandler(&buf, nil)))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := svc.List(ctx); err == nil {
		t.Fatal("want an error")
	}
	lines := logLines(t, &buf)
	if len(lines) != 1 || lines[0]["level"] != "WARN" {
		t.Errorf("logged %v, want one WARN line", lines)
	}
}

// A failure marks the span as failed, a not-found result does not, and a call
// that succeeds, including a delete of a project that is already gone, leaves it
// unset.
func TestTracedMarksTheSpanOfAFailedCall(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		run  func(context.Context, *Service) error
		want codes.Code
	}{
		{"internal error", apperr.Internal("boom", errors.New("disk")),
			func(ctx context.Context, s *Service) error { _, err := s.BySlug(ctx, "p"); return err }, codes.Error},
		{"not found", apperr.NotFound("project not found", nil),
			func(ctx context.Context, s *Service) error { _, err := s.BySlug(ctx, "p"); return err }, codes.Unset},
		{"delete of a missing project", apperr.NotFound("project not found", nil),
			func(ctx context.Context, s *Service) error { return s.Delete(ctx, "p") }, codes.Unset},
		{"success", nil,
			func(ctx context.Context, s *Service) error { _, err := s.List(ctx); return err }, codes.Unset},
	} {
		exporter := recordSpans(t)
		svc := New(&fakeRepo{err: tc.err}, slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil)))
		_ = tc.run(context.Background(), svc)
		spans := exporter.GetSpans()
		if len(spans) != 1 {
			t.Fatalf("%s: %d spans, want 1", tc.name, len(spans))
		}
		if got := spans[0].Status.Code; got != tc.want {
			t.Errorf("%s: span %q status = %v, want %v", tc.name, spans[0].Name, got, tc.want)
		}
		if !strings.HasPrefix(spans[0].Name, "service.projects.") {
			t.Errorf("%s: span name %q", tc.name, spans[0].Name)
		}
	}
}
