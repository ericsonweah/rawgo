package servicemesh

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func hostPortFromServer(ts *httptest.Server) string {
	return strings.TrimPrefix(ts.URL, "http://")
}

func TestZeroAllocHotPathLongestPrefixAndBoundedMirrorRing(t *testing.T) {
	sp := NewSidecarProxy("sidecar-zero-alloc")
	defer sp.Close()

	snap := ResourceSnapshot{
		Version: "v1",
		Clusters: []ClusterSpec{
			{
				Name: "api-general",
				Endpoints: []EndpointSpec{
					{ID: "gen-1", Address: "10.0.0.1:8080", Weight: 100},
					{ID: "gen-2", Address: "10.0.0.2:8080", Weight: 100},
					{ID: "gen-3", Address: "10.0.0.3:8080", Weight: 100},
				},
			},
			{
				Name: "refunds-standard",
				Endpoints: []EndpointSpec{
					{ID: "ref-std-1", Address: "10.0.1.1:8080", Weight: 100},
				},
			},
			{
				Name: "refunds-vip",
				Endpoints: []EndpointSpec{
					{ID: "ref-vip-1", Address: "10.0.2.1:8080", Weight: 100},
				},
			},
			{
				Name: "shadow-sink",
				Endpoints: []EndpointSpec{
					{ID: "shd-1", Address: "10.0.9.1:8080", Weight: 100},
				},
			},
		},
		// Intentionally declare shorter prefix "/api/v1" BEFORE "/api/v1/payments/refund"
		Routes: []RouteSpec{
			{
				Name:       "short-prefix-catchall",
				PathPrefix: "/api/v1",
				Targets:    []WeightedClusterTarget{{Cluster: "api-general", Weight: 100}},
			},
			{
				Name:       "refund-standard-route",
				PathPrefix: "/api/v1/payments/refund",
				Targets:    []WeightedClusterTarget{{Cluster: "refunds-standard", Weight: 100}},
			},
			{
				Name:       "refund-vip-route",
				PathPrefix: "/api/v1/payments/refund",
				Headers:    map[string]string{"x-customer-tier": "vip"},
				Targets:    []WeightedClusterTarget{{Cluster: "refunds-vip", Weight: 100}},
			},
			{
				Name:          "mirrored-route",
				PathPrefix:    "/mirror",
				Targets:       []WeightedClusterTarget{{Cluster: "api-general", Weight: 100}},
				MirrorCluster: "shadow-sink",
			},
		},
	}

	if resp := sp.ApplySnapshot(snap); !resp.ACK {
		t.Fatalf("ApplySnapshot failed: %+v", resp)
	}

	now := time.Now().UTC()

	// 1. Verify longest-prefix + header-specificity ordering
	vipReq := httptest.NewRequest(http.MethodGet, "/api/v1/payments/refund/99", nil)
	vipReq.Header.Set("X-Customer-Tier", "vip")
	vipDec, err := sp.RouteRequest(vipReq, now)
	if err != nil || vipDec.ClusterName != "refunds-vip" || vipDec.RouteName != "refund-vip-route" {
		t.Fatalf("expected VIP refund route, got %+v (err=%v)", vipDec, err)
	}

	stdReq := httptest.NewRequest(http.MethodGet, "/api/v1/payments/refund/99", nil)
	stdDec, err := sp.RouteRequest(stdReq, now)
	if err != nil || stdDec.ClusterName != "refunds-standard" || stdDec.RouteName != "refund-standard-route" {
		t.Fatalf("expected standard refund route (not shadowed by /api/v1), got %+v (err=%v)", stdDec, err)
	}

	genReq := httptest.NewRequest(http.MethodGet, "/api/v1/catalog", nil)
	genDec, err := sp.RouteRequest(genReq, now)
	if err != nil || genDec.ClusterName != "api-general" {
		t.Fatalf("expected api-general fallback route, got %+v (err=%v)", genDec, err)
	}

	// 2. Verify 0 allocs/op on SelectEndpoint AND RouteRequest (without shadow mirroring)
	selAllocs := testing.AllocsPerRun(1000, func() {
		ep, sErr := sp.SelectEndpoint("api-general", now)
		if sErr != nil || ep.ID == "" {
			t.Fatal(sErr)
		}
	})
	if selAllocs != 0 {
		t.Fatalf("expected SelectEndpoint to perform 0 allocs/op, got %.2f", selAllocs)
	}

	routeAllocs := testing.AllocsPerRun(1000, func() {
		dec, rErr := sp.RouteRequest(vipReq, now)
		if rErr != nil || dec.ClusterName != "refunds-vip" {
			t.Fatal(rErr)
		}
	})
	if routeAllocs != 0 {
		t.Fatalf("expected RouteRequest (non-mirrored) to perform 0 allocs/op, got %.2f", routeAllocs)
	}

	// 3. Verify bounded circular ring buffer on MirroredEvents
	sp.SetMaxMirrorHistory(8)
	for i := 0; i < 25; i++ {
		mReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/mirror/item-%d", i), nil)
		if _, mErr := sp.RouteRequest(mReq, now); mErr != nil {
			t.Fatalf("mirror RouteRequest %d: %v", i, mErr)
		}
	}
	events := sp.MirroredEvents()
	if len(events) != 8 {
		t.Fatalf("expected ring buffer to cap MirroredEvents at 8, got %d", len(events))
	}
	if events[0].Path != "/mirror/item-17" || events[7].Path != "/mirror/item-24" {
		t.Fatalf("expected chronological ring tail [17..24], got first=%q last=%q", events[0].Path, events[7].Path)
	}
}

