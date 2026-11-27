package mvc

import (
	"encoding/hex"
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/crypto"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/pqc"
)

// PQCManager integrates the standalone Post-Quantum Lattice Cryptography Engine
// (`primitives/pqc`) with `app.Crypto` (`primitives/crypto`).
type PQCManager struct {
	app *App
	pub pqc.PublicKey
	sec pqc.SecretKey
}

type pqcSeededPair struct {
	pub pqc.PublicKey
	sec pqc.SecretKey
}

var cachedDefaultPQCKeyPair = sync.OnceValues(func() (pqcSeededPair, error) {
	pub, sec, err := pqc.GenerateKeyPair([]byte("rawgo-mvc-pqc-node-identity-seed"))
	return pqcSeededPair{pub: pub, sec: sec}, err
})

func (a *App) configurePQCIntegration() error {
	kp, err := cachedDefaultPQCKeyPair()
	if err != nil {
		return err
	}
	mgr := &PQCManager{
		app: a,
		pub: kp.pub,
		sec: kp.sec,
	}
	a.PQC = mgr
	mgr.registerRoutes()
	return nil
}

// PublicKey returns the node's Module-LWE public key.
func (m *PQCManager) PublicKey() pqc.PublicKey {
	return m.pub
}

// EncapsulateHybrid encapsulates a post-quantum shared secret and combines it with classicalSecret.
func (m *PQCManager) EncapsulateHybrid(classicalSecret []byte, contextInfo string) (pqc.Ciphertext, [32]byte, error) {
	ct, pqcSecret, err := pqc.Encapsulate(m.pub, nil)
	if err != nil {
		return pqc.Ciphertext{}, [32]byte{}, err
	}
	hybrid, err := crypto.CombineHybridSharedSecret(classicalSecret, pqcSecret[:], contextInfo)
	if err != nil {
		return pqc.Ciphertext{}, [32]byte{}, err
	}
	return ct, hybrid, nil
}

// DecapsulateHybrid decapsulates ct and combines the recovered PQC secret with classicalSecret.
func (m *PQCManager) DecapsulateHybrid(ct pqc.Ciphertext, classicalSecret []byte, contextInfo string) ([32]byte, error) {
	pqcSecret := pqc.Decapsulate(m.sec, ct)
	return crypto.CombineHybridSharedSecret(classicalSecret, pqcSecret[:], contextInfo)
}

func (m *PQCManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/pqc/sign", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Message string `json:"message"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		sig := pqc.Sign(m.sec, []byte(req.Message))
		err := pqc.Verify(m.pub, []byte(req.Message), sig)
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"challenge_hex": hex.EncodeToString(sig.Challenge[:]),
			"verified":      err == nil,
		})
	})

	m.app.Router.Get("/_rawgo/pqc/status", func(w http.ResponseWriter, r *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"engine":  "rawgo-pqc-module-lwe-kem-dsa",
			"modulus": pqc.Q,
			"degree":  pqc.N,
		})
	})
}
