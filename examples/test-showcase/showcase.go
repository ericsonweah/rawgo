// Package testshowcase demonstrates an ordinary Go application (Order & Inventory Service)
// verified directly using github.com/ericsonweah/rawgo/primitives/test (rawgo-test) with native go test
// and zero dependency on MVC or sibling RawGo primitives.
package testshowcase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	// ErrInsufficientStock indicates requested quantity exceeds available inventory.
	ErrInsufficientStock = errors.New("insufficient stock")
	// ErrDuplicateOrder indicates an order ID has already been processed.
	ErrDuplicateOrder = errors.New("duplicate order id")
)

// AuditNotifier is a consumer-defined interface for asynchronous order audit notifications.
type AuditNotifier func(OrderReceipt) (string, error)

// OrderRequest is the input payload for placing an order.
type OrderRequest struct {
	OrderID  string `json:"order_id"`
	SKU      string `json:"sku"`
	Quantity int    `json:"quantity"`
}

// OrderReceipt is the committed result of an order placement.
type OrderReceipt struct {
	OrderID        string    `json:"order_id"`
	SKU            string    `json:"sku"`
	Quantity       int       `json:"quantity"`
	RemainingStock int       `json:"remaining_stock"`
	CommittedAt    time.Time `json:"committed_at"`
}

// InventoryService is an ordinary Go HTTP and domain service used to demonstrate rawgo-test.
type InventoryService struct {
	mu       sync.RWMutex
	stock    map[string]int
	orders   map[string]OrderReceipt
	clock    func() time.Time
	notifier AuditNotifier
	csrfTok  string
}

// NewInventoryService constructs a self-contained InventoryService.
func NewInventoryService(initialStock map[string]int, clock func() time.Time, notifier AuditNotifier) *InventoryService {
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	stockCopy := make(map[string]int, len(initialStock))
	for k, v := range initialStock {
		stockCopy[k] = v
	}
	return &InventoryService{
		stock:    stockCopy,
		orders:   make(map[string]OrderReceipt),
		clock:    clock,
		notifier: notifier,
		csrfTok:  "showcase-csrf-token-2026",
	}
}

// PlaceOrder reserves inventory atomically and dispatches an async audit notification if configured.
func (s *InventoryService) PlaceOrder(req OrderRequest) (OrderReceipt, error) {
	req.OrderID = strings.TrimSpace(req.OrderID)
	req.SKU = strings.TrimSpace(req.SKU)
	if req.OrderID == "" || req.SKU == "" || req.Quantity <= 0 {
		return OrderReceipt{}, errors.New("invalid order request")
	}

	s.mu.Lock()
	if _, exists := s.orders[req.OrderID]; exists {
		s.mu.Unlock()
		return OrderReceipt{}, fmt.Errorf("%w: %s", ErrDuplicateOrder, req.OrderID)
	}
	avail := s.stock[req.SKU]
	if avail < req.Quantity {
		s.mu.Unlock()
		return OrderReceipt{}, fmt.Errorf("%w: have %d, want %d", ErrInsufficientStock, avail, req.Quantity)
	}
	rem := avail - req.Quantity
	s.stock[req.SKU] = rem
	receipt := OrderReceipt{
		OrderID:        req.OrderID,
		SKU:            req.SKU,
		Quantity:       req.Quantity,
		RemainingStock: rem,
		CommittedAt:    s.clock(),
	}
	s.orders[req.OrderID] = receipt
	s.mu.Unlock()

	if s.notifier != nil {
		go func(rc OrderReceipt) {
			_, _ = s.notifier(rc)
		}(receipt)
	}
	return receipt, nil
}

// Handler returns a standard net/http.Handler exposing form, JSON, and catalog endpoints.
func (s *InventoryService) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /form", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "inv_session", Value: "active", Path: "/"})
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<!DOCTYPE html><html lang="en"><body><form method="POST" action="/orders"><input type="hidden" name="_csrf" value=%q></form></body></html>`, s.csrfTok)
	})

	mux.HandleFunc("GET /api/stock", func(w http.ResponseWriter, r *http.Request) {
		s.mu.RLock()
		keys := make([]string, 0, len(s.stock))
		for k := range s.stock {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		type skuRow struct {
			SKU       string `json:"sku"`
			Available int    `json:"available"`
		}
		rows := make([]skuRow, 0, len(keys))
		for _, k := range keys {
			rows = append(rows, skuRow{SKU: k, Available: s.stock[k]})
		}
		s.mu.RUnlock()

		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "ok",
			"items":  rows,
		})
	})

	mux.HandleFunc("POST /api/orders", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-CSRF-Token") != s.csrfTok {
			http.Error(w, `{"error":"invalid csrf"}`, http.StatusForbidden)
			return
		}
		var req OrderRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, `{"error":"bad json"}`, http.StatusBadRequest)
			return
		}
		receipt, err := s.PlaceOrder(req)
		if err != nil {
			code := http.StatusUnprocessableEntity
			if errors.Is(err, ErrDuplicateOrder) {
				code = http.StatusConflict
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(code)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(receipt)
	})

	return mux
}

// WaitReady simulates an asynchronous warmup task used for synctest and Eventually verification.
func WaitReady(ctx context.Context, d time.Duration) error {
	select {
	case <-time.After(d):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
