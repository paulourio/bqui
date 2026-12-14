package app

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/paulourio/bqlang/catalog"
	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/search"
	"github.com/paulourio/bqui/internal/sqlorder"
)

const loadTimeout = 60 * time.Second

// maxListedObjects is the per-listing cap enforced by internal/bq; tests may
// lower it to verify truncation indicators without building 50,000 nodes.
var maxListedObjects = bq.MaxListedObjects

// markLoaded records that id's listing was applied now.
func (e *Explorer) markLoaded(id uint64) {
	if e.loadedAt == nil {
		e.loadedAt = make(map[uint64]time.Time)
	}

	e.loadedAt[id] = e.clock()
}

// markCut records that id's listing stopped at maxListedObjects.
func (e *Explorer) markCut(id uint64) {
	if e.cut == nil {
		e.cut = make(map[uint64]bool)
	}

	e.cut[id] = true
}

func addTruncatedPlaceholder(tree *Tree, parent uint64, kind string, limit int) {
	n := CountInt(int64(limit))
	tree.Add(parent, KindPlaceholder,
		fmt.Sprintf("Showing first %s %s (limit reached)", n, kind),
		fmt.Sprintf("Listing stopped at %s %s to bound memory; filter or query directly for others.", n, kind))
}

// ObjectInfo describes the BigQuery object behind an explorer node.
type ObjectInfo struct {
	ID        uint64
	Kind      NodeKind
	Project   string
	Dataset   string
	Name      string   // table, view, routine or model ID; shard prefix for groups
	TableType string   // TABLE, VIEW, MATERIALIZED_VIEW, EXTERNAL, SNAPSHOT, CLONE
	Shards    []string // table IDs of a shard group, newest first
	// Labels are a dataset's or table's labels from its listing, shared
	// with it and never changed; nil for other kinds.
	Labels map[string]string
	// Created and Modified are what past: and between: match; zero when
	// unknown. A table (a shard included) takes its creation time from
	// tables.list, a shard group its newest member's, and a routine or
	// model both times from its list call. Datasets and projects get none
	// from their listings. A catalog search hit placed on a node adds its
	// times: Created when the node has none, Modified the later one.
	Created, Modified time.Time
}

// DatasetRef returns the dataset the object lives in.
func (o ObjectInfo) DatasetRef() bq.DatasetRef {
	return bq.DatasetRef{Project: o.Project, Dataset: o.Dataset}
}

// ObjectRef returns the object's reference. For a shard group it is the
// newest shard.
func (o ObjectInfo) ObjectRef() bq.ObjectRef {
	name := o.Name
	if o.Kind == KindShardGroup && len(o.Shards) > 0 {
		name = o.Shards[0]
	}

	return bq.ObjectRef{Project: o.Project, Dataset: o.Dataset, Table: name}
}

// SQLName returns the reference as written in GoogleSQL, quoted
// (wildcard for shard groups).
func (o ObjectInfo) SQLName() string { return sqlorder.QuoteIdent(o.SQLPath()) }

// SQLPath returns the reference SQLName quotes: p, p.d, p.d.name, or
// p.d.name* for a shard group.
func (o ObjectInfo) SQLPath() string {
	switch o.Kind {
	case KindProject:
		return o.Project
	case KindDataset:
		return o.Project + "." + o.Dataset
	case KindShardGroup:
		return o.Project + "." + o.Dataset + "." + o.Name + "*"
	default:
		return o.Project + "." + o.Dataset + "." + o.Name
	}
}

// FullID returns the dotted identifier (project, project.dataset or project.dataset.name).
func (o ObjectInfo) FullID() string {
	switch o.Kind {
	case KindProject:
		return o.Project
	case KindDataset:
		return o.Project + "." + o.Dataset
	default:
		return o.Project + "." + o.Dataset + "." + o.Name
	}
}

// CanInsert reports whether the object's reference goes into a query
// (Insert Reference): tables, table-like objects and routines.
func (o ObjectInfo) CanInsert() bool {
	switch o.Kind {
	case KindTable, KindView, KindMaterializedView, KindExternalTable, KindSnapshot, KindShardGroup, KindRoutine:
		return true
	case KindRoot, KindSection, KindProject, KindDataset, KindModel, KindPlaceholder:
	}

	return false
}

