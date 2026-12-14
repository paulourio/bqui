package picker

import (
	"context"
	"maps"
	"strings"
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

// TestExcerptBoundOnInvalidUTF8: a hit's excerpt and preview stay within
// their bounds on a long line of invalid UTF-8.
func TestExcerptBoundOnInvalidUTF8(t *testing.T) {
	// 2 MiB of invalid UTF-8 continuation bytes (0x80) on a single SQL line.
	hugeInvalid := "SELECT " + strings.Repeat("\x80", 2<<20)
	m, err := compile(Request{Prompt: "SELECT", Mode: SQL})
	if err != nil {
		t.Fatal(err)
	}
	h, ok := m.contentMatch(context.Background(), hugeInvalid, Hit{Key: Key{Source: Queries}})
	if !ok {
		t.Fatal("expected contentMatch to match SELECT")
	}
	t.Logf("len(Hit.Excerpt) = %d bytes (expected <= ~387 bytes)", len(h.Excerpt))
	if len(h.Excerpt) > 1024 {
		t.Errorf("Hit.Excerpt grew to %d bytes (%.1f MiB), violating 384-byte excerpt bound!",
			len(h.Excerpt), float64(len(h.Excerpt))/(1<<20))
	}

	// Also verify previewMemory bounds its start/end UTF-8 backoff on huge invalid UTF-8.
	hugePreview := strings.Repeat("\x80", 2<<20)
	prev, err := previewMemory(context.Background(), hugePreview, Hit{Line: 1, previewOffset: 0, previewLine: 1})
	if err != nil {
		t.Fatalf("previewMemory: %v", err)
	}
	if len(prev) > 4*previewBytes {
		t.Errorf("previewMemory grew to %d bytes on invalid UTF-8", len(prev))
	}
}
