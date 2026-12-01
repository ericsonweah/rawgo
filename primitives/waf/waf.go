package waf

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Verdict represents the WAF decision for a packet or HTTP request.
type Verdict string

const (
	VerdictAllow       Verdict = "ALLOW"
	VerdictChallenge   Verdict = "CHALLENGE"
	VerdictTarpit      Verdict = "TARPIT"
	VerdictRateLimited Verdict = "RATE_LIMITED"
	VerdictBlock       Verdict = "BLOCK"
)

// AttackCategory classifies detected L7 threats.
type AttackCategory string

const (
	CategorySQLi          AttackCategory = "SQLI"
	CategoryXSS           AttackCategory = "XSS"
	CategorySSRF          AttackCategory = "SSRF"
	CategoryPathTraversal AttackCategory = "PATH_TRAVERSAL"
	CategoryCmdInjection  AttackCategory = "CMD_INJECTION"
	CategoryBotAnomaly    AttackCategory = "BOT_ANOMALY"
	CategoryBPFFilter     AttackCategory = "BPF_FILTER"
	CategoryRateTarpit    AttackCategory = "RATE_TARPIT"
	CategoryCostAdmission AttackCategory = "COST_ADMISSION"
)

// ============================================================================
// 1. BPF-Style Packet & L7 Request Filter Bytecode VM
// ============================================================================

// BPFOpcode defines an instruction in the pure-Go BPF-style request filter VM.
type BPFOpcode uint8

const (
	OpLoadField    BPFOpcode = iota + 1 // Load packet/request field (method, path, query, body, client_ip, ja3, body_len) into reg A
	OpLoadHeader                        // Load HTTP header[Operand] into reg A
	OpJumpEq                            // If reg A == Operand (or IntVal), jump +JumpTrue else +JumpFalse
	OpJumpContains                      // If reg A contains Operand (case-insensitive), jump +JumpTrue else +JumpFalse
	OpJumpGT                            // If numeric reg A > IntVal, jump +JumpTrue else +JumpFalse
	OpAddScore                          // Add IntVal to anomaly score accumulator and tag RuleID
	OpRetVerdict                        // Immediately terminate VM with Verdict(Operand)
)

// BPFInstruction is a single instruction in a compiled BPFProgram.
type BPFInstruction struct {
	Op        BPFOpcode `json:"op"`
	Operand   string    `json:"operand,omitempty"`
	IntVal    int       `json:"int_val,omitempty"`
	JumpTrue  int       `json:"jump_true,omitempty"`
	JumpFalse int       `json:"jump_false,omitempty"`
	RuleID    string    `json:"rule_id,omitempty"`
}

// BPFProgram is a sequence of deterministic BPF filter instructions with an instruction budget.
type BPFProgram struct {
	Name         string           `json:"name"`
	Instructions []BPFInstruction `json:"instructions"`
	MaxSteps     int              `json:"max_steps"`
}

// BPFExecutionResult reports the outcome of running a BPFProgram against a RequestPacket.
type BPFExecutionResult struct {
	Verdict      Verdict  `json:"verdict"`
	AddedScore   int      `json:"added_score"`
	MatchedRules []string `json:"matched_rules,omitempty"`
	StepsRun     int      `json:"steps_run"`
}

// RequestPacket represents the normalized L4/L7 packet + request attributes inspected by the BPF VM and WAF.
type RequestPacket struct {
	ClientIP    string              `json:"client_ip"`
	Method      string              `json:"method"`
	Path        string              `json:"path"`
	RawQuery    string              `json:"raw_query"`
	Headers     map[string][]string `json:"headers,omitempty"`
	Body        string              `json:"body,omitempty"`
	TLSVersion  uint16              `json:"tls_version,omitempty"`
	CipherSuite uint16              `json:"cipher_suite,omitempty"`
	JA3Hash     string              `json:"ja3_hash,omitempty"`
	HTTP2Window uint32              `json:"http2_window,omitempty"`
}

