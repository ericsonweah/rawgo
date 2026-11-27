package console

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"
)

// RunRequest configures a single isolated command execution.
// None of Stdin, Stdout, or Stderr are ever closed by Execute.
type RunRequest struct {
	Args               []string     // Pre-tokenized command-line arguments (excluding argv[0] program name)
	Stdin              io.Reader    // Input stream (defaults to empty reader if nil)
	Stdout             io.Writer    // Standard output stream (defaults to io.Discard if nil)
	Stderr             io.Writer    // Standard error stream (defaults to io.Discard if nil)
	Env                EnvLookup    // Optional environment lookup (overrides AppConfig.EnvLookup if non-nil)
	Format             OutputFormat // Optional initial format override
	Color              ColorMode    // Optional color presentation mode (ColorAuto, ColorAlways, ColorNever)
	IsTerminal         bool         // Whether Stdin/Stdout are attached to an interactive terminal
	NonInteractive     bool         // Explicitly forbid interactive prompts (fails with ErrNonInteractive)
	SecretReader       SecretReader // Explicit non-echoing secret reader for PromptSecret
	CleanupTimeout     time.Duration
	JSONErrorsToStdout bool
}

// ResponseEnvelope is the canonical structured JSON document emitted in FormatJSON mode.
type ResponseEnvelope struct {
	SchemaVersion string        `json:"schema_version"`
	OK            bool          `json:"ok"`
	Command       string        `json:"command,omitempty"`
	ExitCode      int           `json:"exit_code"`
	Data          any           `json:"data,omitempty"`
	Warnings      []string      `json:"warnings,omitempty"`
	Error         *ErrorPayload `json:"error,omitempty"`
}

// ErrorPayload represents the structured error object in JSON/NDJSON envelopes.
type ErrorPayload struct {
	Code     string         `json:"code"`
	Category string         `json:"category"`
	Message  string         `json:"message"`
	Hint     string         `json:"hint,omitempty"`
	Details  map[string]any `json:"details,omitempty"`
}

// StreamRecordEnvelope is the per-line JSON envelope emitted in FormatNDJSON streaming mode.
type StreamRecordEnvelope struct {
	SchemaVersion string        `json:"schema_version"`
	Type          string        `json:"type"` // "record" or "error"
	Sequence      uint64        `json:"seq"`
	Command       string        `json:"command,omitempty"`
	Data          any           `json:"data,omitempty"`
	Error         *ErrorPayload `json:"error,omitempty"`
}

// Result captures the complete outcome of an App.Execute invocation.
type Result struct {
	ExitCode           int
	CommandPath        []string
	Format             OutputFormat
	Err                error
	CleanupErr         error
	OutputErr          error
	Envelope           *ResponseEnvelope
	HelpRendered       bool
	VersionRendered    bool
	CompletionRendered bool
}

type checkedWriter struct {
	mu       sync.Mutex
	w        io.Writer
	firstErr error
	written  int64
}

func newCheckedWriter(w io.Writer) *checkedWriter {
	if w == nil {
		w = io.Discard
	}
	return &checkedWriter{w: w}
}

func (cw *checkedWriter) Write(p []byte) (int, error) {
	cw.mu.Lock()
	defer cw.mu.Unlock()
	if cw.firstErr != nil {
		return 0, cw.firstErr
	}
	n, err := cw.w.Write(p)
	cw.written += int64(n)
	if err != nil {
		if IsBrokenPipeError(err) {
			cw.firstErr = fmt.Errorf("%w: %v", ErrBrokenPipe, err)
		} else {
			cw.firstErr = err
		}
		return n, cw.firstErr
	}
	return n, nil
}

func (cw *checkedWriter) Err() error {
	cw.mu.Lock()
	defer cw.mu.Unlock()
	return cw.firstErr
}

type signalCancelCause struct {
	sig os.Signal
}

func (s signalCancelCause) Error() string {
	return fmt.Sprintf("console: interrupted by signal %v", s.sig)
}

// WithSignalContext returns a context that is cancelled when any of the specified OS signals
// (defaulting to os.Interrupt and syscall.SIGTERM if none are provided) is received.
// Calling the returned CancelFunc unregisters the signal notification immediately, preventing leaks.
func WithSignalContext(parent context.Context, sigs ...os.Signal) (context.Context, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	if len(sigs) == 0 {
		sigs = []os.Signal{os.Interrupt, syscall.SIGTERM}
	}
	ctx, cancelCause := context.WithCancelCause(parent)
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, sigs...)
	doneCh := make(chan struct{})

	go func() {
		select {
		case sig := <-sigCh:
			cancelCause(signalCancelCause{sig: sig})
		case <-ctx.Done():
		case <-doneCh:
		}
	}()

	stop := func() {
		signal.Stop(sigCh)
		select {
		case <-doneCh:
		default:
			close(doneCh)
		}
		cancelCause(context.Canceled)
	}
	return ctx, stop
}

// SignalFromContext returns the OS signal that caused ctx to be cancelled, or nil.
func SignalFromContext(ctx context.Context) os.Signal {
	if ctx == nil {
		return nil
	}
	cause := context.Cause(ctx)
	var sc signalCancelCause
	if errors.As(cause, &sc) {
		return sc.sig
	}
	return nil
}

