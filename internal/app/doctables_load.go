package app

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/paulourio/bqlang/lsp"

	"github.com/paulourio/bqui/internal/editor"
)

// Document tables loading defaults and bounds.
const (
	docTablesDebounce = 250 * time.Millisecond
	docTablesTimeout  = 5 * time.Second
	// maxDocTableURIs bounds the remembered document URIs, like the
	// bridge's diagnostics memory (editor.maxDiagDocs); the oldest goes.
	maxDocTableURIs = 32
)

// DocTablesFetch asks bqpls for an open document's tables and finds its
// temp tables. It runs off the main thread.
type DocTablesFetch func(ctx context.Context, uri string) (DocTablesReply, error)

// DocTablesReply is what DocTablesFetch learns about a document.
type DocTablesReply struct {
	Tables lsp.DocumentTablesResult
	Temps  DocTemps
}

// DocTablesLoaderOptions tunes a DocTablesLoader; zero values pick the
// defaults.
type DocTablesLoaderOptions struct {
	Debounce time.Duration // after the latest trigger (250 ms)
	Timeout  time.Duration // per request (5 s)
	// After runs fn once after d, off the UI thread, and returns a stop
	// function (time.AfterFunc; tests inject a fake clock).
	After func(d time.Duration, fn func()) (stop func())
}

// DocTablesLoader fetches the tables of the document the editor shows,
// after bqpls analysed it.
//
// The trigger is bqpls' publishDiagnostics: it publishes for a document
// after didOpen, after every didChange and, for every open document, after
// a catalog fetch completes, so Analyzed(uri) runs exactly when a new
// answer may exist. If bqpls ever stopped pushing diagnostics, the groups
// would stay at "Analyzing…" until Refresh. bqui never computes the URI:
// it takes the one the diagnostics carry for the current path.
//
// Requests are debounced (one trailing timer), one is in flight at a time
// (a trigger meanwhile asks for one more afterwards), and opening another
// document cancels the request and drops its late reply. Every method runs
// on the UI thread; fetches run on goroutines and land through post.
// changed runs (on the UI thread) when Status, Result or Err change.
//
// The owner calls Close when its window goes away.
type DocTablesLoader struct {
	fetch   DocTablesFetch
	post    func(func())
	changed func()
	opts    DocTablesLoaderOptions

	hasDoc bool
	path   string
	uri    string // the current document's URI, once known
	uris   []string

	gen      uint64
	cancel   context.CancelFunc
	stop     func()
	inFlight bool
	again    bool
	visible  bool
	stale    bool
	closed   bool

	status DocTablesStatus
	result DocTablesReply
	err    error
}

// NewDocTablesLoader returns an idle loader (status DocTablesNone).
func NewDocTablesLoader(fetch DocTablesFetch, post func(func()), changed func(), opts DocTablesLoaderOptions) *DocTablesLoader {
	if opts.Debounce <= 0 {
		opts.Debounce = docTablesDebounce
	}

	if opts.Timeout <= 0 {
		opts.Timeout = docTablesTimeout
	}

	if opts.After == nil {
		opts.After = func(d time.Duration, fn func()) func() {
			t := time.AfterFunc(d, fn)

			return func() { t.Stop() }
		}
	}

	return &DocTablesLoader{fetch: fetch, post: post, changed: changed, opts: opts, visible: true}
}

// SetVisible tells the loader whether any view showing the document's
// tables (such as Workbooks table groups or a Lineage view) is visible.
// While hidden, triggers record that the tables are stale instead of
// running bqpls RPCs; becoming visible triggers one refresh if stale.
func (l *DocTablesLoader) SetVisible(visible bool) {
	if l.closed || l.visible == visible {
		return
	}

	l.visible = visible

	if !visible {
		if l.stop != nil {
			l.stop()
			l.stop = nil
			l.stale = true
		}

		return
	}

	if l.stale && l.uri != "" {
		l.stale = false
		l.trigger()
	}
}

