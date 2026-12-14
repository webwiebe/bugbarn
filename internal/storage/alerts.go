package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/apperr"
	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

const alertIDPrefix = "alert-"

// alertSelectAll selects every alert column with its project slug. Callers
// append the WHERE and ORDER BY clauses.
const alertSelectAll = `
SELECT
	a.id,
	a.name,
	a.enabled,
	a.severity,
	a.rule_json,
	a.webhook_url,
	a.email_to,
	a.condition,
	a.param,
	a.threshold,
	a.cooldown_minutes,
	a.last_fired_at,
	a.created_at,
	a.updated_at,
	COALESCE(p.slug, '') AS project_slug
FROM alerts a
LEFT JOIN projects p ON p.id = a.project_id`

func (s *AlertStore) ListAlerts(ctx context.Context) ([]domain.Alert, error) {
	projectID, ok := domain.ProjectIDFromContext(ctx)
	if !ok || projectID <= 0 {
		projectID = s.defaultProjectID
	}

	query := alertSelectAll + "\nORDER BY a.id DESC"
	var args []any
	if projectID != 0 {
		query = alertSelectAll + "\nWHERE a.project_id = ?\nORDER BY a.id DESC"
		args = []any{projectID}
	}

	rows, err := s.readDB().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var alerts []domain.Alert
	for rows.Next() {
		item, err := scanAlertWithProject(rows)
		if err != nil {
			return nil, err
		}
		alerts = append(alerts, item)
	}
	return alerts, rows.Err()
}

func (s *AlertStore) GetAlert(ctx context.Context, alertID string) (domain.Alert, error) {
	rowID, err := parseID(alertIDPrefix, alertID)
	if err != nil {
		return domain.Alert{}, err
	}
	projectID, ok := domain.ProjectIDFromContext(ctx)
	if !ok || projectID <= 0 {
		projectID = s.defaultProjectID
	}

	const sel = `
SELECT
	a.id,
	a.name,
	a.enabled,
	a.severity,
	a.rule_json,
	a.webhook_url,
	a.email_to,
	a.condition,
	a.param,
	a.threshold,
	a.cooldown_minutes,
	a.last_fired_at,
	a.created_at,
	a.updated_at,
	COALESCE(p.slug, '') AS project_slug
FROM alerts a
LEFT JOIN projects p ON p.id = a.project_id`

	var row *sql.Row
	if projectID != 0 {
		row = s.readDB().QueryRowContext(ctx, sel+`
WHERE a.project_id = ? AND a.id = ?`, projectID, rowID)
	} else {
		row = s.readDB().QueryRowContext(ctx, sel+`
WHERE a.id = ?`, rowID)
	}
	alert, err := scanAlertWithProject(row)
	if err != nil {
		return domain.Alert{}, wrapNotFound(err, "alert not found")
	}
	return alert, nil
}

func (s *AlertStore) CreateAlert(ctx context.Context, alert domain.Alert) (domain.Alert, error) {
	if strings.TrimSpace(alert.Name) == "" {
		return domain.Alert{}, apperr.InvalidInput("alert name is required", nil)
	}
	if alert.Rule == nil {
		alert.Rule = map[string]any{}
	}
	now := time.Now().UTC()
	projectID, ok := domain.ProjectIDFromContext(ctx)
	if !ok || projectID <= 0 {
		projectID = s.defaultProjectID
	}
	res, err := s.db.ExecContext(ctx, `
INSERT INTO alerts (
	project_id,
	name,
	enabled,
	severity,
	rule_json,
	webhook_url,
	email_to,
	condition,
	param,
	threshold,
	cooldown_minutes
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		projectID,
		alert.Name,
		boolToInt(alert.Enabled),
		alert.Severity,
		mustMarshalObject(alert.Rule),
		alert.WebhookURL,
		alert.EmailTo,
		alert.Condition,
		alert.Param,
		alert.Threshold,
		alert.CooldownMinutes,
	)
	if err != nil {
		return domain.Alert{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return domain.Alert{}, err
	}
	alert.ID = formatID(alertIDPrefix, id)
	alert.CreatedAt = now
	alert.UpdatedAt = now
	return alert, nil
}

func (s *AlertStore) UpdateAlert(ctx context.Context, alertID string, alert domain.Alert) (domain.Alert, error) {
	rowID, err := parseID(alertIDPrefix, alertID)
	if err != nil {
		return domain.Alert{}, err
	}
	if strings.TrimSpace(alert.Name) == "" {
		return domain.Alert{}, apperr.InvalidInput("alert name is required", nil)
	}
	if alert.Rule == nil {
		alert.Rule = map[string]any{}
	}
	projectID, ok := domain.ProjectIDFromContext(ctx)
	if !ok || projectID <= 0 {
		projectID = s.defaultProjectID
	}
	if _, err := s.db.ExecContext(ctx, `
UPDATE alerts
SET name = ?, enabled = ?, severity = ?, rule_json = ?,
    webhook_url = ?, email_to = ?, condition = ?, param = ?, threshold = ?, cooldown_minutes = ?,
    updated_at = CURRENT_TIMESTAMP
WHERE project_id = ? AND id = ?`,
		alert.Name,
		boolToInt(alert.Enabled),
		alert.Severity,
		mustMarshalObject(alert.Rule),
		alert.WebhookURL,
		alert.EmailTo,
		alert.Condition,
		alert.Param,
		alert.Threshold,
		alert.CooldownMinutes,
		projectID,
		rowID,
	); err != nil {
		return domain.Alert{}, wrapErr(err, "update alert")
	}
	return s.GetAlert(ctx, alertID)
}

func (s *AlertStore) DeleteAlert(ctx context.Context, alertID string) error {
	rowID, err := parseID(alertIDPrefix, alertID)
	if err != nil {
		return err
	}
	projectID, ok := domain.ProjectIDFromContext(ctx)
	if !ok || projectID <= 0 {
		projectID = s.defaultProjectID
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM alerts WHERE project_id = ? AND id = ?`, projectID, rowID)
	if err != nil {
		return wrapErr(err, "delete alert")
	}
	deleted, err := res.RowsAffected()
	if err != nil {
		return wrapErr(err, "delete alert")
	}
	if deleted == 0 {
		return apperr.NotFound("alert not found", nil)
	}
	return nil
}

func scanAlertWithProject(scanner interface {
	Scan(dest ...any) error
}) (domain.Alert, error) {
	var (
		id          int64
		item        domain.Alert
		ruleRaw     []byte
		lastFiredAt string
		createdAt   string
		updatedAt   string
		enabled     int
	)
	if err := scanner.Scan(
		&id,
		&item.Name,
		&enabled,
		&item.Severity,
		&ruleRaw,
		&item.WebhookURL,
		&item.EmailTo,
		&item.Condition,
		&item.Param,
		&item.Threshold,
		&item.CooldownMinutes,
		&lastFiredAt,
		&createdAt,
		&updatedAt,
		&item.ProjectSlug,
	); err != nil {
		return domain.Alert{}, err
	}
	item.ID = formatID(alertIDPrefix, id)
	item.Enabled = enabled != 0
	item.LastFiredAt, _ = parseTime(lastFiredAt)
	item.CreatedAt, _ = parseTime(createdAt)
	item.UpdatedAt, _ = parseTime(updatedAt)
	if len(ruleRaw) > 0 {
		if err := json.Unmarshal(ruleRaw, &item.Rule); err != nil {
			return domain.Alert{}, err
		}
	}
	if item.Rule == nil {
		item.Rule = map[string]any{}
	}
	return item, nil
}

func mustMarshalObject(value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		return "{}"
	}
	return string(data)
}
