// Package providers implements the bring-your-own-server (BYOS) enrollment workflow,
// target Linux OS/architecture matrix, and the zero-dependency DigitalOcean REST API v2 client.
package providers

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
)

var (
	ErrUnsupportedHostTarget = errors.New("providers: unsupported target server OS or CPU architecture")
	ErrProviderAuthFailed    = errors.New("providers: cloud provider authentication failed")
	ErrProviderAPIError      = errors.New("providers: cloud provider API error")
	ErrLiveCloudBlocked      = errors.New("providers: live cloud mutation blocked in unpublished mode; supply local API fixture or explicit authorization")
)

// HostTargetSpec defines an explicitly supported target OS and CPU architecture pair.
type HostTargetSpec struct {
	OSName      string   `json:"os_name"`
	OSVersion   string   `json:"os_version"`
	ImageSlug   string   `json:"image_slug"`
	SupportedAr []string `json:"supported_arches"`
	Tier        string   `json:"tier"` // "production_linux" or "local_dev_fixture"
	Notes       string   `json:"notes"`
}

// SupportedHostTargets returns the explicit target-server OS/architecture support matrix.
func SupportedHostTargets() []HostTargetSpec {
	return []HostTargetSpec{
		{
			OSName:      "ubuntu",
			OSVersion:   "24.04",
			ImageSlug:   "ubuntu-24-04-x64",
			SupportedAr: []string{"amd64", "arm64"},
			Tier:        "production_linux",
			Notes:       "Primary supported customer VPS target (systemd, unified cgroup v2, nftables/UFW)",
		},
		{
			OSName:      "ubuntu",
			OSVersion:   "22.04",
			ImageSlug:   "ubuntu-22-04-x64",
			SupportedAr: []string{"amd64", "arm64"},
			Tier:        "production_linux",
			Notes:       "Supported LTS customer VPS target",
		},
		{
			OSName:      "debian",
			OSVersion:   "12",
			ImageSlug:   "debian-12-x64",
			SupportedAr: []string{"amd64", "arm64"},
			Tier:        "production_linux",
			Notes:       "Supported Debian Bookworm customer VPS target",
		},
		{
			OSName:      "darwin",
			OSVersion:   "14+",
			ImageSlug:   "local-macos-fixture",
			SupportedAr: []string{"amd64", "arm64"},
			Tier:        "local_dev_fixture",
			Notes:       "Disposable local HostAgent directory fixture only; never mutates host macOS firewall, users, or launchd",
		},
	}
}

// ValidateHostTarget verifies that osName and arch are in the supported matrix.
func ValidateHostTarget(osName, arch string) error {
	cleanOS := strings.ToLower(strings.TrimSpace(osName))
	cleanArch := strings.ToLower(strings.TrimSpace(arch))
	if cleanOS == "linux" && (cleanArch == "amd64" || cleanArch == "arm64") {
		return nil
	}
	for _, t := range SupportedHostTargets() {
		if t.OSName == cleanOS && slices.Contains(t.SupportedAr, cleanArch) {
			return nil
		}
	}
	return fmt.Errorf("%w: os=%q arch=%q", ErrUnsupportedHostTarget, osName, arch)
}

// IssuedHostCredential contains a newly minted host-scoped agent token and its SHA-256 hash.
type IssuedHostCredential struct {
	TokenID     string `json:"token_id"`
	RawToken    string `json:"raw_token"`
	TokenSHA256 string `json:"token_sha256"`
}

// MintScopedAgentCredential generates a high-entropy host-scoped bearer credential.
func MintScopedAgentCredential(serverID string) (IssuedHostCredential, error) {
	var raw [24]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return IssuedHostCredential{}, err
	}
	tokID := "atk_" + hex.EncodeToString(raw[:6])
	tok := "rfa_" + sanitizeSlug(serverID) + "_" + hex.EncodeToString(raw[:])
	sum := sha256.Sum256([]byte(tok))
	return IssuedHostCredential{
		TokenID:     tokID,
		RawToken:    tok,
		TokenSHA256: hex.EncodeToString(sum[:]),
	}, nil
}

