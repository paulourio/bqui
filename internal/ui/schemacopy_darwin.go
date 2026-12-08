//go:build darwin

package ui

import (
	"context"
	"slices"

	"google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
)

// Titles of the schema copy items (one place each, for a rename).
const (
	copySchemaTitle = "Copy Schema as JSON"
	copyFieldTitle  = "Copy Field as JSON"
	schemaJSONIcon  = "curlybraces"
)

// copySchemaItem is the object menu's Copy Schema as JSON: the object's
// schema as BigQuery API JSON, loaded from the inspector's metadata
// cache or with one tables.get, both in the copy's goroutine. The
// inspector does not change.
func (s *Shell) copySchemaItem(info app.ObjectInfo) appkit.MenuItem {
	return appkit.MenuItem{Title: copySchemaTitle, Symbol: schemaJSONIcon, Run: func() {
		s.copySchema(&app.SchemaCopy{Name: info.FullID(), Load: s.Inspector.tableLoader(info)})
	}}
}

// copySchema runs a schema copy through the copy pipeline (main thread).
func (s *Shell) copySchema(sc *app.SchemaCopy) {
	startCopy(s.main, s.notify, copyJob{NotifyError: s.notifyError, req: app.CopyRequest{Kind: app.CopySchema, Schema: sc}})
}

// forgetMetadata drops key ("": every object) from every window's
// inspector metadata cache (editor and inspector windows alike), so a
// refresh reaches the next Copy Schema as JSON and the next look at the
// object, not only the editor's language server. Main thread only.
func (a *App) forgetMetadata(key string) {
	drop := func(p *InspectorPane) {
		switch {
		case p == nil:
		case key == "":
			p.cache.Clear()
		default:
			p.cache.Delete(key)
		}
	}

	for _, w := range a.windows {
		drop(w.Inspector)
	}

	for _, w := range a.inspectors {
		drop(w.pane)
	}
}

// tableLoader returns a loader of info's table metadata: the cached
// entry when there is one, otherwise one tables.get (stored in the
// cache, so showing the object next is instant). It runs on the copy's
// goroutine and touches no AppKit state.
func (p *InspectorPane) tableLoader(info app.ObjectInfo) func(context.Context) (*bigquery.Table, error) {
	key := info.FullID()

	return func(ctx context.Context) (*bigquery.Table, error) {
		if v, ok := p.cached(key); ok {
			if t, isTable := v.(*bigquery.Table); isTable {
				return t, nil
			}
		}

		ctx, cancel := context.WithTimeout(ctx, metadataTimeout)
		defer cancel()

		t, err := p.be.GetTable(ctx, info.ObjectRef())
		if err != nil {
			return nil, err
		}

		p.store(key, t)

		return t, nil
	}
}

// schemaJSONItems are the Schema tab's JSON copies of field item: the
// field with its subfields, and the whole schema. A model's columns and
// group headings have none, nor does a table the inspector shows no
// longer (p.table outlives it while a job or a model is shown).
func (p *InspectorPane) schemaJSONItems(item uint64) []appkit.MenuItem {
	f, ok := p.schemaSrc.fields[item]
	if !ok || f.Group || p.table == nil || !p.current.HasTableSchema() {
		return nil
	}

	name, path := p.current.FullID(), p.schemaSrc.pathParts(item)
	load := app.TableLoaded(p.table) // never mutated: safe off the main thread

	return []appkit.MenuItem{
		{},
		{Title: copyFieldTitle, Symbol: schemaJSONIcon, Run: func() {
			p.copySchema(&app.SchemaCopy{Name: name, Load: load, Path: path})
		}},
		{Title: copySchemaTitle, Symbol: schemaJSONIcon, Run: func() {
			p.copySchema(&app.SchemaCopy{Name: name, Load: load})
		}},
	}
}

// copySchema runs a schema copy through this inspector's own post and
// notify callbacks.
func (p *InspectorPane) copySchema(sc *app.SchemaCopy) {
	startCopy(p.post, p.host.notify, copyJob{req: app.CopyRequest{Kind: app.CopySchema, Schema: sc}})
}

// pathParts is the field's names from the top, group headings left out,
// so a name holding a dot stays whole.
func (s *schemaSource) pathParts(id uint64) []string {
	var parts []string

	for ; id != 0; id = s.parent[id] {
		if f := s.fields[id]; !f.Group {
			parts = append(parts, f.Name)
		}
	}

	for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
		parts[i], parts[j] = parts[j], parts[i]
	}

	return parts
}

// ObjectMenuTitles lists the titles of info's object menu as the
// explorer shows it, "" for separators (smoke checks).
func (s *Shell) ObjectMenuTitles(info app.ObjectInfo) []string {
	items := s.objectMenu(info, objectMenuOptions{})
	out := make([]string, len(items))

	for i, it := range items {
		out[i] = it.Title
	}

	return out
}

// RunObjectMenuItem runs the item titled title of info's object menu;
// false when there is none (smoke checks).
func (s *Shell) RunObjectMenuItem(info app.ObjectInfo, title string) bool {
	return runTitledItem(s.objectMenu(info, objectMenuOptions{}), title)
}

// RunSchemaMenuItem runs the item titled title of the Schema tab's menu
// on the field at path; false when there is none (smoke checks).
func (p *InspectorPane) RunSchemaMenuItem(path []string, title string) bool {
	for id, f := range p.schemaSrc.fields {
		if !f.Group && slices.Equal(p.schemaSrc.pathParts(id), path) {
			return runTitledItem(p.schemaMenu(id), title)
		}
	}

	return false
}

func runTitledItem(items []appkit.MenuItem, title string) bool {
	i := slices.IndexFunc(items, func(it appkit.MenuItem) bool { return it.Title == title })
	if i < 0 || items[i].Run == nil {
		return false
	}

	items[i].Run()

	return true
}
