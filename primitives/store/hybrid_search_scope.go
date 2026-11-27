package store

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// HybridSearchScopeOptions configures declarative Eloquent SearchHybrid(ctx, query, embedding) execution.
type HybridSearchScopeOptions struct {
	TextColumns        []string           `json:"text_columns,omitempty"`
	FieldBoosts        map[string]float64 `json:"field_boosts,omitempty"`
	VectorColumn       string             `json:"vector_column,omitempty"`
	RRFK               float64            `json:"rrf_k,omitempty"`
	LexicalWeight      float64            `json:"lexical_weight,omitempty"`
	VectorWeight       float64            `json:"vector_weight,omitempty"`
	PhraseBoost        float64            `json:"phrase_boost,omitempty"`
	MinScore           float64            `json:"min_score,omitempty"`
	TopK               int                `json:"top_k,omitempty"`
	AutoEmbedDimension int                `json:"auto_embed_dimension,omitempty"`
}

func (o HybridSearchScopeOptions) withDefaults() HybridSearchScopeOptions {
	if o.RRFK <= 0 {
		o.RRFK = 60.0
	}
	if o.LexicalWeight <= 0 && o.VectorWeight <= 0 {
		o.LexicalWeight = 1.0
		o.VectorWeight = 1.0
	}
	if o.PhraseBoost <= 0 {
		o.PhraseBoost = 2.0
	}
	if len(o.FieldBoosts) == 0 {
		o.FieldBoosts = map[string]float64{
			"title":       3.0,
			"name":        2.5,
			"summary":     1.8,
			"tags":        2.0,
			"description": 1.2,
			"body":        1.0,
			"content":     1.0,
		}
	}
	if o.AutoEmbedDimension <= 0 {
		o.AutoEmbedDimension = 64
	}
	return o
}

// HybridScoreBreakdown reports the lexical BM25F, HNSW/vector cosine, and fused RRF score for a model record.
type HybridScoreBreakdown struct {
	ID            string  `json:"id"`
	LexicalScore  float64 `json:"lexical_score"`
	LexicalRank   int     `json:"lexical_rank"`
	VectorScore   float64 `json:"vector_score"`
	VectorRank    int     `json:"vector_rank"`
	RRFScore      float64 `json:"rrf_score"`
	PhraseMatched bool    `json:"phrase_matched"`
}

