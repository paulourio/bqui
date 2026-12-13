//go:build darwin

package ui

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/objc"
)

// informationSchemaTimeout bounds one refresh from INFORMATION_SCHEMA. Each
// project and location query may take up to 15 s to answer, and they run one
// at a time.
const informationSchemaTimeout = 10 * time.Minute

// infoSchemaJob is one INFORMATION_SCHEMA refresh in flight; the windows
// that asked for it hear its outcome.
type infoSchemaJob struct{ asked []*Shell }

// infoSchemaJobs are the refreshes in flight, per App and per billing
// project and locations: a request for the same ones while one runs joins
// it instead of starting another. An entry lives until its refresh ends,
// so there is at most one per pair asked for at once. Main thread only.
var infoSchemaJobs = map[*App]map[string]*infoSchemaJob{}

// RefreshInformationSchema reloads the catalog's tables from
// INFORMATION_SCHEMA (the editor's F1 palette: Refresh Metadata from
// INFORMATION_SCHEMA), then has every window's language server refetch what
// it cached. The locations come from [ui.catalog]
// information_schema_locations; without them, every location the catalog
// knows. One refresh per billing project and locations runs at a time,
// app-wide. Main thread.
func (s *Shell) RefreshInformationSchema() {
	cs, release := s.stores.AcquireCurrent() // held until the refresh ends
	if cs == nil || !s.opts.Live {
		release()

		// Offline, the outcome is known at once; it is recorded all the
		// same, as a finished refresh is.
		s.infoSchemaDone(app.InfoSchemaRefreshMessage(catalog.InfoSchemaRefresh{}, catalog.ErrInfoSchemaRefreshOffline), nil)

		return
	}

	locations := s.catalogLocations()
	key := s.BillingProject() + "\x00" + strings.Join(locations, ",")

	s.progress("Refreshing metadata from INFORMATION_SCHEMA…")

	jobs := infoSchemaJobs[s.App]
	if job, ok := jobs[key]; ok {
		release()

		if !slices.Contains(job.asked, s) {
			job.asked = append(job.asked, s)
		}

		return
	}

	if jobs == nil {
		jobs = map[string]*infoSchemaJob{}
		infoSchemaJobs[s.App] = jobs
	}

	job := &infoSchemaJob{asked: []*Shell{s}}
	jobs[key] = job

	refresh := s.refreshInfoSchema
	if refresh == nil {
		refresh = func(ctx context.Context, locs []string) (catalog.InfoSchemaRefresh, error) {
			return cs.RefreshInformationSchema(ctx, locs)
		}
	}

	a := s.App

	go func() {
		defer release()

		ctx, cancel := context.WithTimeout(context.Background(), informationSchemaTimeout)
		defer cancel()

		loaded, err := refresh(ctx, locations)

		objc.Main(func() { // app-wide: the window that asked may have closed
			delete(jobs, key)

			if len(jobs) == 0 { // no other refresh of a's runs in it
				delete(infoSchemaJobs, a)
			}

			a.finishInfoSchema(job, loaded, err)
		})
	}()
}

// finishInfoSchema ends job: after a refresh that read the catalog, every
// open window forgets its cached metadata and its language server
// refetches what it cached; the windows that asked then show the outcome.
// Main thread.
func (a *App) finishInfoSchema(job *infoSchemaJob, loaded catalog.InfoSchemaRefresh, err error) {
	if err == nil {
		a.forgetMetadata("")
	}

	for _, w := range a.windows {
		asked := slices.Contains(job.asked, w)

		if err != nil {
			if asked {
				w.infoSchemaDone(app.InfoSchemaRefreshMessage(loaded, err), err)
			}

			continue
		}

		refetch := w.Editor.Bridge.RefreshCatalog

		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), refreshTimeout)
			defer cancel()

			_, berr := refetch(ctx)

			w.main(func() {
				if asked {
					w.infoSchemaDone(app.InfoSchemaRefreshMessage(loaded, berr), berr)

					return
				}

				if berr != nil {
					slog.Default().Warn("metadata refresh in another window", "err", berr)
				}

				w.refresh.done++
			})
		}()
	}
}

// infoSchemaDone records and shows the outcome of a refresh s asked for.
func (s *Shell) infoSchemaDone(msg string, err error) {
	s.refresh.done++
	s.refresh.last = msg

	if err != nil && !errors.Is(err, catalog.ErrInfoSchemaRefreshOffline) {
		pr := app.Explain(err)
		s.problem(app.Problem{Title: "Could not refresh metadata", Detail: pr.Detail, Hint: pr.Hint})

		return
	}

	s.status(msg)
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
