package lsp

import (
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ErrInvalidRenameIdentifier indicates an empty or syntactically invalid rename target.
var ErrInvalidRenameIdentifier = errors.New("lsp: invalid rename identifier")

// ErrSymbolNotRenameable indicates no renameable route or Live action exists at the cursor.
var ErrSymbolNotRenameable = errors.New("lsp: no renameable route or Live action symbol at position")

// ============================================================================
// 1. Balanced UTF-16 Incremental TextRope
// ============================================================================

const (
	ropeTargetLeafBytes = 384
	ropeMaxLeafBytes    = 512
	ropeCoalesceBytes   = 160
)

type ropeNode struct {
	left  *ropeNode
	right *ropeNode
	text  string // non-empty only on leaves (left == nil && right == nil)

	height        int
	byteLen       int
	utf16Len      int
	lineBreaks    int
	lastLineUTF16 int
	firstByte     byte
	lastByte      byte
}

// TextRope is an AVL-balanced binary tree of UTF-8 text chunks maintaining
// O(1) subtree byte length, line-break count, and UTF-16 code-unit metrics for
// O(log N) incremental LSP 3.17 edits and UTF-16 <-> byte coordinate conversion.
//
// Invariants maintained across all splits, joins, rotations, inserts, and deletes:
//  1. Multi-byte UTF-8 code points are never split across adjacent leaf nodes.
//  2. CRLF ("\r\n") pairs are never split across adjacent leaf nodes (any seam
//     where left ends with '\r' and right begins with '\n' is coalesced on join).
//  3. Every internal node satisfies the AVL balance invariant |h(left) - h(right)| <= 1.
type TextRope struct {
	root *ropeNode
}

// NewTextRope constructs a balanced TextRope from text.
func NewTextRope(text string) *TextRope {
	return &TextRope{
		root: buildRopeRoot(text),
	}
}

// Len returns the total UTF-8 byte length of the rope in O(1).
func (r *TextRope) Len() int {
	if r == nil || r.root == nil {
		return 0
	}
	return r.root.byteLen
}

// UTF16Len returns the total UTF-16 code-unit length of the rope in O(1).
func (r *TextRope) UTF16Len() int {
	if r == nil || r.root == nil {
		return 0
	}
	return r.root.utf16Len
}

// LineCount returns the total number of lines in the rope (1 + lineBreaks) in O(1).
func (r *TextRope) LineCount() int {
	if r == nil || r.root == nil {
		return 1
	}
	return 1 + r.root.lineBreaks
}

// TreeHeight returns the current AVL height of the rope (0 when empty).
func (r *TextRope) TreeHeight() int {
	if r == nil || r.root == nil {
		return 0
	}
	return r.root.height
}

// String materializes the entire rope into a single Go string in O(N).
func (r *TextRope) String() string {
	if r == nil || r.root == nil {
		return ""
	}
	if r.root.left == nil {
		return r.root.text
	}
	var sb strings.Builder
	sb.Grow(r.root.byteLen)
	writeRopeNode(&sb, r.root)
	return sb.String()
}

// Slice extracts the substring for the UTF-8 byte range [startByte, endByte) in O(log N + K),
// clamping out-of-bounds indices to [0, r.Len()].
func (r *TextRope) Slice(startByte, endByte int) string {
	total := r.Len()
	if total == 0 {
		return ""
	}
	if startByte < 0 {
		startByte = 0
	}
	if endByte > total {
		endByte = total
	}
	if endByte <= startByte {
		return ""
	}
	if single, ok := sliceSingleLeaf(r.root, startByte, endByte); ok {
		return single
	}
	var sb strings.Builder
	sb.Grow(endByte - startByte)
	writeRopeSlice(&sb, r.root, startByte, endByte)
	return sb.String()
}

// Insert inserts text at UTF-8 byteOffset in O(log N + len(text)).
// Returns ErrPositionOutOfRange if byteOffset is outside [0, r.Len()], or
// ErrInvalidPosition if byteOffset splits a multi-byte UTF-8 rune.
func (r *TextRope) Insert(byteOffset int, text string) error {
	total := r.Len()
	if byteOffset < 0 || byteOffset > total {
		return fmt.Errorf("%w: byte offset %d out of [0, %d]", ErrPositionOutOfRange, byteOffset, total)
	}
	if !r.isRuneBoundary(byteOffset) {
		return fmt.Errorf("%w: byte offset %d splits multi-byte UTF-8 rune", ErrInvalidPosition, byteOffset)
	}
	if len(text) == 0 {
		return nil
	}
	left, right := splitNode(r.root, byteOffset)
	mid := buildRopeRoot(text)
	r.root = joinAVL(joinAVL(left, mid), right)
	return nil
}

// Delete removes the UTF-8 byte span [startByte, endByte) in O(log N).
// Returns ErrInvalidPosition for negative or inverted bounds or mid-rune offsets,
// and ErrPositionOutOfRange for offsets exceeding r.Len().
func (r *TextRope) Delete(startByte, endByte int) error {
	if startByte < 0 || endByte < 0 || endByte < startByte {
		return fmt.Errorf("%w: invalid delete span [%d, %d)", ErrInvalidPosition, startByte, endByte)
	}
	total := r.Len()
	if startByte > total || endByte > total {
		return fmt.Errorf("%w: delete span [%d, %d) exceeds length %d", ErrPositionOutOfRange, startByte, endByte, total)
	}
	if !r.isRuneBoundary(startByte) || !r.isRuneBoundary(endByte) {
		return fmt.Errorf("%w: delete span [%d, %d) splits multi-byte UTF-8 rune", ErrInvalidPosition, startByte, endByte)
	}
	if startByte == endByte {
		return nil
	}
	left, rest := splitNode(r.root, startByte)
	_, right := splitNode(rest, endByte-startByte)
	r.root = joinAVL(left, right)
	return nil
}

// ApplyIncrementalChange applies a single LSP 3.17 TextDocumentContentChangeEvent
// (either a full replacement when Range == nil or an O(log N) ranged UTF-16 patch).
func (r *TextRope) ApplyIncrementalChange(change TextDocumentContentChangeEvent) error {
	if change.Range == nil {
		r.root = buildRopeRoot(change.Text)
		return nil
	}
	if comparePos(change.Range.End, change.Range.Start) < 0 {
		return fmt.Errorf("%w: end (%d,%d) precedes start (%d,%d)",
			ErrInvalidPosition,
			change.Range.End.Line, change.Range.End.Character,
			change.Range.Start.Line, change.Range.Start.Character)
	}
	start, err := r.LineColUTF16ToByte(change.Range.Start)
	if err != nil {
		return err
	}
	end, err := r.LineColUTF16ToByte(change.Range.End)
	if err != nil {
		return err
	}
	if end < start {
		end = start
	}
	left, rest := splitNode(r.root, start)
	_, right := splitNode(rest, end-start)
	if len(change.Text) == 0 {
		r.root = joinAVL(left, right)
		return nil
	}
	mid := buildRopeRoot(change.Text)
	r.root = joinAVL(joinAVL(left, mid), right)
	return nil
}

// ApplyIncrementalChanges applies a batch of LSP 3.17 content changes sequentially.
func (r *TextRope) ApplyIncrementalChanges(changes []TextDocumentContentChangeEvent) error {
	for i, ch := range changes {
		if err := r.ApplyIncrementalChange(ch); err != nil {
			return fmt.Errorf("change[%d]: %w", i, err)
		}
	}
	return nil
}

// ByteToLineColUTF16 translates a 0-based UTF-8 byte offset into a 0-based LSP 3.17
// UTF-16 Position (Line, Character) in O(log N) tree traversal, matching ByteOffsetToPosition.
func (r *TextRope) ByteToLineColUTF16(byteOffset int) Position {
	total := r.Len()
	if byteOffset <= 0 || total == 0 {
		return Position{Line: 0, Character: 0}
	}
	if byteOffset > total {
		byteOffset = total
	}

	accLine := 0
	accCharUTF16 := 0
	remBytes := byteOffset
	n := r.root

	for n.left != nil {
		if remBytes < n.left.byteLen {
			n = n.left
			continue
		}
		if n.left.lineBreaks > 0 {
			accLine += n.left.lineBreaks
			accCharUTF16 = n.left.lastLineUTF16
		} else {
			accCharUTF16 += n.left.lastLineUTF16
		}
		remBytes -= n.left.byteLen
		n = n.right
	}

	leafPos := ByteOffsetToPosition(n.text, remBytes)
	if leafPos.Line > 0 {
		return Position{
			Line:      accLine + leafPos.Line,
			Character: leafPos.Character,
		}
	}
	return Position{
		Line:      accLine,
		Character: accCharUTF16 + leafPos.Character,
	}
}

// LineColUTF16ToByte translates a 0-based LSP 3.17 UTF-16 Position into a 0-based
// UTF-8 byte offset in O(log N) tree traversal, matching PositionToByteOffset
// (including CRLF clamping and mid-surrogate UTF-8 rune-start snapping).
func (r *TextRope) LineColUTF16ToByte(pos Position) (int, error) {
	if pos.Line < 0 || pos.Character < 0 {
		return 0, fmt.Errorf("%w: (%d, %d)", ErrInvalidPosition, pos.Line, pos.Character)
	}
	if r == nil || r.root == nil {
		if pos.Line > 0 {
			return 0, fmt.Errorf("%w: line %d exceeds document lines (0)", ErrPositionOutOfRange, pos.Line)
		}
		return 0, nil
	}
	if pos.Line > r.root.lineBreaks {
		return 0, fmt.Errorf("%w: line %d exceeds document lines (%d)", ErrPositionOutOfRange, pos.Line, r.root.lineBreaks)
	}

	lineStartByte := 0
	if pos.Line > 0 {
		lineStartByte = findLineStartByte(r.root, pos.Line)
	}
	if pos.Character == 0 || lineStartByte >= r.root.byteLen {
		return lineStartByte, nil
	}
	byteOff, _, _ := walkLineUTF16(r.root, lineStartByte, pos.Character)
	return byteOff, nil
}

// --- Internal Rope Mechanics ---

func computeLeafMetrics(s string) (utf16Units, lineBreaks, lastLineUTF16 int) {
	i := 0
	for i < len(s) {
		b := s[i]
		if b == '\r' {
			if i+1 < len(s) && s[i+1] == '\n' {
				utf16Units += 2
				lineBreaks++
				lastLineUTF16 = 0
				i += 2
				continue
			}
			utf16Units++
			lineBreaks++
			lastLineUTF16 = 0
			i++
			continue
		}
		if b == '\n' {
			utf16Units++
			lineBreaks++
			lastLineUTF16 = 0
			i++
			continue
		}
		if b < utf8.RuneSelf {
			utf16Units++
			lastLineUTF16++
			i++
			continue
		}
		ru, size := utf8.DecodeRuneInString(s[i:])
		if ru >= 0x10000 {
			utf16Units += 2
			lastLineUTF16 += 2
		} else {
			utf16Units++
			lastLineUTF16++
		}
		i += size
	}
	return utf16Units, lineBreaks, lastLineUTF16
}

func newLeaf(s string) *ropeNode {
	if len(s) == 0 {
		return nil
	}
	u16, breaks, lastU16 := computeLeafMetrics(s)
	return &ropeNode{
		text:          s,
		height:        1,
		byteLen:       len(s),
		utf16Len:      u16,
		lineBreaks:    breaks,
		lastLineUTF16: lastU16,
		firstByte:     s[0],
		lastByte:      s[len(s)-1],
	}
}

func newInternal(left, right *ropeNode) *ropeNode {
	if left == nil {
		return right
	}
	if right == nil {
		return left
	}
	h := left.height
	if right.height > h {
		h = right.height
	}
	lastU16 := left.lastLineUTF16 + right.lastLineUTF16
	if right.lineBreaks > 0 {
		lastU16 = right.lastLineUTF16
	}
	return &ropeNode{
		left:          left,
		right:         right,
		height:        h + 1,
		byteLen:       left.byteLen + right.byteLen,
		utf16Len:      left.utf16Len + right.utf16Len,
		lineBreaks:    left.lineBreaks + right.lineBreaks,
		lastLineUTF16: lastU16,
		firstByte:     left.firstByte,
		lastByte:      right.lastByte,
	}
}

func buildRopeRoot(s string) *ropeNode {
	if len(s) == 0 {
		return nil
	}
	if len(s) <= ropeMaxLeafBytes {
		return newLeaf(s)
	}
	var leaves []*ropeNode
	for i := 0; i < len(s); {
		rem := len(s) - i
		if rem <= ropeMaxLeafBytes {
			leaves = append(leaves, newLeaf(s[i:]))
			break
		}
		cut := i + ropeTargetLeafBytes
		for cut < len(s) && !utf8.RuneStart(s[cut]) {
			cut++
		}
		if cut > i && cut < len(s) && s[cut-1] == '\r' && s[cut] == '\n' {
			cut++
		}
		leaves = append(leaves, newLeaf(s[i:cut]))
		i = cut
	}
	return buildBalancedFromLeaves(leaves)
}

func buildBalancedFromLeaves(leaves []*ropeNode) *ropeNode {
	switch len(leaves) {
	case 0:
		return nil
	case 1:
		return leaves[0]
	case 2:
		return newInternal(leaves[0], leaves[1])
	default:
		mid := len(leaves) / 2
		return newInternal(
			buildBalancedFromLeaves(leaves[:mid]),
			buildBalancedFromLeaves(leaves[mid:]),
		)
	}
}

func nodeHeight(n *ropeNode) int {
	if n == nil {
		return 0
	}
	return n.height
}

func balanceFactor(n *ropeNode) int {
	if n == nil {
		return 0
	}
	return nodeHeight(n.left) - nodeHeight(n.right)
}

func rotateRight(y *ropeNode) *ropeNode {
	x := y.left
	t2 := x.right
	return newInternal(x.left, newInternal(t2, y.right))
}

func rotateLeft(x *ropeNode) *ropeNode {
	y := x.right
	t2 := y.left
	return newInternal(newInternal(x.left, t2), y.right)
}

func rebalanceAVL(n *ropeNode) *ropeNode {
	if n == nil || n.left == nil {
		return n
	}
	bf := balanceFactor(n)
	if bf > 1 {
		if balanceFactor(n.left) < 0 {
			return rotateRight(newInternal(rotateLeft(n.left), n.right))
		}
		return rotateRight(n)
	}
	if bf < -1 {
		if balanceFactor(n.right) > 0 {
			return rotateLeft(newInternal(n.left, rotateRight(n.right)))
		}
		return rotateLeft(n)
	}
	return n
}

func appendRightmostText(n *ropeNode, suffix string) *ropeNode {
	if n == nil {
		return buildRopeRoot(suffix)
	}
	if n.left == nil {
		return buildRopeRoot(n.text + suffix)
	}
	return rebalanceAVL(newInternal(n.left, appendRightmostText(n.right, suffix)))
}

func rightmostLeafLen(n *ropeNode) int {
	for n != nil && n.right != nil {
		n = n.right
	}
	if n == nil {
		return 0
	}
	return n.byteLen
}

func joinAVL(left, right *ropeNode) *ropeNode {
	if left == nil {
		return right
	}
	if right == nil {
		return left
	}
	// Preserve CRLF invariant: never allow '\r' at the end of left and '\n' at the start of right.
	if left.lastByte == '\r' && right.firstByte == '\n' {
		_, right = splitNode(right, 1)
		left = appendRightmostText(left, "\n")
		if right == nil {
			return left
		}
	}
	// Coalesce small adjacent leaves to keep chunk density high under single-char typing.
	if left.left == nil && right.left == nil && left.byteLen+right.byteLen <= ropeMaxLeafBytes {
		return newLeaf(left.text + right.text)
	}
	if right.left == nil && right.byteLen <= 64 && rightmostLeafLen(left)+right.byteLen <= ropeCoalesceBytes {
		return appendRightmostText(left, right.text)
	}
	return joinAVLBalanced(left, right)
}

func joinAVLBalanced(left, right *ropeNode) *ropeNode {
	if left == nil {
		return right
	}
	if right == nil {
		return left
	}
	if left.height > right.height+1 {
		return rebalanceAVL(newInternal(left.left, joinAVLBalanced(left.right, right)))
	}
	if right.height > left.height+1 {
		return rebalanceAVL(newInternal(joinAVLBalanced(left, right.left), right.right))
	}
	return newInternal(left, right)
}

func splitNode(n *ropeNode, byteOffset int) (*ropeNode, *ropeNode) {
	if n == nil {
		return nil, nil
	}
	if byteOffset <= 0 {
		return nil, n
	}
	if byteOffset >= n.byteLen {
		return n, nil
	}
	if n.left == nil {
		return newLeaf(n.text[:byteOffset]), newLeaf(n.text[byteOffset:])
	}
	if byteOffset < n.left.byteLen {
		ll, lr := splitNode(n.left, byteOffset)
		return ll, joinAVL(lr, n.right)
	}
	if byteOffset == n.left.byteLen {
		return n.left, n.right
	}
	rl, rr := splitNode(n.right, byteOffset-n.left.byteLen)
	return joinAVL(n.left, rl), rr
}

func (r *TextRope) byteAt(offset int) byte {
	n := r.root
	rem := offset
	for n.left != nil {
		if rem < n.left.byteLen {
			n = n.left
		} else {
			rem -= n.left.byteLen
			n = n.right
		}
	}
	return n.text[rem]
}

func (r *TextRope) isRuneBoundary(offset int) bool {
	total := r.Len()
	if offset <= 0 || offset >= total {
		return true
	}
	return utf8.RuneStart(r.byteAt(offset))
}

func findLineStartByte(root *ropeNode, targetBreaks int) int {
	accBytes := 0
	remBreaks := targetBreaks
	n := root
	for n.left != nil {
		if n.left.lineBreaks >= remBreaks {
			n = n.left
		} else {
			accBytes += n.left.byteLen
			remBreaks -= n.left.lineBreaks
			n = n.right
		}
	}
	i := 0
	for i < len(n.text) && remBreaks > 0 {
		b := n.text[i]
		if b == '\r' {
			if i+1 < len(n.text) && n.text[i+1] == '\n' {
				i += 2
			} else {
				i++
			}
			remBreaks--
			continue
		}
		if b == '\n' {
			i++
			remBreaks--
			continue
		}
		i++
	}
	return accBytes + i
}

func walkLineUTF16(n *ropeNode, startByte, remUTF16 int) (byteOff, nextRem int, stopped bool) {
	if n == nil {
		return 0, remUTF16, true
	}
	if n.left != nil {
		if startByte >= n.left.byteLen {
			offR, remR, stopR := walkLineUTF16(n.right, startByte-n.left.byteLen, remUTF16)
			return n.left.byteLen + offR, remR, stopR
		}
		if startByte == 0 && n.lineBreaks == 0 && n.utf16Len <= remUTF16 {
			return n.byteLen, remUTF16 - n.utf16Len, false
		}
		offL, remL, stopL := walkLineUTF16(n.left, startByte, remUTF16)
		if stopL {
			return offL, remL, true
		}
		if remL == 0 {
			return n.left.byteLen, 0, true
		}
		offR, remR, stopR := walkLineUTF16(n.right, 0, remL)
		return n.left.byteLen + offR, remR, stopR
	}

	i := startByte
	for i < len(n.text) && remUTF16 > 0 {
		b := n.text[i]
		if b == '\r' || b == '\n' {
			return i, remUTF16, true
		}
		if b < utf8.RuneSelf {
			remUTF16--
			i++
			continue
		}
		ru, size := utf8.DecodeRuneInString(n.text[i:])
		units := 1
		if ru >= 0x10000 {
			units = 2
		}
		if units > remUTF16 {
			// Mid-surrogate snap to the start of the 4-byte UTF-8 rune.
			return i, remUTF16, true
		}
		remUTF16 -= units
		i += size
	}
	if i < len(n.text) {
		return i, 0, true
	}
	return len(n.text), remUTF16, false
}

func sliceSingleLeaf(n *ropeNode, startByte, endByte int) (string, bool) {
	for n != nil && n.left != nil {
		if endByte <= n.left.byteLen {
			n = n.left
			continue
		}
		if startByte >= n.left.byteLen {
			startByte -= n.left.byteLen
			endByte -= n.left.byteLen
			n = n.right
			continue
		}
		return "", false
	}
	if n == nil {
		return "", true
	}
	return n.text[startByte:endByte], true
}

func writeRopeNode(sb *strings.Builder, n *ropeNode) {
	if n == nil {
		return
	}
	if n.left == nil {
		sb.WriteString(n.text)
		return
	}
	writeRopeNode(sb, n.left)
	writeRopeNode(sb, n.right)
}

func writeRopeSlice(sb *strings.Builder, n *ropeNode, startByte, endByte int) {
	if n == nil || endByte <= startByte || startByte >= n.byteLen || endByte <= 0 {
		return
	}
	if n.left == nil {
		s := startByte
		if s < 0 {
			s = 0
		}
		e := endByte
		if e > len(n.text) {
			e = len(n.text)
		}
		sb.WriteString(n.text[s:e])
		return
	}
	leftLen := n.left.byteLen
	if startByte < leftLen {
		lEnd := endByte
		if lEnd > leftLen {
			lEnd = leftLen
		}
		writeRopeSlice(sb, n.left, startByte, lEnd)
	}
	if endByte > leftLen {
		rStart := startByte - leftLen
		if rStart < 0 {
			rStart = 0
		}
		writeRopeSlice(sb, n.right, rStart, endByte-leftLen)
	}
}

// ============================================================================
// 2. LSP 3.17 Semantic Tokens (5-Tuple Delta Encoded)
// ============================================================================

// Standard tokenType indices in DefaultSemanticTokensLegend().TokenTypes.
const (
	SemTokenKeyword  uint32 = 0
	SemTokenFunction uint32 = 1
	SemTokenString   uint32 = 2
	SemTokenClass    uint32 = 3
	SemTokenMethod   uint32 = 4
	SemTokenProperty uint32 = 5
	SemTokenVariable uint32 = 6
	SemTokenComment  uint32 = 7
	SemTokenMacro    uint32 = 8
)

// Standard tokenModifiers bitflags in DefaultSemanticTokensLegend().TokenModifiers.
const (
	SemModDeclaration    uint32 = 1 << 0
	SemModReadonly       uint32 = 1 << 1
	SemModDefaultLibrary uint32 = 1 << 2
	SemModModification   uint32 = 1 << 3
)

// SemanticTokensLegend maps integer tokenType indices and tokenModifiers bitmasks
// in SemanticTokens.Data to standard LSP 3.17 names.
type SemanticTokensLegend struct {
	TokenTypes     []string `json:"tokenTypes"`
	TokenModifiers []string `json:"tokenModifiers"`
}

// SemanticTokensOptions advertises LSP 3.17 semantic token capabilities.
type SemanticTokensOptions struct {
	Legend SemanticTokensLegend `json:"legend"`
	Full   bool                 `json:"full"`
}

// SemanticTokensParams is sent with "textDocument/semanticTokens/full".
type SemanticTokensParams struct {
	TextDocument TextDocumentIdentifier `json:"textDocument"`
}

// SemanticTokens carries the LSP 3.17 5-tuple delta-encoded token array:
// [lineDelta, startCharDelta, lengthUTF16, tokenType, tokenModifiers, ...].
type SemanticTokens struct {
	ResultID string   `json:"resultId,omitempty"`
	Data     []uint32 `json:"data"`
}

// DecodedSemanticToken represents an absolute UTF-16 semantic token unpacked from
// a 5-tuple delta-encoded SemanticTokens payload.
type DecodedSemanticToken struct {
	Line           int
	StartChar      int
	Length         int
	TokenType      string
	TokenTypeIndex uint32
	TokenModifiers uint32
}

// DefaultSemanticTokensLegend returns RawGo's canonical LSP 3.17 SemanticTokensLegend.
func DefaultSemanticTokensLegend() SemanticTokensLegend {
	return SemanticTokensLegend{
		TokenTypes: []string{
			"keyword",
			"function",
			"string",
			"class",
			"method",
			"property",
			"variable",
			"comment",
			"macro",
		},
		TokenModifiers: []string{
			"declaration",
			"readonly",
			"defaultLibrary",
			"modification",
		},
	}
}

// DecodeSemanticTokens unpacks a 5-tuple delta-encoded LSP SemanticTokens.Data slice
// back into absolute UTF-16 positions for inspection and verification.
func DecodeSemanticTokens(data []uint32, legend SemanticTokensLegend) []DecodedSemanticToken {
	if len(data) < 5 {
		return nil
	}
	out := make([]DecodedSemanticToken, 0, len(data)/5)
	curLine := 0
	curChar := 0
	for i := 0; i+4 < len(data); i += 5 {
		dLine := int(data[i])
		dChar := int(data[i+1])
		length := int(data[i+2])
		tIdx := data[i+3]
		tMod := data[i+4]

		if dLine > 0 {
			curLine += dLine
			curChar = dChar
		} else {
			curChar += dChar
		}
		typeName := ""
		if int(tIdx) < len(legend.TokenTypes) {
			typeName = legend.TokenTypes[tIdx]
		}
		out = append(out, DecodedSemanticToken{
			Line:           curLine,
			StartChar:      curChar,
			Length:         length,
			TokenType:      typeName,
			TokenTypeIndex: tIdx,
			TokenModifiers: tMod,
		})
	}
	return out
}

type rawSemSpan struct {
	line      int
	startChar int
	length    int
	tokType   uint32
	tokMod    uint32
	priority  int
}

// EncodeSemanticTokensFull computes LSP 3.17 5-tuple delta-encoded semantic tokens
// (`lineDelta, startCharDelta, length, tokenType, tokenModifiers`) for `.rawgo.html` /
// `.blade.html` templates (directives, routes, Live components/actions, helpers, comments)
// and `.env` / `.env.example` configuration files (keys, interpolations, values, comments).
func EncodeSemanticTokensFull(doc Document, idx *WorkspaceIndex) SemanticTokens {
	rope := NewTextRope(doc.Text)
	var spans []rawSemSpan

	switch {
	case isEnvDocument(doc):
		spans = collectEnvSemanticSpans(doc, rope, idx)
	case isBladeOrHTMLDocument(doc):
		spans = collectBladeSemanticSpans(doc, rope, idx)
	default:
		return SemanticTokens{Data: []uint32{}}
	}

	if len(spans) == 0 {
		return SemanticTokens{Data: []uint32{}}
	}

	sort.Slice(spans, func(i, j int) bool {
		if spans[i].line != spans[j].line {
			return spans[i].line < spans[j].line
		}
		if spans[i].startChar != spans[j].startChar {
			return spans[i].startChar < spans[j].startChar
		}
		if spans[i].priority != spans[j].priority {
			return spans[i].priority > spans[j].priority
		}
		return spans[i].length > spans[j].length
	})

	// Filter overlapping spans on the same line while preserving highest-priority inner tokens.
	filtered := make([]rawSemSpan, 0, len(spans))
	prevLine := -1
	prevEnd := 0
	for _, sp := range spans {
		if sp.length <= 0 {
			continue
		}
		if sp.line == prevLine && sp.startChar < prevEnd {
			continue
		}
		filtered = append(filtered, sp)
		prevLine = sp.line
		prevEnd = sp.startChar + sp.length
	}

	data := make([]uint32, 0, len(filtered)*5)
	curLine := 0
	curChar := 0
	for _, sp := range filtered {
		dLine := sp.line - curLine
		dChar := sp.startChar
		if dLine == 0 {
			dChar = sp.startChar - curChar
		}
		data = append(data,
			uint32(dLine),
			uint32(dChar),
			uint32(sp.length),
			sp.tokType,
			sp.tokMod,
		)
		curLine = sp.line
		curChar = sp.startChar
	}
	return SemanticTokens{Data: data}
}

func addByteSpanTokens(spans *[]rawSemSpan, text string, rope *TextRope, startByte, endByte int, tokType, tokMod uint32, priority int) {
	if startByte < 0 {
		startByte = 0
	}
	if endByte > len(text) {
		endByte = len(text)
	}
	if endByte <= startByte {
		return
	}
	// Split across line breaks so every emitted semantic token is strictly single-line per LSP 3.17.
	segStart := startByte
	i := startByte
	for i < endByte {
		if text[i] == '\r' || text[i] == '\n' {
			if i > segStart {
				pStart := rope.ByteToLineColUTF16(segStart)
				pEnd := rope.ByteToLineColUTF16(i)
				if pEnd.Character > pStart.Character {
					*spans = append(*spans, rawSemSpan{
						line:      pStart.Line,
						startChar: pStart.Character,
						length:    pEnd.Character - pStart.Character,
						tokType:   tokType,
						tokMod:    tokMod,
						priority:  priority,
					})
				}
			}
			if text[i] == '\r' && i+1 < endByte && text[i+1] == '\n' {
				i += 2
			} else {
				i++
			}
			segStart = i
			continue
		}
		i++
	}
	if endByte > segStart {
		pStart := rope.ByteToLineColUTF16(segStart)
		pEnd := rope.ByteToLineColUTF16(endByte)
		if pEnd.Character > pStart.Character {
			*spans = append(*spans, rawSemSpan{
				line:      pStart.Line,
				startChar: pStart.Character,
				length:    pEnd.Character - pStart.Character,
				tokType:   tokType,
				tokMod:    tokMod,
				priority:  priority,
			})
		}
	}
}

func collectBladeSemanticSpans(doc Document, rope *TextRope, idx *WorkspaceIndex) []rawSemSpan {
	text := doc.Text
	ac := AnalysisContext{Document: doc, Index: idx}
	scan := scanBladeDocument(ac)

	var spans []rawSemSpan

	// 1. Semantic references discovered by scanBladeDocument (directives, routes, components, actions, views, i18n).
	for _, ref := range scan.refs {
		switch ref.kind {
		case refDirective:
			var mod uint32
			if _, ok := knownBladeDirectives[ref.value]; ok {
				mod = SemModDefaultLibrary
			}
			addByteSpanTokens(&spans, text, rope, ref.tokenStart, ref.tokenEnd, SemTokenKeyword, mod, 30)

		case refRoute, refURL:
			var mod uint32
			if idx != nil {
				if _, ok := idx.LookupRoute(ref.value); ok {
					mod = SemModDefaultLibrary
				} else if strings.HasPrefix(ref.value, "/") {
					if _, ok := idx.MatchRoutePath(ref.value); ok {
						mod = SemModDefaultLibrary
					}
				}
			}
			addByteSpanTokens(&spans, text, rope, ref.valueStart, ref.valueEnd, SemTokenString, mod, 40)

		case refLiveComponent:
			var mod uint32
			if idx != nil {
				if _, ok := idx.LookupLiveComponent(ref.value); ok {
					mod = SemModDefaultLibrary
				}
			}
			addByteSpanTokens(&spans, text, rope, ref.valueStart, ref.valueEnd, SemTokenClass, mod, 40)

		case refLiveAction:
			mod := SemModModification
			if idx != nil {
				if _, ok := idx.LookupLiveAction(ref.enclosingComp, ref.value); ok {
					mod |= SemModDefaultLibrary
				}
			}
			addByteSpanTokens(&spans, text, rope, ref.valueStart, ref.valueEnd, SemTokenMethod, mod, 40)

		case refViewInclude, refViewIncludeOptional, refViewExtends, refI18nKey:
			addByteSpanTokens(&spans, text, rope, ref.valueStart, ref.valueEnd, SemTokenString, 0, 35)
		}
	}

	// 2. Scan Blade comments, delimiters (`{{`, `}}`, `{!!`, `!!}`), helper calls (`route`, `t`),
	// template variables (`$var`, `.Field`), and HTML `rawgo:*` / `data-live-*` attribute names.
	i := 0
	for i < len(text) {
		if strings.HasPrefix(text[i:], "{{--") {
			closeRel := strings.Index(text[i+4:], "--}}")
			endOff := len(text)
			if closeRel >= 0 {
				endOff = i + 4 + closeRel + 4
			}
			addByteSpanTokens(&spans, text, rope, i, endOff, SemTokenComment, 0, 50)
			i = endOff
			continue
		}
		if strings.HasPrefix(text[i:], "{!!") {
			addByteSpanTokens(&spans, text, rope, i, i+3, SemTokenMacro, 0, 20)
			if closeRel := findClosingDelimiterOutsideQuotes(text[i+3:], "!!}"); closeRel >= 0 {
				exprStart := i + 3
				exprEnd := exprStart + closeRel
				scanTemplateExprSemanticSpans(&spans, text, rope, exprStart, exprEnd)
				addByteSpanTokens(&spans, text, rope, exprEnd, exprEnd+3, SemTokenMacro, 0, 20)
				i = exprEnd + 3
				continue
			}
			i += 3
			continue
		}
		if strings.HasPrefix(text[i:], "{{") {
			addByteSpanTokens(&spans, text, rope, i, i+2, SemTokenMacro, 0, 20)
			if closeRel := findClosingDelimiterOutsideQuotes(text[i+2:], "}}"); closeRel >= 0 {
				exprStart := i + 2
				exprEnd := exprStart + closeRel
				scanTemplateExprSemanticSpans(&spans, text, rope, exprStart, exprEnd)
				addByteSpanTokens(&spans, text, rope, exprEnd, exprEnd+2, SemTokenMacro, 0, 20)
				i = exprEnd + 2
				continue
			}
			i += 2
			continue
		}
		if text[i] == '<' && i+1 < len(text) && unicode.IsLetter(rune(text[i+1])) {
			nameEnd := i + 1
			for nameEnd < len(text) && (unicode.IsLetter(rune(text[nameEnd])) || unicode.IsDigit(rune(text[nameEnd])) || text[nameEnd] == '-' || text[nameEnd] == ':') {
				nameEnd++
			}
			if tagEnd, _ := findHTMLTagEnd(text, nameEnd); tagEnd > nameEnd {
				scanHTMLReactiveAttrNameSpans(&spans, text, rope, nameEnd, tagEnd-1)
			}
		}
		i++
	}

	return spans
}

func scanTemplateExprSemanticSpans(spans *[]rawSemSpan, text string, rope *TextRope, start, end int) {
	i := start
	for i < end {
		c := text[i]
		if c == '"' || c == '\'' {
			q := c
			i++
			for i < end && text[i] != q {
				if text[i] == '\\' && i+1 < end {
					i += 2
					continue
				}
				i++
			}
			if i < end {
				i++
			}
			continue
		}
		if c == '$' && i+1 < end && isIdentChar(text[i+1], true) {
			idEnd := i + 2
			for idEnd < end && isIdentChar(text[idEnd], false) {
				idEnd++
			}
			addByteSpanTokens(spans, text, rope, i, idEnd, SemTokenVariable, 0, 15)
			i = idEnd
			continue
		}
		if c == '.' && i+1 < end && isIdentChar(text[i+1], true) && (i == start || !isIdentChar(text[i-1], false)) {
			idEnd := i + 2
			for idEnd < end && isIdentChar(text[idEnd], false) {
				idEnd++
			}
			addByteSpanTokens(spans, text, rope, i, idEnd, SemTokenVariable, 0, 15)
			i = idEnd
			continue
		}
		if isIdentChar(c, true) && (i == start || (!isIdentChar(text[i-1], false) && text[i-1] != '.' && text[i-1] != '$')) {
			idEnd := i + 1
			for idEnd < end && isIdentChar(text[idEnd], false) {
				idEnd++
			}
			fn := text[i:idEnd]
			switch fn {
			case "route", "url", "t", "trans", "__":
				addByteSpanTokens(spans, text, rope, i, idEnd, SemTokenFunction, SemModDefaultLibrary, 25)
			}
			i = idEnd
			continue
		}
		i++
	}
}

func scanHTMLReactiveAttrNameSpans(spans *[]rawSemSpan, text string, rope *TextRope, from, limit int) {
	i := from
	for i < limit {
		for i < limit && (unicode.IsSpace(rune(text[i])) || text[i] == '/') {
			i++
		}
		if i >= limit {
			break
		}
		if strings.HasPrefix(text[i:], "{{") {
			if rel := findClosingDelimiterOutsideQuotes(text[i+2:], "}}"); rel >= 0 {
				i += 2 + rel + 2
				continue
			}
			break
		}
		nameStart := i
		for i < limit && !unicode.IsSpace(rune(text[i])) && text[i] != '=' && text[i] != '>' && text[i] != '/' {
			i++
		}
		if i == nameStart {
			i++
			continue
		}
		attrName := strings.ToLower(text[nameStart:i])
		if strings.HasPrefix(attrName, "rawgo:") || strings.HasPrefix(attrName, "data-live-") {
			addByteSpanTokens(spans, text, rope, nameStart, i, SemTokenProperty, 0, 25)
		}
		for i < limit && unicode.IsSpace(rune(text[i])) {
			i++
		}
		if i < limit && text[i] == '=' {
			i++
			for i < limit && unicode.IsSpace(rune(text[i])) {
				i++
			}
			if i < limit && (text[i] == '"' || text[i] == '\'') {
				q := text[i]
				i++
				for i < limit && text[i] != q {
					i++
				}
				if i < limit {
					i++
				}
			} else {
				for i < limit && !unicode.IsSpace(rune(text[i])) && text[i] != '>' {
					i++
				}
			}
		}
	}
}

func collectEnvSemanticSpans(doc Document, rope *TextRope, idx *WorkspaceIndex) []rawSemSpan {
	text := doc.Text
	isExample := isEnvExampleURI(doc.URI)
	var spans []rawSemSpan

	offset := 0
	for offset <= len(text) {
		lineEnd := offset
		for lineEnd < len(text) && text[lineEnd] != '\n' && text[lineEnd] != '\r' {
			lineEnd++
		}
		rawLine := text[offset:lineEnd]
		trimmed := strings.TrimSpace(rawLine)

		if strings.HasPrefix(trimmed, "#") {
			hashIdx := strings.IndexByte(rawLine, '#')
			addByteSpanTokens(&spans, text, rope, offset+hashIdx, lineEnd, SemTokenComment, 0, 50)
		} else if trimmed != "" {
			cur := 0
			for cur < len(rawLine) && (rawLine[cur] == ' ' || rawLine[cur] == '\t') {
				cur++
			}
			if strings.HasPrefix(rawLine[cur:], "export") && cur+6 < len(rawLine) && (rawLine[cur+6] == ' ' || rawLine[cur+6] == '\t') {
				addByteSpanTokens(&spans, text, rope, offset+cur, offset+cur+6, SemTokenKeyword, 0, 30)
				cur += 6
				for cur < len(rawLine) && (rawLine[cur] == ' ' || rawLine[cur] == '\t') {
					cur++
				}
			}
			if eqRel := strings.IndexByte(rawLine[cur:], '='); eqRel >= 0 {
				kStart := cur
				for kStart < cur+eqRel && (rawLine[kStart] == ' ' || rawLine[kStart] == '\t') {
					kStart++
				}
				kEnd := cur + eqRel
				for kEnd > kStart && (rawLine[kEnd-1] == ' ' || rawLine[kEnd-1] == '\t') {
					kEnd--
				}
				key := rawLine[kStart:kEnd]
				if isValidEnvKey(key) {
					keyMod := SemModDeclaration
					if isExample {
						keyMod |= SemModReadonly
					} else if idx != nil {
						if _, ok := idx.LookupEnvExampleKey(key); ok {
							keyMod |= SemModDefaultLibrary
						}
					}
					addByteSpanTokens(&spans, text, rope, offset+kStart, offset+kEnd, SemTokenProperty, keyMod, 40)
				}

				vStart := cur + eqRel + 1
				for vStart < len(rawLine) && (rawLine[vStart] == ' ' || rawLine[vStart] == '\t') {
					vStart++
				}
				if vStart < len(rawLine) {
					scanEnvValueAndCommentSpans(&spans, text, rope, offset, rawLine, vStart)
				}
			}
		}

		if lineEnd >= len(text) {
			break
		}
		if text[lineEnd] == '\r' && lineEnd+1 < len(text) && text[lineEnd+1] == '\n' {
			offset = lineEnd + 2
		} else {
			offset = lineEnd + 1
		}
	}

	return spans
}

func scanEnvValueAndCommentSpans(spans *[]rawSemSpan, fullText string, rope *TextRope, lineStart int, rawLine string, vStart int) {
	if rawLine[vStart] == '\'' {
		p := vStart + 1
		for p < len(rawLine) && rawLine[p] != '\'' {
			p++
		}
		vEnd := p
		if p < len(rawLine) && rawLine[p] == '\'' {
			vEnd = p + 1
		}
		addByteSpanTokens(spans, fullText, rope, lineStart+vStart, lineStart+vEnd, SemTokenString, 0, 20)
		if hashRel := strings.IndexByte(rawLine[vEnd:], '#'); hashRel >= 0 {
			addByteSpanTokens(spans, fullText, rope, lineStart+vEnd+hashRel, lineStart+len(rawLine), SemTokenComment, 0, 50)
		}
		return
	}

	vEnd := len(rawLine)
	commentStart := -1
	if rawLine[vStart] == '"' {
		p := vStart + 1
		for p < len(rawLine) {
			if rawLine[p] == '\\' && p+1 < len(rawLine) {
				p += 2
				continue
			}
			if rawLine[p] == '"' {
				vEnd = p + 1
				break
			}
			p++
		}
		if hashRel := strings.IndexByte(rawLine[vEnd:], '#'); hashRel >= 0 {
			commentStart = vEnd + hashRel
		}
	} else {
		for p := vStart; p < len(rawLine); p++ {
			if rawLine[p] == '#' && (p == vStart || rawLine[p-1] == ' ' || rawLine[p-1] == '\t') {
				commentStart = p
				vEnd = p
				break
			}
		}
		for vEnd > vStart && (rawLine[vEnd-1] == ' ' || rawLine[vEnd-1] == '\t') {
			vEnd--
		}
	}

	// Emit non-overlapping value string segments and `${VAR}` variable spans.
	segStart := vStart
	p := vStart
	for p < vEnd {
		if rawLine[p] == '\\' && p+1 < vEnd {
			p += 2
			continue
		}
		if p+1 < vEnd && rawLine[p] == '$' && rawLine[p+1] == '{' {
			if closeRel := strings.IndexByte(rawLine[p+2:vEnd], '}'); closeRel >= 0 {
				if p > segStart {
					addByteSpanTokens(spans, fullText, rope, lineStart+segStart, lineStart+p, SemTokenString, 0, 20)
				}
				exprStart := p + 2
				exprEnd := exprStart + closeRel
				inner := rawLine[exprStart:exprEnd]
				varName := inner
				if sep := strings.Index(inner, ":-"); sep >= 0 {
					varName = inner[:sep]
				} else if sep := strings.IndexByte(inner, '-'); sep > 0 {
					varName = inner[:sep]
				}
				if isValidEnvKey(varName) {
					addByteSpanTokens(spans, fullText, rope, lineStart+exprStart, lineStart+exprStart+len(varName), SemTokenVariable, 0, 35)
				}
				p = exprEnd + 1
				segStart = p
				continue
			}
		}
		p++
	}
	if vEnd > segStart {
		addByteSpanTokens(spans, fullText, rope, lineStart+segStart, lineStart+vEnd, SemTokenString, 0, 20)
	}
	if commentStart >= 0 {
		addByteSpanTokens(spans, fullText, rope, lineStart+commentStart, lineStart+len(rawLine), SemTokenComment, 0, 50)
	}
}

// ============================================================================
// 3. Cross-Layer Rename Refactoring (Go Routes / Live Actions <-> Templates)
// ============================================================================

// PrepareRenameParams is sent with "textDocument/prepareRename".
type PrepareRenameParams struct {
	TextDocumentPositionParams
}

// PrepareRenameResult reports the valid rename range and current symbol placeholder.
type PrepareRenameResult struct {
	Range       Range  `json:"range"`
	Placeholder string `json:"placeholder"`
}

// RenameParams is sent with "textDocument/rename".
type RenameParams struct {
	TextDocumentPositionParams
	NewName string `json:"newName"`
}

// RenameOptions advertises prepareRename + rename support in ServerCapabilities.
type RenameOptions struct {
	PrepareProvider bool `json:"prepareProvider,omitempty"`
}

// WorkspaceEdit represents coordinated atomic text edits across multiple workspace URIs.
type WorkspaceEdit struct {
	Changes map[DocumentURI][]TextEdit `json:"changes,omitempty"`
}

type renameTargetKind int

const (
	renameKindRoute renameTargetKind = iota + 1
	renameKindLiveAction
)

type resolvedRenameTarget struct {
	kind          renameTargetKind
	oldName       string
	componentName string
	symbolRange   Range
}

// PrepareRenameSymbol inspects doc at UTF-16 cursor pos and resolves whether it points
// at a renameable Go/Template route name or Live component action, returning the exact
// unquoted identifier range and current symbol name.
func PrepareRenameSymbol(doc Document, pos Position, idx *WorkspaceIndex) (*PrepareRenameResult, error) {
	target, err := resolveRenameTargetAtPosition(doc, pos, idx)
	if err != nil {
		return nil, err
	}
	return &PrepareRenameResult{
		Range:       target.symbolRange,
		Placeholder: target.oldName,
	}, nil
}

// ComputeCrossLayerRename computes a coordinated multi-file WorkspaceEdit that renames
// a route name or Live component action simultaneously across Go source declarations
// (`.Named("...")`, `RegisterRoute(...)`, `case "action":`) and all `.rawgo.html` /
// `.blade.html` template call sites (`{{ route "..." }}`, `{{ route('...') }}`,
// `rawgo:click="..."`, `data-live-action="..."`).
func ComputeCrossLayerRename(
	doc Document,
	pos Position,
	newName string,
	idx *WorkspaceIndex,
	store *DocumentStore,
) (*WorkspaceEdit, error) {
	cleanNew := strings.TrimSpace(newName)
	if cleanNew == "" || strings.ContainsAny(cleanNew, "\"'`\r\n\t") {
		return nil, fmt.Errorf("%w: %q", ErrInvalidRenameIdentifier, newName)
	}

	target, err := resolveRenameTargetAtPosition(doc, pos, idx)
	if err != nil {
		return nil, err
	}

	editsByURI := make(map[DocumentURI][]TextEdit)
	addEdit := func(uri DocumentURI, edit TextEdit) {
		for _, existing := range editsByURI[uri] {
			if existing.Range == edit.Range {
				return
			}
		}
		editsByURI[uri] = append(editsByURI[uri], edit)
	}

	goTextLookup := func(uri DocumentURI) (string, bool) {
		if doc.URI == uri {
			return doc.Text, true
		}
		if store != nil {
			if openDoc, ok := store.Get(uri); ok {
				return openDoc.Text, true
			}
		}
		if fsPath, pErr := URIToPath(uri); pErr == nil {
			if data, rErr := os.ReadFile(fsPath); rErr == nil {
				return string(data), true
			}
		}
		return "", false
	}

	switch target.kind {
	case renameKindRoute:
		// 1. Go route declarations from WorkspaceIndex (plus live doc if unindexed Go file).
		if idx != nil {
			for _, rt := range idx.Routes() {
				if rt.Name == target.oldName && rt.URI != "" {
					src, _ := goTextLookup(rt.URI)
					addEdit(rt.URI, TextEdit{
						Range:   unquoteGoSelectionRange(src, rt.SelectionRange),
						NewText: cleanNew,
					})
				}
			}
		}
		if InferLanguageID(doc.URI) == "go" {
			fsPath, pErr := URIToPath(doc.URI)
			if pErr != nil {
				fsPath = doc.URI
			}
			if ext := parseGoFileSymbols(doc.URI, fsPath, doc.Text); ext != nil {
				for _, rt := range ext.routes {
					if rt.Name == target.oldName {
						addEdit(doc.URI, TextEdit{
							Range:   unquoteGoSelectionRange(doc.Text, rt.SelectionRange),
							NewText: cleanNew,
						})
					}
				}
			}
		}

		// 2. Template call sites (`{{ route "..." }}`, `{{ route('...') }}`, `url('...')`) across open and indexed views.
		for _, tmplDoc := range collectWorkspaceTemplateDocs(doc, idx, store) {
			scan := scanBladeDocument(AnalysisContext{Document: tmplDoc, Index: idx, Store: store})
			for _, ref := range scan.refs {
				if ref.value != target.oldName {
					continue
				}
				if ref.kind == refRoute || (ref.kind == refURL && !strings.HasPrefix(ref.value, "/")) {
					addEdit(tmplDoc.URI, TextEdit{
						Range:   ByteOffsetsToRange(tmplDoc.Text, ref.valueStart, ref.valueEnd),
						NewText: cleanNew,
					})
				}
			}
		}

	case renameKindLiveAction:
		// 1. Go Live component `case "action":` switch branches.
		if idx != nil {
			for _, comp := range idx.LiveComponents() {
				if target.componentName != "" && !liveComponentMatchesScope(comp, target.componentName) {
					continue
				}
				for _, act := range comp.Actions {
					if act.Name == target.oldName && act.URI != "" {
						src, _ := goTextLookup(act.URI)
						addEdit(act.URI, TextEdit{
							Range:   unquoteGoSelectionRange(src, act.SelectionRange),
							NewText: cleanNew,
						})
					}
				}
			}
		}
		if InferLanguageID(doc.URI) == "go" {
			fsPath, pErr := URIToPath(doc.URI)
			if pErr != nil {
				fsPath = doc.URI
			}
			if ext := parseGoFileSymbols(doc.URI, fsPath, doc.Text); ext != nil {
				for _, comp := range resolvePackageLiveComponents([]*goFileExtract{ext}) {
					if target.componentName != "" && !liveComponentMatchesScope(comp, target.componentName) {
						continue
					}
					for _, act := range comp.Actions {
						if act.Name == target.oldName {
							addEdit(doc.URI, TextEdit{
								Range:   unquoteGoSelectionRange(doc.Text, act.SelectionRange),
								NewText: cleanNew,
							})
						}
					}
				}
			}
		}

		// 2. Template call sites (`rawgo:click="action"`, `rawgo:click="action(1)"`, `data-live-action="action"`).
		for _, tmplDoc := range collectWorkspaceTemplateDocs(doc, idx, store) {
			scan := scanBladeDocument(AnalysisContext{Document: tmplDoc, Index: idx, Store: store})
			for _, ref := range scan.refs {
				if ref.kind != refLiveAction || ref.value != target.oldName {
					continue
				}
				if target.componentName != "" && ref.enclosingComp != "" &&
					!sameLiveComponentScope(idx, ref.enclosingComp, target.componentName) {
					continue
				}
				addEdit(tmplDoc.URI, TextEdit{
					Range:   ByteOffsetsToRange(tmplDoc.Text, ref.valueStart, ref.valueEnd),
					NewText: cleanNew,
				})
			}
		}
	}

	// Ensure edits within each file are sorted deterministically in document order.
	for uri := range editsByURI {
		edits := editsByURI[uri]
		sort.Slice(edits, func(i, j int) bool {
			return comparePos(edits[i].Range.Start, edits[j].Range.Start) < 0
		})
		editsByURI[uri] = edits
	}

	return &WorkspaceEdit{Changes: editsByURI}, nil
}

// ApplyWorkspaceEdit applies a multi-file WorkspaceEdit to a map of URI -> file text,
// returning the updated URI -> text map without mutating the caller's map.
func ApplyWorkspaceEdit(files map[DocumentURI]string, edit *WorkspaceEdit) (map[DocumentURI]string, error) {
	out := make(map[DocumentURI]string, len(files))
	for k, v := range files {
		out[k] = v
	}
	if edit == nil {
		return out, nil
	}
	for uri, edits := range edit.Changes {
		cur, ok := out[uri]
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrDocumentNotOpen, uri)
		}
		// Apply non-overlapping edits from bottom-to-top so earlier byte offsets remain valid.
		ordered := append([]TextEdit(nil), edits...)
		sort.Slice(ordered, func(i, j int) bool {
			return comparePos(ordered[i].Range.Start, ordered[j].Range.Start) > 0
		})
		rope := NewTextRope(cur)
		for _, te := range ordered {
			r := te.Range
			if err := rope.ApplyIncrementalChange(TextDocumentContentChangeEvent{
				Range: &r,
				Text:  te.NewText,
			}); err != nil {
				return nil, fmt.Errorf("apply edit on %s: %w", uri, err)
			}
		}
		out[uri] = rope.String()
	}
	return out, nil
}

