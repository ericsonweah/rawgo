package mvc

import (
	"encoding/json"
	"math"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/nystrom"
	"github.com/ericsonweah/rawgo/primitives/search"
)

// NystromManager coordinates Nyström Low-Rank Kernel Spectral Approximation, KRR, and LOOCV verification in MVC.
type NystromManager struct {
	mu          sync.RWMutex
	fits        int
	lastResult  nystrom.KernelResult
	lastSearch  search.SearchNystromRerankReport
}

func (a *App) configureNystromIntegration() error {
	mgr := &NystromManager{}
	n := 12
	X := make([][]float64, n)
	Y := make([]float64, n)
	for i := 0; i < n; i++ {
		x := float64(i) / float64(n-1)
		X[i] = []float64{x}
		Y[i] = math.Sin(2.0 * math.Pi * x)
	}
	res, err := nystrom.FitNystromKRR(nystrom.KernelRequest{
		X:            X,
		Y:            Y,
		TestX:        [][]float64{{0.25}, {0.75}},
		Kernel:       "rbf",
		LengthScale:  0.25,
		Lambda:       1e-3,
		NumLandmarks: 8,
	})
	if err != nil {
		return err
	}
	mgr.lastResult = res
	mgr.fits = 1
	if sRep, err := search.RerankDocumentsNystromKRR(X, Y, 0.25, 1e-3, 8); err == nil {
		mgr.lastSearch = sRep
	}
	a.Nystrom = mgr

	a.Router.Post("/api/nystrom/fit", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req nystrom.KernelRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		out, err := nystrom.FitNystromKRR(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		mgr.mu.Lock()
		mgr.fits++
		mgr.lastResult = out
		mgr.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}))

	a.Router.Get("/_rawgo/nystrom/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mgr.mu.RLock()
		defer mgr.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":      "nystrom",
			"fits":           mgr.fits,
			"last_result":    mgr.lastResult,
			"search_summary": mgr.lastSearch,
		})
	}))

	return nil
}
