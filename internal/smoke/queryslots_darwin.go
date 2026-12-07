//go:build darwin

package smoke

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/ui"
)

// querySlotsResult captures ⌘1 … ⌘9 sent as real key events: the window's
// keymap must take them before Monaco and the Workbooks tree do, and a
// slot with a query moves the focus to the editor.
type querySlotsResult struct {
	Menu  []string // the keys Query ▸ Open Query's items show
	Names []string // the new workbook's queries, as the tree shows them

	Editor2 slotPress // ⌘2 in the editor
	Tree1   slotPress // ⌘1 in the Workbooks tree
	Empty3  slotPress // ⌘3 in the tree with two queries: nothing opens
	Stray   string    // a modal, sheet or panel left open

	// Kept holds the editor-focus-switch rounds: a slot key from the
	// tree, the tree focused again on the next main-thread turn, and
	// whether it still had the focus focusHold later. Takes is the
	// positive control: the slot key alone gives the editor the focus.
	Kept  []focusRound
	Takes focusTake
	// NewQueryFocus and FindFocus: New Query and Edit ▸ Find, started
	// with the tree focused, focused Monaco and the find input.
	NewQueryFocus, FindFocus bool
	// Rule is the page focus rule run in place (window focus event, nothing
	// focused): Kept, a selection outside the editor stays; Control, with
	// none Monaco takes the focus.
	Rule struct{ Kept, Control bool }

	Err string
}

// focusRound is one slot key press whose switch the user overrides at
// once by focusing the tree.
type focusRound struct {
	Open      string
	TreeLater bool // the tree still had the focus focusHold later
}

// focusTake is a slot key press from the tree left alone.
type focusTake struct {
	Open          string
	EditorFocused bool // the web view is first responder after the key
	TextFocus     bool // Monaco's text input got the focus within keyWait
}

// focusHold is how long a focus moved away during a switch must stay
// put: as long as the page keeps a pending focus request.
const focusHold = 1500 * time.Millisecond

// focusRounds is how many times editor-focus-switch tries to lose the
// focus.
const focusRounds = 5

// slotPress is one slot key press: the query open afterwards and where
// the focus was just before the key, in the same main-thread turn right
// after it (what the key handler did), and once the wait ended.
type slotPress struct {
	Open                          string
	TreeBefore                    bool // the Workbooks tree had the focus
	EditorAfterKey, EditorAtLater bool // the editor had the focus
}

func (p slotPress) String() string {
	return fmt.Sprintf("open %q, tree focused before %v, editor focused after the key %v, later %v",
		p.Open, p.TreeBefore, p.EditorAfterKey, p.EditorAtLater)
}

// openQueryItemKey returns the key Query ▸ Open Query ▸ item shows, as
// menuKey does. Main thread.
func openQueryItemKey(s *ui.Shell, item string) string {
	open := mainMenuItem(s, "Query", "Open Query")
	if open == objc.Nil || objc.Msg(open, "submenu") == objc.Nil {
		return "missing"
	}

	return itemKey(objc.Msg(objc.Msg(open, "submenu"), "itemWithTitle:", objc.String(item)))
}

// editorFocused reports whether the editor's web view, or a view inside
// it, is the main window's first responder. Main thread.
func editorFocused(s *ui.Shell) bool {
	fr := objc.Msg(s.Window, "firstResponder")

	return fr != objc.Nil && objc.Send[bool](fr, "isKindOfClass:", objc.Cls("NSView")) &&
		objc.Send[bool](fr, "isDescendantOf:", s.Editor.Web.View)
}

