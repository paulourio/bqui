//go:build darwin

// Package webkit binds the small slice of WebKit bqui needs to host the
// Monaco editor: a WKWebView, a Go-implemented custom URL scheme handler,
// a script message handler (page → Go), and JavaScript evaluation (Go → page).
package webkit

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/ebitengine/purego"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

const frameworkPath = "/System/Library/Frameworks/WebKit.framework/WebKit"

var (
	loadOnce sync.Once
	errLoad  error
)

// Load dlopens WebKit. It is idempotent and called by New.
func Load() error {
	loadOnce.Do(func() {
		if _, err := purego.Dlopen(frameworkPath, purego.RTLD_NOW|purego.RTLD_GLOBAL); err != nil {
			errLoad = fmt.Errorf("webkit: dlopen: %w", err)
		}
	})

	return errLoad
}

// Response is what a scheme handler returns for one request.
type Response struct {
	Status      int
	ContentType string
	Body        []byte
}

// Options configures a WebView.
type Options struct {
	// Scheme is the custom URL scheme served by Serve (e.g. "bqui").
	Scheme string
	// Serve answers every request for Scheme. It runs on the main thread.
	Serve func(host, path string) Response
	// MessageName is the window.webkit.messageHandlers.<name> channel.
	MessageName string
	// OnMessage receives string bodies posted by the page (main thread).
	OnMessage func(body string)
	// OnDropped, if set, hears of a message dropped over MaxMessageUnits
	// (its length in UTF-16 units), so the page's owner can ask again for
	// what it missed (main thread).
	OnDropped func(units uint64)
	// Inspectable enables the Safari Web Inspector (debug builds).
	Inspectable bool
	// Ephemeral gives the view a non-persistent website data store, so
	// nothing it loads (cookies, caches, storage) reaches the disk.
	Ephemeral bool
	// Navigate, if set, decides every navigation of the view: it is
	// allowed only when Navigate returns true (main thread). Without it
	// WebKit allows every navigation.
	Navigate func(Navigation) bool
}

// Navigation is one navigation a page or the user asks for.
type Navigation struct {
	URL string
	// LinkActivated is true for a click on a link.
	LinkActivated bool
	// Download is true when the navigation would download the target.
	Download bool
}

// WebView is a configured WKWebView.
type WebView struct {
	// View is the WKWebView, owned (+1) by the WebView from New until
	// Close releases it (the appkit package doc states the rule).
	View objc.ID
	opts Options
	// nav is the navigation delegate, which the view holds weakly.
	nav         objc.ID
	activeTasks map[objc.ID]uint64
	nextTaskGen uint64
	closed      bool
}

var (
	schemeOwners  objc.Registry[*WebView]
	messageOwners objc.Registry[*WebView]

	schemeHandlerClass = objc.LazyClass("BQUISchemeHandler", "NSObject",
		[]string{"WKURLSchemeHandler"}, func() []objc.Method {
			return []objc.Method{
				{Sel: "webView:startURLSchemeTask:", Fn: func(self objc.ID, _ objc.SEL, _, task objc.ID) {
					if w, ok := schemeOwners.Get(self); ok {
						objc.WithPool(func() { w.serveTask(task) })
					}
				}},
				{Sel: "webView:stopURLSchemeTask:", Fn: func(self objc.ID, _ objc.SEL, _, task objc.ID) {
					if w, ok := schemeOwners.Get(self); ok {
						delete(w.activeTasks, task)
					}
				}},
			}
		})

	messageHandlerClass = objc.LazyClass("BQUIScriptMessageHandler", "NSObject",
		[]string{"WKScriptMessageHandler"}, func() []objc.Method {
			return []objc.Method{
				{Sel: "userContentController:didReceiveScriptMessage:", Fn: func(self objc.ID, _ objc.SEL, _, msg objc.ID) {
					w, ok := messageOwners.Get(self)
					if !ok || w.opts.OnMessage == nil {
						return
					}

					objc.WithPool(func() { w.deliver(objc.Msg(msg, "body")) })
				}},
			}
		})
)

// MaxMessageUnits caps the UTF-16 length of a message body a page posts;
// a longer one is dropped with a warning before it is copied out of the
// NSString. It is four times the query file limit (store.MaxQueryBytes,
// 16 MiB): the editor's largest message syncs a whole document as an LSP
// message, JSON-encoded inside the page's JSON envelope, and that double
// escaping at most quadruples printable text.
const MaxMessageUnits = 64 << 20

// messageLimit is MaxMessageUnits (tests lower it); messageWarnOut takes
// the drop warnings.
var (
	messageLimit   uint64    = MaxMessageUnits
	messageWarnOut io.Writer = os.Stderr
)

