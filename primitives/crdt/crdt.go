package crdt

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidTimestamp = errors.New("crdt: invalid HLC timestamp")
	ErrIndexOutOfRange  = errors.New("crdt: index out of range")
	ErrPayloadTooLarge  = errors.New("crdt: payload exceeds maximum allowed bytes")
	ErrInvalidDot       = errors.New("crdt: invalid causal dot")
)

// ============================================================================
// Hybrid Logical Clock (HLC), Vector Clock & Causal Dot-Context
// ============================================================================

// HLCTimestamp represents a Hybrid Logical Clock timestamp with deterministic total order.
type HLCTimestamp struct {
	WallMillis int64  `json:"wall_millis"`
	Logical    uint32 `json:"logical"`
	NodeID     string `json:"node_id"`
}

// IsZero reports whether the timestamp is zero/unset.
func (t HLCTimestamp) IsZero() bool {
	return t.WallMillis == 0 && t.Logical == 0 && t.NodeID == ""
}

// Compare returns -1 if t < other, 0 if t == other, and +1 if t > other.
func (t HLCTimestamp) Compare(other HLCTimestamp) int {
	switch {
	case t.WallMillis < other.WallMillis:
		return -1
	case t.WallMillis > other.WallMillis:
		return 1
	case t.Logical < other.Logical:
		return -1
	case t.Logical > other.Logical:
		return 1
	default:
		return strings.Compare(t.NodeID, other.NodeID)
	}
}

// String formats HLCTimestamp as "<wall_millis>:<logical>@<node_id>".
func (t HLCTimestamp) String() string {
	return fmt.Sprintf("%016d:%08d@%s", t.WallMillis, t.Logical, t.NodeID)
}

// ParseHLCTimestamp parses a string formatted by HLCTimestamp.String().
func ParseHLCTimestamp(raw string) (HLCTimestamp, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return HLCTimestamp{}, nil
	}
	atIdx := strings.IndexByte(raw, '@')
	colonIdx := strings.IndexByte(raw, ':')
	if atIdx <= 0 || colonIdx <= 0 || colonIdx >= atIdx {
		return HLCTimestamp{}, fmt.Errorf("%w: %q", ErrInvalidTimestamp, raw)
	}
	wall, err := strconv.ParseInt(raw[:colonIdx], 10, 64)
	if err != nil {
		return HLCTimestamp{}, fmt.Errorf("%w: %v", ErrInvalidTimestamp, err)
	}
	logical, err := strconv.ParseUint(raw[colonIdx+1:atIdx], 10, 32)
	if err != nil {
		return HLCTimestamp{}, fmt.Errorf("%w: %v", ErrInvalidTimestamp, err)
	}
	return HLCTimestamp{
		WallMillis: wall,
		Logical:    uint32(logical),
		NodeID:     raw[atIdx+1:],
	}, nil
}

// HLC is a thread-safe Hybrid Logical Clock generator for a replica node.
type HLC struct {
	mu      sync.Mutex
	nodeID  string
	last    HLCTimestamp
	nowFunc func() int64
}

// NewHLC creates a Hybrid Logical Clock for nodeID.
func NewHLC(nodeID string) *HLC {
	if strings.TrimSpace(nodeID) == "" {
		nodeID = "node-default"
	}
	return &HLC{
		nodeID: strings.TrimSpace(nodeID),
		nowFunc: func() int64 {
			return time.Now().UTC().UnixMilli()
		},
	}
}

// Now generates the next strictly monotonic HLCTimestamp for this replica.
func (c *HLC) Now() HLCTimestamp {
	c.mu.Lock()
	defer c.mu.Unlock()

	phys := c.nowFunc()
	if phys > c.last.WallMillis {
		c.last = HLCTimestamp{WallMillis: phys, Logical: 0, NodeID: c.nodeID}
	} else {
		c.last.Logical++
		c.last.NodeID = c.nodeID
	}
	return c.last
}

// Update merges a remote HLCTimestamp and returns the next local monotonic HLCTimestamp.
func (c *HLC) Update(remote HLCTimestamp) HLCTimestamp {
	c.mu.Lock()
	defer c.mu.Unlock()

	phys := c.nowFunc()
	maxWall := phys
	if c.last.WallMillis > maxWall {
		maxWall = c.last.WallMillis
	}
	if remote.WallMillis > maxWall {
		maxWall = remote.WallMillis
	}

	switch {
	case maxWall == c.last.WallMillis && maxWall == remote.WallMillis:
		maxLog := c.last.Logical
		if remote.Logical > maxLog {
			maxLog = remote.Logical
		}
		c.last = HLCTimestamp{WallMillis: maxWall, Logical: maxLog + 1, NodeID: c.nodeID}
	case maxWall == c.last.WallMillis:
		c.last = HLCTimestamp{WallMillis: maxWall, Logical: c.last.Logical + 1, NodeID: c.nodeID}
	case maxWall == remote.WallMillis:
		c.last = HLCTimestamp{WallMillis: maxWall, Logical: remote.Logical + 1, NodeID: c.nodeID}
	default:
		c.last = HLCTimestamp{WallMillis: maxWall, Logical: 0, NodeID: c.nodeID}
	}
	return c.last
}

// CausalOrder describes the causal relationship between two VectorClocks.
type CausalOrder string

const (
	CausalEqual      CausalOrder = "EQUAL"
	CausalBefore     CausalOrder = "BEFORE"
	CausalAfter      CausalOrder = "AFTER"
	CausalConcurrent CausalOrder = "CONCURRENT"
)

// VectorClock tracks per-replica logical counters for causal ordering and delta synchronization.
type VectorClock map[string]uint64

// Clone returns a deep copy of VectorClock.
func (vc VectorClock) Clone() VectorClock {
	out := make(VectorClock, len(vc))
	for k, v := range vc {
		out[k] = v
	}
	return out
}

// Increment advances the counter for nodeID by 1 and returns the new value.
func (vc VectorClock) Increment(nodeID string) uint64 {
	next := vc[nodeID] + 1
	vc[nodeID] = next
	return next
}

// Merge takes the point-wise maximum of vc and other.
func (vc VectorClock) Merge(other VectorClock) {
	for k, v := range other {
		if v > vc[k] {
			vc[k] = v
		}
	}
}

// Compare determines the CausalOrder between vc and other.
func (vc VectorClock) Compare(other VectorClock) CausalOrder {
	less := false
	greater := false
	for k, va := range vc {
		vb := other[k]
		if va < vb {
			less = true
		} else if va > vb {
			greater = true
		}
		if less && greater {
			return CausalConcurrent
		}
	}
	for k, vb := range other {
		if _, ok := vc[k]; ok {
			continue
		}
		if 0 < vb {
			less = true
			if greater {
				return CausalConcurrent
			}
		}
	}
	switch {
	case !less && !greater:
		return CausalEqual
	case less && !greater:
		return CausalBefore
	case greater && !less:
		return CausalAfter
	default:
		return CausalConcurrent
	}
}

// Dot uniquely identifies a single causal event (NodeID, Seq) in a causal CRDT.
type Dot struct {
	NodeID string `json:"node_id"`
	Seq    uint64 `json:"seq"`
}

// String formats Dot as "<node_id>:<seq>".
func (d Dot) String() string {
	return d.NodeID + ":" + strconv.FormatUint(d.Seq, 10)
}

// ParseDot parses a string formatted by Dot.String().
func ParseDot(raw string) (Dot, error) {
	idx := strings.LastIndexByte(raw, ':')
	if idx <= 0 || idx == len(raw)-1 {
		return Dot{}, fmt.Errorf("%w: %q", ErrInvalidDot, raw)
	}
	seq, err := strconv.ParseUint(raw[idx+1:], 10, 64)
	if err != nil || seq == 0 {
		return Dot{}, fmt.Errorf("%w: %q", ErrInvalidDot, raw)
	}
	return Dot{
		NodeID: raw[:idx],
		Seq:    seq,
	}, nil
}

// MarshalText implements encoding.TextMarshaler so map[Dot]struct{} serializes cleanly in JSON.
func (d Dot) MarshalText() ([]byte, error) {
	var buf [64]byte
	b := append(buf[:0], d.NodeID...)
	b = append(b, ':')
	b = strconv.AppendUint(b, d.Seq, 10)
	out := make([]byte, len(b))
	copy(out, b)
	return out, nil
}

// UnmarshalText implements encoding.TextUnmarshaler for JSON map keys.
func (d *Dot) UnmarshalText(text []byte) error {
	parsed, err := ParseDot(string(text))
	if err != nil {
		return err
	}
	*d = parsed
	return nil
}

// CausalContext tracks observed causal dots compactly using contiguous per-node watermarks
// plus a bounded set of out-of-order detached dots.
type CausalContext struct {
	Compact  map[string]uint64 `json:"compact"`
	Detached map[Dot]struct{}  `json:"detached,omitempty"`
}

// NewCausalContext creates an empty CausalContext.
func NewCausalContext() *CausalContext {
	return &CausalContext{
		Compact:  make(map[string]uint64),
		Detached: make(map[Dot]struct{}),
	}
}

func (c *CausalContext) ensureInit() {
	if c.Compact == nil {
		c.Compact = make(map[string]uint64)
	}
	if c.Detached == nil {
		c.Detached = make(map[Dot]struct{})
	}
}

// Has reports whether dot has been causally observed.
func (c *CausalContext) Has(dot Dot) bool {
	if c == nil || dot.Seq == 0 || dot.NodeID == "" {
		return false
	}
	if c.Compact != nil && dot.Seq <= c.Compact[dot.NodeID] {
		return true
	}
	if c.Detached != nil {
		_, ok := c.Detached[dot]
		return ok
	}
	return false
}

// Add records dot in the causal context and compacts any newly contiguous sequence run.
func (c *CausalContext) Add(dot Dot) {
	if dot.Seq == 0 || dot.NodeID == "" || c.Has(dot) {
		return
	}
	c.ensureInit()
	cur := c.Compact[dot.NodeID]
	if dot.Seq == cur+1 {
		cur = dot.Seq
		for {
			nextDot := Dot{NodeID: dot.NodeID, Seq: cur + 1}
			if _, ok := c.Detached[nextDot]; !ok {
				break
			}
			delete(c.Detached, nextDot)
			cur++
		}
		c.Compact[dot.NodeID] = cur
		return
	}
	c.Detached[dot] = struct{}{}
}

// Next allocates and records the next contiguous causal Dot for nodeID.
func (c *CausalContext) Next(nodeID string) Dot {
	c.ensureInit()
	c.compressNode(nodeID)
	nextSeq := c.Compact[nodeID] + 1
	dot := Dot{NodeID: nodeID, Seq: nextSeq}
	c.Add(dot)
	return dot
}

func (c *CausalContext) compressNode(nodeID string) {
	cur := c.Compact[nodeID]
	for {
		nextDot := Dot{NodeID: nodeID, Seq: cur + 1}
		if _, ok := c.Detached[nextDot]; !ok {
			break
		}
		delete(c.Detached, nextDot)
		cur++
	}
	if cur > 0 {
		c.Compact[nodeID] = cur
	}
}

func (c *CausalContext) compressAll() {
	if len(c.Detached) == 0 {
		return
	}
	for dot := range c.Detached {
		if dot.Seq <= c.Compact[dot.NodeID] {
			delete(c.Detached, dot)
		}
	}
	for {
		progressed := false
		for dot := range c.Detached {
			if dot.Seq <= c.Compact[dot.NodeID] {
				delete(c.Detached, dot)
				continue
			}
			if dot.Seq == c.Compact[dot.NodeID]+1 {
				c.Compact[dot.NodeID] = dot.Seq
				delete(c.Detached, dot)
				progressed = true
			}
		}
		if !progressed {
			break
		}
	}
}

