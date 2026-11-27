package proxy

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io"
	"math"
	"math/bits"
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

// ============================================================================
// 1. Google Maglev O(1) Consistent-Hashing Lookup Table (Eisenbud et al. 2016)
// ============================================================================

// DefaultMaglevTableSize is the default prime lookup table size M (65537) from
// Google's Maglev paper (Eisenbud et al., NSDI 2016).
const DefaultMaglevTableSize = 65537

const (
	maglevEmptySlot  uint16 = 0xFFFF
	maglevMaxHosts          = int(maglevEmptySlot) // 65535 maximum distinct backends in uint16 table
	maglevOffsetSeed uint64 = 0x243f6a8885a308d3
	maglevSkipSeed   uint64 = 0x13198a2e03707344
	maglevLookupSeed uint64 = 0xa4093822299f31d0

	maglevPrime1 uint64 = 0x9e3779b185ebca87
	maglevPrime2 uint64 = 0xc2b2ae3d27d4eb4f
	maglevPrime3 uint64 = 0x165667b19e3779f9
	maglevPrime4 uint64 = 0x85ebca77c2b2ae63
	maglevPrime5 uint64 = 0x27d4eb2f165667c5
)

// MaglevBackend specifies a backend identifier and relative weight for Maglev table generation.
type MaglevBackend struct {
	ID     string `json:"id"`
	Weight int    `json:"weight"`
}

// MaglevTable is an immutable, lock-free O(1) consistent-hashing lookup table
// implementing Eisenbud et al. (NSDI 2016) over a prime slot count M.
type MaglevTable struct {
	m        uint64
	backends []string
	entry    []uint16
}

// BuildMaglevTable constructs a Maglev O(1) lookup table of prime size tableSize
// (defaulting to DefaultMaglevTableSize = 65537 when tableSize <= 0) across backends.
//
// Each backend generates an independent permutation via:
//
//	offset = h1(backendID) % M
//	skip   = (h2(backendID) % (M - 1)) + 1
//
// Slots are populated into entry ([]uint16) via smooth weighted round-robin turns
// (reducing to exact unweighted Eisenbud et al. round-robin when weights are equal).
func BuildMaglevTable(backends []MaglevBackend, tableSize int) (*MaglevTable, error) {
	if tableSize == 0 {
		tableSize = DefaultMaglevTableSize
	}
	if tableSize < 3 || !isMaglevPrime(tableSize) {
		return nil, newError(
			CodeInvalidConfig,
			ErrInvalidConfig,
			fmt.Sprintf("maglev table size %d must be a prime integer >= 3", tableSize),
		)
	}

	if len(backends) == 0 {
		return &MaglevTable{m: uint64(tableSize)}, nil
	}

	// Canonicalize and deduplicate backends by ID so ordering changes in input slices
	// never cause spurious slot remapping.
	norm := make([]MaglevBackend, 0, len(backends))
	seen := make(map[string]int, len(backends))
	for _, b := range backends {
		id := strings.TrimSpace(b.ID)
		if id == "" {
			return nil, newError(CodeInvalidConfig, ErrInvalidConfig, "maglev backend ID must not be empty")
		}
		w := b.Weight
		if w <= 0 {
			w = 1
		}
		if idx, dup := seen[id]; dup {
			norm[idx].Weight = w
			continue
		}
		seen[id] = len(norm)
		norm = append(norm, MaglevBackend{ID: id, Weight: w})
	}

	slices.SortFunc(norm, func(a, b MaglevBackend) int {
		return cmp.Compare(a.ID, b.ID)
	})

	n := len(norm)
	if n > tableSize {
		return nil, newError(
			CodeInvalidConfig,
			ErrInvalidConfig,
			fmt.Sprintf("maglev backend count %d exceeds table size %d", n, tableSize),
		)
	}
	if n > maglevMaxHosts {
		return nil, newError(
			CodeInvalidConfig,
			ErrInvalidConfig,
			fmt.Sprintf("maglev backend count %d exceeds uint16 index limit (%d)", n, maglevMaxHosts),
		)
	}

	m := uint64(tableSize)
	ids := make([]string, n)
	curSlot := make([]uint64, n)
	skip := make([]uint64, n)
	weights := make([]int, n)
	maxWeight := 1
	equalWeights := true

	for i, b := range norm {
		ids[i] = b.ID
		h1 := maglevHash64(b.ID, maglevOffsetSeed)
		h2 := maglevHash64(b.ID, maglevSkipSeed)
		curSlot[i] = h1 % m
		skip[i] = (h2 % (m - 1)) + 1
		weights[i] = b.Weight
		if b.Weight > maxWeight {
			maxWeight = b.Weight
		}
		if i > 0 && b.Weight != weights[0] {
			equalWeights = false
		}
	}

	entry := make([]uint16, tableSize)
	for i := range entry {
		entry[i] = maglevEmptySlot
	}

	filled := 0
	if equalWeights {
		for {
			for i := 0; i < n; i++ {
				c := curSlot[i]
				s := skip[i]
				for entry[c] != maglevEmptySlot {
					c += s
					if c >= m {
						c -= m
					}
				}
				entry[c] = uint16(i)
				c += s
				if c >= m {
					c -= m
				}
				curSlot[i] = c
				filled++
				if filled == tableSize {
					return &MaglevTable{
						m:        m,
						backends: ids,
						entry:    entry,
					}, nil
				}
			}
		}
	}

	// Weighted round-robin population proportional to Backend.Weight
	cw := make([]int, n)
	for {
		for i := 0; i < n; i++ {
			cw[i] += weights[i]
			if cw[i] < maxWeight {
				continue
			}
			cw[i] -= maxWeight

			c := curSlot[i]
			s := skip[i]
			for entry[c] != maglevEmptySlot {
				c += s
				if c >= m {
					c -= m
				}
			}
			entry[c] = uint16(i)
			c += s
			if c >= m {
				c -= m
			}
			curSlot[i] = c
			filled++
			if filled == tableSize {
				return &MaglevTable{
					m:        m,
					backends: ids,
					entry:    entry,
				}, nil
			}
		}
	}
}

