package picker

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/search"
)

const (
	catalogLiveMinChars = 2
	catalogLiveDelay    = 200 * time.Millisecond
	catalogLiveTimeout  = 20 * time.Second
	catalogGrammarLimit = 200
)

var tableObjectKinds = []catalog.SearchObjectKind{
	catalog.SearchKindTable,
	catalog.SearchKindShardGroup,
	catalog.SearchKindDataset,
	catalog.SearchKindModel,
}

var nonProjectKinds = []catalog.SearchObjectKind{
	catalog.SearchKindDataset,
	catalog.SearchKindTable,
	catalog.SearchKindShardGroup,
	catalog.SearchKindRoutine,
	catalog.SearchKindModel,
}

var tableLeafObjectKinds = []catalog.SearchObjectKind{
	catalog.SearchKindTable,
	catalog.SearchKindShardGroup,
	catalog.SearchKindModel,
}

type catalogSearchPlan struct {
	trimmed          string
	query            search.Query
	terms            []search.Term
	isGrammar        bool
	tableObjectsOnly bool
	g                grammar
	scoreMatcher     *matcher
	reqs             []catalog.SearchRequest
	// window is the prompt's time window resolved at the search's instant,
	// and hides holds the -between: windows: every hit shown must pass
	// both on its own times (keep).
	window catalog.TimeWindow
	hides  search.Query
}

// keep reports whether a hit passes the plan's windows.
func (p *catalogSearchPlan) keep(h catalog.SearchHit) bool {
	return app.KeepCatalogHit(h, p.window, p.hides)
}

// searches reports whether the plan names anything to search: text, or a
// time window alone.
func (p *catalogSearchPlan) searches() bool {
	return p.trimmed != "" && !p.query.Empty() || !p.window.Empty()
}

// buildCatalogPlan states m's prompt for the catalog. A time window alone
// searches too (every object in it), and a window no time fits searches
// nothing.
func (s *Session) buildCatalogPlan(m *matcher) catalogSearchPlan {
	trimmed := strings.TrimSpace(m.Prompt)
	win := m.g.window()
	if trimmed == "" && win.IsZero() || win.Empty() {
		return catalogSearchPlan{}
	}
	window := app.CatalogWindow(win, m.g.now)
	query := search.Parse(trimmed, app.ExplorerGrammar)
	terms := query.Terms()
	isGrammar := isExplorerGrammarQuery(trimmed, terms) || !window.Empty()
	plan := catalogSearchPlan{
		trimmed:          trimmed,
		query:            query,
		terms:            terms,
		isGrammar:        isGrammar,
		tableObjectsOnly: m.TableObjectsOnly,
		g:                m.g,
		window:           window,
		hides:            m.g.files.At(m.g.now),
	}
	if !isGrammar {
		plan.scoreMatcher = compileNameMatcher(trimmed)
		req := catalog.SearchRequest{
			Query:            trimmed,
			Limit:            resultLimit,
			PriorityProjects: s.opts.Explorer.PriorityProjects,
			PriorityDatasets: s.opts.Explorer.PriorityDatasets,
		}
		if m.TableObjectsOnly {
			req.Kinds = tableObjectKinds
		}
		plan.reqs = appendFoldedCatalogReqs([]catalog.SearchRequest{req})
		return plan
	}
	plan.scoreMatcher = compileNameMatcher(bestScoringTerm(terms))
	pred, queries := catalogGrammarPredicate(terms)
	pred.Window = window
	if len(queries) == 0 {
		if app.PredicateText(pred) == "" && !app.HasPositiveLabel(pred) && window.Empty() {
			// Exclusions alone name nothing to list.
			return plan
		}
		queries = []string{""}
	}
	base := catalog.SearchRequest{
		Predicate:        pred,
		Limit:            catalogGrammarLimit,
		Kinds:            catalogGrammarKinds(terms, m.TableObjectsOnly),
		PriorityProjects: s.opts.Explorer.PriorityProjects,
		PriorityDatasets: s.opts.Explorer.PriorityDatasets,
	}
	for _, q := range queries {
		req := base
		req.Query = q
		plan.reqs = append(plan.reqs, req)
	}
	plan.reqs = appendFoldedCatalogReqs(plan.reqs)
	return plan
}

