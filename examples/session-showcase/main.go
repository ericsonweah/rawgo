// Command session-showcase demonstrates standalone usage of rawgo-session
// (github.com/ericsonweah/rawgo/primitives/session) in an ordinary Go net/http application
// without RawGo MVC or any sibling primitive.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/session"
)

// CheckoutCart is stored in the session using compile-time generic SetTyped/GetTyped.
type CheckoutCart struct {
	Items []string `json:"items"`
	Total int      `json:"total"`
}

// NewStandaloneMux builds a standalone net/http handler protected by rawgo-session
// Middleware, CSRFMiddleware, and RequireRecentAuthMiddleware.
func NewStandaloneMux(mgr *session.Manager) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /csrf", func(w http.ResponseWriter, r *http.Request) {
		s := session.FromContext(r.Context())
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"csrf_token": s.CSRFToken(),
			"session_id": s.ID()[:8],
		})
	})

	mux.HandleFunc("POST /cart/add", func(w http.ResponseWriter, r *http.Request) {
		s := session.FromContext(r.Context())
		item := strings.TrimSpace(r.URL.Query().Get("item"))
		if item == "" {
			item = "rawgo-book"
		}
		cart, _ := session.GetTyped[CheckoutCart](s, "cart")
		cart.Items = append(cart.Items, item)
		cart.Total += 2500
		if err := session.SetTyped(s, "cart", cart); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.Increment("cart_updates", 1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(cart)
	})

	mux.HandleFunc("POST /login", func(w http.ResponseWriter, r *http.Request) {
		s := session.FromContext(r.Context())
		userID := strings.TrimSpace(r.URL.Query().Get("user"))
		if userID == "" {
			userID = "alice"
		}
		// Rotate session ID on login while preserving the pre-auth shopping cart and original AbsoluteExpiresAt
		if err := s.Regenerate(r.Context()); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		s.SetUserID(userID)
		if dev := r.Header.Get("X-Device-Name"); dev != "" {
			s.SetDeviceName(dev)
		}
		s.AddFlash("success", "Authenticated as "+userID)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"user_id":    s.UserID(),
			"csrf_token": s.CSRFToken(),
			"version":    s.Version(),
		})
	})

	mux.HandleFunc("GET /me", func(w http.ResponseWriter, r *http.Request) {
		s := session.FromContext(r.Context())
		if s.UserID() == "" {
			http.Error(w, "unauthenticated", http.StatusUnauthorized)
			return
		}
		cart, _ := session.GetTyped[CheckoutCart](s, "cart")
		devices, _ := mgr.ListUserSessions(r.Context(), s.UserID(), s.ID())
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"user_id":      s.UserID(),
			"cart":         cart,
			"cart_updates": s.GetInt("cart_updates", 0),
			"flashes":      s.PopFlashes(),
			"devices":       len(devices),
		})
	})

	mux.Handle("POST /sudo/api-keys/rotate", mgr.RequireRecentAuthMiddleware(15*time.Minute, nil)(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("api-key-rotated"))
		}),
	))

	mux.HandleFunc("POST /logout", func(w http.ResponseWriter, r *http.Request) {
		s := session.FromContext(r.Context())
		_ = s.Destroy(r.Context())
		w.WriteHeader(http.StatusNoContent)
	})

	return mgr.Middleware(mgr.CSRFMiddleware(nil)(mux))
}

func runDemo() error {
	mgr, err := session.NewManager(session.Options{
		Store:              session.NewBoundedMemoryStore(4096),
		Secret:             []byte("standalone-showcase-secret-32b!!"),
		CookieName:         "showcase_sid",
		IdleTimeout:        30 * time.Minute,
		AbsoluteLifetime:   12 * time.Hour,
		BindUserAgent:      true,
		MaxSessionsPerUser: 3,
	})
	if err != nil {
		return err
	}

	handler := NewStandaloneMux(mgr)

	// 1. Bootstrap anonymous session & CSRF token
	rec1 := httptest.NewRecorder()
	req1 := httptest.NewRequest(http.MethodGet, "/csrf", nil)
	req1.Header.Set("User-Agent", "Mozilla/5.0 RawGoShowcase/1.0")
	handler.ServeHTTP(rec1, req1)
	ck := rec1.Result().Cookies()[0]
	var csrfResp map[string]string
	_ = json.Unmarshal(rec1.Body.Bytes(), &csrfResp)

	// 2. Add item to pre-login shopping cart using CSRF token
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/cart/add?item=yubikey-5c", nil)
	req2.Header.Set("User-Agent", "Mozilla/5.0 RawGoShowcase/1.0")
	req2.Header.Set("X-CSRF-Token", csrfResp["csrf_token"])
	req2.AddCookie(ck)
	handler.ServeHTTP(rec2, req2)

	// 3. Log in (regenerates session ID, preserves cart, rotates CSRF secret)
	rec3 := httptest.NewRecorder()
	req3 := httptest.NewRequest(http.MethodPost, "/login?user=ericson", nil)
	req3.Header.Set("User-Agent", "Mozilla/5.0 RawGoShowcase/1.0")
	req3.Header.Set("X-CSRF-Token", csrfResp["csrf_token"])
	req3.AddCookie(ck)
	handler.ServeHTTP(rec3, req3)
	authCookie := rec3.Result().Cookies()[0]

	// 4. Inspect /me with rotated session cookie
	rec4 := httptest.NewRecorder()
	req4 := httptest.NewRequest(http.MethodGet, "/me", nil)
	req4.Header.Set("User-Agent", "Mozilla/5.0 RawGoShowcase/1.0")
	req4.AddCookie(authCookie)
	handler.ServeHTTP(rec4, req4)

	st := mgr.Stats()
	fmt.Printf("rawgo-session standalone showcase verified: status=%d created=%d regenerated=%d profile=%s",
		rec4.Code, st.CreatedTotal, st.RegeneratedTotal, strings.TrimSpace(rec4.Body.String()))
	fmt.Println()
	return nil
}

func main() {
	_ = context.Background()
	if err := runDemo(); err != nil {
		fmt.Fprintf(os.Stderr, "session-showcase failed: %v\n", err)
		os.Exit(1)
	}
}
