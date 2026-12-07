package app

import (
	"context"
	"testing"

	"github.com/paulourio/bqui/internal/bq"
)

// A script answers with its last statement's rows when that is a query,
// none otherwise, as BigQuery does; its statement type is SCRIPT.
func TestFakeScriptAnswer(t *testing.T) {
	f := &FakeBackend{}

	res, err := f.Query(context.Background(), bq.QueryRequest{SQL: fakeTestScript})
	if err != nil {
		t.Fatal(err)
	}

	if res.Statement != "SCRIPT" || res.TotalRows != 7 || res.Schema == nil {
		t.Errorf("query last: statement %s, %d rows, schema %v", res.Statement, res.TotalRows, res.Schema != nil)
	}

	res, err = f.Query(context.Background(), bq.QueryRequest{SQL: "SELECT 1 AS x LIMIT 3;\nCREATE TEMP TABLE z AS SELECT 2 AS y;\n"})
	if err != nil {
		t.Fatal(err)
	}

	if res.Statement != "SCRIPT" || res.Schema != nil || res.TotalRows != 0 {
		t.Errorf("DDL last: statement %s, %d rows, schema %v", res.Statement, res.TotalRows, res.Schema != nil)
	}
}
