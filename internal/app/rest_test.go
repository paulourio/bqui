package app

import (
	"testing"

	"github.com/paulourio/bqui/internal/bq"
)

// TestRESTFirstPageNotRetained checks the published result drops the
// first page's generic JSON rows, for inline and paged results alike.
func TestRESTFirstPageNotRetained(t *testing.T) {
	rn, _ := newTestRunner(t)

	for _, sql := range []string{"SELECT * FROM orders LIMIT 25", "SELECT * FROM orders LIMIT 25000"} {
		r := rn.Start(bq.QueryRequest{SQL: sql})
		s := wait(t, r)

		if s.State != RunDone || s.Result == nil || s.Grid == nil {
			t.Fatalf("%s: snapshot = %+v", sql, s)
		}

		if s.Result.Rows != nil {
			t.Errorf("%s: Result.Rows keeps %d first-page rows", sql, len(s.Result.Rows))
		}

		if s.Result.Schema == nil || s.Result.TotalRows == 0 {
			t.Errorf("%s: result lost its metadata: %+v", sql, s.Result)
		}

		r.Close()
	}
}
