package app

import (
	"fmt"
	"strings"

	"github.com/paulourio/bqlang/catalog"
)

// HealthState is the operational status of a service bqui depends on.
type HealthState int

// Service health states, ordered from least to most severe for rollup.
const (
	HealthDisabled HealthState = iota
	HealthOK
	HealthDegraded
	HealthError
)

// Label returns a short human-readable status word.
func (s HealthState) Label() string {
	switch s {
	case HealthOK:
		return "OK"
	case HealthDegraded:
		return "Degraded"
	case HealthError:
		return "Error"
	case HealthDisabled:
		return "Off"
	default:
		return "Unknown"
	}
}

// ServiceHealth describes one dependency in the status bar health popover.
type ServiceHealth struct {
	Name   string
	State  HealthState
	Detail string
	// OwnSegment marks a service the status bar shows in a segment of
	// its own (Compose). The health indicator leaves it out, so the bar
	// does not name one problem twice; the tooltip and popover list it.
	OwnSegment bool
}

// issue reports whether svc counts against the health indicator.
func (svc ServiceHealth) issue() bool {
	return !svc.OwnSegment && (svc.State == HealthDegraded || svc.State == HealthError)
}

// HealthSnapshot aggregates all monitored services into one status bar summary.
type HealthSnapshot struct {
	Services []ServiceHealth
}

// Overall returns the worst active state across all services: Error if any
// service is in Error, Degraded if any is Degraded, otherwise OK. Disabled
// optional services, and services with a segment of their own, do not
// turn the overall indicator red or yellow.
func (h HealthSnapshot) Overall() HealthState {
	overall := HealthOK

	for _, svc := range h.Services {
		if svc.OwnSegment {
			continue
		}

		switch svc.State {
		case HealthError:
			return HealthError
		case HealthDegraded:
			overall = HealthDegraded
		case HealthOK, HealthDisabled:
		}
	}

	return overall
}

// IssueCount returns how many services are Degraded or in Error, leaving
// out services with a segment of their own.
func (h HealthSnapshot) IssueCount() int {
	n := 0
	for _, svc := range h.Services {
		if svc.issue() {
			n++
		}
	}

	return n
}

// AccessibilityLabel describes the health indicator for VoiceOver.
func (h HealthSnapshot) AccessibilityLabel() string {
	n := h.IssueCount()
	if n == 0 {
		return "Service health: all services OK"
	}

	if n == 1 {
		for _, svc := range h.Services {
			if svc.issue() {
				return "Service health: " + svc.Name + ", " + strings.ToLower(svc.State.Label())
			}
		}
	}

	return fmt.Sprintf("Service health: %d issues", n)
}

// ToolTip formats a multi-line tooltip summarizing every service.
func (h HealthSnapshot) ToolTip() string {
	var b strings.Builder

	b.WriteString("Service health")

	// "all OK" only when every listed service is: a service with its own
	// segment is listed, but not counted.
	segmented := false

	for _, svc := range h.Services {
		segmented = segmented || svc.OwnSegment && (svc.State == HealthDegraded || svc.State == HealthError)
	}

	switch n := h.IssueCount(); {
	case n == 0 && !segmented:
		b.WriteString(" — all OK")
	case n == 1:
		b.WriteString(" — 1 issue")
	case n > 1:
		fmt.Fprintf(&b, " — %d issues", n)
	}

	for _, svc := range h.Services {
		b.WriteByte('\n')
		b.WriteString(svc.Name)
		b.WriteString(": ")
		b.WriteString(svc.State.Label())

		if svc.Detail != "" {
			b.WriteString(" — ")
			b.WriteString(svc.Detail)
		}

		if svc.OwnSegment && svc.State != HealthOK && svc.State != HealthDisabled {
			b.WriteString(" (see its status bar segment)")
		}
	}

	b.WriteString("\nClick for details.")

	return b.String()
}

const maxHealthDetailRunes = 120

