package app

import (
	"context"
	"errors"
	"hash/fnv"
	"log/slog"
	"strconv"
	"sync"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/plan"
	"github.com/paulourio/bqui/internal/sqlmap"
)

// StatementSQL is the SQL a job's plan belongs to: for a script's child
// job, the statement's own text (its leaf stack frame), else the job's
// query. "" when the job has neither.
func StatementSQL(j *bigquery.Job) string {
	if j == nil {
		return ""
	}

	return statementText(j.Statistics, j.Configuration)
}

// statementText prefers a child job's leaf stack frame (this statement)
// over the configured query (the whole script for a child job).
func statementText(st *bigquery.JobStatistics, cfg *bigquery.JobConfiguration) string {
	if st != nil {
		if s := st.ScriptStatistics; s != nil && len(s.StackFrames) > 0 && s.StackFrames[0] != nil && s.StackFrames[0].Text != "" {
			return s.StackFrames[0].Text
		}
	}

	if cfg != nil && cfg.Query != nil {
		return cfg.Query.Query
	}

	return ""
}

// PlanKey fingerprints what a plan's mapping depends on (stages, their
// steps and substeps), so a running job's repeated polls map again only
// when the plan changed.
func PlanKey(p *plan.Plan) uint64 {
	if p == nil {
		return 0
	}

	h := fnv.New64a()

	for _, s := range p.Stages {
		_, _ = h.Write([]byte(strconv.FormatInt(s.ID, 10) + "\x00"))

		for _, st := range s.Steps {
			_, _ = h.Write([]byte(st.Kind + "\x01"))

			for _, sub := range st.Substeps {
				_, _ = h.Write([]byte(sub + "\x02"))
			}
		}
	}

	return h.Sum64()
}

// Bounds of the SQL mapper.
const (
	// MapTimeout bounds one mapping; past it the stage boxes are off.
	MapTimeout = 5 * time.Second
	// MaxMappedDocs is how many statement indexes the mapper keeps, least
	// recently used first out.
	MaxMappedDocs = 4
)

// NoteTimeout is the statement pane's note when mapping ran out of time.
const NoteTimeout = "Boxes are off: matching the plan took over 5 s."

// SQLMapper maps statements to their plans' stages on one worker
// goroutine, off the main thread. Only the latest request counts: a newer
// one replaces a waiting one, and an older result is dropped.
type SQLMapper struct {
	post    func(func()) // runs a result's callback on the main thread
	log     *slog.Logger
	timeout time.Duration

	mu      sync.Mutex
	gen     uint64
	pending *mapRequest
	running bool
	docs    []mappedDoc // most recent last
	indexed int         // Index calls, for tests
}

type mapRequest struct {
	gen  uint64
	sql  string
	p    *plan.Plan
	done func(*sqlmap.Map)
}

type mappedDoc struct {
	sql string
	doc *sqlmap.Doc
	err error
}

// NewSQLMapper returns a mapper that posts results through post (nil:
// call them on the worker) and logs to log (nil: the default logger).
func NewSQLMapper(post func(func()), log *slog.Logger) *SQLMapper {
	if post == nil {
		post = func(f func()) { f() }
	}

	if log == nil {
		log = slog.Default()
	}

	return &SQLMapper{post: post, log: log, timeout: MapTimeout}
}

// Map maps p's stages over sql and calls done with the result through
// post, unless a later Map or Cancel came first.
func (m *SQLMapper) Map(sql string, p *plan.Plan, done func(*sqlmap.Map)) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.gen++
	m.pending = &mapRequest{gen: m.gen, sql: sql, p: p, done: done}

	if !m.running {
		m.running = true

		go m.work()
	}
}

// Cancel drops the waiting request and any result still to come.
func (m *SQLMapper) Cancel() {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.gen++
	m.pending = nil
}

// work serves requests until none waits.
func (m *SQLMapper) work() {
	for {
		m.mu.Lock()
		req := m.pending
		m.pending = nil

		if req == nil {
			m.running = false
			m.mu.Unlock()

			return
		}

		m.mu.Unlock()

		res := m.run(req)

		m.post(func() {
			if m.current(req.gen) {
				req.done(res)
			}
		})
	}
}

func (m *SQLMapper) current(gen uint64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	return gen == m.gen
}

// run indexes (or reuses the index of) the statement and maps the plan.
func (m *SQLMapper) run(req *mapRequest) *sqlmap.Map {
	d, err := m.doc(req.sql)
	if err != nil {
		return &sqlmap.Map{Note: sqlmap.NoteFor(err)}
	}

	ctx, cancel := context.WithTimeout(context.Background(), m.timeout)
	defer cancel()

	res, err := d.MapPlan(ctx, req.p)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			m.log.Warn("statement boxes: mapping the plan timed out", "limit", m.timeout, "sql_bytes", len(req.sql))
		}

		return &sqlmap.Map{Note: NoteTimeout}
	}

	return res
}

// doc returns the statement's index from the cache, or builds it.
func (m *SQLMapper) doc(sql string) (*sqlmap.Doc, error) {
	m.mu.Lock()
	for i, e := range m.docs {
		if e.sql == sql {
			m.docs = append(append(m.docs[:i:i], m.docs[i+1:]...), e)
			m.mu.Unlock()

			return e.doc, e.err
		}
	}
	m.mu.Unlock()

	d, err := sqlmap.Index(sql)

	m.mu.Lock()
	defer m.mu.Unlock()

	m.indexed++
	m.docs = append(m.docs, mappedDoc{sql: sql, doc: d, err: err})

	if len(m.docs) > MaxMappedDocs {
		m.docs = m.docs[len(m.docs)-MaxMappedDocs:]
	}

	return d, err
}
