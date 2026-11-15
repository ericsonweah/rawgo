package crdt

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"
)

// Version is the semantic version of the RawGo primitives/crdt module.
const Version = "0.3.0"

var (
	// ErrInvalidMarkRange indicates start/end indices for a Peritext mark span are invalid.
	ErrInvalidMarkRange = errors.New("crdt: invalid rich-text mark range")
	// ErrUnknownAnchorID indicates an explicit Peritext anchor references an unknown OpID.
	ErrUnknownAnchorID = errors.New("crdt: unknown anchor operation ID")
	// ErrInvalidMoveTarget indicates an empty or reserved node identifier in MoveTree.
	ErrInvalidMoveTarget = errors.New("crdt: invalid move-tree node or parent ID")
)

// ============================================================================
// Causal Lamport Operation Identifier (OpID)
// ============================================================================

// OpID uniquely identifies a causal CRDT operation using a Lamport timestamp and ReplicaID,
// establishing a strict deterministic total order across concurrent operations.
type OpID struct {
	Lamport   uint64 `json:"lamport"`
	ReplicaID string `json:"replica_id"`
}

// IsZero reports whether the OpID is the zero value (also used as FugueRootID).
func (id OpID) IsZero() bool {
	return id.Lamport == 0 && id.ReplicaID == ""
}

// Compare returns -1 if id < other, 0 if id == other, and +1 if id > other.
func (id OpID) Compare(other OpID) int {
	switch {
	case id.Lamport < other.Lamport:
		return -1
	case id.Lamport > other.Lamport:
		return 1
	default:
		return strings.Compare(id.ReplicaID, other.ReplicaID)
	}
}

// String formats OpID as "<lamport>@<replica_id>".
func (id OpID) String() string {
	return fmt.Sprintf("%d@%s", id.Lamport, id.ReplicaID)
}

var (
	// FugueRootID is the virtual start-of-document root sentinel in a PeritextRichText tree.
	FugueRootID = OpID{Lamport: 0, ReplicaID: ""}
	// FugueEndID is the virtual end-of-document sentinel for Peritext right-expanding anchors.
	FugueEndID = OpID{Lamport: math.MaxUint64, ReplicaID: "\xff\xff\xff\xff"}
)

// ============================================================================
// 1. Fugue / Peritext Rich-Text Sequence & Inline Mark-Span CRDT
// ============================================================================

// FugueSide indicates whether a character node attaches to the left or right child list of its parent.
type FugueSide uint8

const (
	FugueLeft  FugueSide = 0
	FugueRight FugueSide = 1
)

// AnchorSide specifies whether a Peritext mark boundary attaches immediately before or after a character.
type AnchorSide uint8

const (
	AnchorBefore AnchorSide = 0
	AnchorAfter  AnchorSide = 1
)

// MarkType names an inline rich-text formatting mark in Peritext.
type MarkType string

const (
	MarkBold    MarkType = "bold"
	MarkItalic  MarkType = "italic"
	MarkCode    MarkType = "code"
	MarkLink    MarkType = "link"
	MarkComment MarkType = "comment"
)

// BoundaryAnchor pins one endpoint of a Peritext inline mark span onto a live or tombstoned character OpID
// (or FugueRootID / FugueEndID sentinels).
type BoundaryAnchor struct {
	TargetID OpID       `json:"target_id"`
	Side     AnchorSide `json:"side"`
}

// MarkExpandOptions controls whether newly inserted characters at the left or right boundary of a mark
// inherit the mark (e.g. ExpandAfter=true for bold/italic typing continuation; false for links/code).
type MarkExpandOptions struct {
	ExpandBefore bool `json:"expand_before"`
	ExpandAfter  bool `json:"expand_after"`
}

// MarkAnnotation represents a single active inline mark on a rendered RichTextSpan.
type MarkAnnotation struct {
	Type  MarkType          `json:"type"`
	Attrs map[string]string `json:"attrs,omitempty"`
}

// RichTextSpan is a contiguous run of visible text sharing an identical canonical set of inline marks.
type RichTextSpan struct {
	Text  string           `json:"text"`
	Marks []MarkAnnotation `json:"marks,omitempty"`
}

// HasMark reports whether span carries an active mark of type t.
func (s RichTextSpan) HasMark(t MarkType) bool {
	for _, m := range s.Marks {
		if m.Type == t {
			return true
		}
	}
	return false
}

// MarkAttrs returns a copy of the attributes associated with mark type t on span, or nil.
func (s RichTextSpan) MarkAttrs(t MarkType) map[string]string {
	for _, m := range s.Marks {
		if m.Type == t {
			return cloneAttrMap(m.Attrs)
		}
	}
	return nil
}

// PeritextOpKind discriminates operations replicated across PeritextRichText instances.
type PeritextOpKind string

const (
	PeritextOpInsert     PeritextOpKind = "insert"
	PeritextOpDelete     PeritextOpKind = "delete"
	PeritextOpAddMark    PeritextOpKind = "add_mark"
	PeritextOpRemoveMark PeritextOpKind = "remove_mark"
)

