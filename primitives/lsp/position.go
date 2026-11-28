package lsp

import (
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

var (
	// ErrInvalidPosition indicates a negative line, negative character, or inverted range.
	ErrInvalidPosition = errors.New("lsp: invalid position")
	// ErrPositionOutOfRange indicates a line number or strict byte offset outside document bounds.
	ErrPositionOutOfRange = errors.New("lsp: position out of range")
	// ErrInvalidURI indicates a URI that is not a valid file:// document URI.
	ErrInvalidURI = errors.New("lsp: invalid document URI")
)

// UTF16Len returns the number of UTF-16 code units needed to represent s.
// Runes in U+0000..U+FFFF take 1 code unit; supplementary-plane runes
// (U+10000..U+10FFFF, such as emoji) take 2 code units (a surrogate pair).
func UTF16Len(s string) int {
	units := 0
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if r >= 0x10000 {
			units += 2
		} else {
			units++
		}
		i += size
	}
	return units
}

// ByteOffsetToPosition translates a 0-based UTF-8 byte offset within text into a
// 0-based LSP 3.17 UTF-16 Position (Line, Character).
//
// Out-of-range offsets are clamped to [0, len(text)]. If byteOffset lands inside
// a CRLF ("\r\n") pair (between '\r' and '\n') or inside a multi-byte UTF-8 rune,
// it snaps cleanly to the start of that sequence on the current line.
func ByteOffsetToPosition(text string, byteOffset int) Position {
	if byteOffset <= 0 || len(text) == 0 {
		return Position{Line: 0, Character: 0}
	}
	if byteOffset > len(text) {
		byteOffset = len(text)
	}

	line := 0
	charUTF16 := 0
	i := 0
	for i < byteOffset {
		b := text[i]
		if b == '\r' {
			if i+1 < len(text) && text[i+1] == '\n' {
				if i+1 > byteOffset {
					// Offset points between '\r' and '\n' in CRLF: stay at end of current line.
					break
				}
				line++
				charUTF16 = 0
				i += 2
				continue
			}
			line++
			charUTF16 = 0
			i++
			continue
		}
		if b == '\n' {
			line++
			charUTF16 = 0
			i++
			continue
		}
		if b < utf8.RuneSelf {
			charUTF16++
			i++
			continue
		}

		r, size := utf8.DecodeRuneInString(text[i:])
		if i+size > byteOffset {
			// Offset points inside a multi-byte UTF-8 code point: snap to rune start.
			break
		}
		if r >= 0x10000 {
			charUTF16 += 2
		} else {
			charUTF16++
		}
		i += size
	}

	return Position{Line: line, Character: charUTF16}
}

// ByteOffsetToPositionStrict validates that byteOffset is within [0, len(text)] and
// falls on a valid UTF-8 rune boundary before translating to a UTF-16 Position.
func ByteOffsetToPositionStrict(text string, byteOffset int) (Position, error) {
	if byteOffset < 0 || byteOffset > len(text) {
		return Position{}, fmt.Errorf("%w: byte offset %d out of [0, %d]", ErrPositionOutOfRange, byteOffset, len(text))
	}
	if byteOffset < len(text) && !utf8.RuneStart(text[byteOffset]) {
		return Position{}, fmt.Errorf("%w: byte offset %d splits multi-byte UTF-8 rune", ErrInvalidPosition, byteOffset)
	}
	return ByteOffsetToPosition(text, byteOffset), nil
}

