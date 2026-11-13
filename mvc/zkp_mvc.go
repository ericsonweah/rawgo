package mvc

import (
	"encoding/json"
	"net/http"

	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/vault"
	"github.com/ericsonweah/rawgo/primitives/zkp"
)

// ZKPManager integrates the standalone Zero-Knowledge Succinct Arithmetic Circuit
// Compiler & R1CS/QAP Verifier (`primitives/zkp`) with `app.Vault` (`primitives/vault`).
type ZKPManager struct {
	app *App
}

func (a *App) configureZKPIntegration() error {
	mgr := &ZKPManager{app: a}
	a.ZKP = mgr
	mgr.registerRoutes()
	return nil
}

// ProveAndVerifyFactorization builds a 1-constraint R1CS factorization circuit `a * b = product`,
// generates a succinct QAP divisibility proof, and verifies it via both `zkp.Circuit.Verify` and `vault.VerifyQAPAttestation`.
func (m *ZKPManager) ProveAndVerifyFactorization(product, secretA, secretB uint64) (zkp.Proof, error) {
	c := zkp.NewCircuit()
	wProd := c.AllocPublic() // 1
	wA := c.AllocSecret()    // 2
	wB := c.AllocSecret()    // 3
	c.AddConstraint(map[int]uint64{wA: 1}, map[int]uint64{wB: 1}, map[int]uint64{wProd: 1})

	pf, err := c.Prove([]uint64{1, product, secretA, secretB})
	if err != nil {
		return zkp.Proof{}, err
	}
	if err := c.Verify(pf); err != nil {
		return zkp.Proof{}, err
	}
	if err := vault.VerifyQAPAttestation(vault.QAPAttestation{
		Tau:            pf.Tau,
		NumConstraints: len(c.Constraints),
		ATau:           pf.ATau,
		BTau:           pf.BTau,
		CTau:           pf.CTau,
		HTau:           pf.HTau,
	}); err != nil {
		return zkp.Proof{}, err
	}
	return pf, nil
}

func (m *ZKPManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/zkp/prove-factors", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Product uint64 `json:"product"`
			SecretA uint64 `json:"secret_a"`
			SecretB uint64 `json:"secret_b"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		pf, err := m.ProveAndVerifyFactorization(req.Product, req.SecretA, req.SecretB)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"verified": false, "error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"verified": true,
			"proof":    pf,
		})
	})

	m.app.Router.Get("/_rawgo/zkp/status", func(w http.ResponseWriter, r *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"engine":      "rawgo-zkp-r1cs-qap",
			"field_prime": zkp.PrimeP,
		})
	})
}
