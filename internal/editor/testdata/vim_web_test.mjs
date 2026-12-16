import assert from 'node:assert/strict';
import {
  createEditorHarness,
  Range,
  Selection,
  KeyboardEventMock,
  hasLoneSurrogate,
} from './editor_harness.mjs';

const h = await createEditorHarness();
const {
  sandbox, editorDiv, contextKeys, postedEnvs, triggeredCommands, execCommands,
  currentOptions, keyDownListeners, cursorSelListeners,
  recv, sendKey, sendKeys, typeInInsert, submitBar, lastApp,
} = h;

// =========================================================================
// 1. Disabled control: zero cost, zero listeners, zero mode events
// =========================================================================
const baseKeyListeners = keyDownListeners.length;
const baseSelListeners = cursorSelListeners.length;
assert.equal(postedEnvs.filter(e => e.t === 'app' && e.m === 'vimMode').length, 0, 'disabled Vim must emit no vimMode');
assert.equal(editorDiv.querySelector('.bqui-vim-bar'), null, 'disabled Vim must create no DOM bar');
assert.equal(sendKey('j').defaultPrevented, false, 'disabled Vim must not intercept j');
assert.equal(sendKey('d').defaultPrevented, false, 'disabled Vim must not intercept d');

// =========================================================================
// 2. Live enable / disable & cursorStyle / cursorBlinking restoration + EOL clamp on enable
// =========================================================================
recv('setText', { doc: 'doc-1', path: '/tmp/q.sql', text: 'SELECT 1\nFROM t\n' });
h.ed.setPosition({ lineNumber: 1, column: 9 }); // Insert-style EOL before enabling Vim
recv('setOptions', { cursorStyle: 'underline', cursorBlinking: 'smooth' });
assert.equal(currentOptions.cursorStyle, 'underline');
assert.equal(currentOptions.cursorBlinking, 'smooth');

recv('setOptions', { bquiVim: { editor: true, navigation: false, hintChars: 'asdfghjkl' } });
assert.equal(currentOptions.cursorStyle, 'block', 'Normal mode uses block cursor');
assert.equal(currentOptions.cursorBlinking, 'solid', 'Normal mode uses steady cursor');
assert.deepEqual(lastApp('vimMode'), { mode: 'NORMAL', pending: '' });
assert.equal(h.ed.getPosition().column, 8, 'enabling Vim clamps collapsed EOL cursor to maxNormalCol');
sendKey('h');
assert.equal(h.ed.getPosition().column, 7, 'h moves immediately from clamped EOL');
assert.equal(keyDownListeners.length, baseKeyListeners + 1, 'enable attaches 1 keyDown listener');
assert.equal(cursorSelListeners.length, baseSelListeners + 1, 'enable attaches 1 selection listener');

// Clicking at line.length+1 in Normal mode also clamps to maxNormalCol.
h.ed.setPosition({ lineNumber: 1, column: 9 }, 'mouse');
assert.equal(h.ed.getPosition().column, 8, 'external click at EOL clamps in Normal mode');

// Visual and Replace modes keep a steady cursor.
sendKey('v');
assert.equal(currentOptions.cursorStyle, 'block', 'Visual mode uses block cursor');
assert.equal(currentOptions.cursorBlinking, 'solid', 'Visual mode uses steady cursor');
sendKey('Escape');
sendKey('r');
assert.equal(currentOptions.cursorStyle, 'underline', 'Replace mode uses underline cursor');
assert.equal(currentOptions.cursorBlinking, 'solid', 'Replace mode uses steady cursor');
sendKey('Escape');
assert.equal(currentOptions.cursorStyle, 'block');
assert.equal(currentOptions.cursorBlinking, 'solid');

// Insert restores user base cursorStyle ('underline') and cursorBlinking ('smooth'), Esc returns to steady 'block'.
sendKey('i');
assert.equal(currentOptions.cursorStyle, 'underline', 'Insert restores user cursorStyle');
assert.equal(currentOptions.cursorBlinking, 'smooth', 'Insert restores user cursorBlinking');
assert.deepEqual(lastApp('vimMode'), { mode: 'INSERT', pending: '' });
sendKey('Escape');
assert.equal(currentOptions.cursorStyle, 'block');
assert.equal(currentOptions.cursorBlinking, 'solid');
assert.deepEqual(lastApp('vimMode'), { mode: 'NORMAL', pending: '' });

// Updating user cursorStyle & cursorBlinking while in Normal keeps steady 'block' now, restores new options on Insert & disable.
recv('setOptions', { cursorStyle: 'line-thin', cursorBlinking: 'phase' });
assert.equal(currentOptions.cursorStyle, 'block', 'setOptions in Normal keeps block cursor');
assert.equal(currentOptions.cursorBlinking, 'solid', 'setOptions in Normal keeps steady cursor');
sendKey('i');
assert.equal(currentOptions.cursorStyle, 'line-thin', 'Insert picks up updated user cursorStyle');
assert.equal(currentOptions.cursorBlinking, 'phase', 'Insert picks up updated user cursorBlinking');
recv('setOptions', { cursorBlinking: 'expand' });
assert.equal(currentOptions.cursorBlinking, 'expand', 'setOptions in Insert updates cursorBlinking live');
sendKey('Escape');
assert.equal(currentOptions.cursorStyle, 'block');
assert.equal(currentOptions.cursorBlinking, 'solid');

// Disable tears down listeners, hides bar, restores 'line-thin' & 'expand', emits vimMode ''.
recv('setOptions', { bquiVim: { editor: false, navigation: false, hintChars: 'asdfghjkl' } });
assert.equal(currentOptions.cursorStyle, 'line-thin', 'disable restores user cursorStyle');
assert.equal(currentOptions.cursorBlinking, 'expand', 'disable restores user cursorBlinking');
assert.equal(lastApp('vimMode').mode, '', 'disable emits empty vimMode');
assert.equal(keyDownListeners.length, baseKeyListeners, 'disable disposes keyDown listener');
assert.equal(cursorSelListeners.length, baseSelListeners, 'disable disposes selection listener');
assert.equal(sendKey('j').defaultPrevented, false, 'after disable, j is not intercepted');

// Re-enable for the rest of the suite.
recv('setOptions', { bquiVim: { editor: true, navigation: true, hintChars: 'asdfghjkl' } });

// =========================================================================
// 3. Motions, counts, and MaxCount (10000) + pending buffer bounds
// =========================================================================
recv('setText', {
  doc: 'doc-motions',
  path: '/tmp/m.sql',
  text: 'SELECT alpha, beta\n  FROM (tbl_one)\n\nWHERE gamma = delta',
});
h.ed.setPosition({ lineNumber: 1, column: 1 });

sendKeys('3l');
assert.deepEqual([h.ed.getPosition().lineNumber, h.ed.getPosition().column], [1, 4]);
sendKeys('w');
assert.equal(h.ed.getPosition().column, 8, 'w moves to alpha');
sendKeys('e');
assert.equal(h.ed.getPosition().column, 12, 'e moves to end of alpha');
sendKeys('b');
assert.equal(h.ed.getPosition().column, 8, 'b moves back to alpha');
sendKeys('$');
assert.equal(h.ed.getPosition().column, 18, '$ moves to end of line');
sendKeys('0');
assert.equal(h.ed.getPosition().column, 1, '0 moves to col 1');
sendKeys('j^');
assert.deepEqual([h.ed.getPosition().lineNumber, h.ed.getPosition().column], [2, 3], '^ moves to first non-blank');
sendKeys('f(');
assert.equal(h.ed.getPosition().column, 8, 'f( finds open paren');
sendKeys('%');
assert.equal(h.ed.getPosition().column, 16, '% jumps to matching close paren');
sendKeys('}');
assert.equal(h.ed.getPosition().lineNumber, 3, '} jumps to blank line');
sendKeys('G');
assert.equal(h.ed.getPosition().lineNumber, 4, 'G jumps to last line');
sendKeys('gg');
assert.equal(h.ed.getPosition().lineNumber, 1, 'gg jumps to line 1');

// MaxCount clamping (10000).
sendKeys('999999');
assert.equal(lastApp('vimMode').pending, '10000', 'count must clamp to MaxCount=10000');
sendKey('l');
assert.equal(h.ed.getPosition().column, 18, 'clamped count finishes cleanly at EOL');

// Pending buffer bound (MAX_PENDING = 8): excessive prefix resets cleanly.
sendKeys('123456789');
assert.equal(lastApp('vimMode').pending, '', 'exceeding MAX_PENDING resets pending buffer');

// =========================================================================
// 4. SQL-friendly text objects (ci`, da`, ci(, ciw, 2daw) & operators
// =========================================================================
recv('setText', {
  doc: 'doc-sql',
  path: '/tmp/sql.sql',
  text: 'SELECT * FROM `my-proj.my_ds.my_tbl` WHERE id = (1 + 2)',
});
h.ed.setPosition({ lineNumber: 1, column: 20 }); // inside backticks
sendKeys('ci`');
assert.equal(h.ed.getModel().getValue(), 'SELECT * FROM `` WHERE id = (1 + 2)');
typeInInsert('other_proj.ds.orders');
sendKey('Escape');
assert.equal(h.ed.getModel().getValue(), 'SELECT * FROM `other_proj.ds.orders` WHERE id = (1 + 2)');

// ci( on parenthesized expression.
h.ed.setPosition({ lineNumber: 1, column: 52 }); // inside (1 + 2)
sendKeys('ci(');
typeInInsert('a + b');
sendKey('Escape');
assert.equal(h.ed.getModel().getValue(), 'SELECT * FROM `other_proj.ds.orders` WHERE id = (a + b)');

// da` removes backticks too.
h.ed.setPosition({ lineNumber: 1, column: 18 });
sendKeys('da`');
assert.equal(h.ed.getModel().getValue(), 'SELECT * FROM  WHERE id = (a + b)');

// Case operators, ~ (routed through g~), and replace-char.
recv('setText', { doc: 'doc-ops', path: '/tmp/ops.sql', text: 'select foo\n  from bar\n' });
h.ed.setPosition({ lineNumber: 1, column: 1 });
sendKeys('gUw');
assert.equal(h.ed.getModel().getLineContent(1), 'SELECT foo');
sendKeys('rx');
assert.equal(h.ed.getModel().getLineContent(1), 'xELECT foo');
sendKey('u');
assert.equal(h.ed.getModel().getLineContent(1), 'SELECT foo');
sendKeys('2~');
assert.equal(h.ed.getModel().getLineContent(1), 'seLECT foo');
assert.equal(h.ed.getPosition().column, 3, '2~ advances cursor past toggled chars');

// P3-1: [count]daw, d2w across EOL, [count]i<text><Esc>.
recv('setText', { doc: 'doc-cnt', path: '/tmp/cnt.sql', text: 'a b c' });
h.ed.setPosition({ lineNumber: 1, column: 1 });
sendKeys('2daw');
assert.equal(h.ed.getModel().getValue(), 'c', '2daw deletes two word objects');

recv('setText', { doc: 'doc-d2w', path: '/tmp/d2w.sql', text: 'SELECT\nFROM tbl' });
h.ed.setPosition({ lineNumber: 1, column: 1 });
sendKeys('d2w');
assert.equal(h.ed.getModel().getValue(), 'tbl', 'd2w crosses EOL on step 1 and uses forOp only on last step');

recv('setText', { doc: 'doc-3i', path: '/tmp/3i.sql', text: 'SELECT 1' });
h.ed.setPosition({ lineNumber: 1, column: 1 });
sendKeys('3i');
typeInInsert('-');
sendKey('Escape');
assert.equal(h.ed.getModel().getValue(), '---SELECT 1', '3i-<Esc> repeats insertion 3 times');
assert.equal(h.ed.getPosition().column, 3);
sendKey('u');
assert.equal(h.ed.getModel().getValue(), 'SELECT 1', '3i-<Esc> undoes in one step');

// =========================================================================
// 5. Multi-cursor Cmd+D + Visual sync + c + . + u + overlapping/adjacent merge
// =========================================================================
recv('setText', {
  doc: 'doc-mc',
  path: '/tmp/mc.sql',
  text: 'SELECT foo, bar\nFROM foo\nWHERE foo = 1',
});
h.ed.setPosition({ lineNumber: 1, column: 8 });

// Cmd+D (metaKey) must NOT be intercepted.
assert.equal(sendKey('d', { metaKey: true }).defaultPrevented, false, 'Cmd+D passes straight to Monaco');

// Simulate Monaco Cmd+D x 3 creating 3 non-empty selections from external source.
h.ed.setSelections([
  new Selection(1, 8, 1, 11),
  new Selection(2, 6, 2, 9),
  new Selection(3, 7, 3, 10),
], 'keyboard');
assert.equal(lastApp('vimMode').mode, 'VISUAL', 'external non-empty selections sync to VISUAL');
assert.equal(h.ed.getSelections().length, 3, 'all 3 selections preserved');

// Press c -> deletes all 3 in ONE pushEditOperations, enters Insert.
const modelMC = h.ed.getModel();
const opsBeforeC = modelMC.pushEditOpCount;
sendKey('c');
assert.equal(modelMC.pushEditOpCount, opsBeforeC + 1, 'multi-cursor c is ONE batched pushEditOperations');
assert.equal(lastApp('vimMode').mode, 'INSERT');
assert.equal(h.ed.getSelections().length, 3);
assert.equal(modelMC.getValue(), 'SELECT , bar\nFROM \nWHERE  = 1');

// Type replacement across all 3 cursors, Esc keeps all 3 cursors & seals undo stop.
typeInInsert('orders');
assert.equal(modelMC.getValue(), 'SELECT orders, bar\nFROM orders\nWHERE orders = 1');
sendKey('Escape');
assert.equal(lastApp('vimMode').mode, 'NORMAL');
assert.equal(h.ed.getSelections().length, 3, 'Esc from Insert keeps all 3 cursors');

