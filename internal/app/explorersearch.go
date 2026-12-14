package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/search"
)

// CatalogSearch finds objects in the catalog index. Its methods may be
// called from any goroutine.
type CatalogSearch interface {
	// Search reports cached matches at once (SearchPhaseLocal), then
	// fills missing listings from BigQuery and reports again; it returns
	// the final result.
	Search(ctx context.Context, req catalog.SearchRequest, onUpdate func(catalog.SearchUpdate)) catalog.SearchUpdate
	// Prefetch asks the index to list a project or dataset soon.
	Prefetch(scope catalog.IndexScope)
}

// SearchStatus is what the explorer's catalog search is doing, for the
// status bar. The zero value means no search.
type SearchStatus struct {
	Active   bool                // a filter is being searched or shown
	Phase    catalog.SearchPhase // local, remote or done
	Matches  int                 // results shown from the index
	Coverage catalog.IndexCoverage
	Err      error
}

const (
	searchMinChars = 2                      // shorter filters search the loaded tree only
	searchLimit    = 50                     // results asked of the index, and placed
	searchDelay    = 200 * time.Millisecond // typing pause before searching
	searchTimeout  = 20 * time.Second       // a search's whole budget, BigQuery calls included
)

// explorerSearch is the filter's catalog search state. Hits the loaded
// tree lacks are placed in it as nodes the search added: under a project
// or dataset that has not loaded, or as a project that is not pinned.
// Loading such a container replaces them with the real listing; clearing
// the filter removes what is left.
type explorerSearch struct {
	cs       CatalogSearch
	onStatus func(SearchStatus)

	gen      int
	cancel   context.CancelFunc
	inFlight bool

	added    map[uint64]bool     // nodes the search added
	hits     map[uint64]bool     // nodes that are results, added or not
	holders  map[uint64]bool     // unloaded containers the search marked searched
	lastHits []catalog.SearchHit // latest hits for re-overlaying after async loads
}

// SetCatalogSearch lets the filter search the catalog index as well as
// the loaded tree (nil: only the tree). onStatus, which may be nil, hears
// the search's progress on the UI thread. UI thread.
func (e *Explorer) SetCatalogSearch(cs CatalogSearch, onStatus func(SearchStatus)) {
	e.search.cs, e.search.onStatus = cs, onStatus
}

// IsSearchResult reports whether id is a node the catalog search added.
func (e *Explorer) IsSearchResult(id uint64) bool { return e.search.added[id] }

// searchStatus reports st to the status hook, if any.
func (e *Explorer) searchStatus(st SearchStatus) {
	if e.search.onStatus != nil {
		e.search.onStatus(st)
	}
}

// RefreshSearch searches the index again for the current filter, as the
// index grows during a first load; it does nothing while a search runs.
// UI thread.
func (e *Explorer) RefreshSearch() {
	if e.search.inFlight || e.search.cs == nil || utf8.RuneCountInString(e.filter) < searchMinChars {
		return
	}

	e.searchCatalog()
}

// NoteSelected tells the index the user picked a search result, so it
// lists the result's project or dataset soon (opening a searched
// container loads nothing, so this is how the index hears of it). UI
// thread.
func (e *Explorer) NoteSelected(id uint64) {
	if !e.search.added[id] || e.search.cs == nil {
		return
	}

	o := e.info[id]
	e.search.cs.Prefetch(catalog.IndexScope{Project: o.Project, Dataset: o.Dataset})
}

