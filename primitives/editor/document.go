// Package editor provides rawgo-editor: a complete, self-contained, zero-third-party-dependency
// embeddable browser editing system and Go backend for source code, plain text, Markdown authoring,
// and structured rich-text documents.
package editor

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unicode/utf8"
)

// Version is the semantic version of the rawgo-editor primitive.
const Version = "v0.1.0"

// Mode identifies the editing and serialization mode of a document.
type Mode string

const (
	// ModeCode edits source code with lexical syntax highlighting, indentation controls, and structural assistance.
	ModeCode Mode = "code"
	// ModePlainText edits UTF-8 plain text with line numbers, wrapping, and literal find/replace.
	ModePlainText Mode = "plaintext"
	// ModeMarkdown edits CommonMark + GFM Markdown with live safe HTML preview and formatting commands.
	ModeMarkdown Mode = "markdown"
	// ModeRichText edits a canonical structured rich-text document (RichDocument JSON AST) with safe HTML rendering and paste sanitization.
	ModeRichText Mode = "richtext"
)

// ValidMode reports whether m is a supported document mode.
func ValidMode(m Mode) bool {
	switch m {
	case ModeCode, ModePlainText, ModeMarkdown, ModeRichText:
		return true
	default:
		return false
	}
}

// Common sentinel errors returned by the editor package.
var (
	ErrInvalidDocumentID = errors.New("editor: invalid document id")
	ErrInvalidMode       = errors.New("editor: unsupported document mode")
	ErrDocumentNotFound  = errors.New("editor: document not found")
	ErrDocumentTooLarge  = errors.New("editor: document exceeds maximum byte limit")
	ErrReadOnly          = errors.New("editor: editor buffer is read-only")
	ErrRevisionConflict  = errors.New("editor: document revision conflict")
	ErrInvalidRichSchema = errors.New("editor: invalid rich-text document schema")
	ErrInvalidUTF8       = errors.New("editor: document content is not valid UTF-8")
	ErrNothingToUndo     = errors.New("editor: nothing to undo")
	ErrNothingToRedo     = errors.New("editor: nothing to redo")
)

// Position describes an exact location inside a UTF-8 text buffer across
// byte, Unicode code point (rune), UTF-16 code unit (JavaScript string index),
// and 1-based Line/Column coordinates.
type Position struct {
	ByteOffset  int `json:"byteOffset"`
	RuneOffset  int `json:"runeOffset"`
	UTF16Offset int `json:"utf16Offset"`
	Line        int `json:"line"`   // 1-based line number
	Column      int `json:"column"` // 1-based rune column on Line
}

// Selection represents an anchor/focus selection range in RuneOffset coordinates.
// If Anchor == Focus, the selection is a collapsed caret.
type Selection struct {
	Anchor int `json:"anchor"` // Rune offset where selection started
	Focus  int `json:"focus"`  // Rune offset where caret sits
}

// Normalized returns the ordered [start, end] rune offsets of the selection.
func (s Selection) Normalized() (start, end int) {
	if s.Anchor <= s.Focus {
		return s.Anchor, s.Focus
	}
	return s.Focus, s.Anchor
}

// Collapsed reports whether the selection is a single caret with zero length.
func (s Selection) Collapsed() bool {
	return s.Anchor == s.Focus
}

// EditOperation describes a single text replacement in rune coordinates [From, To).
type EditOperation struct {
	From   int    `json:"from"`             // Inclusive start rune offset
	To     int    `json:"to"`               // Exclusive end rune offset
	Insert string `json:"insert"`           // Text to insert (CRLF/CR normalized to LF)
	Origin string `json:"origin,omitempty"` // e.g. "input", "paste", "delete", "indent", "command", "api"
}

// EditTransaction groups one or more EditOperations together with selection and history semantics.
type EditTransaction struct {
	Operations     []EditOperation `json:"operations"`
	SelectionAfter *Selection      `json:"selectionAfter,omitempty"`
	Origin         string          `json:"origin,omitempty"`
	AddToHistory   bool            `json:"addToHistory"`
	ForceNewGroup  bool            `json:"forceNewGroup,omitempty"`
	Timestamp      time.Time       `json:"timestamp"`
}

