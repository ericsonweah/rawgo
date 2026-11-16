package search

import (
	"cmp"
	"container/heap"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
)

// Version is the semantic version of the github.com/ericsonweah/rawgo/primitives/search module.
const Version = "0.2.0"

const bmwBlockSize = 64

// ============================================================================
// 1. Ding–Suel Block-Max WAND (BMW) Top-K Dynamic Pruning Engine
// ============================================================================

// BMWScoredDoc holds a top-K result returned by BlockMaxWANDIndex.SearchTopK.
type BMWScoredDoc struct {
	DocOrdinal int     `json:"doc_ordinal"`
	ID         string  `json:"id"`
	Score      float64 `json:"score"`
}

// BMWSearchStats exposes dynamic-pruning instrumentation from a BlockMaxWANDIndex query.
type BMWSearchStats struct {
	QueryTerms       int `json:"query_terms"`
	PostingsEvaluated int `json:"postings_evaluated"`
	BlocksSkipped    int `json:"blocks_skipped"`
	TotalPostings    int `json:"total_postings"`
}

type bmwPostingList struct {
	docIDs     []int
	impacts    []float64 // exact precomputed BM25 term impact for (term, docID)
	blockLast  []int     // last docID in each 64-doc block
	blockMax   []float64 // maximum impact inside each 64-doc block
	maxImpact  float64   // global upper-bound impact across entire posting list
}

// BlockMaxWANDIndex is an immutable inverted index partitioned into 64-document impact blocks
// implementing Ding & Suel's Block-Max WAND top-K dynamic pruning with exact BM25 parity.
type BlockMaxWANDIndex struct {
	analyzer *Analyzer
	docIDs   []string
	lists    map[string]*bmwPostingList
}

// BuildBlockMaxWANDIndex compiles docs into a 64-doc block-partitioned BM25 impact index.
func BuildBlockMaxWANDIndex(docs []Document, k1, b float64) *BlockMaxWANDIndex {
	if k1 <= 0 {
		k1 = 1.2
	}
	if b < 0 || b > 1 {
		b = 0.75
	}
	an := NewAnalyzer(DefaultAnalyzerConfig())
	nDocs := len(docs)
	extIDs := make([]string, nDocs)
	docLens := make([]int, nDocs)
	type rawTF struct {
		docOrd int
		tf     int
	}
	termPostings := make(map[string][]rawTF)
	totalLen := 0

	for ord, d := range docs {
		extIDs[ord] = d.ID
		tfMap := make(map[string]int)
		dl := 0
		// Sort field names for deterministic token accumulation
		fNames := make([]string, 0, len(d.Fields))
		for fn := range d.Fields {
			fNames = append(fNames, fn)
		}
		sort.Strings(fNames)
		for _, fn := range fNames {
			toks := an.Analyze(d.Fields[fn])
			dl += len(toks)
			for _, tk := range toks {
				tfMap[tk.Term]++
			}
		}
		docLens[ord] = dl
		totalLen += dl
		for term, tf := range tfMap {
			termPostings[term] = append(termPostings[term], rawTF{docOrd: ord, tf: tf})
		}
	}

	avgDL := 1.0
	if nDocs > 0 && totalLen > 0 {
		avgDL = float64(totalLen) / float64(nDocs)
	}

	lists := make(map[string]*bmwPostingList, len(termPostings))
	for term, postings := range termPostings {
		df := float64(len(postings))
		idf := math.Log(1.0 + (float64(nDocs)-df+0.5)/(df+0.5))
		pl := &bmwPostingList{
			docIDs:  make([]int, len(postings)),
			impacts: make([]float64, len(postings)),
		}
		numBlocks := (len(postings) + bmwBlockSize - 1) / bmwBlockSize
		pl.blockLast = make([]int, numBlocks)
		pl.blockMax = make([]float64, numBlocks)

		for i, p := range postings {
			dl := float64(docLens[p.docOrd])
			tf := float64(p.tf)
			norm := k1 * (1.0 - b + b*(dl/avgDL))
			impact := idf * ((tf * (k1 + 1.0)) / (tf + norm))
			pl.docIDs[i] = p.docOrd
			pl.impacts[i] = impact
			if impact > pl.maxImpact {
				pl.maxImpact = impact
			}
			blk := i / bmwBlockSize
			pl.blockLast[blk] = p.docOrd
			if impact > pl.blockMax[blk] {
				pl.blockMax[blk] = impact
			}
		}
		lists[term] = pl
	}

	return &BlockMaxWANDIndex{
		analyzer: an,
		docIDs:   extIDs,
		lists:    lists,
	}
}

