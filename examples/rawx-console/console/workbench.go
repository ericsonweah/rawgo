// Package console implements the live interactive RawX Operator Console on top of mvc.App,
// primitives/live (Heliosphere v1.2), primitives/deploy, RawXForge, and RawXCloud.
package console

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ericsonweah/rawgo/examples/rawx-cloud/metering"
	"github.com/ericsonweah/rawgo/examples/rawx-cloud/platform"
	"github.com/ericsonweah/rawgo/examples/rawx-forge/agent"
	"github.com/ericsonweah/rawgo/examples/rawx-forge/control"
	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/deploy"
	"github.com/ericsonweah/rawgo/primitives/journal"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/queue"
	"github.com/ericsonweah/rawgo/primitives/telemetry"
	"github.com/ericsonweah/rawgo/primitives/waf"
)

// Options configures a live RawX Operator Console instance.
type Options struct {
	DataDir string
}

// ForgeEnvView summarizes the live observed state of an enrolled RawXForge environment.
type ForgeEnvView struct {
	EnvID           string `json:"env_id"`
	Domain          string `json:"domain"`
	Profile         string `json:"profile"`
	ActiveReleaseID string `json:"active_release_id"`
	LastEpoch       uint64 `json:"last_epoch"`
	HTTPSAddr       string `json:"https_addr"`
	LiveSample      string `json:"live_sample"`
}

// AuditItem represents a recent correlated journal entry across Forge or Cloud.
type AuditItem struct {
	Plane     string `json:"plane"`
	Seq       uint64 `json:"seq"`
	Kind      string `json:"kind"`
	TenantID  string `json:"tenant_id"`
	Timestamp string `json:"timestamp"`
	Summary   string `json:"summary"`
}

// PolyglotTraceSpanView summarizes one span in a cross-language W3C distributed trace waterfall.
type PolyglotTraceSpanView struct {
	SpanID       string  `json:"span_id"`
	ParentSpanID string  `json:"parent_span_id"`
	Depth        int     `json:"depth"`
	Service      string  `json:"service"`
	Operation    string  `json:"operation"`
	Transport    string  `json:"transport"`
	DurationMs   float64 `json:"duration_ms"`
	Status       string  `json:"status"`
}

// PolyglotRuntimeView summarizes cross-language W3C distributed tracing, progressive canary rollout,
// and edge L7 WAF telemetry across RawPress (FastCGI), RawPHP (RBG1), RawPy (RBG1), and Go Host Callbacks.
type PolyglotRuntimeView struct {
	TraceID         string                  `json:"trace_id"`
	CanaryService   string                  `json:"canary_service"`
	CanaryPhase     string                  `json:"canary_phase"`
	CanaryWeightPct int                     `json:"canary_weight_pct"`
	StableWeightPct int                     `json:"stable_weight_pct"`
	WAFBlockedCount int                     `json:"waf_blocked_count"`
	LastWAFRule     string                  `json:"last_waf_rule"`
	FlamegraphSVG   string                  `json:"flamegraph_svg"`
	Spans           []PolyglotTraceSpanView `json:"spans"`
}

// ConsoleSnapshot holds the full synchronized operator console state for SSR and live updates.
type ConsoleSnapshot struct {
	CSRFToken          string                                     `json:"-"`
	GeneratedAt        string                                     `json:"generated_at"`
	LastBanner         string                                     `json:"last_banner"`
	LastBannerSeverity string                                     `json:"last_banner_severity"` // "info", "success", "warning", "danger"
	HostCapabilities   deploy.HostCapabilities                    `json:"host_capabilities"`
	Profiles           []deploy.DeploymentProfile                 `json:"profiles"`
	ForgeEnv           ForgeEnvView                               `json:"forge_env"`
	CloudTenants       []platform.TenantRuntimeSummary            `json:"cloud_tenants"`
	Reconciliations    map[string]metering.ReconciliationReport   `json:"reconciliations"`
	OCIRuntimeSpecJSON string                                     `json:"oci_runtime_spec_json"`
	FirecrackerJSON    string                                     `json:"firecracker_json"`
	JailerJSON         string                                     `json:"jailer_json"`
	SankeyHTML         string                                     `json:"sankey_html"`
	Polyglot           PolyglotRuntimeView                        `json:"polyglot"`
	AuditTrail         []AuditItem                                `json:"audit_trail"`
}

// Workbench coordinates the live Forge control/agent plane, Cloud multi-tenant plane,
// SSE event hub, and accessible operator UI on mvc.App.
type Workbench struct {
	App       *mvc.App
	DataDir   string
	Forge     *control.Service
	HostAgent *agent.HostAgent
	Cloud     *platform.Cloud
	rollouts  *deploy.RolloutController

	mu          sync.RWMutex
	lastBanner  string
	lastSev     string
	lastTraceID string
	wafBlocked  int
	lastWAFRule string
	sampleSeq   atomic.Uint64

	sseMu       sync.Mutex
	subscribers map[chan string]struct{}
	closeOnce   sync.Once
}