// catalogGrammarPredicate splits the grammar's terms between what the
// catalog applies before its limit (the predicate) and the positive bare
// terms, the longest two of which become the requests' queries. The
// predicate holds what the catalog matches on the same fields as
// matchCatalogTerm does afterwards: p:, ds: and tb: on the project, dataset
// and object name, l: on the labels, and negated bare terms on any of them (Any, as the
// Explorer sends them; the client filter also drops a detail-text match).
// Positive bare terms stay out of it, because they may match a hit's
// detail text (its type or location), which the catalog does not hold.
func catalogGrammarPredicate(terms []search.Term) (p catalog.SearchPredicate, queries []string) {
	for _, t := range terms {
		var f *catalog.TextFilter
		switch t.Field {
		case "p":
			f = &p.Project
		case "ds":
			f = &p.Dataset
		case "tb":
			f = &p.Leaf
		case "l":
			key, value, _ := strings.Cut(t.Text, "=")
			p.Labels = append(p.Labels, catalog.LabelFilter{Key: key, Value: value, Negated: t.Negated})
			continue
		case "":
			if !t.Negated {
				if !slices.Contains(queries, t.Text) {
					queries = append(queries, t.Text)
				}
				continue
			}
			f = &p.Any
		default:
			continue
		}
		if t.Negated {
			f.MustNot = append(f.MustNot, t.Text)
		} else {
			f.Must = append(f.Must, t.Text)
		}
	}
	slices.SortStableFunc(queries, func(a, b string) int { return len(b) - len(a) })
	return p, queries[:min(len(queries), 2)]
}

// predicateFilters lists p's text filters.
func predicateFilters(p *catalog.SearchPredicate) []*catalog.TextFilter {
	return []*catalog.TextFilter{&p.Project, &p.Dataset, &p.Leaf, &p.Any}
}

// foldPredicate returns p with its positive terms accent-folded and
// lowercased, and false when no term changes. The catalog compares without
// folding accents; the negated terms stay as typed, and emitCatalogHits
// applies them folded.
func foldPredicate(p catalog.SearchPredicate) (catalog.SearchPredicate, bool) {
	changed := false
	out := p
	for _, f := range predicateFilters(&out) {
		must := slices.Clone(f.Must)
		for i, t := range must {
			if folded, ok := foldTerm(t); ok {
				must[i] = folded
				changed = true
			}
		}
		f.Must = must
	}
	return out, changed
}

// foldTerm returns a non-ASCII term accent-folded and lowercased, and false
// when that changes nothing.
func foldTerm(t string) (string, bool) {
	if search.IndexNonASCII(t) < 0 {
		return t, false
	}
	folded := strings.ToLower(search.Fold(t))
	if folded == "" || strings.EqualFold(folded, t) {
		return t, false
	}
	return folded, true
}

// appendFoldedCatalogReqs adds, for each request with a non-ASCII query or
// positive predicate term, a copy with those accent-folded and lowercased,
// so typing "cartão" also finds ASCII catalog names like "cartao" in
// bqlang/catalog.
func appendFoldedCatalogReqs(reqs []catalog.SearchRequest) []catalog.SearchRequest {
	base := len(reqs)
	for i := range base {
		q, queryFolded := foldTerm(reqs[i].Query)
		pred, predFolded := foldPredicate(reqs[i].Predicate)
		if !queryFolded && !predFolded {
			continue
		}
		dup := false
		for j := range reqs {
			if !predFolded && strings.EqualFold(reqs[j].Query, q) {
				dup = true
				break
			}
		}
		if !dup {
			alt := reqs[i]
			alt.Query, alt.Predicate = q, pred
			reqs = append(reqs, alt)
		}
	}
	return reqs
}

