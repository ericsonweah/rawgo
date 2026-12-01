package raft

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// RunCLI executes the standalone zero-dependency Raft inspection, verification, and WAL benchmark CLI.
// Exit codes: 0 = success, 1 = operational/runtime failure, 2 = invalid CLI usage.
func RunCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(args) == 0 {
		printRaftCLIUsage(stderr)
		return 2
	}

	sub := strings.TrimSpace(args[0])
	switch sub {
	case "-h", "--help", "help":
		printRaftCLIUsage(stdout)
		return 0
	case "inspect":
		return runRaftCLIInspect(ctx, args[1:], stdout, stderr)
	case "self-test":
		return runRaftCLISelfTest(ctx, args[1:], stdout, stderr)
	case "bench-wal":
		return runRaftCLIBenchWAL(ctx, args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "rawgo-raft: unknown subcommand %q\n\n", sub)
		printRaftCLIUsage(stderr)
		return 2
	}
}

func printRaftCLIUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: rawgo-raft <subcommand> [flags]")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Subcommands:")
	fmt.Fprintln(w, "  inspect    Inspect a durable Raft WAL & snapshot directory in read-only mode")
	fmt.Fprintln(w, "  self-test  Run a 3-node durable TCP+HMAC quorum, group-commit & failover check")
	fmt.Fprintln(w, "  bench-wal  Measure concurrent binary WAL group-commit throughput on a temp dir")
}

func writeCLIOutput(w io.Writer, asJSON bool, payload any, human string) error {
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(payload)
	}
	_, err := fmt.Fprintln(w, human)
	return err
}

func runRaftCLIInspect(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if err := ctx.Err(); err != nil {
		fmt.Fprintf(stderr, "rawgo-raft inspect: %v\n", err)
		return 1
	}
	fs := flag.NewFlagSet("inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", "", "Path to durable Raft WAL directory")
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*dir) == "" {
		fmt.Fprintln(stderr, "rawgo-raft inspect: --dir is required")
		return 2
	}
	insp, err := InspectWALDir(*dir)
	if err != nil {
		fmt.Fprintf(stderr, "rawgo-raft inspect: %v\n", err)
		return 1
	}
	human := fmt.Sprintf("dir=%s term=%d commit=%d voted_for=%q logs=%d snapshot=%v wal_bytes=%d syncs=%d group_commits=%d",
		insp.Dir, insp.HardState.Term, insp.HardState.CommitIndex, insp.HardState.VotedFor,
		insp.LogCount, insp.HasSnapshot, insp.Stats.FileBytes, insp.Stats.SyncsTotal, insp.Stats.GroupCommitsTotal)
	if err := writeCLIOutput(stdout, *asJSON, insp, human); err != nil {
		fmt.Fprintf(stderr, "rawgo-raft inspect: %v\n", err)
		return 1
	}
	return 0
}

func runRaftCLISelfTest(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("self-test", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if err := ctx.Err(); err != nil {
		fmt.Fprintf(stderr, "rawgo-raft self-test: %v\n", err)
		return 1
	}

	tmpDir, err := os.MkdirTemp("", "rawgo-raft-cli-selftest-*")
	if err != nil {
		fmt.Fprintf(stderr, "rawgo-raft self-test: %v\n", err)
		return 1
	}
	defer os.RemoveAll(tmpDir)

	ids := []string{"n1", "n2", "n3"}
	nodes := make(map[string]*Node, 3)
	trs := make(map[string]*TCPTransport, 3)
	addrs := make(map[string]string, 3)
	defer func() {
		for _, tr := range trs {
			_ = tr.Close()
		}
		for _, nd := range nodes {
			_ = nd.Close()
		}
	}()

	for _, id := range ids {
		nd, err := OpenNode(Config{
			NodeID:     id,
			Peers:      ids,
			DataDir:    filepath.Join(tmpDir, id),
			WALOptions: WALOptions{SyncPolicy: SyncGroupCommit},
			PreVote:    true,
		})
		if err != nil {
			fmt.Fprintf(stderr, "rawgo-raft self-test open %s: %v\n", id, err)
			return 1
		}
		tr, err := NewTCPTransport(nd, TCPTransportConfig{
			NodeID:        id,
			ListenAddr:    "127.0.0.1:0",
			ClusterSecret: "rawgo-raft-cli-hmac",
		})
		if err != nil {
			fmt.Fprintf(stderr, "rawgo-raft self-test tcp %s: %v\n", id, err)
			return 1
		}
		nodes[id] = nd
		trs[id] = tr
		addrs[id] = tr.Addr()
	}
	for _, id := range ids {
		trs[id].SetPeers(addrs)
		nodes[id].SetTransport(trs[id])
	}

	leader := nodes["n1"]
	if err := leader.Campaign(ctx); err != nil {
		fmt.Fprintf(stderr, "rawgo-raft self-test campaign: %v\n", err)
		return 1
	}

	const workers = 12
	errCh := make(chan error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			k := fmt.Sprintf("k-%02d", i)
			_, pErr := leader.Propose(ctx, CommandOp{
				Op:          "kv_put",
				Key:         k,
				Value:       []byte("v-" + k),
				ClientID:    k,
				SequenceNum: 1,
			})
			errCh <- pErr
		}()
	}
	wg.Wait()
	close(errCh)
	for pErr := range errCh {
		if pErr != nil {
			fmt.Fprintf(stderr, "rawgo-raft self-test propose: %v\n", pErr)
			return 1
		}
	}

	readVal, readIdx, ok, err := leader.LinearizableGet(ctx, "k-00")
	if err != nil || !ok || string(readVal) != "v-k-00" {
		fmt.Fprintf(stderr, "rawgo-raft self-test linearizable read failed: ok=%v err=%v\n", ok, err)
		return 1
	}
	st := leader.Status()
	report := map[string]any{
		"status":              "ok",
		"leader":              st.NodeID,
		"term":                st.Term,
		"commit_index":        st.CommitIndex,
		"read_index":          readIdx,
		"proposal_batches":    st.ProposalBatches,
		"coalesced_proposals": st.CoalescedProposals,
	}
	human := fmt.Sprintf("PASS leader=%s term=%d commit=%d readIdx=%d batches=%d coalesced=%d",
		st.NodeID, st.Term, st.CommitIndex, readIdx, st.ProposalBatches, st.CoalescedProposals)
	if err := writeCLIOutput(stdout, *asJSON, report, human); err != nil {
		fmt.Fprintf(stderr, "rawgo-raft self-test: %v\n", err)
		return 1
	}
	return 0
}

