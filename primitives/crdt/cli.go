package crdt

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
)

// SelfTestReport summarizes the structured output of `rawgo-crdt self-test`.
type SelfTestReport struct {
	OK              bool   `json:"ok"`
	Converged       bool   `json:"converged"`
	MerkleDigest    string `json:"merkle_digest"`
	CounterValue    int64  `json:"counter_value"`
	ORSetSize       int    `json:"orset_size"`
	RGAText         string `json:"rga_text"`
	WALValidRecords int    `json:"wal_valid_records"`
}

// RunCLI executes the standalone zero-dependency rawgo-crdt CLI.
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
		_, _ = fmt.Fprintf(stderr, "rawgo-crdt: context cancelled: %v\n", err)
		return 1
	}
	if len(args) == 0 {
		printCRDTCLIUsage(stderr)
		return 2
	}

	switch strings.TrimSpace(args[0]) {
	case "-h", "--help", "help":
		printCRDTCLIUsage(stdout)
		return 0
	case "self-test":
		return runCRDTSelfTestCLI(ctx, args[1:], stdout, stderr)
	case "inspect":
		return runCRDTInspectCLI(ctx, args[1:], stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "rawgo-crdt: unknown subcommand %q\n", args[0])
		printCRDTCLIUsage(stderr)
		return 2
	}
}

func printCRDTCLIUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage: rawgo-crdt <self-test|inspect> [flags]")
	_, _ = fmt.Fprintln(w, "  self-test [--json]        Verify RGAText/ORSet/PNCounter, 2-node SyncDocumentTCP, OpenDocumentStore & InspectStoreDir")
	_, _ = fmt.Fprintln(w, "  inspect   [--json] <dir>  Inspect a CRDT DocumentStore directory offline")
}

func runCRDTSelfTestCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("self-test", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		printCRDTCLIUsage(stderr)
		return 2
	}
	if err := ctx.Err(); err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-crdt self-test: %v\n", err)
		return 1
	}

	// 1. Standalone RGAText, ORSet, PNCounter convergence check.
	pnA, pnB := NewPNCounter(), NewPNCounter()
	pnA.Increment("node-a", 12)
	pnB.Decrement("node-b", 2)
	pnA.Merge(pnB)

	orA, orB := NewORSet(), NewORSet()
	orA.Add("edge", "node-a")
	orB.Add("mesh", "node-b")
	orA.Merge(orB)

	hlcA, hlcB := NewHLC("node-a"), NewHLC("node-b")
	rgaA, rgaB := NewRGAText(), NewRGAText()
	ids, err := rgaA.InsertStringAt(0, "RawGo", hlcA)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-crdt self-test RGAText: %v\n", err)
		return 1
	}
	rgaB.Merge(rgaA)
	if len(ids) > 0 {
		hlcB.Update(ids[len(ids)-1])
	}
	_, _ = rgaB.InsertStringAt(5, " CRDT", hlcB)
	rgaA.Merge(rgaB)

	// 2. Two-node loopback RCRD1 SyncNode TCP delta exchange.
	const secret = "rawgo-crdt-selftest-hmac"
	nodeA := NewSyncNode(SyncNodeConfig{NodeID: "node-a", ClusterSecret: secret})
	defer func() { _ = nodeA.Close() }()
	nodeB := NewSyncNode(SyncNodeConfig{NodeID: "node-b", ClusterSecret: secret})
	defer func() { _ = nodeB.Close() }()

	addrB, err := nodeB.StartTCP("127.0.0.1:0")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-crdt self-test StartTCP: %v\n", err)
		return 1
	}

	docA := NewDocument("doc:selftest", "node-a")
	docA.AddCounter("edits", 5)
	docA.AddSetElement("tags", "alpha")
	_, _ = docA.InsertText("body", 0, "Hello")
	nodeA.PutDocument(docA)

	docB := nodeB.GetOrCreateDocument("doc:selftest")
	docB.AddCounter("edits", 3)
	docB.AddSetElement("tags", "beta")

	syncRep, err := nodeA.SyncDocumentTCP(ctx, addrB, "doc:selftest")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-crdt self-test SyncDocumentTCP: %v\n", err)
		return 1
	}

	// 3. Durable DocumentStore SaveDocument + offline InspectStoreDir.
	tmpDir, err := os.MkdirTemp("", "rawgo-crdt-selftest-*")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-crdt self-test MkdirTemp: %v\n", err)
		return 1
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	store, err := OpenDocumentStore(tmpDir)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-crdt self-test OpenDocumentStore: %v\n", err)
		return 1
	}
	syncedDocA, _ := nodeA.GetDocument("doc:selftest")
	if err := store.SaveDocument(syncedDocA); err != nil {
		_ = store.Close()
		_, _ = fmt.Fprintf(stderr, "rawgo-crdt self-test SaveDocument: %v\n", err)
		return 1
	}
	if err := store.Close(); err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-crdt self-test store.Close: %v\n", err)
		return 1
	}

	insp, err := InspectStoreDir(tmpDir)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-crdt self-test InspectStoreDir: %v\n", err)
		return 1
	}

	ok := pnA.Value() == 10 &&
		len(orA.Elements()) == 2 &&
		rgaA.String() == "RawGo CRDT" &&
		syncRep.Converged &&
		syncedDocA.CounterValue("edits") == 8 &&
		insp.WALMagicValid &&
		!insp.WALTornTail &&
		insp.WALValidRecords == 1

	rep := SelfTestReport{
		OK:              ok,
		Converged:       syncRep.Converged,
		MerkleDigest:    syncRep.MerkleDigest,
		CounterValue:    syncedDocA.CounterValue("edits"),
		ORSetSize:       len(orA.Elements()),
		RGAText:         rgaA.String(),
		WALValidRecords: insp.WALValidRecords,
	}
	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(rep)
	} else {
		_, _ = fmt.Fprintf(stdout, "rawgo-crdt self-test: ok=%v converged=%v wal_records=%d digest=%s\n",
			rep.OK, rep.Converged, rep.WALValidRecords, rep.MerkleDigest)
	}
	if !ok {
		return 1
	}
	return 0
}

func runCRDTInspectCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	dirFlag := fs.String("dir", "", "DocumentStore directory path")

	var flagArgs, posArgs []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--json" || a == "-json" {
			flagArgs = append(flagArgs, a)
		} else if a == "--dir" || a == "-dir" {
			if i+1 >= len(args) {
				_, _ = fmt.Fprintln(stderr, "rawgo-crdt inspect: --dir requires a value")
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
		_, _ = fmt.Fprintf(stderr, "rawgo-crdt inspect: %v\n", err)
		return 1
	}

	targetDir := strings.TrimSpace(*dirFlag)
	if targetDir == "" && len(posArgs) == 1 {
		targetDir = strings.TrimSpace(posArgs[0])
	} else if len(posArgs) > 0 {
		printCRDTCLIUsage(stderr)
		return 2
	}
	if targetDir == "" {
		_, _ = fmt.Fprintln(stderr, "rawgo-crdt inspect: directory path is required")
		printCRDTCLIUsage(stderr)
		return 2
	}

	insp, err := InspectStoreDir(targetDir)
	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(insp)
	} else {
		_, _ = fmt.Fprintf(stdout, "rawgo-crdt inspect: dir=%s wal_valid=%v records=%d torn_tail=%v err=%v\n",
			insp.Dir, insp.WALMagicValid, insp.WALValidRecords, insp.WALTornTail, err)
	}
	if err != nil || (insp.WALExists && !insp.WALMagicValid) {
		return 1
	}
	return 0
}