// Merge merges another CausalContext and compresses contiguous watermarks.
func (c *CausalContext) Merge(other *CausalContext) {
	if other == nil {
		return
	}
	c.ensureInit()
	for nodeID, seq := range other.Compact {
		if seq > c.Compact[nodeID] {
			c.Compact[nodeID] = seq
		}
	}
	for dot := range other.Detached {
		if dot.Seq > c.Compact[dot.NodeID] {
			c.Detached[dot] = struct{}{}
		}
	}
	c.compressAll()
}

// Clone returns a deep copy of CausalContext.
func (c *CausalContext) Clone() *CausalContext {
	out := NewCausalContext()
	if c == nil {
		return out
	}
	for k, v := range c.Compact {
		out.Compact[k] = v
	}
	for d := range c.Detached {
		out.Detached[d] = struct{}{}
	}
	return out
}

// ============================================================================
// 1. PNCounter (Positive-Negative Counter CRDT)
// ============================================================================

// PNCounter is a state-based Positive-Negative Counter CRDT supporting concurrent increments and decrements.
type PNCounter struct {
	P map[string]uint64 `json:"p"`
	N map[string]uint64 `json:"n"`
}

// NewPNCounter creates an initialized PNCounter.
func NewPNCounter() *PNCounter {
	return &PNCounter{
		P: make(map[string]uint64),
		N: make(map[string]uint64),
	}
}

// Increment adds delta to the positive vector for nodeID (or negative vector if delta < 0).
func (c *PNCounter) Increment(nodeID string, delta int64) {
	if c.P == nil {
		c.P = make(map[string]uint64)
	}
	if c.N == nil {
		c.N = make(map[string]uint64)
	}
	if delta >= 0 {
		c.P[nodeID] += uint64(delta)
	} else {
		c.N[nodeID] += uint64(-delta)
	}
}

// Decrement subtracts delta for nodeID.
func (c *PNCounter) Decrement(nodeID string, delta uint64) {
	if c.N == nil {
		c.N = make(map[string]uint64)
	}
	c.N[nodeID] += delta
}

// Value returns the converged net value (sum(P) - sum(N)).
func (c *PNCounter) Value() int64 {
	var pos, neg uint64
	for _, v := range c.P {
		pos += v
	}
	for _, v := range c.N {
		neg += v
	}
	return int64(pos) - int64(neg)
}

// Merge merges another PNCounter by taking the point-wise maximum of P and N vectors.
func (c *PNCounter) Merge(other *PNCounter) {
	if other == nil {
		return
	}
	if c.P == nil {
		c.P = make(map[string]uint64)
	}
	if c.N == nil {
		c.N = make(map[string]uint64)
	}
	for k, v := range other.P {
		if v > c.P[k] {
			c.P[k] = v
		}
	}
	for k, v := range other.N {
		if v > c.N[k] {
			c.N[k] = v
		}
	}
}

// Clone returns a deep copy of PNCounter.
func (c *PNCounter) Clone() *PNCounter {
	out := NewPNCounter()
	out.Merge(c)
	return out
}

// ============================================================================
// 2. LWWElementSet (Last-Writer-Wins Element Set CRDT)
// ============================================================================

// LWWElementSet is a Last-Writer-Wins Element Set with add-bias on equal timestamps.
type LWWElementSet struct {
	AddSet    map[string]HLCTimestamp `json:"add_set"`
	RemoveSet map[string]HLCTimestamp `json:"remove_set"`
}

// NewLWWElementSet creates an empty LWWElementSet.
func NewLWWElementSet() *LWWElementSet {
	return &LWWElementSet{
		AddSet:    make(map[string]HLCTimestamp),
		RemoveSet: make(map[string]HLCTimestamp),
	}
}

// Add records an addition of elem at timestamp ts.
func (s *LWWElementSet) Add(elem string, ts HLCTimestamp) {
	if s.AddSet == nil {
		s.AddSet = make(map[string]HLCTimestamp)
	}
	if prev, ok := s.AddSet[elem]; !ok || ts.Compare(prev) > 0 {
		s.AddSet[elem] = ts
	}
}

// Remove records a removal of elem at timestamp ts.
func (s *LWWElementSet) Remove(elem string, ts HLCTimestamp) {
	if s.RemoveSet == nil {
		s.RemoveSet = make(map[string]HLCTimestamp)
	}
	if prev, ok := s.RemoveSet[elem]; !ok || ts.Compare(prev) > 0 {
		s.RemoveSet[elem] = ts
	}
}

// Contains reports whether elem is currently in the set (AddSet[elem] >= RemoveSet[elem]).
func (s *LWWElementSet) Contains(elem string) bool {
	addTS, added := s.AddSet[elem]
	if !added {
		return false
	}
	remTS, removed := s.RemoveSet[elem]
	if !removed {
		return true
	}
	return addTS.Compare(remTS) >= 0
}

// Elements returns all active elements sorted lexicographically.
func (s *LWWElementSet) Elements() []string {
	var out []string
	for elem := range s.AddSet {
		if s.Contains(elem) {
			out = append(out, elem)
		}
	}
	sort.Strings(out)
	return out
}

// Merge merges another LWWElementSet.
func (s *LWWElementSet) Merge(other *LWWElementSet) {
	if other == nil {
		return
	}
	for elem, ts := range other.AddSet {
		s.Add(elem, ts)
	}
	for elem, ts := range other.RemoveSet {
		s.Remove(elem, ts)
	}
}

// ============================================================================
// 3. ORSet & Causal DotSet / AWSet (Add-Wins Observed-Remove Set CRDTs)
// ============================================================================

// ORSet is an Observed-Remove (Add-Wins) Set CRDT where each Add generates a unique causal tag.
type ORSet struct {
	Entries    map[string]map[string]struct{} `json:"entries"`
	Tombstones map[string]struct{}            `json:"tombstones"`
	Seq        map[string]uint64              `json:"seq"`
}

// NewORSet creates an empty Observed-Remove Set.
func NewORSet() *ORSet {
	return &ORSet{
		Entries:    make(map[string]map[string]struct{}),
		Tombstones: make(map[string]struct{}),
		Seq:        make(map[string]uint64),
	}
}

// Add inserts elem with a fresh unique tag for nodeID and returns the generated tag.
func (s *ORSet) Add(elem, nodeID string) string {
	if s.Seq == nil {
		s.Seq = make(map[string]uint64)
	}
	if s.Tombstones == nil {
		s.Tombstones = make(map[string]struct{})
	}
	if s.Entries == nil {
		s.Entries = make(map[string]map[string]struct{})
	}
	s.Seq[nodeID]++
	tag := nodeID + "#" + strconv.FormatUint(s.Seq[nodeID], 10)
	s.AddWithTag(elem, tag)
	return tag
}

// AddWithTag inserts elem with an explicit causal tag if not already tombstoned.
func (s *ORSet) AddWithTag(elem, tag string) {
	if s.Tombstones != nil {
		if _, dead := s.Tombstones[tag]; dead {
			return
		}
	}
	if s.Entries == nil {
		s.Entries = make(map[string]map[string]struct{})
	}
	if s.Entries[elem] == nil {
		s.Entries[elem] = make(map[string]struct{})
	}
	s.Entries[elem][tag] = struct{}{}
}

// Remove tombstones all currently observed tags for elem and returns the removed tags.
func (s *ORSet) Remove(elem string) []string {
	tagsMap := s.Entries[elem]
	if len(tagsMap) == 0 {
		return nil
	}
	if s.Tombstones == nil {
		s.Tombstones = make(map[string]struct{})
	}
	removed := make([]string, 0, len(tagsMap))
	for tag := range tagsMap {
		removed = append(removed, tag)
		s.Tombstones[tag] = struct{}{}
	}
	delete(s.Entries, elem)
	sort.Strings(removed)
	return removed
}

// RemoveTags tombstones explicit tags for elem.
func (s *ORSet) RemoveTags(elem string, tags []string) {
	if s.Tombstones == nil {
		s.Tombstones = make(map[string]struct{})
	}
	for _, tag := range tags {
		s.Tombstones[tag] = struct{}{}
		if s.Entries != nil && s.Entries[elem] != nil {
			delete(s.Entries[elem], tag)
		}
	}
	if s.Entries != nil && len(s.Entries[elem]) == 0 {
		delete(s.Entries, elem)
	}
}

// Contains reports whether elem has at least one non-tombstoned tag.
func (s *ORSet) Contains(elem string) bool {
	tags := s.Entries[elem]
	for tag := range tags {
		if _, dead := s.Tombstones[tag]; !dead {
			return true
		}
	}
	return false
}

// Elements returns all present elements sorted lexicographically.
func (s *ORSet) Elements() []string {
	var out []string
	for elem := range s.Entries {
		if s.Contains(elem) {
			out = append(out, elem)
		}
	}
	sort.Strings(out)
	return out
}

// Merge merges another ORSet with add-wins semantics for concurrent add/remove.
func (s *ORSet) Merge(other *ORSet) {
	if other == nil {
		return
	}
	if s.Seq == nil {
		s.Seq = make(map[string]uint64)
	}
	if s.Tombstones == nil {
		s.Tombstones = make(map[string]struct{})
	}
	if s.Entries == nil {
		s.Entries = make(map[string]map[string]struct{})
	}
	for k, v := range other.Seq {
		if v > s.Seq[k] {
			s.Seq[k] = v
		}
	}
	for tag := range other.Tombstones {
		s.Tombstones[tag] = struct{}{}
	}
	for elem, tags := range other.Entries {
		for tag := range tags {
			s.AddWithTag(elem, tag)
		}
	}
	for elem, tags := range s.Entries {
		for tag := range tags {
			if _, dead := s.Tombstones[tag]; dead {
				delete(tags, tag)
			}
		}
		if len(tags) == 0 {
			delete(s.Entries, elem)
		}
	}
}

// Clone returns a deep copy of ORSet.
func (s *ORSet) Clone() *ORSet {
	out := NewORSet()
	out.Merge(s)
	return out
}

// DotSet is a causal Dot-Set CRDT pairing active Dots with a compact CausalContext.
// Absent dots covered by Context are implicitly removed without retaining tombstones.
type DotSet struct {
	Dots    map[Dot]struct{} `json:"dots,omitempty"`
	Context *CausalContext   `json:"context"`
}

// NewDotSet creates an empty DotSet.
func NewDotSet() *DotSet {
	return &DotSet{
		Dots:    make(map[Dot]struct{}),
		Context: NewCausalContext(),
	}
}

func (ds *DotSet) ensureInit() {
	if ds.Dots == nil {
		ds.Dots = make(map[Dot]struct{})
	}
	if ds.Context == nil {
		ds.Context = NewCausalContext()
	}
}

// Add allocates a fresh Dot for nodeID, inserts it into Dots and Context, and returns it.
func (ds *DotSet) Add(nodeID string) Dot {
	ds.ensureInit()
	dot := ds.Context.Next(nodeID)
	ds.Dots[dot] = struct{}{}
	return dot
}

// AddDot inserts an explicit Dot into both Dots and Context if not previously removed.
func (ds *DotSet) AddDot(dot Dot) {
	ds.ensureInit()
	if ds.Context.Has(dot) {
		return
	}
	ds.Dots[dot] = struct{}{}
	ds.Context.Add(dot)
}

// RemoveDot removes an observed Dot from Dots while keeping it recorded in Context.
func (ds *DotSet) RemoveDot(dot Dot) {
	ds.ensureInit()
	delete(ds.Dots, dot)
	ds.Context.Add(dot)
}

