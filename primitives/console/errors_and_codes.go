// Package console provides RawGo's standalone, zero-dependency command-line foundation:
// hierarchical command trees, deterministic argument and flag parsing, discoverable help,
// shell completion (bash, zsh, fish), context-aware execution with LIFO cleanup hooks,
// predictable exit codes, non-interactive safety, and structured JSON/NDJSON output contracts.
//
// Importing this package performs zero I/O, does not inspect os.Args or environment variables,
// does not install signal handlers, and starts zero background goroutines.
package console

import (
	"errors"
	"fmt"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"
)

// SchemaVersion identifies the public machine-readable JSON/NDJSON output contract version.
const SchemaVersion = "rawgo.console.v1"

// Published exit code mapping for CLI executables and embedded runners.
const (
	ExitOK               = 0   // Successful execution, help, version, or completion query.
	ExitError            = 1   // Operational, domain, or command handler execution failure.
	ExitUsage            = 2   // Usage error: invalid syntax, unknown command/flag, missing required input, or validation failure.
	ExitConfigError      = 3   // Command tree registration error or invalid environment variable binding.
	ExitOutputError      = 4   // Output encoding or stream write failure (including EPIPE / broken pipe).
	ExitDeadlineExceeded = 124 // Context deadline exceeded during command execution.
	ExitCancelled        = 130 // Cooperative context cancellation or SIGINT (128 + 2).
	ExitTerminated       = 143 // Cooperative SIGTERM termination (128 + 15).
)

// Stable machine-readable error identifiers emitted in structured JSON envelopes and Error.ErrorCode().
const (
	CodeUsageError             = "CONSOLE_USAGE_ERROR"
	CodeUnknownCommand         = "CONSOLE_UNKNOWN_COMMAND"
	CodeNoSubcommand           = "CONSOLE_NO_SUBCOMMAND"
	CodeUnknownFlag            = "CONSOLE_UNKNOWN_FLAG"
	CodeInvalidFlagSyntax      = "CONSOLE_INVALID_FLAG_SYNTAX"
	CodeInvalidShortBundle     = "CONSOLE_INVALID_SHORT_BUNDLE"
	CodeMissingFlagValue       = "CONSOLE_MISSING_FLAG_VALUE"
	CodeDuplicateFlag          = "CONSOLE_DUPLICATE_FLAG"
	CodeMissingRequiredFlag    = "CONSOLE_MISSING_REQUIRED_FLAG"
	CodeInvalidFlagValue       = "CONSOLE_INVALID_FLAG_VALUE"
	CodeInvalidEnvValue        = "CONSOLE_INVALID_ENV_VALUE"
	CodeMissingRequiredArg     = "CONSOLE_MISSING_REQUIRED_ARG"
	CodeTooManyArgs            = "CONSOLE_TOO_MANY_ARGS"
	CodeInvalidArgValue        = "CONSOLE_INVALID_ARG_VALUE"
	CodeValidationFailed       = "CONSOLE_VALIDATION_FAILED"
	CodeRegistrationError      = "CONSOLE_REGISTRATION_ERROR"
	CodeExecutionFailed        = "CONSOLE_EXECUTION_FAILED"
	CodeOutputError            = "CONSOLE_OUTPUT_ERROR"
	CodeCancelled              = "CONSOLE_CANCELLED"
	CodeDeadlineExceeded       = "CONSOLE_DEADLINE_EXCEEDED"
	CodeTerminated             = "CONSOLE_TERMINATED"
	CodeNonInteractive         = "CONSOLE_NON_INTERACTIVE"
	CodeInputEOF               = "CONSOLE_INPUT_EOF"
	CodeSecretInputUnavailable = "CONSOLE_SECRET_INPUT_UNAVAILABLE"
	CodeInvalidOutputFormat    = "CONSOLE_INVALID_OUTPUT_FORMAT"
)

// Error categories used in structured JSON error envelopes.
const (
	CategoryUsage         = "usage"
	CategoryValidation    = "validation"
	CategoryConfiguration = "configuration"
	CategoryExecution     = "execution"
	CategoryOutput        = "output"
	CategoryCancellation  = "cancellation"
	CategoryInput         = "input"
)

