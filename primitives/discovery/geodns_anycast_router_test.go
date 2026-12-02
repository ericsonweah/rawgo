package discovery

import "testing"

func TestGeoPoolRegistryLatencyRoutingAndAutomaticEvacuation(t *testing.T) {
	reg := NewGeoPoolRegistry()
	reg.UpsertPolicy(GeoRoutingPolicy{
		PolicyID:           "geo_prod",
		Domain:             "api.sovereign.example",
		Enabled:            true,
		LatencyBiasPct:     80,
		AutoEvacuateErrors: 2,
		Endpoints: []GeoEndpoint{
			{EndpointID: "ep-iad", Region: "us-east", TargetHost: "iad.edge.example", Weight: 100, ObservedLatencyMS: 11, Healthy: true},
			{EndpointID: "ep-fra", Region: "eu-central", TargetHost: "fra.edge.example", Weight: 100, ObservedLatencyMS: 14, Healthy: true},
			{EndpointID: "ep-nrt", Region: "ap-northeast", TargetHost: "nrt.edge.example", Weight: 100, ObservedLatencyMS: 16, Healthy: true},
		},
	})

	// Frankfurt client routes locally to eu-central
	d1 := reg.EvaluateClientRoute("geo_prod", "eu-central")
	if d1.SelectedRegion != "eu-central" || d1.FailoverTriggered {
		t.Fatalf("expected eu-central primary selection without failover, got %+v", d1)
	}

	// Evacuate eu-central -> Frankfurt client automatically fails over to next-closest healthy region (us-east)
	if _, ok := reg.SetRegionEvacuation("geo_prod", "eu-central", "fiber cut maintenance", true); !ok {
		t.Fatal("expected SetRegionEvacuation to match eu-central")
	}
	d2 := reg.EvaluateClientRoute("geo_prod", "eu-central")
	if !d2.FailoverTriggered || d2.EvacuatedPrimaryRegion != "eu-central" || d2.SelectedRegion != "us-east" {
		t.Fatalf("expected automatic failover from eu-central to us-east, got %+v", d2)
	}

	// Consecutive probe failures auto-evacuate ap-northeast
	evac1, _ := reg.RecordEndpointProbe("geo_prod", "ep-nrt", false, 0)
	evac2, _ := reg.RecordEndpointProbe("geo_prod", "ep-nrt", false, 0)
	if evac1 || !evac2 {
		t.Fatalf("expected auto-evacuation on 2nd consecutive failure, got evac1=%v evac2=%v", evac1, evac2)
	}

	tel := reg.Telemetry("geo_prod")
	if tel.TotalQueries != 2 || tel.FailoverHits != 1 || tel.PoolHealthPct != 33 {
		t.Fatalf("unexpected pool telemetry: %+v", tel)
	}
}
