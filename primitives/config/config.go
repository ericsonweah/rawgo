// Package config provides a zero-dependency, concurrency-safe, hierarchical
// configuration management primitive for Go applications with multi-source layering,
// typed accessors, struct decoding, schema & cross-field validation, taint-propagating
// interpolation, automatic secret redaction, and lock-free atomic reloading.
package config

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// InterpolationOptions controls ${key} and ${key:-default} variable expansion across layers.
type InterpolationOptions struct {
	Enabled            bool
	MaxDepth           int
	StrictUnresolved   bool
	AllowEnvReferences bool
	LookupEnv          func(string) (string, bool)
}

// LoadOptions configures multi-source merging, hierarchy conflict policy, interpolation,
// environment key mapping, and pre-activation schema validation.
type LoadOptions struct {
	MapMerge        MapMergeStrategy
	SliceMerge      SliceMergeStrategy
	StrictHierarchy bool
	EnvKeyMapper    EnvKeyMapper
	Interpolation   InterpolationOptions
	Schema          *Schema
}

// Config manages resolved configuration state backed by an immutable atomic Snapshot
// so concurrent readers execute with zero lock contention and point-in-time consistency.
type Config struct {
	snap   atomic.Pointer[Snapshot]
	parent *Config
	prefix string

	mu         sync.Mutex
	opts       LoadOptions
	sources    []Source
	manualSens map[string]bool
	nextSubID  uint64
	listeners  []listenerEntry
	watchers   []*Watcher
	closed     bool
}

// New creates an empty Config instance without reading any files, environment
// variables, or starting background goroutines.
func New() *Config {
	c := &Config{
		manualSens: make(map[string]bool),
	}
	c.snap.Store(newEmptySnapshot(1))
	return c
}

var prebuiltLoaderNames = [...]string{
	"loader[0]", "loader[1]", "loader[2]", "loader[3]",
	"loader[4]", "loader[5]", "loader[6]", "loader[7]",
}

// Load constructs a Config by applying LoaderFunc layers in order (later loaders
// override earlier ones). Preserves 100% backward compatibility with existing callers.
func Load(loaders ...LoaderFunc) (*Config, error) {
	c := &Config{
		manualSens: make(map[string]bool),
	}
	st := newBuildState(LoadOptions{})
	stage := make(map[string]string, 16)
	sources := make([]Source, 0, len(loaders))

	for i, loader := range loaders {
		if loader == nil {
			continue
		}
		clear(stage)
		if err := loader(stage); err != nil {
			return nil, err
		}
		var srcName string
		if i < len(prebuiltLoaderNames) {
			srcName = prebuiltLoaderNames[i]
		} else {
			srcName = fmt.Sprintf("loader[%d]", i)
		}
		for k, v := range stage {
			if err := st.putKey(srcName, k, v, false); err != nil {
				return nil, err
			}
		}
		sources = append(sources, loader)
	}

	c.sources = sources
	c.snap.Store(st.freeze(1))
	return c, nil
}

// LoadSources constructs a Config from rich structured and flat Sources using opts.
// Validation (if opts.Schema != nil) and interpolation (if opts.Interpolation.Enabled)
// run before activation; if any step fails, an error is returned and no active Config is created.
func LoadSources(ctx context.Context, opts LoadOptions, sources ...Source) (*Config, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	c := &Config{
		opts:       opts,
		sources:    append([]Source(nil), sources...),
		manualSens: make(map[string]bool),
	}
	snap, err := c.evaluateCandidate(ctx, opts, c.sources, 1)
	if err != nil {
		return nil, err
	}
	c.snap.Store(snap)
	return c, nil
}

func (c *Config) rootConfig() *Config {
	cur := c
	for cur.parent != nil {
		cur = cur.parent
	}
	return cur
}

func (c *Config) qualifyKey(key string) string {
	if c.prefix == "" {
		return key
	}
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return c.prefix
	}
	return c.prefix + "." + trimmed
}

// Snapshot returns the current immutable point-in-time Snapshot with zero allocations
// and zero mutex locks.
func (c *Config) Snapshot() *Snapshot {
	if c == nil {
		return newEmptySnapshot(0)
	}
	return c.rootConfig().snap.Load()
}

