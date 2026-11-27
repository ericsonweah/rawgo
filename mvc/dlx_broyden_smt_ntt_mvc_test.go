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

	"github.com/ericsonweah/rawgo/primitives/cdcl"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/dlx"
	"github.com/ericsonweah/rawgo/primitives/ntt"
	"github.com/ericsonweah/rawgo/primitives/opt"
	"github.com/ericsonweah/rawgo/primitives/pqc"
	"github.com/ericsonweah/rawgo/primitives/smt"
	"github.com/ericsonweah/rawgo/primitives/solver"
)

func TestMVCDLXExactCoverBroydenAndersonDPLLTSMTAndNTTRingEndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-DLX-Broyden-SMT-NTT-E2E")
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

	if app.DLX == nil || app.Broyden == nil || app.SMT == nil || app.NTT == nil {
		t.Fatalf("expected DLX, Broyden, SMT, and NTT managers initialized on mvc.App")
	}

	srv := httptest.NewServer(app.Router)
	defer srv.Close()

	// 1. Track 1: Donald Knuth Dancing Links Algorithm X & Algorithm C (/api/dlx/solve & solver companion)
	dlxReq := dlx.BuildNQueens8AlgorithmCBenchmark()
	dlxBody, _ := json.Marshal(dlxReq)
	r1, err := http.Post(srv.URL+"/api/dlx/solve", "application/json", bytes.NewReader(dlxBody))
	if err != nil || r1.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/dlx/solve failed: err=%v status=%v", err, r1)
	}
	defer r1.Body.Close()
	var dlxRes dlx.Result
	if err := json.NewDecoder(r1.Body).Decode(&dlxRes); err != nil {
		t.Fatalf("decode dlx: %v", err)
	}
	if !dlxRes.Satisfiable || dlxRes.SolutionCount != 92 || !dlxRes.CertificateVerified {
		t.Fatalf("expected 92 verified 8-Queens covers via MVC, got %+v", dlxRes)
	}
	st1, err := http.Get(srv.URL + "/_rawgo/dlx/status")
	if err != nil || st1.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/dlx/status: %v", err)
	}
	_ = st1.Body.Close()

	compDLX, err := solver.SolveExactCoverDLX(solver.DLXExactCoverRequest{
		NumPrimary: 2,
		Options: []solver.DLXOptionRow{
			{ID: "AB", Items: []solver.DLXItemEntry{{Column: 0}, {Column: 1}}},
		},
	})
	if err != nil || !compDLX.UniqueSolution || !compDLX.CertificateVerified {
		t.Fatalf("solver.SolveExactCoverDLX companion failed: %v %+v", err, compDLX)
	}

	// 2. Track 2: Broyden Rank-1 Sherman-Morrison & Walker-Ni Anderson AA(m) (/api/broyden/solve & opt companion)
	r2, err := http.Post(srv.URL+"/api/broyden/solve", "application/json", bytes.NewReader([]byte(`{"dimension":12,"method":"good","albedo_c":0.9}`)))
	if err != nil || r2.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/broyden/solve failed: err=%v status=%v", err, r2)
	}
	defer r2.Body.Close()
	var bResp broydenHTTPResponse
	if err := json.NewDecoder(r2.Body).Decode(&bResp); err != nil {
		t.Fatalf("decode broyden: %v", err)
	}
	if !bResp.System.InverseSecantVerified || !bResp.System.CertificateVerified || !bResp.Anderson.CertificateVerified {
		t.Fatalf("unexpected broyden MVC response: %+v", bResp)
	}
	st2, err := http.Get(srv.URL + "/_rawgo/broyden/status")
	if err != nil || st2.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/broyden/status: %v", err)
	}
	_ = st2.Body.Close()

	compBroyden, err := opt.SolveNonlinearBroydenAnderson(
		[]float64{0.4, 0.4},
		func(x []float64) []float64 {
			return []float64{0.3*math.Cos(x[1]) + 0.5, 0.3*math.Sin(x[0]) + 0.4}
		},
		4,
		1e-11,
	)
	if err != nil || !compBroyden.SolutionsAgreeVerified || !compBroyden.InverseSecantVerified {
		t.Fatalf("opt.SolveNonlinearBroydenAnderson companion failed: %v %+v", err, compBroyden)
	}

	// 3. Track 3: DPLL(T) SMT Solver QF_EUF + QF_IDL (/api/smt/solve & cdcl companion)
	smtReq := smt.BuildNelsonOppenF3F5EUFUnsatBenchmark()
	smtBody, _ := json.Marshal(smtReq)
	r3, err := http.Post(srv.URL+"/api/smt/solve", "application/json", bytes.NewReader(smtBody))
	if err != nil || r3.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/smt/solve failed: err=%v status=%v", err, r3)
	}
	defer r3.Body.Close()
	var smtRes smt.Result
	if err := json.NewDecoder(r3.Body).Decode(&smtRes); err != nil {
		t.Fatalf("decode smt: %v", err)
	}
	if smtRes.Satisfiable || smtRes.TheoryLemmasLearned == 0 || !smtRes.CertificateVerified {
		t.Fatalf("unexpected smt MVC result: %+v", smtRes)
	}
	st3, err := http.Get(srv.URL + "/_rawgo/smt/status")
	if err != nil || st3.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/smt/status: %v", err)
	}
	_ = st3.Body.Close()

	compSMT, err := cdcl.SolveDPLLTSMT(cdcl.DPLLTRequest{
		NumVars: 2,
		Clauses: [][]int{{1}, {2}},
		Atoms: []cdcl.DifferenceAtom{
			{Var: 1, X: "a", Y: "ZERO", Bound: 5},
			{Var: 2, X: "ZERO", Y: "a", Bound: -2},
		},
	})
	if err != nil || !compSMT.Satisfiable || !compSMT.CertificateVerified {
		t.Fatalf("cdcl.SolveDPLLTSMT companion failed: %v %+v", err, compSMT)
	}

	// 4. Track 4: Number-Theoretic Transform & Cyclotomic Ring R_q (/api/ntt/negacyclic & pqc companion)
	nttReq := ntt.BuildDilithiumNegacyclic256Benchmark()
	nttBody, _ := json.Marshal(nttReq)
	r4, err := http.Post(srv.URL+"/api/ntt/negacyclic", "application/json", bytes.NewReader(nttBody))
	if err != nil || r4.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/ntt/negacyclic failed: err=%v status=%v", err, r4)
	}
	defer r4.Body.Close()
	var nttRes ntt.NegacyclicResult
	if err := json.NewDecoder(r4.Body).Decode(&nttRes); err != nil {
		t.Fatalf("decode ntt: %v", err)
	}
	if nttRes.Mode != "twisted-ntt" || !nttRes.CertificateVerified {
		t.Fatalf("unexpected ntt MVC result: %+v", nttRes)
	}
	st4, err := http.Get(srv.URL + "/_rawgo/ntt/status")
	if err != nil || st4.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/ntt/status: %v", err)
	}
	_ = st4.Body.Close()

	seed := []byte("mvc-pqc-ntt-cross-verify-seed32!")
	compNTT := pqc.MultiplyNegacyclicNTT(pqc.SampleUniformPoly(seed, 1, 0), pqc.SampleUniformPoly(seed, 1, 1))
	if !compNTT.CertificateVerified || !compNTT.MatchesSchoolbook {
		t.Fatalf("pqc.MultiplyNegacyclicNTT companion failed: %+v", compNTT)
	}
}
