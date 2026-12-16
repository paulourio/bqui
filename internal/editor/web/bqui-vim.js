// In-process multi-cursor Monaco Vim engine (opt-in via [ui.vim] editor).
// Zero third-party dependencies; runs synchronously inside the editor WKWebView.
// bqui-editor.js calls window.bquiVim({ editor, monaco, app, state }) and
// configures it via setOptions({ bquiVim: { editor, navigation, hintChars } }).
// When disabled (the default), zero listeners are attached and zero DOM nodes
// are created.
(function () {
  'use strict';

  var MAX_COUNT = 10000;
  var MAX_PENDING = 8;
  var MAX_REGISTER_BYTES = 16 << 20; // store.MaxQueryBytes (16 MiB)
  var MAX_HISTORY = 64;
  var MAX_HISTORY_BYTES = 4096;
  var MAX_SEARCH_DECORATIONS = 2000;
  var MAX_CURSORS = 1000;
  var MAX_BRACKET_SCAN = 2 << 20;
  var MAX_HOP_TARGETS = 400;
  var MAX_HOP_LINE_CHARS = 2000;

  var MODIFIER_KEYS = {
    Shift: true, Control: true, Alt: true, Meta: true,
    CapsLock: true, Dead: true, Unidentified: true, Process: true,
  };

  function clamp(v, lo, hi) { return v < lo ? lo : v > hi ? hi : v; }

  // ---- UTF-16 surrogate-pair & code-point helpers -----------------------

  function isHighSurrogate(c) { return c >= 0xD800 && c <= 0xDBFF; }
  function isLowSurrogate(c) { return c >= 0xDC00 && c <= 0xDFFF; }

  function isSurrogatePairAt(text, i) {
    return i >= 0 && i + 1 < text.length &&
      isHighSurrogate(text.charCodeAt(i)) &&
      isLowSurrogate(text.charCodeAt(i + 1));
  }

  function isMidSurrogate(text, idx) {
    return idx > 0 && idx < text.length &&
      isLowSurrogate(text.charCodeAt(idx)) &&
      isHighSurrogate(text.charCodeAt(idx - 1));
  }

  function isSingleCodePoint(s) {
    return !!s && Array.from(s).length === 1;
  }

  function countCodePoints(s) {
    if (!s) return 0;
    var n = 0;
    for (var i = 0; i < s.length; i++) {
      if (isSurrogatePairAt(s, i)) i++;
      n++;
    }
    return n;
  }

  // snapToLeadCol snaps a 1-based column back by 1 if it points at the low
  // surrogate of a valid UTF-16 surrogate pair in lineText.
  function snapToLeadCol(lineText, col) {
    var idx = col - 1;
    if (isMidSurrogate(lineText, idx)) return col - 1;
    return col;
  }

  // codePointLenAt returns the UTF-16 code-unit length (1 or 2) at 1-based col.
  function codePointLenAt(lineText, col) {
    var idx = col - 1;
    if (idx < 0 || idx >= lineText.length) return 0;
    return isSurrogatePairAt(lineText, idx) ? 2 : 1;
  }

  // prevCodePointCol steps left by 1 Unicode code point from 1-based col.
  function prevCodePointCol(lineText, col) {
    var c = clamp(col, 1, lineText.length + 1);
    if (c <= 1) return 1;
    c = snapToLeadCol(lineText, c);
    if (c <= 1) return 1;
    return snapToLeadCol(lineText, c - 1);
  }

  // nextCodePointCol steps right by 1 Unicode code point from 1-based col.
  function nextCodePointCol(lineText, col) {
    var maxCol = lineText.length + 1;
    var c = clamp(col, 1, maxCol);
    if (c >= maxCol) return maxCol;
    c = snapToLeadCol(lineText, c);
    return Math.min(maxCol, c + codePointLenAt(lineText, c));
  }

  // utf8Bytes returns the UTF-8 byte length of s without allocating a buffer.
  function utf8Bytes(s) {
    if (!s) return 0;
    var n = 0;
    for (var i = 0; i < s.length; i++) {
      var c = s.charCodeAt(i);
      if (c < 0x80) n += 1;
      else if (c < 0x800) n += 2;
      else if (isSurrogatePairAt(s, i)) {
        n += 4;
        i++;
      } else n += 3;
    }
    return n;
  }

  function cmpPos(a, b) {
    return a.lineNumber !== b.lineNumber ? a.lineNumber - b.lineNumber : a.column - b.column;
  }

  function makePos(line, col) { return { lineNumber: line, column: col }; }

  function charClass(ch) {
    if (!ch || /\s/.test(ch)) return 0;
    if (/[A-Za-z0-9_]/.test(ch)) return 1;
    return 2;
  }

  function bigClass(ch) {
    if (!ch || /\s/.test(ch)) return 0;
    return 1;
  }

  function firstNonBlankCol(lineText) {
    for (var i = 0; i < lineText.length; i++) {
      if (lineText[i] !== ' ' && lineText[i] !== '\t') return i + 1;
    }
    return 1;
  }

  function leadingIndent(lineText) {
    var i = 0;
    while (i < lineText.length && (lineText[i] === ' ' || lineText[i] === '\t')) i++;
    return lineText.slice(0, i);
  }

  function maxNormalCol(model, line) {
    var text = model.getLineContent(line);
    if (!text.length) return 1;
    return snapToLeadCol(text, text.length);
  }

  function clampNormalPos(model, pos) {
    var line = clamp(pos.lineNumber, 1, model.getLineCount());
    var text = model.getLineContent(line);
    var col = clamp(pos.column, 1, maxNormalCol(model, line));
    return makePos(line, snapToLeadCol(text, col));
  }

  function isReversedSel(sel) {
    var sl = sel.selectionStartLineNumber !== undefined ? sel.selectionStartLineNumber : sel.startLineNumber;
    var sc = sel.selectionStartColumn !== undefined ? sel.selectionStartColumn : sel.startColumn;
    var pl = sel.positionLineNumber !== undefined ? sel.positionLineNumber : sel.endLineNumber;
    var pc = sel.positionColumn !== undefined ? sel.positionColumn : sel.endColumn;
    return sl > pl || (sl === pl && sc > pc);
  }

  function selStartPos(sel) {
    return makePos(sel.startLineNumber, sel.startColumn);
  }

  function selEndPos(sel) {
    return makePos(sel.endLineNumber, sel.endColumn);
  }

  function selCursorPos(sel) {
    if (sel.positionLineNumber !== undefined) return makePos(sel.positionLineNumber, sel.positionColumn);
    return makePos(sel.endLineNumber, sel.endColumn);
  }

  function selAnchorPos(sel) {
    if (sel.selectionStartLineNumber !== undefined) return makePos(sel.selectionStartLineNumber, sel.selectionStartColumn);
    return makePos(sel.startLineNumber, sel.startColumn);
  }

  // Visual selections in Monaco are half-open [start, end), while Vim Visual
  // is inclusive on both anchor and head character cells. Converting between
  // Monaco Selection and (anchorCell, headCell) keeps Cmd+D selections exact.
  function prevCell(model, pos) {
    if (pos.column > 1) {
      var text = model.getLineContent(pos.lineNumber);
      return makePos(pos.lineNumber, prevCodePointCol(text, pos.column));
    }
    if (pos.lineNumber > 1) {
      var prevLine = pos.lineNumber - 1;
      return makePos(prevLine, maxNormalCol(model, prevLine));
    }
    return makePos(1, 1);
  }

  function nextColAfterCell(model, cell) {
    var text = model.getLineContent(cell.lineNumber);
    return makePos(cell.lineNumber, nextCodePointCol(text, cell.column));
  }

  function visualCellsFromSelection(model, sel) {
    if (sel.isEmpty()) {
      var p = clampNormalPos(model, selCursorPos(sel));
      return { anchor: p, head: p };
    }
    if (isReversedSel(sel)) {
      var rawAnchor = selAnchorPos(sel);
      var anchor = prevCell(model, rawAnchor);
      var head = clampNormalPos(model, selCursorPos(sel));
      if (cmpPos(anchor, head) < 0) anchor = head;
      return { anchor: anchor, head: head };
    }
    var a = clampNormalPos(model, selStartPos(sel));
    var end = selEndPos(sel);
    var h = prevCell(model, end);
    if (cmpPos(h, a) < 0) h = a;
    return { anchor: a, head: h };
  }

  function selectionFromVisualCells(monaco, model, anchor, head) {
    var a = clampNormalPos(model, anchor);
    var h = clampNormalPos(model, head);
    if (cmpPos(h, a) >= 0) {
      var end = nextColAfterCell(model, h);
      return new monaco.Selection(a.lineNumber, a.column, end.lineNumber, end.column);
    }
    var start = nextColAfterCell(model, a);
    return new monaco.Selection(start.lineNumber, start.column, h.lineNumber, h.column);
  }

  function selectionFromVisualLines(monaco, model, anchorLine, headLine) {
    var maxLine = model.getLineCount();
    var a = clamp(anchorLine, 1, maxLine);
    var h = clamp(headLine, 1, maxLine);
    if (h >= a) {
      return new monaco.Selection(a, 1, h, model.getLineMaxColumn(h));
    }
    return new monaco.Selection(a, model.getLineMaxColumn(a), h, 1);
  }

  function pushBoundedHistory(list, entry) {
    if (!entry || utf8Bytes(entry) > MAX_HISTORY_BYTES) return;
    if (list.length > 0 && list[list.length - 1] === entry) return;
    list.push(entry);
    while (list.length > MAX_HISTORY) list.shift();
  }

  // ---- Pure motion functions --------------------------------------------

  function stepWordForward(model, pos, big, forOp) {
    var lineCount = model.getLineCount();
    var line = pos.lineNumber;
    var text = model.getLineContent(line);
    var col0 = Math.min(snapToLeadCol(text, pos.column) - 1, text.length);
    var clsFn = big ? bigClass : charClass;

    if (col0 < text.length) {
      var startCls = clsFn(text[col0]);
      if (startCls !== 0) {
        while (col0 < text.length && clsFn(text[col0]) === startCls) col0++;
      }
      while (col0 < text.length && clsFn(text[col0]) === 0) col0++;
      if (col0 < text.length) return makePos(line, snapToLeadCol(text, col0 + 1));
      // For operators (dw/yw), stop at end of current line rather than eating newline.
      if (forOp) return makePos(line, text.length + 1);
    }
    // Advance to next line.
    while (line < lineCount) {
      line++;
      text = model.getLineContent(line);
      if (text.length === 0) return makePos(line, 1);
      var i = 0;
      while (i < text.length && clsFn(text[i]) === 0) i++;
      if (i < text.length) return makePos(line, snapToLeadCol(text, i + 1));
    }
    return makePos(lineCount, forOp ? model.getLineMaxColumn(lineCount) : maxNormalCol(model, lineCount));
  }

  function stepWordBackward(model, pos, big) {
    var line = pos.lineNumber;
    var text = model.getLineContent(line);
    var col0 = Math.min(snapToLeadCol(text, pos.column) - 1, text.length);
    var clsFn = big ? bigClass : charClass;

    function prevChar() {
      if (col0 > 0) {
        col0 = prevCodePointCol(text, col0 + 1) - 1;
        return true;
      }
      if (line > 1) {
        line--;
        text = model.getLineContent(line);
        col0 = text.length > 0 ? maxNormalCol(model, line) - 1 : 0;
        return true;
      }
      return false;
    }

    if (!prevChar()) return makePos(1, 1);
    while (text.length === 0 || clsFn(text[col0]) === 0) {
      if (text.length === 0) return makePos(line, 1);
      if (!prevChar()) return makePos(1, 1);
    }
    var targetCls = clsFn(text[col0]);
    while (col0 > 0) {
      var prev0 = prevCodePointCol(text, col0 + 1) - 1;
      if (clsFn(text[prev0]) !== targetCls) break;
      col0 = prev0;
    }
    return makePos(line, col0 + 1);
  }

  function stepWordEnd(model, pos, big) {
    var lineCount = model.getLineCount();
    var line = pos.lineNumber;
    var text = model.getLineContent(line);
    var col0 = text.length > 0 ? snapToLeadCol(text, clamp(pos.column, 1, text.length)) - 1 : 0;
    var clsFn = big ? bigClass : charClass;

    function nextChar() {
      if (text.length > 0) {
        var nextCol = nextCodePointCol(text, col0 + 1);
        if (nextCol <= text.length) { col0 = nextCol - 1; return true; }
      }
      while (line < lineCount) {
        line++;
        text = model.getLineContent(line);
        if (text.length > 0) { col0 = 0; return true; }
      }
      return false;
    }

    if (text.length === 0) {
      if (!nextChar()) return makePos(lineCount, maxNormalCol(model, lineCount));
    } else {
      if (!nextChar()) return makePos(line, maxNormalCol(model, line));
    }
    while (clsFn(text[col0]) === 0) {
      if (!nextChar()) return makePos(lineCount, maxNormalCol(model, lineCount));
    }
    var targetCls = clsFn(text[col0]);
    while (true) {
      var nxt = nextCodePointCol(text, col0 + 1) - 1;
      if (nxt >= text.length || clsFn(text[nxt]) !== targetCls) break;
      col0 = nxt;
    }
    return makePos(line, snapToLeadCol(text, col0 + 1));
  }

  function findCharOnLine(model, pos, kind, ch, count, isRepeat) {
    var text = model.getLineContent(pos.lineNumber);
    if (!text.length || !ch) return null;
    var forward = kind === 'f' || kind === 't';
    var till = kind === 't' || kind === 'T';
    var col = snapToLeadCol(text, clamp(pos.column, 1, text.length));
    var remaining = count;
    var foundCol = -1;

    function stepCol(c) {
      if (forward) {
        var n = nextCodePointCol(text, c);
        return n <= text.length ? n : -1;
      }
      return c > 1 ? prevCodePointCol(text, c) : -1;
    }

    function cpAt(c) {
      var idx = c - 1;
      return text.slice(idx, idx + codePointLenAt(text, c));
    }

    // For t/T repeated with ; or ,, skip the immediately adjacent matching char.
    var cur = stepCol(col);
    if (isRepeat && till && cur > 0 && cpAt(cur) === ch) cur = stepCol(cur);
    while (cur > 0) {
      if (cpAt(cur) === ch) {
        remaining--;
        if (remaining === 0) { foundCol = cur; break; }
      }
      cur = stepCol(cur);
    }
    if (foundCol < 0) return null;
    if (till) {
      foundCol = forward ? prevCodePointCol(text, foundCol) : nextCodePointCol(text, foundCol);
      if (foundCol < 1 || foundCol > text.length) return null;
    }
    return makePos(pos.lineNumber, foundCol);
  }

  var MATCH_OPEN = { '(': ')', '[': ']', '{': '}' };
  var MATCH_CLOSE = { ')': '(', ']': '[', '}': '{' };

  // Line-by-line bounded bracket scanners: never materialize model.getValue().
  function scanForwardBracket(model, startLine, startCol0, openCh, closeCh, initDepth, maxScan) {
    var lineCount = model.getLineCount();
    var depth = initDepth;
    var scanned = 0;
    for (var line = startLine; line <= lineCount && scanned <= maxScan; line++) {
      var text = model.getLineContent(line);
      var i = line === startLine ? Math.max(0, startCol0) : 0;
      for (; i < text.length && scanned <= maxScan; i++, scanned++) {
        var c = text[i];
        if (c === openCh) depth++;
        else if (c === closeCh) {
          depth--;
          if (depth === 0) return makePos(line, i + 1);
        }
      }
      scanned++; // count line break so huge blank-line spans stay bounded
    }
    return null;
  }

  function scanBackwardBracket(model, startLine, startCol0, openCh, closeCh, initDepth, maxScan) {
    var depth = initDepth;
    var scanned = 0;
    for (var line = startLine; line >= 1 && scanned <= maxScan; line--) {
      var text = model.getLineContent(line);
      var i = line === startLine ? Math.min(startCol0, text.length - 1) : text.length - 1;
      for (; i >= 0 && scanned <= maxScan; i--, scanned++) {
        var c = text[i];
        if (c === closeCh) depth++;
        else if (c === openCh) {
          depth--;
          if (depth === 0) return makePos(line, i + 1);
        }
      }
      scanned++;
    }
    return null;
  }

  function findMatchingBracket(model, pos) {
    var text = model.getLineContent(pos.lineNumber);
    var col0 = Math.max(0, pos.column - 1);
    var targetCol = -1;
    for (var i = col0; i < text.length; i++) {
      var ch = text[i];
      if (MATCH_OPEN[ch] || MATCH_CLOSE[ch]) { targetCol = i; break; }
    }
    if (targetCol < 0) return null;

    var c0 = text[targetCol];
    if (MATCH_OPEN[c0]) {
      return scanForwardBracket(model, pos.lineNumber, targetCol, c0, MATCH_OPEN[c0], 0, MAX_BRACKET_SCAN);
    }
    return scanBackwardBracket(model, pos.lineNumber, targetCol, MATCH_CLOSE[c0], c0, 0, MAX_BRACKET_SCAN);
  }

  function stepParagraph(model, pos, dir, count) {
    var lineCount = model.getLineCount();
    var line = pos.lineNumber;
    function blank(ln) { return model.getLineContent(ln).trim() === ''; }
    for (var k = 0; k < count; k++) {
      if (blank(line)) {
        while (line >= 1 && line <= lineCount && blank(line)) line += dir;
      } else {
        line += dir;
      }
      while (line >= 1 && line <= lineCount && !blank(line)) line += dir;
      if (line < 1) return makePos(1, 1);
      if (line > lineCount) return makePos(lineCount, maxNormalCol(model, lineCount));
    }
    return makePos(clamp(line, 1, lineCount), 1);
  }

  // ---- SQL-friendly text objects ----------------------------------------

  function wordObjectRange(monaco, model, pos, inner, big, count) {
    var line = pos.lineNumber;
    var text = model.getLineContent(line);
    if (!text.length) return null;
    var col0 = snapToLeadCol(text, clamp(pos.column, 1, text.length)) - 1;
    var clsFn = big ? bigClass : charClass;
    var cls = clsFn(text[col0]);
    var s = col0;
    var e = nextCodePointCol(text, col0 + 1) - 1;
    while (s > 0 && clsFn(text[s - 1]) === cls) s--;
    s = snapToLeadCol(text, s + 1) - 1;
    while (e < text.length && clsFn(text[e]) === cls) e++;
    var n = Math.max(1, count || 1);

    if (inner) {
      for (var ki = 1; ki < n && e < text.length; ki++) {
        var nextClsI = clsFn(text[e]);
        while (e < text.length && clsFn(text[e]) === nextClsI) e++;
      }
      return new monaco.Range(line, s + 1, line, e + 1);
    }

    // Outer word object (aw / aW): include trailing (else leading) whitespace.
    if (cls === 0) {
      if (e < text.length) {
        var nextCls = clsFn(text[e]);
        while (e < text.length && clsFn(text[e]) === nextCls) e++;
      }
    } else {
      var e2 = e;
      while (e2 < text.length && clsFn(text[e2]) === 0) e2++;
      if (e2 > e) {
        e = e2;
      } else if (n === 1) {
        while (s > 0 && clsFn(text[s - 1]) === 0) s--;
      }
    }
    for (var ka = 1; ka < n && e < text.length; ka++) {
      var cA = clsFn(text[e]);
      while (e < text.length && clsFn(text[e]) === cA) e++;
      if (cA === 0) {
        if (e < text.length) {
          var wCls = clsFn(text[e]);
          while (e < text.length && clsFn(text[e]) === wCls) e++;
        }
      } else {
        while (e < text.length && clsFn(text[e]) === 0) e++;
      }
    }
    return new monaco.Range(line, s + 1, line, e + 1);
  }

  function quoteObjectRange(monaco, model, pos, quote, inner) {
    var line = pos.lineNumber;
    var text = model.getLineContent(line);
    var col0 = clamp(pos.column - 1, 0, Math.max(0, text.length - 1));
    // Collect unescaped quote indices on the current line.
    var idxs = [];
    for (var i = 0; i < text.length; i++) {
      if (text[i] === '\\' && quote !== '`') { i++; continue; }
      if (text[i] === quote) idxs.push(i);
    }
    var pair = null;
    // Prefer enclosing pair (open <= col0 <= close).
    for (var p = 0; p + 1 < idxs.length; p += 2) {
      if (idxs[p] <= col0 && col0 <= idxs[p + 1]) {
        pair = [idxs[p], idxs[p + 1]];
        break;
      }
    }
    // Otherwise match the next pair starting after cursor on the same line.
    if (!pair) {
      for (var q = 0; q + 1 < idxs.length; q += 2) {
        if (idxs[q] > col0) {
          pair = [idxs[q], idxs[q + 1]];
          break;
        }
      }
    }
    if (!pair) return null;
    if (inner) return new monaco.Range(line, pair[0] + 2, line, pair[1] + 1);
    return new monaco.Range(line, pair[0] + 1, line, pair[1] + 2);
  }

  function delimiterObjectRange(monaco, model, pos, openCh, closeCh, inner, count) {
    var lineCount = model.getLineCount();
    if (lineCount < 1) return null;
    var curLine = clamp(pos.lineNumber, 1, lineCount);
    var curText = model.getLineContent(curLine);
    var col0 = curText.length > 0 ? clamp(pos.column - 1, 0, curText.length - 1) : -1;
    var openPos = null;
    var closePos = null;

    if (col0 >= 0 && curText[col0] === openCh) {
      openPos = makePos(curLine, col0 + 1);
    } else if (col0 >= 0 && curText[col0] === closeCh) {
      closePos = makePos(curLine, col0 + 1);
      openPos = scanBackwardBracket(model, curLine, col0, openCh, closeCh, 0, MAX_BRACKET_SCAN);
    } else {
      // Scan backward for nearest enclosing unmatched openCh.
      if (col0 >= 0) {
        openPos = scanBackwardBracket(model, curLine, col0, openCh, closeCh, 1, MAX_BRACKET_SCAN);
      } else if (curLine > 1) {
        var prevLen = model.getLineContent(curLine - 1).length;
        openPos = scanBackwardBracket(model, curLine - 1, prevLen - 1, openCh, closeCh, 1, MAX_BRACKET_SCAN);
      }
      // If not inside one, look forward on the current line.
      if (!openPos && curText.length > 0) {
        var nextIdx = curText.indexOf(openCh, Math.max(0, pos.column - 1));
        if (nextIdx >= 0) openPos = makePos(curLine, nextIdx + 1);
      }
    }

    // For count > 1 (e.g. 2di(), expand outward to enclosing delimiter pairs.
    var steps = Math.max(1, count || 1);
    for (var s = 1; s < steps && openPos; s++) {
      closePos = null;
      if (openPos.column > 1) {
        openPos = scanBackwardBracket(model, openPos.lineNumber, openPos.column - 2, openCh, closeCh, 1, MAX_BRACKET_SCAN);
      } else if (openPos.lineNumber > 1) {
        var pl = openPos.lineNumber - 1;
        openPos = scanBackwardBracket(model, pl, model.getLineContent(pl).length - 1, openCh, closeCh, 1, MAX_BRACKET_SCAN);
      } else {
        openPos = null;
      }
    }

    if (!openPos) return null;
    if (!closePos) {
      closePos = scanForwardBracket(model, openPos.lineNumber, openPos.column - 1, openCh, closeCh, 0, MAX_BRACKET_SCAN);
    }
    if (!closePos) return null;

    var startLine = openPos.lineNumber;
    var startCol = inner ? openPos.column + 1 : openPos.column;
    var endLine = closePos.lineNumber;
    var endCol = inner ? closePos.column : closePos.column + 1;
    return new monaco.Range(startLine, startCol, endLine, endCol);
  }

  function computeTextObject(monaco, model, pos, inner, kind, count) {
    if (kind === 'w') return wordObjectRange(monaco, model, pos, inner, false, count);
    if (kind === 'W') return wordObjectRange(monaco, model, pos, inner, true, count);
    if (kind === '`' || kind === '"' || kind === "'") return quoteObjectRange(monaco, model, pos, kind, inner);
    if (kind === '(' || kind === ')' || kind === 'b') return delimiterObjectRange(monaco, model, pos, '(', ')', inner, count);
    if (kind === '[' || kind === ']') return delimiterObjectRange(monaco, model, pos, '[', ']', inner, count);
    if (kind === '{' || kind === '}' || kind === 'B') return delimiterObjectRange(monaco, model, pos, '{', '}', inner, count);
    return null;
  }

  // ---- Inline .bqui-vim-bar controller ----------------------------------

  function createVimBar(opts) {
    var ed = opts.editor;
    var getEnabled = opts.isEnabled;
    var getHistory = opts.getHistory;
    var onPreviewSearch = opts.onPreviewSearch;
    var onCancel = opts.onCancel;
    var onCommit = opts.onCommit;

    var dom = null;
    var open = false;
    var kind = ''; // ':', '/', '?'
    var histIdx = -1;
    var draft = '';
    var preSearch = null;
    var msgTimer = null;

    function ensure() {
      if (dom) return dom;
      var host = (typeof ed.getContainerDomNode === 'function' && ed.getContainerDomNode()) || document.getElementById('editor');
      if (!host) return null;

      var root = document.createElement('div');
      root.className = 'bqui-vim-bar';
      root.style.display = 'none';
      ['keydown', 'keypress', 'keyup', 'mousedown'].forEach(function (evName) {
        root.addEventListener(evName, function (e) { e.stopPropagation(); }, false);
      });

      var prefix = document.createElement('span');
      prefix.className = 'bqui-vim-bar-prefix';

      var input = document.createElement('input');
      input.className = 'bqui-vim-bar-input';
      input.setAttribute('type', 'text');
      input.setAttribute('spellcheck', 'false');
      input.setAttribute('autocomplete', 'off');

      var msg = document.createElement('span');
      msg.className = 'bqui-vim-bar-msg';

      root.appendChild(prefix);
      root.appendChild(input);
      root.appendChild(msg);
      host.appendChild(root);

      input.addEventListener('input', function () {
        if (!open) return;
        if (kind === '/' || kind === '?') {
          msg.textContent = onPreviewSearch(kind, input.value, preSearch) || '';
        }
      });

      input.addEventListener('keydown', function (e) {
        if (!open) return;
        var k = e.key || '';
        if (k === 'Escape' || (e.ctrlKey && (k === '[' || k === 'c' || k === 'C'))) {
          e.preventDefault();
          cancel();
          return;
        }
        if (k === 'Enter') {
          e.preventDefault();
          commit();
          return;
        }
        if (k === 'ArrowUp' || k === 'ArrowDown') {
          var hist = getHistory(kind);
          if (!hist.length) return;
          e.preventDefault();
          if (k === 'ArrowUp') {
            if (histIdx < 0) { draft = input.value; histIdx = hist.length - 1; }
            else if (histIdx > 0) histIdx--;
            input.value = hist[histIdx];
          } else if (histIdx >= 0) {
            if (histIdx < hist.length - 1) {
              histIdx++;
              input.value = hist[histIdx];
            } else {
              histIdx = -1;
              input.value = draft;
            }
          }
          if (kind === '/' || kind === '?') {
            msg.textContent = onPreviewSearch(kind, input.value, preSearch) || '';
          }
        }
      });

      dom = { root: root, prefix: prefix, input: input, msg: msg };
      return dom;
    }

    function hide() {
      if (msgTimer) { clearTimeout(msgTimer); msgTimer = null; }
      open = false;
      kind = '';
      preSearch = null;
      if (dom) {
        if (typeof document !== 'undefined' && document.activeElement === dom.input &&
            typeof dom.input.blur === 'function') {
          dom.input.blur();
        }
        dom.root.style.display = 'none';
        dom.input.value = '';
        dom.msg.textContent = '';
        dom.prefix.textContent = '';
      }
    }

    function showMessage(text) {
      var b = ensure();
      if (!b || !getEnabled()) return;
      if (open) { b.msg.textContent = text; return; }
      if (msgTimer) clearTimeout(msgTimer);
      b.prefix.textContent = '';
      b.input.style.display = 'none';
      b.msg.textContent = text;
      b.root.style.display = 'flex';
      msgTimer = setTimeout(function () {
        msgTimer = null;
        if (!open && dom) dom.root.style.display = 'none';
      }, 2500);
    }

    function openBar(barKind, initialValue, savedSearch) {
      var b = ensure();
      if (!b) return;
      if (msgTimer) { clearTimeout(msgTimer); msgTimer = null; }
      open = true;
      kind = barKind;
      histIdx = -1;
      draft = '';
      preSearch = savedSearch || null;
      b.prefix.textContent = barKind;
      b.input.style.display = '';
      b.input.value = initialValue || '';
      b.msg.textContent = '';
      b.root.style.display = 'flex';
      b.input.focus();
    }

    function cancel() {
      var wasKind = kind;
      var saved = preSearch;
      hide();
      onCancel(wasKind, saved);
    }

    function commit() {
      var wasKind = kind;
      var value = dom ? dom.input.value : '';
      var saved = preSearch;
      hide();
      onCommit(wasKind, value, saved);
    }

    function dispose() {
      hide();
      if (dom && dom.root && dom.root.parentNode) dom.root.parentNode.removeChild(dom.root);
      dom = null;
    }

    return {
      isOpen: function () { return open; },
      open: openBar,
      hide: hide,
      cancel: cancel,
      showMessage: showMessage,
      dispose: dispose,
    };
  }

  // ---- Main factory -----------------------------------------------------

  window.bquiVim = function (ctx) {
    var ed = ctx.editor, monaco = ctx.monaco, app = ctx.app, state = ctx.state;

    var cfg = { editor: false, navigation: false, hintChars: 'asdfghjkl', leader: ' ' };
    var enabled = false;
    var curMode = ''; // '', 'NORMAL', 'INSERT', 'VISUAL', 'V-LINE', 'V-BLOCK', 'REPLACE'
    var blockState = null; // { anchor, anchorCol, head, headCol, endOfLine } in V-BLOCK
    var disposables = [];
    var internalSelection = false;
    var applying = false;
    var lastEmittedKey = '';
    var hopState = null; // null when idle (zero perf cost)
    var hopLayer = null; // overlay <div> attached only while hopState is in 'label' phase
    var lastHoverPos = null; // position where K opened hover (for K-K focus)
    var hoverTimer = null;
    var hoverPendingG = false; // tracks first 'g' of 'gg' inside focused hover
    var leaderPTimer = null; // disambiguates <leader>p paste vs <leader>pv/po/pe when navigation=true

    // Pending command parser state grouped into one record.
    var pend = { count1: '', op: '', count2: '', prefix: '', reg: '', len: 0 };

    // Sticky desired column per cursor index for j/k vertical navigation.
    var desiredCols = [];

    // Last f/F/t/T find for ; and ,.
    var lastFind = null; // { kind, ch }

    // Registers: 36 named slots ('"', '0'-'9', 'a'-'z', '+', '*', '_').
    var registers = Object.create(null);

    // Last repeatable change for dot (.).
    var lastChange = null;
    var insertSession = null; // active Insert capture

    // Search & Ex state.
    var searchHistory = [];
    var exHistory = [];
    var lastSearch = null; // { pattern, dir: 1|-1 }
    var searchDecos = null;
    var blockDecos = null;
    var searchHighlighted = false;
    var lastVisualRange = null; // { startLine, endLine }

    function baseCursorStyle() {
      return (state && state.baseCursorStyle) || 'line';
    }

    function baseCursorBlinking() {
      return (state && state.baseCursorBlinking) || 'blink';
    }

    function applyCursorStyle() {
      if (!enabled || curMode === 'INSERT') {
        ed.updateOptions({ cursorStyle: baseCursorStyle(), cursorBlinking: baseCursorBlinking() });
        return;
      }
      if (curMode === 'REPLACE') {
        ed.updateOptions({ cursorStyle: 'underline', cursorBlinking: 'solid' });
        return;
      }
      ed.updateOptions({ cursorStyle: 'block', cursorBlinking: 'solid' });
    }

    function leaderGlyph() {
      return cfg.leader === ' ' ? '␣' : cfg.leader;
    }

    function pendingLabel() {
      var s = '';
      if (pend.reg) s += '"' + pend.reg;
      if (pend.count1) s += pend.count1;
      if (pend.op) s += pend.op;
      if (pend.count2) s += pend.count2;
      if (pend.prefix) {
        if (pend.prefix.indexOf('<leader>') === 0) s += leaderGlyph() + pend.prefix.slice(8);
        else if (pend.prefix === '^W') s += '⌃W (hjklw)';
        else if (pend.prefix === 'vr') s += 'r';
        else s += pend.prefix === ' ' ? '␣' : pend.prefix;
      }
      return s;
    }

    function hasPending() {
      return !!(pend.count1 || pend.op || pend.count2 || pend.prefix || pend.reg);
    }

    function emitMode(force) {
      var m = enabled ? curMode : '';
      var pLabel = enabled ? pendingLabel() : '';
      if (enabled && hopState) {
        m = 'HOP';
        pLabel = hopState.phase === 'char' ? '1 char' : hopState.typed;
      } else if (enabled && pend.prefix === '^W') {
        m = 'WINDOW';
        pLabel = '⌃W (hjklw)';
      }
      var key = m + '\x00' + pLabel;
      if (!force && key === lastEmittedKey) return;
      lastEmittedKey = key;
      app('vimMode', { mode: m, pending: pLabel });
    }

    function clearPending() {
      if (leaderPTimer) { clearTimeout(leaderPTimer); leaderPTimer = null; }
      pend.count1 = '';
      pend.op = '';
      pend.count2 = '';
      pend.prefix = '';
      pend.reg = '';
      pend.len = 0;
    }

    function bumpPending() {
      pend.len++;
      if (pend.len > MAX_PENDING) {
        clearPending();
        emitMode();
        return false;
      }
      return true;
    }

    function effectiveCount(defaultCount) {
      var c1 = pend.count1 ? parseInt(pend.count1, 10) : 0;
      var c2 = pend.count2 ? parseInt(pend.count2, 10) : 0;
      if (!c1 && !c2) return defaultCount === undefined ? 1 : defaultCount;
      var total = (c1 || 1) * (c2 || 1);
      return clamp(total, 1, MAX_COUNT);
    }

    function hasExplicitCount() {
      return !!(pend.count1 || pend.count2);
    }

    function isReadOnly() {
      return !!ed.getOption(monaco.editor.EditorOption.readOnly);
    }

    function isVisualMode(m) {
      var x = m || curMode;
      return x === 'VISUAL' || x === 'V-LINE' || x === 'V-BLOCK';
    }

    function setMode(next) {
      curMode = next;
      if (next !== 'V-BLOCK') {
        blockState = null;
        clearBlockHighlight();
      }
      clearPending();
      applyCursorStyle();
      emitMode();
    }

    function setSelectionsVim(sels) {
      if (!sels || !sels.length) return;
      if (sels.length > MAX_CURSORS) sels = sels.slice(0, MAX_CURSORS);
      internalSelection = true;
      try {
        if (typeof ed.setSelections === 'function') {
          ed.setSelections(sels, 'vim');
        } else {
          ed.setSelection(sels[0]);
        }
        if (typeof ed.revealPositionInCenterIfOutsideViewport === 'function') {
          ed.revealPositionInCenterIfOutsideViewport(selCursorPos(sels[0]));
        }
      } finally {
        internalSelection = false;
      }
    }

    function currentSelections() {
      var sels = ed.getSelections();
      if (!sels || !sels.length) {
        var pos = ed.getPosition() || makePos(1, 1);
        return [new monaco.Selection(pos.lineNumber, pos.column, pos.lineNumber, pos.column)];
      }
      return sels.length > MAX_CURSORS ? sels.slice(0, MAX_CURSORS) : sels;
    }

    function clampCurrentSelectionsNormal(model) {
      if (!model) return;
      var sels = currentSelections();
      var changed = false;
      var clamped = sels.map(function (s) {
        if (!s.isEmpty()) return s;
        var raw = selCursorPos(s);
        var p = clampNormalPos(model, raw);
        if (p.lineNumber !== raw.lineNumber || p.column !== raw.column) changed = true;
        return new monaco.Selection(p.lineNumber, p.column, p.lineNumber, p.column);
      });
      if (changed) setSelectionsVim(clamped);
    }

    // ---- Inline bar instance ----------------------------------------------

    var bar = createVimBar({
      editor: ed,
      isEnabled: function () { return enabled; },
      getHistory: function (kind) { return kind === ':' ? exHistory : searchHistory; },
      onPreviewSearch: function (kind, value, saved) {
        var dir = kind === '/' ? 1 : -1;
        var basePos = saved && saved.selections && saved.selections[0]
          ? selCursorPos(saved.selections[0]) : ed.getPosition();
        var res = jumpSearch(value, dir, 1, basePos, true);
        if (!res) return '';
        if (!res.matches) return '[0/0]';
        return res.capped ? '[>=' + res.matches + ']' : '[' + (res.idx + 1) + '/' + res.matches + ']';
      },
      onCancel: function (wasKind, saved) {
        if ((wasKind === '/' || wasKind === '?') && saved) {
          setSelectionsVim(saved.selections);
          if (typeof ed.setScrollTop === 'function') ed.setScrollTop(saved.scrollTop);
          clearSearchHighlights();
        }
        if (curMode !== 'NORMAL') setMode('NORMAL');
        ed.focus();
      },
      onCommit: function (wasKind, value, saved) {
        if (curMode !== 'NORMAL') setMode('NORMAL');
        ed.focus();
        if (wasKind === ':') {
          pushBoundedHistory(exHistory, value);
          runExCommand(value);
        } else if (wasKind === '/' || wasKind === '?') {
          var dir = wasKind === '/' ? 1 : -1;
          var pat = value || (lastSearch && lastSearch.pattern) || '';
          if (pat) {
            pushBoundedHistory(searchHistory, pat);
            lastSearch = { pattern: pat, dir: dir };
            var from = saved && saved.selections && saved.selections[0] ? selCursorPos(saved.selections[0]) : ed.getPosition();
            var res = jumpSearch(pat, dir, 1, from, false);
            if (res && !res.matches) bar.showMessage('Pattern not found: ' + pat);
          }
        }
      },
    });

    function openBar(kind, initialValue) {
      var saved = (kind === '/' || kind === '?') ? {
        selections: currentSelections(),
        scrollTop: typeof ed.getScrollTop === 'function' ? ed.getScrollTop() : 0,
      } : null;
      bar.open(kind, initialValue, saved);
    }

    // ---- Registers --------------------------------------------------------

    function writeRegister(regName, text, linewise, parts, isYank, blockwise) {
      var r = regName || '"';
      if (r === '_') return true;
      var append = r.length === 1 && r >= 'A' && r <= 'Z';
      var slot = append ? r.toLowerCase() : r;
      var existing = append && registers[slot] ? registers[slot].text : '';
      var combined = append ? (linewise && existing ? existing + '\n' + text : existing + text) : text;
      if (utf8Bytes(combined) > MAX_REGISTER_BYTES) {
        console.warn('bqui-vim: register limit exceeded (16 MiB); yank refused');
        bar.showMessage('Register limit exceeded (16 MiB)');
        return false;
      }
      var keepParts = !append && (blockwise || (parts && parts.length > 1)) ? parts : null;
      var entry = { text: combined, linewise: !!linewise, blockwise: !!(!append && blockwise), parts: keepParts };
      if (slot === '+' || slot === '*') {
        registers['+'] = entry;
        registers['*'] = entry;
        registers['"'] = entry;
        if (typeof navigator !== 'undefined' && navigator.clipboard && typeof navigator.clipboard.writeText === 'function') {
          try { Promise.resolve(navigator.clipboard.writeText(combined)).catch(function () {}); } catch (_) { /* ignore */ }
        } else {
          app('writeClipboard', { text: combined });
        }
        return true;
      }
      if (slot >= 'a' && slot <= 'z') {
        registers[slot] = entry;
        registers['"'] = entry;
        return true;
      }
      registers['"'] = entry;
      if (isYank) {
        registers['0'] = entry;
      } else if (linewise || combined.indexOf('\n') >= 0) {
        for (var d = 9; d >= 2; d--) registers[String(d)] = registers[String(d - 1)];
        registers['1'] = entry;
      }
      return true;
    }

    function readRegister(regName) {
      var r = regName || '"';
      if (r === '_') return null;
      var slot = (r.length === 1 && r >= 'A' && r <= 'Z') ? r.toLowerCase() : r;
      return registers[slot] || null;
    }

    // ---- Atomic multi-cursor edit helper ----------------------------------

    function mergeEditRanges(model, items) {
      // Normalize & sort ascending by start offset. Merge only strictly
      // overlapping non-empty ranges or duplicate empty cursors, never
      // touching adjacent non-overlapping ranges.
      var sorted = items.map(function (it) {
        var r = it.range;
        var s = model.getOffsetAt(makePos(r.startLineNumber, r.startColumn));
        var e = model.getOffsetAt(makePos(r.endLineNumber, r.endColumn));
        if (e < s) { var tmp = s; s = e; e = tmp; }
        return { startOff: s, endOff: e, linewise: !!it.linewise, text: it.text };
      }).sort(function (a, b) {
        return a.startOff !== b.startOff ? a.startOff - b.startOff : a.endOff - b.endOff;
      });
      var merged = [];
      for (var i = 0; i < sorted.length; i++) {
        var cur = sorted[i];
        if (!merged.length) { merged.push(cur); continue; }
        var prev = merged[merged.length - 1];
        var dupEmpty = cur.startOff === cur.endOff && prev.startOff === prev.endOff && cur.startOff === prev.startOff;
        if (cur.startOff < prev.endOff || dupEmpty) {
          if (cur.endOff > prev.endOff) prev.endOff = cur.endOff;
          prev.linewise = prev.linewise || cur.linewise;
        } else {
          merged.push(cur);
        }
      }
      return merged.map(function (m) {
        var sp = model.getPositionAt(m.startOff);
        var ep = model.getPositionAt(m.endOff);
        return {
          range: new monaco.Range(sp.lineNumber, sp.column, ep.lineNumber, ep.column),
          startOff: m.startOff,
          endOff: m.endOff,
          text: m.text !== undefined ? m.text : '',
          linewise: m.linewise,
        };
      });
    }

    function shiftOffsetThroughEdits(origOff, opsMeta, insertBiasRight) {
      var shift = 0;
      for (var i = 0; i < opsMeta.length; i++) {
        var op = opsMeta[i];
        if (origOff < op.s) break;
        if (op.s === op.e) {
          if (origOff > op.s || (origOff === op.s && insertBiasRight)) {
            shift += op.insLen;
          }
        } else if (origOff < op.e) {
          return op.s + shift;
        } else {
          shift += op.insLen - (op.e - op.s);
        }
      }
      return origOff + shift;
    }

    // applyAtomicEdits runs edits in ONE model.pushEditOperations call,
    // computing post-edit selections via offset shifts.
    // opts.preserveCursors: shift every original cursor in beforeSels via
    //   cumulative offset delta instead of emitting 1 cursor per edit.
    // opts.lineTargets: map each original cursor's lineNumber to its edit's
    //   computed target offset (for line-deduplicated o/O and linewise p/P).
    function applyAtomicEdits(edits, afterTargets, openUndo, closeUndo, opts) {
      var model = ed.getModel();
      if (!model || !edits.length || isReadOnly()) return;
      desiredCols = [];
      var beforeSels = currentSelections();
      var indexed = edits.map(function (op, idx) {
        return {
          op: op,
          target: afterTargets && afterTargets[idx] !== undefined ? afterTargets[idx] : 'start',
          s: model.getOffsetAt(makePos(op.range.startLineNumber, op.range.startColumn)),
          e: model.getOffsetAt(makePos(op.range.endLineNumber, op.range.endColumn)),
        };
      }).sort(function (a, b) { return a.s - b.s; });

      var eolLen = model.getEOL().length;
      function normLen(t) {
        if (!t) return 0;
        if (eolLen === 1) return t.length;
        return t.replace(/\r\n|\r|\n/g, model.getEOL()).length;
      }

      var opsMeta = indexed.map(function (item) {
        return {
          s: item.s,
          e: item.e,
          insLen: normLen(item.op.text),
          range: item.op.range,
          text: item.op.text,
          target: item.target,
          sourceLine: item.op.sourceLine,
        };
      });

      var shift = 0;
      var computedOffsets = [];
      var lineOffsetMap = Object.create(null);
      for (var i = 0; i < opsMeta.length; i++) {
        var meta = opsMeta[i];
        var place = meta.target;
        var off;
        var snapLead = false;
        if (place === 'end') off = meta.s + shift + meta.insLen;
        else if (place === 'lastChar') { off = meta.s + shift + Math.max(0, meta.insLen - 1); snapLead = true; }
        else if (typeof place === 'number') off = meta.s + shift + place;
        else off = meta.s + shift;
        computedOffsets.push({ off: off, snapLead: snapLead });
        if (meta.sourceLine !== undefined) {
          lineOffsetMap[meta.sourceLine] = { off: off, snapLead: snapLead };
        }
        shift += meta.insLen - (meta.e - meta.s);
      }

      var targetEntries;
      if (opts && opts.preserveCursors) {
        var biasRight = !!(opts && opts.insertBiasRight);
        targetEntries = beforeSels.map(function (s) {
          var refPos = s.isEmpty() ? selCursorPos(s) : selStartPos(s);
          var origOff = model.getOffsetAt(refPos);
          return { off: shiftOffsetThroughEdits(origOff, opsMeta, biasRight), snapLead: true };
        });
      } else if (opts && opts.lineTargets) {
        targetEntries = beforeSels.map(function (s) {
          var ln = selCursorPos(s).lineNumber;
          if (lineOffsetMap[ln]) return lineOffsetMap[ln];
          var origOff = model.getOffsetAt(selCursorPos(s));
          return { off: shiftOffsetThroughEdits(origOff, opsMeta, false), snapLead: true };
        });
      } else {
        targetEntries = computedOffsets;
      }

      var pushOps = opsMeta.map(function (m) {
        return { range: m.range, text: m.text, forceMoveMarkers: true };
      });

      function buildSels() {
        return targetEntries.map(function (entry) {
          var p = model.getPositionAt(clamp(entry.off, 0, model.getValueLength()));
          if (entry.snapLead) {
            p = makePos(p.lineNumber, snapToLeadCol(model.getLineContent(p.lineNumber), p.column));
          }
          return new monaco.Selection(p.lineNumber, p.column, p.lineNumber, p.column);
        });
      }

      applying = true;
      internalSelection = true;
      try {
        if (openUndo) ed.pushUndoStop();
        var finalSels = null;
        model.pushEditOperations(beforeSels, pushOps, function () {
          finalSels = buildSels();
          return finalSels;
        });
        if (!finalSels) finalSels = buildSels();
        if (typeof ed.setSelections === 'function') ed.setSelections(finalSels, 'vim');
        else ed.setSelection(finalSels[0]);
        if (closeUndo) ed.pushUndoStop();
      } finally {
        internalSelection = false;
        applying = false;
      }
    }

    // ---- Motion evaluation ------------------------------------------------

    function evalMotion(model, pos, spec, count, cursorIdx, op) {
      var lineCount = model.getLineCount();
      var kind = spec.kind;
      var target = pos;
      var inclusive = false;
      var linewise = false;

      switch (kind) {
        case 'h': {
          var ltH = model.getLineContent(pos.lineNumber);
          var colH = pos.column;
          for (var ih = 0; ih < count && colH > 1; ih++) colH = prevCodePointCol(ltH, colH);
          target = makePos(pos.lineNumber, colH);
          desiredCols[cursorIdx] = target.column;
          break;
        }
        case 'l': {
          var ltL = model.getLineContent(pos.lineNumber);
          var limL = op ? ltL.length + 1 : maxNormalCol(model, pos.lineNumber);
          var colL = snapToLeadCol(ltL, pos.column);
          for (var il = 0; il < count && colL < limL; il++) {
            var nxtL = nextCodePointCol(ltL, colL);
            if (nxtL > limL) { colL = limL; break; }
            colL = nxtL;
          }
          target = makePos(pos.lineNumber, colL);
          desiredCols[cursorIdx] = target.column;
          break;
        }
        case 'j': {
          var dcJ = desiredCols[cursorIdx] || pos.column;
          desiredCols[cursorIdx] = dcJ;
          var nlJ = clamp(pos.lineNumber + count, 1, lineCount);
          target = clampNormalPos(model, makePos(nlJ, dcJ));
          linewise = true;
          break;
        }
        case 'k': {
          var dcK = desiredCols[cursorIdx] || pos.column;
          desiredCols[cursorIdx] = dcK;
          var nlK = clamp(pos.lineNumber - count, 1, lineCount);
          target = clampNormalPos(model, makePos(nlK, dcK));
          linewise = true;
          break;
        }
        case '0':
          target = makePos(pos.lineNumber, 1);
          desiredCols[cursorIdx] = 1;
          break;
        case '^':
          target = makePos(pos.lineNumber, firstNonBlankCol(model.getLineContent(pos.lineNumber)));
          desiredCols[cursorIdx] = target.column;
          break;
        case '_': {
          var underLine = clamp(pos.lineNumber + count - 1, 1, lineCount);
          target = makePos(underLine, firstNonBlankCol(model.getLineContent(underLine)));
          desiredCols[cursorIdx] = target.column;
          linewise = true;
          break;
        }
        case '$': {
          var endLine = clamp(pos.lineNumber + count - 1, 1, lineCount);
          target = makePos(endLine, maxNormalCol(model, endLine));
          desiredCols[cursorIdx] = Infinity;
          inclusive = true;
          break;
        }
        case 'w':
        case 'W': {
          var bigW = kind === 'W';
          // Vim cw/cW quirk: when starting on non-whitespace, change to end of word.
          // If already on a 1-char token or end-of-word, step 1 ends at pos.
          if (op === 'c') {
            var lineText = model.getLineContent(pos.lineNumber);
            var c0 = snapToLeadCol(lineText, pos.column) - 1;
            var fnW = bigW ? bigClass : charClass;
            if (c0 < lineText.length && fnW(lineText[c0]) !== 0) {
              var nextC0 = nextCodePointCol(lineText, c0 + 1) - 1;
              var atWordEnd = nextC0 >= lineText.length || fnW(lineText[nextC0]) !== fnW(lineText[c0]);
              var pCw = pos;
              for (var kw = atWordEnd ? 1 : 0; kw < count; kw++) pCw = stepWordEnd(model, pCw, bigW);
              target = pCw;
              inclusive = true;
              break;
            }
          }
          var pw = pos;
          for (var iw = 0; iw < count; iw++) pw = stepWordForward(model, pw, bigW, !!op && iw === count - 1);
          target = pw;
          desiredCols[cursorIdx] = target.column;
          break;
        }
        case 'b':
        case 'B': {
          var pb = pos;
          for (var ib = 0; ib < count; ib++) pb = stepWordBackward(model, pb, kind === 'B');
          target = pb;
          desiredCols[cursorIdx] = target.column;
          break;
        }
        case 'e':
        case 'E': {
          var pe = pos;
          for (var ie = 0; ie < count; ie++) pe = stepWordEnd(model, pe, kind === 'E');
          target = pe;
          desiredCols[cursorIdx] = target.column;
          inclusive = true;
          break;
        }
        case 'gg': {
          var lnG1 = clamp(spec.hasCount ? count : 1, 1, lineCount);
          target = makePos(lnG1, firstNonBlankCol(model.getLineContent(lnG1)));
          desiredCols[cursorIdx] = target.column;
          linewise = true;
          break;
        }
        case 'G': {
          var lnG2 = clamp(spec.hasCount ? count : lineCount, 1, lineCount);
          target = makePos(lnG2, firstNonBlankCol(model.getLineContent(lnG2)));
          desiredCols[cursorIdx] = target.column;
          linewise = true;
          break;
        }
        case 'f':
        case 'F':
        case 't':
        case 'T': {
          var found = findCharOnLine(model, pos, kind, spec.ch, count, !!spec.isRepeat);
          if (!found) return null;
          target = found;
          desiredCols[cursorIdx] = target.column;
          inclusive = (kind === 'f' || kind === 't');
          break;
        }
        case '%': {
          var mpos = findMatchingBracket(model, pos);
          if (!mpos) return null;
          target = mpos;
          desiredCols[cursorIdx] = target.column;
          inclusive = true;
          break;
        }
        case '{':
          target = stepParagraph(model, pos, -1, count);
          desiredCols[cursorIdx] = target.column;
          break;
        case '}':
          target = stepParagraph(model, pos, 1, count);
          desiredCols[cursorIdx] = target.column;
          break;
        default:
          return null;
      }
      return { pos: target, inclusive: inclusive, linewise: linewise };
    }

    function rangeFromMotion(model, startPos, res) {
      if (res.linewise) {
        var l1 = Math.min(startPos.lineNumber, res.pos.lineNumber);
        var l2 = Math.max(startPos.lineNumber, res.pos.lineNumber);
        return { range: new monaco.Range(l1, 1, l2, model.getLineMaxColumn(l2)), linewise: true };
      }
      var a = startPos, b = res.pos;
      if (cmpPos(b, a) >= 0) {
        var endPos = res.inclusive ? nextColAfterCell(model, b) : b;
        return { range: new monaco.Range(a.lineNumber, a.column, endPos.lineNumber, endPos.column), linewise: false };
      }
      var backEnd = res.inclusive ? nextColAfterCell(model, a) : a;
      return { range: new monaco.Range(b.lineNumber, b.column, backEnd.lineNumber, backEnd.column), linewise: false };
    }

    function lineDeleteEdit(model, startLine, endLine) {
      var lineCount = model.getLineCount();
      if (startLine === 1 && endLine === lineCount) {
        return { range: new monaco.Range(1, 1, lineCount, model.getLineMaxColumn(lineCount)), text: '' };
      }
      if (endLine < lineCount) {
        return { range: new monaco.Range(startLine, 1, endLine + 1, 1), text: '' };
      }
      var prevLine = startLine - 1;
      return { range: new monaco.Range(prevLine, model.getLineMaxColumn(prevLine), endLine, model.getLineMaxColumn(endLine)), text: '' };
    }

    // ---- Execute motion in Normal or Visual -------------------------------

    function applyMotion(spec, count) {
      var model = ed.getModel();
      if (!model) return;
      hideHover();
      var sels = currentSelections();
      var nextSels = [];

      if (curMode === 'NORMAL') {
        for (var i = 0; i < sels.length; i++) {
          var pos = clampNormalPos(model, selCursorPos(sels[i]));
          var res = evalMotion(model, pos, spec, count, i, '');
          var p = res ? clampNormalPos(model, res.pos) : pos;
          nextSels.push(new monaco.Selection(p.lineNumber, p.column, p.lineNumber, p.column));
        }
        setSelectionsVim(nextSels);
        return;
      }

      if (curMode === 'VISUAL') {
        for (var j = 0; j < sels.length; j++) {
          var cells = visualCellsFromSelection(model, sels[j]);
          var resV = evalMotion(model, cells.head, spec, count, j, '');
          var newHead = resV ? clampNormalPos(model, resV.pos) : cells.head;
          nextSels.push(selectionFromVisualCells(monaco, model, cells.anchor, newHead));
        }
        setSelectionsVim(nextSels);
        return;
      }

      if (curMode === 'V-LINE') {
        for (var k = 0; k < sels.length; k++) {
          var anchorLine = selAnchorPos(sels[k]).lineNumber;
          var headLine = selCursorPos(sels[k]).lineNumber;
          var headPos = clampNormalPos(model, makePos(headLine, desiredCols[k] || 1));
          var resL = evalMotion(model, headPos, spec, count, k, '');
          var newHeadLine = resL ? resL.pos.lineNumber : headLine;
          nextSels.push(selectionFromVisualLines(monaco, model, anchorLine, newHeadLine));
        }
        setSelectionsVim(nextSels);
        return;
      }

      if (curMode === 'V-BLOCK' && blockState) {
        var lineCount = model.getLineCount();
        if (spec.kind === '$') {
          var endLn = clamp(blockState.head.lineNumber + count - 1, 1, lineCount);
          blockState.endOfLine = true;
          blockState.head = makePos(endLn, maxNormalCol(model, endLn));
          blockState.headCol = Infinity;
          syncBlockSelections(model);
          return;
        }
        if (spec.kind === 'j' || spec.kind === 'k' || spec.kind === 'gg' || spec.kind === 'G') {
          var nextLn = blockState.head.lineNumber;
          if (spec.kind === 'j') nextLn = clamp(nextLn + count, 1, lineCount);
          else if (spec.kind === 'k') nextLn = clamp(nextLn - count, 1, lineCount);
          else if (spec.kind === 'gg') nextLn = clamp(spec.hasCount ? count : 1, 1, lineCount);
          else nextLn = clamp(spec.hasCount ? count : lineCount, 1, lineCount);
          var ltNext = model.getLineContent(nextLn);
          var nextCol = blockState.endOfLine
            ? maxNormalCol(model, nextLn)
            : clampNormalPos(model, makePos(nextLn, colAtVisual(ltNext, blockState.headCol))).column;
          blockState.head = makePos(nextLn, nextCol);
          syncBlockSelections(model);
          return;
        }
        var curLt = model.getLineContent(blockState.head.lineNumber);
        var startHead = clampNormalPos(model, makePos(
          blockState.head.lineNumber,
          blockState.endOfLine ? maxNormalCol(model, blockState.head.lineNumber) : colAtVisual(curLt, blockState.headCol)
        ));
        desiredCols[0] = startHead.column;
        var resB = evalMotion(model, startHead, spec, count, 0, '');
        if (resB) {
          var nh = clampNormalPos(model, resB.pos);
          blockState.endOfLine = false;
          blockState.head = nh;
          blockState.headCol = visualColOf(model.getLineContent(nh.lineNumber), nh.column);
          syncBlockSelections(model);
        }
      }
    }

    // ---- Scroll & Viewport motions ----------------------------------------

    function visibleLineCount() {
      if (typeof ed.getVisibleRanges === 'function') {
        var vr = ed.getVisibleRanges();
        if (vr && vr.length) {
          var span = vr[0].endLineNumber - vr[0].startLineNumber + 1;
          if (span > 1) return span;
        }
      }
      var layout = ed.getLayoutInfo ? ed.getLayoutInfo() : null;
      var fi = ed.getOption ? ed.getOption(monaco.editor.EditorOption.fontInfo) : null;
      if (layout && layout.height && fi && fi.lineHeight) {
        return Math.max(1, Math.floor(layout.height / fi.lineHeight));
      }
      return 20;
    }

    function scrollLines(delta, count) {
      var step = Math.max(1, Math.round(delta)) * count;
      applyMotion({ kind: step > 0 ? 'j' : 'k' }, Math.min(MAX_COUNT, Math.abs(step)));
      var pos = ed.getPosition();
      if (pos && typeof ed.revealLineInCenter === 'function') ed.revealLineInCenter(pos.lineNumber);
      else if (pos && typeof ed.revealPositionInCenter === 'function') ed.revealPositionInCenter(pos);
    }

    function scrollViewportAlign(kind) {
      var pos = ed.getPosition();
      if (!pos) return;
      if (kind === 'z') {
        if (typeof ed.revealPositionInCenter === 'function') ed.revealPositionInCenter(pos);
        else if (typeof ed.revealLineInCenter === 'function') ed.revealLineInCenter(pos.lineNumber);
      } else if (kind === 't') {
        if (typeof ed.revealPositionNearTop === 'function') ed.revealPositionNearTop(pos);
        else if (typeof ed.revealLine === 'function') ed.revealLine(pos.lineNumber);
      } else if (kind === 'b') {
        if (typeof ed.getTopForLineNumber === 'function' && typeof ed.getLayoutInfo === 'function' && typeof ed.setScrollTop === 'function') {
          var top = ed.getTopForLineNumber(pos.lineNumber);
          var h = ed.getLayoutInfo().height || 400;
          var fi = ed.getOption(monaco.editor.EditorOption.fontInfo);
          var lh = (fi && fi.lineHeight) || 18;
          ed.setScrollTop(Math.max(0, top - h + lh * 2));
        }
      }
    }

    // ---- Operators --------------------------------------------------------

    function minSelectionOffset(model, sels) {
      if (!model || !sels || !sels.length) return null;
      var minOff = Infinity;
      for (var i = 0; i < sels.length; i++) {
        var off = model.getOffsetAt(selCursorPos(sels[i]));
        if (off < minOff) minOff = off;
      }
      return minOff === Infinity ? null : minOff;
    }

    function beginInsertSession(recordSpec, fromBlock) {
      if (isReadOnly()) return;
      hideHover();
      desiredCols = [];
      var model = ed.getModel();
      var headOff = minSelectionOffset(model, currentSelections());
      insertSession = { active: true, text: '', recordSpec: recordSpec, headOff: headOff, fromBlock: !!fromBlock };
      setMode('INSERT');
    }

    function finalizeInsertSession() {
      if (!insertSession) return;
      var sess = insertSession;
      insertSession = null;
      var model = ed.getModel();
      // If the cursor jumped away without typing afterwards, do not repeat stale text.
      var curMin = minSelectionOffset(model, currentSelections());
      if (sess.headOff !== null && curMin !== null && curMin !== sess.headOff) {
        sess.text = '';
        sess.recordSpec = { kind: 'insert', enterKind: 'i', count: 1 };
      }
      // Repeat [count]i<text><Esc> (and a/I/A/o/O or V-BLOCK I/A) count-1 extra times inside the same undo step.
      var repeatCount = sess.recordSpec &&
        (sess.recordSpec.kind === 'insert' || sess.recordSpec.kind === 'blockInsert') &&
        sess.recordSpec.count > 1 ? sess.recordSpec.count : 1;
      if (repeatCount > 1 && sess.text && model && !isReadOnly()) {
        var extra = repeatCount - 1;
        var eol = model.getEOL();
        var sels = currentSelections().slice().sort(function (a, b) {
          return cmpPos(selCursorPos(a), selCursorPos(b));
        });
        var repEdits = [];
        var repTargets = [];
        var isOpenLine = sess.recordSpec.enterKind === 'o' || sess.recordSpec.enterKind === 'O';
        var reserve = editBudget();
        if (reserve(utf8Bytes(sess.text) * extra * sels.length)) {
          for (var i = 0; i < sels.length; i++) {
            var p = selCursorPos(sels[i]);
            var repText;
            if (isOpenLine) {
              var indent = leadingIndent(model.getLineContent(p.lineNumber));
              if (!reserve((eol.length + indent.length) * extra)) {
                repEdits = null;
                break;
              }
              var chunk = eol + indent + sess.text;
              repText = chunk.repeat(extra);
            } else {
              repText = sess.text.repeat(extra);
            }
            repEdits.push({ range: new monaco.Range(p.lineNumber, p.column, p.lineNumber, p.column), text: repText });
            repTargets.push('end');
          }
          if (repEdits && repEdits.length) applyAtomicEdits(repEdits, repTargets, false, false);
        }
      }
      if (sess.recordSpec) {
        lastChange = Object.assign({}, sess.recordSpec, { insertedText: sess.text });
      }
    }

    function toggleCaseString(raw) {
      var out = '';
      for (var k = 0; k < raw.length; ) {
        var len = isSurrogatePairAt(raw, k) ? 2 : 1;
        var ch = raw.slice(k, k + len);
        var up = ch.toUpperCase();
        out += ch === up ? ch.toLowerCase() : up;
        k += len;
      }
      return out;
    }

    // applyOperator executes op ('d', 'c', 'y', '>', '<', 'gU', 'gu', 'g~')
    // over `targets` ([{ range, linewise }]).
    function applyOperator(op, targets, regName, recordSpec, replaying, opts) {
      var model = ed.getModel();
      if (!model || !targets.length) return;
      if (op !== 'y' && isReadOnly()) return;

      var allLinewise = targets.every(function (t) { return t.linewise; });

      // Merge overlapping targets cleanly.
      var merged;
      if (allLinewise) {
        var intervals = targets.map(function (t) {
          return { s: t.range.startLineNumber, e: t.range.endLineNumber };
        }).sort(function (a, b) { return a.s - b.s; });
        var lineMerged = [];
        for (var li = 0; li < intervals.length; li++) {
          var iv = intervals[li];
          if (!lineMerged.length || iv.s > lineMerged[lineMerged.length - 1].e + 1) {
            lineMerged.push({ s: iv.s, e: iv.e });
          } else if (iv.e > lineMerged[lineMerged.length - 1].e) {
            lineMerged[lineMerged.length - 1].e = iv.e;
          }
        }
        merged = lineMerged.map(function (iv) {
          return {
            range: new monaco.Range(iv.s, 1, iv.e, model.getLineMaxColumn(iv.e)),
            startLine: iv.s,
            endLine: iv.e,
            linewise: true,
          };
        });
      } else {
        merged = mergeEditRanges(model, targets);
      }

      var cEdits = null;
      var cTargets = null;
      if (op === 'c') {
        cEdits = [];
        cTargets = [];
        var cReserve = editBudget();
        var insertText = replaying && recordSpec && recordSpec.insertedText ? recordSpec.insertedText : '';
        for (var ci = 0; ci < merged.length; ci++) {
          var cm = merged[ci];
          if (allLinewise) {
            var indent = leadingIndent(model.getLineContent(cm.startLine));
            var cText = indent + insertText;
            if (!cReserve(utf8Bytes(cText))) return;
            var cRange = new monaco.Range(cm.startLine, 1, cm.endLine, model.getLineMaxColumn(cm.endLine));
            cEdits.push({ range: cRange, text: cText });
            cTargets.push(replaying ? 'lastChar' : 'end');
          } else {
            if (!cReserve(utf8Bytes(insertText))) return;
            cEdits.push({ range: cm.range, text: insertText });
            cTargets.push(replaying ? 'lastChar' : 'end');
          }
        }
      }

      // Collect yanked text for d/c/y.
      if (op === 'd' || op === 'c' || op === 'y') {
        var parts = merged.map(function (m) { return model.getValueInRange(m.range); });
        var joined = parts.join('\n');
        writeRegister(regName, joined, allLinewise, parts, op === 'y');
        if (op === 'y') {
          if (curMode === 'VISUAL' || curMode === 'V-LINE') {
            var ySels = merged.map(function (m) {
              return new monaco.Selection(m.range.startLineNumber, m.range.startColumn, m.range.startLineNumber, m.range.startColumn);
            });
            setSelectionsVim(ySels);
            setMode('NORMAL');
          }
          return;
        }
      }

      if (op === 'd') {
        var dEdits = [];
        var dTargets = [];
        for (var di = 0; di < merged.length; di++) {
          var dm = merged[di];
          if (allLinewise) {
            dEdits.push(lineDeleteEdit(model, dm.startLine, dm.endLine));
            dTargets.push('start');
          } else if (!dm.range.isEmpty()) {
            dEdits.push({ range: dm.range, text: '' });
            dTargets.push('start');
          }
        }
        if (dEdits.length) {
          applyAtomicEdits(dEdits, dTargets, true, true, allLinewise ? { preserveCursors: true } : null);
          var afterD = currentSelections().map(function (s) {
            var p = clampNormalPos(model, selCursorPos(s));
            if (allLinewise) p = makePos(p.lineNumber, firstNonBlankCol(model.getLineContent(p.lineNumber)));
            return new monaco.Selection(p.lineNumber, p.column, p.lineNumber, p.column);
          });
          setSelectionsVim(afterD);
        }
        if (!replaying && recordSpec) lastChange = recordSpec;
        if (curMode !== 'NORMAL') setMode('NORMAL');
        return;
      }

      if (op === 'c') {
        if (replaying) {
          applyAtomicEdits(cEdits, cTargets, true, true);
          var afterRepC = currentSelections().map(function (s) {
            var p = clampNormalPos(model, selCursorPos(s));
            return new monaco.Selection(p.lineNumber, p.column, p.lineNumber, p.column);
          });
          setSelectionsVim(afterRepC);
          if (curMode !== 'NORMAL') setMode('NORMAL');
        } else {
          // Open undo stop now; Esc from Insert will close it so c + typing is 1 undo unit!
          applyAtomicEdits(cEdits, cTargets, true, false);
          beginInsertSession(recordSpec);
        }
        return;
      }

      if (op === '>' || op === '<') {
        var mOpts = model.getOptions ? model.getOptions() : { tabSize: 2, insertSpaces: true };
        var tabSize = mOpts.tabSize || 2;
        var indentStr = mOpts.insertSpaces === false ? '\t' : ' '.repeat(tabSize);
        var indEdits = [];
        var indTargets = [];
        var lineSet = Object.create(null);
        for (var ii = 0; ii < merged.length; ii++) {
          var sl = merged[ii].range.startLineNumber;
          var el = merged[ii].range.endLineNumber;
          for (var ln = sl; ln <= el; ln++) {
            if (lineSet[ln]) continue;
            lineSet[ln] = true;
            var lt = model.getLineContent(ln);
            if (op === '>') {
              if (lt.length > 0) {
                indEdits.push({ range: new monaco.Range(ln, 1, ln, 1), text: indentStr });
                indTargets.push('end');
              }
            } else {
              var rem = 0;
              if (lt[0] === '\t') rem = 1;
              else {
                while (rem < tabSize && rem < lt.length && lt[rem] === ' ') rem++;
              }
              if (rem > 0) {
                indEdits.push({ range: new monaco.Range(ln, 1, ln, rem + 1), text: '' });
                indTargets.push('start');
              }
            }
          }
        }
        if (indEdits.length) {
          applyAtomicEdits(indEdits, indTargets, true, true, { preserveCursors: true, insertBiasRight: true });
          clampCurrentSelectionsNormal(model);
        }
        if (!replaying && recordSpec) lastChange = recordSpec;
        if (curMode !== 'NORMAL') setMode('NORMAL');
        return;
      }

      if (op === 'gU' || op === 'gu' || op === 'g~') {
        var caseEdits = [];
        var caseTargets = [];
        var moveAfter = !!(opts && opts.moveAfter);
        for (var gi = 0; gi < merged.length; gi++) {
          var gm = merged[gi];
          if (gm.range.isEmpty()) continue;
          var raw = model.getValueInRange(gm.range);
          var rep;
          if (op === 'gU') rep = raw.toUpperCase();
          else if (op === 'gu') rep = raw.toLowerCase();
          else rep = toggleCaseString(raw);
          caseEdits.push({ range: gm.range, text: rep });
          caseTargets.push(moveAfter ? 'end' : 'start');
        }
        if (caseEdits.length) {
          applyAtomicEdits(caseEdits, caseTargets, true, true);
          clampCurrentSelectionsNormal(model);
        }
        if (!replaying && recordSpec) lastChange = recordSpec;
        if (curMode !== 'NORMAL') setMode('NORMAL');
      }
    }

    function runOpWithMotion(op, motionSpec, count, regName, replaying) {
      var model = ed.getModel();
      if (!model) return;
      var sels = currentSelections();
      var targets = [];
      for (var i = 0; i < sels.length; i++) {
        var pos = clampNormalPos(model, selCursorPos(sels[i]));
        var res = evalMotion(model, pos, motionSpec, count, i, op);
        if (!res) continue;
        targets.push(rangeFromMotion(model, pos, res));
      }
      if (!targets.length) return;
      applyOperator(op, targets, regName, { kind: 'opMotion', op: op, motionSpec: motionSpec, count: count, regName: regName }, replaying);
    }

    function runOpLinewise(op, count, regName, replaying) {
      var model = ed.getModel();
      if (!model) return;
      var lineCount = model.getLineCount();
      var sels = currentSelections();
      var targets = [];
      for (var i = 0; i < sels.length; i++) {
        var sl = clamp(selCursorPos(sels[i]).lineNumber, 1, lineCount);
        var el = clamp(sl + count - 1, sl, lineCount);
        targets.push({ range: new monaco.Range(sl, 1, el, model.getLineMaxColumn(el)), linewise: true });
      }
      applyOperator(op, targets, regName, { kind: 'opLinewise', op: op, count: count, regName: regName }, replaying);
    }

    function runOpTextObject(op, inner, objKind, regName, count, replaying) {
      var model = ed.getModel();
      if (!model) return;
      var sels = currentSelections();
      var targets = [];
      for (var i = 0; i < sels.length; i++) {
        var pos = clampNormalPos(model, selCursorPos(sels[i]));
        var r = computeTextObject(monaco, model, pos, inner, objKind, count);
        if (r) targets.push({ range: r, linewise: false });
      }
      if (!targets.length) return;
      applyOperator(op, targets, regName, {
        kind: 'opTextObj', op: op, inner: inner, objKind: objKind, regName: regName, count: count,
      }, replaying);
    }

    function selectTextObjectVisual(inner, objKind, count) {
      var model = ed.getModel();
      if (!model) return;
      var sels = currentSelections();
      var next = [];
      for (var i = 0; i < sels.length; i++) {
        var cells = visualCellsFromSelection(model, sels[i]);
        var r = computeTextObject(monaco, model, cells.head, inner, objKind, count);
        if (r && !r.isEmpty()) next.push(new monaco.Selection(r.startLineNumber, r.startColumn, r.endLineNumber, r.endColumn));
        else next.push(sels[i]);
      }
      setSelectionsVim(next);
    }

    function runVisualOperator(op, regName) {
      var model = ed.getModel();
      if (!model) return;
      var sels = currentSelections();
      var isLine = curMode === 'V-LINE';
      var targets = sels.map(function (s) {
        if (isLine) {
          var sl = s.startLineNumber, el = s.endLineNumber;
          return { range: new monaco.Range(sl, 1, el, model.getLineMaxColumn(el)), linewise: true };
        }
        return { range: new monaco.Range(s.startLineNumber, s.startColumn, s.endLineNumber, s.endColumn), linewise: false };
      });
      var firstLen = Math.max(1, model.getValueInRange(targets[0].range).length);
      var firstLines = targets[0].range.endLineNumber - targets[0].range.startLineNumber + 1;
      applyOperator(op, targets, regName, {
        kind: 'visualOp', op: op, linewise: isLine, spanLen: firstLen, spanLines: firstLines, regName: regName,
      }, false);
    }

    // ---- Single-key mutators & Visual Block helpers -----------------------

    function stepColByCodePoints(lineText, startCol, count, backward) {
      var col = startCol;
      for (var k = 0; k < count; k++) {
        var next = backward ? prevCodePointCol(lineText, col) : nextCodePointCol(lineText, col);
        if (next === col) break;
        col = next;
      }
      return col;
    }

    function visualColOf(lineText, utf16Col) {
      return 1 + countCodePoints(lineText.slice(0, clamp(utf16Col, 1, lineText.length + 1) - 1));
    }

    function colAtVisual(lineText, visCol) {
      return stepColByCodePoints(lineText, 1, Math.max(0, visCol - 1), false);
    }

    function blockBounds(model, bs) {
      var maxLine = model.getLineCount();
      var aLine = clamp(bs.anchor.lineNumber, 1, maxLine);
      var hLine = clamp(bs.head.lineNumber, 1, maxLine);
      if (Math.abs(hLine - aLine) + 1 > MAX_CURSORS) {
        hLine = hLine >= aLine ? aLine + MAX_CURSORS - 1 : aLine - MAX_CURSORS + 1;
      }
      var topLine = Math.min(aLine, hLine);
      var botLine = Math.max(aLine, hLine);
      var leftVis = bs.endOfLine ? bs.anchorCol : Math.min(bs.anchorCol, bs.headCol);
      var rightVis = bs.endOfLine ? Infinity : Math.max(bs.anchorCol, bs.headCol);
      return {
        topLine: topLine,
        botLine: botLine,
        hLine: hLine,
        leftVis: leftVis,
        rightVis: rightVis,
        endOfLine: !!bs.endOfLine,
      };
    }

    function ensureBlockDecos() {
      if (!blockDecos && typeof ed.createDecorationsCollection === 'function') {
        blockDecos = ed.createDecorationsCollection();
      }
      return blockDecos;
    }

    function clearBlockHighlight() {
      if (blockDecos) blockDecos.clear();
    }

    // Visual Block paints its inclusive [leftVis..rightVis] rectangle via a
    // dedicated decoration collection and keeps one collapsed block cursor on
    // blockState.head. Monaco half-open selections would place a block cursor
    // one column past the right edge (skipping the anchor column on h/l) and
    // draw one block cursor on every row.
    function syncBlockSelections(model) {
      if (!model || !blockState) return;
      var b = blockBounds(model, blockState);
      var decos = [];
      for (var ln = b.topLine; ln <= b.botLine; ln++) {
        var lt = model.getLineContent(ln);
        var cpLen = countCodePoints(lt);
        if (cpLen >= b.leftVis) {
          var sc = colAtVisual(lt, b.leftVis);
          var ec = (b.endOfLine || cpLen < b.rightVis) ? (lt.length + 1) : nextCodePointCol(lt, colAtVisual(lt, b.rightVis));
          if (ec > sc) {
            decos.push({
              range: new monaco.Range(ln, sc, ln, ec),
              options: {
                description: 'bqui-vim-block',
                className: 'bqui-vim-block-sel',
                stickiness: monaco.editor.TrackedRangeStickiness.NeverGrowsWhenTypingAtEdges,
              },
            });
          }
        }
      }
      var coll = ensureBlockDecos();
      if (coll) coll.set(decos);
      var hLt = model.getLineContent(b.hLine);
      var hCol = b.endOfLine ? maxNormalCol(model, b.hLine) : colAtVisual(hLt, blockState.headCol);
      var p = clampNormalPos(model, makePos(b.hLine, hCol));
      setSelectionsVim([new monaco.Selection(p.lineNumber, p.column, p.lineNumber, p.column)]);
    }

    function enterVisualBlock(count, hasCnt) {
      var model = ed.getModel();
      if (!model) return;
      if (curMode === 'V-BLOCK') {
        handleEscape();
        return;
      }
      desiredCols = [];
      if (curMode === 'VISUAL') {
        var cells = visualCellsFromSelection(model, currentSelections()[0]);
        var aColV = visualColOf(model.getLineContent(cells.anchor.lineNumber), cells.anchor.column);
        var hColV = visualColOf(model.getLineContent(cells.head.lineNumber), cells.head.column);
        blockState = { anchor: cells.anchor, anchorCol: aColV, head: cells.head, headCol: hColV, endOfLine: false };
      } else if (curMode === 'V-LINE') {
        var s0 = currentSelections()[0];
        var aLine = selAnchorPos(s0).lineNumber;
        var hLine = selCursorPos(s0).lineNumber;
        blockState = {
          anchor: makePos(aLine, 1),
          anchorCol: 1,
          head: makePos(hLine, maxNormalCol(model, hLine)),
          headCol: Infinity,
          endOfLine: true,
        };
      } else {
        var p = clampNormalPos(model, selCursorPos(currentSelections()[0]));
        var lt = model.getLineContent(p.lineNumber);
        var aCol = visualColOf(lt, p.column);
        var hCol = hasCnt && count > 1 ? aCol + count - 1 : aCol;
        var hUtf = clampNormalPos(model, makePos(p.lineNumber, colAtVisual(lt, hCol)));
        blockState = { anchor: p, anchorCol: aCol, head: hUtf, headCol: hCol, endOfLine: false };
      }
      curMode = 'V-BLOCK';
      clearPending();
      applyCursorStyle();
      syncBlockSelections(model);
      emitMode();
    }

    function setSingleNormalCursor(model, lineNumber, visCol) {
      var ln = clamp(lineNumber, 1, model.getLineCount());
      var lt = model.getLineContent(ln);
      var p = clampNormalPos(model, makePos(ln, visCol === Infinity ? maxNormalCol(model, ln) : colAtVisual(lt, visCol)));
      setSelectionsVim([new monaco.Selection(p.lineNumber, p.column, p.lineNumber, p.column)]);
    }

    function syntheticBlockBoundsFromCursor(model, rows, cols, endOfLine) {
      var pos = clampNormalPos(model, selCursorPos(currentSelections()[0]));
      var lt = model.getLineContent(pos.lineNumber);
      var leftVis = visualColOf(lt, pos.column);
      var rCount = clamp(rows || 1, 1, MAX_CURSORS);
      var botLine = Math.min(model.getLineCount(), pos.lineNumber + rCount - 1);
      var rightVis = endOfLine ? Infinity : leftVis + Math.max(1, cols || 1) - 1;
      return {
        topLine: pos.lineNumber,
        botLine: botLine,
        hLine: botLine,
        leftVis: leftVis,
        rightVis: rightVis,
        endOfLine: !!endOfLine,
      };
    }

    function runBlockInsert(enterKind, count, replaying, repText, replayBounds) {
      if (isReadOnly()) return;
      var model = ed.getModel();
      if (!model) return;
      var b = replayBounds || (blockState ? blockBounds(model, blockState) : null);
      if (!b) return;
      var rows = b.botLine - b.topLine + 1;
      var cols = b.endOfLine ? 0 : (b.rightVis - b.leftVis + 1);
      var reserve = editBudget();
      if (replaying && !reserve(utf8Bytes(repText) * Math.max(1, count || 1) * rows)) return;
      var insText = replaying ? (repText || '').repeat(Math.max(1, count || 1)) : '';

      if (enterKind === 'I') {
        var iSels = [];
        var iEdits = [];
        for (var ln = b.topLine; ln <= b.botLine; ln++) {
          var lt = model.getLineContent(ln);
          var cpLen = countCodePoints(lt);
          if (cpLen + 1 >= b.leftVis) {
            var col = colAtVisual(lt, b.leftVis);
            iSels.push(new monaco.Selection(ln, col, ln, col));
            if (replaying && insText) {
              iEdits.push({ range: new monaco.Range(ln, col, ln, col), text: insText });
            }
          }
        }
        if (!iSels.length) {
          setSingleNormalCursor(model, b.topLine, b.leftVis);
          setMode('NORMAL');
          return;
        }
        if (replaying) {
          if (iEdits.length) applyAtomicEdits(iEdits, iEdits.map(function () { return 'lastChar'; }), true, true);
          setSingleNormalCursor(model, b.topLine, b.leftVis + Math.max(0, countCodePoints(insText) - 1));
          if (curMode !== 'NORMAL') setMode('NORMAL');
          return;
        }
        ed.pushUndoStop();
        setSelectionsVim(iSels);
        beginInsertSession({
          kind: 'blockInsert', enterKind: 'I', blockRows: rows, blockCols: cols, endOfLine: b.endOfLine, count: count,
        }, true);
        return;
      }

      // enterKind === 'A'
      var aEdits = [];
      var aTargets = [];
      var aSels = [];
      var needsPadEdit = false;
      for (var lnA = b.topLine; lnA <= b.botLine; lnA++) {
        var ltA = model.getLineContent(lnA);
        var cpLenA = countCodePoints(ltA);
        if (b.endOfLine) {
          var eolCol = ltA.length + 1;
          aSels.push(new monaco.Selection(lnA, eolCol, lnA, eolCol));
          if (replaying && insText) {
            aEdits.push({ range: new monaco.Range(lnA, eolCol, lnA, eolCol), text: insText });
            aTargets.push('lastChar');
          }
        } else {
          var padding = Math.max(0, b.rightVis - cpLenA);
          if (!reserve(padding)) return;
          var pad = ' '.repeat(padding);
          if (pad.length) needsPadEdit = true;
          var colA = cpLenA < b.rightVis ? (ltA.length + 1) : nextCodePointCol(ltA, colAtVisual(ltA, b.rightVis));
          aSels.push(new monaco.Selection(lnA, colA, lnA, colA));
          aEdits.push({ range: new monaco.Range(lnA, colA, lnA, colA), text: pad + insText });
          aTargets.push(replaying ? 'lastChar' : 'end');
        }
      }
      if (replaying) {
        if (aEdits.length && (needsPadEdit || insText.length)) {
          applyAtomicEdits(aEdits, aTargets, true, true);
        }
        var topAfter = currentSelections()[0];
        if (topAfter) {
          var pTop = clampNormalPos(model, selCursorPos(topAfter));
          setSelectionsVim([new monaco.Selection(pTop.lineNumber, pTop.column, pTop.lineNumber, pTop.column)]);
        }
        if (curMode !== 'NORMAL') setMode('NORMAL');
        return;
      }
      if (needsPadEdit) {
        applyAtomicEdits(aEdits, aTargets, true, false);
      } else {
        ed.pushUndoStop();
        setSelectionsVim(aSels);
      }
      beginInsertSession({
        kind: 'blockInsert', enterKind: 'A', blockRows: rows, blockCols: cols, endOfLine: b.endOfLine, count: count,
      }, true);
    }

    function runBlockOperator(op, toEOL, regName, replaying, repText, replayBounds) {
      var model = ed.getModel();
      if (!model) return;
      if (op !== 'y' && isReadOnly()) return;
      var b = replayBounds || (blockState ? blockBounds(model, blockState) : null);
      if (!b) return;
      var effEOL = !!(toEOL || b.endOfLine);
      var rows = b.botLine - b.topLine + 1;
      var cols = effEOL ? 0 : (b.rightVis - b.leftVis + 1);

      if (op === '>' || op === '<') {
        var indTargets = [];
        for (var li = b.topLine; li <= b.botLine; li++) {
          indTargets.push({ range: new monaco.Range(li, 1, li, model.getLineMaxColumn(li)), linewise: false });
        }
        var indSpec = { kind: 'blockOp', op: op, toEOL: effEOL, blockRows: rows, blockCols: cols, regName: regName };
        applyOperator(op, indTargets, regName, indSpec, replaying);
        setSingleNormalCursor(model, b.topLine, firstNonBlankCol(model.getLineContent(b.topLine)));
        if (curMode !== 'NORMAL') setMode('NORMAL');
        return;
      }

      var yankParts = [];
      var ranges = [];
      var changeEdits = [];
      var changeTargets = [];
      var insText = replaying ? (repText || '') : '';
      var insBytes = utf8Bytes(insText);
      var cReserve = op === 'c' ? editBudget() : null;

      for (var ln = b.topLine; ln <= b.botLine; ln++) {
        var lt = model.getLineContent(ln);
        var cpLen = countCodePoints(lt);
        if (cpLen >= b.leftVis) {
          var sc = colAtVisual(lt, b.leftVis);
          var ec = (effEOL || cpLen < b.rightVis) ? (lt.length + 1) : nextCodePointCol(lt, colAtVisual(lt, b.rightVis));
          var r = new monaco.Range(ln, sc, ln, ec);
          yankParts.push(model.getValueInRange(r));
          if (!r.isEmpty()) ranges.push({ range: r, linewise: false });
          if (cReserve && !cReserve(insBytes)) return;
          changeEdits.push({ range: r, text: insText });
          changeTargets.push(replaying ? 'lastChar' : 'end');
        } else {
          yankParts.push('');
          if (op === 'c' && cpLen + 1 === b.leftVis) {
            if (cReserve && !cReserve(insBytes)) return;
            var ec2 = lt.length + 1;
            changeEdits.push({ range: new monaco.Range(ln, ec2, ln, ec2), text: insText });
            changeTargets.push(replaying ? 'lastChar' : 'end');
          }
        }
      }

      if (op === 'y' || op === 'd' || op === 'c') {
        writeRegister(regName, yankParts.join('\n'), false, yankParts, op === 'y', true);
      }

      if (op === 'y') {
        setSingleNormalCursor(model, b.topLine, b.leftVis);
        setMode('NORMAL');
        return;
      }

      var spec = {
        kind: 'blockOp', op: op, toEOL: effEOL, blockRows: rows, blockCols: cols, regName: regName, insertedText: insText,
      };

      if (op === 'c') {
        if (!changeEdits.length) {
          setSingleNormalCursor(model, b.topLine, b.leftVis);
          setMode('NORMAL');
          return;
        }
        if (replaying) {
          applyAtomicEdits(changeEdits, changeTargets, true, true);
          setSingleNormalCursor(model, b.topLine, b.leftVis + Math.max(0, countCodePoints(insText) - 1));
          if (curMode !== 'NORMAL') setMode('NORMAL');
          return;
        }
        applyAtomicEdits(changeEdits, changeTargets, true, false);
        beginInsertSession(spec, true);
        return;
      }

      if (op === 'd') {
        if (ranges.length) {
          var dEdits = ranges.map(function (t) { return { range: t.range, text: '' }; });
          applyAtomicEdits(dEdits, dEdits.map(function () { return 'start'; }), true, true);
        }
        if (!replaying) lastChange = spec;
        setSingleNormalCursor(model, b.topLine, b.leftVis);
        setMode('NORMAL');
        return;
      }

      if (op === 'gU' || op === 'gu' || op === 'g~') {
        if (ranges.length) applyOperator(op, ranges, regName, spec, replaying);
        else if (!replaying) lastChange = spec;
        setSingleNormalCursor(model, b.topLine, b.leftVis);
        if (curMode !== 'NORMAL') setMode('NORMAL');
      }
    }

    function replaceCodePointsKeepingNewlines(raw, ch) {
      var out = '';
      for (var i = 0; i < raw.length; ) {
        var c = raw[i];
        if (c === '\r' || c === '\n') {
          out += c;
          i++;
        } else {
          out += ch;
          i += isSurrogatePairAt(raw, i) ? 2 : 1;
        }
      }
      return out;
    }

    function replaceCodePointsBounded(raw, ch, chBytes, reserve) {
      var bytes = 0;
      for (var j = 0; j < raw.length; ) {
        var c = raw[j];
        if (c === '\r' || c === '\n') {
          bytes += 1;
          j++;
        } else {
          bytes += chBytes;
          j += isSurrogatePairAt(raw, j) ? 2 : 1;
        }
      }
      if (!reserve(bytes)) return null;
      return replaceCodePointsKeepingNewlines(raw, ch);
    }

    function runVisualReplaceChar(ch, replaying, replaySpec) {
      if (isReadOnly() || !isSingleCodePoint(ch)) return;
      var model = ed.getModel();
      if (!model) return;
      var reserve = editBudget();
      var chBytes = utf8Bytes(ch);
      if (replaying && replaySpec && replaySpec.wasBlock) {
        var rb = syntheticBlockBoundsFromCursor(model, replaySpec.blockRows, replaySpec.blockCols, replaySpec.endOfLine);
        var rEdits = [];
        for (var rln = rb.topLine; rln <= rb.botLine; rln++) {
          var rlt = model.getLineContent(rln);
          var rcp = countCodePoints(rlt);
          if (rcp >= rb.leftVis) {
            var rsc = colAtVisual(rlt, rb.leftVis);
            var rec = (rb.endOfLine || rcp < rb.rightVis) ? (rlt.length + 1) : nextCodePointCol(rlt, colAtVisual(rlt, rb.rightVis));
            var rr = new monaco.Range(rln, rsc, rln, rec);
            var rRaw = model.getValueInRange(rr);
            if (rRaw.length) {
              var rRep = replaceCodePointsBounded(rRaw, ch, chBytes, reserve);
              if (rRep === null) return;
              rEdits.push({ range: rr, text: rRep });
            }
          }
        }
        if (rEdits.length) applyAtomicEdits(rEdits, rEdits.map(function () { return 'start'; }), true, true);
        setSingleNormalCursor(model, rb.topLine, rb.leftVis);
        if (curMode !== 'NORMAL') setMode('NORMAL');
        return;
      }

      if (curMode === 'V-BLOCK' && blockState) {
        var b = blockBounds(model, blockState);
        var bEdits = [];
        for (var ln = b.topLine; ln <= b.botLine; ln++) {
          var lt = model.getLineContent(ln);
          var cpLen = countCodePoints(lt);
          if (cpLen >= b.leftVis) {
            var sc = colAtVisual(lt, b.leftVis);
            var ec = (b.endOfLine || cpLen < b.rightVis) ? (lt.length + 1) : nextCodePointCol(lt, colAtVisual(lt, b.rightVis));
            var r = new monaco.Range(ln, sc, ln, ec);
            var raw = model.getValueInRange(r);
            if (raw.length) {
              var bRep = replaceCodePointsBounded(raw, ch, chBytes, reserve);
              if (bRep === null) return;
              bEdits.push({ range: r, text: bRep });
            }
          }
        }
        if (bEdits.length) applyAtomicEdits(bEdits, bEdits.map(function () { return 'start'; }), true, true);
        lastChange = {
          kind: 'visualReplaceChar', ch: ch, wasBlock: true,
          blockRows: b.botLine - b.topLine + 1,
          blockCols: b.endOfLine ? 0 : (b.rightVis - b.leftVis + 1),
          endOfLine: b.endOfLine,
        };
        setSingleNormalCursor(model, b.topLine, b.leftVis);
        setMode('NORMAL');
        return;
      }

      var isLine = curMode === 'V-LINE';
      var sels = currentSelections();
      var items = sels.map(function (s) {
        return {
          range: isLine
            ? new monaco.Range(s.startLineNumber, 1, s.endLineNumber, model.getLineMaxColumn(s.endLineNumber))
            : new monaco.Range(s.startLineNumber, s.startColumn, s.endLineNumber, s.endColumn),
        };
      });
      var merged = mergeEditRanges(model, items);
      var edits = [];
      for (var i = 0; i < merged.length; i++) {
        var rawV = model.getValueInRange(merged[i].range);
        if (rawV.length) {
          var vRep = replaceCodePointsBounded(rawV, ch, chBytes, reserve);
          if (vRep === null) return;
          edits.push({ range: merged[i].range, text: vRep });
        }
      }
      if (edits.length) {
        applyAtomicEdits(edits, edits.map(function () { return 'start'; }), true, true);
        clampCurrentSelectionsNormal(model);
        var spanLen = countCodePoints(model.getValueInRange(merged[0].range));
        lastChange = { kind: 'replaceChar', ch: ch, count: clamp(spanLen, 1, MAX_COUNT) };
      }
      setMode('NORMAL');
    }

    function runDeleteChars(before, count, regName, enterInsert, replaying, repText) {
      if (isReadOnly()) return;
      var model = ed.getModel();
      if (!model) return;
      var sels = currentSelections();
      var targets = [];
      for (var i = 0; i < sels.length; i++) {
        var pos = clampNormalPos(model, selCursorPos(sels[i]));
        var lt = model.getLineContent(pos.lineNumber);
        if (before) {
          var sc = stepColByCodePoints(lt, pos.column, count, true);
          if (sc < pos.column) targets.push({ range: new monaco.Range(pos.lineNumber, sc, pos.lineNumber, pos.column), linewise: false });
        } else {
          var ec = stepColByCodePoints(lt, pos.column, count, false);
          if (ec > pos.column) targets.push({ range: new monaco.Range(pos.lineNumber, pos.column, pos.lineNumber, ec), linewise: false });
        }
      }
      if (!targets.length) {
        if (enterInsert && !replaying) {
          ed.pushUndoStop();
          beginInsertSession({ kind: 'insert', enterKind: 'i', count: 1 });
        }
        return;
      }
      var spec = { kind: 'delChars', before: before, count: count, regName: regName, enterInsert: enterInsert, insertedText: repText || '' };
      applyOperator(enterInsert ? 'c' : 'd', targets, regName, spec, replaying);
    }

    function runToggleCaseChars(count, replaying) {
      if (isReadOnly()) return;
      var model = ed.getModel();
      if (!model) return;
      var sels = currentSelections();
      var targets = [];
      for (var i = 0; i < sels.length; i++) {
        var pos = clampNormalPos(model, selCursorPos(sels[i]));
        var lt = model.getLineContent(pos.lineNumber);
        var ec = stepColByCodePoints(lt, pos.column, count, false);
        if (ec > pos.column) {
          targets.push({ range: new monaco.Range(pos.lineNumber, pos.column, pos.lineNumber, ec), linewise: false });
        }
      }
      if (!targets.length) return;
      applyOperator('g~', targets, '', { kind: 'toggleCase', count: count }, replaying, { moveAfter: true });
    }

    function runReplaceChar(ch, count, replaying) {
      if (isReadOnly()) return;
      var model = ed.getModel();
      if (!model) return;
      var sels = currentSelections();
      var items = [];
      for (var i = 0; i < sels.length; i++) {
        var pos = clampNormalPos(model, selCursorPos(sels[i]));
        var lt = model.getLineContent(pos.lineNumber);
        if (!lt.length) continue;
        var ec = pos.column;
        var stepped = 0;
        for (var k = 0; k < count; k++) {
          var nxt = nextCodePointCol(lt, ec);
          if (nxt === ec) break;
          ec = nxt;
          stepped++;
        }
        if (stepped === count) {
          items.push({ range: new monaco.Range(pos.lineNumber, pos.column, pos.lineNumber, ec) });
        }
      }
      var merged = mergeEditRanges(model, items);
      if (merged.length) {
        var reserve = editBudget();
        var chBytes = utf8Bytes(ch);
        var edits = [];
        for (var mi = 0; mi < merged.length; mi++) {
          var n = countCodePoints(model.getValueInRange(merged[mi].range));
          if (!reserve(n * chBytes)) return;
          edits.push({ range: merged[mi].range, text: ch.repeat(n) });
        }
        var targets = edits.map(function () { return 'lastChar'; });
        applyAtomicEdits(edits, targets, true, true);
        if (!replaying) lastChange = { kind: 'replaceChar', ch: ch, count: clamp(count, 1, MAX_COUNT) };
      }
      setMode('NORMAL');
    }

    function runJoinLines(count, replaying) {
      if (isReadOnly()) return;
      var model = ed.getModel();
      if (!model) return;
      var lineCount = model.getLineCount();
      var joins = Math.max(1, count > 1 ? count - 1 : 1);
      var sels = currentSelections();
      if (curMode === 'V-BLOCK' && blockState) {
        var jb = blockBounds(model, blockState);
        sels = [new monaco.Selection(jb.topLine, 1, jb.botLine, model.getLineMaxColumn(jb.botLine))];
      }
      var items = [];
      for (var i = 0; i < sels.length; i++) {
        var sl, el;
        if (isVisualMode()) {
          sl = sels[i].startLineNumber;
          el = Math.max(sl + 1, sels[i].endLineNumber);
        } else {
          sl = selCursorPos(sels[i]).lineNumber;
          el = sl + joins;
        }
        el = Math.min(el, lineCount);
        if (sl >= el) continue;
        var origLine = model.getLineContent(sl);
        var joined = origLine;
        for (var ln = sl + 1; ln <= el; ln++) {
          var next = model.getLineContent(ln).replace(/^[ \t]+/, '');
          if (next.length) {
            if (joined.length && !/[ \t]$/.test(joined)) joined += ' ';
            joined += next;
          }
        }
        // Replace only from end of line sl through end of line el so cursors on
        // line sl keep their offsets untouched.
        items.push({
          sl: sl,
          el: el,
          range: new monaco.Range(sl, origLine.length + 1, el, model.getLineMaxColumn(el)),
          text: joined.slice(origLine.length),
        });
      }
      if (!items.length) {
        if (curMode !== 'NORMAL') setMode('NORMAL');
        return;
      }
      items.sort(function (a, b) { return a.sl - b.sl; });
      var clean = [];
      for (var j = 0; j < items.length; j++) {
        if (!clean.length || items[j].sl > clean[clean.length - 1].el) {
          clean.push(items[j]);
        }
      }
      var preserve = sels.length > 1;
      applyAtomicEdits(clean, clean.map(function () { return 'start'; }), true, true, preserve ? { preserveCursors: true } : null);
      clampCurrentSelectionsNormal(model);
      if (!replaying) lastChange = { kind: 'join', count: count };
      if (curMode !== 'NORMAL') setMode('NORMAL');
    }

    // Reserve space before expanding text. The allowance is shared by all
    // destinations of one edit, including line breaks and padding.
    function editBudget() {
      var remaining = MAX_REGISTER_BYTES;
      return function (bytes) {
        remaining -= bytes;
        if (remaining >= 0) return true;
        bar.showMessage('Edit limit exceeded (16 MiB)');
        return false;
      };
    }

    function runPasteWithEntry(entry, before, count, regName, replaying) {
      if (isReadOnly() || !entry) return;
      var model = ed.getModel();
      if (!model) return;
      var sels = currentSelections();
      var eol = model.getEOL();
      var reserve = editBudget();

      var edits = [];
      var targets = [];

      if (curMode === 'V-BLOCK' && blockState) {
        var pb = blockBounds(model, blockState);
        var pParts = [];
        for (var pln = pb.topLine; pln <= pb.botLine; pln++) {
          var plt = model.getLineContent(pln);
          var pcp = countCodePoints(plt);
          if (pcp >= pb.leftVis) {
            var psc = colAtVisual(plt, pb.leftVis);
            var pec = (pb.endOfLine || pcp < pb.rightVis) ? (plt.length + 1) : nextCodePointCol(plt, colAtVisual(plt, pb.rightVis));
            var pr = new monaco.Range(pln, psc, pln, pec);
            pParts.push(model.getValueInRange(pr));
            var idxB = pln - pb.topLine;
            var repPiece = entry.parts && idxB < entry.parts.length ? entry.parts[idxB] : (idxB === 0 ? entry.text : '');
            if (!reserve(utf8Bytes(repPiece) * count)) return;
            edits.push({ range: pr, text: repPiece.repeat(count) });
            targets.push('start');
          } else {
            pParts.push('');
          }
        }
        if (edits.length) {
          applyAtomicEdits(edits, targets, true, true);
          if (regName !== '_') writeRegister('"', pParts.join('\n'), false, pParts, false, true);
        }
        if (!replaying) lastChange = { kind: 'paste', before: before, count: count, regName: regName };
        setSingleNormalCursor(model, pb.topLine, pb.leftVis);
        setMode('NORMAL');
        return;
      }

      if (curMode === 'VISUAL' || curMode === 'V-LINE') {
        var isLine = curMode === 'V-LINE';
        // Sort target selections ascending BEFORE pairing entry.parts[i].
        var sortedSels = sels.slice().sort(function (a, b) {
          return cmpPos(selStartPos(a), selStartPos(b));
        });
        var visRanges = [];
        for (var vi = 0; vi < sortedSels.length; vi++) {
          var s = sortedSels[vi];
          var r = isLine
            ? new monaco.Range(s.startLineNumber, 1, s.endLineNumber, model.getLineMaxColumn(s.endLineNumber))
            : new monaco.Range(s.startLineNumber, s.startColumn, s.endLineNumber, s.endColumn);
          if (visRanges.length && cmpPos(r.getStartPosition(), visRanges[visRanges.length - 1].getEndPosition()) < 0) continue;
          visRanges.push(r);
        }
        var visPerCursor = entry.parts && entry.parts.length === visRanges.length;
        var replacedParts = visRanges.map(function (vr) { return model.getValueInRange(vr); });
        for (var vj = 0; vj < visRanges.length; vj++) {
          var raw = visPerCursor ? entry.parts[vj] : entry.text;
          if (!reserve(utf8Bytes(raw) * count)) return;
          edits.push({ range: visRanges[vj], text: raw.repeat(count) });
          targets.push('lastChar');
        }
        if (edits.length) {
          applyAtomicEdits(edits, targets, true, true);
          clampCurrentSelectionsNormal(model);
          if (regName !== '_') {
            writeRegister('"', replacedParts.join('\n'), isLine, replacedParts, false);
          }
        }
        if (!replaying) lastChange = { kind: 'paste', before: before, count: count, regName: regName };
        setMode('NORMAL');
        return;
      }

      // Normal mode paste: sort cursors ascending before pairing entry.parts[i].
      var ordered = sels.map(function (s) {
        return clampNormalPos(model, selCursorPos(s));
      }).sort(cmpPos);

      if (entry.blockwise && entry.parts && entry.parts.length > 0 && ordered.length === 1) {
        var posB = ordered[0];
        var lt0 = model.getLineContent(posB.lineNumber);
        var insUtf0 = before ? posB.column : (lt0.length > 0 ? nextCodePointCol(lt0, posB.column) : 1);
        var targetVis = visualColOf(lt0, insUtf0);
        var totalLines = model.getLineCount();
        var trailingLines = [];
        for (var br = 0; br < entry.parts.length; br++) {
          if (!reserve(utf8Bytes(entry.parts[br]) * count)) return;
          var rowText = entry.parts[br].repeat(count);
          var rowLn = posB.lineNumber + br;
          if (rowLn <= totalLines) {
            var rLt = model.getLineContent(rowLn);
            var rCp = countCodePoints(rLt);
            if (rCp + 1 < targetVis) {
              if (rowText.length > 0) {
                if (!reserve(targetVis - 1 - rCp)) return;
                var padB = ' '.repeat(targetVis - 1 - rCp);
                var rEnd = rLt.length + 1;
                edits.push({ range: new monaco.Range(rowLn, rEnd, rowLn, rEnd), text: padB + rowText });
                targets.push('start');
              }
            } else {
              var insC = colAtVisual(rLt, targetVis);
              edits.push({ range: new monaco.Range(rowLn, insC, rowLn, insC), text: rowText });
              targets.push('start');
            }
          } else {
            var padding = rowText.length > 0 ? targetVis - 1 : 0;
            if (!reserve(eol.length + padding)) return;
            var padEof = ' '.repeat(padding);
            trailingLines.push(padEof + rowText);
          }
        }
        if (trailingLines.length) {
          var lastMax = model.getLineMaxColumn(totalLines);
          edits.push({ range: new monaco.Range(totalLines, lastMax, totalLines, lastMax), text: eol + trailingLines.join(eol) });
          targets.push('start');
        }
        if (edits.length) {
          applyAtomicEdits(edits, targets, true, true);
        }
        setSingleNormalCursor(model, posB.lineNumber, targetVis);
        if (!replaying) lastChange = { kind: 'paste', before: before, count: count, regName: regName };
        return;
      }

      var perCursor = entry.parts && entry.parts.length === ordered.length;

      var seenLines = Object.create(null);
      for (var i = 0; i < ordered.length; i++) {
        var pos = ordered[i];
        var piece = perCursor ? entry.parts[i] : entry.text;
        if (entry.linewise) {
          if (seenLines[pos.lineNumber]) continue;
          seenLines[pos.lineNumber] = true;
          if (!reserve((utf8Bytes(piece) + eol.length) * count)) return;
          var repLines = [];
          for (var c = 0; c < count; c++) repLines.push(piece);
          var block = repLines.join(eol);
          if (before) {
            edits.push({ range: new monaco.Range(pos.lineNumber, 1, pos.lineNumber, 1), text: block + eol, sourceLine: pos.lineNumber });
            targets.push(firstNonBlankCol(piece.split(/\r?\n/)[0]) - 1);
          } else {
            var maxCol = model.getLineMaxColumn(pos.lineNumber);
            edits.push({ range: new monaco.Range(pos.lineNumber, maxCol, pos.lineNumber, maxCol), text: eol + block, sourceLine: pos.lineNumber });
            targets.push(eol.length + firstNonBlankCol(piece.split(/\r?\n/)[0]) - 1);
          }
        } else {
          var lineText = model.getLineContent(pos.lineNumber);
          var insCol = before ? pos.column : (lineText.length > 0 ? nextCodePointCol(lineText, pos.column) : 1);
          if (!reserve(utf8Bytes(piece) * count)) return;
          var text = piece.repeat(count);
          edits.push({ range: new monaco.Range(pos.lineNumber, insCol, pos.lineNumber, insCol), text: text });
          targets.push('lastChar');
        }
      }
      if (edits.length) {
        applyAtomicEdits(edits, targets, true, true, entry.linewise ? { lineTargets: true } : null);
        clampCurrentSelectionsNormal(model);
      }
      if (!replaying) lastChange = { kind: 'paste', before: before, count: count, regName: regName };
    }

    function runPaste(before, count, regName, replaying) {
      if (isReadOnly()) return;
      if ((regName === '+' || regName === '*') &&
          typeof navigator !== 'undefined' && navigator.clipboard && typeof navigator.clipboard.readText === 'function') {
        var fallback = readRegister(regName);
        var targetModel = ed.getModel();
        try {
          var p = navigator.clipboard.readText();
          if (p && typeof p.then === 'function') {
            p.then(function (clipText) {
              if (!enabled || ed.getModel() !== targetModel) return;
              if (typeof clipText === 'string' && clipText.length) {
                if (fallback && clipText === fallback.text) {
                  runPasteWithEntry(fallback, before, count, regName, replaying);
                } else {
                  runPasteWithEntry({ text: clipText, linewise: false, parts: null }, before, count, regName, replaying);
                }
              } else if (fallback) {
                runPasteWithEntry(fallback, before, count, regName, replaying);
              }
            }).catch(function () {
              if (!enabled || ed.getModel() !== targetModel) return;
              if (fallback) runPasteWithEntry(fallback, before, count, regName, replaying);
            });
            return;
          }
        } catch (_) { /* fall back to internal slot */ }
      }
      var entry = readRegister(regName);
      if (entry) runPasteWithEntry(entry, before, count, regName, replaying);
    }

    // ---- Enter Insert helpers (i, I, a, A, o, O) --------------------------

    function enterInsert(kind, count, replaying, repText) {
      if (isReadOnly()) return;
      var model = ed.getModel();
      if (!model) return;
      var sels = currentSelections();
      var text = replaying ? (repText || '') : '';
      var reserve = editBudget();

      if (kind === 'o' || kind === 'O') {
        var eol = model.getEOL();
        var lines = [];
        var seen = Object.create(null);
        for (var i = 0; i < sels.length; i++) {
          var ln = selCursorPos(sels[i]).lineNumber;
          if (!seen[ln]) { seen[ln] = true; lines.push(ln); }
        }
        lines.sort(function (a, b) { return a - b; });
        var edits = [];
        var targets = [];
        var repN = replaying ? Math.max(1, count || 1) : 1;
        for (var j = 0; j < lines.length; j++) {
          var l = lines[j];
          var indent = leadingIndent(model.getLineContent(l));
          if (!reserve((indent.length + utf8Bytes(text) + eol.length) * repN)) return;
          var chunkLines = [];
          for (var c = 0; c < repN; c++) chunkLines.push(indent + text);
          var block = chunkLines.join(eol);
          if (kind === 'o') {
            var mc = model.getLineMaxColumn(l);
            edits.push({ range: new monaco.Range(l, mc, l, mc), text: eol + block, sourceLine: l });
            targets.push(replaying ? 'lastChar' : 'end');
          } else {
            edits.push({ range: new monaco.Range(l, 1, l, 1), text: block + eol, sourceLine: l });
            targets.push(replaying ? Math.max(0, block.length - 1) : block.length);
          }
        }
        if (replaying) {
          applyAtomicEdits(edits, targets, true, true, { lineTargets: true });
          clampCurrentSelectionsNormal(model);
        } else {
          applyAtomicEdits(edits, targets, true, false, { lineTargets: true });
          beginInsertSession({ kind: 'insert', enterKind: kind, count: count });
        }
        return;
      }

      // i, I, a, A
      var newSels = sels.map(function (s) {
        var pos = clampNormalPos(model, selCursorPos(s));
        var lt = model.getLineContent(pos.lineNumber);
        var col = pos.column;
        if (kind === 'I') col = firstNonBlankCol(lt);
        else if (kind === 'a') col = lt.length > 0 ? nextCodePointCol(lt, pos.column) : 1;
        else if (kind === 'A') col = lt.length + 1;
        return new monaco.Selection(pos.lineNumber, col, pos.lineNumber, col);
      });

      if (replaying) {
        if (!reserve(utf8Bytes(text) * Math.max(1, count || 1) * newSels.length)) return;
        var repAll = text ? text.repeat(Math.max(1, count || 1)) : '';
        if (repAll) {
          var sorted = newSels.slice().sort(function (a, b) { return cmpPos(selCursorPos(a), selCursorPos(b)); });
          var iEdits = sorted.map(function (s) {
            var p = selCursorPos(s);
            return { range: new monaco.Range(p.lineNumber, p.column, p.lineNumber, p.column), text: repAll };
          });
          applyAtomicEdits(iEdits, iEdits.map(function () { return 'lastChar'; }), true, true);
        } else {
          setSelectionsVim(newSels.map(function (s) {
            var p = clampNormalPos(model, selCursorPos(s));
            return new monaco.Selection(p.lineNumber, p.column, p.lineNumber, p.column);
          }));
        }
        return;
      }

      ed.pushUndoStop();
      setSelectionsVim(newSels);
      beginInsertSession({ kind: 'insert', enterKind: kind, count: count });
    }

    // ---- Undo / Redo helper -----------------------------------------------

    function runHistoryStep(isRedo, count) {
      if (isReadOnly()) return;
      var m = ed.getModel();
      if (!m) return;
      desiredCols = [];
      internalSelection = true;
      try {
        for (var i = 0; i < count; i++) {
          if (isRedo) m.redo(); else m.undo();
        }
      } finally {
        internalSelection = false;
      }
      setSelectionsVim(currentSelections().map(function (s) {
        var p = clampNormalPos(m, selCursorPos(s));
        return new monaco.Selection(p.lineNumber, p.column, p.lineNumber, p.column);
      }));
    }

    // ---- Dot repeat (.) ---------------------------------------------------

    function replayDot(overrideCount) {
      if (isReadOnly() || !lastChange) return;
      var lc = lastChange;
      var count = overrideCount || lc.count || 1;
      var model = ed.getModel();
      if (!model) return;

      switch (lc.kind) {
        case 'opMotion':
          runOpWithMotion(lc.op, lc.motionSpec, count, lc.regName, true);
          break;
        case 'opLinewise':
          runOpLinewise(lc.op, count, lc.regName, true);
          break;
        case 'opTextObj':
          runOpTextObject(lc.op, lc.inner, lc.objKind, lc.regName, count, true);
          break;
        case 'visualOp': {
          var sels = currentSelections();
          var targets = [];
          for (var i = 0; i < sels.length; i++) {
            var pos = clampNormalPos(model, selCursorPos(sels[i]));
            if (lc.linewise) {
              var el = Math.min(model.getLineCount(), pos.lineNumber + (lc.spanLines || 1) - 1);
              targets.push({ range: new monaco.Range(pos.lineNumber, 1, el, model.getLineMaxColumn(el)), linewise: true });
            } else {
              var startOff = model.getOffsetAt(pos);
              var endPos = model.getPositionAt(Math.min(model.getValueLength(), startOff + (lc.spanLen || 1)));
              targets.push({ range: new monaco.Range(pos.lineNumber, pos.column, endPos.lineNumber, endPos.column), linewise: false });
            }
          }
          applyOperator(lc.op, targets, lc.regName, lc, true);
          break;
        }
        case 'delChars':
          runDeleteChars(lc.before, count, lc.regName, lc.enterInsert, true, lc.insertedText);
          break;
        case 'toggleCase':
          runToggleCaseChars(count, true);
          break;
        case 'replaceChar':
          runReplaceChar(lc.ch, count, true);
          break;
        case 'join':
          runJoinLines(count, true);
          break;
        case 'paste':
          runPaste(lc.before, count, lc.regName, true);
          break;
        case 'insert':
          enterInsert(lc.enterKind, count, true, lc.insertedText);
          break;
        case 'blockInsert': {
          var biBounds = syntheticBlockBoundsFromCursor(model, lc.blockRows, lc.blockCols, lc.endOfLine);
          runBlockInsert(lc.enterKind, count, true, lc.insertedText, biBounds);
          break;
        }
        case 'blockOp': {
          var boBounds = syntheticBlockBoundsFromCursor(model, lc.blockRows, lc.blockCols, lc.toEOL);
          runBlockOperator(lc.op, lc.toEOL, lc.regName, true, lc.insertedText, boBounds);
          break;
        }
        case 'visualReplaceChar':
          runVisualReplaceChar(lc.ch, true, lc);
          break;
      }
    }

    // ---- Search (/, ?, n, N, *, #) ----------------------------------------

    function ensureSearchDecos() {
      if (!searchDecos && typeof ed.createDecorationsCollection === 'function') {
        searchDecos = ed.createDecorationsCollection();
      }
      return searchDecos;
    }

    function clearSearchHighlights() {
      if (searchDecos) searchDecos.clear();
      searchHighlighted = false;
    }

    function compileSearchRegex(pattern, caseInsensitive) {
      if (!pattern) return null;
      var flags = caseInsensitive ? 'gim' : 'gm';
      try {
        return new RegExp(pattern, flags);
      } catch (_) {
        // Fall back to literal search if regex is incomplete/invalid during incsearch.
        var esc = pattern.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
        return new RegExp(esc, flags);
      }
    }

    function nextMatchOnText(text, re) {
      var m;
      while ((m = re.exec(text)) !== null) {
        var idx = m.index;
        var len = m[0].length;
        if (len === 0 && isMidSurrogate(text, idx)) {
          re.lastIndex = idx + 1;
          if (re.lastIndex > text.length) return null;
          continue;
        }
        var endOff;
        if (len > 0) {
          endOff = idx + len;
        } else {
          var step = isSurrogatePairAt(text, idx) ? 2 : 1;
          endOff = Math.min(text.length, idx + step);
          re.lastIndex = idx + step;
        }
        return { startOff: idx, endOff: Math.max(idx, endOff), zeroLen: len === 0 };
      }
      return null;
    }

    function collectMatches(text, re, startFrom, limit) {
      var matches = [];
      var capped = false;
      re.lastIndex = startFrom;
      var hit;
      while ((hit = nextMatchOnText(text, re)) !== null) {
        if (matches.length >= limit) { capped = true; break; }
        matches.push(hit);
        if (hit.zeroLen && re.lastIndex > text.length) break;
      }
      return { matches: matches, capped: capped };
    }

    // findMatchFrom finds the count-th match from baseOff in direction dir
    // independently of MAX_SEARCH_DECORATIONS.
    function findMatchFrom(text, re, baseOff, dir, count, preview) {
      if (dir > 0) {
        var startIdx = preview ? baseOff : baseOff + (isSurrogatePairAt(text, baseOff) ? 2 : 1);
        var wrapped = false;
        if (startIdx > text.length) { startIdx = 0; wrapped = true; }
        re.lastIndex = startIdx;
        var rem = count;
        var lastHit = null;
        while (rem > 0) {
          var h = nextMatchOnText(text, re);
          if (!h) {
            if (wrapped && !lastHit) return null;
            re.lastIndex = 0;
            wrapped = true;
            h = nextMatchOnText(text, re);
            if (!h) return null;
          }
          lastHit = h;
          rem--;
          if (h.zeroLen && re.lastIndex > text.length) {
            if (rem > 0) { re.lastIndex = 0; wrapped = true; }
          }
        }
        return lastHit;
      }
      // Backward search with bounded O(count) sliding window (capped to MAX_SEARCH_DECORATIONS).
      var keep = Math.min(count, MAX_SEARCH_DECORATIONS);
      var beforeRing = [];
      var tailRing = [];
      re.lastIndex = 0;
      var hit;
      while ((hit = nextMatchOnText(text, re)) !== null) {
        if (preview ? hit.startOff <= baseOff : hit.startOff < baseOff) {
          beforeRing.push(hit);
          if (beforeRing.length > keep) beforeRing.shift();
        }
        tailRing.push(hit);
        if (tailRing.length > keep) tailRing.shift();
        if (hit.zeroLen && re.lastIndex > text.length) break;
      }
      if (!tailRing.length) return null;
      if (beforeRing.length >= keep) return beforeRing[0];
      var fromTail = keep - beforeRing.length;
      if (fromTail <= tailRing.length) return tailRing[tailRing.length - fromTail];
      return tailRing[0];
    }

    function paintSearchMatches(model, matches, currentStartOff) {
      var coll = ensureSearchDecos();
      if (!coll) return;
      var decos = [];
      for (var i = 0; i < matches.length; i++) {
        var sp = model.getPositionAt(matches[i].startOff);
        var ep = model.getPositionAt(matches[i].endOff);
        decos.push({
          range: new monaco.Range(sp.lineNumber, sp.column, ep.lineNumber, ep.column),
          options: {
            description: 'bqui-vim-search',
            className: matches[i].startOff === currentStartOff ? 'bqui-vim-search-current' : 'bqui-vim-search',
            stickiness: monaco.editor.TrackedRangeStickiness.NeverGrowsWhenTypingAtEdges,
          },
        });
      }
      coll.set(decos);
      searchHighlighted = decos.length > 0;
    }

    function jumpSearch(pattern, dir, count, fromPos, preview) {
      var model = ed.getModel();
      if (!model || !pattern) {
        clearSearchHighlights();
        return null;
      }
      var re = compileSearchRegex(pattern, false);
      if (!re) return null;
      var text = model.getValue();
      var baseOff = model.getOffsetAt(fromPos || ed.getPosition() || makePos(1, 1));

      var scan = collectMatches(text, re, 0, MAX_SEARCH_DECORATIONS);
      if (!scan.matches.length) {
        clearSearchHighlights();
        return { matches: 0, idx: -1, capped: false };
      }

      var targetMatch;
      var idx = -1;
      var paintList = scan.matches;

      if (!scan.capped) {
        var matches = scan.matches;
        if (dir > 0) {
          for (var i = 0; i < matches.length; i++) {
            if (preview ? matches[i].startOff >= baseOff : matches[i].startOff > baseOff) { idx = i; break; }
          }
          if (idx < 0) idx = 0;
          if (!preview && count > 1) idx = (idx + count - 1) % matches.length;
        } else {
          for (var j = matches.length - 1; j >= 0; j--) {
            if (preview ? matches[j].startOff <= baseOff : matches[j].startOff < baseOff) { idx = j; break; }
          }
          if (idx < 0) idx = matches.length - 1;
          if (!preview && count > 1) idx = ((idx - (count - 1)) % matches.length + matches.length) % matches.length;
        }
        targetMatch = matches[idx];
      } else {
        targetMatch = findMatchFrom(text, re, baseOff, dir, preview ? 1 : count, preview);
        if (!targetMatch) {
          clearSearchHighlights();
          return { matches: 0, idx: -1, capped: false };
        }
        // Paint up to MAX_SEARCH_DECORATIONS matches starting near targetMatch.
        var winStart = Math.max(0, targetMatch.startOff - 4096);
        if (isMidSurrogate(text, winStart)) winStart--;
        paintList = collectMatches(text, re, winStart, MAX_SEARCH_DECORATIONS).matches;
        var hasTarget = paintList.some(function (m) { return m.startOff === targetMatch.startOff; });
        if (!hasTarget) {
          if (paintList.length >= MAX_SEARCH_DECORATIONS) paintList.pop();
          paintList.push(targetMatch);
        }
      }

      paintSearchMatches(model, paintList, targetMatch.startOff);
      desiredCols = [];
      var pos = clampNormalPos(model, model.getPositionAt(targetMatch.startOff));
      setSelectionsVim([new monaco.Selection(pos.lineNumber, pos.column, pos.lineNumber, pos.column)]);
      return { matches: scan.matches.length, idx: idx, capped: scan.capped };
    }

    function currentWordOrSelection() {
      var model = ed.getModel();
      if (!model) return '';
      if (curMode === 'V-BLOCK' && blockState) {
        var b = blockBounds(model, blockState);
        var blt = model.getLineContent(b.hLine);
        var bcp = countCodePoints(blt);
        if (bcp >= b.leftVis) {
          var bsc = colAtVisual(blt, b.leftVis);
          var bec = (b.endOfLine || bcp < b.rightVis) ? (blt.length + 1) : nextCodePointCol(blt, colAtVisual(blt, b.rightVis));
          if (bec > bsc) {
            var rawB = model.getValueInRange(new monaco.Range(b.hLine, bsc, b.hLine, bec)).trim();
            if (rawB) return rawB.length > 256 ? rawB.slice(0, 256) : rawB;
          }
        }
      }
      var sel = currentSelections()[0];
      if (isVisualMode() && sel && !sel.isEmpty() &&
          sel.startLineNumber === sel.endLineNumber) {
        var raw = model.getValueInRange(sel).trim();
        if (raw) return raw.length > 256 ? raw.slice(0, 256) : raw;
      }
      var pos = clampNormalPos(model, selCursorPos(sel));
      var r = wordObjectRange(monaco, model, pos, true, false, 1);
      if (!r) return '';
      var w = model.getValueInRange(r).trim();
      if (!w || !/[A-Za-z0-9_]/.test(w)) return '';
      return w.length > 256 ? w.slice(0, 256) : w;
    }

    function exitVisualToNormal() {
      if (!isVisualMode()) return;
      var model = ed.getModel();
      desiredCols = [];
      if (model) {
        if (curMode === 'V-BLOCK' && blockState) {
          var pB = clampNormalPos(model, blockState.head);
          setSelectionsVim([new monaco.Selection(pB.lineNumber, pB.column, pB.lineNumber, pB.column)]);
        } else {
          var vSels = currentSelections().map(function (s) {
            var p = curMode === 'V-LINE'
              ? makePos(selCursorPos(s).lineNumber, firstNonBlankCol(model.getLineContent(selCursorPos(s).lineNumber)))
              : visualCellsFromSelection(model, s).head;
            return new monaco.Selection(p.lineNumber, p.column, p.lineNumber, p.column);
          });
          setSelectionsVim(vSels);
        }
      }
      setMode('NORMAL');
    }

    function toggleLineComments(count) {
      if (isReadOnly()) return;
      var model = ed.getModel();
      if (!model) return;
      if (count > 1) {
        var maxL = model.getLineCount();
        var expanded = currentSelections().map(function (s) {
          var l1 = selCursorPos(s).lineNumber;
          var l2 = clamp(l1 + count - 1, 1, maxL);
          return selectionFromVisualLines(monaco, model, l1, l2);
        });
        setSelectionsVim(expanded);
        runEditorAction('editor.action.commentLine');
        setSelectionsVim(expanded.map(function (s) {
          var ln = s.startLineNumber;
          var col = firstNonBlankCol(model.getLineContent(ln));
          return new monaco.Selection(ln, col, ln, col);
        }));
        return;
      }
      runEditorAction('editor.action.commentLine');
      clampCurrentSelectionsNormal(model);
    }

    function armLeaderPTimer() {
      if (leaderPTimer) clearTimeout(leaderPTimer);
      leaderPTimer = setTimeout(function () {
        leaderPTimer = null;
        if (!enabled || pend.prefix !== '<leader>p') return;
        clearPending();
        emitMode();
        runPaste(false, 1, '+', false);
      }, 200);
    }

    function searchWordUnderCursor(dir, count) {
      var model = ed.getModel();
      if (!model) return;
      var pos = clampNormalPos(model, selCursorPos(currentSelections()[0]));
      var r = wordObjectRange(monaco, model, pos, true, false, 1);
      if (!r) return;
      var word = model.getValueInRange(r).trim();
      if (!word) return;
      var escWord = word.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
      var leftB = /\w/.test(word[0]) ? '\\b' : '';
      var rightB = /\w/.test(word[word.length - 1]) ? '\\b' : '';
      var pat = leftB + escWord + rightB;
      lastSearch = { pattern: pat, dir: dir };
      var res = jumpSearch(pat, dir, count, pos, false);
      if (res && res.matches > 0) {
        var label = res.capped ? '[>=' + res.matches + ']' : '[' + (res.idx + 1) + '/' + res.matches + ']';
        bar.showMessage('/' + word + ' ' + label);
      }
    }

    // ---- Ex commands (:w, :<line>, :noh, :[range]s/pat/rep/[gi]) ----------

    function parseExRange(raw, model) {
      var lineCount = model.getLineCount();
      var curLine = (ed.getPosition() && ed.getPosition().lineNumber) || 1;
      if (!raw) return { start: curLine, end: curLine };
      if (raw === '%') return { start: 1, end: lineCount };
      if (raw === "'<,'>") {
        if (lastVisualRange) {
          return {
            start: clamp(lastVisualRange.startLine, 1, lineCount),
            end: clamp(lastVisualRange.endLine, 1, lineCount),
          };
        }
        return { start: curLine, end: curLine };
      }
      function resolveAtom(a) {
        if (a === '.') return curLine;
        if (a === '$') return lineCount;
        var n = parseInt(a, 10);
        return isNaN(n) ? null : clamp(n, 1, lineCount);
      }
      var parts = raw.split(',');
      if (parts.length === 1) {
        var single = resolveAtom(parts[0]);
        return single ? { start: single, end: single } : null;
      }
      if (parts.length === 2) {
        var s = resolveAtom(parts[0]);
        var e = resolveAtom(parts[1]);
        if (!s || !e) return null;
        return s <= e ? { start: s, end: e } : { start: e, end: s };
      }
      return null;
    }

    function parseSubstituteArgs(body) {
      if (!body.length) return null;
      var delim = body[0];
      if (/[A-Za-z0-9\s\\"]/.test(delim)) return null;
      var delimIsMeta = /[.*+?^${}()|[\]\\]/.test(delim);
      var parts = [];
      var cur = '';
      for (var i = 1; i < body.length; i++) {
        var ch = body[i];
        if (ch === '\\' && i + 1 < body.length) {
          if (body[i + 1] === delim) {
            // In pattern (part 0), keep escaping for regex-metacharacter delimiters
            // (e.g. :s|a\|b|X|g matches literal 'a|b', not alternation).
            cur += (parts.length === 0 && delimIsMeta) ? ('\\' + delim) : delim;
            i++;
            continue;
          }
          cur += ch + body[i + 1];
          i++;
          continue;
        }
        if (ch === delim) {
          parts.push(cur);
          cur = '';
          if (parts.length === 2) {
            parts.push(body.slice(i + 1));
            break;
          }
        } else {
          cur += ch;
        }
      }
      if (parts.length === 1) parts.push(cur);
      if (parts.length < 2) return null;
      return { pat: parts[0], rep: parts[1], flags: parts[2] || '' };
    }

    function convertVimReplacement(rep) {
      // Convert Vim replacement tokens (&, \1..\9, \n, \t, \$) to JS replacement syntax.
      var out = '';
      for (var i = 0; i < rep.length; i++) {
        var ch = rep[i];
        if (ch === '\\' && i + 1 < rep.length) {
          var nx = rep[++i];
          if (nx >= '1' && nx <= '9') out += '$' + nx;
          else if (nx === '&') out += '&';
          else if (nx === 'n') out += '\n';
          else if (nx === 't') out += '\t';
          else if (nx === '\\') out += '\\';
          else if (nx === '$') out += '$$';
          else out += nx;
        } else if (ch === '&') {
          out += '$&';
        } else if (ch === '$') {
          out += '$$';
        } else {
          out += ch;
        }
      }
      return out;
    }

    function expandReplacement(jsRep, match) {
      return jsRep.replace(/\$([$&1-9])/g, function (_, tok) {
        if (tok === '$') return '$';
        if (tok === '&') return match[0];
        var grp = parseInt(tok, 10);
        return grp < match.length && match[grp] !== undefined ? match[grp] : '';
      });
    }

    function substituteLine(lineText, re, globalFlag, jsRep) {
      var out = '';
      var lastPos = 0;
      var hits = 0;
      re.lastIndex = 0;
      var m;
      while ((m = re.exec(lineText)) !== null) {
        var idx = m.index;
        var mLen = m[0].length;
        if (mLen === 0 && isMidSurrogate(lineText, idx)) {
          re.lastIndex = idx + 1;
          if (re.lastIndex > lineText.length) break;
          continue;
        }
        out += lineText.slice(lastPos, idx) + expandReplacement(jsRep, m);
        lastPos = idx + mLen;
        hits++;
        if (!globalFlag) break;
        if (mLen === 0) {
          re.lastIndex = idx + (isSurrogatePairAt(lineText, idx) ? 2 : 1);
          if (re.lastIndex > lineText.length) break;
        }
      }
      out += lineText.slice(lastPos);
      return { text: out, hits: hits };
    }

    function runExCommand(raw) {
      var cmd = raw.trim();
      if (!cmd) return;
      var model = ed.getModel();
      if (!model) return;

      if (cmd === 'w' || cmd === 'write') {
        app('vimSave', {});
        return;
      }
      if (cmd === 'noh' || cmd === 'nohl' || cmd === 'nohlsearch') {
        clearSearchHighlights();
        return;
      }
      if (/^\d+$/.test(cmd)) {
        var ln = clamp(parseInt(cmd, 10), 1, model.getLineCount());
        var col = firstNonBlankCol(model.getLineContent(ln));
        desiredCols = [];
        setSelectionsVim([new monaco.Selection(ln, col, ln, col)]);
        if (typeof ed.revealLineInCenter === 'function') ed.revealLineInCenter(ln);
        return;
      }

      // Match optional range + s<delim>...
      var sm = cmd.match(/^(%|'<,'>|(?:(?:\d+|\.|\$)(?:,(?:\d+|\.|\$))?))?(?:substitute|sub|s)([^A-Za-z0-9\s\\"].*)$/);
      if (sm) {
        if (isReadOnly()) { bar.showMessage('Buffer is read-only'); return; }
        var range = parseExRange(sm[1] || '', model);
        var sub = parseSubstituteArgs(sm[2]);
        if (!range || !sub) { bar.showMessage('Invalid substitute syntax'); return; }
        var pat = sub.pat || (lastSearch && lastSearch.pattern) || '';
        if (!pat) { bar.showMessage('No previous search pattern'); return; }
        var globalFlag = sub.flags.indexOf('g') >= 0;
        var ignoreCase = sub.flags.indexOf('i') >= 0 && sub.flags.indexOf('I') < 0;
        // Always compile with 'g' for exec loop; substituteLine breaks after 1 hit when !globalFlag.
        var reFlags = 'g' + (ignoreCase ? 'i' : '');
        var re;
        try { re = new RegExp(pat, reFlags); } catch (err) {
          bar.showMessage('Invalid regex: ' + (err && err.message ? err.message : pat));
          return;
        }
        var jsRep = convertVimReplacement(sub.rep);
        var edits = [];
        var matchedHits = 0;
        var matchedLines = 0;
        var addedLines = 0;
        var lastHitLine = range.start;
        for (var lineNo = range.start; lineNo <= range.end; lineNo++) {
          var lineText = model.getLineContent(lineNo);
          var subRes = substituteLine(lineText, re, globalFlag, jsRep);
          if (subRes.hits > 0) {
            matchedHits += subRes.hits;
            matchedLines++;
            if (subRes.text !== lineText) {
              edits.push({
                range: new monaco.Range(lineNo, 1, lineNo, model.getLineMaxColumn(lineNo)),
                text: subRes.text,
              });
              var nlMatches = subRes.text.match(/\n/g);
              if (nlMatches) addedLines += nlMatches.length;
            }
            lastHitLine = lineNo + addedLines;
          }
        }
        if (matchedHits === 0) {
          bar.showMessage('Pattern not found: ' + pat);
          return;
        }
        if (edits.length) {
          applyAtomicEdits(edits, edits.map(function () { return 'start'; }), true, true);
        }
        lastHitLine = clamp(lastHitLine, 1, model.getLineCount());
        var fc = firstNonBlankCol(model.getLineContent(lastHitLine));
        desiredCols = [];
        setSelectionsVim([new monaco.Selection(lastHitLine, fc, lastHitLine, fc)]);
        bar.showMessage(matchedHits + ' substitution' + (matchedHits === 1 ? '' : 's') + ' on ' + matchedLines + ' line' + (matchedLines === 1 ? '' : 's'));
        return;
      }

      bar.showMessage('Unknown command: :' + cmd);
    }

    // ---- Hop jump engine (<leader>h) --------------------------------------
    // Zero-cost when inactive (no listeners, no timers, no DOM nodes).
    // Scans only visible viewport lines via ed.getVisibleRanges(), ranks
    // targets by hop.nvim Manhattan distance (10*|dRow| + |dCol|), assigns
    // prefix-free labels (TrieBacktrackFilling), jumps immediately on sole
    // occurrence, dims unmatched lines with O(1) CSS class toggle, and draws
    // badges in one batched DocumentFragment overlay with zero text reflow.

    function runEditorAction(id) {
      var a = typeof ed.getAction === 'function' ? ed.getAction(id) : null;
      if (a && typeof a.run === 'function') a.run();
      else if (typeof ed.trigger === 'function') ed.trigger('vim', id, {});
    }

    function getHoverController() {
      return typeof ed.getContribution === 'function' ? ed.getContribution('editor.contrib.contentHover') : null;
    }

    function isHoverVisible() {
      var hc = getHoverController();
      return !!(hc && hc.isHoverVisible) || getContextKey('hoverVisible');
    }

    function hideHover() {
      if (hoverTimer) { clearTimeout(hoverTimer); hoverTimer = null; }
      lastHoverPos = null;
      hoverPendingG = false;
      var hc = getHoverController();
      if (hc && typeof hc.hideContentHover === 'function') {
        hc.hideContentHover();
      } else if (getContextKey('hoverVisible')) {
        ed.trigger('vim', 'editor.action.hideHover', {});
      }
    }

    function showOrFocusHover() {
      if (hoverTimer) { clearTimeout(hoverTimer); hoverTimer = null; }
      hoverPendingG = false;
      var pos = ed.getPosition();
      var samePos = !!(pos && lastHoverPos &&
        pos.lineNumber === lastHoverPos.lineNumber &&
        pos.column === lastHoverPos.column);
      var wasVisible = isHoverVisible();
      if (wasVisible && !samePos) hideHover();
      lastHoverPos = pos ? makePos(pos.lineNumber, pos.column) : null;
      var shouldFocus = samePos;
      // Defer past the current keydown so ContentHoverController._onKeyDown
      // cannot cancel the hover that K just opened (including after hover=false).
      hoverTimer = setTimeout(function () {
        hoverTimer = null;
        if (!enabled || curMode !== 'NORMAL') return;
        var hc = getHoverController();
        if (shouldFocus && hc && hc.isHoverVisible && typeof hc.focus === 'function') {
          hc.focus();
          return;
        }
        if (shouldFocus && typeof ed.trigger === 'function') {
          ed.trigger('vim', 'editor.action.showHover', { focus: 'autoFocusImmediately' });
          return;
        }
        runEditorAction('editor.action.showHover');
      }, 0);
    }

    function hoverScrollbar(hc) {
      var cw = hc && hc._contentWidget;
      var chw = cw && cw._contentHoverWidget;
      var hv = chw && chw._hover;
      return hv && hv.scrollbar ? hv.scrollbar : null;
    }

    function scrollHoverHalfPage(hc, dir) {
      var sb = hoverScrollbar(hc);
      if (sb && typeof sb.getScrollPosition === 'function' &&
          typeof sb.getScrollDimensions === 'function' &&
          typeof sb.setScrollPosition === 'function') {
        var pos = sb.getScrollPosition();
        var dims = sb.getScrollDimensions();
        var step = Math.max(20, Math.round(((dims && dims.height) || 200) / 2));
        sb.setScrollPosition({ scrollTop: ((pos && pos.scrollTop) || 0) + dir * step });
        return true;
      }
      if (dir > 0 && hc && typeof hc.pageDown === 'function') { hc.pageDown(); return true; }
      if (dir < 0 && hc && typeof hc.pageUp === 'function') { hc.pageUp(); return true; }
      return false;
    }

    function hoverBelongsToEditor(hoverEl, hc) {
      if (!hoverEl) return false;
      var curDom = typeof ed.getDomNode === 'function' ? ed.getDomNode() : null;
      if (curDom && typeof curDom.contains === 'function' && curDom.contains(hoverEl)) {
        return true;
      }
      var cw = hc && hc._contentWidget;
      if (cw && typeof cw.containsNode === 'function' && cw.containsNode(hoverEl)) {
        return true;
      }
      return false;
    }

    function normalizeCtrlKey(k, code, keyCode) {
      if (k === '[' || k === '\x1b' || code === 'BracketLeft' || keyCode === 219) return '[';
      if (typeof k === 'string' && k.length === 1) {
        if ((k >= 'a' && k <= 'z') || (k >= 'A' && k <= 'Z')) return k.toLowerCase();
        var cc = k.charCodeAt(0);
        if (cc >= 1 && cc <= 26) return String.fromCharCode(96 + cc);
      }
      if (typeof code === 'string' && /^Key[A-Z]$/.test(code)) return code.charAt(3).toLowerCase();
      if (typeof keyCode === 'number' && keyCode >= 65 && keyCode <= 90) return String.fromCharCode(keyCode + 32);
      return typeof k === 'string' ? k.toLowerCase() : '';
    }

    function onHoverContainerKeyDown(e) {
      if (!enabled) return;
      var active = typeof document !== 'undefined' ? document.activeElement : null;
      var hoverEl = active && typeof active.closest === 'function' ? active.closest('.monaco-hover') : null;
      if (!hoverEl) return;
      var hc = getHoverController();
      if (!hoverBelongsToEditor(hoverEl, hc)) return;

      var k = e.key || '';
      if (MODIFIER_KEYS[k]) return;
      var ctrl = !!e.ctrlKey;
      var meta = !!e.metaKey;
      var alt = !!e.altKey;
      var ck = ctrl ? normalizeCtrlKey(k, e.code, e.keyCode) : '';

      if (k === 'Escape' || e.keyCode === 27 || (!ctrl && !meta && !alt && k === 'q') ||
          (ctrl && !meta && !alt && (ck === '[' || ck === 'c'))) {
        hoverPendingG = false;
        e.preventDefault();
        e.stopPropagation();
        hideHover();
        ed.focus();
        return;
      }

      if (ctrl && !meta && !alt) {
        hoverPendingG = false;
        if (ck === 'd') {
          if (scrollHoverHalfPage(hc, 1)) { e.preventDefault(); e.stopPropagation(); }
        } else if (ck === 'u') {
          if (scrollHoverHalfPage(hc, -1)) { e.preventDefault(); e.stopPropagation(); }
        } else if (ck === 'f' && hc && typeof hc.pageDown === 'function') {
          e.preventDefault(); e.stopPropagation(); hc.pageDown();
        } else if (ck === 'b' && hc && typeof hc.pageUp === 'function') {
          e.preventDefault(); e.stopPropagation(); hc.pageUp();
        } else if ((ck === 'e' || ck === 'n') && hc && typeof hc.scrollDown === 'function') {
          e.preventDefault(); e.stopPropagation(); hc.scrollDown();
        } else if ((ck === 'y' || ck === 'p') && hc && typeof hc.scrollUp === 'function') {
          e.preventDefault(); e.stopPropagation(); hc.scrollUp();
        }
        return;
      }

      if (meta || alt) {
        hoverPendingG = false;
        return;
      }

      if (k === 'g') {
        e.preventDefault();
        e.stopPropagation();
        if (hoverPendingG) {
          hoverPendingG = false;
          if (hc && typeof hc.goToTop === 'function') hc.goToTop();
        } else {
          hoverPendingG = true;
        }
        return;
      }
      hoverPendingG = false;

      if (!hc) return;
      if ((k === 'j' || k === 'ArrowDown') && typeof hc.scrollDown === 'function') {
        e.preventDefault(); e.stopPropagation(); hc.scrollDown();
      } else if ((k === 'k' || k === 'ArrowUp') && typeof hc.scrollUp === 'function') {
        e.preventDefault(); e.stopPropagation(); hc.scrollUp();
      } else if ((k === 'h' || k === 'ArrowLeft') && typeof hc.scrollLeft === 'function') {
        e.preventDefault(); e.stopPropagation(); hc.scrollLeft();
      } else if ((k === 'l' || k === 'ArrowRight') && typeof hc.scrollRight === 'function') {
        e.preventDefault(); e.stopPropagation(); hc.scrollRight();
      } else if ((k === 'G' || k === 'End') && typeof hc.goToBottom === 'function') {
        e.preventDefault(); e.stopPropagation(); hc.goToBottom();
      } else if (k === 'Home' && typeof hc.goToTop === 'function') {
        e.preventDefault(); e.stopPropagation(); hc.goToTop();
      } else if (k === 'PageDown' && typeof hc.pageDown === 'function') {
        e.preventDefault(); e.stopPropagation(); hc.pageDown();
      } else if (k === 'PageUp' && typeof hc.pageUp === 'function') {
        e.preventDefault(); e.stopPropagation(); hc.pageUp();
      } else if (k === ' ' && typeof hc.pageDown === 'function') {
        e.preventDefault(); e.stopPropagation();
        if (e.shiftKey && typeof hc.pageUp === 'function') hc.pageUp();
        else hc.pageDown();
      } else if (k === '0') {
        var sb0 = hoverScrollbar(hc);
        if (sb0 && typeof sb0.setScrollPosition === 'function') {
          e.preventDefault(); e.stopPropagation(); sb0.setScrollPosition({ scrollLeft: 0 });
        }
      } else if (k === '$') {
        var sbEnd = hoverScrollbar(hc);
        if (sbEnd && typeof sbEnd.getScrollDimensions === 'function' && typeof sbEnd.setScrollPosition === 'function') {
          var dEnd = sbEnd.getScrollDimensions();
          e.preventDefault(); e.stopPropagation();
          sbEnd.setScrollPosition({ scrollLeft: (dEnd && dEnd.scrollWidth) || 0 });
        }
      }
    }

    function generateHopLabels(alphabet, n) {
      if (n <= 0) return [];
      var keys = [];
      var seen = Object.create(null);
      var raw = (typeof alphabet === 'string' && alphabet.length >= 4) ? alphabet.toLowerCase() : 'asdfghjkl';
      for (var i = 0; i < raw.length; i++) {
        var ch = raw[i];
        if (ch >= 'a' && ch <= 'z' && !seen[ch]) { seen[ch] = true; keys.push(ch); }
      }
      if (keys.length < 4) keys = 'asdfghjkl'.split('');
      var k = keys.length;
      var leaves = keys.slice();
      var expandPos = leaves.length - 1;
      while (leaves.length < n) {
        var prefix = leaves.splice(expandPos, 1)[0];
        for (var j = 0; j < k; j++) leaves.push(prefix + keys[j]);
        expandPos = expandPos > 0 ? expandPos - 1 : 0;
      }
      return leaves.slice(0, n);
    }

    function hopVisibleColumnBounds() {
      if (typeof ed.getLayoutInfo !== 'function' || typeof ed.getScrollLeft !== 'function') return null;
      var layout = ed.getLayoutInfo();
      if (!layout || !(layout.contentWidth > 0)) return null;
      var charW = 8;
      if (typeof ed.getOption === 'function' && monaco.editor && monaco.editor.EditorOption) {
        var fi = ed.getOption(monaco.editor.EditorOption.fontInfo);
        if (fi && fi.typicalHalfwidthCharacterWidth > 0) charW = fi.typicalHalfwidthCharacterWidth;
      }
      var scrollLeft = ed.getScrollLeft() || 0;
      var minCol = Math.max(1, Math.floor(scrollLeft / charW) - 4);
      var maxCol = Math.ceil((scrollLeft + layout.contentWidth) / charW) + 8;
      return { minCol: minCol, maxCol: maxCol };
    }

    function collectHopTargets(kind, ch) {
      var model = ed.getModel();
      if (!model) return [];
      var rawPos = ed.getPosition() || makePos(1, 1);
      if (curMode === 'V-BLOCK' && blockState) {
        rawPos = blockState.head;
      } else if (curMode === 'VISUAL') {
        var vs = currentSelections()[0];
        if (vs) rawPos = visualCellsFromSelection(model, vs).head;
      }
      var curPos = clampNormalPos(model, rawPos);
      var curLine = curPos.lineNumber;
      var curCol = curPos.column;
      var lineCount = model.getLineCount();

      var isLineOnly = kind === 'charAfterLine' || kind === 'charBeforeLine' ||
        kind === 'tillAfterLine' || kind === 'tillBeforeLine';
      var ranges;
      if (isLineOnly) {
        ranges = [{ startLineNumber: curLine, endLineNumber: curLine }];
      } else if (typeof ed.getVisibleRanges === 'function') {
        ranges = ed.getVisibleRanges();
        if (!ranges || !ranges.length) ranges = [{ startLineNumber: 1, endLineNumber: lineCount }];
      } else {
        ranges = [{ startLineNumber: 1, endLineNumber: lineCount }];
      }

      var colBounds = hopVisibleColumnBounds();
      var targets = [];
      var seenLines = Object.create(null);
      var needle = ch || '';
      var smartIgnoreCase = needle.length === 1 && needle === needle.toLowerCase() && needle !== needle.toUpperCase();
      var needleLow = smartIgnoreCase ? needle.toLowerCase() : needle;

      for (var ri = 0; ri < ranges.length; ri++) {
        var rStart = clamp(ranges[ri].startLineNumber, 1, lineCount);
        var rEnd = clamp(ranges[ri].endLineNumber, 1, lineCount);
        if (kind === 'wordsAfter') rStart = Math.max(rStart, curLine);
        else if (kind === 'wordsBefore') rEnd = Math.min(rEnd, curLine);

        for (var ln = rStart; ln <= rEnd; ln++) {
          if (seenLines[ln]) continue;
          seenLines[ln] = true;
          var line = model.getLineContent(ln);
          if (!line) continue;

          if (kind === 'lines') {
            if (ln === curLine) continue;
            var fnb = firstNonBlankCol(line);
            targets.push({ lineNumber: ln, column: fnb, displayCol: fnb });
            continue;
          }

          var startIdx = 0;
          var endIdx = Math.min(line.length, MAX_HOP_LINE_CHARS);
          if (colBounds) {
            startIdx = Math.max(0, colBounds.minCol - 1);
            endIdx = Math.min(line.length, startIdx + MAX_HOP_LINE_CHARS, colBounds.maxCol);
          }

          if (kind === 'words' || kind === 'wordsAfter' || kind === 'wordsBefore') {
            var slice = line.slice(startIdx, endIdx);
            var wordRe = /[A-Za-z0-9_]+/g;
            var wm;
            while ((wm = wordRe.exec(slice)) !== null) {
              var col = startIdx + wm.index + 1;
              if (ln === curLine && col === curCol) continue;
              if (kind === 'wordsAfter' && (ln < curLine || (ln === curLine && col <= curCol))) continue;
              if (kind === 'wordsBefore' && (ln > curLine || (ln === curLine && col >= curCol))) continue;
              targets.push({ lineNumber: ln, column: col, displayCol: col });
            }
          } else if (needle) {
            var scanStart = startIdx;
            var scanEnd = endIdx;
            if (kind === 'charAfterLine' || kind === 'tillAfterLine') {
              scanStart = Math.max(scanStart, curCol);
            } else if (kind === 'charBeforeLine' || kind === 'tillBeforeLine') {
              scanEnd = Math.min(scanEnd, curCol - 1);
            }
            var hay = line.slice(scanStart, scanEnd);
            var hayCmp = smartIgnoreCase ? hay.toLowerCase() : hay;
            var pos = 0;
            while (pos < hayCmp.length) {
              var hit = hayCmp.indexOf(needleLow, pos);
              if (hit < 0) break;
              var mCol = scanStart + hit + 1;
              var jumpCol = mCol;
              if (kind === 'tillAfterLine') jumpCol = Math.max(1, prevCodePointCol(line, mCol));
              else if (kind === 'tillBeforeLine') jumpCol = Math.min(maxNormalCol(model, ln), nextCodePointCol(line, mCol));
              if (!(ln === curLine && jumpCol === curCol)) {
                targets.push({ lineNumber: ln, column: jumpCol, displayCol: mCol });
              }
              pos = hit + 1;
            }
          }
        }
      }

      if (!targets.length) return [];

      for (var ti = 0; ti < targets.length; ti++) {
        var t = targets[ti];
        t.score = 10 * Math.abs(t.lineNumber - curLine) + Math.abs(t.displayCol - curCol);
      }
      targets.sort(function (a, b) {
        if (a.score !== b.score) return a.score - b.score;
        if (a.lineNumber !== b.lineNumber) return a.lineNumber - b.lineNumber;
        return a.displayCol - b.displayCol;
      });
      if (targets.length > MAX_HOP_TARGETS) targets = targets.slice(0, MAX_HOP_TARGETS);
      var labels = generateHopLabels(cfg.hintChars, targets.length);
      for (var li = 0; li < targets.length; li++) targets[li].label = labels[li];
      return targets;
    }

    function teardownHopOverlay() {
      if (hopLayer && hopLayer.parentNode) hopLayer.parentNode.removeChild(hopLayer);
      hopLayer = null;
      if (typeof ed.getDomNode === 'function') {
        var dom = ed.getDomNode();
        if (dom && dom.classList && typeof dom.classList.remove === 'function') dom.classList.remove('bqui-vim-hop-dim');
      }
    }

    function renderHopOverlay() {
      if (!hopState || hopState.phase !== 'label') return;
      if (typeof document === 'undefined' || typeof ed.getDomNode !== 'function' || typeof ed.getScrolledVisiblePosition !== 'function') return;
      var dom = ed.getDomNode();
      if (!dom) return;

      // Batch all geometry reads before mutating the DOM (zero layout thrashing).
      var typed = hopState.typed;
      var typedLen = typed.length;
      var items = [];
      for (var i = 0; i < hopState.targets.length; i++) {
        var t = hopState.targets[i];
        if (typedLen && t.label.indexOf(typed) !== 0) continue;
        var vp = ed.getScrolledVisiblePosition({ lineNumber: t.lineNumber, column: t.displayCol });
        if (!vp) continue;
        items.push({ left: vp.left, top: vp.top, rem: t.label.slice(typedLen) });
      }

      if (!hopLayer) {
        hopLayer = document.createElement('div');
        hopLayer.className = 'bqui-vim-hop-layer';
        dom.appendChild(hopLayer);
      }
      if (dom.classList && typeof dom.classList.add === 'function') dom.classList.add('bqui-vim-hop-dim');

      var frag = document.createDocumentFragment();
      for (var j = 0; j < items.length; j++) {
        var it = items[j];
        var el = document.createElement('span');
        el.className = 'bqui-vim-hop-badge';
        el.style.left = Math.max(0, Math.floor(it.left)) + 'px';
        el.style.top = Math.max(0, Math.floor(it.top)) + 'px';
        var s1 = document.createElement('span');
        s1.className = 'bqui-vim-hop-k1';
        s1.textContent = it.rem.charAt(0);
        el.appendChild(s1);
        if (it.rem.length > 1) {
          var s2 = document.createElement('span');
          s2.className = 'bqui-vim-hop-k2';
          s2.textContent = it.rem.slice(1);
          el.appendChild(s2);
        }
        frag.appendChild(el);
      }
      hopLayer.textContent = '';
      hopLayer.appendChild(frag);
    }

    function cancelHop(silent) {
      if (!hopState && !hopLayer) return false;
      hopState = null;
      teardownHopOverlay();
      if (!silent) emitMode();
      return true;
    }

    function applyHopTarget(target, op, reg, prevMode, kind) {
      var model = ed.getModel();
      if (!model || !target) return;
      var dest = clampNormalPos(model, makePos(target.lineNumber, target.column));
      desiredCols = [];

      if (op) {
        var cur = clampNormalPos(model, ed.getPosition() || makePos(1, 1));
        var linewise = kind === 'lines';
        var range;
        if (linewise) {
          var sl = Math.min(cur.lineNumber, dest.lineNumber);
          var el = Math.max(cur.lineNumber, dest.lineNumber);
          range = new monaco.Range(sl, 1, el, model.getLineMaxColumn(el));
        } else {
          var forward = cmpPos(dest, cur) >= 0;
          var inclusive = kind === 'charAfterLine' || kind === 'tillAfterLine' || kind === 'charAnywhere';
          if (forward) {
            var endCol = inclusive ? nextCodePointCol(model.getLineContent(dest.lineNumber), dest.column) : dest.column;
            range = new monaco.Range(cur.lineNumber, cur.column, dest.lineNumber, endCol);
          } else {
            range = new monaco.Range(dest.lineNumber, dest.column, cur.lineNumber, cur.column);
          }
        }
        applyOperator(op, [{ range: range, linewise: linewise }], reg, null, false);
        return;
      }

      if (prevMode === 'V-BLOCK' && blockState) {
        blockState.head = dest;
        blockState.headCol = visualColOf(model.getLineContent(dest.lineNumber), dest.column);
        blockState.endOfLine = false;
        syncBlockSelections(model);
        if (typeof ed.revealPositionInCenterIfOutsideViewport === 'function') {
          ed.revealPositionInCenterIfOutsideViewport(dest);
        }
        return;
      }

      if (prevMode === 'VISUAL' || prevMode === 'V-LINE') {
        var sels = currentSelections();
        var s0 = sels[0] || new monaco.Selection(dest.lineNumber, dest.column, dest.lineNumber, dest.column);
        var nextSel;
        if (prevMode === 'V-LINE') {
          nextSel = selectionFromVisualLines(monaco, model, selAnchorPos(s0).lineNumber, dest.lineNumber);
        } else {
          var cells = visualCellsFromSelection(model, s0);
          nextSel = selectionFromVisualCells(monaco, model, cells.anchor, dest);
        }
        setSelectionsVim([nextSel]);
        if (typeof ed.revealPositionInCenterIfOutsideViewport === 'function') {
          ed.revealPositionInCenterIfOutsideViewport(dest);
        }
        return;
      }

      setSelectionsVim([new monaco.Selection(dest.lineNumber, dest.column, dest.lineNumber, dest.column)]);
      if (typeof ed.revealPositionInCenterIfOutsideViewport === 'function') {
        ed.revealPositionInCenterIfOutsideViewport(dest);
      }
    }

    function beginHopTargets(kind, ch, op, reg, prevMode) {
      var targets = collectHopTargets(kind, ch);
      if (!targets.length) {
        cancelHop();
        return;
      }
      if (targets.length === 1) {
        cancelHop(true);
        applyHopTarget(targets[0], op, reg, prevMode, kind);
        emitMode();
        return;
      }
      hopState = { phase: 'label', kind: kind, targets: targets, typed: '', op: op, reg: reg, prevMode: prevMode };
      renderHopOverlay();
      emitMode();
    }

    function startHop(kind, op, reg) {
      var prevMode = curMode;
      var needsChar = kind === 'charAfterLine' || kind === 'charBeforeLine' ||
        kind === 'tillAfterLine' || kind === 'tillBeforeLine' || kind === 'charAnywhere';
      if (needsChar) {
        hopState = { phase: 'char', kind: kind, targets: null, typed: '', op: op, reg: reg, prevMode: prevMode };
        emitMode();
        return;
      }
      beginHopTargets(kind, '', op, reg, prevMode);
    }

    function handleHopKey(e, key, ctrl, ctrlKey) {
      consume(e);
      if (key === 'Escape' || e.keyCode === monaco.KeyCode.Escape ||
          (ctrl && (ctrlKey === '[' || ctrlKey === 'c'))) {
        cancelHop();
        return;
      }
      if (ctrl) {
        cancelHop();
        return;
      }
      if (hopState.phase === 'char') {
        if (!isSingleCodePoint(key)) {
          cancelHop();
          return;
        }
        var hsChar = hopState;
        hopState = null;
        beginHopTargets(hsChar.kind, key, hsChar.op, hsChar.reg, hsChar.prevMode);
        return;
      }
      if (key === 'Backspace' || e.keyCode === monaco.KeyCode.Backspace) {
        if (!hopState.typed) {
          cancelHop();
          return;
        }
        hopState.typed = hopState.typed.slice(0, -1);
        renderHopOverlay();
        emitMode();
        return;
      }
      if (!isSingleCodePoint(key)) {
        cancelHop();
        return;
      }
      var nextTyped = hopState.typed + key.toLowerCase();
      var exact = null;
      var matchCount = 0;
      for (var i = 0; i < hopState.targets.length; i++) {
        var t = hopState.targets[i];
        if (t.label === nextTyped) { exact = t; break; }
        if (t.label.indexOf(nextTyped) === 0) matchCount++;
      }
      if (exact) {
        var done = hopState;
        cancelHop(true);
        applyHopTarget(exact, done.op, done.reg, done.prevMode, done.kind);
        emitMode();
        return;
      }
      if (matchCount > 0) {
        hopState.typed = nextTyped;
        renderHopOverlay();
        emitMode();
        return;
      }
      cancelHop();
    }

    // ---- Two-Stage Escape -------------------------------------------------

    function getContextKey(name) {
      return !!(ed._contextKeyService && typeof ed._contextKeyService.getContextKeyValue === 'function' &&
        ed._contextKeyService.getContextKeyValue(name));
    }

    function handleEscape() {
      if (!enabled) return false;

      if (hopState) {
        cancelHop();
        return true;
      }

      // Stage 1: Dismiss active widgets first.
      // Priority: Vim bar -> Compose -> Suggest -> ParameterHints -> CodeActions -> Ghost -> Snippet -> Find.
      if (bar.isOpen()) {
        bar.cancel();
        return true;
      }
      if (state.compose && typeof state.compose.probe === 'function' && state.compose.probe().open) {
        if (typeof KeyboardEvent === 'function' && typeof state.compose.escape === 'function') {
          state.compose.escape();
        } else if (typeof state.compose.close === 'function') {
          state.compose.close();
        }
        return true;
      }
      if (getContextKey('suggestWidgetVisible')) {
        ed.trigger('vim', 'hideSuggestWidget', {});
        return true;
      }
      if (getContextKey('parameterHintsVisible')) {
        ed.trigger('vim', 'closeParameterHints', {});
        return true;
      }
      if (getContextKey('codeActionMenuVisible')) {
        ed.trigger('vim', 'hideCodeActionWidget', {});
        return true;
      }
      if (isHoverVisible()) {
        hideHover();
        ed.focus();
        return true;
      }
      if (getContextKey('inlineSuggestionVisible')) {
        if (state.ghost && typeof state.ghost.leaving === 'function') state.ghost.leaving();
        else ed.trigger('vim', 'editor.action.inlineSuggest.hide', {});
        return true;
      }
      if (getContextKey('inSnippetMode')) {
        ed.trigger('vim', 'leaveSnippet', {});
        return true;
      }
      if (getContextKey('findWidgetVisible')) {
        ed.trigger('vim', 'closeFindWidget', {});
        return true;
      }

      // Stage 2: Exit Insert / Visual / V-Line / V-Block / Replace / Pending to Normal.
      var model = ed.getModel();
      if (curMode === 'INSERT') {
        var wasFromBlock = !!(insertSession && insertSession.fromBlock);
        finalizeInsertSession();
        ed.pushUndoStop();
        desiredCols = [];
        if (model) {
          var sels = currentSelections().map(function (s) {
            var p = selCursorPos(s);
            var lt = model.getLineContent(p.lineNumber);
            var col = clamp(p.column > 1 ? prevCodePointCol(lt, p.column) : 1, 1, maxNormalCol(model, p.lineNumber));
            return new monaco.Selection(p.lineNumber, col, p.lineNumber, col);
          });
          if (wasFromBlock && sels.length > 1) {
            sels.sort(function (a, b) { return cmpPos(selCursorPos(a), selCursorPos(b)); });
            sels = [sels[0]];
          }
          setSelectionsVim(sels);
        }
        setMode('NORMAL');
        return true;
      }
      if (isVisualMode()) {
        exitVisualToNormal();
        return true;
      }
      if (curMode === 'REPLACE' || hasPending()) {
        setMode('NORMAL');
        return true;
      }

      // Stage 3: Already in clean Normal mode -> collapse multi-cursors and/or clear search highlights.
      var handled = false;
      var curSels = currentSelections();
      if (curSels.length > 1) {
        desiredCols = [];
        setSelectionsVim([curSels[0]]);
        handled = true;
      }
      if (searchHighlighted) {
        clearSearchHighlights();
        handled = true;
      }
      return handled;
    }

    // ---- Key dispatch -----------------------------------------------------

    function consume(e) {
      if (e && typeof e.preventDefault === 'function') e.preventDefault();
      if (e && typeof e.stopPropagation === 'function') e.stopPropagation();
    }

    function onKeyDown(e) {
      if (!enabled) return;
      var be = e.browserEvent || {};
      // IME composition passthrough.
      if (be.isComposing || e.keyCode === 229) return;
      // Never intercept Meta (Cmd) or Alt (Option) shortcuts (Cmd+D, Shift+Cmd+L, Cmd+Z, Option+Arrows, etc.).
      if (e.metaKey || be.metaKey || e.altKey || be.altKey) return;

      var ctrl = !!(e.ctrlKey || be.ctrlKey);
      var key = typeof be.key === 'string' && be.key ? be.key : '';
      if (!key) {
        if (e.keyCode === monaco.KeyCode.Escape) key = 'Escape';
        else if (e.keyCode === monaco.KeyCode.Backspace) key = 'Backspace';
        else if (e.keyCode === monaco.KeyCode.Enter) key = 'Enter';
        else if (e.keyCode === monaco.KeyCode.Tab) key = 'Tab';
      }
      if (MODIFIER_KEYS[key]) return;
      var ctrlKey = ctrl ? normalizeCtrlKey(key, be.code, be.keyCode) : '';
      if (!key && !ctrlKey) return;

      // Active Hop session consumes keys directly until match or cancel.
      if (hopState) {
        handleHopKey(e, key, ctrl, ctrlKey);
        return;
      }

      // Escape, Ctrl+[, or Ctrl+C
      if (key === 'Escape' || e.keyCode === monaco.KeyCode.Escape ||
          (ctrl && (ctrlKey === '[' || ctrlKey === 'c'))) {
        if (handleEscape() || (ctrl && curMode !== 'INSERT')) consume(e);
        return;
      }

      // In Insert mode, let Monaco handle all typing & shortcuts.
      if (curMode === 'INSERT') return;

      // Replace-char mode: single printable code point replaces under each cursor.
      if (curMode === 'REPLACE') {
        consume(e);
        if (!ctrl && isSingleCodePoint(key)) {
          var rc = effectiveCount(1);
          clearPending();
          runReplaceChar(key, rc, false);
        } else {
          setMode('NORMAL');
        }
        return;
      }

      // Window handoff Ctrl+W prefix resolution (only reachable when cfg.navigation === true).
      if (pend.prefix === '^W') {
        consume(e);
        var dir = key === 'W' ? 'W' : key.toLowerCase();
        clearPending();
        emitMode();
        if (cfg.navigation && (dir === 'h' || dir === 'j' || dir === 'k' || dir === 'l' || dir === 'w' || dir === 'W' || dir === 'p')) {
          app('vimNav', { action: 'pane', dir: dir });
        }
        return;
      }

      // Ctrl chords in Normal / Visual.
      if (ctrl) {
        var lk = ctrlKey;
        if (cfg.navigation) {
          if (lk === 'w') {
            consume(e);
            clearPending();
            pend.prefix = '^W';
            pend.len = 1;
            emitMode();
            return;
          }
          if (lk === 'h' || lk === 'j' || lk === 'k' || lk === 'l') {
            consume(e);
            clearPending();
            emitMode();
            app('vimNav', { action: 'pane', dir: lk });
            return;
          }
        }
        if (lk === 'd') {
          consume(e);
          var cd = effectiveCount(1);
          clearPending();
          emitMode();
          scrollLines(Math.max(1, Math.floor(visibleLineCount() / 2)), cd);
          return;
        }
        if (lk === 'u') {
          consume(e);
          var cu = effectiveCount(1);
          clearPending();
          emitMode();
          scrollLines(-Math.max(1, Math.floor(visibleLineCount() / 2)), cu);
          return;
        }
        if (lk === 'f') {
          consume(e);
          var cf = effectiveCount(1);
          clearPending();
          emitMode();
          scrollLines(Math.max(1, visibleLineCount() - 2), cf);
          return;
        }
        if (lk === 'b') {
          consume(e);
          var cb = effectiveCount(1);
          clearPending();
          emitMode();
          scrollLines(-Math.max(1, visibleLineCount() - 2), cb);
          return;
        }
        if (lk === 'r' && curMode === 'NORMAL') {
          consume(e);
          var cr = effectiveCount(1);
          clearPending();
          emitMode();
          runHistoryStep(true, cr);
          return;
        }
        if (lk === 'v' && !pend.op) {
          consume(e);
          var cvCount = effectiveCount(1);
          var cvHas = hasExplicitCount();
          enterVisualBlock(cvCount, cvHas);
          return;
        }
        // Whitelist app/editor shortcuts: Ctrl+;, Ctrl+\, Ctrl+Space, and F-keys.
        if (key === ';' || key === '\\' || key === ' ' || /^F\d{1,2}$/.test(key)) {
          return;
        }
        // Consume unhandled Ctrl+<letter> chords in Normal/Visual so macOS Emacs
        // bindings (Ctrl+O, Ctrl+T, Ctrl+H, Ctrl+K, ...) cannot mutate the SQL buffer.
        if (/^[a-z]$/.test(lk)) {
          consume(e);
          clearPending();
          emitMode();
        }
        return;
      }

      // Non-printable navigation / edit keys in Normal / Visual.
      if (key === 'Tab' || e.keyCode === monaco.KeyCode.Tab) {
        consume(e);
        return;
      }
      if (key === 'Delete') {
        consume(e);
        var delCount = effectiveCount(1);
        var delReg = pend.reg;
        var hadOp = !!pend.op;
        clearPending();
        emitMode();
        if (hadOp) return;
        if (curMode === 'V-BLOCK') runBlockOperator('d', false, delReg, false, '');
        else if (isVisualMode()) runVisualOperator('d', delReg);
        else runDeleteChars(false, delCount, delReg, false, false, '');
        return;
      }
      if (key === 'ArrowLeft' || key === 'ArrowRight' || key === 'ArrowUp' || key === 'ArrowDown') {
        consume(e);
        var mapArr = { ArrowLeft: 'h', ArrowRight: 'l', ArrowUp: 'k', ArrowDown: 'j' };
        var ac = effectiveCount(1);
        clearPending();
        emitMode();
        applyMotion({ kind: mapArr[key] }, ac);
        return;
      }
      if (key === 'Backspace') {
        consume(e);
        var bc = effectiveCount(1);
        clearPending();
        emitMode();
        applyMotion({ kind: 'h' }, bc);
        return;
      }
      if (key === 'Enter') {
        consume(e);
        var ec = effectiveCount(1);
        clearPending();
        emitMode();
        applyMotion({ kind: 'j' }, ec);
        applyMotion({ kind: '^' }, 1);
        return;
      }
      // Pass through other non-single-code-point keys (F1..F12, Home/End, PageUp/Down).
      if (!isSingleCodePoint(key)) return;

      // Consume every printable character in Normal / Visual / V-Line!
      consume(e);

      // ---- Resolve pending prefixes ----

      if (pend.prefix === '<leader>') {
        var lOp = pend.op;
        var lCount = effectiveCount(1);
        var lHasCount = hasExplicitCount();
        if (key === 'h') {
          pend.prefix = '<leader>h';
          if (!bumpPending()) return;
          emitMode();
          return;
        }
        if (lOp) {
          clearPending();
          emitMode();
          return;
        }
        if (key === 'y') {
          if (isVisualMode()) {
            clearPending();
            emitMode();
            if (curMode === 'V-BLOCK') runBlockOperator('y', false, '+', false, '');
            else runVisualOperator('y', '+');
            return;
          }
          pend.reg = '+';
          pend.op = 'y';
          pend.prefix = '';
          if (!bumpPending()) return;
          emitMode();
          return;
        }
        if (key === 'Y') {
          clearPending();
          emitMode();
          if (isVisualMode()) {
            var mLY = ed.getModel();
            if (mLY) {
              if (curMode === 'V-BLOCK' && blockState) {
                var yb = blockBounds(mLY, blockState);
                setSelectionsVim([selectionFromVisualLines(monaco, mLY, yb.topLine, yb.botLine)]);
              } else {
                setSelectionsVim(currentSelections().map(function (s) {
                  return selectionFromVisualLines(monaco, mLY, s.startLineNumber, s.endLineNumber);
                }));
              }
              blockState = null;
              clearBlockHighlight();
              curMode = 'V-LINE';
            }
            runVisualOperator('y', '+');
            return;
          }
          runOpLinewise('y', lCount, '+', false);
          return;
        }
        if (key === 'D') {
          if (isVisualMode()) {
            clearPending();
            emitMode();
            if (curMode === 'V-BLOCK') runBlockOperator('d', false, '_', false, '');
            else runVisualOperator('d', '_');
            return;
          }
          pend.reg = '_';
          pend.op = 'd';
          pend.prefix = '';
          if (!bumpPending()) return;
          emitMode();
          return;
        }
        if (key === 'P') {
          clearPending();
          emitMode();
          runPaste(true, lCount, '+', false);
          return;
        }
        if (key === 'p') {
          if (!cfg.navigation || isVisualMode() || lHasCount) {
            clearPending();
            emitMode();
            runPaste(false, lCount, '+', false);
            return;
          }
          pend.prefix = '<leader>p';
          if (!bumpPending()) return;
          armLeaderPTimer();
          emitMode();
          return;
        }
        if (key === 's' || key === 'c' || key === 'l') {
          pend.prefix = '<leader>' + key;
          if (!bumpPending()) return;
          emitMode();
          return;
        }
        clearPending();
        if (key === '?') {
          emitMode();
          app('vimNav', { action: 'whichkey' });
          return;
        }
        if (key === cfg.leader) {
          if (isVisualMode()) exitVisualToNormal();
          else emitMode();
          app('vimNav', { action: 'leader', leader: 'search.all' });
          return;
        }
        emitMode();
        if (key === 'f' && cfg.navigation && curMode === 'NORMAL') {
          app('vimNav', { action: 'hints' });
          return;
        }
        return;
      }

      if (pend.prefix === '<leader>p') {
        clearPending();
        emitMode();
        if (key === 'v' || key === 'o') {
          app('vimNav', { action: 'leader', leader: 'pane.queries' });
          return;
        }
        if (key === 'e') {
          app('vimNav', { action: 'leader', leader: 'pane.explorer' });
          return;
        }
        runPaste(false, 1, '+', false);
        return;
      }

      if (pend.prefix === '<leader>s') {
        var sMap = {
          k: 'search.keymaps',
          f: 'search.files',
          g: 'search.grep',
          w: 'search.word',
          '.': 'search.recent',
          r: 'search.resume',
          d: 'view.diagnostics',
          h: 'view.help',
        };
        var sCmd = sMap[key];
        var sWord = key === 'w' ? currentWordOrSelection() : '';
        clearPending();
        if (!sCmd) {
          emitMode();
          return;
        }
        if (isVisualMode()) exitVisualToNormal();
        else emitMode();
        var sPayload = { action: 'leader', leader: sCmd };
        if (sWord) sPayload.word = sWord;
        app('vimNav', sPayload);
        return;
      }

      if (pend.prefix === '<leader>c') {
        clearPending();
        if (key === 'f') {
          if (isVisualMode()) exitVisualToNormal();
          else emitMode();
          app('vimNav', { action: 'leader', leader: 'code.format' });
          return;
        }
        emitMode();
        return;
      }

      if (pend.prefix === '<leader>l') {
        clearPending();
        if (key === 't' || key === 'T') {
          if (isVisualMode()) exitVisualToNormal();
          else emitMode();
          app('vimNav', { action: 'leader', leader: 'view.diagnostics' });
          return;
        }
        emitMode();
        if (key === 'd' && curMode === 'NORMAL') {
          showOrFocusHover();
        }
        return;
      }

      if (pend.prefix === '<leader>h') {
        var hOp = pend.op;
        var hReg = pend.reg;
        clearPending();
        emitMode();
        var hopMap = {
          h: 'words',
          w: 'words',
          j: 'wordsAfter',
          k: 'wordsBefore',
          l: 'lines',
          f: 'charAfterLine',
          F: 'charBeforeLine',
          t: 'tillAfterLine',
          T: 'tillBeforeLine',
          a: 'charAnywhere',
        };
        var hopKind = hopMap[key];
        if (hopKind) startHop(hopKind, hOp, hReg);
        return;
      }

      if (pend.prefix === 'vr') {
        clearPending();
        emitMode();
        if (isSingleCodePoint(key)) runVisualReplaceChar(key, false, null);
        else exitVisualToNormal();
        return;
      }

      if (pend.prefix === '"') {
        if ((key >= 'a' && key <= 'z') || (key >= 'A' && key <= 'Z') || (key >= '0' && key <= '9') ||
            key === '"' || key === '+' || key === '*' || key === '_') {
          pend.reg = key;
          pend.prefix = '';
          if (!bumpPending()) return;
          emitMode();
        } else {
          clearPending();
          emitMode();
        }
        return;
      }

      if (pend.prefix === 'f' || pend.prefix === 'F' || pend.prefix === 't' || pend.prefix === 'T') {
        var fKind = pend.prefix;
        var fOp = pend.op;
        var fReg = pend.reg;
        var fCount = effectiveCount(1);
        clearPending();
        emitMode();
        lastFind = { kind: fKind, ch: key };
        if (fOp) runOpWithMotion(fOp, { kind: fKind, ch: key }, fCount, fReg, false);
        else applyMotion({ kind: fKind, ch: key }, fCount);
        return;
      }

      if (pend.prefix === 'i' || pend.prefix === 'a') {
        var inner = pend.prefix === 'i';
        var oOp = pend.op;
        var oReg = pend.reg;
        var oCount = effectiveCount(1);
        clearPending();
        emitMode();
        if (oOp) runOpTextObject(oOp, inner, key, oReg, oCount, false);
        else if (curMode === 'VISUAL' || curMode === 'V-LINE') selectTextObjectVisual(inner, key, oCount);
        return;
      }

      if (pend.prefix === 'g') {
        if (key === 'd' && !pend.op && curMode === 'NORMAL') {
          clearPending();
          emitMode();
          runEditorAction('editor.action.revealDefinition');
          return;
        }
        if (key === 'O' && !pend.op && curMode === 'NORMAL') {
          clearPending();
          emitMode();
          runEditorAction('editor.action.quickOutline');
          return;
        }
        if ((key === 't' || key === 'T') && !pend.op && cfg.navigation && curMode === 'NORMAL') {
          var tabCnt = hasExplicitCount() ? effectiveCount(1) : 0;
          clearPending();
          emitMode();
          app('vimNav', { action: 'tab', dir: key === 't' ? 'next' : 'prev', count: tabCnt });
          return;
        }
        if (key === 'r' && !pend.op) {
          pend.prefix = 'gr';
          if (!bumpPending()) return;
          emitMode();
          return;
        }
        if (key === 'c' && !pend.op) {
          if (isVisualMode()) {
            clearPending();
            if (!isReadOnly()) {
              var mGC = ed.getModel();
              if (curMode === 'V-BLOCK' && blockState && mGC) {
                var gb = blockBounds(mGC, blockState);
                setSelectionsVim([selectionFromVisualLines(monaco, mGC, gb.topLine, gb.botLine)]);
                runEditorAction('editor.action.commentLine');
                setSingleNormalCursor(mGC, gb.topLine, firstNonBlankCol(mGC.getLineContent(gb.topLine)));
                setMode('NORMAL');
                return;
              }
              runEditorAction('editor.action.commentLine');
            }
            exitVisualToNormal();
            return;
          }
          pend.prefix = 'gc';
          if (!bumpPending()) return;
          emitMode();
          return;
        }
        if (key === 'g') {
          var ggOp = pend.op;
          var ggReg = pend.reg;
          var ggHas = hasExplicitCount();
          var ggCount = effectiveCount(1);
          clearPending();
          emitMode();
          var ggSpec = { kind: 'gg', hasCount: ggHas };
          if (ggOp) runOpWithMotion(ggOp, ggSpec, ggCount, ggReg, false);
          else applyMotion(ggSpec, ggCount);
          return;
        }
        if ((key === 'U' || key === 'u' || key === '~') && !pend.op) {
          var gOp = 'g' + key;
          if (isVisualMode()) {
            var vReg = pend.reg;
            clearPending();
            emitMode();
            if (curMode === 'V-BLOCK') runBlockOperator(gOp, false, vReg, false, '');
            else runVisualOperator(gOp, vReg);
            return;
          }
          pend.op = gOp;
          pend.prefix = '';
          if (!bumpPending()) return;
          emitMode();
          return;
        }
        clearPending();
        emitMode();
        return;
      }

      if (pend.prefix === 'gr') {
        clearPending();
        emitMode();
        if (key === 'a') {
          runEditorAction('editor.action.quickFix');
        } else if (curMode === 'NORMAL') {
          if (key === 'n') runEditorAction('editor.action.rename');
          else if (key === 'r') runEditorAction('editor.action.goToReferences');
          else if (key === 'd') runEditorAction('editor.action.revealDefinition');
        }
        return;
      }

      if (pend.prefix === 'gc') {
        var gcCount = effectiveCount(1);
        clearPending();
        emitMode();
        if (key === 'c' && curMode === 'NORMAL') {
          toggleLineComments(gcCount);
        }
        return;
      }

      if (pend.prefix === 'z') {
        clearPending();
        emitMode();
        if (key === 'z' || key === 't' || key === 'b') scrollViewportAlign(key);
        return;
      }

      // ---- Numeric counts ----
      if (key >= '1' && key <= '9') {
        if (!bumpPending()) return;
        if (pend.op) {
          pend.count2 = String(Math.min(MAX_COUNT, parseInt((pend.count2 || '') + key, 10)));
        } else {
          pend.count1 = String(Math.min(MAX_COUNT, parseInt((pend.count1 || '') + key, 10)));
        }
        emitMode();
        return;
      }
      if (key === '0' && (pend.op ? pend.count2 : pend.count1)) {
        if (!bumpPending()) return;
        if (pend.op) pend.count2 = String(Math.min(MAX_COUNT, parseInt(pend.count2 + '0', 10)));
        else pend.count1 = String(Math.min(MAX_COUNT, parseInt(pend.count1 + '0', 10)));
        emitMode();
        return;
      }

      // Register prefix "
      if (key === '"' && !pend.op) {
        pend.prefix = '"';
        if (!bumpPending()) return;
        emitMode();
        return;
      }

      // Text-object prefix (in operator-pending or Visual mode).
      if ((key === 'i' || key === 'a') && (pend.op || curMode === 'VISUAL' || curMode === 'V-LINE')) {
        pend.prefix = key;
        if (!bumpPending()) return;
        emitMode();
        return;
      }

      // Prefixes: g, z, f, F, t, T
      if (key === 'g' || key === 'f' || key === 'F' || key === 't' || key === 'T') {
        pend.prefix = key;
        if (!bumpPending()) return;
        emitMode();
        return;
      }
      if (key === 'z' && !pend.op) {
        pend.prefix = 'z';
        if (!bumpPending()) return;
        emitMode();
        return;
      }

      // Leader key (default <Space>) for system clipboard (<leader>y/Y/p/P),
      // Hop motions (<leader>h...), and GUI hints (<leader>f).
      if (key === cfg.leader) {
        pend.prefix = '<leader>';
        if (!bumpPending()) return;
        emitMode();
        return;
      }

      // ---- Doubled operators (dd, cc, yy, >>, <<, gUU, guu, g~~) ----
      if (pend.op && (
        key === pend.op ||
        (pend.op === 'gU' && key === 'U') ||
        (pend.op === 'gu' && key === 'u') ||
        (pend.op === 'g~' && key === '~')
      )) {
        var dlOp = pend.op;
        var dlCount = effectiveCount(1);
        var dlReg = pend.reg;
        clearPending();
        emitMode();
        runOpLinewise(dlOp, dlCount, dlReg, false);
        return;
      }

      // ---- Motions ----
      if (key === 'h' || key === 'j' || key === 'k' || key === 'l' ||
          key === 'w' || key === 'b' || key === 'e' || key === 'W' || key === 'B' || key === 'E' ||
          key === '0' || key === '^' || key === '_' || key === '$' || key === 'G' ||
          key === '%' || key === '{' || key === '}') {
        var mOp = pend.op;
        var mReg = pend.reg;
        var mHas = hasExplicitCount();
        var mCount = effectiveCount(1);
        clearPending();
        emitMode();
        var mSpec = { kind: key, hasCount: mHas };
        if (mOp) runOpWithMotion(mOp, mSpec, mCount, mReg, false);
        else applyMotion(mSpec, mCount);
        return;
      }

      // Repeat char find: ; and ,
      if (key === ';' || key === ',') {
        var rOp = pend.op;
        var rReg = pend.reg;
        var rCount = effectiveCount(1);
        clearPending();
        emitMode();
        if (!lastFind) return;
        var flip = { f: 'F', F: 'f', t: 'T', T: 't' };
        var rKind = key === ';' ? lastFind.kind : flip[lastFind.kind];
        var rSpec = { kind: rKind, ch: lastFind.ch, isRepeat: true };
        if (rOp) runOpWithMotion(rOp, rSpec, rCount, rReg, false);
        else applyMotion(rSpec, rCount);
        return;
      }

      // If an operator was pending and key wasn't a valid motion/object, cancel pending.
      if (pend.op) {
        clearPending();
        emitMode();
        return;
      }

      // ---- Visual mode commands ----
      if (isVisualMode()) {
        var vReg2 = pend.reg;
        var vCount = effectiveCount(1);
        if (key === 'r') {
          if (!isReadOnly()) {
            clearPending();
            pend.prefix = 'vr';
            pend.len = 1;
            emitMode();
          }
          return;
        }
        clearPending();
        emitMode();
        if (key === 'v') {
          if (curMode === 'VISUAL') { handleEscape(); return; }
          var mToV = ed.getModel();
          if (curMode === 'V-BLOCK' && blockState && mToV) {
            var aPosV = blockState.anchor, hPosV = blockState.head;
            blockState = null;
            clearBlockHighlight();
            setSelectionsVim([selectionFromVisualCells(monaco, mToV, aPosV, hPosV)]);
          } else if (curMode === 'V-BLOCK') {
            blockState = null;
            clearBlockHighlight();
          }
          curMode = 'VISUAL';
          emitMode();
          return;
        }
        if (key === 'V') {
          if (curMode === 'V-LINE') { handleEscape(); return; }
          var m = ed.getModel();
          if (m) {
            if (curMode === 'V-BLOCK' && blockState) {
              var aLnB = blockState.anchor.lineNumber, hLnB = blockState.head.lineNumber;
              blockState = null;
              clearBlockHighlight();
              setSelectionsVim([selectionFromVisualLines(monaco, m, aLnB, hLnB)]);
            } else {
              setSelectionsVim(currentSelections().map(function (s) {
                return selectionFromVisualLines(monaco, m, selAnchorPos(s).lineNumber, selCursorPos(s).lineNumber);
              }));
            }
          }
          curMode = 'V-LINE';
          emitMode();
          return;
        }
        if (key === 'o' || key === 'O') {
          var ms = ed.getModel();
          if (ms) {
            if (curMode === 'V-BLOCK' && blockState) {
              if (key === 'O') {
                if (!blockState.endOfLine) {
                  var tmpC = blockState.anchorCol;
                  blockState.anchorCol = blockState.headCol;
                  blockState.headCol = tmpC;
                  blockState.anchor = clampNormalPos(ms, makePos(blockState.anchor.lineNumber, colAtVisual(ms.getLineContent(blockState.anchor.lineNumber), blockState.anchorCol)));
                  blockState.head = clampNormalPos(ms, makePos(blockState.head.lineNumber, colAtVisual(ms.getLineContent(blockState.head.lineNumber), blockState.headCol)));
                  syncBlockSelections(ms);
                }
              } else {
                var tmpPos = blockState.anchor;
                var tmpCol = blockState.anchorCol;
                var hColSwap = blockState.endOfLine
                  ? visualColOf(ms.getLineContent(blockState.head.lineNumber), blockState.head.column)
                  : blockState.headCol;
                blockState.anchor = blockState.head;
                blockState.anchorCol = hColSwap;
                blockState.head = tmpPos;
                blockState.headCol = tmpCol;
                blockState.endOfLine = false;
                syncBlockSelections(ms);
              }
              return;
            }
            setSelectionsVim(currentSelections().map(function (s) {
              if (curMode === 'V-LINE') {
                return selectionFromVisualLines(monaco, ms, selCursorPos(s).lineNumber, selAnchorPos(s).lineNumber);
              }
              var c = visualCellsFromSelection(ms, s);
              return selectionFromVisualCells(monaco, ms, c.head, c.anchor);
            }));
          }
          return;
        }
        if (key === 'I' || key === 'A') {
          if (curMode === 'V-BLOCK') {
            runBlockInsert(key, vCount, false, '');
            return;
          }
          if (!isReadOnly()) {
            var mIA = ed.getModel();
            if (mIA) {
              var iaSels = currentSelections().map(function (s) {
                if (curMode === 'V-LINE') {
                  var l = key === 'I' ? s.startLineNumber : s.endLineNumber;
                  var colIA = key === 'I' ? firstNonBlankCol(mIA.getLineContent(l)) : mIA.getLineMaxColumn(l);
                  return new monaco.Selection(l, colIA, l, colIA);
                }
                if (key === 'I') {
                  return new monaco.Selection(s.startLineNumber, s.startColumn, s.startLineNumber, s.startColumn);
                }
                return new monaco.Selection(s.endLineNumber, s.endColumn, s.endLineNumber, s.endColumn);
              });
              ed.pushUndoStop();
              setSelectionsVim(iaSels);
              beginInsertSession({ kind: 'insert', enterKind: key === 'I' ? 'i' : 'a', count: vCount });
            }
          }
          return;
        }
        if (curMode === 'V-BLOCK') {
          if (key === 'd' || key === 'x') { runBlockOperator('d', false, vReg2, false, ''); return; }
          if (key === 'D') { runBlockOperator('d', true, vReg2, false, ''); return; }
          if (key === 'c' || key === 's') { runBlockOperator('c', false, vReg2, false, ''); return; }
          if (key === 'C') { runBlockOperator('c', true, vReg2, false, ''); return; }
          if (key === 'y') { runBlockOperator('y', false, vReg2, false, ''); return; }
          if (key === '>' || key === '<') { runBlockOperator(key, false, vReg2, false, ''); return; }
          if (key === '~') { runBlockOperator('g~', false, vReg2, false, ''); return; }
          if (key === 'u') { runBlockOperator('gu', false, vReg2, false, ''); return; }
          if (key === 'U') { runBlockOperator('gU', false, vReg2, false, ''); return; }
        }
        if (key === 'd' || key === 'x') { runVisualOperator('d', vReg2); return; }
        if (key === 'c' || key === 's') { runVisualOperator('c', vReg2); return; }
        if (key === 'y') { runVisualOperator('y', vReg2); return; }
        if (key === 'X' || key === 'D' || key === 'S' || key === 'C' || key === 'Y') {
          var mv = ed.getModel();
          if (mv) {
            if (curMode === 'V-BLOCK' && blockState) {
              var lb = blockBounds(mv, blockState);
              blockState = null;
              clearBlockHighlight();
              setSelectionsVim([selectionFromVisualLines(monaco, mv, lb.topLine, lb.botLine)]);
            } else {
              setSelectionsVim(currentSelections().map(function (s) {
                return selectionFromVisualLines(monaco, mv, s.startLineNumber, s.endLineNumber);
              }));
            }
            curMode = 'V-LINE';
          }
          runVisualOperator(key === 'Y' ? 'y' : (key === 'S' || key === 'C') ? 'c' : 'd', vReg2);
          return;
        }
        if (key === '>' || key === '<') { runVisualOperator(key, vReg2); return; }
        if (key === '~') { runVisualOperator('g~', vReg2); return; }
        if (key === 'u') { runVisualOperator('gu', vReg2); return; }
        if (key === 'U') { runVisualOperator('gU', vReg2); return; }
        if (key === 'J') { runJoinLines(vCount, false); return; }
        if (key === 'p' || key === 'P') { runPaste(key === 'P', vCount, vReg2, false); return; }
        if (key === ':') {
          var minL, maxL;
          if (curMode === 'V-BLOCK' && blockState && ed.getModel()) {
            var cb2 = blockBounds(ed.getModel(), blockState);
            minL = cb2.topLine;
            maxL = cb2.botLine;
          } else {
            var vSelsAll = currentSelections();
            minL = vSelsAll[0].startLineNumber;
            maxL = vSelsAll[0].endLineNumber;
            for (var vi2 = 1; vi2 < vSelsAll.length; vi2++) {
              if (vSelsAll[vi2].startLineNumber < minL) minL = vSelsAll[vi2].startLineNumber;
              if (vSelsAll[vi2].endLineNumber > maxL) maxL = vSelsAll[vi2].endLineNumber;
            }
          }
          lastVisualRange = { startLine: minL, endLine: maxL };
          openBar(':', "'<,'>");
          return;
        }
        if (key === '/' || key === '?') { openBar(key, ''); return; }
        return;
      }

      // ---- Normal mode operators & commands ----
      if (key === 'd' || key === 'c' || key === 'y' || key === '>' || key === '<') {
        pend.op = key;
        if (!bumpPending()) return;
        emitMode();
        return;
      }

      var count = effectiveCount(1);
      var hasCnt = hasExplicitCount();
      var reg = pend.reg;
      clearPending();
      emitMode();

      switch (key) {
        case 'i':
        case 'I':
        case 'a':
        case 'A':
        case 'o':
        case 'O':
          enterInsert(key, count, false, '');
          break;
        case 'v': {
          var mV = ed.getModel();
          if (mV) {
            setSelectionsVim(currentSelections().map(function (s) {
              var p = clampNormalPos(mV, selCursorPos(s));
              return selectionFromVisualCells(monaco, mV, p, p);
            }));
          }
          setMode('VISUAL');
          break;
        }
        case 'V': {
          var mVL = ed.getModel();
          if (mVL) {
            setSelectionsVim(currentSelections().map(function (s) {
              var ln = selCursorPos(s).lineNumber;
              return selectionFromVisualLines(monaco, mVL, ln, ln);
            }));
          }
          setMode('V-LINE');
          break;
        }
        case 'r':
          if (!isReadOnly()) {
            curMode = 'REPLACE';
            if (hasCnt) pend.count1 = String(count);
            applyCursorStyle();
            emitMode();
          }
          break;
        case 'x':
          runDeleteChars(false, count, reg, false, false, '');
          break;
        case 'X':
          runDeleteChars(true, count, reg, false, false, '');
          break;
        case 's':
          runDeleteChars(false, count, reg, true, false, '');
          break;
        case 'S':
          runOpLinewise('c', count, reg, false);
          break;
        case 'D':
          runOpWithMotion('d', { kind: '$' }, count, reg, false);
          break;
        case 'C':
          runOpWithMotion('c', { kind: '$' }, count, reg, false);
          break;
        case 'Y':
          runOpLinewise('y', count, reg, false);
          break;
        case '~':
          runToggleCaseChars(count, false);
          break;
        case 'J':
          runJoinLines(count, false);
          break;
        case 'K':
          showOrFocusHover();
          break;
        case 'p':
          runPaste(false, count, reg, false);
          break;
        case 'P':
          runPaste(true, count, reg, false);
          break;
        case '.':
          replayDot(hasCnt ? count : 0);
          break;
        case 'u':
          runHistoryStep(false, count);
          break;
        case '/':
        case '?':
        case ':':
          openBar(key, '');
          break;
        case 'n':
        case 'N':
          if (lastSearch) {
            var dirN = key === 'n' ? lastSearch.dir : -lastSearch.dir;
            var resN = jumpSearch(lastSearch.pattern, dirN, count, ed.getPosition(), false);
            if (resN && resN.matches > 0) {
              var lbl = resN.capped ? '[>=' + resN.matches + ']' : '[' + (resN.idx + 1) + '/' + resN.matches + ']';
              bar.showMessage((dirN > 0 ? '/' : '?') + lastSearch.pattern + ' ' + lbl);
            }
          }
          break;
        case '*':
          searchWordUnderCursor(1, count);
          break;
        case '#':
          searchWordUnderCursor(-1, count);
          break;
      }
    }

    // ---- External selection sync & Insert tracking ------------------------

    function onDidChangeCursorSelection(e) {
      if (!enabled || internalSelection || applying || state.quiet || state.alignApplying) return;
      if (e && e.source === 'vim') return;
      lastHoverPos = null;
      desiredCols = [];
      var sels = currentSelections();
      var hasNonEmpty = false;
      for (var i = 0; i < sels.length; i++) {
        if (!sels[i].isEmpty()) { hasNonEmpty = true; break; }
      }
      if (curMode === 'NORMAL') {
        if (hasNonEmpty) {
          // External selection (Cmd+D, Shift+Cmd+L, Cmd+A, mouse drag): enter Visual keeping all cursors.
          setMode('VISUAL');
        } else {
          clampCurrentSelectionsNormal(ed.getModel());
        }
        return;
      }
      if (curMode === 'V-BLOCK') {
        if (hasNonEmpty) {
          setMode('VISUAL');
        } else {
          setMode('NORMAL');
          clampCurrentSelectionsNormal(ed.getModel());
        }
        return;
      }
      if (isVisualMode() && !hasNonEmpty) {
        setMode('NORMAL');
        clampCurrentSelectionsNormal(ed.getModel());
      }
    }

    function onDidChangeModelContent(e) {
      if (!enabled || applying || !insertSession || !insertSession.active || curMode !== 'INSERT') return;
      if (e.isFlush || e.isUndoing || e.isRedoing || !e.changes || !e.changes.length) return;
      if (state.alignApplying || state.trimApplying) {
        if (insertSession.headOff !== null) {
          for (var ai = 0; ai < e.changes.length; ai++) {
            var ac = e.changes[ai];
            if (ac.rangeOffset <= insertSession.headOff) {
              insertSession.headOff += ac.text.length - ac.rangeLength;
            }
          }
        }
        return;
      }
      // Track the document-first change (unaffected by later cursors' shifts).
      var ch = e.changes[0];
      for (var ci = 1; ci < e.changes.length; ci++) {
        if (e.changes[ci].rangeOffset < ch.rangeOffset) ch = e.changes[ci];
      }
      if (insertSession.headOff !== null && ch.rangeOffset + ch.rangeLength !== insertSession.headOff) {
        // Cursor jumped away from the Insert recording head; restart dot-repeat capture here.
        insertSession.text = '';
        insertSession.recordSpec = { kind: 'insert', enterKind: 'i', count: 1 };
      } else if (ch.rangeLength > 0 && insertSession.text.length > 0) {
        insertSession.text = insertSession.text.slice(0, Math.max(0, insertSession.text.length - ch.rangeLength));
      }
      if (ch.text && utf8Bytes(insertSession.text) + utf8Bytes(ch.text) <= MAX_REGISTER_BYTES) {
        insertSession.text += ch.text;
      }
      insertSession.headOff = ch.rangeOffset + (ch.text ? ch.text.length : 0);
    }

    function leaving() {
      if (!enabled) return;
      cancelHop(true);
      hideHover();
      clearSearchHighlights();
      clearBlockHighlight();
      bar.hide();
      insertSession = null;
      desiredCols = [];
      lastVisualRange = null;
      if (curMode !== 'NORMAL') setMode('NORMAL');
      else { clearPending(); emitMode(); }
    }

    function shown() {
      if (!enabled) return;
      var model = ed.getModel();
      if (!model) return;
      var sels = currentSelections();
      var hasNonEmpty = false;
      for (var i = 0; i < sels.length; i++) {
        if (!sels[i].isEmpty()) { hasNonEmpty = true; break; }
      }
      if (hasNonEmpty) {
        if (curMode !== 'VISUAL') setMode('VISUAL');
      } else {
        if (curMode !== 'NORMAL') setMode('NORMAL');
        clampCurrentSelectionsNormal(model);
      }
    }

    function onDidChangeModel() {
      if (!enabled || state.renaming) return;
      leaving();
    }

    function onDidBlurEditor() {
      if (!enabled) return;
      var changed = cancelHop(true);
      if (hasPending()) {
        clearPending();
        changed = true;
      }
      if (changed) emitMode();
    }

    function onDidScrollChange() {
      if (hopState) cancelHop();
    }

    // ---- Enable / Disable / Dispose ---------------------------------------

    function attachListeners() {
      if (disposables.length) return;
      disposables.push(ed.onKeyDown(onKeyDown));
      disposables.push(ed.onDidChangeCursorSelection(onDidChangeCursorSelection));
      disposables.push(ed.onDidChangeModelContent(onDidChangeModelContent));
      disposables.push(ed.onDidChangeModel(onDidChangeModel));
      if (typeof ed.onDidBlurEditorWidget === 'function') {
        disposables.push(ed.onDidBlurEditorWidget(onDidBlurEditor));
      }
      if (typeof ed.onDidScrollChange === 'function') {
        disposables.push(ed.onDidScrollChange(onDidScrollChange));
      }
      // Attach to window rather than ed.getDomNode(): Monaco's setModel()
      // destroys and recreates the editor View and its div.monaco-editor DOM
      // node whenever switching query files, which would orphan a listener
      // attached to the startup getDomNode().
      var hoverTarget = typeof window !== 'undefined' && typeof window.addEventListener === 'function'
        ? window
        : (typeof ed.getDomNode === 'function' ? ed.getDomNode() : null);
      if (hoverTarget && typeof hoverTarget.addEventListener === 'function') {
        hoverTarget.addEventListener('keydown', onHoverContainerKeyDown, true);
        disposables.push({
          dispose: function () {
            if (typeof hoverTarget.removeEventListener === 'function') {
              hoverTarget.removeEventListener('keydown', onHoverContainerKeyDown, true);
            }
          },
        });
      }
    }

    function detachListeners() {
      for (var i = 0; i < disposables.length; i++) {
        if (disposables[i] && typeof disposables[i].dispose === 'function') disposables[i].dispose();
      }
      disposables = [];
    }

    function configure(nextCfg) {
      var prevEnabled = enabled;
      var c = nextCfg || {};
      cfg = {
        editor: !!c.editor,
        navigation: !!c.navigation,
        hintChars: typeof c.hintChars === 'string' && c.hintChars ? c.hintChars : 'asdfghjkl',
        leader: typeof c.leader === 'string' && c.leader.length === 1 ? c.leader : ' ',
      };
      enabled = cfg.editor;

      if (!enabled) {
        detachListeners();
        cancelHop(true);
        hideHover();
        clearSearchHighlights();
        blockState = null;
        clearBlockHighlight();
        bar.hide();
        clearPending();
        insertSession = null;
        desiredCols = [];
        lastVisualRange = null;
        curMode = '';
        if (prevEnabled) {
          applyCursorStyle();
          emitMode(true);
        }
        return;
      }

      attachListeners();
      if (!prevEnabled) {
        curMode = 'NORMAL';
        clearPending();
        var sels = currentSelections();
        for (var i = 0; i < sels.length; i++) {
          if (!sels[i].isEmpty()) { curMode = 'VISUAL'; break; }
        }
        if (curMode === 'NORMAL') clampCurrentSelectionsNormal(ed.getModel());
        applyCursorStyle();
        emitMode(true);
      } else {
        if (!cfg.navigation && pend.prefix === '^W') {
          clearPending();
          emitMode();
        }
        applyCursorStyle();
      }
    }

    function dispose() {
      configure({ editor: false, navigation: false, hintChars: cfg.hintChars, leader: cfg.leader });
      bar.dispose();
      searchDecos = null;
      blockDecos = null;
    }

    return {
      configure: configure,
      active: function () { return enabled; },
      inserting: function () { return !enabled || curMode === 'INSERT'; },
      mode: function () { return enabled ? (hopState ? 'HOP' : curMode) : ''; },
      hopActive: function () { return !!hopState; },
      handleEscape: handleEscape,
      leaving: leaving,
      shown: shown,
      clampNormal: function () { if (enabled && curMode === 'NORMAL') clampCurrentSelectionsNormal(ed.getModel()); },
      dispose: dispose,
    };
  };
})();
