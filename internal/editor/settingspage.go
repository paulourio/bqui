package editor

import (
	"encoding/json"
	"fmt"
	"log/slog"
)

// SettingsURL is the TOML view of the Settings window.
const SettingsURL = "bqui://editor/settings.html"

// SettingsMessageName is the script message handler the settings page
// posts to.
const SettingsMessageName = "bquiSettings"

// maxSettingsQueue bounds the messages held until the page is ready; past
// it the oldest are dropped, since each setText or setTheme replaces the
// one before.
const maxSettingsQueue = 16

// MaxSettingsMessageBytes bounds a message the settings page posts; Receive
// drops a longer one, with a warning, before decoding it. Its largest
// message holds the user file (app.MaxUserFileBytes, 1 MiB) JSON-encoded,
// which escaping at most quadruples for printable text.
const MaxSettingsMessageBytes = 4 << 20

// SettingsPage speaks the protocol of web/bqui-settings.js: Go sends
// {m, p} through window.bquiSettings.recv, and the page posts {m, p} back.
// Messages sent before the page reports "ready" are queued. Callbacks run
// on the goroutine that calls Receive (the main thread).
type SettingsPage struct {
	// Eval runs JavaScript in the page.
	Eval func(js string)

	OnReady func()
	// OnDirty reports whether the buffer differs from the text last set or
	// saved.
	OnDirty func(dirty bool)
	// OnSaved acknowledges Saved, including edits made while the file was being written.
	OnSaved func(version int, dirty bool)
	// OnSave asks to save text; version is passed back to Saved.
	OnSave func(text string, version int)
	// OnCheck asks for the problems of text, debounced as the user types.
	OnCheck func(text string)
	// OnProbe receives the page state a "probe" asked for (smoke checks).
	OnProbe func(state json.RawMessage)
	// OnTheme reports the Monaco theme the page applied.
	OnTheme func(name string)

	Logger *slog.Logger

	ready bool
	queue []string
}

// Marker is one problem the page shows in the gutter.
type Marker struct {
	Line    int    `json:"line"`
	Column  int    `json:"column"`
	Message string `json:"message"`
	Warning bool   `json:"warning"`
}

// SetText shows the file's saved text, clean, with the cursor on line (1-based;
// 0 keeps it).
func (p *SettingsPage) SetText(text string, line int) {
	p.send("setText", map[string]any{"text": text, "line": line})
}

// Saved marks the buffer clean as of version, the one OnSave passed.
func (p *SettingsPage) Saved(version int) { p.send("saved", map[string]any{"version": version}) }

// SetMarkers replaces the problem markers.
func (p *SettingsPage) SetMarkers(markers []Marker) {
	if markers == nil {
		markers = []Marker{}
	}

	p.send("markers", map[string]any{"problems": markers})
}

// SetTheme applies the editor's theme payload (see EditorPane.SetTheme).
func (p *SettingsPage) SetTheme(payload map[string]any) { p.send("setTheme", payload) }

// Save asks the page for its text, which arrives through OnSave.
func (p *SettingsPage) Save() { p.send("save", nil) }

// Focus gives the editor keyboard focus.
func (p *SettingsPage) Focus() { p.send("focus", nil) }

// Probe asks for the page state (smoke checks); it arrives through OnProbe.
func (p *SettingsPage) Probe() { p.send("probe", nil) }

// Ready reports whether the page has started.
func (p *SettingsPage) Ready() bool { return p.ready }

func (p *SettingsPage) send(method string, params any) {
	b, err := json.Marshal(map[string]any{"m": method, "p": params})
	if err != nil {
		p.log().Warn("settings page: encode", slog.String("method", method), slog.Any("error", err))

		return
	}

	js := fmt.Sprintf("window.bquiSettings.recv(%s)", b)

	if !p.ready {
		if len(p.queue) == maxSettingsQueue {
			p.queue = p.queue[1:]
		}

		p.queue = append(p.queue, js)

		return
	}

	p.Eval(js)
}

// Receive handles a message the page posted.
func (p *SettingsPage) Receive(raw string) {
	if len(raw) > MaxSettingsMessageBytes {
		p.log().Warn("settings page: message over the size limit dropped",
			slog.Int("bytes", len(raw)), slog.Int("limit", MaxSettingsMessageBytes))

		return
	}

	var msg struct {
		M string          `json:"m"`
		P json.RawMessage `json:"p"`
	}

	if err := json.Unmarshal([]byte(raw), &msg); err != nil {
		p.log().Warn("settings page: bad message", slog.Any("error", err))

		return
	}

	var params struct {
		Dirty   bool   `json:"dirty"`
		Text    string `json:"text"`
		Version int    `json:"version"`
		Theme   string `json:"theme"`
		Level   string `json:"level"`
		Msg     string `json:"msg"`
	}

	if len(msg.P) > 0 && string(msg.P) != "null" {
		_ = json.Unmarshal(msg.P, &params)
	}

	switch msg.M {
	case "ready":
		p.ready = true

		for _, js := range p.queue {
			p.Eval(js)
		}

		p.queue = nil

		call(p.OnReady)
	case "dirty":
		if p.OnDirty != nil {
			p.OnDirty(params.Dirty)
		}
		if params.Version != 0 && p.OnSaved != nil {
			p.OnSaved(params.Version, params.Dirty)
		}
	case "save":
		if p.OnSave != nil {
			p.OnSave(params.Text, params.Version)
		}
	case "check":
		if p.OnCheck != nil {
			p.OnCheck(params.Text)
		}
	case "probe":
		if p.OnProbe != nil {
			p.OnProbe(msg.P)
		}
	case "themeApplied":
		if p.OnTheme != nil {
			p.OnTheme(params.Theme)
		}
	case "console":
		p.log().Warn("settings page: console", slog.String("level", params.Level), slog.String("msg", params.Msg))
	default:
		p.log().Warn("settings page: unknown message", slog.String("m", msg.M))
	}
}

func call(fn func()) {
	if fn != nil {
		fn()
	}
}

func (p *SettingsPage) log() *slog.Logger {
	if p.Logger != nil {
		return p.Logger
	}

	return slog.Default()
}
