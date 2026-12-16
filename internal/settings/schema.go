// Package settings is the model behind the Settings window: the list of
// configuration keys, the rows a level's file shows, and the write path that
// edits one key of a config.toml without losing comments. It holds no AppKit
// code.
package settings

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/paulourio/bqlang/bqconfig"

	"github.com/paulourio/bqui/internal/compose"
	"github.com/paulourio/bqui/internal/results"
	"github.com/paulourio/bqui/internal/store"
	"github.com/paulourio/bqui/internal/theme"
	"github.com/paulourio/bqui/internal/vimnav"
)

// KindIntList is a [ui] kind bqconfig does not have: a list of whole numbers,
// such as the editor's rulers.
const KindIntList bqconfig.SettingKind = "int_list"

// Setting is one key the Settings window lists: a bqconfig key of [format],
// [lint], [cost] or the labels, or one of bqui's [ui] keys.
type Setting struct {
	bqconfig.Setting

	// UserOnly marks the [ui] keys, which only the user file supplies.
	UserOnly bool
	// Max is the largest accepted number, when there is one.
	Max *float64

	// convert checks a [ui] value and returns it in the form bqui uses
	// (int, []int, string or bool); nil for bqconfig keys.
	convert func(v any) (any, error)
	// enumFrom, when set, lists an enum's values from the tab's own file
	// (the Compose agents it defines).
	enumFrom func(own map[string]any) []string
	// docValues, when set, is the doc's Values column.
	docValues string
	// defaultTitle, when set, names the default: the Settings window's
	// entry for an enum's "" and the doc's Default column.
	defaultTitle string
	// fontList, for a font_family key, selects its app list (fontLists).
	fontList func() func() []string
}

// Validate checks a value as a TOML file would hold it (bool, int64,
// float64, string, []any or []string) and returns the decoder's message.
func (s Setting) Validate(v any) error {
	if s.convert != nil {
		_, err := s.convert(v)

		return err
	}

	return s.Setting.Validate(v)
}

// Convert checks a [ui] value and returns it in the form bqui applies; for a
// bqconfig key it only validates and returns v.
func (s Setting) Convert(v any) (any, error) {
	if s.convert != nil {
		return s.convert(v)
	}

	return v, s.Setting.Validate(v)
}

// Editable reports whether the window has a control for the key; the
// others are edited in the TOML view.
func (s Setting) Editable() bool {
	return s.Kind != bqconfig.KindComplex && s.Combine != bqconfig.CombineFile
}

// Section names the group the window lists a key under: the first segment
// of its path ("format", "labels"), the first two for [ui] keys
// ("ui.editor"), and "" for the keys about the file itself (extends,
// unset).
func (s Setting) Section() string {
	parts := strings.Split(s.Path, ".")

	switch {
	case len(parts) > 2 && parts[0] == "ui":
		return parts[0] + "." + parts[1]
	case s.Combine == bqconfig.CombineFile:
		return ""
	default:
		return parts[0]
	}
}

// All returns every key the window lists: bqconfig's in file order, then
// bqui's [ui] keys.
func All() []Setting {
	schema := bqconfig.Schema()
	out := make([]Setting, 0, len(schema)+len(uiSettings))

	for _, s := range schema {
		out = append(out, Setting{Setting: s})
	}

	return append(out, UI()...)
}

// UI returns bqui's [ui] keys, the single description of what the user
// file's [ui] table accepts (docs/settings.md is generated from it).
func UI() []Setting { return slices.Clone(uiSettings) }

// Lookup returns the setting at a dotted path.
func Lookup(path string) (Setting, bool) {
	for _, s := range All() {
		if s.Path == path {
			return s, true
		}
	}

	return Setting{}, false
}

const (
	maxRulerColumn = 1000
	maxTabSize     = 16
	// Monaco's own default and a bound past which suggestions feel broken.
	defaultSuggestDelay = 10
	maxSuggestDelay     = 2000
)

// uiSettings are bqui's [ui] keys: its own and Compose's.
var uiSettings = append(slices.Clone(coreUISettings), composeSettings()...)

