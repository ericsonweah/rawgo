package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/bson"
	"github.com/ericsonweah/rawgo/primitives/journal"
)

func TestRawGoCLIDoctorVerifyDepsAndScaffoldQualification(t *testing.T) {
	var out, errBuf bytes.Buffer

	// 1. Doctor command succeeds
	if code := Run([]string{"doctor"}, &out, &errBuf); code != 0 {
		t.Fatalf("doctor exited %d: %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "Status: OK") {
		t.Errorf("unexpected doctor output: %s", out.String())
	}

	// 2. Invalid command returns exit code 2 with actionable message
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"nonexistent-cmd"}, &out, &errBuf); code == 0 {
		t.Error("expected non-zero exit code for unknown command")
	}

	// 3. Scaffold generates a starter project AND we verify its generated output compiles,
	// passes tests, and has zero external dependencies!
	out.Reset()
	errBuf.Reset()
	targetDir := filepath.Join(t.TempDir(), "my-starter")
	if code := Run([]string{"scaffold", "--dir", targetDir, "--name", "opsstarter"}, &out, &errBuf); code != 0 {
		t.Fatalf("scaffold exited %d: %s", code, errBuf.String())
	}

	cmd := exec.Command("go", "test", "-v", "./...")
	cmd.Dir = targetDir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off", "GOTOOLCHAIN=local")
	testOut, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("generated starter failed 'go test ./...': %v\n%s", err, string(testOut))
	}
	if !strings.Contains(string(testOut), "PASS") {
		t.Errorf("expected PASS in starter test output: %s", string(testOut))
	}

	// Re-running scaffold in the same directory without --force must refuse to overwrite existing files
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"scaffold", "--dir", targetDir, "--name", "opsstarter"}, &out, &errBuf); code == 0 {
		t.Fatalf("expected scaffold without --force to refuse overwriting existing files")
	}
	if !strings.Contains(errBuf.String(), "already exists") {
		t.Fatalf("expected 'already exists' diagnostic, got: %s", errBuf.String())
	}

	// 4. Enterprise audit command passes across repository root
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"audit", "--root", "../../.."}, &out, &errBuf); code != 0 {
		t.Fatalf("audit exited %d: %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "audit PASSED") {
		t.Errorf("unexpected audit output: %s", out.String())
	}

	// 5. Routes command lists built-in MVC endpoints
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"routes"}, &out, &errBuf); code != 0 {
		t.Fatalf("routes exited %d: %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "system.health") || !strings.Contains(out.String(), "system.metrics") {
		t.Errorf("unexpected routes output: %s", out.String())
	}

	// 6. env-check command validates .env layers and .env.example contract safely
	envDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(envDir, ".env.example"), []byte("# @required\nAPP_NAME=demo\nPORT=8080\n"), 0o600)
	_ = os.WriteFile(filepath.Join(envDir, ".env"), []byte("APP_NAME=prod-demo\nPORT=9090\n"), 0o600)
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"env-check", "--dir", envDir, "--example", filepath.Join(envDir, ".env.example"), "--strict-perms"}, &out, &errBuf); code != 0 {
		t.Fatalf("env-check exited %d: %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "env-check OK") {
		t.Errorf("unexpected env-check output: %s", out.String())
	}

	// 7. config-check command validates MVC layered config and emits redacted JSON diagnostics
	cfgDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(cfgDir, "config.json"), []byte(`{
		"app": {"name": "CLIConfigDemo", "secret": "cli-secret-value-12345678", "data_dir": "/tmp/cli-data"}
	}`), 0o600)
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"config-check", "--dir", cfgDir, "--env", "development"}, &out, &errBuf); code != 0 {
		t.Fatalf("config-check exited %d: %s", code, errBuf.String())
	}
	if strings.Contains(out.String(), "cli-secret-value-12345678") || !strings.Contains(out.String(), "[REDACTED]") {
		t.Fatalf("config-check output failed redaction check: %s", out.String())
	}

	// 8. bson-inspect command validates .bson binary stream and emits Canonical Extended JSON v2
	bsonFile := filepath.Join(t.TempDir(), "sample.bson")
	sampleBSON, err := bson.Marshal(bson.D{
		{Key: "_id", Value: bson.MustObjectIDFromHex("507f1f77bcf86cd799439011")},
		{Key: "price", Value: bson.MustParseDecimal128("42.50")},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(bsonFile, sampleBSON, 0o600)
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"bson-inspect", "--in", bsonFile, "--mode", "canonical", "--strict"}, &out, &errBuf); code != 0 {
		t.Fatalf("bson-inspect exited %d: %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), `"$numberDecimal":"42.50"`) {
		t.Fatalf("unexpected bson-inspect output: %s", out.String())
	}

	// 9. mongo-ping --self-test verifies native wire protocol handshake, SCRAM-SHA-256 auth, and redaction
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"mongo-ping", "--self-test"}, &out, &errBuf); code != 0 {
		t.Fatalf("mongo-ping --self-test exited %d: %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "mongo-ping OK") || strings.Contains(out.String(), "cli_secret_2026") {
		t.Fatalf("unexpected mongo-ping output: %s", out.String())
	}

	// 10. jwt-inspect decodes a compact JWT with explicit UNVERIFIED warning
	out.Reset()
	errBuf.Reset()
	sampleJWT := "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiJ1c2VyLWNsaSIsImlzcyI6InJhd2dvLmxvY2FsIn0.dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	if code := Run([]string{"jwt-inspect", "--token", sampleJWT}, &out, &errBuf); code != 0 {
		t.Fatalf("jwt-inspect exited %d: %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), `"verified": false`) || !strings.Contains(out.String(), `"user-cli"`) {
		t.Fatalf("unexpected jwt-inspect output: %s", out.String())
	}

	// 11. fake-dataset generates deterministic, referentially valid relational JSON fixtures
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"fake-dataset", "--seed", "2026", "--locale", "en_US", "--format", "json"}, &out, &errBuf); code != 0 {
		t.Fatalf("fake-dataset exited %d: %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), `"seed": 2026`) || !strings.Contains(out.String(), `"companies"`) {
		t.Fatalf("unexpected fake-dataset output: %s", out.String())
	}

	// 12. completion and __complete commands powered by rawgo-console
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"completion", "zsh"}, &out, &errBuf); code != 0 {
		t.Fatalf("completion zsh exited %d: %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "#compdef rawgo") {
		t.Fatalf("unexpected zsh completion script: %s", out.String())
	}
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"__complete", "--", "doc"}, &out, &errBuf); code != 0 {
		t.Fatalf("__complete exited %d: %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "doctor\t") {
		t.Fatalf("unexpected __complete output: %s", out.String())
	}

	// 13. journal-inspect verifies a rawgo-journal directory via CLI
	jDir := t.TempDir()
	jInst, err := journal.Open(jDir)
	if err != nil {
		t.Fatalf("journal.Open: %v", err)
	}
	_, _ = jInst.AppendBytes(context.Background(), []byte("cli-inspect-record"))
	_ = jInst.Close()
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"journal-inspect", "--dir", jDir, "--action", "verify"}, &out, &errBuf); code != 0 {
		t.Fatalf("journal-inspect verify exited %d: %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), `"valid": true`) || !strings.Contains(out.String(), `"records_verified": 1`) {
		t.Fatalf("unexpected journal-inspect output: %s", out.String())
	}

	// 14. reconcile-inspect --self-test verifies rawgo-reconcile convergence and shutdown via CLI
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"reconcile-inspect", "--self-test"}, &out, &errBuf); code != 0 {
		t.Fatalf("reconcile-inspect --self-test exited %d: %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), `"self_test": "PASS"`) || !strings.Contains(out.String(), `"phase": "converged"`) {
		t.Fatalf("unexpected reconcile-inspect output: %s", out.String())
	}

	// 15. concurrency-inspect --self-test verifies rawgo-concurrency executor, group, pipeline & budget via CLI
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"concurrency-inspect", "--self-test"}, &out, &errBuf); code != 0 {
		t.Fatalf("concurrency-inspect --self-test exited %d: %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), `"self_test": "PASS"`) || !strings.Contains(out.String(), `"clean": true`) {
		t.Fatalf("unexpected concurrency-inspect output: %s", out.String())
	}
}

