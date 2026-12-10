//go:build darwin

package webkit

import (
	"testing"
	"time"
)

// P1-13 (S6-3): BQUISchemeHandler must track stopped tasks so reentrant Close()
// or navigation cancellation inside Serve does not message a stopped
// WKURLSchemeTask (NSInternalInconsistencyException).
func TestServeTaskReentrantCloseMessagesStoppedTask(t *testing.T) {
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

// P1-12 (S6-1, webkit): Invalid UTF-8 in Response.ContentType must be sanitized
// rather than passing Nil to [NSMutableDictionary setObject:forKey:].
func TestServeTaskInvalidUTF8ContentType(t *testing.T) {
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
