package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/providers"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func TestParseAgentOptionsFromCloudInitConfigJSONAndStart(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	cred, err := providers.MintScopedAgentCredential("srv_cloudinit_1")
	if err != nil {
		t.Fatalf("MintScopedAgentCredential: %v", err)
	}

	script := providers.GenerateLinuxBootstrapCloudInit("srv_cloudinit_1", cred.TokenSHA256, hex.EncodeToString(pub))
	startMarker := "cat >/etc/rawxforge/agent.json <<'EOF'\n"
	idx := strings.Index(script, startMarker)
	if idx < 0 {
		t.Fatalf("missing agent.json heredoc in cloud-init script")
	}
	rest := script[idx+len(startMarker):]
	endIdx := strings.Index(rest, "\nEOF")
	if endIdx < 0 {
		t.Fatalf("missing EOF terminator in cloud-init script")
	}
	jsonContent := rest[:endIdx]

	tmpDir := t.TempDir()
	cfgFile := filepath.Join(tmpDir, "agent.json")
	if err := os.WriteFile(cfgFile, []byte(jsonContent), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	hostDir := filepath.Join(tmpDir, "host-state")
	opts, err := parseAgentOptions([]string{
		"--config", cfgFile,
		"--host-dir", hostDir,
		"--rpc-addr", "127.0.0.1:0",
		"--http-addr", "127.0.0.1:0",
		"--https-addr", "127.0.0.1:0",
	})
	if err != nil {
		t.Fatalf("parseAgentOptions(--config): %v", err)
	}
	if opts.HostID != "srv_cloudinit_1" {
		t.Fatalf("expected HostID=srv_cloudinit_1 from config JSON, got %q", opts.HostID)
	}
	if len(opts.InitialTokenSHA256) != 1 || opts.InitialTokenSHA256[0] != cred.TokenSHA256 {
		t.Fatalf("unexpected InitialTokenSHA256: %v", opts.InitialTokenSHA256)
	}
	if hex.EncodeToString(opts.TrustedBuilderPubKey) != hex.EncodeToString(pub) {
		t.Fatalf("unexpected TrustedBuilderPubKey")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ha, err := agent.Start(ctx, opts)
	if err != nil {
		t.Fatalf("agent.Start: %v", err)
	}
	defer func() { _ = ha.Shutdown(context.Background()) }()

	cli, err := agent.DialAgentRPC(ha.RPCAddr, cred.RawToken, ha.HostID, ha.ServerCertPEM, ha.TLSFingerprintSHA)
	if err != nil {
		t.Fatalf("DialAgentRPC: %v", err)
	}
	defer func() { _ = cli.Close() }()

	if _, err := cli.Invoke(ctx, agent.AgentServiceName, "InspectHost", agent.InspectHostReq{HostID: ha.HostID}, rpc.CallOptions{Version: agent.AgentContractV2}); err != nil {
		t.Fatalf("InspectHost over --config initialized agent failed: %v", err)
	}
}