// PeritextOp is a commutative, associative, idempotent operation for PeritextRichText.
type PeritextOp struct {
	Kind   PeritextOpKind `json:"kind"`
	ID     OpID           `json:"id"`
	Parent OpID           `json:"parent,omitempty"`
	Side   FugueSide      `json:"side,omitempty"`
	Rune   rune           `json:"rune,omitempty"`

	// For PeritextOpDelete: character OpID to tombstone.
	TargetID OpID `json:"target_id,omitempty"`

	// For PeritextOpAddMark / PeritextOpRemoveMark:
	Start    BoundaryAnchor    `json:"start,omitempty"`
	End      BoundaryAnchor    `json:"end,omitempty"`
	MarkType MarkType          `json:"mark_type,omitempty"`
	Attrs    map[string]string `json:"attrs,omitempty"`
}

type fugueNode struct {
	id            OpID
	parentID      OpID
	side          FugueSide
	ch            rune
	leftChildren  []*fugueNode
	rightChildren []*fugueNode
	attached      bool
}

// PeritextRichText implements a Fugue causal tree sequence CRDT (preventing concurrent cursor
// insertion interleaving) combined with Peritext boundary-anchored inline formatting spans
// (`bold`, `italic`, `code`, `link`, `comment`).
type PeritextRichText struct {
	mu        sync.RWMutex
	replicaID string
	lamport   uint64

	root            *fugueNode
	nodes           map[OpID]*fugueNode
	pendingByParent map[OpID][]*fugueNode
	tombstones      map[OpID]struct{}
	deleteOps       map[OpID]PeritextOp
	markOps         map[OpID]PeritextOp
}

// NewPeritextRichText constructs an empty PeritextRichText replica with zero background goroutines.
func NewPeritextRichText(replicaID string) *PeritextRichText {
	replicaID = strings.TrimSpace(replicaID)
	if replicaID == "" {
		replicaID = "replica-default"
	}
	root := &fugueNode{
		id:       FugueRootID,
		attached: true,
	}
	nodes := make(map[OpID]*fugueNode, 16)
	nodes[FugueRootID] = root
	return &PeritextRichText{
		replicaID:       replicaID,
		root:            root,
		nodes:           nodes,
		pendingByParent: make(map[OpID][]*fugueNode),
		tombstones:      make(map[OpID]struct{}),
		deleteOps:       make(map[OpID]PeritextOp),
		markOps:         make(map[OpID]PeritextOp),
	}
}

func (rt *PeritextRichText) nextOpIDLocked() OpID {
	rt.lamport++
	return OpID{
		Lamport:   rt.lamport,
		ReplicaID: rt.replicaID,
	}
}

func (rt *PeritextRichText) observeOpIDLocked(id OpID) {
	if id != FugueEndID && id.Lamport > rt.lamport {
		rt.lamport = id.Lamport
	}
}

func cloneAttrMap(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	cp := make(map[string]string, len(m))
	for k, v := range m {
		cp[k] = v
	}
	return cp
}

func insertChildSorted(list []*fugueNode, child *fugueNode) []*fugueNode {
	idx := sort.Search(len(list), func(i int) bool {
		return list[i].id.Compare(child.id) >= 0
	})
	if idx < len(list) && list[idx].id == child.id {
		return list
	}
	list = append(list, nil)
	copy(list[idx+1:], list[idx:])
	list[idx] = child
	return list
}

func (rt *PeritextRichText) attachSubtreeLocked(n *fugueNode) {
	parent, ok := rt.nodes[n.parentID]
	if !ok || !parent.attached {
		rt.pendingByParent[n.parentID] = append(rt.pendingByParent[n.parentID], n)
		return
	}
	if n.side == FugueLeft {
		parent.leftChildren = insertChildSorted(parent.leftChildren, n)
	} else {
		parent.rightChildren = insertChildSorted(parent.rightChildren, n)
	}
	n.attached = true

	// Recursively attach any buffered out-of-order children waiting on n.id.
	if waiting, hasWaiting := rt.pendingByParent[n.id]; hasWaiting {
		delete(rt.pendingByParent, n.id)
		for _, ch := range waiting {
			if !ch.attached {
				rt.attachSubtreeLocked(ch)
			}
		}
	}
}

// fullTraversalLocked returns all attached character nodes (excluding FugueRootID) in deterministic
// in-order Fugue tree sequence.
func (rt *PeritextRichText) fullTraversalLocked() []*fugueNode {
	capHint := len(rt.nodes)
	if capHint > 0 {
		capHint--
	}
	out := make([]*fugueNode, 0, capHint)
	var walk func(u *fugueNode)
	walk = func(u *fugueNode) {
		for _, lc := range u.leftChildren {
			walk(lc)
		}
		if u.id != FugueRootID {
			out = append(out, u)
		}
		for _, rc := range u.rightChildren {
			walk(rc)
		}
	}
	// Root has only rightChildren in Fugue, but walking leftChildren too is harmlessly empty.
	walk(rt.root)
	return out
}

func (rt *PeritextRichText) visibleNodesLocked(full []*fugueNode) []*fugueNode {
	vis := make([]*fugueNode, 0, len(full))
	for _, n := range full {
		if _, dead := rt.tombstones[n.id]; !dead {
			vis = append(vis, n)
		}
	}
	return vis
}

