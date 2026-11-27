package console_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/console"
)

func FuzzParseAndExecute(f *testing.F) {
	seeds := []string{
		"users|create|alice|--role=admin",
		"--format=json|users|create|bob|--quota|-5",
		"users|create|--|-alice|--help",
		"--help",
		"help|users|create",
		"-vt|org|users|create|carol",
		"--unknown|--help",
		"__complete|--|users|create|--role|",
		"bad\x1b[31m|--format=ndjson",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	app, _ := buildSampleApp(console.AppConfig{AllowShortBundles: true})

	f.Fuzz(func(t *testing.T, raw string) {
		var args []string
		if raw != "" {
			args = strings.Split(raw, "|")
		}
		var out, errBuf bytes.Buffer
		res := app.Execute(context.Background(), console.RunRequest{
			Args:   args,
			Stdout: &out,
			Stderr: &errBuf,
		})
		if res.ExitCode < 0 || res.ExitCode > 255 {
			t.Fatalf("invalid exit code %d for args %q", res.ExitCode, args)
		}
		if strings.Contains(out.String(), "super-secret-default-token") || strings.Contains(errBuf.String(), "super-secret-default-token") {
			t.Fatalf("sensitive default token leaked for args %q", args)
		}
	})
}

func FuzzCompletionAndSanitize(f *testing.F) {
	f.Add("users|create|--ro", "untrusted\x1b[31m\n\ttext")
	f.Add("__complete|--|--", "line1\r\nline2\x07")

	app, _ := buildSampleApp()
	f.Fuzz(func(t *testing.T, rawWords, untrusted string) {
		words := strings.Split(rawWords, "|")
		cands, _ := app.Complete(context.Background(), words)
		for _, c := range cands {
			if strings.ContainsAny(c.Value, "\n\r\t\x1b\x00") {
				t.Fatalf("unsanitized completion value: %q", c.Value)
			}
			if strings.ContainsAny(c.Description, "\n\r\t\x1b\x00") {
				t.Fatalf("unsanitized completion description: %q", c.Description)
			}
		}
		clean := console.SanitizeSingleLine(untrusted)
		if strings.ContainsAny(clean, "\n\r\t\x1b\x00\x07") {
			t.Fatalf("SanitizeSingleLine failed on %q -> %q", untrusted, clean)
		}
	})
}

func buildLargeCommandTreeApp(groupCount, cmdsPerGroup int) *console.App {
	root := console.NewCommand("largecli", "Large command tree benchmark fixture")
	root.PersistentStringFlag("env", 'e', "prod", "Deployment environment")
	root.PersistentBoolFlag("verbose", 'v', false, "Verbose output")

	for g := 0; g < groupCount; g++ {
		grp := console.NewCommand(fmt.Sprintf("group-%02d", g), fmt.Sprintf("Command group %d", g))
		grp.Aliases = []string{fmt.Sprintf("g%d", g)}
		for c := 0; c < cmdsPerGroup; c++ {
			cmd := console.NewCommand(fmt.Sprintf("action-%02d", c), fmt.Sprintf("Execute action %d in group %d", c, g))
			cmd.StringFlag("target", 't', "default", "Target resource")
			cmd.IntFlag("replicas", 'r', 3, "Replica count")
			cmd.AddArg(console.ArgSpec{Name: "item", Type: console.TypeString, Required: true})
			cmd.Handler = func(ctx *console.CommandContext) error {
				return ctx.Render(map[string]any{
					"item":     ctx.ArgString("item"),
					"replicas": ctx.Int("replicas"),
				}, func(w io.Writer) error {
					_, err := io.WriteString(w, "ok\n")
					return err
				})
			}
			grp.AddCommand(cmd)
		}
		root.AddCommand(grp)
	}
	return console.NewApp(root)
}

func BenchmarkSmallTreeParseAndDispatchText(b *testing.B) {
	app, _ := buildSampleApp()
	args := []string{"--tenant=acme", "users", "create", "alice", "engineering", "--role=admin", "--quota=25"}
	req := console.RunRequest{
		Args:   args,
		Stdout: io.Discard,
		Stderr: io.Discard,
	}
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res := app.Execute(ctx, req)
		if res.ExitCode != console.ExitOK {
			b.Fatalf("unexpected exit %d", res.ExitCode)
		}
	}
}

func BenchmarkLargeTreeParseAndDispatchJSON(b *testing.B) {
	// 10 groups * 10 commands = 100 leaf commands
	app := buildLargeCommandTreeApp(10, 10)
	args := []string{"--env=staging", "group-09", "action-09", "svc-web", "--replicas=5", "--format=json"}
	req := console.RunRequest{
		Args:   args,
		Stdout: io.Discard,
		Stderr: io.Discard,
	}
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res := app.Execute(ctx, req)
		if res.ExitCode != console.ExitOK {
			b.Fatalf("unexpected exit %d", res.ExitCode)
		}
	}
}

func BenchmarkHelpGeneration(b *testing.B) {
	app, _ := buildSampleApp()
	req := console.RunRequest{
		Args:   []string{"users", "create", "--help"},
		Stdout: io.Discard,
		Stderr: io.Discard,
	}
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res := app.Execute(ctx, req)
		if res.ExitCode != console.ExitOK {
			b.Fatalf("unexpected exit %d", res.ExitCode)
		}
	}
}

func BenchmarkShellCompletionQuery(b *testing.B) {
	app := buildLargeCommandTreeApp(10, 10)
	words := []string{"group-05", "action-0"}
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cands, _ := app.Complete(ctx, words)
		if len(cands) == 0 {
			b.Fatal("expected candidates")
		}
	}
}

func BenchmarkColdSubprocessExecution(b *testing.B) {
	exe, err := os.Executable()
	if err != nil {
		b.Fatalf("os.Executable: %v", err)
	}
	env := append(os.Environ(),
		"RAWGO_CONSOLE_SUBPROC_HELPER=1",
		"RAWGO_CONSOLE_SUBPROC_ARGS=users|create|alice|--format=json",
	)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cmd := exec.Command(exe, "-test.run=^TestConsoleSubprocessHelper$")
		cmd.Env = env
		if err := cmd.Run(); err != nil {
			b.Fatalf("subprocess failed: %v", err)
		}
	}
}
