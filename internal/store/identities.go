package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// MaxFileIdentities caps the rows kept in file_identities (least recently seen
// pruned first) so browsing many repositories stays bounded in SQLite.
const MaxFileIdentities = 50_000

// maxFileIdentities is mutable so unit tests can cross the cap cheaply.
var maxFileIdentities = MaxFileIdentities

const identityLookupBatch = 500

// FileIdentity returns the stable file ID recorded for path in SQLite, minting
// and storing a new UUID when path has none yet. Plain .sql files without a
// /* bqui id = ... */ header use this table so opening or running them never
// mutates the .sql file on disk.
func (d *DB) FileIdentity(ctx context.Context, path string) (string, error) {
	if d == nil {
		return NewID(), nil
	}

	canon := CanonicalPath(path)
	if canon == "" {
		return "", errors.New("store: file identity: empty path")
	}

	now := time.Now().UnixMilli()

	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return "", fmt.Errorf("store: file identity: %w", err)
	}

	var id string
	err = tx.QueryRowContext(ctx, `SELECT file_id FROM file_identities WHERE path = ?`, canon).Scan(&id)
	switch {
	case err == nil:
		if _, uerr := tx.ExecContext(ctx, `UPDATE file_identities SET last_seen = ? WHERE path = ?`, now, canon); uerr != nil {
			_ = tx.Rollback()

			return "", fmt.Errorf("store: file identity: %w", uerr)
		}
	case errors.Is(err, sql.ErrNoRows):
		id = NewID()
		if _, ierr := tx.ExecContext(ctx, `INSERT INTO file_identities (path, file_id, last_seen) VALUES (?, ?, ?)`, canon, id, now); ierr != nil {
			_ = tx.Rollback()

			return "", fmt.Errorf("store: file identity: %w", ierr)
		}

		if perr := pruneFileIdentitiesTx(ctx, tx); perr != nil {
			_ = tx.Rollback()

			return "", perr
		}
	default:
		_ = tx.Rollback()

		return "", fmt.Errorf("store: file identity: %w", err)
	}

	if cerr := tx.Commit(); cerr != nil {
		return "", fmt.Errorf("store: file identity: %w", cerr)
	}

	return id, nil
}

// BindFileIdentity associates path with an explicit fileID (for example when a
// draft with a pre-assigned document key materializes into a headerless .sql
// file). Any older row using fileID or path is replaced.
func (d *DB) BindFileIdentity(ctx context.Context, path, fileID string) error {
	if d == nil || path == "" || fileID == "" {
		return nil
	}

	canon := CanonicalPath(path)
	now := time.Now().UnixMilli()

	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: bind file identity: %w", err)
	}

	if _, err = tx.ExecContext(ctx, `DELETE FROM file_identities WHERE path = ? OR file_id = ?`, canon, fileID); err != nil {
		_ = tx.Rollback()

		return fmt.Errorf("store: bind file identity: %w", err)
	}

	if _, err = tx.ExecContext(ctx, `INSERT INTO file_identities (path, file_id, last_seen) VALUES (?, ?, ?)`, canon, fileID, now); err != nil {
		_ = tx.Rollback()

		return fmt.Errorf("store: bind file identity: %w", err)
	}

	if err = pruneFileIdentitiesTx(ctx, tx); err != nil {
		_ = tx.Rollback()

		return err
	}

	if err = tx.Commit(); err != nil {
		return fmt.Errorf("store: bind file identity: %w", err)
	}

	return nil
}

func pruneFileIdentitiesTx(ctx context.Context, tx *sql.Tx) error {
	limit := maxFileIdentities
	if limit <= 0 {
		return nil
	}

	_, err := tx.ExecContext(ctx, `
		DELETE FROM file_identities WHERE rowid NOT IN (
			SELECT rowid FROM file_identities ORDER BY last_seen DESC, rowid DESC LIMIT ?
		)`, limit)
	if err != nil {
		return fmt.Errorf("store: prune file identities: %w", err)
	}

	return nil
}

// LookupFileIdentity returns the recorded file ID for path without minting one
// ("" if unknown).
func (d *DB) LookupFileIdentity(ctx context.Context, path string) (string, error) {
	if d == nil || path == "" {
		return "", nil
	}

	var id string
	err := d.db.QueryRowContext(ctx, `SELECT file_id FROM file_identities WHERE path = ?`, CanonicalPath(path)).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}

	if err != nil {
		return "", fmt.Errorf("store: lookup file identity: %w", err)
	}

	return id, nil
}

// LookupFileIdentities returns a map from each input path (as given) to its
// recorded file ID, skipping paths with no record.
func (d *DB) LookupFileIdentities(ctx context.Context, paths []string) (map[string]string, error) {
	if d == nil || len(paths) == 0 {
		return map[string]string{}, nil
	}

	return lookupIdentitiesConn(ctx, d.db, paths)
}

// LookupFileIdentities resolves recorded file IDs over the PickerReader's
// separate read-only connection so Search Everywhere never blocks on autosaves.
func (r *PickerReader) LookupFileIdentities(ctx context.Context, paths []string) (map[string]string, error) {
	if r == nil || len(paths) == 0 {
		return map[string]string{}, nil
	}

	return lookupIdentitiesConn(ctx, r.db, paths)
}

