package picker

import (
	"maps"
	"testing"
)

func TestSourceListCoversAllSources(t *testing.T) {
	var all, defaults Source
	seenIDs := make(map[string]bool, len(SourceList))
	seenLabels := make(map[string]bool, len(SourceList))

	for _, s := range SourceList {
		if s.ID == "" || s.Label == "" || s.Bit == 0 {
			t.Fatalf("invalid source entry: %+v", s)
		}
		if seenIDs[s.ID] {
			t.Errorf("duplicate source ID %q", s.ID)
		}
		if seenLabels[s.Label] {
			t.Errorf("duplicate source Label %q", s.Label)
		}
		if all&s.Bit != 0 {
			t.Errorf("overlapping source bit %v", s.Bit)
		}
		seenIDs[s.ID] = true
		seenLabels[s.Label] = true
		all |= s.Bit
		if s.DefaultEnabled {
			defaults |= s.Bit
		}
		if s.Bit == Snapshots {
			if s.DefaultEnabled {
				t.Error("Snapshots should be disabled by default")
			}
			if s.Label != "Query Snapshot" {
				t.Errorf("Snapshots label = %q, want %q", s.Label, "Query Snapshot")
			}
		}
	}

	if all != AllSources {
		t.Errorf("SourceList mask = %b, want AllSources %b", all, AllSources)
	}
	if defaults != DefaultSources {
		t.Errorf("DefaultEnabled mask = %b, want DefaultSources %b", defaults, DefaultSources)
	}
	if DefaultSources != Catalog|Queries|Jobs {
		t.Errorf("DefaultSources = %b, want Catalog|Queries|Jobs (%b)", DefaultSources, Catalog|Queries|Jobs)
	}
}

func TestSourceOverridesRoundTrip(t *testing.T) {
	if got := SourceOverrides(DefaultSources); got != nil {
		t.Fatalf("SourceOverrides(DefaultSources) = %v, want nil", got)
	}

	if got := SourceOverrides(AllSources); !maps.Equal(got, map[string]bool{"snapshots": true}) {
		t.Fatalf("AllSources overrides = %v, want {snapshots:true}", got)
	}

	// Every combination of the 4 sources round-trips identically.
	for mask := range AllSources + 1 {
		ov := SourceOverrides(mask)
		if back := SourcesFromOverrides(ov); back != mask {
			t.Errorf("mask %b -> %v -> %b", mask, ov, back)
		}
	}

	// Unknown names are ignored and nil/empty means DefaultSources.
	if got := SourcesFromOverrides(nil); got != DefaultSources {
		t.Errorf("SourcesFromOverrides(nil) = %b, want %b", got, DefaultSources)
	}
	if got := SourcesFromOverrides(map[string]bool{"snapshots": true, "jobs": false, "unknown-future-source": true}); got != Catalog|Queries|Snapshots {
		t.Errorf("with unknown ID: %b, want %b", got, Catalog|Queries|Snapshots)
	}
}
