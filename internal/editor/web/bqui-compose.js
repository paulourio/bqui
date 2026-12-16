// Compose: the inline AI edit box (docs/compose.md). bqui-editor.js calls
// window.bquiCompose(ctx) once Monaco is up, with ctx = { editor, monaco,
// app, state, takeFocus }, and routes Go's "compose" messages to recv.
//
// The box is a view zone, which reserves the space between lines, with an
// overlay widget drawn over it, as Monaco's own zone widgets do: a view
// zone's DOM gets no reliable input events. Go owns the agent, the prompt
// and the merge; the page owns the box, the edits and the review.
(function () {
  'use strict';

  var HISTORY_MAX = 50;         // instructions recalled with ↑, per launch
  var DRAFTS_MAX = 64;          // unsent drafts retained across documents (MRU)
  var STILL_WAITING_S = 10;     // "Still waiting…" after this long
  var REMOVED_MAX_LINES = 200;  // removed lines shown above a change
  var WIDGET_ID = 'bqui.compose';
  var INPUT_MAX_LINES = 6;      // the instruction grows to this, then scrolls
  var TABLES_MAX = 8;           // tables picked from table menus (compose.MaxPickedTables)
  var PLACEHOLDER = 'Ask for a change, or a question about the query (⇧⏎ for a new line)';

  window.bquiCompose = function (ctx) {
    var ed = ctx.editor, monaco = ctx.monaco, app = ctx.app, state = ctx.state;
    var takeFocus = typeof ctx.takeFocus === 'function' ? ctx.takeFocus : null;
    var nextId = 1, nextMerge = 1;
    var box = null;         // the open box, or null
    var drafts = new Map(); // doc → unsent instruction (MRU, capped at DRAFTS_MAX)
    var history = [];       // earlier instructions, newest last
    var applying = false;   // our own edits are under way

    function getDraft(doc) {
      if (!drafts.has(doc)) return '';
      var val = drafts.get(doc);
      drafts.delete(doc);
      drafts.set(doc, val);
      return val;
    }

    // readOnly reports whether the editor takes no edits (a locked file).
    function readOnly() { return !!ed.getOption(monaco.editor.EditorOption.readOnly); }

    function setDraft(doc, val) {
      if (!val) {
        drafts.delete(doc);
        return;
      }
      drafts.delete(doc);
      drafts.set(doc, val);
      while (drafts.size > DRAFTS_MAX) {
        drafts.delete(drafts.keys().next().value);
      }
    }
    // Timings for profiling (probe): renders of the box, and the apply of
    // a review (edits, decorations, removed-line zones).
    var perf = { renders: 0, renderMs: 0, renderMax: 0, applies: 0, applyMs: 0, applyMax: 0 };

    function timed(kind, fn) {
      var t0 = performance.now();
      try { return fn(); } finally {
        var d = performance.now() - t0;
        perf[kind === 'apply' ? 'applies' : 'renders'] += 1;
        perf[kind + 'Ms'] += d;
        if (d > perf[kind + 'Max']) perf[kind + 'Max'] = d;
      }
    }

    function el(tag, cls, text) {
      var n = document.createElement(tag);
      if (cls) n.className = cls;
      if (text !== undefined) n.textContent = text;
      return n;
    }

    function button(label, fn, primary) {
      var b = el('button', 'bqui-compose-btn' + (primary ? ' primary' : ''), label);
      b.addEventListener('click', function (e) { e.preventDefault(); e.stopPropagation(); fn(); });
      return b;
    }

    function send(msg) { app('compose', msg); }

    // modelURI names the document as Monaco's LSP client does, unencoded
    // and lowercased, so bqpls finds it (bqui-editor.js modelURI).
    function modelURI() { return ed.getModel().uri.toString(true).toLowerCase(); }

    // ---- layout -------------------------------------------------------

    function mount(b) {
      var node = el('div', 'bqui-compose');
      node.setAttribute('role', 'dialog');
      node.setAttribute('aria-label', 'Compose');
      // Keys and clicks inside the box are the box's: Monaco must not see
      // them (Esc would close its widgets, a click would move the cursor).
      ['keydown', 'keypress', 'keyup', 'mousedown', 'pointerdown', 'wheel'].forEach(function (t) {
        node.addEventListener(t, function (e) { e.stopPropagation(); }, false);
      });
      // A text area: ⏎ sends, ⇧⏎ starts a new line, and it grows with the
      // text up to INPUT_MAX_LINES, then scrolls.
      var input = el('textarea', 'bqui-compose-input');
      input.rows = 1;
      input.placeholder = PLACEHOLDER;
      input.setAttribute('aria-label', 'Compose instruction');
      input.addEventListener('keydown', function (e) { onKey(b, e); });
      input.addEventListener('input', function () { grow(b); });
      b.node = node;
      b.input = input;
      b.widget = {
        getId: function () { return WIDGET_ID; },
        getDomNode: function () { return node; },
        getPosition: function () { return null; },
      };
      ed.addOverlayWidget(b.widget);
      setAnchor(b, b.line);
      var zone = el('div');
      ed.changeViewZones(function (acc) {
        b.zone = {
          afterLineNumber: b.line,
          heightInPx: 64,
          domNode: zone,
          onDomNodeTop: function (top) { node.style.top = top + 'px'; },
        };
        b.zoneId = acc.addZone(b.zone);
      });
      place(b);
      b.layoutSub = ed.onDidLayoutChange(function () { place(b); });
    }

    function unmount(b) {
      if (b.merge) b.merge.model = null;
      if (!b.node) return;
      if (b.timer) { clearInterval(b.timer); b.timer = null; }
      if (b.layoutSub) { b.layoutSub.dispose(); b.layoutSub = null; }
      ed.removeOverlayWidget(b.widget);
      ed.changeViewZones(function (acc) { acc.removeZone(b.zoneId); });
      b.line = anchorLine(b);
      ed.deltaDecorations([b.anchor], []);
      b.anchor = null;
      b.node = null;
    }

    // The box's line is tracked by a decoration, as Monaco moves the zone
    // with edits but re-reads afterLineNumber on every layoutZone: without
    // it, a box whose height changes after lines were added above it
    // would jump back to its old line number.
    function setAnchor(b, line) {
      var model = ed.getModel();
      line = Math.max(1, Math.min(line, model.getLineCount()));
      b.line = line;
      b.anchor = ed.deltaDecorations(b.anchor ? [b.anchor] : [], [{
        range: new monaco.Range(line, 1, line, model.getLineMaxColumn(line)),
        options: { stickiness: monaco.editor.TrackedRangeStickiness.NeverGrowsWhenTypingAtEdges },
      }])[0];
    }

    function anchorLine(b) {
      var r = b.anchor && ed.getModel().getDecorationRange(b.anchor);
      return r ? r.endLineNumber : b.line;
    }

    // boxTop is the box's offset from the top of the text, in pixels:
    // the bottom of its line plus the zones placed before it there (the
    // removed lines of a change on that line).
    function boxTop(b) {
      var top = ed.getBottomForLineNumber(anchorLine(b));
      var ws = ed.getWhitespaces();
      var mine = null;
      for (var i = 0; i < ws.length; i++) if (ws[i].id === b.zoneId) { mine = ws[i]; break; }
      for (var j = 0; mine && j < ws.length && ws[j] !== mine; j++) {
        if (ws[j].afterLineNumber === mine.afterLineNumber) top += ws[j].height;
      }
      return top;
    }

    // reveal scrolls a box that arrived with a result out of view back
    // into it: the box and its changes in the middle when both fit, else
    // the box alone. A box already in view stays where it is.
    function reveal(b) {
      if (!b.node || !b.zone) return;
      var top = boxTop(b), bottom = top + b.zone.heightInPx;
      var lo = top, hi = bottom;
      if (b.review && b.review.entries.length) {
        var model = ed.getModel();
        b.review.entries.forEach(function (en) {
          var r = model.getDecorationRange(en.deco);
          if (!r) return;
          lo = Math.min(lo, ed.getTopForLineNumber(r.startLineNumber, true));
          hi = Math.max(hi, ed.getBottomForLineNumber(r.endLineNumber));
        });
      }
      var h = ed.getLayoutInfo().height, st = ed.getScrollTop();
      if (hi - lo > h) { lo = top; hi = bottom; }
      if (lo >= st && hi <= st + h) return;
      ed.setScrollTop(Math.max(0, hi - lo > h ? lo : (lo + hi - h) / 2));
    }

    function place(b) {
      var li = ed.getLayoutInfo();
      b.node.style.left = li.contentLeft + 'px';
      b.node.style.width = Math.max(240, li.contentWidth - li.verticalScrollbarWidth - 24) + 'px';
    }

    // fit makes the zone as tall as the box, after the anchor's line.
    function fit(b) {
      var h = b.node.offsetHeight + 8;
      var line = anchorLine(b);
      if (b.zone && (Math.abs(h - b.zone.heightInPx) > 1 || line !== b.zone.afterLineNumber)) {
        b.zone.heightInPx = h;
        b.zone.afterLineNumber = line;
        b.line = line;
        ed.changeViewZones(function (acc) { acc.layoutZone(b.zoneId); });
      }
    }

    // ---- rendering ----------------------------------------------------

    function agentLine(b) {
      if (!b.agent) return b.error ? '' : 'Starting the agent…';
      return b.agent.name + (b.agent.model ? ' · ' + b.agent.model : '');
    }

    // agentStatus fills the status line while the user types: the agent,
    // and its model as a picker when the session offers more than one.
    // A model the agent lists per effort level (Go's ModelChoice.levels)
    // gets a second picker with only its levels. A switch takes effect
    // for this box's next request and becomes the default model (Go
    // saves it).
    function agentStatus(b, status) {
      var models = (b.agent && b.agent.models) || [];
      if (b.switching) {
        status.textContent = 'Switching to ' + modelTitle(b, b.switching) + '…';
        return;
      }
      var cur = currentModel(b);
      var levels = (cur && cur.levels) || [];
      if (models.length < 2 && levels.length < 2) {
        status.textContent = agentLine(b);
        return;
      }
      status.appendChild(document.createTextNode(b.agent.name + ' · '));
      var sel = el('select', 'bqui-compose-model');
      sel.setAttribute('aria-label', 'Compose model');
      sel.title = 'Model for this box and the next ones';
      models.forEach(function (mc) {
        var o = el('option', '', mc.name || mc.id);
        o.value = mc.id;
        if (mc === cur) o.selected = true;
        sel.appendChild(o);
      });
      sel.addEventListener('change', function () {
        var mc = models[sel.selectedIndex];
        switchModel(b, mc.levels && mc.levels.length ? levelPick(nearestLevel(mc.levels, currentEffort(b))) : { model: mc.id, effort: '' });
      });
      status.appendChild(sel);
      if (!levels.length) return;
      var lsel = el('select', 'bqui-compose-effort');
      lsel.setAttribute('aria-label', 'Compose effort');
      lsel.title = 'Reasoning effort: higher levels answer better and slower';
      var now = currentLevel(b);
      levels.forEach(function (l, i) {
        var o = el('option', '', l.name || l.effort);
        o.value = String(i);
        if (l === now) o.selected = true;
        lsel.appendChild(o);
      });
      lsel.addEventListener('change', function () { switchModel(b, levelPick(levels[lsel.selectedIndex])); });
      status.appendChild(document.createTextNode(' '));
      status.appendChild(lsel);
    }

    // A pick is what the box switches to: a model ID and, for a level, its
    // effort. Antigravity's levels have IDs of their own; Kiro's share the
    // model's ID and differ by effort (Go's Pick).
    function levelPick(l) { return { model: l.id, effort: l.effort || '' }; }

    // isLevel reports whether level l is the model id at effort ('' when
    // the agent reports no effort, as for Antigravity's levels).
    function isLevel(l, id, effort) { return l.id === id && (!effort || l.effort === effort); }

    // currentModel is the picker's entry holding the model in use.
    function currentModel(b) {
      var models = (b.agent && b.agent.models) || [];
      var id = b.agent ? b.agent.modelId : '';
      for (var i = 0; i < models.length; i++) {
        var mc = models[i];
        if (mc.id === id) return mc;
        for (var j = 0; mc.levels && j < mc.levels.length; j++) if (mc.levels[j].id === id) return mc;
      }
      return null;
    }

    // currentLevel is the level in use, or null for a model without levels.
    function currentLevel(b) {
      var mc = currentModel(b);
      for (var j = 0; mc && mc.levels && j < mc.levels.length; j++) {
        if (isLevel(mc.levels[j], b.agent.modelId, b.agent.effort)) return mc.levels[j];
      }
      return null;
    }

    // currentEffort is the effort of the model in use, '' without levels.
    function currentEffort(b) {
      var l = currentLevel(b);
      return l ? l.effort : '';
    }

    // nearestLevel mirrors Go's nearestLevel: effort, else the closest
    // level, the lower of two equally close; 'high' when effort is ''.
    // EFFORTS is Go's compose.Efforts (TestPageEfforts).
    var EFFORTS = ['none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max', 'ultra'];
    function effortRank(e) { var i = EFFORTS.indexOf(e); return i < 0 ? EFFORTS.length : i; }
    function nearestLevel(levels, effort) {
      var want = effortRank(effort || 'high');
      var best = levels[0];
      levels.forEach(function (l) {
        if (Math.abs(effortRank(l.effort) - want) < Math.abs(effortRank(best.effort) - want)) best = l;
      });
      return best;
    }

    function modelTitle(b, p) {
      var models = (b.agent && b.agent.models) || [];
      for (var i = 0; i < models.length; i++) {
        var mc = models[i];
        for (var j = 0; mc.levels && j < mc.levels.length; j++) {
          var l = mc.levels[j];
          if (isLevel(l, p.model, p.effort)) return (mc.name || mc.id) + ' (' + (l.name || l.effort) + ')';
        }
        if (mc.id === p.model) return mc.name || p.model;
      }
      return p.model;
    }

    // switchModel asks Go to switch the box to pick p ({model, effort}),
    // or to a model ID given alone (smoke checks).
    function switchModel(b, p) {
      if (typeof p === 'string') p = { model: p, effort: '' };
      if (!p || !p.model || !b.agent) return;
      var now = currentLevel(b);
      if (now ? isLevel(now, p.model, p.effort) && p.model === b.agent.modelId : p.model === b.agent.modelId) return;
      b.switching = p;
      send({ op: 'model', id: b.id, model: p.model, effort: p.effort || '' });
      render(b);
      focus(b, true);
    }

    // tableRow lists the tables picked from table menus; while the box
    // waits for an instruction each one can be removed.
    function tableRow(b) {
      var row = el('div', 'bqui-compose-tables', 'Tables: ');
      var editable = b.phase === 'typing' || b.phase === 'stopped';
      b.tables.forEach(function (t, i) {
        var chip = el('span', 'bqui-compose-table', t.label || t.ref);
        chip.title = t.ref;
        if (editable) {
          var x = el('button', 'bqui-compose-table-x', '×');
          x.setAttribute('aria-label', 'Remove ' + (t.label || t.ref));
          x.addEventListener('click', function (e) {
            e.preventDefault();
            e.stopPropagation();
            b.tables.splice(i, 1);
            render(b);
            focus(b, true);
          });
          chip.appendChild(x);
        }
        row.appendChild(chip);
      });
      return row;
    }

    function tableRefs(b) { return b.tables.map(function (t) { return t.ref; }); }

    // addTables adds tables picked from a table's menu to the box. They go
    // into the next request, so only a box waiting for an instruction (or
    // one whose agent could not start) takes them.
    function addTables(b, tables) {
      if (b.phase !== 'typing' && b.phase !== 'stopped') {
        b.blocked = 'Finish or close this Compose first, then compose with ' + (tables[0].label || tables[0].ref);
        render(b);
        return;
      }
      var added = false;
      tables.forEach(function (t) {
        if (!t || !t.ref) return;
        var dup = b.tables.some(function (x) { return x.ref.toLowerCase() === t.ref.toLowerCase(); });
        if (dup) return;
        if (b.tables.length >= TABLES_MAX) {
          b.blocked = 'A Compose box takes at most ' + TABLES_MAX + ' tables';
          return;
        }
        b.tables.push({ ref: t.ref, label: t.label || t.ref });
        added = true;
      });
      // bqui starts loading the new tables' schemas while the user types.
      if (added) send(withText({ op: 'tables', id: b.id, uri: modelURI(), tables: tableRefs(b) }));
      render(b);
    }

    function seconds(b) { return Math.max(0, Math.round((Date.now() - b.started) / 1000)); }

    function render(b) { timed('render', function () { renderBox(b); }); }

    function renderBox(b) {
      if (!b.node) return;
      var n = b.node;
      // Keep the input head mounted across typing/refining re-renders so
      // active typing, IME composition, and text selection are not dropped.
      var hadInput = document.activeElement === b.input;
      var selStart = hadInput ? b.input.selectionStart : 0;
      var selEnd = hadInput ? b.input.selectionEnd : 0;
      var selDir = hadInput ? b.input.selectionDirection : 'none';
      var hadButton = !hadInput && n.contains(document.activeElement);
      var keepHead = (b.phase === 'typing' || b.phase === 'refining') &&
        b.head && b.head.parentNode === n && b.input.parentNode === b.head;
      if (keepHead) {
        while (n.children.length > 1) n.removeChild(n.children[n.children.length - 1]);
        if (b.phase === 'typing') b.input.placeholder = placeholder(b);
      } else {
        n.textContent = '';
        b.head = null;
      }
      n.dataset.phase = b.phase;

      if (!keepHead) {
        var head = el('div', 'bqui-compose-head');
        head.appendChild(el('span', 'bqui-compose-mark', '✦'));
        if (b.phase === 'typing' || b.phase === 'refining') {
          if (b.phase === 'typing') b.input.placeholder = placeholder(b);
          head.appendChild(b.input);
          b.head = head;
        } else {
          head.appendChild(el('span', 'bqui-compose-instr', b.instruction));
          if (b.label && (b.phase === 'review' || b.phase === 'conflict')) head.appendChild(el('span', 'bqui-compose-label', b.label));
        }
        n.appendChild(head);
      }
      if (b.tables.length) n.appendChild(tableRow(b));

      if (b.notice && (b.phase === 'typing' || b.phase === 'refining')) {
        var nl = el('div', 'bqui-compose-notice', b.notice + '. ');
        nl.appendChild(button('OK', function () { b.notice = ''; render(b); focus(b, true); }));
        n.appendChild(nl);
      }
      if (b.warning) n.appendChild(el('div', 'bqui-compose-warning', '⚠ ' + b.warning));
      if (b.blocked) n.appendChild(el('div', 'bqui-compose-warning', b.blocked));

      var foot = el('div', 'bqui-compose-foot');
      var status = el('span', 'bqui-compose-status');
      var actions = el('span', 'bqui-compose-actions');
      foot.appendChild(status);
      foot.appendChild(actions);

      switch (b.phase) {
        case 'typing':
          agentStatus(b, status);
          actions.appendChild(button('Send ⏎', function () { submit(b); }, true));
          actions.appendChild(button('Close Esc', function () { close(b, true); }));
          break;
        case 'refining':
          // The change stays under review until a refinement is sent:
          // Back returns to it, Accept keeps it as it is.
          agentStatus(b, status);
          actions.appendChild(button('Send ⏎', function () { submit(b); }, true));
          actions.appendChild(button('Accept', function () { accept(b); }));
          actions.appendChild(button('Back Esc', function () { refineBack(b); }));
          break;
        case 'waiting': {
          var s = seconds(b);
          if (b.toolStatus) {
            status.textContent = '◌ ' + b.toolStatus + '   ' + s + ' s';
          } else {
            status.textContent = s >= STILL_WAITING_S
              ? '◌ Still waiting…  ' + s + ' s   Esc stops it; the editor stays usable'
              : '◌ Waiting for ' + agentLine(b) + '   ' + s + ' s';
          }
          actions.appendChild(button('Stop Esc', function () { stop(b); }));
          break;
        }
        case 'receiving':
          status.textContent = b.toolStatus
            ? '◌ ' + b.toolStatus + '   ' + seconds(b) + ' s'
            : '▸ ' + (b.label || 'Receiving') + ' · ' + b.bytes + ' chars   ' + seconds(b) + ' s';
          actions.appendChild(button('Stop Esc', function () { stop(b); }));
          if (b.tail) n.appendChild(el('pre', 'bqui-compose-preview', b.tail));
          break;
        case 'review':
          if (b.summary) n.appendChild(el('div', 'bqui-compose-summary', b.summary));
          if (b.parseError) n.appendChild(el('div', 'bqui-compose-warning', '⚠ Result doesn\'t parse: ' + b.parseError));
          if (b.dryRunPending) n.appendChild(el('div', 'bqui-compose-checking', 'Checking with BigQuery…'));
          if (b.dryRunError) n.appendChild(el('div', 'bqui-compose-warning', '⚠ BigQuery: ' + b.dryRunError));
          status.textContent = b.elapsed ? b.elapsed.toFixed(1) + ' s' : '';
          actions.appendChild(button('Accept ⌘⏎', function () { accept(b); }, true));
          if (b.dryRunError) actions.appendChild(button('Fix', function () { fixDryRun(b); }));
          actions.appendChild(button('Discard Esc', function () { discard(b); close(b, false); }));
          actions.appendChild(button('Refine…', function () { refineStart(b); }));
          break;
        case 'conflict':
          n.appendChild(el('div', 'bqui-compose-warning', '⚠ ' + b.conflict));
          actions.appendChild(button(b.deleted ? 'Insert here anyway' : 'Apply anyway', function () { applyAnyway(b); }, true));
          actions.appendChild(button('Retry with current text', function () { resend(b); }));
          actions.appendChild(button('Discard', function () { close(b, false); }));
          break;
        case 'asking':
          status.textContent = '? The agent has questions in the Compose window';
          actions.appendChild(button('Show', function () { showWindow(b); }, true));
          actions.appendChild(button('Cancel Esc', function () { cancelAsk(b); }));
          break;
        case 'answer':
          n.appendChild(el('div', 'bqui-compose-answer', b.answer));
          actions.appendChild(button('Close Esc', function () { close(b, false); }, true));
          break;
        case 'stopped':
          renderError(b, n, status, actions);
          break;
      }
      n.appendChild(foot);
      fit(b);
      if (hadInput && b.input.isConnected) {
        if (document.activeElement !== b.input) {
          restoreFocus(b, selStart, selEnd, selDir);
        }
      } else if (hadButton) {
        focus(b, false);
      }
    }

    // placeholder invites a new query on the picked table when the query
    // is still empty.
    function placeholder(b) {
      if (!b.tables.length || ed.getModel().getValue().trim()) return PLACEHOLDER;
      return 'Ask for a query on ' + b.tables[0].label + (b.tables.length > 1 ? ' and the other tables' : '') + ' (⇧⏎ for a new line)';
    }

    function renderError(b, n, status, actions) {
      var e = b.error || { text: 'Stopped', kind: 'request' };
      var warn = e.kind === 'nocli' || e.kind === 'auth' || e.kind === 'off';
      status.textContent = (warn ? '⚠ ' : '✕ ') + e.text;
      if (e.login) actions.appendChild(button('Copy command', function () { copy(e.login); }));
      if (e.kind !== 'off') actions.appendChild(button('Retry', function () { retry(b); }, true));
      (e.others || []).forEach(function (k) {
        actions.appendChild(button('Use ' + k, function () { useAgent(b, k); }));
      });
      if (e.reply) actions.appendChild(button('Show reply', function () { b.showDetails = !b.showDetails; render(b); }));
      if (e.details) actions.appendChild(button('Show details', function () { b.showDetails = !b.showDetails; render(b); }));
      actions.appendChild(button('Close', function () { close(b, true); }));
      if (b.showDetails && (e.details || e.reply)) {
        var pre = el('pre', 'bqui-compose-details', e.details || e.reply);
        n.appendChild(pre);
        n.appendChild(button('Copy details', function () { copy(e.details || e.reply); }));
      }
    }

    function copy(text) {
      var t = el('textarea');
      t.value = text;
      document.body.appendChild(t);
      t.select();
      try { document.execCommand('copy'); } catch (err) { console.warn('compose: copy', err); }
      document.body.removeChild(t);
      focus(box, true);
    }

    function focusTargetEl(b) {
      if (!b || !b.node || box !== b) return null;
      if (b.phase === 'typing' || b.phase === 'refining') return b.input;
      return b.node.querySelector('button.primary') || b.node.querySelector('button');
    }

    function focusEl(b, selStart, selEnd, selDir) {
      var t = focusTargetEl(b);
      if (!t || !t.isConnected) return;
      t.focus();
      if (t === b.input && typeof selStart === 'number') {
        var end = typeof selEnd === 'number' ? selEnd : selStart;
        if (selDir && selDir !== 'none') t.setSelectionRange(selStart, end, selDir);
        else t.setSelectionRange(selStart, end);
      }
    }

    function restoreFocus(b, selStart, selEnd, selDir) {
      if (!b || !b.node || !document.hasFocus()) return;
      focusEl(b, selStart, selEnd, selDir);
    }

    // focus moves DOM focus inside the box only when the user initiated it
    // or the webview still holds focus, always confirmed by Go's wantFocus
    // gate so WebKit never steals native AppKit firstResponder.
    function focus(b, userInitiated) {
      if (!b || !b.node) return;
      if (!userInitiated && !document.hasFocus()) return;
      if (takeFocus) takeFocus(function () { focusEl(b); });
      else focusEl(b);
    }

    function tick(b) {
      if (b.timer) clearInterval(b.timer);
      b.timer = setInterval(function () {
        if (b.phase !== 'waiting' && b.phase !== 'receiving') { clearInterval(b.timer); b.timer = null; return; }
        render(b);
      }, 1000);
    }

    // grow fits the instruction field to its text, up to INPUT_MAX_LINES.
    function grow(b) {
      var t = b.input;
      if (!t) return;
      var cs = getComputedStyle(t);
      var line = parseFloat(cs.lineHeight) || 18;
      var padding = parseFloat(cs.paddingTop) + parseFloat(cs.paddingBottom);
      var border = parseFloat(cs.borderTopWidth) + parseFloat(cs.borderBottomWidth);
      var max = line * INPUT_MAX_LINES + padding + border;
      t.style.height = 'auto';
      var want = t.scrollHeight + border; // scrollHeight holds the padding
      t.style.height = Math.min(want, max) + 'px';
      t.style.overflowY = want > max ? 'auto' : 'hidden';
      if (b.node) fit(b);
    }

    // setInput puts text in the instruction field and fits it.
    function setInput(b, text) {
      b.input.value = text;
      grow(b);
    }

    // ---- keys ---------------------------------------------------------

    function onKey(b, e) {
      if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
        e.preventDefault();
        submit(b);
      } else if (e.key === 'Escape') {
        e.preventDefault();
        if (b.phase === 'refining') { refineBack(b); return; }
        close(b, true);
      } else if (e.key === 'ArrowUp' && !b.input.value && history.length) {
        e.preventDefault();
        setInput(b, history[history.length - 1]);
      }
    }

    // Esc on the box's buttons, outside the input.
    function onBoxKey(e) {
      var b = box;
      if (!b || e.key !== 'Escape' || e.target === b.input) return;
      e.preventDefault();
      if (b.phase === 'waiting' || b.phase === 'receiving') { stop(b); return; }
      if (b.phase === 'review') { discard(b); close(b, false); return; }
      if (b.phase === 'refining') { refineBack(b); return; }
      if (b.phase === 'asking') { cancelAsk(b); return; }
      close(b, true);
    }

    // ---- actions ------------------------------------------------------

    // open shows the box below the cursor line, or below the selection,
    // and starts the CLI and session in Go so problems show while typing.
    // tables, from a table's menu ({ref, label}), go into the prompt with
    // their schemas; a box already open on the query takes them.
    function open(agent, tables) {
      if (readOnly()) {
        if (state.refuseLocked) state.refuseLocked('compose');
        return;
      }
      tables = tables || [];
      if (box && box.doc === state.doc && box.node) {
        if (tables.length) addTables(box, tables);
        focus(box, true);
        return;
      }
      if (box) close(box, true);
      var sel = ed.getSelection();
      var b = {
        id: nextId++, doc: state.doc, phase: 'typing', line: sel ? sel.endLineNumber : ed.getPosition().lineNumber,
        instruction: '', started: Date.now(), tables: [],
      };
      tables.slice(0, TABLES_MAX).forEach(function (t) {
        if (t && t.ref) b.tables.push({ ref: t.ref, label: t.label || t.ref });
      });
      box = b;
      mount(b);
      b.node.addEventListener('keydown', onBoxKey);
      setInput(b, getDraft(b.doc));
      render(b);
      focus(b, true);
      send(openMessage(b, agent));
    }

    function submit(b) {
      var text = b.input.value.trim();
      if (!text) { focus(b, true); return; }
      if (history[history.length - 1] !== text) {
        history.push(text);
        if (history.length > HISTORY_MAX) history.shift();
      }
      setDraft(b.doc, '');
      b.refineDraft = '';
      b.instruction = text;
      b.blocked = '';
      b.toolStatus = '';
      b.dryRunPending = false;
      b.dryRunError = '';
      b.started = Date.now();
      if (b.phase === 'refining') {
        discard(b);
        b.phase = 'waiting';
        send({ op: 'refine', id: b.id, instruction: text });
      } else {
        b.phase = 'waiting';
        send(sendMessage(b, text));
      }
      render(b);
      tick(b);
      focus(b, true);
    }

    // The text and cursor let bqui start fetching the schemas of the
    // tables near the cursor while the user types the instruction.
    function openMessage(b, agent) {
      return withText({ op: 'open', id: b.id, doc: b.doc, uri: modelURI(), agent: agent || '', tables: tableRefs(b) });
    }

    // withText adds the query text and the cursor offset to msg.
    function withText(msg) {
      var model = ed.getModel();
      msg.text = model.getValue();
      msg.cursor = model.getOffsetAt(ed.getPosition());
      return msg;
    }

    function sendMessage(b, text) {
      var model = ed.getModel();
      var sel = ed.getSelection();
      var msg = withText({ op: 'send', id: b.id, instruction: text, tables: tableRefs(b) });
      if (sel && !sel.isEmpty()) {
        msg.selStart = model.getOffsetAt(sel.getStartPosition());
        msg.selEnd = model.getOffsetAt(sel.getEndPosition());
      }
      return msg;
    }

    function resend(b) {
      b.phase = 'waiting';
      b.toolStatus = '';
      b.dryRunPending = false;
      b.dryRunError = '';
      b.started = Date.now();
      send(sendMessage(b, b.instruction));
      render(b);
      tick(b);
    }

    // fixDryRun sends BigQuery's dry-run rejection as a follow-up turn in the
    // same session, discarding the rejected edit first (as Refine submit does).
    function fixDryRun(b) {
      var errText = b.dryRunError || '';
      if (!errText) return;
      b.dryRunError = '';
      b.dryRunPending = false;
      b.toolStatus = '';
      b.blocked = '';
      discard(b);
      b.phase = 'waiting';
      b.started = Date.now();
      send({ op: 'fix', id: b.id, instruction: errText });
      render(b);
      tick(b);
      focus(b, true);
    }

    function stop(b) {
      b.merge = null;
      b.pendingMerge = false;
      send({ op: 'stop', id: b.id });
      b.phase = 'stopped';
      b.error = { text: 'Stopped', kind: 'request' };
      render(b);
      focus(b, true);
    }

    // retry resends a failed request with the current text; after a failed
    // start it starts the CLI again, with the instruction kept for Send.
    function retry(b) {
      var kind = b.error && b.error.kind;
      b.error = null;
      if ((kind === 'request' || kind === 'reply') && b.instruction) { resend(b); return; }
      send(withText({ op: 'retry', id: b.id, doc: b.doc, uri: modelURI(), agent: b.agentKey || '', tables: tableRefs(b) }));
      b.agent = null;
      b.phase = 'typing';
      if (b.instruction) setInput(b, b.instruction);
      render(b);
      focus(b, true);
    }

    function useAgent(b, key) {
      b.agentKey = key;
      b.agent = null;
      b.error = null;
      b.phase = 'typing';
      if (b.instruction) setInput(b, b.instruction);
      send(openMessage(b, key));
      render(b);
      focus(b, true);
    }

    function close(b, keepDraft) {
      if (!b) return;
      if (b.review) discard(b);
      if (keepDraft && (b.phase === 'typing') && b.input) setDraft(b.doc, b.input.value);
      send({ op: 'close', id: b.id });
      unmount(b);
      if (box === b) box = null;
      if (takeFocus) takeFocus();
      else ed.focus();
    }

    // showWindow asks Go for the Compose window, which grows out of the
    // box's frame (docs/compose.md, "When the agent asks").
    function showWindow(b) {
      var msg = { op: 'show', id: b.id };
      if (b.node && b.node.isConnected) {
        var r = b.node.getBoundingClientRect();
        msg.rect = { x: r.left, y: r.top, w: r.width, h: r.height };
      }
      send(msg);
    }

    // cancelAsk ends the conversation in the Compose window; Go answers
    // with resume, which puts the instruction back in the field.
    function cancelAsk(b) {
      send({ op: 'cancelAsk', id: b.id });
    }

    // refineStart asks for a follow-up instruction; the change stays
    // applied and under review until it is sent.
    function refineStart(b) {
      b.phase = 'refining';
      b.blocked = '';
      setInput(b, b.refineDraft || '');
      b.input.placeholder = 'Refine: what should change? (⇧⏎ for a new line)';
      render(b);
      focus(b, true);
    }

    // refineBack gives up refining: the box shows the review again, and
    // the unsent refinement comes back with the next Refine….
    function refineBack(b) {
      b.refineDraft = b.input.value;
      b.phase = 'review';
      b.blocked = '';
      render(b);
      focus(b, true);
    }

    // ---- review -------------------------------------------------------

    // lineRange is the range of Go's lines [line, line+count) in the model:
    // whole lines with their newline, or up to the end of the text.
    function lineRange(model, line, count) {
      var last = model.getLineCount();
      var start = { lineNumber: Math.min(line + 1, last), column: 1 };
      if (line + 1 > last) start = { lineNumber: last, column: model.getLineMaxColumn(last) };
      var endLine = line + count + 1;
      var end = endLine <= last ? { lineNumber: endLine, column: 1 } : { lineNumber: last, column: model.getLineMaxColumn(last) };
      return monaco.Range.fromPositions(start, end);
    }

    // apply makes the changes as one undo step, then marks each one: added
    // text in green, the removed lines above it in red.
    function apply(b, changes) { timed('apply', function () { applyChanges(b, changes); }); }

    function addedLines(text) {
      return (text.match(/\n/g) || []).length + (text && !text.endsWith('\n') ? 1 : 0);
    }

    // boxLineAfter is the box's line once Go's changes (in order, lines
    // 0-based) are made: a change above it shifts it, and a change on its
    // line, or inserted right below it, takes it under its last line, so
    // the box sits below the change it reviews.
    function boxLineAfter(line, changes) {
      var delta = 0;
      for (var i = 0; i < changes.length; i++) {
        var ch = changes[i], added = addedLines(ch.text || '');
        var first = ch.line + 1, last = ch.line + ch.oldLines;
        if ((first <= line && line <= last) || (ch.oldLines === 0 && first === line + 1)) {
          return Math.max(1, ch.line + delta + added);
        }
        if (last < line) delta += added - ch.oldLines;
      }
      return line + delta;
    }

    function applyChanges(b, changes) {
      var lineBefore = anchorLine(b);
      var model = ed.getModel();
      var eol = typeof model.getEOL === 'function' ? model.getEOL() : (model.getValue().indexOf('\r\n') >= 0 ? '\r\n' : '\n');
      var normChanges = changes.map(function (ch) {
        return {
          line: ch.line,
          oldLines: ch.oldLines,
          old: ch.old,
          text: (ch.text || '').replace(/\r\n|\r|\n/g, eol),
        };
      });
      var edits = normChanges.map(function (ch) {
        return { range: lineRange(model, ch.line, ch.oldLines), text: ch.text, forceMoveMarkers: true };
      });
      // Where each change starts and how much it replaces, before the
      // edits: its text is then found by offset, not by line, which also
      // holds after a last line without a line break. Go starts a change
      // after such a line with one; it is painted from the line it adds.
      var lineCount = model.getLineCount();
      var spans = edits.map(function (e, i) {
        var s = model.getOffsetAt(e.range.getStartPosition());
        var afterLast = normChanges[i].oldLines === 0 && normChanges[i].line >= lineCount && normChanges[i].text.indexOf(eol) === 0;
        return { start: s, len: model.getOffsetAt(e.range.getEndPosition()) - s, skip: afterLast ? eol.length : 0 };
      });
      applying = true;
      ed.pushUndoStop();
      ed.executeEdits('bqui-compose', edits);
      ed.pushUndoStop();
      applying = false;

      var entries = [];
      var delta = 0, shift = 0;
      normChanges.forEach(function (ch, i) {
        var startLine = ch.line + delta;
        var startOff = spans[i].start + shift;
        shift += ch.text.length - spans[i].len;
        var range = monaco.Range.fromPositions(model.getPositionAt(startOff), model.getPositionAt(startOff + ch.text.length));
        var added = addedLines(ch.text.slice(spans[i].skip));
        delta += added - ch.oldLines;
        entries.push({ old: ch.old, text: ch.text, range: range, skip: spans[i].skip, startLine: startLine });
      });

      // Two decorations per change: one tracks the exact text, newline
      // included, for Discard; the other paints its lines (paintDecoration).
      var decos = [];
      entries.forEach(function (en) {
        decos.push({ range: en.range, options: { stickiness: changeStickiness(en) } });
        decos.push(paintDecoration(en, model, en.range));
      });
      var ids = ed.deltaDecorations([], decos);
      entries.forEach(function (en, i) { en.deco = ids[2 * i]; en.paint = ids[2 * i + 1]; });

      ed.changeViewZones(function (acc) {
        entries.forEach(function (en) { addRemovedZone(acc, en, en.startLine); });
      });

      // The line break a change after an unterminated last line starts
      // with ends that line; it adds no line of its own.
      setAnchor(b, boxLineAfter(lineBefore, normChanges.map(function (ch, i) {
        return { line: ch.line, oldLines: ch.oldLines, text: ch.text.slice(spans[i].skip) };
      })));
      b.review = { entries: entries, lineBefore: lineBefore, lineAfter: b.line };
    }

    // changeStickiness keeps a change's tracked range from growing as the
    // user types at its edges. A change that only deletes has an empty
    // range; it keeps its place before text typed there, so Discard puts
    // the lines back where they were.
    function changeStickiness(en) {
      return en.text === '' ? monaco.editor.TrackedRangeStickiness.GrowsOnlyWhenTypingBefore
        : monaco.editor.TrackedRangeStickiness.NeverGrowsWhenTypingAtEdges;
    }

    // paintDecoration paints the lines of a change whose text is at range,
    // from after the line break it starts with past an unterminated last
    // line (en.skip), without the line after a final newline.
    function paintDecoration(en, model, range) {
      var from = model.getPositionAt(model.getOffsetAt(range.getStartPosition()) + en.skip);
      var paint = monaco.Range.fromPositions(from, range.getEndPosition());
      if (paint.endColumn === 1 && paint.endLineNumber > paint.startLineNumber) {
        paint = new monaco.Range(paint.startLineNumber, 1, paint.endLineNumber - 1, model.getLineMaxColumn(paint.endLineNumber - 1));
      }
      return { range: paint, options: { className: 'bqui-compose-added', isWholeLine: en.text !== '', stickiness: changeStickiness(en) } };
    }

    // addRemovedZone shows the lines a change removed, in red, below
    // afterLine.
    function addRemovedZone(acc, en, afterLine) {
      if (!en.old) return;
      var lines = en.old.replace(/\r?\n$/, '').split(/\r?\n/);
      var shown = lines.slice(0, REMOVED_MAX_LINES);
      var dom = el('div', 'bqui-compose-removed');
      var fi = ed.getOption(monaco.editor.EditorOption.fontInfo);
      dom.style.fontFamily = fi.fontFamily;
      dom.style.fontSize = fi.fontSize + 'px';
      dom.style.lineHeight = fi.lineHeight + 'px';
      shown.forEach(function (l) { dom.appendChild(el('div', 'bqui-compose-removed-line', l || ' ')); });
      if (lines.length > shown.length) dom.appendChild(el('div', 'bqui-compose-removed-more', '… ' + (lines.length - shown.length) + ' more lines'));
      en.zone = acc.addZone({ afterLineNumber: afterLine, heightInLines: shown.length + (lines.length > shown.length ? 1 : 0), domNode: dom });
    }

    // realign finds the AI's text of a change whose tracked range shrank:
    // a deletion at its edge (its own line break) shrinks the range, and
    // the undo puts the text back outside it, since the range never grows
    // at its edges. It returns the range of en.text starting where the
    // tracked range starts or ending where it ends, or null. It runs only
    // for an undo or redo: after the user's own edit, matching text next
    // to the range may be the user's (a blank line after a change ending
    // in a line break).
    function realign(en, model, r) {
      var len = en.text.length;
      var s = model.getOffsetAt(r.getStartPosition()), e = model.getOffsetAt(r.getEndPosition());
      if (e - s >= len) return null;
      var starts = [s, e - len];
      for (var i = 0; i < starts.length; i++) {
        if (starts[i] < 0 || starts[i] + len > model.getValueLength()) continue;
        var cand = monaco.Range.fromPositions(model.getPositionAt(starts[i]), model.getPositionAt(starts[i] + len));
        if (model.getValueInRange(cand) === en.text) return cand;
      }
      return null;
    }

    // hideMarks takes a change's paint and removed lines away; its tracked
    // range stays, so the marks can come back.
    function hideMarks(en) {
      if (en.paint) ed.deltaDecorations([en.paint], []);
      en.paint = null;
      if (en.zone) {
        var zone = en.zone;
        ed.changeViewZones(function (acc) { acc.removeZone(zone); });
      }
      en.zone = null;
    }

    // showMarks paints a change at its tracked range again, with its
    // removed lines above it.
    function showMarks(en, model, range) {
      en.paint = ed.deltaDecorations([], [paintDecoration(en, model, range)])[0];
      var paint = model.getDecorationRange(en.paint) || range;
      ed.changeViewZones(function (acc) { addRemovedZone(acc, en, Math.max(0, paint.startLineNumber - 1)); });
    }

    function clearMarks(b, entries) {
      var ids = [];
      entries.forEach(function (en) { ids.push(en.deco); if (en.paint) ids.push(en.paint); });
      ed.deltaDecorations(ids, []);
      ed.changeViewZones(function (acc) {
        entries.forEach(function (en) { if (en.zone) acc.removeZone(en.zone); });
      });
    }

    // reviewEdits are the edits that revert the changes still under
    // review, located through their tracked decorations.
    function reviewEdits(b, model) {
      return b.review.entries.filter(function (en) { return !en.kept; })
        .map(function (en) { return { range: model.getDecorationRange(en.deco), text: en.old }; })
        .filter(function (e) { return e.range; });
    }

    // textWithoutReview is the shown text as Discard would leave it, or
    // null when no review is open on it. While a review is open the page
    // reports this text to Go, so a change still under review is never
    // saved.
    function textWithoutReview() {
      var b = box;
      if (!b || !b.review || b.doc !== state.doc) return null;
      var model = ed.getModel(), text = model.getValue(), eol = model.getEOL();
      reviewEdits(b, model).map(function (e) {
        return {
          start: model.getOffsetAt(e.range.getStartPosition()),
          end: model.getOffsetAt(e.range.getEndPosition()),
          text: (e.text || '').replace(/\r\n|\r|\n/g, eol),
        };
      }).sort(function (x, y) { return y.start - x.start; }).forEach(function (e) {
        text = text.slice(0, e.start) + e.text + text.slice(e.end);
      });
      return text;
    }

    // reviewEnded reports the text once a review ends: Go holds the text
    // without the review's changes, and Accept changes no text itself.
    function reviewEnded() {
      if (state.reportChange) state.reportChange();
    }

    // discard reverts the changes still under review, so edits made
    // around them survive.
    function discard(b) {
      if (!b.review) return;
      var model = ed.getModel();
      var edits = reviewEdits(b, model);
      applying = true;
      if (edits.length) {
        ed.pushUndoStop();
        ed.executeEdits('bqui-compose', edits);
        ed.pushUndoStop();
      }
      applying = false;
      clearMarks(b, b.review.entries);
      if (b.node && anchorLine(b) === b.review.lineAfter) setAnchor(b, b.review.lineBefore);
      b.review = null;
      reviewEnded();
      send({ op: 'done', id: b.id });
    }

    function accept(b) {
      if (!b.review) return;
      clearMarks(b, b.review.entries);
      b.review = null;
      reviewEnded();
      ed.pushUndoStop();
      send({ op: 'done', id: b.id });
      close(b, false);
    }

    // Go computes edits against one version of one model. Keep the answer
    // in Go while the document is hidden, then merge against the new text.
    function requestMerge(b) {
      b.merge = null;
      b.pendingMerge = b.doc !== state.doc;
      if (b.pendingMerge) {
        app('composeStatus', { doc: b.doc, kind: 'ready' });
        return;
      }
      var model = ed.getModel();
      b.merge = { id: nextMerge++, model: model, version: model.getVersionId() };
      send({ op: 'merge', id: b.id, mergeId: b.merge.id, text: model.getValue() });
    }

    function currentMerge(b) {
      if (b.merge && b.doc === state.doc && ed.getModel() === b.merge.model &&
          b.merge.version === ed.getModel().getVersionId()) return true;
      requestMerge(b);
      return false;
    }

    function applyAnyway(b) {
      if (!b.merge || b.reviewId !== b.merge.id || !currentMerge(b)) return;
      b.merge = null;
      apply(b, b.forced || []);
      b.phase = 'review';
      render(b);
      focus(b, true);
    }

    // A change under review counts as accepted while its text differs
    // from what the AI wrote: typing inside it keeps it, with the typing,
    // and hides its marks; undoing back to the AI's text puts it under
    // review again, marks included. The review ends only by Accept,
    // Discard or closing the box. The tracked range never grows at its
    // edges, so an edit that only touches a change (typing on the line
    // below it, deleting the lines above it, Go appending after it)
    // leaves its text as it was and the change still under review.
    ed.onDidChangeModelContent(function (e) {
      var b = box;
      if (applying || !b || !b.review) return;
      var model = ed.getModel();
      b.review.entries.forEach(function (en) {
        var r = model.getDecorationRange(en.deco);
        var edited = !r || model.getValueInRange(r) !== en.text;
        var back = edited && r && e && (e.isUndoing || e.isRedoing) && realign(en, model, r);
        if (back) {
          en.deco = ed.deltaDecorations([en.deco], [{ range: back, options: { stickiness: changeStickiness(en) } }])[0];
          r = back;
          edited = false;
        }
        if (edited === !!en.kept) return;
        en.kept = edited;
        if (edited) hideMarks(en);
        else showMarks(en, model, r);
      });
    });

    // ---- messages from Go ---------------------------------------------

    function recv(m) {
      var b = box;
      if (!b || b.id !== m.id) {
        // A late message for a closed box: nothing to show.
        return;
      }
      switch (m.op) {
        case 'state':
          if (m.phase === 'ready') {
            b.agent = { key: m.agent, name: m.name, model: m.model, modelId: m.modelId || '', effort: m.effort || '', models: m.models || [] };
            b.switching = null;
            b.notice = m.notice || '';
            b.warning = m.warning || '';
            // A box whose CLI could not start is ready to type in now,
            // with the instruction it had.
            if (b.phase === 'stopped' && b.input) {
              b.phase = 'typing';
              b.error = null;
              if (b.instruction && !b.input.value) setInput(b, b.instruction);
            }
          } else if (m.phase === 'starting') {
            // A retry when bqui came back to the front.
            b.retries = (b.retries || 0) + 1;
            b.agent = null;
            b.error = null;
            if (b.phase === 'stopped') b.phase = 'typing';
          } else if (m.phase === 'waiting') {
            if (m.name) b.agent = Object.assign({}, b.agent, { name: m.name, model: m.model });
            if (b.phase !== 'stopped') b.phase = 'waiting';
            b.toolStatus = m.toolStatus || '';
          } else if (m.phase === 'receiving') {
            if (b.phase === 'stopped') return;
            b.phase = 'receiving';
            b.label = m.label;
            b.toolStatus = m.toolStatus || '';
            b.bytes = m.bytes || 0;
            b.tail = m.tail || '';
          } else if (m.phase === 'stopped') {
            b.merge = null;
            b.pendingMerge = false;
            if (b.review) discard(b);
            b.phase = 'stopped';
            b.toolStatus = '';
            b.dryRunPending = false;
            b.dryRunError = '';
            b.error = m.error;
            // A box whose query is not shown cannot say it failed.
            if (b.doc !== state.doc && m.error && m.error.text !== 'Stopped') {
              app('composeStatus', { doc: b.doc, kind: 'failed', text: m.error.text });
            }
          }
          break;
        case 'needText':
          b.label = m.label;
          requestMerge(b);
          return;
        case 'review':
          if (!b.merge || b.merge.id !== m.mergeId || !currentMerge(b)) return;
          b.reviewId = m.mergeId;
          b.label = m.label;
          b.summary = m.summary || '';
          b.parseError = m.parseError || '';
          b.toolStatus = '';
          b.dryRunPending = !!m.dryRunPending;
          b.dryRunError = m.dryRunError || '';
          b.elapsed = m.elapsed || 0;
          if (readOnly()) {
            // The file locked while the answer was coming (lock closes
            // the box of the shown query, so this is the defensive case).
            b.phase = 'stopped';
            b.error = { text: 'The query is read-only', kind: 'request' };
            send({ op: 'done', id: b.id });
          } else if (m.conflict) {
            b.phase = 'conflict';
            b.conflict = m.conflict;
            b.deleted = !!m.deleted;
            b.forced = m.forced || [];
          } else {
            b.merge = null;
            apply(b, m.changes || []);
            b.phase = 'review';
          }
          break;
        case 'dryRun':
          if (m.mergeId !== b.reviewId) return;
          if (b.phase !== 'review' && b.phase !== 'refining') return;
          b.dryRunPending = false;
          b.dryRunError = m.dryRunError || '';
          render(b);
          return;
        case 'answer':
          b.phase = 'answer';
          b.toolStatus = '';
          b.dryRunPending = false;
          b.dryRunError = '';
          b.answer = m.text || '';
          break;
        case 'asking':
          // The agent asked: the conversation moves to the Compose window.
          b.phase = 'asking';
          render(b);
          showWindow(b);
          return;
        case 'resume':
          // The Compose window was cancelled: back to typing, with the
          // instruction that led to the questions.
          b.phase = 'typing';
          b.error = null;
          b.label = '';
          setInput(b, m.text || b.instruction || '');
          break;
        case 'discarded':
          b.merge = null;
          b.pendingMerge = false;
          if (b.review) discard(b);
          b.phase = 'stopped';
          b.error = { text: m.text || 'Discarded', kind: 'request' };
          break;
      }
      render(b);
      if (m.op === 'review' || m.op === 'answer') reveal(b);
      if (m.op !== 'state' || m.phase === 'stopped') focus(b, false);
    }

    // ---- hooks for the editor -----------------------------------------

    // leaving is called before the editor shows another document: an
    // unreviewed change must never be saved with the query, so a review
    // is discarded; a running request goes on in the background.
    function leaving(nextDoc) {
      var b = box;
      if (!b || b.doc === nextDoc) return;
      if (b.review) { discard(b); b.phase = 'stopped'; b.error = { text: 'The review was discarded when you switched queries', kind: 'request' }; }
      if (b.phase === 'typing' && b.input) setDraft(b.doc, b.input.value);
      unmount(b);
    }

    // beforeSetPath is called before setPath flushes pending reports and swaps
    // the model to a new file URI: an active review is discarded on the old
    // model so unreviewed edits are never saved, and the box is unmounted
    // before showModel replaces the model.
    function beforeSetPath() {
      var b = box;
      if (!b || b.doc !== state.doc) return;
      if (b.review) {
        discard(b);
        b.phase = 'stopped';
        b.error = { text: 'The review was discarded when the file was renamed', kind: 'request' };
      }
      if (b.merge) {
        var curModel = ed.getModel();
        if (b.merge.model === curModel && b.merge.version === curModel.getVersionId()) {
          b.rebindMergeOnShown = true;
        } else {
          b.merge = null;
          b.pendingMerge = true;
        }
      }
      if (b.phase === 'typing' && b.input) setDraft(b.doc, b.input.value);
      unmount(b);
    }

    // lock is called before the shown query turns read-only: its box
    // closes, a change under review is discarded (Discard needs a
    // writable editor), and a typed instruction is kept as the draft.
    // No takeFocus: it can run inside setText.
    function lock() {
      var b = box;
      if (!b || b.doc !== state.doc) return;
      if (b.review) discard(b);
      if (b.phase === 'typing' && b.input) setDraft(b.doc, b.input.value);
      send({ op: 'close', id: b.id });
      unmount(b);
      box = null;
    }

    // shown is called after a document is shown: the box of that document
    // comes back, and a waiting answer is merged now.
    function shown() {
      var b = box;
      if (!b || b.doc !== state.doc || b.node) return;
      b.line = Math.min(b.line, ed.getModel().getLineCount());
      mount(b);
      b.node.addEventListener('keydown', onBoxKey);
      render(b);
      if (b.phase === 'typing' && b.input && !b.input.value) {
        var d = getDraft(b.doc);
        if (d) setInput(b, d);
      }
      if (b.phase === 'waiting' || b.phase === 'receiving') tick(b);
      if (b.rebindMergeOnShown) {
        b.rebindMergeOnShown = false;
        if (b.merge && b.merge.model === null) {
          var model = ed.getModel();
          b.merge.model = model;
          b.merge.version = model.getVersionId();
        }
      }
      if (b.pendingMerge) requestMerge(b);
    }

    // runGuard is asked before Run: ⌘⏎ in the box accepts a review or
    // sends the instruction; elsewhere, Run never executes an unreviewed
    // change. It returns true when it handled the run. fromKey is false
    // for a run from the app's queue, which only a review holds.
    function runGuard(fromKey) {
      var b = box;
      if (!b || !b.node) return false;
      var inBox = fromKey && document.hasFocus() && b.node.contains(document.activeElement);
      if (inBox && (b.phase === 'typing' || b.phase === 'refining')) { submit(b); return true; }
      if (b.phase === 'review') {
        if (inBox) accept(b);
        else {
          b.blocked = 'Accept (⌘⏎) or discard (Esc) the Compose change first';
          render(b);
          if (document.hasFocus()) focus(b, fromKey);
        }
        return true;
      }
      if (b.phase === 'refining') {
        b.blocked = 'Accept the Compose change, or go back (Esc) and discard it, first';
        render(b);
        if (document.hasFocus()) focus(b, fromKey);
        return true;
      }
      return false;
    }

    // probe reports the box for smoke checks.
    function probe() {
      var b = box;
      if (!b) return { open: false, text: ed.getModel().getValue(), perf: perf };
      return {
        perf: perf, open: !!b.node, id: b.id, phase: b.phase, agent: b.agent, error: b.error, label: b.label || '',
        summary: b.summary || '', review: b.review ? b.review.entries.length : 0, blocked: b.blocked || '',
        height: b.node ? b.node.offsetHeight : 0, focusInBox: !!(b.node && b.node.contains(document.activeElement)),
        inputHeight: b.input ? b.input.offsetHeight : 0, inputText: b.input ? b.input.value : '', doc: b.doc,
        retries: b.retries || 0, tables: tableRefs(b), placeholder: b.input ? b.input.placeholder : '',
        models: b.agent && b.agent.models ? b.agent.models.length : 0, modelId: b.agent ? b.agent.modelId || '' : '',
        switching: b.switching ? b.switching.model : '', warning: b.warning || '', efforts: effortOptions(b),
        toolStatus: b.toolStatus || '', dryRunPending: !!b.dryRunPending, dryRunError: b.dryRunError || '',
        text: ed.getModel().getValue(), line: b.node ? anchorLine(b) : b.line,
        // The box against the editor's viewport, by Monaco's layout and by
        // the DOM (the box is an overlay placed from its zone).
        boxTop: b.node ? boxTop(b) - ed.getScrollTop() : 0, viewHeight: ed.getLayoutInfo().height,
        domTop: b.node ? b.node.getBoundingClientRect().top - ed.getDomNode().getBoundingClientRect().top : 0,
      };
    }

    // effortOptions lists the box's level picker, the selected one marked
    // with ✓ (smoke checks).
    function effortOptions(b) {
      var sel = b.node && b.node.querySelector('.bqui-compose-effort');
      if (!sel) return [];
      return Array.prototype.map.call(sel.options, function (o) { return (o.selected ? '✓' : '') + o.textContent; });
    }

    // type puts text in the instruction field and sends it (smoke checks).
    function typeAndSend(text) {
      if (!box) open();
      if (!box) return; // refused: the query is read-only
      setInput(box, text);
      submit(box);
    }

    return {
      busyAt: function (position) {
        if (!box || box.doc !== state.doc || !box.node) return false;
        if (anchorLine(box) === position.lineNumber) return true;
        return !!box.review && box.review.entries.some(function (entry) {
          var range = !entry.kept && ed.getModel().getDecorationRange(entry.deco);
          return range && range.containsPosition(position);
        });
      },
      open: open, recv: recv, beforeSetPath: beforeSetPath, leaving: leaving, shown: shown, runGuard: runGuard, lock: lock,
      textWithoutReview: textWithoutReview,
      probe: probe, typeAndSend: typeAndSend,
      // openTables opens the box with tables picked from a table's menu.
      openTables: function (tables) { open('', tables); },
      // selectModel switches the box's model, as its picker does (smoke).
      selectModel: function (id) { if (box) switchModel(box, id); },
      typeText: function (text) { if (!box) open(); if (box) setInput(box, text); },
      accept: function () { if (box) accept(box); },
      discard: function () { if (box) { discard(box); close(box, false); } },
      fix: function () { if (box && box.phase === 'review' && box.dryRunError) fixDryRun(box); },
      // refine opens the refine field, with text when given; escape
      // presses Esc in the box's field, or on its first button when the
      // field is hidden or onButton is set.
      refine: function (text) { if (box && box.phase === 'review') { refineStart(box); if (text) setInput(box, text); } },
      escape: function (onButton) {
        if (!box || !box.node) return;
        var t = box.input.isConnected && !onButton ? box.input : box.node.querySelector('button');
        if (t) t.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }));
      },
      stop: function () { if (box) stop(box); },
      close: function () { if (box) close(box, true); },
    };
  };
})();
