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

	"github.com/ericsonweah/rawgo/primitives/buchi"
	"github.com/ericsonweah/rawgo/primitives/chuliu"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/fountain"
	"github.com/ericsonweah/rawgo/primitives/graph"
	"github.com/ericsonweah/rawgo/primitives/kripke"
	"github.com/ericsonweah/rawgo/primitives/ldpc"
	"github.com/ericsonweah/rawgo/primitives/mehrotra"
	"github.com/ericsonweah/rawgo/primitives/opt"
)

func TestMVCChuLiuArborescenceMehrotraIPMBuchiLTLAndLDPCGallagerEndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-251-Primitives-QuarterMillennium-E2E")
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

	if app.ChuLiu == nil || app.Mehrotra == nil || app.Buchi == nil || app.LDPC == nil {
		t.Fatalf("expected ChuLiu, Mehrotra, Buchi, and LDPC managers to be initialized on mvc.App")
	}
	if got := len(IntegratedPrimitives()); got < 251 {
		t.Fatalf("expected at least 251 IntegratedPrimitives(), got %d", got)
	}

	srv := httptest.NewServer(app.Router)
	defer srv.Close()

	// 1. Track 1: Chu-Liu / Edmonds Minimum Rooted Directed Arborescence (/api/chuliu/arborescence & graph companion)
	clReq := chuliu.BuildNestedCycleArborescenceBenchmark()
	clBody, _ := json.Marshal(clReq)
	resp1, err := http.Post(srv.URL+"/api/chuliu/arborescence", "application/json", bytes.NewReader(clBody))
	if err != nil {
		t.Fatalf("POST /api/chuliu/arborescence failed: %v", err)
	}
	defer resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/chuliu/arborescence, got %d", resp1.StatusCode)
	}
	var clRes chuliu.SolveResult
	if err := json.NewDecoder(resp1.Body).Decode(&clRes); err != nil {
		t.Fatalf("decode chuliu result failed: %v", err)
	}
	if !clRes.SpanningArborescenceVerified || !clRes.FulkersonDualFeasibilityVerified ||
		!clRes.FulkersonStrongDualityVerified || !clRes.BruteForceGlobalOptimumVerified {
		t.Fatalf("unexpected chuliu certificates: %+v", clRes)
	}
	st1, err := http.Get(srv.URL + "/_rawgo/chuliu/status")
	if err != nil || st1.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/chuliu/status failed: err=%v status=%v", err, st1)
	}
	_ = st1.Body.Close()

	gArcs := make([]graph.DirectedArborescenceArc, len(clReq.Arcs))
	for i, a := range clReq.Arcs {
		gArcs[i] = graph.DirectedArborescenceArc{From: a.From, To: a.To, Weight: a.Weight}
	}
	compCL, err := graph.ComputeChuLiuEdmondsArborescence(clReq.NumVertices, clReq.Root, gArcs)
	if err != nil {
		t.Fatalf("graph.ComputeChuLiuEdmondsArborescence failed: %v", err)
	}
	if !compCL.SpanningArborescenceVerified || !compCL.FulkersonStrongDualityVerified ||
		math.Abs(compCL.TotalWeight-clRes.TotalWeight) > 1e-12 {
		t.Fatalf("graph Chu-Liu companion mismatch: comp=%+v mvc=%+v", compCL, clRes)
	}

	// 2. Track 2: Sanjay Mehrotra Predictor-Corrector Interior-Point Solver (/api/mehrotra/solve & opt companion)
	mReq := mehrotra.BuildKleeMintyAndResourceAllocationBenchmark()
	mBody, _ := json.Marshal(mReq)
	resp2, err := http.Post(srv.URL+"/api/mehrotra/solve", "application/json", bytes.NewReader(mBody))
	if err != nil {
		t.Fatalf("POST /api/mehrotra/solve failed: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/mehrotra/solve, got %d", resp2.StatusCode)
	}
	var mRes mehrotra.SolveResult
	if err := json.NewDecoder(resp2.Body).Decode(&mRes); err != nil {
		t.Fatalf("decode mehrotra result failed: %v", err)
	}
	if !mRes.PrimalFeasibilityVerified || !mRes.DualFeasibilityVerified ||
		!mRes.ComplementarySlacknessVerified || !mRes.StrongDualityZeroGapVerified {
		t.Fatalf("unexpected mehrotra certificates: %+v", mRes)
	}
	st2, err := http.Get(srv.URL + "/_rawgo/mehrotra/status")
	if err != nil || st2.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/mehrotra/status failed: err=%v status=%v", err, st2)
	}
	_ = st2.Body.Close()

	compIPM, err := opt.SolveLinearProgramMehrotraIPM(mReq.C, mReq.AIneq, mReq.BIneq)
	if err != nil {
		t.Fatalf("opt.SolveLinearProgramMehrotraIPM failed: %v", err)
	}
	if !compIPM.ComplementarySlacknessVerified || !compIPM.StrongDualityZeroGapVerified ||
		math.Abs(compIPM.PrimalObjective-mRes.PrimalObjective) > 1e-8 {
		t.Fatalf("opt Mehrotra companion mismatch: comp=%+v mvc=%+v", compIPM, mRes)
	}

	// 3. Track 3: LTL-to-Buchi & Nested-DFS Model Checker (/api/buchi/check & kripke companion)
	bReq := buchi.BuildPetersonMutualExclusionBenchmark()
	bBody, _ := json.Marshal(bReq)
	resp3, err := http.Post(srv.URL+"/api/buchi/check", "application/json", bytes.NewReader(bBody))
	if err != nil {
		t.Fatalf("POST /api/buchi/check failed: %v", err)
	}
	defer resp3.Body.Close()
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/buchi/check, got %d", resp3.StatusCode)
	}
	var bRes buchi.CheckResult
	if err := json.NewDecoder(resp3.Body).Decode(&bRes); err != nil {
		t.Fatalf("decode buchi result failed: %v", err)
	}
	if !bRes.AllSpecsHold || !bRes.AllCounterexamplesLassoChecked {
		t.Fatalf("unexpected buchi result: %+v", bRes)
	}
	st3, err := http.Get(srv.URL + "/_rawgo/buchi/status")
	if err != nil || st3.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/buchi/status failed: err=%v status=%v", err, st3)
	}
	_ = st3.Body.Close()

	kStates := make([]kripke.State, len(bReq.States))
	for i, s := range bReq.States {
		kStates[i] = kripke.State{ID: s.ID, Initial: s.Initial, Labels: s.Labels}
	}
	kTrans := make([]kripke.Transition, len(bReq.Transitions))
	for i, tr := range bReq.Transitions {
		kTrans[i] = kripke.Transition{From: tr.From, To: tr.To}
	}
	compLTL, err := kripke.CheckLTLBuchiModel(kStates, kTrans, kripke.LTLFormula{
		Op: "G",
		Left: &kripke.LTLFormula{
			Op:    "implies",
			Left:  &kripke.LTLFormula{Op: "atom", Atom: "try1"},
			Right: &kripke.LTLFormula{Op: "F", Left: &kripke.LTLFormula{Op: "atom", Atom: "crit1"}},
		},
	})
	if err != nil || !compLTL.Holds {
		t.Fatalf("kripke.CheckLTLBuchiModel companion mismatch: err=%v rep=%+v", err, compLTL)
	}

	// 4. Track 4: Robert Gallager LDPC Tanner-Graph Belief Propagation (/api/ldpc/decode & fountain companion)
	lReq := ldpc.BuildGirth6GallagerLDPCBenchmark()
	lBody, _ := json.Marshal(lReq)
	resp4, err := http.Post(srv.URL+"/api/ldpc/decode", "application/json", bytes.NewReader(lBody))
	if err != nil {
		t.Fatalf("POST /api/ldpc/decode failed: %v", err)
	}
	defer resp4.Body.Close()
	if resp4.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/ldpc/decode, got %d", resp4.StatusCode)
	}
	var lRes ldpc.DecodeResult
	if err := json.NewDecoder(resp4.Body).Decode(&lRes); err != nil {
		t.Fatalf("decode ldpc result failed: %v", err)
	}
	if !lRes.Cycle4FreeVerified || !lRes.GeneratorOrthogonalityVerified ||
		!lRes.ZeroSyndromeVerified || !lRes.CodewordRecoveredVerified || !lRes.MLCosetAgreementVerified {
		t.Fatalf("unexpected ldpc certificates: %+v", lRes)
	}
	st4, err := http.Get(srv.URL + "/_rawgo/ldpc/status")
	if err != nil || st4.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/ldpc/status failed: err=%v status=%v", err, st4)
	}
	_ = st4.Body.Close()

	compLDPC, err := fountain.DecodeLDPCGallagerSumProduct(lReq.ParityMatrixH, lReq.MessageBits, lReq.ReceivedBPSK, lReq.NoiseSigma, lReq.MaxIterations)
	if err != nil {
		t.Fatalf("fountain.DecodeLDPCGallagerSumProduct failed: %v", err)
	}
	if !compLDPC.GeneratorOrthogonalityVerified || !compLDPC.ZeroSyndromeVerified || !compLDPC.CodewordRecoveredVerified {
		t.Fatalf("fountain LDPC companion mismatch: %+v", compLDPC)
	}
}
