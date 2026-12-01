package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/proxy"
	"github.com/ericsonweah/rawgo/primitives/waf"
)

func cmdWAFInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("waf-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run Edge WAF OWASP CRS, O(n) lexical SQLi/XSS & sharded 429 cost admission self-test")
	rawURL := fs.String("url", "", "Optional target URL to inspect against WAF rules")
	method := fs.String("method", "GET", "HTTP method when --url is supplied")
	body := fs.String("body", "", "Optional HTTP body when --url is supplied")
	asJSON := fs.Bool("json", false, "Emit structured JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	ctx := context.Background()
	if *selfTest {
		cliArgs := []string{"self-test"}
		if *asJSON {
			cliArgs = append(cliArgs, "--json")
		}
		return waf.RunCLI(ctx, cliArgs, stdout, stderr)
	}

	if strings.TrimSpace(*rawURL) != "" {
		cliArgs := []string{"inspect", "--method", *method, "--url", *rawURL, "--body", *body}
		if *asJSON {
			cliArgs = append(cliArgs, "--json")
		}
		return waf.RunCLI(ctx, cliArgs, stdout, stderr)
	}

	fmt.Fprintln(stderr, "waf-inspect: specify --self-test or --url <url> [--json]")
	return 2
}

func cmdProxyInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("proxy-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run EdgeProxy singleflight microcache stampede coalescing self-test")
	bench := fs.Bool("bench", false, "Run concurrent lock-free EdgeMicrocache throughput benchmark")
	asJSON := fs.Bool("json", false, "Emit structured JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	ctx := context.Background()
	if *selfTest {
		cliArgs := []string{"self-test"}
		if *asJSON {
			cliArgs = append(cliArgs, "--json")
		}
		return proxy.RunCLI(ctx, cliArgs, stdout, stderr)
	}
	if *bench {
		cliArgs := []string{"bench-microcache"}
		if *asJSON {
			cliArgs = append(cliArgs, "--json")
		}
		return proxy.RunCLI(ctx, cliArgs, stdout, stderr)
	}

	fmt.Fprintln(stderr, "proxy-inspect: specify --self-test or --bench [--json]")
	return 2
}
