// Monaco owns display, partial acceptance and the default Tab/Esc bindings.
window.bquiGhost = function (ed, state, postLsp, app, modelURI) {
  'use strict';

  // Go sends the configuration, with each source's context windows (in
  // code points) and how long an answer may take (applyGhostOptions).
  var config = { bqpls: 'automatic', ai: 'on_request', ai_source: 'compose', bqpls_delay: 150, ai_delay: 300, agent_delay: 1000,
    before: 32768, after: 8192, timeout: 20000 };
  var pending = null, sequence = 0;
  var asking = false;
  var empty = { items: [] };
  var register = monaco.languages.registerInlineCompletionsProvider;
  var registration;
  // The last AI answer at the cursor: its suggestions ({text, licenses},
  // what remains of each), the one showing (index) and whether ⌃\ asked
  // for it. It lives only while edits type exactly over the one showing;
  // partial accepts stay attached to the same model.
  var tail = null;

  function answerTail(model, pos, answer, explicit) {
    return { model: model, at: model.getOffsetAt(pos), items: answer.items, index: 0, explicit: explicit };
  }

  function showing(t) { return t.items[t.index]; }

  // The status bar names the suggestion showing after ⌃\ (x/y) until it
  // goes: announced says a position line is up.
  var announced = false;

  function announce() {
    announced = true;
    app('ghostHint', { hint: 'position', index: tail.index + 1, count: tail.items.length });
  }

  function drop() {
    tail = null;
    if (!announced) return;
    announced = false;
    app('ghostHint', { hint: 'clear' });
  }

  function cancel() {
    if (!pending) return;
    var req = pending;
    pending = null;
    clearTimeout(req.timer);
    if (req.cancel) req.cancel();
    req.resolve(null);
  }

  function reply(id, result) {
    if (!pending || pending.id !== id) return;
    var req = pending;
    pending = null;
    clearTimeout(req.timer);
    req.resolve(result);
  }

  function waitFor(id, send, stop, ms) {
    return new Promise(function (resolve) {
      pending = { id: id, resolve: resolve, cancel: stop, timer: setTimeout(cancel, ms) };
      send();
    });
  }

  function available(model, pos) {
    if (state.quiet || (state.vim && !state.vim.inserting()) || ed.getOption(monaco.editor.EditorOption.readOnly) || !ed.hasTextFocus() || model !== ed.getModel() ||
        !pos.equals(ed.getPosition()) || ed.getSelections().length !== 1 || !ed.getSelection().isEmpty()) return false;
    // These editor-scoped keys also guard Monaco's own keybindings.
    var keys = ed._contextKeyService;
    return !keys.getContextKeyValue('suggestWidgetVisible') && !keys.getContextKeyValue('inSnippetMode') &&
      !(state.compose && state.compose.busyAt(pos));
  }

  function local(id, model, pos) {
    return waitFor(id, function () {
      postLsp({ jsonrpc: '2.0', id: id, method: 'textDocument/inlineCompletion', params: {
        textDocument: { uri: modelURI(model) }, position: { line: pos.lineNumber - 1, character: pos.column - 1 },
        context: { triggerKind: 2 },
      } });
    }, function () { postLsp({ jsonrpc: '2.0', method: '$/cancelRequest', params: { id: id } }); }, 2000);
  }

  function ai(id, model, pos, explicit) {
    // Read only the surrounding window, even for a multi-megabyte query.
    // A Unicode code point occupies at most two Monaco UTF-16 units.
    var at = model.getOffsetAt(pos);
    var start = model.getPositionAt(Math.max(0, at - 2 * config.before)), end = model.getPositionAt(at + 2 * config.after);
    var before = Array.from(model.getValueInRange(monaco.Range.fromPositions(start, pos))).slice(-config.before).join('');
    var after = Array.from(model.getValueInRange(monaco.Range.fromPositions(pos, end))).slice(0, config.after).join('');
    return waitFor(id, function () {
      app('ghostAI', { id: id, uri: modelURI(model), version: model.getVersionId(), explicit: explicit,
        position: { line: pos.lineNumber - 1, character: pos.column - 1 },
        before: before, after: after, filename: model.uri.path.split('/').pop() });
    }, function () { app('ghostCancel', { id: id }); }, config.timeout + 250);
  }

  // The automatic pause before asking the source in use: longer for the
  // agent, whose requests spend credits.
  function aiDelay(c) { return c.ai_source === 'kiro_api' ? c.ai_delay : c.agent_delay; }

  // ai 'off' hides all ghost text, bqpls' included.
  async function provide(model, pos, context, token) {
    if (config.ai === 'off' || token.isCancellationRequested || context.selectedSuggestionInfo || !available(model, pos)) return empty;
    var range = monaco.Range.fromPositions(pos, pos);
    if (tail && tail.model === model && tail.at === model.getOffsetAt(pos)) return suggestion(range, showing(tail));
    if (asking) return empty;
    cancel();
    var beganAt = performance.now();
    var serial = ++sequence, version = model.getVersionId(), doc = state.doc;
    function current() {
      return sequence === serial && !token.isCancellationRequested && model.getVersionId() === version &&
        state.doc === doc && available(model, pos);
    }
    var listener = token.onCancellationRequested(function () { if (sequence === serial) cancel(); });
    try {
      if (config.bqpls === 'automatic') {
        var result = await local('ghost:' + serial, model, pos);
        if (!current() || !result) return empty;
        if (result.items.length) return { items: result.items.map(function (item) {
          return { range: range, insertText: item.insertText };
        }) };
      }
      if (config.ai !== 'automatic') return empty;
      // Monaco already waited for the provider debounce before invoking us.
      var remaining = aiDelay(config) - provider.debounceDelayMs - (performance.now() - beganAt);
      if (remaining > 0) {
        await new Promise(function (resolve) {
          pending = { id: serial, resolve: resolve, timer: setTimeout(function () { reply(serial, null); }, remaining) };
        });
      }
      if (!current()) return empty;
      var sentAt = performance.now();
      var answer = await ai(serial, model, pos, false);
      if (!answered(answer, version, sentAt) || !current()) return empty;
      tail = answerTail(model, pos, answer, false);
      return suggestion(range, showing(tail));
    } finally { listener.dispose(); }
  }

  // answered reports an AI answer with suggestions for this version,
  // in time.
  function answered(answer, version, sentAt) {
    return answer && answer.version === version && answer.items && answer.items.length > 0 &&
      performance.now() - sentAt <= config.timeout;
  }

  function suggestion(range, shown) {
    var item = { range: range, insertText: shown.text };
    if (shown.licenses && shown.licenses.length) item.warning = { message: 'License: ' + shown.licenses.join(', ') };
    return { enableForwardStability: true, items: [item] };
  }

  var provider = {
    debounceDelayMs: config.bqpls_delay,
    provideInlineCompletions: provide,
    disposeInlineCompletions: function () {},
  };
  registration = register('sql', provider);

  function invalidate() { asking = false; ++sequence; cancel(); }
  ed.onDidChangeModel(function () { drop(); invalidate(); });
  // Typing over the suggestion showing keeps what remains of it, and of
  // the other suggestions that start the same way.
  ed.onDidChangeModelContent(function (event) {
    invalidate();
    if (!tail) return;
    var change = event.changes[0], shown = showing(tail);
    if (event.changes.length !== 1 || change.rangeOffset !== tail.at || change.rangeLength ||
        !change.text || !shown.text.startsWith(change.text) || change.text === shown.text) {
      drop();
      return;
    }
    var n = change.text.length;
    tail.at += n;
    tail.items = tail.items.filter(function (it) {
      return it === shown || (it.text.startsWith(change.text) && it.text !== change.text);
    }).map(function (it) {
      var rest = { text: it.text.slice(n), licenses: it.licenses };
      if (it === shown) shown = rest;
      return rest;
    });
    tail.index = tail.items.indexOf(shown);
    if (announced) announce();
  });
  ed.onDidChangeCursorSelection(function () {
    invalidate();
    if (tail && tail.at !== ed.getModel().getOffsetAt(ed.getPosition())) drop();
  });
  ed.onDidBlurEditorText(function () { invalidate(); drop(); });
  ed.onKeyDown(function (e) {
    if (e.keyCode === monaco.KeyCode.Escape) { invalidate(); drop(); }
  });
  ed.addCommand(monaco.KeyMod.CtrlCmd | monaco.KeyCode.DownArrow, function () {
    ed.trigger('keyboard', 'editor.action.inlineSuggest.acceptNextLine', {});
  }, 'editorTextFocus && inlineSuggestionVisible && cursorBeforeGhostText && !suggestWidgetVisible && !inSnippetMode');
  // reshow replaces the ghost text with the suggestion tail shows.
  function reshow() {
    ed.trigger('keyboard', 'editor.action.inlineSuggest.hide', {});
    return ed.getAction('editor.action.inlineSuggest.trigger').run();
  }

  ed.addAction({
    // Run by the bqui.askGhostText command (⌃\ by default), which the
    // keymap binds; a Monaco key binding here would be out of its reach.
    // With the completion list open it only says to close the list (Esc)
    // first. Over an AI suggestion it shows the next one, wrapping around;
    // otherwise it asks the AI source for alternatives at the cursor. The
    // status bar names the suggestion showing, as x/y.
    id: 'bqui.askGhostText', label: 'Ask for AI Completion',
    precondition: 'editorTextFocus && !editorHasSelection && !inSnippetMode',
    run: async function () {
      var model = ed.getModel(), pos = ed.getPosition();
      if (config.ai === 'off') return;
      if (ed._contextKeyService.getContextKeyValue('suggestWidgetVisible')) {
        app('ghostHint', { hint: 'list' });
        return;
      }
      if (!available(model, pos)) return;
      if (tail && tail.model === model && tail.at === model.getOffsetAt(pos) &&
          (tail.items.length > 1 || tail.explicit)) {
        if (tail.items.length > 1) {
          tail.index = (tail.index + 1) % tail.items.length;
          await reshow();
        }
        if (tail) announce();
        return;
      }
      invalidate();
      drop();
      ed.trigger('keyboard', 'editor.action.inlineSuggest.hide', {});
      var serial = sequence, version = model.getVersionId(), doc = state.doc, sentAt = performance.now();
      asking = true;
      try {
        var answer = await ai(serial, model, pos, true);
        if (sequence !== serial || !answered(answer, version, sentAt) ||
            state.doc !== doc || model.getVersionId() !== version || !available(model, pos)) return;
        tail = answerTail(model, pos, answer, true);
        await reshow();
        if (tail) announce();
      } finally { if (sequence === serial) asking = false; }
    },
  });

  return {
    reply: reply,
    leaving: function () {
      invalidate();
      drop();
      ed.trigger('bqui', 'editor.action.inlineSuggest.hide', {});
    },
    configure: function (next) {
      if (['ai', 'ai_source', 'bqpls', 'ai_delay', 'agent_delay', 'bqpls_delay', 'before', 'after', 'timeout'].every(function (k) {
        return config[k] === next[k];
      })) return;
      invalidate();
      drop();
      registration.dispose();
      config = next;
      provider.debounceDelayMs = next.bqpls === 'automatic' ? next.bqpls_delay : aiDelay(next);
      registration = register('sql', provider);
    },
  };
};
