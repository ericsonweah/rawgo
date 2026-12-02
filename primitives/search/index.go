package search

import (
	"cmp"
	"context"
	"maps"
	"math"
	"slices"
	"strings"
	"sync"
	"time"
)

// Document represents an indexable record with full-text fields, categorical facets,
// numeric attributes, and arbitrary stored metadata.
type Document struct {
	ID      string              `json:"id"`
	Fields  map[string]string   `json:"fields,omitempty"`
	Facets  map[string][]string `json:"facets,omitempty"`
	Numbers map[string]float64  `json:"numbers,omitempty"`
	Stored  map[string]any      `json:"stored,omitempty"`
}

// Options configures an in-memory or durable full-text search Engine.
type Options struct {
	Analyzer                AnalyzerConfig
	K1                      float64            // Okapi BM25 term-frequency saturation (default 1.2)
	B                       float64            // Okapi BM25 field-length normalization (default 0.75)
	FieldBoosts             map[string]float64 // Optional per-field BM25F weights (default title=3.0, summary=1.5, tags=2.0, body=1.0)
	DefaultHighlightFields  []string           // Fields highlighted when SearchRequest.HighlightFields is empty
	AutoCompactWALThreshold int                // Durable mode: compact WAL after N operations (default 500)
}

// TermFilter restricts results to documents matching at least one categorical facet value on Field.
type TermFilter struct {
	Field  string   `json:"field"`
	Values []string `json:"values"`
}

// NumericRangeFilter restricts results to documents whose Numbers[Field] lies within [Min, Max].
type NumericRangeFilter struct {
	Field string   `json:"field"`
	Min   *float64 `json:"min,omitempty"`
	Max   *float64 `json:"max,omitempty"`
}

// FacetRequest requests bucket counts for a categorical facet field across all matching documents.
type FacetRequest struct {
	Field string `json:"field"`
	Limit int    `json:"limit,omitempty"`
}

// FacetBucket reports one categorical value and its exact matching document count.
type FacetBucket struct {
	Value string `json:"value"`
	Count int    `json:"count"`
}

// SearchRequest specifies a full-text query, structured filters, facet aggregations, highlighting, and pagination.
type SearchRequest struct {
	Query           string               `json:"query,omitempty"`
	ParsedQuery     *Query               `json:"-"`
	TermFilters     []TermFilter         `json:"term_filters,omitempty"`
	NumericFilters  []NumericRangeFilter `json:"numeric_filters,omitempty"`
	Facets          []FacetRequest       `json:"facets,omitempty"`
	HighlightFields []string             `json:"highlight_fields,omitempty"`
	SnippetBytes    int                  `json:"snippet_bytes,omitempty"`
	Offset          int                  `json:"offset,omitempty"`
	Limit           int                  `json:"limit,omitempty"`
}

// SearchHit represents a ranked document match with BM25F score and XSS-safe `<mark>` highlights.
type SearchHit struct {
	ID           string            `json:"id"`
	Score        float64           `json:"score"`
	Shard        int               `json:"shard,omitempty"`
	OriginNodeID string            `json:"origin_node_id,omitempty"`
	Document     Document          `json:"document"`
	Highlights   map[string]string `json:"highlights,omitempty"`
}

// SearchResult contains paginated SearchHits, total unpaginated count, facet buckets, and execution latency.
type SearchResult struct {
	Total    int                      `json:"total"`
	Offset   int                      `json:"offset"`
	Limit    int                      `json:"limit"`
	Hits     []SearchHit              `json:"hits"`
	Facets   map[string][]FacetBucket `json:"facets,omitempty"`
	Duration time.Duration            `json:"duration"`
}

// IndexStats reports live inverted-index and durable WAL metrics.
type IndexStats struct {
	Documents        int   `json:"documents"`
	UniqueTerms      int   `json:"unique_terms"`
	Durable          bool  `json:"durable"`
	WALRecords       int   `json:"wal_records"`
	TornTailRepaired int64 `json:"torn_tail_repaired"`
}

type fieldPosting struct {
	tf        int
	positions []int
}

type indexedDoc struct {
	doc         Document
	fieldLens   map[string]int
	termFields  map[string]map[string]fieldPosting // term -> field -> posting
	facetLookup map[string]map[string]struct{}
}

