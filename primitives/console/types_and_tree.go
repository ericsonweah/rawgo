package console

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

// FlagType enumerates supported flag and positional argument data types.
type FlagType string

const (
	TypeString      FlagType = "string"
	TypeBool        FlagType = "bool"
	TypeInt         FlagType = "int"
	TypeInt64       FlagType = "int64"
	TypeUint        FlagType = "uint"
	TypeUint64      FlagType = "uint64"
	TypeFloat64     FlagType = "float64"
	TypeDuration    FlagType = "duration"
	TypeStringSlice FlagType = "[]string"
	TypeIntSlice    FlagType = "[]int"
	TypeKeyValue    FlagType = "map[string]string"
	TypeCustom      FlagType = "custom"
)

// ValueSource records where a resolved flag or argument value originated.
type ValueSource string

const (
	ValueSourceUnset   ValueSource = "unset"
	ValueSourceDefault ValueSource = "default"
	ValueSourceEnv     ValueSource = "env"
	ValueSourceFlag    ValueSource = "flag"
	ValueSourceArg     ValueSource = "arg"
)

// OutputFormat controls plain-text vs structured JSON/NDJSON rendering.
type OutputFormat string

const (
	FormatText   OutputFormat = "text"
	FormatJSON   OutputFormat = "json"
	FormatNDJSON OutputFormat = "ndjson"
)

// ParseOutputFormat parses and normalizes an output format string.
func ParseOutputFormat(raw string) (OutputFormat, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "text", "plain", "human":
		return FormatText, nil
	case "json":
		return FormatJSON, nil
	case "ndjson", "jsonl", "json-lines":
		return FormatNDJSON, nil
	default:
		return "", fmt.Errorf("%w: %q (valid formats: text, json, ndjson)", ErrInvalidOutputFormat, SanitizeSingleLine(raw))
	}
}

// ColorMode controls terminal ANSI color presentation in text mode.
type ColorMode string

const (
	ColorAuto   ColorMode = "auto"
	ColorAlways ColorMode = "always"
	ColorNever  ColorMode = "never"
)

// Shell identifies an explicitly supported shell for completion script generation.
type Shell string

const (
	ShellBash Shell = "bash"
	ShellZsh  Shell = "zsh"
	ShellFish Shell = "fish"
)

// SupportedShells returns the list of verified shells supported by rawgo-console.
func SupportedShells() []Shell {
	return []Shell{ShellBash, ShellZsh, ShellFish}
}

// EnvLookup resolves an environment variable key, returning (value, true) if present
// in the environment (even if value == ""), and ("", false) if unset.
type EnvLookup func(key string) (string, bool)

// MapEnv creates an injectable EnvLookup backed by an immutable copy of m.
func MapEnv(m map[string]string) EnvLookup {
	cp := make(map[string]string, len(m))
	for k, v := range m {
		cp[k] = v
	}
	return func(key string) (string, bool) {
		v, ok := cp[key]
		return v, ok
	}
}

// SecretReader reads a secret from an interactive terminal with echo disabled.
// If nil or unavailable, PromptSecret fails with ErrSecretInputUnavailable rather than falling back to echoed input.
type SecretReader func(ctx context.Context, prompt string, stderr io.Writer) ([]byte, error)

// CompletionCandidate represents a single shell completion suggestion.
type CompletionCandidate struct {
	Value       string `json:"value"`
	Description string `json:"description,omitempty"`
}

// CompletionRequest provides context to a dynamic CompletionProvider.
type CompletionRequest struct {
	CommandPath []string          // Resolved command path (e.g. ["app", "users", "create"])
	FlagName    string            // Non-empty when completing a flag value
	ArgName     string            // Non-empty when completing a positional argument
	ArgIndex    int               // 0-based positional argument index
	Prefix      string            // Current partial word being completed
	ParsedFlags map[string]string // Non-sensitive flags already parsed on the command line
}

// CompletionProvider dynamically supplies completion candidates within a bounded context timeout.
type CompletionProvider func(ctx context.Context, req CompletionRequest) ([]CompletionCandidate, error)

