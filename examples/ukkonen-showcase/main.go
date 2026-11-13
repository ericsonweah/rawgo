package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/ukkonen"
)

func runReport() (map[string]any, error) {
	st, err := ukkonen.BuildUkkonenSuffixTree("bananas")
	if err != nil {
		return nil, err
	}
	lcs, err := ukkonen.GeneralizedLongestCommonSubstring([]string{
		"alpha_distributed_consensus_raft",
		"beta_consensus_raft_engine",
		"gamma_consensus_raft_log",
	})
	if err != nil {
		return nil, err
	}
	eer, err := ukkonen.BuildEertree("ertre")
	if err != nil {
		return nil, err
	}

	return map[string]any{
		"subsystem":           "ukkonen",
		"pattern_occs":        st.SearchPattern("ana"),
		"longest_repeated":    st.LongestRepeatedSubstring(),
		"distinct_substrings": st.CountDistinctSubstrings(),
		"generalized_lcs":     lcs,
		"eertree":             eer,
	}, nil
}

func main() {
	rep, err := runReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