// Engine is a concurrency-safe Okapi BM25F full-text search index.
type Engine struct {
	mu          sync.RWMutex
	closed      bool
	opts        Options
	analyzer    *Analyzer
	store       *durableStore
	docs        map[string]*indexedDoc
	postings    map[string]map[string]map[string]fieldPosting // term -> docID -> field -> posting
	fieldTotals map[string]int64                              // field -> sum of token lengths across all docs
	fieldCounts map[string]int                                // field -> number of docs having field
	nodeID      string
	seq         uint64
	shardCfg    ShardConfig
	versions    map[string]DocVersion
	tombstones  map[string]DocVersion
	watermarks  map[string]uint64
	replHub     *SearchReplicationHub
}

func normalizeOptions(opts Options) Options {
	if strings.TrimSpace(opts.Analyzer.Language) == "" && !opts.Analyzer.ASCIIFold {
		opts.Analyzer = DefaultAnalyzerConfig()
	}
	if opts.K1 <= 0 {
		opts.K1 = 1.2
	}
	if opts.B < 0 || opts.B > 1 {
		opts.B = 0.75
	}
	if len(opts.FieldBoosts) == 0 {
		opts.FieldBoosts = map[string]float64{
			"title":   3.0,
			"tags":    2.0,
			"summary": 1.5,
			"body":    1.0,
		}
	}
	if opts.AutoCompactWALThreshold <= 0 {
		opts.AutoCompactWALThreshold = 500
	}
	return opts
}

// NewEngine creates an in-memory concurrency-safe full-text search Engine with optional Options.
func NewEngine(opts ...Options) *Engine {
	var o Options
	if len(opts) > 0 {
		o = opts[0]
	}
	return NewMemory(o)
}

// NewMemory creates an in-memory concurrency-safe full-text search Engine.
func NewMemory(opts Options) *Engine {
	norm := normalizeOptions(opts)
	return &Engine{
		opts:        norm,
		analyzer:    NewAnalyzer(norm.Analyzer),
		docs:        make(map[string]*indexedDoc),
		postings:    make(map[string]map[string]map[string]fieldPosting),
		fieldTotals: make(map[string]int64),
		fieldCounts: make(map[string]int),
		nodeID:      "node-local",
		shardCfg:    ShardConfig{TotalShards: 1, ReplicaAll: true},
		versions:    make(map[string]DocVersion),
		tombstones:  make(map[string]DocVersion),
		watermarks:  make(map[string]uint64),
		replHub:     newSearchReplicationHub(512),
	}
}

// Open opens or creates a durable directory-backed full-text search Engine with single-writer locking,
// CRC32-framed WAL replay, and atomic snapshot compaction.
func Open(dir string, opts Options) (*Engine, error) {
	ds, recoveredDocs, err := openDurableStore(dir)
	if err != nil {
		return nil, err
	}
	eng := NewMemory(opts)
	eng.store = ds
	now := time.Now().UnixNano()
	for _, d := range recoveredDocs {
		eng.seq++
		cloned := cloneDocument(d)
		eng.applyUpsertLocked(cloned)
		eng.versions[cloned.ID] = DocVersion{
			Clock:             eng.seq,
			UpdatedAtUnixNano: now,
			OriginNodeID:      eng.nodeID,
			Shard:             ShardForID(cloned.ID, eng.shardCfg.TotalShards),
		}
		eng.watermarks[eng.nodeID] = eng.seq
	}
	return eng, nil
}

// Index inserts or updates a single Document in the index.
func (e *Engine) Index(ctx context.Context, doc Document) error {
	return e.BatchIndex(ctx, []Document{doc})
}

