//go:build darwin

package ui

import (
	"context"
	"errors"
	"strings"
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
)

// summaryDDL creates a table without rows: its summary stands where the
// grid would be. A CTAS shows its created rows under a summary line
// instead (TestResultsCTASRowsUnderSummary).
const (
	summaryDDL  = "CREATE OR REPLACE TABLE `bqui-demo.analytics.orders_2026` (x INT64)"
	summaryCTAS = "CREATE OR REPLACE TABLE `bqui-demo.analytics.orders_2026` AS SELECT order_id FROM orders LIMIT 5"
)

// A CREATE TABLE shows its summary where the grid was; the next SELECT
// shows its grid again.
func TestResultsSummaryReplacesGrid(t *testing.T) {
	s := newReleaseShell(t)
	runToEnd(t, s, summaryDDL)

	onMain(t, func() {
		sum := s.Results.Summary()
		if !sum.Visible || sum.Line != "Created table" || sum.Object != "bqui-demo.analytics.orders_2026" {
			t.Errorf("summary = %+v", sum)
		}

		if !viewHidden(s.Results.Table.Scroll) {
			t.Error("the grid shows for a CREATE TABLE")
		}

		if st := s.Results.StatusText(); !strings.HasPrefix(st, "✓ CREATE TABLE ·") {
			t.Errorf("status = %q", st)
		}

		if items := s.Results.MenuItems(0, ""); items != nil {
			t.Errorf("results menu = %+v", items)
		}

		if note := appkit.StringValue(s.JSON.note); note != jsonStatement {
			t.Errorf("JSON note = %q", note)
		}
	})

	runToEnd(t, s, "SELECT order_id FROM orders LIMIT 2")

	onMain(t, func() {
		if sum := s.Results.Summary(); sum.Visible {
			t.Errorf("summary still shown: %+v", sum)
		}

		if viewHidden(s.Results.Table.Scroll) {
			t.Error("the grid is hidden after a SELECT")
		}

		if note := appkit.StringValue(s.JSON.note); note != jsonBeforeRun {
			t.Errorf("JSON note = %q", note)
		}
	})
}

// An app error over a summary hides it; clearing the error shows it again.
func TestResultsSummaryUnderProblem(t *testing.T) {
	s := newReleaseShell(t)
	runToEnd(t, s, summaryDDL)

	onMain(t, func() {
		s.Results.ShowProblem(app.Problem{Title: "Something went wrong"})

		if sum := s.Results.Summary(); sum.Visible {
			t.Errorf("summary shown under an app error: %+v", sum)
		}

		s.Results.ClearProblem()

		if sum := s.Results.Summary(); !sum.Visible {
			t.Errorf("summary hidden after the error cleared: %+v", sum)
		}

		s.Results.Reset()

		if sum := s.Results.Summary(); sum.Visible {
			t.Errorf("summary shown after Reset: %+v", sum)
		}
	})
}

// The summary keeps no reference to a released run.
func TestResultsSummaryReleasesRun(t *testing.T) {
	s := newReleaseShell(t)
	ctas := runToEnd(t, s, summaryCTAS)
	runToEnd(t, s, "SELECT order_id FROM orders LIMIT 2")

	if live := stillLive(t, ctas); len(live) > 0 {
		t.Error("the CTAS run is still reachable after the next run")
	}
}

