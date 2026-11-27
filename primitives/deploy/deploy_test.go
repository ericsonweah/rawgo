package deploy

import (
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
