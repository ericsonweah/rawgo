package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/deploy"
)

func cmdDeployInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("deploy-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Verify streaming OCI rootfs, whiteouts, tar hardening & burn-rate canary rollback")
	verifyDir := fs.String("verify-bundle", "", "Verify an OCI LayerStore root directory")
	tag := fs.String("tag", "", "Optional OCI tag or digest when --verify-bundle is set")
	canarySim := fs.String("canary-sim", "", "Run multi-window burn-rate canary simulation: promote | fast-burn | latency")
	sloBps := fs.Int("slo-bps", 9990, "Availability SLO target in basis points [1..9999] for --canary-sim")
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
		return deploy.RunCLI(ctx, cliArgs, stdout, stderr)
	}
	if strings.TrimSpace(*verifyDir) != "" {
		cliArgs := []string{"verify-bundle", "--dir", *verifyDir}
		if strings.TrimSpace(*tag) != "" {
			cliArgs = append(cliArgs, "--tag", *tag)
		}
		if *asJSON {
			cliArgs = append(cliArgs, "--json")
		}
		return deploy.RunCLI(ctx, cliArgs, stdout, stderr)
	}
	if strings.TrimSpace(*canarySim) != "" {
		cliArgs := []string{"canary-sim", "--scenario", *canarySim, "--slo-bps", fmt.Sprintf("%d", *sloBps)}
		if *asJSON {
			cliArgs = append(cliArgs, "--json")
		}
		return deploy.RunCLI(ctx, cliArgs, stdout, stderr)
	}

	fmt.Fprintln(stderr, "deploy-inspect: specify --self-test, --verify-bundle <dir>, or --canary-sim <promote|fast-burn|latency> [--json]")
	return 2
}
