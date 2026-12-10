package lineageview_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/paulourio/bqlang/lsp"

	"github.com/paulourio/bqui/internal/lineage"
	"github.com/paulourio/bqui/internal/lineageview"
)

func TestBug_S1_4_WorkerSubmitBumpRaceDropsPostBumpJob(t *testing.T) {
	w := lineageview.NewWorker(func(fn func()) { fn() })

	lost := 0
	const trials = 100
	for range trials {
		started := make(chan struct{})
		release := make(chan struct{})
		holderDone := make(chan struct{})
		w.Submit(func() func() {
			close(started)
			<-release
			close(holderDone)
			return nil
		})
		<-started

		var postBumpApplied atomic.Bool
		postDone := make(chan struct{})
		var closeOnce sync.Once
		markApplied := func() {
			postBumpApplied.Store(true)
			closeOnce.Do(func() { close(postDone) })
		}
		var wg sync.WaitGroup
		wg.Add(2)
		ready := make(chan struct{})

		go func() {
			defer wg.Done()
			<-ready
			w.Submit(func() func() {
				return markApplied
			})
		}()

		go func() {
			defer wg.Done()
			<-ready
			w.Bump()
			w.Submit(func() func() {
				return markApplied
			})
		}()

		close(ready)
		wg.Wait()
		close(release)
		<-holderDone

		// Submit a sentinel after draining to wait deterministically without flaky sleeps.
		drained := make(chan struct{})
		select {
		case <-postDone:
		case <-time.After(10 * time.Millisecond):
		}
		w.Submit(func() func() {
			return func() { close(drained) }
		})
		<-drained

		if !postBumpApplied.Load() {
			lost++
		}
	}

	if lost > 0 {
		t.Fatalf("Worker lost %d/%d jobs submitted AFTER Bump() due to unlocked epoch load in Submit()", lost, trials)
	}
}

func TestBug_S1_14_TargetLabelTempClashAndSpaceCorruption(t *testing.T) {
	var b lineage.Builder

	// Part A: CREATE TEMP TABLE orders falsely clashes with permanent prod.sales.orders in NameOnly.
	g1, err := b.Build(context.Background(), []lsp.StatementInfo{
		{Text: "CREATE TEMP TABLE orders AS SELECT * FROM prod.sales.orders;"},
	})
	if err != nil {
		t.Fatal(err)
	}
	sc1, err := lineageview.NewScene(g1, time.Now(), 1, "proj")
	if err != nil {
		t.Fatal(err)
	}
	if got := sc1.Title(0, lineageview.NameOnly); got != "orders" {
		t.Errorf("sole permanent table prod.sales.orders was falsely forced to disambiguate against CREATE TEMP orders: got NameOnly=%q, want \"orders\"", got)
	}

	// Part B: Backticked dataset name containing a space corrupts statement box title in NameFull/NameOnly.
	g2, err := b.Build(context.Background(), []lsp.StatementInfo{
		{Text: "CREATE TABLE `my ds`.orders AS SELECT * FROM src;"},
	})
	if err != nil {
		t.Fatal(err)
	}
	sc2, err := lineageview.NewScene(g2, time.Now(), 1, "proj")
	if err != nil {
		t.Fatal(err)
	}
	if got := sc2.Title(1, lineageview.NameFull); got != "1 · CREATE TABLE proj.my ds.orders" {
		t.Fatalf("box title corrupted by LastIndexByte(' ') on dataset with space: got %q, want %q",
			got, "1 · CREATE TABLE proj.my ds.orders")
	}
}
