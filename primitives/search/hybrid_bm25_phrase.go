package search

import (
	"cmp"
	"context"
	"math"
	"slices"
	"strings"
	"time"
)

// PhraseQueryRequest specifies a positional phrase or proximity (NEAR/slop) query across one or all fields.
type PhraseQueryRequest struct {
	Phrase string `json:"phrase"`
	Field  string `json:"field,omitempty"`
	Slop   int    `json:"slop,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

// PhraseMatchHit reports a document matching a positional phrase/proximity query with per-field BM25F scores.
type PhraseMatchHit struct {
	ID            string             `json:"id"`
	Score         float64            `json:"score"`
	MatchCount    int                `json:"match_count"`
	MatchedFields []string           `json:"matched_fields"`
	FieldScores   map[string]float64 `json:"field_scores"`
	Document      Document           `json:"document"`
}

// VectorCandidate represents an external or HNSW vector nearest-neighbor hit passed into SearchHybrid for RRF fusion.
type VectorCandidate struct {
	ID       string            `json:"id"`
	Score    float64           `json:"score"`
	Metadata map[string]string `json:"metadata,omitempty"`
}

// HybridSearchRequest combines full-text BM25F + positional phrase matching with HNSW vector candidates via Reciprocal Rank Fusion (RRF).
type HybridSearchRequest struct {
	Query           string               `json:"query"`
	PhraseSlop      int                  `json:"phrase_slop,omitempty"`
	VectorHits      []VectorCandidate    `json:"vector_hits,omitempty"`
	RRFK            float64              `json:"rrf_k,omitempty"`
	LexicalWeight   float64              `json:"lexical_weight,omitempty"`
	VectorWeight    float64              `json:"vector_weight,omitempty"`
	TermFilters     []TermFilter         `json:"term_filters,omitempty"`
	NumericFilters  []NumericRangeFilter `json:"numeric_filters,omitempty"`
	HighlightFields []string             `json:"highlight_fields,omitempty"`
	SnippetBytes    int                  `json:"snippet_bytes,omitempty"`
	Limit           int                  `json:"limit,omitempty"`
}

// HybridSearchHit represents a fused lexical + semantic search hit ranked by Reciprocal Rank Fusion (RRF).
type HybridSearchHit struct {
	ID            string             `json:"id"`
	RRFScore      float64            `json:"rrf_score"`
	LexicalScore  float64            `json:"lexical_score"`
	LexicalRank   int                `json:"lexical_rank"`
	VectorScore   float64            `json:"vector_score"`
	VectorRank    int                `json:"vector_rank"`
	PhraseMatched bool               `json:"phrase_matched"`
	FieldScores   map[string]float64 `json:"field_scores,omitempty"`
	Highlights    map[string]string  `json:"highlights,omitempty"`
	Document      Document           `json:"document"`
	Metadata      map[string]string  `json:"metadata,omitempty"`
}

// HybridSearchResult holds the ranked results of a HybridSearchRequest.
type HybridSearchResult struct {
	Total    int               `json:"total"`
	RRFK     float64           `json:"rrf_k"`
	Hits     []HybridSearchHit `json:"hits"`
	Duration time.Duration     `json:"duration"`
}

// SearchPhraseWithSlop evaluates a positional phrase or proximity query (allowing up to req.Slop intervening tokens)
// and returns BM25F-scored PhraseMatchHits with per-field score attribution.
func (e *Engine) SearchPhraseWithSlop(ctx context.Context, req PhraseQueryRequest) ([]PhraseMatchHit, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.closed {
		return nil, ErrIndexClosed
	}

	phraseToks := e.analyzer.Analyze(req.Phrase)
	if len(phraseToks) == 0 {
		return nil, nil
	}
	slop := max(0, req.Slop)
	totalDocs := len(e.docs)
	if totalDocs == 0 {
		return nil, nil
	}

	firstTerm := phraseToks[0].Term
	firstPostings := e.postings[firstTerm]
	if len(firstPostings) == 0 {
		return nil, nil
	}
	idf := bm25IDF(totalDocs, len(firstPostings))

	var hits []PhraseMatchHit
	for docID, byField := range firstPostings {
		rec := e.docs[docID]
		if rec == nil {
			continue
		}
		fieldScores := make(map[string]float64)
		var matchedFields []string
		totalMatchCount := 0
		var docScore float64

		for field, firstFP := range byField {
			if req.Field != "" && req.Field != field {
				continue
			}
			mc := countPhraseMatchesWithSlop(rec, field, phraseToks, firstFP.positions, slop)
			if mc > 0 {
				boost := e.fieldBoost(field) * float64(len(phraseToks))
				avgDL := e.avgFieldLen(field)
				dl := float64(rec.fieldLens[field])
				tfNorm := (float64(mc) * (e.opts.K1 + 1.0)) /
					(float64(mc) + e.opts.K1*(1.0-e.opts.B+e.opts.B*(dl/avgDL)))
				fs := idf * boost * tfNorm
				fieldScores[field] = math.Round(fs*1e6) / 1e6
				matchedFields = append(matchedFields, field)
				totalMatchCount += mc
				docScore += fs
			}
		}
		if totalMatchCount > 0 {
			slices.Sort(matchedFields)
			hits = append(hits, PhraseMatchHit{
				ID:            docID,
				Score:         math.Round(docScore*1e6) / 1e6,
				MatchCount:    totalMatchCount,
				MatchedFields: matchedFields,
				FieldScores:   fieldScores,
				Document:      cloneDocument(rec.doc),
			})
		}
	}

	slices.SortFunc(hits, func(a, b PhraseMatchHit) int {
		if a.Score != b.Score {
			if a.Score > b.Score {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.ID, b.ID)
	})
	if req.Limit > 0 && len(hits) > req.Limit {
		hits = hits[:req.Limit]
	}
	return hits, nil
}

func countPhraseMatchesWithSlop(rec *indexedDoc, field string, phraseToks []Token, anchorPositions []int, slop int) int {
	if len(phraseToks) == 1 {
		return len(anchorPositions)
	}
	if slop <= 0 {
		return countPhraseMatches(rec, field, phraseToks, anchorPositions)
	}
	matches := 0
	for _, startPos := range anchorPositions {
		curPos := startPos
		allPresent := true
		for k := 1; k < len(phraseToks); k++ {
			byField, ok := rec.termFields[phraseToks[k].Term]
			if !ok {
				allPresent = false
				break
			}
			fp, ok := byField[field]
			if !ok || len(fp.positions) == 0 {
				allPresent = false
				break
			}
			foundNext := false
			for _, p := range fp.positions {
				diff := p - curPos
				if diff >= 1 && diff <= 1+slop {
					curPos = p
					foundNext = true
					break
				}
			}
			if !foundNext {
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

// ComputeFieldBM25FScores returns the per-field BM25F score breakdown for a document against query.
func (e *Engine) ComputeFieldBM25FScores(docID, query string) map[string]float64 {
	e.mu.RLock()
	defer e.mu.RUnlock()
	rec := e.docs[docID]
	if rec == nil {
		return nil
	}
	toks := e.analyzer.Analyze(query)
	if len(toks) == 0 {
		return nil
	}
	totalDocs := len(e.docs)
	fieldScores := make(map[string]float64)
	for _, tok := range toks {
		byDoc := e.postings[tok.Term]
		if len(byDoc) == 0 {
			continue
		}
		byField, ok := byDoc[docID]
		if !ok {
			continue
		}
		idf := bm25IDF(totalDocs, len(byDoc))
		for field, fp := range byField {
			boost := e.fieldBoost(field)
			avgDL := e.avgFieldLen(field)
			dl := float64(rec.fieldLens[field])
			tf := float64(fp.tf)
			tfNorm := (tf * (e.opts.K1 + 1.0)) / (tf + e.opts.K1*(1.0-e.opts.B+e.opts.B*(dl/avgDL)))
			fieldScores[field] += math.Round(idf*boost*tfNorm*1e6) / 1e6
		}
	}
	return fieldScores
}

// SearchHybrid executes a full-text BM25F + positional phrase query and fuses its ranked hits with HNSW VectorHits
// using Reciprocal Rank Fusion (RRF: score = sum(weight / (k + rank))).
func (e *Engine) SearchHybrid(ctx context.Context, req HybridSearchRequest) (*HybridSearchResult, error) {
	start := time.Now()
	rrfK := req.RRFK
	if rrfK <= 0 {
		rrfK = 60.0
	}
	lexWeight := req.LexicalWeight
	vecWeight := req.VectorWeight
	if lexWeight <= 0 && vecWeight <= 0 {
		lexWeight = 1.0
		vecWeight = 1.0
	}
	limit := req.Limit
	if limit <= 0 {
		limit = 20
	}

	var lexHits []SearchHit
	phraseMatchedIDs := make(map[string]bool)
	if strings.TrimSpace(req.Query) != "" && lexWeight > 0 {
		res, err := e.Search(ctx, SearchRequest{
			Query:           req.Query,
			TermFilters:     req.TermFilters,
			NumericFilters:  req.NumericFilters,
			HighlightFields: req.HighlightFields,
			SnippetBytes:    req.SnippetBytes,
			Limit:           max(limit*3, 100),
		})
		if err != nil {
			return nil, err
		}
		lexHits = res.Hits

		// Also check positional phrase match across the query tokens
		phraseHits, err := e.SearchPhraseWithSlop(ctx, PhraseQueryRequest{
			Phrase: req.Query,
			Slop:   req.PhraseSlop,
			Limit:  max(limit*3, 100),
		})
		if err == nil {
			for _, ph := range phraseHits {
				phraseMatchedIDs[ph.ID] = true
			}
		}
	}

	// Sort vector candidates descending by Score to assign 1-based VectorRank
	vecSorted := make([]VectorCandidate, len(req.VectorHits))
	copy(vecSorted, req.VectorHits)
	slices.SortFunc(vecSorted, func(a, b VectorCandidate) int {
		if a.Score != b.Score {
			if a.Score > b.Score {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.ID, b.ID)
	})

	byID := make(map[string]*HybridSearchHit)
	for i, lh := range lexHits {
		rank := i + 1
		phraseBoost := 0.0
		if phraseMatchedIDs[lh.ID] {
			phraseBoost = lexWeight * (0.25 / (rrfK + float64(rank)))
		}
		rrf := lexWeight*(1.0/(rrfK+float64(rank))) + phraseBoost + 1e-5*lh.Score
		byID[lh.ID] = &HybridSearchHit{
			ID:            lh.ID,
			RRFScore:      rrf,
			LexicalScore:  lh.Score,
			LexicalRank:   rank,
			PhraseMatched: phraseMatchedIDs[lh.ID],
			FieldScores:   e.ComputeFieldBM25FScores(lh.ID, req.Query),
			Highlights:    lh.Highlights,
			Document:      lh.Document,
		}
	}

	for i, vh := range vecSorted {
		if vecWeight <= 0 {
			break
		}
		rank := i + 1
		contrib := vecWeight*(1.0/(rrfK+float64(rank))) + 1e-5*vh.Score
		existing, ok := byID[vh.ID]
		if ok {
			existing.VectorScore = vh.Score
			existing.VectorRank = rank
			existing.RRFScore += contrib
			if len(vh.Metadata) > 0 {
				existing.Metadata = vh.Metadata
			}
			continue
		}
		doc, hasDoc := e.Get(vh.ID)
		if !hasDoc {
			doc = Document{ID: vh.ID}
		} else if len(req.TermFilters) > 0 || len(req.NumericFilters) > 0 {
			e.mu.RLock()
			rec := e.docs[vh.ID]
			matchedFilter := rec != nil && matchesFilters(rec, req.TermFilters, req.NumericFilters)
			e.mu.RUnlock()
			if !matchedFilter {
				continue
			}
		}
		byID[vh.ID] = &HybridSearchHit{
			ID:          vh.ID,
			RRFScore:    contrib,
			VectorScore: vh.Score,
			VectorRank:  rank,
			Document:    doc,
			Metadata:    vh.Metadata,
		}
	}

	out := make([]HybridSearchHit, 0, len(byID))
	for _, h := range byID {
		h.RRFScore = math.Round(h.RRFScore*1e6) / 1e6
		out = append(out, *h)
	}
	slices.SortFunc(out, func(a, b HybridSearchHit) int {
		if a.RRFScore != b.RRFScore {
			if a.RRFScore > b.RRFScore {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.ID, b.ID)
	})
	total := len(out)
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return &HybridSearchResult{
		Total:    total,
		RRFK:     rrfK,
		Hits:     out,
		Duration: time.Since(start),
	}, nil
}

// ReciprocalRankFusion fuses multiple ranked document ID lists using standard RRF (score = sum(1 / (k + rank))).
func ReciprocalRankFusion(k float64, rankedLists ...[]string) []HybridSearchHit {
	if k <= 0 {
		k = 60.0
	}
	scores := make(map[string]float64)
	firstRank := make(map[string]int)
	secondRank := make(map[string]int)
	for listIdx, list := range rankedLists {
		for i, id := range list {
			id = strings.TrimSpace(id)
			if id == "" {
				continue
			}
			r := i + 1
			scores[id] += 1.0 / (k + float64(r))
			if listIdx == 0 && firstRank[id] == 0 {
				firstRank[id] = r
			}
			if listIdx == 1 && secondRank[id] == 0 {
				secondRank[id] = r
			}
		}
	}
	out := make([]HybridSearchHit, 0, len(scores))
	for id, sc := range scores {
		out = append(out, HybridSearchHit{
			ID:          id,
			RRFScore:    math.Round(sc*1e6) / 1e6,
			LexicalRank: firstRank[id],
			VectorRank:  secondRank[id],
			Document:    Document{ID: id},
		})
	}
	slices.SortFunc(out, func(a, b HybridSearchHit) int {
		if a.RRFScore != b.RRFScore {
			if a.RRFScore > b.RRFScore {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return out
}
