package app

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/fsbound"
	"github.com/paulourio/bqui/internal/store"
)

func TestQueryOfName(t *testing.T) {
	cases := map[string]string{
		"job_abc":                      "Query of job_abc",
		"p.d.v_active_users":           "Query of p.d.v_active_users",
		"domain.com:proj.d.v":          "Query of domain.com-proj.d.v",
		"a/b\x00c":                     "Query of a-b-c",
		"":                             "Query of SQL",
		"  ":                           "Query of SQL",
		strings.Repeat("j", 200):       "Query of " + strings.Repeat("j", 200),
		strings.Repeat("j", 199) + "é": "Query of " + strings.Repeat("j", 199),
	}

	for id, want := range cases {
		got := QueryOfName(id)
		if got != want {
			t.Errorf("QueryOfName(%.20q…) = %.40q…, want %.40q…", id, got, want)
		}

		if err := store.ValidName(got); err != nil {
			t.Errorf("QueryOfName(%.20q…) = %q is not a valid name", id, got)
		}
	}
}

func TestCheckQuerySQL(t *testing.T) {
	if store.MaxNewQueryTextBytes >= store.MaxQueryBytes || store.MaxNewQueryTextBytes < store.MaxQueryBytes-1024 {
		t.Fatalf("MaxNewQueryTextBytes = %d", store.MaxNewQueryTextBytes)
	}

	at := strings.Repeat("x", store.MaxNewQueryTextBytes)
	if _, err := CheckQuerySQL(at); err != nil {
		t.Errorf("at the bound: %v", err)
	}

	_, err := CheckQuerySQL(at + "x")
	if !errors.Is(err, fsbound.ErrTooLarge) || !strings.Contains(err.Error(), "16 MiB") {
		t.Errorf("over the bound: %v", err)
	}

	if _, err := CheckQuerySQL(" \n"); !errors.Is(err, ErrNoSQL) {
		t.Errorf("blank: %v", err)
	}
}

func TestNewNamedQuery(t *testing.T) {
	w, _ := runAgainWorkspace(t)
	open, _ := w.CurrentQuery()

	// The open query has unsaved edits: opening the new one saves them.
	w.Edited("SELECT 'edited'", 1, 1)

	q, err := w.NewNamedQuery(open.Workbook, QueryOfName("p.d.v"), "select 1 from t")
	if err != nil || q.Name != "Query of p.d.v" {
		t.Fatalf("new = %+v %v", q, err)
	}

	if cur, ok := w.CurrentQuery(); !ok || cur.Path != q.Path {
		t.Errorf("open = %+v, want %s", cur, q.Path)
	}

	if _, body, _ := store.ReadQuery(q.Path); strings.TrimSpace(body) != "select 1 from t" {
		t.Errorf("new body = %q", body)
	}

	before, err := os.ReadFile(open.Path)
	if err != nil || !strings.Contains(string(before), "SELECT 'edited'") {
		t.Fatalf("previous query not saved: %q %v", before, err)
	}

	q2, err := w.NewNamedQuery(open.Workbook, QueryOfName("p.d.v"), "select 2")
	if err != nil || q2.Name != "Query of p.d.v-2" {
		t.Errorf("second = %+v %v", q2, err)
	}

	if after, _ := os.ReadFile(open.Path); string(after) != string(before) {
		t.Errorf("previous query changed: %q", after)
	}
}

// At the bound the new query opens; one byte over nothing is created and
// the open query stays.
func TestNewNamedQueryBound(t *testing.T) {
	w, lib := runAgainWorkspace(t)
	open, _ := w.CurrentQuery()
	base, _, _ := lib.Queries(open.Workbook)

	_, err := w.NewNamedQuery(open.Workbook, "over", strings.Repeat("x", store.MaxNewQueryTextBytes+1))
	if !errors.Is(err, fsbound.ErrTooLarge) {
		t.Errorf("over the bound: %v", err)
	}

	if cur, _ := w.CurrentQuery(); cur.Path != open.Path {
		t.Errorf("over the bound: open %s", cur.Name)
	}

	if qs, _, _ := lib.Queries(open.Workbook); len(qs) != len(base) {
		t.Errorf("over the bound: %d queries, want %d", len(qs), len(base))
	}

	q, err := w.NewNamedQuery(open.Workbook, "at", strings.Repeat("x", store.MaxNewQueryTextBytes))
	if err != nil {
		t.Fatalf("at the bound: %v", err)
	}

	if cur, _ := w.CurrentQuery(); cur.Path != q.Path || len(strings.TrimSpace(w.Tab().SQL)) != store.MaxNewQueryTextBytes {
		t.Errorf("at the bound: open %s holding %d bytes", cur.Name, len(w.Tab().SQL))
	}
}

func TestNewExactQuery(t *testing.T) {
	w, lib := runAgainWorkspace(t)
	open, _ := w.CurrentQuery()
	w.Edited("SELECT 'saved_before_switch'", 1, 1)

	q, err := w.NewExactQuery(open.Workbook, "Q4: Revenue / Margin", "SELECT 1")
	if err != nil || q.DisplayTitle() != "Q4: Revenue / Margin" {
		t.Fatalf("NewExactQuery = %+v %v", q, err)
	}

	if cur, ok := w.CurrentQuery(); !ok || cur.Path != q.Path || cur.DisplayTitle() != "Q4: Revenue / Margin" {
		t.Errorf("current = %+v (%v), want %+v", cur, ok, q)
	}

	if before, readErr := os.ReadFile(open.Path); readErr != nil || !strings.Contains(string(before), "SELECT 'saved_before_switch'") {
		t.Fatalf("previous query not saved: %q %v", before, readErr)
	}

	// Duplicate fails with store.ErrExists and leaves the open query unchanged.
	if _, dupErr := w.NewExactQuery(open.Workbook, "Q4: Revenue / Margin", "SELECT 2"); !errors.Is(dupErr, store.ErrExists) {
		t.Errorf("duplicate = %v, want ErrExists", dupErr)
	}

	if cur, _ := w.CurrentQuery(); cur.Path != q.Path {
		t.Errorf("current changed after duplicate error: %s", cur.Path)
	}

	// Over MaxNewQueryTextBytes writes nothing and keeps current open.
	base, _, _ := lib.Queries(open.Workbook)
	if _, overErr := w.NewExactQuery(open.Workbook, "over", strings.Repeat("x", store.MaxNewQueryTextBytes+1)); !errors.Is(overErr, fsbound.ErrTooLarge) {
		t.Errorf("over bound = %v, want ErrTooLarge", overErr)
	}

	if qs, _, _ := lib.Queries(open.Workbook); len(qs) != len(base) {
		t.Errorf("queries after over-bound = %d, want %d", len(qs), len(base))
	}
}
