package feature

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"net"
	"sort"
	"strconv"
	"strings"
	"time"
)

var (
	// ErrInvalidFlagKey is returned when a flag key is empty or invalid.
	ErrInvalidFlagKey = errors.New("feature: invalid flag key")
	// ErrInvalidRolloutBasisPoints is returned when rollout basis points are outside 0..10000.
	ErrInvalidRolloutBasisPoints = errors.New("feature: rollout basis points must be between 0 and 10000")
	// ErrCorruptWAL is returned when an interior WAL frame fails CRC32 verification.
	ErrCorruptWAL = errors.New("feature: corrupt interior WAL frame")
	// ErrEngineClosed is returned when operations are called on a closed Engine.
	ErrEngineClosed = errors.New("feature: engine is closed")
)

// Reason describes why a feature flag evaluated to a particular state.
type Reason string

const (
	ReasonKillSwitch         Reason = "KILL_SWITCH"
	ReasonDisabled           Reason = "DISABLED"
	ReasonPrerequisiteFailed Reason = "PREREQUISITE_FAILED"
	ReasonScheduleInactive   Reason = "SCHEDULE_INACTIVE"
	ReasonRuleMatch          Reason = "RULE_MATCH"
	ReasonRolloutIncluded    Reason = "ROLLOUT_INCLUDED"
	ReasonRolloutExcluded    Reason = "ROLLOUT_EXCLUDED"
	ReasonDefault            Reason = "DEFAULT"
	ReasonNotFound           Reason = "NOT_FOUND"
)

// Operator defines an attribute targeting matcher.
type Operator string

const (
	OpEquals    Operator = "eq"
	OpNotEquals Operator = "neq"
	OpIn        Operator = "in"
	OpNotIn     Operator = "not_in"
	OpContains  Operator = "contains"
	OpPrefix    Operator = "prefix"
	OpSuffix    Operator = "suffix"
	OpSemVerGTE Operator = "semver_gte"
	OpCIDR      Operator = "cidr"
)

// Condition matches a single attribute in EvalContext.
type Condition struct {
	Attribute string   `json:"attribute"`
	Operator  Operator `json:"operator"`
	Values    []string `json:"values"`
}

// TargetingRule evaluates a list of ANDed Conditions and serves an override or custom rollout.
type TargetingRule struct {
	ID                 string      `json:"id"`
	Conditions         []Condition `json:"conditions"`
	ServeEnabled       bool        `json:"serve_enabled"`
	ServeVariant       string      `json:"serve_variant,omitempty"`
	RolloutBasisPoints *int        `json:"rollout_basis_points,omitempty"`
}

// Variant represents a multivariate experiment arm.
type Variant struct {
	Name    string         `json:"name"`
	Weight  int            `json:"weight"` // Basis points 0..10000
	Payload map[string]any `json:"payload,omitempty"`
}

// Flag defines a feature flag, rollout policy, targeting rules, and multivariate arms.
type Flag struct {
	Key                string          `json:"key"`
	Description        string          `json:"description,omitempty"`
	Enabled            bool            `json:"enabled"`
	KillSwitch         bool            `json:"kill_switch,omitempty"`
	Salt               string          `json:"salt,omitempty"`
	RolloutBasisPoints int             `json:"rollout_basis_points"` // 0..10000 (10000 = 100%)
	Prerequisites      []string        `json:"prerequisites,omitempty"`
	ActiveFrom         *time.Time      `json:"active_from,omitempty"`
	ActiveUntil        *time.Time      `json:"active_until,omitempty"`
	Rules              []TargetingRule `json:"rules,omitempty"`
	Variants           []Variant       `json:"variants,omitempty"`
	DefaultVariant     string          `json:"default_variant,omitempty"`
	UpdatedAt          time.Time       `json:"updated_at"`
}

// EvalContext supplies the subject identifier and attributes for flag evaluation.
type EvalContext struct {
	SubjectKey string            `json:"subject_key"`
	Attributes map[string]string `json:"attributes,omitempty"`
	Now        time.Time         `json:"now,omitempty"`
}

// EvaluationResult records the outcome of evaluating a Flag against an EvalContext.
type EvaluationResult struct {
	FlagKey     string         `json:"flag_key"`
	Enabled     bool           `json:"enabled"`
	Variant     string         `json:"variant,omitempty"`
	Payload     map[string]any `json:"payload,omitempty"`
	Bucket      int            `json:"bucket"`
	Reason      Reason         `json:"reason"`
	RuleID      string         `json:"rule_id,omitempty"`
	EvaluatedAt time.Time      `json:"evaluated_at"`
}

