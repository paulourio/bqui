package kiroapi

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReproLoadTokenExpiredCLIShadowsValidIDEAndAPIKey(t *testing.T) {
	dir := t.TempDir()
	cliPath := filepath.Join(dir, "data.sqlite3")

	db, err := sql.Open("sqlite", cliPath)
	if err != nil {
		t.Fatal(err)
	}

	if _, err = db.Exec(`CREATE TABLE auth_kv (key TEXT PRIMARY KEY, value TEXT); CREATE TABLE state (key TEXT PRIMARY KEY, value TEXT);`); err != nil {
		t.Fatal(err)
	}

	arn := "arn:aws:codewhisperer:us-east-1:123456789012:profile/ABCD"
	expired := time.Now().UTC().Add(-2 * time.Hour).Format(time.RFC3339)
	cliJSON, _ := json.Marshal(map[string]string{
		"access_token": "expired-cli-tok",
		"expires_at":   expired,
		"profile_arn":  arn,
	})

	if _, err = db.Exec(`INSERT INTO auth_kv (key, value) VALUES (?, ?)`, "kirocli:social:token", string(cliJSON)); err != nil {
		t.Fatal(err)
	}

	if _, err = db.Exec(`INSERT INTO state (key, value) VALUES (?, ?)`, "api.codewhisperer.profile", `{"arn":"`+arn+`"}`); err != nil {
		t.Fatal(err)
	}

	_ = db.Close()

	idePath := filepath.Join(dir, "kiro-auth-token.json")
	fresh := time.Now().UTC().Add(55 * time.Minute).Format(time.RFC3339)
	ideJSON, _ := json.Marshal(map[string]string{
		"accessToken": "fresh-ide-tok",
		"expiresAt":   fresh,
		"profileArn":  arn,
	})

	if err = os.WriteFile(idePath, ideJSON, 0o600); err != nil {
		t.Fatal(err)
	}

	tok, err := LoadToken(t.Context(), Sources{
		CLIStore: cliPath,
		IDEFile:  idePath,
		APIKey:   "valid-api-key",
	})
	if err != nil {
		t.Fatalf("LoadToken error: %v", err)
	}

	if !tok.Usable(time.Now(), time.Minute) {
		t.Fatalf("EXPIRED TOKEN SHADOWING REPRODUCED: LoadToken returned unusable expired token from %s (expires=%s) even though IDEFile had fresh token (%s) and APIKey was set",
			tok.Source, tok.Expires.Format(time.RFC3339), fresh)
	}
}

func TestReproReadCLIStoreRelativePath(t *testing.T) {
	dir := t.TempDir()

	sub := filepath.Join(dir, "sub")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}

	cliPath := filepath.Join(sub, "data.sqlite3")

	db, err := sql.Open("sqlite", cliPath)
	if err != nil {
		t.Fatal(err)
	}

	if _, err = db.Exec(`CREATE TABLE auth_kv (key TEXT PRIMARY KEY, value TEXT); CREATE TABLE state (key TEXT PRIMARY KEY, value TEXT);`); err != nil {
		t.Fatal(err)
	}

	arn := "arn:aws:codewhisperer:us-east-1:123456789012:profile/ABCD"
	fresh := time.Now().UTC().Add(55 * time.Minute).Format(time.RFC3339)
	cliJSON, _ := json.Marshal(map[string]string{
		"access_token": "cli-tok",
		"expires_at":   fresh,
		"profile_arn":  arn,
	})

	if _, err = db.Exec(`INSERT INTO auth_kv (key, value) VALUES (?, ?)`, "kirocli:social:token", string(cliJSON)); err != nil {
		t.Fatal(err)
	}

	_ = db.Close()

	t.Chdir(dir)

	tok, err := LoadToken(t.Context(), Sources{CLIStore: filepath.Join("sub", "data.sqlite3")})
	if err != nil {
		t.Fatalf("RELATIVE PATH BUG REPRODUCED: LoadToken failed on valid relative CLIStore path: %v", err)
	}

	t.Logf("Relative path succeeded: %v", tok)
}
