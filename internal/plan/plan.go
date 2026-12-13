// Package plan models a BigQuery query plan for the "Execution details"
// and "Execution graph" views: stages, steps, timings, insights, and a
// layered layout of the stage DAG. It is UI-agnostic and tested on Linux.
package plan

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	bigquery "google.golang.org/api/bigquery/v2"
)

// Step is one operation inside a stage (READ, COMPUTE, JOIN, ...).
type Step struct {
	Kind     string
	Substeps []string
	// CutSubsteps counts the substeps left out past MaxSubsteps.
	CutSubsteps int
}

// Caps on what FromJob keeps of a stage's steps. Every view reads the
// capped steps, so the cut is made once.
const (
	// MaxSteps is the steps kept per stage; Stage.CutSteps counts the rest.
	MaxSteps = 256
	// MaxSubsteps is the substeps kept per step; Step.CutSubsteps counts
	// the rest.
	MaxSubsteps = 256
	// MaxSubstepBytes is the bytes kept of one substep, cut at a rune
	// boundary and ended with "…".
	MaxSubstepBytes = 8 << 10
	// MaxStageBytes is the step text kept per stage: the substeps after
	// it are counted in CutSubsteps and CutSteps, and Stage.TextCut says
	// the budget cut them.
	MaxStageBytes = 256 << 10

	// MaxStages is the stages kept per plan; Plan.CutStages counts the
	// rest, and stages whose ID repeats.
	MaxStages = 4096
	// MaxInputs is the input stages kept per stage; Plan.CutInputs counts
	// the rest (a stage reading more stages draws its first MaxInputs edges).
	MaxInputs = 256
	// MaxSamples is the timeline samples kept; Plan.CutSamples counts the
	// rest.
	MaxSamples = 8192
	// MaxInsights is the performance insights kept per stage;
	// Plan.CutInsights counts the rest.
	MaxInsights = 16
)

// Stage is one plan stage.
type Stage struct {
	ID     int64
	Name   string
	Status string
	Inputs []int64

	WaitAvgMs, WaitMaxMs       int64
	ReadAvgMs, ReadMaxMs       int64
	ComputeAvgMs, ComputeMaxMs int64
	WriteAvgMs, WriteMaxMs     int64

	RecordsRead, RecordsWritten int64
	ShuffleBytes, SpilledBytes  int64
	SlotMs                      int64
	Parallel, Completed         int64
	StartMs, EndMs              int64

	Steps []Step
	// CutSteps counts the steps left out past MaxSteps or MaxStageBytes.
	CutSteps int
	// TextCut reports that MaxStageBytes left steps or substeps out.
	TextCut bool
}

// DurationMs is the stage's wall-clock time.
func (s Stage) DurationMs() int64 {
	if s.EndMs > s.StartMs {
		return s.EndMs - s.StartMs
	}

	return 0
}

// Sample is one point of the job timeline.
type Sample struct {
	ElapsedMs, Active, Completed, Pending, SlotMs int64
}

// Plan is a job's query plan.
type Plan struct {
	Stages   []Stage
	Timeline []Sample
	// Insights are BigQuery's performance insights, keyed by stage ID.
	Insights map[int64][]string
	// CutStages counts the stages left out: past MaxStages, or with the
	// ID of an earlier stage.
	CutStages int
	// CutSamples counts the timeline samples left out past MaxSamples.
	CutSamples int
	// CutInputs counts the stage inputs left out past MaxInputs.
	CutInputs int
	// CutInsights counts the performance insights left out past MaxInsights.
	CutInsights int
	byID        map[int64]int
}

