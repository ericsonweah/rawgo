// Package cli builds the runnable non-web rawx-ops CLI using github.com/ericsonweah/rawgo/primitives/console.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/examples/rawx-ops/ops"
	"github.com/ericsonweah/rawgo/primitives/access"
	"github.com/ericsonweah/rawgo/primitives/console"
	"github.com/ericsonweah/rawgo/primitives/pm"
	"github.com/ericsonweah/rawgo/primitives/queue"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// BuildApp constructs the standalone rawx-ops console.App with zero global state.
func BuildApp() (*console.App, error) {
	root := &console.Command{
		Name:    "rawx-ops",
		Summary: "RawX standalone non-web host & process operations CLI (powered directly by RawGo primitives)",
		Version: "0.1.0",
		Flags: []console.FlagSpec{
			{
				Name:        "state-dir",
				Type:        console.TypeString,
				Required:    true,
				Persistent:  true,
				EnvVar:      "RAWX_OPS_STATE_DIR",
				Description: "Durable state directory for DB, queue WAL, supervisor state, Vault, and audit journal",
			},
			{
				Name:        "tenant",
				Type:        console.TypeString,
				Default:     "ops-default",
				Persistent:  true,
				Description: "Tenant scope identifier",
			},
			{
				Name:        "actor",
				Type:        console.TypeString,
				Default:     "cli-operator",
				Persistent:  true,
				Description: "Authenticated operator subject ID",
			},
		},
	}

	initCmd := &console.Command{
		Name:    "init",
		Summary: "Bootstrap durable state directory, RBAC operator permissions, and optional tenant runtime secrets",
		Flags: []console.FlagSpec{
			{
				Name:        "secret",
				Type:        console.TypeKeyValue,
				Sensitive:   true,
				Description: "Optional KEY=VALUE secret injected into Vault for supervised host jobs",
			},
		},
		Handler: func(c *console.CommandContext) error {
			rt, err := openRuntime(c)
			if err != nil {
				return err
			}
			defer func() { _ = rt.Shutdown(context.Background()) }()

			tenant := c.String("tenant")
			actor := c.String("actor")
			secrets := c.KeyValue("secret")
			if err := rt.BootstrapTenant(c.Context(), tenant, actor, secrets); err != nil {
				return mapActionableError(err)
			}
			payload := map[string]any{
				"initialized": true,
				"state_dir":   rt.StateDir,
				"tenant":      tenant,
				"actor":       actor,
				"secrets_set": len(secrets),
			}
			return c.Render(payload, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "Initialized rawx-ops state at %s for tenant=%s actor=%s\n", rt.StateDir, tenant, actor)
				return err
			})
		},
	}

	submitCmd := &console.Command{
		Name:    "submit",
		Summary: "Enqueue a supervised host command operation",
		Flags: []console.FlagSpec{
			{Name: "cmd", Type: console.TypeString, Required: true, Description: "Executable path or command name"},
			{Name: "arg", Type: console.TypeStringSlice, Description: "Repeatable command argument"},
			{Name: "resource", Type: console.TypeString, Description: "Optional resource lock key"},
			{Name: "idempotency-key", Type: console.TypeString, Description: "Optional producer idempotency key"},
			{Name: "artifact", Type: console.TypeString, Description: "Optional output artifact file path"},
		},
		Handler: func(c *console.CommandContext) error {
			rt, err := openRuntime(c)
			if err != nil {
				return err
			}
			defer func() { _ = rt.Shutdown(context.Background()) }()

			job, err := rt.Submit(c.Context(), ops.SubmitRequest{
				TenantID:       c.String("tenant"),
				ActorID:        c.String("actor"),
				Kind:           ops.JobTypeHostExec,
				Command:        c.String("cmd"),
				Args:           c.StringSlice("arg"),
				ResourceKey:    c.String("resource"),
				IdempotencyKey: c.String("idempotency-key"),
				ArtifactPath:   c.String("artifact"),
			})
			if err != nil {
				return mapActionableError(err)
			}
			return c.Render(job, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "Submitted operation %s (status=%s)\n", job.ID, job.Status)
				return err
			})
		},
	}

	workerCmd := &console.Command{
		Name:    "worker",
		Summary: "Reconcile uncertain crash state and process queued operations with bounded concurrency",
		Flags: []console.FlagSpec{
			{Name: "workers", Type: console.TypeInt, Default: "2", Description: "Bounded worker concurrency"},
			{Name: "drain", Type: console.TypeBool, Default: "true", Negatable: true, Description: "Exit cleanly once all due operations complete"},
			{Name: "timeout", Type: console.TypeDuration, Default: "10s", Description: "Maximum worker runtime"},
		},
		Handler: func(c *console.CommandContext) error {
			rt, err := ops.Open(c.Context(), ops.Options{
				StateDir:   c.String("state-dir"),
				MaxWorkers: c.Int("workers"),
			})
			if err != nil {
				return mapActionableError(err)
			}
			defer func() { _ = rt.Shutdown(context.Background()) }()

			runCtx, cancel := context.WithTimeout(c.Context(), c.Duration("timeout"))
			defer cancel()

			reconciled, err := rt.StartWorkers(runCtx)
			if err != nil {
				return mapActionableError(err)
			}
			if c.Bool("drain") {
				deadline := time.Now().Add(c.Duration("timeout"))
				for time.Now().Before(deadline) {
					stats := rt.Queue.Stats()
					if stats.Pending == 0 && stats.Running == 0 {
						break
					}
					select {
					case <-runCtx.Done():
						break
					case <-time.After(20 * time.Millisecond):
					}
				}
			} else {
				<-runCtx.Done()
			}
			stats := rt.Queue.Stats()
			out := map[string]any{
				"reconciled": reconciled,
				"completed":  stats.Completed,
				"failed":     stats.Failed,
				"pending":    stats.Pending,
			}
			return c.Render(out, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "Worker drained: reconciled=%d completed=%d failed=%d pending=%d\n",
					reconciled, stats.Completed, stats.Failed, stats.Pending)
				return err
			})
		},
	}

	statusCmd := &console.Command{
		Name:    "status",
		Summary: "Inspect operation progress, step checkpoints, and final artifact digest",
		Flags: []console.FlagSpec{
			{Name: "id", Type: console.TypeString, Required: true, Description: "Operation job ID"},
		},
		Handler: func(c *console.CommandContext) error {
			rt, err := openRuntime(c)
			if err != nil {
				return err
			}
			defer func() { _ = rt.Shutdown(context.Background()) }()

			job, opRec, err := rt.Status(c.Context(), c.String("tenant"), c.String("actor"), c.String("id"))
			if err != nil {
				return mapActionableError(err)
			}
			out := map[string]any{
				"job":    job,
				"result": opRec,
			}
			return c.Render(out, func(w io.Writer) error {
				sha := ""
				if opRec != nil {
					sha = opRec.ArtifactSHA256
				}
				_, err := fmt.Fprintf(w, "Operation %s: status=%s progress=%d%% sha256=%s\n", job.ID, job.Status, job.Progress, sha)
				return err
			})
		},
	}

	cancelCmd := &console.Command{
		Name:    "cancel",
		Summary: "Request cooperative cancellation of a queued or running operation",
		Flags: []console.FlagSpec{
			{Name: "id", Type: console.TypeString, Required: true, Description: "Operation job ID"},
			{Name: "reason", Type: console.TypeString, Default: "cancelled by operator", Description: "Audit cancellation reason"},
		},
		Handler: func(c *console.CommandContext) error {
			rt, err := openRuntime(c)
			if err != nil {
				return err
			}
			defer func() { _ = rt.Shutdown(context.Background()) }()

			if err := rt.Cancel(c.Context(), c.String("tenant"), c.String("actor"), c.String("id"), c.String("reason")); err != nil {
				return mapActionableError(err)
			}
			out := map[string]any{"cancelled": true, "id": c.String("id")}
			return c.Render(out, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "Cancelled operation %s\n", c.String("id"))
				return err
			})
		},
	}

	reconcileCmd := &console.Command{
		Name:    "reconcile",
		Summary: "Reconcile any StatusUncertain operations interrupted during an external effect",
		Handler: func(c *console.CommandContext) error {
			rt, err := openRuntime(c)
			if err != nil {
				return err
			}
			defer func() { _ = rt.Shutdown(context.Background()) }()

			count, err := rt.Reconcile(c.Context())
			if err != nil {
				return mapActionableError(err)
			}
			out := map[string]any{"reconciled": count}
			return c.Render(out, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "Reconciled %d uncertain operation(s)\n", count)
				return err
			})
		},
	}

	backupCmd := &console.Command{
		Name:    "backup",
		Summary: "Capture and verify an online consistent backup of the operations store",
		Flags: []console.FlagSpec{
			{Name: "out", Type: console.TypeString, Required: true, Description: "Destination backup file path"},
		},
		Handler: func(c *console.CommandContext) error {
			rt, err := openRuntime(c)
			if err != nil {
				return err
			}
			defer func() { _ = rt.Shutdown(context.Background()) }()

			if err := rt.Access.Authorize(c.Context(), access.Request{
				Subject:  access.Subject{ID: c.String("actor"), TenantID: c.String("tenant")},
				Action:   "ops:backup",
				Resource: access.Resource{Type: "store", ID: "operations", TenantID: c.String("tenant")},
			}); err != nil {
				return mapActionableError(err)
			}
			mf, err := rt.DB.Backup(c.Context(), c.String("out"))
			if err != nil {
				return mapActionableError(err)
			}
			return c.Render(mf, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "Backup verified: %s (sha256=%s)\n", c.String("out"), mf.SnapshotSHA256)
				return err
			})
		},
	}

	root.Subcommands = []*console.Command{
		initCmd,
		submitCmd,
		workerCmd,
		statusCmd,
		cancelCmd,
		reconcileCmd,
		backupCmd,
	}
	return console.NewApp(root), nil
}

