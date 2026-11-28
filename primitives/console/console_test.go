package console_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/console"
)

func buildSampleApp(cfg ...console.AppConfig) (*console.App, *[]string) {
	var trace []string
	var traceMu sync.Mutex
	record := func(step string) {
		traceMu.Lock()
		trace = append(trace, step)
		traceMu.Unlock()
	}

	root := console.NewCommand("opsctl", "Zero-dependency operations control CLI")
	root.Version = "1.2.0"
	root.Description = "Manage deployments, users, and streaming telemetry."
	root.AddFlag(console.FlagSpec{
		Name:        "tenant",
		Short:       't',
		Type:        console.TypeString,
		Default:     "default-org",
		EnvVar:      "OPS_TENANT",
		Persistent:  true,
		Description: "Target tenant identifier",
	})
	root.AddFlag(console.FlagSpec{
		Name:        "verbose",
		Short:       'v',
		Type:        console.TypeBool,
		Negatable:   true,
		Persistent:  true,
		Description: "Enable verbose diagnostics",
	})
	root.AddFlag(console.FlagSpec{
		Name:        "api-token",
		Type:        console.TypeString,
		Default:     "super-secret-default-token",
		EnvVar:      "OPS_API_TOKEN",
		Sensitive:   true,
		Persistent:  true,
		Description: "Authentication bearer token",
	})
	root.PersistentPreRun = func(c *console.CommandContext) error {
		record("root:PersistentPreRun")
		return nil
	}
	root.PersistentPostRun = func(c *console.CommandContext) error {
		record("root:PersistentPostRun")
		return nil
	}
	root.PersistentCleanup = func(_ context.Context) error {
		record("root:PersistentCleanup")
		return nil
	}

	// Users parent command (no handler -> requires subcommand)
	usersCmd := console.NewCommand("users", "Manage tenant user accounts")
	usersCmd.Aliases = []string{"user", "u"}
	usersCmd.PersistentPreRun = func(c *console.CommandContext) error {
		record("users:PersistentPreRun")
		return nil
	}
	usersCmd.PersistentPostRun = func(c *console.CommandContext) error {
		record("users:PersistentPostRun")
		return nil
	}
	usersCmd.PersistentCleanup = func(_ context.Context) error {
		record("users:PersistentCleanup")
		return nil
	}

	usersCreate := console.NewCommand("create", "Create a new user account")
	usersCreate.Aliases = []string{"add", "new"}
	usersCreate.Examples = []console.Example{
		{
			Description: "Create an admin user in JSON mode",
			Command:     "opsctl users create alice --role=admin --format=json",
		},
	}
	usersCreate.AddFlag(console.FlagSpec{
		Name:        "role",
		Short:       'r',
		Type:        console.TypeString,
		Default:     "viewer",
		Choices:     []string{"admin", "deployer", "viewer"},
		Description: "Assigned role",
	})
	usersCreate.AddFlag(console.FlagSpec{
		Name:        "quota",
		Short:       'q',
		Type:        console.TypeInt,
		Default:     "10",
		Description: "Project quota (may be -1 for unlimited)",
	})
	usersCreate.AddFlag(console.FlagSpec{
		Name:        "tags",
		Type:        console.TypeStringSlice,
		Repeatable:  true,
		CSV:         true,
		Description: "User tags",
	})
	usersCreate.AddFlag(console.FlagSpec{
		Name:        "labels",
		Type:        console.TypeKeyValue,
		Repeatable:  true,
		Description: "Key=Value labels",
	})
	usersCreate.AddFlag(console.FlagSpec{
		Name:        "timeout",
		Type:        console.TypeDuration,
		Default:     "5s",
		Description: "Operation timeout",
	})
	usersCreate.AddArg(console.ArgSpec{
		Name:        "username",
		Type:        console.TypeString,
		Required:    true,
		Description: "Unique username",
		Validator: func(v any) error {
			s := v.(string)
			if len(s) < 2 {
				return errors.New("username must be at least 2 characters")
			}
			return nil
		},
	})
	usersCreate.AddArg(console.ArgSpec{
		Name:        "department",
		Type:        console.TypeString,
		Required:    false,
		Default:     "engineering",
		Choices:     []string{"engineering", "security", "operations"},
		Description: "Department name",
	})
	usersCreate.AddArg(console.ArgSpec{
		Name:        "extra-groups",
		Type:        console.TypeString,
		Required:    false,
		Variadic:    true,
		Description: "Optional additional group memberships",
		Completer: func(_ context.Context, req console.CompletionRequest) ([]console.CompletionCandidate, error) {
			return []console.CompletionCandidate{
				{Value: "sre-oncall", Description: "SRE On-Call Rotation"},
				{Value: "platform-core", Description: "Platform Core Team"},
				{Value: "sec-audit", Description: "Security Auditors"},
			}, nil
		},
	})
	usersCreate.PreRun = func(c *console.CommandContext) error {
		record("create:PreRun")
		c.OnCleanup(func(_ context.Context) error {
			record("create:OnCleanup")
			return nil
		})
		return nil
	}
	usersCreate.Handler = func(c *console.CommandContext) error {
		record("create:Handler")
		payload := map[string]any{
			"tenant":       c.String("tenant"),
			"username":     c.ArgString("username"),
			"department":   c.ArgString("department"),
			"role":         c.String("role"),
			"quota":        c.Int("quota"),
			"tags":         c.StringSlice("tags"),
			"labels":       c.KeyValue("labels"),
			"extra_groups": c.ArgStringSlice("extra-groups"),
			"verbose":      c.Bool("verbose"),
			"flags_safe":   c.RedactedFlagsSnapshot(),
		}
		return c.Render(payload, func(w io.Writer) error {
			_, err := fmt.Fprintf(w, "created user %s in %s (role=%s dept=%s quota=%d)\n",
				c.ArgString("username"), c.String("tenant"), c.String("role"), c.ArgString("department"), c.Int("quota"))
			return err
		})
	}
	usersCreate.PostRun = func(c *console.CommandContext) error {
		record("create:PostRun")
		return nil
	}
	usersCreate.Cleanup = func(_ context.Context) error {
		record("create:Cleanup")
		return nil
	}

	usersCmd.AddCommand(usersCreate)
	root.AddCommand(usersCmd)

	return console.NewApp(root, cfg...), &trace
}

