package ingestproc

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/apperr"
	"github.com/wiebe-xyz/bugbarn/internal/queue"
	monitorsvc "github.com/wiebe-xyz/bugbarn/internal/service/monitors"
	"github.com/wiebe-xyz/bugbarn/internal/storage"
)

// CheckInRecorder stores a monitor check-in; *monitors.Service satisfies it.
type CheckInRecorder interface {
	CheckIn(ctx context.Context, projectID int64, in monitorsvc.CheckInInput) (monitorsvc.CheckInResult, error)
}

// SetCheckIns wires the store for queued check-ins; without it they are dropped.
func (c *Consumer) SetCheckIns(r CheckInRecorder) { c.checkIns = r }

// persistCheckIn records a queued check-in at the time the job sent it.
func (p *itemPersister) persistCheckIn(ctx context.Context, item queue.Item) itemOutcome {
	if p.checkIns == nil {
		p.logger.Warn("dropping check-in: no monitor service configured")
		return outcomeDropped
	}
	projectID, in, err := decodeCheckIn(item)
	if err != nil {
		p.logger.Error("drop undecodable check-in", "error", err)
		return outcomeDecodeError
	}
	for attempt := 1; attempt <= consumerMaxRetries; attempt++ {
		_, err := p.checkIns.CheckIn(ctx, projectID, in)
		switch {
		case err == nil:
			return outcomeSuccess
		case errors.Is(err, apperr.ErrNotFound), errors.Is(err, apperr.ErrInvalidInput):
			// The writer would have refused it directly too.
			p.logger.Warn("drop refused check-in", "project_id", projectID, "monitor", in.Slug, "error", err)
			return outcomeDropped
		case ctx.Err() != nil:
			return outcomeTransientDrop
		case !storage.IsTransient(err):
			p.logger.Error("drop check-in after persist error", "project_id", projectID, "monitor", in.Slug, "error", err)
			return outcomePersistError
		case !waitBackoff(ctx, attempt):
			return outcomeTransientDrop
		}
	}
	p.logger.Error("drop check-in after exhausting retries", "project_id", projectID, "monitor", in.Slug)
	return outcomeRetryExhausted
}

func decodeCheckIn(item queue.Item) (int64, monitorsvc.CheckInInput, error) {
	var c queue.CheckIn
	raw, err := base64.StdEncoding.DecodeString(item.BodyBase64)
	if err == nil {
		err = json.Unmarshal(raw, &c)
	}
	if err != nil {
		return 0, monitorsvc.CheckInInput{}, err
	}
	in := monitorsvc.CheckInInput{
		Slug: c.Slug, Status: c.Status, Message: c.Message,
		Schedule: c.Schedule, Timezone: c.Timezone, At: item.ReceivedAt,
	}
	for _, d := range []struct {
		value string
		into  **time.Duration
	}{{c.Interval, &in.Interval}, {c.Grace, &in.Grace}} {
		if d.value == "" {
			continue
		}
		parsed, err := time.ParseDuration(d.value)
		if err != nil {
			return 0, monitorsvc.CheckInInput{}, err
		}
		*d.into = &parsed
	}
	return c.ProjectID, in, nil
}
