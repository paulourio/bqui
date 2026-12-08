package app

import (
	"cmp"
	"encoding/hex"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/sqlorder"
)

const maxFakeDeriveChain = 8

type fakeOrderKey struct {
	Col  string
	Desc bool
}

type fakeDeriveStep struct {
	Kind    sqlorder.ExtendKind
	Col     string
	Win     int
	OrderBy []fakeOrderKey
	Alias   string
}

var (
	fakeDeriveRe = regexp.MustCompile(`(?s)^-- bqui: add column ([^\n]+) to job [^\n]+\nFROM ` + "`" + FakeProject + `\.` + FakeStorageDataset + `\.([^` + "`" + `]+)` + "`" + `\n\|> EXTEND ([^\n]+)(?:\n\|> ORDER BY ([^\n]+))?$`)
	fakeWinPreRe = regexp.MustCompile(`(?i)ROWS BETWEEN (\d+) PRECEDING AND CURRENT ROW`)
	fakeOverRe   = regexp.MustCompile(`(?i)\bOVER\s*\(\s*ORDER BY\s+(.+?)\s+ROWS BETWEEN`)
	fakeFuncRe   = regexp.MustCompile(`(?i)^(AVG|MAX|SUM)\(([^)]+)\)`)
	fakeEcdfRe   = regexp.MustCompile(`(?i)CUME_DIST\(\)\s+OVER\s*\([^)]*ORDER BY\s+([^)]+)\)`)
)

func parseFakeDeriveSQL(sql string) (srcTable string, step fakeDeriveStep, ok bool) {
	m := fakeDeriveRe.FindStringSubmatch(strings.TrimSpace(sql))
	if m == nil {
		return "", fakeDeriveStep{}, false
	}

	alias := strings.TrimSpace(m[1])
	srcTable = strings.TrimSpace(m[2])
	extLine := strings.TrimSpace(m[3])

	asIdx := strings.LastIndex(strings.ToUpper(extLine), " AS ")
	if asIdx < 0 {
		return "", fakeDeriveStep{}, false
	}

	expr := strings.TrimSpace(extLine[:asIdx])
	step.Alias = alias

	switch {
	case fakeEcdfRe.MatchString(expr):
		step.Kind = sqlorder.ExtendECDF
		em := fakeEcdfRe.FindStringSubmatch(expr)
		step.Col = unquoteFakeIdent(em[1])
	case fakeFuncRe.MatchString(expr):
		fm := fakeFuncRe.FindStringSubmatch(expr)

		switch strings.ToUpper(fm[1]) {
		case "AVG":
			step.Kind = sqlorder.ExtendRollingMean
		case "MAX":
			step.Kind = sqlorder.ExtendRollingMax
		case "SUM":
			step.Kind = sqlorder.ExtendAccSum
		}

		step.Col = unquoteFakeIdent(fm[2])
		step.Win = parseFakeWindow(expr)
	default:
		return "", fakeDeriveStep{}, false
	}

	if ordText := strings.TrimSpace(m[4]); ordText != "" {
		step.OrderBy = parseFakeOrderKeys(ordText)
	} else if om := fakeOverRe.FindStringSubmatch(expr); om != nil {
		step.OrderBy = parseFakeOrderKeys(om[1])
	}

	if step.Kind != sqlorder.ExtendECDF && len(step.OrderBy) == 0 {
		return "", fakeDeriveStep{}, false
	}

	return srcTable, step, true
}

func parseFakeWindow(expr string) int {
	upper := strings.ToUpper(expr)
	if strings.Contains(upper, "ROWS BETWEEN CURRENT ROW AND CURRENT ROW") {
		return 1
	}

	if pm := fakeWinPreRe.FindStringSubmatch(expr); pm != nil {
		if k, err := strconv.Atoi(pm[1]); err == nil && k >= 1 {
			return k + 1
		}
	}

	return 0
}

func parseFakeOrderKeys(text string) []fakeOrderKey {
	items, err := sqlorder.ParseOrderBy(text, nil)
	if err != nil {
		return nil
	}

	keys := make([]fakeOrderKey, len(items))
	for i, it := range items {
		col := it.Expr
		if it.Path != nil {
			col = strings.Join(it.Path, ".")
		} else {
			col = unquoteFakeIdent(col)
		}

		keys[i] = fakeOrderKey{Col: col, Desc: it.Desc}
	}

	return keys
}

func unquoteFakeIdent(s string) string {
	parts := strings.Split(strings.TrimSpace(s), ".")
	for i, p := range parts {
		p = strings.TrimSpace(p)
		p = strings.TrimPrefix(p, "`")
		p = strings.TrimSuffix(p, "`")
		parts[i] = p
	}

	return strings.Join(parts, ".")
}