// Run executes the standalone rawx-ops CLI and returns an actionable OS exit code.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	app, err := BuildApp()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawx-ops bootstrap error: %v\n", err)
		return 1
	}
	res := app.Execute(ctx, console.RunRequest{
		Args:               args,
		Stdout:             stdout,
		Stderr:             stderr,
		NonInteractive:     true,
		JSONErrorsToStdout: true,
	})
	return res.ExitCode
}

func openRuntime(c *console.CommandContext) (*ops.Runtime, error) {
	rt, err := ops.Open(c.Context(), ops.Options{
		StateDir: strings.TrimSpace(c.String("state-dir")),
	})
	if err != nil {
		return nil, mapActionableError(err)
	}
	return rt, nil
}

func mapActionableError(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, access.ErrAccessDenied), errors.Is(err, access.ErrTenantMismatch), errors.Is(err, queue.ErrTenantAccessDenied):
		return console.NewExecutionError("ERR_FORBIDDEN", 3, "permission denied for tenant operation", map[string]any{
			"remediation": "run `rawx-ops init --tenant <tenant> --actor <actor>` or supply an authorized --actor",
		}, err)
	case errors.Is(err, store.ErrStoreLocked), errors.Is(err, pm.ErrStateDirLocked):
		return console.NewExecutionError("ERR_STATE_LOCKED", 4, "state directory is currently locked by another active worker", map[string]any{
			"remediation": "stop the active worker holding the exclusive lock before opening the same --state-dir",
		}, err)
	case errors.Is(err, queue.ErrTenantQuotaExceeded):
		return console.NewExecutionError("ERR_QUOTA_EXCEEDED", 5, "tenant pending operation quota exceeded", map[string]any{
			"remediation": "drain pending jobs with `rawx-ops worker` before submitting more work",
		}, err)
	case errors.Is(err, queue.ErrJobNotFound):
		return console.NewExecutionError("ERR_NOT_FOUND", 6, "operation ID not found in tenant scope", nil, err)
	default:
		return console.NewExecutionError("ERR_EXECUTION_FAILED", 1, err.Error(), nil, err)
	}
}
