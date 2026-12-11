package lineage

import (
	"github.com/goccy/go-googlesql"
)

// pushFrame opens a frame fact under the current frame. At
// MaxFrameDepth it opens nothing, marks the current frame cut and
// returns false: deeper statements join it.
func (w *walker) pushFrame(kind FrameKind, label, text string, off int32) bool {
	if w.fdepth >= MaxFrameDepth {
		// The cut shows on the third frame itself, not on its lane.
		fr := w.frame
		if fr >= 0 && w.f.frames[fr].kind == FrameLane {
			fr = w.f.frames[fr].parent
		}

		if fr >= 0 {
			w.f.frames[fr].cut = true
		}

		return false
	}

	w.f.frames = append(w.f.frames, frameFact{
		kind: kind, parent: w.frame, depth: w.fdepth + 1, label: label, text: text, offset: off, seq: w.unitSeq(),
	})
	w.frame = i32(len(w.f.frames) - 1)
	w.fdepth++

	return true
}

// lane runs fn inside a new lane of laned frame fr (when it was opened;
// otherwise in the current frame).
func (w *walker) lane(opened bool, fr int32, branch int, label, text string, off int32, fn func()) {
	prev := w.frame

	if opened {
		w.f.frames = append(w.f.frames, frameFact{
			kind: FrameLane, parent: fr, depth: w.fdepth, branch: int16(min(branch, 1<<15-1)), //nolint:gosec // G115: clamped
			label: label, text: text, offset: off,
		})
		w.frame = i32(len(w.f.frames) - 1)
	}

	fn()

	w.frame = prev
}

// framed runs fn inside a new frame and restores the frame after it.
// opened reports whether the frame was opened (not cut at MaxFrameDepth).
func (w *walker) framed(kind FrameKind, label, text string, off int32, fn func(opened bool, fr int32)) {
	prev, prevDepth := w.frame, w.fdepth
	opened := w.pushFrame(kind, label, text, off)

	fn(opened, w.frame)

	w.frame, w.fdepth = prev, prevDepth
}

// condText is a condition's stored text: white space folded, cut at
// MaxText.
func (w *walker) condText(n node) string {
	if n == nil {
		return ""
	}

	return cutText(fold(w.text(n)))
}

// condition walks an expression that a control statement evaluates into
// an OpCondition unit in the current frame, kept when it reads tables or
// may use variables. vars are the loop variable a FOR query assigns.
func (w *walker) condition(expr node, label string, seq int32, vars ...ref) {
	if expr == nil {
		return
	}

	u := unit{op: OpCondition, seq: seq, frame: w.frame, offset: w.offset(expr), uses: w.usesOf(expr)}
	if w.lit == 0 {
		u.vars = vars
		u.scoped = len(vars) > 0
	}
	bs := &sink{self: -1}

	prevU, prevS := w.u, w.sk
	w.u, w.sk = &u, bs

	if q, ok := expr.(*googlesql.ASTQuery); ok {
		w.queryTop(q, &scope{}, false)
	} else {
		w.qnode(expr, &scope{})
	}

	w.u, w.sk = prevU, prevS
	w.finish(&u, bs, shape{op: OpCondition, words: label}, "")
}

// setPaths records how many ways run through laned frame fr: one per
// lane, plus one when no ELSE catches the case no branch takes.
func (w *walker) setPaths(opened bool, fr int32, lanes int, hasElse bool) {
	if !opened {
		return
	}

	if !hasElse {
		lanes++
	}

	w.f.frames[fr].paths = int16(min(lanes, 1<<15-1)) //nolint:gosec // G115: clamped
}

// isLabel reports a block or loop label (lbl: LOOP).
func isLabel(n node) bool {
	_, ok := n.(*googlesql.ASTLabel)

	return ok
}

// isList reports a statement list.
func isList(n node) bool {
	_, ok := n.(*googlesql.ASTStatementList)

	return ok
}

