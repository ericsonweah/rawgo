package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ericsonweah/rawgo/primitives/deploy"
	"github.com/ericsonweah/rawgo/primitives/discovery"
	"github.com/ericsonweah/rawgo/primitives/raft"
	"github.com/ericsonweah/rawgo/primitives/reconcile"
	"github.com/ericsonweah/rawgo/primitives/resilience"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/telemetry"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// AutonomousCloudAuditReport summarizes the end-to-end verification of the Self-Healing Sovereign Cloud Orchestrator.
type AutonomousCloudAuditReport struct {
	ClusterID                     string   `json:"cluster_id"`
	RaftLeaderNode                string   `json:"raft_leader_node"`
	RaftLinearizableEpoch         string   `json:"raft_linearizable_epoch"`
	RaftFencingToken              uint64   `json:"raft_fencing_token"`
	OCIBaseLayerDigest            string   `json:"oci_base_layer_digest"`
	OCIAppLayerDigest             string   `json:"oci_app_layer_digest"`
	OCIManifestDigest             string   `json:"oci_manifest_digest"`
	OCIAssembledFiles             []string `json:"oci_assembled_files"`
	SandboxFilteredEnvKeys        []string `json:"sandbox_filtered_env_keys"`
	ReconcileReadyReplicas        int      `json:"reconcile_ready_replicas"`
	ReconcileDriftHealed          bool     `json:"reconcile_drift_healed"`
	ReconcileCleanShutdown        bool     `json:"reconcile_clean_shutdown"`
	DiscoveryActiveEndpoints      int      `json:"discovery_active_endpoints"`
	DiscoveryStaleFenceRejected   bool     `json:"discovery_stale_fence_rejected"`
	ResilienceUncertainRefused    bool     `json:"resilience_uncertain_refused"`
	ResilienceDedupConverged      bool     `json:"resilience_dedup_converged"`
	BulkheadMaxConcurrent         int      `json:"bulkhead_max_concurrent"`
	TelemetryTraceID              string   `json:"telemetry_trace_id"`
	TelemetryWaterfallSpans       int      `json:"telemetry_waterfall_spans"`
	TelemetryNodes                []string `json:"telemetry_nodes"`
	FlamegraphFoldedStacks        int      `json:"flamegraph_folded_stacks"`
	OTLPExportBytes               int      `json:"otlp_export_bytes"`
	ImportMapCSPHash              string   `json:"import_map_csp_hash"`
}

// AutonomousCloudOrchestrator coordinates the Raft control plane, OCI LayerStore, Reconcile loop, Service Discovery, Resilience & Telemetry.
type AutonomousCloudOrchestrator struct {
	ClusterID string
}

// NewAutonomousCloudOrchestrator constructs a new Sovereign Autonomous Cloud Orchestrator.
func NewAutonomousCloudOrchestrator() *AutonomousCloudOrchestrator {
	return &AutonomousCloudOrchestrator{
		ClusterID: "RAWGO-SOVEREIGN-CLOUD-EU-01",
	}
}