// FlagSpec defines a local or inherited (persistent) command-line flag.
type FlagSpec struct {
	Name        string   // Long name without leading "--" (required)
	Short       rune     // Optional single-character ASCII short flag (0 if none)
	Type        FlagType // Value type (defaults to TypeString if empty)
	Description string   // Human-readable help description
	Default     string   // Default value serialized as string (empty if none)
	EnvVar      string   // Optional explicit environment variable name
	Required    bool     // Fail validation if not provided via flag or env
	Persistent  bool     // Inherited by all subcommands
	Repeatable  bool     // Allow flag to be specified multiple times (automatic for slice/map types)
	Negatable   bool     // For TypeBool: also accept --no-<Name> to set false
	CSV         bool     // For TypeStringSlice / TypeIntSlice: split comma-separated values
	Choices     []string // Optional allowlist of valid string representations
	Sensitive   bool     // Redact default/value in help, errors, diagnostics, and completion
	Hidden      bool     // Omit from normal help and completion output
	Deprecated  string   // Deprecation warning message if non-empty
	Placeholder string   // Value placeholder in help (e.g. "<path>", "<duration>")
	Parser      func(string) (any, error)
	Validator   func(any) error
	Completer   CompletionProvider
}

func (f FlagSpec) effectiveType() FlagType {
	if f.Type == "" {
		return TypeString
	}
	return f.Type
}

func (f FlagSpec) isMultiValue() bool {
	t := f.effectiveType()
	return f.Repeatable || t == TypeStringSlice || t == TypeIntSlice || t == TypeKeyValue
}

func (f FlagSpec) isSensitive() bool {
	return f.Sensitive || IsSensitiveName(f.Name) || (f.EnvVar != "" && IsSensitiveName(f.EnvVar))
}

// ArgSpec defines a positional argument for a command.
type ArgSpec struct {
	Name        string   // Argument identifier (required, unique per command)
	Description string   // Help description
	Type        FlagType // Value type (defaults to TypeString if empty)
	Default     string   // Optional default for non-required arguments
	Required    bool     // Whether argument is mandatory
	Variadic    bool     // Whether this final argument accepts 0..N (or 1..N if Required) values
	Choices     []string // Optional allowlist of permitted values
	Sensitive   bool     // Redact in help/error diagnostics and skip completion
	Placeholder string   // Display token in usage synopsis
	Parser      func(string) (any, error)
	Validator   func(any) error
	Completer   CompletionProvider
}

func (a ArgSpec) effectiveType() FlagType {
	if a.Type == "" {
		return TypeString
	}
	return a.Type
}

func (a ArgSpec) isSensitive() bool {
	return a.Sensitive || IsSensitiveName(a.Name)
}

// Example documents a concrete invocation example in generated command help.
type Example struct {
	Description string `json:"description"`
	Command     string `json:"command"`
	Output      string `json:"output,omitempty"`
}

// HandlerFunc is the execution callback for a command or lifecycle hook.
type HandlerFunc func(ctx *CommandContext) error

// CleanupFunc is a cleanup callback invoked in reverse (LIFO) order after command execution.
type CleanupFunc func(ctx context.Context) error

// Command defines a root or nested command node in a command tree.
type Command struct {
	Name               string     // Canonical command token (required)
	Aliases            []string   // Alternative tokens that resolve to this command
	Summary            string     // Short one-line summary for parent subcommand listings
	Description        string     // Detailed multi-line description for command help
	Version            string     // Optional command/application version string
	Examples           []Example  // Usage examples included in help output
	Deprecated         string     // Deprecation message emitted when invoked
	Hidden             bool       // Omit from parent help listings and shell completion
	AllowFlagShadowing bool       // Explicitly permit re-declaring an ancestor's persistent flag
	Flags              []FlagSpec // Local and persistent flags declared on this command
	Args               []ArgSpec  // Positional arguments accepted by this command
	Subcommands        []*Command // Child commands

	PersistentPreRun  HandlerFunc // Runs top-down (root -> target) before PreRun and Handler
	PreRun            HandlerFunc // Runs immediately before Handler
	Handler           HandlerFunc // Main command execution logic (nil for pure group commands)
	PostRun           HandlerFunc // Runs after Handler succeeds
	PersistentPostRun HandlerFunc // Runs bottom-up (target -> root) after PostRun succeeds

	Cleanup           CleanupFunc // Runs if PreRun started (even if PreRun, Handler, or PostRun failed)
	PersistentCleanup CleanupFunc // Runs in reverse bottom-up order if PersistentPreRun started
}

