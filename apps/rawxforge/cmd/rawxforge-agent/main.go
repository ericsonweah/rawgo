// Command rawxforge-agent runs the autonomous Customer-Host Agent on customer-controlled
// servers (or isolated local host fixtures during development and qualification).
package main

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/providers"
)

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "run", "serve":
		runAgent(os.Args[2:])
	case "mint-token":
		runMintToken(os.Args[2:])
	case "version", "--version", "-v":
		fmt.Println(agent.EffectiveAgentVersion())
	case "-h", "--help", "help":
		printUsage()
	default:
		printUsage()
		os.Exit(2)
	}
}

func printUsage() {
	fmt.Fprintln(os.Stderr, `RawXForge Customer-Host Agent CLI
Usage:
  rawxforge-agent serve --data-dir ./var/agent [--host-id srv_local1] [--rpc-addr 127.0.0.1:0] [--token-sha256 HEX] [--builder-pub-hex HEX]
  rawxforge-agent run [--config /etc/rawxforge/agent.json] [--host-dir ./var/host-agent] [--host-id srv_local1] [--rpc-addr 127.0.0.1:0] [--token-sha256 HEX] [--builder-pub-hex HEX]
  rawxforge-agent mint-token [--host-id srv_local1]`)
}

type agentConfigFile struct {
	HostID                string   `json:"host_id"`
	HostDir               string   `json:"host_dir"`
	RPCListen             string   `json:"rpc_listen"`
	HTTPListen            string   `json:"http_listen"`
	HTTPSListen           string   `json:"https_listen"`
	TCPListen             string   `json:"tcp_listen"`
	UDPListen             string   `json:"udp_listen"`
	TrustedBuilderEd25519 string   `json:"trusted_builder_ed25519_pub"`
	InitialTokenSHA256    []string `json:"initial_token_sha256"`
	DomainNames           []string `json:"domain_names"`
}

func parseAgentOptions(args []string) (agent.Options, error) {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	cfgPath := fs.String("config", "", "Optional JSON configuration file (e.g. /etc/rawxforge/agent.json)")
	hostID := fs.String("host-id", "srv_local1", "Unique host identifier")
	hostDir := fs.String("host-dir", "./var/host-agent", "Isolated 0700 host state directory")
	dataDir := fs.String("data-dir", "", "Alias for --host-dir")
	rpcAddr := fs.String("rpc-addr", "127.0.0.1:0", "TLS RPC control listen address")
	httpAddr := fs.String("http-addr", "127.0.0.1:0", "HTTP customer edge listen address")
	httpsAddr := fs.String("https-addr", "127.0.0.1:0", "HTTPS SNI customer edge listen address")
	tcpAddr := fs.String("tcp-addr", "127.0.0.1:0", "TCP edge forwarder listen address")
	udpAddr := fs.String("udp-addr", "127.0.0.1:0", "UDP edge forwarder listen address")
	tokenHash := fs.String("token-sha256", "", "Comma-separated SHA-256 hex hashes of authorized bearer tokens")
	builderPubHex := fs.String("builder-pub-hex", "", "Hex-encoded Ed25519 public key of trusted RawXForge artifact builder")
	if err := fs.Parse(args); err != nil {
		return agent.Options{}, err
	}

	explicitFlags := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) {
		explicitFlags[f.Name] = true
	})

	var fileCfg agentConfigFile
	if cleanCfg := strings.TrimSpace(*cfgPath); cleanCfg != "" {
		raw, err := os.ReadFile(cleanCfg)
		if err != nil {
			return agent.Options{}, fmt.Errorf("read --config %q: %w", cleanCfg, err)
		}
		if err := json.Unmarshal(raw, &fileCfg); err != nil {
			return agent.Options{}, fmt.Errorf("parse --config %q: %w", cleanCfg, err)
		}
	}

	resolvedHostID := *hostID
	if !explicitFlags["host-id"] && strings.TrimSpace(fileCfg.HostID) != "" {
		resolvedHostID = strings.TrimSpace(fileCfg.HostID)
	}
	resolvedHostDir := *hostDir
	if strings.TrimSpace(*dataDir) != "" {
		resolvedHostDir = strings.TrimSpace(*dataDir)
	} else if !explicitFlags["host-dir"] && strings.TrimSpace(fileCfg.HostDir) != "" {
		resolvedHostDir = strings.TrimSpace(fileCfg.HostDir)
	}
	resolvedRPC := *rpcAddr
	if !explicitFlags["rpc-addr"] && strings.TrimSpace(fileCfg.RPCListen) != "" {
		resolvedRPC = strings.TrimSpace(fileCfg.RPCListen)
	}
	resolvedHTTP := *httpAddr
	if !explicitFlags["http-addr"] && strings.TrimSpace(fileCfg.HTTPListen) != "" {
		resolvedHTTP = strings.TrimSpace(fileCfg.HTTPListen)
	}
	resolvedHTTPS := *httpsAddr
	if !explicitFlags["https-addr"] && strings.TrimSpace(fileCfg.HTTPSListen) != "" {
		resolvedHTTPS = strings.TrimSpace(fileCfg.HTTPSListen)
	}
	resolvedTCP := *tcpAddr
	if !explicitFlags["tcp-addr"] && strings.TrimSpace(fileCfg.TCPListen) != "" {
		resolvedTCP = strings.TrimSpace(fileCfg.TCPListen)
	}
	resolvedUDP := *udpAddr
	if !explicitFlags["udp-addr"] && strings.TrimSpace(fileCfg.UDPListen) != "" {
		resolvedUDP = strings.TrimSpace(fileCfg.UDPListen)
	}

	pubHex := strings.TrimSpace(*builderPubHex)
	if !explicitFlags["builder-pub-hex"] && strings.TrimSpace(fileCfg.TrustedBuilderEd25519) != "" {
		pubHex = strings.TrimSpace(fileCfg.TrustedBuilderEd25519)
	}
	var pub ed25519.PublicKey
	if pubHex != "" {
		dec, err := hex.DecodeString(pubHex)
		if err != nil || len(dec) != ed25519.PublicKeySize {
			return agent.Options{}, fmt.Errorf("invalid builder Ed25519 public key hex")
		}
		pub = ed25519.PublicKey(dec)
	}

	var hashes []string
	if explicitFlags["token-sha256"] {
		for _, h := range strings.Split(*tokenHash, ",") {
			if strings.TrimSpace(h) != "" {
				hashes = append(hashes, strings.TrimSpace(h))
			}
		}
	} else {
		for _, h := range fileCfg.InitialTokenSHA256 {
			if strings.TrimSpace(h) != "" {
				hashes = append(hashes, strings.TrimSpace(h))
			}
		}
	}

	return agent.Options{
		HostID:               resolvedHostID,
		HostDir:              resolvedHostDir,
		RPCListenAddr:        resolvedRPC,
		HTTPListenAddr:       resolvedHTTP,
		HTTPSListenAddr:      resolvedHTTPS,
		TCPListenAddr:        resolvedTCP,
		UDPListenAddr:        resolvedUDP,
		TrustedBuilderPubKey: pub,
		InitialTokenSHA256:   hashes,
		DomainNames:          fileCfg.DomainNames,
	}, nil
}