// ChangeEvent is emitted synchronously to registered listeners after a buffer mutation.
type ChangeEvent struct {
	ContentBefore   string    `json:"contentBefore"`
	ContentAfter    string    `json:"contentAfter"`
	SelectionBefore Selection `json:"selectionBefore"`
	SelectionAfter  Selection `json:"selectionAfter"`
	Origin          string    `json:"origin"`
	Version         int64     `json:"version"`
	Dirty           bool      `json:"dirty"`
}

// HistoryEntry records a reversible transaction on a TextBuffer.
type HistoryEntry struct {
	ContentBefore   string    `json:"contentBefore"`
	ContentAfter    string    `json:"contentAfter"`
	SelectionBefore Selection `json:"selectionBefore"`
	SelectionAfter  Selection `json:"selectionAfter"`
	VersionBefore   int64     `json:"versionBefore"`
	VersionAfter    int64     `json:"versionAfter"`
	Origin          string    `json:"origin"`
	Timestamp       time.Time `json:"timestamp"`
}

// BufferConfig configures a TextBuffer instance.
type BufferConfig struct {
	InitialContent string
	Mode           Mode
	Language       string
	ReadOnly       bool
	MaxBytes       int           // Default 4 MiB
	MaxHistory     int           // Default 200 undo entries
	GroupWindow    time.Duration // Default 600ms for merging consecutive typing edits
	TabSize        int           // Default 4 spaces
	InsertSpaces   bool          // Default true
}

// DefaultBufferConfig returns standard production defaults for a TextBuffer.
func DefaultBufferConfig() BufferConfig {
	return BufferConfig{
		Mode:         ModeCode,
		Language:     "go",
		ReadOnly:     false,
		MaxBytes:     4 * 1024 * 1024,
		MaxHistory:   200,
		GroupWindow:  600 * time.Millisecond,
		TabSize:      4,
		InsertSpaces: true,
	}
}

// NormalizeNewlines converts all CRLF ("\r\n") and standalone CR ("\r") sequences to LF ("\n").
func NormalizeNewlines(s string) string {
	if !strings.ContainsRune(s, '\r') {
		return s
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

// TextBuffer manages an in-memory UTF-8 document with selection, caret movement,
// coordinate translation, bounded undo/redo history, reentrancy protection, and change listeners.
type TextBuffer struct {
	mu          sync.RWMutex
	content     string
	runes       []rune
	lineStarts  []int // Rune offset of the start of each 0-indexed line
	selection   Selection
	mode        Mode
	language    string
	readOnly    bool
	maxBytes    int
	maxHistory  int
	groupWindow time.Duration
	tabSize     int
	insertSpace bool
	version     int64
	savedVer    int64
	undoStack   []HistoryEntry
	redoStack   []HistoryEntry
	listeners   map[int]func(ChangeEvent)
	nextSubID   int
	dispatching bool
}

// NewTextBuffer creates a validated TextBuffer from cfg.
func NewTextBuffer(cfg BufferConfig) (*TextBuffer, error) {
	if !utf8.ValidString(cfg.InitialContent) {
		return nil, ErrInvalidUTF8
	}
	if cfg.Mode == "" {
		cfg.Mode = ModeCode
	}
	if !ValidMode(cfg.Mode) {
		return nil, fmt.Errorf("%w: %q", ErrInvalidMode, cfg.Mode)
	}
	if cfg.MaxBytes <= 0 {
		cfg.MaxBytes = 4 * 1024 * 1024
	}
	if cfg.MaxHistory <= 0 {
		cfg.MaxHistory = 200
	}
	if cfg.GroupWindow <= 0 {
		cfg.GroupWindow = 600 * time.Millisecond
	}
	if cfg.TabSize <= 0 {
		cfg.TabSize = 4
	}
	norm := NormalizeNewlines(cfg.InitialContent)
	if len(norm) > cfg.MaxBytes {
		return nil, fmt.Errorf("%w: %d > %d", ErrDocumentTooLarge, len(norm), cfg.MaxBytes)
	}
	b := &TextBuffer{
		mode:        cfg.Mode,
		language:    cfg.Language,
		readOnly:    cfg.ReadOnly,
		maxBytes:    cfg.MaxBytes,
		maxHistory:  cfg.MaxHistory,
		groupWindow: cfg.GroupWindow,
		tabSize:     cfg.TabSize,
		insertSpace: cfg.InsertSpaces,
		version:     1,
		savedVer:    1,
		listeners:   make(map[int]func(ChangeEvent)),
	}
	b.setContentLocked(norm)
	return b, nil
}

func (b *TextBuffer) setContentLocked(norm string) {
	b.content = norm
	b.runes = []rune(norm)
	b.lineStarts = computeLineStarts(b.runes)
	b.clampSelectionLocked()
}

func computeLineStarts(runes []rune) []int {
	starts := []int{0}
	for i, r := range runes {
		if r == '\n' {
			starts = append(starts, i+1)
		}
	}
	return starts
}

func (b *TextBuffer) clampSelectionLocked() {
	maxRune := len(b.runes)
	if b.selection.Anchor < 0 {
		b.selection.Anchor = 0
	} else if b.selection.Anchor > maxRune {
		b.selection.Anchor = maxRune
	}
	if b.selection.Focus < 0 {
		b.selection.Focus = 0
	} else if b.selection.Focus > maxRune {
		b.selection.Focus = maxRune
	}
}

// Content returns the current normalized UTF-8 content of the buffer.
func (b *TextBuffer) Content() string {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.content
}

// RuneCount returns the number of Unicode code points in the buffer.
func (b *TextBuffer) RuneCount() int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.runes)
}

