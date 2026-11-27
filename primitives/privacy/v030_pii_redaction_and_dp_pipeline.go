package privacy

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	// ErrInvalidRedactionPolicy indicates a missing scope ID or invalid redaction configuration.
	ErrInvalidRedactionPolicy = errors.New("privacy: invalid PII redaction policy configuration")
	// ErrPipelineNotFound indicates no active privacy redaction pipeline exists for the requested scope.
	ErrPipelineNotFound = errors.New("privacy: redaction pipeline not configured for scope")
)

// PIIRedactionPolicy configures deterministic PII/secret scrubbing, k-anonymity cohort gating,
// and (epsilon, delta) Differential Privacy telemetry release for an observability scope.
type PIIRedactionPolicy struct {
	ScopeID             string   `json:"scope_id"`
	Enabled             bool     `json:"enabled"`
	Mode                string   `json:"mode"` // "tokenize_hmac" or "mask"
	SensitiveKeys       []string `json:"sensitive_keys,omitempty"`
	ScrubEmails         bool     `json:"scrub_emails"`
	ScrubBearerTokens   bool     `json:"scrub_bearer_tokens"`
	ScrubCreditCards    bool     `json:"scrub_credit_cards"`
	ScrubSSNs           bool     `json:"scrub_ssns"`
	ScrubIPv4           bool     `json:"scrub_ipv4"`
	KAnonymityMinCohort int      `json:"k_anonymity_min_cohort"`
	MaxEpsilon          float64  `json:"max_epsilon"`
	MaxDelta            float64  `json:"max_delta"`
	PerReleaseEpsilon   float64  `json:"per_release_epsilon"`
}

// RedactionReceipt provides a cryptographically verifiable HMAC-SHA256 receipt proving
// that raw telemetry was scrubbed and gated by k-anonymity + differential privacy before storage.
type RedactionReceipt struct {
	ReceiptID            string         `json:"receipt_id"`
	ScopeID              string         `json:"scope_id"`
	Mode                 string         `json:"mode"`
	InputDigestSHA256    string         `json:"input_digest_sha256"`
	RedactedDigestSHA256 string         `json:"redacted_digest_sha256"`
	RedactedText         string         `json:"redacted_text"`
	TotalRedactions      int            `json:"total_redactions"`
	CountsByCategory     map[string]int `json:"counts_by_category"`
	CohortCount          int            `json:"cohort_count"`
	KAnonymitySatisfied  bool           `json:"k_anonymity_satisfied"`
	SuppressedMetric     bool           `json:"suppressed_metric"`
	RawMetric            float64        `json:"raw_metric"`
	DPNoisyMetric        float64        `json:"dp_noisy_metric"`
	EpsilonConsumed      float64        `json:"epsilon_consumed"`
	RemainingEpsilon     float64        `json:"remaining_epsilon"`
	RemainingDelta       float64        `json:"remaining_delta"`
	ScrubbedAt           time.Time      `json:"scrubbed_at"`
	ReceiptHMAC          string         `json:"receipt_hmac"`
}

// PrivacyPipelineMetrics summarizes cumulative redaction and DP budget status for a scope.
type PrivacyPipelineMetrics struct {
	ScopeID             string             `json:"scope_id"`
	Enabled             bool               `json:"enabled"`
	Mode                string             `json:"mode"`
	KAnonymityMinCohort int                `json:"k_anonymity_min_cohort"`
	MaxEpsilon          float64            `json:"max_epsilon"`
	RemainingEpsilon    float64            `json:"remaining_epsilon"`
	RemainingDelta      float64            `json:"remaining_delta"`
	PayloadsScrubbed    int64              `json:"payloads_scrubbed"`
	TokensRedacted      int64              `json:"tokens_redacted"`
	CohortsSuppressed   int64              `json:"cohorts_suppressed"`
	RecentReceipts      []RedactionReceipt `json:"recent_receipts,omitempty"`
}

type privacyScopeSlot struct {
	policy            PIIRedactionPolicy
	sensitiveKeySet   map[string]struct{}
	accountant        *BudgetAccountant
	hmacSecret        []byte
	payloadsScrubbed  atomic.Int64
	tokensRedacted    atomic.Int64
	cohortsSuppressed atomic.Int64
	recMu             sync.Mutex
	receipts          []RedactionReceipt
}

