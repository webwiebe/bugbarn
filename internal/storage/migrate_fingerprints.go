package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"log/slog"

	"github.com/wiebe-xyz/bugbarn/internal/event"
	"github.com/wiebe-xyz/bugbarn/internal/fingerprint"
)

type fingerprintUpdate struct {
	id             int64
	projectID      int64
	newFingerprint string
	newMaterial    string
	newExplanation []string
}

// fingerprintIssueRow is one issue as the fingerprint migration reads it.
type fingerprintIssueRow struct {
	id          int64
	projectID   int64
	fingerprint string
	material    string
	eventJSON   []byte
}

// recomputeFingerprint returns the update for an issue whose stored
// fingerprint differs from the one the current algorithm derives from its
// representative event. It reports false for supplied fingerprints, events
// that do not decode, and issues already up to date.
func recomputeFingerprint(r fingerprintIssueRow) (fingerprintUpdate, bool) {
	if !isComputedFingerprint(r.fingerprint, r.material) {
		return fingerprintUpdate{}, false
	}
	var evt event.Event
	if err := json.Unmarshal(r.eventJSON, &evt); err != nil {
		return fingerprintUpdate{}, false
	}
	fp := fingerprint.Fingerprint(evt)
	if fp == r.fingerprint {
		return fingerprintUpdate{}, false
	}
	snap := fingerprint.SnapshotFor(evt)
	return fingerprintUpdate{
		id:             r.id,
		projectID:      r.projectID,
		newFingerprint: fp,
		newMaterial:    snap.Material,
		newExplanation: snap.Explanation,
	}, true
}

func (s *core) migrateFingerprints(ctx context.Context) error {
	// The scan reads every issue with its representative event, 3.8 s in
	// production. It runs on the read pool so the single write connection stays
	// free for the check-ins that arrive while the writer starts (#300).
	rows, err := s.roDB.QueryContext(ctx, `
		SELECT id, project_id, fingerprint, fingerprint_material, representative_event_json
		FROM issues
		WHERE fingerprint_material != ''`)
	if err != nil {
		return wrapErr(err, "migrateFingerprints")
	}

	var issues []fingerprintIssueRow
	for rows.Next() {
		var r fingerprintIssueRow
		if err := rows.Scan(&r.id, &r.projectID, &r.fingerprint, &r.material, &r.eventJSON); err != nil {
			rows.Close()
			return wrapErr(err, "migrateFingerprints")
		}
		issues = append(issues, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return wrapErr(err, "migrateFingerprints")
	}

	var updates []fingerprintUpdate
	for _, r := range issues {
		if u, ok := recomputeFingerprint(r); ok {
			updates = append(updates, u)
		}
	}

	if len(updates) == 0 {
		return nil
	}

	slog.Info("recomputing fingerprints", "count", len(updates))

	const batchSize = 100
	for start := 0; start < len(updates); start += batchSize {
		end := start + batchSize
		if end > len(updates) {
			end = len(updates)
		}
		if err := s.applyFingerprintBatch(ctx, updates[start:end]); err != nil {
			return wrapErr(err, "migrateFingerprints")
		}
	}
	return nil
}

// isComputedFingerprint reports whether fp is the hash BugBarn derived from
// material, as opposed to a fingerprint the SDK or reporter supplied (e.g.
// Alertmanager's "alertmanager:<fp>"). The ingest path stores the material
// for both, so a non-empty material alone does not tell them apart.
//
// Only computed fingerprints may be recomputed: an override groups on
// something the material does not contain, so re-hashing it would split the
// issue from its future events and merge distinct overrides that share
// material (#188). An issue from an older algorithm still passes, because its
// stored fingerprint is the hash of its stored, older material.
func isComputedFingerprint(fp, material string) bool {
	sum := sha256.Sum256([]byte(material))
	return fp == hex.EncodeToString(sum[:])
}

func (s *core) applyFingerprintBatch(ctx context.Context, batch []fingerprintUpdate) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return wrapErr(err, "applyFingerprintBatch")
	}
	defer tx.Rollback()

	for _, u := range batch {
		var keeperID int64
		err := tx.QueryRowContext(ctx, `
			SELECT id FROM issues
			WHERE project_id = ? AND fingerprint = ? AND id != ?`,
			u.projectID, u.newFingerprint, u.id,
		).Scan(&keeperID)

		explanationJSON, _ := json.Marshal(u.newExplanation)

		if err == nil {
			if !s.mergeFingerprintCollisions {
				// Another issue already holds this fingerprint. Leave this one
				// as it is; new events group onto the keeper.
				continue
			}
			if err := mergeIntoKeeper(ctx, tx, u, keeperID); err != nil {
				return wrapErr(err, "applyFingerprintBatch")
			}
		} else {
			if err := rewriteFingerprint(ctx, tx, u, string(explanationJSON)); err != nil {
				return wrapErr(err, "applyFingerprintBatch")
			}
		}
	}

	return tx.Commit()
}

