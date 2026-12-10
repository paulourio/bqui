package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// Before sidecarStem kept a non-.sql query's extension, top.bql's sidecar
// was top.json (and its legacy one top.bqui.json): the names top.sql has.

func writeFileT(t *testing.T, path, body string) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

const preExtBody = `{"v":1,"styles":{"v":1,"columns":[]}}`

// preExtQuery makes dir/top.bql and its sidecar under the old name; withSQL
// also makes dir/top.sql, which then owns that name.
func preExtQuery(t *testing.T, withSQL bool) (bql, oldPath string) {
	t.Helper()

	dir := t.TempDir()
	bql = filepath.Join(dir, "top.bql")
	sql := filepath.Join(dir, "top.sql")
	writeFileT(t, bql, "SELECT 1")

	if withSQL {
		writeFileT(t, sql, "SELECT 2")
	}

	oldPath = SidecarPath(sql)
	writeFileT(t, oldPath, preExtBody)

	return bql, oldPath
}

func TestSidecarPreExtFallback(t *testing.T) {
	bql, oldPath := preExtQuery(t, false)
	if SidecarPath(bql) == oldPath {
		t.Fatalf("SidecarPath(%s) is the old name %s", bql, oldPath)
	}

	s, exists, err := ReadSidecar(bql)
	if err != nil || !exists || string(s.Styles) != `{"v":1,"columns":[]}` {
		t.Fatalf("ReadSidecar = %s, %v, %v; want the old file's styles", s.Styles, exists, err)
	}

	if files := TrashQueryFiles(bql); !slices.Contains(files, oldPath) {
		t.Errorf("TrashQueryFiles = %q, want it to hold %s", files, oldPath)
	}

	// The new name wins over the old one.
	writeFileT(t, SidecarPath(bql), `{"v":1,"chart":{"v":1}}`)

	if s, _, err := ReadSidecar(bql); err != nil || s.Chart == nil || s.Styles != nil {
		t.Errorf("with both names, ReadSidecar = %+v, %v; want the new file", s, err)
	}
}

func TestSidecarPreExtMovesOnWrite(t *testing.T) {
	bql, oldPath := preExtQuery(t, false)

	s, _, err := ReadSidecar(bql)
	if err != nil {
		t.Fatal(err)
	}

	s.Chart = json.RawMessage(`{"v":1,"type":"bar"}`)
	writeSidecarT(t, bql, s)

	if pathExists(oldPath) {
		t.Errorf("old sidecar %s left after the write", oldPath)
	}

	got, exists, err := ReadSidecar(bql)
	if err != nil || !exists || got.Styles == nil || got.Chart == nil {
		t.Errorf("after the write, ReadSidecar = %+v, %v, %v", got, exists, err)
	}

	if !pathExists(SidecarPath(bql)) {
		t.Errorf("no sidecar at %s", SidecarPath(bql))
	}

	// An empty write removes the old name too.
	bql2, oldPath2 := preExtQuery(t, false)
	writeSidecarT(t, bql2, Sidecar{})

	if pathExists(oldPath2) {
		t.Errorf("empty write left %s", oldPath2)
	}
}

func TestSidecarPreExtMovesWithQuery(t *testing.T) {
	bql, oldPath := preExtQuery(t, false)
	to := filepath.Join(filepath.Dir(bql), "renamed.bql")

	if err := renameQueryWithSidecar(bql, to); err != nil {
		t.Fatal(err)
	}

	if pathExists(oldPath) {
		t.Errorf("old sidecar %s left after the move", oldPath)
	}

	if s, exists, err := ReadSidecar(to); err != nil || !exists || s.Styles == nil {
		t.Errorf("moved query's sidecar = %+v, %v, %v", s, exists, err)
	}

	// A copy reads the old name as well.
	bql2, _ := preExtQuery(t, false)
	dup := filepath.Join(filepath.Dir(bql2), "dup.bql")

	if err := copySidecar(bql2, dup); err != nil {
		t.Fatal(err)
	}

	if !pathExists(SidecarPath(dup)) {
		t.Errorf("copy made no sidecar at %s", SidecarPath(dup))
	}
}

// Control: with top.sql beside top.bql, top.json is top.sql's.
func TestSidecarPreExtSQLOwnsOldName(t *testing.T) {
	bql, oldPath := preExtQuery(t, true)

	if s, exists, err := ReadSidecar(bql); err != nil || exists {
		t.Errorf("ReadSidecar = %+v, %v, %v; want none", s, exists, err)
	}

	if files := TrashQueryFiles(bql); slices.Contains(files, oldPath) {
		t.Errorf("TrashQueryFiles = %q holds top.sql's sidecar", files)
	}

	writeSidecarT(t, bql, Sidecar{Chart: json.RawMessage(`{"v":1}`)})
	writeSidecarT(t, bql, Sidecar{})

	if b, err := os.ReadFile(oldPath); err != nil || string(b) != preExtBody {
		t.Errorf("top.sql's sidecar = %q, %v; want it untouched", b, err)
	}

	if err := renameQueryWithSidecar(bql, filepath.Join(filepath.Dir(bql), "renamed.bql")); err != nil {
		t.Fatal(err)
	}

	if !pathExists(oldPath) {
		t.Error("moving top.bql took top.sql's sidecar")
	}
}

// An old .bqui.json beside the query: top.bqui.json was top.bql's legacy
// sidecar unless top.sql exists.
func TestSidecarPreExtLegacy(t *testing.T) {
	for _, withSQL := range []bool{false, true} {
		dir := t.TempDir()
		bql := filepath.Join(dir, "top.bql")
		writeFileT(t, bql, "SELECT 1")

		if withSQL {
			writeFileT(t, filepath.Join(dir, "top.sql"), "SELECT 2")
		}

		legacy := filepath.Join(dir, "top"+LegacySidecarExt)
		writeFileT(t, legacy, preExtBody)

		_, exists, err := ReadSidecar(bql)
		if err != nil || exists == withSQL {
			t.Errorf("withSQL=%v: ReadSidecar exists = %v, %v", withSQL, exists, err)
		}

		writeSidecarT(t, bql, Sidecar{Chart: json.RawMessage(`{"v":1}`)})

		if pathExists(legacy) == !withSQL {
			t.Errorf("withSQL=%v: legacy file exists = %v after a write", withSQL, pathExists(legacy))
		}
	}
}