func resolveRenameTargetAtPosition(doc Document, pos Position, idx *WorkspaceIndex) (resolvedRenameTarget, error) {
	if _, err := PositionToByteOffset(doc.Text, pos); err != nil {
		return resolvedRenameTarget{}, err
	}

	if isBladeOrHTMLDocument(doc) {
		scan := scanBladeDocument(AnalysisContext{Document: doc, Index: idx})
		for _, ref := range scan.refs {
			tokRng := ByteOffsetsToRange(doc.Text, ref.tokenStart, ref.tokenEnd)
			if !tokRng.Contains(pos) {
				continue
			}
			valRng := ByteOffsetsToRange(doc.Text, ref.valueStart, ref.valueEnd)
			switch ref.kind {
			case refRoute:
				if strings.TrimSpace(ref.value) != "" {
					return resolvedRenameTarget{
						kind:        renameKindRoute,
						oldName:     ref.value,
						symbolRange: valRng,
					}, nil
				}
			case refURL:
				if strings.TrimSpace(ref.value) != "" && !strings.HasPrefix(ref.value, "/") {
					return resolvedRenameTarget{
						kind:        renameKindRoute,
						oldName:     ref.value,
						symbolRange: valRng,
					}, nil
				}
			case refLiveAction:
				if strings.TrimSpace(ref.value) != "" {
					return resolvedRenameTarget{
						kind:          renameKindLiveAction,
						oldName:       ref.value,
						componentName: ref.enclosingComp,
						symbolRange:   valRng,
					}, nil
				}
			}
		}
		return resolvedRenameTarget{}, ErrSymbolNotRenameable
	}

	if doc.LanguageID == "go" || InferLanguageID(doc.URI) == "go" {
		fsPath, err := URIToPath(doc.URI)
		if err != nil {
			fsPath = doc.URI
		}
		if ext := parseGoFileSymbols(doc.URI, fsPath, doc.Text); ext != nil {
			for _, rt := range ext.routes {
				if rt.Name != "" && rt.SelectionRange.Contains(pos) {
					return resolvedRenameTarget{
						kind:        renameKindRoute,
						oldName:     rt.Name,
						symbolRange: unquoteGoSelectionRange(doc.Text, rt.SelectionRange),
					}, nil
				}
			}
			// Check Live component actions from WorkspaceIndex first (handles multi-file Go packages),
			// then fall back to single-file extraction.
			if idx != nil {
				for _, comp := range idx.LiveComponents() {
					for _, act := range comp.Actions {
						if act.URI == doc.URI && act.SelectionRange.Contains(pos) {
							return resolvedRenameTarget{
								kind:          renameKindLiveAction,
								oldName:       act.Name,
								componentName: comp.Name,
								symbolRange:   unquoteGoSelectionRange(doc.Text, act.SelectionRange),
							}, nil
						}
					}
				}
			}
			for _, comp := range resolvePackageLiveComponents([]*goFileExtract{ext}) {
				for _, act := range comp.Actions {
					if act.SelectionRange.Contains(pos) {
						return resolvedRenameTarget{
							kind:          renameKindLiveAction,
							oldName:       act.Name,
							componentName: comp.Name,
							symbolRange:   unquoteGoSelectionRange(doc.Text, act.SelectionRange),
						}, nil
					}
				}
			}
		}
	}

	return resolvedRenameTarget{}, ErrSymbolNotRenameable
}