// SetDocument follows the editor to the document at path ("" for the
// page's default model). The same path again does nothing: the page keeps
// an identical model and sends no new didOpen. A new path drops the old
// tables and waits for its first analysis, or fetches straight away when
// the page reused a model whose URI the loader saw.
func (l *DocTablesLoader) SetDocument(path string) {
	if l.closed || l.hasDoc && path == l.path {
		return
	}

	l.reset()
	l.hasDoc, l.path, l.status = true, path, DocTablesWaiting

	if path != "" {
		if i := slices.IndexFunc(l.uris, func(u string) bool { return editor.SamePath(u, path) }); i >= 0 {
			l.uri = l.uris[i]
			l.trigger()
		}
	}

	l.changed()
}

// reset cancels the timer and the request; their results are dropped.
func (l *DocTablesLoader) reset() {
	l.gen++

	if l.stop != nil {
		l.stop()
		l.stop = nil
	}

	if l.cancel != nil {
		l.cancel()
		l.cancel = nil
	}

	l.inFlight, l.again, l.stale, l.uri = false, false, false, ""
	l.result, l.err = DocTablesReply{}, nil
}

// Analyzed hears that bqpls published diagnostics for uri, so its
// analysis of that document is current. Other documents only teach the
// loader their URI.
func (l *DocTablesLoader) Analyzed(uri string) {
	if l.closed {
		return
	}

	if _, ok := editor.URIPath(uri); !ok {
		return
	}

	l.remember(uri)

	if !l.hasDoc || l.path != "" && !editor.SamePath(uri, l.path) {
		return
	}

	l.uri = uri
	l.trigger()
}

// remember keeps uri as the most recent of at most maxDocTableURIs.
func (l *DocTablesLoader) remember(uri string) {
	l.uris = slices.DeleteFunc(l.uris, func(u string) bool { return u == uri })
	l.uris = append(l.uris, uri)

	if len(l.uris) > maxDocTableURIs {
		l.uris = slices.Delete(l.uris, 0, len(l.uris)-maxDocTableURIs)
	}
}

// Refresh fetches the current document's tables again (after a billing
// project or default dataset change, or from the menu).
func (l *DocTablesLoader) Refresh() {
	if !l.closed && l.uri != "" {
		l.trigger()
	}
}

// trigger schedules a fetch Debounce from now, or one more after the
// request in flight. While hidden it only marks the loader stale.
func (l *DocTablesLoader) trigger() {
	if !l.visible {
		l.stale = true

		return
	}

	if l.inFlight {
		l.again = true

		return
	}

	if l.stop != nil {
		l.stop()
	}

	gen := l.gen
	l.stop = l.opts.After(l.opts.Debounce, func() {
		l.post(func() {
			if !l.closed && gen == l.gen && !l.inFlight {
				l.stop = nil
				if !l.visible {
					l.stale = true

					return
				}

				l.start()
			}
		})
	})
}

func (l *DocTablesLoader) start() {
	ctx, cancel := context.WithTimeout(context.Background(), l.opts.Timeout)
	gen, uri := l.gen, l.uri
	l.inFlight, l.cancel = true, cancel

	go func() {
		res, err := l.fetch(ctx, uri)
		cancel()

		if errors.Is(ctx.Err(), context.DeadlineExceeded) && err != nil {
			err = errDocTablesTimeout
		}

		l.post(func() { l.done(gen, res, err) })
	}()
}

var errDocTablesTimeout = errors.New("bqpls did not list the tables in time")

func (l *DocTablesLoader) done(gen uint64, res DocTablesReply, err error) {
	if l.closed || gen != l.gen {
		return
	}

	l.inFlight, l.cancel = false, nil

	switch {
	case err == nil:
		l.status, l.result, l.err = DocTablesReady, res, nil
	case errors.Is(err, editor.ErrNotOpen):
		// A race with the page's didOpen: its diagnostics retry.
	case errors.Is(err, editor.ErrClosed):
		return
	default:
		l.status, l.result, l.err = DocTablesFailed, DocTablesReply{}, err
	}

	l.changed()

	if l.again {
		l.again = false
		l.trigger()
	}
}

// Close stops the timer and the request; nothing runs afterwards.
func (l *DocTablesLoader) Close() {
	l.reset()
	l.closed = true
}

// Status reports where the current document's tables stand.
func (l *DocTablesLoader) Status() DocTablesStatus { return l.status }

// Result is the last reply for the current document (Status Ready).
func (l *DocTablesLoader) Result() DocTablesReply { return l.result }

// Err is the failure behind Status Failed.
func (l *DocTablesLoader) Err() error { return l.err }
