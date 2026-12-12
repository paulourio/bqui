//go:build darwin

package ui

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/app/picker"
	"github.com/paulourio/bqui/internal/objc"
)

// TestEditorInsertReferenceForms runs the page's Insert Reference edit
// (Telescope's ⌘I) on the contexts the roadmap names and checks the text
// and the cursor after each.
func TestEditorInsertReferenceForms(t *testing.T) {
	s, _, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	if !s.Editor.WaitReady(20 * time.Second) {
		t.Fatal("editor page not ready")
	}

	const (
		id    = "p.d.t"
		oddID = "p.d.t`x\\"
	)

	type want struct {
		text         string
		line, column int
	}

	cases := []struct {
		name string
		in   ReferenceCase
		want want
	}{
		{"empty document", ReferenceCase{Text: "", Line: 1, Column: 1, ID: id, Table: true}, want{"SELECT *\n  FROM `p.d.t`", 2, 15}},
		{"blank document", ReferenceCase{Text: "  \n ", Line: 2, Column: 2, ID: id, Table: true}, want{"SELECT *\n  FROM `p.d.t`", 2, 15}},
		{"empty document, routine", ReferenceCase{Text: "", Line: 1, Column: 1, ID: "p.d.fn"}, want{"`p.d.fn`", 1, 9}},
		{"after FROM", ReferenceCase{Text: "SELECT * FROM ", Line: 1, Column: 15, ID: id, Table: true}, want{"SELECT * FROM `p.d.t`", 1, 22}},
		{"after FROM and a backtick", ReferenceCase{Text: "SELECT * FROM `", Line: 1, Column: 16, ID: id, Table: true}, want{"SELECT * FROM `p.d.t`", 1, 22}},
		{"inside closed backticks", ReferenceCase{Text: "SELECT * FROM ``", Line: 1, Column: 16, ID: id, Table: true}, want{"SELECT * FROM `p.d.t`", 1, 22}},
		{"after a single quote", ReferenceCase{Text: "SELECT '", Line: 1, Column: 9, ID: id, Table: true}, want{"SELECT 'p.d.t'", 1, 15}},
		{"inside closed single quotes", ReferenceCase{Text: "SELECT ''", Line: 1, Column: 9, ID: id, Table: true}, want{"SELECT 'p.d.t'", 1, 15}},
		{"after an apostrophe in a double-quoted string", ReferenceCase{Text: `SELECT "it's", '`, Line: 1, Column: 17, ID: id, Table: true}, want{`SELECT "it's", 'p.d.t'`, 1, 23}},
		{"after a quote in a comment", ReferenceCase{Text: "SELECT 1 -- '", Line: 1, Column: 14, ID: id, Table: true}, want{"SELECT 1 -- '`p.d.t`", 1, 21}},
		{"after a closing quote", ReferenceCase{Text: "SELECT 'a'", Line: 1, Column: 11, ID: id, Table: true}, want{"SELECT 'a'`p.d.t`", 1, 18}},
		{"elsewhere", ReferenceCase{Text: "SELECT 1\n", Line: 2, Column: 1, ID: id, Table: true}, want{"SELECT 1\n`p.d.t`", 2, 8}},
		{"over a selection", ReferenceCase{Text: "SELECT * FROM old", Line: 1, Column: 15, EndLine: 1, EndColumn: 18, ID: id, Table: true}, want{"SELECT * FROM `p.d.t`", 1, 22}},
		// A name holding a backtick and a backslash is escaped for the quote it goes in.
		{"odd name, empty document", ReferenceCase{Text: "", Line: 1, Column: 1, ID: oddID, Table: true}, want{"SELECT *\n  FROM `p.d.t\\`x\\\\`", 2, 20}},
		{"odd name, elsewhere", ReferenceCase{Text: "SELECT 1\n", Line: 2, Column: 1, ID: oddID, Table: true}, want{"SELECT 1\n`p.d.t\\`x\\\\`", 2, 13}},
		{"odd name, after a backtick", ReferenceCase{Text: "SELECT * FROM `", Line: 1, Column: 16, ID: oddID, Table: true}, want{"SELECT * FROM `p.d.t\\`x\\\\`", 1, 27}},
		{"odd name, after a single quote", ReferenceCase{Text: "SELECT '", Line: 1, Column: 9, ID: oddID, Table: true}, want{"SELECT 'p.d.t`x\\\\'", 1, 19}},
	}

	in := make([]ReferenceCase, len(cases))
	for i, c := range cases {
		in[i] = c.in
	}

	raw, err := s.Editor.ProbeReferences(in, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}

	var got struct {
		Cases []struct {
			Text         string
			Line, Column int
		}
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}

	if len(got.Cases) != len(cases) {
		t.Fatalf("probe ran %d cases, want %d: %s", len(got.Cases), len(cases), raw)
	}

	for i, c := range cases {
		g := got.Cases[i]
		if g.Text != c.want.text || g.Line != c.want.line || g.Column != c.want.column {
			t.Errorf("%s: text %q, cursor %d:%d; want %q, %d:%d", c.name, g.Text, g.Line, g.Column, c.want.text, c.want.line, c.want.column)
		}
	}
}

