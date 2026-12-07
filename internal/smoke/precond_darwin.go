//go:build darwin

package smoke

// precond collects, by name, the waits of a flow that timed out: a
// precondition that never held then fails the flow's checks by name,
// instead of leaving later checks to fail, or pass, for another reason.
type precond struct{ Missed []string }

// maxMissed bounds the names kept: the first ones tell what broke.
const maxMissed = 16

// wait waits for cond as waitMain does and records name when it times
// out.
func (p *precond) wait(name string, cond func() bool) {
	if waitMain(loadTimeout, cond) {
		return
	}

	if len(p.Missed) < maxMissed {
		p.Missed = append(p.Missed, name)
	}
}

// checkPreconditions reports flow's waits that timed out (flow
// "-preconditions").
func (p *precond) checkPreconditions(rep *Report, flow string) {
	rep.check(flow+"-preconditions", len(p.Missed) == 0, "timed out waiting for %q", p.Missed)
}
