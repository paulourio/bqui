package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestSnapshotsRejectNegativeLimit(t *testing.T) {
	ctx := context.Background()
	db, _ := openTest(t)

	if _, err := db.AddSnapshot(ctx, "f1", SnapshotSave, "SELECT 1", time.Now(), DefaultSnapshotLimits); err != nil {
		t.Fatal(err)
	}

	if _, err := db.Snapshots(ctx, "f1", -1); !errors.Is(err, ErrNegativeLimit) {
		t.Errorf("Snapshots(limit -1) err = %v, want ErrNegativeLimit", err)
	}

	// Controls: 0 lists none, 1 lists the one.
	if list, err := db.Snapshots(ctx, "f1", 0); err != nil || len(list) != 0 {
		t.Errorf("Snapshots(limit 0) = %d, %v", len(list), err)
	}

	if list, err := db.Snapshots(ctx, "f1", 1); err != nil || len(list) != 1 {
		t.Errorf("Snapshots(limit 1) = %d, %v", len(list), err)
	}
}
