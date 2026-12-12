package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	_ "modernc.org/sqlite" // pure-Go SQLite driver ("sqlite")
)

const (
	dbFile = "bqui.db"

	// MaxRunTextBytes caps the SQL and error text stored per local run entry.
	MaxRunTextBytes = 256 << 10
	// MaxStoredRuns caps the rows retained in the local runs table.
	MaxStoredRuns = 10_000
)

// maxStoredRuns is a variable so unit tests can cross the retention cap cheaply.
var maxStoredRuns = MaxStoredRuns

// schema is applied in order; the index is the schema version.
var schema = []string{
	`CREATE TABLE tabs (
		id TEXT PRIMARY KEY,
		position INTEGER NOT NULL,
		title TEXT NOT NULL,
		sql TEXT NOT NULL,
		file TEXT NOT NULL DEFAULT '',
		cursor_line INTEGER NOT NULL DEFAULT 0,
		cursor_col INTEGER NOT NULL DEFAULT 0,
		session_mode INTEGER NOT NULL DEFAULT 0,
		session_id TEXT NOT NULL DEFAULT '',
		last_job TEXT NOT NULL DEFAULT '',
		updated INTEGER NOT NULL
	)`,
	`CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`,
	`CREATE TABLE runs (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		started INTEGER NOT NULL,
		project TEXT NOT NULL,
		job_id TEXT NOT NULL DEFAULT '',
		location TEXT NOT NULL DEFAULT '',
		sql TEXT NOT NULL,
		state TEXT NOT NULL,
		rows INTEGER NOT NULL DEFAULT 0,
		bytes INTEGER NOT NULL DEFAULT 0,
		elapsed_ms INTEGER NOT NULL DEFAULT 0,
		error TEXT NOT NULL DEFAULT ''
	)`,
	`CREATE VIRTUAL TABLE runs_fts USING fts5(sql, job_id, content='runs', content_rowid='id')`,
	`CREATE TRIGGER runs_ai AFTER INSERT ON runs BEGIN
		INSERT INTO runs_fts(rowid, sql, job_id) VALUES (new.id, new.sql, new.job_id);
	END`,
	// M11: link to a BigQuery Studio saved query. That feature was removed;
	// the columns stay (unused) so the migration sequence is unchanged.
	`ALTER TABLE tabs ADD COLUMN remote TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE tabs ADD COLUMN remote_head TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE tabs ADD COLUMN remote_text TEXT NOT NULL DEFAULT ''`,
	// M15: runs per query file (stable file ID from the file header).
	`ALTER TABLE runs ADD COLUMN file_id TEXT NOT NULL DEFAULT ''`,
	`CREATE INDEX runs_file ON runs(file_id, started)`,
	// Editor view state (cursor, selections, scroll, folds) per query file.
	`CREATE TABLE view_states (
		file_id TEXT PRIMARY KEY,
		state TEXT NOT NULL,
		updated INTEGER NOT NULL
	)`,
	// Snapshots: earlier versions of a query file's text (file ID from its
	// header). The id orders rows by age; text is last so metadata reads
	// skip its overflow pages.
	`CREATE TABLE snapshots (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		file_id TEXT NOT NULL,
		taken INTEGER NOT NULL,
		source TEXT NOT NULL,
		bytes INTEGER NOT NULL,
		lines INTEGER NOT NULL,
		hash BLOB NOT NULL,
		preview TEXT NOT NULL,
		text TEXT NOT NULL
	)`,
	`CREATE INDEX snapshots_file ON snapshots(file_id, id, bytes)`,
	// Multiple windows: a view state per window and file. The rows saved
	// before become the first window's.
	`CREATE TABLE view_states_by_window (
		window_id TEXT NOT NULL,
		file_id TEXT NOT NULL,
		state TEXT NOT NULL,
		updated INTEGER NOT NULL,
		PRIMARY KEY (window_id, file_id)
	)`,
	`INSERT INTO view_states_by_window (window_id, file_id, state, updated)
		SELECT 'main', file_id, state, updated FROM view_states`,
	`DROP TABLE view_states`,
	`ALTER TABLE view_states_by_window RENAME TO view_states`,
	`CREATE INDEX view_states_file ON view_states(file_id, updated)`,
	// Charts: the picks (opaque JSON) saved per query file ID.
	`CREATE TABLE chart_picks (
		file_id TEXT PRIMARY KEY,
		library TEXT NOT NULL,
		updated INTEGER NOT NULL,
		last_used INTEGER NOT NULL,
		gone_since INTEGER NOT NULL DEFAULT 0,
		data BLOB NOT NULL
	)`,
	`CREATE INDEX chart_picks_used ON chart_picks(last_used)`,
	// The query file of a job (results opened from History).
	`CREATE INDEX runs_job ON runs(job_id)`,
	// Result column styles (format, alignment, background) per query file
	// ID, or per table ("table:p.d.t") for previews; see colstyles.go.
	`CREATE TABLE column_styles (
		key TEXT PRIMARY KEY,
		updated INTEGER NOT NULL,
		last_used INTEGER NOT NULL,
		data BLOB NOT NULL
	)`,
	`CREATE INDEX column_styles_used ON column_styles(last_used)`,
	// Daily usage totals (calendar day) and job deduplication; see usage.go.
	`CREATE TABLE daily_usage (
		day TEXT PRIMARY KEY,
		slot_ms INTEGER NOT NULL DEFAULT 0,
		jobs INTEGER NOT NULL DEFAULT 0,
		bytes_billed INTEGER NOT NULL DEFAULT 0
	)`,
	`CREATE TABLE usage_jobs (
		job_key TEXT PRIMARY KEY,
		day TEXT NOT NULL,
		recorded INTEGER NOT NULL
	)`,
	`CREATE INDEX usage_jobs_day ON usage_jobs(day)`,
	// The query file's path at the run, so History finds its sidecar.
	`ALTER TABLE runs ADD COLUMN file_path TEXT NOT NULL DEFAULT ''`,
	// Keep external-content runs_fts consistent when old runs are pruned.
	`CREATE TRIGGER runs_ad AFTER DELETE ON runs BEGIN
		INSERT INTO runs_fts(runs_fts, rowid, sql, job_id) VALUES('delete', old.id, old.sql, old.job_id);
	END`,
	// Stable local identities for plain .sql files without a /* bqui */ header,
	// so opening or running queries in a repository never modifies them on disk.
	`CREATE TABLE file_identities (
		path TEXT PRIMARY KEY,
		file_id TEXT UNIQUE NOT NULL,
		last_seen INTEGER NOT NULL
	)`,
	`CREATE INDEX file_identities_seen ON file_identities(last_seen)`,
	// Per-project user-wide BigQuery job usage synced via jobs.list; see usage.go.
	`CREATE TABLE user_daily_usage (
		project TEXT NOT NULL,
		day TEXT NOT NULL,
		slot_ms INTEGER NOT NULL DEFAULT 0,
		jobs INTEGER NOT NULL DEFAULT 0,
		bytes_billed INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (project, day)
	)`,
	`CREATE TABLE user_usage_jobs (
		project TEXT NOT NULL,
		job_id TEXT NOT NULL,
		day TEXT NOT NULL,
		slot_ms INTEGER NOT NULL DEFAULT 0,
		bytes_billed INTEGER NOT NULL DEFAULT 0,
		done INTEGER NOT NULL DEFAULT 0,
		created INTEGER NOT NULL,
		PRIMARY KEY (project, job_id)
	)`,
	`CREATE INDEX user_usage_jobs_proj_day ON user_usage_jobs(project, day)`,
	`CREATE INDEX user_usage_jobs_proj_done ON user_usage_jobs(project, done, created)`,
	`CREATE TABLE user_usage_sync (
		project TEXT PRIMARY KEY,
		watermark_ms INTEGER NOT NULL DEFAULT 0,
		cold_loaded_at INTEGER NOT NULL DEFAULT 0,
		truncated INTEGER NOT NULL DEFAULT 0
	)`,
	// The account that ran each job (jobs.get user_email), so a query
	// opens only the current account's results by itself (RunUser).
	`ALTER TABLE runs ADD COLUMN user_email TEXT NOT NULL DEFAULT ''`,
	// Whether the run's job was a script, so the job tree can offer its
	// statements.
	`ALTER TABLE runs ADD COLUMN script INTEGER NOT NULL DEFAULT 0`,
}