func runAgent(args []string) {
	if strings.TrimSpace(os.Getenv("RAWXFORGE_SIMULATE_AGENT_CRASH")) == "1" || agent.EffectiveAgentVersion() == "rawxforge-agent/0.0.0-crashloop" {
		fmt.Fprintln(os.Stderr, "rawxforge-agent simulated boot crash-loop fault before listener bind")
		os.Exit(42)
	}
	opts, err := parseAgentOptions(args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "rawxforge-agent config error: %v\n", err)
		os.Exit(2)
	}

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM, syscall.SIGUSR1)
	defer signal.Stop(sigCh)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ha, err := agent.Start(ctx, opts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "rawxforge-agent start error: %v\n", err)
		os.Exit(1)
	}

	info, _ := json.MarshalIndent(map[string]any{
		"host_id":                ha.HostID,
		"agent_version":          agent.EffectiveAgentVersion(),
		"rpc_addr":               ha.RPCAddr,
		"http_addr":              ha.HTTPAddr,
		"https_addr":             ha.HTTPSAddr,
		"tcp_edge_addr":          ha.TCPEdgeAddr,
		"udp_edge_addr":          ha.UDPEdgeAddr,
		"tls_fingerprint_sha256": ha.TLSFingerprintSHA,
	}, "", "  ")
	fmt.Println(string(info))

	sig := <-sigCh
	cancel()
	shutCtx, shutCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutCancel()
	if sig == syscall.SIGUSR1 {
		_ = ha.ShutdownPreservingWorkloads(shutCtx)
		return
	}
	_ = ha.Shutdown(shutCtx)
}

func runMintToken(args []string) {
	fs := flag.NewFlagSet("mint-token", flag.ExitOnError)
	hostID := fs.String("host-id", "srv_local1", "Host identifier")
	_ = fs.Parse(args)

	cred, err := providers.MintScopedAgentCredential(*hostID)
	if err != nil {
		fmt.Fprintf(os.Stderr, "mint-token error: %v\n", err)
		os.Exit(1)
	}
	out, _ := json.MarshalIndent(cred, "", "  ")
	fmt.Println(string(out))
}