// Execute runs the BPF bytecode program against pkt within a bounded step budget.
func (p BPFProgram) Execute(pkt RequestPacket) BPFExecutionResult {
	maxSteps := p.MaxSteps
	if maxSteps <= 0 {
		maxSteps = 256
	}
	var regA string
	var regInt int
	var score int
	var matched []string

	pc := 0
	steps := 0
	for pc >= 0 && pc < len(p.Instructions) && steps < maxSteps {
		steps++
		inst := p.Instructions[pc]
		switch inst.Op {
		case OpLoadField:
			switch strings.ToLower(strings.TrimSpace(inst.Operand)) {
			case "method":
				regA = pkt.Method
			case "path":
				regA = pkt.Path
			case "query":
				regA = pkt.RawQuery
			case "body":
				regA = pkt.Body
			case "client_ip":
				regA = pkt.ClientIP
			case "ja3":
				regA = pkt.JA3Hash
			case "body_len":
				regInt = len(pkt.Body)
				regA = strconv.Itoa(regInt)
			default:
				regA = ""
				regInt = 0
			}
			pc++
		case OpLoadHeader:
			regA = firstHeaderCI(pkt.Headers, inst.Operand)
			regInt, _ = strconv.Atoi(regA)
			pc++
		case OpJumpEq:
			cond := strings.EqualFold(strings.TrimSpace(regA), strings.TrimSpace(inst.Operand))
			if !cond && inst.IntVal != 0 && regInt == inst.IntVal {
				cond = true
			}
			if cond {
				pc += 1 + inst.JumpTrue
			} else {
				pc += 1 + inst.JumpFalse
			}
		case OpJumpContains:
			if strings.Contains(strings.ToLower(regA), strings.ToLower(inst.Operand)) {
				pc += 1 + inst.JumpTrue
			} else {
				pc += 1 + inst.JumpFalse
			}
		case OpJumpGT:
			if regInt > inst.IntVal {
				pc += 1 + inst.JumpTrue
			} else {
				pc += 1 + inst.JumpFalse
			}
		case OpAddScore:
			score += inst.IntVal
			if inst.RuleID != "" {
				matched = append(matched, inst.RuleID)
			}
			pc++
		case OpRetVerdict:
			v := Verdict(strings.ToUpper(strings.TrimSpace(inst.Operand)))
			if v == "" {
				v = VerdictAllow
			}
			if inst.RuleID != "" {
				matched = append(matched, inst.RuleID)
			}
			return BPFExecutionResult{
				Verdict:      v,
				AddedScore:   score + inst.IntVal,
				MatchedRules: matched,
				StepsRun:     steps,
			}
		default:
			pc++
		}
	}

	return BPFExecutionResult{
		Verdict:      VerdictAllow,
		AddedScore:   score,
		MatchedRules: matched,
		StepsRun:     steps,
	}
}

func firstHeaderCI(headers map[string][]string, name string) string {
	for k, vals := range headers {
		if strings.EqualFold(k, name) && len(vals) > 0 {
			return vals[0]
		}
	}
	return ""
}

// ============================================================================
// 2. OWASP CRS-Style Lexical Taint Analyzer (SQLi, XSS, SSRF, Path Traversal)
// ============================================================================

// TaintFinding describes a specific OWASP CRS-style lexical taint match.
type TaintFinding struct {
	Category    AttackCategory `json:"category"`
	RuleID      string         `json:"rule_id"`
	Score       int            `json:"score"`
	Location    string         `json:"location"`
	MatchedText string         `json:"matched_text"`
	Fingerprint string         `json:"fingerprint,omitempty"`
}

// NormalizePayload performs multi-pass URL, hex, and HTML entity normalization to defeat double-encoding evasions.
func NormalizePayload(raw string) string {
	cur := raw
	for pass := 0; pass < 3; pass++ {
		decoded, err := url.QueryUnescape(cur)
		if err == nil && decoded != cur {
			cur = decoded
		} else {
			break
		}
	}
	replacer := strings.NewReplacer(
		"&lt;", "<",
		"&gt;", ">",
		"&quot;", `"`,
		"&#x27;", "'",
		"&#39;", "'",
		"%00", "\x00",
		"/**/", " ",
	)
	cur = replacer.Replace(cur)
	return cur
}

