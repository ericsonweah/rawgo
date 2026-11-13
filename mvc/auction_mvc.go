package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/auction"
)

// AuctionManager exposes Combinatorial VCG Clarke-pivot auction and Myerson reserve endpoints in MVC.
type AuctionManager struct {
	app         *App
	mu          sync.RWMutex
	clearings   int
	lastWelfare float64
}

func (a *App) configureAuctionIntegration() error {
	a.Auction = NewAuctionManager(a)
	a.Auction.MountAuction()
	return nil
}

// NewAuctionManager creates a new AuctionManager attached to the MVC application.
func NewAuctionManager(app *App) *AuctionManager {
	return &AuctionManager{app: app}
}

// MountAuction registers the MVC routes for Combinatorial VCG auctions.
func (m *AuctionManager) MountAuction() {
	if m == nil || m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/auction/vcg", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var cfg auction.Config
		if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		out, err := auction.SolveCombinatorialVCG(cfg)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		m.clearings++
		m.lastWelfare = out.OptimalSocialWelfare
		m.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}))

	m.app.Router.Get("/_rawgo/auction/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		defer m.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsystem":    "auction",
			"status":       "ready",
			"clearings":    m.clearings,
			"last_welfare": m.lastWelfare,
		})
	}))
}
