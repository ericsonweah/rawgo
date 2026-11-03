package dotenv

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// SourceKind identifies where a resolved variable originated.
type SourceKind string

const (
	SourceStream     SourceKind = "stream"
	SourceFile       SourceKind = "file"
	SourceMap        SourceKind = "map"
	SourceProcessEnv SourceKind = "process_env"
)

// VariableState distinguishes absent, explicitly empty, and non-empty variables.
type VariableState uint8

const (
	// StateAbsent indicates the variable is not defined in any loaded source.
	StateAbsent VariableState = iota
	// StateEmpty indicates the variable is explicitly defined with Value == "" (e.g. KEY= or KEY="").
	StateEmpty
	// StateSet indicates the variable is defined with a non-empty value.
	StateSet
)

func (s VariableState) String() string {
	switch s {
	case StateEmpty:
		return "empty"
	case StateSet:
		return "set"
	default:
		return "absent"
	}
}

// Variable holds a resolved environment variable together with full origin,
// override, empty-vs-absent, and sensitivity provenance.
type Variable struct {
	Key            string
	Value          string
	Source         SourceKind
	File           string
	Line           int
	Column         int
	IsEmpty        bool
	Overridden     bool
	OverrodeSource string
	ProtectedByEnv bool
	Exported       bool
	Sensitive      bool
}

// State returns StateEmpty when Value == "" or StateSet otherwise.
func (v Variable) State() VariableState {
	if v.IsEmpty || v.Value == "" {
		return StateEmpty
	}
	return StateSet
}

// Redacted returns a secret-safe RedactedValue wrapper for logging and serialization.
func (v Variable) Redacted() RedactedValue {
	return NewRedactedValue(v.Key, v.Value, v.Sensitive)
}

// Options configures parsing, variable resolution, security bounds, and
// precedence behavior. Zero-value Options use strict, safe defaults.
type Options struct {
	// Mode selects ModeStrict (default) or ModePermissive.
	Mode ParseMode
	// DuplicatePolicy controls repeated keys within the same file (default DuplicateLastWins).
	DuplicatePolicy DuplicatePolicy
	// UnresolvedPolicy controls references to undefined variables without fallbacks (default UnresolvedError).
	UnresolvedPolicy UnresolvedPolicy

	// DisableExpand disables ${VAR} and $VAR variable interpolation when true.
	DisableExpand bool
	// DisableUnbracedVars restricts variable expansion to braced ${VAR} syntax when true.
	DisableUnbracedVars bool

	// Key syntax extensions (default enforces POSIX [A-Za-z_][A-Za-z0-9_]*).
	AllowDotsInKeys          bool
	AllowHyphensInKeys       bool
	AllowLeadingDigitsInKeys bool
	UppercaseKeys            bool

	// Quoting & literal syntax flags. Shell execution is NEVER performed under any setting.
	AllowBacktickQuotes       bool
	AllowLiteralCommandSyntax bool
	PreserveCRLF              bool

	// Security & resource bounds (0 uses DefaultMaxFileBytes / DefaultMaxValueBytes / DefaultMaxExpandDepth).
	MaxFileBytes     int64
	MaxValueBytes    int
	MaxExpandDepth   int
	PermissionPolicy PermissionPolicy
	MaxFilePerm      fs.FileMode
	RejectSymlinks   bool

	// Process environment interaction.
	// IgnoreProcessEnv isolates resolution completely from os.LookupEnv when true.
	IgnoreProcessEnv bool
	// ProcessEnvPrecedence causes existing variables in LookupEnv / os.LookupEnv
	// to take precedence over declarations in loaded .env files when true.
	ProcessEnvPrecedence bool
	// LookupEnv overrides os.LookupEnv for hermetic testing or custom secret/env backends.
	LookupEnv func(key string) (string, bool)

	// Overrides supplies explicit programmatic key/value overrides applied above file layers.
	Overrides map[string]string

	// SensitiveMatcher classifies sensitive keys for redaction (defaults to DefaultIsSensitiveKey).
	SensitiveMatcher SensitiveMatcher
}

func (o Options) normalized() Options {
	if o.MaxFileBytes <= 0 {
		o.MaxFileBytes = DefaultMaxFileBytes
	}
	if o.MaxValueBytes <= 0 {
		o.MaxValueBytes = DefaultMaxValueBytes
	}
	if o.MaxExpandDepth <= 0 {
		o.MaxExpandDepth = DefaultMaxExpandDepth
	}
	if o.MaxFilePerm == 0 {
		o.MaxFilePerm = DefaultSecureFilePerms
	}
	if o.SensitiveMatcher == nil {
		o.SensitiveMatcher = DefaultIsSensitiveKey
	}
	if !o.IgnoreProcessEnv && o.LookupEnv == nil {
		o.LookupEnv = os.LookupEnv
	}
	return o
}