// BatchIndex atomically indexes a batch of Documents.
func (e *Engine) BatchIndex(ctx context.Context, docs []Document) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, d := range docs {
		if strings.TrimSpace(d.ID) == "" {
			return ErrEmptyDocumentID
		}
	}

	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return ErrIndexClosed
	}

	if e.store != nil && len(docs) > 0 {
		entries := make([]walEntry, 0, len(docs))
		for _, d := range docs {
			cloned := cloneDocument(d)
			entries = append(entries, walEntry{Op: walOpUpsert, Doc: &cloned})
		}
		if err := e.store.appendEntries(entries); err != nil {
			e.mu.Unlock()
			return err
		}
	}

	now := time.Now().UnixNano()
	deltas := make([]SearchReplicationDelta, 0, len(docs))
	for _, d := range docs {
		cloned := cloneDocument(d)
		e.applyUpsertLocked(cloned)
		e.seq++
		shard := ShardForID(cloned.ID, e.shardCfg.TotalShards)
		ver := DocVersion{
			Clock:             e.seq,
			UpdatedAtUnixNano: now,
			OriginNodeID:      e.nodeID,
			Shard:             shard,
		}
		e.versions[cloned.ID] = ver
		delete(e.tombstones, cloned.ID)
		e.watermarks[e.nodeID] = e.seq
		docCopy := cloneDocument(cloned)
		delta := SearchReplicationDelta{
			OriginNodeID:      e.nodeID,
			Seq:               e.seq,
			Op:                "upsert",
			ID:                cloned.ID,
			Doc:               &docCopy,
			Shard:             shard,
			UpdatedAtUnixNano: now,
		}
		delta.Checksum = ComputeSearchDeltaChecksum(delta)
		deltas = append(deltas, delta)
	}

	if e.store != nil && e.store.walRecords >= e.opts.AutoCompactWALThreshold {
		if err := e.compactLocked(); err != nil {
			e.mu.Unlock()
			return err
		}
	}
	hub := e.replHub
	e.mu.Unlock()

	if hub != nil {
		for _, d := range deltas {
			hub.publish(ctx, d)
		}
	}
	return nil
}

// Delete removes a Document by ID (no-op if absent).
func (e *Engine) Delete(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	cleanID := strings.TrimSpace(id)
	if cleanID == "" {
		return ErrEmptyDocumentID
	}

	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return ErrIndexClosed
	}
	if _, exists := e.docs[cleanID]; !exists {
		e.mu.Unlock()
		return nil
	}
	if e.store != nil {
		if err := e.store.appendEntries([]walEntry{{Op: walOpDelete, ID: cleanID}}); err != nil {
			e.mu.Unlock()
			return err
		}
	}
	e.applyDeleteLocked(cleanID)
	e.seq++
	now := time.Now().UnixNano()
	shard := ShardForID(cleanID, e.shardCfg.TotalShards)
	delete(e.versions, cleanID)
	e.tombstones[cleanID] = DocVersion{
		Clock:             e.seq,
		UpdatedAtUnixNano: now,
		OriginNodeID:      e.nodeID,
		Shard:             shard,
		Removed:           true,
	}
	e.watermarks[e.nodeID] = e.seq
	delta := SearchReplicationDelta{
		OriginNodeID:      e.nodeID,
		Seq:               e.seq,
		Op:                "delete",
		ID:                cleanID,
		Shard:             shard,
		UpdatedAtUnixNano: now,
	}
	delta.Checksum = ComputeSearchDeltaChecksum(delta)
	hub := e.replHub
	e.mu.Unlock()

	if hub != nil {
		hub.publish(ctx, delta)
	}
	return nil
}

// Get returns a cloned Document by ID if present.
func (e *Engine) Get(id string) (Document, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	rec, ok := e.docs[id]
	if !ok {
		return Document{}, false
	}
	return cloneDocument(rec.doc), true
}

// Compact atomically writes a clean CRC32 snapshot and truncates the WAL (no-op in memory mode).
func (e *Engine) Compact() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return ErrIndexClosed
	}
	return e.compactLocked()
}

func (e *Engine) compactLocked() error {
	if e.store == nil {
		return nil
	}
	ids := make([]string, 0, len(e.docs))
	for id := range e.docs {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	allDocs := make([]Document, 0, len(ids))
	for _, id := range ids {
		allDocs = append(allDocs, cloneDocument(e.docs[id].doc))
	}
	return e.store.compactSnapshot(allDocs)
}

// Stats returns live document, vocabulary, and WAL metrics.
func (e *Engine) Stats() IndexStats {
	e.mu.RLock()
	defer e.mu.RUnlock()
	st := IndexStats{
		Documents:   len(e.docs),
		UniqueTerms: len(e.postings),
		Durable:     e.store != nil,
	}
	if e.store != nil {
		st.WALRecords = e.store.walRecords
		st.TornTailRepaired = e.store.tornTailRepaired
	}
	return st
}

// Close flushes durable state and releases any OS directory lock.
func (e *Engine) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil
	}
	e.closed = true
	return e.store.close()
}

