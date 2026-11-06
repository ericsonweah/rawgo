package logger

import (
	"crypto/sha256"
	"encoding"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

// Default masks emitted by Redactor.
const (
	DefaultRedactedMask = "[REDACTED]"
	RedactedErrorMask   = "[REDACTED:ERROR]"
	RedactedPanicMask   = "[REDACTED:PANIC]"
)

// RedactAction defines how a matched sensitive attribute is transformed.
type RedactAction int

const (
	// RedactReplace replaces the sensitive value with a static mask (default "[REDACTED]").
	RedactReplace RedactAction = iota
	// RedactRemove drops the attribute completely from the emitted record.
	RedactRemove
	// RedactMaskPartial masks middle runes while preserving a bounded prefix/suffix
	// when the string is sufficiently long, falling back to full replacement for short strings.
	RedactMaskPartial
	// RedactHash replaces the value with a deterministic SHA-256 prefix ("sha256:<16hex>")
	// suitable for log correlation without exposing plaintext.
	RedactHash
	// RedactCustom invokes a custom FieldRedactor callback. If the callback errors or
	// panics, Redactor fails closed and emits RedactedErrorMask ("[REDACTED:ERROR]").
	RedactCustom
)

// FieldRedactor is a custom transformation callback for RedactCustom rules.
// Returning an error or panicking never falls back to the raw value; Redactor
// substitutes RedactedErrorMask.
type FieldRedactor func(path string, val slog.Value) (slog.Value, error)

// RedactRule configures a single key or path matching rule.
type RedactRule struct {
	// PathPattern matches the dot-delimited attribute path (e.g., "auth.password",
	// "*.secret", "headers.authorization"). Supports "*" matching a single segment
	// and "**" matching zero or more segments.
	PathPattern string
	// ExactKey matches the attribute's leaf key name (e.g., "ssn", "cvv").
	ExactKey string
	// KeyFragment matches if the attribute's leaf key contains this substring.
	KeyFragment string
	// CaseSensitive enables case-sensitive matching for this rule (default is case-insensitive).
	CaseSensitive bool
	// Action specifies how matched attributes are redacted.
	Action RedactAction
	// Replacement overrides the mask string for RedactReplace.
	Replacement string
	// PrefixKeep is the number of leading runes preserved by RedactMaskPartial (default 2).
	PrefixKeep int
	// SuffixKeep is the number of trailing runes preserved by RedactMaskPartial (default 2).
	SuffixKeep int
	// Custom is the callback invoked when Action == RedactCustom.
	Custom FieldRedactor
}

// RedactPolicy defines the complete sensitive-data handling configuration.
//
// Precedence order (highest to lowest):
//  1. Explicit PathPattern rules in Rules (more specific / longer patterns first).
//  2. AllowPaths (explicitly exempted dot-delimited paths, e.g. "metrics.token_count").
//  3. Explicit ExactKey rules in Rules.
//  4. AllowKeys (explicitly exempted leaf keys, e.g. "token_count").
//  5. Explicit KeyFragment rules in Rules + ExtraKeyFragments + default fragments
//     (unless DisableDefaultFragments is true).
//  6. Value-level pattern scrubbers (when ScrubValues is true).
type RedactPolicy struct {
	// Mask is the default replacement string for RedactReplace (defaults to "[REDACTED]").
	Mask string
	// DisableDefaultFragments disables the built-in sensitive key fragment list.
	DisableDefaultFragments bool
	// ExtraKeyFragments adds case-insensitive key substrings that trigger RedactReplace.
	ExtraKeyFragments []string
	// AllowKeys exempts specific case-insensitive leaf keys from fragment matching
	// (for example, "token_count" or "secret_version").
	AllowKeys []string
	// AllowPaths exempts specific case-insensitive dot-delimited paths from fragment
	// and exact-key matching (for example, "usage.token_count").
	AllowPaths []string
	// Rules defines custom path, exact-key, or fragment rules with specific actions.
	Rules []RedactRule
	// ScrubValues enables pattern-based scrubbing inside string and error values
	// for Bearer tokens, JWTs, PEM private keys, and URL userinfo credentials.
	ScrubValues bool
	// ScrubMessages applies value-pattern scrubbing to the log Record.Message as well
	// when ScrubValues is true.
	ScrubMessages bool
	// StructureErrors converts error values in slog.Any into structured group attributes
	// ("message", "type", "code", "causes") with redaction applied.
	StructureErrors bool
	// MaxResolveDepth bounds recursive slog.LogValuer resolution (default 8).
	MaxResolveDepth int
	// MaxValueDepth bounds deep traversal of nested groups, maps, slices, and structs (default 8).
	MaxValueDepth int
	// MaxCollectionElements bounds the number of elements retained per slice or map (default 128).
	MaxCollectionElements int
	// MaxStringBytes bounds the maximum UTF-8 byte length of any single string value (default 32768).
	MaxStringBytes int
}

// DefaultRedactPolicy returns the standard production RedactPolicy with built-in
// sensitive key fragments, value-pattern scrubbing, and safe traversal bounds.
func DefaultRedactPolicy() RedactPolicy {
	return RedactPolicy{
		Mask:                  DefaultRedactedMask,
		ScrubValues:           true,
		ScrubMessages:         true,
		MaxResolveDepth:       8,
		MaxValueDepth:         8,
		MaxCollectionElements: 128,
		MaxStringBytes:        32 * 1024,
	}
}

var defaultSensitiveFragments = []string{
	"password",
	"passwd",
	"passphrase",
	"secret",
	"token",
	"authorization",
	"cookie",
	"set-cookie",
	"api_key",
	"apikey",
	"api-key",
	"private_key",
	"privatekey",
	"credential",
	"dsn",
	"session_id",
	"sessionid",
	"csrf",
	"signing_key",
	"client_secret",
	"access_key",
	"refresh_token",
	"id_token",
}

// Precompiled value-scrubbing regular expressions for common credential formats.
var (
	reBearerToken = regexp.MustCompile(`(?i)\b(Bearer\s+)[A-Za-z0-9._~+/=-]{8,}`)
	reJWT         = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{5,}\.eyJ[A-Za-z0-9_-]{5,}\.[A-Za-z0-9_-]{5,}\b`)
	reURLUserInfo = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://[^/\s:@]+:)([^@\s/]+)(@)`)
	rePEMBlock    = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	reKVSecret    = regexp.MustCompile(`(?i)\b(password|passwd|secret|api_key|apikey|token|access_key)(\s*[:=]\s*["']?)([^"'\s,;}{]+)`)
)

