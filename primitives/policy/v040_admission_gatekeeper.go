package policy

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	// ErrGatekeeperScopeMissing indicates a missing tenant or environment scope identifier.
	ErrGatekeeperScopeMissing = errors.New("policy: missing admission gatekeeper scope_id")
	// ErrGatekeeperNotConfigured indicates no policy bundle has been installed for the requested scope.
	ErrGatekeeperNotConfigured = errors.New("policy: admission gatekeeper bundle not installed for scope")
)

// AdmissionWorkloadSpec describes a candidate deployment, network route, or server operation
// submitted to the Datalog / Rego-style Admission Gatekeeper before execution.
type AdmissionWorkloadSpec struct {
	Subject            string            `json:"subject"`
	Action             string            `json:"action"`
	Resource           string            `json:"resource"`
	TenantID           string            `json:"tenant_id,omitempty"`
	ActorRole          string            `json:"actor_role"`
	EnvironmentKind    string            `json:"environment_kind"`
	HasPQCSignature    bool              `json:"has_pqc_signature"`
	EnclavePCRVerified bool              `json:"enclave_pcr_verified"`
	EgressRestricted   bool              `json:"egress_restricted"`
	SandboxEnforced    bool              `json:"sandbox_enforced"`
	PublicCIDRExposed  bool              `json:"public_cidr_exposed"`
	ReplicaCount       int               `json:"replica_count"`
	Labels             map[string]string `json:"labels,omitempty"`
}

// AdmissionGatekeeperBundleSummary reports metadata and evaluation counters for an active policy bundle.
type AdmissionGatekeeperBundleSummary struct {
	ScopeID            string    `json:"scope_id"`
	BundleID           string    `json:"bundle_id"`
	Version            string    `json:"version"`
	Source             string    `json:"source"`
	RuleCount          int       `json:"rule_count"`
	FactCount          int       `json:"fact_count"`
	SourceDigestSHA256 string    `json:"source_digest_sha256"`
	Signature          string    `json:"signature"`
	SignedAt           time.Time `json:"signed_at"`
	EvaluatedCount     int64     `json:"evaluated_count"`
	AllowedCount       int64     `json:"allowed_count"`
	DeniedCount        int64     `json:"denied_count"`
}

// AdmissionVerdict captures the full proof-tree derivation and cryptographic receipt for an admission check.
type AdmissionVerdict struct {
	ScopeID            string      `json:"scope_id"`
	BundleID           string      `json:"bundle_id"`
	BundleVersion      string      `json:"bundle_version"`
	BundleDigestSHA256 string      `json:"bundle_digest_sha256"`
	Subject            string      `json:"subject"`
	Action             string      `json:"action"`
	Resource           string      `json:"resource"`
	Allowed            bool        `json:"allowed"`
	Denied             bool        `json:"denied"`
	Verdict            string      `json:"verdict"` // "admitted" or "rejected"
	DenyReasons        []string    `json:"deny_reasons,omitempty"`
	MatchedRules       []string    `json:"matched_rules,omitempty"`
	InputFacts         []string    `json:"input_facts"`
	ProofTree          []ProofNode `json:"proof_tree,omitempty"`
	DerivedCount       int         `json:"derived_count"`
	EvaluatedAt        time.Time   `json:"evaluated_at"`
	VerdictHMAC        string      `json:"verdict_hmac"`
}

type gatekeeperScopeSlot struct {
	bundle       Bundle
	sourceDigest string
	ruleCount    int
	factCount    int
	engine       *Engine
	evaluated    atomic.Int64
	allowed      atomic.Int64
	denied       atomic.Int64
}

// AdmissionGatekeeper manages signed declarative Datalog / Rego-style policy bundles and evaluates
// workload admission checks with full proof-tree explanations across tenant scopes.
type AdmissionGatekeeper struct {
	mu     sync.RWMutex
	scopes map[string]*gatekeeperScopeSlot
	secret []byte
}

// NewAdmissionGatekeeper constructs an AdmissionGatekeeper using secret to sign and verify bundles and verdicts.
func NewAdmissionGatekeeper(secret []byte) *AdmissionGatekeeper {
	key := make([]byte, len(secret))
	copy(key, secret)
	if len(key) == 0 {
		key = make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			key = []byte("rawgo-policy-gatekeeper-default-hmac")
		}
	}
	return &AdmissionGatekeeper{
		scopes: make(map[string]*gatekeeperScopeSlot),
		secret: key,
	}
}