func TestTreeRegistrationValidation(t *testing.T) {
	// 1. Valid sample app passes Validate()
	app, _ := buildSampleApp()
	if err := app.Validate(); err != nil {
		t.Fatalf("expected valid sample app to pass Validate(), got: %v", err)
	}

	// 2. Leaf command with no Handler and no Subcommands is rejected
	badLeafRoot := console.NewCommand("app", "root")
	badLeafRoot.AddCommand(console.NewCommand("empty-leaf", "has no handler"))
	badLeafApp := console.NewApp(badLeafRoot)
	if err := badLeafApp.Validate(); !errors.Is(err, console.ErrRegistration) {
		t.Fatalf("expected ErrRegistration for handlerless leaf command, got: %v", err)
	}

	// 3. Flag shadowing against ancestor persistent flag is rejected by default
	shadowRoot := console.NewCommand("app", "root").PersistentStringFlag("env", 'e', "dev", "Environment")
	shadowChild := console.NewCommand("deploy", "deploy").StringFlag("env", 0, "prod", "Shadowed env")
	shadowChild.Handler = func(c *console.CommandContext) error { return nil }
	shadowRoot.AddCommand(shadowChild)
	shadowApp := console.NewApp(shadowRoot)
	if err := shadowApp.Validate(); !errors.Is(err, console.ErrFlagShadowing) {
		t.Fatalf("expected ErrFlagShadowing when child shadows persistent flag, got: %v", err)
	}

	// 4. Flag shadowing succeeds when AllowFlagShadowing is explicitly enabled
	shadowChild.AllowFlagShadowing = true
	if err := shadowApp.Validate(); err != nil {
		t.Fatalf("expected AllowFlagShadowing=true to pass Validate(), got: %v", err)
	}

	// 5. Required positional argument after optional positional argument is rejected
	badArgsCmd := console.NewCommand("run", "run")
	badArgsCmd.Handler = func(c *console.CommandContext) error { return nil }
	badArgsCmd.AddArg(console.ArgSpec{Name: "opt", Required: false})
	badArgsCmd.AddArg(console.ArgSpec{Name: "req", Required: true})
	if err := console.NewApp(badArgsCmd).Validate(); !errors.Is(err, console.ErrRegistration) {
		t.Fatalf("expected ErrRegistration when required arg follows optional arg, got: %v", err)
	}

	// 6. Variadic argument not in final position is rejected
	badVarCmd := console.NewCommand("run", "run")
	badVarCmd.Handler = func(c *console.CommandContext) error { return nil }
	badVarCmd.AddArg(console.ArgSpec{Name: "files", Variadic: true})
	badVarCmd.AddArg(console.ArgSpec{Name: "dest", Required: false})
	if err := console.NewApp(badVarCmd).Validate(); !errors.Is(err, console.ErrRegistration) {
		t.Fatalf("expected ErrRegistration when variadic arg is not final, got: %v", err)
	}

	// 7. Invalid default value on flag is caught during Validate()
	badDefaultCmd := console.NewCommand("run", "run")
	badDefaultCmd.Handler = func(c *console.CommandContext) error { return nil }
	badDefaultCmd.AddFlag(console.FlagSpec{Name: "count", Type: console.TypeInt, Default: "not-a-number"})
	if err := console.NewApp(badDefaultCmd).Validate(); !errors.Is(err, console.ErrRegistration) {
		t.Fatalf("expected ErrRegistration for invalid flag default, got: %v", err)
	}

	// 8. Duplicate command/alias collision is caught during Validate()
	dupRoot := console.NewCommand("app", "root")
	c1 := console.NewCommand("start", "start")
	c1.Aliases = []string{"up"}
	c1.Handler = func(c *console.CommandContext) error { return nil }
	c2 := console.NewCommand("boot", "boot")
	c2.Aliases = []string{"up"}
	c2.Handler = func(c *console.CommandContext) error { return nil }
	dupRoot.AddCommand(c1, c2)
	if err := console.NewApp(dupRoot).Validate(); !errors.Is(err, console.ErrRegistration) {
		t.Fatalf("expected ErrRegistration for duplicate sibling alias, got: %v", err)
	}
}