// Standard sentinel errors for errors.Is checks.
var (
	ErrUnknownCommand         = errors.New("console: unknown command")
	ErrNoSubcommand           = errors.New("console: subcommand required")
	ErrUnknownFlag            = errors.New("console: unknown flag")
	ErrInvalidFlagSyntax      = errors.New("console: invalid flag syntax")
	ErrInvalidShortBundle     = errors.New("console: invalid short flag bundle")
	ErrMissingFlagValue       = errors.New("console: missing flag value")
	ErrDuplicateFlag          = errors.New("console: duplicate scalar flag")
	ErrMissingRequiredFlag    = errors.New("console: missing required flag")
	ErrInvalidFlagValue       = errors.New("console: invalid flag value")
	ErrInvalidEnvValue        = errors.New("console: invalid environment variable value")
	ErrMissingRequiredArg     = errors.New("console: missing required argument")
	ErrTooManyArgs            = errors.New("console: too many positional arguments")
	ErrInvalidArgValue        = errors.New("console: invalid positional argument value")
	ErrValidationFailed       = errors.New("console: validation failed")
	ErrRegistration           = errors.New("console: invalid command tree registration")
	ErrFlagShadowing          = errors.New("console: flag shadows inherited ancestor flag")
	ErrOutputWrite            = errors.New("console: output stream write failed")
	ErrBrokenPipe             = errors.New("console: broken pipe on output stream")
	ErrNonInteractive         = errors.New("console: interactive prompt disallowed in non-interactive mode")
	ErrInputEOF               = errors.New("console: unexpected EOF reading interactive input")
	ErrSecretInputUnavailable = errors.New("console: secret input requires an explicit SecretReader without terminal echo")
	ErrInvalidOutputFormat    = errors.New("console: unsupported output format")
)

// ExitCoder can be implemented by domain errors returned from command handlers
// to specify a custom exit code, stable machine error code, and structured details.
type ExitCoder interface {
	error
	ExitCode() int
	ErrorCode() string
}

// DetailedError can be implemented by errors that carry structured machine-readable metadata.
type DetailedError interface {
	error
	Details() map[string]any
}

// Error is the canonical structured error type produced by rawgo-console.
type Error struct {
	Code       string         `json:"code"`
	Category   string         `json:"category"`
	Message    string         `json:"message"`
	Exit       int            `json:"exit_code"`
	Command    string         `json:"command,omitempty"`
	Hint       string         `json:"hint,omitempty"`
	DetailsMap map[string]any `json:"details,omitempty"`
	Sentinel   error          `json:"-"`
	Cause      error          `json:"-"`
}

// Error implements the standard error interface.
func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	var b strings.Builder
	if e.Command != "" {
		b.WriteString(e.Command)
		b.WriteString(": ")
	}
	b.WriteString(e.Message)
	if e.Hint != "" {
		b.WriteString(" (")
		b.WriteString(e.Hint)
		b.WriteString(")")
	}
	return b.String()
}

// Unwrap returns the underlying sentinel and cause errors for errors.Is and errors.As.
func (e *Error) Unwrap() []error {
	if e == nil {
		return nil
	}
	var out []error
	if e.Sentinel != nil {
		out = append(out, e.Sentinel)
	}
	if e.Cause != nil {
		out = append(out, e.Cause)
	}
	return out
}

// ExitCode returns the numeric process exit code for this error.
func (e *Error) ExitCode() int {
	if e == nil {
		return ExitOK
	}
	if e.Exit != 0 {
		return e.Exit
	}
	return ExitError
}

// ErrorCode returns the stable machine error code identifier.
func (e *Error) ErrorCode() string {
	if e == nil {
		return ""
	}
	if e.Code != "" {
		return e.Code
	}
	return CodeExecutionFailed
}

// Details returns a defensive copy of the structured error details map.
func (e *Error) Details() map[string]any {
	if e == nil || len(e.DetailsMap) == 0 {
		return nil
	}
	cp := make(map[string]any, len(e.DetailsMap))
	for k, v := range e.DetailsMap {
		cp[k] = v
	}
	return cp
}

// NewUsageError constructs a usage/validation error (ExitUsage = 2).
func NewUsageError(code string, sentinel error, command, message, hint string, details map[string]any, cause error) *Error {
	if code == "" {
		code = CodeUsageError
	}
	cat := CategoryUsage
	if code == CodeValidationFailed || code == CodeInvalidFlagValue || code == CodeInvalidArgValue {
		cat = CategoryValidation
	}
	return &Error{
		Code:       code,
		Category:   cat,
		Message:    SanitizeTerminalText(message),
		Exit:       ExitUsage,
		Command:    command,
		Hint:       SanitizeTerminalText(hint),
		DetailsMap: details,
		Sentinel:   sentinel,
		Cause:      cause,
	}
}

// NewExecutionError constructs an operational execution error with a custom exit code and machine code.
func NewExecutionError(code string, exitCode int, message string, details map[string]any, cause error) *Error {
	if code == "" {
		code = CodeExecutionFailed
	}
	if exitCode <= 0 {
		exitCode = ExitError
	}
	return &Error{
		Code:       code,
		Category:   CategoryExecution,
		Message:    SanitizeTerminalText(message),
		Exit:       exitCode,
		DetailsMap: details,
		Cause:      cause,
	}
}

// IsBrokenPipeError reports whether err represents a broken pipe (EPIPE) or closed pipe write failure.
func IsBrokenPipeError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, syscall.EPIPE) || errors.Is(err, ErrBrokenPipe) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "broken pipe") || strings.Contains(msg, "epipe")
}

