package ui

import (
	"testing"

	"github.com/paulourio/bqui/internal/results"
)

func TestJSONFitColumns(t *testing.T) {
	for _, tc := range []struct {
		visible float64
		limit   int
		want    int
	}{
		{0, 320, 320},    // not laid out: the setting
		{-1, 320, 320},   // control
		{60, 320, 63},    // 105% of what shows
		{60.9, 320, 63},  // floor of 63.945
		{100, 320, 105},  // a wider panel lays out wider
		{304, 320, 319},  // just under the setting
		{305, 320, 320},  // 320.25: capped by json_width
		{1000, 320, 320}, // control far past the cap
		{20, 320, 40},    // a narrow view keeps the minimum
		{38, 320, 40},    // 39.9 is raised to the minimum
		{39, 320, 40},    // 40.95: at the minimum
		{60, 50, 50},     // a smaller setting caps lower
		{10, results.MinColumns, results.MinColumns},
	} {
		if got := jsonFitColumns(tc.visible, tc.limit); got != tc.want {
			t.Errorf("jsonFitColumns(%v, %d) = %d, want %d", tc.visible, tc.limit, got, tc.want)
		}
	}
}