// Sub returns a live-reload-aware Config view scoped to the given hierarchical namespace
// prefix (for example, cfg.Sub("database.primary")). Lookups on the returned view resolve
// relative to prefix against the parent's atomic Snapshot.
func (c *Config) Sub(prefix string) *Config {
	root := c.rootConfig()
	fullPrefix := c.qualifyKey(prefix)
	segs := splitPathSegments(fullPrefix)
	return &Config{
		parent: root,
		prefix: joinCanonicalPath(segs),
	}
}

// Children returns the sorted immediate child keys under prefix (or under this Sub view if prefix == "").
func (c *Config) Children(prefix string) []string {
	return c.Snapshot().Children(c.qualifyKey(prefix))
}

// Reload re-evaluates all Sources registered on c, validates the candidate Snapshot
// against c's configured Schema (if any), and atomically swaps the active Snapshot.
// If any source, interpolation, or validation step fails, the previous valid Snapshot
// remains active and untouched.
func (c *Config) Reload(ctx context.Context) error {
	root := c.rootConfig()
	if ctx == nil {
		ctx = context.Background()
	}

	root.mu.Lock()
	if root.closed {
		root.mu.Unlock()
		return fmt.Errorf("config: cannot reload closed Config")
	}
	sources := append([]Source(nil), root.sources...)
	opts := root.opts
	manualSens := cloneBoolMap(root.manualSens)
	prevSnap := root.snap.Load()
	nextVer := prevSnap.Version() + 1

	candidate, err := evaluateCandidateWithManualSens(ctx, opts, sources, manualSens, nextVer)
	if err != nil {
		root.mu.Unlock()
		return err
	}

	changed := ComputeChangedKeys(prevSnap, candidate)
	root.snap.Store(candidate)
	listeners := append([]listenerEntry(nil), root.listeners...)
	root.mu.Unlock()

	if len(listeners) > 0 && len(changed) > 0 {
		ev := ChangeEvent{
			Old:         prevSnap,
			New:         candidate,
			ChangedKeys: changed,
		}
		for _, l := range listeners {
			if l.fn != nil {
				l.fn(ev)
			}
		}
	}
	return nil
}

// Replace atomically replaces the Sources registered on c, validates the resulting
// candidate Snapshot before activation, swaps the active Snapshot on success, or
// preserves the previous valid Snapshot and sources on failure.
func (c *Config) Replace(ctx context.Context, sources ...Source) error {
	root := c.rootConfig()
	if ctx == nil {
		ctx = context.Background()
	}

	root.mu.Lock()
	if root.closed {
		root.mu.Unlock()
		return fmt.Errorf("config: cannot replace closed Config")
	}
	opts := root.opts
	manualSens := cloneBoolMap(root.manualSens)
	prevSnap := root.snap.Load()
	nextVer := prevSnap.Version() + 1

	candidate, err := evaluateCandidateWithManualSens(ctx, opts, sources, manualSens, nextVer)
	if err != nil {
		root.mu.Unlock()
		return err
	}

	changed := ComputeChangedKeys(prevSnap, candidate)
	root.sources = append([]Source(nil), sources...)
	root.snap.Store(candidate)
	listeners := append([]listenerEntry(nil), root.listeners...)
	root.mu.Unlock()

	if len(listeners) > 0 && len(changed) > 0 {
		ev := ChangeEvent{
			Old:         prevSnap,
			New:         candidate,
			ChangedKeys: changed,
		}
		for _, l := range listeners {
			if l.fn != nil {
				l.fn(ev)
			}
		}
	}
	return nil
}

// SetSchema attaches or updates a Schema used to validate future Reload/Replace transitions
// and validates the currently active configuration against schema immediately.
func (c *Config) SetSchema(schema Schema) error {
	root := c.rootConfig()
	root.mu.Lock()
	prev := root.snap.Load()
	st := cloneFromSnapshot(prev, root.opts)
	for k := range root.manualSens {
		st.explicitSens[k] = true
	}
	candidate, err := validateBuildState(st, schema, prev.Version()+1)
	if err != nil {
		root.mu.Unlock()
		return err
	}
	schemaCopy := schema
	root.opts.Schema = &schemaCopy
	root.snap.Store(candidate)
	root.mu.Unlock()
	return nil
}