const bmwExhaustedDoc = int(^uint(0) >> 1)

type bmwCursor struct {
	list   *bmwPostingList
	weight float64
	pos    int
	blk    int
	curDoc int
}

func (c *bmwCursor) init() {
	if len(c.list.docIDs) == 0 {
		c.curDoc = bmwExhaustedDoc
		return
	}
	c.pos = 0
	c.blk = 0
	c.curDoc = c.list.docIDs[0]
}

// advanceBlock moves the block pointer so blockLast[blk] >= targetDoc without decoding postings.
func (c *bmwCursor) advanceBlock(targetDoc int) {
	last := c.list.blockLast
	for c.blk < len(last) && last[c.blk] < targetDoc {
		c.blk++
	}
}

func (c *bmwCursor) blockUpperBound() float64 {
	if c.blk >= len(c.list.blockMax) {
		return 0
	}
	return c.list.blockMax[c.blk] * c.weight
}

func (c *bmwCursor) nextBlockStartDoc() int {
	if c.blk >= len(c.list.blockLast) {
		return bmwExhaustedDoc
	}
	return c.list.blockLast[c.blk] + 1
}

// advance moves c.pos to the first docID >= targetDoc using block boundaries to jump 64-doc chunks!
func (c *bmwCursor) advance(targetDoc int) (skippedBlocks int) {
	if c.curDoc >= targetDoc {
		return 0
	}
	origBlk := c.blk
	c.advanceBlock(targetDoc)
	if c.blk >= len(c.list.blockLast) {
		c.pos = len(c.list.docIDs)
		c.curDoc = bmwExhaustedDoc
		return c.blk - origBlk
	}
	if c.blk > origBlk {
		skippedBlocks = c.blk - origBlk
		startPos := c.blk * bmwBlockSize
		if startPos > c.pos {
			c.pos = startPos
		}
	}
	endPos := min((c.blk+1)*bmwBlockSize, len(c.list.docIDs))
	// Binary search inside the single 64-doc block
	sub := c.list.docIDs[c.pos:endPos]
	off := sort.SearchInts(sub, targetDoc)
	c.pos += off
	if c.pos >= len(c.list.docIDs) {
		c.curDoc = bmwExhaustedDoc
	} else {
		c.curDoc = c.list.docIDs[c.pos]
		c.blk = c.pos / bmwBlockSize
	}
	return skippedBlocks
}

type bmwMinHeap []BMWScoredDoc

func (h bmwMinHeap) Len() int { return len(h) }
func (h bmwMinHeap) Less(i, j int) bool {
	if h[i].Score != h[j].Score {
		return h[i].Score < h[j].Score
	}
	// Higher DocOrdinal is considered "worse" on exact score ties so lower DocOrdinal wins deterministically!
	return h[i].DocOrdinal > h[j].DocOrdinal
}
func (h bmwMinHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }
func (h *bmwMinHeap) Push(x any)   { *h = append(*h, x.(BMWScoredDoc)) }
func (h *bmwMinHeap) Pop() any {
	old := *h
	n := len(old)
	item := old[n-1]
	*h = old[:n-1]
	return item
}

