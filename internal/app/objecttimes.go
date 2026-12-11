package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/bq"
)

// Catalog object times are read when Telescope opens: bqlang's
// RefreshObjectTimes reads INFORMATION_SCHEMA and the user's copy of
// INFORMATION_SCHEMA.PARTITIONS at most once a day per project and
// location. This file builds the request, keeps the copy's resolved
// columns, and words what the status bar, the health popover and Settings
// show. It holds no UI.

// copyResolveTimeout bounds the one tables.get that resolves the copy's
// columns.
const copyResolveTimeout = 20 * time.Second

// TimesRefresher reads object times into the catalog cache and reports the
// index status; *catalog.Store implements it.
type TimesRefresher interface {
	RefreshObjectTimes(ctx context.Context, req catalog.ObjectTimesRequest) (catalog.ObjectTimesRefresh, error)
	CatalogIndexStatus() catalog.CatalogIndexStatus
}

var _ TimesRefresher = (*catalog.Store)(nil)

// TimesInput is what a refresh reads from the settings: the copy of
// INFORMATION_SCHEMA.PARTITIONS ("" for none), the billing project that
// qualifies a copy ID without one, and the byte cap of the copy query (0:
// bqlang's INFORMATION_SCHEMA cap).
type TimesInput struct {
	CopyID, Billing string
	MaxBytesBilled  int64
}

// ObjectTimes resolves the copy's columns for the refresh and keeps the
// last resolution: one entry, for the setting's current value. Its methods
// may be called from any goroutine.
type ObjectTimes struct {
	// Tables reads the copy's schema.
	Tables tableGetter
	// OnChange, when set, hears that CopyProblem changed; it may run on
	// any goroutine.
	OnChange func()

	mu   sync.Mutex
	copy copyCache
}

// copyCache is the last resolution of the copy setting id: its request,
// or the problem that stopped it, and when it was made.
type copyCache struct {
	id   string
	spec catalog.PartitionsCopy
	err  error
	at   time.Time
}

// Telescope returns the refresh a Telescope session runs once as it opens
// (picker.Options.RefreshTimes). It resolves the copy when in names one,
// then asks st for the times; done, when set, hears the outcome unless
// the session closed first. A copy that cannot be resolved is reported
// through CopyProblem, and the refresh runs without it.
func (o *ObjectTimes) Telescope(st TimesRefresher, in TimesInput, done func(catalog.ObjectTimesRefresh, error)) func(context.Context) {
	return func(ctx context.Context) {
		var req catalog.ObjectTimesRequest
		req.PartitionsCopy = o.resolveCopy(ctx, st, in)

		rep, err := st.RefreshObjectTimes(ctx, req)
		if ctx.Err() != nil {
			slog.Debug("catalog times: refresh stopped", "err", err)

			return
		}

		if errors.Is(err, catalog.ErrObjectTimesUnavailable) {
			slog.Debug("catalog times: unavailable", "err", err)
		}

		if done != nil {
			done(rep, err)
		}
	}
}

// resolveCopy returns the copy request for in, from the cache when the
// last resolution of the same setting succeeded and bqlang has reported no
// copy failure since; nil when there is no copy or it cannot be resolved.
func (o *ObjectTimes) resolveCopy(ctx context.Context, st TimesRefresher, in TimesInput) *catalog.PartitionsCopy {
	o.mu.Lock()
	c := o.copy
	o.mu.Unlock()

	if in.CopyID == "" {
		if c.id != "" || c.err != nil {
			o.store(copyCache{})
		}

		return nil
	}

	if c.id == in.CopyID && c.err == nil && !st.CatalogIndexStatus().ObjectTimes.CopyErrorAt.After(c.at) {
		spec := c.spec
		spec.MaxBytesBilled = in.MaxBytesBilled

		return &spec
	}

	spec, err := o.lookupCopy(ctx, in)
	if ctx.Err() != nil {
		return nil // closing: neither a result nor a problem
	}

	next := copyCache{id: in.CopyID, spec: spec, at: time.Now()}
	if err != nil {
		next.err = fmt.Errorf("PARTITIONS copy %s: %w", in.CopyID, err)
		// A setting that stays broken keeps the time it first failed, so
		// each open does not warn again about the same failure.
		if c.id == in.CopyID && errText(c.err) == next.err.Error() {
			next.at = c.at
		}
	}

	o.store(next)

	if err != nil {
		return nil
	}

	spec.MaxBytesBilled = in.MaxBytesBilled

	return &spec
}

