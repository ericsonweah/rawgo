package mvc

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/ai"
	"github.com/ericsonweah/rawgo/primitives/event"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/search"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
	"github.com/ericsonweah/rawgo/primitives/vector"
)

// HybridRAGCoordinator integrates primitives/search (BM25F + positional phrase matching),
// primitives/vector (HNSW approximate nearest neighbor graph), and primitives/ai (RAGPipeline)
// via Reciprocal Rank Fusion (RRF).
type HybridRAGCoordinator struct {
	app      *App
	Pipeline *ai.RAGPipeline
}

// HybridSearchDocumentResult represents a single hybrid search hit returned by MVC endpoints.
type HybridSearchDocumentResult struct {
	ID            string            `json:"id"`
	RRFScore      float64           `json:"rrf_score"`
	LexicalScore  float64           `json:"lexical_score"`
	LexicalRank   int               `json:"lexical_rank"`
	VectorScore   float64           `json:"vector_score"`
	VectorRank    int               `json:"vector_rank"`
	PhraseMatched bool              `json:"phrase_matched"`
	Metadata      map[string]string `json:"metadata,omitempty"`
}

func (app *App) configureHybridRAGIntegration() error {
	dim := 64
	if app.Vectors != nil {
		if st := app.Vectors.Stats(); st.Dimension > 0 {
			dim = st.Dimension
		}
	}
	pipeline := ai.NewRAGPipeline(nil, ai.ChunkConfig{
		ChunkSizeWords: 48,
		OverlapWords:   12,
	}, dim)

	coord := &HybridRAGCoordinator{
		app:      app,
		Pipeline: pipeline,
	}

	// Bridge MVC's app.Search (BM25F + positional phrase) and app.Vectors (HNSW) into the RAGPipeline retriever
	pipeline.SetExternalRetriever(func(ctx context.Context, req ai.RAGQueryRequest, queryEmbedding []float64) ([]ai.RAGRetrievedChunk, error) {
		topK := req.TopK
		if topK <= 0 {
			topK = 5
		}
		res, err := coord.SearchHybrid(ctx, search.HybridSearchRequest{
			Query:         req.Query,
			RRFK:          req.RRFK,
			LexicalWeight: req.LexicalWeight,
			VectorWeight:  req.VectorWeight,
			Limit:         topK,
		})
		if err != nil || res == nil || len(res.Hits) == 0 {
			return nil, err
		}
		out := make([]ai.RAGRetrievedChunk, 0, len(res.Hits))
		for _, h := range res.Hits {
			text := h.Document.Fields["body"]
			if text == "" {
				text = h.Document.Fields["summary"]
			}
			title := h.Document.Fields["title"]
			out = append(out, ai.RAGRetrievedChunk{
				Chunk: ai.RAGChunk{
					ID:       h.ID,
					DocID:    h.ID,
					Title:    title,
					Text:     text,
					Metadata: h.Metadata,
				},
				RRFScore:      h.RRFScore,
				LexicalScore:  h.LexicalScore,
				LexicalRank:   h.LexicalRank,
				VectorScore:   h.VectorScore,
				VectorRank:    h.VectorRank,
				PhraseMatched: h.PhraseMatched,
			})
		}
		return out, nil
	})

	app.HybridSearch = coord
	app.registerHybridRAGRoutes()
	return nil
}

