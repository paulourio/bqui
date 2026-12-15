import assert from 'node:assert/strict';
import { createEditorHarness } from './editor_harness.mjs';

const h = await createEditorHarness();
const { monaco, Range } = h;
const Invoke = monaco.languages.CompletionTriggerKind.Invoke;
const Incomplete = monaco.languages.CompletionTriggerKind.TriggerForIncompleteCompletions;

let providerCalls = 0;
let currentItems = [];

function item(label, line, startCol, endCol) {
  return {
    label,
    insertText: label,
    filterText: label,
    sortText: '0_' + label,
    range: new Range(line, startCol, line, endCol),
  };
}

monaco.languages.registerCompletionItemProvider('sql', {
  provideCompletionItems() {
    providerCalls++;
    return { suggestions: currentItems.slice(), incomplete: false };
  },
});

const wrapped = h.completionProviders.at(-1);
assert.ok(wrapped, 'wrapped completion provider must be registered');

function labelsOf(list) {
  return Array.from(list?.suggestions || [], s => (typeof s.label === 'string' ? s.label : s.label.label));
}

// --- 1. Extending and backspacing a word in an open popup reuses last ---
h.recv('setText', {
  doc: 'q1',
  path: '/tmp/q1.sql',
  text: 'SELECT *\n  FROM my_ds.upper_tbl\nWHERE c',
});
let model = h.ed.getModel();
currentItems = [
  item('created_date', 3, 7, 8),
  item('customer_name', 3, 7, 8),
  item('order_id', 3, 7, 8),
  item('COUNT', 3, 7, 8),
];

let res = await wrapped.provideCompletionItems(model, { lineNumber: 3, column: 8 }, { triggerKind: Invoke });
assert.equal(providerCalls, 1, 'initial Invoke asks provider');
assert.equal(res.incomplete, true, 'ranked non-empty word marks list incomplete for Monaco refiltering');
assert.deepEqual(labelsOf(res), ['created_date', 'customer_name', 'COUNT']);

// Type 'r' -> "WHERE cr" (open suggest widget re-queries with TriggerForIncompleteCompletions).
model.applyEdits([{ range: new Range(3, 8, 3, 8), text: 'r' }]);
res = await wrapped.provideCompletionItems(model, { lineNumber: 3, column: 9 }, { triggerKind: Incomplete });
assert.equal(providerCalls, 1, 'word extension with TriggerForIncompleteCompletions reuses cached list');
assert.deepEqual(labelsOf(res), ['created_date', 'customer_name']);
assert.ok(res.suggestions[0].sortText.startsWith('a_'), 'prefix match ranked tier a');
assert.ok(res.suggestions[1].sortText.startsWith('e_'), 'fuzzy match ranked tier e');
assert.equal(res.suggestions[0].range.endColumn, 9, 'reused suggestion range stretches to cursor');

// Backspace 'r' -> "WHERE c" while popup remains open.
model.applyEdits([{ range: new Range(3, 8, 3, 9), text: '' }]);
res = await wrapped.provideCompletionItems(model, { lineNumber: 3, column: 8 }, { triggerKind: Incomplete });
assert.equal(providerCalls, 1, 'backspacing back to asked column with TriggerForIncompleteCompletions reuses cached list');
assert.deepEqual(labelsOf(res), ['created_date', 'customer_name', 'COUNT']);

// --- 2. Explicit Ctrl+Space (Invoke) always bypasses cached list ---
currentItems = [
  item('created_date', 3, 7, 8),
  item('customer_id', 3, 7, 8),
];
res = await wrapped.provideCompletionItems(model, { lineNumber: 3, column: 8 }, { triggerKind: Invoke });
assert.equal(providerCalls, 2, 'explicit Invoke (Ctrl+Space) must bypass last and query bqls fresh');
assert.deepEqual(labelsOf(res), ['created_date', 'customer_id']);

// --- 3. Editing another line (adding FROM <table>) invalidates cached list ---
h.recv('setText', {
  doc: 'q2',
  path: '/tmp/q2.sql',
  text: 'SELECT c\n',
});
model = h.ed.getModel();
currentItems = [item('COUNT', 1, 8, 9)];

res = await wrapped.provideCompletionItems(model, { lineNumber: 1, column: 9 }, { triggerKind: Invoke });
assert.equal(providerCalls, 3);
assert.deepEqual(labelsOf(res), ['COUNT']);

// Insert "FROM my_ds.upper_tbl" on line 2; bqls now knows table columns.
model.applyEdits([{ range: new Range(2, 1, 2, 1), text: 'FROM my_ds.upper_tbl' }]);
currentItems = [
  item('created_date', 1, 8, 10),
  item('COUNT', 1, 8, 10),
];
model.applyEdits([{ range: new Range(1, 9, 1, 9), text: 'r' }]);
res = await wrapped.provideCompletionItems(model, { lineNumber: 1, column: 10 }, { triggerKind: Incomplete });
assert.equal(providerCalls, 4, 'editing another line must invalidate cached completion');
assert.deepEqual(labelsOf(res), ['created_date']);

// --- 4. textDocument/publishDiagnostics arrival invalidates cached list ---
h.recv('setText', {
  doc: 'q3',
  path: '/tmp/q3.sql',
  text: 'SELECT *\n  FROM my_ds.async_tbl\nWHERE c',
});
model = h.ed.getModel();
currentItems = [item('COUNT', 3, 7, 8)];

res = await wrapped.provideCompletionItems(model, { lineNumber: 3, column: 8 }, { triggerKind: Invoke });
assert.equal(providerCalls, 5);
assert.deepEqual(labelsOf(res), ['COUNT']);

// Simulate bqls finishing async schema fetch and publishing diagnostics.
currentItems = [
  item('created_date', 3, 7, 9),
  item('COUNT', 3, 7, 9),
];
h.sandbox.window.bqui.recv([{
  t: 'lsp',
  m: {
    jsonrpc: '2.0',
    method: 'textDocument/publishDiagnostics',
    params: { uri: model.uri.toString(), diagnostics: [] },
  },
}]);
model.applyEdits([{ range: new Range(3, 8, 3, 8), text: 'r' }]);
res = await wrapped.provideCompletionItems(model, { lineNumber: 3, column: 9 }, { triggerKind: Incomplete });
assert.equal(providerCalls, 6, 'publishDiagnostics must invalidate stale pre-schema completion cache');
assert.deepEqual(labelsOf(res), ['created_date']);

// --- 5. Same-line edit after the cursor (tail change) invalidates reuse ---
h.recv('setText', {
  doc: 'q4',
  path: '/tmp/q4.sql',
  text: 'WHERE c AND x = 1',
});
model = h.ed.getModel();
currentItems = [item('created_date', 1, 7, 8)];

res = await wrapped.provideCompletionItems(model, { lineNumber: 1, column: 8 }, { triggerKind: Invoke });
assert.equal(providerCalls, 7);

model.applyEdits([{ range: new Range(1, 17, 1, 18), text: '2' }]);
res = await wrapped.provideCompletionItems(model, { lineNumber: 1, column: 8 }, { triggerKind: Incomplete });
assert.equal(providerCalls, 8, 'changing same-line tail after cursor must invalidate cached completion');
