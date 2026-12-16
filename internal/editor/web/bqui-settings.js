// bqui settings page: the TOML view of the Settings window. It hosts one
// Monaco editor without a language server; Go checks the text with
// bqconfig.CheckFile and sends the problems back as markers
// (internal/editor/settingspage.go).
//
// Messages to Go:   webkit.messageHandlers.bquiSettings.postMessage(JSON.stringify({m, p}))
// Messages from Go: window.bquiSettings.recv({m, p})
(function () {
  'use strict';

  var handler = window.webkit && window.webkit.messageHandlers && window.webkit.messageHandlers.bquiSettings;
  var FONT_FAMILY = '"bqui mono", ui-monospace, Menlo, monospace';
  var FONT_LOAD_TIMEOUT_MS = 3000;
  var CHECK_DEBOUNCE_MS = 300;
  var SAVE_EPOCHS_MAX = 64;
  var MARKER_OWNER = 'bqconfig';

  function post(m, p) {
    if (handler) handler.postMessage(JSON.stringify({ m: m, p: p === undefined ? null : p }));
  }

  function fmt(v) {
    if (v instanceof Error) return v.stack || v.message;
    if (typeof v === 'string') return v;
    try { return JSON.stringify(v); } catch (_) { return String(v); }
  }

  ['warn', 'error'].forEach(function (level) {
    var orig = console[level].bind(console);
    console[level] = function () {
      orig.apply(null, arguments);
      post('console', { level: level, msg: Array.prototype.map.call(arguments, fmt).join(' ') });
    };
  });
  window.addEventListener('error', function (e) { post('console', { level: 'error', msg: fmt(e.error || e.message) }); });

  var state = {
    editor: null,
    mode: 'system',
    // The version of the text Go last set or saved; the buffer is dirty
    // while the model's version differs. epoch increments on every setText so
    // an in-flight saved acknowledgement from before setText is ignored.
    cleanVersion: 0,
    epoch: 0,
    dirty: false,
    queue: [],
    checkTimer: 0,
  };
  var saveEpochs = new Map();

  // TOML for Monarch: table headers, keys, the four string kinds, numbers,
  // booleans, dates and comments. Token names follow the editor themes'
  // semantic token rules, so the theme colors them.
  var TOML = {
    defaultToken: '',
    tokenPostfix: '',
    tokenizer: {
      root: [
        [/^\s*\[\[[^\]]*\]\]/, 'namespace'],
        [/^\s*\[[^\]]*\]/, 'namespace'],
        [/#.*$/, 'comment'],
        [/^\s*[A-Za-z0-9_\-."']+(?=\s*=)/, 'property'],
        { include: '@value' },
      ],
      value: [
        [/"""/, 'string', '@mlBasic'],
        [/'''/, 'string', '@mlLiteral'],
        [/"([^"\\]|\\.)*"/, 'string'],
        [/'[^']*'/, 'string'],
        [/\b(true|false)\b/, 'keyword'],
        [/\d{4}-\d{2}-\d{2}([Tt ]\d{2}:\d{2}:\d{2}(\.\d+)?([Zz]|[+-]\d{2}:\d{2})?)?/, 'number'],
        [/[+-]?(inf|nan)\b/, 'number'],
        [/[+-]?(0x[0-9A-Fa-f_]+|0o[0-7_]+|0b[01_]+|\d[\d_]*(\.\d[\d_]*)?([eE][+-]?\d+)?)/, 'number'],
        [/[{}[\],=]/, 'delimiter'],
      ],
      mlBasic: [
        [/\\./, 'string'],
        [/"""/, 'string', '@pop'],
        [/./, 'string'],
      ],
      mlLiteral: [
        [/'''/, 'string', '@pop'],
        [/./, 'string'],
      ],
    },
  };

  function isDark() {
    return state.mode === 'dark' || (state.mode !== 'light' && window.matchMedia('(prefers-color-scheme: dark)').matches);
  }

  function applyTheme() {
    monaco.editor.setTheme(isDark() ? 'bqui-dark' : 'bqui-light');
  }

  function setMarkers(problems) {
    var model = state.editor.getModel();
    var markers = (problems || []).map(function (p) {
      var line = Math.max(1, Math.min(p.line || 1, model.getLineCount()));
      return {
        severity: p.warning ? monaco.MarkerSeverity.Warning : monaco.MarkerSeverity.Error,
        message: p.message,
        startLineNumber: line,
        startColumn: p.column || 1,
        endLineNumber: line,
        endColumn: model.getLineMaxColumn(line),
      };
    });
    monaco.editor.setModelMarkers(model, MARKER_OWNER, markers);
  }

  function reportDirty(savedVersion) {
    var dirty = state.editor.getModel().getAlternativeVersionId() !== state.cleanVersion;
    if (savedVersion || dirty !== state.dirty) {
      state.dirty = dirty;
      post('dirty', { dirty: dirty, version: savedVersion });
    }
  }

  function handle(m, p) {
    var ed = state.editor;
    switch (m) {
      case 'setText': {
        // p: { text, line? }: the file as saved; the buffer is clean.
        var model = ed.getModel();
        state.epoch += 1;
        saveEpochs.clear();
        if (model.getValue() !== p.text) model.setValue(p.text || '');
        state.cleanVersion = model.getAlternativeVersionId();
        reportDirty();
        if (p.line) {
          ed.setPosition({ lineNumber: p.line, column: 1 });
          ed.revealLineInCenter(p.line);
        }
        break;
      }
      case 'saved':
        // The text Go saved is the buffer's text at the time it was sent;
        // ignore stale acknowledgements from before a subsequent setText.
        if (saveEpochs.get(p.version) !== state.epoch) break;
        saveEpochs.forEach(function (_, ver) {
          if (ver <= p.version) saveEpochs.delete(ver);
        });
        state.cleanVersion = p.version;
        reportDirty(p.version);
        break;
      case 'markers':
        setMarkers(p.problems);
        break;
      case 'setTheme':
        if (p.light) monaco.editor.defineTheme('bqui-light', p.light);
        if (p.dark) monaco.editor.defineTheme('bqui-dark', p.dark);
        state.mode = p.mode || 'system';
        state.themed = true;
        applyTheme();
        if (p.fontSize) ed.updateOptions({ fontSize: p.fontSize, fontLigatures: p.ligatures !== false });
        var active = isDark() ? p.dark : p.light;
        document.body.style.background = (active && active.colors && active.colors['editor.background']) || '';
        post('themeApplied', { theme: isDark() ? 'bqui-dark' : 'bqui-light' });
        break;
      case 'save':
        save();
        break;
      case 'focus':
        ed.focus();
        break;
      case 'probe':
        // Smoke checks: the page's state as Go cannot see it.
        post('probe', {
          text: ed.getValue(), dirty: state.dirty, language: ed.getModel().getLanguageId(),
          markers: monaco.editor.getModelMarkers({ owner: MARKER_OWNER }).length,
          position: ed.getPosition().lineNumber,
          headerToken: monaco.editor.tokenize('[format]\nx = 1', 'toml')[0][0].type,
          theme: isDark() ? 'bqui-dark' : 'bqui-light', themed: state.themed,
          background: document.body.style.background,
          saveEpochs: saveEpochs.size,
        });
        break;
      default:
        console.warn('bqui settings: unknown message ' + m);
    }
  }

  function save() {
    var model = state.editor.getModel();
    var version = model.getAlternativeVersionId();
    if (saveEpochs.has(version)) {
      saveEpochs.delete(version);
    } else {
      while (saveEpochs.size >= SAVE_EPOCHS_MAX) {
        saveEpochs.delete(saveEpochs.keys().next().value);
      }
    }
    saveEpochs.set(version, state.epoch);
    post('save', { text: model.getValue(), version: version });
  }

  window.bquiSettings = {
    recv: function (msg) {
      if (!state.editor) { state.queue.push(msg); return; }
      try { handle(msg.m, msg.p || {}); } catch (err) { console.error('bqui settings: ' + msg.m, fmt(err)); }
    },
  };

  function boot() {
    monaco.languages.register({ id: 'toml', extensions: ['.toml'] });
    monaco.languages.setMonarchTokensProvider('toml', TOML);
    monaco.languages.setLanguageConfiguration('toml', {
      comments: { lineComment: '#' },
      brackets: [['[', ']'], ['{', '}']],
      autoClosingPairs: [{ open: '[', close: ']' }, { open: '{', close: '}' }, { open: '"', close: '"' }, { open: "'", close: "'" }],
    });
    monaco.editor.defineTheme('bqui-light', { base: 'vs', inherit: true, rules: [], colors: {} });
    monaco.editor.defineTheme('bqui-dark', { base: 'vs-dark', inherit: true, rules: [], colors: {} });

    var ed = monaco.editor.create(document.getElementById('editor'), {
      value: '', language: 'toml', automaticLayout: true, fontFamily: FONT_FAMILY,
      minimap: { enabled: false }, scrollBeyondLastLine: false, tabSize: 2, insertSpaces: true,
      renderWhitespace: 'selection', glyphMargin: false, contextmenu: true,
    });
    state.editor = ed;
    applyTheme();
    window.matchMedia('(prefers-color-scheme: dark)').addEventListener('change', applyTheme);

    ed.addCommand(monaco.KeyMod.CtrlCmd | monaco.KeyCode.KeyS, save);
    ed.onDidChangeModelContent(function () {
      reportDirty();
      clearTimeout(state.checkTimer);
      state.checkTimer = setTimeout(function () { post('check', { text: ed.getValue() }); }, CHECK_DEBOUNCE_MS);
    });

    var queued = state.queue;
    state.queue = [];
    queued.forEach(function (msg) { window.bquiSettings.recv(msg); });
    post('ready');
  }

  function loadFonts() {
    var load = Promise.all([
      document.fonts.load('400 13px "bqui mono"'),
      document.fonts.load('700 13px "bqui mono"'),
    ]);
    var timeout = new Promise(function (resolve) { setTimeout(resolve, FONT_LOAD_TIMEOUT_MS); });
    return Promise.race([load, timeout]).catch(function () {});
  }

  require.config({ paths: { vs: 'monaco/vs' } });
  require(['vs/editor/editor.main'], function () {
    loadFonts().then(boot).catch(function (err) {
      var el = document.getElementById('boot-error');
      el.style.display = 'block';
      el.textContent = 'The settings editor failed to start: ' + fmt(err);
      post('console', { level: 'error', msg: fmt(err) });
    });
  });
})();
