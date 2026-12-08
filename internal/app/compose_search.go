package app

import (
	"context"
	"slices"
	"strings"

	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/compose"
)

const (
	maxSearchTerms      = 16
	maxColumnDepth      = 32
	maxMatchedColsTable = 20
)

type composeSearchEntry struct {
	hit      compose.TableSearchHit
	nameHits int
}

type composeSearchIndex struct {
	byKey map[string]*composeSearchEntry
}

func (idx *composeSearchIndex) add(ref, typ string, cols []string, nameHits int) {
	key := strings.ToLower(ref)
	if existing, ok := idx.byKey[key]; ok {
		mergeSearchEntry(existing, typ, cols, nameHits)

		return
	}

	if len(cols) > maxMatchedColsTable {
		cols = cols[:maxMatchedColsTable]
	}

	idx.byKey[key] = &composeSearchEntry{
		hit:      compose.TableSearchHit{Ref: ref, Type: typ, Columns: slices.Clone(cols)},
		nameHits: nameHits,
	}
}

func mergeSearchEntry(existing *composeSearchEntry, typ string, cols []string, nameHits int) {
	if existing.hit.Type == "" {
		existing.hit.Type = typ
	}

	if nameHits > existing.nameHits {
		existing.nameHits = nameHits
	}

	for _, c := range cols {
		if len(existing.hit.Columns) >= maxMatchedColsTable {
			return
		}

		if !slices.Contains(existing.hit.Columns, c) {
			existing.hit.Columns = append(existing.hit.Columns, c)
		}
	}
}

func (idx *composeSearchIndex) ranked() []compose.TableSearchHit {
	ranked := make([]*composeSearchEntry, 0, len(idx.byKey))
	for _, e := range idx.byKey {
		ranked = append(ranked, e)
	}

	slices.SortFunc(ranked, func(a, b *composeSearchEntry) int {
		if a.nameHits != b.nameHits {
			return b.nameHits - a.nameHits
		}

		if len(a.hit.Columns) != len(b.hit.Columns) {
			return len(b.hit.Columns) - len(a.hit.Columns)
		}

		return strings.Compare(strings.ToLower(a.hit.Ref), strings.ToLower(b.hit.Ref))
	})

	if len(ranked) > compose.MaxSearchTables {
		ranked = ranked[:compose.MaxSearchTables]
	}

	out := make([]compose.TableSearchHit, len(ranked))
	for i, e := range ranked {
		out[i] = e.hit
	}

	return out
}

// SearchComposeTables implements Compose's search_tables agent tool over data
// already in bqui: bqpls's local catalog cache (SearchCached + cached schemas)
// and datasets already loaded in the Explorer. It never issues remote listing
// calls.
func SearchComposeTables(ctx context.Context, st *catalog.Store, explorerTables []ObjectInfo, words string) []compose.TableSearchHit {
	terms := searchTerms(words)
	if len(terms) == 0 || ctx.Err() != nil {
		return nil
	}

	idx := &composeSearchIndex{byKey: make(map[string]*composeSearchEntry)}
	if st != nil {
		idx.addCatalogNameHits(ctx, st, words, terms)
		idx.addCachedSchemaHits(ctx, st, terms)
	}

	idx.addExplorerHits(ctx, st, explorerTables, terms)

	if ctx.Err() != nil {
		return nil
	}

	return idx.ranked()
}

func (idx *composeSearchIndex) addCatalogNameHits(ctx context.Context, st *catalog.Store, words string, terms []string) {
	upd := st.SearchCached(catalog.SearchRequest{
		Query:     words,
		Limit:     compose.MaxSearchTables * 2,
		LocalOnly: true,
		Kinds:     []catalog.SearchObjectKind{catalog.SearchKindTable, catalog.SearchKindShardGroup},
	})

	for _, h := range upd.Hits {
		if ctx.Err() != nil {
			return
		}

		ref := h.Project + "." + h.Dataset + "." + h.Name
		if h.Kind == catalog.SearchKindShardGroup {
			ref += "*"
		}

		var cols []string
		if h.Kind == catalog.SearchKindTable {
			if meta, ok := st.PeekTable(catalog.TableRef{Project: h.Project, Dataset: h.Dataset, Table: h.Name}); ok && meta != nil {
				cols = matchingColumnNames(meta.Schema, terms)
			}
		}

		idx.add(ref, string(h.TableType), cols, countRefMatches(ref, terms))
	}
}