// SearchTopK executes Ding–Suel Block-Max WAND dynamic pruning to find the exact top-k
// documents matching query, skipping non-competitive 64-doc blocks while preserving
// 100% score and ranking parity with exhaustive BM25 scoring.
func (idx *BlockMaxWANDIndex) SearchTopK(query string, k int) ([]BMWScoredDoc, BMWSearchStats) {
	var stats BMWSearchStats
	if idx == nil || k <= 0 {
		return nil, stats
	}
	toks := idx.analyzer.Analyze(query)
	if len(toks) == 0 {
		return nil, stats
	}

	qWeights := make(map[string]float64, len(toks))
	for _, tk := range toks {
		qWeights[tk.Term] += 1.0
	}

	cursors := make([]*bmwCursor, 0, len(qWeights))
	for term, qw := range qWeights {
		pl := idx.lists[term]
		if pl == nil || len(pl.docIDs) == 0 {
			continue
		}
		stats.TotalPostings += len(pl.docIDs)
		cur := &bmwCursor{list: pl, weight: qw}
		cur.init()
		cursors = append(cursors, cur)
	}
	stats.QueryTerms = len(cursors)
	if len(cursors) == 0 {
		return nil, stats
	}

	var topHeap bmwMinHeap
	heap.Init(&topHeap)
	threshold := 0.0
	const eps = 1e-12

	for {
		// Sort active cursors by curDoc ascending (query term count is typically 2..12 -> insertion sort is 0-alloc!)
		for i := 1; i < len(cursors); i++ {
			c := cursors[i]
			j := i - 1
			for j >= 0 && cursors[j].curDoc > c.curDoc {
				cursors[j+1] = cursors[j]
				j--
			}
			cursors[j+1] = c
		}
		if cursors[0].curDoc == bmwExhaustedDoc {
			break
		}

		// Find WAND pivot using global term upper bounds
		cumUB := 0.0
		pivotIdx := -1
		for i, c := range cursors {
			if c.curDoc == bmwExhaustedDoc {
				break
			}
			cumUB += c.list.maxImpact * c.weight
			if cumUB > threshold-eps {
				pivotIdx = i
				break
			}
		}
		if pivotIdx == -1 {
			// Remaining upper bounds across ALL terms cannot beat current top-K threshold!
			break
		}

		pivotDoc := cursors[pivotIdx].curDoc
		// Extend pivotIdx across ties at pivotDoc
		for pivotIdx+1 < len(cursors) && cursors[pivotIdx+1].curDoc == pivotDoc {
			pivotIdx++
		}

		// Block-Max shallow check at pivotDoc across cursors[0..pivotIdx]!
		blockSum := 0.0
		for i := 0; i <= pivotIdx; i++ {
			cursors[i].advanceBlock(pivotDoc)
			blockSum += cursors[i].blockUpperBound()
		}

		if blockSum <= threshold-eps {
			// Non-competitive block combination! Jump past the smallest block boundary > pivotDoc.
			nextTarget := bmwExhaustedDoc
			for i := 0; i <= pivotIdx; i++ {
				nb := cursors[i].nextBlockStartDoc()
				if nb < nextTarget {
					nextTarget = nb
				}
			}
			if pivotIdx+1 < len(cursors) && cursors[pivotIdx+1].curDoc < nextTarget {
				nextTarget = cursors[pivotIdx+1].curDoc
			}
			if nextTarget <= pivotDoc {
				nextTarget = pivotDoc + 1
			}
			// Advance one cursor with highest maxImpact up to nextTarget
			bestI := 0
			bestMax := -1.0
			for i := 0; i <= pivotIdx; i++ {
				ub := cursors[i].list.maxImpact * cursors[i].weight
				if ub > bestMax {
					bestMax = ub
					bestI = i
				}
			}
			stats.BlocksSkipped += cursors[bestI].advance(nextTarget)
			continue
		}

		if cursors[0].curDoc == pivotDoc {
			// All cursors[0..pivotIdx] are aligned on pivotDoc -> evaluate exact BM25 score!
			score := 0.0
			for i := 0; i <= pivotIdx; i++ {
				if cursors[i].curDoc == pivotDoc {
					score += cursors[i].list.impacts[cursors[i].pos] * cursors[i].weight
					stats.PostingsEvaluated++
					stats.BlocksSkipped += cursors[i].advance(pivotDoc + 1)
				}
			}
			cand := BMWScoredDoc{
				DocOrdinal: pivotDoc,
				ID:         idx.docIDs[pivotDoc],
				Score:      score,
			}
			if topHeap.Len() < k {
				heap.Push(&topHeap, cand)
				if topHeap.Len() == k {
					threshold = topHeap[0].Score
				}
			} else if score > topHeap[0].Score || (score == topHeap[0].Score && pivotDoc < topHeap[0].DocOrdinal) {
				topHeap[0] = cand
				heap.Fix(&topHeap, 0)
				threshold = topHeap[0].Score
			}
		} else {
			// Advance lagging cursor(s) < pivotDoc up to pivotDoc
			for i := 0; i < pivotIdx && cursors[i].curDoc < pivotDoc; i++ {
				stats.BlocksSkipped += cursors[i].advance(pivotDoc)
			}
		}
	}

	res := make([]BMWScoredDoc, topHeap.Len())
	for i := len(res) - 1; i >= 0; i-- {
		res[i] = heap.Pop(&topHeap).(BMWScoredDoc)
	}
	return res, stats
}

