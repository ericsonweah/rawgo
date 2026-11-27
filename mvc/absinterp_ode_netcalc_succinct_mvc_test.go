package mvc

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/absinterp"
	"github.com/ericsonweah/rawgo/primitives/analyzer"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/netcalc"
	"github.com/ericsonweah/rawgo/primitives/quic"
	"github.com/ericsonweah/rawgo/primitives/sim"
)

func TestMVCAbsInterpDBMFixpointODESymplecticNetCalcPBOOAndSuccinctWaveletEndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-140-Primitives-E2E")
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

	if app.AbsInterp == nil || app.ODE == nil || app.NetCalc == nil || app.Succinct == nil {
		t.Fatalf("expected AbsInterp, ODE, NetCalc, and Succinct managers to be wired on mvc.App")
	}

	srv := httptest.NewServer(app.Router)
	defer srv.Close()

	// 1. Track 1: Abstract Interpretation Widening/Narrowing & Analyzer Slice Bounds Proof
	absBody, _ := json.Marshal(map[string]any{
		"loop_spec": absinterp.LoopAnalysisSpec{
			IndexVar:       "i",
			InitLow:        0,
			InitHigh:       0,
			GuardUpperExcl: 64,
			StepLow:        1,
			StepHigh:       1,
			ArrayLengths:   map[string]int64{"buf": 72},
			AccessOffsets:  map[string]int64{"buf": 8},
		},
		"slice_spec": analyzer.LoopBoundsCheckSpec{
			LoopVar:        "i",
			InitValue:      0,
			LimitExclusive: 64,
			Step:           1,
			SliceName:      "buf",
			SliceCapacity:  72,
			IndexOffset:    8,
		},
	})
	resp1, err := http.Post(srv.URL+"/api/absinterp/verify", "application/json", bytes.NewReader(absBody))
	if err != nil {
		t.Fatalf("POST /api/absinterp/verify: %v", err)
	}
	defer resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/absinterp/verify, got %d", resp1.StatusCode)
	}
	var absRes struct {
		FixpointReport absinterp.LoopFixpointReport          `json:"fixpoint_report"`
		SliceBounds    analyzer.LoopBoundsVerificationResult `json:"slice_bounds"`
	}
	if err := json.NewDecoder(resp1.Body).Decode(&absRes); err != nil {
		t.Fatalf("decode absinterp response: %v", err)
	}
	if !absRes.FixpointReport.ArrayBoundsSafe || !absRes.SliceBounds.BoundsProvenSafe {
		t.Fatalf("expected proven safe array and slice bounds, got %+v", absRes)
	}

	// 2. Track 2: Symplectic Velocity-Verlet & PSFA Transient Fluid Queue ODE
	odeBody, _ := json.Marshal(map[string]any{
		"mass":      1.0,
		"stiffness": 4.0,
		"q0":        1.0,
		"p0":        0.0,
		"dt":        0.01,
		"steps":     400,
		"fluid_queue": sim.FluidQueueODEParams{
			Servers:              4,
			ServiceRatePerServer: 25.0,
			BaseArrivalRate:      50.0,
			SurgeArrivalRate:     150.0,
			SurgeStartSec:        1.0,
			SurgeEndSec:          4.0,
			HorizonSec:           10.0,
			StepSec:              0.05,
			InitialBacklog:       1.0,
		},
	})
	resp2, err := http.Post(srv.URL+"/api/ode/integrate", "application/json", bytes.NewReader(odeBody))
	if err != nil {
		t.Fatalf("POST /api/ode/integrate: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/ode/integrate, got %d", resp2.StatusCode)
	}

	// 3. Track 3: Min-Plus Network Calculus Pay-Bursts-Only-Once & QUIC Pacing Bounds
	ncBody, _ := json.Marshal(map[string]any{
		"arrival": netcalc.ArrivalCurve{BurstSigma: 64_000, RateRho: 1_000_000},
		"hops": []netcalc.ServiceCurve{
			{RateR: 10_000_000, LatencyT: 0.002},
			{RateR: 10_000_000, LatencyT: 0.002},
			{RateR: 10_000_000, LatencyT: 0.002},
		},
		"quic_spec": quic.QUICNetworkCalculusSpec{
			BurstBytes:        64_000,
			PacingBytesPerSec: 1_000_000,
			HopRatesBytesSec:  []float64{10_000_000, 10_000_000, 10_000_000},
			HopLatenciesSec:   []float64{0.002, 0.002, 0.002},
		},
	})
	resp3, err := http.Post(srv.URL+"/api/netcalc/bounds", "application/json", bytes.NewReader(ncBody))
	if err != nil {
		t.Fatalf("POST /api/netcalc/bounds: %v", err)
	}
	defer resp3.Body.Close()
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/netcalc/bounds, got %d", resp3.StatusCode)
	}

	// 4. Track 4: Succinct Elias-Fano & Wavelet Tree Range Quantile + Roaring Elias-Fano Snapshot
	sucBody, _ := json.Marshal(map[string]any{
		"sorted_monotone": []uint64{10, 25, 90, 250, 1024, 4096},
		"target_geq":      200,
		"sequence":        []int{9, 1, 7, 3, 7, 2, 8, 5, 7, 4},
		"range_l":         2,
		"range_r":         8,
		"quantile_k":      2,
	})
	resp4, err := http.Post(srv.URL+"/api/succinct/query", "application/json", bytes.NewReader(sucBody))
	if err != nil {
		t.Fatalf("POST /api/succinct/query: %v", err)
	}
	defer resp4.Body.Close()
	if resp4.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/succinct/query, got %d", resp4.StatusCode)
	}
	var sucRes struct {
		NextGEQVal    uint64 `json:"next_geq_val"`
		RangeQuantile int    `json:"range_quantile"`
	}
	if err := json.NewDecoder(resp4.Body).Decode(&sucRes); err != nil {
		t.Fatalf("decode succinct response: %v", err)
	}
	if sucRes.NextGEQVal != 250 || sucRes.RangeQuantile != 5 {
		t.Fatalf("unexpected succinct query result: %+v", sucRes)
	}
	efRoar := app.Succinct.CompactRoaringBitmap([]uint32{5, 50, 500, 5000})
	if efRoar.Count != 4 || efRoar.Get(2) != 500 {
		t.Fatalf("unexpected CompactRoaringBitmap result: %+v", efRoar)
	}
}