func TestParsingContractAndEdgeCases(t *testing.T) {
	app, trace := buildSampleApp()

	// 1. Nested command via aliases, persistent flag before subcommand, negative int flag, repeated slice/map flags, variadic args
	var out, errBuf bytes.Buffer
	res := app.Execute(context.Background(), console.RunRequest{
		Args: []string{
			"--tenant", "acme-corp",
			"--no-verbose",
			"u", "add",
			"alice", "security", "sre-oncall", "platform-core",
			"--role=admin",
			"--quota", "-1",
			"--tags", "alpha,beta",
			"--tags", "gamma",
			"--labels", "env=prod",
			"--labels", "tier=critical",
			"--format=json",
		},
		Stdout: &out,
		Stderr: &errBuf,
	})
	if res.ExitCode != console.ExitOK {
		t.Fatalf("expected ExitOK, got %d (stderr=%s err=%v)", res.ExitCode, errBuf.String(), res.Err)
	}
	if res.Envelope == nil || !res.Envelope.OK {
		t.Fatalf("expected structured ResponseEnvelope, got %+v", res.Envelope)
	}
	dataMap, ok := res.Envelope.Data.(map[string]any)
	if !ok {
		t.Fatalf("expected map data, got %T", res.Envelope.Data)
	}
	if dataMap["tenant"] != "acme-corp" || dataMap["username"] != "alice" || dataMap["department"] != "security" || dataMap["quota"] != -1 || dataMap["verbose"] != false {
		t.Fatalf("unexpected parsed data: %+v", dataMap)
	}
	tags := dataMap["tags"].([]string)
	if len(tags) != 3 || tags[0] != "alpha" || tags[1] != "beta" || tags[2] != "gamma" {
		t.Fatalf("unexpected tags slice: %+v", tags)
	}
	groups := dataMap["extra_groups"].([]string)
	if len(groups) != 2 || groups[0] != "sre-oncall" || groups[1] != "platform-core" {
		t.Fatalf("unexpected variadic extra_groups: %+v", groups)
	}
	// Verify sensitive flag is redacted in RedactedFlagsSnapshot()
	flagsSafe := dataMap["flags_safe"].(map[string]any)
	if flagsSafe["api-token"] != console.RedactedPlaceholder {
		t.Fatalf("expected api-token to be redacted, got %v", flagsSafe["api-token"])
	}

	// Verify exact hook ordering including LIFO cleanups
	wantTrace := []string{
		"root:PersistentPreRun",
		"users:PersistentPreRun",
		"create:PreRun",
		"create:Handler",
		"create:PostRun",
		"users:PersistentPostRun",
		"root:PersistentPostRun",
		"create:OnCleanup",
		"create:Cleanup",
		"users:PersistentCleanup",
		"root:PersistentCleanup",
	}
	if len(*trace) != len(wantTrace) {
		t.Fatalf("hook trace mismatch:\ngot:  %v\nwant: %v", *trace, wantTrace)
	}
	for i := range wantTrace {
		if (*trace)[i] != wantTrace[i] {
			t.Fatalf("hook trace[%d] = %q, want %q (full=%v)", i, (*trace)[i], wantTrace[i], *trace)
		}
	}

	// 2. End-of-options delimiter "--" allows arguments starting with "-" and literal "--help" without triggering help
	out.Reset()
	errBuf.Reset()
	resDash := app.Execute(context.Background(), console.RunRequest{
		Args:   []string{"users", "create", "--", "-alice", "engineering", "--help", "-v"},
		Stdout: &out,
		Stderr: &errBuf,
	})
	if resDash.ExitCode != console.ExitOK || resDash.HelpRendered {
		t.Fatalf("expected '--' to treat -alice and --help as positional arguments, got exit=%d help=%v err=%v", resDash.ExitCode, resDash.HelpRendered, resDash.Err)
	}
	if !strings.Contains(out.String(), "created user -alice") {
		t.Fatalf("unexpected stdout for '--' invocation: %s", out.String())
	}

	// 3. Literal "-" as positional argument and flag value
	out.Reset()
	errBuf.Reset()
	resLiteralHyphen := app.Execute(context.Background(), console.RunRequest{
		Args:   []string{"--tenant", "-", "users", "create", "bob", "operations", "-"},
		Stdout: &out,
		Stderr: &errBuf,
	})
	if resLiteralHyphen.ExitCode != console.ExitOK || !strings.Contains(out.String(), "in - ") {
		t.Fatalf("expected literal '-' to be accepted, got exit=%d out=%s err=%v", resLiteralHyphen.ExitCode, out.String(), resLiteralHyphen.Err)
	}

	// 4. Forgotten flag value before another flag (--role --verbose) is rejected clearly as CodeMissingFlagValue
	out.Reset()
	errBuf.Reset()
	resMissingVal := app.Execute(context.Background(), console.RunRequest{
		Args:   []string{"users", "create", "alice", "--role", "--verbose"},
		Stdout: &out,
		Stderr: &errBuf,
	})
	if resMissingVal.ExitCode != console.ExitUsage || !errors.Is(resMissingVal.Err, console.ErrMissingFlagValue) {
		t.Fatalf("expected ErrMissingFlagValue for '--role --verbose', got exit=%d err=%v", resMissingVal.ExitCode, resMissingVal.Err)
	}

	// 5. Duplicate scalar flag is rejected by default
	resDup := app.Execute(context.Background(), console.RunRequest{
		Args: []string{"users", "create", "alice", "--role", "admin", "--role", "viewer"},
	})
	if resDup.ExitCode != console.ExitUsage || !errors.Is(resDup.Err, console.ErrDuplicateFlag) {
		t.Fatalf("expected ErrDuplicateFlag, got exit=%d err=%v", resDup.ExitCode, resDup.Err)
	}

	// 6. Single-hyphen multi-char flag (-verbose) rejected with helpful suggestion when AllowShortBundles=false
	resSingleHyphen := app.Execute(context.Background(), console.RunRequest{
		Args: []string{"-verbose", "users", "create", "alice"},
	})
	if resSingleHyphen.ExitCode != console.ExitUsage || !errors.Is(resSingleHyphen.Err, console.ErrInvalidFlagSyntax) {
		t.Fatalf("expected ErrInvalidFlagSyntax for -verbose, got exit=%d err=%v", resSingleHyphen.ExitCode, resSingleHyphen.Err)
	}
	if !strings.Contains(resSingleHyphen.Err.Error(), "--verbose") {
		t.Fatalf("expected suggestion '--verbose' in error: %v", resSingleHyphen.Err)
	}

	// 7. Short-flag bundling when AllowShortBundles=true
	bundleApp, _ := buildSampleApp(console.AppConfig{AllowShortBundles: true})
	resBundle := bundleApp.Execute(context.Background(), console.RunRequest{
		Args:   []string{"-vt", "bundled-tenant", "users", "create", "-r", "deployer", "carol"},
		Format: console.FormatJSON,
	})
	if resBundle.ExitCode != console.ExitOK {
		t.Fatalf("expected short-flag bundle -vt to succeed, got exit=%d err=%v", resBundle.ExitCode, resBundle.Err)
	}
	bData := resBundle.Envelope.Data.(map[string]any)
	if bData["tenant"] != "bundled-tenant" || bData["verbose"] != true {
		t.Fatalf("unexpected bundle values: %+v", bData)
	}

	// 8. Parent command without handler invoked with no subcommand returns ErrNoSubcommand (exit 2)
	resNoSub := app.Execute(context.Background(), console.RunRequest{
		Args: []string{"users"},
	})
	if resNoSub.ExitCode != console.ExitUsage || !errors.Is(resNoSub.Err, console.ErrNoSubcommand) {
		t.Fatalf("expected ErrNoSubcommand, got exit=%d err=%v", resNoSub.ExitCode, resNoSub.Err)
	}

	// 9. Unknown subcommand returns ErrUnknownCommand with Levenshtein "did you mean" hint
	resUnknownCmd := app.Execute(context.Background(), console.RunRequest{
		Args: []string{"users", "creat"},
	})
	if resUnknownCmd.ExitCode != console.ExitUsage || !errors.Is(resUnknownCmd.Err, console.ErrUnknownCommand) {
		t.Fatalf("expected ErrUnknownCommand, got exit=%d err=%v", resUnknownCmd.ExitCode, resUnknownCmd.Err)
	}
	if !strings.Contains(resUnknownCmd.Err.Error(), `"create"`) {
		t.Fatalf("expected 'did you mean \"create\"?' in error: %v", resUnknownCmd.Err)
	}
}

