package deploy

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestBuiltinProfileCatalogAndStaticEdgeHandler(t *testing.T) {
	catalog := BuiltinProfileCatalog()
	if len(catalog) < 9 {
		t.Fatalf("expected at least 9 builtin profiles, got %d", len(catalog))
	}
	for _, p := range catalog {
		if err := p.Validate(); err != nil {
			t.Fatalf("builtin profile %q failed Validate: %v", p.Name, err)
		}
		resolved, err := ResolveProfilePreset(p.Name)
		if err != nil || resolved.Name != p.Name {
			t.Fatalf("ResolveProfilePreset(%q) failed: %v", p.Name, err)
		}
	}
	for _, polyPreset := range []string{ProfileRawPressFCGIV1, ProfileRawPHPBridgeV1, ProfileRawPyBridgeV1} {
		rp, err := ResolveProfilePreset(polyPreset)
		if err != nil {
			t.Fatalf("expected polyglot preset %q in catalog: %v", polyPreset, err)
		}
		if rp.Metadata["bridge_transport"] == "" {
			t.Fatalf("expected bridge_transport metadata on %q", polyPreset)
		}
	}
	if _, err := ResolveProfilePreset("nonexistent/v99"); !errors.Is(err, ErrUnknownProfilePreset) {
		t.Fatalf("expected ErrUnknownProfilePreset, got %v", err)
	}

	tmp := t.TempDir()
	store, err := NewLayerStore(filepath.Join(tmp, "layers"))
	if err != nil {
		t.Fatalf("NewLayerStore: %v", err)
	}
	files := map[string][]byte{
		"public/index.html":            []byte("<!doctype html><title>RawX Static Edge</title><h1>Edge Ready</h1>"),
		"public/assets/app.9a8b7c6d.js": []byte("console.log('immutable');"),
	}
	sri := BuildSRIManifest(files)
	if !strings.HasPrefix(sri["public/assets/app.9a8b7c6d.js"], "sha256-") {
		t.Fatalf("expected sha256 SRI digest, got %v", sri)
	}

	layer, err := store.BuildLayerFromFiles(files, sri)
	if err != nil {
		t.Fatalf("BuildLayerFromFiles: %v", err)
	}
	manifestDesc, _, err := store.BuildManifest("static:v1", OCIImageConfig{Architecture: "amd64", OS: "linux"}, []OCIDescriptor{layer}, nil)
	if err != nil {
		t.Fatalf("BuildManifest: %v", err)
	}
	layout, err := OpenReleaseLayout(filepath.Join(tmp, "site"))
	if err != nil {
		t.Fatalf("OpenReleaseLayout: %v", err)
	}
	prof, _ := ResolveProfilePreset(ProfileStaticEdgeV1)
	rec, err := layout.StageRelease(store, "rel-static-1", manifestDesc.Digest, prof, ArtifactAttestation{ManifestDigest: manifestDesc.Digest}, 1)
	if err != nil {
		t.Fatalf("StageRelease: %v", err)
	}
	if _, err := layout.ActivateRelease(rec.ReleaseID, 1); err != nil {
		t.Fatalf("ActivateRelease: %v", err)
	}

	h, err := NewStaticReleaseHandler(layout.CurrentSymlink(), StaticEdgeOptions{SPAFallback: "index.html"})
	if err != nil {
		t.Fatalf("NewStaticReleaseHandler: %v", err)
	}

	// 1. Root HTML serves with must-revalidate + ETag + 304 conditional GET
	w1 := httptest.NewRecorder()
	h.ServeHTTP(w1, httptest.NewRequest(http.MethodGet, "/", nil))
	if w1.Code != http.StatusOK || !strings.Contains(w1.Body.String(), "Edge Ready") {
		t.Fatalf("unexpected / response: code=%d body=%s", w1.Code, w1.Body.String())
	}
	etag := w1.Header().Get("ETag")
	if etag == "" {
		t.Fatalf("expected ETag on static response")
	}
	req304 := httptest.NewRequest(http.MethodGet, "/", nil)
	req304.Header.Set("If-None-Match", etag)
	w304 := httptest.NewRecorder()
	h.ServeHTTP(w304, req304)
	if w304.Code != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified, got %d", w304.Code)
	}

	// 2. Fingerprinted asset serves with 1-year immutable Cache-Control
	wImm := httptest.NewRecorder()
	h.ServeHTTP(wImm, httptest.NewRequest(http.MethodGet, "/assets/app.9a8b7c6d.js", nil))
	if wImm.Code != http.StatusOK || !strings.Contains(wImm.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("expected immutable cache-control, got code=%d cc=%q", wImm.Code, wImm.Header().Get("Cache-Control"))
	}

	// 3. SPA route without extension falls back to index.html
	wSPA := httptest.NewRecorder()
	h.ServeHTTP(wSPA, httptest.NewRequest(http.MethodGet, "/deployments/rel-static-1", nil))
	if wSPA.Code != http.StatusOK || !strings.Contains(wSPA.Body.String(), "Edge Ready") {
		t.Fatalf("expected SPA fallback 200, got %d", wSPA.Code)
	}
}