// Clear removes all active dots while preserving their causal observation in Context.
func (ds *DotSet) Clear() {
	ds.ensureInit()
	for d := range ds.Dots {
		ds.Context.Add(d)
	}
	clear(ds.Dots)
}

// Has reports whether dot is currently active in the DotSet.
func (ds *DotSet) Has(dot Dot) bool {
	if ds == nil || ds.Dots == nil {
		return false
	}
	_, ok := ds.Dots[dot]
	return ok
}

// Len returns the number of active dots.
func (ds *DotSet) Len() int {
	if ds == nil {
		return 0
	}
	return len(ds.Dots)
}

// Merge performs the causal DotSet lattice join:
//
//	Dots'    = (D1 ∩ D2) ∪ (D1 \ C2) ∪ (D2 \ C1)
//	Context' = C1 ∪ C2
func (ds *DotSet) Merge(other *DotSet) {
	if other == nil {
		return
	}
	ds.ensureInit()
	otherCtx := other.Context
	for d := range ds.Dots {
		_, inOther := other.Dots[d]
		if !inOther && otherCtx != nil && otherCtx.Has(d) {
			delete(ds.Dots, d)
		}
	}
	for d := range other.Dots {
		if _, inSelf := ds.Dots[d]; inSelf || !ds.Context.Has(d) {
			ds.Dots[d] = struct{}{}
		}
	}
	ds.Context.Merge(otherCtx)
}

// Clone returns a deep copy of DotSet.
func (ds *DotSet) Clone() *DotSet {
	out := NewDotSet()
	if ds == nil {
		return out
	}
	for d := range ds.Dots {
		out.Dots[d] = struct{}{}
	}
	out.Context = ds.Context.Clone()
	return out
}

// AWSet is a true delta-state Add-Wins Observed-Remove Set CRDT backed by CausalContext.
// Unlike classic ORSet, removed elements leave zero tombstones because observed causal dots
// are compressed into CausalContext.Compact per-node watermarks.
type AWSet struct {
	Entries map[string]map[Dot]struct{} `json:"entries,omitempty"`
	Context *CausalContext              `json:"context"`
}

// NewAWSet creates an empty Add-Wins Set backed by CausalContext.
func NewAWSet() *AWSet {
	return &AWSet{
		Entries: make(map[string]map[Dot]struct{}),
		Context: NewCausalContext(),
	}
}

func (s *AWSet) ensureInit() {
	if s.Entries == nil {
		s.Entries = make(map[string]map[Dot]struct{})
	}
	if s.Context == nil {
		s.Context = NewCausalContext()
	}
}

// Add inserts elem on nodeID (superseding previously observed dots for elem)
// and returns a minimal delta AWSet suitable for delta-state replication.
func (s *AWSet) Add(elem, nodeID string) *AWSet {
	s.ensureInit()
	delta := NewAWSet()
	for oldDot := range s.Entries[elem] {
		delta.Context.Add(oldDot)
	}
	newDot := s.Context.Next(nodeID)
	s.Entries[elem] = map[Dot]struct{}{newDot: {}}

	delta.Entries[elem] = map[Dot]struct{}{newDot: {}}
	delta.Context.Add(newDot)
	return delta
}

// Remove removes all currently observed dots of elem and returns a minimal delta AWSet.
// Concurrent additions on other replicas carry unseen dots not in delta.Context, so Add-Wins holds.
func (s *AWSet) Remove(elem string) *AWSet {
	s.ensureInit()
	delta := NewAWSet()
	for d := range s.Entries[elem] {
		delta.Context.Add(d)
	}
	delete(s.Entries, elem)
	return delta
}

// Clear removes all currently observed elements and returns a minimal delta AWSet.
func (s *AWSet) Clear() *AWSet {
	s.ensureInit()
	delta := NewAWSet()
	for _, dots := range s.Entries {
		for d := range dots {
			delta.Context.Add(d)
		}
	}
	clear(s.Entries)
	return delta
}

// Contains reports whether elem has at least one active causal dot.
func (s *AWSet) Contains(elem string) bool {
	if s == nil || s.Entries == nil {
		return false
	}
	return len(s.Entries[elem]) > 0
}

// Elements returns all active elements sorted lexicographically.
func (s *AWSet) Elements() []string {
	if s == nil || len(s.Entries) == 0 {
		return nil
	}
	out := make([]string, 0, len(s.Entries))
	for elem, dots := range s.Entries {
		if len(dots) > 0 {
			out = append(out, elem)
		}
	}
	sort.Strings(out)
	return out
}

// DotCount returns the total number of active causal dots across all elements.
func (s *AWSet) DotCount() int {
	if s == nil {
		return 0
	}
	total := 0
	for _, dots := range s.Entries {
		total += len(dots)
	}
	return total
}

// Merge performs the exact causal delta-CRDT join with other (idempotent, commutative, associative).
func (s *AWSet) Merge(other *AWSet) {
	if other == nil {
		return
	}
	s.ensureInit()
	otherCtx := other.Context

	for elem, dots := range s.Entries {
		otherDots := other.Entries[elem]
		for d := range dots {
			_, inOther := otherDots[d]
			if !inOther && otherCtx != nil && otherCtx.Has(d) {
				delete(dots, d)
			}
		}
		if len(dots) == 0 {
			delete(s.Entries, elem)
		}
	}

	for elem, otherDots := range other.Entries {
		for d := range otherDots {
			selfDots := s.Entries[elem]
			_, inSelf := selfDots[d]
			if inSelf || !s.Context.Has(d) {
				if selfDots == nil {
					selfDots = make(map[Dot]struct{})
					s.Entries[elem] = selfDots
				}
				selfDots[d] = struct{}{}
			}
		}
	}

	s.Context.Merge(otherCtx)
}

// Clone returns a deep copy of AWSet.
func (s *AWSet) Clone() *AWSet {
	out := NewAWSet()
	if s == nil {
		return out
	}
	for elem, dots := range s.Entries {
		if len(dots) == 0 {
			continue
		}
		cp := make(map[Dot]struct{}, len(dots))
		for d := range dots {
			cp[d] = struct{}{}
		}
		out.Entries[elem] = cp
	}
	out.Context = s.Context.Clone()
	return out
}

// ============================================================================
// 4. RGAText (Replicated Growable Array for Collaborative Text Editing)
// ============================================================================

// RGAVertex represents a single character atom in a Replicated Growable Array.
type RGAVertex struct {
	ID      HLCTimestamp `json:"id"`
	AfterID HLCTimestamp `json:"after_id"`
	Value   rune         `json:"value"`
	Deleted bool         `json:"deleted"`
}

// RGAText is a collaborative text CRDT based on Replicated Growable Array (RGA)
// where concurrent insertions after the same anchor vertex are ordered deterministically
// by descending HLCTimestamp so all replicas converge to the exact same sequence.
type RGAText struct {
	Vertices []RGAVertex `json:"vertices"`
}

// NewRGAText creates an empty RGAText sequence.
func NewRGAText() *RGAText {
	return &RGAText{}
}

func (r *RGAText) insertAtVertex(index int, ch rune, ts HLCTimestamp) (RGAVertex, error) {
	if index < 0 {
		return RGAVertex{}, ErrIndexOutOfRange
	}
	var afterID HLCTimestamp
	if index > 0 {
		visibleCount := 0
		found := false
		for i := range r.Vertices {
			if !r.Vertices[i].Deleted {
				visibleCount++
				if visibleCount == index {
					afterID = r.Vertices[i].ID
					found = true
					break
				}
			}
		}
		if !found {
			return RGAVertex{}, ErrIndexOutOfRange
		}
	}
	vx := RGAVertex{
		ID:      ts,
		AfterID: afterID,
		Value:   ch,
		Deleted: false,
	}
	r.InsertVertex(vx)
	return vx, nil
}

// InsertAt inserts rune ch at 0-based visible character index using timestamp ts.
func (r *RGAText) InsertAt(index int, ch rune, ts HLCTimestamp) (HLCTimestamp, error) {
	vx, err := r.insertAtVertex(index, ch, ts)
	if err != nil {
		return HLCTimestamp{}, err
	}
	return vx.ID, nil
}

