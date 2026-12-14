//go:build darwin

package appkit

import (
	"slices"
	"testing"
)

// RegistryStats reports every appkit registry, the text field entries,
// app delegates, pop-up menus and tint boxes included.
func TestRegistryStatsIncludesAllRegistries(t *testing.T) {
	stats := RegistryStats()
	names := make([]string, 0, len(stats))
	for _, st := range stats {
		names = append(names, st.Name)
	}
	for _, want := range []string{"textFieldEntries", "appDelegates", "popUpMenus", "tintBoxes"} {
		if !slices.Contains(names, want) {
			t.Errorf("RegistryStats() missing %q (got %v)", want, names)
		}
	}
}
