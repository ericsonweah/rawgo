package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/ipa"
)

// IPAManager exposes homomorphic Pedersen vector commitments, Bulletproofs-style recursive IPA, and bit-decomposition range proofs in MVC.
type IPAManager struct {
	app          *App
	mu           sync.RWMutex
	params       *ipa.IPAParams
	lastProof    *ipa.IPAProof
	lastRange    *ipa.RangeProof
	proofsRun    int
	lastVerified bool
}

func (a *App) configureIPAIntegration() error {
	a.IPA = newIPAManager(a)
	return nil
}

type initialIPASeed struct {
	params   *ipa.IPAParams
	proof    *ipa.IPAProof
	rp       *ipa.RangeProof
	verified bool
}

var cachedInitialIPASeed = sync.OnceValue(func() initialIPASeed {
	params, _ := ipa.DefaultIPAParams(8)
	a := []int64{3, 1, 4, 1, 5, 9, 2, 6}
	b := []int64{2, 7, 1, 8, 2, 8, 1, 8}
	proof, _ := ipa.ProveInnerProduct(params, a, b)
	rp, _ := ipa.ProveRangeBitDecomposition(params, 173, 42)
	verified := ipa.VerifyInnerProduct(params, proof) && ipa.VerifyRangeBitDecomposition(params, rp)
	return initialIPASeed{
		params:   params,
		proof:    proof,
		rp:       rp,
		verified: verified,
	}
})

func newIPAManager(app *App) *IPAManager {
	seed := cachedInitialIPASeed()
	m := &IPAManager{
		app:          app,
		params:       seed.params,
		lastProof:    seed.proof,
		lastRange:    seed.rp,
		proofsRun:    1,
		lastVerified: seed.verified,
	}
	m.registerRoutes()
	return m
}

func (m *IPAManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/ipa/prove", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			A          []int64 `json:"a"`
			B          []int64 `json:"b"`
			RangeValue int64   `json:"range_value"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if len(req.A) == 0 {
			req.A = []int64{3, 1, 4, 1, 5, 9, 2, 6}
		}
		if len(req.B) == 0 {
			req.B = []int64{2, 7, 1, 8, 2, 8, 1, 8}
		}
		if req.RangeValue <= 0 {
			req.RangeValue = 173
		}
		params, err := ipa.DefaultIPAParams(len(req.A))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		proof, err := ipa.ProveInnerProduct(params, req.A, req.B)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		rp, err := ipa.ProveRangeBitDecomposition(params, req.RangeValue, 42)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		verified := ipa.VerifyInnerProduct(params, proof) && ipa.VerifyRangeBitDecomposition(params, rp)

		m.mu.Lock()
		m.params = params
		m.lastProof = proof
		m.lastRange = rp
		m.proofsRun++
		m.lastVerified = verified
		m.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":        "ok",
			"dimension":     proof.Dimension,
			"rounds":        proof.Rounds,
			"inner_product": proof.InnerProduct,
			"verified":      verified,
			"range_bits":    rp.BitLength,
		})
	}))

	m.app.Router.Get("/_rawgo/ipa/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		defer m.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"engine":        "ipa.BulletproofsRecursiveIPA+PedersenRangeProof",
			"proofs_run":    m.proofsRun,
			"last_verified": m.lastVerified,
			"last_proof":    m.lastProof,
			"last_range":    m.lastRange,
		})
	}))
}