// InsertStringAt inserts a multi-rune string starting at visible index using clock.
func (r *RGAText) InsertStringAt(index int, text string, clock *HLC) ([]HLCTimestamp, error) {
	runes := []rune(text)
	ids := make([]HLCTimestamp, 0, len(runes))
	for i, ch := range runes {
		id, err := r.InsertAt(index+i, ch, clock.Now())
		if err != nil {
			return ids, err
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// InsertVertex integrates a single RGAVertex idempotently according to RGA causal + HLC tie-breaking rules.
// Uses direct HLCTimestamp value comparison and a stack-allocated anchor buffer to avoid heap escapes.
func (r *RGAText) InsertVertex(vx RGAVertex) {
	anchorIdx := -1
	needAnchor := !vx.AfterID.IsZero()

	// Scan backwards: sequential typing at the end finds the anchor immediately while checking idempotency.
	for i := len(r.Vertices) - 1; i >= 0; i-- {
		curID := r.Vertices[i].ID
		if curID == vx.ID {
			if vx.Deleted {
				r.Vertices[i].Deleted = true
			}
			return
		}
		if needAnchor && anchorIdx < 0 && curID == vx.AfterID {
			anchorIdx = i
		}
	}

	insertPos := anchorIdx + 1
	// Fast path: appending at tail of Vertices or immediate neighbor has a different anchor.
	if insertPos == len(r.Vertices) {
		r.Vertices = append(r.Vertices, vx)
		return
	}
	if r.Vertices[insertPos].AfterID != vx.AfterID {
		r.Vertices = append(r.Vertices, RGAVertex{})
		copy(r.Vertices[insertPos+1:], r.Vertices[insertPos:])
		r.Vertices[insertPos] = vx
		return
	}

	// Slow path for concurrent insertions at the same anchor:
	// Use a 16-entry stack buffer before spilling to a comparable HLCTimestamp map.
	var stackAnchors [16]HLCTimestamp
	stackAnchors[0] = vx.AfterID
	nStack := 1
	var heapAnchors map[HLCTimestamp]struct{}

	hasAnchor := func(id HLCTimestamp) bool {
		if heapAnchors != nil {
			_, ok := heapAnchors[id]
			return ok
		}
		for i := 0; i < nStack; i++ {
			if stackAnchors[i] == id {
				return true
			}
		}
		return false
	}

	addAnchor := func(id HLCTimestamp) {
		if heapAnchors != nil {
			heapAnchors[id] = struct{}{}
			return
		}
		if nStack < len(stackAnchors) {
			stackAnchors[nStack] = id
			nStack++
			return
		}
		heapAnchors = make(map[HLCTimestamp]struct{}, 32)
		for i := 0; i < nStack; i++ {
			heapAnchors[stackAnchors[i]] = struct{}{}
		}
		heapAnchors[id] = struct{}{}
	}

	for insertPos < len(r.Vertices) {
		cur := r.Vertices[insertPos]
		if !hasAnchor(cur.AfterID) {
			break
		}
		if cur.AfterID == vx.AfterID && cur.ID.Compare(vx.ID) < 0 {
			break
		}
		addAnchor(cur.ID)
		insertPos++
	}

	r.Vertices = append(r.Vertices, RGAVertex{})
	copy(r.Vertices[insertPos+1:], r.Vertices[insertPos:])
	r.Vertices[insertPos] = vx
}

// DeleteAt tombstones the visible character at 0-based index and returns its vertex ID.
func (r *RGAText) DeleteAt(index int) (HLCTimestamp, error) {
	if index < 0 {
		return HLCTimestamp{}, ErrIndexOutOfRange
	}
	vis := 0
	for i := range r.Vertices {
		if !r.Vertices[i].Deleted {
			if vis == index {
				r.Vertices[i].Deleted = true
				return r.Vertices[i].ID, nil
			}
			vis++
		}
	}
	return HLCTimestamp{}, ErrIndexOutOfRange
}

// DeleteRange tombstones length visible characters starting at 0-based index and returns the tombstoned vertices.
// If index or index+length exceeds visible bounds, no characters are modified and ErrIndexOutOfRange is returned.
func (r *RGAText) DeleteRange(index, length int) ([]RGAVertex, error) {
	if index < 0 || length < 0 {
		return nil, ErrIndexOutOfRange
	}
	if length == 0 {
		vis := 0
		for i := range r.Vertices {
			if !r.Vertices[i].Deleted {
				vis++
			}
		}
		if index > vis {
			return nil, ErrIndexOutOfRange
		}
		return nil, nil
	}

	indices := make([]int, 0, length)
	vis := 0
	for i := range r.Vertices {
		if !r.Vertices[i].Deleted {
			if vis >= index && vis < index+length {
				indices = append(indices, i)
				if len(indices) == length {
					break
				}
			}
			vis++
		}
	}
	if len(indices) < length {
		return nil, ErrIndexOutOfRange
	}

	tombstones := make([]RGAVertex, length)
	for k, idx := range indices {
		r.Vertices[idx].Deleted = true
		tombstones[k] = r.Vertices[idx]
	}
	return tombstones, nil
}

// DeleteByID tombstones the character with the given HLCTimestamp ID.
func (r *RGAText) DeleteByID(id HLCTimestamp) bool {
	for i := range r.Vertices {
		if r.Vertices[i].ID == id {
			r.Vertices[i].Deleted = true
			return true
		}
	}
	return false
}

// String materializes the visible text of the RGAText sequence.
func (r *RGAText) String() string {
	var b strings.Builder
	for i := range r.Vertices {
		if !r.Vertices[i].Deleted {
			b.WriteRune(r.Vertices[i].Value)
		}
	}
	return b.String()
}

// Merge merges another RGAText replica deterministically regardless of vertex arrival order.
func (r *RGAText) Merge(other *RGAText) {
	if other == nil || len(other.Vertices) == 0 {
		return
	}
	unionMap := make(map[HLCTimestamp]RGAVertex, len(r.Vertices)+len(other.Vertices))
	for _, v := range r.Vertices {
		unionMap[v.ID] = v
	}
	for _, v := range other.Vertices {
		if existing, ok := unionMap[v.ID]; ok {
			if v.Deleted {
				existing.Deleted = true
			}
			if existing.AfterID.IsZero() && !v.AfterID.IsZero() {
				existing.AfterID = v.AfterID
			}
			if existing.Value == 0 && v.Value != 0 {
				existing.Value = v.Value
			}
			unionMap[v.ID] = existing
		} else {
			unionMap[v.ID] = v
		}
	}

	all := make([]RGAVertex, 0, len(unionMap))
	for _, v := range unionMap {
		all = append(all, v)
	}
	sort.Slice(all, func(i, j int) bool {
		return all[i].ID.Compare(all[j].ID) < 0
	})

	rebuilt := NewRGAText()
	rebuilt.Vertices = make([]RGAVertex, 0, len(all))
	for _, v := range all {
		rebuilt.InsertVertex(v)
	}
	r.Vertices = rebuilt.Vertices
}

// Clone returns a deep copy of RGAText.
func (r *RGAText) Clone() *RGAText {
	out := NewRGAText()
	if r != nil && len(r.Vertices) > 0 {
		out.Vertices = make([]RGAVertex, len(r.Vertices))
		copy(out.Vertices, r.Vertices)
	}
	return out
}

// ============================================================================
// 5. Multi-Master CRDT Document, O(Delta) Log Index & Incremental Merkle Engine
// ============================================================================

// LWWRegister holds a Last-Writer-Wins value and its HLCTimestamp.
type LWWRegister struct {
	Value     any          `json:"value"`
	Timestamp HLCTimestamp `json:"timestamp"`
}

// OpKind identifies a CRDT operation type for delta replication.
type OpKind string

const (
	OpSetRegister OpKind = "SET_REGISTER"
	OpIncCounter  OpKind = "INC_COUNTER"
	OpSetAdd      OpKind = "SET_ADD"
	OpSetRemove   OpKind = "SET_REMOVE"
	OpAWSetDelta  OpKind = "AWSET_DELTA"
	OpTextVertex  OpKind = "TEXT_VERTEX"
)

// OpEntry represents a single causally tagged CRDT mutation for delta synchronization.
type OpEntry struct {
	OpID       string       `json:"op_id"`
	NodeID     string       `json:"node_id"`
	Seq        uint64       `json:"seq"`
	Kind       OpKind       `json:"kind"`
	Key        string       `json:"key"`
	Value      any          `json:"value,omitempty"`
	Delta      int64        `json:"delta,omitempty"`
	Element    string       `json:"element,omitempty"`
	Tags       []string     `json:"tags,omitempty"`
	AWDelta    *AWSet       `json:"aw_delta,omitempty"`
	TextVertex *RGAVertex   `json:"text_vertex,omitempty"`
	Timestamp  HLCTimestamp `json:"timestamp"`
}

// DocumentSnapshot captures the complete converged CRDT state of a Document for full-state fallback
// when a lagging replica's VectorClock trails behind CompactOpLog watermarks.
type DocumentSnapshot struct {
	DocID          string                 `json:"doc_id"`
	VClock         VectorClock            `json:"vclock"`
	CompactedClock VectorClock            `json:"compacted_clock,omitempty"`
	Registers      map[string]LWWRegister `json:"registers,omitempty"`
	Counters       map[string]*PNCounter  `json:"counters,omitempty"`
	Sets           map[string]*ORSet      `json:"sets,omitempty"`
	AWSets         map[string]*AWSet      `json:"aw_sets,omitempty"`
	Texts          map[string]*RGAText    `json:"texts,omitempty"`
}

// DeltaBatch carries a causal slice of CRDT operations (or a full-state fallback snapshot) between peers.
type DeltaBatch struct {
	DocID             string            `json:"doc_id"`
	FromNodeID        string            `json:"from_node_id"`
	Clock             VectorClock       `json:"clock"`
	CompactedClock    VectorClock       `json:"compacted_clock,omitempty"`
	MerkleDigest      string            `json:"merkle_digest"`
	Ops               []OpEntry         `json:"ops"`
	FullStateRequired bool              `json:"full_state_required,omitempty"`
	StateSnapshot     *DocumentSnapshot `json:"state_snapshot,omitempty"`
	Applied           int               `json:"applied,omitempty"`
}

// DocumentOptions configures bounded op-log retention and payload admission limits on a Document.
type DocumentOptions struct {
	MaxOpLogEntries int `json:"max_op_log_entries,omitempty"`
	MaxPayloadBytes int `json:"max_payload_bytes,omitempty"`
}

// Document is a multi-master CRDT document combining LWWRegisters, PNCounters, ORSets, AWSets, and RGATexts.
type Document struct {
	mu        sync.RWMutex
	DocID     string                 `json:"doc_id"`
	NodeID    string                 `json:"node_id"`
	clock     *HLC                   `json:"-"`
	VClock    VectorClock            `json:"vclock"`
	Compacted VectorClock            `json:"compacted_clock,omitempty"`
	Registers map[string]LWWRegister `json:"registers"`
	Counters  map[string]*PNCounter  `json:"counters"`
	Sets      map[string]*ORSet      `json:"sets"`
	AWSets    map[string]*AWSet      `json:"aw_sets,omitempty"`
	Texts     map[string]*RGAText    `json:"texts"`
	OpLog     []OpEntry              `json:"op_log"`
	opts      DocumentOptions        `json:"-"`
	lastErr   error                  `json:"-"`

	// Per-replica causal stream index for O(log N + Delta) ExportDeltaSince
	seenOps       map[string]struct{}  `json:"-"`
	opsByNode     map[string][]OpEntry `json:"-"`
	nodeIDs       []string             `json:"-"`
	opsIndexed    bool                 `json:"-"`
	indexedLogLen int                  `json:"-"`

	// Dirty-tracked 2-level incremental SHA-256 Merkle digest state
	digestDirty   bool     `json:"-"`
	cachedDigest  string   `json:"-"`
	regDirty      bool     `json:"-"`
	regHash       [32]byte `json:"-"`
	counterDirty  bool     `json:"-"`
	counterHash   [32]byte `json:"-"`
	setDirty      bool     `json:"-"`
	setHash       [32]byte `json:"-"`
	awSetDirty    bool     `json:"-"`
	awSetHash     [32]byte `json:"-"`
	textDirty     bool     `json:"-"`
	textHash      [32]byte `json:"-"`
	sectionInited bool     `json:"-"`
}

// NewDocument creates a new multi-master CRDT Document for docID on replica nodeID.
func NewDocument(docID, nodeID string) *Document {
	return NewDocumentWithOptions(docID, nodeID, DocumentOptions{})
}

// NewDocumentWithOptions creates a multi-master CRDT Document configured with DocumentOptions.
func NewDocumentWithOptions(docID, nodeID string, opts DocumentOptions) *Document {
	if strings.TrimSpace(docID) == "" {
		docID = "doc-default"
	}
	if strings.TrimSpace(nodeID) == "" {
		nodeID = "node-1"
	}
	docID = strings.TrimSpace(docID)
	nodeID = strings.TrimSpace(nodeID)
	return &Document{
		DocID:         docID,
		NodeID:        nodeID,
		clock:         NewHLC(nodeID),
		VClock:        make(VectorClock),
		Compacted:     make(VectorClock),
		Registers:     make(map[string]LWWRegister),
		Counters:      make(map[string]*PNCounter),
		Sets:          make(map[string]*ORSet),
		AWSets:        make(map[string]*AWSet),
		Texts:         make(map[string]*RGAText),
		opts:          opts,
		seenOps:       make(map[string]struct{}),
		opsByNode:     make(map[string][]OpEntry),
		opsIndexed:    true,
		indexedLogLen: 0,
		digestDirty:   true,
		regDirty:      true,
		counterDirty:  true,
		setDirty:      true,
		awSetDirty:    true,
		textDirty:     true,
		sectionInited: true,
	}
}

// Options returns the Document's configured DocumentOptions.
func (d *Document) Options() DocumentOptions {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.opts
}

// SetOptions updates the Document's DocumentOptions at runtime.
func (d *Document) SetOptions(opts DocumentOptions) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.opts = opts
	if d.opts.MaxOpLogEntries > 0 && len(d.OpLog) > d.opts.MaxOpLogEntries {
		d.ensureInitLocked()
		d.enforceMaxOpLogLocked()
	}
}

// LastError returns the most recent payload validation error recorded on legacy non-error methods, if any.
func (d *Document) LastError() error {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.lastErr
}

// GetVClock returns a thread-safe clone of the document's current VectorClock.
func (d *Document) GetVClock() VectorClock {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.VClock.Clone()
}

// CompactedClock returns a thread-safe clone of the document's compacted VectorClock watermark.
func (d *Document) CompactedClock() VectorClock {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.Compacted.Clone()
}

func (d *Document) ensureInitLocked() {
	if strings.TrimSpace(d.NodeID) == "" {
		d.NodeID = "node-1"
	}
	if strings.TrimSpace(d.DocID) == "" {
		d.DocID = "doc-default"
	}
	if d.VClock == nil {
		d.VClock = make(VectorClock)
	}
	if d.Compacted == nil {
		d.Compacted = make(VectorClock)
	}
	if d.Registers == nil {
		d.Registers = make(map[string]LWWRegister)
	}
	if d.Counters == nil {
		d.Counters = make(map[string]*PNCounter)
	}
	if d.Sets == nil {
		d.Sets = make(map[string]*ORSet)
	}
	if d.AWSets == nil {
		d.AWSets = make(map[string]*AWSet)
	}
	if d.Texts == nil {
		d.Texts = make(map[string]*RGAText)
	}
	if d.clock == nil {
		d.clock = NewHLC(d.NodeID)
		var maxTS HLCTimestamp
		for _, reg := range d.Registers {
			if reg.Timestamp.Compare(maxTS) > 0 {
				maxTS = reg.Timestamp
			}
		}
		for _, rga := range d.Texts {
			if rga == nil {
				continue
			}
			for _, vx := range rga.Vertices {
				if vx.ID.Compare(maxTS) > 0 {
					maxTS = vx.ID
				}
			}
		}
		for _, op := range d.OpLog {
			if op.Timestamp.Compare(maxTS) > 0 {
				maxTS = op.Timestamp
			}
		}
		if !maxTS.IsZero() {
			d.clock.Update(maxTS)
		}
	}
	if !d.sectionInited {
		d.digestDirty = true
		d.regDirty = true
		d.counterDirty = true
		d.setDirty = true
		d.awSetDirty = true
		d.textDirty = true
		d.sectionInited = true
	}
	d.ensureIndexLocked()
}

func (d *Document) ensureIndexLocked() {
	if d.opsIndexed && d.opsByNode != nil && d.seenOps != nil && d.indexedLogLen == len(d.OpLog) {
		return
	}
	d.seenOps = make(map[string]struct{}, len(d.OpLog))
	d.opsByNode = make(map[string][]OpEntry)
	d.nodeIDs = nil

	for _, op := range d.OpLog {
		if d.Compacted != nil && op.Seq > 0 && op.Seq <= d.Compacted[op.NodeID] {
			continue
		}
		if _, dup := d.seenOps[op.OpID]; dup {
			continue
		}
		d.seenOps[op.OpID] = struct{}{}
		if _, exists := d.opsByNode[op.NodeID]; !exists {
			d.nodeIDs = append(d.nodeIDs, op.NodeID)
		}
		d.opsByNode[op.NodeID] = append(d.opsByNode[op.NodeID], op)
		if op.Seq > d.VClock[op.NodeID] {
			d.VClock[op.NodeID] = op.Seq
		}
	}
	sort.Strings(d.nodeIDs)
	for nodeID, slice := range d.opsByNode {
		sort.Slice(slice, func(i, j int) bool {
			return slice[i].Seq < slice[j].Seq
		})
		d.opsByNode[nodeID] = slice
	}
	d.opsIndexed = true
	d.indexedLogLen = len(d.OpLog)
}

func (d *Document) isCleanForReadRLocked() bool {
	return d.sectionInited &&
		d.opsIndexed &&
		d.opsByNode != nil &&
		d.indexedLogLen == len(d.OpLog) &&
		!d.digestDirty &&
		d.cachedDigest != ""
}

func (d *Document) markRegDirtyLocked() {
	d.regDirty = true
	d.digestDirty = true
}

func (d *Document) markCounterDirtyLocked() {
	d.counterDirty = true
	d.digestDirty = true
}

func (d *Document) markSetDirtyLocked() {
	d.setDirty = true
	d.digestDirty = true
}

func (d *Document) markAWSetDirtyLocked() {
	d.awSetDirty = true
	d.digestDirty = true
}

func (d *Document) markTextDirtyLocked() {
	d.textDirty = true
	d.digestDirty = true
}

func (d *Document) markAllDirtyLocked() {
	d.regDirty = true
	d.counterDirty = true
	d.setDirty = true
	d.awSetDirty = true
	d.textDirty = true
	d.digestDirty = true
}

func estimateValueBytes(v any) (int, error) {
	switch x := v.(type) {
	case nil:
		return 0, nil
	case string:
		return len(x), nil
	case []byte:
		return len(x), nil
	case bool:
		return 1, nil
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64:
		return 8, nil
	default:
		raw, err := json.Marshal(v)
		if err != nil {
			return 0, err
		}
		return len(raw), nil
	}
}

func (d *Document) checkPayloadLimitLocked(keySize, valSize int) error {
	if d.opts.MaxPayloadBytes <= 0 {
		return nil
	}
	if keySize+valSize > d.opts.MaxPayloadBytes {
		d.lastErr = ErrPayloadTooLarge
		return ErrPayloadTooLarge
	}
	return nil
}

func (d *Document) checkOpPayloadLocked(op OpEntry) error {
	if d.opts.MaxPayloadBytes <= 0 {
		return nil
	}
	size := len(op.Key) + len(op.Element)
	if op.Value != nil {
		n, err := estimateValueBytes(op.Value)
		if err != nil {
			return err
		}
		size += n
	}
	for _, t := range op.Tags {
		size += len(t)
	}
	if op.TextVertex != nil {
		size += 4
	}
	if op.AWDelta != nil {
		for elem, dots := range op.AWDelta.Entries {
			size += len(elem) + len(dots)*16
		}
	}
	if size > d.opts.MaxPayloadBytes {
		d.lastErr = ErrPayloadTooLarge
		return ErrPayloadTooLarge
	}
	return nil
}

func (d *Document) nextOpBaseLocked() (uint64, HLCTimestamp, string) {
	seq := d.VClock.Increment(d.NodeID)
	ts := d.clock.Now()
	opID := d.NodeID + ":" + strconv.FormatUint(seq, 10)
	return seq, ts, opID
}

func (d *Document) addNodeIDSortedLocked(nodeID string) {
	idx := sort.SearchStrings(d.nodeIDs, nodeID)
	if idx < len(d.nodeIDs) && d.nodeIDs[idx] == nodeID {
		return
	}
	d.nodeIDs = append(d.nodeIDs, "")
	copy(d.nodeIDs[idx+1:], d.nodeIDs[idx:])
	d.nodeIDs[idx] = nodeID
}

func (d *Document) isOpAlreadySeenLocked(op OpEntry) bool {
	if op.Seq > 0 && d.Compacted != nil && op.Seq <= d.Compacted[op.NodeID] {
		return true
	}
	if d.seenOps != nil {
		_, exists := d.seenOps[op.OpID]
		return exists
	}
	return false
}

func (d *Document) recordOpLocked(op OpEntry) {
	d.ensureInitLocked()
	if d.isOpAlreadySeenLocked(op) {
		return
	}
	d.seenOps[op.OpID] = struct{}{}
	d.OpLog = append(d.OpLog, op)

	nodeOps, exists := d.opsByNode[op.NodeID]
	if !exists {
		d.addNodeIDSortedLocked(op.NodeID)
		d.opsByNode[op.NodeID] = []OpEntry{op}
	} else if len(nodeOps) == 0 || nodeOps[len(nodeOps)-1].Seq < op.Seq {
		d.opsByNode[op.NodeID] = append(nodeOps, op)
	} else {
		pos := sort.Search(len(nodeOps), func(i int) bool {
			return nodeOps[i].Seq >= op.Seq
		})
		if pos >= len(nodeOps) || nodeOps[pos].Seq != op.Seq {
			nodeOps = append(nodeOps, OpEntry{})
			copy(nodeOps[pos+1:], nodeOps[pos:])
			nodeOps[pos] = op
			d.opsByNode[op.NodeID] = nodeOps
		}
	}
	d.indexedLogLen = len(d.OpLog)

	if op.Seq > d.VClock[op.NodeID] {
		d.VClock[op.NodeID] = op.Seq
	}
	if !op.Timestamp.IsZero() {
		d.clock.Update(op.Timestamp)
	}
	if d.opts.MaxOpLogEntries > 0 && len(d.OpLog) > d.opts.MaxOpLogEntries {
		d.enforceMaxOpLogLocked()
	}
}

func (d *Document) contiguousWatermarkLocked(nodeID string) uint64 {
	w := d.Compacted[nodeID]
	for _, op := range d.opsByNode[nodeID] {
		if op.Seq <= w {
			continue
		}
		if op.Seq == w+1 {
			w++
		} else {
			break
		}
	}
	return w
}

func (d *Document) enforceMaxOpLogLocked() {
	excess := len(d.OpLog) - d.opts.MaxOpLogEntries
	if excess <= 0 {
		return
	}
	cutoffs := make(VectorClock)
	for i := 0; i < excess && i < len(d.OpLog); i++ {
		op := d.OpLog[i]
		if op.Seq > cutoffs[op.NodeID] {
			cutoffs[op.NodeID] = op.Seq
		}
	}
	for nodeID, target := range cutoffs {
		contig := d.contiguousWatermarkLocked(nodeID)
		if target > contig {
			cutoffs[nodeID] = contig
		}
	}
	_ = d.compactOpLogLocked(cutoffs)
}

// CompactOpLog prunes OpLog and per-node causal index entries causally dominated by stableClock,
// recording the compacted watermark so lagging peers seamlessly fall back to full state transfer.
// Returns the number of pruned OpEntry items.
func (d *Document) CompactOpLog(stableClock VectorClock) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.ensureInitLocked()
	if len(stableClock) == 0 || len(d.OpLog) == 0 {
		return 0
	}
	effective := make(VectorClock, len(stableClock))
	for nodeID, seq := range stableClock {
		if seq == 0 {
			continue
		}
		contig := d.contiguousWatermarkLocked(nodeID)
		if seq > contig {
			seq = contig
		}
		if seq > 0 {
			effective[nodeID] = seq
		}
	}
	return d.compactOpLogLocked(effective)
}

func (d *Document) compactOpLogLocked(cutoffs VectorClock) int {
	if len(cutoffs) == 0 {
		return 0
	}
	for nodeID, seq := range cutoffs {
		if seq > d.Compacted[nodeID] {
			d.Compacted[nodeID] = seq
		}
	}
	if len(d.OpLog) == 0 {
		return 0
	}

	pruned := 0
	kept := d.OpLog[:0]
	for _, op := range d.OpLog {
		if cutoff := d.Compacted[op.NodeID]; cutoff > 0 && op.Seq <= cutoff {
			delete(d.seenOps, op.OpID)
			pruned++
			continue
		}
		kept = append(kept, op)
	}
	// Clear trailing references for GC
	for i := len(kept); i < len(d.OpLog); i++ {
		d.OpLog[i] = OpEntry{}
	}
	d.OpLog = kept

	for nodeID, cutoff := range d.Compacted {
		if cutoff == 0 {
			continue
		}
		nodeOps := d.opsByNode[nodeID]
		if len(nodeOps) == 0 {
			continue
		}
		idx := sort.Search(len(nodeOps), func(i int) bool {
			return nodeOps[i].Seq > cutoff
		})
		if idx > 0 {
			rem := make([]OpEntry, len(nodeOps)-idx)
			copy(rem, nodeOps[idx:])
			d.opsByNode[nodeID] = rem
		}
	}
	d.indexedLogLen = len(d.OpLog)
	return pruned
}

// SetRegister sets an LWW register field on the document.
func (d *Document) SetRegister(key string, value any) OpEntry {
	op, _ := d.SetRegisterChecked(key, value)
	return op
}

// SetRegisterChecked sets an LWW register field after enforcing MaxPayloadBytes if configured.
func (d *Document) SetRegisterChecked(key string, value any) (OpEntry, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.ensureInitLocked()

	valBytes, err := estimateValueBytes(value)
	if err != nil {
		return OpEntry{}, err
	}
	if err := d.checkPayloadLimitLocked(len(key), valBytes); err != nil {
		return OpEntry{}, err
	}

	seq, ts, opID := d.nextOpBaseLocked()
	d.Registers[key] = LWWRegister{Value: value, Timestamp: ts}
	op := OpEntry{
		OpID:      opID,
		NodeID:    d.NodeID,
		Seq:       seq,
		Kind:      OpSetRegister,
		Key:       key,
		Value:     value,
		Timestamp: ts,
	}
	d.recordOpLocked(op)
	d.markRegDirtyLocked()
	return op, nil
}

// GetRegister retrieves an LWW register field value.
func (d *Document) GetRegister(key string) (any, bool) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	reg, ok := d.Registers[key]
	return reg.Value, ok
}

