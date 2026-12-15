package storage

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/event"
)

const (
	maxFacetKeysPerProject = 50
	maxFacetValuesPerKey   = 10_000

	// maxFacetValueLength bounds what the projection will store as a facet
	// value. Anything longer is a payload, not something a human filters issues
	// by, and it would sit in the primary key of every row that carries it.
	maxFacetValueLength = 200
)

// extractFacets pulls a fixed set of well-known fields from an event into a
// flat key→value map. Only non-empty string values are included.
func extractFacets(evt event.Event) map[string]string {
	out := make(map[string]string)

	resourceFields := []string{
		"host.name",
		"service.name",
		"telemetry.sdk.language",
		"deployment.environment",
	}
	for _, field := range resourceFields {
		if v := stringFromMap(evt.Resource, field); v != "" {
			out[field] = v
		}
	}

	attributeFields := []string{
		"http.route",
		"http.status_code",
		"http.method",
		"user_agent.original",
	}
	for _, field := range attributeFields {
		if v := stringFromMap(evt.Attributes, field); v != "" {
			out[field] = v
		}
	}

	if uid := userIDOf(evt); uid != "" {
		out["user.id"] = uid
	}

	if evt.Severity != "" {
		out["severity"] = evt.Severity
	}

	// environment: prefer attributes over resource
	if env := stringFromMap(evt.Attributes, "deployment.environment"); env != "" {
		out["environment"] = env
	} else if env := stringFromMap(evt.Resource, "deployment.environment"); env != "" {
		out["environment"] = env
	}

	if rel := releaseOf(evt); rel != "" {
		out["release"] = rel
	}

	return out
}

// userIDOf returns the id of the user an event reports: the structured user
// context first, then a user.id attribute for senders that flatten it. The id
// is a facet only; it never enters the fingerprint (#241, #227).
func userIDOf(evt event.Event) string {
	if evt.User.ID != "" {
		return evt.User.ID
	}
	return stringFromMap(evt.Attributes, "user.id")
}

// releaseOf returns the release an event reports. Senders spell it several
// ways; the first non-empty one wins, in this order: attributes.release,
// attributes.service.version, resource.service.version, attributes.app.version.
func releaseOf(evt event.Event) string {
	for _, c := range []struct {
		from map[string]any
		key  string
	}{
		{evt.Attributes, "release"},
		{evt.Attributes, "service.version"},
		{evt.Resource, "service.version"},
		{evt.Attributes, "app.version"},
	} {
		if v := stringFromMap(c.from, c.key); v != "" {
			return v
		}
	}
	return ""
}

// stringFromMap retrieves a string value from a map[string]any. It first tries
// the key as a literal (e.g. "host.name" stored flat), then falls back to a
// nested lookup (e.g. map["host"]["name"]).
func stringFromMap(m map[string]any, key string) string {
	if m == nil {
		return ""
	}

	// Helper to coerce a value to string.
	asString := func(v any) string {
		switch typed := v.(type) {
		case string:
			return typed
		case fmt.Stringer:
			return typed.String()
		case float64:
			if typed == float64(int64(typed)) {
				return fmt.Sprintf("%d", int64(typed))
			}
			return fmt.Sprintf("%g", typed)
		}
		return ""
	}

	// Try the literal key first (e.g. "host.name" → map["host.name"]).
	if v, ok := m[key]; ok {
		if s := asString(v); s != "" {
			return s
		}
	}

	// Fall back to nested lookup for dotted keys.
	parts := strings.SplitN(key, ".", 2)
	if len(parts) < 2 {
		return ""
	}
	sub, ok := m[parts[0]]
	if !ok {
		return ""
	}
	nested, ok := sub.(map[string]any)
	if !ok {
		return ""
	}
	return stringFromMap(nested, parts[1])
}