// BuildMaglevTableFromIDs constructs an unweighted MaglevTable from backend IDs.
func BuildMaglevTableFromIDs(backendIDs []string, tableSize int) (*MaglevTable, error) {
	items := make([]MaglevBackend, len(backendIDs))
	for i, id := range backendIDs {
		items[i] = MaglevBackend{ID: id, Weight: 1}
	}
	return BuildMaglevTable(items, tableSize)
}

// Lookup resolves key in O(1) time with zero heap allocations.
func (t *MaglevTable) Lookup(key string) (backendID string, ok bool) {
	if t == nil || len(t.entry) == 0 || len(t.backends) == 0 {
		return "", false
	}
	slot := maglevHash64(key, maglevLookupSeed) % t.m
	idx := t.entry[slot]
	return t.backends[idx], true
}

func (t *MaglevTable) lookupIndex(key string) (uint16, bool) {
	if t == nil || len(t.entry) == 0 || len(t.backends) == 0 {
		return 0, false
	}
	slot := maglevHash64(key, maglevLookupSeed) % t.m
	return t.entry[slot], true
}

// TableSize returns the prime lookup table size M.
func (t *MaglevTable) TableSize() int {
	if t == nil {
		return 0
	}
	return int(t.m)
}

// Backends returns a defensive copy of the canonical backend IDs in the table.
func (t *MaglevTable) Backends() []string {
	if t == nil || len(t.backends) == 0 {
		return nil
	}
	out := make([]string, len(t.backends))
	copy(out, t.backends)
	return out
}

// Entries returns a defensive copy of the underlying uint16 slot-to-backend-index table.
func (t *MaglevTable) Entries() []uint16 {
	if t == nil || len(t.entry) == 0 {
		return nil
	}
	out := make([]uint16, len(t.entry))
	copy(out, t.entry)
	return out
}

// SlotDistribution returns the exact slot count assigned to each backend ID across M slots.
func (t *MaglevTable) SlotDistribution() map[string]int {
	if t == nil || len(t.entry) == 0 {
		return nil
	}
	dist := make(map[string]int, len(t.backends))
	for _, id := range t.backends {
		dist[id] = 0
	}
	for _, idx := range t.entry {
		if int(idx) < len(t.backends) {
			dist[t.backends[idx]]++
		}
	}
	return dist
}

// maglevHash64 computes a zero-allocation 64-bit avalanche hash over string s with seed.
// Using safe 8-byte slice bounds hints allows Go's SSA compiler to combine loads into
// single 64-bit word reads without unsafe pointers or heap allocations.
func maglevHash64(s string, seed uint64) uint64 {
	n := len(s)
	h := seed + maglevPrime5 + uint64(n)
	i := 0
	for ; i+8 <= n; i += 8 {
		sub := s[i : i+8]
		k := uint64(sub[0]) | uint64(sub[1])<<8 | uint64(sub[2])<<16 | uint64(sub[3])<<24 |
			uint64(sub[4])<<32 | uint64(sub[5])<<40 | uint64(sub[6])<<48 | uint64(sub[7])<<56
		k *= maglevPrime2
		k = bits.RotateLeft64(k, 31)
		k *= maglevPrime1
		h ^= k
		h = bits.RotateLeft64(h, 27)*maglevPrime1 + maglevPrime4
	}
	for ; i < n; i++ {
		h ^= uint64(s[i]) * maglevPrime5
		h = bits.RotateLeft64(h, 11) * maglevPrime1
	}
	h ^= h >> 33
	h *= maglevPrime2
	h ^= h >> 29
	h *= maglevPrime3
	h ^= h >> 32
	return h
}

func isMaglevPrime(n int) bool {
	if n < 2 {
		return false
	}
	if n == 2 || n == 3 {
		return true
	}
	if n%2 == 0 || n%3 == 0 {
		return false
	}
	for d := 5; d*d <= n; d += 6 {
		if n%d == 0 || n%(d+2) == 0 {
			return false
		}
	}
	return true
}

// ============================================================================
// Pool Integration for BalanceMaglev
// ============================================================================

type maglevPoolSnapshot struct {
	sig        uint64
	count      int
	table      *MaglevTable
	byTableIdx []*backend
}

func computeEligibleMaglevSig(eligible []*backend) uint64 {
	h := uint64(0xcbf29ce484222325)
	for _, b := range eligible {
		h ^= maglevHash64(b.id, uint64(b.weight.Load()))
		h *= 0x100000001b3
	}
	return h
}

func (bp *backendPool) ensureMaglevSnapshot(eligible []*backend) *maglevPoolSnapshot {
	if len(eligible) == 0 {
		return nil
	}
	sig := computeEligibleMaglevSig(eligible)
	if cur := bp.maglevSnap.Load(); cur != nil && cur.sig == sig && cur.count == len(eligible) {
		return cur
	}

	bp.maglevBuildMu.Lock()
	defer bp.maglevBuildMu.Unlock()

	if cur := bp.maglevSnap.Load(); cur != nil && cur.sig == sig && cur.count == len(eligible) {
		return cur
	}

	mBackends := make([]MaglevBackend, len(eligible))
	byID := make(map[string]*backend, len(eligible))
	for i, b := range eligible {
		w := int(b.weight.Load())
		if w <= 0 {
			w = 1
		}
		mBackends[i] = MaglevBackend{ID: b.id, Weight: w}
		byID[b.id] = b
	}

	tblSize := bp.cfg.MaglevTableSize
	if tblSize <= 0 {
		tblSize = DefaultMaglevTableSize
	}
	tbl, err := BuildMaglevTable(mBackends, tblSize)
	if err != nil {
		return nil
	}

	byIdx := make([]*backend, len(tbl.backends))
	for i, id := range tbl.backends {
		byIdx[i] = byID[id]
	}

	snap := &maglevPoolSnapshot{
		sig:        sig,
		count:      len(eligible),
		table:      tbl,
		byTableIdx: byIdx,
	}
	bp.maglevSnap.Store(snap)
	return snap
}

