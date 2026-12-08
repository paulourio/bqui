//go:build darwin

package ui

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/results"
)

var jsonRowFields = []results.Field{
	{Name: "id", Type: results.TypeInt64},
	{Name: "user", Type: results.TypeStruct, Fields: []results.Field{
		{Name: "name", Type: results.TypeString},
		{Name: "tier", Type: results.TypeString},
	}},
	{Name: "items", Type: results.TypeStruct, Repeated: true, Fields: []results.Field{
		{Name: "sku", Type: results.TypeString},
	}},
}

func jsonRow(id int64) []any {
	return []any{id, []any{"Ana", nil}, []any{[]any{"A-1"}, []any{"B-7"}}}
}

// waitMain polls cond on the main thread until it holds or 20 s pass.
func waitMain(t *testing.T, what string, cond func() bool) {
	t.Helper()

	deadline := time.Now().Add(20 * time.Second)

	for {
		var ok bool

		onMain(t, func() { ok = cond() })

		if ok {
			return
		}

		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}

		time.Sleep(10 * time.Millisecond)
	}
}

func TestInspectorShowsRowJSON(t *testing.T) {
	var p *InspectorPane

	onMain(t, func() {
		p = newInspectorPane(nil, &app.FakeBackend{})
		keepView(p.View)
	})

	onMain(t, func() { p.ShowRowJSON(jsonRowFields, jsonRow(7), 4) })
	waitMain(t, "row JSON", p.ShowsRowJSON)

	onMain(t, func() {
		// A new pane lays rows out at the default json_width.
		if p.RowJSONColumns() != results.DefaultColumns {
			t.Errorf("columns %d, want %d", p.RowJSONColumns(), results.DefaultColumns)
		}

		want := string(results.IndentRowJSON(jsonRowFields, jsonRow(7), results.DefaultColumns))
		if got := p.RowJSONText(); got != want {
			t.Errorf("text\n%s\nwant\n%s", got, want)
		}

		if got := p.RowJSONView().String(); got != want {
			t.Errorf("view shows %q", got)
		}

		if p.RowJSONNote() != "" || p.Current().Name != "Row 5" {
			t.Errorf("note %q, title %q", p.RowJSONNote(), p.Current().Name)
		}

		if !objc.Send[bool](p.rows.values.Scroll, "isHidden") {
			t.Error("the value tree is visible")
		}
	})
}

// A big row (a 10 MiB string, then 500k array items) is built off the
// main thread and cut at the cap.
func TestInspectorRowJSONOffMain(t *testing.T) {
	fields := []results.Field{{Name: "s", Type: results.TypeString}, {Name: "r", Type: results.TypeString, Repeated: true}}

	items := make([]any, 500_000)
	for i := range items {
		items[i] = "item"
	}

	row := []any{strings.Repeat("a", 10<<20), items}

	var p *InspectorPane

	onMain(t, func() {
		p = newInspectorPane(nil, &app.FakeBackend{})
		keepView(p.View)
	})

	var took time.Duration

	onMain(t, func() {
		start := time.Now()
		p.ShowRowJSON(fields, row, 0)
		took = time.Since(start)
	})

	if took > 50*time.Millisecond {
		t.Errorf("ShowRowJSON blocked the main thread for %v", took)
	}

	waitMain(t, "big row JSON", p.ShowsRowJSON)

	// Past app.RowJSONPlainBytes only the note shows.
	onMain(t, func() {
		if n := len(p.RowJSONText()); n != 0 {
			t.Errorf("text is %d bytes", n)
		}

		if note := p.RowJSONNote(); !strings.Contains(note, "too large to show") || p.RowJSONView().String() != app.WrapWords(note, noteColumns) {
			t.Errorf("note %q, view %.80q", note, p.RowJSONView().String())
		}
	})
}

// rowOfNumbers returns a row of one repeated INT64 field of n numbers,
// n+1 keys and values to color.
func rowOfNumbers(n int) ([]results.Field, []any) {
	items := make([]any, n)
	for i := range items {
		items[i] = int64(i % 10)
	}

	return []results.Field{{Name: "n", Type: results.TypeInt64, Repeated: true}}, []any{items}
}

