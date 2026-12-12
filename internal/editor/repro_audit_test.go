package editor

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/paulourio/bqlang/bqconfig"
	"github.com/paulourio/bqlang/catalog"
)

func TestReproBridgeCloseDeadlockOnServerExit(t *testing.T) {
	b, err := New(Options{
		Eval:     func(string) {},
		Schedule: func(fn func()) bool { fn(); return true },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// 1. Page sends an LSP "exit" notification (or bqls exits/crashes for any reason).
	b.Receive(`{"t":"lsp","m":{"jsonrpc":"2.0","method":"exit"}}`)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		st, _ := b.Health()
		if st == ServerCrashed {
			break
		}

		time.Sleep(5 * time.Millisecond)
	}

	// 2. One more message is queued before Close() is called.
	b.Receive(`{"t":"lsp","m":{"jsonrpc":"2.0","method":"$/cancelRequest","params":{"id":1}}}`)
	time.Sleep(20 * time.Millisecond)

	// 3. Bridge.Close() must not deadlock.
	closed := make(chan error, 1)

	go func() {
		closed <- b.Close()
	}()

	select {
	case err := <-closed:
		t.Logf("Close returned cleanly: %v", err)
	case <-time.After(1500 * time.Millisecond):
		_ = b.toServer.Close()
		<-closed
		t.Fatalf("DEADLOCK REPRODUCED: Bridge.Close() hung >1.5s waiting on <-b.sendDone while writeLoop blocked on b.toServer.Write after srv.Serve exited")
	}
}

func TestReproSharedStoresFastPathDesync(t *testing.T) {
	ss := NewSharedStores(nil)
	optsA := bqconfig.DefaultLSPOptions()
	optsA.DefaultProject = "proj-fast-a"
	optsB := bqconfig.DefaultLSPOptions()
	optsB.DefaultProject = "proj-fast-b"

	// Hold both stores open (simulating two editor windows with different default projects).
	stA, relA, err := ss.acquire(optsA)
	if err != nil {
		t.Fatal(err)
	}
	defer relA()

	stB, relB, err := ss.acquire(optsB)
	if err != nil {
		t.Fatal(err)
	}
	defer relB()

	_ = stA
	_ = stB

	ss.SetIndexConfig(catalog.IndexConfig{Enabled: false})

	for trial := range 2000 {
		var wg sync.WaitGroup

		wg.Add(2)

		go func() {
			defer wg.Done()

			_ = ss.Prime(optsA)
		}()

		go func() {
			defer wg.Done()

			_ = ss.Prime(optsB)
		}()

		wg.Wait()

		cur := ss.Current()

		ss.mu.Lock()
		watched := ss.watched
		ss.mu.Unlock()

		if watched != cur {
			t.Fatalf("RACE REPRODUCED on trial %d: ss.Current()=%p != ss.watched=%p (index status subscriber attached to non-current store!)", trial, cur, watched)
		}
	}
}

func TestReproLayoutNonASCIIAnchor(t *testing.T) {
	cases := []struct {
		name string
		sql  string
	}{
		{"ascii_expr", "SELECT ('abcd' +\n"},
		{"accent_expr", "SELECT ('café' +\n"},
		{"cjk_expr", "SELECT ('日本語' +\n"},
		{"emoji_expr", "SELECT ('😀😀😀😀' +\n"},
		{"emoji_comment_select", "/* 😀😀😀😀 */ SELECT a,\n"},
	}
	for _, tc := range cases {
		var m TextMirror

		_, err := m.Receive([]byte(fmt.Sprintf(`{"doc":"d","sync":{"epoch":1,"version":1,"text":%q}}`, tc.sql)))
		if err != nil {
			t.Fatalf("%s Receive: %v", tc.name, err)
		}

		w, why := m.LayoutWindow("d", 1, 1, m.len16)
		if why != "" {
			t.Fatalf("%s LayoutWindow: %s", tc.name, why)
		}

		rep := Layout(w, LayoutEnter, nil)
		t.Logf("%s: bytes=%d len16=%d -> OK=%v Column=%d Stops=%v", tc.name, len(tc.sql), m.len16, rep.OK, rep.Column, rep.Stops)
	}
}
