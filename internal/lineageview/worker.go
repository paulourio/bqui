package lineageview

import (
	"sync"
	"sync/atomic"
)

// Worker runs relayouts off the main thread, one at a time: at most one
// job runs and one waits, and a new job replaces the waiting one (the
// latest view wins). Each job returns the function that applies its
// result; it is posted to the main thread unless Bump ran after the job
// was submitted. Safe for concurrent use.
type Worker struct {
	post  func(func())
	epoch atomic.Uint64

	mu      sync.Mutex
	running bool
	pending *workerJob
}

type workerJob struct {
	epoch uint64
	run   func() (apply func())
}

// NewWorker makes a worker that posts results with post.
func NewWorker(post func(func())) *Worker { return &Worker{post: post} }

// Submit queues run, replacing a job that has not started.
func (w *Worker) Submit(run func() (apply func())) {
	j := &workerJob{epoch: w.epoch.Load(), run: run}

	w.mu.Lock()
	if w.running {
		w.pending = j
		w.mu.Unlock()

		return
	}

	w.running = true
	w.mu.Unlock()

	go w.loop(j)
}

func (w *Worker) loop(j *workerJob) {
	for j != nil {
		apply := j.run()
		epoch := j.epoch

		if apply != nil {
			w.post(func() {
				if w.epoch.Load() == epoch {
					apply()
				}
			})
		}

		w.mu.Lock()
		j, w.pending = w.pending, nil

		if j == nil {
			w.running = false
		}
		w.mu.Unlock()
	}
}

// Bump drops the results of every job submitted so far, and the waiting
// job (a new document, or lineage switched off).
func (w *Worker) Bump() {
	w.epoch.Add(1)

	w.mu.Lock()
	w.pending = nil
	w.mu.Unlock()
}