func (o Options) toParseConfig(file string) parseConfig {
	return parseConfig{
		file:                      file,
		mode:                      o.Mode,
		dupPolicy:                 o.DuplicatePolicy,
		disableExpand:             o.DisableExpand,
		allowUnbracedVars:         !o.DisableUnbracedVars,
		allowDotsInKeys:           o.AllowDotsInKeys,
		allowHyphensInKeys:        o.AllowHyphensInKeys,
		allowLeadingDigitsInKeys:  o.AllowLeadingDigitsInKeys,
		uppercaseKeys:             o.UppercaseKeys,
		allowBacktickQuotes:       o.AllowBacktickQuotes,
		allowLiteralCommandSyntax: o.AllowLiteralCommandSyntax,
		preserveCRLF:              o.PreserveCRLF,
	}
}

// FileSpec describes a single environment file to load, including whether a
// missing file is an error (Required: true) or silently skipped (Required: false).
type FileSpec struct {
	Path     string
	Required bool
}

// LayerOptions configures deterministic multi-file convention loading:
//  1. BaseFile (default ".env")
//  2. "<BaseFile>.<Environment>" (when Environment != "")
//  3. "<BaseFile>.local" (when EnableLocalOverrides is true and Environment != "testing", or IncludeLocalInTesting is true)
//  4. "<BaseFile>.<Environment>.local" (when EnableLocalOverrides is true and Environment != "")
//  5. ExtraFiles (in slice order)
//  6. Options.Overrides
//  7. Process environment (when OverrideProcessEnv is false)
type LayerOptions struct {
	// Dir is the directory containing the environment files (defaults to ".").
	Dir string
	// BaseFile is the base filename inside Dir (defaults to ".env").
	BaseFile string
	// Environment is the target runtime profile (e.g. "development", "production", "testing").
	Environment string
	// DetectEnvironmentKey, when non-empty (e.g. "APP_ENV" or "GO_ENV") and Environment == "",
	// inspects LookupEnv/os.LookupEnv (and BaseFile if present) to select Environment automatically.
	DetectEnvironmentKey string
	// RequireBaseFile fails with ErrMissingRequired if BaseFile does not exist.
	RequireBaseFile bool
	// RequireEnvironmentFile fails with ErrMissingRequired if "<BaseFile>.<Environment>" does not exist.
	RequireEnvironmentFile bool
	// EnableLocalOverrides enables ".env.local" and ".env.<Environment>.local" layers.
	EnableLocalOverrides bool
	// IncludeLocalInTesting allows ".env.local" even when Environment == "testing".
	IncludeLocalInTesting bool
	// OverrideProcessEnv allows file layers to override existing OS process variables.
	// By default (false), existing OS process variables take highest precedence.
	OverrideProcessEnv bool
	// ExtraFiles appends additional explicit files above the convention cascade.
	ExtraFiles []FileSpec
	// Options customizes parsing, resolution, permissions, and security bounds.
	Options Options
}

// Environment is an immutable, concurrency-safe snapshot of resolved variables,
// provenance metadata, loaded files, and non-fatal diagnostics.
// Multiple goroutines may safely read from an *Environment concurrently without locks.
type Environment struct {
	vars        map[string]Variable
	order       []string
	loadedFiles []string
	diagnostics []Diagnostic
	matcher     SensitiveMatcher
}

// Len returns the number of resolved variables in the Environment.
func (e *Environment) Len() int {
	if e == nil {
		return 0
	}
	return len(e.vars)
}

// Keys returns all variable names in deterministic declaration/layer order.
func (e *Environment) Keys() []string {
	if e == nil {
		return nil
	}
	out := make([]string, len(e.order))
	copy(out, e.order)
	return out
}

// LoadedFiles returns the ordered list of files that existed and were loaded.
func (e *Environment) LoadedFiles() []string {
	if e == nil {
		return nil
	}
	out := make([]string, len(e.loadedFiles))
	copy(out, e.loadedFiles)
	return out
}

// Diagnostics returns a copy of all non-fatal warnings and policy notices.
func (e *Environment) Diagnostics() []Diagnostic {
	if e == nil || len(e.diagnostics) == 0 {
		return nil
	}
	out := make([]Diagnostic, len(e.diagnostics))
	copy(out, e.diagnostics)
	return out
}