// catalogPredicate states the explorer filter for the catalog search. tb: is
// the table-like name, ds: the dataset and p: the project; a bare term matches
// a project, dataset or object name, and l: a label ("key=value", "key" or
// "=value"). Negated terms exclude. Other qualifiers describe no catalog
// object and are left out. The catalog holds no detail text, so a bare term
// does not match it there.
func catalogPredicate(q search.Query) catalog.SearchPredicate {
	var p catalog.SearchPredicate

	for _, t := range q.Terms() {
		f := &p.Any

		switch t.Field {
		case "":
		case "tb":
			f = &p.Leaf
		case "ds":
			f = &p.Dataset
		case "p":
			f = &p.Project
		case "l":
			key, value, _ := strings.Cut(t.Text, "=")
			p.Labels = append(p.Labels, catalog.LabelFilter{Key: key, Value: value, Negated: t.Negated})

			continue
		default:
			continue
		}

		if t.Negated {
			f.MustNot = append(f.MustNot, t.Text)
		} else {
			f.Must = append(f.Must, t.Text)
		}
	}

	return p
}

// CatalogWindow resolves the search window w at now for the catalog: the
// zero TimeWindow when w is zero. A window no time fits (w.Empty) has no
// catalog form; callers skip the catalog search for it.
func CatalogWindow(w search.Window, now time.Time) catalog.TimeWindow {
	since, until := w.Bounds(now)

	return catalog.TimeWindow{Since: since, Until: until}
}

// PredicateText joins p's positive text terms: "" when it has none.
func PredicateText(p catalog.SearchPredicate) string {
	var b strings.Builder

	for _, f := range []catalog.TextFilter{p.Project, p.Dataset, p.Leaf, p.Any} {
		for _, t := range f.Must {
			b.WriteString(t)
		}
	}

	return b.String()
}

// HasPositiveLabel reports whether p requires a label, which names objects
// to list even without text.
func HasPositiveLabel(p catalog.SearchPredicate) bool {
	for _, l := range p.Labels {
		if !l.Negated {
			return true
		}
	}

	return false
}

// KeepCatalogHit reports whether a catalog hit passes the window w and q's
// -between: windows, on the times the hit carries. bqlang applies w to its
// own hits; this is the one shared test, for the Explorer and Telescope,
// and it also covers hits that come from elsewhere (loaded Explorer
// objects, Grep Metadata). A hit without times passes a hide window.
func KeepCatalogHit(h catalog.SearchHit, w catalog.TimeWindow, q search.Query) bool {
	return w.Matches(h.CreationTime, h.ModifiedTime) && !q.Hides(h.CreationTime, h.ModifiedTime)
}

// searchCatalog starts a catalog search for the filter, replacing any
// running one. A filter too short to search, one with no term, or one with
// a window no time fits removes the search's nodes. The window resolves at
// one instant per search. A window with no positive text or label searches
// the cache only: catalog times are never fetched while searching.
func (e *Explorer) searchCatalog() {
	s := &e.search
	s.gen++

	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}

	s.inFlight = false

	now, q := e.queryAt, e.query
	pred := catalogPredicate(q)
	pred.Window = CatalogWindow(q.Window(), now)

	if s.cs == nil || utf8.RuneCountInString(e.filter) < searchMinChars || pred.Empty() || q.Window().Empty() {
		s.lastHits = nil
		e.applyHits(nil)
		e.searchStatus(SearchStatus{})

		return
	}

	gen, cs := s.gen, s.cs
	req := catalog.SearchRequest{
		Predicate:        pred,
		Limit:            searchLimit,
		PriorityProjects: e.pinnedProjects(),
		PriorityDatasets: e.starredDatasets(),
		LocalOnly:        PredicateText(pred) == "" && !HasPositiveLabel(pred),
	}
	keep := func(h catalog.SearchHit) bool { return KeepCatalogHit(h, pred.Window, q) }

	ctx, cancel := context.WithTimeout(e.ctx, searchTimeout)
	s.cancel, s.inFlight = cancel, true
	e.searchStatus(SearchStatus{Active: true, Phase: catalog.SearchPhaseLocal})

	e.wg.Go(func() {
		defer cancel()

		t := time.NewTimer(searchDelay)
		defer t.Stop()

		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}

		post := func(u catalog.SearchUpdate) { e.post(func() { e.applySearch(gen, u, keep) }) }
		final := cs.Search(ctx, req, func(u catalog.SearchUpdate) {
			if u.Phase != catalog.SearchPhaseDone {
				post(u)
			}
		})

		if e.ctx.Err() != nil {
			return // explorer closed
		}

		final.Phase = catalog.SearchPhaseDone
		post(final)
	})
}

