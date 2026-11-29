package app

import (
	"fmt"
	"maps"
	"slices"

	"github.com/paulourio/bqlang/bqconfig"

	"github.com/paulourio/bqui/internal/bq"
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

// editorOption maps one [ui.editor] key to a Monaco option.
type editorOption struct {
	key     string // [ui.editor] key
	monaco  string // Monaco option path, dotted for nested options
	def     any    // the page's default, restored when the key is removed
	convert func(v any) (any, error)
}

var editorOptions = []editorOption{
	{"minimap", "minimap.enabled", true, asBool},
	{"word_wrap", "wordWrap", "off", oneOf("off", "on", "bounded")},
	{"rulers", "rulers", []int{}, asInts},
	{"tab_size", "tabSize", 2, intRange(1, 16)},
	{"line_numbers", "lineNumbers", "on", oneOf("on", "off", "relative")},
	{"render_whitespace", "renderWhitespace", "selection", oneOf("none", "boundary", "selection", "trailing", "all")},
	{"sticky_scroll", "stickyScroll.enabled", false, asBool},
	{"cursor_style", "cursorStyle", "line", oneOf("line", "block", "underline", "line-thin", "block-outline", "underline-thin")},
	{"bracket_pair_colorization", "bracketPairColorization.enabled", true, asBool},
	// Autocomplete: the completion list from bqpls while typing. The
	// defaults are Monaco's own.
	{"suggest_as_you_type", "quickSuggestions", quickSuggestionsDefault, asQuickSuggestions},
	{"suggest_delay", "quickSuggestionsDelay", 10, intRange(0, 2000)},
}

// quickSuggestionsDefault is Monaco's: suggestions in code, not in
// comments or strings.
var quickSuggestionsDefault = map[string]any{"other": "on", "comments": "off", "strings": "off"}

// asQuickSuggestions maps suggest_as_you_type: true keeps Monaco's
// default, false turns the list off until Ctrl-Space asks for it.
func asQuickSuggestions(v any) (any, error) {
	b, ok := v.(bool)
	if !ok {
		return nil, fmt.Errorf("use true or false, not %v", v)
	}

	if b {
		return quickSuggestionsDefault, nil
	}

	return false, nil
}

// EditorOptions maps the [ui.editor] table of the user file to Monaco editor
// options. Every known option is present, with the page's default when the
// key is not set, so removing a line from the file reverts it. Invalid and
// unknown keys are reported as warnings and keep the default.
func EditorOptions(ui map[string]any) (map[string]any, []string) {
	table, _ := ui["editor"].(map[string]any)
	out := map[string]any{}

	var warnings []string

	for _, o := range editorOptions {
		v := o.def

		if raw, ok := table[o.key]; ok {
			conv, err := o.convert(raw)
			if err != nil {
				warnings = append(warnings, fmt.Sprintf("[ui.editor] %s: %v", o.key, err))
			} else {
				v = conv
			}
		}

		setNested(out, o.monaco, v)
	}

	for _, k := range slices.Sorted(maps.Keys(table)) {
		if !slices.ContainsFunc(editorOptions, func(o editorOption) bool { return o.key == k }) {
			warnings = append(warnings, fmt.Sprintf("[ui.editor] %s: unknown option", k))
		}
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

func asBool(v any) (any, error) {
	b, ok := v.(bool)
	if !ok {
		return nil, fmt.Errorf("use true or false, not %v", v)
	}

	return b, nil
}

func oneOf(values ...string) func(any) (any, error) {
	return func(v any) (any, error) {
		s, ok := v.(string)
		if !ok || !slices.Contains(values, s) {
			return nil, fmt.Errorf("use one of %q, not %v", values, v)
		}

		return s, nil
	}
}

func intRange(lo, hi int64) func(any) (any, error) {
	return func(v any) (any, error) {
		n, ok := v.(int64)
		if !ok || n < lo || n > hi {
			return nil, fmt.Errorf("use a whole number from %d to %d, not %v", lo, hi, v)
		}

		return int(n), nil
	}
}

func asInts(v any) (any, error) {
	list, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("use a list of columns such as [80, 120], not %v", v)
	}

	out := make([]int, 0, len(list))

	for _, item := range list {
		n, ok := item.(int64)
		if !ok || n < 1 || n > 1000 {
			return nil, fmt.Errorf("column %v: use whole numbers from 1 to 1000", item)
		}

		out = append(out, int(n))
	}

	return out, nil
}
