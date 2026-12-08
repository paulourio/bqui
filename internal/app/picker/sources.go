package picker

// DefaultSources are the Telescope sources enabled before the user toggles any
// source checkbox. Query snapshots stay off until opted in.
const DefaultSources = Catalog | Queries | Jobs

// SourceInfo describes one selectable Telescope source in UI order.
type SourceInfo struct {
	ID             string // stable key in saved state ("catalog", "queries", …)
	Label          string // checkbox label ("Catalog", "Queries", …)
	Bit            Source
	DefaultEnabled bool
}

// SourceList is the canonical list of selectable Telescope sources in UI
// display order.
var SourceList = []SourceInfo{
	{ID: "catalog", Label: "Catalog", Bit: Catalog, DefaultEnabled: true},
	{ID: "queries", Label: "Queries", Bit: Queries, DefaultEnabled: true},
	{ID: "jobs", Label: "Jobs", Bit: Jobs, DefaultEnabled: true},
	{ID: "snapshots", Label: "Query Snapshot", Bit: Snapshots, DefaultEnabled: false},
}

// SourceOverrides returns the per-source overrides relative to DefaultSources,
// or nil when mask matches DefaultSources.
func SourceOverrides(mask Source) map[string]bool {
	var out map[string]bool
	for _, s := range SourceList {
		enabled := mask&s.Bit != 0
		if enabled == s.DefaultEnabled {
			continue
		}

		if out == nil {
			out = make(map[string]bool, len(SourceList))
		}

		out[s.ID] = enabled
	}

	return out
}

// SourcesFromOverrides applies saved source overrides onto DefaultSources.
// Unknown IDs are ignored so future or hand-edited state degrades cleanly.
func SourcesFromOverrides(overrides map[string]bool) Source {
	mask := DefaultSources
	for _, s := range SourceList {
		on, ok := overrides[s.ID]
		if !ok {
			continue
		}

		if on {
			mask |= s.Bit
		} else {
			mask &^= s.Bit
		}
	}

	return mask
}
