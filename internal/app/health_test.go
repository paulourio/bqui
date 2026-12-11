package app

import (
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/paulourio/bqlang/catalog"
)

// The status bar names a lone issue's service and counts several; a
// disabled service is no issue.
func TestHealthShortLabel(t *testing.T) {
	svc := func(name string, st HealthState) ServiceHealth { return ServiceHealth{Name: name, State: st} }
	cases := []struct {
		services []ServiceHealth
		want     string
	}{
		{[]ServiceHealth{svc("BigQuery", HealthOK), svc("Compose", HealthDisabled)}, ""},
		{[]ServiceHealth{svc("BigQuery", HealthOK), svc("Autocomplete", HealthDegraded), svc("Compose", HealthDisabled)}, "Autocomplete"},
		{[]ServiceHealth{svc("BigQuery", HealthError), svc("bqpls", HealthDegraded), svc("Autocomplete", HealthDegraded)}, "3 issues"},
		// Compose has a segment of its own: the indicator does not name it.
		{[]ServiceHealth{svc("BigQuery", HealthOK), ComposeHealth(false, "", "", 0)}, ""},
		{[]ServiceHealth{svc("bqpls", HealthDegraded), ComposeHealth(false, "kiro-cli not found", "", 0)}, "bqpls"},
	}

	for _, c := range cases {
		if got := (HealthSnapshot{Services: c.services}).ShortLabel(); got != c.want {
			t.Errorf("ShortLabel(%v) = %q, want %q", c.services, got, c.want)
		}
	}

	composeOnly := HealthSnapshot{Services: []ServiceHealth{svc("BigQuery", HealthOK), ComposeHealth(false, "", "", 0)}}
	if composeOnly.Overall() != HealthOK || composeOnly.IssueCount() != 0 {
		t.Errorf("Compose alone: overall %v, %d issues", composeOnly.Overall(), composeOnly.IssueCount())
	}

	// The tooltip lists Compose's problem, so it does not say "all OK".
	if tip := composeOnly.ToolTip(); strings.Contains(tip, "all OK") || !strings.Contains(tip, "Compose: Degraded") {
		t.Errorf("Compose alone: tooltip %q", tip)
	}

	allOK := HealthSnapshot{Services: []ServiceHealth{svc("BigQuery", HealthOK), ComposeHealth(true, "", "", 0)}}
	if tip := allOK.ToolTip(); !strings.Contains(tip, "all OK") {
		t.Errorf("all fine: tooltip %q", tip)
	}

	one := HealthSnapshot{Services: []ServiceHealth{svc("BigQuery", HealthOK), svc("Autocomplete", HealthDegraded)}}
	if got := one.AccessibilityLabel(); got != "Service health: Autocomplete, degraded" {
		t.Errorf("AX label = %q, want the service it names", got)
	}
}

func TestHealthSnapshotRollup(t *testing.T) {
	ok := HealthSnapshot{Services: []ServiceHealth{
		BigQueryHealth(true, RetryState{}, "proj-a", nil),
		BQPLSHealth("running", ""),
		ComposeHealth(true, "", "", 0), // disabled does not degrade overall
		AutocompleteHealth(true, "no_login", ""),
	}}

	if ok.Overall() != HealthOK || ok.IssueCount() != 0 {
		t.Fatalf("all OK + disabled: overall=%v issues=%d", ok.Overall(), ok.IssueCount())
	}

	if got := ok.AccessibilityLabel(); got != "Service health: all services OK" {
		t.Errorf("AX label = %q", got)
	}

	degraded := HealthSnapshot{Services: []ServiceHealth{
		BigQueryHealth(true, RetryState{}, "", nil), // no billing project -> degraded
		BQPLSHealth("running", ""),
		ComposeHealth(false, "", "Kiro", 1),
		AutocompleteHealth(true, "expired", ""),
	}}

	if degraded.Overall() != HealthDegraded || degraded.IssueCount() != 2 {
		t.Fatalf("degraded: overall=%v issues=%d", degraded.Overall(), degraded.IssueCount())
	}

	if got := degraded.AccessibilityLabel(); got != "Service health: 2 issues" {
		t.Errorf("AX label = %q", got)
	}

	errored := HealthSnapshot{Services: []ServiceHealth{
		BigQueryHealth(true, RetryState{Err: errors.New("oauth2: token expired")}, "proj-a", nil),
		BQPLSHealth("crashed", "unexpected EOF"),
		ComposeHealth(false, "kiro-cli not found", "", 0),
		AutocompleteHealth(false, "ready", ""),
	}}

	if errored.Overall() != HealthError || errored.IssueCount() != 3 {
		t.Fatalf("errored: overall=%v issues=%d", errored.Overall(), errored.IssueCount())
	}

	tip := errored.ToolTip()
	for _, want := range []string{"BigQuery: Error", "bqpls: Error", "Compose: Error", "Autocomplete: Error", "3 issues"} {
		if !strings.Contains(tip, want) {
			t.Errorf("tooltip missing %q:\n%s", want, tip)
		}
	}
}