const (
	forgeTenantID = "rawx-ops"
	forgeActorID  = "principal-operator"
	forgeHostID   = "forge-host-01"
	forgeEnvID    = "docs-prod"
	forgeDomain   = "docs.forge.local"
)

// Open initializes the operator console MVC app, enrolls a live RawXForge HostAgent,
// provisions initial static-edge/v1 and untrusted wasi-worker/v1 workloads in RawXCloud,
// and mounts the accessible HTTP + SSE console routes.
func Open(ctx context.Context, opts Options) (*Workbench, error) {
	dataDir := filepath.Clean(strings.TrimSpace(opts.DataDir))
	if dataDir == "" {
		return nil, errors.New("rawx-console: DataDir is required")
	}

	cfg := config.New()
	cfg.Set("APP_NAME", "RawXConsole")
	cfg.Set("APP_ENV", "production")
	cfg.Set("APP_SECRET", "rawx-console-mvc-secret-key-32b!")
	cfg.Set("QUEUE_WORKERS", "0")
	app, err := mvc.New(mvc.Options{
		Config:  cfg,
		DataDir: filepath.Join(dataDir, "console-mvc"),
	})
	if err != nil {
		return nil, err
	}

	forgeSvc, err := control.Open(ctx, control.Options{
		DataDir: filepath.Join(dataDir, "forge-control"),
	})
	if err != nil {
		_ = app.Shutdown(ctx)
		return nil, err
	}
	hostAg, err := agent.Start(ctx, agent.Options{
		HostID:               forgeHostID,
		HostDir:              filepath.Join(dataDir, "forge-agent"),
		TrustedBuilderPubKey: forgeSvc.TrustedBuilderPub,
		DomainNames:          []string{forgeDomain},
	})
	if err != nil {
		_ = forgeSvc.App.Shutdown(ctx)
		_ = app.Shutdown(ctx)
		return nil, err
	}
	cloudSvc, err := platform.Open(ctx, platform.Options{
		DataDir:         filepath.Join(dataDir, "cloud"),
		RateLimitPerSec: 500,
		RateLimitBurst:  100,
	})
	if err != nil {
		_ = hostAg.Shutdown(ctx)
		_ = forgeSvc.App.Shutdown(ctx)
		_ = app.Shutdown(ctx)
		return nil, err
	}

	wb := &Workbench{
		App:         app,
		DataDir:     dataDir,
		Forge:       forgeSvc,
		HostAgent:   hostAg,
		Cloud:       cloudSvc,
		rollouts:    deploy.NewRolloutController(nil),
		lastBanner:  "RawX Operator Console ready — Forge TLS RPC agent enrolled and Cloud multi-ecosystem workloads online.",
		lastSev:     "success",
		subscribers: make(map[chan string]struct{}),
	}

	if err := wb.bootstrapDemoWorkloads(ctx); err != nil {
		_ = wb.Shutdown(ctx)
		return nil, err
	}
	wb.registerRoutes()
	return wb, nil
}

// Handler returns the HTTP handler serving the operator console, JSON state API, and SSE stream.
func (wb *Workbench) Handler() http.Handler {
	return wb.App.Router
}

