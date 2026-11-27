package realtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	// ErrInvalidChannel indicates an empty or malformed collaborative channel name.
	ErrInvalidChannel = errors.New("realtime: invalid presence/crdt channel name")
	// ErrInvalidClientID indicates an empty client_id on a presence operation.
	ErrInvalidClientID = errors.New("realtime: client_id is required for presence operation")
	// ErrMemberNotFound indicates the target client_id is not an active member of the channel.
	ErrMemberNotFound = errors.New("realtime: presence member not found in channel")
	// ErrUnsupportedCRDTOp indicates an unknown CRDT operation type.
	ErrUnsupportedCRDTOp = errors.New("realtime: unsupported CRDT operation")
)

// CursorPosition represents a collaborator's real-time cursor and selection coordinates
// (supporting both 2D viewport/canvas coordinates and text/code editor line/column/selection ranges).
type CursorPosition struct {
	X              float64 `json:"x,omitempty"`
	Y              float64 `json:"y,omitempty"`
	Line           int     `json:"line,omitempty"`
	Column         int     `json:"column,omitempty"`
	SelectionStart int     `json:"selection_start,omitempty"`
	SelectionEnd   int     `json:"selection_end,omitempty"`
	ElementID      string  `json:"element_id,omitempty"`
	Color          string  `json:"color,omitempty"`
}