func TestHealthDetailBounded(t *testing.T) {
	longErr := errors.New(strings.Repeat("x", 3*maxHealthDetailRunes))
	svc := BigQueryHealth(true, RetryState{Err: longErr}, "p", nil)

	if len([]rune(svc.Detail)) > maxHealthDetailRunes || !strings.HasSuffix(svc.Detail, "…") {
		t.Errorf("long detail not bounded: len=%d detail=%q", len([]rune(svc.Detail)), svc.Detail)
	}

	// The tooltip shows at least 512 characters of the error; the problem
	// keeps all of it.
	tip := HealthSnapshot{Services: []ServiceHealth{svc}}.ToolTip()
	if !strings.Contains(tip, strings.Repeat("x", 511)) {
		t.Errorf("tooltip keeps under 512 characters of the error:\n%s", tip)
	}

	if svc.Problem.Message != longErr.Error() {
		t.Errorf("problem message = %d bytes, want the whole %d", len(svc.Problem.Message), len(longErr.Error()))
	}

	// Control: an error just under the cap is shown whole.
	short := strings.Repeat("y", maxHealthDetailRunes)
	if got := BigQueryHealth(true, RetryState{Err: errors.New(short)}, "p", nil).Detail; got != short {
		t.Errorf("detail at the cap was cut: %d runes", len([]rune(got)))
	}
}

// A problem's message is bounded, cut on a rune boundary.
func TestHealthProblemBounded(t *testing.T) {
	msg := "x" + strings.Repeat("é", maxHealthProblemBytes) // the cap falls inside an é
	p := newHealthProblem("", time.Time{}, msg)

	if len(p.Message) > maxHealthProblemBytes+len("…") || !utf8.ValidString(p.Message) || !strings.HasSuffix(p.Message, "…") {
		t.Errorf("problem not bounded: %d bytes, valid=%v", len(p.Message), utf8.ValidString(p.Message))
	}

	under := strings.Repeat("z", maxHealthProblemBytes)
	if got := newHealthProblem("", time.Time{}, under).Message; got != under {
		t.Errorf("problem at the cap was cut: %d bytes", len(got))
	}
}

// The Catalog row names the request that failed, and its problem holds
// the whole error with its request and time for the error window.
func TestCatalogHealthProblem(t *testing.T) {
	at := time.Date(2026, 12, 10, 14, 3, 12, 0, time.UTC)
	full := "bigquery api error: http 500: " + strings.Repeat("Backend error. ", 60)
	st := catalog.CatalogIndexStatus{
		Enabled: true, LastError: full, LastErrorScope: "tables of proj-a.sales", LastErrorAt: at,
		Coverage: catalog.IndexCoverage{KnownProjects: 1, IndexedProjects: 1},
	}

	svc := CatalogHealth(true, st)
	if svc.State != HealthDegraded || !strings.HasPrefix(svc.Detail, "tables of proj-a.sales: bigquery api error: http 500: Backend error.") {
		t.Fatalf("got %v %q", svc.State, svc.Detail)
	}

	want := HealthProblem{Scope: "tables of proj-a.sales", At: at, Message: full}
	if svc.Problem != want {
		t.Fatalf("problem = %+v, want %+v", svc.Problem, want)
	}

	text := svc.ProblemText()
	for _, part := range []string{"Catalog: Degraded\n", "Request: tables of proj-a.sales\n", "Time: " + at.Local().Format("2006-01-02 15:04:05"), "\n\n" + full} {
		if !strings.Contains(text, part) {
			t.Errorf("problem text lacks %q:\n%s", part, text)
		}
	}

	// A healthy index has no problem, and no error window to open.
	if svc := CatalogHealth(true, catalog.CatalogIndexStatus{Enabled: true}); svc.ProblemText() != "" {
		t.Errorf("healthy catalog has a problem: %q", svc.ProblemText())
	}
}

// TestBigQueryHealthLoad: the health shows each state of the project
// list's load, as the billing menu does.
func TestBigQueryHealthLoad(t *testing.T) {
	gaveUp := &RetriesError{Tries: 4, Last: errUnavailable}

	for _, tc := range []struct {
		name   string
		load   RetryState
		other  error
		state  HealthState
		detail string
	}{
		{"first try", RetryState{Try: 1, Tries: 4, Running: true}, nil, HealthDegraded, "Connecting…"},
		{"second try", RetryState{Try: 2, Tries: 4, Running: true, Err: errUnavailable}, nil, HealthDegraded, "Connecting… (try 2 of 4)"},
		{"waiting", RetryState{Try: 1, Tries: 4, Waiting: true, Err: errUnavailable}, nil, HealthDegraded, "Retrying: backend unavailable"},
		{"gave up", RetryState{Try: 4, Tries: 4, Err: gaveUp}, nil, HealthError, "gave up after 4 tries: bq: list projects"},
		{"other error", RetryState{}, errors.New("boom"), HealthError, "boom"},
		{"loaded", RetryState{Try: 1, Tries: 4}, nil, HealthOK, "Connected · p"},
	} {
		svc := BigQueryHealth(true, tc.load, "p", tc.other)
		if svc.State != tc.state || !strings.HasPrefix(svc.Detail, tc.detail) {
			t.Errorf("%s: %v %q, want %v %q…", tc.name, svc.State, svc.Detail, tc.state, tc.detail)
		}
	}
}