// SearchExhaustiveBM25 evaluates all matching postings without pruning (reference baseline).
func (idx *BlockMaxWANDIndex) SearchExhaustiveBM25(query string, k int) []BMWScoredDoc {
	if idx == nil || k <= 0 {
		return nil
	}
	toks := idx.analyzer.Analyze(query)
	qWeights := make(map[string]float64, len(toks))
	for _, tk := range toks {
		qWeights[tk.Term] += 1.0
	}
	scores := make(map[int]float64)
	for term, qw := range qWeights {
		pl := idx.lists[term]
		if pl == nil {
			continue
		}
		for i, docOrd := range pl.docIDs {
			scores[docOrd] += pl.impacts[i] * qw
		}
	}
	out := make([]BMWScoredDoc, 0, len(scores))
	for docOrd, sc := range scores {
		out = append(out, BMWScoredDoc{
			DocOrdinal: docOrd,
			ID:         idx.docIDs[docOrd],
			Score:      sc,
		})
	}
	slices.SortFunc(out, func(a, b BMWScoredDoc) int {
		if a.Score != b.Score {
			return cmp.Compare(b.Score, a.Score)
		}
		return cmp.Compare(a.DocOrdinal, b.DocOrdinal)
	})
	if len(out) > k {
		out = out[:k]
	}
	return out
}

// ============================================================================
// 2. Robertson–Zaragoza Multi-Field Weighted BM25F Index
// ============================================================================

// BM25FFieldSpec configures boost weight and length normalization b_f for a document field.
type BM25FFieldSpec struct {
	Weight float64 // Field importance weight w_f (e.g. title=3.0, tags=2.0, body=1.0)
	B      float64 // Field length normalization b_f in [0, 1] (e.g. title=0.3, body=0.75)
}

// BM25FConfig configures a Robertson–Zaragoza multi-field BM25F scorer.
type BM25FConfig struct {
	K1     float64
	Fields map[string]BM25FFieldSpec
}

// DefaultBM25FConfig returns standard multi-field BM25F parameters for title/tags/summary/body.
func DefaultBM25FConfig() BM25FConfig {
	return BM25FConfig{
		K1: 1.2,
		Fields: map[string]BM25FFieldSpec{
			"title":   {Weight: 3.5, B: 0.30},
			"tags":    {Weight: 2.5, B: 0.25},
			"summary": {Weight: 1.8, B: 0.50},
			"body":    {Weight: 1.0, B: 0.75},
		},
	}
}

