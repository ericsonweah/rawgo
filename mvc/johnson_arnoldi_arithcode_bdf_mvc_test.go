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

	"github.com/ericsonweah/rawgo/primitives/arithcode"
	"github.com/ericsonweah/rawgo/primitives/arnoldi"
	"github.com/ericsonweah/rawgo/primitives/bdf"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/entropy"
	"github.com/ericsonweah/rawgo/primitives/graph"
	"github.com/ericsonweah/rawgo/primitives/johnson"
	"github.com/ericsonweah/rawgo/primitives/ode"
	"github.com/ericsonweah/rawgo/primitives/solver"
)

func TestMVCJohnsonAPSPArnoldiGMRESArithCodeAndGearBDFEndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-236-Primitives-E2E")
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

	if app.Johnson == nil || app.Arnoldi == nil || app.ArithCode == nil || app.BDF == nil {
		t.Fatalf("expected Johnson, Arnoldi, ArithCode, and BDF managers to be initialized on mvc.App")
	}
	if got := len(IntegratedPrimitives()); got < 236 {
		t.Fatalf("expected at least 236 IntegratedPrimitives(), got %d", got)
	}

	srv := httptest.NewServer(app.Router)
	defer srv.Close()

	// 1. Track 1: Donald B. Johnson Sparse Negative-Weight APSP & Karp Mean Cycle (/api/johnson/apsp & graph companion)
	jReq := johnson.BuildJohnsonSparseNegativeBenchmark()
	jBody, _ := json.Marshal(jReq)
	resp1, err := http.Post(srv.URL+"/api/johnson/apsp", "application/json", bytes.NewReader(jBody))
	if err != nil {
		t.Fatalf("POST /api/johnson/apsp failed: %v", err)
	}
	defer resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/johnson/apsp, got %d", resp1.StatusCode)
	}
	var jRes johnson.APSPResult
	if err := json.NewDecoder(resp1.Body).Decode(&jRes); err != nil {
		t.Fatalf("decode johnson result failed: %v", err)
	}
	if jRes.HasNegativeCycle || !jRes.ReducedCostsNonNegativeVerified || !jRes.BellmanOptimalityVerified || !jRes.FloydWarshallMatchVerified || !jRes.KarpSignConsistencyVerified {
		t.Fatalf("unexpected johnson certificates: %+v", jRes)
	}
	st1, err := http.Get(srv.URL + "/_rawgo/johnson/status")
	if err != nil || st1.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/johnson/status failed: err=%v status=%v", err, st1)
	}
	_ = st1.Body.Close()

	gArcs := make([]graph.JohnsonWeightedArc, len(jReq.Edges))
	for i, e := range jReq.Edges {
		gArcs[i] = graph.JohnsonWeightedArc{From: e.From, To: e.To, Weight: e.Weight}
	}
	compJohnson, err := graph.ComputeJohnsonAPSP(jReq.NumVertices, gArcs)
	if err != nil {
		t.Fatalf("graph.ComputeJohnsonAPSP failed: %v", err)
	}
	if !compJohnson.ReducedCostsNonNegativeVerified || !compJohnson.FloydWarshallMatchVerified ||
		math.Abs(compJohnson.Distances[0][jReq.NumVertices-1]-jRes.Distances[0][jReq.NumVertices-1]) > 1e-11 {
		t.Fatalf("graph Johnson companion mismatch: comp=%+v mvc=%+v", compJohnson, jRes)
	}

	// 2. Track 2: Walter Arnoldi Hessenberg Reduction & Saad-Schultz GMRES(m) (/api/arnoldi/solve & solver companion)
	aReq := arnoldi.BuildConvectionDiffusionGMRESBenchmark()
	aBody, _ := json.Marshal(aReq)
	resp2, err := http.Post(srv.URL+"/api/arnoldi/solve", "application/json", bytes.NewReader(aBody))
	if err != nil {
		t.Fatalf("POST /api/arnoldi/solve failed: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/arnoldi/solve, got %d", resp2.StatusCode)
	}
	var aRes arnoldi.SolveResult
	if err := json.NewDecoder(resp2.Body).Decode(&aRes); err != nil {
		t.Fatalf("decode arnoldi result failed: %v", err)
	}
	if !aRes.KrylovOrthonormalityVerified || !aRes.ArnoldiRelationVerified || !aRes.MonotonicResidualVerified || !aRes.GivensResidualIdentityVerified || !aRes.LinearSystemConvergedVerified {
		t.Fatalf("unexpected arnoldi certificates: %+v", aRes)
	}
	st2, err := http.Get(srv.URL + "/_rawgo/arnoldi/status")
	if err != nil || st2.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/arnoldi/status failed: err=%v status=%v", err, st2)
	}
	_ = st2.Body.Close()

	compGMRES, err := solver.SolveNonSymmetricGMRES(aReq.Matrix, aReq.RHS, aReq.RestartDim, aReq.MaxRestarts, aReq.Tolerance)
	if err != nil {
		t.Fatalf("solver.SolveNonSymmetricGMRES failed: %v", err)
	}
	if !compGMRES.Converged || !compGMRES.KrylovOrthonormalityVerified || !compGMRES.GivensResidualIdentityVerified {
		t.Fatalf("solver GMRES companion mismatch: %+v", compGMRES)
	}

	// 3. Track 3: Witten-Neal-Cleary Adaptive Fenwick Arithmetic Coding & rANS (/api/arithcode/compress & entropy companion)
	acReq := arithcode.BuildSkewedSourceArithmeticBenchmark()
	acBody, _ := json.Marshal(acReq)
	resp3, err := http.Post(srv.URL+"/api/arithcode/compress", "application/json", bytes.NewReader(acBody))
	if err != nil {
		t.Fatalf("POST /api/arithcode/compress failed: %v", err)
	}
	defer resp3.Body.Close()
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/arithcode/compress, got %d", resp3.StatusCode)
	}
	var acRes arithcode.CompressResult
	if err := json.NewDecoder(resp3.Body).Decode(&acRes); err != nil {
		t.Fatalf("decode arithcode result failed: %v", err)
	}
	if !acRes.FenwickPrefixInvariantVerified || !acRes.LosslessRoundtripVerified || !acRes.ShannonBoundVerified || !acRes.SubBitPerSymbolVerified {
		t.Fatalf("unexpected arithcode certificates: %+v", acRes)
	}
	st3, err := http.Get(srv.URL + "/_rawgo/arithcode/status")
	if err != nil || st3.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/arithcode/status failed: err=%v status=%v", err, st3)
	}
	_ = st3.Body.Close()

	compEnt, err := entropy.CompressArithmeticAndCompareEntropyCodecs(acReq.Payload)
	if err != nil {
		t.Fatalf("entropy.CompressArithmeticAndCompareEntropyCodecs failed: %v", err)
	}
	if !compEnt.LosslessRoundtripVerified || !compEnt.BeatsHuffmanFloorVerified || compEnt.ArithmeticCompressedBytes != acRes.AdaptiveCompressedBytes {
		t.Fatalf("entropy arithmetic companion mismatch: comp=%+v mvc=%+v", compEnt, acRes)
	}

	// 4. Track 4: C. William Gear Stiff BDF1..BDF5 Integrator & Dahlquist Wedge (/api/bdf/integrate & ode companion)
	bReq := bdf.BuildRobertsonStiffKineticsBenchmark()
	bBody, _ := json.Marshal(bReq)
	resp4, err := http.Post(srv.URL+"/api/bdf/integrate", "application/json", bytes.NewReader(bBody))
	if err != nil {
		t.Fatalf("POST /api/bdf/integrate failed: %v", err)
	}
	defer resp4.Body.Close()
	if resp4.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/bdf/integrate, got %d", resp4.StatusCode)
	}
	var bRes bdf.IntegrateResult
	if err := json.NewDecoder(resp4.Body).Decode(&bRes); err != nil {
		t.Fatalf("decode bdf result failed: %v", err)
	}
	if !bRes.GearOrderConditionsVerified || !bRes.DahlquistWedgeVerified || !bRes.NonlinearNewtonConvergedVerified || !bRes.MassOrAnalyticalInvariantVerified {
		t.Fatalf("unexpected bdf certificates: %+v", bRes)
	}
	st4, err := http.Get(srv.URL + "/_rawgo/bdf/status")
	if err != nil || st4.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/bdf/status failed: err=%v status=%v", err, st4)
	}
	_ = st4.Body.Close()

	compBDF, err := ode.IntegrateGearBDF(func(_ float64, y []float64) []float64 {
		r1 := 0.04 * y[0]
		r2 := 1e4 * y[1] * y[2]
		r3 := 3e7 * y[1] * y[1]
		return []float64{-r1 + r2, r1 - r2 - r3, r3}
	}, 0.0, 100.0, []float64{1.0, 0.0, 0.0}, ode.GearBDFOptions{
		InitialStep: 1e-6,
		RelTol:      1e-7,
		AbsTol:      1e-10,
		MaxOrder:    5,
	})
	if err != nil {
		t.Fatalf("ode.IntegrateGearBDF failed: %v", err)
	}
	lastY := compBDF.Points[len(compBDF.Points)-1].Y
	if math.Abs((lastY[0]+lastY[1]+lastY[2])-1.0) > 1e-10 || compBDF.MaxOrderUsed < 3 {
		t.Fatalf("ode Gear BDF companion mismatch: %+v", compBDF)
	}
}