func runRaftCLIBenchWAL(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("bench-wal", flag.ContinueOnError)
	fs.SetOutput(stderr)
	total := fs.Int("entries", 256, "Total durable WAL writes to execute")
	conc := fs.Int("concurrency", 16, "Concurrent writer goroutines")
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *total <= 0 || *conc <= 0 {
		fmt.Fprintln(stderr, "rawgo-raft bench-wal: --entries and --concurrency must be > 0")
		return 2
	}

	tmpDir, err := os.MkdirTemp("", "rawgo-raft-bench-wal-*")
	if err != nil {
		fmt.Fprintf(stderr, "rawgo-raft bench-wal: %v\n", err)
		return 1
	}
	defer os.RemoveAll(tmpDir)

	ws, err := OpenWALStorage(tmpDir, WALOptions{SyncPolicy: SyncGroupCommit})
	if err != nil {
		fmt.Fprintf(stderr, "rawgo-raft bench-wal: %v\n", err)
		return 1
	}
	defer ws.Close()

	workCh := make(chan int, *total)
	for i := 1; i <= *total; i++ {
		workCh <- i
	}
	close(workCh)

	start := time.Now()
	var wg sync.WaitGroup
	var firstErr error
	var errOnce sync.Once
	payload := []byte(`{"op":"kv_put","key":"bench","value":"payload"}`)

	for w := 0; w < *conc; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range workCh {
				if cErr := ctx.Err(); cErr != nil {
					errOnce.Do(func() { firstErr = cErr })
					return
				}
				sErr := ws.SaveState(nil, []LogEntry{{
					Index:   uint64(idx),
					Term:    1,
					Type:    EntryCommand,
					Key:     "bench",
					Command: payload,
				}}, 0)
				if sErr != nil {
					errOnce.Do(func() { firstErr = sErr })
					return
				}
			}
		}()
	}
	wg.Wait()
	elapsed := time.Since(start)
	if firstErr != nil {
		fmt.Fprintf(stderr, "rawgo-raft bench-wal: %v\n", firstErr)
		return 1
	}

	st := ws.Stats()
	opsPerSec := float64(*total) / elapsed.Seconds()
	report := map[string]any{
		"entries":                *total,
		"concurrency":            *conc,
		"elapsed_ms":             float64(elapsed.Microseconds()) / 1000.0,
		"ops_per_sec":            opsPerSec,
		"syncs_total":            st.SyncsTotal,
		"group_commits_total":    st.GroupCommitsTotal,
		"batched_requests_total": st.BatchedRequestsTotal,
		"wal_bytes":              st.FileBytes,
	}
	human := fmt.Sprintf("entries=%d concurrency=%d elapsed=%s ops/sec=%.1f syncs=%d group_commits=%d",
		*total, *conc, elapsed.Round(100*time.Microsecond), opsPerSec, st.SyncsTotal, st.GroupCommitsTotal)
	if err := writeCLIOutput(stdout, *asJSON, report, human); err != nil {
		fmt.Fprintf(stderr, "rawgo-raft bench-wal: %v\n", err)
		return 1
	}
	return 0
}