// OnChange registers a listener notified whenever Reload or Replace activates a
// Snapshot with one or more changed keys. Calling the returned function unsubscribes it.
func (c *Config) OnChange(fn ChangeListener) func() {
	root := c.rootConfig()
	root.mu.Lock()
	root.nextSubID++
	id := root.nextSubID
	root.listeners = append(root.listeners, listenerEntry{id: id, fn: fn})
	root.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			root.mu.Lock()
			defer root.mu.Unlock()
			for i, l := range root.listeners {
				if l.id == id {
					root.listeners = append(root.listeners[:i], root.listeners[i+1:]...)
					break
				}
			}
		})
	}
}

// Close stops all active Watchers owned by c and releases registered change listeners.
// Already-acquired Snapshots and read accessors remain safe to read after Close.
func (c *Config) Close() error {
	root := c.rootConfig()
	root.mu.Lock()
	root.closed = true
	watchers := append([]*Watcher(nil), root.watchers...)
	root.watchers = nil
	root.listeners = nil
	root.mu.Unlock()

	for _, w := range watchers {
		_ = w.Close()
	}
	return nil
}

func (c *Config) watchedFilePaths() []string {
	c.mu.Lock()
	sources := append([]Source(nil), c.sources...)
	c.mu.Unlock()

	seen := make(map[string]bool)
	var out []string
	for _, src := range sources {
		if fws, ok := src.(FileWatchSource); ok {
			for _, p := range fws.WatchedFiles() {
				if p != "" && !seen[p] {
					seen[p] = true
					out = append(out, p)
				}
			}
		}
	}
	sort.Strings(out)
	return out
}

func (c *Config) evaluateCandidate(ctx context.Context, opts LoadOptions, sources []Source, nextVer uint64) (*Snapshot, error) {
	return evaluateCandidateWithManualSens(ctx, opts, sources, c.manualSens, nextVer)
}