func encodeFakeDeriveTable(baseTable string, step fakeDeriveStep) (string, bool) {
	_, _, _, steps, ok := parseFakeStorageTable(baseTable)
	if !ok || len(steps) >= maxFakeDeriveChain {
		return "", false
	}

	var ordParts []string
	for _, k := range step.OrderBy {
		dir := "0"
		if k.Desc {
			dir = "1"
		}

		ordParts = append(ordParts, k.Col+":"+dir)
	}

	raw := fmt.Sprintf("%d|%s|%d|%s|%s", step.Kind, step.Col, step.Win, step.Alias, strings.Join(ordParts, ","))

	return baseTable + "__drv_" + hex.EncodeToString([]byte(raw)), true
}

func parseFakeBaseTable(base string) (n int, sortCol string, sortDesc, ok bool) {
	numStr := base
	if pre, spec, sorted := strings.Cut(base, "_by_"); sorted {
		numStr = pre

		col, dir, hasDir := strings.CutLast(spec, "_")
		if !hasDir {
			return 0, "", false, false
		}

		sortCol, sortDesc = col, dir == "desc"
	}

	n, err := strconv.Atoi(numStr)
	if err != nil || n < 0 || n > fakeMaxRows {
		return 0, "", false, false
	}

	return n, sortCol, sortDesc, true
}

func parseFakeDeriveStep(hx string) (fakeDeriveStep, bool) {
	b, err := hex.DecodeString(hx)
	if err != nil {
		return fakeDeriveStep{}, false
	}

	fields := strings.Split(string(b), "|")
	if len(fields) != 5 {
		return fakeDeriveStep{}, false
	}

	kindNum, err1 := strconv.Atoi(fields[0])
	winNum, err2 := strconv.Atoi(fields[2])
	if err1 != nil || err2 != nil || kindNum < int(sqlorder.ExtendRollingMean) || kindNum > int(sqlorder.ExtendECDF) {
		return fakeDeriveStep{}, false
	}

	var ord []fakeOrderKey
	if fields[4] != "" {
		for item := range strings.SplitSeq(fields[4], ",") {
			col, dir, hasColon := strings.Cut(item, ":")
			if !hasColon {
				return fakeDeriveStep{}, false
			}

			ord = append(ord, fakeOrderKey{Col: col, Desc: dir == "1"})
		}
	}

	return fakeDeriveStep{
		Kind:    sqlorder.ExtendKind(kindNum),
		Col:     fields[1],
		Win:     winNum,
		Alias:   fields[3],
		OrderBy: ord,
	}, true
}

func parseFakeStorageTable(table string) (n int, sortCol string, sortDesc bool, steps []fakeDeriveStep, ok bool) {
	rest, hasPrefix := strings.CutPrefix(table, fakeStorageTable)
	if !hasPrefix {
		return 0, "", false, nil, false
	}

	parts := strings.Split(rest, "__drv_")
	if len(parts)-1 > maxFakeDeriveChain {
		return 0, "", false, nil, false
	}

	n, sortCol, sortDesc, ok = parseFakeBaseTable(parts[0])
	if !ok {
		return 0, "", false, nil, false
	}

	for _, hx := range parts[1:] {
		step, ok := parseFakeDeriveStep(hx)
		if !ok {
			return 0, "", false, nil, false
		}

		steps = append(steps, step)
	}

	return n, sortCol, sortDesc, steps, true
}

func fakeOrdersSchemaWith(steps []fakeDeriveStep) *bigquery.TableSchema {
	sc := FakeOrdersSchema()
	for _, st := range steps {
		sc.Fields = append(sc.Fields, &bigquery.TableFieldSchema{Name: st.Alias, Type: "FLOAT"})
	}

	return sc
}

func fakeInitialOrder(n int, sortCol string, sortDesc bool) ([]int, bool) {
	if sortCol != "" {
		return FakeSortedOrders(n, sortCol, sortDesc)
	}

	order := make([]int, n)
	for i := range order {
		order[i] = i
	}

	return order, true
}

// fakeComputeDerived evaluates derived columns and final row order for n fake orders.
func fakeComputeDerived(n int, sortCol string, sortDesc bool, steps []fakeDeriveStep) (order []int, vals [][]float64, ok bool) {
	order, ok = fakeInitialOrder(n, sortCol, sortDesc)
	if !ok {
		return nil, nil, false
	}

	computed := make(map[string][]float64, len(steps))
	vals = make([][]float64, len(steps))

	for si, st := range steps {
		if !fakeHasKnownColumn(st.Col, computed) {
			return nil, nil, false
		}

		colVals := make([]float64, n)
		if st.Kind == sqlorder.ExtendECDF {
			order = computeECDFStep(order, st, computed, colVals)
		} else {
			sortFakeRows(order, st.OrderBy, computed)
			computeWindowSeries(order, st, computed, colVals)
		}

		computed[st.Alias] = colVals
		vals[si] = colVals
	}

	return order, vals, true
}

