// Package cacheshowcase demonstrates an ordinary Go net/http service consuming
// rawgo-cache directly with zero MVC bootstrap and zero sibling RawGo primitives.
package cacheshowcase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ericsonweah/rawgo/primitives/cache"
)

// Product is a domain model cached via compile-time Go generics (TypedCache[Product]).
type Product struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	PriceCents  int64  `json:"price_cents"`
	Stock       int    `json:"stock"`
}

// Service is a standalone standard-library Go HTTP service powered solely by rawgo-cache.
type Service struct {
	Cache    *cache.Cache
	Backend  *cache.FileBackend
	Products *cache.TypedCache[Product]

	originHits atomic.Int64
	dbMu       sync.RWMutex
	db         map[string]Product
}

// NewService constructs a standalone Service backed by an encrypted, compressed FileBackend L2 tier.
func NewService(diskPath string, encryptionKey []byte) (*Service, error) {
	fb, err := cache.NewFileBackend(cache.FileBackendOptions{
		Path:       diskPath,
		SyncWrites: true,
	})
	if err != nil {
		return nil, err
	}

	c, err := cache.NewChecked(cache.Options{
		MaxCapacity:            2048,
		MaxBytes:               16 << 20,
		DefaultTTL:             2 * time.Minute,
		NegativeTTL:            15 * time.Second,
		TTLJitterRatio:         0.05,
		RefreshAheadRatio:      0.2,
		Policy:                 cache.PolicyClockTinyLFU,
		RejectColdAdmissions:   true,
		CompressThresholdBytes: 128,
		EncryptionKey:          encryptionKey,
	})
	if err != nil {
		_ = fb.Close()
		return nil, err
	}
	c.WithDistributedBackend(fb)

	s := &Service{
		Cache:    c,
		Backend:  fb,
		Products: cache.NewTyped[Product](c, "product:"),
		db: map[string]Product{
			"p-100": {
				ID:          "p-100",
				Name:        "RawGo Edge Gateway",
				Description: strings.Repeat("Zero-dependency high-throughput Go appliance. ", 6),
				PriceCents:  29900,
				Stock:       25,
			},
			"p-200": {
				ID:          "p-200",
				Name:        "RawGo Telemetry Collector",
				Description: strings.Repeat("Low-latency structured observability collector. ", 6),
				PriceCents:  14900,
				Stock:       50,
			},
		},
	}
	return s, nil
}

// OriginHits returns how many times the simulated database origin was queried.
func (s *Service) OriginHits() int64 {
	return s.originHits.Load()
}

// Close cleanly shuts down the Cache and persistent FileBackend.
func (s *Service) Close() error {
	err1 := s.Cache.Close()
	err2 := s.Backend.Close()
	if err1 != nil {
		return err1
	}
	return err2
}

// Handler returns a standard Go net/http.Handler with ETag caching, tenant namespaces, and health checks.
func (s *Service) Handler() http.Handler {
	mux := http.NewServeMux()

	catalogHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.originHits.Add(1)
		s.dbMu.RLock()
		items := make([]Product, 0, len(s.db))
		for _, p := range s.db {
			items = append(items, p)
		}
		s.dbMu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"products": items})
	})

	// Cache GET /api/catalog with SHA-256 ETags, 304 Not Modified, and automatic Auth/Cookie bypass
	mux.Handle("GET /api/catalog", s.Cache.HTTPMiddleware(cache.HTTPCacheOptions{
		TTL:      time.Minute,
		StaleTTL: 30 * time.Second,
		Tags:     []string{"catalog"},
	})(catalogHandler))

	mux.HandleFunc("GET /api/products/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		prod, err := cache.RememberTypedSWR[Product](r.Context(), s.Cache, "product:"+id, time.Minute, 30*time.Second, func(ctx context.Context) (Product, error) {
			s.originHits.Add(1)
			s.dbMu.RLock()
			p, ok := s.db[id]
			s.dbMu.RUnlock()
			if !ok {
				return Product{}, cache.ErrNotFound
			}
			return p, nil
		}, "catalog", "product:"+id)
		if errors.Is(err, cache.ErrNotFound) {
			http.Error(w, "product not found", http.StatusNotFound)
			return
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(prod)
	})

	mux.HandleFunc("POST /api/products/{id}/price", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		var body struct {
			PriceCents int64 `json:"price_cents"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		s.dbMu.Lock()
		p, ok := s.db[id]
		if !ok {
			s.dbMu.Unlock()
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		p.PriceCents = body.PriceCents
		s.db[id] = p
		s.dbMu.Unlock()

		// Tag invalidation evicts both product:{id} and HTTP /api/catalog responses
		_, _ = s.Cache.InvalidateTag(r.Context(), "catalog")
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("POST /api/tenants/{tenant}/quota/consume", func(w http.ResponseWriter, r *http.Request) {
		ns := s.Cache.Namespace("tenant:" + r.PathValue("tenant")).Sub("quotas")
		used, err := ns.Increment(r.Context(), "api_calls", 1)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"tenant":%q,"used":%d}`, r.PathValue("tenant"), used)
	})

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		hs := s.Cache.CheckHealth(r.Context())
		code := http.StatusOK
		if !hs.Healthy {
			code = http.StatusServiceUnavailable
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"health": hs,
			"stats":  s.Cache.Stats(),
		})
	})

	return mux
}
