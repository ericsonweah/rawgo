// Package showcase demonstrates a realistic, ordinary Go HTTP service built
// directly on standard library net/http and github.com/ericsonweah/rawgo/primitives/redis without
// RawGo MVC or any other RawGo primitive.
package showcase

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ericsonweah/rawgo/primitives/redis"
)

// ErrOutOfStock indicates an item does not have enough inventory for the requested checkout quantity.
var ErrOutOfStock = errors.New("insufficient inventory")

// Product represents an inventory catalog item.
type Product struct {
	SKU        string `json:"sku"`
	Name       string `json:"name"`
	PriceCents int64  `json:"price_cents"`
	Stock      int64  `json:"stock"`
}

// CheckoutRequest represents a customer order request.
type CheckoutRequest struct {
	SKU      string `json:"sku"`
	Quantity int64  `json:"quantity"`
	BuyerID  string `json:"buyer_id"`
}

// CheckoutResponse reports a completed atomic reservation and stream enqueue.
type CheckoutResponse struct {
	OrderID        string `json:"order_id"`
	StreamEntryID  string `json:"stream_entry_id"`
	SKU            string `json:"sku"`
	Quantity       int64  `json:"quantity"`
	RemainingStock int64  `json:"remaining_stock"`
}

// ServiceConfig configures the standalone Redis showcase application.
type ServiceConfig struct {
	Redis           *redis.Client
	RateLimitPerSec int64
	WorkerConsumer  string
}

// Service implements an ordinary Go inventory, checkout, rate-limiting, caching,
// Pub/Sub, and Redis Streams fulfillment application using only stdlib + rawgo-redis.
type Service struct {
	rdb     *redis.Client
	ns      *redis.Namespace
	limit   int64
	mux     *http.ServeMux
	worker  *redis.StreamWorker
	ps      *redis.PubSub
	wCancel context.CancelFunc
	wDone   chan struct{}

	eventsMu     sync.Mutex
	recentEvents []string
}

// NewService constructs the HTTP service and StreamWorker without opening background loops until Start is called.
func NewService(cfg ServiceConfig) (*Service, error) {
	if cfg.Redis == nil {
		return nil, errors.New("showcase: Redis client is required")
	}
	if cfg.RateLimitPerSec <= 0 {
		cfg.RateLimitPerSec = 200
	}
	if cfg.WorkerConsumer == "" {
		cfg.WorkerConsumer = "fulfillment-worker-1"
	}

	s := &Service{
		rdb:   cfg.Redis,
		ns:    cfg.Redis.Namespace("shop"),
		limit: cfg.RateLimitPerSec,
		mux:   http.NewServeMux(),
		wDone: make(chan struct{}),
	}

	s.worker = redis.NewStreamWorker(s.rdb, redis.StreamWorkerOptions{
		Stream:        s.ns.Key("orders:stream"),
		Group:         "fulfillment-cg",
		Consumer:      cfg.WorkerConsumer,
		EnsureGroup:   true,
		StartID:       "0",
		BatchSize:     16,
		BlockDuration: 50 * time.Millisecond,
		ClaimInterval: 200 * time.Millisecond,
		ClaimMinIdle:  500 * time.Millisecond,
	}, s.processFulfillmentMessage)

	s.registerRoutes()
	return s, nil
}

// Start connects to Redis, subscribes to live order notifications, and launches the Streams worker.
func (s *Service) Start(ctx context.Context) error {
	if err := s.rdb.Connect(ctx); err != nil {
		return err
	}
	ps, err := s.rdb.NewPubSub(ctx, redis.PubSubOptions{ChannelBufferSize: 128})
	if err != nil {
		return err
	}
	if err := ps.Subscribe(ctx, s.ns.Key("events:orders")); err != nil {
		_ = ps.Close()
		return err
	}
	s.ps = ps

	runCtx, cancel := context.WithCancel(context.Background())
	s.wCancel = cancel

	go func() {
		for msg := range ps.Channel() {
			s.eventsMu.Lock()
			s.recentEvents = append(s.recentEvents, msg.Payload)
			if len(s.recentEvents) > 32 {
				s.recentEvents = s.recentEvents[len(s.recentEvents)-32:]
			}
			s.eventsMu.Unlock()
		}
	}()

	go func() {
		defer close(s.wDone)
		_ = s.worker.Run(runCtx)
	}()

	return nil
}

