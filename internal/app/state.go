package app

import (
	"bytes"
	"context"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/paulourio/bqui/internal/bq"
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
	// maxViewStates bounds the view_states table (one row per query file).
	maxViewStates = 500
	// maxExpanded bounds restored explorer expansion, so a launch fetches
	// at most this many projects and datasets.
	maxExpanded = 64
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

// State keeps the UI layout and per-query editor view states across
// launches. Updates are cheap: they change memory and schedule one
// debounced write, which is skipped when nothing changed. Methods are safe
// for concurrent use.
type State struct {
	opts   StateOptions
	mode   RestoreMode
	launch store.UIState // what this launch restores

	mu        sync.Mutex
	ui        store.UIState
	saved     []byte            // ui as last written
	views     map[string]string // file ID → view state (this session)
	dirty     map[string]bool   // view states not written yet
	timer     *time.Timer
	writes    int
	lastError error
}

// OpenState loads the saved layout and marks the launch as starting; call
// Started once the launch has completed.
func OpenState(opts StateOptions) (*State, error) {
	if opts.Delay <= 0 {
		opts.Delay = stateDelay
	}

	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}

	s := &State{opts: opts, views: map[string]string{}, dirty: map[string]bool{}}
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

	saved, err := opts.DB.LoadUIState(ctx)
	if err != nil {
		// A corrupt layout is not worth failing the launch for.
		opts.Logger.Warn("saved layout unreadable; using the default", "err", err)
	}

	if s.mode != RestoreNone {
		s.ui = saved
	}

	if s.saved, err = store.EncodeUIState(s.ui); err != nil {
		return nil, err
	}

	s.launch = launchState(s.ui, s.mode)

	return s, nil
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

	return cloneUI(saved)
}

// Mode is how much this launch restores.
func (s *State) Mode() RestoreMode { return s.mode }

// Launch returns the layout to restore at launch (already reduced to what
// Mode allows).
func (s *State) Launch() store.UIState { return cloneUI(s.launch) }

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

// UI returns a copy of the current layout.
func (s *State) UI() store.UIState {
	s.mu.Lock()
	defer s.mu.Unlock()

	return cloneUI(s.ui)
}

// UpdateUI changes the layout and schedules a write.
func (s *State) UpdateUI(fn func(*store.UIState)) {
	s.mu.Lock()
	defer s.mu.Unlock()

	fn(&s.ui)
	s.scheduleLocked()
}

// ViewState returns a query file's editor view state ("" if none). In
// RestoreSafe and RestoreNone launches only states saved during this
// session are returned.
func (s *State) ViewState(fileID string) string {
	if fileID == "" {
		return ""
	}

	s.mu.Lock()
	st, ok := s.views[fileID]
	s.mu.Unlock()

	if ok || s.opts.DB == nil || s.mode != RestoreAll {
		return st
	}

	ctx, cancel := context.WithTimeout(context.Background(), dbTimeout)
	defer cancel()

	st, err := s.opts.DB.ViewState(ctx, fileID)
	if err != nil {
		s.opts.Logger.Warn("reading view state failed", "err", err)

		return ""
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, raced := s.views[fileID]; !raced {
		s.views[fileID] = st
	}

	return s.views[fileID]
}

// SetViewState records a query file's editor view state.
func (s *State) SetViewState(fileID, state string) {
	if fileID == "" {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.views[fileID] == state {
		return
	}

	s.views[fileID] = state
	s.dirty[fileID] = true
	s.scheduleLocked()
}

func (s *State) scheduleLocked() {
	if s.opts.DB == nil {
		return
	}

	if s.timer == nil {
		s.timer = time.AfterFunc(s.opts.Delay, func() { _ = s.Flush() })
	} else {
		s.timer.Reset(s.opts.Delay)
	}
}

// Flush writes pending changes now (also called on quit). Unchanged
// layouts are not written.
func (s *State) Flush() error {
	if s.opts.DB == nil {
		return nil
	}

	s.mu.Lock()

	encoded, err := store.EncodeUIState(s.ui)
	if err != nil {
		s.mu.Unlock()

		return err
	}

	layoutChanged := !bytes.Equal(encoded, s.saved)

	views := make(map[string]string, len(s.dirty))
	for id := range s.dirty {
		views[id] = s.views[id]
	}

	s.dirty = map[string]bool{}
	s.mu.Unlock()

	if !layoutChanged && len(views) == 0 {
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), dbTimeout)
	defer cancel()

	if layoutChanged {
		err = s.opts.DB.SaveUIState(ctx, encoded)
	}

	if err == nil && len(views) > 0 {
		err = s.opts.DB.SaveViewStates(ctx, views, maxViewStates)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.writes++
	s.lastError = err

	if err != nil {
		// Retry these on the next write.
		for id := range views {
			s.dirty[id] = true
		}

		s.opts.Logger.Warn("saving the layout failed", "err", err)

		return err
	}

	if layoutChanged {
		s.saved = encoded
	}

	return nil
}

// Writes reports how many database writes ran and the last error (tests).
func (s *State) Writes() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.writes, s.lastError
}

// Reset forgets the saved layout and editor view states, on disk and in
// memory. Query files, their text and settings are kept.
func (s *State) Reset() error {
	s.mu.Lock()
	s.ui = store.UIState{}
	s.views, s.dirty = map[string]string{}, map[string]bool{}
	s.saved, _ = store.EncodeUIState(s.ui)
	s.mu.Unlock()

	if s.opts.DB == nil {
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), dbTimeout)
	defer cancel()

	return s.opts.DB.ResetUIState(ctx)
}

// ResetInterface returns the GUI to its defaults like Reset, but keeps
// what the user is looking at: the inspected object and its tab, the
// results shown, and the editor view state of the open query file (""
// when none is open).
func (s *State) ResetInterface(openFile string) error {
	kept := s.UI()
	view := s.ViewState(openFile)

	if err := s.Reset(); err != nil {
		return err
	}

	s.UpdateUI(func(u *store.UIState) {
		u.Inspected, u.InspectorTab, u.Results = kept.Inspected, kept.InspectorTab, kept.Results
	})

	if view != "" {
		s.SetViewState(openFile, view)
	}

	return nil
}

func cloneUI(u store.UIState) store.UIState {
	u.Expanded = slices.Clone(u.Expanded)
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
func ResultsRefOf(s RunSnapshot) (store.ResultsRef, bool) {
	if s.State != RunDone {
		return store.ResultsRef{}, false
	}

	switch {
	case s.Job != nil && (s.Kind == RunKindQuery || s.Kind == RunKindJob):
		return store.ResultsRef{Project: s.Job.Project, Location: s.Job.Location, JobID: s.Job.JobID}, true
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