// NewCommand constructs a new Command with the given name and summary.
func NewCommand(name, summary string) *Command {
	return &Command{
		Name:    strings.TrimSpace(name),
		Summary: strings.TrimSpace(summary),
	}
}

// AddCommand appends one or more child commands to c and returns c for chaining.
func (c *Command) AddCommand(cmds ...*Command) *Command {
	c.Subcommands = append(c.Subcommands, cmds...)
	return c
}

// AddFlag appends a FlagSpec to c and returns c for chaining.
func (c *Command) AddFlag(flag FlagSpec) *Command {
	c.Flags = append(c.Flags, flag)
	return c
}

// AddArg appends an ArgSpec to c and returns c for chaining.
func (c *Command) AddArg(arg ArgSpec) *Command {
	c.Args = append(c.Args, arg)
	return c
}

// StringFlag registers a string flag on c.
func (c *Command) StringFlag(name string, short rune, def string, desc string) *Command {
	return c.AddFlag(FlagSpec{Name: name, Short: short, Type: TypeString, Default: def, Description: desc})
}

// PersistentStringFlag registers an inherited string flag on c.
func (c *Command) PersistentStringFlag(name string, short rune, def string, desc string) *Command {
	return c.AddFlag(FlagSpec{Name: name, Short: short, Type: TypeString, Default: def, Description: desc, Persistent: true})
}

// BoolFlag registers a boolean flag on c.
func (c *Command) BoolFlag(name string, short rune, def bool, desc string) *Command {
	defStr := "false"
	if def {
		defStr = "true"
	}
	return c.AddFlag(FlagSpec{Name: name, Short: short, Type: TypeBool, Default: defStr, Description: desc})
}

// PersistentBoolFlag registers an inherited boolean flag on c.
func (c *Command) PersistentBoolFlag(name string, short rune, def bool, desc string) *Command {
	defStr := "false"
	if def {
		defStr = "true"
	}
	return c.AddFlag(FlagSpec{Name: name, Short: short, Type: TypeBool, Default: defStr, Description: desc, Persistent: true})
}

// IntFlag registers an int flag on c.
func (c *Command) IntFlag(name string, short rune, def int, desc string) *Command {
	return c.AddFlag(FlagSpec{Name: name, Short: short, Type: TypeInt, Default: strconv.Itoa(def), Description: desc})
}

// DurationFlag registers a time.Duration flag on c.
func (c *Command) DurationFlag(name string, short rune, def time.Duration, desc string) *Command {
	return c.AddFlag(FlagSpec{Name: name, Short: short, Type: TypeDuration, Default: def.String(), Description: desc})
}

// StringSliceFlag registers a repeatable string-slice flag on c.
func (c *Command) StringSliceFlag(name string, short rune, desc string) *Command {
	return c.AddFlag(FlagSpec{Name: name, Short: short, Type: TypeStringSlice, Repeatable: true, Description: desc})
}

// AppConfig configures parsing, output, and execution policies for an App.
type AppConfig struct {
	AllowShortBundles            bool          // Allow POSIX short-flag bundling (e.g. -abc for -a -b -c)
	AllowDuplicateScalarLastWins bool          // Allow repeating a non-slice scalar flag (last value wins); default false (rejects duplicates)
	AllowFlagShadowing           bool          // Allow child commands to shadow ancestor persistent flags globally
	StopAtFirstPositional        bool          // Treat all tokens after the first positional argument as positional
	DisableBuiltinHelp           bool          // Disable automatic --help/-h and "help" subcommand
	DisableBuiltinVersion        bool          // Disable automatic --version flag and "version" subcommand
	DisableBuiltinCompletion     bool          // Disable automatic "completion" and "__complete" subcommands
	DisableGlobalFormatFlags     bool          // Disable automatic inherited --format and --json flags
	JSONErrorsToStdout           bool          // Write structured JSON error envelopes to stdout in addition to / instead of stderr
	DefaultFormat                OutputFormat  // Default output format when not specified (defaults to FormatText)
	CompletionTimeout            time.Duration // Timeout for dynamic CompletionProvider callbacks (default 500ms)
	CleanupTimeout               time.Duration // Timeout given to cleanup hooks when parent context is cancelled (default 5s)
	EnvLookup                    EnvLookup     // Injectable environment lookup (nil means no process os.Environ access unless provided in RunRequest)
	SecretReader                 SecretReader  // Explicit non-echoing secret reader for PromptSecret
}

