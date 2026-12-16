import fs from 'node:fs';
import path from 'node:path';
import vm from 'node:vm';
import assert from 'node:assert/strict';

export function cmpPos(a, b) {
  return a.lineNumber !== b.lineNumber ? a.lineNumber - b.lineNumber : a.column - b.column;
}

export class Range {
  constructor(sl, sc, el, ec) {
    this.startLineNumber = sl;
    this.startColumn = sc;
    this.endLineNumber = el;
    this.endColumn = ec;
  }
  getStartPosition() {
    return {
      lineNumber: this.startLineNumber,
      column: this.startColumn,
      equals: p => p.lineNumber === this.startLineNumber && p.column === this.startColumn,
    };
  }
  getEndPosition() {
    return {
      lineNumber: this.endLineNumber,
      column: this.endColumn,
      equals: p => p.lineNumber === this.endLineNumber && p.column === this.endColumn,
    };
  }
  isEmpty() {
    return this.startLineNumber === this.endLineNumber && this.startColumn === this.endColumn;
  }
  containsPosition(p) {
    if (p.lineNumber < this.startLineNumber || p.lineNumber > this.endLineNumber) return false;
    if (p.lineNumber === this.startLineNumber && p.column < this.startColumn) return false;
    if (p.lineNumber === this.endLineNumber && p.column > this.endColumn) return false;
    return true;
  }
  static fromPositions(a, b = a) {
    return new Range(a.lineNumber, a.column, b.lineNumber, b.column);
  }
  static areIntersectingOrTouching(a, b) {
    const cmp = (l1, c1, l2, c2) => (l1 !== l2 ? l1 - l2 : c1 - c2);
    return cmp(a.startLineNumber, a.startColumn, b.endLineNumber, b.endColumn) <= 0 &&
      cmp(b.startLineNumber, b.startColumn, a.endLineNumber, a.endColumn) <= 0;
  }
}

export class Selection extends Range {
  constructor(selStartLine, selStartCol, posLine, posCol) {
    const rev = selStartLine > posLine || (selStartLine === posLine && selStartCol > posCol);
    super(
      rev ? posLine : selStartLine,
      rev ? posCol : selStartCol,
      rev ? selStartLine : posLine,
      rev ? selStartCol : posCol,
    );
    this.selectionStartLineNumber = selStartLine;
    this.selectionStartColumn = selStartCol;
    this.positionLineNumber = posLine;
    this.positionColumn = posCol;
  }
  getPosition() {
    return {
      lineNumber: this.positionLineNumber,
      column: this.positionColumn,
      equals: p => p.lineNumber === this.positionLineNumber && p.column === this.positionColumn,
    };
  }
}

export class KeyboardEventMock {
  constructor(type, init = {}) {
    this.type = type;
    this.key = init.key || '';
    this.code = init.code || '';
    this.ctrlKey = !!init.ctrlKey;
    this.metaKey = !!init.metaKey;
    this.altKey = !!init.altKey;
    this.shiftKey = !!init.shiftKey;
    this.isComposing = !!init.isComposing;
    this.defaultPrevented = false;
    this.stopped = false;
  }
  preventDefault() { this.defaultPrevented = true; }
  stopPropagation() { this.stopped = true; }
}

export function hasLoneSurrogate(s) {
  for (let i = 0; i < s.length; i++) {
    const c = s.charCodeAt(i);
    if (c >= 0xD800 && c <= 0xDBFF) {
      const next = s.charCodeAt(i + 1);
      if (!(next >= 0xDC00 && next <= 0xDFFF)) return true;
      i++;
    } else if (c >= 0xDC00 && c <= 0xDFFF) {
      return true;
    }
  }
  return false;
}