// RunAudit executes a full verification cycle across Raft, OCI Deploy, Level-Triggered Reconcile, Discovery, Resilience & Telemetry.
func (o *AutonomousCloudOrchestrator) RunAudit(ctx context.Context) (AutonomousCloudAuditReport, error) {
	// 1. Raft Control Plane Leader Election, Linearizable KV & Distributed Fencing Lock (`primitives/raft`)
	raftCluster := raft.NewCluster([]string{"ctrl-eu-1", "ctrl-eu-2", "ctrl-eu-3"}, raft.Config{
		PreVote:          true,
		LeaseReadEnabled: true,
		LeaseDuration:    2 * time.Second,
	})
	leader := raftCluster.Nodes["ctrl-eu-1"]
	if err := leader.Campaign(ctx); err != nil {
		return AutonomousCloudAuditReport{}, fmt.Errorf("raft campaign: %w", err)
	}
	if _, err := leader.ProposeKV(ctx, "cloud:control:epoch", []byte("epoch-2026-11-v4")); err != nil {
		return AutonomousCloudAuditReport{}, fmt.Errorf("raft propose: %w", err)
	}
	lock, err := leader.AcquireLock(ctx, "reconciler:controller-manager", "ctrl-eu-1", 30*time.Second, nil)
	if err != nil {
		return AutonomousCloudAuditReport{}, fmt.Errorf("raft lock: %w", err)
	}
	epochVal, _, _, err := leader.LinearizableGet(ctx, "cloud:control:epoch")
	if err != nil {
		return AutonomousCloudAuditReport{}, fmt.Errorf("raft linearizable get: %w", err)
	}

	// 2. Content-Addressable OCI LayerStore, RootFS Assembly & Sandbox Environment Filtering (`primitives/deploy`)
	tmpDir, err := os.MkdirTemp("", "rawgo-autonomous-cloud-oci-*")
	if err != nil {
		return AutonomousCloudAuditReport{}, err
	}
	defer os.RemoveAll(tmpDir)

	layerStore, err := deploy.NewLayerStore(filepath.Join(tmpDir, "store"))
	if err != nil {
		return AutonomousCloudAuditReport{}, err
	}
	baseLayer, err := layerStore.BuildLayerFromFiles(map[string][]byte{
		"etc/rawgo-release": []byte("RawGo Sovereign Linux 2026.11\n"),
		"bin/mesh-agent":    []byte("#!/bin/sh\necho mesh-agent\n"),
	}, map[string]string{"layer": "base"})
	if err != nil {
		return AutonomousCloudAuditReport{}, err
	}

	appLayer, err := layerStore.BuildLayerFromFiles(map[string][]byte{
		"bin/cloud-worker":  []byte("#!/bin/sh\necho sovereign-cloud-worker-v2\n"),
		"etc/workload.json": []byte(`{"tier":"mission-critical","replicas":3}`),
	}, map[string]string{"layer": "app"})
	if err != nil {
		return AutonomousCloudAuditReport{}, err
	}

	manifestDesc, _, err := layerStore.BuildManifest("rawgo/cloud-worker:v2", deploy.OCIImageConfig{
		Architecture: "amd64",
		OS:           "linux",
		Entrypoint:   []string{"/bin/cloud-worker"},
	}, []deploy.OCIDescriptor{
		baseLayer,
		appLayer,
	}, map[string]string{"org.opencontainers.image.title": "RawGo Cloud Worker"})
	if err != nil {
		return AutonomousCloudAuditReport{}, err
	}

	rootFS := filepath.Join(tmpDir, "rootfs")
	assembledFiles, err := layerStore.AssembleRootFS("rawgo/cloud-worker:v2", rootFS)
	if err != nil {
		return AutonomousCloudAuditReport{}, err
	}

	sandbox := deploy.SandboxSpec{
		Name:       "payments-api-pod-01",
		ImageRef:   manifestDesc.Digest,
		RootFSDir:  rootFS,
		WorkDir:    "/",
		AllowedEnv: []string{"PORT", "RAWGO_CLUSTER_ID"},
		Quota: deploy.ResourceQuota{
			MaxMemoryBytes:   512 * 1024 * 1024,
			MaxOpenFiles:     1024,
			MaxGoroutines:    256,
			CPUSharesPercent: 100,
			ReadOnlyRootFS:   true,
		},
	}
	filteredEnv := sandbox.FilterEnvironment([]string{
		"PORT=8080",
		"RAWGO_CLUSTER_ID=" + o.ClusterID,
		"AWS_SECRET_ACCESS_KEY=should-be-stripped",
		"DATABASE_MASTER_PASSWORD=should-be-stripped",
	})

	// 3. Level-Triggered Reconcile Engine, Out-of-Band Drift Healing & Clean Shutdown (`primitives/reconcile`)
	var recMu sync.Mutex
	desiredReplicas := 3
	desiredRev := manifestDesc.Digest
	observedReplicas := 0
	observedRev := "none"

	workloadKey := reconcile.NewKey("prod-eu", "Deployment", "payments-worker")
	recCfg := reconcile.DefaultConfig(func(ctx context.Context, attempt *reconcile.Attempt) (reconcile.Result, error) {
		recMu.Lock()
		dRep := desiredReplicas
		dRev := desiredRev
		oRep := observedReplicas
		oRev := observedRev
		recMu.Unlock()

		if oRep == dRep && oRev == dRev {
			return reconcile.Converged(oRev,
				reconcile.WithDesiredRevision(dRev),
				reconcile.WithNote("OCI worker pool converged"),
			), nil
		}

		recMu.Lock()
		observedReplicas = dRep
		observedRev = dRev
		recMu.Unlock()

		return reconcile.Progressed(0, "scaled OCI worker pool to desired replica count",
			reconcile.WithDesiredRevision(dRev),
		), nil
	})
	recCfg.Name = "autonomous-cloud-workload-reconciler"
	recCfg.MaxWorkers = 2
	recCfg.MinAttemptInterval = time.Millisecond
	recCfg.Resync = reconcile.ResyncConfig{
		PageSize: 16,
		Enumerator: reconcile.KeyEnumeratorFunc(func(ctx context.Context, cursor string, limit int) (reconcile.KeyPage, error) {
			return reconcile.KeyPage{Keys: []reconcile.Key{workloadKey}}, nil
		}),
	}

	recEngine, err := reconcile.NewEngine(recCfg)
	if err != nil {
		return AutonomousCloudAuditReport{}, err
	}
	if err := recEngine.Start(ctx); err != nil {
		return AutonomousCloudAuditReport{}, err
	}

	if _, err := recEngine.Trigger(ctx, workloadKey,
		reconcile.WithTriggerDesiredRevision(desiredRev),
		reconcile.WithReason("initial_oci_rollout"),
	); err != nil {
		_, _ = recEngine.Shutdown(ctx)
		return AutonomousCloudAuditReport{}, err
	}

	waitForReplicas := func() error {
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			recMu.Lock()
			ok := observedReplicas == 3 && observedRev == desiredRev
			recMu.Unlock()
			if ok {
				return nil
			}
			time.Sleep(2 * time.Millisecond)
		}
		return fmt.Errorf("timed out waiting for reconcile convergence")
	}
	if err := waitForReplicas(); err != nil {
		_, _ = recEngine.Shutdown(ctx)
		return AutonomousCloudAuditReport{}, err
	}

	// Simulate out-of-band node crash reducing replicas from 3 -> 1, then heal via level-triggered RunResync
	recMu.Lock()
	observedReplicas = 1
	observedRev = "drifted-node-crash"
	recMu.Unlock()

	if _, err := recEngine.RunResync(ctx); err != nil {
		_, _ = recEngine.Shutdown(ctx)
		return AutonomousCloudAuditReport{}, err
	}
	if err := waitForReplicas(); err != nil {
		_, _ = recEngine.Shutdown(ctx)
		return AutonomousCloudAuditReport{}, err
	}
	recMu.Lock()
	finalReplicas := observedReplicas
	driftHealed := observedReplicas == 3 && observedRev == desiredRev
	recMu.Unlock()

	shRep, shErr := recEngine.Shutdown(ctx)
	if shErr != nil {
		return AutonomousCloudAuditReport{}, shErr
	}

	// 4. Generation-Fenced Service Discovery (`primitives/discovery`)
	discReg, err := discovery.NewRegistry()
	if err != nil {
		return AutonomousCloudAuditReport{}, err
	}
	defer discReg.Shutdown(ctx)

	var gen1LeaseID string
	for i := 1; i <= 2; i++ {
		regRes, err := discReg.Register(ctx, discovery.RegisterRequest{
			OwnerID:    "kubelet-eu-central-1",
			Generation: 1,
			TTL:        30 * time.Second,
			Instance: discovery.Instance{
				Namespace:  "prod-eu",
				Service:    "payments-worker",
				InstanceID: fmt.Sprintf("pod-eu-%d", i),
				Version:    "v2.0.0",
				Zone:       "eu-central-1a",
				Endpoints: []discovery.Endpoint{
					{Name: "http", Protocol: "http", Address: fmt.Sprintf("http://10.244.1.%d:8080", 10+i)},
				},
			},
		})
		if err != nil {
			return AutonomousCloudAuditReport{}, err
		}
		if i == 1 {
			gen1LeaseID = regRes.LeaseID
		}
	}

	// Promote pod-eu-1 to generation 2 and verify generation-1 stale deregister is fenced
	_, err = discReg.Register(ctx, discovery.RegisterRequest{
		OwnerID:    "kubelet-eu-central-1",
		Generation: 2,
		TTL:        30 * time.Second,
		Instance: discovery.Instance{
			Namespace:  "prod-eu",
			Service:    "payments-worker",
			InstanceID: "pod-eu-1",
			Version:    "v2.0.1",
			Zone:       "eu-central-1a",
			Endpoints: []discovery.Endpoint{
				{Name: "http", Protocol: "http", Address: "http://10.244.1.21:8080"},
			},
		},
	})
	if err != nil {
		return AutonomousCloudAuditReport{}, err
	}
	_, staleErr := discReg.Deregister(ctx, discovery.DeregisterRequest{
		Namespace:  "prod-eu",
		Service:    "payments-worker",
		InstanceID: "pod-eu-1",
		LeaseID:    gen1LeaseID,
		OwnerID:    "kubelet-eu-central-1",
		Generation: 1,
	})
	staleRejected := errors.Is(staleErr, discovery.ErrStaleGeneration)

	resolved, err := discReg.Resolve(ctx, discovery.ResolveQuery{
		Namespace: "prod-eu",
		Service:   "payments-worker",
	})
	if err != nil {
		return AutonomousCloudAuditReport{}, err
	}

	// 5. Resilience 3-Axis Uncertain-Outcome Refusal, Dedup Replay & Bulkhead Isolation (`primitives/resilience`)
	clk := resilience.NewFakeClock(time.Date(2026, 11, 9, 16, 0, 0, 0, time.UTC))
	clk.SetAutoAdvance(true)

	retryCfg := resilience.DefaultRetryConfig("volume-attach-controller")
	retryCfg.MaxAttempts = 3
	retryCfg.BaseDelay = 10 * time.Millisecond
	retryCfg.Clock = clk
	retryCfg.Rand = resilience.NewDeterministicRand(42)
	retryer, err := resilience.NewRetryer(retryCfg)
	if err != nil {
		return AutonomousCloudAuditReport{}, err
	}

	var nonIdempotentAttempts int
	uncertainErr := retryer.Execute(ctx, func(attemptCtx context.Context) error {
		nonIdempotentAttempts++
		resilience.RecordAttemptDispatched(attemptCtx, "GET /v1/volumes/vol-eu-01/attachment")
		return io.ErrUnexpectedEOF
	}, resilience.WithOperationName("csi.volume.attach"))
	uncertainRefused := nonIdempotentAttempts == 1 &&
		errors.Is(uncertainErr, resilience.ErrUncertainOutcome) &&
		errors.Is(uncertainErr, resilience.ErrUnsafeReplay)

	var dedupAttempts int
	dedupErr := retryer.Execute(ctx, func(attemptCtx context.Context) error {
		dedupAttempts++
		resilience.RecordAttemptDispatched(attemptCtx, "GET /v1/vip/vip-eu-01")
		if dedupAttempts < 3 {
			return io.ErrUnexpectedEOF
		}
		return nil
	}, resilience.WithDeduplicationContract(resilience.DeduplicationContract{
		Key:                    "idem-vip-eu-01",
		Scope:                  "cluster:eu-01:net",
		VerifiedServerContract: true,
	}))
	dedupConverged := dedupErr == nil && dedupAttempts == 3

	bh, err := resilience.NewBulkhead(resilience.BulkheadConfig{
		Name:          "oci-pull-bulkhead",
		MaxConcurrent: 8,
		MaxWaiters:    4,
		Clock:         clk,
	})
	if err != nil {
		return AutonomousCloudAuditReport{}, err
	}

	// 6. W3C Distributed Trace Waterfall, Brendan Gregg Flamegraph & OTLP Export (`primitives/telemetry`)
	tracerAPIServer := telemetry.NewTracer(telemetry.DefaultTracerConfig("cloud-api-server", "ctrl-eu-1"))
	tracerOCIRuntime := telemetry.NewTracer(telemetry.DefaultTracerConfig("oci-runtime-daemon", "worker-eu-1"))
	_, unsub := tracerOCIRuntime.SubscribeLocal(func(sp telemetry.SpanData) {
		tracerAPIServer.IngestRemoteSpan(sp)
	})
	defer unsub()

	t0 := time.Now().UTC().Add(-25 * time.Millisecond)
	rootCtx, rootSpan := tracerAPIServer.Start(ctx, "POST /api/v1/workloads/reconcile",
		telemetry.WithSpanKind(telemetry.SpanKindServer),
		telemetry.WithTransport("http"),
		telemetry.WithStartTime(t0),
	)
	rpcCtx, clientSpan := tracerAPIServer.Start(rootCtx, "RPC OCI.AssembleRootFS",
		telemetry.WithSpanKind(telemetry.SpanKindClient),
		telemetry.WithTransport("tcp"),
		telemetry.WithStartTime(t0.Add(2*time.Millisecond)),
	)
	carrier := make(map[string]string)
	telemetry.Inject(rpcCtx, telemetry.MapCarrier(carrier))

	remoteCtx, _ := telemetry.Extract(ctx, telemetry.MapCarrier(carrier))
	_, workerSpan := tracerOCIRuntime.Start(remoteCtx, "deploy.AssembleRootFS",
		telemetry.WithSpanKind(telemetry.SpanKindServer),
		telemetry.WithTransport("tcp"),
		telemetry.WithStartTime(t0.Add(4*time.Millisecond)),
	)
	workerSpan.EndWithTime(t0.Add(16 * time.Millisecond))
	clientSpan.EndWithTime(t0.Add(18 * time.Millisecond))
	rootSpan.EndWithTime(t0.Add(22 * time.Millisecond))

	traceID := rootSpan.SpanContext().TraceID
	waterfall, ok := tracerAPIServer.BuildWaterfall(traceID)
	if !ok {
		return AutonomousCloudAuditReport{}, fmt.Errorf("waterfall missing for trace %s", traceID)
	}
	flame := tracerAPIServer.BuildFlamegraph(telemetry.FlamegraphOptions{
		TraceID:           traceID,
		IncludeNodePrefix: true,
	})
	otlpBytes, err := tracerAPIServer.ExportOTLPJSON(traceID)
	if err != nil {
		return AutonomousCloudAuditReport{}, err
	}

	return AutonomousCloudAuditReport{
		ClusterID:                   o.ClusterID,
		RaftLeaderNode:              leader.Status().NodeID,
		RaftLinearizableEpoch:       string(epochVal),
		RaftFencingToken:            lock.FencingToken,
		OCIBaseLayerDigest:          baseLayer.Digest,
		OCIAppLayerDigest:           appLayer.Digest,
		OCIManifestDigest:           manifestDesc.Digest,
		OCIAssembledFiles:           assembledFiles,
		SandboxFilteredEnvKeys:      filteredEnv,
		ReconcileReadyReplicas:      finalReplicas,
		ReconcileDriftHealed:        driftHealed,
		ReconcileCleanShutdown:      shRep.CompletedCleanly,
		DiscoveryActiveEndpoints:    len(resolved.Instances),
		DiscoveryStaleFenceRejected: staleRejected,
		ResilienceUncertainRefused:  uncertainRefused,
		ResilienceDedupConverged:    dedupConverged,
		BulkheadMaxConcurrent:       bh.Snapshot().MaxConcurrent,
		TelemetryTraceID:            waterfall.TraceID,
		TelemetryWaterfallSpans:     waterfall.SpanCount,
		TelemetryNodes:              waterfall.Nodes,
		FlamegraphFoldedStacks:      len(flame.FoldedStacks),
		OTLPExportBytes:             len(otlpBytes),
		ImportMapCSPHash:            view.FrontendImportMapCSPHash("/_frontend"),
	}, nil
}