// GenerateLinuxBootstrapCloudInit produces an idempotent cloud-init / shell bootstrap script
// for customer-controlled Ubuntu/Debian hosts (never executed on the developer's Mac).
func GenerateLinuxBootstrapCloudInit(serverID, tokenSHA256, builderPubHex string) string {
	return fmt.Sprintf(`#!/usr/bin/env bash
# RawXForge Customer-Host Bootstrap (Target: Ubuntu 22.04/24.04 LTS or Debian 12, linux/amd64 or linux/arm64)
# Idempotent setup: dedicated non-root runtime user, 0700 host state directory, UFW firewall baseline, systemd unit.
set -euo pipefail

if [[ "$(uname -s)" != "Linux" ]]; then
  echo "ERROR: RawXForge OS provisioning script only runs on target Linux hosts." >&2
  exit 1
fi

id -u rawxforge >/dev/null 2>&1 || useradd --system --create-home --home-dir /var/lib/rawxforge --shell /usr/sbin/nologin rawxforge
install -d -m 0700 -o rawxforge -g rawxforge /var/lib/rawxforge /etc/rawxforge

cat >/etc/rawxforge/agent.json <<'EOF'
{
  "host_id": %q,
  "host_dir": "/var/lib/rawxforge",
  "rpc_listen": "0.0.0.0:9443",
  "http_listen": "0.0.0.0:80",
  "https_listen": "0.0.0.0:443",
  "trusted_builder_ed25519_pub": %q,
  "initial_token_sha256": [%q]
}
EOF
chmod 0600 /etc/rawxforge/agent.json
chown rawxforge:rawxforge /etc/rawxforge/agent.json

if command -v ufw >/dev/null 2>&1; then
  ufw allow 22/tcp
  ufw allow 80/tcp
  ufw allow 443/tcp
  ufw allow 9443/tcp
fi

cat >/etc/systemd/system/rawxforge-agent.service <<'EOF'
[Unit]
Description=RawXForge Customer-Host Agent
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=rawxforge
Group=rawxforge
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
`, serverID, builderPubHex, tokenSHA256)
}

// ============================================================================
// DigitalOcean REST API v2 Client (100% Go stdlib net/http)
// ============================================================================

const DefaultDigitalOceanBaseURL = "https://api.digitalocean.com"

type DigitalOceanOptions struct {
	BaseURL         string
	APIToken        string
	AllowLiveRemote bool // False by default to enforce unpublished non-mutating safety boundary
	HTTPClient      *http.Client
}

type DigitalOceanClient struct {
	baseURL         string
	token           string
	allowLiveRemote bool
	httpClient      *http.Client
}

type DOAccount struct {
	Email         string `json:"email"`
	UUID          string `json:"uuid"`
	Status        string `json:"status"`
	DropletLimit  int    `json:"droplet_limit"`
	EmailVerified bool   `json:"email_verified"`
}

type DORegion struct {
	Name      string   `json:"name"`
	Slug      string   `json:"slug"`
	Available bool     `json:"available"`
	Sizes     []string `json:"sizes"`
}

type DOSize struct {
	Slug         string  `json:"slug"`
	MemoryMB     int     `json:"memory"`
	VCPUs        int     `json:"vcpus"`
	DiskGB       int     `json:"disk"`
	PriceMonthly float64 `json:"price_monthly"`
	Available    bool    `json:"available"`
}

type DODropletCreateReq struct {
	Name       string   `json:"name"`
	Region     string   `json:"region"`
	Size       string   `json:"size"`
	Image      string   `json:"image"`
	SSHKeys    []string `json:"ssh_keys,omitempty"`
	Backups    bool     `json:"backups"`
	IPv6       bool     `json:"ipv6"`
	Monitoring bool     `json:"monitoring"`
	Tags       []string `json:"tags,omitempty"`
	UserData   string   `json:"user_data,omitempty"`
}