// FromJob extracts the plan of a query job (nil when the job has none).
func FromJob(j *bigquery.Job) *Plan {
	if j == nil || j.Statistics == nil || j.Statistics.Query == nil || len(j.Statistics.Query.QueryPlan) == 0 {
		return nil
	}

	q := j.Statistics.Query
	p := &Plan{Insights: make(map[int64][]string), byID: make(map[int64]int)}

	for _, s := range q.QueryPlan {
		if s == nil || s.Id < 0 { // BigQuery never sends one; negative IDs name data source nodes
			continue
		}

		if _, dup := p.byID[s.Id]; dup || len(p.Stages) >= MaxStages {
			p.CutStages++

			continue
		}

		st := Stage{
			ID: s.Id, Name: s.Name, Status: s.Status, Inputs: slices.Clone(s.InputStages[:min(len(s.InputStages), MaxInputs)]),
			WaitAvgMs: s.WaitMsAvg, WaitMaxMs: s.WaitMsMax, ReadAvgMs: s.ReadMsAvg, ReadMaxMs: s.ReadMsMax,
			ComputeAvgMs: s.ComputeMsAvg, ComputeMaxMs: s.ComputeMsMax, WriteAvgMs: s.WriteMsAvg, WriteMaxMs: s.WriteMsMax,
			RecordsRead: s.RecordsRead, RecordsWritten: s.RecordsWritten,
			ShuffleBytes: s.ShuffleOutputBytes, SpilledBytes: s.ShuffleOutputBytesSpilled,
			SlotMs: s.SlotMs, Parallel: s.ParallelInputs, Completed: s.CompletedParallelInputs,
			StartMs: s.StartMs, EndMs: s.EndMs,
		}

		st.Steps, st.CutSteps, st.TextCut = capSteps(s.Steps)
		p.CutInputs += len(s.InputStages) - len(st.Inputs)

		p.byID[st.ID] = len(p.Stages)
		p.Stages = append(p.Stages, st)
	}

	p.addTimeline(q.Timeline)

	if pi := q.PerformanceInsights; pi != nil {
		for _, in := range pi.StagePerformanceStandaloneInsights {
			if in != nil {
				p.addInsights(in.StageId, standaloneInsight(in)...)
			}
		}

		for _, in := range pi.StagePerformanceChangeInsights {
			if in != nil {
				p.addInsights(in.StageId, "slower than previous runs")
			}
		}
	}

	return p
}

// addTimeline keeps up to MaxSamples timeline samples and counts the
// rest in CutSamples.
func (p *Plan) addTimeline(samples []*bigquery.QueryTimelineSample) {
	for _, t := range samples {
		if t == nil {
			continue
		}

		if len(p.Timeline) >= MaxSamples {
			p.CutSamples++

			continue
		}

		p.Timeline = append(p.Timeline, Sample{
			ElapsedMs: t.ElapsedMs, Active: t.ActiveUnits, Completed: t.CompletedUnits,
			Pending: t.PendingUnits, SlotMs: t.TotalSlotMs,
		})
	}
}

// addInsights adds a kept stage's insights, up to MaxInsights.
func (p *Plan) addInsights(stage int64, texts ...string) {
	if _, ok := p.byID[stage]; !ok {
		return
	}

	have := p.Insights[stage]
	keep := min(len(texts), MaxInsights-len(have))
	p.Insights[stage] = append(have, texts[:keep]...)
	p.CutInsights += len(texts) - keep
}

// capSteps copies at most MaxSteps steps, each cut as capSubsteps says,
// until the stage's MaxStageBytes of text are used; it counts the steps
// left out and reports whether the byte budget cut anything.
func capSteps(in []*bigquery.ExplainQueryStep) ([]Step, int, bool) {
	n := min(len(in), MaxSteps)
	out := make([]Step, 0, n)
	budget := MaxStageBytes

	for i, step := range in[:n] {
		if step == nil {
			continue
		}

		if budget <= 0 {
			return out, len(in) - i, true
		}

		subs, cut, full := capSubsteps(step.Substeps, &budget)
		out = append(out, Step{Kind: step.Kind, Substeps: subs, CutSubsteps: cut})

		if full {
			return out, len(in) - i - 1, true
		}
	}

	return out, len(in) - n, false
}

// capSubsteps copies at most MaxSubsteps substeps, each cut to
// MaxSubstepBytes, while *budget lasts; it counts the substeps left out
// and reports whether the budget ran out before the step's end.
func capSubsteps(in []string, budget *int) ([]string, int, bool) {
	n := min(len(in), MaxSubsteps)
	out := make([]string, 0, n)

	for i, sub := range in[:n] {
		if *budget <= 0 {
			return out, len(in) - i, true
		}

		s := CutText(sub, min(MaxSubstepBytes, *budget))
		*budget -= len(s)
		out = append(out, s)
	}

	return out, len(in) - n, false
}

