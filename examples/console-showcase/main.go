// Command console-showcase demonstrates standalone usage of rawgo-console
// (github.com/ericsonweah/rawgo/primitives/console) in an ordinary Go application without MVC.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ericsonweah/rawgo/primitives/console"
)

// ReleaseRecord is a domain record managed by the reusable ReleaseCatalogService.
type ReleaseRecord struct {
	Tenant    string            `json:"tenant"`
	Version   string            `json:"version"`
	Region    string            `json:"region"`
	Channel   string            `json:"channel"`
	Replicas  int               `json:"replicas"`
	Targets   []string          `json:"targets,omitempty"`
	Tags      []string          `json:"tags,omitempty"`
	Labels    map[string]string `json:"labels,omitempty"`
	CreatedAt string            `json:"created_at"`
}

// CreateReleaseInput is the transport-independent domain input struct reusable across
// CLI commands, HTTP handlers, background jobs, and unit tests.
type CreateReleaseInput struct {
	Tenant   string
	Version  string
	Region   string
	Channel  string
	Replicas int
	Targets  []string
	Tags     []string
	Labels   map[string]string
}

// ReleaseCatalogService implements pure domain business logic with zero CLI coupling.
type ReleaseCatalogService struct {
	mu       sync.RWMutex
	releases []ReleaseRecord
	locks    int
}

// NewReleaseCatalogService constructs an in-memory ReleaseCatalogService.
func NewReleaseCatalogService() *ReleaseCatalogService {
	return &ReleaseCatalogService{}
}

// AcquireSessionLock simulates acquiring a scoped resource that must be released by cleanup hooks.
func (s *ReleaseCatalogService) AcquireSessionLock() func() {
	s.mu.Lock()
	s.locks++
	s.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			s.locks--
			s.mu.Unlock()
		})
	}
}

// ActiveLocks returns the number of currently held session locks (should be 0 after command cleanup).
func (s *ReleaseCatalogService) ActiveLocks() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.locks
}

// CreateRelease validates and records a new release in the domain catalog.
func (s *ReleaseCatalogService) CreateRelease(ctx context.Context, in CreateReleaseInput) (ReleaseRecord, error) {
	if err := ctx.Err(); err != nil {
		return ReleaseRecord{}, err
	}
	if !strings.HasPrefix(in.Version, "v") {
		return ReleaseRecord{}, errors.New("version must start with 'v' (e.g. v1.4.0)")
	}
	if in.Replicas < 1 || in.Replicas > 100 {
		return ReleaseRecord{}, errors.New("replicas must be between 1 and 100")
	}
	rec := ReleaseRecord{
		Tenant:    in.Tenant,
		Version:   in.Version,
		Region:    in.Region,
		Channel:   in.Channel,
		Replicas:  in.Replicas,
		Targets:   append([]string(nil), in.Targets...),
		Tags:      append([]string(nil), in.Tags...),
		Labels:    in.Labels,
		CreatedAt: "2026-11-05T00:00:00Z",
	}
	s.mu.Lock()
	s.releases = append(s.releases, rec)
	s.mu.Unlock()
	return rec, nil
}

// ListReleases returns all releases for the given tenant (or all tenants if tenant == "").
func (s *ReleaseCatalogService) ListReleases(ctx context.Context, tenant string) ([]ReleaseRecord, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []ReleaseRecord
	for _, r := range s.releases {
		if tenant == "" || r.Tenant == tenant {
			out = append(out, r)
		}
	}
	return out, nil
}