// deliver hands body, a message the page posted, to OnMessage when it is
// a string within messageLimit. Main thread, inside a pool.
func (w *WebView) deliver(body objc.ID) {
	if body == objc.Nil || !objc.Send[bool](body, "isKindOfClass:", objc.Cls("NSString")) {
		return
	}

	if n := objc.Send[uint64](body, "length"); n > messageLimit {
		_, _ = fmt.Fprintf(messageWarnOut, "bqui: webkit: dropped a %d-unit message from %q over the %d-unit cap (MaxMessageUnits)\n",
			n, w.opts.MessageName, messageLimit)

		if w.opts.OnDropped != nil {
			w.opts.OnDropped(n)
		}

		return
	}

	w.opts.OnMessage(objc.GoString(body))
}

// OwnerCounts is how many web views own a live scheme handler, message
// handler and navigation delegate.
type OwnerCounts struct{ Scheme, Message, Navigation int }

// Owners counts the live Go-backed WebKit handlers (leak checks).
func Owners() OwnerCounts {
	return OwnerCounts{Scheme: schemeOwners.Len(), Message: messageOwners.Len(), Navigation: navOwners.Len()}
}

// New creates a WKWebView with the custom scheme and message channel wired.
func New(opts Options) (*WebView, error) {
	if err := Load(); err != nil {
		return nil, err
	}

	w := &WebView{opts: opts}
	cfg := objc.New("WKWebViewConfiguration")

	if opts.Scheme != "" && opts.Serve != nil {
		sh := objc.Msg(objc.Msg(schemeHandlerClass(), "alloc"), "init")
		schemeOwners.Bind(sh, w)
		objc.Msg(cfg, "setURLSchemeHandler:forURLScheme:", sh, nsString(opts.Scheme))
		objc.Release(sh) // the configuration keeps it
	}

	if opts.MessageName != "" {
		mh := objc.Msg(objc.Msg(messageHandlerClass(), "alloc"), "init")
		messageOwners.Bind(mh, w)
		objc.Msg(objc.Msg(cfg, "userContentController"), "addScriptMessageHandler:name:", mh, nsString(opts.MessageName))
		objc.Release(mh) // the content controller keeps it
	}

	if opts.Ephemeral {
		objc.Msg(cfg, "setWebsiteDataStore:", objc.Msg(objc.Cls("WKWebsiteDataStore"), "nonPersistentDataStore"))
	}

	w.View = objc.Msg(objc.Msg(objc.Cls("WKWebView"), "alloc"), "initWithFrame:configuration:", appkit.MakeRect(0, 0, 100, 100), cfg)
	objc.Release(cfg)

	if opts.Navigate != nil {
		w.nav = objc.Msg(objc.Msg(navigationDelegateClass(), "alloc"), "init")
		navOwners.Bind(w.nav, w)
		objc.Msg(w.View, "setNavigationDelegate:", w.nav)
	}

	// Avoid a white flash before the page paints (supported KVC key on macOS).
	objc.Msg(w.View, "setValue:forKey:", objc.Msg(objc.Cls("NSNumber"), "numberWithBool:", false), objc.String("drawsBackground"))

	if opts.Inspectable && objc.RespondsTo(w.View, "setInspectable:") {
		objc.Msg(w.View, "setInspectable:", true)
	}

	return w, nil
}

// Load navigates to url (e.g. "bqui://editor/index.html").
func (w *WebView) Load(url string) {
	u := objc.Msg(objc.Cls("NSURL"), "URLWithString:", nsString(url))
	if u == objc.Nil {
		return
	}

	objc.Msg(w.View, "loadRequest:", objc.Msg(objc.Cls("NSURLRequest"), "requestWithURL:", u))
}

// ProcessID is the pid of the WebKit process that renders the page, or 0
// before WebKit has started one, after Close, or on a WebKit without the
// call. Main thread only.
func (w *WebView) ProcessID() int {
	if w == nil || w.View == objc.Nil || !objc.RespondsTo(w.View, "_webProcessIdentifier") {
		return 0
	}

	return int(objc.Send[int32](w.View, "_webProcessIdentifier"))
}

// Eval runs JavaScript in the page and ignores the result; after Close it
// does nothing. Main thread only.
func (w *WebView) Eval(js string) {
	if w.View == objc.Nil {
		return
	}

	objc.Msg(w.View, "evaluateJavaScript:completionHandler:", nsString(js), objc.Nil)
}