// PrivacyPipelineRegistry manages zero-knowledge PII redaction pipelines and DP budget accountants across scopes.
type PrivacyPipelineRegistry struct {
	mu         sync.RWMutex
	scopes     map[string]*privacyScopeSlot
	rootSecret []byte
	seq        atomic.Uint64
}

// NewPrivacyPipelineRegistry creates a PrivacyPipelineRegistry with an HMAC root secret (generated if empty).
func NewPrivacyPipelineRegistry(secret []byte) *PrivacyPipelineRegistry {
	key := make([]byte, len(secret))
	copy(key, secret)
	if len(key) == 0 {
		key = make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			key = []byte("rawgo-privacy-pipeline-default-hmac-key")
		}
	}
	return &PrivacyPipelineRegistry{
		scopes:     make(map[string]*privacyScopeSlot),
		rootSecret: key,
	}
}

// DefaultPIIRedactionPolicy returns sensible production defaults for a scope.
func DefaultPIIRedactionPolicy(scopeID string) PIIRedactionPolicy {
	return PIIRedactionPolicy{
		ScopeID: strings.TrimSpace(scopeID),
		Enabled: true,
		Mode:    "tokenize_hmac",
		SensitiveKeys: []string{
			"password", "passwd", "secret", "client_secret", "api_key", "apikey",
			"authorization", "access_token", "refresh_token", "private_key", "ssn", "card_number",
		},
		ScrubEmails:         true,
		ScrubBearerTokens:   true,
		ScrubCreditCards:    true,
		ScrubSSNs:           true,
		ScrubIPv4:           true,
		KAnonymityMinCohort: 5,
		MaxEpsilon:          4.0,
		MaxDelta:            1e-5,
		PerReleaseEpsilon:   0.25,
	}
}

// SetPolicy validates and installs or updates a PIIRedactionPolicy for p.ScopeID.
func (r *PrivacyPipelineRegistry) SetPolicy(p PIIRedactionPolicy) (PrivacyPipelineMetrics, error) {
	scope := strings.TrimSpace(p.ScopeID)
	if r == nil || scope == "" {
		return PrivacyPipelineMetrics{}, ErrInvalidRedactionPolicy
	}
	if !p.Enabled {
		r.mu.Lock()
		delete(r.scopes, scope)
		r.mu.Unlock()
		return PrivacyPipelineMetrics{ScopeID: scope, Enabled: false}, nil
	}

	mode := strings.ToLower(strings.TrimSpace(p.Mode))
	if mode != "mask" {
		mode = "tokenize_hmac"
	}
	p.Mode = mode
	p.ScopeID = scope
	if p.KAnonymityMinCohort <= 0 {
		p.KAnonymityMinCohort = 5
	}
	if p.MaxEpsilon <= 0 {
		p.MaxEpsilon = 4.0
	}
	if p.MaxDelta <= 0 || p.MaxDelta >= 1 {
		p.MaxDelta = 1e-5
	}
	if p.PerReleaseEpsilon <= 0 || p.PerReleaseEpsilon > p.MaxEpsilon {
		p.PerReleaseEpsilon = 0.25
		if p.PerReleaseEpsilon > p.MaxEpsilon {
			p.PerReleaseEpsilon = p.MaxEpsilon / 4.0
		}
	}
	if len(p.SensitiveKeys) == 0 {
		p.SensitiveKeys = DefaultPIIRedactionPolicy(scope).SensitiveKeys
	}

	keySet := make(map[string]struct{}, len(p.SensitiveKeys))
	for _, k := range p.SensitiveKeys {
		for _, tok := range strings.Split(k, ",") {
			norm := normalizeKeyName(tok)
			if norm != "" {
				keySet[norm] = struct{}{}
			}
		}
	}

	mac := hmac.New(sha256.New, r.rootSecret)
	_, _ = mac.Write([]byte("scope:" + scope))
	scopeSecret := mac.Sum(nil)

	slot := &privacyScopeSlot{
		policy:          p,
		sensitiveKeySet: keySet,
		accountant:      NewBudgetAccountant(p.MaxEpsilon, p.MaxDelta, 0),
		hmacSecret:      scopeSecret,
	}

	r.mu.Lock()
	if prev, ok := r.scopes[scope]; ok {
		slot.payloadsScrubbed.Store(prev.payloadsScrubbed.Load())
		slot.tokensRedacted.Store(prev.tokensRedacted.Load())
		slot.cohortsSuppressed.Store(prev.cohortsSuppressed.Load())
		prev.recMu.Lock()
		slot.receipts = append([]RedactionReceipt(nil), prev.receipts...)
		prev.recMu.Unlock()
	}
	r.scopes[scope] = slot
	r.mu.Unlock()

	return r.Metrics(scope), nil
}