// Move to start of word and dw across all 3 cursors in ONE edit.
sendKey('b');
const opsBeforeDW = modelMC.pushEditOpCount;
sendKeys('dw');
assert.equal(modelMC.pushEditOpCount, opsBeforeDW + 1, 'multi-cursor dw is ONE batched pushEditOperations');
assert.equal(modelMC.getValue(), 'SELECT , bar\nFROM \nWHERE = 1');

// Undo dw across all 3 cursors in ONE step!
sendKey('u');
assert.equal(modelMC.getValue(), 'SELECT orders, bar\nFROM orders\nWHERE orders = 1', 'u undoes multi-cursor dw atomically');

// Undo c+orders across all 3 cursors in ONE step!
sendKey('u');
assert.equal(modelMC.getValue(), 'SELECT foo, bar\nFROM foo\nWHERE foo = 1', 'u undoes multi-cursor c+Insert atomically');

// Redo restores orders!
sendKey('r', { ctrlKey: true });
assert.equal(modelMC.getValue(), 'SELECT orders, bar\nFROM orders\nWHERE orders = 1', 'Ctrl+R redoes atomically');

// Dot-repeat (.) replays dw on another word.
sendKey('Escape'); // collapses 3 cursors to 1
assert.equal(h.ed.getSelections().length, 1, 'Normal Esc collapses multi-cursors to primary');
h.ed.setPosition({ lineNumber: 1, column: 1 });
sendKeys('dw');
assert.equal(modelMC.getLineContent(1), 'orders, bar');
sendKey('.');
assert.equal(modelMC.getLineContent(1), ', bar', 'dot repeats dw');

// Overlapping cursors in same word merge cleanly without throwing.
recv('setText', { doc: 'doc-ov', path: '/tmp/ov.sql', text: 'SELECT alpha FROM tbl' });
h.ed.setSelections([
  new Selection(1, 8, 1, 8),
  new Selection(1, 10, 1, 10),
], 'vim');
sendKeys('ciw');
typeInInsert('omega');
sendKey('Escape');
assert.equal(h.ed.getModel().getValue(), 'SELECT omega FROM tbl');

// P1-3: Adjacent non-overlapping ranges are NOT merged by mergeEditRanges.
recv('setText', { doc: 'doc-adj', path: '/tmp/adj.sql', text: 'a,a,a,' });
h.ed.setSelections([
  new Selection(1, 1, 1, 3),
  new Selection(1, 3, 1, 5),
  new Selection(1, 5, 1, 7),
], 'keyboard');
assert.equal(h.ed.getSelections().length, 3, 'Monaco normalize keeps adjacent non-empty ranges separate');
sendKeys('gU');
assert.equal(h.ed.getModel().getValue(), 'A,A,A,');
assert.equal(h.ed.getSelections().length, 3, 'adjacent ranges stay 3 cursors after gU');

recv('setText', { doc: 'doc-adj-r', path: '/tmp/adjr.sql', text: 'abc' });
h.ed.setSelections([
  new Selection(1, 1, 1, 1),
  new Selection(1, 2, 1, 2),
  new Selection(1, 3, 1, 3),
], 'vim');
sendKeys('r_');
assert.equal(h.ed.getModel().getValue(), '___');
assert.equal(h.ed.getSelections().length, 3, 'adjacent 1-char r_ preserves all 3 cursors');

// P1-3: Line-deduplicated > / < / J / dd / o preserve all original cursors via offset delta.
recv('setText', { doc: 'doc-ind3', path: '/tmp/ind3.sql', text: 'SELECT a, a, a\nFROM t' });
h.ed.setSelections([
  new Selection(1, 8, 1, 9),
  new Selection(1, 11, 1, 12),
  new Selection(1, 14, 1, 15),
], 'keyboard');
sendKey('>');
assert.equal(h.ed.getModel().getLineContent(1), '  SELECT a, a, a');
assert.deepEqual(
  h.ed.getSelections().map(s => `${s.positionLineNumber}:${s.positionColumn}`),
  ['1:10', '1:13', '1:16'],
  'same-line > shifts all 3 cursors instead of collapsing to 1',
);
sendKeys('<<');
assert.equal(h.ed.getModel().getLineContent(1), 'SELECT a, a, a');
assert.deepEqual(
  h.ed.getSelections().map(s => `${s.positionLineNumber}:${s.positionColumn}`),
  ['1:8', '1:11', '1:14'],
  'same-line << preserves all 3 cursors',
);
sendKey('J');
assert.equal(h.ed.getModel().getValue(), 'SELECT a, a, a FROM t');
assert.equal(h.ed.getSelections().length, 3, 'same-line J preserves all 3 cursors');

recv('setText', { doc: 'doc-dd-mc', path: '/tmp/ddmc.sql', text: 'l1\nl2\nl3\nl4' });
h.ed.setSelections([
  new Selection(1, 1, 1, 1),
  new Selection(3, 1, 3, 1),
], 'vim');
sendKeys('dd');
assert.equal(h.ed.getModel().getValue(), 'l2\nl4');
assert.deepEqual(
  h.ed.getSelections().map(s => s.positionLineNumber),
  [1, 2],
  'multi-line dd preserves both cursors on remaining lines',
);

// =========================================================================
// 6. Registers & 16 MiB bound
// =========================================================================
recv('setText', { doc: 'doc-reg', path: '/tmp/reg.sql', text: 'alpha beta gamma' });
h.ed.setPosition({ lineNumber: 1, column: 1 });
sendKeys('"ayiw');
h.ed.setPosition({ lineNumber: 1, column: 12 });
sendKeys('"aP');
assert.equal(h.ed.getModel().getValue(), 'alpha beta alphagamma');

// 16 MiB register cap: yanking a >16 MiB line refuses storing it.
const hugeLine = 'x'.repeat((16 << 20) + 64);
recv('setText', { doc: 'doc-big', path: '/tmp/big.sql', text: hugeLine });
h.ed.setPosition({ lineNumber: 1, column: 1 });
sendKeys('"byy');
recv('setText', { doc: 'doc-small', path: '/tmp/small.sql', text: 'ok' });
h.ed.setPosition({ lineNumber: 1, column: 1 });
sendKeys('"bp');
assert.equal(h.ed.getModel().getValue(), 'ok', 'oversized >16 MiB yank must be refused');

// =========================================================================
// 7. Inline .bqui-vim-bar: /search, n/N, *, :w, :<line>, :noh, :s, history bounds
// =========================================================================
recv('setText', {
  doc: 'doc-ex',
  path: '/tmp/ex.sql',
  text: 'SELECT foo\nFROM foo_tbl\nWHERE foo = 1\nORDER BY foo',
});
h.ed.setPosition({ lineNumber: 1, column: 1 });

// Incremental search + cancel restores cursor & clears highlights.
sendKey('/');
const barInput = editorDiv.querySelector('.bqui-vim-bar-input');
barInput.value = 'foo';
barInput.dispatchEvent({ type: 'input' });
assert.ok(h.decos.length >= 4, '/ incremental search highlights matches');
barInput.dispatchEvent(new KeyboardEventMock('keydown', { key: 'Escape' }));
assert.equal(h.decos.length, 0, 'cancelling / clears highlights');
assert.equal(h.ed.getPosition().lineNumber, 1);

// Commit /foo and navigate n / N, then :noh clears highlights.
submitBar('/', 'foo');
assert.equal(h.ed.getPosition().column, 8);
sendKey('n');
assert.equal(h.ed.getPosition().lineNumber, 2);
sendKey('N');
assert.equal(h.ed.getPosition().lineNumber, 1);
submitBar(':', 'noh');
assert.equal(h.decos.length, 0, ':noh clears search highlights');

// :w emits vimSave, :<line> jumps to line.
submitBar(':', 'w');
assert.ok(postedEnvs.some(e => e.t === 'app' && e.m === 'vimSave'), ':w emits vimSave');
submitBar(':', '3');
assert.equal(h.ed.getPosition().lineNumber, 3, ':3 jumps to line 3');

// :%s/foo/bar/g applies in ONE atomic edit and undoes cleanly.
const exModel = h.ed.getModel();
const exOpsBefore = exModel.pushEditOpCount;
submitBar(':', '%s/foo/bar/g');
assert.equal(exModel.pushEditOpCount, exOpsBefore + 1, ':%s applies in ONE batched pushEditOperations');
assert.equal(exModel.getValue(), 'SELECT bar\nFROM bar_tbl\nWHERE bar = 1\nORDER BY bar');
sendKey('u');
assert.equal(exModel.getValue(), 'SELECT foo\nFROM foo_tbl\nWHERE foo = 1\nORDER BY foo', ':%s undoes in one step');

// P2-11 & P3-1: /m multiline anchor, >2000-match cap navigation, * on non-\w, :s meta-delim, \$, \n lastHitLine, identity :s.
recv('setText', { doc: 'doc-s-m', path: '/tmp/sm.sql', text: 'SELECT 1\nFROM tbl\nWHERE x = 1' });
h.ed.setPosition({ lineNumber: 1, column: 1 });
submitBar('/', '^FROM');
assert.deepEqual([h.ed.getPosition().lineNumber, h.ed.getPosition().column], [2, 1], '/^FROM matches line start with m flag');

const bigDoc = Array.from({ length: 60 }, (_, i) => `-- line ${i + 1}: ` + 'b'.repeat(40)).join('\n');
recv('setText', { doc: 'doc-s-cap', path: '/tmp/scap.sql', text: bigDoc });
h.ed.setPosition({ lineNumber: 50, column: 1 });
submitBar('/', 'a*');
assert.equal(h.ed.getPosition().lineNumber, 50, '/a* past 2000-match cap still navigates from baseOff');
assert.ok(h.decos.length <= 2000, 'painted decorations stay bounded at MAX_SEARCH_DECORATIONS');
sendKey('N');
assert.equal(h.ed.getPosition().lineNumber, 50, 'N past 2000-match cap navigates backward from baseOff');

recv('setText', { doc: 'doc-s-eq', path: '/tmp/seq.sql', text: 'WHERE a = 1\nAND b = 2' });
h.ed.setPosition({ lineNumber: 1, column: 9 });
sendKey('*');
assert.deepEqual([h.ed.getPosition().lineNumber, h.ed.getPosition().column], [2, 7], '* on = skips \\b on non-word chars');

recv('setText', { doc: 'doc-s-dollar', path: '/tmp/sdollar.sql', text: 'SELECT param FROM t' });
submitBar(':', 's/param/\\$1/g');
assert.equal(h.ed.getModel().getValue(), 'SELECT $1 FROM t', ':s maps \\$ to literal $');

recv('setText', { doc: 'doc-s-pipe', path: '/tmp/spipe.sql', text: 'SELECT a|b, a, b FROM t' });
submitBar(':', 's|a\\|b|X|g');
assert.equal(h.ed.getModel().getValue(), 'SELECT X, a, b FROM t', ':s preserves escaped regex-meta delimiter');

recv('setText', { doc: 'doc-s-nl', path: '/tmp/snl.sql', text: 'a,b,c\nx\nd,e' });
submitBar(':', '%s/,/\\n/g');
assert.equal(h.ed.getModel().getLineCount(), 6);
assert.equal(h.ed.getPosition().lineNumber, 6, ':s with \\n tracks cumulative inserted newlines for lastHitLine');

recv('setText', { doc: 'doc-s-id', path: '/tmp/sid.sql', text: 'SELECT 1' });
const idOpsBefore = h.ed.getModel().pushEditOpCount;
submitBar(':', 's/SELECT/SELECT/g');
assert.equal(h.ed.getModel().pushEditOpCount, idOpsBefore, 'identity :s emits no empty edit');
assert.equal(editorDiv.querySelector('.bqui-vim-bar-msg').textContent, '1 substitution on 1 line',
  'identity :s reports match count instead of Pattern not found');

// Ex history cap: 64 entries max, >4 KiB ignored.
for (let i = 1; i <= 70; i++) submitBar(':', String(i));
submitBar(':', '1' + ' '.repeat(5000)); // >4 KiB, must not enter history
sendKey(':');
const histInput = editorDiv.querySelector('.bqui-vim-bar-input');
histInput.dispatchEvent(new KeyboardEventMock('keydown', { key: 'ArrowUp' }));
assert.equal(histInput.value, '70', '>4 KiB command was not stored in history');
let steps = 1;
while (steps < 80) {
  const prev = histInput.value;
  histInput.dispatchEvent(new KeyboardEventMock('keydown', { key: 'ArrowUp' }));
  if (histInput.value === prev) break;
  steps++;
}
assert.equal(steps, 64, 'Ex history capped at 64 entries');
histInput.dispatchEvent(new KeyboardEventMock('keydown', { key: 'Escape' }));

// =========================================================================
// 8. Window handoff (P1-1b: Ctrl+W/H/J/K/L gated on navigation, 'W' -> DirPrev)
// =========================================================================
postedEnvs.length = 0;
sendKey('w', { ctrlKey: true });
sendKey('j');
assert.deepEqual(lastApp('vimNav'), { action: 'pane', dir: 'j' });

postedEnvs.length = 0;
sendKey('w', { ctrlKey: true });
sendKey('W', { shiftKey: true });
assert.deepEqual(lastApp('vimNav'), { action: 'pane', dir: 'W' }, 'Ctrl+W W preserves uppercase W for DirPrev');

postedEnvs.length = 0;
sendKey('h', { ctrlKey: true });
assert.deepEqual(lastApp('vimNav'), { action: 'pane', dir: 'h' });

