package mvc_test

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/console"
	"github.com/ericsonweah/rawgo/primitives/event"
)

func TestMVCConsoleIntegrationAndLazyKernel(t *testing.T) {
	ctx := context.Background()

	// 1. Verify NewLazyConsoleKernel does NOT invoke factory during --help, --version, completion, or __complete!
	var factoryCalls atomic.Int32
	lazyCLI := mvc.NewLazyConsoleKernel("opsboard-cli", "1.0.0", func(_ context.Context) (*mvc.App, error) {
		factoryCalls.Add(1)
		cfg := config.New()
		cfg.Set("APP_NAME", "OpsBoardCLI")
		cfg.Set("APP_SECRET", "opsboard-cli-secret-key-2026")
		cfg.Set("DATA_DIR", t.TempDir())
		return mvc.New(mvc.Options{Config: cfg})
	})

	var out, errBuf bytes.Buffer
	// Help
	resHelp := lazyCLI.Execute(ctx, console.RunRequest{
		Args:   []string{"operations", "run", "--help"},
		Stdout: &out,
		Stderr: &errBuf,
	})
	if resHelp.ExitCode != console.ExitOK || !resHelp.HelpRendered {
		t.Fatalf("expected lazy help to succeed, got exit=%d err=%v", resHelp.ExitCode, resHelp.Err)
	}
	// Version
	resVer := lazyCLI.Execute(ctx, console.RunRequest{
		Args:   []string{"--version"},
		Stdout: &out,
		Stderr: &errBuf,
	})
	if resVer.ExitCode != console.ExitOK || !resVer.VersionRendered {
		t.Fatalf("expected lazy version to succeed, got exit=%d err=%v", resVer.ExitCode, resVer.Err)
	}
	// Completion script
	resComp := lazyCLI.Execute(ctx, console.RunRequest{
		Args:   []string{"completion", "bash"},
		Stdout: &out,
		Stderr: &errBuf,
	})
	if resComp.ExitCode != console.ExitOK || !resComp.CompletionRendered {
		t.Fatalf("expected lazy completion script to succeed, got exit=%d err=%v", resComp.ExitCode, resComp.Err)
	}
	// __complete query
	resQuery := lazyCLI.Execute(ctx, console.RunRequest{
		Args:   []string{"__complete", "--", "op"},
		Stdout: &out,
		Stderr: &errBuf,
	})
	if resQuery.ExitCode != console.ExitOK || !resQuery.CompletionRendered {
		t.Fatalf("expected lazy __complete query to succeed, got exit=%d err=%v", resQuery.ExitCode, resQuery.Err)
	}
	if factoryCalls.Load() != 0 {
		t.Fatalf("expected 0 MVC factory calls during help/version/completion, got %d", factoryCalls.Load())
	}

	// Executing an actual operational command ("config inspect --format=json") initializes MVC once and cleans it up!
	out.Reset()
	errBuf.Reset()
	resInspect := lazyCLI.Execute(ctx, console.RunRequest{
		Args:   []string{"config", "inspect", "--format=json"},
		Stdout: &out,
		Stderr: &errBuf,
	})
	if resInspect.ExitCode != console.ExitOK {
		t.Fatalf("config inspect failed: exit=%d err=%v stderr=%s", resInspect.ExitCode, resInspect.Err, errBuf.String())
	}
	if factoryCalls.Load() != 1 {
		t.Fatalf("expected 1 MVC factory call for config inspect, got %d", factoryCalls.Load())
	}
	if strings.Contains(out.String(), "opsboard-cli-secret-key-2026") || !strings.Contains(out.String(), console.RedactedPlaceholder) {
		t.Fatalf("config inspect leaked APP_SECRET: %s", out.String())
	}

	// 2. Direct app.Console and RegisterOperationAsConsoleCommand sharing business logic with HTTP/Queue
	cfg := config.New()
	cfg.Set("APP_NAME", "DirectConsoleApp")
	cfg.Set("APP_SECRET", "direct-console-app-secret-2026")
	cfg.Set("DATA_DIR", t.TempDir())
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer app.Shutdown(ctx)

	var consoleEvents atomic.Int32
	app.Events.Subscribe("console.*", func(_ context.Context, _ event.Event) error {
		consoleEvents.Add(1)
		return nil
	})

	app.RegisterOperation("incident.open", func(_ context.Context, _ *mvc.App, input map[string]any) (any, error) {
		return map[string]any{
			"id":       "INC-404",
			"title":    input["title"],
			"severity": input["severity"],
			"status":   "open",
		}, nil
	})

	err = app.RegisterOperationAsConsoleCommand(
		"open-incident",
		"Open a new incident via shared MVC business operation",
		"incident.open",
		console.FlagSpec{Name: "title", Short: 't', Type: console.TypeString, Required: true, Description: "Incident title"},
		console.FlagSpec{Name: "severity", Short: 's', Type: console.TypeString, Default: "high", Choices: []string{"low", "medium", "high", "critical"}},
	)
	if err != nil {
		t.Fatalf("RegisterOperationAsConsoleCommand: %v", err)
	}

	out.Reset()
	errBuf.Reset()
	resOp := app.ExecuteConsole(ctx, console.RunRequest{
		Args:   []string{"open-incident", "--title", "Database failover", "--severity=critical", "--format=json"},
		Stdout: &out,
		Stderr: &errBuf,
	})
	if resOp.ExitCode != console.ExitOK {
		t.Fatalf("ExecuteConsole(open-incident) failed: exit=%d err=%v stderr=%s", resOp.ExitCode, resOp.Err, errBuf.String())
	}
	var env console.ResponseEnvelope
	if err := json.Unmarshal(out.Bytes(), &env); err != nil {
		t.Fatalf("invalid JSON response: %v", err)
	}
	data := env.Data.(map[string]any)
	if data["id"] != "INC-404" || data["title"] != "Database failover" || data["severity"] != "critical" {
		t.Fatalf("unexpected operation payload: %+v", data)
	}
	if consoleEvents.Load() != 1 {
		t.Fatalf("expected 1 console.executed event, got %d", consoleEvents.Load())
	}
}
