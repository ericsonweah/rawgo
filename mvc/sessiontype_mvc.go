package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/sessiontype"
)

// SessionTypeManager integrates primitives/sessiontype (Session-Type Duality, Milner Bisimulation & CSP Refinement) and primitives/rpc into MVC.
type SessionTypeManager struct {
	mu                 sync.RWMutex
	VerificationsTotal int
}

func (app *App) configureSessionTypeIntegration() error {
	mgr := &SessionTypeManager{}
	app.SessionType = mgr

	app.Router.Post("/api/sessiontype/verify", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Steps []sessiontype.GlobalInteraction `json:"steps"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if len(req.Steps) == 0 {
			req.Steps = []sessiontype.GlobalInteraction{
				{From: "Client", To: "Gateway", Label: "AuthRequest", Payload: "Credentials"},
				{From: "Gateway", To: "Client", Label: "AuthToken", Payload: "JWT"},
				{From: "Client", To: "Gateway", Label: "QueryOrder", Payload: "OrderID"},
				{From: "Gateway", To: "Client", Label: "OrderReceipt", Payload: "Receipt"},
			}
		}

		cType, err := sessiontype.ProjectGlobalProtocol(req.Steps, "Client")
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		gType, err := sessiontype.ProjectGlobalProtocol(req.Steps, "Gateway")
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		areDual := sessiontype.AreDual(cType, gType)

		ltsP := &sessiontype.LTS{
			Initial: "p0",
			Transitions: []sessiontype.Transition{
				{From: "p0", Action: "coin", To: "p1"},
				{From: "p1", Action: "coffee", To: "p2"},
				{From: "p1", Action: "tea", To: "p3"},
			},
		}
		ltsQ := &sessiontype.LTS{
			Initial: "q0",
			Transitions: []sessiontype.Transition{
				{From: "q0", Action: "coin", To: "q1a"},
				{From: "q0", Action: "coin", To: "q1b"},
				{From: "q1a", Action: "coffee", To: "q2"},
				{From: "q1a", Action: "tea", To: "q3"},
				{From: "q1b", Action: "coffee", To: "q2"},
				{From: "q1b", Action: "tea", To: "q3"},
			},
		}
		bisim := sessiontype.AreStronglyBisimilar(ltsP, ltsQ)
		cspRep := sessiontype.CheckCSPRefinement(ltsP, ltsQ, 4)

		rpcDuality := rpc.VerifyRPCSessionDuality(
			[]rpc.RPCSessionStep{
				{Direction: "!", MethodLabel: "OpenStream", PayloadType: "StreamInit"},
				{Direction: "?", MethodLabel: "StreamAck", PayloadType: "StreamReady"},
			},
			[]rpc.RPCSessionStep{
				{Direction: "?", MethodLabel: "OpenStream", PayloadType: "StreamInit"},
				{Direction: "!", MethodLabel: "StreamAck", PayloadType: "StreamReady"},
			},
		)

		mgr.mu.Lock()
		mgr.VerificationsTotal++
		mgr.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"client_session_type":  cType.Format(),
			"gateway_session_type": gType.Format(),
			"are_dual":             areDual,
			"bisimilar":            bisim,
			"csp_refinement":       cspRep,
			"rpc_duality":          rpcDuality,
		})
	}))

	app.Router.Get("/_rawgo/sessiontype/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mgr.mu.RLock()
		total := mgr.VerificationsTotal
		mgr.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"engine":              "rawgo-sessiontype",
			"verifications_total": total,
		})
	}))

	return nil
}
