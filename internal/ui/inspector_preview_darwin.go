//go:build darwin

package ui

import (
	"context"

	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
)

// previewPrompt is the Preview tab's prompt for a view: what a view is,
// what its preview runs and costs, a dry-run estimate of its scan, and
// the button that runs it.
type previewPrompt struct {
	stack, title, body, estimate, button objc.ID

	cancel context.CancelFunc // the dry run in flight, if any
	// asked counts dry-run requests: each start and stop bumps it, and an
	// answer is shown only if no newer request or stop came since. Not the
	// inspector's generation: showing the same view again bumps that but
	// keeps the preview and its dry run.
	asked uint64
}

// Prompt geometry, in points.
const (
	previewPromptSpacing = 8.0
	previewButtonGap     = 16.0 // above the button
	nsImageLeading       = 7    // NSImageLeading
	nsFontWeightBold     = 0.4  // NSFontWeightBold
)

// newPreviewPrompt builds the prompt; run is the button's action.
func newPreviewPrompt(run func()) *previewPrompt {
	pp := &previewPrompt{}

	pp.title = appkit.WrappingLabel("", 0)
	size := objc.Send[float64](objc.Msg(pp.title, "font"), "pointSize")
	objc.Msg(pp.title, "setFont:", appkit.SystemFont(size, nsFontWeightBold, false))

	pp.body = secondaryCentered()
	pp.estimate = secondaryCentered()

	objc.Msg(pp.title, "setAlignment:", appkit.TextAlignmentCenter)

	pp.button = appkit.Button("Run Preview Query", run)
	objc.Msg(pp.button, "setImage:", appkit.SymbolImage("play.fill", "Run"))
	objc.Msg(pp.button, "setImagePosition:", int64(nsImageLeading))
	objc.Msg(pp.button, "setBezelColor:", appkit.SystemColor("controlAccentColor"))

	pp.stack = objc.Msg(objc.Cls("NSStackView"), "stackViewWithViews:", objc.Array(pp.title, pp.body, pp.estimate, pp.button))
	objc.Msg(pp.stack, "setOrientation:", int64(1)) // vertical
	objc.Msg(pp.stack, "setAlignment:", int64(9))   // NSLayoutAttributeCenterX
	objc.Msg(pp.stack, "setSpacing:", previewPromptSpacing)
	objc.Msg(pp.stack, "setCustomSpacing:afterView:", previewButtonGap, pp.estimate)

	for _, l := range []objc.ID{pp.title, pp.body, pp.estimate} {
		appkit.UseAutoLayout(l)
		appkit.Activate(appkit.Equal(appkit.Anchor(l, "widthAnchor"), appkit.Anchor(pp.stack, "widthAnchor"), 0))
	}

	return pp
}

// secondaryCentered is a wrapping, centered label in the secondary color.
func secondaryCentered() objc.ID {
	l := appkit.WrappingLabel("", 0)
	objc.Msg(l, "setTextColor:", appkit.SystemColor("secondaryLabelColor"))
	objc.Msg(l, "setAlignment:", appkit.TextAlignmentCenter)

	return l
}

// set shows the prompt's text.
func (pp *previewPrompt) set(v app.ViewPrompt) {
	appkit.SetString(pp.title, v.Title)
	appkit.SetString(pp.body, v.Body)
}

// stopEstimate cancels the dry run in flight; its answer is dropped.
func (pp *previewPrompt) stopEstimate() {
	pp.asked++

	if pp.cancel != nil {
		pp.cancel()
		pp.cancel = nil
	}
}

// startEstimate dry-runs the current view's preview off the main thread
// (one at a time: it cancels the previous one) and shows the answer if
// it is still the latest request and the inspector still offers that
// view's preview.
func (p *InspectorPane) startEstimate() {
	pp := p.prompt
	pp.stopEstimate()

	rn := p.runner()
	if rn == nil || p.host.app == nil {
		appkit.SetString(pp.estimate, "")

		return
	}

	// The preview's request: its byte limit for the warning, and what a
	// partitions lookup for a partition filter runs under. Without it, the
	// preview would not run either (LoadViewPreview): the line says why,
	// and no estimate runs under a request without the byte limit.
	req, err := p.host.app.previewRequest(p.table.Location)
	if err != nil {
		appkit.SetString(pp.estimate, configEstimateText(err))

		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	pp.cancel = cancel
	appkit.SetString(pp.estimate, app.EstimatingText)

	asked, id, ref := pp.asked, p.previewFor, p.current.ObjectRef()

	// show sets the estimate line unless a newer request, a stop or
	// another object came since (a late answer).
	show := func(text string) {
		p.post(func() {
			if asked == pp.asked && id == p.previewFor {
				appkit.SetString(pp.estimate, text)
			}
		})
	}

	go func() {
		plan, err := rn.EstimatePreview(ctx, ref, req, show)
		show(app.EstimateText(plan, req.MaxBytesBilled, err))
	}()
}

// configEstimateText is the estimate line for a preview whose request the
// bqlang settings make fail: the title the run path shows for it
// (configProblem), and why.
func configEstimateText(err error) string {
	return configProblemTitle + ": " + err.Error()
}

// catalogStore is the catalog store this window's editor shares (nil:
// no editor yet, or its server made its own). Safe off the main thread:
// the editor and its bridge are set once, at the window's start.
func (s *Shell) catalogStore() *catalog.Store {
	if s.Editor == nil || s.Editor.Bridge == nil {
		return nil
	}

	return s.Editor.Bridge.SharedStore()
}

// previewRequest is the request a view preview sends: billed to the
// billing project, in the view's location, under the user's byte limits
// (Settings' maximum bytes billed and the configuration's
// max_bytes_billed, the strictest) and with the configuration's job
// labels. The configuration is the one bqui reads with no query open
// (ConfigFor("", true), as applyUserSettings does): the user file, plus
// a .bqlang/config.toml found from the folder bqui started in. A
// preview opened from the explorer is not the open query's, so the open
// query's folder configuration does not apply. Settings' default
// dataset is left out: the preview names the view in full, and a
// dataset elsewhere could clash with the view's location.
func (a *App) previewRequest(location string) (bq.QueryRequest, error) {
	req := bq.QueryRequest{Project: a.BillingProject(), Location: location}
	app.ApplyPreferences(a.settings.Prefs, &req)
	req.DefaultDataset = nil

	cfg, err := a.opts.Config.ConfigFor("", true)
	if err != nil {
		return req, err
	}

	return req, app.ApplyConfig(cfg, &req, app.ConfigScope{}) // no workbook: run-by only
}

// ViewPromptTexts returns the prompt's title, body, estimate and button
// title (smoke checks).
func (p *InspectorPane) ViewPromptTexts() (title, body, estimate, button string) {
	pp := p.prompt

	return appkit.StringValue(pp.title), appkit.StringValue(pp.body), appkit.StringValue(pp.estimate),
		objc.GoString(objc.Msg(pp.button, "title"))
}

// ViewPromptButton returns the prompt's Run Preview Query button (smoke
// checks).
func (p *InspectorPane) ViewPromptButton() objc.ID { return p.prompt.button }
