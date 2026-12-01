package deploy

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestOCILayerStoreRootFSAssemblyAndCanarySLORollback(t *testing.T) {
	storeDir := t.TempDir()
	store, err := NewLayerStore(storeDir)
	if err != nil {
		t.Fatalf("NewLayerStore failed: %v", err)
	}

	// 1. Build base and app OCI tar+gzip layers
	baseLayer, err := store.BuildLayerFromFiles(map[string][]byte{
		"etc/rawgo.conf": []byte("env=production\n"),
		"bin/health.sh":  []byte("#!/bin/sh\necho ok\n"),
	}, map[string]string{"org.opencontainers.image.title": "base-layer"})
	if err != nil {
		t.Fatalf("BuildLayerFromFiles base failed: %v", err)
	}

	appLayer, err := store.BuildLayerFromFiles(map[string][]byte{
		"bin/app":        []byte("rawgo-binary-v2"),
		"etc/rawgo.conf": []byte("env=production\nversion=2.0.0\n"), // overlays base layer
	}, map[string]string{"org.opencontainers.image.title": "app-layer"})
	if err != nil {
		t.Fatalf("BuildLayerFromFiles app failed: %v", err)
	}

	if ok, err := store.VerifyBlob(baseLayer.Digest); err != nil || !ok {
		t.Fatalf("VerifyBlob base failed: ok=%v err=%v", ok, err)
	}

	// 2. Build OCI Image Manifest v1
	manifestDesc, manifest, err := store.BuildManifest("rawgo/api:v2.0.0", OCIImageConfig{
		Architecture: "arm64",
		OS:           "linux",
		Env:          []string{"APP_ENV=production", "PORT=8080"},
		Entrypoint:   []string{"/bin/app"},
		WorkingDir:   "/",
	}, []OCIDescriptor{baseLayer, appLayer}, map[string]string{"org.opencontainers.image.version": "2.0.0"})
	if err != nil {
		t.Fatalf("BuildManifest failed: %v", err)
	}
	if manifest.SchemaVersion != 2 || len(manifest.Layers) != 2 || manifestDesc.Digest == "" {
		t.Fatalf("unexpected manifest: %+v", manifest)
	}

	// 3. Assemble sandbox RootFS from stacked OCI layers
	rootFSDir := filepath.Join(t.TempDir(), "rootfs")
	extracted, err := store.AssembleRootFS("rawgo/api:v2.0.0", rootFSDir)
	if err != nil {
		t.Fatalf("AssembleRootFS failed: %v", err)
	}
	if len(extracted) != 3 {
		t.Fatalf("expected 3 extracted files across 2 stacked layers, got %v", extracted)
	}
	confBytes, err := os.ReadFile(filepath.Join(rootFSDir, "etc", "rawgo.conf"))
	if err != nil || string(confBytes) != "env=production\nversion=2.0.0\n" {
		t.Fatalf("overlay layer did not override etc/rawgo.conf: %q err=%v", string(confBytes), err)
	}

	// 4. Verify SandboxSpec environment allowlist filtering
	sb := SandboxSpec{
		Name:       "api-green",
		ImageRef:   "rawgo/api:v2.0.0",
		RootFSDir:  rootFSDir,
		AllowedEnv: []string{"APP_ENV", "PORT"},
	}
	filteredEnv := sb.FilterEnvironment([]string{"APP_ENV=production", "AWS_SECRET_KEY=leaked", "PORT=8080"})
	if len(filteredEnv) != 2 {
		t.Fatalf("expected AWS_SECRET_KEY to be stripped by SandboxSpec, got %v", filteredEnv)
	}

	// 5. Verify Blue-Green / Progressive Canary rollout + Automatic SLO Rollback
	var shiftHistory []RolloutStatus
	rc := NewRolloutController(func(st RolloutStatus) {
		shiftHistory = append(shiftHistory, st)
	})

	st, err := rc.StartRollout(RolloutSpec{
		ServiceName: "checkout-api",
		StableSlot:  "blue",
		CanarySlot:  "green",
		StableImage: "rawgo/api:v1.0.0",
		CanaryImage: "rawgo/api:v2.0.0",
		CanarySteps: []int{10, 50, 100},
		SLO: SLOThresholds{
			MaxErrorRate:   0.02,
			MaxP99Latency:  200 * time.Millisecond,
			MinSampleCount: 10,
		},
	})
	if err != nil {
		t.Fatalf("StartRollout failed: %v", err)
	}
	if st.CanaryWeight != 10 || st.StableWeight != 90 {
		t.Fatalf("expected 90/10 initial canary split, got %+v", st)
	}

	// Advance to 50/50
	st, err = rc.AdvanceCanary("checkout-api")
	if err != nil || st.CanaryWeight != 50 || st.StableWeight != 50 {
		t.Fatalf("expected 50/50 canary split, got %+v err=%v", st, err)
	}

	// Inject SLO violation -> automatic rollback to 100% stable (blue)
	st, rolledBack, err := rc.EvaluateSLO("checkout-api", SLOMetricsSnapshot{
		SampleCount: 50,
		ErrorRate:   0.085, // > 0.02 threshold!
		P99Latency:  120 * time.Millisecond,
	})
	if err != nil || !rolledBack || st.Phase != PhaseRolledBack || st.CanaryWeight != 0 || st.StableWeight != 100 {
		t.Fatalf("expected automatic SLO rollback to 100%% stable, got rolledBack=%v st=%+v err=%v", rolledBack, st, err)
	}
	if len(shiftHistory) != 3 {
		t.Fatalf("expected 3 traffic shift hook invocations (10%% -> 50%% -> 0%% rollback), got %d", len(shiftHistory))
	}
}