// Close detaches the page from Go: it stops loading, takes the view out of
// its superview, removes the message handler, drops the reference New
// keeps and the Options callbacks, and makes Eval a no-op. The view then
// goes with its WebKit process once nothing else holds it.
//
// Something else may hold it for a while: on macOS 27 with Apple
// Intelligence, Writing Tools keeps the last view that showed a selection
// until a selection elsewhere replaces it. Close makes that selection when
// the view is still alive shortly after (releaseHeldAfterClose). Until the
// view goes, its scheme handler keeps w in schemeOwners, so the callbacks,
// and whatever they capture (an editor pane and its window's state), are
// dropped here rather than with the view. Main thread only; safe to call
// more than once.
func (w *WebView) Close() {
	if w.View == objc.Nil {
		return
	}

	w.closed = true
	clear(w.activeTasks)

	// A view still in a window (the Settings window's TOML page) is
	// retained by its superview until it is taken out.
	objc.Msg(w.View, "stopLoading")
	objc.Msg(w.View, "removeFromSuperview")

	if w.opts.MessageName != "" {
		ucc := objc.Msg(objc.Msg(w.View, "configuration"), "userContentController")
		objc.Msg(ucc, "removeScriptMessageHandlerForName:", nsString(w.opts.MessageName))
	}

	objc.Msg(w.View, "setNavigationDelegate:", objc.Nil)

	gone := new(atomic.Bool)
	objc.Tie(w.View, func() { gone.Store(true) })
	objc.Release(w.View)
	w.View = objc.Nil
	releaseHeldAfterClose(gone)

	if w.nav != objc.Nil {
		objc.Release(w.nav)
		w.nav = objc.Nil
	}

	w.opts = Options{}
}

// URL is the address of the page the view shows, "" for none (tests).
func (w *WebView) URL() string {
	if w.View == objc.Nil {
		return ""
	}

	u := objc.Msg(w.View, "URL")
	if u == objc.Nil {
		return ""
	}

	return objc.GoString(objc.Msg(u, "absoluteString"))
}

// Persistent reports whether the view's website data store keeps data on
// disk (tests).
func (w *WebView) Persistent() bool {
	if w.View == objc.Nil {
		return false
	}

	store := objc.Msg(objc.Msg(w.View, "configuration"), "websiteDataStore")

	return objc.Send[bool](store, "isPersistent")
}

func (w *WebView) taskActive(task objc.ID, gen uint64) bool {
	return !w.closed && w.activeTasks[task] == gen
}

func (w *WebView) serveTask(task objc.ID) {
	if w.closed || task == objc.Nil {
		return
	}

	if w.activeTasks == nil {
		w.activeTasks = make(map[objc.ID]uint64)
	}

	w.nextTaskGen++
	gen := w.nextTaskGen
	w.activeTasks[task] = gen

	defer func() {
		if w.activeTasks[task] == gen {
			delete(w.activeTasks, task)
		}
	}()

	url := objc.Msg(objc.Msg(task, "request"), "URL")
	host := objc.GoString(objc.Msg(url, "host"))
	path := objc.GoString(objc.Msg(url, "path"))

	// A closed view (Close dropped Serve) gets an empty 404.
	res := Response{Status: http.StatusNotFound}
	if w.opts.Serve != nil {
		res = w.opts.Serve(host, path)
	}

	if !w.taskActive(task, gen) {
		return
	}

	if res.Status == 0 {
		res.Status = http.StatusOK
	}

	headers := objc.Msg(objc.Cls("NSMutableDictionary"), "dictionary")
	set := func(k, v string) { objc.Msg(headers, "setObject:forKey:", nsString(v), nsString(k)) }

	if res.ContentType != "" {
		set("Content-Type", res.ContentType)
	}

	set("Content-Length", strconv.Itoa(len(res.Body)))
	set("Cache-Control", "no-cache")

	resp := objc.Msg(objc.Msg(objc.Cls("NSHTTPURLResponse"), "alloc"),
		"initWithURL:statusCode:HTTPVersion:headerFields:", url, int64(res.Status), objc.String("HTTP/1.1"), headers)
	defer objc.Release(resp)

	objc.Msg(task, "didReceiveResponse:", resp)

	if !w.taskActive(task, gen) {
		return
	}

	if len(res.Body) > 0 {
		data := objc.Msg(objc.Cls("NSData"), "dataWithBytes:length:", unsafe.Pointer(&res.Body[0]), uint64(len(res.Body)))
		objc.Msg(task, "didReceiveData:", data)

		if !w.taskActive(task, gen) {
			return
		}
	}

	objc.Msg(task, "didFinish")
}

func nsString(s string) objc.ID {
	if id := objc.String(s); id != objc.Nil {
		return id
	}

	return objc.String(strings.ToValidUTF8(s, "\uFFFD"))
}
