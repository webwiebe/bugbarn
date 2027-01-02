package ingestproc

import (
	"context"
	"encoding/base64"
	"errors"

	"github.com/wiebe-xyz/bugbarn/internal/analytics"
	"github.com/wiebe-xyz/bugbarn/internal/apperr"
	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/queue"
	"github.com/wiebe-xyz/bugbarn/internal/storage"
)

// PageViewStore stores a page view; *storage.Store satisfies it.
type PageViewStore interface {
	EnsureProject(ctx context.Context, slug string) (domain.Project, error)
	DefaultProjectID() int64
	InsertPageView(ctx context.Context, pv analytics.PageView) error
}

// SetPageViews wires the store for queued page views; without it they are dropped.
func (c *Consumer) SetPageViews(s PageViewStore) { c.pageViews = s }

// persistPageView stores a queued page view with the time the reader received it.
func (p *itemPersister) persistPageView(ctx context.Context, item queue.Item) itemOutcome {
	if p.pageViews == nil {
		p.logger.Warn("dropping page view: no analytics store configured")
		return outcomeDropped
	}
	body, err := base64.StdEncoding.DecodeString(item.BodyBase64)
	var pv analytics.PageView
	if err == nil {
		pv, err = analytics.ParsePageView(body, item.ReceivedAt)
	}
	if err != nil {
		p.logger.Warn("drop undecodable page view", "error", err)
		return outcomeDecodeError
	}
	for attempt := 1; attempt <= consumerMaxRetries; attempt++ {
		err := p.storePageView(ctx, item.ProjectSlug, pv)
		switch {
		case err == nil:
			return outcomeSuccess
		case errors.Is(err, apperr.ErrInvalidInput):
			p.logger.Warn("drop refused page view", "project", item.ProjectSlug, "error", err)
			return outcomeDropped
		case ctx.Err() != nil:
			return outcomeTransientDrop
		case !storage.IsTransient(err):
			p.logger.Error("drop page view after persist error", "project", item.ProjectSlug, "error", err)
			return outcomePersistError
		case !waitBackoff(ctx, attempt):
			return outcomeTransientDrop
		}
	}
	p.logger.Error("drop page view after exhausting retries", "project", item.ProjectSlug)
	return outcomeRetryExhausted
}

// storePageView writes pv to the named project, or the default one.
func (p *itemPersister) storePageView(ctx context.Context, slug string, pv analytics.PageView) error {
	pv.ProjectID = p.pageViews.DefaultProjectID()
	if slug != "" {
		project, err := p.pageViews.EnsureProject(ctx, slug)
		if err != nil {
			return err
		}
		pv.ProjectID = project.ID
	}
	return p.pageViews.InsertPageView(ctx, pv)
}
