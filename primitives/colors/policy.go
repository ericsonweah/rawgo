package colors

import (
	"io"
	"os"
	"path/filepath"
	"strings"
)

// OutputPolicy controls whether terminal styling and color escape sequences are emitted.
type OutputPolicy uint8

const (
	// PolicyAuto resolves color and attribute emission from environment variables
	// (NO_COLOR, FORCE_COLOR, CLICOLOR_FORCE, CLICOLOR, TERM, COLORTERM) and
	// destination terminal capability.
	PolicyAuto OutputPolicy = iota
	// PolicyAlways explicitly enables color output regardless of NO_COLOR or
	// non-terminal destinations.
	PolicyAlways
	// PolicyNever explicitly disables color output while allowing AttributePolicy
	// to govern non-color SGR attributes (defaulting to false unless AttrPolicyAlways).
	PolicyNever
	// PolicyPlain enforces strict plain-text output: zero terminal escape sequences
	// (neither colors nor attributes) are emitted under any circumstance.
	PolicyPlain
)

// String returns the canonical name of the OutputPolicy.
func (p OutputPolicy) String() string {
	switch p {
	case PolicyAuto:
		return "auto"
	case PolicyAlways:
		return "always"
	case PolicyNever:
		return "never"
	case PolicyPlain:
		return "plain"
	default:
		return "unknown"
	}
}

// AttributePolicy controls whether non-color SGR attributes (bold, dim, italic,
// underline, inverse, strikethrough) may be emitted.
type AttributePolicy uint8

const (
	// AttrPolicyAuto enables non-color attributes when the destination is a capable
	// non-dumb terminal (including when NO_COLOR disables color on a capable terminal)
	// or when styling is explicitly forced.
	AttrPolicyAuto AttributePolicy = iota
	// AttrPolicyAlways enables non-color SGR attributes unless OutputPolicy is PolicyPlain.
	AttrPolicyAlways
	// AttrPolicyNever disables all non-color SGR attributes.
	AttrPolicyNever
)

// String returns the canonical name of the AttributePolicy.
func (a AttributePolicy) String() string {
	switch a {
	case AttrPolicyAuto:
		return "auto"
	case AttrPolicyAlways:
		return "always"
	case AttrPolicyNever:
		return "never"
	default:
		return "unknown"
	}
}

// EnvLookup resolves an environment variable key, returning (value, true) if present
// in the environment (even when value == ""), and ("", false) when unset.
type EnvLookup func(key string) (string, bool)

// MapEnv returns a deterministic, concurrency-safe EnvLookup backed by an immutable copy of m.
func MapEnv(m map[string]string) EnvLookup {
	if len(m) == 0 {
		return EmptyEnv()
	}
	cp := make(map[string]string, len(m))
	for k, v := range m {
		cp[k] = v
	}
	return func(key string) (string, bool) {
		v, ok := cp[key]
		return v, ok
	}
}

// EmptyEnv returns an EnvLookup that reports all environment variables as unset.
func EmptyEnv() EnvLookup {
	return func(string) (string, bool) {
		return "", false
	}
}

// OSEnv returns an EnvLookup backed by os.LookupEnv.
// Callers pass OSEnv() to ResolveProfile or NewStdioRenderer to snapshot environment
// variables once at configuration time rather than querying os.LookupEnv on hot paths.
func OSEnv() EnvLookup {
	return os.LookupEnv
}

// Capability describes a destination's terminal and color capabilities.
type Capability struct {
	// IsTerminal reports whether the destination is a terminal capable of interpreting
	// ECMA-48 SGR sequences.
	IsTerminal bool
	// Depth is the maximum color depth supported by the destination when known.
	Depth ColorDepth
	// SupportsAttributes reports whether non-color SGR attributes (bold, underline, etc.)
	// are supported when IsTerminal is true.
	SupportsAttributes bool
	// Heuristic reports whether this Capability was derived from a stdlib file-mode +
	// environment heuristic rather than an explicit caller capability or native ioctl.
	Heuristic bool
	// Source records a human-readable explanation of how this Capability was obtained.
	Source string
}

// Detector inspects an io.Writer and environment snapshot to determine terminal Capability.
type Detector func(w io.Writer, env EnvLookup) Capability

// ConservativeDetector never infers terminal capabilities from an io.Writer alone.
// It always returns IsTerminal=false, requiring callers to supply explicit Capability
// or PolicyAlways when terminal output is desired.
func ConservativeDetector(_ io.Writer, _ EnvLookup) Capability {
	return Capability{
		IsTerminal:         false,
		Depth:              DepthNone,
		SupportsAttributes: false,
		Heuristic:          false,
		Source:             "conservative-non-terminal",
	}
}

