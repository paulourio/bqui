package settings

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulourio/bqlang/bqconfig"
)

// tree is a user file, a library and a workbook below an injected home.
type tree struct {
	env               Env
	user, lib, wb     Tab
	userPath, libRoot string
}

func newTree(t *testing.T, user string) *tree {
	t.Helper()

	root := t.TempDir()
	home := filepath.Join(root, "home")
	libRoot := filepath.Join(home, "lib")
	wbDir := filepath.Join(libRoot, "wb")

	if err := os.MkdirAll(wbDir, 0o750); err != nil {
		t.Fatal(err)
	}

	userPath := filepath.Join(root, "support", "bqlang", "config.toml")
	if user != "" {
		writeFile(t, userPath, user)
	}

	l, err := bqconfig.NewLoader("", bqconfig.WithHome(home), bqconfig.WithUserConfig(userPath))
	if err != nil {
		t.Fatal(err)
	}

	tr := &tree{
		user:     Tab{Level: LevelUser, Path: userPath},
		lib:      FolderTab(LevelLibrary, libRoot),
		wb:       FolderTab(LevelWorkbook, wbDir),
		userPath: userPath, libRoot: libRoot,
	}
	tr.env = Env{Loader: l, Ref: filepath.Join(wbDir, "q.sql"), Billing: "acme-prod", Tabs: []Tab{tr.user, tr.lib, tr.wb}}

	return tr
}

func writeFile(t *testing.T, path, text string) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (tr *tree) load(t *testing.T, tab Tab) *View {
	t.Helper()

	return Load(tr.env, tab)
}

func rowOf(t *testing.T, v *View, path string) Row {
	t.Helper()

	for _, r := range v.Rows {
		if r.Path == path {
			return r
		}
	}

	t.Fatalf("%s: no row %s", v.Tab.Name(), path)

	return Row{}
}

func wantMarker(t *testing.T, v *View, path string, m Marker, note string) {
	t.Helper()

	r := rowOf(t, v, path)
	if r.Marker != m || r.Note != note {
		t.Errorf("%s %s: marker %d %q, want %d %q (value %v, source %q)", v.Tab.Name(), path, r.Marker, r.Note, m, note, r.Effective, r.Source)
	}
}

func TestMarkersFollowTheNearestFile(t *testing.T) {
	tr := newTree(t, "# mine\n[format]\nkeyword_style = \"LOWER_CASE\"\nsoft_max_cols = 120\n")

	user := tr.load(t, tr.user)
	wantMarker(t, user, "format.keyword_style", MarkSetHere, "set here")
	wantMarker(t, user, "format.indentation", MarkDefault, "")
	wantMarker(t, tr.load(t, tr.lib), "format.keyword_style", MarkInherited, "from the User file")

	if got := len(tr.load(t, tr.lib).Rows); got >= len(user.Rows) {
		t.Errorf("a folder tab lists %d rows, the user tab %d: [ui] keys must be user-only", got, len(user.Rows))
	}

	// The first write on the Workbook tab creates its file with that key only.
	wb := tr.load(t, tr.wb)
	if wb.Stamp.Exists {
		t.Fatal("the workbook has no file yet")
	}

	if _, err := Set(wb, "format.indentation", int64(4)); err != nil {
		t.Fatal(err)
	}

	if text, _ := os.ReadFile(tr.wb.Path); string(text) != "[format]\nindentation = 4\n" {
		t.Fatalf("new workbook file = %q", text)
	}

	wb = tr.load(t, tr.wb)
	wantMarker(t, wb, "format.indentation", MarkSetHere, "set here")
	wantMarker(t, wb, "format.soft_max_cols", MarkDefault, "")

	// The user file no longer decides [format] for this workbook.
	wantMarker(t, tr.load(t, tr.user), "format.keyword_style", MarkOverridden, "the Workbook file decides this")

	// A library value is hidden by the workbook file, until it extends.
	writeFile(t, tr.lib.Path, "[format]\nsoft_max_cols = 90\n")
	wantMarker(t, tr.load(t, tr.lib), "format.soft_max_cols", MarkOverridden, "the Workbook file decides this")

	if _, err := Set(tr.load(t, tr.wb), "format.indentation", int64(2)); err != nil {
		t.Fatal(err)
	}

	writeFile(t, tr.wb.Path, "extends = \"..\"\n\n[format]\nindentation = 2\n")
	wantMarker(t, tr.load(t, tr.wb), "format.soft_max_cols", MarkInherited, "from the Library file")
	wantMarker(t, tr.load(t, tr.lib), "format.soft_max_cols", MarkSetHere, "set here")
}