func lookupIdentitiesConn(ctx context.Context, conn *sql.DB, paths []string) (map[string]string, error) {
	canonToOrig := make(map[string][]string, len(paths))
	canons := make([]string, 0, len(paths))

	for _, p := range paths {
		if p == "" {
			continue
		}

		c := CanonicalPath(p)
		if _, seen := canonToOrig[c]; !seen {
			canons = append(canons, c)
		}

		canonToOrig[c] = append(canonToOrig[c], p)
	}

	out := make(map[string]string)

	for start := 0; start < len(canons); start += identityLookupBatch {
		if err := ctx.Err(); err != nil {
			return out, err
		}

		batch := canons[start:min(start+identityLookupBatch, len(canons))]
		if err := queryIdentityBatch(ctx, conn, batch, canonToOrig, out); err != nil {
			return nil, err
		}
	}

	return out, nil
}

func queryIdentityBatch(
	ctx context.Context,
	conn *sql.DB,
	batch []string,
	canonToOrig map[string][]string,
	out map[string]string,
) error {
	var qb strings.Builder
	qb.WriteString(`SELECT path, file_id FROM file_identities WHERE path IN (`)

	args := make([]any, len(batch))
	for i, c := range batch {
		if i > 0 {
			qb.WriteByte(',')
		}

		qb.WriteByte('?')
		args[i] = c
	}

	qb.WriteByte(')')

	rows, err := conn.QueryContext(ctx, qb.String(), args...)
	if err != nil {
		return fmt.Errorf("store: lookup file identities: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var cPath, id string
		if serr := rows.Scan(&cPath, &id); serr != nil {
			return fmt.Errorf("store: lookup file identities: %w", serr)
		}

		for _, orig := range canonToOrig[cPath] {
			out[orig] = id
		}
	}

	if rerr := rows.Err(); rerr != nil {
		return fmt.Errorf("store: lookup file identities: %w", rerr)
	}

	return nil
}

// PathByFileIdentity returns the current path mapped to fileID ("" if none).
func (d *DB) PathByFileIdentity(ctx context.Context, fileID string) (string, error) {
	if d == nil || fileID == "" {
		return "", nil
	}

	var path string
	err := d.db.QueryRowContext(ctx, `SELECT path FROM file_identities WHERE file_id = ?`, fileID).Scan(&path)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}

	if err != nil {
		return "", fmt.Errorf("store: path by file identity: %w", err)
	}

	return path, nil
}

type identityMove struct {
	oldPath string
	newPath string
	id      string
}

// MoveFileIdentity rewrites recorded identities when a query file or directory
// moves or renames from fromPath to toPath (including APFS case-only renames),
// so run history, snapshots, and editor view states follow the moved files.
func (d *DB) MoveFileIdentity(ctx context.Context, fromPath, toPath string, isDir bool) error {
	if d == nil || fromPath == "" || toPath == "" {
		return nil
	}

	from := CanonicalPath(fromPath)
	to := CanonicalPath(toPath)
	if from == to {
		return nil
	}

	now := time.Now().UnixMilli()

	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: move file identity: %w", err)
	}

	moves, err := collectMovedIdentities(ctx, tx, from, to, isDir)
	if err != nil {
		_ = tx.Rollback()

		return err
	}

	// Delete source and stale destination rows first so case-only renames or
	// swaps within a directory never collide on PRIMARY KEY(path) or UNIQUE(file_id).
	for _, m := range moves {
		if _, err = tx.ExecContext(ctx, `DELETE FROM file_identities WHERE path = ? OR path = ?`, m.oldPath, m.newPath); err != nil {
			_ = tx.Rollback()

			return fmt.Errorf("store: move file identity: %w", err)
		}
	}

	for _, m := range moves {
		if _, err = tx.ExecContext(ctx, `INSERT INTO file_identities (path, file_id, last_seen) VALUES (?, ?, ?)`, m.newPath, m.id, now); err != nil {
			_ = tx.Rollback()

			return fmt.Errorf("store: move file identity: %w", err)
		}
	}

	if err = tx.Commit(); err != nil {
		return fmt.Errorf("store: move file identity: %w", err)
	}

	return nil
}

func collectMovedIdentities(ctx context.Context, tx *sql.Tx, from, to string, isDir bool) ([]identityMove, error) {
	if !isDir {
		var id string
		err := tx.QueryRowContext(ctx, `SELECT file_id FROM file_identities WHERE path = ?`, from).Scan(&id)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("store: move file identity: %w", err)
		}

		if id == "" {
			return nil, nil
		}

		return []identityMove{{oldPath: from, newPath: to, id: id}}, nil
	}

	prefix := from + string(filepath.Separator)
	rows, err := tx.QueryContext(ctx, `SELECT path, file_id FROM file_identities WHERE path >= ? AND path < ?`,
		prefix, from+string(filepath.Separator+1))
	if err != nil {
		return nil, fmt.Errorf("store: move file identity: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var moves []identityMove
	for rows.Next() {
		var p, id string
		if serr := rows.Scan(&p, &id); serr != nil {
			return nil, fmt.Errorf("store: move file identity: %w", serr)
		}

		if rest, ok := strings.CutPrefix(p, prefix); ok {
			moves = append(moves, identityMove{oldPath: p, newPath: filepath.Join(to, rest), id: id})
		}
	}

	if rerr := rows.Err(); rerr != nil {
		return nil, fmt.Errorf("store: move file identity: %w", rerr)
	}

	return moves, nil
}
