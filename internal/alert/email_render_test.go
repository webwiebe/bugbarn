package alert

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/event"
)

func TestIssueURL(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, public, id, want string
	}{
		{"empty base yields no link", "", "GEO-107", ""},
		{"whitespace base yields no link", "   ", "GEO-107", ""},
		{"absolute base", "https://bugbarn.wiebe.xyz", "GEO-107", "https://bugbarn.wiebe.xyz/app/#/issues/GEO-107"},
		{"trailing slash trimmed", "https://bugbarn.wiebe.xyz/", "GEO-107", "https://bugbarn.wiebe.xyz/app/#/issues/GEO-107"},
		{"bare host upgraded to https", "bugbarn.wiebe.xyz", "GEO-107", "https://bugbarn.wiebe.xyz/app/#/issues/GEO-107"},
	}
	for _, c := range cases {
		if got := issueURL(c.public, c.id); got != c.want {
			t.Errorf("%s: issueURL(%q,%q)=%q, want %q", c.name, c.public, c.id, got, c.want)
		}
	}
}

// TestHTMLTmpl_NoRelativeLink guards the x-webdoc bug: with no public URL the
// email must not contain any href (which would otherwise be a relative path
// that mail clients resolve to x-webdoc://).
func TestHTMLTmpl_NoRelativeLink(t *testing.T) {
	t.Parallel()
	data := alertMailData{AlertName: "Admin notifications", Title: "boom", Severity: "error"}
	var buf bytes.Buffer
	if err := alertHTMLTmpl.Execute(&buf, data); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if strings.Contains(buf.String(), "href=") {
		t.Errorf("expected no href when IssueURL is empty, got:\n%s", buf.String())
	}
}

func TestHTMLTmpl_RegressionSparkline(t *testing.T) {
	t.Parallel()
	data := alertMailData{
		AlertName:  "Admin notifications",
		Title:      "boom",
		Severity:   "error",
		IssueURL:   "https://bugbarn.wiebe.xyz/app/#/issues/GEO-107",
		Regression: true,
		Sparkline:  buildSparkline([24]int{0, 1, 3, 0, 5, 2}),
	}
	var buf bytes.Buffer
	if err := alertHTMLTmpl.Execute(&buf, data); err != nil {
		t.Fatalf("execute: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "Events over the last 24 hours") {
		t.Error("expected sparkline heading")
	}
	if strings.Count(out, "width:7px") != 24 {
		t.Errorf("expected 24 sparkline bars, got %d", strings.Count(out, "width:7px"))
	}
}

func TestHTMLTmpl_EscapesUntrustedFields(t *testing.T) {
	t.Parallel()
	data := alertMailData{
		AlertName: "Admin notifications",
		Title:     `<script>alert(1)</script>`,
		Message:   `<img src=x onerror=alert(2)>`,
		// Severity is reporter-controlled (from the ingested event's level) and
		// Condition can carry a raw rule string; both must be HTML-escaped.
		Severity:  `<img src=x onerror=alert(3)>`,
		Condition: `<svg onload=alert(4)>`,
	}
	var buf bytes.Buffer
	if err := alertHTMLTmpl.Execute(&buf, data); err != nil {
		t.Fatalf("execute: %v", err)
	}
	out := buf.String()
	if strings.Contains(out, "<script>") || strings.Contains(out, "<img") || strings.Contains(out, "<svg") {
		t.Errorf("untrusted fields not escaped:\n%s", out)
	}
	// The escaped, harmless representation must still be present.
	if !strings.Contains(out, "&lt;img src=x onerror=alert(3)&gt;") {
		t.Errorf("expected escaped severity in output:\n%s", out)
	}
}

// The subject leads with the project, then "production" and new or returned.
// Admin notifications used to lead with "[BugBarn · <env>] Admin notifications:"
// — the sender and an internal rule label — before anything informative.
func TestAlertSubject(t *testing.T) {
	t.Parallel()

	adminRule := Rule{ID: AdminRuleIDPrefix + "new_issue", Name: "Admin notifications"}
	userRule := Rule{ID: "rule-7", Name: "Checkout 5xx"}
	issue := domain.Issue{ProjectSlug: "qr", Title: "Error: qrcodes-uptime-check: BackoffLimitExceeded"}

	tests := []struct {
		name  string
		env   string
		rule  Rule
		issue domain.Issue
		want  string
	}{
		{
			name: "admin rule drops its internal name", env: "production", rule: adminRule, issue: issue,
			want: "qr production new: Error: qrcodes-uptime-check: BackoffLimitExceeded",
		},
		{
			name: "user rule keeps the name the user chose", env: "production", rule: userRule, issue: issue,
			want: "qr production new: Checkout 5xx: Error: qrcodes-uptime-check: BackoffLimitExceeded",
		},
		{
			name: "missing project slug is omitted, not blank-prefixed", env: "production", rule: adminRule,
			issue: domain.Issue{Title: "boom"},
			want:  "production new: boom",
		},
		{
			name: "no env means no trailing bracket", env: "", rule: adminRule, issue: issue,
			want: "qr production new: Error: qrcodes-uptime-check: BackoffLimitExceeded",
		},
		{
			name: "blank env is treated as unset", env: "   ", rule: adminRule,
			issue: domain.Issue{ProjectSlug: "qr", Title: "boom"},
			want:  "qr production new: boom",
		},
		{
			name: "user rule with an empty name does not emit a stray separator", env: "staging",
			rule: Rule{ID: "rule-9"}, issue: domain.Issue{ProjectSlug: "qr", Title: "boom"},
			want: "qr production new: boom [staging]",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := alertSubject(tc.env, tc.rule, tc.issue); got != tc.want {
				t.Errorf("alertSubject()\n got %q\nwant %q", got, tc.want)
			}
		})
	}
}

