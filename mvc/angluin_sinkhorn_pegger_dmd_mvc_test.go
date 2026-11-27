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

	"github.com/ericsonweah/rawgo/primitives/analyzer"
	"github.com/ericsonweah/rawgo/primitives/angluin"
	"github.com/ericsonweah/rawgo/primitives/automata"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/dmd"
	"github.com/ericsonweah/rawgo/primitives/dsp"
	"github.com/ericsonweah/rawgo/primitives/infogeo"
	"github.com/ericsonweah/rawgo/primitives/pegger"
	"github.com/ericsonweah/rawgo/primitives/sinkhorn"
)

func TestMVCAngluinLStarSinkhornOTPeggerPackratAndDMDKoopmanEndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-216-Primitives-E2E")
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

	if app.Angluin == nil || app.Sinkhorn == nil || app.Pegger == nil || app.DMD == nil {
		t.Fatalf("expected Angluin, Sinkhorn, Pegger, and DMD managers to be initialized on mvc.App")
	}
	if got := len(IntegratedPrimitives()); got < 216 {
		t.Fatalf("expected at least 216 IntegratedPrimitives(), got %d", got)
	}

	srv := httptest.NewServer(app.Router)
	defer srv.Close()

	// 1. Track 1: Dana Angluin L* Active Automaton Learning (/api/angluin/learn & automata companion)
	angBody, _ := json.Marshal(angluin.LearnRequest{
		NumStates:       4,
		StartState:      0,
		AcceptingStates: []int{0},
		Alphabet:        []string{"0", "1"},
		Transitions: []angluin.DFATransition{
			{From: 0, Symbol: "0", To: 1},
			{From: 0, Symbol: "1", To: 2},
			{From: 1, Symbol: "0", To: 0},
			{From: 1, Symbol: "1", To: 3},
			{From: 2, Symbol: "0", To: 3},
			{From: 2, Symbol: "1", To: 0},
			{From: 3, Symbol: "0", To: 2},
			{From: 3, Symbol: "1", To: 1},
		},
	})
	resp, err := http.Post(srv.URL+"/api/angluin/learn", "application/json", bytes.NewReader(angBody))
	if err != nil {
		t.Fatalf("POST /api/angluin/learn failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/angluin/learn, got %d", resp.StatusCode)
	}
	var angRes angluin.LearnResult
	if err := json.NewDecoder(resp.Body).Decode(&angRes); err != nil {
		t.Fatalf("decode angluin response: %v", err)
	}
	if angRes.LearnedNumStates != 4 || !angRes.TableClosedVerified || !angRes.TableConsistentVerified || !angRes.TargetEquivalenceVerified {
		t.Fatalf("unexpected Angluin L* result: %+v", angRes)
	}

	compAng, err := automata.LearnDFAWithAngluinLStar(
		4, 0, []int{0}, []string{"0", "1"},
		[]automata.AngluinTransition{
			{From: 0, Symbol: "0", To: 1},
			{From: 0, Symbol: "1", To: 2},
			{From: 1, Symbol: "0", To: 0},
			{From: 1, Symbol: "1", To: 3},
			{From: 2, Symbol: "0", To: 3},
			{From: 2, Symbol: "1", To: 0},
			{From: 3, Symbol: "0", To: 2},
			{From: 3, Symbol: "1", To: 1},
		},
	)
	if err != nil || compAng.LearnedNumStates != 4 || !compAng.TargetEquivalenceVerified {
		t.Fatalf("automata companion LearnDFAWithAngluinLStar failed: %+v, err=%v", compAng, err)
	}

	// 2. Track 2: Marco Cuturi Entropic Sinkhorn Optimal Transport (/api/sinkhorn/transport & infogeo companion)
	sinkBody, _ := json.Marshal(sinkhorn.TransportRequest{
		SourceMarginal: []float64{0.5, 0.3, 0.2},
		TargetMarginal: []float64{0.2, 0.3, 0.5},
		CostMatrix: [][]float64{
			{0.0, 1.0, 4.0},
			{1.0, 0.0, 1.0},
			{4.0, 1.0, 0.0},
		},
		Epsilon:   0.25,
		Tolerance: 1e-10,
		BarycenterHistograms: [][]float64{
			{0.7, 0.2, 0.1},
			{0.1, 0.2, 0.7},
		},
		BarycenterWeights: []float64{0.5, 0.5},
	})
	resp2, err := http.Post(srv.URL+"/api/sinkhorn/transport", "application/json", bytes.NewReader(sinkBody))
	if err != nil {
		t.Fatalf("POST /api/sinkhorn/transport failed: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/sinkhorn/transport, got %d", resp2.StatusCode)
	}
	var sinkRes sinkhorn.TransportResult
	if err := json.NewDecoder(resp2.Body).Decode(&sinkRes); err != nil {
		t.Fatalf("decode sinkhorn response: %v", err)
	}
	if !sinkRes.RowColMarginalsVerified || !sinkRes.StrongDualityGapVerified || !sinkRes.BarycenterNormalizedVerified {
		t.Fatalf("unexpected Sinkhorn result: %+v", sinkRes)
	}

	compSink, err := infogeo.ComputeEntropicSinkhornTransport(
		[]float64{0.5, 0.3, 0.2},
		[]float64{0.2, 0.3, 0.5},
		[][]float64{
			{0.0, 1.0, 4.0},
			{1.0, 0.0, 1.0},
			{4.0, 1.0, 0.0},
		},
		0.25, 500,
	)
	if err != nil || !compSink.RowColMarginalsVerified || !compSink.StrongDualityGapVerified {
		t.Fatalf("infogeo companion ComputeEntropicSinkhornTransport failed: %+v, err=%v", compSink, err)
	}

	// 3. Track 3: Bryan Ford Parsing Expression Grammar Packrat Parser (/api/pegger/parse & analyzer companion)
	pegBody, _ := json.Marshal(pegger.ParseRequest{
		StartRule:        "S",
		Rules:            pegger.BuildAnBnCnGrammar(),
		Input:            "aaabbbccc",
		RequireFullMatch: true,
	})
	resp3, err := http.Post(srv.URL+"/api/pegger/parse", "application/json", bytes.NewReader(pegBody))
	if err != nil {
		t.Fatalf("POST /api/pegger/parse failed: %v", err)
	}
	defer resp3.Body.Close()
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/pegger/parse, got %d", resp3.StatusCode)
	}
	var pegRes pegger.ParseResult
	if err := json.NewDecoder(resp3.Body).Decode(&pegRes); err != nil {
		t.Fatalf("decode pegger response: %v", err)
	}
	if !pegRes.Matched || !pegRes.FullInputMatched || pegRes.ConsumedBytes != 9 || !pegRes.LinearBoundVerified {
		t.Fatalf("unexpected Pegger Packrat result: %+v", pegRes)
	}

	compPeg, err := analyzer.EvaluatePackratPEGGrammar("aaabbbccc")
	if err != nil || !compPeg.Matched || compPeg.ConsumedBytes != 9 || !compPeg.LinearBoundVerified {
		t.Fatalf("analyzer companion EvaluatePackratPEGGrammar failed: %+v, err=%v", compPeg, err)
	}

	// 4. Track 4: Peter Schmid Dynamic Mode Decomposition & Koopman Spectral Analysis (/api/dmd/analyze & dsp companion)
	omega := 2.0 * math.Pi * 1.5
	dt := 0.05
	snapshots := make([][]float64, 4)
	for i := 0; i < 4; i++ {
		snapshots[i] = make([]float64, 20)
		for step := 0; step < 20; step++ {
			tm := float64(step) * dt
			snapshots[i][step] = math.Exp(-0.1*tm) * math.Cos(omega*tm+float64(i+1)*0.4)
		}
	}
	dmdBody, _ := json.Marshal(dmd.DMDRequest{
		Snapshots:  snapshots,
		Dt:         dt,
		TargetRank: 2,
	})
	resp4, err := http.Post(srv.URL+"/api/dmd/analyze", "application/json", bytes.NewReader(dmdBody))
	if err != nil {
		t.Fatalf("POST /api/dmd/analyze failed: %v", err)
	}
	defer resp4.Body.Close()
	if resp4.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/dmd/analyze, got %d", resp4.StatusCode)
	}
	var dmdRes dmd.DMDResult
	if err := json.NewDecoder(resp4.Body).Decode(&dmdRes); err != nil {
		t.Fatalf("decode dmd response: %v", err)
	}
	if dmdRes.TruncationRank != 2 || !dmdRes.SpectralInvariantsValid || dmdRes.RelativeReconstructionL2 > 1e-10 {
		t.Fatalf("unexpected DMD result: %+v", dmdRes)
	}

	compDMD, err := dsp.AnalyzeSignalKoopmanDMD(snapshots, dt)
	if err != nil || !compDMD.SpectralInvariantsValid || math.Abs(compDMD.DominantFrequencyHz-1.5) > 1e-6 {
		t.Fatalf("dsp companion AnalyzeSignalKoopmanDMD failed: %+v, err=%v", compDMD, err)
	}

	// 5. Verify all 4 /_rawgo/*/status endpoints return 200 OK
	for _, statusPath := range []string{
		"/_rawgo/angluin/status",
		"/_rawgo/sinkhorn/status",
		"/_rawgo/pegger/status",
		"/_rawgo/dmd/status",
	} {
		stResp, err := http.Get(srv.URL + statusPath)
		if err != nil {
			t.Fatalf("GET %s failed: %v", statusPath, err)
		}
		stResp.Body.Close()
		if stResp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK from %s, got %d", statusPath, stResp.StatusCode)
		}
	}
}