// A CREATE TABLE offers both buttons; Preview opens the table on the
// inspector's Preview tab and keeps the summary; Show in Explorer selects the table,
// which the explorer's dataset listing did not have before. DROP offers
// none, nor does a pane whose host wires no actions.
func TestResultsSummaryButtons(t *testing.T) {
	s := newReleaseShell(t)
	ctas := runToEnd(t, s, summaryDDL)

	onMain(t, func() {
		if sum := s.Results.Summary(); !sum.Preview || !sum.Reveal {
			t.Fatalf("CTAS summary = %+v, want both buttons", sum)
		}

		bare := newResultsPane(s.main)
		keepView(bare.View)
		bare.ShowShared(ctas.run.Value(), nil)

		if sum := bare.Summary(); !sum.Visible || sum.Preview || sum.Reveal {
			t.Errorf("unwired pane summary = %+v, want no buttons", sum)
		}

		bare.Detach()

		if !s.Results.ClickSummary(summaryPreviewTitle) {
			t.Fatal("Preview not clickable")
		}
	})

	waitMain(t, "the inspector's preview", func() bool {
		cur := s.Inspector.Current()
		return cur.Name == "orders_2026" && s.Inspector.Segment() == segPreview && s.Inspector.PreviewPane().Current() != nil
	})

	onMain(t, func() {
		if sum := s.Results.Summary(); !sum.Visible {
			t.Errorf("summary hidden after Preview: %+v", sum)
		}

		if !s.Results.ClickSummary(summaryRevealTitle) {
			t.Fatal("Show in Explorer not clickable")
		}
	})

	waitMain(t, "the explorer's selection", func() bool {
		info, ok := s.Explorer.Model.Info(s.Explorer.Outline.Selected())
		return ok && info.Dataset == "analytics" && info.Name == "orders_2026"
	})

	runToEnd(t, s, "DROP TABLE `bqui-demo.analytics.orders_2026`")

	onMain(t, func() {
		if sum := s.Results.Summary(); !sum.Visible || sum.Line != "Dropped table" || sum.Preview || sum.Reveal {
			t.Errorf("DROP summary = %+v", sum)
		}

		if s.Results.ClickSummary(summaryPreviewTitle) {
			t.Error("Preview clickable after DROP")
		}
	})
}

// A CTAS shows its summary with Load Rows, and JSON says its rows are not
// loaded. Load Rows shows the rows of the table it created under the
// summary as one line, whose Preview button still works; JSON shows the
// rows too.
func TestResultsCTASLoadRows(t *testing.T) {
	s := newReleaseShell(t)
	runToEnd(t, s, summaryCTAS)

	onMain(t, func() {
		big := s.Results.Summary()
		if !big.Visible || !big.Load || big.Line != "Created table" || !big.Preview || s.Results.SummaryLine().Visible {
			t.Errorf("before Load Rows: summary %+v, line %+v", big, s.Results.SummaryLine())
		}

		if rows, _ := s.Results.LoadedRows(); rows != 0 {
			t.Errorf("before Load Rows: %d rows", rows)
		}

		if note := appkit.StringValue(s.JSON.note); note != jsonNotLoaded {
			t.Errorf("JSON note before Load Rows = %q", note)
		}

		if !s.Results.ClickSummary(summaryLoadTitle) {
			t.Fatal("Load Rows not clickable")
		}
	})

	waitMain(t, "the created rows", func() bool { n, _ := s.Results.LoadedRows(); return n == 5 })

	onMain(t, func() {
		line, big := s.Results.SummaryLine(), s.Results.Summary()
		if !line.Visible || big.Visible || line.Line != "Created table" || !line.Preview || !line.Reveal {
			t.Errorf("summary line %+v, centred summary %+v", line, big)
		}

		if rows, _ := s.Results.LoadedRows(); rows != 5 || viewHidden(s.Results.Table.Scroll) {
			t.Errorf("%d rows, grid hidden %v", rows, viewHidden(s.Results.Table.Scroll))
		}

		if note := appkit.StringValue(s.JSON.note); note == jsonStatement {
			t.Errorf("JSON note = %q for a CTAS with rows", note)
		}

		if !s.Results.ClickSummary(summaryPreviewTitle) {
			t.Error("Preview not clickable on the summary line")
		}
	})
}

// Preview opens the Preview tab once: the tab remembered for other
// objects stays. Show in Explorer drops the object's cached metadata (a
// replaced table must not show its old schema) and reveals a new date
// shard under its collapsed group.
func TestResultsSummaryRevealShardAndTabs(t *testing.T) {
	s := newReleaseShell(t)
	runToEnd(t, s, "CREATE TABLE `bqui-demo.analytics.daily_20261201` AS SELECT 1 AS x")
	runToEnd(t, s, "CREATE TABLE `bqui-demo.analytics.daily_20261202` AS SELECT 1 AS x")

	const shard = "bqui-demo.analytics.daily_20261202"

	onMain(t, func() {
		s.Inspector.cache.Put(shard, "stale")

		if !s.Results.ClickSummary(summaryRevealTitle) {
			t.Fatal("Show in Explorer not clickable")
		}

		if _, ok := s.Inspector.cached(shard); ok {
			t.Error("Show in Explorer kept the cached metadata")
		}
	})

	waitMain(t, "the shard's selection", func() bool {
		info, ok := s.Explorer.Model.Info(s.Explorer.Outline.Selected())
		return ok && info.Name == "daily_20261202"
	})

	var want int

	onMain(t, func() {
		want = s.Inspector.wantSeg // the reveal opens the Schema tab, as Go to Definition does

		if !s.Results.ClickSummary(summaryPreviewTitle) {
			t.Fatal("Preview not clickable")
		}
	})

	waitMain(t, "the shard's preview", func() bool { return s.Inspector.Segment() == segPreview })

	onMain(t, func() {
		if s.Inspector.wantSeg != want {
			t.Errorf("remembered tab %d after Preview, want %d", s.Inspector.wantSeg, want)
		}
	})
}

