package vector

import (
	"cmp"
	"context"
	"math"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	fnvOffset64 = uint64(14695981039346656037)
	fnvPrime64  = uint64(1099511628211)
)

// HNSWGraphDiagnostic summarizes the multi-layer navigable small-world graph structure of an Index.
type HNSWGraphDiagnostic struct {
	EntryNodeID     string      `json:"entry_node_id"`
	MaxLayer        int         `json:"max_layer"`
	NodeCount       int         `json:"node_count"`
	LayerNodeCounts map[int]int `json:"layer_node_counts"`
	TotalEdges      int         `json:"total_edges"`
	AvgDegreeLayer0 float64     `json:"avg_degree_layer_0"`
}

// HybridSearchRequest configures single-call Okapi BM25 + HNSW Reciprocal Rank Fusion (RRF) retrieval.
type HybridSearchRequest struct {
	Query       string            `json:"query"`
	QueryVector []float32         `json:"query_vector,omitempty"`
	TopK        int               `json:"top_k"`
	CandidateK  int               `json:"candidate_k,omitempty"`
	RRFK        float64           `json:"rrf_k,omitempty"`
	Filter      map[string]string `json:"filter,omitempty"`
	MinScore    float32           `json:"min_score,omitempty"`
}

// InspectGraph returns structural diagnostics of the HNSW graph layers and neighbor links.
func (idx *Index) InspectGraph() HNSWGraphDiagnostic {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	layerCounts := make(map[int]int)
	totalEdges := 0
	layer0Edges := 0
	for _, n := range idx.nodes {
		for l := 0; l <= n.Level && l < len(n.Links); l++ {
			layerCounts[l]++
			deg := len(n.Links[l])
			totalEdges += deg
			if l == 0 {
				layer0Edges += deg
			}
		}
	}
	avgDeg0 := 0.0
	if len(idx.nodes) > 0 {
		avgDeg0 = float64(layer0Edges) / float64(len(idx.nodes))
	}
	return HNSWGraphDiagnostic{
		EntryNodeID:     idx.entryID,
		MaxLayer:        idx.maxLayer,
		NodeCount:       len(idx.nodes),
		LayerNodeCounts: layerCounts,
		TotalEdges:      totalEdges,
		AvgDegreeLayer0: math.Round(avgDeg0*100) / 100,
	}
}

func fnvHashString(h uint64, s string) uint64 {
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= fnvPrime64
	}
	return h
}

func fnvHashBytes(h uint64, b []byte) uint64 {
	for i := 0; i < len(b); i++ {
		h ^= uint64(b[i])
		h *= fnvPrime64
	}
	return h
}

func accumHashedFeature(vec []float32, sum uint64, weight float32) {
	dim := uint64(len(vec))
	idx := int(sum % dim)
	sign := float32(1.0)
	if (sum>>32)&1 == 1 {
		sign = -1.0
	}
	vec[idx] += sign * weight
}

type tokenSpan struct {
	start int
	end   int
}

// DeterministicTextEmbedding generates an L2-normalized semantic feature-hash vector of dimension dim
// from unigrams, token bigrams, and character trigrams using zero-escape inline FNV-1a hashing.
func DeterministicTextEmbedding(text string, dim int) []float32 {
	if dim <= 0 {
		dim = 64
	}
	dst := make([]float32, dim)
	return DeterministicTextEmbeddingInto(dst, text)
}

// DeterministicTextEmbeddingInto writes an L2-normalized semantic feature-hash vector into dst
// (clearing dst first) with zero heap allocations for typical queries/passages.
func DeterministicTextEmbeddingInto(dst []float32, text string) []float32 {
	if len(dst) == 0 {
		dst = make([]float32, 64)
	} else {
		clear(dst)
	}
	if text == "" {
		return dst
	}

	var stackArena [1024]byte
	var stackSpans [128]tokenSpan
	arena, spans := tokenizeIntoArena(text, stackArena[:0], stackSpans[:0])
	if len(spans) == 0 {
		return dst
	}

	for i, sp := range spans {
		tok := arena[sp.start:sp.end]

		// 1. Unigram: "tok:" + tok
		hTok := fnvHashString(fnvOffset64, "tok:")
		hTok = fnvHashBytes(hTok, tok)
		accumHashedFeature(dst, hTok, 2.0)

		// 2. Bigram: "bi:" + tok + "_" + nextTok
		if i+1 < len(spans) {
			nextSp := spans[i+1]
			nextTok := arena[nextSp.start:nextSp.end]
			hBi := fnvHashString(fnvOffset64, "bi:")
			hBi = fnvHashBytes(hBi, tok)
			hBi ^= uint64('_')
			hBi *= fnvPrime64
			hBi = fnvHashBytes(hBi, nextTok)
			accumHashedFeature(dst, hBi, 2.5)
		}

		// 3. Character trigrams: "tri:" + tok[j:j+3]
		for j := 0; j+3 <= len(tok); j++ {
			hTri := fnvHashString(fnvOffset64, "tri:")
			hTri = fnvHashBytes(hTri, tok[j:j+3])
			accumHashedFeature(dst, hTri, 0.75)
		}
	}

	var norm float64
	for _, v := range dst {
		norm += float64(v) * float64(v)
	}
	if norm > 0 {
		inv := float32(1.0 / math.Sqrt(norm))
		for i := range dst {
			dst[i] *= inv
		}
	}
	return dst
}

