import assert from 'node:assert/strict';
import fs from 'node:fs';
import vm from 'node:vm';

const code = fs.readFileSync(new URL('../web/bqui-settings.js', import.meta.url), 'utf8');
const posted = [];
let contentListener = null;
let altVer = 1;
let text = '';

const model = {
  getValue: () => text,
  setValue(v) {
    text = v;
    altVer += 1;
  },
  getAlternativeVersionId: () => altVer,
  getLineCount: () => Math.max(1, text.split('\n').length),
  getLineMaxColumn: () => 10,
  getLanguageId: () => 'toml',
};

const ed = {
  getModel: () => model,
  getValue: () => text,
  getPosition: () => ({ lineNumber: 1, column: 1 }),
  setPosition() {},
  revealLineInCenter() {},
  updateOptions() {},
  addCommand() {},
  focus() {},
  onDidChangeModelContent(fn) {
    contentListener = fn;
  },
};

const sandbox = {
  console,
  setTimeout: () => 1,
  clearTimeout() {},
  Promise,
  document: {
    body: { style: {} },
    fonts: { load: () => Promise.resolve() },
    getElementById: () => ({ style: {} }),
  },
  window: null,
  monaco: {
    KeyMod: { CtrlCmd: 1 },
    KeyCode: { KeyS: 2 },
    MarkerSeverity: { Warning: 4, Error: 8 },
    languages: { register() {}, setMonarchTokensProvider() {}, setLanguageConfiguration() {} },
    editor: {
      defineTheme() {},
      setTheme() {},
      setModelMarkers() {},
      getModelMarkers: () => [],
      tokenize: () => [[{ type: 'namespace' }]],
      create: () => ed,
    },
  },
  require: Object.assign((_deps, cb) => cb(), { config() {} }),
};

sandbox.window = {
  webkit: {
    messageHandlers: {
      bquiSettings: {
        postMessage(raw) {
          posted.push(JSON.parse(raw));
        },
      },
    },
  },
  matchMedia: () => ({ matches: false, addEventListener() {} }),
  addEventListener() {},
};

vm.runInNewContext(code, sandbox);
await new Promise(r => setImmediate(r));

assert.ok(posted.some(m => m.m === 'ready'), 'settings page booted');
sandbox.window.bquiSettings.recv({ m: 'setText', p: { text: 'x = 1\n' } });
posted.length = 0;

// 1. Typing while save is in flight keeps dirty:true when saved(v1) arrives.
text = 'x = 2\n';
altVer += 1;
contentListener();
assert.deepEqual(posted.at(-1), { m: 'dirty', p: { dirty: true } });

sandbox.window.bquiSettings.recv({ m: 'save', p: {} });
const v1 = posted.at(-1).p.version;

text = 'x = 3\n';
altVer += 1;
contentListener();
posted.length = 0;

sandbox.window.bquiSettings.recv({ m: 'saved', p: { version: v1 } });
assert.deepEqual(posted, [{ m: 'dirty', p: { dirty: true, version: v1 } }]);

// 2. A late saved(inFlightVer) arriving AFTER setText (e.g. reloadTOML) must
// NOT overwrite cleanVersion or mark the freshly loaded clean buffer dirty.
sandbox.window.bquiSettings.recv({ m: 'save', p: {} });
const inFlightVer = posted.at(-1).p.version;

sandbox.window.bquiSettings.recv({ m: 'setText', p: { text: 'x = 100\n' } });
assert.deepEqual(posted.at(-1), { m: 'dirty', p: { dirty: false } });
posted.length = 0;

sandbox.window.bquiSettings.recv({ m: 'saved', p: { version: inFlightVer } });
assert.deepEqual(posted, [], 'stale saved from prior setText epoch must be ignored');

sandbox.window.bquiSettings.recv({ m: 'probe', p: {} });
assert.equal(posted.at(-1).p.dirty, false, 'buffer remains clean after late saved');

// 3. Repeated unacknowledged saves (e.g. TOML syntax errors or disk conflicts)
// stay bounded to SAVE_EPOCHS_MAX (64), and acknowledging a later save prunes
// all <= p.version entries.
let lastSavedVer = 0;
for (let i = 0; i < 150; i += 1) {
  text = `x = ${i}\n`;
  altVer += 1;
  contentListener();
  sandbox.window.bquiSettings.recv({ m: 'save', p: {} });
  lastSavedVer = posted.at(-1).p.version;
}
sandbox.window.bquiSettings.recv({ m: 'probe', p: {} });
assert.equal(posted.at(-1).p.saveEpochs, 64, 'saveEpochs bounded to SAVE_EPOCHS_MAX (64)');

// Add one newer unacknowledged save after lastSavedVer, then ack lastSavedVer:
// all <= lastSavedVer entries are pruned, leaving only the 1 newer entry.
text = 'x = 999\n';
altVer += 1;
contentListener();
sandbox.window.bquiSettings.recv({ m: 'save', p: {} });
const newestVer = posted.at(-1).p.version;

sandbox.window.bquiSettings.recv({ m: 'saved', p: { version: lastSavedVer } });
sandbox.window.bquiSettings.recv({ m: 'probe', p: {} });
assert.equal(posted.at(-1).p.saveEpochs, 1, 'saved(v) prunes all entries with ver <= v');

sandbox.window.bquiSettings.recv({ m: 'saved', p: { version: newestVer } });
sandbox.window.bquiSettings.recv({ m: 'probe', p: {} });
assert.equal(posted.at(-1).p.saveEpochs, 0, 'final saved(newestVer) leaves 0 tracked epochs');
assert.equal(posted.at(-1).p.dirty, false, 'buffer clean after final save ack');
