package app

import (
	"errors"
	"strconv"

	"github.com/paulourio/bqui/internal/results"
)

// maxHolds bounds the open holds on one run: each holder is a copy or an
// export, and a window runs at most one of each at a time, so 8 leaves
// room for replaced jobs that are still winding down.
const maxHolds = 8

var (
	// ErrResultsClosed is returned by Hold once the run's results were
	// discarded (Close has begun).
	ErrResultsClosed = errors.New("app: the results were discarded")
	// ErrTooManyHolds is returned by Hold when maxHolds readers already
	// hold the run.
	ErrTooManyHolds = errors.New("app: " + strconv.Itoa(maxHolds) + " copies or exports are still reading these results")
)

// Hold keeps the run's grid readable, spill file and cache shards
// included, until release, even across Close: Close then frees them when
// the last holder releases. release is idempotent and safe on any
// goroutine. Take the hold on the goroutine that decided to read (the
// main thread for UI actions), before starting the reader, so a Close
// that follows cannot free the results first.
func (r *Run) Hold() (release func(), err error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	switch {
	case r.closing:
		return nil, ErrResultsClosed
	case r.holds >= maxHolds:
		return nil, ErrTooManyHolds
	}

	r.holds++

	released := false

	return func() {
		r.mu.Lock()
		if released {
			r.mu.Unlock()

			return
		}

		released = true
		r.holds--
		free := r.holds == 0 && r.closing && r.drained && !r.freed
		if free {
			r.freed = true
		}
		r.mu.Unlock()

		if free {
			r.free()
		}
	}, nil
}

// ParkCache drops the run's cached chunks and rows when no reader holds the
// run and no results window shares it, freeing shared budget space while the
// run stays parked in the background.
func (r *Run) ParkCache() {
	r.mu.Lock()

	var g *results.Grid
	if !r.closing && r.holds == 0 && r.share == nil {
		g = r.snap.Grid
	}

	r.mu.Unlock()

	if g != nil {
		g.PurgeCache()
	}
}

// free closes the spill file and returns the grid's share of the shared
// cache budgets. The caller sets r.freed under r.mu first, so it runs once.
func (r *Run) free() {
	r.mu.Lock()
	sp, g := r.spill, r.snap.Grid
	r.spill = nil
	r.mu.Unlock()

	if sp != nil {
		_ = sp.Close()
	}

	// Return the grid's share of the shared cache budgets now rather than
	// when the grid is collected.
	if g != nil {
		g.Release()
	}
}