func (bp *backendPool) selectMaglevAndAdmit(
	r *http.Request,
	clientIP string,
	cancel context.CancelCauseFunc,
	eligible []*backend,
	allowUnhealthy bool,
) *admissionLease {
	key := bp.extractMaglevKey(r, clientIP)
	snap := bp.ensureMaglevSnapshot(eligible)
	if snap != nil && snap.table != nil {
		if bIdx, ok := snap.table.lookupIndex(key); ok && int(bIdx) < len(snap.byTableIdx) {
			if primary := snap.byTableIdx[bIdx]; primary != nil {
				if lease, admitted := primary.tryAdmit(allowUnhealthy, cancel, allowUnhealthy); admitted {
					return lease
				}
			}
		}
	}

	// Fallback if primary hit MaxInFlight concurrently
	n := uint64(len(eligible))
	startIdx := maglevHash64(key, maglevLookupSeed) % n
	for i := uint64(0); i < n; i++ {
		cand := eligible[(startIdx+i)%n]
		if lease, ok := cand.tryAdmit(allowUnhealthy, cancel, allowUnhealthy); ok {
			return lease
		}
	}
	return nil
}

func (bp *backendPool) extractMaglevKey(r *http.Request, clientIP string) string {
	if r != nil {
		if bp.cfg.HashKeyHeader != "" {
			if v := strings.TrimSpace(r.Header.Get(bp.cfg.HashKeyHeader)); v != "" {
				return v
			}
		}
		if bp.cfg.HashKeyCookie != "" {
			if v := extractCookieValueZeroAlloc(r.Header, bp.cfg.HashKeyCookie); v != "" {
				return v
			}
		}
		if bp.cfg.AffinityHeader != "" {
			if v := strings.TrimSpace(r.Header.Get(bp.cfg.AffinityHeader)); v != "" {
				return v
			}
		}
		if bp.cfg.AffinityCookie != "" {
			if v := extractCookieValueZeroAlloc(r.Header, bp.cfg.AffinityCookie); v != "" {
				return v
			}
		}
		if bp.cfg.AffinityQueryParam != "" && r.URL != nil && r.URL.RawQuery != "" {
			if v := strings.TrimSpace(r.URL.Query().Get(bp.cfg.AffinityQueryParam)); v != "" {
				return v
			}
		}
	}
	if clientIP != "" {
		return clientIP
	}
	if r != nil {
		return extractRemoteIP(r.RemoteAddr)
	}
	return ""
}

func extractCookieValueZeroAlloc(hdr http.Header, cookieName string) string {
	if len(hdr) == 0 || cookieName == "" {
		return ""
	}
	lines := hdr["Cookie"]
	for _, line := range lines {
		rest := line
		for len(rest) > 0 {
			var part string
			if semi := strings.IndexByte(rest, ';'); semi >= 0 {
				part = rest[:semi]
				rest = rest[semi+1:]
			} else {
				part = rest
				rest = ""
			}
			part = strings.TrimSpace(part)
			eq := strings.IndexByte(part, '=')
			if eq <= 0 {
				continue
			}
			if part[:eq] == cookieName {
				val := strings.TrimSpace(part[eq+1:])
				if len(val) >= 2 && val[0] == '"' && val[len(val)-1] == '"' {
					val = val[1 : len(val)-1]
				}
				if val != "" {
					return val
				}
			}
		}
	}
	return ""
}

// ============================================================================
// 2. Envoy-Style Statistical Passive Outlier Detection & Panic Protection
// ============================================================================

// OutlierDetectionConfig configures Envoy-style consecutive-5xx and statistical
// success-rate Z-score outlier ejection with MaxEjectionPercent panic protection.
type OutlierDetectionConfig struct {
	// Consecutive5xxThreshold is the number of consecutive 5xx (or <=0 transport error)
	// outcomes required for immediate ejection (default 5; <0 disables).
	Consecutive5xxThreshold int `json:"consecutive_5xx_threshold"`
	// SuccessRateMinHosts is the minimum number of non-ejected backends that must
	// reach SuccessRateRequestVolume before Z-score outlier ejection runs (default 5; <0 disables).
	SuccessRateMinHosts int `json:"success_rate_min_hosts"`
	// SuccessRateRequestVolume is the minimum rolling-window outcome count required
	// for a backend to participate in Z-score success-rate evaluation (default 20).
	SuccessRateRequestVolume int `json:"success_rate_request_volume"`
	// SuccessRateStdevFactor sets the Z-score threshold: a host is ejected when
	// rate < mean - SuccessRateStdevFactor * stdev (default 1.9).
	SuccessRateStdevFactor float64 `json:"success_rate_stdev_factor"`
	// BaseEjectionTime is the base penalty duration; the k-th ejection lasts
	// min(k * BaseEjectionTime, MaxEjectionTime) (default 30s).
	BaseEjectionTime time.Duration `json:"base_ejection_time"`
	// MaxEjectionTime caps the escalating ejection penalty duration (default 300s).
	MaxEjectionTime time.Duration `json:"max_ejection_time"`
	// MaxEjectionPercent bounds the maximum percentage (0..100) of known backends that
	// may be simultaneously ejected before panic-threshold protection blocks further ejections (default 50).
	MaxEjectionPercent int `json:"max_ejection_percent"`
	// RollingWindowSize sets the per-backend outcome ring buffer capacity (default max(100, 2*SuccessRateRequestVolume)).
	RollingWindowSize int `json:"rolling_window_size,omitempty"`
	// Now is an optional clock injection hook for deterministic tests (defaults to time.Now).
	Now func() time.Time `json:"-"`
}

// OutlierBackendStatus describes the live outlier-detection state of a single backend.
type OutlierBackendStatus struct {
	BackendID       string    `json:"backend_id"`
	Ejected         bool      `json:"ejected"`
	EjectionCount   int       `json:"ejection_count"`
	EjectedUntil    time.Time `json:"ejected_until,omitempty"`
	LastEjectReason string    `json:"last_eject_reason,omitempty"`
	Consecutive5xx  int       `json:"consecutive_5xx"`
	WindowSamples   int       `json:"window_samples"`
	SuccessRate     float64   `json:"success_rate"`
}

