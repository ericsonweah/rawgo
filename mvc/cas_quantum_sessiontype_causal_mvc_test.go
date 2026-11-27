package mvc

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/config"
)

func TestMVCCASGroebnerQuantumGroverSessionTypeDualityAndCausalDoCalculusEndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-136-Primitives-E2E")
	cfg.Set("APP_ENV", "testing")
	cfg.Set("APP_SECRET", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	cfg.Set("DATA_DIR", t.TempDir())
	cfg.Set("DB_DRIVER", "memory")

	app, err := New(Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New failed: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer func() { _ = app.Shutdown(context.Background()) }()

	if app.CAS == nil || app.Quantum == nil || app.SessionType == nil || app.Causal == nil {
		t.Fatalf("expected CAS, Quantum, SessionType, and Causal managers to be initialized on App")
	}

	srv := httptest.NewServer(app.Router)
	defer srv.Close()

	// 1. CAS Symbolic Differentiation & Buchberger Reduced Groebner Basis E2E
	casResp, err := http.Post(srv.URL+"/api/cas/solve", "application/json", bytes.NewReader([]byte(`{"eval_x":0.0}`)))
	if err != nil {
		t.Fatalf("POST /api/cas/solve failed: %v", err)
	}
	defer casResp.Body.Close()
	if casResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from /api/cas/solve, got %d", casResp.StatusCode)
	}
	var casOut struct {
		DerivativeVal float64 `json:"derivative_val"`
		BasisCount    int     `json:"basis_count"`
	}
	if err := json.NewDecoder(casResp.Body).Decode(&casOut); err != nil {
		t.Fatalf("decode /api/cas/solve failed: %v", err)
	}
	if math.Abs(casOut.DerivativeVal-2.0) > 1e-9 || casOut.BasisCount != 2 {
		t.Fatalf("unexpected CAS output: %+v", casOut)
	}

	// 2. Quantum Grover Search & CHSH Bell-Inequality E2E
	qResp, err := http.Post(srv.URL+"/api/quantum/simulate", "application/json", bytes.NewReader([]byte(`{"num_qubits":5,"target_state":23}`)))
	if err != nil {
		t.Fatalf("POST /api/quantum/simulate failed: %v", err)
	}
	defer qResp.Body.Close()
	if qResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from /api/quantum/simulate, got %d", qResp.StatusCode)
	}
	var qOut struct {
		Grover struct {
			MostLikelyState   int     `json:"most_likely_state"`
			TargetProbability float64 `json:"target_probability"`
		} `json:"grover"`
		CHSH struct {
			ViolatesLocalRealism bool `json:"violates_local_realism"`
		} `json:"chsh"`
	}
	if err := json.NewDecoder(qResp.Body).Decode(&qOut); err != nil {
		t.Fatalf("decode /api/quantum/simulate failed: %v", err)
	}
	if qOut.Grover.MostLikelyState != 23 || qOut.Grover.TargetProbability < 0.99 || !qOut.CHSH.ViolatesLocalRealism {
		t.Fatalf("unexpected Quantum output: %+v", qOut)
	}

	// 3. SessionType Duality, Milner Strong Bisimulation & CSP Refinement E2E
	stResp, err := http.Post(srv.URL+"/api/sessiontype/verify", "application/json", bytes.NewReader([]byte(`{}`)))
	if err != nil {
		t.Fatalf("POST /api/sessiontype/verify failed: %v", err)
	}
	defer stResp.Body.Close()
	if stResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from /api/sessiontype/verify, got %d", stResp.StatusCode)
	}
	var stOut struct {
		AreDual   bool `json:"are_dual"`
		Bisimilar bool `json:"bisimilar"`
		CSPRef    struct {
			TracesRefined   bool `json:"traces_refined"`
			FailuresRefined bool `json:"failures_refined"`
		} `json:"csp_refinement"`
	}
	if err := json.NewDecoder(stResp.Body).Decode(&stOut); err != nil {
		t.Fatalf("decode /api/sessiontype/verify failed: %v", err)
	}
	if !stOut.AreDual || !stOut.Bisimilar || !stOut.CSPRef.TracesRefined || !stOut.CSPRef.FailuresRefined {
		t.Fatalf("unexpected SessionType output: %+v", stOut)
	}

	// 4. Causal Pearl's Backdoor Criterion & Simpson's Paradox Resolution E2E
	causalResp, err := http.Post(srv.URL+"/api/causal/estimate", "application/json", bytes.NewReader([]byte(`{}`)))
	if err != nil {
		t.Fatalf("POST /api/causal/estimate failed: %v", err)
	}
	defer causalResp.Body.Close()
	if causalResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from /api/causal/estimate, got %d", causalResp.StatusCode)
	}
	var causalOut struct {
		BackdoorZValid bool `json:"backdoor_z_valid"`
		BackdoorATE    struct {
			CausalBackdoorATE float64 `json:"causal_backdoor_ate"`
			SimpsonsReversal  bool    `json:"simpsons_reversal"`
		} `json:"backdoor_ate_result"`
	}
	if err := json.NewDecoder(causalResp.Body).Decode(&causalOut); err != nil {
		t.Fatalf("decode /api/causal/estimate failed: %v", err)
	}
	if !causalOut.BackdoorZValid || !causalOut.BackdoorATE.SimpsonsReversal || math.Abs(causalOut.BackdoorATE.CausalBackdoorATE-0.20) > 1e-9 {
		t.Fatalf("unexpected Causal output: %+v", causalOut)
	}
}
