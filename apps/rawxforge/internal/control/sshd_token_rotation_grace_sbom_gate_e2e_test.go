package control_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
	"github.com/ericsonweah/rawgo/primitives/deploy"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/sbom"
)

// TestDisposableSSHDTokenRotationGraceRevocationAndSignedSBOMGateE2E exercises:
//  1. Disposable linux/amd64 OpenSSH cutover (`pilot-kit` + `pilot-preflight` + `run-authorized-hostinger-cutover.sh`) with `trusted_builder_ed25519_pub` pinned in `/etc/rawxforge/agent.json`.
//  2. `ConfigureEnvSupplyChainPolicy(..., requireSignedSBOM=true, requireZeroThirdParty=true)` enforcing Ed25519 SLSA v1.0 DSSE provenance + zero-third-party SBOM inventory admission on live Linux `HostAgent` (`VerifiedOnHost=true`, CycloneDX + SPDX-2.3 + DSSE CLI exports).
//  3. Live `HostAgent` admission rejection over TLS RPC for BOTH a tampered SLSA DSSE envelope AND an unauthorized third-party dependency (`ZeroThirdPartyDeps: false`), keeping active `v1.0.0` untouched over TLS 1.3 SNI `443`.
//  4. Overlapping `RotateServerToken` grace window (`PreviousTokenID`, 2 SHA-256 digests in `/var/lib/rawxforge/tokens.json`, both old and new tokens accepted) -> `FinalizeServerTokenRotation` grace expiry (old token immediately rejected, new token deploys `v2.0.0`).
//  5. Immediate `RevokeServerToken` credential fence (`/var/lib/rawxforge/tokens.json` wiped to `[]`, all tokens & subsequent `TriggerDeployment` rejected) while customer `RawGo` `v2.0.0` stays `200 OK` over TLS 1.3 SNI `443` as non-root `rawxapp`.
func TestDisposableSSHDTokenRotationGraceRevocationAndSignedSBOMGateE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping OpenSSH token rotation + SBOM admission E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping OpenSSH token rotation + SBOM admission E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "sbom-rot-control-data")
	kitDir := filepath.Join(baseDir, "sbom-rot-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-sbom-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const hostID = "srv_sshd_sbom_rot_01"
	const appDomain = "sbom.rot.pilot.internal"
	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDir,
		"--out", kitDir,
		"--server-id", hostID,
		"--name", "sshd-sbom-rot-01",
		"--arch", "amd64",
		"--pilot-domain", appDomain,
	).CombinedOutput(); err != nil {
		t.Fatalf("pilot-kit failed: %v\n%s", err, string(out))
	}

	preflightOut, err := exec.CommandContext(ctx, cliBin, "pilot-preflight", "--kit", kitDir).CombinedOutput()
	if err != nil || !strings.Contains(string(preflightOut), `"ok": true`) {
		t.Fatalf("pilot-preflight failed: %v\n%s", err, string(preflightOut))
	}

	sshDir := filepath.Join(baseDir, "ephemeral-ssh")
	_ = os.MkdirAll(sshDir, 0o700)
	keyPath := filepath.Join(sshDir, "id_ed25519")
	if out, err := exec.Command("ssh-keygen", "-t", "ed25519", "-N", "", "-f", keyPath, "-q").CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v (%s)", err, string(out))
	}
	pubKeyBytes, _ := os.ReadFile(keyPath + ".pub")
	knownHostsPath := filepath.Join(sshDir, "known_hosts")

	cname := fmt.Sprintf("rf-sshd-sbom-rot-%d", time.Now().UnixNano()%100000)
	sshPort := reserveFreeLocalTCPPort(t)
	rpcPort := reserveFreeLocalTCPPort(t)
	httpPort := reserveFreeLocalTCPPort(t)
	httpsPort := reserveFreeLocalTCPPort(t)

	if out, err := exec.Command("docker",
		"run", "-d", "--name", cname,
		"--tmpfs", "/var/lib/rawxforge:rw,exec,size=512m",
		"--tmpfs", "/etc/rawxforge:rw,size=8m",
		"--tmpfs", "/tmp:rw,exec,size=256m",
		"--tmpfs", "/var/log:rw,size=64m",
		"--tmpfs", "/home:rw,exec,size=64m",
		"--tmpfs", "/root:rw,exec,mode=0700,size=128m",
		"--tmpfs", "/run/sshd:rw,mode=0755,size=8m",
		"-p", fmt.Sprintf("127.0.0.1:%d:22", sshPort),
		"-p", fmt.Sprintf("127.0.0.1:%d:9443", rpcPort),
		"-p", fmt.Sprintf("127.0.0.1:%d:80", httpPort),
		"-p", fmt.Sprintf("127.0.0.1:%d:443", httpsPort),
		"rf-sshd-vps:local",
		"/usr/sbin/sshd", "-D", "-e",
		"-o", "PermitRootLogin=prohibit-password",
		"-o", "PubkeyAuthentication=yes",
		"-o", "PasswordAuthentication=no",
	).CombinedOutput(); err != nil {
		t.Fatalf("docker run %s: %v\n%s", cname, err, string(out))
	}
	t.Cleanup(func() {
		_ = exec.Command("docker", "rm", "-f", cname).Run()
	})

	authBootstrap := fmt.Sprintf(
		"mkdir -p /root/.ssh && chmod 700 /root/.ssh && printf '%%s\\n' %q >/root/.ssh/authorized_keys && chmod 600 /root/.ssh/authorized_keys",
		strings.TrimSpace(string(pubKeyBytes)),
	)
	if out, err := exec.CommandContext(ctx, "docker", "exec", cname, "sh", "-c", authBootstrap).CombinedOutput(); err != nil {
		t.Fatalf("authorize ssh key: %v (%s)", err, string(out))
	}
	waitDeadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(waitDeadline) {
		if c, derr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", sshPort), 300*time.Millisecond); derr == nil {
			_ = c.Close()
			break
		}
		time.Sleep(100 * time.Millisecond)
	}

	cutoverCmd := exec.CommandContext(ctx, "bash", filepath.Join(kitDir, "run-authorized-hostinger-cutover.sh"))
	cutoverCmd.Env = append(os.Environ(),
		"HOSTINGER_VPS_SSH=root@127.0.0.1",
		fmt.Sprintf("HOSTINGER_SSH_PORT=%d", sshPort),
		"HOSTINGER_SSH_KEY="+keyPath,
		"HOSTINGER_KNOWN_HOSTS="+knownHostsPath,
		"RAWXFORGE_AGENT_DST=/var/lib/rawxforge/bin/rawxforge-agent",
	)
	if out, err := cutoverCmd.CombinedOutput(); err != nil {
		t.Fatalf("cutover failed: %v\n%s", err, string(out))
	}

	secRaw, _ := os.ReadFile(filepath.Join(kitDir, "operator-enrollment-secret.json"))
	var tokDoc struct {
		RawBearerToken string `json:"raw_bearer_token"`
	}
	_ = json.Unmarshal(secRaw, &tokDoc)
	initialRawToken := tokDoc.RawBearerToken
	certRaw, _ := os.ReadFile(filepath.Join(kitDir, "pinned-agent-cert.pem"))
	certPEM := strings.TrimSpace(string(certRaw))
	rpcAddr := fmt.Sprintf("127.0.0.1:%d", rpcPort)

	svc, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_sbom_rot_0123456789abcdef",
		AllowLocalFixtures: true,
	})
	if err != nil {
		t.Fatalf("control.New: %v", err)
	}
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("svc.Start: %v", err)
	}
	defer func() { _ = svc.Shutdown(context.Background()) }()

	admin, _, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_sbom_rot_0123456789abcdef",
		"sbom-rot-ops@firstprinciplelab.test",
		"SBOM & Token Fence Architect",
		"FirstPrinciple#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "First Principle Supply-Chain & Token Lab", "sbom-rot-ops@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-sbom-rot-01", "us-east", rpcAddr, initialRawToken, certPEM)
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: %+v err=%v", srv, err)
	}

	_, apiTok, err := svc.MintAPIToken(ctx, admin, org.OrgID, "sbom-cli-tok", domain.RoleAdmin, 7)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}
	baseURL := "http://" + svc.Addr()

	repoDir := filepath.Join(baseDir, "rawgo-sbom-repo")
	v1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawGo, "mvc", repoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Signed SBOM & Token Rotation", "Zero-3P Supply Chain + Grace Rotation")
	repoRec, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "SBOM RawGo", "fpl/sbom-rawgo", repoDir, "main", "", "", false)
	svcRec, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "sbom-rawgo-api",
		Framework: domain.FrameworkRawGo, CompositionMode: "mvc", RepoID: repoRec.RepoID, Branch: "main",
	})
	envRec, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: svcRec.ServiceID, ServerID: srv.ServerID,
		Name: "SBOM Prod", Kind: "production", Domain: appDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment: %v", err)
	}

	// 1. Enable strict RequireSignedSBOM + RequireZeroThirdPartySBOM supply-chain admission policy!
	envRec, err = svc.ConfigureEnvSupplyChainPolicy(ctx, admin, org.OrgID, envRec.EnvID, true, true)
	if err != nil || !envRec.RequireSignedSBOM || !envRec.RequireZeroThirdPartySBOM {
		t.Fatalf("ConfigureEnvSupplyChainPolicy: %+v err=%v", envRec, err)
	}

	waitOp := func(opID string) domain.Operation {
		t.Helper()
		wctx, cancel := context.WithTimeout(ctx, 360*time.Second)
		defer cancel()
		done, werr := svc.WaitForOperation(wctx, org.OrgID, opID)
		if werr != nil {
			t.Fatalf("WaitForOperation(%s): %v", opID, werr)
		}
		return done
	}

	opV1, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: envRec.EnvID, CommitSHA: v1SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(v1): %v", err)
	}
	if done := waitOp(opV1.OperationID); done.State != domain.OpSucceeded {
		t.Fatalf("v1 SBOM-gated deploy failed: %+v", done)
	}

	autoRenew := true
	tlsRec, err := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
		OrgID: org.OrgID, EnvID: envRec.EnvID, Domain: appDomain, IssuerMode: "acme_local_ca", ChallengeType: "dns-01", AutoRenew: &autoRenew,
	})
	if err != nil || tlsRec.Status != "active" {
		t.Fatalf("IssueDomainTLSWithOptions: %+v err=%v", tlsRec, err)
	}

	getHTTPS := func(path string) string {
		t.Helper()
		httpsCli := &http.Client{
			Timeout: 8 * time.Second,
			Transport: &http.Transport{
				DisableKeepAlives: true,
				TLSClientConfig: &tls.Config{
					MinVersion:         tls.VersionTLS13,
					ServerName:         appDomain,
					InsecureSkipVerify: true,
				},
			},
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("https://127.0.0.1:%d%s", httpsPort, path), nil)
		req.Host = appDomain
		resp, herr := httpsCli.Do(req)
		if herr != nil {
			t.Fatalf("HTTPS GET %s: %v", path, herr)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("HTTPS GET %s status=%d body=%s", path, resp.StatusCode, string(raw))
		}
		return string(raw)
	}

	if hb := getHTTPS("/healthz"); !strings.Contains(hb, `"v1.0.0"`) {
		t.Fatalf("expected v1.0.0 over TLS 1.3 SNI, got %s", hb)
	}

	// Write persistent customer record
	httpCli := &http.Client{Timeout: 8 * time.Second}
	postReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/items", httpPort),
		bytes.NewBufferString(`{"key":"sbom_gate","value":"Host-Verified Zero-3P SLSA Provenance"}`))
	postReq.Host = appDomain
	postReq.Header.Set("Content-Type", "application/json")
	if resp, herr := httpCli.Do(postReq); herr != nil || resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /items: resp=%v err=%v", resp, herr)
	} else {
		_ = resp.Body.Close()
	}

	// Verify host-verified attestation + CycloneDX / SPDX-2.3 / DSSE exports!
	attestations := svc.ListOrgReleaseAttestations(ctx, org.OrgID)
	if len(attestations) != 1 || !attestations[0].VerifiedOnHost || !attestations[0].ZeroThirdPartyOK {
		t.Fatalf("expected 1 host-verified zero-3P release attestation on Linux HostAgent, got %+v", attestations)
	}
	relV1ID := attestations[0].ReleaseID
	for _, fmtSpec := range []struct {
		format string
		needle string
	}{
		{"cyclonedx", `"bomFormat": "CycloneDX"`},
		{"spdx", `"SPDX-2.3"`},
		{"dsse", `"application/vnd.in-toto+json"`},
	} {
		out, cerr := exec.CommandContext(ctx, cliBin, "sbom-export", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--release-id", relV1ID, "--format", fmtSpec.format).CombinedOutput()
		if cerr != nil || !strings.Contains(string(out), fmtSpec.needle) {
			t.Fatalf("sbom-export(%s) failed: err=%v out=%s", fmtSpec.format, cerr, string(out))
		}
	}

	// 2. Verify live Linux HostAgent rejects BOTH tampered SLSA DSSE AND unauthorized third-party dependency!
	realArt, err := svc.GetArtifact(ctx, org.OrgID, attestations[0].ArtifactID)
	if err != nil {
		t.Fatalf("GetArtifact: %v", err)
	}
	var validDSSE sbom.DSSEEnvelope
	var validInv sbom.Inventory
	_ = json.Unmarshal([]byte(attestations[0].DSSEEnvelopeJSON), &validDSSE)
	_ = json.Unmarshal([]byte(attestations[0].InventoryJSON), &validInv)

	rpcCli, err := agent.DialAgentRPC(rpcAddr, initialRawToken, hostID, certPEM, "")
	if err != nil {
		t.Fatalf("DialAgentRPC: %v", err)
	}
	tamperedDSSE := validDSSE
	tamperedDSSE.Payload = base64.StdEncoding.EncodeToString([]byte(`{"_type":"https://in-toto.io/Statement/v1","tampered":true}`))
	_, tamperErr := rpcCli.Invoke(ctx, agent.AgentServiceName, "StageAndVerify", agent.StageAndVerifyReq{
		EnvID:                     envRec.EnvID,
		Domain:                    appDomain,
		ReleaseID:                 "rel-tampered-dsse",
		Epoch:                     500,
		ManifestDigest:            realArt.ManifestDigest,
		Profile:                   deploy.DeploymentProfile{Entrypoint: "./bin/rawgo-app"},
		Attestation:               realArt.Attestation,
		SLSAEnvelope:              &tamperedDSSE,
		SBOMInventory:             &validInv,
		RequireSignedSBOM:         true,
		RequireZeroThirdPartySBOM: true,
		RuntimeUser:               "rawxapp",
	}, rpc.CallOptions{Version: agent.AgentContractV2})
	if tamperErr == nil || !strings.Contains(tamperErr.Error(), "SBOM/SLSA") {
		_ = rpcCli.Close()
		t.Fatalf("expected Linux HostAgent to reject tampered SLSA DSSE envelope, got %v", tamperErr)
	}

	// Valid DSSE signature, but SBOM inventory carries a third-party external component (`ZeroThirdPartyDeps: false`)!
	poisonedInv := validInv
	poisonedInv.Components = append(append([]sbom.Component(nil), validInv.Components...), sbom.Component{
		ID:                 "unauthorized-3p",
		Name:               "github.com/unauthorized/thirdparty-pkg",
		Version:            "v1.2.3",
		Kind:               sbom.KindGoModule,
		ZeroThirdPartyDeps: false,
	})
	_, depErr := rpcCli.Invoke(ctx, agent.AgentServiceName, "StageAndVerify", agent.StageAndVerifyReq{
		EnvID:                     envRec.EnvID,
		Domain:                    appDomain,
		ReleaseID:                 "rel-3p-poisoned",
		Epoch:                     501,
		ManifestDigest:            realArt.ManifestDigest,
		Profile:                   deploy.DeploymentProfile{Entrypoint: "./bin/rawgo-app"},
		Attestation:               realArt.Attestation,
		SLSAEnvelope:              &validDSSE,
		SBOMInventory:             &poisonedInv,
		RequireSignedSBOM:         true,
		RequireZeroThirdPartySBOM: true,
		RuntimeUser:               "rawxapp",
	}, rpc.CallOptions{Version: agent.AgentContractV2})
	_ = rpcCli.Close()
	if depErr == nil || !strings.Contains(depErr.Error(), "SBOM/SLSA") {
		t.Fatalf("expected Linux HostAgent to reject third-party SBOM component, got %v", depErr)
	}

	// Active v1.0.0 remains completely untouched over TLS 1.3 SNI!
	if hb := getHTTPS("/healthz"); !strings.Contains(hb, `"v1.0.0"`) {
		t.Fatalf("expected v1.0.0 untouched after SBOM rejections, got %s", hb)
	}

	// 3. Overlapping Token Rotation Grace Window (`RotateServerToken` -> 2 digests active -> `FinalizeServerTokenRotation` -> 1 digest active)
	mintedCred, prevHash, err := svc.RotateServerToken(ctx, admin, org.OrgID, srv.ServerID, 10*time.Minute)
	if err != nil || mintedCred.RawToken == "" || prevHash == "" {
		t.Fatalf("RotateServerToken: minted=%+v prevHash=%q err=%v", mintedCred, prevHash, err)
	}

	readTokensOnHost := func() []string {
		t.Helper()
		raw, rerr := exec.Command("docker", "exec", cname, "cat", "/var/lib/rawxforge/tokens.json").Output()
		if rerr != nil {
			t.Fatalf("read /var/lib/rawxforge/tokens.json: %v", rerr)
		}
		var hashes []string
		if jerr := json.Unmarshal(raw, &hashes); jerr != nil {
			t.Fatalf("unmarshal tokens.json (%s): %v", string(raw), jerr)
		}
		return hashes
	}
	if hashes := readTokensOnHost(); len(hashes) != 2 {
		t.Fatalf("expected 2 authorized token hashes during rotation grace window, got %v", hashes)
	}

	probeTokenRPC := func(rawTok string) error {
		c, derr := agent.DialAgentRPC(rpcAddr, rawTok, hostID, certPEM, "")
		if derr != nil {
			return derr
		}
		defer func() { _ = c.Close() }()
		_, ierr := c.Invoke(ctx, agent.AgentServiceName, "InspectHost", agent.InspectHostReq{}, rpc.CallOptions{Version: agent.AgentContractV2, Idempotent: true})
		return ierr
	}
	if err := probeTokenRPC(initialRawToken); err != nil {
		t.Fatalf("expected previous token accepted during grace window, got %v", err)
	}
	if err := probeTokenRPC(mintedCred.RawToken); err != nil {
		t.Fatalf("expected newly rotated token accepted during grace window, got %v", err)
	}

	// Expire grace window via FinalizeServerTokenRotation -> old token rejected, new token deploys v2.0.0!
	if err := svc.FinalizeServerTokenRotation(ctx, org.OrgID, srv.ServerID); err != nil {
		t.Fatalf("FinalizeServerTokenRotation: %v", err)
	}
	if hashes := readTokensOnHost(); len(hashes) != 1 || hashes[0] != mintedCred.TokenSHA256 {
		t.Fatalf("expected only new token hash %s after grace finalization, got %v", mintedCred.TokenSHA256, hashes)
	}
	if err := probeTokenRPC(initialRawToken); err == nil {
		t.Fatalf("expected expired previous token rejected after FinalizeServerTokenRotation, but InspectHost succeeded")
	}
	if err := probeTokenRPC(mintedCred.RawToken); err != nil {
		t.Fatalf("expected new rotated token still valid after FinalizeServerTokenRotation, got %v", err)
	}

	// Deploy v2.0.0 using the rotated server token + strict SBOM gate!
	v2SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawGo, repoDir, "v2.0.0", false, 1, 1)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(v2.0.0): %v", err)
	}
	opV2, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: envRec.EnvID, CommitSHA: v2SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(v2.0.0): %v", err)
	}
	if done := waitOp(opV2.OperationID); done.State != domain.OpSucceeded {
		t.Fatalf("v2.0.0 deploy after token rotation failed: %+v", done)
	}
	if hb := getHTTPS("/healthz"); !strings.Contains(hb, `"v2.0.0"`) {
		t.Fatalf("expected v2.0.0 live over TLS 1.3 SNI after rotated-token deploy, got %s", hb)
	}

	// 4. Immediate `RevokeServerToken` credential fence -> wipes tokens.json to `[]`, blocks control plane, preserves customer v2.0.0!
	if err := svc.RevokeServerToken(ctx, admin, org.OrgID, srv.ServerID); err != nil {
		t.Fatalf("RevokeServerToken: %v", err)
	}
	if hashes := readTokensOnHost(); len(hashes) != 0 {
		t.Fatalf("expected 0 token hashes on Linux host after RevokeServerToken, got %v", hashes)
	}
	if err := probeTokenRPC(mintedCred.RawToken); err == nil {
		t.Fatalf("expected revoked token rejected by HostAgent, but InspectHost succeeded")
	}

	v21SHA, _ := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawGo, repoDir, "v2.1.0", false, 1, 1)
	if _, tErr := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: envRec.EnvID, CommitSHA: v21SHA}); !errors.Is(tErr, control.ErrServerRevoked) {
		t.Fatalf("expected ErrServerRevoked when deploying to revoked server, got %v", tErr)
	}
	revDepReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/v1/deployments",
		strings.NewReader(fmt.Sprintf(`{"org_id":%q,"env_id":%q,"commit_sha":%q}`, org.OrgID, envRec.EnvID, v21SHA)))
	revDepReq.Header.Set("Authorization", "Bearer "+apiTok)
	revDepReq.Header.Set("Content-Type", "application/json")
	revDepResp, err := http.DefaultClient.Do(revDepReq)
	if err != nil || revDepResp.StatusCode != http.StatusConflict {
		t.Fatalf("expected HTTP 409 Conflict when POSTing deployment to revoked server, got resp=%v err=%v", revDepResp, err)
	}
	_ = revDepResp.Body.Close()

	// Customer workload v2.0.0 + persistent /items remain 200 OK over TLS 1.3 SNI as non-root `rawxapp`!
	if hb := getHTTPS("/healthz"); !strings.Contains(hb, `"v2.0.0"`) {
		t.Fatalf("expected customer v2.0.0 preserved over TLS 1.3 SNI after RevokeServerToken, got %s", hb)
	}
	if ib := getHTTPS("/items"); !strings.Contains(ib, `"Host-Verified Zero-3P SLSA Provenance"`) {
		t.Fatalf("expected persistent /items preserved after RevokeServerToken, got %s", ib)
	}
	psOut, err := exec.Command("docker", "exec", cname, "sh", "-lc", "ps -u rawxapp -o user=,uid=,comm=,args=").CombinedOutput()
	if err != nil || !strings.Contains(string(psOut), "rawxapp") || strings.Contains(string(psOut), " 0 ") {
		t.Fatalf("expected non-root rawxapp RawGo ELF64 process preserved, got err=%v out=%s", err, string(psOut))
	}

	t.Logf("SSHD_TOKEN_ROTATION_SBOM_GATE_PASS: SBOM+SLSA host-verified, DSSE tamper & 3P dep rejected, grace 2->1->0 token hashes verified, v2.0.0 preserved as rawxapp")
}
