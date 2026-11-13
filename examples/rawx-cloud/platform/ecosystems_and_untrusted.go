package platform

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/examples/rawx-cloud/metering"
	"github.com/ericsonweah/rawgo/primitives/deploy"
	"github.com/ericsonweah/rawgo/primitives/wasi"
	"github.com/ericsonweah/rawgo/primitives/wasm"
)

// TenantRuntimeSummary describes a tenant's active deployment profile, isolation boundary, and authoritative usage.
type TenantRuntimeSummary struct {
	TenantID        string                         `json:"tenant_id"`
	Domain          string                         `json:"domain"`
	ActiveAppID     string                         `json:"active_app_id"`
	ActiveReleaseID string                         `json:"active_release_id"`
	ActiveProfile   string                         `json:"active_profile"`
	IsolationTier   deploy.IsolationTier           `json:"isolation_tier"`
	ActiveProcName  string                         `json:"active_proc_name,omitempty"`
	TornDown        bool                           `json:"torn_down"`
	Authoritative   metering.AuthoritativeSnapshot `json:"authoritative"`
}

// InspectTenantRuntime returns a snapshot of tenantID's active ecosystem runtime and usage counters.
func (c *Cloud) InspectTenantRuntime(ctx context.Context, tenantID string) (TenantRuntimeSummary, error) {
	c.mu.RLock()
	tr, ok := c.tenants[strings.TrimSpace(tenantID)]
	if !ok || tr == nil {
		c.mu.RUnlock()
		return TenantRuntimeSummary{}, fmt.Errorf("cloud: unknown tenant %q", tenantID)
	}
	summary := TenantRuntimeSummary{
		TenantID:        tr.TenantID,
		Domain:          tr.Domain,
		ActiveAppID:     tr.ActiveAppID,
		ActiveReleaseID: tr.ActiveReleaseID,
		ActiveProfile:   tr.ActiveProfile,
		IsolationTier:   tr.ActiveIsolation,
		ActiveProcName:  tr.ActiveProcName,
		TornDown:        tr.TornDown,
	}
	c.mu.RUnlock()

	if !summary.TornDown {
		if auth, err := c.AuthoritativeUsage(ctx, summary.TenantID); err == nil {
			summary.Authoritative = auth
		}
	}
	return summary, nil
}

// ListTenantRuntimeSummaries returns deterministic sorted runtime summaries across registered tenants.
func (c *Cloud) ListTenantRuntimeSummaries(ctx context.Context) []TenantRuntimeSummary {
	c.mu.RLock()
	ids := make([]string, 0, len(c.tenants))
	for id := range c.tenants {
		ids = append(ids, id)
	}
	c.mu.RUnlock()
	sort.Strings(ids)

	out := make([]TenantRuntimeSummary, 0, len(ids))
	for _, id := range ids {
		if s, err := c.InspectTenantRuntime(ctx, id); err == nil {
			out = append(out, s)
		}
	}
	return out
}

// ============================================================================
// 1. Static-Edge/v1 Zero-Process Immutable Asset Provisioning
// ============================================================================

// StaticEdgeProvisionRequest deploys a static-edge/v1 bundle for a tenant.
type StaticEdgeProvisionRequest struct {
	CallerTenantID string
	CallerActorID  string
	TargetTenantID string
	AppID          string
	ReleaseID      string
	TrustTier      string
	Files          map[string][]byte // e.g. "public/index.html", "public/app.9f8e7d6c.js"
	SPAFallback    string            // e.g. "index.html"
}

// StaticEdgeProvisionResult reports the staged OCI manifest digest, W3C SRI manifest, and active isolation tier.
type StaticEdgeProvisionResult struct {
	TenantID       string               `json:"tenant_id"`
	AppID          string               `json:"app_id"`
	ReleaseID      string               `json:"release_id"`
	Profile        string               `json:"profile"`
	IsolationTier  deploy.IsolationTier `json:"isolation_tier"`
	ManifestDigest string               `json:"manifest_digest"`
	SRIManifest    map[string]string    `json:"sri_manifest"`
}

