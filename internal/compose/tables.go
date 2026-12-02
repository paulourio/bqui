package compose

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/paulourio/bqlang/lsp"
)

// Bounds of the table block (docs/compose.md, Bounds).
const (
	MaxTables           = 20
	MaxColumnsPerTable  = 500 // nested fields count
	MaxDescriptionRunes = 200
	MaxTableBlockBytes  = 64 << 10
	// MaxInstructionRefs caps the table names taken from the instruction;
	// bqpls accepts 64.
	MaxInstructionRefs = 16
	// MaxPickedTables caps the tables a box carries from a table's context
	// menu (Compose in Current Query…); with the other refs it stays under
	// the 64 extra refs bqpls accepts.
	MaxPickedTables = 8
	// maxRefBytes bounds one picked table name; longer ones are dropped.
	maxRefBytes = 1024
)

// RenderTables writes the table block: the tables the user picked from a
// table menu first, then the tables of the target statement, then the
// rest of the document's in order, then tables named in the instruction
// or in the query text (extraRefs) that the catalog cache holds. A picked
// table appears once, as picked, even when the query also uses it; any
// other table appears once per role. Cuts are noted in the block.
func RenderTables(res lsp.DocumentTablesResult, statement int, picked []string) string {
	entries := orderTables(res.Tables, statement)
	isPicked := func(ref string) bool { return containsRef(picked, ref) }

	var (
		b       strings.Builder
		omitted int
	)

	add := func(text string) bool {
		if b.Len()+len(text) > MaxTableBlockBytes {
			return false
		}

		b.WriteString(text)

		return true
	}

	shown := 0

	// A picked table is listed even before its schema loads: the name
	// alone tells the model which table the user means.
	for _, ref := range picked {
		if shown == MaxTables || !add(renderTable("picked", ref, pickedMeta(res, ref))) {
			omitted++

			continue
		}

		shown++
	}

	for _, e := range entries {
		if isPicked(e.Ref) {
			continue
		}

		if shown == MaxTables || !add(renderTable(e.Role, e.Ref, e.Meta)) {
			omitted++

			continue
		}

		shown++
	}

	for _, x := range res.Extra {
		if x.Meta == nil || isPicked(x.Ref) || slices.ContainsFunc(entries, func(e lsp.DocumentTableEntry) bool { return e.Ref == x.Ref }) {
			continue
		}

		if shown == MaxTables || !add(renderTable("named", x.Ref, x.Meta)) {
			omitted++

			continue
		}

		shown++
	}

	switch {
	case omitted > 0:
		fmt.Fprintf(&b, "-- (%d more tables omitted)\n", omitted)
	case res.Truncated:
		b.WriteString("-- (more tables omitted)\n")
	}

	return b.String()
}

// pickedMeta is the metadata bqpls returned for a picked table, looked up
// in the extra refs first, then in the query's tables; nil while bqpls has
// not loaded it.
func pickedMeta(res lsp.DocumentTablesResult, ref string) *lsp.TableMetaInfo {
	for _, x := range res.Extra {
		if x.Meta != nil && strings.EqualFold(x.Ref, ref) {
			return x.Meta
		}
	}

	for _, t := range res.Tables {
		if t.Meta != nil && strings.EqualFold(t.Ref, ref) {
			return t.Meta
		}
	}

	return nil
}

// containsRef reports whether refs holds ref; table names compare without
// case, as bqpls normalizes them.
func containsRef(refs []string, ref string) bool {
	return slices.ContainsFunc(refs, func(r string) bool { return strings.EqualFold(r, ref) })
}

// PickedRefs cleans the table names a box carries from table menus: no
// backticks or blanks, no repeats, no name over maxRefBytes, and at most
// MaxPickedTables of them. The page sends them, so they are bounded here.
func PickedRefs(in []string) []string {
	var out []string

	for _, r := range in {
		r = strings.Trim(strings.TrimSpace(r), "`")
		if r == "" || len(r) > maxRefBytes || containsRef(out, r) {
			continue
		}

		out = append(out, r)
		if len(out) == MaxPickedTables {
			break
		}
	}

	return out
}