// InsertText inserts the UTF-8 runes of text at visible rune index `index` (`0 <= index <= Len()`).
// Multi-character insertions build a causal Fugue chain so concurrent insertions at the same cursor
// position never interleave character-by-character.
func (rt *PeritextRichText) InsertText(index int, text string) ([]PeritextOp, error) {
	if text == "" {
		return nil, nil
	}
	if !utf8.ValidString(text) {
		return nil, errors.New("crdt: invalid UTF-8 string")
	}
	runes := []rune(text)

	rt.mu.Lock()
	defer rt.mu.Unlock()

	full := rt.fullTraversalLocked()
	vis := rt.visibleNodesLocked(full)
	if index < 0 || index > len(vis) {
		return nil, ErrIndexOutOfRange
	}

	// Determine the left origin node L for the first inserted rune.
	var leftNode *fugueNode
	if index == 0 {
		leftNode = rt.root
	} else {
		leftNode = vis[index-1]
	}

	ops := make([]PeritextOp, 0, len(runes))
	for i, ch := range runes {
		id := rt.nextOpIDLocked()
		var parentID OpID
		var side FugueSide

		if i == 0 {
			if len(leftNode.rightChildren) == 0 {
				// L has no right subtree: attach as a rightChild of L.
				parentID = leftNode.id
				side = FugueRight
			} else {
				// L already has a right subtree: find the leftmost descendant of L.rightChildren[0]
				// (the node immediately following L in full in-order traversal), whose leftChildren
				// is guaranteed empty, and attach as its leftChild!
				curr := leftNode.rightChildren[0]
				for len(curr.leftChildren) > 0 {
					curr = curr.leftChildren[0]
				}
				parentID = curr.id
				side = FugueLeft
			}
		} else {
			// Subsequent runes in the same contiguous typing burst chain directly as rightChildren
			// of the immediately preceding newly created rune, forming an unbreakable causal chain.
			parentID = leftNode.id
			side = FugueRight
		}

		op := PeritextOp{
			Kind:   PeritextOpInsert,
			ID:     id,
			Parent: parentID,
			Side:   side,
			Rune:   ch,
		}
		node := &fugueNode{
			id:       id,
			parentID: parentID,
			side:     side,
			ch:       ch,
		}
		rt.nodes[id] = node
		rt.attachSubtreeLocked(node)
		leftNode = node
		ops = append(ops, op)
	}
	return ops, nil
}

// DeleteRange tombstones `length` visible runes starting at visible rune offset `start`.
// Tombstoned character OpIDs remain in the Fugue tree so Peritext boundary anchors stay intact.
func (rt *PeritextRichText) DeleteRange(start, length int) ([]PeritextOp, error) {
	if length == 0 {
		return nil, nil
	}
	if start < 0 || length < 0 {
		return nil, ErrIndexOutOfRange
	}

	rt.mu.Lock()
	defer rt.mu.Unlock()

	full := rt.fullTraversalLocked()
	vis := rt.visibleNodesLocked(full)
	if start+length > len(vis) {
		return nil, ErrIndexOutOfRange
	}

	ops := make([]PeritextOp, 0, length)
	for i := start; i < start+length; i++ {
		targetID := vis[i].id
		opID := rt.nextOpIDLocked()
		op := PeritextOp{
			Kind:     PeritextOpDelete,
			ID:       opID,
			TargetID: targetID,
		}
		rt.tombstones[targetID] = struct{}{}
		rt.deleteOps[opID] = op
		ops = append(ops, op)
	}
	return ops, nil
}

// AddMark applies an inline formatting mark (`bold`, `italic`, `code`, `link`, `comment`) across
// visible rune range `[start, end)` with Peritext `ExpandBefore` / `ExpandAfter` boundary semantics.
func (rt *PeritextRichText) AddMark(start, end int, markType MarkType, attrs map[string]string, expand MarkExpandOptions) (PeritextOp, error) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return rt.emitRangeMarkOpLocked(PeritextOpAddMark, start, end, markType, attrs, expand)
}

// RemoveMark removes an inline formatting mark across visible rune range `[start, end)` using
// Peritext boundary anchors, cleanly splitting or trimming any earlier overlapping mark spans.
func (rt *PeritextRichText) RemoveMark(start, end int, markType MarkType, expand MarkExpandOptions) (PeritextOp, error) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return rt.emitRangeMarkOpLocked(PeritextOpRemoveMark, start, end, markType, nil, expand)
}

func (rt *PeritextRichText) emitRangeMarkOpLocked(
	kind PeritextOpKind,
	start, end int,
	markType MarkType,
	attrs map[string]string,
	expand MarkExpandOptions,
) (PeritextOp, error) {
	if strings.TrimSpace(string(markType)) == "" || start < 0 || end <= start {
		return PeritextOp{}, ErrInvalidMarkRange
	}
	full := rt.fullTraversalLocked()
	vis := rt.visibleNodesLocked(full)
	if end > len(vis) {
		return PeritextOp{}, ErrInvalidMarkRange
	}

	var startAnchor BoundaryAnchor
	if !expand.ExpandBefore {
		startAnchor = BoundaryAnchor{TargetID: vis[start].id, Side: AnchorBefore}
	} else if start == 0 {
		startAnchor = BoundaryAnchor{TargetID: FugueRootID, Side: AnchorAfter}
	} else {
		startAnchor = BoundaryAnchor{TargetID: vis[start-1].id, Side: AnchorAfter}
	}

	var endAnchor BoundaryAnchor
	if !expand.ExpandAfter {
		endAnchor = BoundaryAnchor{TargetID: vis[end-1].id, Side: AnchorAfter}
	} else if end == len(vis) {
		endAnchor = BoundaryAnchor{TargetID: FugueEndID, Side: AnchorBefore}
	} else {
		endAnchor = BoundaryAnchor{TargetID: vis[end].id, Side: AnchorBefore}
	}

	opID := rt.nextOpIDLocked()
	op := PeritextOp{
		Kind:     kind,
		ID:       opID,
		Start:    startAnchor,
		End:      endAnchor,
		MarkType: markType,
		Attrs:    cloneAttrMap(attrs),
	}
	rt.markOps[opID] = op
	return op, nil
}

