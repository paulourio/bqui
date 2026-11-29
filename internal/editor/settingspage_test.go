package editor

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSettingsPageQueuesUntilReady(t *testing.T) {
	var evals []string

	p := &SettingsPage{Eval: func(js string) { evals = append(evals, js) }}

	for range maxSettingsQueue + 3 {
		p.SetText("a b", 2)
	}

	p.SetMarkers(nil)

	if len(evals) != 0 {
		t.Fatalf("sent %d messages before ready", len(evals))
	}

	readied := false
	p.OnReady = func() { readied = true }
	p.Receive(`{"m":"ready","p":null}`)

	if !readied || len(evals) != maxSettingsQueue || !p.Ready() {
		t.Fatalf("after ready: %d messages, ready callback %v", len(evals), readied)
	}

	last := evals[len(evals)-1]
	if !strings.HasPrefix(last, "window.bquiSettings.recv(") || !strings.Contains(last, `"problems":[]`) {
		t.Fatalf("last message = %s", last)
	}

	// U+2028 must not end the JavaScript line.
	if strings.ContainsRune(evals[0], ' ') {
		t.Fatalf("unescaped line separator in %q", evals[0])
	}

	p.Focus()

	if len(evals) != maxSettingsQueue+1 {
		t.Fatal("a message after ready was not sent at once")
	}
}

func TestSettingsPageCallbacks(t *testing.T) {
	var (
		dirty   bool
		saved   string
		version int
		checked string
		probe   json.RawMessage
		theme   string
	)

	p := &SettingsPage{
		Eval:    func(string) {},
		OnDirty: func(d bool) { dirty = d },
		OnSave:  func(text string, v int) { saved, version = text, v },
		OnCheck: func(text string) { checked = text },
		OnProbe: func(s json.RawMessage) { probe = s },
		OnTheme: func(name string) { theme = name },
	}

	p.Receive(`{"m":"dirty","p":{"dirty":true}}`)
	p.Receive(`{"m":"save","p":{"text":"[format]\n","version":7}}`)
	p.Receive(`{"m":"check","p":{"text":"x"}}`)
	p.Receive(`{"m":"probe","p":{"dirty":false}}`)
	p.Receive(`{"m":"themeApplied","p":{"theme":"bqui-dark"}}`)
	p.Receive(`not json`)
	p.Receive(`{"m":"console","p":{"level":"error","msg":"boom"}}`)

	if !dirty || saved != "[format]\n" || version != 7 || checked != "x" || string(probe) != `{"dirty":false}` || theme != "bqui-dark" {
		t.Fatalf("dirty %v saved %q v%d checked %q probe %s theme %q", dirty, saved, version, checked, probe, theme)
	}
}

func TestSettingsAssetsServed(t *testing.T) {
	for _, path := range []string{"/settings.html", "/bqui-settings.js"} {
		a, err := Open(path)
		if err != nil || len(a.Body) == 0 {
			t.Fatalf("%s: %v", path, err)
		}
	}

	html, _ := Open("/settings.html")
	if !strings.Contains(string(html.Body), `<div id="editor">`) || !strings.Contains(string(html.Body), "bqui-settings.js") {
		t.Fatal("settings.html lacks the editor element or its script")
	}

	js, _ := Open("/bqui-settings.js")
	for _, want := range []string{"messageHandlers.bquiSettings", "window.bquiSettings", "'setText'", "'markers'", "'setTheme'", "'probe'"} {
		if !strings.Contains(string(js.Body), want) {
			t.Errorf("bqui-settings.js lacks %s", want)
		}
	}

	if SettingsMessageName != "bquiSettings" || !strings.HasSuffix(SettingsURL, "/settings.html") {
		t.Fatal("Go constants disagree with the page")
	}
}