// DefaultProductionGatekeeperSource returns a stratified Datalog / Rego-style policy bundle enforcing
// RBAC authorization, PQC artifact signatures, TPM/Enclave PCR attestation, and egress CIDR guards.
func DefaultProductionGatekeeperSource() string {
	return strings.TrimSpace(`
# Base RBAC admission for authorized control-plane roles
operator_authorized(S) :- subject_role(S, "owner").
operator_authorized(S) :- subject_role(S, "admin").
operator_authorized(S) :- subject_role(S, "developer").

allow(S, A, R) :- request(S, A, R), operator_authorized(S).

# Viewers cannot mutate deployments or network routes
deny(S, A, R, "viewer_role_read_only") :- request(S, A, R), subject_role(S, "viewer").

# Production deployments require ML-DSA-65 / Hybrid PQC signature verification
deny(S, "deploy", R, "production_requires_pqc_signature") :- request(S, "deploy", R), env_kind(R, "production"), not pqc_signed(R).

# Production deployments require verified TPM / Confidential Enclave PCR quote
deny(S, "deploy", R, "production_requires_enclave_pcr") :- request(S, "deploy", R), env_kind(R, "production"), not enclave_verified(R).

# Public 0.0.0.0/0 exposure requires active Zero-Trust outbound egress guard
deny(S, A, R, "public_cidr_requires_egress_guard") :- request(S, A, R), public_cidr(R, "true"), not egress_restricted(R).
`) + "\n"
}

// InstallBundle validates, signs (if unsigned) or verifies (if signed), compiles, and atomically activates
// a Datalog / Rego-style policy bundle for scopeID.
func (g *AdmissionGatekeeper) InstallBundle(scopeID string, b Bundle) (AdmissionGatekeeperBundleSummary, error) {
	scope := strings.TrimSpace(scopeID)
	if g == nil || scope == "" {
		return AdmissionGatekeeperBundleSummary{}, ErrGatekeeperScopeMissing
	}
	if strings.TrimSpace(b.ID) == "" {
		b.ID = "bndl_" + scope
	}
	if strings.TrimSpace(b.Version) == "" {
		b.Version = "v1.0.0"
	}
	if strings.TrimSpace(b.Source) == "" {
		b.Source = DefaultProductionGatekeeperSource()
	}

	if strings.TrimSpace(b.Signature) == "" {
		b = SignBundle(b, g.secret)
	} else if !VerifyBundle(b, g.secret) {
		return AdmissionGatekeeperBundleSummary{}, ErrInvalidBundleSignature
	}

	prog, err := ParseProgram(b.Source)
	if err != nil {
		return AdmissionGatekeeperBundleSummary{}, err
	}
	eng := NewEngine()
	if err := eng.VerifyAndLoadBundle(b, g.secret); err != nil {
		return AdmissionGatekeeperBundleSummary{}, err
	}

	srcHash := sha256.Sum256([]byte(b.Source))
	digest := hex.EncodeToString(srcHash[:])

	slot := &gatekeeperScopeSlot{
		bundle:       b,
		sourceDigest: digest,
		ruleCount:    len(prog.Rules),
		factCount:    len(prog.Facts),
		engine:       eng,
	}

	g.mu.Lock()
	if prev, ok := g.scopes[scope]; ok {
		slot.evaluated.Store(prev.evaluated.Load())
		slot.allowed.Store(prev.allowed.Load())
		slot.denied.Store(prev.denied.Load())
	}
	g.scopes[scope] = slot
	g.mu.Unlock()

	return g.Summary(scope)
}

// Summary returns the active policy bundle metadata and counters for scopeID.
func (g *AdmissionGatekeeper) Summary(scopeID string) (AdmissionGatekeeperBundleSummary, error) {
	scope := strings.TrimSpace(scopeID)
	if g == nil || scope == "" {
		return AdmissionGatekeeperBundleSummary{}, ErrGatekeeperScopeMissing
	}
	g.mu.RLock()
	slot, ok := g.scopes[scope]
	g.mu.RUnlock()
	if !ok {
		return AdmissionGatekeeperBundleSummary{}, ErrGatekeeperNotConfigured
	}
	return AdmissionGatekeeperBundleSummary{
		ScopeID:            scope,
		BundleID:           slot.bundle.ID,
		Version:            slot.bundle.Version,
		Source:             slot.bundle.Source,
		RuleCount:          slot.ruleCount,
		FactCount:          slot.factCount,
		SourceDigestSHA256: slot.sourceDigest,
		Signature:          slot.bundle.Signature,
		SignedAt:           slot.bundle.SignedAt,
		EvaluatedCount:     slot.evaluated.Load(),
		AllowedCount:       slot.allowed.Load(),
		DeniedCount:        slot.denied.Load(),
	}, nil
}