func TestRawGoCLIIsomorphicCommands(t *testing.T) {
	var out, errBuf bytes.Buffer

	// 1. make:universal-view generates Go builder, SSR template with hydration markers, and browser companion
	uvDir := filepath.Join(t.TempDir(), "views")
	if code := Run([]string{"make:universal-view", "--dir", uvDir, "--name", "studio.workspace"}, &out, &errBuf); code != 0 {
		t.Fatalf("make:universal-view exited %d: %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), `"view_name": "studio.workspace"`) || !strings.Contains(out.String(), `"state_sha256"`) {
		t.Fatalf("unexpected make:universal-view output: %s", out.String())
	}
	for _, f := range []string{"studio_workspace_universal_view.go", "studio_workspace.rawgo.html", "studio_workspace.companion.js"} {
		if _, err := os.Stat(filepath.Join(uvDir, f)); err != nil {
			t.Fatalf("expected generated file %s: %v", f, err)
		}
	}
	// Refuses overwrite without --force
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"make:universal-view", "--dir", uvDir, "--name", "studio.workspace"}, &out, &errBuf); code == 0 {
		t.Fatalf("expected make:universal-view without --force to refuse overwrite")
	}

	// 2. make:live generates a rawgo-live component and progressive-enhancement browser companion
	liveDir := filepath.Join(t.TempDir(), "live")
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"make:live", "--dir", liveDir, "--name", "ProposalCounter"}, &out, &errBuf); code != 0 {
		t.Fatalf("make:live exited %d: %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), `"component": "ProposalCounterLiveComponent"`) {
		t.Fatalf("unexpected make:live output: %s", out.String())
	}
	for _, f := range []string{"proposal_counter_live.go", "proposal_counter_live.companion.js"} {
		if _, err := os.Stat(filepath.Join(liveDir, f)); err != nil {
			t.Fatalf("expected generated live file %s: %v", f, err)
		}
	}

	// 3. export:schemas exports portable IsomorphicSchema JSON, data-live-forms payload, and HTML5 constraint attributes
	schemaFile := filepath.Join(t.TempDir(), "proposal.schema.json")
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"export:schemas", "--preset", "proposal", "--name", "articleProposal", "--out", schemaFile}, &out, &errBuf); code != 0 {
		t.Fatalf("export:schemas exited %d: %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), `"name": "articleProposal"`) || !strings.Contains(out.String(), `"data_live_forms_json"`) {
		t.Fatalf("unexpected export:schemas output: %s", out.String())
	}
	if _, err := os.Stat(schemaFile); err != nil {
		t.Fatalf("expected exported schema file %s: %v", schemaFile, err)
	}

	// 4. studio --self-test verifies the full-stack Isomorphic Studio across all 5 pillars
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"studio", "--self-test"}, &out, &errBuf); code != 0 {
		t.Fatalf("studio --self-test exited %d: %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), `"self_test": "PASS"`) || !strings.Contains(out.String(), `"universal_view_sha256"`) || !strings.Contains(out.String(), `"mongo"`) {
		t.Fatalf("unexpected studio --self-test output: %s", out.String())
	}
}