// NewReleaseCLI builds a standalone console.App wired to svc.
func NewReleaseCLI(svc *ReleaseCatalogService) *console.App {
	root := console.NewCommand("relctl", "Standalone zero-dependency release orchestration CLI")
	root.Version = "0.1.0"
	root.Description = "Demonstrates nested commands, typed flags/arguments, validation, JSON/NDJSON output, LIFO cleanup, and shell completion."
	root.AddFlag(console.FlagSpec{
		Name:        "tenant",
		Short:       't',
		Type:        console.TypeString,
		Default:     "org-main",
		EnvVar:      "RELCTL_TENANT",
		Persistent:  true,
		Description: "Target tenant organization",
	})
	root.AddFlag(console.FlagSpec{
		Name:        "signing-token",
		Type:        console.TypeString,
		Default:     "default-signing-secret-xyz",
		EnvVar:      "RELCTL_SIGNING_TOKEN",
		Sensitive:   true,
		Persistent:  true,
		Description: "Release artifact signing token (redacted in help and diagnostics)",
	})

	releasesCmd := console.NewCommand("releases", "Manage application releases")
	releasesCmd.Aliases = []string{"rel", "release"}

	// 1. `relctl releases create <version> [region] [targets...]`
	createCmd := console.NewCommand("create", "Register and roll out a new release")
	createCmd.Aliases = []string{"add", "deploy"}
	createCmd.Examples = []console.Example{
		{
			Description: "Deploy v1.4.0 to us-east in structured JSON mode",
			Command:     "relctl --tenant=acme releases create v1.4.0 us-east edge-1 edge-2 --channel=stable --replicas=4 --format=json",
		},
	}
	createCmd.AddFlag(console.FlagSpec{
		Name:        "channel",
		Short:       'c',
		Type:        console.TypeString,
		Default:     "stable",
		Choices:     []string{"canary", "beta", "stable"},
		Description: "Release channel",
	})
	createCmd.AddFlag(console.FlagSpec{
		Name:        "replicas",
		Short:       'r',
		Type:        console.TypeInt,
		Default:     "2",
		Description: "Target replica count",
	})
	createCmd.AddFlag(console.FlagSpec{
		Name:        "tags",
		Type:        console.TypeStringSlice,
		Repeatable:  true,
		CSV:         true,
		Description: "Release metadata tags",
	})
	createCmd.AddFlag(console.FlagSpec{
		Name:        "labels",
		Type:        console.TypeKeyValue,
		Repeatable:  true,
		Description: "Key=Value release labels",
	})
	createCmd.AddArg(console.ArgSpec{
		Name:        "version",
		Type:        console.TypeString,
		Required:    true,
		Description: "Semantic release version (must start with 'v')",
	})
	createCmd.AddArg(console.ArgSpec{
		Name:        "region",
		Type:        console.TypeString,
		Required:    false,
		Default:     "us-east",
		Choices:     []string{"us-east", "us-west", "eu-central", "ap-south"},
		Description: "Target deployment region",
	})
	createCmd.AddArg(console.ArgSpec{
		Name:        "targets",
		Type:        console.TypeString,
		Required:    false,
		Variadic:    true,
		Description: "Optional edge target clusters",
		Completer: func(_ context.Context, _ console.CompletionRequest) ([]console.CompletionCandidate, error) {
			return []console.CompletionCandidate{
				{Value: "edge-1", Description: "Primary Edge Cluster"},
				{Value: "edge-2", Description: "Secondary Edge Cluster"},
				{Value: "core-db", Description: "Core Stateful Cluster"},
			}, nil
		},
	})
	createCmd.PreRun = func(c *console.CommandContext) error {
		unlock := svc.AcquireSessionLock()
		c.OnCleanup(func(_ context.Context) error {
			unlock()
			return nil
		})
		return nil
	}
	createCmd.Handler = func(c *console.CommandContext) error {
		rec, err := svc.CreateRelease(c.Context(), CreateReleaseInput{
			Tenant:   c.String("tenant"),
			Version:  c.ArgString("version"),
			Region:   c.ArgString("region"),
			Channel:  c.String("channel"),
			Replicas: c.Int("replicas"),
			Targets:  c.ArgStringSlice("targets"),
			Tags:     c.StringSlice("tags"),
			Labels:   c.KeyValue("labels"),
		})
		if err != nil {
			return console.NewUsageError(
				console.CodeValidationFailed,
				console.ErrValidationFailed,
				strings.Join(c.CommandPath(), " "),
				err.Error(),
				"pass a semantic version starting with 'v' and replicas in 1..100",
				nil,
				err,
			)
		}
		return c.Render(rec, func(w io.Writer) error {
			_, wErr := fmt.Fprintf(w, "deployed %s to %s (%s, replicas=%d, tenant=%s)\n",
				rec.Version, rec.Region, rec.Channel, rec.Replicas, rec.Tenant)
			return wErr
		})
	}

	// 2. `relctl releases list`
	listCmd := console.NewCommand("list", "List registered releases for the active tenant")
	listCmd.Aliases = []string{"ls"}
	listCmd.Handler = func(c *console.CommandContext) error {
		items, err := svc.ListReleases(c.Context(), c.String("tenant"))
		if err != nil {
			return err
		}
		return c.Render(items, func(w io.Writer) error {
			for _, item := range items {
				if _, err := fmt.Fprintf(w, "%s\t%s\t%s\treplicas=%d\n", item.Version, item.Region, item.Channel, item.Replicas); err != nil {
					return err
				}
			}
			return nil
		})
	}

	// 3. `relctl releases stream` (NDJSON streaming output)
	streamCmd := console.NewCommand("stream", "Stream release audit records in NDJSON or text mode")
	streamCmd.Handler = func(c *console.CommandContext) error {
		items, err := svc.ListReleases(c.Context(), c.String("tenant"))
		if err != nil {
			return err
		}
		for _, item := range items {
			if err := c.EmitRecord(item); err != nil {
				return err
			}
		}
		return nil
	}

	// 4. `relctl releases rollback <version>` (explicit confirmation prompt unless --yes is set)
	rollbackCmd := console.NewCommand("rollback", "Roll back to a previous release version")
	rollbackCmd.BoolFlag("yes", 'y', false, "Skip interactive confirmation prompt")
	rollbackCmd.AddArg(console.ArgSpec{Name: "version", Type: console.TypeString, Required: true, Description: "Target rollback version"})
	rollbackCmd.Handler = func(c *console.CommandContext) error {
		ver := c.ArgString("version")
		if !c.Bool("yes") {
			confirmed, err := c.PromptConfirm(fmt.Sprintf("Roll back tenant %s to %s?", c.String("tenant"), ver), false)
			if err != nil {
				return err
			}
			if !confirmed {
				return c.Render(map[string]any{"status": "aborted", "version": ver}, func(w io.Writer) error {
					_, err := io.WriteString(w, "rollback aborted\n")
					return err
				})
			}
		}
		return c.Render(map[string]any{"status": "rolled_back", "version": ver, "tenant": c.String("tenant")}, func(w io.Writer) error {
			_, err := fmt.Fprintf(w, "rolled back %s to %s\n", c.String("tenant"), ver)
			return err
		})
	}

	releasesCmd.AddCommand(createCmd, listCmd, streamCmd, rollbackCmd)
	root.AddCommand(releasesCmd)

	return console.NewApp(root, console.AppConfig{
		AllowShortBundles: true,
	})
}

