package logs

import (
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"
)

// benchLogger is the app's setup without the globals: the file sink on
// a real file and a quiet terminal sink.
func benchLogger(b *testing.B) *slog.Logger {
	b.Helper()

	f, err := openRotating(filepath.Join(b.TempDir(), logName), 1<<40, keep, nil)
	if err != nil {
		b.Fatal(err)
	}

	term := newQueuedWriter(io.Discard, queueLines)

	b.Cleanup(func() {
		term.Close(time.Second)
		_ = f.Close()
	})

	return slog.New(newHandler(
		sink{out: f, level: slog.LevelDebug, blocks: true},
		sink{out: term, level: termLevel(false), terse: true, elsewhere: " in " + logName},
	))
}

// benchRecord logs a typical record: a message and three values.
func benchRecord(b *testing.B, level slog.Level) {
	b.Helper()

	log := benchLogger(b)
	ctx := b.Context()

	b.ReportAllocs()

	for b.Loop() {
		log.Log(ctx, level, "query finished", "job", "bquxjob_5f2c1a3b_18c9e2d4f71", "rows", 1234, "took", 1500*time.Millisecond)
	}
}

// BenchmarkRecordDebug: written to the file only.
func BenchmarkRecordDebug(b *testing.B) { benchRecord(b, slog.LevelDebug) }

// BenchmarkRecordInfo: written to the file only.
func BenchmarkRecordInfo(b *testing.B) { benchRecord(b, slog.LevelInfo) }

// BenchmarkRecordWarn: written to the file and queued for the terminal.
func BenchmarkRecordWarn(b *testing.B) { benchRecord(b, slog.LevelWarn) }
