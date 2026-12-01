package app

import (
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/results"
)

func TestSortTier(t *testing.T) {
	num := results.Column{Name: "total", Type: results.TypeFloat64}
	dest := &bq.TableRef{Project: "p", Dataset: "_anon", Table: "t"}
	base := TierInput{Kind: RunKindQuery, Col: num, Dest: dest}

	with := func(f func(*TierInput)) TierInput {
		in := base
		f(&in)

		return in
	}

	cases := []struct {
		name string
		in   TierInput
		want Tier
	}{
		{"local at the limit", with(func(in *TierInput) { in.Rows, in.Complete = 500_000, true }), Tier{Kind: TierLocal}},
		{"local over the limit, table unknown", with(func(in *TierInput) { in.Rows, in.Complete = 500_001, true }), Tier{Kind: TierProbe}},
		{"fetch then local", with(func(in *TierInput) { in.Rows, in.Total = 1000, 500_000 }), Tier{Kind: TierFetchThenLocal}},
		{"a pane's own local limit", with(func(in *TierInput) { in.Rows, in.Complete, in.LocalRows = 60_000, true, 50_000 }), Tier{Kind: TierProbe}},
		{"total over local, probed", with(func(in *TierInput) {
			in.Rows, in.Total, in.DestKnown, in.DestRows, in.DestBytes = 1000, 500_001, true, 500_001, 1<<20
		}), Tier{Kind: TierServer}},
		{"server at the row limit", with(func(in *TierInput) {
			in.Rows, in.DestKnown, in.DestRows, in.DestBytes = 10, true, MaxServerSortRows, 1
		}), Tier{Kind: TierServer}},
		{"server over the rows", with(func(in *TierInput) {
			in.Rows, in.DestKnown, in.DestRows, in.DestBytes = 10, true, MaxServerSortRows+1, 1
		}), Tier{Reason: ReasonServerLimits}},
		{"server over 1 GiB: asked at the dry run, not refused", with(func(in *TierInput) {
			in.Rows, in.DestKnown, in.DestRows, in.DestBytes = 10, true, 10, 5<<30
		}), Tier{Kind: TierServer}},
		{"expired", with(func(in *TierInput) { in.Rows, in.DestKnown, in.DestGone = 60_000, true, true }), Tier{Reason: ReasonExpired}},
		{"script", with(func(in *TierInput) { in.Rows, in.Dest = 60_000, nil }), Tier{Reason: ReasonNoTable}},
		{"preview", with(func(in *TierInput) { in.Kind, in.Rows, in.Dest = RunKindPreview, 60_000, nil }), Tier{Reason: ReasonPreview}},
		{"array", with(func(in *TierInput) { in.Col.Repeated, in.Complete = true, true }), Tier{}},
		{"geography", with(func(in *TierInput) { in.Col.Type, in.Complete = results.TypeGeography, true }), Tier{Reason: "GEOGRAPHY values have no order"}},
		{"interval: server only", with(func(in *TierInput) {
			in.Col.Type, in.Complete, in.Rows, in.DestKnown, in.DestRows = results.TypeInterval, true, 5, true, 5
		}), Tier{Kind: TierServer}},
	}

	// The reasons name the limits in force.
	if !strings.Contains(ReasonNoTable, "500,000") || !strings.Contains(ReasonServerLimits, "10,000,000") ||
		!strings.Contains(ErrResultExpired.Error(), "the result table expired; sorting needs the rows on this Mac (at most 500,000)") {
		t.Errorf("reasons: %q, %q, %q", ReasonNoTable, ReasonServerLimits, ErrResultExpired)
	}

	for _, c := range cases {
		if got := SortTier(c.in); got != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}