var coreUISettings = []Setting{
	{
		Path: "ui.appearance.font_size", Title: "Font Size",
		Description: "Points of the interface text: sidebar, tabs, tables and labels. The editor and the grids follow it unless the theme sets their sizes; zoom (⌘+, ⌘−) adds to it.",
		Kind:        bqconfig.KindInt, Default: int64(theme.DefaultUIFontSize),
		Min: new(float64(theme.MinUIFontSize)), Max: new(float64(theme.MaxUIFontSize)),
		Combine: bqconfig.CombineNearest, UserOnly: true,
		convert: intRange(int64(theme.MinUIFontSize), int64(theme.MaxUIFontSize)),
	},
	uiKey("ui.appearance.zebra_rows", "Zebra Rows", "Alternate row backgrounds in data tables, including query results and table previews, where each record takes one band across its nested lines.",
		bqconfig.KindBool, true, nil, asBool),
	uiKey("ui.appearance.icon", "App Icon",
		"Application icon in the Dock and app switcher: switch to the Christmas capybara in December (auto), or keep the default or christmas icon.",
		bqconfig.KindEnum, "auto", []string{"auto", "default", "christmas"}, oneOf("auto", "default", "christmas")),
	{
		Path: "ui.folders.extensions", Title: "Query File Extensions",
		Description: "File extensions the Folders section lists as queries. " +
			"A new query takes the first one; a renamed or moved query keeps its own. Folders holding none of them are left out. " +
			"Matching is case-sensitive.",
		Kind: bqconfig.KindStringList, Default: store.DefaultQueryExts(), Combine: bqconfig.CombineNearest,
		UserOnly: true, convert: asQueryExts,
		docValues: fmt.Sprintf("list of at most %d extensions, such as `[\".sql\", \".bql\"]`", store.MaxQueryExts),
	},
	fontFamilySetting(EditorFontFamily, "Editor Font Family",
		"Font family of the query editor: the name of an installed family. The Settings list offers the monospaced ones. "+
			"A family that is not installed falls back to Fira Code, with a warning.",
		"Default (Fira Code)", func() func() []string { return fontLists.editor }),
	uiKey("ui.editor.minimap", "Minimap", "Show a narrow overview of the query beside the editor.",
		bqconfig.KindBool, true, nil, asBool),
	uiKey("ui.editor.word_wrap", "Word Wrap", "How long lines wrap in the query editor: off, at the window edge (on), or at the editor's own width limit (bounded), which is not [format] Line Width.",
		bqconfig.KindEnum, "off", []string{"off", "on", "bounded"}, oneOf("off", "on", "bounded")),
	{
		Path: "ui.editor.rulers", Title: "Rulers", Description: "Columns at which the editor draws vertical guide lines.",
		Kind: KindIntList, Default: []int64{}, Min: new(float64(1)), Combine: bqconfig.CombineNearest,
		UserOnly: true, Max: new(float64(maxRulerColumn)), convert: asInts,
	},
	{
		Path: "ui.editor.tab_size", Title: "Tab Size", Description: "Spaces the Tab key inserts and a tab character spans. The SQL's own indentation is [format] Indentation, which this does not change.",
		Kind: bqconfig.KindInt, Default: int64(2), Min: new(float64(1)), Combine: bqconfig.CombineNearest,
		UserOnly: true, Max: new(float64(maxTabSize)), convert: intRange(1, maxTabSize),
	},
	uiKey("ui.editor.line_numbers", "Line Numbers", "Line numbers in the gutter: absolute (on), none (off), or counted from the cursor (relative).",
		bqconfig.KindEnum, "on", []string{"on", "off", "relative"}, oneOf("on", "off", "relative")),
	uiKey("ui.editor.render_whitespace", "Render Whitespace", "Which spaces and tabs the editor draws as dots and arrows.",
		bqconfig.KindEnum, "selection", []string{"none", "boundary", "selection", "trailing", "all"},
		oneOf("none", "boundary", "selection", "trailing", "all")),
	uiKey("ui.editor.sticky_scroll", "Sticky Scroll", "Keep the enclosing statement's first lines at the top while scrolling through it.",
		bqconfig.KindBool, false, nil, asBool),
	uiKey("ui.editor.cursor_style", "Cursor Style", "Shape of the text cursor.",
		bqconfig.KindEnum, "line", []string{"line", "block", "underline", "line-thin", "block-outline", "underline-thin"},
		oneOf("line", "block", "underline", "line-thin", "block-outline", "underline-thin")),
	uiKey("ui.editor.cursor_blinking", "Cursor Blinking", "Animation style of the text cursor. Vim Normal, Visual and Replace modes always use a steady cursor.",
		bqconfig.KindEnum, "blink", []string{"blink", "smooth", "phase", "expand", "solid"},
		oneOf("blink", "smooth", "phase", "expand", "solid")),
	uiKey("ui.editor.bracket_pair_colorization", "Bracket Pair Colors", "Color matching brackets by nesting depth.",
		bqconfig.KindBool, true, nil, asBool),
	uiKey("ui.editor.hover", "Hover",
		"Show type, documentation and diagnostic popups when the pointer rests over the query; when off, ⌃J still shows them at the cursor.",
		bqconfig.KindBool, true, nil, asBool),
	uiKey("ui.editor.suggest_as_you_type", "Suggest as You Type",
		"Open the completion list while typing; when off, Ctrl-Space still opens it.",
		bqconfig.KindBool, true, nil, asBool),
	{
		Path: "ui.editor.suggest_delay", Title: "Suggest Delay", Description: "Milliseconds of typing pause before the completion list opens.",
		Kind: bqconfig.KindInt, Default: int64(defaultSuggestDelay), Min: new(float64(0)), Combine: bqconfig.CombineNearest,
		UserOnly: true, Max: new(float64(maxSuggestDelay)), convert: intRange(0, maxSuggestDelay),
	},
	uiKey("ui.editor.align_on_type", "Align While Typing",
		"Line up new lines and clause keywords the way Format does, as you type: Enter, a line's first word, ) and ;. "+
			"Backspace and Tab in a line's indentation move between its alignment columns. The project's format settings apply.",
		bqconfig.KindBool, true, nil, asBool),
	uiKey("ui.editor.trim_trailing_whitespace", "Trim Trailing Whitespace",
		"Remove trailing spaces and tabs from each line on Save (⌘S, Save As, or Vim :w). Background autosaves leave the text as typed.",
		bqconfig.KindBool, true, nil, asBool),
	uiKey("ui.vim.editor", "Editor Vim Mode",
		"Modal Vim editing in the SQL editor: Normal, Insert and Visual modes, multi-cursor motions, operators, search and Ex commands.",
		bqconfig.KindBool, false, nil, asBool),
	uiKey("ui.vim.navigation", "Interface Navigation",
		"Vimium-style keyboard navigation across the sidebar, tabs, tables and inspector: hjkl motions, pane switching (⌃H/J/K/L, ⌃W), quick return to editor (e, Esc), tab cycling (gt/gT) and link hints (f outside text fields, <leader>f in the editor, ⌃; anywhere).",
		bqconfig.KindBool, false, nil, asBool),
	{
		Path: "ui.vim.hint_chars", Title: "Hint Characters",
		Description: "Alphabet for Vimium and Hop hint badges: 4 to 26 unique lowercase ASCII letters (a-z). Digits are left out so numeric counts stay unambiguous.",
		Kind:        bqconfig.KindString, Default: vimnav.DefaultHintChars, Combine: bqconfig.CombineNearest,
		UserOnly: true, convert: asHintChars,
		docValues: fmt.Sprintf("%d to %d unique ASCII letters a-z, such as `%q`", vimnav.MinHintChars, vimnav.MaxHintChars, vimnav.DefaultHintChars),
	},
	{
		Path: "ui.vim.leader", Title: "Leader Key",
		Description: "Leader key in the SQL editor for system clipboard (<leader>y, <leader>p), Hop motions (<leader>h) and GUI hints (<leader>f). Use \" \" or \"space\" for Space.",
		Kind:        bqconfig.KindString, Default: vimnav.DefaultLeader, Combine: bqconfig.CombineNearest,
		UserOnly: true, convert: asVimLeader,
		docValues: "`\" \"` (`\"space\"`) or any single printable non-digit ASCII character",
	},
	uiKey("ui.completion.bqpls", "Local Ghost Text", "Show suggestions from the local SQL language server while typing, unless AI Ghost Text is off.",
		bqconfig.KindEnum, "automatic", []string{"automatic", "off"}, oneOf("automatic", "off")),
	uiKey("ui.completion.ai", "AI Ghost Text", "Ask the AI source with ⌃\\ (on_request), also after a typing pause when local ghost text has nothing (automatic), "+
		"or never; off also hides local ghost text.",
		bqconfig.KindEnum, "on_request", []string{"off", "on_request", "automatic"}, oneOf("off", "on_request", "automatic")),
	uiKey("ui.completion.ai_source", "AI Source",
		"Who writes AI ghost text: the Compose agent, with the GoogleSQL guide and multi-line answers (compose), or Kiro's autocomplete API, "+
			"faster but with 10,240 characters of context (kiro_api).",
		bqconfig.KindEnum, "compose", []string{"compose", "kiro_api"}, oneOf("compose", "kiro_api")),
	{
		Path: "ui.completion.match", Title: "Completion Matching",
		Description: "How the suggestion list matches what you typed, in priority order: prefix (the name starts with it), " +
			"substring (the name contains it) and fuzzy (the name contains its characters in order). " +
			"Suggestions that match an earlier mode come first; a mode left out of the list matches nothing.",
		Kind: bqconfig.KindStringList, Default: []string{"prefix", "substring", "fuzzy"}, Combine: bqconfig.CombineNearest,
		UserOnly: true, convert: asMatchModes,
		docValues: "list of `\"prefix\"`, `\"substring\"` and `\"fuzzy\"`, in priority order",
	},
	completionDelay("bqpls_delay", "Local Completion Delay", "asking the local language server", "150ms", 0, 2*time.Second),
	completionDelay("ai_delay", "AI Completion Delay", "asking Kiro's autocomplete API in automatic mode", "300ms", 100*time.Millisecond, 5*time.Second),
	completionDelay("agent_delay", "Agent Completion Delay",
		"asking the Compose agent in automatic mode, longer since each request spends agent credits", "1s", 500*time.Millisecond, 10*time.Second),
	fontFamilySetting(ResultsFontFamily, "Results Font Family",
		"Font family of query data: the results grid, the JSON view, table previews and the inspector's row values. "+
			"The Settings list offers the families whose digits have one width, so numbers line up. "+
			"A family that is not installed falls back to the system font, with a warning. "+
			"A family whose digits vary is used, with a warning that numbers may not line up.",
		"Default (System)", func() func() []string { return fontLists.results }),
	uiKey("ui.results.spill_limit", "Spill Limit", "Largest spill file one big result may write to disk.",
		bqconfig.KindSize, nil, nil, asSize),
	{
		Path: "ui.results.json_width", Title: "JSON Width",
		Description: "Widest line, in characters, of a row's JSON in the inspector, which lays rows out 5% wider than it shows and scrolls sideways past its edge; " +
			"the line width of Copy ▸ Row as Indented JSON in Results and Copy Row as Indented JSON in JSON.",
		Kind: bqconfig.KindInt, Default: int64(results.DefaultColumns), Min: new(float64(results.MinColumns)),
		Combine: bqconfig.CombineNearest, UserOnly: true, Max: new(float64(results.MaxColumns)),
		convert: intRange(results.MinColumns, results.MaxColumns),
	},
	uiKey("ui.results.sort_edits_query", "Sort Edits the Query",
		"Whether sorting a result column also writes that order into the query's ORDER BY, so the next run comes back sorted: "+
			"always, only for sorts that run a job on the server (sort-jobs), or never.",
		bqconfig.KindEnum, "always", []string{"always", "sort-jobs", "never"}, oneOf("always", "sort-jobs", "never")),
	{
		Path: "ui.preview.rows", Title: "Preview Rows",
		Description: "Rows a table or view preview shows; a view's preview query asks for as many.",
		Kind:        bqconfig.KindInt, Default: int64(results.DefaultPreviewRows), Min: new(float64(results.MinPreviewRows)),
		Combine: bqconfig.CombineNearest, UserOnly: true, Max: new(float64(results.MaxPreviewRows)),
		convert: intRange(results.MinPreviewRows, results.MaxPreviewRows),
	},
	uiKey("ui.lineage.enabled", "Lineage",
		"Show the Lineage tab and window, drawn from the query's SQL alone. "+
			"Experimental: false removes them and parses nothing for them.",
		bqconfig.KindBool, true, nil, asBool),
	uiKey("ui.catalog.index", "Index the Catalog",
		"Keep a local index of the projects, datasets and tables you can reach, so the explorer's filter finds tables in projects and datasets you have not opened. "+
			"It refreshes in the background with BigQuery list calls, at most 3 a second and 2 at a time, and only while the BigQuery API is enabled for the editor (bigquery_api_enabled).",
		bqconfig.KindBool, true, nil, asBool),
	uiKey("ui.catalog.information_schema", "Load Regions with INFORMATION_SCHEMA",
		"Also load the tables of a whole region with one INFORMATION_SCHEMA.TABLES query, in the billing project, when many datasets there need refreshing, "+
			"and read every table's partitioning and clustering columns from INFORMATION_SCHEMA.COLUMNS, once per metadata lifetime for each project and location. "+
			"Opening Telescope also reads dataset times (SCHEMATA), table modification times (TABLE_STORAGE, or each dataset's __TABLES__ where that is refused) "+
			"and view definitions (VIEWS), at most once a day per project and location and only the rows newer than the last read, "+
			"so past: and between: match catalog objects on when they last changed. "+
			"Each query bills at least 10 MB on demand, or uses slots, and stops at 100 MiB billed.",
		bqconfig.KindBool, false, nil, asBool),
	uiKey("ui.catalog.information_schema_locations", "INFORMATION_SCHEMA Locations",
		"The locations whose INFORMATION_SCHEMA the refresh and the partitioning and clustering load read, such as [\"US\"] or [\"europe-west2\"]. "+
			"Empty: the locations of the datasets you have listed, in every indexed project. "+
			"Each bills at least 10 MB per location and project, and stops at 100 MiB billed per query.",
		bqconfig.KindGlobs, nil, nil, asLocations),
	uiKey("ui.catalog.exclude_projects", "Projects Not Indexed",
		"Projects the index skips, as patterns such as *-dev or *-sandbox. A project you open in the explorer still loads.",
		bqconfig.KindGlobs, nil, nil, asProjectGlobs),
	uiKey("ui.catalog.information_schema_columns_table", "INFORMATION_SCHEMA.COLUMNS Copy",
		"A table or view, such as project.dataset.columns, holding a copy of INFORMATION_SCHEMA.COLUMNS across your projects. "+
			"The editor reads each table's partitioning and clustering columns from it once per metadata lifetime, with one query billed at most 5 GiB, "+
			"and trusts them over what it finds by probing views with dry runs. Empty: off.",
		bqconfig.KindString, "", nil, asColumnsTable),
	uiKey("ui.catalog.information_schema_columns_partition", "Partition Column of the COLUMNS Copy",
		"The partition column of that copy, such as updated_at: only yesterday's partition is read, or the day before when yesterday's is empty. "+
			"Empty: the copy is read whole.",
		bqconfig.KindString, "", nil, asColumnName),
	uiKey("ui.catalog.information_schema_partitions_table", "INFORMATION_SCHEMA.PARTITIONS Copy",
		"A table or view, such as project.dataset.partitions, holding a copy of INFORMATION_SCHEMA.PARTITIONS across your projects: "+
			"project_id, dataset_id, table_id and partition_id, with records and bytes or INFORMATION_SCHEMA's "+
			"total_rows and total_logical_bytes, and partition_column, partition_type and cluster_column when it has them. "+
			"The inspector's Partitions tab reads it for a view's base table you cannot read, such as behind an authorized view, "+
			"with one query when the tab first shows that table and one per refresh, under the preview's byte limit. "+
			"With a last_modified_time column, or a time-partitioning column such as updated_at holding when a partition's records last changed, "+
			"opening Telescope also reads each table's latest time from it, at most once a day, with one aggregated query of the rows newer than the last read, "+
			"under the preview's byte limit. That gives tables behind authorized views, and the views that read them, their modification times. "+
			"A failure to read it shows under this setting and in the status bar. Empty: off.",
		bqconfig.KindString, "", nil, asPartitionsTable),
	uiKey("ui.labels.automatic", "Automatic Job Labels",
		"Add run-by = bqui and bqui-workbook = the query's workbook to the labels of each job bqui runs. "+
			"A label you set with either key keeps your value.",
		bqconfig.KindBool, true, nil, asBool),
	{
		Path: "ui.snapshots.keep", Title: "Snapshots per Query", Description: "Earlier versions of each query to keep; 0 takes no snapshots.",
		Kind: bqconfig.KindInt, Default: int64(store.DefaultSnapshotKeep), Min: new(float64(0)), Combine: bqconfig.CombineNearest,
		UserOnly: true, Max: new(float64(store.MaxSnapshotKeep)), convert: intRange(0, store.MaxSnapshotKeep),
	},
	{
		Path: "ui.usage.price_per_slot_hour", Title: "Price per Slot-Hour",
		Description: "Price of one slot-hour, in the currency of [cost] Currency Symbol, used to price finished queries and daily usage totals " +
			"(BigQuery Enterprise pay-as-you-go is 0.06 USD; 0 hides slot-time costs).",
		Kind: bqconfig.KindFloat, Default: store.DefaultSlotHourUSD, Min: new(float64(0)),
		Combine: bqconfig.CombineNearest, UserOnly: true, Max: new(float64(store.MaxSlotHourUSD)),
		convert: floatRange(0, store.MaxSlotHourUSD),
	},
}