// AddCounter increments or decrements a named PNCounter field.
func (d *Document) AddCounter(key string, delta int64) OpEntry {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.ensureInitLocked()
	if err := d.checkPayloadLimitLocked(len(key), 8); err != nil {
		return OpEntry{}
	}

	if d.Counters[key] == nil {
		d.Counters[key] = NewPNCounter()
	}
	d.Counters[key].Increment(d.NodeID, delta)
	seq, ts, opID := d.nextOpBaseLocked()
	op := OpEntry{
		OpID:      opID,
		NodeID:    d.NodeID,
		Seq:       seq,
		Kind:      OpIncCounter,
		Key:       key,
		Delta:     delta,
		Timestamp: ts,
	}
	d.recordOpLocked(op)
	d.markCounterDirtyLocked()
	return op
}

// CounterValue returns the current converged integer value of a named PNCounter field.
func (d *Document) CounterValue(key string) int64 {
	d.mu.RLock()
	defer d.mu.RUnlock()
	c := d.Counters[key]
	if c == nil {
		return 0
	}
	return c.Value()
}

// AddSetElement adds an element to a named ORSet field.
func (d *Document) AddSetElement(key, elem string) OpEntry {
	op, _ := d.AddSetElementChecked(key, elem)
	return op
}

// AddSetElementChecked adds an element to a named ORSet field after checking MaxPayloadBytes.
func (d *Document) AddSetElementChecked(key, elem string) (OpEntry, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.ensureInitLocked()
	if err := d.checkPayloadLimitLocked(len(key), len(elem)); err != nil {
		return OpEntry{}, err
	}

	if d.Sets[key] == nil {
		d.Sets[key] = NewORSet()
	}
	tag := d.Sets[key].Add(elem, d.NodeID)
	seq, ts, opID := d.nextOpBaseLocked()
	op := OpEntry{
		OpID:      opID,
		NodeID:    d.NodeID,
		Seq:       seq,
		Kind:      OpSetAdd,
		Key:       key,
		Element:   elem,
		Tags:      []string{tag},
		Timestamp: ts,
	}
	d.recordOpLocked(op)
	d.markSetDirtyLocked()
	return op, nil
}

