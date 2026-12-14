package sqlorder

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/goccy/go-googlesql"
	"github.com/paulourio/bqlang"

	"github.com/paulourio/bqui/internal/sqlast"
)

// Bounds on user-entered ORDER BY clauses and rolling window sizes.
const (
	MaxOrderByBytes = 4096
	MaxWindowSize   = 10_000_000
	maxAliasBytes   = 300
	maxAliasBase    = 280
)

// Null order constants matching analyze.go.
const (
	NullsDefault = nullsAsDefault
	NullsFirst   = nullsFirst
	NullsLast    = nullsLast
)

// ExtendKind selects the derived column operation.
type ExtendKind uint8

// Supported derived column operations.
const (
	ExtendRollingMean ExtendKind = iota
	ExtendRollingMax
	ExtendAccSum
	ExtendECDF
)

// OrderItem is one normalized ORDER BY key parsed from user input or a query.
type OrderItem struct {
	Expr    string   // canonical SQL expression or quoted column path
	Path    []string // non-nil when Expr is a simple column/struct path
	Desc    bool
	HasDir  bool   // user explicitly wrote ASC or DESC
	Nulls   int    // NullsDefault, NullsFirst, NullsLast
	Collate string // COLLATE clause if any
}

// ExtendSpec describes a derived column added via |> EXTEND and |> ORDER BY.
type ExtendSpec struct {
	Kind       ExtendKind
	ColPath    []string    // clicked column path, e.g. ["total"] or ["s", "amount"]
	Alias      string      // output column name, e.g. "avg_total"
	WindowSize int         // 0 = unbounded; 1..MaxWindowSize = N-1 PRECEDING AND CURRENT ROW
	OrderBy    []OrderItem // required for avg/max/acc; outer order for ecdf
}

// OrderItemForPath builds an OrderItem for a column path and direction.
func OrderItemForPath(path []string, desc bool) OrderItem {
	return OrderItem{
		Expr: quotePath(path),
		Path: slices.Clone(path),
		Desc: desc,
	}
}

// Format returns the SQL fragment for one ORDER BY item using kw's keyword case.
func (it OrderItem) Format(lower bool) string {
	return it.format(keywords{lower: lower})
}

func (it OrderItem) format(kw keywords) string {
	base := it.Expr
	if it.Path != nil {
		base = quotePath(it.Path)
	}

	var b strings.Builder
	b.WriteString(base)

	if it.Collate != "" {
		b.WriteByte(' ')
		b.WriteString(it.Collate)
	}

	switch {
	case it.Desc:
		b.WriteString(kw.word(" DESC"))
	case it.HasDir:
		b.WriteString(kw.word(" ASC"))
	}

	switch it.Nulls {
	case NullsFirst:
		b.WriteString(kw.word(" NULLS FIRST"))
	case NullsLast:
		b.WriteString(kw.word(" NULLS LAST"))
	}

	return b.String()
}

// ValidateWindowSize parses the popover's window size input. Empty (after
// trimming whitespace) means unbounded (0). A positive integer up to
// MaxWindowSize is returned as-is. Signs, decimals, 0, and non-digits fail.
func ValidateWindowSize(input string) (int, error) {
	if len(input) > 32 {
		return 0, errors.New("should be empty or a positive number")
	}

	s := strings.TrimSpace(input)
	if s == "" {
		return 0, nil
	}

	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return 0, errors.New("should be empty or a positive number")
		}
	}

	n, err := strconv.Atoi(s)
	if err != nil || n > MaxWindowSize {
		return 0, fmt.Errorf("window size must be at most %s", formatIntCommas(MaxWindowSize))
	}

	if n < 1 {
		return 0, errors.New("should be empty or a positive number")
	}

	return n, nil
}

