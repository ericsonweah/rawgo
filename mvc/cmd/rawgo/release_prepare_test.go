package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStripGoModReplacesAndTwoPhaseTagPlan(t *testing.T) {
	sampleMod := `module example.org/acme/mvc

go 1.27

require (
	example.org/acme/primitives/auth v0.3.0
	example.org/acme/primitives/sqlite v0.2.0
)

replace example.org/acme/primitives/solo => ../primitives/solo

replace (
	example.org/acme/primitives/auth => ../primitives/auth
	// comment inside replace block
	example.org/acme/primitives/sqlite => ../primitives/sqlite
)
`
	cleaned, removed := stripGoModReplaces(sampleMod)
	if removed != 3 {
		t.Fatalf("expected 3 removed replace directives, got %d:\n%s", removed, cleaned)
	}
	if strings.Contains(cleaned, "replace") {
		t.Fatalf("cleaned go.mod still contains replace:\n%s", cleaned)
	}
	if !strings.Contains(cleaned, "example.org/acme/primitives/sqlite v0.2.0") {
		t.Fatalf("cleaned go.mod lost require entry:\n%s", cleaned)
	}

	// Verify scaffold --profile core --packs ops,observability,commerce --strip-local-replaces
	tplDir := filepath.Join(t.TempDir(), "core-packs-app")
	var out, errBuf bytes.Buffer
	if code := Run([]string{
		"scaffold",
		"--dir", tplDir,
		"--name", "merchantportal",
		"--profile", "core",
		"--packs", "ops,observability,commerce",
		"--module-prefix", "example.org/acme",
		"--strip-local-replaces",
	}, &out, &errBuf); code != 0 {
		t.Fatalf("scaffold --strip-local-replaces failed (%d): %s", code, errBuf.String())
	}
	if err := assertNoGoModReplaceDirectives(filepath.Join(tplDir, "go.mod")); err != nil {
		t.Fatalf("expected zero replace directives in scaffolded go.mod: %v", err)
	}
	mainSrc, err := os.ReadFile(filepath.Join(tplDir, "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"example.org/acme/mvc/packs/ops"`,
		`"example.org/acme/mvc/packs/observability"`,
		`"example.org/acme/mvc/packs/commerce"`,
		`opspack.New()`,
		`observabilitypack.New()`,
		`commercepack.New()`,
	} {
		if !strings.Contains(string(mainSrc), want) {
			t.Fatalf("expected %s in generated main.go:\n%s", want, string(mainSrc))
		}
	}

	// Verify release-prepare staging with --strip-local-replaces emits TAG_PLAN.json & strips replaces
	stageOut := filepath.Join(t.TempDir(), "stage")
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{
		"release-prepare",
		"--root", "../../..",
		"--out", stageOut,
		"--target-namespace", "example.org/acme",
		"--mvc-version", "v0.2.0",
		"--strip-local-replaces",
	}, &out, &errBuf); code != 0 {
		t.Fatalf("release-prepare --strip-local-replaces failed (%d): %s", code, errBuf.String())
	}

	if err := assertNoGoModReplaceDirectives(filepath.Join(stageOut, "mvc", "go.mod")); err != nil {
		t.Fatalf("staged mvc/go.mod still has replace directives: %v", err)
	}
	if err := assertNoGoModReplaceDirectives(filepath.Join(stageOut, "templates", "core", "go.mod")); err != nil {
		t.Fatalf("staged templates/core/go.mod still has replace directives: %v", err)
	}
	if err := assertNoGoModReplaceDirectives(filepath.Join(stageOut, "templates", "mvc", "go.mod")); err != nil {
		t.Fatalf("staged templates/mvc/go.mod still has replace directives: %v", err)
	}

	rawPlan, err := os.ReadFile(filepath.Join(stageOut, "TAG_PLAN.json"))
	if err != nil {
		t.Fatalf("missing TAG_PLAN.json: %v", err)
	}
	var plan ReleaseTagPlan
	if err := json.Unmarshal(rawPlan, &plan); err != nil {
		t.Fatalf("invalid TAG_PLAN.json: %v", err)
	}
	if len(plan.Phases) != 2 || !plan.Phases[0].Parallelizable || plan.Phases[1].Parallelizable {
		t.Fatalf("unexpected tag phases: %+v", plan.Phases)
	}
	if len(plan.Phases[0].Tags) == 0 || !strings.HasPrefix(plan.Phases[0].Tags[0].GitTag, "primitives/") {
		t.Fatalf("unexpected phase-1 tag format: %+v", plan.Phases[0])
	}
	if len(plan.Phases[1].Tags) != 1 || plan.Phases[1].Tags[0].GitTag != "mvc/v0.2.0" || plan.Phases[1].Tags[0].DependsOnPhase != 1 {
		t.Fatalf("unexpected phase-2 mvc tag: %+v", plan.Phases[1])
	}

	rawManifest, err := os.ReadFile(filepath.Join(stageOut, "RELEASE_MANIFEST.json"))
	if err != nil {
		t.Fatalf("missing RELEASE_MANIFEST.json: %v", err)
	}
	var relManifest ReleaseManifest
	if err := json.Unmarshal(rawManifest, &relManifest); err != nil {
		t.Fatalf("invalid RELEASE_MANIFEST.json: %v", err)
	}
	if len(relManifest.FrontendPackages) == 0 || relManifest.FrontendPackages[0] != "@rawgo/frontend@1.13.0" {
		t.Fatalf("expected @rawgo/frontend@1.13.0 in RELEASE_MANIFEST.json, got %+v", relManifest.FrontendPackages)
	}
}