func TestRuleIsAdmin(t *testing.T) {
	t.Parallel()
	if !(Rule{ID: AdminRuleIDPrefix + "regression"}).isAdmin() {
		t.Error("admin-prefixed rule should be admin")
	}
	if (Rule{ID: "rule-1", Name: "Admin notifications"}).isAdmin() {
		t.Error("a user rule merely named like the admin one is not admin")
	}
}

func TestHTMLTmpl_ShowsOrigin(t *testing.T) {
	t.Parallel()
	data := alertMailData{
		AlertName: "Admin notifications", AdminRule: true,
		Origin: "staging", Project: "qr", Title: "boom", Severity: "error",
	}
	var buf bytes.Buffer
	if err := alertHTMLTmpl.Execute(&buf, data); err != nil {
		t.Fatalf("execute: %v", err)
	}
	out := buf.String()
	// Origin still surfaces, as the badge rather than as a heading prefix.
	if !strings.Contains(out, ">staging</span>") {
		t.Errorf("expected the origin badge, got:\n%s", out)
	}
	// No origin -> no badge.
	var buf2 bytes.Buffer
	_ = alertHTMLTmpl.Execute(&buf2, alertMailData{AlertName: "x", Project: "qr", Title: "y"})
	if strings.Contains(buf2.String(), "</span>") {
		t.Errorf("expected no origin badge when origin is unset:\n%s", buf2.String())
	}
}

// The body heading carries the same fix as the subject: lead with the project,
// drop our own name and the admin rule's internal label.
func TestTemplates_HeadingLeadsWithProject(t *testing.T) {
	t.Parallel()

	admin := alertMailData{
		AlertName: "Admin notifications", AdminRule: true,
		Origin: "production", Project: "qr", Title: "boom", Severity: "error",
	}
	user := alertMailData{
		AlertName: "Checkout 5xx",
		Origin:    "production", Project: "qr", Title: "boom", Severity: "error",
	}
	noProject := alertMailData{
		AlertName: "Admin notifications", AdminRule: true,
		Origin: "production", Title: "boom", Severity: "error",
	}

	firstLine := func(t *testing.T, d alertMailData) string {
		t.Helper()
		var buf bytes.Buffer
		if err := alertPlainTmpl.Execute(&buf, d); err != nil {
			t.Fatalf("execute: %v", err)
		}
		return strings.SplitN(buf.String(), "\n", 2)[0]
	}

	if got, want := firstLine(t, admin), "qr"; got != want {
		t.Errorf("admin plain heading = %q, want %q", got, want)
	}
	if got, want := firstLine(t, user), "qr — Checkout 5xx"; got != want {
		t.Errorf("user plain heading = %q, want %q", got, want)
	}
	if got, want := firstLine(t, noProject), "Alert"; got != want {
		t.Errorf("no-project plain heading = %q, want %q", got, want)
	}

	for _, tc := range []struct {
		name, want string
		data       alertMailData
	}{
		{"admin", ">qr</h2>", admin},
		{"user", ">qr — Checkout 5xx</h2>", user},
		{"no project", ">Alert</h2>", noProject},
	} {
		var buf bytes.Buffer
		if err := alertHTMLTmpl.Execute(&buf, tc.data); err != nil {
			t.Fatalf("execute: %v", err)
		}
		out := buf.String()
		if !strings.Contains(out, tc.want) {
			t.Errorf("%s: h2 should contain %q, got:\n%s", tc.name, tc.want, out)
		}
		for _, unwanted := range []string{"[BugBarn", "Admin notifications"} {
			if strings.Contains(out, unwanted) {
				t.Errorf("%s: body still contains %q", tc.name, unwanted)
			}
		}
	}
}

func TestBuildSparkline(t *testing.T) {
	t.Parallel()
	bars := buildSparkline([24]int{})
	if len(bars) != 24 {
		t.Fatalf("want 24 bars, got %d", len(bars))
	}
	for _, b := range bars {
		if !b.Zero || b.Height != 2 {
			t.Fatalf("all-zero input should give faint 2px bars, got %+v", b)
		}
	}
	var counts [24]int
	counts[10] = 10
	counts[11] = 5
	bars = buildSparkline(counts)
	if bars[10].Height != 40 { // max scales to 40px
		t.Errorf("peak bar height = %d, want 40", bars[10].Height)
	}
	if bars[11].Height <= 2 || bars[11].Height >= 40 {
		t.Errorf("mid bar height = %d, want between 2 and 40", bars[11].Height)
	}
}

