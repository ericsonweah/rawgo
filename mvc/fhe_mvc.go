package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/crypto"
	"github.com/ericsonweah/rawgo/primitives/fhe"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
)

// FHEManager integrates the standalone Paillier Additive & Linear Homomorphic
// Encryption Engine (`primitives/fhe`) with `primitives/crypto`.
type FHEManager struct {
	mu       sync.RWMutex
	app      *App
	keys     *fhe.KeyPair
	tallyKey *crypto.PaillierTallyKey
}

var (
	cachedDevFHEKeyPair = sync.OnceValues(func() (*fhe.KeyPair, error) {
		return fhe.GenerateKeyPair(512)
	})
	cachedDevPaillierTallyKey = sync.OnceValues(func() (*crypto.PaillierTallyKey, error) {
		return crypto.GeneratePaillierTallyKey(512)
	})
)

func (a *App) configureFHEIntegration() error {
	var (
		kp  *fhe.KeyPair
		tk  *crypto.PaillierTallyKey
		err error
	)
	if a.Config != nil && a.Config.String("APP_ENV", "") == "production" {
		kp, err = fhe.GenerateKeyPair(512)
		if err != nil {
			return err
		}
		tk, err = crypto.GeneratePaillierTallyKey(512)
		if err != nil {
			return err
		}
	} else {
		kp, err = cachedDevFHEKeyPair()
		if err != nil {
			return err
		}
		tk, err = cachedDevPaillierTallyKey()
		if err != nil {
			return err
		}
	}
	mgr := &FHEManager{
		app:      a,
		keys:     kp,
		tallyKey: tk,
	}
	a.FHE = mgr
	mgr.registerRoutes()
	return nil
}

// KeyPair returns the managed Paillier homomorphic keypair.
func (m *FHEManager) KeyPair() *fhe.KeyPair { return m.keys }

// CryptoTallyKey returns the companion Paillier tally key in `primitives/crypto`.
func (m *FHEManager) CryptoTallyKey() *crypto.PaillierTallyKey { return m.tallyKey }

func (m *FHEManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/fhe/linear", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Values  []int64 `json:"values"`
			Weights []int64 `json:"weights"`
			Bias    int64   `json:"bias"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		m.mu.RLock()
		kp := m.keys
		m.mu.RUnlock()

		cts := make([]*fhe.Ciphertext, len(req.Values))
		for i, v := range req.Values {
			ct, err := fhe.Encrypt(kp.Public, v)
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			cts[i] = ct
		}
		evalCT, err := fhe.LinearCombination(kp.Public, cts, req.Weights, req.Bias)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		decrypted, err := fhe.Decrypt(kp.Private, evalCT)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ciphertext_hex":   evalCT.Hex(),
			"decrypted_result": decrypted,
		})
	})

	m.app.Router.Get("/_rawgo/fhe/status", func(w http.ResponseWriter, r *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"engine":   "rawgo-paillier-fhe",
			"bit_size": m.keys.Public.BitLen,
		})
	})
}