// DB is bqui's local database: editor tabs (sessions) and run history.
type DB struct {
	db *sql.DB
}

// DefaultDBPath returns ~/Library/Application Support/bqui/bqui.db (or the
// OS equivalent).
func DefaultDBPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("store: %w", err)
	}

	return filepath.Join(dir, appDir, dbFile), nil
}

// Open opens (and migrates) the database at path.
func Open(path string) (*DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), dirPerm); err != nil {
		return nil, fmt.Errorf("store: %w", err)
	}

	if absPath, err := filepath.Abs(path); err == nil {
		path = absPath
	}

	uri := url.URL{
		Scheme:   "file",
		Path:     filepath.ToSlash(path),
		RawQuery: "_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)",
	}

	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, fmt.Errorf("store: open: %w", err)
	}

	db.SetMaxOpenConns(1) // one writer; reads are cheap and serialized

	if err := migrate(db); err != nil {
		_ = db.Close()

		return nil, err
	}

	return &DB{db: db}, nil
}

func migrate(db *sql.DB) error {
	ctx := context.Background()

	var version int
	if err := db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return fmt.Errorf("store: version: %w", err)
	}

	for i := version; i < len(schema); i++ {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("store: migrate: %w", err)
		}

		if _, err := tx.ExecContext(ctx, schema[i]); err != nil {
			_ = tx.Rollback()

			return fmt.Errorf("store: migrate %d: %w", i, err)
		}

		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`PRAGMA user_version = %d`, i+1)); err != nil {
			_ = tx.Rollback()

			return fmt.Errorf("store: migrate %d: %w", i, err)
		}

		if err := tx.Commit(); err != nil {
			return fmt.Errorf("store: migrate %d: %w", i, err)
		}
	}

	return nil
}