// PositionToByteOffset translates a 0-based LSP 3.17 UTF-16 Position into a 0-based
// UTF-8 byte offset within text.
//
// Per LSP 3.17:
//   - Negative Line or Character returns ErrInvalidPosition.
//   - A Line greater than the number of lines in text returns ErrPositionOutOfRange.
//   - A Character greater than the target line's UTF-16 length clamps to the end of
//     that line (immediately before any '\r', '\n', or "\r\n" terminator).
//   - A Character pointing into the middle of a UTF-16 surrogate pair snaps to the
//     start of that code point so the returned byte offset never splits a UTF-8 rune.
func PositionToByteOffset(text string, pos Position) (int, error) {
	if pos.Line < 0 || pos.Character < 0 {
		return 0, fmt.Errorf("%w: (%d, %d)", ErrInvalidPosition, pos.Line, pos.Character)
	}

	curLine := 0
	i := 0
	for curLine < pos.Line {
		if i >= len(text) {
			return 0, fmt.Errorf("%w: line %d exceeds document lines (%d)", ErrPositionOutOfRange, pos.Line, curLine)
		}
		b := text[i]
		if b == '\r' {
			if i+1 < len(text) && text[i+1] == '\n' {
				i += 2
			} else {
				i++
			}
			curLine++
			continue
		}
		if b == '\n' {
			i++
			curLine++
			continue
		}
		if b < utf8.RuneSelf {
			i++
		} else {
			_, size := utf8.DecodeRuneInString(text[i:])
			i += size
		}
	}

	// Now i is at the start of pos.Line. Advance up to pos.Character UTF-16 code units,
	// stopping if we hit a line break or EOF.
	curCharUTF16 := 0
	for i < len(text) && curCharUTF16 < pos.Character {
		b := text[i]
		if b == '\r' || b == '\n' {
			break
		}
		if b < utf8.RuneSelf {
			curCharUTF16++
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(text[i:])
		units := 1
		if r >= 0x10000 {
			units = 2
		}
		if curCharUTF16+units > pos.Character {
			// Target falls on the trail surrogate of a supplementary code point;
			// snap to the start of the rune to preserve valid UTF-8 slicing.
			break
		}
		curCharUTF16 += units
		i += size
	}

	return i, nil
}

// ByteOffsetsToRange converts a [startOffset, endOffset] UTF-8 byte span into an LSP Range.
func ByteOffsetsToRange(text string, startOffset, endOffset int) Range {
	if endOffset < startOffset {
		endOffset = startOffset
	}
	return Range{
		Start: ByteOffsetToPosition(text, startOffset),
		End:   ByteOffsetToPosition(text, endOffset),
	}
}

// RangeToByteOffsets converts an LSP UTF-16 Range into [startOffset, endOffset] UTF-8 byte offsets.
func RangeToByteOffsets(text string, rng Range) (int, int, error) {
	if comparePos(rng.End, rng.Start) < 0 {
		return 0, 0, fmt.Errorf("%w: end (%d,%d) precedes start (%d,%d)",
			ErrInvalidPosition, rng.End.Line, rng.End.Character, rng.Start.Line, rng.Start.Character)
	}
	start, err := PositionToByteOffset(text, rng.Start)
	if err != nil {
		return 0, 0, err
	}
	end, err := PositionToByteOffset(text, rng.End)
	if err != nil {
		return 0, 0, err
	}
	if end < start {
		end = start
	}
	return start, end, nil
}

// PathToURI converts a filesystem path into a canonical RFC 8089 "file://" DocumentURI.
func PathToURI(fsPath string) DocumentURI {
	abs, err := filepath.Abs(fsPath)
	if err != nil {
		abs = filepath.Clean(fsPath)
	}
	slashed := filepath.ToSlash(abs)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	u := url.URL{
		Scheme: "file",
		Path:   slashed,
	}
	return u.String()
}

// URIToPath converts a "file://" DocumentURI back into a cleaned native filesystem path.
func URIToPath(uri DocumentURI) (string, error) {
	trimmed := strings.TrimSpace(uri)
	if trimmed == "" {
		return "", fmt.Errorf("%w: empty URI", ErrInvalidURI)
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidURI, err)
	}
	if !strings.EqualFold(u.Scheme, "file") {
		return "", fmt.Errorf("%w: unsupported scheme %q", ErrInvalidURI, u.Scheme)
	}
	decodedPath, err := url.PathUnescape(u.Path)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidURI, err)
	}
	if decodedPath == "" {
		return "", fmt.Errorf("%w: empty file path", ErrInvalidURI)
	}
	// RFC 8089 Windows drive-letter URI path: "/D:/path/to/file" -> "D:/path/to/file".
	if len(decodedPath) >= 3 && decodedPath[0] == '/' &&
		((decodedPath[1] >= 'A' && decodedPath[1] <= 'Z') || (decodedPath[1] >= 'a' && decodedPath[1] <= 'z')) &&
		decodedPath[2] == ':' {
		decodedPath = decodedPath[1:]
	}
	return filepath.Clean(filepath.FromSlash(decodedPath)), nil
}