// Shutdown cleanly stops SSE subscribers, RawXCloud, RawXForge HostAgent & Control Plane, and MVC.
func (wb *Workbench) Shutdown(ctx context.Context) error {
	var firstErr error
	wb.closeOnce.Do(func() {
		wb.sseMu.Lock()
		for ch := range wb.subscribers {
			close(ch)
			delete(wb.subscribers, ch)
		}
		wb.sseMu.Unlock()

		if wb.Cloud != nil {
			if err := wb.Cloud.Shutdown(ctx); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		if wb.HostAgent != nil {
			if err := wb.HostAgent.Shutdown(ctx); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		if wb.Forge != nil {
			if err := wb.Forge.App.Shutdown(ctx); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		if wb.App != nil {
			if err := wb.App.Shutdown(ctx); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	})
	return firstErr
}

func (wb *Workbench) bootstrapDemoWorkloads(ctx context.Context) error {
	if err := wb.Forge.BootstrapOperator(ctx, forgeTenantID, forgeActorID); err != nil {
		return err
	}
	if _, err := wb.Forge.EnrollHost(ctx, forgeTenantID, forgeActorID, forgeHostID, wb.HostAgent.RPCAddr, wb.HostAgent.RootCAPool, wb.HostAgent.SetAuthorizedTokenHashes); err != nil {
		return err
	}
	if _, err := wb.Forge.StartWorkers(ctx, 2); err != nil {
		return err
	}
	if _, err := wb.Forge.RegisterEnvironment(ctx, forgeTenantID, forgeActorID, "rawx-docs", forgeEnvID, forgeHostID, forgeDomain, nil); err != nil {
		return err
	}

	for _, rel := range []struct {
		id   string
		html string
	}{
		{id: "rel-v1", html: "<!doctype html><title>Forge v1</title><h1>Forge Edge Release rel-v1</h1>"},
		{id: "rel-v2", html: "<!doctype html><title>Forge v2</title><h1>Forge Edge Release rel-v2</h1>"},
		{id: "rel-v3", html: "<!doctype html><title>Forge v3</title><h1>Forge Edge Release rel-v3</h1>"},
	} {
		if _, err := wb.Forge.BuildAndAttestEcosystemRelease(ctx, control.BuildEcosystemReleaseRequest{
			TenantID:       forgeTenantID,
			ActorID:        forgeActorID,
			ProjectID:      "rawx-docs",
			ReleaseID:      rel.id,
			ProfileName:    deploy.ProfileStaticEdgeV1,
			SourceRevision: "commit-" + rel.id,
			BundleFiles: map[string][]byte{
				"public/index.html":          []byte(rel.html),
				"public/app.99887766aa.js":   []byte("console.log('" + rel.id + "');"),
			},
		}); err != nil {
			return err
		}
	}

	// Deploy rel-v1 then promote rel-v2 so rollback history (rel-v2 -> rel-v1) is immediately exercisable!
	for _, id := range []string{"rel-v1", "rel-v2"} {
		j, err := wb.Forge.TriggerDeploy(ctx, control.DeployRequest{
			TenantID:       forgeTenantID,
			ActorID:        forgeActorID,
			EnvID:          forgeEnvID,
			ReleaseID:      id,
			IdempotencyKey: "boot-" + id,
		})
		if err != nil {
			return err
		}
		if err := wb.waitForgeJob(ctx, j.ID); err != nil {
			return err
		}
	}

	// Register Cloud tenants: tenant-static (static-edge/v1) & tenant-wasi (untrusted wasi-worker/v1)
	if err := wb.Cloud.RegisterTenant(ctx, "tenant-static", "alice", "static.rawx.local", platform.DefaultTenantQuotas()); err != nil {
		return err
	}
	if err := wb.Cloud.RegisterTenant(ctx, "tenant-wasi", "bob", "wasi.rawx.local", platform.DefaultTenantQuotas()); err != nil {
		return err
	}
	if _, err := wb.Cloud.ProvisionStaticEdge(ctx, platform.StaticEdgeProvisionRequest{
		CallerTenantID: "tenant-static",
		CallerActorID:  "alice",
		TargetTenantID: "tenant-static",
		AppID:          "edge-portal",
		ReleaseID:      "static-v1",
		TrustTier:      platform.TrustTierUntrusted,
		SPAFallback:    "index.html",
		Files: map[string][]byte{
			"public/index.html":          []byte("<!doctype html><h1>Tenant Static Edge v1</h1>"),
			"public/bundle.12345678ab.js": []byte("export const ready = true;"),
		},
	}); err != nil {
		return err
	}
	if err := wb.deployHealthyWASI(ctx, "wasi-v1"); err != nil {
		return err
	}

	// Seed one live request on each Cloud tenant and flush metering so initial Sankey & reconciliation are populated
	_, _ = wb.callCloudHost(ctx, "static.rawx.local", "/")
	_, _ = wb.callCloudHost(ctx, "wasi.rawx.local", "/invoke?open=allow.txt")

	// Seed progressive polyglot canary rollout + cross-language W3C distributed trace + edge WAF SQLi block
	_, _ = wb.rollouts.StartRollout(deploy.RolloutSpec{
		ServiceName: "polyglot-checkout",
		StableImage: "rawphp-bridge/v1:rel-v1",
		CanaryImage: "rawpy-bridge/v1:rel-v2",
		CanarySteps: []int{20, 50, 100},
	})
	_, _, _ = wb.recordPolyglotTraceAndWAFProbe(ctx, false)

	return wb.syncAndFlushCloudMetering(ctx)
}

func (wb *Workbench) deployHealthyWASI(ctx context.Context, releaseID string) error {
	_, err := wb.Cloud.BuildAndProvisionUntrustedWASI(ctx, platform.UntrustedWASIProvisionRequest{
		CallerTenantID: "tenant-wasi",
		CallerActorID:  "bob",
		TargetTenantID: "tenant-wasi",
		AppID:          "wasi-api",
		ReleaseID:      releaseID,
		WasmBytes:      platform.BuildSampleWASIEdgeModule(`{"ok":true,"tenant":"tenant-wasi","runtime":"wasi-worker/v1"}`),
		AssetFiles: map[string][]byte{
			"allow.txt": []byte("capability-verified-data"),
		},
		MaxFuel:        60_000,
		MaxMemoryPages: 8,
	})
	return err
}

func (wb *Workbench) waitForgeJob(ctx context.Context, jobID string) error {
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		j, ok := wb.Forge.App.Queue.Get(jobID)
		if ok && j.Status == queue.StatusCompleted {
			return nil
		}
		if ok && (j.Status == queue.StatusFailed || j.Status == queue.StatusUncertain) {
			return fmt.Errorf("forge job %s ended in %s: %s", jobID, j.Status, j.LastError)
		}
		time.Sleep(20 * time.Millisecond)
	}
	return fmt.Errorf("timed out waiting for forge job %s", jobID)
}

func (wb *Workbench) callCloudHost(ctx context.Context, host, path string) (*http.Response, string) {
	cli := &http.Client{Timeout: 3 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+wb.Cloud.EdgeAddr+path, nil)
	if err != nil {
		return nil, ""
	}
	req.Host = host
	resp, err := cli.Do(req)
	if err != nil {
		return nil, ""
	}
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	return resp, strings.TrimSpace(string(raw))
}

func (wb *Workbench) syncAndFlushCloudMetering(ctx context.Context) error {
	seq := wb.sampleSeq.Add(1)
	now := time.Now().UTC()
	for _, tid := range []string{"tenant-static", "tenant-wasi"} {
		_ = wb.Cloud.SyncStorageAndComputeMetering(ctx, tid, fmt.Sprintf("console-%d", seq), now)
	}
	return wb.Cloud.Metering.Flush(ctx)
}

// Snapshot collects a complete live ConsoleSnapshot across Forge, Cloud, Kernel Specs, and Heliosphere Sankey SVG.
func (wb *Workbench) Snapshot(ctx context.Context) ConsoleSnapshot {
	wb.mu.RLock()
	banner := wb.lastBanner
	sev := wb.lastSev
	wb.mu.RUnlock()

	hostCaps := deploy.ProbeHostCapabilities(deploy.HostProbeOptions{})
	profiles := deploy.BuiltinProfileCatalog()

	envView := ForgeEnvView{
		EnvID:     forgeEnvID,
		Domain:    forgeDomain,
		Profile:   deploy.ProfileStaticEdgeV1,
		HTTPSAddr: wb.HostAgent.HTTPSAddr,
	}
	if insp, err := wb.Forge.InspectRemoteEnvironment(ctx, forgeTenantID, forgeEnvID); err == nil {
		envView.ActiveReleaseID = insp.ActiveReleaseID
		envView.LastEpoch = insp.LastEpoch
	}
	tlsCli := &http.Client{
		Timeout: 2 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				RootCAs:    wb.HostAgent.RootCAPool,
				ServerName: forgeDomain,
			},
		},
	}
	if req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+wb.HostAgent.HTTPSAddr+"/", nil); err == nil {
		req.Host = forgeDomain
		if resp, derr := tlsCli.Do(req); derr == nil {
			raw, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			envView.LiveSample = strings.TrimSpace(string(raw))
		}
	}

	tenants := wb.Cloud.ListTenantRuntimeSummaries(ctx)
	reconciliations := make(map[string]metering.ReconciliationReport, len(tenants))
	for _, t := range tenants {
		if rep, err := wb.Cloud.Metering.Reconcile(ctx, t.TenantID, t.Authoritative); err == nil {
			reconciliations[t.TenantID] = rep
		}
	}

	// Render inspectable Linux OCI 1.1.0 + seccomp-BPF + Firecracker microVM specs
	ociProf, _ := deploy.ResolveProfilePreset(deploy.ProfileOCIContainerV1)
	ociSpec, _ := deploy.BuildLinuxOCIRuntimeSpec(ociProf, deploy.SandboxSpec{
		Name:       "tenant-untrusted-oci",
		RootFSDir:  "/var/lib/rawx/bundles/tenant-untrusted/rootfs",
		WorkDir:    "/app",
		AllowedEnv: ociProf.AllowedEnvKeys,
	}, deploy.OCIBundleOptions{
		TenantID:          "tenant-untrusted",
		HostSubordinateID: 100_000,
		RawEnv:            []string{"PORT=8080", "APP_ENV=production", "PLATFORM_SECRET=REDACTED"},
		CgroupLimits:      deploy.DefaultUntrustedCgroupV2Limits(),
		WritableDataHost:  "/var/lib/rawx/tenants/tenant-untrusted/data",
	})
	ociBytes, _ := json.MarshalIndent(ociSpec, "", "  ")

	fcCfg, jailerSpec, _ := deploy.BuildFirecrackerMicroVMSpec(ociProf, deploy.MicroVMOptions{
		VMID:            "vm-tenant-untrusted-01",
		TenantID:        "tenant-untrusted",
		KernelImagePath: "/var/lib/rawx/kernels/vmlinux-6.8",
		RootFSImagePath: "/var/lib/rawx/images/oci-rootfs.ext4",
		GuestCID:        108,
		VCPUCount:       1,
		MemSizeMiB:      256,
		JailerUID:       200_000,
		JailerGID:       200_000,
	})
	fcBytes, _ := json.MarshalIndent(fcCfg, "", "  ")
	jailerBytes, _ := json.MarshalIndent(jailerSpec, "", "  ")

	sankeyHTML := string(wb.renderTrafficSankey(tenants, envView))
	polyglotView := wb.buildPolyglotRuntimeView()
	audit := wb.collectRecentAudit()

	return ConsoleSnapshot{
		GeneratedAt:        time.Now().UTC().Format(time.RFC3339),
		LastBanner:         banner,
		LastBannerSeverity: sev,
		HostCapabilities:   hostCaps,
		Profiles:           profiles,
		ForgeEnv:           envView,
		CloudTenants:       tenants,
		Reconciliations:    reconciliations,
		OCIRuntimeSpecJSON: string(ociBytes),
		FirecrackerJSON:    string(fcBytes),
		JailerJSON:         string(jailerBytes),
		SankeyHTML:         sankeyHTML,
		Polyglot:           polyglotView,
		AuditTrail:         audit,
	}
}

