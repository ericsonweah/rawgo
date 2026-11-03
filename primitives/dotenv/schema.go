package dotenv

import (
	"bytes"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode/utf8"
)

// RequireKeys verifies that every key in keys is defined in the Environment
// (empty values are permitted). Returns *ValidationError (ErrMissingRequired) if any key is absent.
func (e *Environment) RequireKeys(keys ...string) error {
	var missing []string
	for _, k := range keys {
		if !e.Has(k) {
			missing = append(missing, k)
		}
	}
	if len(missing) > 0 {
		return &ValidationError{
			Code:        ErrMissingRequired,
			MissingKeys: missing,
			Reason:      "required environment variable(s) not defined",
		}
	}
	return nil
}

// RequireNonEmpty verifies that every key in keys is defined AND has a non-empty
// value. Returns *ValidationError wrapping ErrMissingRequired (when keys are absent)
// or ErrRequiredVariableEmpty (when keys are present with empty values).
func (e *Environment) RequireNonEmpty(keys ...string) error {
	var missing []string
	var empty []string
	for _, k := range keys {
		v, ok := e.Lookup(k)
		if !ok {
			missing = append(missing, k)
			continue
		}
		if v.IsEmpty || v.Value == "" {
			empty = append(empty, k)
		}
	}
	if len(missing) == 0 && len(empty) == 0 {
		return nil
	}
	code := ErrMissingRequired
	if len(missing) == 0 {
		code = ErrRequiredVariableEmpty
	}
	return &ValidationError{
		Code:        code,
		MissingKeys: missing,
		EmptyKeys:   empty,
		Reason:      "required environment variable check failed",
	}
}

// ExampleCheckOptions configures .env.example consistency and secret-hygiene checks.
type ExampleCheckOptions struct {
	// DisallowUndocumentedKeys treats keys present in env but absent from .env.example
	// as validation errors rather than informational drift entries.
	DisallowUndocumentedKeys bool
	// DisallowEmptyForRequired treats empty values ("") as errors for keys annotated
	// with '# @required' in .env.example or listed in RequiredKeys.
	DisallowEmptyForRequired bool
	// DisallowEmptyWhenExampleNonEmpty treats empty values ("") in env as errors
	// whenever .env.example defined a non-empty sample value for that key.
	DisallowEmptyWhenExampleNonEmpty bool
	// RequiredKeys lists additional keys that must be non-empty.
	RequiredKeys []string
	// AllowProcessEnv permits os.LookupEnv (or LookupEnv) to satisfy keys from .env.example
	// that were not repeated in the loaded .env file.
	AllowProcessEnv bool
	// LookupEnv overrides os.LookupEnv when AllowProcessEnv is true.
	LookupEnv func(key string) (string, bool)
	// SensitiveMatcher classifies sensitive keys when scanning .env.example for
	// suspected live credentials (defaults to DefaultIsSensitiveKey).
	SensitiveMatcher SensitiveMatcher
}

// ExampleReport summarizes consistency between a loaded Environment and a
// reference .env.example specification.
type ExampleReport struct {
	ExampleKeys               []string
	MissingKeys               []string
	EmptyRequiredKeys         []string
	UndocumentedKeys          []string
	SuspectedSecretsInExample []string
	Diagnostics               []Diagnostic
	disallowUndocumented      bool
}

// Valid reports whether the Environment satisfies the .env.example specification.
func (r *ExampleReport) Valid() bool {
	if r == nil {
		return true
	}
	if len(r.MissingKeys) > 0 || len(r.EmptyRequiredKeys) > 0 {
		return false
	}
	if r.disallowUndocumented && len(r.UndocumentedKeys) > 0 {
		return false
	}
	return true
}

// Err returns nil if Valid() is true, or a secret-safe *ValidationError (ErrExampleDrift) otherwise.
func (r *ExampleReport) Err() error {
	if r.Valid() {
		return nil
	}
	var extra []string
	if r.disallowUndocumented {
		extra = r.UndocumentedKeys
	}
	return &ValidationError{
		Code:        ErrExampleDrift,
		MissingKeys: r.MissingKeys,
		EmptyKeys:   r.EmptyRequiredKeys,
		ExtraKeys:   extra,
		Reason:      "environment does not match .env.example contract",
	}
}

