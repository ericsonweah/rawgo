// Package dotenv provides a zero-dependency, security-hardened, deterministic
// environment-file parser, variable resolver, multi-file layering engine,
// diagnostic validator, and explicit OS environment manager.
//
// Importing this package performs zero filesystem I/O, zero process-environment
// reads or mutations, and launches zero background goroutines.
package dotenv

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"runtime"
	"strings"
)

// RedactedPlaceholder is emitted in place of sensitive values across diagnostic,
// formatting, JSON, and structured-logging surfaces.
const RedactedPlaceholder = "[REDACTED]"

// Default resource and security bounds.
const (
	DefaultMaxFileBytes    int64       = 4 << 20 // 4 MiB maximum single .env stream/file size
	DefaultMaxValueBytes   int         = 1 << 20 // 1 MiB maximum expanded value size
	DefaultMaxExpandDepth  int         = 16      // Maximum nested variable resolution depth
	DefaultSecureFilePerms fs.FileMode = 0o600   // Owner read/write only on POSIX filesystems
)

// Sentinel errors for programmatic inspection via errors.Is.
var (
	ErrSyntax                = errors.New("dotenv: syntax error")
	ErrInvalidKey            = errors.New("dotenv: invalid variable key")
	ErrInvalidEncoding       = errors.New("dotenv: invalid text encoding")
	ErrDuplicateKey          = errors.New("dotenv: duplicate variable key")
	ErrCommandSubstitution   = errors.New("dotenv: shell command substitution is forbidden")
	ErrCircularReference     = errors.New("dotenv: circular variable reference")
	ErrUnresolvedVariable    = errors.New("dotenv: unresolved variable reference")
	ErrRequiredVariableEmpty = errors.New("dotenv: required variable is unset or empty")
	ErrMaxDepthExceeded      = errors.New("dotenv: maximum variable expansion depth exceeded")
	ErrInputTooLarge         = errors.New("dotenv: input or expanded value exceeds size limit")
	ErrInsecurePermissions   = errors.New("dotenv: insecure file permissions")
	ErrIrregularFile         = errors.New("dotenv: path is not a regular file")
	ErrMissingRequired       = errors.New("dotenv: missing required file or variable")
	ErrExampleDrift          = errors.New("dotenv: environment differs from example specification")
)

// ParseError reports a deterministic, secret-safe syntax or encoding failure at
// an exact 1-based line and column offset. Raw variable values are never included
// in the error message or fields.
type ParseError struct {
	File   string
	Line   int
	Column int
	Key    string
	Code   error
	Reason string
}

func (e *ParseError) Error() string {
	var b strings.Builder
	b.WriteString("dotenv parse error")
	if e.File != "" {
		b.WriteString(" in ")
		b.WriteString(e.File)
	}
	if e.Line > 0 {
		fmt.Fprintf(&b, ":%d:%d", e.Line, e.Column)
	}
	if e.Key != "" {
		b.WriteString(" (key ")
		b.WriteString(sanitizeDiagnosticToken(e.Key, 64))
		b.WriteByte(')')
	}
	b.WriteString(": ")
	b.WriteString(e.Reason)
	return b.String()
}

func (e *ParseError) Unwrap() error {
	if e.Code != nil {
		return e.Code
	}
	return ErrSyntax
}

// ResolutionError reports a variable expansion failure (circular reference,
// unresolved variable, depth overflow, or explicit :? failure) without exposing
// resolved or partial secret values.
type ResolutionError struct {
	File      string
	Line      int
	Key       string
	Reference string
	Chain     []string
	Code      error
	Reason    string
}

func (e *ResolutionError) Error() string {
	var b strings.Builder
	b.WriteString("dotenv resolution error")
	if e.File != "" {
		b.WriteString(" in ")
		b.WriteString(e.File)
	}
	if e.Line > 0 {
		fmt.Fprintf(&b, ":%d", e.Line)
	}
	if e.Key != "" {
		b.WriteString(" (key ")
		b.WriteString(sanitizeDiagnosticToken(e.Key, 64))
		b.WriteByte(')')
	}
	if len(e.Chain) > 0 {
		b.WriteString(" [")
		for i, k := range e.Chain {
			if i > 0 {
				b.WriteString(" -> ")
			}
			b.WriteString(sanitizeDiagnosticToken(k, 64))
		}
		b.WriteByte(']')
	} else if e.Reference != "" {
		b.WriteString(" (ref ")
		b.WriteString(sanitizeDiagnosticToken(e.Reference, 64))
		b.WriteByte(')')
	}
	b.WriteString(": ")
	b.WriteString(e.Reason)
	return b.String()
}