func tokenizeIntoArena(s string, arena []byte, spans []tokenSpan) ([]byte, []tokenSpan) {
	tokStart := len(arena)
	flushToken := func() {
		rawTok := arena[tokStart:]
		if len(rawTok) == 0 {
			return
		}
		stemmed := stemVectorTokenBytes(rawTok)
		arena = arena[:tokStart+len(stemmed)]
		if len(stemmed) >= 2 {
			spans = append(spans, tokenSpan{start: tokStart, end: tokStart + len(stemmed)})
			tokStart = len(arena)
		} else {
			arena = arena[:tokStart]
		}
	}

	for i := 0; i < len(s); {
		b := s[i]
		if b < utf8.RuneSelf {
			if (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') {
				arena = append(arena, b)
			} else if b >= 'A' && b <= 'Z' {
				arena = append(arena, b+('a'-'A'))
			} else {
				flushToken()
			}
			i++
			continue
		}
		r, width := utf8.DecodeRuneInString(s[i:])
		i += width
		lr := unicode.ToLower(r)
		if unicode.IsLetter(lr) || unicode.IsDigit(lr) {
			arena = utf8.AppendRune(arena, lr)
		} else {
			flushToken()
		}
	}
	flushToken()
	return arena, spans
}

var stemSuffixes = [...]string{"ing", "ers", "ies", "ed", "es", "er", "ly", "s"}

func stemVectorTokenBytes(tok []byte) []byte {
	if len(tok) <= 3 {
		return tok
	}
	for _, suf := range stemSuffixes {
		slen := len(suf)
		if len(tok)-slen >= 3 && hasBytesSuffix(tok, suf) {
			if suf == "ies" {
				tok[len(tok)-3] = 'y'
				return tok[:len(tok)-2]
			}
			return tok[:len(tok)-slen]
		}
	}
	return tok
}

func hasBytesSuffix(b []byte, suf string) bool {
	if len(b) < len(suf) {
		return false
	}
	off := len(b) - len(suf)
	for i := 0; i < len(suf); i++ {
		if b[off+i] != suf[i] {
			return false
		}
	}
	return true
}

// UpsertText embeds text using DeterministicTextEmbedding at the Index's configured dimension,
// updates the in-memory BM25 lexical inverted index, and upserts the vector into the HNSW graph.
func (idx *Index) UpsertText(ctx context.Context, id, text string, metadata map[string]string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	cleanID := strings.TrimSpace(id)
	idx.mu.RLock()
	dim := idx.opts.Dimension
	idx.mu.RUnlock()
	if dim <= 0 {
		dim = 64
	}
	emb := DeterministicTextEmbedding(text, dim)
	if err := idx.Upsert(Record{
		ID:       cleanID,
		Vector:   emb,
		Metadata: metadata,
	}); err != nil {
		return err
	}
	if cleanID != "" {
		idx.mu.Lock()
		if !idx.closed {
			if idx.bm25 == nil {
				idx.bm25 = newBM25Index()
			}
			idx.bm25.upsertDoc(cleanID, text)
		}
		idx.mu.Unlock()
	}
	return nil
}

// SearchText embeds queryText using DeterministicTextEmbeddingInto and executes an HNSW approximate nearest-neighbor search.
func (idx *Index) SearchText(ctx context.Context, queryText string, topK int, filter map[string]string) ([]Hit, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	idx.mu.RLock()
	dim := idx.opts.Dimension
	idx.mu.RUnlock()
	if dim <= 0 {
		dim = 64
	}
	var stackVec [256]float32
	var emb []float32
	if dim <= len(stackVec) {
		emb = DeterministicTextEmbeddingInto(stackVec[:dim], queryText)
	} else {
		emb = DeterministicTextEmbedding(queryText, dim)
	}
	return idx.Search(SearchRequest{
		Vector: emb,
		TopK:   topK,
		Filter: filter,
	})
}