func unquoteGoSelectionRange(goText string, sel Range) Range {
	if goText != "" {
		if sOff, eOff, err := RangeToByteOffsets(goText, sel); err == nil && eOff-sOff >= 2 {
			first := goText[sOff]
			last := goText[eOff-1]
			if (first == '"' && last == '"') || (first == '`' && last == '`') {
				return ByteOffsetsToRange(goText, sOff+1, eOff-1)
			}
		}
	}
	if sel.Start.Line == sel.End.Line && sel.End.Character-sel.Start.Character >= 2 {
		return Range{
			Start: Position{Line: sel.Start.Line, Character: sel.Start.Character + 1},
			End:   Position{Line: sel.End.Line, Character: sel.End.Character - 1},
		}
	}
	return sel
}

func collectWorkspaceTemplateDocs(activeDoc Document, idx *WorkspaceIndex, store *DocumentStore) []Document {
	byURI := make(map[DocumentURI]Document)

	if idx != nil {
		idx.mu.RLock()
		for uri, txt := range idx.viewTexts {
			byURI[uri] = Document{
				URI:        uri,
				LanguageID: InferLanguageID(uri),
				Text:       txt,
			}
		}
		views := make([]ViewSymbol, 0, len(idx.viewFiles))
		for _, v := range idx.viewFiles {
			views = append(views, v)
		}
		idx.mu.RUnlock()

		for _, v := range views {
			if _, ok := byURI[v.URI]; ok {
				continue
			}
			if fsPath, err := URIToPath(v.URI); err == nil {
				if data, rErr := os.ReadFile(fsPath); rErr == nil {
					byURI[v.URI] = Document{
						URI:        v.URI,
						LanguageID: InferLanguageID(v.URI),
						Text:       string(data),
					}
				}
			}
		}
	}

	// Open DocumentStore buffers override on-disk snapshots.
	if store != nil {
		for _, openDoc := range store.All() {
			if isBladeOrHTMLDocument(openDoc) {
				byURI[openDoc.URI] = openDoc
			}
		}
	}
	if isBladeOrHTMLDocument(activeDoc) && activeDoc.URI != "" {
		byURI[activeDoc.URI] = activeDoc
	}

	uris := make([]string, 0, len(byURI))
	for u := range byURI {
		uris = append(uris, u)
	}
	sort.Strings(uris)

	out := make([]Document, 0, len(uris))
	for _, u := range uris {
		out = append(out, byURI[u])
	}
	return out
}