type compiledRedactPolicy struct {
	gen                   uint64
	mask                  string
	pathRules             []compiledRule
	exactRules            []compiledRule
	fragmentRules         []compiledRule
	allowKeys             map[string]struct{}
	allowPaths            []string
	scrubValues           bool
	scrubMessages         bool
	structureErrors       bool
	maxResolveDepth       int
	maxValueDepth         int
	maxCollectionElements int
	maxStringBytes        int
}

type compiledRule struct {
	rule         RedactRule
	pathSegments []string
	exactKey     string
	fragment     string
	specificity  int
}

// Redactor applies configurable sensitive-data protection and value sanitization.
// A Redactor is safe for concurrent use by multiple goroutines and supports
// atomic runtime policy updates via UpdatePolicy.
type Redactor struct {
	policy atomic.Pointer[compiledRedactPolicy]
	gen    atomic.Uint64
	onErr  func(path string, err error)
}

// NewRedactor compiles policy and returns a concurrency-safe Redactor.
func NewRedactor(policy RedactPolicy) *Redactor {
	r := &Redactor{}
	r.UpdatePolicy(policy)
	return r
}

// UpdatePolicy atomically replaces the active RedactPolicy and increments the
// policy generation counter so previously bound attributes on child loggers are
// re-evaluated against the updated rules on subsequent log operations.
func (r *Redactor) UpdatePolicy(policy RedactPolicy) {
	gen := r.gen.Add(1)
	compiled := compilePolicy(policy, gen)
	r.policy.Store(compiled)
}

// Generation returns the current monotonically increasing policy generation ID.
func (r *Redactor) Generation() uint64 {
	if r == nil {
		return 0
	}
	p := r.policy.Load()
	if p == nil {
		return 0
	}
	return p.gen
}

