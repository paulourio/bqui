package settings

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/paulourio/bqlang/bqconfig"

	"github.com/paulourio/bqui/internal/fsbound"
)

// Level is one tab of the Settings window.
type Level int

// Levels, from the least to the most specific.
const (
	LevelUser Level = iota
	LevelLibrary
	LevelWorkbook
)

func (l Level) String() string {
	switch l {
	case LevelLibrary:
		return "Library"
	case LevelWorkbook:
		return "Workbook"
	default:
		return "User"
	}
}

// Tab is one level's configuration file.
type Tab struct {
	Level Level
	// Path is the config.toml of the level: the user file, or
	// Dir/.bqlang/config.toml. It is "" when the user file is disabled.
	Path string
	// Dir is the library or workbook folder; "" for the user level.
	Dir string
}

// FolderTab returns the tab of a library or workbook folder.
func FolderTab(level Level, dir string) Tab {
	return Tab{Level: level, Path: bqconfig.FolderConfigPath(dir), Dir: dir}
}

// Name is the tab's label: "User", or the folder's name.
func (t Tab) Name() string {
	if t.Dir == "" {
		return t.Level.String()
	}

	return t.Level.String() + ": " + filepath.Base(t.Dir)
}

// Env is what a view is resolved against.
type Env struct {
	Loader *bqconfig.Loader
	// Ref is the SQL file whose effective values the rows show: the open
	// query when it lies below the tab's folder, else a file name in it.
	Ref string
	// Billing is the billing project the labels are resolved for.
	Billing string
	// Tabs name the files a source can be: a value from one of them is
	// shown as "the Library file", any other by its path.
	Tabs []Tab
}

// Stamp identifies the content a view was read from, so a write can tell
// whether another program changed the file in between.
type Stamp struct {
	Exists bool
	Hash   [sha256.Size]byte
}

// Marker says where a row's effective value comes from, relative to the
// tab's file.
type Marker int

// Markers.
const (
	// MarkDefault: no level sets the key.
	MarkDefault Marker = iota
	// MarkSetHere: the tab's file sets the key and its value is in effect.
	MarkSetHere
	// MarkOverridden: the tab's file sets the key, but another file decides
	// the value for the reference query.
	MarkOverridden
	// MarkInherited: the tab's file does not set the key; another file does.
	MarkInherited
	// MarkStricter: the tab's limit is not the lowest one (max_bytes_billed).
	MarkStricter
)

// Row is one setting as a tab shows it.
type Row struct {
	Setting

	// Set reports whether the tab's file sets the key, and Value is its
	// value there, as the file spells it.
	Set   bool
	Value any
	// Effective is the value in effect for the reference query, from
	// Source ("" for the built-in default).
	Effective any
	Source    string
	Marker    Marker
	// Note explains the marker in words, such as "the Workbook file
	// decides this"; "" for MarkDefault.
	Note string
	// Labels lists the effective labels of a label row.
	Labels []Label
}

// Label is one effective job label and where it comes from.
type Label struct {
	Key, Value string
	Source     string
	// SetHere reports whether the tab's file sets this label, even when a
	// more specific level overrides its value.
	SetHere bool
	// Note says where the label comes from, such as "set here" or "from
	// the User file".
	Note string
}

// View is one tab's file and its rows.
type View struct {
	Tab   Tab
	Stamp Stamp
	Text  []byte
	Rows  []Row
	// Problems are CheckFile's findings for Text.
	Problems []bqconfig.Problem
	// ReadOnly says why the tab cannot be edited; "" when it can.
	ReadOnly string
	// Unwritable reports that neither the form nor the TOML view may write
	// the file (disabled user config, unreadable/oversized file, or a
	// folder file owned by another user). A file with a TOML syntax error
	// sets ReadOnly for the form but leaves Unwritable false so the TOML
	// view can repair it.
	Unwritable bool
	// Governing is the folder file that decides [format], [lint] and
	// [cost] for the reference query, or the user file, or "".
	Governing string
	// Unresolved is why the reference query's configuration could not be
	// resolved, such as a broken file in its chain; the rows then show
	// only this file's values.
	Unresolved string
}

// unwritableReason says why bqui must not write tab's file, before the
// first save: another user owns a folder file, or it is a link bqui cannot
// write through. "" when neither applies.
func unwritableReason(tab Tab) string {
	if tab.Dir != "" && !ownedByMe(tab) {
		return "Another user owns " + tab.Path + ", so bqlang ignores it and bqui does not change it."
	}

	if _, err := linkTarget(tab.Path); err != nil {
		return err.Error()
	}

	return ""
}

// Load reads a tab's file and builds its rows. A missing file gives a view
// whose rows read their inherited values; the first write creates the
// file. A file that is too large or does not parse gives a read-only view
// with the reason, and a chain that does not resolve gives rows without
// effective values (View.Unresolved).
func Load(env Env, tab Tab) *View {
	v := &View{Tab: tab}

	if tab.Path == "" {
		v.ReadOnly = "The bqlang user file is disabled (" + bqconfig.UserConfigEnv + ")."
		v.Unwritable = true
	} else {
		text, stamp, err := read(tab.Path)
		if err != nil {
			v.ReadOnly = err.Error()
			v.Unwritable = true
		}

		v.Text, v.Stamp = text, stamp

		if reason := unwritableReason(tab); reason != "" {
			if v.ReadOnly == "" {
				v.ReadOnly = reason
			}

			v.Unwritable = true
		}
	}

	own := map[string]any{}

	if v.ReadOnly == "" {
		v.Problems = bqconfig.CheckFile(tab.Path, v.Text)

		if first := firstError(v.Problems); first != nil {
			v.ReadOnly = fmt.Sprintf("Line %d: %s", first.Line, first.Message)
		} else if _, err := toml.Decode(string(v.Text), &own); err != nil {
			v.ReadOnly = err.Error()
		}
	}

	explained, err := v.resolve(env)
	if err != nil {
		v.Unresolved = err.Error()
	}

	for _, s := range All() {
		if s.UserOnly && tab.Level != LevelUser {
			continue
		}

		v.Rows = append(v.Rows, v.row(env, s, own, explained))
	}

	return v
}

