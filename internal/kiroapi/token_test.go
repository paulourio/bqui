package kiroapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	testARN    = "arn:aws:codewhisperer:us-east-1:000000000000:profile/TESTPROFILE"
	testSecret = "SECRET-ACCESS-TOKEN-must-never-appear"
)

// newStore creates a CLI store with the given auth_kv and state rows.
// A nil map skips that table.
func newStore(t *testing.T, auth, state map[string]string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "data.sqlite3")

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	for table, rows := range map[string]map[string]string{authTable: auth, stateTable: state} {
		if rows == nil {
			continue
		}

		if _, err := db.Exec("CREATE TABLE " + table + " (key TEXT PRIMARY KEY, value TEXT)"); err != nil {
			t.Fatal(err)
		}

		for k, v := range rows {
			if _, err := db.Exec("INSERT INTO "+table+" (key, value) VALUES (?, ?)", k, v); err != nil {
				t.Fatal(err)
			}
		}
	}

	return path
}

func cliTokenJSON(t *testing.T, expires time.Time, arn string) string {
	t.Helper()

	b, err := json.Marshal(map[string]string{
		"access_token": testSecret, "expires_at": expires.Format(time.RFC3339Nano),
		"refresh_token": "REFRESH", "provider": "google", "profile_arn": arn,
	})
	if err != nil {
		t.Fatal(err)
	}

	return string(b)
}

func profileJSON(arn string) string { return fmt.Sprintf(`{"arn":%q,"profile_name":"Default"}`, arn) }

func TestLoadTokenCLIStore(t *testing.T) {
	exp := time.Date(2026, 11, 29, 2, 44, 9, 58271198, time.UTC)

	cases := map[string]struct {
		auth, state map[string]string
		wantARN     string
	}{
		"social token with its own profile": {
			auth:    map[string]string{"kirocli:social:token": cliTokenJSON(t, exp, testARN)},
			state:   map[string]string{},
			wantARN: testARN,
		},
		"profile from the state table": {
			auth:    map[string]string{"kirocli:social:token": cliTokenJSON(t, exp, "")},
			state:   map[string]string{profileStateKey: profileJSON(testARN)},
			wantARN: testARN,
		},
		"identity-center login": {
			auth:    map[string]string{"kirocli:odic:token": cliTokenJSON(t, exp, testARN)},
			state:   map[string]string{},
			wantARN: testARN,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			tok, err := LoadToken(t.Context(), Sources{CLIStore: newStore(t, tc.auth, tc.state)})
			if err != nil {
				t.Fatal(err)
			}

			if tok.Access != testSecret || tok.ProfileARN != tc.wantARN || tok.Region != "us-east-1" ||
				tok.Source != SourceCLI || !tok.Expires.Equal(exp) {
				t.Fatalf("got %s (%s)", tok, tok.ProfileARN)
			}
		})
	}
}

func TestLoadTokenFailures(t *testing.T) {
	exp := time.Now().Add(time.Hour)

	cases := map[string]struct {
		src  func(t *testing.T) Sources
		want string
	}{
		"no profile anywhere": {
			src: func(t *testing.T) Sources {
				return Sources{CLIStore: newStore(t, map[string]string{"kirocli:social:token": cliTokenJSON(t, exp, "")}, map[string]string{})}
			},
			want: "no Kiro profile",
		},
		"malformed token JSON": {
			src: func(t *testing.T) Sources {
				return Sources{CLIStore: newStore(t, map[string]string{"kirocli:social:token": "{" + testSecret}, map[string]string{})}
			},
			want: "unexpected format",
		},
		"token without expiry": {
			src: func(t *testing.T) Sources {
				return Sources{CLIStore: newStore(t, map[string]string{"kirocli:social:token": `{"access_token":"` + testSecret + `"}`}, map[string]string{})}
			},
			want: "lacks access_token or expires_at",
		},
		"store without auth_kv": {
			src: func(t *testing.T) Sources {
				return Sources{CLIStore: newStore(t, nil, map[string]string{})}
			},
			want: "read Kiro CLI store",
		},
		"profile with a bad region": {
			src: func(t *testing.T) Sources {
				arn := "arn:aws:codewhisperer:evil.example/x:0:profile/P"

				return Sources{CLIStore: newStore(t, map[string]string{"kirocli:social:token": cliTokenJSON(t, exp, arn)}, map[string]string{})}
			},
			want: "unexpected profile ARN",
		},
		"API key without a profile": {
			src: func(t *testing.T) Sources {
				return Sources{CLIStore: filepath.Join(t.TempDir(), "missing.sqlite3"), APIKey: testSecret}
			},
			want: "no Kiro profile was found",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := LoadToken(t.Context(), tc.src(t))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}

			if strings.Contains(err.Error(), testSecret) {
				t.Fatalf("error leaks the token: %v", err)
			}
		})
	}
}

