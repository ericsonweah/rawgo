package control_test

import (
	"context"
	"crypto/tls"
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

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/sbom"
)

// TestDisposableSSHDZeroDowntimeSecurityPatchLiveRestageSignedAttestationRebindAndRollbackE2E exercises
// on a real disposable linux/amd64 OpenSSH container (`rf-sshd-vps:local` enrolled via
// `run-authorized-hostinger-cutover.sh`):
//  1. Co-Tenant `RawGo` (`secpatch-go.wave86.pilot.internal`) + `NexosJs` (`sibling-nexos.wave86.pilot.internal`)
//     deployed as non-root `rawxapp` behind RFC 8555 `http-01` ACME TLS 1.3 SNI with strict
//     `RequireSignedSBOM: true` & `RequireZeroThirdPartySBOM: true` supply-chain enforcement enabled,
//     while continuous concurrent TLS 1.3 SNI probers hammer BOTH workloads (`0` drops throughout!).
//  2. Applies an in-place Linux OS security patch over real OpenSSH (`USN-7186-1`) and runs
//     `RestageEnvironmentSecurityPatch`:
//     - Verifies fresh Ed25519 SLSA v1.0 DSSE + CycloneDX/SPDX SBOM attestation (`GetReleaseAttestation`
//       `Allowed == true`, `ZeroThirdPartyOK == true`, new `ManifestDigest`).
//     - Proves Linux `HostAgent` cryptographically rejects a tampered SLSA DSSE envelope under `RequireSignedSBOM: true`.
//     - Verifies `/proc/<pid>/environ` on the live `rawxapp` process carries `RAWX_SECURITY_PATCH_ID=USN-7186-1`
//       and `GET /healthz` reports `"v2.0.0+USN-7186-1"` with stateful `/items` preserved!
//  3. Attempts a broken-ABI security-patch candidate (`USN-7186-2-BAD-ABI` exiting `127`):
//     - Proves `StageAndVerify` rejects it BEFORE cutover so `USN-7186-1` stays `100%` live with `0` PID churn!
//  4. Executes `TriggerRollback` back to initial `v1.0.0`, verifies post-rollback writes (`patch-ledger-item-02`),
//     co-verifies Wave 86 `GalilPark` (`565th`) & `GabowScaling` (`566th`) on the Linux host, and asserts
//     ZERO dropped TLS 1.3 SNI requests across BOTH `secpatch-go` and `sibling-nexos`!
func TestDisposableSSHDZeroDowntimeSecurityPatchLiveRestageSignedAttestationRebindAndRollbackE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh", "python3"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping OpenSSH zero-downtime security-patch restage + attestation rebind E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping OpenSSH zero-downtime security-patch restage + attestation rebind E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "w86-secpatch-cp-data")
	kitDir := filepath.Join(baseDir, "w86-secpatch-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w86-secpatch-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const (
		patchDomain    = "secpatch-go.wave86.pilot.internal"
		siblingDomain  = "sibling-nexos.wave86.pilot.internal"
		hostID         = "srv_sshd_w86_secpatch_01"
		agentBinOnHost = "/var/lib/rawxforge/bin/rawxforge-agent"
	)

	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDir,
		"--out", kitDir,
		"--server-id", hostID,
		"--name", "sshd-w86-secpatch-01",
		"--arch", "amd64",
		"--pilot-domain", patchDomain,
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

	cname := fmt.Sprintf("rf-sshd-w86-secpatch-%d", time.Now().UnixNano()%100000)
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
	for time.Now().Before(time.Now().Add(12 * time.Second)) {
		if c, derr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", sshPort), 300*time.Millisecond); derr == nil {
			_ = c.Close()
			break
		}
		time.Sleep(100 * time.Millisecond)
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
	certPEM := strings.TrimSpace(string(certRaw))

	svc, err := control.New(control.Options{
		AppRoot:            appRoot,
		RawGoRoot:          rawgoRoot,
		DataDir:            dataDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_w86_secpatch_0123456789abcdef",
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
		"rfboot_w86_secpatch_0123456789abcdef",
		"w86-secpatch@firstprinciplelab.test",
		"Wave 86 Security Patch Architect",
		"FirstPrinciple#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "Wave 86 Zero-Downtime Security-Patch & SLSA Rebind Lab", "w86-secpatch@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-w86-secpatch-01", "us-east", fmt.Sprintf("127.0.0.1:%d", rpcPort), tokDoc.RawBearerToken, certPEM)
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: %+v err=%v", srv, err)
	}

	waitOp := func(opID string) domain.Operation {
		t.Helper()
		wctx, cancel := context.WithTimeout(ctx, 180*time.Second)
		defer cancel()
		done, werr := svc.WaitForOperation(wctx, org.OrgID, opID)
		if werr != nil {
			t.Fatalf("WaitForOperation(%s): %v", opID, werr)
		}
		return done
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 86 Security Patch Fleet", "Zero-Downtime OS/Runtime Patch Re-Stage + SLSA Re-Bind + Rollback")

	goRepoDir := filepath.Join(baseDir, "rawgo-secpatch-repo")
	goSHA, _ := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawGo, "mvc", goRepoDir, svc.HostEnvironment())
	goRepo, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "SecPatch RawGo", "fpl/w86-secpatch-go", goRepoDir, "main", "", "", false)
	goSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "secpatch-rawgo-svc",
		Framework: domain.FrameworkRawGo, CompositionMode: "mvc", RepoID: goRepo.RepoID, Branch: "main",
	})
	goEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: goSvc.ServiceID, ServerID: srv.ServerID,
		Name: "SecPatch RawGo Prod", Kind: "production", Domain: patchDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	if _, err := svc.ConfigureEnvSupplyChainPolicy(ctx, admin, org.OrgID, goEnv.EnvID, true, true); err != nil {
		t.Fatalf("ConfigureEnvSupplyChainPolicy: %v", err)
	}

	nexRepoDir := filepath.Join(baseDir, "nexos-sibling-repo")
	nexSHA, _ := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkNexosJS, "enterprise", nexRepoDir, svc.HostEnvironment())
	nexRepo, _ := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "Sibling NexosJS", "fpl/w86-sibling-nexos", nexRepoDir, "main", "", "", false)
	nexSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "sibling-nexos-svc",
		Framework: domain.FrameworkNexosJS, CompositionMode: "enterprise", RepoID: nexRepo.RepoID, Branch: "main",
	})
	nexEnv, _ := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: nexSvc.ServiceID, ServerID: srv.ServerID,
		Name: "Sibling Nexos Prod", Kind: "production", Domain: siblingDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})

	for _, d := range []struct {
		envID string
		sha   string
		dom   string
	}{
		{goEnv.EnvID, goSHA, patchDomain},
		{nexEnv.EnvID, nexSHA, siblingDomain},
	} {
		op, derr := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: d.envID, CommitSHA: d.sha})
		if derr != nil {
			t.Fatalf("TriggerDeployment(%s): %v", d.dom, derr)
		}
		if done := waitOp(op.OperationID); done.State != domain.OpSucceeded {
			t.Fatalf("deploy %s failed: %+v", d.dom, done)
		}
		autoRenew := true
		if tlsRec, terr := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
			OrgID: org.OrgID, EnvID: d.envID, Domain: d.dom, IssuerMode: "acme_local_ca", ChallengeType: "http-01", AutoRenew: &autoRenew,
		}); terr != nil || tlsRec.Status != "active" {
			t.Fatalf("IssueDomainTLSWithOptions(%s): %+v err=%v", d.dom, tlsRec, terr)
		}
	}

	inspV1, err := svc.InspectLiveEnvironment(ctx, admin, org.OrgID, goEnv.EnvID, 20)
	if err != nil || inspV1.ActiveReleaseID == "" {
		t.Fatalf("InspectLiveEnvironment(v1): %+v err=%v", inspV1, err)
	}
	v1RelID := inspV1.ActiveReleaseID

	doSNI := func(sniHost, method, path, body string) (int, string, error) {
		cli := &http.Client{
			Timeout: 6 * time.Second,
			Transport: &http.Transport{
				DisableKeepAlives: true,
				TLSClientConfig: &tls.Config{
					ServerName:         sniHost,
					MinVersion:         tls.VersionTLS13,
					InsecureSkipVerify: true,
				},
				DialContext: func(dctx context.Context, network, _ string) (net.Conn, error) {
					var d net.Dialer
					return d.DialContext(dctx, network, fmt.Sprintf("127.0.0.1:%d", httpsPort))
				},
			},
		}
		var rdr io.Reader
		if body != "" {
			rdr = strings.NewReader(body)
		}
		req, _ := http.NewRequestWithContext(ctx, method, "https://"+sniHost+path, rdr)
		req.Host = sniHost
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, herr := cli.Do(req)
		if herr != nil {
			return 0, "", herr
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b), nil
	}

	if st, _, err := doSNI(patchDomain, http.MethodPost, "/items", `{"key":"patch-item-1","value":"patch-ledger-item-01"}`); err != nil || st != http.StatusCreated {
		t.Fatalf("seed secpatch-go /items: st=%d err=%v", st, err)
	}
	if st, _, err := doSNI(siblingDomain, http.MethodPost, "/items", `{"key":"sib-item-1","value":"sibling-nexos-item-01"}`); err != nil || st != http.StatusCreated {
		t.Fatalf("seed sibling-nexos /items: st=%d err=%v", st, err)
	}

	// Start continuous concurrent TLS 1.3 SNI probers against BOTH secpatch-go AND sibling-nexos!
	var stopProbers atomic.Bool
	var goOK, goErr, sibOK, sibErr atomic.Int64
	var probeWG sync.WaitGroup
	probeWG.Add(2)
	go func() {
		defer probeWG.Done()
		for !stopProbers.Load() {
			st, b, e := doSNI(patchDomain, http.MethodGet, "/items", "")
			if e != nil || st != http.StatusOK || !strings.Contains(b, `"patch-ledger-item-01"`) {
				goErr.Add(1)
			} else {
				goOK.Add(1)
			}
			time.Sleep(40 * time.Millisecond)
		}
	}()
	go func() {
		defer probeWG.Done()
		for !stopProbers.Load() {
			st, b, e := doSNI(siblingDomain, http.MethodGet, "/items", "")
			if e != nil || st != http.StatusOK || !strings.Contains(b, `"sibling-nexos-item-01"`) {
				sibErr.Add(1)
			} else {
				sibOK.Add(1)
			}
			time.Sleep(40 * time.Millisecond)
		}
	}()

	// Phase 1: Apply live OS security patch marker over real OpenSSH + execute RestageEnvironmentSecurityPatch (USN-7186-1)
	sshApplyPatch := exec.CommandContext(ctx, "ssh",
		"-i", keyPath,
		"-o", "UserKnownHostsFile="+knownHostsPath,
		"-o", "StrictHostKeyChecking=accept-new",
		"-p", fmt.Sprintf("%d", sshPort),
		"root@127.0.0.1",
		"printf 'ADVISORY=USN-7186-1\\nRUNTIME=glibc-2.39-ubuntu4.6+go-sec1\\n' >/etc/rawxforge/os-security-patch.conf && chmod 644 /etc/rawxforge/os-security-patch.conf",
	)
	if out, err := sshApplyPatch.CombinedOutput(); err != nil {
		t.Fatalf("ssh apply OS security patch: %v\n%s", err, string(out))
	}

	patchRes, err := svc.RestageEnvironmentSecurityPatch(ctx, admin, control.SecurityPatchRestageInput{
		OrgID:                  org.OrgID,
		EnvID:                  goEnv.EnvID,
		PatchAdvisoryID:        "USN-7186-1",
		PatchedRuntimeRevision: "glibc-2.39-ubuntu4.6+go-sec1",
	})
	if err != nil {
		t.Fatalf("RestageEnvironmentSecurityPatch(USN-7186-1): %v", err)
	}
	if !patchRes.SignedSBOMVerified || !patchRes.ZeroThirdPartyVerified || patchRes.PreviousReleaseID != v1RelID || patchRes.RestagedHostsCount != 1 {
		t.Fatalf("unexpected RestageEnvironmentSecurityPatch result: %+v", patchRes)
	}

	// Verify re-bound SLSA v1.0 DSSE + CycloneDX/SPDX SBOM attestation via GetReleaseAttestation
	attRec, admVerdict, err := svc.GetReleaseAttestation(ctx, admin, org.OrgID, patchRes.PatchedReleaseID)
	if err != nil || !admVerdict.Admitted || !attRec.VerifiedOnHost || !attRec.ZeroThirdPartyOK || attRec.ManifestDigest != patchRes.PatchedManifestDigest {
		t.Fatalf("GetReleaseAttestation(%s) failed: verdict=%+v rec=%+v err=%v", patchRes.PatchedReleaseID, admVerdict, attRec, err)
	}

	// Prove HostAgent cryptographically rejects a tampered SLSA DSSE envelope under RequireSignedSBOM: true!
	patchedArt, err := svc.GetArtifact(ctx, org.OrgID, patchRes.PatchedArtifactID)
	if err != nil {
		t.Fatalf("GetArtifact: %v", err)
	}
	var tamperedDSSE sbom.DSSEEnvelope
	var cleanInv sbom.Inventory
	_ = json.Unmarshal([]byte(attRec.DSSEEnvelopeJSON), &tamperedDSSE)
	_ = json.Unmarshal([]byte(attRec.InventoryJSON), &cleanInv)
	if len(tamperedDSSE.Signatures) > 0 && len(tamperedDSSE.Signatures[0].Sig) > 4 {
		tamperedDSSE.Signatures[0].Sig = "AAAA" + tamperedDSSE.Signatures[0].Sig[4:]
	}
	agentCli, err := agent.DialAgentRPC(fmt.Sprintf("127.0.0.1:%d", rpcPort), tokDoc.RawBearerToken, hostID, certPEM, "")
	if err != nil {
		t.Fatalf("DialAgentRPC: %v", err)
	}
	_, tamperErr := agentCli.Invoke(ctx, agent.AgentServiceName, "StageAndVerify", agent.StageAndVerifyReq{
		EnvID:                     goEnv.EnvID,
		Domain:                    patchDomain,
		ReleaseID:                 "rel_tampered_dsse_probe",
		Epoch:                     patchRes.CutoverEpoch + 50,
		ManifestDigest:            patchedArt.ManifestDigest,
		Files:                     map[string][]byte{".probe": []byte("1")},
		ImageConfig:               patchedArt.ImageConfig,
		Annotations:               patchedArt.Annotations,
		Profile:                   patchedArt.ProfileSnapshot,
		Attestation:               patchedArt.Attestation,
		SLSAEnvelope:              &tamperedDSSE,
		SBOMInventory:             &cleanInv,
		RequireSignedSBOM:         true,
		RequireZeroThirdPartySBOM: true,
		AllowRoot:                 false,
		RuntimeUser:               "rawxapp",
	}, rpc.CallOptions{Version: agent.AgentContractV2})
	_ = agentCli.Close()
	if tamperErr == nil {
		t.Fatalf("expected HostAgent to reject tampered SLSA DSSE signature when RequireSignedSBOM=true")
	}

	// Verify live Linux rawxapp process carries RAWX_SECURITY_PATCH_ID=USN-7186-1 and serves v2.0.0+USN-7186-1!
	stHealthPatched, bodyHealthPatched, err := doSNI(patchDomain, http.MethodGet, "/healthz", "")
	if err != nil || stHealthPatched != http.StatusOK || !strings.Contains(bodyHealthPatched, `"v2.0.0+USN-7186-1"`) {
		t.Fatalf("expected v2.0.0+USN-7186-1 on /healthz, got st=%d body=%s err=%v", stHealthPatched, bodyHealthPatched, err)
	}

	readGoProcIdentityAndEnv := func() (string, string) {
		t.Helper()
		py := `
import glob, pwd
uid = pwd.getpwnam("rawxapp").pw_uid
for p in sorted(glob.glob("/proc/[0-9]*/status")):
    try:
        pid = p.split("/")[2]
        st = open(p).read()
        if f"Uid:\t{uid}\t" not in st:
            continue
        env = open(f"/proc/{pid}/environ", "rb").read().decode("utf-8", "ignore")
        if "RAWX_SECURITY_PATCH_ID=" in env:
            stat_fields = open(f"/proc/{pid}/stat").read().rsplit(")", 1)[1].split()
            ident = f"{pid}:{stat_fields[19]}"
            print(ident + "|" + env.replace("\x00", ";"))
            raise SystemExit(0)
    except Exception:
        pass
`
		out, cerr := exec.CommandContext(ctx, "docker", "exec", "-u", "rawxapp", cname, "python3", "-c", py).CombinedOutput()
		if cerr != nil {
			t.Fatalf("inspect rawxapp /proc environ: %v\n%s", cerr, string(out))
		}
		parts := strings.SplitN(strings.TrimSpace(string(out)), "|", 2)
		if len(parts) != 2 {
			t.Fatalf("unexpected /proc environ output: %q", string(out))
		}
		return parts[0], parts[1]
	}

	pidBeforeBadPatch, envStr := readGoProcIdentityAndEnv()
	if !strings.Contains(envStr, "RAWX_SECURITY_PATCH_ID=USN-7186-1") || !strings.Contains(envStr, "RAWX_RUNTIME_PATCH_REV=glibc-2.39-ubuntu4.6+go-sec1") {
		t.Fatalf("expected RAWX_SECURITY_PATCH_ID=USN-7186-1 in live rawxapp /proc environ, got: %s", envStr)
	}

	// Phase 2: Attempt broken-ABI security-patch candidate (USN-7186-2-BAD-ABI) -> rejected before cutover with ZERO PID churn!
	_, badPatchErr := svc.RestageEnvironmentSecurityPatch(ctx, admin, control.SecurityPatchRestageInput{
		OrgID:                  org.OrgID,
		EnvID:                  goEnv.EnvID,
		PatchAdvisoryID:        "USN-7186-2-BAD-ABI",
		PatchedRuntimeRevision: "glibc-2.99-broken-abi",
		CandidateOverlayFiles: map[string][]byte{
			patchedArt.ProfileSnapshot.Entrypoint: []byte("#!/bin/sh\necho 'symbol lookup error: GLIBC_2.99 not defined' >&2\nexit 127\n"),
		},
	})
	if badPatchErr == nil {
		t.Fatalf("expected broken-ABI security patch candidate to be rejected by StageAndVerify")
	}
	pidAfterBadPatch, _ := readGoProcIdentityAndEnv()
	if pidAfterBadPatch != pidBeforeBadPatch {
		t.Fatalf("expected ZERO PID churn when broken-ABI patch rejected before cutover, got %s -> %s", pidBeforeBadPatch, pidAfterBadPatch)
	}

	// Phase 3: Zero-Downtime Rollback to initial v1.0.0 attested release + post-rollback write!
	rbOp, err := svc.TriggerRollback(ctx, admin, org.OrgID, goEnv.EnvID, v1RelID)
	if err != nil {
		t.Fatalf("TriggerRollback(%s): %v", v1RelID, err)
	}
	if done := waitOp(rbOp.OperationID); done.State != domain.OpSucceeded {
		t.Fatalf("TriggerRollback operation failed: %+v", done)
	}
	stHealthRB, bodyHealthRB, err := doSNI(patchDomain, http.MethodGet, "/healthz", "")
	if err != nil || stHealthRB != http.StatusOK || !strings.Contains(bodyHealthRB, `"v1.0.0"`) {
		t.Fatalf("expected v1.0.0 after rollback, got st=%d body=%s err=%v", stHealthRB, bodyHealthRB, err)
	}
	if stPostRB, _, err := doSNI(patchDomain, http.MethodPost, "/items", `{"key":"patch-item-2","value":"patch-ledger-item-02"}`); err != nil || stPostRB != http.StatusCreated {
		t.Fatalf("post-rollback write failed: st=%d err=%v", stPostRB, err)
	}

	// Co-verify Wave 86 GalilPark (565th) & GabowScaling (566th) HostAgent RPCs on the Linux host!
	glp, err := svc.RunOrgGalilParkCertify(ctx, admin, control.RunGalilParkInput{
		OrgID: org.OrgID, ServerID: srv.ServerID, ScannerName: "secpatch-565-galilpark", Preset: "clean_galilpark_witnessfree_bpf",
	})
	if err != nil || !glp.HostAgentVerified || !glp.GateGalilParkSafe {
		t.Fatalf("RunOrgGalilParkCertify failed: %+v err=%v", glp, err)
	}
	gbw, err := svc.RunOrgGabowScalingCertify(ctx, admin, control.RunGabowScalingInput{
		OrgID: org.OrgID, ServerID: srv.ServerID, TopologyName: "secpatch-566-gabowscaling", Preset: "gabow_bit_scaling_optimal",
	})
	if err != nil || !gbw.HostAgentVerified || !gbw.GateGabowScalingSafe {
		t.Fatalf("RunOrgGabowScalingCertify failed: %+v err=%v", gbw, err)
	}

	stopProbers.Store(true)
	probeWG.Wait()
	if goErr.Load() != 0 || sibErr.Load() != 0 || goOK.Load() < 10 || sibOK.Load() < 10 {
		t.Fatalf("expected 0 TLS 1.3 SNI drops across both workloads during live security-patch restage & rollback, got go=(%d ok/%d err) sib=(%d ok/%d err)",
			goOK.Load(), goErr.Load(), sibOK.Load(), sibErr.Load())
	}

	t.Logf("SSHD_ZERO_DOWNTIME_SECURITY_PATCH_RESTAGE_SLSA_REBIND_ROLLBACK_PASS: USN-7186-1 live re-staged & SLSA-attested -> tampered DSSE & broken ABI rejected (0 PID churn) -> rolled back to v1.0.0, %d secpatch reads + %d sibling reads / 0 drops!",
		goOK.Load(), sibOK.Load())
}