// App is an embeddable, concurrency-safe command-line application engine.
type App struct {
	mu            sync.RWMutex
	root          *Command
	config        AppConfig
	validated     bool
	validationErr error
}

// NewApp constructs a new App rooted at root with optional configuration.
func NewApp(root *Command, cfg ...AppConfig) *App {
	var c AppConfig
	if len(cfg) > 0 {
		c = cfg[0]
	}
	if c.DefaultFormat == "" {
		c.DefaultFormat = FormatText
	}
	if c.CompletionTimeout <= 0 {
		c.CompletionTimeout = 500 * time.Millisecond
	}
	if c.CleanupTimeout <= 0 {
		c.CleanupTimeout = 5 * time.Second
	}
	if root == nil {
		root = NewCommand("app", "")
	}
	return &App{
		root:   root,
		config: c,
	}
}

// Root returns the root command.
func (a *App) Root() *Command {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.root
}

// Config returns a copy of the App's configuration.
func (a *App) Config() AppConfig {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.config
}

// AddCommand registers one or more top-level subcommands on the App's root command.
func (a *App) AddCommand(cmds ...*Command) *App {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.root.AddCommand(cmds...)
	a.validated = false
	a.validationErr = nil
	return a
}

// Validate validates the entire command tree registration before execution.
// It checks command/alias names and collisions, flag names and shadowing, default value validity,
// positional argument ordering, and handler presence on leaf commands.
func (a *App) Validate() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.validationErr = validateCommandTree(a.root, a.config)
	a.validated = true
	return a.validationErr
}

func (a *App) ensureValidated() (*Command, AppConfig, error) {
	a.mu.RLock()
	if a.validated {
		root, cfg, err := a.root, a.config, a.validationErr
		a.mu.RUnlock()
		return root, cfg, err
	}
	a.mu.RUnlock()

	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.validated {
		a.validationErr = validateCommandTree(a.root, a.config)
		a.validated = true
	}
	return a.root, a.config, a.validationErr
}

func isValidIdentifierToken(s string) bool {
	if s == "" {
		return false
	}
	if strings.HasPrefix(s, "-") {
		return false
	}
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsControl(r) || r == '=' {
			return false
		}
	}
	return true
}

func isValidShortRune(r rune) bool {
	if r == 0 {
		return true
	}
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
}

func validateCommandTree(root *Command, cfg AppConfig) error {
	if root == nil {
		return newRegError("", "root command must not be nil", nil)
	}
	visited := make(map[*Command]bool)
	return validateCommandNode(root, nil, nil, cfg, visited, true)
}