// LineCount returns the total number of lines (always >= 1).
func (b *TextBuffer) LineCount() int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.lineStarts)
}

// LineText returns the text of the 1-based line number (without trailing '\n').
func (b *TextBuffer) LineText(line int) (string, error) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if line < 1 || line > len(b.lineStarts) {
		return "", fmt.Errorf("editor: line %d out of range [1, %d]", line, len(b.lineStarts))
	}
	start := b.lineStarts[line-1]
	end := len(b.runes)
	if line < len(b.lineStarts) {
		end = b.lineStarts[line] - 1 // exclude '\n'
	}
	return string(b.runes[start:end]), nil
}

// Selection returns the current selection in rune coordinates.
func (b *TextBuffer) Selection() Selection {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.selection
}

// SelectedText returns the substring currently covered by the selection.
func (b *TextBuffer) SelectedText() string {
	b.mu.RLock()
	defer b.mu.RUnlock()
	start, end := b.selection.Normalized()
	return string(b.runes[start:end])
}

// SetSelection updates the selection range, clamping to valid rune boundaries.
func (b *TextBuffer) SetSelection(sel Selection) Selection {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.selection = sel
	b.clampSelectionLocked()
	return b.selection
}

// MoveCaret moves the caret by deltaRunes. If extendSelection is true, Anchor is preserved.
func (b *TextBuffer) MoveCaret(deltaRunes int, extendSelection bool) Selection {
	b.mu.Lock()
	defer b.mu.Unlock()
	target := b.selection.Focus + deltaRunes
	if target < 0 {
		target = 0
	}
	if target > len(b.runes) {
		target = len(b.runes)
	}
	if extendSelection {
		b.selection.Focus = target
	} else {
		b.selection.Anchor = target
		b.selection.Focus = target
	}
	return b.selection
}

// ReadOnly reports whether the buffer rejects edit mutations.
func (b *TextBuffer) ReadOnly() bool {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.readOnly
}

// SetReadOnly toggles the read-only state of the buffer.
func (b *TextBuffer) SetReadOnly(readOnly bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.readOnly = readOnly
}

// Dirty reports whether the buffer has unsaved modifications since MarkClean or initialization.
func (b *TextBuffer) Dirty() bool {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.version != b.savedVer
}

// MarkClean marks the current buffer version as clean (saved).
func (b *TextBuffer) MarkClean() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.savedVer = b.version
}

// Version returns the monotonic local mutation counter of the buffer.
func (b *TextBuffer) Version() int64 {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.version
}

// PositionAtRune converts a rune offset into a complete Position (Byte, Rune, UTF-16, Line, Column).
func (b *TextBuffer) PositionAtRune(runeOffset int) Position {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.positionAtRuneLocked(runeOffset)
}

