package crdt

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidTimestamp = errors.New("crdt: invalid HLC timestamp")
	ErrIndexOutOfRange  = errors.New("crdt: index out of range")
)

// ============================================================================
// Hybrid Logical Clock (HLC) & Vector Clock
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
	keys := make(map[string]struct{}, len(vc)+len(other))
	for k := range vc {
		keys[k] = struct{}{}
	}
	for k := range other {
		keys[k] = struct{}{}
	}
	for k := range keys {
		va := vc[k]
		vb := other[k]
		if va < vb {
			less = true
		} else if va > vb {
			greater = true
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
// 3. ORSet (Observed-Remove / Add-Wins Set CRDT)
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
	s.Seq[nodeID]++
	tag := fmt.Sprintf("%s#%d", nodeID, s.Seq[nodeID])
	s.AddWithTag(elem, tag)
	return tag
}

// AddWithTag inserts elem with an explicit causal tag if not already tombstoned.
func (s *ORSet) AddWithTag(elem, tag string) {
	if _, dead := s.Tombstones[tag]; dead {
		return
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
	for _, tag := range tags {
		s.Tombstones[tag] = struct{}{}
		if s.Entries[elem] != nil {
			delete(s.Entries[elem], tag)
		}
	}
	if len(s.Entries[elem]) == 0 {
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

// InsertAt inserts rune ch at 0-based visible character index using timestamp ts.
func (r *RGAText) InsertAt(index int, ch rune, ts HLCTimestamp) (HLCTimestamp, error) {
	if index < 0 {
		return HLCTimestamp{}, ErrIndexOutOfRange
	}
	var afterID HLCTimestamp
	if index > 0 {
		visibleCount := 0
		found := false
		for _, v := range r.Vertices {
			if !v.Deleted {
				visibleCount++
				if visibleCount == index {
					afterID = v.ID
					found = true
					break
				}
			}
		}
		if !found {
			return HLCTimestamp{}, ErrIndexOutOfRange
		}
	}
	r.InsertVertex(RGAVertex{
		ID:      ts,
		AfterID: afterID,
		Value:   ch,
		Deleted: false,
	})
	return ts, nil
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
func (r *RGAText) InsertVertex(vx RGAVertex) {
	for i := range r.Vertices {
		if r.Vertices[i].ID.Compare(vx.ID) == 0 {
			if vx.Deleted {
				r.Vertices[i].Deleted = true
			}
			return
		}
	}

	// Find anchor index (AfterID). If AfterID is zero, anchor is before index 0 (-1).
	anchorIdx := -1
	if !vx.AfterID.IsZero() {
		for i := range r.Vertices {
			if r.Vertices[i].ID.Compare(vx.AfterID) == 0 {
				anchorIdx = i
				break
			}
		}
	}

	// Scan right of anchorIdx: skip subtrees whose root has a higher HLCTimestamp than vx.ID
	insertPos := anchorIdx + 1
	allowedAnchors := map[string]bool{vx.AfterID.String(): true}
	for insertPos < len(r.Vertices) {
		cur := r.Vertices[insertPos]
		curAnchorKey := cur.AfterID.String()
		if !allowedAnchors[curAnchorKey] {
			break
		}
		if cur.AfterID.Compare(vx.AfterID) == 0 && cur.ID.Compare(vx.ID) < 0 {
			break
		}
		allowedAnchors[cur.ID.String()] = true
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

// DeleteByID tombstones the character with the given HLCTimestamp ID.
func (r *RGAText) DeleteByID(id HLCTimestamp) bool {
	for i := range r.Vertices {
		if r.Vertices[i].ID.Compare(id) == 0 {
			r.Vertices[i].Deleted = true
			return true
		}
	}
	return false
}

// String materializes the visible text of the RGAText sequence.
func (r *RGAText) String() string {
	var b strings.Builder
	for _, v := range r.Vertices {
		if !v.Deleted {
			b.WriteRune(v.Value)
		}
	}
	return b.String()
}

// Merge merges another RGAText replica deterministically regardless of vertex arrival order.
func (r *RGAText) Merge(other *RGAText) {
	if other == nil {
		return
	}
	// Collect union of all vertices and rebuild in topological + HLC order so out-of-order merges always converge.
	unionMap := make(map[string]RGAVertex, len(r.Vertices)+len(other.Vertices))
	for _, v := range r.Vertices {
		unionMap[v.ID.String()] = v
	}
	for _, v := range other.Vertices {
		k := v.ID.String()
		if existing, ok := unionMap[k]; ok {
			if v.Deleted {
				existing.Deleted = true
				unionMap[k] = existing
			}
		} else {
			unionMap[k] = v
		}
	}

	// Sort all vertices by ascending HLCTimestamp so parents (AfterID) are always inserted before children!
	all := make([]RGAVertex, 0, len(unionMap))
	for _, v := range unionMap {
		all = append(all, v)
	}
	sort.Slice(all, func(i, j int) bool {
		return all[i].ID.Compare(all[j].ID) < 0
	})

	rebuilt := NewRGAText()
	for _, v := range all {
		rebuilt.InsertVertex(v)
	}
	r.Vertices = rebuilt.Vertices
}

// Clone returns a deep copy of RGAText.
func (r *RGAText) Clone() *RGAText {
	out := NewRGAText()
	out.Vertices = append(out.Vertices, r.Vertices...)
	return out
}

// ============================================================================
// 5. Multi-Master CRDT Document & Anti-Entropy Delta Engine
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
	TextVertex *RGAVertex   `json:"text_vertex,omitempty"`
	Timestamp  HLCTimestamp `json:"timestamp"`
}

// DeltaBatch carries a causal slice of CRDT operations between peers or browser clients.
type DeltaBatch struct {
	DocID        string      `json:"doc_id"`
	FromNodeID   string      `json:"from_node_id"`
	Clock        VectorClock `json:"clock"`
	MerkleDigest string      `json:"merkle_digest"`
	Ops          []OpEntry   `json:"ops"`
}

// Document is a multi-master CRDT document combining LWWRegisters, PNCounters, ORSets, and RGATexts.
type Document struct {
	mu        sync.RWMutex
	DocID     string                  `json:"doc_id"`
	NodeID    string                  `json:"node_id"`
	clock     *HLC                    `json:"-"`
	VClock    VectorClock             `json:"vclock"`
	Registers map[string]LWWRegister  `json:"registers"`
	Counters  map[string]*PNCounter   `json:"counters"`
	Sets      map[string]*ORSet       `json:"sets"`
	Texts     map[string]*RGAText     `json:"texts"`
	OpLog     []OpEntry               `json:"op_log"`
	seenOps   map[string]struct{}     `json:"-"`
}

// NewDocument creates a new multi-master CRDT Document for docID on replica nodeID.
func NewDocument(docID, nodeID string) *Document {
	if strings.TrimSpace(docID) == "" {
		docID = "doc-default"
	}
	if strings.TrimSpace(nodeID) == "" {
		nodeID = "node-1"
	}
	return &Document{
		DocID:     strings.TrimSpace(docID),
		NodeID:    strings.TrimSpace(nodeID),
		clock:     NewHLC(nodeID),
		VClock:    make(VectorClock),
		Registers: make(map[string]LWWRegister),
		Counters:  make(map[string]*PNCounter),
		Sets:      make(map[string]*ORSet),
		Texts:     make(map[string]*RGAText),
		seenOps:   make(map[string]struct{}),
	}
}

func (d *Document) nextOpBaseLocked() (uint64, HLCTimestamp, string) {
	seq := d.VClock.Increment(d.NodeID)
	ts := d.clock.Now()
	opID := fmt.Sprintf("%s:%d", d.NodeID, seq)
	return seq, ts, opID
}

func (d *Document) recordOpLocked(op OpEntry) {
	if d.seenOps == nil {
		d.seenOps = make(map[string]struct{})
	}
	if _, exists := d.seenOps[op.OpID]; exists {
		return
	}
	d.seenOps[op.OpID] = struct{}{}
	d.OpLog = append(d.OpLog, op)
	if op.Seq > d.VClock[op.NodeID] {
		d.VClock[op.NodeID] = op.Seq
	}
	if !op.Timestamp.IsZero() {
		d.clock.Update(op.Timestamp)
	}
}

// SetRegister sets an LWW register field on the document.
func (d *Document) SetRegister(key string, value any) OpEntry {
	d.mu.Lock()
	defer d.mu.Unlock()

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
	return op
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
	d.mu.Lock()
	defer d.mu.Unlock()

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
	return op
}

// RemoveSetElement removes observed tags of elem from a named ORSet field.
func (d *Document) RemoveSetElement(key, elem string) OpEntry {
	d.mu.Lock()
	defer d.mu.Unlock()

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

// InsertText inserts text at visible index in a named RGAText collaborative field.
func (d *Document) InsertText(key string, index int, text string) ([]OpEntry, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.Texts[key] == nil {
		d.Texts[key] = NewRGAText()
	}
	rga := d.Texts[key]
	runes := []rune(text)
	ops := make([]OpEntry, 0, len(runes))
	for i, ch := range runes {
		seq, ts, opID := d.nextOpBaseLocked()
		if _, err := rga.InsertAt(index+i, ch, ts); err != nil {
			return ops, err
		}
		var inserted RGAVertex
		for _, vx := range rga.Vertices {
			if vx.ID.Compare(ts) == 0 {
				inserted = vx
				break
			}
		}
		vxCopy := inserted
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

// ExportDeltaSince returns all causal operations unseen by peerClock along with the local VectorClock and MerkleDigest.
func (d *Document) ExportDeltaSince(peerClock VectorClock) DeltaBatch {
	d.mu.RLock()
	defer d.mu.RUnlock()

	var ops []OpEntry
	for _, op := range d.OpLog {
		if op.Seq > peerClock[op.NodeID] {
			ops = append(ops, op)
		}
	}
	return DeltaBatch{
		DocID:        d.DocID,
		FromNodeID:   d.NodeID,
		Clock:        d.VClock.Clone(),
		MerkleDigest: d.merkleDigestLocked(),
		Ops:          ops,
	}
}

// ApplyDelta applies a DeltaBatch from a remote replica idempotently and returns the number of newly applied operations.
func (d *Document) ApplyDelta(batch DeltaBatch) int {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.seenOps == nil {
		d.seenOps = make(map[string]struct{})
	}
	applied := 0
	var pendingText map[string][]RGAVertex

	for _, op := range batch.Ops {
		if _, seen := d.seenOps[op.OpID]; seen {
			continue
		}
		switch op.Kind {
		case OpSetRegister:
			prev, exists := d.Registers[op.Key]
			if !exists || op.Timestamp.Compare(prev.Timestamp) >= 0 {
				d.Registers[op.Key] = LWWRegister{Value: op.Value, Timestamp: op.Timestamp}
			}
		case OpIncCounter:
			if d.Counters[op.Key] == nil {
				d.Counters[op.Key] = NewPNCounter()
			}
			d.Counters[op.Key].Increment(op.NodeID, op.Delta)
		case OpSetAdd:
			if d.Sets[op.Key] == nil {
				d.Sets[op.Key] = NewORSet()
			}
			for _, tag := range op.Tags {
				d.Sets[op.Key].AddWithTag(op.Element, tag)
			}
		case OpSetRemove:
			if d.Sets[op.Key] == nil {
				d.Sets[op.Key] = NewORSet()
			}
			d.Sets[op.Key].RemoveTags(op.Element, op.Tags)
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
		other := &RGAText{Vertices: vxs}
		d.Texts[key].Merge(other)
	}
	d.VClock.Merge(batch.Clock)
	return applied
}

// Merge performs a full state-based + op-log merge with another Document replica.
func (d *Document) Merge(other *Document) {
	if other == nil {
		return
	}
	other.mu.RLock()
	batch := other.ExportDeltaSince(nil)
	otherRegs := make(map[string]LWWRegister, len(other.Registers))
	for k, v := range other.Registers {
		otherRegs[k] = v
	}
	otherCounters := make(map[string]*PNCounter, len(other.Counters))
	for k, v := range other.Counters {
		otherCounters[k] = v.Clone()
	}
	otherSets := make(map[string]*ORSet, len(other.Sets))
	for k, v := range other.Sets {
		otherSets[k] = v.Clone()
	}
	otherTexts := make(map[string]*RGAText, len(other.Texts))
	for k, v := range other.Texts {
		otherTexts[k] = v.Clone()
	}
	other.mu.RUnlock()

	d.ApplyDelta(batch)

	d.mu.Lock()
	defer d.mu.Unlock()
	for k, reg := range otherRegs {
		if prev, ok := d.Registers[k]; !ok || reg.Timestamp.Compare(prev.Timestamp) > 0 {
			d.Registers[k] = reg
		}
	}
	for k, c := range otherCounters {
		if d.Counters[k] == nil {
			d.Counters[k] = NewPNCounter()
		}
		d.Counters[k].Merge(c)
	}
	for k, s := range otherSets {
		if d.Sets[k] == nil {
			d.Sets[k] = NewORSet()
		}
		d.Sets[k].Merge(s)
	}
	for k, t := range otherTexts {
		if d.Texts[k] == nil {
			d.Texts[k] = NewRGAText()
		}
		d.Texts[k].Merge(t)
	}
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
		counters[k] = v.Value()
	}
	sets := make(map[string][]string, len(d.Sets))
	for k, v := range d.Sets {
		sets[k] = v.Elements()
	}
	texts := make(map[string]string, len(d.Texts))
	for k, v := range d.Texts {
		texts[k] = v.String()
	}
	return map[string]any{
		"doc_id":    d.DocID,
		"registers": regs,
		"counters":  counters,
		"sets":      sets,
		"texts":     texts,
	}
}

// MerkleDigest returns a deterministic SHA-256 hex digest of the document's converged state for anti-entropy checks.
func (d *Document) MerkleDigest() string {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.merkleDigestLocked()
}

func (d *Document) merkleDigestLocked() string {
	raw, _ := json.Marshal(d.snapshotMapLocked())
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