// RemoveSetElement removes observed tags of elem from a named ORSet field.
func (d *Document) RemoveSetElement(key, elem string) OpEntry {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.ensureInitLocked()

	if d.Sets[key] == nil {
		d.Sets[key] = NewORSet()
	}
	removedTags := d.Sets[key].Remove(elem)
	seq, ts, opID := d.nextOpBaseLocked()
	op := OpEntry{
		OpID:      opID,
		NodeID:    d.NodeID,
		Seq:       seq,
		Kind:      OpSetRemove,
		Key:       key,
		Element:   elem,
		Tags:      removedTags,
		Timestamp: ts,
	}
	d.recordOpLocked(op)
	d.markSetDirtyLocked()
	return op
}

// SetElements returns the sorted active elements of a named ORSet field.
func (d *Document) SetElements(key string) []string {
	d.mu.RLock()
	defer d.mu.RUnlock()
	s := d.Sets[key]
	if s == nil {
		return nil
	}
	return s.Elements()
}

// AddAWSetElement adds elem to a tombstone-free CausalContext-backed AWSet field on the document.
func (d *Document) AddAWSetElement(key, elem string) OpEntry {
	op, _ := d.AddAWSetElementChecked(key, elem)
	return op
}

// AddAWSetElementChecked adds elem to a named AWSet field after enforcing MaxPayloadBytes.
func (d *Document) AddAWSetElementChecked(key, elem string) (OpEntry, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.ensureInitLocked()
	if err := d.checkPayloadLimitLocked(len(key), len(elem)); err != nil {
		return OpEntry{}, err
	}

	if d.AWSets[key] == nil {
		d.AWSets[key] = NewAWSet()
	}
	delta := d.AWSets[key].Add(elem, d.NodeID)
	seq, ts, opID := d.nextOpBaseLocked()
	op := OpEntry{
		OpID:      opID,
		NodeID:    d.NodeID,
		Seq:       seq,
		Kind:      OpAWSetDelta,
		Key:       key,
		Element:   elem,
		AWDelta:   delta,
		Timestamp: ts,
	}
	d.recordOpLocked(op)
	d.markAWSetDirtyLocked()
	return op, nil
}

// RemoveAWSetElement removes observed dots of elem from a named AWSet field without leaving tombstones.
func (d *Document) RemoveAWSetElement(key, elem string) OpEntry {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.ensureInitLocked()

	if d.AWSets[key] == nil {
		d.AWSets[key] = NewAWSet()
	}
	delta := d.AWSets[key].Remove(elem)
	seq, ts, opID := d.nextOpBaseLocked()
	op := OpEntry{
		OpID:      opID,
		NodeID:    d.NodeID,
		Seq:       seq,
		Kind:      OpAWSetDelta,
		Key:       key,
		Element:   elem,
		AWDelta:   delta,
		Timestamp: ts,
	}
	d.recordOpLocked(op)
	d.markAWSetDirtyLocked()
	return op
}

// AWSetElements returns the sorted active elements of a named AWSet field.
func (d *Document) AWSetElements(key string) []string {
	d.mu.RLock()
	defer d.mu.RUnlock()
	s := d.AWSets[key]
	if s == nil {
		return nil
	}
	return s.Elements()
}

// InsertText inserts text at visible index in a named RGAText collaborative field.
func (d *Document) InsertText(key string, index int, text string) ([]OpEntry, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.ensureInitLocked()
	if err := d.checkPayloadLimitLocked(len(key), len(text)); err != nil {
		return nil, err
	}

	if d.Texts[key] == nil {
		d.Texts[key] = NewRGAText()
	}
	rga := d.Texts[key]
	runes := []rune(text)
	if index < 0 {
		return nil, ErrIndexOutOfRange
	}
	if index > 0 {
		vis := 0
		for i := range rga.Vertices {
			if !rga.Vertices[i].Deleted {
				vis++
			}
		}
		if index > vis {
			return nil, ErrIndexOutOfRange
		}
	}

	ops := make([]OpEntry, 0, len(runes))
	for i, ch := range runes {
		seq, ts, opID := d.nextOpBaseLocked()
		vx, err := rga.insertAtVertex(index+i, ch, ts)
		if err != nil {
			return ops, err
		}
		vxCopy := vx
		op := OpEntry{
			OpID:       opID,
			NodeID:     d.NodeID,
			Seq:        seq,
			Kind:       OpTextVertex,
			Key:        key,
			TextVertex: &vxCopy,
			Timestamp:  ts,
		}
		d.recordOpLocked(op)
		ops = append(ops, op)
	}
	if len(ops) > 0 {
		d.markTextDirtyLocked()
	}
	return ops, nil
}

// DeleteText tombstones length visible characters starting at 0-based index in a named RGAText field,
// emitting causal OpTextVertex tombstone entries (`Deleted: true`) for idempotent replication.
func (d *Document) DeleteText(key string, index, length int) ([]OpEntry, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.ensureInitLocked()

	if index < 0 || length < 0 {
		return nil, ErrIndexOutOfRange
	}
	rga := d.Texts[key]
	if rga == nil {
		if index == 0 && length == 0 {
			return nil, nil
		}
		return nil, ErrIndexOutOfRange
	}
	tombstones, err := rga.DeleteRange(index, length)
	if err != nil {
		return nil, err
	}
	if len(tombstones) == 0 {
		return nil, nil
	}

	ops := make([]OpEntry, 0, len(tombstones))
	for i := range tombstones {
		seq, ts, opID := d.nextOpBaseLocked()
		vxCopy := tombstones[i]
		op := OpEntry{
			OpID:       opID,
			NodeID:     d.NodeID,
			Seq:        seq,
			Kind:       OpTextVertex,
			Key:        key,
			TextVertex: &vxCopy,
			Timestamp:  ts,
		}
		d.recordOpLocked(op)
		ops = append(ops, op)
	}
	d.markTextDirtyLocked()
	return ops, nil
}

// TextValue returns the converged string content of a named RGAText field.
func (d *Document) TextValue(key string) string {
	d.mu.RLock()
	defer d.mu.RUnlock()
	t := d.Texts[key]
	if t == nil {
		return ""
	}
	return t.String()
}

func (d *Document) requiresFullStateRLocked(peerClock VectorClock) bool {
	for nodeID, compactedSeq := range d.Compacted {
		if compactedSeq > 0 && peerClock[nodeID] < compactedSeq {
			return true
		}
	}
	return false
}

func (d *Document) exportSnapshotRLocked() *DocumentSnapshot {
	regs := make(map[string]LWWRegister, len(d.Registers))
	for k, v := range d.Registers {
		regs[k] = v
	}
	counters := make(map[string]*PNCounter, len(d.Counters))
	for k, v := range d.Counters {
		if v != nil {
			counters[k] = v.Clone()
		}
	}
	sets := make(map[string]*ORSet, len(d.Sets))
	for k, v := range d.Sets {
		if v != nil {
			sets[k] = v.Clone()
		}
	}
	awSets := make(map[string]*AWSet, len(d.AWSets))
	for k, v := range d.AWSets {
		if v != nil {
			awSets[k] = v.Clone()
		}
	}
	texts := make(map[string]*RGAText, len(d.Texts))
	for k, v := range d.Texts {
		if v != nil {
			texts[k] = v.Clone()
		}
	}
	return &DocumentSnapshot{
		DocID:          d.DocID,
		VClock:         d.VClock.Clone(),
		CompactedClock: d.Compacted.Clone(),
		Registers:      regs,
		Counters:       counters,
		Sets:           sets,
		AWSets:         awSets,
		Texts:          texts,
	}
}

func (d *Document) buildDeltaBatchRLocked(peerClock VectorClock, digest string) DeltaBatch {
	if d.requiresFullStateRLocked(peerClock) {
		snap := d.exportSnapshotRLocked()
		return DeltaBatch{
			DocID:             d.DocID,
			FromNodeID:        d.NodeID,
			Clock:             d.VClock.Clone(),
			CompactedClock:    d.Compacted.Clone(),
			MerkleDigest:      digest,
			FullStateRequired: true,
			StateSnapshot:     snap,
		}
	}

	totalOps := 0
	for _, nodeID := range d.nodeIDs {
		nodeOps := d.opsByNode[nodeID]
		n := len(nodeOps)
		if n == 0 {
			continue
		}
		peerSeq := peerClock[nodeID]
		if nodeOps[n-1].Seq <= peerSeq {
			continue
		}
		if peerSeq == 0 || nodeOps[0].Seq > peerSeq {
			totalOps += n
			continue
		}
		startIdx := sort.Search(n, func(i int) bool {
			return nodeOps[i].Seq > peerSeq
		})
		totalOps += n - startIdx
	}

	var ops []OpEntry
	if totalOps > 0 {
		ops = make([]OpEntry, 0, totalOps)
		for _, nodeID := range d.nodeIDs {
			nodeOps := d.opsByNode[nodeID]
			n := len(nodeOps)
			if n == 0 {
				continue
			}
			peerSeq := peerClock[nodeID]
			if nodeOps[n-1].Seq <= peerSeq {
				continue
			}
			startIdx := 0
			if peerSeq > 0 && nodeOps[0].Seq <= peerSeq {
				startIdx = sort.Search(n, func(i int) bool {
					return nodeOps[i].Seq > peerSeq
				})
			}
			ops = append(ops, nodeOps[startIdx:]...)
		}
	}

	var compactedClone VectorClock
	if len(d.Compacted) > 0 {
		compactedClone = d.Compacted.Clone()
	}

	return DeltaBatch{
		DocID:          d.DocID,
		FromNodeID:     d.NodeID,
		Clock:          d.VClock.Clone(),
		CompactedClock: compactedClone,
		MerkleDigest:   digest,
		Ops:            ops,
	}
}