func liveComponentMatchesScope(comp LiveComponentSymbol, scope string) bool {
	s := strings.ToLower(strings.TrimSpace(scope))
	if s == "" {
		return true
	}
	if strings.ToLower(comp.Name) == s || strings.ToLower(comp.StructName) == s {
		return true
	}
	for _, alias := range comp.Aliases {
		if strings.ToLower(alias) == s {
			return true
		}
	}
	return false
}

func sameLiveComponentScope(idx *WorkspaceIndex, scopeA, scopeB string) bool {
	if strings.EqualFold(strings.TrimSpace(scopeA), strings.TrimSpace(scopeB)) {
		return true
	}
	if idx == nil {
		return false
	}
	compA, okA := idx.LookupLiveComponent(scopeA)
	compB, okB := idx.LookupLiveComponent(scopeB)
	return okA && okB && compA.Name == compB.Name && compA.StructName == compB.StructName
}

// ============================================================================
// 4. Quick-Fix Code Actions (Levenshtein Route Fix & .env.example Insertion)
// ============================================================================

// CodeActionKind classifies LSP 3.17 code actions.
type CodeActionKind string

const (
	CodeActionKindQuickFix        CodeActionKind = "quickfix"
	CodeActionKindRefactor        CodeActionKind = "refactor"
	CodeActionKindRefactorRewrite CodeActionKind = "refactor.rewrite"
	CodeActionKindSource          CodeActionKind = "source"
)