// LastHybridScores returns the per-record HybridScoreBreakdown map from the most recent SearchHybrid execution.
func (mq *ModelQuery[T]) LastHybridScores() map[string]HybridScoreBreakdown {
	src := mq.lastHybridScores
	if mq.hybridScoresPtr != nil && len(*mq.hybridScoresPtr) > 0 {
		src = *mq.hybridScoresPtr
	}
	out := make(map[string]HybridScoreBreakdown, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

// HybridScope returns a reusable ModelScope[T] that applies SearchHybrid(ctx, query, embedding, opts...).
func HybridScope[T any](ctx context.Context, query string, embedding []float32, opts ...HybridSearchScopeOptions) ModelScope[T] {
	return func(q *ModelQuery[T]) *ModelQuery[T] {
		return q.SearchHybrid(ctx, query, embedding, opts...)
	}
}

// SearchBM25 filters and ranks Eloquent models using positional phrase matching + Okapi BM25F scoring.
func (mq *ModelQuery[T]) SearchBM25(query string, columns ...string) *ModelQuery[T] {
	return mq.SearchHybrid(context.Background(), query, nil, HybridSearchScopeOptions{
		TextColumns:   columns,
		LexicalWeight: 1.0,
		VectorWeight:  0.0,
	})
}

// SearchVector filters and ranks Eloquent models by cosine similarity against embedding on vectorColumn.
func (mq *ModelQuery[T]) SearchVector(embedding []float32, vectorColumn string, topK int) *ModelQuery[T] {
	return mq.SearchHybrid(context.Background(), "", embedding, HybridSearchScopeOptions{
		VectorColumn:  vectorColumn,
		LexicalWeight: 0.0,
		VectorWeight:  1.0,
		TopK:          topK,
	})
}

// SearchHybrid executes a declarative hybrid search combining Okapi BM25F + positional phrase matching
// and vector similarity via Reciprocal Rank Fusion (RRF), while preserving Multi-Tenant RLS and Eloquent predicates.
func (mq *ModelQuery[T]) SearchHybrid(ctx context.Context, query string, embedding []float32, opts ...HybridSearchScopeOptions) *ModelQuery[T] {
	mq = mq.cow()
	var holder map[string]HybridScoreBreakdown
	mq.hybridScoresPtr = &holder
	if ctx != nil {
		if activeTenant := CurrentTenantID(ctx); activeTenant != "" && mq.tenantID == "" && !IsRLSBypassed(ctx) {
			mq.tenantID = activeTenant
		}
	}
	var cfg HybridSearchScopeOptions
	if len(opts) > 0 {
		cfg = opts[0]
	}
	cfg = cfg.withDefaults()

	queryTokens, phrases := parseStoreHybridQuery(query)
	queryVec := make([]float32, len(embedding))
	copy(queryVec, embedding)
	if len(queryVec) == 0 && strings.TrimSpace(query) != "" && cfg.VectorWeight > 0 {
		queryVec = StoreDeterministicTextEmbedding(query, cfg.AutoEmbedDimension)
	}

	mq.customRecordBatchFilter = func(all []Record) []Record {
		if len(all) == 0 {
			return nil
		}
		textCols := mq.resolveHybridTextColumns(all[0], cfg.TextColumns)
		vecCol := mq.resolveHybridVectorColumn(all[0], cfg.VectorColumn)

		// 1. Compute Okapi BM25F + positional phrase scores across candidate records
		type docTokens struct {
			fieldTokens map[string][]string
			fieldPos    map[string]map[string][]int
		}
		docs := make([]docTokens, len(all))
		fieldLenSums := make(map[string]int, len(textCols))
		fieldDocCounts := make(map[string]int, len(textCols))
		df := make(map[string]int, len(queryTokens))

		for i, r := range all {
			ft := make(map[string][]string, len(textCols))
			fp := make(map[string]map[string][]int, len(textCols))
			seenTermsInDoc := make(map[string]bool)
			for _, col := range textCols {
				raw := strings.TrimSpace(r.String(col))
				if raw == "" {
					continue
				}
				toks := tokenizeStoreHybridText(raw)
				if len(toks) == 0 {
					continue
				}
				ft[col] = toks
				fieldLenSums[col] += len(toks)
				fieldDocCounts[col]++
				posMap := make(map[string][]int, len(toks))
				for posIdx, t := range toks {
					posMap[t] = append(posMap[t], posIdx)
					seenTermsInDoc[t] = true
				}
				fp[col] = posMap
			}
			for t := range seenTermsInDoc {
				df[t]++
			}
			docs[i] = docTokens{fieldTokens: ft, fieldPos: fp}
		}

		const k1 = 1.2
		const b = 0.75
		nDocs := float64(len(all))
		lexScores := make([]float64, len(all))
		phraseMatches := make([]bool, len(all))

		if len(queryTokens) > 0 && cfg.LexicalWeight > 0 {
			for i := range all {
				var score float64
				for _, qTerm := range queryTokens {
					docFreq := float64(df[qTerm])
					if docFreq == 0 {
						continue
					}
					idf := math.Log(1.0 + (nDocs-docFreq+0.5)/(docFreq+0.5))
					for _, col := range textCols {
						toks := docs[i].fieldTokens[col]
						if len(toks) == 0 {
							continue
						}
						tf := float64(len(docs[i].fieldPos[col][qTerm]))
						if tf == 0 {
							continue
						}
						avgdl := 1.0
						if fieldDocCounts[col] > 0 {
							avgdl = float64(fieldLenSums[col]) / float64(fieldDocCounts[col])
						}
						normTF := (tf * (k1 + 1.0)) / (tf + k1*(1.0-b+b*(float64(len(toks))/avgdl)))
						boost := cfg.FieldBoosts[col]
						if boost <= 0 {
							boost = 1.0
						}
						score += idf * normTF * boost
					}
				}
				// Check positional phrase matches (quoted phrases or adjacent query terms)
				for _, ph := range phrases {
					if len(ph) < 2 {
						continue
					}
					for _, col := range textCols {
						if matchPositionalPhrase(docs[i].fieldPos[col], ph, 0) {
							phraseMatches[i] = true
							boost := cfg.FieldBoosts[col]
							if boost <= 0 {
								boost = 1.0
							}
							score += cfg.PhraseBoost * boost
						}
					}
				}
				lexScores[i] = score
			}
		}

		// 2. Compute Vector Cosine Similarity scores across candidate records
		vecScores := make([]float64, len(all))
		if len(queryVec) > 0 && cfg.VectorWeight > 0 {
			for i, r := range all {
				var docVec []float32
				if vecCol != "" {
					docVec = extractRecordFloat32Vector(r, vecCol)
				}
				if len(docVec) == 0 {
					// Fallback to deterministic semantic text embedding of the record's text columns
					var sb strings.Builder
					for _, col := range textCols {
						if s := strings.TrimSpace(r.String(col)); s != "" {
							sb.WriteString(s)
							sb.WriteByte(' ')
						}
					}
					if sb.Len() > 0 {
						docVec = StoreDeterministicTextEmbedding(sb.String(), len(queryVec))
					}
				}
				if len(docVec) == len(queryVec) {
					sim := storeCosineSimilarity(queryVec, docVec)
					if sim > 0 {
						vecScores[i] = sim
					}
				}
			}
		}

		// 3. Compute Lexical Ranks and Vector Ranks, then fuse via Reciprocal Rank Fusion (RRF)
		lexOrder := make([]int, 0, len(all))
		vecOrder := make([]int, 0, len(all))
		for i := range all {
			if lexScores[i] > 0 {
				lexOrder = append(lexOrder, i)
			}
			if vecScores[i] > 0 {
				vecOrder = append(vecOrder, i)
			}
		}
		sort.Slice(lexOrder, func(a, b int) bool {
			if math.Abs(lexScores[lexOrder[a]]-lexScores[lexOrder[b]]) <= 1e-9 {
				return all[lexOrder[a]].String("id") < all[lexOrder[b]].String("id")
			}
			return lexScores[lexOrder[a]] > lexScores[lexOrder[b]]
		})
		sort.Slice(vecOrder, func(a, b int) bool {
			if math.Abs(vecScores[vecOrder[a]]-vecScores[vecOrder[b]]) <= 1e-9 {
				return all[vecOrder[a]].String("id") < all[vecOrder[b]].String("id")
			}
			return vecScores[vecOrder[a]] > vecScores[vecOrder[b]]
		})

		lexRank := make(map[int]int, len(lexOrder))
		for idx, docIdx := range lexOrder {
			lexRank[docIdx] = idx + 1
		}
		vecRank := make(map[int]int, len(vecOrder))
		for idx, docIdx := range vecOrder {
			vecRank[docIdx] = idx + 1
		}

		type scoredCandidate struct {
			idx       int
			breakdown HybridScoreBreakdown
		}
		var matched []scoredCandidate
		scoresByID := make(map[string]HybridScoreBreakdown, len(all))

		for i, r := range all {
			lRank := lexRank[i]
			vRank := vecRank[i]
			if lRank == 0 && vRank == 0 {
				continue
			}
			// If a lexical query was provided and LexicalWeight > 0, require either lexical match or strong vector similarity
			if len(queryTokens) > 0 && len(embedding) == 0 && lRank == 0 {
				continue
			}
			var rrf float64
			if lRank > 0 && cfg.LexicalWeight > 0 {
				rrf += cfg.LexicalWeight * (1.0 / (cfg.RRFK + float64(lRank)))
			}
			if vRank > 0 && cfg.VectorWeight > 0 {
				rrf += cfg.VectorWeight * (1.0 / (cfg.RRFK + float64(vRank)))
			}
			// Add small normalized score tie-breaker so identical RRF ranks order by exact relevance
			rrf += 1e-4*lexScores[i] + 1e-4*vecScores[i]
			if cfg.MinScore > 0 && rrf < cfg.MinScore {
				continue
			}
			id := r.String("id")
			bd := HybridScoreBreakdown{
				ID:            id,
				LexicalScore:  lexScores[i],
				LexicalRank:   lRank,
				VectorScore:   vecScores[i],
				VectorRank:    vRank,
				RRFScore:      rrf,
				PhraseMatched: phraseMatches[i],
			}
			scoresByID[id] = bd
			matched = append(matched, scoredCandidate{idx: i, breakdown: bd})
		}

		sort.SliceStable(matched, func(a, b int) bool {
			if math.Abs(matched[a].breakdown.RRFScore-matched[b].breakdown.RRFScore) <= 1e-12 {
				return matched[a].breakdown.ID < matched[b].breakdown.ID
			}
			return matched[a].breakdown.RRFScore > matched[b].breakdown.RRFScore
		})

		if cfg.TopK > 0 && len(matched) > cfg.TopK {
			matched = matched[:cfg.TopK]
		}

		mq.lastHybridScores = scoresByID
		if mq.hybridScoresPtr != nil {
			*mq.hybridScoresPtr = scoresByID
		}
		out := make([]Record, len(matched))
		for i, m := range matched {
			out[i] = all[m.idx]
		}
		return out
	}

	return mq
}

func (mq *ModelQuery[T]) resolveHybridTextColumns(sample Record, explicit []string) []string {
	if len(explicit) > 0 {
		return explicit
	}
	var cols []string
	if mq.meta != nil {
		for _, fm := range mq.meta.Fields {
			if fm.IsPrimary || fm.IsRLS || fm.SoftDelete || fm.VersionLock || fm.AutoNow || fm.AutoNowAdd {
				continue
			}
			col := fm.Column
			if strings.HasSuffix(col, "_id") || strings.HasSuffix(col, "_bidx") || col == "embedding" || col == "vector" {
				continue
			}
			cols = append(cols, col)
		}
	}
	if len(cols) > 0 {
		return cols
	}
	for k := range sample {
		if k == "id" || k == "tenant_id" || k == "created_at" || k == "updated_at" || k == "deleted_at" || k == "embedding" || k == "vector" {
			continue
		}
		cols = append(cols, k)
	}
	sort.Strings(cols)
	return cols
}

func (mq *ModelQuery[T]) resolveHybridVectorColumn(sample Record, explicit string) string {
	if clean := strings.TrimSpace(explicit); clean != "" {
		return clean
	}
	for _, candidate := range []string{"embedding", "vector", "embedding_vector"} {
		if _, ok := sample[candidate]; ok {
			return candidate
		}
	}
	return ""
}

func parseStoreHybridQuery(q string) (tokens []string, phrases [][]string) {
	q = strings.TrimSpace(q)
	if q == "" {
		return nil, nil
	}
	// Extract quoted phrases first
	inQuote := false
	var curQuote strings.Builder
	for i := 0; i < len(q); i++ {
		if q[i] == '"' {
			if inQuote {
				ph := tokenizeStoreHybridText(curQuote.String())
				if len(ph) >= 2 {
					phrases = append(phrases, ph)
				}
				curQuote.Reset()
				inQuote = false
			} else {
				inQuote = true
			}
			continue
		}
		if inQuote {
			curQuote.WriteByte(q[i])
		}
	}
	tokens = tokenizeStoreHybridText(q)
	if len(phrases) == 0 && len(tokens) >= 2 {
		phrases = append(phrases, tokens)
	}
	return tokens, phrases
}

func tokenizeStoreHybridText(s string) []string {
	var out []string
	var cur strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			cur.WriteRune(r)
		} else if cur.Len() > 0 {
			tok := stemStoreToken(cur.String())
			if tok != "" && !isStoreStopWord(tok) {
				out = append(out, tok)
			}
			cur.Reset()
		}
	}
	if cur.Len() > 0 {
		tok := stemStoreToken(cur.String())
		if tok != "" && !isStoreStopWord(tok) {
			out = append(out, tok)
		}
	}
	return out
}

