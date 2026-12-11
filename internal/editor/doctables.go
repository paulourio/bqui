package editor

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/paulourio/bqlang/lsp"
)

// ErrNotOpen reports that bqls has no open document under the URI: the
// page has not sent its didOpen yet, or already closed it.
var ErrNotOpen = errors.New("editor: document not open")

// DocumentTables asks bqls for the tables each statement of an open
// document reads and writes (bqpls/documentTables). uri is lowercased like
// Statements'. extraRefs is passed through (nil for the Workbooks tree).
// Columns are always left out (omitColumns): no caller shows them, and a
// wide table read by many statements would otherwise repeat its schema in
// every entry. A document bqls does not have open fails with ErrNotOpen.
func (b *Bridge) DocumentTables(ctx context.Context, uri string, extraRefs []string) (lsp.DocumentTablesResult, error) {
	var res lsp.DocumentTablesResult

	err := b.Call(ctx, "bqpls/documentTables", lsp.DocumentTablesParams{
		TextDocument: lsp.TextDocumentIdentifier{URI: strings.ToLower(uri)},
		ExtraRefs:    extraRefs,
		OmitColumns:  true,
	}, &res)

	var rpc *RPCError
	if errors.As(err, &rpc) && rpc.Code == lsp.ErrCodeInvalidParams && len(extraRefs) == 0 {
		return res, fmt.Errorf("%w: %s", ErrNotOpen, rpc.Message)
	}

	return res, err
}

// URIPath returns the file path of a file:// document URI as the page
// builds it (lowercased, percent-decoded), and false for other URIs.
// Monaco's Uri.toString(true) (skipEncoding) escapes only # and ? while
// leaving literal % characters unencoded, so we fall back to decoding
// skipEncoding file:// URIs when url.Parse rejects raw %.
func URIPath(uri string) (string, bool) {
	if u, err := url.Parse(uri); err == nil {
		if !strings.EqualFold(u.Scheme, "file") || u.Path == "" {
			return "", false
		}

		return u.Path, true
	}

	return skipEncodingURIPath(uri)
}

var skipEncodingReplacer = strings.NewReplacer("%23", "#", "%3f", "?", "%3F", "?")

func skipEncodingURIPath(uri string) (string, bool) {
	const prefix = "file://"
	if len(uri) <= len(prefix) || !strings.EqualFold(uri[:len(prefix)], prefix) {
		return "", false
	}

	rest := uri[len(prefix):]
	if !strings.HasPrefix(rest, "/") || len(rest) <= 1 {
		return "", false
	}

	return skipEncodingReplacer.Replace(rest), true
}

// SamePath reports whether a document URI names path, the way the page
// names documents: the path lowercased into a file URI. Go's and
// JavaScript's lowercasing differ for a few code points, so a case-folded
// comparison backs up the exact one.
func SamePath(uri, path string) bool {
	if path == "" {
		return false
	}

	lower := strings.ToLower(path)

	if p, ok := URIPath(uri); ok && (p == lower || strings.EqualFold(p, path)) {
		return true
	}

	if raw, ok := skipEncodingURIPath(uri); ok && (raw == lower || strings.EqualFold(raw, path)) {
		return true
	}

	return false
}