func (e *Engine) applyUpsertLocked(doc Document) {
	if _, exists := e.docs[doc.ID]; exists {
		e.applyDeleteLocked(doc.ID)
	}

	fieldLens := make(map[string]int, len(doc.Fields))
	termFields := make(map[string]map[string]fieldPosting)

	for field, rawText := range doc.Fields {
		toks := e.analyzer.Analyze(rawText)
		fieldLens[field] = len(toks)
		e.fieldTotals[field] += int64(len(toks))
		e.fieldCounts[field]++

		for _, tok := range toks {
			byField := termFields[tok.Term]
			if byField == nil {
				byField = make(map[string]fieldPosting)
				termFields[tok.Term] = byField
			}
			fp := byField[field]
			fp.tf++
			fp.positions = append(fp.positions, tok.Position)
			byField[field] = fp
		}
	}

	facetLookup := make(map[string]map[string]struct{}, len(doc.Facets))
	for fk, vals := range doc.Facets {
		set := make(map[string]struct{}, len(vals))
		for _, v := range vals {
			clean := strings.TrimSpace(v)
			if clean != "" {
				set[clean] = struct{}{}
			}
		}
		facetLookup[fk] = set
	}

	rec := &indexedDoc{
		doc:         doc,
		fieldLens:   fieldLens,
		termFields:  termFields,
		facetLookup: facetLookup,
	}
	e.docs[doc.ID] = rec

	for term, byField := range termFields {
		byDoc := e.postings[term]
		if byDoc == nil {
			byDoc = make(map[string]map[string]fieldPosting)
			e.postings[term] = byDoc
		}
		byDoc[doc.ID] = byField
	}
}

func (e *Engine) applyDeleteLocked(id string) {
	rec, exists := e.docs[id]
	if !exists {
		return
	}
	for field, length := range rec.fieldLens {
		e.fieldTotals[field] -= int64(length)
		e.fieldCounts[field]--
		if e.fieldCounts[field] <= 0 {
			delete(e.fieldTotals, field)
			delete(e.fieldCounts, field)
		}
	}
	for term := range rec.termFields {
		if byDoc, ok := e.postings[term]; ok {
			delete(byDoc, id)
			if len(byDoc) == 0 {
				delete(e.postings, term)
			}
		}
	}
	delete(e.docs, id)
}