// CommandContext holds all isolated per-invocation state for a running command.
type CommandContext struct {
	ctx          context.Context
	app          *App
	cmd          *Command
	parsed       *parseResult
	req          RunRequest
	stdout       *checkedWriter
	stderr       *checkedWriter
	stdinReader  *bufio.Reader
	mu           sync.Mutex
	cleanups     []CleanupFunc
	renderedJSON bool
	renderedData any
	streamSeq    uint64
	warnings     []string
}

// Context returns the invocation's context.Context.
func (c *CommandContext) Context() context.Context {
	return c.ctx
}

// App returns the owning App instance.
func (c *CommandContext) App() *App {
	return c.app
}

// Command returns the resolved target Command.
func (c *CommandContext) Command() *Command {
	return c.cmd
}

// CommandPath returns the resolved command path slice (e.g. ["app", "users", "create"]).
func (c *CommandContext) CommandPath() []string {
	if c.parsed == nil {
		return nil
	}
	return append([]string(nil), c.parsed.CommandPath...)
}

// Format returns the active output format (FormatText, FormatJSON, or FormatNDJSON).
func (c *CommandContext) Format() OutputFormat {
	if c.parsed == nil || c.parsed.Format == "" {
		return FormatText
	}
	return c.parsed.Format
}

// Stdin returns the configured input stream.
func (c *CommandContext) Stdin() io.Reader {
	if c.req.Stdin == nil {
		return bytes.NewReader(nil)
	}
	return c.req.Stdin
}

// Stdout returns the tracked standard output writer.
func (c *CommandContext) Stdout() io.Writer {
	return c.stdout
}

// Stderr returns the tracked standard error writer.
func (c *CommandContext) Stderr() io.Writer {
	return c.stderr
}

// IsInteractive reports whether interactive prompts are allowed for this invocation.
func (c *CommandContext) IsInteractive() bool {
	if c.req.NonInteractive {
		return false
	}
	if c.req.Env != nil {
		if v, ok := c.req.Env("RAWGO_NON_INTERACTIVE"); ok && (v == "1" || strings.EqualFold(v, "true")) {
			return false
		}
	}
	return c.req.Stdin != nil
}

// ColorEnabled reports whether ANSI color codes should be emitted in text mode.
// It honors explicit ColorAlways/ColorNever overrides first, then checks the
// published NO_COLOR convention (present and non-empty disables automatic color).
func (c *CommandContext) ColorEnabled() bool {
	if c.Format() != FormatText {
		return false
	}
	switch c.req.Color {
	case ColorAlways:
		return true
	case ColorNever:
		return false
	}
	if c.req.Env != nil {
		if val, noColorExists := c.req.Env("NO_COLOR"); noColorExists && val != "" {
			return false
		}
	}
	return c.req.IsTerminal
}

// OnCleanup registers a cleanup callback to run in reverse (LIFO) order after command execution.
func (c *CommandContext) OnCleanup(fn CleanupFunc) {
	if fn == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cleanups = append(c.cleanups, fn)
}

// IsSet reports whether the named flag was explicitly set via CLI flag or environment variable.
func (c *CommandContext) IsSet(name string) bool {
	if c.parsed == nil {
		return false
	}
	rf, ok := c.parsed.Flags[name]
	return ok && rf.IsSet
}

// ValueSource returns the origin (ValueSourceFlag, ValueSourceEnv, ValueSourceDefault, ValueSourceUnset) of a flag.
func (c *CommandContext) ValueSource(name string) ValueSource {
	if c.parsed == nil {
		return ValueSourceUnset
	}
	rf, ok := c.parsed.Flags[name]
	if !ok {
		return ValueSourceUnset
	}
	return rf.Source
}

// Value returns the untyped parsed value of a flag.
func (c *CommandContext) Value(name string) (any, bool) {
	if c.parsed == nil {
		return nil, false
	}
	rf, ok := c.parsed.Flags[name]
	if !ok {
		return nil, false
	}
	return rf.Value, true
}