func (e *ResolutionError) Unwrap() error {
	if e.Code != nil {
		return e.Code
	}
	return ErrUnresolvedVariable
}

// PermissionError reports that an environment file has broader permissions than
// permitted by policy (for example group- or world-readable 0644 instead of 0600).
type PermissionError struct {
	File    string
	Mode    fs.FileMode
	MaxMode fs.FileMode
}

func (e *PermissionError) Error() string {
	return fmt.Sprintf("dotenv permission error in %s: mode %04o exceeds maximum allowed mode %04o",
		e.File, e.Mode.Perm(), e.MaxMode.Perm())
}

func (e *PermissionError) Unwrap() error {
	return ErrInsecurePermissions
}

// ValidationError aggregates missing required files, missing or empty required
// keys, or .env.example contract violations without exposing secret values.
type ValidationError struct {
	Code         error
	MissingFiles []string
	MissingKeys  []string
	EmptyKeys    []string
	ExtraKeys    []string
	Reason       string
}

func (e *ValidationError) Error() string {
	var parts []string
	if e.Reason != "" {
		parts = append(parts, e.Reason)
	}
	if len(e.MissingFiles) > 0 {
		parts = append(parts, "missing files: "+strings.Join(e.MissingFiles, ", "))
	}
	if len(e.MissingKeys) > 0 {
		parts = append(parts, "missing keys: "+strings.Join(e.MissingKeys, ", "))
	}
	if len(e.EmptyKeys) > 0 {
		parts = append(parts, "empty required keys: "+strings.Join(e.EmptyKeys, ", "))
	}
	if len(e.ExtraKeys) > 0 {
		parts = append(parts, "undocumented keys: "+strings.Join(e.ExtraKeys, ", "))
	}
	if len(parts) == 0 {
		return "dotenv validation failed"
	}
	return "dotenv validation failed: " + strings.Join(parts, "; ")
}

func (e *ValidationError) Unwrap() error {
	if e.Code != nil {
		return e.Code
	}
	return ErrMissingRequired
}

// DiagnosticSeverity classifies non-fatal warnings and policy notices collected
// during parsing, layering, permission checks, and resolution.
type DiagnosticSeverity string

const (
	SeverityInfo    DiagnosticSeverity = "info"
	SeverityWarning DiagnosticSeverity = "warning"
)

// DiagnosticCode identifies the category of a non-fatal diagnostic event.
type DiagnosticCode string

const (
	DiagDuplicateKey          DiagnosticCode = "duplicate_key"
	DiagInsecurePermissions   DiagnosticCode = "insecure_permissions"
	DiagSkippedMalformedLine  DiagnosticCode = "skipped_malformed_line"
	DiagPermissiveEscape      DiagnosticCode = "permissive_escape"
	DiagInvalidUTF8Replaced   DiagnosticCode = "invalid_utf8_replaced"
	DiagUnresolvedDefaulted   DiagnosticCode = "unresolved_variable_empty"
	DiagOverriddenByLayer     DiagnosticCode = "overridden_by_layer"
	DiagProtectedByProcessEnv DiagnosticCode = "protected_by_process_env"
	DiagSuspectedLiveSecret   DiagnosticCode = "suspected_live_secret_in_example"
)

// Diagnostic is a secret-safe structured diagnostic record attached to an Environment.
type Diagnostic struct {
	Severity DiagnosticSeverity
	Code     DiagnosticCode
	File     string
	Line     int
	Column   int
	Key      string
	Message  string
}

func (d Diagnostic) String() string {
	var b strings.Builder
	b.WriteByte('[')
	b.WriteString(string(d.Severity))
	b.WriteByte(':')
	b.WriteString(string(d.Code))
	b.WriteByte(']')
	if d.File != "" {
		b.WriteByte(' ')
		b.WriteString(d.File)
		if d.Line > 0 {
			fmt.Fprintf(&b, ":%d", d.Line)
		}
	} else if d.Line > 0 {
		fmt.Fprintf(&b, " line %d", d.Line)
	}
	if d.Key != "" {
		b.WriteString(" (")
		b.WriteString(sanitizeDiagnosticToken(d.Key, 64))
		b.WriteByte(')')
	}
	if d.Message != "" {
		b.WriteString(": ")
		b.WriteString(d.Message)
	}
	return b.String()
}

