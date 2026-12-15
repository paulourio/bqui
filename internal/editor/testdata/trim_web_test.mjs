import assert from 'node:assert/strict';
import { createEditorHarness } from './editor_harness.mjs';

const h = await createEditorHarness();
const { postedEnvs, recv, sendKey, typeInInsert } = h;
const model = () => h.ed.getModel();

function appsSince(idx) {
  return postedEnvs.slice(idx).filter(e => e.t === 'app');
}

// =========================================================================
// 1. Default enabled: flush with trim=true trims trailing spaces & tabs,
//    sends changed before flushed, preserves leading indent and undo stack.
// =========================================================================
recv('setText', {
  doc: 'doc-1',
  path: '/tmp/trim.sql',
  text: '  SELECT 1   \n\tFROM t\t \n   \nWHERE a = 1  ',
});
h.ed.setPosition({ lineNumber: 1, column: 14 }); // after trailing spaces

let mark = postedEnvs.length;
recv('flush', { id: 1, doc: 'doc-1', trim: true });

const wantTrimmed = '  SELECT 1\n\tFROM t\n\nWHERE a = 1';
assert.equal(model().getValue(), wantTrimmed, 'flush with trim=true trims all lines');
assert.equal(h.ed.getPosition().lineNumber, 1);
assert.equal(h.ed.getPosition().column, 11, 'cursor clamps to trimmed line end');

const msgs1 = appsSince(mark);
const changedIdx = msgs1.findIndex(e => e.m === 'changed');
const flushedIdx = msgs1.findIndex(e => e.m === 'flushed');
assert.ok(changedIdx >= 0 && flushedIdx > changedIdx, 'changed must be posted before flushed');
assert.equal(msgs1[flushedIdx].p.id, 1);

// Undo restores the original trailing spaces as one step.
model().undo();
assert.equal(
  model().getValue(),
  '  SELECT 1   \n\tFROM t\t \n   \nWHERE a = 1  ',
  'single undo restores trailing spaces',
);

// =========================================================================
// 2. Clean document makes zero edits (versionId unchanged).
// =========================================================================
recv('setText', { doc: 'doc-clean', path: '/tmp/clean.sql', text: 'SELECT 1\nFROM t\n' });
const vBefore = model().getVersionId();
mark = postedEnvs.length;
recv('flush', { id: 2, doc: 'doc-clean', trim: true });
assert.equal(model().getVersionId(), vBefore, 'clean doc must not be edited');
assert.ok(appsSince(mark).some(e => e.m === 'flushed' && e.p.id === 2), 'flushed still emitted');

// =========================================================================
// 3. Mismatched doc tag skips trim on flush and standalone trim message.
// =========================================================================
recv('setText', { doc: 'doc-a', path: '/tmp/a.sql', text: 'SELECT 1   ' });
recv('flush', { id: 3, doc: 'doc-other', trim: true });
assert.equal(model().getValue(), 'SELECT 1   ', 'mismatched doc on flush must not trim');
recv('trimTrailingWhitespace', { doc: 'doc-other' });
assert.equal(model().getValue(), 'SELECT 1   ', 'mismatched doc on standalone trim must not trim');

// Matching standalone trimTrailingWhitespace trims cleanly.
recv('trimTrailingWhitespace', { doc: 'doc-a' });
assert.equal(model().getValue(), 'SELECT 1', 'matching standalone trim trims trailing spaces');

// =========================================================================
// 4. setOptions bquiTrimTrailingWhitespace = false disables trimming; true restores it.
// =========================================================================
recv('setOptions', { bquiTrimTrailingWhitespace: false });
recv('setText', { doc: 'doc-off', path: '/tmp/off.sql', text: 'SELECT 1   \n' });
recv('flush', { id: 4, doc: 'doc-off', trim: true });
assert.equal(model().getValue(), 'SELECT 1   \n', 'disabled option skips trim on flush');
recv('trimTrailingWhitespace', { doc: 'doc-off' });
assert.equal(model().getValue(), 'SELECT 1   \n', 'disabled option skips standalone trim');

recv('setOptions', { bquiTrimTrailingWhitespace: true });
recv('flush', { id: 5, doc: 'doc-off', trim: true });
assert.equal(model().getValue(), 'SELECT 1\n', 're-enabling option restores trim on flush');

// =========================================================================
// 5. Locked (read-only) editor must not be mutated.
// =========================================================================
recv('setText', {
  doc: 'doc-ro',
  path: '/tmp/ro.sql',
  text: 'SELECT 1   \n',
  locked: true,
  lockMessage: 'read-only',
});
recv('flush', { id: 6, doc: 'doc-ro', trim: true });
assert.equal(model().getValue(), 'SELECT 1   \n', 'locked editor skips trim on flush');
recv('trimTrailingWhitespace', { doc: 'doc-ro' });
assert.equal(model().getValue(), 'SELECT 1   \n', 'locked editor skips standalone trim');

// Unlock for remaining tests.
recv('setLock', { doc: 'doc-ro', locked: false, message: '' });

// =========================================================================
// 6. Vim Normal mode: trimming clamps cursor to maxNormalCol (last char, not EOL).
//    Vim Insert mode: trimming while inserting does not break dot-repeat capture.
// =========================================================================
recv('setOptions', { bquiVim: { editor: true, navigation: false, hintChars: 'asdfghjkl' } });
recv('setText', { doc: 'doc-vim', path: '/tmp/vim.sql', text: 'SELECT 1   \nFROM t  ' });
// Place cursor on last trailing space in Normal mode (col 11 = last char of 'SELECT 1   ').
h.ed.setPosition({ lineNumber: 1, column: 11 });
recv('flush', { id: 7, doc: 'doc-vim', trim: true });
assert.equal(model().getValue(), 'SELECT 1\nFROM t');
assert.equal(h.ed.getPosition().lineNumber, 1);
assert.equal(h.ed.getPosition().column, 8, 'Vim Normal cursor clamps onto last remaining char');

// Insert mode: type with trailing space, save (trim), type more, Esc, verify no crash and clean mode.
sendKey('a'); // append after '1'
typeInInsert('   ');
recv('flush', { id: 8, doc: 'doc-vim', trim: true });
assert.equal(model().getValue(), 'SELECT 1\nFROM t');
typeInInsert(' + 2');
sendKey('Escape');
assert.equal(model().getValue(), 'SELECT 1 + 2\nFROM t');
recv('setOptions', { bquiVim: { editor: false, navigation: false, hintChars: 'asdfghjkl' } });

// =========================================================================
// 7. Plain flush (without trim: true) never trims trailing spaces.
// =========================================================================
recv('setText', { doc: 'doc-plain', path: '/tmp/plain.sql', text: 'SELECT 9   \n' });
recv('flush', { id: 9 });
assert.equal(model().getValue(), 'SELECT 9   \n', 'plain flush must not trim');

console.log('trim_web_test.mjs: all assertions passed');