func TestStrictestLimitAndLabels(t *testing.T) {
	tr := newTree(t, "[cost]\nmax_bytes_billed = \"10 GB\"\n[labels]\nowner = \"pat\"\nteam = \"growth\"\n")
	writeFile(t, tr.lib.Path, "[cost]\nmax_bytes_billed = \"50 GB\"\n[labels]\nowner = \"lib\"\n")

	lib := tr.load(t, tr.lib)
	wantMarker(t, lib, "cost.max_bytes_billed", MarkStricter, "a lower limit in the User file applies")
	wantMarker(t, tr.load(t, tr.user), "cost.max_bytes_billed", MarkSetHere, "set here")

	got := map[string]Label{}
	for _, l := range rowOf(t, lib, "labels").Labels {
		got[l.Key] = l
	}

	if l := got["owner"]; l.Value != "lib" || !l.SetHere {
		t.Errorf("owner = %+v, want the library's own label", l)
	}

	if l := got["team"]; l.Value != "growth" || l.SetHere || l.Source != tr.userPath {
		t.Errorf("team = %+v, want inherited from the user file", l)
	}

	if got["team"].Note != "from the User file" {
		t.Errorf("team note = %q", got["team"].Note)
	}

	// The user file's owner label is overridden for this query, and still
	// its own to remove.
	for _, l := range rowOf(t, tr.load(t, tr.user), "labels").Labels {
		if l.Key == "owner" && (!l.SetHere || l.Note != "set here, but the Library file overrides it for this query") {
			t.Errorf("user owner label = %+v", l)
		}
	}

	if _, err := Set(lib, "labels.env", "prod"); err != nil {
		t.Fatal(err)
	}

	if _, err := Set(tr.load(t, tr.lib), "labels.Bad Key", "x"); err == nil {
		t.Error("an invalid label key must be refused")
	}
}

func TestWritesKeepCommentsAndRefuseBadInput(t *testing.T) {
	const user = "# mine\n[format]\nkeyword_style = \"LOWER_CASE\"  # lower\n\n[ui.editor]\nminimap = false\n"
	tr := newTree(t, user)

	v := tr.load(t, tr.user)

	if _, err := Set(v, "format.keyword_style", "LOUD"); err == nil {
		t.Error("an enum value outside the list must be refused")
	}

	if _, err := Set(v, "ui.editor.tab_size", int64(99)); err == nil {
		t.Error("a [ui] value out of range must be refused")
	}

	if _, err := Set(v, "format.styles", "x"); err == nil {
		t.Error("a complex key must be refused")
	}

	if _, err := Set(tr.load(t, tr.lib), "ui.editor.minimap", true); err == nil {
		t.Error("a [ui] key in a folder file must be refused")
	}

	if text, _ := os.ReadFile(tr.userPath); string(text) != user {
		t.Fatalf("refused writes changed the file: %q", text)
	}

	stamp, err := Set(v, "format.keyword_style", "UPPER_CASE")
	if err != nil {
		t.Fatal(err)
	}

	want := strings.Replace(user, "LOWER_CASE", "UPPER_CASE", 1)
	if text, _ := os.ReadFile(tr.userPath); string(text) != want {
		t.Fatalf("file = %q, want %q", text, want)
	}

	// The view is stale now: its stamp is the old content.
	if _, err := Set(v, "format.indentation", int64(4)); !errors.Is(err, ErrChangedOnDisk) {
		t.Fatalf("a stale view: err = %v", err)
	}

	v.Stamp = stamp
	if _, err := Reset(v, "ui.editor.minimap"); err != nil {
		t.Fatal(err)
	}

	if text, _ := os.ReadFile(tr.userPath); strings.Contains(string(text), "minimap") || !strings.Contains(string(text), "# lower") {
		t.Fatalf("after Reset: %q", text)
	}

	if info, err := os.Stat(tr.userPath); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("user file mode = %v, %v", info.Mode(), err)
	}
}

