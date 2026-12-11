package results

import "testing"

func TestFormatCivil(t *testing.T) {
	for _, tc := range []struct{ typ, text string }{
		{TypeDate, "0001-01-01"},
		{TypeDate, "9999-12-31"},
		{TypeDatetime, "2024-12-10T08:30:00"},
		{TypeDatetime, "2024-12-10T08:30:00.5"},
		{TypeTime, "00:00:00"},
		{TypeTime, "23:59:59.999999"},
	} {
		v, ok := ParseCivil(tc.typ, tc.text)
		if !ok {
			t.Fatalf("ParseCivil(%s, %q) failed", tc.typ, tc.text)
		}

		if got, ok := FormatCivil(tc.typ, v); !ok || got != tc.text {
			t.Errorf("FormatCivil(%s) = %q, %v; want %q", tc.typ, got, ok, tc.text)
		}
	}

	v, _ := ParseCivil(TypeDate, "2024-12-10")

	for _, typ := range []string{TypeTimestamp, "INT64"} {
		if got, ok := FormatCivil(typ, v); ok {
			t.Errorf("FormatCivil(%s) = %q, true; want false", typ, got)
		}
	}
}
