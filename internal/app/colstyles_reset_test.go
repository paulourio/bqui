package app

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/colstyle"
	"github.com/paulourio/bqui/internal/store"
)

// previewKey is a table preview's key: the styles the database keeps.
var previewKey = store.ColumnStylesTableKey("p", "d", "t")

// TestColumnStylesKeyTooLong: a key over the store's limit is refused at
// Save, naming the key limit; a key at the limit saves (control).
func TestColumnStylesKeyTooLong(t *testing.T) {
	c := NewColumnStyles(openStyleDB(t), nil, quietLog())
	long := strings.Repeat("k", store.MaxColumnStyleKeyBytes)

	if err := c.Save(long, styled(t, "a")); err != nil {
		t.Fatalf("key at the limit: %v", err)
	}

	err := c.Save(long+"k", styled(t, "a"))
	if !errors.Is(err, store.ErrColumnStylesTooLarge) || !strings.Contains(err.Error(), "key limit") {
		t.Fatalf("key over the limit: %v", err)
	}

	c.Wait(5 * time.Second)
}

// TestColumnStylesLoadRacingReset: a fresh keeper's Load that reads the
// database while Reset runs never brings the cleared record back.
func TestColumnStylesLoadRacingReset(t *testing.T) {
	db := openStyleDB(t)
	seed := NewColumnStyles(db, nil, quietLog())

	for round := range 200 {
		if err := seed.Save(previewKey, styled(t, "total")); err != nil {
			t.Fatal(err)
		}

		seed.Wait(5 * time.Second)

		c := NewColumnStyles(db, nil, quietLog())

		var wg sync.WaitGroup

		wg.Go(func() { _, _ = c.Load(context.Background(), previewKey) })
		wg.Go(c.Reset)
		wg.Wait()

		if !c.Wait(5 * time.Second) {
			t.Fatal("writes did not finish")
		}

		if s, err := c.Load(context.Background(), previewKey); err != nil || s.Len() != 0 {
			t.Fatalf("round %d: %d styled columns after Reset, %v", round, s.Len(), err)
		}
	}
}

// TestColumnStylesLoadAfterReset: a Load while the clear is still queued
// reads nothing, and a later change does not write the cleared columns
// back.
func TestColumnStylesLoadAfterReset(t *testing.T) {
	db := openStyleDB(t)
	seed := NewColumnStyles(db, nil, quietLog())

	if err := seed.Save(previewKey, styled(t, "total")); err != nil {
		t.Fatal(err)
	}

	seed.Wait(5 * time.Second)

	c := NewColumnStyles(db, nil, quietLog())
	release, _ := holdWrites(c)
	c.Reset()

	if s, _ := c.Load(context.Background(), previewKey); s.Len() != 0 {
		t.Errorf("Load during the clear: %d styled columns", s.Len())
	}

	release()
	c.Wait(5 * time.Second)

	s, _ := c.Load(context.Background(), previewKey)

	s, _, err := s.With("other", colstyle.Style{Align: colstyle.AlignLeft})
	if err != nil {
		t.Fatal(err)
	}

	if err := c.Save(previewKey, s); err != nil {
		t.Fatal(err)
	}

	c.Wait(5 * time.Second)

	got, _ := NewColumnStyles(db, nil, quietLog()).Load(context.Background(), previewKey)
	if got.Len() != 1 || !got.Get("total").IsZero() {
		t.Errorf("on disk after a change: %+v", got.Entries())
	}
}