func TestLoadTokenFallbacks(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing")
	exp := time.Now().Add(time.Hour).UTC()

	ide := filepath.Join(dir, "kiro-auth-token.json")
	if err := os.WriteFile(ide, fmt.Appendf(nil, `{"accessToken":%q,"expiresAt":%q,"profileArn":%q}`,
		testSecret, exp.Format(time.RFC3339), testARN), 0o600); err != nil {
		t.Fatal(err)
	}

	tok, err := LoadToken(t.Context(), Sources{CLIStore: missing, IDEFile: ide})
	if err != nil || tok.Source != SourceIDE || tok.ProfileARN != testARN {
		t.Fatalf("IDE file: %v, %v", tok, err)
	}

	// A logged-out CLI store still supplies the profile for an API key.
	store := newStore(t, map[string]string{}, map[string]string{profileStateKey: profileJSON(testARN)})

	tok, err = LoadToken(t.Context(), Sources{CLIStore: store, IDEFile: missing, APIKey: "KEY"})
	if err != nil || tok.Source != SourceAPIKey || tok.Access != "KEY" || !tok.Expires.IsZero() {
		t.Fatalf("API key: %v, %v", tok, err)
	}

	// Nothing at all.
	if _, err := LoadToken(t.Context(), Sources{CLIStore: missing, IDEFile: missing}); !errors.Is(err, ErrNoLogin) {
		t.Fatalf("no login: err = %v", err)
	}
}

func TestLoadTokenValueBound(t *testing.T) {
	base := cliTokenJSON(t, time.Now().Add(time.Hour), testARN)

	// JSON allows trailing whitespace, so padding keeps the value valid.
	pad := func(n int) string { return base + strings.Repeat(" ", n-len(base)) }

	if _, err := LoadToken(t.Context(), Sources{CLIStore: newStore(t,
		map[string]string{"kirocli:social:token": pad(maxTokenBytes)}, map[string]string{})}); err != nil {
		t.Fatalf("value at the limit: %v", err)
	}

	_, err := LoadToken(t.Context(), Sources{CLIStore: newStore(t,
		map[string]string{"kirocli:social:token": pad(maxTokenBytes + 1)}, map[string]string{})})
	if err == nil || !strings.Contains(err.Error(), "over the 65536-byte limit") {
		t.Fatalf("value over the limit: err = %v", err)
	}
}

func TestLoadTokenLockedStore(t *testing.T) {
	store := newStore(t, map[string]string{"kirocli:social:token": cliTokenJSON(t, time.Now().Add(time.Hour), testARN)}, map[string]string{})

	db, err := sql.Open("sqlite", store)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	if _, err = conn.ExecContext(t.Context(), "BEGIN EXCLUSIVE"); err != nil {
		t.Fatal(err)
	}

	start := time.Now()

	_, err = LoadToken(t.Context(), Sources{CLIStore: store})
	if err == nil {
		t.Fatal("read succeeded under an exclusive lock")
	}

	if d := time.Since(start); d < time.Duration(busyTimeoutMS/2)*time.Millisecond || d > 5*time.Second {
		t.Fatalf("gave up after %v, want about %d ms", d, busyTimeoutMS)
	}

	if _, err := conn.ExecContext(context.Background(), "ROLLBACK"); err != nil {
		t.Fatal(err)
	}

	if _, err := LoadToken(t.Context(), Sources{CLIStore: store}); err != nil {
		t.Fatalf("after the lock: %v", err)
	}
}

func TestTokenNeverPrints(t *testing.T) {
	tok := Token{Access: testSecret, Region: "us-east-1", Source: SourceCLI}

	for _, s := range []string{tok.String(), fmt.Sprintf("%v", tok), fmt.Sprintf("%+v", tok), fmt.Sprintf("%#v", tok)} {
		if strings.Contains(s, testSecret) {
			t.Fatalf("token printed: %s", s)
		}
	}
}

func TestTokenUsable(t *testing.T) {
	now := time.Date(2026, 11, 29, 2, 0, 0, 0, time.UTC)
	tok := Token{Access: "x", Expires: now.Add(5 * time.Minute)}

	if !tok.Usable(now, 5*time.Minute-time.Nanosecond) {
		t.Fatal("unusable just inside the margin")
	}

	if tok.Usable(now, 5*time.Minute) {
		t.Fatal("usable at the margin")
	}

	if !(Token{Access: "key", Source: SourceAPIKey}).Usable(now, time.Hour) {
		t.Fatal("an API key never expires")
	}
}