// SearchBM25F ranks docs using Robertson–Zaragoza BM25F (combining per-field normalized
// pseudo-frequencies BEFORE non-linear k1 saturation so repeated body spam cannot drown out title matches!).
func SearchBM25F(docs []Document, query string, cfg BM25FConfig, k int) []BMWScoredDoc {
	if len(docs) == 0 || k <= 0 {
		return nil
	}
	if cfg.K1 <= 0 {
		cfg.K1 = 1.2
	}
	an := NewAnalyzer(DefaultAnalyzerConfig())
	qToks := an.Analyze(query)
	if len(qToks) == 0 {
		return nil
	}
	qTerms := make(map[string]float64)
	for _, tk := range qToks {
		qTerms[tk.Term] += 1.0
	}

	nDocs := len(docs)
	fieldTotalLen := make(map[string]int)
	fieldDocCount := make(map[string]int)
	docFieldLens := make([]map[string]int, nDocs)
	docFieldTF := make([]map[string]map[string]int, nDocs) // doc -> term -> field -> tf
	df := make(map[string]int)

	for i, d := range docs {
		docFieldLens[i] = make(map[string]int, len(d.Fields))
		docFieldTF[i] = make(map[string]map[string]int)
		seenInDoc := make(map[string]bool)
		for fName, text := range d.Fields {
			toks := an.Analyze(text)
			docFieldLens[i][fName] = len(toks)
			fieldTotalLen[fName] += len(toks)
			fieldDocCount[fName]++
			for _, tk := range toks {
				if _, want := qTerms[tk.Term]; want {
					if docFieldTF[i][tk.Term] == nil {
						docFieldTF[i][tk.Term] = make(map[string]int)
					}
					docFieldTF[i][tk.Term][fName]++
					seenInDoc[tk.Term] = true
				}
			}
		}
		for term := range seenInDoc {
			df[term]++
		}
	}

	avgFieldLen := make(map[string]float64, len(fieldTotalLen))
	for fName, tot := range fieldTotalLen {
		cnt := fieldDocCount[fName]
		if cnt > 0 && tot > 0 {
			avgFieldLen[fName] = float64(tot) / float64(cnt)
		} else {
			avgFieldLen[fName] = 1.0
		}
	}

	var results []BMWScoredDoc
	for i, d := range docs {
		if len(docFieldTF[i]) == 0 {
			continue
		}
		score := 0.0
		for term, qw := range qTerms {
			fMap := docFieldTF[i][term]
			if len(fMap) == 0 {
				continue
			}
			pseudoTF := 0.0
			for fName, tf := range fMap {
				spec, ok := cfg.Fields[fName]
				if !ok {
					spec = BM25FFieldSpec{Weight: 1.0, B: 0.75}
				}
				avgL := avgFieldLen[fName]
				if avgL <= 0 {
					avgL = 1.0
				}
				bf := (1.0 - spec.B) + spec.B*(float64(docFieldLens[i][fName])/avgL)
				if bf <= 0 {
					bf = 1.0
				}
				pseudoTF += spec.Weight * (float64(tf) / bf)
			}
			termDF := float64(df[term])
			idf := math.Log(1.0 + (float64(nDocs)-termDF+0.5)/(termDF+0.5))
			score += qw * idf * (pseudoTF / (cfg.K1 + pseudoTF))
		}
		if score > 0 {
			results = append(results, BMWScoredDoc{
				DocOrdinal: i,
				ID:         d.ID,
				Score:      score,
			})
		}
	}

	slices.SortFunc(results, func(a, b BMWScoredDoc) int {
		if a.Score != b.Score {
			return cmp.Compare(b.Score, a.Score)
		}
		return cmp.Compare(a.DocOrdinal, b.DocOrdinal)
	})
	if len(results) > k {
		results = results[:k]
	}
	return results
}

// ============================================================================
// 3. Top-K Prefix + Damerau–Levenshtein<=1 Fuzzy AutocompleteSuggester
// ============================================================================

// Suggestion represents a ranked autocomplete completion.
type Suggestion struct {
	Term         string  `json:"term"`
	Weight       float64 `json:"weight"`
	EditDistance int     `json:"edit_distance"`
}

type autoTrieNode struct {
	children map[byte]*autoTrieNode
	topK     []Suggestion
}

// AutocompleteSuggester provides O(|prefix|) exact-prefix top-K completions plus
// typo-tolerant Damerau–Levenshtein<=1 fuzzy fallback suggestions.
type AutocompleteSuggester struct {
	mu       sync.RWMutex
	maxNodeK int
	root     *autoTrieNode
	terms    map[string]float64
}

// NewAutocompleteSuggester creates an AutocompleteSuggester caching up to maxTopKPerPrefix completions per node.
func NewAutocompleteSuggester(maxTopKPerPrefix int) *AutocompleteSuggester {
	if maxTopKPerPrefix <= 0 {
		maxTopKPerPrefix = 10
	}
	return &AutocompleteSuggester{
		maxNodeK: maxTopKPerPrefix,
		root:     &autoTrieNode{},
		terms:    make(map[string]float64),
	}
}

func normalizeSuggestKey(s string) string {
	return strings.ToLower(strings.TrimSpace(FoldASCII(s)))
}

// Upsert inserts or updates a weighted completion phrase/term.
func (as *AutocompleteSuggester) Upsert(term string, weight float64) {
	norm := normalizeSuggestKey(term)
	if norm == "" {
		return
	}
	if weight <= 0 {
		weight = 1.0
	}
	as.mu.Lock()
	defer as.mu.Unlock()

	as.terms[norm] = weight
	cur := as.root
	as.updateNodeTopK(cur, norm, weight)
	for i := 0; i < len(norm); i++ {
		ch := norm[i]
		if cur.children == nil {
			cur.children = make(map[byte]*autoTrieNode)
		}
		nxt := cur.children[ch]
		if nxt == nil {
			nxt = &autoTrieNode{}
			cur.children[ch] = nxt
		}
		as.updateNodeTopK(nxt, norm, weight)
		cur = nxt
	}
}

