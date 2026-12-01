package export

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/results"
)

// The LibreOffice round trip is opt-in: it needs soffice and takes
// seconds. Run it with
//
//	BQUI_LIBREOFFICE=1 go test -run LibreOffice ./internal/export
func requireLibreOffice(t *testing.T) string {
	t.Helper()

	if os.Getenv("BQUI_LIBREOFFICE") != "1" {
		t.Skip("set BQUI_LIBREOFFICE=1 to open the file in LibreOffice")
	}

	bin, err := exec.LookPath("soffice")
	if err != nil {
		t.Skip("soffice not found")
	}

	return bin
}

// loFilter converts the first sheet to CSV as shown: number formats
// applied, comma separated, double-quoted text, UTF-8.
const loFilter = "csv:Text - txt - csv (StarCalc):44,34,76,1,,0,false,true,true"

// toCSVInLibreOffice converts an XLSX file and returns its records.
func toCSVInLibreOffice(t *testing.T, bin string, xlsx []byte, name string) [][]string {
	t.Helper()

	dir := t.TempDir()
	in := filepath.Join(dir, name+".xlsx")

	if err := os.WriteFile(in, xlsx, 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()

	cmd := exec.CommandContext(ctx, bin, "-env:UserInstallation=file://"+filepath.ToSlash(filepath.Join(dir, "profile")),
		"--headless", "--convert-to", loFilter, "--outdir", dir, in)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("soffice: %v\n%s", err, out)
	}

	data, err := os.ReadFile(filepath.Join(dir, name+".csv"))
	if err != nil {
		t.Fatal(err)
	}

	r := csv.NewReader(bytes.NewReader(data))
	r.FieldsPerRecord = -1

	recs, err := r.ReadAll()
	if err != nil {
		t.Fatalf("%v in %q", err, data)
	}

	return recs
}

func libreOfficeFixture() ([]results.Field, [][]any) {
	fs := []results.Field{
		{Name: "int", Type: results.TypeInt64},
		{Name: "big_int", Type: results.TypeInt64},
		{Name: "num", Type: results.TypeNumeric},
		{Name: "big_num", Type: results.TypeBigNumeric},
		{Name: "float", Type: results.TypeFloat64},
		{Name: "nan", Type: results.TypeFloat64},
		{Name: "bool", Type: results.TypeBool},
		{Name: "date", Type: results.TypeDate},
		{Name: "old_date", Type: results.TypeDate},
		{Name: "datetime", Type: results.TypeDatetime},
		{Name: "ts", Type: results.TypeTimestamp},
		{Name: "ts_frac", Type: results.TypeTimestamp},
		{Name: "time", Type: results.TypeTime},
		{Name: "bytes", Type: results.TypeBytes},
		{Name: "text", Type: results.TypeString},
		{Name: "json", Type: results.TypeJSON},
		{Name: "items", Type: results.TypeStruct, Repeated: true, Fields: []results.Field{
			{Name: "sku", Type: results.TypeString},
		}},
	}
	ts := time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC)
	row := []any{
		int64(42), int64(math.MaxInt64), "12345.678", "123456789012345678901234567890",
		1.5, math.NaN(), true, "2024-01-01", "1899-12-31", "2024-01-01T12:00:00.250000",
		ts, ts.Add(250 * time.Millisecond), "06:30:00.125", []byte("hi"),
		"a\x01b, \"q\"", `{"a":1}`,
		[]any{[]any{"A-1"}, []any{"B-7"}},
	}
	second := make([]any, len(fs))
	second[0] = int64(7)
	second[len(fs)-1] = []any{}

	// The last millisecond of a day stays on its day, and the largest
	// TIMESTAMP stays inside Excel's range.
	edge := make([]any, len(fs))
	edge[9] = "2024-06-30T23:59:59.999999"
	edge[11] = time.Date(9999, 12, 31, 23, 59, 59, 999_999_000, time.UTC)
	edge[12] = "23:59:59.9996"
	edge[len(fs)-1] = []any{}

	return fs, [][]any{row, second, edge}
}

var libreOfficeWant = [][]string{
	{
		"int", "big_int", "num", "big_num", "float", "nan", "bool", "date", "old_date", "datetime",
		"ts", "ts_frac", "time", "bytes", "text", "json", "items.sku",
	},
	{
		"42", "9223372036854775807", "12345.678", "123456789012345678901234567890", "1.5", "NaN", "TRUE",
		"2024-01-01", "1899-12-31", "2024-01-01 12:00:00.250", "2024-01-01 12:00:00 UTC",
		"2024-01-01 12:00:00.250 UTC", "06:30:00.125", "aGk=", "a" + string(rune(0xFFFD)) + "b, \"q\"", `{"a":1}`, "A-1",
	},
	{"", "", "", "", "", "", "", "", "", "", "", "", "", "", "", "", "B-7"},
	{"7", "", "", "", "", "", "", "", "", "", "", "", "", "", "", "", ""},
	{
		"", "", "", "", "", "", "", "", "", "2024-06-30 23:59:59.999", "", "9999-12-31 23:59:59.999 UTC",
		"23:59:59.999", "", "", "", "",
	},
}

