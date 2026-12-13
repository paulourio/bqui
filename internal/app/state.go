package app

import (
	"bytes"
	"context"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/colorscale"
	"github.com/paulourio/bqui/internal/store"
)

// RestoreMode says how much saved UI state a launch restores.
type RestoreMode int

// Restore modes.
const (
	// RestoreAll restores the whole layout.
	RestoreAll RestoreMode = iota
	// RestoreSafe follows a launch that never finished starting (a crash
	// or a hang while restoring). It skips the parts that load data or
	// could be the cause: the last results, explorer expansion, the
	// inspected object and editor view states.
	RestoreSafe
	// RestoreNone starts from the default layout (Shift held at launch, or
	// --reset-state). The text of the open query is still restored.
	RestoreNone
)

const (
	stateDelay = time.Second
	// maxViewStates bounds the view_states table (one row per window and
	// query file).
	maxViewStates = 500
	// maxExpanded bounds restored explorer expansion, so a launch fetches
	// at most this many projects and datasets.
	maxExpanded = 64
	// maxExpandedFolders bounds restored folder expansion in the Queries tree.
	maxExpandedFolders = 256
)

// StateOptions configures a State.
type StateOptions struct {
	DB *store.DB // nil: nothing persists
	// Skip starts from the default layout (RestoreNone).
	Skip bool
	// Delay is the write debounce (0 = 1s).
	Delay  time.Duration
	Logger *slog.Logger
}

// State keeps each window's layout and per-query editor view states
// across launches. Updates are cheap: they change memory and schedule one
// debounced write, which is skipped when nothing changed. Methods are safe
// for concurrent use.
type State struct {
	opts   StateOptions
	mode   RestoreMode
	launch store.Layout // what this launch restores
	v1     bool         // the saved layout predates per-window frames

	mu        sync.Mutex
	flushMu   sync.Mutex
	layout    store.Layout
	saved     []byte                   // layout as last written
	views     map[store.ViewKey]string // view states (this session), capped at maxViewStates
	viewOrder []store.ViewKey          // least recently used view state first
	dirty     map[store.ViewKey]bool   // view states not written yet
	timer     *time.Timer
	closed    bool
	writes    int
	lastError error

	// palette is the chart series palette (app-wide, an app preference
	// kept beside the layout); paletteDirty that it is not written yet.
	palette      colorscale.Palette
	paletteDirty bool
}

// chartPaletteKey is the meta row of the chart palette's stable name.
const chartPaletteKey = "chart_palette"

// OpenState loads the saved layout and marks the launch as starting; call
// Started once the launch has completed.
func OpenState(opts StateOptions) (*State, error) {
	if opts.Delay <= 0 {
		opts.Delay = stateDelay
	}

	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}

	s := &State{
		opts: opts, layout: store.Layout{Version: store.LayoutVersion},
		views: map[store.ViewKey]string{}, dirty: map[store.ViewKey]bool{},
	}
	if opts.Skip {
		s.mode = RestoreNone
	}

	if opts.DB == nil {
		return s, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), dbTimeout)
	defer cancel()

	prev, err := opts.DB.MarkLaunch(ctx, store.LaunchStarting)
	if err != nil {
		return nil, err
	}

	if prev == store.LaunchStarting && s.mode == RestoreAll {
		s.mode = RestoreSafe
	}

	saved, v1, err := opts.DB.LoadLayout(ctx)
	if err != nil {
		// A corrupt layout is not worth failing the launch for.
		opts.Logger.Warn("saved layout unreadable; using the default", "err", err)
	}

	if s.mode != RestoreNone {
		s.layout, s.v1 = saved, v1
	}

	// The palette is a preference, not layout: Shift at launch keeps it.
	if name, metaErr := opts.DB.Meta(ctx, chartPaletteKey); metaErr == nil {
		s.palette, _ = colorscale.ParsePalette(name)
	}

	if s.saved, err = store.EncodeLayout(s.layout); err != nil {
		return nil, err
	}

	// A version 1 row is written back as version 2 at the first flush.
	if v1 {
		s.saved = nil
	}

	s.launch = launchLayout(s.layout, s.mode)

	return s, nil
}

// launchLayout is the part of the saved layout a launch in mode restores.
func launchLayout(saved store.Layout, mode RestoreMode) store.Layout {
	out := store.Layout{Version: store.LayoutVersion}
	if mode == RestoreNone {
		return out
	}

	out.Key = saved.Key

	for _, w := range saved.Windows {
		w.UI = launchState(w.UI, mode)

		if w.Splits != nil {
			sp := *w.Splits
			w.Splits = &sp
		}

		out.Windows = append(out.Windows, w)
	}

	return out
}

