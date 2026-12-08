package picker

import (
	"cmp"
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

func tableRefKey(project, dataset, table string) catalog.TableRef {
	return catalog.TableRef{
		Project: strings.ToLower(project),
		Dataset: strings.ToLower(dataset),
		Table:   strings.ToLower(table),
	}
}

func catalogHit(obj catalog.SearchHit) Hit {
	key := Key{
		Source:  Catalog,
		Kind:    obj.Kind,
		Project: strings.ToLower(obj.Project),
		Dataset: strings.ToLower(obj.Dataset),
		Name:    strings.ToLower(obj.Name),
	}
	return Hit{Key: key, Object: obj, Title: obj.Name, Place: strings.TrimSuffix(obj.Project+"."+obj.Dataset, "."), Detail: string(obj.Kind) + " · " + strings.TrimSuffix(obj.Project+"."+obj.Dataset, ".")}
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
	if remaining < 0 {
		return tableText{}, false
	}
	obj := catalog.SearchHit{Kind: catalog.SearchKindTable, Project: m.Ref.Project, Dataset: m.Ref.Dataset, Name: m.Ref.Table, TableType: m.Type, FriendlyName: m.FriendlyName}
	text := projection{remaining: remaining}
	if m.FriendlyName != "" || m.Description != "" {
		var ok bool
		switch {
		case m.FriendlyName != "" && m.Description != "":
			ok = text.field("description", m.FriendlyName, " ", m.Description)
		case m.FriendlyName != "":
			ok = text.field("description", m.FriendlyName)
		default:
			ok = text.field("description", m.Description)
		}
		if !ok {
			return tableText{}, false
		}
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

func (s *Session) searchCatalog(ctx context.Context, m *matcher, out *sendHits) error {
	if s.catalog == nil {
		return nil
	}
	if m.Prompt != "" && (m.Mode == All || m.Mode == Names) {
		if err := s.searchCatalogNames(ctx, m, out); err != nil {
			return err
		}
	}
	if m.Prompt == "" || m.Mode == Names {
		return nil
	}
	return s.searchFields(ctx, m, out)
}

func (s *Session) searchCatalogNames(ctx context.Context, m *matcher, out *sendHits) error {
	nm := m
	if cleaned := strings.ReplaceAll(m.Prompt, "`", ""); cleaned != m.Prompt {
		if sub, err := compile(Request{Prompt: cleaned, Mode: Names}); err == nil {
			nm = &sub
		}
	}
	req := catalog.SearchRequest{Query: m.Prompt, Limit: resultLimit, LocalOnly: true}
	if m.TableObjectsOnly {
		req.Kinds = []catalog.SearchObjectKind{catalog.SearchKindTable, catalog.SearchKindShardGroup, catalog.SearchKindDataset, catalog.SearchKindModel}
	}
	res := s.catalog.Names(ctx, req)
	for i, obj := range res.Hits {
		h := catalogHit(obj)
		h.Score = max(catalogNameScore(nm, obj), 3000-i)
		out.add(h)
	}
	if res.Truncated {
		out.flush("Catalog name matches limited")
	}
	return res.Err
}

func catalogNameScore(nm *matcher, obj catalog.SearchHit) int {
	score := nm.nameScore(obj.Name)
	if obj.Dataset != "" {
		score = max(score, nm.nameScore(obj.Dataset+"."+obj.Name))
	}
	if obj.Project == "" {
		return score
	}
	if obj.Dataset != "" {
		return max(score, nm.nameScore(obj.Project+"."+obj.Dataset+"."+obj.Name))
	}
	if obj.Project != obj.Name {
		return max(score, nm.nameScore(obj.Project+"."+obj.Name))
	}
	return score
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
		tableName := t.hit.Name
		if t.hit.NewestShard != "" {
			tableName = t.hit.NewestShard
		}
		c.index[tableRefKey(t.hit.Project, t.hit.Dataset, tableName)] = len(c.tables)
		c.tables = append(c.tables, t)
	}
	c.done, c.partial, c.err = done, partial, err
	close(c.changed)
	c.changed = make(chan struct{})
}

type shardKey struct {
	project, dataset, prefix string
}

type shardGroup struct {
	key    shardKey
	prefix string
	newest string
	count  int
	text   tableText
	cost   int
}

func dateShardPrefix(name string, tableType catalog.TableType) string {
	if tableType != "" && tableType != catalog.TableTypeTable {
		return ""
	}
	n := len(name)
	if n <= 9 || name[n-9] != '_' {
		return ""
	}
	s := name[n-8:]
	for i := range 8 {
		if s[i] < '0' || s[i] > '9' {
			return ""
		}
	}
	mm := int(s[4]-'0')*10 + int(s[5]-'0')
	dd := int(s[6]-'0')*10 + int(s[7]-'0')
	if mm < 1 || mm > 12 || dd < 1 || dd > 31 {
		return ""
	}
	return name[:n-8]
}

type fieldIndexer struct {
	cache   *fieldCache
	left    int
	batch   []tableText
	first   bool
	skipped bool
	shards  map[shardKey]*shardGroup
}

func (f *fieldIndexer) visit(meta *catalog.TableMeta) bool {
	overhead := len(meta.Ref.Project) + len(meta.Ref.Dataset) + len(meta.Ref.Table) + 256
	if prefix := dateShardPrefix(meta.Ref.Table, meta.Type); prefix != "" {
		return f.visitShard(meta, prefix, overhead)
	}
	if f.left <= 0 {
		return false
	}
	t, ok := projectTable(meta, f.left-overhead)
	if !ok {
		f.skipped = true
		return f.left > 0
	}
	f.left -= len(t.fields) + overhead
	f.batch = append(f.batch, t)
	if f.first || len(f.batch) == 32 {
		f.cache.publish(f.batch, false, false, nil)
		f.batch = nil
		f.first = false
	}
	return true
}

func (f *fieldIndexer) visitShard(meta *catalog.TableMeta, prefix string, overhead int) bool {
	sk := shardKey{
		project: strings.ToLower(meta.Ref.Project),
		dataset: strings.ToLower(meta.Ref.Dataset),
		prefix:  strings.ToLower(prefix),
	}
	g, exists := f.shards[sk]
	if exists && meta.Ref.Table[len(meta.Ref.Table)-8:] <= g.newest[len(g.newest)-8:] {
		g.count++
		return true
	}
	if f.left <= 0 {
		return false
	}
	avail := f.left
	if exists {
		avail += g.cost
	}
	t, ok := projectTable(meta, avail-overhead)
	if !ok {
		f.skipped = true
		if exists {
			g.count++
		}
		return f.left > 0
	}
	cost := len(t.fields) + overhead
	f.left = avail - cost
	if !exists {
		f.shards[sk] = &shardGroup{key: sk, prefix: prefix, newest: meta.Ref.Table, count: 1, text: t, cost: cost}
		return true
	}
	g.prefix = prefix
	g.newest = meta.Ref.Table
	g.count++
	g.text = t
	g.cost = cost
	return true
}

func (f *fieldIndexer) appendShards() {
	if len(f.shards) == 0 {
		return
	}
	groups := make([]*shardGroup, 0, len(f.shards))
	for _, g := range f.shards {
		groups = append(groups, g)
	}
	slices.SortFunc(groups, func(a, b *shardGroup) int {
		return cmp.Or(
			cmp.Compare(a.key.project, b.key.project),
			cmp.Compare(a.key.dataset, b.key.dataset),
			cmp.Compare(a.key.prefix, b.key.prefix),
		)
	})
	for _, g := range groups {
		if g.count > 1 {
			g.text.hit.Kind = catalog.SearchKindShardGroup
			g.text.hit.Name = g.prefix
			g.text.hit.NewestShard = g.newest
			g.text.hit.ShardCount = g.count
		}
		f.batch = append(f.batch, g.text)
	}
}

func (s *Session) indexFields() {
	idx := &fieldIndexer{
		cache:  &s.fields,
		left:   metadataBudget,
		first:  true,
		shards: make(map[shardKey]*shardGroup),
	}
	partial, err := s.catalog.WalkMetadata(s.ctx, idx.visit)
	idx.appendShards()
	s.fields.publish(idx.batch, true, partial || idx.skipped, err)
}

func (s *Session) searchFields(ctx context.Context, m *matcher, out *sendHits) error {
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
			t := &tables[i]
			if span, ok := m.locateLines(ctx, t.fields); ok {
				h := catalogHit(t.hit)
				h.Field = MetadataField
				out.add(fillMatchedLine(t.fields, h, span))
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
	ref := tableRefKey(h.Object.Project, h.Object.Dataset, h.Object.Name)
	if ref.Project == "" {
		ref = tableRefKey(h.Key.Project, h.Key.Dataset, h.Key.Name)
	}
	if h.Object.NewestShard != "" {
		ref.Table = strings.ToLower(h.Object.NewestShard)
	}
	if h.Field == MetadataField {
		c := &s.fields
		c.mu.Lock()
		i, ok := c.index[ref]
		if ok {
			body := c.tables[i].fields
			c.mu.Unlock()
			return previewMemory(ctx, body, h)
		}
		c.mu.Unlock()
	}
	// A name hit already contains enough information for an immediate preview.
	// Opening a preview must not start a library-wide metadata scan.
	fullName := h.Object.Project + "." + h.Object.Dataset + "." + h.Object.Name
	if h.Object.NewestShard != "" {
		fullName = h.Object.Project + "." + h.Object.Dataset + "." + h.Object.NewestShard
	}
	if h.Object.Project == "" {
		fullName = ref.FullName()
	}
	return previewSummary(fullName, string(h.Object.TableType), h.Object.FriendlyName, h.Object.Location), nil
}
