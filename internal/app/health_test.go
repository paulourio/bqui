package app

import (
	"errors"
	"strings"
	"testing"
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
	longErr := errors.New(strings.Repeat("x", 300))
	svc := BigQueryHealth(true, RetryState{Err: longErr}, "p", nil)

	if len([]rune(svc.Detail)) > maxHealthDetailRunes || !strings.HasSuffix(svc.Detail, "…") {
		t.Errorf("long detail not bounded: len=%d detail=%q", len([]rune(svc.Detail)), svc.Detail)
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