// composeSettings describes [ui.compose] from Compose's own key list, so
// the window, the doc and compose.ParseSettings agree.
func composeSettings() []Setting {
	keys := compose.Keys()
	out := make([]Setting, 0, len(keys))

	for _, k := range keys {
		check := k.Check
		s := Setting{
			Path: "ui.compose." + k.Name, Title: k.Title, Description: k.Description,
			Kind: bqconfig.KindString, Default: k.Default, Combine: bqconfig.CombineNearest,
			UserOnly:  true,
			docValues: k.Values,
			convert: func(v any) (any, error) {
				if err := check(v); err != nil {
					return nil, err
				}

				return v, nil
			},
		}

		switch k.Kind {
		case "bool":
			s.Kind = bqconfig.KindBool
		case "enum":
			s.Kind = bqconfig.KindEnum
			s.Enum = compose.AgentValues(nil)
			s.enumFrom = func(own map[string]any) []string {
				ui, _ := own["ui"].(map[string]any)

				return compose.AgentValues(ui)
			}
		case "path_list":
			s.Kind = bqconfig.KindStringList
		case "table":
			s.Kind = bqconfig.KindComplex
		}

		out = append(out, s)
	}

	return out
}

// ReadUI reads one table of the user file's [ui] table, such as "editor"
// for [ui.editor], through the schema. It returns every key of that table
// in the form bqui applies: the file's value when it is valid, else the
// default; a key without a default that is unset or invalid is left out.
// Each invalid value and unknown key adds a warning naming the table.
func ReadUI(ui map[string]any, table string) (map[string]any, []string) {
	raw, _ := ui[table].(map[string]any)
	prefix := "ui." + table + "."
	out := map[string]any{}
	known := map[string]bool{}

	var warnings []string

	for _, s := range uiSettings {
		key, ok := strings.CutPrefix(s.Path, prefix)
		if !ok {
			continue
		}

		known[key] = true

		if v, set := raw[key]; set {
			conv, err := s.convert(v)
			if err == nil {
				out[key] = conv

				continue
			}

			warnings = append(warnings, fmt.Sprintf("[ui.%s] %s: %v", table, key, err))
		}

		if s.Default != nil {
			out[key], _ = s.convert(s.Default)
		}
	}

	for _, k := range slices.Sorted(maps.Keys(raw)) {
		if !known[k] && !retiredUIKeys[table+"."+k] {
			warnings = append(warnings, fmt.Sprintf("[ui.%s] %s: unknown option", table, k))
		}
	}

	return out, warnings
}

