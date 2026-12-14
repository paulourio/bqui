package sqlorder

import (
	"testing"

	"github.com/goccy/go-googlesql"

	"github.com/paulourio/bqui/internal/sqlast"
)

// testAnalyzer runs GoogleSQL's semantic analysis over a small catalog,
// so a test can check that an edit leaves SQL BigQuery would accept.
type testAnalyzer struct {
	cat  *googlesql.SimpleCatalog
	opts *googlesql.AnalyzerOptions
	tf   *googlesql.TypeFactory
}

func (a testAnalyzer) analyze(sql string) error {
	_, err := googlesql.AnalyzeStatement(sql, a.opts, a.cat, a.tf)

	return err
}

func newTestAnalyzer(t testing.TB) testAnalyzer {
	t.Helper()

	_ = sqlast.ParseScript("SELECT 1", func([]googlesql.ASTNode) {}) // loads the parser

	tf, err := googlesql.NewTypeFactory()
	if err != nil {
		t.Fatalf("NewTypeFactory: %v", err)
	}

	cat, err := googlesql.NewSimpleCatalog("root", tf)
	if err != nil {
		t.Fatalf("NewSimpleCatalog: %v", err)
	}

	lang, err := googlesql.NewLanguageOptions()
	if err != nil {
		t.Fatalf("NewLanguageOptions: %v", err)
	}

	if err = lang.EnableMaximumLanguageFeaturesForDevelopment(); err != nil {
		t.Fatal(err)
	}

	if err = lang.SetSupportsAllStatementKinds(); err != nil {
		t.Fatal(err)
	}

	if err = cat.AddBuiltinFunctionsAndTypes(&googlesql.BuiltinFunctionOptions{LanguageOptions: lang}); err != nil {
		t.Fatal(err)
	}

	i64, err := tf.GetInt64()
	if err != nil {
		t.Fatal(err)
	}

	str, err := tf.GetString()
	if err != nil {
		t.Fatal(err)
	}

	ts, err := tf.GetTimestamp()
	if err != nil {
		t.Fatal(err)
	}

	type col struct {
		n string
		t googlesql.Googlesql_TypeNode
	}

	addTable := func(id int64, name string, cols ...col) {
		tbl, terr := googlesql.NewSimpleTable(name, id)
		if terr != nil {
			t.Fatalf("NewSimpleTable(%s): %v", name, terr)
		}

		for _, c := range cols {
			sc, cerr := googlesql.NewSimpleColumn(name, c.n, c.t, false, true)
			if cerr != nil {
				t.Fatalf("NewSimpleColumn(%s.%s): %v", name, c.n, cerr)
			}

			if cerr = tbl.AddColumn2(sc, false); cerr != nil {
				t.Fatalf("AddColumn2(%s.%s): %v", name, c.n, cerr)
			}
		}

		if terr = cat.AddTable(tbl); terr != nil {
			t.Fatalf("AddTable(%s): %v", name, terr)
		}
	}

	addTable(1, "t", col{"id", i64}, col{"a", i64}, col{"b", i64}, col{"c", i64}, col{"x", i64}, col{"a.b", i64})
	addTable(2, "t1", col{"id", i64}, col{"a", i64}, col{"b", i64})
	addTable(3, "t2", col{"id", i64}, col{"a", i64}, col{"b", i64})
	addTable(4, "a", col{"id", i64}, col{"k", i64}, col{"va", str})
	addTable(5, "b", col{"id", i64}, col{"k", i64}, col{"vb", str})
	addTable(6, "tbl", col{"a", i64}, col{"b", i64}, col{"f", i64})
	addTable(7, "orders", col{"id", i64}, col{"created_at", ts}, col{"total", i64})

	opts, err := googlesql.NewAnalyzerOptions2()
	if err != nil {
		t.Fatalf("NewAnalyzerOptions2: %v", err)
	}

	if err := opts.SetLanguage(lang); err != nil {
		t.Fatalf("SetLanguage: %v", err)
	}

	return testAnalyzer{cat: cat, opts: opts, tf: tf}
}