// ShowcaseSummary summarizes the self-contained verification run of console-showcase.
type ShowcaseSummary struct {
	TextOutput            string                       `json:"text_output"`
	JSONEnvelope          *console.ResponseEnvelope    `json:"json_envelope"`
	NDJSONLines           int                          `json:"ndjson_lines"`
	CompletionCandidates  []console.CompletionCandidate `json:"completion_candidates"`
	SupportedShellScripts []console.Shell              `json:"supported_shell_scripts"`
	ActiveLocksAfterRun   int                          `json:"active_locks_after_run"`
}

// RunShowcase executes a self-contained demonstration of rawgo-console capabilities.
func RunShowcase(ctx context.Context) (*ShowcaseSummary, error) {
	svc := NewReleaseCatalogService()
	app := NewReleaseCLI(svc)

	// 1. Plain-text command execution
	var textOut, errBuf bytes.Buffer
	resText := app.Execute(ctx, console.RunRequest{
		Args:   []string{"-t", "org-alpha", "releases", "create", "v1.0.0", "us-east", "edge-1", "--channel=canary", "--replicas=3"},
		Stdout: &textOut,
		Stderr: &errBuf,
	})
	if resText.ExitCode != console.ExitOK {
		return nil, fmt.Errorf("text execution failed: %v (%s)", resText.Err, errBuf.String())
	}

	// 2. Structured JSON command execution
	var jsonOut bytes.Buffer
	resJSON := app.Execute(ctx, console.RunRequest{
		Args:   []string{"--tenant=org-alpha", "rel", "deploy", "v1.1.0", "eu-central", "edge-1", "edge-2", "--replicas=5", "--tags=pci,iso27001", "--labels=tier=critical", "--format=json"},
		Stdout: &jsonOut,
		Stderr: &errBuf,
	})
	if resJSON.ExitCode != console.ExitOK {
		return nil, fmt.Errorf("json execution failed: %v", resJSON.Err)
	}

	// 3. NDJSON streaming execution
	var ndjsonOut bytes.Buffer
	resStream := app.Execute(ctx, console.RunRequest{
		Args:   []string{"--tenant=org-alpha", "releases", "stream", "--format=ndjson"},
		Stdout: &ndjsonOut,
		Stderr: &errBuf,
	})
	if resStream.ExitCode != console.ExitOK {
		return nil, fmt.Errorf("ndjson stream failed: %v", resStream.Err)
	}
	ndjsonLines := len(strings.Split(strings.TrimSpace(ndjsonOut.String()), "\n"))

	// 4. Completion query
	cands, _ := app.Complete(ctx, []string{"releases", "create", "v1.2.0", "us-east", "edge-"})

	// 5. Verify completion scripts for all supported shells
	shells := console.SupportedShells()
	for _, sh := range shells {
		if _, err := app.CompletionScript(sh); err != nil {
			return nil, err
		}
	}

	return &ShowcaseSummary{
		TextOutput:            strings.TrimSpace(textOut.String()),
		JSONEnvelope:          resJSON.Envelope,
		NDJSONLines:           ndjsonLines,
		CompletionCandidates:  cands,
		SupportedShellScripts: shells,
		ActiveLocksAfterRun:   svc.ActiveLocks(),
	}, nil
}

func main() {
	ctx, stop := console.WithSignalContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if len(os.Args) == 1 || (len(os.Args) == 2 && os.Args[1] == "--showcase") {
		summary, err := RunShowcase(ctx)
		if err != nil {
			fmt.Fprintf(os.Stderr, "console-showcase error: %v\n", err)
			os.Exit(console.ExitError)
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(summary)
		return
	}

	svc := NewReleaseCatalogService()
	app := NewReleaseCLI(svc)
	ctxTimeout, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	os.Exit(app.Run(ctxTimeout, os.Args[1:], os.Stdout, os.Stderr))
}