func compilePolicy(p RedactPolicy, gen uint64) *compiledRedactPolicy {
	mask := p.Mask
	if mask == "" {
		mask = DefaultRedactedMask
	}
	maxResolve := p.MaxResolveDepth
	if maxResolve <= 0 {
		maxResolve = 8
	}
	maxDepth := p.MaxValueDepth
	if maxDepth <= 0 {
		maxDepth = 8
	}
	maxElems := p.MaxCollectionElements
	if maxElems <= 0 {
		maxElems = 128
	}
	maxStr := p.MaxStringBytes
	if maxStr <= 0 {
		maxStr = 32 * 1024
	}

	cp := &compiledRedactPolicy{
		gen:                   gen,
		mask:                  mask,
		allowKeys:             make(map[string]struct{}, len(p.AllowKeys)),
		scrubValues:           p.ScrubValues,
		scrubMessages:         p.ScrubMessages,
		structureErrors:       p.StructureErrors,
		maxResolveDepth:       maxResolve,
		maxValueDepth:         maxDepth,
		maxCollectionElements: maxElems,
		maxStringBytes:        maxStr,
	}

	for _, ak := range p.AllowKeys {
		k := strings.ToLower(strings.TrimSpace(ak))
		if k != "" {
			cp.allowKeys[k] = struct{}{}
		}
	}
	for _, ap := range p.AllowPaths {
		clean := strings.ToLower(strings.TrimSpace(ap))
		if clean != "" {
			cp.allowPaths = append(cp.allowPaths, clean)
		}
	}

	for _, rule := range p.Rules {
		if rule.Replacement == "" {
			rule.Replacement = mask
		}
		if rule.PrefixKeep < 0 {
			rule.PrefixKeep = 0
		}
		if rule.SuffixKeep < 0 {
			rule.SuffixKeep = 0
		}
		if rule.PrefixKeep == 0 && rule.SuffixKeep == 0 && rule.Action == RedactMaskPartial {
			rule.PrefixKeep = 2
			rule.SuffixKeep = 2
		}
		if strings.TrimSpace(rule.PathPattern) != "" {
			pat := strings.TrimSpace(rule.PathPattern)
			if !rule.CaseSensitive {
				pat = strings.ToLower(pat)
			}
			segs := strings.Split(pat, ".")
			spec := 0
			for _, s := range segs {
				if s != "*" && s != "**" {
					spec += 10 + len(s)
				} else {
					spec += 1
				}
			}
			cp.pathRules = append(cp.pathRules, compiledRule{
				rule:         rule,
				pathSegments: segs,
				specificity:  spec,
			})
		} else if strings.TrimSpace(rule.ExactKey) != "" {
			ek := strings.TrimSpace(rule.ExactKey)
			if !rule.CaseSensitive {
				ek = strings.ToLower(ek)
			}
			cp.exactRules = append(cp.exactRules, compiledRule{
				rule:        rule,
				exactKey:    ek,
				specificity: len(ek),
			})
		} else if strings.TrimSpace(rule.KeyFragment) != "" {
			frag := strings.TrimSpace(rule.KeyFragment)
			if !rule.CaseSensitive {
				frag = strings.ToLower(frag)
			}
			cp.fragmentRules = append(cp.fragmentRules, compiledRule{
				rule:        rule,
				fragment:    frag,
				specificity: len(frag),
			})
		}
	}

	// Sort path rules by descending specificity so more specific patterns win.
	sort.SliceStable(cp.pathRules, func(i, j int) bool {
		return cp.pathRules[i].specificity > cp.pathRules[j].specificity
	})

	for _, extra := range p.ExtraKeyFragments {
		frag := strings.ToLower(strings.TrimSpace(extra))
		if frag != "" {
			cp.fragmentRules = append(cp.fragmentRules, compiledRule{
				rule: RedactRule{
					KeyFragment: frag,
					Action:      RedactReplace,
					Replacement: mask,
				},
				fragment:    frag,
				specificity: len(frag),
			})
		}
	}

	if !p.DisableDefaultFragments {
		for _, frag := range defaultSensitiveFragments {
			cp.fragmentRules = append(cp.fragmentRules, compiledRule{
				rule: RedactRule{
					KeyFragment: frag,
					Action:      RedactReplace,
					Replacement: mask,
				},
				fragment:    frag,
				specificity: len(frag),
			})
		}
	}

	return cp
}

// ScrubMessage sanitizes control characters and, when configured, scrubs
// sensitive credential patterns from a log record's primary message string.
func (r *Redactor) ScrubMessage(msg string) string {
	if r == nil {
		return sanitizeString(msg, 32*1024, false, DefaultRedactedMask)
	}
	p := r.policy.Load()
	return sanitizeString(msg, p.maxStringBytes, p.scrubValues && p.scrubMessages, p.mask)
}

// SanitizeAttr resolves LogValuers, applies path- and key-based redaction rules,
// deeply sanitizes composite values (groups, maps, slices, structs, errors, floats),
// and returns the resulting slog.Attr plus a boolean indicating whether the attribute
// should be kept (false when RedactRemove drops the attribute or the attribute is empty).
func (r *Redactor) SanitizeAttr(groups []string, a slog.Attr, errHook func(path string, err error)) (slog.Attr, bool) {
	if r == nil {
		return a, !a.Equal(slog.Attr{})
	}
	p := r.policy.Load()
	return p.sanitizeAttr(groups, a, 0, errHook)
}

