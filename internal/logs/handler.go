package logs

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
)

// sink is one destination of the log: its level, its line format and
// what it does with multi-line values.
type sink struct {
	out   io.Writer
	level slog.Leveler
	// blocks: multi-line values (stacks, command output) follow the line
	// as an indented block. Otherwise the line says where to find them.
	blocks bool
	// elsewhere names where the full value is, for a sink without blocks.
	elsewhere string
	terse     bool // short time stamp, no source
}

// sinkState is what every handler derived from one sink shares: the
// lock that keeps records whole, and the buffer a record is formatted in.
type sinkState struct {
	sink

	mu  sync.Mutex
	buf bytes.Buffer
}

// handler sends each record to every sink whose level admits it, so the
// terminal can stay quiet while the file keeps detail.
type handler struct {
	sinks []sinkHandler
}

type sinkHandler struct {
	state *sinkState
	text  slog.Handler // formats into state.buf
}

func newHandler(sinks ...sink) *handler {
	h := &handler{}

	for _, s := range sinks {
		st := &sinkState{sink: s}
		opts := &slog.HandlerOptions{Level: s.level, AddSource: !s.terse, ReplaceAttr: shortSource}

		if s.terse {
			opts.ReplaceAttr = shortTime
		}

		h.sinks = append(h.sinks, sinkHandler{state: st, text: slog.NewTextHandler(&st.buf, opts)})
	}

	return h
}

func (h *handler) Enabled(ctx context.Context, l slog.Level) bool {
	for _, s := range h.sinks {
		if s.text.Enabled(ctx, l) {
			return true
		}
	}

	return false
}

// Handle writes the record to each sink that wants it. A sink's write
// error does not stop the others; the first one is returned.
func (h *handler) Handle(ctx context.Context, r slog.Record) error {
	var first error

	for _, s := range h.sinks {
		if !s.text.Enabled(ctx, r.Level) {
			continue
		}

		if err := s.handle(ctx, r); err != nil && first == nil {
			first = err
		}
	}

	return first
}

func (h *handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return h.derive(func(t slog.Handler) slog.Handler { return t.WithAttrs(attrs) })
}

func (h *handler) WithGroup(name string) slog.Handler {
	return h.derive(func(t slog.Handler) slog.Handler { return t.WithGroup(name) })
}

func (h *handler) derive(f func(slog.Handler) slog.Handler) *handler {
	d := &handler{sinks: make([]sinkHandler, len(h.sinks))}
	for i, s := range h.sinks {
		d.sinks[i] = sinkHandler{state: s.state, text: f(s.text)}
	}

	return d
}

// block is a multi-line value taken off the line.
type block struct {
	key, text string
}

// maxRetainedBufCap caps the sinkState formatting buffer kept between records
// so a single large stack dump does not pin a multi-megabyte backing array.
const maxRetainedBufCap = 16 << 10

// handle formats the record into the shared buffer and writes it with
// one Write, so lines from other goroutines (and, for the file, from
// native code writing to the same file) never split a record.
func (s sinkHandler) handle(ctx context.Context, r slog.Record) error {
	r, blocks := s.state.takeBlocks(r)

	st := s.state
	st.mu.Lock()
	defer st.mu.Unlock()

	defer func() {
		if st.buf.Cap() > maxRetainedBufCap {
			st.buf = bytes.Buffer{}
		}
	}()

	st.buf.Reset()

	if err := s.text.Handle(ctx, r); err != nil {
		return err
	}

	for _, b := range blocks {
		writeBlock(&st.buf, b)
	}

	_, err := st.out.Write(st.buf.Bytes())

	return err
}

// takeBlocks moves the record's multi-line string and error values off
// the line. Sinks with blocks get them back after the line; the others
// get a note with the line count. A record without any is returned as is.
// Only the record's own top-level values are moved: values added with
// Logger.With or inside a group stay on the line, quoted.
func (s *sinkState) takeBlocks(r slog.Record) (slog.Record, []block) {
	multi := false

	r.Attrs(func(a slog.Attr) bool {
		_, multi = multiline(a)

		return !multi
	})

	if !multi {
		return r, nil
	}

	var blocks []block

	out := slog.NewRecord(r.Time, r.Level, r.Message, r.PC)

	r.Attrs(func(a slog.Attr) bool {
		text, ok := multiline(a)
		if !ok {
			out.AddAttrs(a)

			return true
		}

		text = strings.TrimRight(text, "\n")
		lines := strings.Count(text, "\n") + 1

		if s.blocks {
			blocks = append(blocks, block{key: a.Key, text: text})
			out.AddAttrs(slog.String(a.Key, fmt.Sprintf("(%d lines below)", lines)))
		} else {
			out.AddAttrs(slog.String(a.Key, fmt.Sprintf("(%d lines%s)", lines, s.elsewhere)))
		}

		return true
	})

	return out, blocks
}

// multiline reports a string or error value that spans lines.
func multiline(a slog.Attr) (string, bool) {
	v := a.Value.Resolve()

	var text string

	switch v.Kind() {
	case slog.KindString:
		text = v.String()
	case slog.KindAny:
		err, ok := v.Any().(error)
		if !ok || isNilErrorValue(err) {
			return "", false
		}

		text = err.Error()
	default:
		return "", false
	}

	return text, strings.Contains(strings.TrimRight(text, "\n"), "\n")
}

func isNilErrorValue(err error) bool {
	if err == nil {
		return true
	}

	rv := reflect.ValueOf(err)
	switch rv.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Slice, reflect.Map, reflect.Func, reflect.Chan:
		return rv.IsNil()
	default:
		return false
	}
}

// writeBlock appends "\t[key]" and the value's lines, each indented by a
// tab, so a reader (or grep -v '^\t') tells them from log lines.
func writeBlock(buf *bytes.Buffer, b block) {
	buf.WriteString("\t[")
	buf.WriteString(b.key)
	buf.WriteString("]\n")

	for line := range strings.Lines(b.text) {
		buf.WriteByte('\t')
		buf.WriteString(strings.TrimRight(line, "\n"))
		buf.WriteByte('\n')
	}
}

// shortSource writes the source as dir/file.go:line, without the build
// machine's path.
func shortSource(_ []string, a slog.Attr) slog.Attr {
	if a.Key != slog.SourceKey {
		return a
	}

	src, ok := a.Value.Any().(*slog.Source)
	if !ok || src == nil {
		return a
	}

	dir := filepath.Base(filepath.Dir(src.File))

	return slog.String(slog.SourceKey, fmt.Sprintf("%s/%s:%d", dir, filepath.Base(src.File), src.Line))
}

// shortTime writes the time of day only, for the terminal.
func shortTime(groups []string, a slog.Attr) slog.Attr {
	if len(groups) == 0 && a.Key == slog.TimeKey && a.Value.Kind() == slog.KindTime {
		return slog.String(slog.TimeKey, a.Value.Time().Format("15:04:05.000"))
	}

	return a
}