func TestEnvironmentBindingsAndPrecedence(t *testing.T) {
	app, _ := buildSampleApp()

	// 1. Unset environment variable uses default ("default-org") with ValueSourceDefault
	resDefault := app.Execute(context.Background(), console.RunRequest{
		Args:   []string{"users", "create", "alice"},
		Env:    console.MapEnv(map[string]string{}),
		Format: console.FormatJSON,
	})
	if resDefault.ExitCode != console.ExitOK {
		t.Fatalf("unexpected error: %v", resDefault.Err)
	}
	if resDefault.Envelope.Data.(map[string]any)["tenant"] != "default-org" {
		t.Fatalf("expected default-org, got %v", resDefault.Envelope.Data)
	}

	// 2. Explicitly empty environment variable (OPS_TENANT="") overrides default with "" (distinguishing empty from unset)
	resEmptyEnv := app.Execute(context.Background(), console.RunRequest{
		Args:   []string{"users", "create", "alice"},
		Env:    console.MapEnv(map[string]string{"OPS_TENANT": ""}),
		Format: console.FormatJSON,
	})
	if resEmptyEnv.ExitCode != console.ExitOK {
		t.Fatalf("unexpected error: %v", resEmptyEnv.Err)
	}
	if resEmptyEnv.Envelope.Data.(map[string]any)["tenant"] != "" {
		t.Fatalf("expected explicitly empty OPS_TENANT=\"\" to resolve to \"\", got %q", resEmptyEnv.Envelope.Data.(map[string]any)["tenant"])
	}

	// 3. Explicit CLI flag overrides environment variable
	resCLIOverride := app.Execute(context.Background(), console.RunRequest{
		Args:   []string{"--tenant=cli-org", "users", "create", "alice"},
		Env:    console.MapEnv(map[string]string{"OPS_TENANT": "env-org"}),
		Format: console.FormatJSON,
	})
	if resCLIOverride.Envelope.Data.(map[string]any)["tenant"] != "cli-org" {
		t.Fatalf("expected CLI flag to override env var, got %v", resCLIOverride.Envelope.Data)
	}
}