// HeuristicStdioDetector inspects whether w is an *os.File referring to a character
// device (excluding known pseudo-devices such as /dev/null, /dev/zero, /dev/random,
// /dev/urandom, /dev/full, and NUL) AND requires corroborating terminal environment
// evidence (TERM, COLORTERM, or WT_SESSION).
//
// Because pure-stdlib Go with CGO_ENABLED=0 does not invoke platform-specific tty
// ioctls, this detector labels its result with Heuristic=true and falls back
// conservatively to IsTerminal=false whenever evidence is insufficient:
//   - Any non-*os.File io.Writer (buffers, pipes, sockets, regular files, custom writers)
//     returns IsTerminal=false.
//   - A character device without terminal environment evidence (or with TERM="dumb")
//     returns IsTerminal=false.
//   - CI=true alone never establishes terminal support.
func HeuristicStdioDetector(w io.Writer, env EnvLookup) Capability {
	f, ok := w.(*os.File)
	if !ok || f == nil {
		return Capability{
			IsTerminal: false,
			Depth:      DepthNone,
			Heuristic:  false,
			Source:     "non-os-file-writer",
		}
	}
	name := filepath.Clean(f.Name())
	base := strings.ToLower(filepath.Base(name))
	switch base {
	case "null", "zero", "full", "random", "urandom", "nul", "conin$":
		return Capability{
			IsTerminal: false,
			Depth:      DepthNone,
			Heuristic:  false,
			Source:     "excluded-device:" + base,
		}
	}
	info, err := f.Stat()
	if err != nil {
		return Capability{
			IsTerminal: false,
			Depth:      DepthNone,
			Heuristic:  false,
			Source:     "stat-error",
		}
	}
	mode := info.Mode()
	if mode&os.ModeCharDevice == 0 || mode&os.ModeNamedPipe != 0 {
		return Capability{
			IsTerminal: false,
			Depth:      DepthNone,
			Heuristic:  false,
			Source:     "not-char-device",
		}
	}
	if env == nil {
		return Capability{
			IsTerminal: false,
			Depth:      DepthNone,
			Heuristic:  true,
			Source:     "char-device-without-env",
		}
	}
	depth, hasTermEvidence, isDumb := inferEnvColorDepth(env)
	if isDumb || !hasTermEvidence {
		return Capability{
			IsTerminal: false,
			Depth:      DepthNone,
			Heuristic:  true,
			Source:     "char-device-insufficient-term-env",
		}
	}
	return Capability{
		IsTerminal:         true,
		Depth:              depth,
		SupportsAttributes: true,
		Heuristic:          true,
		Source:             "heuristic-char-device+term-env",
	}
}

func inferEnvColorDepth(env EnvLookup) (depth ColorDepth, hasEvidence bool, isDumb bool) {
	if env == nil {
		return DepthNone, false, false
	}
	termVal, hasTerm := env("TERM")
	termLower := strings.ToLower(strings.TrimSpace(termVal))
	if hasTerm && termLower == "dumb" {
		return DepthNone, false, true
	}
	if ct, ok := env("COLORTERM"); ok {
		ctLower := strings.ToLower(strings.TrimSpace(ct))
		if strings.Contains(ctLower, "truecolor") || strings.Contains(ctLower, "24bit") {
			return DepthTrueColor, true, false
		}
	}
	if wt, ok := env("WT_SESSION"); ok && strings.TrimSpace(wt) != "" {
		return DepthTrueColor, true, false
	}
	if !hasTerm || termLower == "" {
		return DepthNone, false, false
	}
	if strings.Contains(termLower, "truecolor") || strings.Contains(termLower, "24bit") ||
		strings.Contains(termLower, "kitty") || strings.Contains(termLower, "alacritty") ||
		strings.Contains(termLower, "wezterm") || strings.Contains(termLower, "ghostty") ||
		strings.Contains(termLower, "foot") {
		return DepthTrueColor, true, false
	}
	if strings.Contains(termLower, "256color") {
		return DepthANSI256, true, false
	}
	for _, prefix := range []string{
		"xterm", "screen", "tmux", "vt100", "vt220", "rxvt", "ansi", "linux", "cygwin", "color",
	} {
		if strings.HasPrefix(termLower, prefix) {
			return DepthBasic16, true, false
		}
	}
	return DepthNone, false, false
}

