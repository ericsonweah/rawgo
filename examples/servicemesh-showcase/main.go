package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ericsonweah/rawgo/primitives/servicemesh"
)

func runDemo() (servicemesh.RouteDecision, []servicemesh.DiscoveryResponse, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. Real upstream servers: flakyord-1 (returns 503 once), healthy ord-1, and shadow canary ord-sh-1
	var flakyHits atomic.Int32
	flakySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		flakyHits.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer flakySrv.Close()

	healthySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok","node":"ord-1"}`))
	}))
	defer healthySrv.Close()

	shadowCh := make(chan string, 2)
	shadowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case shadowCh <- r.URL.Path:
		default:
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer shadowSrv.Close()

	stripHTTP := func(u string) string { return strings.TrimPrefix(u, "http://") }

	// 2. Networked xDS ControlPlane HTTP server + HMAC-SHA256 auth + Sidecar SyncOnceHTTP
	secret := []byte("mesh-showcase-hmac-secret")
	cp := servicemesh.NewControlPlane()
	cpSrv := httptest.NewServer(cp.HTTPHandler(secret))
	defer cpSrv.Close()

	sc := servicemesh.NewSidecarProxy("sidecar-1")
	defer sc.Close()

	cp.PublishSnapshot(servicemesh.ResourceSnapshot{
		Version: "2026.11.13-v2",
		Clusters: []servicemesh.ClusterSpec{
			{
				Name:        "orders-stable",
				MaxInFlight: 64,
				OutlierPolicy: servicemesh.OutlierPolicy{
					Consecutive5xx:   1,
					BaseEjectionTime: 10 * time.Second,
					MaxEjectionTime:  30 * time.Second,
				},
				Endpoints: []servicemesh.EndpointSpec{
					{ID: "ord-flaky", Address: stripHTTP(flakySrv.URL), Weight: 10},
					{ID: "ord-1", Address: stripHTTP(healthySrv.URL), Weight: 10},
				},
			},
			{
				Name: "orders-shadow",
				Endpoints: []servicemesh.EndpointSpec{
					{ID: "ord-sh-1", Address: stripHTTP(shadowSrv.URL), Weight: 10},
				},
			},
		},
		Routes: []servicemesh.RouteSpec{
			{
				Name:          "orders-api",
				PathPrefix:    "/v1/orders",
				Targets:       []servicemesh.WeightedClusterTarget{{Cluster: "orders-stable", Weight: 100}},
				MirrorCluster: "orders-shadow",
				MaxRetries:    2,
				Timeout:       2 * time.Second,
			},
		},
	})

	syncResp, err := sc.SyncOnceHTTP(ctx, cpSrv.URL, secret)
	if err != nil {
		return servicemesh.RouteDecision{}, nil, err
	}

	// 3. Exercise real L7 ProxyHandler: ejects ord-flaky on 503, retries idempotent GET onto ord-1, and mirrors to ord-sh-1
	proxySrv := httptest.NewServer(sc.ProxyHandler(servicemesh.ProxyOptions{
		ExecuteShadowRequests: true,
	}))
	defer proxySrv.Close()

	for i := 0; i < 3; i++ {
		resp, err := http.Get(proxySrv.URL + "/v1/orders/42")
		if err != nil {
			return servicemesh.RouteDecision{}, nil, err
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"ord-1"`) {
			return servicemesh.RouteDecision{}, nil, fmt.Errorf("unexpected proxy response %d: %s", resp.StatusCode, string(body))
		}
	}

	select {
	case <-shadowCh:
	case <-time.After(2 * time.Second):
		return servicemesh.RouteDecision{}, nil, fmt.Errorf("timed out waiting for async shadow mirror request")
	}

	// Ensure ord-flaky is ejected so RouteRequest deterministically picks ord-1
	if flakyHits.Load() == 0 {
		sc.RecordOutcome("orders-stable", "ord-flaky", http.StatusServiceUnavailable, 5*time.Millisecond, time.Now().UTC())
	}

	req := httptest.NewRequest(http.MethodGet, "/v1/orders/42", nil)
	dec, err := sc.RouteRequest(req, time.Now().UTC())
	return dec, []servicemesh.DiscoveryResponse{syncResp}, err
}

func main() {
	dec, resps, err := runDemo()
	if err != nil {
		panic(err)
	}
	fmt.Printf("servicemesh-showcase v0.2.0: version=%s ack=%v endpoint=%s mirrored=%v\n",
		resps[0].ActiveVersion, resps[0].ACK, dec.Endpoint.ID, dec.Mirrored)
}
