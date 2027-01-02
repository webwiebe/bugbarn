package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/wiebe-xyz/bugbarn/internal/queue"
	monitorsvc "github.com/wiebe-xyz/bugbarn/internal/service/monitors"
)

const (
	// checkInAnswerTimeout is how long a reader waits for the writer before it
	// queues a check-in. Jobs hang up after a few seconds.
	checkInAnswerTimeout = 2 * time.Second
	// checkInPublishTimeout bounds the queue write, retries included.
	checkInPublishTimeout = 10 * time.Second
)

// CheckInQueue is the write queue as the check-in path uses it;
// *queue.RedisQueue satisfies it.
type CheckInQueue interface {
	Publish(ctx context.Context, items []queue.Item) error
}

// SetCheckInQueue lets a reader keep a check-in while the writer is down or
// busy, such as during a migration (#319).
func (s *Server) SetCheckInQueue(q CheckInQueue) { s.checkInQueue = q }

// forwardOrQueueCheckIn hands a check-in to the writer and, when the writer
// does not answer in time, queues it with the time it arrived. A check-in the
// reader cannot queue goes the held forward, which also produces the error
// answer for a bad request.
func (s *Server) forwardOrQueueCheckIn(w http.ResponseWriter, r *http.Request) {
	received := time.Now().UTC()
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64*1024))
	if err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	rewind := func() { r.Body = io.NopCloser(bytes.NewReader(raw)) }
	rewind()
	if s.writeForwarder.TryForward(w, r, checkInAnswerTimeout) {
		return
	}
	slug := r.PathValue("slug")
	if item, ok := s.checkInItem(r, slug, raw, received); ok {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), checkInPublishTimeout)
		defer cancel()
		// A failed publish falls through to the held forward below.
		if err := s.checkInQueue.Publish(ctx, []queue.Item{item}); err == nil {
			trace.SpanFromContext(r.Context()).SetAttributes(attribute.Bool("checkin.queued", true))
			w.Header().Set("Cache-Control", "no-store")
			writeJSONStatus(w, http.StatusAccepted, map[string]any{"accepted": true, "queued": true, "monitor": slug})
			return
		}
	}
	rewind()
	s.writeForwarder.ForwardDetached(w, r, checkInForwardTimeout)
}

// checkInItem is the queue item of a check-in, and false when the reader cannot
// tell that the writer would accept it.
func (s *Server) checkInItem(r *http.Request, slug string, raw []byte, received time.Time) (queue.Item, bool) {
	var body checkInBody
	if err := json.Unmarshal(raw, &body); err != nil {
		return queue.Item{}, false
	}
	in := monitorsvc.CheckInInput{Slug: slug, Status: body.Status, Schedule: body.Schedule, Timezone: body.Timezone}
	var err error
	if in.Interval, err = parseOptionalDuration("interval", body.Interval); err != nil {
		return queue.Item{}, false
	}
	if in.Grace, err = parseOptionalDuration("grace", body.Grace); err != nil {
		return queue.Item{}, false
	}
	if monitorsvc.Validate(in) != nil {
		return queue.Item{}, false
	}
	projectID, err := s.checkInProject(r)
	if err != nil {
		return queue.Item{}, false
	}
	payload, err := json.Marshal(queue.CheckIn{
		ProjectID: projectID, Slug: slug, Status: body.Status, Message: body.Message,
		Interval: body.Interval, Grace: body.Grace, Schedule: body.Schedule, Timezone: body.Timezone,
	})
	if err != nil {
		return queue.Item{}, false
	}
	return queue.Item{
		Kind: queue.KindCheckIn, ReceivedAt: received,
		BodyBase64: base64.StdEncoding.EncodeToString(payload),
	}, true
}