// launchState is the part of the saved layout a launch in mode restores.
func launchState(saved store.UIState, mode RestoreMode) store.UIState {
	switch mode {
	case RestoreNone:
		return store.UIState{}
	case RestoreSafe:
		saved.Results, saved.Inspected, saved.Expanded = nil, nil, nil
	case RestoreAll:
	}

	if len(saved.Expanded) > maxExpanded {
		saved.Expanded = saved.Expanded[:maxExpanded]
	}

	if len(saved.ExpandedFolders) > maxExpandedFolders {
		saved.ExpandedFolders = saved.ExpandedFolders[:maxExpandedFolders]
	}

	return cloneUI(saved)
}

// Mode is how much this launch restores.
func (s *State) Mode() RestoreMode { return s.mode }

// RestoresSession reports whether this launch's windows rejoin the
// BigQuery sessions they last used: only a full restore does, so a safe
// or reset launch starts outside any session (WorkspaceOptions.
// ForgetSession). A nil State restores everything it has.
func (s *State) RestoresSession() bool { return s == nil || s.mode == RestoreAll }

// FromAutosave reports that the saved layout predates per-window frames
// (layout version 1): this launch reads the first window's frame and
// split sizes once from AppKit's autosave, then forgets those keys.
func (s *State) FromAutosave() bool { return s.v1 }

// LaunchWindows returns the saved window layouts this launch restores, in
// front-to-back order.
func (s *State) LaunchWindows() []store.WindowLayout {
	return slices.Clone(s.launch.Windows)
}

// Started records that the launch completed, so the next one restores
// everything again.
func (s *State) Started() {
	if s.opts.DB == nil {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), dbTimeout)
	defer cancel()

	if _, err := s.opts.DB.MarkLaunch(ctx, store.LaunchStarted); err != nil {
		s.opts.Logger.Warn("recording the launch failed", "err", err)
	}
}

// Window is one window's part of the saved state, by window ID.
type Window struct {
	s  *State
	id string
}

// Window returns the saved state of window id; the entry is made on the
// first update.
func (s *State) Window(id string) Window { return Window{s: s, id: id} }

// ID is the window's ID.
func (w Window) ID() string { return w.id }

// Launch returns the window's panes and tabs as this launch restores them.
func (w Window) Launch() store.UIState {
	l, _ := w.s.launch.Window(w.id)

	return cloneUI(l.UI)
}

// LaunchFrame returns the window frame and split sizes this launch
// restores ("" and nil when none were saved).
func (w Window) LaunchFrame() (frame string, splits *store.Splits) {
	l, _ := w.s.launch.Window(w.id)
	if l.Splits != nil {
		sp := *l.Splits
		splits = &sp
	}

	return l.Frame, splits
}

// LaunchLibrary returns the folder path saved for this window at quit ("" for
// the default library).
func (w Window) LaunchLibrary() string {
	l, _ := w.s.launch.Window(w.id)

	return l.Library
}

// Library returns the folder path recorded for this window ("" for the default
// library).
func (w Window) Library() string {
	w.s.mu.Lock()
	defer w.s.mu.Unlock()

	l, _ := w.s.layout.Window(w.id)

	return l.Library
}

// SetLibrary records the window's folder path ("" for the default library) and
// schedules a write when changed.
func (w Window) SetLibrary(root string) {
	w.s.mu.Lock()
	defer w.s.mu.Unlock()

	e := w.s.windowLocked(w.id)
	if e.Library == root {
		return
	}

	e.Library = root
	w.s.scheduleLocked()
}

// UI returns a copy of the window's current panes and tabs.
func (w Window) UI() store.UIState {
	w.s.mu.Lock()
	defer w.s.mu.Unlock()

	l, _ := w.s.layout.Window(w.id)

	return cloneUI(l.UI)
}

// UpdateUI changes the window's panes and tabs and schedules a write.
func (w Window) UpdateUI(fn func(*store.UIState)) {
	w.s.mu.Lock()
	defer w.s.mu.Unlock()

	fn(&w.s.windowLocked(w.id).UI)
	w.s.scheduleLocked()
}

// SetFrame records the window frame (NSWindow's saved-frame string) and
// split sizes and schedules a write.
func (w Window) SetFrame(frame string, splits store.Splits) {
	w.s.mu.Lock()
	defer w.s.mu.Unlock()

	e := w.s.windowLocked(w.id)
	e.Frame, e.Splits = frame, &splits
	w.s.scheduleLocked()
}

