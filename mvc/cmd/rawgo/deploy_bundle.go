package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/deploy"
)

func buildPresetBundleSpec(preset, serviceOverride string) (deploy.ProductionBundleSpec, error) {
	switch strings.ToLower(strings.TrimSpace(preset)) {
	case "", "custom":
		svc := strings.TrimSpace(serviceOverride)
		if svc == "" {
			svc = "rawgo-app"
		}
		return deploy.ProductionBundleSpec{
			ServiceName:        svc,
			Description:        "RawGo Zero-Dependency Production Application (" + svc + ")",
			BinaryPath:         "/opt/rawgo/" + svc + "/bin/" + svc,
			WorkingDir:         "/opt/rawgo/" + svc,
			DataDir:            "/var/lib/" + svc,
			BackupDir:          "/var/backups/" + svc,
			ListenAddr:         "127.0.0.1:8443",
			ServiceUser:        "rawgo",
			ServiceGroup:       "rawgo",
			MemoryMaxMB:        512,
			CPUQuotaPercent:    200,
			MaxOpenFiles:       65536,
			EnableMTLS:         false,
			BackupCronSchedule: "*-*-* 02:15:00",
			BackupKeepLast:     7,
			EnvDefaults: map[string]string{
				"APP_ENV":    "production",
				"APP_SECRET": "REPLACE_WITH_64_HEX_PRODUCTION_SECRET",
			},
		}, nil
	case "isomorphic-studio":
		svc := strings.TrimSpace(serviceOverride)
		if svc == "" {
			svc = "rawgo-isomorphic-studio"
		}
		return deploy.ProductionBundleSpec{
			ServiceName:        svc,
			Description:        "RawGo Isomorphic Studio — Shared Blade SSR/Hydration, Live & SDSPA Showcase",
			BinaryPath:         "/opt/rawgo/" + svc + "/bin/isomorphic-studio",
			WorkingDir:         "/opt/rawgo/" + svc,
			DataDir:            "/var/lib/" + svc,
			BackupDir:          "/var/backups/" + svc,
			ListenAddr:         "127.0.0.1:8091",
			ServiceUser:        "rawgo",
			ServiceGroup:       "rawgo",
			MemoryMaxMB:        512,
			CPUQuotaPercent:    200,
			MaxOpenFiles:       65536,
			EnableMTLS:         false,
			BackupCronSchedule: "*-*-* *:00/30:00",
			BackupKeepLast:     12,
			EnvDefaults: map[string]string{
				"APP_ENV":     "production",
				"APP_SECRET":  "REPLACE_WITH_64_HEX_STUDIO_SECRET",
				"STUDIO_ADDR": "127.0.0.1:8091",
			},
		}, nil
	case "enterprise-credit-desk":
		svc := strings.TrimSpace(serviceOverride)
		if svc == "" {
			svc = "rawgo-credit-desk"
		}
		return deploy.ProductionBundleSpec{
			ServiceName:        svc,
			Description:        "RawGo Enterprise Credit Desk — Basel Risk, Double-Entry Ledger & Multiprotocol Server",
			BinaryPath:         "/opt/rawgo/" + svc + "/bin/enterprise-credit-desk",
			WorkingDir:         "/opt/rawgo/" + svc,
			DataDir:            "/var/lib/" + svc,
			BackupDir:          "/var/backups/" + svc,
			ListenAddr:         "127.0.0.1:8092",
			ServiceUser:        "rawgo",
			ServiceGroup:       "rawgo",
			MemoryMaxMB:        1024,
			CPUQuotaPercent:    400,
			MaxOpenFiles:       65536,
			EnableMTLS:         true,
			BackupCronSchedule: "*-*-* *:00/15:00",
			BackupKeepLast:     24,
			EnvDefaults: map[string]string{
				"APP_ENV":         "production",
				"APP_SECRET":      "REPLACE_WITH_64_HEX_CREDIT_DESK_SECRET",
				"CREDIT_DESK_TLS": "tls13-mtls",
			},
		}, nil
	case "global-fx-treasury":
		svc := strings.TrimSpace(serviceOverride)
		if svc == "" {
			svc = "rawgo-fx-treasury"
		}
		return deploy.ProductionBundleSpec{
			ServiceName:        svc,
			Description:        "RawGo Global FX Treasury — JAR/RAR/DPoP, Multi-Currency PvP Settlement & SQLite WAL",
			BinaryPath:         "/opt/rawgo/" + svc + "/bin/global-fx-treasury",
			WorkingDir:         "/opt/rawgo/" + svc,
			DataDir:            "/var/lib/" + svc,
			BackupDir:          "/var/backups/" + svc,
			ListenAddr:         "127.0.0.1:8443",
			ServiceUser:        "rawgo",
			ServiceGroup:       "rawgo",
			MemoryMaxMB:        2048,
			CPUQuotaPercent:    400,
			MaxOpenFiles:       131072,
			EnableMTLS:         true,
			OTLPEndpoint:       "https://127.0.0.1:4318",
			BackupCronSchedule: "*-*-* *:00/10:00",
			BackupKeepLast:     48,
			EnvDefaults: map[string]string{
				"APP_ENV":                             "production",
				"APP_SECRET":                          "REPLACE_WITH_64_HEX_FX_TREASURY_SECRET",
				"OAUTH_REQUIRE_SIGNED_REQUEST_OBJECT": "true",
				"OAUTH_AUTHORIZATION_DETAILS_TYPES":   "fx_pvp_settlement,payment_initiation",
			},
		}, nil
	default:
		return deploy.ProductionBundleSpec{}, fmt.Errorf("unknown --preset %q (expected isomorphic-studio, enterprise-credit-desk, or global-fx-treasury)", preset)
	}
}

