package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"

	"github.com/ericsonweah/rawgo/primitives/mechanism"
)

type mechanismRequest struct {
	NumItems int                   `json:"num_items"`
	Bids     []mechanism.BundleBid `json:"bids"`
}

func newHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/mechanism/vcg", func(w http.ResponseWriter, r *http.Request) {
		var req mechanismRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := mechanism.SolveVCGCombinatorialAuction(req.NumItems, req.Bids)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(res)
	})
	return mux
}

func main() {
	res, _ := mechanism.SolveVCGCombinatorialAuction(2, []mechanism.BundleBid{
		{BidderID: "A", BundleMask: 1, Valuation: 60},
		{BidderID: "B", BundleMask: 2, Valuation: 70},
		{BidderID: "C", BundleMask: 3, Valuation: 110},
	})
	fmt.Fprintf(os.Stdout, "VCG SocialWelfare=%.1f TotalRevenue=%.1f\n", res.SocialWelfare, res.TotalRevenue)
}
