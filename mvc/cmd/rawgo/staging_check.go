package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
)

func cmdStagingCheck(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("staging-check", flag.ContinueOnError)
	fs.SetOutput(stderr)
	live := fs.Bool("live", false, "Execute live outbound staging against Let's Encrypt Staging v2, Google/GitHub OIDC+JWKS, and env-configured AI/SMTP/billing sandboxes")
	selfTest := fs.Bool("self-test", false, "Run deterministic local wire rehearsal across ACME v2, OIDC/JWKS, AI, ESMTP & Stripe")
	asJSON := fs.Bool("json", false, "Emit structured JSON staging report")
	timeout := fs.Duration("timeout", 45*time.Second, "Overall staging suite timeout")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*live && !*selfTest {
		*selfTest = true
	}

	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()

	rep, err := mvc.RunExternalStagingSuite(ctx, mvc.ExternalStagingOptions{
		LiveNetwork: *live,
	})
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
	} else if rep != nil {
		fmt.Fprintf(stdout, "RawGo External Staging Report (mode=%s passed=%d skipped=%d failed=%d)\n",
			rep.Mode, rep.PassedCount, rep.SkippedCount, rep.FailedCount)
		for _, r := range rep.Results {
			fmt.Fprintf(stdout, "  - [%s] %s (%s): %s (%dms)\n", r.Status, r.Subsystem, r.Provider, r.Primitive, r.DurationMS)
			if r.Error != "" {
				fmt.Fprintf(stdout, "      error: %s\n", r.Error)
			}
		}
	}
	if err != nil {
		if !*asJSON {
			fmt.Fprintf(stderr, "staging-check FAILED: %v\n", err)
		}
		return 1
	}
	return 0
}