func (as *AutocompleteSuggester) updateNodeTopK(node *autoTrieNode, term string, weight float64) {
	replaced := false
	for i := range node.topK {
		if node.topK[i].Term == term {
			node.topK[i].Weight = weight
			replaced = true
			break
		}
	}
	if !replaced {
		node.topK = append(node.topK, Suggestion{Term: term, Weight: weight, EditDistance: 0})
	}
	slices.SortFunc(node.topK, func(a, b Suggestion) int {
		if a.Weight != b.Weight {
			return cmp.Compare(b.Weight, a.Weight)
		}
		return cmp.Compare(a.Term, b.Term)
	})
	if len(node.topK) > as.maxNodeK {
		node.topK = node.topK[:as.maxNodeK]
	}
}

// SuggestPrefix returns up to k highest-weight completions starting with prefix in O(|prefix|) time.
func (as *AutocompleteSuggester) SuggestPrefix(prefix string, k int) []Suggestion {
	if k <= 0 {
		return nil
	}
	norm := normalizeSuggestKey(prefix)
	as.mu.RLock()
	defer as.mu.RUnlock()

	cur := as.root
	for i := 0; i < len(norm); i++ {
		if cur.children == nil {
			return nil
		}
		cur = cur.children[norm[i]]
		if cur == nil {
			return nil
		}
	}
	limit := min(k, len(cur.topK))
	out := make([]Suggestion, limit)
	copy(out, cur.topK[:limit])
	return out
}

// SuggestFuzzy returns prefix completions first, augmenting with Damerau–Levenshtein
// distance <= 1 prefix/term candidates (transpositions, deletions, insertions, substitutions).
func (as *AutocompleteSuggester) SuggestFuzzy(input string, k int) []Suggestion {
	if k <= 0 {
		return nil
	}
	norm := normalizeSuggestKey(input)
	if norm == "" {
		return as.SuggestPrefix("", k)
	}

	as.mu.RLock()
	defer as.mu.RUnlock()

	best := make(map[string]Suggestion)
	collectNode := func(prefix string, dist int) {
		cur := as.root
		for i := 0; i < len(prefix); i++ {
			if cur.children == nil {
				return
			}
			cur = cur.children[prefix[i]]
			if cur == nil {
				return
			}
		}
		for _, s := range cur.topK {
			cand := Suggestion{Term: s.Term, Weight: s.Weight, EditDistance: dist}
			if prev, exists := best[s.Term]; !exists || dist < prev.EditDistance || (dist == prev.EditDistance && s.Weight > prev.Weight) {
				best[s.Term] = cand
			}
		}
	}

	// Distance 0
	collectNode(norm, 0)

	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789-_ "
	// 1. Adjacent transpositions (e.g. "kubernetse" -> "kubernetes")
	b := []byte(norm)
	for i := 0; i+1 < len(b); i++ {
		b[i], b[i+1] = b[i+1], b[i]
		collectNode(string(b), 1)
		b[i], b[i+1] = b[i+1], b[i]
	}
	// 2. Single deletion from input
	if len(norm) > 1 {
		for i := 0; i < len(norm); i++ {
			collectNode(norm[:i]+norm[i+1:], 1)
		}
	}
	// 3. Single substitution
	for i := 0; i < len(b); i++ {
		orig := b[i]
		for a := 0; a < len(alphabet); a++ {
			ch := alphabet[a]
			if ch == orig {
				continue
			}
			b[i] = ch
			collectNode(string(b), 1)
		}
		b[i] = orig
	}
	// 4. Single insertion
	for i := 0; i <= len(norm); i++ {
		for a := 0; a < len(alphabet); a++ {
			collectNode(norm[:i]+string(alphabet[a])+norm[i:], 1)
		}
	}

	out := make([]Suggestion, 0, len(best))
	for _, s := range best {
		out = append(out, s)
	}
	slices.SortFunc(out, func(a, b Suggestion) int {
		if a.EditDistance != b.EditDistance {
			return cmp.Compare(a.EditDistance, b.EditDistance)
		}
		if a.Weight != b.Weight {
			return cmp.Compare(b.Weight, a.Weight)
		}
		return cmp.Compare(a.Term, b.Term)
	})
	if len(out) > k {
		out = out[:k]
	}
	return out
}
