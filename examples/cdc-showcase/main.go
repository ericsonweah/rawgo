package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/cdc"
)

func runDemo() (map[string]any, error) {
	cfg := cdc.Config{MinSize: 128, AvgSize: 512, MaxSize: 2048}
	store, err := cdc.NewDedupStore(cfg)
	if err != nil {
		return nil, err
	}

	base := make([]byte, 32*1024)
	s := uint64(0x13579BDF2468ACE0)
	for i := range base {
		s = s*6364136223846793005 + 1
		base[i] = byte(s >> 32)
	}

	var targetBuf bytes.Buffer
	targetBuf.Write([]byte("PREPEND-BANNER-SHIFTING-ALL-OFFSETS::"))
	targetBuf.Write(base)
	target := targetBuf.Bytes()

	_, _ = store.Ingest("release-v1.tar", base)
	_, stats := store.Ingest("release-v2.tar", target)

	patch, err := cdc.BuildDeltaPatch(base, target, cfg)
	if err != nil {
		return nil, err
	}
	applied, err := cdc.ApplyDeltaPatch(base, patch)
	if err != nil {
		return nil, err
	}

	return map[string]any{
		"dedup_stats":        stats,
		"delta_copied_bytes": patch.CopiedBytes,
		"delta_saved_ratio":  patch.SavedBytesRatio,
		"exact_match":        bytes.Equal(applied, target),
	}, nil
}

func main() {
	res, err := runDemo()
	if err != nil {
		fmt.Fprintf(os.Stderr, "cdc-showcase error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
