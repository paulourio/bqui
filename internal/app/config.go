package app

import (
	"strings"

	"github.com/paulourio/bqlang/bqconfig"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/settings"
)

// ConfigScope is where a run's SQL comes from, for ApplyConfig.
type ConfigScope struct {
	Workbook string // the query's workbook ("" for none), for its label
	// Doc is the document the SQL was taken from ("" when the SQL is all
	// of it) and Origin where the SQL starts in Doc. An empty SQL with a
	// Doc takes only Doc's file-wide directives (a server sort's job).
	Doc    string
	Origin RunOrigin
}

// ApplyConfig sets a query request's job labels and byte limit from the
// .bqlang/config.toml configuration of the query's file and the -- bqlang:
// directives that govern its SQL (docs/config.md in bqlang; directiveConfig),
// then bqui's automatic labels (addAutoLabels) unless [ui.labels]
// automatic is off. scope says where the SQL comes from and its workbook.
// Labels come from the user file, the billing project, the folder chain
// and the directives; the byte limit is the strictest of the request's and
// the configuration's after the directives. A label the request already
// holds keeps its value.
func ApplyConfig(cfg *bqconfig.LoadedConfig, req *bq.QueryRequest, scope ConfigScope) error {
	var ui map[string]any

	if cfg != nil {
		cfg = directiveConfig(cfg, req.SQL, scope)
		// A cost.max_bytes_billed directive overrides the configured cap,
		// raising or lowering it, as bqlang resolves it (docs/config.md
		// §9): "0" or "" is no cap, and a value bqlang cannot read leaves
		// the cap as configured.
		limit := cfg.MaxBytesBilled

		labels, _, err := cfg.Labels.For(req.Project)
		if err != nil {
			return err
		}

		if len(labels) > 0 {
			if req.Labels == nil {
				req.Labels = make(map[string]string, len(labels))
			}

			for k, v := range labels {
				if _, set := req.Labels[k]; !set {
					req.Labels[k] = v
				}
			}
		}

		req.MaxBytesBilled = strictestLimit(req.MaxBytesBilled, limit)
		ui = cfg.UI
	}

	if on, _ := AutoLabels(ui); on {
		req.Labels = addAutoLabels(req.Labels, scope.Workbook)
	}

	return nil
}

// directiveConfig is cfg under the -- bqlang: directives that govern sql:
// the document's file-wide ones, and a statement's own when sql is one
// statement (bqlang docs/config.md §9). SQL that starts with a
// statement's leading comments, its directive block included, counts as
// that statement. When Origin does not place sql in Doc (a stale
// position, or SQL that is not Doc's, such as a session's end), Doc's
// file-wide directives still apply, under sql's own. Directive problems
// are left to bqls, which reports them as BQL004.
func directiveConfig(cfg *bqconfig.LoadedConfig, sql string, scope ConfigScope) *bqconfig.LoadedConfig {
	src, start := sql, 0

	if scope.Doc != "" {
		if off, ok := OffsetAt(scope.Doc, scope.Origin.Line, scope.Origin.Character); ok && strings.HasPrefix(scope.Doc[off:], sql) {
			src, start = scope.Doc, off
		} else {
			cfg = cfg.ResolveDirectives(scope.Doc).File
		}
	}

	ov := cfg.ResolveDirectives(src)
	first := start + leadingComments(sql)

	if i := ov.StatementAtOffset(first); sql != "" && i >= 0 && i == ov.StatementAtOffset(start+len(sql)-1) {
		return ov.ForStatement(i)
	}

	return ov.File
}

// leadingComments is the length of the blanks and comments (--, # and
// /* */) sql starts with; len(sql) when it holds nothing else.
func leadingComments(sql string) int {
	i := 0

	for i < len(sql) {
		switch {
		case strings.ContainsRune(" \t\r\n", rune(sql[i])):
			i++
		case strings.HasPrefix(sql[i:], "--") || sql[i] == '#':
			end := strings.IndexByte(sql[i:], '\n')
			if end < 0 {
				return len(sql)
			}

			i += end + 1
		case strings.HasPrefix(sql[i:], "/*"):
			end := strings.Index(sql[i+2:], "*/")
			if end < 0 {
				return len(sql)
			}

			i += 2 + end + 2
		default:
			return i
		}
	}

	return i
}

