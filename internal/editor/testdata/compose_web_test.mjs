import fs from 'node:fs';
import path from 'node:path';
import vm from 'node:vm';
import assert from 'node:assert/strict';

const webDir = process.argv[2] || path.resolve('web');

function makeDomEl(tag) {
  return {
    tagName: tag.toUpperCase(),
    className: '',
    textContent: '',
    value: '',
    placeholder: '',
    title: '',
    style: {},
    dataset: {},
    children: [],
    parentNode: null,
    offsetHeight: 40,
    scrollHeight: 20,
    selectionStart: 0,
    selectionEnd: 0,
    selectionDirection: 'none',
    classList: { contains: () => false },
    listeners: {},
    get isConnected() { return true; },
    setAttribute(k, v) { this[k] = v; },
    getAttribute(k) { return this[k] || ''; },
    appendChild(child) {
      if (child.parentNode) {
        const idx = child.parentNode.children.indexOf(child);
        if (idx >= 0) child.parentNode.children.splice(idx, 1);
      }
      child.parentNode = this;
      this.children.push(child);
      return child;
    },
    removeChild(child) {
      const idx = this.children.indexOf(child);
      if (idx >= 0) this.children.splice(idx, 1);
      child.parentNode = null;
      return child;
    },
    remove() { if (this.parentNode) this.parentNode.removeChild(this); },
    addEventListener(type, fn) { (this.listeners[type] ||= []).push(fn); },
    dispatchEvent(ev) { (this.listeners[ev.type] || []).forEach(fn => fn(ev)); return true; },
    focus() {},
    blur() {},
    select() {},
    setSelectionRange(s, e, d) { this.selectionStart = s; this.selectionEnd = e; if (d) this.selectionDirection = d; },
    contains(other) {
      for (let cur = other; cur; cur = cur.parentNode) if (cur === this) return true;
      return false;
    },
    closest() { return null; },
    querySelector(sel) {
      if (sel === 'button.primary') return this.find(n => n.tagName === 'BUTTON' && n.className.includes('primary'));
      if (sel === 'button') return this.find(n => n.tagName === 'BUTTON');
      if (sel === '.view-lines') return makeDomEl('div');
      return null;
    },
    find(pred) {
      for (const c of this.children) {
        if (pred(c)) return c;
        const hit = c.find && c.find(pred);
        if (hit) return hit;
      }
      return null;
    },
    getBoundingClientRect() { return { left: 0, top: 0, width: 500, height: 48 }; },
  };
}

class Range {
  constructor(sl, sc, el, ec) {
    this.startLineNumber = sl; this.startColumn = sc;
    this.endLineNumber = el; this.endColumn = ec;
  }
  getStartPosition() { return { lineNumber: this.startLineNumber, column: this.startColumn, equals: p => p.lineNumber === this.startLineNumber && p.column === this.startColumn }; }
  getEndPosition() { return { lineNumber: this.endLineNumber, column: this.endColumn, equals: p => p.lineNumber === this.endLineNumber && p.column === this.endColumn }; }
  isEmpty() { return this.startLineNumber === this.endLineNumber && this.startColumn === this.endColumn; }
  containsPosition(p) {
    if (p.lineNumber < this.startLineNumber || p.lineNumber > this.endLineNumber) return false;
    if (p.lineNumber === this.startLineNumber && p.column < this.startColumn) return false;
    if (p.lineNumber === this.endLineNumber && p.column > this.endColumn) return false;
    return true;
  }
  static fromPositions(a, b = a) { return new Range(a.lineNumber, a.column, b.lineNumber, b.column); }
  static areIntersectingOrTouching(a, b) {
    const cmp = (l1, c1, l2, c2) => l1 !== l2 ? l1 - l2 : c1 - c2;
    return cmp(a.startLineNumber, a.startColumn, b.endLineNumber, b.endColumn) <= 0 &&
           cmp(b.startLineNumber, b.startColumn, a.endLineNumber, a.endColumn) <= 0;
  }
}