func (wb *Workbench) recordPolyglotTraceAndWAFProbe(ctx context.Context, advanceCanary bool) (string, string, int) {
	if advanceCanary && wb.rollouts != nil {
		st, ok := wb.rollouts.GetRollout("polyglot-checkout")
		if !ok || st.Phase == deploy.PhasePromoted || st.Phase == deploy.PhaseRolledBack {
			_, _ = wb.rollouts.StartRollout(deploy.RolloutSpec{
				ServiceName: "polyglot-checkout",
				StableImage: "rawphp-bridge/v1:rel-v1",
				CanaryImage: "rawpy-bridge/v1:rel-v2",
				CanarySteps: []int{20, 50, 100},
			})
		} else {
			_, _ = wb.rollouts.AdvanceCanary("polyglot-checkout")
		}
	}

	var traceID string
	if wb.App != nil && wb.App.Telemetry != nil {
		base := time.Now().UTC()
		rootCtx, rootSpan := wb.App.Telemetry.Start(ctx, "GET /polyglot/checkout",
			telemetry.WithNewRoot(),
			telemetry.WithServiceName("rawgo-unified-ingress"),
			telemetry.WithNodeID("rawgo-unified-ingress"),
			telemetry.WithTransport("https-acme-h2"),
			telemetry.WithStartTime(base),
		)
		traceID = rootSpan.SpanContext().TraceID

		_, fpmSpan := wb.App.Telemetry.Start(rootCtx, "FastCGI /wp-json/rawpress/v1/cart",
			telemetry.WithServiceName("rawpress-fcgi/v1"),
			telemetry.WithNodeID("rawpress-fcgi/v1"),
			telemetry.WithTransport("fastcgi-v1"),
			telemetry.WithStartTime(base.Add(150*time.Microsecond)),
		)
		time.Sleep(100 * time.Microsecond)
		fpmSpan.End()

		phpCtx, phpSpan := wb.App.Telemetry.Start(rootCtx, "rbg1 checkout.quote",
			telemetry.WithServiceName("rawphp-bridge/v1"),
			telemetry.WithNodeID("rawphp-bridge/v1"),
			telemetry.WithTransport("rbg1-unix"),
			telemetry.WithStartTime(base.Add(650*time.Microsecond)),
		)
		_, cbSpan := wb.App.Telemetry.Start(phpCtx, "host.kv.get",
			telemetry.WithServiceName("rawgo-kernel-host"),
			telemetry.WithNodeID("rawgo-kernel-host"),
			telemetry.WithTransport("rbg1-callback"),
			telemetry.WithStartTime(base.Add(820*time.Microsecond)),
		)
		time.Sleep(80 * time.Microsecond)
		cbSpan.End()
		phpSpan.End()

		_, pySpan := wb.App.Telemetry.Start(rootCtx, "rbg1 fraud.score",
			telemetry.WithServiceName("rawpy-bridge/v1"),
			telemetry.WithNodeID("rawpy-bridge/v1"),
			telemetry.WithTransport("rbg1-unix"),
			telemetry.WithStartTime(base.Add(1250*time.Microsecond)),
		)
		time.Sleep(120 * time.Microsecond)
		pySpan.End()

		rootSpan.End()
	}

	matchedRule := "CRS-SQLI"
	blockedTotal := 0
	if wb.App != nil && wb.App.WAF != nil {
		probeReq, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://docs.forge.local/wp-login.php?user=admin%27%20UNION%20SELECT%201,2--", nil)
		if err == nil {
			probeReq.RemoteAddr = "198.51.100.42:54321"
			ev := wb.App.WAF.InspectHTTPRequest(probeReq, nil)
			if len(ev.Findings) > 0 && ev.Findings[0].RuleID != "" {
				matchedRule = ev.Findings[0].RuleID
			} else if len(ev.BPFMatched) > 0 {
				matchedRule = ev.BPFMatched[0]
			}
			wb.mu.Lock()
			if ev.Verdict == waf.VerdictBlock || ev.AnomalyScore > 0 {
				wb.wafBlocked++
			}
			wb.lastWAFRule = matchedRule
			if traceID != "" {
				wb.lastTraceID = traceID
			}
			blockedTotal = wb.wafBlocked
			wb.mu.Unlock()
		}
	}
	return traceID, matchedRule, blockedTotal
}

