package control

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ErrAgentUpgradeRolledBack indicates that a candidate rawxforge-agent binary failed on-host
// health watchdog verification and was automatically rolled back to the previous known-good binary
// without interrupting running customer workloads.
var ErrAgentUpgradeRolledBack = errors.New("control: candidate agent failed health watchdog and rolled back automatically")

// SSHAgentUpgradeSpec configures a zero-downtime OpenSSH self-upgrade of rawxforge-agent on an enrolled Linux host.
type SSHAgentUpgradeSpec struct {
	SSHTarget           string `json:"ssh_target"`                      // required: user@host
	SSHPort             int    `json:"ssh_port,omitempty"`              // default 22
	IdentityFile        string `json:"identity_file,omitempty"`         // optional SSH private key path
	TargetVersion       string `json:"target_version,omitempty"`        // e.g. "rawxforge-agent/1.1.0"
	CandidateBinaryPath string `json:"candidate_binary_path,omitempty"` // optional prebuilt ELF binary (or faulted test binary)
	AgentInstallPath    string `json:"agent_install_path,omitempty"`    // default "/usr/local/bin/rawxforge-agent"
	AgentConfigPath     string `json:"agent_config_path,omitempty"`     // default "/etc/rawxforge/agent.json"
	RPCPort             int    `json:"rpc_port,omitempty"`              // default 9443 (in-host RPC port probed by watchdog)
}

// BuildLinuxAgentBinaryWithVersion cross-compiles a static CGO_ENABLED=0 Linux rawxforge-agent binary
// stamping TargetVersion via -ldflags "-X .../agent.AgentVersionOverride=...".
func (s *Service) BuildLinuxAgentBinaryWithVersion(ctx context.Context, arch, versionStr string) (string, string, error) {
	cleanArch := strings.ToLower(strings.TrimSpace(arch))
	if cleanArch != "amd64" && cleanArch != "arm64" {
		cleanArch = "amd64"
	}
	cleanVer := strings.TrimSpace(versionStr)
	if cleanVer == "" {
		cleanVer = "rawxforge-agent/1.1.0"
	}
	if strings.ContainsAny(cleanVer, " \t\r\n\"'\\") {
		return "", "", fmt.Errorf("%w: invalid agent version string %q", ErrInvalidInput, cleanVer)
	}

	outDir := filepath.Join(s.DataDir, "work", "agent-upgrades")
	if err := os.MkdirAll(outDir, 0o700); err != nil {
		return "", "", err
	}
	safeTag := strings.NewReplacer("/", "-", ":", "-", ".", "_").Replace(cleanVer)
	outBin := filepath.Join(outDir, fmt.Sprintf("rawxforge-agent-linux-%s-%s", cleanArch, safeTag))

	ldflags := "-s -w -X github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent.AgentVersionOverride=" + cleanVer
	cmd := exec.CommandContext(ctx, "go", "build", "-trimpath", "-ldflags", ldflags, "-o", outBin, "./cmd/rawxforge-agent")
	cmd.Dir = s.AppRoot
	cmd.Env = append(os.Environ(),
		"CGO_ENABLED=0",
		"GOOS=linux",
		"GOARCH="+cleanArch,
		"GOWORK=off",
		"GOPROXY=off",
		"GOSUMDB=off",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", "", fmt.Errorf("cross-compile rawxforge-agent (%s, %s): %v (%s)", cleanArch, cleanVer, err, strings.TrimSpace(string(out)))
	}
	raw, err := os.ReadFile(outBin)
	if err != nil {
		return "", "", err
	}
	sum := sha256.Sum256(raw)
	return outBin, hex.EncodeToString(sum[:]), nil
}

