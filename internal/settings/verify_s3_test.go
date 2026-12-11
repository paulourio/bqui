package settings

import (
	"testing"
)

func TestRepro_ResetLastKeyInFolderConfigStillBlocksInheritance(t *testing.T) {
	tr := newTree(t, "[format]\nkeyword_style = \"LOWER_CASE\"\nsoft_max_cols = 120\n")

	// Before any workbook edit, workbook inherits soft_max_cols = 120 from User.
	vWb := Load(tr.env, tr.wb)
	r0 := rowOf(t, vWb, "format.soft_max_cols")
	if r0.Effective != int64(120) {
		t.Fatalf("initial workbook effective soft_max_cols = %v (marker=%v), want 120", r0.Effective, r0.Marker)
	}

	// User sets format.indentation = 4 on Workbook, then immediately clicks Reset on it.
	if _, err := Set(vWb, "format.indentation", int64(4)); err != nil {
		t.Fatalf("Set wb indentation: %v", err)
	}
	vWb = Load(tr.env, tr.wb)
	if _, err := Reset(vWb, "format.indentation"); err != nil {
		t.Fatalf("Reset wb indentation: %v", err)
	}

	// Reload Workbook tab: @modified now shows 0 modified rows on Workbook,
	// yet the leftover "[format]\n" file on disk blocks ALL User/Library inheritance!
	vWbAfter := Load(tr.env, tr.wb)
	modified := Filter(vWbAfter.Rows, ModifiedToken)
	rAfter := rowOf(t, vWbAfter, "format.soft_max_cols")
	t.Logf("after Reset: modified=%d, soft_max_cols Effective=%v, Source=%q, Marker=%v, Note=%q, wbText=%q",
		len(modified), rAfter.Effective, rAfter.Source, rAfter.Marker, rAfter.Note, string(vWbAfter.Text))
	if rAfter.Effective != int64(120) {
		t.Errorf("after Reset of the only workbook setting (@modified=%d), format.soft_max_cols Effective = %v (Marker=%v), want inherited 120 from User",
			len(modified), rAfter.Effective, rAfter.Marker)
	}
}

func TestRepro_LabelsEmptyKeyAndMissingFileReset(t *testing.T) {
	tr := newTree(t, "[format]\nsoft_max_cols = 120\n")
	v := Load(tr.env, tr.wb)

	// Calling Reset(v, "labels.") on a non-existent workbook config file!
	stamp, err := Reset(v, "labels.")
	t.Logf("Reset(labels.) on missing file: stamp.Exists=%v, err=%v", stamp.Exists, err)
	if err == nil && stamp.Exists {
		vAfter := Load(tr.env, tr.wb)
		rAfter := rowOf(t, vAfter, "format.soft_max_cols")
		t.Errorf("Reset(v, \"labels.\") accepted empty label key and created empty workbook .bqlang/config.toml on disk, wiping inherited soft_max_cols (Effective=%v, want 120)!",
			rAfter.Effective)
	}
}
