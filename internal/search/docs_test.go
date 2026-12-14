package search

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"
)

// docRow is one row of the prefix table in docs/search-grammar.md.
type docRow struct {
	name    string
	aliases []string
	scope   string
}

// readPrefixTable reads the rows of the table under the "### 2.1" heading.
func readPrefixTable(doc string) []docRow {
	_, after, ok := strings.Cut(doc, "\n### 2.1 ")
	if !ok {
		return nil
	}

	var rows []docRow

	for line := range strings.SplitSeq(after, "\n") {
		if strings.HasPrefix(line, "### ") {
			break
		}

		if !strings.HasPrefix(line, "| `") {
			continue
		}

		cells := strings.Split(strings.Trim(line, "|"), "|")
		if len(cells) < 3 {
			continue
		}

		r := docRow{name: strings.TrimSuffix(strings.Trim(strings.TrimSpace(cells[0]), "`"), ":"), scope: strings.TrimSpace(cells[2])}
		for a := range strings.SplitSeq(cells[1], ",") {
			if a = strings.Trim(strings.TrimSpace(a), "`"); a != "" && a != "—" {
				r.aliases = append(r.aliases, strings.TrimSuffix(a, ":"))
			}
		}

		rows = append(rows, r)
	}

	return rows
}

// prefixTableMismatches compares the documented rows with the prefix table:
// the same prefixes in the same order, the same aliases, and an Applies-to
// cell equal to scopeText of the prefix's scope.
func prefixTableMismatches(rows []docRow, table []Prefix) []string {
	var out []string
	if len(rows) != len(table) {
		out = append(out, fmt.Sprintf("the docs list %d prefixes, the table %d", len(rows), len(table)))
	}

	for i := range min(len(rows), len(table)) {
		r, p := rows[i], table[i]
		if r.name != p.Name {
			out = append(out, fmt.Sprintf("row %d is %s:, the table's is %s:", i+1, r.name, p.Name))

			continue
		}

		if !slices.Equal(r.aliases, p.Aliases) {
			out = append(out, fmt.Sprintf("%s: aliases are %v in the docs, %v in the table", p.Name, r.aliases, p.Aliases))
		}

		if want := scopeText(p.Scope); r.scope != want {
			out = append(out, fmt.Sprintf("%s: applies to %q in the docs, %q in the table", p.Name, r.scope, want))
		}
	}

	return out
}

func TestDocsPrefixTableMatchesGrammar(t *testing.T) {
	doc, err := os.ReadFile("../../docs/search-grammar.md")
	if errors.Is(err, fs.ErrNotExist) {
		t.Skip("docs/search-grammar.md not found: the host run checks it") // a test binary copied to the VM
	}

	if err != nil {
		t.Fatal(err)
	}

	rows := readPrefixTable(string(doc))
	if len(rows) == 0 {
		t.Fatal("no prefix table under section 2.1")
	}

	for _, m := range prefixTableMismatches(rows, prefixes) {
		t.Error(m)
	}
}

// missingPrefixes returns the table's prefixes the paragraph of doc that
// holds marker does not name as `name:`.
func missingPrefixes(doc, marker string, table []Prefix) []string {
	var para string
	for p := range strings.SplitSeq(doc, "\n\n") {
		if strings.Contains(p, marker) {
			para = p

			break
		}
	}

	var out []string
	for _, p := range table {
		if !strings.Contains(para, "`"+p.Name+":`") {
			out = append(out, p.Name+":")
		}
	}

	return out
}

// TestTelescopeDocListsEveryPrefix keeps telescope.md's Find by Name list
// equal to the prefix table, so a new prefix cannot leave it stale.
func TestTelescopeDocListsEveryPrefix(t *testing.T) {
	doc, err := os.ReadFile("../../docs/telescope.md")
	if errors.Is(err, fs.ErrNotExist) {
		t.Skip("docs/telescope.md not found: the host run checks it") // a test binary copied to the VM
	}

	if err != nil {
		t.Fatal(err)
	}

	if missing := missingPrefixes(string(doc), "**Find by Name**", prefixes); len(missing) > 0 {
		t.Errorf("docs/telescope.md's Find by Name list lacks %v", missing)
	}

	// Negative control: a list without w: misses it.
	fixture := "Modes: **Find by Name** (`p:`, `ds:`).\n\nOther."
	if got := missingPrefixes(fixture, "**Find by Name**", prefixes[:3]); !slices.Equal(got, []string{"tb:"}) {
		t.Errorf("control missing = %v, want [tb:]", got)
	}
}

// TestDocsPrefixTableNegativeControl feeds the comparison a table with one
// wrong scope and one missing alias.
func TestDocsPrefixTableNegativeControl(t *testing.T) {
	doc := "# Doc\n\n### 2.1 Prefix Table\n\n| Prefix | Aliases | Applies to | Matches |\n| :--- | :--- | :--- | :--- |\n" +
		"| `p:` | — | Catalog | Project. |\n" +
		"| `j:` | — | Jobs | Job ID. |\n"
	table := []Prefix{
		{Name: "p", Scope: Catalog | Jobs},
		{Name: "j", Aliases: []string{"job"}, Scope: Jobs},
	}

	if got := prefixTableMismatches(readPrefixTable(doc), table); len(got) != 2 {
		t.Errorf("mismatches = %q, want 2", got)
	}
}
