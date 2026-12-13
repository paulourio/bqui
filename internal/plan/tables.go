package plan

import (
	"slices"
	"strings"
)

// MaxTableNodes is the most data source nodes a layout draws; the rest
// are counted in Layout.DroppedTables.
const MaxTableNodes = 500

// TableNode is a data source drawn in the execution graph: one table as
// one stage reads it (a table read by three stages is three nodes, each
// right above its reader).
type TableNode struct {
	Name  string // as the READ step's FROM names it
	Stage int64  // the stage that reads it
	// Records is the records read from it, -1 when the plan does not say
	// (TableRecords).
	Records int64
	// Estimate marks Records inferred from the reader's other inputs
	// (TableRecords subtracts what they wrote); a stage that reads only
	// its table gives the count itself.
	Estimate bool
}

// TableID is the node ID of the k-th data source node; stage IDs are
// never negative.
func TableID(k int) int64 { return -1 - int64(k) }

// TableIndex is the index of the data source node id (TableID's inverse).
func TableIndex(id int64) int { return int(-1 - id) }

// readsStages reports whether s has an input stage in the plan.
func (p *Plan) readsStages(s Stage) bool {
	for _, in := range s.Inputs {
		if _, ok := p.Stage(in); ok {
			return true
		}
	}

	return false
}

// Tables lists the data sources of the plan, one per stage and distinct
// table it reads, in stage then step order, and how many past
// MaxTableNodes it left out.
func (p *Plan) Tables() ([]TableNode, int) {
	if p == nil {
		return nil, 0
	}

	var (
		out     []TableNode
		dropped int
	)

	for i, s := range p.Stages {
		if j, ok := p.byID[s.ID]; ok && j != i {
			// A repeated ID: FromJob keeps the first and drops the rest, but a
			// plan built otherwise may hold both; the layout draws the last.
			continue
		}

		names := stageTables(s)
		rec := int64(-1)

		if r, ok := p.TableRecords(s); ok {
			rec = r
		}

		for _, name := range names {
			if len(out) >= MaxTableNodes {
				dropped++

				continue
			}

			out = append(out, TableNode{Name: name, Stage: s.ID, Records: rec, Estimate: rec >= 0 && p.readsStages(s)})
		}
	}

	return out, dropped
}

// stageTables are the distinct tables stage s reads, in step order.
func stageTables(s Stage) []string {
	var out []string

	for _, step := range s.Steps {
		if step.Kind != "READ" {
			continue
		}

		for _, sub := range step.Substeps {
			src, ok := strings.CutPrefix(strings.TrimSpace(sub), "FROM ")
			if !ok {
				continue
			}

			src = strings.TrimSpace(src)
			if IsTable(src) && !slices.Contains(out, src) {
				out = append(out, src)
			}

			break
		}
	}

	return out
}

// TableRecords is the records stage s reads from its table, when it
// reads exactly one: its records read less what its input stages in the
// plan wrote, when that is not negative.
func (p *Plan) TableRecords(s Stage) (int64, bool) {
	if len(stageTables(s)) != 1 {
		return 0, false
	}

	n := s.RecordsRead

	for _, in := range s.Inputs {
		if st, ok := p.Stage(in); ok {
			n -= st.RecordsWritten
		}
	}

	if n < 0 {
		return 0, false
	}

	return n, true
}
