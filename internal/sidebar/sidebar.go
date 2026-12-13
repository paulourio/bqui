// Package sidebar builds the sidebar's one tree: the folders of saved queries,
// the tables of the open query, and the BigQuery catalog. It is pure. Each
// source turns its own data into Items, and Build returns the rows to show
// for a search, so the sources keep their loading and the filter is written
// once.
package sidebar

import (
	"time"

	"github.com/paulourio/bqui/internal/search"
)

// Item is one entry of the sidebar tree. Items are plain data: a caller builds
// them from its source, and Build never changes them.
type Item[K comparable] struct {
	// Key identifies the item across rebuilds, so the view keeps its expansion
	// and selection. Keys are unique within one call to Build.
	Key string
	// Kind is the caller's kind. Build copies it to the row.
	Kind K
	// Title is what a bare term and name: match. A table-like item with
	// Table set is also what tb: matches.
	Title string
	// Detail is what a bare term also matches.
	Detail string
	// Table reports that the item is a table-like object, which tb: matches.
	Table bool
	// Project and Dataset name the project or dataset the item is. An item
	// under one takes it for p: and ds:. A dataset is its own ds:, as the
	// explorer does.
	Project string
	Dataset string
	// Workbook is the folder path of a saved query or folder, which w:
	// matches.
	Workbook string
	// Labels are what l: matches: a dataset's or table's labels, or a saved
	// query's header labels. The map is shared, never changed.
	Labels map[string]string
	// Created and Modified are what past: and between: match; zero when
	// unknown. Catalog items carry the times the Explorer knows: tables
	// their creation time, routines and models both, and any object a
	// catalog search hit placed the times that hit carried.
	Created, Modified time.Time
	// Unmatched items never match a term. Section headers, placeholders and
	// notes are shown with their parents, and a term that names a section
	// does not show every row under it.
	Unmatched bool
	Children  []Item[K]
}

// Row is one visible entry of the sidebar, in display order.
type Row[K comparable] struct {
	Key    string
	Depth  int
	Kind   K
	Title  string
	Detail string
}

// Grammar is the one search grammar as the sidebar reads it: a bare term
// matches a name or a detail. tb: matches table-like items, ds: the dataset
// an item sits in, p: the project, w: a saved query's folder, l: labels,
// and past: and between: an item's times. An item without a field fails a
// positive term on it, so a folder or saved query is hidden by ds: or p:.
var Grammar = search.NewGrammar("name", "detail")

// Box is the sidebar's search box: it lists the catalog and saved queries,
// and never reads a query's SQL, so it skips q:.
var Box = search.Box{Kinds: search.Catalog | search.Queries, Skip: []string{"q"}, Noun: "the sidebar"}

// Parse reads a search box entry under Grammar, without the qualifiers the
// sidebar ignores, with time windows resolved at now.
func Parse(input string, now time.Time) search.Query {
	return Box.Filter(search.Parse(input, Grammar)).At(now)
}

// Note is the line under the search field for input: the qualifiers the
// sidebar ignores, or "".
func Note(input string) string { return Box.Note(search.Parse(input, Grammar)) }

// Help is the sidebar Search field's syntax help.
func Help() string { return search.Help(Box) }

// Build returns the rows to show for q, sections in the order given and each
// item's children in their order.
//
// A negated term hides every item it matches, with everything under that item.
// Otherwise an item is shown when it matches the positive terms, when an
// ancestor matches (so its whole subtree shows), or when a descendant matches
// (so it keeps the path to that match). A query with only negated terms starts
// from every item; an empty query shows every item.
//
// Time windows (past:, between:) apply to each item's own times and are not
// passed down: an item that a text match, its own or an ancestor's, would
// show also needs its own times in the window. Unmatched items (headers,
// placeholders, notes) pass a window only beside a positive bare term
// (search.Query.KeepsUnmatched), and items on the path to a shown item
// still show.
func Build[K comparable](sections []Item[K], q search.Query) []Row[K] {
	b := builder[K]{q: q, text: q.Text(), keepsUnmatched: q.KeepsUnmatched(), row: &itemRow{}}

	var out []Row[K]
	for _, s := range sections {
		b.add(s, 0, false, scope{}, &out)
	}

	return out
}

// scope is the project and dataset an item sits in, its own included.
type scope struct {
	project, dataset string
}

type builder[K comparable] struct {
	q search.Query
	// text is q without its windows: the terms a match passes down.
	text search.Query
	// keepsUnmatched is q.KeepsUnmatched: whether unmatched items pass
	// q's windows.
	keepsUnmatched bool
	// row is reused for every item, so a Build allocates it once.
	row *itemRow
}

// add appends the rows of it and its subtree to out when any of them is
// visible, and reports whether one is. An excluded item and its subtree leave
// no rows. A hidden item leaves no rows behind either: when nothing under it
// is visible, its own row is cut again.
func (b builder[K]) add(it Item[K], depth int, ancestorMatch bool, in scope, out *[]Row[K]) bool {
	sc := in
	if it.Project != "" {
		sc.project = it.Project
	}

	if it.Dataset != "" {
		sc.dataset = it.Dataset
	}

	r := b.fill(it, sc)
	// A negated term hides what it matches with its subtree, but never an
	// unmatched item: "orders -folders" keeps the Folders section.
	if !it.Unmatched && b.text.Excludes(r) {
		return false
	}

	match := b.q.Empty() || !it.Unmatched && b.text.Includes(r)
	inWin := it.Unmatched && b.keepsUnmatched || !it.Unmatched && b.q.InWindow(r)

	mark := len(*out)
	*out = append(*out, Row[K]{Key: it.Key, Depth: depth, Kind: it.Kind, Title: it.Title, Detail: it.Detail})

	childVisible := false
	for _, c := range it.Children {
		if b.add(c, depth+1, ancestorMatch || match, sc, out) {
			childVisible = true
		}
	}

	if (match || ancestorMatch) && inWin || childVisible {
		return true
	}

	*out = (*out)[:mark]

	return false
}

// fill loads the item's searchable fields into the shared row.
func (b builder[K]) fill(it Item[K], sc scope) *itemRow {
	r := b.row
	r.title, r.detail, r.table = it.Title, it.Detail, it.Table
	r.project, r.dataset = sc.project, sc.dataset
	r.workbook, r.labels = it.Workbook, it.Labels
	r.created, r.modified = it.Created, it.Modified

	return r
}

// itemRow is one item's searchable fields for the grammar.
type itemRow struct {
	title, detail, project, dataset, workbook string
	table                                     bool
	labels                                    map[string]string
	created, modified                         time.Time
}

// RowLabels implements search.Labeled.
func (r *itemRow) RowLabels() map[string]string { return r.labels }

// RowTimes implements search.Timed.
func (r *itemRow) RowTimes() (created, modified time.Time) { return r.created, r.modified }

// Field implements search.Row.
func (r *itemRow) Field(name string) (string, bool) {
	switch name {
	case "name":
		return r.title, true
	case "detail":
		return r.detail, true
	case "tb":
		return r.title, r.table
	case "ds":
		return r.dataset, r.dataset != ""
	case "p":
		return r.project, r.project != ""
	case "w":
		return r.workbook, r.workbook != ""
	}

	return "", false
}
