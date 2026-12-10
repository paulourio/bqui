//go:build darwin

package appkit

import (
	"fmt"
	"math/rand/v2"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/ebitengine/purego"

	"github.com/paulourio/bqui/internal/objc"
)

// methodCounter counts the calls of one Objective-C method by replacing its
// implementation with a Go callback that counts and forwards to the
// original. Install and Restore run on the main thread.
type methodCounter struct {
	key    string
	method uintptr
	orig   uintptr
	// kind, if set, counts only receivers of that class or a subclass.
	kind objc.ID
	n    int
	// classes counts the receivers by class name.
	classes map[string]int
}

var (
	// counterTramps holds one callback per counted method: purego callback
	// slots are never freed, so repeated tests reuse them.
	counterTramps = map[string]uintptr{}
	// activeCounters maps a counted method's key to its counter.
	activeCounters = map[string]*methodCounter{}
)

func runtimeFn(name string) uintptr {
	addr, err := objc.Symbol(objc.LibObjC, name)
	if err != nil {
		panic(err)
	}

	return addr
}

// countMethod starts counting the instance method sel of class cls (as the
// runtime resolves it, possibly inherited) for receivers of kind (any if
// Nil). It returns nil if the class does not respond to sel.
func countMethod(cls, sel string, kind objc.ID) *methodCounter {
	m, _, _ := purego.SyscallN(runtimeFn("class_getInstanceMethod"), uintptr(objc.Cls(cls)), uintptr(objc.Sel(sel)))
	if m == 0 {
		return nil
	}

	key := cls + " " + sel
	c := &methodCounter{key: key, method: m, kind: kind, classes: map[string]int{}}
	c.orig, _, _ = purego.SyscallN(runtimeFn("method_getImplementation"), m)

	tramp, ok := counterTramps[key]
	if !ok {
		// Forward up to two arguments: extra argument registers are
		// ignored by methods that take fewer.
		tramp = purego.NewCallback(func(self, cmd, a, b uintptr) uintptr {
			cur := activeCounters[key]
			if cur.kind == objc.Nil || objc.Send[bool](objc.ID(self), "isKindOfClass:", cur.kind) {
				cur.n++
				cur.classes[objc.GoString(objc.Msg(objc.Msg(objc.ID(self), "class"), "description"))]++
			}

			r, _, _ := purego.SyscallN(cur.orig, self, cmd, a, b)

			return r
		})
		counterTramps[key] = tramp
	}

	activeCounters[key] = c
	purego.SyscallN(runtimeFn("method_setImplementation"), m, tramp)

	return c
}

// restore puts the original implementation back.
func (c *methodCounter) restore() {
	if c != nil {
		purego.SyscallN(runtimeFn("method_setImplementation"), c.method, c.orig)
	}
}

func (c *methodCounter) count() int {
	if c == nil {
		return -1
	}

	return c.n
}

func (c *methodCounter) classNames() string {
	if c == nil {
		return "-"
	}

	names := make([]string, 0, len(c.classes))
	for n, k := range c.classes {
		names = append(names, n+"="+strconv.Itoa(k))
	}

	sort.Strings(names)

	return strings.Join(names, ",")
}

// scrollCounts is the AppKit work one scroll workload caused.
type scrollCounts struct {
	steps, cells int
	// loops counts key-view loops built for row views, textLayouts the
	// NSTextField layout passes and textDraws their updateLayer calls.
	loops, textLayouts, textDraws int
	loopReceivers                 string
}

func (s scrollCounts) String() string {
	per := func(n int) string {
		if n < 0 {
			return "n/a"
		}

		return fmt.Sprintf("%d (%.2f/step, %.3f/cell)", n, float64(n)/float64(s.steps), float64(n)/float64(max(s.cells, 1)))
	}

	return fmt.Sprintf("steps=%d cells=%d loops=%s textLayouts=%s textDraws=%s loopReceivers=[%s]",
		s.steps, s.cells, per(s.loops), per(s.textLayouts), per(s.textDraws), s.loopReceivers)
}

const (
	scrollCols  = 12
	scrollSteps = 40
	scrollRows  = 100_000
)