// HasTableSchema reports whether the object's columns are a table schema
// (bigquery.TableFieldSchema), as Copy Schema as JSON copies: tables and
// table-like objects. A model's or routine's columns are not.
func (o ObjectInfo) HasTableSchema() bool {
	switch o.Kind {
	case KindTable, KindView, KindMaterializedView, KindExternalTable, KindSnapshot, KindShardGroup:
		return true
	case KindRoot, KindSection, KindProject, KindDataset, KindRoutine, KindModel, KindPlaceholder:
	}

	return false
}

// CopyText returns what Copy puts on the pasteboard for the object: its
// SQL reference, or the ID for a project; "" for rows that copy nothing.
func (o ObjectInfo) CopyText() string {
	switch o.Kind {
	case KindProject:
		return o.FullID()
	case KindDataset, KindTable, KindView, KindMaterializedView, KindExternalTable, KindSnapshot, KindShardGroup,
		KindRoutine, KindModel:
		return o.SQLName()
	case KindRoot, KindSection, KindPlaceholder:
	}

	return ""
}

type loadState int

const (
	unloaded loadState = iota
	loading
	loaded
	failed
	searched // not loaded, holds catalog search results: opens without loading
)

// Explorer is the view model of the dataset browser: a lazily loaded
// project → dataset → object tree over a Backend.
//
// Threading: every method must be called on the UI thread. Fetches run on
// goroutines; their results are applied through post (which runs on the UI
// thread), so the tree only changes on the UI thread. changed(id) asks the
// UI to reload id and its children (0 = everything).
type Explorer struct {
	be      Backend
	post    func(func())
	changed func(id uint64)

	tree  *Tree
	info  map[uint64]ObjectInfo
	state map[uint64]loadState
	// cut holds the loaded containers whose listing stopped at
	// maxListedObjects: they may lack objects that exist (listsAll).
	cut map[uint64]bool
	// loadedAt is when each loaded container's listing was applied: a
	// catalog hit created after it may be missing from the listing
	// (listingLacks).
	loadedAt map[uint64]time.Time
	filter   string
	query    search.Query // the parsed filter, resolved at queryAt; no terms when none is set
	// queryAt is the instant the filter's windows resolve at, set once per
	// SetFilter, so the tree, the sidebar and the catalog hits all test
	// one window.
	queryAt time.Time
	vis     map[uint64]bool // nil when no filter
	cache   explorerCache

	starred     map[string]bool // "project.dataset"
	starredOnly bool

	exp expansion

	seed   CatalogSeed // nil: listings are not shared with the catalog index
	search explorerSearch

	// loadedMu guards loadedByDS so background callers (Compose search_tables)
	// can inspect already-loaded Explorer datasets without hopping to the UI
	// thread.
	loadedMu   sync.RWMutex
	loadedByDS map[string][]ObjectInfo

	// now is the filter's clock (nil: time.Now); tests set it.
	now func() time.Time

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// clock returns the instant a filter pass resolves its windows at.
func (e *Explorer) clock() time.Time {
	if e.now != nil {
		return e.now()
	}

	return time.Now()
}

// NewExplorer creates an explorer. post must run fn on the UI thread later;
// changed is called on the UI thread.
func NewExplorer(be Backend, post func(func()), changed func(id uint64)) *Explorer {
	ctx, cancel := context.WithCancel(context.Background())

	return &Explorer{
		be: be, post: post, changed: changed,
		tree: NewTree(), info: make(map[uint64]ObjectInfo), state: make(map[uint64]loadState),
		ctx: ctx, cancel: cancel,
	}
}

// Close cancels outstanding loads and waits for them. It does not wait for
// a finished load to hand its result to post: Close runs on the UI thread,
// and post may wait for that thread (objc.MainQueued at its bound).
func (e *Explorer) Close() {
	e.cancel()
	e.wg.Wait()
}

// SetCatalogSeed shares later listings and opened datasets with the
// catalog index (nil: stops). UI thread.
func (e *Explorer) SetCatalogSeed(seed CatalogSeed) { e.seed = seed }

// LoadedTables returns a snapshot of table-like objects from every dataset
// already loaded in the Explorer. Safe to call from any goroutine.
func (e *Explorer) LoadedTables() []ObjectInfo {
	e.loadedMu.RLock()
	defer e.loadedMu.RUnlock()

	total := 0
	for _, list := range e.loadedByDS {
		total += len(list)
	}

	if total == 0 {
		return nil
	}

	out := make([]ObjectInfo, 0, total)
	for _, list := range e.loadedByDS {
		out = append(out, list...)
	}

	return out
}

// ExplorerEntry is one loaded object from the explorer tree, captured for
// Telescope so its results always include at least what the explorer shows.
type ExplorerEntry struct {
	Info         ObjectInfo
	Title        string
	Detail       string
	IsShardChild bool
}

// ExplorerSnapshot is an immutable snapshot of the explorer's loaded tree,
// priorities and catalog search handle, taken on the UI thread when Telescope
// opens.
type ExplorerSnapshot struct {
	Objects          []ExplorerEntry
	PriorityProjects []string
	PriorityDatasets []catalog.DatasetRef
	CatalogSearch    CatalogSearch
}

// SearchSnapshot captures the explorer's loaded tree (excluding transient
// catalog-search nodes), pinned projects, starred datasets and catalog search
// source. UI thread.
func (e *Explorer) SearchSnapshot() ExplorerSnapshot {
	snap := ExplorerSnapshot{
		PriorityProjects: e.pinnedProjects(),
		PriorityDatasets: e.starredDatasets(),
		CatalogSearch:    e.search.cs,
	}

	var walk func(id uint64, shardChild bool)
	walk = func(id uint64, shardChild bool) {
		for _, k := range e.tree.Children(id) {
			if e.search.added[k] {
				continue
			}
			n, ok := e.tree.Node(k)
			if !ok {
				continue
			}
			info, hasInfo := e.info[k]
			if hasInfo && n.Kind != KindRoot && n.Kind != KindSection && n.Kind != KindPlaceholder {
				info.Shards = slices.Clone(info.Shards)
				snap.Objects = append(snap.Objects, ExplorerEntry{
					Info:         info,
					Title:        n.Title,
					Detail:       n.Detail,
					IsShardChild: shardChild,
				})
			}
			walk(k, n.Kind == KindShardGroup)
		}
	}
	walk(RootID, false)

	return snap
}

// Tree returns the underlying tree.
func (e *Explorer) Tree() *Tree { return e.tree }

// SetProjects replaces the top-level project list.
func (e *Explorer) SetProjects(projects []string) {
	e.keepExpansion(projects)
	e.tree.Clear(RootID)
	e.info = make(map[uint64]ObjectInfo)
	e.state = make(map[uint64]loadState)
	e.cut = nil
	e.loadedAt = nil

	e.loadedMu.Lock()
	clear(e.loadedByDS)
	e.loadedMu.Unlock()

	for _, p := range projects {
		id := e.tree.Add(RootID, KindProject, p, "")
		e.info[id] = ObjectInfo{ID: id, Kind: KindProject, Project: p}
	}

	if len(projects) >= maxListedObjects {
		addTruncatedPlaceholder(e.tree, RootID, "projects", maxListedObjects)
	}

	// The tree was rebuilt: the search's nodes are gone, so place the
	// results again.
	e.search.added, e.search.hits, e.search.holders = nil, nil, nil
	if e.filter != "" {
		e.searchCatalog()
	}

	e.refilter()
	e.changed(RootID)
}

// Info returns the object behind a node.
func (e *Explorer) Info(id uint64) (ObjectInfo, bool) {
	o, ok := e.info[id]

	return o, ok
}

// Loading reports whether a container's listing is being read now.
func (e *Explorer) Loading(id uint64) bool { return e.state[id] == loading }

// Loaded reports whether a container finished loading (successfully or not).
func (e *Explorer) Loaded(id uint64) bool {
	s := e.state[id]

	return s == loaded || s == failed || s == searched
}

// Find returns the node for project[.dataset[.name]], if it is in the tree,
// whether or not the filter shows it. When several nodes share a name, it
// returns the first in tree order.
func (e *Explorer) Find(project, dataset, name string) (uint64, bool) {
	c := e.view()
	if c.refs == nil {
		c.refs = e.buildRefs()
	}

	id, ok := c.refs[objectKey{project, dataset, name}]

	return id, ok
}

// Children returns the visible children of id. The slice is shared;
// callers must not modify it.
func (e *Explorer) Children(id uint64) []uint64 {
	c := e.view()
	if kids, ok := c.kids[id]; ok {
		return kids
	}

	// A fresh copy: cached slices are never filtered in place.
	kids := e.tree.Children(id)
	if e.vis != nil {
		kids = slices.DeleteFunc(kids, func(k uint64) bool { return !e.vis[k] })
	}

	c.kids[id] = kids

	return kids
}

// Expandable reports whether id shows a disclosure triangle.
func (e *Explorer) Expandable(id uint64) bool {
	n, ok := e.tree.Node(id)
	if !ok || !n.Kind.Container() {
		return false
	}

	if n.Kind == KindShardGroup {
		return len(n.Children) > 0
	}

	return e.state[id] != loaded || len(n.Children) > 0
}

// Expand starts loading id's children if needed. Failed loads are retried.
func (e *Explorer) Expand(id uint64) {
	o, ok := e.info[id]
	if !ok {
		return
	}

	switch e.state[id] {
	case loading, loaded, searched:
		return
	case unloaded, failed:
	}

	switch o.Kind {
	case KindProject, KindDataset:
	default:
		return
	}

	e.state[id] = loading
	delete(e.cut, id)
	delete(e.loadedAt, id)
	e.clearChildren(id)
	delete(e.search.holders, id)
	e.tree.Add(id, KindPlaceholder, "Loading…", "")
	e.refilter()
	e.changed(id)

	seed := e.seed

	e.wg.Add(1)

	go func() {
		apply := e.load(id, o, seed)
		if apply != nil {
			e.post(apply) // outside wg: see Close
		}
	}()
}

// load runs one Expand's listing for the goroutine Expand starts and
// returns what to apply on the UI thread (nil: the explorer closed).
func (e *Explorer) load(id uint64, o ObjectInfo, seed CatalogSeed) func() {
	defer e.wg.Done()

	ctx, cancel := context.WithTimeout(e.ctx, loadTimeout)
	defer cancel()

	var apply func()
	if o.Kind == KindProject {
		apply = e.loadProject(ctx, id, o, seed)
	} else {
		apply = e.loadDataset(ctx, id, o, seed)
	}

	if e.ctx.Err() != nil {
		return nil // explorer closed
	}

	return apply
}

// Refresh reloads a project or dataset.
func (e *Explorer) Refresh(id uint64) {
	if e.state[id] == loading {
		return
	}

	e.clearChildren(id)
	delete(e.search.holders, id)

	e.exp.init()
	e.reexpandUnder(e.info[id].FullID())
	// The tree may not change (a shard group does not reload), so the Find
	// index would still resolve the forgotten nodes.
	e.cache.refs = nil
	e.state[id] = unloaded
	e.Expand(id)
}

func (e *Explorer) clearChildren(id uint64) {
	var forget func(k uint64)

	forget = func(k uint64) {
		for _, c := range e.tree.Children(k) {
			forget(c)
		}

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

	for _, c := range e.tree.Children(id) {
		forget(c)
	}

	e.tree.Clear(id)
	e.cache.refs = nil
}

// SetFilter shows only nodes that match q under the explorer grammar (see
// search), their ancestors, and the descendants of matching containers. ""
// clears it. With a catalog search (SetCatalogSearch) and two or more
// characters, it also searches the catalog index with the raw text and shows
// its results, placing those the loaded tree lacks (searchCatalog).
func (e *Explorer) SetFilter(q string) {
	e.filter = strings.ToLower(strings.TrimSpace(q))
	e.queryAt = e.clock()
	e.query = ExplorerBox.Filter(search.Parse(e.filter, explorerGrammar)).At(e.queryAt)
	e.searchCatalog()
	e.refilter()
	e.changed(RootID)
}

// FilterAt is the instant the filter's windows resolve at, set by
// SetFilter: the unified sidebar resolves the same text at it, so both
// test one window.
func (e *Explorer) FilterAt() time.Time { return e.queryAt }

// SetStarred replaces the starred datasets ("project.dataset" keys).
func (e *Explorer) SetStarred(keys []string) {
	e.starred = make(map[string]bool, len(keys))
	for _, k := range keys {
		e.starred[k] = true
	}

	e.refilter()
	e.changed(RootID)
}

// SetStarredOnly shows only starred datasets (and their projects).
func (e *Explorer) SetStarredOnly(on bool) {
	e.starredOnly = on
	e.refilter()
	e.changed(RootID)
}

// StarredOnly reports whether the starred filter is on.
func (e *Explorer) StarredOnly() bool { return e.starredOnly }

// IsStarred reports whether the node is a starred dataset.
func (e *Explorer) IsStarred(id uint64) bool {
	o, ok := e.info[id]

	return ok && o.Kind == KindDataset && e.starred[o.Project+"."+o.Dataset]
}

// StarredProjects returns project nodes that hold starred datasets.
func (e *Explorer) StarredProjects() []uint64 {
	var out []uint64

	for _, id := range e.tree.Children(RootID) {
		if o, ok := e.info[id]; ok && e.projectHasStar(o.Project) {
			out = append(out, id)
		}
	}

	return out
}

func (e *Explorer) projectHasStar(project string) bool {
	for k := range e.starred {
		if strings.HasPrefix(k, project+".") {
			return true
		}
	}

	return false
}

// starVisible is the starred-only rule for one node.
func (e *Explorer) starVisible(id uint64) bool {
	n, _ := e.tree.Node(id)
	o := e.info[id]

	switch {
	case id == RootID:
		return true
	case n.Kind == KindProject:
		return e.projectHasStar(o.Project)
	case n.Kind == KindPlaceholder:
		return true // "Loading…" and errors under a visible parent
	case o.Dataset != "":
		return e.starred[o.Project+"."+o.Dataset]
	}

	return false
}

func (e *Explorer) refilter() {
	e.cache = explorerCache{}
	e.vis = nil

	if !e.query.Empty() {
		e.textFilter()
		e.showHits()
	}

	if !e.starredOnly {
		return
	}

	text := e.vis
	e.vis = make(map[uint64]bool)

	var walk func(id uint64)

	walk = func(id uint64) {
		if !e.starVisible(id) || text != nil && !text[id] && id != RootID {
			return
		}

		e.vis[id] = true

		for _, k := range e.tree.Children(id) {
			walk(k)
		}
	}

	walk(RootID)
}

func (e *Explorer) textFilter() {
	e.vis = e.tree.textVisible(e.query, func(id uint64) ObjectInfo { return e.info[id] })
}

func (e *Explorer) fail(id uint64, err error) func() {
	return func() {
		if id == RootID {
			return
		}

		if _, ok := e.tree.Node(id); !ok || e.state[id] != loading {
			return
		}

		e.clearChildren(id)
		delete(e.search.holders, id)
		e.tree.Add(id, KindPlaceholder, "⚠︎ "+shortError(err), err.Error())
		e.state[id] = failed
		e.reapplySearchHits()
		e.refilter()
		e.changed(id)
	}
}

func (e *Explorer) loadProject(ctx context.Context, id uint64, o ObjectInfo, seed CatalogSeed) func() {
	sets, err := e.be.ListDatasets(ctx, o.Project, false)
	if err != nil {
		return e.fail(id, err)
	}

	seedDatasets(seed, o.Project, sets)

	slices.SortFunc(sets, func(a, b bq.Dataset) int {
		return strings.Compare(strings.ToLower(a.Ref.Dataset), strings.ToLower(b.Ref.Dataset))
	})

	return func() {
		if id == RootID {
			return
		}

		if _, ok := e.tree.Node(id); !ok || e.state[id] != loading {
			return
		}

		e.clearChildren(id)
		delete(e.search.holders, id)

		for _, d := range sets {
			k := e.tree.Add(id, KindDataset, d.Ref.Dataset, d.Location)
			if k == 0 {
				continue
			}

			e.info[k] = ObjectInfo{ID: k, Kind: KindDataset, Project: o.Project, Dataset: d.Ref.Dataset, Labels: d.Labels}
		}

		if len(sets) == 0 {
			e.tree.Add(id, KindPlaceholder, "No datasets", "")
		} else if len(sets) >= maxListedObjects {
			addTruncatedPlaceholder(e.tree, id, "datasets", maxListedObjects)
			e.markCut(id)
		}

		e.state[id] = loaded
		e.markLoaded(id)
		e.reapplySearchHits()
		e.refilter()
		e.changed(id)
	}
}

type datasetListing struct {
	tables   []bq.TableEntry
	routines []*bigquery.Routine
	models   []*bigquery.Model
	err      error
}

func (e *Explorer) loadDataset(ctx context.Context, id uint64, o ObjectInfo, seed CatalogSeed) func() {
	ds := o.DatasetRef()

	var (
		l           datasetListing
		routinesErr error
		modelsErr   error
		wg          sync.WaitGroup
	)

	wg.Go(func() { l.tables, l.err = e.be.ListTables(ctx, ds) })
	// Routines and models are optional: missing permissions must not hide tables.
	wg.Go(func() { l.routines, routinesErr = e.be.ListRoutines(ctx, ds) })
	wg.Go(func() { l.models, modelsErr = e.be.ListModels(ctx, ds) })
	wg.Wait()

	if l.err != nil {
		return e.fail(id, l.err)
	}

	seedDataset(seed, ds, l, routinesErr, modelsErr)

	entries := buildDatasetEntries(o, l)

	return func() {
		e.applyDatasetListing(id, o, l, entries)
	}
}

func (e *Explorer) applyDatasetListing(id uint64, o ObjectInfo, l datasetListing, entries []entry) {
	if id == RootID {
		return
	}

	if _, ok := e.tree.Node(id); !ok || e.state[id] != loading {
		return
	}

	e.clearChildren(id)
	delete(e.search.holders, id)

	loadedTables := make([]ObjectInfo, 0, len(entries))

	for _, en := range entries {
		k := e.tree.Add(id, en.info.Kind, en.title, en.detail)
		if k == 0 {
			continue
		}

		en.info.ID = k
		e.info[k] = en.info

		if en.info.HasTableSchema() {
			loadedTables = append(loadedTables, en.info)
		}

		if en.info.Kind == KindShardGroup {
			e.addShardChildren(k, o, en.info.Shards, l.tables)
		}
	}

	e.loadedMu.Lock()
	if e.loadedByDS == nil {
		e.loadedByDS = make(map[string][]ObjectInfo)
	}
	e.loadedByDS[o.Project+"."+o.Dataset] = loadedTables
	e.loadedMu.Unlock()

	if len(entries) == 0 {
		e.tree.Add(id, KindPlaceholder, "No tables", "")
	} else if len(l.tables) >= maxListedObjects || len(l.routines) >= maxListedObjects || len(l.models) >= maxListedObjects {
		addTruncatedPlaceholder(e.tree, id, "objects", maxListedObjects)
		e.markCut(id)
	}

	e.state[id] = loaded
	e.markLoaded(id)
	e.reapplySearchHits()
	e.refilter()
	e.changed(id)
}

// addShardChildren adds a shard group's tables, each with its labels from
// the dataset's tables (nil when the group was restored without them).
func (e *Explorer) addShardChildren(groupID uint64, o ObjectInfo, shards []string, tables []bq.TableEntry) {
	byName := make(map[string]bq.TableEntry, len(shards))

	for _, t := range tables {
		byName[t.Ref.Table] = t
	}

	for _, shard := range shards {
		sk := e.tree.Add(groupID, KindTable, shard, "")
		if sk == 0 {
			continue
		}

		t := byName[shard]
		e.info[sk] = ObjectInfo{
			ID: sk, Kind: KindTable, Project: o.Project, Dataset: o.Dataset, Name: shard, TableType: "TABLE",
			Labels: t.Labels, Created: MillisTime(t.CreationTime),
		}
	}

	e.state[groupID] = loaded
	e.markLoaded(groupID)
}

type entry struct {
	title, detail string
	info          ObjectInfo
}

// shardSuffix matches date-sharded table names like events_20240131.
var shardSuffix = regexp.MustCompile(`^(.*?)(\d{8})$`)

// buildDatasetEntries turns listings into sorted explorer entries, grouping
// date-sharded tables that share a prefix (two or more shards), like the
// BigQuery console does.
func buildDatasetEntries(o ObjectInfo, l datasetListing) []entry {
	base := ObjectInfo{Project: o.Project, Dataset: o.Dataset}
	shards := make(map[string][]string)
	// A shard group's creation time is its newest member's.
	groupCreated := make(map[string]int64)

	var out []entry

	for _, t := range l.tables {
		if m := shardSuffix.FindStringSubmatch(t.Ref.Table); m != nil && t.Type == "TABLE" {
			shards[m[1]] = append(shards[m[1]], t.Ref.Table)
			groupCreated[m[1]] = max(groupCreated[m[1]], t.CreationTime)
		}
	}

	for prefix, names := range shards {
		if len(names) < 2 {
			delete(shards, prefix)
		}
	}

	grouped := make(map[string]bool)

	for _, t := range l.tables {
		if m := shardSuffix.FindStringSubmatch(t.Ref.Table); m != nil && shards[m[1]] != nil && t.Type == "TABLE" {
			if !grouped[m[1]] {
				grouped[m[1]] = true
				names := slices.Clone(shards[m[1]])
				slices.Sort(names)
				slices.Reverse(names)

				info := base
				info.Kind, info.Name, info.Shards = KindShardGroup, m[1], names
				info.Created = MillisTime(groupCreated[m[1]])
				out = append(out, entry{title: fmt.Sprintf("%s(%d)", m[1], len(names)), detail: "date-sharded table", info: info})
			}

			continue
		}

		info := base
		info.Kind, info.Name, info.TableType, info.Labels = tableKind(t.Type), t.Ref.Table, t.Type, t.Labels
		info.Created = MillisTime(t.CreationTime)
		out = append(out, entry{title: t.Ref.Table, detail: tableDetail(t), info: info})
	}

	for _, r := range l.routines {
		if r.RoutineReference == nil {
			continue
		}

		info := base
		info.Kind, info.Name = KindRoutine, r.RoutineReference.RoutineId
		info.Created, info.Modified = MillisTime(r.CreationTime), MillisTime(r.LastModifiedTime)
		out = append(out, entry{title: info.Name, detail: strings.ToLower(strings.ReplaceAll(r.RoutineType, "_", " ")), info: info})
	}

	for _, m := range l.models {
		if m.ModelReference == nil {
			continue
		}

		info := base
		info.Kind, info.Name = KindModel, m.ModelReference.ModelId
		info.Created, info.Modified = MillisTime(m.CreationTime), MillisTime(m.LastModifiedTime)
		out = append(out, entry{title: info.Name, detail: "model · " + strings.ToLower(m.ModelType), info: info})
	}

	slices.SortStableFunc(out, func(a, b entry) int {
		return strings.Compare(strings.ToLower(a.title), strings.ToLower(b.title))
	})

	return out
}

func tableKind(t string) NodeKind {
	switch t {
	case "VIEW":
		return KindView
	case "MATERIALIZED_VIEW":
		return KindMaterializedView
	case "EXTERNAL":
		return KindExternalTable
	case "SNAPSHOT":
		return KindSnapshot
	default:
		return KindTable
	}
}

func tableDetail(t bq.TableEntry) string {
	parts := []string{strings.ToLower(strings.ReplaceAll(t.Type, "_", " "))}
	if t.Partitioned {
		parts = append(parts, "partitioned")
	}

	if t.Clustered {
		parts = append(parts, "clustered")
	}

	return strings.Join(parts, " · ")
}

func shortError(err error) string {
	msg := err.Error()
	if i := strings.LastIndex(msg, ": "); i >= 0 && i+2 < len(msg) {
		msg = msg[i+2:]
	}

	const maxLen = 60
	if len(msg) > maxLen {
		msg = msg[:maxLen] + "…"
	}

	return msg
}