// trimHealthDetail normalizes whitespace and caps a reason string so a long
// backend error never explodes the popover or tooltip.
func trimHealthDetail(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	runes := []rune(s)

	if len(runes) <= maxHealthDetailRunes {
		return s
	}

	return string(runes[:maxHealthDetailRunes-1]) + "…"
}

// BigQueryHealth summarizes BigQuery credential and reachability status:
// load is where the project list stands (the same state the billing
// menus show), otherErr another BigQuery failure.
func BigQueryHealth(live bool, load RetryState, billingProject string, otherErr error) ServiceHealth {
	if !live {
		return ServiceHealth{Name: "BigQuery", State: HealthOK, Detail: "Offline fixture mode"}
	}

	switch {
	case load.Running:
		return ServiceHealth{Name: "BigQuery", State: HealthDegraded, Detail: "Connecting…" + TryOf(load)}
	case load.Waiting:
		return ServiceHealth{Name: "BigQuery", State: HealthDegraded, Detail: trimHealthDetail("Retrying: " + Explain(load.Err).Summary())}
	case load.Err != nil:
		return ServiceHealth{Name: "BigQuery", State: HealthError, Detail: trimHealthDetail(load.Err.Error())}
	case otherErr != nil:
		return ServiceHealth{Name: "BigQuery", State: HealthError, Detail: trimHealthDetail(otherErr.Error())}
	}

	if billingProject == "" {
		return ServiceHealth{Name: "BigQuery", State: HealthDegraded, Detail: "No billing project selected"}
	}

	return ServiceHealth{Name: "BigQuery", State: HealthOK, Detail: "Connected · " + billingProject}
}

// BQPLSHealth summarizes the in-process language server state across open windows.
// state is "running", "starting", "restarting", "crashed" or "stopped".
func BQPLSHealth(state, detail string) ServiceHealth {
	switch state {
	case "running":
		if detail == "" {
			detail = "Running (in-process)"
		}

		return ServiceHealth{Name: "bqpls", State: HealthOK, Detail: trimHealthDetail(detail)}
	case "starting", "restarting":
		if detail == "" {
			detail = strings.ToUpper(state[:1]) + state[1:] + "…"
		}

		return ServiceHealth{Name: "bqpls", State: HealthDegraded, Detail: trimHealthDetail(detail)}
	case "crashed", "stopped":
		if detail == "" {
			detail = "Language server stopped"
		}

		return ServiceHealth{Name: "bqpls", State: HealthError, Detail: trimHealthDetail(detail)}
	default:
		return ServiceHealth{Name: "bqpls", State: HealthDegraded, Detail: "Initializing…"}
	}
}

// ComposeHealth summarizes Compose CLI readiness from its cached status.
func ComposeHealth(disabled bool, fail, activeName string, runningCount int) ServiceHealth {
	if disabled {
		return ServiceHealth{Name: "Compose", OwnSegment: true, State: HealthDisabled, Detail: "Disabled in settings"}
	}

	if fail != "" {
		return ServiceHealth{Name: "Compose", OwnSegment: true, State: HealthError, Detail: trimHealthDetail(fail)}
	}

	if runningCount > 0 {
		if activeName != "" {
			return ServiceHealth{Name: "Compose", OwnSegment: true, State: HealthOK, Detail: activeName + " running"}
		}

		return ServiceHealth{Name: "Compose", OwnSegment: true, State: HealthOK, Detail: fmt.Sprintf("%d agent running", runningCount)}
	}

	if activeName != "" {
		return ServiceHealth{Name: "Compose", OwnSegment: true, State: HealthOK, Detail: activeName + " ready"}
	}

	return ServiceHealth{Name: "Compose", OwnSegment: true, State: HealthDegraded, Detail: "No agent CLI detected"}
}