// Search executes a BM25F-ranked full-text query with structured filters, facets, and XSS-safe highlights.
func (e *Engine) Search(ctx context.Context, req SearchRequest) (*SearchResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	start := time.Now()

	q := req.ParsedQuery
	if q == nil {
		var err error
		q, err = ParseQuery(req.Query)
		if err != nil {
			return nil, err
		}
	} else if len(q.Clauses) > MaxQueryClauses {
		return nil, ErrInvalidQuery
	}

	limit := req.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 500 {
		limit = 500
	}
	offset := max(0, req.Offset)

	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.closed {
		return nil, ErrIndexClosed
	}

	totalDocs := len(e.docs)
	if totalDocs == 0 {
		return &SearchResult{
			Offset:   offset,
			Limit:    limit,
			Hits:     []SearchHit{},
			Duration: time.Since(start),
		}, nil
	}

	highlightTerms := make(map[string]struct{})
	var highlightPrefixes []string

	// Evaluate clauses with rarest-first OccurMust ordering and immediate 0-doc short-circuiting.
	type preparedMust struct {
		cl       QueryClause
		normTerm string
		df       int
	}
	var mustStack [16]preparedMust
	mustClauses := mustStack[:0]
	hasPositiveClause := false
	shortCircuitEmpty := false

	for _, cl := range q.Clauses {
		if cl.Occur != OccurMustNot {
			hasPositiveClause = true
		}
		if cl.Occur != OccurMust {
			continue
		}
		switch cl.Kind {
		case ClauseTerm:
			nt := e.analyzer.NormalizeTerm(cl.Term, true)
			if nt == "" {
				shortCircuitEmpty = true
				break
			}
			byDoc := e.postings[nt]
			if len(byDoc) == 0 {
				shortCircuitEmpty = true
				break
			}
			if cl.Field != "" {
				// Still exact DF upper bound; may filter further on field evaluation.
			}
			mustClauses = append(mustClauses, preparedMust{cl: cl, normTerm: nt, df: len(byDoc)})
		case ClausePhrase:
			phraseToks := e.analyzer.Analyze(strings.Join(cl.Phrase, " "))
			if len(phraseToks) == 0 {
				shortCircuitEmpty = true
				break
			}
			anchorDF := len(e.postings[phraseToks[0].Term])
			if anchorDF == 0 {
				shortCircuitEmpty = true
				break
			}
			mustClauses = append(mustClauses, preparedMust{cl: cl, df: anchorDF})
		default:
			mustClauses = append(mustClauses, preparedMust{cl: cl, df: totalDocs + 1})
		}
		if shortCircuitEmpty {
			break
		}
	}

	type scoredCandidate struct {
		id    string
		score float64
		rec   *indexedDoc
	}
	var candidates []scoredCandidate

	if !shortCircuitEmpty {
		mustCount := len(mustClauses)
		if mustCount > 1 {
			slices.SortFunc(mustClauses, func(a, b preparedMust) int {
				return cmp.Compare(a.df, b.df)
			})
		}

		var survivingMust map[string]float64
		if mustCount > 0 {
			survivingMust = e.evaluateClauseLocked(mustClauses[0].cl, totalDocs, highlightTerms, &highlightPrefixes)
			if len(survivingMust) == 0 {
				shortCircuitEmpty = true
			}
			for idx := 1; idx < mustCount && !shortCircuitEmpty; idx++ {
				pm := mustClauses[idx]
				if pm.cl.Kind == ClauseTerm && len(survivingMust) < pm.df {
					highlightTerms[pm.normTerm] = struct{}{}
					byDoc := e.postings[pm.normTerm]
					idf := bm25IDF(totalDocs, len(byDoc))
					for docID, curScore := range survivingMust {
						sc := e.scoreDocTermEntryLocked(docID, byDoc[docID], pm.cl.Field, idf, 1.0)
						if sc <= 0 {
							delete(survivingMust, docID)
						} else {
							survivingMust[docID] = curScore + sc
						}
					}
				} else {
					matchedByDoc := e.evaluateClauseLocked(pm.cl, totalDocs, highlightTerms, &highlightPrefixes)
					for docID, curScore := range survivingMust {
						if sc, ok := matchedByDoc[docID]; ok {
							survivingMust[docID] = curScore + sc
						} else {
							delete(survivingMust, docID)
						}
					}
				}
				if len(survivingMust) == 0 {
					shortCircuitEmpty = true
				}
			}
		}

		if !shortCircuitEmpty {
			excludedDocs := make(map[string]struct{})
			var shouldScores map[string]float64
			if mustCount == 0 && hasPositiveClause {
				shouldScores = make(map[string]float64)
			}

			for _, cl := range q.Clauses {
				if cl.Occur == OccurMust {
					continue
				}
				switch cl.Occur {
				case OccurMustNot:
					matchedByDoc := e.evaluateClauseLocked(cl, totalDocs, highlightTerms, &highlightPrefixes)
					if mustCount > 0 {
						for docID := range matchedByDoc {
							delete(survivingMust, docID)
						}
						if len(survivingMust) == 0 {
							shortCircuitEmpty = true
						}
					} else {
						for docID := range matchedByDoc {
							excludedDocs[docID] = struct{}{}
						}
					}
				case OccurShould:
					if mustCount > 0 && cl.Kind == ClauseTerm {
						nt := e.analyzer.NormalizeTerm(cl.Term, true)
						if nt != "" {
							highlightTerms[nt] = struct{}{}
							if byDoc := e.postings[nt]; len(byDoc) > 0 {
								idf := bm25IDF(totalDocs, len(byDoc))
								if len(survivingMust) < len(byDoc) {
									for docID := range survivingMust {
										if sc := e.scoreDocTermEntryLocked(docID, byDoc[docID], cl.Field, idf, 1.0); sc > 0 {
											survivingMust[docID] += sc
										}
									}
								} else {
									for docID, byField := range byDoc {
										if _, ok := survivingMust[docID]; ok {
											if sc := e.scoreDocTermEntryLocked(docID, byField, cl.Field, idf, 1.0); sc > 0 {
												survivingMust[docID] += sc
											}
										}
									}
								}
							}
						}
						continue
					}
					matchedByDoc := e.evaluateClauseLocked(cl, totalDocs, highlightTerms, &highlightPrefixes)
					if mustCount > 0 {
						for docID, sc := range matchedByDoc {
							if _, ok := survivingMust[docID]; ok {
								survivingMust[docID] += sc
							}
						}
					} else {
						for docID, sc := range matchedByDoc {
							shouldScores[docID] += sc
						}
					}
				}
				if shortCircuitEmpty {
					break
				}
			}

			if !shortCircuitEmpty {
				if !hasPositiveClause {
					for id, rec := range e.docs {
						if _, excluded := excludedDocs[id]; excluded {
							continue
						}
						if !matchesFilters(rec, req.TermFilters, req.NumericFilters) {
							continue
						}
						candidates = append(candidates, scoredCandidate{id: id, score: 1.0, rec: rec})
					}
				} else if mustCount > 0 {
					candidates = make([]scoredCandidate, 0, len(survivingMust))
					for id, sc := range survivingMust {
						rec := e.docs[id]
						if rec == nil || !matchesFilters(rec, req.TermFilters, req.NumericFilters) {
							continue
						}
						candidates = append(candidates, scoredCandidate{id: id, score: sc, rec: rec})
					}
				} else {
					candidates = make([]scoredCandidate, 0, len(shouldScores))
					for id, sc := range shouldScores {
						if _, excluded := excludedDocs[id]; excluded {
							continue
						}
						rec := e.docs[id]
						if rec == nil || !matchesFilters(rec, req.TermFilters, req.NumericFilters) {
							continue
						}
						candidates = append(candidates, scoredCandidate{id: id, score: sc, rec: rec})
					}
				}
			}
		}
	}

	// Deterministic sort: descending BM25F score, tie-break by ascending Document ID
	slices.SortFunc(candidates, func(a, b scoredCandidate) int {
		if a.score != b.score {
			if a.score > b.score {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.id, b.id)
	})

	// Compute exact facet aggregations across all matching candidates BEFORE pagination
	var facetOut map[string][]FacetBucket
	if len(req.Facets) > 0 {
		facetOut = make(map[string][]FacetBucket, len(req.Facets))
		for _, freq := range req.Facets {
			counts := make(map[string]int)
			for _, c := range candidates {
				if vals, ok := c.rec.facetLookup[freq.Field]; ok {
					for v := range vals {
						counts[v]++
					}
				}
			}
			buckets := make([]FacetBucket, 0, len(counts))
			for val, cnt := range counts {
				buckets = append(buckets, FacetBucket{Value: val, Count: cnt})
			}
			slices.SortFunc(buckets, func(a, b FacetBucket) int {
				if a.Count != b.Count {
					return cmp.Compare(b.Count, a.Count)
				}
				return cmp.Compare(a.Value, b.Value)
			})
			if freq.Limit > 0 && len(buckets) > freq.Limit {
				buckets = buckets[:freq.Limit]
			}
			facetOut[freq.Field] = buckets
		}
	}

	hlFields := req.HighlightFields
	if len(hlFields) == 0 {
		hlFields = e.opts.DefaultHighlightFields
	}

	totalMatches := len(candidates)
	var page []scoredCandidate
	if offset < totalMatches {
		end := min(totalMatches, offset+limit)
		page = candidates[offset:end]
	}

	hits := make([]SearchHit, 0, len(page))
	for _, item := range page {
		ver := e.versions[item.id]
		origin := ver.OriginNodeID
		if origin == "" && e.nodeID != "node-local" {
			origin = e.nodeID
		}
		hit := SearchHit{
			ID:           item.id,
			Score:        math.Round(item.score*1e6) / 1e6,
			Shard:        ver.Shard,
			OriginNodeID: origin,
			Document:     cloneDocument(item.rec.doc),
		}
		if len(hlFields) > 0 && (len(highlightTerms) > 0 || len(highlightPrefixes) > 0) {
			hlMap := make(map[string]string, len(hlFields))
			for _, hf := range hlFields {
				if text, ok := item.rec.doc.Fields[hf]; ok && text != "" {
					hlMap[hf] = HighlightSnippet(text, highlightTerms, highlightPrefixes, e.analyzer, req.SnippetBytes)
				}
			}
			if len(hlMap) > 0 {
				hit.Highlights = hlMap
			}
		}
		hits = append(hits, hit)
	}

	return &SearchResult{
		Total:    totalMatches,
		Offset:   offset,
		Limit:    limit,
		Hits:     hits,
		Facets:   facetOut,
		Duration: time.Since(start),
	}, nil
}

func (e *Engine) evaluateClauseLocked(cl QueryClause, totalDocs int, hlTerms map[string]struct{}, hlPrefixes *[]string) map[string]float64 {
	scores := make(map[string]float64)
	switch cl.Kind {
	case ClauseTerm:
		term := e.analyzer.NormalizeTerm(cl.Term, true)
		if term == "" {
			return scores
		}
		if cl.Occur != OccurMustNot {
			hlTerms[term] = struct{}{}
		}
		e.scoreSingleTermLocked(term, cl.Field, 1.0, totalDocs, scores)

	case ClausePrefix:
		pfx := e.analyzer.NormalizeTerm(cl.Term, false)
		if pfx == "" {
			return scores
		}
		if cl.Occur != OccurMustNot {
			*hlPrefixes = append(*hlPrefixes, pfx)
		}
		matchedTerms := 0
		for term := range e.postings {
			if strings.HasPrefix(term, pfx) {
				if cl.Occur != OccurMustNot {
					hlTerms[term] = struct{}{}
				}
				e.scoreSingleTermLocked(term, cl.Field, 0.9, totalDocs, scores)
				matchedTerms++
				if matchedTerms >= 64 {
					break
				}
			}
		}

	case ClauseFuzzy:
		rawNorm := e.analyzer.NormalizeTerm(cl.Term, false)
		stemmedNorm := e.analyzer.NormalizeTerm(cl.Term, true)
		if rawNorm == "" {
			return scores
		}
		distLimit := min(cl.FuzzyDistance, MaxFuzzyDistance)
		matchedTerms := 0
		for term := range e.postings {
			d := BoundedLevenshtein(rawNorm, term, distLimit)
			if d > distLimit && stemmedNorm != rawNorm {
				d = min(d, BoundedLevenshtein(stemmedNorm, term, distLimit))
			}
			if d <= distLimit {
				if cl.Occur != OccurMustNot {
					hlTerms[term] = struct{}{}
				}
				penalty := 1.0 / float64(1+d)
				e.scoreSingleTermLocked(term, cl.Field, penalty, totalDocs, scores)
				matchedTerms++
				if matchedTerms >= 64 {
					break
				}
			}
		}

	case ClausePhrase:
		rawPhrase := strings.Join(cl.Phrase, " ")
		phraseToks := e.analyzer.Analyze(rawPhrase)
		if len(phraseToks) == 0 {
			return scores
		}
		for _, pt := range phraseToks {
			if cl.Occur != OccurMustNot {
				hlTerms[pt.Term] = struct{}{}
			}
		}
		firstTerm := phraseToks[0].Term
		firstPostings := e.postings[firstTerm]
		if len(firstPostings) == 0 {
			return scores
		}
		df := len(firstPostings)
		idf := bm25IDF(totalDocs, df)

		for docID, byField := range firstPostings {
			rec := e.docs[docID]
			if rec == nil {
				continue
			}
			for field, firstFP := range byField {
				if cl.Field != "" && cl.Field != field {
					continue
				}
				matchCount := countPhraseMatches(rec, field, phraseToks, firstFP.positions)
				if matchCount > 0 {
					boost := e.fieldBoost(field) * float64(len(phraseToks))
					avgDL := e.avgFieldLen(field)
					dl := float64(rec.fieldLens[field])
					tfNorm := (float64(matchCount) * (e.opts.K1 + 1.0)) /
						(float64(matchCount) + e.opts.K1*(1.0-e.opts.B+e.opts.B*(dl/avgDL)))
					scores[docID] += idf * boost * tfNorm
				}
			}
		}
	}
	return scores
}

func countPhraseMatches(rec *indexedDoc, field string, phraseToks []Token, anchorPositions []int) int {
	if len(phraseToks) == 1 {
		return len(anchorPositions)
	}
	baseOffset := phraseToks[0].Position
	matches := 0
	for _, startPos := range anchorPositions {
		allPresent := true
		for k := 1; k < len(phraseToks); k++ {
			relDelta := phraseToks[k].Position - baseOffset
			targetPos := startPos + relDelta
			byField, ok := rec.termFields[phraseToks[k].Term]
			if !ok {
				allPresent = false
				break
			}
			fp, ok := byField[field]
			if !ok {
				allPresent = false
				break
			}
			if _, found := slices.BinarySearch(fp.positions, targetPos); !found {
				allPresent = false
				break
			}
		}
		if allPresent {
			matches++
		}
	}
	return matches
}

func (e *Engine) scoreDocTermEntryLocked(docID string, byField map[string]fieldPosting, restrictField string, idf, weight float64) float64 {
	if len(byField) == 0 {
		return 0
	}
	rec := e.docs[docID]
	if rec == nil {
		return 0
	}
	var docTermScore float64
	for field, fp := range byField {
		if restrictField != "" && restrictField != field {
			continue
		}
		boost := e.fieldBoost(field)
		avgDL := e.avgFieldLen(field)
		dl := float64(rec.fieldLens[field])
		tf := float64(fp.tf)
		tfNorm := (tf * (e.opts.K1 + 1.0)) / (tf + e.opts.K1*(1.0-e.opts.B+e.opts.B*(dl/avgDL)))
		docTermScore += boost * tfNorm
	}
	if docTermScore <= 0 {
		return 0
	}
	return idf * weight * docTermScore
}

func (e *Engine) scoreSingleTermLocked(term, restrictField string, weight float64, totalDocs int, out map[string]float64) {
	byDoc, ok := e.postings[term]
	if !ok || len(byDoc) == 0 {
		return
	}
	idf := bm25IDF(totalDocs, len(byDoc))
	for docID, byField := range byDoc {
		if sc := e.scoreDocTermEntryLocked(docID, byField, restrictField, idf, weight); sc > 0 {
			out[docID] += sc
		}
	}
}

func bm25IDF(totalDocs, docFreq int) float64 {
	n := float64(totalDocs)
	df := float64(docFreq)
	return math.Log(1.0 + (n-df+0.5)/(df+0.5))
}

func (e *Engine) fieldBoost(field string) float64 {
	if b, ok := e.opts.FieldBoosts[field]; ok && b > 0 {
		return b
	}
	return 1.0
}

func (e *Engine) avgFieldLen(field string) float64 {
	cnt := e.fieldCounts[field]
	if cnt <= 0 {
		return 1.0
	}
	avg := float64(e.fieldTotals[field]) / float64(cnt)
	if avg <= 0 {
		return 1.0
	}
	return avg
}

func matchesFilters(rec *indexedDoc, termFilters []TermFilter, numFilters []NumericRangeFilter) bool {
	for _, tf := range termFilters {
		if len(tf.Values) == 0 {
			continue
		}
		docVals, ok := rec.facetLookup[tf.Field]
		if !ok {
			return false
		}
		matchedAny := false
		for _, want := range tf.Values {
			if _, has := docVals[want]; has {
				matchedAny = true
				break
			}
		}
		if !matchedAny {
			return false
		}
	}
	for _, nf := range numFilters {
		val, ok := rec.doc.Numbers[nf.Field]
		if !ok {
			return false
		}
		if nf.Min != nil && val < *nf.Min {
			return false
		}
		if nf.Max != nil && val > *nf.Max {
			return false
		}
	}
	return true
}

func cloneDocument(d Document) Document {
	out := Document{ID: d.ID}
	if len(d.Fields) > 0 {
		out.Fields = maps.Clone(d.Fields)
	}
	if len(d.Facets) > 0 {
		out.Facets = make(map[string][]string, len(d.Facets))
		for k, v := range d.Facets {
			out.Facets[k] = slices.Clone(v)
		}
	}
	if len(d.Numbers) > 0 {
		out.Numbers = maps.Clone(d.Numbers)
	}
	if len(d.Stored) > 0 {
		out.Stored = maps.Clone(d.Stored)
	}
	return out
}
