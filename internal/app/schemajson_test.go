package app

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/results"
)

// The golden files are bq's own formatting: `bq show --schema
// --format=prettyjson` prints schema.fields (frontend/utils.py:1486-1489)
// with json.dumps(obj, sort_keys=True, indent=2) (bq_utils.py:424).
// Each file is a fixed point of that formatter; check or rebuild with
//
//	python3 -c 'import json,sys; print(json.dumps(json.load(sys.stdin), sort_keys=True, indent=2, ensure_ascii=False), end="")' < testdata/schema_api.json
//	python3 -c 'import json,sys; print(json.dumps(json.load(sys.stdin), sort_keys=True, indent=2), end="")' < testdata/schema_api_ascii.json
//
// The first keeps non-ASCII text as UTF-8, as SchemaJSON does; the
// second is ASCII only, so it is bq's exact output. Both cover a
// three-level RECORD with REPEATED and REQUIRED modes, policyTags,
// maxLength, precision and scale, defaultValueExpression, collation,
// roundingMode, a RANGE's rangeElementType, timestampPrecision, and a
// description with <, &, quotes, a backslash, \n, \t and U+001F.
//
// The files are embedded: make vm-test copies only the test binaries.
func TestSchemaJSONGolden(t *testing.T) {
	for name, want := range map[string][]byte{"schema_api.json": schemaAPIJSON, "schema_api_ascii.json": schemaAPIASCII} {
		t.Run(name, func(t *testing.T) {
			var fields []*bigquery.TableFieldSchema
			if err := json.Unmarshal(want, &fields); err != nil {
				t.Fatal(err)
			}

			got, err := SchemaJSON(fields)
			if err != nil {
				t.Fatal(err)
			}

			if got != string(want) {
				t.Errorf("SchemaJSON differs from bq's formatting:\n got: %q\nwant: %q", got, want)
			}
		})
	}
}

func TestSchemaJSONEmpty(t *testing.T) {
	for _, fields := range [][]*bigquery.TableFieldSchema{nil, {}} {
		got, err := SchemaJSON(fields)
		if err != nil || got != "[]" {
			t.Errorf("SchemaJSON(%#v) = %q, %v; want [], nil", fields, got, err)
		}
	}
}

var (
	//go:embed testdata/schema_api.json
	schemaAPIJSON []byte
	//go:embed testdata/schema_api_ascii.json
	schemaAPIASCII []byte
)

func goldenFields(t *testing.T) []*bigquery.TableFieldSchema {
	t.Helper()

	var fields []*bigquery.TableFieldSchema
	if err := json.Unmarshal(schemaAPIJSON, &fields); err != nil {
		t.Fatal(err)
	}

	return fields
}

// schemaReq is a CopySchema request whose loader returns tbl and counts
// its calls in *loads.
func schemaReq(tbl *bigquery.Table, path []string, loads *int) CopyRequest {
	return CopyRequest{Kind: CopySchema, Schema: &SchemaCopy{
		Name: "p.d.t",
		Path: path,
		Load: func(context.Context) (*bigquery.Table, error) {
			*loads++

			return tbl, nil
		},
	}}
}