// TestTelescopeInsertReferenceRouting checks that Edit ▸ Insert Reference
// (⌘I) acts on Telescope's selection while its panel is key: enabled for a
// table row and not for a query row, and run on the table.
func TestTelescopeInsertReferenceRouting(t *testing.T) {
	s, _, _ := newLibraryShell(t, "")
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	if !s.Editor.WaitReady(20 * time.Second) {
		t.Fatal("editor page not ready")
	}

	table := picker.Hit{
		Key:    picker.Key{Source: picker.Catalog, Kind: catalog.SearchKindTable, Project: "p", Dataset: "d", Name: "routed"},
		Title:  "routed",
		Object: catalog.SearchHit{Kind: catalog.SearchKindTable, Project: "p", Dataset: "d", Name: "routed"},
	}
	query := picker.Hit{Key: picker.Key{Source: picker.Queries, Name: "daily"}, Title: "daily"}

	onMain(t, func() {
		objc.Msg(s.NSApp, "activateIgnoringOtherApps:", true)
		s.openPicker()
	})

	key := func() bool {
		var ok bool

		onMain(t, func() { _, ok = s.telescopeKey() })

		return ok
	}
	if !waitFor(5*time.Second, key) {
		onMain(t, s.closePicker)
		t.Skip("Telescope cannot become key in this process")
	}

	var queryEnabled, tableEnabled, ran bool

	onMain(t, func() {
		w := s.searchWin
		w.rows, w.index = []picker.Hit{query, table}, 0
		queryEnabled = s.CommandEnabled("bqui.insertReference")
		w.index = 1
		tableEnabled = s.CommandEnabled("bqui.insertReference")
		ran = s.RunCommand("bqui.insertReference")
	})

	if queryEnabled || !tableEnabled || !ran {
		t.Fatalf("Insert Reference: enabled on a query row %v, on a table row %v, ran %v", queryEnabled, tableEnabled, ran)
	}

	want := "SELECT *\n  FROM `p.d.routed`" //nolint:unqueryvet // the query Insert Reference writes
	if !waitFor(10*time.Second, func() bool {
		var text string

		onMain(t, func() { text = s.Workspace.Tab().SQL })

		return text == want
	}) {
		t.Errorf("editor text is not %q", want)
	}
}

// TestTelescopeInsertReference checks Telescope's ⌘I: a table row closes
// Telescope and inserts the table into the editor; a query row names no
// object, so Telescope stays open.
func TestTelescopeInsertReference(t *testing.T) {
	s, _, _ := newLibraryShell(t, "")
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	if !s.Editor.WaitReady(20 * time.Second) {
		t.Fatal("editor page not ready")
	}

	table := picker.Hit{
		Key:    picker.Key{Source: picker.Catalog, Kind: catalog.SearchKindTable, Project: "p", Dataset: "d", Name: "t"},
		Title:  "t",
		Place:  "p.d",
		Object: catalog.SearchHit{Kind: catalog.SearchKindTable, Project: "p", Dataset: "d", Name: "t"},
	}
	query := picker.Hit{Key: picker.Key{Source: picker.Queries, Name: "daily"}, Title: "daily"}

	onMain(t, func() {
		s.openPicker()
		w := s.searchWin
		if w == nil {
			t.Error("Telescope did not open")
			return
		}

		w.rows, w.index = []picker.Hit{query, table}, 0
		w.insertReference()

		if s.searchWin == nil {
			t.Error("a query row closed Telescope")
			return
		}

		w.index = 1
		w.insertReference()

		if s.searchWin != nil {
			t.Error("a table row left Telescope open")
		}
	})

	want := "SELECT *\n  FROM `p.d.t`" //nolint:unqueryvet // the query Insert Reference writes
	deadline := time.Now().Add(10 * time.Second)

	var text string
	for time.Now().Before(deadline) {
		onMain(t, func() { text = s.Workspace.Tab().SQL })

		if text == want {
			return
		}

		time.Sleep(50 * time.Millisecond)
	}

	t.Errorf("editor text %q, want %q", text, want)
}