// ProvisionStaticEdge validates static-edge/v1, computes W3C Subresource Integrity digests,
// stages the immutable OCI bundle in the tenant's quota-bounded LayerStore, and activates
// zero-process edge serving via deploy.NewStaticReleaseHandler.
func (c *Cloud) ProvisionStaticEdge(ctx context.Context, req StaticEdgeProvisionRequest) (StaticEdgeProvisionResult, error) {
	if err := c.authorizeTenant(ctx, req.CallerTenantID, req.CallerActorID, req.TargetTenantID, "cloud:deploy"); err != nil {
		return StaticEdgeProvisionResult{}, err
	}
	tr, err := c.getTenant(req.TargetTenantID)
	if err != nil {
		return StaticEdgeProvisionResult{}, err
	}
	prof, err := deploy.ResolveProfilePreset(deploy.ProfileStaticEdgeV1)
	if err != nil {
		return StaticEdgeProvisionResult{}, err
	}
	untrusted := strings.EqualFold(strings.TrimSpace(req.TrustTier), TrustTierUntrusted)
	tier, err := deploy.EvaluateUntrustedAdmission(prof, untrusted, deploy.ProbeHostCapabilities(deploy.HostProbeOptions{}))
	if err != nil {
		return StaticEdgeProvisionResult{}, err
	}
	if len(req.Files) == 0 {
		return StaticEdgeProvisionResult{}, errors.New("cloud: static-edge/v1 requires at least one bundle file")
	}

	buildStart := time.Now()
	sri := deploy.BuildSRIManifest(req.Files)
	sriJSON, _ := json.Marshal(sri)

	bundleFiles := make(map[string][]byte, len(req.Files)+1)
	for k, v := range req.Files {
		clean := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(k)), "/")
		if !strings.HasPrefix(clean, "public/") {
			clean = "public/" + clean
		}
		bundleFiles[clean] = v
	}
	bundleFiles["sri-manifest.json"] = sriJSON

	layerDesc, err := tr.LayerStore.BuildLayerFromFiles(bundleFiles, map[string]string{
		"rawx.profile": deploy.ProfileStaticEdgeV1,
	})
	if err != nil {
		return StaticEdgeProvisionResult{}, err
	}
	manifestDesc, _, err := tr.LayerStore.BuildManifest(
		req.AppID+":"+req.ReleaseID,
		deploy.OCIImageConfig{Architecture: runtime.GOARCH, OS: runtime.GOOS, CreatedAt: time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)},
		[]deploy.OCIDescriptor{layerDesc},
		map[string]string{"rawx.profile": deploy.ProfileStaticEdgeV1},
	)
	if err != nil {
		return StaticEdgeProvisionResult{}, err
	}

	rootFS := filepath.Join(c.DataDir, "tenants", req.TargetTenantID, "rootfs", req.AppID+"-"+req.ReleaseID)
	if err := os.MkdirAll(rootFS, 0o700); err != nil {
		return StaticEdgeProvisionResult{}, err
	}
	if _, err := tr.LayerStore.AssembleRootFS(manifestDesc.Digest, rootFS); err != nil {
		return StaticEdgeProvisionResult{}, err
	}

	handler, err := deploy.NewStaticReleaseHandler(rootFS, deploy.StaticEdgeOptions{
		SPAFallback: req.SPAFallback,
	})
	if err != nil {
		return StaticEdgeProvisionResult{}, err
	}

	buildMS := max(int64(1), time.Since(buildStart).Milliseconds())
	if accepted, _ := c.Metering.Record(ctx, metering.UsageEvent{
		EventID:   fmt.Sprintf("build-static-%s-%s-%s", req.TargetTenantID, req.AppID, req.ReleaseID),
		TenantID:  req.TargetTenantID,
		AppID:     req.AppID,
		Unit:      metering.UnitBuildMillis,
		Quantity:  buildMS,
		EventTime: time.Now().UTC(),
	}); accepted {
		tr.gtBuildMillis.Add(buildMS)
	}

	c.mu.Lock()
	prevProc := tr.ActiveProcName
	prevAddr := tr.ActiveHTTPAddr
	tr.ActiveAppID = req.AppID
	tr.ActiveReleaseID = req.ReleaseID
	tr.ActiveProfile = deploy.ProfileStaticEdgeV1
	tr.ActiveIsolation = tier
	tr.ActiveProcName = ""
	tr.ActiveHTTPAddr = ""
	tr.ActiveDirectHandler = handler
	delete(c.internalPorts, prevAddr)
	c.mu.Unlock()

	if prevProc != "" {
		stopCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		_ = c.App.ProcessManager.Stop(stopCtx, prevProc)
		cancel()
	}

	c.appendAudit(ctx, req.TargetTenantID, req.CallerActorID, "", "workload.static_edge_provisioned", map[string]any{
		"app_id":          req.AppID,
		"release_id":      req.ReleaseID,
		"profile":         deploy.ProfileStaticEdgeV1,
		"isolation_tier":  string(tier),
		"manifest_digest": manifestDesc.Digest,
		"sri_files":       len(sri),
	})
	return StaticEdgeProvisionResult{
		TenantID:       req.TargetTenantID,
		AppID:          req.AppID,
		ReleaseID:      req.ReleaseID,
		Profile:        deploy.ProfileStaticEdgeV1,
		IsolationTier:  tier,
		ManifestDigest: manifestDesc.Digest,
		SRIManifest:    sri,
	}, nil
}

// ============================================================================
// 2. Untrusted WASI-Worker/v1 Build Verification & Capability-VM Execution
// ============================================================================

