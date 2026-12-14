//go:build darwin

package webkit

import (
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/objc"
)

// init locks the main goroutine to the process's main thread before
// TestMain runs: AppKit and the main run loop TestMain pumps belong to
// that thread, and by TestMain the runtime may have moved the goroutine
// to another. cmd/bqui locks in init for the same reason.
func init() { runtime.LockOSThread() }

func TestMain(m *testing.M) {
	// Every purego message of the tests runs the arm64 argument shape
	// check (objc.SetArgShapeCheck).
	objc.SetArgShapeCheck(true)

	if err := objc.Load(); err != nil {
		panic(err)
	}

	if !objc.IsMainThread() {
		fmt.Fprintln(os.Stderr, "TestMain is not on the main thread: objc.Main closures would never run")
		os.Exit(2)
	}

	done := make(chan int, 1)

	go func() {
		done <- m.Run()
	}()

	rl := objc.Msg(objc.Cls("NSRunLoop"), "mainRunLoop")

	mode, err := objc.Const(objc.Foundation, "NSDefaultRunLoopMode")
	if err != nil || mode == objc.Nil {
		mode = objc.String("kCFRunLoopDefaultMode")
	}

	for {
		select {
		case code := <-done:
			os.Exit(code)
		default:
			date := objc.Msg(objc.Cls("NSDate"), "dateWithTimeIntervalSinceNow:", 0.01)
			objc.Send[bool](rl, "runMode:beforeDate:", mode, date)
		}
	}
}

func onMain(t *testing.T, fn func()) {
	t.Helper()

	done := make(chan struct{})

	objc.Main(func() {
		defer close(done)

		fn()
	})
	<-done
}

func TestEphemeralDataStore(t *testing.T) {
	onMain(t, func() {
		eph, err := New(Options{Ephemeral: true})
		if err != nil {
			t.Fatalf("New(Ephemeral: true): %v", err)
		}

		if eph.Persistent() {
			t.Error("Ephemeral: true created a persistent WKWebsiteDataStore")
		}

		eph.Close()
		eph.Close() // idempotent
		eph.Eval("1+1")

		if eph.URL() != "" || eph.Persistent() || eph.ProcessID() != 0 {
			t.Errorf("closed WebView reported URL=%q Persistent=%v ProcessID=%d", eph.URL(), eph.Persistent(), eph.ProcessID())
		}

		pers, err := New(Options{Ephemeral: false})
		if err != nil {
			t.Fatalf("New(Ephemeral: false): %v", err)
		}
		defer pers.Close()

		if !pers.Persistent() {
			t.Error("control: Ephemeral: false did not create a persistent WKWebsiteDataStore")
		}
	})
}

// TestClosedViewHeldElsewhereKeepsNoGoState closes a view that something
// outside bqui still holds, as Writing Tools holds the last view that
// showed a selection (see Close), and checks that the Go state its
// callbacks capture is freed anyway. The control: the held view's scheme
// handler is still alive, so the view did outlive Close; it goes once the
// holder lets go.
func TestClosedViewHeldElsewhereKeepsNoGoState(t *testing.T) {
	var (
		gone            atomic.Bool
		held            objc.ID
		owners0, owners OwnerCounts
	)

	onMain(t, func() {
		owners0 = Owners()
		w := newCapturingView(t, &gone)
		held = objc.Retain(w.View)
		w.Close()
		owners = Owners()
	})

	if owners.Scheme != owners0.Scheme+1 {
		t.Fatalf("control: WebKit owners %+v after Close of a held view, %+v before it; want one live scheme handler", owners, owners0)
	}

	for deadline := time.Now().Add(5 * time.Second); !gone.Load() && time.Now().Before(deadline); {
		runtime.GC()
		time.Sleep(20 * time.Millisecond)
	}

	if !gone.Load() {
		t.Error("the Go state the callbacks capture outlives Close while the view is held")
	}

	onMain(t, func() { objc.Release(held) })

	for deadline := time.Now().Add(5 * time.Second); ; {
		onMain(t, func() { owners = Owners() })

		if owners == owners0 {
			break
		}

		if time.Now().After(deadline) {
			t.Fatalf("WebKit owners %+v after the holder let go, %+v before the view", owners, owners0)
		}

		time.Sleep(20 * time.Millisecond)
	}
}

