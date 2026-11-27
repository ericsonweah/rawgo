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

	"github.com/ericsonweah/rawgo/primitives/ai"
	"github.com/ericsonweah/rawgo/primitives/search"
	"github.com/ericsonweah/rawgo/primitives/vector"
)

// HybridRAGHit represents a fused BM25F + HNSW document hit produced by Reciprocal Rank Fusion (RRF).
type HybridRAGHit struct {
	ID           string            `json:"id"`
	RRFScore     float64           `json:"rrf_score"`
	BM25Rank     int               `json:"bm25_rank,omitempty"`
	BM25Score    float64           `json:"bm25_score,omitempty"`
	VectorRank   int               `json:"vector_rank,omitempty"`
	VectorScore  float32           `json:"vector_score,omitempty"`
	Shard        int               `json:"shard,omitempty"`
	OriginNodeID string            `json:"origin_node_id,omitempty"`
	Title        string            `json:"title,omitempty"`
	Snippet      string            `json:"snippet,omitempty"`
	Highlights   map[string]string `json:"highlights,omitempty"`
	Metadata     map[string]string `json:"metadata,omitempty"`
}

// HybridRAGResponse contains the fused retrieval hits and the AI-synthesized answer.
type HybridRAGResponse struct {
	TenantID           string         `json:"tenant_id,omitempty"`
	Query              string         `json:"query"`
	Hits               []HybridRAGHit `json:"hits"`
	Answer             string         `json:"answer"`
	Model              string         `json:"model,omitempty"`
	ParticipatingNodes []string       `json:"participating_nodes,omitempty"`
	ShardsQueried      int            `json:"shards_queried,omitempty"`
	Federated          bool           `json:"federated,omitempty"`
}

// FederatedRAGRequest specifies a local or cluster-wide scatter-gather Hybrid RAG query (`CLUSTER.RAG.SEARCH`).
type FederatedRAGRequest struct {
	TenantID       string              `json:"tenant_id,omitempty"`
	Query          string              `json:"query"`
	QueryVector    []float32           `json:"query_vector,omitempty"`
	TopK           int                 `json:"top_k,omitempty"`
	TermFilters    map[string][]string `json:"term_filters,omitempty"`
	MetadataFilter map[string]string   `json:"metadata_filter,omitempty"`
	Shards         []int               `json:"shards,omitempty"`
	LocalOnly      bool                `json:"local_only,omitempty"`
	SkipSynthesis  bool                `json:"skip_synthesis,omitempty"`
}