func TestSaveTextChecksTheFile(t *testing.T) {
	tr := newTree(t, "")

	v := tr.load(t, tr.lib)

	var perr *ProblemsError
	if _, err := SaveText(v, []byte("[fromat]\nx = 1\n")); !errors.As(err, &perr) || perr.Problems[0].Line != 1 {
		t.Fatalf("an unknown table: err = %v", err)
	}

	if _, err := os.Stat(tr.lib.Path); !os.IsNotExist(err) {
		t.Fatal("a refused save created the file")
	}

	if _, err := SaveText(v, []byte("[format]\nindentation = 4\n")); err != nil {
		t.Fatal(err)
	}

	if info, err := os.Stat(tr.lib.Path); err != nil || info.Mode().Perm() != 0o644 {
		t.Fatalf("folder file mode = %v, %v", info, err)
	}

	// A broken file opens read-only in the form, with the line of the
	// problem, but stays writable in the TOML view so the user can fix it.
	writeFile(t, tr.lib.Path, "[format]\nindentation = \"four\"\n")

	broken := tr.load(t, tr.lib)
	if !strings.HasPrefix(broken.ReadOnly, "Line 2") || broken.Unwritable {
		t.Fatalf("ReadOnly = %q, Unwritable = %v", broken.ReadOnly, broken.Unwritable)
	}

	if _, err := SaveText(broken, []byte("[format]\nindentation = 4\n")); err != nil {
		t.Fatalf("SaveText should repair owned broken file: %v", err)
	}
}

func TestSizeLimit(t *testing.T) {
	tr := newTree(t, "")
	writeFile(t, tr.lib.Path, "")

	// A control just under the limit: a comment that fills the file.
	under := "#" + strings.Repeat("x", bqconfig.MaxFileBytes-2) + "\n"
	writeFile(t, tr.lib.Path, under)

	if v := tr.load(t, tr.lib); v.ReadOnly != "" {
		t.Fatalf("a file at the limit: ReadOnly = %q", v.ReadOnly)
	}

	if err := os.Truncate(tr.lib.Path, bqconfig.MaxFileBytes+1); err != nil {
		t.Fatal(err)
	}

	// The workbook stays editable, so its own file can fix the chain.
	v := tr.load(t, tr.wb)
	if v.ReadOnly != "" || !strings.Contains(v.Unresolved, "limit") {
		t.Fatalf("workbook ReadOnly = %q, Unresolved = %q", v.ReadOnly, v.Unresolved)
	}

	if lib := tr.load(t, tr.lib); !strings.Contains(lib.ReadOnly, "limit") {
		t.Fatalf("an oversized file: ReadOnly = %q", lib.ReadOnly)
	}
}

func TestFilterAndSections(t *testing.T) {
	tr := newTree(t, "[format]\nkeyword_style = \"LOWER_CASE\"\n")
	rows := tr.load(t, tr.user).Rows

	if got := Filter(rows, "KEYWORD case"); len(got) != 1 || got[0].Path != "format.keyword_style" {
		t.Errorf("search = %v", paths(got))
	}

	if got := Filter(rows, ModifiedToken); len(got) != 1 {
		t.Errorf("@modified = %v", paths(got))
	}

	if got := Filter(rows, "editor minimap"); len(got) != 1 || got[0].Path != "ui.editor.minimap" {
		t.Errorf("section words = %v", paths(got))
	}

	if got := Filter(rows, "  "); len(got) != len(rows) {
		t.Errorf("an empty search keeps %d of %d rows", len(got), len(rows))
	}

	if got := strings.Join(Sections(LevelUser), ","); !strings.Contains(got, "Preview,Lineage,") {
		t.Errorf("user sections = %s, want Lineage after Preview", got)
	}

	if got := strings.Join(Sections(LevelWorkbook), ","); got != "Format,Lint,Cost,Labels,File" {
		t.Errorf("workbook sections = %s", got)
	}

	for _, r := range rows {
		if !strings.Contains(strings.Join(Sections(LevelUser), ","), SectionTitle(r.Section())) {
			t.Errorf("%s: section %q is not in the sidebar", r.Path, r.Section())
		}
	}
}

func TestSectionsOfOneWordKeys(t *testing.T) {
	want := map[string]string{"labels": "Labels", "billing_labels": "Labels", "extends": "File", "unset": "File"}

	for path, title := range want {
		s, ok := Lookup(path)
		if !ok || SectionTitle(s.Section()) != title {
			t.Errorf("%s: section %q (%q), want %q", path, s.Section(), SectionTitle(s.Section()), title)
		}
	}
}