// UntrustedWASIProvisionRequest builds, verifies, and deploys an untrusted wasi-worker/v1 edge workload.
type UntrustedWASIProvisionRequest struct {
	CallerTenantID string
	CallerActorID  string
	TargetTenantID string
	AppID          string
	ReleaseID      string
	WasmBytes      []byte
	AssetFiles     map[string][]byte // Mounted read-only at /assets (FD 3)
	MaxFuel        uint64            // Defaults to 150,000 instructions per request
	MaxMemoryPages uint32            // Defaults to 16 pages (1 MiB linear memory cap)
}

// UntrustedWASIProvisionResult reports the verified Wasm module identity and active capability sandbox.
type UntrustedWASIProvisionResult struct {
	TenantID       string               `json:"tenant_id"`
	AppID          string               `json:"app_id"`
	ReleaseID      string               `json:"release_id"`
	Profile        string               `json:"profile"`
	IsolationTier  deploy.IsolationTier `json:"isolation_tier"`
	WasmSHA256     string               `json:"wasm_sha256"`
	ManifestDigest string               `json:"manifest_digest"`
	MaxFuel        uint64               `json:"max_fuel"`
	MaxMemoryPages uint32               `json:"max_memory_pages"`
}

// BuildAndProvisionUntrustedWASI validates untrusted WebAssembly bytecode against a strict WASI
// capability allowlist, stages it in the tenant's LayerStore, and serves live HTTP traffic inside
// per-request memory-isolated, fuel-bounded wasm.Instance + wasi.Sandbox sandboxes.
func (c *Cloud) BuildAndProvisionUntrustedWASI(ctx context.Context, req UntrustedWASIProvisionRequest) (UntrustedWASIProvisionResult, error) {
	if err := c.authorizeTenant(ctx, req.CallerTenantID, req.CallerActorID, req.TargetTenantID, "cloud:deploy"); err != nil {
		return UntrustedWASIProvisionResult{}, err
	}
	tr, err := c.getTenant(req.TargetTenantID)
	if err != nil {
		return UntrustedWASIProvisionResult{}, err
	}
	prof, err := deploy.ResolveProfilePreset(deploy.ProfileWASIWorkerV1)
	if err != nil {
		return UntrustedWASIProvisionResult{}, err
	}
	tier, err := deploy.EvaluateUntrustedAdmission(prof, true, deploy.ProbeHostCapabilities(deploy.HostProbeOptions{}))
	if err != nil {
		return UntrustedWASIProvisionResult{}, err
	}

	maxFuel := req.MaxFuel
	if maxFuel == 0 {
		maxFuel = 150_000
	}
	maxPages := req.MaxMemoryPages
	if maxPages == 0 {
		maxPages = 16
	}

	buildStart := time.Now()
	mod, err := wasm.ParseModule(req.WasmBytes)
	if err != nil {
		return UntrustedWASIProvisionResult{}, fmt.Errorf("untrusted wasi build parse failed: %w", err)
	}
	if exp, ok := mod.Exports["handle"]; !ok || exp.Kind != wasm.ExportFunc {
		return UntrustedWASIProvisionResult{}, fmt.Errorf("%w: wasi-worker/v1 requires exported function \"handle\"", wasm.ErrExportNotFound)
	}

	// Strict untrusted capability gate: reject any import outside the audited WASI preview1 subset!
	allowedWASIImports := map[string]bool{
		"fd_write":        true,
		"clock_time_get":  true,
		"path_open_probe": true,
	}
	for _, imp := range mod.Imports {
		if imp.Module != "wasi_snapshot_preview1" || !allowedWASIImports[imp.Name] {
			c.appendAudit(ctx, req.TargetTenantID, req.CallerActorID, "", "workload.wasi_capability_rejected", map[string]any{
				"app_id":    req.AppID,
				"import":    imp.Module + "." + imp.Name,
				"wasm_hash": mod.SHA256,
			})
			return UntrustedWASIProvisionResult{}, fmt.Errorf("%w: untrusted WASI module imports forbidden host capability %s.%s",
				wasm.ErrCapabilityDenied, imp.Module, imp.Name)
		}
	}

	// Smoke-instantiate at build time to reject oversized memory pages or out-of-bounds data segments before cutover.
	smokeSB := newTenantWASISandbox(req.TargetTenantID, req.ReleaseID, req.AssetFiles)
	if _, err := wasm.Instantiate(mod, buildWASISandboxConfig(maxFuel, maxPages, smokeSB)); err != nil {
		return UntrustedWASIProvisionResult{}, fmt.Errorf("untrusted wasi smoke instantiation failed: %w", err)
	}

	layerDesc, err := tr.LayerStore.BuildLayerFromFiles(map[string][]byte{
		"bin/worker.wasm": req.WasmBytes,
	}, map[string]string{"rawx.profile": deploy.ProfileWASIWorkerV1, "wasm.sha256": mod.SHA256})
	if err != nil {
		return UntrustedWASIProvisionResult{}, err
	}
	manifestDesc, _, err := tr.LayerStore.BuildManifest(
		req.AppID+":"+req.ReleaseID,
		deploy.OCIImageConfig{Architecture: "wasm32", OS: "wasi", Entrypoint: []string{"bin/worker.wasm"}, CreatedAt: time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)},
		[]deploy.OCIDescriptor{layerDesc},
		map[string]string{"rawx.profile": deploy.ProfileWASIWorkerV1},
	)
	if err != nil {
		return UntrustedWASIProvisionResult{}, err
	}

	buildMS := max(int64(1), time.Since(buildStart).Milliseconds())
	if accepted, _ := c.Metering.Record(ctx, metering.UsageEvent{
		EventID:   fmt.Sprintf("build-wasi-%s-%s-%s", req.TargetTenantID, req.AppID, req.ReleaseID),
		TenantID:  req.TargetTenantID,
		AppID:     req.AppID,
		Unit:      metering.UnitBuildMillis,
		Quantity:  buildMS,
		EventTime: time.Now().UTC(),
	}); accepted {
		tr.gtBuildMillis.Add(buildMS)
	}

	assetsCopy := make(map[string][]byte, len(req.AssetFiles))
	for k, v := range req.AssetFiles {
		assetsCopy[k] = append([]byte(nil), v...)
	}

	wasiHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/_wasi/health" || r.URL.Path == "/healthz" {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("X-RawX-Profile", deploy.ProfileWASIWorkerV1)
			w.Header().Set("X-RawX-Isolation", string(tier))
			_, _ = fmt.Fprintf(w, `{"ok":true,"tenant_id":%q,"release_id":%q,"profile":%q}`, req.TargetTenantID, req.ReleaseID, deploy.ProfileWASIWorkerV1)
			return
		}

		sb := newTenantWASISandbox(req.TargetTenantID, req.ReleaseID, assetsCopy)
		inst, ierr := wasm.Instantiate(mod, buildWASISandboxConfig(maxFuel, maxPages, sb))
		if ierr != nil {
			http.Error(w, "wasi sandbox init failed", http.StatusInternalServerError)
			return
		}

		var pathPtr, pathLen uint32
		if probeRel := r.URL.Query().Get("open"); probeRel != "" {
			var werr error
			pathPtr, pathLen, werr = inst.WriteBytesAlloc(r.Context(), []byte(probeRel))
			if werr != nil {
				http.Error(w, "wasi memory write failed", http.StatusBadRequest)
				return
			}
		}

		execRes, callErr := inst.Call(r.Context(), "handle", uint64(pathPtr), uint64(pathLen))
		cpuMS := max(int64(1), int64(execRes.FuelConsumed/1000)+1)
		tr.gtCPUMillis.Add(cpuMS)
		seq := c.reqSeq.Add(1)
		_ = c.Metering.BufferHotPath(context.WithoutCancel(r.Context()), metering.UsageEvent{
			EventID:   fmt.Sprintf("wasi-cpu-%s-%d", req.TargetTenantID, seq),
			TenantID:  req.TargetTenantID,
			AppID:     req.AppID,
			Unit:      metering.UnitCPUMillis,
			Quantity:  cpuMS,
			EventTime: time.Now().UTC(),
		})

		w.Header().Set("X-RawX-Profile", deploy.ProfileWASIWorkerV1)
		w.Header().Set("X-RawX-Isolation", string(tier))
		w.Header().Set("X-WASI-Fuel-Used", fmt.Sprintf("%d", execRes.FuelConsumed))

		if errors.Is(callErr, wasm.ErrFuelExhausted) {
			c.appendAudit(r.Context(), req.TargetTenantID, "wasi-vm", "", "workload.wasi_fuel_exhausted", map[string]any{
				"app_id":        req.AppID,
				"release_id":    req.ReleaseID,
				"fuel_consumed": execRes.FuelConsumed,
				"max_fuel":      maxFuel,
			})
			w.Header().Set("X-WASI-Trap", "fuel_exhausted")
			http.Error(w, "wasi worker exceeded instruction fuel budget", http.StatusLoopDetected)
			return
		}
		if callErr != nil {
			w.Header().Set("X-WASI-Trap", "runtime_trap")
			http.Error(w, "wasi execution trapped: "+callErr.Error(), http.StatusBadGateway)
			return
		}

		retCode := uint32(200)
		if len(execRes.Results) > 0 {
			retCode = uint32(execRes.Results[0])
		}
		if retCode == uint32(wasi.ErrnoNotcapable) {
			c.appendAudit(r.Context(), req.TargetTenantID, "wasi-vm", "", "workload.wasi_capability_denied", map[string]any{
				"app_id":     req.AppID,
				"release_id": req.ReleaseID,
				"probe_path": r.URL.Query().Get("open"),
				"wasi_errno": int(wasi.ErrnoNotcapable),
			})
			w.Header().Set("X-WASI-Errno", fmt.Sprintf("%d", wasi.ErrnoNotcapable))
			http.Error(w, "wasi capability denied (ENOTCAPABLE)", http.StatusForbidden)
			return
		}
		if retCode != 0 && retCode != 200 {
			w.Header().Set("X-WASI-Errno", fmt.Sprintf("%d", retCode))
			http.Error(w, fmt.Sprintf("wasi syscall returned errno %d", retCode), http.StatusNotFound)
			return
		}

		outBytes := sb.StdoutBytes()
		if len(outBytes) == 0 && execRes.Stdout != "" {
			outBytes = []byte(execRes.Stdout)
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(outBytes)
	})

	c.mu.Lock()
	prevProc := tr.ActiveProcName
	prevAddr := tr.ActiveHTTPAddr
	tr.ActiveAppID = req.AppID
	tr.ActiveReleaseID = req.ReleaseID
	tr.ActiveProfile = deploy.ProfileWASIWorkerV1
	tr.ActiveIsolation = tier
	tr.ActiveProcName = ""
	tr.ActiveHTTPAddr = ""
	tr.ActiveDirectHandler = wasiHandler
	delete(c.internalPorts, prevAddr)
	c.mu.Unlock()

	if prevProc != "" {
		stopCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		_ = c.App.ProcessManager.Stop(stopCtx, prevProc)
		cancel()
	}

	c.appendAudit(ctx, req.TargetTenantID, req.CallerActorID, "", "workload.untrusted_wasi_provisioned", map[string]any{
		"app_id":           req.AppID,
		"release_id":       req.ReleaseID,
		"profile":          deploy.ProfileWASIWorkerV1,
		"isolation_tier":   string(tier),
		"wasm_sha256":      mod.SHA256,
		"max_fuel":         maxFuel,
		"max_memory_pages": maxPages,
	})

	return UntrustedWASIProvisionResult{
		TenantID:       req.TargetTenantID,
		AppID:          req.AppID,
		ReleaseID:      req.ReleaseID,
		Profile:        deploy.ProfileWASIWorkerV1,
		IsolationTier:  tier,
		WasmSHA256:     mod.SHA256,
		ManifestDigest: manifestDesc.Digest,
		MaxFuel:        maxFuel,
		MaxMemoryPages: maxPages,
	}, nil
}