func stemStoreToken(tok string) string {
	if len(tok) <= 3 {
		return tok
	}
	for _, suf := range []string{"ing", "ers", "ies", "ed", "es", "er", "ly", "s"} {
		if strings.HasSuffix(tok, suf) && len(tok)-len(suf) >= 3 {
			if suf == "ies" {
				return tok[:len(tok)-3] + "y"
			}
			return tok[:len(tok)-len(suf)]
		}
	}
	return tok
}

func isStoreStopWord(tok string) bool {
	switch tok {
	case "the", "and", "for", "with", "that", "this", "from", "are", "was", "were", "into", "unto":
		return true
	default:
		return false
	}
}

func matchPositionalPhrase(posMap map[string][]int, phrase []string, slop int) bool {
	if len(phrase) == 0 || len(posMap) == 0 {
		return false
	}
	firstPositions := posMap[phrase[0]]
	if len(firstPositions) == 0 {
		return false
	}
	if slop < 0 {
		slop = 0
	}
	for _, startPos := range firstPositions {
		cur := startPos
		matchedAll := true
		for i := 1; i < len(phrase); i++ {
			nextPositions := posMap[phrase[i]]
			foundNext := false
			for _, np := range nextPositions {
				diff := np - cur
				if diff >= 1 && diff <= 1+slop {
					cur = np
					foundNext = true
					break
				}
			}
			if !foundNext {
				matchedAll = false
				break
			}
		}
		if matchedAll {
			return true
		}
	}
	return false
}