// Past app.RowJSONColorRuns keys and values the row shows as plain text
// after its note.
func TestInspectorRowJSONPlainTier(t *testing.T) {
	fields, row := rowOfNumbers(app.RowJSONColorRuns)
	want := string(results.IndentRowJSON(fields, row, results.DefaultColumns))

	var p *InspectorPane

	onMain(t, func() {
		p = newInspectorPane(nil, &app.FakeBackend{})
		keepView(p.View)
		p.ShowRowJSON(fields, row, 0)
	})

	waitMain(t, "plain row JSON", p.ShowsRowJSON)

	onMain(t, func() {
		note := p.RowJSONNote()
		if p.RowJSONText() != want || !strings.Contains(note, "without colors") {
			t.Fatalf("%d bytes, note %q", len(p.RowJSONText()), note)
		}

		if got := p.RowJSONView().String(); got != app.WrapWords(note, noteColumns)+"\n\n"+want {
			t.Errorf("view shows %.80q", got)
		}
	})
}

// A line over app.JSONLineRunes is cut and followed by its note in the
// secondary color, colored or plain; the text before the note keeps its
// own color. The control is a row with no long line.
func TestInspectorRowJSONLineCut(t *testing.T) {
	long := strings.Repeat("a", 2*app.JSONLineRunes)
	note := app.LineCutNote(int64(len(`  "s": "`) + len(long) + len(`",`) - app.JSONLineRunes))

	colored := []results.Field{{Name: "s", Type: results.TypeString}, {Name: "k", Type: results.TypeBool}}
	numbers, items := rowOfNumbers(app.RowJSONColorRuns)
	plain := append([]results.Field{{Name: "s", Type: results.TypeString}}, numbers...)

	cases := []struct {
		name   string
		fields []results.Field
		row    []any
		cut    bool
		color  bool
	}{
		{"colored", colored, []any{long, true}, true, true},
		{"plain", plain, []any{long, items[0]}, true, false},
		{"control", colored, []any{"short", true}, false, true},
	}

	var p *InspectorPane

	onMain(t, func() {
		p = newInspectorPane(nil, &app.FakeBackend{})
		keepView(p.View)
	})

	for _, c := range cases {
		onMain(t, func() { p.ShowRowJSON(c.fields, c.row, 0) })
		waitMain(t, c.name+" row JSON", func() bool {
			return p.ShowsRowJSON() && strings.Contains(p.RowJSONView().String(), `"s"`) &&
				strings.Contains(p.RowJSONView().String(), "short") == !c.cut
		})

		onMain(t, func() {
			shown := p.RowJSONView().String()

			i := strings.Index(shown, note)
			if c.cut != (i >= 0) || (p.RowJSONNote() == "") != c.color {
				t.Fatalf("%s: note at %d, tier note %q, view %.120q", c.name, i, p.RowJSONNote(), shown)
			}

			if !c.cut {
				return
			}

			// The text is ASCII up to the note, so its byte index is its
			// UTF-16 index.
			secondary := appkit.SystemColor("secondaryLabelColor")
			if got := p.RowJSONView().ColorAt(i); !objc.Send[bool](got, "isEqual:", secondary) {
				t.Errorf("%s: note color %v, want secondaryLabelColor", c.name, got)
			}

			if got := p.RowJSONView().ColorAt(i - 1); objc.Send[bool](got, "isEqual:", secondary) {
				t.Errorf("%s: the cut string is in the note's color", c.name)
			}

			if line := shown[strings.LastIndexByte(shown[:i], '\n')+1 : i]; len(line) != app.JSONLineRunes {
				t.Errorf("%s: the cut line keeps %d characters", c.name, len(line))
			}
		})
	}
}

// clearPasteboard puts a marker on the pasteboard, so a test can tell
// that a copy has landed.
func clearPasteboard(t *testing.T) {
	t.Helper()
	onMain(t, func() { appkit.CopyToPasteboard("-marker-") })
}