// Shutdown cleanly stops the Streams worker, closes the Pub/Sub socket, and closes the Redis pool.
func (s *Service) Shutdown(ctx context.Context) error {
	if s.wCancel != nil {
		s.wCancel()
	}
	s.worker.Stop()
	select {
	case <-s.wDone:
	case <-ctx.Done():
	}
	if s.ps != nil {
		_ = s.ps.Close()
	}
	return s.rdb.Close()
}

// Handler returns the standard library http.Handler wrapped with Redis sliding-window rate limiting.
func (s *Service) Handler() http.Handler {
	return s.rateLimitMiddleware(s.mux)
}

func (s *Service) registerRoutes() {
	s.mux.HandleFunc("GET /healthz", s.handleHealth)
	s.mux.HandleFunc("GET /metrics/redis", s.handleMetrics)
	s.mux.HandleFunc("PUT /products/{sku}", s.handleUpsertProduct)
	s.mux.HandleFunc("GET /products/{sku}", s.handleGetProduct)
	s.mux.HandleFunc("POST /checkout", s.handleCheckout)
	s.mux.HandleFunc("GET /orders/{id}", s.handleGetReceipt)
	s.mux.HandleFunc("POST /admin/reconcile", s.handleReconcile)
}

func (s *Service) rateLimitMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			next.ServeHTTP(w, r)
			return
		}
		clientIP := r.Header.Get("X-Client-ID")
		if clientIP == "" {
			host, _, err := net.SplitHostPort(r.RemoteAddr)
			if err == nil && host != "" {
				clientIP = host
			} else {
				clientIP = "anon"
			}
		}
		rlKey := s.ns.Key("ratelimit:" + clientIP)
		dec, err := s.rdb.AllowSlidingWindow(r.Context(), rlKey, s.limit, time.Second)
		if err == nil {
			w.Header().Set("X-RateLimit-Limit", strconv.FormatInt(dec.Limit, 10))
			w.Header().Set("X-RateLimit-Remaining", strconv.FormatInt(dec.Remaining, 10))
			if !dec.Allowed {
				w.Header().Set("Retry-After", "1")
				writeJSON(w, http.StatusTooManyRequests, map[string]any{
					"error":         "rate limit exceeded",
					"retry_after_ms": dec.RetryAfter.Milliseconds(),
				})
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// SeedProduct stores product metadata and initial stock in Redis and invalidates cached JSON.
func (s *Service) SeedProduct(ctx context.Context, p Product) error {
	pipe := s.rdb.Pipeline()
	pipe.HSet(s.ns.Key("product:"+p.SKU),
		"sku", p.SKU,
		"name", p.Name,
		"price_cents", p.PriceCents,
	)
	pipe.Set(s.ns.Key("stock:"+p.SKU), p.Stock, 0)
	pipe.Del(s.ns.Key("cache:product:" + p.SKU))
	_, err := pipe.Exec(ctx)
	return err
}

func (s *Service) handleUpsertProduct(w http.ResponseWriter, r *http.Request) {
	sku := strings.TrimSpace(r.PathValue("sku"))
	var p Product
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	p.SKU = sku
	if err := s.SeedProduct(r.Context(), p); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *Service) handleGetProduct(w http.ResponseWriter, r *http.Request) {
	sku := strings.TrimSpace(r.PathValue("sku"))
	cacheKey := s.ns.Key("cache:product:" + sku)

	// Cache-aside pattern via RememberBytes
	raw, err := s.rdb.RememberBytes(r.Context(), cacheKey, 5*time.Second, func(ctx context.Context) ([]byte, error) {
		meta, err := s.rdb.HGetAll(ctx, s.ns.Key("product:"+sku))
		if err != nil {
			return nil, err
		}
		if len(meta) == 0 {
			return nil, redis.ErrNil
		}
		stock, err := s.rdb.GetInt64(ctx, s.ns.Key("stock:"+sku))
		if err != nil && !redis.IsNil(err) {
			return nil, err
		}
		price, _ := strconv.ParseInt(meta["price_cents"], 10, 64)
		return json.Marshal(Product{
			SKU:        sku,
			Name:       meta["name"],
			PriceCents: price,
			Stock:      stock,
		})
	})
	if redis.IsNil(err) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "product not found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

func (s *Service) handleCheckout(w http.ResponseWriter, r *http.Request) {
	var req CheckoutRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.SKU == "" || req.Quantity <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "valid sku and positive quantity required"})
		return
	}

	stockKey := s.ns.Key("stock:" + req.SKU)
	cacheKey := s.ns.Key("cache:product:" + req.SKU)
	var remaining int64

	// Optimistic WATCH / MULTI / EXEC ensures zero overselling even under heavy contention!
	_, err := s.rdb.RunTxWithRetry(r.Context(), 16, []string{stockKey}, func(conn *redis.PinnedConn, pipe *redis.Pipeline) error {
		curStock, gErr := conn.GetInt64(r.Context(), stockKey)
		if gErr != nil {
			return gErr
		}
		if curStock < req.Quantity {
			return ErrOutOfStock
		}
		remaining = curStock - req.Quantity
		pipe.Set(stockKey, remaining, 0)
		pipe.Del(cacheKey)
		return nil
	})
	if errors.Is(err, ErrOutOfStock) || redis.IsNil(err) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "out of stock"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}

	var idBytes [8]byte
	_, _ = rand.Read(idBytes[:])
	orderID := "ord_" + hex.EncodeToString(idBytes[:])

	entryID, err := s.rdb.XAdd(r.Context(), redis.XAddArgs{
		Stream: s.ns.Key("orders:stream"),
		MaxLen: 10000,
		Approx: true,
		Values: []any{
			"order_id", orderID,
			"sku", req.SKU,
			"qty", req.Quantity,
			"buyer_id", req.BuyerID,
		},
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	_, _ = s.rdb.Publish(r.Context(), s.ns.Key("events:orders"), fmt.Sprintf("%s:%s:%d", orderID, req.SKU, req.Quantity))

	writeJSON(w, http.StatusCreated, CheckoutResponse{
		OrderID:        orderID,
		StreamEntryID:  entryID,
		SKU:            req.SKU,
		Quantity:       req.Quantity,
		RemainingStock: remaining,
	})
}

func (s *Service) processFulfillmentMessage(ctx context.Context, msg redis.StreamMessage) error {
	orderID := msg.Values["order_id"]
	if orderID == "" {
		return nil
	}
	_, err := s.rdb.HSet(ctx, s.ns.Key("receipt:"+orderID),
		"order_id", orderID,
		"sku", msg.Values["sku"],
		"qty", msg.Values["qty"],
		"buyer_id", msg.Values["buyer_id"],
		"status", "fulfilled",
		"stream_id", msg.ID,
	)
	return err
}

func (s *Service) handleGetReceipt(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	rec, err := s.rdb.HGetAll(r.Context(), s.ns.Key("receipt:"+id))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if len(rec) == 0 {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "receipt pending or not found"})
		return
	}
	writeJSON(w, http.StatusOK, rec)
}

func (s *Service) handleReconcile(w http.ResponseWriter, r *http.Request) {
	lock, ok, err := s.rdb.TryLock(r.Context(), s.ns.Key("lock:reconcile"), 5*time.Second)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if !ok {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "reconciliation already in progress"})
		return
	}
	defer func() { _ = lock.Unlock(context.Background()) }()

	var totalReceipts int
	it := s.rdb.NewScanIterator(s.ns.Key("receipt:*"), 50)
	for it.Next(r.Context()) {
		totalReceipts++
	}
	if err := it.Err(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":         "reconciled",
		"receipts_count": totalReceipts,
	})
}

func (s *Service) handleHealth(w http.ResponseWriter, r *http.Request) {
	if err := s.rdb.HealthCheck(r.Context()); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unhealthy", "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Service) handleMetrics(w http.ResponseWriter, _ *http.Request) {
	s.eventsMu.Lock()
	evCount := len(s.recentEvents)
	s.eventsMu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{
		"redis_url":     s.rdb.Options().RedactedURL(),
		"metrics":       s.rdb.MetricsSnapshot(),
		"stream_worker": s.worker.Stats(),
		"pubsub_events": evCount,
	})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
