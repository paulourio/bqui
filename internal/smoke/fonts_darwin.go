//go:build darwin

package smoke

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/paulourio/bqlang/bqconfig"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/results"
	"github.com/paulourio/bqui/internal/settings"
	"github.com/paulourio/bqui/internal/ui"
)

// Families on every stock Mac (macOS 26 and 27): Menlo is monospaced,
// Skia has fixed-width digits through tnum, Bradley Hand's digits vary.
const (
	fontsMono    = "Menlo"
	fontsTnum    = "Skia"
	fontsVarying = "Bradley Hand"
	fontsMissing = "No Such Family 4f1c"
)

// fontsShown is what the font families reached: the query-data tables,
// a results cell, the results row, and the editor.
type fontsShown struct {
	Results, JSON, Preview string // the tables' families
	Inspector              string // the inspector's row value cell
	Cell                   string // a results cell's font family
	RowHeight, LineHeight  float64
	Editor                 string // Monaco's fontFamily option
	EditorText             string // the family list its text is drawn with
	Bar                    string // the status bar's message
}

type fontsResult struct {
	Set, Varying, Missing, Back fontsShown
	// PickerResults and PickerEditor are the Settings pickers' titles.
	PickerResults, PickerEditor []string
	// ChosenFile and DefaultFile are the user file after choosing Menlo,
	// then the default, in the results picker.
	ChosenFile, DefaultFile string
	Err                     string
}

// fontsFlow sets [ui.editor] and [ui.results] font_family in the user file
// and has the app reread it: Menlo for both, a results family whose
// digits vary, and families that are not installed. Then it reads the
// Settings window's pickers and chooses a family and the default in the
// results picker. It leaves the user file as it found it.
func fontsFlow(s *ui.Shell, dir string) fontsResult {
	var r fontsResult

	user := filepath.Join(dir, "state", bqconfig.FileName)
	saved, readErr := os.ReadFile(user)

	restore := func() {
		if readErr == nil {
			_ = os.WriteFile(user, saved, filePerm) //nolint:gosec // the smoke run's own settings file
		} else {
			_ = os.Remove(user)
		}

		onMain(s.ApplyUserSettings)
	}
	defer restore()

	if run := waitRun(s, func() { s.RunSQL(zoomQuery) }); run == nil || run.Snapshot().State != app.RunDone {
		r.Err = "the query did not finish"

		return r
	}

	onMain(func() { s.SelectTab(ui.TabResults) })

	write := func(editor, results string) bool {
		var b strings.Builder

		if editor != "" {
			b.WriteString("[ui.editor]\nfont_family = \"" + editor + "\"\n")
		}

		if results != "" {
			b.WriteString("[ui.results]\nfont_family = \"" + results + "\"\n")
		}

		if err := os.WriteFile(user, []byte(b.String()), filePerm); err != nil {
			r.Err = err.Error()

			return false
		}

		onMain(s.ApplyUserSettings)

		return true
	}

	steps := []struct {
		editor, results string
		into            *fontsShown
	}{
		{fontsMono, fontsMono, &r.Set},
		{"", fontsVarying, &r.Varying},
		{fontsMissing, fontsMissing, &r.Missing},
	}

	for _, st := range steps {
		if !write(st.editor, st.results) {
			return r
		}

		*st.into = fontsMeasure(s, st.editor)
	}

	if !write("", "") {
		return r
	}

	r.Back = fontsMeasure(s, "")

	fontsPickers(s, &r, user)

	return r
}

// fontsPickers reads the Settings window's font pickers once the family
// scan has filled them, then chooses Menlo and the default in the results
// picker.
func fontsPickers(s *ui.Shell, r *fontsResult, user string) {
	onMain(s.ShowPreferences)
	settingsTab(s, 0)

	titles := func(path string) []string {
		var out []string

		onMain(func() {
			if c := s.SettingsControl(path); c != objc.Nil {
				for _, t := range objc.ArrayItems(objc.Msg(c, "itemTitles")) {
					out = append(out, objc.GoString(t))
				}
			}
		})

		return out
	}

	waitFor(loadTimeout, func() bool { return len(titles(settings.ResultsFontFamily)) > 1 })

	r.PickerResults = titles(settings.ResultsFontFamily)
	r.PickerEditor = titles(settings.EditorFontFamily)

	choose := func(title string) {
		onMain(func() {
			c := s.SettingsControl(settings.ResultsFontFamily)
			if c == objc.Nil {
				return
			}

			objc.Msg(c, "selectItemWithTitle:", objc.String(title))
			objc.Msg(c, "sendAction:to:", objc.Msg(c, "action"), objc.Msg(c, "target"))
		})
	}

	choose(fontsMono)
	r.ChosenFile = readText(user)

	if len(r.PickerResults) > 0 {
		choose(r.PickerResults[0])
	}

	r.DefaultFile = readText(user)

	onMain(func() { objc.Msg(s.PreferencesWindow(), "performClose:", objc.Nil) })
}

