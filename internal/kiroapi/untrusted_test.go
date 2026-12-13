package kiroapi

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

// TestCompleteRefusesRedirect: a 307 from the HTTPS endpoint to a plain
// HTTP server is not followed, so neither the bearer token nor the SQL
// leaves for the second server, and the reply is a protocol error.
func TestCompleteRefusesRedirect(t *testing.T) {
	var reached atomic.Int32

	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"completions":[{"content":"FROM leaked"}]}`))
	}))
	defer plain.Close()

	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL+"/capture", http.StatusTemporaryRedirect)
	}))
	defer tlsSrv.Close()

	c := NewClient()
	c.http.Transport = tlsSrv.Client().Transport
	c.endpoint = func(region string) string { return tlsSrv.URL + "/" + region + "/generatecompletions" }

	got, err := c.Complete(t.Context(), Token{Access: testSecret, ProfileARN: testARN, Region: "us-east-1", Source: SourceAPIKey},
		Request{Before: "SELECT salary FROM payroll"})
	if n := reached.Load(); n != 0 {
		t.Fatalf("the redirect target got %d requests", n)
	}

	var e *Error
	if !IsKind(err, KindProtocol) || !asError(err, &e) || e.Status != http.StatusTemporaryRedirect || got != nil {
		t.Fatalf("Complete = %v, %v; want a KindProtocol error with status 307", got, err)
	}
}

func asError(err error, e **Error) bool {
	var ok bool

	*e, ok = err.(*Error) //nolint:errorlint // Complete returns *Error unwrapped

	return ok
}

// TestCompleteRejectsUnexpectedOK: a 200 whose body is not JSON, or whose
// completions lack the content field, is a protocol error, not an empty
// answer. The Content-Type is not checked (the service is undocumented);
// an empty completion list stays a valid "nothing to suggest".
func TestCompleteRejectsUnexpectedOK(t *testing.T) {
	for _, tc := range []struct {
		name, body, ctype string
		wantErr           bool
	}{
		{"html", `<html><body>Sign in</body></html>`, "text/html; charset=utf-8", true},
		{"no content field", `{"completions":[{"newTextField":"SELECT 1"},{" completion ":"SELECT 2"}]}`, "text/html", true},
		{"control: one with content", `{"completions":[{"newTextField":"SELECT 1"},{"content":"SELECT 2"}]}`, "application/json", false},
		{"control: empty list", `{"completions":[]}`, "application/json", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _, _ := testClient(t, reply(http.StatusOK, tc.body, "Content-Type", tc.ctype))

			got, err := c.Complete(t.Context(), testToken, Request{Before: "SELECT "})
			if tc.wantErr {
				if !IsKind(err, KindProtocol) || got != nil {
					t.Fatalf("Complete = %+v, %v; want a KindProtocol error", got, err)
				}

				return
			}

			if err != nil {
				t.Fatalf("Complete: %v", err)
			}
		})
	}
}

// TestIDETokenWithoutExpiryIsLastResort: an IDE login without expiresAt
// may be stale, so it does not shadow KIRO_API_KEY; alone it is still
// returned (sent until the service's first 401), and it goes before a CLI
// login known to be expired. Control: a dated IDE login keeps its place
// before the API key.
func TestIDETokenWithoutExpiryIsLastResort(t *testing.T) {
	dir := t.TempDir()
	undated := filepath.Join(dir, "undated.json")
	dated := filepath.Join(dir, "dated.json")
	exp := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)

	for path, body := range map[string]string{
		undated: `{"accessToken":"ide-undated","profileArn":"` + testARN + `"}`,
		dated:   `{"accessToken":"ide-dated","expiresAt":"` + exp + `","profileArn":"` + testARN + `"}`,
	} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	expiredCLI := newStore(t, map[string]string{"kirocli:social:token": cliTokenJSON(t, time.Now().Add(-time.Hour), testARN)},
		map[string]string{profileStateKey: `{"arn":"` + testARN + `"}`})
	profileOnly := newStore(t, map[string]string{}, map[string]string{profileStateKey: `{"arn":"` + testARN + `"}`})

	for _, tc := range []struct {
		name string
		src  Sources
		want string
	}{
		{"API key wins", Sources{CLIStore: profileOnly, IDEFile: undated, APIKey: "key"}, "key"},
		{"alone", Sources{CLIStore: filepath.Join(dir, "missing.sqlite3"), IDEFile: undated}, "ide-undated"},
		{"before an expired CLI login", Sources{CLIStore: expiredCLI, IDEFile: undated}, "ide-undated"},
		{"control: dated", Sources{CLIStore: profileOnly, IDEFile: dated, APIKey: "key"}, "ide-dated"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tok, err := LoadToken(t.Context(), tc.src)
			if err != nil || tok.Access != tc.want {
				t.Fatalf("LoadToken = %q, %v; want %q", tok.Access, err, tc.want)
			}
		})
	}
}

// TestDefaultSourcesIgnoresRelativeXDG: a relative XDG_DATA_HOME is
// invalid per the XDG spec and falls back to ~/.local/share.
func TestDefaultSourcesIgnoresRelativeXDG(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("XDG_DATA_HOME applies off macOS")
	}

	home := t.TempDir()
	t.Setenv("HOME", home)

	for _, tc := range []struct{ xdg, want string }{
		{"relative/xdg", filepath.Join(home, ".local", "share", "kiro-cli", "data.sqlite3")},
		{"/abs/xdg", "/abs/xdg/kiro-cli/data.sqlite3"},
	} {
		t.Setenv("XDG_DATA_HOME", tc.xdg)

		src, err := DefaultSources()
		if err != nil || src.CLIStore != tc.want {
			t.Fatalf("XDG_DATA_HOME=%q: CLIStore = %q, %v; want %q", tc.xdg, src.CLIStore, err, tc.want)
		}
	}
}

// writeWALStore makes a CLI store in WAL mode whose newest login stays in
// the -wal file (the writer is left open, so nothing is checkpointed). It
// returns the store path and a function that closes the writer.
func writeWALStore(t *testing.T, dir string) (string, func()) {
	t.Helper()

	path := filepath.Join(dir, "data.sqlite3")

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}

	db.SetMaxOpenConns(1)

	val, _ := json.Marshal(map[string]string{
		"access_token": "wal-tok",
		"expires_at":   time.Now().UTC().Add(time.Hour).Format(time.RFC3339),
		"profile_arn":  testARN,
	})

	if _, err := db.Exec(`PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0;
		CREATE TABLE auth_kv (key TEXT PRIMARY KEY, value TEXT); CREATE TABLE state (key TEXT PRIMARY KEY, value TEXT)`); err != nil {
		t.Fatal(err)
	}

	if _, err := db.Exec(`INSERT INTO auth_kv VALUES (?, ?)`, "kirocli:social:token", string(val)); err != nil {
		t.Fatal(err)
	}

	return path, func() { _ = db.Close() }
}

func dirNames(t *testing.T, dir string) []string {
	t.Helper()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}

	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}

	return names
}

// TestCLIStoreReadLeavesKiroFolderAlone: reading the CLI store writes
// nothing into Kiro's folder, works when that folder is read-only, and
// still sees a login that sits only in the -wal file.
func TestCLIStoreReadLeavesKiroFolderAlone(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores folder permissions")
	}

	t.Run("wal", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "kiro cli")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}

		path, closeWriter := writeWALStore(t, dir)
		defer closeWriter()

		before := dirNames(t, dir)
		if !slices.Contains(before, "data.sqlite3-wal") {
			t.Fatalf("setup: no -wal file in %v", before)
		}

		if err := os.Chmod(dir, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

		tok, err := LoadToken(t.Context(), Sources{CLIStore: path})
		if err != nil || tok.Access != "wal-tok" {
			t.Fatalf("LoadToken = %v, %v; want the login from the -wal file", tok, err)
		}

		if after := dirNames(t, dir); !slices.Equal(before, after) {
			t.Fatalf("Kiro's folder changed: %v -> %v", before, after)
		}
	})

	t.Run("checkpointed", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "kiro cli")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}

		path, closeWriter := writeWALStore(t, dir)
		closeWriter() // the last close checkpoints and removes -wal and -shm

		before := dirNames(t, dir)
		if len(before) != 1 {
			t.Fatalf("setup: %v", before)
		}

		if err := os.Chmod(dir, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

		tok, err := LoadToken(t.Context(), Sources{CLIStore: path})
		if err != nil || tok.Access != "wal-tok" {
			t.Fatalf("LoadToken = %v, %v", tok, err)
		}

		if after := dirNames(t, dir); !slices.Equal(before, after) {
			t.Fatalf("Kiro's folder changed: %v -> %v", before, after)
		}
	})
}

// TestCLIStoreReadsLargeLog: a store whose -wal is larger than a few MiB,
// as Kiro's conversations make it, still yields its login. The log is
// padded past its frames, which SQLite ignores.
func TestCLIStoreReadsLargeLog(t *testing.T) {
	path, closeWriter := writeWALStore(t, t.TempDir())
	defer closeWriter()

	if err := os.Truncate(path+"-wal", 9<<20); err != nil {
		t.Fatal(err)
	}

	if tok, err := LoadToken(t.Context(), Sources{CLIStore: path}); err != nil || tok.Access != "wal-tok" {
		t.Fatalf("9 MiB log: %v, %v", tok, err)
	}
}

// TestLoadTokenSkipsUnreadableCLIStore: a CLI store bqui cannot read does
// not hide the IDE login. Control: a missing store is skipped as before.
func TestLoadTokenSkipsUnreadableCLIStore(t *testing.T) {
	dir := t.TempDir()
	ide := filepath.Join(dir, "kiro-auth-token.json")
	exp := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)

	if err := os.WriteFile(ide, []byte(`{"accessToken":"ide-tok","expiresAt":"`+exp+`","profileArn":"`+testARN+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	broken := filepath.Join(dir, "data.sqlite3")
	if err := os.WriteFile(broken, []byte("not a database, just text that is long enough to have a header"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, store := range []string{broken, filepath.Join(dir, "missing.sqlite3")} {
		if tok, err := LoadToken(t.Context(), Sources{CLIStore: store, IDEFile: ide}); err != nil || tok.Access != "ide-tok" {
			t.Fatalf("store %s: %v, %v", filepath.Base(store), tok, err)
		}
	}
}
