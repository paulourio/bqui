package app

import "github.com/paulourio/bqui/internal/settings"

// Labels bqui adds to every job it runs while [ui.labels] automatic is on.
const (
	LabelRunBy    = "run-by"        // always RunByBqui
	LabelWorkbook = "bqui-workbook" // the query's workbook, as WorkbookLabel writes it

	RunByBqui = "bqui"
)

// AutoLabels reads [ui.labels] automatic from the user file's [ui] table:
// whether jobs get bqui's automatic labels. A missing key gives true; an
// invalid value keeps it and returns a warning, as does an unknown key.
func AutoLabels(ui map[string]any) (on bool, warnings []string) {
	values, warnings := settings.ReadUI(ui, "labels")
	on, _ = values["automatic"].(bool)

	return on, warnings
}

// addAutoLabels adds run-by = bqui to labels and, when workbook is not
// "", bqui-workbook = workbook. A key labels already holds keeps its
// value, so the user's own labels win. A key is left out when labels hold
// maxJobLabels, bqui-workbook first, so a user file at the limit keeps
// every label it sets.
func addAutoLabels(labels map[string]string, workbook string) map[string]string {
	add := [][2]string{{LabelRunBy, RunByBqui}}
	if workbook != "" {
		add = append(add, [2]string{LabelWorkbook, WorkbookLabel(workbook)})
	}

	for _, l := range add {
		if _, set := labels[l[0]]; set || len(labels) >= maxJobLabels {
			continue
		}

		if labels == nil {
			labels = make(map[string]string, len(add))
		}

		labels[l[0]] = l[1]
	}

	return labels
}

// WorkbookLabel writes a workbook's name as a label value (labelChars). A
// name over maxLabelValue characters keeps its first ones, where names
// tell workbooks apart.
func WorkbookLabel(name string) string {
	v := labelChars(name)

	return string(v[:min(len(v), maxLabelValue)])
}
