//go:build darwin

package ui

import (
	"slices"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
)

const (
	revealStep    = 100 * time.Millisecond
	revealTimeout = 20 * time.Second
)

// objectAt resolves editor references with the billing project and the
// default dataset preference.
func (s *Shell) objectAt(text string, line, character int) (app.ObjectAt, bool) {
	return app.ObjectRefAt(text, line, character, s.BillingProject(), s.settings.Prefs.DefaultDataset)
}

// previewInInspector shows a statement's table on the inspector's Preview
// tab (a free Storage read), opening the inspector if it is collapsed, so
// the statement's summary stays in Results. Cached metadata is dropped
// first: the statement may have just replaced the table.
func (s *Shell) previewInInspector(info app.ObjectInfo) {
	s.forgetMetadata(info.FullID())
	s.setPaneCollapsed(inspectorItem, false)
	s.Inspector.ShowPreview(info)
}

// showInExplorer reveals a statement's object. When the explorer has its
// dataset loaded, that listing reloads first so an object the statement
// just created appears; RevealObject then waits for it (revealTimeout, a
// newer reveal takes over). One listing per click: a dataset already
// loading is not reloaded again.
func (s *Shell) showInExplorer(info app.ObjectInfo) {
	m := s.Explorer.Model
	if id, ok := m.Find(info.Project, info.Dataset, ""); ok && m.Loaded(id) {
		s.Explorer.Refresh(id)
	}

	s.RevealObject(info.FullID())
}

// RevealObject selects "project.dataset.name" in the explorer, loading the
// project and dataset as needed, and shows its schema in the inspector.
// Unpinned projects are added to the explorer for this launch.
func (s *Shell) RevealObject(ref string) {
	parsed, err := bq.ParseTableRef(ref, "")
	if err != nil {
		return
	}

	project, dataset, name := parsed.Project, parsed.Dataset, parsed.Table
	m := s.Explorer.Model

	s.SelectSidebar(SidebarExplorer)

	if m.StarredOnly() && !slices.Contains(s.settings.Starred, project+"."+dataset) {
		s.Explorer.SetStarredOnly(false)
	}

	if _, ok := m.Find(project, "", ""); !ok {
		m.SetProjects(append(slices.Clone(s.settings.PinnedProjects), project))
		s.status("Showing " + project + " in the explorer for now (pin it from the project menu to keep it).")
	}

	s.revealGen++
	gen := s.revealGen
	deadline := time.Now().Add(revealTimeout)

	var step func()

	step = func() {
		if gen != s.revealGen {
			return // a newer Go to Definition took over
		}

		done, err := s.revealStep(project, dataset, name)

		switch {
		case done:
			return
		case err != "":
			s.status("✕ " + err)

			return
		case time.Now().After(deadline):
			s.status("✕ Could not find " + ref + " in the explorer.")

			return
		}

		time.AfterFunc(revealStep, func() { s.main(step) })
	}

	step()
}

// revealStep advances one level (project, dataset, object); done when the
// object is selected.
func (s *Shell) revealStep(project, dataset, name string) (done bool, errText string) {
	m, out := s.Explorer.Model, s.Explorer.Outline

	for _, level := range [][2]string{{"", ""}, {dataset, ""}} {
		id, ok := m.Find(project, level[0], level[1])
		if !ok {
			if loadedParent(m, project, level[0]) {
				return false, "“" + project + "." + dataset + "” was not found."
			}

			return false, ""
		}

		if !m.Loaded(id) {
			m.Expand(id)
			out.Expand(id, false)

			return false, ""
		}

		out.Expand(id, false)
	}

	id, ok := m.Find(project, dataset, name)
	if !ok {
		if ds, _ := m.Find(project, dataset, ""); m.Loaded(ds) {
			return false, "“" + project + "." + dataset + "." + name + "” was not found."
		}

		return false, ""
	}

	if !out.Select(id) {
		return false, ""
	}

	s.Inspector.SelectSegment(segSchema)

	return true, ""
}

// loadedParent reports whether the parent of (project, dataset) finished
// loading, so a missing node really is missing.
func loadedParent(m *app.Explorer, project, dataset string) bool {
	if dataset == "" {
		return false
	}

	id, ok := m.Find(project, "", "")

	return ok && m.Loaded(id)
}