// ValidateExampleFile compares env against an example file on disk (e.g. ".env.example").
func ValidateExampleFile(env *Environment, examplePath string, opts ExampleCheckOptions) (*ExampleReport, error) {
	data, _, err := readFileBounded(examplePath, DefaultMaxFileBytes, PermissionIgnore, DefaultSecureFilePerms, false)
	if err != nil {
		return nil, err
	}
	defer Zeroize(data)
	return validateExampleSource(env, string(data), examplePath, opts)
}

// ValidateExample compares env against dotenv example content read from r.
func ValidateExample(env *Environment, r io.Reader, opts ExampleCheckOptions) (*ExampleReport, error) {
	data, err := readReaderBounded(r, DefaultMaxFileBytes)
	if err != nil {
		return nil, err
	}
	defer Zeroize(data)
	return validateExampleSource(env, string(data), ".env.example", opts)
}

func validateExampleSource(env *Environment, src, fileLabel string, opts ExampleCheckOptions) (*ExampleReport, error) {
	pRes, err := parseSource(src, parseConfig{
		file:          fileLabel,
		mode:          ModeStrict,
		dupPolicy:     DuplicateLastWins,
		disableExpand: true,
	})
	if err != nil {
		return nil, err
	}

	matcher := opts.SensitiveMatcher
	if matcher == nil {
		if env != nil && env.matcher != nil {
			matcher = env.matcher
		} else {
			matcher = DefaultIsSensitiveKey
		}
	}

	annotatedRequired := detectRequiredAnnotations(src)
	for _, rk := range opts.RequiredKeys {
		annotatedRequired[rk] = true
	}

	report := &ExampleReport{
		ExampleKeys:          make([]string, 0, len(pRes.entries)),
		Diagnostics:          append([]Diagnostic(nil), pRes.diagnostics...),
		disallowUndocumented: opts.DisallowUndocumentedKeys,
	}

	exampleSet := make(map[string]parsedEntry, len(pRes.entries))
	for _, entry := range pRes.entries {
		report.ExampleKeys = append(report.ExampleKeys, entry.key)
		exampleSet[entry.key] = entry

		if matcher(entry.key) && looksLikeLiveSecretInExample(entry.val) {
			report.SuspectedSecretsInExample = append(report.SuspectedSecretsInExample, entry.key)
			report.Diagnostics = append(report.Diagnostics, Diagnostic{
				Severity: SeverityWarning,
				Code:     DiagSuspectedLiveSecret,
				File:     fileLabel,
				Line:     entry.line,
				Column:   entry.col,
				Key:      entry.key,
				Message:  "sensitive key in example file contains a non-placeholder value; replace with a safe placeholder",
			})
		}

		val, present := "", false
		if env != nil {
			val, present = env.Get(entry.key)
		}
		if !present && opts.AllowProcessEnv && opts.LookupEnv != nil {
			val, present = opts.LookupEnv(entry.key)
		}

		if !present {
			report.MissingKeys = append(report.MissingKeys, entry.key)
			continue
		}

		mustBeNonEmpty := (opts.DisallowEmptyForRequired && annotatedRequired[entry.key]) ||
			(opts.DisallowEmptyWhenExampleNonEmpty && entry.val != "") ||
			slices.Contains(opts.RequiredKeys, entry.key)
		if mustBeNonEmpty && val == "" {
			report.EmptyRequiredKeys = append(report.EmptyRequiredKeys, entry.key)
		}
	}

	if env != nil {
		for _, k := range env.Keys() {
			if _, documented := exampleSet[k]; !documented {
				report.UndocumentedKeys = append(report.UndocumentedKeys, k)
			}
		}
	}

	return report, nil
}