func strictestLimit(a, b int64) int64 {
	switch {
	case a <= 0:
		return b
	case b <= 0:
		return a
	default:
		return min(a, b)
	}
}

// monacoOptions maps each [ui.editor] key to its Monaco option path,
// dotted for nested options. settings.UI describes the keys.
var monacoOptions = map[string]string{
	// The family's name; the page puts it before its own font list, so ""
	// and a family that is not installed show Fira Code.
	"font_family":               "fontFamily",
	"minimap":                   "minimap.enabled",
	"word_wrap":                 "wordWrap",
	"rulers":                    "rulers",
	"tab_size":                  "tabSize",
	"line_numbers":              "lineNumbers",
	"render_whitespace":         "renderWhitespace",
	"sticky_scroll":             "stickyScroll.enabled",
	"cursor_style":              "cursorStyle",
	"cursor_blinking":           "cursorBlinking",
	"bracket_pair_colorization": "bracketPairColorization.enabled",
	"hover":                     "hover.enabled",
	"suggest_as_you_type":       "quickSuggestions",
	"suggest_delay":             "quickSuggestionsDelay",
	// Not a Monaco option: the page's alignment while typing
	// (bqui-align.js) reads it from setOptions.
	"align_on_type": "bquiAlignOnType",
	// Not a Monaco option: the editor trims trailing spaces and tabs on Save.
	"trim_trailing_whitespace": "bquiTrimTrailingWhitespace",
}

// quickSuggestionsDefault is Monaco's: suggestions in code, not in
// comments or strings.
var quickSuggestionsDefault = map[string]any{"other": "on", "comments": "off", "strings": "off"}

// monacoValues turns a [ui.editor] value into the Monaco option's value
// where the two differ; other keys pass through.
var monacoValues = map[string]func(any) any{
	// Monaco's hover.enabled accepts "on", "off" or "onKeyboardModifier",
	// not a boolean: false turns mouse hover off while Show Hover (⌃J)
	// still opens the popup at the cursor.
	"hover": func(v any) any {
		if on, _ := v.(bool); on {
			return "on"
		}

		return "off"
	},
	// true keeps Monaco's default; false turns the list off until
	// Ctrl-Space asks for it.
	"suggest_as_you_type": func(v any) any {
		if on, _ := v.(bool); on {
			return quickSuggestionsDefault
		}

		return false
	},
}

// EditorOptions maps the [ui.editor] table of the user file to Monaco editor
// options. Every known option is present, with the page's default when the
// key is not set, so removing a line from the file reverts it. Invalid and
// unknown keys are reported as warnings and keep the default.
func EditorOptions(ui map[string]any) (map[string]any, []string) {
	values, warnings := settings.ReadUI(ui, "editor")
	out := map[string]any{}

	for key, v := range values {
		if conv, ok := monacoValues[key]; ok {
			v = conv(v)
		}

		setNested(out, monacoOptions[key], v)
	}

	completion, cw := settings.ReadUI(ui, "completion")
	out["bquiCompletion"] = completion
	warnings = append(warnings, cw...)

	vimCfg, vw := VimSettings(ui)
	out["bquiVim"] = vimCfg
	warnings = append(warnings, vw...)

	return out, warnings
}

// TrimTrailingWhitespace reports [ui.editor] trim_trailing_whitespace
// (default true). Warnings for [ui.editor] come with EditorOptions.
func TrimTrailingWhitespace(ui map[string]any) bool {
	values, _ := settings.ReadUI(ui, "editor")
	if on, ok := values["trim_trailing_whitespace"].(bool); ok {
		return on
	}

	return true
}

func setNested(m map[string]any, path string, v any) {
	for i := range len(path) {
		if path[i] != '.' {
			continue
		}

		sub, ok := m[path[:i]].(map[string]any)
		if !ok {
			sub = map[string]any{}
			m[path[:i]] = sub
		}

		setNested(sub, path[i+1:], v)

		return
	}

	m[path] = v
}