func compileNameMatcher(raw string) *matcher {
	cleaned := strings.TrimSpace(strings.ReplaceAll(raw, "`", ""))
	if cleaned == "" {
		return nil
	}
	sub, err := compile(Request{Prompt: cleaned, Mode: Names})
	if err != nil {
		return nil
	}
	return &sub
}

func isExplorerGrammarQuery(trimmed string, terms []search.Term) bool {
	if len(terms) > 1 || strings.Contains(trimmed, `"`) {
		return true
	}
	for _, t := range terms {
		if t.Field != "" || t.Negated {
			return true
		}
	}
	return false
}

func bestScoringTerm(terms []search.Term) string {
	var bestTB, bestBare, bestDS, bestPJ string
	for _, t := range terms {
		if t.Negated {
			continue
		}
		switch t.Field {
		case "tb":
			bestTB = longer(bestTB, t.Text)
		case "":
			bestBare = longer(bestBare, t.Text)
		case "ds":
			bestDS = longer(bestDS, t.Text)
		case "p":
			bestPJ = longer(bestPJ, t.Text)
		}
	}
	for _, s := range []string{bestTB, bestBare, bestDS, bestPJ} {
		if s != "" {
			return s
		}
	}
	return ""
}

func longer(a, b string) string {
	if len(b) > len(a) {
		return b
	}
	return a
}

func catalogGrammarKinds(terms []search.Term, tableObjectsOnly bool) []catalog.SearchObjectKind {
	var hasTB, hasDS bool
	for _, t := range terms {
		if t.Negated {
			continue
		}
		switch t.Field {
		case "tb":
			hasTB = true
		case "ds", "l":
			// Datasets and their leaves have labels; projects have none.
			hasDS = true
		}
	}
	if hasTB {
		if tableObjectsOnly {
			return tableLeafObjectKinds
		}
		return catalog.SearchKindsLeaf()
	}
	if hasDS {
		if tableObjectsOnly {
			return tableObjectKinds
		}
		return nonProjectKinds
	}
	if tableObjectsOnly {
		return tableObjectKinds
	}
	return nil
}

func (s *Session) searchCatalogNames(ctx context.Context, m *matcher, out *sendHits) error {
	plan := s.buildCatalogPlan(m)
	if !plan.searches() {
		return nil
	}
	s.searchExplorerObjects(ctx, m, &plan, out)

	var truncated bool
	if s.catalog != nil {
		for _, req := range plan.reqs {
			if err := ctx.Err(); err != nil {
				return err
			}
			req.LocalOnly = true
			res := s.catalog.Names(ctx, req)
			s.emitCatalogHits(res.Hits, &plan, out)
			truncated = truncated || res.Truncated
			if res.Err != nil {
				return res.Err
			}
		}
	}
	if truncated {
		out.flush("Catalog name matches limited")
	} else {
		out.flush("")
	}

	return s.searchCatalogLive(ctx, &plan, out)
}

func (s *Session) searchCatalogLive(ctx context.Context, plan *catalogSearchPlan, out *sendHits) error {
	cs := s.opts.Explorer.CatalogSearch
	liveReqs := filterLiveRequests(plan.reqs)
	if cs == nil || len(liveReqs) == 0 {
		return nil
	}
	if err := s.waitLiveDelay(ctx); err != nil {
		return err
	}
	var (
		truncated bool
		firstErr  error
	)
	for _, req := range liveReqs {
		trunc, err := s.runLiveCatalogReq(ctx, cs, req, plan, out)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		truncated = truncated || trunc
		if err != nil && !errors.Is(err, context.Canceled) && firstErr == nil {
			firstErr = err
		}
	}
	if truncated {
		out.flush("Catalog name matches limited")
	}
	return firstErr
}

// filterLiveRequests keeps the requests whose query and positive predicate
// terms together are long enough to search BigQuery for.
func filterLiveRequests(reqs []catalog.SearchRequest) []catalog.SearchRequest {
	out := make([]catalog.SearchRequest, 0, len(reqs))
	for _, req := range reqs {
		if utf8.RuneCountInString(req.Query+app.PredicateText(req.Predicate)) >= catalogLiveMinChars {
			out = append(out, req)
		}
	}
	return out
}