// LexicalSearchBM25 scores documents indexed via UpsertText using Okapi BM25 (k1=1.2, b=0.75)
// and optional exact metadata filtering.
func (idx *Index) LexicalSearchBM25(queryText string, topK int, filter map[string]string) []Hit {
	if topK <= 0 {
		topK = 10
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if idx.closed || idx.bm25 == nil {
		return nil
	}
	return idx.bm25.searchLocked(queryText, topK, idx.nodes, filter)
}

// HybridSearch executes single-call Okapi BM25 + HNSW dense vector retrieval fused via Reciprocal Rank Fusion (RRF).
func (idx *Index) HybridSearch(ctx context.Context, req HybridSearchRequest) ([]Hit, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	topK := req.TopK
	if topK <= 0 {
		topK = 10
	}
	candK := req.CandidateK
	if candK <= 0 {
		candK = topK * 3
		if candK < 20 {
			candK = 20
		}
	}

	idx.mu.RLock()
	if idx.closed {
		idx.mu.RUnlock()
		return nil, ErrIndexClosed
	}
	dim := idx.opts.Dimension
	var lexHits []Hit
	if idx.bm25 != nil && req.Query != "" {
		lexHits = idx.bm25.searchLocked(req.Query, candK, idx.nodes, req.Filter)
	}
	idx.mu.RUnlock()

	if dim <= 0 {
		dim = 64
	}

	var queryVec []float32
	var stackVec [256]float32
	if len(req.QueryVector) > 0 {
		queryVec = req.QueryVector
	} else if dim <= len(stackVec) {
		queryVec = DeterministicTextEmbeddingInto(stackVec[:dim], req.Query)
	} else {
		queryVec = DeterministicTextEmbedding(req.Query, dim)
	}

	vecHits, err := idx.Search(SearchRequest{
		Vector: queryVec,
		TopK:   candK,
		Filter: req.Filter,
	})
	if err != nil {
		return nil, err
	}

	lexIDs := make([]string, len(lexHits))
	for i, lh := range lexHits {
		lexIDs[i] = lh.ID
	}

	fused := HybridFuseHits(req.RRFK, lexIDs, vecHits)

	// Hydrate metadata/shard/origin on lexical-only hits and apply MinScore + TopK.
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	out := fused[:0]
	for _, h := range fused {
		if req.MinScore != 0 && h.Score < req.MinScore {
			continue
		}
		if node, ok := idx.nodes[h.ID]; ok {
			if len(h.Metadata) == 0 && len(node.Metadata) > 0 {
				h.Metadata = node.Metadata
			}
			ver := idx.versions[h.ID]
			h.Shard = ver.Shard
			if ver.OriginNodeID != "" {
				h.OriginNodeID = ver.OriginNodeID
			} else if idx.nodeID != "node-local" {
				h.OriginNodeID = idx.nodeID
			}
		}
		out = append(out, h)
		if len(out) >= topK {
			break
		}
	}
	return out, nil
}

type fusedHitAccum struct {
	score float64
	meta  map[string]string
}

// HybridFuseHits fuses a ranked list of lexical BM25 document IDs with HNSW vector Hits via Reciprocal Rank Fusion (RRF).
func HybridFuseHits(rrfK float64, lexicalIDs []string, vectorHits []Hit) []Hit {
	if rrfK <= 0 {
		rrfK = 60.0
	}
	totalCap := len(lexicalIDs) + len(vectorHits)
	if totalCap == 0 {
		return nil
	}
	scores := make(map[string]fusedHitAccum, totalCap)
	for i, id := range lexicalIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		cur := scores[id]
		cur.score += 1.0 / (rrfK + float64(i+1))
		scores[id] = cur
	}
	for i, vh := range vectorHits {
		cur := scores[vh.ID]
		cur.score += 1.0/(rrfK+float64(i+1)) + 1e-5*float64(vh.Score)
		if len(vh.Metadata) > 0 {
			cur.meta = vh.Metadata
		}
		scores[vh.ID] = cur
	}
	out := make([]Hit, 0, len(scores))
	for id, cur := range scores {
		out = append(out, Hit{
			ID:       id,
			Score:    float32(cur.score),
			Metadata: cur.meta,
		})
	}
	slices.SortFunc(out, func(a, b Hit) int {
		if a.Score != b.Score {
			if a.Score > b.Score {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return out
}

// ============================================================================
// Low-Allocation In-Memory Okapi BM25 Inverted Index
// ============================================================================

type bm25Posting struct {
	docID string
	tf    int
}

type bm25DocTerms struct {
	length int
	terms  map[string]int
}

type bm25Index struct {
	docs        map[string]bm25DocTerms
	postings    map[string][]bm25Posting
	totalTokens int
}

func newBM25Index() *bm25Index {
	return &bm25Index{
		docs:     make(map[string]bm25DocTerms),
		postings: make(map[string][]bm25Posting),
	}
}

func (b *bm25Index) removeDoc(docID string) {
	prev, exists := b.docs[docID]
	if !exists {
		return
	}
	b.totalTokens -= prev.length
	if b.totalTokens < 0 {
		b.totalTokens = 0
	}
	for term := range prev.terms {
		plist := b.postings[term]
		filtered := plist[:0]
		for _, p := range plist {
			if p.docID != docID {
				filtered = append(filtered, p)
			}
		}
		if len(filtered) == 0 {
			delete(b.postings, term)
		} else {
			b.postings[term] = filtered
		}
	}
	delete(b.docs, docID)
}

func (b *bm25Index) upsertDoc(docID, text string) {
	b.removeDoc(docID)
	tokens := tokenizeVectorText(text)
	if len(tokens) == 0 {
		return
	}
	termCounts := make(map[string]int, len(tokens))
	for _, tok := range tokens {
		termCounts[tok]++
	}
	b.docs[docID] = bm25DocTerms{
		length: len(tokens),
		terms:  termCounts,
	}
	b.totalTokens += len(tokens)
	for term, tf := range termCounts {
		b.postings[term] = append(b.postings[term], bm25Posting{docID: docID, tf: tf})
	}
}

func (b *bm25Index) searchLocked(query string, topK int, nodes map[string]*hnswNode, filter map[string]string) []Hit {
	nDocs := len(b.docs)
	if nDocs == 0 {
		return nil
	}
	var stackArena [512]byte
	var stackSpans [64]tokenSpan
	arena, spans := tokenizeIntoArena(query, stackArena[:0], stackSpans[:0])
	if len(spans) == 0 {
		return nil
	}

	avgDL := float64(b.totalTokens) / float64(nDocs)
	if avgDL <= 0 {
		avgDL = 1.0
	}
	const (
		k1 = 1.2
		bP = 0.75
	)

	docScores := make(map[string]float64, 32)
	// Deduplicate query terms on stack for typical queries.
	for i, sp := range spans {
		qTerm := string(arena[sp.start:sp.end])
		dup := false
		for j := 0; j < i; j++ {
			prev := arena[spans[j].start:spans[j].end]
			if string(prev) == qTerm {
				dup = true
				break
			}
		}
		if dup {
			continue
		}
		plist := b.postings[qTerm]
		df := len(plist)
		if df == 0 {
			continue
		}
		idf := math.Log(1.0 + (float64(nDocs-df)+0.5)/(float64(df)+0.5))
		for _, post := range plist {
			node := nodes[post.docID]
			if node == nil || !matchesFilter(node.Metadata, filter) {
				continue
			}
			dl := float64(b.docs[post.docID].length)
			tf := float64(post.tf)
			denom := tf + k1*(1.0-bP+bP*(dl/avgDL))
			docScores[post.docID] += idf * ((tf * (k1 + 1.0)) / denom)
		}
	}
	if len(docScores) == 0 {
		return nil
	}

	hits := make([]Hit, 0, len(docScores))
	for docID, sc := range docScores {
		var meta map[string]string
		if node := nodes[docID]; node != nil {
			meta = node.Metadata
		}
		hits = append(hits, Hit{
			ID:       docID,
			Score:    float32(sc),
			Metadata: meta,
		})
	}
	slices.SortFunc(hits, func(a, c Hit) int {
		if a.Score != c.Score {
			if a.Score > c.Score {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.ID, c.ID)
	})
	if len(hits) > topK {
		hits = hits[:topK]
	}
	return hits
}

func tokenizeVectorText(s string) []string {
	var stackArena [1024]byte
	var stackSpans [128]tokenSpan
	arena, spans := tokenizeIntoArena(s, stackArena[:0], stackSpans[:0])
	if len(spans) == 0 {
		return nil
	}
	out := make([]string, len(spans))
	for i, sp := range spans {
		out[i] = string(arena[sp.start:sp.end])
	}
	return out
}