// String returns the string value of a flag (or "" if not found).
func (c *CommandContext) String(name string) string {
	v, ok := c.Value(name)
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

// Bool returns the boolean value of a flag.
func (c *CommandContext) Bool(name string) bool {
	v, ok := c.Value(name)
	if !ok || v == nil {
		return false
	}
	if b, ok := v.(bool); ok {
		return b
	}
	return false
}

// Int returns the int value of a flag.
func (c *CommandContext) Int(name string) int {
	v, ok := c.Value(name)
	if !ok || v == nil {
		return 0
	}
	if iv, ok := v.(int); ok {
		return iv
	}
	return 0
}

// Int64 returns the int64 value of a flag.
func (c *CommandContext) Int64(name string) int64 {
	v, ok := c.Value(name)
	if !ok || v == nil {
		return 0
	}
	switch n := v.(type) {
	case int64:
		return n
	case int:
		return int64(n)
	default:
		return 0
	}
}

// Uint returns the uint value of a flag.
func (c *CommandContext) Uint(name string) uint {
	v, ok := c.Value(name)
	if !ok || v == nil {
		return 0
	}
	if u, ok := v.(uint); ok {
		return u
	}
	return 0
}

// Uint64 returns the uint64 value of a flag.
func (c *CommandContext) Uint64(name string) uint64 {
	v, ok := c.Value(name)
	if !ok || v == nil {
		return 0
	}
	switch n := v.(type) {
	case uint64:
		return n
	case uint:
		return uint64(n)
	default:
		return 0
	}
}

// Float64 returns the float64 value of a flag.
func (c *CommandContext) Float64(name string) float64 {
	v, ok := c.Value(name)
	if !ok || v == nil {
		return 0
	}
	if f, ok := v.(float64); ok {
		return f
	}
	return 0
}

// Duration returns the time.Duration value of a flag.
func (c *CommandContext) Duration(name string) time.Duration {
	v, ok := c.Value(name)
	if !ok || v == nil {
		return 0
	}
	if d, ok := v.(time.Duration); ok {
		return d
	}
	return 0
}

// StringSlice returns a defensive copy of a []string flag value.
func (c *CommandContext) StringSlice(name string) []string {
	v, ok := c.Value(name)
	if !ok || v == nil {
		return nil
	}
	if s, ok := v.([]string); ok {
		return append([]string(nil), s...)
	}
	return nil
}

// IntSlice returns a defensive copy of a []int flag value.
func (c *CommandContext) IntSlice(name string) []int {
	v, ok := c.Value(name)
	if !ok || v == nil {
		return nil
	}
	if s, ok := v.([]int); ok {
		return append([]int(nil), s...)
	}
	return nil
}

// KeyValue returns a defensive copy of a map[string]string flag value.
func (c *CommandContext) KeyValue(name string) map[string]string {
	v, ok := c.Value(name)
	if !ok || v == nil {
		return nil
	}
	if m, ok := v.(map[string]string); ok {
		cp := make(map[string]string, len(m))
		for k, val := range m {
			cp[k] = val
		}
		return cp
	}
	return nil
}

// RedactedFlagsSnapshot returns a map of all active flag values with sensitive flags masked as "[REDACTED]".
func (c *CommandContext) RedactedFlagsSnapshot() map[string]any {
	if c.parsed == nil {
		return nil
	}
	out := make(map[string]any, len(c.parsed.Flags))
	for name, rf := range c.parsed.Flags {
		if rf.Spec.isSensitive() {
			if rf.IsSet || rf.Spec.Default != "" {
				out[name] = RedactedPlaceholder
			} else {
				out[name] = ""
			}
			continue
		}
		out[name] = rf.Value
	}
	return out
}

// Args returns all raw positional arguments passed to the command.
func (c *CommandContext) Args() []string {
	if c.parsed == nil {
		return nil
	}
	return append([]string(nil), c.parsed.PositionalStrings...)
}

// NArg returns the number of raw positional arguments.
func (c *CommandContext) NArg() int {
	if c.parsed == nil {
		return 0
	}
	return len(c.parsed.PositionalStrings)
}

// Arg returns the i-th raw positional argument, or "" if out of range.
func (c *CommandContext) Arg(i int) string {
	if c.parsed == nil || i < 0 || i >= len(c.parsed.PositionalStrings) {
		return ""
	}
	return c.parsed.PositionalStrings[i]
}

// ArgValue returns the typed value of a named positional argument.
func (c *CommandContext) ArgValue(name string) (any, bool) {
	if c.parsed == nil {
		return nil, false
	}
	ra, ok := c.parsed.Args[name]
	if !ok {
		return nil, false
	}
	return ra.Value, true
}

// ArgString returns the string value of a named positional argument.
func (c *CommandContext) ArgString(name string) string {
	v, ok := c.ArgValue(name)
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

// ArgInt returns the int value of a named positional argument.
func (c *CommandContext) ArgInt(name string) int {
	v, ok := c.ArgValue(name)
	if !ok || v == nil {
		return 0
	}
	if iv, ok := v.(int); ok {
		return iv
	}
	return 0
}

// ArgStringSlice returns the []string value of a variadic positional argument.
func (c *CommandContext) ArgStringSlice(name string) []string {
	v, ok := c.ArgValue(name)
	if !ok || v == nil {
		return nil
	}
	if s, ok := v.([]string); ok {
		return append([]string(nil), s...)
	}
	return nil
}

// ArgIntSlice returns the []int value of a variadic int positional argument.
func (c *CommandContext) ArgIntSlice(name string) []int {
	v, ok := c.ArgValue(name)
	if !ok || v == nil {
		return nil
	}
	if s, ok := v.([]int); ok {
		return append([]int(nil), s...)
	}
	return nil
}

// Print writes formatted plain text to stdout.
func (c *CommandContext) Print(a ...any) error {
	_, err := fmt.Fprint(c.stdout, a...)
	return err
}

// Println writes a line of plain text to stdout.
func (c *CommandContext) Println(a ...any) error {
	_, err := fmt.Fprintln(c.stdout, a...)
	return err
}

// Printf writes formatted plain text to stdout.
func (c *CommandContext) Printf(format string, a ...any) error {
	_, err := fmt.Fprintf(c.stdout, format, a...)
	return err
}

// Diagf writes diagnostic or progress information to stderr, keeping stdout clean in JSON/NDJSON modes.
func (c *CommandContext) Diagf(format string, a ...any) error {
	msg := SanitizeTerminalText(fmt.Sprintf(format, a...))
	if !strings.HasSuffix(msg, "\n") {
		msg += "\n"
	}
	_, err := io.WriteString(c.stderr, msg)
	return err
}

// Render provides the structured rendering boundary for commands supporting both human-readable
// text output and machine-readable JSON/NDJSON output.
//
// In FormatText mode, if textRenderer is non-nil it writes human-readable output to stdout;
// otherwise data is printed with fmt.Fprintln.
// In FormatJSON mode, data is wrapped in a canonical ResponseEnvelope and emitted to stdout
// as a single complete JSON document.
// In FormatNDJSON mode, data is emitted as a StreamRecordEnvelope line via EmitRecord.
func (c *CommandContext) Render(data any, textRenderer func(w io.Writer) error) error {
	switch c.Format() {
	case FormatJSON:
		c.mu.Lock()
		c.renderedJSON = true
		c.renderedData = data
		c.mu.Unlock()
		return nil
	case FormatNDJSON:
		return c.EmitRecord(data)
	default:
		if textRenderer != nil {
			return textRenderer(c.stdout)
		}
		_, err := fmt.Fprintln(c.stdout, data)
		return err
	}
}

// EmitRecord writes a single streaming item in FormatNDJSON mode (or FormatJSON / FormatText).
func (c *CommandContext) EmitRecord(record any) error {
	c.mu.Lock()
	c.streamSeq++
	seq := c.streamSeq
	cmdStr := ""
	if c.parsed != nil {
		cmdStr = strings.Join(c.parsed.CommandPath, " ")
	}
	c.mu.Unlock()

	if c.Format() == FormatText {
		_, err := fmt.Fprintln(c.stdout, record)
		return err
	}

	env := StreamRecordEnvelope{
		SchemaVersion: SchemaVersion,
		Type:          "record",
		Sequence:      seq,
		Command:       cmdStr,
		Data:          record,
	}
	raw, err := json.Marshal(env)
	if err != nil {
		return &Error{
			Code:     CodeOutputError,
			Category: CategoryOutput,
			Message:  fmt.Sprintf("failed to encode NDJSON stream record %d: %v", seq, err),
			Exit:     ExitOutputError,
			Command:  cmdStr,
			Sentinel: ErrOutputWrite,
			Cause:    err,
		}
	}
	raw = append(raw, '\n')
	_, wErr := c.stdout.Write(raw)
	return wErr
}

// PromptInput explicitly prompts the user for a single line of text from Stdin.
// It fails with ErrNonInteractive if NonInteractive is set or Stdin is nil,
// respects context cancellation, and fails with ErrInputEOF if EOF is reached before any input.
func (c *CommandContext) PromptInput(prompt string) (string, error) {
	if !c.IsInteractive() {
		return "", &Error{
			Code:     CodeNonInteractive,
			Category: CategoryInput,
			Message:  "interactive input requested in non-interactive execution mode",
			Exit:     ExitError,
			Command:  strings.Join(c.CommandPath(), " "),
			Sentinel: ErrNonInteractive,
		}
	}
	if err := c.ctx.Err(); err != nil {
		return "", err
	}
	if prompt != "" {
		if _, err := io.WriteString(c.stderr, SanitizeTerminalText(prompt)); err != nil {
			return "", err
		}
	}
	line, err := c.readLineContext()
	if err != nil {
		return "", err
	}
	return SanitizeSingleLine(line), nil
}

// PromptConfirm explicitly asks a yes/no confirmation question on Stderr and reads the answer from Stdin.
func (c *CommandContext) PromptConfirm(prompt string, defaultYes bool) (bool, error) {
	suffix := " [y/N]: "
	if defaultYes {
		suffix = " [Y/n]: "
	}
	line, err := c.PromptInput(prompt + suffix)
	if err != nil {
		return false, err
	}
	trimmed := strings.ToLower(strings.TrimSpace(line))
	if trimmed == "" {
		return defaultYes, nil
	}
	switch trimmed {
	case "y", "yes":
		return true, nil
	case "n", "no":
		return false, nil
	default:
		return false, NewUsageError(
			CodeValidationFailed,
			ErrValidationFailed,
			strings.Join(c.CommandPath(), " "),
			fmt.Sprintf("invalid confirmation response %q (expected y/yes or n/no)", SanitizeSingleLine(line)),
			"",
			nil,
			nil,
		)
	}
}

// PromptSecret explicitly reads a secret value using an injected non-echoing SecretReader.
// It NEVER falls back to echoed Stdin reading when no SecretReader is configured.
func (c *CommandContext) PromptSecret(prompt string) (string, error) {
	if !c.IsInteractive() {
		return "", &Error{
			Code:     CodeNonInteractive,
			Category: CategoryInput,
			Message:  "secret prompt disallowed in non-interactive execution mode",
			Exit:     ExitError,
			Command:  strings.Join(c.CommandPath(), " "),
			Sentinel: ErrNonInteractive,
		}
	}
	if err := c.ctx.Err(); err != nil {
		return "", err
	}
	sr := c.req.SecretReader
	if sr == nil && c.app != nil {
		sr = c.app.Config().SecretReader
	}
	if sr == nil {
		return "", &Error{
			Code:     CodeSecretInputUnavailable,
			Category: CategoryInput,
			Message:  "secret entry requires a configured SecretReader with terminal echo disabled; refusing to fall back to echoed stdin",
			Exit:     ExitError,
			Command:  strings.Join(c.CommandPath(), " "),
			Hint:     "supply SecretReader in RunRequest/AppConfig or provide the secret via a file/environment binding",
			Sentinel: ErrSecretInputUnavailable,
		}
	}
	raw, err := sr(c.ctx, SanitizeTerminalText(prompt), c.stderr)
	if err != nil {
		return "", err
	}
	return strings.TrimRight(string(raw), "\r\n"), nil
}

func (c *CommandContext) readLineContext() (string, error) {
	c.mu.Lock()
	if c.stdinReader == nil {
		c.stdinReader = bufio.NewReader(c.Stdin())
	}
	rdr := c.stdinReader
	c.mu.Unlock()

	type readRes struct {
		line string
		err  error
	}
	ch := make(chan readRes, 1)
	go func() {
		s, err := rdr.ReadString('\n')
		ch <- readRes{line: s, err: err}
	}()

	select {
	case <-c.ctx.Done():
		return "", c.ctx.Err()
	case r := <-ch:
		if r.err != nil {
			if errors.Is(r.err, io.EOF) {
				if r.line != "" {
					return strings.TrimRight(r.line, "\r\n"), nil
				}
				return "", &Error{
					Code:     CodeInputEOF,
					Category: CategoryInput,
					Message:  "unexpected EOF while waiting for interactive input",
					Exit:     ExitError,
					Command:  strings.Join(c.CommandPath(), " "),
					Sentinel: ErrInputEOF,
					Cause:    io.EOF,
				}
			}
			return "", r.err
		}
		return strings.TrimRight(r.line, "\r\n"), nil
	}
}

// Run is a convenience wrapper around Execute that returns the process exit code.
func (a *App) Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	res := a.Execute(ctx, RunRequest{
		Args:   args,
		Stdout: stdout,
		Stderr: stderr,
	})
	return res.ExitCode
}

// Execute runs the command tree for req with full context propagation, LIFO cleanup guarantees,
// write/broken-pipe verification, and structured output formatting.
// It never calls os.Exit, log.Fatal, or closes caller-owned streams.
func (a *App) Execute(ctx context.Context, req RunRequest) Result {
	if ctx == nil {
		ctx = context.Background()
	}

	root, cfg, regErr := a.ensureValidated()

	stdout := newCheckedWriter(req.Stdout)
	stderr := newCheckedWriter(req.Stderr)

	env := req.Env
	if env == nil {
		env = cfg.EnvLookup
	}

	// Step 1: Detect early output format so even registration, pre-cancellation, or parse failures
	// honor --format=json / --json / RAWGO_OUTPUT_FORMAT.
	earlyFormat, _, fmtErr := detectEarlyOutputFormat(req.Args, env, cfg, req.Format)

	// Step 2: Check command tree registration before executing anything.
	if regErr != nil {
		return a.finalizeResult(ctx, nil, earlyFormat, req, cfg, stdout, stderr, regErr, nil)
	}

	// Step 3: If format detection itself failed (e.g. --format=xml), report it now.
	if fmtErr != nil {
		return a.finalizeResult(ctx, []string{root.Name}, earlyFormat, req, cfg, stdout, stderr, fmtErr, nil)
	}

	// Step 4: Check built-in shell completion commands ("__complete" and "completion")
	// before normal parsing so completion works even when flags/args on the command line are partial!
	if !cfg.DisableBuiltinCompletion && len(req.Args) > 0 {
		if req.Args[0] == "__complete" {
			return a.executeBuiltinCompleteProtocol(ctx, root, cfg, req.Args[1:], stdout, stderr)
		}
		if req.Args[0] == "completion" && findSubcommand(root, "completion") == nil {
			return a.executeBuiltinCompletionScript(ctx, root, cfg, req.Args[1:], earlyFormat, req, stdout, stderr)
		}
	}

	// Step 5: Parse arguments, resolve command lineage, flags, env bindings, and positional args.
	parsed, parseErr := parseInvocation(root, req.Args, env, cfg, earlyFormat)
	cmdPath := []string{root.Name}
	if parsed != nil && len(parsed.CommandPath) > 0 {
		cmdPath = parsed.CommandPath
		if parsed.Format != "" {
			earlyFormat = parsed.Format
		}
	}
	if parseErr != nil {
		return a.finalizeResult(ctx, cmdPath, earlyFormat, req, cfg, stdout, stderr, parseErr, parsed)
	}

	// Step 6: Short-circuit Help and Version requests without running any PreRun hooks or Handler!
	if parsed.HelpRequested {
		helpText := RenderCommandHelp(root, parsed.Lineage, cfg)
		if earlyFormat == FormatJSON {
			envDoc := &ResponseEnvelope{
				SchemaVersion: SchemaVersion,
				OK:            true,
				Command:       strings.Join(cmdPath, " "),
				ExitCode:      ExitOK,
				Data: map[string]any{
					"help":    helpText,
					"command": strings.Join(cmdPath, " "),
				},
			}
			_ = writeJSONEnvelope(stdout, envDoc)
			if outErr := checkStreams(stdout, stderr); outErr != nil {
				return Result{ExitCode: ExitOutputError, CommandPath: cmdPath, Format: earlyFormat, Err: outErr, OutputErr: outErr, HelpRendered: true}
			}
			return Result{ExitCode: ExitOK, CommandPath: cmdPath, Format: earlyFormat, Envelope: envDoc, HelpRendered: true}
		}
		_, _ = io.WriteString(stdout, helpText)
		if outErr := checkStreams(stdout, stderr); outErr != nil {
			return Result{ExitCode: ExitOutputError, CommandPath: cmdPath, Format: earlyFormat, Err: outErr, OutputErr: outErr, HelpRendered: true}
		}
		return Result{ExitCode: ExitOK, CommandPath: cmdPath, Format: earlyFormat, HelpRendered: true}
	}

	if parsed.VersionRequested {
		verStr := strings.TrimSpace(root.Version)
		if earlyFormat == FormatJSON {
			envDoc := &ResponseEnvelope{
				SchemaVersion: SchemaVersion,
				OK:            true,
				Command:       root.Name,
				ExitCode:      ExitOK,
				Data: map[string]any{
					"name":    root.Name,
					"version": verStr,
				},
			}
			_ = writeJSONEnvelope(stdout, envDoc)
			if outErr := checkStreams(stdout, stderr); outErr != nil {
				return Result{ExitCode: ExitOutputError, CommandPath: cmdPath, Format: earlyFormat, Err: outErr, OutputErr: outErr, VersionRendered: true}
			}
			return Result{ExitCode: ExitOK, CommandPath: cmdPath, Format: earlyFormat, Envelope: envDoc, VersionRendered: true}
		}
		_, _ = fmt.Fprintf(stdout, "%s version %s\n", root.Name, verStr)
		if outErr := checkStreams(stdout, stderr); outErr != nil {
			return Result{ExitCode: ExitOutputError, CommandPath: cmdPath, Format: earlyFormat, Err: outErr, OutputErr: outErr, VersionRendered: true}
		}
		return Result{ExitCode: ExitOK, CommandPath: cmdPath, Format: earlyFormat, VersionRendered: true}
	}

	// Step 7: Check pre-cancelled context before starting any lifecycle hooks or handlers.
	if err := ctx.Err(); err != nil {
		return a.finalizeResult(ctx, cmdPath, earlyFormat, req, cfg, stdout, stderr, classifyContextError(ctx, err, strings.Join(cmdPath, " ")), parsed)
	}

	// Emit deprecation warnings to stderr in text mode, or collect them in JSON mode
	cmdCtx := &CommandContext{
		ctx:      ctx,
		app:      a,
		cmd:      parsed.Target,
		parsed:   parsed,
		req:      req,
		stdout:   stdout,
		stderr:   stderr,
		warnings: append([]string(nil), parsed.DeprecatedNotices...),
	}
	if earlyFormat == FormatText {
		for _, w := range cmdCtx.warnings {
			_ = cmdCtx.Diagf("warning: %s", w)
		}
	}

	// Step 8: Execute lifecycle hooks with strict ordering and LIFO cleanup guarantees:
	// 1. PersistentPreRun top-down (root -> ... -> target); each started command with a PersistentCleanup pushes it to the LIFO cleanup stack.
	// 2. Target PreRun; if Target has a Cleanup hook, push it to the LIFO cleanup stack before PreRun executes.
	// 3. Target Handler.
	// 4. Target PostRun (only if Handler succeeded and ctx is not cancelled).
	// 5. PersistentPostRun bottom-up (target -> ... -> root, only if PostRun succeeded and ctx is not cancelled).
	// 6. All registered OnCleanup, Cleanup, and PersistentCleanup callbacks in reverse (LIFO) order!
	var execErr error

	for _, node := range parsed.Lineage {
		if err := ctx.Err(); err != nil {
			execErr = classifyContextError(ctx, err, strings.Join(cmdPath, " "))
			break
		}
		if node.PersistentPreRun != nil || node.PersistentCleanup != nil {
			if node.PersistentCleanup != nil {
				cmdCtx.OnCleanup(node.PersistentCleanup)
			}
			if node.PersistentPreRun != nil {
				if err := node.PersistentPreRun(cmdCtx); err != nil {
					execErr = err
					break
				}
			}
		}
	}

	target := parsed.Target
	if execErr == nil {
		if err := ctx.Err(); err != nil {
			execErr = classifyContextError(ctx, err, strings.Join(cmdPath, " "))
		} else if target.PreRun != nil || target.Cleanup != nil {
			if target.Cleanup != nil {
				cmdCtx.OnCleanup(target.Cleanup)
			}
			if target.PreRun != nil {
				execErr = target.PreRun(cmdCtx)
			}
		}
	}

	if execErr == nil {
		if err := ctx.Err(); err != nil {
			execErr = classifyContextError(ctx, err, strings.Join(cmdPath, " "))
		} else if target.Handler != nil {
			execErr = target.Handler(cmdCtx)
		}
	}

	if execErr == nil {
		if err := ctx.Err(); err != nil {
			execErr = classifyContextError(ctx, err, strings.Join(cmdPath, " "))
		} else if target.PostRun != nil {
			execErr = target.PostRun(cmdCtx)
		}
	}

	if execErr == nil {
		for i := len(parsed.Lineage) - 1; i >= 0; i-- {
			if err := ctx.Err(); err != nil {
				execErr = classifyContextError(ctx, err, strings.Join(cmdPath, " "))
				break
			}
			node := parsed.Lineage[i]
			if node.PersistentPostRun != nil {
				if err := node.PersistentPostRun(cmdCtx); err != nil {
					execErr = err
					break
				}
			}
		}
	}

	// Normalize context cancellation if handler returned raw context.Canceled / DeadlineExceeded
	if execErr != nil && (errors.Is(execErr, context.Canceled) || errors.Is(execErr, context.DeadlineExceeded)) {
		execErr = classifyContextError(ctx, execErr, strings.Join(cmdPath, " "))
	}

	// Step 9: Run all LIFO cleanup callbacks using a bounded cleanup context so resources
	// can still be released cleanly even when ctx was cancelled!
	cleanupErr := runCleanupsLIFO(ctx, cmdCtx, req.CleanupTimeout, cfg.CleanupTimeout)
	if cleanupErr != nil {
		if execErr == nil {
			execErr = NewExecutionError(CodeExecutionFailed, ExitError, fmt.Sprintf("cleanup failed: %v", cleanupErr), nil, cleanupErr)
		} else {
			execErr = errors.Join(execErr, cleanupErr)
		}
	}

	// Step 10: Finalize structured or plain-text output and check stream write errors.
	if execErr == nil && earlyFormat == FormatJSON {
		cmdCtx.mu.Lock()
		hasRendered := cmdCtx.renderedJSON
		data := cmdCtx.renderedData
		warnings := append([]string(nil), cmdCtx.warnings...)
		cmdCtx.mu.Unlock()

		// If the handler didn't call Render explicitly and wrote nothing directly to stdout,
		// or if it called Render(data, ...), emit the single ResponseEnvelope on stdout.
		if hasRendered || stdout.written == 0 {
			envDoc := &ResponseEnvelope{
				SchemaVersion: SchemaVersion,
				OK:            true,
				Command:       strings.Join(cmdPath, " "),
				ExitCode:      ExitOK,
				Data:          data,
				Warnings:      warnings,
			}
			if err := writeJSONEnvelope(stdout, envDoc); err != nil {
				return Result{
					ExitCode:    ExitOutputError,
					CommandPath: cmdPath,
					Format:      earlyFormat,
					Err:         err,
					CleanupErr:  cleanupErr,
					OutputErr:   err,
				}
			}
			if outErr := checkStreams(stdout, stderr); outErr != nil {
				return Result{
					ExitCode:    ExitOutputError,
					CommandPath: cmdPath,
					Format:      earlyFormat,
					Err:         outErr,
					CleanupErr:  cleanupErr,
					OutputErr:   outErr,
					Envelope:    envDoc,
				}
			}
			return Result{
				ExitCode:    ExitOK,
				CommandPath: cmdPath,
				Format:      earlyFormat,
				CleanupErr:  cleanupErr,
				Envelope:    envDoc,
			}
		}
	}

	res := a.finalizeResult(ctx, cmdPath, earlyFormat, req, cfg, stdout, stderr, execErr, parsed)
	res.CleanupErr = cleanupErr
	return res
}

func runCleanupsLIFO(parentCtx context.Context, cmdCtx *CommandContext, reqTimeout, cfgTimeout time.Duration) error {
	cmdCtx.mu.Lock()
	cleanups := append([]CleanupFunc(nil), cmdCtx.cleanups...)
	cmdCtx.mu.Unlock()

	if len(cleanups) == 0 {
		return nil
	}

	timeout := reqTimeout
	if timeout <= 0 {
		timeout = cfgTimeout
	}
	if timeout <= 0 {
		timeout = 5 * time.Second
	}

	// If parentCtx is already cancelled, provide a fresh bounded context for cleanup hooks
	// so database connections, temp files, or locks can finish closing cleanly.
	cleanCtx := parentCtx
	var cancel context.CancelFunc
	if parentCtx == nil || parentCtx.Err() != nil {
		cleanCtx, cancel = context.WithTimeout(context.Background(), timeout)
	} else {
		cleanCtx, cancel = context.WithTimeout(parentCtx, timeout)
	}
	defer cancel()

	var errs []error
	for i := len(cleanups) - 1; i >= 0; i-- {
		if err := cleanups[i](cleanCtx); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func classifyContextError(ctx context.Context, err error, cmdPathStr string) *Error {
	if sig := SignalFromContext(ctx); sig != nil {
		if sig == syscall.SIGTERM {
			return &Error{
				Code:       CodeTerminated,
				Category:   CategoryCancellation,
				Message:    "command terminated by SIGTERM",
				Exit:       ExitTerminated,
				Command:    cmdPathStr,
				DetailsMap: map[string]any{"signal": "SIGTERM"},
				Sentinel:   context.Canceled,
				Cause:      err,
			}
		}
		return &Error{
			Code:       CodeCancelled,
			Category:   CategoryCancellation,
			Message:    fmt.Sprintf("command interrupted by signal %v", sig),
			Exit:       ExitCancelled,
			Command:    cmdPathStr,
			DetailsMap: map[string]any{"signal": sig.String()},
			Sentinel:   context.Canceled,
			Cause:      err,
		}
	}
	if errors.Is(err, context.DeadlineExceeded) || (ctx != nil && errors.Is(ctx.Err(), context.DeadlineExceeded)) {
		return &Error{
			Code:     CodeDeadlineExceeded,
			Category: CategoryCancellation,
			Message:  "command execution timed out (context deadline exceeded)",
			Exit:     ExitDeadlineExceeded,
			Command:  cmdPathStr,
			Sentinel: context.DeadlineExceeded,
			Cause:    err,
		}
	}
	return &Error{
		Code:     CodeCancelled,
		Category: CategoryCancellation,
		Message:  "command execution cancelled",
		Exit:     ExitCancelled,
		Command:  cmdPathStr,
		Sentinel: context.Canceled,
		Cause:    err,
	}
}

func toConsoleError(err error, cmdPathStr string) *Error {
	if err == nil {
		return nil
	}
	var ce *Error
	if errors.As(err, &ce) {
		cp := *ce
		if cp.Command == "" {
			cp.Command = cmdPathStr
		}
		return &cp
	}
	exitCode := ExitError
	errCode := CodeExecutionFailed
	var ec ExitCoder
	if errors.As(err, &ec) {
		if ec.ExitCode() != 0 {
			exitCode = ec.ExitCode()
		}
		if ec.ErrorCode() != "" {
			errCode = ec.ErrorCode()
		}
	}
	var details map[string]any
	var de DetailedError
	if errors.As(err, &de) {
		details = de.Details()
	}
	return &Error{
		Code:       errCode,
		Category:   CategoryExecution,
		Message:    SanitizeTerminalText(err.Error()),
		Exit:       exitCode,
		Command:    cmdPathStr,
		DetailsMap: details,
		Cause:      err,
	}
}

func (a *App) finalizeResult(_ context.Context, cmdPath []string, format OutputFormat, req RunRequest, cfg AppConfig, stdout, stderr *checkedWriter, execErr error, parsed *parseResult) Result {
	cmdPathStr := strings.Join(cmdPath, " ")

	if execErr == nil {
		if outErr := checkStreams(stdout, stderr); outErr != nil {
			return Result{
				ExitCode:    ExitOutputError,
				CommandPath: cmdPath,
				Format:      format,
				Err:         outErr,
				OutputErr:   outErr,
			}
		}
		return Result{
			ExitCode:    ExitOK,
			CommandPath: cmdPath,
			Format:      format,
		}
	}

	ce := toConsoleError(execErr, cmdPathStr)
	exitCode := ce.ExitCode()
	payload := &ErrorPayload{
		Code:     ce.ErrorCode(),
		Category: ce.Category,
		Message:  ce.Message,
		Hint:     ce.Hint,
		Details:  ce.Details(),
	}
	var warnings []string
	if parsed != nil {
		warnings = append([]string(nil), parsed.DeprecatedNotices...)
	}
	envDoc := &ResponseEnvelope{
		SchemaVersion: SchemaVersion,
		OK:            false,
		Command:       cmdPathStr,
		ExitCode:      exitCode,
		Warnings:      warnings,
		Error:         payload,
	}

	switch format {
	case FormatJSON:
		targetStream := stderr
		if req.JSONErrorsToStdout || cfg.JSONErrorsToStdout {
			targetStream = stdout
		}
		_ = writeJSONEnvelope(targetStream, envDoc)

	case FormatNDJSON:
		streamErr := StreamRecordEnvelope{
			SchemaVersion: SchemaVersion,
			Type:          "error",
			Sequence:      1,
			Command:       cmdPathStr,
			Error:         payload,
		}
		if raw, mErr := json.Marshal(streamErr); mErr == nil {
			raw = append(raw, '\n')
			targetStream := stderr
			if req.JSONErrorsToStdout || cfg.JSONErrorsToStdout {
				targetStream = stdout
			}
			_, _ = targetStream.Write(raw)
		}

	default:
		_, _ = fmt.Fprintf(stderr, "error [%s]: %s\n", ce.ErrorCode(), ce.Error())
		if ce.Exit == ExitUsage && cmdPathStr != "" && !cfg.DisableBuiltinHelp {
			_, _ = fmt.Fprintf(stderr, "Run %q for usage.\n", cmdPathStr+" --help")
		}
	}

	if outErr := checkStreams(stdout, stderr); outErr != nil {
		return Result{
			ExitCode:    ExitOutputError,
			CommandPath: cmdPath,
			Format:      format,
			Err:         errors.Join(execErr, outErr),
			OutputErr:   outErr,
			Envelope:    envDoc,
		}
	}

	return Result{
		ExitCode:    exitCode,
		CommandPath: cmdPath,
		Format:      format,
		Err:         execErr,
		Envelope:    envDoc,
	}
}

func writeJSONEnvelope(w *checkedWriter, env *ResponseEnvelope) error {
	raw, err := json.Marshal(env)
	if err != nil {
		return &Error{
			Code:     CodeOutputError,
			Category: CategoryOutput,
			Message:  fmt.Sprintf("failed to marshal JSON response envelope: %v", err),
			Exit:     ExitOutputError,
			Command:  env.Command,
			Sentinel: ErrOutputWrite,
			Cause:    err,
		}
	}
	raw = append(raw, '\n')
	if _, err := w.Write(raw); err != nil {
		return &Error{
			Code:     CodeOutputError,
			Category: CategoryOutput,
			Message:  fmt.Sprintf("failed to write JSON response envelope: %v", err),
			Exit:     ExitOutputError,
			Command:  env.Command,
			Sentinel: ErrOutputWrite,
			Cause:    err,
		}
	}
	return nil
}

func checkStreams(stdout, stderr *checkedWriter) error {
	if err := stdout.Err(); err != nil {
		return &Error{
			Code:     CodeOutputError,
			Category: CategoryOutput,
			Message:  fmt.Sprintf("stdout write failed: %v", err),
			Exit:     ExitOutputError,
			Sentinel: ErrOutputWrite,
			Cause:    err,
		}
	}
	if err := stderr.Err(); err != nil {
		return &Error{
			Code:     CodeOutputError,
			Category: CategoryOutput,
			Message:  fmt.Sprintf("stderr write failed: %v", err),
			Exit:     ExitOutputError,
			Sentinel: ErrOutputWrite,
			Cause:    err,
		}
	}
	return nil
}
