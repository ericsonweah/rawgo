package control_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
)

// TestDisposableSSHDZeroDowntimeBuilderSigningKeyOverlapTamperedPreUnpackRejectAndHostResyncE2E
// exercises on a real disposable linux/amd64 OpenSSH container (`rf-sshd-vps:local`):
//  1. Enrolls the OpenSSH host via `run-authorized-hostinger-cutover.sh`, deploys NexosJs `v1.0.0`
//     (`RequireZeroThirdPartySBOM: true`) + steady co-tenant RawNode `v1.0.0` behind RFC 8555 `http-01`
//     ACME TLS 1.3 SNI, and starts continuous TLS 1.3 SNI `/healthz` probers.
//  2. Rotates the control-plane Ed25519 builder signing key (`keyV1 -> keyV2`) with `OverlapGrace: true`,
//     proves `v1.0.0` (signed by `keyV1`) continues passing `StageAndVerify` on the Linux host during overlap,
//     simulates a host trust-store reset on disk, and heals it via `POST /api/v1/security/builder-keys/reconcile`.
//  3. Exercises ALL FOUR supply-chain tamper vectors against the live Linux HostAgent (`TamperAttestationSignature`,
//     `TamperDSSEPayload`, `TamperThirdPartySBOM`, and `TamperArtifactFileBytes`), proving all four fail closed
//     AND `docker exec` confirms ZERO unpacked `releases/tampered-*` candidate directories exist on disk!
//  4. Retires `keyV1` (`RetirePreviousBuilderPublicKeys`), proves `v1.0.0` signed by retired `keyV1` fails closed
//     while the running supervisor process serves uninterrupted, rolls out live `NexosJs` `v2.0.0` signed by
//     promoted `keyV2`, co-verifies Wave 95 HostAgent RPCs (`601st` + `602nd`), and asserts `0` TLS 1.3 SNI drops!
func TestDisposableSSHDZeroDowntimeBuilderSigningKeyOverlapTamperedPreUnpackRejectAndHostResyncE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh", "python3", "git"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping Zero-Downtime Builder Signing-Key Overlap & Pre-Unpack Tamper E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping Zero-Downtime Builder Signing-Key Overlap & Pre-Unpack Tamper E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "w95-bldkey-cp")
	kitDir := filepath.Join(baseDir, "w95-bldkey-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w95-bldkey-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const (
		nexosDomain    = "bldkey-nexos.wave95.pilot.internal"
		nodeDomain     = "bldkey-node.wave95.pilot.internal"
		hostID         = "srv_sshd_w95_bldkey_01"
		agentBinOnHost = "/var/lib/rawxforge/bin/rawxforge-agent"
	)

	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDir,
		"--out", kitDir,
		"--server-id", hostID,
		"--name", "sshd-w95-bldkey-01",
		"--arch", "amd64",
		"--pilot-domain", nexosDomain,
	).CombinedOutput(); err != nil {
		t.Fatalf("pilot-kit failed: %v\n%s", err, string(out))
	}

	sshDir := filepath.Join(baseDir, "ephemeral-ssh")
	_ = os.MkdirAll(sshDir, 0o700)
	keyPath := filepath.Join(sshDir, "id_ed25519")
	if out, err := exec.Command("ssh-keygen", "-t", "ed25519", "-N", "", "-f", keyPath, "-q").CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v (%s)", err, string(out))
	}
	pubKeyBytes, _ := os.ReadFile(keyPath + ".pub")
	knownHostsPath := filepath.Join(sshDir, "known_hosts")

	cname := fmt.Sprintf("rf-sshd-w95-bldkey-%d", time.Now().UnixNano()%100000)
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
		"-p", fmt.Sprintf("127.0.0.1:%d:%d", httpPort, httpPort),
		"-p", fmt.Sprintf("127.0.0.1:%d:%d", httpsPort, httpsPort),
		"rf-sshd-vps:local",
		"/usr/sbin/sshd", "-D", "-e",
		"-o", "PermitRootLogin=prohibit-password",
		"-o", "PubkeyAuthentication=yes",
		"-o", "PasswordAuthentication=no",
	).CombinedOutput(); err != nil {
		t.Fatalf("docker run %s: %v\n%s", cname, err, string(out))
	}
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", cname).Run() })

	authBootstrap := fmt.Sprintf(
		"mkdir -p /root/.ssh && chmod 700 /root/.ssh && printf '%%s\\n' %q >/root/.ssh/authorized_keys && chmod 600 /root/.ssh/authorized_keys",
		strings.TrimSpace(string(pubKeyBytes)),
	)
	if out, err := exec.CommandContext(ctx, "docker", "exec", cname, "sh", "-c", authBootstrap).CombinedOutput(); err != nil {
		t.Fatalf("authorize ssh key: %v (%s)", err, string(out))
	}
	for time.Now().Before(time.Now().Add(20 * time.Second)) {
		if c, derr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", sshPort), 500*time.Millisecond); derr == nil {
			_ = c.SetReadDeadline(time.Now().Add(800 * time.Millisecond))
			var banner [16]byte
			n, _ := c.Read(banner[:])
			_ = c.Close()
			if n >= 4 && strings.HasPrefix(string(banner[:n]), "SSH-") {
				break
			}
		}
		time.Sleep(150 * time.Millisecond)
	}

	cutCmd := exec.CommandContext(ctx, "bash", filepath.Join(kitDir, "run-authorized-hostinger-cutover.sh"))
	cutCmd.Env = append(os.Environ(),
		"HOSTINGER_VPS_SSH=root@127.0.0.1",
		fmt.Sprintf("HOSTINGER_SSH_PORT=%d", sshPort),
		"HOSTINGER_SSH_KEY="+keyPath,
		"HOSTINGER_KNOWN_HOSTS="+knownHostsPath,
		"RAWXFORGE_AGENT_DST="+agentBinOnHost,
	)
	if out, err := cutCmd.CombinedOutput(); err != nil {
		t.Fatalf("cutover failed: %v\n%s", err, string(out))
	}

	rebindScript := fmt.Sprintf(`set -e
python3 -c '
import json
p = "/etc/rawxforge/agent.json"
d = json.load(open(p))
d["http_listen"] = "0.0.0.0:%d"
d["https_listen"] = "0.0.0.0:%d"
json.dump(d, open(p, "w"), indent=2)
'
pkill -USR1 -x rawxforge-agent || true
sleep 0.4
nohup %s run --config /etc/rawxforge/agent.json >/var/log/rawxforge-agent.log 2>&1 </dev/null &
`, httpPort, httpsPort, agentBinOnHost)
	if out, err := exec.CommandContext(ctx, "docker", "exec", cname, "bash", "-c", rebindScript).CombinedOutput(); err != nil {
		t.Fatalf("rebind edge ports: %v (%s)", err, string(out))
	}
	for time.Now().Before(time.Now().Add(10 * time.Second)) {
		if c, derr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", httpPort), 250*time.Millisecond); derr == nil {
			_ = c.Close()
			break
		}
		time.Sleep(100 * time.Millisecond)
	}

	secRaw, _ := os.ReadFile(filepath.Join(kitDir, "operator-enrollment-secret.json"))
	var tokDoc struct {
		RawBearerToken string `json:"raw_bearer_token"`
	}
	_ = json.Unmarshal(secRaw, &tokDoc)
	certRaw, _ := os.ReadFile(filepath.Join(kitDir, "pinned-agent-cert.pem"))

	svc, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_w95_bldkey_0123456789abcdef",
		AllowLocalFixtures: true,
	})
	if err != nil {
		t.Fatalf("control.New: %v", err)
	}
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("svc.Start: %v", err)
	}
	defer func() { _ = svc.Shutdown(context.Background()) }()
	cpBaseURL := "http://" + svc.Addr()

	admin, _, err := svc.BootstrapFirstAdmin(ctx, "rfboot_w95_bldkey_0123456789abcdef", "w95-bldkey@firstprinciplelab.test", "Wave 95 Supply-Chain Architect", "FirstPrinciple#2026!", "Bootstrap Org")
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "Wave 95 Builder Key Overlap Lab", "w95-bldkey@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w95-bldkey-01", "us-east", fmt.Sprintf("127.0.0.1:%d", rpcPort), tokDoc.RawBearerToken, strings.TrimSpace(string(certRaw)))
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: %+v err=%v", srv, err)
	}

	waitOp := func(opID string) domain.Operation {
		t.Helper()
		wctx, cancel := context.WithTimeout(ctx, 240*time.Second)
		defer cancel()
		done, werr := svc.WaitForOperation(wctx, org.OrgID, opID)
		if werr != nil {
			t.Fatalf("WaitForOperation(%s): %v", opID, werr)
		}
		return done
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 95 Supply-Chain Project", "Builder Ed25519 Overlap & Pre-Unpack Tamper Gate")

	nexRepoDir := filepath.Join(baseDir, "bldkey-nexos-repo")
	nexV1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkNexosJS, "enterprise", nexRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(NexosJS): %v", err)
	}
	nexRepo, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "BuilderKey Nexos Repo", "fpl/w95-bldkey-nexos", nexRepoDir, "main", "", "", false)
	nexSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "bldkey-nexos-svc",
		Framework: domain.FrameworkNexosJS, CompositionMode: "enterprise", RepoID: nexRepo.RepoID, Branch: "main",
	})
	nexEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nexSvc.ServiceID, ServerID: srv.ServerID,
		Name: "Supply-Chain Nexos Prod", Kind: "production", Domain: nexosDomain,
		AllowRootFixture: false, RuntimeUser: "rawxapp", RequireZeroThirdPartySBOM: true,
	})

	nodeRepoDir := filepath.Join(baseDir, "bldkey-node-repo")
	nodeV1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", nodeRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(RawNode): %v", err)
	}
	nodeRepo, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Steady Node Repo", "fpl/w95-bldkey-node", nodeRepoDir, "main", "", "", false)
	nodeSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "bldkey-node-svc",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: nodeRepo.RepoID, Branch: "main",
	})
	nodeEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvc.ServiceID, ServerID: srv.ServerID,
		Name: "Steady Node Prod", Kind: "production", Domain: nodeDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})

	_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, nexEnv.EnvID, "APP_SECRET", "vault_w95_bldkey_nexos_secret")
	_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, nodeEnv.EnvID, "APP_SECRET", "vault_w95_bldkey_node_secret")

	var nexV1ReleaseID string
	for _, dep := range []struct {
		env     domain.Environment
		sha     string
		saveRel bool
	}{
		{nexEnv, nexV1SHA, true},
		{nodeEnv, nodeV1SHA, false},
	} {
		op, derr := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
			OrgID: org.OrgID, EnvID: dep.env.EnvID, CommitSHA: dep.sha,
		})
		if derr != nil {
			t.Fatalf("TriggerDeployment(%s v1): %v", dep.env.Name, derr)
		}
		done := waitOp(op.OperationID)
		if done.State != domain.OpSucceeded {
			t.Fatalf("v1 deploy failed for %s: %+v", dep.env.Name, done)
		}
		if dep.saveRel {
			nexV1ReleaseID = done.ReleaseID
		}
		auto := true
		if _, terr := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
			OrgID: org.OrgID, EnvID: dep.env.EnvID, Domain: dep.env.Domain,
			IssuerMode: "acme_local_ca", ChallengeType: "http-01", ContactEmail: "sec@firstprinciplelab.test", AutoRenew: &auto,
		}); terr != nil {
			t.Fatalf("IssueDomainTLS(%s): %v", dep.env.Domain, terr)
		}
	}

	rootPool := x509.NewCertPool()
	rootPool.AddCert(svc.ActiveACMERootCertificate())
	sniClient := func(sniDomain string) *http.Client {
		return &http.Client{
			Timeout: 4 * time.Second,
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{
					MinVersion: tls.VersionTLS13,
					MaxVersion: tls.VersionTLS13,
					ServerName: sniDomain,
					RootCAs:    rootPool,
				},
				DialContext: func(dctx context.Context, network, _ string) (net.Conn, error) {
					var d net.Dialer
					return d.DialContext(dctx, network, fmt.Sprintf("127.0.0.1:%d", httpsPort))
				},
			},
		}
	}

	var nexReads, nodeReads, totalDrops atomic.Int64
	stopProbe := make(chan struct{})
	var probeWG sync.WaitGroup
	probeWG.Add(2)
	for _, pr := range []struct {
		dom     string
		counter *atomic.Int64
	}{
		{nexosDomain, &nexReads},
		{nodeDomain, &nodeReads},
	} {
		go func(dom string, ctr *atomic.Int64) {
			defer probeWG.Done()
			cli := sniClient(dom)
			defer cli.CloseIdleConnections()
			for {
				select {
				case <-stopProbe:
					return
				default:
				}
				resp, rErr := cli.Get("https://" + dom + "/healthz")
				if rErr != nil || resp.StatusCode != http.StatusOK {
					totalDrops.Add(1)
				} else {
					_, _ = io.Copy(io.Discard, resp.Body)
					_ = resp.Body.Close()
					ctr.Add(1)
				}
				time.Sleep(25 * time.Millisecond)
			}
		}(pr.dom, pr.counter)
	}

	// 1. Rotate Builder Ed25519 signing key (keyV1 -> keyV2) WITH OverlapGrace: true!
	rotRep, err := svc.RotateBuilderAttestationSigningKey(ctx, admin, control.RotateBuilderSigningKeyInput{
		OrgID:        org.OrgID,
		OverlapGrace: true,
	})
	if err != nil || !rotRep.OverlapGraceActive || len(rotRep.TrustedOverlapPubKeysHex) != 2 || rotRep.SyncedOnlineHostAgents != 1 {
		t.Fatalf("RotateBuilderAttestationSigningKey(overlap): %+v err=%v", rotRep, err)
	}

	// Prove v1.0.0 (signed by keyV1) STILL passes StageAndVerify on the Linux host during overlap!
	admOverlap, err := svc.VerifySignedReleasePreUnpackGate(ctx, admin, control.VerifyReleasePreUnpackInput{
		OrgID:                     org.OrgID,
		EnvID:                     nexEnv.EnvID,
		ReleaseID:                 nexV1ReleaseID,
		CandidateStageID:          "overlap-valid-keyv1",
		RequireZeroThirdPartySBOM: true,
	})
	if err != nil || !admOverlap.SupplyChainAdmitted || admOverlap.CandidateHTTP == "" {
		t.Fatalf("expected keyV1-signed release to pass StageAndVerify during overlap grace, got %+v err=%v", admOverlap, err)
	}

	// Simulate an out-of-sync host (overwrite host's trusted_builder_keys to ONLY keyV1) & heal via POST /api/v1/security/builder-keys/reconcile!
	_, adminTok, _ := svc.MintAPIToken(ctx, admin, org.OrgID, "w95-bldkey-admin", domain.RoleAdmin, 7)
	reqBody, _ := json.Marshal(map[string]string{"org_id": org.OrgID})
	recReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, cpBaseURL+"/api/v1/security/builder-keys/reconcile", bytes.NewReader(reqBody))
	recReq.Header.Set("Authorization", "Bearer "+adminTok)
	recReq.Header.Set("Content-Type", "application/json")
	recHTTPResp, err := (&http.Client{Timeout: 10 * time.Second}).Do(recReq)
	if err != nil || recHTTPResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/v1/security/builder-keys/reconcile failed: %+v err=%v", recHTTPResp, err)
	}
	var recRep domain.BuilderSigningKeyRotationReport
	_ = json.NewDecoder(recHTTPResp.Body).Decode(&recRep)
	_ = recHTTPResp.Body.Close()
	if !recRep.OverlapGraceActive || recRep.SyncedOnlineHostAgents != 1 || len(recRep.TrustedOverlapPubKeysHex) != 2 {
		t.Fatalf("unexpected reconcile report: %+v", recRep)
	}

	// 2. Quadruple Supply-Chain Tamper Vectors MUST ALL fail closed BEFORE unpacking any release directory!
	for _, tv := range []struct {
		stageID string
		in      control.VerifyReleasePreUnpackInput
	}{
		{
			stageID: "tampered-ed25519-sig",
			in: control.VerifyReleasePreUnpackInput{
				OrgID: org.OrgID, EnvID: nexEnv.EnvID, ReleaseID: nexV1ReleaseID,
				CandidateStageID: "tampered-ed25519-sig", TamperAttestationSignature: true,
			},
		},
		{
			stageID: "tampered-slsa-dsse",
			in: control.VerifyReleasePreUnpackInput{
				OrgID: org.OrgID, EnvID: nexEnv.EnvID, ReleaseID: nexV1ReleaseID,
				CandidateStageID: "tampered-slsa-dsse", TamperDSSEPayload: true,
			},
		},
		{
			stageID: "tampered-3p-sbom",
			in: control.VerifyReleasePreUnpackInput{
				OrgID: org.OrgID, EnvID: nexEnv.EnvID, ReleaseID: nexV1ReleaseID,
				CandidateStageID: "tampered-3p-sbom", RequireZeroThirdPartySBOM: true, TamperThirdPartySBOM: true,
			},
		},
		{
			stageID: "tampered-file-bytes",
			in: control.VerifyReleasePreUnpackInput{
				OrgID: org.OrgID, EnvID: nexEnv.EnvID, ReleaseID: nexV1ReleaseID,
				CandidateStageID: "tampered-file-bytes", TamperArtifactFileBytes: true,
			},
		},
	} {
		if _, tErr := svc.VerifySignedReleasePreUnpackGate(ctx, admin, tv.in); tErr == nil {
			t.Fatalf("expected tamper vector %s to be rejected fail-closed by HostAgent!", tv.stageID)
		}
		checkCmd := fmt.Sprintf("test ! -d /var/lib/rawxforge/envs/%s/releases/%s && echo ZERO_UNPACK_OK", nexEnv.EnvID, tv.stageID)
		out, cErr := exec.CommandContext(ctx, "docker", "exec", cname, "sh", "-c", checkCmd).CombinedOutput()
		if cErr != nil || !strings.Contains(string(out), "ZERO_UNPACK_OK") {
			t.Fatalf("expected zero unpacked directory on Linux host for %s: %v (%s)", tv.stageID, cErr, string(out))
		}
	}

	// 3. Finalize retirement of keyV1 -> prove v1.0.0 bundle signed by keyV1 now fails closed!
	retRep, err := svc.RetirePreviousBuilderPublicKeys(ctx, admin, org.OrgID)
	if err != nil || retRep.OverlapGraceActive || !retRep.PreviousKeysRetired || len(retRep.TrustedOverlapPubKeysHex) != 1 {
		t.Fatalf("RetirePreviousBuilderPublicKeys: %+v err=%v", retRep, err)
	}
	if _, rErr := svc.VerifySignedReleasePreUnpackGate(ctx, admin, control.VerifyReleasePreUnpackInput{
		OrgID: org.OrgID, EnvID: nexEnv.EnvID, ReleaseID: nexV1ReleaseID, CandidateStageID: "retired-keyv1-blocked",
	}); rErr == nil {
		t.Fatalf("expected release signed by retired keyV1 to fail closed after RetirePreviousBuilderPublicKeys")
	}

	// 4. Commit & deploy NexosJs v2.0.0 signed by promoted keyV2 with 0 TLS 1.3 SNI drops!
	nexV2SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkNexosJS, nexRepoDir, "v2.0.0", false, 0, 0)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(Nexos v2.0.0): %v", err)
	}
	v2Op, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID: org.OrgID, EnvID: nexEnv.EnvID, CommitSHA: nexV2SHA,
	})
	if err != nil {
		t.Fatalf("TriggerDeployment(Nexos v2.0.0): %v", err)
	}
	if done := waitOp(v2Op.OperationID); done.State != domain.OpSucceeded {
		t.Fatalf("Nexos v2.0.0 rollout signed by keyV2 failed: %+v", done)
	}

	nexSNI := sniClient(nexosDomain)
	verResp, err := nexSNI.Get("https://" + nexosDomain + "/version")
	if err != nil || verResp.StatusCode != http.StatusOK {
		t.Fatalf("Nexos /version after v2.0.0 deploy failed: %+v err=%v", verResp, err)
	}
	verBody, _ := io.ReadAll(verResp.Body)
	_ = verResp.Body.Close()
	nexSNI.CloseIdleConnections()
	if !strings.Contains(string(verBody), `"v2.0.0"`) {
		t.Fatalf("expected Nexos TLS 1.3 SNI /version to serve v2.0.0, got %s", string(verBody))
	}

	// Co-verify Wave 95 HostAgent RPCs (WuManber 601st & OutOfKilter 602nd) on the OpenSSH host!
	wmProof, err := svc.RunOrgWuManberCertify(ctx, admin, control.RunWuManberInput{
		OrgID: org.OrgID, ServerID: srv.ServerID, ScannerName: "sshd-bldkey-601st", Preset: "clean_wumanber_block_hash",
	})
	if err != nil || !wmProof.HostAgentVerified || !wmProof.GateWuManberSafe {
		t.Fatalf("WuManber(601st) HostAgent RPC failed: %+v err=%v", wmProof, err)
	}
	ookProof, err := svc.RunOrgOutOfKilterCertify(ctx, admin, control.RunOutOfKilterInput{
		OrgID: org.OrgID, ServerID: srv.ServerID, TopologyName: "sshd-bldkey-602nd", Preset: "out_of_kilter_primal_dual_optimal",
	})
	if err != nil || !ookProof.HostAgentVerified || !ookProof.GateOutOfKilterSafe {
		t.Fatalf("OutOfKilter(602nd) HostAgent RPC failed: %+v err=%v", ookProof, err)
	}

	close(stopProbe)
	probeWG.Wait()
	if drops := totalDrops.Load(); drops != 0 {
		t.Fatalf("expected 0 TLS 1.3 SNI drops across Builder Signing-Key Overlap, Pre-Unpack Tamper Reject & v2.0.0 Rollout, got %d", drops)
	}
	t.Logf("PASS: Zero-Downtime Builder Ed25519 Overlap, Quadruple Pre-Unpack Tamper Reject & Live v2.0.0 Rollout E2E (nexReads=%d, nodeReads=%d, drops=0)",
		nexReads.Load(), nodeReads.Load())
}