func TestXLSXOpensInLibreOffice(t *testing.T) {
	bin := requireLibreOffice(t)
	fs, rs := libreOfficeFixture()
	good := writeXLSX(t, fs, rs, Options{}, excelLimits)

	got := toCSVInLibreOffice(t, bin, good, "good")
	t.Logf("LibreOffice read %q", got)
	if len(got) != len(libreOfficeWant) {
		t.Fatalf("LibreOffice read %d lines, want %d: %q", len(got), len(libreOfficeWant), got)
	}

	for i, want := range libreOfficeWant {
		// LibreOffice drops trailing empty cells of a line.
		line := slices.Clone(got[i])
		for len(line) < len(want) {
			line = append(line, "")
		}

		if !slices.Equal(line, want) {
			t.Errorf("line %d\n got %q\nwant %q", i+1, line, want)
		}
	}

	// Negative control: a raw control character in one cell makes
	// LibreOffice drop the rest of the sheet, so the oracle notices a
	// broken file.
	bad := rezip(t, good, func(sheet []byte) []byte {
		return bytes.Replace(sheet, []byte(">A-1<"), []byte(">A-1\x01<"), 1)
	})

	got = toCSVInLibreOffice(t, bin, bad, "bad")
	t.Logf("the broken sheet reads as %d of %d lines: %q", len(got), len(libreOfficeWant), got)

	if len(got) >= len(libreOfficeWant) {
		t.Errorf("a broken sheet read as %d lines: %q", len(got), got)
	}
}

// rezip rewrites the sheet part of an XLSX package.
func rezip(t *testing.T, b []byte, edit func([]byte) []byte) []byte {
	t.Helper()

	parts := unzipParts(t, b)

	var buf bytes.Buffer

	zw := zip.NewWriter(&buf)

	for _, name := range xlsxPartNames {
		data := parts[name]
		if name == sheetPart {
			data = edit(data)
		}

		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}

		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}

	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}

	if strings.Count(string(parts[sheetPart]), "\x01") != 0 {
		t.Fatal("the good sheet already holds a control character")
	}

	return buf.Bytes()
}

// TestXLSXTableOpensInLibreOffice opens an Excel Table export: the cells
// show thousands separators, and LibreOffice reads the table (its filter
// survives a save as XLSX).
func TestXLSXTableOpensInLibreOffice(t *testing.T) {
	bin := requireLibreOffice(t)
	fs := []results.Field{
		{Name: "n", Type: results.TypeInt64},
		{Name: "n", Type: results.TypeFloat64}, // a duplicate name, renamed n2
		{Name: "num", Type: results.TypeNumeric},
		{Name: "big", Type: results.TypeInt64},
		{Name: "day", Type: results.TypeDate},
		{Name: "s", Type: results.TypeString},
	}
	rs := [][]any{
		{int64(1234567), 1234567.5, "12345.678", int64(math.MaxInt64), "2024-01-01", "x"},
		{int64(-5), 0.25, "10.10", int64(1), nil, nil},
	}
	b := writeXLSX(t, fs, rs, Options{Table: true}, excelLimits)

	got := toCSVInLibreOffice(t, bin, b, "table")
	want := [][]string{
		{"n", "n2", "num", "big", "day", "s"},
		{"1,234,567", "1,234,567.5", "12,345.678", "9223372036854775807", "2024-01-01", "x"},
		{"-5", "0.25", "10.10", "1", "", ""}, // the table keeps a line's trailing empty cells
	}

	if len(got) != len(want) {
		t.Fatalf("LibreOffice read %q, want %q", got, want)
	}

	for i := range want {
		if !slices.Equal(got[i], want[i]) {
			t.Errorf("line %d\n got %q\nwant %q", i+1, got[i], want[i])
		}
	}

	// Saved again by LibreOffice, the sheet keeps the table's filter.
	saved := unzipParts(t, convertInLibreOffice(t, bin, b, "table", "xlsx"))
	tables := 0

	for name := range saved {
		if strings.HasPrefix(name, "xl/tables/") {
			tables++
		}
	}

	if !strings.Contains(string(saved[sheetPart]), "<autoFilter") && tables == 0 {
		t.Error("LibreOffice dropped the table: no autoFilter and no table part in its save")
	}

	// Control: a plain export has no filter after the same round trip.
	plain := unzipParts(t, convertInLibreOffice(t, bin, writeXLSX(t, fs, rs, Options{}, excelLimits), "plain", "xlsx"))
	if strings.Contains(string(plain[sheetPart]), "<autoFilter") {
		t.Error("a plain export came back with a filter")
	}
}

// convertInLibreOffice converts an XLSX file with filter and returns the
// output file.
func convertInLibreOffice(t *testing.T, bin string, xlsx []byte, name, filter string) []byte {
	t.Helper()

	dir := t.TempDir()
	in := filepath.Join(dir, "in", name+".xlsx")

	if err := os.MkdirAll(filepath.Dir(in), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(in, xlsx, 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()

	cmd := exec.CommandContext(ctx, bin, "-env:UserInstallation=file://"+filepath.ToSlash(filepath.Join(dir, "profile")),
		"--headless", "--convert-to", filter, "--outdir", dir, in)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("soffice: %v\n%s", err, out)
	}

	data, err := os.ReadFile(filepath.Join(dir, name+"."+filter))
	if err != nil {
		t.Fatal(err)
	}

	return data
}