// SanitizeTerminalText removes terminal escape sequences (ANSI CSI, OSC, DCS, APC, PM, SOS,
// and 2-byte ESC sequences), BEL, backspace, carriage returns, and non-printable control
// characters from untrusted text while preserving valid UTF-8, tabs, and newlines.
func SanitizeTerminalText(s string) string {
	if s == "" {
		return ""
	}
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "\uFFFD")
	}
	var b strings.Builder
	b.Grow(len(s))
	runes := []rune(s)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		// Strip ESC (\x1b) and any following CSI/OSC/DCS/APC/PM/SOS or 2-byte sequence
		if r == 0x1b {
			if i+1 < len(runes) {
				next := runes[i+1]
				if next == '[' {
					// CSI sequence: skip until final byte in 0x40..0x7E
					i += 2
					for i < len(runes) && (runes[i] < 0x40 || runes[i] > 0x7e) {
						i++
					}
					continue
				} else if next == ']' || next == 'P' || next == '_' || next == '^' || next == 'X' {
					// OSC / DCS / APC / PM / SOS sequence: skip until BEL (\x07), C1 ST (\u009c), or ST (\x1b\\)
					i += 2
					for i < len(runes) {
						if runes[i] == 0x07 || runes[i] == 0x9c {
							break
						}
						if runes[i] == 0x1b && i+1 < len(runes) && runes[i+1] == '\\' {
							i++
							break
						}
						i++
					}
					continue
				} else if next >= 0x20 && next <= 0x2f {
					i += 2
					for i < len(runes) && runes[i] >= 0x20 && runes[i] <= 0x2f {
						i++
					}
					continue
				} else if next >= 0x30 && next <= 0x7e {
					i++
					continue
				}
			}
			continue
		}
		if r == '\n' || r == '\t' {
			b.WriteRune(r)
			continue
		}
		if r == '\r' || unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// SanitizeSingleLine strips all control characters AND replaces newlines/tabs with spaces
// so candidate values or single-line descriptions cannot inject protocol lines.
func SanitizeSingleLine(s string) string {
	clean := SanitizeTerminalText(s)
	clean = strings.ReplaceAll(clean, "\n", " ")
	clean = strings.ReplaceAll(clean, "\t", " ")
	return strings.TrimSpace(clean)
}

var sensitiveKeywords = []string{
	"secret",
	"password",
	"passwd",
	"passphrase",
	"token",
	"api_key",
	"apikey",
	"api-key",
	"private_key",
	"private-key",
	"privatekey",
	"credential",
	"client_secret",
	"access_key",
	"auth_key",
	"signing_key",
	"master_key",
}

// IsSensitiveName reports whether a flag, argument, or environment variable name
// matches known secret/credential naming patterns.
func IsSensitiveName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return false
	}
	for _, kw := range sensitiveKeywords {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

// RedactedPlaceholder is the canonical mask emitted for sensitive values.
const RedactedPlaceholder = "[REDACTED]"

// RedactValue masks val as "[REDACTED]" if explicitSensitive is true or name matches IsSensitiveName.
func RedactValue(name, val string, explicitSensitive bool) string {
	if explicitSensitive || IsSensitiveName(name) {
		if val == "" {
			return ""
		}
		return RedactedPlaceholder
	}
	return SanitizeTerminalText(val)
}

// SuggestClosest returns the closest candidate within maxDist Levenshtein edits, or "".
func SuggestClosest(target string, candidates []string, maxDist int) string {
	target = strings.TrimSpace(target)
	if target == "" || len(candidates) == 0 {
		return ""
	}
	if maxDist <= 0 {
		maxDist = 2
	}
	best := ""
	bestDist := maxDist + 1
	for _, c := range candidates {
		if c == "" {
			continue
		}
		d := levenshteinDistance(target, c)
		if d < bestDist || (d == bestDist && best != "" && c < best) {
			bestDist = d
			best = c
		}
	}
	if bestDist <= maxDist {
		return best
	}
	return ""
}

func levenshteinDistance(a, b string) int {
	ra := []rune(strings.ToLower(a))
	rb := []rune(strings.ToLower(b))
	la, lb := len(ra), len(rb)
	if la == 0 {
		return lb
	}
	if lb == 0 {
		return la
	}
	prev := make([]int, lb+1)
	curr := make([]int, lb+1)
	for j := 0; j <= lb; j++ {
		prev[j] = j
	}
	for i := 1; i <= la; i++ {
		curr[0] = i
		for j := 1; j <= lb; j++ {
			cost := 0
			if ra[i-1] != rb[j-1] {
				cost = 1
			}
			del := prev[j] + 1
			ins := curr[j-1] + 1
			sub := prev[j-1] + cost
			m := del
			if ins < m {
				m = ins
			}
			if sub < m {
				m = sub
			}
			curr[j] = m
		}
		prev, curr = curr, prev
	}
	return prev[lb]
}

func formatDidYouMean(suggestion string) string {
	if suggestion == "" {
		return ""
	}
	return fmt.Sprintf("did you mean %q?", suggestion)
}