func TestLifecycleHooksCancellationAndCleanup(t *testing.T) {
	// 1. Pre-cancelled context does not execute PreRun or Handler and returns ExitCancelled (130)
	app, trace := buildSampleApp()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	res := app.Execute(ctx, console.RunRequest{
		Args: []string{"users", "create", "alice"},
	})
	if res.ExitCode != console.ExitCancelled {
		t.Fatalf("expected ExitCancelled (130), got %d (err=%v)", res.ExitCode, res.Err)
	}
	if len(*trace) != 0 {
		t.Fatalf("expected 0 hooks executed on pre-cancelled context, got %v", *trace)
	}

	// 2. Handler failure skips PostRun/PersistentPostRun but executes all started Cleanups in LIFO order
	var cleanTrace []string
	root := console.NewCommand("app", "root")
	root.PersistentPreRun = func(c *console.CommandContext) error {
		cleanTrace = append(cleanTrace, "root:Pre")
		return nil
	}
	root.PersistentPostRun = func(c *console.CommandContext) error {
		cleanTrace = append(cleanTrace, "root:Post")
		return nil
	}
	root.PersistentCleanup = func(_ context.Context) error {
		cleanTrace = append(cleanTrace, "root:Clean")
		return nil
	}
	failCmd := console.NewCommand("fail", "fails in handler")
	failCmd.PreRun = func(c *console.CommandContext) error {
		cleanTrace = append(cleanTrace, "cmd:Pre")
		c.OnCleanup(func(cleanCtx context.Context) error {
			if cleanCtx.Err() != nil {
				t.Errorf("expected cleanup context to be active, got %v", cleanCtx.Err())
			}
			cleanTrace = append(cleanTrace, "cmd:DynamicOnCleanup")
			return nil
		})
		return nil
	}
	failCmd.Handler = func(c *console.CommandContext) error {
		cleanTrace = append(cleanTrace, "cmd:HandlerFail")
		return errors.New("simulated database outage")
	}
	failCmd.PostRun = func(c *console.CommandContext) error {
		cleanTrace = append(cleanTrace, "cmd:Post")
		return nil
	}
	failCmd.Cleanup = func(_ context.Context) error {
		cleanTrace = append(cleanTrace, "cmd:Clean")
		return nil
	}
	root.AddCommand(failCmd)

	resFail := console.NewApp(root).Execute(context.Background(), console.RunRequest{
		Args: []string{"fail"},
	})
	if resFail.ExitCode != console.ExitError {
		t.Fatalf("expected ExitError (1), got %d", resFail.ExitCode)
	}
	wantFailTrace := []string{
		"root:Pre",
		"cmd:Pre",
		"cmd:HandlerFail",
		"cmd:DynamicOnCleanup",
		"cmd:Clean",
		"root:Clean",
	}
	if strings.Join(cleanTrace, ",") != strings.Join(wantFailTrace, ",") {
		t.Fatalf("LIFO cleanup trace mismatch:\ngot:  %v\nwant: %v", cleanTrace, wantFailTrace)
	}

	// 3. Deadline expiration during handler returns ExitDeadlineExceeded (124) and still runs cleanup with fresh timeout
	timeoutCleaned := false
	slowRoot := console.NewCommand("slow", "slow command")
	slowRoot.Handler = func(c *console.CommandContext) error {
		c.OnCleanup(func(cctx context.Context) error {
			if cctx.Err() == nil {
				timeoutCleaned = true
			}
			return nil
		})
		<-c.Context().Done()
		return c.Context().Err()
	}
	tCtx, tCancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer tCancel()
	resTimeout := console.NewApp(slowRoot).Execute(tCtx, console.RunRequest{})
	if resTimeout.ExitCode != console.ExitDeadlineExceeded {
		t.Fatalf("expected ExitDeadlineExceeded (124), got %d (err=%v)", resTimeout.ExitCode, resTimeout.Err)
	}
	if !timeoutCleaned {
		t.Fatalf("expected cleanup callback to run with non-cancelled cleanup context after deadline expiration")
	}
}