// windowLocked returns the layout entry of window id, adding it (first,
// and the key window when there is none) if missing. The layout keeps at
// most store.MaxLayoutWindows entries: adding one beyond drops the
// oldest other entry.
func (s *State) windowLocked(id string) *store.WindowLayout {
	for i := range s.layout.Windows {
		if s.layout.Windows[i].ID == id {
			return &s.layout.Windows[i]
		}
	}

	if len(s.layout.Windows) >= store.MaxLayoutWindows {
		dropped := s.layout.Windows[len(s.layout.Windows)-1].ID
		s.layout.Windows = s.layout.Windows[:len(s.layout.Windows)-1]
		s.opts.Logger.Warn("saved layout full; dropped a window", "window", dropped, "max", store.MaxLayoutWindows)
	}

	if s.layout.Key == "" {
		s.layout.Key = id
	}

	s.layout.Windows = append([]store.WindowLayout{{ID: id, Tab: id}}, s.layout.Windows...)

	return &s.layout.Windows[0]
}

// RemoveWindow forgets a window closed for good: its layout entry, its
// in-memory view states, and the key window when it was that one.
func (s *State) RemoveWindow(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.layout.Windows = slices.DeleteFunc(s.layout.Windows, func(w store.WindowLayout) bool { return w.ID == id })

	if s.layout.Key == id {
		s.layout.Key = ""
		if len(s.layout.Windows) > 0 {
			s.layout.Key = s.layout.Windows[0].ID
		}
	}

	for k := range s.views {
		if k.Window == id {
			delete(s.views, k)
		}
	}

	for k := range s.dirty {
		if k.Window == id {
			delete(s.dirty, k)
		}
	}

	s.viewOrder = slices.DeleteFunc(s.viewOrder, func(k store.ViewKey) bool { return k.Window == id })

	s.scheduleLocked()
}

// putViewLocked records k->state in s.views, refreshes k's recency, and
// evicts the least recently used entries past maxViewStates.
func (s *State) putViewLocked(k store.ViewKey, state string) {
	s.views[k] = state
	s.touchViewLocked(k)

	for len(s.views) > maxViewStates && len(s.viewOrder) > 0 {
		old := s.viewOrder[0]
		s.viewOrder = s.viewOrder[1:]
		delete(s.views, old)
		delete(s.dirty, old)
	}
}

func (s *State) touchViewLocked(k store.ViewKey) {
	if i := slices.Index(s.viewOrder, k); i >= 0 {
		s.viewOrder = append(s.viewOrder[:i], s.viewOrder[i+1:]...)
	}

	s.viewOrder = append(s.viewOrder, k)
}

// ViewState returns the window's editor view state of a query file ("" if
// none); a window without one gets the newest any window saved. In
// RestoreSafe and RestoreNone launches only states saved during this
// session are returned.
func (w Window) ViewState(fileID string) string {
	s := w.s
	if fileID == "" {
		return ""
	}

	k := store.ViewKey{Window: w.id, File: fileID}

	s.mu.Lock()
	st, ok := s.views[k]
	if ok {
		s.touchViewLocked(k)
	}
	closed := s.closed
	s.mu.Unlock()

	if ok || closed || s.opts.DB == nil || s.mode != RestoreAll {
		return st
	}

	ctx, cancel := context.WithTimeout(context.Background(), dbTimeout)
	defer cancel()

	st, err := s.opts.DB.ViewState(ctx, k)
	if err != nil {
		s.opts.Logger.Warn("reading view state failed", "err", err)

		return ""
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, raced := s.views[k]; !raced {
		s.putViewLocked(k, st)
	}

	return s.views[k]
}

// SetViewState records the window's editor view state of a query file.
func (w Window) SetViewState(fileID, state string) {
	s := w.s
	if fileID == "" {
		return
	}

	k := store.ViewKey{Window: w.id, File: fileID}

	s.mu.Lock()
	defer s.mu.Unlock()

	if prev, ok := s.views[k]; ok && prev == state {
		s.touchViewLocked(k)

		return
	}

	s.putViewLocked(k, state)
	s.dirty[k] = true
	s.scheduleLocked()
}

func (s *State) scheduleLocked() {
	if s.opts.DB == nil || s.closed {
		return
	}

	if s.timer == nil {
		s.timer = time.AfterFunc(s.opts.Delay, func() { _ = s.Flush() })
	} else {
		s.timer.Reset(s.opts.Delay)
	}
}

// Close stops the debounce timer, flushes any pending changes to the
// database, and suppresses further background writes so the database can
// be closed cleanly afterwards.
func (s *State) Close() {
	s.flushMu.Lock()
	defer s.flushMu.Unlock()

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()

		return
	}

	s.closed = true
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	s.mu.Unlock()

	if s.opts.DB != nil {
		_ = s.flushLocked()
	}
}