func TestL7ProxyOutlierEjectionIdempotentRetryAndPOSTSafety(t *testing.T) {
	var badHits atomic.Int32
	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		badHits.Add(1)
		http.Error(w, "upstream degraded", http.StatusServiceUnavailable)
	}))
	defer badSrv.Close()

	var goodHits atomic.Int32
	goodSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		goodHits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("healthy-ok"))
	}))
	defer goodSrv.Close()

	// Flaky payment server: fails 1st attempt per key/sequence with 503, succeeds on 2nd
	var flakyAttempts atomic.Int32
	var lastFlakyBody atomic.Value
	flakySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		lastFlakyBody.Store(string(b))
		n := flakyAttempts.Add(1)
		if n%2 == 1 {
			http.Error(w, "transient 503", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("charged-ok"))
	}))
	defer flakySrv.Close()

	sp := NewSidecarProxy("sidecar-l7-retry")
	defer sp.Close()

	snap := ResourceSnapshot{
		Version: "v1",
		Clusters: []ClusterSpec{
			{
				Name: "orders-cluster",
				// Give bad-ep much higher weight so Attempt 1 deterministically prefers bad-ep until ejected!
				Endpoints: []EndpointSpec{
					{ID: "bad-ep", Address: hostPortFromServer(badSrv), Weight: 1000},
					{ID: "good-ep", Address: hostPortFromServer(goodSrv), Weight: 1},
				},
				OutlierPolicy: OutlierPolicy{
					Consecutive5xx:   1,
					BaseEjectionTime: 30 * time.Second,
					MaxEjectionTime:  60 * time.Second,
				},
			},
			{
				Name: "payments-flaky",
				Endpoints: []EndpointSpec{
					{ID: "flaky-ep-1", Address: hostPortFromServer(flakySrv), Weight: 100},
				},
				OutlierPolicy: OutlierPolicy{
					Consecutive5xx:   10, // keep active to test retry discipline directly
					BaseEjectionTime: 30 * time.Second,
				},
			},
		},
		Routes: []RouteSpec{
			{
				Name:       "orders-get",
				PathPrefix: "/api/orders",
				Targets:    []WeightedClusterTarget{{Cluster: "orders-cluster", Weight: 100}},
				MaxRetries: 2,
				Timeout:    2 * time.Second,
			},
			{
				Name:       "payments-charge",
				PathPrefix: "/api/charge",
				Targets:    []WeightedClusterTarget{{Cluster: "payments-flaky", Weight: 100}},
				MaxRetries: 2,
				Timeout:    2 * time.Second,
			},
		},
	}
	if resp := sp.ApplySnapshot(snap); !resp.ACK {
		t.Fatalf("ApplySnapshot: %+v", resp)
	}

	proxySrv := httptest.NewServer(sp.ProxyHandler(ProxyOptions{}))
	defer proxySrv.Close()

	// 1. Idempotent GET hits bad-ep (503) -> outlier detection ejects bad-ep -> retry shifts to good-ep -> 200 OK!
	getResp, err := http.Get(proxySrv.URL + "/api/orders/101")
	if err != nil {
		t.Fatalf("GET /api/orders/101: %v", err)
	}
	body, _ := io.ReadAll(getResp.Body)
	_ = getResp.Body.Close()

	if getResp.StatusCode != http.StatusOK || string(body) != "healthy-ok" {
		t.Fatalf("expected 200 healthy-ok after outlier ejection + retry, got status=%d body=%q", getResp.StatusCode, string(body))
	}
	if getResp.Header.Get("X-RawGo-Mesh-Cluster") != "orders-cluster" || getResp.Header.Get("X-RawGo-Mesh-Endpoint") != "good-ep" {
		t.Fatalf("missing or unexpected mesh headers: cluster=%q ep=%q",
			getResp.Header.Get("X-RawGo-Mesh-Cluster"), getResp.Header.Get("X-RawGo-Mesh-Endpoint"))
	}
	if badHits.Load() != 1 || goodHits.Load() != 1 {
		t.Fatalf("expected badHits=1 and goodHits=1, got bad=%d good=%d", badHits.Load(), goodHits.Load())
	}

	// 2. Non-idempotent POST without Idempotency-Key MUST NOT retry on 503!
	flakyAttempts.Store(0)
	postNoKeyResp, err := http.Post(proxySrv.URL+"/api/charge", "application/json", strings.NewReader(`{"amount":500}`))
	if err != nil {
		t.Fatalf("POST without Idempotency-Key: %v", err)
	}
	_ = postNoKeyResp.Body.Close()
	if postNoKeyResp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected non-idempotent POST without key to return 503 without retrying, got %d", postNoKeyResp.StatusCode)
	}
	if flakyAttempts.Load() != 1 {
		t.Fatalf("non-idempotent POST without Idempotency-Key was retried! attempts=%d", flakyAttempts.Load())
	}

	// 3. POST WITH Idempotency-Key MUST safely replay body on retry and succeed with 200 OK!
	flakyAttempts.Store(0)
	idemReq, _ := http.NewRequest(http.MethodPost, proxySrv.URL+"/api/charge", strings.NewReader(`{"amount":9900}`))
	idemReq.Header.Set("Content-Type", "application/json")
	idemReq.Header.Set("Idempotency-Key", "idem-charge-777")
	idemResp, err := http.DefaultClient.Do(idemReq)
	if err != nil {
		t.Fatalf("POST with Idempotency-Key: %v", err)
	}
	idemBody, _ := io.ReadAll(idemResp.Body)
	_ = idemResp.Body.Close()
	if idemResp.StatusCode != http.StatusOK || string(idemBody) != "charged-ok" {
		t.Fatalf("expected idempotent POST to succeed on retry with 200 charged-ok, got status=%d body=%q", idemResp.StatusCode, string(idemBody))
	}
	if flakyAttempts.Load() != 2 {
		t.Fatalf("expected 2 upstream attempts for POST with Idempotency-Key, got %d", flakyAttempts.Load())
	}
	if gotPayload, _ := lastFlakyBody.Load().(string); gotPayload != `{"amount":9900}` {
		t.Fatalf("expected replayed POST body %q on retry, got %q", `{"amount":9900}`, gotPayload)
	}

	st := sp.Stats()
	if st.RequestsTotal != 3 || st.RetriesTotal < 2 || st.OutlierEjectionsTotal < 1 || st.UpstreamErrorsTotal < 3 {
		t.Fatalf("unexpected SidecarStats: %+v", st)
	}
}