// applySearch shows the hits of a search update that keep accepts, unless a
// later search replaced it.
func (e *Explorer) applySearch(gen int, u catalog.SearchUpdate, keep func(catalog.SearchHit) bool) {
	if gen != e.search.gen {
		return
	}

	if u.Phase == catalog.SearchPhaseDone {
		e.search.inFlight = false
	}

	e.search.lastHits = slices.DeleteFunc(slices.Clone(u.Hits), func(h catalog.SearchHit) bool { return !keep(h) })
	e.applyHits(e.search.lastHits)
	e.refilter()
	e.changed(RootID)
	e.searchStatus(SearchStatus{Active: true, Phase: u.Phase, Matches: len(e.search.hits), Coverage: u.Coverage, Err: u.Err})
}

func (e *Explorer) reapplySearchHits() {
	if e.filter == "" || len(e.search.lastHits) == 0 {
		return
	}

	e.applyHits(e.search.lastHits)
}

// applyHits places hits in the tree and removes the added nodes no hit
// needs any more.
func (e *Explorer) applyHits(hits []catalog.SearchHit) {
	s := &e.search
	keep := make(map[uint64]bool)
	s.hits = make(map[uint64]bool)

	placed := 0

	for _, h := range hits {
		if placed == searchLimit {
			break
		}

		path := e.placeHit(h)
		if len(path) == 0 || !e.hitShows(path[len(path)-1]) {
			continue
		}

		placed++

		for _, id := range path {
			keep[id] = true
		}

		s.hits[path[len(path)-1]] = true
	}

	for id := range s.added {
		if !keep[id] {
			e.removeSearchNode(id)
		}
	}

	// A container left with no added node loads normally again.
	for id := range s.holders {
		if !slices.ContainsFunc(e.tree.Children(id), func(k uint64) bool { return s.added[k] }) {
			if e.state[id] == searched {
				e.state[id] = unloaded
			}

			delete(s.holders, id)
		}
	}
}

// hitShows reports whether the node a hit landed on passes the filter's
// windows on its merged times: a hit without times (bqlang returns none on
// an unwindowed request) may land on a node whose listing time a
// -between: window hides. The tree and the sidebar test the same times.
func (e *Explorer) hitShows(id uint64) bool {
	o := e.info[id]

	return KeepCatalogHit(catalog.SearchHit{CreationTime: o.Created, ModifiedTime: o.Modified},
		CatalogWindow(e.query.Window(), e.queryAt), e.query)
}

// placeHit finds or adds the nodes from h's project down to h and
// returns them in that order (nil: h cannot be shown).
func (e *Explorer) placeHit(h catalog.SearchHit) []uint64 {
	if h.Project == "" {
		return nil
	}

	proj := e.child(RootID, func(o ObjectInfo) bool { return o.Kind == KindProject && o.Project == h.Project })
	if proj == 0 {
		proj = e.addSearchNode(RootID, h.Project, "", ObjectInfo{Kind: KindProject, Project: h.Project})
	}

	if h.Kind == catalog.SearchKindProject {
		return []uint64{proj}
	}

	if h.Dataset == "" {
		return nil
	}

	ds := e.placeDataset(proj, h)
	if ds == 0 {
		return nil
	}

	if h.Kind == catalog.SearchKindDataset {
		return []uint64{proj, ds}
	}

	info, title, detail, ok := hitObject(h)
	if !ok {
		return []uint64{proj, ds}
	}

	obj := e.child(ds, func(o ObjectInfo) bool { return o.Kind == info.Kind && o.Name == info.Name })
	if obj == 0 && info.Kind == KindTable {
		if grp, shard, found := e.findShardChild(ds, info); found {
			e.mergeHitTimes(shard, h)

			return []uint64{proj, ds, grp, shard}
		}
	}

	switch {
	case obj == 0 && e.listingLacks(ds, h.CreationTime):
		return nil // the dataset's real listing lacks it
	case obj == 0:
		obj = e.addSearchNode(ds, title, detail, info)
	default:
		e.mergeHitTimes(obj, h)
	}

	return []uint64{proj, ds, obj}
}