// LogValue implements log/slog.LogValuer for safe structured logging.
func (d Diagnostic) LogValue() slog.Value {
	attrs := make([]slog.Attr, 0, 6)
	attrs = append(attrs,
		slog.String("severity", string(d.Severity)),
		slog.String("code", string(d.Code)),
	)
	if d.File != "" {
		attrs = append(attrs, slog.String("file", d.File))
	}
	if d.Line > 0 {
		attrs = append(attrs, slog.Int("line", d.Line))
	}
	if d.Key != "" {
		attrs = append(attrs, slog.String("key", sanitizeDiagnosticToken(d.Key, 64)))
	}
	if d.Message != "" {
		attrs = append(attrs, slog.String("message", d.Message))
	}
	return slog.GroupValue(attrs...)
}

// SensitiveMatcher determines whether an environment variable key should be
// treated as secret/sensitive in diagnostics, formatting, and structured logs.
type SensitiveMatcher func(key string) bool

// DefaultIsSensitiveKey reports whether key matches common credential, token,
// key, password, or connection-DSN naming patterns (case-insensitive, zero-allocation).
func DefaultIsSensitiveKey(key string) bool {
	n := len(key)
	if n < 3 {
		return false
	}
	if n == 3 {
		// "PWD" is POSIX working directory (not sensitive); "DSN" is sensitive.
		return hasPrefixFold(key, "dsn")
	}
	if n == 4 && hasPrefixFold(key, "auth") {
		return true
	}
	if hasPrefixFold(key, "pwd_") || hasPrefixFold(key[n-4:], "_pwd") {
		return true
	}

	for i := 0; i <= n-3; i++ {
		rem := key[i:]
		switch rem[0] | 0x20 {
		case 's':
			if hasPrefixFold(rem, "secret") || hasPrefixFold(rem, "signing_key") ||
				hasPrefixFold(rem, "session_key") || hasPrefixFold(rem, "smtp_url") {
				return true
			}
		case 'p':
			if hasPrefixFold(rem, "password") || hasPrefixFold(rem, "passwd") ||
				hasPrefixFold(rem, "private_key") || hasPrefixFold(rem, "privkey") {
				return true
			}
		case 'a':
			if hasPrefixFold(rem, "api_key") || hasPrefixFold(rem, "apikey") ||
				hasPrefixFold(rem, "access_key") || hasPrefixFold(rem, "auth_key") ||
				hasPrefixFold(rem, "amqp_url") {
				return true
			}
		case 'e':
			if hasPrefixFold(rem, "encryption_key") {
				return true
			}
		case 'm':
			if hasPrefixFold(rem, "master_key") {
				return true
			}
		case 't':
			if hasPrefixFold(rem, "token") {
				return true
			}
		case 'c':
			if hasPrefixFold(rem, "credential") || hasPrefixFold(rem, "client_key") {
				return true
			}
		case 'b':
			if hasPrefixFold(rem, "bearer") {
				return true
			}
		case 'w':
			if hasPrefixFold(rem, "webhook_key") {
				return true
			}
		case 'd':
			if hasPrefixFold(rem, "database_url") || hasPrefixFold(rem, "dsn") {
				return true
			}
		case 'r':
			if hasPrefixFold(rem, "redis_url") {
				return true
			}
		}
	}
	return false
}

func hasPrefixFold(s, lowerPrefix string) bool {
	if len(s) < len(lowerPrefix) {
		return false
	}
	for i := 0; i < len(lowerPrefix); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != lowerPrefix[i] {
			return false
		}
	}
	return true
}

// RedactedValue wraps a variable value so accidental printing via fmt, JSON
// marshaling, or log/slog never exposes sensitive values. Callers that genuinely
// need the raw secret string must call Expose() explicitly.
type RedactedValue struct {
	key       string
	value     string
	present   bool
	sensitive bool
}

// NewRedactedValue constructs a RedactedValue for key and value.
func NewRedactedValue(key, value string, sensitive bool) RedactedValue {
	return RedactedValue{
		key:       key,
		value:     value,
		present:   true,
		sensitive: sensitive,
	}
}

// Key returns the variable name associated with the value.
func (rv RedactedValue) Key() string { return rv.key }

// Present reports whether the variable was defined.
func (rv RedactedValue) Present() bool { return rv.present }

// Sensitive reports whether the variable is classified as sensitive.
func (rv RedactedValue) Sensitive() bool { return rv.sensitive }

// Expose returns the raw underlying value for intentional programmatic consumption.
func (rv RedactedValue) Expose() string { return rv.value }

// SafeString returns RedactedPlaceholder when sensitive (and present) or the value otherwise.
func (rv RedactedValue) SafeString() string {
	if !rv.present {
		return ""
	}
	if rv.sensitive {
		return RedactedPlaceholder
	}
	return rv.value
}

