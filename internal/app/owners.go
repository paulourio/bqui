package app

import "errors"

// A run has at most two owners: the pane that started it (or the slot
// that parks it, which takes over that same ownership) and one results
// window. The UI brings an existing results window to the front instead
// of sharing again, so a second share is refused.

// ErrAlreadyShared is returned by Share while a share of the run is still
// held. The UI never reaches it: it brings that window to the front.
var ErrAlreadyShared = errors.New("app: a results window already shows these results")

// watcher is a share's update callback, posted through its owner's post.
type watcher struct {
	post func(func())
	fn   func(*Run)
}

// Share makes the caller an owner of the run's results. The results stay
// readable and keep loading on demand (FetchMore) until every owner has
// released them. onUpdate (nil: none) is called through post after every
// update the Runner delivers, until release. post is the owner's own
// main-thread dispatch, so updates keep arriving after the window that
// started the run has closed. release is idempotent, safe on any
// goroutine, and never blocks; the last release closes the run (Close) on
// a goroutine of its own. Share fails with ErrResultsClosed once the last
// owner has released (or Close has begun), and with ErrAlreadyShared while
// another share is held.
func (r *Run) Share(post func(func()), onUpdate func(*Run)) (release func(), err error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	switch {
	case r.closing:
		return nil, ErrResultsClosed
	case r.share != nil:
		return nil, ErrAlreadyShared
	}

	w := &watcher{post: post, fn: onUpdate}
	r.share = w
	r.owners++

	released := false

	return func() {
		r.mu.Lock()
		if released {
			r.mu.Unlock()

			return
		}

		released = true
		if r.share == w {
			r.share = nil
		}
		r.mu.Unlock()

		r.dropOwner()
	}, nil
}

// Release gives up the ownership the run is created with: the pane that
// started it moved on. Idempotent and non-blocking; when no other owner
// remains it closes the run on a goroutine of its own.
func (r *Run) Release() {
	r.mu.Lock()
	gone := r.creatorGone
	r.creatorGone = true
	r.mu.Unlock()

	if !gone {
		r.dropOwner()
	}
}

// Owners reports the run's current owners (smoke checks and tests).
func (r *Run) Owners() int {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.owners
}

// dropOwner removes one owner; the last one closes the run.
func (r *Run) dropOwner() {
	r.mu.Lock()
	r.owners--
	last := r.owners == 0 && !r.closing
	if last {
		r.closing = true // Holds and Shares refuse from now on
	}
	r.mu.Unlock()

	if last {
		go r.Close() // Close tolerates closing already set
	}
}

// shareWatcher returns the share's update callback, if any.
func (r *Run) shareWatcher() *watcher {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.share == nil || r.share.fn == nil {
		return nil
	}

	return r.share
}