func extractRecordFloat32Vector(r Record, col string) []float32 {
	raw, ok := r[col]
	if !ok || raw == nil {
		return nil
	}
	switch v := raw.(type) {
	case []float32:
		return append([]float32(nil), v...)
	case []float64:
		out := make([]float32, len(v))
		for i, f := range v {
			out[i] = float32(f)
		}
		return out
	case []any:
		out := make([]float32, 0, len(v))
		for _, item := range v {
			f, err := strconv.ParseFloat(fmt.Sprint(item), 32)
			if err == nil {
				out = append(out, float32(f))
			}
		}
		return out
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return nil
		}
		var out []float32
		if strings.HasPrefix(s, "[") {
			if err := json.Unmarshal([]byte(s), &out); err == nil {
				return out
			}
		}
		for _, part := range strings.Split(strings.Trim(s, "[]"), ",") {
			if f, err := strconv.ParseFloat(strings.TrimSpace(part), 32); err == nil {
				out = append(out, float32(f))
			}
		}
		return out
	}
	return nil
}

func storeCosineSimilarity(a, b []float32) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, normA, normB float64
	for i := range a {
		fa := float64(a[i])
		fb := float64(b[i])
		dot += fa * fb
		normA += fa * fa
		normB += fb * fb
	}
	if normA <= 0 || normB <= 0 {
		return 0
	}
	return dot / (math.Sqrt(normA) * math.Sqrt(normB))
}

