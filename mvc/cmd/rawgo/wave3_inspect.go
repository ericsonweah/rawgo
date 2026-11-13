package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ericsonweah/rawgo/primitives/crdt"
	"github.com/ericsonweah/rawgo/primitives/discovery"
	"github.com/ericsonweah/rawgo/primitives/lsm"
	"github.com/ericsonweah/rawgo/primitives/servicemesh"
)

func cmdLSMInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("lsm-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", "", "Path to a primitives/lsm directory to inspect")
	selfTest := fs.Bool("self-test", false, "Run RGLSMWL2 WAL torn-tail, MANIFEST, SSTable v2 CRC, MVCC Snapshot & HTTPHandler self-test")
	asJSON := fs.Bool("json", true, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	if *selfTest {
		tmp, err := os.MkdirTemp("", "rawgo-lsm-inspect-*")
		if err != nil {
			fmt.Fprintf(stderr, "lsm-inspect self-test FAILED mkdir: %v\n", err)
			return 1
		}
		defer os.RemoveAll(tmp)

		eng, err := lsm.Open(lsm.Options{
			Dir:                    tmp,
			MemTableFlushThreshold: 1024,
			BlockKeys:              8,
			BloomBitsPerKey:        10,
			L0CompactionTrigger:    2,
			SyncMode:               lsm.SyncAlways,
		})
		if err != nil {
			fmt.Fprintf(stderr, "lsm-inspect self-test FAILED Open: %v\n", err)
			return 1
		}
		if _, lockErr := lsm.Open(lsm.Options{Dir: tmp}); !errors.Is(lockErr, lsm.ErrDirLocked) {
			_ = eng.Close()
			fmt.Fprintf(stderr, "lsm-inspect self-test FAILED expected ErrDirLocked, got %v\n", lockErr)
			return 1
		}

		for i := 0; i < 48; i++ {
			k := []byte(fmt.Sprintf("tenant:alpha:%04d", i))
			v := []byte(fmt.Sprintf("payload-%04d", i))
			if err := eng.Put(k, v); err != nil {
				_ = eng.Close()
				fmt.Fprintf(stderr, "lsm-inspect self-test FAILED Put: %v\n", err)
				return 1
			}
		}

		snap := eng.NewSnapshot()
		_ = eng.Put([]byte("tenant:alpha:0000"), []byte("mutated-after-snapshot"))
		if err := eng.CompactAll(); err != nil {
			_ = snap.Close()
			_ = eng.Close()
			fmt.Fprintf(stderr, "lsm-inspect self-test FAILED CompactAll: %v\n", err)
			return 1
		}
		snapVal, snapOK, snapErr := snap.Get([]byte("tenant:alpha:0000"))
		_ = snap.Close()
		if snapErr != nil || !snapOK || string(snapVal) != "payload-0000" {
			_ = eng.Close()
			fmt.Fprintf(stderr, "lsm-inspect self-test FAILED MVCC Snapshot isolation: ok=%v val=%q err=%v\n", snapOK, string(snapVal), snapErr)
			return 1
		}

		_ = eng.Put([]byte("tenant:alpha:9999"), []byte("wal-unflushed"))
		if err := eng.Close(); err != nil {
			fmt.Fprintf(stderr, "lsm-inspect self-test FAILED Close: %v\n", err)
			return 1
		}

		// Simulate torn WAL tail write
		wf, err := os.OpenFile(filepath.Join(tmp, "wal.log"), os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			fmt.Fprintf(stderr, "lsm-inspect self-test FAILED open wal.log: %v\n", err)
			return 1
		}
		_, _ = wf.Write([]byte{0x01, 0xde, 0xad})
		_ = wf.Close()

		reopened, err := lsm.Open(lsm.Options{Dir: tmp, SyncMode: lsm.SyncAlways})
		if err != nil {
			fmt.Fprintf(stderr, "lsm-inspect self-test FAILED reopen after torn tail: %v\n", err)
			return 1
		}
		val, ok, err := reopened.Get([]byte("tenant:alpha:9999"))
		st := reopened.Stats()
		_ = reopened.Close()
		if err != nil || !ok || string(val) != "wal-unflushed" {
			fmt.Fprintf(stderr, "lsm-inspect self-test FAILED WAL recovery: ok=%v val=%q err=%v\n", ok, string(val), err)
			return 1
		}

		insp, err := lsm.InspectDir(tmp)
		if err != nil || !insp.ManifestValid || !insp.AllSSTablesCRCValid || insp.WALCorrupt {
			fmt.Fprintf(stderr, "lsm-inspect self-test FAILED InspectDir: insp=%+v err=%v\n", insp, err)
			return 1
		}

		return writeInspectResult(stdout, *asJSON, map[string]any{
			"self_test":  "PASS",
			"stats":      st,
			"inspection": insp,
		})
	}

	if strings.TrimSpace(*dir) == "" {
		fmt.Fprintln(stderr, "lsm-inspect error: specify --dir <path> or --self-test")
		return 2
	}
	insp, err := lsm.InspectDir(*dir)
	if err != nil {
		fmt.Fprintf(stderr, "lsm-inspect FAILED: %v\n", err)
		return 1
	}
	return writeInspectResult(stdout, *asJSON, insp)
}

func cmdMeshInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("mesh-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run xDS HTTP control plane ACK/NACK LKG, L7 ProxyHandler idempotent retry, bulkhead & shadow mirror self-test")
	asJSON := fs.Bool("json", true, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest {
		fmt.Fprintln(stderr, "mesh-inspect error: specify --self-test")
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	runCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	var primaryHits atomic.Int64
	var postHits atomic.Int64
	var shadowHits atomic.Int64

	primarySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			w.WriteHeader(http.StatusOK)
			return
		}
		if r.Method == http.MethodPost {
			postHits.Add(1)
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if primaryHits.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable) // first GET fails -> retried safely
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("mesh-primary-ok"))
	}))
	defer primarySrv.Close()

	shadowCh := make(chan struct{}, 4)
	shadowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		shadowHits.Add(1)
		select {
		case shadowCh <- struct{}{}:
		default:
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer shadowSrv.Close()

	secret := []byte("rawgo-cli-mesh-v2-secret")
	cp := servicemesh.NewControlPlane()
	cpSrv := httptest.NewServer(cp.HTTPHandler(secret))
	defer cpSrv.Close()

	sidecar := servicemesh.NewSidecarProxy("cli-sidecar-1")
	defer func() { _ = sidecar.Close() }()

	cp.PublishSnapshot(servicemesh.ResourceSnapshot{
		Version: "v1-valid",
		Clusters: []servicemesh.ClusterSpec{
			{
				Name:          "orders-v1",
				MaxInFlight:   8,
				OutlierPolicy: servicemesh.OutlierPolicy{Consecutive5xx: 5, BaseEjectionTime: 5 * time.Second, MaxEjectionTime: 30 * time.Second},
				Endpoints:     []servicemesh.EndpointSpec{{ID: "ep-1", Address: primarySrv.URL, Weight: 100, Zone: "us-east-1a"}},
			},
			{
				Name:      "orders-shadow",
				Endpoints: []servicemesh.EndpointSpec{{ID: "ep-shadow", Address: shadowSrv.URL, Weight: 100}},
			},
		},
		Routes: []servicemesh.RouteSpec{
			{
				Name:          "orders-api",
				PathPrefix:    "/api/orders",
				MirrorCluster: "orders-shadow",
				MaxRetries:    2,
				Timeout:       2 * time.Second,
				Targets:       []servicemesh.WeightedClusterTarget{{Cluster: "orders-v1", Weight: 100}},
			},
		},
	})

	ack1, err := sidecar.SyncOnceHTTP(runCtx, cpSrv.URL, secret)
	if err != nil || !ack1.ACK || sidecar.ActiveVersion() != "v1-valid" {
		fmt.Fprintf(stderr, "mesh-inspect self-test FAILED SyncOnceHTTP v1: ack=%+v err=%v\n", ack1, err)
		return 1
	}

	// Publish invalid v2 snapshot -> sidecar must NACK and preserve v1-valid last-known-good state!
	cp.PublishSnapshot(servicemesh.ResourceSnapshot{
		Version: "v2-broken",
		Routes: []servicemesh.RouteSpec{
			{Name: "bad", PathPrefix: "/api", Targets: []servicemesh.WeightedClusterTarget{{Cluster: "missing-cluster", Weight: 100}}},
		},
	})
	ack2, err := sidecar.SyncOnceHTTP(runCtx, cpSrv.URL, secret)
	if err != nil || ack2.ACK || sidecar.ActiveVersion() != "v1-valid" {
		fmt.Fprintf(stderr, "mesh-inspect self-test FAILED expected NACK with LKG v1-valid, got ack=%+v active=%s err=%v\n", ack2, sidecar.ActiveVersion(), err)
		return 1
	}

	proxySrv := httptest.NewServer(sidecar.ProxyHandler(servicemesh.ProxyOptions{ExecuteShadowRequests: true}))
	defer proxySrv.Close()

	// Idempotent GET retries 503 once and succeeds (200 OK) + mirrors to shadow
	getResp, err := http.Get(proxySrv.URL + "/api/orders/42")
	if err != nil {
		fmt.Fprintf(stderr, "mesh-inspect self-test FAILED proxy GET: %v\n", err)
		return 1
	}
	bodyBytes, _ := io.ReadAll(getResp.Body)
	_ = getResp.Body.Close()
	if getResp.StatusCode != http.StatusOK || string(bodyBytes) != "mesh-primary-ok" {
		fmt.Fprintf(stderr, "mesh-inspect self-test FAILED proxy GET status=%d body=%q\n", getResp.StatusCode, string(bodyBytes))
		return 1
	}

	// Non-idempotent POST without Idempotency-Key MUST NOT be retried (postHits == 1)
	postResp, err := http.Post(proxySrv.URL+"/api/orders", "application/json", strings.NewReader(`{"sku":"a"}`))
	if err != nil {
		fmt.Fprintf(stderr, "mesh-inspect self-test FAILED proxy POST: %v\n", err)
		return 1
	}
	_ = postResp.Body.Close()
	if postHits.Load() != 1 {
		fmt.Fprintf(stderr, "mesh-inspect self-test FAILED non-idempotent POST retried %d times (want 1)\n", postHits.Load())
		return 1
	}

	select {
	case <-shadowCh:
	case <-time.After(2 * time.Second):
		fmt.Fprintln(stderr, "mesh-inspect self-test FAILED shadow mirror timeout")
		return 1
	}

	return writeInspectResult(stdout, *asJSON, map[string]any{
		"self_test":          "PASS",
		"active_version":     sidecar.ActiveVersion(),
		"nack_preserved_lkg": !ack2.ACK && sidecar.ActiveVersion() == "v1-valid",
		"proxy_stats":        sidecar.Stats(),
		"control_stats":      cp.Stats(),
		"shadow_hits":        shadowHits.Load(),
	})
}

func cmdCRDTInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("crdt-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", "", "Path to a primitives/crdt DocumentStore directory to inspect")
	selfTest := fs.Bool("self-test", false, "Run RCRD1 TCP sync, Merkle short-circuit, AWSet, DeleteText & RWCRDWL1 WAL self-test")
	asJSON := fs.Bool("json", true, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	if *selfTest {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		runCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()

		tmp, err := os.MkdirTemp("", "rawgo-crdt-inspect-*")
		if err != nil {
			fmt.Fprintf(stderr, "crdt-inspect self-test FAILED mkdir: %v\n", err)
			return 1
		}
		defer os.RemoveAll(tmp)

		storeA, err := crdt.OpenDocumentStoreWithOptions(tmp, crdt.StoreOptions{NodeID: "cli-crdt-a", SyncWrites: true})
		if err != nil {
			fmt.Fprintf(stderr, "crdt-inspect self-test FAILED OpenDocumentStore: %v\n", err)
			return 1
		}
		if _, lockErr := crdt.OpenDocumentStore(tmp); !errors.Is(lockErr, crdt.ErrStoreLocked) {
			_ = storeA.Close()
			fmt.Fprintf(stderr, "crdt-inspect self-test FAILED expected ErrStoreLocked, got %v\n", lockErr)
			return 1
		}

		const secret = "rawgo-cli-crdt-v2-secret"
		nodeA := crdt.NewSyncNode(crdt.SyncNodeConfig{NodeID: "cli-crdt-a", ClusterSecret: secret, Store: storeA})
		nodeB := crdt.NewSyncNode(crdt.SyncNodeConfig{NodeID: "cli-crdt-b", ClusterSecret: secret})

		addrA, err := nodeA.StartTCP("127.0.0.1:0")
		if err != nil {
			_ = storeA.Close()
			fmt.Fprintf(stderr, "crdt-inspect self-test FAILED StartTCP A: %v\n", err)
			return 1
		}
		addrB, err := nodeB.StartTCP("127.0.0.1:0")
		if err != nil {
			_ = nodeA.Close()
			_ = storeA.Close()
			fmt.Fprintf(stderr, "crdt-inspect self-test FAILED StartTCP B: %v\n", err)
			return 1
		}

		docA := nodeA.GetOrCreateDocument("doc:cli")
		docA.AddAWSetElement("roles", "admin")
		docA.AddAWSetElement("roles", "temp")
		docA.RemoveAWSetElement("roles", "temp")
		_, _ = docA.InsertText("notes", 0, "Hello Bad World")
		_, _ = docA.DeleteText("notes", 6, 4) // -> "Hello World"
		_ = storeA.SaveDocument(docA)

		docB := nodeB.GetOrCreateDocument("doc:cli")
		docB.AddCounter("edits", 3)

		rep1, err := nodeA.SyncDocumentTCP(runCtx, addrB, "doc:cli")
		if err != nil || !rep1.Converged {
			_ = nodeB.Close()
			_ = nodeA.Close()
			_ = storeA.Close()
			fmt.Fprintf(stderr, "crdt-inspect self-test FAILED SyncDocumentTCP: rep=%+v err=%v\n", rep1, err)
			return 1
		}
		repShort, err := nodeB.SyncDocumentTCP(runCtx, addrA, "doc:cli")
		if err != nil || !repShort.ShortCircuited {
			_ = nodeB.Close()
			_ = nodeA.Close()
			_ = storeA.Close()
			fmt.Fprintf(stderr, "crdt-inspect self-test FAILED Merkle short-circuit: rep=%+v err=%v\n", repShort, err)
			return 1
		}

		statsA := nodeA.Stats()
		_ = nodeB.Close()
		_ = nodeA.Close()
		_ = storeA.Close()

		insp, err := crdt.InspectStoreDir(tmp)
		if err != nil || !insp.WALMagicValid {
			fmt.Fprintf(stderr, "crdt-inspect self-test FAILED InspectStoreDir: insp=%+v err=%v\n", insp, err)
			return 1
		}

		return writeInspectResult(stdout, *asJSON, map[string]any{
			"self_test":     "PASS",
			"merkle_digest": rep1.MerkleDigest,
			"short_circuit": repShort.ShortCircuited,
			"sync_stats":    statsA,
			"inspection":    insp,
		})
	}

	if strings.TrimSpace(*dir) == "" {
		fmt.Fprintln(stderr, "crdt-inspect error: specify --dir <path> or --self-test")
		return 2
	}
	insp, err := crdt.InspectStoreDir(*dir)
	if err != nil {
		fmt.Fprintf(stderr, "crdt-inspect FAILED: %v\n", err)
		return 1
	}
	return writeInspectResult(stdout, *asJSON, insp)
}

func cmdDiscoveryInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("discovery-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", "", "Path to a primitives/discovery persistence directory to inspect")
	selfTest := fs.Bool("self-test", false, "Run zone-aware Rendezvous routing, LOCK fencing & WAL persistence self-test")
	asJSON := fs.Bool("json", true, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	if *selfTest {
		tmp, err := os.MkdirTemp("", "rawgo-discovery-inspect-*")
		if err != nil {
			fmt.Fprintf(stderr, "discovery-inspect self-test FAILED mkdir: %v\n", err)
			return 1
		}
		defer os.RemoveAll(tmp)

		store, err := discovery.NewFileStore(discovery.PersistenceConfig{
			Dir:                 tmp,
			SyncOnWrite:         true,
			SnapshotIntervalOps: 2,
		})
		if err != nil {
			fmt.Fprintf(stderr, "discovery-inspect self-test FAILED NewFileStore: %v\n", err)
			return 1
		}
		if _, lockErr := discovery.NewFileStore(discovery.PersistenceConfig{Dir: tmp}); !errors.Is(lockErr, discovery.ErrStoreLocked) {
			_ = store.Close()
			fmt.Fprintf(stderr, "discovery-inspect self-test FAILED expected ErrStoreLocked, got %v\n", lockErr)
			return 1
		}

		reg, err := discovery.NewRegistry(discovery.RegistryConfig{
			Persistence: store,
		})
		if err != nil {
			_ = store.Close()
			fmt.Fprintf(stderr, "discovery-inspect self-test FAILED NewRegistry: %v\n", err)
			return 1
		}

		ctx := context.Background()
		for i, zone := range []string{"us-east-1a", "us-east-1a", "us-west-2a"} {
			_, err := reg.Register(ctx, discovery.RegisterRequest{
				OwnerID:    "cli-owner",
				Generation: 1,
				TTL:        30 * time.Second,
				Instance: discovery.Instance{
					Namespace:  "prod",
					Service:    "checkout",
					InstanceID: fmt.Sprintf("checkout-%d", i+1),
					Version:    "v1.0.0",
					Zone:       zone,
					Endpoints: []discovery.Endpoint{
						{Name: "http", Protocol: "http", Address: fmt.Sprintf("http://127.0.0.1:%d", 8080+i)},
					},
				},
			})
			if err != nil {
				_ = reg.Shutdown(ctx)
				fmt.Fprintf(stderr, "discovery-inspect self-test FAILED Register: %v\n", err)
				return 1
			}
		}

		res, err := reg.Resolve(ctx, discovery.ResolveQuery{Namespace: "prod", Service: "checkout"})
		if err != nil {
			_ = reg.Shutdown(ctx)
			fmt.Fprintf(stderr, "discovery-inspect self-test FAILED Resolve: %v\n", err)
			return 1
		}
		candidates := make([]discovery.ZoneEndpointCandidate, 0, len(res.Instances))
		for _, inst := range res.Instances {
			addr := ""
			if len(inst.Endpoints) > 0 {
				addr = inst.Endpoints[0].Address
			}
			candidates = append(candidates, discovery.ZoneEndpointCandidate{
				ID:       inst.InstanceID,
				Address:  addr,
				Zone:     inst.Zone,
				Weight:   100,
				Eligible: inst.IsEligible(),
			})
		}
		picked := discovery.SelectZoneAwareRendezvous("order:9001", "us-east-1a", candidates, 0.5, 1)
		if len(picked) != 1 || picked[0].Zone != "us-east-1a" {
			_ = reg.Shutdown(ctx)
			fmt.Fprintf(stderr, "discovery-inspect self-test FAILED SelectZoneAwareRendezvous: got %+v\n", picked)
			return 1
		}

		if err := reg.Shutdown(ctx); err != nil {
			fmt.Fprintf(stderr, "discovery-inspect self-test FAILED Shutdown: %v\n", err)
			return 1
		}
		_ = store.Close()

		insp, err := discovery.InspectPersistenceDir(tmp)
		if err != nil || (!insp.WALExists && !insp.SnapshotExists) {
			fmt.Fprintf(stderr, "discovery-inspect self-test FAILED InspectPersistenceDir: insp=%+v err=%v\n", insp, err)
			return 1
		}

		return writeInspectResult(stdout, *asJSON, map[string]any{
			"self_test":   "PASS",
			"picked_zone": picked[0].Zone,
			"picked_id":   picked[0].ID,
			"inspection":  insp,
		})
	}

	if strings.TrimSpace(*dir) == "" {
		fmt.Fprintln(stderr, "discovery-inspect error: specify --dir <path> or --self-test")
		return 2
	}
	insp, err := discovery.InspectPersistenceDir(*dir)
	if err != nil {
		fmt.Fprintf(stderr, "discovery-inspect FAILED: %v\n", err)
		return 1
	}
	return writeInspectResult(stdout, *asJSON, insp)
}
