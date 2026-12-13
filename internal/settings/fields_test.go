package settings

import (
	"reflect"
	"strings"
	"testing"

	"github.com/paulourio/bqlang/bqconfig"
)

func TestParseValueByKind(t *testing.T) {
	for _, tc := range []struct {
		kind   bqconfig.SettingKind
		text   string
		want   any
		remove bool
		err    string
	}{
		{bqconfig.KindInt, " 120 ", int64(120), false, ""},
		{bqconfig.KindInt, "12.5", nil, false, `use a whole number, not "12.5"`},
		{bqconfig.KindFloat, "6.25", 6.25, false, ""},
		{bqconfig.KindFloat, "six", nil, false, "use a number such as 6.25"},
		{KindIntList, "1, 2,,3 ", []int64{1, 2, 3}, false, ""},
		{KindIntList, "1, x", nil, false, `not "x"`},
		{bqconfig.KindStringList, " a , ,b", []string{"a", "b"}, false, ""},
		{bqconfig.KindGlobs, "*.sql", []string{"*.sql"}, false, ""},
		{bqconfig.KindString, "  LOWER_CASE ", "LOWER_CASE", false, ""},
		{bqconfig.KindInt, "   ", nil, true, ""}, // an empty field removes the key
	} {
		got, remove, err := ParseValue(Setting{Kind: tc.kind}, tc.text)

		switch {
		case tc.err != "":
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("%s %q: error %v, want %q", tc.kind, tc.text, err, tc.err)
			}
		case err != nil || remove != tc.remove || !reflect.DeepEqual(got, tc.want):
			t.Errorf("%s %q = %#v, remove %v, %v; want %#v, %v", tc.kind, tc.text, got, remove, err, tc.want, tc.remove)
		}
	}
}

// A value FormatValue shows parses back to itself (lists included).
func TestFormatValueRoundTrips(t *testing.T) {
	for _, tc := range []struct {
		kind  bqconfig.SettingKind
		value any
		text  string
	}{
		{bqconfig.KindInt, int64(80), "80"},
		{KindIntList, []int64{4, 8}, "4, 8"},
		{bqconfig.KindStringList, []string{"a", "b"}, "a, b"},
		{bqconfig.KindString, "x", "x"},
	} {
		text := FormatValue(tc.value)
		if text != tc.text {
			t.Errorf("FormatValue(%#v) = %q, want %q", tc.value, text, tc.text)
		}

		if back, _, err := ParseValue(Setting{Kind: tc.kind}, text); err != nil || !reflect.DeepEqual(back, tc.value) {
			t.Errorf("ParseValue(%q) = %#v, %v; want %#v", text, back, err, tc.value)
		}
	}

	if got := FormatValue([]any{"a", 1}); got != "a, 1" {
		t.Errorf("FormatValue([]any) = %q", got)
	}

	if got := FormatValue(nil); got != "" {
		t.Errorf("FormatValue(nil) = %q", got)
	}
}
