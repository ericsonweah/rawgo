package mvc

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/bdd"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/erasure"
	"github.com/ericsonweah/rawgo/primitives/graph"
	"github.com/ericsonweah/rawgo/primitives/ode"
	"github.com/ericsonweah/rawgo/primitives/pade"
	"github.com/ericsonweah/rawgo/primitives/pdr"
	"github.com/ericsonweah/rawgo/primitives/polar"
	"github.com/ericsonweah/rawgo/primitives/vf2"
)

func TestMVCVF2IsomorphismPadeExpmIC3PDRAndPolarCASCLDecoderEndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-VF2-Pade-PDR-Polar-E2E")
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

	if app.VF2 == nil || app.Pade == nil || app.PDR == nil || app.Polar == nil {
		t.Fatalf("expected VF2, Pade, PDR, and Polar managers to be initialized on mvc.App")
	}

	srv := httptest.NewServer(app.Router)
	defer srv.Close()

	// 1. Track 1: Cordella-Foggia-Sansone-Vento VF2 Isomorphism + 1-WL + |Aut(Petersen)|=120 (/api/vf2/match & graph companion)
	vfReq := vf2.BuildPetersenIsomorphismBenchmark()
	vfBody, _ := json.Marshal(vfReq)
	resp1, err := http.Post(srv.URL+"/api/vf2/match", "application/json", bytes.NewReader(vfBody))
	if err != nil {
		t.Fatalf("POST /api/vf2/match failed: %v", err)
	}
	defer resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/vf2/match, got %d", resp1.StatusCode)
	}
	var vfRes vf2.MatchResult
	if err := json.NewDecoder(resp1.Body).Decode(&vfRes); err != nil {
		t.Fatalf("decode vf2 result failed: %v", err)
	}
	if !vfRes.Matched || vfRes.PatternAutomorphismCount != 120 ||
		!vfRes.BijectionAndAdjacencyVerified || !vfRes.WLPartitionConsistentVerified || !vfRes.AutomorphismGroupVerified {
		t.Fatalf("unexpected vf2 certificates: %+v", vfRes)
	}
	st1, err := http.Get(srv.URL + "/_rawgo/vf2/status")
	if err != nil || st1.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/vf2/status failed: err=%v status=%v", err, st1)
	}
	_ = st1.Body.Close()

	patE := make([]graph.VF2Edge, len(vfReq.Pattern.Edges))
	for i, e := range vfReq.Pattern.Edges {
		patE[i] = graph.VF2Edge{From: e.From, To: e.To, Label: e.Label}
	}
	tgtE := make([]graph.VF2Edge, len(vfReq.Target.Edges))
	for i, e := range vfReq.Target.Edges {
		tgtE[i] = graph.VF2Edge{From: e.From, To: e.To, Label: e.Label}
	}
	compVF2, err := graph.MatchGraphIsomorphismVF2(vfReq.Pattern.NumVertices, patE, vfReq.Target.NumVertices, tgtE, false, "isomorphism")
	if err != nil || !compVF2.Matched || !compVF2.BijectionAndAdjacencyVerified {
		t.Fatalf("graph.MatchGraphIsomorphismVF2 companion mismatch: err=%v rep=%+v", err, compVF2)
	}

	// 2. Track 2: Henri Pade [L/M] + Higham [13/13] Matrix Exponential & Sidje phi_1 (/api/pade/compute & ode companion)
	pdReq := pade.BuildStiffDampedOscillatorAndLogPadeBenchmark()
	pdBody, _ := json.Marshal(pdReq)
	resp2, err := http.Post(srv.URL+"/api/pade/compute", "application/json", bytes.NewReader(pdBody))
	if err != nil {
		t.Fatalf("POST /api/pade/compute failed: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/pade/compute, got %d", resp2.StatusCode)
	}
	var pdRes pade.ComputeResult
	if err := json.NewDecoder(resp2.Body).Decode(&pdRes); err != nil {
		t.Fatalf("decode pade result failed: %v", err)
	}
	if !pdRes.InverseIdentityVerified || !pdRes.LiouvilleJacobiVerified || !pdRes.SemigroupIdentityVerified ||
		!pdRes.Phi1LinearODESolvedVerified || pdRes.Rational == nil || !pdRes.Rational.BeatsTaylorVerified {
		t.Fatalf("unexpected pade certificates: %+v", pdRes)
	}
	st2, err := http.Get(srv.URL + "/_rawgo/pade/status")
	if err != nil || st2.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/pade/status failed: err=%v status=%v", err, st2)
	}
	_ = st2.Body.Close()

	compPade, err := ode.MatrixExponentialPade13(pdReq.Matrix, pdReq.TimeScale, pdReq.InitialVec, pdReq.SourceVec)
	if err != nil || !compPade.InverseIdentityVerified || !compPade.LiouvilleJacobiVerified || !compPade.Phi1LinearODESolvedVerified {
		t.Fatalf("ode.MatrixExponentialPade13 companion mismatch: err=%v rep=%+v", err, compPade)
	}

	// 3. Track 3: Aaron R. Bradley IC3 / Property-Directed Reachability (/api/pdr/prove & bdd companion)
	pdrReq := pdr.BuildPipelinedArbiterSafeBenchmark()
	pdrBody, _ := json.Marshal(pdrReq)
	resp3, err := http.Post(srv.URL+"/api/pdr/prove", "application/json", bytes.NewReader(pdrBody))
	if err != nil {
		t.Fatalf("POST /api/pdr/prove failed: %v", err)
	}
	defer resp3.Body.Close()
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/pdr/prove, got %d", resp3.StatusCode)
	}
	var pdrRes pdr.ProveResult
	if err := json.NewDecoder(resp3.Body).Decode(&pdrRes); err != nil {
		t.Fatalf("decode pdr result failed: %v", err)
	}
	if !pdrRes.Safe || pdrRes.PropertyAloneInductive || !pdrRes.InitiationVerified || !pdrRes.ConsecutionVerified || !pdrRes.SafetyEntailmentVerified {
		t.Fatalf("unexpected pdr certificates: %+v", pdrRes)
	}
	st3, err := http.Get(srv.URL + "/_rawgo/pdr/status")
	if err != nil || st3.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/pdr/status failed: err=%v status=%v", err, st3)
	}
	_ = st3.Body.Close()

	compPDR, err := bdd.ProveSafetyIC3PDR(pdrReq.StateVars, pdrReq.InputVars, pdrReq.InitExpr, pdrReq.NextStateExprs, pdrReq.SafetyExpr, 24)
	if err != nil || !compPDR.Safe || compPDR.PropertyAloneInductive || !compPDR.InitiationVerified || !compPDR.ConsecutionVerified || !compPDR.SafetyEntailmentVerified {
		t.Fatalf("bdd.ProveSafetyIC3PDR companion mismatch: err=%v rep=%+v", err, compPDR)
	}

	// 4. Track 4: Erdal Arikan Polar Codes + Tal-Vardy CA-SCL (/api/polar/decode & erasure companion)
	polReq := polar.Build5GControlChannelCASCLBenchmark()
	polBody, _ := json.Marshal(polReq)
	resp4, err := http.Post(srv.URL+"/api/polar/decode", "application/json", bytes.NewReader(polBody))
	if err != nil {
		t.Fatalf("POST /api/polar/decode failed: %v", err)
	}
	defer resp4.Body.Close()
	if resp4.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/polar/decode, got %d", resp4.StatusCode)
	}
	var polRes polar.DecodeResult
	if err := json.NewDecoder(resp4.Body).Decode(&polRes); err != nil {
		t.Fatalf("decode polar result failed: %v", err)
	}
	if polRes.SCDecodedOK || !polRes.CASCLDecodedOK || !polRes.CASCLCRCPassed ||
		!polRes.PolarizationConservationVerified || !polRes.PathMetricExactLikelihoodVerified || !polRes.MatchesMaximumLikelihoodVerified {
		t.Fatalf("unexpected polar certificates: %+v", polRes)
	}
	st4, err := http.Get(srv.URL + "/_rawgo/polar/status")
	if err != nil || st4.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/polar/status failed: err=%v status=%v", err, st4)
	}
	_ = st4.Body.Close()

	compPol, err := erasure.DecodePolarSuccessiveCancellationList(polReq.N, polReq.K, polReq.ListSize, polReq.DesignErasureZ0, polReq.ChannelLLRs)
	if err != nil || !compPol.CRCPassed || !compPol.PolarizationConservationVerified || !compPol.PathMetricExactLikelihoodVerified {
		t.Fatalf("erasure.DecodePolarSuccessiveCancellationList companion mismatch: err=%v rep=%+v", err, compPol)
	}
}