// Flush writes pending changes now (also called on quit). Unchanged
// layouts are not written.
func (s *State) Flush() error {
	if s.opts.DB == nil {
		return nil
	}

	s.flushMu.Lock()
	defer s.flushMu.Unlock()

	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()

	if closed {
		return nil
	}

	return s.flushLocked()
}

func (s *State) flushLocked() error {
	s.mu.Lock()

	encoded, err := store.EncodeLayout(s.layout)
	if err != nil {
		s.mu.Unlock()

		return err
	}

	layoutChanged := !bytes.Equal(encoded, s.saved)

	views := make(map[store.ViewKey]string, len(s.dirty))
	for k := range s.dirty {
		views[k] = s.views[k]
	}

	s.dirty = map[store.ViewKey]bool{}
	palette, paletteDirty := s.palette.Name(), s.paletteDirty
	s.paletteDirty = false
	s.mu.Unlock()

	if !layoutChanged && len(views) == 0 && !paletteDirty {
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), dbTimeout)
	defer cancel()

	if layoutChanged {
		err = s.opts.DB.SaveLayout(ctx, encoded)
	}

	if err == nil && len(views) > 0 {
		err = s.opts.DB.SaveViewStates(ctx, views, maxViewStates)
	}

	if err == nil && paletteDirty {
		err = s.opts.DB.SetMeta(ctx, chartPaletteKey, palette)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.writes++
	s.lastError = err

	if err != nil {
		// Retry these on the next write.
		for k := range views {
			if _, ok := s.views[k]; ok {
				s.dirty[k] = true
			}
		}

		s.paletteDirty = s.paletteDirty || paletteDirty

		s.opts.Logger.Warn("saving the layout failed", "err", err)

		return err
	}

	if layoutChanged {
		s.saved = encoded
	}

	return nil
}

// ChartPalette is the series palette of every chart (Tableau 10 until the
// user picks another).
func (s *State) ChartPalette() colorscale.Palette {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.palette
}

// SetChartPalette remembers the series palette and schedules a write.
func (s *State) SetChartPalette(p colorscale.Palette) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if p == s.palette {
		return
	}

	s.palette, s.paletteDirty = p, true
	s.scheduleLocked()
}

// Writes reports how many database writes ran and the last error (tests).
func (s *State) Writes() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.writes, s.lastError
}

// Reset forgets the saved layout, the editor view states and every
// query's chart picks (store.ResetUIState), and returns the chart palette
// to its default, on disk and in memory. Query files, their text and
// settings are kept. Queued chart picks writes are the caller's to drop
// first (ChartPicks.Reset).
func (s *State) Reset() error {
	s.mu.Lock()
	s.layout = store.Layout{Version: store.LayoutVersion}
	s.views, s.viewOrder, s.dirty = map[store.ViewKey]string{}, nil, map[store.ViewKey]bool{}
	s.saved, _ = store.EncodeLayout(s.layout)
	s.palette, s.paletteDirty = colorscale.Tableau10, false
	s.mu.Unlock()

	if s.opts.DB == nil {
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), dbTimeout)
	defer cancel()

	if err := s.opts.DB.ResetUIState(ctx); err != nil {
		return err
	}

	return s.opts.DB.SetMeta(ctx, chartPaletteKey, colorscale.Tableau10.Name())
}

// OpenFile names a window and the query file it shows ("" when none).
type OpenFile struct{ Window, File string }

