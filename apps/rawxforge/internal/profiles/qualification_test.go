package profiles_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
)

func TestQualificationEvidenceEvaluationAndEnabledProfiles(t *testing.T) {
	// 1. EnabledCatalog & ParseEnabledProfilesEnv
	if scope := profiles.DeclaredScopeCount(); scope != 8 {
		t.Fatalf("expected DeclaredScopeCount=8, got %d", scope)
	}
	all := profiles.EnabledCatalog(nil, false)
	if len(all) != 8 {
		t.Fatalf("expected 8 unrestricted profiles, got %d", len(all))
	}
	list, restricted := profiles.ParseEnabledProfilesEnv("nexosjs, rawnode/v1, rawgo")
	if !restricted || len(list) != 3 {
		t.Fatalf("unexpected ParseEnabledProfilesEnv result: %v (restricted=%v)", list, restricted)
	}
	sub := profiles.EnabledCatalog(list, restricted)
	if len(sub) != 3 || sub[0].Framework != domain.FrameworkNexosJS || sub[1].Framework != domain.FrameworkRawNode || sub[2].Framework != domain.FrameworkRawGo {
		t.Fatalf("unexpected filtered catalog: %+v", sub)
	}
	noneList, noneRestricted := profiles.ParseEnabledProfilesEnv("none")
	if !noneRestricted || len(profiles.EnabledCatalog(noneList, noneRestricted)) != 0 {
		t.Fatalf("expected 'none' to yield 0 selectable profiles")
	}

	// 2. Real config/qualification_evidence.v1.json evaluation across targets
	manifestPath := filepath.Join("..", "..", "config", "qualification_evidence.v1.json")
	manifest := profiles.LoadQualificationManifest(manifestPath)
	if manifest.LoadError != "" {
		t.Fatalf("LoadQualificationManifest(%s) error: %s", manifestPath, manifest.LoadError)
	}
	if len(manifest.Records) != 26 {
		t.Fatalf("expected 26 recorded qualification entries in manifest (24 base 8x3 darwin/amd64 + linux/amd64 + linux/arm64 plus 2 deep-dive Linux entries), got %d", len(manifest.Records))
	}

	nexosContract, err := profiles.ResolveByFramework(domain.FrameworkNexosJS)
	if err != nil {
		t.Fatalf("ResolveByFramework(nexosjs): %v", err)
	}
	rawcppContract, err := profiles.ResolveByFramework(domain.FrameworkRawCPP)
	if err != nil {
		t.Fatalf("ResolveByFramework(rawcpp): %v", err)
	}

	// Verified targets (darwin/amd64, ubuntu/amd64 -> linux/amd64, ubuntu/arm64 -> linux/arm64) -> Qualified
	for _, tgt := range [][2]string{{"darwin", "amd64"}, {"ubuntu", "amd64"}, {"ubuntu", "arm64"}} {
		evalNexos := profiles.EvaluateProfileQualification(nexosContract, manifest, tgt[0], tgt[1], false)
		if !evalNexos.IsQualified || evalNexos.BadgeLabel != "Qualified" || len(evalNexos.MissingStages) != 0 {
			t.Fatalf("expected nexosjs %s/%s to be Qualified, got %+v", tgt[0], tgt[1], evalNexos)
		}
		evalCpp := profiles.EvaluateProfileQualification(rawcppContract, manifest, tgt[0], tgt[1], false)
		if !evalCpp.IsQualified || evalCpp.BadgeLabel != "Qualified" || len(evalCpp.MissingStages) != 0 {
			t.Fatalf("expected patched rawcpp %s/%s to be Qualified, got %+v", tgt[0], tgt[1], evalCpp)
		}
	}

	// Unexecuted target (darwin/arm64) -> Qualification pending (never falsely Qualified)
	evalDarwinArm := profiles.EvaluateProfileQualification(nexosContract, manifest, "darwin", "arm64", false)
	if evalDarwinArm.IsQualified || evalDarwinArm.BadgeLabel != "Qualification pending" {
		t.Fatalf("expected nexosjs darwin/arm64 to be Qualification pending, got %+v", evalDarwinArm)
	}
	if len(evalDarwinArm.OtherVerifiedTargets) != 3 {
		t.Fatalf("expected OtherVerifiedTargets to list darwin/amd64, linux/amd64, and linux/arm64, got %v", evalDarwinArm.OtherVerifiedTargets)
	}

	// Custom service build override -> Qualification pending even on verified target
	evalOverride := profiles.EvaluateProfileQualification(nexosContract, manifest, "darwin", "amd64", true)
	if evalOverride.IsQualified || evalOverride.BadgeLabel != "Qualification pending" {
		t.Fatalf("expected custom override to invalidate Qualified badge, got %+v", evalOverride)
	}

	// 3. Synthetic fixture classifications: fixture_only, placeholder, incomplete, missing, corrupt
	tmpDir := t.TempDir()
	missingManifest := profiles.LoadQualificationManifest(filepath.Join(tmpDir, "nonexistent.json"))
	if ev := profiles.EvaluateProfileQualification(nexosContract, missingManifest, "darwin", "amd64", false); ev.IsQualified || ev.BadgeLabel != "Qualification pending" {
		t.Fatalf("expected missing manifest to yield Qualification pending, got %+v", ev)
	}

	corruptPath := filepath.Join(tmpDir, "corrupt.json")
	_ = os.WriteFile(corruptPath, []byte("{not-valid-json"), 0o600)
	corruptManifest := profiles.LoadQualificationManifest(corruptPath)
	if ev := profiles.EvaluateProfileQualification(nexosContract, corruptManifest, "darwin", "amd64", false); ev.IsQualified || ev.BadgeLabel != "Unavailable evidence" {
		t.Fatalf("expected corrupt manifest to yield Unavailable evidence, got %+v", ev)
	}

	mixed := profiles.QualificationManifest{
		SchemaVersion: "rawx.qualification/v1",
		Records: []profiles.QualificationRecord{
			{
				Framework:     domain.FrameworkRawNode,
				ProfileName:   profiles.ProfileRawNodeV1,
				ProfileSchema: "rawx.profile/v1",
				TargetOS:      "darwin",
				TargetArch:    "amd64",
				EvidenceKind:  profiles.EvidenceFixtureOnly,
				Result:        "passed",
			},
			{
				Framework:     domain.FrameworkRawGo,
				ProfileName:   profiles.ProfileRawGoV1,
				ProfileSchema: "rawx.profile/v1",
				TargetOS:      "darwin",
				TargetArch:    "amd64",
				EvidenceKind:  profiles.EvidenceRealQualification,
				Result:        "passed",
				Checks: []profiles.QualificationCheck{
					{Stage: "build", Status: "passed"},
					{Stage: "start", Status: "passed"},
					{Stage: "health", Status: "passed"},
					// missing update & rollback!
				},
			},
			{
				Framework:     domain.FrameworkRawPHP,
				ProfileName:   profiles.ProfileRawPHPV1,
				ProfileSchema: "rawx.profile/v1",
				TargetOS:      "darwin",
				TargetArch:    "amd64",
				EvidenceKind:  profiles.EvidencePlaceholder,
				Result:        "pending",
			},
			{
				Framework:     domain.FrameworkRawCPP,
				ProfileName:   profiles.ProfileRawCPPV1,
				ProfileSchema: "rawx.profile/v1",
				TargetOS:      "linux",
				TargetArch:    "riscv64",
				EvidenceKind:  profiles.EvidenceRealQualification,
				Result:        "failed",
			},
		},
	}
	mixedPath := filepath.Join(tmpDir, "mixed.json")
	rawMixed, _ := json.Marshal(mixed)
	_ = os.WriteFile(mixedPath, rawMixed, 0o600)
	loadedMixed := profiles.LoadQualificationManifest(mixedPath)

	rawNodeC, _ := profiles.ResolveByFramework(domain.FrameworkRawNode)
	if ev := profiles.EvaluateProfileQualification(rawNodeC, loadedMixed, "darwin", "amd64", false); ev.IsQualified || ev.BadgeLabel != "Fixture-only" {
		t.Fatalf("expected rawnode fixture_only label, got %+v", ev)
	}
	rawGoC, _ := profiles.ResolveByFramework(domain.FrameworkRawGo)
	if ev := profiles.EvaluateProfileQualification(rawGoC, loadedMixed, "darwin", "amd64", false); ev.IsQualified || ev.BadgeLabel != "Incomplete evidence" || len(ev.MissingStages) != 2 {
		t.Fatalf("expected rawgo missing update+rollback to yield Incomplete evidence, got %+v", ev)
	}
	rawPHPC, _ := profiles.ResolveByFramework(domain.FrameworkRawPHP)
	if ev := profiles.EvaluateProfileQualification(rawPHPC, loadedMixed, "darwin", "amd64", false); ev.IsQualified || ev.BadgeLabel != "Placeholder evidence" {
		t.Fatalf("expected rawphp placeholder label, got %+v", ev)
	}
	if ev := profiles.EvaluateProfileQualification(rawcppContract, loadedMixed, "linux", "riscv64", false); ev.IsQualified || ev.BadgeLabel != "Verification failed" {
		t.Fatalf("expected recorded failure to report Verification failed, got %+v", ev)
	}
}