// AddMarkByAnchor creates a Peritext mark span anchored directly onto explicit live or tombstoned OpIDs.
func (rt *PeritextRichText) AddMarkByAnchor(startAnchor, endAnchor BoundaryAnchor, markType MarkType, attrs map[string]string) (PeritextOp, error) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if strings.TrimSpace(string(markType)) == "" {
		return PeritextOp{}, ErrInvalidMarkRange
	}
	if !rt.anchorKnownLocked(startAnchor.TargetID) || !rt.anchorKnownLocked(endAnchor.TargetID) {
		return PeritextOp{}, ErrUnknownAnchorID
	}
	opID := rt.nextOpIDLocked()
	op := PeritextOp{
		Kind:     PeritextOpAddMark,
		ID:       opID,
		Start:    startAnchor,
		End:      endAnchor,
		MarkType: markType,
		Attrs:    cloneAttrMap(attrs),
	}
	rt.markOps[opID] = op
	return op, nil
}

// RemoveMarkByAnchor emits a Peritext mark removal anchored directly onto explicit live or tombstoned OpIDs.
func (rt *PeritextRichText) RemoveMarkByAnchor(startAnchor, endAnchor BoundaryAnchor, markType MarkType) (PeritextOp, error) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if strings.TrimSpace(string(markType)) == "" {
		return PeritextOp{}, ErrInvalidMarkRange
	}
	if !rt.anchorKnownLocked(startAnchor.TargetID) || !rt.anchorKnownLocked(endAnchor.TargetID) {
		return PeritextOp{}, ErrUnknownAnchorID
	}
	opID := rt.nextOpIDLocked()
	op := PeritextOp{
		Kind:     PeritextOpRemoveMark,
		ID:       opID,
		Start:    startAnchor,
		End:      endAnchor,
		MarkType: markType,
	}
	rt.markOps[opID] = op
	return op, nil
}

func (rt *PeritextRichText) anchorKnownLocked(id OpID) bool {
	if id == FugueRootID || id == FugueEndID {
		return true
	}
	_, ok := rt.nodes[id]
	return ok
}

// ApplyOp idempotently applies a local or remote PeritextOp in any causal or out-of-order delivery permutation.
func (rt *PeritextRichText) ApplyOp(op PeritextOp) error {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return rt.applyOpLocked(op)
}

// ApplyOps applies a batch of PeritextOp operations in any delivery order.
func (rt *PeritextRichText) ApplyOps(ops []PeritextOp) error {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	for _, op := range ops {
		if err := rt.applyOpLocked(op); err != nil {
			return err
		}
	}
	return nil
}

func (rt *PeritextRichText) applyOpLocked(op PeritextOp) error {
	rt.observeOpIDLocked(op.ID)
	switch op.Kind {
	case PeritextOpInsert:
		if op.ID == FugueRootID || op.ID == FugueEndID {
			return errors.New("crdt: reserved sentinel OpID in insert")
		}
		rt.observeOpIDLocked(op.Parent)
		if _, exists := rt.nodes[op.ID]; exists {
			return nil
		}
		n := &fugueNode{
			id:       op.ID,
			parentID: op.Parent,
			side:     op.Side,
			ch:       op.Rune,
		}
		rt.nodes[op.ID] = n
		rt.attachSubtreeLocked(n)
		return nil

	case PeritextOpDelete:
		rt.observeOpIDLocked(op.TargetID)
		rt.tombstones[op.TargetID] = struct{}{}
		if _, exists := rt.deleteOps[op.ID]; !exists {
			rt.deleteOps[op.ID] = op
		}
		return nil

	case PeritextOpAddMark, PeritextOpRemoveMark:
		rt.observeOpIDLocked(op.Start.TargetID)
		rt.observeOpIDLocked(op.End.TargetID)
		if _, exists := rt.markOps[op.ID]; !exists {
			cp := op
			cp.Attrs = cloneAttrMap(op.Attrs)
			rt.markOps[op.ID] = cp
		}
		return nil

	default:
		return fmt.Errorf("crdt: unknown PeritextOpKind %q", op.Kind)
	}
}

// ExportOps exports all known insert, delete, and mark operations sorted deterministically by OpID.
func (rt *PeritextRichText) ExportOps() []PeritextOp {
	rt.mu.RLock()
	defer rt.mu.RUnlock()

	ops := make([]PeritextOp, 0, len(rt.nodes)+len(rt.deleteOps)+len(rt.markOps))
	for id, n := range rt.nodes {
		if id == FugueRootID {
			continue
		}
		ops = append(ops, PeritextOp{
			Kind:   PeritextOpInsert,
			ID:     n.id,
			Parent: n.parentID,
			Side:   n.side,
			Rune:   n.ch,
		})
	}
	for _, dop := range rt.deleteOps {
		ops = append(ops, dop)
	}
	for _, mop := range rt.markOps {
		cp := mop
		cp.Attrs = cloneAttrMap(mop.Attrs)
		ops = append(ops, cp)
	}
	sort.Slice(ops, func(i, j int) bool {
		return ops[i].ID.Compare(ops[j].ID) < 0
	})
	return ops
}

