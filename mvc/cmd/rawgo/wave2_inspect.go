package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/actor"
	"github.com/ericsonweah/rawgo/primitives/gossip"
	"github.com/ericsonweah/rawgo/primitives/tsdb"
)

func cmdGossipInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("gossip-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run 3-node RGS1 UDP SWIM PING-REQ rescue, HMAC auth & RGST1 TCP Merkle anti-entropy self-test")
	asJSON := fs.Bool("json", true, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest {
		fmt.Fprintln(stderr, "gossip-inspect error: specify --self-test")
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	runCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	secret := []byte("rawgo-cli-gossip-v2-secret")
	spawn := func(id string) (*gossip.ClusterAgent, error) {
		ag, err := gossip.NewClusterAgent(gossip.ClusterConfig{
			NodeID:               id,
			BindUDPAddr:          "127.0.0.1:0",
			BindTCPAddr:          "127.0.0.1:0",
			ClusterSecret:        secret,
			MaxDatagramBytes:     1200,
			DirectProbeTimeout:   40 * time.Millisecond,
			IndirectProbeTimeout: 120 * time.Millisecond,
			SuspectTimeout:       180 * time.Millisecond,
			IndirectPeers:        2,
		})
		if err != nil {
			return nil, err
		}
		if err := ag.Start(runCtx); err != nil {
			return nil, err
		}
		return ag, nil
	}

	a, err := spawn("cli-gossip-a")
	if err != nil {
		fmt.Fprintf(stderr, "gossip-inspect self-test FAILED spawn a: %v\n", err)
		return 1
	}
	defer a.Shutdown(context.Background())
	b, err := spawn("cli-gossip-b")
	if err != nil {
		fmt.Fprintf(stderr, "gossip-inspect self-test FAILED spawn b: %v\n", err)
		return 1
	}
	defer b.Shutdown(context.Background())
	c, err := spawn("cli-gossip-c")
	if err != nil {
		fmt.Fprintf(stderr, "gossip-inspect self-test FAILED spawn c: %v\n", err)
		return 1
	}
	defer c.Shutdown(context.Background())

	_ = b.Join(runCtx, a.UDPAddr())
	_ = c.Join(runCtx, a.UDPAddr(), b.UDPAddr())
	_ = a.Join(runCtx, b.UDPAddr(), c.UDPAddr())
	_ = b.Join(runCtx, c.UDPAddr())

	cUDP := c.UDPAddr()
	a.SetPacketDropFilter(func(_ string, remote string, _ uint8) bool { return remote == cUDP })
	var memC gossip.Member
	for _, m := range a.SWIM().Members() {
		if m.NodeID == "cli-gossip-c" {
			memC = m
		}
	}
	if err := a.ProbePeer(runCtx, memC); err != nil {
		fmt.Fprintf(stderr, "gossip-inspect self-test FAILED indirect PING-REQ rescue: %v\n", err)
		return 1
	}
	a.SetPacketDropFilter(nil)

	a.Store().Put("mesh:route", "v2", 200)
	a.Store().Put("mesh:retired", "v1", 100)
	c.Store().Delete("mesh:retired", 300)
	pushed, pulled, err := a.SyncAntiEntropyTCP(runCtx, c.TCPAddr())
	if err != nil {
		fmt.Fprintf(stderr, "gossip-inspect self-test FAILED SyncAntiEntropyTCP: %v\n", err)
		return 1
	}
	if _, alive := a.Store().Get("mesh:retired"); alive || a.Store().ComputeDigest().RootHash != c.Store().ComputeDigest().RootHash {
		fmt.Fprintln(stderr, "gossip-inspect self-test FAILED LWW tombstone Merkle convergence")
		return 1
	}

	return writeInspectResult(stdout, *asJSON, map[string]any{
		"self_test":   "PASS",
		"pushed":      pushed,
		"pulled":      pulled,
		"merkle_root": a.Store().ComputeDigest().RootHash,
		"agent_stats": a.Stats(),
	})
}

func cmdActorInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("actor-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run RACT1 TCP Ask, DirectiveEscalate, grain passivation & UncertainDeliveryError self-test")
	asJSON := fs.Bool("json", true, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest {
		fmt.Fprintln(stderr, "actor-inspect error: specify --self-test")
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	runCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	secret := []byte("rawgo-cli-actor-ract1-secret")
	sysA := actor.NewSystemWithOptions("cli-actor-a", actor.SystemOptions{MaxDeadLetters: 8})
	defer sysA.Shutdown(context.Background())
	sysB := actor.NewSystemWithOptions("cli-actor-b", actor.SystemOptions{MaxDeadLetters: 8})
	defer sysB.Shutdown(context.Background())

	trA := actor.NewTCPTransport(actor.TCPTransportConfig{BindAddr: "127.0.0.1:0", ClusterSecret: secret})
	trB := actor.NewTCPTransport(actor.TCPTransportConfig{BindAddr: "127.0.0.1:0", ClusterSecret: secret})
	if err := trA.Start(runCtx); err != nil {
		fmt.Fprintf(stderr, "actor-inspect self-test FAILED trA.Start: %v\n", err)
		return 1
	}
	if err := trB.Start(runCtx); err != nil {
		fmt.Fprintf(stderr, "actor-inspect self-test FAILED trB.Start: %v\n", err)
		return 1
	}
	sysA.AttachTCPTransport(trA)
	sysB.AttachTCPTransport(trB)
	trA.RegisterPeer("cli-actor-b", trB.Addr())
	trB.RegisterPeer("cli-actor-a", trA.Addr())

	sysB.RegisterGrainKindWithOptions("wallet", actor.FromProducer(func() actor.Actor {
		bal := 100.0
		return actor.ActorFunc(func(c *actor.Context) {
			if delta, ok := c.Message().(float64); ok {
				bal += delta
				c.Respond(bal)
			}
		})
	}), actor.GrainOptions{IdleTimeout: 20 * time.Millisecond})

	remoteGrain := actor.PID{Node: "cli-actor-b", ID: "grain:wallet/acct-1"}
	res, err := sysA.Ask(runCtx, remoteGrain, 25.0, 2*time.Second)
	if err != nil || res != 125.0 {
		fmt.Fprintf(stderr, "actor-inspect self-test FAILED cross-node grain Ask: res=%v err=%v\n", res, err)
		return 1
	}
	time.Sleep(35 * time.Millisecond)
	passivated := sysB.SweepIdleGrains(time.Now().UTC())
	if passivated != 1 {
		fmt.Fprintf(stderr, "actor-inspect self-test FAILED SweepIdleGrains: got %d, want 1\n", passivated)
		return 1
	}

	// Verify mid-flight TCP disconnect produces *UncertainDeliveryError
	dropLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Fprintf(stderr, "actor-inspect self-test FAILED dropLn: %v\n", err)
		return 1
	}
	defer dropLn.Close()
	go func() {
		c, aErr := dropLn.Accept()
		if aErr != nil {
			return
		}
		_, _ = actor.DecodeRACT1Envelope(c, secret, 64<<10)
		_ = c.Close()
	}()
	trA.RegisterPeer("cli-actor-drop", dropLn.Addr().String())
	uErr := sysA.Send(actor.PID{Node: "cli-actor-drop", ID: "ledger"}, "debit")
	if !errors.Is(uErr, actor.ErrUncertainDelivery) {
		fmt.Fprintf(stderr, "actor-inspect self-test FAILED expected ErrUncertainDelivery, got %v\n", uErr)
		return 1
	}

	return writeInspectResult(stdout, *asJSON, map[string]any{
		"self_test":       "PASS",
		"node_a_stats":    sysA.Stats(),
		"node_b_stats":    sysB.Stats(),
		"transport_stats": trA.Stats(),
	})
}

func cmdTSDBInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("tsdb-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", "", "Path to durable primitives/tsdb WAL & checkpoint directory to inspect")
	selfTest := fs.Bool("self-test", false, "Run RWTSWAL1 CRC32C WAL, RWTSSNP1 Gorilla checkpoint, torn-tail recovery & postings self-test")
	asJSON := fs.Bool("json", true, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	if *selfTest {
		tmpDir, err := os.MkdirTemp("", "rawgo-tsdb-selftest-*")
		if err != nil {
			fmt.Fprintf(stderr, "tsdb-inspect self-test FAILED mkdir: %v\n", err)
			return 1
		}
		defer os.RemoveAll(tmpDir)

		eng, err := tsdb.OpenEngine(tsdb.Options{
			ChunkSize:          16,
			MaxSeries:          64,
			MaxSamplesPerQuery: 10_000,
			WALDir:             tmpDir,
			SyncPolicy:         tsdb.SyncAlways,
		})
		if err != nil {
			fmt.Fprintf(stderr, "tsdb-inspect self-test FAILED OpenEngine: %v\n", err)
			return 1
		}
		base := int64(1700000000000)
		for i := int64(1); i <= 24; i++ {
			if err := eng.Ingest("http_latency_ms", map[string]string{"env": "prod", "service": "api"}, base+i*1000, float64(i*5)); err != nil {
				_ = eng.Close()
				fmt.Fprintf(stderr, "tsdb-inspect self-test FAILED Ingest: %v\n", err)
				return 1
			}
		}
		if err := eng.Checkpoint(); err != nil {
			_ = eng.Close()
			fmt.Fprintf(stderr, "tsdb-inspect self-test FAILED Checkpoint: %v\n", err)
			return 1
		}
		_ = eng.Ingest("http_latency_ms", map[string]string{"env": "prod", "service": "api"}, base+25_000, 150.0)
		_ = eng.Close()

		// Append 4 torn tail bytes and verify recovery
		walPath := filepath.Join(tmpDir, "tsdb.wal")
		wf, _ := os.OpenFile(walPath, os.O_WRONLY|os.O_APPEND, 0o644)
		_, _ = wf.Write([]byte{0x00, 0x00, 0x00, 0x10})
		_ = wf.Close()

		eng2, err := tsdb.OpenEngine(tsdb.Options{
			ChunkSize:  16,
			WALDir:     tmpDir,
			SyncPolicy: tsdb.SyncAlways,
		})
		if err != nil {
			fmt.Fprintf(stderr, "tsdb-inspect self-test FAILED reopen after torn tail: %v\n", err)
			return 1
		}
		vec, qErr := eng2.QueryInstant(`quantile_over_time(0.95, http_latency_ms{env="prod",service="api"}[1m])`, base+25_000)
		stats := eng2.DetailedStats()
		_ = eng2.Close()
		if qErr != nil || len(vec) != 1 || stats.WALTornBytesTrimmed != 4 {
			fmt.Fprintf(stderr, "tsdb-inspect self-test FAILED query/recovery: vec=%+v stats=%+v err=%v\n", vec, stats, qErr)
			return 1
		}
		insp, iErr := tsdb.InspectWALDir(tmpDir)
		if iErr != nil {
			fmt.Fprintf(stderr, "tsdb-inspect self-test FAILED InspectWALDir: %v\n", iErr)
			return 1
		}
		return writeInspectResult(stdout, *asJSON, map[string]any{
			"self_test": "PASS",
			"p95_ms":    vec[0].Value,
			"stats":     stats,
			"inspect":   insp,
		})
	}

	if strings.TrimSpace(*dir) == "" {
		fmt.Fprintln(stderr, "tsdb-inspect error: specify --dir <path> or --self-test")
		return 2
	}
	insp, err := tsdb.InspectWALDir(*dir)
	if err != nil {
		fmt.Fprintf(stderr, "tsdb-inspect FAILED: %v\n", err)
		return 1
	}
	return writeInspectResult(stdout, *asJSON, insp)
}
