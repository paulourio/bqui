package app

import (
	"context"
	"fmt"
	"testing"

	"github.com/paulourio/bqui/internal/bq"
)

// mixedCaseBackend serves the scale dataset with capitalized table names
// (Table_0000…), so filtering must fold case on every title.
type mixedCaseBackend struct {
	FakeBackend
}

func (m *mixedCaseBackend) ListTables(ctx context.Context, ds bq.DatasetRef) ([]bq.TableEntry, error) {
	tables, err := m.FakeBackend.ListTables(ctx, ds)
	if err != nil || ds.Dataset != FakeScaleDataset {
		return tables, err
	}

	for i := range tables {
		tables[i].Ref.Table = fmt.Sprintf("Table_%04d", i)
	}

	return tables, nil
}

// syncExplorer is an explorer whose loads complete synchronously: post
// queues to a channel that expand drains on the calling goroutine.
type syncExplorer struct {
	*Explorer

	posted chan func()
}

func newSyncExplorer(tb testing.TB, be Backend) *syncExplorer {
	tb.Helper()

	s := &syncExplorer{posted: make(chan func(), 16)}
	s.Explorer = NewExplorer(be, func(fn func()) { s.posted <- fn }, func(uint64) {})
	tb.Cleanup(s.Close)

	return s
}

// expand loads id and applies the result before returning.
func (s *syncExplorer) expand(tb testing.TB, id uint64) {
	tb.Helper()

	s.Expand(id)
	(<-s.posted)()

	if !s.Loaded(id) {
		tb.Fatalf("node %d did not load", id)
	}
}

// scaleExplorer returns an explorer with the demo project and its
// 2,000-table dataset expanded.
func scaleExplorer(tb testing.TB, be Backend) (s *syncExplorer, demo, scale uint64) {
	tb.Helper()

	s = newSyncExplorer(tb, be)
	s.SetProjects([]string{FakeProject, fakePublic})

	demo, ok := s.Find(FakeProject, "", "")
	if !ok {
		tb.Fatal("demo project missing")
	}

	s.expand(tb, demo)

	scale, ok = s.Find(FakeProject, FakeScaleDataset, "")
	if !ok {
		tb.Fatal("scale dataset missing")
	}

	s.expand(tb, scale)

	return s, demo, scale
}

// enumerate walks id's children the way NSOutlineView does: one count
// query, then one child query per index.
func enumerate(e *Explorer, id uint64) {
	n := len(e.Children(id))
	for i := range n {
		_ = e.Children(id)[i]
	}
}

func BenchmarkExplorerEnumerate(b *testing.B) {
	s, demo, scale := scaleExplorer(b, &FakeBackend{})

	b.ReportAllocs()

	for b.Loop() {
		s.SetFilter("")
		enumerate(s.Explorer, RootID)
		enumerate(s.Explorer, demo)
		enumerate(s.Explorer, scale)
	}
}

func BenchmarkExplorerFilterKeystroke(b *testing.B) {
	for _, bc := range []struct {
		name string
		be   Backend
	}{
		{"lower", &FakeBackend{}},
		{"mixed", &mixedCaseBackend{}},
	} {
		b.Run(bc.name, func(b *testing.B) {
			s, demo, scale := scaleExplorer(b, bc.be)
			queries := [...]string{"table_1", "table_19"}

			b.ReportAllocs()

			i := 0
			for b.Loop() {
				s.SetFilter(queries[i%len(queries)])
				enumerate(s.Explorer, RootID)
				enumerate(s.Explorer, demo)
				enumerate(s.Explorer, scale)

				i++
			}
		})
	}
}

func BenchmarkExplorerFind(b *testing.B) {
	s, _, _ := scaleExplorer(b, &FakeBackend{})

	b.Run("warm", func(b *testing.B) {
		b.ReportAllocs()

		for b.Loop() {
			if _, ok := s.Find(FakeProject, FakeScaleDataset, "table_1999"); !ok {
				b.Fatal("table missing")
			}
		}
	})

	// Adversarial: every change invalidates whatever Find keeps.
	b.Run("afterChange", func(b *testing.B) {
		b.ReportAllocs()

		for b.Loop() {
			s.SetFilter("")

			if _, ok := s.Find(FakeProject, FakeScaleDataset, "table_1999"); !ok {
				b.Fatal("table missing")
			}
		}
	})
}
