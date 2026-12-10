//go:build darwin

package ui

import (
	"context"
	"sync"
	"testing"

	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
)

// layoutFinder plays the catalog's view partition search: each view
// answers once its gate opens, even after the inspector moved on.
type layoutFinder struct {
	gatedFinder

	mu      sync.Mutex
	gates   map[string]chan struct{}
	asked   map[string]int
	sources map[string]catalog.PartitionSource
}

func (f *layoutFinder) gate(view string) chan struct{} {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.gates[view] == nil {
		f.gates[view] = make(chan struct{})
	}

	return f.gates[view]
}

func (f *layoutFinder) asks(view string) int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.asked[view]
}

func (f *layoutFinder) ViewLayout(_ context.Context, ref bq.TableRef) (*catalog.TableMeta, bool) {
	f.mu.Lock()
	f.asked[ref.Table]++
	src := f.sources[ref.Table]
	f.mu.Unlock()

	<-f.gate(ref.Table)

	return &catalog.TableMeta{
		Type: catalog.TableTypeView, PartitionProbed: true, PartitionSource: src,
		TimePartitioning: &catalog.TimePartitioning{Field: "last_seen", Type: "DAY"},
		Clustering:       &catalog.ClusteringInfo{Fields: []string{"user_id"}},
	}, true
}

// marked lists the shown schema's layout marks with their tooltips.
func marked(p *InspectorPane) map[string]string {
	m := map[string]string{}

	for _, f := range p.schemaSrc.fields {
		if a := f.Attr(); a != "" {
			m[f.Name] = f.AttrDetail()
		}
	}

	return m
}

func detailRow(p *InspectorPane, key string) string {
	for _, r := range p.detailsSrc.rows {
		if r.Key == key {
			return r.Value
		}
	}

	return ""
}

// A view shows at once without layout marks; the catalog's answer adds
// P and C1 with their source while the view still shows, and a late
// answer for a view no longer shown is dropped. The answer is cached
// for the next visit, and a refresh asks again.
func TestInspectorViewLayout(t *testing.T) {
	fake := &app.FakeBackend{}
	finder := &layoutFinder{
		gates: map[string]chan struct{}{}, asked: map[string]int{},
		sources: map[string]catalog.PartitionSource{
			"v_first":  catalog.PartitionSourceHeuristic,
			"v_second": catalog.PartitionSourceExternal,
		},
	}

	var s *Shell

	onMain(t, func() {
		var err error

		s, err = NewShell(Options{
			Deterministic: true, Backend: fake, Queries: fake, Jobs: fake, Partitions: finder,
			SpillDir: t.TempDir(), Settings: &store.Settings{BillingProject: "bqui-test"},
		})
		if err != nil {
			t.Fatal(err)
		}
	})

	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	info := func(name string) app.ObjectInfo {
		return app.ObjectInfo{Kind: app.KindView, Project: app.FakeProject, Dataset: "analytics", Name: name}
	}

	show := func(name string) {
		onMain(t, func() { s.Inspector.Show(info(name)) })
		waitPreview(t, name+" loaded", func() bool {
			return s.Inspector.current.Name == name && s.Inspector.SchemaFields() > 0
		})
	}

	const (
		inferred = "P: partitioning column (DAY), inferred"
		external = "P: partitioning column (DAY), from the base table's INFORMATION_SCHEMA"
	)

	show("v_first")
	waitPreview(t, "v_first asked", func() bool { return finder.asks("v_first") == 1 })

	onMain(t, func() {
		if m := marked(s.Inspector); len(m) != 0 {
			t.Errorf("v_first marked before the answer: %v", m)
		}
	})

	// The user moves on; v_first's answer arrives late.
	show("v_second")
	close(finder.gate("v_first"))
	close(finder.gate("v_second"))

	waitPreview(t, "v_second's marks", func() bool { return marked(s.Inspector)["last_seen"] == external })

	onMain(t, func() {
		m := marked(s.Inspector)
		if m["user_id"] != "C1: clustering column 1 of 1, from the base table's INFORMATION_SCHEMA" {
			t.Errorf("user_id = %q", m["user_id"])
		}

		if got := detailRow(s.Inspector, "Source"); got != "From the base table's INFORMATION_SCHEMA" {
			t.Errorf("details Source = %q", got)
		}

		if got := detailRow(s.Inspector, "Partitioned on field"); got != "last_seen" {
			t.Errorf("details Partitioned on field = %q", got)
		}

		if s.Inspector.table == nil || s.Inspector.table.TimePartitioning != nil {
			t.Error("previews must keep reading the view as BigQuery described it")
		}
	})

	// v_first's late answer was dropped, so its visit asks again.
	show("v_first")
	waitPreview(t, "v_first's marks", func() bool { return marked(s.Inspector)["last_seen"] == inferred })

	if n := finder.asks("v_first"); n != 2 {
		t.Errorf("v_first asked %d times, want 2 (the late answer is not kept)", n)
	}

	// v_second's answer is cached: marked at once, not asked again.
	onMain(t, func() {
		s.Inspector.Show(info("v_second"))

		if got := marked(s.Inspector)["last_seen"]; got != external {
			t.Errorf("cached v_second last_seen = %q", got)
		}
	})

	if n := finder.asks("v_second"); n != 1 {
		t.Errorf("v_second asked %d times, want 1 (cached)", n)
	}

	// A refresh drops the cached answer and asks again.
	onMain(t, func() { s.Inspector.RefreshCurrent() })
	waitPreview(t, "v_second asked again", func() bool { return finder.asks("v_second") == 2 })
	waitPreview(t, "v_second's marks again", func() bool { return marked(s.Inspector)["last_seen"] == external })
}