func TestCatalogHealth(t *testing.T) {
	cov := catalog.IndexCoverage{KnownProjects: 3, IndexedProjects: 2, KnownDatasets: 40, IndexedDatasets: 12, IndexedTables: 900}
	covText := "2 of 3 projects, 12 of 40 datasets, 900 tables"

	for _, tc := range []struct {
		live   bool
		st     catalog.CatalogIndexStatus
		state  HealthState
		detail string
	}{
		{false, catalog.CatalogIndexStatus{Enabled: true}, HealthDisabled, "Offline fixture mode"},
		{true, catalog.CatalogIndexStatus{}, HealthDisabled, "Index off ([ui.catalog] index)"},
		{true, catalog.CatalogIndexStatus{Enabled: true, Running: true, LeaseHeld: true, Coverage: cov}, HealthOK, "Indexing · " + covText},
		{true, catalog.CatalogIndexStatus{Enabled: true, Running: true, Coverage: cov}, HealthOK, "Another bqui is indexing · " + covText},
		{true, catalog.CatalogIndexStatus{Enabled: true, RateLimited: true, Coverage: cov}, HealthOK, "Slowed by BigQuery rate limits · " + covText},
		{true, catalog.CatalogIndexStatus{Enabled: true, LastError: "403 forbidden", Coverage: cov}, HealthDegraded, "403 forbidden · " + covText},
		{true, catalog.CatalogIndexStatus{Enabled: true, Coverage: catalog.IndexCoverage{KnownProjects: 1, BlockedProjects: 1}}, HealthOK, "Idle · 0 of 1 projects, 0 of 0 datasets, 0 tables, 1 blocked"},
	} {
		got := CatalogHealth(tc.live, tc.st)
		if got.Name != "Catalog" || got.State != tc.state || got.Detail != tc.detail {
			t.Errorf("%v %+v: got %v %q, want %v %q", tc.live, tc.st, got.State, got.Detail, tc.state, tc.detail)
		}
	}
}

func TestHealthSnapshotWithCatalog(t *testing.T) {
	okSnap := HealthSnapshot{Services: []ServiceHealth{
		BigQueryHealth(true, RetryState{}, "proj-a", nil),
		BQPLSHealth("running", ""),
		ComposeHealth(false, "", "Kiro", 0),
		AutocompleteHealth(true, "ready", ""),
		CatalogHealth(true, catalog.CatalogIndexStatus{Enabled: true, RateLimited: true}),
	}}

	if okSnap.Overall() != HealthOK || okSnap.IssueCount() != 0 || okSnap.ShortLabel() != "" {
		t.Fatalf("rate-limited catalog should not count as issue: overall=%v issues=%d label=%q",
			okSnap.Overall(), okSnap.IssueCount(), okSnap.ShortLabel())
	}

	catalogOnly := HealthSnapshot{Services: []ServiceHealth{
		BigQueryHealth(true, RetryState{}, "proj-a", nil),
		BQPLSHealth("running", ""),
		ComposeHealth(false, "", "Kiro", 0),
		AutocompleteHealth(true, "ready", ""),
		CatalogHealth(true, catalog.CatalogIndexStatus{Enabled: true, LastError: "403 forbidden"}),
	}}

	if catalogOnly.Overall() != HealthDegraded || catalogOnly.IssueCount() != 1 || catalogOnly.ShortLabel() != "Catalog" {
		t.Fatalf("catalog alone: overall=%v issues=%d label=%q",
			catalogOnly.Overall(), catalogOnly.IssueCount(), catalogOnly.ShortLabel())
	}

	if got := catalogOnly.AccessibilityLabel(); got != "Service health: Catalog, degraded" {
		t.Errorf("catalog alone AX label = %q", got)
	}

	twoIssues := HealthSnapshot{Services: []ServiceHealth{
		BigQueryHealth(true, RetryState{}, "proj-a", nil),
		BQPLSHealth("running", ""),
		ComposeHealth(false, "", "Kiro", 0),
		AutocompleteHealth(true, "expired", ""),
		CatalogHealth(true, catalog.CatalogIndexStatus{Enabled: true, LastError: "403 forbidden"}),
	}}

	if twoIssues.Overall() != HealthDegraded || twoIssues.IssueCount() != 2 || twoIssues.ShortLabel() != "2 issues" {
		t.Fatalf("catalog + autocomplete: overall=%v issues=%d label=%q",
			twoIssues.Overall(), twoIssues.IssueCount(), twoIssues.ShortLabel())
	}

	if got := twoIssues.AccessibilityLabel(); got != "Service health: 2 issues" {
		t.Errorf("two issues AX label = %q", got)
	}

	tip := twoIssues.ToolTip()
	for _, want := range []string{"2 issues", "Autocomplete: Degraded", "Catalog: Degraded"} {
		if !strings.Contains(tip, want) {
			t.Errorf("tooltip missing %q:\n%s", want, tip)
		}
	}
}