// Validate checks that a Flag definition is well-formed.
func (f Flag) Validate() error {
	key := strings.TrimSpace(f.Key)
	if key == "" || len(key) > 128 {
		return ErrInvalidFlagKey
	}
	if f.RolloutBasisPoints < 0 || f.RolloutBasisPoints > 10000 {
		return ErrInvalidRolloutBasisPoints
	}
	for _, r := range f.Rules {
		if r.RolloutBasisPoints != nil && (*r.RolloutBasisPoints < 0 || *r.RolloutBasisPoints > 10000) {
			return ErrInvalidRolloutBasisPoints
		}
	}
	return nil
}

// ComputeBucket deterministically hashes (flagKey, salt, subjectKey) using SHA-256
// into a uniform basis-point bucket in the range [0, 9999].
func ComputeBucket(flagKey, salt, subjectKey string) int {
	if salt == "" {
		salt = "default"
	}
	sum := sha256.Sum256([]byte(flagKey + ":" + salt + ":" + subjectKey))
	val := binary.BigEndian.Uint64(sum[:8])
	return int(val % 10000)
}

func selectVariant(flag Flag, subjectKey string) (string, map[string]any) {
	if len(flag.Variants) == 0 {
		return flag.DefaultVariant, nil
	}
	vBucket := ComputeBucket(flag.Key, flag.Salt+":variant", subjectKey)
	cursor := 0
	for _, v := range flag.Variants {
		if v.Weight <= 0 {
			continue
		}
		cursor += v.Weight
		if vBucket < cursor {
			return v.Name, v.Payload
		}
	}
	last := flag.Variants[len(flag.Variants)-1]
	return last.Name, last.Payload
}

func matchesRule(rule TargetingRule, ctx EvalContext) bool {
	if len(rule.Conditions) == 0 {
		return false
	}
	for _, cond := range rule.Conditions {
		actual := ""
		if cond.Attribute == "subject_key" {
			actual = ctx.SubjectKey
		} else if ctx.Attributes != nil {
			actual = ctx.Attributes[cond.Attribute]
		}
		if !matchesCondition(cond, actual) {
			return false
		}
	}
	return true
}

func matchesCondition(c Condition, actual string) bool {
	switch c.Operator {
	case OpEquals:
		return len(c.Values) > 0 && actual == c.Values[0]
	case OpNotEquals:
		return len(c.Values) > 0 && actual != c.Values[0]
	case OpIn:
		for _, v := range c.Values {
			if actual == v {
				return true
			}
		}
		return false
	case OpNotIn:
		for _, v := range c.Values {
			if actual == v {
				return false
			}
		}
		return true
	case OpContains:
		return len(c.Values) > 0 && strings.Contains(actual, c.Values[0])
	case OpPrefix:
		return len(c.Values) > 0 && strings.HasPrefix(actual, c.Values[0])
	case OpSuffix:
		return len(c.Values) > 0 && strings.HasSuffix(actual, c.Values[0])
	case OpSemVerGTE:
		if len(c.Values) == 0 {
			return false
		}
		return compareSemVer(actual, c.Values[0]) >= 0
	case OpCIDR:
		ip := net.ParseIP(strings.TrimSpace(actual))
		if ip == nil {
			return false
		}
		for _, cidrStr := range c.Values {
			if _, netw, err := net.ParseCIDR(strings.TrimSpace(cidrStr)); err == nil && netw.Contains(ip) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func compareSemVer(a, b string) int {
	parse := func(v string) [3]int {
		v = strings.TrimPrefix(strings.TrimSpace(v), "v")
		if idx := strings.IndexAny(v, "-+"); idx >= 0 {
			v = v[:idx]
		}
		parts := strings.Split(v, ".")
		var out [3]int
		for i := 0; i < 3 && i < len(parts); i++ {
			out[i], _ = strconv.Atoi(parts[i])
		}
		return out
	}
	va := parse(a)
	vb := parse(b)
	for i := 0; i < 3; i++ {
		if va[i] != vb[i] {
			if va[i] > vb[i] {
				return 1
			}
			return -1
		}
	}
	return 0
}

// ClientBootstrap represents a pre-evaluated feature flag bundle exported for @rawgo/frontend/feature.
type ClientBootstrap struct {
	SubjectKey    string                      `json:"subject_key"`
	Evaluations   map[string]EvaluationResult `json:"evaluations"`
	FlagKeys      []string                    `json:"flag_keys"`
	SchemaVersion int                         `json:"schema_version"`
}

// ExportClientBootstrap evaluates all registered flags for an EvalContext and returns a browser-ready bootstrap snapshot.
func (e *Engine) ExportClientBootstrap(ctx EvalContext) ClientBootstrap {
	keys := e.ListKeys()
	evals := make(map[string]EvaluationResult, len(keys))
	for _, k := range keys {
		evals[k] = e.Evaluate(k, ctx)
	}
	sort.Strings(keys)
	return ClientBootstrap{
		SubjectKey:    ctx.SubjectKey,
		Evaluations:   evals,
		FlagKeys:      keys,
		SchemaVersion: 1,
	}
}