// String implements fmt.Stringer safely.
func (rv RedactedValue) String() string { return rv.SafeString() }

// GoString implements fmt.GoStringer so %#v never leaks raw secrets.
func (rv RedactedValue) GoString() string {
	return fmt.Sprintf("dotenv.RedactedValue{key:%q, present:%t, sensitive:%t, value:%q}",
		rv.key, rv.present, rv.sensitive, rv.SafeString())
}

// MarshalText implements encoding.TextMarshaler safely.
func (rv RedactedValue) MarshalText() ([]byte, error) {
	return []byte(rv.SafeString()), nil
}

// MarshalJSON implements encoding/json.Marshaler safely without importing encoding/json
// on hot paths (escapes standard JSON string characters deterministically).
func (rv RedactedValue) MarshalJSON() ([]byte, error) {
	if !rv.present {
		return []byte("null"), nil
	}
	return quoteJSONString(rv.SafeString()), nil
}

// LogValue implements log/slog.LogValuer safely.
func (rv RedactedValue) LogValue() slog.Value {
	if !rv.present {
		return slog.StringValue("<absent>")
	}
	return slog.StringValue(rv.SafeString())
}

// Zeroize overwrites b with zeros to minimize retention of mutable byte buffers
// holding raw environment file contents after parsing. Note: Go strings are
// immutable and managed by the garbage collector; Zeroize applies to mutable []byte slices.
func Zeroize(b []byte) {
	clear(b)
}

// PermissionPolicy controls how file mode bits are evaluated when loading .env files.
type PermissionPolicy uint8

const (
	// PermissionWarn (default for file operations) records a Diagnostic warning if a
	// loaded .env file allows group or world access on POSIX systems (mode &^ MaxFilePerm != 0).
	PermissionWarn PermissionPolicy = iota
	// PermissionIgnore disables POSIX file mode bit checks.
	PermissionIgnore
	// PermissionStrict fails file loading with *PermissionError (ErrInsecurePermissions)
	// when a file's permissions exceed MaxFilePerm.
	PermissionStrict
)

// CheckFilePermissions inspects path and validates regular-file status, optional
// symlink rejection, and POSIX permission bits against maxPerm.
func CheckFilePermissions(path string, maxPerm fs.FileMode, rejectSymlinks bool) (fs.FileMode, error) {
	if maxPerm == 0 {
		maxPerm = DefaultSecureFilePerms
	}
	if rejectSymlinks {
		linfo, err := os.Lstat(path)
		if err != nil {
			return 0, err
		}
		if linfo.Mode()&os.ModeSymlink != 0 {
			return linfo.Mode(), fmt.Errorf("%w: symlink %s rejected by policy", ErrIrregularFile, path)
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	if !info.Mode().IsRegular() {
		return info.Mode(), fmt.Errorf("%w: %s (mode %s)", ErrIrregularFile, path, info.Mode().String())
	}
	if runtime.GOOS != "windows" {
		perm := info.Mode().Perm()
		if perm&^maxPerm != 0 {
			return perm, &PermissionError{
				File:    path,
				Mode:    perm,
				MaxMode: maxPerm,
			}
		}
	}
	return info.Mode().Perm(), nil
}

// readFileBounded safely opens a regular file, enforces symlink and permission
// policies, and reads at most maxBytes into a single pre-sized buffer.
func readFileBounded(path string, maxBytes int64, permPolicy PermissionPolicy, maxPerm fs.FileMode, rejectSymlinks bool) ([]byte, *Diagnostic, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxFileBytes
	}
	if maxPerm == 0 {
		maxPerm = DefaultSecureFilePerms
	}

	if rejectSymlinks {
		linfo, err := os.Lstat(path)
		if err != nil {
			return nil, nil, err
		}
		if linfo.Mode()&os.ModeSymlink != 0 {
			return nil, nil, fmt.Errorf("%w: symlink %s rejected by policy", ErrIrregularFile, path)
		}
	}

	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("%w: %s (mode %s)", ErrIrregularFile, path, info.Mode().String())
	}

	var permDiag *Diagnostic
	if runtime.GOOS != "windows" && permPolicy != PermissionIgnore {
		perm := info.Mode().Perm()
		if perm&^maxPerm != 0 {
			if permPolicy == PermissionStrict {
				return nil, nil, &PermissionError{
					File:    path,
					Mode:    perm,
					MaxMode: maxPerm,
				}
			}
			permDiag = &Diagnostic{
				Severity: SeverityWarning,
				Code:     DiagInsecurePermissions,
				File:     path,
				Message:  fmt.Sprintf("file permissions %04o allow group/other access; recommend chmod %04o", perm, maxPerm.Perm()),
			}
		}
	}

	size := info.Size()
	if size > maxBytes {
		return nil, permDiag, fmt.Errorf("%w: file %s is %d bytes (limit %d bytes)", ErrInputTooLarge, path, size, maxBytes)
	}

	// Allocate exact capacity (+1 sentinel byte) to verify the file did not grow past maxBytes concurrently.
	allocSize := int(size)
	if allocSize < 0 {
		allocSize = 0
	}
	buf := make([]byte, 0, allocSize+1)
	limited := io.LimitReader(f, maxBytes+1)
	data, err := readAllInto(limited, buf)
	if err != nil {
		return nil, permDiag, err
	}
	if int64(len(data)) > maxBytes {
		Zeroize(data)
		return nil, permDiag, fmt.Errorf("%w: file %s exceeds limit of %d bytes", ErrInputTooLarge, path, maxBytes)
	}
	return data, permDiag, nil
}