// The copy button copies what the inspector shows: the value lines of a
// tree, the indented JSON of a JSON row, or an object's ID.
func TestInspectorCopyButton(t *testing.T) {
	var p *InspectorPane

	onMain(t, func() {
		p = newInspectorPane(nil, &app.FakeBackend{})
		keepView(p.View)
	})

	values, _ := app.CopyRow(app.CopyRowValues, jsonRowFields, jsonRow(7), results.DefaultColumns)
	indented := string(results.IndentRowJSON(jsonRowFields, jsonRow(7), results.DefaultColumns))
	pasted := func(want string) func() bool { return func() bool { return appkit.PasteboardString() == want } }

	clearPasteboard(t)
	onMain(t, func() {
		p.ShowRow(jsonRowFields, jsonRow(7), 0, "")

		if tip := p.CopyTip(); tip != copyRowTip || objc.Send[bool](p.copyButton, "isHidden") {
			t.Errorf("tree: tip %q, hidden %v", tip, objc.Send[bool](p.copyButton, "isHidden"))
		}

		p.ClickCopy()
	})
	waitMain(t, "the row's values", pasted(values))

	clearPasteboard(t)
	onMain(t, func() {
		p.ShowRowJSON(jsonRowFields, jsonRow(7), 0)
		p.ForgetRow() // its result was replaced: still shown, still copied

		if tip := p.CopyTip(); tip != copyRowJSONTip {
			t.Errorf("JSON: tip %q", tip)
		}

		p.ClickCopy()
	})
	waitMain(t, "the row's JSON", pasted(indented))

	onMain(t, func() {
		p.ShowTable(app.ObjectInfo{Kind: app.KindTable, Project: "p", Dataset: "d", Name: "t"}, nil)

		if tip := p.CopyTip(); tip != copyIDTip {
			t.Errorf("table: tip %q", tip)
		}

		p.ClickCopy()

		if got := appkit.PasteboardString(); got != "p.d.t" {
			t.Errorf("table copy %q", got)
		}

		p.ShowSections("Stage S00", "plan stage", nil)

		if !objc.Send[bool](p.copyButton, "isHidden") {
			t.Error("the copy button shows for a plan stage")
		}
	})
}

// A slow copy that finishes after a newer one does not replace it.
func TestCopyRowLaterNewestWins(t *testing.T) {
	orig := buildCopy
	buildCopy = func(ctx context.Context, req app.CopyRequest) app.CopyResult {
		if req.Kind == app.CopyRowJSON {
			time.Sleep(300 * time.Millisecond)
		}

		return orig(ctx, req)
	}

	t.Cleanup(func() { buildCopy = orig })

	var notes []string

	notify := func(msg string) { notes = append(notes, msg) }
	indented := string(results.IndentRowJSON(jsonRowFields, jsonRow(1), results.DefaultColumns))

	clearPasteboard(t)
	onMain(t, func() {
		copyRowLater(objc.Main, notify, nil, app.CopyRowJSON, jsonRowFields, jsonRow(1), results.DefaultColumns)     // slow
		copyRowLater(objc.Main, notify, nil, app.CopyRowIndented, jsonRowFields, jsonRow(1), results.DefaultColumns) // fast, newer
	})
	waitMain(t, "the newer copy", func() bool { return appkit.PasteboardString() == indented })

	time.Sleep(500 * time.Millisecond) // the slow build posts

	onMain(t, func() {
		if got := appkit.PasteboardString(); got != indented || len(notes) != 0 {
			t.Errorf("pasteboard %.40q, notes %q", got, notes)
		}
	})
}

// slowBuilds swaps buildRowJSON for one that sleeps and counts builds and
// their peak concurrency.
func slowBuilds(t *testing.T, delay time.Duration) (calls, peak *atomic.Int32) {
	t.Helper()

	calls, peak = &atomic.Int32{}, &atomic.Int32{}

	var running atomic.Int32

	orig := buildRowJSON
	buildRowJSON = func(fields []results.Field, row []any, cols int) app.RowJSON {
		calls.Add(1)

		n := running.Add(1)
		defer running.Add(-1)

		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}

		time.Sleep(delay)

		return orig(fields, row, cols)
	}

	t.Cleanup(func() { buildRowJSON = orig })

	return calls, peak
}

