package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/bft"
)

func runDemo() (map[string]any, error) {
	eng, err := bft.NewEngine([]string{"node-0", "node-1", "node-2", "node-3"}, "bft-showcase-secret")
	if err != nil {
		return nil, err
	}
	prop, err := eng.ProposeBlock("node-0", []byte("state-transition-height-1"))
	if err != nil {
		return nil, err
	}
	// Simulate node-3 equivocating on PREPARE
	_, _, _ = eng.CastVote("node-3", bft.PhasePrepare, 0, 1, prop.BlockHash)
	_, slashProof, _ := eng.CastVote("node-3", bft.PhasePrepare, 0, 1, "malicious-fork-hash")

	// Honest 2f+1 quorum (node-0, node-1, node-2) forms PrepareQC and CommitQC
	var prepQC, commitQC *bft.QuorumCertificate
	for _, n := range []string{"node-0", "node-1", "node-2"} {
		prepQC, _, err = eng.CastVote(n, bft.PhasePrepare, 0, 1, prop.BlockHash)
		if err != nil {
			return nil, err
		}
	}
	for _, n := range []string{"node-0", "node-1", "node-2"} {
		commitQC, _, err = eng.CastVote(n, bft.PhaseCommit, 0, 1, prop.BlockHash)
		if err != nil {
			return nil, err
		}
	}

	return map[string]any{
		"status":             eng.Status(),
		"prepare_qc":         prepQC,
		"commit_qc":          commitQC,
		"equivocation_proof": slashProof,
		"finalized_count":    len(eng.FinalizedBlocks()),
	}, nil
}

func main() {
	res, err := runDemo()
	if err != nil {
		fmt.Fprintf(os.Stderr, "bft-showcase error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
