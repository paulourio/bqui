package compose

import (
	"slices"
	"strings"
)

// credentialEnv lists the variables the built-in agents do not inherit
// from bqui: cloud and forge credentials an agent has no use for
// (docs/compose.md, Isolation from the user's setup). A custom agent
// keeps the whole environment, since the user wrote its command.
var credentialEnv = struct {
	prefixes, names, suffixes []string
	// keep holds each kind's own documented keys, which pass through.
	keep map[Kind][]string
}{
	prefixes: []string{"AWS_", "AZURE_", "CLOUDSDK_"},
	names:    []string{"GOOGLE_APPLICATION_CREDENTIALS", "GH_TOKEN", "GITHUB_TOKEN"},
	suffixes: []string{"_API_KEY"},
	keep: map[Kind][]string{
		KindCodex: {"CODEX_API_KEY", "OPENAI_API_KEY"},
		KindKiro:  {"KIRO_API_KEY"},
		// Antigravity's Vertex AI and Agent Platform logins read Google's.
		KindAntigravity: {"GEMINI_API_KEY", "GOOGLE_API_KEY", "GOOGLE_APPLICATION_CREDENTIALS", "CLOUDSDK_CONFIG"},
	},
}

// isCredential reports whether name is dropped from kind's environment.
func isCredential(kind Kind, name string) bool {
	if kind == KindOther || slices.Contains(credentialEnv.keep[kind], name) {
		return false
	}

	return slices.Contains(credentialEnv.names, name) ||
		slices.ContainsFunc(credentialEnv.prefixes, func(p string) bool { return strings.HasPrefix(name, p) }) ||
		slices.ContainsFunc(credentialEnv.suffixes, func(s string) bool { return strings.HasSuffix(name, s) })
}

// agentEnv is base (bqui's environment) for an agent of kind: credentials
// dropped (isCredential), set's variables and PATH replaced. A variable
// set to "" is removed.
func agentEnv(kind Kind, base, set []string, path string) []string {
	set = append(slices.Clone(set), "PATH="+path)
	env := make([]string, 0, len(base)+len(set))

	for _, kv := range set {
		if !strings.HasSuffix(kv, "=") {
			env = append(env, kv)
		}
	}

	for _, kv := range base {
		name, _, _ := strings.Cut(kv, "=")
		if isCredential(kind, name) {
			continue
		}

		if !slices.ContainsFunc(set, func(s string) bool { return strings.HasPrefix(s, name+"=") }) {
			env = append(env, kv)
		}
	}

	return env
}
