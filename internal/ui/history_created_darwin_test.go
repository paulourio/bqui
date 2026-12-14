package ui

import (
	"testing"
	"time"
)

// A job without a creation time shows an empty created cell; a real time
// shows in local time (the control).
func TestHistoryCreatedCellForUnknownTime(t *testing.T) {
	if got := createdCell(time.Time{}).Text; got != "" {
		t.Errorf("zero creation time shows %q, want an empty cell", got)
	}

	at := time.Date(2026, 12, 14, 9, 30, 0, 0, time.UTC)
	if got, want := createdCell(at).Text, at.Local().Format(time.DateTime); got != want {
		t.Errorf("creation time shows %q, want %q", got, want)
	}
}