func (b *TextBuffer) positionAtRuneLocked(runeOffset int) Position {
	if runeOffset < 0 {
		runeOffset = 0
	}
	if runeOffset > len(b.runes) {
		runeOffset = len(b.runes)
	}
	byteOff := 0
	utf16Off := 0
	for i := 0; i < runeOffset; i++ {
		r := b.runes[i]
		byteOff += utf8.RuneLen(r)
		if r > 0xFFFF {
			utf16Off += 2
		} else {
			utf16Off++
		}
	}
	// Binary search lineStarts for the largest start <= runeOffset
	lo, hi := 0, len(b.lineStarts)-1
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if b.lineStarts[mid] <= runeOffset {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return Position{
		ByteOffset:  byteOff,
		RuneOffset:  runeOffset,
		UTF16Offset: utf16Off,
		Line:        lo + 1,
		Column:      (runeOffset - b.lineStarts[lo]) + 1,
	}
}

// RuneOffsetFromUTF16 converts a JavaScript UTF-16 code unit index to a Go rune offset.
// Surrogate pairs (such as emoji outside the Basic Multilingual Plane) count as 2 UTF-16 units
// and 1 rune. If utf16Offset lands in the middle of a surrogate pair, it snaps to the start of that rune.
func (b *TextBuffer) RuneOffsetFromUTF16(utf16Offset int) int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if utf16Offset <= 0 {
		return 0
	}
	u16 := 0
	for i, r := range b.runes {
		step := 1
		if utf16.IsSurrogate(r) || r > 0xFFFF {
			step = 2
		}
		if u16+step > utf16Offset {
			return i
		}
		u16 += step
		if u16 == utf16Offset {
			return i + 1
		}
	}
	return len(b.runes)
}

// RuneOffsetFromLineCol converts a 1-based (line, column) coordinate to a clamped rune offset.
func (b *TextBuffer) RuneOffsetFromLineCol(line, col int) int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if line <= 1 {
		line = 1
	}
	if line > len(b.lineStarts) {
		line = len(b.lineStarts)
	}
	lineStart := b.lineStarts[line-1]
	lineEnd := len(b.runes)
	if line < len(b.lineStarts) {
		lineEnd = b.lineStarts[line] - 1
	}
	if col <= 1 {
		return lineStart
	}
	target := lineStart + (col - 1)
	if target > lineEnd {
		return lineEnd
	}
	return target
}

// OnChange registers a synchronous change notification listener and returns an unsubscribe function.
func (b *TextBuffer) OnChange(fn func(ChangeEvent)) func() {
	b.mu.Lock()
	defer b.mu.Unlock()
	id := b.nextSubID
	b.nextSubID++
	b.listeners[id] = fn
	return func() {
		b.mu.Lock()
		delete(b.listeners, id)
		b.mu.Unlock()
	}
}

// ApplyTransaction applies an EditTransaction to the buffer.
// Reentrant mutations from inside a ChangeEvent callback are rejected with an error to preserve state invariants.
func (b *TextBuffer) ApplyTransaction(tx EditTransaction) (ChangeEvent, error) {
	b.mu.Lock()
	if b.dispatching {
		b.mu.Unlock()
		return ChangeEvent{}, errors.New("editor: reentrant edit transaction during change notification is not allowed")
	}
	if b.readOnly {
		b.mu.Unlock()
		return ChangeEvent{}, ErrReadOnly
	}
	if len(tx.Operations) == 0 {
		b.mu.Unlock()
		return ChangeEvent{}, nil
	}

	beforeContent := b.content
	beforeSel := b.selection
	workRunes := make([]rune, len(b.runes))
	copy(workRunes, b.runes)

	var lastCaret int
	for _, op := range tx.Operations {
		if !utf8.ValidString(op.Insert) {
			b.mu.Unlock()
			return ChangeEvent{}, ErrInvalidUTF8
		}
		from := op.From
		to := op.To
		if from < 0 {
			from = 0
		}
		if to < from {
			to = from
		}
		if from > len(workRunes) {
			from = len(workRunes)
		}
		if to > len(workRunes) {
			to = len(workRunes)
		}
		ins := []rune(NormalizeNewlines(op.Insert))
		updated := make([]rune, 0, len(workRunes)-(to-from)+len(ins))
		updated = append(updated, workRunes[:from]...)
		updated = append(updated, ins...)
		updated = append(updated, workRunes[to:]...)
		workRunes = updated
		lastCaret = from + len(ins)
	}

	afterContent := string(workRunes)
	if len(afterContent) > b.maxBytes {
		b.mu.Unlock()
		return ChangeEvent{}, fmt.Errorf("%w: %d > %d", ErrDocumentTooLarge, len(afterContent), b.maxBytes)
	}

	afterSel := Selection{Anchor: lastCaret, Focus: lastCaret}
	if tx.SelectionAfter != nil {
		afterSel = *tx.SelectionAfter
	}

	beforeVer := b.version
	b.setContentLocked(afterContent)
	b.selection = afterSel
	b.clampSelectionLocked()
	afterSel = b.selection
	b.version++

	ts := tx.Timestamp
	if ts.IsZero() {
		ts = time.Now()
	}
	origin := tx.Origin
	if origin == "" {
		origin = "input"
	}

	if tx.AddToHistory && beforeContent != afterContent {
		b.pushHistoryLocked(HistoryEntry{
			ContentBefore:   beforeContent,
			ContentAfter:    afterContent,
			SelectionBefore: beforeSel,
			SelectionAfter:  afterSel,
			VersionBefore:   beforeVer,
			VersionAfter:    b.version,
			Origin:          origin,
			Timestamp:       ts,
		}, tx.ForceNewGroup)
		b.redoStack = nil
	}

	ev := ChangeEvent{
		ContentBefore:   beforeContent,
		ContentAfter:    afterContent,
		SelectionBefore: beforeSel,
		SelectionAfter:  afterSel,
		Origin:          origin,
		Version:         b.version,
		Dirty:           b.version != b.savedVer,
	}
	subs := b.snapshotListenersLocked()
	b.dispatching = true
	b.mu.Unlock()

	defer func() {
		b.mu.Lock()
		b.dispatching = false
		b.mu.Unlock()
	}()
	for _, fn := range subs {
		fn(ev)
	}
	return ev, nil
}