// ProfileConfig specifies inputs for resolving an immutable output Profile for a destination.
type ProfileConfig struct {
	// Policy governs whether color and styling are enabled (default PolicyAuto).
	Policy OutputPolicy
	// Attributes governs whether non-color SGR attributes are permitted (default AttrPolicyAuto).
	Attributes AttributePolicy
	// ColorDepth, when > DepthNone, sets an explicit target or cap on the color depth.
	ColorDepth ColorDepth
	// Capability, when non-nil, supplies explicit caller-verified destination capability,
	// bypassing Detector.
	Capability *Capability
	// Writer is the destination io.Writer passed to Detector when Capability is nil.
	Writer io.Writer
	// Detector inspects Writer when Capability is nil. If nil, HeuristicStdioDetector
	// is used when Writer is an *os.File and ConservativeDetector otherwise.
	Detector Detector
	// Env provides environment variable lookup evaluated once during ResolveProfile.
	// If nil, no environment variables are read (equivalent to EmptyEnv()).
	Env EnvLookup
	// DisableResetPerLine, when true, disables automatic SGR reset/re-open across
	// embedded newlines (\n and \r\n). By default (false), multiline styled output
	// resets before each newline and re-applies styling on the next non-empty line
	// to prevent background color bleed across terminal lines.
	DisableResetPerLine bool
}

// Profile is an immutable, pre-resolved output capability and policy configuration.
// Once constructed via ResolveProfile, rendering methods use Profile without
// reading environment variables or performing system calls.
type Profile struct {
	policy          OutputPolicy
	attrPolicy      AttributePolicy
	depth           ColorDepth
	allowAttributes bool
	resetPerLine    bool
	heuristic       bool
	reason          string
}

// DefaultProfile returns a TrueColor profile with all attributes and per-line reset
// enabled, suitable for explicit in-memory string rendering when styling is desired.
func DefaultProfile() Profile {
	return Profile{
		policy:          PolicyAlways,
		attrPolicy:      AttrPolicyAlways,
		depth:           DepthTrueColor,
		allowAttributes: true,
		resetPerLine:    true,
		reason:          "explicit-default-truecolor",
	}
}

// PlainProfile returns a strict plain-text Profile that emits zero terminal escape
// sequences (DepthNone, AllowAttributes=false).
func PlainProfile() Profile {
	return Profile{
		policy:          PolicyPlain,
		attrPolicy:      AttrPolicyNever,
		depth:           DepthNone,
		allowAttributes: false,
		resetPerLine:    true,
		reason:          "policy-plain",
	}
}

// NewProfile constructs an explicit Profile with the given ColorDepth and attribute permission.
func NewProfile(depth ColorDepth, allowAttributes bool) Profile {
	pol := PolicyAlways
	if depth == DepthNone && !allowAttributes {
		pol = PolicyNever
	}
	return Profile{
		policy:          pol,
		attrPolicy:      AttrPolicyAuto,
		depth:           depth,
		allowAttributes: allowAttributes,
		resetPerLine:    true,
		reason:          "explicit-profile",
	}
}