func TestClusterMaxInFlightOverloadAndBoundedLiveShadowMirroring(t *testing.T) {
	enteredGate := make(chan struct{}, 8)
	releaseGate := make(chan struct{})

	primarySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			enteredGate <- struct{}{}
			<-releaseGate
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("primary-ok"))
	}))
	defer primarySrv.Close()

	var canaryHits atomic.Int32
	var canaryPayload atomic.Value
	var canaryShadowHeader atomic.Value
	canaryGate := make(chan struct{})
	close(canaryGate) // initially open

	canaryMu := sync.RWMutex{}
	canarySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		canaryMu.RLock()
		gate := canaryGate
		canaryMu.RUnlock()
		<-gate

		b, _ := io.ReadAll(r.Body)
		canaryPayload.Store(string(b))
		canaryShadowHeader.Store(r.Header.Get("X-RawGo-Mesh-Shadow"))
		canaryHits.Add(1)
		w.WriteHeader(http.StatusAccepted)
	}))
	defer canarySrv.Close()

	sp := NewSidecarProxy("sidecar-bulkhead-shadow")
	snap := ResourceSnapshot{
		Version: "v1",
		Clusters: []ClusterSpec{
			{
				Name:        "primary-svc",
				MaxInFlight: 2,
				Endpoints: []EndpointSpec{
					{ID: "prim-1", Address: hostPortFromServer(primarySrv), Weight: 100},
				},
			},
			{
				Name: "canary-svc",
				Endpoints: []EndpointSpec{
					{ID: "can-1", Address: hostPortFromServer(canarySrv), Weight: 100},
				},
			},
		},
		Routes: []RouteSpec{
			{
				Name:          "app-route",
				PathPrefix:    "/",
				Targets:       []WeightedClusterTarget{{Cluster: "primary-svc", Weight: 100}},
				MirrorCluster: "canary-svc",
			},
		},
	}
	if resp := sp.ApplySnapshot(snap); !resp.ACK {
		t.Fatalf("ApplySnapshot: %+v", resp)
	}

	proxySrv := httptest.NewServer(sp.ProxyHandler(ProxyOptions{
		ExecuteShadowRequests: true,
		MaxShadowConcurrency:  1,
		MaxShadowBodyBytes:    1024,
	}))
	defer proxySrv.Close()

	// 1. Test ClusterSpec.MaxInFlight = 2 bulkhead overload protection
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := http.Get(proxySrv.URL + "/slow")
			if err == nil {
				_ = resp.Body.Close()
			}
		}()
	}
	// Wait until both requests are actively in flight inside primarySrv
	<-enteredGate
	<-enteredGate

	// 3rd and 4th concurrent requests MUST be rejected immediately with 503 Service Unavailable
	for i := 0; i < 2; i++ {
		rejResp, err := http.Get(proxySrv.URL + "/fast")
		if err != nil {
			t.Fatalf("overload request %d: %v", i, err)
		}
		rejBody, _ := io.ReadAll(rejResp.Body)
		_ = rejResp.Body.Close()
		if rejResp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(rejBody), ErrClusterOverloaded.Error()) {
			t.Fatalf("expected 503 ErrClusterOverloaded, got status=%d body=%q", rejResp.StatusCode, string(rejBody))
		}
	}
	close(releaseGate)
	wg.Wait()

	if sp.Stats().OverloadRejectsTotal != 2 {
		t.Fatalf("expected OverloadRejectsTotal=2, got %d", sp.Stats().OverloadRejectsTotal)
	}

	// 2. Test live bounded async shadow mirroring (and semaphore overflow drop without blocking primary!)
	canaryHits.Store(0)
	postResp, err := http.Post(proxySrv.URL+"/checkout", "application/json", strings.NewReader(`{"cart":"abc"}`))
	if err != nil {
		t.Fatalf("POST /checkout: %v", err)
	}
	_ = postResp.Body.Close()
	if postResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from primary, got %d", postResp.StatusCode)
	}

	// Now block canarySrv so the single MaxShadowConcurrency=1 worker slot is occupied, and send 4 more requests
	blockCanary := make(chan struct{})
	canaryMu.Lock()
	canaryGate = blockCanary
	canaryMu.Unlock()

	for i := 0; i < 4; i++ {
		r, rErr := http.Get(proxySrv.URL + "/ping")
		if rErr != nil {
			t.Fatalf("GET /ping %d: %v", i, rErr)
		}
		_ = r.Body.Close()
	}
	close(blockCanary)

	// Drain all accepted shadow requests deterministically via sp.Close()
	if err := sp.Close(); err != nil {
		t.Fatalf("sp.Close: %v", err)
	}

	if canaryHits.Load() < 1 {
		t.Fatalf("expected canary server to receive live shadow traffic, got 0 hits")
	}
	if gotShadowHdr, _ := canaryShadowHeader.Load().(string); gotShadowHdr != "true" {
		t.Fatalf("expected X-RawGo-Mesh-Shadow=true on canary server, got %q", gotShadowHdr)
	}
	st := sp.Stats()
	if st.ShadowDispatchedTotal < 2 || st.ShadowDroppedTotal < 1 {
		t.Fatalf("expected bounded shadow worker to dispatch >=2 and drop >=1 under saturation, got %+v", st)
	}
	_ = canaryPayload
}

