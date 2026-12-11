package picker

import (
	"strings"

	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/search"
)

// Grammar is Telescope's search grammar (docs/search-grammar.md, sections
// 2.1 and 2.2): the catalog's p:, ds: and tb:, as the Explorer reads them,
// and j: (job:) and u: (user:) for jobs, q: for SQL bodies and w: for
// workbooks. Its synonyms come from the one prefix table in package search.
var Grammar = search.NewSchema(app.ExplorerGrammar.Default, "p", "ds", "tb", "j", "u", "q", "w")

// Help is Telescope's search-syntax help: Grammar's, and the kind
// exclusions an empty negated qualifier gives (grammar.exclude).
func Help() string {
	return search.Help(Grammar) +
		"\n\n-p:, -ds:, -tb:, -j: or -w: with no value drops projects, datasets, tables, jobs or queries; -q: skips SQL text."
}

// grammar holds the terms Telescope applies itself, outside the matcher
// and the catalog's grammar: the job, user, SQL and workbook qualifiers,
// and the commands an empty negated qualifier gives ("-j:" drops jobs).
type grammar struct {
	jobs, users, sql, books []search.Term
	// words are the remaining positive bare terms. With a positive q: the
	// search greps SQL, and each word must also appear in the hit's name
	// or SQL.
	words []string

	// projects are the p: terms, which a job's project must pass. jobPrompt
	// is the prompt without the catalog's qualifiers (p:, ds:, tb:), which
	// the job matcher reads. catalogOnly is set by a positive ds: or tb:,
	// which name catalog objects and so no job.
	projects    []search.Term
	jobPrompt   string
	catalogOnly bool
	// parsed is set once parseGrammar has read a prompt. A grep mode skips
	// parsing, and jobPrompt then means nothing.
	parsed bool

	dropProjects, dropDatasets, dropLeaves bool
	dropJobs, dropQueries, noSQL           bool
}

// isCatalogQualifier reports whether t is one of the catalog's qualifiers,
// which the job matcher does not read.
func isCatalogQualifier(t search.Term) bool {
	switch t.Field {
	case "p", "ds", "tb":
		return true
	}

	return false
}

// splitJobTerms sets the job matcher's prompt from rest, the prompt the
// matcher and the catalog read, and the job filters its catalog qualifiers
// give.
func (g *grammar) splitJobTerms(rest string) {
	g.parsed = true
	jobPrompt, taken := search.Extract(rest, Grammar, isCatalogQualifier)
	if len(taken) == 0 {
		g.jobPrompt = rest

		return
	}

	g.jobPrompt = strings.TrimSpace(jobPrompt)

	for _, t := range taken {
		switch {
		case t.Field == "p":
			g.projects = append(g.projects, t)
		case !t.Negated:
			g.catalogOnly = true
		}
	}
}

// telescopeOwned reports whether Telescope applies t itself rather than the
// matcher: its own qualifiers, and every qualifier with an empty value
// (positive ones add nothing while they are typed; negated ones are
// commands).
func telescopeOwned(t search.Term) bool {
	switch t.Field {
	case "j", "u", "q", "w":
		return true
	case "":
		return false
	}

	return t.Text == ""
}

// parseGrammar splits prompt into what the matcher and the catalog search
// (rest, with its other terms as typed) and the terms Telescope applies.
func parseGrammar(prompt string) (rest string, g grammar) {
	rest, taken := search.Extract(prompt, Grammar, telescopeOwned)
	if len(taken) == 0 {
		g.splitJobTerms(prompt)

		return prompt, g
	}

	rest = strings.TrimSpace(rest)
	g.splitJobTerms(rest)

	for _, t := range taken {
		if t.Text == "" {
			if t.Negated {
				g.exclude(t.Field)
			}

			continue
		}

		switch t.Field {
		case "j":
			g.jobs = append(g.jobs, t)
		case "u":
			g.users = append(g.users, t)
		case "q":
			g.sql = append(g.sql, t)
		case "w":
			g.books = append(g.books, t)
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

// apply narrows r for g: sources the qualifiers rule out go, a positive q:
// greps SQL for its longest value, and a prompt left empty by the
// qualifiers lists every candidate by name, for the qualifiers to filter.
func (g *grammar) apply(r Request, rest string) Request {
	r.Prompt = rest

	if positive(g.jobs) || positive(g.users) {
		r.Sources &= Jobs
	}

	if positive(g.books) {
		r.Sources &= Queries | Snapshots
	}

	if g.dropJobs || g.catalogOnly {
		r.Sources &^= Jobs
	}

	if g.dropQueries {
		r.Sources &^= Queries | Snapshots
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

// keepJob reports whether a job row passes j:, u:, p: and q:.
func (g *grammar) keepJob(row *app.JobRow) bool {
	return holds(g.jobs, row.Ref.JobID) && holds(g.users, row.User) && holds(g.projects, row.Ref.Project) &&
		g.keepSQL(row.Ref.JobID, row.SQL)
}

// jobRequest is r as the job matcher reads it: without the catalog's
// qualifiers, and by name when they were all it had. ok is false when r
// needs no change (no catalog qualifier, or an SQL grep, whose prompt is
// already q:'s value).
func (g *grammar) jobRequest(r Request) (Request, bool) {
	if !g.parsed || g.greps() || g.jobPrompt == r.Prompt {
		return r, false
	}

	r.Prompt = g.jobPrompt
	if r.Prompt == "" && (r.Mode == SQL || r.Mode == Metadata) {
		r.Mode = Names
	}

	return r, true
}

// keepQuery reports whether a saved query, an open tab or a snapshot of one
// passes w: (its workbook or path) and q: (its SQL, "" when unread: a name
// match is then kept only without q:).
func (g *grammar) keepQuery(q fileName, sql string) bool {
	return g.keepBook(q) && g.keepSQL(q.qualified, sql)
}

// keepBook reports whether a query's workbook or path passes w:.
func (g *grammar) keepBook(q fileName) bool { return holds(g.books, q.Workbook, q.Path) }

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