// ResolveProfile evaluates ProfileConfig according to the documented deterministic
// precedence table and returns an immutable Profile.
func ResolveProfile(cfg ProfileConfig) Profile {
	resetPerLine := !cfg.DisableResetPerLine
	env := cfg.Env
	if env == nil {
		env = EmptyEnv()
	}

	// Step 1: Strict plain-text mode overrides everything.
	if cfg.Policy == PolicyPlain {
		return Profile{
			policy:          PolicyPlain,
			attrPolicy:      cfg.Attributes,
			depth:           DepthNone,
			allowAttributes: false,
			resetPerLine:    resetPerLine,
			reason:          "1:policy-plain",
		}
	}

	// Step 2: Explicit PolicyNever disables color; attributes follow AttributePolicy.
	if cfg.Policy == PolicyNever {
		allowAttrs := cfg.Attributes == AttrPolicyAlways
		return Profile{
			policy:          PolicyNever,
			attrPolicy:      cfg.Attributes,
			depth:           DepthNone,
			allowAttributes: allowAttrs,
			resetPerLine:    resetPerLine,
			reason:          "2:policy-never",
		}
	}

	// Step 3: Explicit PolicyAlways enables color (overriding NO_COLOR and non-TTY).
	if cfg.Policy == PolicyAlways {
		depth := cfg.ColorDepth
		if depth == DepthNone {
			if cfg.Capability != nil && cfg.Capability.Depth > DepthNone {
				depth = cfg.Capability.Depth
			} else if envDepth, ok, _ := inferEnvColorDepth(env); ok && envDepth > DepthNone {
				depth = envDepth
			} else {
				depth = DepthTrueColor
			}
		}
		allowAttrs := cfg.Attributes != AttrPolicyNever
		return Profile{
			policy:          PolicyAlways,
			attrPolicy:      cfg.Attributes,
			depth:           depth,
			allowAttributes: allowAttrs,
			resetPerLine:    resetPerLine,
			reason:          "3:policy-always",
		}
	}

	// Step 4: PolicyAuto resolution.
	var capInfo Capability
	if cfg.Capability != nil {
		capInfo = *cfg.Capability
		if capInfo.Source == "" {
			capInfo.Source = "explicit-capability"
		}
	} else {
		det := cfg.Detector
		if det == nil {
			det = HeuristicStdioDetector
		}
		capInfo = det(cfg.Writer, env)
	}

	envDepth, hasEnvDepth, isDumb := inferEnvColorDepth(env)

	// Helper to resolve attributes under PolicyAuto:
	resolveAutoAttrs := func(forced bool) bool {
		switch cfg.Attributes {
		case AttrPolicyNever:
			return false
		case AttrPolicyAlways:
			return true
		default:
			if isDumb && !forced {
				return false
			}
			return capInfo.IsTerminal || forced
		}
	}

	// Step 4a: NO_COLOR convention (https://no-color.org/).
	// Present and non-empty disables automatic color, but does NOT inherently disable
	// non-color attributes (bold, underline, etc.) on a capable terminal.
	if noColorVal, ok := env("NO_COLOR"); ok && noColorVal != "" {
		return Profile{
			policy:          PolicyAuto,
			attrPolicy:      cfg.Attributes,
			depth:           DepthNone,
			allowAttributes: resolveAutoAttrs(false),
			resetPerLine:    resetPerLine,
			heuristic:       capInfo.Heuristic,
			reason:          "4a:env-no-color",
		}
	}

	// Step 4b: FORCE_COLOR convention.
	if forceVal, ok := env("FORCE_COLOR"); ok {
		trimmed := strings.ToLower(strings.TrimSpace(forceVal))
		if trimmed != "" {
			switch trimmed {
			case "0", "false":
				return Profile{
					policy:          PolicyAuto,
					attrPolicy:      cfg.Attributes,
					depth:           DepthNone,
					allowAttributes: resolveAutoAttrs(false),
					resetPerLine:    resetPerLine,
					heuristic:       capInfo.Heuristic,
					reason:          "4b:env-force-color-0",
				}
			case "1", "true":
				return Profile{
					policy:          PolicyAuto,
					attrPolicy:      cfg.Attributes,
					depth:           applyDepthCap(DepthBasic16, cfg.ColorDepth),
					allowAttributes: resolveAutoAttrs(true),
					resetPerLine:    resetPerLine,
					heuristic:       capInfo.Heuristic,
					reason:          "4b:env-force-color-1",
				}
			case "2":
				return Profile{
					policy:          PolicyAuto,
					attrPolicy:      cfg.Attributes,
					depth:           applyDepthCap(DepthANSI256, cfg.ColorDepth),
					allowAttributes: resolveAutoAttrs(true),
					resetPerLine:    resetPerLine,
					heuristic:       capInfo.Heuristic,
					reason:          "4b:env-force-color-2",
				}
			case "3":
				return Profile{
					policy:          PolicyAuto,
					attrPolicy:      cfg.Attributes,
					depth:           applyDepthCap(DepthTrueColor, cfg.ColorDepth),
					allowAttributes: resolveAutoAttrs(true),
					resetPerLine:    resetPerLine,
					heuristic:       capInfo.Heuristic,
					reason:          "4b:env-force-color-3",
				}
			default:
				return Profile{
					policy:          PolicyAuto,
					attrPolicy:      cfg.Attributes,
					depth:           applyDepthCap(DepthTrueColor, cfg.ColorDepth),
					allowAttributes: resolveAutoAttrs(true),
					resetPerLine:    resetPerLine,
					heuristic:       capInfo.Heuristic,
					reason:          "4b:env-force-color",
				}
			}
		}
	}

	// Step 4c: CLICOLOR_FORCE convention.
	if cliForce, ok := env("CLICOLOR_FORCE"); ok {
		trimmed := strings.TrimSpace(cliForce)
		if trimmed != "" && trimmed != "0" {
			depth := DepthBasic16
			if capInfo.Depth > depth {
				depth = capInfo.Depth
			}
			if hasEnvDepth && envDepth > depth {
				depth = envDepth
			}
			return Profile{
				policy:          PolicyAuto,
				attrPolicy:      cfg.Attributes,
				depth:           applyDepthCap(depth, cfg.ColorDepth),
				allowAttributes: resolveAutoAttrs(true),
				resetPerLine:    resetPerLine,
				heuristic:       capInfo.Heuristic,
				reason:          "4c:env-clicolor-force",
			}
		}
	}

	// Step 4d: CLICOLOR=0 disables automatic color.
	if cliColor, ok := env("CLICOLOR"); ok && strings.TrimSpace(cliColor) == "0" {
		return Profile{
			policy:          PolicyAuto,
			attrPolicy:      cfg.Attributes,
			depth:           DepthNone,
			allowAttributes: resolveAutoAttrs(false),
			resetPerLine:    resetPerLine,
			heuristic:       capInfo.Heuristic,
			reason:          "4d:env-clicolor-0",
		}
	}

	// Step 4e: TERM=dumb disables unforced terminal color and attributes.
	if isDumb {
		return Profile{
			policy:          PolicyAuto,
			attrPolicy:      cfg.Attributes,
			depth:           DepthNone,
			allowAttributes: cfg.Attributes == AttrPolicyAlways,
			resetPerLine:    resetPerLine,
			heuristic:       capInfo.Heuristic,
			reason:          "4e:env-term-dumb",
		}
	}

	// Step 4f: Destination terminal check and conservative fallback.
	if !capInfo.IsTerminal {
		return Profile{
			policy:          PolicyAuto,
			attrPolicy:      cfg.Attributes,
			depth:           DepthNone,
			allowAttributes: cfg.Attributes == AttrPolicyAlways,
			resetPerLine:    resetPerLine,
			heuristic:       capInfo.Heuristic,
			reason:          "4f:non-terminal-fallback(" + capInfo.Source + ")",
		}
	}

	depth := capInfo.Depth
	if depth == DepthNone {
		if hasEnvDepth && envDepth > DepthNone {
			depth = envDepth
		} else {
			depth = DepthBasic16
		}
	}
	depth = applyDepthCap(depth, cfg.ColorDepth)
	allowAttrs := resolveAutoAttrs(false)
	if cfg.Attributes == AttrPolicyAuto && cfg.Capability != nil && !cfg.Capability.SupportsAttributes && capInfo.Depth == DepthNone {
		allowAttrs = false
	}
	return Profile{
		policy:          PolicyAuto,
		attrPolicy:      cfg.Attributes,
		depth:           depth,
		allowAttributes: allowAttrs,
		resetPerLine:    resetPerLine,
		heuristic:       capInfo.Heuristic,
		reason:          "4f:terminal(" + capInfo.Source + ")",
	}
}