// EvaluateAdmission translates spec into Datalog facts, evaluates the active stratified policy program,
// and returns the allow/deny verdict with its full derivation proof tree and HMAC receipt.
func (g *AdmissionGatekeeper) EvaluateAdmission(scopeID string, spec AdmissionWorkloadSpec) (AdmissionVerdict, error) {
	scope := strings.TrimSpace(scopeID)
	if g == nil || scope == "" {
		return AdmissionVerdict{}, ErrGatekeeperScopeMissing
	}
	g.mu.RLock()
	slot, ok := g.scopes[scope]
	g.mu.RUnlock()
	if !ok {
		return AdmissionVerdict{}, ErrGatekeeperNotConfigured
	}

	subj := strings.TrimSpace(spec.Subject)
	if subj == "" {
		subj = "anonymous"
	}
	act := strings.TrimSpace(spec.Action)
	if act == "" {
		act = "deploy"
	}
	res := strings.TrimSpace(spec.Resource)
	if res == "" {
		res = "workload:default"
	}
	role := strings.ToLower(strings.TrimSpace(spec.ActorRole))
	if role == "" {
		role = "developer"
	}
	envKind := strings.ToLower(strings.TrimSpace(spec.EnvironmentKind))
	if envKind == "" {
		envKind = "production"
	}

	var extra []Fact
	extra = append(extra,
		Fact{Predicate: "subject_role", Values: []string{subj, role}},
		Fact{Predicate: "env_kind", Values: []string{res, envKind}},
		Fact{Predicate: "public_cidr", Values: []string{res, strconv.FormatBool(spec.PublicCIDRExposed)}},
		Fact{Predicate: "replica_count", Values: []string{res, strconv.Itoa(spec.ReplicaCount)}},
	)
	if spec.HasPQCSignature {
		extra = append(extra, Fact{Predicate: "pqc_signed", Values: []string{res}})
	}
	if spec.EnclavePCRVerified {
		extra = append(extra, Fact{Predicate: "enclave_verified", Values: []string{res}})
	}
	if spec.EgressRestricted {
		extra = append(extra, Fact{Predicate: "egress_restricted", Values: []string{res}})
	}
	if spec.SandboxEnforced {
		extra = append(extra, Fact{Predicate: "sandbox_enforced", Values: []string{res}})
	}

	labelKeys := make([]string, 0, len(spec.Labels))
	for k := range spec.Labels {
		labelKeys = append(labelKeys, k)
	}
	sort.Strings(labelKeys)
	for _, k := range labelKeys {
		extra = append(extra, Fact{Predicate: "label", Values: []string{res, k, spec.Labels[k]}})
	}

	inputFactStrings := make([]string, 0, len(extra)+1)
	inputFactStrings = append(inputFactStrings, fmt.Sprintf("request(%q, %q, %q)", subj, act, res))
	for _, f := range extra {
		inputFactStrings = append(inputFactStrings, f.String())
	}

	dec, err := slot.engine.Evaluate(DecisionRequest{
		Subject:    subj,
		Action:     act,
		Resource:   res,
		TenantID:   spec.TenantID,
		ExtraFacts: extra,
	})
	if err != nil {
		return AdmissionVerdict{}, err
	}

	slot.evaluated.Add(1)
	verdictLabel := "rejected"
	denyReasons := append([]string(nil), dec.DenyReasons...)
	if dec.Allowed && !dec.Denied {
		verdictLabel = "admitted"
		slot.allowed.Add(1)
	} else {
		slot.denied.Add(1)
		if len(denyReasons) == 0 {
			denyReasons = []string{"no_matching_allow_rule"}
		}
	}

	now := time.Now().UTC().Truncate(time.Millisecond)
	out := AdmissionVerdict{
		ScopeID:            scope,
		BundleID:           slot.bundle.ID,
		BundleVersion:      slot.bundle.Version,
		BundleDigestSHA256: slot.sourceDigest,
		Subject:            subj,
		Action:             act,
		Resource:           res,
		Allowed:            dec.Allowed && !dec.Denied,
		Denied:             dec.Denied || !dec.Allowed,
		Verdict:            verdictLabel,
		DenyReasons:        denyReasons,
		MatchedRules:       dec.MatchedRules,
		InputFacts:         inputFactStrings,
		ProofTree:          dec.Explanations,
		DerivedCount:       dec.DerivedCount,
		EvaluatedAt:        now,
	}
	out.VerdictHMAC = computeAdmissionVerdictMAC(g.secret, out)
	return out, nil
}

// VerifyVerdict verifies an AdmissionVerdict's HMAC-SHA256 receipt in constant time.
func (g *AdmissionGatekeeper) VerifyVerdict(v AdmissionVerdict) bool {
	if g == nil || strings.TrimSpace(v.VerdictHMAC) == "" {
		return false
	}
	expected := computeAdmissionVerdictMAC(g.secret, v)
	return hmac.Equal([]byte(expected), []byte(strings.TrimSpace(v.VerdictHMAC)))
}

func computeAdmissionVerdictMAC(secret []byte, v AdmissionVerdict) string {
	mac := hmac.New(sha256.New, secret)
	_, _ = fmt.Fprintf(mac, "%s|%s|%s|%s|%s|%s|%t|%s|%d",
		v.ScopeID, v.BundleID, v.BundleDigestSHA256, v.Subject, v.Action, v.Resource, v.Allowed, strings.Join(v.DenyReasons, ","), v.EvaluatedAt.UnixMilli())
	return hex.EncodeToString(mac.Sum(nil))
}
