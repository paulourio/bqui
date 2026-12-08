package picker

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/search"
)

func BenchmarkMetadataSearchStrategies(b *testing.B) {
	ctx := context.Background()

	// Build 500 tables (~2 MiB) in two corpora: pure ASCII and accented Portuguese.
	const numTables = 500
	makeCorpus := func(desc string) []tableText {
		tables := make([]tableText, numTables)
		var cols []catalog.ColumnMeta
		for c := range 40 {
			cols = append(cols, catalog.ColumnMeta{
				Name:        fmt.Sprintf("col_%02d_metric_value", c),
				Type:        "NUMERIC",
				Description: desc,
			})
		}
		for i := range numTables {
			meta := &catalog.TableMeta{
				Ref:         catalog.TableRef{Project: "p", Dataset: "d", Table: fmt.Sprintf("tbl_%04d", i)},
				Type:        catalog.TableTypeTable,
				Description: desc,
				Schema:      cols,
			}
			tt, ok := projectTable(meta, metadataBudget)
			if !ok {
				b.Fatal("projectTable failed")
			}
			tables[i] = tt
		}
		return tables
	}

	asciiTables := makeCorpus("Standard financial metric calculated after settlement without adjustments")
	ptTables := makeCorpus("Valor líquido calculado após dedução de impostos em São Paulo (não cancelado)")

	var asciiBytes, ptBytes int64
	for i := range asciiTables {
		asciiBytes += int64(len(asciiTables[i].fields))
		ptBytes += int64(len(ptTables[i].fields))
	}

	// Absent prompt with common starting letters ('s'/'d') — worst-case full scan.
	mAbsent, err := compile(Request{Mode: Metadata, Prompt: "sem_correspondencia"})
	if err != nil {
		b.Fatal(err)
	}

	b.Run("PureASCII_2MB/SIMD_Pair", func(b *testing.B) {
		b.SetBytes(asciiBytes)
		for b.Loop() {
			for i := range asciiTables {
				if _, ok := mAbsent.locateLinesPureASCII(ctx, asciiTables[i].fields); ok {
					b.Fatal("unexpected match")
				}
			}
		}
	})
	b.Run("PureASCII_2MB/NaiveSlow", func(b *testing.B) {
		b.SetBytes(asciiBytes)
		for b.Loop() {
			for i := range asciiTables {
				if _, ok := mAbsent.locateLinesSlow(ctx, asciiTables[i].fields); ok {
					b.Fatal("unexpected match")
				}
			}
		}
	})

	// Portuguese corpus: compare stored pre-folded (locateLinesFolded) vs on-the-fly (locateLines).
	b.Run("Portuguese_2MB/StoredFolded", func(b *testing.B) {
		b.SetBytes(ptBytes)
		for b.Loop() {
			for i := range ptTables {
				if _, ok := mAbsent.locateLinesFolded(ctx, ptTables[i].folded, ptTables[i].fields); ok {
					b.Fatal("unexpected match")
				}
			}
		}
	})
	b.Run("Portuguese_2MB/OnTheFlyRaw", func(b *testing.B) {
		b.SetBytes(ptBytes)
		for b.Loop() {
			for i := range ptTables {
				if _, ok := mAbsent.locateLines(ctx, ptTables[i].fields); ok {
					b.Fatal("unexpected match")
				}
			}
		}
	})

	// Mixed SQL file (1 MiB, mostly ASCII with 2% Portuguese comments).
	var sqlBuf strings.Builder
	for i := range 15000 {
		if i%50 == 0 {
			sqlBuf.WriteString("-- Cálculo mensal de transações em São Paulo (não incluir estornos)\n")
		} else {
			sqlBuf.WriteString("SELECT customer_id, order_amount, created_at FROM analytics.orders WHERE status = 'PAID'\n")
		}
	}
	mixedSQL := sqlBuf.String()
	b.Run("MixedSQL_1MB/SIMD_StopNonASCII", func(b *testing.B) {
		b.SetBytes(int64(len(mixedSQL)))
		for b.Loop() {
			if _, ok := mAbsent.locateLines(ctx, mixedSQL); ok {
				b.Fatal("unexpected match")
			}
		}
	})
	b.Run("MixedSQL_1MB/NaiveSlow", func(b *testing.B) {
		b.SetBytes(int64(len(mixedSQL)))
		for b.Loop() {
			if _, ok := mAbsent.locateLinesSlow(ctx, mixedSQL); ok {
				b.Fatal("unexpected match")
			}
		}
	})

	// Indexing cost for Portuguese corpus (one-time per session).
	ptMeta := &catalog.TableMeta{
		Ref:         catalog.TableRef{Project: "p", Dataset: "d", Table: "tbl_pt"},
		Type:        catalog.TableTypeTable,
		Description: "Valor líquido calculado após dedução de impostos em São Paulo (não cancelado)",
	}
	for c := range 40 {
		ptMeta.Schema = append(ptMeta.Schema, catalog.ColumnMeta{
			Name:        fmt.Sprintf("col_%02d_metric_value", c),
			Type:        "NUMERIC",
			Description: "Valor líquido calculado após dedução de impostos em São Paulo (não cancelado)",
		})
	}
	b.Run("IndexOnePortugueseTable_4KB", func(b *testing.B) {
		tt, _ := projectTable(ptMeta, metadataBudget)
		b.SetBytes(int64(len(tt.fields)))
		b.ResetTimer()
		for b.Loop() {
			if _, ok := projectTable(ptMeta, metadataBudget); !ok {
				b.Fatal("failed")
			}
		}
	})
	_ = search.Fold
}