postedEnvs.length = 0;
sendKeys(' f');
assert.deepEqual(lastApp('vimNav'), { action: 'hints' }, '<Space>f emits hints when navigation=true');

// In INSERT mode with navigation=true, Ctrl+W and Ctrl+H/J/K/L are NOT intercepted.
sendKey('i');
assert.equal(sendKey('w', { ctrlKey: true }).defaultPrevented, false, 'Insert mode does not hijack Ctrl+W');
assert.equal(sendKey('h', { ctrlKey: true }).defaultPrevented, false, 'Insert mode does not hijack Ctrl+H');
sendKey('Escape');

// With navigation=false: Ctrl+W, Ctrl+H/J/K/L, and <Space>f emit NO vimNav and Ctrl+W does not arm ^W.
recv('setText', { doc: 'doc-nonav', path: '/tmp/nonav.sql', text: 'line1\nline2' });
recv('setOptions', { bquiVim: { editor: true, navigation: false, hintChars: 'asdfghjkl' } });
postedEnvs.length = 0;
sendKey('w', { ctrlKey: true });
assert.equal(lastApp('vimMode')?.pending || '', '', 'Ctrl+W does not arm ^W when navigation=false');
sendKey('j');
assert.equal(h.ed.getPosition().lineNumber, 2, 'j after Ctrl+W moves cursor instead of being swallowed by ^W');
assert.equal(lastApp('vimNav'), undefined, 'Ctrl+W does not emit vimNav when navigation=false');

sendKey('h', { ctrlKey: true });
sendKey('j', { ctrlKey: true });
sendKey('k', { ctrlKey: true });
sendKey('l', { ctrlKey: true });
assert.equal(lastApp('vimNav'), undefined, 'Ctrl+H/J/K/L do not emit vimNav when navigation=false');

sendKeys(' f');
assert.equal(lastApp('vimNav'), undefined, '<Space>f does not emit hints when navigation=false');

// =========================================================================
// 9. Two-stage Escape priority (incl. P2-13 parameterHints & codeActionMenu)
// =========================================================================
recv('setText', { doc: 'doc-esc', path: '/tmp/esc.sql', text: 'SELECT 1\nSELECT 2' });
h.ed.setSelections([new Selection(1, 1, 1, 1), new Selection(2, 1, 2, 1)], 'vim');
sendKey('i');
assert.equal(lastApp('vimMode').mode, 'INSERT');

// Open Compose, Suggest, ParameterHints, CodeActions, Ghost, Find simultaneously.
recv('composeProbe', { do: 'open', agent: 'kiro' });
contextKeys.suggestWidgetVisible = true;
contextKeys.parameterHintsVisible = true;
contextKeys.codeActionMenuVisible = true;
contextKeys.inlineSuggestionVisible = true;
contextKeys.findWidgetVisible = true;

sendKey('Escape');
recv('composeProbe', {});
assert.equal(lastApp('composeProbe').open, false, '1st Esc dismisses Compose');
assert.equal(lastApp('vimMode').mode, 'INSERT');

sendKey('Escape');
assert.equal(contextKeys.suggestWidgetVisible, false, '2nd Esc dismisses Suggest');
assert.equal(lastApp('vimMode').mode, 'INSERT');

sendKey('Escape');
assert.equal(contextKeys.parameterHintsVisible, false, '3rd Esc dismisses ParameterHints');
assert.equal(lastApp('vimMode').mode, 'INSERT');

sendKey('Escape');
assert.equal(contextKeys.codeActionMenuVisible, false, '4th Esc dismisses CodeActionMenu');
assert.equal(lastApp('vimMode').mode, 'INSERT');

sendKey('Escape');
assert.equal(contextKeys.inlineSuggestionVisible, false, '5th Esc dismisses Ghost');
assert.equal(lastApp('vimMode').mode, 'INSERT');

sendKey('Escape');
assert.equal(contextKeys.findWidgetVisible, false, '6th Esc dismisses Find');
assert.equal(lastApp('vimMode').mode, 'INSERT');

sendKey('Escape');
assert.equal(lastApp('vimMode').mode, 'NORMAL', '7th Esc exits Insert keeping all cursors');
assert.equal(h.ed.getSelections().length, 2);

sendKey('Escape');
assert.equal(h.ed.getSelections().length, 1, '8th Esc collapses multi-cursors to primary');

// P2-13: Cmd+Z (edit:undo) while .bqui-vim-bar-input focused undoes the bar, not the SQL buffer.
recv('setText', { doc: 'doc-barundo', path: '/tmp/barundo.sql', text: 'SELECT 1' });
sendKeys('rx');
assert.equal(h.ed.getModel().getValue(), 'xELECT 1');
sendKey(':');
execCommands.length = 0;
recv('edit', { cmd: 'undo' });
assert.deepEqual(execCommands, ['undo'], 'edit:undo routes to execCommand while .bqui-vim-bar is focused');
assert.equal(h.ed.getModel().getValue(), 'xELECT 1', 'SQL buffer must not be undone when bar is focused');
sendKey('Escape');

// =========================================================================
// 10. Dvorak logical browserEvent.key binding
// =========================================================================
recv('setText', { doc: 'doc-dvorak', path: '/tmp/dv.sql', text: 'line1\nline2\nline3' });
h.ed.setPosition({ lineNumber: 1, column: 1 });
sendKey('j', { code: 'KeyC', keyCode: 33 });
assert.equal(h.ed.getPosition().lineNumber, 2, 'Dvorak logical key j moves down despite QWERTY KeyC code');
assert.equal(lastApp('vimMode').mode, 'NORMAL', 'must NOT enter operator-pending c');
sendKey('k', { code: 'KeyV', keyCode: 52 });
assert.equal(h.ed.getPosition().lineNumber, 1, 'Dvorak logical key k moves up despite QWERTY KeyV code');

// =========================================================================
// 11. Helper gating (bqui-align, bqui-ghost, FROM/JOIN space & digit triggers)
// =========================================================================
recv('setText', { doc: 'doc-gate', path: '/tmp/gate.sql', text: 'SELECT *\nFROM' });
h.ed.setPosition({ lineNumber: 2, column: 5 });

const ghostNormal = await h.inlineProvider.provideInlineCompletions(
  h.ed.getModel(),
  h.ed.getPosition(),
  {},
  { isCancellationRequested: false, onCancellationRequested: () => ({ dispose() {} }) },
);
assert.equal(ghostNormal.items.length, 0, 'ghost must not fire in Normal mode');

triggeredCommands.length = 0;
postedEnvs.length = 0;
h.ed.getModel().applyEdits([{ range: new Range(2, 5, 2, 5), text: ' ' }]);
await new Promise(r => setTimeout(r, 15));
assert.equal(triggeredCommands.filter(c => c.cmd === 'editor.action.triggerSuggest').length, 0,
  'FROM space trigger must not fire in Normal mode');
assert.equal(postedEnvs.filter(e => e.t === 'app' && e.m === 'lineLayout').length, 0,
  'bqui-align must not request lineLayout in Normal mode');

h.ed.setPosition({ lineNumber: 2, column: 6 });
h.ed.getModel().applyEdits([{ range: new Range(2, 6, 2, 6), text: '3' }]);
await new Promise(r => setTimeout(r, 15));
assert.equal(triggeredCommands.filter(c => c.cmd === 'editor.action.triggerSuggest').length, 0,
  'digit table-path trigger must not fire in Normal mode');

recv('setText', { doc: 'doc-gate2', path: '/tmp/gate2.sql', text: 'SELECT *\nFROM' });
h.ed.setPosition({ lineNumber: 2, column: 4 });
sendKey('A');
assert.equal(lastApp('vimMode').mode, 'INSERT');
triggeredCommands.length = 0;
typeInInsert(' ');
await new Promise(r => setTimeout(r, 15));
assert.ok(triggeredCommands.some(c => c.cmd === 'editor.action.triggerSuggest'),
  'FROM space trigger must fire in Insert mode');

triggeredCommands.length = 0;
typeInInsert('3');
await new Promise(r => setTimeout(r, 15));
assert.ok(triggeredCommands.some(c => c.cmd === 'editor.action.triggerSuggest'),
  'digit table-path trigger must fire in Insert mode');

for (const env of postedEnvs) {
  if (env.t === 'app' && env.m === 'lineLayout') recv('lineLayout', { id: env.p.id, ok: false });
}

postedEnvs.length = 0;
recv('alignProbe', { steps: [] });
for (let w = 0; w < 30 && !lastApp('alignProbe'); w++) await new Promise(r => setTimeout(r, 15));
assert.equal(lastApp('alignProbe')?.enabled, true, 'bqui-align enabled() must be true in Insert mode');

sendKey('Escape');
postedEnvs.length = 0;
recv('alignProbe', { steps: [] });
for (let w = 0; w < 30 && !lastApp('alignProbe'); w++) await new Promise(r => setTimeout(r, 15));
assert.equal(lastApp('alignProbe')?.enabled, false, 'bqui-align enabled() must be false in Normal mode');

// =========================================================================
// 12. Visual-Line (V), :'<,'>s, t/;/,, yy/p/P, o/./u, >>/<<, J, */#, ?
// =========================================================================
recv('setText', { doc: 'doc-vl', path: '/tmp/vl.sql', text: 'a,b,c\nx = 1\nx = 2\nx = 3' });
h.ed.setPosition({ lineNumber: 1, column: 1 });
sendKeys('t,');
assert.equal(h.ed.getPosition().column, 1, 't, stays before first comma');
sendKey(';');
assert.equal(h.ed.getPosition().column, 3, '; advances past adjacent comma to b');

h.ed.setPosition({ lineNumber: 2, column: 1 });
sendKeys('Vj');
assert.equal(lastApp('vimMode').mode, 'V-LINE');
sendKey(':');
const vBarInput = editorDiv.querySelector('.bqui-vim-bar-input');
assert.equal(vBarInput.value, "'<,'>", 'Visual : pre-fills visual range');
vBarInput.value = "'<,'>s/x/y/g";
vBarInput.dispatchEvent(new KeyboardEventMock('keydown', { key: 'Enter' }));
assert.equal(h.ed.getModel().getValue(), 'a,b,c\ny = 1\ny = 2\nx = 3');

h.ed.setPosition({ lineNumber: 2, column: 1 });
sendKeys('>>');
assert.equal(h.ed.getModel().getLineContent(2), '  y = 1');
sendKeys('<<');
assert.equal(h.ed.getModel().getLineContent(2), 'y = 1');
sendKeys('yy');
sendKey('p');
assert.equal(h.ed.getModel().getLineCount(), 5);
assert.equal(h.ed.getModel().getLineContent(3), 'y = 1');
sendKey('J');
assert.equal(h.ed.getModel().getLineContent(3), 'y = 1 y = 2');

recv('setText', { doc: 'doc-o', path: '/tmp/o.sql', text: 'SELECT 1' });
h.ed.setPosition({ lineNumber: 1, column: 1 });
sendKey('o');
typeInInsert('FROM t');
sendKey('Escape');
assert.equal(h.ed.getModel().getValue(), 'SELECT 1\nFROM t');
sendKey('.');
assert.equal(h.ed.getModel().getValue(), 'SELECT 1\nFROM t\nFROM t', 'dot repeats o + inserted text');
sendKey('u');
assert.equal(h.ed.getModel().getValue(), 'SELECT 1\nFROM t');
sendKey('u');
assert.equal(h.ed.getModel().getValue(), 'SELECT 1', 'o + inserted text undoes as one unit');

recv('setText', { doc: 'doc-star', path: '/tmp/star.sql', text: 'foo bar\nbaz foo\nqux foo' });
h.ed.setPosition({ lineNumber: 1, column: 1 });
sendKey('*');
assert.deepEqual([h.ed.getPosition().lineNumber, h.ed.getPosition().column], [2, 5]);
submitBar('?', 'foo');
assert.deepEqual([h.ed.getPosition().lineNumber, h.ed.getPosition().column], [1, 1]);

// =========================================================================
// 13. P1-2: UTF-16 surrogate pairs (no lone surrogates across all ops)
// =========================================================================
recv('setText', { doc: 'u1', path: '/tmp/u1.sql', text: '-- 😀' });
sendKeys('$x');
assert.equal(h.ed.getModel().getValue(), '-- ');
assert.equal(hasLoneSurrogate(h.ed.getModel().getValue()), false);

recv('setText', { doc: 'u2', path: '/tmp/u2.sql', text: "SELECT '😀'" });
h.ed.setPosition({ lineNumber: 1, column: 9 });
sendKey('x');
assert.equal(h.ed.getModel().getValue(), "SELECT ''");
assert.equal(hasLoneSurrogate(h.ed.getModel().getValue()), false);

recv('setText', { doc: 'u2b', path: '/tmp/u2b.sql', text: "SELECT '😀'" });
h.ed.setPosition({ lineNumber: 1, column: 11 }); // closing quote after 😀
sendKey('X');
assert.equal(h.ed.getModel().getValue(), "SELECT ''");

recv('setText', { doc: 'u3', path: '/tmp/u3.sql', text: '' });
sendKey('i');
typeInInsert('😀');
sendKey('Escape');
assert.equal(h.ed.getPosition().column, 1, 'Esc after inserting astral char snaps to lead surrogate');
sendKey('a');
typeInInsert('!');
sendKey('Escape');
assert.equal(h.ed.getModel().getValue(), '😀!');
assert.equal(hasLoneSurrogate(h.ed.getModel().getValue()), false);

recv('setText', { doc: 'u3b', path: '/tmp/u3b.sql', text: '' });
sendKey('i');
typeInInsert('😀');
sendKey('Escape');
sendKey('i');
typeInInsert('!');
sendKey('Escape');
assert.equal(h.ed.getModel().getValue(), '!😀');
assert.equal(hasLoneSurrogate(h.ed.getModel().getValue()), false);

