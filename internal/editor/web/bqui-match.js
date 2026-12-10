// Completion matching ([ui.completion] match).
//
// Monaco ranks a suggestion by its own fuzzy score before its sortText,
// and that score favors word starts over contiguous runs, so it cannot
// keep prefix matches above substring matches above scattered ones. The
// page ranks instead: each suggestion takes the first mode of the
// configured list that matches the typed word, against its label or a word
// of its filterText (bqpls puts a table's full path there). A suggestion
// no mode matches is dropped. The others get the typed word as filterText,
// so Monaco scores them alike and still highlights the match in the label,
// and a sortText that starts with their tier, so the list keeps tier order
// and then the server's.
(function () {
  'use strict';

  var MODES = ['prefix', 'substring', 'fuzzy'];

  function isSubsequence(word, text) {
    var j = 0;
    for (var i = 0; i < text.length && j < word.length; i++) {
      if (text.charCodeAt(i) === word.charCodeAt(j)) j++;
    }
    return j === word.length;
  }

  function matches(mode, word, text) {
    if (mode === 'prefix') return text.lastIndexOf(word, 0) === 0;
    if (mode === 'substring') return text.indexOf(word) >= 0;
    return isSubsequence(word, text);
  }

  // names lists a suggestion's names, lowercased: its label, then each
  // word of its filterText.
  function names(s) {
    var label = typeof s.label === 'string' ? s.label : (s.label && s.label.label) || '';
    var out = [label.toLowerCase()];
    if (typeof s.filterText === 'string') {
      s.filterText.toLowerCase().split(/\s+/).forEach(function (w) {
        if (w && out.indexOf(w) < 0) out.push(w);
      });
    }
    return out;
  }

  // tier is 2 × the index of the first mode that matches word, plus 1 when
  // only a filterText word (not the label) matches; -1 when none does.
  function tier(modes, word, ns) {
    for (var t = 0; t < modes.length; t++) {
      for (var i = 0; i < ns.length; i++) {
        if (matches(modes[t], word, ns[i])) return 2 * t + (i === 0 ? 0 : 1);
      }
    }
    return -1;
  }

  window.bquiMatch = {
    // modes returns the valid, distinct modes of list in its order, or the
    // default order when list names none.
    modes: function (list) {
      var out = [];
      (Array.isArray(list) ? list : []).forEach(function (m) {
        if (MODES.indexOf(m) >= 0 && out.indexOf(m) < 0) out.push(m);
      });
      return out.length ? out : MODES.slice();
    },

    // rank returns copies of the suggestions that match, in tier order.
    // wordOf(s) is the text typed for s (from its range's start to the
    // cursor), or null when its range is elsewhere; a suggestion with no
    // word, or an empty one, is kept as it is. ranked reports whether any
    // word was ranked: the list must then be asked for again on the next
    // key, since its filterText is the word typed now.
    rank: function (modes, suggestions, wordOf) {
      var out = [], ranked = false;
      for (var i = 0; i < suggestions.length; i++) {
        var s = suggestions[i], word = wordOf(s);
        if (!word) {
          out.push(s);
          continue;
        }
        ranked = true;
        var t = tier(modes, word.toLowerCase(), names(s));
        if (t < 0) continue;
        var c = Object.assign({}, s);
        c.filterText = word;
        c.sortText = String.fromCharCode(97 + t) + '_' + (s.sortText || names(s)[0]);
        out.push(c);
      }
      return { suggestions: out, ranked: ranked };
    },
  };
})();
