//go:build darwin

package appkit

import (
	"slices"
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

type vimTestOutlineSrc struct {
	children map[uint64][]uint64
	cells    map[uint64]OutlineCell
}

func (s *vimTestOutlineSrc) Children(parent uint64) []uint64 { return s.children[parent] }
func (s *vimTestOutlineSrc) Expandable(item uint64) bool     { return len(s.children[item]) > 0 }
func (s *vimTestOutlineSrc) Cell(item uint64) OutlineCell    { return s.cells[item] }

var (
	vimMarkedTextFlag  bool
	vimMarkedTextClass = objc.LazyClass("BQUITestMarkedTextResponder", "NSResponder", []string{"NSTextInputClient"}, func() []objc.Method {
		return []objc.Method{
			{Sel: "acceptsFirstResponder", Fn: func(objc.ID, objc.SEL) bool { return true }},
			{Sel: "hasMarkedText", Fn: func(objc.ID, objc.SEL) bool { return vimMarkedTextFlag }},
		}
	})
)

func TestWindowKeyDownFilterAndGuards(t *testing.T) {
	onMain(t, func() {
		app := objc.Msg(objc.Cls("NSApplication"), "sharedApplication")
		objc.Msg(app, "activateIgnoringOtherApps:", true)

		win := NewWindow("vim-filter-test", MakeRect(0, 0, 320, 200))
		defer objc.Msg(win, "close")

		objc.Msg(win, "makeKeyAndOrderFront:", objc.Nil)

		var got []KeyEvent

		SetKeyDownFilter(win, func(ev KeyEvent) bool {
			got = append(got, ev)

			return true
		})

		if _, ok := keyDownFilters.Get(win); !ok {
			t.Fatal("keyDownFilter not registered")
		}

		key := objc.Send[bool](win, "isKeyWindow")
		winNum := objc.Send[int64](win, "windowNumber")

		// KeyUp bypasses filter.
		objc.Msg(win, "sendEvent:", NewKeyEvent(EventKeyUp, 0, winNum, "j", 38))
		if len(got) != 0 {
			t.Fatalf("KeyUp triggered filter: %+v", got)
		}

		// KeyDown reaches filter with KeyCode populated when window is key.
		objc.Msg(win, "sendEvent:", NewKeyEvent(EventKeyDown, 0, winNum, "\x1b", 53))
		if key && (len(got) != 1 || got[0].KeyCode != 53) {
			t.Fatalf("KeyDown Escape: got %+v, want 1 event with KeyCode 53", got)
		}

		// Active IME composition (hasMarkedText == true) suppresses filter.
		resp := objc.Msg(objc.Msg(vimMarkedTextClass(), "alloc"), "init")
		defer objc.Release(resp)

		objc.Msg(win, "makeFirstResponder:", resp)
		got = nil
		vimMarkedTextFlag = true
		objc.Msg(win, "sendEvent:", NewKeyEvent(EventKeyDown, 0, winNum, "a", 0))
		if len(got) != 0 {
			t.Fatalf("hasMarkedText=true should bypass filter, got %+v", got)
		}

		// Clearing marked text restores filter.
		vimMarkedTextFlag = false
		objc.Msg(win, "sendEvent:", NewKeyEvent(EventKeyDown, 0, winNum, "a", 0))
		if key && (len(got) != 1 || got[0].Chars != "a") {
			t.Fatalf("hasMarkedText=false should invoke filter, got %+v", got)
		}

		// nil removes filter from registry.
		SetKeyDownFilter(win, nil)
		if _, ok := keyDownFilters.Get(win); ok {
			t.Error("SetKeyDownFilter(win, nil) did not delete entry")
		}

		// DetachContent also removes filter.
		SetKeyDownFilter(win, func(KeyEvent) bool { return false })
		DetachContent(win)
		if _, ok := keyDownFilters.Get(win); ok {
			t.Error("DetachContent did not delete keyDownFilter")
		}
	})

	seen := make(map[string]bool)
	for _, s := range RegistryStats() {
		seen[s.Name] = true
	}

	for _, want := range []string{"keyDownFilters", "hintOverlays", "canvasFocusable"} {
		if !seen[want] {
			t.Errorf("RegistryStats missing %q", want)
		}
	}
}

func TestHintOverlayViewRectAndBadge(t *testing.T) {
	onMain(t, func() {
		objc.Msg(objc.Cls("NSApplication"), "sharedApplication")

		win := NewWindow("vim-overlay-test", MakeRect(0, 0, 400, 300))
		defer objc.Msg(win, "close")

		cv := objc.Msg(win, "contentView")
		top := NewView()
		bottom := NewView()
		hidden := NewView()
		objc.Msg(hidden, "setHidden:", true)

		objc.Msg(cv, "addSubview:", top)
		objc.Msg(cv, "addSubview:", bottom)
		objc.Msg(cv, "addSubview:", hidden)

		Activate(
			Equal(Anchor(top, "leadingAnchor"), Anchor(cv, "leadingAnchor"), 10),
			Equal(Anchor(top, "topAnchor"), Anchor(cv, "topAnchor"), 10),
			EqualConst(Anchor(top, "widthAnchor"), 80),
			EqualConst(Anchor(top, "heightAnchor"), 24),
			Equal(Anchor(bottom, "leadingAnchor"), Anchor(cv, "leadingAnchor"), 10),
			Equal(Anchor(bottom, "bottomAnchor"), Anchor(cv, "bottomAnchor"), -10),
			EqualConst(Anchor(bottom, "widthAnchor"), 80),
			EqualConst(Anchor(bottom, "heightAnchor"), 24),
			Equal(Anchor(hidden, "leadingAnchor"), Anchor(cv, "leadingAnchor"), 10),
			Equal(Anchor(hidden, "topAnchor"), Anchor(cv, "topAnchor"), 50),
			EqualConst(Anchor(hidden, "widthAnchor"), 80),
			EqualConst(Anchor(hidden, "heightAnchor"), 24),
		)

		var drewBounds Rect

		overlay := NewHintOverlay(func(b Rect) {
			drewBounds = b
			DrawHintBadge(MakeRect(10, 10, 40, 20), b, "as", 1, HintBadgeColors{
				BG:     RGB(0.1, 0.1, 0.1, 1),
				Border: RGB(0.9, 0.7, 0.1, 1),
				FG:     RGB(1, 1, 1, 1),
				FGDim:  RGB(0.5, 0.5, 0.5, 1),
			})
		})
		AddFilling(cv, overlay, 0)

		objc.Msg(cv, "layoutSubtreeIfNeeded")

		if !objc.Send[bool](overlay, "isFlipped") {
			t.Error("hint overlay isFlipped = false, want true")
		}

		if hit := objc.Msg(overlay, "hitTest:", Point{X: 20, Y: 20}); hit != objc.Nil {
			t.Errorf("hint overlay hitTest: = %#x, want nil (click-through)", hit)
		}

		topRect, ok := ViewRectInContent(win, top)
		if !ok {
			t.Fatal("ViewRectInContent(top) returned false")
		}

		botRect, ok := ViewRectInContent(win, bottom)
		if !ok {
			t.Fatal("ViewRectInContent(bottom) returned false")
		}

		if topRect.Origin.Y >= botRect.Origin.Y {
			t.Errorf("flipped Y order wrong: top=%+v bottom=%+v", topRect, botRect)
		}

		if sub, ok := ViewSubrectInContent(win, top, MakeRect(10, 0, 30, 12)); !ok || sub.Size.Width != 30 || sub.Size.Height != 12 {
			t.Errorf("ViewSubrectInContent(top, in-bounds) = (%+v, %v), want 30x12 true", sub, ok)
		}

		if _, ok := ViewSubrectInContent(win, top, MakeRect(200, 0, 30, 12)); ok {
			t.Error("ViewSubrectInContent(top, out-of-bounds) returned true, want false")
		}

		if _, ok := ViewRectInContent(win, hidden); ok {
			t.Error("ViewRectInContent(hidden) returned true, want false")
		}

		if _, ok := ViewRectInContent(win, objc.Nil); ok {
			t.Error("ViewRectInContent(nil) returned true, want false")
		}

		if _, ok := ViewRectInContent(objc.Nil, top); ok {
			t.Error("ViewRectInContent(nil window) returned true, want false")
		}

		// Render BQUIHintOverlayView directly into a bitmap and confirm both
		// drawRect: bounds delivery and non-white badge ink.
		wantBounds := ViewBounds(overlay)
		rep := drawBitmap(t, func() {
			objc.Msg(overlay, "drawRect:", wantBounds)
		})

		if drewBounds != wantBounds || drewBounds.Size.Width <= 0 || drewBounds.Size.Height <= 0 {
			t.Errorf("overlay drawRect: bounds = %+v, want non-empty %+v", drewBounds, wantBounds)
		}

		darkPixels := 0
		for y := range bitmapSide {
			for x := range bitmapSide {
				if dark(rep, x, y) {
					darkPixels++
				}
			}
		}

		if darkPixels == 0 {
			t.Error("DrawHintBadge painted 0 dark pixels")
		}

		// Child overlay window mounts above parent, reports flipped window rects,
		// and tears down cleanly without leaving registry entries behind.
		if wr, ok := ViewRectInWindow(win, top); !ok || wr.Size.Width != 80 || wr.Size.Height != 24 {
			t.Errorf("ViewRectInWindow(top) = (%+v, %v), want 80x24 true", wr, ok)
		}

		ovWin, ovView := NewHintOverlayWindow(win, func(Rect) {})
		if ovWin == objc.Nil || ovView == objc.Nil {
			t.Fatal("NewHintOverlayWindow returned nil")
		}

		if !objc.Send[bool](ovWin, "ignoresMouseEvents") {
			t.Error("hint overlay window must ignore mouse events")
		}

		ShowHintOverlayWindow(win, ovWin, ovView)
		if objc.Msg(ovWin, "parentWindow") != win {
			t.Error("ShowHintOverlayWindow did not attach overlayWin as child of parent")
		}

		HideHintOverlayWindow(win, ovWin, ovView)
		if objc.Msg(ovWin, "parentWindow") != objc.Nil {
			t.Error("HideHintOverlayWindow did not detach overlayWin from parent")
		}

		DestroyHintOverlayWindow(win, ovWin, ovView)
		if _, ok := hintOverlays.Get(ovView); ok {
			t.Error("DestroyHintOverlayWindow leaked hintOverlays entry")
		}
	})
}

func TestTableVimNavigationAndVisibleRects(t *testing.T) {
	onMain(t, func() {
		objc.Msg(objc.Cls("NSApplication"), "sharedApplication")

		const totalRows = 40

		colCells := func(prefix string) []CellText {
			out := make([]CellText, totalRows)
			for i := range out {
				out[i] = CellText{Text: prefix}
			}

			return out
		}

		src := &stubTableSrc{rows: totalRows, cols: map[string][]CellText{
			"#": colCells("#"),
			"a": colCells("a"),
			"b": colCells("b"),
			"c": colCells("c"),
		}}

		tbl := NewTable(src, TableOptions{CellSelection: true, RowHeader: "#"})
		win := NewWindow("vim-table-test", MakeRect(0, 0, 400, 200))
		defer objc.Msg(win, "close")

		AddFilling(objc.Msg(win, "contentView"), tbl.Scroll, 0)
		tbl.SetColumns([]TableColumn{
			{ID: "#", Width: 40, Sortable: true},
			{ID: "a", Width: 80, Sortable: true},
			{ID: "b", Width: 80, Sortable: false},
			{ID: "c", Width: 80, Sortable: true},
		})
		tbl.Reload()
		objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")

		// FirstSelectedRow on empty selection and nil receiver.
		var nilTable *Table
		if _, ok := nilTable.FirstSelectedRow(); ok {
			t.Error("nil Table.FirstSelectedRow returned true")
		}

		if row, ok := tbl.FirstSelectedRow(); ok {
			t.Errorf("empty FirstSelectedRow = (%d, true), want (0, false)", row)
		}

		// Whole-row vertical step from empty selection selects row 0.
		if !tbl.StepCell(1, 0, false) {
			t.Fatal("StepCell(1, 0, false) returned false")
		}

		if row, ok := tbl.FirstSelectedRow(); !ok || row != 0 {
			t.Errorf("FirstSelectedRow after StepCell(1,0) = (%d, %v), want (0, true)", row, ok)
		}

		if got := tbl.SelectedRows(); !slices.Equal(got, []int{0}) {
			t.Errorf("after initial StepCell(1,0): rows=%v, want [0]", got)
		}

		if got := tbl.SelectedColumns(); got != nil {
			t.Errorf("whole-row step activated columns: %v", got)
		}

		// Horizontal step activates cell selection skipping row header "#".
		if !tbl.StepCell(0, 1, false) {
			t.Fatal("StepCell(0, 1, false) returned false")
		}

		if got := tbl.SelectedColumns(); !slices.Equal(got, []string{"a"}) {
			t.Errorf("after StepCell(0,1): cols=%v, want [a]", got)
		}

		// Counted step + extend builds a 2D cell rectangle.
		if !tbl.StepCell(2, 2, true) {
			t.Fatal("StepCell(2, 2, true) returned false")
		}

		if got := tbl.SelectedRows(); !slices.Equal(got, []int{0, 1, 2}) {
			t.Errorf("after extend (2,2): rows=%v, want [0 1 2]", got)
		}

		if got := tbl.SelectedColumns(); !slices.Equal(got, []string{"a", "b", "c"}) {
			t.Errorf("after extend (2,2): cols=%v, want [a b c]", got)
		}

		// CollapseCellSelection shrinks back to focus cell (row 2, col c).
		tbl.CollapseCellSelection()
		if got := tbl.SelectedRows(); !slices.Equal(got, []int{2}) {
			t.Errorf("after CollapseCellSelection: rows=%v, want [2]", got)
		}

		if got := tbl.SelectedColumns(); !slices.Equal(got, []string{"c"}) {
			t.Errorf("after CollapseCellSelection: cols=%v, want [c]", got)
		}

		// JumpColEdge: 0 -> first selectable col ("a"), $ -> last ("c").
		if !tbl.JumpColEdge(false, false) {
			t.Fatal("JumpColEdge(false, false) returned false")
		}

		if got := tbl.SelectedColumns(); !slices.Equal(got, []string{"a"}) {
			t.Errorf("JumpColEdge start: cols=%v, want [a]", got)
		}

		if !tbl.JumpColEdge(true, false) {
			t.Fatal("JumpColEdge(true, false) returned false")
		}

		if got := tbl.SelectedColumns(); !slices.Equal(got, []string{"c"}) {
			t.Errorf("JumpColEdge end: cols=%v, want [c]", got)
		}

		// JumpRowEdge: G -> last row, gg -> first row, preserving active column.
		if !tbl.JumpRowEdge(true, false) {
			t.Fatal("JumpRowEdge(true, false) returned false")
		}

		if got := tbl.SelectedRows(); !slices.Equal(got, []int{totalRows - 1}) {
			t.Errorf("JumpRowEdge end: rows=%v, want [%d]", got, totalRows-1)
		}

		if !tbl.JumpRowEdge(false, false) {
			t.Fatal("JumpRowEdge(false, false) returned false")
		}

		if got := tbl.SelectedRows(); !slices.Equal(got, []int{0}) {
			t.Errorf("JumpRowEdge start: rows=%v, want [0]", got)
		}

		// JumpRow clamps to [0, totalRows-1] and preserves active column ("c").
		if !tbl.JumpRow(12, false) {
			t.Fatal("JumpRow(12, false) returned false")
		}

		if got := tbl.SelectedRows(); !slices.Equal(got, []int{12}) {
			t.Errorf("JumpRow(12): rows=%v, want [12]", got)
		}

		if got := tbl.SelectedColumns(); !slices.Equal(got, []string{"c"}) {
			t.Errorf("JumpRow(12): cols=%v, want [c]", got)
		}

		if !tbl.JumpRow(15, true) {
			t.Fatal("JumpRow(15, true) returned false")
		}

		if row, ok := tbl.FirstSelectedRow(); !ok || row != 12 {
			t.Errorf("FirstSelectedRow after JumpRow(15, true) = (%d, %v), want (12, true)", row, ok)
		}

		if got := tbl.SelectedRows(); !slices.Equal(got, []int{12, 13, 14, 15}) {
			t.Errorf("JumpRow(15, true): rows=%v, want [12 13 14 15]", got)
		}

		tbl.JumpRow(totalRows+50, false)
		if got := tbl.SelectedRows(); !slices.Equal(got, []int{totalRows - 1}) {
			t.Errorf("JumpRow(overflow): rows=%v, want [%d]", got, totalRows-1)
		}

		tbl.JumpRow(-5, false)
		if got := tbl.SelectedRows(); !slices.Equal(got, []int{0}) {
			t.Errorf("JumpRow(-5): rows=%v, want [0]", got)
		}

		// Hiding the focused column never leaves SelectedColumns() empty on JumpRow / JumpRowEdge.
		setColHidden := func(id string, hidden bool) {
			col := objc.Msg(tbl.View, "tableColumnWithIdentifier:", objc.String(id))
			objc.Msg(col, "setHidden:", hidden)
		}

		tbl.SelectCells(2, "b", 2, "b")
		setColHidden("b", true)

		if !tbl.JumpRow(5, false) {
			t.Fatal("JumpRow after hiding focused col returned false")
		}

		if got := tbl.SelectedRows(); !slices.Equal(got, []int{5}) {
			t.Errorf("JumpRow after hiding col b: rows=%v, want [5]", got)
		}

		if got := tbl.SelectedColumns(); !slices.Equal(got, []string{"a"}) {
			t.Errorf("JumpRow after hiding col b: cols=%v, want [a]", got)
		}

		setColHidden("a", true)

		if !tbl.JumpRowEdge(true, false) {
			t.Fatal("JumpRowEdge after hiding col a returned false")
		}

		if got := tbl.SelectedColumns(); !slices.Equal(got, []string{"c"}) {
			t.Errorf("JumpRowEdge after hiding col a: cols=%v, want [c]", got)
		}

		setColHidden("c", true)

		if !tbl.JumpRow(2, false) {
			t.Fatal("JumpRow with all data cols hidden returned false")
		}

		if got := tbl.SelectedColumns(); got != nil {
			t.Errorf("JumpRow with all data cols hidden: cols=%v, want nil (whole rows)", got)
		}

		setColHidden("a", false)
		setColHidden("b", false)
		setColHidden("c", false)

		// PageMove down moves past row 0.
		tbl.JumpRow(0, false)
		if !tbl.PageMove(1, false) {
			t.Fatal("PageMove(1, false) returned false")
		}

		if rows := tbl.SelectedRows(); len(rows) != 1 || rows[0] <= 0 {
			t.Errorf("after PageMove(1): rows=%v, want single row > 0", rows)
		}

		// VisibleHeaderRects skips row header "#" (even when marked Sortable)
		// and unsortable column "b", emitting only sortable non-gutter columns.
		allHeaders := tbl.VisibleHeaderRects(win, 10)
		gotHeaderIDs := make([]string, len(allHeaders))
		for i, h := range allHeaders {
			gotHeaderIDs[i] = h.Col
		}

		if !slices.Equal(gotHeaderIDs, []string{"a", "c"}) {
			t.Errorf("VisibleHeaderRects cols = %v, want [a c]", gotHeaderIDs)
		}

		headers := tbl.VisibleHeaderRects(win, 1)
		if len(headers) > 1 {
			t.Errorf("VisibleHeaderRects(limit=1) returned %d items", len(headers))
		}

		visRows := tbl.VisibleRowRects(win, 3)
		if len(visRows) == 0 || len(visRows) > 3 {
			t.Errorf("VisibleRowRects(limit=3) returned %d items, want 1..3", len(visRows))
		}

		// DeselectAll clears FirstSelectedRow.
		tbl.DeselectAll()
		if row, ok := tbl.FirstSelectedRow(); ok {
			t.Errorf("FirstSelectedRow after DeselectAll = (%d, true), want (0, false)", row)
		}
	})
}

func TestOutlineVimNavigationAndVisibleItemRects(t *testing.T) {
	onMain(t, func() {
		objc.Msg(objc.Cls("NSApplication"), "sharedApplication")

		// Root -> [1 (group), 2 (folder -> [3, 4]), 5 (leaf)]
		src := &vimTestOutlineSrc{
			children: map[uint64][]uint64{
				0: {1, 2, 5},
				2: {3, 4},
			},
			cells: map[uint64]OutlineCell{
				1: {Title: "SECTION", Group: true},
				2: {Title: "Folder"},
				3: {Title: "Child A"},
				4: {Title: "Child B"},
				5: {Title: "Leaf"},
			},
		}

		out := NewOutline(src, OutlineOptions{SourceList: true})
		win := NewWindow("vim-outline-test", MakeRect(0, 0, 300, 240))
		defer objc.Msg(win, "close")

		AddFilling(objc.Msg(win, "contentView"), out.Scroll, 0)
		out.Reload(0)
		objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")

		// JumpEdge(false) skips group item 1 and lands on item 2.
		if !out.JumpEdge(false) || out.Selected() != 2 {
			t.Fatalf("JumpEdge(false): selected=%d, want 2", out.Selected())
		}

		// ExpandSelected expands item 2.
		if !out.ExpandSelected() || !out.IsExpanded(2) {
			t.Fatalf("ExpandSelected(2): expanded=%v, want true", out.IsExpanded(2))
		}

		// Calling ExpandSelected on already-expanded item 2 selects first child 3.
		if !out.ExpandSelected() || out.Selected() != 3 {
			t.Fatalf("ExpandSelected(2 again): selected=%d, want 3", out.Selected())
		}

		// StepRow(1) moves from 3 to 4.
		if !out.StepRow(1) || out.Selected() != 4 {
			t.Fatalf("StepRow(1): selected=%d, want 4", out.Selected())
		}

		// CollapseOrParent on leaf 4 selects parent 2.
		if !out.CollapseOrParent() || out.Selected() != 2 {
			t.Fatalf("CollapseOrParent(4): selected=%d, want 2", out.Selected())
		}

		// CollapseOrParent on expanded 2 collapses it.
		if !out.CollapseOrParent() || out.IsExpanded(2) {
			t.Fatalf("CollapseOrParent(2): expanded=%v, want false", out.IsExpanded(2))
		}

		// JumpEdge(true) selects leaf 5.
		if !out.JumpEdge(true) || out.Selected() != 5 {
			t.Fatalf("JumpEdge(true): selected=%d, want 5", out.Selected())
		}

		// JumpRow clamps to [0, rows-1] and skips group item 1 at row 0.
		if !out.JumpRow(0) || out.Selected() != 2 {
			t.Fatalf("JumpRow(0): selected=%d, want 2", out.Selected())
		}

		if !out.JumpRow(99) || out.Selected() != 5 {
			t.Fatalf("JumpRow(99): selected=%d, want 5", out.Selected())
		}

		if !out.JumpRow(-5) || out.Selected() != 2 {
			t.Fatalf("JumpRow(-5): selected=%d, want 2", out.Selected())
		}

		// PageMove up returns to item 2 (skipping group item 1).
		if !out.PageMove(-1) || out.Selected() != 2 {
			t.Fatalf("PageMove(-1): selected=%d, want 2", out.Selected())
		}

		// VisibleItemRects skips group item 1 and obeys limit.
		rects := out.VisibleItemRects(win, 1)
		if len(rects) != 1 || rects[0].Item == 1 {
			t.Errorf("VisibleItemRects(limit=1) = %+v, want 1 non-group item", rects)
		}
	})
}

func TestSegmentedVisibleSegmentRects(t *testing.T) {
	onMain(t, func() {
		objc.Msg(objc.Cls("NSApplication"), "sharedApplication")

		win := NewWindow("vim-segmented-test", MakeRect(0, 0, 400, 120))
		defer objc.Msg(win, "close")

		cv := objc.Msg(win, "contentView")
		autoSeg := NewSegmented([]string{"Name", "Index"}, func(int) {})
		objc.Msg(autoSeg.View, "setWidth:forSegment:", float64(0), int64(0))
		objc.Msg(autoSeg.View, "setWidth:forSegment:", float64(0), int64(1))
		UseAutoLayout(autoSeg.View)
		objc.Msg(cv, "addSubview:", autoSeg.View)

		explicitSeg := NewSegmented([]string{"A", "B"}, func(int) {})
		UseAutoLayout(explicitSeg.View)
		objc.Msg(cv, "addSubview:", explicitSeg.View)

		Activate(
			Equal(Anchor(autoSeg.View, "leadingAnchor"), Anchor(cv, "leadingAnchor"), 12),
			Equal(Anchor(autoSeg.View, "topAnchor"), Anchor(cv, "topAnchor"), 12),
			EqualConst(Anchor(autoSeg.View, "widthAnchor"), 160),
			Equal(Anchor(explicitSeg.View, "leadingAnchor"), Anchor(cv, "leadingAnchor"), 12),
			Equal(Anchor(explicitSeg.View, "topAnchor"), Anchor(cv, "topAnchor"), 56),
		)

		objc.Msg(cv, "layoutSubtreeIfNeeded")

		rects := autoSeg.VisibleSegmentRects(win)
		if len(rects) != 2 {
			t.Fatalf("auto VisibleSegmentRects len = %d, want 2", len(rects))
		}

		for i, r := range rects {
			if r.Size.Width <= 0 || r.Size.Height <= 0 {
				t.Errorf("auto segment %d rect = %+v, want non-zero size", i, r)
			}
		}

		if rects[0].Origin.X >= rects[1].Origin.X {
			t.Errorf("auto segment X order wrong: seg0=%+v seg1=%+v", rects[0], rects[1])
		}

		expRects := explicitSeg.VisibleSegmentRects(win)
		if len(expRects) != 2 || expRects[0].Size.Width <= 0 || expRects[1].Size.Width <= 0 || expRects[0].Origin.X >= expRects[1].Origin.X {
			t.Errorf("explicit VisibleSegmentRects = %+v, want 2 ordered non-zero rects", expRects)
		}

		SetHidden(autoSeg.View, true)
		hiddenRects := autoSeg.VisibleSegmentRects(win)
		if len(hiddenRects) != 2 || hiddenRects[0] != (Rect{}) || hiddenRects[1] != (Rect{}) {
			t.Errorf("hidden VisibleSegmentRects = %+v, want 2 zero rects", hiddenRects)
		}

		var nilSeg *Segmented
		if got := nilSeg.VisibleSegmentRects(win); got != nil {
			t.Errorf("nil Segmented.VisibleSegmentRects = %+v, want nil", got)
		}

		if got := explicitSeg.VisibleSegmentRects(objc.Nil); got != nil {
			t.Errorf("VisibleSegmentRects(nil win) = %+v, want nil", got)
		}
	})
}

func TestCanvasFocusable(t *testing.T) {
	onMain(t, func() {
		objc.Msg(objc.Cls("NSApplication"), "sharedApplication")

		win := NewWindow("vim-canvas-focus-test", MakeRect(0, 0, 320, 200))
		defer objc.Msg(win, "close")

		cv := objc.Msg(win, "contentView")
		focusable := NewCanvas(plainCanvas{})
		plain := NewCanvas(plainCanvas{})
		UseAutoLayout(focusable)
		UseAutoLayout(plain)
		objc.Msg(cv, "addSubview:", focusable)
		objc.Msg(cv, "addSubview:", plain)

		Activate(
			Equal(Anchor(focusable, "leadingAnchor"), Anchor(cv, "leadingAnchor"), 0),
			Equal(Anchor(focusable, "topAnchor"), Anchor(cv, "topAnchor"), 0),
			EqualConst(Anchor(focusable, "widthAnchor"), 150),
			EqualConst(Anchor(focusable, "heightAnchor"), 150),
			Equal(Anchor(plain, "leadingAnchor"), Anchor(cv, "leadingAnchor"), 160),
			Equal(Anchor(plain, "topAnchor"), Anchor(cv, "topAnchor"), 0),
			EqualConst(Anchor(plain, "widthAnchor"), 150),
			EqualConst(Anchor(plain, "heightAnchor"), 150),
		)

		objc.Msg(cv, "layoutSubtreeIfNeeded")

		if objc.Send[bool](focusable, "acceptsFirstResponder") {
			t.Error("new canvas acceptsFirstResponder = true before SetCanvasFocusable")
		}

		if objc.Send[bool](plain, "acceptsFirstResponder") {
			t.Error("plain canvas acceptsFirstResponder = true")
		}

		SetCanvasFocusable(focusable, true)
		if !objc.Send[bool](focusable, "acceptsFirstResponder") {
			t.Error("focusable canvas acceptsFirstResponder = false after SetCanvasFocusable(true)")
		}

		if objc.Send[bool](plain, "acceptsFirstResponder") {
			t.Error("non-focusable canvas affected by SetCanvasFocusable on sibling")
		}

		const eventLeftMouseDown = uint64(1)
		sendCanvasEvent(focusable, eventLeftMouseDown, "mouseDown:", Point{X: 20, Y: 20})
		if fr := objc.Msg(win, "firstResponder"); fr != focusable {
			t.Errorf("firstResponder after mouseDown on focusable canvas = %#x, want %#x", fr, focusable)
		}

		objc.Msg(win, "makeFirstResponder:", win)
		sendCanvasEvent(plain, eventLeftMouseDown, "mouseDown:", Point{X: 20, Y: 20})
		if fr := objc.Msg(win, "firstResponder"); fr == plain {
			t.Error("non-focusable canvas became firstResponder on mouseDown")
		}

		SetCanvasFocusable(focusable, false)
		if objc.Send[bool](focusable, "acceptsFirstResponder") {
			t.Error("canvas acceptsFirstResponder = true after SetCanvasFocusable(false)")
		}

		if _, ok := canvasFocusable.Get(focusable); ok {
			t.Error("SetCanvasFocusable(false) did not remove registry entry")
		}
	})
}

func TestVimGeomHelpers(t *testing.T) {
	if _, ok := intersectRect(MakeRect(0, 0, 10, 10), MakeRect(20, 0, 10, 10)); ok {
		t.Error("disjoint rects intersected")
	}

	got, ok := intersectRect(MakeRect(5, 5, 20, 20), MakeRect(0, 0, 15, 10))
	if !ok || got != MakeRect(5, 5, 10, 5) {
		t.Errorf("intersectRect = (%+v, %v), want ({5,5,10,5}, true)", got, ok)
	}

	x, y := clampBadgeOrigin(Point{X: 395, Y: 295}, 30, 18, MakeRect(0, 0, 400, 300))
	if x != 369 || y != 281 {
		t.Errorf("clampBadgeOrigin = (%v, %v), want (369, 281)", x, y)
	}

	if got := runePrefixUTF16("asdf", 2); got != 2 {
		t.Errorf("runePrefixUTF16(ascii) = %d, want 2", got)
	}

	if got := clampDelta(10000, 20, 50); got != 50 {
		t.Errorf("clampDelta(10000, 20, 50) = %d, want 50", got)
	}

	if got := clampDelta(-10000, 20, 50); got != -50 {
		t.Errorf("clampDelta(-10000, 20, 50) = %d, want -50", got)
	}
}