func newTenantWASISandbox(tenantID, releaseID string, assets map[string][]byte) *wasi.Sandbox {
	initAssets := make(map[string][]byte, len(assets)+1)
	for k, v := range assets {
		initAssets[k] = v
	}
	if _, exists := initAssets["manifest.json"]; !exists {
		initAssets["manifest.json"] = []byte(fmt.Sprintf(`{"tenant_id":%q,"release_id":%q}`, tenantID, releaseID))
	}
	return wasi.NewSandbox(wasi.Config{
		Env: map[string]string{
			"TENANT_ID":  tenantID,
			"RELEASE_ID": releaseID,
			"APP_ENV":    "production",
		},
		Mounts: []wasi.PreopenMount{
			{
				GuestPath:    "/assets",
				Rights:       wasi.RightReadOnly,
				InitialFiles: initAssets,
			},
			{
				GuestPath: "/wasi-state",
				Rights:    wasi.RightAll,
			},
		},
	})
}

func buildWASISandboxConfig(maxFuel uint64, maxPages uint32, sb *wasi.Sandbox) wasm.SandboxConfig {
	return wasm.SandboxConfig{
		MaxFuel:        maxFuel,
		MaxMemoryPages: maxPages,
		AllowLog:       false,
		AllowKV:        false,
		AllowHTTP:      false,
		CustomImports: map[string]map[string]wasm.HostFunc{
			"wasi_snapshot_preview1": {
				"fd_write": func(_ context.Context, vm *wasm.Instance, args []uint64) ([]uint64, error) {
					if len(args) < 4 {
						return nil, wasm.ErrMalformedModule
					}
					fd := uint32(args[0])
					iovsPtr := uint32(args[1])
					iovsLen := uint32(args[2])
					nwrittenPtr := uint32(args[3])
					var combined bytes.Buffer
					for i := uint32(0); i < iovsLen; i++ {
						iovBytes, err := vm.ReadMemory(iovsPtr+i*8, 8)
						if err != nil {
							return nil, err
						}
						bufPtr := binary.LittleEndian.Uint32(iovBytes[0:4])
						bufLen := binary.LittleEndian.Uint32(iovBytes[4:8])
						chunk, err := vm.ReadMemory(bufPtr, bufLen)
						if err != nil {
							return nil, err
						}
						combined.Write(chunk)
					}
					n, errno := sb.FDWrite(fd, combined.Bytes())
					if errno != wasi.ErrnoSuccess {
						return []uint64{uint64(errno)}, nil
					}
					var nw [4]byte
					binary.LittleEndian.PutUint32(nw[:], uint32(n))
					if err := vm.WriteMemory(nwrittenPtr, nw[:]); err != nil {
						return nil, err
					}
					return []uint64{0}, nil
				},
				"path_open_probe": func(_ context.Context, vm *wasm.Instance, args []uint64) ([]uint64, error) {
					if len(args) < 3 {
						return nil, wasm.ErrMalformedModule
					}
					dirFD := uint32(args[0])
					pathPtr := uint32(args[1])
					pathLen := uint32(args[2])
					rawPath, err := vm.ReadMemory(pathPtr, pathLen)
					if err != nil {
						return []uint64{uint64(wasi.ErrnoFault)}, nil
					}
					openedFD, errno := sb.PathOpen(dirFD, string(rawPath), wasi.RightFDRead, false)
					if errno == wasi.ErrnoSuccess {
						_ = sb.FDClose(openedFD)
					}
					return []uint64{uint64(errno)}, nil
				},
			},
		},
	}
}

