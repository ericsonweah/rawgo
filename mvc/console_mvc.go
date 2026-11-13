package mvc

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"strings"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/console"
	"github.com/ericsonweah/rawgo/primitives/event"
)

// RegisteredOperations returns a sorted list of all reusable business operation names registered on app.
func (app *App) RegisteredOperations() []string {
	app.operationsMu.RLock()
	defer app.operationsMu.RUnlock()
	names := make([]string, 0, len(app.operations))
	for k := range app.operations {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

func sanitizeCLIAppName(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return "rawgo-app"
	}
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else if r == ' ' || r == '.' {
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" || strings.HasPrefix(out, "-") {
		return "rawgo-app"
	}
	return out
}

func (app *App) configureConsoleIntegration() error {
	cliName := sanitizeCLIAppName(app.Config.String("APP_NAME", "rawgo-app"))
	root := buildMVCConsoleCommandTree(cliName, "0.1.0", func(_ *console.CommandContext) (*App, error) {
		return app, nil
	})
	app.Console = console.NewApp(root, console.AppConfig{
		AllowShortBundles: true,
	})
	return app.Console.Validate()
}

// RegisterConsoleCommand adds one or more commands to app.Console and validates the updated tree.
func (app *App) RegisterConsoleCommand(cmds ...*console.Command) error {
	app.Console.AddCommand(cmds...)
	return app.Console.Validate()
}

// RegisterOperationAsConsoleCommand exposes a registered reusable MVC business operation (OperationFunc)
// directly as a CLI command on app.Console so HTTP, Queue, WS, TCP, UDP, and CLI share one implementation.
func (app *App) RegisterOperationAsConsoleCommand(cmdName, summary, opName string, flags ...console.FlagSpec) error {
	cmd := console.NewCommand(cmdName, summary)
	for _, fl := range flags {
		cmd.AddFlag(fl)
	}
	cmd.AddFlag(console.FlagSpec{
		Name:        "input",
		Short:       'i',
		Type:        console.TypeKeyValue,
		Repeatable:  true,
		Description: "Additional key=value operation inputs",
	})
	cmd.Handler = func(c *console.CommandContext) error {
		in := make(map[string]any)
		for _, fl := range flags {
			if v, ok := c.Value(fl.Name); ok {
				in[fl.Name] = v
			}
		}
		for k, v := range c.KeyValue("input") {
			in[k] = v
		}
		out, err := app.ExecuteOperation(c.Context(), opName, in)
		if err != nil {
			return err
		}
		return c.Render(out, func(w io.Writer) error {
			_, wErr := fmt.Fprintf(w, "%v\n", out)
			return wErr
		})
	}
	return app.RegisterConsoleCommand(cmd)
}

// ExecuteConsole executes a command on app.Console and emits MVC telemetry events and metrics
// for non-help, non-completion command executions.
func (app *App) ExecuteConsole(ctx context.Context, req console.RunRequest) console.Result {
	res := app.Console.Execute(ctx, req)
	if !res.HelpRendered && !res.VersionRendered && !res.CompletionRendered {
		app.Metrics.Counter("rawgo_console_commands_total").Inc()
		cmdStr := strings.Join(res.CommandPath, " ")
		if res.Err != nil {
			app.Metrics.Counter("rawgo_console_errors_total").Inc()
			app.Logger.WarnContext(ctx, "mvc console command failed",
				slog.String("command", cmdStr),
				slog.Int("exit_code", res.ExitCode),
				slog.String("error", res.Err.Error()),
			)
			_ = app.Events.Publish(ctx, event.Event{
				Name:   "console.failed",
				Source: "console",
				Payload: map[string]any{
					"command":   cmdStr,
					"exit_code": res.ExitCode,
					"error":     res.Err.Error(),
				},
			})
		} else {
			_ = app.Events.Publish(ctx, event.Event{
				Name:   "console.executed",
				Source: "console",
				Payload: map[string]any{
					"command":   cmdStr,
					"exit_code": res.ExitCode,
					"format":    string(res.Format),
				},
			})
		}
	}
	return res
}

// NewLazyConsoleKernel builds a standalone *console.App that defers constructing and shutting down
// the *mvc.App until a command handler actually executes.
//
// As a result, `--help`, `--version`, `completion <shell>`, and `__complete` remain 100% lightweight
// and never open databases, run migrations, or start background workers.
func NewLazyConsoleKernel(
	programName, version string,
	factory func(ctx context.Context) (*App, error),
	customizers ...func(root *console.Command, resolveApp func(*console.CommandContext) (*App, error)),
) *console.App {
	var stateMu sync.Mutex
	invApps := make(map[*console.CommandContext]*App)

	resolveApp := func(c *console.CommandContext) (*App, error) {
		stateMu.Lock()
		if existing, ok := invApps[c]; ok {
			stateMu.Unlock()
			return existing, nil
		}
		stateMu.Unlock()

		created, err := factory(c.Context())
		if err != nil {
			return nil, err
		}
		stateMu.Lock()
		invApps[c] = created
		stateMu.Unlock()

		c.OnCleanup(func(cleanCtx context.Context) error {
			stateMu.Lock()
			delete(invApps, c)
			stateMu.Unlock()
			return created.Shutdown(cleanCtx)
		})
		return created, nil
	}

	root := buildMVCConsoleCommandTree(programName, version, resolveApp)
	for _, fn := range customizers {
		if fn != nil {
			fn(root, resolveApp)
		}
	}
	return console.NewApp(root, console.AppConfig{
		AllowShortBundles: true,
	})
}

func buildMVCConsoleCommandTree(cliName, version string, resolveApp func(*console.CommandContext) (*App, error)) *console.Command {
	root := console.NewCommand(cliName, "RawGo MVC Application Console")
	root.Version = version

	// 1. `routes` — inspect registered MVC HTTP routes
	routesCmd := console.NewCommand("routes", "List all registered MVC HTTP routes")
	routesCmd.Handler = func(c *console.CommandContext) error {
		a, err := resolveApp(c)
		if err != nil {
			return err
		}
		routes := a.Router.Routes()
		return c.Render(routes, func(w io.Writer) error {
			for _, rt := range routes {
				name := rt.Name
				if name == "" {
					name = "-"
				}
				if _, err := fmt.Fprintf(w, "%-8s %-30s %s\n", rt.Method, rt.Pattern, name); err != nil {
					return err
				}
			}
			return nil
		})
	}

	// 2. `config inspect` — inspect redacted MVC configuration snapshot
	configCmd := console.NewCommand("config", "Inspect MVC configuration")
	configInspect := console.NewCommand("inspect", "Emit redacted configuration snapshot")
	configInspect.Handler = func(c *console.CommandContext) error {
		a, err := resolveApp(c)
		if err != nil {
			return err
		}
		snap := a.Config.RedactedSnapshot()
		return c.Render(snap, func(w io.Writer) error {
			keys := make([]string, 0, len(snap))
			for k := range snap {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				if _, err := fmt.Fprintf(w, "%s=%v\n", k, snap[k]); err != nil {
					return err
				}
			}
			return nil
		})
	}
	configCmd.AddCommand(configInspect)

	// 3. `operations` (`ops`) — list and run reusable MVC business operations
	opsCmd := console.NewCommand("operations", "List and execute reusable MVC business operations")
	opsCmd.Aliases = []string{"ops"}

	opsList := console.NewCommand("list", "List registered business operations")
	opsList.Aliases = []string{"ls"}
	opsList.Handler = func(c *console.CommandContext) error {
		a, err := resolveApp(c)
		if err != nil {
			return err
		}
		ops := a.RegisteredOperations()
		return c.Render(ops, func(w io.Writer) error {
			for _, name := range ops {
				if _, err := fmt.Fprintln(w, name); err != nil {
					return err
				}
			}
			return nil
		})
	}

	opsRun := console.NewCommand("run", "Execute a registered MVC business operation by name")
	opsRun.AddFlag(console.FlagSpec{
		Name:        "input",
		Short:       'i',
		Type:        console.TypeKeyValue,
		Repeatable:  true,
		Description: "Operation input key=value pairs",
	})
	opsRun.AddArg(console.ArgSpec{
		Name:        "operation",
		Type:        console.TypeString,
		Required:    true,
		Description: "Registered operation name (e.g. pm.list, monitor.snapshot)",
	})
	opsRun.Handler = func(c *console.CommandContext) error {
		a, err := resolveApp(c)
		if err != nil {
			return err
		}
		opName := c.ArgString("operation")
		rawKV := c.KeyValue("input")
		input := make(map[string]any, len(rawKV))
		for k, v := range rawKV {
			input[k] = v
		}
		out, err := a.ExecuteOperation(c.Context(), opName, input)
		if err != nil {
			return err
		}
		return c.Render(out, func(w io.Writer) error {
			_, wErr := fmt.Fprintf(w, "%v\n", out)
			return wErr
		})
	}
	opsCmd.AddCommand(opsList, opsRun)

	// 4. `pm list` — inspect managed companion processes via reusable operation "pm.list"
	pmCmd := console.NewCommand("pm", "Inspect managed companion OS processes")
	pmList := console.NewCommand("list", "List managed process statuses")
	pmList.Handler = func(c *console.CommandContext) error {
		a, err := resolveApp(c)
		if err != nil {
			return err
		}
		out, err := a.ExecuteOperation(c.Context(), "pm.list", nil)
		if err != nil {
			return err
		}
		return c.Render(out, func(w io.Writer) error {
			_, wErr := fmt.Fprintf(w, "%v\n", out)
			return wErr
		})
	}
	pmCmd.AddCommand(pmList)

	root.AddCommand(routesCmd, configCmd, opsCmd, pmCmd)
	return root
}