// State reports whether key is StateAbsent, StateEmpty, or StateSet.
func (e *Environment) State(key string) VariableState {
	if e == nil {
		return StateAbsent
	}
	v, ok := e.vars[key]
	if !ok {
		return StateAbsent
	}
	return v.State()
}

// Has reports whether key is defined in the Environment (including empty values).
func (e *Environment) Has(key string) bool {
	if e == nil {
		return false
	}
	_, ok := e.vars[key]
	return ok
}

// Get returns the value for key and true if defined, or ("", false) if absent.
func (e *Environment) Get(key string) (string, bool) {
	if e == nil {
		return "", false
	}
	v, ok := e.vars[key]
	if !ok {
		return "", false
	}
	return v.Value, true
}

// Value returns the string value for key, or "" if absent.
func (e *Environment) Value(key string) string {
	v, _ := e.Get(key)
	return v
}

// ValueOr returns the value for key if defined (even if empty), or fallback if absent.
func (e *Environment) ValueOr(key, fallback string) string {
	if v, ok := e.Get(key); ok {
		return v
	}
	return fallback
}

// ValueOrDefault returns fallback when key is either absent OR empty ("").
func (e *Environment) ValueOrDefault(key, fallback string) string {
	if v, ok := e.Get(key); ok && v != "" {
		return v
	}
	return fallback
}

// Lookup returns the full Variable provenance metadata for key.
func (e *Environment) Lookup(key string) (Variable, bool) {
	if e == nil {
		return Variable{}, false
	}
	v, ok := e.vars[key]
	return v, ok
}

// Redacted returns a secret-safe RedactedValue for key suitable for logging or JSON output.
func (e *Environment) Redacted(key string) RedactedValue {
	if e == nil {
		return RedactedValue{key: key}
	}
	v, ok := e.vars[key]
	if !ok {
		sens := DefaultIsSensitiveKey(key)
		if e.matcher != nil {
			sens = e.matcher(key)
		}
		return RedactedValue{key: key, present: false, sensitive: sens}
	}
	return v.Redacted()
}

// Entries returns all Variable metadata records in deterministic order.
func (e *Environment) Entries() []Variable {
	if e == nil {
		return nil
	}
	out := make([]Variable, 0, len(e.order))
	for _, k := range e.order {
		out = append(out, e.vars[k])
	}
	return out
}

// Map returns a defensive copy of all resolved key/value pairs.
// Modifying the returned map does not mutate the Environment.
func (e *Environment) Map() map[string]string {
	if e == nil {
		return map[string]string{}
	}
	out := make(map[string]string, len(e.vars))
	for k, v := range e.vars {
		out[k] = v.Value
	}
	return out
}

// RedactedMap returns a copy of all variables with sensitive values replaced by RedactedPlaceholder.
func (e *Environment) RedactedMap() map[string]string {
	if e == nil {
		return map[string]string{}
	}
	out := make(map[string]string, len(e.vars))
	for k, v := range e.vars {
		if v.Sensitive {
			out[k] = RedactedPlaceholder
		} else {
			out[k] = v.Value
		}
	}
	return out
}

// Parse reads dotenv-formatted content from r in strict, hermetic mode (without
// consulting or mutating os.Environ) and returns the resolved key/value map.
func Parse(r io.Reader) (map[string]string, error) {
	data, err := readReaderBounded(r, DefaultMaxFileBytes)
	if err != nil {
		return nil, err
	}
	src := string(data)
	Zeroize(data)
	return parseHermeticMap(src)
}

// ParseBytes parses dotenv-formatted bytes in strict, hermetic mode without
// consulting or mutating os.Environ.
func ParseBytes(data []byte) (map[string]string, error) {
	if int64(len(data)) > DefaultMaxFileBytes {
		return nil, fmt.Errorf("%w: input exceeds limit of %d bytes", ErrInputTooLarge, DefaultMaxFileBytes)
	}
	return parseHermeticMap(string(data))
}

// ParseString parses a dotenv-formatted string in strict, hermetic mode without
// consulting or mutating os.Environ.
func ParseString(src string) (map[string]string, error) {
	if int64(len(src)) > DefaultMaxFileBytes {
		return nil, fmt.Errorf("%w: input exceeds limit of %d bytes", ErrInputTooLarge, DefaultMaxFileBytes)
	}
	return parseHermeticMap(src)
}

