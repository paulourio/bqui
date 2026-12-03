package bq

import (
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/paulourio/bqui/internal/netbound"
)

// MaxResponseBytes bounds every BigQuery REST response body: result and
// tabledata pages, jobs.query answers with their inline rows, polls, and
// the metadata calls of the generated client. BigQuery caps a row at
// 100 MB, and the app asks for pages of at most 10k rows, so a larger
// body means a result REST cannot page sensibly; it is refused, never
// cut. (Error bodies are cut at maxErrorBodyBytes instead.)
const MaxResponseBytes = 128 << 20

// ErrResponseTooLarge is returned when a body passes MaxResponseBytes.
// Its text has no "bq:" prefix: each call site adds its own context once.
var ErrResponseTooLarge = errors.New("response too large")

// tooLarge is the error at the bound, naming it and the way out.
func tooLarge(limit int64) error {
	return fmt.Errorf("%w (over %d MiB): read results this large with Export or the Storage Read API",
		ErrResponseTooLarge, limit>>20)
}

// boundedTransport bounds the body of every response: MaxResponseBytes
// for a success (boundedReader), and maxErrorBodyBytes for an error,
// whose longer body is cut (it then fails to parse as JSON and is kept as
// googleapi.Error.Body). The generated service and the raw requests share
// one client with this transport.
//
// It also marks each request netbound.Owned, so a dial started for a
// request that ends (its timeout, or a cancel) while the TCP connect or
// a proxy's CONNECT is still in progress is closed at once, instead of
// running on for up to a minute. Token requests do not pass here; they
// are bounded by netbound's Connect limit only.
type boundedTransport struct{ base http.RoundTripper }

func (t boundedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}

	res, err := base.RoundTrip(req.WithContext(netbound.Owned(req.Context())))
	if err != nil || res.Body == nil {
		return res, err
	}

	var r io.Reader = newBoundedReader(res.Body, MaxResponseBytes)
	if res.StatusCode < 200 || res.StatusCode > 299 {
		r = io.LimitReader(res.Body, maxErrorBodyBytes)
	}

	res.Body = readCloser{Reader: r, Closer: res.Body}

	return res, nil
}

type readCloser struct {
	io.Reader
	io.Closer
}

// boundedReader reads at most limit bytes of r. The byte after them is
// not returned: Read fails with tooLarge instead, so a body of exactly
// limit bytes reads whole and one byte more fails.
type boundedReader struct {
	r     io.Reader
	limit int64
	left  int64
}

func newBoundedReader(r io.Reader, limit int64) *boundedReader {
	return &boundedReader{r: r, limit: limit, left: limit}
}

func (b *boundedReader) Read(p []byte) (int, error) {
	if b.left < 0 {
		return 0, tooLarge(b.limit)
	}

	if int64(len(p)) > b.left+1 {
		p = p[:b.left+1]
	}

	n, err := b.r.Read(p)
	b.left -= int64(n)

	if b.left < 0 {
		return n - 1, tooLarge(b.limit) // the byte past the bound
	}

	return n, err
}

// isTooLarge reports whether err is the bound, for errors that would
// otherwise be wrapped with context the bound's message already gives.
func isTooLarge(err error) bool { return errors.Is(err, ErrResponseTooLarge) }
