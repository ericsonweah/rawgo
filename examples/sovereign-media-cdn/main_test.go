package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSovereignMediaCDNWebRTCWaveletEntropyErasureCDCShardingAndSketch(t *testing.T) {
	handler, summary, err := NewMediaCDNServer()
	if err != nil {
		t.Fatalf("NewMediaCDNServer failed: %v", err)
	}

	if summary.STUNMappedAddress != "203.0.113.42:54321" || !summary.STUNFingerprintValid {
		t.Fatalf("unexpected STUN binding response: %+v", summary)
	}
	if summary.ICENominatedPairType != "host->host" || summary.TURNRelayedFrameBytes != 35 {
		t.Fatalf("unexpected ICE/TURN relay result: %+v", summary)
	}
	if summary.WaveletAudioReconError > 1e-11 || summary.KeyframePHashDistance != 0 {
		t.Fatalf("unexpected Wavelet/pHash result: %+v", summary)
	}
	if !summary.EntropyRoundTripVerified || summary.CompressedSegmentBytes >= summary.RawSegmentBytes {
		t.Fatalf("expected lossless LZ77+rANS compression (< %d B), got %+v", summary.RawSegmentBytes, summary)
	}
	if !summary.RSReconstructedVerified || len(summary.RSHerealedShards) != 2 {
		t.Fatalf("expected Cauchy RS(4,2) self-healing of 2 shards, got %+v", summary)
	}
	if !summary.FastCDCDeltaVerified || summary.FastCDCSavedBytesRatio < 0.70 {
		t.Fatalf("expected FastCDC delta savings >= 70%%, got %+v", summary)
	}
	if summary.BoundedEdgeMaxLoad > 13 {
		t.Fatalf("expected bounded-load PoP max load <= 13, got %d", summary.BoundedEdgeMaxLoad)
	}
	if summary.HLLConcurrentViewers < 470 || summary.HLLConcurrentViewers > 530 || summary.CMSHotStreamRequests != 500 {
		t.Fatalf("unexpected QoE sketch estimates: %+v", summary)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/media-cdn/summary", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/media-cdn/summary status = %d", rec.Code)
	}
	var apiSummary MediaCDNSummary
	if err := json.Unmarshal(rec.Body.Bytes(), &apiSummary); err != nil {
		t.Fatalf("unmarshal summary: %v", err)
	}
	if apiSummary.BroadcastID != "GLOBAL-UHD-8K-LOW-LATENCY-BROADCAST-01" {
		t.Fatalf("unexpected broadcast ID: %q", apiSummary.BroadcastID)
	}

	htmlReq := httptest.NewRequest(http.MethodGet, "/studio/uhd-8k-main/monitor", nil)
	htmlRec := httptest.NewRecorder()
	handler.ServeHTTP(htmlRec, htmlReq)
	if htmlRec.Code != http.StatusOK || !strings.Contains(htmlRec.Body.String(), "importmap") {
		t.Fatalf("unexpected HTML studio response: status=%d", htmlRec.Code)
	}
}