// ResetInterface returns the GUI to its defaults like Reset, but keeps
// what the user is looking at in each open window: the inspected object
// and its tab, the results shown, and the editor view state of the
// window's open query file. open lists the windows in the order they
// opened; the saved order and the key window are kept.
func (s *State) ResetInterface(open []OpenFile) error {
	type kept struct {
		ui      store.UIState
		library string
		view    string
	}

	keep := make([]kept, len(open))
	for i, o := range open {
		w := s.Window(o.Window)
		keep[i] = kept{ui: w.UI(), library: w.Library(), view: w.ViewState(o.File)}
	}

	s.mu.Lock()
	order := make([]string, 0, len(s.layout.Windows))
	for _, w := range s.layout.Windows {
		order = append(order, w.ID)
	}

	key := s.layout.Key
	s.mu.Unlock()

	// A window that saved no layout yet may still have a view state.
	for _, o := range open {
		if !slices.Contains(order, o.Window) {
			order = append(order, o.Window)
		}
	}

	if err := s.Reset(); err != nil {
		return err
	}

	// Entries are added in the saved order (windowLocked puts each new one
	// first), so walk it from the end.
	byID := make(map[string]int, len(open))
	for i, o := range open {
		byID[o.Window] = i
	}

	for _, id := range slices.Backward(order) {
		i, ok := byID[id]
		if !ok {
			continue
		}

		k, o := keep[i], open[i]
		w := s.Window(o.Window)
		if k.library != "" {
			w.SetLibrary(k.library)
		}
		w.UpdateUI(func(u *store.UIState) {
			u.Inspected, u.InspectorTab, u.Results = k.ui.Inspected, k.ui.InspectorTab, k.ui.Results
		})

		if k.view != "" {
			w.SetViewState(o.File, k.view)
		}
	}

	s.mu.Lock()
	if slices.ContainsFunc(s.layout.Windows, func(w store.WindowLayout) bool { return w.ID == key }) {
		s.layout.Key = key
		s.scheduleLocked()
	}
	s.mu.Unlock()

	return nil
}

func cloneUI(u store.UIState) store.UIState {
	u.Expanded = slices.Clone(u.Expanded)
	u.ExpandedFolders = slices.Clone(u.ExpandedFolders)
	u.CollapsedWorkbooks = slices.Clone(u.CollapsedWorkbooks)
	u.CollapsedTableGroups = slices.Clone(u.CollapsedTableGroups)
	u.SchemaColumns = slices.Clone(u.SchemaColumns)

	if u.Inspected != nil {
		k := *u.Inspected
		u.Inspected = &k
	}

	if u.Results != nil {
		r := *u.Results
		u.Results = &r
	}

	return u
}

// ObjectKeyOf names an explorer object for the saved layout; false for
// nodes that cannot be shown again on their own (placeholders, shard
// groups, sections).
func ObjectKeyOf(o ObjectInfo) (store.ObjectKey, bool) {
	switch o.Kind {
	case KindProject, KindDataset, KindTable, KindView, KindMaterializedView,
		KindExternalTable, KindSnapshot, KindRoutine, KindModel:
		return store.ObjectKey{Kind: o.Kind.String(), Project: o.Project, Dataset: o.Dataset, Name: o.Name}, true
	case KindRoot, KindSection, KindPlaceholder, KindShardGroup:
	}

	return store.ObjectKey{}, false
}

// ObjectFromKey is the inverse of ObjectKeyOf.
func ObjectFromKey(k store.ObjectKey) (ObjectInfo, bool) {
	for kind, name := range kindNames {
		o := ObjectInfo{Kind: NodeKind(kind), Project: k.Project, Dataset: k.Dataset, Name: k.Name}

		if name != k.Kind || k.Project == "" {
			continue
		}

		if back, ok := ObjectKeyOf(o); ok && back == k {
			return o, true
		}
	}

	return ObjectInfo{}, false
}

// ResultsRefOf locates a finished run's results for the saved layout: a
// job's results, or a previewed table. false if there is nothing to reopen.
// fileID is the query file a job's results belong to ("" when none); a
// preview has none.
func ResultsRefOf(s RunSnapshot, fileID string) (store.ResultsRef, bool) {
	if s.State != RunDone {
		return store.ResultsRef{}, false
	}

	switch {
	case s.Job != nil && (s.Kind == RunKindQuery || s.Kind == RunKindJob):
		return store.ResultsRef{Project: s.Job.Project, Location: s.Job.Location, JobID: s.Job.JobID, FileID: fileID}, true
	case s.Kind == RunKindPreview && s.ResultTable != nil:
		t := s.ResultTable

		return store.ResultsRef{Project: t.Project, Dataset: t.Dataset, Table: t.Table}, true
	}

	return store.ResultsRef{}, false
}

// Reopen shows saved results again: the job's results or a new preview.
func (rn *Runner) Reopen(ref store.ResultsRef) *Run {
	if ref.JobID != "" {
		return rn.OpenJob(bq.JobRef{Project: ref.Project, Location: ref.Location, JobID: ref.JobID})
	}

	return rn.Preview(bq.TableRef{Project: ref.Project, Dataset: ref.Dataset, Table: ref.Table})
}