// ============================================================================
// 3. Linux Kernel Isolation Bundle Preparation (OCI 1.1.0 / cgroupv2 / Firecracker)
// ============================================================================

// LinuxKernelBundleRequest requests admission evaluation and Linux OCI/microVM bundle materialization
// for an untrusted native or container workload.
type LinuxKernelBundleRequest struct {
	CallerTenantID  string
	CallerActorID   string
	TargetTenantID  string
	AppID           string
	ReleaseID       string
	ProfileName     string // e.g. "rawgo-service/v1", "node-ssr/v1", "php-web/v1", "oci-container/v1"
	HostProbe       deploy.HostProbeOptions
	CgroupRoot      string
	CgroupLimits    deploy.CgroupV2Limits
	KernelImagePath string
	RootFSImagePath string
	VsockCID        uint32
}

// IsolationBundlePaths records the materialized OCI and Firecracker configuration files on disk.
type IsolationBundlePaths struct {
	BundleDir             string `json:"bundle_dir"`
	OCIConfigPath         string `json:"oci_config_path,omitempty"`
	FirecrackerConfigPath string `json:"firecracker_config_path,omitempty"`
	FirecrackerJailerPath string `json:"firecracker_jailer_path,omitempty"`
}

// PrepareUntrustedLinuxKernelBundle enforces fail-closed untrusted kernel isolation admission:
// on hosts lacking Linux OCI+cgroupv2+seccomp or KVM Firecracker (such as darwin/amd64), it rejects
// admission with ErrUntrustedWorkloadBlocked; on verified Linux OCI/KVM hosts, it generates and writes
// the complete OCI 1.1.0 config.json, seccomp-BPF allowlist, cgroupv2 slice, and Firecracker microVM spec.
func (c *Cloud) PrepareUntrustedLinuxKernelBundle(
	ctx context.Context,
	req LinuxKernelBundleRequest,
) (IsolationBundlePaths, deploy.IsolationTier, error) {
	if err := c.authorizeTenant(ctx, req.CallerTenantID, req.CallerActorID, req.TargetTenantID, "cloud:deploy"); err != nil {
		return IsolationBundlePaths{}, "", err
	}
	tr, err := c.getTenant(req.TargetTenantID)
	if err != nil {
		return IsolationBundlePaths{}, "", err
	}
	profName := strings.TrimSpace(req.ProfileName)
	if profName == "" {
		profName = deploy.ProfileOCIContainerV1
	}
	prof, err := deploy.ResolveProfilePreset(profName)
	if err != nil {
		return IsolationBundlePaths{}, "", err
	}

	hostCaps := deploy.ProbeHostCapabilities(req.HostProbe)
	tier, err := deploy.EvaluateUntrustedAdmission(prof, true, hostCaps)
	if err != nil {
		c.appendAudit(ctx, req.TargetTenantID, req.CallerActorID, "", "workload.rejected_untrusted_isolation", map[string]any{
			"app_id":    req.AppID,
			"profile":   prof.Name,
			"host_goos": hostCaps.GOOS,
			"reason":    err.Error(),
		})
		return IsolationBundlePaths{}, "", fmt.Errorf("%w: %w", ErrUntrustedWorkloadBlocked, err)
	}

	bundleDir := filepath.Join(c.DataDir, "tenants", req.TargetTenantID, "isolation_bundles", req.AppID+"-"+req.ReleaseID)
	rootFSDir := filepath.Join(bundleDir, "rootfs")
	if err := os.MkdirAll(rootFSDir, 0o755); err != nil {
		return IsolationBundlePaths{}, "", err
	}

	limits := req.CgroupLimits
	if limits.MemoryMaxBytes <= 0 {
		limits = deploy.DefaultUntrustedCgroupV2Limits()
	}
	sliceRel := filepath.ToSlash(filepath.Join("rawx.slice", req.TargetTenantID, req.AppID+"-"+req.ReleaseID))
	if strings.TrimSpace(req.CgroupRoot) != "" {
		if _, err := deploy.ApplyCgroupV2Limits(req.CgroupRoot, sliceRel, limits, 0); err != nil {
			return IsolationBundlePaths{}, "", err
		}
	}

	sb := deploy.SandboxSpec{
		Name:       req.AppID + "-" + req.ReleaseID,
		RootFSDir:  rootFSDir,
		WorkDir:    "/workspace",
		AllowedEnv: prof.AllowedEnvKeys,
	}
	ociOpts := deploy.OCIBundleOptions{
		TenantID:          req.TargetTenantID,
		CgroupsPath:       "/" + sliceRel,
		HostSubordinateID: 100_000,
		RawEnv: []string{
			"PORT=8080",
			"APP_ENV=production",
			"NODE_ENV=production",
			"DATA_DIR=/workspace/data",
			"PLATFORM_MASTER_SECRET=MUST_NEVER_APPEAR",
		},
		CgroupLimits:     limits,
		WritableDataHost: tr.DataDir,
	}
	ociSpec, err := deploy.BuildLinuxOCIRuntimeSpec(prof, sb, ociOpts)
	if err != nil {
		return IsolationBundlePaths{}, "", err
	}

	var fcCfgPtr *deploy.FirecrackerVMConfig
	var jailerPtr *deploy.FirecrackerJailerSpec
	paths := IsolationBundlePaths{
		BundleDir:     bundleDir,
		OCIConfigPath: filepath.Join(bundleDir, "config.json"),
	}
	if tier == deploy.IsolationFirecrackerMicroVM || req.KernelImagePath != "" {
		kern := req.KernelImagePath
		if kern == "" {
			kern = filepath.Join(bundleDir, "vmlinux.bin")
		}
		img := req.RootFSImagePath
		if img == "" {
			img = filepath.Join(bundleDir, "rootfs.ext4")
		}
		fcCfg, jailer, ferr := deploy.BuildFirecrackerMicroVMSpec(prof, deploy.MicroVMOptions{
			VMID:            req.TargetTenantID + "-" + req.AppID + "-" + req.ReleaseID,
			TenantID:        req.TargetTenantID,
			KernelImagePath: kern,
			RootFSImagePath: img,
			VCPUCount:       1,
			MemSizeMiB:      256,
			GuestCID:        max(uint32(3), req.VsockCID),
			JailerUID:       100_000,
			JailerGID:       100_000,
		})
		if ferr != nil {
			return IsolationBundlePaths{}, "", ferr
		}
		fcCfgPtr = &fcCfg
		jailerPtr = &jailer
		paths.FirecrackerConfigPath = filepath.Join(bundleDir, "vm_config.json")
		paths.FirecrackerJailerPath = filepath.Join(bundleDir, "jailer.json")
	}

	if err := deploy.WriteIsolationBundle(bundleDir, &ociSpec, fcCfgPtr, jailerPtr); err != nil {
		return IsolationBundlePaths{}, "", err
	}

	c.appendAudit(ctx, req.TargetTenantID, req.CallerActorID, "", "workload.kernel_bundle_prepared", map[string]any{
		"app_id":          req.AppID,
		"release_id":      req.ReleaseID,
		"profile":         prof.Name,
		"isolation_tier":  string(tier),
		"oci_config_path": paths.OCIConfigPath,
		"firecracker_cfg": paths.FirecrackerConfigPath,
	})
	return paths, tier, nil
}

