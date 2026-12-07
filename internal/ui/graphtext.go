package ui

import (
	"strconv"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/plan"
)

// metricTitle is a highlight metric's name in the graph's Highlight by
// pull-down.
func metricTitle(m plan.Metric) string {
	switch m {
	case plan.MetricDuration:
		return "Duration"
	case plan.MetricRecordsWritten:
		return "Records written"
	case plan.MetricShuffle:
		return "Shuffle output"
	case plan.MetricSpilled:
		return "Spilled to disk"
	case plan.MetricSlot:
	}

	return "Slot time"
}

// metricTitles are the pull-down's titles, in plan.Metrics order.
func metricTitles() []string {
	out := make([]string, len(plan.Metrics))
	for i, m := range plan.Metrics {
		out[i] = metricTitle(m)
	}

	return out
}

// nodeDetail is a stage node's second line: the chosen metric's value
// first, then slot time (or rows, when slot time is the metric).
func nodeDetail(m plan.Metric, st plan.Stage) string {
	slot := msShort(st.SlotMs) + " slot"
	rows := app.CountInt(st.RecordsWritten) + " rows"

	switch m {
	case plan.MetricDuration:
		return msShort(st.DurationMs()) + " · " + slot
	case plan.MetricRecordsWritten:
		return rows + " · " + slot
	case plan.MetricShuffle:
		return app.Bytes(st.ShuffleBytes) + " shuffle · " + slot
	case plan.MetricSpilled:
		return app.Bytes(st.SpilledBytes) + " spilled · " + slot
	case plan.MetricSlot:
	}

	return slot + " · " + rows
}

// msShort is a duration as Exec Details and the graph show it ("87 ms",
// "1.8 s").
func msShort(v int64) string {
	if v < 1000 {
		return strconv.FormatInt(v, 10) + " ms"
	}

	return strconv.FormatFloat((time.Duration(v)*time.Millisecond).Seconds(), 'f', 1, 64) + " s"
}

// edgeLabel is the record count under a node with edges leaving it:
// "164,656 records" (Exec Details' format), "≈164,656 records" for an
// estimate; "" when unknown.
func edgeLabel(records int64, estimate bool) string {
	if records < 0 {
		return ""
	}

	text := app.CountInt(records) + " records"
	if records == 1 {
		text = "1 record"
	}

	if estimate {
		text = "≈" + text
	}

	return text
}

// graphCallsBudget is the most step text the graph reads for call pills
// per plan update: past it, the remaining stages show no pills until a
// later update (each stage reads at most plan.MaxCallScanBytes).
const graphCallsBudget = 1 << 20

// stageCalls is a stage's calls as read once, with what identifies the
// stage's steps: a complete stage whose key is unchanged keeps them.
type stageCalls struct {
	key      stageKey
	complete bool
	calls    []string
}

// stageKey tells one stage's steps from another's with the same ID (a
// new query's plan): its name, step count and first substep.
type stageKey struct {
	name  string
	steps int
	first string
}

func keyOf(st plan.Stage) stageKey {
	k := stageKey{name: st.Name, steps: len(st.Steps)}
	if len(st.Steps) > 0 && len(st.Steps[0].Substeps) > 0 {
		k.first = st.Steps[0].Substeps[0]
	}

	return k
}

// graphCalls is each stage's notable calls for pl. A stage that was
// complete in the last update (prev), with the same steps, keeps the
// calls read then, since a complete stage's steps no longer change; the
// others are read again, within graphCallsBudget. The stages past the
// budget are returned as pending, for readCalls off the main thread.
func graphCalls(pl *plan.Plan, prev map[int64]stageCalls) (map[int64]stageCalls, []plan.Stage) {
	out := make(map[int64]stageCalls)
	if pl == nil {
		return out, nil
	}

	var pending []plan.Stage

	budget := graphCallsBudget

	for _, st := range pl.Stages {
		key := keyOf(st)
		if c, ok := prev[st.ID]; ok && c.complete && c.key == key {
			out[st.ID] = c

			continue
		}

		if budget <= 0 {
			pending = append(pending, st)

			continue
		}

		out[st.ID] = readStage(st)
		budget -= min(stageBytes(st), plan.MaxCallScanBytes)
	}

	return out, pending
}

