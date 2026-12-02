package lsm

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
)

// SelfTestReport captures the structured verification report of `rawgo-lsm self-test`.
type SelfTestReport struct {
	OK                  bool   `json:"ok"`
	SnapshotIsolated    bool   `json:"snapshot_isolated"`
	PrefixMatches       int    `json:"prefix_matches"`
	CompactionsTotal    uint64 `json:"compactions_total"`
	ActiveSSTables      int    `json:"active_sstables"`
	AllSSTablesCRCValid bool   `json:"all_sstables_crc_valid"`
}

// RunCLI executes the standalone zero-dependency rawgo-lsm CLI.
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
		_, _ = fmt.Fprintf(stderr, "rawgo-lsm: context cancelled: %v\n", err)
		return 1
	}
	if len(args) == 0 {
		printLSMCLIUsage(stderr)
		return 2
	}

	switch strings.TrimSpace(args[0]) {
	case "-h", "--help", "help":
		printLSMCLIUsage(stdout)
		return 0
	case "self-test":
		return runLSMSelfTestCLI(ctx, args[1:], stdout, stderr)
	case "inspect":
		return runLSMInspectCLI(ctx, args[1:], stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "rawgo-lsm: unknown subcommand %q\n", args[0])
		printLSMCLIUsage(stderr)
		return 2
	}
}

func printLSMCLIUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage: rawgo-lsm <self-test|inspect> [flags]")
	_, _ = fmt.Fprintln(w, "  self-test [--json]        Verify WAL, WriteBatch, MVCC Snapshot, ScanPrefix, CompactAll & InspectDir")
	_, _ = fmt.Fprintln(w, "  inspect   [--json] <dir>  Inspect MANIFEST, SSTable CRCs, and WAL state offline")
}

func runLSMSelfTestCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("self-test", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		printLSMCLIUsage(stderr)
		return 2
	}
	if err := ctx.Err(); err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-lsm self-test: %v\n", err)
		return 1
	}

	tmpDir, err := os.MkdirTemp("", "rawgo-lsm-selftest-*")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-lsm self-test MkdirTemp: %v\n", err)
		return 1
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	eng, err := Open(Options{
		Dir:                    tmpDir,
		MemTableFlushThreshold: 1024,
		BlockKeys:              8,
		L0CompactionTrigger:    2,
		SyncMode:               SyncBatch,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-lsm self-test Open: %v\n", err)
		return 1
	}

	batch := make([]BatchOp, 0, 24)
	for i := 0; i < 24; i++ {
		batch = append(batch, BatchOp{
			Key:   []byte(fmt.Sprintf("item:%04d", i)),
			Value: []byte(fmt.Sprintf("v1-%04d", i)),
		})
	}
	if err := eng.WriteBatch(batch); err != nil {
		_ = eng.Close()
		_, _ = fmt.Fprintf(stderr, "rawgo-lsm self-test WriteBatch: %v\n", err)
		return 1
	}

	snap := eng.NewSnapshot()
	if err := eng.WriteBatch([]BatchOp{
		{Key: []byte("item:0000"), Value: []byte("v2-0000")},
		{Key: []byte("item:0001"), Delete: true},
	}); err != nil {
		_ = snap.Close()
		_ = eng.Close()
		_, _ = fmt.Fprintf(stderr, "rawgo-lsm self-test second WriteBatch: %v\n", err)
		return 1
	}

	snapVal0, snapFound0, err := snap.Get([]byte("item:0000"))
	if err != nil {
		_ = snap.Close()
		_ = eng.Close()
		_, _ = fmt.Fprintf(stderr, "rawgo-lsm self-test Snapshot.Get: %v\n", err)
		return 1
	}
	_, snapFound1, _ := snap.Get([]byte("item:0001"))
	snapOK := snapFound0 && bytes.Equal(snapVal0, []byte("v1-0000")) && snapFound1
	_ = snap.Close()

	prefixEntries, err := eng.ScanPrefix([]byte("item:001"), 0)
	if err != nil {
		_ = eng.Close()
		_, _ = fmt.Fprintf(stderr, "rawgo-lsm self-test ScanPrefix: %v\n", err)
		return 1
	}

	if err := eng.CompactAll(); err != nil {
		_ = eng.Close()
		_, _ = fmt.Fprintf(stderr, "rawgo-lsm self-test CompactAll: %v\n", err)
		return 1
	}
	st := eng.Stats()
	if err := eng.Close(); err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-lsm self-test Close: %v\n", err)
		return 1
	}

	insp, err := InspectDir(tmpDir)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-lsm self-test InspectDir: %v\n", err)
		return 1
	}

	ok := snapOK &&
		len(prefixEntries) == 10 &&
		st.CompactionsTotal > 0 &&
		insp.ManifestValid &&
		insp.AllSSTablesCRCValid &&
		!insp.WALCorrupt

	rep := SelfTestReport{
		OK:                  ok,
		SnapshotIsolated:    snapOK,
		PrefixMatches:       len(prefixEntries),
		CompactionsTotal:    st.CompactionsTotal,
		ActiveSSTables:      insp.ActiveSSTableCount,
		AllSSTablesCRCValid: insp.AllSSTablesCRCValid,
	}
	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(rep)
	} else {
		_, _ = fmt.Fprintf(stdout, "rawgo-lsm self-test: ok=%v prefix_matches=%d compactions=%d active_sstables=%d\n",
			rep.OK, rep.PrefixMatches, rep.CompactionsTotal, rep.ActiveSSTables)
	}
	if !ok {
		return 1
	}
	return 0
}

func runLSMInspectCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	dirFlag := fs.String("dir", "", "LSM directory path")

	// Allow flags either before or after positional <dir>.
	var flagArgs, posArgs []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--json" || a == "-json" {
			flagArgs = append(flagArgs, a)
		} else if a == "--dir" || a == "-dir" {
			if i+1 >= len(args) {
				_, _ = fmt.Fprintln(stderr, "rawgo-lsm inspect: --dir requires a value")
				return 2
			}
			flagArgs = append(flagArgs, a, args[i+1])
			i++
		} else if strings.HasPrefix(a, "-") {
			flagArgs = append(flagArgs, a)
		} else {
			posArgs = append(posArgs, a)
		}
	}
	if err := fs.Parse(flagArgs); err != nil {
		return 2
	}
	if err := ctx.Err(); err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-lsm inspect: %v\n", err)
		return 1
	}

	targetDir := strings.TrimSpace(*dirFlag)
	if targetDir == "" && len(posArgs) == 1 {
		targetDir = strings.TrimSpace(posArgs[0])
	} else if len(posArgs) > 0 {
		printLSMCLIUsage(stderr)
		return 2
	}
	if targetDir == "" {
		_, _ = fmt.Fprintln(stderr, "rawgo-lsm inspect: directory path is required")
		printLSMCLIUsage(stderr)
		return 2
	}

	insp, err := InspectDir(targetDir)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-lsm inspect: %v\n", err)
		return 1
	}
	healthy := (!insp.ManifestPresent || insp.ManifestValid) && insp.AllSSTablesCRCValid && !insp.WALCorrupt
	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(insp)
	} else {
		_, _ = fmt.Fprintf(stdout, "rawgo-lsm inspect: dir=%s manifest_valid=%v sstables=%d crc_valid=%v wal_corrupt=%v\n",
			insp.Dir, insp.ManifestValid, insp.ActiveSSTableCount, insp.AllSSTablesCRCValid, insp.WALCorrupt)
	}
	if !healthy {
		return 1
	}
	return 0
}