// CodeActionContext carries diagnostics for "textDocument/codeAction".
type CodeActionContext struct {
	Diagnostics []Diagnostic     `json:"diagnostics"`
	Only        []CodeActionKind `json:"only,omitempty"`
}

// CodeActionParams is sent with "textDocument/codeAction".
type CodeActionParams struct {
	TextDocument TextDocumentIdentifier `json:"textDocument"`
	Range        Range                  `json:"range"`
	Context      CodeActionContext      `json:"context"`
}

// CodeAction represents a diagnostic quick-fix or refactoring action returned by the server.
type CodeAction struct {
	Title       string         `json:"title"`
	Kind        CodeActionKind `json:"kind,omitempty"`
	Diagnostics []Diagnostic   `json:"diagnostics,omitempty"`
	IsPreferred bool           `json:"isPreferred,omitempty"`
	Edit        *WorkspaceEdit `json:"edit,omitempty"`
}

// ComputeDiagnosticCodeActions generates LSP 3.17 quick-fix CodeActions for diagnostics
// on doc, including nearest Levenshtein route/action/directive replacements and
// `.env.example` missing required key insertions.
func ComputeDiagnosticCodeActions(doc Document, diagnostics []Diagnostic, idx *WorkspaceIndex) []CodeAction {
	return ComputeDiagnosticCodeActionsWithStore(doc, diagnostics, idx, nil)
}