// placeDataset finds or adds h's dataset under proj and returns it (0:
// proj's real listing lacks it). A dataset hit's times and labels go on it.
// A hit of any kind created after proj's listing loaded places the
// dataset: the dataset is at most as old as what it holds.
func (e *Explorer) placeDataset(proj uint64, h catalog.SearchHit) uint64 {
	ds := e.child(proj, func(o ObjectInfo) bool { return o.Kind == KindDataset && o.Dataset == h.Dataset })

	switch {
	case ds != 0:
		if h.Kind == catalog.SearchKindDataset {
			e.mergeHitTimes(ds, h)
		}

		return ds
	case e.listingLacks(proj, h.CreationTime):
		return 0
	}

	info := ObjectInfo{Kind: KindDataset, Project: h.Project, Dataset: h.Dataset}
	if h.Kind == catalog.SearchKindDataset {
		info.Labels, info.Created, info.Modified = h.Labels, h.CreationTime, h.ModifiedTime
	}

	return e.addSearchNode(proj, h.Dataset, h.Location, info)
}

// listsAll reports whether id holds its real listing in full: loaded, and
// not cut at maxListedObjects. A hit such a container lacks is not placed
// in it: the listing shows what is there. A container still loading,
// failed or never loaded takes hits; its load replaces them.
func (e *Explorer) listsAll(id uint64) bool {
	return e.state[id] == loaded && !e.cut[id]
}

// listingSkew is the slack between this computer's clock, which stamps a
// listing's load, and BigQuery's, which stamps an object's creation.
const listingSkew = 2 * time.Minute

// listingLacks reports whether id's full listing (listsAll) leaves out an
// object created at created, so a hit for it is not placed: one created
// before the listing loaded (less listingSkew) is gone, or the catalog
// is stale. A hit created after it is newer than the listing and is
// placed until a reload replaces it. A hit without a creation time is
// left out.
func (e *Explorer) listingLacks(id uint64, created time.Time) bool {
	if !e.listsAll(id) {
		return false
	}

	at, ok := e.loadedAt[id]

	return !ok || created.IsZero() || !created.After(at.Add(-listingSkew))
}

// mergeHitTimes adds a hit's times to the node it landed on (mergeTimes).
func (e *Explorer) mergeHitTimes(id uint64, h catalog.SearchHit) {
	if o, ok := e.info[id]; ok {
		e.info[id] = mergeTimes(o, h.CreationTime, h.ModifiedTime)
	}
}

// mergeTimes returns o with times a catalog hit reported for it: created
// when o has none, and the later of the two modification times. A listing
// and the cache may each know a time the other lacks.
func mergeTimes(o ObjectInfo, created, modified time.Time) ObjectInfo {
	if o.Created.IsZero() {
		o.Created = created
	}

	if modified.After(o.Modified) {
		o.Modified = modified
	}

	return o
}

func (e *Explorer) findShardChild(ds uint64, info ObjectInfo) (groupID, shardID uint64, ok bool) {
	for _, k := range e.tree.Children(ds) {
		if goInfo, exists := e.info[k]; exists && goInfo.Kind == KindShardGroup {
			if found := e.child(k, func(o ObjectInfo) bool { return o.Kind == info.Kind && o.Name == info.Name }); found != 0 {
				return k, found, true
			}
		}
	}

	return 0, 0, false
}