// NewHTTPHandler mounts the Autonomous Cloud control-plane endpoints and SSR dashboard.
func (o *AutonomousCloudOrchestrator) NewHTTPHandler() http.Handler {
	r := router.New()

	r.Get("/healthz", func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":     "ok",
			"service":    "sovereign-autonomous-cloud",
			"cluster_id": o.ClusterID,
		})
	})

	r.Get("/api/cloud/audit", func(w http.ResponseWriter, req *http.Request) {
		rep, err := o.RunAudit(req.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rep)
	})

	r.Get("/", func(w http.ResponseWriter, req *http.Request) {
		rep, err := o.RunAudit(req.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		cspHash := view.FrontendImportMapCSPHash("/_frontend")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", fmt.Sprintf("default-src 'self'; script-src 'self' '%s'; style-src 'self' 'unsafe-inline'", cspHash))
		_, _ = fmt.Fprintf(w, `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <title>Self-Healing Sovereign Cloud Orchestrator, OCI Runtime &amp; Raft Control Plane</title>
  %s
  <style>
    body { font-family: system-ui, -apple-system, sans-serif; background: #090d16; color: #f1f5f9; margin: 2rem; }
    .grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(320px, 1fr)); gap: 1.25rem; }
    .card { background: #131c2e; border: 1px solid #263554; border-radius: 10px; padding: 1.25rem; }
    .badge { display: inline-block; background: #1e3a8a; color: #93c5fd; padding: 0.2rem 0.6rem; border-radius: 999px; font-size: 0.78rem; font-weight: 600; }
    code { color: #38bdf8; }
  </style>
</head>
<body>
  <h1>Self-Healing Sovereign Cloud Orchestrator</h1>
  <p><span class="badge">Raft + Reconcile + OCI</span> Cluster: <code>%s</code> | Leader: <code>%s</code> | Epoch: <code>%s</code> (Fence Token #%d)</p>
  <div class="grid">
    <section class="card">
      <h2>Content-Addressable OCI LayerStore &amp; Sandbox</h2>
      <p>Manifest: <code>%s</code></p>
      <p>Assembled RootFS Files: <code>%s</code></p>
      <p>Filtered Env Keys: <code>%d</code></p>
    </section>
    <section class="card">
      <h2>Level-Triggered Reconcile &amp; Discovery</h2>
      <p>Ready Replicas: <code>%d/3</code> | Out-of-Band Drift Healed: <code>%v</code></p>
      <p>Active Ready Endpoints: <code>%d</code> | Stale Generation Fence Rejected: <code>%v</code></p>
    </section>
    <section class="card">
      <h2>Resilience &amp; Distributed Telemetry</h2>
      <p>Uncertain Commit Refused: <code>%v</code> | Dedup Replay Converged: <code>%v</code></p>
      <p>Waterfall Spans: <code>%d</code> | OTLP Export: <code>%d bytes</code></p>
    </section>
  </div>
</body>
</html>`,
			view.FrontendImportMap("/_frontend"),
			html.EscapeString(rep.ClusterID),
			html.EscapeString(rep.RaftLeaderNode),
			html.EscapeString(rep.RaftLinearizableEpoch),
			rep.RaftFencingToken,
			html.EscapeString(rep.OCIManifestDigest[:24]+"..."),
			html.EscapeString(strings.Join(rep.OCIAssembledFiles, ", ")),
			len(rep.SandboxFilteredEnvKeys),
			rep.ReconcileReadyReplicas,
			rep.ReconcileDriftHealed,
			rep.DiscoveryActiveEndpoints,
			rep.DiscoveryStaleFenceRejected,
			rep.ResilienceUncertainRefused,
			rep.ResilienceDedupConverged,
			rep.TelemetryWaterfallSpans,
			rep.OTLPExportBytes,
		)
	})

	r.MustCompile()
	return r
}

func main() {
	orch := NewAutonomousCloudOrchestrator()
	if addr := os.Getenv("LISTEN_ADDR"); addr != "" {
		fmt.Printf("sovereign-autonomous-cloud listening on %s\n", addr)
		if err := http.ListenAndServe(addr, orch.NewHTTPHandler()); err != nil {
			panic(err)
		}
		return
	}
	rep, err := orch.RunAudit(context.Background())
	if err != nil {
		panic(err)
	}
	out, _ := json.MarshalIndent(rep, "", "  ")
	fmt.Println(string(out))
}