recv('setText', { doc: 'u4', path: '/tmp/u4.sql', text: "SELECT '😀'" });
h.ed.setPosition({ lineNumber: 1, column: 9 });
sendKeys('r_');
assert.equal(h.ed.getModel().getValue(), "SELECT '_'");

recv('setText', { doc: 'u5', path: '/tmp/u5.sql', text: "SELECT 'a', '😀'" });
h.ed.setPosition({ lineNumber: 1, column: 1 });
sendKey('f');
assert.equal(sendKey('😀').defaultPrevented, true, 'f + astral char is consumed');
assert.equal(h.ed.getPosition().column, 14, 'f😀 lands on lead surrogate of 😀');

recv('setText', { doc: 'u6', path: '/tmp/u6.sql', text: '😀' });
submitBar(':', 's/a*/x/g');
assert.equal(h.ed.getModel().getValue(), 'x😀x', ':s zero-length match never splits surrogate pair');
assert.equal(hasLoneSurrogate(h.ed.getModel().getValue()), false);

// =========================================================================
// 14. P1-4: Scratch/same-path setText leaving()/shown() & setPath mode preserve
// =========================================================================
recv('setText', { doc: 'q1', path: '', text: 'SELECT 1' });
sendKey('i');
typeInInsert(' -- edit');
recv('setText', { doc: 'q2', path: '', text: 'SELECT 2\nFROM tbl' });
assert.equal(sandbox.window.bqui.vimState().mode, 'NORMAL', 'setText scratch switch resets INSERT to NORMAL');
assert.equal(currentOptions.cursorStyle, 'block');
assert.equal(currentOptions.cursorBlinking, 'solid');

// Pending operator d must not leak to q2.
recv('setText', { doc: 'q1', path: '', text: 'SELECT 1' });
sendKey('d');
recv('setText', { doc: 'q2', path: '', text: 'SELECT 2\nFROM tbl' });
sendKey('G');
assert.equal(h.ed.getModel().getValue(), 'SELECT 2\nFROM tbl', 'armed d must not wipe q2 on G');

// Open ':' bar must hide + blur across scratch setText so Enter cannot mutate q2.
recv('setText', { doc: 'q1', path: '', text: 'SELECT old_col FROM t1' });
sendKey(':');
const barEl = editorDiv.querySelector('.bqui-vim-bar');
const barIn = editorDiv.querySelector('.bqui-vim-bar-input');
barIn.value = '%s/SELECT/DROP/g';
recv('setText', { doc: 'q2', path: '', text: 'SELECT precious FROM t2' });
assert.equal(barEl.style.display, 'none', 'setText hides .bqui-vim-bar');
assert.equal(barIn.value, '', 'setText clears .bqui-vim-bar-input');
assert.notEqual(sandbox.document.activeElement, barIn, 'setText blurs .bqui-vim-bar-input');
barIn.dispatchEvent(new KeyboardEventMock('keydown', { key: 'Enter' }));
assert.equal(h.ed.getModel().getValue(), 'SELECT precious FROM t2');

// lastVisualRange ('<,'>) must not leak across setText.
recv('setText', { doc: 'q3', path: '/tmp/q3.sql', text: '1\n2\n3' });
h.ed.setPosition({ lineNumber: 2, column: 1 });
sendKeys('Vj:');
editorDiv.querySelector('.bqui-vim-bar-input').dispatchEvent(new KeyboardEventMock('keydown', { key: 'Escape' }));
recv('setText', { doc: 'q4', path: '/tmp/q4.sql', text: 'x\nx\nx\nx' });
submitBar(':', "'<,'>s/x/Y/g");
assert.equal(h.ed.getModel().getValue(), 'Y\nx\nx\nx', 'lastVisualRange resets on setText');

// setText restoring viewState with non-empty selection syncs VISUAL; collapsed EOL clamps in NORMAL.
const visView = JSON.stringify({
  cursorState: [{ selectionStart: { lineNumber: 1, column: 1 }, position: { lineNumber: 1, column: 7 } }],
  viewState: { scrollTop: 0 },
});
recv('setText', { doc: 'q-vis', path: '/tmp/qvis.sql', text: 'SELECT 1', view: visView });
assert.equal(sandbox.window.bqui.vimState().mode, 'VISUAL', 'shown() syncs VISUAL when restored view has selection');

const eolView = JSON.stringify({
  cursorState: [{ selectionStart: { lineNumber: 1, column: 9 }, position: { lineNumber: 1, column: 9 } }],
  viewState: { scrollTop: 0 },
});
recv('setText', { doc: 'q-eol', path: '/tmp/qeol.sql', text: 'SELECT 1', view: eolView });
assert.equal(sandbox.window.bqui.vimState().mode, 'NORMAL');
assert.equal(h.ed.getPosition().column, 8, 'shown() clamps collapsed EOL cursor in NORMAL');

// setPath (in-place rename) preserves mode (INSERT and VISUAL).
recv('setText', { doc: 'q-ren', path: '/tmp/ren1.sql', text: 'SELECT 1' });
sendKey('i');
assert.equal(sandbox.window.bqui.vimState().mode, 'INSERT');
recv('setPath', { path: '/tmp/ren2.sql' });
assert.equal(sandbox.window.bqui.vimState().mode, 'INSERT', 'setPath preserves INSERT mode');
sendKey('Escape');
sendKeys('vl');
assert.equal(sandbox.window.bqui.vimState().mode, 'VISUAL');
recv('setPath', { path: '/tmp/ren3.sql' });
assert.equal(sandbox.window.bqui.vimState().mode, 'VISUAL', 'setPath preserves VISUAL mode');
sendKey('Escape');

// =========================================================================
// 15. P1-5b: Bounded line-by-line bracket scan (zero model.getValue calls)
// =========================================================================
recv('setText', { doc: 'doc-br', path: '/tmp/br.sql', text: 'SELECT COUNT(\n  a + (b * c)\n) FROM t' });
{
  const m = h.ed.getModel();
  const origGetValue = m.getValue;
  m.getValue = () => { throw new Error('bracket scan must not call model.getValue()'); };
  try {
    h.ed.setPosition({ lineNumber: 1, column: 13 }); // on '('
    sendKey('%');
    assert.deepEqual([h.ed.getPosition().lineNumber, h.ed.getPosition().column], [3, 1], '% matches without getValue');
    sendKey('%');
    assert.deepEqual([h.ed.getPosition().lineNumber, h.ed.getPosition().column], [1, 13], '% backward matches without getValue');
    h.ed.setPosition({ lineNumber: 2, column: 8 }); // inside (b * c)
    sendKeys('di(');
    assert.equal(m.getLineContent(2), '  a + ()', 'di( scans line-by-line without calling getValue');
  } finally {
    m.getValue = origGetValue;
  }
}
// Control under MAX_BRACKET_SCAN matches; over 2 MiB bound refuses gracefully.
const fillerLine = 'a'.repeat(1024);
const underText = '(\n' + Array(100).fill(fillerLine).join('\n') + '\n)';
recv('setText', { doc: 'doc-br-ok', path: '/tmp/brok.sql', text: underText });
h.ed.setPosition({ lineNumber: 1, column: 1 });
sendKey('%');
assert.equal(h.ed.getPosition().lineNumber, 102, 'under MAX_BRACKET_SCAN matches closing paren');

const overText = '(\n' + Array(2150).fill(fillerLine).join('\n') + '\n)';
recv('setText', { doc: 'doc-br-over', path: '/tmp/brover.sql', text: overText });
h.ed.setPosition({ lineNumber: 1, column: 1 });
sendKey('%');
assert.equal(h.ed.getPosition().lineNumber, 1, 'over MAX_BRACKET_SCAN stops cleanly without matching');

// =========================================================================
// 16. P2-6: Delete->x, Ctrl+C->Escape, Tab/Ctrl+<letter> consumed, whitelist preserved
// =========================================================================
recv('setText', { doc: 'doc-keys', path: '/tmp/keys.sql', text: 'SELECT 1' });
h.ed.setPosition({ lineNumber: 1, column: 1 });
assert.equal(sendKey('Tab').defaultPrevented, true, 'Tab consumed in Normal mode');
assert.equal(sendKey('o', { ctrlKey: true }).defaultPrevented, true, 'Ctrl+O consumed in Normal mode');
assert.equal(sendKey('t', { ctrlKey: true }).defaultPrevented, true, 'Ctrl+T consumed in Normal mode');
assert.equal(sendKey(';', { ctrlKey: true }).defaultPrevented, false, 'Ctrl+; whitelisted');
assert.equal(sendKey('\\', { ctrlKey: true }).defaultPrevented, false, 'Ctrl+\\ whitelisted');
assert.equal(sendKey(' ', { ctrlKey: true }).defaultPrevented, false, 'Ctrl+Space whitelisted');
assert.equal(sendKey('F12').defaultPrevented, false, 'F12 whitelisted');
assert.equal(sendKey('Delete').defaultPrevented, true, 'Delete consumed in Normal mode');
assert.equal(h.ed.getModel().getValue(), 'ELECT 1', 'Delete maps to x in Normal mode');

sendKey('i');
assert.equal(sandbox.window.bqui.vimState().mode, 'INSERT');
assert.equal(sendKey('c', { ctrlKey: true }).defaultPrevented, true, 'Ctrl+C exits Insert mode');
assert.equal(sandbox.window.bqui.vimState().mode, 'NORMAL');

// =========================================================================
// 17. P2-7: cw / cW on 1-char SQL tokens & word-end positions
// =========================================================================
recv('setText', { doc: 'cw1', path: '/tmp/cw1.sql', text: 'SELECT a, b FROM orders t' });
h.ed.setPosition({ lineNumber: 1, column: 8 });
sendKeys('cw');
typeInInsert('x');
sendKey('Escape');
assert.equal(h.ed.getModel().getValue(), 'SELECT x, b FROM orders t', 'cw on 1-char token keeps comma');

recv('setText', { doc: 'cw2', path: '/tmp/cw2.sql', text: 'SELECT a FROM orders' });
h.ed.setPosition({ lineNumber: 1, column: 8 });
sendKeys('cw');
typeInInsert('x');
sendKey('Escape');
assert.equal(h.ed.getModel().getValue(), 'SELECT x FROM orders', 'cw on 1-char token keeps FROM');

recv('setText', { doc: 'cw3', path: '/tmp/cw3.sql', text: 'SELECT a FROM orders' });
h.ed.setPosition({ lineNumber: 1, column: 8 });
sendKeys('cW');
typeInInsert('y');
sendKey('Escape');
assert.equal(h.ed.getModel().getValue(), 'SELECT y FROM orders', 'cW on 1-char token keeps FROM');

// =========================================================================
// 18. P2-8: bqui-align during Insert (1 undo step + clean dot) & Insert cursor jump
// =========================================================================
recv('setText', { doc: 'al1', path: '/tmp/al1.sql', text: 'SELECT a\n' });
h.ed.setPosition({ lineNumber: 1, column: 8 });
sendKey('o');
typeInInsert('    FROM ');
await new Promise(r => setTimeout(r, 20));
const layoutReq = lastApp('lineLayout');
assert.ok(layoutReq, 'align requests lineLayout during Insert');
recv('lineLayout', { id: layoutReq.id, ok: true, move: true, column: 2, stops: [0, 2, 4] });
typeInInsert('orders');
sendKey('Escape');
assert.equal(h.ed.getModel().getValue(), 'SELECT a\n  FROM orders\n');
sendKey('u');
assert.equal(h.ed.getModel().getValue(), 'SELECT a\n', 'Insert + align undoes in ONE step');
recv('setText', { doc: 'al2', path: '/tmp/al2.sql', text: 'SELECT b' });
h.ed.setPosition({ lineNumber: 1, column: 1 });
sendKey('.');
assert.equal(h.ed.getModel().getValue(), 'SELECT b\n    FROM orders', 'align does not corrupt dot-repeat buffer');

// Insert cursor jump resets dot-repeat anchor.
recv('setText', { doc: 'dot1', path: '/tmp/dot1.sql', text: '\n' });
h.ed.setPosition({ lineNumber: 1, column: 1 });
sendKey('i');
typeInInsert('ac');
h.ed.setPosition({ lineNumber: 1, column: 2 }, 'keyboard');
typeInInsert('b');
sendKey('Escape');
assert.equal(h.ed.getModel().getLineContent(1), 'abc');
h.ed.setPosition({ lineNumber: 2, column: 1 });
sendKey('.');
assert.equal(h.ed.getModel().getLineContent(2), 'b', 'Insert cursor jump resets dot-repeat anchor');

// =========================================================================
// 19. P2-9: desiredCols cleared on click / edit / Insert / search / undo
// =========================================================================
recv('setText', { doc: 'dc1', path: '/tmp/dc1.sql', text: 'SELECT 1, 2, 3\nFROM very_long_table\nWHERE x = 1' });
h.ed.setPosition({ lineNumber: 1, column: 1 });
sendKey('$');
sendKey('j');
assert.equal(h.ed.getPosition().column, 20, 'consecutive j after $ preserves sticky EOL');
sendKey('k');
h.ed.setPosition({ lineNumber: 1, column: 3 }, 'mouse');
sendKey('j');
assert.deepEqual([h.ed.getPosition().lineNumber, h.ed.getPosition().column], [2, 3],
  'mouse click clears stale desiredCols=Infinity');

