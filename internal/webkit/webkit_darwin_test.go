//go:build darwin

package webkit

import (
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/objc"
)

func TestMain(m *testing.M) {
	runtime.LockOSThread()

	if err := objc.Load(); err != nil {
		panic(err)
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