// SettingChanged forgets the copy resolved for another setting value, and
// with it bqui's own problem with that copy, so Settings stops showing a
// failure of a value the user replaced. The next open resolves id.
func (o *ObjectTimes) SettingChanged(id string) {
	o.mu.Lock()
	stale := o.copy.id != id && (o.copy.id != "" || o.copy.err != nil)
	o.mu.Unlock()

	if stale {
		o.store(copyCache{})
	}
}

// lookupCopy reads the copy's schema and builds its request.
func (o *ObjectTimes) lookupCopy(ctx context.Context, in TimesInput) (catalog.PartitionsCopy, error) {
	ref, err := bq.ParseTableRef(in.CopyID, in.Billing)
	if err != nil {
		return catalog.PartitionsCopy{}, err
	}

	if o.Tables == nil {
		return catalog.PartitionsCopy{}, errors.New("table metadata is unavailable")
	}

	ctx, cancel := context.WithTimeout(ctx, copyResolveTimeout)
	defer cancel()

	meta, err := o.Tables.GetTable(ctx, ref)
	if err != nil {
		return catalog.PartitionsCopy{}, err
	}

	return PartitionsCopyOf(ref, meta, 0)
}

// store replaces the cached resolution and tells OnChange when the
// problem it reports changed.
func (o *ObjectTimes) store(c copyCache) {
	o.mu.Lock()
	changed := errText(o.copy.err) != errText(c.err)
	o.copy = c
	o.mu.Unlock()

	if changed && o.OnChange != nil {
		o.OnChange()
	}
}

func errText(err error) string {
	if err == nil {
		return ""
	}

	return err.Error()
}

// CopyProblem is bqui's own problem with the copy (its ID, its schema, or
// reading it), worded as bqlang words its copy failures, and when it
// arose; "" when there is none.
func (o *ObjectTimes) CopyProblem() (msg string, at time.Time) {
	o.mu.Lock()
	defer o.mu.Unlock()

	if o.copy.err == nil {
		return "", time.Time{}
	}

	return o.copy.err.Error(), o.copy.at
}

// CatalogStatusWith returns st with the newer of bqlang's copy failure and
// bqui's own copy problem msg (at at). Health, the status bar and Settings
// read this merged status.
func CatalogStatusWith(st catalog.CatalogIndexStatus, msg string, at time.Time) catalog.CatalogIndexStatus {
	if msg != "" && (st.ObjectTimes.CopyError == "" || at.After(st.ObjectTimes.CopyErrorAt)) {
		st.ObjectTimes.CopyError, st.ObjectTimes.CopyErrorAt = msg, at
	}

	return st
}

// TimesProgressText is the status bar line while object times are read;
// "" otherwise.
func TimesProgressText(st catalog.CatalogIndexStatus) string {
	if !st.ObjectTimes.Running {
		return ""
	}

	return timesProgress(st.ObjectTimes) + "…"
}

func timesProgress(t catalog.ObjectTimesStatus) string {
	return fmt.Sprintf("Reading catalog times: %d of %d locations", t.PairsDone, t.PairsTotal)
}

// TimesDoneText is the status bar line for a finished refresh: the
// updates read when it queried anything, a warning for a failure, and
// nothing for a fresh cache, an unavailable refresh or a closed Telescope.
func TimesDoneText(rep catalog.ObjectTimesRefresh, err error) StatusMessage {
	switch {
	case errors.Is(err, catalog.ErrObjectTimesUnavailable) || errors.Is(err, context.Canceled):
		return StatusMessage{}
	case err != nil:
		return NewStatus(StatusWarning, "Catalog times: "+shortError(err))
	case !TimesQueried(rep):
		return StatusMessage{}
	}

	return NewStatus(StatusInfo, "Catalog times read: "+plural(int64(rep.Rows+rep.CopyRows+rep.Views), "update"))
}

// TimesQueried reports whether a refresh sent any query, so the cache may
// hold newer times.
func TimesQueried(rep catalog.ObjectTimesRefresh) bool {
	return rep.Queries > 0 || rep.CopyQueried || rep.ViewQueries > 0
}

// CopyErrorText is the copy failure as the Settings row shows it, with
// its local time; "" when there is none.
func CopyErrorText(st catalog.CatalogIndexStatus) string {
	t := st.ObjectTimes
	if t.CopyError == "" {
		return ""
	}

	return trimHealthDetail("Last read failed " + t.CopyErrorAt.Local().Format("2006-01-02 15:04") + ": " + t.CopyError)
}

// CopyErrorLine is the status bar warning for a copy failure; the zero
// message when there is none.
func CopyErrorLine(st catalog.CatalogIndexStatus) StatusMessage {
	if st.ObjectTimes.CopyError == "" {
		return StatusMessage{}
	}

	return NewStatus(StatusWarning, "Catalog times: "+st.ObjectTimes.CopyError+" (Settings ▸ Catalog)")
}