func (b *TextBuffer) pushHistoryLocked(entry HistoryEntry, forceNewGroup bool) {
	if !forceNewGroup && len(b.undoStack) > 0 {
		last := &b.undoStack[len(b.undoStack)-1]
		if last.Origin == "input" && entry.Origin == "input" &&
			entry.Timestamp.Sub(last.Timestamp) <= b.groupWindow &&
			!strings.ContainsRune(entry.ContentAfter[min(len(entry.ContentAfter), len(last.ContentAfter)):], '\n') {
			last.ContentAfter = entry.ContentAfter
			last.SelectionAfter = entry.SelectionAfter
			last.VersionAfter = entry.VersionAfter
			last.Timestamp = entry.Timestamp
			return
		}
	}
	b.undoStack = append(b.undoStack, entry)
	if len(b.undoStack) > b.maxHistory {
		excess := len(b.undoStack) - b.maxHistory
		b.undoStack = append([]HistoryEntry(nil), b.undoStack[excess:]...)
	}
}

func (b *TextBuffer) snapshotListenersLocked() []func(ChangeEvent) {
	out := make([]func(ChangeEvent), 0, len(b.listeners))
	for _, fn := range b.listeners {
		out = append(out, fn)
	}
	return out
}

// ReplaceDocument replaces the entire buffer content.
// When preserveHistory is false (the default for loading a new document), the undo/redo stacks are cleared
// and the document is marked clean. When preserveHistory is true, the replacement is recorded as an undoable step.
func (b *TextBuffer) ReplaceDocument(newContent string, preserveHistory bool) (ChangeEvent, error) {
	if !utf8.ValidString(newContent) {
		return ChangeEvent{}, ErrInvalidUTF8
	}
	norm := NormalizeNewlines(newContent)
	if preserveHistory {
		return b.ApplyTransaction(EditTransaction{
			Operations: []EditOperation{
				{From: 0, To: b.RuneCount(), Insert: norm, Origin: "replace"},
			},
			SelectionAfter: &Selection{Anchor: 0, Focus: 0},
			Origin:         "replace",
			AddToHistory:   true,
			ForceNewGroup:  true,
		})
	}

	b.mu.Lock()
	if len(norm) > b.maxBytes {
		b.mu.Unlock()
		return ChangeEvent{}, fmt.Errorf("%w: %d > %d", ErrDocumentTooLarge, len(norm), b.maxBytes)
	}
	beforeContent := b.content
	beforeSel := b.selection
	b.setContentLocked(norm)
	b.selection = Selection{Anchor: 0, Focus: 0}
	b.undoStack = nil
	b.redoStack = nil
	b.version++
	b.savedVer = b.version
	ev := ChangeEvent{
		ContentBefore:   beforeContent,
		ContentAfter:    b.content,
		SelectionBefore: beforeSel,
		SelectionAfter:  b.selection,
		Origin:          "replace_reset",
		Version:         b.version,
		Dirty:           false,
	}
	subs := b.snapshotListenersLocked()
	b.mu.Unlock()

	for _, fn := range subs {
		fn(ev)
	}
	return ev, nil
}