func formatIntCommas(n int) string {
	s := strconv.Itoa(n)
	if len(s) <= 3 {
		return s
	}

	var b strings.Builder

	rem := len(s) % 3
	if rem == 0 {
		rem = 3
	}

	b.WriteString(s[:rem])

	for i := rem; i < len(s); i += 3 {
		b.WriteByte(',')
		b.WriteString(s[i : i+3])
	}

	return b.String()
}

func extendPrefix(kind ExtendKind) string {
	switch kind {
	case ExtendRollingMean:
		return "avg"
	case ExtendRollingMax:
		return "max"
	case ExtendAccSum:
		return "acc"
	case ExtendECDF:
		return "ecdf"
	default:
		return "avg"
	}
}

func sanitizeAliasCol(colPath []string) string {
	sanitized := strings.Map(func(r rune) rune {
		if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' {
			return r
		}

		return '_'
	}, strings.Join(colPath, "_"))
	if sanitized == "" {
		return "col"
	}

	return sanitized
}

// DeriveAlias generates a unique BigQuery column alias for kind on colPath.
func DeriveAlias(kind ExtendKind, colPath []string, windowSize int, existing []string) string {
	base := extendPrefix(kind) + "_" + sanitizeAliasCol(colPath)
	if len(base) > maxAliasBase {
		base = base[:maxAliasBase]
	}

	taken := func(name string) bool {
		return slices.ContainsFunc(existing, func(c string) bool {
			return strings.EqualFold(c, name)
		})
	}

	if !taken(base) {
		return base
	}

	if windowSize > 0 && (kind == ExtendRollingMean || kind == ExtendRollingMax) {
		cand := fmt.Sprintf("%s_%d", base, windowSize)
		if len(cand) <= maxAliasBytes && !taken(cand) {
			return cand
		}
	}

	for i := 2; ; i++ {
		cand := fmt.Sprintf("%s_%d", base, i)
		if len(cand) > maxAliasBytes {
			trim := max(1, maxAliasBytes-len(fmt.Sprintf("_%d", i)))
			cand = fmt.Sprintf("%s_%d", base[:trim], i)
		}

		if !taken(cand) {
			return cand
		}
	}
}

// InferOrderBy extracts a usable ORDER BY string from sql's trailing order.
// It resolves ordinals against projected column names and returns "" when the
// query has no order or orders by a column absent from cols.
func InferOrderBy(sql string, cols []string) string {
	var out string

	err := withLast(sql, func(lq *lastQuery) error {
		keys := lq.orderKeys()
		if len(keys) == 0 {
			return nil
		}

		parts := make([]string, 0, len(keys))

		for _, k := range keys {
			part, ok := lq.inferredKeyText(k, cols)
			if !ok {
				return nil
			}

			parts = append(parts, part)
		}

		out = strings.Join(parts, ", ")

		return nil
	})
	if err != nil {
		return ""
	}

	return out
}

func (lq *lastQuery) inferredKeyText(k keyNode, cols []string) (string, bool) {
	if k.odd || k.rangeUnprojected {
		return "", false
	}

	var path []string

	switch {
	case k.Ordinal > 0:
		resolved, ok := lq.resolveOrdinal(k.Ordinal, cols)
		if !ok {
			return "", false
		}

		path = resolved
	case k.Path != nil:
		if len(cols) > 0 && !hasCol(cols, strings.Join(k.Path, ".")) {
			return "", false
		}

		path = k.Path
	default:
		if k.end <= k.start || lq.rangeRefsAfterPipe(k.expr) {
			return "", false
		}

		// Arbitrary expression: keep its exact source text (no unprojection check possible).
		return strings.TrimSpace(lq.sql[k.start:k.end]), true
	}

	item := OrderItem{
		Expr:    quotePath(path),
		Path:    path,
		Desc:    k.Desc,
		Nulls:   inferNullsModifier(k),
		Collate: k.collate,
	}

	return item.format(keywords{}), true
}

func inferNullsModifier(k keyNode) int {
	if k.nulls == nullsFirst && k.Desc {
		return NullsFirst
	}

	if k.nulls == nullsLast && !k.Desc {
		return NullsLast
	}

	return NullsDefault
}

