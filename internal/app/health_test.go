package app

import (
	"errors"
	"strings"
	"testing"
)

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

	if errored.Overall() != HealthError || errored.IssueCount() != 4 {
		t.Fatalf("errored: overall=%v issues=%d", errored.Overall(), errored.IssueCount())
	}

	tip := errored.ToolTip()
	for _, want := range []string{"BigQuery: Error", "bqpls: Error", "Compose: Error", "Autocomplete: Error", "4 issues"} {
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