// A burst of selections runs one build at a time and shows the last.
func TestInspectorRowJSONLatestWins(t *testing.T) {
	calls, peak := slowBuilds(t, 200*time.Millisecond)

	var p *InspectorPane

	onMain(t, func() {
		p = newInspectorPane(nil, &app.FakeBackend{})
		keepView(p.View)
	})

	onMain(t, func() {
		for i := range int64(10) {
			p.ShowRowJSON(jsonRowFields, jsonRow(i), i)
		}
	})

	waitMain(t, "row 9", func() bool {
		return p.RowJSONText() == string(results.IndentRowJSON(jsonRowFields, jsonRow(9), p.RowJSONColumns()))
	})

	time.Sleep(300 * time.Millisecond)

	if peak.Load() != 1 || calls.Load() > 2 {
		t.Errorf("builds: %d, peak concurrency %d", calls.Load(), peak.Load())
	}

	// A JSON build still running, then a tree: the tree stays.
	onMain(t, func() {
		p.ShowRowJSON(jsonRowFields, jsonRow(1), 1)
		p.ShowRow(jsonRowFields, jsonRow(2), 2, "id")
	})

	time.Sleep(400 * time.Millisecond) // the build finishes and posts

	onMain(t, func() {
		if p.ShowsRowJSON() || !objc.Send[bool](p.rows.rj.text.Scroll, "isHidden") {
			t.Error("a stale JSON build replaced the tree")
		}

		if _, path := p.ValueRows(); path != "id" || p.Current().Name != "Row 3" {
			t.Errorf("tree path %q, title %q", path, p.Current().Name)
		}
	})
}

// The inspected row follows the bottom tab: JSON and tree, focus kept;
// another object stops it.
func TestInspectorRowFollowsView(t *testing.T) {
	var p *InspectorPane

	onMain(t, func() {
		p = newInspectorPane(nil, &app.FakeBackend{})
		keepView(p.View)
	})

	onMain(t, func() {
		p.ShowRow(jsonRowFields, jsonRow(3), 2, "items[1].sku")
		p.SyncRowForm(false) // already a tree: no change
		p.SyncRowForm(true)
	})

	waitMain(t, "row JSON", p.ShowsRowJSON)

	onMain(t, func() {
		if p.Current().Name != "Row 3" {
			t.Errorf("title %q", p.Current().Name)
		}

		p.SyncRowForm(false)

		if _, path := p.ValueRows(); p.ShowsRowJSON() || path != "items[1].sku" {
			t.Errorf("back to the tree: JSON %v, path %q", p.ShowsRowJSON(), path)
		}

		p.ShowSections("Stage S00", "plan stage", nil)
		p.SyncRowForm(true)
		p.SyncRowForm(false)

		if p.Current().Name != "Stage S00" || p.ShowsRowJSON() {
			t.Errorf("after another object: title %q, JSON %v", p.Current().Name, p.ShowsRowJSON())
		}
	})
}

// A row from a replaced result stays shown but no longer follows the tab.
func TestInspectorRowOfReplacedResult(t *testing.T) {
	grid := func() *results.Grid {
		m := &results.MemoryStore{}
		g := results.NewGrid(jsonRowFields, m)
		results.AppendRows(g, m, [][]any{jsonRow(1), jsonRow(2)})

		return g
	}

	s := &Shell{}

	onMain(t, func() {
		s.Inspector = newInspectorPane(nil, &app.FakeBackend{})
		s.JSON = newJSONPane(nil, nil, s.Inspector, nil)
		keepView(s.Inspector.View)
		keepView(s.JSON.View)
		s.JSON.Update(app.RunSnapshot{Grid: grid()})
		s.JSON.inspect(1)
	})

	waitMain(t, "row JSON", s.Inspector.ShowsRowJSON)

	onMain(t, func() {
		s.JSON.Update(app.RunSnapshot{Grid: grid()}) // a new result
		s.Inspector.SyncRowForm(false)

		if !s.Inspector.ShowsRowJSON() || s.Inspector.Current().Name != "Row 2" {
			t.Errorf("after a new result: JSON %v, title %q", s.Inspector.ShowsRowJSON(), s.Inspector.Current().Name)
		}

		// Control: a row of the current result still follows the tab.
		s.JSON.inspect(0)
	})

	waitMain(t, "row 1 JSON", func() bool { // the layout may align values: ignore whitespace
		return strings.Contains(strings.Join(strings.Fields(s.Inspector.RowJSONText()), ""), `"id":"1"`)
	})

	onMain(t, func() {
		s.Inspector.SyncRowForm(false)

		if s.Inspector.ShowsRowJSON() {
			t.Error("a row of the current result did not follow the tab")
		}
	})
}