// orderTables puts the target statement's tables first and drops repeats
// of the same table in the same role.
func orderTables(tables []lsp.DocumentTableEntry, statement int) []lsp.DocumentTableEntry {
	out := make([]lsp.DocumentTableEntry, 0, len(tables))

	seen := map[[2]string]bool{}
	pick := func(match func(lsp.DocumentTableEntry) bool) {
		for _, t := range tables {
			k := [2]string{t.Ref, t.Role}
			if match(t) && !seen[k] {
				seen[k] = true

				out = append(out, t)
			}
		}
	}

	pick(func(t lsp.DocumentTableEntry) bool { return t.Statement == statement })
	pick(func(lsp.DocumentTableEntry) bool { return true })

	return out
}

func renderTable(role, ref string, m *lsp.TableMetaInfo) string {
	var b strings.Builder

	fmt.Fprintf(&b, "-- %s: %s", role, ref)

	if m == nil {
		if role == "write" {
			b.WriteString("  (schema not loaded, or the table does not exist yet)\n")
		} else {
			b.WriteString("  (schema not loaded)\n")
		}

		return b.String()
	}

	if m.Type != "" {
		b.WriteString("  " + m.Type)
	}

	if m.NumBytes != nil {
		b.WriteString(" ~" + humanBytes(*m.NumBytes))
	}

	b.WriteString("\n")

	if layout := layoutLine(m); layout != "" {
		b.WriteString("--   " + layout + "\n")
	}

	writeColumns(&b, m)

	return b.String()
}

func layoutLine(m *lsp.TableMetaInfo) string {
	var parts []string

	if p := m.Partitioning; p != nil {
		var s string

		switch p.Kind {
		case "ingestion":
			s = fmt.Sprintf("PARTITION BY _PARTITIONTIME (%s)", strings.ToUpper(p.Type))
		case "range":
			s = fmt.Sprintf("PARTITION BY RANGE_BUCKET(%s)", p.Field)
		default:
			s = fmt.Sprintf("PARTITION BY %s (%s)", p.Field, strings.ToUpper(p.Type))
		}

		if m.RequirePartitionFilter {
			s += " (filter required)"
		}

		parts = append(parts, s)
	} else if m.RequirePartitionFilter {
		parts = append(parts, "(partition filter required)")
	}

	if len(m.Clustering) > 0 {
		parts = append(parts, "CLUSTER BY "+strings.Join(m.Clustering, ", "))
	}

	return strings.Join(parts, "  ")
}

func writeColumns(b *strings.Builder, m *lsp.TableMetaInfo) {
	width := 0
	for _, c := range m.Columns {
		width = max(width, min(len(c.Name), 32))
	}

	used := 0

	for i, c := range m.Columns {
		n := countColumns(c)
		if used+n > MaxColumnsPerTable && used > 0 {
			rest := 0
			for _, r := range m.Columns[i:] {
				rest += countColumns(r)
			}

			fmt.Fprintf(b, "-- (%d more columns omitted)\n", rest)

			return
		}

		used += n

		fmt.Fprintf(b, "%-*s %s,", width, c.Name, columnType(c, MaxColumnsPerTable))

		if d := oneLine(c.Description); d != "" {
			b.WriteString("  -- " + cutRunes(d, MaxDescriptionRunes))
		}

		b.WriteString("\n")
	}

	if m.ColumnsTruncated {
		b.WriteString("-- (more columns omitted)\n")
	}
}

// countColumns counts a column and its nested fields.
func countColumns(c lsp.TableColumnInfo) int {
	n := 1
	for _, f := range c.Fields {
		n += countColumns(f)
	}

	return n
}

// columnType renders a column's type in GoogleSQL, with RECORD fields as
// STRUCT<…> and REPEATED as ARRAY<…>, writing at most budget fields.
func columnType(c lsp.TableColumnInfo, budget int) string {
	t := sqlType(c.Type)

	if len(c.Fields) > 0 {
		var fields []string

		left := budget - 1
		for i, f := range c.Fields {
			if left <= 0 {
				fields = append(fields, fmt.Sprintf("… %d more fields", len(c.Fields)-i))

				break
			}

			fields = append(fields, f.Name+" "+columnType(f, left))
			left -= countColumns(f)
		}

		t = "STRUCT<" + strings.Join(fields, ", ") + ">"
	}

	switch strings.ToUpper(c.Mode) {
	case "REPEATED":
		return "ARRAY<" + t + ">"
	case "REQUIRED":
		return t + " NOT NULL"
	default:
		return t
	}
}

