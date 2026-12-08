package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/paulourio/bqui/internal/store"
)

// ChartPicks keeps each query's chart picks in the query's sidecar
// (Sidecars), and finds the query of a job opened from History. A nil
// *ChartPicks (no sidecars) does nothing and loads nothing.
type ChartPicks struct {
	db   *store.DB // run history (ForJob); nil: none
	side *Sidecars
	log  *slog.Logger
}

// NewChartPicks returns the chart picks keeper over side, or nil without
// sidecars. db (run history) may be nil.
func NewChartPicks(db *store.DB, side *Sidecars, log *slog.Logger) *ChartPicks {
	if side == nil {
		return nil
	}

	if log == nil {
		log = slog.Default()
	}

	return &ChartPicks{db: db, side: side, log: log}
}

// Load returns fileID's picks. It may read the query's sidecar: call it
// off the main thread.
func (c *ChartPicks) Load(ctx context.Context, fileID string) (data []byte, ok bool, err error) {
	if c == nil || fileID == "" {
		return nil, false, nil
	}

	sc, err := c.side.Load(ctx, fileID)

	return sc.Chart, sc.Chart != nil, err
}

// ForJob finds the query file a job ran from (local runs) and its picks
// (History). When the run recorded the file's path and the file there
// still has that ID, the query is bound there.
func (c *ChartPicks) ForJob(ctx context.Context, project, jobID string) (fileID string, data []byte, ok bool, err error) {
	if c == nil || c.db == nil {
		return "", nil, false, nil
	}

	fileID, path, err := c.db.JobFile(ctx, project, jobID)
	if err != nil || fileID == "" {
		return "", nil, false, err
	}

	if path != "" && c.side.PathOf(fileID) == "" {
		if id, qerr := store.QueryID(path); qerr == nil && id == fileID {
			c.side.Bind(fileID, path)
		} else if id == "" {
			if lid, lerr := c.db.LookupFileIdentity(ctx, path); lerr == nil && lid == fileID {
				c.side.Bind(fileID, path)
			}
		}
	}

	data, ok, err = c.Load(ctx, fileID)

	return fileID, data, ok, err
}

// Save sets data as the picks of fileID, the query file at path ("":
// where it was bound); O(1), written off the caller's goroutine. Over
// MaxChartPicksBytes → store.ErrChartPicksTooLarge and nothing changes;
// the errors of Sidecars.Set keep the picks for the session only.
func (c *ChartPicks) Save(fileID, path string, data []byte) error {
	if c == nil || fileID == "" {
		return nil
	}

	if len(data) > store.MaxChartPicksBytes {
		return store.ErrChartPicksTooLarge
	}

	c.side.Bind(fileID, path)

	return c.side.Set(fileID, SectionChart, data)
}

// Forget removes fileID's picks (Use automatic choice).
func (c *ChartPicks) Forget(fileID string) {
	if c == nil || fileID == "" {
		return
	}

	if err := c.side.Set(fileID, SectionChart, nil); err != nil {
		c.log.Warn("chart picks not removed", "file", fileID, "err", err)
	}
}

// Touch notes that fileID's picks were used, by the query file at path
// ("" unknown): it binds the file there.
func (c *ChartPicks) Touch(fileID, path string) {
	if c != nil {
		c.side.Bind(fileID, path)
	}
}

// Reset drops the picks kept in memory (Reset Interface to Defaults);
// the queries' sidecars keep theirs.
func (c *ChartPicks) Reset() {
	if c != nil {
		c.side.Forget()
	}
}

// Wait waits up to d for the pending sidecar writes (quit, tests).
func (c *ChartPicks) Wait(d time.Duration) bool {
	if c == nil {
		return true
	}

	return c.side.Wait(d)
}