func computeECDFStep(order []int, st fakeDeriveStep, computed map[string][]float64, out []float64) []int {
	ecdfOrder := slices.Clone(order)
	sortFakeRows(ecdfOrder, []fakeOrderKey{{Col: st.Col}}, computed)

	n := len(ecdfOrder)
	for i := 0; i < n; {
		v, _ := fakeNumericVal(st.Col, ecdfOrder[i], computed)
		j := i + 1

		for j < n {
			vj, _ := fakeNumericVal(st.Col, ecdfOrder[j], computed)
			if vj != v {
				break
			}

			j++
		}

		cd := float64(j) / float64(n)
		for k := i; k < j; k++ {
			out[ecdfOrder[k]] = cd
		}

		i = j
	}

	if len(st.OrderBy) > 0 {
		sortFakeRows(order, st.OrderBy, computed)

		return order
	}

	return ecdfOrder
}

func computeWindowSeries(order []int, st fakeDeriveStep, computed map[string][]float64, out []float64) {
	switch st.Kind {
	case sqlorder.ExtendRollingMean:
		computeRollingMean(order, st.Col, st.Win, computed, out)
	case sqlorder.ExtendAccSum:
		computeAccSum(order, st.Col, computed, out)
	case sqlorder.ExtendRollingMax:
		computeRollingMax(order, st.Col, st.Win, computed, out)
	case sqlorder.ExtendECDF:
	}
}

func computeRollingMean(order []int, col string, win int, computed map[string][]float64, out []float64) {
	var sum float64

	for i, id := range order {
		v, _ := fakeNumericVal(col, id, computed)
		sum += v

		cnt := i + 1
		if win > 0 && i >= win {
			oldV, _ := fakeNumericVal(col, order[i-win], computed)
			sum -= oldV
			cnt = win
		} else if win > 0 {
			cnt = min(i+1, win)
		}

		out[id] = sum / float64(cnt)
	}
}

func computeAccSum(order []int, col string, computed map[string][]float64, out []float64) {
	var sum float64

	for _, id := range order {
		v, _ := fakeNumericVal(col, id, computed)
		sum += v
		out[id] = sum
	}
}

func computeRollingMax(order []int, col string, win int, computed map[string][]float64, out []float64) {
	deque := make([]int, 0, min(len(order), max(win, 1)))

	for i, id := range order {
		v, _ := fakeNumericVal(col, id, computed)
		if win > 0 && len(deque) > 0 && deque[0] <= i-win {
			deque = deque[1:]
		}

		for len(deque) > 0 {
			backV, _ := fakeNumericVal(col, order[deque[len(deque)-1]], computed)
			if backV > v {
				break
			}

			deque = deque[:len(deque)-1]
		}

		deque = append(deque, i)
		mv, _ := fakeNumericVal(col, order[deque[0]], computed)
		out[id] = mv
	}
}

func fakeHasKnownColumn(col string, computed map[string][]float64) bool {
	if _, ok := computed[col]; ok {
		return true
	}

	switch strings.ToLower(col) {
	case "order_id", "created_at", "total":
		return true
	}

	return false
}

func fakeNumericVal(col string, id int, computed map[string][]float64) (float64, bool) {
	if vs, ok := computed[col]; ok {
		return vs[id], true
	}

	switch strings.ToLower(col) {
	case "order_id":
		return float64(id + 1), true
	case "total":
		return float64(id%1000) * 1.25, true
	case "created_at":
		return float64(1_704_067_200_000_000 + int64(id)*3_600_000_000), true
	}

	return math.NaN(), false
}

func sortFakeRows(ids []int, keys []fakeOrderKey, computed map[string][]float64) {
	if len(keys) == 0 {
		return
	}

	slices.SortStableFunc(ids, func(a, b int) int {
		for _, k := range keys {
			c := compareFakeCol(k.Col, a, b, computed)
			if c == 0 {
				continue
			}

			if k.Desc {
				return -c
			}

			return c
		}

		return 0
	})
}

func compareFakeCol(col string, a, b int, computed map[string][]float64) int {
	if va, ok := fakeNumericVal(col, a, computed); ok {
		vb, _ := fakeNumericVal(col, b, computed)

		return cmp.Compare(va, vb)
	}

	switch strings.ToLower(col) {
	case "customer.name":
		return cmp.Compare(fakeNames[a%len(fakeNames)], fakeNames[b%len(fakeNames)])
	case "customer.tier":
		return cmp.Compare(fakeTiers[a%len(fakeTiers)], fakeTiers[b%len(fakeTiers)])
	}

	// Unknown expression fallback keeps stable order by order_id.
	return cmp.Compare(a, b)
}
