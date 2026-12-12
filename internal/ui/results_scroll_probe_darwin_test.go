//go:build darwin

package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime/pprof"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
)

// scrollProbeShape is one grid the scroll probe times.
type scrollProbeShape struct {
	name     string
	cols     int     // columns after id and name
	nullRate float64 // share of NULL numeric cells
	strings  bool    // STRING columns instead of numeric ones
	// storage reads rows rows over the Storage Read API, as a large result
	// is, instead of a REST page of 5000 rows.
	storage bool
	rows    int
	// types are the column types in turn (storage only; default FLOAT,
	// INTEGER, NUMERIC).
	types []string
	// nested are columns after the scalar ones (storage only): arrays,
	// arrays of structs and long strings, as large records hold.
	nested []probeNested
}

// probeNested is one storage probe column holding a large value.
type probeNested struct {
	kind string // "floats" (REPEATED FLOAT), "structs" (REPEATED RECORD) or "text" (STRING)
	n    int    // elements per array (between n/2 and n), or bytes of text
}

// scrollProbeRun is a finished run of rows rows: id, name, then shape.cols
// columns cycling FLOAT, INTEGER and NUMERIC (or STRING), NULL at
// shape.nullRate by a fixed hash.
func scrollProbeRun(t *testing.T, shape scrollProbeShape, rows int) *app.Run {
	t.Helper()

	types := []string{"FLOAT", "INTEGER", "NUMERIC"}
	fields := []*bigquery.TableFieldSchema{{Name: "id", Type: "INTEGER"}, {Name: "name", Type: "STRING"}}

	for j := range shape.cols {
		typ := types[j%len(types)]
		if shape.strings {
			typ = "STRING"
		}

		fields = append(fields, &bigquery.TableFieldSchema{Name: "metric_" + strconv.Itoa(j), Type: typ})
	}

	out := make([]*bigquery.TableRow, rows)

	for i := range rows {
		cells := make([]*bigquery.TableCell, 0, len(fields))
		cells = append(cells, &bigquery.TableCell{V: strconv.Itoa(i)}, &bigquery.TableCell{V: "row-" + strconv.Itoa(i)})

		for j := range shape.cols {
			h := uint32(i*2654435761) ^ uint32(j*40503)
			h ^= h >> 13
			h *= 0x5bd1e995

			if float64(h%1000) < shape.nullRate*1000 {
				cells = append(cells, &bigquery.TableCell{V: nil})

				continue
			}

			var v string

			switch {
			case shape.strings:
				v = "s" + strconv.Itoa(int(h%100000))
			case j%3 == 0:
				v = strconv.FormatFloat(float64(h%1000000)/997.0, 'g', -1, 64)
			case j%3 == 1:
				v = strconv.Itoa(int(h % 10000000))
			default:
				v = strconv.Itoa(int(h%100000)) + "." + strconv.Itoa(int(h%100))
			}

			cells = append(cells, &bigquery.TableCell{V: v})
		}

		out[i] = &bigquery.TableRow{F: cells}
	}

	runner := app.NewRunner(app.RunnerOptions{
		Backend:  &stubQueryBackend{schema: &bigquery.TableSchema{Fields: fields}, rows: out},
		Post:     func(fn func()) { fn() },
		SpillDir: t.TempDir(),
	})
	run := runner.Start(bq.QueryRequest{SQL: "SELECT * FROM t"})
	<-run.Done()

	t.Cleanup(run.Close)

	return run
}

type probeStats struct {
	n                  int
	p50, p95, max, tot time.Duration
}

func statsOf(ds []time.Duration) probeStats {
	if len(ds) == 0 {
		return probeStats{}
	}

	s := slices.Clone(ds)
	slices.Sort(s)

	var tot time.Duration
	for _, d := range s {
		tot += d
	}

	return probeStats{n: len(s), p50: s[len(s)/2], p95: s[len(s)*95/100], max: s[len(s)-1], tot: tot}
}

func (s probeStats) String() string {
	r := func(d time.Duration) string { return d.Round(10 * time.Microsecond).String() }

	return fmt.Sprintf("n=%d p50=%s p95=%s max=%s total=%s", s.n, r(s.p50), r(s.p95), r(s.max), r(s.tot))
}

