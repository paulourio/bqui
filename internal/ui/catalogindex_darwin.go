//go:build darwin

package ui

import (
	"log/slog"
	"reflect"
	"sync/atomic"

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

	if st.set && reflect.DeepEqual(st.cfg, cfg) && reflect.DeepEqual(st.lspOpts, opts) {
		return
	}

	st.cfg, st.lspOpts, st.set = cfg, opts, true
	a.stores.SetIndexConfig(cfg)

	if err := a.stores.Prime(opts); err != nil {
		slog.Warn("catalog index: no coordinator store", slog.Any("error", err))
	}
}

// watchCatalogIndex follows the index's status: while it grows, every
// window's explorer searches its filter again. Status changes arrive on
// bqlang's goroutines and can come in bursts, so at most one refresh
// waits for the main thread at a time.
func (a *App) watchCatalogIndex() {
	var pending atomic.Bool

	a.stores.SubscribeIndex(func() {
		if !pending.CompareAndSwap(false, true) {
			return
		}

		objc.Main(func() { // app-wide: every window's explorer and health row
			pending.Store(false)

			for _, s := range a.windows {
				s.Explorer.Model.RefreshSearch()
			}

			a.refreshAllHealth() // the Catalog row
		})
	})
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
