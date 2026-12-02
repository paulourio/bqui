package sqlorder

import "testing"

func TestCachedParserOptionsReused(t *testing.T) {
	a := defaultParserOptions()
	b := defaultParserOptions()

	if a == nil || a != b {
		t.Fatalf("defaultParserOptions returned %p and %p, want identical non-nil singleton", a, b)
	}

	// Verify repeated parses with the shared options succeed and stay isolated.
	for range 8 {
		info := Analyze("SELECT a, b FROM t ORDER BY a DESC LIMIT 10")
		if !info.Sure || len(info.Keys) != 1 || len(info.Keys[0].Path) != 1 || info.Keys[0].Path[0] != "a" || !info.Keys[0].Desc {
			t.Fatalf("Analyze = %+v", info)
		}
	}
}