// AnalyzeTaint inspects all request locations (path, query, headers, body) for SQLi, XSS, SSRF, Path Traversal, and Command Injection.
func AnalyzeTaint(pkt RequestPacket) []TaintFinding {
	locations := []struct {
		name string
		val  string
	}{
		{"path", pkt.Path},
		{"query", pkt.RawQuery},
		{"body", pkt.Body},
		{"user-agent", firstHeaderCI(pkt.Headers, "User-Agent")},
		{"referer", firstHeaderCI(pkt.Headers, "Referer")},
	}

	var findings []TaintFinding
	for _, loc := range locations {
		if strings.TrimSpace(loc.val) == "" {
			continue
		}
		norm := NormalizePayload(loc.val)
		lower := strings.ToLower(norm)

		// 1. SQL Injection (OWASP CRS 942xxx + libinjection token fingerprint)
		if sqliMatch, fp := detectSQLiTaint(lower); sqliMatch != "" {
			findings = append(findings, TaintFinding{
				Category:    CategorySQLi,
				RuleID:      "CRS-942100-SQLI",
				Score:       50,
				Location:    loc.name,
				MatchedText: sqliMatch,
				Fingerprint: fp,
			})
		}

		// 2. Cross-Site Scripting (OWASP CRS 941xxx)
		if xssMatch := detectXSSTaint(lower); xssMatch != "" {
			findings = append(findings, TaintFinding{
				Category:    CategoryXSS,
				RuleID:      "CRS-941100-XSS",
				Score:       50,
				Location:    loc.name,
				MatchedText: xssMatch,
			})
		}

		// 3. Server-Side Request Forgery (OWASP CRS 934xxx)
		ssrfInput := lower
		if loc.name == "referer" {
			ssrfInput = refererSSRFTaintTarget(lower, norm, pkt)
		}
		if ssrfMatch := detectSSRFTaint(ssrfInput); ssrfMatch != "" {
			findings = append(findings, TaintFinding{
				Category:    CategorySSRF,
				RuleID:      "CRS-934100-SSRF",
				Score:       55,
				Location:    loc.name,
				MatchedText: ssrfMatch,
			})
		}

		// 4. Path Traversal / LFI (OWASP CRS 930xxx)
		if lfiMatch := detectPathTraversalTaint(lower, norm); lfiMatch != "" {
			findings = append(findings, TaintFinding{
				Category:    CategoryPathTraversal,
				RuleID:      "CRS-930100-LFI",
				Score:       45,
				Location:    loc.name,
				MatchedText: lfiMatch,
			})
		}

		// 5. OS Command Injection (OWASP CRS 932xxx)
		if cmdMatch := detectCmdInjectionTaint(lower); cmdMatch != "" {
			findings = append(findings, TaintFinding{
				Category:    CategoryCmdInjection,
				RuleID:      "CRS-932100-RCE",
				Score:       55,
				Location:    loc.name,
				MatchedText: cmdMatch,
			})
		}
	}
	return findings
}

func detectSQLiTaint(lower string) (string, string) {
	patterns := []struct {
		token string
		fp    string
	}{
		{"union select", "sUE"},
		{"union all select", "sUE"},
		{"' or 1=1", "s&1c"},
		{"' or '1'='1", "s&sc"},
		{`" or 1=1`, "s&1c"},
		{"or 1=1--", "s&1c"},
		{"'; drop table", "s;K"},
		{"'; select ", "s;E"},
		{"sleep(", "f(1)"},
		{"waitfor delay", "kks"},
		{"benchmark(", "f(1,k)"},
		{"information_schema", "svk"},
		{"pg_sleep(", "f(1)"},
	}
	for _, p := range patterns {
		if strings.Contains(lower, p.token) {
			return p.token, p.fp
		}
	}
	return "", ""
}

func detectXSSTaint(lower string) string {
	for _, pat := range []string{
		"<script",
		"javascript:",
		"vbscript:",
		"data:text/html",
		"onerror=",
		"onload=",
		"onmouseover=",
		"onfocus=",
		"<svg/onload",
		"<iframe",
		"document.cookie",
		"alert(",
	} {
		if strings.Contains(lower, pat) {
			return pat
		}
	}
	return ""
}

func refererSSRFTaintTarget(lower, norm string, pkt RequestPacket) string {
	u, err := url.Parse(strings.TrimSpace(norm))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return lower
	}
	reqHost := strings.TrimSpace(firstHeaderCI(pkt.Headers, "Host"))
	sameHost := reqHost != "" && strings.EqualFold(u.Host, reqHost)
	loopbackNav := isLoopbackAddrOrHost(pkt.ClientIP) && isLoopbackAddrOrHost(u.Hostname())
	if sameHost || loopbackNav {
		return strings.ToLower(u.RequestURI())
	}
	return lower
}