// scrollWorkload builds a 12-column table wider than its window, warms it
// up and returns the AppKit work counted while move scrolls it steps times.
// move(i) scrolls for step i; every step lays out and displays the window.
func scrollWorkload(steps int, move func(tbl *Table, i int)) scrollCounts {
	src := newWideSrc()
	tbl := NewTable(src, TableOptions{})
	win := NewWindow("grid-scroll", MakeRect(0, 0, 900, 500))

	defer objc.Msg(win, "close")

	AddFilling(objc.Msg(win, "contentView"), tbl.Scroll, 0)

	cols := make([]TableColumn, 0, scrollCols)
	for _, id := range src.ids {
		cols = append(cols, TableColumn{ID: id, Title: id, Width: 110})
	}

	tbl.SetColumns(cols)
	tbl.Reload()
	objc.Msg(win, "orderFront:", objc.Nil)

	settle := func() {
		objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")
		objc.Msg(win, "displayIfNeeded")
	}

	// Warm up: fill the reuse queues and every lazy cache.
	for i := range 10 {
		objc.Msg(tbl.View, "scrollRowToVisible:", int64((i+1)*4999))
		settle()
	}

	objc.Msg(tbl.View, "scrollRowToVisible:", int64(0))
	settle()

	loops := countMethod("NSView", "_setDefaultKeyViewLoop", objc.Cls("NSTableRowView"))
	defer loops.restore()

	layouts := countMethod("NSTextField", "layout", objc.Cls("NSTextField"))
	defer layouts.restore()

	draws := countMethod("NSTextField", "updateLayer", objc.Cls("NSTextField"))
	defer draws.restore()

	calls0 := src.calls

	for i := range steps {
		move(tbl, i)
		settle()
	}

	return scrollCounts{
		steps: steps, cells: src.calls - calls0,
		loops: loops.count(), textLayouts: layouts.count(), textDraws: draws.count(),
		loopReceivers: loops.classNames(),
	}
}

// wideSrc serves scrollCols columns of distinct short texts.
type wideSrc struct {
	ids   []string
	calls int
}

func newWideSrc() *wideSrc {
	s := &wideSrc{}
	for c := range scrollCols {
		s.ids = append(s.ids, "c"+strconv.Itoa(c))
	}

	return s
}

func (*wideSrc) NumberOfRows() int { return scrollRows }

func (s *wideSrc) CellText(row int, column string) CellText {
	s.calls++

	if column == "c0" {
		return CellText{Text: strconv.Itoa(row + 1), Secondary: true, Right: true}
	}

	return CellText{Text: column + " row " + strconv.Itoa(row)}
}

func (*wideSrc) RowSeparator(row int) bool { return row%3 == 2 }

// scrollMoves are the scroll workloads: sequential pages and random far
// jumps. There is no horizontal one: the table prepares every column of
// the rows it shows (even 100 columns, ten window widths), so horizontal
// scrolling prepares no cells or rows.
var scrollMoves = []struct {
	name  string
	steps int
	move  func(tbl *Table, i int)
}{
	{"seq", scrollSteps, func(tbl *Table, i int) {
		objc.Msg(tbl.View, "scrollRowToVisible:", int64((i+1)*37))
	}},
	{"random", scrollSteps, func() func(tbl *Table, i int) {
		var rng *rand.Rand

		return func(tbl *Table, i int) {
			if i == 0 {
				rng = rand.New(rand.NewPCG(1, 2))
			}

			objc.Msg(tbl.View, "scrollRowToVisible:", int64(rng.IntN(scrollRows)))
		}
	}()},
}

// TestGridScrollCounts counts the AppKit work per grid scroll step: the
// key-view loops AppKit builds for prepared row views and the NSTextField
// layout and drawing passes. It prints the counts (vm-test runs without -v).
//
// Grid rows must build no key-view loops. A control table with stock
// NSTableRowView rows, run alongside on the same workload, must still
// build them (so the counter works) and prepare the same cells. Skipping
// the loop moves the row layout, it neither drops nor adds one: every
// prepared cell gets new text, so the grid must lay out at least one text
// field per prepared cell, and no more often than the control.
func TestGridScrollCounts(t *testing.T) {
	onMain(t, func() {
		// The override is inert if AppKit renames the private method:
		// revisit gridRowViewClass then.
		if !objc.Send[bool](objc.Cls("NSTableRowView"), "instancesRespondToSelector:", objc.Sel("_setDefaultKeyViewLoop")) {
			t.Error("NSTableRowView no longer implements _setDefaultKeyViewLoop; gridRowViewClass overrides nothing")
		}

		// The swap reaches only plain tables' rows (Table.rowViewClass), so
		// scrollWorkload's source must stay a plain TableSource.
		control := func(steps int, move func(tbl *Table, i int)) scrollCounts {
			prod := gridRowClass
			defer func() { gridRowClass = prod }()

			gridRowClass = func() objc.ID { return objc.Cls("NSTableRowView") }

			return scrollWorkload(steps, move)
		}

		for _, w := range scrollMoves {
			got := scrollWorkload(w.steps, w.move)
			ctl := control(w.steps, w.move)

			fmt.Fprintf(os.Stderr, "gridscroll: %s grid    %s\n", w.name, got)
			fmt.Fprintf(os.Stderr, "gridscroll: %s control %s\n", w.name, ctl)

			if got.cells == 0 {
				// Errorf, not Fatal: Goexit on the main thread hangs the suite.
				t.Errorf("%s: scrolling prepared no cells", w.name)
			}

			if got.loops != 0 {
				t.Errorf("%s: grid rows built %d key-view loops, want 0", w.name, got.loops)
			}

			if ctl.loops <= 0 {
				t.Errorf("%s: control shows no key-view loops (%d); the counter no longer sees them", w.name, ctl.loops)
			}

			if got.cells != ctl.cells {
				t.Errorf("%s: grid prepared %d cells, control %d", w.name, got.cells, ctl.cells)
			}

			if got.textLayouts < got.cells {
				t.Errorf("%s: grid laid out %d text fields for %d prepared cells", w.name, got.textLayouts, got.cells)
			}

			if got.textLayouts > ctl.textLayouts {
				t.Errorf("%s: grid laid out %d text fields, control %d", w.name, got.textLayouts, ctl.textLayouts)
			}
		}
	})
}