// mergeIntoKeeper folds issue u into the existing keeper issue that already
// carries the recomputed fingerprint, then deletes u.
func mergeIntoKeeper(ctx context.Context, tx *sql.Tx, u fingerprintUpdate, keeperID int64) error {
	if _, err := tx.ExecContext(ctx, `
		UPDATE events SET issue_id = ? WHERE issue_id = ?`,
		keeperID, u.id); err != nil {
		return wrapErr(err, "mergeIntoKeeper")
	}
	// Fold the facet set into the keeper's rather than reassigning it: both
	// issues can already carry the same (key, value), and issue_facets is a
	// distinct set whose primary key would reject the duplicate.
	if _, err := tx.ExecContext(ctx, `
		INSERT OR IGNORE INTO issue_facets (project_id, issue_id, facet_key, facet_value)
		SELECT project_id, ?, facet_key, facet_value FROM issue_facets WHERE issue_id = ?`,
		keeperID, u.id); err != nil {
		return wrapErr(err, "mergeIntoKeeper")
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM issue_facets WHERE issue_id = ?`, u.id); err != nil {
		return wrapErr(err, "mergeIntoKeeper")
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE issues SET
			event_count = (SELECT COUNT(*) FROM events WHERE issue_id = ?),
			first_seen = (SELECT MIN(observed_at) FROM events WHERE issue_id = ?),
			last_seen = (SELECT MAX(observed_at) FROM events WHERE issue_id = ?),
			updated_at = CURRENT_TIMESTAMP
		WHERE id = ?`,
		keeperID, keeperID, keeperID, keeperID); err != nil {
		return wrapErr(err, "mergeIntoKeeper")
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM issues WHERE id = ?`, u.id); err != nil {
		return wrapErr(err, "mergeIntoKeeper")
	}
	slog.Info("merged issue", "from_id", u.id, "into_id", keeperID, "fingerprint", u.newFingerprint)
	return nil
}

// rewriteFingerprint updates issue u and its events in place with the
// recomputed fingerprint when no keeper issue exists to merge into.
func rewriteFingerprint(ctx context.Context, tx *sql.Tx, u fingerprintUpdate, explanationJSON string) error {
	if _, err := tx.ExecContext(ctx, `
		UPDATE issues SET fingerprint = ?, fingerprint_material = ?, fingerprint_explanation_json = ?, updated_at = CURRENT_TIMESTAMP
		WHERE id = ?`,
		u.newFingerprint, u.newMaterial, explanationJSON, u.id); err != nil {
		return wrapErr(err, "rewriteFingerprint")
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE events SET fingerprint = ?, fingerprint_material = ?
		WHERE issue_id = ?`,
		u.newFingerprint, u.newMaterial, u.id); err != nil {
		return wrapErr(err, "rewriteFingerprint")
	}
	return nil
}