// retiredUIKeys are keys bqui once read and no longer does, as
// "table.key": a user file that still has one is read without a warning,
// and the value changes nothing.
var retiredUIKeys = map[string]bool{
	// The copy of INFORMATION_SCHEMA.PARTITIONS holds current rows, so it
	// is read whole (removed 2026-12-10).
	"catalog.information_schema_partitions_partition": true,
}

func uiKey(path, title, desc string, kind bqconfig.SettingKind, def any, enum []string, conv func(any) (any, error)) Setting {
	return Setting{
		Path: path, Title: title, Description: desc, Kind: kind, Enum: enum, Default: def,
		Combine: bqconfig.CombineNearest, UserOnly: true, convert: conv,
	}
}

func completionDelay(key, title, what, def string, low, high time.Duration) Setting {
	return uiKey("ui.completion."+key, title, fmt.Sprintf("Typing pause before %s (%s to %s).", what, low, high),
		bqconfig.KindString, def, nil, func(v any) (any, error) {
			raw, _ := v.(string)
			d, err := time.ParseDuration(raw)
			if err != nil || d < low || d > high {
				return nil, fmt.Errorf("use a duration from %s to %s", low, high)
			}

			return d.Milliseconds(), nil
		})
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

func floatRange(lo, hi float64) func(any) (any, error) {
	return func(v any) (any, error) {
		var f float64

		switch n := v.(type) {
		case float64:
			f = n
		case int64:
			f = float64(n)
		default:
			return nil, fmt.Errorf("use a number from %g to %g, not %v", lo, hi, v)
		}

		if math.IsNaN(f) || math.IsInf(f, 0) || f < lo || f > hi {
			return nil, fmt.Errorf("use a number from %g to %g, not %v", lo, hi, v)
		}

		return f, nil
	}
}

func asInts(v any) (any, error) {
	var list []any

	switch l := v.(type) {
	case []any:
		list = l
	case []int64:
		for _, n := range l {
			list = append(list, n)
		}
	default:
		return nil, fmt.Errorf("use a list of columns such as [80, 120], not %v", v)
	}

	out := make([]int, 0, len(list))

	for _, item := range list {
		n, ok := item.(int64)
		if !ok || n < 1 || n > maxRulerColumn {
			return nil, fmt.Errorf("column %v: use whole numbers from 1 to %d", item, maxRulerColumn)
		}

		out = append(out, int(n))
	}

	return out, nil
}

// asQueryExts reads [ui.folders] extensions with the store's own check, so
// the Settings window, the doc and the sidebar accept the same lists.
func asQueryExts(v any) (any, error) {
	var list []string

	switch l := v.(type) {
	case []string:
		list = l
	case []any:
		for _, item := range l {
			s, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("%v: use an extension such as \".sql\"", item)
			}

			list = append(list, s)
		}
	default:
		return nil, fmt.Errorf("use a list of extensions such as [\".sql\", \".bql\"], not %v", v)
	}

	return store.CheckQueryExts(list)
}

