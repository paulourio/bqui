package app

import (
	"context"
	"testing"

	"github.com/paulourio/bqui/internal/colstyle"
	"github.com/paulourio/bqui/internal/store"
)

// TestColumnStylesInSidecars: a query's styles go to its sidecar and
// stay through Reset; a preview's go to the database and do not.
func TestColumnStylesInSidecars(t *testing.T) {
	ctx := context.Background()
	db := openStyleDB(t)
	side := NewSidecars(db, quietLog())
	c := NewColumnStyles(db, side, quietLog())

	q := queryFile(t, t.TempDir(), "q")
	side.Bind("f", q)

	if err := c.Save("f", styled(t, "total")); err != nil {
		t.Fatal(err)
	}

	if err := c.Save(previewKey, styled(t, "a")); err != nil {
		t.Fatal(err)
	}

	waitSidecars(t, side)
	c.Wait(5e9)

	sc, _, err := store.ReadSidecar(q)
	if err != nil {
		t.Fatal(err)
	}

	got, _, err := colstyle.Decode(sc.Styles)
	if err != nil || got.Len() != 1 || got.Entries()[0].Column != "total" {
		t.Fatalf("sidecar styles = %s, %v", sc.Styles, err)
	}

	if b, _ := db.ColumnStyles(ctx, "f"); b != nil {
		t.Error("a query's styles went to the database")
	}

	c.Reset()
	c.Wait(5e9)

	if s, err := c.Load(ctx, "f"); err != nil || s.Len() != 1 {
		t.Errorf("query styles after Reset: %d, %v", s.Len(), err)
	}

	if s, _ := c.Load(ctx, previewKey); s.Len() != 0 {
		t.Error("a preview's styles survived Reset")
	}

	// Clearing a query's styles removes the section (and the empty file).
	if err := c.Save("f", colstyle.Styles{}); err != nil {
		t.Fatal(err)
	}

	waitSidecars(t, side)

	if _, exists, _ := store.ReadSidecar(q); exists {
		t.Error("a sidecar without styles or picks is left")
	}
}
