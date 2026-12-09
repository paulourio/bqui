package app

import (
	"github.com/paulourio/bqlang/bqconfig"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/settings"
)

// ApplyConfig sets a query request's job labels and byte limit from the
// .bqlang/config.toml configuration of the query's file (docs/config.md in
// bqlang), then bqui's automatic labels (addAutoLabels) unless
// [ui.labels] automatic is off. workbook is the query's workbook, "" for
// a job that runs no library query.
// Labels come from the user file, the billing project and the folder chain;
// the byte limit is the strictest of the request's and the configuration's.
// A label the request already holds keeps its value.
func ApplyConfig(cfg *bqconfig.LoadedConfig, req *bq.QueryRequest, workbook string) error {
	var ui map[string]any

	if cfg != nil {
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

		req.MaxBytesBilled = strictestLimit(req.MaxBytesBilled, cfg.MaxBytesBilled)
		ui = cfg.UI
	}

	if on, _ := AutoLabels(ui); on {
		req.Labels = addAutoLabels(req.Labels, workbook)
	}

	return nil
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
	"bracket_pair_colorization": "bracketPairColorization.enabled",
	"hover":                     "hover.enabled",
	"suggest_as_you_type":       "quickSuggestions",
	"suggest_delay":             "quickSuggestionsDelay",
	// Not a Monaco option: the page's alignment while typing
	// (bqui-align.js) reads it from setOptions.
	"align_on_type": "bquiAlignOnType",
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

	return out, append(warnings, cw...)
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