// sqlType maps the API's legacy type names to GoogleSQL.
func sqlType(t string) string {
	switch strings.ToUpper(t) {
	case "INTEGER":
		return "INT64"
	case "FLOAT":
		return "FLOAT64"
	case "BOOLEAN":
		return "BOOL"
	case "RECORD":
		return "STRUCT"
	default:
		return strings.ToUpper(t)
	}
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func humanBytes(n int64) string {
	const unit = 1000

	if n < unit {
		return fmt.Sprintf("%d B", n)
	}

	v := float64(n)
	for _, u := range []string{"KB", "MB", "GB", "TB"} {
		v /= unit
		if v < unit {
			return fmt.Sprintf("%.1f %s", v, u)
		}
	}

	return fmt.Sprintf("%.1f PB", v/unit)
}

// tableName matches a dotted table path: two or three parts, optionally in
// backticks. Project IDs may hold hyphens.
var tableName = regexp.MustCompile("`([A-Za-z][\\w-]*(?:\\.[A-Za-z_][\\w-]*){1,2})`" +
	`|\b([A-Za-z][\w-]*(?:\.[A-Za-z_]\w*){1,2})\b`)

// readPath matches a dotted table path after FROM or JOIN.
var readPath = regexp.MustCompile("(?i)\\b(?:FROM|JOIN)\\s+(?:" + tableName.String() + ")")

// Bounds of the query text scanned for table names.
const (
	// MaxQueryRefs caps the table names taken from the query text; with
	// MaxInstructionRefs it stays under the 64 extra refs bqpls accepts.
	MaxQueryRefs = 16
	// RefWindowBytes is the text scanned on each side of the cursor when
	// the cursor is in no known statement.
	RefWindowBytes = 32 << 10
)

// QueryRefs finds the table paths written after FROM or JOIN in query
// text. bqpls lists the tables of a statement only when it parses, so
// while the user is typing (an open CASE, a missing END) the statement's
// tables come from here instead, looked up as extra refs.
func QueryRefs(text string) []string {
	var out []string

	for len(out) < MaxQueryRefs {
		m := readPath.FindStringSubmatchIndex(text)
		if m == nil {
			break
		}

		g := 2 // the backticked path, else the bare one
		if m[g] < 0 {
			g = 4
		}

		if ref := text[m[g]:m[g+1]]; !slices.Contains(out, ref) {
			out = append(out, ref)
		}

		text = text[m[1]:]
	}

	return out
}

// refWindow is the text around offset at that QueryRefs scans when the
// cursor is in no known statement.
func refWindow(doc string, at int) string {
	at = clamp(at, len(doc))

	return doc[max(0, at-RefWindowBytes):min(len(doc), at+RefWindowBytes)]
}

// extraRefs are the table names bqpls looks up besides the tables of the
// statements that parse: the tables the user picked (PickedRefs), those
// named in the instruction, then those after FROM or JOIN in the target
// statement, or near the cursor when it is in no statement. Tables
// already listed are not shown twice.
func extraRefs(doc string, stmt Span, cursor int, instruction string, picked []string) []string {
	text := refWindow(doc, cursor)
	if s := clampSpan(stmt, len(doc)); !s.Empty() {
		text = doc[s.Start:min(s.End, s.Start+2*RefWindowBytes)]
	}

	refs := slices.Clone(picked)
	for _, ref := range slices.Concat(InstructionRefs(instruction), QueryRefs(text)) {
		if !containsRef(refs, ref) {
			refs = append(refs, ref)
		}
	}

	return refs
}

// InstructionRefs finds the table names written in an instruction, such as
// "join with sales.customer_dim", to look up with bqpls/documentTables.
// Names the catalog does not hold are left out of the block later, so a
// false match costs nothing.
func InstructionRefs(instruction string) []string {
	var out []string

	for _, m := range tableName.FindAllStringSubmatch(instruction, -1) {
		ref := m[1] + m[2]
		if !strings.Contains(ref, ".") || slices.Contains(out, ref) {
			continue
		}

		out = append(out, ref)
		if len(out) == MaxInstructionRefs {
			break
		}
	}

	return out
}