// TestResultsScrollProbe times scrolling the results grid one step a
// frame, for a wide grid of mostly NULL numbers and controls: the same
// grid without NULLs, wide strings, and a narrow grid. A frame is the
// scroll, the window's layout and display, and the Core Animation commit
// that draws the layers. The phases are vert (half pages down and up),
// horiz (quarter pages right and left), small (40 pt down) and hsmall
// (40 pt right). It asserts nothing. Run on the target:
//
//	BQUI_SCROLL_PROBE=1 ./internal_ui.test -test.run ResultsScrollProbe -test.v
//
// BQUI_SCROLL_PROF=<dir> also writes a Go CPU profile per shape there
// (AppKit's share shows only as cgocall: sample the process for it).
// BQUI_SCROLL_SHAPES and BQUI_SCROLL_PHASES limit the shapes and phases
// (comma-separated names); BQUI_SCROLL_REPEAT repeats the phases.
func TestResultsScrollProbe(t *testing.T) {
	if os.Getenv("BQUI_SCROLL_PROBE") == "" {
		t.Skip("set BQUI_SCROLL_PROBE=1 to time grid scrolling")
	}

	shapes := []scrollProbeShape{
		{name: "wide-num-null", cols: 118, nullRate: 0.6},
		{name: "wide-num-dense", cols: 118},
		{name: "wide-str-dense", cols: 118, strings: true},
		{name: "narrow-num-null", cols: 10, nullRate: 0.6},
		{name: "storage-wide-null", cols: 118, nullRate: 0.6, storage: true, rows: 1_200_000},
		{name: "storage-sparse", cols: 118, nullRate: 0.9, storage: true, rows: 1_200_000},
		// 449 columns of mostly FLOAT and INTEGER over 3 million rows.
		{
			name: "storage-449", cols: 447, nullRate: 0.6, storage: true, rows: 3_000_000,
			types: []string{"FLOAT", "FLOAT", "INTEGER", "FLOAT", "INTEGER"},
		},
	}

	winW, winH := 1400.0, 900.0
	if v := os.Getenv("BQUI_SCROLL_WIN"); v != "" { // WxH in points
		if w, h, ok := strings.Cut(v, "x"); ok {
			winW, _ = strconv.ParseFloat(w, 64)
			winH, _ = strconv.ParseFloat(h, 64)
		}
	}

	const rows = 5000

	profDir := os.Getenv("BQUI_SCROLL_PROF")
	only := os.Getenv("BQUI_SCROLL_SHAPES")

	for _, sh := range shapes {
		if only != "" && !slices.Contains(strings.Split(only, ","), sh.name) {
			continue
		}

		var run *app.Run
		if sh.storage {
			run = scrollProbeStorageRun(t, sh, sh.rows)
		} else {
			run = scrollProbeRun(t, sh, rows)
		}

		var (
			p   *ResultsPane
			win objc.ID
		)

		onMain(t, func() {
			p, win = styledPane(run, app.NewColumnStyles(nil, nil, nil))
			objc.Msg(win, "setFrame:display:", appkit.MakeRect(0, 0, winW, winH), true)
			objc.Msg(win, "orderFront:", objc.Nil)
		})

		frame := func(fn func()) time.Duration {
			var d time.Duration

			onMain(t, func() {
				t0 := time.Now()

				fn()
				objc.Msg(win, "layoutIfNeeded")
				objc.Msg(win, "displayIfNeeded")
				objc.Msg(objc.Cls("CATransaction"), "flush") // layer-backed views draw here

				d = time.Since(t0)
			})

			return d
		}

		var docW, docH, pageW, pageH float64

		for range 3 {
			frame(func() {}) // let auto-fit and the first draw settle
		}

		onMain(t, func() {
			doc := appkit.ViewBounds(p.Table.View)
			clip := appkit.ViewBounds(objc.Msg(p.Table.Scroll, "contentView"))
			docW, docH, pageW, pageH = doc.Size.Width, doc.Size.Height, clip.Size.Width, clip.Size.Height
		})

		onMain(t, func() {
			subs := objc.Msg(p.Table.View, "subviews")
			byClass := map[string]int{}

			for i := range objc.Send[uint64](subs, "count") {
				byClass[objc.GoString(objc.Msg(objc.Msg(objc.Msg(subs, "objectAtIndex:", i), "class"), "description"))]++
			}

			fmt.Fprintf(os.Stderr, "scrollprobe %-16s table subviews %v\n", sh.name, byClass)
		})

		var f *os.File
		if profDir != "" {
			f, _ = os.Create(filepath.Join(profDir, "cpu-"+sh.name+".pprof"))
			_ = pprof.StartCPUProfile(f)
		}

		scroll := func(x, y float64) time.Duration {
			return frame(func() { appkit.ScrollDocumentTo(p.Table.Scroll, appkit.Point{X: x, Y: y}) })
		}

		var vert, horiz, small []time.Duration

		repeat := 1
		if v, err := strconv.Atoi(os.Getenv("BQUI_SCROLL_REPEAT")); err == nil && v > 0 {
			repeat = v
		}

		phases := os.Getenv("BQUI_SCROLL_PHASES")
		on := func(name string) bool { return phases == "" || slices.Contains(strings.Split(phases, ","), name) }

		var hsmall []time.Duration

		for range repeat {
			maxY := max(docH-pageH, 0)
			maxX := max(docW-pageW, 0)

			// Vertical: 80 half pages down, then back up.
			if on("vert") {
				for k := 1; k <= 80; k++ {
					vert = append(vert, scroll(0, min(float64(k)*pageH/2, maxY)))
				}

				for k := 79; k >= 0; k-- {
					vert = append(vert, scroll(0, min(float64(k)*pageH/2, maxY)))
				}
			}

			// Horizontal: quarter pages right to the end and back, at the top.
			if on("horiz") {
				for x := pageW / 4; x < maxX+pageW/4; x += pageW / 4 {
					horiz = append(horiz, scroll(min(x, maxX), 0))
				}

				for x := maxX - pageW/4; x > -pageW/4; x -= pageW / 4 {
					horiz = append(horiz, scroll(max(x, 0), 0))
				}
			}

			// Small steps, as a trackpad sends: 40 px down 100 times.
			if on("small") {
				for k := 1; k <= 100; k++ {
					small = append(small, scroll(0, min(float64(k)*40, maxY)))
				}
			}

			// Small sideways steps: 40 px right 150 times.
			if on("hsmall") {
				for k := 1; k <= 150; k++ {
					hsmall = append(hsmall, scroll(min(float64(k)*40, maxX), 0))
				}
			}

			scroll(0, 0)
		}

		if f != nil {
			pprof.StopCPUProfile()
			_ = f.Close()
		}

		var visCols, visRows int64

		onMain(t, func() {
			vis := objc.Send[appkit.Rect](p.Table.View, "visibleRect")
			visCols = int64(objc.Send[uint64](objc.Msg(p.Table.View, "columnIndexesInRect:", vis), "count"))
			visRows = int64(objc.Send[appkit.Rect](p.Table.View, "visibleRect").Size.Height / objc.Send[float64](p.Table.View, "rowHeight"))
		})

		fmt.Fprintf(os.Stderr, "scrollprobe %-16s cols=%d doc=%.0fx%.0f page=%.0fx%.0f in view %d cols x %d rows\n",
			sh.name, sh.cols+2, docW, docH, pageW, pageH, visCols, visRows)
		if len(vert) > 0 {
			fmt.Fprintf(os.Stderr, "scrollprobe %-16s first vertical step %s\n", sh.name, vert[0].Round(time.Millisecond))
		}

		if len(small) > 0 {
			fmt.Fprintf(os.Stderr, "scrollprobe %-16s first small step %s\n", sh.name, small[0].Round(time.Millisecond))
		}

		fmt.Fprintf(os.Stderr, "scrollprobe %-16s vertical   %s\n", sh.name, statsOf(vert))
		fmt.Fprintf(os.Stderr, "scrollprobe %-16s horizontal %s\n", sh.name, statsOf(horiz))
		fmt.Fprintf(os.Stderr, "scrollprobe %-16s small-vert %s\n", sh.name, statsOf(small))
		fmt.Fprintf(os.Stderr, "scrollprobe %-16s small-hori %s\n", sh.name, statsOf(hsmall))

		onMain(t, func() { objc.Msg(win, "close") })
	}
}