func cmdDeployBundle(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("deploy-bundle", flag.ContinueOnError)
	fs.SetOutput(stderr)
	preset := fs.String("preset", "", "Reference application preset (isomorphic-studio, enterprise-credit-desk, global-fx-treasury)")
	service := fs.String("service", "", "Service identifier matching ^[a-z0-9][a-z0-9_-]{1,62}$")
	outDir := fs.String("out", "", "Output directory for generated production ops bundle")
	binaryPath := fs.String("binary", "", "Override absolute target executable path")
	listenAddr := fs.String("listen", "", "Override listen host:port")
	enableMTLS := fs.Bool("mtls", false, "Require mutual TLS client CA environment variables in generated bundle")
	signBundle := fs.Bool("sign", true, "Sign BUNDLE_MANIFEST.json with Ed25519 and verify immediately")
	signingKeyHex := fs.String("signing-key-hex", "", "Optional 128-hex-char Ed25519 private key (generates ephemeral key when omitted with --sign)")
	asJSON := fs.Bool("json", false, "Emit structured JSON summary")
	selfTest := fs.Bool("self-test", false, "Run containerless ops bundle, snapshot prune, and DynamicCertRotator self-test")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	if *selfTest {
		return runDeployBundleSelfTest(*asJSON, stdout, stderr)
	}

	if strings.TrimSpace(*outDir) == "" {
		fmt.Fprintln(stderr, "deploy-bundle error: --out <dir> is required (or pass --self-test)")
		return 2
	}

	spec, err := buildPresetBundleSpec(*preset, *service)
	if err != nil {
		fmt.Fprintf(stderr, "deploy-bundle error: %v\n", err)
		return 2
	}
	if strings.TrimSpace(*binaryPath) != "" {
		spec.BinaryPath = strings.TrimSpace(*binaryPath)
	}
	if strings.TrimSpace(*listenAddr) != "" {
		spec.ListenAddr = strings.TrimSpace(*listenAddr)
	}
	if *enableMTLS {
		spec.EnableMTLS = true
	}

	var pubKey ed25519.PublicKey
	if *signBundle {
		if strings.TrimSpace(*signingKeyHex) != "" {
			rawPriv, decErr := hex.DecodeString(strings.TrimSpace(*signingKeyHex))
			if decErr != nil || len(rawPriv) != ed25519.PrivateKeySize {
				fmt.Fprintln(stderr, "deploy-bundle error: --signing-key-hex must decode to a 64-byte Ed25519 private key")
				return 2
			}
			priv := ed25519.PrivateKey(rawPriv)
			pubKey = priv.Public().(ed25519.PublicKey)
			spec.SigningPrivateKey = priv
		} else {
			pub, priv, genErr := ed25519.GenerateKey(rand.Reader)
			if genErr != nil {
				fmt.Fprintf(stderr, "deploy-bundle error generating Ed25519 key: %v\n", genErr)
				return 1
			}
			pubKey = pub
			spec.SigningPrivateKey = priv
		}
	}

	res, err := deploy.SynthesizeProductionBundle(*outDir, spec)
	if err != nil {
		fmt.Fprintf(stderr, "deploy-bundle FAILED: %v\n", err)
		return 1
	}
	if err := deploy.VerifyProductionBundle(res.OutputDir, pubKey); err != nil {
		fmt.Fprintf(stderr, "deploy-bundle verification FAILED: %v\n", err)
		return 1
	}

	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"status":         "ok",
			"service":        spec.ServiceName,
			"preset":         *preset,
			"signed":         len(pubKey) > 0,
			"public_key_hex": hex.EncodeToString(pubKey),
			"bundle":         res,
		})
		return 0
	}
	fmt.Fprintf(stdout, "deploy-bundle OK: service=%s out=%s files=%d signed=%t\n",
		spec.ServiceName, res.OutputDir, len(res.FileDigests), len(pubKey) > 0)
	return 0
}

