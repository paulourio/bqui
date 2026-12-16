// Alignment while typing: lines go where bqfmt would put them. bqui-editor.js
// calls window.bquiAlign(ctx) once Monaco is up, with ctx = { editor,
// monaco, app, state }, and routes Go's "lineLayout" answers to onReply.
//
// The keystroke applies as Monaco types it; the page then sends its change
// report and asks Go where the line should start (editor.Layout, which runs
// bqlang's formatter.LineLayout over Go's copy of the text). The answer
// replaces only the line's indentation, and only when the indentation and
// the text after it still begin as they did when the page asked: a fast
// typist's next keys do not void it, as they would Monaco's own on-type
// formatting. Each move is its own undo step, so ⌘Z restores what was
// typed.
//
// Enter asks for every line it made (Enter between brackets makes two).
// A line's first word, followed by a space, ")" or ";", moves the line
// only when that word decides its column (FROM, AND, END, ")"); Go
// compares it with the column an empty line would get. Each answer also
// lists the line's alignment stops: while they are current, Backspace and
// Tab at the end of a line's indentation move it to the previous or next
// stop (Tab wraps to the first).
(function () {
  'use strict';

  var REPLY_TIMEOUT_MS = 500;   // a later answer is dropped
  var PENDING_MAX = 32;         // requests awaiting an answer
  var REST_CHARS = 64;          // text after the indentation compared on answer
  var PREFETCH_MS = 60;         // cursor rest before asking for a line's stops
  var SETTLE_MS = 1000;         // probe: longest wait for answers
  var WHY_MAX = 8;              // refusal reasons kept for the probe

  window.bquiAlign = function (ctx) {
    var ed = ctx.editor, monaco = ctx.monaco, app = ctx.app, state = ctx.state;
    var nextId = 1;
    var pending = new Map(); // id → request
    var latest = new Map();  // line → id of the newest request for it
    var stops = null;        // { doc, version, line, stops } while current
    var applying = false;    // our own edit is under way
    var prefetchTimer = null;
    var canStops = ed.createContextKey('bquiAlignStops', false);
    var stats = { asked: 0, moved: 0, kept: 0, stale: 0, late: 0, refused: 0, stopMoves: 0 };
    var whys = []; // the last refusals, "mode line: why" (probe)

    function enabled() {
      return state.alignOnType !== false && !state.quiet && !!state.doc && !!ed.getModel() &&
        (!state.vim || state.vim.inserting());
    }

    // leading returns both UTF-16 character count (chars, for Monaco ranges
    // and cursor columns) and visual column width (cols, expanding tabs to
    // tabSize stops, for comparing with bqlang's Layout.Column / Stops).
    function leading(text, model) {
      var tabSize = (model && model.getOptions().tabSize) || 2;
      var chars = 0, cols = 0;
      while (chars < text.length) {
        var ch = text[chars];
        if (ch === ' ') {
          cols++;
        } else if (ch === '\t') {
          cols += tabSize - (cols % tabSize);
        } else {
          break;
        }
        chars++;
      }
      return { chars: chars, cols: cols };
    }

    // ask sends a request about lineNumber (1-based) after the change
    // reports, so Go's copy of the text is the one shown.
    function ask(lineNumber, mode) {
      var model = ed.getModel();
      state.flushReports();
      var synced = state.syncedAt();
      if (!synced.held || synced.version !== model.getVersionId()) return; // Go holds another text
      var text = model.getLineContent(lineNumber);
      var lead = leading(text, model);
      var id = nextId++;
      if (pending.size >= PENDING_MAX) {
        var oldest = pending.keys().next().value;
        var line = pending.get(oldest).line;
        pending.delete(oldest);
        if (latest.get(line) === oldest) latest.delete(line);
      }
      pending.set(id, {
        doc: state.doc, line: lineNumber, indentChars: lead.chars, indentCols: lead.cols,
        rest: text.slice(lead.chars, lead.chars + REST_CHARS),
        mode: mode, at: performance.now(),
      });
      latest.set(lineNumber, id);
      stats.asked++;
      var tabSize = (model && model.getOptions().tabSize) || 2;
      app('lineLayout', {
        id: id, doc: state.doc, epoch: synced.epoch, version: synced.version, line: lineNumber - 1,
        offset: model.getOffsetAt({ lineNumber: lineNumber, column: 1 }), mode: mode, tabSize: tabSize,
      });
    }

    // setIndent replaces the indentation of lineNumber (from columns) with
    // to spaces, moving cursors on that line with the text after it.
    function setIndent(lineNumber, from, to) {
      var delta = to - from;
      var after = ed.getSelections().map(function (sel) {
        // At or past the end of the indentation a cursor moves with the
        // text; inside it, it stays put, within the new indentation.
        function col(line, c) {
          if (line !== lineNumber) return c;
          return c >= from + 1 ? c + delta : Math.min(c, to + 1);
        }
        return new monaco.Selection(sel.selectionStartLineNumber, col(sel.selectionStartLineNumber, sel.selectionStartColumn),
          sel.positionLineNumber, col(sel.positionLineNumber, sel.positionColumn));
      });
      var inVimInsert = !!(state.vim && state.vim.active() && state.vim.inserting());
      applying = true;
      state.alignApplying = true;
      try {
        if (!inVimInsert) ed.pushUndoStop();
        ed.executeEdits('bqui-align', [{
          range: new monaco.Range(lineNumber, 1, lineNumber, from + 1), text: ' '.repeat(to),
        }], function () { return after; });
        if (!inVimInsert) ed.pushUndoStop();
      } finally {
        state.alignApplying = false;
        applying = false;
      }
    }

    function onReply(p) {
      var req = pending.get(p.id);
      if (!req) return;
      pending.delete(p.id);
      if (latest.get(req.line) !== p.id) { stats.stale++; return; }
      latest.delete(req.line);
      if (performance.now() - req.at > REPLY_TIMEOUT_MS) { stats.late++; return; }
      if (!p.ok) {
        stats.refused++;
        whys.push(req.mode + ' ' + req.line + ': ' + (p.why || '?'));
        if (whys.length > WHY_MAX) whys.shift();
        return;
      }
      var model = ed.getModel();
      if (req.doc !== state.doc || !model || req.line > model.getLineCount()) { stats.stale++; return; }
      var text = model.getLineContent(req.line);
      var lead = leading(text, model);
      if (lead.chars !== req.indentChars || lead.cols !== req.indentCols ||
        text.slice(lead.chars, lead.chars + req.rest.length) !== req.rest) { stats.stale++; return; }
      if (p.move && p.column !== lead.cols && state.alignOnType !== false) {
        setIndent(req.line, lead.chars, p.column);
        stats.moved++;
      } else {
        stats.kept++;
      }
      stops = { doc: req.doc, version: model.getVersionId(), line: req.line, stops: p.stops || [] };
      updateKey();
    }

    // currentStops returns the stops of the cursor's line when they are
    // current and the cursor ends that line's indentation, else null.
    function currentStops() {
      if (!stops || !enabled()) return null;
      var model = ed.getModel(), sels = ed.getSelections();
      if (stops.doc !== state.doc || stops.version !== model.getVersionId()) return null;
      if (sels.length !== 1 || !sels[0].isEmpty() || sels[0].positionLineNumber !== stops.line) return null;
      var text = model.getLineContent(stops.line);
      return sels[0].positionColumn === leading(text, model).chars + 1 ? stops : null;
    }

    function updateKey() { canStops.set(!!currentStops()); }

    // moveToStop moves the cursor's line to the previous (dir < 0) or
    // next stop; with none that way, the key does what it does elsewhere.
    function moveToStop(dir) {
      var st = currentStops();
      if (!st) return false;
      var model = ed.getModel(), line = st.line;
      var lead = leading(model.getLineContent(line), model);
      var list = st.stops, target = -1, i;
      if (dir < 0) {
        for (i = list.length - 1; i >= 0; i--) if (list[i] < lead.cols) { target = list[i]; break; }
      } else {
        for (i = 0; i < list.length; i++) if (list[i] > lead.cols) { target = list[i]; break; }
        if (target < 0 && list.length && list[0] !== lead.cols) target = list[0];
      }
      if (target < 0) return false;
      setIndent(line, lead.chars, target);
      stops.version = model.getVersionId(); // the stops do not depend on the line's own indentation
      stats.stopMoves++;
      updateKey();
      return true;
    }

    var keyWhen = 'bquiAlignStops && editorTextFocus && !editorHasSelection && !editorHasMultipleSelections && ' +
      '!suggestWidgetVisible && !inSnippetMode && !inlineSuggestionVisible';
    ed.addCommand(monaco.KeyCode.Backspace, function () {
      if (!moveToStop(-1)) ed.trigger('keyboard', 'deleteLeft', null);
    }, keyWhen);
    ed.addCommand(monaco.KeyCode.Tab, function () {
      if (!moveToStop(1)) ed.trigger('keyboard', 'tab', null);
    }, keyWhen + ' && !editorTabMovesFocus');

    // wordTrigger reports whether the text before the cursor, after the
    // indentation, is a line's first word or two followed by the key just
    // typed: "FROM ", "GROUP BY ", "END IF;", "|> ", ")".
    function wordTrigger(head) {
      return /^[A-Za-z_]+( [A-Za-z_]+)? $/.test(head) || /^\|> $/.test(head) ||
        head === ')' || /^[A-Za-z_]+( [A-Za-z_]+)?;$/.test(head);
    }

    ed.onDidChangeModelContent(function (e) {
      if (applying || !enabled() || e.isUndoing || e.isRedoing || e.isFlush) return;
      if (ed.getSelections().length !== 1) return;
      var lines = [], word = false;
      for (var i = 0; i < e.changes.length; i++) {
        var c = e.changes[i], t = c.text;
        if (t === '') continue; // Enter trims the whitespace it leaves behind
        if (/^(\r?\n[ \t]*)+$/.test(t) && e.changes.length <= 2) {
          // Enter, or Enter between brackets: the lines it made.
          var n = t.split('\n').length - 1;
          for (var k = 1; k <= Math.min(n, 2); k++) lines.push(c.range.startLineNumber + k);
        } else if ((t === ' ' || t === ')' || t === ';') && e.changes.length === 1) {
          word = true;
        } else {
          return;
        }
      }
      if (!lines.length && !word) return;
      // After every listener of this event, so its report goes first.
      queueMicrotask(function () {
        if (!enabled()) return;
        if (lines.length) {
          var count = ed.getModel().getLineCount();
          lines.forEach(function (l) { if (l <= count) ask(l, 'enter'); });
          return;
        }
        var pos = ed.getPosition(), model = ed.getModel(), text = model.getLineContent(pos.lineNumber);
        if (wordTrigger(text.slice(leading(text, model).chars, pos.column - 1))) ask(pos.lineNumber, 'word');
      });
    });

    // A cursor resting at the end of a line's indentation asks for its
    // stops, so Backspace and Tab can use them.
    ed.onDidChangeCursorPosition(function () {
      updateKey();
      if (prefetchTimer) clearTimeout(prefetchTimer);
      prefetchTimer = setTimeout(function () {
        prefetchTimer = null;
        if (!enabled() || currentStops() || applying) return;
        var sels = ed.getSelections();
        if (sels.length !== 1 || !sels[0].isEmpty()) return;
        var pos = sels[0].getPosition(), model = ed.getModel(), text = model.getLineContent(pos.lineNumber);
        if (pos.lineNumber > 1 && pos.column === leading(text, model).chars + 1 && !latest.has(pos.lineNumber)) ask(pos.lineNumber, 'stops');
      }, PREFETCH_MS);
    });
    ed.onDidChangeModel(function () { stops = null; pending.clear(); latest.clear(); updateKey(); });

    // probe types p.steps one by one ({ type: text } as typing does, or
    // { key: "backspace" | "tab" | "undo" }), waits for Go's answers after
    // each, and reports the text after each step and the counters (smoke
    // checks).
    function probe(p) {
      var steps = (p && p.steps) || [], out = [], i = 0;
      ed.focus();
      function settle(done) {
        var t0 = performance.now();
        (function wait() {
          if ((pending.size === 0 && !prefetchTimer) || performance.now() - t0 > SETTLE_MS) { done(); return; }
          setTimeout(wait, 5);
        })();
      }
      function next() {
        if (i >= steps.length) {
          app('alignProbe', { steps: out, text: ed.getModel().getValue(), stats: stats, whys: whys, enabled: enabled() });
          return;
        }
        var s = steps[i++];
        var before = { key: canStops.get() };
        if (s.type !== undefined) {
          ed.trigger('keyboard', 'type', { text: s.type });
        } else if (s.key === 'backspace' || s.key === 'tab') {
          // As the keybinding would: our command when its context holds.
          if (!(canStops.get() && moveToStop(s.key === 'tab' ? 1 : -1))) {
            ed.trigger('keyboard', s.key === 'tab' ? 'tab' : 'deleteLeft', null);
          }
        } else if (s.key === 'undo') {
          ed.getModel().undo();
        }
        settle(function () {
          var pos = ed.getPosition(), st = currentStops();
          out.push({
            text: ed.getModel().getValue(), line: pos.lineNumber, column: pos.column, stopsKey: before.key,
            stops: st ? st.stops : null,
          });
          next();
        });
      }
      settle(next);
    }

    return { onReply: onReply, probe: probe, stats: stats };
  };
})();