func (lq *lastQuery) resolveOrdinal(ord int, cols []string) ([]string, bool) {
	if ord <= 0 {
		return nil, false
	}

	if name, known := lq.ordinalName(ord); known {
		if name == "" {
			return nil, false
		}

		if len(cols) > 0 && !hasCol(cols, name) {
			return nil, false
		}

		return []string{name}, true
	}

	if ord <= len(cols) {
		for _, c := range cols[:ord] {
			if strings.Contains(c, ".") {
				return nil, false
			}
		}

		return []string{cols[ord-1]}, true
	}

	return nil, false
}

func hasCol(cols []string, dotted string) bool {
	return slices.ContainsFunc(cols, func(c string) bool {
		return strings.EqualFold(c, dotted)
	})
}

type orderByInputError struct {
	msg string
}

func (e orderByInputError) Error() string {
	return e.msg
}

// ParseOrderBy parses a lazy user-entered ORDER BY string into normalized
// OrderItems. cols lists the visible result column names (may be nil).
func ParseOrderBy(input string, cols []string) ([]OrderItem, error) {
	if len(input) > MaxOrderByBytes {
		return nil, fmt.Errorf("Order by exceeds %d characters", MaxOrderByBytes)
	}

	cleaned := cleanLazyOrderBy(input)
	if cleaned == "" {
		return nil, errors.New("Order by is required")
	}

	items, err := parseOrderByClause(cleaned, cols)
	if err == nil {
		return items, nil
	}

	var uerr orderByInputError
	if errors.As(err, &uerr) {
		return nil, err
	}

	if len(cols) > 0 {
		if quoted, ok := quoteLazyOrderBy(cleaned, cols); ok && quoted != cleaned {
			items2, err2 := parseOrderByClause(quoted, cols)
			if err2 == nil {
				return items2, nil
			}

			if errors.As(err2, &uerr) {
				return nil, err2
			}
		}
	}

	return nil, errors.New("invalid ORDER BY expression")
}

func cleanLazyOrderBy(input string) string {
	s := strings.TrimSpace(input)

	// Strip optional leading "ORDER BY" (case-insensitive).
	words := scanWords(s, 0, len(s), 2)
	if len(words) == 2 && words[0].is("ORDER") && words[1].is("BY") {
		s = strings.TrimSpace(s[words[1].end:])
	}

	for {
		trimmed := strings.TrimRight(s, " \t\r\n,")
		if trimmed == s {
			break
		}

		s = trimmed
	}

	return strings.TrimSpace(s)
}