func TestBuildCopySchema(t *testing.T) {
	fields := goldenFields(t)
	tbl := &bigquery.Table{Schema: &bigquery.TableSchema{Fields: fields}}

	want, err := SchemaJSON(fields)
	if err != nil {
		t.Fatal(err)
	}

	loads := 0

	res := BuildCopy(t.Context(), schemaReq(tbl, nil, &loads))
	if res.Text != want || res.Msg != "" {
		t.Errorf("whole schema: Text equal %v, Msg %q", res.Text == want, res.Msg)
	}

	if loads != 1 {
		t.Errorf("Load called %d times, want 1", loads)
	}

	// A RECORD field copies as one object with its subfields.
	res = BuildCopy(t.Context(), schemaReq(tbl, []string{"outer", "middle"}, &loads))

	var f bigquery.TableFieldSchema
	if err := json.Unmarshal([]byte(res.Text), &f); err != nil {
		t.Fatalf("field copy %q: %v", res.Text, err)
	}

	if f.Name != "middle" || len(f.Fields) != 2 || f.Fields[0].Name != "inner" {
		t.Errorf("field copy = %+v, want outer.middle with inner and note", f)
	}

	if !strings.HasPrefix(res.Text, "{\n  \"fields\": [") {
		t.Errorf("field copy starts %q, want an indented object", res.Text[:min(20, len(res.Text))])
	}

	res = BuildCopy(t.Context(), schemaReq(tbl, []string{"outer", "nope"}, &loads))
	if res.Text != "" || res.Msg != "Nothing copied: p.d.t has no field outer.nope." {
		t.Errorf("missing field: %+v", res)
	}

	// The field path matches names, not a dotted string.
	if SchemaFieldAt(fields, []string{"outer.middle"}) != nil {
		t.Error("SchemaFieldAt split a name on its dot")
	}
}

func TestBuildCopySchemaNoColumns(t *testing.T) {
	for name, tbl := range map[string]*bigquery.Table{
		"nil table":    nil,
		"nil schema":   {},
		"empty fields": {Schema: &bigquery.TableSchema{Fields: []*bigquery.TableFieldSchema{}}},
	} {
		loads := 0

		res := BuildCopy(t.Context(), schemaReq(tbl, nil, &loads))
		if res.Text != "" || res.Msg != "Nothing copied: p.d.t has no columns." {
			t.Errorf("%s: %+v", name, res)
		}
	}
}

func TestBuildCopySchemaLoadError(t *testing.T) {
	req := CopyRequest{Kind: CopySchema, Schema: &SchemaCopy{
		Name: "p.d.t",
		Load: func(context.Context) (*bigquery.Table, error) { return nil, errors.New("403 denied") },
	}}

	res := BuildCopy(t.Context(), req)
	if res.Text != "" || res.Msg != "Nothing copied: could not load the schema of p.d.t: 403 denied" {
		t.Errorf("load error: %+v", res)
	}

	// A cancelled copy says nothing.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	loads := 0
	tbl := &bigquery.Table{Schema: &bigquery.TableSchema{Fields: goldenFields(t)}}

	if res := BuildCopy(ctx, schemaReq(tbl, nil, &loads)); res != (CopyResult{}) {
		t.Errorf("cancelled: %+v, want empty", res)
	}
}

func TestBuildCopySchemaCap(t *testing.T) {
	tbl := &bigquery.Table{Schema: &bigquery.TableSchema{Fields: goldenFields(t)}}

	full, err := SchemaJSON(tbl.Schema.Fields)
	if err != nil {
		t.Fatal(err)
	}

	n := len(full)
	loads := 0

	// Control: a limit of exactly the text's size copies it whole.
	req := schemaReq(tbl, nil, &loads)
	req.Limits = results.CopyLimits{Bytes: n}

	if res := BuildCopy(t.Context(), req); res.Text != full || res.Msg != "" {
		t.Errorf("limit n: Text equal %v, Msg %q", res.Text == full, res.Msg)
	}

	req.Limits = results.CopyLimits{Bytes: n - 1}

	res := BuildCopy(t.Context(), req)

	want := "Nothing copied: the schema of p.d.t is more than the " + Bytes(int64(n-1)) + " a copy holds."
	if res.Text != "" || res.Msg != want {
		t.Errorf("limit n-1: %+v, want Msg %q", res, want)
	}

	req = schemaReq(tbl, []string{"outer"}, &loads)
	req.Limits = results.CopyLimits{Bytes: 10}

	if res := BuildCopy(t.Context(), req); !strings.HasPrefix(res.Msg, "Nothing copied: the field outer of p.d.t is more than") {
		t.Errorf("field over the limit: %+v", res)
	}
}

