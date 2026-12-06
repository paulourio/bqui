package app

import (
	"container/list"
	"context"
	"sync"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
)

// Bounds of a window's script cache.
const (
	MaxCachedScripts    = 32
	MaxScriptCacheBytes = 16 << 20
	// MaxStageCounts bounds the finished statements whose stage counts
	// the store keeps (a few bytes each); past it the table starts over.
	MaxStageCounts = 4096
)

// statementBytes is what a statement's size estimate counts on top of
// its text and error.
const statementBytes = 256

// ScriptStore lists scripts' statements and fetches their child jobs. It
// keeps finished scripts (their statement lists no longer change), least
// recently used first out, within a count and a byte budget, and child
// jobs through a JobCache. Safe for concurrent use.
type ScriptStore struct {
	be   JobsBackend
	jobs *JobCache

	mu     sync.Mutex
	bytes  int64
	order  *list.List // of *scriptEntry, most recent at the front
	byJob  map[string]*list.Element
	max    int
	budget int64
	// stages are finished jobs' stage counts, so a listing shown again
	// reads none of them twice (at most MaxStageCounts).
	stages map[string]StageCount
}

type scriptEntry struct {
	key    string
	script Script
	bytes  int64
}

// NewScriptStore makes a store reading be, keeping child jobs in jobs
// (nil: none kept).
func NewScriptStore(be JobsBackend, jobs *JobCache) *ScriptStore {
	return newScriptStore(be, jobs, MaxCachedScripts, MaxScriptCacheBytes)
}

func newScriptStore(be JobsBackend, jobs *JobCache, maxScripts int, maxBytes int64) *ScriptStore {
	return &ScriptStore{be: be, jobs: jobs, order: list.New(), byJob: map[string]*list.Element{}, max: maxScripts, budget: maxBytes}
}

// Script lists parent's statements: from the store when it kept them,
// else from BigQuery; a final listing (the parent has finished) is kept
// once it is settled (no statement still listed running).
func (s *ScriptStore) Script(ctx context.Context, parent bq.JobRef, final bool, total int64) (Script, error) {
	if sc, ok := s.Cached(parent); ok {
		return sc, nil
	}

	sc, err := LoadScript(ctx, s.be, parent, final, total)
	if err != nil || !final || !sc.Settled() {
		return sc, err
	}

	s.keep(sc)

	return sc, nil
}

// Cached returns parent's statements when the store kept them (no
// request: callable on the main thread).
func (s *ScriptStore) Cached(parent bq.JobRef) (Script, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	e, ok := s.byJob[jobKey(parent)]
	if !ok {
		return Script{}, false
	}

	s.order.MoveToFront(e)

	se, _ := e.Value.(*scriptEntry)

	return se.script, true
}

func (s *ScriptStore) keep(sc Script) {
	n := scriptBytes(sc)
	if n > s.budget {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	key := jobKey(sc.Parent)
	if e, ok := s.byJob[key]; ok {
		s.remove(e)
	}

	s.byJob[key] = s.order.PushFront(&scriptEntry{key: key, script: sc, bytes: n})
	s.bytes += n

	for s.order.Len() > s.max || s.bytes > s.budget {
		s.remove(s.order.Back())
	}
}

func (s *ScriptStore) remove(e *list.Element) {
	se, _ := e.Value.(*scriptEntry)
	s.order.Remove(e)
	delete(s.byJob, se.key)
	s.bytes -= se.bytes
}

// Job returns a job's jobs.get answer: from the cache when it is there,
// else from BigQuery (and kept when DONE).
func (s *ScriptStore) Job(ctx context.Context, ref bq.JobRef) (*bigquery.Job, error) {
	if j, ok := s.jobs.Get(ref); ok {
		return j, nil
	}

	j, err := s.be.GetJob(ctx, ref)
	if err != nil {
		return nil, err
	}

	s.jobs.Put(ref, j)
	s.keepStages(ref, j)

	return j, nil
}

// Refresh lists parent's statements again, incrementally on prev (the
// listing shown, of the same parent; RefreshScript): from the store when
// it kept them; a final, settled listing is kept.
func (s *ScriptStore) Refresh(ctx context.Context, prev Script, parent bq.JobRef, final bool, total int64) (Script, error) {
	if sc, ok := s.Cached(parent); ok {
		return sc, nil
	}

	sc, err := RefreshScript(ctx, s.be, prev, parent, final, total)
	if err != nil || !final || !sc.Settled() {
		return sc, err
	}

	s.keep(sc)

	return sc, nil
}

// StageCount is a finished job's stage count when the store read its job
// before (no request: callable on the main thread).
func (s *ScriptStore) StageCount(ref bq.JobRef) (StageCount, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	c, ok := s.stages[jobKey(ref)]

	return c, ok
}

// keepStages notes a DONE job's stage count; past MaxStageCounts the
// table starts over.
func (s *ScriptStore) keepStages(ref bq.JobRef, j *bigquery.Job) {
	if j == nil || j.Status == nil || j.Status.State != "DONE" {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.stages == nil || len(s.stages) >= MaxStageCounts {
		s.stages = make(map[string]StageCount)
	}

	s.stages[jobKey(ref)] = StagesOf(j)
}

// scriptBytes estimates what a script's listing holds.
func scriptBytes(sc Script) int64 {
	n := int64(statementBytes)
	for _, st := range sc.Statements {
		n += statementBytes + int64(len(st.Text)+len(st.Error))
	}

	return n
}