func (p *compiledRedactPolicy) sanitizeAttr(groups []string, a slog.Attr, depth int, errHook func(path string, err error)) (slog.Attr, bool) {
	val, resolveFailed := p.resolveValue(a.Value, joinPath(groups, a.Key), errHook)
	if a.Key == "" && val.Kind() == slog.KindGroup {
		// Inline empty-key group: sanitize children directly within the current group path.
		sub := val.Group()
		if len(sub) == 0 {
			return slog.Attr{}, false
		}
		var kept []slog.Attr
		for _, child := range sub {
			if sa, ok := p.sanitizeAttr(groups, child, depth+1, errHook); ok {
				if sa.Key == "" && sa.Value.Kind() == slog.KindGroup {
					kept = append(kept, sa.Value.Group()...)
				} else {
					kept = append(kept, sa)
				}
			}
		}
		if len(kept) == 0 {
			return slog.Attr{}, false
		}
		return slog.Attr{Key: "", Value: slog.GroupValue(kept...)}, true
	}

	if a.Key == "" && val.Equal(slog.Value{}) {
		return slog.Attr{}, false
	}

	path := joinPath(groups, a.Key)

	// Check if the group/attribute key itself matches a redaction rule.
	if rule, matched := p.matchRule(path, a.Key); matched {
		if rule.Action == RedactRemove {
			return slog.Attr{}, false
		}
		redactedVal := p.applyRule(path, val, resolveFailed, rule, errHook)
		return slog.Attr{Key: a.Key, Value: redactedVal}, true
	}

	// If LogValuer panicked or exceeded max resolve depth on a non-redacted key,
	// emit the safe diagnostic mask returned by resolveValue.
	if resolveFailed {
		return slog.Attr{Key: a.Key, Value: val}, true
	}

	if depth >= p.maxValueDepth {
		return slog.String(a.Key, "<max_depth_exceeded>"), true
	}

	if val.Kind() == slog.KindGroup {
		orig := val.Group()
		if len(orig) == 0 {
			return slog.Attr{}, false
		}
		nextGroups := appendGroup(groups, a.Key)
		kept := make([]slog.Attr, 0, len(orig))
		for _, child := range orig {
			if sa, ok := p.sanitizeAttr(nextGroups, child, depth+1, errHook); ok {
				if sa.Key == "" && sa.Value.Kind() == slog.KindGroup {
					kept = append(kept, sa.Value.Group()...)
				} else {
					kept = append(kept, sa)
				}
			}
		}
		if len(kept) == 0 {
			return slog.Attr{}, false
		}
		return slog.Attr{Key: a.Key, Value: slog.GroupValue(kept...)}, true
	}

	cleanVal := p.sanitizeLeafValue(groups, a.Key, path, val, depth, errHook)
	return slog.Attr{Key: a.Key, Value: cleanVal}, true
}

func (p *compiledRedactPolicy) resolveValue(v slog.Value, path string, errHook func(path string, err error)) (resolved slog.Value, failed bool) {
	curr := v
	for i := 0; i < p.maxResolveDepth; i++ {
		if curr.Kind() != slog.KindLogValuer {
			return curr, false
		}
		lv := curr.LogValuer()
		if lv == nil {
			return slog.StringValue("<nil>"), false
		}
		next, panicked, err := safeResolveLogValuer(lv)
		if panicked {
			if errHook != nil {
				errHook(path, err)
			}
			return slog.StringValue(RedactedPanicMask), true
		}
		curr = next
	}
	if curr.Kind() == slog.KindLogValuer {
		if errHook != nil {
			errHook(path, fmt.Errorf("logger: LogValuer exceeded max resolve depth (%d)", p.maxResolveDepth))
		}
		return slog.StringValue(RedactedErrorMask), true
	}
	return curr, false
}

func safeResolveLogValuer(lv slog.LogValuer) (val slog.Value, panicked bool, err error) {
	defer func() {
		if rec := recover(); rec != nil {
			panicked = true
			err = fmt.Errorf("logger: LogValuer.LogValue panicked: %v", rec)
			val = slog.StringValue(RedactedPanicMask)
		}
	}()
	return lv.LogValue(), false, nil
}

func toLowerFast(s string) string {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || c >= utf8.RuneSelf {
			return strings.ToLower(s)
		}
	}
	return s
}

func containsFoldBearer(s string) bool {
	const needle = "bearer "
	if len(s) < len(needle) {
		return false
	}
	for i := 0; i <= len(s)-len(needle); i++ {
		c0 := s[i]
		if c0 != 'b' && c0 != 'B' {
			continue
		}
		if strings.EqualFold(s[i:i+len(needle)], needle) {
			return true
		}
	}
	return false
}

