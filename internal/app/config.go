package app

import (
	"github.com/paulourio/bqlang/bqconfig"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/settings"
)

// ApplyConfig sets a query request's job labels and byte limit from the
// .bqlang/config.toml configuration of the query's file (docs/config.md in
// bqlang).
// Labels come from the user file, the billing project and the folder chain;
// the byte limit is the strictest of the request's and the configuration's.
func ApplyConfig(cfg *bqconfig.LoadedConfig, req *bq.QueryRequest) error {
	if cfg == nil {
		return nil
	}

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
	"minimap":                   "minimap.enabled",
	"word_wrap":                 "wordWrap",
	"rulers":                    "rulers",
	"tab_size":                  "tabSize",
	"line_numbers":              "lineNumbers",
	"render_whitespace":         "renderWhitespace",
	"sticky_scroll":             "stickyScroll.enabled",
	"cursor_style":              "cursorStyle",
	"bracket_pair_colorization": "bracketPairColorization.enabled",
}

// EditorOptions maps the [ui.editor] table of the user file to Monaco editor
// options. Every known option is present, with the page's default when the
// key is not set, so removing a line from the file reverts it. Invalid and
// unknown keys are reported as warnings and keep the default.
func EditorOptions(ui map[string]any) (map[string]any, []string) {
	values, warnings := settings.ReadUI(ui, "editor")
	out := map[string]any{}

	for key, v := range values {
		setNested(out, monacoOptions[key], v)
	}

	return out, warnings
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
