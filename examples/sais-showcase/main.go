package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/sais"
)

func main() {
	res, err := sais.BuildIndex(sais.BuildRepetitiveGenomicSAISBenchmark())
	if err != nil {
		fmt.Fprintf(os.Stderr, "sais showcase failed: %v\n", err)
		os.Exit(1)
	}
	out, _ := json.MarshalIndent(res, "", "  ")
	fmt.Println(string(out))
}
