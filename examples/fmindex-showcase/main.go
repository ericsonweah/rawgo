package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/fmindex"
)

func runDemo() (map[string]any, error) {
	corpus := []byte("rawgo::kernel::scheduler -> rawgo::kernel::router -> rawgo::kernel::storage")
	fm := fmindex.BuildFMIndex(corpus)
	offsets := fm.Locate([]byte("rawgo::kernel"))
	dist := fmindex.MyersEditDistance([]byte("scheduler"), []byte("scheduelr"))

	return map[string]any{
		"count":              fm.Count([]byte("rawgo::kernel")),
		"offsets":            offsets,
		"myers_edit_dist":    dist,
	}, nil
}

func main() {
	res, err := runDemo()
	if err != nil {
		fmt.Fprintf(os.Stderr, "fmindex-showcase error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