// PersistFacets records facet key/value pairs for an issue in the issue-level
// projection. The projection is a distinct set, so re-persisting a pair an
// issue already carries is a no-op rather than another row.
func (s *core) PersistFacets(ctx context.Context, issueID int64, facets map[string]string) error {
	if len(facets) == 0 {
		return nil
	}
	projectID, ok := domain.ProjectIDFromContext(ctx)
	if !ok {
		projectID = s.defaultProjectID
	}
	rows := make([]facetRow, 0, len(facets))
	for k, v := range facets {
		rows = append(rows, facetRow{key: k, value: v})
	}
	return s.projectFacets(ctx, projectID, issueID, rows)
}

// projectFacets is the one writer of issue_facets: every pair goes through the
// exclusions (facetProjectionExcluded) and the per-project key and per-key value
// caps (persistFacet), in one transaction. Rows are applied in the order given,
// so a caller that wants some keys to win the cap lists them first.
func (s *core) projectFacets(ctx context.Context, projectID, issueID int64, rows []facetRow) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return wrapErr(err, "projectFacets")
	}
	defer tx.Rollback()
	if err := projectFacetsIn(ctx, tx, projectID, issueID, rows); err != nil {
		return err
	}
	return tx.Commit()
}

// projectFacetsIn is projectFacets inside a transaction the caller commits.
func projectFacetsIn(ctx context.Context, tx *sql.Tx, projectID, issueID int64, rows []facetRow) error {
	// The distinct-key count is consulted ONLY to reject a genuinely new key once
	// the project is at its cap, so resolve it lazily. Counting up-front made
	// every event pay for a COUNT(DISTINCT facet_key) that scans every facet row
	// the project has ever written — in production that reached 46s per event and
	// held the single write connection for the whole of it, stalling ingest. In
	// steady state a project's key set is already established, every key exists,
	// and the count is never needed at all. Same reasoning as the EXISTS checks in
	// persistFacet below.
	keyCount := lazyFacetKeyCount(ctx, tx, projectID)

	for _, row := range rows {
		if strings.TrimSpace(row.key) == "" || strings.TrimSpace(row.value) == "" {
			continue
		}
		if facetProjectionExcluded(row.key, row.value) {
			continue
		}
		inserted, err := persistFacet(ctx, tx, projectID, issueID, row.key, row.value, keyCount)
		if err != nil {
			return wrapErr(err, "projectFacets")
		}
		if inserted {
			keyCount.inc()
		}
	}
	return nil
}

// facetProjectionExcluded reports whether a key/value pair is deliberately left
// out of the issue-level projection.
//
// issue_facets answers one question: which issues carry this key/value. A key
// whose value is unique per event answers it with "exactly one issue, always",
// so it filters nothing — while writing one row per event, which is the row
// explosion the projection exists to undo. Production carried a distinct trace
// id for each of 260k events. Message text is the same shape with a far larger
// value, and a stack trace is a payload. None of it is lost: the event keeps its
// full JSON, and the issue keeps its representative event.
func facetProjectionExcluded(key, value string) bool {
	switch key {
	case "message", "traceId", "spanId":
		return true
	case "exception":
		// The flattener cannot descend into event.Exception (a struct, not a
		// map), so it renders the whole thing — type, message and every stack
		// frame — into one value that is unique per event.
		return true
	}
	if strings.HasPrefix(key, "exception.stacktrace") {
		return true
	}
	return len(value) > maxFacetValueLength
}

// facetKeyCounter resolves a project's distinct facet-key count at most once per
// transaction, and only when a caller actually asks for it.
type facetKeyCounter struct {
	ctx       context.Context
	tx        *sql.Tx
	projectID int64
	n         int
	loaded    bool
}

func lazyFacetKeyCount(ctx context.Context, tx *sql.Tx, projectID int64) *facetKeyCounter {
	return &facetKeyCounter{ctx: ctx, tx: tx, projectID: projectID}
}