// maxProjectGlobs bounds [ui.catalog] exclude_projects.
const maxProjectGlobs = 256

// asProjectGlobs reads a list of project name patterns as path.Match
// reads them, which is how the catalog index matches project IDs.
func asProjectGlobs(v any) (any, error) {
	var list []any

	switch l := v.(type) {
	case []any:
		list = l
	case []string:
		for _, p := range l {
			list = append(list, p)
		}
	default:
		return nil, fmt.Errorf("use a list of patterns such as [\"*-dev\"], not %v", v)
	}

	if len(list) > maxProjectGlobs {
		return nil, fmt.Errorf("%d patterns: use at most %d", len(list), maxProjectGlobs)
	}

	out := make([]string, 0, len(list))

	for _, item := range list {
		p, ok := item.(string)
		p = strings.TrimSpace(p)

		if !ok || p == "" {
			return nil, fmt.Errorf("pattern %v: use a project name or pattern such as *-dev", item)
		}

		if _, err := path.Match(p, ""); err != nil {
			return nil, fmt.Errorf("pattern %q: %w", p, err)
		}

		out = append(out, p)
	}

	return out, nil
}

// asMatchModes reads [ui.completion] match: one or more of prefix,
// substring and fuzzy, each once, in the order the list ranks them.
func asMatchModes(v any) (any, error) {
	var list []any

	switch l := v.(type) {
	case []any:
		list = l
	case []string:
		for _, s := range l {
			list = append(list, s)
		}
	default:
		return nil, fmt.Errorf("use a list such as [\"prefix\", \"substring\", \"fuzzy\"], not %v", v)
	}

	if len(list) == 0 {
		return nil, errors.New("use at least one of prefix, substring and fuzzy")
	}

	out := make([]string, 0, len(list))

	for _, item := range list {
		mode, ok := item.(string)
		if !ok || (mode != "prefix" && mode != "substring" && mode != "fuzzy") {
			return nil, fmt.Errorf("%v: use prefix, substring or fuzzy", item)
		}

		if slices.Contains(out, mode) {
			return nil, fmt.Errorf("%s is listed twice", mode)
		}

		out = append(out, mode)
	}

	return out, nil
}