func parseOrderByClause(clause string, cols []string) ([]OrderItem, error) {
	prefix := "SELECT 1 ORDER BY "
	wrapped := prefix + clause

	var items []OrderItem

	err := bqlang.ParseScriptLocked(wrapped, func(out *googlesql.ParserOutput) error {
		lq, err := lastOf(wrapped, out)
		if err != nil || len(lq.pipes) > 0 || lq.limit != nil || lq.orderBy == nil {
			return errParse
		}

		for _, c := range sqlast.Children(lq.orderBy) {
			oe, ok := c.(*googlesql.ASTOrderingExpression)
			if !ok {
				continue
			}

			item, err := lq.parseOrderingItem(oe, cols)
			if err != nil {
				return err
			}

			items = append(items, item)
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	if len(items) == 0 {
		return nil, errors.New("Order by is required")
	}

	return items, nil
}

func (lq *lastQuery) parseOrderingItem(oe *googlesql.ASTOrderingExpression, cols []string) (OrderItem, error) {
	var item OrderItem

	k := keyNode{}
	k.Desc, _ = oe.Descending()

	if spec, err := oe.OrderingSpec(); err == nil {
		item.HasDir = spec == googlesql.ASTOrderingExpressionEnums_OrderingSpecAsc ||
			spec == googlesql.ASTOrderingExpressionEnums_OrderingSpecDesc
	}

	var exprNode googlesql.ASTNode

	for i, part := range sqlast.Children(oe) {
		if i > 0 {
			lq.modifier(&k, part)

			continue
		}

		exprNode = part

		switch e := part.(type) {
		case *googlesql.ASTPathExpression:
			item.Path = lq.pathNames(e)
		case *googlesql.ASTIntLiteral:
			return OrderItem{}, orderByInputError{msg: "Use column names instead of positions"}
		}
	}

	if k.odd || exprNode == nil {
		return OrderItem{}, errors.New("invalid ORDER BY expression")
	}

	if item.Path != nil {
		dotted := strings.Join(item.Path, ".")
		if len(cols) > 0 && !hasCol(cols, dotted) {
			return OrderItem{}, orderByInputError{msg: fmt.Sprintf("Unknown column %q", dotted)}
		}

		item.Expr = quotePath(item.Path)
	} else {
		item.Expr = strings.TrimSpace(lq.text(exprNode))
	}

	item.Desc = k.Desc
	item.Nulls = k.nulls
	item.Collate = k.collate

	return item, nil
}

// quoteLazyOrderBy attempts to backtick-quote column names in comma-separated
// segments that start with a known column name (handling reserved words like
// "order" or names containing spaces like "my col").
func quoteLazyOrderBy(clause string, cols []string) (string, bool) {
	segs := splitTopLevelCommas(clause)
	if len(segs) == 0 {
		return "", false
	}

	sortedCols := slices.Clone(cols)
	slices.SortFunc(sortedCols, func(a, b string) int { return len(b) - len(a) })

	changed := false

	for i, seg := range segs {
		s := strings.TrimSpace(seg)
		if s == "" {
			return "", false
		}

		for _, col := range sortedCols {
			n, ok := foldPrefix(s, col)
			if !ok {
				continue
			}

			if n == len(s) || isSpaceByte(s[n]) {
				quoted := quotePath(strings.Split(col, "."))
				segs[i] = quoted + s[n:]
				changed = true

				break
			}
		}
	}

	if !changed {
		return "", false
	}

	return strings.Join(segs, ", "), true
}

// foldPrefix reports whether s starts with prefix under Unicode case
// folding, rune by rune, and how many bytes of s that prefix takes (the
// two can differ: K, the Kelvin sign, folds to k).
func foldPrefix(s, prefix string) (int, bool) {
	n := 0

	for _, pr := range prefix {
		if n >= len(s) {
			return 0, false
		}

		sr, size := utf8.DecodeRuneInString(s[n:])
		if sr != pr && !strings.EqualFold(string(sr), string(pr)) {
			return 0, false
		}

		n += size
	}

	return n, true
}

func isSpaceByte(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r'
}

// splitTopLevelCommas splits s on commas outside (), single/double quotes, and backticks.
func splitTopLevelCommas(s string) []string {
	var (
		parts []string
		depth int
		quote byte
		esc   bool
		start int
	)

	for i := range len(s) {
		c := s[i]

		if quote != 0 {
			if esc {
				esc = false
				continue
			}

			if c == '\\' {
				esc = true
				continue
			}

			if c == quote {
				quote = 0
			}

			continue
		}

		switch c {
		case '\'', '"', '`':
			quote = c
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				parts = append(parts, s[start:i])
				start = i + 1
			}
		}
	}

	parts = append(parts, s[start:])

	return parts
}

// ExtendClause returns the canonical |> EXTEND step for spec.
func ExtendClause(spec ExtendSpec, lower bool) string {
	kw := keywords{lower: lower}
	col := quotePath(spec.ColPath)
	alias := quotePath([]string{spec.Alias})

	var expr string

	switch spec.Kind {
	case ExtendRollingMean:
		expr = rollingExpr("AVG", col, spec.WindowSize, spec.OrderBy, kw)
	case ExtendRollingMax:
		expr = rollingExpr("MAX", col, spec.WindowSize, spec.OrderBy, kw)
	case ExtendAccSum:
		expr = rollingExpr("SUM", col, 0, spec.OrderBy, kw)
	case ExtendECDF:
		expr = fmt.Sprintf("%s(%s %s, %s, %s() %s (%s %s %s %s %s))",
			kw.word("IF"), col, kw.word("IS NULL"), kw.word("NULL"),
			kw.word("CUME_DIST"), kw.word("OVER"),
			kw.word("PARTITION BY"), col, kw.word("IS NULL"),
			kw.word("ORDER BY"), col)
	}

	return kw.word("|> EXTEND ") + expr + kw.word(" AS ") + alias
}

func rollingExpr(fn, col string, windowSize int, orderBy []OrderItem, kw keywords) string {
	ord := formatOrderItems(orderBy, kw)

	frame := kw.word("UNBOUNDED PRECEDING")
	if windowSize == 1 {
		frame = kw.word("CURRENT ROW")
	} else if windowSize >= 2 {
		frame = strconv.Itoa(windowSize-1) + kw.word(" PRECEDING")
	}

	return fmt.Sprintf("%s(%s) %s (%s %s %s %s %s)",
		kw.word(fn), col, kw.word("OVER"), kw.word("ORDER BY"), ord,
		kw.word("ROWS BETWEEN"), frame, kw.word("AND CURRENT ROW"))
}

// OrderByClause returns the canonical |> ORDER BY step for items.
func OrderByClause(items []OrderItem, lower bool) string {
	kw := keywords{lower: lower}

	return kw.word("|> ORDER BY ") + formatOrderItems(items, kw)
}

func formatOrderItems(items []OrderItem, kw keywords) string {
	parts := make([]string, len(items))
	for i, it := range items {
		parts[i] = it.format(kw)
	}

	return strings.Join(parts, ", ")
}

var (
	errExtendUnplaced = &RefusalError{"bqui could not place the derived column"}
	errValueTable     = &RefusalError{"the query returns a value table"}
)

// PlanExtend returns the edits that append |> EXTEND and |> ORDER BY to sql's
// last query statement, dropping a redundant trailing ORDER BY (with no LIMIT)
// when it matches spec.OrderBy.
func PlanExtend(sql string, spec ExtendSpec) ([]Edit, error) {
	if len(spec.ColPath) == 0 || spec.Alias == "" {
		return nil, errExtendUnplaced
	}

	if spec.Kind != ExtendECDF && len(spec.OrderBy) == 0 {
		return nil, errExtendUnplaced
	}

	var edits []Edit

	err := withLast(sql, func(lq *lastQuery) error {
		spec = lq.collapseSpec(spec)

		if err := lq.checkNamed(spec.ColPath[0]); err != nil {
			return err
		}

		if lq.isValueTable() {
			return errValueTable
		}

		edits = lq.planExtend(spec)

		return nil
	})
	if err != nil {
		return nil, err
	}

	slices.SortFunc(edits, func(a, b Edit) int { return a.Start - b.Start })

	if !verifyExtendResult(Apply(sql, edits), len(spec.OrderBy) > 0) {
		return nil, errExtendUnplaced
	}

	return edits, nil
}

// PlanExtendAt is PlanExtend for sql that follows indent on its line in the document.
func PlanExtendAt(sql, indent string, spec ExtendSpec) ([]Edit, error) {
	edits, err := PlanExtend(indent+sql, spec)
	if err != nil {
		return nil, err
	}

	for i := range edits {
		edits[i].Start -= len(indent)
		edits[i].End -= len(indent)

		if edits[i].Start < 0 {
			return nil, errExtendUnplaced
		}
	}

	return edits, nil
}

// collapseSpec reads spec's column and ORDER BY paths, which the grid
// split on dots, back as the quoted dotted names the query writes
// (collapseDotted). It copies what it changes.
func (lq *lastQuery) collapseSpec(spec ExtendSpec) ExtendSpec {
	spec.ColPath = lq.collapseDotted(spec.ColPath)

	var items []OrderItem

	for i, it := range spec.OrderBy {
		p := lq.collapseDotted(it.Path)
		if len(p) == len(it.Path) {
			continue
		}

		if items == nil {
			items = slices.Clone(spec.OrderBy)
		}

		items[i].Path = p
		items[i].Expr = quotePath(p)
	}

	if items != nil {
		spec.OrderBy = items
	}

	return spec
}

func (lq *lastQuery) isValueTable() bool {
	if len(lq.pipes) > 0 {
		return false
	}

	sel := firstSelect(lq.expr)
	if sel == nil {
		return false
	}

	sa, err := sel.SelectAs()

	return err == nil && sa != nil
}

func (lq *lastQuery) planExtend(spec ExtendSpec) []Edit {
	kw := lq.keywordCase()
	extStep := ExtendClause(spec, kw.lower)

	stepsText := extStep
	if len(spec.OrderBy) > 0 {
		sep := lq.stepSeparator(lq.start)
		stepsText = extStep + sep + OrderByClause(spec.OrderBy, kw.lower)
	}

	if len(lq.pipes) > 0 {
		return lq.planPipeExtend(spec, kw, extStep, stepsText)
	}

	return lq.planClassicExtend(spec, kw, extStep, stepsText)
}

func (lq *lastQuery) planPipeExtend(spec ExtendSpec, kw keywords, extStep, stepsText string) []Edit {
	var edits []Edit

	switch p := lq.pipes[len(lq.pipes)-1].(type) {
	case *googlesql.ASTPipeOrderBy:
		if ed, ok := lq.replaceTrailingPipeOrder(p, spec, kw, extStep); ok {
			return []Edit{ed}
		}
	case *googlesql.ASTPipeAggregate:
		if keys, cuts := lq.aggregateOrder(p); len(keys) > 0 && lq.sameOrder(keys, spec.OrderBy) {
			for _, c := range cuts {
				if c[1] > c[0] {
					edits = append(edits, Edit{Start: c[0], End: c[1]})
				}
			}
		}
	}

	return append(edits, lq.appendStep(stepsText))
}

func (lq *lastQuery) replaceTrailingPipeOrder(p *googlesql.ASTPipeOrderBy, spec ExtendSpec, kw keywords, extStep string) (Edit, bool) {
	ob, err := p.OrderBy()
	if err != nil || ob == nil || !lq.sameOrder(lq.keysOf(ob), spec.OrderBy) {
		return Edit{}, false
	}

	pStart, _ := sqlast.Span(p)
	text := extStep
	if len(spec.OrderBy) > 0 {
		text += lq.stepSeparator(pStart) + OrderByClause(spec.OrderBy, kw.lower)
	}

	return Edit{Start: pStart, End: lq.end, Text: text}, true
}

func (lq *lastQuery) planClassicExtend(spec ExtendSpec, kw keywords, extStep, stepsText string) []Edit {
	var edits []Edit

	dropOrder := lq.orderBy != nil && lq.limit == nil && lq.sameOrder(lq.keysOf(lq.orderBy), spec.OrderBy)

	// Parenthesize an unparenthesized set operation when pipes attach directly to it.
	if _, isSetOp := lq.expr.(*googlesql.ASTSetOperation); isSetOp && lq.limit == nil && (lq.orderBy == nil || dropOrder) {
		es, ee := sqlast.Span(lq.expr)
		edits = append(edits,
			Edit{Start: es, End: es, Text: "("},
			Edit{Start: ee, End: ee, Text: ")"},
		)
	}

	if dropOrder {
		cutStart := lq.orderByCutStart(lq.orderBy)
		sep := lq.stepSeparator(lq.start)
		text := sep + extStep
		if len(spec.OrderBy) > 0 {
			text += sep + OrderByClause(spec.OrderBy, kw.lower)
		}

		return append(edits, Edit{Start: cutStart, End: lq.end, Text: text})
	}

	return append(edits, lq.appendStep(stepsText))
}

// stepSeparator returns "\n" + indent for multi-line queries (reading indent
// from anchor's line when anchor starts its line) or " " for single-line queries.
func (lq *lastQuery) stepSeparator(anchor int) string {
	if !strings.Contains(lq.sql[lq.start:lq.end], "\n") {
		return " "
	}

	line := strings.LastIndexByte(lq.sql[:anchor], '\n') + 1
	indent := lq.sql[line:anchor]

	if strings.TrimLeft(indent, " \t") != "" {
		line = strings.LastIndexByte(lq.sql[:lq.start], '\n') + 1
		indent = lq.sql[line:lq.start]

		if strings.TrimLeft(indent, " \t") != "" {
			indent = ""
		}
	}

	return "\n" + indent
}

// orderByCutStart returns the start offset for removing ob along with its
// preceding blanks (and its own leading newline if ob starts its line).
func (lq *lastQuery) orderByCutStart(ob *googlesql.ASTOrderBy) int {
	cut, _ := sqlast.Span(ob)

	for cut > lq.start && (lq.sql[cut-1] == ' ' || lq.sql[cut-1] == '\t') {
		cut--
	}

	if cut > lq.start && lq.sql[cut-1] == '\n' {
		cut--
		if cut > lq.start && lq.sql[cut-1] == '\r' {
			cut--
		}
	}

	return cut
}

func (lq *lastQuery) sameOrder(existing []keyNode, want []OrderItem) bool {
	if len(existing) == 0 || len(existing) != len(want) {
		return false
	}

	for i, k := range existing {
		if !lq.sameOrderKey(k, want[i]) {
			return false
		}
	}

	return true
}

func (lq *lastQuery) sameOrderKey(k keyNode, w OrderItem) bool {
	if k.odd || k.Ordinal > 0 || k.rangeUnprojected {
		return false
	}

	switch {
	case k.Path != nil && w.Path != nil:
		if !samePath(k.Path, w.Path) {
			return false
		}
	case k.Path == nil && w.Path == nil:
		if !sameNormalizedExpr(lq.keyExprText(k), w.Expr) {
			return false
		}
	default:
		return false
	}

	if k.Desc != w.Desc {
		return false
	}

	if effectiveNulls(k.Desc, k.nulls) != effectiveNulls(w.Desc, w.Nulls) {
		return false
	}

	return strings.EqualFold(strings.TrimSpace(k.collate), strings.TrimSpace(w.Collate))
}

func (lq *lastQuery) keyExprText(k keyNode) string {
	if k.exprEnd > k.exprStart {
		return strings.TrimSpace(lq.sql[k.exprStart:k.exprEnd])
	}

	return ""
}

func effectiveNulls(desc bool, nulls int) int {
	if nulls != NullsDefault {
		return nulls
	}

	if desc {
		return NullsLast
	}

	return NullsFirst
}

func sameNormalizedExpr(a, b string) bool {
	return strings.Join(strings.Fields(a), " ") == strings.Join(strings.Fields(b), " ")
}

func verifyExtendResult(sql string, expectOrderBy bool) bool {
	var ok bool

	if err := withLast(sql, func(lq *lastQuery) error {
		n := len(lq.pipes)
		if expectOrderBy {
			if n < 2 {
				return nil
			}

			_, isExt := lq.pipes[n-2].(*googlesql.ASTPipeExtend)
			_, isOrd := lq.pipes[n-1].(*googlesql.ASTPipeOrderBy)
			ok = isExt && isOrd

			return nil
		}

		if n < 1 {
			return nil
		}

		_, ok = lq.pipes[n-1].(*googlesql.ASTPipeExtend)

		return nil
	}); err != nil {
		return false
	}

	return ok
}