// =========================================================================
// 20. P2-10: Visual I/A, reversed col-1, sorted multi-cursor paste, Visual p register
// =========================================================================
recv('setText', { doc: 'v1', path: '/tmp/v1.sql', text: 'SELECT a, a, a' });
h.ed.setSelections([
  new Selection(1, 8, 1, 9),
  new Selection(1, 11, 1, 12),
  new Selection(1, 14, 1, 15),
], 'keyboard');
sendKey('I');
assert.equal(sandbox.window.bqui.vimState().mode, 'INSERT');
typeInInsert('t.');
sendKey('Escape');
assert.equal(h.ed.getModel().getValue(), 'SELECT t.a, t.a, t.a', 'Visual I inserts at start of each selection');

h.ed.setSelections([
  new Selection(1, 8, 1, 11),
  new Selection(1, 13, 1, 16),
  new Selection(1, 18, 1, 21),
], 'keyboard');
sendKey('A');
typeInInsert('_1');
sendKey('Escape');
assert.equal(h.ed.getModel().getValue(), 'SELECT t.a_1, t.a_1, t.a_1', 'Visual A inserts at end of each selection');

// Reversed col === 1 selection.
recv('setText', { doc: 'v2', path: '/tmp/v2.sql', text: 'SELECT alpha\nFROM beta' });
h.ed.setSelection(new Selection(2, 1, 1, 8), 'mouse');
sendKey('l');
assert.equal(h.ed.getModel().getValueInRange(h.ed.getSelection()), 'lpha',
  'reversed col-1 selection does not grab char on next line');

// Multi-cursor paste sorts target selections ascending before pairing entry.parts[i].
recv('setText', { doc: 'v3', path: '/tmp/v3.sql', text: 'c1, c2\nx1, x2' });
h.ed.setSelections([new Selection(1, 1, 1, 3), new Selection(1, 5, 1, 7)], 'keyboard');
sendKey('y');
h.ed.setSelections([new Selection(2, 5, 2, 7), new Selection(2, 1, 2, 3)], 'mouse');
sendKey('p');
assert.equal(h.ed.getModel().getLineContent(2), 'c1, c2', 'right-to-left multi-cursor paste pairs parts in ascending order');

// Visual p updates "" register with replaced text while preserving "0.
recv('setText', { doc: 'v4', path: '/tmp/v4.sql', text: 'NEW OLD OTHER' });
h.ed.setPosition({ lineNumber: 1, column: 1 });
sendKeys('yiw');
h.ed.setPosition({ lineNumber: 1, column: 5 });
sendKeys('viwp');
h.ed.setPosition({ lineNumber: 1, column: 9 });
sendKeys('viwp');
assert.equal(h.ed.getModel().getValue(), 'NEW NEW OLD', 'Visual p updates "" with replaced text');
recv('setText', { doc: 'v4b', path: '/tmp/v4b.sql', text: 'x' });
h.ed.setPosition({ lineNumber: 1, column: 1 });
sendKeys('"0p');
assert.equal(h.ed.getModel().getValue(), 'xNEW', 'Visual p preserves "0 yank register');

// =========================================================================
// 21. P2-12: Backward inclusive d% / c% / y% from closing ')'
// =========================================================================
recv('setText', { doc: 'p1', path: '/tmp/p1.sql', text: 'SELECT COUNT(a + b) FROM t' });
h.ed.setPosition({ lineNumber: 1, column: 19 });
sendKeys('y%');
recv('setText', { doc: 'p1y', path: '/tmp/p1y.sql', text: 'X' });
h.ed.setPosition({ lineNumber: 1, column: 1 });
sendKey('p');
assert.equal(h.ed.getModel().getValue(), 'X(a + b)', 'y% backward from closing ) includes )');

recv('setText', { doc: 'p1d', path: '/tmp/p1d.sql', text: 'SELECT COUNT(a + b) FROM t' });
h.ed.setPosition({ lineNumber: 1, column: 19 });
sendKeys('d%');
assert.equal(h.ed.getModel().getValue(), 'SELECT COUNT FROM t', 'd% backward from closing ) includes )');

recv('setText', { doc: 'p2', path: '/tmp/p2.sql', text: 'SELECT COUNT(a + b) FROM t' });
h.ed.setPosition({ lineNumber: 1, column: 19 });
sendKeys('c%');
typeInInsert('(*)');
sendKey('Escape');
assert.equal(h.ed.getModel().getValue(), 'SELECT COUNT(*) FROM t', 'c% backward from closing ) includes )');

// =========================================================================
// 22. Read-only lock (setLock) leaves Insert mode and refuses Vim edits
// =========================================================================
recv('setText', { doc: 'vim-ro', path: '/tmp/vim-ro.sql', text: 'SELECT 1\n', locked: false });
sendKey('i');
assert.equal(sandbox.window.bqui.vimState().mode, 'INSERT', 'Vim enters INSERT on unlocked doc');
recv('setLock', { doc: 'vim-ro', locked: true, message: 'vim-ro.sql is read-only' });
assert.equal(sandbox.window.bqui.vimState().mode, 'NORMAL', 'setLock locked=true exits INSERT to NORMAL');
sendKey('x');
sendKeys('dd');
sendKey('i');
assert.equal(sandbox.window.bqui.vimState().mode, 'NORMAL', 'i refused on locked doc');
sendKey('p');
assert.equal(h.ed.getModel().getValue(), 'SELECT 1\n', 'locked doc refuses all Vim edits');
recv('setLock', { doc: 'vim-ro', locked: false });

// =========================================================================
// 23. System clipboard (<leader>y/Y/p/P), custom leader, gd/K, Ctrl+W, Hop (<leader>h)
// =========================================================================
{
  // Wire native writeClipboard bridge check and mock pasteboard state.
  let sysClip = '';
  const origClip = sandbox.navigator.clipboard;
  sandbox.navigator.clipboard = {
    readText: () => Promise.resolve(sysClip),
    writeText: (txt) => {
      sysClip = String(txt);
      return Promise.resolve();
    },
  };

  try {
    recv('setOptions', { bquiVim: { editor: true, navigation: true, hintChars: 'asdfghjkl', leader: ' ' } });
    recv('setText', { doc: 'clip1', path: '/tmp/clip1.sql', text: 'SELECT alpha\nFROM beta\nWHERE gamma = 1' });
    h.ed.setPosition({ lineNumber: 1, column: 8 }); // on 'alpha'

    // <leader>yw yanks word to system clipboard (+).
    sendKeys(' yw');
    assert.equal(sysClip, 'alpha', '<leader>yw yanks word to system clipboard');

    // <leader>yy yanks linewise and <leader>p preserves linewise paste!
    h.ed.setPosition({ lineNumber: 2, column: 1 });
    sendKeys(' yy');
    assert.equal(sysClip, 'FROM beta', '<leader>yy yanks line to system clipboard');
    sendKeys(' p');
    await new Promise(r => setTimeout(r, 230));
    assert.equal(h.ed.getModel().getValue(), 'SELECT alpha\nFROM beta\nFROM beta\nWHERE gamma = 1',
      '<leader>p preserves linewise paste for matching + register');

    // External clipboard text pastes charwise after (<leader>p) and before (<leader>P).
    sysClip = 'XYZ';
    h.ed.setPosition({ lineNumber: 1, column: 1 });
    sendKeys(' P');
    await new Promise(r => setTimeout(r, 15));
    assert.equal(h.ed.getModel().getLineContent(1), 'XYZSELECT alpha', '<leader>P pastes before cursor from system clipboard');

    // Visual <leader>y yanks visual selection to system clipboard.
    h.ed.setPosition({ lineNumber: 1, column: 1 });
    sendKeys('v2l y');
    assert.equal(sysClip, 'XYZ', 'Visual <leader>y yanks selection to system clipboard');

    // <leader>Y yanks whole line in Normal mode.
    h.ed.setPosition({ lineNumber: 4, column: 1 });
    sendKeys(' Y');
    assert.equal(sysClip, 'WHERE gamma = 1', '<leader>Y yanks whole line to system clipboard');

    // Custom leader (',') works identically.
    recv('setOptions', { bquiVim: { editor: true, navigation: true, hintChars: 'asdfghjkl', leader: ',' } });
    h.ed.setPosition({ lineNumber: 1, column: 1 });
    sendKeys(',yiw');
    assert.equal(sysClip, 'XYZSELECT', 'custom leader ,yiw yanks word to system clipboard');
    recv('setOptions', { bquiVim: { editor: true, navigation: true, hintChars: 'asdfghjkl', leader: ' ' } });

    // <leader>f opens GUI hints when navigation=true.
    postedEnvs.length = 0;
    sendKeys(' f');
    assert.deepEqual(lastApp('vimNav'), { action: 'hints' }, '<leader>f triggers GUI hints');

    // Ctrl+W emits clear WINDOW status prompt.
    postedEnvs.length = 0;
    sendKey('w', { ctrlKey: true });
    assert.deepEqual(lastApp('vimMode'), { mode: 'WINDOW', pending: '⌃W (hjklw)' }, 'Ctrl+W emits clear WINDOW prompt');
    sendKey('Escape');
    assert.equal(sandbox.window.bqui.vimState().mode, 'NORMAL');

    // gd triggers Go to Definition and K triggers Show Hover (deferred past keydown).
    h.actionRuns.length = 0;
    sendKeys('gd');
    sendKey('K');
    await new Promise(r => setTimeout(r, 10));
    assert.ok(h.actionRuns.includes('editor.action.revealDefinition'), 'gd triggers revealDefinition');
    assert.ok(h.actionRuns.includes('editor.action.showHover'), 'K triggers showHover');

    // Escape and cursor motions dismiss visible hover.
    triggeredCommands.length = 0;
    contextKeys.hoverVisible = true;
    sendKey('Escape');
    assert.ok(triggeredCommands.some(c => c.cmd === 'editor.action.hideHover'), 'Esc hides visible hover');
    contextKeys.hoverVisible = true;
    triggeredCommands.length = 0;
    sendKey('j');
    assert.ok(triggeredCommands.some(c => c.cmd === 'editor.action.hideHover'), 'motion hides visible hover');
    contextKeys.hoverVisible = false;

    // ---- Hop (<leader>h) tests ----
    recv('setText', {
      doc: 'hop1',
      path: '/tmp/hop1.sql',
      text: 'SELECT alpha, beta, gamma\nFROM delta_table\nWHERE epsilon = 42\nORDER BY zeta',
    });

    // <leader>hh (words anywhere): closest target gets 'a' (first hint_char).
    h.ed.setPosition({ lineNumber: 1, column: 1 });
    sendKeys(' hh');
    assert.equal(sandbox.window.bqui.vimState().mode, 'HOP', '<leader>hh enters HOP mode');
    sendKey('a'); // closest word to (1,1) is 'alpha' at (1,8)
    assert.equal(sandbox.window.bqui.vimState().mode, 'NORMAL', 'hop exits to NORMAL after jump');
    assert.deepEqual([h.ed.getPosition().lineNumber, h.ed.getPosition().column], [1, 8], '<leader>hh jumps to closest word');

    // <leader>hj (words below/after cursor) skips words before cursor.
    h.ed.setPosition({ lineNumber: 2, column: 1 }); // on 'FROM'
    sendKeys(' hj');
    assert.equal(sandbox.window.bqui.vimState().mode, 'HOP');
    sendKey('a'); // closest word strictly after (2,1) is 'delta_table' at (2,6)
    assert.deepEqual([h.ed.getPosition().lineNumber, h.ed.getPosition().column], [2, 6], '<leader>hj jumps forward/below');

    // <leader>hk (words above/before cursor) skips words after cursor.
    h.ed.setPosition({ lineNumber: 2, column: 6 }); // on 'delta_table'
    sendKeys(' hk');
    assert.equal(sandbox.window.bqui.vimState().mode, 'HOP');
    sendKey('a'); // closest word strictly before (2,6) is 'FROM' at (2,1)
    assert.deepEqual([h.ed.getPosition().lineNumber, h.ed.getPosition().column], [2, 1], '<leader>hk jumps backward/above');

    // <leader>hl (line starts skip whitespace, excluding cursor line).
    h.ed.setPosition({ lineNumber: 1, column: 1 });
    sendKeys(' hl');
    assert.equal(sandbox.window.bqui.vimState().mode, 'HOP');
    sendKey('a'); // closest non-cursor line is line 2 col 1
    assert.deepEqual([h.ed.getPosition().lineNumber, h.ed.getPosition().column], [2, 1], '<leader>hl jumps to line start');

    // <leader>hf (1-char forward on current line): sole occurrence jumps immediately!
    h.ed.setPosition({ lineNumber: 1, column: 1 });
    sendKeys(' hfg'); // only one 'g' on line 1 ('gamma' at col 21)
    assert.equal(sandbox.window.bqui.vimState().mode, 'NORMAL', 'sole occurrence jumps immediately without label phase');
    assert.deepEqual([h.ed.getPosition().lineNumber, h.ed.getPosition().column], [1, 21], '<leader>hf sole-occurrence jump');

    // <leader>hF (1-char backward on current line): sole occurrence jumps immediately.
    sendKeys(' hFb'); // 'beta' at col 15
    assert.deepEqual([h.ed.getPosition().lineNumber, h.ed.getPosition().column], [1, 15], '<leader>hF backward jump');

    // <leader>ht / <leader>hT (till 1-char forward/backward on current line, offset -1/+1).
    h.ed.setPosition({ lineNumber: 1, column: 1 });
    sendKeys(' htg'); // 'g' at col 21 -> lands at col 20 (space before gamma)
    assert.deepEqual([h.ed.getPosition().lineNumber, h.ed.getPosition().column], [1, 20], '<leader>ht lands 1 char before match');
    sendKeys(' hTb'); // 'b' at col 15 -> lands at col 16 ('e' in beta)
    assert.deepEqual([h.ed.getPosition().lineNumber, h.ed.getPosition().column], [1, 16], '<leader>hT lands 1 char after match');

    // <leader>ha (1-char anywhere in viewport): sole occurrence '4' on line 3 col 17.
    h.ed.setPosition({ lineNumber: 1, column: 1 });
    sendKeys(' ha4');
    assert.deepEqual([h.ed.getPosition().lineNumber, h.ed.getPosition().column], [3, 17], '<leader>ha jumps across lines');

    // Visual Hop extends selection to hopped word.
    h.ed.setPosition({ lineNumber: 1, column: 1 });
    sendKeys('v hw');
    assert.equal(sandbox.window.bqui.vimState().mode, 'HOP');
    sendKey('a'); // jumps to 'alpha' (1,8)
    assert.equal(sandbox.window.bqui.vimState().mode, 'VISUAL', 'Visual Hop stays in VISUAL mode');
    assert.equal(h.ed.getModel().getValueInRange(h.ed.getSelection()), 'SELECT a', 'Visual Hop extends selection to target');
    sendKey('Escape');

    // Operator-pending Hop: d<leader>hw deletes up to hopped word.
    recv('setText', { doc: 'hop-op', path: '/tmp/hop-op.sql', text: 'SELECT alpha beta' });
    h.ed.setPosition({ lineNumber: 1, column: 1 });
    sendKeys('d hwa'); // deletes 'SELECT ' up to 'alpha'
    assert.equal(h.ed.getModel().getValue(), 'alpha beta', 'd<leader>hw deletes up to hopped word');

    // Escape cancels active Hop cleanly with zero cursor movement (needs >= 2 targets so label phase opens).
    recv('setText', { doc: 'hop-esc', path: '/tmp/hop-esc.sql', text: 'alpha beta gamma' });
    h.ed.setPosition({ lineNumber: 1, column: 1 });
    sendKeys(' hw');
    assert.equal(sandbox.window.bqui.vimState().mode, 'HOP');
    sendKey('Escape');
    assert.equal(sandbox.window.bqui.vimState().mode, 'NORMAL', 'Esc cancels HOP cleanly');
    assert.deepEqual([h.ed.getPosition().lineNumber, h.ed.getPosition().column], [1, 1], 'Esc cancel leaves cursor untouched');
  } finally {
    sandbox.navigator.clipboard = origClip;
  }
}