// asColumnsTable reads [ui.catalog] information_schema_columns_table, the
// table bqlang's external_information_schema_columns_id names, with
// bqlang's own check of that option.
func asColumnsTable(v any) (any, error) {
	return asExternalColumnsOption(v, func(o *bqconfig.LSPOptions, s string) { o.ExternalInfoSchemaColumnsID = s },
		"use a table name such as project.dataset.columns")
}

// asColumnName reads [ui.catalog] information_schema_columns_partition, a
// column name, with bqlang's own check of
// external_information_schema_columns_partition.
func asColumnName(v any) (any, error) {
	return asExternalColumnsOption(v, func(o *bqconfig.LSPOptions, s string) { o.ExternalInfoSchemaColumnsPartition = s },
		"use a column name such as updated_at")
}

// asPartitionsTable reads [ui.catalog] information_schema_partitions_table,
// the table bqlang's external_information_schema_partitions_id names,
// with bqlang's own check of that option.
func asPartitionsTable(v any) (any, error) {
	return asExternalColumnsOption(v, func(o *bqconfig.LSPOptions, s string) { o.ExternalInfoSchemaPartitionsID = s },
		"use a table name such as project.dataset.partitions")
}

func asExternalColumnsOption(v any, set func(*bqconfig.LSPOptions, string), hint string) (any, error) {
	s, ok := v.(string)
	if !ok {
		return nil, fmt.Errorf("%s, not %v", hint, v)
	}

	s = strings.TrimSpace(s)
	o := bqconfig.DefaultLSPOptions()
	set(o, s)

	if err := o.Validate(); err != nil {
		return nil, fmt.Errorf("%q: %s", s, hint)
	}

	return s, nil
}