// ComputeDiagnosticCodeActionsWithStore generates quick-fix CodeActions using both idx
// and any unsaved `.env.example` buffer open in store.
func ComputeDiagnosticCodeActionsWithStore(
	doc Document,
	diagnostics []Diagnostic,
	idx *WorkspaceIndex,
	store *DocumentStore,
) []CodeAction {
	if len(diagnostics) == 0 {
		return nil
	}
	var actions []CodeAction

	for _, diag := range diagnostics {
		switch diag.Code {
		case "RAWGO_UNKNOWN_ROUTE":
			if idx == nil {
				continue
			}
			typo := sliceDiagnosticTextOrQuoted(doc.Text, diag)
			if typo == "" {
				continue
			}
			routeNames := make([]string, 0)
			seen := make(map[string]bool)
			for _, rt := range idx.Routes() {
				if rt.Name != "" && !seen[rt.Name] {
					seen[rt.Name] = true
					routeNames = append(routeNames, rt.Name)
				}
			}
			candidates := nearestLevenshteinMatches(typo, routeNames, 3)
			for rank, best := range candidates {
				actions = append(actions, CodeAction{
					Title:       fmt.Sprintf("Replace unknown route %q with %q", typo, best),
					Kind:        CodeActionKindQuickFix,
					Diagnostics: []Diagnostic{diag},
					IsPreferred: rank == 0,
					Edit: &WorkspaceEdit{
						Changes: map[DocumentURI][]TextEdit{
							doc.URI: {
								{
									Range:   diag.Range,
									NewText: best,
								},
							},
						},
					},
				})
			}

		case "RAWGO_ENV_MISSING_REQUIRED":
			missingKey := extractFirstQuotedToken(diag.Message)
			if missingKey == "" {
				continue
			}
			defaultVal := lookupEnvDefaultValue(missingKey, doc, idx, store)
			insEdit := buildEnvAppendTextEdit(doc.Text, missingKey, defaultVal)
			actions = append(actions, CodeAction{
				Title:       fmt.Sprintf("Insert missing required key %q from .env.example", missingKey),
				Kind:        CodeActionKindQuickFix,
				Diagnostics: []Diagnostic{diag},
				IsPreferred: true,
				Edit: &WorkspaceEdit{
					Changes: map[DocumentURI][]TextEdit{
						doc.URI: {insEdit},
					},
				},
			})

		case "RAWGO_ENV_UNRESOLVED_REF":
			varName := extractEnvVarFromMessage(diag.Message)
			if varName == "" {
				continue
			}
			defaultVal := lookupEnvDefaultValue(varName, doc, idx, store)
			insEdit := buildEnvAppendTextEdit(doc.Text, varName, defaultVal)
			actions = append(actions, CodeAction{
				Title:       fmt.Sprintf("Define missing environment key %q", varName),
				Kind:        CodeActionKindQuickFix,
				Diagnostics: []Diagnostic{diag},
				IsPreferred: true,
				Edit: &WorkspaceEdit{
					Changes: map[DocumentURI][]TextEdit{
						doc.URI: {insEdit},
					},
				},
			})

		case "RAWGO_UNKNOWN_LIVE_ACTION":
			if idx == nil {
				continue
			}
			typo := sliceDiagnosticTextOrQuoted(doc.Text, diag)
			if typo == "" {
				continue
			}
			var actionNames []string
			seen := make(map[string]bool)
			for _, comp := range idx.LiveComponents() {
				for _, act := range comp.Actions {
					if act.Name != "" && !seen[act.Name] {
						seen[act.Name] = true
						actionNames = append(actionNames, act.Name)
					}
				}
			}
			for rank, best := range nearestLevenshteinMatches(typo, actionNames, 2) {
				actions = append(actions, CodeAction{
					Title:       fmt.Sprintf("Replace unknown Live action %q with %q", typo, best),
					Kind:        CodeActionKindQuickFix,
					Diagnostics: []Diagnostic{diag},
					IsPreferred: rank == 0,
					Edit: &WorkspaceEdit{
						Changes: map[DocumentURI][]TextEdit{
							doc.URI: {{Range: diag.Range, NewText: best}},
						},
					},
				})
			}

		case "RAWGO_UNKNOWN_LIVE_COMPONENT":
			if idx == nil {
				continue
			}
			typo := sliceDiagnosticTextOrQuoted(doc.Text, diag)
			if typo == "" {
				continue
			}
			var compNames []string
			seen := make(map[string]bool)
			for _, comp := range idx.LiveComponents() {
				if comp.Name != "" && !seen[comp.Name] {
					seen[comp.Name] = true
					compNames = append(compNames, comp.Name)
				}
			}
			for rank, best := range nearestLevenshteinMatches(typo, compNames, 2) {
				actions = append(actions, CodeAction{
					Title:       fmt.Sprintf("Replace unknown Live component %q with %q", typo, best),
					Kind:        CodeActionKindQuickFix,
					Diagnostics: []Diagnostic{diag},
					IsPreferred: rank == 0,
					Edit: &WorkspaceEdit{
						Changes: map[DocumentURI][]TextEdit{
							doc.URI: {{Range: diag.Range, NewText: best}},
						},
					},
				})
			}

		case "RAWGO_UNKNOWN_DIRECTIVE":
			rawTok := sliceDiagnosticTextOrQuoted(doc.Text, diag)
			typo := strings.TrimPrefix(rawTok, "@")
			if typo == "" {
				continue
			}
			dirNames := make([]string, 0, len(knownBladeDirectives))
			for k := range knownBladeDirectives {
				dirNames = append(dirNames, k)
			}
			for rank, best := range nearestLevenshteinMatches(typo, dirNames, 2) {
				rep := best
				if strings.HasPrefix(rawTok, "@") {
					rep = "@" + best
				}
				actions = append(actions, CodeAction{
					Title:       fmt.Sprintf("Replace unknown directive %q with %q", "@"+typo, "@"+best),
					Kind:        CodeActionKindQuickFix,
					Diagnostics: []Diagnostic{diag},
					IsPreferred: rank == 0,
					Edit: &WorkspaceEdit{
						Changes: map[DocumentURI][]TextEdit{
							doc.URI: {{Range: diag.Range, NewText: rep}},
						},
					},
				})
			}
		}
	}

	return actions
}

