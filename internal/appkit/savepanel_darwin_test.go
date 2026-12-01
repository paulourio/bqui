//go:build darwin

package appkit

import (
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// panelState reads what a save panel shows: the name field, whether the
// extension is hidden, and its allowed types' identifiers.
func panelState(panel objc.ID) (name string, hidden bool, types []string) {
	name = objc.GoString(objc.Msg(panel, "nameFieldStringValue"))
	hidden = objc.Send[bool](panel, "isExtensionHidden")

	arr := objc.Msg(panel, "allowedContentTypes")
	for i := range objc.Send[uint64](arr, "count") {
		types = append(types, objc.GoString(objc.Msg(objc.Msg(arr, "objectAtIndex:", i), "identifier")))
	}

	return name, hidden, types
}

// TestSavePanelShowsExtension: an export's suggested name keeps its
// extension in the name field, whatever Finder's extension setting.
func TestSavePanelShowsExtension(t *testing.T) {
	onMain(t, func() {
		// Control: a panel given only the name, as before. It hides a
		// known extension when Finder hides extensions.
		raw := objc.Msg(objc.Cls("NSSavePanel"), "savePanel")
		objc.Msg(raw, "setNameFieldStringValue:", objc.String("job_1.csv"))
		name, hidden, _ := panelState(raw)
		t.Logf("a bare panel: name field %q, extension hidden %v (Finder shows all extensions: %v)",
			name, hidden, objc.Send[bool](objc.Msg(objc.Cls("NSUserDefaults"), "standardUserDefaults"), "boolForKey:", objc.String("AppleShowAllExtensions")))

		for _, tc := range []struct{ file, typ string }{
			{"job_1.csv", "public.comma-separated-values-text"},
			{"job_1.ndjson", ""},
			{"job_1.parquet", ""},
			{"job_1.xlsx", "org.openxmlformats.spreadsheetml.sheet"},
		} {
			name, hidden, types := panelState(newSavePanel("Export", "", tc.file))
			if name != tc.file || hidden || len(types) != 1 || (tc.typ != "" && types[0] != tc.typ) {
				t.Errorf("%s: name field %q, extension hidden %v, types %q (want %q)", tc.file, name, hidden, types, tc.typ)
			}
		}

		// A name with no extension sets no type.
		if name, _, types := panelState(newSavePanel("Save Query", "", "Untitled")); name != "Untitled" || len(types) != 0 {
			t.Errorf("no extension: name field %q, types %q", name, types)
		}
	})
}