type DODroplet struct {
	ID         int    `json:"id"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	Memory     int    `json:"memory"`
	VCPUs      int    `json:"vcpus"`
	Disk       int    `json:"disk"`
	PublicIPv4 string `json:"public_ipv4"`
	RegionSlug string `json:"region_slug"`
}

func NewDigitalOceanClient(opts DigitalOceanOptions) (*DigitalOceanClient, error) {
	base := strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/")
	if base == "" {
		base = DefaultDigitalOceanBaseURL
	}
	if strings.TrimSpace(opts.APIToken) == "" {
		return nil, fmt.Errorf("%w: empty DigitalOcean API token", ErrProviderAuthFailed)
	}
	isLoopbackFixture := strings.HasPrefix(base, "http://127.0.0.1:") ||
		strings.HasPrefix(base, "https://127.0.0.1:") ||
		strings.HasPrefix(base, "http://localhost:") ||
		strings.HasPrefix(base, "https://localhost:")
	if !isLoopbackFixture && !opts.AllowLiveRemote {
		return nil, ErrLiveCloudBlocked
	}
	cli := opts.HTTPClient
	if cli == nil {
		cli = &http.Client{Timeout: 15 * time.Second}
	}
	return &DigitalOceanClient{
		baseURL:         base,
		token:           strings.TrimSpace(opts.APIToken),
		allowLiveRemote: opts.AllowLiveRemote,
		httpClient:      cli,
	}, nil
}

func (c *DigitalOceanClient) VerifyAccount(ctx context.Context) (DOAccount, error) {
	var wrapper struct {
		Account DOAccount `json:"account"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/v2/account", nil, &wrapper); err != nil {
		return DOAccount{}, err
	}
	return wrapper.Account, nil
}

func (c *DigitalOceanClient) ListRegions(ctx context.Context) ([]DORegion, error) {
	var wrapper struct {
		Regions []DORegion `json:"regions"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/v2/regions", nil, &wrapper); err != nil {
		return nil, err
	}
	return wrapper.Regions, nil
}

func (c *DigitalOceanClient) ListSizes(ctx context.Context) ([]DOSize, error) {
	var wrapper struct {
		Sizes []DOSize `json:"sizes"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/v2/sizes", nil, &wrapper); err != nil {
		return nil, err
	}
	return wrapper.Sizes, nil
}

func (c *DigitalOceanClient) CreateDroplet(ctx context.Context, spec DODropletCreateReq) (DODroplet, error) {
	var raw struct {
		Droplet struct {
			ID     int    `json:"id"`
			Name   string `json:"name"`
			Status string `json:"status"`
			Memory int    `json:"memory"`
			VCPUs  int    `json:"vcpus"`
			Disk   int    `json:"disk"`
			Region struct {
				Slug string `json:"slug"`
			} `json:"region"`
			Networks struct {
				V4 []struct {
					IPAddress string `json:"ip_address"`
					Type      string `json:"type"`
				} `json:"v4"`
			} `json:"networks"`
		} `json:"droplet"`
	}
	if err := c.doJSON(ctx, http.MethodPost, "/v2/droplets", spec, &raw); err != nil {
		return DODroplet{}, err
	}
	var pubIP string
	for _, n := range raw.Droplet.Networks.V4 {
		if n.Type == "public" {
			pubIP = n.IPAddress
			break
		}
	}
	return DODroplet{
		ID:         raw.Droplet.ID,
		Name:       raw.Droplet.Name,
		Status:     raw.Droplet.Status,
		Memory:     raw.Droplet.Memory,
		VCPUs:      raw.Droplet.VCPUs,
		Disk:       raw.Droplet.Disk,
		PublicIPv4: pubIP,
		RegionSlug: raw.Droplet.Region.Slug,
	}, nil
}

func (c *DigitalOceanClient) DeleteDroplet(ctx context.Context, dropletID int) error {
	return c.doJSON(ctx, http.MethodDelete, fmt.Sprintf("/v2/droplets/%d", dropletID), nil, nil)
}

func (c *DigitalOceanClient) doJSON(ctx context.Context, method, path string, in any, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrProviderAPIError, err)
	}
	defer func() { _ = resp.Body.Close() }()

	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return fmt.Errorf("%w: HTTP %d", ErrProviderAuthFailed, resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("%w: HTTP %d: %s", ErrProviderAPIError, resp.StatusCode, strings.TrimSpace(string(respBytes)))
	}
	if out != nil && len(respBytes) > 0 {
		if err := json.Unmarshal(respBytes, out); err != nil {
			return fmt.Errorf("%w: decode JSON: %v", ErrProviderAPIError, err)
		}
	}
	return nil
}

func sanitizeSlug(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "host"
	}
	out := b.String()
	if len(out) > 12 {
		out = out[:12]
	}
	return out
}
