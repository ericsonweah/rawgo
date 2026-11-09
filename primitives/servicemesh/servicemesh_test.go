package servicemesh

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestControlPlaneACKNACKP2CEWMAOutlierEjectionAndShadowMirroring(t *testing.T) {
	cp := NewControlPlane()
	sidecar := NewSidecarProxy("sidecar-edge-1")
	cp.RegisterSidecar(sidecar)

	// 1. Publish valid v1 snapshot -> ACK
	snapV1 := ResourceSnapshot{
		Version: "v1",
		Clusters: []ClusterSpec{
			{
				Name: "payments-v1",
				Endpoints: []EndpointSpec{
					{ID: "ep-fast", Address: "10.0.1.10:8080", Weight: 1},
					{ID: "ep-slow", Address: "10.0.1.11:8080", Weight: 1},
				},
				OutlierPolicy: OutlierPolicy{
					Consecutive5xx:   2,
					BaseEjectionTime: 10 * time.Second,
					MaxEjectionTime:  60 * time.Second,
				},
			},
			{
				Name: "payments-shadow",
				Endpoints: []EndpointSpec{
					{ID: "ep-shadow-1", Address: "10.0.9.99:8080", Weight: 1},
				},
			},
		},
		Routes: []RouteSpec{
			{
				Name:          "checkout-route",
				PathPrefix:    "/api/checkout",
				Targets:       []WeightedClusterTarget{{Cluster: "payments-v1", Weight: 100}},
				MirrorCluster: "payments-shadow",
			},
		},
	}

	resps := cp.PublishSnapshot(snapV1)
	if len(resps) != 1 || !resps[0].ACK || sidecar.ActiveVersion() != "v1" {
		t.Fatalf("expected ACK for v1, got %+v", resps)
	}

	// 2. Publish invalid v2 snapshot (references non-existent cluster) -> NACK & retains v1
	badSnapV2 := ResourceSnapshot{
		Version:  "v2-broken",
		Clusters: snapV1.Clusters,
		Routes: []RouteSpec{
			{
				Name:       "broken-route",
				PathPrefix: "/api/checkout",
				Targets:    []WeightedClusterTarget{{Cluster: "non-existent-cluster", Weight: 100}},
			},
		},
	}
	respsV2 := cp.PublishSnapshot(badSnapV2)
	if len(respsV2) != 1 || respsV2[0].ACK || sidecar.ActiveVersion() != "v1" {
		t.Fatalf("expected NACK retaining active_version=v1, got %+v", respsV2)
	}

	// 3. Peak-EWMA + P2C prefers faster endpoint
	now := time.Now().UTC()
	sidecar.RecordOutcome("payments-v1", "ep-fast", 200, 2*time.Millisecond, now)
	sidecar.RecordOutcome("payments-v1", "ep-slow", 200, 250*time.Millisecond, now)

	ep, err := sidecar.SelectEndpoint("payments-v1", now)
	if err != nil || ep.ID != "ep-fast" {
		t.Fatalf("expected P2C + Peak-EWMA to select ep-fast, got %+v (err=%v)", ep, err)
	}

	// 4. Consecutive 5xx Outlier Detection ejects ep-fast -> traffic shifts to ep-slow, then recovers after 10s
	if ejected := sidecar.RecordOutcome("payments-v1", "ep-fast", 502, 5*time.Millisecond, now); ejected {
		t.Fatalf("expected first 502 not to eject yet (threshold=2)")
	}
	if ejected := sidecar.RecordOutcome("payments-v1", "ep-fast", 503, 5*time.Millisecond, now); !ejected {
		t.Fatalf("expected second consecutive 5xx to eject ep-fast")
	}

	epDuringEjection, err := sidecar.SelectEndpoint("payments-v1", now.Add(2*time.Second))
	if err != nil || epDuringEjection.ID != "ep-slow" {
		t.Fatalf("expected only healthy endpoint ep-slow during ejection window, got %+v", epDuringEjection)
	}

	// After 11s (> BaseEjectionTime=10s), ep-fast automatically recovers and wins P2C again
	epAfterRecovery, err := sidecar.SelectEndpoint("payments-v1", now.Add(11*time.Second))
	if err != nil || epAfterRecovery.ID != "ep-fast" {
		t.Fatalf("expected ep-fast to recover after ejection window and win P2C, got %+v", epAfterRecovery)
	}

	// 5. L7 RouteRequest with Shadow Traffic Mirroring
	req := httptest.NewRequest(http.MethodPost, "/api/checkout/charge", nil)
	decision, err := sidecar.RouteRequest(req, now.Add(12*time.Second))
	if err != nil || !decision.Mirrored || decision.MirrorEndpoint != "10.0.9.99:8080" {
		t.Fatalf("expected mirrored RouteDecision, got %+v (err=%v)", decision, err)
	}
	if len(sidecar.MirroredEvents()) != 1 {
		t.Fatalf("expected 1 shadow mirror event, got %d", len(sidecar.MirroredEvents()))
	}
}
