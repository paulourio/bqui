package picker

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/paulourio/bqlang/catalog"
)

type tableText struct {
	hit    catalog.SearchHit
	fields string
}

const metadataBudget = 32 << 20

func catalogHit(obj catalog.SearchHit) Hit {
	key := Key{Source: Catalog, Kind: obj.Kind, Project: obj.Project, Dataset: obj.Dataset, Name: obj.Name}
	return Hit{Key: key, Object: obj, Title: obj.Name, Detail: string(obj.Kind) + " · " + strings.TrimSuffix(obj.Project+"."+obj.Dataset, ".")}
}

// projection prefixes each line with its owner, including continuation lines
// in user-supplied descriptions and label values. Prefixes share the byte cap.
type projection struct {
	body      strings.Builder
	remaining int
}

func (p *projection) append(value string) bool {
	if len(value) > p.remaining {
		return false
	}
	p.body.WriteString(value)
	p.remaining -= len(value)
	return true
}

func (p *projection) field(path string, parts ...string) bool {
	if !p.append(path) || !p.append("  ") {
		return false
	}
	for _, part := range parts {
		for {
			line, rest, newline := strings.Cut(part, "\n")
			if !p.append(line) {
				return false
			}
			if !newline {
				break
			}
			if !p.append("\n") || !p.append(path) || !p.append("  ") {
				return false
			}
			part = rest
		}
	}
	return p.append("\n")
}

func projectTable(m *catalog.TableMeta, remaining int) (tableText, bool) {
	obj := catalog.SearchHit{Kind: catalog.SearchKindTable, Project: m.Ref.Project, Dataset: m.Ref.Dataset, Name: m.Ref.Table, TableType: m.Type, FriendlyName: m.FriendlyName}
	text := projection{remaining: remaining}
	if !text.field("description", m.FriendlyName, " ", m.Description) {
		return tableText{}, false
	}
	keys := make([]string, 0, len(m.Labels))
	for k := range m.Labels {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if !text.field("labels."+k, m.Labels[k]) {
			return tableText{}, false
		}
	}
	if !writeFields(m.Schema, "", 0, text.field) {
		return tableText{}, false
	}
	return tableText{obj, text.body.String()}, true
}

func writeFields(fields []catalog.ColumnMeta, parent string, depth int, write func(string, ...string) bool) bool {
	if depth > 64 {
		return false
	}
	for _, f := range fields {
		path := parent + f.Name
		if !write(path, f.Type, "  ", f.Description) {
			return false
		}
		if len(f.Fields) > 0 && !writeFields(f.Fields, path+".", depth+1, write) {
			return false
		}
	}
	return true
}

func (s *Session) searchCatalog(ctx context.Context, m matcher, out *sendHits) error {
	if s.catalog == nil {
		return nil
	}
	if m.Prompt != "" && (m.Mode == All || m.Mode == Names) {
		res := s.catalog.Names(ctx, catalog.SearchRequest{Query: m.Prompt, Limit: resultLimit, LocalOnly: true})
		for i, obj := range res.Hits {
			h := catalogHit(obj)
			h.Score = max(m.nameScore(obj.Name), 3000-i)
			out.add(h)
		}
		if res.Truncated {
			out.flush("Catalog name matches limited")
		}
		if res.Err != nil {
			return res.Err
		}
	}
	if m.Prompt == "" || m.Mode == Names {
		return nil
	}
	return s.searchFields(ctx, m, out)
}

// fieldCache is built once, when a request first searches metadata.
// Published entries are immutable, so readers can scan a slice outside the lock.
type fieldCache struct {
	mu            sync.Mutex
	once          sync.Once
	changed       chan struct{}
	tables        []tableText
	index         map[catalog.TableRef]int
	done, partial bool
	err           error
}

func (c *fieldCache) publish(batch []tableText, done, partial bool, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(batch) > 0 && c.index == nil {
		c.index = make(map[catalog.TableRef]int)
	}
	for _, t := range batch {
		c.index[catalog.TableRef{Project: t.hit.Project, Dataset: t.hit.Dataset, Table: t.hit.Name}] = len(c.tables)
		c.tables = append(c.tables, t)
	}
	c.done, c.partial, c.err = done, partial, err
	close(c.changed)
	c.changed = make(chan struct{})
}

func (s *Session) indexFields() {
	c := &s.fields
	left := metadataBudget
	var batch []tableText
	first := true
	partial, err := s.catalog.WalkMetadata(s.ctx, func(meta *catalog.TableMeta) bool {
		t, ok := projectTable(meta, left)
		if !ok {
			return false
		}
		left -= len(t.fields) + len(t.hit.Project) + len(t.hit.Dataset) + len(t.hit.Name) + 256
		batch = append(batch, t)
		if first || len(batch) == 32 {
			c.publish(batch, false, false, nil)
			batch = nil
			first = false
		}
		return left > 0
	})
	c.publish(batch, true, partial, err)
}

func (s *Session) searchFields(ctx context.Context, m matcher, out *sendHits) error {
	c := &s.fields
	c.once.Do(func() { s.tasks.Go(s.indexFields) })
	for i := 0; ; {
		c.mu.Lock()
		tables, next, done, partial, err := c.tables, c.changed, c.done, c.partial, c.err
		c.mu.Unlock()
		for ; i < len(tables); i++ {
			if e := ctx.Err(); e != nil {
				return e
			}
			t := tables[i]
			h := catalogHit(t.hit)
			h.Field = MetadataField
			if v, ok := m.contentMatch(ctx, t.fields, h); ok {
				out.add(v)
			}
		}
		if done {
			note := fmt.Sprintf("Metadata covers %d retained tables", i)
			if partial {
				note += " (partial)"
			}
			out.flush(note)
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-next:
		}
	}
}

func (s *Session) tablePreview(ctx context.Context, h Hit) (string, error) {
	c := &s.fields

	ref := catalog.TableRef{Project: h.Key.Project, Dataset: h.Key.Dataset, Table: h.Key.Name}
	if h.Object.NewestShard != "" {
		ref.Table = h.Object.NewestShard
	}
	c.mu.Lock()
	i, ok := c.index[ref]
	if ok {
		body := c.tables[i].fields
		c.mu.Unlock()
		return previewMemory(ctx, body, h)
	}
	c.mu.Unlock()
	// A name hit already contains enough information for an immediate preview.
	// Opening a preview must not start a library-wide metadata scan.
	return previewSummary(ref.FullName(), string(h.Object.TableType), h.Object.FriendlyName, h.Object.Location), nil
}