func TestFolderOwnedByAnotherUser(t *testing.T) {
	tr := newTree(t, "")
	writeFile(t, tr.lib.Path, "[format]\nindentation = 4\n")

	if v := tr.load(t, tr.lib); v.ReadOnly != "" {
		t.Fatalf("own file: ReadOnly = %q", v.ReadOnly)
	}

	saved := ownerOf
	t.Cleanup(func() { ownerOf = saved })

	ownerOf = func(path string) (uint32, bool) {
		uid, ok := saved(path)

		return uid + 1, ok
	}

	v := tr.load(t, tr.lib)
	if !strings.Contains(v.ReadOnly, "Another user owns") || !v.Unwritable {
		t.Fatalf("foreign file: ReadOnly = %q, Unwritable = %v", v.ReadOnly, v.Unwritable)
	}

	if _, err := Set(v, "format.indentation", int64(2)); err == nil {
		t.Fatal("a write to a foreign file must be refused")
	}

	// Negative control (P2-03): SaveText must also refuse a foreign-owned
	// file and leave it untouched on disk.
	if _, err := SaveText(v, []byte("[format]\nindentation = 2\n")); err == nil || !strings.Contains(err.Error(), "Another user owns") {
		t.Fatalf("SaveText on foreign file: err = %v", err)
	}

	if got, _ := os.ReadFile(tr.lib.Path); string(got) != "[format]\nindentation = 4\n" {
		t.Fatalf("foreign file was overwritten: %q", got)
	}

	// Negative control (P2-03): even if a view was loaded while owned by
	// me (Unwritable == false), SaveText and write re-verify ownership.
	forged := *v
	forged.Unwritable, forged.ReadOnly = false, ""

	if _, err := SaveText(&forged, []byte("[format]\nindentation = 2\n")); err == nil || !strings.Contains(err.Error(), "Another user owns") {
		t.Fatalf("SaveText with cleared Unwritable on foreign file: err = %v", err)
	}

	if _, err := Set(&forged, "format.indentation", int64(2)); err == nil || !strings.Contains(err.Error(), "Another user owns") {
		t.Fatalf("Set with cleared ReadOnly on foreign file: err = %v", err)
	}

	// A missing file is judged by the folder it would be created in.
	if v := tr.load(t, tr.wb); !strings.Contains(v.ReadOnly, "Another user owns") || !v.Unwritable {
		t.Fatalf("foreign workbook folder: ReadOnly = %q, Unwritable = %v", v.ReadOnly, v.Unwritable)
	}

	// The user file is never judged this way.
	if v := tr.load(t, tr.user); v.ReadOnly != "" || v.Unwritable {
		t.Fatalf("user file: ReadOnly = %q, Unwritable = %v", v.ReadOnly, v.Unwritable)
	}
}

func TestLabelLimit(t *testing.T) {
	var b strings.Builder

	b.WriteString("[labels]\n")

	for i := range MaxLabels - 1 {
		fmt.Fprintf(&b, "k%02d = \"v\"\n", i)
	}

	tr := newTree(t, b.String())

	// The 64th label fits: the control just under the limit.
	if _, err := Set(tr.load(t, tr.user), "labels.last", "v"); err != nil {
		t.Fatalf("label %d: %v", MaxLabels, err)
	}

	v := tr.load(t, tr.user)

	if _, err := Set(v, "labels.one_more", "v"); err == nil || !strings.Contains(err.Error(), "at most 64") {
		t.Fatalf("label %d: err = %v", MaxLabels+1, err)
	}

	// Changing an existing label at the limit is allowed.
	if _, err := Set(v, "labels.k00", "w"); err != nil {
		t.Fatalf("changing a label at the limit: %v", err)
	}

	if _, err := Reset(tr.load(t, tr.user), "labels"); err == nil {
		t.Fatal("resetting the whole labels table must name one label")
	}
}

func TestResetPrunesEmptyTableAndPreservesSiblingAndComments(t *testing.T) {
	tr := newTree(t, "[format]\nsoft_max_cols = 120\n")

	// Two tables in workbook: resetting the only key of [format] prunes [format] while keeping [cost].
	writeFile(t, tr.wb.Path, "[format]\nindentation = 4\n\n[cost]\nmax_bytes_billed = \"10 GB\"\n")
	if _, err := Reset(tr.load(t, tr.wb), "format.indentation"); err != nil {
		t.Fatalf("Reset(format.indentation): %v", err)
	}

	got, err := os.ReadFile(tr.wb.Path)
	if err != nil {
		t.Fatalf("ReadFile(wb): %v", err)
	}
	if strings.Contains(string(got), "[format]") || !strings.Contains(string(got), "[cost]") {
		t.Fatalf("after pruning [format], wb =\n%s", got)
	}

	// Resetting the last key when a comment exists preserves the comment.
	writeFile(t, tr.wb.Path, "# keep me\n[format]\nindentation = 4\n")
	if _, rerr := Reset(tr.load(t, tr.wb), "format.indentation"); rerr != nil {
		t.Fatalf("Reset with comment: %v", rerr)
	}
	got, err = os.ReadFile(tr.wb.Path)
	if err != nil || !strings.Contains(string(got), "# keep me") {
		t.Fatalf("comment lost after Reset: %q, %v", got, err)
	}
}