func parseHermeticMap(src string) (map[string]string, error) {
	opts := Options{IgnoreProcessEnv: true}.normalized()
	cfg := opts.toParseConfig("")

	// Ultra-fast single-map path when input contains no '$' character at all!
	if strings.IndexByte(src, '$') < 0 {
		est := len(src)/48 + 4
		if est > 2048 {
			est = 2048
		}
		out := make(map[string]string, est)
		cfg.directMap = out
		cfg.maxValueBytes = opts.MaxValueBytes
		if _, err := parseSource(src, cfg); err != nil {
			return nil, err
		}
		return out, nil
	}

	pRes, err := parseSource(src, cfg)
	if err != nil {
		return nil, err
	}

	// Fast path when no entries require ${VAR} / $VAR expansion!
	if !pRes.anyNeedsExpand {
		out := make(map[string]string, len(pRes.entries))
		for i := range pRes.entries {
			e := &pRes.entries[i]
			if len(e.val) > opts.MaxValueBytes {
				return nil, &ResolutionError{
					Line:   e.line,
					Key:    e.key,
					Code:   ErrInputTooLarge,
					Reason: fmt.Sprintf("value length %d exceeds maximum %d bytes", len(e.val), opts.MaxValueBytes),
				}
			}
			out[e.key] = e.val
		}
		return out, nil
	}

	n := len(pRes.entries)
	nodes := make([]bindingNode, n)
	index := make(map[string]int, n)
	topIndices := make([]int, n)
	for i := range pRes.entries {
		e := &pRes.entries[i]
		nodes[i] = bindingNode{
			key:         e.key,
			rawVal:      e.val,
			source:      SourceStream,
			line:        e.line,
			col:         e.col,
			quote:       e.quote,
			exported:    e.exported,
			needsExpand: e.needsExpand,
			prevIdx:     -1,
		}
		index[e.key] = i
		topIndices[i] = i
	}

	res := resolver{
		nodes:                 nodes,
		index:                 index,
		topIndices:            topIndices,
		allowProcessEnvLookup: false,
		mode:                  opts.Mode,
		unresolvedPolicy:      opts.UnresolvedPolicy,
		allowUnbracedVars:     !opts.DisableUnbracedVars,
		maxDepth:              opts.MaxExpandDepth,
		maxValueBytes:         opts.MaxValueBytes,
	}
	if err := res.resolveAll(); err != nil {
		return nil, err
	}

	out := make(map[string]string, n)
	for i := range nodes {
		out[nodes[i].key] = nodes[i].resolvedVal
	}
	return out, nil
}

// ParseWithOptions parses dotenv content from r using explicit Options and
// returns an immutable *Environment without mutating os.Environ.
func ParseWithOptions(r io.Reader, opts Options) (*Environment, error) {
	opts = opts.normalized()
	data, err := readReaderBounded(r, opts.MaxFileBytes)
	if err != nil {
		return nil, err
	}
	src := string(data)
	Zeroize(data)
	return parseStringsLayered([]layerInput{{source: SourceStream, content: src}}, opts)
}

// ReadFile reads and resolves a single .env file into a fresh map without
// mutating os.Environ. Process environment variables may satisfy ${VAR}
// references, while the file's own keys reflect the file's resolved values.
func ReadFile(path string) (map[string]string, error) {
	env, err := LoadFiles([]FileSpec{{Path: path, Required: true}}, Options{})
	if err != nil {
		return nil, err
	}
	return env.Map(), nil
}

// ReadFiles reads and layers multiple required .env files (later files override
// earlier files) into an *Environment without mutating os.Environ.
func ReadFiles(paths ...string) (*Environment, error) {
	specs := make([]FileSpec, len(paths))
	for i, p := range paths {
		specs[i] = FileSpec{Path: p, Required: true}
	}
	return LoadFiles(specs, Options{})
}

// LoadFiles loads, layers, and resolves the given FileSpecs according to opts
// without mutating os.Environ.
func LoadFiles(specs []FileSpec, opts Options) (*Environment, error) {
	opts = opts.normalized()
	layers := make([]layerInput, 0, len(specs))
	var preDiags []Diagnostic
	var loadedFiles []string
	var missingRequired []string

	for _, spec := range specs {
		cleanPath := filepath.Clean(spec.Path)
		data, permDiag, err := readFileBounded(cleanPath, opts.MaxFileBytes, opts.PermissionPolicy, opts.MaxFilePerm, opts.RejectSymlinks)
		if permDiag != nil {
			preDiags = append(preDiags, *permDiag)
		}
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				if spec.Required {
					missingRequired = append(missingRequired, cleanPath)
				}
				continue
			}
			return nil, err
		}
		src := string(data)
		Zeroize(data)
		loadedFiles = append(loadedFiles, cleanPath)
		layers = append(layers, layerInput{
			source:  SourceFile,
			file:    cleanPath,
			content: src,
		})
	}

	if len(missingRequired) > 0 {
		return nil, &ValidationError{
			Code:         ErrMissingRequired,
			MissingFiles: missingRequired,
			Reason:       "required environment file(s) not found",
		}
	}

	env, err := parseStringsLayered(layers, opts)
	if err != nil {
		return nil, err
	}
	env.loadedFiles = loadedFiles
	if len(preDiags) > 0 {
		combined := make([]Diagnostic, 0, len(preDiags)+len(env.diagnostics))
		combined = append(combined, preDiags...)
		combined = append(combined, env.diagnostics...)
		env.diagnostics = combined
	}
	return env, nil
}

