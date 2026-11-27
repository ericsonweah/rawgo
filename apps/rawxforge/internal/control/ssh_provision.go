package control

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
	"github.com/ericsonweah/rawgo/primitives/store"
)

var sshTargetPattern = regexp.MustCompile(`^[A-Za-z0-9._-]+@([A-Za-z0-9._-]+|\[[0-9a-fA-F:]+\])$`)

// SSHProvisionSpec configures automated remote BYOS kit execution and TLS RPC enrollment over OpenSSH.
type SSHProvisionSpec struct {
	ExistingServerID string // optional: push an already-prepared Option A BYOS kit over SSH
	Name             string
	SSHTarget        string // required: user@host
	SSHPort          int    // default 22
	IdentityFile     string // optional explicit SSH private key path
	TargetArch       string // "auto", "amd64", or "arm64"
	RPCPort          int    // default 9443
	HTTPPort         int    // default 80
	HTTPSPort        int    // default 443
	EnableUFW        bool
	RPCAddrOverride  string // optional host:port when connecting through port forwarding / NAT
	HTTPAddrOverride string // optional host:port override for forwarded HTTP edge
}

func parseAndValidateSSHTarget(raw string) (user, host, normalized string, err error) {
	clean := strings.TrimSpace(raw)
	if clean == "" || len(clean) > 255 || !sshTargetPattern.MatchString(clean) {
		return "", "", "", fmt.Errorf("%w: SSH target must be in user@host format (for example root@203.0.113.10)", ErrInvalidInput)
	}
	at := strings.IndexByte(clean, '@')
	user = clean[:at]
	host = clean[at+1:]
	if strings.HasPrefix(user, "-") || strings.HasPrefix(host, "-") {
		return "", "", "", fmt.Errorf("%w: SSH user and host must not start with '-'", ErrInvalidInput)
	}
	unbracketed := strings.TrimPrefix(strings.TrimSuffix(host, "]"), "[")
	return user, unbracketed, clean, nil
}

func validateOptionalIdentityFile(raw string) (string, error) {
	clean := strings.TrimSpace(raw)
	if clean == "" {
		return "", nil
	}
	if strings.HasPrefix(clean, "-") || strings.ContainsAny(clean, "\x00\r\n") {
		return "", fmt.Errorf("%w: invalid SSH identity file path", ErrInvalidInput)
	}
	abs, err := filepath.Abs(filepath.Clean(clean))
	if err != nil {
		return "", fmt.Errorf("%w: invalid SSH identity file path: %v", ErrInvalidInput, err)
	}
	st, err := os.Stat(abs)
	if err != nil || !st.Mode().IsRegular() {
		return "", fmt.Errorf("%w: SSH identity file %q does not exist or is not a regular file", ErrInvalidInput, clean)
	}
	return abs, nil
}