// ExportDeltaSince returns all causal operations unseen by peerClock in O(log N_r + Delta) time,
// or seamlessly embeds a full StateSnapshot if peerClock trails behind CompactOpLog watermarks.
func (d *Document) ExportDeltaSince(peerClock VectorClock) DeltaBatch {
	d.mu.RLock()
	if d.isCleanForReadRLocked() {
		batch := d.buildDeltaBatchRLocked(peerClock, d.cachedDigest)
		d.mu.RUnlock()
		return batch
	}
	d.mu.RUnlock()

	d.mu.Lock()
	defer d.mu.Unlock()
	d.ensureInitLocked()
	digest := d.computeMerkleDigestLocked()
	return d.buildDeltaBatchRLocked(peerClock, digest)
}

func integrateRGAVerticesLocked(rga *RGAText, vxs []RGAVertex) {
	if len(vxs) == 0 {
		return
	}
	if len(vxs) > 1 {
		sort.Slice(vxs, func(i, j int) bool {
			return vxs[i].ID.Compare(vxs[j].ID) < 0
		})
	}

	existing := make(map[HLCTimestamp]struct{}, len(rga.Vertices)+len(vxs))
	orphanParents := make(map[HLCTimestamp]struct{})
	for i := range rga.Vertices {
		existing[rga.Vertices[i].ID] = struct{}{}
	}
	for i := range rga.Vertices {
		after := rga.Vertices[i].AfterID
		if !after.IsZero() {
			if _, ok := existing[after]; !ok {
				orphanParents[after] = struct{}{}
			}
		}
	}

	needFullMerge := false
	for _, vx := range vxs {
		if _, resolvesOrphan := orphanParents[vx.ID]; resolvesOrphan {
			needFullMerge = true
			break
		}
		if !vx.AfterID.IsZero() {
			if _, hasParent := existing[vx.AfterID]; !hasParent {
				// Tombstone for already-present vertex does not need AfterID lookup if ID exists
				if _, hasSelf := existing[vx.ID]; !hasSelf {
					needFullMerge = true
					break
				}
			}
		}
		existing[vx.ID] = struct{}{}
	}

	if needFullMerge {
		rga.Merge(&RGAText{Vertices: vxs})
		return
	}
	for _, vx := range vxs {
		rga.InsertVertex(vx)
	}
}

func (d *Document) mergeSnapshotLocked(snap *DocumentSnapshot) bool {
	if snap == nil {
		return false
	}
	beforeDigest := d.computeMerkleDigestLocked()
	clockChanged := false

	for k, reg := range snap.Registers {
		if prev, ok := d.Registers[k]; !ok || reg.Timestamp.Compare(prev.Timestamp) > 0 {
			d.Registers[k] = reg
			d.markRegDirtyLocked()
		}
		if !reg.Timestamp.IsZero() {
			d.clock.Update(reg.Timestamp)
		}
	}
	for k, c := range snap.Counters {
		if c == nil {
			continue
		}
		if d.Counters[k] == nil {
			d.Counters[k] = NewPNCounter()
		}
		d.Counters[k].Merge(c)
		d.markCounterDirtyLocked()
	}
	for k, s := range snap.Sets {
		if s == nil {
			continue
		}
		if d.Sets[k] == nil {
			d.Sets[k] = NewORSet()
		}
		d.Sets[k].Merge(s)
		d.markSetDirtyLocked()
	}
	for k, aw := range snap.AWSets {
		if aw == nil {
			continue
		}
		if d.AWSets[k] == nil {
			d.AWSets[k] = NewAWSet()
		}
		d.AWSets[k].Merge(aw)
		d.markAWSetDirtyLocked()
	}
	for k, t := range snap.Texts {
		if t == nil {
			continue
		}
		if d.Texts[k] == nil {
			d.Texts[k] = NewRGAText()
		}
		d.Texts[k].Merge(t)
		for _, vx := range t.Vertices {
			if !vx.ID.IsZero() {
				d.clock.Update(vx.ID)
			}
		}
		d.markTextDirtyLocked()
	}

	for nodeID, snapSeq := range snap.VClock {
		if snapSeq == 0 {
			continue
		}
		localContig := d.contiguousWatermarkLocked(nodeID)
		if snapSeq > d.VClock[nodeID] {
			d.VClock[nodeID] = snapSeq
			clockChanged = true
		}
		// If this replica jumped past unseen ops via snapshot, record the snapshot watermark in Compacted
		// so downstream multi-hop peers trailing behind snapSeq also receive a full-state snapshot.
		if snapSeq > localContig && snapSeq > d.Compacted[nodeID] {
			d.Compacted[nodeID] = snapSeq
		}
	}
	for nodeID, compSeq := range snap.CompactedClock {
		localContig := d.contiguousWatermarkLocked(nodeID)
		if compSeq > localContig && compSeq > d.Compacted[nodeID] {
			d.Compacted[nodeID] = compSeq
		}
	}

	afterDigest := d.computeMerkleDigestLocked()
	return clockChanged || beforeDigest != afterDigest
}

// ApplyDelta applies a DeltaBatch from a remote replica idempotently and returns the number of newly applied operations.
func (d *Document) ApplyDelta(batch DeltaBatch) int {
	applied, _ := d.ApplyDeltaChecked(batch)
	return applied
}

// ApplyDeltaChecked validates payload limits (when MaxPayloadBytes > 0) and applies batch idempotently.
func (d *Document) ApplyDeltaChecked(batch DeltaBatch) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.ensureInitLocked()

	if d.opts.MaxPayloadBytes > 0 {
		for _, op := range batch.Ops {
			if err := d.checkOpPayloadLocked(op); err != nil {
				return 0, err
			}
		}
	}

	applied := 0
	if batch.StateSnapshot != nil {
		if d.mergeSnapshotLocked(batch.StateSnapshot) {
			applied++
		}
	}

	var pendingText map[string][]RGAVertex

	for _, op := range batch.Ops {
		if d.isOpAlreadySeenLocked(op) {
			continue
		}
		switch op.Kind {
		case OpSetRegister:
			prev, exists := d.Registers[op.Key]
			if !exists || op.Timestamp.Compare(prev.Timestamp) >= 0 {
				d.Registers[op.Key] = LWWRegister{Value: op.Value, Timestamp: op.Timestamp}
				d.markRegDirtyLocked()
			}
		case OpIncCounter:
			if d.Counters[op.Key] == nil {
				d.Counters[op.Key] = NewPNCounter()
			}
			d.Counters[op.Key].Increment(op.NodeID, op.Delta)
			d.markCounterDirtyLocked()
		case OpSetAdd:
			if d.Sets[op.Key] == nil {
				d.Sets[op.Key] = NewORSet()
			}
			for _, tag := range op.Tags {
				d.Sets[op.Key].AddWithTag(op.Element, tag)
			}
			d.markSetDirtyLocked()
		case OpSetRemove:
			if d.Sets[op.Key] == nil {
				d.Sets[op.Key] = NewORSet()
			}
			d.Sets[op.Key].RemoveTags(op.Element, op.Tags)
			d.markSetDirtyLocked()
		case OpAWSetDelta:
			if d.AWSets[op.Key] == nil {
				d.AWSets[op.Key] = NewAWSet()
			}
			d.AWSets[op.Key].Merge(op.AWDelta)
			d.markAWSetDirtyLocked()
		case OpTextVertex:
			if op.TextVertex != nil {
				if pendingText == nil {
					pendingText = make(map[string][]RGAVertex)
				}
				pendingText[op.Key] = append(pendingText[op.Key], *op.TextVertex)
			}
		}
		d.recordOpLocked(op)
		applied++
	}

	for key, vxs := range pendingText {
		if d.Texts[key] == nil {
			d.Texts[key] = NewRGAText()
		}
		integrateRGAVerticesLocked(d.Texts[key], vxs)
		d.markTextDirtyLocked()
	}
	d.VClock.Merge(batch.Clock)
	return applied, nil
}

// Merge performs a full state-based + op-log merge with another Document replica.
func (d *Document) Merge(other *Document) {
	if other == nil || other == d {
		return
	}
	batch := other.ExportDeltaSince(nil)
	other.mu.RLock()
	snap := other.exportSnapshotRLocked()
	other.mu.RUnlock()

	d.ApplyDelta(batch)

	d.mu.Lock()
	defer d.mu.Unlock()
	d.ensureInitLocked()
	d.mergeSnapshotLocked(snap)
}

// SnapshotSyncMeta returns an atomic snapshot of (DocID, VClock, CompactedClock, MerkleDigest) for wire anti-entropy.
func (d *Document) SnapshotSyncMeta() (docID string, vclock VectorClock, compacted VectorClock, digest string) {
	d.mu.RLock()
	if d.isCleanForReadRLocked() {
		docID = d.DocID
		vclock = d.VClock.Clone()
		if len(d.Compacted) > 0 {
			compacted = d.Compacted.Clone()
		}
		digest = d.cachedDigest
		d.mu.RUnlock()
		return
	}
	d.mu.RUnlock()

	d.mu.Lock()
	defer d.mu.Unlock()
	d.ensureInitLocked()
	docID = d.DocID
	vclock = d.VClock.Clone()
	if len(d.Compacted) > 0 {
		compacted = d.Compacted.Clone()
	}
	digest = d.computeMerkleDigestLocked()
	return
}

// ExportSnapshot returns a deep-cloned full-state DocumentSnapshot of the Document.
func (d *Document) ExportSnapshot() *DocumentSnapshot {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.exportSnapshotRLocked()
}

func (d *Document) cloneForNode(nodeID string, opts DocumentOptions) *Document {
	d.mu.RLock()
	snap := d.exportSnapshotRLocked()
	compacted := d.Compacted.Clone()
	opsCopy := make([]OpEntry, len(d.OpLog))
	copy(opsCopy, d.OpLog)
	d.mu.RUnlock()

	out := NewDocumentWithOptions(snap.DocID, nodeID, opts)
	out.mu.Lock()
	defer out.mu.Unlock()
	out.ensureInitLocked()
	// Restore state fields directly while preserving exact Compacted + OpLog tail.
	for k, v := range snap.Registers {
		out.Registers[k] = v
		if !v.Timestamp.IsZero() {
			out.clock.Update(v.Timestamp)
		}
	}
	for k, v := range snap.Counters {
		out.Counters[k] = v
	}
	for k, v := range snap.Sets {
		out.Sets[k] = v
	}
	for k, v := range snap.AWSets {
		out.AWSets[k] = v
	}
	for k, v := range snap.Texts {
		out.Texts[k] = v
		for _, vx := range v.Vertices {
			if !vx.ID.IsZero() {
				out.clock.Update(vx.ID)
			}
		}
	}
	out.VClock = snap.VClock.Clone()
	out.Compacted = compacted
	for _, op := range opsCopy {
		out.recordOpLocked(op)
	}
	out.markAllDirtyLocked()
	return out
}

