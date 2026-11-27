package providers

import (
	"fmt"
	"strings"
)

// BYOSKitOptions specifies parameters for generating a turnkey BYOS / Hostinger VPS bootstrap script.
type BYOSKitOptions struct {
	ServerID        string
	ServerName      string
	TargetArch      string // "amd64" or "arm64"
	RPCPort         int    // default 9443
	HTTPPort        int    // default 80 (or 8080 when sharing host edge)
	HTTPSPort       int    // default 443 (or 8443 when sharing host edge)
	TCPPort         int    // default 9100
	UDPPort         int    // default 9101
	EnableUFW       bool
	TokenSHA256     string
	BuilderPubHex   string
	AgentDownloadFn string // optional hint filename (e.g. "rawxforge-agent-linux-amd64")
}

// GenerateBYOSInstallScript generates an idempotent Ubuntu 22.04/24.04 & Debian 12 setup script
// that configures a dedicated non-root rawxforge system user, 0700 /var/lib/rawxforge directory,
// 0600 /etc/rawxforge/agent.json (storing ONLY the SHA-256 token hash and Ed25519 builder public key,
// never any raw bearer token), optional UFW rules, and systemd supervision.
func GenerateBYOSInstallScript(opts BYOSKitOptions) string {
	serverID := strings.TrimSpace(opts.ServerID)
	if serverID == "" {
		serverID = "srv_byos_01"
	}
	arch := strings.ToLower(strings.TrimSpace(opts.TargetArch))
	if arch != "arm64" {
		arch = "amd64"
	}
	expectedUname := "x86_64"
	if arch == "arm64" {
		expectedUname = "aarch64"
	}
	rpcPort := opts.RPCPort
	if rpcPort <= 0 || rpcPort > 65535 {
		rpcPort = 9443
	}
	httpPort := opts.HTTPPort
	if httpPort <= 0 || httpPort > 65535 {
		httpPort = 80
	}
	httpsPort := opts.HTTPSPort
	if httpsPort <= 0 || httpsPort > 65535 {
		httpsPort = 443
	}
	tcpPort := opts.TCPPort
	if tcpPort <= 0 || tcpPort > 65535 {
		tcpPort = 9100
	}
	udpPort := opts.UDPPort
	if udpPort <= 0 || udpPort > 65535 {
		udpPort = 9101
	}
	binHint := strings.TrimSpace(opts.AgentDownloadFn)
	if binHint == "" {
		binHint = "rawxforge-agent-linux-" + arch
	}

	ufwBlock := "# UFW firewall rule changes skipped (EnableUFW=false)"
	if opts.EnableUFW {
		ufwBlock = fmt.Sprintf(`if command -v ufw >/dev/null 2>&1; then
  ufw allow 22/tcp >/dev/null 2>&1 || true
  ufw allow %d/tcp >/dev/null 2>&1 || true
  ufw allow %d/tcp >/dev/null 2>&1 || true
  ufw allow %d/tcp >/dev/null 2>&1 || true
fi`, httpPort, httpsPort, rpcPort)
	}

	return fmt.Sprintf(`#!/usr/bin/env bash
# ==============================================================================
# RawXForge Turnkey BYOS / Hostinger VPS Bootstrap Script
# Server: %s (%s) · Target: linux/%s (%s)
# Security: Stores ONLY SHA-256 token digest & Ed25519 builder pubkey (no raw secrets).
# ==============================================================================
set -euo pipefail
export PATH="/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin:${PATH:-}"

if [[ "$(uname -s)" != "Linux" ]]; then
  echo "ERROR: This bootstrap script only runs on target Linux servers (Ubuntu/Debian)." >&2
  exit 1
fi

HOST_ARCH="$(uname -m)"
if [[ "$HOST_ARCH" != %q ]]; then
  echo "ERROR: Expected CPU architecture %s (linux/%s), but host reported $HOST_ARCH." >&2
  exit 1
fi

AGENT_DST="${RAWXFORGE_AGENT_DST:-/usr/local/bin/rawxforge-agent}"
AGENT_SRC="${RAWXFORGE_AGENT_BIN:-./%s}"
if [[ ! -f "$AGENT_SRC" ]] && [[ -f "./rawxforge-agent" ]]; then
  AGENT_SRC="./rawxforge-agent"
fi
if [[ ! -f "$AGENT_DST" ]] && [[ ! -f "$AGENT_SRC" ]]; then
  echo "ERROR: Upload %s next to this script (or to $AGENT_DST) before running." >&2
  exit 1
fi

if [[ -f "$AGENT_SRC" ]]; then
  install -D -m 0755 "$AGENT_SRC" "$AGENT_DST"
fi

id -u rawxforge >/dev/null 2>&1 || useradd --system --create-home --home-dir /var/lib/rawxforge --shell /usr/sbin/nologin rawxforge
install -d -m 0700 -o rawxforge -g rawxforge /var/lib/rawxforge /etc/rawxforge

cat >/etc/rawxforge/agent.json <<'EOF'
{
  "host_id": %q,
  "host_dir": "/var/lib/rawxforge",
  "rpc_listen": "0.0.0.0:%d",
  "http_listen": "0.0.0.0:%d",
  "https_listen": "0.0.0.0:%d",
  "tcp_listen": "0.0.0.0:%d",
  "udp_listen": "0.0.0.0:%d",
  "trusted_builder_ed25519_pub": %q,
  "initial_token_sha256": [%q]
}
EOF
chmod 0600 /etc/rawxforge/agent.json
chown rawxforge:rawxforge /etc/rawxforge/agent.json

%s

if command -v systemctl >/dev/null 2>&1 && [[ -d /run/systemd/system ]]; then
  cat >/etc/systemd/system/rawxforge-agent.service <<'EOF'
[Unit]
Description=RawXForge Customer-Host Agent (%s)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=rawxforge
Group=rawxforge
WorkingDirectory=/var/lib/rawxforge
ExecStart=/usr/local/bin/rawxforge-agent run --config /etc/rawxforge/agent.json
Restart=always
RestartSec=3
NoNewPrivileges=true
AmbientCapabilities=CAP_NET_BIND_SERVICE

[Install]
WantedBy=multi-user.target
EOF
  systemctl daemon-reload
  systemctl enable --now rawxforge-agent.service
else
  # Non-systemd container / minimal host fallback
  pkill -f "rawxforge-agent run --config /etc/rawxforge/agent.json" >/dev/null 2>&1 || true
  nohup "$AGENT_DST" run --config /etc/rawxforge/agent.json </dev/null >/var/log/rawxforge-agent.log 2>&1 &
fi

# Wait up to 5s for TLS certificate generation
for _ in {1..20}; do
  [[ -s /var/lib/rawxforge/agent_cert.pem ]] && break
  sleep 0.25
done

PUB_IP="$(hostname -I 2>/dev/null | awk '{print $1}' || echo '<VPS_IP>')"
echo ""
echo "=============================================================================="
echo "RawXForge Agent Ready on ${PUB_IP}:%d (host_id=%s)"
echo "1. Open RawXForge -> Servers -> click 'Verify Readiness' next to %s"
echo "2. Enter Agent TLS RPC Address: ${PUB_IP}:%d"
echo "3. Leave Scoped Bearer Token blank (already sealed in RawXForge Vault!)"
echo "4. Paste the Agent TLS Certificate PEM below:"
echo "------------------------------------------------------------------------------"
cat /var/lib/rawxforge/agent_cert.pem
echo "=============================================================================="
`,
		defaultIfBlank(opts.ServerName, serverID), serverID, arch, expectedUname,
		expectedUname, expectedUname, arch,
		binHint, binHint,
		serverID, rpcPort, httpPort, httpsPort, tcpPort, udpPort,
		strings.TrimSpace(opts.BuilderPubHex), strings.TrimSpace(opts.TokenSHA256),
		ufwBlock,
		serverID,
		rpcPort, serverID, defaultIfBlank(opts.ServerName, serverID), rpcPort,
	)
}

func defaultIfBlank(s, fb string) string {
	if strings.TrimSpace(s) == "" {
		return fb
	}
	return strings.TrimSpace(s)
}