type unreadableTableBackend struct {
	*app.FakeBackend
	table string
	err   error
}

func (b *unreadableTableBackend) GetTable(ctx context.Context, ref bq.TableRef) (*bigquery.Table, error) {
	if ref.Table == b.table && b.err != nil {
		return nil, b.err
	}

	return b.FakeBackend.GetTable(ctx, ref)
}

// A long "The created table's rows can't be read: …" error wraps and scrolls
// inside the Results pane instead of widening or heightening the window.
func TestResultsCTASUnreadableLongErrorKeepsWindowSize(t *testing.T) {
	readErr := errors.New("rpc error: code = PermissionDenied desc = " +
		strings.Repeat("BigQuery Storage API access denied for created table ", 80) +
		"https://console.developers.google.com/apis/api/bigquerystorage.googleapis.com/overview?project=" +
		strings.Repeat("a", 240))
	be := &unreadableTableBackend{FakeBackend: &app.FakeBackend{}, table: "orders_2026", err: readErr}
	s, _, _ := newLibraryShellWith(t, func(o *Options) {
		o.Backend = be
		o.Queries = be.FakeBackend
		o.Jobs = be.FakeBackend
	}, summaryCTAS)

	runToEnd(t, s, summaryCTAS)

	var before, paneBefore appkit.Size

	onMain(t, func() {
		appkit.WindowResize(s.Window, 1000, 700)
		cv := objc.Msg(s.Window, "contentView")
		objc.Msg(objc.Msg(cv, "superview"), "layoutSubtreeIfNeeded")
		before = objc.Send[appkit.Rect](s.Window, "frame").Size
		paneBefore = appkit.ViewBounds(s.Results.View).Size

		if !s.Results.ClickSummary(summaryLoadTitle) {
			t.Fatal("Load Rows not clickable")
		}
	})

	waitMain(t, "the unreadable table note", func() bool { return s.Results.Summary().Note != "" })

	wantNote := "The created table's rows can't be read: " + readErr.Error()

	onMain(t, func() {
		objc.Msg(s.Window, "layoutIfNeeded")

		sum := s.Results.Summary()
		if !sum.Visible || sum.Load || !sum.Preview || !sum.Reveal || sum.Note != wantNote {
			t.Fatalf("summary = %+v, want visible with Preview/Reveal and full note", sum)
		}

		if got := objc.Send[appkit.Rect](s.Window, "frame").Size; got != before {
			t.Errorf("showing unreadable table note resized window from %+v to %+v", before, got)
		}

		if got := appkit.ViewBounds(s.Results.View).Size; got != paneBefore {
			t.Errorf("showing unreadable table note resized Results pane from %+v to %+v", paneBefore, got)
		}

		note := s.Results.summary.note
		if objc.Send[bool](note, "usesSingleLineMode") || !objc.Send[bool](note, "isSelectable") {
			t.Errorf("summary note usesSingleLineMode=%v selectable=%v, want false/true",
				objc.Send[bool](note, "usesSingleLineMode"), objc.Send[bool](note, "isSelectable"))
		}

		scroll := s.Results.summary.noteScroll
		if viewHidden(scroll) || !objc.Send[bool](scroll, "isKindOfClass:", objc.Cls("NSScrollView")) {
			t.Fatal("summary note must be visible inside an NSScrollView")
		}

		sf := appkit.ViewFrameIn(scroll, s.Results.View)
		if sf.Origin.X < summaryInset-1 || sf.Origin.X+sf.Size.Width > paneBefore.Width-summaryInset+1 ||
			sf.Origin.Y < 0 || sf.Origin.Y+sf.Size.Height > paneBefore.Height+1 {
			t.Errorf("noteScroll frame %+v outside Results pane %+v", sf, paneBefore)
		}

		visible := objc.Send[appkit.Rect](scroll, "documentVisibleRect")
		doc := objc.Msg(scroll, "documentView")
		size := appkit.ViewBounds(doc).Size
		if visible.Size.Width+1 < size.Width || visible.Size.Height < 30 || visible.Size.Height >= size.Height {
			t.Errorf("long note document %+v in viewport %+v, want vertical scrolling only", size, visible)
		}

		top := appkit.MakeRect(0, size.Height-1, 1, 1)
		end := appkit.MakeRect(0, 0, 1, 1)
		if objc.Send[bool](doc, "isFlipped") {
			top, end = end, top
		}

		if top.Origin.Y < visible.Origin.Y-1 || top.Origin.Y > visible.Origin.Y+visible.Size.Height {
			t.Errorf("note opens scrolled past its top: document %+v, visible %+v", size, visible)
		}

		objc.Msg(doc, "scrollRectToVisible:", end)
		if after := objc.Send[appkit.Rect](scroll, "documentVisibleRect"); after.Origin.Y == visible.Origin.Y {
			t.Error("could not scroll to the end of the unreadable table note")
		}
	})

	// Hiding the summary via a SELECT hides the note scroll view too; a short
	// note afterwards resets to top and uses its natural height.
	runToEnd(t, s, "SELECT order_id FROM orders LIMIT 2")
	onMain(t, func() {
		if !viewHidden(s.Results.summary.noteScroll) || s.Results.Summary().Note != "" {
			t.Errorf("note still visible after SELECT: hidden=%v summary=%+v",
				viewHidden(s.Results.summary.noteScroll), s.Results.Summary())
		}
	})

	be.err = app.ErrFakeNotFound
	runToEnd(t, s, summaryCTAS)
	onMain(t, func() {
		if !s.Results.ClickSummary(summaryLoadTitle) {
			t.Fatal("Load Rows not clickable for dropped table")
		}
	})
	waitMain(t, "the dropped table note", func() bool { return strings.Contains(s.Results.Summary().Note, "gone") })

	onMain(t, func() {
		objc.Msg(s.Window, "layoutIfNeeded")
		scroll := s.Results.summary.noteScroll
		doc := objc.Msg(scroll, "documentView")
		if view, box := appkit.ViewBounds(scroll), appkit.ViewBounds(doc); view.Size.Height < box.Size.Height-1 || view.Size.Height > box.Size.Height+1 {
			t.Errorf("short note uses %.0f pt for a %.0f pt label", view.Size.Height, box.Size.Height)
		}
		if after := objc.Send[appkit.Rect](scroll, "documentVisibleRect"); after.Origin.Y > 1 {
			t.Errorf("short note stayed scrolled at Y=%.1f, want top", after.Origin.Y)
		}
	})
}

// While a Load Rows run is waiting for its first rows, Results says
// "Loading rows…" rather than "Running…" with the completed CTAS's stages.
func TestResultsLoadRowsStatusText(t *testing.T) {
	onMain(t, func() {
		p := newResultsPane(func(fn func()) { fn() })
		p.snap = app.RunSnapshot{
			State:      app.RunRunning,
			LoadsRows:  true,
			Stages:     3,
			StagesDone: 3,
			SlotMs:     1200,
		}
		p.setStatus()

		if got := p.StatusText(); !strings.HasPrefix(got, "Loading rows…") || strings.Contains(got, "stages") {
			t.Errorf("Load Rows status = %q, want prefix %q without stages", got, "Loading rows…")
		}

		// Control: a regular running query keeps "Running…" and its stage count.
		p.snap.LoadsRows = false
		p.setStatus()

		if got := p.StatusText(); !strings.HasPrefix(got, "Running…") || !strings.Contains(got, "3/3 stages") {
			t.Errorf("query status = %q, want prefix %q with stages", got, "Running…")
		}
	})
}
