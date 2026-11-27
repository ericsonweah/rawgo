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
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
	"github.com/ericsonweah/rawgo/primitives/servicemesh"
)

// TestDisposableSSHDSPIFFEMeshSVIDRotationAndPeerEnforcementE2E verifies on a live disposable
// linux/amd64 OpenSSH target (`rf-sshd-vps:local` enrolled via `run-authorized-hostinger-cutover.sh`):
//  1. Deploying two non-root `rawxapp` environments (`mesh-gateway-api` and `mesh-ledger-core`)
//     behind RFC 8555 ACME `http-01` TLS 1.3 SNI on the enrolled Linux host.
//  2. Minting & provisioning short-lived SPIFFE X.509v3 workload SVIDs (`IssueOrRotateEnvMeshIdentity`)
//     onto `/var/lib/rawxforge/mesh/<envID>/{svid_cert.pem,svid_key.pem,mesh_ca_bundle.pem}` with
//     `0700`/`0600` non-root `rawxapp` ownership.
//  3. Running real Node.js TLS 1.3 mutual-TLS workload peers strictly as non-root `rawxapp` inside the
//     Linux container, proving:
//       - Authenticated `gateway -> ledger` TLS 1.3 mTLS handshake verifying the peer's X.509 URI SAN
//         (`spiffe://<trust_domain>/env/<gatewayEnvID>/svc/mesh-gateway-api`) and serial #1.
//       - Live SVID rotation (`RotationCount: 1 -> 2`) across both services with zero restart, proving
//         both rotated serial #2 certificates authenticate immediately as `rawxapp`.
//       - Unauthenticated connections (no client SVID) and rogue-CA client SVIDs (`rogue.mesh.evil`)
//         are rejected at the TLS 1.3 handshake layer.
func TestDisposableSSHDSPIFFEMeshSVIDRotationAndPeerEnforcementE2E(t *testing.T) {
	for _, bin := range []string{"docker", "ssh-keygen", "ssh"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed; skipping OpenSSH SPIFFE mTLS mesh E2E", bin)
		}
	}
	if err := exec.Command("docker", "image", "inspect", "rf-sshd-vps:local").Run(); err != nil {
		t.Skip("rf-sshd-vps:local image not present; skipping OpenSSH SPIFFE mTLS mesh E2E")
	}

	ctx := context.Background()
	baseDir := t.TempDir()
	dataDir := filepath.Join(baseDir, "spiffe-mesh-control-data")
	kitDir := filepath.Join(baseDir, "spiffe-mesh-kit")

	appRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve appRoot: %v", err)
	}
	rawgoRoot, err := filepath.Abs(filepath.Join(appRoot, "..", ".."))
	if err != nil {
		t.Fatalf("resolve rawgoRoot: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-mesh-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = appRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	const hostID = "srv_sshd_spiffe_mesh_01"
	const gatewayDomain = "gateway.spiffemesh.pilot.internal"
	const ledgerDomain = "ledger.spiffemesh.pilot.internal"

	if out, err := exec.CommandContext(ctx, cliBin,
		"pilot-kit",
		"--app-root", appRoot,
		"--data-dir", dataDir,
		"--out", kitDir,
		"--server-id", hostID,
		"--name", "sshd-spiffe-mesh-01",
		"--arch", "amd64",
		"--pilot-domain", gatewayDomain,
	).CombinedOutput(); err != nil {
		t.Fatalf("pilot-kit failed: %v\n%s", err, string(out))
	}
	if preflightOut, err := exec.CommandContext(ctx, cliBin, "pilot-preflight", "--kit", kitDir).CombinedOutput(); err != nil || !strings.Contains(string(preflightOut), `"ok": true`) {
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

	cname := fmt.Sprintf("rf-sshd-spiffe-%d", time.Now().UnixNano()%100000)
	sshPort := reserveFreeLocalTCPPort(t)
	rpcPort := reserveFreeLocalTCPPort(t)
	httpPort := reserveFreeLocalTCPPort(t)
	httpsPort := reserveFreeLocalTCPPort(t)
	legacyHTTP := reserveFreeLocalTCPPort(t)
	legacyHTTPS := reserveFreeLocalTCPPort(t)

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
		"-p", fmt.Sprintf("127.0.0.1:%d:80", legacyHTTP),
		"-p", fmt.Sprintf("127.0.0.1:%d:443", legacyHTTPS),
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
	for time.Now().Before(time.Now().Add(12 * time.Second)) {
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
nohup /var/lib/rawxforge/bin/rawxforge-agent run --config /etc/rawxforge/agent.json >/var/log/rawxforge-agent.log 2>&1 </dev/null &
`, httpPort, httpsPort)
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
		BootstrapToken:     "rfboot_spiffe_mesh_0123456789abcdef",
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
		"rfboot_spiffe_mesh_0123456789abcdef",
		"spiffe-mesh@firstprinciplelab.test",
		"SPIFFE Mesh Architect",
		"FirstPrinciple#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "First Principle Zero-Trust Mesh", "spiffe-mesh@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sshd-spiffe-mesh-01", "us-east", fmt.Sprintf("127.0.0.1:%d", rpcPort), tokDoc.RawBearerToken, strings.TrimSpace(string(certRaw)))
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: %+v err=%v", srv, err)
	}

	repoDir := filepath.Join(baseDir, "rawnode-spiffe-repo")
	v1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Zero-Trust SPIFFE Mesh", "Workload X.509v3 SVID mTLS 1.3 + Live Rotation + Rogue CA Rejection")
	repoRec, err := svc.ConnectRepository(ctx, admin, org.OrgID, "github", "SPIFFE Mesh RawNode", "fpl/spiffe-mesh-rawnode", repoDir, "main", "", "whsec_spiffe_mesh_2026", true)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}

	gatewaySvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "mesh-gateway-api",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: repoRec.RepoID, Branch: "main",
	})
	ledgerSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "mesh-ledger-core",
		Framework: domain.FrameworkRawNode, CompositionMode: "mvc", RepoID: repoRec.RepoID, Branch: "main",
	})

	gatewayEnv, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: gatewaySvc.ServiceID, ServerID: srv.ServerID,
		Name: "Gateway Prod", Kind: "production", Domain: gatewayDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(gateway): %v", err)
	}
	ledgerEnv, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: ledgerSvc.ServiceID, ServerID: srv.ServerID,
		Name: "Ledger Prod", Kind: "production", Domain: ledgerDomain, AllowRootFixture: false, RuntimeUser: "rawxapp",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(ledger): %v", err)
	}

	opGw, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{OrgID: org.OrgID, EnvID: gatewayEnv.EnvID, CommitSHA: v1SHA})
	if err != nil {
		t.Fatalf("TriggerDeployment(gateway): %v", err)
	}
	wctx, cancel := context.WithTimeout(ctx, 180*time.Second)
	doneGw, err := svc.WaitForOperation(wctx, org.OrgID, opGw.OperationID)
	cancel()
	if err != nil || doneGw.State != domain.OpSucceeded {
		t.Fatalf("gateway deploy failed: %+v err=%v", doneGw, err)
	}

	tlsGw, err := svc.IssueDomainTLSWithOptions(ctx, admin, control.IssueDomainTLSInput{
		OrgID: org.OrgID, EnvID: gatewayEnv.EnvID, Domain: gatewayDomain, IssuerMode: "acme_local_ca", ChallengeType: "http-01",
	})
	if err != nil || tlsGw.Status != "active" {
		t.Fatalf("IssueDomainTLSWithOptions(gateway): %+v err=%v", tlsGw, err)
	}

	// Verify public TLS 1.3 SNI ingress on gateway
	httpsCli := &http.Client{
		Timeout: 6 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
			TLSClientConfig: &tls.Config{
				MinVersion:         tls.VersionTLS13,
				ServerName:         gatewayDomain,
				InsecureSkipVerify: true,
			},
		},
	}
	reqVer, _ := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("https://127.0.0.1:%d/version", httpsPort), nil)
	reqVer.Host = gatewayDomain
	respVer, err := httpsCli.Do(reqVer)
	if err != nil || respVer.StatusCode != http.StatusOK {
		t.Fatalf("gateway TLS 1.3 check failed: resp=%v err=%v", respVer, err)
	}
	rawVer, _ := io.ReadAll(respVer.Body)
	_ = respVer.Body.Close()
	if !strings.Contains(string(rawVer), `"v1.0.0"`) {
		t.Fatalf("expected v1.0.0 on gateway, got %s", string(rawVer))
	}

	// =========================================================================
	// 1. Provision Initial SPIFFE X.509v3 Workload SVIDs (#1) for Both Services
	// =========================================================================
	gwMesh1, err := svc.IssueOrRotateEnvMeshIdentity(ctx, admin, control.IssueMeshIdentityInput{
		OrgID: org.OrgID, EnvID: gatewayEnv.EnvID, TTLHours: 12,
	})
	if err != nil || !gwMesh1.HostVerifiedmTLS || gwMesh1.RotationCount != 1 {
		t.Fatalf("IssueOrRotateEnvMeshIdentity(gateway #1): %+v err=%v", gwMesh1, err)
	}
	ldMesh1, err := svc.IssueOrRotateEnvMeshIdentity(ctx, admin, control.IssueMeshIdentityInput{
		OrgID: org.OrgID, EnvID: ledgerEnv.EnvID, TTLHours: 12,
	})
	if err != nil || !ldMesh1.HostVerifiedmTLS || ldMesh1.RotationCount != 1 {
		t.Fatalf("IssueOrRotateEnvMeshIdentity(ledger #1): %+v err=%v", ldMesh1, err)
	}

	// Start a real Node.js TLS 1.3 mutual-TLS service listener inside the Linux container
	// running STRICTLY as non-root `rawxapp`, dynamically loading ledgerEnv's SVID per connection!
	startLedgerMTLSScript := fmt.Sprintf(`set -e
cat >/tmp/ledger_mtls_server.mjs <<'MJS'
import fs from 'node:fs';
import tls from 'node:tls';
import crypto from 'node:crypto';

const meshDir = %q;
const trustDomain = %q;

function loadCreds() {
  return {
    cert: fs.readFileSync(meshDir + '/svid_cert.pem'),
    key: fs.readFileSync(meshDir + '/svid_key.pem'),
    ca: fs.readFileSync(meshDir + '/mesh_ca_bundle.pem'),
  };
}

const initial = loadCreds();
const srv = tls.createServer({
  ...initial,
  minVersion: 'TLSv1.3',
  maxVersion: 'TLSv1.3',
  requestCert: true,
  rejectUnauthorized: true,
  SNICallback: (_servername, cb) => {
    try {
      const fresh = loadCreds();
      cb(null, tls.createSecureContext({
        ...fresh,
        minVersion: 'TLSv1.3',
        maxVersion: 'TLSv1.3',
      }));
    } catch (e) {
      cb(e);
    }
  },
}, (sock) => {
  const peer = sock.getPeerCertificate();
  const san = String(peer.subjectaltname || '');
  const prefix = 'URI:spiffe://' + trustDomain + '/';
  if (!san.includes(prefix)) {
    sock.end(JSON.stringify({ ok: false, error: 'untrusted_spiffe_san', san }) + '\n');
    return;
  }
  const uri = san.split(',').map((s) => s.trim()).find((s) => s.startsWith('URI:'))?.slice(4) || '';
  const curServerCert = new crypto.X509Certificate(fs.readFileSync(meshDir + '/svid_cert.pem'));
  sock.end(JSON.stringify({
    ok: true,
    tls_protocol: sock.getProtocol(),
    peer_spiffe_id: uri,
    peer_serial: String(peer.serialNumber || '').toLowerCase(),
    server_serial: String(curServerCert.serialNumber || '').toLowerCase(),
  }) + '\n');
});

srv.listen(19443, '127.0.0.1');
MJS
chmod 644 /tmp/ledger_mtls_server.mjs
nohup /usr/sbin/runuser -u rawxapp -- node /tmp/ledger_mtls_server.mjs >/tmp/ledger_mtls.log 2>&1 </dev/null &
for i in $(seq 1 30); do
  python3 -c 'import socket; s=socket.create_connection(("127.0.0.1",19443),0.2); s.close()' 2>/dev/null && exit 0
  sleep 0.1
done
cat /tmp/ledger_mtls.log || true
exit 1
`, "/var/lib/rawxforge/mesh/"+ledgerEnv.EnvID, ldMesh1.TrustDomain)

	if out, err := exec.CommandContext(ctx, "docker", "exec", cname, "bash", "-c", startLedgerMTLSScript).CombinedOutput(); err != nil {
		t.Fatalf("start non-root rawxapp ledger mTLS listener: %v\n%s", err, string(out))
	}

	probeMTLSAsRawxapp := func(certDir string, includeClientCert bool) (string, error) {
		probeMJS := fmt.Sprintf(`
import fs from 'node:fs';
import tls from 'node:tls';

const dir = %q;
const withClient = %v;
const opts = {
  host: '127.0.0.1',
  port: 19443,
  servername: %q,
  minVersion: 'TLSv1.3',
  maxVersion: 'TLSv1.3',
  ca: fs.readFileSync(%q),
};
if (withClient) {
  opts.cert = fs.readFileSync(dir + '/svid_cert.pem');
  opts.key = fs.readFileSync(dir + '/svid_key.pem');
}

const sock = tls.connect(opts, () => {});
let buf = '';
sock.on('data', (d) => { buf += d.toString('utf8'); });
sock.on('end', () => {
  if (!buf.trim()) {
    console.error('EOF_WITHOUT_DATA');
    process.exit(2);
  }
  console.log(buf.trim());
  process.exit(0);
});
sock.on('error', (e) => {
  console.error('TLS_ERR:' + e.message);
  process.exit(3);
});
`, certDir, includeClientCert, fmt.Sprintf("mesh-ledger-core.%s.mesh.internal", ledgerEnv.EnvID), "/var/lib/rawxforge/mesh/"+ledgerEnv.EnvID+"/mesh_ca_bundle.pem")
		cmd := exec.CommandContext(ctx, "docker", "exec", cname, "/usr/sbin/runuser", "-u", "rawxapp", "--", "node", "--input-type=module", "-e", probeMJS)
		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}

	// Verify SVID #1 peer-to-peer mutual TLS 1.3 handshake as non-root `rawxapp`!
	gwDir := "/var/lib/rawxforge/mesh/" + gatewayEnv.EnvID
	res1, err := probeMTLSAsRawxapp(gwDir, true)
	if err != nil {
		t.Fatalf("gateway -> ledger SPIFFE mTLS #1 failed: %v (%s)", err, res1)
	}
	if !strings.Contains(res1, `"ok":true`) ||
		!strings.Contains(res1, `"TLSv1.3"`) ||
		!strings.Contains(res1, gwMesh1.SPIFFEID) ||
		!strings.Contains(strings.ToLower(res1), strings.TrimLeft(strings.ToLower(gwMesh1.SerialHex), "0")) {
		t.Fatalf("unexpected mTLS #1 peer verification payload: %s (want spiffe=%s serial=%s)", res1, gwMesh1.SPIFFEID, gwMesh1.SerialHex)
	}

	// =========================================================================
	// 2. Live SVID Rotation (#1 -> #2) Across Both Services & Zero-Restart Cutover
	// =========================================================================
	gwMesh2, err := svc.IssueOrRotateEnvMeshIdentity(ctx, admin, control.IssueMeshIdentityInput{
		OrgID: org.OrgID, EnvID: gatewayEnv.EnvID, TTLHours: 6,
	})
	if err != nil || gwMesh2.RotationCount != 2 || gwMesh2.SerialHex == gwMesh1.SerialHex {
		t.Fatalf("expected rotated gateway SVID #2 with new serial, got %+v err=%v", gwMesh2, err)
	}
	ldMesh2, err := svc.IssueOrRotateEnvMeshIdentity(ctx, admin, control.IssueMeshIdentityInput{
		OrgID: org.OrgID, EnvID: ledgerEnv.EnvID, TTLHours: 6,
	})
	if err != nil || ldMesh2.RotationCount != 2 || ldMesh2.SerialHex == ldMesh1.SerialHex {
		t.Fatalf("expected rotated ledger SVID #2 with new serial, got %+v err=%v", ldMesh2, err)
	}

	res2, err := probeMTLSAsRawxapp(gwDir, true)
	if err != nil {
		t.Fatalf("gateway -> ledger SPIFFE mTLS #2 (post-rotation) failed: %v (%s)", err, res2)
	}
	gwSer2Trim := strings.TrimLeft(strings.ToLower(gwMesh2.SerialHex), "0")
	ldSer2Trim := strings.TrimLeft(strings.ToLower(ldMesh2.SerialHex), "0")
	if !strings.Contains(strings.ToLower(res2), gwSer2Trim) || !strings.Contains(strings.ToLower(res2), ldSer2Trim) {
		t.Fatalf("expected post-rotation mTLS payload to present BOTH rotated serials (gw=%s ld=%s), got: %s",
			gwMesh2.SerialHex, ldMesh2.SerialHex, res2)
	}

	// =========================================================================
	// 3. Enforce Zero-Trust Rejection of Missing Client SVID & Rogue-CA SVID
	// =========================================================================
	if outNoCert, errNoCert := probeMTLSAsRawxapp(gwDir, false); errNoCert == nil {
		t.Fatalf("expected unauthenticated client (no SVID) to be rejected by TLS 1.3 mTLS listener, got: %s", outNoCert)
	}

	rogueCA, err := servicemesh.NewMeshTrustCA("rogue.mesh.evil", 24*time.Hour, time.Now().UTC())
	if err != nil {
		t.Fatalf("NewMeshTrustCA(rogue): %v", err)
	}
	rogueSVID, err := servicemesh.IssueWorkloadSVID(rogueCA, gatewayEnv.EnvID, "mesh-gateway-api", time.Hour, time.Now().UTC())
	if err != nil {
		t.Fatalf("IssueWorkloadSVID(rogue): %v", err)
	}
	writeRogueScript := fmt.Sprintf(`set -e
mkdir -p /tmp/rogue-mesh && chmod 755 /tmp/rogue-mesh
cat >/tmp/rogue-mesh/svid_cert.pem <<'PEM'
%s
PEM
cat >/tmp/rogue-mesh/svid_key.pem <<'PEM'
%s
PEM
chmod 644 /tmp/rogue-mesh/svid_cert.pem /tmp/rogue-mesh/svid_key.pem
`, strings.TrimSpace(rogueSVID.LeafCertPEM), strings.TrimSpace(rogueSVID.PrivateKeyPEM))
	if out, err := exec.CommandContext(ctx, "docker", "exec", cname, "bash", "-c", writeRogueScript).CombinedOutput(); err != nil {
		t.Fatalf("stage rogue SVID: %v (%s)", err, string(out))
	}
	if outRogue, errRogue := probeMTLSAsRawxapp("/tmp/rogue-mesh", true); errRogue == nil {
		t.Fatalf("expected rogue-CA SVID to be rejected at TLS 1.3 mTLS handshake, got: %s", outRogue)
	}
}