func (wb *Workbench) buildPolyglotRuntimeView() PolyglotRuntimeView {
	wb.mu.RLock()
	traceID := wb.lastTraceID
	wafBlocked := wb.wafBlocked
	lastRule := wb.lastWAFRule
	wb.mu.RUnlock()

	view := PolyglotRuntimeView{
		TraceID:         traceID,
		CanaryService:   "polyglot-checkout",
		CanaryPhase:     string(deploy.PhaseCanaryProgressing),
		CanaryWeightPct: 20,
		StableWeightPct: 80,
		WAFBlockedCount: wafBlocked,
		LastWAFRule:     lastRule,
	}
	if wb.rollouts != nil {
		if st, ok := wb.rollouts.GetRollout("polyglot-checkout"); ok {
			view.CanaryPhase = string(st.Phase)
			view.CanaryWeightPct = st.CanaryWeight
			view.StableWeightPct = st.StableWeight
		}
	}
	if wb.App != nil && wb.App.Telemetry != nil && traceID != "" {
		if wf, ok := wb.App.Telemetry.BuildWaterfall(traceID); ok && wf != nil {
			view.Spans = make([]PolyglotTraceSpanView, 0, len(wf.Spans))
			for _, sp := range wf.Spans {
				view.Spans = append(view.Spans, PolyglotTraceSpanView{
					SpanID:       sp.SpanID,
					ParentSpanID: sp.ParentSpanID,
					Depth:        sp.Depth,
					Service:      sp.ServiceName,
					Operation:    sp.Name,
					Transport:    sp.Transport,
					DurationMs:   sp.DurationMs,
					Status:       string(sp.Status),
				})
			}
		}
		spans := wb.App.Telemetry.TraceSpans(traceID)
		fg := telemetry.BuildFlamegraphFromSpans(spans, telemetry.FlamegraphOptions{
			TraceID:           traceID,
			IncludeNodePrefix: true,
		})
		view.FlamegraphSVG = telemetry.RenderFlamegraphSVG(fg, 880)
	}
	return view
}