// StoreDeterministicTextEmbedding generates an L2-normalized semantic feature-hash vector of dimension dim
// from unigrams, character trigrams, and token bigrams so semantic similarity works out-of-the-box with zero external dependencies.
func StoreDeterministicTextEmbedding(text string, dim int) []float32 {
	if dim <= 0 {
		dim = 64
	}
	vec := make([]float32, dim)
	tokens := tokenizeStoreHybridText(text)
	if len(tokens) == 0 {
		return vec
	}
	addFeature := func(feat string, weight float32) {
		h := fnv.New64a()
		_, _ = h.Write([]byte(feat))
		sum := h.Sum64()
		idx := int(sum % uint64(dim))
		sign := float32(1.0)
		if (sum>>32)&1 == 1 {
			sign = -1.0
		}
		vec[idx] += sign * weight
	}
	for i, tok := range tokens {
		addFeature("tok:"+tok, 2.0)
		if i+1 < len(tokens) {
			addFeature("bi:"+tok+"_"+tokens[i+1], 2.5)
		}
		for j := 0; j+3 <= len(tok); j++ {
			addFeature("tri:"+tok[j:j+3], 0.75)
		}
	}
	var norm float64
	for _, v := range vec {
		norm += float64(v) * float64(v)
	}
	if norm > 0 {
		inv := float32(1.0 / math.Sqrt(norm))
		for i := range vec {
			vec[i] *= inv
		}
	}
	return vec
}
