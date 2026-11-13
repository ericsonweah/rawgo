package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/ericsonweah/rawgo/primitives/servicemesh"
)

func runDemo() (servicemesh.RouteDecision, []servicemesh.DiscoveryResponse, error) {
	cp := servicemesh.NewControlPlane()
	sc := servicemesh.NewSidecarProxy("sidecar-1")
	cp.RegisterSidecar(sc)

	resps := cp.PublishSnapshot(servicemesh.ResourceSnapshot{
		Version: "2026.11.09-1",
		Clusters: []servicemesh.ClusterSpec{
			{
				Name: "orders-stable",
				Endpoints: []servicemesh.EndpointSpec{
					{ID: "ord-1", Address: "10.1.0.1:9000", Weight: 10},
				},
			},
			{
				Name: "orders-shadow",
				Endpoints: []servicemesh.EndpointSpec{
					{ID: "ord-sh-1", Address: "10.1.9.1:9000", Weight: 10},
				},
			},
		},
		Routes: []servicemesh.RouteSpec{
			{
				Name:          "orders-api",
				PathPrefix:    "/v1/orders",
				Targets:       []servicemesh.WeightedClusterTarget{{Cluster: "orders-stable", Weight: 100}},
				MirrorCluster: "orders-shadow",
			},
		},
	})
	req := httptest.NewRequest(http.MethodGet, "/v1/orders/42", nil)
	dec, err := sc.RouteRequest(req, time.Now().UTC())
	return dec, resps, err
}

func main() {
	dec, resps, err := runDemo()
	if err != nil {
		panic(err)
	}
	fmt.Printf("servicemesh-showcase: version=%s ack=%v endpoint=%s mirrored=%v\n",
		resps[0].ActiveVersion, resps[0].ACK, dec.Endpoint.Address, dec.Mirrored)
}