// OutlierDetectorSnapshot summarizes current outlier detector metrics and per-backend statuses.
type OutlierDetectorSnapshot struct {
	TotalBackends          int                    `json:"total_backends"`
	CurrentlyEjected       int                    `json:"currently_ejected"`
	TotalEjections         uint64                 `json:"total_ejections"`
	Consecutive5xxEjects   uint64                 `json:"consecutive_5xx_ejections"`
	SuccessRateEjects      uint64                 `json:"success_rate_ejections"`
	PanicProtectedSkips    uint64                 `json:"panic_protected_skips"`
	AutoUnejections        uint64                 `json:"auto_unejections"`
	Backends               []OutlierBackendStatus `json:"backends"`
}

type outlierHostTracker struct {
	id              string
	ring            []uint8 // 1 = non-5xx success, 0 = 5xx/transport error
	ringIdx         int
	windowCount     int
	windowSuccesses int
	consecutive5xx  int
	ejected         bool
	ejectionCount   int
	ejectedUntil    time.Time
	lastReason      string
}

func (h *outlierHostTracker) record(isSuccess bool) {
	wSize := len(h.ring)
	if h.windowCount == wSize {
		if h.ring[h.ringIdx] == 1 {
			h.windowSuccesses--
		}
	} else {
		h.windowCount++
	}
	if isSuccess {
		h.ring[h.ringIdx] = 1
		h.windowSuccesses++
		h.consecutive5xx = 0
	} else {
		h.ring[h.ringIdx] = 0
		h.consecutive5xx++
	}
	h.ringIdx++
	if h.ringIdx >= wSize {
		h.ringIdx = 0
	}
}

func (h *outlierHostTracker) resetWindow() {
	clear(h.ring)
	h.ringIdx = 0
	h.windowCount = 0
	h.windowSuccesses = 0
	h.consecutive5xx = 0
}

func (h *outlierHostTracker) successRate() float64 {
	if h.windowCount == 0 {
		return 1.0
	}
	return float64(h.windowSuccesses) / float64(h.windowCount)
}

type outlierStatCandidate struct {
	host *outlierHostTracker
	rate float64
}

// OutlierDetector tracks per-backend rolling outcomes and enforces Envoy-style
// consecutive-5xx and statistical Z-score outlier ejection with panic-threshold protection.
type OutlierDetector struct {
	mu                       sync.Mutex
	consecutive5xxThreshold  int
	successRateMinHosts      int
	successRateRequestVolume int
	successRateStdevFactor   float64
	baseEjectionTime         time.Duration
	maxEjectionTime          time.Duration
	maxEjectionPercent       int
	windowSize               int
	nowFn                    func() time.Time

	hosts       map[string]*outlierHostTracker
	statScratch []outlierStatCandidate

	totalEjections       uint64
	consecutive5xxEjects uint64
	successRateEjects    uint64
	panicProtectedSkips  uint64
	autoUnejections      uint64
}

