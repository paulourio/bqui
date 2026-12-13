package picker

import (
	"slices"
	"strings"
	"time"

	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/search"
)

// Grammar is Telescope's search grammar: the one grammar every box parses
// with (docs/search-grammar.md, sections 2.1 and 2.2), with the Explorer's
// bare-term fields.
var Grammar = search.NewGrammar(app.ExplorerGrammar.Default...)

// Help is Telescope's search-syntax help: every qualifier, and the kind
// exclusions an empty negated qualifier gives (grammar.exclude).
func Help() string {
	return search.Help(search.Box{Kinds: search.AllKinds}) +
		"\n\n-p:, -ds:, -tb:, -j: or -w: with no value drops projects, datasets, tables, jobs or queries; -q: skips SQL text."
}

// grammar holds what Telescope reads from a prompt besides the matcher's
// words: the qualifiers each source applies, the time window, the notes,
// and the commands an empty negated qualifier gives ("-j:" drops jobs).
type grammar struct {
	// full is the prompt parsed whole; box decides which of its qualifiers
	// apply to the sources the user checked.
	full search.Query
	box  search.Box
	// jobs are the qualifiers jobs and local runs must pass (without q:,
	// which sql and keepSQL apply); files those saved queries, open tabs
	// and snapshots must pass (w:, l:, the windows, and negated terms of
	// other kinds, which they pass).
	jobs  app.JobQuery
	files search.Query
	// sql holds the q: terms. words are the remaining positive bare terms:
	// with a positive q: the search greps SQL, and each word must also
	// appear in the hit's name or SQL.
	sql   []search.Term
	words []string

	// barePrompt is the prompt without any qualifier: what the job and
	// file matchers read. now resolves the windows (Session.search sets it).
	barePrompt string
	now        time.Time
	// parsed is set once parseGrammar has read a prompt. A grep mode skips
	// parsing, and barePrompt then means nothing.
	parsed bool
	// disjoint names the positive qualifiers that, together, describe no
	// kind of object any checked source lists.
	disjoint []string

	dropProjects, dropDatasets, dropLeaves bool
	dropJobs, dropQueries, noSQL           bool
}

// telescopeOwned reports whether Telescope applies t itself rather than the
// catalog: the qualifiers that describe no catalog object, and every
// qualifier with an empty value (positive ones add nothing while they are
// typed; negated ones are commands).
func telescopeOwned(t search.Term) bool {
	switch t.Field {
	case "":
		return false
	case "p", "ds", "tb", "l":
		return t.Text == ""
	}

	return true
}

// isCatalogQualifier reports whether t is one of the catalog's qualifiers.
func isCatalogQualifier(t search.Term) bool {
	switch t.Field {
	case "p", "ds", "tb", "l":
		return true
	}

	return false
}

// parseGrammar splits prompt into what the matcher and the catalog search
// (rest: the bare words and the catalog's qualifiers, as typed) and the
// terms Telescope applies.
func parseGrammar(prompt string) (rest string, g grammar) {
	g.parsed = true
	g.full = search.Parse(prompt, Grammar)
	g.jobs = app.ParseJobQuery(prompt).Qualifiers()

	rest, taken := search.Extract(prompt, Grammar, telescopeOwned)
	if len(taken) > 0 {
		rest = strings.TrimSpace(rest)
	}

	bare, cat := search.Extract(rest, Grammar, isCatalogQualifier)
	g.barePrompt = rest
	if len(cat) > 0 {
		g.barePrompt = strings.TrimSpace(bare)
	}

	for _, t := range taken {
		if t.Text == "" {
			if t.Negated {
				g.exclude(t.Field)
			}

			continue
		}

		if t.Field == "q" {
			g.sql = append(g.sql, t)
		}
	}

	return rest, g
}

// exclude applies an empty negated qualifier: the kind of result it drops.
func (g *grammar) exclude(field string) {
	switch field {
	case "p":
		g.dropProjects = true
	case "ds":
		g.dropDatasets = true
	case "tb":
		g.dropLeaves = true
	case "j":
		g.dropJobs = true
	case "w":
		g.dropQueries = true
	case "q":
		g.noSQL = true
	}
}

// positive reports whether terms holds a positive term.
func positive(terms []search.Term) bool {
	for _, t := range terms {
		if !t.Negated {
			return true
		}
	}

	return false
}

