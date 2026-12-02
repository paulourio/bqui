package app

import (
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/results"
	"github.com/paulourio/bqui/internal/settings"
)

// [ui.preview] rows accepts 1 to 10,000 (controls at each bound); 0 and
// 10,001 are refused with the range in the warning and give the default.
func TestPreviewRowsSetting(t *testing.T) {
	s, ok := settings.Lookup("ui.preview.rows")
	if !ok {
		t.Fatal("ui.preview.rows is not in the schema")
	}

	for _, tc := range []struct {
		value int64
		want  int
		bad   bool
	}{
		{results.MinPreviewRows - 1, results.DefaultPreviewRows, true},
		{results.MinPreviewRows, results.MinPreviewRows, false},
		{results.MaxPreviewRows, results.MaxPreviewRows, false},
		{results.MaxPreviewRows + 1, results.DefaultPreviewRows, true},
	} {
		if err := s.Validate(tc.value); (err != nil) != tc.bad {
			t.Errorf("Validate(%d) = %v", tc.value, err)
		}

		rows, warnings := PreviewRows(map[string]any{"preview": map[string]any{"rows": tc.value}})
		if rows != tc.want || (len(warnings) > 0) != tc.bad {
			t.Errorf("rows = %d: %d, %q", tc.value, rows, warnings)
		}

		if tc.bad && (len(warnings) == 0 || !strings.Contains(warnings[0], "from 1 to 10000")) {
			t.Errorf("rows = %d: warning %q does not name the range", tc.value, warnings)
		}
	}

	if rows, warnings := PreviewRows(nil); rows != results.DefaultPreviewRows || len(warnings) != 0 {
		t.Errorf("missing: %d, %q", rows, warnings)
	}
}