func isLoopbackAddrOrHost(host string) bool {
	h := strings.TrimSpace(host)
	if h == "" {
		return false
	}
	if splitHost, _, err := net.SplitHostPort(h); err == nil {
		h = splitHost
	}
	h = strings.Trim(h, "[]")
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func detectSSRFTaint(lower string) string {
	for _, pat := range []string{
		"169.254.169.254",
		"metadata.google.internal",
		"100.100.100.200",
		"gopher://",
		"dict://",
		"file:///",
		"http://127.0.0.1",
		"http://localhost",
		"http://[::1]",
		"http://0.0.0.0",
	} {
		if strings.Contains(lower, pat) {
			return pat
		}
	}
	return ""
}

func detectPathTraversalTaint(lower, norm string) string {
	for _, pat := range []string{
		"../",
		`..\`,
		"/etc/passwd",
		"/etc/shadow",
		"/proc/self/environ",
		"c:\\windows\\system32",
	} {
		if strings.Contains(lower, pat) {
			return pat
		}
	}
	if strings.Contains(norm, "\x00") {
		return "null-byte"
	}
	return ""
}

func detectCmdInjectionTaint(lower string) string {
	for _, pat := range []string{
		"; cat /etc/",
		"| cat /etc/",
		"$(whoami)",
		"`whoami`",
		"; /bin/sh",
		"| /bin/bash",
	} {
		if strings.Contains(lower, pat) {
			return pat
		}
	}
	return ""
}

// ============================================================================
// 3. JA3/TLS & HTTP/2 Client Fingerprint Scorer
// ============================================================================

// ClientFingerprint captures TLS ClientHello and HTTP/2 framing parameters for bot/scanner detection.
type ClientFingerprint struct {
	TLSVersion      uint16   `json:"tls_version"`
	CipherSuites    []uint16 `json:"cipher_suites"`
	Extensions      []uint16 `json:"extensions"`
	EllipticCurves  []uint16 `json:"elliptic_curves"`
	ECPointFormats  []uint8  `json:"ec_point_formats"`
	HTTP2WindowSize uint32   `json:"http2_window_size"`
	UserAgent       string   `json:"user_agent"`
	AcceptLanguage  string   `json:"accept_language"`
}

// CanonicalJA3String formats the 5-field JA3 string: TLSVersion,Ciphers,Extensions,EllipticCurves,EllipticCurvePointFormats.
func (fp ClientFingerprint) CanonicalJA3String() string {
	joinU16 := func(vals []uint16) string {
		parts := make([]string, len(vals))
		for i, v := range vals {
			parts[i] = strconv.Itoa(int(v))
		}
		return strings.Join(parts, "-")
	}
	joinU8 := func(vals []uint8) string {
		parts := make([]string, len(vals))
		for i, v := range vals {
			parts[i] = strconv.Itoa(int(v))
		}
		return strings.Join(parts, "-")
	}
	return fmt.Sprintf("%d,%s,%s,%s,%s",
		fp.TLSVersion,
		joinU16(fp.CipherSuites),
		joinU16(fp.Extensions),
		joinU16(fp.EllipticCurves),
		joinU8(fp.ECPointFormats),
	)
}

// Digest returns the deterministic hex digest of the canonical JA3 string.
func (fp ClientFingerprint) Digest() string {
	sum := sha256.Sum256([]byte(fp.CanonicalJA3String()))
	return hex.EncodeToString(sum[:16])
}

// ScoreClientFingerprint evaluates TLS/HTTP2/User-Agent coherence and returns an anomaly risk score (0..100) and reasons.
func ScoreClientFingerprint(fp ClientFingerprint) (int, []string) {
	score := 0
	var reasons []string
	uaLower := strings.ToLower(strings.TrimSpace(fp.UserAgent))

	for _, scanner := range []string{"sqlmap", "nikto", "nuclei", "masscan", "zgrab", "dirbuster", "acunetix"} {
		if strings.Contains(uaLower, scanner) {
			score += 60
			reasons = append(reasons, "scanner_ua:"+scanner)
		}
	}

	// Browser UA claiming Chrome/Firefox/Safari while using obsolete TLS (< 0x0303 / TLS 1.2) or zero extensions
	isBrowserUA := strings.Contains(uaLower, "mozilla/5.0") &&
		(strings.Contains(uaLower, "chrome/") || strings.Contains(uaLower, "firefox/") || strings.Contains(uaLower, "safari/"))

	if isBrowserUA {
		if fp.TLSVersion != 0 && fp.TLSVersion < 0x0303 {
			score += 35
			reasons = append(reasons, "browser_ua_legacy_tls")
		}
		if len(fp.CipherSuites) > 0 && len(fp.Extensions) == 0 {
			score += 30
			reasons = append(reasons, "browser_ua_missing_tls_extensions")
		}
		if strings.TrimSpace(fp.AcceptLanguage) == "" {
			score += 20
			reasons = append(reasons, "browser_ua_missing_accept_language")
		}
	}
	return score, reasons
}

// ============================================================================
// 4. Behavioural Bot/Anomaly Shield, Sharded Cost Admission & Token-Bucket Tarpit
// ============================================================================

const (
	numIPBucketShards        = 32
	defaultMaxTrackedWAFIPs  = 16384
	ipBucketIdleSweepHorizon = 2 * time.Minute
)

// EndpointCostRule assigns proportional token-bucket cost to expensive HTTP routes (e.g. GraphQL, search, exports).
type EndpointCostRule struct {
	Method          string  `json:"method,omitempty"` // Empty matches all methods.
	PathPrefix      string  `json:"path_prefix"`
	BaseCost        float64 `json:"base_cost"`
	PerKilobyteCost float64 `json:"per_kilobyte_cost,omitempty"`
}

// EstimatePacketCost computes the token-bucket admission cost (>= 1.0) of pkt against rules.
func EstimatePacketCost(pkt RequestPacket, rules []EndpointCostRule) float64 {
	cost := 1.0
	for _, r := range rules {
		if r.Method != "" && !strings.EqualFold(r.Method, pkt.Method) {
			continue
		}
		if r.PathPrefix != "" && !strings.HasPrefix(pkt.Path, r.PathPrefix) {
			continue
		}
		cand := r.BaseCost
		if cand < 1.0 {
			cand = 1.0
		}
		if r.PerKilobyteCost > 0 && len(pkt.Body) > 0 {
			cand += (float64(len(pkt.Body)) / 1024.0) * r.PerKilobyteCost
		}
		if cand > cost {
			cost = cand
		}
	}
	return cost
}

// ShieldOptions configures the L7 WAF, Sharded Cost-Weighted Admission & Behavioural Anomaly Shield.
type ShieldOptions struct {
	BlockScoreThreshold     int
	TarpitScoreThreshold    int
	ChallengeScoreThreshold int
	RateBucketCapacity      float64
	RateRefillPerSecond     float64
	MaxTarpitDelay          time.Duration
	MaxTrackedIPs           int
	RejectOnCostExhausted   bool // When true, returns VerdictRateLimited / HTTP 429 on cost token exhaustion.
	CostRules               []EndpointCostRule
	CostEstimator           func(*http.Request) float64
}

func (o ShieldOptions) withDefaults() ShieldOptions {
	if o.BlockScoreThreshold <= 0 {
		o.BlockScoreThreshold = 50
	}
	if o.TarpitScoreThreshold <= 0 {
		o.TarpitScoreThreshold = 30
	}
	if o.ChallengeScoreThreshold <= 0 {
		o.ChallengeScoreThreshold = 20
	}
	if o.RateBucketCapacity <= 0 {
		o.RateBucketCapacity = 30
	}
	if o.RateRefillPerSecond <= 0 {
		o.RateRefillPerSecond = 10
	}
	if o.MaxTarpitDelay <= 0 {
		o.MaxTarpitDelay = 25 * time.Millisecond
	}
	if o.MaxTrackedIPs <= 0 {
		o.MaxTrackedIPs = defaultMaxTrackedWAFIPs
	}
	return o
}

// AttackTelemetryEvent captures an inspected threat or tarpit action for /_rawgo/inspector.
type AttackTelemetryEvent struct {
	EventID        string         `json:"event_id"`
	ClientIP       string         `json:"client_ip"`
	Method         string         `json:"method"`
	Path           string         `json:"path"`
	Verdict        Verdict        `json:"verdict"`
	AnomalyScore   int            `json:"anomaly_score"`
	RequestCost    float64        `json:"request_cost,omitempty"`
	RetryAfterSec  int            `json:"retry_after_sec,omitempty"`
	TarpitDelay    time.Duration  `json:"tarpit_delay"`
	JA3Digest      string         `json:"ja3_digest,omitempty"`
	Findings       []TaintFinding `json:"findings,omitempty"`
	BPFMatched     []string       `json:"bpf_matched,omitempty"`
	BotReasons     []string       `json:"bot_reasons,omitempty"`
	InspectedAtUTC time.Time      `json:"inspected_at_utc"`
}

type ipBucket struct {
	tokens     float64
	lastRefill time.Time
	strikes    int
}

type shardedIPBucketPool struct {
	capacity   float64
	refillRate float64
	maxPerShard int
	shards     [numIPBucketShards]ipBucketShard
}

type ipBucketShard struct {
	mu      sync.Mutex
	buckets map[string]*ipBucket
}

func newShardedIPBucketPool(capacity, refillRate float64, maxTotalIPs int) *shardedIPBucketPool {
	if capacity <= 0 {
		capacity = 30
	}
	if refillRate <= 0 {
		refillRate = 10
	}
	perShard := maxTotalIPs / numIPBucketShards
	if perShard < 32 {
		perShard = 32
	}
	p := &shardedIPBucketPool{
		capacity:    capacity,
		refillRate:  refillRate,
		maxPerShard: perShard,
	}
	for i := range p.shards {
		p.shards[i].buckets = make(map[string]*ipBucket)
	}
	return p
}

func fnvShardIndex(ip string) uint32 {
	h := uint32(2166136261)
	for i := 0; i < len(ip); i++ {
		h ^= uint32(ip[i])
		h *= 16777619
	}
	return h & (numIPBucketShards - 1)
}

func (p *shardedIPBucketPool) consume(ip string, cost float64, now time.Time, strikeOnPenalty bool) (allowed bool, strikes int, retryAfterSec int) {
	if cost <= 0 {
		cost = 1.0
	}
	if cost > p.capacity {
		cost = p.capacity
	}
	sh := &p.shards[fnvShardIndex(ip)]
	sh.mu.Lock()
	defer sh.mu.Unlock()

	b := sh.buckets[ip]
	if b == nil {
		if len(sh.buckets) >= p.maxPerShard {
			var oldestKey string
			var oldestTime time.Time
			swept := 0
			for k, cand := range sh.buckets {
				if now.Sub(cand.lastRefill) > ipBucketIdleSweepHorizon {
					delete(sh.buckets, k)
					swept++
					continue
				}
				if oldestKey == "" || cand.lastRefill.Before(oldestTime) {
					oldestKey = k
					oldestTime = cand.lastRefill
				}
			}
			if swept == 0 && oldestKey != "" && len(sh.buckets) >= p.maxPerShard {
				delete(sh.buckets, oldestKey)
			}
		}
		b = &ipBucket{
			tokens:     p.capacity,
			lastRefill: now,
		}
		sh.buckets[ip] = b
	}

	elapsed := now.Sub(b.lastRefill).Seconds()
	if elapsed > 0 {
		b.tokens += elapsed * p.refillRate
		if b.tokens > p.capacity {
			b.tokens = p.capacity
		}
		b.lastRefill = now
	}

	if b.tokens >= cost {
		b.tokens -= cost
		if strikeOnPenalty {
			b.strikes++
		}
		return true, b.strikes, 0
	}

	b.strikes++
	deficit := cost - b.tokens
	waitSec := int(math.Ceil(deficit / p.refillRate))
	if waitSec < 1 {
		waitSec = 1
	}
	return false, b.strikes, waitSec
}

func (p *shardedIPBucketPool) trackedCount() int {
	total := 0
	for i := range p.shards {
		p.shards[i].mu.Lock()
		total += len(p.shards[i].buckets)
		p.shards[i].mu.Unlock()
	}
	return total
}

// Shield is a concurrency-safe L7 WAF, lock-free BPF packet filter VM host, JA3 scorer, and sharded cost-weighted tarpit.
type Shield struct {
	opts       ShieldOptions
	bpfMu      sync.Mutex
	bpfSnap    atomic.Pointer[[]BPFProgram]
	bucketPool *shardedIPBucketPool

	evMu   sync.Mutex
	events []AttackTelemetryEvent
	seq    atomic.Uint64
}

// NewShield creates a configured WAF & Behavioural Anomaly Shield with zero background goroutines.
func NewShield(opts ShieldOptions) *Shield {
	cfg := opts.withDefaults()
	s := &Shield{
		opts:       cfg,
		bucketPool: newShardedIPBucketPool(cfg.RateBucketCapacity, cfg.RateRefillPerSecond, cfg.MaxTrackedIPs),
	}
	empty := []BPFProgram{}
	s.bpfSnap.Store(&empty)
	return s
}

// RegisterBPFProgram atomically appends a compiled BPF filter program to the lock-free snapshot.
func (s *Shield) RegisterBPFProgram(prog BPFProgram) {
	s.bpfMu.Lock()
	defer s.bpfMu.Unlock()
	prev := s.bpfSnap.Load()
	next := make([]BPFProgram, 0, len(*prev)+1)
	next = append(next, *prev...)
	next = append(next, prog)
	s.bpfSnap.Store(&next)
}

// TrackedIPCount returns the current total number of active client IPs tracked across all 32 shards.
func (s *Shield) TrackedIPCount() int {
	if s == nil || s.bucketPool == nil {
		return 0
	}
	return s.bucketPool.trackedCount()
}

// Inspect evaluates a RequestPacket + optional ClientFingerprint with default cost (or CostRules).
func (s *Shield) Inspect(pkt RequestPacket, fp *ClientFingerprint) AttackTelemetryEvent {
	return s.InspectWithCost(pkt, fp, EstimatePacketCost(pkt, s.opts.CostRules))
}

// InspectWithCost evaluates pkt + optional ClientFingerprint while deducting cost tokens from the sharded IP bucket.
func (s *Shield) InspectWithCost(pkt RequestPacket, fp *ClientFingerprint, cost float64) AttackTelemetryEvent {
	now := time.Now().UTC()
	if strings.TrimSpace(pkt.ClientIP) == "" {
		pkt.ClientIP = "127.0.0.1"
	}
	if cost < 1.0 {
		cost = 1.0
	}

	totalScore := 0
	var forcedVerdict Verdict
	var bpfMatched []string

	if progsPtr := s.bpfSnap.Load(); progsPtr != nil {
		for _, prog := range *progsPtr {
			res := prog.Execute(pkt)
			totalScore += res.AddedScore
			bpfMatched = append(bpfMatched, res.MatchedRules...)
			if res.Verdict == VerdictBlock {
				forcedVerdict = VerdictBlock
			} else if res.Verdict == VerdictTarpit && forcedVerdict == "" {
				forcedVerdict = VerdictTarpit
			}
		}
	}

	findings := AnalyzeTaint(pkt)
	for _, f := range findings {
		totalScore += f.Score
	}

	var ja3Digest string
	var botReasons []string
	if fp != nil {
		ja3Digest = fp.Digest()
		fpScore, reasons := ScoreClientFingerprint(*fp)
		totalScore += fpScore
		botReasons = append(botReasons, reasons...)
	} else {
		var ciphers []uint16
		if pkt.CipherSuite != 0 {
			ciphers = []uint16{pkt.CipherSuite}
		}
		autoFP := ClientFingerprint{
			TLSVersion:     pkt.TLSVersion,
			CipherSuites:   ciphers,
			UserAgent:      firstHeaderCI(pkt.Headers, "User-Agent"),
			AcceptLanguage: firstHeaderCI(pkt.Headers, "Accept-Language"),
		}
		fpScore, reasons := ScoreClientFingerprint(autoFP)
		totalScore += fpScore
		botReasons = append(botReasons, reasons...)
	}

	preBucketPenalty := totalScore >= s.opts.TarpitScoreThreshold
	hasTokens, strikes, retryAfter := s.bucketPool.consume(pkt.ClientIP, cost, now, preBucketPenalty)
	if !hasTokens {
		totalScore += 30
		botReasons = append(botReasons, "token_bucket_exhausted")
		if s.opts.RejectOnCostExhausted && forcedVerdict == "" && totalScore < s.opts.BlockScoreThreshold {
			forcedVerdict = VerdictRateLimited
		}
	}
	seq := s.seq.Add(1)

	verdict := forcedVerdict
	if verdict == "" {
		switch {
		case totalScore >= s.opts.BlockScoreThreshold:
			verdict = VerdictBlock
		case totalScore >= s.opts.TarpitScoreThreshold:
			verdict = VerdictTarpit
		case totalScore >= s.opts.ChallengeScoreThreshold:
			verdict = VerdictChallenge
		default:
			verdict = VerdictAllow
		}
	}

	var tarpitDelay time.Duration
	if verdict == VerdictTarpit {
		tarpitDelay = time.Duration(strikes) * 5 * time.Millisecond
		if tarpitDelay > s.opts.MaxTarpitDelay {
			tarpitDelay = s.opts.MaxTarpitDelay
		}
	}

	ev := AttackTelemetryEvent{
		EventID:        fmt.Sprintf("waf-%d", seq),
		ClientIP:       pkt.ClientIP,
		Method:         pkt.Method,
		Path:           pkt.Path,
		Verdict:        verdict,
		AnomalyScore:   totalScore,
		RequestCost:    cost,
		RetryAfterSec:  retryAfter,
		TarpitDelay:    tarpitDelay,
		JA3Digest:      ja3Digest,
		Findings:       findings,
		BPFMatched:     bpfMatched,
		BotReasons:     botReasons,
		InspectedAtUTC: now,
	}

	if verdict != VerdictAllow || totalScore > 0 {
		s.evMu.Lock()
		s.events = append(s.events, ev)
		if len(s.events) > 512 {
			s.events = s.events[len(s.events)-512:]
		}
		s.evMu.Unlock()
	}
	return ev
}

// RecentAttackEvents returns a copy of recorded attack telemetry events.
func (s *Shield) RecentAttackEvents() []AttackTelemetryEvent {
	s.evMu.Lock()
	defer s.evMu.Unlock()
	return slices.Clone(s.events)
}

// Middleware wraps an http.Handler with L7 WAF inspection, non-truncating body replay,
// context-cancellable tarpit throttling, 429 cost admission, and 403 block enforcement.
func (s *Shield) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		clientIP := r.RemoteAddr
		if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil && host != "" {
			clientIP = host
		}
		var bodyStr string
		if r.Body != nil && r.ContentLength != 0 {
			peek, _ := io.ReadAll(io.LimitReader(r.Body, 64*1024))
			bodyStr = string(peek)
			r.Body = wafPeekReadCloser{
				Reader: io.MultiReader(bytes.NewReader(peek), r.Body),
				orig:   r.Body,
			}
		}
		pkt := RequestPacket{
			ClientIP: clientIP,
			Method:   r.Method,
			Path:     r.URL.Path,
			RawQuery: r.URL.RawQuery,
			Headers:  r.Header,
			Body:     bodyStr,
		}
		cost := EstimatePacketCost(pkt, s.opts.CostRules)
		if s.opts.CostEstimator != nil {
			if custom := s.opts.CostEstimator(r); custom > cost {
				cost = custom
			}
		}
		ev := s.InspectWithCost(pkt, nil, cost)
		w.Header().Set("X-RawGo-WAF-Verdict", string(ev.Verdict))
		w.Header().Set("X-RawGo-WAF-Score", strconv.Itoa(ev.AnomalyScore))

		if ev.TarpitDelay > 0 {
			timer := time.NewTimer(ev.TarpitDelay)
			select {
			case <-timer.C:
			case <-r.Context().Done():
				timer.Stop()
				return
			}
		}
		if ev.Verdict == VerdictRateLimited {
			retryAfter := ev.RetryAfterSec
			if retryAfter < 1 {
				retryAfter = 1
			}
			w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = fmt.Fprintf(w, `{"error":"request rate/cost budget exceeded","event_id":%q,"cost":%.2f,"retry_after_sec":%d}`, ev.EventID, ev.RequestCost, retryAfter)
			return
		}
		if ev.Verdict == VerdictBlock {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusForbidden)
			_, _ = fmt.Fprintf(w, `{"error":"request blocked by RawGo WAF","event_id":%q,"score":%d}`, ev.EventID, ev.AnomalyScore)
			return
		}
		next.ServeHTTP(w, r)
	})
}
