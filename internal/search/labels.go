package search

import "strings"

// LabelHit reports whether a label matches the l: value "key=value", "key"
// or "=value": the key contains key and the value contains value, ignoring
// case and accents. No label matches nil labels.
func LabelHit(labels map[string]string, value string) bool {
	key, val, _ := strings.Cut(value, "=")

	for k, v := range labels {
		if ContainsFold(k, key) && ContainsFold(v, val) {
			return true
		}
	}

	return false
}

// emptyLabel reports whether an l: value names neither a key nor a value
// ("="), so the term adds nothing.
func emptyLabel(value string) bool {
	key, val, _ := strings.Cut(value, "=")

	return key == "" && val == ""
}
