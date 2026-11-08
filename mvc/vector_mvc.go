package mvc

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"sort"
	"strings"

	"rawgo.local/primitives/ai"
	"rawgo.local/primitives/search"
	"rawgo.local/primitives/vector"
)

// HybridRAGHit represents a fused BM25F + HNSW document hit produced by Reciprocal Rank Fusion (RRF).
type HybridRAGHit struct {
	ID         string            `json:"id"`
	RRFScore   float64           `json:"rrf_score"`
	BM25Rank   int               `json:"bm25_rank,omitempty"`
	VectorRank int               `json:"vector_rank,omitempty"`
	Title      string            `json:"title,omitempty"`
	Snippet    string            `json:"snippet,omitempty"`
	Metadata   map[string]string `json:"metadata,omitempty"`
}

// HybridRAGResponse contains the fused retrieval hits and the AI-synthesized answer.
type HybridRAGResponse struct {
	Query  string         `json:"query"`
	Hits   []HybridRAGHit `json:"hits"`
	Answer string         `json:"answer"`
	Model  string         `json:"model,omitempty"`
}

func float64SliceToFloat32(in []float64) []float32 {
	out := make([]float32, len(in))
	for i, v := range in {
		out[i] = float32(v)
	}
	return out
}

func matchesRAGTermFilters(metadata map[string]string, termFilters map[string][]string) bool {
	if len(termFilters) == 0 {
		return true
	}
	for k, allowed := range termFilters {
		if len(allowed) == 0 {
			continue
		}
		rawVal, ok := metadata[k]
		if !ok {
			return false
		}
		tokens := strings.Split(rawVal, ",")
		matched := false
		for _, want := range allowed {
			wantClean := strings.TrimSpace(want)
			if rawVal == wantClean {
				matched = true
				break
			}
			for _, tok := range tokens {
				if strings.TrimSpace(tok) == wantClean {
					matched = true
					break
				}
			}
			if matched {
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

func (app *App) configureVectorIntegration(customOpts *vector.Options, persistent bool) error {
	var opts vector.Options
	if customOpts != nil {
		opts = *customOpts
	} else {
		opts = vector.Options{
			Metric:         vector.MetricCosine,
			M:              16,
			EfConstruction: 64,
			EfSearch:       32,
		}
	}

	cfgPersist, _ := app.Config.Bool("VECTOR_PERSISTENT", false)
	useDisk := (persistent || cfgPersist) && strings.TrimSpace(app.DataDir) != ""

	var idx *vector.Index
	if useDisk {
		var err error
		idx, err = vector.Open(filepath.Join(app.DataDir, "vector_index"), opts)
		if err != nil {
			return err
		}
	} else {
		idx = vector.NewMemory(opts)
	}
	app.Vectors = idx

	app.RegisterOperation("vector.upsert", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		raw, err := json.Marshal(input)
		if err != nil {
			return nil, err
		}
		var rec vector.Record
		if err := json.Unmarshal(raw, &rec); err != nil {
			return nil, err
		}
		if err := a.Vectors.Upsert(rec); err != nil {
			return nil, err
		}
		if a.Metrics != nil {
			a.Metrics.Counter("rawgo_vector_upserts_total").Inc()
		}
		return a.Vectors.Stats(), nil
	})

	app.RegisterOperation("vector.search", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		raw, err := json.Marshal(input)
		if err != nil {
			return nil, err
		}
		var req vector.SearchRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		hits, err := a.Vectors.Search(req)
		if a.Metrics != nil {
			a.Metrics.Counter("rawgo_vector_searches_total").Inc()
		}
		return hits, err
	})

	app.RegisterOperation("rag.hybrid_query", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		query, _ := input["query"].(string)
		topK := 5
		if k, ok := input["top_k"].(int); ok && k > 0 {
			topK = k
		}
		return a.HybridSearchRAG(ctx, query, topK)
	})

	return nil
}

// IndexHybridDocument indexes a document simultaneously into `app.Search` (Okapi BM25F)
// and `app.Vectors` (HNSW semantic embedding via `app.AI.Embed`).
func (app *App) IndexHybridDocument(ctx context.Context, id, title, body string, metadata map[string]string) error {
	if app.Search != nil {
		facets := make(map[string][]string, len(metadata))
		for k, v := range metadata {
			facets[k] = []string{v}
		}
		if err := app.Search.Index(ctx, search.Document{
			ID: id,
			Fields: map[string]string{
				"title": title,
				"body":  body,
			},
			Facets: facets,
		}); err != nil {
			return err
		}
	}
	if app.Vectors != nil && app.AI != nil {
		embRes, err := app.AI.Embed(ctx, &ai.EmbedRequest{
			Inputs: []string{title + "\n" + body},
		})
		if err != nil {
			return err
		}
		if len(embRes.Embeddings) > 0 && len(embRes.Embeddings[0]) > 0 {
			meta := make(map[string]string, len(metadata)+2)
			for k, v := range metadata {
				meta[k] = v
			}
			meta["title"] = title
			meta["body"] = body
			if err := app.Vectors.Upsert(vector.Record{
				ID:       id,
				Vector:   float64SliceToFloat32(embRes.Embeddings[0]),
				Metadata: meta,
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

// HybridSearchRAG executes lexical BM25F search (`app.Search`) and HNSW vector similarity
// search (`app.Vectors` + `app.AI.Embed`), fuses the rankings via Reciprocal Rank Fusion
// (RRF, k=60), and synthesizes a grounded answer via `app.AI.Generate`.
func (app *App) HybridSearchRAG(ctx context.Context, queryText string, topK int) (HybridRAGResponse, error) {
	return app.HybridSearchRAGFiltered(ctx, queryText, topK, nil, nil)
}

// HybridSearchRAGFiltered executes a filtered hybrid BM25F + HNSW RRF search and AI answer synthesis.
func (app *App) HybridSearchRAGFiltered(
	ctx context.Context,
	queryText string,
	topK int,
	termFilters map[string][]string,
	metadataFilter map[string]string,
) (HybridRAGResponse, error) {
	if topK <= 0 {
		topK = 5
	}
	const rrfK = 60.0
	byID := make(map[string]*HybridRAGHit)

	// 1. Lexical BM25F leg
	if app.Search != nil && strings.TrimSpace(queryText) != "" {
		var sFilters []search.TermFilter
		for k, vals := range termFilters {
			if len(vals) > 0 {
				sFilters = append(sFilters, search.TermFilter{Field: k, Values: vals})
			}
		}
		if sRes, err := app.Search.Search(ctx, search.SearchRequest{
			Query:       queryText,
			Limit:       topK * 2,
			TermFilters: sFilters,
		}); err == nil {
			for rankIdx, h := range sRes.Hits {
				rank := rankIdx + 1
				entry := byID[h.ID]
				if entry == nil {
					meta := make(map[string]string, len(h.Document.Facets))
					for k, vals := range h.Document.Facets {
						if len(vals) > 0 {
							meta[k] = strings.Join(vals, ",")
						}
					}
					entry = &HybridRAGHit{
						ID:       h.ID,
						Title:    h.Document.Fields["title"],
						Snippet:  h.Document.Fields["body"],
						Metadata: meta,
					}
					byID[h.ID] = entry
				}
				entry.BM25Rank = rank
				entry.RRFScore += 1.0 / (rrfK + float64(rank))
			}
		}
	}

	// 2. Semantic HNSW vector leg
	if app.Vectors != nil && app.AI != nil && strings.TrimSpace(queryText) != "" {
		if embRes, err := app.AI.Embed(ctx, &ai.EmbedRequest{Inputs: []string{queryText}}); err == nil && len(embRes.Embeddings) > 0 {
			if vHits, err := app.Vectors.Search(vector.SearchRequest{
				Vector: float64SliceToFloat32(embRes.Embeddings[0]),
				TopK:   topK * 2,
				Filter: metadataFilter,
			}); err == nil {
				vecRank := 0
				for _, vh := range vHits {
					if !matchesRAGTermFilters(vh.Metadata, termFilters) {
						continue
					}
					vecRank++
					rank := vecRank
					entry := byID[vh.ID]
					if entry == nil {
						entry = &HybridRAGHit{
							ID:       vh.ID,
							Title:    vh.Metadata["title"],
							Snippet:  vh.Metadata["body"],
							Metadata: vh.Metadata,
						}
						byID[vh.ID] = entry
					} else if len(vh.Metadata) > 0 {
						if entry.Metadata == nil {
							entry.Metadata = make(map[string]string, len(vh.Metadata))
						}
						for mk, mv := range vh.Metadata {
							if _, exists := entry.Metadata[mk]; !exists {
								entry.Metadata[mk] = mv
							}
						}
					}
					entry.VectorRank = rank
					entry.RRFScore += 1.0 / (rrfK + float64(rank))
				}
			}
		}
	}

	fused := make([]HybridRAGHit, 0, len(byID))
	for _, item := range byID {
		fused = append(fused, *item)
	}
	sort.Slice(fused, func(i, j int) bool {
		if fused[i].RRFScore != fused[j].RRFScore {
			return fused[i].RRFScore > fused[j].RRFScore
		}
		return fused[i].ID < fused[j].ID
	})
	if len(fused) > topK {
		fused = fused[:topK]
	}

	var contextBuilder strings.Builder
	for i, h := range fused {
		fmt.Fprintf(&contextBuilder, "[%d] (%s) %s: %s\n", i+1, h.ID, h.Title, h.Snippet)
	}

	var answer, model string
	if app.AI != nil {
		genRes, err := app.AI.Generate(ctx, &ai.Request{
			SystemInstruction: "Use the retrieved context documents to answer the user query concisely.",
			Prompt:            "Context:\n" + contextBuilder.String() + "\nQuery: " + queryText,
		})
		if err != nil {
			return HybridRAGResponse{}, err
		}
		answer = genRes.Text
		model = genRes.Model
	}

	return HybridRAGResponse{
		Query:  queryText,
		Hits:   fused,
		Answer: answer,
		Model:  model,
	}, nil
}

// MountVectorRoutes mounts `/api/vectors/upsert`, `/api/vectors/search`, and `/api/vectors/stats`.
func (app *App) MountVectorRoutes(prefix string) {
	if app.Router == nil || app.Vectors == nil {
		return
	}
	clean := strings.TrimRight(strings.TrimSpace(prefix), "/")
	if clean == "" {
		clean = "/api/vectors"
	}

	app.Router.Post(clean+"/upsert", func(w http.ResponseWriter, r *http.Request) {
		var rec vector.Record
		if err := json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(&rec); err != nil {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return
		}
		if err := app.Vectors.Upsert(rec); err != nil {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(app.Vectors.Stats())
	})

	app.Router.Post(clean+"/search", func(w http.ResponseWriter, r *http.Request) {
		var req vector.SearchRequest
		if err := json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(&req); err != nil {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return
		}
		hits, err := app.Vectors.Search(req)
		if err != nil {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{"hits": hits})
	})

	app.Router.Get(clean+"/stats", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(app.Vectors.Stats())
	})
}