// Matches Monaco's CursorCollection.normalize(): merges strictly overlapping
// non-empty selections and empty cursors touching/coinciding with another
// cursor or selection, while keeping adjacent non-empty ranges separate.
function normalizeSelections(sels) {
  if (sels.length <= 1) return sels;
  const indexed = sels.map((sel, index) => ({ index, sel }));
  indexed.sort((a, b) => {
    const c = cmpPos(a.sel.getStartPosition(), b.sel.getStartPosition());
    return c !== 0 ? c : cmpPos(a.sel.getEndPosition(), b.sel.getEndPosition());
  });
  for (let i = 0; i < indexed.length - 1; i++) {
    const cur = indexed[i];
    const nxt = indexed[i + 1];
    const r = cur.sel;
    const a = nxt.sel;
    const merge = (a.isEmpty() || r.isEmpty())
      ? cmpPos(a.getStartPosition(), r.getEndPosition()) <= 0
      : cmpPos(a.getStartPosition(), r.getEndPosition()) < 0;
    if (!merge) continue;
    const keepIdx = cur.index < nxt.index ? i : i + 1;
    const dropIdx = cur.index < nxt.index ? i + 1 : i;
    const kept = indexed[keepIdx].sel;
    const dropped = indexed[dropIdx].sel;
    const sPos = cmpPos(kept.getStartPosition(), dropped.getStartPosition()) <= 0
      ? kept.getStartPosition() : dropped.getStartPosition();
    const ePos = cmpPos(kept.getEndPosition(), dropped.getEndPosition()) >= 0
      ? kept.getEndPosition() : dropped.getEndPosition();
    const rev = kept.selectionStartLineNumber > kept.positionLineNumber ||
      (kept.selectionStartLineNumber === kept.positionLineNumber && kept.selectionStartColumn > kept.positionColumn);
    indexed[keepIdx].sel = rev
      ? new Selection(ePos.lineNumber, ePos.column, sPos.lineNumber, sPos.column)
      : new Selection(sPos.lineNumber, sPos.column, ePos.lineNumber, ePos.column);
    indexed.splice(dropIdx, 1);
    i--;
  }
  indexed.sort((a, b) => a.index - b.index);
  return indexed.map(x => x.sel);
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

export async function createEditorHarness(opts = {}) {
  const webDir = opts.webDir || process.argv[2] || path.resolve('web');
  const scripts = opts.scripts || [
    'bqui-match.js',
    'bqui-compose.js',
    'bqui-ghost.js',
    'bqui-align.js',
    'bqui-vim.js',
    'bqui-editor.js',
  ];
  const quietConsole = opts.quietConsole !== false;

  let sandbox;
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
      classList: {
        contains(cls) { return (this._el.className || '').split(/\s+/).includes(cls); },
        _el: null,
      },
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
      dispatchEvent(ev) {
        for (const fn of (this.listeners[ev.type] || [])) fn(ev);
        return true;
      },
      focus() { sandbox.document.activeElement = this; },
      blur() { if (sandbox.document.activeElement === this) sandbox.document.activeElement = null; },
      select() {},
      setSelectionRange(s, e, d) {
        this.selectionStart = s;
        this.selectionEnd = e;
        if (d) this.selectionDirection = d;
      },
      contains(other) {
        for (let cur = other; cur; cur = cur.parentNode) if (cur === this) return true;
        return false;
      },
      closest(sel) {
        if (!sel) return null;
        const parts = sel.split(',').map(s => s.trim()).filter(Boolean);
        for (let cur = this; cur; cur = cur.parentNode) {
          const classes = (cur.className || '').split(/\s+/).filter(Boolean);
          for (const part of parts) {
            if (part.startsWith('.')) {
              if (classes.includes(part.slice(1))) return cur;
            } else if (cur.tagName === part.toUpperCase()) {
              return cur;
            }
          }
        }
        return null;
      },
      querySelector(sel) {
        if (sel === 'button.primary') return this.find(n => n.tagName === 'BUTTON' && n.className.includes('primary'));
        if (sel === 'button') return this.find(n => n.tagName === 'BUTTON');
        if (sel === '.bqui-vim-bar') return this.find(n => (n.className || '').split(/\s+/).includes('bqui-vim-bar'));
        if (sel === '.bqui-vim-bar-input') return this.find(n => (n.className || '').split(/\s+/).includes('bqui-vim-bar-input'));
        if (sel === '.bqui-vim-bar-msg') return this.find(n => (n.className || '').split(/\s+/).includes('bqui-vim-bar-msg'));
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
  function createEl(tag) {
    const el = makeDomEl(tag);
    el.classList._el = el;
    return el;
  }

  let nextDecoId = 1;
  const models = new Map();
  const postedEnvs = [];
  const triggeredCommands = [];
  const execCommands = [];
  const actionRuns = [];
  const contextKeys = Object.create(null);
  let inlineProvider = null;
  const completionProviders = [];
  let activeEditor = null;
  const keyDownListeners = [];
  const cursorSelListeners = [];
  const cursorPosListeners = [];
  const currentOptions = { cursorStyle: 'line', cursorBlinking: 'blink', readOnly: false, quickSuggestions: { other: 'on' } };
  const decoCollections = [];
  let scrollTop = 0;
  const clipboardState = { text: '' };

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
      this.undoStack = [];
      this.redoStack = [];
      this._currentBatch = null;
      this._pushStop = true;
      this.pushEditOpCount = 0;
    }
    isDisposed() { return this.disposed; }
    dispose() { this.disposed = true; }
    getLanguageId() { return this.lang; }
    getVersionId() { return this.version; }
    getEOL() { return this.eol; }
    getValue() { return this.text; }
    getValueLength() { return this.text.length; }
    getOptions() { return { tabSize: 2, insertSpaces: true }; }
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
      const sp = { lineNumber: r.startLineNumber, column: r.startColumn };
      const ep = { lineNumber: r.endLineNumber, column: r.endColumn };
      return this.text.slice(this.getOffsetAt(sp), this.getOffsetAt(ep));
    }
    getWordUntilPosition(pos) {
      const line = this.getLineContent(pos.lineNumber).slice(0, pos.column - 1);
      const m = line.match(/[A-Za-z0-9_]+$/);
      if (!m) return { word: '', startColumn: pos.column, endColumn: pos.column };
      return { word: m[0], startColumn: pos.column - m[0].length, endColumn: pos.column };
    }
    setValue(text) {
      this.eol = text.includes('\r\n') ? '\r\n' : '\n';
      this.text = text.replace(/\r\n|\r|\n/g, this.eol);
      this.version++;
      this.decos.clear();
      this.undoStack = [];
      this.redoStack = [];
      this._currentBatch = null;
      this._pushStop = true;
      const ev = { versionId: this.version, isFlush: true, isUndoing: false, isRedoing: false, isEolChange: false, changes: [] };
      this.listeners.forEach(fn => fn(ev));
      // Match real Monaco Cursor.onModelContentChanged on isFlush: resets cursor to (1,1).
      if (activeEditor && activeEditor.getModel() === this) {
        activeEditor.setSelections([new Selection(1, 1, 1, 1)], 'model');
      }
    }
    pushUndoStop() {
      this._pushStop = true;
      this._currentBatch = null;
    }
    _applyRaw(edits, beforeSels, computeAfter, flags = {}) {
      const prevText = this.text;
      const normalized = edits.map(e => {
        const startOff = this.getOffsetAt(e.range.getStartPosition());
        const endOff = this.getOffsetAt(e.range.getEndPosition());
        const ins = (e.text || '').replace(/\r\n|\r|\n/g, this.eol);
        return { range: e.range, startOff, endOff, rangeLength: endOff - startOff, ins };
      }).sort((a, b) => b.startOff - a.startOff);

      for (let i = 1; i < normalized.length; i++) {
        assert.ok(normalized[i].endOff <= normalized[i - 1].startOff,
          `overlapping edit ranges sent to pushEditOperations: [${normalized[i].startOff},${normalized[i].endOff}) vs [${normalized[i - 1].startOff},${normalized[i - 1].endOff})`);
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
      const afterSels = computeAfter ? computeAfter() : beforeSels;
      if (!flags.isUndoing && !flags.isRedoing) {
        const asc = normalized.slice().sort((a, b) => a.startOff - b.startOff);
        let cumDelta = 0;
        const fwdOps = [];
        const invOps = [];
        for (const op of asc) {
          const oldSlice = prevText.slice(op.startOff, op.endOff);
          const afterStart = op.startOff + cumDelta;
          const afterEnd = afterStart + op.ins.length;
          fwdOps.push({ startOff: op.startOff, endOff: op.endOff, text: op.ins });
          invOps.push({ startOff: afterStart, endOff: afterEnd, text: oldSlice });
          cumDelta += op.ins.length - (op.endOff - op.startOff);
        }
        const step = { fwdOps, invOps };
        if (this._pushStop || !this._currentBatch) {
          this._currentBatch = { beforeText: prevText, beforeSels, afterText: this.text, afterSels, steps: [step] };
          this.undoStack.push(this._currentBatch);
          this._pushStop = false;
        } else {
          this._currentBatch.afterText = this.text;
          this._currentBatch.afterSels = afterSels;
          this._currentBatch.steps.push(step);
        }
        this.redoStack = [];
      }
      const ev = {
        versionId: this.version, isFlush: false, isUndoing: !!flags.isUndoing, isRedoing: !!flags.isRedoing, isEolChange: false,
        changes: normalized.map(op => ({ range: op.range, rangeOffset: op.startOff, rangeLength: op.rangeLength, text: op.ins })),
      };
      this.listeners.forEach(fn => fn(ev));
      return afterSels;
    }
    pushEditOperations(beforeSels, edits, computeAfter) {
      this.pushEditOpCount++;
      return this._applyRaw(edits, beforeSels, computeAfter);
    }
    applyEdits(edits, computeAfter) {
      this.pushUndoStop();
      const res = this._applyRaw(edits, activeEditor.getSelections(), computeAfter || null);
      if (computeAfter && res) activeEditor.setSelections(res, 'api');
      return res;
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
    undo() {
      if (!this.undoStack.length) return;
      this.pushUndoStop();
      const entry = this.undoStack.pop();
      this.redoStack.push(entry);
      for (let i = entry.steps.length - 1; i >= 0; i--) {
        const edits = entry.steps[i].invOps.map(op => ({
          range: Range.fromPositions(this.getPositionAt(op.startOff), this.getPositionAt(op.endOff)),
          text: op.text,
        }));
        this._applyRaw(edits, entry.afterSels, null, { isUndoing: true });
      }
      if (entry.beforeSels && activeEditor) activeEditor.setSelections(entry.beforeSels, 'undo');
    }
    redo() {
      if (!this.redoStack.length) return;
      this.pushUndoStop();
      const entry = this.redoStack.pop();
      this.undoStack.push(entry);
      for (const step of entry.steps) {
        const edits = step.fwdOps.map(op => ({
          range: Range.fromPositions(this.getPositionAt(op.startOff), this.getPositionAt(op.endOff)),
          text: op.text,
        }));
        this._applyRaw(edits, entry.beforeSels, null, { isRedoing: true });
      }
      if (entry.afterSels && activeEditor) activeEditor.setSelections(entry.afterSels, 'redo');
    }
  }

  const editorDiv = createEl('div');
  const bootErrDiv = createEl('div');
  const windowListeners = [];

  const monaco = {
    Range,
    Selection,
    Uri: {
      file: p => makeUri('file', p),
      parse: s => { const u = new URL(s); return makeUri(u.protocol.replace(':', ''), u.pathname); },
      from: o => makeUri(o.scheme, o.path),
    },
    MarkerSeverity: { Hint: 1, Info: 2, Warning: 4, Error: 8 },
    KeyCode: { Escape: 9, Enter: 3, DownArrow: 18, Backslash: 88, KeyS: 49, Backspace: 1, Tab: 2 },
    KeyMod: { CtrlCmd: 2048, Alt: 512 },
    languages: {
      CompletionItemKind: { Snippet: 27 },
      CompletionItemInsertTextRule: { InsertAsSnippet: 4 },
      CompletionTriggerKind: { Invoke: 0, TriggerCharacter: 1, TriggerForIncompleteCompletions: 2 },
      registerInlineCompletionsProvider: (_lang, prov) => { inlineProvider = prov; return { dispose() {} }; },
      registerCompletionItemProvider: (_lang, prov) => { completionProviders.push(prov); return { dispose() {} }; },
      registerDefinitionProvider: () => ({ dispose() {} }),
    },
    lsp: { MonacoLspClient: class {}, createTransportToWorker: () => ({}) },
    editor: {
      TrackedRangeStickiness: { AlwaysGrowsWhenTypingAtEdges: 0, NeverGrowsWhenTypingAtEdges: 1, GrowsOnlyWhenTypingBefore: 2, GrowsOnlyWhenTypingAfter: 3 },
      EditorOption: { readOnly: 'readOnly', fontInfo: 'fontInfo', quickSuggestions: 'quickSuggestions', cursorStyle: 'cursorStyle', cursorBlinking: 'cursorBlinking' },
      createModel(text, lang, uri) { const m = new TextModel(text, lang, uri); models.set(uri.toString(), m); return m; },
      getModel(uri) { return models.get(uri.toString()) || null; },
      create(_dom, opts) {
        let curModel = opts.model;
        let curEditorDom = createEl('div');
        editorDiv.appendChild(curEditorDom);
        let selections = [new Selection(1, 1, 1, 1)];
        const contentListeners = [];
        const modelListeners = [];
        const contributions = new Map();
        const hook = m => {
          if (!m._hooked) { m._hooked = true; m.listeners.push(e => contentListeners.forEach(fn => fn(e))); }
        };
        hook(curModel);
        activeEditor = {
          getModel: () => curModel,
          hasModel: () => !!curModel,
          setModel(m) {
            curModel = m;
            // Match Monaco's CodeEditorWidget.setModel(): detaching the old
            // model replaces the View and its div.monaco-editor DOM node.
            curEditorDom.remove();
            curEditorDom = createEl('div');
            editorDiv.appendChild(curEditorDom);
            hook(m);
            selections = [new Selection(1, 1, 1, 1)];
            modelListeners.forEach(fn => fn());
          },
          getPosition: () => selections[0].getPosition(),
          setPosition(p, source = 'api') {
            selections = [new Selection(p.lineNumber, p.column, p.lineNumber, p.column)];
            cursorPosListeners.forEach(fn => fn({ position: selections[0].getPosition(), source }));
            cursorSelListeners.forEach(fn => fn({ selection: selections[0], secondarySelections: [], source }));
          },
          getSelection: () => selections[0],
          getSelections: () => selections.slice(),
          setSelection(s, source = 'api') {
            const sel = s instanceof Selection ? s : new Selection(s.startLineNumber, s.startColumn, s.endLineNumber, s.endColumn);
            selections = [sel];
            cursorPosListeners.forEach(fn => fn({ position: sel.getPosition(), source }));
            cursorSelListeners.forEach(fn => fn({ selection: sel, secondarySelections: [], source }));
          },
          setSelections(sels, source = 'api') {
            const converted = sels.map(s => s instanceof Selection
              ? s : new Selection(s.startLineNumber, s.startColumn, s.endLineNumber, s.endColumn));
            selections = normalizeSelections(converted);
            cursorPosListeners.forEach(fn => fn({ position: selections[0].getPosition(), source }));
            cursorSelListeners.forEach(fn => fn({ selection: selections[0], secondarySelections: selections.slice(1), source }));
          },
          revealPositionInCenter() {},
          revealPositionInCenterIfOutsideViewport() {},
          revealPositionNearTop() {},
          revealLine() {},
          revealLineInCenter() {},
          revealRangeInCenterIfOutsideViewport() {},
          saveViewState: () => ({
            cursorState: selections.map(s => ({
              selectionStart: { lineNumber: s.selectionStartLineNumber, column: s.selectionStartColumn },
              position: { lineNumber: s.positionLineNumber, column: s.positionColumn },
            })),
            viewState: { scrollTop },
          }),
          restoreViewState(vs) {
            if (!vs) return;
            if (vs.viewState && typeof vs.viewState.scrollTop === 'number') scrollTop = vs.viewState.scrollTop;
            if (Array.isArray(vs.cursorState) && vs.cursorState.length) {
              const restored = vs.cursorState.map(c => new Selection(
                c.selectionStart.lineNumber, c.selectionStart.column,
                c.position.lineNumber, c.position.column,
              ));
              activeEditor.setSelections(restored, 'restoreViewState');
            }
          },
          addOverlayWidget() {},
          removeOverlayWidget() {},
          changeViewZones(cb) { cb({ addZone: () => 1, removeZone() {}, layoutZone() {} }); },
          deltaDecorations: (oldIds, newDecos) => curModel.deltaDecorations(oldIds, newDecos),
          createDecorationsCollection: () => {
            const entry = { decos: [] };
            decoCollections.push(entry);
            return {
              set(d) { entry.decos = d.slice(); },
              clear() { entry.decos = []; },
              getRange: () => null,
            };
          },
          createContextKey: (k, v) => ({ set(nv) { contextKeys[k] = nv; }, get: () => contextKeys[k] ?? v }),
          getContribution: id => contributions.get(id) || null,
          setContribution: (id, c) => { contributions.set(id, c); },
          onDidLayoutChange: () => ({ dispose() {} }),
          onDidChangeModelContent: fn => {
            contentListeners.push(fn);
            return { dispose() { const i = contentListeners.indexOf(fn); if (i >= 0) contentListeners.splice(i, 1); } };
          },
          onDidChangeModel: fn => {
            modelListeners.push(fn);
            return { dispose() { const i = modelListeners.indexOf(fn); if (i >= 0) modelListeners.splice(i, 1); } };
          },
          onDidChangeCursorPosition: fn => {
            cursorPosListeners.push(fn);
            return { dispose() { const i = cursorPosListeners.indexOf(fn); if (i >= 0) cursorPosListeners.splice(i, 1); } };
          },
          onDidChangeCursorSelection: fn => {
            cursorSelListeners.push(fn);
            return { dispose() { const i = cursorSelListeners.indexOf(fn); if (i >= 0) cursorSelListeners.splice(i, 1); } };
          },
          onDidBlurEditorText: () => ({ dispose() {} }),
          onDidScrollChange: () => ({ dispose() {} }),
          onKeyDown: fn => {
            keyDownListeners.push(fn);
            return { dispose() { const i = keyDownListeners.indexOf(fn); if (i >= 0) keyDownListeners.splice(i, 1); } };
          },
          addCommand() {},
          addAction() {},
          getAction: id => ({ run: async () => { actionRuns.push(id); } }),
          trigger(src, cmd, payload) {
            triggeredCommands.push({ src, cmd, payload });
            if (cmd === 'hideSuggestWidget') contextKeys.suggestWidgetVisible = false;
            if (cmd === 'closeParameterHints') contextKeys.parameterHintsVisible = false;
            if (cmd === 'hideCodeActionWidget') contextKeys.codeActionMenuVisible = false;
            if (cmd === 'editor.action.inlineSuggest.hide') contextKeys.inlineSuggestionVisible = false;
            if (cmd === 'leaveSnippet') contextKeys.inSnippetMode = false;
            if (cmd === 'closeFindWidget') contextKeys.findWidgetVisible = false;
          },
          getLayoutInfo: () => ({ contentLeft: 40, contentWidth: 600, verticalScrollbarWidth: 10, height: 360 }),
          getVisibleRanges: () => [new Range(1, 1, 20, 1)],
          getBottomForLineNumber: ln => ln * 18,
          getTopForLineNumber: ln => (ln - 1) * 18,
          getWhitespaces: () => [],
          getScrollTop: () => scrollTop,
          getScrollHeight: () => 2000,
          setScrollTop(v) { scrollTop = v; },
          pushUndoStop() { curModel.pushUndoStop(); },
          executeEdits(_src, edits, computeAfter) {
            if (currentOptions.readOnly) return false;
            const res = curModel._applyRaw(edits, activeEditor.getSelections(), computeAfter || null);
            if (computeAfter && res) activeEditor.setSelections(res, 'api');
            return true;
          },
          getOption: opt => {
            if (opt === 'fontInfo') return { fontFamily: 'mono', fontSize: 13, lineHeight: 18 };
            return currentOptions[opt];
          },
          updateOptions(o) { Object.assign(currentOptions, o); },
          hasTextFocus: () => true,
          hasWidgetFocus: () => false,
          focus() { sandbox.document.activeElement = curEditorDom; },
          getDomNode: () => curEditorDom,
          getContainerDomNode: () => editorDiv,
          _contextKeyService: { getContextKeyValue: k => !!contextKeys[k] },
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

  sandbox = {
    monaco,
    console: quietConsole ? { log() {}, info() {}, warn() {}, error() {} } : console,
    KeyboardEvent: KeyboardEventMock,
    navigator: {
      clipboard: {
        writeText: t => { clipboardState.text = t; return Promise.resolve(); },
        readText: () => Promise.resolve(clipboardState.text),
      },
    },
    performance: { now: () => Date.now() },
    setTimeout, clearTimeout, setInterval: () => 1, clearInterval() {},
    queueMicrotask,
    getComputedStyle: () => ({
      fontFamily: 'mono', lineHeight: '18px',
      paddingTop: '3px', paddingBottom: '3px', borderTopWidth: '1px', borderBottomWidth: '1px',
    }),
    require: Object.assign((_deps, cb) => cb(), { config() {} }),
    webkit: { messageHandlers: { bqui: { postMessage: s => postedEnvs.push(JSON.parse(s)) } } },
    document: {
      activeElement: null,
      body: createEl('body'),
      fonts: { load: () => Promise.resolve(), ready: Promise.resolve(), check: () => true },
      createElement: createEl,
      createTextNode: t => ({ textContent: t }),
      getElementById: id => id === 'editor' ? editorDiv : bootErrDiv,
      addEventListener() {},
      hasFocus: () => true,
      execCommand: cmd => { execCommands.push(cmd); return true; },
    },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    addEventListener(type, fn, capture) {
      windowListeners.push({ type, fn, capture: !!capture });
    },
    removeEventListener(type, fn, capture) {
      const cap = !!capture;
      const idx = windowListeners.findIndex(l => l.type === type && l.fn === fn && l.capture === cap);
      if (idx >= 0) windowListeners.splice(idx, 1);
    },
    getSelection: () => ({ isCollapsed: true }),
  };
  sandbox.window = sandbox;

  for (const f of scripts) {
    vm.runInNewContext(fs.readFileSync(path.join(webDir, f), 'utf8'), sandbox, { filename: f });
  }

  await new Promise(r => setTimeout(r, 20));

  function recv(m, p) {
    sandbox.window.bqui.recv([{ t: 'app', m, p }]);
  }

  function sendKey(key, keyOpts = {}) {
    const be = new KeyboardEventMock('keydown', { key, ...keyOpts });
    const ev = {
      browserEvent: be,
      keyCode: keyOpts.keyCode || (
        key === 'Escape' ? monaco.KeyCode.Escape
          : key === 'Enter' ? monaco.KeyCode.Enter
          : key === 'Backspace' ? monaco.KeyCode.Backspace
          : key === 'Tab' ? monaco.KeyCode.Tab : 0
      ),
      ctrlKey: !!keyOpts.ctrlKey,
      metaKey: !!keyOpts.metaKey,
      altKey: !!keyOpts.altKey,
      shiftKey: !!keyOpts.shiftKey,
      preventDefault() { be.preventDefault(); },
      stopPropagation() { be.stopPropagation(); },
    };
    for (const fn of keyDownListeners.slice()) fn(ev);
    return be;
  }

  function sendKeys(str) {
    for (const ch of Array.from(str)) sendKey(ch);
  }

  function typeInInsert(text) {
    const model = activeEditor.getModel();
    for (const ch of Array.from(text)) {
      const ev = sendKey(ch);
      assert.equal(ev.defaultPrevented, false, `Insert mode must not block typing '${ch}'`);
      const sels = activeEditor.getSelections().slice().sort((a, b) =>
        a.startLineNumber !== b.startLineNumber ? a.startLineNumber - b.startLineNumber : a.startColumn - b.startColumn,
      );
      const edits = sels.map(s => ({ range: new Range(s.startLineNumber, s.startColumn, s.endLineNumber, s.endColumn), text: ch }));
      let shift = 0;
      const afterOffs = sels.map(s => {
        const sOff = model.getOffsetAt(s.getStartPosition());
        const eOff = model.getOffsetAt(s.getEndPosition());
        const out = sOff + shift + ch.length;
        shift += ch.length - (eOff - sOff);
        return out;
      });
      model.pushEditOperations(sels, edits, () => {
        const next = afterOffs.map(off => {
          const p = model.getPositionAt(off);
          return new Selection(p.lineNumber, p.column, p.lineNumber, p.column);
        });
        activeEditor.setSelections(next, 'keyboard');
        return next;
      });
    }
  }

  function submitBar(prefixKey, inputText) {
    sendKey(prefixKey);
    const input = editorDiv.querySelector('.bqui-vim-bar-input');
    assert.ok(input, 'bar input should exist');
    input.value = inputText;
    input.dispatchEvent({ type: 'input' });
    input.dispatchEvent(new KeyboardEventMock('keydown', { key: 'Enter' }));
  }

  function lastApp(method) {
    return postedEnvs.findLast(e => e.t === 'app' && e.m === method)?.p;
  }

  function dispatchWindowKey(key, init = {}) {
    const ev = new KeyboardEventMock('keydown', { key, ...init });
    for (const l of windowListeners.slice()) {
      if (l.type === 'keydown') {
        l.fn(ev);
        if (ev.stopped) break;
      }
    }
    return ev;
  }

  return {
    sandbox,
    monaco,
    Range,
    Selection,
    KeyboardEventMock,
    editorDiv,
    contextKeys,
    postedEnvs,
    triggeredCommands,
    execCommands,
    actionRuns,
    currentOptions,
    clipboardState,
    keyDownListeners,
    cursorSelListeners,
    cursorPosListeners,
    windowListeners,
    get inlineProvider() { return inlineProvider; },
    completionProviders,
    get ed() { return activeEditor; },
    get decos() { return decoCollections.flatMap(c => c.decos); },
    recv,
    sendKey,
    sendKeys,
    dispatchWindowKey,
    typeInInsert,
    submitBar,
    lastApp,
  };
}
