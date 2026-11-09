package vector

import (
	"context"
	"hash/fnv"
	"math"
	"sort"
	"strings"
	"unicode"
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

// DeterministicTextEmbedding generates an L2-normalized semantic feature-hash vector of dimension dim
// from unigrams, token bigrams, and character trigrams.
func DeterministicTextEmbedding(text string, dim int) []float32 {
	if dim <= 0 {
		dim = 64
	}
	vec := make([]float32, dim)
	tokens := tokenizeVectorText(text)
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

// UpsertText embeds text using DeterministicTextEmbedding at the Index's configured dimension and upserts it into the HNSW graph.
func (idx *Index) UpsertText(ctx context.Context, id, text string, metadata map[string]string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	idx.mu.RLock()
	dim := idx.opts.Dimension
	idx.mu.RUnlock()
	if dim <= 0 {
		dim = 64
	}
	emb := DeterministicTextEmbedding(text, dim)
	return idx.Upsert(Record{
		ID:       id,
		Vector:   emb,
		Metadata: metadata,
	})
}

// SearchText embeds queryText using DeterministicTextEmbedding and executes an HNSW approximate nearest-neighbor search.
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
	emb := DeterministicTextEmbedding(queryText, dim)
	return idx.Search(SearchRequest{
		Vector: emb,
		TopK:   topK,
		Filter: filter,
	})
}

// HybridFuseHits fuses a ranked list of lexical BM25 document IDs with HNSW vector Hits via Reciprocal Rank Fusion (RRF).
func HybridFuseHits(rrfK float64, lexicalIDs []string, vectorHits []Hit) []Hit {
	if rrfK <= 0 {
		rrfK = 60.0
	}
	scores := make(map[string]float64)
	metaByID := make(map[string]map[string]string)
	for i, id := range lexicalIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		scores[id] += 1.0 / (rrfK + float64(i+1))
	}
	for i, vh := range vectorHits {
		scores[vh.ID] += 1.0/(rrfK+float64(i+1)) + 1e-5*float64(vh.Score)
		if len(vh.Metadata) > 0 {
			metaByID[vh.ID] = vh.Metadata
		}
	}
	out := make([]Hit, 0, len(scores))
	for id, sc := range scores {
		out = append(out, Hit{
			ID:       id,
			Score:    float32(sc),
			Metadata: metaByID[id],
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func tokenizeVectorText(s string) []string {
	var out []string
	var cur strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			cur.WriteRune(r)
		} else if cur.Len() > 0 {
			tok := stemVectorToken(cur.String())
			if len(tok) >= 2 {
				out = append(out, tok)
			}
			cur.Reset()
		}
	}
	if cur.Len() > 0 {
		tok := stemVectorToken(cur.String())
		if len(tok) >= 2 {
			out = append(out, tok)
		}
	}
	return out
}

func stemVectorToken(tok string) string {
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
