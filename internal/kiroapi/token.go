// Package kiroapi calls Kiro's code-completion service with the login the
// user's Kiro CLI or Kiro IDE stored. The service is private and
// undocumented (docs/ghost-text.md), so every input is bounded and every
// unexpected shape is an error, never a guess.
//
// The package only reads Kiro's files. It never writes them and never
// refreshes a token: a refresh can rotate the refresh token and log the
// user out of Kiro.
package kiroapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	_ "modernc.org/sqlite" // pure-Go SQLite driver ("sqlite")

	"github.com/paulourio/bqui/internal/fsbound"
)

// Token sources, in the order LoadToken tries them.
const (
	SourceCLI    = "kiro-cli"
	SourceIDE    = "kiro-ide"
	SourceAPIKey = "KIRO_API_KEY" //nolint:gosec // the variable's name, not a credential
)

const (
	// maxTokenBytes bounds one stored token or profile value and the IDE
	// token file; real ones are a few KiB.
	maxTokenBytes = 64 << 10
	// busyTimeoutMS bounds the wait while Kiro writes its store.
	busyTimeoutMS = 1000
	// profileStateKey holds {"arn": ...} in the CLI store's state table.
	profileStateKey = "api.codewhisperer.profile"
)

// cliTokenKeys are the auth_kv keys of the CLI's login kinds.
var cliTokenKeys = []string{"kirocli:social:token", "kirocli:odic:token", "kirocli:external-idp:token"}

// ErrNoLogin means no source holds a usable login.
var ErrNoLogin = errors.New("kiroapi: no Kiro login found")

// Token is a bearer credential with the profile the service requires.
type Token struct {
	Access     string
	Expires    time.Time // zero for an API key, and for an IDE login without expiresAt
	ProfileARN string
	Region     string
	Source     string // SourceCLI, SourceIDE or SourceAPIKey
}

// String never shows the credential.
func (t Token) String() string {
	return fmt.Sprintf("kiro token from %s, region %s, expires %s", t.Source, t.Region, t.Expires.Format(time.RFC3339))
}

// GoString keeps %#v from printing the credential.
func (t Token) GoString() string { return t.String() }

// Usable reports whether the token is still valid for at least margin.
//
// An API key never expires. A login whose expiry is unknown (an IDE file
// without expiresAt) counts as expiring now: it is usable with no margin,
// so it is sent as it is, but never for margin > 0, so a caller that
// checks ahead of time reloads it before each use and learns of its end
// from the service's 401 rather than trusting it forever.
func (t Token) Usable(now time.Time, margin time.Duration) bool {
	switch {
	case t.Access == "":
		return false
	case !t.Expires.IsZero():
		return now.Add(margin).Before(t.Expires)
	default:
		return t.Source == SourceAPIKey || margin <= 0
	}
}

// Sources says where Kiro keeps its logins.
type Sources struct {
	CLIStore string // the CLI's data.sqlite3; empty skips it
	IDEFile  string // the IDE's kiro-auth-token.json; empty skips it
	APIKey   string // the KIRO_API_KEY value; empty skips it
}

// DefaultSources returns the standard locations for this OS and the
// KIRO_API_KEY variable.
//
// The CLI data folder follows the Rust dirs crate's data_local_dir:
// $XDG_DATA_HOME or ~/.local/share on Linux, ~/Library/Application Support
// on macOS (not yet confirmed on a Mac).
func DefaultSources() (Sources, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Sources{}, fmt.Errorf("kiroapi: %w", err)
	}

	var data string

	switch runtime.GOOS {
	case "darwin":
		data = filepath.Join(home, "Library", "Application Support")
	default:
		// The XDG spec says a relative path is invalid and is ignored.
		data = os.Getenv("XDG_DATA_HOME")
		if !filepath.IsAbs(data) {
			data = filepath.Join(home, ".local", "share")
		}
	}

	return Sources{
		CLIStore: filepath.Join(data, "kiro-cli", "data.sqlite3"),
		IDEFile:  filepath.Join(home, ".aws", "sso", "cache", "kiro-auth-token.json"),
		APIKey:   os.Getenv("KIRO_API_KEY"),
	}, nil
}

// LoadToken reads the first login found among src, in the order CLI store,
// IDE file, API key. A source that is absent is skipped; a source that
// exists but cannot be read or has an unexpected shape is an error, so a
// Kiro update that changes the format is reported rather than skipped.
func LoadToken(ctx context.Context, src Sources) (Token, error) {
	var (
		cliProfile string
		fallback   Token
	)

	now := time.Now()

	if src.CLIStore != "" {
		tok, profile, err := readCLIStore(ctx, src.CLIStore)

		switch {
		case err != nil && !errors.Is(err, os.ErrNotExist):
			return Token{}, err
		case tok.Usable(now, 0):
			return tok, nil
		case tok.Access != "":
			fallback = tok
		}

		cliProfile = profile
		if cliProfile == "" {
			cliProfile = tok.ProfileARN
		}
	}

	if src.IDEFile != "" {
		tok, err := readIDEFile(src.IDEFile, cliProfile)

		switch {
		case err != nil && !errors.Is(err, os.ErrNotExist):
			return Token{}, err
		case tok.Usable(now, 0):
			return tok, nil
		case tok.Access != "" && fallback.Access == "":
			fallback = tok
		}
	}

	if src.APIKey != "" {
		if cliProfile == "" {
			return Token{}, errors.New("kiroapi: KIRO_API_KEY is set but no Kiro profile was found; log in with kiro-cli once")
		}

		return withProfile(Token{Access: src.APIKey, Source: SourceAPIKey}, cliProfile)
	}

	if fallback.Access != "" {
		return fallback, nil
	}

	return Token{}, ErrNoLogin
}

