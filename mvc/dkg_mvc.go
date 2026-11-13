package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/dkg"
)

// DKGManager integrates the standalone github.com/ericsonweah/rawgo/primitives/dkg Feldman VSS,
// Joint-Feldman Distributed Key Generation, and Threshold Schnorr Signing engine into RawGo MVC.
type DKGManager struct {
	app        *App
	ceremonies atomic.Uint64
}

func (a *App) configureDKGIntegration() error {
	a.DKG = newDKGManager(a)
	return nil
}

func newDKGManager(app *App) *DKGManager {
	m := &DKGManager{app: app}
	m.registerRoutes()
	return m
}

// RunThresholdCeremony executes a Joint-Feldman DKG ceremony and signs message with t-of-n signers.
func (m *DKGManager) RunThresholdCeremony(t, n int, message string) (*dkg.DKGResult, dkg.SchnorrSignature, bool, error) {
	params := dkg.DefaultSafePrimeGroup()
	res, err := dkg.RunJointFeldmanDKG(params, t, n, nil)
	if err != nil {
		return nil, dkg.SchnorrSignature{}, false, err
	}
	sig, err := dkg.ThresholdSignSchnorr(params, res.JointPublicKey, t, res.ParticipantShares[:t], []byte(message))
	if err != nil {
		return nil, dkg.SchnorrSignature{}, false, err
	}
	verified := dkg.VerifySchnorrSignature(params, res.JointPublicKey, []byte(message), sig)
	if verified {
		m.ceremonies.Add(1)
	}
	return res, sig, verified, nil
}

func (m *DKGManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Get("/_rawgo/dkg/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		res, _, verified, err := m.RunThresholdCeremony(3, 5, "rawgo-dkg-status-check")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":          "github.com/ericsonweah/rawgo/primitives/dkg",
			"status":             "ready",
			"ceremonies":         m.ceremonies.Load(),
			"threshold_verified": err == nil && verified,
			"qualified_dealers":  len(res.QualifiedDealers),
		})
	}))

	m.app.Router.Post("/api/dkg/sign", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Threshold int    `json:"threshold"`
			Nodes     int    `json:"nodes"`
			Message   string `json:"message"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if req.Threshold <= 0 {
			req.Threshold = 3
		}
		if req.Nodes < req.Threshold {
			req.Nodes = 5
		}
		res, sig, verified, err := m.RunThresholdCeremony(req.Threshold, req.Nodes, req.Message)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"threshold":          res.Threshold,
			"num_participants":   res.NumParticipants,
			"joint_public_key":   res.JointPublicKey.String(),
			"signature_r":        sig.R.String(),
			"signature_s":        sig.S.String(),
			"signature_verified": verified,
		})
	}))
}
