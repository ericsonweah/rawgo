package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/mechanism"
	"github.com/ericsonweah/rawgo/primitives/payment"
)

// MechanismManager integrates primitives/mechanism (VCG Combinatorial Auction, Gale-Shapley & Myerson) and primitives/payment into MVC.
type MechanismManager struct {
	mu            sync.RWMutex
	AuctionsTotal int
}

func (app *App) configureMechanismIntegration() error {
	mgr := &MechanismManager{}
	app.Mechanism = mgr

	app.Router.Post("/api/mechanism/clear", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			NumItems int                   `json:"num_items"`
			Bids     []mechanism.BundleBid `json:"bids"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if req.NumItems <= 0 {
			req.NumItems = 2
		}
		if len(req.Bids) == 0 {
			req.Bids = []mechanism.BundleBid{
				{BidderID: "bidder-A", BundleMask: 1, Valuation: 60},
				{BidderID: "bidder-B", BundleMask: 2, Valuation: 70},
				{BidderID: "bidder-C", BundleMask: 3, Valuation: 110},
			}
		}

		vcgRes, err := mechanism.SolveVCGCombinatorialAuction(req.NumItems, req.Bids)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		matchRes, err := mechanism.SolveGaleShapleyStableMatching(
			[][]int{{0, 1, 2}, {1, 0, 2}, {0, 1, 2}},
			[][]int{{1, 0, 2}, {0, 1, 2}, {0, 1, 2}},
		)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		myersonRes, err := mechanism.SolveMyersonOptimalAuction([]mechanism.MyersonBidder{
			{BidderID: "enterprise-1", MinVal: 0, MaxVal: 100, Bid: 80},
			{BidderID: "whale-2", MinVal: 0, MaxVal: 200, Bid: 120},
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		var payBids []payment.CombinatorialBid
		for _, b := range req.Bids {
			payBids = append(payBids, payment.CombinatorialBid{
				BidderID:    b.BidderID,
				BundleMask:  b.BundleMask,
				AmountCents: int64(b.Valuation * 100),
			})
		}
		settlement, err := payment.SettleVCGCombinatorialBids(req.NumItems, payBids)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		mgr.mu.Lock()
		mgr.AuctionsTotal++
		mgr.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"vcg_result":         vcgRes,
			"gale_shapley":       matchRes,
			"myerson_result":     myersonRes,
			"payment_settlement": settlement,
		})
	}))

	app.Router.Get("/_rawgo/mechanism/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mgr.mu.RLock()
		total := mgr.AuctionsTotal
		mgr.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"engine":         "rawgo-mechanism",
			"auctions_total": total,
		})
	}))

	return nil
}