// cliToken is the JSON value of a CLI login in auth_kv.
type cliToken struct {
	AccessToken string `json:"access_token"`
	ExpiresAt   string `json:"expires_at"`
	ProfileARN  string `json:"profile_arn"`
}

// readCLIStore returns the CLI's login, if any, and its stored profile ARN.
// A missing store returns an error wrapping os.ErrNotExist.
//
// The store is never written, and no file appears next to it (see
// storeQuery).
func readCLIStore(ctx context.Context, path string) (Token, string, error) {
	if _, err := os.Stat(path); err != nil {
		return Token{}, "", fmt.Errorf("kiroapi: %w", err)
	}

	absPath, err := filepath.Abs(path)
	if err != nil {
		return Token{}, "", fmt.Errorf("kiroapi: %w", err)
	}

	query, err := storeQuery(absPath)
	if err != nil {
		return Token{}, "", err
	}

	if query == "" {
		var dir string

		if dir, err = os.MkdirTemp("", "bqui-kiro-"); err != nil {
			return Token{}, "", fmt.Errorf("kiroapi: copy Kiro CLI store: %w", err)
		}
		defer os.RemoveAll(dir)

		if absPath, err = copyStore(absPath, dir); err != nil {
			return Token{}, "", err
		}

		query = fmt.Sprintf("_pragma=busy_timeout(%d)", busyTimeoutMS)
	}

	dsn := (&url.URL{Scheme: "file", Path: absPath, RawQuery: query}).String()

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return Token{}, "", fmt.Errorf("kiroapi: open Kiro CLI store: %w", err)
	}
	defer db.Close()

	db.SetMaxOpenConns(1)

	profile, err := readProfile(ctx, db)
	if err != nil {
		return Token{}, "", err
	}

	var expired Token

	now := time.Now()

	for _, key := range cliTokenKeys {
		tok, ok, err := readCLIKey(ctx, db, key, profile)
		if err != nil {
			return Token{}, profile, err
		}

		if !ok {
			continue
		}

		if tok.Usable(now, 0) {
			return tok, profile, nil
		}

		if expired.Access == "" {
			expired = tok
		}
	}

	return expired, profile, nil
}

func readCLIKey(ctx context.Context, db *sql.DB, key, profile string) (Token, bool, error) {
	raw, err := boundedValue(ctx, db, authTable, key)
	if err != nil || raw == "" {
		return Token{}, false, err
	}

	var v cliToken
	if err = json.Unmarshal([]byte(raw), &v); err != nil {
		return Token{}, false, fmt.Errorf("kiroapi: Kiro CLI login %s has an unexpected format: %w", key, err)
	}

	if v.AccessToken == "" || v.ExpiresAt == "" {
		return Token{}, false, fmt.Errorf("kiroapi: Kiro CLI login %s lacks access_token or expires_at", key)
	}

	exp, err := time.Parse(time.RFC3339Nano, v.ExpiresAt)
	if err != nil {
		return Token{}, false, fmt.Errorf("kiroapi: Kiro CLI login %s: expires_at: %w", key, err)
	}

	arn := v.ProfileARN
	if arn == "" {
		arn = profile
	}

	tok, err := withProfile(Token{Access: v.AccessToken, Expires: exp, Source: SourceCLI}, arn)
	if err != nil {
		return Token{}, false, err
	}

	return tok, true, nil
}

// readProfile returns the ARN in the state table, or "" when absent.
func readProfile(ctx context.Context, db *sql.DB) (string, error) {
	raw, err := boundedValue(ctx, db, stateTable, profileStateKey)
	if err != nil || raw == "" {
		return "", err
	}

	var v struct {
		ARN string `json:"arn"`
	}
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return "", fmt.Errorf("kiroapi: Kiro CLI profile has an unexpected format: %w", err)
	}

	return v.ARN, nil
}

