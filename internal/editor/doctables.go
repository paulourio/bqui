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
func URIPath(uri string) (string, bool) {
	u, err := url.Parse(uri)
	if err != nil || !strings.EqualFold(u.Scheme, "file") || u.Path == "" {
		return "", false
	}

	return u.Path, true
}

// SamePath reports whether a document URI names path, the way the page
// names documents: the path lowercased into a file URI. Go's and
// JavaScript's lowercasing differ for a few code points, so a case-folded
// comparison backs up the exact one.
func SamePath(uri, path string) bool {
	p, ok := URIPath(uri)
	if !ok || path == "" {
		return false
	}

	return p == strings.ToLower(path) || strings.EqualFold(p, path)
}
