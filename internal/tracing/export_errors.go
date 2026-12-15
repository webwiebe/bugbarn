package tracing

import (
	"log/slog"
	"sync"
	"time"
)

// exportErrorEvery spaces the log lines of failed span exports. A SpanBarn that
// is down fails every batch, and one line per batch would bury the log.
const exportErrorEvery = time.Minute

// exportErrors turns the errors the OpenTelemetry SDK reports on its own into
// slog warnings. Without a handler the SDK writes them to the standard logger,
// where nothing counts them: a failing exporter left no trace in bb logs, and
// nobody could say how often it fired or what the endpoint answered.
//
// It logs at WARN because the spans are best effort and a lost batch loses no
// event. At most one line per exportErrorEvery goes out; it carries the number
// of errors held back since the last line.
type exportErrors struct {
	mu         sync.Mutex
	now        func() time.Time
	lastLogged time.Time
	held       int
}

func newExportErrors() *exportErrors { return &exportErrors{now: time.Now} }

// Handle implements otel.ErrorHandler.
func (e *exportErrors) Handle(err error) {
	if err == nil {
		return
	}
	e.mu.Lock()
	now := e.now()
	if !e.lastLogged.IsZero() && now.Sub(e.lastLogged) < exportErrorEvery {
		e.held++
		e.mu.Unlock()
		return
	}
	held := e.held
	e.held, e.lastLogged = 0, now
	e.mu.Unlock()
	slog.Warn("tracing: span export failed", "error", err, "held_back", held)
}