// unread is pl's stages that calls has no entry for.
func unread(pl *plan.Plan, calls map[int64]stageCalls) []plan.Stage {
	if pl == nil {
		return nil
	}

	var out []plan.Stage

	for _, st := range pl.Stages {
		if _, ok := calls[st.ID]; !ok {
			out = append(out, st)
		}
	}

	return out
}

// readStage reads one stage's calls.
func readStage(st plan.Stage) stageCalls {
	return stageCalls{key: keyOf(st), complete: st.Status == "COMPLETE", calls: st.Calls()}
}

// readCalls reads the calls of stages (graphCalls' pending ones); each
// reads at most plan.MaxCallScanBytes.
func readCalls(stages []plan.Stage) map[int64]stageCalls {
	out := make(map[int64]stageCalls, len(stages))
	for _, st := range stages {
		out[st.ID] = readStage(st)
	}

	return out
}

func stageBytes(st plan.Stage) int {
	n := 0

	for _, step := range st.Steps {
		for _, sub := range step.Substeps {
			n += len(sub)
		}
	}

	return n
}

// graphMaxPills is the most call pills a node shows; the rest fold into
// a "+n" pill.
const graphMaxPills = 3

// nodePills are the pill texts of a node calling calls: the first
// graphMaxPills, then "+n" for the rest.
func nodePills(calls []string) []string {
	if len(calls) <= graphMaxPills {
		return calls
	}

	out := append([]string(nil), calls[:graphMaxPills]...)

	return append(out, morePills(len(calls)-graphMaxPills))
}

// morePills is the pill that stands for n calls not shown: "+n".
func morePills(n int) string { return "+" + strconv.Itoa(n) }

// morePill reports whether a pill text is a "+n" pill.
func morePill(t string) bool { return strings.HasPrefix(t, "+") }

// fitPills is the pills a node of width avail shows for calls, gap
// apart (width measures one pill): nodePills, then, while they do not
// fit, the last call pill folds into the "+n" pill. When even "+n"
// alone does not fit, it is shown all the same (cut by the node), so a
// node with calls never looks as if it had none.
func fitPills(calls []string, width func(string) float64, avail, gap float64) []string {
	texts := nodePills(calls)
	shown := min(len(calls), graphMaxPills)

	fits := func(ts []string) bool {
		total := 0.0
		for i, t := range ts {
			if i > 0 {
				total += gap
			}

			total += width(t)
		}

		return total <= avail
	}

	for !fits(texts) && shown > 0 {
		shown--
		texts = append(append([]string(nil), calls[:shown]...), morePills(len(calls)-shown))
	}

	return texts
}

// callsTip is a node's tooltip over its pills: every call.
func callsTip(calls []string) string {
	if len(calls) == 0 {
		return ""
	}

	return "Calls " + strings.Join(calls, ", ")
}

// graphMaxNoteStages is the most stage names the calls note lists.
const graphMaxNoteStages = 12

// callsNote is the graph toolbar's note while a call is picked: "Stages
// calling SUM: S00, S01", the names cut after graphMaxNoteStages.
func callsNote(call string, stages []string) string {
	shown := stages
	if len(shown) > graphMaxNoteStages {
		shown = shown[:graphMaxNoteStages]
	}

	note := "Stages calling " + call + ": " + strings.Join(shown, ", ")
	if n := len(stages) - len(shown); n > 0 {
		note += " and " + app.CountInt(int64(n)) + " more"
	}

	return note
}

// tableTip is a data source node's tooltip: its full name and the stage
// that reads it.
func tableTip(t plan.TableNode, reader string) string {
	return t.Name + "\nData source read by " + reader
}

// cutLeft keeps the end of name that fits: "…samples.shakespeare". fits
// reports whether a text fits; it is asked at most about log2(len) + 2
// times.
func cutLeft(name string, fits func(string) bool) string {
	if fits(name) {
		return name
	}

	runes := []rune(name)
	lo, hi := 0, len(runes) // keep runes[hi:]; the answer is in (lo, hi]

	for lo+1 < hi {
		mid := (lo + hi) / 2
		if fits("…" + string(runes[mid:])) {
			hi = mid
		} else {
			lo = mid
		}
	}

	return "…" + string(runes[hi:])
}