type failingWriter struct {
	err error
}

func (f failingWriter) Write(_ []byte) (int, error) {
	return 0, f.err
}

func TestOutputContractsAndBrokenPipe(t *testing.T) {
	app, _ := buildSampleApp()

	// 1. Early JSON format detection when unknown command is invoked: stdout stays empty, stderr receives valid JSON error envelope
	var out, errBuf bytes.Buffer
	res := app.Execute(context.Background(), console.RunRequest{
		Args:   []string{"--format=json", "nonexistent"},
		Stdout: &out,
		Stderr: &errBuf,
	})
	if res.ExitCode != console.ExitUsage {
		t.Fatalf("expected ExitUsage (2), got %d", res.ExitCode)
	}
	if out.Len() != 0 {
		t.Fatalf("expected stdout to be completely clean on error when JSONErrorsToStdout=false, got: %s", out.String())
	}
	var env console.ResponseEnvelope
	if err := json.Unmarshal(errBuf.Bytes(), &env); err != nil {
		t.Fatalf("expected valid JSON error envelope on stderr, got err=%v body=%s", err, errBuf.String())
	}
	if env.OK || env.SchemaVersion != console.SchemaVersion || env.Error == nil || env.Error.Code != console.CodeUnknownCommand {
		t.Fatalf("unexpected JSON error envelope: %+v", env)
	}

	// 2. Invalid output format (--format=xml) falls back deterministically and exits with ExitUsage (2)
	out.Reset()
	errBuf.Reset()
	resBadFmt := app.Execute(context.Background(), console.RunRequest{
		Args:   []string{"--format=xml", "users", "create", "alice"},
		Stdout: &out,
		Stderr: &errBuf,
	})
	if resBadFmt.ExitCode != console.ExitUsage || !errors.Is(resBadFmt.Err, console.ErrInvalidOutputFormat) {
		t.Fatalf("expected ErrInvalidOutputFormat, got exit=%d err=%v", resBadFmt.ExitCode, resBadFmt.Err)
	}

	// 3. Broken pipe (syscall.EPIPE) on stdout is never ignored: returns ExitOutputError (4)
	resPipe := app.Execute(context.Background(), console.RunRequest{
		Args:   []string{"users", "create", "alice"},
		Stdout: failingWriter{err: syscall.EPIPE},
		Stderr: &errBuf,
	})
	if resPipe.ExitCode != console.ExitOutputError {
		t.Fatalf("expected ExitOutputError (4) on broken pipe, got %d (err=%v)", resPipe.ExitCode, resPipe.Err)
	}
	if !errors.Is(resPipe.Err, console.ErrBrokenPipe) && !errors.Is(resPipe.Err, console.ErrOutputWrite) {
		t.Fatalf("expected ErrBrokenPipe / ErrOutputWrite, got %v", resPipe.Err)
	}
}