// get returns the project's distinct facet-key count, running the expensive
// COUNT(DISTINCT) only on the first call.
func (c *facetKeyCounter) get() (int, error) {
	if c.loaded {
		return c.n, nil
	}
	if err := c.tx.QueryRowContext(c.ctx,
		`SELECT COUNT(DISTINCT facet_key) FROM issue_facets WHERE project_id = ?`,
		c.projectID,
	).Scan(&c.n); err != nil {
		return 0, wrapErr(err, "get")
	}
	c.loaded = true
	return c.n, nil
}

// inc records a newly inserted key. Only meaningful once the count is loaded; if
// it never loaded, a later get() reads the inserted row from this same
// transaction anyway.
func (c *facetKeyCounter) inc() {
	if c.loaded {
		c.n++
	}
}

// persistFacet applies the cardinality guards for a single facet key/value and
// inserts it when allowed. It returns whether the inserted row introduced a new
// facet key for the project (so the caller can bump its key count).
func persistFacet(
	ctx context.Context, tx *sql.Tx, projectID, issueID int64, k, v string, keyCount *facetKeyCounter,
) (newKeyInserted bool, err error) {
	// An issue that already carries the pair needs nothing: the common case for
	// every event after the first of an issue. One lookup on the primary key
	// (project, key, value, issue) answers it, before any cap is consulted.
	var carried bool
	if err := tx.QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM issue_facets WHERE project_id = ? AND facet_key = ? AND facet_value = ? AND issue_id = ?)`,
		projectID, k, v, issueID,
	).Scan(&carried); err != nil {
		return false, wrapErr(err, "persistFacet")
	}
	if carried {
		return false, nil
	}

	// Determine whether this key is new to this project. EXISTS stops at the
	// first matching row; the old COUNT(*) counted every row for the key,
	// which on a high-frequency facet key meant scanning hundreds of
	// thousands of index entries per facet per event — the dominant cost in
	// event persistence. We only need the existence boolean.
	var keyExists bool
	if err := tx.QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM issue_facets WHERE project_id = ? AND facet_key = ?)`,
		projectID, k,
	).Scan(&keyExists); err != nil {
		return false, wrapErr(err, "persistFacet")
	}
	isNewKey := !keyExists

	// Cardinality guard: max 50 distinct keys per project. Only a new key can
	// breach the cap, so the count is resolved here rather than for every event.
	if isNewKey {
		n, err := keyCount.get()
		if err != nil {
			return false, wrapErr(err, "persistFacet")
		}
		if n >= maxFacetKeysPerProject {
			return false, nil
		}
	}

	// Determine whether this specific value is new for this key — again an
	// existence check, not a count.
	var valueExists bool
	if err := tx.QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM issue_facets WHERE project_id = ? AND facet_key = ? AND facet_value = ?)`,
		projectID, k, v,
	).Scan(&valueExists); err != nil {
		return false, wrapErr(err, "persistFacet")
	}
	isNewValue := !valueExists

	// Cardinality guard: max 10,000 distinct values per key.
	if isNewValue {
		var distinctValueCount int
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(DISTINCT facet_value) FROM issue_facets WHERE project_id = ? AND facet_key = ?`,
			projectID, k,
		).Scan(&distinctValueCount); err != nil {
			return false, wrapErr(err, "persistFacet")
		}
		if distinctValueCount >= maxFacetValuesPerKey {
			return false, nil
		}
	}

	// OR IGNORE because the projection is a set: the pair may already be there
	// from an earlier event of this issue. The primary key decides that, so no
	// extra read is needed to find out.
	if _, err := tx.ExecContext(ctx, insertIssueFacetSQL, projectID, issueID, k, v); err != nil {
		return false, wrapErr(err, "persistFacet")
	}

	return isNewKey, nil
}

// insertIssueFacetSQL adds one pair to an issue's facet set, silently doing
// nothing when it is already there.
const insertIssueFacetSQL = `
INSERT OR IGNORE INTO issue_facets (project_id, issue_id, facet_key, facet_value)
VALUES (?, ?, ?, ?)`

