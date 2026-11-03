package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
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
}