// LevenshteinDistance computes the classic Wagner-Fischer rune edit distance
// (insertions, deletions, substitutions, plus adjacent transposition bonus via
// optimal string alignment) between a and b in O(|a| * |b|) time and O(min(|a|,|b|)) space.
func LevenshteinDistance(a, b string) int {
	ra := []rune(a)
	rb := []rune(b)
	n := len(ra)
	m := len(rb)
	if n == 0 {
		return m
	}
	if m == 0 {
		return n
	}

	prevPrev := make([]int, m+1)
	prev := make([]int, m+1)
	cur := make([]int, m+1)
	for j := 0; j <= m; j++ {
		prev[j] = j
	}

	for i := 1; i <= n; i++ {
		cur[0] = i
		for j := 1; j <= m; j++ {
			cost := 0
			if ra[i-1] != rb[j-1] {
				cost = 1
			}
			del := prev[j] + 1
			ins := cur[j-1] + 1
			sub := prev[j-1] + cost
			best := del
			if ins < best {
				best = ins
			}
			if sub < best {
				best = sub
			}
			// Optimal String Alignment (Damerau-Levenshtein adjacent transposition, e.g. "shwo" -> "show" = 1)
			if i > 1 && j > 1 && ra[i-1] == rb[j-2] && ra[i-2] == rb[j-1] {
				trans := prevPrev[j-2] + 1
				if trans < best {
					best = trans
				}
			}
			cur[j] = best
		}
		copy(prevPrev, prev)
		copy(prev, cur)
	}
	return prev[m]
}