// hitObject is the explorer node for a table-like, routine or model hit.
func hitObject(h catalog.SearchHit) (info ObjectInfo, title, detail string, ok bool) {
	info = ObjectInfo{Project: h.Project, Dataset: h.Dataset, Name: h.Name, Created: h.CreationTime, Modified: h.ModifiedTime}
	title = h.Name

	switch h.Kind {
	case catalog.SearchKindTable:
		info.TableType = string(h.TableType)
		info.Kind = tableKind(info.TableType)
		info.Labels = h.Labels
	case catalog.SearchKindShardGroup:
		if h.NewestShard == "" {
			return info, "", "", false
		}

		info.Kind, info.Shards = KindShardGroup, []string{h.NewestShard}
		title, detail = fmt.Sprintf("%s(%d)", h.Name, max(h.ShardCount, 1)), "date-sharded table"
	case catalog.SearchKindRoutine:
		info.Kind, detail = KindRoutine, strings.ToLower(strings.ReplaceAll(h.RoutineType, "_", " "))
	case catalog.SearchKindModel:
		info.Kind, detail = KindModel, "model · "+strings.ToLower(h.ModelType)
	default:
		return info, "", "", false
	}

	return info, title, detail, true
}

// child returns the first child of parent whose info matches (0: none).
func (e *Explorer) child(parent uint64, match func(ObjectInfo) bool) uint64 {
	for _, k := range e.tree.Children(parent) {
		if o, ok := e.info[k]; ok && match(o) {
			return k
		}
	}

	return 0
}

func (e *Explorer) addSearchNode(parent uint64, title, detail string, info ObjectInfo) uint64 {
	// An unloaded container shows its results and opens without loading,
	// so the filter can unfold it; a load would replace the results.
	if parent != RootID && e.state[parent] == unloaded {
		e.state[parent] = searched

		if e.search.holders == nil {
			e.search.holders = make(map[uint64]bool)
		}

		e.search.holders[parent] = true
	}

	id := e.tree.Add(parent, info.Kind, title, detail)
	info.ID = id
	e.info[id] = info

	if e.search.added == nil {
		e.search.added = make(map[uint64]bool)
	}

	e.search.added[id] = true

	return id
}

// removeSearchNode removes an added node with what it holds (a loaded
// container's listing included), unless a load already replaced it.
func (e *Explorer) removeSearchNode(id uint64) {
	delete(e.search.added, id)
	delete(e.search.hits, id)
	delete(e.search.holders, id)

	if _, ok := e.tree.Node(id); !ok {
		delete(e.info, id)
		delete(e.state, id)
		delete(e.cut, id)
		delete(e.loadedAt, id)

		return
	}

	var forget func(k uint64)

	forget = func(k uint64) {
		for _, c := range e.tree.Children(k) {
			forget(c)
		}

		// A dataset the search added and the user then opened holds
		// loaded tables; with its node gone nothing shows them.
		if o, ok := e.info[k]; ok && o.Kind == KindDataset {
			e.loadedMu.Lock()
			delete(e.loadedByDS, o.Project+"."+o.Dataset)
			e.loadedMu.Unlock()
		}

		delete(e.info, k)
		delete(e.state, k)
		delete(e.cut, k)
		delete(e.loadedAt, k)
		delete(e.search.added, k)
		delete(e.search.hits, k)
		delete(e.search.holders, k)
	}

	forget(id)
	e.tree.Remove(id)
	e.cache.refs = nil
}

// showHits makes every result and its ancestors visible: the index
// matches more than the tree's substring filter does.
func (e *Explorer) showHits() {
	for id := range e.search.hits {
		for n, ok := e.tree.Node(id); ok; n, ok = e.tree.Node(n.Parent) {
			e.vis[n.ID] = true
			if n.ID == RootID {
				break
			}
		}
	}
}