func TestNetworkedControlPlaneHTTPWatchAndSyncOnceHTTPACKNACK(t *testing.T) {
	ctx := context.Background()
	secret := []byte("mesh-xds-hmac-shared-secret-2026")

	v1Backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("served-by-v1-lkg"))
	}))
	defer v1Backend.Close()

	v3Backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("served-by-v3"))
	}))
	defer v3Backend.Close()

	cp := NewControlPlane()
	cpSrv := httptest.NewServer(cp.HTTPHandler(secret))
	defer cpSrv.Close()

	// 1. Unauthenticated request must fail with 401 Unauthorized
	unauthResp, err := http.Get(cpSrv.URL + "/xds/v1/snapshot")
	if err != nil {
		t.Fatalf("GET unauthenticated snapshot: %v", err)
	}
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized without X-Mesh-Signature, got %d", unauthResp.StatusCode)
	}

	// Helper to publish a snapshot over HTTP with valid HMAC signature
	publishViaHTTP := func(snap ResourceSnapshot) {
		t.Helper()
		raw, _ := json.Marshal(snap)
		req, _ := http.NewRequest(http.MethodPost, cpSrv.URL+"/xds/v1/publish", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Mesh-Signature", ComputeMeshSignature(secret, http.MethodPost, "/xds/v1/publish", raw))
		resp, doErr := http.DefaultClient.Do(req)
		if doErr != nil {
			t.Fatalf("POST /xds/v1/publish: %v", doErr)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 from /xds/v1/publish, got %d", resp.StatusCode)
		}
	}

	// 2. Publish valid v1 snapshot and sync remote sidecar -> ACK
	snapV1 := ResourceSnapshot{
		Version: "v1",
		Clusters: []ClusterSpec{
			{
				Name: "backend-v1",
				Endpoints: []EndpointSpec{
					{ID: "b1", Address: hostPortFromServer(v1Backend), Weight: 100},
				},
			},
		},
		Routes: []RouteSpec{
			{
				Name:       "main-route",
				PathPrefix: "/svc",
				Targets:    []WeightedClusterTarget{{Cluster: "backend-v1", Weight: 100}},
			},
		},
	}
	publishViaHTTP(snapV1)

	sidecar := NewSidecarProxy("remote-edge-sidecar-1")
	defer sidecar.Close()
	sidecarSrv := httptest.NewServer(sidecar)
	defer sidecarSrv.Close()

	ackResp, err := sidecar.SyncOnceHTTP(ctx, cpSrv.URL, secret)
	if err != nil {
		t.Fatalf("SyncOnceHTTP v1: %v", err)
	}
	if !ackResp.ACK || ackResp.ActiveVersion != "v1" || sidecar.ActiveVersion() != "v1" {
		t.Fatalf("expected ACK for v1, got %+v", ackResp)
	}

	// Second SyncOnceHTTP when unchanged hits 304 Not Modified cleanly
	cachedResp, err := sidecar.SyncOnceHTTP(ctx, cpSrv.URL, secret)
	if err != nil || !cachedResp.ACK || cachedResp.ActiveVersion != "v1" {
		t.Fatalf("expected 304 cached ACK for v1, got resp=%+v err=%v", cachedResp, err)
	}

	// 3. Publish INVALID v2-broken snapshot -> remote sidecar NACKs and preserves v1 last-known-good routing!
	snapV2Broken := ResourceSnapshot{
		Version:  "v2-broken",
		Clusters: snapV1.Clusters,
		Routes: []RouteSpec{
			{
				Name:       "broken-route",
				PathPrefix: "/svc",
				Targets:    []WeightedClusterTarget{{Cluster: "missing-cluster", Weight: 100}},
			},
		},
	}
	publishViaHTTP(snapV2Broken)

	nackResp, err := sidecar.SyncOnceHTTP(ctx, cpSrv.URL, secret)
	if err != nil {
		t.Fatalf("SyncOnceHTTP v2-broken: %v", err)
	}
	if nackResp.ACK || nackResp.ActiveVersion != "v1" || sidecar.ActiveVersion() != "v1" {
		t.Fatalf("expected NACK preserving active_version=v1, got %+v", nackResp)
	}

	// Verify live HTTP traffic through sidecar STILL routes via v1 last-known-good configuration!
	liveResp, err := http.Get(sidecarSrv.URL + "/svc/hello")
	if err != nil {
		t.Fatalf("GET /svc/hello after NACK: %v", err)
	}
	liveBody, _ := io.ReadAll(liveResp.Body)
	_ = liveResp.Body.Close()
	if liveResp.StatusCode != http.StatusOK || string(liveBody) != "served-by-v1-lkg" {
		t.Fatalf("expected last-known-good v1 routing after NACK, got status=%d body=%q", liveResp.StatusCode, string(liveBody))
	}

	// Verify ControlPlane /xds/v1/history and /xds/v1/stats recorded both the remote ACK and remote NACK
	statsReq, _ := http.NewRequest(http.MethodGet, cpSrv.URL+"/xds/v1/stats", nil)
	statsReq.Header.Set("X-Mesh-Signature", ComputeMeshSignature(secret, http.MethodGet, "/xds/v1/stats", nil))
	statsHTTPResp, err := http.DefaultClient.Do(statsReq)
	if err != nil {
		t.Fatalf("GET /xds/v1/stats: %v", err)
	}
	var cpStats ControlPlaneStats
	_ = json.NewDecoder(statsHTTPResp.Body).Decode(&cpStats)
	_ = statsHTTPResp.Body.Close()
	if cpStats.ACKCount != 1 || cpStats.NACKCount != 1 || cpStats.TotalResponses != 2 {
		t.Fatalf("expected ControlPlaneStats ACKCount=1 NACKCount=1, got %+v", cpStats)
	}

	// 4. Test /xds/v1/watch long-poll waking immediately when v3 is published
	watchCtx, watchCancel := context.WithTimeout(ctx, 3*time.Second)
	defer watchCancel()
	watchDone := make(chan ResourceSnapshot, 1)
	go func() {
		wPath := "/xds/v1/watch"
		wReq, _ := http.NewRequestWithContext(watchCtx, http.MethodGet, cpSrv.URL+wPath+"?since_version=v2-broken", nil)
		wReq.Header.Set("X-Mesh-Signature", ComputeMeshSignature(secret, http.MethodGet, wPath, nil))
		wResp, wErr := http.DefaultClient.Do(wReq)
		if wErr != nil {
			return
		}
		defer wResp.Body.Close()
		var pushed ResourceSnapshot
		if json.NewDecoder(wResp.Body).Decode(&pushed) == nil {
			watchDone <- pushed
		}
	}()

	time.Sleep(30 * time.Millisecond)
	snapV3 := ResourceSnapshot{
		Version: "v3",
		Clusters: []ClusterSpec{
			{
				Name: "backend-v3",
				Endpoints: []EndpointSpec{
					{ID: "b3", Address: hostPortFromServer(v3Backend), Weight: 100},
				},
			},
		},
		Routes: []RouteSpec{
			{
				Name:       "main-route",
				PathPrefix: "/svc",
				Targets:    []WeightedClusterTarget{{Cluster: "backend-v3", Weight: 100}},
			},
		},
	}
	publishViaHTTP(snapV3)

	select {
	case pushed := <-watchDone:
		if pushed.Version != "v3" {
			t.Fatalf("expected watch push version v3, got %+v", pushed)
		}
	case <-watchCtx.Done():
		t.Fatalf("timed out waiting for /xds/v1/watch notification")
	}

	// 5. Also verify SSE stream mode (Accept: text/event-stream) on /xds/v1/watch
	sseCtx, sseCancel := context.WithTimeout(ctx, 2*time.Second)
	defer sseCancel()
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, cpSrv.URL+"/xds/v1/watch?since_version=v2-broken", nil)
	sseReq.Header.Set("Accept", "text/event-stream")
	sseReq.Header.Set("X-Mesh-Signature", ComputeMeshSignature(secret, http.MethodGet, "/xds/v1/watch", nil))
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatalf("GET /xds/v1/watch SSE: %v", err)
	}
	sseBuf := make([]byte, 2048)
	nRead, _ := sseResp.Body.Read(sseBuf)
	sseCancel()
	_ = sseResp.Body.Close()
	if !strings.Contains(string(sseBuf[:nRead]), "event: snapshot") || !strings.Contains(string(sseBuf[:nRead]), `"version":"v3"`) {
		t.Fatalf("unexpected SSE watch payload: %q", string(sseBuf[:nRead]))
	}
}