func nearestLevenshteinMatches(typo string, candidates []string, maxResults int) []string {
	if len(candidates) == 0 || maxResults <= 0 {
		return nil
	}
	type scored struct {
		name string
		dist int
	}
	lowerTypo := strings.ToLower(typo)
	maxDist := len(typo)/2 + 2
	if maxDist < 3 {
		maxDist = 3
	}

	var list []scored
	for _, cand := range candidates {
		if cand == "" || cand == typo {
			continue
		}
		d := LevenshteinDistance(lowerTypo, strings.ToLower(cand))
		limit := maxDist
		if candMax := len(cand)/2 + 2; candMax > limit {
			limit = candMax
		}
		if d <= limit {
			list = append(list, scored{name: cand, dist: d})
		}
	}
	if len(list) == 0 {
		return nil
	}

	sort.Slice(list, func(i, j int) bool {
		if list[i].dist != list[j].dist {
			return list[i].dist < list[j].dist
		}
		diffI := len(list[i].name) - len(typo)
		if diffI < 0 {
			diffI = -diffI
		}
		diffJ := len(list[j].name) - len(typo)
		if diffJ < 0 {
			diffJ = -diffJ
		}
		if diffI != diffJ {
			return diffI < diffJ
		}
		return list[i].name < list[j].name
	})

	bestDist := list[0].dist
	out := make([]string, 0, maxResults)
	for _, item := range list {
		if len(out) >= maxResults {
			break
		}
		// Keep close alternatives within +1 edit of the top suggestion.
		if len(out) > 0 && item.dist > bestDist+1 {
			break
		}
		out = append(out, item.name)
	}
	return out
}

func sliceDiagnosticTextOrQuoted(text string, diag Diagnostic) string {
	if s, e, err := RangeToByteOffsets(text, diag.Range); err == nil && e > s && e <= len(text) {
		val := strings.TrimSpace(text[s:e])
		if val != "" && !strings.ContainsAny(val, "\r\n") {
			return val
		}
	}
	return extractFirstQuotedToken(diag.Message)
}

func extractFirstQuotedToken(msg string) string {
	first := strings.IndexByte(msg, '"')
	if first < 0 || first+1 >= len(msg) {
		return ""
	}
	second := strings.IndexByte(msg[first+1:], '"')
	if second < 0 {
		return ""
	}
	return msg[first+1 : first+1+second]
}

func extractEnvVarFromMessage(msg string) string {
	if start := strings.Index(msg, "${"); start >= 0 {
		if end := strings.IndexByte(msg[start+2:], '}'); end > 0 {
			return msg[start+2 : start+2+end]
		}
	}
	return extractFirstQuotedToken(msg)
}

func lookupEnvDefaultValue(key string, doc Document, idx *WorkspaceIndex, store *DocumentStore) string {
	schema := resolveEffectiveEnvSchema(AnalysisContext{
		Document: doc,
		Index:    idx,
		Store:    store,
	})
	for _, sk := range schema {
		if sk.Key == key {
			return sk.DefaultValue
		}
	}
	if idx != nil {
		if sk, ok := idx.LookupEnvExampleKey(key); ok {
			return sk.DefaultValue
		}
	}
	return ""
}

func buildEnvAppendTextEdit(text, key, defaultVal string) TextEdit {
	eofPos := ByteOffsetToPosition(text, len(text))
	prefix := ""
	if len(text) > 0 && !strings.HasSuffix(text, "\n") && !strings.HasSuffix(text, "\r") {
		prefix = "\n"
	}
	formattedVal := defaultVal
	if strings.ContainsAny(defaultVal, " \t#\"'") {
		escaped := strings.ReplaceAll(defaultVal, `\`, `\\`)
		escaped = strings.ReplaceAll(escaped, `"`, `\"`)
		formattedVal = `"` + escaped + `"`
	}
	return TextEdit{
		Range:   Range{Start: eofPos, End: eofPos},
		NewText: fmt.Sprintf("%s%s=%s\n", prefix, key, formattedVal),
	}
}

func rangesOverlapOrTouch(a, b Range) bool {
	if comparePos(a.End, b.Start) < 0 {
		return false
	}
	if comparePos(b.End, a.Start) < 0 {
		return false
	}
	return true
}