// Reset drops the real [ui.editor] header the key leaves empty, and never a
// line inside a multi-line string that looks like that header.
func TestResetKeepsMultilineStrings(t *testing.T) {
	const agent = "[ui.compose.agents.custom]\ncommand = [\"wrapper\", \"\"\"\n[ui.editor]\n[prompt]\n\"\"\"]\n"

	tr := newTree(t, agent+"\n[ui.editor]\ntab_size = 4\n")
	if _, err := Reset(tr.load(t, tr.user), "ui.editor.tab_size"); err != nil {
		t.Fatalf("Reset(ui.editor.tab_size): %v", err)
	}

	got, err := os.ReadFile(tr.userPath)
	if err != nil {
		t.Fatal(err)
	}

	if string(got) != agent {
		t.Fatalf("user file after Reset =\n%q\nwant\n%q", got, agent)
	}
}

func paths(rows []Row) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.Path
	}

	return out
}

// linkedUserView loads a user file at dir/config.toml that is a link to
// target, as a dotfiles setup makes it.
func linkedUserView(t *testing.T, target string) (*View, string) {
	t.Helper()

	link := filepath.Join(t.TempDir(), "config.toml")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}

	l, err := bqconfig.NewLoader("", bqconfig.WithHome(t.TempDir()), bqconfig.WithUserConfig(link))
	if err != nil {
		t.Fatal(err)
	}

	return Load(Env{Loader: l}, Tab{Level: LevelUser, Path: link}), link
}

func assertStillLink(t *testing.T, link string) {
	t.Helper()

	info, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}

	if info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("%s was replaced by a plain file", link)
	}
}

// TestSetWritesThroughALinkedUserFile: Settings writes the file a linked
// config.toml points to, keeps its mode, and leaves the link in place.
func TestSetWritesThroughALinkedUserFile(t *testing.T) {
	target := filepath.Join(t.TempDir(), "bqlang-config.toml")
	writeFile(t, target, "[ui.editor]\ntab_size = 2\n")

	if err := os.Chmod(target, 0o640); err != nil {
		t.Fatal(err)
	}

	v, link := linkedUserView(t, target)

	if _, err := Set(v, "ui.editor.tab_size", int64(4)); err != nil {
		t.Fatal(err)
	}

	assertStillLink(t, link)

	if text, _ := os.ReadFile(target); !strings.Contains(string(text), "tab_size = 4") {
		t.Errorf("link target = %q, want the new tab_size", text)
	}

	if info, err := os.Stat(target); err != nil || info.Mode().Perm() != 0o640 {
		t.Errorf("link target mode = %v, %v; want 0640 kept", info.Mode(), err)
	}
}

// TestSetRefusesADanglingLinkedUserFile: a link whose target is missing is
// an error that says so; nothing is written and the link stays.
func TestSetRefusesADanglingLinkedUserFile(t *testing.T) {
	target := filepath.Join(t.TempDir(), "gone.toml")
	v, link := linkedUserView(t, target)

	_, err := Set(v, "ui.editor.tab_size", int64(4))
	if err == nil || !strings.Contains(err.Error(), "target is missing") {
		t.Fatalf("Set = %v, want an error about the missing target", err)
	}

	assertStillLink(t, link)

	if _, statErr := os.Stat(target); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("the missing target was created: %v", statErr)
	}

	entries, err := os.ReadDir(filepath.Dir(link))
	if err != nil {
		t.Fatal(err)
	}

	if len(entries) != 1 {
		t.Errorf("the link's folder holds %d entries, want only the link", len(entries))
	}
}