// Merge merges all operations from other into rt.
func (rt *PeritextRichText) Merge(other *PeritextRichText) error {
	if other == nil || other == rt {
		return nil
	}
	return rt.ApplyOps(other.ExportOps())
}

// VisibleOpIDs returns the ordered OpIDs of all currently visible characters.
func (rt *PeritextRichText) VisibleOpIDs() []OpID {
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	full := rt.fullTraversalLocked()
	vis := rt.visibleNodesLocked(full)
	out := make([]OpID, len(vis))
	for i, n := range vis {
		out[i] = n.id
	}
	return out
}

// AllOpIDs returns the ordered OpIDs of all attached characters (including tombstones).
func (rt *PeritextRichText) AllOpIDs() []OpID {
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	full := rt.fullTraversalLocked()
	out := make([]OpID, len(full))
	for i, n := range full {
		out[i] = n.id
	}
	return out
}

// Len returns the number of visible runes in the document.
func (rt *PeritextRichText) Len() int {
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	full := rt.fullTraversalLocked()
	count := 0
	for _, n := range full {
		if _, dead := rt.tombstones[n.id]; !dead {
			count++
		}
	}
	return count
}

// PlainText renders the visible plain-text string.
func (rt *PeritextRichText) PlainText() string {
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	full := rt.fullTraversalLocked()
	var sb strings.Builder
	sb.Grow(len(full))
	for _, n := range full {
		if _, dead := rt.tombstones[n.id]; !dead {
			sb.WriteRune(n.ch)
		}
	}
	return sb.String()
}

// resolveAnchorHalfPos maps a Peritext BoundaryAnchor onto the half-integer coordinate line:
//   After(ROOT)    -> 0
//   Before(char_i) -> 2*i + 1
//   After(char_i)  -> 2*i + 2
//   Before(END)    -> 2*M + 1
func resolveAnchorHalfPos(anchor BoundaryAnchor, fullIdx map[OpID]int, total int) (int, bool) {
	if anchor.TargetID == FugueRootID {
		return 0, true
	}
	if anchor.TargetID == FugueEndID {
		return 2*total + 1, true
	}
	idx, ok := fullIdx[anchor.TargetID]
	if !ok {
		return 0, false
	}
	if anchor.Side == AnchorBefore {
		return 2*idx + 1, true
	}
	return 2*idx + 2, true
}

func canonicalizeMarks(active map[MarkType]map[string]string) []MarkAnnotation {
	if len(active) == 0 {
		return nil
	}
	out := make([]MarkAnnotation, 0, len(active))
	for mt, attrs := range active {
		out = append(out, MarkAnnotation{
			Type:  mt,
			Attrs: cloneAttrMap(attrs),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Type < out[j].Type
	})
	return out
}

func sameMarkSlice(a, b []MarkAnnotation) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Type != b[i].Type || len(a[i].Attrs) != len(b[i].Attrs) {
			return false
		}
		for k, v := range a[i].Attrs {
			if bv, ok := b[i].Attrs[k]; !ok || bv != v {
				return false
			}
		}
	}
	return true
}

// FormattedSpans renders visible text and Peritext inline formatting spans deterministically.
// Because mark operations are applied in strict causal (Lamport, ReplicaID) order over the
// commutative Fugue character + tombstone sequence, FormattedSpans converges identically across
// all N! operation delivery permutations.
func (rt *PeritextRichText) FormattedSpans() []RichTextSpan {
	rt.mu.RLock()
	defer rt.mu.RUnlock()

	full := rt.fullTraversalLocked()
	if len(full) == 0 {
		return nil
	}

	fullIdx := make(map[OpID]int, len(full))
	type visChar struct {
		fullPos int
		ch      rune
		marks   map[MarkType]map[string]string
	}
	visChars := make([]visChar, 0, len(full))
	for i, n := range full {
		fullIdx[n.id] = i
		if _, dead := rt.tombstones[n.id]; !dead {
			visChars = append(visChars, visChar{
				fullPos: i,
				ch:      n.ch,
			})
		}
	}
	if len(visChars) == 0 {
		return nil
	}

	if len(rt.markOps) > 0 {
		sortedMarks := make([]PeritextOp, 0, len(rt.markOps))
		for _, mop := range rt.markOps {
			sortedMarks = append(sortedMarks, mop)
		}
		sort.Slice(sortedMarks, func(i, j int) bool {
			return sortedMarks[i].ID.Compare(sortedMarks[j].ID) < 0
		})

		totalFull := len(full)
		for _, mop := range sortedMarks {
			startPos, okS := resolveAnchorHalfPos(mop.Start, fullIdx, totalFull)
			endPos, okE := resolveAnchorHalfPos(mop.End, fullIdx, totalFull)
			if !okS || !okE || startPos >= endPos {
				continue
			}

			// Binary search visible characters whose fullPos satisfies 2*fullPos + 1 >= startPos.
			firstVis := sort.Search(len(visChars), func(k int) bool {
				return 2*visChars[k].fullPos+1 >= startPos
			})
			for k := firstVis; k < len(visChars); k++ {
				cEnd := 2*visChars[k].fullPos + 2
				if cEnd > endPos {
					break
				}
				if mop.Kind == PeritextOpAddMark {
					if visChars[k].marks == nil {
						visChars[k].marks = make(map[MarkType]map[string]string, 2)
					}
					visChars[k].marks[mop.MarkType] = cloneAttrMap(mop.Attrs)
				} else if visChars[k].marks != nil {
					delete(visChars[k].marks, mop.MarkType)
				}
			}
		}
	}

	// Coalesce adjacent visible characters with identical canonical MarkAnnotation slices.
	var spans []RichTextSpan
	var runText strings.Builder
	curMarks := canonicalizeMarks(visChars[0].marks)
	runText.WriteRune(visChars[0].ch)

	for i := 1; i < len(visChars); i++ {
		nextMarks := canonicalizeMarks(visChars[i].marks)
		if sameMarkSlice(curMarks, nextMarks) {
			runText.WriteRune(visChars[i].ch)
			continue
		}
		spans = append(spans, RichTextSpan{
			Text:  runText.String(),
			Marks: curMarks,
		})
		runText.Reset()
		runText.WriteRune(visChars[i].ch)
		curMarks = nextMarks
	}
	spans = append(spans, RichTextSpan{
		Text:  runText.String(),
		Marks: curMarks,
	})
	return spans
}

