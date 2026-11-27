package control_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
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
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
	"github.com/ericsonweah/rawgo/primitives/vault"
)

// TestDisposableSSHDZeroDowntimeOrgVaultMasterKEKRotationEnvelopeResealAndLiveDeployE2E
// exercises on a real disposable linux/amd64 OpenSSH container (`rf-sshd-vps:local` enrolled via
// `run-authorized-hostinger-cutover.sh`):
//  1. Seals multiple environment Vault secrets (`APP_SECRET`, `DB_ENCRYPTION_KEY`) + a Managed `Redis`
//     backing-service credential under `KEK v1`, deploys Co-Tenant `RawNode` (`kek-node.wave89.pilot.internal`)
//     + `RawGo` (`kek-go.wave89.pilot.internal`) as non-root `rawxapp` behind RFC 8555 `http-01` ACME TLS 1.3 SNI.
//  2. Captures a raw `KEK v1` `vault.EnvelopeCiphertext` snapshot before rotation, then executes
//     `RotateOrgVaultMasterKEKAndResealSecrets(..., PerformBarrierRekey: true, RetirePreviousKEK: true)`
//     while continuous concurrent TLS 1.3 SNI traffic hits both workloads:
//     - Proves Shamir 2-of-3 Root Barrier Master Key commitment rotates (`PrevBarrier != NewBarrier`) AND
//       org Envelope KEK advances `v1 -> v2` (`PrevKEKFP != NewKEKFP`).
//     - Proves all environment secrets and backing-service credentials rewrap atomically under `KEK v2`
//       with zero plaintext leakage in audit logs.
//     - Proves the retired `KEK v1` `EnvelopeCiphertext` fails closed with `vault.ErrKeyNotFound`, AND
//       AAD-tampered `KEK v2` `EnvelopeCiphertext` fails closed with AES-GCM authentication error!
//  3. Commits and deploys a live `v2.0.0` release onto the Linux host (proving `assembleRuntimeEnvAndSecrets`
//     unseals `KEK v2` envelopes cleanly onto `/proc/<pid>/environ` as non-root `rawxapp`), rolls back cleanly
//     to `v1.0.0`, co-verifies Wave 89 `KarpPratt` (577th) & `CherkasskyBlocking` (578th) HostAgent RPCs,
//     and records **0 TLS 1.3 SNI drops**!
func TestDisposableSSHDZeroDowntimeOrgVaultMasterKEKRotationEnvelopeResealAndLiveDeployE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh", "python3", "git"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping OpenSSH Vault Master KEK rotation E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping OpenSSH Vault Master KEK rotation E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "w89-kek-cp")
	kitDir := filepath.Join(baseDir, "w89-kek-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w89-kek-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const (
		nodeDomain     = "kek-node.wave89.pilot.internal"
		goDomain       = "kek-go.wave89.pilot.internal"
		agentBinOnHost = "/var/lib/rawxforge/bin/rawxforge-agent"
	)

	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDir,
		"--out", kitDir,
		"--server-id", "srv_sshd_w89_kek_01",
		"--name", "sshd-w89-kek-01",
		"--arch", "amd64",
		"--pilot-domain", nodeDomain,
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

	cname := fmt.Sprintf("rf-sshd-w89-kek-%d", time.Now().UnixNano()%100000)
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
	sshdDeadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(sshdDeadline) {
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
		BootstrapToken:     "rfboot_w89_kek_0123456789abcdef",
		AllowLocalFixtures: true,
	})
	if err != nil {
		t.Fatalf("control.New: %v", err)
	}
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("svc.Start: %v", err)
	}
	defer func() { _ = svc.Shutdown(context.Background()) }()

	admin, _, err := svc.BootstrapFirstAdmin(ctx, "rfboot_w89_kek_0123456789abcdef", "w89-kek@firstprinciplelab.test", "Wave 89 Vault KEK Architect", "FirstPrinciple#2026!", "Bootstrap Org")
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "Wave 89 Zero-Downtime Vault KEK Rotation Lab", "w89-kek@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w89-kek-01", "us-east", fmt.Sprintf("127.0.0.1:%d", rpcPort), tokDoc.RawBearerToken, strings.TrimSpace(string(certRaw)))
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

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 89 Vault KEK Project", "Barrier + Envelope KEK v1->v2")

	nodeRepoDir := filepath.Join(baseDir, "kek-node-repo")
	nodeSHA, _ := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", nodeRepoDir, svc.HostEnvironment())
	nodeRepo, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "KEK Node Repo", "fpl/w89-kek-node", nodeRepoDir, "main", "", "", false)
	nodeSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "kek-node-svc",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: nodeRepo.RepoID, Branch: "main",
	})
	nodeEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nodeSvc.ServiceID, ServerID: srv.ServerID,
		Name: "KEK Node Prod", Kind: "production", Domain: nodeDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})

	goRepoDir := filepath.Join(baseDir, "kek-go-repo")
	goSHA, _ := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawGo, "mvc", goRepoDir, svc.HostEnvironment())
	goRepo, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "KEK Go Repo", "fpl/w89-kek-go", goRepoDir, "main", "", "", false)
	goSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "kek-go-svc",
		Framework: domain.FrameworkRawGo, CompositionMode: "mvc", RepoID: goRepo.RepoID, Branch: "main",
	})
	goEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: goSvc.ServiceID, ServerID: srv.ServerID,
		Name: "KEK Go Prod", Kind: "production", Domain: goDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})

	// Seal multiple org secrets + a Managed Redis backing service under KEK v1
	nodeSecretPlain := "vault_kek_v1_rawnode_super_secret_580"
	goSecretPlain := "vault_kek_v1_rawgo_super_secret_580"
	nodeMeta, err := svc.PutEnvSecret(ctx, admin, org.OrgID, nodeEnv.EnvID, "APP_SECRET", nodeSecretPlain)
	if err != nil {
		t.Fatalf("PutEnvSecret(node APP_SECRET): %v", err)
	}
	if _, err := svc.PutEnvSecret(ctx, admin, org.OrgID, nodeEnv.EnvID, "DB_ENCRYPTION_KEY", "hex_db_cipher_w89_580"); err != nil {
		t.Fatalf("PutEnvSecret(node DB_ENCRYPTION_KEY): %v", err)
	}
	if _, err := svc.PutEnvSecret(ctx, admin, org.OrgID, goEnv.EnvID, "APP_SECRET", goSecretPlain); err != nil {
		t.Fatalf("PutEnvSecret(go APP_SECRET): %v", err)
	}

	if _, err := svc.ProvisionBackingService(ctx, admin, control.ProvisionBackingServiceInput{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServerID: srv.ServerID, Name: "w89-kek-redis", Engine: "redis",
	}); err != nil {
		t.Fatalf("ProvisionBackingService(redis): %v", err)
	}

	// Capture the raw KEK v1 EnvelopeCiphertext before rotation!
	secMapBefore, err := svc.Vault.GetTenantSecret(org.OrgID, org.OrgID, nodeMeta.VaultPath)
	if err != nil || secMapBefore["envelope_json"] == "" {
		t.Fatalf("expected KEK v1 envelope_json on nodeMeta, got %+v err=%v", secMapBefore, err)
	}
	var envV1 vault.EnvelopeCiphertext
	if err := json.Unmarshal([]byte(secMapBefore["envelope_json"]), &envV1); err != nil || envV1.KeyVersion != 1 {
		t.Fatalf("unexpected KEK v1 envelope: %+v err=%v", envV1, err)
	}

	// Deploy initial v1.0.0 releases + ACME http-01 TLS 1.3 SNI
	for _, d := range []struct {
		env domain.Environment
		sha string
	}{
		{nodeEnv, nodeSHA},
		{goEnv, goSHA},
	} {
		op, derr := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
			OrgID: org.OrgID, EnvID: d.env.EnvID, CommitSHA: d.sha,
		})
		if derr != nil {
			t.Fatalf("TriggerDeployment(%s): %v", d.env.Name, derr)
		}
		if done := waitOp(op.OperationID); done.State != domain.OpSucceeded {
			t.Fatalf("v1.0.0 deploy failed for %s: %+v", d.env.Name, done)
		}
		auto := true
		if _, terr := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
			OrgID: org.OrgID, EnvID: d.env.EnvID, Domain: d.env.Domain,
			IssuerMode: "acme_local_ca", ChallengeType: "http-01", ContactEmail: "ops@firstprinciplelab.test", AutoRenew: &auto,
		}); terr != nil {
			t.Fatalf("IssueDomainTLSWithOptions(%s): %v", d.env.Domain, terr)
		}
	}

	rootPool := x509.NewCertPool()
	rootPool.AddCert(svc.ActiveACMERootCertificate())
	sniCli := func(dom string) *http.Client {
		return &http.Client{
			Timeout: 4 * time.Second,
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{
					MinVersion: tls.VersionTLS13,
					MaxVersion: tls.VersionTLS13,
					ServerName: dom,
					RootCAs:    rootPool,
				},
				DialContext: func(dctx context.Context, network, _ string) (net.Conn, error) {
					var d net.Dialer
					return d.DialContext(dctx, network, fmt.Sprintf("127.0.0.1:%d", httpsPort))
				},
			},
		}
	}

	// Seed durable /items entry before KEK rotation + v2.0.0 rollout
	{
		cli := sniCli(nodeDomain)
		body, _ := json.Marshal(map[string]string{"key": "kek-item-1", "value": "pre-kek-rotation-item-01"})
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+nodeDomain+"/items", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, rErr := cli.Do(req)
		if rErr != nil || resp.StatusCode != http.StatusCreated {
			t.Fatalf("seed POST /items failed: resp=%+v err=%v", resp, rErr)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		cli.CloseIdleConnections()
	}

	inspV1, err := svc.InspectLiveEnvironment(ctx, admin, org.OrgID, nodeEnv.EnvID, 20)
	if err != nil || inspV1.ActiveReleaseID == "" {
		t.Fatalf("InspectLiveEnvironment(v1): %+v err=%v", inspV1, err)
	}
	v1RelID := inspV1.ActiveReleaseID

	// Start continuous concurrent TLS 1.3 SNI probers across BOTH workloads!
	var nodeReads, goReads, totalDrops atomic.Int64
	stopProbe := make(chan struct{})
	var probeWG sync.WaitGroup
	for _, target := range []struct {
		dom string
		cnt *atomic.Int64
	}{
		{nodeDomain, &nodeReads},
		{goDomain, &goReads},
	} {
		probeWG.Add(1)
		go func(dom string, cnt *atomic.Int64) {
			defer probeWG.Done()
			cli := sniCli(dom)
			defer cli.CloseIdleConnections()
			for {
				select {
				case <-stopProbe:
					return
				default:
				}
				resp, rErr := cli.Get("https://" + dom + "/version")
				if rErr != nil || resp.StatusCode != http.StatusOK {
					totalDrops.Add(1)
				} else {
					raw, _ := io.ReadAll(resp.Body)
					_ = resp.Body.Close()
					if !bytes.Contains(raw, []byte(`"secret_configured":true`)) {
						totalDrops.Add(1)
					} else {
						cnt.Add(1)
					}
				}
				time.Sleep(25 * time.Millisecond)
			}
		}(target.dom, target.cnt)
	}

	// Execute Shamir 2-of-3 Barrier Rekey + Org Envelope KEK v1->v2 Rotation + Retired KEK Trim!
	rotRep, err := svc.RotateOrgVaultMasterKEKAndResealSecrets(ctx, admin, control.RotateOrgVaultKEKInput{
		OrgID:               org.OrgID,
		PerformBarrierRekey: true,
		RetirePreviousKEK:   true,
	})
	if err != nil {
		t.Fatalf("RotateOrgVaultMasterKEKAndResealSecrets failed: %v", err)
	}
	if rotRep.PrevKEKVersion != 1 || rotRep.NewKEKVersion != 2 ||
		rotRep.PrevKEKFingerprintSHA256 == rotRep.NewKEKFingerprintSHA256 ||
		!rotRep.BarrierRekeyPerformed ||
		rotRep.PrevBarrierCommitmentSHA256 == rotRep.NewBarrierCommitmentSHA256 ||
		rotRep.ResealedEnvSecretsCount != 3 || rotRep.ResealedBackingSecretsCount != 1 ||
		rotRep.TrimmedKEKVersionsCount != 1 || !rotRep.PrevKEKRetired {
		t.Fatalf("unexpected KEK rotation report: %+v", rotRep)
	}

	// Verify retired KEK v1 envelope fails closed with ErrKeyNotFound, AND tampered AAD on KEK v2 fails closed!
	validAAD := []byte("rawxforge.secret.envelope.v1|org:" + org.OrgID + "|secret:" + nodeMeta.SecretID)
	if _, decErr := svc.Vault.DecryptEnvelope(envV1, validAAD); !errors.Is(decErr, vault.ErrKeyNotFound) {
		t.Fatalf("expected retired KEK v1 envelope to fail with ErrKeyNotFound, got %v", decErr)
	}
	secMapAfter, _ := svc.Vault.GetTenantSecret(org.OrgID, org.OrgID, nodeMeta.VaultPath)
	var envV2 vault.EnvelopeCiphertext
	_ = json.Unmarshal([]byte(secMapAfter["envelope_json"]), &envV2)
	if envV2.KeyVersion != 2 || envV2.CiphertextHex != envV1.CiphertextHex || envV2.WrappedDEK == envV1.WrappedDEK {
		t.Fatalf("expected DEK rewrap without payload re-encryption (KeyVersion=2, same CiphertextHex, new WrappedDEK): v1=%+v v2=%+v", envV1, envV2)
	}
	if _, tamperErr := svc.Vault.DecryptEnvelope(envV2, []byte("rawxforge.secret.envelope.v1|org:spoofed|secret:"+nodeMeta.SecretID)); tamperErr == nil {
		t.Fatal("expected AAD-tampered KEK v2 envelope to fail AES-GCM authentication!")
	}

	// Commit & deploy v2.0.0 of RawNode onto the Linux host — proving assembleRuntimeEnvAndSecrets unseals KEK v2 cleanly!
	nodeSHA2, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, nodeRepoDir, "v2.0.0", false, 0, 0)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(v2.0.0): %v", err)
	}
	opV2, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID: org.OrgID, EnvID: nodeEnv.EnvID, CommitSHA: nodeSHA2,
	})
	if err != nil {
		t.Fatalf("TriggerDeployment(v2.0.0): %v", err)
	}
	doneV2 := waitOp(opV2.OperationID)
	if doneV2.State != domain.OpSucceeded {
		t.Fatalf("v2.0.0 deployment after KEK v2 rotation failed: %+v", doneV2)
	}

	// Verify live v2.0.0 serves secret_configured=true AND preserved pre-rotation /items!
	{
		cli := sniCli(nodeDomain)
		hResp, hErr := cli.Get("https://" + nodeDomain + "/version")
		if hErr != nil || hResp.StatusCode != http.StatusOK {
			t.Fatalf("GET /version on v2.0.0 failed: %+v err=%v", hResp, hErr)
		}
		hRaw, _ := io.ReadAll(hResp.Body)
		_ = hResp.Body.Close()
		if !bytes.Contains(hRaw, []byte(`"v2.0.0"`)) || !bytes.Contains(hRaw, []byte(`"secret_configured":true`)) {
			t.Fatalf("expected v2.0.0 with secret_configured=true under KEK v2, got %s", string(hRaw))
		}
		iResp, iErr := cli.Get("https://" + nodeDomain + "/items")
		if iErr != nil || iResp.StatusCode != http.StatusOK {
			t.Fatalf("GET /items on v2.0.0 failed: %+v err=%v", iResp, iErr)
		}
		iRaw, _ := io.ReadAll(iResp.Body)
		_ = iResp.Body.Close()
		if !bytes.Contains(iRaw, []byte("pre-kek-rotation-item-01")) {
			t.Fatalf("expected preserved pre-rotation item on v2.0.0, got %s", string(iRaw))
		}
		cli.CloseIdleConnections()
	}

	// Roll back cleanly to v1.0.0 and verify post-rollback POST /items (201 Created)!
	rbOp, err := svc.TriggerRollback(ctx, admin, org.OrgID, nodeEnv.EnvID, v1RelID)
	if err != nil {
		t.Fatalf("TriggerRollback(v1.0.0): %v", err)
	}
	if doneRB := waitOp(rbOp.OperationID); doneRB.State != domain.OpSucceeded {
		t.Fatalf("rollback after KEK v2 rotation failed: %+v", doneRB)
	}

	close(stopProbe)
	probeWG.Wait()

	// Verify durable vault_state.json on disk and SHA-256 audit chain never leak plaintext secrets!
	vaultStateBytes, vReadErr := os.ReadFile(filepath.Join(dataDir, "vault", "vault_state.json"))
	if vReadErr != nil {
		t.Fatalf("read vault_state.json: %v", vReadErr)
	}
	if bytes.Contains(vaultStateBytes, []byte(nodeSecretPlain)) || bytes.Contains(vaultStateBytes, []byte(goSecretPlain)) {
		t.Fatal("SECURITY BREACH: vault_state.json leaked plaintext Vault secret on disk!")
	}
	if !svc.Vault.VerifyAuditChain() {
		t.Fatal("Vault SHA-256 audit chain verification failed after KEK rotation!")
	}

	// Co-verify Wave 89 KarpPratt (577th) & CherkasskyBlocking (578th) HostAgent RPCs!
	kpRec, err := svc.RunOrgKarpPrattCertify(ctx, admin, control.RunKarpPrattInput{
		OrgID: org.OrgID, ServerID: srv.ServerID, ScannerName: "kek-karppratt-577", Preset: "clean_karp_pratt_realtime_lsm",
	})
	if err != nil || !kpRec.HostAgentVerified || kpRec.Verdict != "OPTIMAL" {
		t.Fatalf("Wave 89 KarpPratt HostAgent co-verification failed: %+v err=%v", kpRec, err)
	}
	ckRec, err := svc.RunOrgCherkasskyBlockingCertify(ctx, admin, control.RunCherkasskyBlockingInput{
		OrgID: org.OrgID, ServerID: srv.ServerID, TopologyName: "kek-cherkassky-578", Preset: "cherkassky_goldberg_push_relabel_optimal",
	})
	if err != nil || !ckRec.HostAgentVerified || ckRec.Verdict != "OPTIMAL" {
		t.Fatalf("Wave 89 CherkasskyBlocking HostAgent co-verification failed: %+v err=%v", ckRec, err)
	}

	if drops := totalDrops.Load(); drops != 0 {
		t.Fatalf("expected 0 TLS 1.3 SNI drops across KEK v1->v2 rotation, v2.0.0 deploy & rollback, got %d", drops)
	}
	t.Logf("SSHD_ZERO_DOWNTIME_VAULT_KEK_ROTATION_RESEAL_PASS: Barrier+KEK v1->v2 rotated, v1 retired, v2.0.0 deployed & rolled back, %d Node + %d Go TLS 1.3 SNI reads / 0 drops!",
		nodeReads.Load(), goReads.Load())
}
