//go:build darwin

package ui

import (
	"context"
	"errors"
	"time"

	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/app"
)

// informationSchemaTimeout bounds one refresh from INFORMATION_SCHEMA. Each
// project and location query may take up to 15 s to answer, and they run one
// at a time.
const informationSchemaTimeout = 10 * time.Minute

// RefreshInformationSchema reloads the catalog's tables from
// INFORMATION_SCHEMA (the editor's F1 palette: Refresh Metadata from
// INFORMATION_SCHEMA), then has every window's language server refetch what
// it cached. The locations come from [ui.catalog]
// information_schema_locations; without them, every location the catalog
// knows. Main thread.
func (s *Shell) RefreshInformationSchema() {
	cs, release := s.stores.AcquireCurrent() // held until the refresh ends
	if cs == nil || !s.opts.Live {
		release()

		// Offline, the outcome is known at once; it is recorded all the
		// same, as a finished refresh is.
		msg := app.InfoSchemaRefreshMessage(catalog.InfoSchemaRefresh{}, catalog.ErrInfoSchemaRefreshOffline)
		s.refresh.done++
		s.refresh.last = msg
		s.status(msg)

		return
	}

	locations := s.catalogLocations()
	bridge := s.Editor.Bridge

	s.progress("Refreshing metadata from INFORMATION_SCHEMA…")

	refresh := s.refreshInfoSchema
	if refresh == nil {
		refresh = func(ctx context.Context, locs []string) (catalog.InfoSchemaRefresh, error) {
			return cs.RefreshInformationSchema(ctx, locs)
		}
	}

	go func() {
		defer release()

		ctx, cancel := context.WithTimeout(context.Background(), informationSchemaTimeout)
		defer cancel()

		loaded, err := refresh(ctx, locations)
		storeOK := err == nil
		if err == nil {
			_, err = bridge.RefreshCatalog(ctx)
		}

		msg := app.InfoSchemaRefreshMessage(loaded, err)

		s.main(func() {
			s.refresh.done++
			s.refresh.last = msg

			if storeOK && s.App != nil {
				s.forgetMetadata("")
				s.refreshOthers(func(w *Shell) func(context.Context) (catalog.RefreshStats, error) {
					return w.Editor.Bridge.RefreshCatalog
				})
			}

			if err != nil && !errors.Is(err, catalog.ErrInfoSchemaRefreshOffline) {
				pr := app.Explain(err)
				s.problem(app.Problem{Title: "Could not refresh metadata", Detail: pr.Detail, Hint: pr.Hint})

				return
			}

			s.status(msg)
		})
	}()
}

// catalogLocations is [ui.catalog] information_schema_locations from the user
// file (nil: every location the catalog knows). Main thread.
func (s *Shell) catalogLocations() []string {
	if s.opts.Config == nil {
		return nil
	}

	cfg, err := s.opts.Config.ConfigFor("", true)
	if err != nil {
		return nil
	}

	c, _ := app.CatalogIndexSettings(cfg.UI)

	return c.Locations
}