// pinnedProjects are the projects the user shows (not the added ones).
func (e *Explorer) pinnedProjects() []string {
	var out []string

	for _, k := range e.tree.Children(RootID) {
		if o, ok := e.info[k]; ok && o.Kind == KindProject && !e.search.added[k] {
			out = append(out, o.Project)
		}
	}

	return out
}

func (e *Explorer) starredDatasets() []catalog.DatasetRef {
	out := make([]catalog.DatasetRef, 0, len(e.starred))

	for k := range e.starred {
		if p, d, ok := strings.Cut(k, "."); ok {
			out = append(out, catalog.DatasetRef{Project: p, Dataset: d})
		}
	}

	return out
}

// SearchStatusText is the status bar line for a catalog search ("": show
// nothing). Coverage tells how much of the catalog the answer could see.
func SearchStatusText(st SearchStatus) (string, StatusLevel) {
	if !st.Active {
		return "", StatusInfo
	}

	if st.Phase != catalog.SearchPhaseDone {
		return "Searching the catalog…", StatusInfo
	}

	cov := ""
	if c := st.Coverage; c.KnownDatasets > 0 {
		cov = fmt.Sprintf(" (%d of %d datasets indexed)", c.IndexedDatasets, c.KnownDatasets)
	}

	if st.Err != nil && !errors.Is(st.Err, context.Canceled) {
		return fmt.Sprintf("Catalog search stopped after %s: %s", plural(int64(st.Matches), "result"), shortError(st.Err)), StatusWarning
	}

	if st.Matches == 0 {
		return "No catalog results" + cov, StatusInfo
	}

	return plural(int64(st.Matches), "catalog result") + cov, StatusInfo
}

// RevealCatalogHit resolves a hit for inspection. An ID of zero means the
// regular Explorer listing must load its parents before the row can be selected.
func (e *Explorer) RevealCatalogHit(hit catalog.SearchHit) (ObjectInfo, bool) {
	info, ok := CatalogObject(hit)
	if !ok || (info.Kind == KindShardGroup && hit.NewestShard == "") {
		// A shard group opens at its newest shard.
		return ObjectInfo{}, false
	}
	if id, ok := e.FindObject(info); ok {
		return e.Info(id)
	}
	return info, true
}

// CatalogObject is the object a catalog search hit names, without looking
// it up in the explorer's tree. A shard group whose newest shard is unknown
// still names its prefix (Insert Reference needs no shard).
func CatalogObject(hit catalog.SearchHit) (ObjectInfo, bool) {
	if hit.Project == "" {
		return ObjectInfo{}, false
	}
	switch hit.Kind {
	case catalog.SearchKindProject:
		return ObjectInfo{Kind: KindProject, Project: hit.Project}, true
	case catalog.SearchKindDataset:
		return ObjectInfo{Kind: KindDataset, Project: hit.Project, Dataset: hit.Dataset}, true
	case catalog.SearchKindShardGroup:
		if hit.NewestShard == "" {
			return ObjectInfo{Kind: KindShardGroup, Project: hit.Project, Dataset: hit.Dataset, Name: hit.Name}, true
		}
	case catalog.SearchKindTable, catalog.SearchKindRoutine, catalog.SearchKindModel:
	}
	info, _, _, ok := hitObject(hit)
	return info, ok
}

// FindObject disambiguates a table, routine or model sharing the same name.
// KindRoot is the unspecified kind in an editor reference.
func (e *Explorer) FindObject(target ObjectInfo) (uint64, bool) {
	id, ok := e.Find(target.Project, target.Dataset, target.Name)
	if !ok || target.Kind == KindRoot || e.info[id].Kind == target.Kind {
		return id, ok
	}
	n, _ := e.tree.Node(id)
	for _, sibling := range e.tree.Children(n.Parent) {
		obj := e.info[sibling]
		if obj.Kind == target.Kind && obj.Name == target.Name {
			return sibling, true
		}
	}
	return 0, false
}