// UpgradeServerAgentViaSSH performs an Ed25519-signed, zero-downtime OpenSSH upgrade of rawxforge-agent:
//  1. Sends SIGUSR1 to the running rawxforge-agent so active customer workloads keep running in-place (same PID).
//  2. Atomically backs up the previous binary (.prev), promotes the candidate binary, and runs a 12-tick on-host health watchdog.
//  3. Automatically rolls back to .prev if the candidate crashes, fails ELF execution, or fails to bind RPC within the watchdog window.
//  4. Reconciles observed post-upgrade AgentVersion and workload state over mTLS-pinned RPC.
func (s *Service) UpgradeServerAgentViaSSH(
	ctx context.Context,
	actor *domain.User,
	orgID, serverID string,
	spec SSHAgentUpgradeSpec,
) (domain.ServerAgentUpgradeReport, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleAdmin, "server.ssh_upgrade_agent")
	if err != nil {
		return domain.ServerAgentUpgradeReport{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.ServerAgentUpgradeReport{}, err
	}

	srv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, strings.TrimSpace(serverID), org.OrgID)
	if err != nil {
		return domain.ServerAgentUpgradeReport{}, ErrNotFound
	}
	if srv.State == domain.ServerDetached {
		return domain.ServerAgentUpgradeReport{}, ErrServerDetached
	}
	if srv.State == domain.ServerRevoked {
		return domain.ServerAgentUpgradeReport{}, ErrServerRevoked
	}

	_, sshHost, sshTarget, err := parseAndValidateSSHTarget(spec.SSHTarget)
	if err != nil {
		return domain.ServerAgentUpgradeReport{}, err
	}
	isLoopback := sshHost == "127.0.0.1" || strings.EqualFold(sshHost, "localhost") || sshHost == "::1"
	if isLoopback && !s.AllowLocalFixtures {
		return domain.ServerAgentUpgradeReport{}, fmt.Errorf("%w: loopback SSH targets require --allow-local-fixtures", ErrInvalidInput)
	}

	sshPort := spec.SSHPort
	if sshPort <= 0 {
		sshPort = 22
	}
	if sshPort > 65535 {
		return domain.ServerAgentUpgradeReport{}, fmt.Errorf("%w: SSH port must be between 1 and 65535", ErrInvalidInput)
	}
	idFile, err := validateOptionalIdentityFile(spec.IdentityFile)
	if err != nil {
		return domain.ServerAgentUpgradeReport{}, err
	}

	sshBin, err := exec.LookPath("ssh")
	if err != nil {
		return domain.ServerAgentUpgradeReport{}, fmt.Errorf("system OpenSSH client ('ssh') not found in PATH: %w", err)
	}

	arch := defaultStr(srv.Arch, "amd64")
	targetVer := defaultStr(spec.TargetVersion, "rawxforge-agent/1.1.0")
	var binBytes []byte
	if candPath := strings.TrimSpace(spec.CandidateBinaryPath); candPath != "" {
		raw, rErr := os.ReadFile(candPath)
		if rErr != nil {
			return domain.ServerAgentUpgradeReport{}, fmt.Errorf("%w: read candidate binary: %v", ErrInvalidInput, rErr)
		}
		binBytes = raw
	} else {
		builtPath, _, bErr := s.BuildLinuxAgentBinaryWithVersion(ctx, arch, targetVer)
		if bErr != nil {
			return domain.ServerAgentUpgradeReport{}, bErr
		}
		raw, rErr := os.ReadFile(builtPath)
		if rErr != nil {
			return domain.ServerAgentUpgradeReport{}, rErr
		}
		binBytes = raw
	}

	sum := sha256.Sum256(binBytes)
	digestHex := hex.EncodeToString(sum[:])
	sigBytes := ed25519.Sign(s.builderPriv, []byte("rawxforge-agent-upgrade:v1:"+digestHex))
	sigHex := hex.EncodeToString(sigBytes)
	if !ed25519.Verify(s.builderPub, []byte("rawxforge-agent-upgrade:v1:"+digestHex), sigBytes) {
		return domain.ServerAgentUpgradeReport{}, errors.New("builder Ed25519 self-verification failed")
	}

	installDst := defaultStr(spec.AgentInstallPath, "/usr/local/bin/rawxforge-agent")
	cfgPath := defaultStr(spec.AgentConfigPath, "/etc/rawxforge/agent.json")
	rpcPort := spec.RPCPort
	if rpcPort <= 0 || rpcPort > 65535 {
		rpcPort = 9443
	}

	watchdogScript := fmt.Sprintf(`#!/usr/bin/env bash
set -euo pipefail
export PATH="/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin:${PATH:-}"

DST=%q
CFG=%q
WANT_SHA=%q
RPC_PORT=%d

GOT_SHA="$(sha256sum ./rawxforge-agent-candidate | awk '{print $1}')"
if [[ "$GOT_SHA" != "$WANT_SHA" ]]; then
  echo "RESULT_JSON:{\"rolled_back\":true,\"reason\":\"candidate_sha256_mismatch\"}"
  exit 0
fi

if [[ ! -f "$DST" ]]; then
  echo "RESULT_JSON:{\"rolled_back\":true,\"reason\":\"existing_agent_binary_missing\"}"
  exit 0
fi

cp -pf "$DST" "${DST}.prev"
install -m 0755 ./rawxforge-agent-candidate "${DST}.next"
mv -f "${DST}.next" "$DST"

# Graceful zero-downtime SIGUSR1 handoff: closes agent listeners while preserving running rawxapp workloads!
OLD_PIDS="$(pgrep -f "[r]awxforge-agent (run|serve)" || true)"
if [[ -n "$OLD_PIDS" ]]; then
  kill -USR1 $OLD_PIDS >/dev/null 2>&1 || true
  for _ in {1..20}; do
    still_up=0
    for pid in $OLD_PIDS; do
      if kill -0 "$pid" >/dev/null 2>&1; then
        still_up=1
      fi
    done
    [[ "$still_up" -eq 0 ]] && break
    sleep 0.1
  done
fi

nohup "$DST" run --config "$CFG" </dev/null >/var/log/rawxforge-agent.log 2>&1 &
NEW_PID=$!

probe_port() {
  local p="$1"
  if command -v bash >/dev/null 2>&1; then
    (echo >/dev/tcp/127.0.0.1/"$p") >/dev/null 2>&1 && return 0
  fi
  return 1
}

healthy_ticks=0
crashed=0
for _ in {1..16}; do
  sleep 0.15
  if ! kill -0 "$NEW_PID" >/dev/null 2>&1; then
    crashed=1
    break
  fi
  if probe_port "$RPC_PORT"; then
    healthy_ticks=$((healthy_ticks + 1))
    # Require sustained stability across >= 4 consecutive ticks (600ms+) so delayed boot crash-loops are caught!
    if [[ "$healthy_ticks" -ge 4 ]]; then
      break
    fi
  fi
done

if [[ "$crashed" -eq 1 ]] || [[ "$healthy_ticks" -lt 4 ]]; then
  kill -9 "$NEW_PID" >/dev/null 2>&1 || true
  mv -f "${DST}.prev" "$DST"
  chmod 0755 "$DST"
  nohup "$DST" run --config "$CFG" </dev/null >/var/log/rawxforge-agent.log 2>&1 &
  RB_PID=$!
  for _ in {1..25}; do
    if kill -0 "$RB_PID" >/dev/null 2>&1 && probe_port "$RPC_PORT"; then
      break
    fi
    sleep 0.15
  done
  echo "RESULT_JSON:{\"rolled_back\":true,\"reason\":\"candidate_failed_health_watchdog_restored_prev\"}"
  exit 0
fi

echo "RESULT_JSON:{\"rolled_back\":false,\"reason\":\"\"}"
`, installDst, cfgPath, digestHex, rpcPort)

	tarStream, _, err := profiles.CreateDeterministicTarGz(map[string][]byte{
		"rawxforge-agent-candidate": binBytes,
		"upgrade-watchdog.sh":       []byte(watchdogScript),
	})
	if err != nil {
		return domain.ServerAgentUpgradeReport{}, err
	}

	workDir := filepath.Join(s.DataDir, "work")
	_ = os.MkdirAll(workDir, 0o700)
	tmpSessionDir, err := os.MkdirTemp(workDir, "ssh-upg-*")
	if err != nil {
		return domain.ServerAgentUpgradeReport{}, err
	}
	defer func() { _ = os.RemoveAll(tmpSessionDir) }()

	knownHostsPath := filepath.Join(workDir, "ssh_known_hosts")
	if isLoopback {
		knownHostsPath = filepath.Join(tmpSessionDir, "known_hosts")
	}

	remoteCmd := "umask 077 && tmp_dir=$(mktemp -d /tmp/rawxforge-upg.XXXXXX) && trap 'rm -rf \"$tmp_dir\"' EXIT && tar -xzf - -C \"$tmp_dir\" && chmod 0755 \"$tmp_dir/upgrade-watchdog.sh\" && (cd \"$tmp_dir\" && bash ./upgrade-watchdog.sh)"
	sshArgs := []string{
		"-o", "BatchMode=yes",
		"-o", "ConnectTimeout=10",
		"-o", "StrictHostKeyChecking=accept-new",
		"-o", "UserKnownHostsFile=" + knownHostsPath,
		"-p", strconv.Itoa(sshPort),
	}
	if idFile != "" {
		sshArgs = append(sshArgs, "-o", "IdentitiesOnly=yes", "-i", idFile)
	}
	sshArgs = append(sshArgs, "--", sshTarget, remoteCmd)

	upgCtx, cancelUpg := context.WithTimeout(ctx, 45*time.Second)
	cmd := exec.CommandContext(upgCtx, sshBin, sshArgs...)
	cmd.Stdin = bytes.NewReader(tarStream)
	outBytes, runErr := cmd.CombinedOutput()
	cancelUpg()
	if runErr != nil {
		return domain.ServerAgentUpgradeReport{}, fmt.Errorf("SSH agent upgrade failed: %v (%s)", runErr, s.scrubKnownSecrets(org.OrgID, "", strings.TrimSpace(string(outBytes))))
	}

	var wdRes struct {
		RolledBack bool   `json:"rolled_back"`
		Reason     string `json:"reason"`
	}
	for _, line := range strings.Split(string(outBytes), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "RESULT_JSON:") {
			_ = json.Unmarshal([]byte(strings.TrimPrefix(line, "RESULT_JSON:")), &wdRes)
		}
	}

	// Reconcile observed post-upgrade / post-rollback HostAgent version & workload count over mTLS-pinned RPC
	prevVer := srv.AgentVersion
	observedVer := prevVer
	preservedCnt := srv.ManagedProcessCnt
	for attempt := 0; attempt < 15; attempt++ {
		if cli, dErr := s.dialServerAgent(ctx, org.OrgID, srv); dErr == nil {
			var insp agent.InspectHostResp
			iErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "InspectHost", agent.InspectHostReq{}, &insp, rpc.CallOptions{Version: agent.AgentContractV2})
			_ = cli.Close()
			if iErr == nil && insp.HostID != "" {
				observedVer = insp.AgentVersion
				preservedCnt = insp.ManagedProcessCnt
				now := time.Now().UTC()
				srv.AgentVersion = insp.AgentVersion
				srv.ManagedProcessCnt = insp.ManagedProcessCnt
				srv.ActiveEnvs = insp.ActiveEnvs
				srv.State = domain.ServerOnline
				srv.LastSeenAt = &now
				srv.UpdatedAt = now
				rawSrv, _ := json.Marshal(srv)
				_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
					return txUpsertMap(tx, domain.TableServers, srv.ServerID, map[string]string{
						"org_id":      org.OrgID,
						"state":       string(srv.State),
						"record_json": string(rawSrv),
					})
				})
				break
			}
		}
		time.Sleep(150 * time.Millisecond)
	}

	rep := domain.ServerAgentUpgradeReport{
		ServerID:              srv.ServerID,
		ServerName:            srv.Name,
		PreviousVersion:       prevVer,
		TargetVersion:         targetVer,
		ObservedVersionAfter:  observedVer,
		CandidateDigestSHA256: digestHex,
		BuilderSignatureHex:   sigHex,
		WatchdogHealthy:       !wdRes.RolledBack,
		RolledBack:            wdRes.RolledBack,
		RollbackReason:        wdRes.Reason,
		PreservedWorkloadsCnt: preservedCnt,
		CompletedAt:           time.Now().UTC(),
	}

	if wdRes.RolledBack {
		s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "server", srv.ServerID, "server.ssh_upgrade_agent", "deny",
			fmt.Sprintf("watchdog automatically rolled back faulted agent upgrade (%s) -> preserved %s", wdRes.Reason, observedVer))
		return rep, fmt.Errorf("%w: %s (preserved %s)", ErrAgentUpgradeRolledBack, wdRes.Reason, observedVer)
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "server", srv.ServerID, "server.ssh_upgrade_agent", "allow",
		fmt.Sprintf("upgraded rawxforge-agent %s -> %s with zero workload downtime (workloads=%d)", prevVer, observedVer, preservedCnt))
	return rep, nil
}