// maxLocations bounds [ui.catalog] information_schema_locations.
const maxLocations = 16

// locationName matches a BigQuery multi-region (US, EU) or region
// (us-central1, europe-west2), in either case.
var locationName = regexp.MustCompile(`(?i)^(us|eu|[a-z]+(-[a-z0-9]+)+)$`)

// asLocations reads a list of BigQuery locations: multi-regions and
// regions by name. Duplicates (in any case) are dropped.
func asLocations(v any) (any, error) {
	var list []any

	switch l := v.(type) {
	case []any:
		list = l
	case []string:
		for _, s := range l {
			list = append(list, s)
		}
	default:
		return nil, fmt.Errorf("use a list of locations such as [\"US\"], not %v", v)
	}

	if len(list) > maxLocations {
		return nil, fmt.Errorf("%d locations: use at most %d", len(list), maxLocations)
	}

	out := make([]string, 0, len(list))
	seen := make(map[string]bool, len(list))

	for _, item := range list {
		s, ok := item.(string)
		s = strings.TrimSpace(s)

		if !ok || s == "" || !locationName.MatchString(s) {
			return nil, fmt.Errorf("location %v: use a multi-region such as \"US\" or a region such as \"europe-west2\"", item)
		}

		key := strings.ToLower(s)
		if seen[key] {
			continue
		}

		seen[key] = true
		out = append(out, s)
	}

	return out, nil
}