// Close closes the database.
func (d *DB) Close() error { return d.db.Close() }

// Tab is one editor tab's persisted state.
type Tab struct {
	ID          string
	Position    int
	Title       string
	SQL         string
	File        string // saved-query file the tab is linked to ("" if none)
	CursorLine  int
	CursorCol   int
	SessionMode bool   // run queries in a BigQuery session
	SessionID   string // active BigQuery session
	LastJob     string // project:location.job of the last run
}

// SaveTab inserts or updates a tab (autosave).
func (d *DB) SaveTab(ctx context.Context, t Tab) error {
	_, err := d.db.ExecContext(ctx, `
		INSERT INTO tabs (id, position, title, sql, file, cursor_line, cursor_col, session_mode, session_id, last_job, updated)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET position=excluded.position, title=excluded.title, sql=excluded.sql,
			file=excluded.file, cursor_line=excluded.cursor_line, cursor_col=excluded.cursor_col,
			session_mode=excluded.session_mode, session_id=excluded.session_id, last_job=excluded.last_job,
			updated=excluded.updated`,
		t.ID, t.Position, t.Title, t.SQL, t.File, t.CursorLine, t.CursorCol, t.SessionMode, t.SessionID, t.LastJob,
		time.Now().UnixMilli())
	if err != nil {
		return fmt.Errorf("store: save tab: %w", err)
	}

	return nil
}

// SaveCursor updates only a tab's cursor (an autosave after cursor moves
// alone, which need not rewrite the text). It reports whether the tab
// exists.
func (d *DB) SaveCursor(ctx context.Context, id string, line, col int) (bool, error) {
	res, err := d.db.ExecContext(ctx, `UPDATE tabs SET cursor_line = ?, cursor_col = ?, updated = ? WHERE id = ?`,
		line, col, time.Now().UnixMilli(), id)
	if err != nil {
		return false, fmt.Errorf("store: save cursor: %w", err)
	}

	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("store: save cursor: %w", err)
	}

	return n > 0, nil
}

// DeleteTab removes a tab.
func (d *DB) DeleteTab(ctx context.Context, id string) error {
	if _, err := d.db.ExecContext(ctx, `DELETE FROM tabs WHERE id = ?`, id); err != nil {
		return fmt.Errorf("store: delete tab: %w", err)
	}

	return nil
}

// Tabs returns all tabs in position order.
func (d *DB) Tabs(ctx context.Context) ([]Tab, error) {
	rows, err := d.db.QueryContext(ctx, `
		SELECT id, position, title, sql, file, cursor_line, cursor_col, session_mode, session_id, last_job
		FROM tabs ORDER BY position, updated`)
	if err != nil {
		return nil, fmt.Errorf("store: tabs: %w", err)
	}
	defer rows.Close()

	var out []Tab

	for rows.Next() {
		var t Tab
		if err := rows.Scan(&t.ID, &t.Position, &t.Title, &t.SQL, &t.File, &t.CursorLine, &t.CursorCol, &t.SessionMode, &t.SessionID, &t.LastJob); err != nil {
			return nil, fmt.Errorf("store: tabs: %w", err)
		}

		out = append(out, t)
	}

	return out, rows.Err()
}

