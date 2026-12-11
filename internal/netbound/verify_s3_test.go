package netbound

import (
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type hookConn struct {
	net.Conn
	onClose func()
}

func (h *hookConn) Close() error {
	if h.onClose != nil {
		h.onClose()
	}
	return h.Conn.Close()
}

func TestRepro_ConcurrentConnectWriteAndCloseLeaksTimer(t *testing.T) {
	// Run several iterations racing Write("CONNECT ...") against Close().
	var firedAfterClose atomic.Int32

	for range 200 {
		c1, c2 := net.Pipe()
		var closed atomic.Bool
		var closeCalls atomic.Int32
		hc := &hookConn{
			Conn: c1,
			onClose: func() {
				if closed.Load() {
					firedAfterClose.Add(1)
				}
				closeCalls.Add(1)
			},
		}
		g := &guard{Conn: hc, addr: "proxy:8080", limit: 25 * time.Millisecond}

		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, _ = g.Write([]byte("CONNECT bigquery.googleapis.com:443 HTTP/1.1\r\n\r\n"))
		}()
		go func() {
			defer wg.Done()
			_ = g.Close()
			closed.Store(true)
		}()
		_ = c2.Close()
		wg.Wait()
	}

	time.Sleep(60 * time.Millisecond)
	if n := firedAfterClose.Load(); n > 0 {
		t.Errorf("guard timer fired %d times AFTER Close() returned (leaked active time.Timer on closed connection)", n)
	}
}