// NewOutlierDetector constructs a concurrency-safe OutlierDetector with normalized defaults
// and optionally pre-registers initialBackendIDs so total pool size is known immediately.
func NewOutlierDetector(cfg OutlierDetectionConfig, initialBackendIDs ...string) *OutlierDetector {
	c5xx := cfg.Consecutive5xxThreshold
	if c5xx == 0 {
		c5xx = 5
	}
	minHosts := cfg.SuccessRateMinHosts
	if minHosts == 0 {
		minHosts = 5
	}
	reqVol := cfg.SuccessRateRequestVolume
	if reqVol <= 0 {
		reqVol = 20
	}
	stdevFactor := cfg.SuccessRateStdevFactor
	if stdevFactor <= 0 {
		stdevFactor = 1.9
	}
	baseTime := cfg.BaseEjectionTime
	if baseTime <= 0 {
		baseTime = 30 * time.Second
	}
	maxTime := cfg.MaxEjectionTime
	if maxTime <= 0 {
		maxTime = 300 * time.Second
	}
	if maxTime < baseTime {
		maxTime = baseTime
	}
	maxPct := cfg.MaxEjectionPercent
	if maxPct <= 0 {
		maxPct = 50
	} else if maxPct > 100 {
		maxPct = 100
	}
	winSize := cfg.RollingWindowSize
	if winSize < reqVol {
		winSize = max(100, reqVol*2)
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	od := &OutlierDetector{
		consecutive5xxThreshold:  c5xx,
		successRateMinHosts:      minHosts,
		successRateRequestVolume: reqVol,
		successRateStdevFactor:   stdevFactor,
		baseEjectionTime:         baseTime,
		maxEjectionTime:          maxTime,
		maxEjectionPercent:       maxPct,
		windowSize:               winSize,
		nowFn:                    nowFn,
		hosts:                    make(map[string]*outlierHostTracker, len(initialBackendIDs)),
	}
	for _, id := range initialBackendIDs {
		trimmed := strings.TrimSpace(id)
		if trimmed != "" {
			od.getOrCreateHostLocked(trimmed)
		}
	}
	return od
}

func (od *OutlierDetector) getOrCreateHostLocked(id string) *outlierHostTracker {
	h, ok := od.hosts[id]
	if !ok {
		h = &outlierHostTracker{
			id:   id,
			ring: make([]uint8, od.windowSize),
		}
		od.hosts[id] = h
	}
	return h
}

func (od *OutlierDetector) sweepExpiredLocked(now time.Time) int {
	ejectedNow := 0
	for _, h := range od.hosts {
		if h.ejected {
			if !now.Before(h.ejectedUntil) {
				h.ejected = false
				h.ejectedUntil = time.Time{}
				h.resetWindow()
				od.autoUnejections++
			} else {
				ejectedNow++
			}
		}
	}
	return ejectedNow
}

func (od *OutlierDetector) canEjectMoreLocked(currentlyEjected int) bool {
	total := len(od.hosts)
	if total == 0 {
		return false
	}
	// Strict integer panic protection: (currentlyEjected + 1) / total <= maxEjectionPercent / 100
	return (currentlyEjected+1)*100 <= od.maxEjectionPercent*total
}

func (od *OutlierDetector) ejectHostLocked(h *outlierHostTracker, now time.Time, reason string, isStat bool) {
	h.ejectionCount++
	// Escalating penalty: k * BaseEjectionTime capped at MaxEjectionTime
	k := time.Duration(h.ejectionCount)
	penalty := k * od.baseEjectionTime
	if penalty <= 0 || penalty > od.maxEjectionTime {
		penalty = od.maxEjectionTime
	}
	h.ejected = true
	h.ejectedUntil = now.Add(penalty)
	h.lastReason = reason
	h.resetWindow()

	od.totalEjections++
	if isStat {
		od.successRateEjects++
	} else {
		od.consecutive5xxEjects++
	}
}

// RecordOutcome records an HTTP response status code (or <=0 for transport/timeout failure)
// for backendID, automatically unejects any backends whose penalty has expired, and runs
// consecutive-5xx and statistical Z-score outlier checks subject to MaxEjectionPercent panic protection.
// It returns true if backendID is currently ejected after recording the outcome.
func (od *OutlierDetector) RecordOutcome(backendID string, statusCode int) bool {
	id := strings.TrimSpace(backendID)
	if id == "" {
		return false
	}

	od.mu.Lock()
	defer od.mu.Unlock()

	now := od.nowFn()
	currentlyEjected := od.sweepExpiredLocked(now)
	h := od.getOrCreateHostLocked(id)

	isSuccess := statusCode > 0 && statusCode < 500
	h.record(isSuccess)

	// 1. Consecutive-5xx check
	if !h.ejected && od.consecutive5xxThreshold > 0 && h.consecutive5xx >= od.consecutive5xxThreshold {
		if od.canEjectMoreLocked(currentlyEjected) {
			od.ejectHostLocked(h, now, fmt.Sprintf("consecutive_5xx(%d)", h.consecutive5xx), false)
			currentlyEjected++
		} else {
			od.panicProtectedSkips++
		}
	}

	// 2. Statistical Z-score success-rate check across eligible volume hosts
	if od.successRateMinHosts > 0 {
		od.evaluateSuccessRateLocked(now, currentlyEjected)
	}

	return h.ejected
}

func (od *OutlierDetector) evaluateSuccessRateLocked(now time.Time, currentlyEjected int) {
	cands := od.statScratch[:0]
	var sum float64
	minRate := 2.0
	for _, h := range od.hosts {
		if h.ejected || h.windowCount < od.successRateRequestVolume {
			continue
		}
		r := h.successRate()
		if r < minRate {
			minRate = r
		}
		cands = append(cands, outlierStatCandidate{host: h, rate: r})
		sum += r
	}
	od.statScratch = cands
	if len(cands) < od.successRateMinHosts {
		return
	}

	mean := sum / float64(len(cands))
	var sqDiffSum float64
	for _, c := range cands {
		d := c.rate - mean
		sqDiffSum += d * d
	}
	// Population standard deviation matching Envoy's Outlier::Utility::successRateAccumulator
	stdev := math.Sqrt(sqDiffSum / float64(len(cands)))
	if stdev == 0 {
		return
	}
	threshold := mean - od.successRateStdevFactor*stdev
	if minRate >= threshold {
		return
	}

	// Sort candidates ascending by success rate (and deterministic ID tie-break)
	// so the worst outlier is always ejected first before hitting MaxEjectionPercent.
	slices.SortFunc(cands, func(a, b outlierStatCandidate) int {
		if c := cmp.Compare(a.rate, b.rate); c != 0 {
			return c
		}
		return cmp.Compare(a.host.id, b.host.id)
	})

	for _, c := range cands {
		if c.rate >= threshold {
			break
		}
		if od.canEjectMoreLocked(currentlyEjected) {
			reason := fmt.Sprintf("success_rate_zscore(rate=%.3f < threshold=%.3f, mean=%.3f, stdev=%.3f)",
				c.rate, threshold, mean, stdev)
			od.ejectHostLocked(c.host, now, reason, true)
			currentlyEjected++
		} else {
			od.panicProtectedSkips++
		}
	}
}

// Evaluate explicitly runs expired-penalty recovery and statistical Z-score outlier evaluation.
func (od *OutlierDetector) Evaluate() {
	od.mu.Lock()
	defer od.mu.Unlock()
	now := od.nowFn()
	currentlyEjected := od.sweepExpiredLocked(now)
	if od.successRateMinHosts > 0 {
		od.evaluateSuccessRateLocked(now, currentlyEjected)
	}
}

// IsEjected reports whether backendID is currently ejected (automatically clearing expired penalties).
func (od *OutlierDetector) IsEjected(backendID string) bool {
	id := strings.TrimSpace(backendID)
	if id == "" {
		return false
	}
	od.mu.Lock()
	defer od.mu.Unlock()

	now := od.nowFn()
	od.sweepExpiredLocked(now)
	h, ok := od.hosts[id]
	if !ok {
		return false
	}
	return h.ejected
}

// EjectedBackends returns the sorted IDs of all currently ejected backends.
func (od *OutlierDetector) EjectedBackends() []string {
	od.mu.Lock()
	defer od.mu.Unlock()

	now := od.nowFn()
	od.sweepExpiredLocked(now)
	var out []string
	for id, h := range od.hosts {
		if h.ejected {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out
}

// BackendStatus returns the current outlier tracking status for backendID.
func (od *OutlierDetector) BackendStatus(backendID string) (OutlierBackendStatus, bool) {
	od.mu.Lock()
	defer od.mu.Unlock()

	now := od.nowFn()
	od.sweepExpiredLocked(now)
	h, ok := od.hosts[strings.TrimSpace(backendID)]
	if !ok {
		return OutlierBackendStatus{}, false
	}
	return OutlierBackendStatus{
		BackendID:       h.id,
		Ejected:         h.ejected,
		EjectionCount:   h.ejectionCount,
		EjectedUntil:    h.ejectedUntil,
		LastEjectReason: h.lastReason,
		Consecutive5xx:  h.consecutive5xx,
		WindowSamples:   h.windowCount,
		SuccessRate:     h.successRate(),
	}, true
}

// Snapshot returns a point-in-time diagnostic view of all tracked backends and counters.
func (od *OutlierDetector) Snapshot() OutlierDetectorSnapshot {
	od.mu.Lock()
	defer od.mu.Unlock()

	now := od.nowFn()
	ejected := od.sweepExpiredLocked(now)
	statuses := make([]OutlierBackendStatus, 0, len(od.hosts))
	for _, h := range od.hosts {
		statuses = append(statuses, OutlierBackendStatus{
			BackendID:       h.id,
			Ejected:         h.ejected,
			EjectionCount:   h.ejectionCount,
			EjectedUntil:    h.ejectedUntil,
			LastEjectReason: h.lastReason,
			Consecutive5xx:  h.consecutive5xx,
			WindowSamples:   h.windowCount,
			SuccessRate:     h.successRate(),
		})
	}
	slices.SortFunc(statuses, func(a, b OutlierBackendStatus) int {
		return cmp.Compare(a.BackendID, b.BackendID)
	})
	return OutlierDetectorSnapshot{
		TotalBackends:        len(od.hosts),
		CurrentlyEjected:     ejected,
		TotalEjections:       od.totalEjections,
		Consecutive5xxEjects: od.consecutive5xxEjects,
		SuccessRateEjects:    od.successRateEjects,
		PanicProtectedSkips:  od.panicProtectedSkips,
		AutoUnejections:      od.autoUnejections,
		Backends:             statuses,
	}
}

// ============================================================================
// 3. Bounded Non-Blocking Shadow Traffic Mirror (ShadowMirror)
// ============================================================================

const (
	defaultShadowMaxBodyBytes  int64 = 64 * 1024 // 64 KiB
	defaultShadowQueueSize           = 256
	defaultShadowWorkers             = 4
	defaultShadowMirrorTimeout       = 2 * time.Second
)

// ShadowMirrorConfig configures basis-point sampled, fire-and-forget asynchronous
// shadow HTTP traffic mirroring onto a bounded worker pool.
type ShadowMirrorConfig struct {
	// TargetURL is the upstream shadow target URL (e.g. "http://shadow-canary:8080").
	TargetURL string `json:"target_url"`
	// SampleRateBps sets the sampling rate in basis points (0..10000; 10000 = 100%, 500 = 5%, 0 = disabled).
	SampleRateBps int `json:"sample_rate_bps"`
	// MaxBodyBytes bounds how many request body bytes are buffered for shadow replay (0 = default 64 KiB, <0 = omit body).
	// Primary request r.Body reads always receive the full uncorrupted body stream regardless of MaxBodyBytes.
	MaxBodyBytes int64 `json:"max_body_bytes"`
	// RedactCredentials strips sensitive headers (Cookie, Set-Cookie, Authorization, Proxy-Authorization, X-Api-Key) when true.
	RedactCredentials bool `json:"redact_credentials"`
	// QueueSize sets the bounded non-blocking job channel capacity (default 256).
	QueueSize int `json:"queue_size"`
	// Workers sets the bounded background worker concurrency (default 4).
	Workers int `json:"workers"`
	// MirrorTimeout sets the strict per-shadow-request deadline (default 2s).
	MirrorTimeout time.Duration `json:"mirror_timeout"`
	// Transport optionally supplies a custom http.RoundTripper (caller-owned; never closed on Shutdown).
	Transport http.RoundTripper `json:"-"`
	// DestinationPolicy optionally enforces SSRF/DNS-rebinding protections on owned shadow transports.
	DestinationPolicy *DestinationPolicy `json:"destination_policy,omitempty"`
	// OnShadowError is an optional diagnostic callback invoked when an async shadow request fails.
	OnShadowError func(err error) `json:"-"`
}

// ShadowMirrorSnapshot provides atomic telemetry counters for a ShadowMirror instance.
type ShadowMirrorSnapshot struct {
	EvaluatedCount     uint64 `json:"evaluated_count"`
	SampledCount       uint64 `json:"sampled_count"`
	EnqueuedCount      uint64 `json:"enqueued_count"`
	DispatchedCount    uint64 `json:"dispatched_count"`
	SucceededCount     uint64 `json:"succeeded_count"`
	FailedCount        uint64 `json:"failed_count"`
	DroppedFullCount   uint64 `json:"dropped_full_count"`
	TruncatedBodyCount uint64 `json:"truncated_body_count"`
}

type shadowJob struct {
	method    string
	path      string
	rawPath   string
	rawQuery  string
	host      string
	header    http.Header
	body      []byte
	truncated bool
}

// ShadowMirror performs bounded, non-blocking fire-and-forget HTTP traffic mirroring.
// Shadow upstream errors, panics, slow responses, or full queues never block or fail primary traffic.
type ShadowMirror struct {
	targetURL         *url.URL
	sampleRateBps     int
	maxBodyBytes      int64
	redactCredentials bool
	workers           int
	mirrorTimeout     time.Duration
	transport         http.RoundTripper
	ownedTransport    *http.Transport
	onShadowError     func(err error)

	sampleSeq        atomic.Uint64
	enqueueMu        sync.RWMutex
	closed           atomic.Bool
	startWorkersOnce sync.Once
	queue            chan shadowJob
	workerWg         sync.WaitGroup
	doneCh           chan struct{}
	drainCtx         context.Context
	drainCancel      context.CancelFunc

	evaluatedCount     atomic.Uint64
	sampledCount       atomic.Uint64
	enqueuedCount      atomic.Uint64
	dispatchedCount    atomic.Uint64
	succeededCount     atomic.Uint64
	failedCount        atomic.Uint64
	droppedFullCount   atomic.Uint64
	truncatedBodyCount atomic.Uint64
}

// NewShadowMirror validates cfg and constructs a bounded ShadowMirror.
// Worker goroutines start lazily on first sampled request (or explicit Start) and drain cleanly on Shutdown.
func NewShadowMirror(cfg ShadowMirrorConfig) (*ShadowMirror, error) {
	if cfg.SampleRateBps < 0 || cfg.SampleRateBps > 10000 {
		return nil, newError(
			CodeInvalidConfig,
			ErrInvalidConfig,
			fmt.Sprintf("shadow mirror sample_rate_bps %d must be in 0..10000", cfg.SampleRateBps),
		)
	}

	var dest *compiledDestinationPolicy
	if cfg.DestinationPolicy != nil {
		var err error
		dest, err = compileDestinationPolicy(*cfg.DestinationPolicy)
		if err != nil {
			return nil, err
		}
	}

	u, err := parseAndValidateBackendURL(cfg.TargetURL, dest)
	if err != nil {
		return nil, err
	}

	maxBody := cfg.MaxBodyBytes
	if maxBody == 0 {
		maxBody = defaultShadowMaxBodyBytes
	}
	qSize := cfg.QueueSize
	if qSize <= 0 {
		qSize = defaultShadowQueueSize
	}
	workers := cfg.Workers
	if workers <= 0 {
		workers = defaultShadowWorkers
	}
	timeout := cfg.MirrorTimeout
	if timeout <= 0 {
		timeout = defaultShadowMirrorTimeout
	}

	rt := cfg.Transport
	var ownedTr *http.Transport
	if rt == nil {
		host, portStr, splitErr := net.SplitHostPort(u.Host)
		port := 80
		if u.Scheme == "https" {
			port = 443
		}
		if splitErr == nil {
			host = strings.Trim(host, "[]")
			if pNum, pErr := strconv.Atoi(portStr); pErr == nil {
				port = pNum
			}
		} else {
			host = strings.Trim(u.Hostname(), "[]")
		}

		dialer := (&net.Dialer{
			Timeout:   min(timeout, 3*time.Second),
			KeepAlive: 30 * time.Second,
		}).DialContext
		if dest != nil {
			dialer = dest.safeDialContext(min(timeout, 3*time.Second), 30*time.Second, host, port)
		}
		ownedTr = &http.Transport{
			DialContext:           dialer,
			TLSHandshakeTimeout:   min(timeout, 3*time.Second),
			ResponseHeaderTimeout: timeout,
			IdleConnTimeout:       30 * time.Second,
			MaxIdleConns:          max(16, workers*2),
			MaxIdleConnsPerHost:   max(16, workers*2),
		}
		rt = ownedTr
	}

	drainCtx, drainCancel := context.WithCancel(context.Background())

	return &ShadowMirror{
		targetURL:         u,
		sampleRateBps:     cfg.SampleRateBps,
		maxBodyBytes:      maxBody,
		redactCredentials: cfg.RedactCredentials,
		workers:           workers,
		mirrorTimeout:     timeout,
		transport:         rt,
		ownedTransport:    ownedTr,
		onShadowError:     cfg.OnShadowError,
		queue:             make(chan shadowJob, qSize),
		doneCh:            make(chan struct{}),
		drainCtx:          drainCtx,
		drainCancel:       drainCancel,
	}, nil
}

// Start explicitly launches the bounded worker pool if not already started.
func (sm *ShadowMirror) Start() {
	if sm == nil || sm.closed.Load() {
		return
	}
	sm.ensureWorkersStarted()
}

func (sm *ShadowMirror) ensureWorkersStarted() {
	sm.startWorkersOnce.Do(func() {
		for i := 0; i < sm.workers; i++ {
			sm.workerWg.Add(1)
			go sm.runWorker()
		}
	})
}

// WrapHandler wraps primary handler next so sampled requests are asynchronously mirrored
// without blocking, delaying, or failing primary responses.
func (sm *ShadowMirror) WrapHandler(next http.Handler) http.Handler {
	if sm == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sm.MirrorRequest(r)
		next.ServeHTTP(w, r)
	})
}

func (sm *ShadowMirror) shouldSample() bool {
	if sm.sampleRateBps <= 0 {
		return false
	}
	if sm.sampleRateBps >= 10000 {
		return true
	}
	// Equidistributed Weyl sequence modulo 10000 (gcd(7919, 10000) == 1)
	seq := sm.sampleSeq.Add(1) - 1
	slot := (seq * 7919) % 10000
	return int(slot) < sm.sampleRateBps
}

// MirrorRequest evaluates basis-point sampling for r, safely buffers up to MaxBodyBytes
// while preserving r.Body for downstream primary reads, clones/redacts headers, and
// enqueues the shadow request non-blockingly.
func (sm *ShadowMirror) MirrorRequest(r *http.Request) bool {
	if sm == nil || r == nil || sm.closed.Load() {
		return false
	}
	sm.evaluatedCount.Add(1)
	if !sm.shouldSample() {
		return false
	}
	sm.sampledCount.Add(1)

	var shadowBody []byte
	var truncated bool

	if r.Body != nil && r.Body != http.NoBody && sm.maxBodyBytes > 0 {
		origBody := r.Body
		buf, readErr := io.ReadAll(io.LimitReader(origBody, sm.maxBodyBytes+1))
		if readErr != nil {
			// Restore any bytes already read followed by an error reader so primary sees exact stream
			r.Body = &prefixedReadCloser{
				Reader: io.MultiReader(bytes.NewReader(buf), errOnlyReader{err: readErr}),
				Closer: origBody,
			}
			return false
		}
		if int64(len(buf)) > sm.maxBodyBytes {
			truncated = true
			sm.truncatedBodyCount.Add(1)
			shadowBody = make([]byte, sm.maxBodyBytes)
			copy(shadowBody, buf[:sm.maxBodyBytes])
			// Stitch all pre-read bytes in front of remaining unread origBody for the primary handler
			r.Body = &prefixedReadCloser{
				Reader: io.MultiReader(bytes.NewReader(buf), origBody),
				Closer: origBody,
			}
		} else {
			shadowBody = buf
			replayCopy := buf
			r.Body = &prefixedReadCloser{
				Reader: bytes.NewReader(replayCopy),
				Closer: origBody,
			}
			r.GetBody = func() (io.ReadCloser, error) {
				return io.NopCloser(bytes.NewReader(replayCopy)), nil
			}
		}
	}

	hdrClone := cloneShadowHeaders(r.Header, sm.redactCredentials)
	hdrClone.Set("X-Shadow-Mirrored", "true")
	if truncated {
		hdrClone.Set("X-Shadow-Body-Truncated", "true")
	}

	var pathStr, rawPathStr, rawQueryStr string
	if r.URL != nil {
		pathStr = r.URL.Path
		rawPathStr = r.URL.RawPath
		rawQueryStr = r.URL.RawQuery
	}

	job := shadowJob{
		method:    r.Method,
		path:      pathStr,
		rawPath:   rawPathStr,
		rawQuery:  rawQueryStr,
		host:      r.Host,
		header:    hdrClone,
		body:      shadowBody,
		truncated: truncated,
	}

	sm.enqueueMu.RLock()
	if sm.closed.Load() {
		sm.enqueueMu.RUnlock()
		return false
	}
	sm.ensureWorkersStarted()
	var queued bool
	select {
	case sm.queue <- job:
		sm.enqueuedCount.Add(1)
		queued = true
	default:
		sm.droppedFullCount.Add(1)
	}
	sm.enqueueMu.RUnlock()
	return queued
}

func cloneShadowHeaders(src http.Header, redactCredentials bool) http.Header {
	dst := make(http.Header, len(src)+2)
	for k, vv := range src {
		if isHopByHopHeaderName(k) {
			continue
		}
		if redactCredentials && isShadowSensitiveHeader(k) {
			continue
		}
		cp := make([]string, len(vv))
		copy(cp, vv)
		dst[k] = cp
	}
	return dst
}

func isShadowSensitiveHeader(k string) bool {
	switch strings.ToLower(strings.TrimSpace(k)) {
	case "cookie", "set-cookie", "authorization", "proxy-authorization", "x-api-key", "x-auth-token":
		return true
	default:
		return false
	}
}

func (sm *ShadowMirror) runWorker() {
	defer sm.workerWg.Done()
	for job := range sm.queue {
		if sm.drainCtx.Err() != nil {
			continue
		}
		sm.dispatchJob(job)
	}
}

func (sm *ShadowMirror) dispatchJob(job shadowJob) {
	sm.dispatchedCount.Add(1)

	ctx, cancel := context.WithTimeout(sm.drainCtx, sm.mirrorTimeout)
	defer cancel()

	outURL := *sm.targetURL
	joinedPath, joinedRaw := joinBaseAndPath(outURL.Path, outURL.EscapedPath(), job.path, job.rawPath)
	outURL.Path = joinedPath
	outURL.RawPath = joinedRaw
	outURL.RawQuery = job.rawQuery

	var bodyReader io.Reader
	if len(job.body) > 0 {
		bodyReader = bytes.NewReader(job.body)
	}

	req, err := http.NewRequestWithContext(ctx, job.method, outURL.String(), bodyReader)
	if err != nil {
		sm.recordShadowFailure(err)
		return
	}
	req.Header = job.header
	req.ContentLength = int64(len(job.body))

	resp, err := sm.transport.RoundTrip(req)
	if err != nil {
		sm.recordShadowFailure(err)
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64*1024))
	_ = resp.Body.Close()

	if resp.StatusCode >= 500 {
		sm.recordShadowFailure(fmt.Errorf("shadow upstream returned HTTP %d", resp.StatusCode))
		return
	}
	sm.succeededCount.Add(1)
}

