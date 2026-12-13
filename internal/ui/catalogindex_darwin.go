//go:build darwin

package ui

import (
	"context"
	"log/slog"
	"reflect"
	"time"

	"github.com/paulourio/bqlang/bqconfig"
	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/objc"
)

// catalogIndexState is what applyCatalogIndex last gave the shared stores.
type catalogIndexState struct {
	cfg     catalog.IndexConfig
	lspOpts *bqconfig.LSPOptions // the options the coordinator was primed for
	set     bool
}

// catalogIndexInput collects [ui.catalog], [ui.labels] automatic and the
// saved billing project, location, pins and stars. A user file that does
// not load keeps the defaults (each window reports it).
func (a *App) catalogIndexInput() app.CatalogIndexInput {
	in := app.CatalogIndexInput{
		Billing:  a.settings.BillingProject,
		Location: a.settings.Prefs.Location,
		Pinned:   a.settings.PinnedProjects,
		Starred:  a.settings.Starred,
		Labels:   true,
	}

	in.Settings, _ = app.CatalogIndexSettings(nil)

	if a.opts.Config == nil {
		return in
	}

	cfg, err := a.opts.Config.ConfigFor("", true)
	if err != nil {
		return in
	}

	in.Settings, _ = app.CatalogIndexSettings(cfg.UI)
	in.Labels, _ = app.AutoLabels(cfg.UI)

	return in
}

// applyCatalogIndex gives the catalog index its configuration and makes
// the shared store for the app's current editor options its coordinator,
// so a new billing project moves the index at once. It runs at launch,
// when the user file changes and after every settings save; nothing
// changes when neither the configuration nor the options did. Main
// thread.
func (a *App) applyCatalogIndex() {
	cfg := app.CatalogIndexConfig(a.catalogIndexInput())
	opts := a.lspOptions()
	st := &a.catalogIndex

	if a.objectTimes != nil {
		// A replaced PARTITIONS copy setting drops the old one's problem
		// at once, not at the next Telescope open.
		a.objectTimes.SettingChanged(a.partitionSnapshot().ID)
	}

	if st.set && reflect.DeepEqual(st.cfg, cfg) && reflect.DeepEqual(st.lspOpts, opts) {
		return
	}

	st.cfg, st.lspOpts, st.set = cfg, opts, true
	a.stores.SetIndexConfig(cfg)

	if err := a.stores.Prime(opts); err != nil {
		slog.Warn("catalog index: no coordinator store", slog.Any("error", err))
	}
}

// watchCatalogIndex follows the index's status (onCatalogStatus).
func (a *App) watchCatalogIndex() { a.stores.SubscribeIndex(a.notifyCatalogStatus) }

// notifyCatalogStatus runs onCatalogStatus on the main thread. Status
// changes arrive on bqlang's goroutines (and from ObjectTimes) and can
// come in bursts, so at most one update waits for the main thread at a
// time. Any goroutine.
func (a *App) notifyCatalogStatus() {
	if !a.catalogPending.CompareAndSwap(false, true) {
		return
	}

	objc.Main(func() { // app-wide: every window's explorer, health row and status bar
		a.catalogPending.Store(false)
		a.onCatalogStatus()
	})
}

// catalogStatus is the index status with bqui's own PARTITIONS copy
// problem merged in, as health, the status bar and Settings show it.
func (a *App) catalogStatus() catalog.CatalogIndexStatus {
	var st catalog.CatalogIndexStatus
	if a.indexStatus != nil {
		st = a.indexStatus()
	} else {
		st = a.stores.Current().CatalogIndexStatus() // nil-safe
	}

	if a.objectTimes == nil {
		return st
	}

	msg, at := a.objectTimes.CopyProblem()

	return app.CatalogStatusWith(st, msg, at)
}

// onCatalogStatus shows the index's status: while it grows, every
// window's explorer searches its filter again; the Catalog health row,
// the catalog times progress line, a new copy failure's warning and the
// copy setting's problem in Settings follow it. Main thread.
func (a *App) onCatalogStatus() {
	for _, s := range a.windows {
		s.Explorer.Model.RefreshSearch()
	}

	a.refreshAllHealth() // the Catalog row

	st := a.catalogStatus()

	if line := app.TimesProgressText(st); line != a.timesLine {
		for _, s := range a.windows {
			if a.timesLine != "" && s.Bar != nil {
				s.Bar.Retract(a.timesLine)
			}

			if line != "" {
				s.post(app.NewStatus(app.StatusProgress, line))
			}
		}

		a.timesLine = line
	}

	if t := st.ObjectTimes; t.CopyError != "" && t.CopyErrorAt.After(a.copyErrSeen) {
		a.copyErrSeen = t.CopyErrorAt
		for _, s := range a.windows {
			s.post(app.CopyErrorLine(st))
		}
	}

	if a.prefs != nil {
		a.prefs.syncCopyProblem(app.CopyErrorText(st))
	}
}

// WaitCatalogStores waits up to timeout for the shared catalog stores
// closing in the background (the last window closed) to finish, so their
// disk caches are flushed and their index leases released before the
// process exits. Quit (WillTerminate) calls it.
func (a *App) WaitCatalogStores(timeout time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	if err := a.stores.WaitClosing(ctx); err != nil {
		slog.Default().Warn("catalog stores still closing at quit", "timeout", timeout, "err", err)
	}
}

// ReindexCatalog forgets the index's backoffs and blocked projects and
// asks it to list the whole catalog again (View ▸ Re-index the Catalog).
func (s *Shell) ReindexCatalog() {
	st := s.stores.Current()
	if st == nil || !s.opts.Live {
		return
	}

	st.ResetIndexState("")
	st.Prefetch(catalog.IndexScope{Force: true})
	s.status("Re-indexing the catalog in the background…")
}