func (p *compiledRedactPolicy) matchRule(path, key string) (RedactRule, bool) {
	if key == "" && path == "" {
		return RedactRule{}, false
	}
	lowerKey := toLowerFast(key)
	lowerPath := lowerKey
	if path != key {
		lowerPath = toLowerFast(path)
	}

	// 1. Explicit PathPattern rules (highest precedence).
	if len(p.pathRules) > 0 && path != "" {
		rawSegs := strings.Split(path, ".")
		lowerSegs := rawSegs
		if lowerPath != path {
			lowerSegs = strings.Split(lowerPath, ".")
		}
		for _, cr := range p.pathRules {
			segs := lowerSegs
			if cr.rule.CaseSensitive {
				segs = rawSegs
			}
			if matchPathSegments(cr.pathSegments, segs) {
				return cr.rule, true
			}
		}
	}

	// 2. Explicit AllowPaths exemption.
	if len(p.allowPaths) > 0 {
		for _, ap := range p.allowPaths {
			if ap == lowerPath || matchPathSegments(strings.Split(ap, "."), strings.Split(lowerPath, ".")) {
				return RedactRule{}, false
			}
		}
	}

	// 3. Explicit ExactKey rules.
	for _, cr := range p.exactRules {
		candidate := lowerKey
		if cr.rule.CaseSensitive {
			candidate = key
		}
		if candidate != "" && candidate == cr.exactKey {
			return cr.rule, true
		}
	}

	// 4. Explicit AllowKeys exemption.
	if len(p.allowKeys) > 0 {
		if _, ok := p.allowKeys[lowerKey]; ok {
			return RedactRule{}, false
		}
	}

	// 5. KeyFragment rules (including ExtraKeyFragments and built-in default fragments).
	for _, cr := range p.fragmentRules {
		candidate := lowerKey
		if cr.rule.CaseSensitive {
			candidate = key
		}
		if candidate != "" && cr.fragment != "" && strings.Contains(candidate, cr.fragment) {
			return cr.rule, true
		}
	}

	return RedactRule{}, false
}

func matchPathSegments(pattern, target []string) bool {
	if len(pattern) == 0 {
		return len(target) == 0
	}
	if pattern[0] == "**" {
		if matchPathSegments(pattern[1:], target) {
			return true
		}
		if len(target) > 0 {
			return matchPathSegments(pattern, target[1:])
		}
		return false
	}
	if len(target) == 0 {
		return false
	}
	if pattern[0] == "*" || pattern[0] == target[0] {
		return matchPathSegments(pattern[1:], target[1:])
	}
	return false
}

func (p *compiledRedactPolicy) applyRule(path string, val slog.Value, resolveFailed bool, rule RedactRule, errHook func(path string, err error)) slog.Value {
	if resolveFailed {
		return slog.StringValue(RedactedPanicMask)
	}
	switch rule.Action {
	case RedactReplace:
		mask := rule.Replacement
		if mask == "" {
			mask = p.mask
		}
		return slog.StringValue(mask)

	case RedactMaskPartial:
		raw := valueToSafeString(val)
		return slog.StringValue(partialMaskString(raw, rule.PrefixKeep, rule.SuffixKeep, p.mask))

	case RedactHash:
		raw := valueToSafeString(val)
		sum := sha256.Sum256([]byte(raw))
		return slog.StringValue("sha256:" + hex.EncodeToString(sum[:8]))

	case RedactCustom:
		if rule.Custom == nil {
			if errHook != nil {
				errHook(path, fmt.Errorf("logger: RedactCustom rule for %q has nil callback", path))
			}
			return slog.StringValue(RedactedErrorMask)
		}
		outVal, err := safeCallFieldRedactor(rule.Custom, path, val)
		if err != nil {
			if errHook != nil {
				errHook(path, err)
			}
			return slog.StringValue(RedactedErrorMask)
		}
		return outVal

	default:
		if errHook != nil {
			errHook(path, fmt.Errorf("logger: unknown RedactAction %d for %q", rule.Action, path))
		}
		return slog.StringValue(RedactedErrorMask)
	}
}

func safeCallFieldRedactor(fn FieldRedactor, path string, val slog.Value) (out slog.Value, err error) {
	defer func() {
		if rec := recover(); rec != nil {
			out = slog.StringValue(RedactedErrorMask)
			err = fmt.Errorf("logger: FieldRedactor panicked on %q: %v", path, rec)
		}
	}()
	return fn(path, val)
}