// querySlotsFlow makes a workbook with two queries (New Workbook, then New Query),
// so the slots do not depend on what earlier flows created, and presses
// the slot keys with the editor and then the tree focused.
func querySlotsFlow(s *ui.Shell) querySlotsResult {
	var (
		r  querySlotsResult
		wb string
	)

	onMain(func() {
		for n := 1; n <= app.QuerySlots; n++ {
			r.Menu = append(r.Menu, openQueryItemKey(s, "Open Query "+strconv.Itoa(n)))
		}

		s.NewWorkbook()

		q, ok := s.Workspace.CurrentQuery()
		if !ok {
			r.Err = "New Workbook opened no library query"

			return
		}

		wb = q.Workbook
		s.NewQueryIn(wb)
		r.Names = s.Workbooks.Queries(wb)
	})

	if r.Err == "" && len(r.Names) != 2 {
		r.Err = fmt.Sprintf("workbook %s shows %q, want two queries", wb, r.Names)
	}

	if r.Err != "" {
		return r
	}

	current := func() string {
		q, _ := s.Workspace.CurrentQuery()

		return q.Name
	}

	// press sends ⌘chars with focus set by focus and waits up to wait for
	// want to open.
	press := func(focus func(), chars, want string, wait time.Duration) slotPress {
		var p slotPress

		// No pause after the previous press: its switch must not take
		// the focus back from the view focused next
		// (editor-focus-switch).
		onMain(focus)
		time.Sleep(settleDelay)
		onMain(func() {
			p.TreeBefore = s.Workbooks.Outline.Focused()
			sendKey(s, chars, nsCommandKey)
			p.EditorAfterKey = editorFocused(s)
		})
		waitMain(wait, func() bool { return current() == want })
		onMain(func() { p.Open, p.EditorAtLater = current(), editorFocused(s) })

		return p
	}

	editor := func() { s.Editor.Focus() }
	tree := func() {
		s.SelectSidebar(ui.SidebarWorkbooks)
		s.Workbooks.Outline.Focus()
	}

	r.Editor2 = press(editor, "2", r.Names[1], keyWait)
	r.Tree1 = press(tree, "1", r.Names[0], keyWait)
	// Slot 3 is empty: nothing may open and the key handler must leave
	// the focus in the tree. The switch is synchronous, so a short wait
	// is enough to see a wrong one.
	r.Empty3 = press(tree, "3", "", settleDelay)
	r.Kept, r.Takes = focusSwitchRounds(s, tree)
	r.NewQueryFocus, r.FindFocus = focusEntryPoints(s, tree)

	onMain(s.Editor.Focus)

	if raw, err := s.Editor.ProbeFocusRule(keyProbeTimeout); err == nil {
		var rule struct {
			Kept    bool `json:"kept"`
			Control bool `json:"control"`
		}

		if json.Unmarshal(raw, &rule) == nil {
			r.Rule.Kept, r.Rule.Control = rule.Kept, rule.Control
		}
	}

	onMain(func() { r.Stray = closeStrayModal(s) })

	return r
}

// focusSwitchRounds presses slot keys from the tree, alternating between
// the workbook's two queries (the first one is open). In focusRounds
// rounds the tree takes the focus back in the same main-thread turn,
// before the page handles the switch, and must keep it; then one key
// alone must give Monaco the focus.
func focusSwitchRounds(s *ui.Shell, tree func()) ([]focusRound, focusTake) {
	var (
		kept []focusRound
		take focusTake
	)

	current := func() string {
		q, _ := s.Workspace.CurrentQuery()

		return q.Name
	}

	for i := range focusRounds {
		n := (i + 1) % 2
		onMain(tree)
		onMain(func() {
			sendKey(s, strconv.Itoa(n+1), nsCommandKey)
			tree()
		})
		time.Sleep(focusHold)

		var r focusRound

		onMain(func() { r.Open, r.TreeLater = current(), s.Workbooks.Outline.Focused() })
		kept = append(kept, r)
	}

	n := (focusRounds + 1) % 2 // the query the last round did not open
	onMain(tree)
	onMain(func() {
		sendKey(s, strconv.Itoa(n+1), nsCommandKey)
		take.Open, take.EditorFocused = current(), editorFocused(s)
	})

	take.TextFocus = waitPageFocus(s, keyWait, func(f pageFocus) bool { return f.TextFocus })

	return kept, take
}

// pageFocus is where the key probe saw the page's focus.
type pageFocus struct {
	TextFocus bool `json:"textFocus"` // Monaco's text input
	FindFocus bool `json:"findFocus"` // the find widget
}