// ============================================================================
// 2. Kleppmann Cycle-Free Hierarchical MoveTree CRDT
// ============================================================================

const (
	// TreeRootID is the canonical live root of a MoveTree hierarchy.
	TreeRootID = "ROOT"
	// TrashRootID is the canonical trash root used to delete subtrees without resurrection anomalies.
	TrashRootID = "TRASH"
)

// MoveOp represents a replicated atomic tree move operation ordered by (Timestamp, ReplicaID).
type MoveOp struct {
	Timestamp   uint64            `json:"timestamp"`
	ReplicaID   string            `json:"replica_id"`
	NodeID      string            `json:"node_id"`
	NewParentID string            `json:"new_parent_id"`
	Meta        map[string]string `json:"meta,omitempty"`
}

// OpID returns the causal (Lamport, ReplicaID) identifier for this MoveOp.
func (op MoveOp) OpID() OpID {
	return OpID{Lamport: op.Timestamp, ReplicaID: op.ReplicaID}
}

// Compare returns -1 if op < other, 0 if op == other, and +1 if op > other in causal total order.
func (op MoveOp) Compare(other MoveOp) int {
	switch {
	case op.Timestamp < other.Timestamp:
		return -1
	case op.Timestamp > other.Timestamp:
		return 1
	default:
		return strings.Compare(op.ReplicaID, other.ReplicaID)
	}
}

// TreeNodeSnapshot captures a deterministic node view in a MoveTree hierarchy.
type TreeNodeSnapshot struct {
	ID       string            `json:"id"`
	ParentID string            `json:"parent_id"`
	Meta     map[string]string `json:"meta,omitempty"`
	Children []string          `json:"children,omitempty"`
}

// MoveTreeStats exposes diagnostic counters for MoveTree convergence and undo-redo replay.
type MoveTreeStats struct {
	TotalOps         int `json:"total_ops"`
	AppliedOps       int `json:"applied_ops"`
	RejectedCycleOps int `json:"rejected_cycle_ops"`
	UndoSteps        int `json:"undo_steps"`
	RedoSteps        int `json:"redo_steps"`
}

type moveLogEntry struct {
	op               MoveOp
	applied          bool
	createdNewParent bool
	hadPrevParent    bool
	prevParent       string
	prevMeta         map[string]string
}

// MoveTree implements Kleppmann et al.'s cycle-free replicated hierarchical tree CRDT.
// Concurrent moves are totally ordered by (Timestamp, ReplicaID); out-of-order arrivals trigger
// automatic undo-then-redo replay with exact application-time `IsAncestor(nodeID, newParentID)`
// cycle prevention, guaranteeing zero cycles, zero disconnected subtrees, and bit-for-bit convergence.
type MoveTree struct {
	mu        sync.RWMutex
	replicaID string
	clock     uint64

	parent map[string]string
	meta   map[string]map[string]string
	log    []moveLogEntry
	seen   map[OpID]struct{}

	undoSteps int
	redoSteps int
}

// NewMoveTree constructs an empty MoveTree replica with virtual roots TreeRootID ("ROOT") and TrashRootID ("TRASH").
func NewMoveTree(replicaID string) *MoveTree {
	replicaID = strings.TrimSpace(replicaID)
	if replicaID == "" {
		replicaID = "replica-default"
	}
	return &MoveTree{
		replicaID: replicaID,
		parent:    make(map[string]string),
		meta:      make(map[string]map[string]string),
		seen:      make(map[OpID]struct{}),
	}
}