func TestRawGoCLI_AI_Search_AndReleasePrepareSelfTests(t *testing.T) {
	var out, errBuf bytes.Buffer

	// 1. ai-inspect --self-test
	if code := Run([]string{"ai-inspect", "--self-test"}, &out, &errBuf); code != 0 {
		t.Fatalf("ai-inspect --self-test exited %d: %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), `"self_test": "PASS"`) || !strings.Contains(out.String(), `"gemini-3.8-flash"`) {
		t.Fatalf("unexpected ai-inspect output: %s", out.String())
	}

	// 2. search-inspect --self-test
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"search-inspect", "--self-test"}, &out, &errBuf); code != 0 {
		t.Fatalf("search-inspect --self-test exited %d: %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), `"self_test": "PASS"`) || !strings.Contains(out.String(), `"top_hit": "d1"`) {
		t.Fatalf("unexpected search-inspect output: %s", out.String())
	}

	// 3. release-prepare --self-test rehearses namespace rewrite across all primitives + mvc + frontend
	primMods, globErr := filepath.Glob("../../../primitives/*/go.mod")
	if globErr != nil || len(primMods) == 0 {
		t.Fatalf("failed counting primitives/*/go.mod: %v", globErr)
	}
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"release-prepare", "--self-test"}, &out, &errBuf); code != 0 {
		t.Fatalf("release-prepare --self-test exited %d: %s", code, errBuf.String())
	}
	expectedCountField := fmt.Sprintf(`"primitive_count": %d`, len(primMods))
	if !strings.Contains(out.String(), `"self_test": "PASS"`) || !strings.Contains(out.String(), expectedCountField) {
		t.Fatalf("unexpected release-prepare --self-test output (expected %s): %s", expectedCountField, out.String())
	}

	// 4. Next-frontier inspect commands (i18n, feature, vector, pdf, image, storage)
	for _, sub := range []string{"i18n-inspect", "feature-inspect", "vector-inspect", "pdf-inspect", "image-inspect", "storage-inspect"} {
		out.Reset()
		errBuf.Reset()
		if code := Run([]string{sub, "--self-test", "--json"}, &out, &errBuf); code != 0 {
			t.Fatalf("%s exited %d: %s", sub, code, errBuf.String())
		}
		if !strings.Contains(out.String(), `"self_test": "PASS"`) {
			t.Fatalf("expected self_test PASS for %s, got: %s", sub, out.String())
		}
	}
}