// greps reports whether a positive q: turns the search into an SQL grep.
func (g *grammar) greps() bool { return positive(g.sql) && !g.noSQL }

// kindsOf returns the kinds of object sources list: the catalog's (only
// datasets and tables for ⌘2's table objects), queries, jobs and snapshots.
func kindsOf(sources Source, tableObjectsOnly bool) search.Kind {
	var k search.Kind
	if sources&Catalog != 0 {
		k |= search.Catalog
		if tableObjectsOnly {
			k = search.Datasets | search.Tables
		}
	}

	if sources&Queries != 0 {
		k |= search.Queries
	}

	if sources&Jobs != 0 {
		k |= search.Jobs
	}

	if sources&Snapshots != 0 {
		k |= search.Snapshots
	}

	return k
}

// sourcesOf returns the sources that list kinds k.
func sourcesOf(k search.Kind) Source {
	var s Source
	if k&search.Catalog != 0 {
		s |= Catalog
	}

	if k&search.Queries != 0 {
		s |= Queries
	}

	if k&search.Jobs != 0 {
		s |= Jobs
	}

	if k&search.Snapshots != 0 {
		s |= Snapshots
	}

	return s
}

// nounOf names sources in a note: "the catalog, queries or jobs".
func nounOf(sources Source) string {
	var names []string
	for _, n := range []struct {
		s    Source
		name string
	}{{Catalog, "the catalog"}, {Queries, "queries"}, {Jobs, "jobs"}, {Snapshots, "snapshots"}} {
		if sources&n.s != 0 {
			names = append(names, n.name)
		}
	}

	switch len(names) {
	case 0:
		return "the checked sources"
	case 1:
		return names[0]
	}

	return strings.Join(names[:len(names)-1], ", ") + " or " + names[len(names)-1]
}

// note is the status line's note for the sources the user checked: the
// qualifiers none of them can use, and qualifiers that never match the
// same item.
func (g *grammar) note() string {
	if !g.parsed {
		return ""
	}

	note := g.box.Note(g.full)
	if n := len(g.disjoint); n > 1 {
		names := strings.Join(g.disjoint[:n-1], ", ") + " and " + g.disjoint[n-1]
		note = joinNote(note, names+" never match the same item")
	}

	return note
}

// joinNote appends b to note a, as the status line joins notes.
func joinNote(a, b string) string {
	if a == "" {
		return b
	}

	return a + " · " + b
}

// apply narrows r for g: a qualifier none of the checked sources can use is
// left out (note names it); every other positive qualifier keeps only the
// sources that list what it describes; the exclusions drop theirs; a
// positive q: greps SQL for its longest value; and a prompt left empty by
// the qualifiers lists every candidate by name, for the qualifiers to
// filter.
func (g *grammar) apply(r Request, rest string) Request {
	r.Prompt = rest

	if g.parsed {
		r.Sources = g.narrow(r.Sources, r.TableObjectsOnly)
	}

	if g.dropJobs {
		r.Sources &^= Jobs
	}

	if g.dropQueries {
		// -w: drops workbooks and library queries (docs/search-grammar.md
		// 2.2); snapshots stay.
		r.Sources &^= Queries
	}

	if g.greps() {
		for _, t := range search.Parse(rest, Grammar).Terms() {
			if !t.Negated && t.Field == "" {
				g.words = append(g.words, t.Text)
			}
		}

		r.Prompt, r.Mode, r.Regex = longestPositive(g.sql), SQL, false
		r.Sources &^= Catalog

		return r
	}

	if rest == "" && (r.Mode == SQL || r.Mode == Metadata) {
		r.Mode = Names
	}

	return r
}

// narrow fixes the box for the checked sources, leaves out the qualifiers
// none of them can use, and returns the sources the rest keep: each
// positive qualifier keeps those that list what it describes. When they
// keep none, disjoint names them for the note.
//
// g.jobs filters with app.JobBox rather than g.box. The two agree: jobs are
// searched only when Jobs is checked, and then g.box applies every
// qualifier JobBox does.
func (g *grammar) narrow(sources Source, tableObjectsOnly bool) Source {
	g.box = search.Box{Kinds: kindsOf(sources, tableObjectsOnly), Noun: nounOf(sources)}
	applied := g.box.Filter(g.full)

	var named []string
	for _, t := range applied.Terms() {
		if t.Field != "" && !t.Negated {
			sources &= sourcesOf(search.Applies(t.Field))
			if name := t.Field + ":"; !slices.Contains(named, name) {
				named = append(named, name)
			}
		}
	}
	if sources == 0 && g.box.Kinds != 0 {
		g.disjoint = named
	}

	g.files = applied.Keep(func(t search.Term) bool { return t.Field != "" && t.Field != "q" })
	g.jobs = g.jobs.Without("q")

	if !g.box.Applies("q") {
		g.sql = nil
	}

	return sources
}