// TestGridKeyboardLoopAroundTable checks that Tab moves from the grid to
// the next key view of the window and Shift-Tab to the previous one.
func TestGridKeyboardLoopAroundTable(t *testing.T) {
	onMain(t, func() {
		win := NewWindow("grid-keyloop", MakeRect(0, 0, 700, 400))
		defer objc.Msg(win, "close")

		content := objc.Msg(win, "contentView")
		// The loop runs top to bottom: a field above the grid, the grid and
		// a field below it (the content view is not flipped).
		field := func(y float64) objc.ID {
			f := objc.Msg(objc.Msg(objc.Cls("NSTextField"), "alloc"), "initWithFrame:", MakeRect(10, y, 80, 22))
			objc.Msg(content, "addSubview:", f)
			objc.Release(f)

			return f
		}

		before := field(370)
		tbl := NewTable(newWideSrc(), TableOptions{})
		objc.Msg(tbl.Scroll, "setFrame:", MakeRect(10, 40, 600, 320))
		objc.Msg(content, "addSubview:", tbl.Scroll)
		tbl.SetColumns([]TableColumn{{ID: "c0", Width: 100}, {ID: "c1", Width: 200}})
		tbl.Reload()

		after := field(10)

		objc.Msg(win, "makeKeyAndOrderFront:", objc.Nil)
		objc.Msg(content, "layoutSubtreeIfNeeded")
		objc.Msg(win, "displayIfNeeded")
		objc.Msg(win, "recalculateKeyViewLoop")

		// An editing text field's first responder is its field editor.
		owner := func() objc.ID {
			r := objc.Msg(win, "firstResponder")
			if objc.Send[bool](r, "isKindOfClass:", objc.Cls("NSText")) {
				return objc.Msg(r, "delegate")
			}

			return r
		}

		for _, step := range []struct {
			sel  string
			want objc.ID
			name string
		}{
			{"selectNextKeyView:", after, "Tab"},
			{"selectPreviousKeyView:", before, "Shift-Tab"},
		} {
			objc.Msg(win, "makeFirstResponder:", tbl.View)
			objc.Msg(win, step.sel, objc.Nil)

			if got := owner(); got != step.want {
				t.Errorf("%s from the grid: first responder %s (field before %#x, after %#x, cell field %v), want %#x",
					step.name, objc.GoString(objc.Msg(got, "description")), before, after,
					objc.Send[bool](objc.Msg(got, "superview"), "isKindOfClass:", objc.Cls("NSTableCellView")), step.want)
			}
		}
	})
}

// axTexts returns the accessibility values of the static texts under e.
func axTexts(e objc.ID) []string {
	var out []string

	if objc.GoString(objc.Msg(e, "accessibilityRole")) == "AXStaticText" {
		out = append(out, objc.GoString(objc.Msg(e, "accessibilityValue")))
	}

	for _, c := range objc.ArrayItems(objc.Msg(e, "accessibilityChildren")) {
		out = append(out, axTexts(c)...)
	}

	return out
}

// TestGridRowsAccessibility checks that every visible grid row exposes its
// cells' texts as static texts, in column order, after scrolling.
func TestGridRowsAccessibility(t *testing.T) {
	onMain(t, func() {
		src := newWideSrc()
		tbl := NewTable(src, TableOptions{})
		win := NewWindow("grid-ax", MakeRect(0, 0, 900, 500))

		defer objc.Msg(win, "close")

		AddFilling(objc.Msg(win, "contentView"), tbl.Scroll, 0)
		tbl.SetColumns([]TableColumn{{ID: "c0", Width: 80}, {ID: "c1", Width: 200}, {ID: "c2", Width: 200}})
		tbl.Reload()
		objc.Msg(win, "orderFront:", objc.Nil)

		checked := 0

		for _, top := range []int64{0, 5000, 77_777} {
			objc.Msg(tbl.View, "scrollRowToVisible:", top)
			objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")
			objc.Msg(win, "displayIfNeeded")

			rows := objc.Send[nsRange](tbl.View, "rowsInRect:", objc.Send[Rect](objc.Msg(tbl.Scroll, "contentView"), "bounds"))
			for row := int(rows.Location); row < int(rows.Location+rows.Length); row++ {
				rv := objc.Msg(tbl.View, "rowViewAtRow:makeIfNecessary:", int64(row), false)
				if rv == objc.Nil {
					continue
				}

				want := []string{src.CellText(row, "c0").Text, src.CellText(row, "c1").Text, src.CellText(row, "c2").Text}
				if got := axTexts(rv); strings.Join(got, "|") != strings.Join(want, "|") {
					t.Errorf("row %d: accessibility texts %q, want %q", row, got, want)
				}

				checked++
			}
		}

		if checked == 0 {
			t.Error("no visible rows checked")
		}
	})
}