// ListFacetKeys returns all distinct facet keys observed for a project. It is
// always project-scoped: cross-project facet listing is intentionally not
// supported (no index backs it, and no caller needs it).
func (s *FacetStore) ListFacetKeys(ctx context.Context, projectID int64) ([]string, error) {
	rows, err := s.readDB().QueryContext(ctx,
		`SELECT DISTINCT facet_key FROM issue_facets WHERE project_id = ? ORDER BY facet_key ASC`,
		projectID,
	)
	if err != nil {
		return nil, wrapErr(err, "ListFacetKeys")
	}
	defer rows.Close()

	var keys []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, wrapErr(err, "ListFacetKeys")
		}
		keys = append(keys, k)
	}
	return keys, rows.Err()
}

// ListFacetValues returns all distinct values observed for a facet key in a
// project. It is always project-scoped: cross-project facet listing is
// intentionally not supported (no index backs it, and no caller needs it).
func (s *FacetStore) ListFacetValues(ctx context.Context, projectID int64, key string) ([]string, error) {
	rows, err := s.readDB().QueryContext(ctx,
		`SELECT DISTINCT facet_value FROM issue_facets WHERE project_id = ? AND facet_key = ? ORDER BY facet_value ASC`,
		projectID, key,
	)
	if err != nil {
		return nil, wrapErr(err, "ListFacetValues")
	}
	defer rows.Close()

	var values []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, wrapErr(err, "ListFacetValues")
		}
		values = append(values, v)
	}
	return values, rows.Err()
}

// eventFacetRows lists the pairs an event contributes to its issue's facet set:
// the curated keys (extractFacets) first, then the event's whole flattened
// payload. The curated keys come first because the filters of the UI read them,
// so they take their place under the per-project key cap before payload keys can
// fill it.
func eventFacetRows(processed event.Event) []facetRow {
	curated := extractFacets(processed)
	keys := make([]string, 0, len(curated))
	for k := range curated {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	rows := make([]facetRow, 0, len(keys)+32)
	for _, k := range keys {
		rows = append(rows, facetRow{key: k, value: curated[k]})
	}
	flattenFacets(&rows, "", map[string]any{
		"severity":   processed.Severity,
		"message":    processed.Message,
		"traceId":    processed.TraceID,
		"spanId":     processed.SpanID,
		"sdkName":    processed.SDKName,
		"exception":  processed.Exception,
		"attributes": processed.Attributes,
		"resource":   processed.Resource,
	})
	return rows
}

// facetScalar renders a leaf value as facet text. Blank strings and blank
// Stringers, and nil, have no facet; every other scalar is rendered.
func facetScalar(value any) (string, bool) {
	switch typed := value.(type) {
	case nil:
		return "", false
	case string:
		return typed, strings.TrimSpace(typed) != ""
	case fmt.Stringer:
		text := typed.String()
		return text, strings.TrimSpace(text) != ""
	case bool:
		return strconv.FormatBool(typed), true
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64), true
	case int:
		return strconv.Itoa(typed), true
	case int64:
		return strconv.FormatInt(typed, 10), true
	default:
		return fmt.Sprint(typed), true
	}
}

// flattenFacets walks the payload and appends one row per non-blank leaf, keyed
// by its dotted path (a[0].b for list items).
func flattenFacets(out *[]facetRow, prefix string, value any) {
	switch typed := value.(type) {
	case map[string]any:
		for key, nested := range typed {
			next := key
			if prefix != "" {
				next = prefix + "." + key
			}
			flattenFacets(out, next, nested)
		}
	case []any:
		for idx, nested := range typed {
			next := fmt.Sprintf("%s[%d]", prefix, idx)
			flattenFacets(out, next, nested)
		}
	default:
		text, ok := facetScalar(value)
		if !ok || strings.TrimSpace(prefix) == "" {
			return
		}
		*out = append(*out, facetRow{key: prefix, value: text})
	}
}

// facetRow is an internal struct used when inserting raw facets.
type facetRow struct {
	key   string
	value string
}
