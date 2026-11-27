package main

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/nexosjs"
)

func TestSovereignObliviousCloudORAMDKGSessionTypeAbsInterpAndNetCalc(t *testing.T) {
	oc, err := NewObliviousCloudPlatform()
	if err != nil {
		t.Fatalf("NewObliviousCloudPlatform failed: %v", err)
	}

	srv := httptest.NewServer(oc.Handler())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/oblivious-cloud/status")
	if err != nil {
		t.Fatalf("GET /api/oblivious-cloud/status failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
	}

	var rep ObliviousCloudReport
	if err := json.NewDecoder(resp.Body).Decode(&rep); err != nil {
		t.Fatalf("decode report: %v", err)
	}

	if !rep.PathORAMVerified || rep.TwoServerPIRBlock != "shard-2-charlie2" || rep.SSEMatchedDocs != 2 {
		t.Fatalf("unexpected ORAM/PIR/SSE metrics: %+v", rep)
	}
	if rep.DKGQualifiedDealers != 4 || rep.DKGDisqualifiedNode != 4 || !rep.ThresholdSchnorrValid {
		t.Fatalf("unexpected DKG / Threshold Schnorr metrics: %+v", rep)
	}
	if !rep.SessionTypesDual || !rep.StrongBisimulationValid || !rep.CSPFailuresRefined {
		t.Fatalf("unexpected SessionType / Bisimulation / CSP metrics: %+v", rep)
	}
	if !rep.DBMClosureConsistent || !rep.LoopBoundsSafe {
		t.Fatalf("unexpected Abstract Interpretation metrics: %+v", rep)
	}
	if math.Abs(rep.PBOOEndToEndDelaySec-0.018) > 1e-6 || rep.WFQFirstPacketID != "enclave-pkt-1" {
		t.Fatalf("unexpected Network Calculus metrics: %+v", rep)
	}
	if !rep.FountainRecoveredExact || rep.Hamming74CorrectedNibble != 11 {
		t.Fatalf("unexpected Fountain / Hamming74 metrics: %+v", rep)
	}
	if rep.RANSCompressionRatio < 4.0 || rep.EliasFanoNextGEQ != 512 || rep.WaveletTreeQuantileMed != 5 {
		t.Fatalf("unexpected Entropy / Succinct metrics: %+v", rep)
	}

	// Verify NexosJS v0.2.0 SSR & Partial Sub-Layout Navigation
	ssrResp, err := http.Get(srv.URL + "/enclaves/ENC-01/oblivious-ram")
	if err != nil {
		t.Fatalf("GET /enclaves/ENC-01/oblivious-ram failed: %v", err)
	}
	defer ssrResp.Body.Close()
	if ssrResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on SSR route, got %d", ssrResp.StatusCode)
	}

	gen := oc.nexosSrv.Recovery().Current()
	diffReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/enclaves/ENC-01/formal-session", nil)
	diffReq.Header.Set("Accept", "application/vnd.nexos.page+json")
	diffReq.Header.Set(nexosjs.HeaderNexosFromPath, "/enclaves/ENC-01/oblivious-ram")
	diffReq.Header.Set(nexosjs.HeaderNexosBuild, gen.BuildID)
	diffReq.Header.Set(nexosjs.HeaderNexosRuntime, gen.RuntimeID)
	diffReq.Header.Set(nexosjs.HeaderNexosEpoch, gen.Epoch)
	diffResp, err := http.DefaultClient.Do(diffReq)
	if err != nil {
		t.Fatalf("partial navigation failed: %v", err)
	}
	defer diffResp.Body.Close()
	if diffResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on partial navigation, got %d", diffResp.StatusCode)
	}
	var navPayload map[string]any
	if err := json.NewDecoder(diffResp.Body).Decode(&navPayload); err != nil {
		t.Fatalf("decode navPayload: %v", err)
	}
	layoutDiff, _ := navPayload["layoutDiff"].(map[string]any)
	if layoutDiff["pivotLayoutId"] != "enclave-shell" {
		t.Fatalf("expected pivotLayoutId=enclave-shell, got %+v", layoutDiff)
	}
}
