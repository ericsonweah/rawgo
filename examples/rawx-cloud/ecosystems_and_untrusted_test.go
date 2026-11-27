package rawxcloud_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/examples/rawx-cloud/platform"
	"github.com/ericsonweah/rawgo/primitives/deploy"
	"github.com/ericsonweah/rawgo/primitives/wasm"
)

func TestMultiEcosystemAndUntrustedIsolation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	tmpDir := t.TempDir()
	cloud, err := platform.Open(ctx, platform.Options{
		DataDir:         filepath.Join(tmpDir, "cloud"),
		RateLimitPerSec: 500,
		RateLimitBurst:  100,
	})
	if err != nil {
		t.Fatalf("platform.Open: %v", err)
	}
	defer func() { _ = cloud.Shutdown(context.Background()) }()

	if err := cloud.RegisterTenant(ctx, "tenant-static", "alice", "static.rawx.local", platform.DefaultTenantQuotas()); err != nil {
		t.Fatalf("RegisterTenant static: %v", err)
	}
	if err := cloud.RegisterTenant(ctx, "tenant-wasi", "bob", "wasi.rawx.local", platform.DefaultTenantQuotas()); err != nil {
		t.Fatalf("RegisterTenant wasi: %v", err)
	}

	// 1. Provision static-edge/v1 and verify W3C SRI + immutable cache + ETag 304 + SPA fallback
	staticRes, err := cloud.ProvisionStaticEdge(ctx, platform.StaticEdgeProvisionRequest{
		CallerTenantID: "tenant-static",
		CallerActorID:  "alice",
		TargetTenantID: "tenant-static",
		AppID:          "marketing-ui",
		ReleaseID:      "rel-static-1",
		TrustTier:      platform.TrustTierUntrusted,
		SPAFallback:    "index.html",
		Files: map[string][]byte{
			"public/index.html":        []byte("<!doctype html><title>RawX Static Edge</title><h1>Edge Ready</h1>"),
			"public/app.a1b2c3d4e5.js": []byte("console.log('immutable-bundle');"),
		},
	})
	if err != nil {
		t.Fatalf("ProvisionStaticEdge: %v", err)
	}
	if staticRes.IsolationTier != deploy.IsolationStaticZeroProc {
		t.Fatalf("expected IsolationStaticZeroProc, got %q", staticRes.IsolationTier)
	}
	if !strings.HasPrefix(staticRes.SRIManifest["public/app.a1b2c3d4e5.js"], "sha256-") {
		t.Fatalf("missing W3C SRI digest: %+v", staticRes.SRIManifest)
	}

	httpCli := &http.Client{Timeout: 3 * time.Second}
	doHostGet := func(host, reqPath, ifNoneMatch string) (*http.Response, string) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+cloud.EdgeAddr+reqPath, nil)
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		req.Host = host
		if ifNoneMatch != "" {
			req.Header.Set("If-None-Match", ifNoneMatch)
		}
		resp, err := httpCli.Do(req)
		if err != nil {
			t.Fatalf("GET %s%s: %v", host, reqPath, err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		return resp, string(raw)
	}

	respAsset, assetBody := doHostGet("static.rawx.local", "/app.a1b2c3d4e5.js", "")
	if respAsset.StatusCode != http.StatusOK || !strings.Contains(assetBody, "immutable-bundle") {
		t.Fatalf("unexpected static asset response %d: %q", respAsset.StatusCode, assetBody)
	}
	if cc := respAsset.Header.Get("Cache-Control"); cc != "public, max-age=31536000, immutable" {
		t.Fatalf("expected immutable Cache-Control on fingerprinted asset, got %q", cc)
	}
	etag := respAsset.Header.Get("ETag")
	resp304, _ := doHostGet("static.rawx.local", "/app.a1b2c3d4e5.js", etag)
	if resp304.StatusCode != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified on matching ETag, got %d", resp304.StatusCode)
	}
	respSPA, spaBody := doHostGet("static.rawx.local", "/deployments/overview", "")
	if respSPA.StatusCode != http.StatusOK || !strings.Contains(spaBody, "Edge Ready") {
		t.Fatalf("expected SPA fallback index.html, got %d: %q", respSPA.StatusCode, spaBody)
	}

	// 2. Reject untrusted WASI module importing unauthorized host capabilities
	_, badImportErr := cloud.BuildAndProvisionUntrustedWASI(ctx, platform.UntrustedWASIProvisionRequest{
		CallerTenantID: "tenant-wasi",
		CallerActorID:  "bob",
		TargetTenantID: "tenant-wasi",
		AppID:          "edge-fn",
		ReleaseID:      "rel-bad-cap",
		WasmBytes:      platform.BuildUnauthorizedHostImportWASIModule(),
	})
	if !errors.Is(badImportErr, wasm.ErrCapabilityDenied) {
		t.Fatalf("expected wasm.ErrCapabilityDenied for host_kernel.raw_socket, got %v", badImportErr)
	}

	// 3. Provision valid untrusted WASI worker and prove capability VFS + path-traversal denial
	wasiRes, err := cloud.BuildAndProvisionUntrustedWASI(ctx, platform.UntrustedWASIProvisionRequest{
		CallerTenantID: "tenant-wasi",
		CallerActorID:  "bob",
		TargetTenantID: "tenant-wasi",
		AppID:          "edge-fn",
		ReleaseID:      "rel-wasi-1",
		WasmBytes:      platform.BuildSampleWASIEdgeModule(`{"ok":true,"tenant":"tenant-wasi","profile":"wasi-worker/v1"}`),
		AssetFiles: map[string][]byte{
			"allow.txt": []byte("tenant-scoped-asset"),
		},
		MaxFuel:        50_000,
		MaxMemoryPages: 8,
	})
	if err != nil {
		t.Fatalf("BuildAndProvisionUntrustedWASI: %v", err)
	}
	if wasiRes.IsolationTier != deploy.IsolationWASICapability {
		t.Fatalf("expected IsolationWASICapability, got %q", wasiRes.IsolationTier)
	}

	respOK, okBody := doHostGet("wasi.rawx.local", "/invoke?open=allow.txt", "")
	if respOK.StatusCode != http.StatusOK || !strings.Contains(okBody, `"profile":"wasi-worker/v1"`) {
		t.Fatalf("unexpected WASI 200 response %d: %q", respOK.StatusCode, okBody)
	}
	respEsc, _ := doHostGet("wasi.rawx.local", "/invoke?open=../../etc/passwd", "")
	if respEsc.StatusCode != http.StatusForbidden || respEsc.Header.Get("X-WASI-Errno") != "76" {
		t.Fatalf("expected 403 ENOTCAPABLE (errno 76) on WASI path escape, got status=%d errno=%q",
			respEsc.StatusCode, respEsc.Header.Get("X-WASI-Errno"))
	}

	// 4. Deploy infinite-loop WASI fuel bomb and verify deterministic 508 trap + sibling tenant unaffected
	if _, err := cloud.BuildAndProvisionUntrustedWASI(ctx, platform.UntrustedWASIProvisionRequest{
		CallerTenantID: "tenant-wasi",
		CallerActorID:  "bob",
		TargetTenantID: "tenant-wasi",
		AppID:          "edge-fn",
		ReleaseID:      "rel-wasi-bomb",
		WasmBytes:      platform.BuildFuelBombWASIModule(),
		MaxFuel:        4_000,
		MaxMemoryPages: 4,
	}); err != nil {
		t.Fatalf("BuildAndProvisionUntrustedWASI fuel bomb: %v", err)
	}
	t0 := time.Now()
	respBomb, _ := doHostGet("wasi.rawx.local", "/invoke", "")
	bombDur := time.Since(t0)
	if respBomb.StatusCode != http.StatusLoopDetected || respBomb.Header.Get("X-WASI-Trap") != "fuel_exhausted" {
		t.Fatalf("expected 508 Loop Detected (fuel_exhausted), got %d (%q)", respBomb.StatusCode, respBomb.Header.Get("X-WASI-Trap"))
	}
	if bombDur > 500*time.Millisecond {
		t.Fatalf("fuel bomb took too long to trap: %s", bombDur)
	}
	// Sibling static tenant continues serving cleanly
	respSibling, _ := doHostGet("static.rawx.local", "/", "")
	if respSibling.StatusCode != http.StatusOK {
		t.Fatalf("sibling tenant impacted by WASI fuel bomb: %d", respSibling.StatusCode)
	}

	// 5. Untrusted Linux OCI / Firecracker microVM bundle gating & materialization
	if runtime.GOOS == "darwin" {
		_, _, darwinErr := cloud.PrepareUntrustedLinuxKernelBundle(ctx, platform.LinuxKernelBundleRequest{
			CallerTenantID: "tenant-wasi",
			CallerActorID:  "bob",
			TargetTenantID: "tenant-wasi",
			AppID:          "untrusted-container",
			ReleaseID:      "rel-oci-1",
			ProfileName:    deploy.ProfileOCIContainerV1,
		})
		if !errors.Is(darwinErr, platform.ErrUntrustedWorkloadBlocked) {
			t.Fatalf("expected ErrUntrustedWorkloadBlocked on darwin host for oci-container/v1, got %v", darwinErr)
		}
	}

	// Simulate verified Linux KVM + OCI host capabilities and verify OCI 1.1.0 + seccomp + cgroupv2 + Firecracker specs
	fakeSys := filepath.Join(tmpDir, "fake_linux_sys")
	fakeCg := filepath.Join(fakeSys, "cgroup")
	_ = os.MkdirAll(fakeCg, 0o755)
	_ = os.WriteFile(filepath.Join(fakeCg, "cgroup.controllers"), []byte("cpu io memory pids\n"), 0o644)
	fakeProc := filepath.Join(fakeSys, "proc_status")
	_ = os.WriteFile(fakeProc, []byte("Name:\trawx\nSeccomp:\t2\n"), 0o644)
	fakeCrun := filepath.Join(fakeSys, "crun")
	_ = os.WriteFile(fakeCrun, []byte("#!/bin/sh\n"), 0o755)
	fakeKVM := filepath.Join(fakeSys, "kvm")
	_ = os.WriteFile(fakeKVM, []byte(""), 0o600)
	fakeFC := filepath.Join(fakeSys, "firecracker")
	_ = os.WriteFile(fakeFC, []byte("#!/bin/sh\n"), 0o755)

	paths, tier, err := cloud.PrepareUntrustedLinuxKernelBundle(ctx, platform.LinuxKernelBundleRequest{
		CallerTenantID: "tenant-wasi",
		CallerActorID:  "bob",
		TargetTenantID: "tenant-wasi",
		AppID:          "untrusted-node",
		ReleaseID:      "rel-node-1",
		ProfileName:    deploy.ProfileNodeSSRV1,
		CgroupRoot:     fakeCg,
		VsockCID:       7,
		HostProbe: deploy.HostProbeOptions{
			GOOSOverride:         "linux",
			GOARCHOverride:       "amd64",
			CgroupV2Root:         fakeCg,
			ProcStatusPath:       fakeProc,
			KVMDevicePath:        fakeKVM,
			OCIRuntimeCandidates: []string{fakeCrun},
			FirecrackerBin:       fakeFC,
		},
	})
	if err != nil {
		t.Fatalf("PrepareUntrustedLinuxKernelBundle on verified Linux probe: %v", err)
	}
	if tier != deploy.IsolationFirecrackerMicroVM {
		t.Fatalf("expected IsolationFirecrackerMicroVM when KVM+Firecracker present, got %q", tier)
	}
	ociRaw, err := os.ReadFile(paths.OCIConfigPath)
	if err != nil {
		t.Fatalf("read OCI config.json: %v", err)
	}
	if strings.Contains(string(ociRaw), "PLATFORM_MASTER_SECRET") {
		t.Fatalf("platform master secret leaked into OCI config.json!")
	}
	var ociSpec deploy.OCIRuntimeSpec
	if err := json.Unmarshal(ociRaw, &ociSpec); err != nil {
		t.Fatalf("unmarshal OCI config.json: %v", err)
	}
	if ociSpec.OCIVersion != "1.1.0" || !ociSpec.Root.Readonly || !ociSpec.Process.NoNewPrivileges || ociSpec.Linux.Seccomp.DefaultAction != "SCMP_ACT_ERRNO" {
		t.Fatalf("OCI spec missing hardened invariants: %+v", ociSpec)
	}
	memMaxRaw, err := os.ReadFile(filepath.Join(fakeCg, "rawx.slice", "tenant-wasi", "untrusted-node-rel-node-1", "memory.max"))
	if err != nil || strings.TrimSpace(string(memMaxRaw)) != "268435456" {
		t.Fatalf("unexpected cgroupv2 memory.max: %q (err=%v)", string(memMaxRaw), err)
	}
	if _, err := os.Stat(paths.FirecrackerConfigPath); err != nil {
		t.Fatalf("missing Firecracker vm_config.json: %v", err)
	}

	// Verify polyglot rawpy-bridge/v1 also materializes hardened Firecracker + OCI 1.1.0 isolation bundle on Linux KVM host!
	pyPaths, pyTier, err := cloud.PrepareUntrustedLinuxKernelBundle(ctx, platform.LinuxKernelBundleRequest{
		CallerTenantID: "tenant-wasi",
		CallerActorID:  "bob",
		TargetTenantID: "tenant-wasi",
		AppID:          "untrusted-rawpy",
		ReleaseID:      "rel-rawpy-1",
		ProfileName:    deploy.ProfileRawPyBridgeV1,
		CgroupRoot:     fakeCg,
		VsockCID:       8,
		HostProbe: deploy.HostProbeOptions{
			GOOSOverride:         "linux",
			GOARCHOverride:       "amd64",
			CgroupV2Root:         fakeCg,
			ProcStatusPath:       fakeProc,
			KVMDevicePath:        fakeKVM,
			OCIRuntimeCandidates: []string{fakeCrun},
			FirecrackerBin:       fakeFC,
		},
	})
	if err != nil || pyTier != deploy.IsolationFirecrackerMicroVM {
		t.Fatalf("expected IsolationFirecrackerMicroVM for untrusted rawpy-bridge/v1, got tier=%q err=%v", pyTier, err)
	}
	if _, err := os.Stat(pyPaths.OCIConfigPath); err != nil {
		t.Fatalf("missing OCI config.json for rawpy-bridge/v1: %v", err)
	}

	// Verify metering flush & authoritative reconciliation across both new ecosystems
	for _, tid := range []string{"tenant-static", "tenant-wasi"} {
		if err := cloud.SyncStorageAndComputeMetering(ctx, tid, "sample-1", time.Now().UTC()); err != nil {
			t.Fatalf("SyncStorageAndComputeMetering(%s): %v", tid, err)
		}
	}
	if err := cloud.Metering.Flush(ctx); err != nil {
		t.Fatalf("Metering.Flush: %v", err)
	}
	for _, tid := range []string{"tenant-static", "tenant-wasi"} {
		auth, err := cloud.AuthoritativeUsage(ctx, tid)
		if err != nil {
			t.Fatalf("AuthoritativeUsage(%s): %v", tid, err)
		}
		rep, err := cloud.Metering.Reconcile(ctx, tid, auth)
		if err != nil {
			t.Fatalf("Metering.Reconcile(%s): %v", tid, err)
		}
		if !rep.Matched {
			t.Fatalf("metering drift for %s: %+v", tid, rep)
		}
	}
}