func TestStartActiveHealthProberEjectionAndRecovery(t *testing.T) {
	var ep1Healthy atomic.Bool
	ep1Healthy.Store(false) // initially unhealthy!

	ep1Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			if ep1Healthy.Load() {
				w.WriteHeader(http.StatusOK)
			} else {
				w.WriteHeader(http.StatusServiceUnavailable)
			}
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer ep1Srv.Close()

	ep2Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer ep2Srv.Close()

	// Also test TCP dial probe mode on a real loopback listener
	tcpLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen tcp: %v", err)
	}
	defer tcpLn.Close()
	go func() {
		for {
			conn, aErr := tcpLn.Accept()
			if aErr != nil {
				return
			}
			_ = conn.Close()
		}
	}()

	sp := NewSidecarProxy("sidecar-active-prober")
	defer sp.Close()

	snap := ResourceSnapshot{
		Version: "v1",
		Clusters: []ClusterSpec{
			{
				Name: "http-cluster",
				Endpoints: []EndpointSpec{
					{ID: "ep-1", Address: hostPortFromServer(ep1Srv), Weight: 1000}, // higher weight when healthy
					{ID: "ep-2", Address: hostPortFromServer(ep2Srv), Weight: 1},
				},
				OutlierPolicy: OutlierPolicy{
					BaseEjectionTime: 5 * time.Minute, // long passive window; only active prober can recover quickly!
				},
			},
			{
				Name: "tcp-cluster",
				Endpoints: []EndpointSpec{
					{ID: "tcp-1", Address: tcpLn.Addr().String(), Weight: 100, Labels: map[string]string{"probe": "tcp"}},
				},
			},
		},
		Routes: []RouteSpec{
			{
				Name:       "default",
				PathPrefix: "/",
				Targets:    []WeightedClusterTarget{{Cluster: "http-cluster", Weight: 100}},
			},
		},
	}
	if resp := sp.ApplySnapshot(snap); !resp.ACK {
		t.Fatalf("ApplySnapshot: %+v", resp)
	}

	probeCtx, probeCancel := context.WithCancel(context.Background())
	defer probeCancel()
	sp.StartActiveHealthProber(probeCtx, 25*time.Millisecond, 500*time.Millisecond)

	// Wait for initial probe sweep to eject ep-1 (503 on /healthz) while keeping ep-2 and tcp-1 healthy
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if sp.Stats().OutlierEjectionsTotal >= 1 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if sp.Stats().OutlierEjectionsTotal < 1 {
		t.Fatalf("expected active prober to eject unhealthy ep-1")
	}

	for i := 0; i < 10; i++ {
		ep, selErr := sp.SelectEndpoint("http-cluster", time.Now())
		if selErr != nil || ep.ID != "ep-2" {
			t.Fatalf("expected only healthy ep-2 while ep-1 is failing /healthz, got %+v (err=%v)", ep, selErr)
		}
	}
	if tcpEP, tcpErr := sp.SelectEndpoint("tcp-cluster", time.Now()); tcpErr != nil || tcpEP.ID != "tcp-1" {
		t.Fatalf("expected tcp-1 to pass TCP dial probe, got %+v (err=%v)", tcpEP, tcpErr)
	}

	// Flip ep-1 /healthz to 200 OK -> active prober must recover ep-1 well before the 5-minute BaseEjectionTime!
	ep1Healthy.Store(true)
	recovered := false
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		ep, selErr := sp.SelectEndpoint("http-cluster", time.Now())
		if selErr == nil && ep.ID == "ep-1" {
			recovered = true
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !recovered {
		t.Fatalf("expected active health prober to recover ep-1 once /healthz returned 200 OK")
	}
}

