package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/boundary"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/providers"
)

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	orig := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stdout = w
	defer func() { os.Stdout = orig }()

	fn()
	_ = w.Close()

	var buf bytes.Buffer
	if _, err := io.Copy(&buf, r); err != nil {
		t.Fatalf("io.Copy: %v", err)
	}
	_ = r.Close()
	return buf.String()
}

func TestControlPlaneCLISubcommands(t *testing.T) {
	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("Abs(appRoot): %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("Abs(rawgoRoot): %v", err)
	}

	// 1. verify-boundaries
	boundOut := captureStdout(t, func() {
		runVerifyBoundaries([]string{"--rawgo-root", rawgoRoot, "--app-root", appRoot})
	})
	var boundRep boundary.Report
	if err := json.Unmarshal([]byte(boundOut), &boundRep); err != nil {
		t.Fatalf("unmarshal verify-boundaries output: %v\n%s", err, boundOut)
	}
	if !boundRep.OK || len(boundRep.Violations) > 0 {
		t.Fatalf("verify-boundaries failed: %+v", boundRep)
	}

	// 2. doctor
	docOut := captureStdout(t, func() {
		runDoctor([]string{"--rawgo-root", rawgoRoot})
	})
	var docRep profiles.HostEnvironmentReport
	if err := json.Unmarshal([]byte(docOut), &docRep); err != nil {
		t.Fatalf("unmarshal doctor output: %v\n%s", err, docOut)
	}
	if len(docRep.Frameworks) != 8 {
		t.Fatalf("expected 8 frameworks in doctor output, got %d", len(docRep.Frameworks))
	}

	// 3. mint-agent-token (--host-id alias)
	tokOut := captureStdout(t, func() {
		runMintAgentToken([]string{"--host-id", "srv_cli_test_01"})
	})
	var cred providers.IssuedHostCredential
	if err := json.Unmarshal([]byte(tokOut), &cred); err != nil {
		t.Fatalf("unmarshal mint-agent-token output: %v\n%s", err, tokOut)
	}
	if cred.TokenID == "" || !strings.HasPrefix(cred.RawToken, "rfa_srvclitest01_") || len(cred.TokenSHA256) != 64 {
		t.Fatalf("unexpected minted credential: %+v", cred)
	}

	// 4. bootstrap-admin -> reconcile -> export roundtrip
	dataDir := filepath.Join(t.TempDir(), "cp-state")
	// Initialize once via runReconcile to create bootstrap.token
	recInitOut := captureStdout(t, func() {
		runReconcile([]string{"--app-root", appRoot, "--data-dir", dataDir})
	})
	if !strings.Contains(recInitOut, `"ok": true`) {
		t.Fatalf("unexpected initial reconcile output: %s", recInitOut)
	}
	setupTokBytes, err := os.ReadFile(filepath.Join(dataDir, "bootstrap.token"))
	if err != nil {
		t.Fatalf("read bootstrap.token: %v", err)
	}
	setupTok := strings.TrimSpace(string(setupTokBytes))

	bootOut := captureStdout(t, func() {
		runBootstrapAdmin([]string{
			"--app-root", appRoot,
			"--data-dir", dataDir,
			"--setup-token", setupTok,
			"--email", "cli-admin@firstprinciple.local",
			"--password", "CliAdminStrongPass!2026",
			"--name", "CLI Admin",
			"--org", "CLI Verification Org",
		})
	})
	var bootPayload struct {
		OK           bool `json:"ok"`
		Organization struct {
			OrgID string `json:"org_id"`
		} `json:"organization"`
	}
	if err := json.Unmarshal([]byte(bootOut), &bootPayload); err != nil || !bootPayload.OK || bootPayload.Organization.OrgID == "" {
		t.Fatalf("bootstrap-admin output invalid: err=%v out=%s", err, bootOut)
	}

	exportTarPath := filepath.Join(t.TempDir(), "bundle", "offboard.tar.gz")
	expOut := captureStdout(t, func() {
		runExport([]string{
			"--app-root", appRoot,
			"--data-dir", dataDir,
			"--org-id", bootPayload.Organization.OrgID,
			"--email", "cli-admin@firstprinciple.local",
			"--password", "CliAdminStrongPass!2026",
			"--out", exportTarPath,
		})
	})
	if !strings.Contains(expOut, "Wrote standalone offboarding bundle") {
		t.Fatalf("unexpected export output: %s", expOut)
	}
	if st, err := os.Stat(exportTarPath); err != nil || st.Size() == 0 {
		t.Fatalf("expected non-empty offboarding tar.gz at %s: err=%v", exportTarPath, err)
	}

	// 5. pilot-kit -> pilot-preflight roundtrip (verifies ELF64 agent, 0600 secret, zero token leaks & operator SSH gate)
	kitDir := filepath.Join(t.TempDir(), "pilot-kit-verify")
	_ = captureStdout(t, func() {
		runPilotKit([]string{
			"--app-root", appRoot,
			"--data-dir", dataDir,
			"--out", kitDir,
			"--server-id", "srv_cli_pilot_01",
			"--name", "cli-pilot-01",
			"--arch", "amd64",
		})
	})
	preflightOut := captureStdout(t, func() {
		runPilotPreflight([]string{"--kit", kitDir})
	})
	var pf struct {
		OK                      bool   `json:"ok"`
		SecretPermissions0600OK bool   `json:"secret_permissions_0600_ok"`
		ManifestSHA256DigestsOK bool   `json:"manifest_sha256_digests_ok"`
		ELF64AgentBinaryOK      bool   `json:"elf64_agent_binary_ok"`
		ZeroRawTokenLeakOK      bool   `json:"zero_raw_token_leak_ok"`
		LiveSSHTargetConfigured bool   `json:"live_ssh_target_configured"`
		ExactClearingCommand    string `json:"exact_clearing_command"`
	}
	if err := json.Unmarshal([]byte(preflightOut), &pf); err != nil {
		t.Fatalf("unmarshal pilot-preflight output: %v\n%s", err, preflightOut)
	}
	if !pf.OK || !pf.SecretPermissions0600OK || !pf.ManifestSHA256DigestsOK || !pf.ELF64AgentBinaryOK || !pf.ZeroRawTokenLeakOK || pf.LiveSSHTargetConfigured || !strings.Contains(pf.ExactClearingCommand, "run-authorized-hostinger-cutover.sh") {
		t.Fatalf("unexpected pilot-preflight report: %+v", pf)
	}
}
