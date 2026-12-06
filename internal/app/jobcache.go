package app

import (
	"container/list"
	"sync"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
)

// Bounds of a window's job cache.
const (
	MaxCachedJobs    = 64
	MaxJobCacheBytes = 32 << 20
)

// jobStageBytes is what a job's size estimate counts per plan stage, on
// top of its steps' text.
const jobStageBytes = 512

// JobCache keeps finished jobs' jobs.get answers (they never change once
// the job is DONE), least recently used first out, within a count and a
// byte budget. Safe for concurrent use.
type JobCache struct {
	maxJobs  int
	maxBytes int64

	mu    sync.Mutex
	bytes int64
	order *list.List // of *jobEntry, most recent at the front
	byRef map[string]*list.Element
}

type jobEntry struct {
	key   string
	job   *bigquery.Job
	bytes int64
}

// NewJobCache makes a cache of at most maxJobs jobs and maxBytes bytes
// (jobBytes' estimate).
func NewJobCache(maxJobs int, maxBytes int64) *JobCache {
	return &JobCache{maxJobs: maxJobs, maxBytes: maxBytes, order: list.New(), byRef: map[string]*list.Element{}}
}

func jobKey(ref bq.JobRef) string { return ref.Project + ":" + ref.Location + "." + ref.JobID }

// Get returns ref's job if it is kept (nil cache: never).
func (c *JobCache) Get(ref bq.JobRef) (*bigquery.Job, bool) {
	if c == nil {
		return nil, false
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	e, ok := c.byRef[jobKey(ref)]
	if !ok {
		return nil, false
	}

	c.order.MoveToFront(e)

	je, _ := e.Value.(*jobEntry)

	return je.job, true
}

// Put keeps j as ref's job when it is DONE and fits the byte budget on
// its own; older jobs leave to make room.
func (c *JobCache) Put(ref bq.JobRef, j *bigquery.Job) {
	if c == nil || j == nil || j.Status == nil || j.Status.State != "DONE" {
		return
	}

	n := jobBytes(j)
	if n > c.maxBytes {
		return
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	key := jobKey(ref)
	if e, ok := c.byRef[key]; ok {
		c.remove(e)
	}

	c.byRef[key] = c.order.PushFront(&jobEntry{key: key, job: j, bytes: n})
	c.bytes += n

	for c.order.Len() > c.maxJobs || c.bytes > c.maxBytes {
		c.remove(c.order.Back())
	}
}

func (c *JobCache) remove(e *list.Element) {
	je, _ := e.Value.(*jobEntry)
	c.order.Remove(e)
	delete(c.byRef, je.key)
	c.bytes -= je.bytes
}

// Len is how many jobs the cache holds (tests).
func (c *JobCache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.order.Len()
}

// jobBytes estimates what a job holds: its query text, a fixed share per
// plan stage and its steps' substeps.
func jobBytes(j *bigquery.Job) int64 {
	n := int64(1024)

	if cf := j.Configuration; cf != nil && cf.Query != nil {
		n += int64(len(cf.Query.Query))
	}

	if st := j.Statistics; st != nil && st.Query != nil {
		for _, s := range st.Query.QueryPlan {
			n += jobStageBytes
			if s == nil {
				continue
			}

			for _, step := range s.Steps {
				if step == nil {
					continue
				}

				for _, sub := range step.Substeps {
					n += int64(len(sub))
				}
			}
		}
	}

	return n
}