func TestUntrustedAdmissionLinuxOCIAndFirecrackerSpecs(t *testing.T) {
	darwinHost := ProbeHostCapabilities(HostProbeOptions{GOOSOverride: "darwin", GOARCHOverride: "amd64"})
	if !darwinHost.WASICapabilityVM || darwinHost.SupportsLinuxOCI() || darwinHost.SupportsFirecrackerKVM() {
		t.Fatalf("unexpected darwin host capabilities: %+v", darwinHost)
	}

	// On darwin/amd64: wasi-worker/v1 and static-edge/v1 succeed for untrusted tenants, while rawgo-service/v1 fails closed!
	wasiProf, _ := ResolveProfilePreset(ProfileWASIWorkerV1)
	tier, err := EvaluateUntrustedAdmission(wasiProf, true, darwinHost)
	if err != nil || tier != IsolationWASICapability {
		t.Fatalf("expected WASI capability admission on darwin, got tier=%q err=%v", tier, err)
	}

	rawgoProf, _ := ResolveProfilePreset(ProfileRawGoServiceV1)
	if _, err := EvaluateUntrustedAdmission(rawgoProf, true, darwinHost); !errors.Is(err, ErrUntrustedIsolationUnavailable) {
		t.Fatalf("expected ErrUntrustedIsolationUnavailable for untrusted native binary on darwin, got %v", err)
	}

	// Simulate a verified Linux host with unified cgroup v2, seccomp-BPF, crun, /dev/kvm, and firecracker
	fakeSys := t.TempDir()
	cgRoot := filepath.Join(fakeSys, "cgroup")
	_ = os.MkdirAll(cgRoot, 0o755)
	_ = os.WriteFile(filepath.Join(cgRoot, "cgroup.controllers"), []byte("cpu io memory pids\n"), 0o644)
	procStatus := filepath.Join(fakeSys, "proc_status")
	_ = os.WriteFile(procStatus, []byte("Name:\trawx-agent\nSeccomp:\t2\n"), 0o644)
	crunBin := filepath.Join(fakeSys, "crun")
	_ = os.WriteFile(crunBin, []byte("#!/bin/sh\n"), 0o755)
	kvmNode := filepath.Join(fakeSys, "kvm")
	_ = os.WriteFile(kvmNode, []byte(""), 0o644)
	fcBin := filepath.Join(fakeSys, "firecracker")
	_ = os.WriteFile(fcBin, []byte("#!/bin/sh\n"), 0o755)

	linuxHost := ProbeHostCapabilities(HostProbeOptions{
		GOOSOverride:         "linux",
		GOARCHOverride:       "amd64",
		CgroupV2Root:         cgRoot,
		ProcStatusPath:       procStatus,
		OCIRuntimeCandidates: []string{crunBin},
		KVMDevicePath:        kvmNode,
		FirecrackerBin:       fcBin,
	})
	if !linuxHost.SupportsLinuxOCI() || !linuxHost.SupportsFirecrackerKVM() {
		t.Fatalf("expected full Linux OCI + Firecracker support, got %+v", linuxHost)
	}

	ociProf, _ := ResolveProfilePreset(ProfileOCIContainerV1)
	fcTier, err := EvaluateUntrustedAdmission(ociProf, true, linuxHost)
	if err != nil || fcTier != IsolationFirecrackerMicroVM {
		t.Fatalf("expected Firecracker microVM tier for untrusted OCI container on KVM host, got %q (%v)", fcTier, err)
	}

	// Verify cgroup v2 sysfs slice writer
	sliceDir, err := ApplyCgroupV2Limits(cgRoot, "rawx.slice/tenant-alpha/build-1", CgroupV2Limits{
		MemoryMaxBytes:     134217728,
		MemorySwapMaxBytes: 0,
		CPUQuotaMicros:     25000,
		CPUPeriodMicros:    100000,
		PIDsMax:            32,
		IOMaxRule:          "259:0 rbps=10485760 wbps=5242880",
	}, 4242)
	if err != nil {
		t.Fatalf("ApplyCgroupV2Limits: %v", err)
	}
	memRaw, _ := os.ReadFile(filepath.Join(sliceDir, "memory.max"))
	pidsRaw, _ := os.ReadFile(filepath.Join(sliceDir, "pids.max"))
	procsRaw, _ := os.ReadFile(filepath.Join(sliceDir, "cgroup.procs"))
	if strings.TrimSpace(string(memRaw)) != "134217728" || strings.TrimSpace(string(pidsRaw)) != "32" || strings.TrimSpace(string(procsRaw)) != "4242" {
		t.Fatalf("unexpected cgroup v2 files: mem=%q pids=%q procs=%q", memRaw, pidsRaw, procsRaw)
	}

	// Verify hardened OCI 1.1.0 spec + default-deny seccomp-BPF allowlist
	ociSpec, err := BuildLinuxOCIRuntimeSpec(rawgoProf, SandboxSpec{
		Name:      "tenant-alpha-svc",
		RootFSDir: filepath.Join(fakeSys, "rootfs"),
		WorkDir:   "/app",
	}, OCIBundleOptions{
		TenantID:         "tenant-alpha",
		RawEnv:           []string{"PORT=8080", "APP_ENV=production", "AWS_SECRET_ACCESS_KEY=leak-me-not"},
		WritableDataHost: filepath.Join(fakeSys, "shared-data"),
	})
	if err != nil {
		t.Fatalf("BuildLinuxOCIRuntimeSpec: %v", err)
	}
	if !ociSpec.Root.Readonly || !ociSpec.Process.NoNewPrivileges || len(ociSpec.Process.Capabilities.Effective) != 0 {
		t.Fatalf("expected readonly rootfs, noNewPrivileges, and 0 capabilities")
	}
	for _, env := range ociSpec.Process.Env {
		if strings.Contains(env, "AWS_SECRET_ACCESS_KEY") {
			t.Fatalf("unallowed secret leaked into OCI spec env: %v", ociSpec.Process.Env)
		}
	}
	if ociSpec.Linux.Seccomp.DefaultAction != "SCMP_ACT_ERRNO" {
		t.Fatalf("expected SCMP_ACT_ERRNO default seccomp policy")
	}
	allowedSyscalls := ociSpec.Linux.Seccomp.Syscalls[0].Names
	for _, forbidden := range []string{"mount", "ptrace", "bpf", "kexec_load", "perf_event_open", "unshare", "setns", "keyctl", "userfaultfd"} {
		if slices.Contains(allowedSyscalls, forbidden) {
			t.Fatalf("dangerous kernel syscall %q must NOT be in seccomp allowlist", forbidden)
		}
	}

	// Verify Firecracker microVM + jailer bundle persistence
	fcCfg, jailer, err := BuildFirecrackerMicroVMSpec(ociProf, MicroVMOptions{
		VMID:            "vm-tenant-alpha-01",
		TenantID:        "tenant-alpha",
		KernelImagePath: "/var/lib/rawx/vmlinux-6.12",
		RootFSImagePath: "/var/lib/rawx/rootfs.squashfs",
		ScratchDiskPath: "/var/lib/rawx/tenant-alpha-scratch.ext4",
		GuestCID:        108,
	})
	if err != nil {
		t.Fatalf("BuildFirecrackerMicroVMSpec: %v", err)
	}
	if fcCfg.MachineConfig.SMT || !fcCfg.Drives[0].IsReadOnly || jailer.CgroupVersion != "2" {
		t.Fatalf("unexpected Firecracker security defaults: vm=%+v jailer=%+v", fcCfg, jailer)
	}
	bundleDir := filepath.Join(fakeSys, "bundle")
	if err := WriteIsolationBundle(bundleDir, &ociSpec, &fcCfg, &jailer); err != nil {
		t.Fatalf("WriteIsolationBundle: %v", err)
	}
	for _, f := range []string{"config.json", "vm_config.json", "jailer.json"} {
		if _, err := os.Stat(filepath.Join(bundleDir, f)); err != nil {
			t.Fatalf("expected persisted %s: %v", f, err)
		}
	}
}