// resolve explains the reference query's configuration. It fails when a
// file of the chain is broken, which may be another tab's file.
func (v *View) resolve(env Env) (map[string]bqconfig.Explained, error) {
	cfg, err := env.Loader.ConfigFor(env.Ref, env.Ref == "")
	if err != nil {
		return nil, err
	}

	v.Governing = cfg.ConfigPath

	return env.Loader.Explain(env.Ref, env.Billing)
}

func firstError(problems []bqconfig.Problem) *bqconfig.Problem {
	for i := range problems {
		if !problems[i].Warning {
			return &problems[i]
		}
	}

	return nil
}

func (v *View) row(env Env, s Setting, own map[string]any, explained map[string]bqconfig.Explained) Row {
	r := Row{Setting: s}
	if s.enumFrom != nil {
		r.Enum = s.enumFrom(own)
	}

	r.Value = lookup(own, strings.Split(s.Path, "."))
	r.Set = r.Value != nil

	switch {
	case s.Path == "labels":
		r.Labels = v.labels(env, r.Value, explained)
		r.Marker, r.Note = MarkDefault, ""

		if r.Set {
			r.Marker = MarkSetHere
		}

		return r
	case s.UserOnly:
		r.Effective, r.Source = s.Default, ""

		if r.Set && s.Validate(r.Value) == nil {
			r.Effective, r.Source = r.Value, v.Tab.Path
		}
	default:
		e, ok := explained[s.Path]
		if !ok { // extends, unset, billing_labels: this file only
			if r.Set {
				r.Effective, r.Source = r.Value, v.Tab.Path
			}

			break
		}

		r.Effective, r.Source = e.Value, e.Source
	}

	r.Marker, r.Note = v.marker(env, r)

	return r
}

func (v *View) marker(env Env, r Row) (Marker, string) {
	switch {
	case r.Set && r.Source == v.Tab.Path:
		return MarkSetHere, "set here"
	case r.Set && r.Combine == bqconfig.CombineStrictest:
		return MarkStricter, "a lower limit in " + sourceName(env, r.Source) + " applies"
	case r.Set:
		decider := r.Source
		if decider == "" {
			decider = v.Governing
		}

		return MarkOverridden, sourceName(env, decider) + " decides this"
	case r.Source != "":
		return MarkInherited, "from " + sourceName(env, r.Source)
	default:
		return MarkDefault, ""
	}
}

func (v *View) labels(env Env, own any, explained map[string]bqconfig.Explained) []Label {
	mine, _ := own.(map[string]any)

	var out []Label

	for _, path := range slices.Sorted(maps.Keys(explained)) {
		key, ok := strings.CutPrefix(path, "labels.")
		if !ok {
			continue
		}

		e := explained[path]
		value, _ := e.Value.(string)
		_, here := mine[key]
		l := Label{Key: key, Value: value, Source: e.Source, SetHere: here}

		switch {
		case here && e.Source == v.Tab.Path:
			l.Note = "set here"
		case here:
			l.Note = "set here, but " + sourceName(env, e.Source) + " overrides it for this query"
		default:
			l.Note = "from " + sourceName(env, e.Source)
		}

		out = append(out, l)
	}

	// A label this file sets that a more specific level overrides.
	for _, key := range slices.Sorted(maps.Keys(mine)) {
		if _, ok := explained["labels."+key]; !ok {
			value, _ := mine[key].(string)
			out = append(out, Label{Key: key, Value: value, Source: v.Tab.Path, SetHere: true, Note: "set here"})
		}
	}

	return out
}

// sourceName names a configuration file for a note: "the Library file"
// for one of the tabs, else its path.
func sourceName(env Env, path string) string {
	if path == "" {
		return "the default"
	}

	for _, t := range env.Tabs {
		if t.Path == path {
			return "the " + t.Level.String() + " file"
		}
	}

	return path
}

// read returns a file's bytes and stamp; a missing file is empty.
func read(path string) ([]byte, Stamp, error) {
	data, err := fsbound.ReadFile(path, bqconfig.MaxFileBytes)

	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, Stamp{Hash: sha256.Sum256(nil)}, nil
	case errors.Is(err, fsbound.ErrTooLarge):
		return nil, Stamp{}, fmt.Errorf("%s is larger than %d KiB, the limit for a settings file", path, bqconfig.MaxFileBytes>>10)
	case err != nil:
		return nil, Stamp{}, err
	}

	return data, Stamp{Exists: true, Hash: sha256.Sum256(data)}, nil
}

func lookup(doc map[string]any, path []string) any {
	var cur any = doc

	for _, p := range path {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}

		if cur, ok = m[p]; !ok {
			return nil
		}
	}

	return cur
}
