// Command rawx-forge provides the operator CLI for inspecting and demonstrating RawXForge workflows.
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

	"github.com/ericsonweah/rawgo/examples/rawx-forge/agent"
	"github.com/ericsonweah/rawgo/examples/rawx-forge/contracts"
	"github.com/ericsonweah/rawgo/examples/rawx-forge/control"
	"github.com/ericsonweah/rawgo/primitives/console"
	"github.com/ericsonweah/rawgo/primitives/queue"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	root := &console.Command{
		Name:    "rawx-forge",
		Summary: "RawXForge customer-controlled infrastructure deployment & recovery CLI",
		Version: "0.1.0",
		Subcommands: []*console.Command{
			{
				Name:    "profile",
				Summary: "Display the supported rawgo-service/v1 deployment profile contract",
				Handler: func(c *console.CommandContext) error {
					prof := contracts.RawGoServiceProfileV1(1, 1)
					return c.Render(prof, func(w io.Writer) error {
						_, err := fmt.Fprintf(w, "Profile: %s (%s)\n", prof.Name, prof.SchemaVersion)
						return err
					})
				},
			},
			{
				Name:    "smoke",
				Summary: "Run a disposable local host + Forge control-plane smoke deployment",
				Flags: []console.FlagSpec{
					{Name: "work-dir", Type: console.TypeString, Description: "Optional working directory"},
				},
				Handler: func(c *console.CommandContext) error {
					workDir := c.String("work-dir")
					if workDir == "" {
						tmp, err := os.MkdirTemp("", "rawx-forge-smoke-*")
						if err != nil {
							return err
						}
						defer func() { _ = os.RemoveAll(tmp) }()
						workDir = tmp
					}
					cwd, _ := os.Getwd()
					binBytes, err := control.CompileWorkloadBinary(c.Context(), cwd, filepath.Join(workDir, "forge-workload"))
					if err != nil {
						return err
					}
					svc, err := control.Open(c.Context(), control.Options{
						DataDir: filepath.Join(workDir, "control"),
					})
					if err != nil {
						return err
					}
					defer func() { _ = svc.Shutdown(context.Background()) }()
					_ = svc.BootstrapOperator(c.Context(), "acme", "ops-cli")

					ha, err := agent.Start(c.Context(), agent.Options{
						HostID:               "smoke-host-1",
						HostDir:              filepath.Join(workDir, "host"),
						TrustedBuilderPubKey: svc.TrustedBuilderPub,
						DomainNames:          []string{"smoke.acme.forge.local"},
					})
					if err != nil {
						return err
					}
					defer func() { _ = ha.Shutdown(context.Background()) }()

					if _, err := svc.EnrollHost(c.Context(), "acme", "ops-cli", "smoke-host-1", ha.RPCAddr, ha.RootCAPool, ha.SetAuthorizedTokenHashes); err != nil {
						return err
					}
					if _, err := svc.RegisterEnvironment(c.Context(), "acme", "ops-cli", "billing", "prod", "smoke-host-1", "smoke.acme.forge.local", map[string]string{
						"WORKLOAD_SECRET_KEY": "smoke-secret-value",
					}); err != nil {
						return err
					}
					art, err := svc.BuildAndAttestRelease(c.Context(), control.BuildReleaseRequest{
						TenantID:         "acme",
						ActorID:          "ops-cli",
						ProjectID:        "billing",
						ReleaseID:        "rel-v1",
						SourceRevision:   "abc1234",
						WorkloadBinBytes: binBytes,
						AppSchemaVersion: 1,
						MinSchemaVersion: 1,
					})
					if err != nil {
						return err
					}
					if _, err := svc.StartWorkers(c.Context(), 1); err != nil {
						return err
					}
					job, err := svc.TriggerDeploy(c.Context(), control.DeployRequest{
						TenantID:       "acme",
						ActorID:        "ops-cli",
						EnvID:          "prod",
						ReleaseID:      art.ReleaseID,
						IdempotencyKey: "smoke-deploy-1",
					})
					if err != nil {
						return err
					}
					deadline := time.Now().Add(10 * time.Second)
					for time.Now().Before(deadline) {
						j, ok := svc.App.Queue.Get(job.ID)
						if ok && j.Status == queue.StatusCompleted {
							break
						}
						if ok && j.Status == queue.StatusFailed {
							return fmt.Errorf("smoke deploy failed: %s", j.LastError)
						}
						time.Sleep(25 * time.Millisecond)
					}
					insp, err := svc.InspectRemoteEnvironment(c.Context(), "acme", "prod")
					if err != nil {
						return err
					}
					return c.Render(insp, func(w io.Writer) error {
						_, err := fmt.Fprintf(w, "Active release=%s http=%s https=%s\n", insp.ActiveReleaseID, insp.HTTPAddr, insp.HTTPSAddr)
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