// TestALinkIntoAReadOnlyFolderIsUnwritable: a config.toml linked into a
// folder bqui cannot write (a /nix/store link, say) loads as unwritable with
// a reason that names the link and the folder, before any save; a save
// that still reaches replace gives the same reason.
func TestALinkIntoAReadOnlyFolderIsUnwritable(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes into a read-only folder")
	}

	folder := filepath.Join(t.TempDir(), "store")
	target := filepath.Join(folder, "bqlang-config.toml")
	writeFile(t, target, "[ui.editor]\ntab_size = 2\n")

	if err := os.Chmod(folder, 0o555); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = os.Chmod(folder, 0o755) })

	v, link := linkedUserView(t, target)

	realFolder, err := filepath.EvalSymlinks(folder)
	if err != nil {
		t.Fatal(err)
	}

	want := link + " is a link into a folder bqui can't write: " + realFolder

	if !v.Unwritable || v.ReadOnly != want {
		t.Errorf("view: Unwritable=%v ReadOnly=%q, want true and %q", v.Unwritable, v.ReadOnly, want)
	}

	if _, err := Set(v, "ui.editor.tab_size", int64(4)); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("Set = %v, want %q", err, want)
	}

	if err := replace(link, []byte("x = 1\n"), true); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("replace = %v, want %q", err, want)
	}

	assertStillLink(t, link)

	if text, _ := os.ReadFile(target); string(text) != "[ui.editor]\ntab_size = 2\n" {
		t.Errorf("target changed: %q", text)
	}
}

// TestProblemsErrorText: the message names the first error, else the
// first warning, else says the file has problems; it never panics.
func TestProblemsErrorText(t *testing.T) {
	warn := bqconfig.Problem{Line: 2, Message: "unknown key", Warning: true}
	bad := bqconfig.Problem{Line: 5, Message: "not a number"}

	cases := []struct {
		name     string
		problems []bqconfig.Problem
		want     string
	}{
		{"error after a warning", []bqconfig.Problem{warn, bad}, "line 5: not a number"},
		{"warnings only", []bqconfig.Problem{warn}, "line 2: unknown key"},
		{"none", nil, "settings: the file has problems"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := (&ProblemsError{Problems: c.problems}).Error(); got != c.want {
				t.Errorf("Error() = %q, want %q", got, c.want)
			}
		})
	}
}

// TestResetOfTheOnlyFolderKeyRestoresInheritance: resetting the only key a
// workbook file set leaves no file behind that hides the user file's
// values.
func TestResetOfTheOnlyFolderKeyRestoresInheritance(t *testing.T) {
	tr := newTree(t, "[format]\nkeyword_style = \"LOWER_CASE\"\nsoft_max_cols = 120\n")

	// Before any workbook edit, the workbook inherits soft_max_cols = 120 from User.
	vWb := Load(tr.env, tr.wb)
	r0 := rowOf(t, vWb, "format.soft_max_cols")
	if r0.Effective != int64(120) {
		t.Fatalf("initial workbook effective soft_max_cols = %v (marker=%v), want 120", r0.Effective, r0.Marker)
	}

	// Set format.indentation on the workbook, then reset it.
	if _, err := Set(vWb, "format.indentation", int64(4)); err != nil {
		t.Fatalf("Set wb indentation: %v", err)
	}
	vWb = Load(tr.env, tr.wb)
	if _, err := Reset(vWb, "format.indentation"); err != nil {
		t.Fatalf("Reset wb indentation: %v", err)
	}

	// The workbook again inherits the user file's value.
	vWbAfter := Load(tr.env, tr.wb)
	modified := Filter(vWbAfter.Rows, ModifiedToken)
	rAfter := rowOf(t, vWbAfter, "format.soft_max_cols")
	if rAfter.Effective != int64(120) {
		t.Errorf("after Reset of the only workbook setting (@modified=%d), format.soft_max_cols Effective = %v (Marker=%v), want inherited 120 from User",
			len(modified), rAfter.Effective, rAfter.Marker)
	}
}

// TestResetOfAnEmptyLabelKeyCreatesNoFile: Reset of "labels." on a
// workbook without a file creates none, so the workbook keeps inheriting.
func TestResetOfAnEmptyLabelKeyCreatesNoFile(t *testing.T) {
	tr := newTree(t, "[format]\nsoft_max_cols = 120\n")
	v := Load(tr.env, tr.wb)

	stamp, err := Reset(v, "labels.")
	if err == nil && stamp.Exists {
		vAfter := Load(tr.env, tr.wb)
		rAfter := rowOf(t, vAfter, "format.soft_max_cols")
		t.Errorf("Reset(v, \"labels.\") created a workbook file, hiding the inherited soft_max_cols (Effective=%v, want 120)",
			rAfter.Effective)
	}
}