func (sm *ShadowMirror) recordShadowFailure(err error) {
	sm.failedCount.Add(1)
	if sm.onShadowError != nil {
		defer func() { _ = recover() }()
		sm.onShadowError(err)
	}
}

// DroppedFullCount returns the total number of sampled shadow requests dropped
// immediately without blocking because QueueSize was saturated.
func (sm *ShadowMirror) DroppedFullCount() uint64 {
	if sm == nil {
		return 0
	}
	return sm.droppedFullCount.Load()
}

// Snapshot returns a point-in-time copy of shadow traffic telemetry counters.
func (sm *ShadowMirror) Snapshot() ShadowMirrorSnapshot {
	if sm == nil {
		return ShadowMirrorSnapshot{}
	}
	return ShadowMirrorSnapshot{
		EvaluatedCount:     sm.evaluatedCount.Load(),
		SampledCount:       sm.sampledCount.Load(),
		EnqueuedCount:      sm.enqueuedCount.Load(),
		DispatchedCount:    sm.dispatchedCount.Load(),
		SucceededCount:     sm.succeededCount.Load(),
		FailedCount:        sm.failedCount.Load(),
		DroppedFullCount:   sm.droppedFullCount.Load(),
		TruncatedBodyCount: sm.truncatedBodyCount.Load(),
	}
}

// Shutdown stops accepting new shadow jobs, drains queued jobs up to ctx's deadline,
// cancels any lingering shadow requests if ctx expires, and closes owned idle connections.
func (sm *ShadowMirror) Shutdown(ctx context.Context) error {
	if sm == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	if sm.closed.CompareAndSwap(false, true) {
		sm.enqueueMu.Lock()
		close(sm.queue)
		sm.enqueueMu.Unlock()

		go func() {
			sm.workerWg.Wait()
			sm.drainCancel()
			if sm.ownedTransport != nil {
				sm.ownedTransport.CloseIdleConnections()
			}
			close(sm.doneCh)
		}()
	}

	select {
	case <-sm.doneCh:
		return nil
	case <-ctx.Done():
		sm.drainCancel()
		<-sm.doneCh
		return ctx.Err()
	}
}

type errOnlyReader struct {
	err error
}

func (e errOnlyReader) Read(_ []byte) (int, error) {
	return 0, e.err
}