func (idx *composeSearchIndex) addCachedSchemaHits(ctx context.Context, st *catalog.Store, terms []string) {
	for _, meta := range st.ListCachedTables() {
		if ctx.Err() != nil {
			return
		}

		if meta == nil {
			continue
		}

		ref := meta.Ref.Project + "." + meta.Ref.Dataset + "." + meta.Ref.Table
		if cols, nameHits, ok := matchTableAndCols(ref, meta.Schema, terms); ok {
			idx.add(ref, string(meta.Type), cols, nameHits)
		}
	}
}

func (idx *composeSearchIndex) addExplorerHits(ctx context.Context, st *catalog.Store, explorerTables []ObjectInfo, terms []string) {
	for _, o := range explorerTables {
		if ctx.Err() != nil {
			return
		}

		if !o.HasTableSchema() {
			continue
		}

		ref := o.FullID()
		if o.Kind == KindShardGroup {
			ref += "*"
		}

		var schema []catalog.ColumnMeta
		if st != nil {
			r := o.ObjectRef()
			if meta, ok := st.PeekTable(catalog.TableRef{Project: r.Project, Dataset: r.Dataset, Table: r.Table}); ok && meta != nil {
				schema = meta.Schema
			}
		}

		if cols, nameHits, ok := matchTableAndCols(ref, schema, terms); ok {
			idx.add(ref, o.TableType, cols, nameHits)
		}
	}
}

func searchTerms(words string) []string {
	fields := strings.Fields(strings.ToLower(words))
	out := make([]string, 0, min(len(fields), maxSearchTerms))

	for _, f := range fields {
		f = strings.Trim(f, "`.,;:")
		if f == "" || slices.Contains(out, f) {
			continue
		}

		out = append(out, f)
		if len(out) == maxSearchTerms {
			break
		}
	}

	return out
}

func countRefMatches(ref string, terms []string) int {
	low := strings.ToLower(ref)
	n := 0

	for _, t := range terms {
		if strings.Contains(low, t) {
			n++
		}
	}

	return n
}

func matchTableAndCols(ref string, schema []catalog.ColumnMeta, terms []string) (cols []string, nameHits int, ok bool) {
	lowRef := strings.ToLower(ref)

	var missing []string
	for _, t := range terms {
		if strings.Contains(lowRef, t) {
			nameHits++
		} else {
			missing = append(missing, t)
		}
	}

	if len(missing) == 0 {
		return matchingColumnNames(schema, terms), nameHits, true
	}

	if len(schema) == 0 {
		return nil, 0, false
	}

	matched := make([]bool, len(missing))
	walkColumnPaths(schema, "", 0, func(path, low string) bool {
		if markMissingTerms(low, missing, matched) || containsAnyTerm(low, terms) {
			if len(cols) < maxMatchedColsTable && !slices.Contains(cols, path) {
				cols = append(cols, path)
			}
		}

		return true
	})

	if slices.Contains(matched, false) {
		return nil, 0, false
	}

	return cols, nameHits, true
}

func matchingColumnNames(schema []catalog.ColumnMeta, terms []string) []string {
	if len(schema) == 0 {
		return nil
	}

	var cols []string
	walkColumnPaths(schema, "", 0, func(path, low string) bool {
		if containsAnyTerm(low, terms) && !slices.Contains(cols, path) {
			cols = append(cols, path)
		}

		return len(cols) < maxMatchedColsTable
	})

	return cols
}

func walkColumnPaths(fields []catalog.ColumnMeta, prefix string, depth int, visit func(path, low string) bool) bool {
	if depth > maxColumnDepth {
		return true
	}

	for _, f := range fields {
		path := prefix + f.Name
		if !visit(path, strings.ToLower(path)) {
			return false
		}

		if len(f.Fields) > 0 && !walkColumnPaths(f.Fields, path+".", depth+1, visit) {
			return false
		}
	}

	return true
}

func markMissingTerms(low string, missing []string, matched []bool) bool {
	hit := false
	for i, t := range missing {
		if strings.Contains(low, t) {
			matched[i] = true
			hit = true
		}
	}

	return hit
}

func containsAnyTerm(low string, terms []string) bool {
	for _, t := range terms {
		if strings.Contains(low, t) {
			return true
		}
	}

	return false
}