func BenchmarkSelectEndpointLockFree(b *testing.B) {
	sp := NewSidecarProxy("bench-sidecar")
	defer sp.Close()

	eps := make([]EndpointSpec, 16)
	for i := range eps {
		eps[i] = EndpointSpec{
			ID:      fmt.Sprintf("ep-%02d", i),
			Address: fmt.Sprintf("10.0.0.%d:8080", i+1),
			Weight:  100,
		}
	}
	sp.ApplySnapshot(ResourceSnapshot{
		Version:  "v1",
		Clusters: []ClusterSpec{{Name: "payments", Endpoints: eps}},
		Routes: []RouteSpec{
			{
				Name:       "pay-route",
				PathPrefix: "/api/v1/payments",
				Headers:    map[string]string{"x-env": "prod"},
				Targets:    []WeightedClusterTarget{{Cluster: "payments", Weight: 100}},
			},
		},
	})
	now := time.Now()

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			_, _ = sp.SelectEndpoint("payments", now)
		}
	})
}

func BenchmarkRouteRequestLockFree(b *testing.B) {
	sp := NewSidecarProxy("bench-sidecar-route")
	defer sp.Close()

	eps := make([]EndpointSpec, 16)
	for i := range eps {
		eps[i] = EndpointSpec{
			ID:      fmt.Sprintf("ep-%02d", i),
			Address: fmt.Sprintf("10.0.0.%d:8080", i+1),
			Weight:  100,
		}
	}
	sp.ApplySnapshot(ResourceSnapshot{
		Version:  "v1",
		Clusters: []ClusterSpec{{Name: "payments", Endpoints: eps}},
		Routes: []RouteSpec{
			{
				Name:       "catchall",
				PathPrefix: "/api",
				Targets:    []WeightedClusterTarget{{Cluster: "payments", Weight: 100}},
			},
			{
				Name:       "pay-route",
				PathPrefix: "/api/v1/payments",
				Headers:    map[string]string{"x-env": "prod"},
				Targets:    []WeightedClusterTarget{{Cluster: "payments", Weight: 100}},
			},
		},
	})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/payments/charge", nil)
	req.Header.Set("X-Env", "prod")
	now := time.Now()

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			_, _ = sp.RouteRequest(req, now)
		}
	})
}
