// Package monitors accepts check-ins from scheduled jobs and workers. A monitor
// that stays silent past its interval and grace is found by the miss detector;
// this package validates the input and records the latest signal.
package monitors

import (
	"context"
	"errors"
	"log/slog"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/wiebe-xyz/bugbarn/internal/apperr"
	"github.com/wiebe-xyz/bugbarn/internal/cronexpr"
	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

const (
	// MinInterval and MaxInterval bound how often a monitor can be expected.
	MinInterval = time.Minute
	MaxInterval = 31 * 24 * time.Hour
	// MaxMessageLen caps the free text of a check-in.
	MaxMessageLen = 200
	// reportTimeout bounds the incident report that follows a stored check-in.
	reportTimeout = 30 * time.Second
)

var slugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// Repository is the storage the service needs; *storage.MonitorStore satisfies it.
type Repository interface {
	RecordMonitorCheckIn(ctx context.Context, in domain.MonitorCheckIn) (domain.MonitorCheckInResult, error)
	GetMonitor(ctx context.Context, projectID int64, slug string) (domain.Monitor, error)
	ListMonitors(ctx context.Context, projectID int64) ([]domain.Monitor, error)
	MarkMonitorEmitted(ctx context.Context, id int64, now time.Time) error
	ListEnabledMonitors(ctx context.Context) ([]domain.Monitor, error)
	DeleteMonitor(ctx context.Context, projectID int64, slug string) error
}

// Reporter turns incidents into issues; *monitorwatch.Reporter satisfies it.
type Reporter interface {
	Errored(ctx context.Context, m domain.Monitor, message string) error
	Recovered(ctx context.Context, m domain.Monitor, at time.Time) error
}

// Service validates and records check-ins.
type Service struct {
	repo     Repository
	reporter Reporter
	logger   *slog.Logger
	now      func() time.Time
}

// New builds the service over repo.
func New(repo Repository, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{repo: repo, logger: logger.With("service", "monitors"), now: time.Now}
}

// SetReporter wires the issue reporting. Without one, check-ins are recorded
// and nothing opens or resolves an issue.
func (s *Service) SetReporter(r Reporter) { s.reporter = r }

// SetClock replaces the time source. Tests use it to fix the check-in time.
func (s *Service) SetClock(now func() time.Time) { s.now = now }

// CheckInInput is one check-in. Interval, Schedule, Timezone and Grace are
// optional: sent, they create or update the monitor; left out, the stored
// values stay. Interval and Schedule exclude each other. Schedule is a 5-field
// cron expression evaluated in Timezone (an IANA name, UTC when empty).
type CheckInInput struct {
	Slug     string
	Status   string
	Message  string
	Interval *time.Duration
	Grace    *time.Duration
	Schedule string
	Timezone string
	// At is when the job sent the check-in. Zero means now.
	At time.Time
}

// CheckInResult is the monitor after the check-in. Message is the cleaned
// text, kept for the event the miss detector emits; it is not stored.
type CheckInResult struct {
	Monitor       domain.Monitor
	Created       bool
	PreviousState string
	Message       string
}

// Validate reports what is wrong with a check-in that needs no stored monitor
// to judge. A reader applies it before it queues one.
func Validate(in CheckInInput) error {
	if !slugPattern.MatchString(in.Slug) {
		return apperr.InvalidInput("monitor slug must be 1-64 characters of a-z, 0-9, '.', '_' or '-'", nil)
	}
	if in.Status != domain.CheckInOK && in.Status != domain.CheckInError {
		return apperr.InvalidInput(`status must be "ok" or "error"`, nil)
	}
	return validateTimings(in)
}

// CheckIn validates the input and records it for a project.
func (s *Service) CheckIn(ctx context.Context, projectID int64, in CheckInInput) (CheckInResult, error) {
	if err := Validate(in); err != nil {
		return CheckInResult{}, err
	}
	at := in.At
	if at.IsZero() {
		at = s.now()
	}
	rec := domain.MonitorCheckIn{
		ProjectID: projectID, Slug: in.Slug, Status: in.Status,
		Interval: in.Interval, Grace: in.Grace, At: at.UTC(),
	}
	if schedule := strings.Join(strings.Fields(in.Schedule), " "); schedule != "" {
		rec.Schedule = &schedule
	}
	if in.Timezone != "" {
		rec.Timezone = &in.Timezone
	}
	res, err := s.repo.RecordMonitorCheckIn(ctx, rec)
	if err != nil {
		// A busy store answers 503 and the job retries, so only an internal
		// failure is reported. A canceled request loses one beat of a job that
		// sends the next one on schedule; LogFailure keeps that at WARN.
		if errors.Is(err, apperr.ErrInternal) {
			apperr.LogFailure(ctx, s.logger, "monitor check-in lost", err, "project_id", projectID, "monitor", in.Slug)
		}
		return CheckInResult{}, err
	}
	out := CheckInResult{
		Monitor: res.Monitor, Created: res.Created, PreviousState: res.PreviousState,
		Message: cleanMessage(in.Message),
	}
	// The check-in is stored, and a recovery is only reported on the beat that
	// flips the state. A client that hangs up or a pod that stops now would
	// leave the incident issue open for good, so the report outlives the
	// request.
	reportCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), reportTimeout)
	defer cancel()
	if !res.Stale {
		s.report(reportCtx, out)
	}
	return out, nil
}

