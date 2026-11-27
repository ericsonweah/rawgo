package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ericsonweah/rawgo/primitives/support"
)

// ReleaseAsset represents a deployable software artifact in the standalone showcase.
type ReleaseAsset struct {
	ID        string                   `json:"id"`
	Service   string                   `json:"service"`
	Slug      string                   `json:"slug"`
	Env       string                   `json:"env"`
	SizeBytes int64                    `json:"size_bytes"`
	HumanSize string                   `json:"human_size"`
	TokenMask string                   `json:"token_mask"`
	Notes     support.Optional[string] `json:"notes"`
}

// ReleaseTransformInput represents incoming raw payload data for pipeline normalization.
type ReleaseTransformInput struct {
	RawService string            `json:"raw_service"`
	SecretKey  string            `json:"secret_key"`
	SizeBytes  int64             `json:"size_bytes"`
	Notes      *string           `json:"notes,omitempty"`
	Tags       []string          `json:"tags"`
	Metadata   map[string]any    `json:"metadata"`
}

// NewShowcaseServer constructs a standalone net/http server demonstrating rawgo-support
// without RawGo MVC or any third-party package.
func NewShowcaseServer() http.Handler {
	mux := http.NewServeMux()

	catalog := []ReleaseAsset{
		{
			ID:        "rel-101",
			Service:   "HTTPGatewayRouter",
			Slug:      support.Slugify("HTTPGatewayRouter v2.4"),
			Env:       "prod",
			SizeBytes: 15728640,
			HumanSize: support.HumanBytes(15728640),
			TokenMask: support.MaskSensitive("rk_live_9876543210abcdef", 4, 4),
			Notes:     support.Some("Primary edge ingress release"),
		},
		{
			ID:        "rel-102",
			Service:   "BillingInvoiceWorker",
			Slug:      support.Slugify("BillingInvoiceWorker v1.9"),
			Env:       "prod",
			SizeBytes: 8388608,
			HumanSize: support.HumanBytes(8388608),
			TokenMask: support.MaskSensitive("rk_live_1122334455667788", 4, 4),
			Notes:     support.None[string](),
		},
		{
			ID:        "rel-103",
			Service:   "AuditStreamProcessor",
			Slug:      support.Slugify("AuditStreamProcessor v3.0-rc1"),
			Env:       "staging",
			SizeBytes: 4194304,
			HumanSize: support.HumanBytes(4194304),
			TokenMask: support.MaskSensitive("rk_test_abcdef0123456789", 4, 4),
			Notes:     support.Some("Staging soak test"),
		},
	}

	var sfGroup support.Group[string, map[string]any]
	var summaryLoads atomic.Int32

	pipeline := support.NewPipeline[ReleaseTransformInput]().
		Pipe("normalize_service", func(ctx context.Context, in ReleaseTransformInput) (ReleaseTransformInput, error) {
			in.RawService = strings.TrimSpace(in.RawService)
			if in.RawService == "" {
				return in, errors.New("raw_service is required")
			}
			in.RawService = support.SnakeCase(in.RawService)
			return in, nil
		}).
		Pipe("deduplicate_tags", func(ctx context.Context, in ReleaseTransformInput) (ReleaseTransformInput, error) {
			tagSet := support.NewSet(in.Tags...)
			tagSet.Add("verified")
			in.Tags = tagSet.SortedValues(strings.Compare)
			return in, nil
		}).
		When("mask_secret", func(in ReleaseTransformInput) bool { return in.SecretKey != "" }, func(ctx context.Context, in ReleaseTransformInput) (ReleaseTransformInput, error) {
			in.SecretKey = support.MaskSensitive(in.SecretKey, 3, 3)
			return in, nil
		})

	mux.HandleFunc("GET /api/releases", func(w http.ResponseWriter, r *http.Request) {
		envFilter := strings.TrimSpace(r.URL.Query().Get("env"))
		page, _ := support.CoerceInt64(r.URL.Query().Get("page"))
		if page <= 0 {
			page = 1
		}
		perPage, _ := support.CoerceInt64(r.URL.Query().Get("per_page"))
		if perPage <= 0 {
			perPage = 2
		}

		filtered := catalog
		if envFilter != "" {
			seq := support.FilterSeq(support.SeqFromSlice(catalog), func(item ReleaseAsset) bool {
				return item.Env == envFilter
			})
			filtered = support.CollectSeq(seq)
		}

		paginated := support.PaginateSlice(filtered, int(page), int(perPage))
		byEnv := support.GroupBy(catalog, func(a ReleaseAsset) string { return a.Env })
		envCounts := make(map[string]int, len(byEnv))
		for k, v := range byEnv {
			envCounts[k] = len(v)
		}

		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"page":       paginated,
			"env_counts": envCounts,
		})
	})

	mux.HandleFunc("POST /api/transform", func(w http.ResponseWriter, r *http.Request) {
		var input ReleaseTransformInput
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		transformed, err := pipeline.Execute(r.Context(), input)
		if err != nil {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusUnprocessableEntity)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return
		}

		flatMeta, err := support.FlattenMap(transformed.Metadata)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"service_snake": transformed.RawService,
			"service_kebab": support.KebabCase(transformed.RawService),
			"secret_masked": transformed.SecretKey,
			"human_size":    support.HumanBytes(transformed.SizeBytes),
			"tags":          transformed.Tags,
			"flat_metadata": flatMeta,
			"notes":          support.FromPtr(transformed.Notes),
		})
	})

	mux.HandleFunc("GET /api/parallel-verify", func(w http.ResponseWriter, r *http.Request) {
		res, err, shared := sfGroup.Do(r.Context(), "cluster-checksum", func(ctx context.Context) (map[string]any, error) {
			loads := summaryLoads.Add(1)
			digests, err := support.ParallelMap(ctx, catalog, 2, func(ctx context.Context, idx int, item ReleaseAsset) (string, error) {
				return fmt.Sprintf("%d:%s:%s", idx, item.ID, item.HumanSize), nil
			})
			if err != nil {
				return nil, err
			}
			return map[string]any{
				"digests":    digests,
				"load_count": loads,
			}, nil
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"result": res,
			"shared": shared,
		})
	})

	return mux
}

func main() {
	addr := ":8096"
	if envAddr := os.Getenv("PORT"); envAddr != "" {
		addr = ":" + envAddr
	}
	srv := &http.Server{
		Addr:              addr,
		Handler:           NewShowcaseServer(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	fmt.Printf("rawgo-support standalone showcase listening on %s\n", addr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintf(os.Stderr, "server error: %v\n", err)
		os.Exit(1)
	}
}