// detectRequiredAnnotations scans comment lines containing '@required' immediately
// preceding or inline with a KEY= declaration in .env.example.
func detectRequiredAnnotations(src string) map[string]bool {
	out := make(map[string]bool)
	lines := strings.Split(src, "\n")
	nextRequired := false
	for _, rawLine := range lines {
		trimmed := strings.TrimSpace(strings.TrimSuffix(rawLine, "\r"))
		if trimmed == "" {
			nextRequired = false
			continue
		}
		if strings.HasPrefix(trimmed, "#") {
			if strings.Contains(strings.ToLower(trimmed), "@required") {
				nextRequired = true
			}
			continue
		}
		inlineReq := strings.Contains(strings.ToLower(trimmed), "# @required") ||
			strings.Contains(strings.ToLower(trimmed), "#@required")
		if nextRequired || inlineReq {
			candidate := strings.TrimSpace(strings.TrimPrefix(trimmed, "export "))
			if eq := strings.IndexByte(candidate, '='); eq > 0 {
				key := strings.TrimSpace(candidate[:eq])
				if key != "" {
					out[key] = true
				}
			}
		}
		nextRequired = false
	}
	return out
}

func looksLikeLiveSecretInExample(val string) bool {
	v := strings.TrimSpace(val)
	if len(v) < 12 {
		return false
	}
	if strings.Contains(v, "${") || strings.HasPrefix(v, "<") && strings.HasSuffix(v, ">") {
		return false
	}
	lower := strings.ToLower(v)
	safeMarkers := [...]string{
		"changeme",
		"change-me",
		"change_me",
		"your-",
		"your_",
		"replace",
		"placeholder",
		"example",
		"dummy",
		"sample",
		"secret-here",
		"token-here",
		"key-here",
		"password-here",
		"localhost",
		"127.0.0.1",
		"postgres://user:pass@",
		"redis://localhost",
		"xxxx",
		"****",
		"000000",
	}
	for i := 0; i < len(safeMarkers); i++ {
		if strings.Contains(lower, safeMarkers[i]) {
			return false
		}
	}
	// Known live-credential prefixes or high-character-class diversity
	livePrefixes := [...]string{"sk_live_", "rk_live_", "ghp_", "gho_", "github_pat_", "xoxb-", "xoxp-", "akia", "eyjh"}
	for i := 0; i < len(livePrefixes); i++ {
		if strings.HasPrefix(lower, livePrefixes[i]) {
			return true
		}
	}
	if len(v) >= 20 {
		hasUpper, hasLower, hasDigit := false, false, false
		for i := 0; i < len(v); i++ {
			c := v[i]
			switch {
			case c >= 'A' && c <= 'Z':
				hasUpper = true
			case c >= 'a' && c <= 'z':
				hasLower = true
			case c >= '0' && c <= '9':
				hasDigit = true
			}
		}
		if hasUpper && hasLower && hasDigit {
			return true
		}
	}
	return false
}

// FormatOptions configures deterministic serialization of an Environment or map
// into canonical .env format.
type FormatOptions struct {
	// SortKeys emits keys in lexicographical order instead of Environment order.
	SortKeys bool
	// RedactSensitive replaces sensitive values with RedactedPlaceholder.
	RedactSensitive bool
	// IncludeProvenanceComments writes '# source: ...' comments above each variable.
	IncludeProvenanceComments bool
	// AlwaysQuote wraps all non-empty values in double quotes even when safe unquoted.
	AlwaysQuote bool
	// ExportPrefix prepends 'export ' before every KEY=VALUE assignment.
	ExportPrefix bool
}

