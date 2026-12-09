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

// Preview shows a table on the inspector's Preview tab (a free Storage
// read), opening the inspector if it is collapsed, so Results keep what
// they show: the explorer's Preview and a statement summary's. Cached
// metadata is dropped first: a statement may have just replaced the table.
func (s *Shell) Preview(info app.ObjectInfo) {
	s.recordDatasetUse(info)
	s.forgetMetadata(info.FullID())
	s.setPaneCollapsed(inspectorItem, false)
	s.Inspector.ShowPreview(info)
}

// ShowSchema shows info on the inspector's Schema tab, opening the
// inspector if it is collapsed, without changing the remembered tab.
func (s *Shell) ShowSchema(info app.ObjectInfo) {
	s.recordDatasetUse(info)
	s.setPaneCollapsed(inspectorItem, false)
	s.Inspector.ShowSchema(info)
}

// Inspect shows info in the inspector. A click that asks to see an
// object (opensInspector) opens the inspector if it is collapsed; a click
// on a project or dataset, which unfolds it, leaves the inspector as it
// is.
func (s *Shell) Inspect(info app.ObjectInfo) {
	s.recordDatasetUse(info)
	if opensInspector(info.Kind) {
		s.setPaneCollapsed(inspectorItem, false)
	}

	s.Inspector.Show(info)
}

// opensInspector reports whether clicking an object of kind k asks to see
// it: tables, views, routines, models and the other objects the inspector
// describes.
func opensInspector(k app.NodeKind) bool {
	return k == app.KindShardGroup || (!k.Container() && k != app.KindPlaceholder)
}

// showInExplorer reveals a statement's object, which the statement may
// have just created or replaced: its cached metadata is dropped, and the
// listing that should hold it reloads first (refreshForReveal).
func (s *Shell) showInExplorer(info app.ObjectInfo) {
	s.forgetMetadata(info.FullID())
	s.refreshForReveal(info, s.revealGen, time.Now().Add(revealTimeout))
}

// refreshForReveal reloads the listing that should hold info, then
// reveals it: its dataset's when the explorer has it loaded, or its
// project's when the dataset is not listed (created since). A listing
// still loading may predate the statement, so it reloads once it lands;
// the wait polls like RevealObject, up to deadline, and stops when another
// reveal (gen) takes over. One reload per click.
func (s *Shell) refreshForReveal(info app.ObjectInfo, gen int, deadline time.Time) {
	if gen != s.revealGen {
		return
	}

	m := s.Explorer.Model

	id, ok := m.Find(info.Project, info.Dataset, "")
	if !ok {
		id, ok = m.Find(info.Project, "", "")
	}

	switch {
	case !ok: // RevealObject lists the project fresh
	case m.Loading(id) && time.Now().Before(deadline):
		time.AfterFunc(revealStep, func() { s.main(func() { s.refreshForReveal(info, gen, deadline) }) })

		return
	case m.Loaded(id):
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

	s.revealQualified(app.ObjectInfo{Project: parsed.Project, Dataset: parsed.Dataset, Name: parsed.Table})
}

func (s *Shell) revealQualified(target app.ObjectInfo) {
	project, dataset := target.Project, target.Dataset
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

		done, err := s.revealStep(target)

		switch {
		case done:
			return
		case err != "":
			s.failText(err)

			return
		case time.Now().After(deadline):
			s.failText("Could not find " + target.FullID() + " in the explorer.")

			return
		}

		time.AfterFunc(revealStep, func() { s.main(step) })
	}

	step()
}

// revealStep advances one level (project, dataset, object); done when the
// object is selected.
func (s *Shell) revealStep(target app.ObjectInfo) (done bool, errText string) {
	project, dataset, name := target.Project, target.Dataset, target.Name
	m, out := s.Explorer.Model, s.Explorer.Outline

	levels := make([][2]string, 0, 2)
	if dataset != "" {
		levels = append(levels, [2]string{"", ""})
	}

	if name != "" {
		levels = append(levels, [2]string{dataset, ""})
	}

	for _, level := range levels {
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

	id, ok := m.FindObject(target)
	if !ok {
		parent := dataset
		if name == "" {
			parent = ""
		}

		if ds, found := m.Find(project, parent, ""); found && m.Loaded(ds) {
			return false, "“" + target.FullID() + "” was not found."
		}

		return false, ""
	}

	// A date shard sits under its group, which lists collapsed.
	if n, ok := m.Tree().Node(id); ok {
		if group, _ := m.Info(n.Parent); group.Kind == app.KindShardGroup {
			out.Expand(n.Parent, false)
		}
	}

	if !out.Select(id) {
		return false, ""
	}

	s.unifiedReveal(id)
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

// recordDatasetUse tells the catalog index the user looked at an object
// of a dataset, so that dataset refreshes first.
func (s *Shell) recordDatasetUse(info app.ObjectInfo) {
	if s.opts.Live && info.Dataset != "" { // fake objects must not reach bqlang's shared cache
		s.stores.RecordDatasetHit(info.Project, info.Dataset)
	}
}
