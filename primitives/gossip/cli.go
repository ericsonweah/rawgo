package gossip

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"
)

// SelfTestReport captures the structured output of `rawgo-gossip self-test`.
type SelfTestReport struct {
	OK             bool   `json:"ok"`
	MembersVisible int    `json:"members_visible"`
	EntriesPushed  int    `json:"entries_pushed"`
	EntriesPulled  int    `json:"entries_pulled"`
	MerkleRootHash string `json:"merkle_root_hash"`
}

// RunCLI executes the standalone zero-dependency rawgo-gossip CLI.
// Exit codes: 0 = ok, 1 = runtime/verification failure, 2 = invalid usage.
func RunCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if ctx == nil {
		ctx = context.Background()
	}
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	if err := ctx.Err(); err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-gossip: context cancelled: %v\n", err)
		return 1
	}
	if len(args) == 0 {
		printGossipCLIUsage(stderr)
		return 2
	}

	switch strings.TrimSpace(args[0]) {
	case "-h", "--help", "help":
		printGossipCLIUsage(stdout)
		return 0
	case "self-test":
		return runGossipSelfTestCLI(ctx, args[1:], stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "rawgo-gossip: unknown subcommand %q\n", args[0])
		printGossipCLIUsage(stderr)
		return 2
	}
}

func printGossipCLIUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage: rawgo-gossip <self-test> [flags]")
	_, _ = fmt.Fprintln(w, "  self-test [--json]  Verify 2-node loopback ClusterAgent SWIM Join, Store.Put, SyncAntiEntropyTCP, Merkle RootHash & Shutdown")
}

func runGossipSelfTestCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("self-test", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		printGossipCLIUsage(stderr)
		return 2
	}
	if err := ctx.Err(); err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-gossip self-test: %v\n", err)
		return 1
	}

	secret := []byte("rawgo-gossip-selftest-hmac")
	mkCfg := func(id string) ClusterConfig {
		return ClusterConfig{
			NodeID:             id,
			BindUDPAddr:        "127.0.0.1:0",
			BindTCPAddr:        "127.0.0.1:0",
			ClusterSecret:      secret,
			DirectProbeTimeout: 100 * time.Millisecond,
			TCPTimeout:         time.Second,
		}
	}

	nodeA, err := NewClusterAgent(mkCfg("node-a"))
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-gossip self-test NewClusterAgent(A): %v\n", err)
		return 1
	}
	if err := nodeA.Start(ctx); err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-gossip self-test Start(A): %v\n", err)
		return 1
	}
	defer func() { _ = nodeA.Shutdown(ctx) }()

	nodeB, err := NewClusterAgent(mkCfg("node-b"))
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-gossip self-test NewClusterAgent(B): %v\n", err)
		return 1
	}
	if err := nodeB.Start(ctx); err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-gossip self-test Start(B): %v\n", err)
		return 1
	}
	defer func() { _ = nodeB.Shutdown(ctx) }()

	if err := nodeB.Join(ctx, nodeA.UDPAddr()); err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-gossip self-test Join: %v\n", err)
		return 1
	}

	nodeA.Store().Put("service:api", "10.0.0.1:8080", 100)
	nodeB.Store().Put("service:worker", "10.0.0.2:9090", 200)

	pushed, pulled, err := nodeA.SyncAntiEntropyTCP(ctx, nodeB.TCPAddr())
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-gossip self-test SyncAntiEntropyTCP: %v\n", err)
		return 1
	}

	digA := nodeA.Store().ComputeDigest()
	digB := nodeB.Store().ComputeDigest()
	members := len(nodeB.SWIM().Members())

	errShutB := nodeB.Shutdown(ctx)
	errShutA := nodeA.Shutdown(ctx)

	ok := errShutA == nil &&
		errShutB == nil &&
		members == 2 &&
		pushed == 1 &&
		pulled == 1 &&
		digA.RootHash != "" &&
		digA.RootHash == digB.RootHash

	rep := SelfTestReport{
		OK:             ok,
		MembersVisible: members,
		EntriesPushed:  pushed,
		EntriesPulled:  pulled,
		MerkleRootHash: digA.RootHash,
	}
	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(rep)
	} else {
		_, _ = fmt.Fprintf(stdout, "rawgo-gossip self-test: ok=%v members=%d pushed=%d pulled=%d root=%s\n",
			rep.OK, rep.MembersVisible, rep.EntriesPushed, rep.EntriesPulled, rep.MerkleRootHash)
	}
	if !ok {
		return 1
	}
	return 0
}