// ifStmt: the first condition is a unit in the parent frame; the frame
// has one lane per branch, an ELSEIF condition starting its lane.
func (w *walker) ifStmt(n *googlesql.ASTIfStatement) {
	kids := w.kids(n)
	if len(kids) == 0 {
		return
	}

	var cond node
	if !isList(kids[0]) {
		cond = kids[0]
	}

	text := w.condText(cond)
	w.condition(cond, "IF "+text, w.seq)

	seq := w.seq

	w.framed(FrameIf, "IF", text, w.keyword(n, "IF"), func(opened bool, fr int32) {
		branch, then, hasElse := 0, true, false
		prev := kids[0]

		for _, c := range kids {
			switch x := c.(type) {
			case *googlesql.ASTStatementList:
				label, t, off := "IF", text, w.offset(c)
				if !then {
					label, t, off = "ELSE", "", w.keywordAfter(prev, c, "ELSE")
					hasElse = true
				}

				then = false
				w.lane(opened, fr, branch, label, t, off, func() { w.stmts(x) })
				branch++
			case *googlesql.ASTElseifClauseList:
				w.each(x, func(ec node) {
					w.clause(ec, opened, fr, branch, "ELSEIF", seq)
					branch++
				})
			}

			prev = c
		}

		w.setPaths(opened, fr, branch, hasElse)
	})
}

// clause walks an ELSEIF or WHEN clause as a lane whose condition unit
// comes first.
func (w *walker) clause(c node, opened bool, fr int32, branch int, label string, seq int32) {
	var cond, body node

	for _, k := range w.kids(c) {
		if isList(k) {
			body = k
		} else if cond == nil {
			cond = k
		}
	}

	text := w.condText(cond)

	w.lane(opened, fr, branch, label, text, w.offset(c), func() {
		w.condition(cond, label+" "+text, seq)

		if body != nil {
			w.stmts(body)
		}
	})
}

// caseStmt: the operand is a unit in the parent frame; one lane per WHEN
// and one for ELSE.
func (w *walker) caseStmt(n *googlesql.ASTCaseStatement) {
	kids := w.kids(n)
	if len(kids) == 0 {
		return
	}

	var operand node

	if len(kids) > 0 {
		if _, ok := kids[0].(*googlesql.ASTWhenThenClauseList); !ok && !isList(kids[0]) {
			operand = kids[0]
		}
	}

	text := w.condText(operand)
	w.condition(operand, "CASE "+text, w.seq)

	seq := w.seq

	w.framed(FrameCase, "CASE", text, w.keyword(n, "CASE"), func(opened bool, fr int32) {
		branch, hasElse := 0, false
		prev := kids[0]

		for _, c := range kids {
			switch x := c.(type) {
			case *googlesql.ASTWhenThenClauseList:
				w.each(x, func(wc node) {
					w.clause(wc, opened, fr, branch, "WHEN", seq)
					branch++
				})
			case *googlesql.ASTStatementList:
				w.lane(opened, fr, branch, "ELSE", "", w.keywordAfter(prev, c, "ELSE"), func() { w.stmts(x) })
				branch++
				hasElse = true
			}

			prev = c
		}

		w.setPaths(opened, fr, branch, hasElse)
	})
}

// whileStmt: WHILE (its condition a unit inside the loop, as it runs on
// every iteration) or LOOP, which parses as a WHILE without condition.
func (w *walker) whileStmt(n *googlesql.ASTWhileStatement) {
	kids := w.kids(n)

	var cond, body node

	for _, k := range kids {
		switch {
		case isList(k):
			body = k
		case isLabel(k):
		case cond == nil:
			cond = k
		}
	}

	label := "LOOP"
	if cond != nil {
		label = "WHILE"
	}

	text := w.condText(cond)

	w.framed(FrameLoop, label, text, w.keyword(n, label), func(bool, int32) {
		w.condition(cond, "WHILE "+text, w.seq)

		if body != nil {
			w.stmts(body)
		}
	})
}