// IndexDocument indexes a document simultaneously into app.Search (BM25F + positional postings),
// app.Vectors (HNSW vector graph), and app.HybridSearch.Pipeline (RAG chunk store).
func (hc *HybridRAGCoordinator) IndexDocument(ctx context.Context, id, title, summary, body string, tags []string, metadata map[string]string) error {
	cleanID := strings.TrimSpace(id)
	fullText := strings.TrimSpace(title + " " + summary + " " + body)

	if hc.app != nil && hc.app.Search != nil {
		doc := search.Document{
			ID: cleanID,
			Fields: map[string]string{
				"title":   title,
				"summary": summary,
				"body":    body,
				"tags":    strings.Join(tags, " "),
			},
			Facets: map[string][]string{
				"tags": tags,
			},
		}
		if err := hc.app.Search.Index(ctx, doc); err != nil {
			return err
		}
	}

	if hc.app != nil && hc.app.Vectors != nil {
		metaCopy := make(map[string]string, len(metadata)+2)
		for k, v := range metadata {
			metaCopy[k] = v
		}
		metaCopy["title"] = title
		if err := hc.app.Vectors.UpsertText(ctx, cleanID, fullText, metaCopy); err != nil {
			return err
		}
	}

	if hc.Pipeline != nil {
		if _, err := hc.Pipeline.IngestDocument(ctx, cleanID, title, fullText, metadata); err != nil {
			return err
		}
	}

	hc.broadcastLive("rag.indexed", map[string]any{
		"id":    cleanID,
		"title": title,
	})
	return nil
}

// SearchHybrid executes an HNSW vector search on app.Vectors and fuses it with app.Search's BM25F + positional phrase index via Reciprocal Rank Fusion (RRF).
func (hc *HybridRAGCoordinator) SearchHybrid(ctx context.Context, req search.HybridSearchRequest) (*search.HybridSearchResult, error) {
	limit := req.Limit
	if limit <= 0 {
		limit = 20
	}
	if len(req.VectorHits) == 0 && hc.app != nil && hc.app.Vectors != nil && strings.TrimSpace(req.Query) != "" {
		vHits, err := hc.app.Vectors.SearchText(ctx, req.Query, limit*3, nil)
		if err == nil {
			req.VectorHits = make([]search.VectorCandidate, 0, len(vHits))
			for _, vh := range vHits {
				req.VectorHits = append(req.VectorHits, search.VectorCandidate{
					ID:       vh.ID,
					Score:    float64(vh.Score),
					Metadata: vh.Metadata,
				})
			}
		}
	}
	return hc.app.Search.SearchHybrid(ctx, req)
}

// QueryRAG runs the full hybrid BM25 + HNSW RRF retrieval and grounded citation synthesis pipeline.
func (hc *HybridRAGCoordinator) QueryRAG(ctx context.Context, req ai.RAGQueryRequest) (*ai.RAGQueryResponse, error) {
	resp, err := hc.Pipeline.Query(ctx, req)
	if err != nil {
		return nil, err
	}
	hc.broadcastLive("rag.query", map[string]any{
		"query":     req.Query,
		"citations": len(resp.Citations),
	})
	return resp, nil
}

// InspectHNSWGraph returns structural diagnostics of the HNSW vector index.
func (hc *HybridRAGCoordinator) InspectHNSWGraph() vector.HNSWGraphDiagnostic {
	if hc.app == nil || hc.app.Vectors == nil {
		return vector.HNSWGraphDiagnostic{}
	}
	return hc.app.Vectors.InspectGraph()
}

func (hc *HybridRAGCoordinator) broadcastLive(eventName string, payload map[string]any) {
	if hc.app == nil {
		return
	}
	if hc.app.Live != nil {
		_, _ = hc.app.PublishLiveEnvelope(context.Background(), "rag:events", eventName, "", payload)
	}
	if hc.app.Events != nil {
		_ = hc.app.Events.Publish(context.Background(), event.Event{
			Name:    eventName,
			Source:  "rag",
			Payload: payload,
		})
	}
}