func asSize(v any) (any, error) {
	s, ok := v.(string)
	if !ok {
		return nil, fmt.Errorf("use a size such as \"20 GB\", not %v", v)
	}

	n, err := bqconfig.ParseBytes(s)
	if err != nil || n <= 0 {
		return nil, fmt.Errorf("%q: use a size such as \"20 GB\"", s)
	}

	return n, nil
}

// asHintChars validates [ui.vim] hint_chars: 4 to 26 unique lowercase ASCII
// letters (a-z) after lowercasing. Digits, spaces, control characters,
// non-ASCII characters and duplicates are rejected.
func asHintChars(v any) (any, error) {
	raw, ok := v.(string)
	if !ok {
		return nil, fmt.Errorf("use %d to %d unique ASCII letters such as %q, not %v",
			vimnav.MinHintChars, vimnav.MaxHintChars, vimnav.DefaultHintChars, v)
	}

	if len(raw) > vimnav.MaxHintChars {
		return nil, fmt.Errorf("length %d: use %d to %d unique ASCII letters",
			len(raw), vimnav.MinHintChars, vimnav.MaxHintChars)
	}

	for i := range len(raw) {
		if raw[i] >= 0x80 {
			return nil, fmt.Errorf("%q: use only ASCII letters a-z", raw)
		}
	}

	s := strings.ToLower(raw)
	if len(s) < vimnav.MinHintChars {
		return nil, fmt.Errorf("%q: use %d to %d unique ASCII letters",
			raw, vimnav.MinHintChars, vimnav.MaxHintChars)
	}

	var seen [vimnav.MaxHintChars]bool
	for i := range len(s) {
		c := s[i]
		if c < 'a' || c > 'z' {
			return nil, fmt.Errorf("%q: use only ASCII letters a-z", raw)
		}

		idx := c - 'a'
		if seen[idx] {
			return nil, fmt.Errorf("%q: letter %q is listed twice", raw, c)
		}

		seen[idx] = true
	}

	return s, nil
}

// asVimLeader validates [ui.vim] leader: " " (or "space") or any single
// printable non-digit ASCII character.
func asVimLeader(v any) (any, error) {
	raw, ok := v.(string)
	if !ok {
		return nil, fmt.Errorf("use a single printable ASCII character such as %q or \"space\", not %v", vimnav.DefaultLeader, v)
	}

	if strings.EqualFold(strings.TrimSpace(raw), "space") {
		return vimnav.DefaultLeader, nil
	}

	if len(raw) != 1 || raw[0] < 0x20 || raw[0] > 0x7e || (raw[0] >= '0' && raw[0] <= '9') {
		return nil, fmt.Errorf("%q: use \" \" (\"space\") or a single printable non-digit ASCII character", raw)
	}

	return raw, nil
}