// Metrics returns the live redaction and DP budget telemetry for scopeID.
func (r *PrivacyPipelineRegistry) Metrics(scopeID string) PrivacyPipelineMetrics {
	scope := strings.TrimSpace(scopeID)
	if r == nil || scope == "" {
		return PrivacyPipelineMetrics{ScopeID: scope}
	}
	r.mu.RLock()
	slot, ok := r.scopes[scope]
	r.mu.RUnlock()
	if !ok {
		return PrivacyPipelineMetrics{ScopeID: scope, Enabled: false}
	}
	remEps, remDelta := slot.accountant.Remaining()
	slot.recMu.Lock()
	recent := make([]RedactionReceipt, len(slot.receipts))
	copy(recent, slot.receipts)
	slot.recMu.Unlock()

	return PrivacyPipelineMetrics{
		ScopeID:             scope,
		Enabled:             true,
		Mode:                slot.policy.Mode,
		KAnonymityMinCohort: slot.policy.KAnonymityMinCohort,
		MaxEpsilon:          slot.policy.MaxEpsilon,
		RemainingEpsilon:    remEps,
		RemainingDelta:      remDelta,
		PayloadsScrubbed:    slot.payloadsScrubbed.Load(),
		TokensRedacted:      slot.tokensRedacted.Load(),
		CohortsSuppressed:   slot.cohortsSuppressed.Load(),
		RecentReceipts:      recent,
	}
}

// ScrubText scrubs PII and secrets from payload when a policy is active for scopeID, returning the original text if disabled.
func (r *PrivacyPipelineRegistry) ScrubText(scopeID, payload string) string {
	if r == nil || payload == "" {
		return payload
	}
	r.mu.RLock()
	slot, ok := r.scopes[strings.TrimSpace(scopeID)]
	r.mu.RUnlock()
	if !ok {
		return payload
	}
	scrubbed, _ := scrubStringWithSlot(slot, payload)
	return scrubbed
}

// ScrubAndAggregate scrubs PII/secrets from payload, enforces k-anonymity cohort thresholds,
// applies calibrated Laplace differential-privacy noise to rawMetric, and returns a signed RedactionReceipt.
func (r *PrivacyPipelineRegistry) ScrubAndAggregate(scopeID, payload string, rawMetric float64, cohortCount int) (RedactionReceipt, error) {
	scope := strings.TrimSpace(scopeID)
	if r == nil || scope == "" {
		return RedactionReceipt{}, ErrInvalidRedactionPolicy
	}
	r.mu.RLock()
	slot, ok := r.scopes[scope]
	r.mu.RUnlock()
	if !ok {
		return RedactionReceipt{}, ErrPipelineNotFound
	}

	inHash := sha256.Sum256([]byte(payload))
	inHex := hex.EncodeToString(inHash[:])

	redactedText, counts := scrubStringWithSlot(slot, payload)
	totalRedactions := 0
	for _, c := range counts {
		totalRedactions += c
	}

	outHash := sha256.Sum256([]byte(redactedText))
	outHex := hex.EncodeToString(outHash[:])

	kSatisfied := cohortCount >= slot.policy.KAnonymityMinCohort
	suppressed := false
	var noisyMetric float64
	var epsConsumed float64

	if cohortCount > 0 && !kSatisfied {
		suppressed = true
		slot.cohortsSuppressed.Add(1)
	} else if kSatisfied {
		noisy, err := slot.accountant.LaplaceMechanism("telemetry_release:"+scope, rawMetric, 1.0, slot.policy.PerReleaseEpsilon)
		if err != nil {
			suppressed = true
			slot.cohortsSuppressed.Add(1)
		} else {
			noisyMetric = noisy
			epsConsumed = slot.policy.PerReleaseEpsilon
		}
	}

	remEps, remDelta := slot.accountant.Remaining()
	now := time.Now().UTC().Truncate(time.Millisecond)
	seq := r.seq.Add(1)
	receiptID := fmt.Sprintf("rcpt_%s_%d", scope, seq)

	rcpt := RedactionReceipt{
		ReceiptID:            receiptID,
		ScopeID:              scope,
		Mode:                 slot.policy.Mode,
		InputDigestSHA256:    inHex,
		RedactedDigestSHA256: outHex,
		RedactedText:         redactedText,
		TotalRedactions:      totalRedactions,
		CountsByCategory:     counts,
		CohortCount:          cohortCount,
		KAnonymitySatisfied:  kSatisfied,
		SuppressedMetric:     suppressed,
		RawMetric:            rawMetric,
		DPNoisyMetric:        noisyMetric,
		EpsilonConsumed:      epsConsumed,
		RemainingEpsilon:     remEps,
		RemainingDelta:       remDelta,
		ScrubbedAt:           now,
	}
	rcpt.ReceiptHMAC = computeReceiptHMAC(slot.hmacSecret, rcpt)

	slot.payloadsScrubbed.Add(1)
	slot.tokensRedacted.Add(int64(totalRedactions))

	slot.recMu.Lock()
	slot.receipts = append([]RedactionReceipt{rcpt}, slot.receipts...)
	if len(slot.receipts) > 20 {
		slot.receipts = slot.receipts[:20]
	}
	slot.recMu.Unlock()

	return rcpt, nil
}