// fontsMeasure reads where the families reached, waiting up to loadTimeout
// for Monaco to take editor ("" for the default).
func fontsMeasure(s *ui.Shell, editor string) fontsShown {
	var z fontsShown

	onMain(func() {
		t := s.Results.Table
		z = fontsShown{
			Results:    t.FontFamily(),
			JSON:       s.JSON.Table.FontFamily(),
			Preview:    s.Inspector.PreviewPane().Table.FontFamily(),
			RowHeight:  objc.Send[float64](t.View, "rowHeight"),
			LineHeight: t.LineHeight(),
			Bar:        s.Message().Text,
		}

		// A one-field row in the inspector: its value cell.
		s.Inspector.ShowRow([]results.Field{{Name: "n", Type: "INT64"}}, []any{int64(42)}, 0, "")
		z.Inspector = s.Inspector.ValueFontFamily(0)

		if objc.Send[int64](t.View, "numberOfRows") > 0 && objc.Send[int64](t.View, "numberOfColumns") > 1 {
			cell := objc.Msg(t.View, "viewAtColumn:row:makeIfNecessary:", int64(1), int64(0), true)
			font := objc.Msg(objc.Msg(cell, "textField"), "font")
			z.Cell = objc.GoString(objc.Msg(font, "familyName"))
		}
	})

	// The page puts the family first, before its own list ("bqui mono" is
	// Fira Code).
	want := `"bqui mono"`
	if editor != "" {
		want = `"` + editor + `"`
	}

	deadline := time.Now().Add(loadTimeout)
	for z.Editor, z.EditorText = editorFontFamily(s); !strings.HasPrefix(z.Editor, want) && time.Now().Before(deadline); {
		time.Sleep(pollInterval)
		z.Editor, z.EditorText = editorFontFamily(s)
	}

	return z
}

// editorFontFamily is Monaco's fontFamily option and the family list its
// text is drawn with ("" when the probe fails).
func editorFontFamily(s *ui.Shell) (option, text string) {
	raw, err := s.Editor.ProbeOptions(selfTestTimeout)
	if err != nil {
		return "", ""
	}

	var o struct {
		FontFamily     string `json:"fontFamily"`
		TextFontFamily string `json:"textFontFamily"`
	}

	if json.Unmarshal(raw, &o) != nil {
		return "", ""
	}

	return o.FontFamily, o.TextFontFamily
}

func fontsChecks(rep *Report, r fontsResult) {
	if r.Err != "" {
		rep.check("fonts", false, "%s", r.Err)

		return
	}

	set := r.Set
	rep.check("fonts-results", set.Results == fontsMono && set.JSON == fontsMono && set.Preview == fontsMono &&
		set.Cell == fontsMono && set.Inspector == fontsMono && set.RowHeight >= math.Ceil(set.LineHeight),
		"results %q, JSON %q, preview %q, cell %q, inspector value %q, row %v for a %v line", set.Results, set.JSON,
		set.Preview, set.Cell, set.Inspector, set.RowHeight, set.LineHeight)

	rep.check("fonts-editor", strings.HasPrefix(set.Editor, `"`+fontsMono+`"`) && strings.Contains(set.Editor, "bqui mono") &&
		strings.Contains(set.EditorText, fontsMono),
		"fontFamily %q, text drawn with %q", set.Editor, set.EditorText)

	v := r.Varying
	rep.check("fonts-varying-digits", v.Results == fontsVarying && strings.Contains(v.Bar, "varying widths"),
		"results %q, status %q", v.Results, v.Bar)

	m := r.Missing
	rep.check("fonts-missing", m.Results == "" && m.Cell != "" && m.Cell != fontsMono && strings.Contains(m.Bar, "not installed") &&
		strings.HasPrefix(m.Editor, `"`+fontsMissing+`"`) && strings.Contains(m.Editor, "bqui mono"),
		"results %q (cell %q), status %q, editor %q", m.Results, m.Cell, m.Bar, m.Editor)

	b := r.Back
	rep.check("fonts-default", b.Results == "" && b.JSON == "" && b.Preview == "" && b.Inspector != fontsMono &&
		b.Inspector != "" && strings.HasPrefix(b.Editor, `"bqui mono"`),
		"results %q, JSON %q, inspector value %q, editor %q", b.Results, b.JSON, b.Inspector, b.Editor)

	res, ed := r.PickerResults, r.PickerEditor
	rep.check("fonts-pickers", len(res) > 1 && res[0] == "Default (System)" && slices.Contains(res, fontsMono) &&
		slices.Contains(res, fontsTnum) && !slices.Contains(res, fontsVarying) &&
		len(ed) > 1 && ed[0] == "Default (Fira Code)" && slices.Contains(ed, fontsMono) && !slices.Contains(ed, fontsTnum),
		"results picker %d entries (first %q), editor picker %v", len(res), fontsFirst(res), ed)

	rep.check("fonts-picker-writes", strings.Contains(r.ChosenFile, `font_family = "`+fontsMono+`"`) &&
		!strings.Contains(r.DefaultFile, "font_family"),
		"after Menlo:\n%s\nafter the default:\n%s", r.ChosenFile, r.DefaultFile)
}

func fontsFirst(list []string) string {
	if len(list) == 0 {
		return ""
	}

	return list[0]
}