// newCapturingView makes a view whose Serve, OnMessage and Navigate
// callbacks capture a 1 MiB block, and sets *gone once the block is freed.
func newCapturingView(t *testing.T, gone *atomic.Bool) *WebView {
	t.Helper()

	state := new([1 << 20]byte)
	runtime.AddCleanup(state, func(g *atomic.Bool) { g.Store(true) }, gone)

	w, err := New(Options{
		Scheme:      "bquitest",
		Serve:       func(_, _ string) Response { return Response{Body: state[:1]} },
		MessageName: "bquitest",
		OnMessage:   func(string) { state[0]++ },
		Navigate:    func(Navigation) bool { return state[0] == 0 },
		Ephemeral:   true,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	return w
}

func TestNavigateAllowlistBlocksDisallowedSchemesAndDownloads(t *testing.T) {
	const (
		scheme   = "bquitest"
		msgName  = "bquitest"
		startURL = "bquitest://editor/index.html"
		pageHTML = `<!doctype html><html><body>
<a id="dl" href="bquitest://editor/file.bin" download="file.bin">dl</a>
<script>window.webkit.messageHandlers.bquitest.postMessage("ready");</script>
</body></html>`
	)

	ready := make(chan string, 4)

	var (
		mu   sync.Mutex
		seen []Navigation
	)

	var w *WebView

	onMain(t, func() {
		var err error

		w, err = New(Options{
			Scheme: scheme,
			Serve: func(_, path string) Response {
				if path == "/index.html" {
					return Response{Status: 200, ContentType: "text/html; charset=utf-8", Body: []byte(pageHTML)}
				}

				return Response{Status: 200, ContentType: "application/octet-stream", Body: []byte("bin")}
			},
			MessageName: msgName,
			OnMessage: func(body string) {
				ready <- body
			},
			Ephemeral: true,
			Navigate: func(n Navigation) bool {
				mu.Lock()
				seen = append(seen, n)
				mu.Unlock()

				return !n.Download && strings.HasPrefix(n.URL, "bquitest://editor/")
			},
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		if w.Persistent() {
			t.Error("expected non-persistent data store")
		}

		w.Load(startURL)
	})

	defer onMain(t, func() {
		if w != nil {
			w.Close()
		}
	})

	select {
	case msg := <-ready:
		if msg != "ready" {
			t.Fatalf("OnMessage = %q, want %q", msg, "ready")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for custom-scheme page to post ready message")
	}

	waitForNav := func(desc string, pred func(Navigation) bool) {
		t.Helper()

		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			mu.Lock()
			found := slices.ContainsFunc(seen, pred)
			mu.Unlock()

			if found {
				return
			}

			time.Sleep(20 * time.Millisecond)
		}

		mu.Lock()
		defer mu.Unlock()
		t.Fatalf("timed out waiting for navigation %s; seen=%+v", desc, seen)
	}

	// Disallowed https:// scheme must be consulted and cancelled, leaving startURL loaded.
	onMain(t, func() { w.Load("https://example.invalid/blocked") })
	waitForNav("https://example.invalid/blocked", func(n Navigation) bool {
		return n.URL == "https://example.invalid/blocked"
	})

	// Disallowed file:// scheme must be consulted and cancelled.
	onMain(t, func() { w.Load("file:///etc/hosts") })
	waitForNav("file:///etc/hosts", func(n Navigation) bool {
		return strings.HasPrefix(n.URL, "file:///etc/hosts")
	})

	// Download link targeting the allowed prefix must be flagged Download=true and cancelled.
	onMain(t, func() { w.Eval(`document.getElementById('dl').click();`) })
	waitForNav("download link", func(n Navigation) bool {
		return n.URL == "bquitest://editor/file.bin" && n.Download
	})

	var curURL string
	onMain(t, func() { curURL = w.URL() })

	if curURL != startURL {
		t.Errorf("URL after blocked navigations = %q, want %q", curURL, startURL)
	}
}

// A Serve callback that closes the web view stops its own scheme task;
// the handler then sends that stopped task nothing (WebKit raises on it).
func TestServeSurvivesCloseDuringServe(t *testing.T) {
	served := make(chan struct{}, 1)

	var w *WebView
	onMain(t, func() {
		var err error
		w, err = New(Options{
			Scheme:    "bqui",
			Ephemeral: true,
			Serve: func(_, _ string) Response {
				// Reentrantly stops active scheme tasks via [w.View stopLoading]
				// -> webView:stopURLSchemeTask:.
				w.Close()
				select {
				case served <- struct{}{}:
				default:
				}
				return Response{
					Status:      200,
					ContentType: "text/html; charset=utf-8",
					Body:        []byte("<p>hi</p>"),
				}
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		w.Load("bqui://app/index.html")
	})

	select {
	case <-served:
	case <-time.After(3 * time.Second):
		onMain(t, func() { w.Close() })
		t.Fatal("timed out waiting for bqui:// Serve callback")
	}
}

// A response whose content type holds invalid UTF-8 is still served:
// the header is sanitized instead of passed on as nil.
func TestServeInvalidUTF8ContentType(t *testing.T) {
	done := make(chan struct{}, 1)

	var w *WebView
	onMain(t, func() {
		var err error
		w, err = New(Options{
			Scheme:      "bqui",
			Ephemeral:   true,
			MessageName: "ready",
			OnMessage: func(string) {
				select {
				case done <- struct{}{}:
				default:
				}
			},
			Serve: func(_, _ string) Response {
				return Response{
					Status:      200,
					ContentType: "text/html; charset=utf-8\xff",
					Body:        []byte("<script>window.webkit.messageHandlers.ready.postMessage('ok')</script>"),
				}
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		w.Load("bqui://app/bad-ct.html")
	})
	defer onMain(t, func() { w.Close() })

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for response with non-UTF8 ContentType")
	}
}