// storeQuery returns the URI query that opens the store at path without
// writing next to it, or "" when the store must be read from a copy.
//
// A store in rollback-journal mode opens read-only and waits on Kiro's
// write lock; that creates no file. In WAL mode a read-only open would
// create -shm and -wal files and fails in a read-only folder, so a store
// whose log is empty opens immutable, and one whose log holds pages
// (possibly Kiro's newest login, which an immutable open would miss) is
// copied.
func storeQuery(path string) (string, error) {
	head, err := fsbound.ReadHead(path, 100)
	if err != nil {
		return "", fmt.Errorf("kiroapi: read Kiro CLI store: %w", err)
	}

	// Bytes 18 and 19 of the header are the write and read versions;
	// 2 means WAL.
	if len(head) < 20 || head[18] != 2 {
		return fmt.Sprintf("mode=ro&_pragma=busy_timeout(%d)", busyTimeoutMS), nil
	}

	if fi, err := os.Stat(path + "-wal"); err == nil && fi.Size() > 0 {
		return "", nil
	}

	return "mode=ro&immutable=1", nil
}

// maxStoreBytes bounds each file of the CLI store copied for reading; the
// store holds a few logins and settings, well under a MiB.
const maxStoreBytes = 8 << 20

// copyStore copies the store at src and its -wal file into dir and returns
// the copy's path. A file over maxStoreBytes is an error.
func copyStore(src, dir string) (string, error) {
	dst := filepath.Join(dir, filepath.Base(src))

	for _, suffix := range []string{"", "-wal"} {
		raw, err := fsbound.ReadFile(src+suffix, maxStoreBytes)
		if err != nil {
			return "", fmt.Errorf("kiroapi: copy Kiro CLI store: %w", err)
		}

		if err := os.WriteFile(dst+suffix, raw, 0o600); err != nil {
			return "", fmt.Errorf("kiroapi: copy Kiro CLI store: %w", err)
		}
	}

	return dst, nil
}

// The CLI store's key-value tables.
const (
	authTable  = "auth_kv"
	stateTable = "state"
)

// boundedValue returns the value under key in table (authTable or
// stateTable), "" when the row is absent, and an error when the value
// exceeds maxTokenBytes or the table is missing. The length is checked in
// SQL, so an oversized value is never loaded.
func boundedValue(ctx context.Context, db *sql.DB, table, key string) (string, error) {
	var (
		n   int64
		raw sql.NullString
	)

	query := "SELECT length(CAST(value AS BLOB)), CASE WHEN length(CAST(value AS BLOB)) <= ? THEN value END FROM " +
		table + " WHERE key = ?"

	err := db.QueryRowContext(ctx, query, maxTokenBytes, key).Scan(&n, &raw)

	switch {
	case errors.Is(err, sql.ErrNoRows):
		return "", nil
	case err != nil:
		return "", fmt.Errorf("kiroapi: read Kiro CLI store: %w", err)
	case n > maxTokenBytes:
		return "", fmt.Errorf("kiroapi: Kiro CLI value %s is %d bytes, over the %d-byte limit", key, n, maxTokenBytes)
	}

	return raw.String, nil
}

// ideToken is the IDE's kiro-auth-token.json.
type ideToken struct {
	AccessToken string `json:"accessToken"`
	ExpiresAt   string `json:"expiresAt"`
	ProfileARN  string `json:"profileArn"`
}

// readIDEFile returns the IDE's login; fallbackProfile fills a missing ARN.
func readIDEFile(path, fallbackProfile string) (Token, error) {
	raw, err := fsbound.ReadFile(path, maxTokenBytes)
	if err != nil {
		return Token{}, fmt.Errorf("kiroapi: Kiro IDE login: %w", err)
	}

	var v ideToken
	if err = json.Unmarshal(raw, &v); err != nil {
		return Token{}, fmt.Errorf("kiroapi: Kiro IDE login has an unexpected format: %w", err)
	}

	if v.AccessToken == "" {
		return Token{}, errors.New("kiroapi: Kiro IDE login lacks accessToken")
	}

	tok := Token{Access: v.AccessToken, Source: SourceIDE}

	if v.ExpiresAt != "" {
		if tok.Expires, err = time.Parse(time.RFC3339Nano, v.ExpiresAt); err != nil {
			return Token{}, fmt.Errorf("kiroapi: Kiro IDE login: expiresAt: %w", err)
		}
	}

	arn := v.ProfileARN
	if arn == "" {
		arn = fallbackProfile
	}

	return withProfile(tok, arn)
}

// withProfile sets the profile and the region it names
// (arn:aws:codewhisperer:<region>:<account>:profile/<id>).
func withProfile(t Token, arn string) (Token, error) {
	if arn == "" {
		return Token{}, fmt.Errorf("kiroapi: login from %s has no Kiro profile", t.Source)
	}

	parts := strings.Split(arn, ":")
	if len(parts) < 6 || parts[0] != "arn" || !validRegion(parts[3]) {
		return Token{}, fmt.Errorf("kiroapi: login from %s has an unexpected profile ARN", t.Source)
	}

	t.ProfileARN, t.Region = arn, parts[3]

	return t, nil
}

// validRegion accepts AWS region names such as us-east-1, which also keeps
// the endpoint host well formed.
func validRegion(r string) bool {
	if r == "" || len(r) > 32 {
		return false
	}

	for _, c := range r {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}

	return true
}
