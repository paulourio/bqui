//go:build darwin

package appkit

import (
	"slices"
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// P1-12 (S6-1): Non-nullable Foundation/AppKit selectors called with raw
// objc.String(...) (which returns Nil on invalid UTF-8) or empty fileURL("")
// crash with uncaught NSInvalidArgumentException.
func TestInvalidUTF8NonNullableSelectors(t *testing.T) {
	onMain(t, func() {
		bad := "col\xffname"

		// 1. measureStringWithFont: [[NSAttributedString alloc] initWithString:nil attributes:...]
		sz := measureStringWithFont(bad, objc.Nil)
		if sz.Width <= 0 {
			t.Errorf("measureStringWithFont(%q) width = %v, want > 0", bad, sz.Width)
		}

		// 2. Outline body span attributes: valid Text with invalid-UTF8 ToolTip/Link
		// passes value=Nil into [NSMutableAttributedString addAttribute:value:range:].
		attr, _, _ := bodyAttributed([]Span{{
			Text:    "READ $1",
			ToolTip: "bad\xfftip",
			Link:    "var:\xff1",
		}}, uiSystemFont(), 0)
		if attr == objc.Nil {
			t.Fatal("bodyAttributed returned Nil")
		}

		// 3. fileURL(bad) -> +[NSURL fileURLWithPath:nsString(bad)], and fileURL("")
		// or embedded-NUL paths return Nil without crashing OpenFileWith or RevealInFinder.
		if u := fileURL(bad); u == objc.Nil {
			t.Errorf("fileURL(%q) returned Nil", bad)
		}
		if u := fileURL(""); u != objc.Nil {
			t.Errorf("fileURL(\"\") = %#x, want Nil", u)
		}
		if u := fileURL("\x00foo"); u != objc.Nil {
			t.Errorf("fileURL(\"\\x00foo\") = %#x, want Nil", u)
		}
		if _, _, ok := OpenFileWith("", ""); ok {
			t.Error("OpenFileWith(\"\", \"\") = true, want false")
		}
		RevealInFinder("")

		// 4. Table column header title: [NSCell setStringValue:nsString(bad)].
		tbl := NewTable(emptyTableSource{}, TableOptions{})
		tbl.SetColumns([]TableColumn{{ID: "c0", Title: bad, Width: 100}})

		// 5. TabBar.restyle: [[NSAttributedString alloc] initWithString:nsString(bad) attributes:...].
		tb := NewTabBar([]string{bad}, func(int) {})
		_ = tb

		// 6. Controls, windows, and toolbars with invalid UTF-8 strings.
		_ = Button(bad, func() {})
		_ = Checkbox(bad, false, nil)
		_ = Radio(bad, false, nil)

		win := NewWindow(bad, MakeRect(0, 0, 200, 120))
		defer objc.Msg(win, "close")
		SetToolbar(win, bad, []*ToolbarItem{{ID: bad, Kind: ToolbarButton, Label: bad, ToolTip: bad}})

		plain := NewPlainWindow(bad, MakeRect(0, 0, 200, 120))
		defer objc.Msg(plain, "close")
	})
}

type emptyTableSource struct{}

func (emptyTableSource) NumberOfRows() int             { return 0 }
func (emptyTableSource) CellText(int, string) CellText { return CellText{} }
func (emptyTableSource) RowSeparator(int) bool         { return false }

type bodyRedrawProofSrc struct {
	link string
	tip  string
	bold bool
}

func (*bodyRedrawProofSrc) Children(parent uint64) []uint64 {
	if parent != 0 {
		return nil
	}
	return []uint64{1}
}

func (*bodyRedrawProofSrc) Expandable(uint64) bool { return false }

func (*bodyRedrawProofSrc) Cell(uint64) OutlineCell { return OutlineCell{Title: "step"} }

func (s *bodyRedrawProofSrc) CellText(_ uint64, col string) CellText {
	if col == "body" {
		return CellText{
			Body: true,
			Spans: []Span{{
				Text:    "READ $1",
				Link:    s.link,
				ToolTip: s.tip,
			}},
		}
	}
	return CellText{
		Spans: []Span{{
			Text: "plain",
			Bold: s.bold,
		}},
	}
}

// P2-48 (S6-5): Outline.RedrawVisible() updates Span.Link and Span.ToolTip
// on Body:true cells (when text & colors stay equal) and honors Span.Bold toggles
// on non-body text cells.
func TestOutlineRedrawDropsBodyLinksTooltipsAndTextBold(t *testing.T) {
	src := &bodyRedrawProofSrc{link: "var:1", tip: "stage 1", bold: false}

	var (
		o   *Outline
		win objc.ID
	)

	onMain(t, func() {
		o = NewOutline(src, OutlineOptions{
			Columns: []Column{
				{ID: "name", Title: "Name", Width: 80},
				{ID: "body", Title: "Body", Width: 180},
				{ID: "span", Title: "Span", Width: 100},
			},
			AutomaticRowHeights: true,
		})
		win = NewWindow("s6-5", MakeRect(100, 100, 420, 240))
		AddFilling(objc.Msg(win, "contentView"), o.Scroll, 0)
		objc.Msg(win, "orderFront:", objc.Nil)
		o.Reload(0)
		objc.Msg(win, "layoutIfNeeded")
	})
	t.Cleanup(func() { onMain(t, func() { objc.Msg(win, "close") }) })

	onMain(t, func() {
		src.link = "var:99"
		src.tip = "stage 99"
		src.bold = true
		o.RedrawVisible()

		bodyCell := objc.Msg(o.View, "viewAtColumn:row:makeIfNecessary:", int64(1), int64(0), false)
		bc := o.bodies[bodyCell]
		if bc == nil || bc.tv == objc.Nil {
			t.Fatalf("missing bodyCell entry for cell %#x", bodyCell)
		}
		bodyAttr := objc.Msg(bc.tv, "textStorage")
		gotLink := objc.GoString(objc.Msg(bodyAttr, "attribute:atIndex:effectiveRange:", linkKey(), uint64(0), objc.Nil))
		gotTip := objc.GoString(objc.Msg(bodyAttr, "attribute:atIndex:effectiveRange:", toolTipKey(), uint64(0), objc.Nil))
		if gotLink != "var:99" || gotTip != "stage 99" {
			t.Errorf("after RedrawVisible on Body cell: link=%q tip=%q, want link=\"var:99\" tip=\"stage 99\"", gotLink, gotTip)
		}

		spanCell := objc.Msg(o.View, "viewAtColumn:row:makeIfNecessary:", int64(2), int64(0), false)
		spanTF := objc.Msg(spanCell, "textField")
		spanAttr := objc.Msg(spanTF, "attributedStringValue")
		fontKey, _ := attributeKeys()
		font := objc.Msg(spanAttr, "attribute:atIndex:effectiveRange:", fontKey, uint64(0), uintptr(0))
		traits := objc.Send[uint64](objc.Msg(objc.Cls("NSFontManager"), "sharedFontManager"), "traitsOfFont:", font)
		if traits&boldFontMask == 0 {
			t.Errorf("after RedrawVisible with Bold=true: cell font traits=%#x missing boldFontMask", traits)
		}
	})
}

// P2-49 (S6-6): SetUIFontSize clears boldFonts/spanAttrs when releasing
// textViewFont, and redrawnImage binds its draw target and src to the returned
// NSImage's rep so freeing the image releases the BQUIActionTarget.
func TestBoldFontsDanglingKeySetUIFontSizeAndRedrawnImageLeak(t *testing.T) {
	onMain(t, func() {
		origSize := UIFontSize()
		defer SetUIFontSize(origSize)

		SetUIFontSize(13)
		oldMono := monoTextFont()
		_ = boldFont(oldMono)

		SetUIFontSize(15)
		if _, stale := boldFonts[oldMono]; stale {
			t.Errorf("boldFonts still holds freed unretained NSFont key %#x after SetUIFontSize", oldMono)
		}

		src := SymbolImage("star", "")
		beforeTargets := objc.TargetCount()
		objc.WithPool(func() {
			img := objc.Retain(redrawnImage(src, "tip", false))
			objc.Release(img)
		})
		if afterTargets := objc.TargetCount(); afterTargets != beforeTargets {
			t.Errorf("redrawnImage leaked %d BQUIActionTarget(s): before=%d after=%d", afterTargets-beforeTargets, beforeTargets, afterTargets)
		}
	})
}

// P2-51 (S6-8): TextView.ScrollToRange rejects r.End < r.Start and clamps r to
// [textStorage length] after cleanSpanText NUL/UTF-8 truncation.
func TestTextViewScrollToRangeOutOfBoundsAndUnderflow(t *testing.T) {
	onMain(t, func() {
		tv := NewTextView()
		win := NewWindow("s6-7", MakeRect(100, 100, 300, 200))
		defer objc.Msg(win, "close")
		AddFilling(objc.Msg(win, "contentView"), tv.Scroll, 0)
		objc.Msg(win, "orderFront:", objc.Nil)
		objc.Msg(win, "layoutIfNeeded")

		// cleanSpanText truncates at '\x00', so textStorage length is 3 ("abc"),
		// while raw SQL UTF-16 offsets past the NUL can be [10, 20] or inverted [5, 2].
		tv.SetSpans([]Span{{Text: "abc\x00defghijklmnopqrstuvwxyz"}})
		tv.ScrollToRange(Range16{Start: -1, End: 2})
		tv.ScrollToRange(Range16{Start: 5, End: 2})
		tv.ScrollToRange(Range16{Start: 10, End: 20})
	})
}

// P2-52 (S6-9): MenuPopUp binds each NSMenu (and submenu) in popUpMenus so
// two or more SetPopUpMenu updates while the user holds the pop-up open do not
// drop the clicked item's Run.
func TestPopUpMenuReplacedTwiceWhileOpenDropsSelection(t *testing.T) {
	onMain(t, func() {
		var ran []string
		items := func(prefix string) []MenuItem {
			return []MenuItem{{Title: prefix + "a", Run: func() { ran = append(ran, prefix+"a") }}}
		}

		p := objc.Retain(MenuPopUp(false))
		defer objc.Release(p)

		SetPopUpMenu(p, items("v1-"), 0)
		open := objc.Retain(objc.Msg(p, "menu")) // AppKit retains the tracked menu while open
		defer objc.Release(open)

		SetPopUpMenu(p, items("v2-"), 0)
		SetPopUpMenu(p, items("v3-"), 0)

		objc.Msg(open, "performActionForItemAtIndex:", int64(0))
		if !slices.Equal(ran, []string{"v1-a"}) {
			t.Fatalf("clicked item on still-open menu dropped after 2 refills: ran=%v, want [v1-a]", ran)
		}
	})
}

// P3-21 (S6-12): RegistryStats() reports every appkit registry, including
// textFieldEntries, appDelegates, popUpMenus, and tintBoxes.
func TestRegistryStatsIncludesAllRegistries(t *testing.T) {
	stats := RegistryStats()
	names := make([]string, 0, len(stats))
	for _, st := range stats {
		names = append(names, st.Name)
	}
	for _, want := range []string{"textFieldEntries", "appDelegates", "popUpMenus", "tintBoxes"} {
		if !slices.Contains(names, want) {
			t.Errorf("RegistryStats() missing %q (got %v)", want, names)
		}
	}
}

// P3-21 (S6-12): TabBar.MouseDown handles zero/negative segment width and
// empty buttons without architecture-divergent division by zero, and click
// guards nil onChange.
func TestTabBarMouseDownEdgeCases(t *testing.T) {
	onMain(t, func() {
		var picked int
		tb := NewTabBar([]string{"One", "Two"}, func(i int) { picked = i })
		// Width == 4 == 2*tabInset -> w == 0 -> right-side click picks last tab on both arm64 and amd64.
		objc.Msg(tb.View, "setFrameSize:", Size{Width: 4, Height: 26})
		tb.MouseDown(Point{X: 3.5, Y: 13})
		if picked != 1 {
			t.Errorf("right-side click at Width=4pt picked tab %d, want 1", picked)
		}
		tb.MouseDown(Point{X: 0.5, Y: 13})
		if picked != 0 {
			t.Errorf("left-side click at Width=4pt picked tab %d, want 0", picked)
		}

		empty := NewTabBar(nil, nil)
		objc.Msg(empty.View, "setFrameSize:", Size{Width: 100, Height: 26})
		empty.MouseDown(Point{X: 10, Y: 13})

		nilChange := NewTabBar([]string{"One", "Two"}, nil)
		objc.Msg(nilChange.View, "setFrameSize:", Size{Width: 100, Height: 26})
		nilChange.MouseDown(Point{X: 80, Y: 13})
	})
}

// P3-20 (S6-11): RenderImage guards nil CGContext (cg == 0) and restores
// NSGraphicsContext state via defer when draw panics.
func TestRenderImageZeroCGContextAndPanicRestore(t *testing.T) {
	onMain(t, func() {
		ctxClass := objc.Cls("NSGraphicsContext")
		if got := flippedGraphicsContext(ctxClass, objc.Nil); got != objc.Nil {
			t.Errorf("flippedGraphicsContext(nil) = %#x, want Nil", got)
		}

		plainRep := objc.New("NSImageRep")
		defer objc.Release(plainRep)
		if img := renderWithRep(Size{Width: 16, Height: 16}, plainRep, func() {
			t.Fatal("draw ran despite nil CGContext")
		}); img != objc.Nil {
			objc.Release(img)
			t.Errorf("renderWithRep(NSImageRep) = %#x, want Nil", img)
		}

		before := objc.Msg(ctxClass, "currentContext")
		func() {
			defer func() {
				if r := recover(); r == nil {
					t.Error("expected panic from draw")
				}
			}()
			img := RenderImage(Size{Width: 16, Height: 16}, 1, func() {
				panic("draw boom")
			})
			if img != objc.Nil {
				objc.Release(img)
			}
		}()

		if after := objc.Msg(ctxClass, "currentContext"); after != before {
			t.Errorf("NSGraphicsContext.currentContext after panicking RenderImage = %#x, want %#x", after, before)
		}
	})
}

// P2-50 (S6-7, appkit half): SearchNavigation binds delegate via objc.Own,
// returns an idempotent sync.Once unbind using objc.Disown, and cleans up
// even when the field deallocates without unbind being called.
func TestSearchNavigationOwnDisownAndIdempotentUnbind(t *testing.T) {
	onMain(t, func() {
		before := searchKeyHandlers.Len()

		var unbind func()
		objc.WithPool(func() {
			field := objc.Retain(NewSearchField("find", nil))
			unbind = SearchNavigation(field, func(string) bool { return true })
			if objc.Msg(field, "delegate") == objc.Nil {
				t.Fatal("SearchNavigation did not install delegate")
			}

			unbind()
			unbind()
			if objc.Msg(field, "delegate") != objc.Nil {
				t.Error("delegate still set after unbind")
			}
			objc.Release(field)
		})

		if got := searchKeyHandlers.Len(); got != before {
			t.Errorf("searchKeyHandlers len after unbind = %d, want %d", got, before)
		}

		// Calling unbind after field has already been deallocated must be a safe no-op.
		objc.WithPool(func() {
			field := objc.Retain(NewSearchField("find2", nil))
			unbind = SearchNavigation(field, func(string) bool { return false })
			objc.Release(field)
		})
		unbind()

		if got := searchKeyHandlers.Len(); got != before {
			t.Errorf("searchKeyHandlers len after field dealloc = %d, want %d", got, before)
		}
	})
}