func TestRawGoCLINextLevelThreeTracks(t *testing.T) {
	var out, errBuf bytes.Buffer

	for _, sub := range []string{
		"lsp",
		"typegen",
		"dev",
		"sqlite-inspect",
		"mcp-inspect",
		"h3-inspect",
	} {
		out.Reset()
		errBuf.Reset()
		if code := Run([]string{sub, "--self-test", "--json"}, &out, &errBuf); code != 0 {
			t.Fatalf("%s --self-test --json exited %d: %s", sub, code, errBuf.String())
		}
		if !strings.Contains(out.String(), `"status": "ok"`) && !strings.Contains(out.String(), `"self_test": "PASS"`) {
			t.Fatalf("unexpected %s --self-test output: %s", sub, out.String())
		}
	}

	// Verify scaffold --profile core generates a lean 20-primitive Core Kernel starter that passes go test offline
	coreStarterDir := filepath.Join(t.TempDir(), "core-starter")
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"scaffold", "--dir", coreStarterDir, "--name", "leanapp", "--profile", "core", "--rawgo-root", "../../.."}, &out, &errBuf); code != 0 {
		t.Fatalf("scaffold --profile core exited %d: %s", code, errBuf.String())
	}

	tidyCmd := exec.Command("go", "mod", "tidy")
	tidyCmd.Dir = coreStarterDir
	tidyCmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off", "GOTOOLCHAIN=local", "CGO_ENABLED=0")
	if tidyOut, err := tidyCmd.CombinedOutput(); err != nil {
		t.Fatalf("core starter go mod tidy failed: %v\n%s", err, string(tidyOut))
	}

	testCmd := exec.Command("go", "test", "-v", "./...")
	testCmd.Dir = coreStarterDir
	testCmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off", "GOTOOLCHAIN=local", "CGO_ENABLED=0")
	if testOut, err := testCmd.CombinedOutput(); err != nil {
		t.Fatalf("core starter go test failed: %v\n%s", err, string(testOut))
	}
}