func partialMaskString(s string, prefixKeep, suffixKeep int, fallbackMask string) string {
	if fallbackMask == "" {
		fallbackMask = DefaultRedactedMask
	}
	runes := []rune(s)
	// Minimum 4 hidden runes required; otherwise mask completely to prevent short-secret leakage.
	if len(runes) < prefixKeep+suffixKeep+4 {
		return fallbackMask
	}
	prefix := string(runes[:prefixKeep])
	suffix := string(runes[len(runes)-suffixKeep:])
	return prefix + "***" + suffix
}

func (p *compiledRedactPolicy) sanitizeLeafValue(groups []string, key, path string, val slog.Value, depth int, errHook func(path string, err error)) slog.Value {
	switch val.Kind() {
	case slog.KindString:
		return slog.StringValue(sanitizeString(val.String(), p.maxStringBytes, p.scrubValues, p.mask))

	case slog.KindFloat64:
		f := val.Float64()
		if math.IsNaN(f) {
			return slog.StringValue("NaN")
		}
		if math.IsInf(f, 1) {
			return slog.StringValue("+Inf")
		}
		if math.IsInf(f, -1) {
			return slog.StringValue("-Inf")
		}
		return val

	case slog.KindInt64, slog.KindUint64, slog.KindBool, slog.KindDuration, slog.KindTime:
		return val

	case slog.KindAny:
		anyVal := val.Any()
		if anyVal == nil {
			return val
		}
		// Handle error values safely.
		if errVal, ok := anyVal.(error); ok {
			if p.structureErrors {
				structured := structureErrorValue(errVal, p.maxValueDepth-depth)
				sa, ok := p.sanitizeAttr(groups, slog.Attr{Key: key, Value: structured}, depth+1, errHook)
				if !ok {
					return slog.StringValue(p.mask)
				}
				return sa.Value
			}
			msg := safeErrorMessage(errVal)
			return slog.StringValue(sanitizeString(msg, p.maxStringBytes, p.scrubValues, p.mask))
		}
		visited := make(map[uintptr]struct{}, 8)
		sanitized := p.sanitizeAnyReflect(appendGroup(groups, key), reflect.ValueOf(anyVal), depth+1, visited, errHook)
		return slog.AnyValue(sanitized)

	default:
		return val
	}
}

