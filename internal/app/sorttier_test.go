package app

import (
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
		{"local at the limit", with(func(in *TierInput) { in.Rows, in.Complete = 50_000, true }), Tier{Kind: TierLocal}},
		{"local over the limit, table unknown", with(func(in *TierInput) { in.Rows, in.Complete = 50_001, true }), Tier{Kind: TierProbe}},
		{"fetch then local", with(func(in *TierInput) { in.Rows, in.Total = 1000, 50_000 }), Tier{Kind: TierFetchThenLocal}},
		{"total over local, probed", with(func(in *TierInput) {
			in.Rows, in.Total, in.DestKnown, in.DestRows, in.DestBytes = 1000, 50_001, true, 50_001, 1<<20
		}), Tier{Kind: TierServer}},
		{"server at the row limit", with(func(in *TierInput) {
			in.Rows, in.DestKnown, in.DestRows, in.DestBytes = 10, true, MaxServerSortRows, MaxServerSortBytes-1
		}), Tier{Kind: TierServer}},
		{"server over the rows", with(func(in *TierInput) {
			in.Rows, in.DestKnown, in.DestRows, in.DestBytes = 10, true, MaxServerSortRows+1, 1
		}), Tier{Reason: ReasonServerLimits}},
		{"server at 1 GiB", with(func(in *TierInput) {
			in.Rows, in.DestKnown, in.DestRows, in.DestBytes = 10, true, 10, MaxServerSortBytes
		}), Tier{Reason: ReasonServerLimits}},
		{"expired", with(func(in *TierInput) { in.Rows, in.DestKnown, in.DestGone = 60_000, true, true }), Tier{Reason: ReasonExpired}},
		{"script", with(func(in *TierInput) { in.Rows, in.Dest = 60_000, nil }), Tier{Reason: ReasonNoTable}},
		{"preview", with(func(in *TierInput) { in.Kind, in.Rows, in.Dest = RunKindPreview, 60_000, nil }), Tier{Reason: ReasonPreview}},
		{"array", with(func(in *TierInput) { in.Col.Repeated, in.Complete = true, true }), Tier{}},
		{"geography", with(func(in *TierInput) { in.Col.Type, in.Complete = results.TypeGeography, true }), Tier{Reason: "GEOGRAPHY values have no order"}},
		{"interval: server only", with(func(in *TierInput) {
			in.Col.Type, in.Complete, in.Rows, in.DestKnown, in.DestRows = results.TypeInterval, true, 5, true, 5
		}), Tier{Kind: TierServer}},
	}

	for _, c := range cases {
		if got := SortTier(c.in); got != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}
