package app

import (
	"testing"

	"github.com/paulourio/bqui/internal/bq"
)

func TestResortLabel(t *testing.T) {
	cases := map[string]string{
		ResortSQL(bq.JobRef{Project: "example.com:p", Location: "EU", JobID: "j1"}, resortTable("1"), resortTotal, false): "Re-sort of j1 by total ▲",
		"-- bqui: re-sort of job p:US.j by total":                  "", // truncated (control)
		"-- bqui: something else\nSELECT 1":                        "", // a user's comment
		"SELECT 1":                                                 "",
		"-- bqui: re-sort of job p:US.j by a.b SIDEWAYS\nSELECT 1": "",
	}

	for sql, want := range cases {
		if got, ok := ResortLabel(sql); got != want || ok != (want != "") {
			t.Errorf("%q: %q %v, want %q", sql, got, ok, want)
		}
	}
}
