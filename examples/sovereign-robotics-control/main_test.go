package main

import (
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSovereignRoboticsControlLQRMTLIPASpectralWaveletAndProcessMine(t *testing.T) {
	rc, err := NewRoboticsControlPlatform()
	if err != nil {
		t.Fatalf("NewRoboticsControlPlatform failed: %v", err)
	}

	srv := httptest.NewServer(rc.Handler())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/robotics/status")
	if err != nil {
		t.Fatalf("GET /api/robotics/status failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
	}

	var rep RoboticsControlReport
	if err := json.NewDecoder(resp.Body).Decode(&rep); err != nil {
		t.Fatalf("decode report: %v", err)
	}

	if math.Abs(rep.KalmanEstimatedVel-2.5) > 0.05 || rep.LQRDAREResidual > 1e-9 || rep.LQRFinalStateNorm > 1e-3 {
		t.Fatalf("unexpected Control metrics: %+v", rep)
	}
	if math.Abs(rep.PIDTrackedPosition-1.0) > 0.02 {
		t.Fatalf("expected PIDTrackedPosition near 1.0, got %.4f", rep.PIDTrackedPosition)
	}
	if !rep.AllenPathConsistent || math.Abs(rep.MTLRobustnessDegree-8.0) > 1e-9 {
		t.Fatalf("unexpected Allen / MTL metrics: %+v", rep)
	}
	if rep.IPAInnerProduct != 157 || !rep.IPAProofVerified || !rep.IPARangeProofVerified {
		t.Fatalf("unexpected Bulletproofs IPA metrics: %+v", rep)
	}
	if rep.FiedlerAlgebraicConn <= 0 || !rep.CheegerInequalityHolds {
		t.Fatalf("unexpected Spectral Fiedler metrics: %+v", rep)
	}
	if rep.DaubechiesD4MaxError > 1e-12 || rep.PHashSimilarHammingDist > 4 {
		t.Fatalf("unexpected Wavelet / pHash metrics: %+v", rep)
	}
	if rep.AlphaMinerReplayFitness != 1.0 || rep.CSAMaximalExactMatch != "_bandana_" {
		t.Fatalf("unexpected ProcessMine / CSA metrics: %+v", rep)
	}
	if !strings.HasPrefix(rep.ImportMapCSPHash, "'sha256-") {
		t.Fatalf("expected valid ImportMapCSPHash, got %q", rep.ImportMapCSPHash)
	}

	// Verify Radix-Trie Router & Isomorphic View ImportMap SSR
	ssrResp, err := http.Get(srv.URL + "/robots/BIPED-01/lqr-mpc-control")
	if err != nil {
		t.Fatalf("GET /robots/BIPED-01/lqr-mpc-control failed: %v", err)
	}
	defer ssrResp.Body.Close()
	if ssrResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on SSR route, got %d", ssrResp.StatusCode)
	}
	bodyBytes, _ := io.ReadAll(ssrResp.Body)
	if !strings.Contains(string(bodyBytes), `<script type="importmap">`) || !strings.Contains(string(bodyBytes), `data-robot="BIPED-01"`) {
		t.Fatalf("expected importmap and robot parameter in SSR HTML, got %s", string(bodyBytes))
	}
}