// MoveNode generates and applies a local MoveOp moving nodeID under newParentID with optional metadata.
// Moving nodeID under TrashRootID ("TRASH") deletes the subtree cleanly.
func (t *MoveTree) MoveNode(nodeID, newParentID string, meta map[string]string) (MoveOp, error) {
	nodeID = strings.TrimSpace(nodeID)
	newParentID = strings.TrimSpace(newParentID)
	if nodeID == "" || newParentID == "" || nodeID == TreeRootID || nodeID == TrashRootID {
		return MoveOp{}, ErrInvalidMoveTarget
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	t.clock++
	op := MoveOp{
		Timestamp:   t.clock,
		ReplicaID:   t.replicaID,
		NodeID:      nodeID,
		NewParentID: newParentID,
		Meta:        cloneAttrMap(meta),
	}
	t.applyMoveOpLocked(op)
	return op, nil
}

// DeleteNode moves nodeID (and implicitly its entire descendant subtree) under TrashRootID ("TRASH").
func (t *MoveTree) DeleteNode(nodeID string) (MoveOp, error) {
	return t.MoveNode(nodeID, TrashRootID, nil)
}

// ApplyMoveOp applies a remote or replayed MoveOp idempotently, performing automatic undo-then-redo
// log replay whenever op arrives out of causal (Timestamp, ReplicaID) order.
func (t *MoveTree) ApplyMoveOp(op MoveOp) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.applyMoveOpLocked(op)
}

// ApplyMoveOps applies a slice of MoveOps in any order.
func (t *MoveTree) ApplyMoveOps(ops []MoveOp) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, op := range ops {
		t.applyMoveOpLocked(op)
	}
}

func (t *MoveTree) applyMoveOpLocked(op MoveOp) {
	op.NodeID = strings.TrimSpace(op.NodeID)
	op.NewParentID = strings.TrimSpace(op.NewParentID)
	opID := op.OpID()
	if _, dup := t.seen[opID]; dup {
		return
	}
	t.seen[opID] = struct{}{}
	if op.Timestamp > t.clock {
		t.clock = op.Timestamp
	}

	cpOp := op
	cpOp.Meta = cloneAttrMap(op.Meta)

	// Fast path: op is newer than all existing log entries -> append and apply directly.
	n := len(t.log)
	if n == 0 || t.log[n-1].op.Compare(cpOp) < 0 {
		t.log = append(t.log, moveLogEntry{op: cpOp})
		t.doOpLocked(&t.log[n])
		return
	}

	// Out-of-order arrival: locate exact causal index idx < n.
	idx := sort.Search(n, func(i int) bool {
		return t.log[i].op.Compare(cpOp) >= 0
	})

	// 1. Undo suffix from n-1 down to idx in strict reverse causal order.
	for i := n - 1; i >= idx; i-- {
		t.undoOpLocked(&t.log[i])
		t.undoSteps++
	}

	// 2. Splice cpOp into t.log at idx.
	t.log = append(t.log, moveLogEntry{})
	copy(t.log[idx+1:], t.log[idx:n])
	t.log[idx] = moveLogEntry{op: cpOp}

	// 3. Apply new op at idx and redo suffix idx+1 .. n in forward causal order.
	t.doOpLocked(&t.log[idx])
	for i := idx + 1; i <= n; i++ {
		t.doOpLocked(&t.log[i])
		t.redoSteps++
	}
}

// isAncestorLocked reports whether ancestorID is currently an ancestor of targetID.
func (t *MoveTree) isAncestorLocked(ancestorID, targetID string) bool {
	if ancestorID == "" || targetID == "" {
		return false
	}
	curr, ok := t.parent[targetID]
	maxHops := len(t.parent) + 2
	for hops := 0; ok && curr != "" && hops <= maxHops; hops++ {
		if curr == ancestorID {
			return true
		}
		if curr == TreeRootID || curr == TrashRootID {
			return false
		}
		curr, ok = t.parent[curr]
	}
	return false
}

func (t *MoveTree) doOpLocked(entry *moveLogEntry) {
	op := entry.op
	entry.applied = false
	entry.createdNewParent = false
	entry.hadPrevParent = false
	entry.prevParent = ""
	entry.prevMeta = nil

	if op.NodeID == "" || op.NewParentID == "" ||
		op.NodeID == TreeRootID || op.NodeID == TrashRootID ||
		op.NodeID == op.NewParentID {
		return
	}

	// Kleppmann cycle-prevention invariant at exact application time:
	// Reject if moving op.NodeID under op.NewParentID would make op.NodeID an ancestor of itself!
	if t.isAncestorLocked(op.NodeID, op.NewParentID) {
		return
	}

	// Ensure non-root target parent is anchored under TreeRootID so the forest is never disconnected.
	if op.NewParentID != TreeRootID && op.NewParentID != TrashRootID {
		if _, exists := t.parent[op.NewParentID]; !exists {
			t.parent[op.NewParentID] = TreeRootID
			entry.createdNewParent = true
		}
	}

	prevP, existed := t.parent[op.NodeID]
	entry.hadPrevParent = existed
	entry.prevParent = prevP
	entry.prevMeta = cloneAttrMap(t.meta[op.NodeID])

	t.parent[op.NodeID] = op.NewParentID
	if op.Meta != nil {
		t.meta[op.NodeID] = cloneAttrMap(op.Meta)
	}
	entry.applied = true
}

func (t *MoveTree) undoOpLocked(entry *moveLogEntry) {
	if !entry.applied {
		return
	}
	nodeID := entry.op.NodeID
	if entry.hadPrevParent {
		t.parent[nodeID] = entry.prevParent
		if entry.prevMeta != nil {
			t.meta[nodeID] = cloneAttrMap(entry.prevMeta)
		} else {
			delete(t.meta, nodeID)
		}
	} else {
		delete(t.parent, nodeID)
		delete(t.meta, nodeID)
	}

	if entry.createdNewParent {
		delete(t.parent, entry.op.NewParentID)
		delete(t.meta, entry.op.NewParentID)
	}
	entry.applied = false
}