// TypingState represents a collaborator's real-time typing indicator state within a channel.
type TypingState struct {
	IsTyping     bool      `json:"is_typing"`
	Field        string    `json:"field,omitempty"`
	DraftPreview string    `json:"draft_preview,omitempty"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// PresenceMember represents an active (or tombstoned) participant in a collaborative presence channel.
// Conflict resolution across cluster nodes uses Last-Write-Wins ordered by (Clock, UpdatedAtUnixNano, NodeID, ClientID).
type PresenceMember struct {
	ClientID          string          `json:"client_id"`
	UserID            string          `json:"user_id,omitempty"`
	Name              string          `json:"name,omitempty"`
	Role              string          `json:"role,omitempty"`
	Avatar            string          `json:"avatar,omitempty"`
	NodeID            string          `json:"node_id,omitempty"`
	Transport         string          `json:"transport,omitempty"` // "ws", "tcp", "udp", "http", "local"
	Status            string          `json:"status,omitempty"`    // "online", "idle", "away", "busy"
	Typing            TypingState     `json:"typing"`
	Cursor            *CursorPosition `json:"cursor,omitempty"`
	Meta              map[string]any  `json:"meta,omitempty"`
	Clock             uint64          `json:"clock"`
	JoinedAt          time.Time       `json:"joined_at"`
	UpdatedAt         time.Time       `json:"updated_at"`
	UpdatedAtUnixNano int64           `json:"updated_at_unix_nano"`
	Removed           bool            `json:"removed,omitempty"`
}

// Clone returns a deep copy of m.
func (m PresenceMember) Clone() PresenceMember {
	cp := m
	if m.Cursor != nil {
		curCopy := *m.Cursor
		cp.Cursor = &curCopy
	}
	if m.Meta != nil {
		cp.Meta = cloneAnyMap(m.Meta)
	}
	return cp
}

func memberWinsLWW(candidate, existing PresenceMember) bool {
	if candidate.Clock != existing.Clock {
		return candidate.Clock > existing.Clock
	}
	if candidate.UpdatedAtUnixNano != existing.UpdatedAtUnixNano {
		return candidate.UpdatedAtUnixNano > existing.UpdatedAtUnixNano
	}
	if candidate.NodeID != existing.NodeID {
		return candidate.NodeID > existing.NodeID
	}
	if candidate.Removed != existing.Removed {
		return candidate.Removed
	}
	return candidate.ClientID >= existing.ClientID
}

// ============================================================================
// Conflict-Free Replicated Data Types (LWW-Element-Map, PN-Counter, OR-Set, RGA)
// ============================================================================

// LWWMapEntry is a single entry in a Last-Write-Wins Element Map CRDT.
// Concurrent writes to the same key converge deterministically across all nodes by comparing
// (Clock, UpdatedAtUnixNano, NodeID, ClientID).
type LWWMapEntry struct {
	Key               string `json:"key"`
	Value             any    `json:"value,omitempty"`
	Clock             uint64 `json:"clock"`
	UpdatedAtUnixNano int64  `json:"updated_at_unix_nano"`
	NodeID            string `json:"node_id"`
	ClientID          string `json:"client_id,omitempty"`
	Tombstone         bool   `json:"tombstone,omitempty"`
}

func (e LWWMapEntry) Clone() LWWMapEntry {
	cp := e
	cp.Value = deepCopyJSONValue(e.Value)
	return cp
}

func lwwEntryWins(candidate, existing LWWMapEntry) bool {
	if candidate.Clock != existing.Clock {
		return candidate.Clock > existing.Clock
	}
	if candidate.UpdatedAtUnixNano != existing.UpdatedAtUnixNano {
		return candidate.UpdatedAtUnixNano > existing.UpdatedAtUnixNano
	}
	if candidate.NodeID != existing.NodeID {
		return candidate.NodeID > existing.NodeID
	}
	if candidate.ClientID != existing.ClientID {
		return candidate.ClientID > existing.ClientID
	}
	return candidate.Tombstone && !existing.Tombstone
}

// PNCounterState is a Positive-Negative Counter CRDT supporting commutative, idempotent
// increments and decrements across arbitrary cluster nodes and actors.
type PNCounterState struct {
	Name       string           `json:"name"`
	Increments map[string]int64 `json:"increments,omitempty"`
	Decrements map[string]int64 `json:"decrements,omitempty"`
}

// Value computes the converged net value (sum(Increments) - sum(Decrements)).
func (c PNCounterState) Value() int64 {
	var total int64
	for _, v := range c.Increments {
		total += v
	}
	for _, v := range c.Decrements {
		total -= v
	}
	return total
}

// Clone returns a deep copy of c.
func (c PNCounterState) Clone() PNCounterState {
	out := PNCounterState{
		Name:       c.Name,
		Increments: make(map[string]int64, len(c.Increments)),
		Decrements: make(map[string]int64, len(c.Decrements)),
	}
	for k, v := range c.Increments {
		out.Increments[k] = v
	}
	for k, v := range c.Decrements {
		out.Decrements[k] = v
	}
	return out
}

func mergePNCounter(dst *PNCounterState, incoming PNCounterState) bool {
	if dst.Increments == nil {
		dst.Increments = make(map[string]int64)
	}
	if dst.Decrements == nil {
		dst.Decrements = make(map[string]int64)
	}
	changed := false
	for actor, val := range incoming.Increments {
		if val > dst.Increments[actor] {
			dst.Increments[actor] = val
			changed = true
		}
	}
	for actor, val := range incoming.Decrements {
		if val > dst.Decrements[actor] {
			dst.Decrements[actor] = val
			changed = true
		}
	}
	return changed
}

// ORSetState is an Observed-Remove Set (Add-Wins Set) CRDT.
// Each element maps to a set of unique add tags (`Adds[elem][tag] = true`) and a set of
// observed tombstoned tags (`Removes[elem][tag] = true`). An element is present iff
// there exists at least one tag in `Adds[elem]` that is not in `Removes[elem]`.
type ORSetState struct {
	Name    string                       `json:"name"`
	Adds    map[string]map[string]bool   `json:"adds,omitempty"`
	Removes map[string]map[string]bool   `json:"removes,omitempty"`
}

// Elements returns the sorted list of currently active elements in the OR-Set.
func (s ORSetState) Elements() []string {
	var out []string
	for elem, addTags := range s.Adds {
		remTags := s.Removes[elem]
		active := false
		for tag := range addTags {
			if remTags == nil || !remTags[tag] {
				active = true
				break
			}
		}
		if active {
			out = append(out, elem)
		}
	}
	sort.Strings(out)
	if out == nil {
		out = []string{}
	}
	return out
}

// Clone returns a deep copy of s.
func (s ORSetState) Clone() ORSetState {
	out := ORSetState{
		Name:    s.Name,
		Adds:    make(map[string]map[string]bool, len(s.Adds)),
		Removes: make(map[string]map[string]bool, len(s.Removes)),
	}
	for elem, tags := range s.Adds {
		cpTags := make(map[string]bool, len(tags))
		for t, v := range tags {
			cpTags[t] = v
		}
		out.Adds[elem] = cpTags
	}
	for elem, tags := range s.Removes {
		cpTags := make(map[string]bool, len(tags))
		for t, v := range tags {
			cpTags[t] = v
		}
		out.Removes[elem] = cpTags
	}
	return out
}

func mergeORSet(dst *ORSetState, incoming ORSetState) bool {
	if dst.Adds == nil {
		dst.Adds = make(map[string]map[string]bool)
	}
	if dst.Removes == nil {
		dst.Removes = make(map[string]map[string]bool)
	}
	changed := false
	for elem, tags := range incoming.Adds {
		target := dst.Adds[elem]
		if target == nil {
			target = make(map[string]bool, len(tags))
			dst.Adds[elem] = target
		}
		for tag := range tags {
			if !target[tag] {
				target[tag] = true
				changed = true
			}
		}
	}
	for elem, tags := range incoming.Removes {
		target := dst.Removes[elem]
		if target == nil {
			target = make(map[string]bool, len(tags))
			dst.Removes[elem] = target
		}
		for tag := range tags {
			if !target[tag] {
				target[tag] = true
				changed = true
			}
		}
	}
	return changed
}

// RGAElement represents a single vertex in a Replicated Growable Array (RGA) sequence CRDT
// for conflict-free collaborative lists and text blocks.
type RGAElement struct {
	ID        string `json:"id"`
	AfterID   string `json:"after_id,omitempty"` // "" means head of sequence
	Value     any    `json:"value,omitempty"`
	Clock     uint64 `json:"clock"`
	NodeID    string `json:"node_id"`
	ClientID  string `json:"client_id,omitempty"`
	Tombstone bool   `json:"tombstone,omitempty"`
}

func (e RGAElement) Clone() RGAElement {
	cp := e
	cp.Value = deepCopyJSONValue(e.Value)
	return cp
}

// RGAListState stores the vertices of a named Replicated Growable Array (RGA) sequence CRDT.
type RGAListState struct {
	Name     string                `json:"name"`
	Vertices map[string]RGAElement `json:"vertices,omitempty"`
}

func (l RGAListState) Clone() RGAListState {
	out := RGAListState{
		Name:     l.Name,
		Vertices: make(map[string]RGAElement, len(l.Vertices)),
	}
	for k, v := range l.Vertices {
		out.Vertices[k] = v.Clone()
	}
	return out
}

func rgaElementHigherPriority(a, b RGAElement) bool {
	if a.Clock != b.Clock {
		return a.Clock > b.Clock
	}
	if a.NodeID != b.NodeID {
		return a.NodeID > b.NodeID
	}
	return a.ID > b.ID
}

// OrderedElements linearizes the RGA causal tree into a deterministic sequence across all nodes.
// Sibling insertions after the same parent `AfterID` are ordered by descending (Clock, NodeID, ID)
// per standard RGA semantics so concurrent insertions at the same cursor position never interleave or diverge.
func (l RGAListState) OrderedElements(includeTombstones bool) []RGAElement {
	if len(l.Vertices) == 0 {
		return []RGAElement{}
	}
	children := make(map[string][]RGAElement)
	for _, v := range l.Vertices {
		parent := v.AfterID
		if parent != "" {
			if _, exists := l.Vertices[parent]; !exists {
				parent = ""
			}
		}
		children[parent] = append(children[parent], v)
	}
	for parent := range children {
		sibs := children[parent]
		sort.Slice(sibs, func(i, j int) bool {
			return rgaElementHigherPriority(sibs[i], sibs[j])
		})
		children[parent] = sibs
	}

	var result []RGAElement
	visited := make(map[string]bool, len(l.Vertices))
	var dfs func(parentID string)
	dfs = func(parentID string) {
		for _, child := range children[parentID] {
			if visited[child.ID] {
				continue
			}
			visited[child.ID] = true
			if includeTombstones || !child.Tombstone {
				result = append(result, child.Clone())
			}
			dfs(child.ID)
		}
	}
	dfs("")
	// Include any disconnected vertices deterministically if their parent cycle was broken
	if len(visited) < len(l.Vertices) {
		var leftovers []RGAElement
		for _, v := range l.Vertices {
			if !visited[v.ID] {
				leftovers = append(leftovers, v)
			}
		}
		sort.Slice(leftovers, func(i, j int) bool {
			return rgaElementHigherPriority(leftovers[i], leftovers[j])
		})
		for _, lf := range leftovers {
			if !visited[lf.ID] {
				visited[lf.ID] = true
				if includeTombstones || !lf.Tombstone {
					result = append(result, lf.Clone())
				}
				dfs(lf.ID)
			}
		}
	}
	if result == nil {
		result = []RGAElement{}
	}
	return result
}

// Values returns the visible (non-tombstoned) values of the RGA sequence in deterministic order.
func (l RGAListState) Values() []any {
	elems := l.OrderedElements(false)
	out := make([]any, 0, len(elems))
	for _, e := range elems {
		out = append(out, e.Value)
	}
	return out
}

func mergeRGAList(dst *RGAListState, incoming RGAListState) bool {
	if dst.Vertices == nil {
		dst.Vertices = make(map[string]RGAElement)
	}
	changed := false
	for id, incElem := range incoming.Vertices {
		cur, exists := dst.Vertices[id]
		if !exists {
			dst.Vertices[id] = incElem.Clone()
			changed = true
			continue
		}
		if incElem.Tombstone && !cur.Tombstone {
			cur.Tombstone = true
			dst.Vertices[id] = cur
			changed = true
		} else if incElem.Clock > cur.Clock {
			cur.Value = deepCopyJSONValue(incElem.Value)
			cur.Clock = incElem.Clock
			if incElem.Tombstone {
				cur.Tombstone = true
			}
			dst.Vertices[id] = cur
			changed = true
		}
	}
	return changed
}

// CRDTOperation describes a single client-initiated CRDT mutation on a collaborative channel.
type CRDTOperation struct {
	// Op is one of:
	//   - "lww_set"      (Key, Value, ClientID)
	//   - "lww_delete"   (Key, ClientID)
	//   - "pn_increment" (Key/Name, Delta, ClientID)
	//   - "orset_add"    (Key/Name, Element/Value, ClientID)
	//   - "orset_remove" (Key/Name, Element/Value, ClientID)
	//   - "rga_insert"   (Key/Name, AfterID, ElementID, Value, ClientID)
	//   - "rga_delete"   (Key/Name, ElementID, ClientID)
	Op        string `json:"op"`
	Key       string `json:"key"`
	Value     any    `json:"value,omitempty"`
	Delta     int64  `json:"delta,omitempty"`
	Element   string `json:"element,omitempty"`
	AfterID   string `json:"after_id,omitempty"`
	ElementID string `json:"element_id,omitempty"`
	ClientID  string `json:"client_id,omitempty"`
}

// CRDTDelta carries incremental CRDT state updates produced by a mutation or peer sync.
// Merging a CRDTDelta is commutative, associative, and idempotent.
type CRDTDelta struct {
	LWWEntries map[string]LWWMapEntry    `json:"lww_entries,omitempty"`
	PNCounters map[string]PNCounterState `json:"pn_counters,omitempty"`
	ORSets     map[string]ORSetState     `json:"or_sets,omitempty"`
	RGALists   map[string]RGAListState   `json:"rga_lists,omitempty"`
}

// CRDTStateSnapshot represents both the materialized developer-friendly view (`Map`, `Counters`, `Sets`, `Lists`)
// and the underlying conflict-free CRDT metadata (`LWWEntries`, `PNCounters`, `ORSets`, `RGALists`) for a channel.
type CRDTStateSnapshot struct {
	Map        map[string]any            `json:"map"`
	Counters   map[string]int64          `json:"counters"`
	Sets       map[string][]string       `json:"sets"`
	Lists      map[string][]any          `json:"lists"`
	LWWEntries map[string]LWWMapEntry    `json:"lww_entries,omitempty"`
	PNCounters map[string]PNCounterState `json:"pn_counters,omitempty"`
	ORSets     map[string]ORSetState     `json:"or_sets,omitempty"`
	RGALists   map[string]RGAListState   `json:"rga_lists,omitempty"`
}

// ChannelStateSnapshot captures the complete converged Presence + CRDT state of a channel.
type ChannelStateSnapshot struct {
	Channel          string                    `json:"channel"`
	NodeID           string                    `json:"node_id"`
	Revision         uint64                    `json:"revision"`
	Clock            uint64                    `json:"clock"`
	Members          []PresenceMember          `json:"members"`
	MemberTombstones map[string]PresenceMember `json:"member_tombstones,omitempty"`
	CRDT             CRDTStateSnapshot         `json:"crdt"`
	Timestamp        time.Time                 `json:"timestamp"`
}

// PresenceChannelDelta represents a real-time collaborative channel event (join, leave, typing,
// cursor movement, CRDT mutation, or anti-entropy merge) delivered to subscribers and cluster peers.
type PresenceChannelDelta struct {
	Channel       string                `json:"channel"`
	Kind          string                `json:"kind"` // "snapshot", "presence.join", "presence.leave", "presence.update", "presence.typing", "presence.cursor", "crdt.mutation", "crdt.merge"
	OriginNodeID  string                `json:"origin_node_id"`
	Revision      uint64                `json:"revision"`
	Clock         uint64                `json:"clock"`
	Member        *PresenceMember       `json:"member,omitempty"`
	RemovedMember *PresenceMember       `json:"removed_member,omitempty"`
	CRDTDelta     *CRDTDelta            `json:"crdt_delta,omitempty"`
	CRDT          *CRDTStateSnapshot    `json:"crdt,omitempty"`
	Snapshot      *ChannelStateSnapshot `json:"snapshot,omitempty"`
	Replicated    bool                  `json:"replicated,omitempty"`
	Timestamp     time.Time             `json:"timestamp"`
}

type presenceChannelSubscriber struct {
	id       uint64
	clientID string
	onDelta  func(ctx context.Context, delta PresenceChannelDelta)
}

type presenceChannelState struct {
	name       string
	revision   uint64
	members    map[string]PresenceMember // clientID -> PresenceMember (including Removed=true tombstones)
	lwwMap     map[string]LWWMapEntry
	pnCounters map[string]PNCounterState
	orSets     map[string]ORSetState
	rgaLists   map[string]RGAListState
	subs       map[uint64]*presenceChannelSubscriber
}

func newPresenceChannelState(name string) *presenceChannelState {
	return &presenceChannelState{
		name:       name,
		members:    make(map[string]PresenceMember),
		lwwMap:     make(map[string]LWWMapEntry),
		pnCounters: make(map[string]PNCounterState),
		orSets:     make(map[string]ORSetState),
		rgaLists:   make(map[string]RGAListState),
		subs:       make(map[uint64]*presenceChannelSubscriber),
	}
}

func (ch *presenceChannelState) buildCRDTSnapshotLocked() CRDTStateSnapshot {
	matMap := make(map[string]any)
	lwwCopy := make(map[string]LWWMapEntry, len(ch.lwwMap))
	for k, e := range ch.lwwMap {
		lwwCopy[k] = e.Clone()
		if !e.Tombstone {
			matMap[k] = deepCopyJSONValue(e.Value)
		}
	}

	matCounters := make(map[string]int64, len(ch.pnCounters))
	pnCopy := make(map[string]PNCounterState, len(ch.pnCounters))
	for k, c := range ch.pnCounters {
		pnCopy[k] = c.Clone()
		matCounters[k] = c.Value()
	}

	matSets := make(map[string][]string, len(ch.orSets))
	orCopy := make(map[string]ORSetState, len(ch.orSets))
	for k, s := range ch.orSets {
		orCopy[k] = s.Clone()
		matSets[k] = s.Elements()
	}

	matLists := make(map[string][]any, len(ch.rgaLists))
	rgaCopy := make(map[string]RGAListState, len(ch.rgaLists))
	for k, l := range ch.rgaLists {
		rgaCopy[k] = l.Clone()
		matLists[k] = l.Values()
	}

	return CRDTStateSnapshot{
		Map:        matMap,
		Counters:   matCounters,
		Sets:       matSets,
		Lists:      matLists,
		LWWEntries: lwwCopy,
		PNCounters: pnCopy,
		ORSets:     orCopy,
		RGALists:   rgaCopy,
	}
}

func (ch *presenceChannelState) buildSnapshotLocked(nodeID string, clock uint64) ChannelStateSnapshot {
	var active []PresenceMember
	tombstones := make(map[string]PresenceMember)
	for cid, m := range ch.members {
		if m.Removed {
			tombstones[cid] = m.Clone()
			continue
		}
		active = append(active, m.Clone())
	}
	sort.Slice(active, func(i, j int) bool {
		return active[i].ClientID < active[j].ClientID
	})
	if active == nil {
		active = []PresenceMember{}
	}
	return ChannelStateSnapshot{
		Channel:          ch.name,
		NodeID:           nodeID,
		Revision:         ch.revision,
		Clock:            clock,
		Members:          active,
		MemberTombstones: tombstones,
		CRDT:             ch.buildCRDTSnapshotLocked(),
		Timestamp:        time.Now().UTC(),
	}
}

// PresenceHub manages real-time collaborative presence channels, typing/cursor state,
// and conflict-free replicated state (LWW-Map, PN-Counter, OR-Set, and RGA sequences).
type PresenceHub struct {
	mu              sync.RWMutex
	nodeID          string
	clock           atomic.Uint64
	nextSubID       atomic.Uint64
	channels        map[string]*presenceChannelState
	replicationHook func(ctx context.Context, delta PresenceChannelDelta)
}

// NewPresenceHub creates a new collaborative PresenceHub for nodeID.
func NewPresenceHub(nodeID string) *PresenceHub {
	cleanNode := strings.TrimSpace(nodeID)
	if cleanNode == "" {
		cleanNode = "node-local"
	}
	return &PresenceHub{
		nodeID:   cleanNode,
		channels: make(map[string]*presenceChannelState),
	}
}

// NodeID returns the local node identifier used for Lamport clock tie-breaking and CRDT tags.
func (h *PresenceHub) NodeID() string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.nodeID
}

// SetNodeID updates the local node identifier.
func (h *PresenceHub) SetNodeID(nodeID string) {
	clean := strings.TrimSpace(nodeID)
	if clean == "" {
		return
	}
	h.mu.Lock()
	h.nodeID = clean
	h.mu.Unlock()
}

// SetReplicationHook installs an optional callback invoked whenever a local presence or CRDT
// mutation commits (`!delta.Replicated`), allowing a cluster mesh to broadcast deltas to peers.
func (h *PresenceHub) SetReplicationHook(fn func(ctx context.Context, delta PresenceChannelDelta)) {
	h.mu.Lock()
	h.replicationHook = fn
	h.mu.Unlock()
}

func (h *PresenceHub) advanceClock(remoteClock uint64) uint64 {
	for {
		cur := h.clock.Load()
		next := cur + 1
		if remoteClock >= next {
			next = remoteClock + 1
		}
		if h.clock.CompareAndSwap(cur, next) {
			return next
		}
	}
}

func (h *PresenceHub) getOrCreateChannelLocked(name string) *presenceChannelState {
	ch, ok := h.channels[name]
	if !ok {
		ch = newPresenceChannelState(name)
		h.channels[name] = ch
	}
	return ch
}

func normalizeChannelName(channel string) (string, error) {
	clean := strings.TrimSpace(channel)
	if !validTopicAndEvent(clean) {
		return "", ErrInvalidChannel
	}
	return clean, nil
}

func (h *PresenceHub) notifySubscribersAndReplicate(ctx context.Context, subs []*presenceChannelSubscriber, delta PresenceChannelDelta, replicate bool) {
	for _, sub := range subs {
		if sub != nil && sub.onDelta != nil {
			sub.onDelta(ctx, delta)
		}
	}
	if replicate && !delta.Replicated {
		h.mu.RLock()
		hook := h.replicationHook
		h.mu.RUnlock()
		if hook != nil {
			hook(ctx, delta)
		}
	}
}

func copySubscribersLocked(ch *presenceChannelState) []*presenceChannelSubscriber {
	if len(ch.subs) == 0 {
		return nil
	}
	out := make([]*presenceChannelSubscriber, 0, len(ch.subs))
	for _, s := range ch.subs {
		out = append(out, s)
	}
	return out
}

// Join adds or updates member in channel, returning the converged ChannelStateSnapshot and the emitted "presence.join" delta.
func (h *PresenceHub) Join(ctx context.Context, channel string, member PresenceMember) (ChannelStateSnapshot, PresenceChannelDelta, error) {
	chName, err := normalizeChannelName(channel)
	if err != nil {
		return ChannelStateSnapshot{}, PresenceChannelDelta{}, err
	}
	clientID := strings.TrimSpace(member.ClientID)
	if clientID == "" {
		return ChannelStateSnapshot{}, PresenceChannelDelta{}, ErrInvalidClientID
	}

	now := time.Now().UTC()
	clk := h.advanceClock(member.Clock)

	h.mu.Lock()
	ch := h.getOrCreateChannelLocked(chName)
	existing, existed := ch.members[clientID]
	member.ClientID = clientID
	if strings.TrimSpace(member.NodeID) == "" {
		member.NodeID = h.nodeID
	}
	if strings.TrimSpace(member.Status) == "" {
		member.Status = "online"
	}
	if strings.TrimSpace(member.Name) == "" {
		if member.UserID != "" {
			member.Name = member.UserID
		} else {
			member.Name = clientID
		}
	}
	if existed && !existing.JoinedAt.IsZero() && !existing.Removed {
		member.JoinedAt = existing.JoinedAt
	} else if member.JoinedAt.IsZero() {
		member.JoinedAt = now
	}
	member.UpdatedAt = now
	member.UpdatedAtUnixNano = now.UnixNano()
	member.Clock = clk
	member.Removed = false

	ch.members[clientID] = member.Clone()
	ch.revision++
	rev := ch.revision
	snap := ch.buildSnapshotLocked(h.nodeID, clk)
	subs := copySubscribersLocked(ch)
	originNode := h.nodeID
	h.mu.Unlock()

	memCopy := member.Clone()
	delta := PresenceChannelDelta{
		Channel:      chName,
		Kind:         "presence.join",
		OriginNodeID: originNode,
		Revision:     rev,
		Clock:        clk,
		Member:       &memCopy,
		Snapshot:     &snap,
		Timestamp:    now,
	}
	h.notifySubscribersAndReplicate(ctx, subs, delta, true)
	return snap, delta, nil
}

// Leave marks clientID as departed in channel, broadcasting a "presence.leave" delta with a causal tombstone.
func (h *PresenceHub) Leave(ctx context.Context, channel, clientID string) (PresenceChannelDelta, bool) {
	chName, err := normalizeChannelName(channel)
	if err != nil {
		return PresenceChannelDelta{}, false
	}
	cleanClient := strings.TrimSpace(clientID)
	if cleanClient == "" {
		return PresenceChannelDelta{}, false
	}

	now := time.Now().UTC()
	clk := h.advanceClock(0)

	h.mu.Lock()
	ch, ok := h.channels[chName]
	if !ok {
		h.mu.Unlock()
		return PresenceChannelDelta{}, false
	}
	existing, exists := ch.members[cleanClient]
	if !exists || existing.Removed {
		h.mu.Unlock()
		return PresenceChannelDelta{}, false
	}
	existing.Removed = true
	existing.Status = "offline"
	existing.Typing = TypingState{IsTyping: false, UpdatedAt: now}
	existing.UpdatedAt = now
	existing.UpdatedAtUnixNano = now.UnixNano()
	existing.Clock = clk
	existing.NodeID = h.nodeID
	ch.members[cleanClient] = existing.Clone()
	ch.revision++
	rev := ch.revision
	snap := ch.buildSnapshotLocked(h.nodeID, clk)
	subs := copySubscribersLocked(ch)
	originNode := h.nodeID
	h.mu.Unlock()

	removedCopy := existing.Clone()
	delta := PresenceChannelDelta{
		Channel:       chName,
		Kind:          "presence.leave",
		OriginNodeID:  originNode,
		Revision:      rev,
		Clock:         clk,
		RemovedMember: &removedCopy,
		Snapshot:      &snap,
		Timestamp:     now,
	}
	h.notifySubscribersAndReplicate(ctx, subs, delta, true)
	return delta, true
}

// UpdateTyping updates clientID's real-time typing indicator in channel and broadcasts a "presence.typing" delta.
func (h *PresenceHub) UpdateTyping(ctx context.Context, channel, clientID, field string, isTyping bool, draftPreview string) (PresenceChannelDelta, error) {
	chName, err := normalizeChannelName(channel)
	if err != nil {
		return PresenceChannelDelta{}, err
	}
	cleanClient := strings.TrimSpace(clientID)
	if cleanClient == "" {
		return PresenceChannelDelta{}, ErrInvalidClientID
	}

	now := time.Now().UTC()
	clk := h.advanceClock(0)

	h.mu.Lock()
	ch := h.getOrCreateChannelLocked(chName)
	m, exists := ch.members[cleanClient]
	if !exists || m.Removed {
		m = PresenceMember{
			ClientID: cleanClient,
			Name:     cleanClient,
			NodeID:   h.nodeID,
			Status:   "online",
			JoinedAt: now,
		}
	}
	m.Typing = TypingState{
		IsTyping:     isTyping,
		Field:        strings.TrimSpace(field),
		DraftPreview: draftPreview,
		UpdatedAt:    now,
	}
	m.Clock = clk
	m.UpdatedAt = now
	m.UpdatedAtUnixNano = now.UnixNano()
	m.Removed = false
	ch.members[cleanClient] = m.Clone()
	ch.revision++
	rev := ch.revision
	subs := copySubscribersLocked(ch)
	originNode := h.nodeID
	h.mu.Unlock()

	memCopy := m.Clone()
	delta := PresenceChannelDelta{
		Channel:      chName,
		Kind:         "presence.typing",
		OriginNodeID: originNode,
		Revision:     rev,
		Clock:        clk,
		Member:       &memCopy,
		Timestamp:    now,
	}
	h.notifySubscribersAndReplicate(ctx, subs, delta, true)
	return delta, nil
}

// UpdateCursor updates clientID's real-time cursor / selection coordinates in channel and broadcasts a "presence.cursor" delta.
func (h *PresenceHub) UpdateCursor(ctx context.Context, channel, clientID string, cursor CursorPosition) (PresenceChannelDelta, error) {
	chName, err := normalizeChannelName(channel)
	if err != nil {
		return PresenceChannelDelta{}, err
	}
	cleanClient := strings.TrimSpace(clientID)
	if cleanClient == "" {
		return PresenceChannelDelta{}, ErrInvalidClientID
	}

	now := time.Now().UTC()
	clk := h.advanceClock(0)

	h.mu.Lock()
	ch := h.getOrCreateChannelLocked(chName)
	m, exists := ch.members[cleanClient]
	if !exists || m.Removed {
		m = PresenceMember{
			ClientID: cleanClient,
			Name:     cleanClient,
			NodeID:   h.nodeID,
			Status:   "online",
			JoinedAt: now,
		}
	}
	curCopy := cursor
	m.Cursor = &curCopy
	m.Clock = clk
	m.UpdatedAt = now
	m.UpdatedAtUnixNano = now.UnixNano()
	m.Removed = false
	ch.members[cleanClient] = m.Clone()
	ch.revision++
	rev := ch.revision
	subs := copySubscribersLocked(ch)
	originNode := h.nodeID
	h.mu.Unlock()

	memCopy := m.Clone()
	delta := PresenceChannelDelta{
		Channel:      chName,
		Kind:         "presence.cursor",
		OriginNodeID: originNode,
		Revision:     rev,
		Clock:        clk,
		Member:       &memCopy,
		Timestamp:    now,
	}
	h.notifySubscribersAndReplicate(ctx, subs, delta, true)
	return delta, nil
}

// UpdateMemberMeta updates clientID's presence status and metadata map in channel and broadcasts a "presence.update" delta.
func (h *PresenceHub) UpdateMemberMeta(ctx context.Context, channel, clientID, status string, meta map[string]any) (PresenceChannelDelta, error) {
	chName, err := normalizeChannelName(channel)
	if err != nil {
		return PresenceChannelDelta{}, err
	}
	cleanClient := strings.TrimSpace(clientID)
	if cleanClient == "" {
		return PresenceChannelDelta{}, ErrInvalidClientID
	}

	now := time.Now().UTC()
	clk := h.advanceClock(0)

	h.mu.Lock()
	ch := h.getOrCreateChannelLocked(chName)
	m, exists := ch.members[cleanClient]
	if !exists || m.Removed {
		m = PresenceMember{
			ClientID: cleanClient,
			Name:     cleanClient,
			NodeID:   h.nodeID,
			Status:   "online",
			JoinedAt: now,
		}
	}
	if cleanStatus := strings.TrimSpace(status); cleanStatus != "" {
		m.Status = cleanStatus
	}
	if meta != nil {
		if m.Meta == nil {
			m.Meta = make(map[string]any, len(meta))
		}
		for k, v := range meta {
			m.Meta[k] = deepCopyJSONValue(v)
		}
	}
	m.Clock = clk
	m.UpdatedAt = now
	m.UpdatedAtUnixNano = now.UnixNano()
	m.Removed = false
	ch.members[cleanClient] = m.Clone()
	ch.revision++
	rev := ch.revision
	subs := copySubscribersLocked(ch)
	originNode := h.nodeID
	h.mu.Unlock()

	memCopy := m.Clone()
	delta := PresenceChannelDelta{
		Channel:      chName,
		Kind:         "presence.update",
		OriginNodeID: originNode,
		Revision:     rev,
		Clock:        clk,
		Member:       &memCopy,
		Timestamp:    now,
	}
	h.notifySubscribersAndReplicate(ctx, subs, delta, true)
	return delta, nil
}

// MutateCRDT applies a conflict-free CRDT operation (`lww_set`, `lww_delete`, `pn_increment`,
// `orset_add`, `orset_remove`, `rga_insert`, `rga_delete`) to channel, broadcasts the incremental
// CRDTDelta to local subscribers and cluster peers, and returns the updated ChannelStateSnapshot.
func (h *PresenceHub) MutateCRDT(ctx context.Context, channel string, op CRDTOperation) (ChannelStateSnapshot, PresenceChannelDelta, error) {
	chName, err := normalizeChannelName(channel)
	if err != nil {
		return ChannelStateSnapshot{}, PresenceChannelDelta{}, err
	}
	key := strings.TrimSpace(op.Key)
	if key == "" {
		return ChannelStateSnapshot{}, PresenceChannelDelta{}, errors.New("realtime: CRDT key is required")
	}
	opKind := strings.ToLower(strings.TrimSpace(op.Op))
	now := time.Now().UTC()
	clk := h.advanceClock(0)

	h.mu.Lock()
	ch := h.getOrCreateChannelLocked(chName)
	actor := strings.TrimSpace(op.ClientID)
	if actor == "" {
		actor = h.nodeID
	} else {
		actor = h.nodeID + ":" + actor
	}

	crdtDelta := &CRDTDelta{}

	switch opKind {
	case "lww_set", "set", "map_set":
		entry := LWWMapEntry{
			Key:               key,
			Value:             deepCopyJSONValue(op.Value),
			Clock:             clk,
			UpdatedAtUnixNano: now.UnixNano(),
			NodeID:            h.nodeID,
			ClientID:          strings.TrimSpace(op.ClientID),
			Tombstone:         false,
		}
		ch.lwwMap[key] = entry.Clone()
		crdtDelta.LWWEntries = map[string]LWWMapEntry{key: entry}

	case "lww_delete", "delete", "map_delete":
		entry := LWWMapEntry{
			Key:               key,
			Value:             nil,
			Clock:             clk,
			UpdatedAtUnixNano: now.UnixNano(),
			NodeID:            h.nodeID,
			ClientID:          strings.TrimSpace(op.ClientID),
			Tombstone:         true,
		}
		ch.lwwMap[key] = entry.Clone()
		crdtDelta.LWWEntries = map[string]LWWMapEntry{key: entry}

	case "pn_increment", "increment", "counter_inc", "counter_add":
		step := op.Delta
		if step == 0 {
			if op.Value != nil {
				switch v := op.Value.(type) {
				case int:
					step = int64(v)
				case int64:
					step = v
				case float64:
					step = int64(v)
				}
			}
			if step == 0 {
				step = 1
			}
		}
		cnt, exists := ch.pnCounters[key]
		if !exists {
			cnt = PNCounterState{
				Name:       key,
				Increments: make(map[string]int64),
				Decrements: make(map[string]int64),
			}
		}
		if step > 0 {
			cnt.Increments[actor] += step
		} else if step < 0 {
			cnt.Decrements[actor] += (-step)
		}
		ch.pnCounters[key] = cnt.Clone()
		crdtDelta.PNCounters = map[string]PNCounterState{key: cnt.Clone()}

	case "orset_add", "set_add":
		elem := strings.TrimSpace(op.Element)
		if elem == "" && op.Value != nil {
			elem = strings.TrimSpace(fmt.Sprint(op.Value))
		}
		if elem == "" {
			h.mu.Unlock()
			return ChannelStateSnapshot{}, PresenceChannelDelta{}, errors.New("realtime: element is required for orset_add")
		}
		set, exists := ch.orSets[key]
		if !exists {
			set = ORSetState{
				Name:    key,
				Adds:    make(map[string]map[string]bool),
				Removes: make(map[string]map[string]bool),
			}
		}
		if set.Adds[elem] == nil {
			set.Adds[elem] = make(map[string]bool)
		}
		tag := fmt.Sprintf("%s@%d", actor, clk)
		set.Adds[elem][tag] = true
		ch.orSets[key] = set.Clone()
		crdtDelta.ORSets = map[string]ORSetState{
			key: {
				Name: key,
				Adds: map[string]map[string]bool{
					elem: {tag: true},
				},
			},
		}

	case "orset_remove", "set_remove":
		elem := strings.TrimSpace(op.Element)
		if elem == "" && op.Value != nil {
			elem = strings.TrimSpace(fmt.Sprint(op.Value))
		}
		if elem == "" {
			h.mu.Unlock()
			return ChannelStateSnapshot{}, PresenceChannelDelta{}, errors.New("realtime: element is required for orset_remove")
		}
		set, exists := ch.orSets[key]
		if !exists {
			set = ORSetState{
				Name:    key,
				Adds:    make(map[string]map[string]bool),
				Removes: make(map[string]map[string]bool),
			}
		}
		if set.Removes[elem] == nil {
			set.Removes[elem] = make(map[string]bool)
		}
		remTags := make(map[string]bool)
		for tag := range set.Adds[elem] {
			set.Removes[elem][tag] = true
			remTags[tag] = true
		}
		ch.orSets[key] = set.Clone()
		crdtDelta.ORSets = map[string]ORSetState{
			key: {
				Name: key,
				Removes: map[string]map[string]bool{
					elem: remTags,
				},
			},
		}

	case "rga_insert", "list_insert", "list_append":
		list, exists := ch.rgaLists[key]
		if !exists {
			list = RGAListState{
				Name:     key,
				Vertices: make(map[string]RGAElement),
			}
		}
		afterID := strings.TrimSpace(op.AfterID)
		if opKind == "list_append" && afterID == "" {
			ordered := list.OrderedElements(false)
			if len(ordered) > 0 {
				afterID = ordered[len(ordered)-1].ID
			}
		}
		elemID := strings.TrimSpace(op.ElementID)
		if elemID == "" {
			elemID = fmt.Sprintf("%s:%d", h.nodeID, clk)
		}
		vtx := RGAElement{
			ID:        elemID,
			AfterID:   afterID,
			Value:     deepCopyJSONValue(op.Value),
			Clock:     clk,
			NodeID:    h.nodeID,
			ClientID:  strings.TrimSpace(op.ClientID),
			Tombstone: false,
		}
		list.Vertices[elemID] = vtx.Clone()
		ch.rgaLists[key] = list.Clone()
		crdtDelta.RGALists = map[string]RGAListState{
			key: {
				Name:     key,
				Vertices: map[string]RGAElement{elemID: vtx},
			},
		}

	case "rga_delete", "list_delete":
		elemID := strings.TrimSpace(op.ElementID)
		if elemID == "" {
			elemID = strings.TrimSpace(op.Element)
		}
		if elemID == "" {
			h.mu.Unlock()
			return ChannelStateSnapshot{}, PresenceChannelDelta{}, errors.New("realtime: element_id is required for rga_delete")
		}
		list, exists := ch.rgaLists[key]
		if !exists {
			list = RGAListState{
				Name:     key,
				Vertices: make(map[string]RGAElement),
			}
		}
		vtx, vExists := list.Vertices[elemID]
		if !vExists {
			vtx = RGAElement{
				ID:     elemID,
				Clock:  clk,
				NodeID: h.nodeID,
			}
		}
		vtx.Tombstone = true
		list.Vertices[elemID] = vtx.Clone()
		ch.rgaLists[key] = list.Clone()
		crdtDelta.RGALists = map[string]RGAListState{
			key: {
				Name:     key,
				Vertices: map[string]RGAElement{elemID: vtx},
			},
		}

	default:
		h.mu.Unlock()
		return ChannelStateSnapshot{}, PresenceChannelDelta{}, fmt.Errorf("%w: %q", ErrUnsupportedCRDTOp, op.Op)
	}

	ch.revision++
	rev := ch.revision
	crdtSnap := ch.buildCRDTSnapshotLocked()
	fullSnap := ch.buildSnapshotLocked(h.nodeID, clk)
	subs := copySubscribersLocked(ch)
	originNode := h.nodeID
	h.mu.Unlock()

	delta := PresenceChannelDelta{
		Channel:      chName,
		Kind:         "crdt.mutation",
		OriginNodeID: originNode,
		Revision:     rev,
		Clock:        clk,
		CRDTDelta:    crdtDelta,
		CRDT:         &crdtSnap,
		Snapshot:     &fullSnap,
		Timestamp:    now,
	}
	h.notifySubscribersAndReplicate(ctx, subs, delta, true)
	return fullSnap, delta, nil
}

func (ch *presenceChannelState) mergeCRDTDeltaLocked(incoming *CRDTDelta) bool {
	if incoming == nil {
		return false
	}
	changed := false
	for k, incEntry := range incoming.LWWEntries {
		cur, exists := ch.lwwMap[k]
		if !exists || lwwEntryWins(incEntry, cur) {
			if !exists || cur.Clock != incEntry.Clock || cur.UpdatedAtUnixNano != incEntry.UpdatedAtUnixNano || cur.NodeID != incEntry.NodeID || cur.Tombstone != incEntry.Tombstone {
				ch.lwwMap[k] = incEntry.Clone()
				changed = true
			}
		}
	}
	for k, incCounter := range incoming.PNCounters {
		cur, exists := ch.pnCounters[k]
		if !exists {
			cur = PNCounterState{Name: k}
		}
		if mergePNCounter(&cur, incCounter) || !exists {
			ch.pnCounters[k] = cur
			changed = true
		}
	}
	for k, incSet := range incoming.ORSets {
		cur, exists := ch.orSets[k]
		if !exists {
			cur = ORSetState{Name: k}
		}
		if mergeORSet(&cur, incSet) || !exists {
			ch.orSets[k] = cur
			changed = true
		}
	}
	for k, incList := range incoming.RGALists {
		cur, exists := ch.rgaLists[k]
		if !exists {
			cur = RGAListState{Name: k}
		}
		if mergeRGAList(&cur, incList) || !exists {
			ch.rgaLists[k] = cur
			changed = true
		}
	}
	return changed
}

func (ch *presenceChannelState) mergeMemberLocked(inc PresenceMember) bool {
	cid := strings.TrimSpace(inc.ClientID)
	if cid == "" {
		return false
	}
	cur, exists := ch.members[cid]
	if !exists {
		ch.members[cid] = inc.Clone()
		return true
	}
	if memberWinsLWW(inc, cur) {
		if cur.Clock == inc.Clock && cur.UpdatedAtUnixNano == inc.UpdatedAtUnixNano && cur.NodeID == inc.NodeID && cur.Removed == inc.Removed {
			return false
		}
		ch.members[cid] = inc.Clone()
		return true
	}
	return false
}

// ApplyDelta idempotently merges a replicated PresenceChannelDelta from a peer cluster node
// using conflict-free LWW and CRDT merge rules, notifying local channel subscribers if state changed.
func (h *PresenceHub) ApplyDelta(ctx context.Context, delta PresenceChannelDelta) (bool, error) {
	chName, err := normalizeChannelName(delta.Channel)
	if err != nil {
		return false, err
	}
	clk := h.advanceClock(delta.Clock)

	h.mu.Lock()
	if delta.OriginNodeID != "" && delta.OriginNodeID == h.nodeID {
		h.mu.Unlock()
		return false, nil
	}
	ch := h.getOrCreateChannelLocked(chName)
	changed := false

	if delta.Member != nil {
		if ch.mergeMemberLocked(*delta.Member) {
			changed = true
		}
	}
	if delta.RemovedMember != nil {
		rm := *delta.RemovedMember
		rm.Removed = true
		if ch.mergeMemberLocked(rm) {
			changed = true
		}
	}
	if delta.CRDTDelta != nil {
		if ch.mergeCRDTDeltaLocked(delta.CRDTDelta) {
			changed = true
		}
	}
	if delta.Snapshot != nil {
		for _, m := range delta.Snapshot.Members {
			if ch.mergeMemberLocked(m) {
				changed = true
			}
		}
		for _, tm := range delta.Snapshot.MemberTombstones {
			tm.Removed = true
			if ch.mergeMemberLocked(tm) {
				changed = true
			}
		}
		snapCRDT := &CRDTDelta{
			LWWEntries: delta.Snapshot.CRDT.LWWEntries,
			PNCounters: delta.Snapshot.CRDT.PNCounters,
			ORSets:     delta.Snapshot.CRDT.ORSets,
			RGALists:   delta.Snapshot.CRDT.RGALists,
		}
		if ch.mergeCRDTDeltaLocked(snapCRDT) {
			changed = true
		}
	}

	if !changed {
		h.mu.Unlock()
		return false, nil
	}

	ch.revision++
	rev := ch.revision
	crdtSnap := ch.buildCRDTSnapshotLocked()
	fullSnap := ch.buildSnapshotLocked(h.nodeID, clk)
	subs := copySubscribersLocked(ch)
	h.mu.Unlock()

	localDelta := delta
	localDelta.Replicated = true
	localDelta.Revision = rev
	localDelta.Clock = clk
	localDelta.CRDT = &crdtSnap
	localDelta.Snapshot = &fullSnap
	if localDelta.Timestamp.IsZero() {
		localDelta.Timestamp = time.Now().UTC()
	}
	h.notifySubscribersAndReplicate(ctx, subs, localDelta, false)
	return true, nil
}

// ExportSnapshot returns a map of converged ChannelStateSnapshots for the specified channels
// (or all active channels when channels is empty).
func (h *PresenceHub) ExportSnapshot(channels ...string) map[string]ChannelStateSnapshot {
	h.mu.RLock()
	defer h.mu.RUnlock()
	clk := h.clock.Load()
	out := make(map[string]ChannelStateSnapshot)
	if len(channels) > 0 {
		for _, raw := range channels {
			name := strings.TrimSpace(raw)
			if name == "" {
				continue
			}
			if ch, ok := h.channels[name]; ok {
				out[name] = ch.buildSnapshotLocked(h.nodeID, clk)
			}
		}
		return out
	}
	for name, ch := range h.channels {
		out[name] = ch.buildSnapshotLocked(h.nodeID, clk)
	}
	return out
}

// MergeSnapshot merges a full map of ChannelStateSnapshots from a cluster peer (anti-entropy),
// notifying local subscribers on any channel whose state advanced.
func (h *PresenceHub) MergeSnapshot(ctx context.Context, snapshots map[string]ChannelStateSnapshot) (int, error) {
	mergedChannels := 0
	for chName, snap := range snapshots {
		snapCopy := snap
		applied, err := h.ApplyDelta(ctx, PresenceChannelDelta{
			Channel:      chName,
			Kind:         "crdt.merge",
			OriginNodeID: "",
			Clock:        snap.Clock,
			Snapshot:     &snapCopy,
			Replicated:   true,
			Timestamp:    snap.Timestamp,
		})
		if err != nil {
			return mergedChannels, err
		}
		if applied {
			mergedChannels++
		}
	}
	return mergedChannels, nil
}

// ChannelSnapshot returns the current converged ChannelStateSnapshot for channel.
func (h *PresenceHub) ChannelSnapshot(channel string) ChannelStateSnapshot {
	clean := strings.TrimSpace(channel)
	h.mu.RLock()
	defer h.mu.RUnlock()
	clk := h.clock.Load()
	if ch, ok := h.channels[clean]; ok {
		return ch.buildSnapshotLocked(h.nodeID, clk)
	}
	empty := newPresenceChannelState(clean)
	return empty.buildSnapshotLocked(h.nodeID, clk)
}

// Channels returns the sorted names of all channels tracked by the hub.
func (h *PresenceHub) Channels() []string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]string, 0, len(h.channels))
	for k := range h.channels {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Subscribe registers a real-time listener on channel, optionally joining member if non-nil.
// Returns the initial converged ChannelStateSnapshot and an unsubscribe function (which also
// marks member as departed if member was provided).
func (h *PresenceHub) Subscribe(ctx context.Context, channel string, member *PresenceMember, onDelta func(ctx context.Context, delta PresenceChannelDelta)) (ChannelStateSnapshot, func(), error) {
	chName, err := normalizeChannelName(channel)
	if err != nil {
		return ChannelStateSnapshot{}, func() {}, err
	}

	subID := h.nextSubID.Add(1)
	clientID := ""
	if member != nil {
		clientID = strings.TrimSpace(member.ClientID)
	}

	h.mu.Lock()
	ch := h.getOrCreateChannelLocked(chName)
	if onDelta != nil {
		ch.subs[subID] = &presenceChannelSubscriber{
			id:       subID,
			clientID: clientID,
			onDelta:  onDelta,
		}
	}
	snap := ch.buildSnapshotLocked(h.nodeID, h.clock.Load())
	h.mu.Unlock()

	if member != nil && clientID != "" {
		joinedSnap, _, joinErr := h.Join(ctx, chName, *member)
		if joinErr != nil {
			h.mu.Lock()
			delete(ch.subs, subID)
			h.mu.Unlock()
			return ChannelStateSnapshot{}, func() {}, joinErr
		}
		snap = joinedSnap
	}

	var once sync.Once
	unsub := func() {
		once.Do(func() {
			h.mu.Lock()
			if c, ok := h.channels[chName]; ok {
				delete(c.subs, subID)
			}
			h.mu.Unlock()
			if clientID != "" {
				_, _ = h.Leave(context.Background(), chName, clientID)
			}
		})
	}
	return snap, unsub, nil
}

func cloneAnyMap(src map[string]any) map[string]any {
	if src == nil {
		return nil
	}
	out := make(map[string]any, len(src))
	for k, v := range src {
		out[k] = deepCopyJSONValue(v)
	}
	return out
}

func deepCopyJSONValue(v any) any {
	if v == nil {
		return nil
	}
	switch typed := v.(type) {
	case string, bool, int, int64, uint64, float64:
		return typed
	default:
		raw, err := json.Marshal(v)
		if err != nil {
			return v
		}
		var out any
		if err := json.Unmarshal(raw, &out); err != nil {
			return v
		}
		return out
	}
}