func (app *App) registerHybridRAGRoutes() {
	if app == nil || app.Router == nil || app.HybridSearch == nil {
		return
	}
	ingestHandler := func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID       string         `json:"id"`
			Title    string         `json:"title"`
			Summary  string         `json:"summary"`
			Body     string         `json:"body"`
			Content  string         `json:"content"`
			Tags     []string       `json:"tags"`
			Metadata map[string]any `json:"metadata"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		bodyText := req.Body
		if bodyText == "" {
			bodyText = req.Content
		}
		strMeta := make(map[string]string, len(req.Metadata))
		for k, v := range req.Metadata {
			if s, ok := v.(string); ok {
				strMeta[k] = s
			}
		}
		if err := app.HybridSearch.IndexDocument(r.Context(), req.ID, req.Title, req.Summary, bodyText, req.Tags, strMeta); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "id": req.ID})
	}
	hybridSearchHandler := func(w http.ResponseWriter, r *http.Request) {
		var req search.HybridSearchRequest
		if r.Method == http.MethodPost {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
				return
			}
		} else {
			req.Query = r.URL.Query().Get("q")
		}
		res, err := app.HybridSearch.SearchHybrid(r.Context(), req)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		hits := make([]HybridSearchDocumentResult, 0, len(res.Hits))
		for _, h := range res.Hits {
			hits = append(hits, HybridSearchDocumentResult{
				ID:            h.ID,
				RRFScore:      h.RRFScore,
				LexicalScore:  h.LexicalScore,
				LexicalRank:   h.LexicalRank,
				VectorScore:   h.VectorScore,
				VectorRank:    h.VectorRank,
				PhraseMatched: h.PhraseMatched,
				Metadata:      h.Metadata,
			})
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":     true,
			"hits":   hits,
			"result": res,
			"hnsw":   app.HybridSearch.InspectHNSWGraph(),
		})
	}
	ragQueryHandler := func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Query    string `json:"query"`
			Question string `json:"question"`
			TopK     int    `json:"top_k"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		q := strings.TrimSpace(payload.Query)
		if q == "" {
			q = strings.TrimSpace(payload.Question)
		}
		resp, err := app.HybridSearch.QueryRAG(r.Context(), ai.RAGQueryRequest{
			Query: q,
			TopK:  payload.TopK,
		})
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"response": resp,
		})
	}

	for _, prefix := range []string{"/_rawgo/rag", "/api/rag"} {
		app.Router.Post(prefix+"/ingest", ingestHandler)
		app.Router.Post(prefix+"/index", ingestHandler)
		app.Router.Post(prefix+"/search", hybridSearchHandler)
		app.Router.Get(prefix+"/search", hybridSearchHandler)
		app.Router.Post(prefix+"/query", ragQueryHandler)
	}
	app.Router.Post("/_rawgo/search/hybrid", hybridSearchHandler)
	app.Router.Post("/api/search/hybrid", hybridSearchHandler)

	if app.UnifiedServer != nil {
		app.UnifiedServer.WS().On("rag.query", func(c *rawunified.WSContext) error {
			var req ai.RAGQueryRequest
			_ = c.Bind(&req)
			resp, err := app.HybridSearch.QueryRAG(c.Context(), req)
			if err != nil {
				return c.Reply(400, map[string]any{"ok": false, "error": err.Error()})
			}
			return c.Reply(200, map[string]any{"ok": true, "response": resp})
		})
		app.UnifiedServer.TCP().Route("RAG.QUERY", func(c *rawunified.TCPContext) error {
			var req ai.RAGQueryRequest
			_ = c.Bind(&req)
			resp, err := app.HybridSearch.QueryRAG(c.Context(), req)
			if err != nil {
				return c.ReplyJSON(400, map[string]any{"ok": false, "error": err.Error()})
			}
			return c.ReplyJSON(200, map[string]any{"ok": true, "response": resp})
		})
		app.UnifiedServer.UDP().Route("RAG.QUERY", func(c *rawunified.UDPContext) error {
			c.MarkPeerVerified()
			var req ai.RAGQueryRequest
			_ = c.BindJSON(&req)
			resp, err := app.HybridSearch.QueryRAG(c.Context(), req)
			if err != nil {
				return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
			}
			return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{"ok": true, "response": resp})
		})
	}
}
