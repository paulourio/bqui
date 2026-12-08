package store

import (
	"errors"
	"math"
	"strconv"
	"strings"
)

// Preferences are the query settings the app keeps itself. The byte limit,
// the cost warning and the spill limit live in the bqlang user file.
type Preferences struct {
	// Location runs queries in a location ("" = automatic).
	Location string `json:"location,omitempty"`
	// DefaultDataset ("project.dataset") resolves unqualified table names.
	DefaultDataset string `json:"defaultDataset,omitempty"`

	legacyLimits
}

// legacyLimits are the limits settings.json held before they moved to the
// bqlang user file. The JSON keeps their names so an older file still
// decodes; the migration reads them once and clears them, and nothing
// else reads or writes them.
type legacyLimits struct {
	MaxBytesBilled int64   `json:"maxBytesBilled,omitempty"`
	CostWarningUSD float64 `json:"costWarningUSD,omitempty"`
	MaxSpillBytes  int64   `json:"maxSpillBytes,omitempty"`
}

// LegacyLimits are the limits that still await the move to the user file.
type LegacyLimits struct {
	MaxBytesBilled int64
	CostWarningUSD float64
	MaxSpillBytes  int64
}

// Legacy returns the limits still held in settings.json; the zero value
// once they have moved.
func (p Preferences) Legacy() LegacyLimits {
	return LegacyLimits(p.legacyLimits)
}

// Moved returns p with the legacy limits cleared, after the migration has
// written them to the user file.
func (p Preferences) Moved() Preferences {
	p.legacyLimits = legacyLimits{}

	return p
}

// PreferenceText is Preferences as the user types them.
type PreferenceText struct {
	Location, DefaultDataset string
}

// Text formats preferences for editing.
func (p Preferences) Text() PreferenceText {
	return PreferenceText{Location: p.Location, DefaultDataset: p.DefaultDataset}
}

// Parse validates typed preferences over current, which keeps any legacy
// limit still waiting for the migration. Errors name the field.
func (t PreferenceText) Parse(current Preferences) (Preferences, error) {
	p := Preferences{legacyLimits: current.legacyLimits}

	p.Location = strings.TrimSpace(t.Location)
	p.DefaultDataset = strings.TrimSpace(t.DefaultDataset)
	if p.DefaultDataset != "" {
		if !validDefaultDataset(p.DefaultDataset) {
			return p, errors.New("default dataset: use project.dataset")
		}
	}

	return p, nil
}

// validDefaultDataset checks a "project.dataset" or "project:dataset" reference
// (including domain-scoped projects such as "example.com:proj.dataset" and
// "example.com:proj:dataset") without internal whitespace.
func validDefaultDataset(s string) bool {
	if s == "" || strings.ContainsAny(s, " \t\r\n`") {
		return false
	}

	var proj, ds string

	switch {
	case strings.Contains(s, ":"):
		i := strings.LastIndex(s, ":")
		prefix, rest := s[:i], s[i+1:]

		if strings.Contains(prefix, ".") && strings.Count(rest, ".") == 1 {
			j := strings.LastIndex(s, ".")
			proj, ds = s[:j], s[j+1:]
		} else {
			proj, ds = prefix, rest
		}
	case strings.Count(s, ".") == 1:
		proj, ds, _ = strings.Cut(s, ".")
	default:
		return false
	}

	return proj != "" && ds != "" && !strings.Contains(ds, ".")
}

var byteUnits = []struct {
	suffix string
	scale  float64
}{
	{"tib", 1 << 40},
	{"tb", 1e12},
	{"gib", 1 << 30},
	{"gb", 1e9},
	{"mib", 1 << 20},
	{"mb", 1e6},
	{"kib", 1 << 10},
	{"kb", 1e3},
	{"b", 1},
}

// ParseBytes parses sizes like "10 GB", "1.5TiB", "500mb" or "1024" ("" =
// 0). Decimal units are powers of 1000, binary units powers of 1024.
func ParseBytes(s string) (int64, error) {
	s = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(s), " ", ""))
	if s == "" {
		return 0, nil
	}

	scale := 1.0

	for _, u := range byteUnits {
		if num, ok := strings.CutSuffix(s, u.suffix); ok {
			s, scale = num, u.scale

			break
		}
	}

	v, err := strconv.ParseFloat(s, 64)
	if err != nil || v < 0 || math.IsInf(v, 0) || math.IsNaN(v) {
		return 0, errors.New("enter a size like 10 GB")
	}

	const maxInt64Float = 0x1p63 // float64(math.MaxInt64) rounds up to 2^63

	n := v * scale
	if math.IsInf(n, 0) || math.IsNaN(n) || n >= maxInt64Float {
		return 0, errors.New("size is too large")
	}

	return int64(n), nil
}

// FormatBytes formats a size with the largest exact-ish decimal unit
// ("10 GB", "1.5 TB", "512 B").
func FormatBytes(n int64) string {
	for _, u := range []struct {
		name  string
		scale float64
	}{{"TB", 1e12}, {"GB", 1e9}, {"MB", 1e6}, {"KB", 1e3}} {
		if float64(n) >= u.scale {
			return strconv.FormatFloat(float64(n)/u.scale, 'f', -1, 64) + " " + u.name
		}
	}

	return strconv.FormatInt(n, 10) + " B"
}