func evaluateCandidateWithManualSens(ctx context.Context, opts LoadOptions, sources []Source, manualSens map[string]bool, nextVer uint64) (*Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	st := newBuildState(opts)
	for k := range manualSens {
		st.explicitSens[k] = true
	}

	for i, src := range sources {
		if src == nil {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		name := fmt.Sprintf("source[%d]", i)
		if ns, ok := src.(namedSource); ok && ns.SourceName() != "" {
			name = ns.SourceName()
		}
		lb := &LayerBuilder{
			sourceName: name,
			state:      st,
		}
		if err := src.LoadSource(ctx, lb); err != nil {
			return nil, err
		}
	}

	if opts.Interpolation.Enabled {
		if err := applyInterpolation(st, opts.Interpolation); err != nil {
			return nil, err
		}
	}

	// Ensure manualSens flags apply to any resolved entries
	for k := range manualSens {
		if e, ok := st.flat[k]; ok && !e.sensitive {
			e.sensitive = true
			updateStateEntry(st, e)
		}
	}

	if opts.Schema != nil {
		return validateBuildState(st, *opts.Schema, nextVer)
	}
	return st.freeze(nextVer), nil
}

// Set sets a configuration key and updates its sensitivity status via copy-on-write
// atomic Snapshot publication.
func (c *Config) Set(key, value string) {
	_ = c.SetValue(key, value)
}

// SetValue sets a structured or scalar configuration value (string, int, float64,
// bool, []string, map[string]any, SecretValue, or nil) atomically.
func (c *Config) SetValue(key string, value any) error {
	root := c.rootConfig()
	qualKey := c.qualifyKey(key)

	root.mu.Lock()
	defer root.mu.Unlock()

	prev := root.snap.Load()
	st := cloneFromSnapshot(prev, root.opts)
	for k := range root.manualSens {
		st.explicitSens[k] = true
	}
	if err := st.putKey("set", qualKey, value, false); err != nil {
		return err
	}
	root.snap.Store(st.freeze(prev.Version() + 1))
	return nil
}

// MarkSensitive explicitly marks one or more keys as sensitive so their values are
// redacted across snapshots, logs, errors, and diagnostics.
func (c *Config) MarkSensitive(keys ...string) {
	root := c.rootConfig()

	// Fast lock-free check: if all keys are already sensitive in current snapshot, nothing to mutate!
	snap := root.snap.Load()
	needsUpdate := false
	for _, k := range keys {
		qk := c.qualifyKey(k)
		if e, ok := snap.lookupEntry(qk); ok {
			if !e.sensitive {
				needsUpdate = true
				break
			}
		} else if !IsSensitiveKey(qk) {
			needsUpdate = true
			break
		}
	}
	if !needsUpdate {
		return
	}

	root.mu.Lock()
	defer root.mu.Unlock()

	prev := root.snap.Load()
	st := cloneFromSnapshot(prev, root.opts)
	for _, k := range keys {
		norm := normalizeFlatKey(c.qualifyKey(k))
		if norm == "" {
			continue
		}
		root.manualSens[norm] = true
		st.explicitSens[norm] = true
		if e, ok := st.flat[norm]; ok && !e.sensitive {
			e.sensitive = true
			updateStateEntry(st, e)
		}
	}
	root.snap.Store(st.freeze(prev.Version() + 1))
}

// Has reports whether key exists in the configuration (including empty strings and explicit null).
func (c *Config) Has(key string) bool {
	return c.Snapshot().Has(c.qualifyKey(key))
}

// IsNull reports whether key was explicitly set to null.
func (c *Config) IsNull(key string) bool {
	return c.Snapshot().IsNull(c.qualifyKey(key))
}

// IsSensitive reports whether key is marked sensitive.
func (c *Config) IsSensitive(key string) bool {
	qk := c.qualifyKey(key)
	snap := c.Snapshot()
	if snap.IsSensitive(qk) {
		return true
	}
	root := c.rootConfig()
	root.mu.Lock()
	manual := root.manualSens[normalizeFlatKey(qk)]
	root.mu.Unlock()
	return manual
}

// Lookup returns the structured Value for key and whether the key exists.
func (c *Config) Lookup(key string) (Value, bool) {
	return c.Snapshot().Lookup(c.qualifyKey(key))
}

// Get retrieves the raw string value for key and reports whether it was present and non-empty.
func (c *Config) Get(key string) (string, bool) {
	if c.prefix == "" {
		return c.snap.Load().Get(key)
	}
	return c.Snapshot().Get(c.qualifyKey(key))
}

// String returns the string value for key, or fallback if unset, null, or empty.
func (c *Config) String(key, fallback string) string {
	if c.prefix == "" {
		return c.snap.Load().String(key, fallback)
	}
	return c.Snapshot().String(c.qualifyKey(key), fallback)
}

// RequireString returns the non-empty string value for key or a structured *AccessError.
func (c *Config) RequireString(key string) (string, error) {
	return c.Snapshot().RequireString(c.qualifyKey(key))
}

// Secret returns a SecretValue wrapper for key and ensures the key is marked sensitive.
// On steady-state reads (where the key is already known sensitive), Secret executes
// completely lock-free with zero heap allocations.
func (c *Config) Secret(key string) SecretValue {
	if c.prefix == "" {
		snap := c.snap.Load()
		if e, ok := snap.lookupEntry(key); ok {
			if !e.sensitive {
				c.MarkSensitive(key)
			}
			if e.kind == KindNull || e.kind == KindMap {
				return SecretValue{}
			}
			return SecretValue{raw: e.str}
		}
		if !IsSensitiveKey(key) {
			c.MarkSensitive(key)
		}
		return SecretValue{}
	}
	qk := c.qualifyKey(key)
	c.MarkSensitive(key)
	return c.Snapshot().Secret(qk)
}

// RequireSecret returns a non-empty SecretValue for key or a structured *AccessError.
func (c *Config) RequireSecret(key string) (SecretValue, error) {
	c.MarkSensitive(key)
	return c.Snapshot().RequireSecret(c.qualifyKey(key))
}

// Int parses the value for key as an integer, returning fallback if unset or null.
func (c *Config) Int(key string, fallback int) (int, error) {
	if c.prefix == "" {
		return c.snap.Load().Int(key, fallback)
	}
	return c.Snapshot().Int(c.qualifyKey(key), fallback)
}

// RequireInt returns the integer value for key or a structured *AccessError.
func (c *Config) RequireInt(key string) (int, error) {
	return c.Snapshot().RequireInt(c.qualifyKey(key))
}

// Int64 parses the value for key as an int64, returning fallback if unset or null.
func (c *Config) Int64(key string, fallback int64) (int64, error) {
	if c.prefix == "" {
		return c.snap.Load().Int64(key, fallback)
	}
	return c.Snapshot().Int64(c.qualifyKey(key), fallback)
}

// RequireInt64 returns the int64 value for key or a structured *AccessError.
func (c *Config) RequireInt64(key string) (int64, error) {
	return c.Snapshot().RequireInt64(c.qualifyKey(key))
}

// Uint64 parses the value for key as a uint64, returning fallback if unset or null.
func (c *Config) Uint64(key string, fallback uint64) (uint64, error) {
	if c.prefix == "" {
		return c.snap.Load().Uint64(key, fallback)
	}
	return c.Snapshot().Uint64(c.qualifyKey(key), fallback)
}

// RequireUint64 returns the uint64 value for key or a structured *AccessError.
func (c *Config) RequireUint64(key string) (uint64, error) {
	return c.Snapshot().RequireUint64(c.qualifyKey(key))
}

// Float64 parses the value for key as a finite float64, returning fallback if unset or null.
func (c *Config) Float64(key string, fallback float64) (float64, error) {
	if c.prefix == "" {
		return c.snap.Load().Float64(key, fallback)
	}
	return c.Snapshot().Float64(c.qualifyKey(key), fallback)
}

// RequireFloat64 returns the finite float64 value for key or a structured *AccessError.
func (c *Config) RequireFloat64(key string) (float64, error) {
	return c.Snapshot().RequireFloat64(c.qualifyKey(key))
}

// Bool parses the value for key as a boolean, returning fallback if unset or null.
func (c *Config) Bool(key string, fallback bool) (bool, error) {
	if c.prefix == "" {
		return c.snap.Load().Bool(key, fallback)
	}
	return c.Snapshot().Bool(c.qualifyKey(key), fallback)
}

// RequireBool returns the boolean value for key or a structured *AccessError.
func (c *Config) RequireBool(key string) (bool, error) {
	return c.Snapshot().RequireBool(c.qualifyKey(key))
}

// Duration parses the value for key as a time.Duration, returning fallback if unset or null.
func (c *Config) Duration(key string, fallback time.Duration) (time.Duration, error) {
	if c.prefix == "" {
		return c.snap.Load().Duration(key, fallback)
	}
	return c.Snapshot().Duration(c.qualifyKey(key), fallback)
}

// RequireDuration returns the time.Duration value for key or a structured *AccessError.
func (c *Config) RequireDuration(key string) (time.Duration, error) {
	return c.Snapshot().RequireDuration(c.qualifyKey(key))
}

// Strings returns a string slice for key, preserving structured array boundaries or
// splitting raw strings on sep (default ",").
func (c *Config) Strings(key, sep string) []string {
	if c.prefix == "" {
		return c.snap.Load().Strings(key, sep)
	}
	return c.Snapshot().Strings(c.qualifyKey(key), sep)
}

// StringSlice returns a slice of strings for key with explicit type checking.
func (c *Config) StringSlice(key string) ([]string, error) {
	return c.Snapshot().StringSlice(c.qualifyKey(key))
}

// IntSlice returns a slice of ints for key.
func (c *Config) IntSlice(key string) ([]int, error) {
	return c.Snapshot().IntSlice(c.qualifyKey(key))
}

// Float64Slice returns a slice of float64s for key.
func (c *Config) Float64Slice(key string) ([]float64, error) {
	return c.Snapshot().Float64Slice(c.qualifyKey(key))
}

// DurationSlice returns a slice of time.Duration values for key.
func (c *Config) DurationSlice(key string) ([]time.Duration, error) {
	return c.Snapshot().DurationSlice(c.qualifyKey(key))
}

// StringMap returns a map of immediate child key -> string value under key.
func (c *Config) StringMap(key string) (map[string]string, error) {
	return c.Snapshot().StringMap(c.qualifyKey(key))
}

// Unmarshal decodes the configuration (or Sub namespace) into target (non-nil struct/map pointer).
func (c *Config) Unmarshal(target any, opts ...DecodeOption) error {
	return c.Snapshot().UnmarshalKey(c.prefix, target, opts...)
}

// UnmarshalKey decodes the sub-namespace at key into target.
func (c *Config) UnmarshalKey(key string, target any, opts ...DecodeOption) error {
	return c.Snapshot().UnmarshalKey(c.qualifyKey(key), target, opts...)
}

// Validate applies schema rules, populates missing Rule.Default values, marks
// Rule.Sensitive keys, and returns a *ValidationError if any rule fails.
// When no defaults or new sensitivity markers need to be applied, Validate runs
// completely lock-free with zero allocations on valid inputs.
func (c *Config) Validate(rules ...Rule) error {
	if len(rules) == 0 {
		return nil
	}
	root := c.rootConfig()
	scopedRules := rules
	if c.prefix != "" {
		scopedRules = make([]Rule, len(rules))
		for i, r := range rules {
			r.Key = c.qualifyKey(r.Key)
			scopedRules[i] = r
		}
	}

	snap := root.snap.Load()
	if !rulesRequireMutation(snap, scopedRules) {
		return validateReadOnlySnapshot(snap, Schema{Rules: scopedRules})
	}

	root.mu.Lock()
	defer root.mu.Unlock()

	prev := root.snap.Load()
	st := cloneFromSnapshot(prev, root.opts)
	for k := range root.manualSens {
		st.explicitSens[k] = true
	}
	for _, r := range scopedRules {
		if r.Sensitive {
			norm := normalizeFlatKey(r.Key)
			if norm != "" {
				root.manualSens[norm] = true
			}
		}
	}
	updated, err := validateBuildState(st, Schema{Rules: scopedRules}, prev.Version()+1)
	root.snap.Store(updated)
	return err
}

// ValidateSchema evaluates a full Schema (including conditional rules and CrossValidators).
func (c *Config) ValidateSchema(schema Schema) error {
	root := c.rootConfig()
	snap := root.snap.Load()
	if !rulesRequireMutation(snap, schema.Rules) {
		return validateReadOnlySnapshot(snap, schema)
	}
	root.mu.Lock()
	defer root.mu.Unlock()

	prev := root.snap.Load()
	st := cloneFromSnapshot(prev, root.opts)
	for k := range root.manualSens {
		st.explicitSens[k] = true
	}
	updated, err := validateBuildState(st, schema, prev.Version()+1)
	if err == nil {
		root.snap.Store(updated)
	}
	return err
}

func rulesRequireMutation(snap *Snapshot, rules []Rule) bool {
	for _, r := range rules {
		if r.Key == "" {
			continue
		}
		e, exists := snap.lookupEntry(r.Key)
		if r.Default != "" && (!exists || e.kind == KindNull || (e.kind == KindString && e.str == "")) {
			return true
		}
		if r.Sensitive && (!exists || !e.sensitive) && !IsSensitiveKey(r.Key) {
			return true
		}
	}
	return false
}

// validateReadOnlySnapshot evaluates schema directly against an immutable Snapshot
// without cloning maps or acquiring locks.
func validateReadOnlySnapshot(snap *Snapshot, schema Schema) error {
	envKey := schema.EnvironmentKey
	if envKey == "" {
		envKey = "APP_ENV"
	}
	hasEnvRules := false
	for i := range schema.Rules {
		if len(schema.Rules[i].Environments) > 0 {
			hasEnvRules = true
			break
		}
	}
	var activeEnv string
	if hasEnvRules {
		activeEnv = strings.ToLower(strings.TrimSpace(snap.String(envKey, "")))
	}

	var problems []string
	var issues []ValidationIssue
	addIssue := func(key, code, msg string) {
		problems = append(problems, msg)
		issues = append(issues, ValidationIssue{Key: key, Code: code, Message: msg})
	}

	for i := range schema.Rules {
		r := &schema.Rules[i]
		if r.Key == "" {
			continue
		}
		if hasEnvRules && len(r.Environments) > 0 && !matchesEnvironment(activeEnv, r.Environments) {
			continue
		}
		e, exists := snap.lookupEntry(r.Key)
		required := r.Required
		if !required && r.RequiredIf != nil {
			required = r.RequiredIf(snap)
		}
		valMissing := !exists || e.kind == KindNull || (e.kind != KindSlice && strings.TrimSpace(e.str) == "") || (e.kind == KindSlice && len(e.sliceVal) == 0)
		if required && valMissing {
			key := normalizeFlatKey(r.Key)
			addIssue(key, "required", fmt.Sprintf("%s is required", key))
			continue
		}
		if !exists || e.kind == KindNull || (e.kind != KindSlice && e.str == "") {
			continue
		}

		switch r.Type {
		case TypeInt:
			n, err := parseEntryInt64(e, strconv.IntSize)
			if err != nil {
				key := e.flatKey
				addIssue(key, "type_int", fmt.Sprintf("%s must be a valid integer (got %q)", key, displayValueForRule(e, r.Sensitive)))
				continue
			}
			if r.MinInt != nil && int(n) < *r.MinInt {
				addIssue(e.flatKey, "min_int", fmt.Sprintf("%s must be >= %d", e.flatKey, *r.MinInt))
			}
			if r.MaxInt != nil && int(n) > *r.MaxInt {
				addIssue(e.flatKey, "max_int", fmt.Sprintf("%s must be <= %d", e.flatKey, *r.MaxInt))
			}
		case TypeFloat:
			f, err := parseEntryFloat64(e, 64)
			if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
				addIssue(e.flatKey, "type_float", fmt.Sprintf("%s must be a valid float (got %q)", e.flatKey, displayValueForRule(e, r.Sensitive)))
				continue
			}
			if r.MinFloat != nil && f < *r.MinFloat {
				addIssue(e.flatKey, "min_float", fmt.Sprintf("%s must be >= %v", e.flatKey, *r.MinFloat))
			}
			if r.MaxFloat != nil && f > *r.MaxFloat {
				addIssue(e.flatKey, "max_float", fmt.Sprintf("%s must be <= %v", e.flatKey, *r.MaxFloat))
			}
		case TypePort:
			n, err := parseEntryInt64(e, strconv.IntSize)
			if err != nil || n < 1 || n > 65535 {
				addIssue(e.flatKey, "type_port", fmt.Sprintf("%s must be a valid TCP port (1-65535, got %q)", e.flatKey, displayValueForRule(e, r.Sensitive)))
				continue
			}
		case TypeBool:
			if _, err := parseEntryBool(e); err != nil {
				addIssue(e.flatKey, "type_bool", fmt.Sprintf("%s must be a valid boolean (got %q)", e.flatKey, displayValueForRule(e, r.Sensitive)))
				continue
			}
		case TypeDuration:
			d, err := parseEntryDuration(e)
			if err != nil {
				addIssue(e.flatKey, "type_duration", fmt.Sprintf("%s must be a valid duration (got %q)", e.flatKey, displayValueForRule(e, r.Sensitive)))
				continue
			}
			if r.MinDuration != nil && d < *r.MinDuration {
				addIssue(e.flatKey, "min_duration", fmt.Sprintf("%s must be >= %s", e.flatKey, *r.MinDuration))
			}
			if r.MaxDuration != nil && d > *r.MaxDuration {
				addIssue(e.flatKey, "max_duration", fmt.Sprintf("%s must be <= %s", e.flatKey, *r.MaxDuration))
			}
		case TypeURL:
			u, err := url.Parse(strings.TrimSpace(e.str))
			if err != nil || u.Scheme == "" || u.Host == "" {
				addIssue(e.flatKey, "type_url", fmt.Sprintf("%s must be a valid URL with scheme and host (got %q)", e.flatKey, displayValueForRule(e, r.Sensitive)))
				continue
			}
		case TypeHostPort:
			host, portStr, err := net.SplitHostPort(strings.TrimSpace(e.str))
			if err != nil || strings.TrimSpace(host) == "" {
				addIssue(e.flatKey, "type_hostport", fmt.Sprintf("%s must be a valid host:port (got %q)", e.flatKey, displayValueForRule(e, r.Sensitive)))
				continue
			}
			p, pErr := strconv.Atoi(portStr)
			if pErr != nil || p < 1 || p > 65535 {
				addIssue(e.flatKey, "type_hostport", fmt.Sprintf("%s must have a valid TCP port 1-65535 (got %q)", e.flatKey, displayValueForRule(e, r.Sensitive)))
				continue
			}
		case TypeStrings:
			items, sErr := snap.StringSlice(r.Key)
			if sErr != nil {
				addIssue(e.flatKey, "type_strings", fmt.Sprintf("%s must be a valid string list", e.flatKey))
				continue
			}
			if r.MinLen != nil && len(items) < *r.MinLen {
				addIssue(e.flatKey, "min_len", fmt.Sprintf("%s must contain at least %d item(s)", e.flatKey, *r.MinLen))
			}
			if r.MaxLen != nil && len(items) > *r.MaxLen {
				addIssue(e.flatKey, "max_len", fmt.Sprintf("%s must contain at most %d item(s)", e.flatKey, *r.MaxLen))
			}
		default:
			if r.MinLen != nil && len(e.str) < *r.MinLen {
				addIssue(e.flatKey, "min_len", fmt.Sprintf("%s must be at least %d characters", e.flatKey, *r.MinLen))
			}
			if r.MaxLen != nil && len(e.str) > *r.MaxLen {
				addIssue(e.flatKey, "max_len", fmt.Sprintf("%s must be at most %d characters", e.flatKey, *r.MaxLen))
			}
		}

		if r.Pattern != "" {
			re, err := regexp.Compile(r.Pattern)
			if err != nil {
				addIssue(e.flatKey, "invalid_pattern", fmt.Sprintf("%s has invalid schema regex: %v", e.flatKey, err))
			} else if !re.MatchString(e.str) {
				addIssue(e.flatKey, "pattern_mismatch", fmt.Sprintf("%s does not match required pattern %q (got %q)", e.flatKey, r.Pattern, displayValueForRule(e, r.Sensitive)))
			}
		}

		if len(r.AllowedValues) > 0 {
			matched := false
			for _, allowed := range r.AllowedValues {
				if e.str == allowed {
					matched = true
					break
				}
			}
			if !matched {
				addIssue(e.flatKey, "allowed_values", fmt.Sprintf("%s must be one of [%s] (got %q)", e.flatKey, strings.Join(r.AllowedValues, ", "), displayValueForRule(e, r.Sensitive)))
			}
		}

		if r.Validator != nil {
			if err := r.Validator(e.str); err != nil {
				addIssue(e.flatKey, "custom_validator", fmt.Sprintf("%s failed validation: %v", e.flatKey, err))
			}
		}
	}

	for _, cv := range schema.CrossValidators {
		if cv != nil {
			if err := cv(snap); err != nil {
				addIssue("", "cross_field", err.Error())
			}
		}
	}

	if len(problems) > 0 {
		return &ValidationError{Problems: problems, Issues: issues}
	}
	return nil
}

