//go:build darwin

package ui

import "context"

// jobContext cancels the previous job fetch and returns the context of
// the next one, so at most one jobs.get of the inspector is in flight: a
// superseded fetch would otherwise run to its timeout, one per row while
// ↓ is held in History. Main thread only.
func (p *InspectorPane) jobContext() context.Context {
	if p.jobCancel != nil {
		p.jobCancel()
	}

	ctx, cancel := context.WithCancel(context.Background())
	p.jobCancel = cancel

	return ctx
}