func (p *compiledRedactPolicy) sanitizeAnyReflect(groups []string, rv reflect.Value, depth int, visited map[uintptr]struct{}, errHook func(path string, err error)) any {
	if !rv.IsValid() {
		return nil
	}
	if depth > p.maxValueDepth {
		return "<max_depth_exceeded>"
	}

	// Unwrap interfaces and pointers with cycle detection.
	for rv.Kind() == reflect.Interface || rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return nil
		}
		if rv.Kind() == reflect.Pointer {
			ptr := rv.Pointer()
			if ptr != 0 {
				if _, seen := visited[ptr]; seen {
					return "<cycle_detected>"
				}
				visited[ptr] = struct{}{}
				defer delete(visited, ptr)
			}
		}
		rv = rv.Elem()
	}

	// Check if the concrete value implements slog.LogValuer.
	if rv.CanInterface() {
		iface := rv.Interface()
		if lv, ok := iface.(slog.LogValuer); ok {
			resolved, failed := p.resolveValue(slog.AnyValue(lv), strings.Join(groups, "."), errHook)
			if failed {
				return RedactedPanicMask
			}
			if resolved.Kind() == slog.KindGroup {
				outMap := make(map[string]any, len(resolved.Group()))
				for _, ga := range resolved.Group() {
					if sa, keep := p.sanitizeAttr(groups, ga, depth+1, errHook); keep {
						outMap[sa.Key] = attrValueToAny(sa.Value)
					}
				}
				return outMap
			}
			return attrValueToAny(p.sanitizeLeafValue(groups, "", strings.Join(groups, "."), resolved, depth+1, errHook))
		}
		if t, ok := iface.(time.Time); ok {
			return t
		}
		if d, ok := iface.(time.Duration); ok {
			return d
		}
		if errVal, ok := iface.(error); ok {
			return sanitizeString(safeErrorMessage(errVal), p.maxStringBytes, p.scrubValues, p.mask)
		}
	}

	switch rv.Kind() {
	case reflect.String:
		return sanitizeString(rv.String(), p.maxStringBytes, p.scrubValues, p.mask)

	case reflect.Bool:
		return rv.Bool()

	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return rv.Int()

	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return rv.Uint()

	case reflect.Float32, reflect.Float64:
		f := rv.Float()
		if math.IsNaN(f) {
			return "NaN"
		}
		if math.IsInf(f, 1) {
			return "+Inf"
		}
		if math.IsInf(f, -1) {
			return "-Inf"
		}
		return f

	case reflect.Slice, reflect.Array:
		if rv.Kind() == reflect.Slice && rv.IsNil() {
			return nil
		}
		if rv.Kind() == reflect.Slice {
			ptr := rv.Pointer()
			if ptr != 0 {
				if _, seen := visited[ptr]; seen {
					return "<cycle_detected>"
				}
				visited[ptr] = struct{}{}
				defer delete(visited, ptr)
			}
		}
		// Copy []byte as safe string or hex to prevent caller mutation races.
		if rv.Type().Elem().Kind() == reflect.Uint8 {
			n := rv.Len()
			if n > p.maxStringBytes {
				n = p.maxStringBytes
			}
			buf := make([]byte, n)
			for i := 0; i < n; i++ {
				buf[i] = byte(rv.Index(i).Uint())
			}
			return sanitizeString(string(buf), p.maxStringBytes, p.scrubValues, p.mask)
		}
		limit := rv.Len()
		truncated := false
		if limit > p.maxCollectionElements {
			limit = p.maxCollectionElements
			truncated = true
		}
		out := make([]any, 0, limit+1)
		for i := 0; i < limit; i++ {
			out = append(out, p.sanitizeAnyReflect(groups, rv.Index(i), depth+1, visited, errHook))
		}
		if truncated {
			out = append(out, fmt.Sprintf("<truncated:%d_more>", rv.Len()-limit))
		}
		return out

	case reflect.Map:
		if rv.IsNil() {
			return nil
		}
		ptr := rv.Pointer()
		if ptr != 0 {
			if _, seen := visited[ptr]; seen {
				return "<cycle_detected>"
			}
			visited[ptr] = struct{}{}
			defer delete(visited, ptr)
		}
		keys := rv.MapKeys()
		out := make(map[string]any, minInt(len(keys), p.maxCollectionElements))
		count := 0
		for _, mk := range keys {
			if count >= p.maxCollectionElements {
				out["_truncated"] = fmt.Sprintf("%d_more_keys", len(keys)-count)
				break
			}
			keyStr := sanitizeString(fmt.Sprint(mk.Interface()), 256, false, p.mask)
			childPath := joinPath(groups, keyStr)
			mv := rv.MapIndex(mk)
			if rule, matched := p.matchRule(childPath, keyStr); matched {
				if rule.Action == RedactRemove {
					continue
				}
				redVal := p.applyRule(childPath, slog.AnyValue(safeInterface(mv)), false, rule, errHook)
				out[keyStr] = attrValueToAny(redVal)
				count++
				continue
			}
			out[keyStr] = p.sanitizeAnyReflect(appendGroup(groups, keyStr), mv, depth+1, visited, errHook)
			count++
		}
		return out

	case reflect.Struct:
		// Check if struct implements json.Marshaler or encoding.TextMarshaler first,
		// unless it has exported fields that should be inspected for sensitive keys.
		rt := rv.Type()
		numField := rt.NumField()
		out := make(map[string]any, numField)
		exportedCount := 0
		for i := 0; i < numField; i++ {
			sf := rt.Field(i)
			if !sf.IsExported() {
				continue
			}
			exportedCount++
			fieldName := sf.Name
			if tag := sf.Tag.Get("json"); tag != "" {
				parts := strings.Split(tag, ",")
				if parts[0] == "-" {
					continue
				}
				if parts[0] != "" {
					fieldName = parts[0]
				}
			}
			childPath := joinPath(groups, fieldName)
			fv := rv.Field(i)
			if rule, matched := p.matchRule(childPath, fieldName); matched {
				if rule.Action == RedactRemove {
					continue
				}
				redVal := p.applyRule(childPath, slog.AnyValue(safeInterface(fv)), false, rule, errHook)
				out[fieldName] = attrValueToAny(redVal)
				continue
			}
			out[fieldName] = p.sanitizeAnyReflect(appendGroup(groups, fieldName), fv, depth+1, visited, errHook)
		}
		if exportedCount == 0 && rv.CanInterface() {
			return safeObjectString(rv.Interface(), p.maxStringBytes, p.scrubValues, p.mask)
		}
		return out

	case reflect.Func, reflect.Chan, reflect.UnsafePointer:
		return fmt.Sprintf("<unsupported:%s>", rv.Type().String())

	default:
		if rv.CanInterface() {
			return safeObjectString(rv.Interface(), p.maxStringBytes, p.scrubValues, p.mask)
		}
		return fmt.Sprintf("<%s>", rv.Kind().String())
	}
}

