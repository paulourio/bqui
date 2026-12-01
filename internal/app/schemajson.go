package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"

	"google.golang.org/api/bigquery/v2"
)

// SchemaCopy is a Copy Schema as JSON: the table named Name, which Load
// fetches (off the main thread, once per copy), and the field path to
// copy alone (nil: the whole schema).
type SchemaCopy struct {
	Name string
	Load func(context.Context) (*bigquery.Table, error)
	Path []string
}

// TableLoaded is a SchemaCopy loader of a table already in hand.
func TableLoaded(t *bigquery.Table) func(context.Context) (*bigquery.Table, error) {
	return func(context.Context) (*bigquery.Table, error) { return t, nil }
}

// SchemaJSON returns v, a []*bigquery.TableFieldSchema or a
// *bigquery.TableFieldSchema, as `bq show --schema --format=prettyjson`
// prints it: every field the API returned, keys sorted, two-space
// indents, and <, > and & not escaped (bq_utils.py prints with
// json.dumps(obj, sort_keys=True, indent=2)). Non-ASCII text stays
// UTF-8 where bq writes \u escapes. There is no trailing newline.
func SchemaJSON(v any) (string, error) {
	return schemaJSON(v, -1)
}

// errSchemaTooLarge stops an encoding that passed its limit.
var errSchemaTooLarge = errors.New("schema JSON over the limit")

// schemaJSON encodes v as SchemaJSON does, failing with
// errSchemaTooLarge once the text passes limit bytes (limit < 0: no
// limit). The generated marshalers keep every API field set and drop
// the zero ones; the value is decoded and encoded again, because they
// escape HTML characters and do not indent.
func schemaJSON(v any, limit int) (string, error) {
	if fs, ok := v.([]*bigquery.TableFieldSchema); ok && fs == nil {
		v = []*bigquery.TableFieldSchema{} // [] as bq prints it, not null
	}

	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}

	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()

	var tree any
	if err := dec.Decode(&tree); err != nil {
		return "", err
	}

	w := &capWriter{limit: limit}
	if limit >= 0 {
		w.limit = limit + 1 // the encoder's trailing newline
	}

	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")

	if err := enc.Encode(tree); err != nil {
		return "", err
	}

	return strings.TrimSuffix(w.buf.String(), "\n"), nil
}

// capWriter is a buffer that refuses to grow past limit bytes (limit <
// 0: no limit), so an encoding over the copy cap stops there.
type capWriter struct {
	buf   bytes.Buffer
	limit int
}

func (w *capWriter) Write(p []byte) (int, error) {
	if w.limit >= 0 && w.buf.Len()+len(p) > w.limit {
		return 0, errSchemaTooLarge
	}

	return w.buf.Write(p)
}

// SchemaFieldAt returns the field at path in fields, matching each
// level's name exactly, or nil when there is none.
func SchemaFieldAt(fields []*bigquery.TableFieldSchema, path []string) *bigquery.TableFieldSchema {
	var f *bigquery.TableFieldSchema

	for _, name := range path {
		f = nil

		for _, c := range fields {
			if c != nil && c.Name == name {
				f = c

				break
			}
		}

		if f == nil {
			return nil
		}

		fields = f.Fields
	}

	return f
}

// buildSchema copies req.Schema: the whole schema, or the field at its
// Path, as SchemaJSON prints it. The text is one unit: past limit bytes
// nothing is copied and the message names limitLabel. The table is the
// tables.get reply, already in memory and bounded by BigQuery (10,000
// columns, 15 nesting levels); the encoding stops at the limit, so its
// peak memory is about three times the schema's JSON up to the limit.
// It loads and encodes, so call it off the main thread.
func buildSchema(ctx context.Context, req CopyRequest, limit int, limitLabel string) CopyResult {
	sc := req.Schema
	if sc == nil || sc.Load == nil {
		return CopyResult{}
	}

	tbl, err := sc.Load(ctx)

	switch {
	case ctx.Err() != nil:
		return CopyResult{}
	case err != nil:
		return CopyResult{Msg: "Nothing copied: could not load the schema of " + sc.Name + ": " + err.Error()}
	case tbl == nil || tbl.Schema == nil || len(tbl.Schema.Fields) == 0:
		return CopyResult{Msg: "Nothing copied: " + sc.Name + " has no columns."}
	}

	var (
		v    any = tbl.Schema.Fields
		what     = "the schema of " + sc.Name
	)

	if len(sc.Path) > 0 {
		path := strings.Join(sc.Path, ".")

		f := SchemaFieldAt(tbl.Schema.Fields, sc.Path)
		if f == nil {
			return CopyResult{Msg: "Nothing copied: " + sc.Name + " has no field " + path + "."}
		}

		v, what = f, "the field "+path+" of "+sc.Name
	}

	if ctx.Err() != nil {
		return CopyResult{}
	}

	text, err := schemaJSON(v, limit)

	switch {
	case errors.Is(err, errSchemaTooLarge):
		return CopyResult{Msg: wholeRefusal(what+" is", limitLabel)}
	case err != nil:
		return CopyResult{Msg: "Nothing copied: " + err.Error()}
	}

	return CopyResult{Text: text}
}