// report opens an issue for an error check-in and resolves the open ones when
// a monitor recovers. A failure is logged and does not fail the check-in: the
// job did report in, and an unreported error check-in is not marked as sent.
func (s *Service) report(ctx context.Context, res CheckInResult) {
	if s.reporter == nil {
		return
	}
	m, now := res.Monitor, s.now().UTC()
	switch {
	case m.State == domain.MonitorStateError && m.NeedsReport(now):
		if err := s.reporter.Errored(ctx, m, res.Message); err != nil {
			apperr.LogFailure(ctx, s.logger, "monitor error check-in not reported", err, "project_id", m.ProjectID, "monitor", m.Slug)
			return
		}
		if err := s.repo.MarkMonitorEmitted(ctx, m.ID, now); err != nil {
			apperr.LogFailure(ctx, s.logger, "monitor report not recorded", err, "project_id", m.ProjectID, "monitor", m.Slug)
		}
	case m.State == domain.MonitorStateOK && res.PreviousState != domain.MonitorStateOK:
		if err := s.reporter.Recovered(ctx, m, now); err != nil {
			apperr.LogFailure(ctx, s.logger, "monitor recovery not recorded", err, "project_id", m.ProjectID, "monitor", m.Slug)
		}
	}
}

// ListAll returns the enabled monitors of every active project, with their
// project slug.
func (s *Service) ListAll(ctx context.Context) ([]domain.Monitor, error) {
	monitors, err := s.repo.ListEnabledMonitors(ctx)
	if err != nil {
		apperr.LogFailure(ctx, s.logger, "list enabled monitors", err)
	}
	return monitors, err
}

// Delete removes a monitor. Its issues are left as they are.
func (s *Service) Delete(ctx context.Context, projectID int64, slug string) error {
	err := s.repo.DeleteMonitor(ctx, projectID, slug)
	if err != nil {
		apperr.LogFailure(ctx, s.logger, "monitor delete failed", err, "project_id", projectID, "monitor", slug)
	}
	return err
}

// List returns the monitors of a project.
func (s *Service) List(ctx context.Context, projectID int64) ([]domain.Monitor, error) {
	monitors, err := s.repo.ListMonitors(ctx, projectID)
	if err != nil {
		apperr.LogFailure(ctx, s.logger, "list monitors", err, "project_id", projectID)
	}
	return monitors, err
}

func validateTimings(in CheckInInput) error {
	if err := validateInterval(in); err != nil {
		return err
	}
	if err := validateGrace(in.Interval, in.Grace); err != nil {
		return err
	}
	return validateSchedule(in.Schedule, in.Timezone)
}

func validateInterval(in CheckInInput) error {
	interval := in.Interval
	if interval == nil {
		return nil
	}
	if in.Schedule != "" {
		return apperr.InvalidInput("send an interval or a schedule, not both", nil)
	}
	if in.Timezone != "" {
		return apperr.InvalidInput("timezone needs a schedule, not an interval", nil)
	}
	if *interval < MinInterval || *interval > MaxInterval {
		return apperr.InvalidInput("interval must be between 1m and 31d", nil)
	}
	return nil
}

func validateGrace(interval, grace *time.Duration) error {
	if grace != nil && *grace < 0 {
		return apperr.InvalidInput("grace must not be negative", nil)
	}
	if interval != nil && grace != nil && *grace > *interval {
		return apperr.InvalidInput("grace must not exceed the interval", nil)
	}
	if grace != nil && *grace > MaxInterval {
		return apperr.InvalidInput("grace must not exceed 31d", nil)
	}
	return nil
}

func validateSchedule(schedule, timezone string) error {
	if schedule != "" {
		if _, err := cronexpr.Parse(schedule); err != nil {
			return apperr.InvalidInput("schedule: "+err.Error(), err)
		}
	}
	if timezone != "" {
		if _, err := time.LoadLocation(timezone); err != nil {
			return apperr.InvalidInput(`timezone must be an IANA name such as "Europe/Amsterdam"`, err)
		}
	}
	return nil
}

// cleanMessage trims the text and cuts it at MaxMessageLen characters.
func cleanMessage(msg string) string {
	msg = strings.TrimSpace(msg)
	if utf8.RuneCountInString(msg) <= MaxMessageLen {
		return msg
	}
	return string([]rune(msg)[:MaxMessageLen])
}