func TestLocationAndMessage(t *testing.T) {
	t.Parallel()
	ev := event.Event{
		Message: "fallback message",
		Exception: event.Exception{
			Message: "cannot read property 'x' of undefined",
			Stacktrace: []event.StackFrame{
				{Function: "handleClick", File: "app/ui/button.ts", Line: 42},
			},
		},
		Attributes: map[string]any{"environment": "production"},
		Resource:   map[string]any{"service.version": "v1.4.2"},
	}
	if got := messageOf(ev); got != "cannot read property 'x' of undefined" {
		t.Errorf("messageOf = %q", got)
	}
	if got := locationOf(ev); got != "handleClick (app/ui/button.ts:42)" {
		t.Errorf("locationOf = %q", got)
	}
	if got := firstAttr(ev, "environment"); got != "production" {
		t.Errorf("firstAttr(environment) = %q", got)
	}
	if got := firstAttr(ev, "release", "service.version"); got != "v1.4.2" {
		t.Errorf("firstAttr(release) = %q", got)
	}
}

// TestGenerateEmailPreview renders sample new-issue and regression emails to
// files when EMAIL_PREVIEW_DIR is set. It is a no-op in normal CI runs.
func TestGenerateEmailPreview(t *testing.T) {
	dir := os.Getenv("EMAIL_PREVIEW_DIR")
	if dir == "" {
		t.Skip("set EMAIL_PREVIEW_DIR to render email previews")
	}
	ev := event.Event{
		Severity: "error",
		Exception: event.Exception{
			Message: "expect(locator).toBeVisible() failed: element not found",
			Stacktrace: []event.StackFrame{
				{Function: "Object.<anonymous>", File: "e2e/full-app-discovery-analytics.spec.ts", Line: 218},
			},
		},
		Attributes: map[string]any{"environment": "production"},
		Resource:   map[string]any{"service.version": "v0.236.140"},
	}
	base := alertMailData{
		AlertName:   "Admin notifications",
		Origin:      "staging",
		Title:       "E2EFailure: e2e: full-app-discovery-analytics.spec.ts › Discovery Page › can remove a competitor before applying [webkit]",
		IssueURL:    "https://bugbarn.wiebe.xyz/app/#/issues/GEO-107",
		Severity:    "error",
		Project:     "geo",
		Message:     messageOf(ev),
		Location:    locationOf(ev),
		Environment: firstAttr(ev, "environment"),
		Release:     firstAttr(ev, "release", "service.version"),
		EventCount:  7,
		FirstSeen:   time.Now().Add(-6 * time.Hour).UTC().Format("2006-01-02 15:04 UTC"),
		LastSeen:    time.Now().UTC().Format("2006-01-02 15:04 UTC"),
	}

	newIssue := base
	newIssue.Condition = conditionLabel("new_issue")

	regression := base
	regression.Condition = conditionLabel("regression")
	regression.Regression = true
	regression.RegressionCount = 3
	regression.Sparkline = buildSparkline([24]int{0, 0, 1, 0, 2, 1, 0, 0, 3, 5, 2, 1, 0, 0, 0, 4, 6, 2, 1, 0, 0, 2, 5, 7})

	for name, d := range map[string]alertMailData{"new-issue": newIssue, "regression": regression} {
		var buf bytes.Buffer
		if err := alertHTMLTmpl.Execute(&buf, d); err != nil {
			t.Fatalf("render %s: %v", name, err)
		}
		path := filepath.Join(dir, "alert-"+name+".html")
		if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		t.Logf("wrote %s", path)
	}
}

// TestHTMLBodyEscapesQuoteAmpersandAndAngleBracket renders a message holding
// a double quote, an apostrophe, an ampersand and a less-than sign through the
// html/template body and checks that none of them reaches the HTML raw.
func TestHTMLBodyEscapesQuoteAmpersandAndAngleBracket(t *testing.T) {
	data := alertMailData{
		AlertName: "rule \"1\" & <b>", Title: "T <script>alert(1)</script>", Severity: "error",
		Project: "p&q", Message: "boom \"x\" & <y> 'z'", Location: "a.go:1 <f>",
		IssueURL: "https://bb.example/issues/BUG-1?a=1&b=2", EventCount: 3,
	}
	var buf bytes.Buffer
	if err := alertHTMLTmpl.Execute(&buf, data); err != nil {
		t.Fatalf("render: %v", err)
	}
	out := buf.String()
	for _, want := range []string{
		"boom &#34;x&#34; &amp; &lt;y&gt; &#39;z&#39;",
		"T &lt;script&gt;alert(1)&lt;/script&gt;",
		"p&amp;q",
		`href="https://bb.example/issues/BUG-1?a=1&amp;b=2"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("rendered mail lacks %q", want)
		}
	}
	for _, bad := range []string{"<script>", "<y>", "<f>", "<b>"} {
		if strings.Contains(out, bad) {
			t.Errorf("rendered mail holds raw %q", bad)
		}
	}
}