// ============================================================================
// 4. Deterministic WASI Edge Guest Bytecode Builders (Zero External Toolchain)
// ============================================================================

// BuildSampleWASIEdgeModule assembles a valid WebAssembly 1.0 + WASI preview1 edge worker (.wasm)
// that optionally probes a relative path inside preopened FD 3 (/assets) via path_open_probe and
// writes payloadJSON to stdout via fd_write, returning 200 on success or WASI errno on violation.
func BuildSampleWASIEdgeModule(payloadJSON string) []byte {
	if strings.TrimSpace(payloadJSON) == "" {
		payloadJSON = `{"ok":true,"runtime":"wasi-worker/v1"}`
	}
	msg := []byte(payloadJSON)
	var iov [8]byte
	binary.LittleEndian.PutUint32(iov[0:4], 256)
	binary.LittleEndian.PutUint32(iov[4:8], uint32(len(msg)))

	mb := wasm.NewModuleBuilder().
		WithMemory(1, 4).
		AddDataSegment(64, iov[:]).
		AddDataSegment(256, msg)

	fdWriteIdx := mb.AddImport(
		"wasi_snapshot_preview1", "fd_write",
		[]wasm.ValType{wasm.ValI32, wasm.ValI32, wasm.ValI32, wasm.ValI32},
		[]wasm.ValType{wasm.ValI32},
	)
	pathOpenIdx := mb.AddImport(
		"wasi_snapshot_preview1", "path_open_probe",
		[]wasm.ValType{wasm.ValI32, wasm.ValI32, wasm.ValI32},
		[]wasm.ValType{wasm.ValI32},
	)

	var code bytes.Buffer
	// if pathLen (local 1) > 0: local 2 = path_open_probe(3, pathPtr, pathLen)
	code.WriteByte(wasm.OpLocalGet)
	code.Write(wasm.EncodeULEB128(1))
	code.WriteByte(wasm.OpI32Const)
	code.Write(wasm.EncodeSLEB128(0))
	code.WriteByte(wasm.OpI32GtU)
	code.WriteByte(wasm.OpIf)
	code.WriteByte(wasm.BlockEmptyType)
	code.WriteByte(wasm.OpI32Const)
	code.Write(wasm.EncodeSLEB128(3)) // FD 3 = /assets preopen
	code.WriteByte(wasm.OpLocalGet)
	code.Write(wasm.EncodeULEB128(0))
	code.WriteByte(wasm.OpLocalGet)
	code.Write(wasm.EncodeULEB128(1))
	code.WriteByte(wasm.OpCall)
	code.Write(wasm.EncodeULEB128(pathOpenIdx))
	code.WriteByte(wasm.OpLocalTee)
	code.Write(wasm.EncodeULEB128(2))
	code.WriteByte(wasm.OpI32Const)
	code.Write(wasm.EncodeSLEB128(0))
	code.WriteByte(wasm.OpI32Ne)
	code.WriteByte(wasm.OpIf)
	code.WriteByte(wasm.BlockEmptyType)
	code.WriteByte(wasm.OpLocalGet)
	code.Write(wasm.EncodeULEB128(2))
	code.WriteByte(wasm.OpReturn)
	code.WriteByte(wasm.OpEnd)
	code.WriteByte(wasm.OpEnd)

	// fd_write(1, 64, 1, 80)
	code.WriteByte(wasm.OpI32Const)
	code.Write(wasm.EncodeSLEB128(1))
	code.WriteByte(wasm.OpI32Const)
	code.Write(wasm.EncodeSLEB128(64))
	code.WriteByte(wasm.OpI32Const)
	code.Write(wasm.EncodeSLEB128(1))
	code.WriteByte(wasm.OpI32Const)
	code.Write(wasm.EncodeSLEB128(80))
	code.WriteByte(wasm.OpCall)
	code.Write(wasm.EncodeULEB128(fdWriteIdx))
	code.WriteByte(wasm.OpDrop)

	// return 200
	code.WriteByte(wasm.OpI32Const)
	code.Write(wasm.EncodeSLEB128(200))
	code.WriteByte(wasm.OpEnd)

	mb.AddFunction(
		"handle",
		[]wasm.ValType{wasm.ValI32, wasm.ValI32},
		[]wasm.ValType{wasm.ValI32},
		[]wasm.ValType{wasm.ValI32},
		code.Bytes(),
	)
	return mb.Build()
}