// SnapshotMap returns a materialized JSON-friendly view of all CRDT fields in the document.
func (d *Document) SnapshotMap() map[string]any {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.snapshotMapLocked()
}

func (d *Document) snapshotMapLocked() map[string]any {
	regs := make(map[string]any, len(d.Registers))
	for k, v := range d.Registers {
		regs[k] = v.Value
	}
	counters := make(map[string]int64, len(d.Counters))
	for k, v := range d.Counters {
		if v != nil {
			counters[k] = v.Value()
		}
	}
	sets := make(map[string][]string, len(d.Sets))
	for k, v := range d.Sets {
		if v != nil {
			sets[k] = v.Elements()
		}
	}
	texts := make(map[string]string, len(d.Texts))
	for k, v := range d.Texts {
		if v != nil {
			texts[k] = v.String()
		}
	}
	out := map[string]any{
		"doc_id":    d.DocID,
		"registers": regs,
		"counters":  counters,
		"sets":      sets,
		"texts":     texts,
	}
	if len(d.AWSets) > 0 {
		awSets := make(map[string][]string, len(d.AWSets))
		for k, v := range d.AWSets {
			if v != nil {
				awSets[k] = v.Elements()
			}
		}
		out["aw_sets"] = awSets
	}
	return out
}

// MerkleDigest returns a deterministic SHA-256 hex digest of the document's converged state for anti-entropy checks.
// Returns the cached digest in O(1) with 0 allocations when no mutations occurred since the previous computation.
func (d *Document) MerkleDigest() string {
	d.mu.RLock()
	if d.sectionInited && !d.digestDirty && d.cachedDigest != "" {
		res := d.cachedDigest
		d.mu.RUnlock()
		return res
	}
	d.mu.RUnlock()

	d.mu.Lock()
	defer d.mu.Unlock()
	d.ensureInitLocked()
	return d.computeMerkleDigestLocked()
}

func hashWriteString(h hash.Hash, buf *[256]byte, s string) {
	var lenBuf [8]byte
	binary.BigEndian.PutUint64(lenBuf[:], uint64(len(s)))
	_, _ = h.Write(lenBuf[:])
	for len(s) > 0 {
		n := copy(buf[:], s)
		_, _ = h.Write(buf[:n])
		s = s[n:]
	}
}

func hashWriteCanonicalAny(h hash.Hash, strBuf *[256]byte, numBuf *[64]byte, v any) {
	switch x := v.(type) {
	case nil:
		strBuf[0] = '0'
		_, _ = h.Write(strBuf[:1])
	case bool:
		strBuf[0] = 'b'
		if x {
			strBuf[1] = 1
		} else {
			strBuf[1] = 0
		}
		_, _ = h.Write(strBuf[:2])
	case string:
		strBuf[0] = 's'
		_, _ = h.Write(strBuf[:1])
		hashWriteString(h, strBuf, x)
	case int:
		b := append(numBuf[:0], 'n')
		b = strconv.AppendInt(b, int64(x), 10)
		_, _ = h.Write(b)
	case int64:
		b := append(numBuf[:0], 'n')
		b = strconv.AppendInt(b, x, 10)
		_, _ = h.Write(b)
	case int32:
		b := append(numBuf[:0], 'n')
		b = strconv.AppendInt(b, int64(x), 10)
		_, _ = h.Write(b)
	case int16:
		b := append(numBuf[:0], 'n')
		b = strconv.AppendInt(b, int64(x), 10)
		_, _ = h.Write(b)
	case int8:
		b := append(numBuf[:0], 'n')
		b = strconv.AppendInt(b, int64(x), 10)
		_, _ = h.Write(b)
	case uint:
		b := append(numBuf[:0], 'n')
		b = strconv.AppendUint(b, uint64(x), 10)
		_, _ = h.Write(b)
	case uint64:
		b := append(numBuf[:0], 'n')
		b = strconv.AppendUint(b, x, 10)
		_, _ = h.Write(b)
	case uint32:
		b := append(numBuf[:0], 'n')
		b = strconv.AppendUint(b, uint64(x), 10)
		_, _ = h.Write(b)
	case uint16:
		b := append(numBuf[:0], 'n')
		b = strconv.AppendUint(b, uint64(x), 10)
		_, _ = h.Write(b)
	case uint8:
		b := append(numBuf[:0], 'n')
		b = strconv.AppendUint(b, uint64(x), 10)
		_, _ = h.Write(b)
	case float64:
		b := append(numBuf[:0], 'n')
		if !math.IsNaN(x) && !math.IsInf(x, 0) && x == math.Trunc(x) && x >= -9007199254740992 && x <= 9007199254740992 {
			b = strconv.AppendInt(b, int64(x), 10)
		} else {
			b = strconv.AppendFloat(b, x, 'g', -1, 64)
		}
		_, _ = h.Write(b)
	case float32:
		f := float64(x)
		b := append(numBuf[:0], 'n')
		if !math.IsNaN(f) && !math.IsInf(f, 0) && f == math.Trunc(f) && f >= -16777216 && f <= 16777216 {
			b = strconv.AppendInt(b, int64(f), 10)
		} else {
			b = strconv.AppendFloat(b, f, 'g', -1, 32)
		}
		_, _ = h.Write(b)
	default:
		strBuf[0] = 'j'
		_, _ = h.Write(strBuf[:1])
		raw, _ := json.Marshal(v)
		var lenBuf [8]byte
		binary.BigEndian.PutUint64(lenBuf[:], uint64(len(raw)))
		_, _ = h.Write(lenBuf[:])
		_, _ = h.Write(raw)
	}
}

func sortedKeysFromMap[V any](m map[string]V, stack *[16]string) []string {
	n := len(m)
	if n == 0 {
		return nil
	}
	var keys []string
	if n <= len(stack) {
		keys = stack[:0]
	} else {
		keys = make([]string, 0, n)
	}
	for k := range m {
		keys = append(keys, k)
	}
	if len(keys) > 1 {
		sort.Strings(keys)
	}
	return keys
}

func (d *Document) computeMerkleDigestLocked() string {
	if d.sectionInited && !d.digestDirty && d.cachedDigest != "" {
		return d.cachedDigest
	}

	var strBuf [256]byte
	var numBuf [64]byte
	var keyStack [16]string
	var lenBuf [8]byte

	if d.regDirty || !d.sectionInited {
		h := sha256.New()
		keys := sortedKeysFromMap(d.Registers, &keyStack)
		binary.BigEndian.PutUint64(lenBuf[:], uint64(len(keys)))
		_, _ = h.Write(lenBuf[:])
		for _, k := range keys {
			hashWriteString(h, &strBuf, k)
			hashWriteCanonicalAny(h, &strBuf, &numBuf, d.Registers[k].Value)
		}
		_ = h.Sum(d.regHash[:0])
		d.regDirty = false
	}

	if d.counterDirty || !d.sectionInited {
		h := sha256.New()
		keys := sortedKeysFromMap(d.Counters, &keyStack)
		binary.BigEndian.PutUint64(lenBuf[:], uint64(len(keys)))
		_, _ = h.Write(lenBuf[:])
		for _, k := range keys {
			hashWriteString(h, &strBuf, k)
			var val int64
			if c := d.Counters[k]; c != nil {
				val = c.Value()
			}
			binary.BigEndian.PutUint64(lenBuf[:], uint64(val))
			_, _ = h.Write(lenBuf[:])
		}
		_ = h.Sum(d.counterHash[:0])
		d.counterDirty = false
	}

	if d.setDirty || !d.sectionInited {
		h := sha256.New()
		keys := sortedKeysFromMap(d.Sets, &keyStack)
		binary.BigEndian.PutUint64(lenBuf[:], uint64(len(keys)))
		_, _ = h.Write(lenBuf[:])
		for _, k := range keys {
			hashWriteString(h, &strBuf, k)
			var elems []string
			if s := d.Sets[k]; s != nil {
				elems = s.Elements()
			}
			binary.BigEndian.PutUint64(lenBuf[:], uint64(len(elems)))
			_, _ = h.Write(lenBuf[:])
			for _, elem := range elems {
				hashWriteString(h, &strBuf, elem)
			}
		}
		_ = h.Sum(d.setHash[:0])
		d.setDirty = false
	}

	if d.awSetDirty || !d.sectionInited {
		h := sha256.New()
		keys := sortedKeysFromMap(d.AWSets, &keyStack)
		// Only hash AWSets with non-nil entries; canonicalize by active elements so empty removed keys also converge.
		activeKeys := 0
		for _, k := range keys {
			if s := d.AWSets[k]; s != nil && len(s.Entries) > 0 {
				activeKeys++
			}
		}
		binary.BigEndian.PutUint64(lenBuf[:], uint64(activeKeys))
		_, _ = h.Write(lenBuf[:])
		for _, k := range keys {
			s := d.AWSets[k]
			if s == nil || len(s.Entries) == 0 {
				continue
			}
			elems := s.Elements()
			hashWriteString(h, &strBuf, k)
			binary.BigEndian.PutUint64(lenBuf[:], uint64(len(elems)))
			_, _ = h.Write(lenBuf[:])
			for _, elem := range elems {
				hashWriteString(h, &strBuf, elem)
			}
		}
		_ = h.Sum(d.awSetHash[:0])
		d.awSetDirty = false
	}

	if d.textDirty || !d.sectionInited {
		h := sha256.New()
		keys := sortedKeysFromMap(d.Texts, &keyStack)
		binary.BigEndian.PutUint64(lenBuf[:], uint64(len(keys)))
		_, _ = h.Write(lenBuf[:])
		for _, k := range keys {
			hashWriteString(h, &strBuf, k)
			var charCount uint64
			if t := d.Texts[k]; t != nil {
				for i := range t.Vertices {
					if !t.Vertices[i].Deleted {
						charCount++
					}
				}
				binary.BigEndian.PutUint64(lenBuf[:], charCount)
				_, _ = h.Write(lenBuf[:])
				var runeBuf [4]byte
				for i := range t.Vertices {
					if !t.Vertices[i].Deleted {
						binary.BigEndian.PutUint32(runeBuf[:], uint32(t.Vertices[i].Value))
						_, _ = h.Write(runeBuf[:])
					}
				}
			} else {
				binary.BigEndian.PutUint64(lenBuf[:], 0)
				_, _ = h.Write(lenBuf[:])
			}
		}
		_ = h.Sum(d.textHash[:0])
		d.textDirty = false
	}

	root := sha256.New()
	_, _ = root.Write([]byte("RCRD-MERKLE-V2:"))
	hashWriteString(root, &strBuf, d.DocID)
	_, _ = root.Write(d.regHash[:])
	_, _ = root.Write(d.counterHash[:])
	_, _ = root.Write(d.setHash[:])
	_, _ = root.Write(d.awSetHash[:])
	_, _ = root.Write(d.textHash[:])

	var rootSum [32]byte
	_ = root.Sum(rootSum[:0])
	var hexBuf [64]byte
	hex.Encode(hexBuf[:], rootSum[:])

	d.cachedDigest = string(hexBuf[:])
	d.digestDirty = false
	d.sectionInited = true
	return d.cachedDigest
}

// merkleDigestLocked preserves internal helper compatibility when caller holds d.mu.Lock().
func (d *Document) merkleDigestLocked() string {
	d.ensureInitLocked()
	return d.computeMerkleDigestLocked()
}