// =========================================================================
// 24. Underscore (_) motion: Normal, [count]_, Visual, linewise ops, "_d_, multi-cursor
// =========================================================================
recv('setText', {
  doc: 'doc-underscore',
  path: '/tmp/underscore.sql',
  text: 'SELECT alpha\n  FROM (tbl_one)\n    WHERE x = 1\n\n  ORDER BY x',
});

// Normal mode _ (Shift+-) moves to first non-blank on current line and resets sticky $.
h.ed.setPosition({ lineNumber: 2, column: 1 });
sendKey('$');
assert.equal(h.ed.getPosition().column, 16, '$ moves to EOL');
assert.equal(sendKey('_', { shiftKey: true, code: 'Minus' }).defaultPrevented, true, '_ consumed in Normal mode');
assert.deepEqual([h.ed.getPosition().lineNumber, h.ed.getPosition().column], [2, 3], '_ moves to first non-blank');
sendKey('j');
assert.deepEqual([h.ed.getPosition().lineNumber, h.ed.getPosition().column], [3, 3], '_ resets sticky desiredCols from $');

// On a non-indented line, _ moves to col 1; on a blank line, stays at col 1.
h.ed.setPosition({ lineNumber: 1, column: 10 });
sendKey('_');
assert.deepEqual([h.ed.getPosition().lineNumber, h.ed.getPosition().column], [1, 1], '_ moves to col 1 on unindented line');
h.ed.setPosition({ lineNumber: 4, column: 1 });
sendKey('_');
assert.deepEqual([h.ed.getPosition().lineNumber, h.ed.getPosition().column], [4, 1], '_ on blank line stays at col 1');

// [count]_ moves count-1 lines downward to first non-blank (clamped at EOF).
h.ed.setPosition({ lineNumber: 1, column: 10 });
sendKeys('2_');
assert.deepEqual([h.ed.getPosition().lineNumber, h.ed.getPosition().column], [2, 3], '2_ moves 1 line down to first non-blank');
sendKeys('99_');
assert.deepEqual([h.ed.getPosition().lineNumber, h.ed.getPosition().column], [5, 3], '99_ clamps to last line first non-blank');

// Visual mode v_ extends to first non-blank; V2_ extends 1 line down.
h.ed.setPosition({ lineNumber: 2, column: 6 }); // 'M' in '  FROM (tbl_one)'
sendKeys('v_');
assert.equal(h.ed.getModel().getValueInRange(h.ed.getSelection()), 'FROM', 'v_ extends selection to first non-blank');
sendKey('Escape');

h.ed.setPosition({ lineNumber: 2, column: 10 });
sendKeys('V2_');
assert.equal(h.ed.getSelection().startLineNumber, 2);
assert.equal(h.ed.getSelection().endLineNumber, 3, 'V2_ extends visual-line by 1 line');
sendKey('Escape');

// Multi-cursor _ moves every cursor to first non-blank of its line.
h.ed.setSelections([
  new Selection(2, 12, 2, 12),
  new Selection(3, 12, 3, 12),
  new Selection(5, 10, 5, 10),
], 'vim');
sendKey('_');
assert.deepEqual(
  Array.from(h.ed.getSelections(), s => `${s.positionLineNumber}:${s.positionColumn}`),
  ['2:3', '3:5', '5:3'],
  'multi-cursor _ moves each cursor to its line first non-blank',
);

// Linewise operators with _: y_, d_, 2d_, d2_, c_, >_, <_, "_d_, dot-repeat, plus f_ / r_ controls.
recv('setText', { doc: 'doc-u-ops', path: '/tmp/uops.sql', text: '  line_one\n  line_two\n  line_three\n  line_four' });
h.ed.setPosition({ lineNumber: 1, column: 5 });
sendKeys('y_');
sendKey('p');
assert.equal(h.ed.getModel().getValue(), '  line_one\n  line_one\n  line_two\n  line_three\n  line_four', 'y_ yanks linewise');

h.ed.setPosition({ lineNumber: 2, column: 5 });
sendKeys('d_');
assert.equal(h.ed.getModel().getValue(), '  line_one\n  line_two\n  line_three\n  line_four', 'd_ deletes current line linewise');
assert.deepEqual([h.ed.getPosition().lineNumber, h.ed.getPosition().column], [2, 3], 'd_ lands on first non-blank');

// Black-hole register "_ combined with _ motion leaves unnamed register intact.
sendKeys('"_d_');
assert.equal(h.ed.getModel().getValue(), '  line_one\n  line_three\n  line_four', '"_d_ deletes current line');
sendKey('p');
assert.equal(h.ed.getModel().getLineContent(3), '  line_one', '"_d_ did not overwrite unnamed register');

// 2d_ and dot-repeat.
recv('setText', { doc: 'doc-u-2d', path: '/tmp/u2d.sql', text: 'a\nb\nc\nd\ne' });
h.ed.setPosition({ lineNumber: 1, column: 1 });
sendKeys('2d_');
assert.equal(h.ed.getModel().getValue(), 'c\nd\ne', '2d_ deletes 2 lines');
sendKey('.');
assert.equal(h.ed.getModel().getValue(), 'e', 'dot repeats 2d_');

// c_ changes current line preserving indent.
recv('setText', { doc: 'doc-u-c', path: '/tmp/uc.sql', text: '  SELECT old\nFROM t' });
h.ed.setPosition({ lineNumber: 1, column: 8 });
sendKeys('c_');
typeInInsert('SELECT new');
sendKey('Escape');
assert.equal(h.ed.getModel().getValue(), '  SELECT new\nFROM t', 'c_ changes line preserving indent');

// >_ / <_ indent/dedent current line.
sendKeys('>_');
assert.equal(h.ed.getModel().getLineContent(1), '    SELECT new', '>_ indents line');
sendKeys('<_');
assert.equal(h.ed.getModel().getLineContent(1), '  SELECT new', '<_ dedents line');

// f_ still finds '_' on the line (prefix takes precedence over motion).
recv('setText', { doc: 'doc-u-f', path: '/tmp/uf.sql', text: 'SELECT tbl_one' });
h.ed.setPosition({ lineNumber: 1, column: 1 });
sendKeys('f_');
assert.equal(h.ed.getPosition().column, 11, 'f_ finds underscore character');

// =========================================================================
// 25. Unified <leader> chords, <leader>D black-hole, gr* LSP, gO, gcc, gt/gT
// =========================================================================
{
  recv('setOptions', { bquiVim: { editor: true, navigation: true, hintChars: 'asdfghjkl', leader: ' ' } });
  recv('setText', {
    doc: 'doc-phase1',
    path: '/tmp/p1.sql',
    text: 'SELECT customer_id, order_date\nFROM orders\nWHERE total > 10',
  });
  h.ed.setPosition({ lineNumber: 1, column: 10 }); // inside 'customer_id'

  // <leader>s emits pending '␣s', then k dispatches search.keymaps.
  postedEnvs.length = 0;
  sendKeys(' s');
  assert.deepEqual(lastApp('vimMode'), { mode: 'NORMAL', pending: '␣s' }, '<leader>s emits ␣s pending prefix');
  sendKey('k');
  assert.deepEqual(lastApp('vimNav'), { action: 'leader', leader: 'search.keymaps' }, '<leader>sk emits search.keymaps');
  assert.deepEqual(lastApp('vimMode'), { mode: 'NORMAL', pending: '' });

  // <leader>sw sends word under cursor.
  postedEnvs.length = 0;
  sendKeys(' sw');
  assert.deepEqual(
    lastApp('vimNav'),
    { action: 'leader', leader: 'search.word', word: 'customer_id' },
    '<leader>sw extracts identifier under cursor',
  );

  // Visual <leader>sw sends selected text and returns to NORMAL.
  h.ed.setPosition({ lineNumber: 2, column: 6 }); // 'orders'
  postedEnvs.length = 0;
  sendKeys('ve sw');
  assert.deepEqual(
    lastApp('vimNav'),
    { action: 'leader', leader: 'search.word', word: 'orders' },
    'Visual <leader>sw extracts visual selection',
  );
  assert.equal(sandbox.window.bqui.vimState().mode, 'NORMAL', 'Visual <leader>sw exits to NORMAL');

  // Other <leader>s*, <leader><leader>, <leader>?, <leader>cf, <leader>lt/lT, <leader>pv/po/pe.
  const leaderCases = [
    [' sf', { action: 'leader', leader: 'search.files' }],
    [' sg', { action: 'leader', leader: 'search.grep' }],
    [' s.', { action: 'leader', leader: 'search.recent' }],
    [' sr', { action: 'leader', leader: 'search.resume' }],
    [' sd', { action: 'leader', leader: 'view.diagnostics' }],
    [' sh', { action: 'leader', leader: 'view.help' }],
    ['  ', { action: 'leader', leader: 'search.all' }],
    [' ?', { action: 'whichkey' }],
    [' cf', { action: 'leader', leader: 'code.format' }],
    [' lt', { action: 'leader', leader: 'view.diagnostics' }],
    [' lT', { action: 'leader', leader: 'view.diagnostics' }],
    [' pv', { action: 'leader', leader: 'pane.queries' }],
    [' po', { action: 'leader', leader: 'pane.queries' }],
    [' pe', { action: 'leader', leader: 'pane.explorer' }],
  ];
  for (const [keys, expected] of leaderCases) {
    postedEnvs.length = 0;
    sendKeys(keys);
    assert.deepEqual(lastApp('vimNav'), expected, `keys ${JSON.stringify(keys)} -> ${JSON.stringify(expected)}`);
  }

  // <leader>ld triggers showHover.
  h.actionRuns.length = 0;
  sendKeys(' ld');
  await new Promise(r => setTimeout(r, 10));
  assert.ok(h.actionRuns.includes('editor.action.showHover'), '<leader>ld triggers showHover');

  // <leader>D black-hole delete in Normal and Visual leaves unnamed register intact.
  recv('setText', { doc: 'doc-bh', path: '/tmp/bh.sql', text: 'keep_me\ndelete_one delete_two\ndelete_line' });
  h.ed.setPosition({ lineNumber: 1, column: 1 });
  sendKeys('yiw'); // unnamed register = 'keep_me'
  h.ed.setPosition({ lineNumber: 2, column: 1 });
  sendKeys(' Dw');
  assert.equal(h.ed.getModel().getLineContent(2), 'delete_two', '<leader>Dw deletes word');
  sendKeys('ve D');
  assert.equal(h.ed.getModel().getLineContent(2), '', 'Visual <leader>D deletes selection');
  h.ed.setPosition({ lineNumber: 3, column: 1 });
  sendKeys(' Dd');
  assert.equal(h.ed.getModel().getValue(), 'keep_me\n', '<leader>Dd deletes line');
  h.ed.setPosition({ lineNumber: 2, column: 1 });
  sendKey('P');
  assert.equal(h.ed.getModel().getLineContent(2), 'keep_me', '<leader>D never overwrote unnamed register');

  // gr* LSP actions (gra, grn, grr, grd), gO, and gcc / gc comment toggle.
  postedEnvs.length = 0;
  h.actionRuns.length = 0;
  sendKeys('gr');
  assert.deepEqual(lastApp('vimMode'), { mode: 'NORMAL', pending: 'gr' }, 'gr emits gr pending prefix');
  sendKey('a');
  sendKeys('grn');
  sendKeys('grr');
  sendKeys('grd');
  sendKeys('gO');
  sendKeys('gcc');
  assert.deepEqual(h.actionRuns, [
    'editor.action.quickFix',
    'editor.action.rename',
    'editor.action.goToReferences',
    'editor.action.revealDefinition',
    'editor.action.quickOutline',
    'editor.action.commentLine',
  ], 'gr*, gO, and gcc run matching Monaco editor actions');

  // Visual gc toggles line comments and exits to NORMAL.
  h.actionRuns.length = 0;
  sendKeys('Vgc');
  assert.deepEqual(h.actionRuns, ['editor.action.commentLine'], 'Visual gc triggers commentLine');
  assert.equal(sandbox.window.bqui.vimState().mode, 'NORMAL', 'Visual gc exits to NORMAL');

  // gt, 2gt, gT emit tab navigation when navigation=true, and not when navigation=false.
  postedEnvs.length = 0;
  sendKeys('gt');
  assert.deepEqual(lastApp('vimNav'), { action: 'tab', dir: 'next', count: 0 }, 'gt emits next tab');
  postedEnvs.length = 0;
  sendKeys('2gt');
  assert.deepEqual(lastApp('vimNav'), { action: 'tab', dir: 'next', count: 2 }, '2gt emits tab count 2');
  postedEnvs.length = 0;
  sendKeys('gT');
  assert.deepEqual(lastApp('vimNav'), { action: 'tab', dir: 'prev', count: 0 }, 'gT emits prev tab');

  recv('setOptions', { bquiVim: { editor: true, navigation: false, hintChars: 'asdfghjkl', leader: ' ' } });
  postedEnvs.length = 0;
  sendKeys('gt');
  assert.equal(lastApp('vimNav'), undefined, 'gt does not emit vimNav when navigation=false');
  // Global editor <leader>sk still works when navigation=false!
  sendKeys(' sk');
  assert.deepEqual(lastApp('vimNav'), { action: 'leader', leader: 'search.keymaps' }, '<leader>sk works with editor=true, navigation=false');
  recv('setOptions', { bquiVim: { editor: true, navigation: true, hintChars: 'asdfghjkl', leader: ' ' } });
}

