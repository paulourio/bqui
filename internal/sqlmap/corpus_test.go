package sqlmap

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/plan"
)

var update = flag.Bool("update", false, "rewrite the corpus goldens")

// corpusCase is one testdata/corpus/<name>.json: a statement, its plan,
// and the boxes a reader expects, worked out by hand from the rules.
type corpusCase struct {
	// Source is "captured" (a real plan, scrubbed), "synthetic" (written
	// by hand in the format of captured plans; not evidence until
	// captured) or "pending" (SQL only, waiting for the live capture).
	Source string `json:"source"`
	Note   string `json:"note,omitempty"`
	SQL    string `json:"sql"`
	Plan   struct {
		QueryPlan []*bigquery.ExplainQueryStage `json:"queryPlan"`
	} `json:"plan"`
	// Want are the boxes expected (nil: a captured case nobody has
	// reviewed yet), as "S01 Column \"word\" @179" lines
	// (the golden format without the weak marker). "S07 -" says a stage
	// draws nothing.
	Want []string `json:"want"`
	// Nested are true parts inside a wanted part of the same stage: the
	// mapper draws the outer one, but drawing one of these when it misses
	// the outer one is not wrong.
	Nested []string `json:"nested,omitempty"`
	// Note is the expected Map.Note, when not "".
	WantNote string `json:"wantNote,omitempty"`
}

func loadCase(t testing.TB, path string) corpusCase {
	t.Helper()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	var c corpusCase
	if err := json.Unmarshal(data, &c); err != nil {
		t.Fatalf("%s: %v", path, err)
	}

	return c
}

func (c corpusCase) plan() *plan.Plan {
	return plan.FromJob(&bigquery.Job{Statistics: &bigquery.JobStatistics{Query: &bigquery.JobStatistics2{QueryPlan: c.Plan.QueryPlan}}})
}

// lines renders a map in the golden format, one line per box, stages in
// plan order; a stage with no box is "Snn -".
func lines(sql string, p *plan.Plan, m *Map) []string {
	if p == nil {
		return nil
	}

	var out []string

	for _, s := range p.Stages {
		name := plan.ShortName(s)
		sb := m.Stage(s.ID)

		if len(sb.Boxes) == 0 {
			out = append(out, name+" -")
		}

		for _, b := range sb.Boxes {
			l := fmt.Sprintf("%s %s %q @%d", name, b.Kind, sql[b.Start:b.End], b.Start)
			if b.Weak {
				l += " weak"
			}

			out = append(out, l)
		}

		if sb.More > 0 {
			out = append(out, fmt.Sprintf("%s +%d more", name, sb.More))
		}
	}

	return out
}

// corpusStats counts boxes against the hand-written expectations.
type corpusStats struct{ want, drawn, right, hit int }

// TestCorpus maps every corpus case, compares the boxes with the golden
// (regressions) and with the hand-written expectations: a wrong box
// fails the test (precision must stay 100%), a missed one is reported
// (recall).
func TestCorpus(t *testing.T) {
	t.Parallel()

	files, err := filepath.Glob(filepath.Join("testdata", "corpus", "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no corpus: %v", err)
	}

	stats := map[string]*corpusStats{"captured": {}, "synthetic": {}}

	for _, f := range files {
		c := loadCase(t, f)
		if c.Source == "pending" {
			continue
		}

		name := strings.TrimSuffix(filepath.Base(f), ".json")

		got := checkCase(t, name, c)
		if c.Want == nil {
			continue
		}

		st := stats[c.Source]
		if st == nil {
			t.Fatalf("%s: source %q", name, c.Source)
		}

		count(st, got, c)
	}

	for _, src := range []string{"captured", "synthetic"} {
		st := stats[src]
		t.Logf("%s: %d boxes expected, %d drawn, %d true, %d expected found (precision %s, recall %s)",
			src, st.want, st.drawn, st.right, st.hit, pct(st.right, st.drawn), pct(st.hit, st.want))
	}
}

func pct(a, b int) string {
	if b == 0 {
		return "n/a"
	}

	return fmt.Sprintf("%.0f%%", 100*float64(a)/float64(b))
}

// checkCase maps one case and checks it; it returns the drawn lines
// without weak markers and stage dashes.
func checkCase(t *testing.T, name string, c corpusCase) []string {
	t.Helper()

	p := c.plan()

	m, err := Build(t.Context(), c.SQL, p)
	if err != nil {
		t.Errorf("%s: Build: %v", name, err)

		return nil
	}

	if m.Note != c.WantNote {
		t.Errorf("%s: note %q, want %q", name, m.Note, c.WantNote)
	}

	got := lines(c.SQL, p, m)
	golden := filepath.Join("testdata", "corpus", name+".golden")

	if *update {
		if err := os.WriteFile(golden, []byte(strings.Join(got, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if want, err := os.ReadFile(golden); err != nil {
		t.Errorf("%s: %v (run with -update)", name, err)
	} else if g := strings.Join(got, "\n") + "\n"; g != string(want) {
		t.Errorf("%s: boxes differ from %s:\n%s", name, golden, g)
	}

	if c.Want == nil {
		t.Logf("%s: unreviewed, %d lines drawn; write its want lines", name, len(got))

		return nil
	}

	var drawn []string

	for _, l := range got {
		if !strings.HasSuffix(l, " -") && !strings.Contains(l, " more") {
			drawn = append(drawn, strings.TrimSuffix(l, " weak"))
		}
	}

	var wantBoxes []string

	for _, w := range c.Want {
		if !strings.HasSuffix(w, " -") {
			wantBoxes = append(wantBoxes, w)
		}
	}

	for _, d := range drawn {
		if !slices.Contains(wantBoxes, d) && !slices.Contains(c.Nested, d) {
			t.Errorf("%s: wrong box %s", name, d)
		}
	}

	for _, w := range wantBoxes {
		if !slices.Contains(drawn, w) {
			t.Logf("%s: missed %s", name, w)
		}
	}

	return drawn
}

// count adds a case: right boxes are true parts (wanted or nested in a
// wanted one), hits are wanted boxes drawn.
func count(st *corpusStats, drawn []string, c corpusCase) {
	for _, w := range c.Want {
		if !strings.HasSuffix(w, " -") {
			st.want++
		}
	}

	st.drawn += len(drawn)

	for _, d := range drawn {
		if slices.Contains(c.Want, d) {
			st.hit++
		}

		if slices.Contains(c.Want, d) || slices.Contains(c.Nested, d) {
			st.right++
		}
	}
}
