package mvc

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/search"
)

func (app *App) configureSearchIntegration(customOpts *search.Options, persistent bool) error {
	var opts search.Options
	if customOpts != nil {
		opts = *customOpts
	} else {
		opts = search.Options{
			DefaultHighlightFields: []string{"title", "summary", "body"},
		}
	}

	cfgPersist, _ := app.Config.Bool("SEARCH_PERSISTENT", false)
	useDisk := (persistent || cfgPersist) && strings.TrimSpace(app.DataDir) != ""

	var eng *search.Engine
	if useDisk {
		var err error
		eng, err = search.Open(filepath.Join(app.DataDir, "search_index"), opts)
		if err != nil {
			return err
		}
	} else {
		eng = search.NewMemory(opts)
	}
	app.Search = eng

	// Register reusable MVC business operations for HTTP controllers, CLI commands, and queue jobs.
	app.RegisterOperation("search.index", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		id, _ := input["id"].(string)
		fields := make(map[string]string)
		switch f := input["fields"].(type) {
		case map[string]string:
			fields = f
		case map[string]any:
			for k, v := range f {
				if s, ok := v.(string); ok {
					fields[k] = s
				}
			}
		}
		facets := make(map[string][]string)
		switch fc := input["facets"].(type) {
		case map[string][]string:
			facets = fc
		case map[string]any:
			for k, v := range fc {
				switch arr := v.(type) {
				case []string:
					facets[k] = arr
				case []any:
					for _, item := range arr {
						if s, ok := item.(string); ok {
							facets[k] = append(facets[k], s)
						}
					}
				case string:
					facets[k] = []string{arr}
				}
			}
		}
		doc := search.Document{
			ID:     id,
			Fields: fields,
			Facets: facets,
		}
		if err := a.Search.Index(ctx, doc); err != nil {
			if a.Metrics != nil {
				a.Metrics.Counter("rawgo_search_errors_total").Inc()
			}
			return nil, err
		}
		if a.Metrics != nil {
			a.Metrics.Counter("rawgo_search_indexed_total").Inc()
		}
		return a.Search.Stats(), nil
	})

	app.RegisterOperation("search.query", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		qStr, _ := input["query"].(string)
		limit := 20
		if l, ok := input["limit"].(int); ok && l > 0 {
			limit = l
		}
		var facetReqs []search.FacetRequest
		switch fv := input["facets"].(type) {
		case []string:
			for _, name := range fv {
				facetReqs = append(facetReqs, search.FacetRequest{Field: name})
			}
		case []search.FacetRequest:
			facetReqs = fv
		}
		res, err := a.Search.Search(ctx, search.SearchRequest{
			Query:  qStr,
			Limit:  limit,
			Facets: facetReqs,
		})
		if a.Metrics != nil {
			a.Metrics.Counter("rawgo_search_queries_total").Inc()
			if err != nil {
				a.Metrics.Counter("rawgo_search_errors_total").Inc()
			}
		}
		return res, err
	})

	return nil
}

// MountSearchRoutes mounts GET/POST query, POST document indexing, and GET stats routes
// onto app.Router under prefix (default `/api/search`).
func (app *App) MountSearchRoutes(prefix string) {
	if app.Router == nil || app.Search == nil {
		return
	}
	clean := strings.TrimRight(strings.TrimSpace(prefix), "/")
	if clean == "" {
		clean = "/api/search"
	}

	app.Router.Get(clean, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("q")
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		var facets []search.FacetRequest
		for _, f := range r.URL.Query()["facet"] {
			if trimmed := strings.TrimSpace(f); trimmed != "" {
				facets = append(facets, search.FacetRequest{Field: trimmed})
			}
		}
		res, err := app.Search.Search(r.Context(), search.SearchRequest{
			Query:  q,
			Limit:  limit,
			Offset: offset,
			Facets: facets,
		})
		if app.Metrics != nil {
			app.Metrics.Counter("rawgo_search_queries_total").Inc()
		}
		if err != nil {
			status := http.StatusInternalServerError
			if errors.Is(err, search.ErrInvalidQuery) {
				status = http.StatusBadRequest
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	})

	app.Router.Post(clean+"/query", func(w http.ResponseWriter, r *http.Request) {
		var req search.SearchRequest
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return
		}
		res, err := app.Search.Search(r.Context(), req)
		if app.Metrics != nil {
			app.Metrics.Counter("rawgo_search_queries_total").Inc()
		}
		if err != nil {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	})

	app.Router.Post(clean+"/documents", func(w http.ResponseWriter, r *http.Request) {
		var doc search.Document
		if err := json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(&doc); err != nil {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return
		}
		if err := app.Search.Index(r.Context(), doc); err != nil {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return
		}
		if app.Metrics != nil {
			app.Metrics.Counter("rawgo_search_indexed_total").Inc()
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(app.Search.Stats())
	})

	app.Router.Get(clean+"/stats", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(app.Search.Stats())
	})
}

// BuildSearchBlockMaxWANDIndex builds a Ding-Suel 64-doc block-partitioned Block-Max WAND index (search v0.2.0).
func (app *App) BuildSearchBlockMaxWANDIndex(docs []search.Document, k1, b float64) *search.BlockMaxWANDIndex {
	return search.BuildBlockMaxWANDIndex(docs, k1, b)
}

// NewSearchAutocompleteSuggester constructs a prefix + Damerau-Levenshtein <= 1 suggester (search v0.2.0).
func (app *App) NewSearchAutocompleteSuggester(maxTopKPerPrefix int) *search.AutocompleteSuggester {
	return search.NewAutocompleteSuggester(maxTopKPerPrefix)
}