// BuildFuelBombWASIModule assembles an adversarial untrusted WebAssembly module whose exported
// "handle" enters a tight infinite loop (`loop { br 0 }`), verifying deterministic fuel-budget termination.
func BuildFuelBombWASIModule() []byte {
	mb := wasm.NewModuleBuilder().WithMemory(1, 2)
	var code bytes.Buffer
	code.WriteByte(wasm.OpLoop)
	code.WriteByte(wasm.BlockEmptyType)
	code.WriteByte(wasm.OpBr)
	code.Write(wasm.EncodeULEB128(0))
	code.WriteByte(wasm.OpEnd)
	code.WriteByte(wasm.OpI32Const)
	code.Write(wasm.EncodeSLEB128(200))
	code.WriteByte(wasm.OpEnd)
	mb.AddFunction("handle", []wasm.ValType{wasm.ValI32, wasm.ValI32}, []wasm.ValType{wasm.ValI32}, nil, code.Bytes())
	return mb.Build()
}

// BuildUnauthorizedHostImportWASIModule assembles an untrusted WebAssembly module attempting to
// import a raw host network capability outside the audited WASI preview1 subset.
func BuildUnauthorizedHostImportWASIModule() []byte {
	mb := wasm.NewModuleBuilder().WithMemory(1, 2)
	rawSockIdx := mb.AddImport("host_kernel", "raw_socket", []wasm.ValType{wasm.ValI32}, []wasm.ValType{wasm.ValI32})
	var code bytes.Buffer
	code.WriteByte(wasm.OpI32Const)
	code.Write(wasm.EncodeSLEB128(1))
	code.WriteByte(wasm.OpCall)
	code.Write(wasm.EncodeULEB128(rawSockIdx))
	code.WriteByte(wasm.OpEnd)
	mb.AddFunction("handle", []wasm.ValType{wasm.ValI32, wasm.ValI32}, []wasm.ValType{wasm.ValI32}, nil, code.Bytes())
	return mb.Build()
}