// repeatStmt: REPEAT … UNTIL, its condition a unit inside the loop after
// the body.
func (w *walker) repeatStmt(n *googlesql.ASTRepeatStatement) {
	kids := w.kids(n)

	var body, cond node

	for _, k := range kids {
		switch x := k.(type) {
		case *googlesql.ASTStatementList:
			body = x
		case *googlesql.ASTUntilClause:
			if ks := w.kids(x); len(ks) > 0 {
				cond = ks[0]
			}
		}
	}

	text := w.condText(cond)

	seq := w.seq

	w.framed(FrameLoop, "REPEAT", text, w.keyword(n, "REPEAT"), func(bool, int32) {
		if body != nil {
			w.stmts(body)
		}

		w.condition(cond, "UNTIL "+text, seq)
	})
}

// forStmt: the FOR query runs once, so its unit sits in the parent
// frame; the body is the loop.
func (w *walker) forStmt(n *googlesql.ASTForInStatement) {
	var (
		variable string
		varOff   int32
		query    node
		body     node
	)

	for _, k := range w.kids(n) {
		switch x := k.(type) {
		case *googlesql.ASTIdentifier:
			variable, _ = x.GetAsString()
			varOff = w.offset(x)
		case *googlesql.ASTQuery:
			query = x
		case *googlesql.ASTStatementList:
			body = x
		}
	}

	var loopVar []ref
	if variable != "" {
		loopVar = []ref{{name: cutText(variable), offset: varOff}}
	}

	w.condition(query, "FOR "+variable+" IN", w.seq, loopVar...)

	text := variable + " IN (" + w.condText(query) + ")"

	entered := false

	w.framed(FrameLoop, "FOR", cutText(text), w.keyword(n, "FOR"), func(opened bool, fr int32) {
		if opened && variable != "" && w.lit == 0 {
			w.f.frames[fr].loopVar = cutText(variable)
		}

		before := w.kept
		if body != nil {
			w.stmts(body)
		}

		entered = opened && w.kept > before
	})

	if len(loopVar) > 0 && w.lit == 0 && !entered {
		w.keepUnit(unit{frame: w.frame, vars: loopVar, exit: true})
	}
}

// blockBody walks the body or a handler with its own declarations. Its
// final unit expires those names after any nested control frames merge.
func (w *walker) blockBody(list node) {
	outer := w.locals
	w.locals = []ref{}

	w.stmts(list)

	if len(w.locals) > 0 {
		w.keepUnit(unit{frame: w.frame, vars: w.locals, exit: true})
	}

	w.locals = outer
}

// block: BEGIN … EXCEPTION draws a frame with a BEGIN lane and one lane
// per handler; a plain BEGIN … END draws none.
func (w *walker) block(n *googlesql.ASTBeginEndBlock) {
	kids := w.kids(n)

	var (
		body     node
		handlers node
	)

	for _, k := range kids {
		switch x := k.(type) {
		case *googlesql.ASTStatementList:
			body = x
		case *googlesql.ASTExceptionHandlerList:
			handlers = x
		}
	}

	if handlers == nil {
		if body != nil {
			w.blockBody(body)
		}

		return
	}

	w.framed(FrameException, "BEGIN", "", w.keyword(n, "BEGIN"), func(opened bool, fr int32) {
		if body != nil {
			w.lane(opened, fr, 0, "BEGIN", "", w.offset(body), func() { w.blockBody(body) })
		}

		branch := 1

		w.each(handlers, func(h node) {
			off := w.offset(h)
			if branch == 1 {
				off = w.offset(handlers) // the EXCEPTION keyword
			}

			w.lane(opened, fr, branch, "EXCEPTION", "", off, func() {
				for _, k := range w.kids(h) {
					if isList(k) {
						w.blockBody(k)
					}
				}
			})
			branch++
		})

		w.setPaths(opened, fr, branch, true)
	})
}