// Undo reverts the most recent undoable transaction and pushes it onto the redo stack.
func (b *TextBuffer) Undo() (ChangeEvent, error) {
	b.mu.Lock()
	if b.readOnly {
		b.mu.Unlock()
		return ChangeEvent{}, ErrReadOnly
	}
	if len(b.undoStack) == 0 {
		b.mu.Unlock()
		return ChangeEvent{}, ErrNothingToUndo
	}
	entry := b.undoStack[len(b.undoStack)-1]
	b.undoStack = b.undoStack[:len(b.undoStack)-1]
	b.redoStack = append(b.redoStack, entry)

	beforeContent := b.content
	beforeSel := b.selection
	b.setContentLocked(entry.ContentBefore)
	b.selection = entry.SelectionBefore
	b.clampSelectionLocked()
	b.version = entry.VersionBefore
	ev := ChangeEvent{
		ContentBefore:   beforeContent,
		ContentAfter:    b.content,
		SelectionBefore: beforeSel,
		SelectionAfter:  b.selection,
		Origin:          "undo",
		Version:         b.version,
		Dirty:           b.version != b.savedVer,
	}
	subs := b.snapshotListenersLocked()
	b.mu.Unlock()

	for _, fn := range subs {
		fn(ev)
	}
	return ev, nil
}

// Redo re-applies the most recently undone transaction.
func (b *TextBuffer) Redo() (ChangeEvent, error) {
	b.mu.Lock()
	if b.readOnly {
		b.mu.Unlock()
		return ChangeEvent{}, ErrReadOnly
	}
	if len(b.redoStack) == 0 {
		b.mu.Unlock()
		return ChangeEvent{}, ErrNothingToRedo
	}
	entry := b.redoStack[len(b.redoStack)-1]
	b.redoStack = b.redoStack[:len(b.redoStack)-1]
	b.undoStack = append(b.undoStack, entry)

	beforeContent := b.content
	beforeSel := b.selection
	b.setContentLocked(entry.ContentAfter)
	b.selection = entry.SelectionAfter
	b.clampSelectionLocked()
	b.version = entry.VersionAfter
	ev := ChangeEvent{
		ContentBefore:   beforeContent,
		ContentAfter:    b.content,
		SelectionBefore: beforeSel,
		SelectionAfter:  b.selection,
		Origin:          "redo",
		Version:         b.version,
		Dirty:           b.version != b.savedVer,
	}
	subs := b.snapshotListenersLocked()
	b.mu.Unlock()

	for _, fn := range subs {
		fn(ev)
	}
	return ev, nil
}

// UndoDepth returns the current number of available undo steps and redo steps.
func (b *TextBuffer) UndoDepth() (undoCount, redoCount int) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.undoStack), len(b.redoStack)
}

// FindMatch represents a literal search match in the buffer.
type FindMatch struct {
	FromRune int `json:"fromRune"`
	ToRune   int `json:"toRune"`
	Line     int `json:"line"`
	Column   int `json:"column"`
}

// FindLiteral searches for needle in the buffer, supporting case-sensitive or case-insensitive matching.
func (b *TextBuffer) FindLiteral(needle string, caseSensitive bool) []FindMatch {
	b.mu.RLock()
	defer b.mu.RUnlock()
	needle = NormalizeNewlines(needle)
	if needle == "" {
		return nil
	}
	hayRunes := b.runes
	needleRunes := []rune(needle)
	if !caseSensitive {
		hayRunes = []rune(strings.ToLower(b.content))
		needleRunes = []rune(strings.ToLower(needle))
	}
	nLen := len(needleRunes)
	if nLen == 0 || nLen > len(hayRunes) {
		return nil
	}
	var matches []FindMatch
	for i := 0; i <= len(hayRunes)-nLen; i++ {
		match := true
		for j := 0; j < nLen; j++ {
			if hayRunes[i+j] != needleRunes[j] {
				match = false
				break
			}
		}
		if match {
			pos := b.positionAtRuneLocked(i)
			matches = append(matches, FindMatch{
				FromRune: i,
				ToRune:   i + nLen,
				Line:     pos.Line,
				Column:   pos.Column,
			})
			i += nLen - 1
		}
	}
	return matches
}