// SetMeta stores a small key/value (e.g. the active tab).
func (d *DB) SetMeta(ctx context.Context, key, value string) error {
	_, err := d.db.ExecContext(ctx, `INSERT INTO meta(key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	if err != nil {
		return fmt.Errorf("store: meta: %w", err)
	}

	return nil
}

// Meta reads a key ("" if unset).
func (d *DB) Meta(ctx context.Context, key string) (string, error) {
	var v string

	err := d.db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}

	if err != nil {
		return "", fmt.Errorf("store: meta: %w", err)
	}

	return v, nil
}

// Run is one local run-history entry.
type Run struct {
	ID       int64
	Started  time.Time
	Project  string
	JobID    string
	Location string
	SQL      string
	State    string // done, failed, cancelled
	Rows     int64
	Bytes    int64
	Elapsed  time.Duration
	Error    string
	FileID   string // query file the run came from ("" if none)
	FilePath string // that file's path at the run ("" unknown)
	User     string // account that ran the job ("" unknown: no job, or recorded before accounts were)
	Script   bool   // the job ran as a script (false: a single statement, or recorded before this was)
}

// RecordRun appends a run to the local history, capping stored SQL and error
// text at MaxRunTextBytes and pruning the oldest rows beyond MaxStoredRuns.
func (d *DB) RecordRun(ctx context.Context, r Run) error {
	_, err := d.RecordRunID(ctx, r)

	return err
}

// RecordRunID is RecordRun, and returns the entry's ID (SetRunJob).
func (d *DB) RecordRunID(ctx context.Context, r Run) (int64, error) {
	sqlText := truncateUTF8Bytes(r.SQL, MaxRunTextBytes)
	errText := truncateUTF8Bytes(r.Error, MaxRunTextBytes)

	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("store: record run: %w", err)
	}

	res, err := tx.ExecContext(ctx, `
		INSERT INTO runs (started, project, job_id, location, sql, state, rows, bytes, elapsed_ms, error, file_id, file_path, user_email, script)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.Started.UnixMilli(), r.Project, r.JobID, r.Location, sqlText, r.State, r.Rows, r.Bytes, r.Elapsed.Milliseconds(), errText, r.FileID, r.FilePath, r.User, r.Script)
	if err != nil {
		_ = tx.Rollback()

		return 0, fmt.Errorf("store: record run: %w", err)
	}

	id, err := res.LastInsertId()
	if err != nil {
		_ = tx.Rollback()

		return 0, fmt.Errorf("store: record run: %w", err)
	}

	if limit := maxStoredRuns; limit > 0 {
		if _, err := tx.ExecContext(ctx, `
			DELETE FROM runs WHERE id <= (
				SELECT id FROM runs ORDER BY id DESC LIMIT 1 OFFSET ?
			)`, limit); err != nil {
			_ = tx.Rollback()

			return 0, fmt.Errorf("store: prune runs: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("store: record run: %w", err)
	}

	return id, nil
}

// SetRunJob gives the run entry id (RecordRunID), when it has no job, the
// job BigQuery named for it later (a query stopped before its job was
// known): r's JobID, Location and Project. It changes no other field and
// adds no run; an entry that is gone (pruned) or has a job is left alone.
func (d *DB) SetRunJob(ctx context.Context, id int64, r Run) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: set run job: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	var sqlText string

	err = tx.QueryRowContext(ctx, `SELECT sql FROM runs WHERE id = ? AND job_id = ''`, id).Scan(&sqlText)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("store: set run job: %w", err)
	}

	// runs_fts is an external-content index: replace the run's entry.
	for _, stmt := range []struct {
		q    string
		args []any
	}{
		{`INSERT INTO runs_fts(runs_fts, rowid, sql, job_id) VALUES('delete', ?, ?, '')`, []any{id, sqlText}},
		{`UPDATE runs SET job_id = ?, location = ?, project = ? WHERE id = ?`, []any{r.JobID, r.Location, r.Project, id}},
		{`INSERT INTO runs_fts(rowid, sql, job_id) VALUES (?, ?, ?)`, []any{id, sqlText, r.JobID}},
	} {
		if _, err := tx.ExecContext(ctx, stmt.q, stmt.args...); err != nil {
			return fmt.Errorf("store: set run job: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: set run job: %w", err)
	}

	return nil
}

// truncateUTF8Bytes returns s cut to at most maxBytes bytes on a UTF-8 rune
// boundary.
func truncateUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}

	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}

	return s[:cut]
}