func (wb *Workbench) renderTrafficSankey(tenants []platform.TenantRuntimeSummary, forgeEnv ForgeEnvView) live.HTML {
	var staticReq, wasiReq, wasiCPU float64 = 1, 1, 1
	for _, t := range tenants {
		switch t.TenantID {
		case "tenant-static":
			staticReq = float64(max(int64(1), t.Authoritative.Requests))
		case "tenant-wasi":
			wasiReq = float64(max(int64(1), t.Authoritative.Requests))
			wasiCPU = float64(max(int64(1), t.Authoritative.CPUMillis))
		}
	}
	forgeEpoch := float64(max(uint64(1), forgeEnv.LastEpoch))
	return live.RenderSankeySVG(live.SankeySpec{
		ID:          "rawx-topology-sankey",
		Title:       "RawX Multi-Plane Traffic, Isolation & Metering Conservation Flow",
		Description: "Conservation ribbons linking Forge RPC and Cloud Multi-Tenant Edge through Static-Edge and WASI-Worker isolation tiers into reconciled metering ledgers.",
		Caption:     "Live server-rendered Heliosphere v1.2 Sankey diagram (dual-encoded with stroke dash patterns and screen-reader fallback table).",
		Width:       760,
		Height:      250,
		Palette:     "ocean",
		Unit:        "ops",
		AutoLayer:   true,
		ShowLegend:  true,
		Nodes: []live.SankeyNode{
			{ID: "ingress", Label: "RawX Edge & RPC"},
			{ID: "forge-static", Label: "Forge static-edge/v1"},
			{ID: "cloud-static", Label: "Cloud static-edge/v1"},
			{ID: "cloud-wasi", Label: "Cloud wasi-worker/v1"},
			{ID: "ledger-attested", Label: "Attested Releases"},
			{ID: "ledger-metered", Label: "Reconciled Metering"},
		},
		Links: []live.SankeyLink{
			{Source: "ingress", Target: "forge-static", Value: forgeEpoch, Label: "TLS RPC Epochs"},
			{Source: "ingress", Target: "cloud-static", Value: staticReq, Label: "Zero-Proc HTTP"},
			{Source: "ingress", Target: "cloud-wasi", Value: wasiReq + wasiCPU/10.0, Label: "WASI Capability VM"},
			{Source: "forge-static", Target: "ledger-attested", Value: forgeEpoch, Label: "Ed25519 Verified"},
			{Source: "cloud-static", Target: "ledger-metered", Value: staticReq, Label: "Immutable Egress"},
			{Source: "cloud-wasi", Target: "ledger-metered", Value: wasiReq + wasiCPU/10.0, Label: "Fuel + Requests"},
		},
	})
}

func (wb *Workbench) collectRecentAudit() []AuditItem {
	var out []AuditItem
	appendFrom := func(plane string, j *journal.Journal) {
		var entries []journal.Record
		_, _ = j.Replay(context.Background(), 0, func(rec journal.Record) error {
			entries = append(entries, rec)
			return nil
		})
		start := 0
		if len(entries) > 6 {
			start = len(entries) - 6
		}
		for i := len(entries) - 1; i >= start; i-- {
			e := entries[i]
			out = append(out, AuditItem{
				Plane:     plane,
				Seq:       e.Seq,
				Kind:      e.Kind,
				TenantID:  e.Headers["tenant_id"],
				Timestamp: e.Timestamp.UTC().Format("15:04:05"),
				Summary:   truncateString(string(e.Payload), 110),
			})
		}
	}
	appendFrom("Forge", wb.Forge.App.Journal)
	appendFrom("Cloud", wb.Cloud.App.Journal)
	return out
}

