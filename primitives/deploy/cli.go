package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// DeploySelfTestReport captures the structured output of `rawgo-deploy self-test`.
type DeploySelfTestReport struct {
	OK                   bool                    `json:"ok"`
	Version              string                  `json:"version"`
	StackedRootFSFiles   []string                `json:"stacked_rootfs_files"`
	WhiteoutRemovedFile  string                  `json:"whiteout_removed_file"`
	PathEscapeBlocked    bool                    `json:"path_escape_blocked"`
	SymlinkBlocked       bool                    `json:"symlink_blocked"`
	CanaryInitialBps     int                     `json:"canary_initial_bps"`
	CanaryFinalState     TrafficSplitCanaryState `json:"canary_final_state"`
	CanaryRolledBack     bool                    `json:"canary_rolled_back"`
	CanaryRollbackReason string                  `json:"canary_rollback_reason"`
}

// BundleVerifyReport captures the structured output of `rawgo-deploy verify-bundle`.
type BundleVerifyReport struct {
	OK              bool     `json:"ok"`
	StoreDir        string   `json:"store_dir"`
	VerifiedTags    []string `json:"verified_tags"`
	VerifiedBlobs   int      `json:"verified_blobs"`
	StoreBytesUsed  int64    `json:"store_bytes_used"`
	FailureMessages []string `json:"failure_messages,omitempty"`
}

// CanarySimReport captures the structured output of `rawgo-deploy canary-sim`.
type CanarySimReport struct {
	OK                bool                    `json:"ok"`
	Scenario          string                  `json:"scenario"`
	FinalState        TrafficSplitCanaryState `json:"final_state"`
	FinalCanaryBps    int                     `json:"final_canary_bps"`
	FinalBaselineBps  int                     `json:"final_baseline_bps"`
	LastDecision      BurnRateDecision        `json:"last_decision"`
	DecisionCount     int                     `json:"decision_count"`
}

// RunCLI executes the standalone rawgo-deploy CLI with deterministic exit codes (0=ok, 1=check failed, 2=usage).
func RunCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-deploy: context cancelled: %v\n", err)
		return 1
	}
	if len(args) == 0 {
		printDeployCLIUsage(stderr)
		return 2
	}

	sub := strings.TrimSpace(args[0])
	rest := args[1:]
	switch sub {
	case "-h", "--help", "help":
		printDeployCLIUsage(stdout)
		return 0
	case "version", "--version":
		_, _ = fmt.Fprintf(stdout, "rawgo-deploy %s\n", Version)
		return 0
	case "self-test":
		return runDeploySelfTestCLI(ctx, rest, stdout, stderr)
	case "verify-bundle":
		return runDeployVerifyBundleCLI(ctx, rest, stdout, stderr)
	case "canary-sim":
		return runDeployCanarySimCLI(ctx, rest, stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "rawgo-deploy: unknown subcommand %q\n", sub)
		printDeployCLIUsage(stderr)
		return 2
	}
}

func printDeployCLIUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage: rawgo-deploy <subcommand> [flags]")
	_, _ = fmt.Fprintln(w, "Subcommands:")
	_, _ = fmt.Fprintln(w, "  self-test      [--json]                             Verify streaming OCI rootfs, whiteouts, tar hardening & canary rollback")
	_, _ = fmt.Fprintln(w, "  verify-bundle  --dir <path> [--tag <tag>] [--json]  Verify OCI LayerStore manifest & layer SHA-256 integrity")
	_, _ = fmt.Fprintln(w, "  canary-sim     [--scenario promote|fast-burn|latency] [--slo-bps 9990] [--json]")
	_, _ = fmt.Fprintln(w, "  version                                             Print semantic version")
}

func runDeploySelfTestCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("self-test", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "Emit machine-readable JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if err := ctx.Err(); err != nil {
		return 1
	}

	tmpDir, err := os.MkdirTemp("", "rawgo-deploy-selftest-*")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-deploy self-test: temp dir failed: %v\n", err)
		return 1
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	store, err := NewLayerStore(filepath.Join(tmpDir, "store"))
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-deploy self-test: store init failed: %v\n", err)
		return 1
	}

	baseLayer, err := store.BuildLayerFromFiles(map[string][]byte{
		"bin/server":     []byte("#!/bin/sh\necho v1\n"),
		"etc/legacy.cfg": []byte("deprecated=true\n"),
		"etc/app.cfg":    []byte("mode=base\n"),
	}, nil)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-deploy self-test: base layer failed: %v\n", err)
		return 1
	}

	overlayLayer, err := store.BuildLayerFromFiles(map[string][]byte{
		"bin/server":         []byte("#!/bin/sh\necho v2\n"),
		"etc/.wh.legacy.cfg": nil,
		"etc/app.cfg":        []byte("mode=production\n"),
	}, nil)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-deploy self-test: overlay layer failed: %v\n", err)
		return 1
	}

	if _, _, err := store.BuildManifest("rawgo/selftest:v2", OCIImageConfig{Entrypoint: []string{"/bin/server"}}, []OCIDescriptor{baseLayer, overlayLayer}, nil); err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-deploy self-test: manifest failed: %v\n", err)
		return 1
	}

	rootFS := filepath.Join(tmpDir, "rootfs")
	extracted, err := store.AssembleRootFS("rawgo/selftest:v2", rootFS)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-deploy self-test: AssembleRootFS failed: %v\n", err)
		return 1
	}
	if _, statErr := os.Stat(filepath.Join(rootFS, "etc", "legacy.cfg")); !os.IsNotExist(statErr) {
		_, _ = fmt.Fprintf(stderr, "rawgo-deploy self-test: whiteout failed to remove etc/legacy.cfg\n")
		return 1
	}

	_, escapeErr := store.BuildLayerFromFiles(map[string][]byte{"../../etc/passwd": []byte("bad")}, nil)
	escapeBlocked := errors.Is(escapeErr, ErrPathEscape)

	// Verify planted symlink rejection inside rootfs
	symlinkDir := filepath.Join(tmpDir, "symlink-rootfs")
	_ = os.MkdirAll(symlinkDir, 0o755)
	_ = os.Symlink(tmpDir, filepath.Join(symlinkDir, "etc"))
	_, symErr := store.AssembleRootFS("rawgo/selftest:v2", symlinkDir)
	symlinkBlocked := errors.Is(symErr, ErrUnsafeTarEntry)

	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	policy := DefaultMultiWindowBurnRatePolicy()
	policy.MinSamplesPerStep = 10
	policy.MinBurnRateSamples = 10
	ctrl, err := NewTrafficSplitCanaryController(policy, func() time.Time { return now })
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-deploy self-test: canary init failed: %v\n", err)
		return 1
	}
	initialBps := ctrl.CanaryWeightBps()
	for i := 0; i < 20; i++ {
		ctrl.RecordOutcome(CohortBaseline, false, 8*time.Millisecond)
		ctrl.RecordOutcome(CohortCanary, i < 5, 15*time.Millisecond) // 25% error rate -> 250x burn
	}
	dec, err := ctrl.Evaluate()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-deploy self-test: canary evaluate failed: %v\n", err)
		return 1
	}

	ok := escapeBlocked && symlinkBlocked && dec.RolledBack && dec.State == CanarySplitStateRolledBackFastBurn && len(extracted) == 2
	rep := DeploySelfTestReport{
		OK:                   ok,
		Version:              Version,
		StackedRootFSFiles:   extracted,
		WhiteoutRemovedFile:  "etc/legacy.cfg",
		PathEscapeBlocked:    escapeBlocked,
		SymlinkBlocked:       symlinkBlocked,
		CanaryInitialBps:     initialBps,
		CanaryFinalState:     dec.State,
		CanaryRolledBack:     dec.RolledBack,
		CanaryRollbackReason: dec.Reason,
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
	} else {
		_, _ = fmt.Fprintf(stdout, "rawgo-deploy self-test: ok=%v files=%v state=%s\n", rep.OK, rep.StackedRootFSFiles, rep.CanaryFinalState)
	}
	if !ok {
		return 1
	}
	return 0
}

func runDeployVerifyBundleCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("verify-bundle", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", "", "Path to OCI LayerStore root directory")
	tag := fs.String("tag", "", "Optional specific tag or manifest digest to verify")
	asJSON := fs.Bool("json", false, "Emit machine-readable JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*dir) == "" {
		_, _ = fmt.Fprintln(stderr, "rawgo-deploy verify-bundle: --dir is required")
		return 2
	}
	if err := ctx.Err(); err != nil {
		return 1
	}

	store, err := NewLayerStore(*dir)
	if err != nil {
		rep := BundleVerifyReport{OK: false, StoreDir: *dir, FailureMessages: []string{err.Error()}}
		emitBundleReport(stdout, rep, *asJSON)
		return 1
	}

	var tagsToCheck []string
	if strings.TrimSpace(*tag) != "" {
		tagsToCheck = []string{strings.TrimSpace(*tag)}
	} else {
		store.mu.RLock()
		for t := range store.tags {
			tagsToCheck = append(tagsToCheck, t)
		}
		store.mu.RUnlock()
		sort.Strings(tagsToCheck)
	}

	seenBlobs := make(map[string]struct{})
	var failures []string
	var verifiedTags []string

	for _, tName := range tagsToCheck {
		mDigest, manifest, ok := store.ResolveTag(tName)
		if !ok {
			failures = append(failures, fmt.Sprintf("tag %q not found", tName))
			continue
		}
		tagOK := true
		for _, dg := range append([]OCIDescriptor{{Digest: mDigest}, manifest.Config}, manifest.Layers...) {
			if _, ok := seenBlobs[dg.Digest]; ok {
				continue
			}
			if ok, vErr := store.VerifyBlob(dg.Digest); !ok || vErr != nil {
				tagOK = false
				failures = append(failures, fmt.Sprintf("blob %s failed verification: %v", dg.Digest, vErr))
				continue
			}
			seenBlobs[dg.Digest] = struct{}{}
		}
		if tagOK {
			verifiedTags = append(verifiedTags, tName)
		}
	}

	rep := BundleVerifyReport{
		OK:              len(failures) == 0,
		StoreDir:        *dir,
		VerifiedTags:    verifiedTags,
		VerifiedBlobs:   len(seenBlobs),
		StoreBytesUsed:  store.StoreBytesUsed(),
		FailureMessages: failures,
	}
	emitBundleReport(stdout, rep, *asJSON)
	if !rep.OK {
		return 1
	}
	return 0
}

func emitBundleReport(w io.Writer, rep BundleVerifyReport, asJSON bool) {
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
		return
	}
	_, _ = fmt.Fprintf(w, "rawgo-deploy verify-bundle: ok=%v tags=%d blobs=%d bytes=%d\n",
		rep.OK, len(rep.VerifiedTags), rep.VerifiedBlobs, rep.StoreBytesUsed)
}

func runDeployCanarySimCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("canary-sim", flag.ContinueOnError)
	fs.SetOutput(stderr)
	scenario := fs.String("scenario", "promote", "Simulation scenario: promote | fast-burn | latency")
	sloBps := fs.Int("slo-bps", 9990, "Availability SLO target in basis points [1..9999]")
	asJSON := fs.Bool("json", false, "Emit machine-readable JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if err := ctx.Err(); err != nil {
		return 1
	}

	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	policy := DefaultMultiWindowBurnRatePolicy()
	policy.AvailabilitySLOBps = *sloBps
	policy.MinSamplesPerStep = 10
	policy.MinBurnRateSamples = 10
	policy.MinBaselineSamples = 10

	ctrl, err := NewTrafficSplitCanaryController(policy, func() time.Time { return now })
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-deploy canary-sim: invalid policy: %v\n", err)
		return 2
	}

	sc := strings.ToLower(strings.TrimSpace(*scenario))
	var lastDec BurnRateDecision
	switch sc {
	case "promote":
		for step := 0; step < len(policy.TrafficStepsBps); step++ {
			for i := 0; i < 12; i++ {
				ctrl.RecordOutcome(CohortBaseline, false, 10*time.Millisecond)
				ctrl.RecordOutcome(CohortCanary, false, 11*time.Millisecond)
			}
			lastDec, _ = ctrl.Evaluate()
		}
	case "fast-burn":
		for i := 0; i < 20; i++ {
			ctrl.RecordOutcome(CohortBaseline, false, 10*time.Millisecond)
			ctrl.RecordOutcome(CohortCanary, i < 6, 12*time.Millisecond)
		}
		lastDec, _ = ctrl.Evaluate()
	case "latency":
		for i := 0; i < 20; i++ {
			ctrl.RecordOutcome(CohortBaseline, false, 10*time.Millisecond)
			ctrl.RecordOutcome(CohortCanary, false, 45*time.Millisecond)
		}
		lastDec, _ = ctrl.Evaluate()
	default:
		_, _ = fmt.Fprintf(stderr, "rawgo-deploy canary-sim: unknown --scenario %q (expected promote|fast-burn|latency)\n", *scenario)
		return 2
	}

	snap := ctrl.Snapshot()
	rep := CanarySimReport{
		OK:               true,
		Scenario:         sc,
		FinalState:       snap.State,
		FinalCanaryBps:   snap.CanaryWeightBps,
		FinalBaselineBps: snap.BaselineWeightBps,
		LastDecision:     lastDec,
		DecisionCount:    len(snap.Decisions),
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
	} else {
		_, _ = fmt.Fprintf(stdout, "rawgo-deploy canary-sim (%s): state=%s canary_bps=%d reason=%s\n",
			rep.Scenario, rep.FinalState, rep.FinalCanaryBps, rep.LastDecision.Reason)
	}
	return 0
}