// PlannedFiles computes the exact ordered list of FileSpecs that LoadLayered
// will evaluate for the given LayerOptions, allowing callers and tests to
// inspect the precedence cascade deterministically.
func PlannedFiles(opts LayerOptions) []FileSpec {
	dir := opts.Dir
	if dir == "" {
		dir = "."
	}
	base := opts.BaseFile
	if base == "" {
		base = ".env"
	}
	envName := strings.TrimSpace(opts.Environment)

	var specs []FileSpec
	join := func(name string) string {
		return filepath.Join(dir, name)
	}

	// 1. Base file (e.g. .env)
	specs = append(specs, FileSpec{Path: join(base), Required: opts.RequireBaseFile})

	// 2. Environment-specific file (e.g. .env.development, .env.production, .env.testing)
	if envName != "" {
		specs = append(specs, FileSpec{
			Path:     join(base + "." + envName),
			Required: opts.RequireEnvironmentFile,
		})
	}

	// 3. Local machine overrides (.env.local), skipped when Environment is "test" or "testing" by default
	if opts.EnableLocalOverrides {
		if (envName != "testing" && envName != "test") || opts.IncludeLocalInTesting {
			specs = append(specs, FileSpec{Path: join(base + ".local"), Required: false})
		}
		// 4. Environment-specific local overrides (.env.<env>.local)
		if envName != "" {
			specs = append(specs, FileSpec{Path: join(base + "." + envName + ".local"), Required: false})
		}
	}

	// 5. Explicit extra files
	specs = append(specs, opts.ExtraFiles...)
	return specs
}

// LoadLayered loads a deterministic multi-file cascade (e.g., .env -> .env.<env>
// -> .env.local -> .env.<env>.local) into an isolated *Environment without
// mutating os.Environ. By default, existing OS process environment variables
// take precedence unless opts.OverrideProcessEnv is true.
func LoadLayered(opts LayerOptions) (*Environment, error) {
	resolvedOpts := opts.Options
	if !opts.OverrideProcessEnv && !resolvedOpts.IgnoreProcessEnv {
		resolvedOpts.ProcessEnvPrecedence = true
	}
	norm := resolvedOpts.normalized()

	// Optionally detect Environment from OS env or base .env when DetectEnvironmentKey is configured.
	if strings.TrimSpace(opts.Environment) == "" && opts.DetectEnvironmentKey != "" {
		if norm.LookupEnv != nil {
			if v, ok := norm.LookupEnv(opts.DetectEnvironmentKey); ok && strings.TrimSpace(v) != "" {
				opts.Environment = strings.TrimSpace(v)
			}
		}
		if strings.TrimSpace(opts.Environment) == "" {
			dir := opts.Dir
			if dir == "" {
				dir = "."
			}
			base := opts.BaseFile
			if base == "" {
				base = ".env"
			}
			basePath := filepath.Join(dir, base)
			if baseEnv, err := LoadFiles([]FileSpec{{Path: basePath, Required: false}}, norm); err == nil {
				if v, ok := baseEnv.Get(opts.DetectEnvironmentKey); ok && strings.TrimSpace(v) != "" {
					opts.Environment = strings.TrimSpace(v)
				}
			}
		}
	}

	if err := validateEnvironmentProfileName(opts.Environment); err != nil {
		return nil, err
	}

	specs := PlannedFiles(opts)
	return LoadFiles(specs, resolvedOpts)
}