// waitPageFocus polls the key probe until want holds or wait elapses.
// Call from a worker goroutine.
func waitPageFocus(s *ui.Shell, wait time.Duration, want func(pageFocus) bool) bool {
	deadline := time.Now().Add(wait)

	for time.Now().Before(deadline) {
		raw, err := s.Editor.ProbeKeys(keyProbeTimeout)
		if err != nil {
			return false
		}

		var f pageFocus
		if json.Unmarshal(raw, &f) == nil && want(f) {
			return true
		}

		time.Sleep(pollInterval)
	}

	return false
}

// focusEntryWait is how soon an entry point that moves the focus into
// the editor must show it.
const focusEntryWait = time.Second

// focusEntryPoints starts New Query and Edit ▸ Find with the Workbooks
// tree focused: Monaco, then the find input, must have the focus within
// focusEntryWait, also when the page's focus event lands after the
// request.
func focusEntryPoints(s *ui.Shell, tree func()) (newQuery, find bool) {
	onMain(tree)
	onMain(s.NewQuery)

	newQuery = waitPageFocus(s, focusEntryWait, func(f pageFocus) bool { return f.TextFocus })

	onMain(tree)
	onMain(func() { s.Editor.Action("actions.find") })

	find = waitPageFocus(s, focusEntryWait, func(f pageFocus) bool { return f.FindFocus })

	onMain(func() { s.Editor.Action("closeFindWidget") })

	return newQuery, find
}

func querySlotsChecks(rep *Report, r querySlotsResult) {
	name := func(i int) string {
		if r.Err != "" || len(r.Names) != 2 {
			return "(no workbook: " + r.Err + ")"
		}

		return r.Names[i]
	}

	var keys []string
	for n := 1; n <= app.QuerySlots; n++ {
		keys = append(keys, "⌘"+strconv.Itoa(n))
	}

	rep.check("query-slots-menu", slices.Equal(r.Menu, keys), "Open Query items show %q", r.Menu)
	rep.check("query-slots-editor", r.Editor2.Open == name(1), "⌘2 in the editor: %v; want %q", r.Editor2, name(1))
	rep.check("query-slots-tree", r.Tree1.Open == name(0) && r.Tree1.TreeBefore && r.Tree1.EditorAfterKey,
		"⌘1 in the Workbooks tree: %v; want %q, tree then editor focused", r.Tree1, name(0))
	rep.check("query-slots-empty", r.Empty3.Open == name(0) && r.Empty3.TreeBefore && !r.Empty3.EditorAfterKey,
		"⌘3 with two queries: %v; want %q, the focus left in the tree by the key", r.Empty3, name(0))
	rep.check("query-slots-no-modal", r.Stray == "", "left open after the slot keys: %q", r.Stray)

	lost := 0

	for i, k := range r.Kept {
		if k.Open != name((i+1)%2) || !k.TreeLater {
			lost++
		}
	}

	rep.check("editor-focus-switch", len(r.Kept) == focusRounds && lost == 0,
		"%d of %d slot keys from the tree, the tree focused again at once: the switch took the focus back "+
			"or opened the wrong query (%+v)", lost, len(r.Kept), r.Kept)

	want := name((focusRounds + 1) % 2)
	rep.check("editor-focus-switch-takes", r.Takes.Open == want && r.Takes.EditorFocused && r.Takes.TextFocus,
		"a slot key from the tree: %+v; want %q open, the editor first responder and Monaco focused within %v",
		r.Takes, want, keyWait)
	rep.check("editor-focus-new-query", r.NewQueryFocus,
		"New Query from the Workbooks tree: Monaco focused within %v: %v", focusEntryWait, r.NewQueryFocus)
	rep.check("editor-focus-find", r.FindFocus,
		"Edit ▸ Find from the Workbooks tree: the find input focused within %v: %v", focusEntryWait, r.FindFocus)
	rep.check("editor-focus-keeps-selection", r.Rule.Kept && r.Rule.Control,
		"page focus with nothing focused: a selection outside the editor kept %v (want true), Monaco focused "+
			"without one %v (want true)", r.Rule.Kept, r.Rule.Control)
}