// Format serializes the Environment into canonical, lossless .env text.
// For any valid UTF-8 key/value set without NUL bytes (when RedactSensitive is false),
// ParseString(env.Format(FormatOptions{})) reproduces env.Map() identically.
func (e *Environment) Format(opts FormatOptions) string {
	if e == nil || len(e.order) == 0 {
		return ""
	}
	keys := e.Keys()
	if opts.SortKeys {
		slices.Sort(keys)
	}

	var b bytes.Buffer
	for _, k := range keys {
		v := e.vars[k]
		if opts.IncludeProvenanceComments {
			b.WriteString("# source: ")
			b.WriteString(string(v.Source))
			if v.File != "" {
				b.WriteByte(' ')
				b.WriteString(v.File)
				if v.Line > 0 {
					fmt.Fprintf(&b, ":%d", v.Line)
				}
			}
			if v.Overridden && v.OverrodeSource != "" {
				b.WriteString(" (overrode ")
				b.WriteString(v.OverrodeSource)
				b.WriteByte(')')
			}
			b.WriteByte('\n')
		}
		if opts.ExportPrefix {
			b.WriteString("export ")
		}
		b.WriteString(v.Key)
		b.WriteByte('=')
		outVal := v.Value
		if opts.RedactSensitive && v.Sensitive {
			outVal = RedactedPlaceholder
		}
		writeFormattedValue(&b, outVal, opts.AlwaysQuote)
		b.WriteByte('\n')
	}
	return b.String()
}

// FormatMap serializes an arbitrary map[string]string into canonical, sorted .env
// format (always sorting keys so map iteration order is 100% deterministic).
func FormatMap(values map[string]string, opts FormatOptions) string {
	if len(values) == 0 {
		return ""
	}
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	var b bytes.Buffer
	for _, k := range keys {
		if opts.ExportPrefix {
			b.WriteString("export ")
		}
		b.WriteString(k)
		b.WriteByte('=')
		val := values[k]
		if opts.RedactSensitive && DefaultIsSensitiveKey(k) {
			val = RedactedPlaceholder
		}
		writeFormattedValue(&b, val, opts.AlwaysQuote)
		b.WriteByte('\n')
	}
	return b.String()
}

func writeFormattedValue(b *bytes.Buffer, val string, alwaysQuote bool) {
	if val == "" {
		if alwaysQuote {
			b.WriteString(`""`)
		}
		return
	}
	if !alwaysQuote && isSafeUnquoted(val) {
		b.WriteString(val)
		return
	}

	const hex = "0123456789abcdef"
	b.WriteByte('"')
	for i := 0; i < len(val); {
		c := val[i]
		switch c {
		case '\\':
			b.WriteString(`\\`)
			i++
		case '"':
			b.WriteString(`\"`)
			i++
		case '$':
			b.WriteString(`\$`)
			i++
		case '\n':
			b.WriteString(`\n`)
			i++
		case '\r':
			b.WriteString(`\r`)
			i++
		case '\t':
			b.WriteString(`\t`)
			i++
		case '\a':
			b.WriteString(`\a`)
			i++
		case '\b':
			b.WriteString(`\b`)
			i++
		case '\f':
			b.WriteString(`\f`)
			i++
		case '\v':
			b.WriteString(`\v`)
			i++
		default:
			if c < 0x20 || c == 0x7f {
				b.WriteString(`\u00`)
				b.WriteByte(hex[c>>4])
				b.WriteByte(hex[c&0x0f])
				i++
			} else if c < 0x80 {
				b.WriteByte(c)
				i++
			} else {
				r, sz := utf8.DecodeRuneInString(val[i:])
				b.WriteRune(r)
				i += sz
			}
		}
	}
	b.WriteByte('"')
}

func isSafeUnquoted(val string) bool {
	if val == "" {
		return true
	}
	// Leading or trailing whitespace requires quotes
	if val[0] == ' ' || val[0] == '\t' || val[0] == '"' || val[0] == '\'' || val[0] == '`' || val[0] == '#' {
		return false
	}
	last := val[len(val)-1]
	if last == ' ' || last == '\t' {
		return false
	}
	for i := 0; i < len(val); i++ {
		c := val[i]
		if c < 0x20 || c == 0x7f || c == ' ' || c == '\t' || c == '#' || c == '$' || c == '"' || c == '\'' || c == '`' || c == '\\' {
			return false
		}
	}
	return true
}