func TestOCIRootFSHardeningWhiteoutsQuotasAndCLI(t *testing.T) {
	storeDir := t.TempDir()
	store, err := NewLayerStore(storeDir)
	if err != nil {
		t.Fatalf("NewLayerStore: %v", err)
	}

	// 1. Sibling-prefix path escape check (`root` vs `../root-evil/pwn`)
	parent := t.TempDir()
	rootDir := filepath.Join(parent, "root")
	siblingDir := filepath.Join(parent, "root-evil")
	if err := os.MkdirAll(rootDir, 0o755); err != nil {
		t.Fatalf("mkdir root: %v", err)
	}
	if err := os.MkdirAll(siblingDir, 0o755); err != nil {
		t.Fatalf("mkdir sibling: %v", err)
	}
	realRoot, err := filepath.EvalSymlinks(rootDir)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	if _, err := verifyContainedNoSymlinkPath(realRoot, "../root-evil/pwn"); !errors.Is(err, ErrPathEscape) {
		t.Fatalf("expected sibling-prefix traversal to fail with ErrPathEscape, got %v", err)
	}

	// 2. Reject symlink tar entries and tar traversal headers
	symlinkBlob := buildSeedTarGzip(
		[]tar.Header{{Name: "etc/passwd-sym", Linkname: "/etc/passwd", Mode: 0o777, Typeflag: tar.TypeSymlink}},
		nil,
	)
	symDigest, err := store.PutBlob(symlinkBlob)
	if err != nil {
		t.Fatalf("PutBlob symlink: %v", err)
	}
	if _, err := store.ExtractLayerToMap(symDigest); !errors.Is(err, ErrUnsafeTarEntry) {
		t.Fatalf("expected ErrUnsafeTarEntry on symlink header, got %v", err)
	}

	escapeBlob := buildSeedTarGzip(
		[]tar.Header{{Name: "app/../../root-evil/pwn", Mode: 0o644, Typeflag: tar.TypeReg}},
		[][]byte{[]byte("escaped")},
	)
	escDigest, err := store.PutBlob(escapeBlob)
	if err != nil {
		t.Fatalf("PutBlob escape: %v", err)
	}
	if _, err := store.ExtractLayerToMap(escDigest); !errors.Is(err, ErrPathEscape) {
		t.Fatalf("expected ErrPathEscape on .. segment, got %v", err)
	}

	// 3. Enforce non-truncating per-file & cumulative unpacked byte quotas
	store.SetExtractionQuotas(1024, 1536, 16)
	oversizeBlob := buildSeedTarGzip(
		[]tar.Header{
			{Name: "a.bin", Mode: 0o644, Typeflag: tar.TypeReg},
			{Name: "b.bin", Mode: 0o644, Typeflag: tar.TypeReg},
		},
		[][]byte{bytes.Repeat([]byte("A"), 900), bytes.Repeat([]byte("B"), 900)},
	)
	overDigest, err := store.PutBlob(oversizeBlob)
	if err != nil {
		t.Fatalf("PutBlob oversize: %v", err)
	}
	if _, err := store.ExtractLayerToMap(overDigest); !errors.Is(err, ErrLayerQuotaExceeded) {
		t.Fatalf("expected ErrLayerQuotaExceeded on cumulative limit, got %v", err)
	}
	store.SetExtractionQuotas(DefaultMaxLayerFileBytes, DefaultMaxLayerTotalBytes, DefaultMaxLayerEntries)

	// 4. OCI Whiteouts (.wh.<name> and .wh..wh..opq) across stacked streaming layers
	baseDesc, err := store.BuildLayerFromFiles(map[string][]byte{
		"etc/keep.conf":   []byte("v1"),
		"etc/remove.conf": []byte("secret"),
		"var/cache/a.dat": []byte("old-a"),
		"var/cache/b.dat": []byte("old-b"),
	}, nil)
	if err != nil {
		t.Fatalf("BuildLayerFromFiles base: %v", err)
	}
	upperDesc, err := store.BuildLayerFromFiles(map[string][]byte{
		"etc/.wh.remove.conf":     nil,
		"var/cache/.wh..wh..opq":  nil,
		"var/cache/fresh.dat":     []byte("new-c"),
	}, nil)
	if err != nil {
		t.Fatalf("BuildLayerFromFiles upper: %v", err)
	}
	if _, _, err := store.BuildManifest("rawgo/whiteout:v1", OCIImageConfig{}, []OCIDescriptor{baseDesc, upperDesc}, nil); err != nil {
		t.Fatalf("BuildManifest whiteout: %v", err)
	}

	assembledDir := filepath.Join(t.TempDir(), "assembled")
	files, err := store.AssembleRootFS("rawgo/whiteout:v1", assembledDir)
	if err != nil {
		t.Fatalf("AssembleRootFS whiteout: %v", err)
	}
	if len(files) != 2 || files[0] != "etc/keep.conf" || files[1] != "var/cache/fresh.dat" {
		t.Fatalf("unexpected post-whiteout active files: %v", files)
	}
	if _, err := os.Stat(filepath.Join(assembledDir, "etc", "remove.conf")); !os.IsNotExist(err) {
		t.Fatalf("expected etc/remove.conf removed by .wh. whiteout")
	}
	if _, err := os.Stat(filepath.Join(assembledDir, "var", "cache", "a.dat")); !os.IsNotExist(err) {
		t.Fatalf("expected var/cache/a.dat removed by .wh..wh..opq opaque whiteout")
	}

	// 5. CLI subcommands: self-test, verify-bundle, canary-sim
	var out, errOut bytes.Buffer
	if code := RunCLI(context.Background(), []string{"self-test", "--json"}, &out, &errOut); code != 0 {
		t.Fatalf("RunCLI self-test failed code=%d stderr=%s", code, errOut.String())
	}
	var stRep DeploySelfTestReport
	if err := json.Unmarshal(out.Bytes(), &stRep); err != nil || !stRep.OK || !stRep.CanaryRolledBack {
		t.Fatalf("unexpected self-test report: %+v err=%v", stRep, err)
	}

	out.Reset()
	errOut.Reset()
	if code := RunCLI(context.Background(), []string{"verify-bundle", "--dir", storeDir, "--tag", "rawgo/whiteout:v1", "--json"}, &out, &errOut); code != 0 {
		t.Fatalf("RunCLI verify-bundle failed code=%d stderr=%s", code, errOut.String())
	}
	var vbRep BundleVerifyReport
	if err := json.Unmarshal(out.Bytes(), &vbRep); err != nil || !vbRep.OK || vbRep.VerifiedBlobs < 3 {
		t.Fatalf("unexpected verify-bundle report: %+v err=%v", vbRep, err)
	}

	out.Reset()
	errOut.Reset()
	if code := RunCLI(context.Background(), []string{"canary-sim", "--scenario", "latency", "--json"}, &out, &errOut); code != 0 {
		t.Fatalf("RunCLI canary-sim failed code=%d stderr=%s", code, errOut.String())
	}
	var csRep CanarySimReport
	if err := json.Unmarshal(out.Bytes(), &csRep); err != nil || csRep.FinalState != CanarySplitStateRolledBackLatency {
		t.Fatalf("unexpected canary-sim latency report: %+v err=%v", csRep, err)
	}
}

func BenchmarkAssembleRootFSStreaming(b *testing.B) {
	store, err := NewLayerStore(b.TempDir())
	if err != nil {
		b.Fatalf("NewLayerStore: %v", err)
	}
	layer, err := store.BuildLayerFromFiles(map[string][]byte{
		"bin/service":  bytes.Repeat([]byte("X"), 16*1024),
		"etc/app.json": []byte(`{"env":"prod","workers":8}`),
	}, nil)
	if err != nil {
		b.Fatalf("BuildLayerFromFiles: %v", err)
	}
	if _, _, err := store.BuildManifest("bench:v1", OCIImageConfig{}, []OCIDescriptor{layer}, nil); err != nil {
		b.Fatalf("BuildManifest: %v", err)
	}
	targetBase := b.TempDir()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		dir := filepath.Join(targetBase, "slot")
		if _, err := store.AssembleRootFS("bench:v1", dir); err != nil {
			b.Fatalf("AssembleRootFS: %v", err)
		}
	}
}