func validateEnvironmentProfileName(envName string) error {
	if envName == "" {
		return nil
	}
	if strings.ContainsAny(envName, `/\`) || envName == "." || envName == ".." || strings.Contains(envName, "..") {
		return &ValidationError{
			Code:   ErrInvalidKey,
			Reason: fmt.Sprintf("invalid environment profile name %q (path separators and '..' are forbidden)", envName),
		}
	}
	return nil
}

// ApplyOptions configures explicit application of an *Environment to the process
// environment (os.Setenv) or a custom target environment mutator.
type ApplyOptions struct {
	// OverrideExisting overwrites variables that are already defined in the
	// target process environment when true. When false (default), existing
	// process variables are preserved untouched.
	OverrideExisting bool
	// OnlyKeys restricts application to the specified subset of variable keys when non-empty.
	OnlyKeys []string
	// LookupEnv overrides os.LookupEnv (useful for custom targets or testing).
	LookupEnv func(key string) (string, bool)
	// SetEnv overrides os.Setenv.
	SetEnv func(key, value string) error
	// UnsetEnv overrides os.Unsetenv for AppliedChanges.Restore().
	UnsetEnv func(key string) error
}

type priorEnvState struct {
	existed bool
	value   string
}

// AppliedChanges summarizes variables written to the process environment by
// Apply and supports deterministic rollback via Restore() so repeated loads in
// tests or reload workflows do not accumulate stale global state.
type AppliedChanges struct {
	AppliedKeys []string
	SkippedKeys []string
	priors      map[string]priorEnvState
	setEnv      func(key, value string) error
	unsetEnv    func(key string) error
}

// Restore reverts every key modified by Apply back to its exact pre-Apply state
// (restoring prior values or unsetting newly introduced keys).
func (c *AppliedChanges) Restore() error {
	if c == nil || len(c.priors) == 0 {
		return nil
	}
	setFn := c.setEnv
	if setFn == nil {
		setFn = os.Setenv
	}
	unsetFn := c.unsetEnv
	if unsetFn == nil {
		unsetFn = os.Unsetenv
	}
	var firstErr error
	// Restore in reverse application order.
	for i := len(c.AppliedKeys) - 1; i >= 0; i-- {
		k := c.AppliedKeys[i]
		p, ok := c.priors[k]
		if !ok {
			continue
		}
		var err error
		if p.existed {
			err = setFn(k, p.value)
		} else {
			err = unsetFn(k)
		}
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// Apply explicitly writes variables from env into the OS process environment
// (or custom ApplyOptions callbacks).
//
// Concurrency note: OS process environment variables are process-global state.
// While individual os.Setenv / os.Getenv calls acquire Go's runtime syscall lock,
// multi-key updates are not atomic with respect to concurrent goroutines reading
// os.Getenv. Call Apply during single-threaded process startup before spawning
// background workers, or pass isolated *Environment values directly to components.
func Apply(env *Environment, opts ApplyOptions) (*AppliedChanges, error) {
	if env == nil {
		return &AppliedChanges{}, nil
	}
	lookupFn := opts.LookupEnv
	if lookupFn == nil {
		lookupFn = os.LookupEnv
	}
	setFn := opts.SetEnv
	if setFn == nil {
		setFn = os.Setenv
	}
	unsetFn := opts.UnsetEnv
	if unsetFn == nil {
		unsetFn = os.Unsetenv
	}

	var allowFilter map[string]struct{}
	if len(opts.OnlyKeys) > 0 {
		allowFilter = make(map[string]struct{}, len(opts.OnlyKeys))
		for _, k := range opts.OnlyKeys {
			allowFilter[k] = struct{}{}
		}
	}

	changes := &AppliedChanges{
		priors:   make(map[string]priorEnvState, len(env.order)),
		setEnv:   setFn,
		unsetEnv: unsetFn,
	}

	for _, key := range env.order {
		if allowFilter != nil {
			if _, ok := allowFilter[key]; !ok {
				continue
			}
		}
		v := env.vars[key]
		priorVal, existed := lookupFn(key)
		if existed && !opts.OverrideExisting {
			changes.SkippedKeys = append(changes.SkippedKeys, key)
			continue
		}
		if err := setFn(key, v.Value); err != nil {
			// Roll back partial changes so process environment stays consistent on failure.
			_ = changes.Restore()
			return nil, fmt.Errorf("dotenv: failed setting process variable %q: %w", sanitizeDiagnosticToken(key, 64), err)
		}
		changes.priors[key] = priorEnvState{existed: existed, value: priorVal}
		changes.AppliedKeys = append(changes.AppliedKeys, key)
	}
	return changes, nil
}

// Load reads ".env" (when len(paths) == 0, optional if absent? No: explicit Load()
// requires ".env" just like standard Go dotenv libraries!) or each specified path
// in order, and applies unset variables to the OS process environment without
// overwriting already-defined process variables.
func Load(paths ...string) error {
	if len(paths) == 0 {
		paths = []string{".env"}
	}
	specs := make([]FileSpec, len(paths))
	for i, p := range paths {
		specs[i] = FileSpec{Path: p, Required: true}
	}
	env, err := LoadFiles(specs, Options{ProcessEnvPrecedence: true})
	if err != nil {
		return err
	}
	_, err = Apply(env, ApplyOptions{OverrideExisting: false})
	return err
}

// Overload reads ".env" (when len(paths) == 0) or each specified path in order,
// and applies all resolved variables to the OS process environment, overriding
// any previously set process variables.
func Overload(paths ...string) error {
	if len(paths) == 0 {
		paths = []string{".env"}
	}
	specs := make([]FileSpec, len(paths))
	for i, p := range paths {
		specs[i] = FileSpec{Path: p, Required: true}
	}
	env, err := LoadFiles(specs, Options{ProcessEnvPrecedence: false})
	if err != nil {
		return err
	}
	_, err = Apply(env, ApplyOptions{OverrideExisting: true})
	return err
}

type layerInput struct {
	source  SourceKind
	file    string
	content string
}

func parseStringsLayered(layers []layerInput, opts Options) (*Environment, error) {
	opts = opts.normalized()

	var nodes []bindingNode
	index := make(map[string]int)
	var order []string
	var diags []Diagnostic
	anyExpand := false

	// 1. Parse each source layer in ascending precedence order.
	for _, layer := range layers {
		pRes, err := parseSource(layer.content, opts.toParseConfig(layer.file))
		if err != nil {
			return nil, err
		}
		if pRes.anyNeedsExpand {
			anyExpand = true
		}
		if len(pRes.diagnostics) > 0 {
			diags = append(diags, pRes.diagnostics...)
		}
		if nodes == nil && len(pRes.entries) > 0 {
			capHint := len(pRes.entries) + len(opts.Overrides) + 4
			nodes = make([]bindingNode, 0, capHint)
			index = make(map[string]int, capHint)
			order = make([]string, 0, capHint)
		}

		for i := range pRes.entries {
			entry := &pRes.entries[i]
			prevIdx, hasPrev := index[entry.key]
			overridden := hasPrev
			overrodeSrc := ""
			if hasPrev {
				overrodeSrc = describeNodeSource(&nodes[prevIdx])
				diags = append(diags, Diagnostic{
					Severity: SeverityInfo,
					Code:     DiagOverriddenByLayer,
					File:     entry.file,
					Line:     entry.line,
					Column:   entry.col,
					Key:      entry.key,
					Message:  fmt.Sprintf("overrides %s", overrodeSrc),
				})
			} else {
				prevIdx = -1
				order = append(order, entry.key)
			}

			newIdx := len(nodes)
			nodes = append(nodes, bindingNode{
				key:            entry.key,
				rawVal:         entry.val,
				source:         layer.source,
				file:           entry.file,
				line:           entry.line,
				col:            entry.col,
				quote:          entry.quote,
				exported:       entry.exported,
				needsExpand:    entry.needsExpand,
				overridden:     overridden,
				overrodeSource: overrodeSrc,
				prevIdx:        prevIdx,
			})
			index[entry.key] = newIdx
		}
	}

	// 2. Apply explicit programmatic Options.Overrides in sorted key order for determinism.
	if len(opts.Overrides) > 0 {
		overrideKeys := make([]string, 0, len(opts.Overrides))
		for k := range opts.Overrides {
			overrideKeys = append(overrideKeys, k)
		}
		slices.Sort(overrideKeys)
		cfg := opts.toParseConfig("")
		for _, rawKey := range overrideKeys {
			key := rawKey
			if cfg.uppercaseKeys {
				key = asciiUpper(key)
			}
			if badIdx := validateKey(key, cfg); badIdx >= 0 {
				return nil, &ParseError{
					Key:    key,
					Code:   ErrInvalidKey,
					Reason: fmt.Sprintf("invalid character %q in Overrides key", key[badIdx]),
				}
			}
			val := opts.Overrides[rawKey]
			prevIdx, hasPrev := index[key]
			overridden := hasPrev
			overrodeSrc := ""
			if hasPrev {
				overrodeSrc = describeNodeSource(&nodes[prevIdx])
			} else {
				prevIdx = -1
				order = append(order, key)
			}
			newIdx := len(nodes)
			nodes = append(nodes, bindingNode{
				key:            key,
				rawVal:         val,
				resolvedVal:    val,
				source:         SourceMap,
				quote:          quoteSingle,
				needsExpand:    false,
				overridden:     overridden,
				overrodeSource: overrodeSrc,
				prevIdx:        prevIdx,
				state:          nodeResolved,
			})
			index[key] = newIdx
		}
	}

	// 3. Apply OS process-environment precedence to declared keys when ProcessEnvPrecedence is active.
	if !opts.IgnoreProcessEnv && opts.ProcessEnvPrecedence && opts.LookupEnv != nil {
		for _, key := range order {
			if osVal, exists := opts.LookupEnv(key); exists {
				prevIdx, hasPrev := index[key]
				overrodeSrc := ""
				if hasPrev {
					overrodeSrc = describeNodeSource(&nodes[prevIdx])
					diags = append(diags, Diagnostic{
						Severity: SeverityInfo,
						Code:     DiagProtectedByProcessEnv,
						File:     nodes[prevIdx].file,
						Line:     nodes[prevIdx].line,
						Key:      key,
						Message:  fmt.Sprintf("process environment takes precedence over %s", overrodeSrc),
					})
				} else {
					prevIdx = -1
				}
				newIdx := len(nodes)
				nodes = append(nodes, bindingNode{
					key:            key,
					rawVal:         osVal,
					resolvedVal:    osVal,
					source:         SourceProcessEnv,
					quote:          quoteSingle,
					needsExpand:    false,
					overridden:     hasPrev,
					overrodeSource: overrodeSrc,
					protectedByEnv: true,
					prevIdx:        prevIdx,
					state:          nodeResolved,
				})
				index[key] = newIdx
			}
		}
	}

	topIndices := make([]int, len(order))
	for i, key := range order {
		topIndices[i] = index[key]
	}

	// 4. Resolve variable interpolations deterministically across the merged graph.
	if anyExpand {
		res := resolver{
			nodes:                 nodes,
			index:                 index,
			topIndices:            topIndices,
			processLookup:         opts.LookupEnv,
			allowProcessEnvLookup: !opts.IgnoreProcessEnv,
			mode:                  opts.Mode,
			unresolvedPolicy:      opts.UnresolvedPolicy,
			allowUnbracedVars:     !opts.DisableUnbracedVars,
			preserveCRLF:          opts.PreserveCRLF,
			allowDotsInKeys:       opts.AllowDotsInKeys,
			allowHyphensInKeys:    opts.AllowHyphensInKeys,
			allowLeadingDigits:    opts.AllowLeadingDigitsInKeys,
			maxDepth:              opts.MaxExpandDepth,
			maxValueBytes:         opts.MaxValueBytes,
		}
		if err := res.resolveAll(); err != nil {
			return nil, err
		}
		if len(res.diagnostics) > 0 {
			diags = append(diags, res.diagnostics...)
		}
	} else {
		for _, idx := range topIndices {
			n := &nodes[idx]
			if n.state != nodeResolved {
				if len(n.rawVal) > opts.MaxValueBytes {
					return nil, &ResolutionError{
						File:   n.file,
						Line:   n.line,
						Key:    n.key,
						Code:   ErrInputTooLarge,
						Reason: fmt.Sprintf("value length %d exceeds maximum %d bytes", len(n.rawVal), opts.MaxValueBytes),
					}
				}
				n.resolvedVal = n.rawVal
				n.state = nodeResolved
			}
		}
	}

	// 5. Materialize immutable Environment snapshot.
	vars := make(map[string]Variable, len(order))
	for _, idx := range topIndices {
		node := &nodes[idx]
		vars[node.key] = Variable{
			Key:            node.key,
			Value:          node.resolvedVal,
			Source:         node.source,
			File:           node.file,
			Line:           node.line,
			Column:         node.col,
			IsEmpty:        node.resolvedVal == "",
			Overridden:     node.overridden,
			OverrodeSource: node.overrodeSource,
			ProtectedByEnv: node.protectedByEnv,
			Exported:       node.exported,
			Sensitive:      opts.SensitiveMatcher(node.key),
		}
	}

	return &Environment{
		vars:        vars,
		order:       order,
		diagnostics: diags,
		matcher:     opts.SensitiveMatcher,
	}, nil
}

func describeNodeSource(n *bindingNode) string {
	switch n.source {
	case SourceFile:
		if n.file != "" && n.line > 0 {
			return fmt.Sprintf("%s:%d", n.file, n.line)
		}
		return n.file
	case SourceStream:
		if n.line > 0 {
			return fmt.Sprintf("stream:%d", n.line)
		}
		return "stream"
	case SourceProcessEnv:
		return "process_env"
	case SourceMap:
		return "overrides_map"
	default:
		return string(n.source)
	}
}
