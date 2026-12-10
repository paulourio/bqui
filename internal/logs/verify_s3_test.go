package logs

import (
	"bytes"
	"log/slog"
	"os"
	"testing"
)

func TestRepro_TypedNilErrorPanicsLogger(t *testing.T) {
	var buf bytes.Buffer
	h := newHandler(sink{out: &buf, level: slog.LevelDebug, blocks: true})
	logger := slog.New(h)

	var pathErr *os.PathError // typed-nil error pointer
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("logger panicked on typed-nil error attr: %v", r)
		}
	}()

	logger.Info("operation finished", "err", pathErr)
}
