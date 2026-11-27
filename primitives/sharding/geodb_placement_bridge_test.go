package sharding

import (
	"errors"
	"strings"
	"testing"
)

func TestSovereignRingRouterStrictZoneIsolation(t *testing.T) {
	router := NewSovereignRingRouter(64)
	router.RegisterZoneNode("EU-ONLY", "eu-shard-1")
	router.RegisterZoneNode("EU-ONLY", "eu-shard-2")
	router.RegisterZoneNode("EU-ONLY", "eu-shard-3")
	router.RegisterZoneNode("US-ONLY", "us-shard-1")
	router.RegisterZoneNode("US-ONLY", "us-shard-2")

	prim, reps, err := router.LocateSovereignShard("EU-ONLY", "tenant-berlin-42", 2)
	if err != nil {
		t.Fatalf("LocateSovereignShard(EU-ONLY): %v", err)
	}
	if !strings.HasPrefix(prim, "eu-shard-") || len(reps) != 2 {
		t.Fatalf("expected EU primary and 2 EU replicas, got primary=%q replicas=%v", prim, reps)
	}
	for _, r := range reps {
		if !strings.HasPrefix(r, "eu-shard-") || r == prim {
			t.Fatalf("expected distinct EU replica, got %q (primary=%q)", r, prim)
		}
	}

	if _, _, err := router.LocateSovereignShard("APAC-ONLY", "tenant-tokyo-1", 1); !errors.Is(err, ErrSovereignZoneEmpty) {
		t.Fatalf("expected ErrSovereignZoneEmpty for unpopulated APAC-ONLY zone, got %v", err)
	}
}