func generateSelfTestCertPEM(cn string) ([]byte, []byte, error) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(time.Now().UnixNano()),
		Subject:               pkix.Name{CommonName: cn},
		NotBefore:             time.Now().Add(-5 * time.Minute),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		IsCA:                  true,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		return nil, nil, err
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return nil, nil, err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8})
	return certPEM, keyPEM, nil
}

func runDeployBundleSelfTest(asJSON bool, stdout, stderr io.Writer) int {
	tmpRoot, err := os.MkdirTemp("", "rawgo-deploy-bundle-selftest-*")
	if err != nil {
		fmt.Fprintf(stderr, "deploy-bundle self-test temp dir error: %v\n", err)
		return 1
	}
	defer os.RemoveAll(tmpRoot)

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		fmt.Fprintf(stderr, "deploy-bundle self-test keygen error: %v\n", err)
		return 1
	}

	presets := []string{"isomorphic-studio", "enterprise-credit-desk", "global-fx-treasury"}
	verifiedBundles := make([]string, 0, len(presets))
	for _, p := range presets {
		spec, specErr := buildPresetBundleSpec(p, "")
		if specErr != nil {
			fmt.Fprintf(stderr, "deploy-bundle self-test preset %s error: %v\n", p, specErr)
			return 1
		}
		spec.SigningPrivateKey = priv
		dir := filepath.Join(tmpRoot, p)
		res, synErr := deploy.SynthesizeProductionBundle(dir, spec)
		if synErr != nil {
			fmt.Fprintf(stderr, "deploy-bundle self-test synthesize %s failed: %v\n", p, synErr)
			return 1
		}
		if verErr := deploy.VerifyProductionBundle(res.OutputDir, pub); verErr != nil {
			fmt.Fprintf(stderr, "deploy-bundle self-test verify %s failed: %v\n", p, verErr)
			return 1
		}
		envInfo, statErr := os.Stat(res.EnvTemplatePath)
		if statErr != nil || envInfo.Mode().Perm() != 0o600 {
			fmt.Fprintf(stderr, "deploy-bundle self-test .env.example mode check failed for %s\n", p)
			return 1
		}
		verifiedBundles = append(verifiedBundles, spec.ServiceName)
	}

	// Verify PruneSnapshotFiles deterministic retention pruning
	snapDir := filepath.Join(tmpRoot, "snapshots")
	if err := os.MkdirAll(snapDir, 0o755); err != nil {
		fmt.Fprintf(stderr, "deploy-bundle self-test mkdir snapshots: %v\n", err)
		return 1
	}
	baseTime := time.Now().Add(-10 * time.Minute)
	for i := 0; i < 5; i++ {
		f := filepath.Join(snapDir, fmt.Sprintf("snap-0%d.sqlite", i+1))
		if err := os.WriteFile(f, []byte("SQLite format 3\x00"), 0o600); err != nil {
			fmt.Fprintf(stderr, "deploy-bundle self-test write snapshot: %v\n", err)
			return 1
		}
		ts := baseTime.Add(time.Duration(i) * time.Minute)
		_ = os.Chtimes(f, ts, ts)
	}
	pruneRes, err := deploy.PruneSnapshotFiles(snapDir, ".sqlite", 2)
	if err != nil || len(pruneRes.Retained) != 2 || len(pruneRes.Removed) != 3 {
		fmt.Fprintf(stderr, "deploy-bundle self-test prune failed: res=%+v err=%v\n", pruneRes, err)
		return 1
	}

	// Verify DynamicCertRotator zero-downtime PEM & mTLS reload
	cert1, key1, err := generateSelfTestCertPEM("fx-node-v1.internal")
	if err != nil {
		fmt.Fprintf(stderr, "deploy-bundle self-test cert1 error: %v\n", err)
		return 1
	}
	cert2, key2, err := generateSelfTestCertPEM("fx-node-v2.internal")
	if err != nil {
		fmt.Fprintf(stderr, "deploy-bundle self-test cert2 error: %v\n", err)
		return 1
	}
	rot, err := deploy.NewDynamicCertRotatorFromPEM(cert1, key1, nil)
	if err != nil {
		fmt.Fprintf(stderr, "deploy-bundle self-test rotator init failed: %v\n", err)
		return 1
	}
	snap2, err := rot.ReloadFromPEM(cert2, key2, cert1)
	if err != nil || snap2.RotationCount != 2 || snap2.ClientCACount != 1 || snap2.SubjectCN != "fx-node-v2.internal" {
		fmt.Fprintf(stderr, "deploy-bundle self-test rotator reload mismatch: snap=%+v err=%v\n", snap2, err)
		return 1
	}

	canaryVerdict := deploy.EvaluateCanaryWindow([]deploy.CanaryRequestSample{
		{StatusCode: 200, Latency: 1200 * time.Microsecond},
		{StatusCode: 200, Latency: 1800 * time.Microsecond},
		{StatusCode: 200, Latency: 2400 * time.Microsecond},
	}, deploy.CanarySLOPolicy{
		MinObservationSamples: 3,
		MaxErrorRateBps:       100,
		MaxP95Latency:         10 * time.Millisecond,
		MaxP99Latency:         20 * time.Millisecond,
	})
	if !canaryVerdict.Passed {
		fmt.Fprintf(stderr, "deploy-bundle self-test canary SLO evaluation failed: %+v\n", canaryVerdict)
		return 1
	}

	// Verify v0.5.0 QuorumRolloutCoordinator multi-shard wave rollout with Ed25519 SignedReleaseBundle
	_, qPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		fmt.Fprintf(stderr, "deploy-bundle self-test quorum keygen failed: %v\n", err)
		return 1
	}
	qBundle, err := deploy.BuildSignedReleaseBundle(
		"fx-treasury-v050",
		"fx-treasury",
		2,
		map[string][]byte{"bin/fx-treasury": []byte("rawgo-quorum-binary-v2")},
		qPriv,
	)
	if err != nil {
		fmt.Fprintf(stderr, "deploy-bundle self-test BuildSignedReleaseBundle failed: %v\n", err)
		return 1
	}
	healthySamples := func(_ context.Context, _ string, _ deploy.ProcessHandle) ([]deploy.CanaryRequestSample, error) {
		return []deploy.CanaryRequestSample{
			{StatusCode: 200, Latency: 1100 * time.Microsecond},
			{StatusCode: 200, Latency: 1500 * time.Microsecond},
			{StatusCode: 200, Latency: 1900 * time.Microsecond},
		}, nil
	}
	qPolicy := deploy.DefaultQuorumRolloutPolicy(3)
	qPolicy.SLOPolicy = deploy.CanarySLOPolicy{
		MinObservationSamples: 3,
		MaxErrorRateBps:       100,
		MaxP95Latency:         10 * time.Millisecond,
		MaxP99Latency:         20 * time.Millisecond,
	}
	newShardSup := func() *deploy.RollingCanarySupervisor {
		return deploy.NewRollingCanarySupervisor(1, deploy.CanaryDriver{
			StartCandidate: func(context.Context, uint64) error { return nil },
			ProbeReadiness: func(context.Context, uint64) error { return nil },
			CommitCutover:  func(context.Context, uint64) error { return nil },
			DrainPrevious:  func(context.Context, uint64) error { return nil },
			AbortCandidate: func(context.Context, uint64, string) error { return nil },
		})
	}
	qCoord, err := deploy.NewQuorumRolloutCoordinator([]deploy.ShardTarget{
		{ShardID: "shard-0", Wave: 1, Weight: 1, Supervisor: newShardSup(), SampleProvider: healthySamples},
		{ShardID: "shard-1", Wave: 2, Weight: 1, Supervisor: newShardSup(), SampleProvider: healthySamples},
		{ShardID: "shard-2", Wave: 3, Weight: 1, Supervisor: newShardSup(), SampleProvider: healthySamples},
	}, qPolicy)
	if err != nil {
		fmt.Fprintf(stderr, "deploy-bundle self-test NewQuorumRolloutCoordinator failed: %v\n", err)
		return 1
	}
	qReport, err := qCoord.ExecuteRollout(context.Background(), qBundle)
	if err != nil || qReport == nil || qReport.FleetState != deploy.FleetStatePromoted || qReport.PromotedShards != 3 || qReport.MinObservedAvailableShards < 2 {
		fmt.Fprintf(stderr, "deploy-bundle self-test QuorumRolloutCoordinator failed: rep=%+v err=%v\n", qReport, err)
		return 1
	}

	// Verify v0.6.0 Multi-Region Failure-Domain Anti-Affinity Placement & Monotonic Ed25519 Fencing-Token Leases
	fdNodes := []deploy.FailureDomainNode{
		{NodeID: "use1-a-1", Region: "us-east-1", Zone: "use1-az1", Rack: "r1", CapacityCPU: 8, CapacityMemoryMB: 16384, Healthy: true},
		{NodeID: "use1-b-1", Region: "us-east-1", Zone: "use1-az2", Rack: "r2", CapacityCPU: 8, CapacityMemoryMB: 16384, Healthy: true},
		{NodeID: "euw1-a-1", Region: "eu-west-1", Zone: "euw1-az1", Rack: "r1", CapacityCPU: 8, CapacityMemoryMB: 16384, Healthy: true},
		{NodeID: "euw1-b-1", Region: "eu-west-1", Zone: "euw1-az2", Rack: "r2", CapacityCPU: 8, CapacityMemoryMB: 16384, Healthy: true},
		{NodeID: "apne1-a-1", Region: "ap-northeast-1", Zone: "apne1-az1", Rack: "r1", CapacityCPU: 8, CapacityMemoryMB: 16384, Healthy: true},
	}
	fdPlan, err := deploy.PlanFailureDomainPlacement(fdNodes, deploy.PlacementPolicy{
		ReplicaCount:               5,
		MinDistinctRegions:         3,
		MinDistinctZones:           5,
		MaxReplicasPerZone:         1,
		RequiredCPUPerReplica:      2,
		RequiredMemoryMBPerReplica: 2048,
		SurviveSingleRegionLoss:    true,
		SurviveSingleZoneLoss:      true,
	})
	if err != nil || fdPlan == nil || !fdPlan.QuorumSafeUnderRegionLoss || !fdPlan.QuorumSafeUnderZoneLoss || len(fdPlan.Assignments) != 5 {
		fmt.Fprintf(stderr, "deploy-bundle self-test PlanFailureDomainPlacement failed: plan=%+v err=%v\n", fdPlan, err)
		return 1
	}
	fPub, fPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		fmt.Fprintf(stderr, "deploy-bundle self-test fencing keygen failed: %v\n", err)
		return 1
	}
	fenceCoord, err := deploy.NewFencingLeaseCoordinator(fPriv, 30*time.Second)
	if err != nil {
		fmt.Fprintf(stderr, "deploy-bundle self-test NewFencingLeaseCoordinator failed: %v\n", err)
		return 1
	}
	fenceGuard := deploy.NewFencedResourceGuard(fPub)
	lease1, err := fenceCoord.AcquireLease("fx-primary-slot", "coord-a", 30*time.Second)
	if err != nil || lease1.FencingToken != 1 {
		fmt.Fprintf(stderr, "deploy-bundle self-test AcquireLease(1) failed: lease=%+v err=%v\n", lease1, err)
		return 1
	}
	if _, preemptErr := fenceCoord.ForcePreemptExpiredOrRevoke("fx-primary-slot", true); preemptErr != nil {
		fmt.Fprintf(stderr, "deploy-bundle self-test ForcePreemptExpiredOrRevoke failed: %v\n", preemptErr)
		return 1
	}
	lease2, err := fenceCoord.AcquireLease("fx-primary-slot", "coord-b", 30*time.Second)
	if err != nil || lease2.FencingToken != 2 {
		fmt.Fprintf(stderr, "deploy-bundle self-test AcquireLease(2) failed: lease=%+v err=%v\n", lease2, err)
		return 1
	}
	if err := fenceGuard.ValidateAndAdvance(*lease2, time.Now().UTC()); err != nil {
		fmt.Fprintf(stderr, "deploy-bundle self-test ValidateAndAdvance(lease2) failed: %v\n", err)
		return 1
	}
	if staleErr := fenceGuard.ValidateAndAdvance(*lease1, time.Now().UTC()); !errors.Is(staleErr, deploy.ErrStaleFencingToken) {
		fmt.Fprintf(stderr, "deploy-bundle self-test expected ErrStaleFencingToken on zombie lease1, got: %v\n", staleErr)
		return 1
	}

	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"status":                   "ok",
			"primitive_version":        "v" + deploy.Version,
			"verified_bundles":         verifiedBundles,
			"pruned_retained":          pruneRes.Retained,
			"pruned_removed":           pruneRes.Removed,
			"cert_rotation_count":      snap2.RotationCount,
			"cert_leaf_thumbprint":     snap2.LeafThumbprintSHA256,
			"canary_slo_passed":        canaryVerdict.Passed,
			"quorum_fleet_state":       qReport.FleetState,
			"quorum_min_available":     qReport.MinObservedAvailableShards,
			"placement_region_quorum":  fdPlan.QuorumSafeUnderRegionLoss,
			"fencing_high_water_token": fenceGuard.HighWaterToken("fx-primary-slot"),
		})
		return 0
	}
	fmt.Fprintf(stdout, "deploy-bundle self-test PASSED (v%s): %d signed bundles verified (%s), snapshot prune kept=%d removed=%d, DynamicCertRotator rotations=%d thumbprint=%s, canarySLOPassed=%v, quorumState=%s (minAvail=%d/3), regionQuorumSafe=%v, fencingHighWater=%d\n",
		deploy.Version, len(verifiedBundles), strings.Join(verifiedBundles, ", "), len(pruneRes.Retained), len(pruneRes.Removed), snap2.RotationCount, snap2.LeafThumbprintSHA256, canaryVerdict.Passed, qReport.FleetState, qReport.MinObservedAvailableShards, fdPlan.QuorumSafeUnderRegionLoss, fenceGuard.HighWaterToken("fx-primary-slot"))
	return 0
}