func (s *Session) waitLiveDelay(ctx context.Context) error {
	if s.catalog == nil || s.liveDelay <= 0 {
		return nil
	}
	timer := time.NewTimer(s.liveDelay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (s *Session) runLiveCatalogReq(
	ctx context.Context,
	cs app.CatalogSearch,
	req catalog.SearchRequest,
	plan *catalogSearchPlan,
	out *sendHits,
) (bool, error) {
	liveCtx, cancel := context.WithTimeout(ctx, catalogLiveTimeout)
	defer cancel()
	req.LocalOnly = false
	final := cs.Search(liveCtx, req, func(u catalog.SearchUpdate) {
		if u.Phase != catalog.SearchPhaseDone && ctx.Err() == nil {
			s.emitCatalogHits(u.Hits, plan, out)
			out.flush("")
		}
	})
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	s.emitCatalogHits(final.Hits, plan, out)
	return final.Truncated, final.Err
}

func (s *Session) emitCatalogHits(hits []catalog.SearchHit, plan *catalogSearchPlan, out *sendHits) {
	for i, obj := range hits {
		obj = s.withExplorerTimes(obj)
		if !allowsCatalogKind(obj.Kind, plan.tableObjectsOnly) || !plan.g.keepsKind(obj.Kind) || !plan.keep(obj) {
			continue
		}
		if plan.isGrammar {
			row := catalogHitRow(obj)
			if !matchesCatalogGrammar(plan.terms, &row) {
				continue
			}
		}
		h := catalogHit(obj)
		h.Score = max(catalogNameScore(plan.scoreMatcher, obj), 3000-i) + s.catalogPriorityBonus(obj)
		out.add(h)
	}
}

// objectKey names a catalog object of one kind, in lower case.
type objectKey struct {
	kind catalog.SearchObjectKind
	ref  catalog.TableRef
}

// objectTimes are the times the Explorer knows for one object.
type objectTimes struct{ created, modified time.Time }

// explorerTimes maps each loaded Explorer object with a known time to its
// times, built once per session: the snapshot does not change.
func (s *Session) explorerTimes() map[objectKey]objectTimes {
	s.explorerTimesOnce.Do(func() {
		for _, entry := range s.opts.Explorer.Objects {
			h, ok := explorerEntryHit(entry)
			if !ok || h.CreationTime.IsZero() && h.ModifiedTime.IsZero() {
				continue
			}

			if s.explorerTimesByKey == nil {
				s.explorerTimesByKey = make(map[objectKey]objectTimes)
			}

			s.explorerTimesByKey[objectKey{h.Kind, tableRefKey(h.Project, h.Dataset, h.Name)}] = objectTimes{h.CreationTime, h.ModifiedTime}
		}
	})

	return s.explorerTimesByKey
}

// withExplorerTimes returns h with the times the loaded Explorer knows
// for the same object: its creation time when h has none, and the later
// modification time. bqlang's unwindowed hits carry no times, so a
// -between: window would otherwise keep a table the Explorer hides.
func (s *Session) withExplorerTimes(h catalog.SearchHit) catalog.SearchHit {
	t, ok := s.explorerTimes()[objectKey{h.Kind, tableRefKey(h.Project, h.Dataset, h.Name)}]
	if !ok {
		return h
	}

	if h.CreationTime.IsZero() {
		h.CreationTime = t.created
	}

	if t.modified.After(h.ModifiedTime) {
		h.ModifiedTime = t.modified
	}

	return h
}

func (s *Session) catalogPriorityBonus(obj catalog.SearchHit) int {
	if obj.Dataset != "" && len(s.priorityDatasets) > 0 {
		if _, ok := s.priorityDatasets[datasetKey(obj.Project, obj.Dataset)]; ok {
			return 100
		}
	}
	if obj.Project != "" && len(s.priorityProjects) > 0 {
		if _, ok := s.priorityProjects[strings.ToLower(obj.Project)]; ok {
			return 50
		}
	}
	return 0
}

func datasetKey(project, dataset string) catalog.DatasetRef {
	return catalog.DatasetRef{
		Project: strings.ToLower(strings.TrimSpace(project)),
		Dataset: strings.ToLower(strings.TrimSpace(dataset)),
	}
}

type catalogSearchRow struct {
	kind   catalog.SearchObjectKind
	proj   string
	ds     string
	name   string
	title  string
	detail string
	labels map[string]string
}

func (r *catalogSearchRow) Field(name string) (string, bool) {
	display := r.name
	if r.title != "" {
		display = r.title
	}
	switch name {
	case "tb":
		return display, isCatalogTableKind(r.kind)
	case "ds":
		return r.ds, r.ds != ""
	case "p":
		return r.proj, r.proj != ""
	case "name":
		return display, true
	case "detail":
		return r.detail, true
	}
	return "", false
}

// isCatalogTableKind reports whether tb: matches a hit: every dataset leaf,
// which is what bqlang's SearchKindsLeaf lists.
func isCatalogTableKind(k catalog.SearchObjectKind) bool {
	return slices.Contains(catalog.SearchKindsLeaf(), k)
}

func allowsCatalogKind(k catalog.SearchObjectKind, tableObjectsOnly bool) bool {
	if !tableObjectsOnly {
		return true
	}
	switch k {
	case catalog.SearchKindTable, catalog.SearchKindShardGroup, catalog.SearchKindDataset, catalog.SearchKindModel:
		return true
	case catalog.SearchKindProject, catalog.SearchKindRoutine:
		return false
	default:
		return false
	}
}

func catalogHitRow(obj catalog.SearchHit) catalogSearchRow {
	return catalogSearchRow{
		kind:   obj.Kind,
		proj:   obj.Project,
		ds:     obj.Dataset,
		name:   obj.Name,
		detail: catalogHitDetail(obj),
		labels: obj.Labels,
	}
}

func catalogHitDetail(obj catalog.SearchHit) string {
	var parts []string
	switch obj.Kind {
	case catalog.SearchKindDataset:
		parts = append(parts, obj.Location)
	case catalog.SearchKindTable:
		if obj.TableType != "" {
			parts = append(parts, strings.ToLower(strings.ReplaceAll(string(obj.TableType), "_", " ")))
		}
	case catalog.SearchKindShardGroup:
		parts = append(parts, "date-sharded table")
	case catalog.SearchKindRoutine:
		if obj.RoutineType != "" {
			parts = append(parts, strings.ToLower(strings.ReplaceAll(obj.RoutineType, "_", " ")))
		}
	case catalog.SearchKindModel:
		parts = append(parts, "model", strings.ToLower(obj.ModelType))
	case catalog.SearchKindProject:
	}
	if obj.FriendlyName != "" {
		parts = append(parts, obj.FriendlyName)
	}
	return strings.TrimSpace(strings.Join(parts, " "))
}

func matchesCatalogGrammar(terms []search.Term, row *catalogSearchRow) bool {
	for _, t := range terms {
		if !matchCatalogTerm(t, row) {
			return false
		}
	}
	return true
}

func matchCatalogTerm(t search.Term, row *catalogSearchRow) bool {
	if t.Field == "l" {
		return search.LabelHit(row.labels, t.Text) != t.Negated
	}
	if t.Field != "" {
		return rowFieldContains(row, t.Field, t.Text) != t.Negated
	}
	if t.Negated {
		return !rowFieldContains(row, "name", t.Text) &&
			!rowFieldContains(row, "detail", t.Text) &&
			!rowFieldContains(row, "ds", t.Text) &&
			!rowFieldContains(row, "p", t.Text)
	}
	return rowFieldContains(row, "name", t.Text) ||
		rowFieldContains(row, "detail", t.Text) ||
		rowFieldContains(row, "ds", t.Text) ||
		rowFieldContains(row, "p", t.Text)
}

func violatesNegatedTerms(terms []search.Term, row *catalogSearchRow) bool {
	for _, t := range terms {
		if t.Negated && !matchCatalogTerm(t, row) {
			return true
		}
	}
	return false
}

func rowFieldContains(row *catalogSearchRow, field, needle string) bool {
	text, ok := row.Field(field)
	return ok && search.ContainsFold(text, needle)
}

func (s *Session) searchExplorerObjects(ctx context.Context, m *matcher, plan *catalogSearchPlan, out *sendHits) {
	objects := s.opts.Explorer.Objects
	if len(objects) == 0 {
		return
	}
	matchedProjects := make(map[string]bool)
	matchedDatasets := make(map[catalog.DatasetRef]bool)
	matchedShards := make(map[catalog.TableRef]bool)
	targetsShards := promptTargetsShardDigits(plan.trimmed, plan.terms)

	for _, entry := range objects {
		if ctx.Err() != nil {
			return
		}
		obj, ok := explorerEntryHit(entry)
		if !ok {
			continue
		}
		row := catalogSearchRow{
			kind:   obj.Kind,
			proj:   obj.Project,
			ds:     obj.Dataset,
			name:   obj.Name,
			title:  entry.Title,
			detail: entry.Detail,
			labels: obj.Labels,
		}
		direct, nameScore := matchExplorerEntry(plan, obj, &row)
		if direct {
			recordContainerMatch(obj, matchedProjects, matchedDatasets, matchedShards)
		}
		if !allowsCatalogKind(obj.Kind, m.TableObjectsOnly) || !m.g.keepsKind(obj.Kind) {
			continue
		}
		if entry.IsShardChild && !targetsShards && shardParentMatched(obj, matchedShards) {
			continue
		}
		ancestor := !direct && hasAncestorMatch(obj, matchedProjects, matchedDatasets) && !violatesNegatedTerms(plan.terms, &row)
		// A container's text match passes down; a window does not: each
		// object must be in it on its own times.
		if !direct && !ancestor || !plan.keep(obj) {
			continue
		}
		h := catalogHit(obj)
		h.Score = explorerEntryScore(direct, nameScore, &row, plan.terms) + s.catalogPriorityBonus(obj)
		out.add(h)
	}
}

func matchExplorerEntry(plan *catalogSearchPlan, obj catalog.SearchHit, row *catalogSearchRow) (bool, int) {
	if plan.isGrammar {
		if !matchesCatalogGrammar(plan.terms, row) {
			return false, 0
		}
		return true, catalogNameScore(plan.scoreMatcher, obj)
	}
	nameScore := catalogNameScore(plan.scoreMatcher, obj)
	if nameScore > 0 || plan.query.Match(row) {
		return true, nameScore
	}
	return false, 0
}

func explorerEntryScore(direct bool, nameScore int, row *catalogSearchRow, terms []search.Term) int {
	if !direct {
		return 1500
	}
	if nameScore > 0 {
		return nameScore
	}
	for _, t := range terms {
		if !t.Negated && (rowFieldContains(row, "name", t.Text) || rowFieldContains(row, "ds", t.Text) || rowFieldContains(row, "p", t.Text)) {
			return 3000
		}
	}
	return 2800
}

func recordContainerMatch(
	obj catalog.SearchHit,
	projects map[string]bool,
	datasets map[catalog.DatasetRef]bool,
	shards map[catalog.TableRef]bool,
) {
	switch obj.Kind {
	case catalog.SearchKindProject:
		projects[strings.ToLower(obj.Project)] = true
	case catalog.SearchKindDataset:
		datasets[datasetKey(obj.Project, obj.Dataset)] = true
	case catalog.SearchKindShardGroup:
		shards[tableRefKey(obj.Project, obj.Dataset, obj.Name)] = true
	case catalog.SearchKindTable, catalog.SearchKindRoutine, catalog.SearchKindModel:
	}
}

func hasAncestorMatch(
	obj catalog.SearchHit,
	projects map[string]bool,
	datasets map[catalog.DatasetRef]bool,
) bool {
	if obj.Kind == catalog.SearchKindProject {
		return false
	}
	if projects[strings.ToLower(obj.Project)] {
		return true
	}
	return obj.Kind != catalog.SearchKindDataset && datasets[datasetKey(obj.Project, obj.Dataset)]
}

func shardParentMatched(obj catalog.SearchHit, shards map[catalog.TableRef]bool) bool {
	prefix := dateShardPrefix(obj.Name, obj.TableType)
	return prefix != "" && shards[tableRefKey(obj.Project, obj.Dataset, prefix)]
}

// explorerEntryHit is the catalog hit for a loaded Explorer object, with
// the times the Explorer knows for it.
func explorerEntryHit(entry app.ExplorerEntry) (catalog.SearchHit, bool) {
	h, ok := explorerEntryObject(entry)
	h.CreationTime, h.ModifiedTime = entry.Info.Created, entry.Info.Modified

	return h, ok
}

func explorerEntryObject(entry app.ExplorerEntry) (catalog.SearchHit, bool) {
	o := entry.Info
	if o.Project == "" {
		return catalog.SearchHit{}, false
	}
	switch o.Kind {
	case app.KindProject:
		return catalog.SearchHit{Kind: catalog.SearchKindProject, Project: o.Project, Name: o.Project}, true
	case app.KindDataset:
		return catalog.SearchHit{Kind: catalog.SearchKindDataset, Project: o.Project, Dataset: o.Dataset, Name: o.Dataset, Location: entry.Detail, Labels: o.Labels}, true
	case app.KindTable, app.KindView, app.KindMaterializedView, app.KindExternalTable, app.KindSnapshot:
		return catalog.SearchHit{Kind: catalog.SearchKindTable, Project: o.Project, Dataset: o.Dataset, Name: o.Name, TableType: catalog.TableType(o.TableType), Labels: o.Labels}, true
	case app.KindShardGroup:
		newest := ""
		if len(o.Shards) > 0 {
			newest = o.Shards[0]
		}
		return catalog.SearchHit{Kind: catalog.SearchKindShardGroup, Project: o.Project, Dataset: o.Dataset, Name: o.Name, NewestShard: newest, ShardCount: len(o.Shards), TableType: catalog.TableTypeTable}, true
	case app.KindRoutine:
		return catalog.SearchHit{Kind: catalog.SearchKindRoutine, Project: o.Project, Dataset: o.Dataset, Name: o.Name, RoutineType: strings.ToUpper(strings.ReplaceAll(entry.Detail, " ", "_"))}, true
	case app.KindModel:
		return catalog.SearchHit{Kind: catalog.SearchKindModel, Project: o.Project, Dataset: o.Dataset, Name: o.Name, ModelType: strings.ToUpper(strings.TrimPrefix(entry.Detail, "model · "))}, true
	case app.KindRoot, app.KindSection, app.KindPlaceholder:
		return catalog.SearchHit{}, false
	default:
		return catalog.SearchHit{}, false
	}
}

func promptTargetsShardDigits(trimmed string, terms []search.Term) bool {
	if hasShardDigitHint(trimmed) {
		return true
	}
	for _, t := range terms {
		if !t.Negated && hasShardDigitHint(t.Text) {
			return true
		}
	}
	return false
}

func hasShardDigitHint(s string) bool {
	run := 0
	for i := range len(s) {
		if s[i] >= '0' && s[i] <= '9' {
			run++
			if run >= 4 {
				return true
			}
		} else {
			run = 0
		}
	}
	if sep := strings.LastIndexAny(s, "_-"); sep >= 0 && sep+1 < len(s) {
		for i := sep + 1; i < len(s); i++ {
			if s[i] < '0' || s[i] > '9' {
				return false
			}
		}
		return true
	}
	return false
}
