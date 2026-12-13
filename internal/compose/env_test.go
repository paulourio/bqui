package compose

import (
	"slices"
	"testing"
)

// TestAgentEnvDropsCredentials: the built-in agents do not inherit cloud
// and forge credentials, but keep their own documented keys and every
// other variable; a custom agent keeps the whole environment.
func TestAgentEnvDropsCredentials(t *testing.T) {
	base := []string{
		"HOME=/home/u", "LANG=en_US.UTF-8", "HTTPS_PROXY=http://proxy:3128", "PATH=/usr/bin",
		"AWS_SECRET_ACCESS_KEY=s", "AWS_PROFILE=p", "AZURE_CLIENT_SECRET=s", "CLOUDSDK_CONFIG=/c",
		"GOOGLE_APPLICATION_CREDENTIALS=/k.json", "GH_TOKEN=t", "GITHUB_TOKEN=t",
		"ANTHROPIC_API_KEY=k", "OPENAI_API_KEY=k", "CODEX_API_KEY=k", "KIRO_API_KEY=k", "GEMINI_API_KEY=k", "GOOGLE_API_KEY=k",
		"GOOGLE_CLOUD_PROJECT=proj",
	}
	creds := []string{
		"AWS_SECRET_ACCESS_KEY", "AWS_PROFILE", "AZURE_CLIENT_SECRET", "CLOUDSDK_CONFIG",
		"GOOGLE_APPLICATION_CREDENTIALS", "GH_TOKEN", "GITHUB_TOKEN", "ANTHROPIC_API_KEY",
	}
	keys := []string{"OPENAI_API_KEY", "CODEX_API_KEY", "KIRO_API_KEY", "GEMINI_API_KEY", "GOOGLE_API_KEY"}
	plain := []string{"HOME", "LANG", "HTTPS_PROXY", "GOOGLE_CLOUD_PROJECT"}

	for _, tc := range []struct {
		name string
		kind Kind
		keep []string // own keys that pass through
	}{
		{"codex", KindCodex, []string{"OPENAI_API_KEY", "CODEX_API_KEY"}},
		{"kiro", KindKiro, []string{"KIRO_API_KEY"}},
		{"antigravity", KindAntigravity, []string{"GEMINI_API_KEY", "GOOGLE_API_KEY", "GOOGLE_APPLICATION_CREDENTIALS", "CLOUDSDK_CONFIG"}},
		{"custom", KindOther, append(slices.Clone(keys), creds...)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := agentEnv(tc.kind, base, []string{"HOME=/iso"}, "/bin")

			has := func(name string) bool {
				return slices.ContainsFunc(env, func(kv string) bool { return len(kv) > len(name) && kv[:len(name)+1] == name+"=" })
			}

			for _, name := range append(append(slices.Clone(creds), keys...), plain...) {
				want := slices.Contains(plain, name) || slices.Contains(tc.keep, name)
				if has(name) != want {
					t.Errorf("%s: has %s = %v, want %v", tc.name, name, has(name), want)
				}
			}

			if !slices.Contains(env, "HOME=/iso") || !slices.Contains(env, "PATH=/bin") || slices.Contains(env, "HOME=/home/u") {
				t.Errorf("set or PATH not applied: %q", env)
			}
		})
	}
}

// TestOverriddenBuiltinCommandIsFiltered: the filter follows the agent,
// not its command, so a built-in agent run through the user's own command
// still drops credentials; a custom agent keeps them.
func TestOverriddenBuiltinCommandIsFiltered(t *testing.T) {
	t.Setenv("AWS_SECRET_ACCESS_KEY", "s")

	for _, tc := range []struct {
		kind Kind
		want bool
	}{{KindAntigravity, false}, {KindOther, true}} {
		p := Profile{Key: "x", Name: "x", Kind: tc.kind, Command: []string{"/opt/wrapped/agy-wrapper", "acp"}}

		l, err := Prepare(p, "/opt/wrapped/agy-wrapper", t.TempDir(), Briefs{})
		if err != nil {
			t.Fatal(err)
		}

		if got := slices.Contains(l.Command.Env, "AWS_SECRET_ACCESS_KEY=s"); got != tc.want {
			t.Errorf("kind %d: credential passed = %v, want %v", tc.kind, got, tc.want)
		}
	}
}