func TestRawGoCLIGoStrengthsInspectAndBoundaryAudits(t *testing.T) {
	var out, errBuf bytes.Buffer

	for _, sub := range []string{
		"raft-inspect",
		"stream-inspect",
		"observe-inspect",
		"gossip-inspect",
		"actor-inspect",
		"tsdb-inspect",
		"lsm-inspect",
		"mesh-inspect",
		"crdt-inspect",
		"discovery-inspect",
	} {
		out.Reset()
		errBuf.Reset()
		if code := Run([]string{sub, "--self-test", "--json"}, &out, &errBuf); code != 0 {
			t.Fatalf("%s --self-test --json exited %d: %s", sub, code, errBuf.String())
		}
		if !strings.Contains(out.String(), `"self_test": "PASS"`) {
			t.Fatalf("expected self_test PASS for %s, got: %s", sub, out.String())
		}
	}

	// Verify cross-tag AST audit rejects CGo import "C" even under a foreign OS build tag!
	fakePrim := t.TempDir()
	_ = os.WriteFile(filepath.Join(fakePrim, "go.mod"), []byte("module github.com/ericsonweah/rawgo/primitives/fake\n\ngo 1.27\n"), 0o600)
	_ = os.WriteFile(filepath.Join(fakePrim, "cgo_windows.go"), []byte("//go:build windows\n\npackage fake\n\nimport \"C\"\n"), 0o600)
	if _, err := auditModuleASTAllBuildTags(fakePrim, false); err == nil {
		t.Fatal("expected auditModuleASTAllBuildTags to reject CGo import \"C\" under //go:build windows")
	}

	// Verify cross-tag AST audit rejects inter-primitive import inside primitives/*
	_ = os.Remove(filepath.Join(fakePrim, "cgo_windows.go"))
	_ = os.WriteFile(filepath.Join(fakePrim, "sibling_linux.go"), []byte("//go:build linux\n\npackage fake\n\nimport _ \"github.com/ericsonweah/rawgo/primitives/store\"\n"), 0o600)
	if _, err := auditModuleASTAllBuildTags(fakePrim, false); err == nil {
		t.Fatal("expected auditModuleASTAllBuildTags to reject sibling primitive import")
	}

	// Verify pure-Go frontend audit rejects external CDN ESM specifiers and unprefixed Node built-ins in browser paths,
	// while permitting unprefixed Node built-ins inside non-browser /ssr/ modules.
	fakeRoot := t.TempDir()
	_ = os.MkdirAll(filepath.Join(fakeRoot, "frontend"), 0o750)
	_ = os.WriteFile(filepath.Join(fakeRoot, "frontend", "bad.js"), []byte("import React from 'https://esm.sh/react';\n"), 0o600)
	if _, _, err := auditFrontendZeroThirdParty(fakeRoot); err == nil {
		t.Fatal("expected auditFrontendZeroThirdParty to reject CDN ESM import")
	}
	_ = os.WriteFile(filepath.Join(fakeRoot, "frontend", "bad.js"), []byte("import http from 'http';\n"), 0o600)
	if _, _, err := auditFrontendZeroThirdParty(fakeRoot); err == nil {
		t.Fatal("expected auditFrontendZeroThirdParty to reject unprefixed Node built-in in browser root")
	}
	_ = os.Remove(filepath.Join(fakeRoot, "frontend", "bad.js"))
	_ = os.MkdirAll(filepath.Join(fakeRoot, "frontend", "ssr"), 0o750)
	_ = os.WriteFile(filepath.Join(fakeRoot, "frontend", "ssr", "App.js"), []byte("/**\n * @example\n * import x from 'foo-pkg';\n */\nimport http from 'http';\n"), 0o600)
	if _, jsCount, err := auditFrontendZeroThirdParty(fakeRoot); err != nil || jsCount != 1 {
		t.Fatalf("expected SSR built-in + JSDoc comment to pass pure-Go frontend audit (count=%d): %v", jsCount, err)
	}
}

func TestScaffoldCoreProfileWithAdminPack(t *testing.T) {
	var out, errBuf bytes.Buffer
	targetDir := filepath.Join(t.TempDir(), "my-press")
	repoRoot, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	if code := Run([]string{
		"scaffold",
		"--dir", targetDir,
		"--name", "mypress",
		"--profile", "core",
		"--packs", "admin",
		"--rawgo-root", repoRoot,
	}, &out, &errBuf); code != 0 {
		t.Fatalf("scaffold --profile core --packs admin exited %d: %s", code, errBuf.String())
	}

	tidyCmd := exec.Command("go", "mod", "tidy")
	tidyCmd.Dir = targetDir
	tidyCmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOWORK=off", "GOPROXY=off", "GOSUMDB=off", "GOTOOLCHAIN=local")
	if tidyOut, tErr := tidyCmd.CombinedOutput(); tErr != nil {
		t.Fatalf("generated core+admin starter failed 'go mod tidy': %v\n%s", tErr, string(tidyOut))
	}

	testCmd := exec.Command("go", "test", "-v", "./...")
	testCmd.Dir = targetDir
	testCmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOWORK=off", "GOPROXY=off", "GOSUMDB=off", "GOTOOLCHAIN=local")
	testOut, err := testCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("generated core+admin starter failed 'go test ./...': %v\n%s", err, string(testOut))
	}
	if !strings.Contains(string(testOut), "PASS") {
		t.Fatalf("expected PASS in generated core+admin starter tests: %s", string(testOut))
	}
}