func readReaderBounded(r io.Reader, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxFileBytes
	}
	// Pre-size buffer when reader exposes unread byte length (e.g. *strings.Reader, *bytes.Reader, *bytes.Buffer).
	if sizer, ok := r.(interface{ Len() int }); ok {
		rem := sizer.Len()
		if int64(rem) > maxBytes {
			return nil, fmt.Errorf("%w: input stream is %d bytes (limit %d bytes)", ErrInputTooLarge, rem, maxBytes)
		}
		if rem >= 0 {
			buf := make([]byte, 0, rem+1)
			data, err := readAllInto(io.LimitReader(r, maxBytes+1), buf)
			if err != nil {
				return nil, err
			}
			if int64(len(data)) > maxBytes {
				Zeroize(data)
				return nil, fmt.Errorf("%w: input stream exceeds limit of %d bytes", ErrInputTooLarge, maxBytes)
			}
			return data, nil
		}
	}
	limited := io.LimitReader(r, maxBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		Zeroize(data)
		return nil, fmt.Errorf("%w: input stream exceeds limit of %d bytes", ErrInputTooLarge, maxBytes)
	}
	return data, nil
}

func readAllInto(r io.Reader, buf []byte) ([]byte, error) {
	for {
		if len(buf) == cap(buf) {
			// Grow slice if file grew slightly since Stat()
			nextCap := cap(buf)*2 + 512
			next := make([]byte, len(buf), nextCap)
			copy(next, buf)
			Zeroize(buf)
			buf = next
		}
		n, err := r.Read(buf[len(buf):cap(buf)])
		buf = buf[:len(buf)+n]
		if err != nil {
			if errors.Is(err, io.EOF) {
				return buf, nil
			}
			return nil, err
		}
	}
}

func asciiUpper(s string) string {
	needsAlloc := false
	for i := 0; i < len(s); i++ {
		if s[i] >= 'a' && s[i] <= 'z' {
			needsAlloc = true
			break
		}
	}
	if !needsAlloc {
		return s
	}
	b := make([]byte, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' {
			c -= 'a' - 'A'
		}
		b[i] = c
	}
	return string(b)
}

func sanitizeDiagnosticToken(s string, maxLen int) string {
	if maxLen <= 0 {
		maxLen = 64
	}
	var b strings.Builder
	count := 0
	for _, r := range s {
		if count >= maxLen {
			b.WriteString("...")
			break
		}
		if r < 0x20 || r == 0x7f {
			b.WriteByte('?')
		} else {
			b.WriteRune(r)
		}
		count++
	}
	return b.String()
}

func quoteJSONString(s string) []byte {
	const hex = "0123456789abcdef"
	out := make([]byte, 0, len(s)+2)
	out = append(out, '"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '"':
			out = append(out, '\\', '"')
		case '\\':
			out = append(out, '\\', '\\')
		case '\b':
			out = append(out, '\\', 'b')
		case '\f':
			out = append(out, '\\', 'f')
		case '\n':
			out = append(out, '\\', 'n')
		case '\r':
			out = append(out, '\\', 'r')
		case '\t':
			out = append(out, '\\', 't')
		default:
			if c < 0x20 {
				out = append(out, '\\', 'u', '0', '0', hex[c>>4], hex[c&0x0f])
			} else {
				out = append(out, c)
			}
		}
	}
	out = append(out, '"')
	return out
}