func safeInterface(rv reflect.Value) any {
	if !rv.IsValid() || !rv.CanInterface() {
		return nil
	}
	return rv.Interface()
}

func safeObjectString(v any, maxBytes int, scrub bool, mask string) (out string) {
	defer func() {
		if rec := recover(); rec != nil {
			out = RedactedPanicMask
		}
	}()
	switch x := v.(type) {
	case json.Marshaler:
		if b, err := x.MarshalJSON(); err == nil {
			return sanitizeString(string(b), maxBytes, scrub, mask)
		}
	case encoding.TextMarshaler:
		if b, err := x.MarshalText(); err == nil {
			return sanitizeString(string(b), maxBytes, scrub, mask)
		}
	case fmt.Stringer:
		return sanitizeString(x.String(), maxBytes, scrub, mask)
	}
	return sanitizeString(fmt.Sprintf("%v", v), maxBytes, scrub, mask)
}

func attrValueToAny(v slog.Value) any {
	switch v.Kind() {
	case slog.KindString:
		return v.String()
	case slog.KindInt64:
		return v.Int64()
	case slog.KindUint64:
		return v.Uint64()
	case slog.KindFloat64:
		return v.Float64()
	case slog.KindBool:
		return v.Bool()
	case slog.KindDuration:
		return v.Duration()
	case slog.KindTime:
		return v.Time()
	case slog.KindGroup:
		m := make(map[string]any, len(v.Group()))
		for _, a := range v.Group() {
			m[a.Key] = attrValueToAny(a.Value)
		}
		return m
	default:
		return v.Any()
	}
}

func valueToSafeString(v slog.Value) (s string) {
	defer func() {
		if rec := recover(); rec != nil {
			s = ""
		}
	}()
	switch v.Kind() {
	case slog.KindString:
		return v.String()
	default:
		return fmt.Sprint(v.Any())
	}
}

// sanitizeString enforces valid UTF-8, strips/escapes dangerous terminal/log
// control characters (\x00, \x1b ANSI escape sequences, bare \r/\n in text),
// applies optional secret value pattern scrubbing, and enforces maxBytes.
func sanitizeString(s string, maxBytes int, scrub bool, mask string) string {
	if s == "" {
		return ""
	}
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "\uFFFD")
	}
	if scrub {
		if mask == "" {
			mask = DefaultRedactedMask
		}
		if strings.Contains(s, "-----BEGIN ") {
			s = rePEMBlock.ReplaceAllString(s, mask)
		}
		if strings.Contains(s, "://") && strings.Contains(s, "@") {
			s = reURLUserInfo.ReplaceAllString(s, "${1}"+mask+"${3}")
		}
		if len(s) >= 20 && strings.Contains(s, "eyJ") {
			s = reJWT.ReplaceAllString(s, mask)
		}
		if containsFoldBearer(s) {
			s = reBearerToken.ReplaceAllString(s, "${1}"+mask)
		}
		if len(s) >= 5 && strings.ContainsAny(s, ":=") {
			s = reKVSecret.ReplaceAllString(s, "${1}${2}"+mask)
		}
	}
	// Escape raw control characters (\x00-\x1f, \x7f) so untrusted input cannot
	// forge new log lines (\n, \r) or inject terminal escape sequences (\x1b).
	if hasControlChar(s) {
		var b strings.Builder
		b.Grow(len(s) + 8)
		for i := 0; i < len(s); i++ {
			c := s[i]
			switch c {
			case '\n':
				b.WriteString(`\n`)
			case '\r':
				b.WriteString(`\r`)
			case '\t':
				b.WriteString(`\t`)
			default:
				if c < 0x20 || c == 0x7f {
					fmt.Fprintf(&b, `\x%02x`, c)
				} else {
					b.WriteByte(c)
				}
			}
		}
		s = b.String()
	}
	if maxBytes > 0 && len(s) > maxBytes {
		// Truncate on a valid UTF-8 rune boundary.
		cut := maxBytes
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		s = s[:cut] + "...[truncated]"
	}
	return s
}

func hasControlChar(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 0x20 || c == 0x7f {
			return true
		}
	}
	return false
}

func joinPath(groups []string, key string) string {
	if len(groups) == 0 {
		return key
	}
	if key == "" {
		return strings.Join(groups, ".")
	}
	return strings.Join(groups, ".") + "." + key
}

func appendGroup(groups []string, name string) []string {
	if name == "" {
		return groups
	}
	next := make([]string, len(groups)+1)
	copy(next, groups)
	next[len(groups)] = name
	return next
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