function makeUri(scheme, p) {
  return {
    scheme,
    path: p,
    toString(skipEncoding) {
      const encPath = skipEncoding
        ? p.replace(/#/g, '%23').replace(/\?/g, '%3F')
        : encodeURI(p).replace(/#/g, '%23').replace(/\?/g, '%3F');
      return `${scheme}://${encPath}`;
    },
  };
}

let nextDecoId = 1;
class TextModel {
  constructor(text, lang, uri) {
    this.uri = uri;
    this.lang = lang;
    this.eol = text.includes('\r\n') ? '\r\n' : '\n';
    this.text = text.replace(/\r\n|\r|\n/g, this.eol);
    this.version = 1;
    this.disposed = false;
    this.decos = new Map();
    this.listeners = [];
    // undoStack holds the inverse of each one-edit change, for undo().
    this.undoStack = [];
  }
  isDisposed() { return this.disposed; }
  dispose() { this.disposed = true; }
  getLanguageId() { return this.lang; }
  getVersionId() { return this.version; }
  getEOL() { return this.eol; }
  getValue() { return this.text; }
  getValueLength() { return this.text.length; }
  getOptions() { return { tabSize: 2 }; }
  _lines() { return this.text.split(this.eol); }
  getLineCount() { return this._lines().length; }
  getLineContent(ln) { return this._lines()[ln - 1] ?? ''; }
  getLineMaxColumn(ln) { return this.getLineContent(ln).length + 1; }
  getFullModelRange() {
    const last = this.getLineCount();
    return new Range(1, 1, last, this.getLineMaxColumn(last));
  }
  validateRange(r) { return r; }
  getOffsetAt(pos) {
    const lines = this._lines();
    const ln = Math.max(1, Math.min(pos.lineNumber, lines.length));
    let off = 0;
    for (let i = 0; i < ln - 1; i++) off += lines[i].length + this.eol.length;
    const col = Math.max(1, Math.min(pos.column, lines[ln - 1].length + 1));
    return off + (col - 1);
  }
  getPositionAt(off) {
    off = Math.max(0, Math.min(off, this.text.length));
    const lines = this._lines();
    let cur = 0;
    for (let i = 0; i < lines.length; i++) {
      const end = cur + lines[i].length;
      if (off <= end) return { lineNumber: i + 1, column: (off - cur) + 1 };
      cur = end + this.eol.length;
    }
    const last = lines.length;
    return { lineNumber: last, column: lines[last - 1].length + 1 };
  }
  getValueInRange(r) {
    return this.text.slice(this.getOffsetAt(r.getStartPosition()), this.getOffsetAt(r.getEndPosition()));
  }
  setValue(text) {
    this.eol = text.includes('\r\n') ? '\r\n' : '\n';
    this.text = text.replace(/\r\n|\r|\n/g, this.eol);
    this.version++;
    this.decos.clear();
    const ev = { versionId: this.version, isFlush: true, isEolChange: false, changes: [] };
    this.listeners.forEach(fn => fn(ev));
  }
  applyEdits(edits) {
    const normalized = edits.map(e => {
      const startOff = this.getOffsetAt(e.range.getStartPosition());
      const endOff = this.getOffsetAt(e.range.getEndPosition());
      const ins = (e.text || '').replace(/\r\n|\r|\n/g, this.eol);
      return { range: e.range, startOff, endOff, rangeLength: endOff - startOff, ins };
    }).sort((a, b) => b.startOff - a.startOff);

    if (!this.undoing && normalized.length === 1) {
      const op = normalized[0];
      this.undoStack.push({ off: op.startOff, len: op.ins.length, text: this.text.slice(op.startOff, op.endOff) });
    }
    for (const op of normalized) {
      this.text = this.text.slice(0, op.startOff) + op.ins + this.text.slice(op.endOff);
      const delta = op.ins.length - (op.endOff - op.startOff);
      for (const d of this.decos.values()) {
        // GrowsOnlyWhenTypingBefore: both edges stick to the character
        // before them, as in Monaco, so text typed at an edge goes after it.
        if (d.options && d.options.stickiness === 2 && op.startOff === op.endOff && op.startOff >= d.startOff) {
          if (op.startOff < d.endOff) d.endOff += delta;
          continue;
        }
        if (op.endOff <= d.startOff) {
          d.startOff += delta;
          d.endOff += delta;
        } else if (op.startOff < d.endOff) {
          d.startOff = Math.min(d.startOff, op.startOff);
          d.endOff = Math.max(op.startOff + op.ins.length, d.endOff + delta);
        }
      }
    }
    this.version++;
    const ev = {
      versionId: this.version, isFlush: false, isEolChange: false, isUndoing: !!this.undoing, isRedoing: false,
      changes: normalized.map(op => ({ range: op.range, rangeOffset: op.startOff, rangeLength: op.rangeLength, text: op.ins })),
    };
    this.listeners.forEach(fn => fn(ev));
  }
  pushEditOperations(_before, edits) { this.applyEdits(edits); }
  // undo reverts the last one-edit change, as ⌘Z does: an edit through
  // the same decoration tracking.
  undo() {
    const u = this.undoStack.pop();
    if (!u) return;
    this.undoing = true;
    this.applyEdits([{ range: Range.fromPositions(this.getPositionAt(u.off), this.getPositionAt(u.off + u.len)), text: u.text }]);
    this.undoing = false;
  }
  deltaDecorations(oldIds, newDecos) {
    for (const id of oldIds || []) this.decos.delete(id);
    return (newDecos || []).map(d => {
      const id = 'deco-' + (nextDecoId++);
      this.decos.set(id, {
        startOff: this.getOffsetAt(d.range.getStartPosition()),
        endOff: this.getOffsetAt(d.range.getEndPosition()),
        options: d.options,
      });
      return id;
    });
  }
  getDecorationRange(id) {
    const d = this.decos.get(id);
    if (!d) return null;
    return Range.fromPositions(this.getPositionAt(d.startOff), this.getPositionAt(d.endOff));
  }
}

const models = new Map();
const postedEnvs = [];
let activeEditor = null;
const editorOpts = {};
const actionRuns = [];

const monaco = {
  Range,
  Selection: Range,
  Uri: {
    file: p => makeUri('file', p),
    parse: s => { const u = new URL(s); return makeUri(u.protocol.replace(':', ''), u.pathname); },
    from: o => makeUri(o.scheme, o.path),
  },
  MarkerSeverity: { Hint: 1, Info: 2, Warning: 4, Error: 8 },
  KeyCode: { Escape: 9, DownArrow: 18, Backslash: 88, KeyS: 49, Backspace: 1, Tab: 2 },
  KeyMod: { CtrlCmd: 2048, Alt: 512 },
  languages: {
    CompletionItemKind: { Snippet: 27 },
    CompletionItemInsertTextRule: { InsertAsSnippet: 4 },
    registerInlineCompletionsProvider: () => ({ dispose() {} }),
    registerCompletionItemProvider: () => ({ dispose() {} }),
    registerDefinitionProvider: () => ({ dispose() {} }),
  },
  lsp: { MonacoLspClient: class {}, createTransportToWorker: () => ({}) },
  editor: {
    TrackedRangeStickiness: { AlwaysGrowsWhenTypingAtEdges: 0, NeverGrowsWhenTypingAtEdges: 1, GrowsOnlyWhenTypingBefore: 2, GrowsOnlyWhenTypingAfter: 3 },
    EditorOption: { readOnly: 'readOnly', fontInfo: 'fontInfo' },
    createModel(text, lang, uri) { const m = new TextModel(text, lang, uri); models.set(uri.toString(), m); return m; },
    getModel(uri) { return models.get(uri.toString()) || null; },
    create(_dom, opts) {
      let curModel = opts.model;
      const contentListeners = [];
      const modelListeners = [];
      const hook = m => {
        if (!m._hooked) { m._hooked = true; m.listeners.push(e => contentListeners.forEach(fn => fn(e))); }
      };
      hook(curModel);
      activeEditor = {
        getModel: () => curModel,
        hasModel: () => !!curModel,
        setModel(m) { curModel = m; hook(m); modelListeners.forEach(fn => fn()); },
        getPosition: () => ({ lineNumber: 1, column: 1, equals: p => p.lineNumber === 1 && p.column === 1 }),
        setPosition() {},
        revealPositionInCenter() {},
        revealPositionInCenterIfOutsideViewport() {},
        revealPositionNearTop() {},
        revealLine() {},
        getSelection: () => new Range(1, 1, 1, 1),
        getSelections: () => [new Range(1, 1, 1, 1)],
        setSelection() {},
        saveViewState: () => ({ cursor: 1 }),
        restoreViewState() {},
        addOverlayWidget() {},
        removeOverlayWidget() {},
        changeViewZones(cb) { cb({ addZone: () => 1, removeZone() {}, layoutZone() {} }); },
        deltaDecorations: (oldIds, newDecos) => curModel.deltaDecorations(oldIds, newDecos),
        createDecorationsCollection: () => ({ set() {}, clear() {}, getRange: () => null }),
        createContextKey: (_k, v) => ({ set(nv) { v = nv; }, get: () => v }),
        getContribution: () => null,
        onDidLayoutChange: () => ({ dispose() {} }),
        onDidChangeModelContent: fn => { contentListeners.push(fn); return { dispose() {} }; },
        onDidChangeModel: fn => { modelListeners.push(fn); return { dispose() {} }; },
        onDidChangeCursorPosition: () => ({ dispose() {} }),
        onDidChangeCursorSelection: () => ({ dispose() {} }),
        onDidBlurEditorText: () => ({ dispose() {} }),
        onDidScrollChange: () => ({ dispose() {} }),
        onKeyDown: () => ({ dispose() {} }),
        addCommand() {},
        addAction() {},
        getAction: id => ({ run: async () => { actionRuns.push(id); } }),
        trigger() {},
        getLayoutInfo: () => ({ contentLeft: 40, contentWidth: 600, verticalScrollbarWidth: 10, height: 400 }),
        getBottomForLineNumber: () => 40,
        getTopForLineNumber: () => 20,
        getWhitespaces: () => [],
        getScrollTop: () => 0,
        getScrollHeight: () => 100,
        setScrollTop() {},
        revealRangeInCenterIfOutsideViewport() {},
        pushUndoStop() {},
        // Monaco refuses executeEdits under readOnly; the model's own
        // pushEditOperations does not (that is what the page must guard).
        executeEdits(_src, edits) { if (editorOpts.readOnly) return false; curModel.applyEdits(edits); return true; },
        getOption: opt => opt === 'fontInfo' ? { fontFamily: 'mono', fontSize: 13, lineHeight: 18 } : (opt === 'readOnly' ? !!editorOpts.readOnly : false),
        updateOptions(o) { Object.assign(editorOpts, o); },
        hasTextFocus: () => true,
        hasWidgetFocus: () => false,
        focus() {},
        getDomNode: () => makeDomEl('div'),
        getContainerDomNode: () => makeDomEl('div'),
        _contextKeyService: { getContextKeyValue: () => false },
      };
      return activeEditor;
    },
    defineTheme() {},
    setTheme() {},
    setModelMarkers() {},
    getModelMarkers: () => [],
    onDidChangeMarkers: () => ({ dispose() {} }),
    registerEditorOpener: () => ({ dispose() {} }),
    remeasureFonts() {},
  },
};

const editorDiv = makeDomEl('div');
const bootErrDiv = makeDomEl('div');
const sandbox = {
  monaco,
  console,
  navigator: {},
  performance: { now: () => Date.now() },
  setTimeout, clearTimeout, setInterval: () => 1, clearInterval() {},
  queueMicrotask,
  getComputedStyle: () => ({ fontFamily: 'mono', lineHeight: '18px', paddingTop: '3px', paddingBottom: '3px', borderTopWidth: '1px', borderBottomWidth: '1px' }),
  require: Object.assign((_deps, cb) => cb(), { config() {} }),
  webkit: { messageHandlers: { bqui: { postMessage: s => postedEnvs.push(JSON.parse(s)) } } },
  document: {
    activeElement: null,
    body: makeDomEl('body'),
    fonts: { load: () => Promise.resolve(), ready: Promise.resolve(), check: () => true },
    createElement: makeDomEl,
    createTextNode: t => ({ textContent: t }),
    getElementById: id => id === 'editor' ? editorDiv : bootErrDiv,
    addEventListener() {},
    hasFocus: () => true,
    execCommand: () => true,
  },
  matchMedia: () => ({ matches: false, addEventListener() {} }),
  addEventListener() {},
  getSelection: () => ({ isCollapsed: true }),
};
sandbox.window = sandbox;

for (const f of ['bqui-match.js', 'bqui-compose.js', 'bqui-ghost.js', 'bqui-align.js', 'bqui-editor.js']) {
  vm.runInNewContext(fs.readFileSync(path.join(webDir, f), 'utf8'), sandbox, { filename: f });
}

await new Promise(r => setTimeout(r, 20));

// --- P1-02: CRLF query + Compose review + Discard restores exact CRLF SQL ---
const initialCRLF = "SELECT a\r\nFROM orders\r\nWHERE dt = '2026-01-01';\r\n";
sandbox.window.bqui.recv([{ t: 'app', m: 'setText', p: { doc: 'doc-crlf', path: '/tmp/orders.sql', text: initialCRLF } }]);
sandbox.window.bqui.recv([{ t: 'app', m: 'composeProbe', p: { do: 'open', agent: 'kiro' } }]);
const probe1 = postedEnvs.findLast(e => e.t === 'app' && e.m === 'composeProbe').p;
sandbox.window.bqui.recv([{
  t: 'app', m: 'compose', p: {
    op: 'review',
    id: probe1.id,
    label: 'Replacing statement',
    changes: [{
      line: 0,
      oldLines: 3,
      old: initialCRLF,
      text: "SELECT\n  a,\n  COUNT(*) AS n\nFROM orders\nWHERE dt = '2026-01-01'\nGROUP BY a;\n",
    }],
  },
}]);
const duringReview = activeEditor.getModel().getValue();
assert.equal(duringReview, "SELECT\r\n  a,\r\n  COUNT(*) AS n\r\nFROM orders\r\nWHERE dt = '2026-01-01'\r\nGROUP BY a;\r\n");

sandbox.window.bqui.recv([{ t: 'app', m: 'composeProbe', p: { do: 'discard' } }]);
const afterCRLFDiscard = activeEditor.getModel().getValue();
assert.equal(afterCRLFDiscard, initialCRLF, 'P1-02: CRLF Discard must restore exact original SQL');

// --- P1-01: setPath during open Compose review reverts unreviewed SQL before flushReports ---
const origLF = 'SELECT 1;\n';
sandbox.window.bqui.recv([{ t: 'app', m: 'setText', p: { doc: 'doc-rename', path: '/tmp/before.sql', text: origLF } }]);
sandbox.window.bqui.recv([{ t: 'app', m: 'composeProbe', p: { do: 'open', agent: 'kiro' } }]);
const probe2 = postedEnvs.findLast(e => e.t === 'app' && e.m === 'composeProbe').p;
const unreviewedAISQL = 'DROP TABLE prod.critical_ledger;\n';
sandbox.window.bqui.recv([{
  t: 'app', m: 'compose', p: {
    op: 'review',
    id: probe2.id,
    label: 'Replacing statement',
    changes: [{ line: 0, oldLines: 1, old: origLF, text: unreviewedAISQL }],
  },
}]);
assert.equal(activeEditor.getModel().getValue(), unreviewedAISQL);

postedEnvs.length = 0;
sandbox.window.bqui.recv([{ t: 'app', m: 'setPath', p: { path: '/tmp/after.sql' } }]);

const flushedOnSetPath = postedEnvs.filter(e => e.t === 'app' && e.m === 'changed' && e.p && e.p.sync);
assert.ok(flushedOnSetPath.length > 0, 'P1-01: setPath should flush reverted text');
for (const env of flushedOnSetPath) {
  assert.equal(env.p.sync.text, origLF, 'P1-01: setPath must never flush unreviewed AI SQL');
}
assert.equal(activeEditor.getModel().getValue(), origLF, 'P1-01: model after setPath must hold original SQL');

sandbox.window.bqui.recv([{ t: 'app', m: 'composeProbe', p: {} }]);
const probeAfterSetPath = postedEnvs.findLast(e => e.t === 'app' && e.m === 'composeProbe').p;
assert.equal(probeAfterSetPath.open, true);
assert.equal(probeAfterSetPath.phase, 'stopped');
assert.equal(probeAfterSetPath.review, 0);
assert.match(probeAfterSetPath.error?.text || '', /renamed/);

sandbox.window.bqui.recv([{ t: 'app', m: 'composeProbe', p: { do: 'discard' } }]);
assert.equal(activeEditor.getModel().getValue(), origLF, 'P1-01: discard after setPath keeps original SQL');

// --- P1-04: a change after a last line without a line break ---
// openReview shows text in a new document and puts changes under review.
function openReview(doc, text, changes) {
  sandbox.window.bqui.recv([{ t: 'app', m: 'setText', p: { doc, path: '/tmp/' + doc + '.sql', text } }]);
  sandbox.window.bqui.recv([{ t: 'app', m: 'composeProbe', p: { do: 'open', agent: 'kiro' } }]);
  const id = postedEnvs.findLast(e => e.t === 'app' && e.m === 'composeProbe').p.id;
  postedEnvs.length = 0;
  sandbox.window.bqui.recv([{ t: 'app', m: 'compose', p: { op: 'review', id, label: 'Replacing statement', changes } }]);
}
const discardReview = () => sandbox.window.bqui.recv([{ t: 'app', m: 'composeProbe', p: { do: 'discard' } }]);

// The change compose.Merge gives for base "SELECT 1\nFROM t\n", answer
// "SELECT 1\nFROM t\nWHERE x = 1\n" and current "SELECT 1\nFROM u"
// (TestMergeUnterminatedLastLine).
openReview('eof-unterminated', 'SELECT 1\nFROM u', [{ line: 2, oldLines: 0, old: '', text: '\nWHERE x = 1\n' }]);
assert.equal(activeEditor.getModel().getValue(), 'SELECT 1\nFROM u\nWHERE x = 1\n', 'P1-04: text under review');
discardReview();
assert.equal(activeEditor.getModel().getValue(), 'SELECT 1\nFROM u', 'P1-04: Discard removes exactly the inserted text');

// Controls: the insertion after a terminated last line, and two changes
// where the first grows the text.
openReview('eof-terminated', 'SELECT 1\nFROM u\n', [{ line: 2, oldLines: 0, old: '', text: 'WHERE x = 1\n' }]);
assert.equal(activeEditor.getModel().getValue(), 'SELECT 1\nFROM u\nWHERE x = 1\n');
discardReview();
assert.equal(activeEditor.getModel().getValue(), 'SELECT 1\nFROM u\n', 'P1-04 control: terminated EOF Discard');

openReview('two-changes', 'A\nB\nC\nD\n', [
  { line: 0, oldLines: 1, old: 'A\n', text: 'A1\nA2\nA3\n' },
  { line: 3, oldLines: 1, old: 'D\n', text: 'D1\n' },
]);
assert.equal(activeEditor.getModel().getValue(), 'A1\nA2\nA3\nB\nC\nD1\n');
discardReview();
assert.equal(activeEditor.getModel().getValue(), 'A\nB\nC\nD\n', 'P1-04 control: two changes Discard');

// --- P1-03: a change under review is never reported to Go (autosave) ---
// Only full reports are read: during and after a review every report is
// whole, and a delta (the bug) carries no text, so it fails too.
const syncTexts = () => postedEnvs.filter(e => e.t === 'app' && e.m === 'changed' && e.p && e.p.sync).map(e => e.p.sync.text);
const accept = () => sandbox.window.bqui.recv([{ t: 'app', m: 'composeProbe', p: { do: 'accept' } }]);
const flush = id => sandbox.window.bqui.recv([{ t: 'app', m: 'flush', p: { id } }]);
const dropSQL = 'DROP TABLE prod.critical_ledger;\n';

// The debounce during a review reports the text without the change;
// Accept then reports the change.
{
  const orig = 'SELECT 1;\n';
  openReview('held-timer', orig, [{ line: 0, oldLines: 1, old: orig, text: dropSQL }]);
  await new Promise(r => setTimeout(r, 340));
  const texts = syncTexts();
  assert.ok(texts.length >= 1, 'P1-03: the debounce sends a report during the review');
  texts.forEach(t => assert.equal(t, orig, 'P1-03: the debounce must not report the change under review'));
  postedEnvs.length = 0;
  accept();
  flush(7);
  assert.deepEqual(syncTexts(), [dropSQL], 'P1-03: Accept reports the change');
}

// flush (⌘S, quit) right after the review arrives; Discard then reports
// the original text.
{
  const orig = 'SELECT 1;\n';
  openReview('held-flush', orig, [{ line: 0, oldLines: 1, old: orig, text: dropSQL }]);
  flush(42);
  assert.equal(postedEnvs.findLast(e => e.t === 'app' && e.m === 'flushed')?.p?.id, 42);
  const texts = syncTexts();
  assert.ok(texts.length >= 1, 'P1-03: flush sends a report during the review');
  texts.forEach(t => assert.equal(t, orig, 'P1-03: flush must not report the change under review'));
  postedEnvs.length = 0;
  discardReview();
  flush(43);
  const after = syncTexts();
  assert.ok(after.length >= 1, 'P1-03: Discard reports the text');
  after.forEach(t => assert.equal(t, orig));
}

// The user's typing away from the change is reported, and the reported
// text equals what Discard leaves.
{
  openReview('held-typing', 'SELECT 1;\nL2\nL3\nL4\n', [{ line: 0, oldLines: 1, old: 'SELECT 1;\n', text: dropSQL }]);
  activeEditor.getModel().applyEdits([{ range: new Range(4, 1, 4, 1), text: '-- mine ' }]);
  flush(44);
  const reported = syncTexts().at(-1);
  discardReview();
  assert.equal(reported, 'SELECT 1;\nL2\nL3\n-- mine L4\n', 'P1-03: the user\'s typing during a review is reported');
  assert.equal(reported, activeEditor.getModel().getValue(), 'P1-03: the reported text is what Discard leaves');
}

// --- CC4: an edit that only touches a change keeps it under review ---
const reviewOpen = () => {
  sandbox.window.bqui.recv([{ t: 'app', m: 'composeProbe', p: {} }]);
  return postedEnvs.findLast(e => e.t === 'app' && e.m === 'composeProbe').p.review > 0;
};
const typeAt = (line, col, text) => activeEditor.getModel().applyEdits([{ range: new Range(line, col, line, col), text }]);

// Typing at column 1 of the line below the change.
{
  openReview('edge-below', 'SELECT 1;\nL2\n', [{ line: 0, oldLines: 1, old: 'SELECT 1;\n', text: dropSQL }]);
  typeAt(2, 1, 'x');
  flush(50);
  assert.ok(reviewOpen(), 'CC4: typing below a change keeps the review open');
  syncTexts().forEach(t => assert.equal(t, 'SELECT 1;\nxL2\n', 'CC4: typing below a change reports only the typing'));
  discardReview();
  assert.equal(activeEditor.getModel().getValue(), 'SELECT 1;\nxL2\n');
}

// Deleting the lines above the change.
{
  openReview('edge-above', 'L1\nL2\nSELECT 1;\n', [{ line: 2, oldLines: 1, old: 'SELECT 1;\n', text: dropSQL }]);
  activeEditor.getModel().applyEdits([{ range: new Range(1, 1, 3, 1), text: '' }]);
  flush(51);
  assert.ok(reviewOpen(), 'CC4: deleting the lines above a change keeps the review open');
  syncTexts().forEach(t => assert.equal(t, 'SELECT 1;\n', 'CC4: deleting above a change reports only the deletion'));
  discardReview();
}

// Go appends a statement (Insert SQL into Editor) after a change at the
// end of the text.
{
  openReview('edge-append', 'SELECT 1;\n', [{ line: 1, oldLines: 0, old: '', text: dropSQL }]);
  sandbox.window.bqui.recv([{ t: 'app', m: 'appendText', p: { text: 'SELECT 2;\n' } }]);
  flush(52);
  assert.ok(reviewOpen(), 'CC4: an append after a change keeps the review open');
  const texts = syncTexts();
  assert.ok(texts.length >= 1);
  texts.forEach(t => assert.ok(!t.includes('DROP'), 'CC4: an append after a change must not report it: ' + JSON.stringify(t)));
  assert.equal(texts.at(-1), 'SELECT 1;\n\nSELECT 2;\n');
  discardReview();
  assert.equal(activeEditor.getModel().getValue(), 'SELECT 1;\n\nSELECT 2;\n');
}

// Control: typing inside the change accepts it; the review stays open
// for Accept, Discard or closing the box (FU-5).
{
  openReview('edge-inside', 'SELECT 1;\nL2\n', [{ line: 0, oldLines: 1, old: 'SELECT 1;\n', text: dropSQL }]);
  typeAt(1, 5, 'x');
  flush(53);
  assert.ok(reviewOpen(), 'CC4 control: the review stays open after typing inside the only change');
  assert.equal(syncTexts().at(-1), 'DROPx TABLE prod.critical_ledger;\nL2\n', 'CC4 control: typing inside a change accepts it');
  discardReview();
  assert.equal(activeEditor.getModel().getValue(), 'DROPx TABLE prod.critical_ledger;\nL2\n', 'CC4 control: Discard keeps an edited change');
}

// --- FU-5: a change counts as accepted while its text differs from the
// AI's; undo puts it under review again ---
{
  const paints = () => [...activeEditor.getModel().decos.values()].filter(d => d.options && d.options.className === 'bqui-compose-added').length;
  const undo = () => activeEditor.getModel().undo();
  const reported = id => { postedEnvs.length = 0; flush(id); return syncTexts().at(-1); };
  const closeBox = () => sandbox.window.bqui.recv([{ t: 'app', m: 'composeProbe', p: { do: 'close' } }]);

  // Type inside, then undo.
  openReview('undo-one', 'SELECT 1;\nL2\n', [{ line: 0, oldLines: 1, old: 'SELECT 1;\n', text: dropSQL }]);
  assert.equal(paints(), 1);
  typeAt(1, 5, 'x');
  assert.equal(reported(70), 'DROPx TABLE prod.critical_ledger;\nL2\n', 'FU-5: typing inside a change reports it with the typing');
  assert.equal(paints(), 0, 'FU-5: an edited change loses its paint');
  undo();
  assert.equal(activeEditor.getModel().getValue(), dropSQL + 'L2\n');
  assert.ok(reviewOpen(), 'FU-5: undo keeps the review open');
  assert.equal(reported(71), 'SELECT 1;\nL2\n', 'FU-5: after undo the change is under review again and not reported');
  assert.equal(paints(), 1, 'FU-5: undo paints the change again');
  // Typing the same text back counts as undo.
  typeAt(1, 5, 'y');
  activeEditor.getModel().applyEdits([{ range: new Range(1, 5, 1, 6), text: '' }]);
  assert.equal(reported(72), 'SELECT 1;\nL2\n', 'FU-5: the AI\'s own text is under review again');
  accept();
  assert.ok(!reviewOpen(), 'FU-5: Accept ends the review');
  assert.equal(reported(73), dropSQL + 'L2\n', 'FU-5: Accept reports the change');
  assert.equal(paints(), 0);

  // Two changes, both edited: the review stays open; closing the box
  // keeps both edits.
  openReview('undo-two', 'A\nB\nC\n', [
    { line: 0, oldLines: 1, old: 'A\n', text: 'A1\n' },
    { line: 2, oldLines: 1, old: 'C\n', text: 'C1\n' },
  ]);
  typeAt(1, 3, 'x');
  typeAt(3, 3, 'y');
  assert.ok(reviewOpen(), 'FU-5: editing every change leaves the review open');
  assert.equal(reported(74), 'A1x\nB\nC1y\n');
  closeBox();
  assert.equal(activeEditor.getModel().getValue(), 'A1x\nB\nC1y\n', 'FU-5: closing the box keeps edited changes');

  // Two changes, one edited then undone, the other edited: Discard
  // reverts the first and keeps the second.
  openReview('undo-mixed', 'A\nB\nC\n', [
    { line: 0, oldLines: 1, old: 'A\n', text: 'A1\n' },
    { line: 2, oldLines: 1, old: 'C\n', text: 'C1\n' },
  ]);
  typeAt(1, 3, 'x');
  typeAt(3, 3, 'y');
  undo(); // the y
  undo(); // the x
  typeAt(3, 3, 'z');
  assert.equal(paints(), 1, 'FU-5: only the edited change is unpainted');
  discardReview();
  assert.equal(activeEditor.getModel().getValue(), 'A\nB\nC1z\n', 'FU-5: Discard reverts only the change under review');
}

// --- FU-5: deletions keep their documented outcome (docs/compose.md,
// Review while the request runs) ---
{
  const undo = () => activeEditor.getModel().undo();
  const reported = id => { postedEnvs.length = 0; flush(id); return syncTexts().at(-1); };
  const del = (sl, sc, el, ec) => activeEditor.getModel().applyEdits([{ range: new Range(sl, sc, el, ec), text: '' }]);

  // Backspace at column 1 of the line below a change deletes its line
  // break: the change is edited, so it counts as accepted; undo puts it
  // back under review.
  openReview('del-below', 'SELECT 1;\nL2\n', [{ line: 0, oldLines: 1, old: 'SELECT 1;\n', text: dropSQL }]);
  del(1, dropSQL.length, 2, 1);
  assert.equal(reported(80), 'DROP TABLE prod.critical_ledger;L2\n', 'A6: Backspace below a change accepts it');
  undo();
  assert.equal(reported(81), 'SELECT 1;\nL2\n', 'A6: undo puts it under review again');
  discardReview();
  assert.equal(activeEditor.getModel().getValue(), 'SELECT 1;\nL2\n');

  // Delete at the end of the line above a change removes that line's own
  // break, not the change's: the change stays under review.
  openReview('del-above', 'L1\nSELECT 1;\n', [{ line: 1, oldLines: 1, old: 'SELECT 1;\n', text: dropSQL }]);
  del(1, 3, 2, 1);
  assert.equal(reported(82), 'L1SELECT 1;\n', 'A7: forward-delete above a change leaves it under review');
  discardReview();
  assert.equal(activeEditor.getModel().getValue(), 'L1SELECT 1;\n');

  // Delete at the end of an unterminated last line, when the change was
  // added after it, removes the change's own leading line break.
  openReview('del-unterminated', 'SELECT 1\nFROM u', [{ line: 2, oldLines: 0, old: '', text: '\nWHERE x = 1\n' }]);
  del(2, 7, 3, 1);
  assert.equal(reported(83), 'SELECT 1\nFROM uWHERE x = 1\n', 'A7: deleting the change\'s own line break accepts it');
  undo();
  assert.equal(reported(84), 'SELECT 1\nFROM u', 'A7: undo puts it under review again');
  discardReview();
  assert.equal(activeEditor.getModel().getValue(), 'SELECT 1\nFROM u');

  // A change that only deletes: typing at its place keeps it under
  // review (the delete-only case above); undo of that typing too.
  openReview('del-only-undo', 'A\nDEL\nB\n', [{ line: 1, oldLines: 1, old: 'DEL\n', text: '' }]);
  typeAt(2, 1, 'u');
  undo();
  assert.ok(reviewOpen(), 'A9: a deletion stays under review after typing and undo');
  assert.equal(reported(85), 'A\nDEL\nB\n', 'A9: the deleted lines are still under review');
  discardReview();
  assert.equal(activeEditor.getModel().getValue(), 'A\nDEL\nB\n');

  // Two blank lines: Backspace at the blank line below a change deletes
  // the change's own line break; the user's blank line then follows the
  // change's text and matches the AI's line break, but the deletion is
  // the user's edit, so the change counts as accepted. Undo puts it back
  // under review.
  openReview('del-blank', 'A\n\nB\n', [{ line: 0, oldLines: 1, old: 'A\n', text: 'A1\n' }]);
  del(1, 3, 2, 1);
  assert.equal(activeEditor.getModel().getValue(), 'A1\nB\n');
  assert.equal(reported(86), 'A1\nB\n', 'L7: deleting the change\'s line break before a blank line accepts it');
  undo();
  assert.equal(reported(87), 'A\n\nB\n', 'L7: undo puts it under review again');
  discardReview();
  assert.equal(activeEditor.getModel().getValue(), 'A\n\nB\n');
}

// --- The box sits right below an insertion at the end of the text, with
// or without a line break on the last line ---
{
  const boxLine = () => {
    sandbox.window.bqui.recv([{ t: 'app', m: 'composeProbe', p: {} }]);
    return postedEnvs.findLast(e => e.t === 'app' && e.m === 'composeProbe').p.line;
  };
  const sel = activeEditor.getSelection;
  activeEditor.getSelection = () => new Range(2, 1, 2, 1);
  for (const [doc, text, change] of [
    ['box-terminated', 'SELECT 1\nFROM u\n', { line: 2, oldLines: 0, old: '', text: 'WHERE x = 1\n' }],
    ['box-unterminated', 'SELECT 1\nFROM u', { line: 2, oldLines: 0, old: '', text: '\nWHERE x = 1\n' }],
    ['box-unterminated-ai', 'SELECT 1\nFROM u', { line: 2, oldLines: 0, old: '', text: '\nWHERE x = 1' }],
  ]) {
    openReview(doc, text, [change]);
    assert.equal(boxLine(), 3, doc + ': the box sits below the inserted line');
    discardReview();
  }
  activeEditor.getSelection = sel;
}

// --- A change that only deletes keeps its place before text typed there ---
{
  openReview('delete-only', 'A\nDEL\nB\n', [{ line: 1, oldLines: 1, old: 'DEL\n', text: '' }]);
  assert.equal(activeEditor.getModel().getValue(), 'A\nB\n');
  typeAt(2, 1, 'u');
  flush(60);
  assert.ok(reviewOpen(), 'a deletion stays under review when the user types at its place');
  assert.equal(syncTexts().at(-1), 'A\nDEL\nuB\n', 'the deleted lines go back before the typing');
  discardReview();
  assert.equal(activeEditor.getModel().getValue(), 'A\nDEL\nuB\n', 'Discard puts the deleted lines back before the typing');
}

// --- Read-only lock: a locked document takes no edit from any app path ---
{
  const recv = (m, p) => sandbox.window.bqui.recv([{ t: 'app', m, p }]);
  const text = () => activeEditor.getModel().getValue();
  const posted = m => postedEnvs.filter(e => e.t === 'app' && e.m === m).map(e => e.p);
  const probe = () => { recv('composeProbe', {}); return posted('composeProbe').at(-1); };

  recv('setText', { doc: 'ro', path: '/tmp/ro_x.sql', text: 'SELECT 1\n', locked: true, lockMessage: 'ro_x.sql is read-only' });
  assert.equal(activeEditor.getOption('readOnly'), true, 'lock: setText with locked makes the editor read-only');
  assert.equal(editorOpts.readOnlyMessage.value, 'ro\\_x\\.sql is read\\-only', 'lock: the message escapes Markdown');

  postedEnvs.length = 0;
  actionRuns.length = 0;
  recv('insertText', { text: 'x' });
  recv('appendText', { text: 'SELECT 2' });
  recv('insertReference', { id: 'p.d.t', table: true });
  recv('replaceText', { doc: 'ro', text: 'SELECT 3' });
  recv('composeTables', { tables: [{ ref: 'p.d.t', label: 't' }] });
  recv('composeProbe', { do: 'open', agent: 'kiro' });
  recv('applyEdits', { id: 7, doc: 'ro', candidates: [{ range: { start: { line: 0, character: 0 }, end: { line: 0, character: 6 } }, text: 'SELECT', edits: [{ range: { start: { line: 0, character: 0 }, end: { line: 0, character: 6 } }, text: 'select' }] }] });
  recv('edit', { cmd: 'undo' });
  sandbox.window.bqui.format();
  sandbox.window.bqui.fixAll();
  await new Promise(r => setTimeout(r, 0));

  assert.equal(text(), 'SELECT 1\n', 'lock: no path changed the text');
  assert.deepEqual(posted('lockedEdit').map(p => p.what), ['insert', 'append', 'insert', 'restore', 'compose', 'compose', 'format', 'fix'],
    'lock: each refused edit is reported');
  assert.ok(posted('lockedEdit').every(p => p.doc === 'ro'), 'lock: refusals name the document');
  assert.equal(posted('composeProbe').at(-1).open, false, 'lock: Compose does not open');
  assert.equal(posted('editsApplied').at(-1).reason, 'the editor is read-only');
  assert.deepEqual(actionRuns, [], 'lock: neither Format nor Fix All ran');

  recv('setLock', { doc: 'other', locked: false });
  assert.equal(activeEditor.getOption('readOnly'), true, 'lock: a stale setLock is ignored');
  recv('setLock', { doc: 'ro', locked: false });
  assert.equal(activeEditor.getOption('readOnly'), false, 'lock: setLock unlocks');
  recv('appendText', { text: 'SELECT 2' });
  assert.notEqual(text(), 'SELECT 1\n', 'lock: an unlocked document takes appendText');

  // A lock during a review discards the change and closes the box.
  recv('setText', { doc: 'rw', path: '/tmp/rw.sql', text: 'SELECT a;\n', locked: false });
  recv('composeProbe', { do: 'open', agent: 'kiro' });
  const id = posted('composeProbe').at(-1).id;
  recv('compose', { op: 'review', id, label: 'Replacing statement', changes: [{ line: 0, oldLines: 1, old: 'SELECT a;\n', text: 'SELECT b;\n' }] });
  assert.equal(text(), 'SELECT b;\n', 'lock: the change is under review');
  postedEnvs.length = 0;
  recv('setLock', { doc: 'rw', locked: true, message: 'rw.sql is read-only' });
  assert.equal(text(), 'SELECT a;\n', 'lock: the review was discarded');
  assert.equal(activeEditor.getOption('readOnly'), true);
  assert.ok(posted('compose').some(p => p.op === 'close' && p.id === id), 'lock: the box closed');
  assert.equal(probe().open, false, 'lock: no box after the lock');

  // Another document shown unlocked is editable.
  recv('setText', { doc: 'rw2', path: '/tmp/rw2.sql', text: 'SELECT 1\n', locked: false });
  assert.equal(activeEditor.getOption('readOnly'), false, 'lock: switching to an unlocked document unlocks');

  // Control: the same appendText on an unlocked document changes it.
  recv('appendText', { text: 'SELECT 2' });
  assert.notEqual(text(), 'SELECT 1\n', 'lock control: appendText edits an unlocked document');
}