// TestBuildCopySchemaRealCap crosses MaxCopyBytes with one field whose
// description fills the text to the cap (run it under ulimit -v).
func TestBuildCopySchemaRealCap(t *testing.T) {
	if testing.Short() {
		t.Skip("builds 32 MiB schemas")
	}

	one := func(desc string) *bigquery.Table {
		return &bigquery.Table{Schema: &bigquery.TableSchema{Fields: []*bigquery.TableFieldSchema{
			{Name: "c", Type: "STRING", Description: desc},
		}}}
	}

	base, err := SchemaJSON(one("a").Schema.Fields)
	if err != nil {
		t.Fatal(err)
	}

	desc := strings.Repeat("a", MaxCopyBytes-len(base)+1)
	loads := 0

	res := BuildCopy(t.Context(), schemaReq(one(desc), nil, &loads))
	if len(res.Text) != MaxCopyBytes || res.Msg != "" {
		t.Fatalf("at the cap: len %d, Msg %q; want %d, no message", len(res.Text), res.Msg, MaxCopyBytes)
	}

	res = BuildCopy(t.Context(), schemaReq(one(desc+"a"), nil, &loads))

	want := "Nothing copied: the schema of p.d.t is more than the " + MaxCopyLabel + " a copy holds."
	if res.Text != "" || res.Msg != want {
		t.Errorf("one byte over: len %d, Msg %q; want %q", len(res.Text), res.Msg, want)
	}
}

// wideDeepSchema builds leaves leaf columns spread over depth nested
// RECORD levels.
func wideDeepSchema(leaves, depth int) []*bigquery.TableFieldSchema {
	per := leaves / depth

	var level func(d, left int) []*bigquery.TableFieldSchema

	level = func(d, left int) []*bigquery.TableFieldSchema {
		n := per
		if d == depth {
			n = left
		}

		fs := make([]*bigquery.TableFieldSchema, 0, n+1)
		for i := range n {
			fs = append(fs, &bigquery.TableFieldSchema{
				Name: "c" + strconv.Itoa(d) + "_" + strconv.Itoa(i), Type: "INT64", Mode: "NULLABLE",
				Description: "level " + strconv.Itoa(d),
			})
		}

		if d < depth {
			fs = append(fs, &bigquery.TableFieldSchema{
				Name: "r" + strconv.Itoa(d), Type: "RECORD", Mode: "REPEATED", Fields: level(d+1, left-n),
			})
		}

		return fs
	}

	return level(1, leaves)
}

func TestSchemaJSONWideDeep(t *testing.T) {
	fields := wideDeepSchema(10_000, 15)

	text, err := SchemaJSON(fields)
	if err != nil {
		t.Fatal(err)
	}

	var back []*bigquery.TableFieldSchema
	if err := json.Unmarshal([]byte(text), &back); err != nil {
		t.Fatal(err)
	}

	if !reflect.DeepEqual(back, fields) {
		t.Error("the 10,000-column, 15-level schema does not round-trip")
	}

	leaves, depth := 0, 0

	var walk func(fs []*bigquery.TableFieldSchema, d int)

	walk = func(fs []*bigquery.TableFieldSchema, d int) {
		depth = max(depth, d)

		for _, f := range fs {
			if f.Type == "RECORD" {
				walk(f.Fields, d+1)
			} else {
				leaves++
			}
		}
	}
	walk(back, 1)

	if leaves != 10_000 || depth != 15 {
		t.Errorf("round-trip has %d leaves over %d levels, want 10000 over 15", leaves, depth)
	}
}

// BenchmarkSchemaJSON10k encodes a 10,000-column, 15-level schema. No
// timing is claimed; measure on a quiet P-core with
// taskset -c <cpu> go test -run '^$' -bench SchemaJSON10k -count 10 ./internal/app
func BenchmarkSchemaJSON10k(b *testing.B) {
	fields := wideDeepSchema(10_000, 15)

	for b.Loop() {
		if _, err := SchemaJSON(fields); err != nil {
			b.Fatal(err)
		}
	}
}