// IsAncestor reports whether ancestorID is currently a strict ancestor of descendantID in the tree.
func (t *MoveTree) IsAncestor(ancestorID, descendantID string) bool {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.isAncestorLocked(strings.TrimSpace(ancestorID), strings.TrimSpace(descendantID))
}

// ParentOf returns the current parent ID of nodeID and true if nodeID exists in the tree.
func (t *MoveTree) ParentOf(nodeID string) (string, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	p, ok := t.parent[strings.TrimSpace(nodeID)]
	return p, ok
}

// NodeMeta returns a defensive copy of nodeID's metadata map.
func (t *MoveTree) NodeMeta(nodeID string) map[string]string {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return cloneAttrMap(t.meta[strings.TrimSpace(nodeID)])
}

// ChildrenOf returns the sorted child IDs currently parented directly under parentID.
func (t *MoveTree) ChildrenOf(parentID string) []string {
	parentID = strings.TrimSpace(parentID)
	t.mu.RLock()
	defer t.mu.RUnlock()
	var kids []string
	for child, p := range t.parent {
		if p == parentID {
			kids = append(kids, child)
		}
	}
	sort.Strings(kids)
	return kids
}

// IsTrashed reports whether nodeID currently resides inside the TrashRootID ("TRASH") subtree.
func (t *MoveTree) IsTrashed(nodeID string) bool {
	return t.IsAncestor(TrashRootID, nodeID)
}

// IsLive reports whether nodeID currently resides inside the live TreeRootID ("ROOT") subtree.
func (t *MoveTree) IsLive(nodeID string) bool {
	return t.IsAncestor(TreeRootID, nodeID)
}

// Subtree returns a deterministic pre-order snapshot of all nodes rooted at rootID (e.g. TreeRootID).
func (t *MoveTree) Subtree(rootID string) []TreeNodeSnapshot {
	rootID = strings.TrimSpace(rootID)
	t.mu.RLock()
	defer t.mu.RUnlock()

	childrenMap := make(map[string][]string)
	for child, p := range t.parent {
		childrenMap[p] = append(childrenMap[p], child)
	}
	for p := range childrenMap {
		sort.Strings(childrenMap[p])
	}

	if rootID != TreeRootID && rootID != TrashRootID {
		if _, ok := t.parent[rootID]; !ok {
			return nil
		}
	}

	var out []TreeNodeSnapshot
	visited := make(map[string]bool)
	var walk func(id string)
	walk = func(id string) {
		if visited[id] {
			return
		}
		visited[id] = true
		kids := childrenMap[id]
		var kidsCopy []string
		if len(kids) > 0 {
			kidsCopy = make([]string, len(kids))
			copy(kidsCopy, kids)
		}
		out = append(out, TreeNodeSnapshot{
			ID:       id,
			ParentID: t.parent[id],
			Meta:     cloneAttrMap(t.meta[id]),
			Children: kidsCopy,
		})
		for _, k := range kids {
			walk(k)
		}
	}
	walk(rootID)
	return out
}

// CheckInvariants verifies that the tree contains zero cycles and zero disconnected components
// (every node reaches either TreeRootID or TrashRootID in finite hops).
func (t *MoveTree) CheckInvariants() error {
	t.mu.RLock()
	defer t.mu.RUnlock()

	maxHops := len(t.parent) + 1
	for node := range t.parent {
		curr := node
		seenPath := make(map[string]bool, 8)
		reachedRoot := false
		for hop := 0; hop <= maxHops; hop++ {
			if seenPath[curr] {
				return fmt.Errorf("crdt: cycle detected involving node %q", curr)
			}
			seenPath[curr] = true
			p, ok := t.parent[curr]
			if !ok {
				return fmt.Errorf("crdt: disconnected node %q has unanchored ancestor %q", node, curr)
			}
			if p == TreeRootID || p == TrashRootID {
				reachedRoot = true
				break
			}
			curr = p
		}
		if !reachedRoot {
			return fmt.Errorf("crdt: node %q failed to reach ROOT or TRASH", node)
		}
	}
	return nil
}

// ExportOps returns a copy of all causally ordered MoveOps in the replica's log.
func (t *MoveTree) ExportOps() []MoveOp {
	t.mu.RLock()
	defer t.mu.RUnlock()
	out := make([]MoveOp, len(t.log))
	for i, e := range t.log {
		cp := e.op
		cp.Meta = cloneAttrMap(e.op.Meta)
		out[i] = cp
	}
	return out
}

// Merge merges all MoveOps from other into t.
func (t *MoveTree) Merge(other *MoveTree) {
	if other == nil || other == t {
		return
	}
	t.ApplyMoveOps(other.ExportOps())
}

// Stats returns operation, cycle-rejection, and undo/redo replay counters.
func (t *MoveTree) Stats() MoveTreeStats {
	t.mu.RLock()
	defer t.mu.RUnlock()
	applied := 0
	for _, e := range t.log {
		if e.applied {
			applied++
		}
	}
	return MoveTreeStats{
		TotalOps:         len(t.log),
		AppliedOps:       applied,
		RejectedCycleOps: len(t.log) - applied,
		UndoSteps:        t.undoSteps,
		RedoSteps:        t.redoSteps,
	}
}