// =========================================================================
// 26. Focused hover scrolling across setModel() View DOM replacement
// =========================================================================
{
  // Switch file paths AFTER Vim was enabled so ed.setModel() replaces
  // ed.getDomNode() just as CodeEditorWidget does in Monaco.
  const domBefore = h.ed.getDomNode();
  recv('setText', { doc: 'doc-hover-scroll', path: '/tmp/hover_scroll.sql', text: 'SELECT * FROM wide_table\n' });
  const domAfter = h.ed.getDomNode();
  assert.notEqual(domAfter, domBefore, 'setModel replaces ed.getDomNode()');

  let scrollTop = 0;
  let scrollLeft = 0;
  let visible = true;
  const dims = { width: 240, scrollWidth: 600, height: 250, scrollHeight: 1200 };
  const scrollbar = {
    getScrollPosition: () => ({ scrollTop, scrollLeft }),
    getScrollDimensions: () => dims,
    setScrollPosition(p) {
      if (typeof p.scrollTop === 'number') scrollTop = Math.max(0, Math.min(p.scrollTop, dims.scrollHeight - dims.height));
      if (typeof p.scrollLeft === 'number') scrollLeft = Math.max(0, Math.min(p.scrollLeft, dims.scrollWidth - dims.width));
    },
  };
  const hoverEl = sandbox.document.createElement('div');
  hoverEl.className = 'monaco-hover';
  hoverEl.closest = sel => (sel === '.monaco-hover' ? hoverEl : null);
  domAfter.appendChild(hoverEl);
  domAfter.contains = node => node === hoverEl || domAfter.children.includes(node);

  h.ed.setContribution('editor.contrib.contentHover', {
    get isHoverVisible() { return visible; },
    _contentWidget: {
      containsNode: node => node === hoverEl,
      _contentHoverWidget: { _hover: { scrollbar } },
    },
    hideContentHover() { visible = false; },
    scrollDown() { scrollbar.setScrollPosition({ scrollTop: scrollTop + 20 }); },
    scrollUp() { scrollbar.setScrollPosition({ scrollTop: scrollTop - 20 }); },
    scrollRight() { scrollbar.setScrollPosition({ scrollLeft: scrollLeft + 30 }); },
    scrollLeft() { scrollbar.setScrollPosition({ scrollLeft: scrollLeft - 30 }); },
    pageDown() { scrollbar.setScrollPosition({ scrollTop: scrollTop + dims.height }); },
    pageUp() { scrollbar.setScrollPosition({ scrollTop: scrollTop - dims.height }); },
    goToTop() { scrollbar.setScrollPosition({ scrollTop: 0 }); },
    goToBottom() { scrollbar.setScrollPosition({ scrollTop: dims.scrollHeight }); },
  });

  sandbox.document.activeElement = hoverEl;

  // j / k line scroll
  assert.equal(h.dispatchWindowKey('j').defaultPrevented, true, 'j handled on focused hover after setModel');
  assert.equal(scrollTop, 20, 'j scrolls down 1 line');
  h.dispatchWindowKey('k');
  assert.equal(scrollTop, 0, 'k scrolls up 1 line');

  // Ctrl+D / Ctrl+U half-page scroll (250 / 2 = 125), both standard e.key and
  // WebKit/AppKit control-character e.key ('\x04' / '\x15').
  h.dispatchWindowKey('d', { ctrlKey: true });
  assert.equal(scrollTop, 125, 'Ctrl+D scrolls down half page');
  h.dispatchWindowKey('u', { ctrlKey: true });
  assert.equal(scrollTop, 0, 'Ctrl+U scrolls up half page');
  h.dispatchWindowKey('\x04', { ctrlKey: true, code: 'KeyD', keyCode: 68 });
  assert.equal(scrollTop, 125, 'Ctrl+D control char \\x04 scrolls down half page');
  h.dispatchWindowKey('\x15', { ctrlKey: true, code: 'KeyU', keyCode: 85 });
  assert.equal(scrollTop, 0, 'Ctrl+U control char \\x15 scrolls up half page');

  // Ctrl+F / Ctrl+B full-page scroll (250)
  h.dispatchWindowKey('f', { ctrlKey: true });
  assert.equal(scrollTop, 250, 'Ctrl+F scrolls down full page');
  h.dispatchWindowKey('b', { ctrlKey: true });
  assert.equal(scrollTop, 0, 'Ctrl+B scrolls up full page');

  // G / gg bottom and top jump
  h.dispatchWindowKey('G', { shiftKey: true });
  assert.equal(scrollTop, 950, 'G jumps to bottom of hover');
  h.dispatchWindowKey('g');
  assert.equal(scrollTop, 950, 'single g waits for second g');
  h.dispatchWindowKey('g');
  assert.equal(scrollTop, 0, 'gg jumps to top of hover');

  // l / h / $ / 0 horizontal scroll
  h.dispatchWindowKey('l');
  assert.equal(scrollLeft, 30, 'l scrolls hover right');
  h.dispatchWindowKey('h');
  assert.equal(scrollLeft, 0, 'h scrolls hover left');
  h.dispatchWindowKey('$', { shiftKey: true });
  assert.equal(scrollLeft, 360, '$ scrolls hover to right edge');
  h.dispatchWindowKey('0');
  assert.equal(scrollLeft, 0, '0 scrolls hover to left edge');

  // Cmd+C passes through untouched for copying selected hover text.
  assert.equal(h.dispatchWindowKey('c', { metaKey: true }).defaultPrevented, false, 'Cmd+C passes through');

  // q closes focused hover and restores focus to editor.
  assert.equal(h.dispatchWindowKey('q').defaultPrevented, true, 'q closes focused hover');
  assert.equal(visible, false, 'q hides hover');
  assert.equal(sandbox.document.activeElement, domAfter, 'q restores focus to editor');
}