func TestHelpCompletionAndSecurity(t *testing.T) {
	app, trace := buildSampleApp()

	// 1. Help short-circuits without running any PreRun/Handler and redacts sensitive defaults
	var out, errBuf bytes.Buffer
	resHelp := app.Execute(context.Background(), console.RunRequest{
		Args:   []string{"users", "create", "--help", "--unknown-ignored-flag"},
		Stdout: &out,
		Stderr: &errBuf,
	})
	if resHelp.ExitCode != console.ExitOK || !resHelp.HelpRendered {
		t.Fatalf("expected help to succeed with ExitOK, got exit=%d err=%v", resHelp.ExitCode, resHelp.Err)
	}
	if len(*trace) != 0 {
		t.Fatalf("help must not execute any lifecycle hooks or handlers, got trace=%v", *trace)
	}
	helpText := out.String()
	if strings.Contains(helpText, "super-secret-default-token") {
		t.Fatalf("help leaked sensitive default token: %s", helpText)
	}
	if !strings.Contains(helpText, console.RedactedPlaceholder) {
		t.Fatalf("expected [REDACTED] for sensitive default in help: %s", helpText)
	}

	// 2. `help nonexistent` fails with CodeUnknownCommand (exit 2)
	resBadHelp := app.Execute(context.Background(), console.RunRequest{
		Args: []string{"help", "nonexistent"},
	})
	if resBadHelp.ExitCode != console.ExitUsage || !errors.Is(resBadHelp.Err, console.ErrUnknownCommand) {
		t.Fatalf("expected ErrUnknownCommand for 'help nonexistent', got exit=%d err=%v", resBadHelp.ExitCode, resBadHelp.Err)
	}

	// 3. Completion protocol (__complete) understands subcommands, flags, choices, "--", and dynamic completers
	out.Reset()
	resCompSub := app.Execute(context.Background(), console.RunRequest{
		Args:   []string{"__complete", "--", "users", "cr"},
		Stdout: &out,
	})
	if resCompSub.ExitCode != console.ExitOK || !strings.Contains(out.String(), "create\tCreate a new user account") {
		t.Fatalf("unexpected subcommand completion output: %s", out.String())
	}

	// Flag value choices completion (--role de<TAB>)
	cands, _ := app.Complete(context.Background(), []string{"users", "create", "--role", "de"})
	if len(cands) != 1 || cands[0].Value != "deployer" {
		t.Fatalf("expected [deployer] for '--role de', got %+v", cands)
	}

	// Inline --role=ad<TAB> completion
	candsInline, _ := app.Complete(context.Background(), []string{"users", "create", "--role=ad"})
	if len(candsInline) != 1 || candsInline[0].Value != "--role=admin" {
		t.Fatalf("expected [--role=admin] for '--role=ad', got %+v", candsInline)
	}

	// Sensitive flag completion is suppressed
	candsSecret, _ := app.Complete(context.Background(), []string{"--api-token", ""})
	if len(candsSecret) != 0 {
		t.Fatalf("expected 0 completion candidates for sensitive flag, got %+v", candsSecret)
	}

	// Dynamic positional completer on variadic 3rd argument (extra-groups) after "--"
	candsVar, _ := app.Complete(context.Background(), []string{"users", "create", "--", "alice", "engineering", "sre-"})
	if len(candsVar) != 1 || candsVar[0].Value != "sre-oncall" {
		t.Fatalf("expected dynamic variadic completer candidate 'sre-oncall', got %+v", candsVar)
	}

	// 4. Shell completion script generation for bash, zsh, fish (zero eval)
	for _, sh := range console.SupportedShells() {
		script, err := app.CompletionScript(sh)
		if err != nil {
			t.Fatalf("CompletionScript(%s) failed: %v", sh, err)
		}
		if strings.Contains(script, "eval ") {
			t.Fatalf("completion script for %s must not use eval: %s", sh, script)
		}
		if !strings.Contains(script, "__complete") {
			t.Fatalf("completion script for %s missing __complete invocation", sh)
		}
	}
	if _, err := app.CompletionScript("powershell"); err == nil {
		t.Fatalf("expected unsupported shell 'powershell' to return an error")
	}

	// 5. Terminal escape sanitization
	dirty := "bad\x1b[31mred\x1b]0;pwned\x07\r\x00input"
	clean := console.SanitizeTerminalText(dirty)
	if strings.Contains(clean, "\x1b") || strings.Contains(clean, "\x07") || strings.Contains(clean, "\x00") || clean != "badredinput" {
		t.Fatalf("SanitizeTerminalText failed: got %q", clean)
	}
}

func TestInteractiveAndNonInteractivePrompts(t *testing.T) {
	root := console.NewCommand("prompt-demo", "prompt demo")
	root.Handler = func(c *console.CommandContext) error {
		ok, err := c.PromptConfirm("Proceed with migration?", false)
		if err != nil {
			return err
		}
		if !ok {
			return c.Println("aborted")
		}
		secret, err := c.PromptSecret("Enter passphrase: ")
		if err != nil {
			return err
		}
		return c.Printf("confirmed (secret_len=%d)\n", len(secret))
	}
	app := console.NewApp(root)

	// 1. NonInteractive=true rejects PromptConfirm immediately with ErrNonInteractive
	resNI := app.Execute(context.Background(), console.RunRequest{
		Stdin:          strings.NewReader("yes\n"),
		NonInteractive: true,
	})
	if !errors.Is(resNI.Err, console.ErrNonInteractive) {
		t.Fatalf("expected ErrNonInteractive, got %v", resNI.Err)
	}

	// 2. Empty Stdin returns ErrInputEOF
	resEOF := app.Execute(context.Background(), console.RunRequest{
		Stdin: strings.NewReader(""),
	})
	if !errors.Is(resEOF.Err, console.ErrInputEOF) {
		t.Fatalf("expected ErrInputEOF on empty stdin, got %v", resEOF.Err)
	}

	// 3. PromptSecret without SecretReader refuses to fall back to echoed Stdin!
	resNoSecretReader := app.Execute(context.Background(), console.RunRequest{
		Stdin: strings.NewReader("yes\nmy-echoed-secret\n"),
	})
	if !errors.Is(resNoSecretReader.Err, console.ErrSecretInputUnavailable) {
		t.Fatalf("expected ErrSecretInputUnavailable when SecretReader is nil, got %v", resNoSecretReader.Err)
	}

	// 4. PromptConfirm + PromptSecret with explicit SecretReader succeeds
	var out, errBuf bytes.Buffer
	resOK := app.Execute(context.Background(), console.RunRequest{
		Stdin:  strings.NewReader("yes\n"),
		Stdout: &out,
		Stderr: &errBuf,
		SecretReader: func(_ context.Context, prompt string, w io.Writer) ([]byte, error) {
			_, _ = io.WriteString(w, prompt)
			return []byte("correct-horse-battery-staple\n"), nil
		},
	})
	if resOK.ExitCode != console.ExitOK || !strings.Contains(out.String(), "confirmed (secret_len=28)") {
		t.Fatalf("expected prompt success, got exit=%d out=%q err=%v", resOK.ExitCode, out.String(), resOK.Err)
	}
}