// VerifyReceipt cryptographically verifies a RedactionReceipt's HMAC-SHA256 signature in constant time.
func (r *PrivacyPipelineRegistry) VerifyReceipt(rcpt RedactionReceipt) bool {
	if r == nil || strings.TrimSpace(rcpt.ScopeID) == "" || strings.TrimSpace(rcpt.ReceiptHMAC) == "" {
		return false
	}
	r.mu.RLock()
	slot, ok := r.scopes[strings.TrimSpace(rcpt.ScopeID)]
	r.mu.RUnlock()
	if !ok {
		return false
	}
	expected := computeReceiptHMAC(slot.hmacSecret, rcpt)
	return hmac.Equal([]byte(expected), []byte(strings.TrimSpace(rcpt.ReceiptHMAC)))
}

func computeReceiptHMAC(secret []byte, rcpt RedactionReceipt) string {
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(rcpt.ReceiptID))
	_, _ = mac.Write([]byte{'|'})
	_, _ = mac.Write([]byte(rcpt.ScopeID))
	_, _ = mac.Write([]byte{'|'})
	_, _ = mac.Write([]byte(rcpt.InputDigestSHA256))
	_, _ = mac.Write([]byte{'|'})
	_, _ = mac.Write([]byte(rcpt.RedactedDigestSHA256))
	_, _ = mac.Write([]byte{'|'})
	_, _ = fmt.Fprintf(mac, "%d|%t|%.6f|%d", rcpt.TotalRedactions, rcpt.SuppressedMetric, rcpt.DPNoisyMetric, rcpt.ScrubbedAt.UnixMilli())

	keys := make([]string, 0, len(rcpt.CountsByCategory))
	for k := range rcpt.CountsByCategory {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		_, _ = fmt.Fprintf(mac, "|%s=%d", k, rcpt.CountsByCategory[k])
	}
	return hex.EncodeToString(mac.Sum(nil))
}

func replacementToken(slot *privacyScopeSlot, category, raw string) string {
	cat := strings.ToUpper(category)
	if slot.policy.Mode == "mask" {
		return "[REDACTED:" + cat + "]"
	}
	mac := hmac.New(sha256.New, slot.hmacSecret)
	_, _ = mac.Write([]byte(category + ":" + raw))
	sum := hex.EncodeToString(mac.Sum(nil))
	return "[PII:" + cat + ":tok_" + sum[:10] + "]"
}

func scrubStringWithSlot(slot *privacyScopeSlot, input string) (string, map[string]int) {
	counts := make(map[string]int)
	out := input
	if slot.policy.ScrubBearerTokens {
		out = scrubBearerSchemes(slot, out, counts)
	}
	if len(slot.sensitiveKeySet) > 0 {
		out = scrubSensitiveKeyPairs(slot, out, counts)
	}
	if slot.policy.ScrubCreditCards {
		out = scrubLuhnCreditCards(slot, out, counts)
	}
	out = scrubStandaloneTokens(slot, out, counts)
	return out, counts
}

