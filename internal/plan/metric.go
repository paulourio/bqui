package plan

import "math"

// Metric is a stage measure the execution graph colours nodes by.
type Metric uint8

// Metrics, in the order the graph's Highlight by pull-down lists them.
const (
	MetricSlot Metric = iota
	MetricDuration
	MetricRecordsWritten
	MetricShuffle
	MetricSpilled
)

// Metrics lists every Metric in pull-down order.
var Metrics = []Metric{MetricSlot, MetricDuration, MetricRecordsWritten, MetricShuffle, MetricSpilled}

// Of is stage s's value of m.
func (m Metric) Of(s Stage) int64 {
	switch m {
	case MetricDuration:
		return s.DurationMs()
	case MetricRecordsWritten:
		return s.RecordsWritten
	case MetricShuffle:
		return s.ShuffleBytes
	case MetricSpilled:
		return s.SpilledBytes
	case MetricSlot:
	}

	return s.SlotMs
}

// MaxOf is the largest value of m over the plan's stages (0 for none).
func (p *Plan) MaxOf(m Metric) int64 {
	if p == nil {
		return 0
	}

	var top int64
	for _, s := range p.Stages {
		top = max(top, m.Of(s))
	}

	return top
}

// Share is stage s's value of m over the largest, in [0, 1]; 0 when the
// largest is not positive. It scans the plan: a view that draws every stage takes MaxOf once and
// calls ShareOf.
func (p *Plan) Share(m Metric, s Stage) float64 { return ShareOf(m.Of(s), p.MaxOf(m)) }

// ShareOf is v over top, in [0, 1]; 0 when top is not positive.
func ShareOf(v, top int64) float64 {
	if top <= 0 {
		return 0
	}

	r := float64(v) / float64(top)
	if math.IsNaN(r) || r < 0 {
		return 0
	}

	return min(r, 1)
}
