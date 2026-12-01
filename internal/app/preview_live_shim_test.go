//go:build live

package app

import (
	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/bqstorage"
)

// The preview probe's version-specific parts: TestLivePreview runs the same
// probe against older commits, each with its own copy of this file.

// previewOptions wires previews as the app does: one stream per session,
// timed like the query opener.
func previewOptions(opts *RunnerOptions, sc *bqstorage.Client, project string, timed func(StorageOpener) StorageOpener) {
	opts.PreviewStorage = timed(NewStorageOpenerStreams(sc, func() string { return project }, 1))
}

// previewStart starts a preview the way mode names it.
func previewStart(rn *Runner, mode string, ref bq.TableRef, known *bigquery.Table, project string) *Run {
	switch mode {
	case "table":
		return rn.Preview(ref)
	case "table_known":
		return rn.PreviewTable(ref, known)
	default:
		return rn.PreviewQuery(ref, bq.QueryRequest{Project: project}, PreviewQueryTimeout)
	}
}
