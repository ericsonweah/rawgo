package main

import "testing"

func TestServiceMeshShowcase(t *testing.T) {
	dec, resps, err := runDemo()
	if err != nil {
		t.Fatalf("runDemo failed: %v", err)
	}
	if len(resps) != 1 || !resps[0].ACK || !dec.Mirrored || dec.Endpoint.ID != "ord-1" {
		t.Fatalf("unexpected servicemesh showcase result: dec=%+v resps=%+v", dec, resps)
	}
}
