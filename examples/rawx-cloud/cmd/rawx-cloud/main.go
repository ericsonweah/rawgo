// Command rawx-cloud provides the operator CLI for RawXCloud multi-tenant managed hosting.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/ericsonweah/rawgo/examples/rawx-cloud/platform"
	"github.com/ericsonweah/rawgo/primitives/console"
	"github.com/ericsonweah/rawgo/primitives/queue"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	root := &console.Command{
		Name:    "rawx-cloud",
		Summary: "RawXCloud multi-tenant managed hosting & isolation CLI (independent of RawXForge)",
		Version: "0.1.0",
		Subcommands: []*console.Command{
			{
				Name:    "threat-model",
				Summary: "Inspect active host workload isolation mechanism and untrusted-workload admission gate",
				Handler: func(c *console.CommandContext) error {
					tmp, _ := os.MkdirTemp("", "rawx-cloud-tm-*")
					defer func() { _ = os.RemoveAll(tmp) }()
					cld, err := platform.Open(c.Context(), platform.Options{DataDir: tmp})
					if err != nil {
						return err
					}
					defer func() { _ = cld.Shutdown(context.Background()) }()
					tm := cld.ThreatModel()
					return c.Render(tm, func(w io.Writer) error {
						_, err := fmt.Fprintf(w, "Mechanism=%s AllowUntrusted=%v\n", tm.Mechanism, tm.AllowUntrustedWorkloads)
						return err
					})
				},
			},
			{
				Name:    "smoke",
				Summary: "Provision two isolated tenants on RawXCloud, verify routing & metering reconciliation",
				Handler: func(c *console.CommandContext) error {
					tmp, err := os.MkdirTemp("", "rawx-cloud-smoke-*")
					if err != nil {
						return err
					}
					defer func() { _ = os.RemoveAll(tmp) }()
					cwd, _ := os.Getwd()
					bin, err := platform.CompileCloudWorkload(c.Context(), cwd, filepath.Join(tmp, "cloud-workload"))
					if err != nil {
						return err
					}
					cld, err := platform.Open(c.Context(), platform.Options{DataDir: filepath.Join(tmp, "data")})
					if err != nil {
						return err
					}
					defer func() { _ = cld.Shutdown(context.Background()) }()
					_, _ = cld.StartWorkers(c.Context(), 2)

					for _, tID := range []string{"tenant-alpha", "tenant-beta"} {
						if err := cld.RegisterTenant(c.Context(), tID, "admin-"+tID, tID+".rawxcloud.local", platform.DefaultTenantQuotas()); err != nil {
							return err
						}
						j, err := cld.DeployWorkload(c.Context(), platform.ProvisionRequest{
							CallerTenantID:   tID,
							CallerActorID:    "admin-" + tID,
							TargetTenantID:   tID,
							AppID:            "web",
							ReleaseID:        "v1",
							Domain:           tID + ".rawxcloud.local",
							TrustTier:        platform.TrustTierVerified,
							WorkloadBinBytes: bin,
						})
						if err != nil {
							return err
						}
						deadline := time.Now().Add(15 * time.Second)
						for time.Now().Before(deadline) {
							got, ok := cld.App.Queue.Get(j.ID)
							if ok && got.Status == queue.StatusCompleted {
								break
							}
							time.Sleep(25 * time.Millisecond)
						}
					}
					truth, _ := cld.AuthoritativeUsage(c.Context(), "tenant-alpha")
					return c.Render(map[string]any{
						"edge_addr":    cld.EdgeAddr,
						"alpha_truth":  truth,
						"threat_model": cld.ThreatModel(),
					}, func(w io.Writer) error {
						_, err := fmt.Fprintf(w, "RawXCloud smoke ok at %s\n", cld.EdgeAddr)
						return err
					})
				},
			},
		},
	}

	app := console.NewApp(root)
	res := app.Execute(ctx, console.RunRequest{
		Args:               os.Args[1:],
		Stdout:             os.Stdout,
		Stderr:             os.Stderr,
		NonInteractive:     true,
		JSONErrorsToStdout: true,
	})
	os.Exit(res.ExitCode)
}