// ShardRAGQueryResponse carries one cluster node's local BM25F and HNSW hits during scatter-gather federation.
type ShardRAGQueryResponse struct {
	NodeID      string             `json:"node_id"`
	OwnedShards []int              `json:"owned_shards,omitempty"`
	SearchHits  []search.SearchHit `json:"search_hits,omitempty"`
	VectorHits  []vector.Hit       `json:"vector_hits,omitempty"`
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
	if ctxTenant := CurrentTenantID(ctx); ctxTenant != "" {
		if metadata == nil {
			metadata = make(map[string]string, 2)
		} else {
			cp := make(map[string]string, len(metadata)+2)
			for k, v := range metadata {
				cp[k] = v
			}
			metadata = cp
		}
		if strings.TrimSpace(metadata["tenant_id"]) == "" {
			metadata["tenant_id"] = ctxTenant
		}
		if strings.TrimSpace(metadata["rls_tenant_id"]) == "" {
			metadata["rls_tenant_id"] = ctxTenant
		}
	}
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

func resolveRAGRequestTenant(ctx context.Context, req *FederatedRAGRequest) (string, bool, error) {
	bypass := IsRLSBypassed(ctx)
	ctxTenant := CurrentTenantID(ctx)
	reqTenant := strings.TrimSpace(req.TenantID)
	if !bypass && reqTenant != "" && ctxTenant != "" && reqTenant != ctxTenant {
		return "", false, ErrCrossTenantAccess
	}
	activeTenant := reqTenant
	if activeTenant == "" {
		activeTenant = ctxTenant
	}
	if !bypass && activeTenant != "" {
		if fTenant := strings.TrimSpace(req.MetadataFilter["tenant_id"]); fTenant != "" && fTenant != activeTenant {
			return "", false, ErrCrossTenantAccess
		}
		if tVals := req.TermFilters["tenant_id"]; len(tVals) > 0 {
			for _, tv := range tVals {
				if strings.TrimSpace(tv) != "" && strings.TrimSpace(tv) != activeTenant {
					return "", false, ErrCrossTenantAccess
				}
			}
		}
	}
	if activeTenant != "" {
		req.TenantID = activeTenant
	}
	return activeTenant, bypass, nil
}

func ragHitAllowedForTenant(facets map[string][]string, metadata map[string]string, activeTenant string, bypassRLS bool) bool {
	if bypassRLS {
		return true
	}
	docTenant := ""
	if metadata != nil {
		docTenant = strings.TrimSpace(metadata["rls_tenant_id"])
		if docTenant == "" {
			docTenant = strings.TrimSpace(metadata["tenant_id"])
		}
	}
	if docTenant == "" && facets != nil {
		if vals := facets["rls_tenant_id"]; len(vals) > 0 {
			docTenant = strings.TrimSpace(vals[0])
		}
		if docTenant == "" {
			if vals := facets["tenant_id"]; len(vals) > 0 {
				docTenant = strings.TrimSpace(vals[0])
			}
		}
	}
	cleanActive := strings.TrimSpace(activeTenant)
	if docTenant != "" {
		return cleanActive != "" && docTenant == cleanActive
	}
	return true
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
	req := FederatedRAGRequest{
		Query:          queryText,
		TopK:           topK,
		TermFilters:    termFilters,
		MetadataFilter: metadataFilter,
		LocalOnly:      true,
		SkipSynthesis:  true,
	}
	if _, _, err := resolveRAGRequestTenant(ctx, &req); err != nil {
		return HybridRAGResponse{}, err
	}
	shardResp := app.executeLocalShardRAG(ctx, req)
	fuseReq := req
	fuseReq.SkipSynthesis = false
	return app.fuseShardRAGResponses(ctx, fuseReq, []ShardRAGQueryResponse{shardResp}, false)
}

func (app *App) executeLocalShardRAG(ctx context.Context, req FederatedRAGRequest) ShardRAGQueryResponse {
	activeTenant, bypassRLS, tenantErr := resolveRAGRequestTenant(ctx, &req)
	if tenantErr != nil {
		return ShardRAGQueryResponse{}
	}
	topK := req.TopK
	if topK <= 0 {
		topK = 5
	}
	nodeID := "node-local"
	if app.Cluster != nil && app.Cluster.NodeID() != "" {
		nodeID = app.Cluster.NodeID()
	} else if app.Search != nil && app.Search.NodeID() != "" {
		nodeID = app.Search.NodeID()
	}

	shardFilter := make(map[int]struct{}, len(req.Shards))
	for _, s := range req.Shards {
		shardFilter[s] = struct{}{}
	}
	matchesShard := func(shard int) bool {
		if len(shardFilter) == 0 {
			return true
		}
		_, ok := shardFilter[shard]
		return ok
	}

	out := ShardRAGQueryResponse{
		NodeID: nodeID,
	}
	if app.Search != nil {
		out.OwnedShards = app.Search.ShardConfig().OwnedShards
	}

	// 1. Lexical BM25F leg
	if app.Search != nil && strings.TrimSpace(req.Query) != "" {
		var sFilters []search.TermFilter
		for k, vals := range req.TermFilters {
			if len(vals) > 0 {
				sFilters = append(sFilters, search.TermFilter{Field: k, Values: vals})
			}
		}
		if sRes, err := app.Search.Search(ctx, search.SearchRequest{
			Query:           req.Query,
			Limit:           topK * 4,
			TermFilters:     sFilters,
			HighlightFields: []string{"title", "body"},
		}); err == nil {
			for _, h := range sRes.Hits {
				if !matchesShard(h.Shard) {
					continue
				}
				if !ragHitAllowedForTenant(h.Document.Facets, h.Document.Fields, activeTenant, bypassRLS) {
					continue
				}
				if len(req.MetadataFilter) > 0 {
					meta := make(map[string]string, len(h.Document.Facets))
					for k, vals := range h.Document.Facets {
						if len(vals) > 0 {
							meta[k] = strings.Join(vals, ",")
						}
					}
					matchedMeta := true
					for mk, mv := range req.MetadataFilter {
						if meta[mk] != mv && h.Document.Fields[mk] != mv {
							matchedMeta = false
							break
						}
					}
					if !matchedMeta {
						continue
					}
				}
				if h.OriginNodeID == "" {
					h.OriginNodeID = nodeID
				}
				out.SearchHits = append(out.SearchHits, h)
			}
		}
	}

	// 2. Semantic HNSW vector leg
	qVec := req.QueryVector
	if len(qVec) == 0 && app.AI != nil && strings.TrimSpace(req.Query) != "" {
		if embRes, err := app.AI.Embed(ctx, &ai.EmbedRequest{Inputs: []string{req.Query}}); err == nil && len(embRes.Embeddings) > 0 {
			qVec = float64SliceToFloat32(embRes.Embeddings[0])
		}
	}
	if app.Vectors != nil && len(qVec) > 0 {
		if vHits, err := app.Vectors.Search(vector.SearchRequest{
			Vector: qVec,
			TopK:   topK * 4,
			Filter: req.MetadataFilter,
		}); err == nil {
			for _, vh := range vHits {
				if !matchesShard(vh.Shard) {
					continue
				}
				if !ragHitAllowedForTenant(nil, vh.Metadata, activeTenant, bypassRLS) {
					continue
				}
				if !matchesRAGTermFilters(vh.Metadata, req.TermFilters) {
					continue
				}
				if vh.OriginNodeID == "" {
					vh.OriginNodeID = nodeID
				}
				out.VectorHits = append(out.VectorHits, vh)
			}
		}
	}
	return out
}

func (app *App) fuseShardRAGResponses(
	ctx context.Context,
	req FederatedRAGRequest,
	shardResponses []ShardRAGQueryResponse,
	federated bool,
) (HybridRAGResponse, error) {
	activeTenant, bypassRLS, err := resolveRAGRequestTenant(ctx, &req)
	if err != nil {
		return HybridRAGResponse{}, err
	}
	topK := req.TopK
	if topK <= 0 {
		topK = 5
	}
	const rrfK = 60.0

	nodeSet := make(map[string]struct{})
	shardSet := make(map[int]struct{})
	var searchResults []*search.SearchResult
	var vectorHitLists [][]vector.Hit

	for _, sr := range shardResponses {
		if sr.NodeID != "" {
			nodeSet[sr.NodeID] = struct{}{}
		}
		for _, s := range sr.OwnedShards {
			shardSet[s] = struct{}{}
		}
		if len(sr.SearchHits) > 0 {
			for _, sh := range sr.SearchHits {
				shardSet[sh.Shard] = struct{}{}
			}
			searchResults = append(searchResults, &search.SearchResult{
				Total: len(sr.SearchHits),
				Limit: len(sr.SearchHits),
				Hits:  sr.SearchHits,
			})
		}
		if len(sr.VectorHits) > 0 {
			for _, vh := range sr.VectorHits {
				shardSet[vh.Shard] = struct{}{}
			}
			vectorHitLists = append(vectorHitLists, sr.VectorHits)
		}
	}

	mergedBM25 := search.MergeSearchResults(searchResults, 0, topK*4, nil)
	mergedVectors := vector.MergeVectorHits(vectorHitLists, topK*4)

	byID := make(map[string]*HybridRAGHit)

	for rankIdx, h := range mergedBM25.Hits {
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
				ID:           h.ID,
				Shard:        h.Shard,
				OriginNodeID: h.OriginNodeID,
				Title:        h.Document.Fields["title"],
				Snippet:      h.Document.Fields["body"],
				Highlights:   h.Highlights,
				Metadata:     meta,
			}
			byID[h.ID] = entry
		}
		entry.BM25Rank = rank
		entry.BM25Score = h.Score
		entry.RRFScore += 1.0 / (rrfK + float64(rank))
	}

	for rankIdx, vh := range mergedVectors {
		rank := rankIdx + 1
		entry := byID[vh.ID]
		if entry == nil {
			entry = &HybridRAGHit{
				ID:           vh.ID,
				Shard:        vh.Shard,
				OriginNodeID: vh.OriginNodeID,
				Title:        vh.Metadata["title"],
				Snippet:      vh.Metadata["body"],
				Metadata:     vh.Metadata,
			}
			byID[vh.ID] = entry
		} else {
			if entry.OriginNodeID == "" && vh.OriginNodeID != "" {
				entry.OriginNodeID = vh.OriginNodeID
			}
			if len(vh.Metadata) > 0 {
				if entry.Metadata == nil {
					entry.Metadata = make(map[string]string, len(vh.Metadata))
				}
				for mk, mv := range vh.Metadata {
					if _, exists := entry.Metadata[mk]; !exists {
						entry.Metadata[mk] = mv
					}
				}
			}
		}
		entry.VectorRank = rank
		entry.VectorScore = vh.Score
		entry.RRFScore += 1.0 / (rrfK + float64(rank))
	}

	fused := make([]HybridRAGHit, 0, len(byID))
	for _, item := range byID {
		if !ragHitAllowedForTenant(nil, item.Metadata, activeTenant, bypassRLS) {
			continue
		}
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

	var answer, model string
	if !req.SkipSynthesis && app.AI != nil && strings.TrimSpace(req.Query) != "" {
		var contextBuilder strings.Builder
		for i, h := range fused {
			fmt.Fprintf(&contextBuilder, "[%d] (%s) %s: %s\n", i+1, h.ID, h.Title, h.Snippet)
		}
		genRes, err := app.AI.Generate(ctx, &ai.Request{
			SystemInstruction: "Use the retrieved context documents to answer the user query concisely.",
			Prompt:            "Context:\n" + contextBuilder.String() + "\nQuery: " + req.Query,
		})
		if err != nil {
			return HybridRAGResponse{}, err
		}
		answer = genRes.Text
		model = genRes.Model
	}

	nodes := make([]string, 0, len(nodeSet))
	for n := range nodeSet {
		nodes = append(nodes, n)
	}
	sort.Strings(nodes)
	shardsQueried := len(shardSet)
	if shardsQueried == 0 && len(nodes) > 0 {
		shardsQueried = len(nodes)
	}

	return HybridRAGResponse{
		TenantID:           activeTenant,
		Query:              req.Query,
		Hits:               fused,
		Answer:             answer,
		Model:              model,
		ParticipatingNodes: nodes,
		ShardsQueried:      shardsQueried,
		Federated:          federated,
	}, nil
}

// FederatedHybridSearchRAG executes a scatter-gather Hybrid RAG search across the local node and all
// reachable peers in `app.Cluster` (or locally if `req.LocalOnly` is true or `app.Cluster` is nil).
func (app *App) FederatedHybridSearchRAG(ctx context.Context, req FederatedRAGRequest) (HybridRAGResponse, error) {
	if _, _, err := resolveRAGRequestTenant(ctx, &req); err != nil {
		return HybridRAGResponse{}, err
	}
	if app.Cluster != nil && !req.LocalOnly {
		return app.Cluster.ScatterGatherHybridRAG(ctx, req)
	}
	shardResp := app.executeLocalShardRAG(ctx, req)
	return app.fuseShardRAGResponses(ctx, req, []ShardRAGQueryResponse{shardResp}, false)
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
