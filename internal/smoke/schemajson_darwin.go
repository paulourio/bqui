//go:build darwin

package smoke

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"

	"google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/results"
	"github.com/paulourio/bqui/internal/ui"
)

// copySchemaTitle and copyFieldTitle are the menu titles the flow runs.
const (
	copySchemaTitle = "Copy Schema as JSON"
	copyFieldTitle  = "Copy Field as JSON"
)

// schemaJSONResult captures Copy Schema as JSON from the explorer's
// object menu and the inspector's Schema tab.
type schemaJSONResult struct {
	Want     string // app.SchemaJSON of the fixture's fields
	Fixture  []*bigquery.TableFieldSchema
	Explorer string // pasted by the explorer's item on github_nested

	Kinds map[string]bool // object kind → its menu has the item

	TabRan, FieldRan bool
	Tab, Field       string // pasted by the Schema tab's items (Field on repository)

	CapLimit           int // one byte under the schema's text
	CapPasted, CapMsg  string
	CtlPasted, CtlMsg  string // at the limit (control)
	NoColPasted, NoCol string

	Err string
}

var (
	smokeNested = app.ObjectInfo{Kind: app.KindTable, Project: "bigquery-public-data", Dataset: "samples", Name: "github_nested"}
	smokeNoCols = app.ObjectInfo{
		Kind: app.KindTable, Project: "bigquery-public-data", Dataset: "america_health_rankings", Name: "america_health_rankings",
	}
)

// schemaCopyAfter presets the pasteboard to the marker, runs fn on the
// main thread, waits for the copy to end and returns the pasteboard and
// the status bar's message.
func schemaCopyAfter(s *ui.Shell, fn func()) (pasted, msg string) {
	onMain(func() {
		appkit.CopyToPasteboard(copyMarker)
		fn()
	})
	waitMain(loadTimeout, func() bool { return !s.Results.CopyBusy() })
	onMain(func() {
		pasted = appkit.PasteboardString()
		msg = s.Bar.Message().Text
	})

	return pasted, msg
}

func schemaJSONFlow(s *ui.Shell) schemaJSONResult {
	r := schemaJSONResult{Kinds: map[string]bool{}}

	defer onMain(func() { ui.SetCopyLimits(results.CopyLimits{}) })

	var saved string

	onMain(func() { saved = appkit.PasteboardString() })
	defer onMain(func() { appkit.CopyToPasteboard(saved) })

	tbl, err := (&app.FakeBackend{}).GetTable(context.Background(), smokeNested.ObjectRef())
	if err != nil {
		r.Err = err.Error()

		return r
	}

	r.Fixture = tbl.Schema.Fields
	r.Want, _ = app.SchemaJSON(r.Fixture)

	r.Explorer, _ = schemaCopyAfter(s, func() { s.RunObjectMenuItem(smokeNested, copySchemaTitle) })

	onMain(func() {
		for name, info := range map[string]app.ObjectInfo{
			"table":   smokeNested,
			"view":    {Kind: app.KindView, Project: app.FakeProject, Dataset: "analytics", Name: "v_active_users"},
			"shards":  {Kind: app.KindShardGroup, Project: "p", Dataset: "d", Name: "events_", Shards: []string{"events_20240102", "events_20240101"}},
			"model":   {Kind: app.KindModel, Project: "bigquery-public-data", Dataset: "ml_datasets", Name: "bqml_kmeans_model"},
			"routine": {Kind: app.KindRoutine, Project: "bigquery-public-data", Dataset: "persistent_udfs", Name: "bignumber_add"},
			"dataset": {Kind: app.KindDataset, Project: "bigquery-public-data", Dataset: "samples"},
		} {
			r.Kinds[name] = slices.Contains(s.ObjectMenuTitles(info), copySchemaTitle)
		}
	})

	// The Schema tab of the same table.
	onMain(func() { s.Inspector.Show(smokeNested) })

	if !waitMain(loadTimeout, func() bool { return s.Inspector.Current().Name == smokeNested.Name && s.Inspector.TableLoaded() }) {
		r.Err = "github_nested did not load in the inspector"

		return r
	}

	r.Tab, _ = schemaCopyAfter(s, func() { r.TabRan = s.Inspector.RunSchemaMenuItem([]string{"repository"}, copySchemaTitle) })
	r.Field, _ = schemaCopyAfter(s, func() { r.FieldRan = s.Inspector.RunSchemaMenuItem([]string{"repository"}, copyFieldTitle) })

	// The cap, one byte under the text, then at it.
	r.CapLimit = len(r.Want) - 1
	r.CapPasted, r.CapMsg = schemaCopyAfter(s, func() {
		ui.SetCopyLimits(results.CopyLimits{Bytes: r.CapLimit})
		s.RunObjectMenuItem(smokeNested, copySchemaTitle)
	})
	r.CtlPasted, r.CtlMsg = schemaCopyAfter(s, func() {
		ui.SetCopyLimits(results.CopyLimits{Bytes: len(r.Want)})
		s.RunObjectMenuItem(smokeNested, copySchemaTitle)
	})

	onMain(func() { ui.SetCopyLimits(results.CopyLimits{}) })

	r.NoColPasted, r.NoCol = schemaCopyAfter(s, func() { s.RunObjectMenuItem(smokeNoCols, copySchemaTitle) })

	return r
}