// AutocompleteHealth summarizes inline completion (bqpls + optional Kiro backend).
// kiroState is "ready", "no_login", "expired", "error", "checking" or "offline".
func AutocompleteHealth(bqplsOK bool, kiroState, kiroDetail string) ServiceHealth {
	if !bqplsOK {
		return ServiceHealth{Name: "Autocomplete", State: HealthError, Detail: "Unavailable (bqpls not running)"}
	}

	switch kiroState {
	case "offline":
		return ServiceHealth{Name: "Autocomplete", State: HealthOK, Detail: "bqpls ready (offline mode)"}
	case "ready":
		if kiroDetail != "" {
			return ServiceHealth{Name: "Autocomplete", State: HealthOK, Detail: "bqpls + " + trimHealthDetail(kiroDetail)}
		}

		return ServiceHealth{Name: "Autocomplete", State: HealthOK, Detail: "bqpls + Kiro ready"}
	case "no_login":
		return ServiceHealth{Name: "Autocomplete", State: HealthOK, Detail: "bqpls ready · Kiro not signed in"}
	case "checking":
		return ServiceHealth{Name: "Autocomplete", State: HealthDegraded, Detail: "bqpls ready · Checking Kiro…"}
	case "expired":
		if kiroDetail == "" {
			kiroDetail = "Kiro login expired (run kiro-cli login)"
		}

		return ServiceHealth{Name: "Autocomplete", State: HealthDegraded, Detail: "bqpls ready · " + trimHealthDetail(kiroDetail)}
	case "error":
		if kiroDetail == "" {
			kiroDetail = "Kiro unavailable"
		}

		return ServiceHealth{Name: "Autocomplete", State: HealthDegraded, Detail: "bqpls ready · " + trimHealthDetail(kiroDetail)}
	default:
		return ServiceHealth{Name: "Autocomplete", State: HealthOK, Detail: "bqpls ready"}
	}
}

// ShortLabel is the status bar text next to the health indicator: "" when
// every service is fine, the service's name for one issue ("Autocomplete"),
// and "N issues" for more. The tooltip and the popover give the details.
func (h HealthSnapshot) ShortLabel() string {
	n := h.IssueCount()
	if n == 0 {
		return ""
	}

	if n > 1 {
		return fmt.Sprintf("%d issues", n)
	}

	for _, svc := range h.Services {
		if svc.issue() {
			return svc.Name
		}
	}

	return "1 issue"
}

// CatalogHealth summarizes the catalog index for the health popover: how
// much of the catalog it has seen, and what holds it back. Only an index
// error counts as a problem; off, waiting and rate limiting are notes.
func CatalogHealth(live bool, st catalog.CatalogIndexStatus) ServiceHealth {
	const name = "Catalog"

	switch {
	case !live:
		return ServiceHealth{Name: name, State: HealthDisabled, Detail: "Offline fixture mode"}
	case !st.Enabled:
		return ServiceHealth{Name: name, State: HealthDisabled, Detail: "Index off ([ui.catalog] index)"}
	}

	c := st.Coverage
	cov := fmt.Sprintf("%d of %d projects, %d of %d datasets, %d tables",
		c.IndexedProjects, c.KnownProjects, c.IndexedDatasets, c.KnownDatasets, c.IndexedTables)

	if c.BlockedProjects > 0 {
		cov += fmt.Sprintf(", %d blocked", c.BlockedProjects)
	}

	switch {
	case st.LastError != "":
		return ServiceHealth{Name: name, State: HealthDegraded, Detail: trimHealthDetail(st.LastError + " · " + cov)}
	case st.RateLimited:
		return ServiceHealth{Name: name, State: HealthOK, Detail: trimHealthDetail("Slowed by BigQuery rate limits · " + cov)}
	case st.Running && st.LeaseHeld:
		return ServiceHealth{Name: name, State: HealthOK, Detail: trimHealthDetail("Indexing · " + cov)}
	case st.Running:
		return ServiceHealth{Name: name, State: HealthOK, Detail: trimHealthDetail("Another bqui is indexing · " + cov)}
	}

	return ServiceHealth{Name: name, State: HealthOK, Detail: trimHealthDetail("Idle · " + cov)}
}