func validateCommandNode(cmd *Command, path []string, inheritedFlags map[string]string, cfg AppConfig, visited map[*Command]bool, isRoot bool) error {
	if cmd == nil {
		return newRegError(strings.Join(path, " "), "nil subcommand in command tree", nil)
	}
	if visited[cmd] {
		return newRegError(strings.Join(path, " "), fmt.Sprintf("cyclic command reference detected at %q", cmd.Name), nil)
	}
	visited[cmd] = true
	defer delete(visited, cmd)

	if !isValidIdentifierToken(cmd.Name) {
		return newRegError(strings.Join(path, " "), fmt.Sprintf("invalid command name %q: must be non-empty, not start with '-', and contain no spaces, '=', or control characters", cmd.Name), nil)
	}

	cmdPath := append(append([]string(nil), path...), cmd.Name)
	cmdPathStr := strings.Join(cmdPath, " ")

	if !isRoot {
		if !cfg.DisableBuiltinHelp && cmd.Name == "help" {
			return newRegError(cmdPathStr, `command name "help" is reserved when built-in help is enabled`, nil)
		}
		if !cfg.DisableBuiltinCompletion && (cmd.Name == "__complete" || (len(path) == 1 && cmd.Name == "completion")) {
			return newRegError(cmdPathStr, fmt.Sprintf("command name %q is reserved when built-in completion is enabled", cmd.Name), nil)
		}
	}

	// Validate aliases on cmd itself
	aliasSeen := map[string]bool{cmd.Name: true}
	for _, al := range cmd.Aliases {
		if !isValidIdentifierToken(al) {
			return newRegError(cmdPathStr, fmt.Sprintf("invalid alias %q on command %q", al, cmd.Name), nil)
		}
		if aliasSeen[al] {
			return newRegError(cmdPathStr, fmt.Sprintf("duplicate alias %q on command %q", al, cmd.Name), nil)
		}
		aliasSeen[al] = true
	}

	// Leaf command check: must have either a Handler or at least one Subcommand
	if cmd.Handler == nil && len(cmd.Subcommands) == 0 {
		return newRegError(cmdPathStr, fmt.Sprintf("leaf command %q has neither a Handler nor any Subcommands", cmd.Name), nil)
	}

	// Validate flags on cmd
	localLong := make(map[string]bool)
	localShort := make(map[rune]string)
	nextInherited := make(map[string]string, len(inheritedFlags))
	for k, v := range inheritedFlags {
		nextInherited[k] = v
	}

	for _, fl := range cmd.Flags {
		if !isValidIdentifierToken(fl.Name) {
			return newRegError(cmdPathStr, fmt.Sprintf("invalid flag name %q on command %q", fl.Name, cmd.Name), nil)
		}
		if !isValidShortRune(fl.Short) {
			return newRegError(cmdPathStr, fmt.Sprintf("invalid short flag %q on flag --%s (must be ASCII alphanumeric)", string(fl.Short), fl.Name), nil)
		}
		if !cfg.DisableBuiltinHelp && (fl.Name == "help" || fl.Short == 'h') {
			return newRegError(cmdPathStr, fmt.Sprintf("flag --%s (-%c) conflicts with reserved built-in help flag", fl.Name, fl.Short), nil)
		}
		if isRoot && !cfg.DisableBuiltinVersion && cmd.Version != "" && fl.Name == "version" {
			return newRegError(cmdPathStr, `flag --version conflicts with reserved built-in version flag`, nil)
		}
		if !cfg.DisableGlobalFormatFlags && (fl.Name == "format" || fl.Name == "json") {
			return newRegError(cmdPathStr, fmt.Sprintf("flag --%s conflicts with built-in global output format flag (set DisableGlobalFormatFlags to override)", fl.Name), nil)
		}
		if fl.Negatable && fl.effectiveType() != TypeBool {
			return newRegError(cmdPathStr, fmt.Sprintf("non-boolean flag --%s cannot set Negatable=true", fl.Name), nil)
		}
		if localLong[fl.Name] {
			return newRegError(cmdPathStr, fmt.Sprintf("duplicate flag --%s on command %q", fl.Name, cmd.Name), nil)
		}
		localLong[fl.Name] = true
		if fl.Negatable {
			negName := "no-" + fl.Name
			if localLong[negName] {
				return newRegError(cmdPathStr, fmt.Sprintf("negated flag --%s collides with existing flag on command %q", negName, cmd.Name), nil)
			}
			localLong[negName] = true
		}
		if fl.Short != 0 {
			if prev, exists := localShort[fl.Short]; exists {
				return newRegError(cmdPathStr, fmt.Sprintf("duplicate short flag -%c between --%s and --%s on command %q", fl.Short, prev, fl.Name, cmd.Name), nil)
			}
			localShort[fl.Short] = fl.Name
		}

		// Check shadowing against inherited persistent flags from ancestors
		allowShadow := cfg.AllowFlagShadowing || cmd.AllowFlagShadowing
		if ancestorCmd, shadowed := inheritedFlags["--"+fl.Name]; shadowed && !allowShadow {
			return newRegError(cmdPathStr, fmt.Sprintf("%v: flag --%s on %q shadows persistent flag from ancestor %q", ErrFlagShadowing, fl.Name, cmd.Name, ancestorCmd), ErrFlagShadowing)
		}
		if fl.Short != 0 {
			if ancestorCmd, shadowed := inheritedFlags["-"+string(fl.Short)]; shadowed && !allowShadow {
				return newRegError(cmdPathStr, fmt.Sprintf("%v: short flag -%c on %q shadows persistent short flag from ancestor %q", ErrFlagShadowing, fl.Short, cmd.Name, ancestorCmd), ErrFlagShadowing)
			}
		}

		// Validate type and default value
		if fl.effectiveType() == TypeCustom && fl.Parser == nil {
			return newRegError(cmdPathStr, fmt.Sprintf("flag --%s has TypeCustom but nil Parser", fl.Name), nil)
		}
		if fl.Default != "" {
			if _, err := parseTypedValue(fl.Default, fl.effectiveType(), fl.CSV, fl.Choices, fl.Parser, fl.Validator); err != nil {
				return newRegError(cmdPathStr, fmt.Sprintf("invalid default value %q for flag --%s: %v", RedactValue(fl.Name, fl.Default, fl.isSensitive()), fl.Name, err), err)
			}
		}

		if fl.Persistent {
			nextInherited["--"+fl.Name] = cmdPathStr
			if fl.Short != 0 {
				nextInherited["-"+string(fl.Short)] = cmdPathStr
			}
		}
	}

	// Validate positional arguments on cmd
	argNames := make(map[string]bool)
	seenOptional := false
	for i, arg := range cmd.Args {
		if !isValidIdentifierToken(arg.Name) {
			return newRegError(cmdPathStr, fmt.Sprintf("invalid positional argument name %q on command %q", arg.Name, cmd.Name), nil)
		}
		if argNames[arg.Name] {
			return newRegError(cmdPathStr, fmt.Sprintf("duplicate positional argument name %q on command %q", arg.Name, cmd.Name), nil)
		}
		argNames[arg.Name] = true

		if arg.Required && seenOptional {
			return newRegError(cmdPathStr, fmt.Sprintf("required positional argument %q cannot follow optional positional argument on command %q", arg.Name, cmd.Name), nil)
		}
		if !arg.Required {
			seenOptional = true
		}
		if arg.Variadic && i != len(cmd.Args)-1 {
			return newRegError(cmdPathStr, fmt.Sprintf("variadic positional argument %q must be the final argument on command %q", arg.Name, cmd.Name), nil)
		}
		if arg.effectiveType() == TypeCustom && arg.Parser == nil {
			return newRegError(cmdPathStr, fmt.Sprintf("positional argument %q has TypeCustom but nil Parser", arg.Name), nil)
		}
		if arg.Default != "" {
			if arg.Required {
				return newRegError(cmdPathStr, fmt.Sprintf("required positional argument %q cannot also specify a Default value", arg.Name), nil)
			}
			if _, err := parseTypedValue(arg.Default, arg.effectiveType(), false, arg.Choices, arg.Parser, arg.Validator); err != nil {
				return newRegError(cmdPathStr, fmt.Sprintf("invalid default value for positional argument %q: %v", arg.Name, err), err)
			}
		}
	}

	// Validate child command and alias uniqueness within this parent
	childTokens := make(map[string]string)
	for _, sub := range cmd.Subcommands {
		if sub == nil {
			return newRegError(cmdPathStr, fmt.Sprintf("nil child command registered under %q", cmd.Name), nil)
		}
		if prev, exists := childTokens[sub.Name]; exists {
			return newRegError(cmdPathStr, fmt.Sprintf("subcommand name %q under %q collides with %q", sub.Name, cmd.Name, prev), nil)
		}
		childTokens[sub.Name] = "command:" + sub.Name
		for _, al := range sub.Aliases {
			if prev, exists := childTokens[al]; exists {
				return newRegError(cmdPathStr, fmt.Sprintf("subcommand alias %q on %q under %q collides with %q", al, sub.Name, cmd.Name, prev), nil)
			}
			childTokens[al] = "alias:" + sub.Name
		}
		if err := validateCommandNode(sub, cmdPath, nextInherited, cfg, visited, false); err != nil {
			return err
		}
	}

	return nil
}

func newRegError(command, msg string, cause error) *Error {
	return &Error{
		Code:     CodeRegistrationError,
		Category: CategoryConfiguration,
		Message:  SanitizeTerminalText(msg),
		Exit:     ExitConfigError,
		Command:  command,
		Sentinel: ErrRegistration,
		Cause:    cause,
	}
}