// ProvisionBYOSServerViaSSH connects to a target Linux VPS using the system OpenSSH client in
// non-interactive BatchMode, auto-detects or verifies CPU architecture (amd64/arm64), streams the
// Vault-backed Option A BYOS bootstrap kit + static rawxforge-agent binary over a single SSH tunnel,
// retrieves the generated TLS certificate, and completes SHA-256-pinned agent enrollment automatically.
func (s *Service) ProvisionBYOSServerViaSSH(
	ctx context.Context,
	actor *domain.User,
	orgID string,
	spec SSHProvisionSpec,
) (domain.Server, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleAdmin, "server.ssh_provision")
	if err != nil {
		return domain.Server{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.Server{}, err
	}

	_, sshHost, sshTarget, err := parseAndValidateSSHTarget(spec.SSHTarget)
	if err != nil {
		return domain.Server{}, err
	}
	isLoopback := sshHost == "127.0.0.1" || strings.EqualFold(sshHost, "localhost") || sshHost == "::1"
	if isLoopback && !s.AllowLocalFixtures {
		return domain.Server{}, fmt.Errorf("%w: loopback SSH targets require --allow-local-fixtures", ErrInvalidInput)
	}

	sshPort := spec.SSHPort
	if sshPort <= 0 {
		sshPort = 22
	}
	if sshPort > 65535 {
		return domain.Server{}, fmt.Errorf("%w: SSH port must be between 1 and 65535", ErrInvalidInput)
	}
	idFile, err := validateOptionalIdentityFile(spec.IdentityFile)
	if err != nil {
		return domain.Server{}, err
	}

	rpcPort := spec.RPCPort
	if rpcPort <= 0 || rpcPort > 65535 {
		rpcPort = 9443
	}
	httpPort := spec.HTTPPort
	if httpPort <= 0 || httpPort > 65535 {
		httpPort = 80
	}
	httpsPort := spec.HTTPSPort
	if httpsPort <= 0 || httpsPort > 65535 {
		httpsPort = 443
	}

	sshBin, err := exec.LookPath("ssh")
	if err != nil {
		return domain.Server{}, fmt.Errorf("system OpenSSH client ('ssh') not found in PATH: %w", err)
	}

	workDir := filepath.Join(s.DataDir, "work")
	_ = os.MkdirAll(workDir, 0o700)
	tmpSessionDir, err := os.MkdirTemp(workDir, "ssh-prov-*")
	if err != nil {
		return domain.Server{}, err
	}
	defer func() { _ = os.RemoveAll(tmpSessionDir) }()

	knownHostsPath := filepath.Join(workDir, "ssh_known_hosts")
	if isLoopback {
		knownHostsPath = filepath.Join(tmpSessionDir, "known_hosts")
	}

	buildSSHArgs := func(remoteCmd string) []string {
		args := []string{
			"-o", "BatchMode=yes",
			"-o", "ConnectTimeout=10",
			"-o", "StrictHostKeyChecking=accept-new",
			"-o", "UserKnownHostsFile=" + knownHostsPath,
			"-p", strconv.Itoa(sshPort),
		}
		if idFile != "" {
			args = append(args, "-o", "IdentitiesOnly=yes", "-i", idFile)
		}
		args = append(args, "--", sshTarget, remoteCmd)
		return args
	}

	// Step 1: Probe target OS & CPU architecture over SSH before compiling/streaming
	probeCtx, cancelProbe := context.WithTimeout(ctx, 20*time.Second)
	probeCmd := exec.CommandContext(probeCtx, sshBin, buildSSHArgs("uname -s -m")...)
	var probeStdout, probeStderr bytes.Buffer
	probeCmd.Stdout = &probeStdout
	probeCmd.Stderr = &probeStderr
	perr := probeCmd.Run()
	cancelProbe()
	if perr != nil {
		cleanOut := s.scrubKnownSecrets(orgID, "", strings.TrimSpace(probeStderr.String()))
		return domain.Server{}, fmt.Errorf("SSH connection to %s (port %d) failed: %v (%s)", sshTarget, sshPort, perr, cleanOut)
	}
	fields := strings.Fields(strings.TrimSpace(probeStdout.String()))
	if len(fields) < 2 || !strings.EqualFold(fields[0], "Linux") {
		return domain.Server{}, fmt.Errorf("%w: remote host reported %q; expected a Linux target server", ErrInvalidInput, strings.TrimSpace(probeStdout.String()))
	}
	var detectedArch string
	switch strings.ToLower(fields[1]) {
	case "x86_64", "amd64":
		detectedArch = "amd64"
	case "aarch64", "arm64":
		detectedArch = "arm64"
	default:
		return domain.Server{}, fmt.Errorf("%w: unsupported remote Linux CPU architecture %q (expected x86_64 or aarch64)", ErrInvalidInput, fields[1])
	}

	reqArch := strings.ToLower(strings.TrimSpace(spec.TargetArch))
	if (reqArch == "amd64" || reqArch == "arm64") && reqArch != detectedArch {
		return domain.Server{}, fmt.Errorf("%w: selected linux/%s, but remote VPS reported %s (linux/%s)", ErrInvalidInput, reqArch, fields[1], detectedArch)
	}

	// Step 2: Either reuse an existing Option A BYOS kit or prepare a fresh Vault-sealed kit
	var srv domain.Server
	var script string
	if existingID := strings.TrimSpace(spec.ExistingServerID); existingID != "" {
		existingSrv, gerr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, existingID, orgID)
		if gerr != nil {
			return domain.Server{}, gerr
		}
		meta, _ := s.Vault.GetTenantSecret(orgID, orgID, "servers/"+existingSrv.ServerID+"/bootstrap")
		if meta == nil {
			meta = make(map[string]string)
		}
		meta["arch"] = detectedArch
		if spec.RPCPort > 0 {
			meta["rpc_port"] = strconv.Itoa(rpcPort)
		} else if p, err := strconv.Atoi(meta["rpc_port"]); err == nil && p > 0 {
			rpcPort = p
		}
		if spec.HTTPPort > 0 {
			meta["http_port"] = strconv.Itoa(httpPort)
		}
		if spec.HTTPSPort > 0 {
			meta["https_port"] = strconv.Itoa(httpsPort)
		}
		_ = s.Vault.PutTenantSecret(orgID, orgID, "servers/"+existingSrv.ServerID+"/bootstrap", meta)
		existingSrv.Arch = detectedArch
		rawSrv, _ := json.Marshal(existingSrv)
		_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
			return txUpsertMap(tx, domain.TableServers, existingSrv.ServerID, map[string]string{
				"org_id":      orgID,
				"state":       string(existingSrv.State),
				"record_json": string(rawSrv),
			})
		})

		rendered, updatedSrv, rerr := s.RenderBYOSBootstrapScript(ctx, actor, orgID, existingSrv.ServerID)
		if rerr != nil {
			return domain.Server{}, rerr
		}
		srv = updatedSrv
		script = rendered
	} else {
		srvName := strings.TrimSpace(spec.Name)
		if srvName == "" {
			srvName = "vps-" + strings.ReplaceAll(sshHost, ".", "-")
		}
		preparedSrv, preparedScript, kerr := s.PrepareBYOSServerKit(ctx, actor, orgID, BYOSKitSpec{
			Name:       srvName,
			TargetArch: detectedArch,
			RPCPort:    rpcPort,
			HTTPPort:   httpPort,
			HTTPSPort:  httpsPort,
			EnableUFW:  spec.EnableUFW,
		})
		if kerr != nil {
			return domain.Server{}, kerr
		}
		srv = preparedSrv
		script = preparedScript
	}

	// Step 3: Cross-compile static CGO_ENABLED=0 rawxforge-agent for detected Linux architecture
	binPath, _, berr := s.BuildLinuxAgentBinary(ctx, detectedArch)
	if berr != nil {
		return srv, berr
	}
	binBytes, rerr := os.ReadFile(binPath)
	if rerr != nil {
		return srv, rerr
	}

	// Step 4: Stream Option A kit (agent binary + bootstrap.sh) over a single SSH pipe and capture agent_cert.pem
	agentFn := "rawxforge-agent-linux-" + detectedArch
	kitTarGz, _, terr := profiles.CreateDeterministicTarGz(map[string][]byte{
		agentFn:        binBytes,
		"bootstrap.sh": []byte(script),
	})
	if terr != nil {
		return srv, terr
	}

	remoteInstallCmd := `set -euo pipefail
umask 077
tmp_dir="$(mktemp -d /tmp/rawxforge-kit.XXXXXX)"
trap 'rm -rf "$tmp_dir"' EXIT
tar -xzf - -C "$tmp_dir"
chmod 0755 "$tmp_dir/` + agentFn + `" "$tmp_dir/bootstrap.sh"
if [ "$(id -u)" -eq 0 ]; then
  (cd "$tmp_dir" && bash ./bootstrap.sh >/dev/null)
  cat /var/lib/rawxforge/agent_cert.pem
else
  (cd "$tmp_dir" && sudo -n bash ./bootstrap.sh >/dev/null)
  sudo -n cat /var/lib/rawxforge/agent_cert.pem
fi`

	execCtx, cancelExec := context.WithTimeout(ctx, 90*time.Second)
	sshCmd := exec.CommandContext(execCtx, sshBin, buildSSHArgs(remoteInstallCmd)...)
	sshCmd.Stdin = bytes.NewReader(kitTarGz)
	var stdoutBuf, stderrBuf bytes.Buffer
	sshCmd.Stdout = &stdoutBuf
	sshCmd.Stderr = &stderrBuf
	runErr := sshCmd.Run()
	cancelExec()
	if runErr != nil {
		errDetail := s.scrubKnownSecrets(orgID, "", strings.TrimSpace(stderrBuf.String()))
		return srv, fmt.Errorf("remote BYOS bootstrap over SSH failed on %s: %v (%s)", sshTarget, runErr, errDetail)
	}

	certPEM := strings.TrimSpace(stdoutBuf.String())
	if !strings.Contains(certPEM, "BEGIN CERTIFICATE") {
		return srv, fmt.Errorf("remote BYOS bootstrap completed on %s, but /var/lib/rawxforge/agent_cert.pem was empty or invalid", sshTarget)
	}

	// Step 5: Verify readiness & enroll over mTLS / SHA-256-pinned TLS RPC using Vault-sealed token
	rpcAddr := strings.TrimSpace(spec.RPCAddrOverride)
	if rpcAddr == "" {
		rpcAddr = net.JoinHostPort(sshHost, strconv.Itoa(rpcPort))
	}

	verifiedSrv, verr := s.VerifyOrUpdateServer(ctx, actor, orgID, srv.ServerID, rpcAddr, "", certPEM)
	if verr != nil {
		return srv, verr
	}

	if httpOverride := strings.TrimSpace(spec.HTTPAddrOverride); httpOverride != "" {
		verifiedSrv.HTTPAddr = httpOverride
		rawVerified, _ := json.Marshal(verifiedSrv)
		_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
			return txUpsertMap(tx, domain.TableServers, verifiedSrv.ServerID, map[string]string{
				"org_id":      orgID,
				"state":       string(verifiedSrv.State),
				"record_json": string(rawVerified),
			})
		})
	}

	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "server", verifiedSrv.ServerID, "server.ssh_provision", "allow",
		fmt.Sprintf("provisioned and verified %s (%s/%s) via SSH (%s)", verifiedSrv.Name, verifiedSrv.OSName, verifiedSrv.Arch, sshTarget))
	return verifiedSrv, nil
}

// ListServers returns all enrolled and pending servers scoped to orgID for an authorized member.
func (s *Service) ListServers(ctx context.Context, actor *domain.User, orgID string) ([]domain.Server, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleViewer, "server.list"); err != nil {
		return nil, err
	}
	return queryByOrg[domain.Server](ctx, s.Core.DB, domain.TableServers, orgID), nil
}
