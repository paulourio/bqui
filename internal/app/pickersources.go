package app

import (
	"maps"
	"slices"

	"github.com/paulourio/bqui/internal/store"
)

// PickerSources returns the saved Telescope source overrides (nil when every
// source is at its default). Shared by every window.
func (s *State) PickerSources() map[string]bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return maps.Clone(s.layout.PickerSources)
}

// SetPickerSources records the Telescope source overrides and schedules a write
// when the canonical map changes. Shared by every window.
func (s *State) SetPickerSources(overrides map[string]bool) {
	clean := normalizePickerSources(overrides)

	s.mu.Lock()
	defer s.mu.Unlock()

	if maps.Equal(s.layout.PickerSources, clean) {
		return
	}

	s.layout.PickerSources = clean
	s.scheduleLocked()
}

func normalizePickerSources(overrides map[string]bool) map[string]bool {
	if len(overrides) == 0 {
		return nil
	}

	keys := make([]string, 0, len(overrides))
	for k := range overrides {
		if k != "" {
			keys = append(keys, k)
		}
	}

	if len(keys) == 0 {
		return nil
	}

	if len(keys) > store.MaxPickerSources {
		slices.Sort(keys)
		keys = keys[:store.MaxPickerSources]
	}

	out := make(map[string]bool, len(keys))
	for _, k := range keys {
		out[k] = overrides[k]
	}

	return out
}