// window is the time window the prompt's past: and between: give.
func (g *grammar) window() search.Window { return g.files.Window() }

// longestPositive returns the longest positive term's text.
func longestPositive(terms []search.Term) string {
	best := ""

	for _, t := range terms {
		if !t.Negated && len(t.Text) > len(best) {
			best = t.Text
		}
	}

	return best
}

// holds reports whether every positive term's text is in one of texts and
// no negated one is in any.
func holds(terms []search.Term, texts ...string) bool {
	for _, t := range terms {
		hit := false

		for _, s := range texts {
			if search.ContainsFold(s, t.Text) {
				hit = true

				break
			}
		}

		if hit == t.Negated {
			return false
		}
	}

	return true
}

// keepSQL reports whether sql passes the q: terms and, while grepping, the
// words (in name or sql).
func (g *grammar) keepSQL(name, sql string) bool {
	if !holds(g.sql, sql) {
		return false
	}

	for _, w := range g.words {
		if !search.ContainsFold(name, w) && !search.ContainsFold(sql, w) {
			return false
		}
	}

	return true
}

// keepJob reports whether a job row passes the job qualifiers (p:, j:, u:,
// l:, state:, type:, error: and the windows) and q:.
func (g *grammar) keepJob(row *app.JobRow) bool {
	return g.jobs.Match(row, g.now) && g.keepSQL(row.Ref.JobID, row.SQL)
}

// bareRequest is r as the job and file matchers read it: without any
// qualifier, and by name when they were all it had. ok is false when r
// needs no change (no qualifier, or an SQL grep, whose prompt is already
// q:'s value).
func (g *grammar) bareRequest(r Request) (Request, bool) {
	if !g.parsed || g.greps() || g.barePrompt == r.Prompt {
		return r, false
	}

	r.Prompt = g.barePrompt
	if r.Prompt == "" && (r.Mode == SQL || r.Mode == Metadata) {
		r.Mode = Names
	}

	return r, true
}

// fileRow is a saved query, an open tab or a snapshot as the file
// qualifiers read it: w: matches its path in the library (workbook and
// name, as the sidebar reads it), l: its header labels, and the windows
// its times.
type fileRow struct {
	q                 fileName
	labels            map[string]string
	created, modified time.Time
}

// Field implements search.Row.
func (r *fileRow) Field(name string) (string, bool) {
	if name == "w" {
		return r.q.qualified, true
	}

	return "", false
}

// RowLabels implements search.Labeled.
func (r *fileRow) RowLabels() map[string]string { return r.labels }

// RowTimes implements search.Timed.
func (r *fileRow) RowTimes() (created, modified time.Time) { return r.created, r.modified }

// keepFile reports whether a file row passes the file qualifiers.
func (g *grammar) keepFile(r *fileRow) bool { return g.files.At(g.now).Match(r) }

// keepQuery reports whether a saved query, an open tab or a snapshot of one
// passes the file qualifiers and q: (its SQL, "" when unread: a name match
// is then kept only without q:).
func (g *grammar) keepQuery(r *fileRow, sql string) bool {
	return g.keepFile(r) && g.keepSQL(r.q.qualified, sql)
}

// needsLabels reports whether the file qualifiers read labels, so saved
// queries' headers must be read.
func (g *grammar) needsLabels() bool {
	for _, t := range g.files.Terms() {
		if t.Field == "l" {
			return true
		}
	}

	return false
}

// keepsKind reports whether a catalog hit's kind survives "-p:", "-ds:"
// and "-tb:".
func (g *grammar) keepsKind(k catalog.SearchObjectKind) bool {
	switch k {
	case catalog.SearchKindProject:
		return !g.dropProjects
	case catalog.SearchKindDataset:
		return !g.dropDatasets
	case catalog.SearchKindTable, catalog.SearchKindShardGroup, catalog.SearchKindRoutine, catalog.SearchKindModel:
		return !g.dropLeaves
	}

	return true
}
