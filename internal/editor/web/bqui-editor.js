// bqui editor page: hosts Monaco and connects its built-in LSP client to the
// in-process bqls server through the native bridge (internal/editor/bridge.go).
//
// Messages to Go:   webkit.messageHandlers.bqui.postMessage(JSON.stringify(envelope))
// Messages from Go: window.bqui.recv([envelope, ...])
// Envelope: {t: "lsp", m: <JSON-RPC message>} | {t: "app", m: <method>, p: <params>}
(function () {
  'use strict';

  var handler = window.webkit && window.webkit.messageHandlers && window.webkit.messageHandlers.bqui;
  var DEFAULT_URI = 'file:///bqui/tab-1.sql';
  var MODEL_DISPOSE_DELAY_MS = 3000;
  // Models of documents shown before stay open (and so open in bqls, with
  // their analysis) up to KEEP_MODELS of them and KEEP_MODEL_CHARS of
  // text in all, so switching back to a recent query costs no didOpen and
  // no analysis from scratch: 0.6 s and 90 MB for a 240 KiB query before.
  // The least recently shown go first.
  var KEEP_MODELS = 4;
  var KEEP_MODEL_CHARS = 4 << 20;
  var FONT_FAMILY = '"bqui mono", ui-monospace, Menlo, monospace';

  // fontFamilyCSS puts the user's family ([ui.editor] font_family) before
  // the page's own list, so an empty name, or a family that is not
  // installed, shows Fira Code ("bqui mono"). The name is a CSS string:
  // quotes and backslashes are escaped (Go refuses control characters).
  function fontFamilyCSS(name) {
    if (typeof name !== 'string' || name === '') return FONT_FAMILY;
    return '"' + name.replace(/["\\]/g, '\\$&') + '", ' + FONT_FAMILY;
  }
  var FONT_LOAD_TIMEOUT_MS = 3000;
  // ⌘-scroll units: WebKit's pixels per wheel line, and a page's worth.
  var WHEEL_LINE_PIXELS = 40;
  var WHEEL_PAGE_PIXELS = 800;
  var CHANGE_DEBOUNCE_MS = 300;
  // Caps on the edits a change report lists (see recordEdits): past them
  // the report carries the whole text. Go refuses more than
  // editor.MaxReportEdits edits in one report.
  var MAX_PENDING_EDITS = 512;
  var MAX_PENDING_CHARS = 64 << 10;
  // pending edits × text length (UTF-16 units): what Go may scan and
  // move for one report stays within a few copies of the text. Go counts
  // bytes (up to three per unit) against its own budget, so on non-ASCII
  // text it may still refuse a report and resync (editor.deltaWorkFloor).
  var MAX_PENDING_WORK = 32 << 20;
  // How recent a delta must be for a switch to keep the left document's
  // text (keepOutgoing), and how long that text is kept.
  var OUTGOING_DELTA_MS = 2000;
  var OUTGOING_KEEP_MS = 5000;
  var VIEW_DEBOUNCE_MS = 500;
  var RUN_FADE_MS = 2000;
  var RUN_MARKER_OWNER = 'bqui-run';
  // The longest text a drop inserts: a query file's limit
  // (store.MaxQueryBytes), counted in characters.
  var MAX_DROP_CHARS = 16 << 20;
  // Inputs of Monaco's widgets, which keep their own undo (Edit menu).
  var EDITOR_WIDGET_INPUTS = '.find-widget, .rename-box, .quick-input-widget, .bqui-vim-bar, .bqui-compose';

  // loadFonts resolves once the embedded font is usable (or after a timeout,
  // falling back to system monospace) so Monaco measures the right metrics.
  function loadFonts() {
    var load = Promise.all([
      document.fonts.load('400 13px "bqui mono"'),
      document.fonts.load('700 13px "bqui mono"'),
    ]);
    var timeout = new Promise(function (resolve) { setTimeout(resolve, FONT_LOAD_TIMEOUT_MS); });
    return Promise.race([load, timeout]).catch(function (err) {
      console.warn('bqui: editor font failed to load', fmt(err));
    });
  }

  // stats counts what crosses the bridge on the page side; Go reads it
  // with the app message "stats" (Bridge.PageStats). Times come from
  // performance.now() and are indicative only.
  var stats = newStats();
  function newStats() {
    return {
      recvCalls: 0, recvEnvelopes: 0, recvMs: 0, recvMaxMs: 0, recvByKey: {},
      posts: 0, postChars: 0, postsByKind: {},
      gutterUpdates: 0, gutterMs: 0, decorations: 0, changes: 0, changeFull: 0, changeDelta: 0, sums: 0, sumMs: 0,
      lag: { samples: 0, maxMs: 0, over50: 0, over100: 0 },
      diag: newDiagStats(),
    };
  }

  // While profiling, each publishDiagnostics frame is timed twice: a
  // JSON.parse of its text (WebKit parses the frame as a JS literal
  // before recv runs, which the page cannot time, so this stands in for
  // it) and its arrival to Monaco's marker change for that document
  // (the language client's conversion and the marker store, which run
  // after recv returns).
  function newDiagStats() {
    return { n: 0, chars: 0, parseMs: 0, parseMaxMs: 0, markersN: 0, markersMs: 0, markersMaxMs: 0 };
  }
  var diagArrived = {}; // Monaco URI string → arrival time; one per document
  // diagReceived records frame m and returns how long that took, which
  // recv leaves out of its own times.
  function diagReceived(m) {
    var start = performance.now(), d = stats.diag;
    var s = JSON.stringify(m);
    var t0 = performance.now();
    JSON.parse(s);
    var end = performance.now(), p = end - t0;
    d.n++;
    d.chars += s.length;
    d.parseMs += p;
    if (p > d.parseMaxMs) d.parseMaxMs = p;
    if (m.params && m.params.uri) diagArrived[monaco.Uri.parse(m.params.uri).toString()] = end;
    return end - start;
  }
  function diagMarkersChanged(uris) {
    var now = performance.now(), d = stats.diag;
    for (var i = 0; i < uris.length; i++) {
      var k = uris[i].toString(), at = diagArrived[k];
      if (at === undefined) continue;
      delete diagArrived[k];
      d.markersN++;
      d.markersMs += now - at;
      if (now - at > d.markersMaxMs) d.markersMaxMs = now - at;
    }
  }
  function envKey(t, m) {
    if (t === 'app') return 'app:' + m;
    return 'lsp:' + ((m && m.method) || 'response');
  }
  function bump(map, key, n, field) {
    var s = map[key] || (map[key] = { n: 0 });
    s.n++;
    s[field] = (s[field] || 0) + n;
  }

  // The lag probe measures how late a 16 ms timer fires on the page's
  // thread; it runs only while Go profiles ("profile" app message).
  var LAG_INTERVAL_MS = 16;
  var lagTimer = null;
  function setProfiling(on) {
    if (lagTimer) { clearInterval(lagTimer); lagTimer = null; }
    diagArrived = {};
    if (!on) return;
    stats.lag = { samples: 0, maxMs: 0, over50: 0, over100: 0 };
    var last = performance.now();
    lagTimer = setInterval(function () {
      var now = performance.now();
      var late = now - last - LAG_INTERVAL_MS;
      last = now;
      var l = stats.lag;
      l.samples++;
      if (late > l.maxMs) l.maxMs = late;
      if (late > 50) l.over50++;
      if (late > 100) l.over100++;
    }, LAG_INTERVAL_MS);
  }

  function post(env) {
    if (!handler) return;
    var s = JSON.stringify(env);
    stats.posts++;
    stats.postChars += s.length;
    bump(stats.postsByKind, envKey(env.t, env.m), s.length, 'chars');
    handler.postMessage(s);
  }

  function app(method, params) {
    post({ t: 'app', m: method, p: params === undefined ? null : params });
  }

  function fmt(v) {
    if (v instanceof Error) return v.stack || v.message;
    if (typeof v === 'string') return v;
    try { return JSON.stringify(v); } catch (_) { return String(v); }
  }

  // Forward console output and errors to Go (visible in bqui's log / smoke).
  ['log', 'info', 'warn', 'error'].forEach(function (level) {
    var orig = console[level].bind(console);
    console[level] = function () {
      try { app('console', { level: level, msg: Array.prototype.map.call(arguments, fmt).join(' ') }); } catch (_) { /* ignore */ }
      orig.apply(null, arguments);
    };
  });
  window.addEventListener('error', function (e) {
    app('console', { level: 'error', msg: e.message + ' @ ' + e.filename + ':' + e.lineno });
  });
  window.addEventListener('unhandledrejection', function (e) {
    // Monaco cancels its pending tooltip timer when a suggestion is
    // accepted or dismissed. WebKit surfaces that cancellation as a rejection.
    var reason = e.reason;
    if (reason instanceof Error && reason.name === 'Canceled' && reason.message === 'Canceled' &&
        String(reason.stack).includes('/monaco/vs/')) {
      e.preventDefault();
      return;
    }
    app('console', { level: 'error', msg: 'unhandled rejection: ' + fmt(reason) });
  });

  // Bounds on the page's LSP document-open gate: open document URIs
  // remembered between didOpen and didClose, and requests held while a
  // synchronous turn (MonacoLspClient.setServerCapabilities) registers
  // language providers ahead of sending didOpen.
  var MAX_OPEN_LSP_DOCS = 64;
  var MAX_HELD_LSP_REQS = 32;
  var openLspURIs = Object.create(null);
  var openLspOrder = [];
  var heldLsp = [];
  var heldLspScheduled = false;

  function rememberLspOpen(uri) {
    if (openLspURIs[uri]) return;
    while (openLspOrder.length >= MAX_OPEN_LSP_DOCS) {
      delete openLspURIs[openLspOrder.shift()];
    }
    openLspURIs[uri] = true;
    openLspOrder.push(uri);
  }

  function forgetLspOpen(uri) {
    if (!openLspURIs[uri]) return;
    delete openLspURIs[uri];
    var idx = openLspOrder.indexOf(uri);
    if (idx >= 0) openLspOrder.splice(idx, 1);
  }

  function releaseHeldLsp(uri) {
    var keep = [];
    for (var i = 0; i < heldLsp.length; i++) {
      if (!uri || heldLsp[i].uri === uri) post({ t: 'lsp', m: heldLsp[i].msg });
      else keep.push(heldLsp[i]);
    }
    heldLsp = keep;
  }

  function flushHeldLsp() {
    heldLspScheduled = false;
    releaseHeldLsp('');
  }

  // Completion requests bqls answered with isIncomplete, by request id.
  // Monaco's LSP client drops the flag, so it would only filter its first
  // (partial) list as the user types; the wrapped provider below sets it.
  // Both maps hold at most LSP_COMPLETION_CAP entries.
  //
  // A table completion bqls answers from its cache while a live catalog
  // search runs is incomplete too. When bqpls/catalogSearch then reports the
  // search done with hits (the app's catalogSearchDone), the list is asked
  // again once, if the cursor is where the last request left it and the
  // user has not pressed Escape since: the live tables show without another
  // keystroke. lspCompletion.at holds each request's place (bounded the
  // same way); retried is the place already asked again.
  var LSP_COMPLETION_CAP = 32;
  var lspCompletion = { lastSent: null, sent: {}, incomplete: {}, at: {}, dismissed: null, retried: '' };

  function boundedSet(map, key, value) {
    var keys = Object.keys(map);
    if (keys.length >= LSP_COMPLETION_CAP) delete map[keys[0]];
    map[key] = value;
  }

  // completionPlace is the editor's document, version and cursor offset, as
  // one key (null without an editor).
  function completionPlace() {
    var ed = state.editor;
    var model = ed && ed.getModel(), pos = ed && ed.getPosition();
    if (!model || !pos) return null;
    var uri = model.uri.toString(true).toLowerCase();
    return { uri: uri, key: uri + '@' + model.getVersionId() + ':' + model.getOffsetAt(pos) };
  }

  function noteCompletionReply(m) {
    delete lspCompletion.sent[m.id];
    var incomplete = !!(m.result && m.result.isIncomplete);
    boundedSet(lspCompletion.incomplete, m.id, incomplete);
    if (lspCompletion.at[m.id]) lspCompletion.at[m.id].incomplete = incomplete;
  }

  // catalogSearchDone asks again for the last table completion when a live
  // catalog search for uri finished with hits (see lspCompletion), and
  // tells the app what it did and why.
  function catalogSearchDone(uri) {
    var why = catalogSearchSkip(uri);
    if (!why) {
      var ed = state.editor;
      lspCompletion.retried = completionPlace().key;
      // A trigger while the list is open keeps the list it has: close it,
      // then ask anew on the next turn.
      ed.trigger('bqui', 'hideSuggestWidget', {});
      setTimeout(function () { ed.trigger('bqui', 'editor.action.triggerSuggest', {}); }, 0);
    }
    app('catalogSearchDone', { asked: !why, why: why || 'asked again' });
  }

  // catalogSearchSkip says why a finished live search for uri does not ask
  // for the completion again ('' when it does).
  function catalogSearchSkip(uri) {
    var ed = state.editor, id = lspCompletion.lastSent;
    var asked = id != null ? lspCompletion.at[id] : null;
    if (!ed || !asked) return 'no completion request';
    if (!asked.incomplete) return 'the last completion was complete';
    if (lspCompletion.dismissed === id) return 'dismissed with Escape';
    if (!ed.hasTextFocus()) return 'the editor has no focus';
    var now = completionPlace();
    if (!now || now.key !== asked.key) return 'the cursor or text moved';
    if (lspCompletion.retried === now.key) return 'already asked again here';
    if (uri && uri.toLowerCase() !== now.uri) return 'another document';
    return '';
  }

  function postLsp(msg) {
    if (msg && msg.method === 'textDocument/completion' && msg.id != null) {
      lspCompletion.lastSent = msg.id;
      boundedSet(lspCompletion.sent, msg.id, true);
      var place = completionPlace();
      if (place) boundedSet(lspCompletion.at, msg.id, { key: place.key, incomplete: false });
    }
    var td = msg && msg.params && msg.params.textDocument;
    // Monaco's LSP client lowercases URIs in didOpen/didChange/didClose
    // but not in requests (for example "%3F" from "?" in a file name).
    var uri = td && typeof td.uri === 'string' ? (td.uri = td.uri.toLowerCase()) : '';
    if (msg && msg.method === 'textDocument/didOpen' && uri) {
      rememberLspOpen(uri);
      post({ t: 'lsp', m: msg });
      releaseHeldLsp(uri);
      return;
    }
    if (msg && msg.method === 'textDocument/didClose' && uri) {
      releaseHeldLsp(uri);
      forgetLspOpen(uri);
      post({ t: 'lsp', m: msg });
      return;
    }
    if (uri && msg.id !== undefined && msg.method && !openLspURIs[uri]) {
      if (heldLsp.length >= MAX_HELD_LSP_REQS) post({ t: 'lsp', m: heldLsp.shift().msg });
      heldLsp.push({ uri: uri, msg: msg });
      if (!heldLspScheduled) {
        heldLspScheduled = true;
        Promise.resolve().then(flushHeldLsp);
      }
      return;
    }
    post({ t: 'lsp', m: msg });
  }

  // A Worker-shaped port: Monaco's createTransportToWorker() only needs
  // postMessage and addEventListener('message').
  var lspListeners = [];
  var port = {
    postMessage: postLsp,
    addEventListener: function (type, fn) { if (type === 'message') lspListeners.push(fn); },
    removeEventListener: function (type, fn) {
      lspListeners = lspListeners.filter(function (f) { return f !== fn; });
    },
  };

  // doc is the key of the shown document (set by Go with setText); every
  // report is tagged with it, so Go applies late reports to the document
  // they came from. flushReports sends pending reports at once.
  var state = {
    editor: null, mode: 'system', pendingObjects: {}, nextObject: 1, pendingClips: {}, nextClip: 1,
    doc: '', flushReports: function () {}, textSent: function () {}, resendText: function () {},
    keepOutgoing: function () {}, resendOutgoing: function () { return false; }, reportChange: null,
    // syncedAt is the sync epoch and model version Go's copy of the text
    // holds once the reports sent so far arrive; alignOnType follows
    // [ui.editor] align_on_type (bqui-align.js); trimTrailingWhitespace
    // follows [ui.editor] trim_trailing_whitespace.
    syncedAt: function () { return { epoch: -1, version: -1 }; }, alignOnType: true, align: null,
    trimTrailingWhitespace: true, trimApplying: false,
    baseCursorStyle: 'line', baseCursorBlinking: 'blink', vim: null,
    // completionMatch is [ui.completion] match: the modes a suggestion may
    // match the typed word by, in priority order (bqui-match.js).
    completionMatch: window.bquiMatch.modes(null), invalidateCompletion: null,
  };
  var OBJECT_SCHEME = 'bqui-object';
  var OBJECT_LOOKUP_TIMEOUT_MS = 2000;
  var CLIPBOARD_TIMEOUT_MS = 2000;

  // takeFocus gives Monaco the focus for the app (a document switch, Go
  // to Definition, an inserted snippet). Go makes the web view first
  // responder before it asks, but the request lands later: if the user
  // focused another view meanwhile, a DOM focus would make WebKit take
  // the first responder back. The page's own focus state cannot tell,
  // since WebKit reports the lost first responder late, so the page asks
  // Go (wantFocus), which answers focusNow only while the web view is
  // still the key window's first responder. Without that answer the
  // request waits for the page's next focus, for FOCUS_INTENT_MS, so a
  // stale request never takes the focus later. A request also lapses
  // when an input other than Monaco's text takes the DOM focus meanwhile
  // (the Compose box, the find widget an action opened): the page's
  // focus goes back to it. When the page gains the focus with nothing in
  // it focused, Monaco takes it whatever the request's age: AppKit made
  // the web view first responder, so nothing is taken from another view,
  // and typing would otherwise go nowhere; unless the user selected text
  // outside the editor (a Compose status line, a hover), which focusing
  // Monaco would drop, so ⌘C would copy an editor line instead. Clicks
  // and drops focus directly: the page is focused by then.
  var FOCUS_INTENT_MS = 1500;
  // Monaco's own text input: a textarea, or the EditContext element where
  // the browser has that API.
  var MONACO_TEXT_INPUTS = ['inputarea', 'native-edit-context'];
  var focusWantedAt = 0;
  var focusSeq = 0;
  var focusTarget = null;
  // escapeQuoted escapes s for the inside of a GoogleSQL quoted
  // identifier or string closed by q (` or '): the backslash, q and line
  // breaks, as sqlorder.QuoteIdent does.
  function escapeQuoted(s, q) {
    var out = '';
    for (var i = 0; i < s.length; i++) {
      var c = s.charAt(i);
      if (c === '\\' || c === q) out += '\\' + c;
      else if (c === '\n') out += '\\n';
      else if (c === '\r') out += '\\r';
      else out += c;
    }
    return out;
  }
  // referenceEdit is the edit Telescope's Insert Reference (⌘I) makes for
  // the catalog object id (project.dataset.name) at the selection. An empty
  // document gets a query on a table. After an opening backtick or single
  // quote the name goes in escaped for that quote and closes it, unless the
  // closing quote already follows. Anywhere else, after FROM included, it
  // goes in quoted in backticks. caret is where the cursor goes: after the
  // name and its closing quote.
  function referenceEdit(model, sel, id, table) {
    var ident = escapeQuoted(id, '`');
    if (table && model.getValue().trim() === '') {
      var whole = 'SELECT *\n  FROM `' + ident + '`';
      return { range: model.getFullModelRange(), text: whole, caret: { lineNumber: 2, column: whole.length - whole.indexOf('\n') } };
    }
    var line = model.getLineContent(sel.startLineNumber);
    var before = line.slice(0, sel.startColumn - 1);
    var next = model.getLineContent(sel.endLineNumber).charAt(sel.endColumn - 1);
    var quote = before.slice(-1);
    var text = '`' + ident + '`';
    var skip = 0;
    if ((quote === '`' || quote === "'") && openQuote(before) === quote) {
      var inside = escapeQuoted(id, quote);
      text = next === quote ? inside : inside + quote;
      skip = next === quote ? 1 : 0;
    }
    return { range: sel, text: text, caret: { lineNumber: sel.startLineNumber, column: sel.startColumn + text.length + skip } };
  }
  // openQuote returns the quote (', " or `) left open at the end of line, or
  // '' when none is: a backslash escapes the next character inside a quote,
  // and -- or # outside one starts a comment, which holds no quote.
  function openQuote(line) {
    var open = '';
    for (var i = 0; i < line.length; i++) {
      var c = line.charAt(i);
      if (open) {
        if (c === '\\') i++;
        else if (c === open) open = '';
      } else if (c === "'" || c === '"' || c === '`') {
        open = c;
      } else if (c === '#' || (c === '-' && line.charAt(i + 1) === '-')) {
        return '';
      }
    }
    return open;
  }
  // insertReference applies referenceEdit as its own undo step.
  function insertReference(ed, id, table) {
    var e = referenceEdit(ed.getModel(), ed.getSelection(), id, table);
    ed.pushUndoStop();
    ed.executeEdits('bqui', [{ range: e.range, text: e.text, forceMoveMarkers: true }]);
    ed.pushUndoStop();
    ed.setPosition(e.caret);
    ed.revealPosition(e.caret);
  }
  function takeFocus(fn) {
    focusWantedAt = performance.now();
    focusSeq++;
    focusTarget = typeof fn === 'function' ? fn : null;
    app('wantFocus', { seq: focusSeq });
  }
  // focusNow is Go's answer to the latest wantFocus: the web view still
  // has the first responder, so Monaco (or Compose) takes the DOM focus,
  // unless the request lapsed or a newer one waits for its own answer.
  function focusNow(seq) {
    if (seq !== focusSeq || !focusWantedAt || performance.now() - focusWantedAt >= FOCUS_INTENT_MS) return;
    focusWantedAt = 0;
    var fn = focusTarget;
    focusTarget = null;
    if (fn) fn(); else state.editor.focus();
  }
  // cancelFocus revokes any pending wantFocus/focusNow when native first
  // responder leaves the web view so a queued focusNow cannot steal focus.
  function cancelFocus() {
    focusSeq++;
    focusWantedAt = 0;
    focusTarget = null;
  }
  function isMonacoText(t) {
    if (state.editor && state.editor.hasTextFocus()) return true;
    return !!(t && t.classList && MONACO_TEXT_INPUTS.some(function (c) { return t.classList.contains(c); }));
  }
  // selectedOutsideEditor reports a text selection the user made in the
  // page outside the editor's own DOM.
  function selectedOutsideEditor() {
    var sel = window.getSelection();
    return !!(sel && !sel.isCollapsed && sel.anchorNode &&
      !state.editor.getContainerDomNode().contains(sel.anchorNode));
  }
  window.addEventListener('focus', function () {
    var wanted = focusWantedAt && performance.now() - focusWantedAt < FOCUS_INTENT_MS;
    var target = wanted ? focusTarget : null;
    var a = document.activeElement;
    focusWantedAt = 0;
    focusTarget = null;
    if (!state.editor) return;
    // The event can be as late as the page's focus state, so Go confirms
    // the first responder here too.
    if (wanted) takeFocus(target);
    else if ((!a || a === document.body) && !selectedOutsideEditor()) takeFocus();
  });
  document.addEventListener('focusin', function (e) {
    if (!focusWantedAt) return;
    var t = e.target;
    var seq = focusSeq;
    // Monaco updates its own focus state from the same event: look once
    // it has.
    Promise.resolve().then(function () {
      if (focusSeq === seq && !isMonacoText(t)) {
        focusWantedAt = 0;
        focusTarget = null;
      }
    });
  }, true);

  // textSum is a change report's checksum: FNV-1a (32 bits) over the
  // text's UTF-16 code units, the same as editor.TextSum in Go. An
  // unpaired surrogate counts as U+FFFD, which is what JSON decoding in Go
  // turns it into. (charCodeAt past either end is NaN, which fails the
  // pairing test: an edge surrogate is unpaired.)
  function textSum(s) {
    var h = 0x811c9dc5;
    for (var i = 0; i < s.length; i++) {
      var c = s.charCodeAt(i);
      if ((c & 0xF800) === 0xD800) {
        var high = c < 0xDC00;
        var mate = high ? s.charCodeAt(i + 1) : s.charCodeAt(i - 1);
        if (!(high ? (mate & 0xFC00) === 0xDC00 : (mate & 0xFC00) === 0xD800)) c = 0xFFFD;
      }
      h = Math.imul(h ^ c, 0x01000193) >>> 0;
    }
    return h;
  }

  function modelURI(model) {
    // Monaco's LSP client lowercases URIs; report them the same way.
    return model.uri.toString(true).toLowerCase();
  }

  function runPayload(atCursor) {
    var ed = state.editor;
    var model = ed.getModel();
    var sel = ed.getSelection();
    var pos = ed.getPosition();
    var out = {
      doc: state.doc || '',
      uri: modelURI(model),
      version: model.getVersionId(),
      text: model.getValue(),
      selection: sel && !sel.isEmpty() ? model.getValueInRange(sel) : '',
      cursor: { line: pos.lineNumber - 1, character: pos.column - 1 },
      atCursor: !!atCursor,
    };
    if (out.selection) {
      out.selStart = { line: sel.startLineNumber - 1, character: sel.startColumn - 1 };
      out.selEnd = { line: sel.endLineNumber - 1, character: sel.endColumn - 1 };
    }
    return out;
  }

  // Run marks: the SQL a run executes is tracked by a decoration from the
  // run's start (Go's runMark) to its end (runMarkEnd). Run Statement at
  // Cursor shows it (a faint tint and a gutter bar, then a green or red bar
  // that fades); other runs track it invisibly. A placed run error is a
  // marker of owner bqui-run. An edit touching the run's lines, another
  // run or another document clears both, and Go hears runMarkCleared.
  function runMarkOptions(highlight, outcome) {
    var o = {
      description: 'bqui-run',
      stickiness: monaco.editor.TrackedRangeStickiness.NeverGrowsWhenTypingAtEdges,
    };
    if (!highlight) return o;
    o.isWholeLine = true;
    if (outcome) {
      o.linesDecorationsClassName = 'bqui-run-bar bqui-run-' + outcome;
    } else {
      o.className = 'bqui-run-tint';
      o.linesDecorationsClassName = 'bqui-run-bar';
    }
    return o;
  }

  function runMarkLines(m) {
    var r = m.coll.getRange(0);
    if (r) m.lines = [r.startLineNumber, r.endLineNumber];
  }

  // clearRunMark removes the run's decoration and error marker; with
  // notify, Go hears that the page dropped them.
  function clearRunMark(notify) {
    var m = state.runMark;
    var model = state.editor && state.editor.getModel();
    if (m) {
      state.runMark = null;
      if (m.fade) clearTimeout(m.fade);
      m.coll.clear();
      // Monaco keeps markers by URI, past the model's disposal.
      if (!m.model.isDisposed()) monaco.editor.setModelMarkers(m.model, RUN_MARKER_OWNER, []);
      if (notify) app('runMarkCleared', { id: m.id });
    }
    if (model) monaco.editor.setModelMarkers(model, RUN_MARKER_OWNER, []);
  }

  function clamp(v, lo, hi) { return Math.max(lo, Math.min(hi, v)); }

  // runErrorMarker underlines a placed run error: its span, or the word at
  // its position (one character when there is none).
  function runErrorMarker(model, e) {
    var sl = clamp(e.line, 1, model.getLineCount());
    var sc = clamp(e.column, 1, model.getLineMaxColumn(sl));
    var el = sl, ec;
    if (e.endLine) {
      el = clamp(e.endLine, sl, model.getLineCount());
      ec = clamp(e.endColumn, 1, model.getLineMaxColumn(el));
    } else {
      var w = model.getWordAtPosition({ lineNumber: sl, column: sc });
      if (w) { sc = w.startColumn; ec = w.endColumn; } else ec = Math.min(sc + 1, model.getLineMaxColumn(sl));
    }
    return {
      severity: monaco.MarkerSeverity.Error, source: 'BigQuery', message: e.message || '',
      startLineNumber: sl, startColumn: sc, endLineNumber: el, endColumn: ec,
    };
  }

  // The statement the job tree picked is tinted whole-line until another
  // pick, the script again, or a change of document clears it.
  function tintStatement(ed, p) {
    clearStatementTint();
    var model = ed.getModel();
    if (!model) return;
    var n = model.getLineCount();
    var from = clamp(p.line, 1, n), to = clamp(p.endLine || p.line, from, n);
    state.statementTint = {
      model: model,
      coll: ed.createDecorationsCollection([{
        range: new monaco.Range(from, 1, to, 1),
        options: { description: 'bqui-statement', isWholeLine: true, className: 'bqui-statement-tint' },
      }]),
    };
    if (!state.statementTintHooked) {
      state.statementTintHooked = true;
      ed.onDidChangeModel(clearStatementTint);
    }
  }

  function clearStatementTint() {
    var t = state.statementTint;
    if (!t) return;
    state.statementTint = null;
    t.coll.clear();
  }

  function startRunMark(ed, p) {
    clearRunMark(false);
    var model = ed.getModel();
    if (model.getVersionId() !== p.version) {
      // The text changed since the run was asked for: nothing to mark.
      app('runMarkCleared', { id: p.id });
      return;
    }
    var r = model.getFullModelRange();
    if (p.range) {
      var s = p.range.start, e = p.range.end;
      r = model.validateRange(new monaco.Range(s.line + 1, s.character + 1, e.line + 1, e.character + 1));
      // A range ending at the start of a line does not cover that line.
      if (r.endColumn === 1 && r.endLineNumber > r.startLineNumber) {
        r = new monaco.Range(r.startLineNumber, r.startColumn, r.endLineNumber - 1, model.getLineMaxColumn(r.endLineNumber - 1));
      }
    }
    var coll = ed.createDecorationsCollection([{ range: r, options: runMarkOptions(p.highlight, '') }]);
    state.runMark = {
      id: p.id, coll: coll, model: model, highlight: !!p.highlight,
      lines: [r.startLineNumber, r.endLineNumber], startLine: r.startLineNumber,
    };
  }

  // placeRunError underlines the run's error where it is now: Go placed it
  // for the run's start, and edits above the run since then moved the
  // region (edits in the run's lines clear the mark instead). The page
  // reports the position back, so the note under the editor follows.
  function placeRunError(m) {
    var r = m.coll.getRange(0);
    if (!m.err || !r || m.model.isDisposed()) return;
    var shift = r.startLineNumber - m.startLine;
    var e = {
      line: m.err.line + shift, column: m.err.column, message: m.err.message,
      endLine: m.err.endLine ? m.err.endLine + shift : 0, endColumn: m.err.endColumn || 0,
    };
    monaco.editor.setModelMarkers(m.model, RUN_MARKER_OWNER, [runErrorMarker(m.model, e)]);
    if (m.placedLine !== e.line) {
      m.placedLine = e.line;
      app('runMarkPlaced', { id: m.id, line: e.line, column: e.column, endLine: e.endLine, endColumn: e.endColumn });
    }
  }

  function endRunMark(ed, p) {
    var m = state.runMark;
    if (!m || m.id !== p.id) return;
    var model = ed.getModel();
    if (model !== m.model || p.outcome === 'cancelled') { clearRunMark(false); return; }
    var r = m.coll.getRange(0);
    if (!r) { clearRunMark(false); return; }
    if (p.error) {
      m.err = p.error;
      m.placedLine = p.error.line; // Go's own placement
      placeRunError(m);
    }
    if (!m.highlight) {
      if (!p.error) clearRunMark(false);
      return;
    }
    m.coll.set([{ range: r, options: runMarkOptions(true, p.outcome) }]);
    m.fade = setTimeout(function () {
      m.fade = null;
      if (state.runMark !== m) return;
      var still = m.coll.getRange(0);
      // The region stays tracked (invisibly) while the error marker lives.
      if (p.error && still) m.coll.set([{ range: still, options: runMarkOptions(false, '') }]);
      else clearRunMark(false);
    }, RUN_FADE_MS);
  }

  // showModel puts the document at path in the editor under its file URI.
  // The previous model is disposed, which closes it in the language server.
  // Text equal to the shown model's is left alone: setValue would wipe its
  // undo stack (reopening the open query, File > Open of the same file).
  // The URI is lowercased because Monaco's LSP client lowercases it in
  // didOpen/didChange/didClose but not in requests: a mixed-case path would
  // make every request name a document the server never opened. macOS
  // volumes are case-insensitive by default, so the server still finds the
  // file's .bqlang/config.toml through the lowercased path.
  // Every message that reaches here must end its evaluateJavaScript call
  // (Go sends it with SendAppYield), so the microtasks the swap queued run
  // before the next swap: a second swap before them makes Monaco's word
  // highlighter throw "Unexpected error during occurrence request". Never
  // call ed.setModel elsewhere.
  var disposeTimers = Object.create(null);
  var keptModels = []; // models shown before, least recent first
  function showModel(ed, path, text) {
    var uri = monaco.Uri.file(path.toLowerCase());
    var nextKey = uri.toString();
    if (disposeTimers[nextKey]) {
      clearTimeout(disposeTimers[nextKey]);
      delete disposeTimers[nextKey];
    }
    var cur = ed.getModel();
    if (cur && cur.uri.toString() === nextKey) { setValueKeepingUndo(cur, text); return; }
    var next = monaco.editor.getModel(uri) || monaco.editor.createModel(text, 'sql', uri);
    if (next.getValue() !== text) next.setValue(text);
    ed.setModel(next);
    unkeepModel(next);
    if (cur && cur !== next && !cur.isDisposed()) keepModel(ed, cur);
  }

  function unkeepModel(model) {
    var i = keptModels.indexOf(model);
    if (i >= 0) keptModels.splice(i, 1);
  }

  // keepModel keeps the model ed showed until now, then lets the least
  // recently shown go past KEEP_MODELS or KEEP_MODEL_CHARS.
  function keepModel(ed, model) {
    unkeepModel(model);
    keptModels.push(model);
    var chars = 0;
    for (var i = 0; i < keptModels.length; i++) chars += keptModels[i].getValueLength();
    while (keptModels.length > KEEP_MODELS || (keptModels.length > 0 && chars > KEEP_MODEL_CHARS)) {
      var old = keptModels.shift();
      chars -= old.getValueLength();
      disposeLater(ed, old);
    }
  }

  // disposeLater disposes a model ed no longer shows. Requests still
  // running on it (semantic tokens, code lenses) reject if it is disposed
  // under them, so it goes a little later.
  function disposeLater(ed, model) {
    var key = model.uri.toString();
    if (disposeTimers[key]) clearTimeout(disposeTimers[key]);
    disposeTimers[key] = setTimeout(function () {
      delete disposeTimers[key];
      if (ed.getModel() !== model && !model.isDisposed() && keptModels.indexOf(model) < 0) model.dispose();
    }, MODEL_DISPOSE_DELAY_MS);
  }

  // setKeybindings replaces the keybindings.json rules Monaco applies
  // itself (editor commands, "-editor.x" removals). Monaco's disposer finds
  // its rules by the first one, so it is never given an empty list.
  var KB_MODS = { cmd: 'CtrlCmd', ctrl: 'WinCtrl', alt: 'Alt', shift: 'Shift' };
  function setKeybindings(rules) {
    if (state.kbRules) { state.kbRules.dispose(); state.kbRules = null; }
    var list = [];
    rules.forEach(function (r) {
      var code = monaco.KeyCode[r.code];
      if (code === undefined) { console.warn('keybindings: no key code ' + r.code); return; }
      var kb = code;
      (r.mods || []).forEach(function (m) { if (KB_MODS[m]) kb |= monaco.KeyMod[KB_MODS[m]]; });
      list.push({ keybinding: kb, command: r.command, when: r.when || null });
    });
    if (list.length) state.kbRules = monaco.editor.addKeybindingRules(list);
  }

  // installDrop makes drops of plain text on the editor insert it at the
  // drop point as one undoable edit: the sidebar trees drag an object's
  // SQL reference this way, and other apps' text drags arrive the same
  // way. A dotted caret marks the drop point while dragging. Every drop
  // is taken, text or not, so a dropped file never navigates the page
  // away from the editor. Text longer than MAX_DROP_CHARS (the query file
  // limit) is refused with a warning.
  function installDrop(ed, node) {
    var caret = ed.createDecorationsCollection();
    function hasText(e) {
      var types = (e.dataTransfer && e.dataTransfer.types) || [];
      return Array.prototype.indexOf.call(types, 'text/plain') >= 0;
    }
    function writable() { return !locked(); }
    function dropPosition(e) {
      var t = ed.getTargetAtClientPoint(e.clientX, e.clientY);
      return (t && t.position) || null;
    }
    node.addEventListener('dragover', function (e) {
      e.preventDefault();
      e.stopPropagation();
      var pos = hasText(e) && writable() ? dropPosition(e) : null;
      e.dataTransfer.dropEffect = pos ? 'copy' : 'none';
      caret.set(pos ? [{ range: monaco.Range.fromPositions(pos), options: { description: 'bqui-drop', className: 'dnd-target', showIfCollapsed: true } }] : []);
    }, true);
    node.addEventListener('dragleave', function (e) {
      if (!node.contains(e.relatedTarget)) caret.clear();
    }, true);
    node.addEventListener('drop', function (e) {
      e.preventDefault();
      e.stopPropagation();
      caret.clear();
      var pos = hasText(e) && writable() ? dropPosition(e) : null;
      if (!pos) return;
      var text = e.dataTransfer.getData('text/plain');
      if (!text) return;
      var max = state.maxDropChars || MAX_DROP_CHARS;
      if (text.length > max) {
        console.warn('drop refused: ' + text.length + ' characters, more than the ' + max + ' a query holds');
        return;
      }
      ed.pushUndoStop();
      ed.executeEdits('bqui-drop', [{ range: monaco.Range.fromPositions(pos), text: text, forceMoveMarkers: true }]);
      ed.pushUndoStop();
      ed.focus();
    }, true);
    // Drops beside the editor (padding, margins) must not navigate either.
    ['dragover', 'drop'].forEach(function (type) {
      window.addEventListener(type, function (e) { e.preventDefault(); });
    });
  }

  // locked reports whether the shown document takes no edits (a file bqui
  // may not write, Go's setText/setLock).
  function locked() { return !!state.editor.getOption(monaco.editor.EditorOption.readOnly); }

  // refuseLocked tells Go an edit (what: insert, append, compose, …) was
  // refused because the document is locked; the status bar says why.
  state.refuseLocked = function (what) { app('lockedEdit', { doc: state.doc, what: what }); };

  // mdEscape escapes Markdown so a file name shows literally in Monaco's
  // read-only message.
  function mdEscape(s) { return String(s).replace(/[\\`*_{}[\]()#+\-.!|<>]/g, '\\$&'); }

  // applyLock makes the editor read-only (on) or editable. Ghost text and
  // a Compose box go first: the box's Discard needs a writable editor.
  function applyLock(ed, on, message) {
    if (on) {
      if (state.ghost) state.ghost.leaving();
      if (state.compose) state.compose.lock();
      if (state.vim) state.vim.leaving();
    }
    ed.updateOptions({ readOnly: !!on, readOnlyMessage: on ? { value: mdEscape(message || '') } : undefined });
  }

  // setValueKeepingUndo replaces a model's text unless it is unchanged.
  function setValueKeepingUndo(model, text) {
    if (model.getValue() !== text) model.setValue(text);
  }

  // trimTrailingWhitespace removes trailing spaces and tabs from every line
  // as one undoable edit, keeping cursors, selections and scroll intact. It
  // is a no-op when the editor is locked, a Compose review is open, or no
  // line ends with horizontal whitespace.
  function trimTrailingWhitespace(ed) {
    if (!ed || locked()) return false;
    if (state.compose && state.compose.textWithoutReview && state.compose.textWithoutReview() !== null) return false;
    var model = ed.getModel();
    if (!model) return false;
    var ops = [];
    var trimmedMaxCol = {};
    for (var line = 1, n = model.getLineCount(); line <= n; line++) {
      var content = model.getLineContent(line);
      var end = content.length;
      while (end > 0) {
        var ch = content.charCodeAt(end - 1);
        if (ch !== 32 && ch !== 9) break;
        end--;
      }
      if (end < content.length) {
        trimmedMaxCol[line] = end + 1;
        ops.push({
          range: new monaco.Range(line, end + 1, line, content.length + 1),
          text: '',
          forceMoveMarkers: true,
        });
      }
    }
    if (!ops.length) return false;
    var afterSels = (ed.getSelections() || []).map(function (sel) {
      var sm = trimmedMaxCol[sel.selectionStartLineNumber];
      var pm = trimmedMaxCol[sel.positionLineNumber];
      return new monaco.Selection(
        sel.selectionStartLineNumber, sm ? Math.min(sel.selectionStartColumn, sm) : sel.selectionStartColumn,
        sel.positionLineNumber, pm ? Math.min(sel.positionColumn, pm) : sel.positionColumn
      );
    });
    state.trimApplying = true;
    try {
      ed.pushUndoStop();
      ed.executeEdits('bqui-trim', ops, function () { return afterSels; });
      ed.pushUndoStop();
    } finally {
      state.trimApplying = false;
    }
    if (state.vim && state.vim.clampNormal) state.vim.clampNormal();
    return true;
  }

  function applyTheme() {
    state.themeName = state.isDark() ? 'bqui-dark' : 'bqui-light';
    monaco.editor.setTheme(state.themeName);
  }

  function handleApp(method, p) {
    var ed = state.editor;
    if (!ed) return;
    switch (method) {
      case 'setText': {
        // p: { text, doc?, path?, view?, line?, character? }. Reports pending
        // for the outgoing document go first, tagged with its key. With a
        // path the document gets its own model under that file URI, so the
        // language server resolves the file's .bqlang/config.toml.
        // Compose goes first: a review is discarded before the outgoing
        // text is reported, so an unreviewed change is never saved.
        if (p.doc !== undefined && p.doc !== state.doc) state.ghost.leaving();
        if (state.compose && p.doc !== undefined) state.compose.leaving(p.doc);
        if (state.vim) state.vim.leaving();
        state.flushReports(true);
        if (p.doc !== undefined && p.doc !== state.doc) state.keepOutgoing();
        clearRunMark(true);
        if (p.doc !== undefined) state.doc = p.doc;
        // p.locked: the file is read-only and unedited. A message without
        // it (tests' SetText) leaves the mode alone.
        if ('locked' in p) applyLock(ed, p.locked, p.lockMessage);
        state.quiet = true; // restoring text is not an edit
        if (p.path) showModel(ed, p.path, p.text || '');
        else setValueKeepingUndo(ed.getModel(), p.text || '');
        var restored = false;
        if (p.view) {
          try { ed.restoreViewState(JSON.parse(p.view)); restored = true; } catch (err) {
            console.warn('bqui: view state not restored', fmt(err));
          }
        }
        if (!restored && p.line !== undefined) {
          var at = { lineNumber: (p.line || 0) + 1, column: (p.character || 0) + 1 };
          ed.setPosition(at);
          ed.revealPositionInCenter(at);
        }
        state.quiet = false;
        state.textSent();
        // Tell Go where the restored cursor is (a cursor-only report).
        if (restored) state.reportChange();
        if (state.compose) state.compose.shown();
        if (state.vim) state.vim.shown();
        break;
      }
      case 'setLock':
        // p: { doc, locked, message }. The open file's permission changed
        // (or edits unlocked it). A stale document is ignored.
        if (p.doc === state.doc) applyLock(ed, p.locked, p.message);
        break;
      case 'flush':
        // Go is about to quit or save (⌘S): optionally trim trailing spaces
        // for Save, then send pending reports now. During a Compose review
        // trim is skipped and reports carry the text without the change
        // under review, so ⌘S saves the user's own text and the review
        // stays open.
        if (p.trim && state.trimTrailingWhitespace !== false && (!p.doc || p.doc === state.doc)) {
          trimTrailingWhitespace(ed);
        }
        state.flushReports();
        app('flushed', { id: p.id });
        break;
      case 'trimTrailingWhitespace':
        if ((!p.doc || p.doc === state.doc) && state.trimTrailingWhitespace !== false) {
          trimTrailingWhitespace(ed);
        }
        break;
      case 'resendText':
        // p: { doc }. Go's copy of the text is out of step: send the whole
        // text of the shown document, or the text kept for the document
        // just left (a delta for it may have failed in Go after the
        // switch), then answer resent; ok is false when neither is there,
        // and that document's last edits are then lost to Go.
        var resentOK = p.doc === state.doc ? (state.resendText(), true) : state.resendOutgoing(p.doc);
        app('resent', { doc: p.doc, ok: resentOK });
        break;
      case 'setTheme':
        // p: { light, dark: IStandaloneThemeData, mode: system|light|dark,
        //      fontSize, ligatures }
        if (p.light) monaco.editor.defineTheme('bqui-light', p.light);
        if (p.dark) monaco.editor.defineTheme('bqui-dark', p.dark);
        state.mode = p.mode || 'system';
        applyTheme();
        if (p.fontSize) ed.updateOptions({ fontSize: p.fontSize, fontLigatures: p.ligatures !== false });
        var active = state.isDark() ? p.dark : p.light;
        document.body.style.background = (active && active.colors && active.colors['editor.background']) || '';
        app('themeApplied', { theme: state.themeName });
        break;
      case 'focus':
        takeFocus();
        break;
      case 'focusNow':
        focusNow(p.seq);
        break;
      case 'cancelFocus':
        cancelFocus();
        break;
      case 'reveal': {
        // Move the cursor to a 1-based line/column, show it and optionally focus.
        var to = { lineNumber: p.line || 1, column: p.column || 1 };
        ed.setPosition(to);
        if (p.nearTop) ed.revealPositionNearTop(to);
        else ed.revealPositionInCenterIfOutsideViewport(to);
        if (p.focus !== false) takeFocus();
        if (state.reportChange) state.reportChange();
        break;
      }
      case 'setPath': {
        // p: { path }. The shown file was renamed or moved: keep its text,
        // undo-free, and its view state under the new file URI. Compose and
        // ghost text leave the old model before flushing so unreviewed edits
        // are never saved or orphaned on the old model.
        if (!p.path) break;
        state.ghost.leaving();
        if (state.compose && state.compose.beforeSetPath) state.compose.beforeSetPath();
        // Edits still in the debounce go first, as the whole text: textSent
        // below starts a new sync epoch, and Go can ask only the shown text
        // again.
        state.flushReports(true);
        clearRunMark(true);
        var view = ed.saveViewState();
        state.quiet = true;
        state.renaming = true;
        try {
          showModel(ed, p.path, ed.getModel().getValue());
          if (view) ed.restoreViewState(view);
        } finally {
          state.renaming = false;
          state.quiet = false;
        }
        state.textSent();
        if (state.compose) state.compose.shown();
        break;
      }
      case 'ghostAI':
        state.ghost.reply(p.id, p);
        break;
      case 'setOptions': {
        var opts = Object.assign({}, p || {});
        if ('fontFamily' in opts) opts.fontFamily = fontFamilyCSS(opts.fontFamily);
        if ('cursorStyle' in opts) state.baseCursorStyle = opts.cursorStyle || 'line';
        if ('cursorBlinking' in opts) state.baseCursorBlinking = opts.cursorBlinking || 'blink';
        // Not a Monaco option: alignment while typing reads it.
        if ('bquiAlignOnType' in opts) {
          state.alignOnType = opts.bquiAlignOnType !== false;
          delete opts.bquiAlignOnType;
        }
        // Not a Monaco option: Save trims trailing whitespace when enabled.
        if ('bquiTrimTrailingWhitespace' in opts) {
          state.trimTrailingWhitespace = opts.bquiTrimTrailingWhitespace !== false;
          delete opts.bquiTrimTrailingWhitespace;
        }
        if (opts.bquiCompletion) {
          state.completionMatch = window.bquiMatch.modes(opts.bquiCompletion.match);
          state.ghost.configure(opts.bquiCompletion);
          delete opts.bquiCompletion;
        }
        var vimCfg = 'bquiVim' in opts ? opts.bquiVim : undefined;
        delete opts.bquiVim;
        // Keep Vim's Normal/Visual/Replace cursorStyle and cursorBlinking from being clobbered by setOptions.
        var vimHoldsCursor = state.vim && (
          vimCfg !== undefined
            ? (!!vimCfg.editor && (!state.vim.active() || !state.vim.inserting()))
            : (state.vim.active() && !state.vim.inserting())
        );
        if (vimHoldsCursor) {
          if ('cursorStyle' in opts) delete opts.cursorStyle;
          if ('cursorBlinking' in opts) delete opts.cursorBlinking;
        }
        if (Object.keys(opts).length) ed.updateOptions(opts);
        if (state.vim && vimCfg !== undefined) state.vim.configure(vimCfg);
        break;
      }
      case 'runMark':
        // p: { id, version, range: LSP range | null (whole text), highlight }
        startRunMark(ed, p);
        break;
      case 'runMarkEnd':
        // p: { id, outcome: ok | failed | cancelled, error?: { line, column,
        //      endLine, endColumn, message } (1-based, Monaco columns) }
        endRunMark(ed, p);
        break;
      case 'edit':
        // p: { cmd: undo | redo } from the Edit menu. AppKit's undo: goes
        // to WebKit's own undo manager, not Monaco's history, so the menu
        // asks here: an input of an editor widget (find, rename) undoes
        // through execCommand, anything else is Monaco's text. The model is
        // asked directly, as Monaco's undo command does: the command falls
        // back to the browser's undo when the page has no focus.
        var focused = document.activeElement;
        if (focused && focused.closest && focused.closest(EDITOR_WIDGET_INPUTS)) {
          document.execCommand(p.cmd);
        } else if (!locked()) {
          if (p.cmd === 'redo') ed.getModel().redo(); else ed.getModel().undo();
        }
        break;
      case 'runMarkClear':
        clearRunMark(false);
        break;
      case 'statementTint':
        // p: { line, endLine } (1-based): the job tree's picked statement.
        tintStatement(ed, p);
        break;
      case 'statementTintClear':
        clearStatementTint();
        break;
      case 'runMarkProbe':
        window.bqui.runMarkProbe();
        break;
      case 'focusRuleProbe':
        window.bqui.focusRuleProbe();
        break;
      case 'syncProbe':
        window.bqui.syncProbe(p || {});
        break;
      case 'undoProbe':
        window.bqui.undoProbe();
        break;
      case 'keyProbe':
        // Also where the focus is: Monaco's text input, the page and the
        // find widget.
        var act = document.activeElement;
        app('keyProbe', {
          cmdZ: state.cmdZ || 0, textFocus: ed.hasTextFocus(), pageFocus: document.hasFocus(),
          findFocus: !!(act && act.closest && act.closest('.find-widget')),
        });
        break;
      case 'dropProbe':
        window.bqui.dropProbe(p);
        break;
      case 'stats':
        // The snapshot is taken before this reply is counted.
        app('stats', { id: p.id, stats: JSON.parse(JSON.stringify(stats)) });
        break;
      case 'profile':
        setProfiling(!!(p && p.on));
        break;
      case 'probeOptions':
        window.bqui.optionsProbe();
        break;
      case 'setFontSize':
        // p: { fontSize } — the zoomed size (View ▸ Zoom In, ⌘-scroll).
        if (p.fontSize > 0) ed.updateOptions({ fontSize: p.fontSize });
        break;
      case 'snippets':
        state.snippets = (p && p.snippets) || [];
        break;
      case 'keybindings':
        // p: { rules: [{ code: KeyCode name, mods: [cmd|ctrl|alt|shift],
        //      command, when? }] } from keybindings.json; each message
        //      replaces the previous rules. User input: a rule Monaco
        //      rejects must not drop the rest of this batch.
        try {
          setKeybindings((p && p.rules) || []);
        } catch (err) {
          console.warn('keybindings: ' + err);
        }
        break;
      case 'catalogSearchDone':
        catalogSearchDone(p && p.uri);
        break;
      case 'completionProbe':
        window.bqui.completionProbe(p.text);
        break;
      case 'tableCompletionProbe':
        window.bqui.tableCompletionProbe(p.prefix, p.steps || []);
        break;
      case 'insertText': {
        // Its own undo step, not merged with the typing around it.
        if (locked()) { state.refuseLocked('insert'); break; }
        var sel = ed.getSelection();
        ed.pushUndoStop();
        ed.executeEdits('bqui', [{ range: sel, text: p.text, forceMoveMarkers: true }]);
        ed.pushUndoStop();
        takeFocus();
        break;
      }
      case 'insertReference':
        // p: { id, table } (Telescope's ⌘I; referenceEdit).
        if (locked()) state.refuseLocked('insert');
        else if (p.id) {
          insertReference(ed, p.id, !!p.table);
          takeFocus();
        }
        break;
      case 'referenceProbe':
        window.bqui.referenceProbe(p.cases || []);
        break;
      case 'appendText': {
        // Append a statement after the current text (or replace an empty
        // buffer), select it and reveal it. Undoable as one edit. The
        // model's own edits bypass readOnly, so a locked file refuses here.
        if (locked()) { state.refuseLocked('append'); break; }
        var model = ed.getModel();
        var text = p.text || '';
        var current = model.getValue();
        if (current.trim() === '') {
          model.pushEditOperations([], [{ range: model.getFullModelRange(), text: text }], function () { return null; });
          ed.setSelection(model.getFullModelRange());
        } else {
          var last = model.getLineCount();
          var end = new monaco.Range(last, model.getLineMaxColumn(last), last, model.getLineMaxColumn(last));
          var sep = current.endsWith('\n') ? '\n' : '\n\n';
          model.pushEditOperations([], [{ range: end, text: sep + text }], function () { return null; });
          var startLine = model.getLineCount() - text.split('\n').length + 1;
          ed.setSelection(new monaco.Range(startLine, 1, model.getLineCount(), model.getLineMaxColumn(model.getLineCount())));
        }
        ed.revealRangeInCenterIfOutsideViewport(ed.getSelection());
        takeFocus();
        break;
      }
      case 'applyEdits': {
        // p: { id, doc, candidates: [{ range, text, edits: [{ range, text }] }] }
        // (editor.ApplyEdits; LSP ranges). Applies, as one undo step, the
        // edits of the first candidate whose text the document holds at
        // its range; answered with editsApplied.
        var amodel = ed.getModel();
        var reply = { id: p.id, ok: false, candidate: -1 };
        var lspRange = function (r) {
          return new monaco.Range(r.start.line + 1, r.start.character + 1, r.end.line + 1, r.end.character + 1);
        };
        if (p.doc !== state.doc) {
          reply.reason = 'another query is open';
        } else if (locked()) {
          reply.reason = 'the editor is read-only';
        } else {
          var cands = p.candidates || [];
          for (var ci = 0; ci < cands.length; ci++) {
            if (amodel.getValueInRange(lspRange(cands[ci].range)) === cands[ci].text) break;
          }
          if (ci === cands.length) {
            reply.reason = 'it was edited after the run';
          } else {
            var ops = (cands[ci].edits || []).map(function (e) {
              return { range: lspRange(e.range), text: e.text, forceMoveMarkers: true };
            });
            ed.pushUndoStop();
            ed.executeEdits('bquiSort', ops);
            ed.pushUndoStop();
            reply.ok = true;
            reply.candidate = ci;
          }
        }
        app('editsApplied', reply);
        break;
      }
      case 'replaceText': {
        // p: { doc, text }. Replace the whole text (a snapshot restore) as
        // one undoable edit, reported and autosaved like typing.
        if (p.doc !== state.doc) break;
        if (locked()) { state.refuseLocked('restore'); break; }
        var rmodel = ed.getModel();
        ed.pushUndoStop();
        rmodel.pushEditOperations([], [{ range: rmodel.getFullModelRange(), text: p.text || '' }], function () { return null; });
        ed.pushUndoStop();
        ed.setPosition({ lineNumber: 1, column: 1 });
        ed.revealLine(1);
        takeFocus();
        break;
      }
      case 'runAction':
        window.bqui.action(p.id);
        break;
      case 'compose':
        // p: a compose message from Go (internal/compose.Message).
        if (state.compose) state.compose.recv(p);
        break;
      case 'composeTables':
        // p: { tables: [{ref, label}] }, from a table's menu (Compose in
        // Current Query… / Compose in New Query…). It follows the setText
        // of a query opened for it in the app queue.
        if (locked()) state.refuseLocked('compose');
        else if (state.compose) {
          takeFocus();
          state.compose.openTables(p.tables || []);
        }
        break;
      case 'composeProbe': {
        // p: { do?, text?, agent? }. Smoke checks drive the box, then read
        // it back.
        var c = state.compose;
        if (c) {
          if (p.do === 'open') c.open(p.agent);
          else if (p.do === 'send') c.typeAndSend(p.text || '');
          else if (p.do === 'type') c.typeText(p.text || '');
          else if (p.do === 'accept') c.accept();
          else if (p.do === 'discard') c.discard();
          else if (p.do === 'fix') c.fix();
          else if (p.do === 'refine') c.refine(p.text || '');
          else if (p.do === 'escape') c.escape(p.text === 'button');
          else if (p.do === 'stop') c.stop();
          else if (p.do === 'close') c.close();
          else if (p.do === 'runKey') window.bqui.requestRun(false);
          else if (p.do === 'model') c.selectModel(p.text || '');
          else if (p.do === 'scrollEnd') state.editor.setScrollTop(state.editor.getScrollHeight());
        }
        app('composeProbe', c ? c.probe() : { missing: true });
        break;
      }
      case 'runWhole': {
        // p: { doc }. Runs the whole document, as Run does without a
        // selection (a selection restored with the view state is
        // ignored). It comes through the app queue, so it runs after a
        // preceding setText; a request for another document is dropped.
        if (p.doc !== state.doc) break;
        if (state.compose && state.compose.runGuard(false)) break;
        var whole = runPayload(false);
        whole.selection = '';
        delete whole.selStart;
        delete whole.selEnd;
        app('run', whole);
        break;
      }
      case 'lineLayout':
        if (state.align) state.align.onReply(p);
        break;
      case 'alignProbe':
        if (state.align) state.align.probe(p);
        else app('alignProbe', { missing: true });
        break;
      case 'clipboardText': {
        var got = state.pendingClips[p.id];
        if (got) { delete state.pendingClips[p.id]; got(p.text || ''); }
        break;
      }
      case 'objectAt': {
        var done = state.pendingObjects[p.id];
        if (!done) break;
        delete state.pendingObjects[p.id];
        if (!p.ref) { done(null); break; }
        done([{
          uri: monaco.Uri.from({ scheme: OBJECT_SCHEME, path: '/' + p.ref }),
          range: new monaco.Range(p.line + 1, p.start + 1, p.line + 1, p.end + 1),
        }]);
        break;
      }
      default:
        console.warn('bqui: unknown app message', method);
    }
  }

  window.bqui = {
    recv: function (batch) {
      var t0 = performance.now();
      stats.recvCalls++;
      stats.recvEnvelopes += batch.length;
      for (var i = 0; i < batch.length; i++) {
        var e = batch[i];
        var te = performance.now();
        if (e.t === 'lsp') {
          if (typeof e.m.id === 'string' && e.m.id.startsWith('ghost:')) {
            state.ghost.reply(e.m.id, e.m.result);
            continue;
          }
          if (e.m && e.m.id != null && lspCompletion.sent[e.m.id]) noteCompletionReply(e.m);
          if (e.m && e.m.method === 'textDocument/publishDiagnostics') {
            if (state.invalidateCompletion) state.invalidateCompletion();
            if (lagTimer) {
              var spent = diagReceived(e.m);
              te += spent;
              t0 += spent;
            }
          }
          for (var j = 0; j < lspListeners.length; j++) lspListeners[j]({ data: e.m });
        } else if (e.t === 'app') {
          handleApp(e.m, e.p);
        }
        bump(stats.recvByKey, envKey(e.t, e.m), performance.now() - te, 'ms');
      }
      var d = performance.now() - t0;
      stats.recvMs += d;
      if (d > stats.recvMaxMs) stats.recvMaxMs = d;
    },
    // Run (⌘↩ from the app's keymap) asks Compose first: ⌘↩ in its box
    // accepts or sends, and an unreviewed change is never run.
    requestRun: function (atCursor) {
      if (!state.editor || (state.compose && state.compose.runGuard(true))) return;
      app('run', runPayload(atCursor));
    },
    format: function () {
      if (!state.editor) return;
      if (locked()) { state.refuseLocked('format'); return; }
      state.editor.getAction('editor.action.formatDocument').run();
    },
    fixAll: function () {
      if (!state.editor) return;
      if (locked()) { state.refuseLocked('fix'); return; }
      state.editor.getAction('bqui.fixAll').run();
    },
    vimState: function () {
      return state.vim ? { active: state.vim.active(), inserting: state.vim.inserting(), mode: state.vim.mode() } : null;
    },
    cancelFocus: cancelFocus,
    action: function (id) {
      var ed = state.editor;
      if (!ed) return;
      // Show Hover focuses the hover widget on a second press; skipping
      // takeFocus when Monaco already has focus stops focusNow from pulling
      // focus back to the editor textarea.
      if (id !== 'editor.action.showHover' || (!ed.hasTextFocus() && !ed.hasWidgetFocus())) takeFocus();
      var a = ed.getAction(id);
      // Some contributed actions (e.g. revealDefinition) are not returned by
      // getAction; trigger dispatches them through the command service.
      if (a) a.run(); else ed.trigger('bqui', id, {});
    },
    // runMarkProbe reports the run mark's lines, the classes it shows and
    // the run error markers (smoke checks).
    runMarkProbe: function () {
      var ed = state.editor, model = ed.getModel(), m = state.runMark;
      var out = { region: null, classes: [], markers: [] };
      if (m) {
        var r = m.coll.getRange(0);
        if (r) out.region = [r.startLineNumber, r.endLineNumber];
        model.getDecorationsInRange(model.getFullModelRange()).forEach(function (d) {
          if (d.options.description !== 'bqui-run') return;
          [d.options.className, d.options.linesDecorationsClassName].forEach(function (c) {
            if (c) out.classes = out.classes.concat(String(c).split(' '));
          });
        });
      }
      out.markers = monaco.editor.getModelMarkers({ owner: RUN_MARKER_OWNER, resource: model.uri }).map(function (k) {
        return { line: k.startLineNumber, col: k.startColumn, endLine: k.endLineNumber, endCol: k.endColumn, msg: k.message };
      });
      app('runMarkProbe', out);
    },
    // focusRuleProbe runs the page-focus rule (the window focus event)
    // with nothing focused in the page: once with text selected outside
    // the editor, which must keep the selection and leave Monaco
    // unfocused, and once with no selection, the control, where Monaco
    // must take the focus once Go confirms the first responder, within a
    // second (smoke checks).
    focusRuleProbe: function () {
      var ed = state.editor, sel = window.getSelection();
      var div = document.createElement('div');
      div.textContent = 'selected outside the editor';
      document.body.appendChild(div);
      function blurAll() { if (document.activeElement && document.activeElement.blur) document.activeElement.blur(); }
      blurAll();
      var range = document.createRange();
      range.selectNodeContents(div);
      sel.removeAllRanges();
      sel.addRange(range);
      window.dispatchEvent(new Event('focus'));
      var out = { kept: !sel.isCollapsed && !ed.hasTextFocus() };
      sel.removeAllRanges();
      blurAll();
      window.dispatchEvent(new Event('focus'));
      div.remove();
      var t0 = performance.now();
      (function answer() {
        if (!ed.hasTextFocus() && performance.now() - t0 < 1000) {
          setTimeout(answer, 10);
          return;
        }
        out.control = ed.hasTextFocus();
        app('focusRuleProbe', out);
      })();
    },
    // syncProbe makes one kind of edit, p.do, and reports the text and
    // version that result (smoke checks: Go's copy of the text must
    // match once the change report arrived): type p.text as typing does,
    // insert p.text at the start of lines 1-3 in one edit (several
    // cursors), paste p.text over the selection, format, undo, redo,
    // switch to CRLF line ends, or only read.
    syncProbe: function (p) {
      var ed = state.editor, model = ed.getModel();
      function reply() {
        app('syncProbe', { text: model.getValue(), version: model.getVersionId() });
      }
      function edit(ops) {
        ed.pushUndoStop();
        ed.executeEdits('syncProbe', ops);
        ed.pushUndoStop();
      }
      switch (p.do) {
        case 'type': ed.trigger('keyboard', 'type', { text: p.text || '' }); break;
        case 'multi':
          edit([1, 2, 3].map(function (l) { return { range: new monaco.Range(l, 1, l, 1), text: p.text || '' }; }));
          break;
        case 'paste': edit([{ range: ed.getSelection(), text: p.text || '' }]); break;
        case 'undo': model.undo(); break;
        case 'redo': model.redo(); break;
        case 'crlf': model.pushEOL(monaco.editor.EndOfLineSequence.CRLF); break;
        case 'format':
          ed.getAction('editor.action.formatDocument').run().then(reply, reply);
          return;
      }
      reply();
    },
    // undoProbe makes three undoable edits at the end of the text, lets the
    // app's traffic run (change report, autosave, bqpls, cost, gutter) and
    // undoes twice, reporting the text at each step (smoke checks).
    undoProbe: function () {
      var ed = state.editor, model = ed.getModel();
      var out = { before: model.getValue() };
      ed.focus();
      ['A', 'B', 'C'].forEach(function (t) {
        var last = model.getLineCount(), col = model.getLineMaxColumn(last);
        ed.pushUndoStop();
        ed.executeEdits('undoProbe', [{ range: new monaco.Range(last, col, last, col), text: t }]);
        ed.pushUndoStop();
      });
      out.edited = model.getValue();
      setTimeout(function () {
        ed.trigger('undoProbe', 'undo', null);
        out.undo1 = model.getValue();
        ed.trigger('undoProbe', 'undo', null);
        out.undo2 = model.getValue();
        app('undoProbe', out);
      }, 800);
    },
    // dropProbe drops each of p.drops on a fixed query, after "FROM ", as
    // a native drag arrives in the page (drag events whose DataTransfer
    // holds the drop's text as text/plain, or no data when it has none),
    // with the drop limit lowered to p.max, and reports per drop the text
    // that results and whether the page took the drop (tests).
    dropProbe: function (p) {
      var ed = state.editor, model = ed.getModel();
      state.maxDropChars = p.max || 0;
      var out = [];
      (p.drops || []).forEach(function (text) {
        model.setValue('SELECT *\nFROM \nLIMIT 1');
        ed.revealLine(2);
        var vis = ed.getScrolledVisiblePosition({ lineNumber: 2, column: 6 });
        var box = ed.getDomNode().getBoundingClientRect();
        var x = box.left + vis.left + 1, y = box.top + vis.top + vis.height / 2;
        var target = document.elementFromPoint(x, y);
        var r = { target: target ? String(target.className) : '' };
        try {
          var dt = new DataTransfer();
          if (text) dt.setData('text/plain', text);
          ['dragenter', 'dragover', 'drop'].forEach(function (type) {
            r.taken = !target.dispatchEvent(new DragEvent(type, { bubbles: true, cancelable: true, clientX: x, clientY: y, dataTransfer: dt }));
          });
        } catch (err) {
          r.error = String(err);
        }
        r.text = model.getValue();
        out.push(r);
      });
      state.maxDropChars = 0;
      app('dropProbe', { drops: out });
    },
    // referenceProbe runs Telescope's Insert Reference on each case (text,
    // a selection from line:column to endLine:endColumn, 1-based, and the
    // object's id and table flag) and reports the text and cursor that
    // result (tests). It leaves the last case's text in the editor.
    referenceProbe: function (cases) {
      var ed = state.editor, model = ed.getModel();
      var out = cases.map(function (c) {
        model.setValue(c.text);
        ed.setSelection(new monaco.Range(c.line, c.column, c.endLine || c.line, c.endColumn || c.column));
        insertReference(ed, c.id, !!c.table);
        var pos = ed.getPosition();
        return { text: model.getValue(), line: pos.lineNumber, column: pos.column };
      });
      app('referenceProbe', { cases: out });
    },
    // selfTest is used by the smoke harness: it exercises completion, markers
    // and semantic tokens end to end and reports what Monaco actually shows.
    // optionsProbe reports the live editor options that the user file's [ui.editor]
    // sets, and the model's URI (smoke checks).
    optionsProbe: function () {
      var ed = state.editor, O = monaco.editor.EditorOption;
      var model = ed.getModel();
      app('optionsProbe', {
        minimap: ed.getOption(O.minimap).enabled,
        rulers: ed.getOption(O.rulers).map(function (r) { return r.column; }),
        wordWrap: ed.getOption(O.wordWrap),
        tabSize: model.getOptions().tabSize,
        fontSize: ed.getOption(O.fontSize),
        fontFamily: ed.getOption(O.fontFamily),
        // The family list the text is drawn with, as the page styled it.
        textFontFamily: getComputedStyle(ed.getDomNode().querySelector('.view-lines')).fontFamily,
        suggestDelay: ed.getOption(O.quickSuggestionsDelay),
        suggestInCode: ed.getOption(O.quickSuggestions).other,
        hover: ed.getOption(O.hover).enabled,
        trimTrailingWhitespace: state.trimTrailingWhitespace,
        uri: model.uri.toString(true),
        // Monaco's own focus state, which its word highlighter acts on.
        textFocus: ed.hasTextFocus(),
      });
    },
    // menuProbe opens the editor context menu and reports how its menu
    // element is styled (smoke checks); closeMenu dismisses it.
    menuProbe: function () {
      var ed = state.editor;
      ed.focus();
      ed.trigger('bqui', 'editor.action.showContextMenu', {});
      setTimeout(function () {
        var menu = document.querySelector('.monaco-menu');
        var shadow = false;
        if (!menu) {
          document.querySelectorAll('*').forEach(function (n) {
            if (!menu && n.shadowRoot) {
              menu = n.shadowRoot.querySelector('.monaco-menu');
              shadow = !!menu;
            }
          });
        }
        var info = { found: !!menu, shadow: shadow };
        if (menu) {
          var cs = getComputedStyle(menu);
          var host = menu.getRootNode().host;
          // The painted background is on the menu or one of its containers.
          info.background = '';
          for (var el = menu; el && !info.background; el = el.parentElement) {
            var bg = getComputedStyle(el).backgroundColor;
            if (bg && bg !== 'transparent' && bg !== 'rgba(0, 0, 0, 0)') info.background = bg;
          }
          info.color = cs.color;
          info.menuVar = cs.getPropertyValue('--vscode-menu-background').trim();
          info.hostClass = host ? String(host.className) : '';
          info.inEditor = !!(host || menu).closest && !!(host || menu).closest('.monaco-editor');
          info.items = menu.querySelectorAll('.action-item').length;
        }
        app('menuProbe', info);
      }, 400);
    },
    closeMenu: function () {
      // A press outside the menu dismisses Monaco's context view.
      ['mousedown', 'mouseup'].forEach(function (type) {
        document.body.dispatchEvent(new MouseEvent(type, { bubbles: true }));
      });
      state.editor.focus();
    },
    // completionProbe types text on an empty document, accepts the first
    // suggestion and reports the labels offered and the resulting text,
    // then restores the document (smoke checks).
    completionProbe: function (text) {
      var ed = state.editor;
      var model = ed.getModel();
      var saved = model.getValue(), pos = ed.getPosition();
      ed.focus();
      model.setValue(text);
      ed.setPosition({ lineNumber: 1, column: text.length + 1 });
      setTimeout(function () {
        ed.trigger('completionProbe', 'editor.action.triggerSuggest', {});
        setTimeout(function () {
          var rows = document.querySelectorAll('.suggest-widget .monaco-list-row');
          var labels = Array.prototype.slice.call(rows, 0, 5).map(function (r) {
            return (r.getAttribute('aria-label') || r.textContent || '').trim();
          });
          ed.trigger('completionProbe', 'acceptSelectedSuggestion', {});
          setTimeout(function () {
            var value = model.getValue();
            model.setValue(saved);
            if (pos) ed.setPosition(pos);
            app('completionProbe', { labels: labels, value: value });
          }, 300);
        }, 2000);
      }, 500);
    },
    // tableCompletionProbe sets prefix, then types each step key by key as
    // the user does (so the space trigger and quick suggestions run), and
    // reports the suggestion labels shown after each step; the document is
    // restored afterwards (smoke checks).
    tableCompletionProbe: function (prefix, steps) {
      var ed = state.editor;
      var model = ed.getModel();
      var saved = model.getValue(), pos = ed.getPosition();
      var out = [];
      ed.focus();
      model.setValue(prefix);
      ed.setPosition({ lineNumber: 1, column: prefix.length + 1 });
      function shown() {
        var rows = document.querySelectorAll('.suggest-widget.visible .monaco-list-row');
        return Array.prototype.slice.call(rows, 0, 12).map(function (r) {
          return (r.getAttribute('aria-label') || r.textContent || '').trim();
        });
      }
      var i = 0;
      (function next() {
        if (i >= steps.length) {
          ed.trigger('tableCompletionProbe', 'hideSuggestWidget', {});
          model.setValue(saved);
          if (pos) ed.setPosition(pos);
          app('tableCompletionProbe', { steps: out });
          return;
        }
        var text = steps[i++];
        for (var k = 0; k < text.length; k++) ed.trigger('keyboard', 'type', { text: text.charAt(k) });
        setTimeout(function () { out.push({ typed: text, labels: shown() }); next(); }, 2000);
      })();
    },
    // lspProbe drives three bqpls features through Monaco's own LSP client
    // and reports what they did (smoke checks): accepting a completion
    // after a typed prefix, the quick fixes offered for a lint finding, and
    // Fix All (source.fixAll). The editor text and cursor are restored.
    lspProbe: function (fixSQL, fixCode) {
      var ed = state.editor;
      var model = ed.getModel();
      var saved = model.getValue(), pos = ed.getPosition();
      var out = { completion: {}, quickFix: {}, fixAll: {} };
      function later(ms, fn) { setTimeout(fn, ms); }
      function markerCodes() {
        return monaco.editor.getModelMarkers({ resource: model.uri }).map(function (m) {
          return typeof m.code === 'object' && m.code ? String(m.code.value) : String(m.code || '');
        });
      }
      // waitMarker polls until a marker with the code appears, up to 8 s.
      function waitMarker(code, fn) {
        var t0 = Date.now();
        (function poll() {
          if (markerCodes().indexOf(code) >= 0 || Date.now() - t0 > 8000) return fn();
          later(100, poll);
        })();
      }
      function listLabels(sel) {
        var rows = document.querySelectorAll(sel);
        return Array.prototype.slice.call(rows, 0, 10).map(function (r) {
          return (r.getAttribute('aria-label') || r.textContent || '').trim();
        });
      }
      function finish() {
        model.setValue(saved);
        if (pos) ed.setPosition(pos);
        app('lspProbe', out);
      }
      ed.focus();
      model.setValue('SEL');
      ed.setPosition({ lineNumber: 1, column: 4 });
      later(800, function () {
        ed.trigger('lspProbe', 'editor.action.triggerSuggest', {});
        later(2000, function () {
          out.completion.labels = listLabels('.suggest-widget .monaco-list-row').slice(0, 3);
          ed.trigger('lspProbe', 'acceptSelectedSuggestion', {});
          later(300, function () {
            out.completion.line = model.getLineContent(1);
            model.setValue(fixSQL);
            ed.setPosition({ lineNumber: 1, column: 1 });
            waitMarker(fixCode, function () {
              out.quickFix.markers = markerCodes();
              var m = monaco.editor.getModelMarkers({ resource: model.uri }).filter(function (k) {
                var c = typeof k.code === 'object' && k.code ? String(k.code.value) : String(k.code || '');
                return c === fixCode;
              })[0];
              if (m) ed.setPosition({ lineNumber: m.startLineNumber, column: m.startColumn });
              ed.trigger('lspProbe', 'editor.action.quickFix', {});
              later(1500, function () {
                out.quickFix.items = listLabels('.action-widget .monaco-list-row');
                ed.trigger('lspProbe', 'hideCodeActionWidget', {});
                document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', keyCode: 27, bubbles: true }));
                out.fixAll.before = model.getValue();
                var builtin = ed.getAction('editor.action.fixAll');
                out.fixAll.builtinSupported = !!(builtin && builtin.isSupported());
                window.bqui.fixAll();
                later(2500, function () {
                  out.fixAll.after = model.getValue();
                  finish();
                });
              });
            });
          });
        });
      });
    },
    selfTest: function (sql, line, column) {
      var ed = state.editor;
      var model = ed.getModel();
      model.setValue(sql);
      ed.setPosition({ lineNumber: line, column: column });
      ed.focus();
      setTimeout(function () {
        ed.trigger('selftest', 'editor.action.triggerSuggest', {});
        setTimeout(function () {
          var rows = document.querySelectorAll('.suggest-widget .monaco-list-row');
          var labels = Array.prototype.slice.call(rows, 0, 5).map(function (r) { return r.getAttribute('aria-label') || r.textContent; });
          var markers = monaco.editor.getModelMarkers({ resource: model.uri });
          var semantic = document.querySelectorAll('.view-lines span[class*="mtk"]').length;
          var lines = document.querySelector('.view-lines');
          var style = lines ? getComputedStyle(lines) : null;
          app('selftest', {
            suggestions: rows.length,
            labels: labels,
            markers: markers.length,
            firstMarker: markers.length ? markers[0].message : '',
            spans: semantic,
            fontLoaded: document.fonts.check('400 13px "bqui mono"'),
            fontFamily: style ? style.fontFamily : '',
            fontFeatures: style ? style.fontFeatureSettings : '',
          });
          ed.trigger('selftest', 'hideSuggestWidget', {});
        }, 2500);
      }, 1500);
    },
  };

  function defineThemes() {
    // Rules for bqls semantic tokens (see bqlang lsp/PROTOCOL.md §4); keys are
    // "type" or "type.modifier". Built-in Monarch "sql" tokens remain the
    // fallback before semantic tokens arrive.
    monaco.editor.defineTheme('bqui-light', {
      base: 'vs', inherit: true,
      rules: [
        { token: 'keyword', foreground: '0000ff' },
        { token: 'namespace', foreground: '267f99' },
        { token: 'class', foreground: '267f99' },
        { token: 'type', foreground: '267f99' },
        { token: 'function', foreground: '795e26' },
        { token: 'function.defaultLibrary', foreground: '795e26' },
        { token: 'variable', foreground: '001080' },
        { token: 'property', foreground: '001080' },
        { token: 'parameter', foreground: '001080', fontStyle: 'italic' },
        { token: 'property.partitioned', foreground: '001080', fontStyle: 'underline' },
        { token: 'property.clustered', foreground: '001080', fontStyle: 'italic' },
        { token: 'property.pseudo', foreground: 'af00db' },
        { token: 'variable.pseudo', foreground: 'af00db' },
        { token: 'string', foreground: 'a31515' },
        { token: 'number', foreground: '098658' },
        { token: 'comment', foreground: '008000', fontStyle: 'italic' },
        { token: 'macro', foreground: 'af00db' },
        { token: 'enumMember', foreground: '0070c1' },
      ],
      colors: {},
    });
    monaco.editor.defineTheme('bqui-dark', {
      base: 'vs-dark', inherit: true,
      rules: [
        { token: 'keyword', foreground: '569cd6' },
        { token: 'namespace', foreground: '4ec9b0' },
        { token: 'class', foreground: '4ec9b0' },
        { token: 'type', foreground: '4ec9b0' },
        { token: 'function', foreground: 'dcdcaa' },
        { token: 'function.defaultLibrary', foreground: 'dcdcaa' },
        { token: 'variable', foreground: '9cdcfe' },
        { token: 'property', foreground: '9cdcfe' },
        { token: 'parameter', foreground: '9cdcfe', fontStyle: 'italic' },
        { token: 'property.partitioned', foreground: '9cdcfe', fontStyle: 'underline' },
        { token: 'property.clustered', foreground: '9cdcfe', fontStyle: 'italic' },
        { token: 'property.pseudo', foreground: 'c586c0' },
        { token: 'variable.pseudo', foreground: 'c586c0' },
        { token: 'string', foreground: 'ce9178' },
        { token: 'number', foreground: 'b5cea8' },
        { token: 'comment', foreground: '6a9955', fontStyle: 'italic' },
        { token: 'macro', foreground: 'c586c0' },
        { token: 'enumMember', foreground: '4fc1ff' },
      ],
      colors: { 'editor.background': '#1e1e1e' },
    });
  }

  function bootError(msg) {
    var el = document.getElementById('boot-error');
    el.style.display = 'block';
    el.textContent = 'Editor failed to load: ' + msg;
    app('bootError', { message: msg });
  }

  if (typeof require === 'undefined') {
    bootError('Monaco loader missing (run go generate ./internal/editor)');
    return;
  }

  // English is built into Monaco; fetchassets leaves out the translations
  // (vs/nls/lang), which the loader requests only for another language.
  require.config({ paths: { vs: 'monaco/vs' }, 'vs/nls': { availableLanguages: { '*': 'en' } } });
  require(['vs/editor/editor.main'], function () {
    loadFonts().then(function () { start(); });
  }, function (err) {
    bootError(fmt(err));
  });

  // Monaco's context-menu Paste reads navigator.clipboard, which WebKit
  // guards with its own "Paste" button, and WKWebView blocks writeText on our
  // custom scheme. Route both reads and writes through Go's NSPasteboard.
  function nativeClipboard() {
    if (!navigator.clipboard) return;
    try {
      Object.defineProperty(navigator.clipboard, 'readText', {
        configurable: true,
        value: function () {
          return new Promise(function (resolve) {
            var id = state.nextClip++;
            state.pendingClips[id] = resolve;
            app('readClipboard', { id: id });
            setTimeout(function () {
              if (state.pendingClips[id]) { delete state.pendingClips[id]; resolve(''); }
            }, CLIPBOARD_TIMEOUT_MS);
          });
        },
      });
      Object.defineProperty(navigator.clipboard, 'writeText', {
        configurable: true,
        value: function (text) {
          app('writeClipboard', { text: text == null ? '' : String(text) });
          return Promise.resolve();
        },
      });
    } catch (e) {
      console.warn('bqui: cannot route clipboard', fmt(e));
    }
  }

  // markGutter puts a dot in the glyph margin of each line with an error or
  // warning marker (bqls diagnostics), in addition to Monaco's squiggles.
  function markGutter(ed) {
    var gutter = ed.createDecorationsCollection();
    var S = monaco.MarkerSeverity;
    function update() {
      var t0 = performance.now();
      var model = ed.getModel();
      if (!model) return;
      var lines = {}, syntax = 0, lint = 0;
      monaco.editor.getModelMarkers({ resource: model.uri }).forEach(function (m) {
        var code = m.code && typeof m.code === 'object' ? m.code.value : m.code;
        // Any marker but a syntax error may have a fix (Fix All's state).
        if (code !== 'syntax') lint++;
        if (m.severity < S.Warning) return;
        if (m.severity >= S.Error && code === 'syntax') syntax++;
        var prev = lines[m.startLineNumber];
        if (!prev || m.severity > prev.severity) {
          lines[m.startLineNumber] = { severity: m.severity, messages: [m.message] };
        } else if (m.severity === prev.severity) {
          prev.messages.push(m.message);
        }
      });
      var decorations = [], errors = 0, warnings = 0;
      Object.keys(lines).forEach(function (ln) {
        var l = lines[ln], error = l.severity >= S.Error;
        if (error) errors++; else warnings++;
        decorations.push({
          range: new monaco.Range(+ln, 1, +ln, 1),
          options: {
            glyphMarginClassName: error ? 'bqui-glyph-error' : 'bqui-glyph-warning',
            glyphMarginHoverMessage: l.messages.map(function (msg) { return { value: msg }; }),
            stickiness: monaco.editor.TrackedRangeStickiness.NeverGrowsWhenTypingAtEdges,
          },
        });
      });
      gutter.set(decorations);
      stats.gutterUpdates++;
      stats.decorations += decorations.length;
      stats.gutterMs += performance.now() - t0;
      app('gutter', { uri: modelURI(model), errorLines: errors, warningLines: warnings, syntaxErrors: syntax, lintMarkers: lint });
    }
    monaco.editor.onDidChangeMarkers(function (uris) {
      var model = ed.getModel();
      if (!model) return;
      for (var i = 0; i < uris.length; i++) {
        if (uris[i].toString() === model.uri.toString()) { update(); return; }
      }
    });
    ed.onDidChangeModel(update);
  }

  function start() {
    defineThemes();
    monaco.editor.onDidChangeMarkers(diagMarkersChanged);

    var dark = window.matchMedia('(prefers-color-scheme: dark)');
    var model = monaco.editor.createModel('', 'sql', monaco.Uri.parse(DEFAULT_URI));
    var ed = monaco.editor.create(document.getElementById('editor'), {
      model: model,
      theme: dark.matches ? 'bqui-dark' : 'bqui-light',
      automaticLayout: true,
      fontFamily: FONT_FAMILY,
      fontSize: 13,
      fontLigatures: true, // Fira Code ligatures live in "calt"; Monaco enables liga + calt
      tabSize: 2,
      insertSpaces: true,
      minimap: { enabled: true },
      'semanticHighlighting.enabled': true,
      bracketPairColorization: { enabled: true },
      scrollBeyondLastLine: false,
      fixedOverflowWidgets: true,
      padding: { top: 8 },
      renderLineHighlight: 'all',
      // Scrollers in the manner of macOS overlay ones: a thin rounded
      // slider (index.html rounds it) instead of Monaco's 14 px square
      // bar, and no shadow under the top edge once scrolled.
      scrollbar: {
        useShadows: false,
        verticalScrollbarSize: 11,
        horizontalScrollbarSize: 11,
        verticalSliderSize: 7,
        horizontalSliderSize: 7,
      },
      glyphMargin: true,
      // Monaco's default ("offWhenInlineCompletions") makes each automatic
      // list wait on the ghost-text provider and drops it when typing moved
      // on; the list comes first, ghost text fills in when there is none.
      quickSuggestions: { other: 'on', comments: 'off', strings: 'off' },
      // Drops are handled below (installDrop): Monaco's inserts its text
      // as a snippet, which the standalone editor leaves as a literal "$0".
      dropIntoEditor: { enabled: false },
    });
    state.editor = ed;
    installDrop(ed, document.getElementById('editor'));

    // ⌘-scroll zooms the editor's text: Go owns the zoom level, so the
    // distance goes there instead of to Monaco (its mouseWheelZoom stays
    // off). WebKit reports trackpad pixels, and a mouse wheel line as
    // WHEEL_LINE_PIXELS (Go's app.ZoomLinePoints); positive zooms in.
    document.getElementById('editor').addEventListener('wheel', function (e) {
      if (!e.metaKey) return;
      e.preventDefault();
      e.stopPropagation();
      var unit = e.deltaMode === 1 ? WHEEL_LINE_PIXELS : e.deltaMode === 2 ? WHEEL_PAGE_PIXELS : 1;
      var dy = -e.deltaY * unit;
      if (dy) app('zoomScroll', { dy: dy });
    }, { capture: true, passive: false });

    state.isDark = function () { return state.mode === 'dark' || (state.mode !== 'light' && dark.matches); };
    dark.addEventListener('change', function () { applyTheme(); });

    // A completion list bqls marks incomplete (a partial first answer: no
    // search for an empty prefix, prefix-only for one character, 50 hits at
    // most) must be asked again as the user types. The LSP client registers
    // its provider after initialize, so registration is wrapped for good; a
    // list is marked only when an LSP completion request went out for it.
    //
    // The wrapper also ranks every list by [ui.completion] match
    // (bqui-match.js). A ranked list is marked incomplete, since its
    // filterText is the word typed so far, so Monaco asks again on the next
    // key; while the user only extends that word, the provider's last
    // complete answer is ranked again instead of asking bqls anew.
    var registerCompletion = monaco.languages.registerCompletionItemProvider;
    var completionInvalidators = [];
    state.invalidateCompletion = function () {
      for (var i = 0; i < completionInvalidators.length; i++) completionInvalidators[i]();
    };
    ed.onDidChangeModel(state.invalidateCompletion);
    monaco.languages.registerCompletionItemProvider = function (selector, provider) {
      if (!provider || typeof provider.provideCompletionItems !== 'function') {
        return registerCompletion.apply(this, arguments);
      }
      var wrapped = Object.create(provider);
      var last = null; // the provider's last complete answer and where it was asked
      if (completionInvalidators.length < 16) {
        completionInvalidators.push(function () { last = null; });
      }
      ed.onDidChangeModelContent(function (e) {
        if (!last) return;
        var cur = ed.getModel();
        if (!cur || cur.uri.toString() !== last.uri || e.isFlush) { last = null; return; }
        for (var i = 0; i < e.changes.length; i++) {
          var c = e.changes[i], r = c.range;
          if (r.startLineNumber !== last.line || r.endLineNumber !== last.line ||
              r.startColumn < last.column || !/^[A-Za-z0-9_$]*$/.test(c.text)) {
            last = null;
            return;
          }
        }
      });
      wrapped.provideCompletionItems = function (m, position, context, token) {
        var reuse = reusableCompletion(last, m, position, context);
        if (reuse) return rankCompletion(m, position, reuse);
        last = null;
        var before = lspCompletion.lastSent;
        return Promise.resolve(provider.provideCompletionItems(m, position, context, token)).then(function (list) {
          var id = lspCompletion.lastSent;
          if (list && id !== before && lspCompletion.incomplete[id]) list.incomplete = true;
          delete lspCompletion.incomplete[id];
          if (!list || !Array.isArray(list.suggestions)) return list;
          if (!list.incomplete && !list.dispose) {
            var lineText = m.getLineContent(position.lineNumber);
            last = {
              uri: m.uri.toString(), line: position.lineNumber, column: position.column,
              head: lineText.slice(0, position.column - 1), tail: lineText.slice(position.column - 1),
              suggestions: list.suggestions,
            };
          }
          return rankCompletion(m, position, list);
        });
      };
      return registerCompletion.call(this, selector, wrapped);
    };

    // reusableCompletion returns last's suggestions, their ranges stretched
    // to the cursor, when Monaco is re-filtering an open incomplete list on
    // last's line at or past where it was asked, the line before and after
    // the typed word is unchanged, and only word characters were typed since
    // (null otherwise, including explicit Invoke triggers like Ctrl+Space).
    function reusableCompletion(last, m, position, context) {
      if (context && monaco.languages.CompletionTriggerKind &&
          context.triggerKind === monaco.languages.CompletionTriggerKind.Invoke) {
        return null;
      }
      if (!last || last.uri !== m.uri.toString() || last.line !== position.lineNumber || position.column < last.column) return null;
      var line = m.getLineContent(position.lineNumber);
      if (line.slice(0, last.column - 1) !== last.head || line.slice(position.column - 1) !== last.tail) return null;
      if (!/^[A-Za-z0-9_$]*$/.test(line.slice(last.column - 1, position.column - 1))) return null;
      var reach = function (r) {
        if (!r || r.endLineNumber !== position.lineNumber || r.endColumn >= position.column) return r;
        return new monaco.Range(r.startLineNumber, r.startColumn, r.endLineNumber, position.column);
      };
      return {
        suggestions: last.suggestions.map(function (s) {
          var c = Object.assign({}, s);
          c.range = s.range && s.range.insert ? { insert: reach(s.range.insert), replace: reach(s.range.replace) } : reach(s.range);
          return c;
        }),
      };
    }

    // rankCompletion filters and orders list for the word each suggestion's
    // range holds up to the cursor (bqui-match.js).
    function rankCompletion(m, position, list) {
      var line = m.getLineContent(position.lineNumber);
      var res = window.bquiMatch.rank(state.completionMatch, list.suggestions, function (s) {
        var r = s.range && s.range.insert ? s.range.insert : s.range;
        if (!r || r.startLineNumber !== position.lineNumber || r.startColumn > position.column) return null;
        return line.slice(r.startColumn - 1, position.column - 1);
      });
      var out = Object.assign({}, list, { suggestions: res.suggestions });
      if (res.ranked) out.incomplete = true;
      return out;
    }

    // Monaco's SuggestModel re-enters _onNewContext while the list is open
    // and a typed text starts a new word (" AND y"): its shouldAutoTrigger
    // tokenizes the line, the token event flushes the editor's pending
    // content event, and that event refilters again inside the first call.
    // The inner call retriggers, which drops the completion model the outer
    // call goes on to read, and Monaco logs "undefined is not an object
    // (evaluating 'this._completionModel.getItemsByProvider')". So a call
    // that arrives during another only marks the context stale; once the
    // outer call returns, the model refilters for the cursor as it is then,
    // as Monaco's own _refilterCompletionItems would. The names are the
    // vendored Monaco's (TestVendoredAssetsMatchPins); if they change, the
    // page says so on the console, which the smoke's editor-console checks.
    function guardSuggestRefilter(ed) {
      var ctl = ed.getContribution('editor.contrib.suggestController');
      var sm = ctl && ctl.model;
      if (!sm || typeof sm._onNewContext !== 'function') {
        console.error('bqui: Monaco suggest model not found; the refilter guard is off');
        return;
      }
      var onNewContext = sm._onNewContext, busy = false, stale = false;
      sm._onNewContext = function (ctx) {
        if (busy) {
          stale = true;
          return;
        }
        busy = true;
        try {
          onNewContext.call(this, ctx);
          // Each pass runs with the line tokenized, so a second is rare
          // and a third would mean a loop: stop there.
          for (var n = 0; stale && n < 3; n++) {
            stale = false;
            if (this._triggerState === undefined || !ed.hasModel()) break;
            var opts = Object.assign({}, this._triggerState, { refilter: true });
            onNewContext.call(this, new ctx.constructor(ed.getModel(), ed.getPosition(), opts));
          }
        } finally {
          busy = false;
          stale = false;
        }
      };
    }
    guardSuggestRefilter(ed);

    // Monaco neither opens the list for a word that reads as a number
    // (LineContext.shouldAutoTrigger) nor asks again for one while the list
    // is open, so FROM 3040 would show nothing or a stale list. A typed
    // digit that leaves such a word in a table path (after FROM, JOIN,
    // INTO, UPDATE or TABLE, as far as this line shows) asks anew, when
    // suggestions follow typing. Elsewhere a number stays a number:
    // LIMIT 10 must not offer LOG10 for Enter to accept.
    var TABLE_PATH_BEFORE = /\b(from|join|into|update|table)\s+`?[\w.:-]*$/i;
    ed.onDidChangeModelContent(function (e) {
      if (e.isFlush || e.isUndoing || e.isRedoing || e.changes.length !== 1) return;
      if (state.vim && !state.vim.inserting()) return;
      var ch = e.changes[0];
      if (ch.rangeLength !== 0 || !/^[0-9]$/.test(ch.text)) return;
      var qs = ed.getOption(monaco.editor.EditorOption.quickSuggestions);
      if (!qs || qs.other !== 'on') return;
      var m = ed.getModel(), pos = ed.getPosition();
      var w = m && pos ? m.getWordUntilPosition(pos) : null;
      if (!w || !w.word || isNaN(Number(w.word))) return;
      if (!TABLE_PATH_BEFORE.test(m.getLineContent(pos.lineNumber).slice(0, w.startColumn - 1))) return;
      // A trigger while the list is open keeps the list it has: close it,
      // then ask on the next turn.
      ed.trigger('bqui', 'hideSuggestWidget', {});
      setTimeout(function () { ed.trigger('bqui', 'editor.action.triggerSuggest', { auto: true }); }, 0);
    });

    // Monaco's own LSP client drives completion, hover, signature help,
    // diagnostics, semantic tokens, formatting, code lenses, symbols, ...
    new monaco.lsp.MonacoLspClient(monaco.lsp.createTransportToWorker(port));

    // Tables, views, routines and models: bqui resolves the reference and
    // reveals it in the explorer (bqls covers CTEs, aliases and variables).
    monaco.languages.registerDefinitionProvider('sql', {
      provideDefinition: function (m, position) {
        var id = state.nextObject++;
        return new Promise(function (resolve) {
          state.pendingObjects[id] = resolve;
          app('objectAt', { id: id, text: m.getValue(), line: position.lineNumber - 1, character: position.column - 1 });
          setTimeout(function () {
            if (state.pendingObjects[id]) { delete state.pendingObjects[id]; resolve(null); }
          }, OBJECT_LOOKUP_TIMEOUT_MS);
        });
      },
    });
    monaco.editor.registerEditorOpener({
      openCodeEditor: function (source, resource) {
        if (resource.scheme !== OBJECT_SCHEME) return false;
        app('openObject', { ref: resource.path.replace(/^\//, '') });
        return true;
      },
    });

    nativeClipboard();
    markGutter(ed);

    // Monaco's MultiCursorSelectionController hardcodes matchCase = true when
    // starting Cmd+D / Shift+Cmd+L from a collapsed cursor. Respect the Find
    // widget's matchCase setting (case-insensitive by default) so SQL keywords
    // and identifiers match regardless of case unless Match Case is turned on.
    (function () {
      if (typeof ed.getContribution !== 'function') return;
      var ctrl = ed.getContribution('editor.contrib.multiCursorController');
      if (!ctrl || typeof ctrl._beginSessionIfNeeded !== 'function') return;
      var origBegin = ctrl._beginSessionIfNeeded.bind(ctrl);
      ctrl._beginSessionIfNeeded = function (findController) {
        var hadSession = !!ctrl._session;
        var findState = findController && typeof findController.getState === 'function' ? findController.getState() : null;
        var wantMatchCase = !!(findState && findState.matchCase);
        origBegin(findController);
        if (!hadSession && ctrl._session && ctrl._session.isDisconnectedFromFindController) {
          ctrl._session.matchCase = wantMatchCase;
          if (findState && !wantMatchCase) {
            var prevUses = ctrl._session.usesFindOptions;
            ctrl._session.usesFindOptions = false;
            try {
              findState.change({ matchCaseOverride: 0 }, false);
            } finally {
              ctrl._session.usesFindOptions = prevUses;
            }
          }
        }
      };
    })();

    // Work around two Monaco ContentHoverController bugs:
    // 1. A MarkerHover can leave _contentHoverWidget visible while
    //    _currentResult is already null, causing hide() -> _setCurrentResult(null)
    //    to return early and leaving the hover permanently stuck on screen.
    // 2. ContentHoverWidget.show()/handleContentsChanged() calls
    //    getScrolledVisiblePosition() -> _flushAccumulatedAndRenderNow() ->
    //    renderText(), which can synchronously flush a pending horizontal
    //    scroll and fire _onEditorScrollChanged() -> hideContentHover()
    //    reentrantly in the middle of showing the hover.
    (function () {
      if (typeof ed.getContribution !== 'function') return;
      var hc = ed.getContribution('editor.contrib.contentHover');
      if (!hc) return;
      var renderingHover = 0;
      if (typeof hc._onEditorScrollChanged === 'function') {
        var origScroll = hc._onEditorScrollChanged.bind(hc);
        hc._onEditorScrollChanged = function (e) {
          if (renderingHover > 0) return;
          return origScroll(e);
        };
      }
      function patchContentWidget(cw) {
        if (!cw || cw._bquiHidePatched || typeof cw.hide !== 'function') return cw;
        cw._bquiHidePatched = true;
        var origCwHide = cw.hide.bind(cw);
        cw.hide = function () {
          origCwHide();
          if (cw._contentHoverWidget && cw._contentHoverWidget.isVisible) {
            cw._contentHoverWidget.hide();
          }
        };
        if (typeof cw._showHover === 'function') {
          var origShowHover = cw._showHover.bind(cw);
          cw._showHover = function (res) {
            renderingHover++;
            try {
              return origShowHover(res);
            } finally {
              renderingHover--;
            }
          };
        }
        var chw = cw._contentHoverWidget;
        if (chw && typeof chw.handleContentsChanged === 'function') {
          var origContents = chw.handleContentsChanged.bind(chw);
          chw.handleContentsChanged = function () {
            renderingHover++;
            try {
              return origContents();
            } finally {
              renderingHover--;
            }
          };
        }
        return cw;
      }
      if (hc._contentWidget) patchContentWidget(hc._contentWidget);
      if (typeof hc._getOrCreateContentWidget === 'function') {
        var origGet = hc._getOrCreateContentWidget.bind(hc);
        hc._getOrCreateContentWidget = function () {
          return patchContentWidget(origGet());
        };
      }
      if (typeof hc.hideContentHover === 'function') {
        var origHide = hc.hideContentHover.bind(hc);
        hc.hideContentHover = function () {
          if (hc._contentWidget) patchContentWidget(hc._contentWidget);
          origHide();
          var cw = hc._contentWidget;
          if (cw && cw._contentHoverWidget && cw._contentHoverWidget.isVisible) {
            cw._contentHoverWidget.hide();
          }
        };
      }
    })();

    // Escape closes the completion list for good: a live catalog search
    // that finishes later does not open it again (catalogSearchDone).
    ed.onKeyDown(function (e) {
      if (e.keyCode === monaco.KeyCode.Escape) lspCompletion.dismissed = lspCompletion.lastSent;
    });

    // Compose: the inline AI edit box (bqui-compose.js). Query ▸ Compose…
    // and its key run this action through the app's keymap.
    if (window.bquiCompose) {
      state.compose = window.bquiCompose({ editor: ed, monaco: monaco, app: app, state: state, takeFocus: takeFocus });
      ed.addAction({
        id: 'bqui.compose',
        label: 'Compose…',
        contextMenuGroupId: '1_modification',
        contextMenuOrder: 1,
        precondition: '!editorReadonly',
        run: function () { state.compose.open(); },
      });
    }

    state.ghost = window.bquiGhost(ed, state, postLsp, app, modelURI);

    // The user's snippets (VS Code format, loaded by Go from .bqlang/snippets
    // folders and the user folder) join bqpls' completions.
    state.snippets = state.snippets || [];
    monaco.languages.registerCompletionItemProvider('sql', {
      provideCompletionItems: function (m, position) {
        if (!state.snippets.length) return { suggestions: [] };
        var word = m.getWordUntilPosition(position);
        var range = new monaco.Range(position.lineNumber, word.startColumn, position.lineNumber, word.endColumn);
        var out = [];
        state.snippets.forEach(function (sn) {
          sn.prefixes.forEach(function (prefix) {
            out.push({
              label: { label: prefix, description: sn.name },
              kind: monaco.languages.CompletionItemKind.Snippet,
              insertText: sn.body,
              insertTextRules: monaco.languages.CompletionItemInsertTextRule.InsertAsSnippet,
              detail: sn.name,
              documentation: sn.description || sn.body,
              range: range,
            });
          });
        });
        return { suggestions: out };
      },
    });

    // Refresh Metadata from INFORMATION_SCHEMA is listed in the F1 command
    // palette. The app does the work (the catalog's INFORMATION_SCHEMA
    // refresh, then bqls' cache).
    ed.addAction({
      id: 'bqui.refreshInformationSchema',
      label: 'Refresh Metadata from INFORMATION_SCHEMA',
      run: function () { app('refreshInformationSchema'); },
    });

    // Fix All applies bqpls' safe lint fixes (source.fixAll.bqpls). Monaco's
    // own editor.action.fixAll stays disabled: the LSP client registers its
    // code action provider without listing the kinds it provides, and that
    // action's precondition asks for source.fixAll among them. The generic
    // code action command has no such precondition.
    ed.addAction({
      id: 'bqui.fixAll',
      label: 'Fix All Lint Problems',
      contextMenuGroupId: '1_modification',
      contextMenuOrder: 2,
      precondition: '!editorReadonly',
      run: function (e) {
        e.trigger('bqui', 'editor.action.codeAction', { kind: 'source.fixAll', apply: 'first' });
      },
    });

    // Count the ⌘Z key presses that reach the page (smoke checks: whether
    // a synthetic key event gets here or only to the Edit menu).
    window.addEventListener('keydown', function (e) {
      if (e.metaKey && (e.key === 'z' || e.key === 'Z')) state.cmdZ = (state.cmdZ || 0) + 1;
    }, true);

    // Run (⌘↩), Run Statement (⇧⌘↩) and Format (⇧⌘F) come from the app's
    // keymap: the window routes them before the page sees the key.

    // Report edits (debounced) so the app can autosave text and cursor.
    // While a Compose review is open, Go gets the text as Discard would
    // leave it (compose.textWithoutReview), whole, so a change still under
    // review is never saved; the review's end reports the shown text.
    // Go keeps its own copy of the text (editor.TextMirror), so a report
    // carries sync only when the text changed since the last one: the
    // whole text after Go set it (textSent) or asked for it (resendText),
    // or after a change too large to list; otherwise the content changes
    // since version sentVersion, in the order they fired, as [rangeOffset,
    // rangeLength, text]. Cursor moves alone send just the position.
    // Monaco version ids are per model and restart with a new one, so
    // syncEpoch, raised by textSent, keeps Go from applying edits to
    // another text.
    // A delta also carries the text's length and checksum (textSum), so
    // Go detects any divergence the edits did not show and asks for the
    // whole text before using it.
    var changeTimer = null, sentVersion = model.getVersionId();
    var syncEpoch = 0, pending = [], pendingChars = 0, needFull = true;
    // heldVersion is the version whose text without the review went last.
    var heldVersion = -1;
    // lastVersion is the version of the last content event seen: Monaco
    // raises it by one per event, so a gap means an event was missed.
    var lastVersion = model.getVersionId();
    function wantFull() {
      needFull = true;
      pending = [];
      pendingChars = 0;
    }
    function sendChange() {
      changeTimer = null;
      var cur = ed.getModel();
      var pos = ed.getPosition() || { lineNumber: 1, column: 1 };
      var msg = { doc: state.doc, line: pos.lineNumber - 1, character: pos.column - 1 };
      var v = cur.getVersionId();
      var held = state.compose && state.compose.textWithoutReview ? state.compose.textWithoutReview() : null;
      if (held !== null) {
        if (v !== heldVersion) {
          msg.sync = { epoch: syncEpoch, version: v, text: held };
          stats.changeFull++;
          heldVersion = v;
        }
        // Go's copy is not the shown text: the next report sends it whole.
        wantFull();
        sentVersion = -1;
      } else if (v !== sentVersion) {
        heldVersion = -1;
        if (needFull) {
          msg.sync = { epoch: syncEpoch, version: v, text: cur.getValue() };
          stats.changeFull++;
        } else {
          var t0 = performance.now();
          var sum = textSum(cur.getValue());
          stats.sums++;
          stats.sumMs += performance.now() - t0;
          msg.sync = {
            epoch: syncEpoch, base: sentVersion, version: v, len: cur.getValueLength(), sum: sum, edits: pending,
          };
          stats.changeDelta++;
          lastDeltaAt = performance.now();
        }
        sentVersion = v;
        pending = [];
        pendingChars = 0;
        needFull = false;
      }
      stats.changes++;
      app('changed', msg);
    }
    function changed() {
      if (changeTimer) clearTimeout(changeTimer);
      changeTimer = setTimeout(sendChange, CHANGE_DEBOUNCE_MS);
    }
    // recordEdits keeps an edit event's changes for the next report. A
    // missed event (a version gap), a flush (setValue), an end-of-line
    // change or more than the caps falls back to the whole text: that
    // bounds what the page holds and what Go does per report (edits ×
    // text size), and a large paste is cheaper sent whole.
    function recordEdits(e) {
      var contiguous = e.versionId === lastVersion + 1;
      lastVersion = e.versionId;
      if (needFull) return;
      if (!contiguous || state.quiet || e.isFlush || e.isEolChange) { wantFull(); return; }
      for (var i = 0; i < e.changes.length; i++) {
        var c = e.changes[i];
        pending.push([c.rangeOffset, c.rangeLength, c.text]);
        pendingChars += c.text.length;
      }
      var size = ed.getModel().getValueLength();
      if (pending.length > MAX_PENDING_EDITS || pendingChars > Math.max(MAX_PENDING_CHARS, size / 2) ||
          pending.length * size > MAX_PENDING_WORK) {
        wantFull();
      }
    }
    state.textSent = function () {
      syncEpoch++;
      wantFull();
      heldVersion = -1;
      sentVersion = lastVersion = ed.getModel().getVersionId();
    };
    // resendText sends the whole text now: Go's copy is out of step.
    state.resendText = function () {
      if (changeTimer) clearTimeout(changeTimer);
      wantFull();
      sentVersion = heldVersion = -1;
      sendChange();
    };

    // A delta posted just before a switch may still be on its way to Go,
    // and if it does not apply there, Go asks for the whole text of a
    // document the page no longer shows. keepOutgoing keeps that text
    // (one document, the one just left, only when a delta went out within
    // OUTGOING_DELTA_MS) for OUTGOING_KEEP_MS or until it is asked for;
    // resendOutgoing answers with it as a late full report, which Go
    // passes on to the left query without replacing its copy of the
    // shown one.
    var lastDeltaAt = 0, outgoing = null, outgoingTimer = null;
    function dropOutgoing() {
      outgoing = null;
      if (outgoingTimer) { clearTimeout(outgoingTimer); outgoingTimer = null; }
    }
    state.keepOutgoing = function () {
      dropOutgoing();
      if (!lastDeltaAt || performance.now() - lastDeltaAt > OUTGOING_DELTA_MS) return;
      outgoing = { doc: state.doc, epoch: syncEpoch, version: sentVersion, text: ed.getModel().getValue() };
      outgoingTimer = setTimeout(dropOutgoing, OUTGOING_KEEP_MS);
    };
    state.resendOutgoing = function (doc) {
      if (!outgoing || outgoing.doc !== doc) return false;
      app('changed', {
        doc: doc, line: 0, character: 0,
        sync: { epoch: outgoing.epoch, version: outgoing.version, text: outgoing.text, late: true },
      });
      stats.changeFull++;
      dropOutgoing();
      return true;
    };

    // Report the view state (cursor, selections, scroll, folds) for the
    // app to restore per query; debounced apart from edits.
    var viewTimer = null;
    function sendView() {
      viewTimer = null;
      if (state.doc) app('view', { doc: state.doc, state: JSON.stringify(ed.saveViewState()) });
    }
    function viewChanged() {
      if (state.quiet) return;
      if (viewTimer) clearTimeout(viewTimer);
      viewTimer = setTimeout(sendView, VIEW_DEBOUNCE_MS);
    }

    // flushReports sends the pending reports now; with full, the edits go
    // as the whole text (a switch or rename: Go cannot ask the page for
    // the outgoing text once it shows another).
    state.flushReports = function (full) {
      if (changeTimer) { clearTimeout(changeTimer); if (full) wantFull(); sendChange(); }
      if (viewTimer) { clearTimeout(viewTimer); sendView(); }
    };
    state.reportChange = changed;
    // held is false until a report carried the whole text since Go set
    // it (textSent): Go has no copy of this text yet.
    state.syncedAt = function () { return { epoch: syncEpoch, version: sentVersion, held: !needFull }; };
    ed.onDidChangeModelContent(function (e) {
      recordEdits(e);
      if (!state.quiet) { changed(); viewChanged(); }
    });
    // An edit touching the run's lines (pre-edit coordinates, as e.changes)
    // clears its marks.
    ed.onDidChangeModelContent(function (e) {
      var m = state.runMark;
      if (!m) return;
      for (var i = 0; i < e.changes.length; i++) {
        var r = e.changes[i].range;
        if (r.startLineNumber <= m.lines[1] && r.endLineNumber >= m.lines[0]) { clearRunMark(true); return; }
      }
      var before = m.lines[0];
      runMarkLines(m);
      if (m.lines[0] !== before) placeRunError(m);
    });
    // A space is no completion trigger, so after FROM, JOIN, INTO, UPDATE or
    // TABLE Monaco would wait for a letter; ask for the table list at once.
    ed.onDidChangeModelContent(function (e) {
      if (state.quiet || e.isFlush || e.changes.length !== 1 || e.changes[0].text !== ' ') return;
      if (state.vim && !state.vim.inserting()) return;
      var r = e.changes[0].range;
      var line = r.startLineNumber;
      var end = r.startColumn + 1;
      var before = ed.getModel().getValueInRange({ startLineNumber: line, startColumn: Math.max(1, end - 8), endLineNumber: line, endColumn: end });
      if (/(^|[^A-Za-z0-9_])(from|join|into|update|table)\s$/i.test(before)) {
        setTimeout(function () { ed.trigger('bqui', 'editor.action.triggerSuggest', {}); }, 0);
      }
    });
    ed.onDidChangeCursorPosition(function (e) { if (!state.quiet && e.source !== 'api') changed(); });
    ed.onDidChangeCursorSelection(viewChanged);
    ed.onDidScrollChange(function (e) { if (e.scrollTopChanged || e.scrollLeftChanged) viewChanged(); });
    if (ed.onDidChangeHiddenAreas) ed.onDidChangeHiddenAreas(viewChanged); // folding

    // In case the font finished loading after layout (timeout path).
    document.fonts.ready.then(function () { monaco.editor.remeasureFonts(); });

    // Alignment while typing (bqui-align.js): its content listener comes
    // after the report's, and it asks Go after both ran.
    if (window.bquiAlign) state.align = window.bquiAlign({ editor: ed, monaco: monaco, app: app, state: state });

    // Opt-in in-process Vim engine (bqui-vim.js), off by default until
    // setOptions delivers bquiVim.editor = true.
    if (window.bquiVim) state.vim = window.bquiVim({ editor: ed, monaco: monaco, app: app, state: state });

    app('ready', { uri: modelURI(model) });
  }
})();