func applyDepthCap(detected, explicit ColorDepth) ColorDepth {
	if explicit > DepthNone {
		return explicit
	}
	return detected
}

// Policy returns the OutputPolicy under which p was resolved.
func (p Profile) Policy() OutputPolicy {
	return p.policy
}

// ColorDepth returns the effective ColorDepth permitted by p.
func (p Profile) ColorDepth() ColorDepth {
	return p.depth
}

// ColorEnabled reports whether p permits emitting color SGR codes.
func (p Profile) ColorEnabled() bool {
	return p.depth > DepthNone && p.policy != PolicyPlain
}

// AllowAttributes reports whether p permits emitting non-color SGR attributes.
func (p Profile) AllowAttributes() bool {
	return p.allowAttributes && p.policy != PolicyPlain
}

// StylingEnabled reports whether either colors or non-color attributes may be emitted.
func (p Profile) StylingEnabled() bool {
	return p.ColorEnabled() || p.AllowAttributes()
}

// ResetPerLine reports whether multiline styled strings reset SGR before each newline
// and re-open SGR on the next non-empty line.
func (p Profile) ResetPerLine() bool {
	return p.resetPerLine
}

// IsHeuristic reports whether terminal detection relied on a heuristic.
func (p Profile) IsHeuristic() bool {
	return p.heuristic
}

// Reason returns the deterministic precedence-table rule that produced p.
func (p Profile) Reason() string {
	return p.reason
}