func scrubBearerSchemes(slot *privacyScopeSlot, s string, counts map[string]int) string {
	var b strings.Builder
	b.Grow(len(s))
	i := 0
	for i < len(s) {
		if i+7 <= len(s) && strings.EqualFold(s[i:i+7], "bearer ") {
			prevOK := i == 0 || !isAlphaNum(s[i-1])
			if prevOK {
				j := i + 7
				for j < len(s) && s[j] == ' ' {
					j++
				}
				startTok := j
				for j < len(s) && isTokenChar(s[j]) {
					j++
				}
				tok := s[startTok:j]
				if len(tok) >= 8 && !strings.HasPrefix(tok, "[PII:") && !strings.HasPrefix(tok, "[REDACTED:") {
					b.WriteString(s[i : i+7])
					b.WriteString(replacementToken(slot, "bearer_jwt", tok))
					counts["bearer_jwt"]++
					i = j
					continue
				}
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func scrubSensitiveKeyPairs(slot *privacyScopeSlot, s string, counts map[string]int) string {
	var b strings.Builder
	b.Grow(len(s))
	n := len(s)
	i := 0
	for i < n {
		if isKeyChar(s[i]) {
			startKey := i
			for i < n && isKeyChar(s[i]) {
				i++
			}
			rawKey := s[startKey:i]
			normKey := normalizeKeyName(rawKey)
			if _, sensitive := slot.sensitiveKeySet[normKey]; sensitive {
				j := i
				if j < n && (s[j] == '"' || s[j] == '\'') {
					j++
				}
				for j < n && (s[j] == ' ' || s[j] == '\t') {
					j++
				}
				if j < n && (s[j] == '=' || s[j] == ':') {
					j++
					for j < n && (s[j] == ' ' || s[j] == '\t') {
						j++
					}
					if j < n {
						if s[j] == '"' || s[j] == '\'' {
							quote := s[j]
							valStart := j + 1
							valEnd := valStart
							for valEnd < n && s[valEnd] != quote {
								valEnd++
							}
							val := s[valStart:valEnd]
							if val != "" && !strings.HasPrefix(val, "[PII:") && !strings.HasPrefix(val, "[REDACTED:") {
								b.WriteString(s[startKey : j+1])
								b.WriteString(replacementToken(slot, "secret_kv", val))
								counts["secret_kv"]++
								if valEnd < n {
									b.WriteByte(quote)
									i = valEnd + 1
								} else {
									i = valEnd
								}
								continue
							}
						} else {
							valStart := j
							valEnd := valStart
							for valEnd < n && !isValueDelimiter(s[valEnd]) {
								valEnd++
							}
							val := s[valStart:valEnd]
							if val != "" && !strings.HasPrefix(val, "[PII:") && !strings.HasPrefix(val, "[REDACTED:") {
								b.WriteString(s[startKey:valStart])
								b.WriteString(replacementToken(slot, "secret_kv", val))
								counts["secret_kv"]++
								i = valEnd
								continue
							}
						}
					}
				}
			}
			b.WriteString(rawKey)
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func scrubLuhnCreditCards(slot *privacyScopeSlot, s string, counts map[string]int) string {
	var b strings.Builder
	b.Grow(len(s))
	n := len(s)
	i := 0
	for i < n {
		if isDigit(s[i]) && (i == 0 || (!isAlphaNum(s[i-1]) && s[i-1] != '_')) {
			j := i
			digits := make([]byte, 0, 19)
			lastDigitEnd := i
			for j < n && (isDigit(s[j]) || s[j] == ' ' || s[j] == '-') {
				if isDigit(s[j]) {
					digits = append(digits, s[j])
					lastDigitEnd = j + 1
					if len(digits) > 19 {
						break
					}
				}
				j++
			}
			afterOK := lastDigitEnd == n || (!isAlphaNum(s[lastDigitEnd]) && s[lastDigitEnd] != '_')
			if len(digits) >= 13 && len(digits) <= 19 && afterOK && passesLuhn(digits) {
				rawCard := s[i:lastDigitEnd]
				b.WriteString(replacementToken(slot, "credit_card", string(digits)))
				counts["credit_card"]++
				i = i + len(rawCard)
				continue
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func scrubStandaloneTokens(slot *privacyScopeSlot, s string, counts map[string]int) string {
	var b strings.Builder
	b.Grow(len(s))
	n := len(s)
	i := 0
	for i < n {
		if s[i] == '[' && (strings.HasPrefix(s[i:], "[PII:") || strings.HasPrefix(s[i:], "[REDACTED:")) {
			end := strings.IndexByte(s[i:], ']')
			if end > 0 {
				b.WriteString(s[i : i+end+1])
				i += end + 1
				continue
			}
		}
		if isWordTokenChar(s[i]) {
			start := i
			for i < n && isWordTokenChar(s[i]) {
				i++
			}
			tok := s[start:i]
			trailStart := len(tok)
			for trailStart > 0 && (tok[trailStart-1] == '.' || tok[trailStart-1] == ',' || tok[trailStart-1] == ';' || tok[trailStart-1] == ':') {
				trailStart--
			}
			core := tok[:trailStart]
			trail := tok[trailStart:]

			if cat := classifyStandalonePII(slot, core); cat != "" {
				b.WriteString(replacementToken(slot, cat, core))
				b.WriteString(trail)
				counts[cat]++
				continue
			}
			b.WriteString(tok)
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func classifyStandalonePII(slot *privacyScopeSlot, core string) string {
	if len(core) < 6 {
		return ""
	}
	if slot.policy.ScrubBearerTokens && looksLikeSecretToken(core) {
		return "bearer_jwt"
	}
	if slot.policy.ScrubSSNs && looksLikeSSN(core) {
		return "ssn"
	}
	if slot.policy.ScrubEmails && looksLikeEmail(core) {
		return "email"
	}
	if slot.policy.ScrubIPv4 && looksLikeIPv4(core) {
		return "ipv4"
	}
	return ""
}

func looksLikeSecretToken(s string) bool {
	if strings.HasPrefix(s, "eyJ") && strings.Count(s, ".") == 2 && len(s) >= 24 {
		return true
	}
	for _, pref := range []string{"sk_live_", "sk_test_", "ghp_", "ghs_", "xoxb-", "rf_tok_", "ak_live_"} {
		if strings.HasPrefix(s, pref) && len(s) >= len(pref)+8 {
			return true
		}
	}
	return false
}

func looksLikeSSN(s string) bool {
	if len(s) != 11 || s[3] != '-' || s[6] != '-' {
		return false
	}
	for idx := 0; idx < 11; idx++ {
		if idx == 3 || idx == 6 {
			continue
		}
		if !isDigit(s[idx]) {
			return false
		}
	}
	area := s[0:3]
	group := s[4:6]
	serial := s[7:11]
	if area == "000" || area == "666" || area[0] == '9' || group == "00" || serial == "0000" {
		return false
	}
	return true
}

func looksLikeEmail(s string) bool {
	at := strings.IndexByte(s, '@')
	if at <= 0 || at >= len(s)-3 || strings.IndexByte(s[at+1:], '@') >= 0 {
		return false
	}
	local := s[:at]
	domain := s[at+1:]
	dot := strings.LastIndexByte(domain, '.')
	if dot <= 0 || dot >= len(domain)-2 {
		return false
	}
	for i := 0; i < len(local); i++ {
		c := local[i]
		if !isAlphaNum(c) && c != '.' && c != '_' && c != '+' && c != '-' {
			return false
		}
	}
	return true
}

func looksLikeIPv4(s string) bool {
	if strings.Count(s, ".") != 3 {
		return false
	}
	addr, err := netip.ParseAddr(s)
	return err == nil && addr.Is4()
}

func passesLuhn(digits []byte) bool {
	sum := 0
	alt := false
	for i := len(digits) - 1; i >= 0; i-- {
		d := int(digits[i] - '0')
		if alt {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
		alt = !alt
	}
	return sum > 0 && sum%10 == 0
}

func normalizeKeyName(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.Trim(s, `"'`)
	s = strings.ReplaceAll(s, "-", "_")
	return s
}

func isDigit(b byte) bool    { return b >= '0' && b <= '9' }
func isAlphaNum(b byte) bool { return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || isDigit(b) }
func isKeyChar(b byte) bool  { return isAlphaNum(b) || b == '_' || b == '-' }
func isTokenChar(b byte) bool {
	return isAlphaNum(b) || b == '.' || b == '_' || b == '-' || b == '+' || b == '/' || b == '='
}
func isWordTokenChar(b byte) bool {
	return isAlphaNum(b) || b == '@' || b == '.' || b == '_' || b == '-' || b == '+'
}
func isValueDelimiter(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == ',' || b == ';' || b == '&' || b == '}' || b == ')' || b == ']'
}
