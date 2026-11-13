package mvc

import (
	"encoding/json"
	"net/http"

	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/journal"
	"github.com/ericsonweah/rawgo/primitives/ledger"
)

// LedgerManager integrates the standalone Double-Entry Immutable Financial Ledger,
// Merkle-Patricia State Trie, and Smart-Contract Deterministic VM (`primitives/ledger`)
// with `app.Journal` (`primitives/journal`) and `app.Raft`.
type LedgerManager struct {
	app     *App
	Engine  *ledger.Engine
	Anchors *journal.LedgerAnchorRegistry
}

func (a *App) configureLedgerIntegration() error {
	mgr := &LedgerManager{
		app:     a,
		Engine:  ledger.NewEngine(),
		Anchors: journal.NewLedgerAnchorRegistry(),
	}
	a.Ledger = mgr
	mgr.registerRoutes()
	return nil
}

// SealAndAnchorBlock seals all pending double-entry transactions into a Merkle-Patricia Block
// and anchors its StateRoot into the hash-chained `journal.LedgerAnchorRegistry`.
func (m *LedgerManager) SealAndAnchorBlock() (ledger.Block, journal.LedgerBlockAnchor) {
	blk := m.Engine.SealBlock()
	anc := m.Anchors.AnchorBlock(blk.Height, blk.BlockHash, blk.StateRoot)
	return blk, anc
}

func (m *LedgerManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/ledger/mint", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			TxID        string `json:"tx_id"`
			AccountID   string `json:"account_id"`
			AmountCents int64  `json:"amount_cents"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		tx, err := m.Engine.Mint(req.TxID, req.AccountID, req.AmountCents)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":          true,
			"transaction": tx,
		})
	})

	m.app.Router.Post("/api/ledger/commit", func(w http.ResponseWriter, r *http.Request) {
		var tx ledger.Transaction
		if err := json.NewDecoder(r.Body).Decode(&tx); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		committed, err := m.Engine.CommitTransaction(tx)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":          true,
			"transaction": committed,
		})
	})

	m.app.Router.Post("/api/ledger/seal", func(w http.ResponseWriter, r *http.Request) {
		blk, anc := m.SealAndAnchorBlock()
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":     true,
			"block":  blk,
			"anchor": anc,
		})
	})

	m.app.Router.Get("/api/ledger/prove", func(w http.ResponseWriter, r *http.Request) {
		acc := r.URL.Query().Get("account_id")
		proof := m.Engine.ProveAccount(acc)
		verified := ledger.VerifyProof(proof, proof.RootHash)
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"balance":  m.Engine.Balance(acc),
			"proof":    proof,
			"verified": verified,
		})
	})

	m.app.Router.Get("/_rawgo/ledger/status", func(w http.ResponseWriter, r *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"engine":  "rawgo-double-entry-merkle-patricia-ledger",
			"anchors": m.Anchors.Anchors(),
		})
	})
}