func TestConsoleSubprocessHelper(t *testing.T) {
	if os.Getenv("RAWGO_CONSOLE_SUBPROC_HELPER") != "1" {
		return
	}
	mode := os.Getenv("RAWGO_CONSOLE_SUBPROC_MODE")
	app, _ := buildSampleApp()

	if mode == "signal-wait" {
		sigRoot := console.NewCommand("waiter", "waits for signal")
		sigRoot.Handler = func(c *console.CommandContext) error {
			_, _ = fmt.Fprintln(c.Stdout(), "SUBPROC_READY")
			<-c.Context().Done()
			return c.Context().Err()
		}
		sigApp := console.NewApp(sigRoot)
		ctx, stop := console.WithSignalContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		os.Exit(sigApp.Run(ctx, nil, os.Stdout, os.Stderr))
	}

	args := strings.Split(os.Getenv("RAWGO_CONSOLE_SUBPROC_ARGS"), "|")
	if len(args) == 1 && args[0] == "" {
		args = nil
	}
	os.Exit(app.Run(context.Background(), args, os.Stdout, os.Stderr))
}

func TestConcurrentExecutionAndSubprocessSignals(t *testing.T) {
	app, _ := buildSampleApp()

	// 1. Concurrent execution across 32 goroutines
	const workers = 32
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		i := i
		go func() {
			defer wg.Done()
			var out, errBuf bytes.Buffer
			user := fmt.Sprintf("user-%d", i)
			res := app.Execute(context.Background(), console.RunRequest{
				Args:   []string{"--tenant", fmt.Sprintf("org-%d", i), "users", "create", user, "--role=admin", "--format=json"},
				Stdout: &out,
				Stderr: &errBuf,
			})
			if res.ExitCode != console.ExitOK {
				t.Errorf("worker %d failed: exit=%d err=%v", i, res.ExitCode, res.Err)
				return
			}
			var env console.ResponseEnvelope
			if err := json.Unmarshal(out.Bytes(), &env); err != nil {
				t.Errorf("worker %d invalid JSON: %v", i, err)
				return
			}
			m := env.Data.(map[string]any)
			if m["username"] != user {
				t.Errorf("worker %d state bleed: got username=%v, want %s", i, m["username"], user)
			}
		}()
	}
	wg.Wait()

	// 2. Subprocess real exit codes (0, 2, and SIGTERM -> 143)
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	// Exit 0
	cmdOK := exec.Command(exe, "-test.run=^TestConsoleSubprocessHelper$")
	cmdOK.Env = append(os.Environ(),
		"RAWGO_CONSOLE_SUBPROC_HELPER=1",
		"RAWGO_CONSOLE_SUBPROC_ARGS=users|create|alice",
	)
	if out, err := cmdOK.CombinedOutput(); err != nil {
		t.Fatalf("expected subprocess exit 0, got err=%v out=%s", err, string(out))
	}

	// Exit 2 (Usage error)
	cmdUsage := exec.Command(exe, "-test.run=^TestConsoleSubprocessHelper$")
	cmdUsage.Env = append(os.Environ(),
		"RAWGO_CONSOLE_SUBPROC_HELPER=1",
		"RAWGO_CONSOLE_SUBPROC_ARGS=users|unknown-sub",
	)
	err = cmdUsage.Run()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != console.ExitUsage {
		t.Fatalf("expected subprocess exit code %d, got err=%v", console.ExitUsage, err)
	}

	// SIGTERM -> ExitTerminated (143) on POSIX platforms
	if runtime.GOOS != "windows" {
		cmdSig := exec.Command(exe, "-test.run=^TestConsoleSubprocessHelper$")
		cmdSig.Env = append(os.Environ(),
			"RAWGO_CONSOLE_SUBPROC_HELPER=1",
			"RAWGO_CONSOLE_SUBPROC_MODE=signal-wait",
		)
		stdoutPipe, err := cmdSig.StdoutPipe()
		if err != nil {
			t.Fatalf("StdoutPipe: %v", err)
		}
		if err := cmdSig.Start(); err != nil {
			t.Fatalf("cmdSig.Start: %v", err)
		}
		buf := make([]byte, 64)
		_, _ = stdoutPipe.Read(buf)
		_ = cmdSig.Process.Signal(syscall.SIGTERM)
		waitErr := cmdSig.Wait()
		if !errors.As(waitErr, &exitErr) || exitErr.ExitCode() != console.ExitTerminated {
			t.Fatalf("expected subprocess SIGTERM exit code %d, got err=%v", console.ExitTerminated, waitErr)
		}
	}
}
