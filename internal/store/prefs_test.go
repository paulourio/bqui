package store

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestParseBytes(t *testing.T) {
	cases := map[string]int64{
		"": 0, "1024": 1024, "10 GB": 10e9, "1.5TiB": 3 << 39, "500mb": 500e6, "2 KiB": 2048, "7b": 7,
		"9223372036854774784 B": 9223372036854774784,
	}

	for in, want := range cases {
		if got, err := ParseBytes(in); err != nil || got != want {
			t.Errorf("ParseBytes(%q) = %d, %v; want %d", in, got, err, want)
		}
	}

	for _, bad := range []string{
		"ten", "-1 GB", "1e400", "GB",
		"9223372036854775807 B", "9223372036854775808 B", "8388608 TiB", "1e308 TiB",
	} {
		if _, err := ParseBytes(bad); err == nil {
			t.Errorf("ParseBytes(%q) succeeded", bad)
		}
	}

	if FormatBytes(10e9) != "10 GB" || FormatBytes(1.5e12) != "1.5 TB" || FormatBytes(512) != "512 B" {
		t.Errorf("format = %s %s %s", FormatBytes(10e9), FormatBytes(1.5e12), FormatBytes(512))
	}
}

func TestPreferencesRoundTrip(t *testing.T) {
	text := PreferenceText{Location: " EU ", DefaultDataset: "p.d"}

	p, err := text.Parse(Preferences{})
	if err != nil {
		t.Fatal(err)
	}

	if p.Location != "EU" || p.DefaultDataset != "p.d" {
		t.Fatalf("prefs = %+v", p)
	}

	back, err := p.Text().Parse(p)
	if err != nil || back != p {
		t.Errorf("round trip = %+v %v", back, err)
	}

	for _, bad := range []PreferenceText{
		{DefaultDataset: "nodot"},
		{DefaultDataset: "a.b.c"},
		{DefaultDataset: "p . d"},
		{DefaultDataset: "p\td"},
		{DefaultDataset: "p:d.t"},
		{DefaultDataset: ".d"},
		{DefaultDataset: "p."},
	} {
		if _, perr := bad.Parse(Preferences{}); perr == nil {
			t.Errorf("%+v parsed", bad)
		}
	}

	for _, ds := range []string{"example.com:proj.d", "example.com:proj:d", "p:d"} {
		parsed, derr := (PreferenceText{DefaultDataset: ds}).Parse(Preferences{})
		if derr != nil || parsed.DefaultDataset != ds {
			t.Errorf("PreferenceText{DefaultDataset:%q}.Parse() = (%+v, %v)", ds, parsed, derr)
		}
	}
}

// A settings file from before the limits moved keeps them until the
// migration clears them, and saving the preferences in between keeps them.
func TestLegacyLimitsWaitForTheMigration(t *testing.T) {
	var s Settings
	if err := json.Unmarshal([]byte(`{"preferences":{"location":"EU","maxBytesBilled":10000000000,"costWarningUSD":1.5,"maxSpillBytes":20000000000}}`), &s); err != nil {
		t.Fatal(err)
	}

	want := LegacyLimits{MaxBytesBilled: 10e9, CostWarningUSD: 1.5, MaxSpillBytes: 20e9}
	if s.Prefs.Legacy() != want {
		t.Fatalf("legacy = %+v, want %+v", s.Prefs.Legacy(), want)
	}

	saved, err := (PreferenceText{Location: "US"}).Parse(s.Prefs)
	if err != nil || saved.Location != "US" || saved.Legacy() != want {
		t.Fatalf("saving the text dropped the legacy limits: %+v %v", saved, err)
	}

	moved := saved.Moved()
	if moved.Legacy() != (LegacyLimits{}) || moved.Location != "US" {
		t.Fatalf("moved = %+v", moved)
	}

	out, err := json.Marshal(moved)
	if err != nil {
		t.Fatal(err)
	}

	if strings.Contains(string(out), "Bytes") || strings.Contains(string(out), "costWarning") || strings.Contains(string(out), "maxSpill") {
		t.Errorf("cleared limits are still written: %s", out)
	}
}

func TestToggleStarPersists(t *testing.T) {
	s := &Settings{}

	if !s.ToggleStar("p", "b") || !s.ToggleStar("p", "a") || len(s.Starred) != 2 || s.Starred[0] != "p.a" {
		t.Fatalf("starred = %v", s.Starred)
	}

	if s.ToggleStar("p", "b") || len(s.Starred) != 1 {
		t.Fatalf("unstar = %v", s.Starred)
	}

	path := t.TempDir() + "/settings.json"
	s.StarredOnly = true

	if err := s.Save(path); err != nil {
		t.Fatal(err)
	}

	back, err := LoadSettings(path)
	if err != nil || len(back.Starred) != 1 || !back.StarredOnly {
		t.Errorf("reloaded = %+v %v", back, err)
	}
}
