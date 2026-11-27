package mvc

import (
	"encoding/base64"
	"encoding/json"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/bft"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/raft"
)

// BFTManager integrates the standalone 3f+1 Byzantine Fault Tolerant Consensus &
// Quorum Certificate Engine (`primitives/bft`) with `primitives/raft`.
type BFTManager struct {
	app       *App
	engine    *bft.Engine
	raftGuard *raft.BFTQuorumGuard
}

func (a *App) configureBFTIntegration() error {
	validators := []string{"val-0", "val-1", "val-2", "val-3"}
	eng, err := bft.NewEngine(validators, "rawgo-mvc-bft-secret")
	if err != nil {
		return err
	}
	rg, err := raft.NewBFTQuorumGuard(validators, "rawgo-mvc-raft-bft-secret")
	if err != nil {
		return err
	}
	mgr := &BFTManager{
		app:       a,
		engine:    eng,
		raftGuard: rg,
	}
	a.BFT = mgr
	mgr.registerRoutes()
	return nil
}

// Engine returns the underlying 3f+1 BFT consensus engine.
func (m *BFTManager) Engine() *bft.Engine { return m.engine }

// RaftGuard returns the Raft BFT Quorum Certificate & Equivocation Slash guard.
func (m *BFTManager) RaftGuard() *raft.BFTQuorumGuard { return m.raftGuard }

func (m *BFTManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/bft/propose", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ProposerID    string `json:"proposer_id"`
			PayloadBase64 string `json:"payload_base64"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		raw, err := base64.StdEncoding.DecodeString(req.PayloadBase64)
		if err != nil {
			raw = []byte(req.PayloadBase64)
		}
		prop, err := m.engine.ProposeBlock(req.ProposerID, raw)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, prop)
	})

	m.app.Router.Post("/api/bft/vote", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ValidatorID string    `json:"validator_id"`
			Phase       bft.Phase `json:"phase"`
			View        uint64    `json:"view"`
			Height      uint64    `json:"height"`
			BlockHash   string    `json:"block_hash"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		qc, slashProof, err := m.engine.CastVote(req.ValidatorID, req.Phase, req.View, req.Height, req.BlockHash)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusConflict, map[string]any{
				"error":              err.Error(),
				"equivocation_proof": slashProof,
			})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"quorum_certificate": qc,
			"status":             m.engine.Status(),
		})
	})

	m.app.Router.Get("/_rawgo/bft/status", func(w http.ResponseWriter, r *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, m.engine.Status())
	})
}
