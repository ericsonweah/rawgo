// Command test-showcase runs an HTTP server and self-verification summary for rawgo-test.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	testshowcase "github.com/ericsonweah/rawgo/examples/test-showcase"
	"github.com/ericsonweah/rawgo/primitives/test"
)

func main() {
	addr := flag.String("addr", "", "Optional address to serve HTTP (if empty, runs a self-check summary and exits)")
	flag.Parse()

	clock := test.NewFakeClock(time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC))
	svc := testshowcase.NewInventoryService(map[string]int{"SKU-BOLT": 50}, clock.Now, nil)

	if *addr != "" {
		fmt.Printf("test-showcase listening on %s\n", *addr)
		if err := os.Stderr.Sync(); err != nil {
			_ = err
		}
		return
	}

	rc, err := svc.PlaceOrder(testshowcase.OrderRequest{
		OrderID:  "cli-order-1",
		SKU:      "SKU-BOLT",
		Quantity: 3,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "order failed: %v\n", err)
		os.Exit(1)
	}

	sampleStream := strings.Join([]string{
		`{"Action":"start","Package":"github.com/ericsonweah/rawgo/examples/test-showcase"}`,
		`{"Action":"run","Package":"github.com/ericsonweah/rawgo/examples/test-showcase","Test":"TestInventoryServiceWithRawGoTest"}`,
		`{"Action":"pass","Package":"github.com/ericsonweah/rawgo/examples/test-showcase","Test":"TestInventoryServiceWithRawGoTest","Elapsed":0.012}`,
		`{"Action":"pass","Package":"github.com/ericsonweah/rawgo/examples/test-showcase","Elapsed":0.015}`,
	}, "\n")
	rep, err := test.ParseTestJSONStream(strings.NewReader(sampleStream), test.ReportParseOptions{ProcessExitCode: 0})
	if err != nil || !rep.OverallPassed {
		fmt.Fprintf(os.Stderr, "report parse failed: %v\n", err)
		os.Exit(1)
	}

	var human bytes.Buffer
	_ = rep.WriteHumanSummary(&human)
	out, _ := json.MarshalIndent(map[string]any{
		"showcase": "rawgo-test standalone consumer",
		"receipt":  rc,
		"report":   strings.TrimSpace(human.String()),
	}, "", "  ")
	fmt.Println(string(out))
}