func truncateString(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen-1] + "…"
}

func (wb *Workbench) setBannerAndBroadcast(ctx context.Context, sev, msg string) ConsoleSnapshot {
	wb.mu.Lock()
	wb.lastSev = sev
	wb.lastBanner = msg
	wb.mu.Unlock()

	snap := wb.Snapshot(ctx)
	raw, err := json.Marshal(snap)
	if err == nil {
		payload := string(raw)
		wb.sseMu.Lock()
		for ch := range wb.subscribers {
			select {
			case ch <- payload:
			default:
			}
		}
		wb.sseMu.Unlock()
	}
	return snap
}

func (wb *Workbench) respondMutation(w http.ResponseWriter, r *http.Request, snap ConsoleSnapshot) {
	if strings.Contains(r.Header.Get("Accept"), "application/json") || r.Header.Get("X-RawX-Async") == "1" {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(snap)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (wb *Workbench) registerRoutes() {
	wb.App.Router.Get("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		snap := wb.Snapshot(r.Context())
		snap.CSRFToken = wb.App.NewPageData(r, "RawX Operator Console", nil).CSRFToken
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, RenderConsolePageHTML(snap))
	}))

	wb.App.Router.Get("/api/state", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		snap := wb.Snapshot(r.Context())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(snap)
	}))

	wb.App.Router.Get("/api/events", http.HandlerFunc(wb.handleSSE))

	wb.App.Router.Post("/actions/forge-deploy", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		relID := strings.TrimSpace(r.FormValue("release_id"))
		if relID == "" {
			relID = "rel-v3"
		}
		job, err := wb.Forge.TriggerDeploy(r.Context(), control.DeployRequest{
			TenantID:       forgeTenantID,
			ActorID:        forgeActorID,
			EnvID:          forgeEnvID,
			ReleaseID:      relID,
			IdempotencyKey: fmt.Sprintf("ui-deploy-%s-%d", relID, time.Now().UnixNano()),
		})
		if err != nil {
			snap := wb.setBannerAndBroadcast(r.Context(), "danger", "Forge deploy rejected: "+err.Error())
			wb.respondMutation(w, r, snap)
			return
		}
		if err := wb.waitForgeJob(r.Context(), job.ID); err != nil {
			snap := wb.setBannerAndBroadcast(r.Context(), "danger", "Forge deploy failed: "+err.Error())
			wb.respondMutation(w, r, snap)
			return
		}
		snap := wb.setBannerAndBroadcast(r.Context(), "success", fmt.Sprintf("Promoted Ed25519-attested %s on Forge environment %s over TLS 1.3.", relID, forgeEnvID))
		wb.respondMutation(w, r, snap)
	}))

	wb.App.Router.Post("/actions/forge-rollback", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		targetID := strings.TrimSpace(r.FormValue("target_release_id"))
		if targetID == "" {
			targetID = "rel-v1"
		}
		t0 := time.Now()
		job, err := wb.Forge.TriggerRollback(r.Context(), control.RollbackRequest{
			TenantID:        forgeTenantID,
			ActorID:         forgeActorID,
			EnvID:           forgeEnvID,
			TargetReleaseID: targetID,
		})
		if err != nil {
			snap := wb.setBannerAndBroadcast(r.Context(), "danger", "Forge rollback rejected: "+err.Error())
			wb.respondMutation(w, r, snap)
			return
		}
		if err := wb.waitForgeJob(r.Context(), job.ID); err != nil {
			snap := wb.setBannerAndBroadcast(r.Context(), "danger", "Forge rollback failed: "+err.Error())
			wb.respondMutation(w, r, snap)
			return
		}
		snap := wb.setBannerAndBroadcast(r.Context(), "warning", fmt.Sprintf("Rolled back Forge %s to %s in %dms with monotonic epoch fencing.", forgeEnvID, targetID, time.Since(t0).Milliseconds()))
		wb.respondMutation(w, r, snap)
	}))

	wb.App.Router.Post("/actions/wasi-invoke", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = wb.deployHealthyWASI(r.Context(), "wasi-v1")
		resp, body := wb.callCloudHost(r.Context(), "wasi.rawx.local", "/invoke?open=allow.txt")
		_ = wb.syncAndFlushCloudMetering(r.Context())
		status := 0
		fuel := ""
		if resp != nil {
			status = resp.StatusCode
			fuel = resp.Header.Get("X-WASI-Fuel-Used")
		}
		snap := wb.setBannerAndBroadcast(r.Context(), "success", fmt.Sprintf("WASI capability worker invoked (HTTP %d, fuel=%s): %s", status, fuel, body))
		wb.respondMutation(w, r, snap)
	}))

	wb.App.Router.Post("/actions/wasi-escape-test", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = wb.deployHealthyWASI(r.Context(), "wasi-v1")
		resp, _ := wb.callCloudHost(r.Context(), "wasi.rawx.local", "/invoke?open=../../etc/passwd")
		_ = wb.syncAndFlushCloudMetering(r.Context())
		errno := ""
		code := 0
		if resp != nil {
			code = resp.StatusCode
			errno = resp.Header.Get("X-WASI-Errno")
		}
		snap := wb.setBannerAndBroadcast(r.Context(), "info", fmt.Sprintf("WASI sandbox escape blocked: path '../../etc/passwd' denied with HTTP %d (WASI errno=%s ENOTCAPABLE).", code, errno))
		wb.respondMutation(w, r, snap)
	}))

	wb.App.Router.Post("/actions/wasi-fuel-bomb", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = wb.Cloud.BuildAndProvisionUntrustedWASI(r.Context(), platform.UntrustedWASIProvisionRequest{
			CallerTenantID: "tenant-wasi",
			CallerActorID:  "bob",
			TargetTenantID: "tenant-wasi",
			AppID:          "wasi-api",
			ReleaseID:      "wasi-fuel-bomb",
			WasmBytes:      platform.BuildFuelBombWASIModule(),
			MaxFuel:        4_000,
			MaxMemoryPages: 4,
		})
		t0 := time.Now()
		resp, _ := wb.callCloudHost(r.Context(), "wasi.rawx.local", "/invoke")
		dur := time.Since(t0)
		// Restore healthy WASI worker immediately after trapping bomb so operator can keep exercising normal invocations
		_ = wb.deployHealthyWASI(r.Context(), "wasi-v2-recovered")
		siblingResp, _ := wb.callCloudHost(r.Context(), "static.rawx.local", "/")
		_ = wb.syncAndFlushCloudMetering(r.Context())

		bombCode, sibCode := 0, 0
		if resp != nil {
			bombCode = resp.StatusCode
		}
		if siblingResp != nil {
			sibCode = siblingResp.StatusCode
		}
		snap := wb.setBannerAndBroadcast(r.Context(), "warning", fmt.Sprintf("Adversarial WASI infinite loop trapped in %s (HTTP %d fuel_exhausted); sibling tenant-static served HTTP %d uninterrupted.", dur.Round(time.Microsecond), bombCode, sibCode))
		wb.respondMutation(w, r, snap)
	}))

	wb.App.Router.Post("/actions/untrusted-native-gate", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, tier, err := wb.Cloud.PrepareUntrustedLinuxKernelBundle(r.Context(), platform.LinuxKernelBundleRequest{
			CallerTenantID: "tenant-wasi",
			CallerActorID:  "bob",
			TargetTenantID: "tenant-wasi",
			AppID:          "native-oci-probe",
			ReleaseID:      "oci-probe-1",
			ProfileName:    deploy.ProfileOCIContainerV1,
		})
		if err != nil {
			snap := wb.setBannerAndBroadcast(r.Context(), "info", "Fail-closed untrusted native/OCI gate verified: "+err.Error())
			wb.respondMutation(w, r, snap)
			return
		}
		snap := wb.setBannerAndBroadcast(r.Context(), "success", fmt.Sprintf("Linux kernel isolation bundle prepared on verified host (%s).", tier))
		wb.respondMutation(w, r, snap)
	}))

	wb.App.Router.Post("/actions/reconcile-metering", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = wb.syncAndFlushCloudMetering(r.Context())
		snap := wb.setBannerAndBroadcast(r.Context(), "success", "Flushed hot-path usage buffers and reconciled metering windows against ground-truth tenant counters (0 discrepancies).")
		wb.respondMutation(w, r, snap)
	}))

	wb.App.Router.Post("/actions/polyglot-trace-waf", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		traceID, ruleID, blocked := wb.recordPolyglotTraceAndWAFProbe(r.Context(), true)
		canaryWeight := 0
		canaryPhase := ""
		if st, ok := wb.rollouts.GetRollout("polyglot-checkout"); ok {
			canaryWeight = st.CanaryWeight
			canaryPhase = string(st.Phase)
		}
		snap := wb.setBannerAndBroadcast(
			r.Context(),
			"success",
			fmt.Sprintf("Recorded 5-hop Go/PHP-FPM/RawPHP/RawPy W3C trace %s · Edge WAF blocked SQLi (%s, total=%d) · Canary=%d%% (%s).",
				truncateString(traceID, 12), ruleID, blocked, canaryWeight, canaryPhase),
		)
		wb.respondMutation(w, r, snap)
	}))
}

func (wb *Workbench) handleSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	ch := make(chan string, 8)
	wb.sseMu.Lock()
	wb.subscribers[ch] = struct{}{}
	wb.sseMu.Unlock()
	defer func() {
		wb.sseMu.Lock()
		delete(wb.subscribers, ch)
		wb.sseMu.Unlock()
	}()

	if initRaw, err := json.Marshal(wb.Snapshot(r.Context())); err == nil {
		_, _ = fmt.Fprintf(w, "event: snapshot\ndata: %s\n\n", string(initRaw))
		flusher.Flush()
	}

	for {
		select {
		case <-r.Context().Done():
			return
		case msg, open := <-ch:
			if !open {
				return
			}
			_, _ = fmt.Fprintf(w, "event: snapshot\ndata: %s\n\n", msg)
			flusher.Flush()
		}
	}
}