// sortedFirstKeys reports whether the first object's keys in an
// indented schema array are sorted.
func sortedFirstKeys(text string) bool {
	var keys []string

	for line := range strings.SplitSeq(text, "\n") {
		if line == "  }," || line == "  }" {
			break
		}

		if k, ok := strings.CutPrefix(line, `    "`); ok {
			keys = append(keys, k[:strings.IndexByte(k, '"')])
		}
	}

	return len(keys) > 1 && slices.IsSorted(keys)
}

func schemaJSONChecks(rep *Report, r schemaJSONResult) {
	if r.Err != "" {
		rep.check("schema-json-explorer", false, "%s", r.Err)

		return
	}

	var back []*bigquery.TableFieldSchema

	decoded := json.Unmarshal([]byte(r.Explorer), &back) == nil && reflect.DeepEqual(back, r.Fixture)
	rep.check("schema-json-explorer",
		decoded && r.Explorer == r.Want && strings.HasPrefix(r.Explorer, "[\n  {\n    \"") && sortedFirstKeys(r.Explorer),
		"decodes to the fixture %v, equals app.SchemaJSON %v, sorted first keys %v: %.60q",
		decoded, r.Explorer == r.Want, sortedFirstKeys(r.Explorer), r.Explorer)

	kindsOK := r.Kinds["table"] && r.Kinds["view"] && r.Kinds["shards"] && !r.Kinds["model"] && !r.Kinds["routine"] && !r.Kinds["dataset"]
	rep.check("schema-json-menu-kinds", kindsOK, "item per kind: %v", r.Kinds)

	rep.check("schema-json-tab", r.TabRan && r.Tab == r.Explorer && r.Tab != "",
		"Schema tab item ran %v, same text as the explorer's %v", r.TabRan, r.Tab == r.Explorer)

	var f bigquery.TableFieldSchema

	fieldOK := json.Unmarshal([]byte(r.Field), &f) == nil && f.Name == "repository" && len(f.Fields) > 0
	rep.check("schema-json-tab-field", r.FieldRan && fieldOK, "Copy Field as JSON ran %v, the repository RECORD %v: %.60q",
		r.FieldRan, fieldOK, r.Field)

	rep.check("schema-json-cap",
		r.CapPasted == copyMarker && strings.HasPrefix(r.CapMsg, "Nothing copied: the schema of") &&
			strings.Contains(r.CapMsg, app.Bytes(int64(r.CapLimit))),
		"under the limit (%d bytes): pasted %.20q, %q", r.CapLimit, r.CapPasted, r.CapMsg)
	rep.check("schema-json-cap-control", r.CtlPasted == r.Want && r.Want != "",
		"at the limit: copied whole %v (%q)", r.CtlPasted == r.Want, r.CtlMsg)

	want := "Nothing copied: " + smokeNoCols.FullID() + " has no columns."
	rep.check("schema-json-no-columns", r.NoColPasted == copyMarker && r.NoCol == want,
		"pasted %.20q, status %q, want %q", r.NoColPasted, r.NoCol, want)
}