// =========================================================================
// 27. Visual Block mode (Ctrl+V / V-BLOCK): selection, I/A/c/C/d/D/r/y/p/P/o/O/.
// =========================================================================
{
  // 26a. Enter V-BLOCK with Ctrl+V, keep cursor on anchor column across j/h/l,
  // toggle off with Ctrl+V, switch v <-> V <-> Ctrl+V, and exit on mouse click/drag.
  recv('setText', {
    doc: 'vb-modes',
    path: '/tmp/vb-modes.sql',
    text: 'SELECT col_a,\n       col_b,\n       col_c\nFROM tbl',
  });
  const cursorPos = () => {
    const p = h.ed.getPosition();
    return { lineNumber: p.lineNumber, column: p.column };
  };
  const blockRanges = () => h.decos
    .filter(d => d.options && d.options.className === 'bqui-vim-block-sel')
    .map(d => [d.range.startLineNumber, d.range.startColumn, d.range.endLineNumber, d.range.endColumn]);

  h.ed.setPosition({ lineNumber: 1, column: 8 }); // on 'c' of col_a
  assert.equal(sendKey('v', { ctrlKey: true }).defaultPrevented, true, 'Ctrl+V consumed in Normal mode');
  assert.equal(sandbox.window.bqui.vimState().mode, 'V-BLOCK');
  assert.deepEqual(lastApp('vimMode'), { mode: 'V-BLOCK', pending: '' });
  assert.equal(h.ed.getSelections().length, 1, 'V-BLOCK keeps 1 collapsed cursor on head');
  assert.equal(h.ed.getSelections()[0].isEmpty(), true, 'V-BLOCK cursor selection is collapsed');
  assert.deepEqual(cursorPos(), { lineNumber: 1, column: 8 }, 'Ctrl+V does not shift cursor right');
  assert.deepEqual(blockRanges(), [[1, 8, 1, 9]], 'Ctrl+V highlights only the anchor cell');

  // Vertical extend with jj stays strictly on column 8.
  sendKeys('jj');
  assert.deepEqual(cursorPos(), { lineNumber: 3, column: 8 }, 'jj keeps cursor on original column 8');
  assert.deepEqual(blockRanges(), [[1, 8, 1, 9], [2, 8, 2, 9], [3, 8, 3, 9]], 'jj highlights only column 8 across lines 1..3');

  // Extend right (l), return to original column (h), extend left (h), return to original column (l).
  sendKey('l');
  assert.deepEqual(cursorPos(), { lineNumber: 3, column: 9 }, 'l moves cursor 1 cell right to col 9');
  assert.deepEqual(blockRanges(), [[1, 8, 1, 10], [2, 8, 2, 10], [3, 8, 3, 10]], 'l highlights cols 8..9');
  sendKey('h');
  assert.deepEqual(cursorPos(), { lineNumber: 3, column: 8 }, 'h returns cursor to original col 8 without skipping');
  assert.deepEqual(blockRanges(), [[1, 8, 1, 9], [2, 8, 2, 9], [3, 8, 3, 9]], 'h narrows back to only original col 8');
  sendKey('h');
  assert.deepEqual(cursorPos(), { lineNumber: 3, column: 7 }, 'second h moves cursor left to col 7');
  assert.deepEqual(blockRanges(), [[1, 7, 1, 9], [2, 7, 2, 9], [3, 7, 3, 9]], 'second h highlights cols 7..8');
  sendKey('l');
  assert.deepEqual(cursorPos(), { lineNumber: 3, column: 8 }, 'l returns cursor from left to original col 8 without skipping');
  assert.deepEqual(blockRanges(), [[1, 8, 1, 9], [2, 8, 2, 9], [3, 8, 3, 9]], 'l narrows back to only original col 8');

  // Ctrl+V again exits V-BLOCK to single-cursor NORMAL and clears block highlight.
  sendKey('v', { ctrlKey: true });
  assert.equal(sandbox.window.bqui.vimState().mode, 'NORMAL');
  assert.equal(h.ed.getSelections().length, 1);
  assert.deepEqual(cursorPos(), { lineNumber: 3, column: 8 });
  assert.deepEqual(blockRanges(), [], 'exiting V-BLOCK clears block highlight');

  // Deleting a 1-column vertical block deletes only that original column.
  h.ed.setPosition({ lineNumber: 1, column: 8 });
  sendKey('v', { ctrlKey: true });
  sendKeys('2jd');
  assert.equal(h.ed.getModel().getValue(), 'SELECT ol_a,\n       ol_b,\n       ol_c\nFROM tbl', '1-column V-BLOCK d deletes only original col 8');
  assert.deepEqual(blockRanges(), [], 'V-BLOCK d clears block highlight');
  sendKey('u');

  // Switch v -> Ctrl+V -> V -> Ctrl+V -> Esc.
  h.ed.setPosition({ lineNumber: 1, column: 8 });
  sendKeys('v2j2l');
  assert.equal(sandbox.window.bqui.vimState().mode, 'VISUAL');
  sendKey('v', { ctrlKey: true });
  assert.equal(sandbox.window.bqui.vimState().mode, 'V-BLOCK');
  assert.equal(h.ed.getSelections().length, 1, 'V-BLOCK keeps 1 cursor at head while highlighting all rows');
  assert.deepEqual(cursorPos(), { lineNumber: 3, column: 10 }, 'v->Ctrl+V places cursor on head cell');
  assert.deepEqual(blockRanges(), [[1, 8, 1, 11], [2, 8, 2, 11], [3, 8, 3, 11]], 'V-BLOCK paints 1 decoration per row');
  sendKey('V');
  assert.equal(sandbox.window.bqui.vimState().mode, 'V-LINE');
  assert.deepEqual(blockRanges(), [], 'switching V-BLOCK -> V-LINE clears block highlight');
  sendKey('v', { ctrlKey: true });
  assert.equal(sandbox.window.bqui.vimState().mode, 'V-BLOCK');
  assert.equal(blockRanges().length, 3, 'switching V-LINE -> V-BLOCK paints 3 rows');
  sendKey('Escape');
  assert.equal(sandbox.window.bqui.vimState().mode, 'NORMAL');
  assert.equal(h.ed.getSelections().length, 1);
  assert.deepEqual(blockRanges(), [], 'Esc clears block highlight');

  // External mouse click or drag exits V-BLOCK and clears block highlight.
  h.ed.setPosition({ lineNumber: 1, column: 8 });
  sendKey('v', { ctrlKey: true });
  sendKey('j');
  assert.equal(blockRanges().length, 2);
  h.ed.setSelections([new h.Selection(4, 1, 4, 1)], 'mouse');
  assert.equal(sandbox.window.bqui.vimState().mode, 'NORMAL', 'mouse click exits V-BLOCK to NORMAL');
  assert.deepEqual(blockRanges(), [], 'mouse click clears block highlight');
  h.ed.setPosition({ lineNumber: 1, column: 8 });
  sendKey('v', { ctrlKey: true });
  sendKey('j');
  h.ed.setSelections([new h.Selection(4, 1, 4, 5)], 'mouse');
  assert.equal(sandbox.window.bqui.vimState().mode, 'VISUAL', 'mouse drag switches V-BLOCK to VISUAL');
  assert.deepEqual(blockRanges(), [], 'mouse drag clears block highlight');
  sendKey('Escape');

  // 26b. Block I (insert before block) with short/empty middle line + virtual column preservation + 1-step undo + dot repeat.
  recv('setText', {
    doc: 'vb-insert',
    path: '/tmp/vb-insert.sql',
    text: '  col_a INT64,\n\n  col_b STRING,\n  x\n  col_c DATE',
  });
  h.ed.setPosition({ lineNumber: 1, column: 3 }); // col 3 ('c')
  sendKey('v', { ctrlKey: true });
  sendKeys('4j'); // crosses empty line 2 and short line 4 ('  x' has length 3, so col 3 exists on line 4!)
  sendKey('I');
  assert.equal(sandbox.window.bqui.vimState().mode, 'INSERT');
  typeInInsert('src_');
  sendKey('Escape');
  assert.equal(sandbox.window.bqui.vimState().mode, 'NORMAL');
  assert.equal(h.ed.getSelections().length, 1, 'Esc after V-BLOCK I collapses back to 1 Normal cursor');
  assert.equal(
    h.ed.getModel().getValue(),
    '  src_col_a INT64,\n\n  src_col_b STRING,\n  src_x\n  src_col_c DATE',
    'V-BLOCK I inserts at col 3 across non-short lines while skipping empty line 2',
  );
  sendKey('u');
  assert.equal(
    h.ed.getModel().getValue(),
    '  col_a INT64,\n\n  col_b STRING,\n  x\n  col_c DATE',
    'V-BLOCK I undoes in ONE step',
  );

  // At column 1, V-BLOCK I ALSO inserts on empty lines (Vim :help v_b_I).
  h.ed.setPosition({ lineNumber: 1, column: 1 });
  sendKey('v', { ctrlKey: true });
  sendKeys('2jI');
  typeInInsert('-- ');
  sendKey('Escape');
  assert.equal(
    h.ed.getModel().getValue(),
    '--   col_a INT64,\n-- \n--   col_b STRING,\n  x\n  col_c DATE',
    'V-BLOCK I at column 1 inserts on empty line too',
  );
  // Dot-repeat '.' at line 4 col 1 repeats the 3-row block insert (clamped to EOF lines 4..5).
  h.ed.setPosition({ lineNumber: 4, column: 1 });
  sendKey('.');
  assert.equal(
    h.ed.getModel().getValue(),
    '--   col_a INT64,\n-- \n--   col_b STRING,\n--   x\n--   col_c DATE',
    'dot-repeat replays V-BLOCK I',
  );

  // 26c. Block A (append after rectangular block pads short lines; $ + A appends at each line's own EOL without padding).
  recv('setText', {
    doc: 'vb-append',
    path: '/tmp/vb-append.sql',
    text: 'SELECT a\nFROM t\nWHERE x = 1',
  });
  h.ed.setPosition({ lineNumber: 1, column: 8 }); // col 8 ('a'); line 2 'FROM t' is only 6 chars!
  sendKey('v', { ctrlKey: true });
  sendKeys('2jA');
  typeInInsert(' -- note');
  sendKey('Escape');
  assert.equal(h.ed.getSelections().length, 1);
  assert.equal(
    h.ed.getModel().getValue(),
    'SELECT a -- note\nFROM t   -- note\nWHERE x  -- note= 1',
    'rectangular V-BLOCK A pads short line 2 to column 8 and inserts after column 8 on all rows',
  );
  sendKey('u');
  assert.equal(
    h.ed.getModel().getValue(),
    'SELECT a\nFROM t\nWHERE x = 1',
    'u undoes both typed text and rectangular padding in ONE step',
  );

  // Ctrl+V + 2j + $ + A appends at each line's own EOL without padding.
  h.ed.setPosition({ lineNumber: 1, column: 1 });
  sendKey('v', { ctrlKey: true });
  sendKeys('2j$A');
  typeInInsert(',');
  sendKey('Escape');
  assert.equal(
    h.ed.getModel().getValue(),
    'SELECT a,\nFROM t,\nWHERE x = 1,',
    'V-BLOCK $ + A appends to each row EOL without padding',
  );

  // 26d. Block c (change), C (change to EOL), d (delete), D (delete to EOL), r (fill char), ~ / U / u, o / O corners.
  recv('setText', {
    doc: 'vb-ops',
    path: '/tmp/vb-ops.sql',
    text: 'aa_11_xx\nbb_22_yy\ncc_33_zz',
  });
  h.ed.setPosition({ lineNumber: 1, column: 4 }); // '1'
  sendKey('v', { ctrlKey: true });
  sendKeys('2jlc'); // select '11'/'22'/'33' and change
  typeInInsert('99');
  sendKey('Escape');
  assert.equal(h.ed.getSelections().length, 1);
  assert.equal(h.ed.getModel().getValue(), 'aa_99_xx\nbb_99_yy\ncc_99_zz', 'V-BLOCK c replaces rectangle across all rows');

  // r0 on middle block fills every cell with '0'.
  h.ed.setPosition({ lineNumber: 1, column: 4 });
  sendKey('v', { ctrlKey: true });
  sendKeys('2jlr0');
  assert.equal(h.ed.getModel().getValue(), 'aa_00_xx\nbb_00_yy\ncc_00_zz', 'V-BLOCK r0 fills rectangle with 0');

  // Corner swap o & O + U (uppercase block).
  h.ed.setPosition({ lineNumber: 1, column: 1 });
  sendKey('v', { ctrlKey: true });
  sendKeys('2jlo'); // anchor=(3,2), head=(1,1)
  assert.deepEqual(cursorPos(), { lineNumber: 1, column: 1 }, 'V-BLOCK o puts cursor on opposite corner (1,1)');
  sendKey('O');     // swap horizontal corners: anchor=(3,1), head=(1,2)
  assert.deepEqual(cursorPos(), { lineNumber: 1, column: 2 }, 'V-BLOCK O puts cursor on horizontal corner (1,2)');
  sendKey('U');
  assert.equal(h.ed.getModel().getValue(), 'AA_00_xx\nBB_00_yy\nCC_00_zz', 'V-BLOCK o/O corner swap + U uppercases cols 1..2');

  // V-BLOCK D deletes from block left column to EOL on every row.
  h.ed.setPosition({ lineNumber: 1, column: 6 }); // '_xx'
  sendKey('v', { ctrlKey: true });
  sendKeys('2jD');
  assert.equal(h.ed.getModel().getValue(), 'AA_00\nBB_00\nCC_00', 'V-BLOCK D deletes from block column to EOL on each row');

  // V-BLOCK C changes from block left column to EOL on every row.
  h.ed.setPosition({ lineNumber: 1, column: 4 }); // '00'
  sendKey('v', { ctrlKey: true });
  sendKeys('2jC');
  typeInInsert('id');
  sendKey('Escape');
  assert.equal(h.ed.getModel().getValue(), 'AA_id\nBB_id\nCC_id', 'V-BLOCK C changes from block column to EOL on each row');

  // 26e. Blockwise yank (y) + vertical paste (p / P), including short-line padding and past-EOF rows.
  recv('setText', {
    doc: 'vb-paste',
    path: '/tmp/vb-paste.sql',
    text: 'c1  | val\nc2  |\nc3  | end',
  });
  h.ed.setPosition({ lineNumber: 1, column: 1 });
  sendKey('v', { ctrlKey: true });
  sendKeys('2jly'); // blockwise yank ['c1', 'c2', 'c3']
  assert.equal(sandbox.window.bqui.vimState().mode, 'NORMAL');
  h.ed.setPosition({ lineNumber: 2, column: 5 }); // on '|' of line 2 ('c2  |' is short, and pasting 3 rows from line 2 extends to line 4 past EOF!)
  sendKey('p'); // paste blockwise AFTER column 5 -> column 6 across lines 2, 3, and new line 4!
  assert.equal(
    h.ed.getModel().getValue(),
    'c1  | val\nc2  |c1\nc3  |c2 end\n     c3',
    'blockwise p pastes rectangle vertically across existing lines and past EOF',
  );
  sendKey('u');
  assert.equal(h.ed.getModel().getValue(), 'c1  | val\nc2  |\nc3  | end', 'blockwise paste undoes in ONE step');
}

// Counted pastes share one allowance across all cursors. Intercept the
// proposed operations so the control does not build a multi-MiB model.
{
  const model = () => h.ed.getModel();
  function proposedBytes(keys) {
    const push = model().pushEditOperations;
    let bytes = 0;
    model().pushEditOperations = (_, edits) => {
      bytes += edits.reduce((sum, edit) => sum + Buffer.byteLength(edit.text), 0);
      return [];
    };
    try { sendKeys(keys); } finally { model().pushEditOperations = push; }
    return bytes;
  }
  recv('setText', { doc: 'source', path: 'source.sql', text: 'x'.repeat(1024) });
  recv('setOptions', { bquiVim: { editor: true, navigation: false } });
  h.ed.setPosition({ lineNumber: 1, column: 1 });
  sendKeys('"ayiw');
  recv('setText', { doc: 'paste', path: 'paste.sql', text: 'a\nb' });
  h.ed.setSelections([new Selection(1, 1, 1, 1), new Selection(2, 1, 2, 1)], 'vim');
  assert.equal(proposedBytes('"a8192p'), 16 << 20);
  h.ed.setSelections([new Selection(1, 1, 1, 1), new Selection(2, 1, 2, 1)], 'vim');
  assert.equal(proposedBytes('"a8193p'), 0);
  h.ed.setPosition({ lineNumber: 1, column: 1 });
  sendKey('i');
  model().pushEditOperations(h.ed.getSelections(), [
    { range: new Range(1, 1, 1, 1), text: 'v'.repeat(1 << 16) },
  ], () => {
    const cursor = [new Selection(1, 65537, 1, 65537)];
    h.ed.setSelections(cursor, 'keyboard');
    return cursor;
  });
  sendKey('Escape');
  assert.equal(proposedBytes('2.'), 2 << 16);
  assert.equal(proposedBytes('10000.'), 0);

  // Multi-cursor dot-repeat of 's' (change operator), V-BLOCK 'c' dot-repeat,
  // and Visual 'r' with multibyte UTF-8 characters all respect editBudget().
  const nineMiB = 'x'.repeat(9 << 20);
  recv('setText', { doc: 'vim-s-cap', path: 'vim-s-cap.sql', text: 'abc\ndef\nghi' });
  h.ed.setPosition({ lineNumber: 1, column: 1 });
  sendKey('s');
  model().pushEditOperations(h.ed.getSelections(), [
    { range: new Range(1, 1, 1, 1), text: nineMiB },
  ], () => {
    const cursor = [new Selection(1, nineMiB.length + 1, 1, nineMiB.length + 1)];
    h.ed.setSelections(cursor, 'keyboard');
    return cursor;
  });
  sendKey('Escape');
  h.ed.setSelections([new Selection(2, 1, 2, 1), new Selection(3, 1, 3, 1)], 'vim');
  assert.equal(proposedBytes('.'), 0, 'multi-cursor dot-repeat of s over 16 MiB rejected');

  recv('setText', { doc: 'vim-bc-cap', path: 'vim-bc-cap.sql', text: 'aaa\nbbb\nccc\nddd\neee\nfff' });
  h.ed.setPosition({ lineNumber: 1, column: 1 });
  sendKey('v', { ctrlKey: true });
  sendKeys('2jc');
  model().pushEditOperations(h.ed.getSelections(), [
    { range: new Range(1, 1, 1, 1), text: nineMiB },
  ], () => {
    const cursor = [new Selection(1, nineMiB.length + 1, 1, nineMiB.length + 1)];
    h.ed.setSelections(cursor, 'keyboard');
    return cursor;
  });
  sendKey('Escape');
  h.ed.setPosition({ lineNumber: 4, column: 1 });
  assert.equal(proposedBytes('.'), 0, 'V-BLOCK c dot-repeat over 16 MiB rejected');
  sendKeys('2j'); // V-BLOCK r replay check after normal V-BLOCK r
  h.ed.setPosition({ lineNumber: 1, column: 1 });
  sendKey('v', { ctrlKey: true });
  sendKeys('1jr0');
  h.ed.setPosition({ lineNumber: 4, column: 1 });
  sendKey('.');
  assert.equal(model().getLineContent(4), '0dd', 'V-BLOCK r dot-repeat works under cap');

  const fiveMiB = 'a'.repeat(5 << 20);
  recv('setText', { doc: 'vim-vr-cap', path: 'vim-vr-cap.sql', text: fiveMiB });
  h.ed.setPosition({ lineNumber: 1, column: 1 });
  sendKey('V');
  assert.equal(proposedBytes('r🎉'), 0, 'Visual r with 4-byte UTF-8 over 16 MiB rejected');
  sendKey('Escape');
}