// TestRowAndJSONRefusedCopyUsesNotifyError checks that refused row, value,
// and JSONPane copies report through NotifyError without calling Notify.
func TestRowAndJSONRefusedCopyUsesNotifyError(t *testing.T) {
	t.Cleanup(func() { SetCopyLimits(results.CopyLimits{}) })

	// 1. rowInspector: refused Copy (lowered byte cap) and copyValue (past MaxCopyBytes).
	var info, errs []string

	onMain(t, func() {
		r := newRowInspector(rowInspectorOptions{
			Post:        objc.Main,
			Notify:      func(m string) { info = append(info, m) },
			NotifyError: func(m string) { errs = append(errs, m) },
		})
		keepView(r.View())
		r.copyValue(strings.Repeat("x", app.MaxCopyBytes+1))

		if len(errs) != 1 || !strings.Contains(errs[0], "Nothing copied") || len(info) != 0 {
			t.Errorf("copyValue refusal: info=%q errs=%q", info, errs)
		}

		info, errs = nil, nil
		SetCopyLimits(results.CopyLimits{Bytes: 4})
		r.ShowTree(jsonRowFields, jsonRow(1), 0, "")
		r.Copy()
	})
	waitMain(t, "row copy refusal", func() bool { return !copyBusy() })
	onMain(t, func() {
		if len(errs) != 1 || !strings.Contains(errs[0], "Nothing copied") || len(info) != 0 {
			t.Errorf("rowInspector.Copy refusal: info=%q errs=%q", info, errs)
		}
	})

	// 2. JSONPane: refused row copy -> NotifyError only; truncated Copy All -> Notify only.
	g := memGrid(t, 5, "n")
	info, errs = nil, nil

	onMain(t, func() {
		SetCopyLimits(results.CopyLimits{Bytes: 2})
		jp := newJSONPane(objc.Main, nil, nil, nil)
		keepView(jp.View)
		jp.notifyHook = func(m string) { info = append(info, m) }
		jp.NotifyError = func(m string) { errs = append(errs, m) }
		jp.Update(app.RunSnapshot{Grid: g})
		jp.copyRow(app.CopyRowJSON, 0)
	})
	waitMain(t, "JSON row copy refusal", func() bool { return !copyBusy() })
	onMain(t, func() {
		if len(errs) != 1 || !strings.Contains(errs[0], "Nothing copied") || len(info) != 0 {
			t.Errorf("JSONPane refused copy: info=%q errs=%q", info, errs)
		}
	})

	info, errs = nil, nil
	onMain(t, func() {
		SetCopyLimits(results.CopyLimits{Bytes: 15})
		jp := newJSONPane(objc.Main, nil, nil, nil)
		keepView(jp.View)
		jp.notifyHook = func(m string) { info = append(info, m) }
		jp.NotifyError = func(m string) { errs = append(errs, m) }
		jp.Update(app.RunSnapshot{Grid: g})
		jp.copyAll()
	})
	waitMain(t, "JSON truncated Copy All", func() bool { return !copyBusy() })
	onMain(t, func() {
		if len(info) != 1 || !strings.Contains(info[0], "Copied the first") || len(errs) != 0 {
			t.Errorf("JSONPane truncated copy: info=%q errs=%q", info, errs)
		}
	})
}
