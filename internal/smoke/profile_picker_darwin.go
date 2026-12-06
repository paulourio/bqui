//go:build darwin

package smoke

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/ui"
)

// pickerPhase measures dispatch through paint in the real window. The field
// receives a key event and the first row must name the synthetic query.
func pickerPhase(s *ui.Shell, ph *phaseRun) ([]time.Duration, string) {
	q, ok := s.Workspace.CurrentQuery()
	if !ok {
		ph.fail("no open library query")
		return nil, ""
	}
	fixture, err := s.Workspace.Library().CreateNamedQuery(q.Workbook, "Synthetic picker x", "SELECT 1")
	if err != nil {
		ph.fail("fixture: %v", err)
		return nil, ""
	}
	control, err := s.Workspace.Library().CreateNamedQuery(q.Workbook, "Synthetic picker a", "SELECT 2")
	if err != nil {
		ph.fail("warmup control: %v", err)
		return nil, ""
	}
	var opens, paints, first, complete, miss []time.Duration
	before := appkit.RegistryStats()
	for i := range 24 {
		trial, err := pickerTrial(s, fixture.Name, control.Name)
		if err != nil {
			ph.fail("%v", err)
			break
		}
		if i == 0 || i == 7 || i == 23 {
			onMain(func() {}) // allow deferred panel teardown to finish
			for j, reg := range appkit.RegistryStats() {
				if delta := reg.Live - before[j].Live; delta != 0 {
					ph.count(fmt.Sprintf("cycle_%d_live_%s_delta", i+1, reg.Name), int64(delta))
				}
			}
		}
		opens = append(opens, trial.open)
		paints = append(paints, trial.paint)
		first = append(first, trial.first)
		complete = append(complete, trial.complete)
		miss = append(miss, trial.miss)
	}
	for k, v := range map[string][]time.Duration{"open_p95": opens, "key_paint_p95": paints, "first_correct_p95": first, "complete_p95": complete, "no_match_p95": miss} {
		if len(v) > 0 {
			slices.Sort(v)
			ph.timing(k, v[len(v)*95/100])
		}
	}
	return opens, "F3, warm local filename, then absent text across all sources"
}

type pickerTimings struct{ open, paint, first, complete, miss time.Duration }

func pickerTrial(s *ui.Shell, name, warmControl string) (pickerTimings, error) {
	var t pickerTimings
	var win, field, table, status objc.ID
	var focused bool
	onMain(func() {
		start := time.Now()
		sendKey(s, "\uf706", nsFunctionKey)
		win = objc.Msg(s.NSApp, "keyWindow")
		objc.Msg(win, "displayIfNeeded")
		t.open = time.Since(start)
		root := objc.Msg(win, "contentView")
		field = pickerControl(root, "picker-prompt")
		table = pickerControl(root, "picker-results")
		status = pickerControl(root, "picker-status")
		focused = field != objc.Nil && objc.Msg(field, "currentEditor") != objc.Nil
	})
	if !focused || status == objc.Nil || table == objc.Nil {
		return t, errors.New("F3 did not open the picker")
	}
	defer onMain(func() { objc.Msg(win, "close") })
	finished := func() bool { return !strings.HasPrefix(objc.GoString(objc.Msg(status, "stringValue")), "Searching") }
	prompt := func(p string) {
		objc.Msg(field, "setStringValue:", objc.String(p))
		objc.Msg(field, "sendAction:to:", objc.Sel(objc.ActionSelector), objc.Msg(field, "target"))
	}
	// Warm the session's inventory and place the insertion point at its end.
	onMain(func() {
		prompt(strings.TrimSuffix(name, "x"))
		editor := objc.Msg(field, "currentEditor")
		objc.Msg(editor, "moveToEndOfDocument:", objc.Nil)
	})
	if !waitMain(loadTimeout, finished) {
		return t, errors.New("name warmup timed out")
	}
	var warmRow string
	onMain(func() { warmRow = pickerRowTitle(table) })
	if warmRow != warmControl {
		return t, fmt.Errorf("warm row %q; expected %q", warmRow, warmControl)
	}
	var key time.Time
	onMain(func() {
		key = time.Now()
		appkit.SendKey(win, 7, "x")
		objc.Msg(win, "displayIfNeeded")
		t.paint = time.Since(key)
	})
	correct := func() bool {
		return objc.GoString(objc.Msg(field, "stringValue")) == name && pickerRowTitle(table) == name
	}

	if !pickerWait(correct) {
		return t, errors.New("expected filename missing after keypress")
	}
	t.first = time.Since(key)
	if !pickerWait(finished) {
		return t, errors.New("search did not complete")
	}
	t.complete = time.Since(key)
	start := time.Now()
	onMain(func() { prompt("synthetic_absent_picker_text") })
	if !pickerWait(func() bool { return strings.HasPrefix(objc.GoString(objc.Msg(status, "stringValue")), "No matches") }) {
		return t, errors.New("absent text did not finish")
	}
	t.miss = time.Since(start)
	return t, nil
}

// The regular smoke polling interval is longer than the warm name target.
func pickerWait(pred func() bool) bool {
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var ok bool
		onMain(func() { ok = pred() })
		if ok {
			return true
		}
		time.Sleep(time.Millisecond)
	}
	return false
}