// CutText returns s when it has at most limit bytes, else its longest
// prefix of at most limit bytes that ends on a rune boundary and not
// inside a $n variable, plus "…".
func CutText(s string, limit int) string {
	limit = max(limit, 0)
	if len(s) <= limit {
		return s
	}

	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}

	// Never inside a variable: "$12345" cut to "$12…" would read as $12.
	if cut < len(s) && isDigit(s[cut]) {
		j := cut
		for j > 0 && isDigit(s[j-1]) {
			j--
		}

		if j > 0 && s[j-1] == '$' {
			cut = j - 1
		}
	}

	return s[:cut] + "…"
}

func standaloneInsight(in *bigquery.StagePerformanceStandaloneInsight) []string {
	var out []string

	if in.SlotContention {
		out = append(out, "slot contention")
	}

	if in.InsufficientShuffleQuota {
		out = append(out, "insufficient shuffle quota")
	}

	if in.PartitionSkew != nil {
		out = append(out, "partition skew")
	}

	if len(in.HighCardinalityJoins) > 0 {
		out = append(out, "high-cardinality join")
	}

	return out
}

// Stage returns a stage by ID.
func (p *Plan) Stage(id int64) (Stage, bool) {
	if p == nil {
		return Stage{}, false
	}

	i, ok := p.byID[id]
	if !ok {
		return Stage{}, false
	}

	return p.Stages[i], true
}

// Skew thresholds for flags.
const (
	skewRatio   = 3.0
	skewMinMs   = 200
	slowShareOf = 0.5
)

// Flags explains what stands out in a stage: BigQuery's insights, compute
// or read skew (max ≫ avg), shuffle spill to disk, and dominating slot time.
func (p *Plan) Flags(s Stage) []string {
	if p == nil {
		return nil
	}

	flags := slices.Clone(p.Insights[s.ID])

	if skewed(s.ComputeAvgMs, s.ComputeMaxMs) {
		flags = append(flags, fmt.Sprintf("compute skew %.1f×", ratio(s.ComputeMaxMs, s.ComputeAvgMs)))
	}

	if skewed(s.ReadAvgMs, s.ReadMaxMs) {
		flags = append(flags, fmt.Sprintf("read skew %.1f×", ratio(s.ReadMaxMs, s.ReadAvgMs)))
	}

	if s.SpilledBytes > 0 {
		flags = append(flags, "shuffle spilled to disk")
	}

	if total := p.TotalSlotMs(); total > 0 && float64(s.SlotMs) > slowShareOf*float64(total) && len(p.Stages) > 1 {
		flags = append(flags, fmt.Sprintf("%.0f%% of slot time", 100*float64(s.SlotMs)/float64(total)))
	}

	return flags
}

func skewed(avg, maxMs int64) bool {
	return maxMs >= skewMinMs && avg > 0 && float64(maxMs) >= skewRatio*float64(avg)
}

func ratio(a, b int64) float64 {
	if b == 0 {
		return 0
	}

	return float64(a) / float64(b)
}

// TotalSlotMs sums slot time over stages.
func (p *Plan) TotalSlotMs() int64 {
	if p == nil {
		return 0
	}

	var t int64
	for _, s := range p.Stages {
		t += s.SlotMs
	}

	return t
}

// MaxSlotMs is the largest per-stage slot time (heat-map scale).
func (p *Plan) MaxSlotMs() int64 {
	if p == nil {
		return 0
	}

	var m int64
	for _, s := range p.Stages {
		m = max(m, s.SlotMs)
	}

	return m
}

// StepBytes is the size of the plan's step text: every substep of every
// stage, as kept.
func (p *Plan) StepBytes() int {
	if p == nil {
		return 0
	}

	n := 0

	for _, s := range p.Stages {
		for _, st := range s.Steps {
			for _, sub := range st.Substeps {
				n += len(sub)
			}
		}
	}

	return n
}

// StepText renders a stage's steps as lines ("READ: $1, $2 FROM ...").
func StepText(s Stage) []string {
	out := make([]string, 0, len(s.Steps))
	for _, st := range s.Steps {
		out = append(out, st.Kind+": "+strings.Join(st.Substeps, "; "))
	}

	return out
}