func displayValueForRule(e entry, ruleSens bool) string {
	if e.sensitive || ruleSens || IsSensitiveKey(e.flatKey) {
		return RedactedMask
	}
	return e.str
}

// RedactedSnapshot returns a map copy of all configuration values (or values under
// this Sub namespace) with sensitive entries replaced by RedactedMask.
func (c *Config) RedactedSnapshot() map[string]string {
	snap := c.Snapshot()
	if c.prefix == "" {
		return snap.RedactedSnapshot()
	}
	flatPrefix := segmentsToFlatKey(splitPathSegments(c.prefix)) + "_"
	dotPrefix := c.prefix + "."
	out := make(map[string]string)
	for k, e := range snap.flat {
		if e.kind == KindNull {
			continue
		}
		var subKey string
		if strings.HasPrefix(e.dotPath, dotPrefix) {
			subKey = normalizeFlatKey(strings.TrimPrefix(e.dotPath, dotPrefix))
		} else if strings.HasPrefix(k, flatPrefix) {
			subKey = strings.TrimPrefix(k, flatPrefix)
		} else {
			continue
		}
		if e.sensitive || IsSensitiveKey(k) {
			if e.str == "" {
				out[subKey] = ""
			} else {
				out[subKey] = RedactedMask
			}
		} else {
			out[subKey] = e.str
		}
	}
	return out
}

// LogValue implements slog.LogValuer so logging a *Config emits only redacted values.
func (c *Config) LogValue() slog.Value {
	snap := c.RedactedSnapshot()
	keys := make([]string, 0, len(snap))
	for k := range snap {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	attrs := make([]slog.Attr, 0, len(keys))
	for _, k := range keys {
		attrs = append(attrs, slog.String(k, snap[k]))
	}
	return slog.GroupValue(attrs...)
}

func cloneBoolMap(in map[string]bool) map[string]bool {
	out := make(map[string]bool, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