// SearchRuns returns runs newest first; a non-empty query matches SQL text
// and job IDs with FTS5 (each word as a prefix).
func (d *DB) SearchRuns(ctx context.Context, query string, limit int) ([]Run, error) {
	q := `SELECT id, started, project, job_id, location, sql, state, rows, bytes, elapsed_ms, error, file_id, user_email, script FROM runs`
	args := []any{}

	if terms := ftsQuery(query); terms != "" {
		q += ` WHERE id IN (SELECT rowid FROM runs_fts WHERE runs_fts MATCH ?)`
		args = append(args, terms)
	}

	return d.queryRuns(ctx, q, args, limit)
}

// FileRuns returns a query file's runs, newest first. A non-empty query
// keeps the runs whose SQL or job ID matches it, as in SearchRuns.
func (d *DB) FileRuns(ctx context.Context, fileID, query string, limit int) ([]Run, error) {
	q := `SELECT id, started, project, job_id, location, sql, state, rows, bytes, elapsed_ms, error, file_id, user_email, script
		FROM runs WHERE file_id = ?`
	args := []any{fileID}

	if terms := ftsQuery(query); terms != "" {
		q += ` AND id IN (SELECT rowid FROM runs_fts WHERE runs_fts MATCH ?)`
		args = append(args, terms)
	}

	return d.queryRuns(ctx, q, args, limit)
}

// RecentFileRuns returns a query file's runs that have a job and started
// at or after since, newest first, at most limit.
func (d *DB) RecentFileRuns(ctx context.Context, fileID string, since time.Time, limit int) ([]Run, error) {
	q := `SELECT id, started, project, job_id, location, sql, state, rows, bytes, elapsed_ms, error, file_id, user_email, script
		FROM runs WHERE file_id = ? AND job_id != '' AND started >= ?`

	return d.queryRuns(ctx, q, []any{fileID, since.UnixMilli()}, limit)
}

// JobFile is the query file of the newest local run of the job: its ID
// ("" none) and its path at that run ("" when the run predates paths).
// Runs without a query file are ignored.
func (d *DB) JobFile(ctx context.Context, project, jobID string) (id, path string, err error) {
	err = d.db.QueryRowContext(ctx, `
		SELECT file_id, file_path FROM runs WHERE project = ? AND job_id = ? AND file_id != ''
		ORDER BY id DESC LIMIT 1`, project, jobID).Scan(&id, &path)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", "", fmt.Errorf("store: job file: %w", err)
	}

	return id, path, nil
}

// RunUser is the account of the newest recorded run that names one: the
// account bqui last ran BigQuery as ("" when no run names one).
func (d *DB) RunUser(ctx context.Context) (string, error) {
	var user string

	err := d.db.QueryRowContext(ctx, `
		SELECT user_email FROM runs WHERE user_email != '' ORDER BY id DESC LIMIT 1`).Scan(&user)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("store: run user: %w", err)
	}

	return user, nil
}

func (d *DB) queryRuns(ctx context.Context, q string, args []any, limit int) ([]Run, error) {
	q += ` ORDER BY started DESC, id DESC LIMIT ?`
	args = append(args, limit)

	rows, err := d.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("store: search runs: %w", err)
	}
	defer rows.Close()

	var out []Run

	for rows.Next() {
		var (
			r                Run
			started, elapsed int64
		)

		if err := rows.Scan(&r.ID, &started, &r.Project, &r.JobID, &r.Location, &r.SQL, &r.State, &r.Rows, &r.Bytes, &elapsed, &r.Error, &r.FileID, &r.User, &r.Script); err != nil {
			return nil, fmt.Errorf("store: search runs: %w", err)
		}

		r.Started, r.Elapsed = time.UnixMilli(started), time.Duration(elapsed)*time.Millisecond
		out = append(out, r)
	}

	return out, rows.Err()
}

// ftsQuery turns free text into an FTS5 query of quoted prefix terms, so
// user input can never be FTS syntax.
func ftsQuery(s string) string {
	var terms []string

	for _, w := range strings.FieldsFunc(s, func(r rune) bool {
		word := r == '_' || r == '-' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r > 127

		return !word
	}) {
		terms = append(terms, `"`+strings.ReplaceAll(w, `"`, `""`)+`"*`)
	}

	return strings.Join(terms, " ")
}