// ReplaceLiteral replaces occurrences of needle with replacement (either the first match at/after Selection, or all matches).
func (b *TextBuffer) ReplaceLiteral(needle, replacement string, caseSensitive, replaceAll bool) (int, error) {
	matches := b.FindLiteral(needle, caseSensitive)
	if len(matches) == 0 {
		return 0, nil
	}
	if !replaceAll {
		selStart, _ := b.Selection().Normalized()
		chosen := matches[0]
		for _, m := range matches {
			if m.FromRune >= selStart {
				chosen = m
				break
			}
		}
		repLen := utf8.RuneCountInString(NormalizeNewlines(replacement))
		afterSel := Selection{Anchor: chosen.FromRune, Focus: chosen.FromRune + repLen}
		_, err := b.ApplyTransaction(EditTransaction{
			Operations: []EditOperation{
				{From: chosen.FromRune, To: chosen.ToRune, Insert: replacement, Origin: "replace"},
			},
			SelectionAfter: &afterSel,
			Origin:         "replace",
			AddToHistory:   true,
			ForceNewGroup:  true,
		})
		if err != nil {
			return 0, err
		}
		return 1, nil
	}

	// Apply in reverse order so earlier rune offsets remain valid
	ops := make([]EditOperation, 0, len(matches))
	for i := len(matches) - 1; i >= 0; i-- {
		m := matches[i]
		ops = append(ops, EditOperation{
			From:   m.FromRune,
			To:     m.ToRune,
			Insert: replacement,
			Origin: "replace_all",
		})
	}
	_, err := b.ApplyTransaction(EditTransaction{
		Operations:    ops,
		Origin:        "replace_all",
		AddToHistory:  true,
		ForceNewGroup: true,
	})
	if err != nil {
		return 0, err
	}
	return len(matches), nil
}

// IndentSelection indents or outdents all lines touched by the current selection.
func (b *TextBuffer) IndentSelection(outdent bool) (ChangeEvent, error) {
	b.mu.RLock()
	selStart, selEnd := b.selection.Normalized()
	startPos := b.positionAtRuneLocked(selStart)
	endPos := b.positionAtRuneLocked(selEnd)
	if selEnd > selStart && endPos.Column == 1 && endPos.Line > startPos.Line {
		endPos.Line--
	}
	indentUnit := "\t"
	if b.insertSpace {
		indentUnit = strings.Repeat(" ", b.tabSize)
	}
	lines := make([]string, 0, endPos.Line-startPos.Line+1)
	for line := startPos.Line; line <= endPos.Line; line++ {
		start := b.lineStarts[line-1]
		end := len(b.runes)
		if line < len(b.lineStarts) {
			end = b.lineStarts[line] - 1
		}
		lines = append(lines, string(b.runes[start:end]))
	}
	blockStartRune := b.lineStarts[startPos.Line-1]
	blockEndRune := len(b.runes)
	if endPos.Line < len(b.lineStarts) {
		blockEndRune = b.lineStarts[endPos.Line] - 1
	}
	b.mu.RUnlock()

	modified := make([]string, len(lines))
	for i, ln := range lines {
		if !outdent {
			modified[i] = indentUnit + ln
		} else {
			if strings.HasPrefix(ln, indentUnit) {
				modified[i] = ln[len(indentUnit):]
			} else if strings.HasPrefix(ln, "\t") {
				modified[i] = ln[1:]
			} else {
				spaces := 0
				for spaces < b.tabSize && spaces < len(ln) && ln[spaces] == ' ' {
					spaces++
				}
				modified[i] = ln[spaces:]
			}
		}
	}
	joined := strings.Join(modified, "\n")
	afterSel := Selection{
		Anchor: blockStartRune,
		Focus:  blockStartRune + utf8.RuneCountInString(joined),
	}
	return b.ApplyTransaction(EditTransaction{
		Operations: []EditOperation{
			{From: blockStartRune, To: blockEndRune, Insert: joined, Origin: "indent"},
		},
		SelectionAfter: &afterSel,
		Origin:         "indent",
		AddToHistory:   true,
		ForceNewGroup:  true,
	})
}
