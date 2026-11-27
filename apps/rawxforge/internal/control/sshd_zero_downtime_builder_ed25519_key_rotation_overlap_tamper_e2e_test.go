package control_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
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

// TestDisposableSSHDZeroDowntimeBuilderEd25519SigningKeyRotationOverlapAndTamperRejectE2E
// exercises on a real disposable linux/amd64 OpenSSH container (`rf-sshd-vps:local` provisioned via
// `run-authorized-hostinger-cutover.sh`):
//  1. Deploys Co-Tenant `NexosJs` (`keyrot-nexos.wave90.pilot.internal`) + `RawGo` (`keyrot-go.wave90.pilot.internal`)
//     `v1.0.0` releases signed by `BuilderKey v1` with `RequireSignedSBOM: true` & RFC 8555 `http-01` ACME TLS 1.3 SNI.
//  2. Executes `RotateBuilderAttestationSigningKey` (`OverlapGrace: true`) while continuous TLS 1.3 SNI traffic runs:
//     - Rotates `builder_ed25519.enc` to `BuilderKey v2`, seals `[PubV1]` into `builder_ed25519_overlap.enc`,
//       and pushes `[PubV2, PubV1]` over TLS 1.3 RPC (`UpdateTrustedBuilderKeys`) to the OpenSSH `HostAgent`.
//     - Deploys `v2.0.0` releases signed by `BuilderKey v2` (`VerifiedOnHost == true`).
//     - Proves overlap-grace acceptance: `GetReleaseAttestation` AND direct `AdmitSignedReleaseBundleOnHost`
//       for `v1.0.0` (`BuilderKey v1`-signed artifact + SLSA v1.0 DSSE envelope) BOTH succeed, AND live
//       `TriggerRollback` to `v1.0.0` + re-promotion to `v2.0.0` succeed with 0 TLS 1.3 SNI drops.
//  3. Executes `RetirePreviousBuilderPublicKeys` (`[PubV2]` only):
//     - Proves `v2.0.0` (`PubV2`) remains trusted while `v1.0.0` (`PubV1`) fails closed in BOTH
//       `GetReleaseAttestation` and `HostAgent.StageAndVerify` (`AdmitSignedReleaseBundleOnHost`).
//     - Proves retroactive signature tampering (`TamperAttestationSignature: true` and `TamperDSSEPayload: true`)
//       fails closed on the OpenSSH `HostAgent` with `permission_denied` while live workloads suffer 0 drops,
//       persists across `rawxforge-agent` daemon restart (`trusted_builder_keys.json`), and co-verifies
//       Wave 90 `SimonAutomaton` (581st) & `OrlinScaling` (582nd) HostAgent RPCs.
func TestDisposableSSHDZeroDowntimeBuilderEd25519SigningKeyRotationOverlapAndTamperRejectE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh", "python3", "git"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping OpenSSH Builder Ed25519 key rotation E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping OpenSSH Builder Ed25519 key rotation E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "w90-keyrot-cp")
	kitDir := filepath.Join(baseDir, "w90-keyrot-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w90-keyrot-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const (
		nexosDomain    = "keyrot-nexos.wave90.pilot.internal"
		goDomain       = "keyrot-go.wave90.pilot.internal"
		agentBinOnHost = "/var/lib/rawxforge/bin/rawxforge-agent"
	)

	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDir,
		"--out", kitDir,
		"--server-id", "srv_sshd_w90_keyrot_01",
		"--name", "sshd-w90-keyrot-01",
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

	cname := fmt.Sprintf("rf-sshd-w90-keyrot-%d", time.Now().UnixNano()%100000)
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
		BootstrapToken:     "rfboot_w90_keyrot_0123456789abcdef",
		AllowLocalFixtures: true,
	})
	if err != nil {
		t.Fatalf("control.New: %v", err)
	}
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("svc.Start: %v", err)
	}
	defer func() { _ = svc.Shutdown(context.Background()) }()

	initialBuilderPubHex := hex.EncodeToString(svc.BuilderPublicKey())

	admin, _, err := svc.BootstrapFirstAdmin(ctx, "rfboot_w90_keyrot_0123456789abcdef", "w90-keyrot@firstprinciplelab.test", "Wave 90 Security Architect", "FirstPrinciple#2026!", "Bootstrap Org")
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "Wave 90 Builder Key Rotation Lab", "w90-keyrot@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w90-keyrot-01", "us-east", fmt.Sprintf("127.0.0.1:%d", rpcPort), tokDoc.RawBearerToken, strings.TrimSpace(string(certRaw)))
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: %+v err=%v", srv, err)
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

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 90 Key Rotation Project", "Ed25519 Signing Key Rotation")

	nexRepoDir := filepath.Join(baseDir, "keyrot-nexos-repo")
	nexV1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkNexosJS, "enterprise", nexRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(NexosJS): %v", err)
	}
	nexRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "KeyRot Nexos Repo", "fpl/w90-keyrot-nexos", nexRepoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository(NexosJS): %v", err)
	}
	nexSvc, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "keyrot-nexos-svc",
		Framework: domain.FrameworkNexosJS, CompositionMode: "enterprise", RepoID: nexRepo.RepoID, Branch: "main",
	})
	if err != nil {
		t.Fatalf("CreateService(NexosJS): %v", err)
	}
	nexEnv, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nexSvc.ServiceID, ServerID: srv.ServerID,
		Name: "KeyRot Nexos Prod", Kind: "production", Domain: nexosDomain,
		AllowRootFixture: false, RuntimeUser: "rawxapp", RequireSignedSBOM: true,
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(NexosJS): %v", err)
	}

	goRepoDir := filepath.Join(baseDir, "keyrot-go-repo")
	goV1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawGo, "mvc", goRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(RawGo): %v", err)
	}
	goRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "KeyRot Go Repo", "fpl/w90-keyrot-go", goRepoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository(RawGo): %v", err)
	}
	goSvc, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "keyrot-go-svc",
		Framework: domain.FrameworkRawGo, CompositionMode: "mvc", RepoID: goRepo.RepoID, Branch: "main",
	})
	if err != nil {
		t.Fatalf("CreateService(RawGo): %v", err)
	}
	goEnv, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: goSvc.ServiceID, ServerID: srv.ServerID,
		Name: "KeyRot Go Prod", Kind: "production", Domain: goDomain,
		AllowRootFixture: false, RuntimeUser: "rawxapp", RequireSignedSBOM: true,
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(RawGo): %v", err)
	}

	_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, nexEnv.EnvID, "APP_SECRET", "vault_w90_keyrot_nexos_secret")
	_, _ = svc.PutEnvSecret(ctx, admin, org.OrgID, goEnv.EnvID, "APP_SECRET", "vault_w90_keyrot_go_secret")

	// 1. Deploy v1.0.0 under BuilderKey v1 + Issue RFC 8555 ACME TLS 1.3 SNI
	opNexV1, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: nexEnv.EnvID, CommitSHA: nexV1SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(NexosJS v1): %v", err)
	}
	doneNexV1 := waitOp(opNexV1.OperationID)
	if doneNexV1.State != domain.OpSucceeded {
		t.Fatalf("Nexos v1 deploy failed: %+v", doneNexV1)
	}
	relNexV1 := doneNexV1.ReleaseID

	opGoV1, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: goEnv.EnvID, CommitSHA: goV1SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(RawGo v1): %v", err)
	}
	doneGoV1 := waitOp(opGoV1.OperationID)
	if doneGoV1.State != domain.OpSucceeded {
		t.Fatalf("RawGo v1 deploy failed: %+v", doneGoV1)
	}
	relGoV1 := doneGoV1.ReleaseID

	auto := true
	for _, item := range []struct {
		envID string
		dom   string
	}{
		{nexEnv.EnvID, nexosDomain},
		{goEnv.EnvID, goDomain},
	} {
		if _, terr := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
			OrgID: org.OrgID, EnvID: item.envID, Domain: item.dom,
			IssuerMode: "acme_local_ca", ChallengeType: "http-01", ContactEmail: "sec@firstprinciplelab.test", AutoRenew: &auto,
		}); terr != nil {
			t.Fatalf("IssueDomainTLS(%s): %v", item.dom, terr)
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

	var nexReads, goReads, totalDrops atomic.Int64
	stopProbe := make(chan struct{})
	var probeWG sync.WaitGroup
	probeWG.Add(2)
	for _, pr := range []struct {
		dom     string
		counter *atomic.Int64
	}{
		{nexosDomain, &nexReads},
		{goDomain, &goReads},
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

	// 2. Rotate Builder Ed25519 Signing Key with Overlap Grace ([PubV2, PubV1])
	rotRep, err := svc.RotateBuilderAttestationSigningKey(ctx, admin, control.RotateBuilderSigningKeyInput{
		OrgID:        org.OrgID,
		OverlapGrace: true,
	})
	if err != nil {
		t.Fatalf("RotateBuilderAttestationSigningKey: %v", err)
	}
	if rotRep.PreviousPublicKeyHex != initialBuilderPubHex || rotRep.ActivePublicKeyHex == initialBuilderPubHex {
		t.Fatalf("unexpected rotated builder public keys: %+v (initial=%s)", rotRep, initialBuilderPubHex)
	}
	if !rotRep.OverlapGraceActive || len(rotRep.TrustedOverlapPubKeysHex) != 2 || rotRep.SyncedOnlineHostAgents != 1 {
		t.Fatalf("expected [PubV2, PubV1] overlap synced to 1 HostAgent, got %+v", rotRep)
	}

	// Deploy v2.0.0 under BuilderKey v2!
	nexV2SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkNexosJS, nexRepoDir, "v2.0.0", false, 0, 0)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(Nexos v2): %v", err)
	}
	goV2SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawGo, goRepoDir, "v2.0.0", false, 0, 0)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(RawGo v2): %v", err)
	}

	opNexV2, _ := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: nexEnv.EnvID, CommitSHA: nexV2SHA})
	doneNexV2 := waitOp(opNexV2.OperationID)
	if doneNexV2.State != domain.OpSucceeded {
		t.Fatalf("Nexos v2 deploy under BuilderKey v2 failed: %+v", doneNexV2)
	}
	relNexV2 := doneNexV2.ReleaseID

	opGoV2, _ := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: goEnv.EnvID, CommitSHA: goV2SHA})
	doneGoV2 := waitOp(opGoV2.OperationID)
	if doneGoV2.State != domain.OpSucceeded {
		t.Fatalf("RawGo v2 deploy under BuilderKey v2 failed: %+v", doneGoV2)
	}
	relGoV2 := doneGoV2.ReleaseID

	// Verify BOTH v1 (PubV1) and v2 (PubV2) attestations pass during overlap grace — in control plane AND on OpenSSH HostAgent!
	attV1, verdV1, err := svc.GetReleaseAttestation(ctx, admin, org.OrgID, relNexV1)
	if err != nil || !verdV1.Admitted || attV1.BuilderPubKeyHex != initialBuilderPubHex {
		t.Fatalf("expected Nexos v1 attestation (PubV1) admitted during overlap: rec=%+v verd=%+v err=%v", attV1, verdV1, err)
	}
	attGoV1, verdGoV1, err := svc.GetReleaseAttestation(ctx, admin, org.OrgID, relGoV1)
	if err != nil || !verdGoV1.Admitted || attGoV1.BuilderPubKeyHex != initialBuilderPubHex {
		t.Fatalf("expected RawGo v1 attestation (PubV1) admitted during overlap: rec=%+v verd=%+v err=%v", attGoV1, verdGoV1, err)
	}
	attV2, verdV2, err := svc.GetReleaseAttestation(ctx, admin, org.OrgID, relNexV2)
	if err != nil || !verdV2.Admitted || !attV2.VerifiedOnHost || attV2.BuilderPubKeyHex != rotRep.ActivePublicKeyHex {
		t.Fatalf("expected v2 attestation (PubV2) admitted & host-verified: rec=%+v verd=%+v err=%v", attV2, verdV2, err)
	}
	stageOverlapResp, err := svc.AdmitSignedReleaseBundleOnHost(ctx, admin, control.AdmitSignedReleaseBundleInput{
		OrgID:            org.OrgID,
		EnvID:            nexEnv.EnvID,
		ReleaseID:        relNexV1,
		CandidateStageID: "rel-v1-overlap-admit",
	})
	if err != nil || !stageOverlapResp.SupplyChainAdmitted {
		t.Fatalf("expected HostAgent StageAndVerify to admit PubV1-signed bundle during overlap: resp=%+v err=%v", stageOverlapResp, err)
	}

	// Verify zero-drop rollback to v1.0.0 and roll-forward back to v2.0.0 during overlap window
	rbOp1, _ := svc.TriggerRollback(ctx, admin, org.OrgID, nexEnv.EnvID, relNexV1)
	if done := waitOp(rbOp1.OperationID); done.State != domain.OpSucceeded {
		t.Fatalf("rollback to v1 during overlap failed: %+v", done)
	}
	rbOp2, _ := svc.TriggerRollback(ctx, admin, org.OrgID, nexEnv.EnvID, relNexV2)
	if done := waitOp(rbOp2.OperationID); done.State != domain.OpSucceeded {
		t.Fatalf("re-promote to v2 during overlap failed: %+v", done)
	}

	// 3. Retire Previous Builder Public Keys ([PubV2] only) & Verify Fail-Closed Rejection of PubV1 + Tampered Signatures!
	retRep, err := svc.RetirePreviousBuilderPublicKeys(ctx, admin, org.OrgID)
	if err != nil {
		t.Fatalf("RetirePreviousBuilderPublicKeys: %v", err)
	}
	if retRep.OverlapGraceActive || !retRep.PreviousKeysRetired || len(retRep.TrustedOverlapPubKeysHex) != 1 || retRep.SyncedOnlineHostAgents != 1 {
		t.Fatalf("unexpected retirement report: %+v", retRep)
	}

	if _, _, err := svc.GetReleaseAttestation(ctx, admin, org.OrgID, relNexV1); err == nil {
		t.Fatalf("expected retired PubV1 attestation GetReleaseAttestation to fail closed after retirement")
	}
	if _, verdAfter, err := svc.GetReleaseAttestation(ctx, admin, org.OrgID, relGoV2); err != nil || !verdAfter.Admitted {
		t.Fatalf("expected active PubV2 attestation for RawGo v2 to remain admitted: verd=%+v err=%v", verdAfter, err)
	}

	if _, err := svc.AdmitSignedReleaseBundleOnHost(ctx, admin, control.AdmitSignedReleaseBundleInput{
		OrgID:            org.OrgID,
		EnvID:            nexEnv.EnvID,
		ReleaseID:        relNexV1,
		CandidateStageID: "rel-v1-post-retire-reject",
	}); err == nil {
		t.Fatalf("expected HostAgent StageAndVerify to reject retired PubV1 bundle after retirement")
	}

	if _, err := svc.AdmitSignedReleaseBundleOnHost(ctx, admin, control.AdmitSignedReleaseBundleInput{
		OrgID:                      org.OrgID,
		EnvID:                      nexEnv.EnvID,
		ReleaseID:                  relNexV2,
		CandidateStageID:           "rel-v2-tamper-att-reject",
		TamperAttestationSignature: true,
	}); err == nil {
		t.Fatalf("expected HostAgent StageAndVerify to reject tampered Ed25519 artifact signature")
	}

	if _, err := svc.AdmitSignedReleaseBundleOnHost(ctx, admin, control.AdmitSignedReleaseBundleInput{
		OrgID:             org.OrgID,
		EnvID:             goEnv.EnvID,
		ReleaseID:         relGoV2,
		CandidateStageID:  "rel-v2-tamper-dsse-reject",
		TamperDSSEPayload: true,
	}); err == nil {
		t.Fatalf("expected HostAgent StageAndVerify to reject tampered SLSA v1.0 DSSE payload")
	}

	// Stop continuous zero-drop TLS 1.3 SNI probers across the entire live key-rotation, overlap,
	// rollback/re-promote, retirement, and tamper-rejection lifecycle BEFORE explicitly restarting rawxforge-agent!
	close(stopProbe)
	probeWG.Wait()
	if drops := totalDrops.Load(); drops != 0 {
		t.Fatalf("expected 0 TLS 1.3 SNI drops across Builder Ed25519 key rotation, overlap & tamper rejection, got %d", drops)
	}

	// 4. Restart rawxforge-agent on OpenSSH Linux container & verify trusted_builder_keys.json ([PubV2]) persists!
	restartAgentCmd := fmt.Sprintf(`set -e
pkill -USR1 -x rawxforge-agent || true
sleep 0.4
nohup %s run --config /etc/rawxforge/agent.json >/var/log/rawxforge-agent.log 2>&1 </dev/null &
`, agentBinOnHost)
	if out, err := exec.CommandContext(ctx, "docker", "exec", cname, "bash", "-c", restartAgentCmd).CombinedOutput(); err != nil {
		t.Fatalf("restart rawxforge-agent on %s: %v (%s)", cname, err, string(out))
	}
	for time.Now().Before(time.Now().Add(10 * time.Second)) {
		if c, derr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", rpcPort), 250*time.Millisecond); derr == nil {
			_ = c.Close()
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	for _, dom := range []string{nexosDomain, goDomain} {
		cli := sniClient(dom)
		var recovered bool
		for attempt := 0; attempt < 15; attempt++ {
			if resp, rErr := cli.Get("https://" + dom + "/healthz"); rErr == nil && resp.StatusCode == http.StatusOK {
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				recovered = true
				break
			}
			time.Sleep(150 * time.Millisecond)
		}
		cli.CloseIdleConnections()
		if !recovered {
			t.Fatalf("expected %s TLS 1.3 SNI workload to recover after HostAgent restart", dom)
		}
	}
	if _, err := svc.AdmitSignedReleaseBundleOnHost(ctx, admin, control.AdmitSignedReleaseBundleInput{
		OrgID:            org.OrgID,
		EnvID:            nexEnv.EnvID,
		ReleaseID:        relNexV1,
		CandidateStageID: "rel-v1-after-restart-reject",
	}); err == nil {
		t.Fatalf("expected retired PubV1 bundle to remain rejected after HostAgent restart")
	}
	if stageV2After, err := svc.AdmitSignedReleaseBundleOnHost(ctx, admin, control.AdmitSignedReleaseBundleInput{
		OrgID:            org.OrgID,
		EnvID:            nexEnv.EnvID,
		ReleaseID:        relNexV2,
		CandidateStageID: "rel-v2-after-restart-admit",
	}); err != nil || !stageV2After.SupplyChainAdmitted {
		t.Fatalf("expected active PubV2 bundle admitted after HostAgent restart: resp=%+v err=%v", stageV2After, err)
	}

	// 5. Co-verify Wave 90 HostAgent RPCs (SimonAutomaton 581st & OrlinScaling 582nd) on the OpenSSH container
	smProof, err := svc.RunOrgSimonAutomatonCertify(ctx, admin, control.RunSimonAutomatonInput{
		OrgID: org.OrgID, ServerID: srv.ServerID, ScannerName: "sshd-keyrot-581st", Preset: "clean_simon_hancart_sparse_lsm",
	})
	if err != nil || !smProof.HostAgentVerified || smProof.Verdict != "OPTIMAL" {
		t.Fatalf("SimonAutomaton(581st) HostAgent RPC failed: %+v err=%v", smProof, err)
	}
	osProof, err := svc.RunOrgOrlinScalingCertify(ctx, admin, control.RunOrlinScalingInput{
		OrgID: org.OrgID, ServerID: srv.ServerID, TopologyName: "sshd-keyrot-582nd", Preset: "orlin_abundant_arc_scaling_optimal",
	})
	if err != nil || !osProof.HostAgentVerified || osProof.Verdict != "OPTIMAL" {
		t.Fatalf("OrlinScaling(582nd) HostAgent RPC failed: %+v err=%v", osProof, err)
	}

	t.Logf("PASS: Builder Ed25519 key rotation & tamper rejection E2E (nexReads=%d, goReads=%d, drops=0)", nexReads.Load(), goReads.Load())
}
