import assert from 'node:assert/strict';
import { createEditorHarness } from './editor_harness.mjs';

const h = await createEditorHarness({
  scripts: ['bqui-match.js', 'bqui-compose.js', 'bqui-ghost.js', 'bqui-align.js', 'bqui-editor.js'],
});

const { Range, postedEnvs, currentOptions: editorOpts, actionRuns, sandbox } = h;
const activeEditor = h.ed;

// --- P1-02: CRLF query + Compose review + Discard restores exact CRLF SQL ---
const initialCRLF = "SELECT a\r\nFROM orders\r\nWHERE dt = '2026-01-01';\r\n";
h.recv('setText', { doc: 'doc-crlf', path: '/tmp/orders.sql', text: initialCRLF });
h.recv('composeProbe', { do: 'open', agent: 'kiro' });
const probe1 = h.lastApp('composeProbe');
h.recv('compose', {
  op: 'review',
  id: probe1.id,
  label: 'Replacing statement',
  changes: [{
    line: 0,
    oldLines: 3,
    old: initialCRLF,
    text: "SELECT\n  a,\n  COUNT(*) AS n\nFROM orders\nWHERE dt = '2026-01-01'\nGROUP BY a;\n",
  }],
});
const duringReview = h.ed.getModel().getValue();
assert.equal(duringReview, "SELECT\r\n  a,\r\n  COUNT(*) AS n\r\nFROM orders\r\nWHERE dt = '2026-01-01'\r\nGROUP BY a;\r\n");

h.recv('composeProbe', { do: 'discard' });
const afterCRLFDiscard = h.ed.getModel().getValue();
assert.equal(afterCRLFDiscard, initialCRLF, 'P1-02: CRLF Discard must restore exact original SQL');

// --- P1-01: setPath during open Compose review reverts unreviewed SQL before flushReports ---
const origLF = 'SELECT 1;\n';
h.recv('setText', { doc: 'doc-rename', path: '/tmp/before.sql', text: origLF });
h.recv('composeProbe', { do: 'open', agent: 'kiro' });
const probe2 = h.lastApp('composeProbe');
const unreviewedAISQL = 'DROP TABLE prod.critical_ledger;\n';
h.recv('compose', {
  op: 'review',
  id: probe2.id,
  label: 'Replacing statement',
  changes: [{ line: 0, oldLines: 1, old: origLF, text: unreviewedAISQL }],
});
assert.equal(h.ed.getModel().getValue(), unreviewedAISQL);

h.postedEnvs.length = 0;
h.recv('setPath', { path: '/tmp/after.sql' });

const flushedOnSetPath = h.postedEnvs.filter(e => e.t === 'app' && e.m === 'changed' && e.p && e.p.sync);
assert.ok(flushedOnSetPath.length > 0, 'P1-01: setPath should flush reverted text');
for (const env of flushedOnSetPath) {
  assert.equal(env.p.sync.text, origLF, 'P1-01: setPath must never flush unreviewed AI SQL');
}
assert.equal(h.ed.getModel().getValue(), origLF, 'P1-01: model after setPath must hold original SQL');

h.recv('composeProbe', {});
const probeAfterSetPath = h.lastApp('composeProbe');
assert.equal(probeAfterSetPath.open, true);
assert.equal(probeAfterSetPath.phase, 'stopped');
assert.equal(probeAfterSetPath.review, 0);
assert.match(probeAfterSetPath.error?.text || '', /renamed/);

h.recv('composeProbe', { do: 'discard' });
assert.equal(h.ed.getModel().getValue(), origLF, 'P1-01: discard after setPath keeps original SQL');

// --- P1-04: a change after a last line without a line break ---
// openReview shows text in a new document and puts changes under review.
function openReview(doc, text, changes) {
  h.recv('setText', { doc, path: '/tmp/' + doc + '.sql', text });
  h.recv('composeProbe', { do: 'open', agent: 'kiro' });
  const id = h.lastApp('composeProbe').id;
  postedEnvs.length = 0;
  h.recv('compose', { op: 'review', id, label: 'Replacing statement', changes });
}
const discardReview = () => h.recv('composeProbe', { do: 'discard' });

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
const accept = () => h.recv('composeProbe', { do: 'accept' });
const flush = id => h.recv('flush', { id });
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
  assert.equal(h.lastApp('flushed')?.id, 42);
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
  h.recv('composeProbe', {});
  return h.lastApp('composeProbe').review > 0;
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
  h.recv('appendText', { text: 'SELECT 2;\n' });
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
  const closeBox = () => h.recv('composeProbe', { do: 'close' });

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
    h.recv('composeProbe', {});
    return h.lastApp('composeProbe').line;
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
  const recv = (m, p) => h.recv(m, p);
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
