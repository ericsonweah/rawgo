package sqlite

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"hash/crc32"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// ============================================================================
// 1. SQLite 3.45+ Binary JSONB Format & Zero-Parse Path Functions
// ============================================================================

const (
	jsonbNull    uint8 = 0
	jsonbTrue    uint8 = 1
	jsonbFalse   uint8 = 2
	jsonbInt     uint8 = 3
	jsonbInt5    uint8 = 4
	jsonbFloat   uint8 = 5
	jsonbFloat5  uint8 = 6
	jsonbText    uint8 = 7
	jsonbTextJ   uint8 = 8
	jsonbText5   uint8 = 9
	jsonbTextRaw uint8 = 10
	jsonbArray   uint8 = 11
	jsonbObject  uint8 = 12
)

// JSONBBlobValue wraps a binary SQLite 3.45+ JSONB payload into a Value tagged with JSON subtype.
func JSONBBlobValue(b []byte) Value {
	cp := make([]byte, len(b))
	copy(cp, b)
	return Value{kind: KindBlob, blob: cp, isJSON: true}
}

func jsonbBlobValueNoCopy(b []byte) Value {
	return Value{kind: KindBlob, blob: b, isJSON: true}
}

func appendJSONBHeader(dst []byte, elemType uint8, payloadLen int) []byte {
	t := elemType & 0x0F
	if payloadLen <= 11 {
		return append(dst, byte(payloadLen<<4)|t)
	}
	if payloadLen <= 0xFF {
		return append(dst, 0xC0|t, byte(payloadLen))
	}
	if payloadLen <= 0xFFFF {
		return append(dst, 0xD0|t, byte(payloadLen>>8), byte(payloadLen))
	}
	if uint64(payloadLen) <= 0xFFFFFFFF {
		u := uint32(payloadLen)
		return append(dst, 0xE0|t, byte(u>>24), byte(u>>16), byte(u>>8), byte(u))
	}
	u := uint64(payloadLen)
	return append(dst, 0xF0|t,
		byte(u>>56), byte(u>>48), byte(u>>40), byte(u>>32),
		byte(u>>24), byte(u>>16), byte(u>>8), byte(u))
}

func readJSONBHeader(b []byte) (hdrLen int, elemType uint8, payloadLen int, ok bool) {
	if len(b) == 0 {
		return 0, 0, 0, false
	}
	b0 := b[0]
	elemType = b0 & 0x0F
	if elemType > jsonbObject {
		return 0, 0, 0, false
	}
	sz := b0 >> 4
	switch {
	case sz <= 11:
		hdrLen = 1
		payloadLen = int(sz)
	case sz == 12:
		if len(b) < 2 {
			return 0, 0, 0, false
		}
		hdrLen = 2
		payloadLen = int(b[1])
	case sz == 13:
		if len(b) < 3 {
			return 0, 0, 0, false
		}
		hdrLen = 3
		payloadLen = int(binary.BigEndian.Uint16(b[1:3]))
	case sz == 14:
		if len(b) < 5 {
			return 0, 0, 0, false
		}
		u32 := binary.BigEndian.Uint32(b[1:5])
		if uint64(u32) > uint64(len(b)-5) {
			return 0, 0, 0, false
		}
		hdrLen = 5
		payloadLen = int(u32)
	case sz == 15:
		if len(b) < 9 {
			return 0, 0, 0, false
		}
		u64 := binary.BigEndian.Uint64(b[1:9])
		if u64 > uint64(len(b)-9) {
			return 0, 0, 0, false
		}
		hdrLen = 9
		payloadLen = int(u64)
	}
	if hdrLen+payloadLen > len(b) {
		return 0, 0, 0, false
	}
	if (elemType == jsonbNull || elemType == jsonbTrue || elemType == jsonbFalse) && payloadLen != 0 {
		return 0, 0, 0, false
	}
	return hdrLen, elemType, payloadLen, true
}

func isJSONBStringType(t uint8) bool {
	return t >= jsonbText && t <= jsonbTextRaw
}

// EncodeJSONB parses RFC-8259 JSON text (or JSON5 text) and encodes it into
// SQLite 3.45.0+ binary JSONB format.
func EncodeJSONB(rawJSON []byte) ([]byte, error) {
	p := &jsonbTextEncoder{src: rawJSON}
	p.skipWS()
	if p.pos >= len(p.src) {
		return nil, fmt.Errorf("%w: malformed JSON", ErrTypeMismatch)
	}
	out, err := p.encodeValue(nil, 0)
	if err != nil {
		return nil, err
	}
	p.skipWS()
	if p.pos != len(p.src) {
		return nil, fmt.Errorf("%w: malformed JSON trailing characters", ErrTypeMismatch)
	}
	return out, nil
}

// DecodeJSONB validates a SQLite 3.45.0+ binary JSONB payload and converts it
// into canonical minified RFC-8259 JSON text.
func DecodeJSONB(blob []byte) (string, error) {
	if len(blob) == 0 {
		return "", fmt.Errorf("%w: malformed JSONB", ErrTypeMismatch)
	}
	hdrLen, elemType, payloadLen, ok := readJSONBHeader(blob)
	if !ok || hdrLen+payloadLen != len(blob) {
		return "", fmt.Errorf("%w: malformed JSONB", ErrTypeMismatch)
	}
	var sb strings.Builder
	sb.Grow(len(blob) + 16)
	if err := writeJSONBElemAsText(&sb, elemType, blob[hdrLen:hdrLen+payloadLen], 0); err != nil {
		return "", err
	}
	return sb.String(), nil
}

type jsonbTextEncoder struct {
	src []byte
	pos int
}

func (p *jsonbTextEncoder) skipWS() {
	for p.pos < len(p.src) {
		switch p.src[p.pos] {
		case ' ', '\t', '\r', '\n':
			p.pos++
		default:
			return
		}
	}
}

func (p *jsonbTextEncoder) encodeValue(dst []byte, depth int) ([]byte, error) {
	if depth > 512 {
		return nil, fmt.Errorf("%w: JSON nesting too deep", ErrTypeMismatch)
	}
	p.skipWS()
	if p.pos >= len(p.src) {
		return nil, fmt.Errorf("%w: malformed JSON", ErrTypeMismatch)
	}
	switch p.src[p.pos] {
	case 'n':
		if p.pos+4 <= len(p.src) && string(p.src[p.pos:p.pos+4]) == "null" {
			p.pos += 4
			return appendJSONBHeader(dst, jsonbNull, 0), nil
		}
		return nil, fmt.Errorf("%w: malformed JSON", ErrTypeMismatch)

	case 't':
		if p.pos+4 <= len(p.src) && string(p.src[p.pos:p.pos+4]) == "true" {
			p.pos += 4
			return appendJSONBHeader(dst, jsonbTrue, 0), nil
		}
		return nil, fmt.Errorf("%w: malformed JSON", ErrTypeMismatch)

	case 'f':
		if p.pos+5 <= len(p.src) && string(p.src[p.pos:p.pos+5]) == "false" {
			p.pos += 5
			return appendJSONBHeader(dst, jsonbFalse, 0), nil
		}
		return nil, fmt.Errorf("%w: malformed JSON", ErrTypeMismatch)

	case '"':
		return p.encodeString(dst)

	case '[':
		p.pos++
		p.skipWS()
		if p.pos < len(p.src) && p.src[p.pos] == ']' {
			p.pos++
			return appendJSONBHeader(dst, jsonbArray, 0), nil
		}
		var childBuf []byte
		for {
			var err error
			childBuf, err = p.encodeValue(childBuf, depth+1)
			if err != nil {
				return nil, err
			}
			p.skipWS()
			if p.pos >= len(p.src) {
				return nil, fmt.Errorf("%w: malformed JSON array", ErrTypeMismatch)
			}
			if p.src[p.pos] == ']' {
				p.pos++
				break
			}
			if p.src[p.pos] != ',' {
				return nil, fmt.Errorf("%w: malformed JSON array", ErrTypeMismatch)
			}
			p.pos++
		}
		dst = appendJSONBHeader(dst, jsonbArray, len(childBuf))
		return append(dst, childBuf...), nil

	case '{':
		p.pos++
		p.skipWS()
		if p.pos < len(p.src) && p.src[p.pos] == '}' {
			p.pos++
			return appendJSONBHeader(dst, jsonbObject, 0), nil
		}
		var childBuf []byte
		for {
			p.skipWS()
			if p.pos >= len(p.src) || p.src[p.pos] != '"' {
				return nil, fmt.Errorf("%w: malformed JSON object key", ErrTypeMismatch)
			}
			var err error
			childBuf, err = p.encodeString(childBuf)
			if err != nil {
				return nil, err
			}
			p.skipWS()
			if p.pos >= len(p.src) || p.src[p.pos] != ':' {
				return nil, fmt.Errorf("%w: malformed JSON object colon", ErrTypeMismatch)
			}
			p.pos++
			childBuf, err = p.encodeValue(childBuf, depth+1)
			if err != nil {
				return nil, err
			}
			p.skipWS()
			if p.pos >= len(p.src) {
				return nil, fmt.Errorf("%w: malformed JSON object", ErrTypeMismatch)
			}
			if p.src[p.pos] == '}' {
				p.pos++
				break
			}
			if p.src[p.pos] != ',' {
				return nil, fmt.Errorf("%w: malformed JSON object", ErrTypeMismatch)
			}
			p.pos++
		}
		dst = appendJSONBHeader(dst, jsonbObject, len(childBuf))
		return append(dst, childBuf...), nil

	default:
		if p.src[p.pos] == '-' || (p.src[p.pos] >= '0' && p.src[p.pos] <= '9') {
			return p.encodeNumber(dst)
		}
		return nil, fmt.Errorf("%w: malformed JSON", ErrTypeMismatch)
	}
}

func (p *jsonbTextEncoder) encodeString(dst []byte) ([]byte, error) {
	p.pos++ // skip opening '"'
	start := p.pos
	hasEscape := false
	for p.pos < len(p.src) {
		c := p.src[p.pos]
		if c == '"' {
			body := p.src[start:p.pos]
			p.pos++
			if !utf8.Valid(body) {
				return nil, fmt.Errorf("%w: invalid UTF-8 in JSON string", ErrTypeMismatch)
			}
			elemType := jsonbText
			if hasEscape {
				elemType = jsonbTextJ
			}
			dst = appendJSONBHeader(dst, elemType, len(body))
			return append(dst, body...), nil
		}
		if c < 0x20 {
			return nil, fmt.Errorf("%w: unescaped control character in JSON string", ErrTypeMismatch)
		}
		if c == '\\' {
			hasEscape = true
			p.pos++
			if p.pos >= len(p.src) {
				return nil, fmt.Errorf("%w: unterminated escape in JSON string", ErrTypeMismatch)
			}
			esc := p.src[p.pos]
			switch esc {
			case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
				p.pos++
			case 'u':
				if p.pos+5 > len(p.src) {
					return nil, fmt.Errorf("%w: invalid unicode escape in JSON string", ErrTypeMismatch)
				}
				for k := 1; k <= 4; k++ {
					if !isJSONHexByte(p.src[p.pos+k]) {
						return nil, fmt.Errorf("%w: invalid unicode escape in JSON string", ErrTypeMismatch)
					}
				}
				p.pos += 5
			default:
				return nil, fmt.Errorf("%w: invalid escape \\%c in JSON string", ErrTypeMismatch, esc)
			}
			continue
		}
		p.pos++
	}
	return nil, fmt.Errorf("%w: unterminated JSON string", ErrTypeMismatch)
}

func isJSONHexByte(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func (p *jsonbTextEncoder) encodeNumber(dst []byte) ([]byte, error) {
	start := p.pos
	if p.src[p.pos] == '-' {
		p.pos++
		if p.pos >= len(p.src) {
			return nil, fmt.Errorf("%w: malformed JSON number", ErrTypeMismatch)
		}
	}
	if p.src[p.pos] == '0' {
		p.pos++
		if p.pos < len(p.src) && p.src[p.pos] >= '0' && p.src[p.pos] <= '9' {
			return nil, fmt.Errorf("%w: leading zero in JSON number", ErrTypeMismatch)
		}
	} else if p.src[p.pos] >= '1' && p.src[p.pos] <= '9' {
		for p.pos < len(p.src) && p.src[p.pos] >= '0' && p.src[p.pos] <= '9' {
			p.pos++
		}
	} else {
		return nil, fmt.Errorf("%w: malformed JSON number", ErrTypeMismatch)
	}

	isFloat := false
	if p.pos < len(p.src) && p.src[p.pos] == '.' {
		isFloat = true
		p.pos++
		if p.pos >= len(p.src) || p.src[p.pos] < '0' || p.src[p.pos] > '9' {
			return nil, fmt.Errorf("%w: malformed JSON fraction", ErrTypeMismatch)
		}
		for p.pos < len(p.src) && p.src[p.pos] >= '0' && p.src[p.pos] <= '9' {
			p.pos++
		}
	}
	if p.pos < len(p.src) && (p.src[p.pos] == 'e' || p.src[p.pos] == 'E') {
		isFloat = true
		p.pos++
		if p.pos < len(p.src) && (p.src[p.pos] == '+' || p.src[p.pos] == '-') {
			p.pos++
		}
		if p.pos >= len(p.src) || p.src[p.pos] < '0' || p.src[p.pos] > '9' {
			return nil, fmt.Errorf("%w: malformed JSON exponent", ErrTypeMismatch)
		}
		for p.pos < len(p.src) && p.src[p.pos] >= '0' && p.src[p.pos] <= '9' {
			p.pos++
		}
	}
	numBytes := p.src[start:p.pos]
	elemType := jsonbInt
	if isFloat {
		elemType = jsonbFloat
	}
	dst = appendJSONBHeader(dst, elemType, len(numBytes))
	return append(dst, numBytes...), nil
}

func encodeRawStringToJSONB(dst []byte, s string) []byte {
	needsEscape := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 0x20 || c == '"' || c == '\\' {
			needsEscape = true
			break
		}
	}
	if !needsEscape {
		dst = appendJSONBHeader(dst, jsonbText, len(s))
		return append(dst, s...)
	}
	var sb strings.Builder
	writeJSONEscapedBody(&sb, s)
	esc := sb.String()
	dst = appendJSONBHeader(dst, jsonbTextJ, len(esc))
	return append(dst, esc...)
}

func writeJSONEscapedBody(b *strings.Builder, s string) {
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if c < 0x20 {
				b.WriteString(fmt.Sprintf(`\u%04x`, c))
			} else {
				b.WriteByte(c)
			}
		}
	}
}

func unescapeJSONBStringPayload(elemType uint8, payload []byte) (string, error) {
	switch elemType {
	case jsonbText, jsonbTextRaw:
		return string(payload), nil
	case jsonbTextJ:
		if bytes.IndexByte(payload, '\\') < 0 {
			return string(payload), nil
		}
		return unescapeJSONBodyBytes(payload, false)
	case jsonbText5:
		if bytes.IndexByte(payload, '\\') < 0 {
			return string(payload), nil
		}
		return unescapeJSONBodyBytes(payload, true)
	default:
		return "", fmt.Errorf("%w: invalid JSONB string type %d", ErrTypeMismatch, elemType)
	}
}

func unescapeJSONBodyBytes(src []byte, allowJSON5 bool) (string, error) {
	var sb strings.Builder
	sb.Grow(len(src))
	i := 0
	for i < len(src) {
		c := src[i]
		if c != '\\' {
			sb.WriteByte(c)
			i++
			continue
		}
		i++
		if i >= len(src) {
			return "", fmt.Errorf("%w: truncated JSONB string escape", ErrTypeMismatch)
		}
		esc := src[i]
		i++
		switch esc {
		case '"', '\\', '/':
			sb.WriteByte(esc)
		case '\'':
			if !allowJSON5 {
				return "", fmt.Errorf("%w: invalid JSON escape", ErrTypeMismatch)
			}
			sb.WriteByte('\'')
		case 'b':
			sb.WriteByte('\b')
		case 'f':
			sb.WriteByte('\f')
		case 'n':
			sb.WriteByte('\n')
		case 'r':
			sb.WriteByte('\r')
		case 't':
			sb.WriteByte('\t')
		case 'v':
			if !allowJSON5 {
				return "", fmt.Errorf("%w: invalid JSON escape", ErrTypeMismatch)
			}
			sb.WriteByte('\v')
		case '0':
			if !allowJSON5 {
				return "", fmt.Errorf("%w: invalid JSON escape", ErrTypeMismatch)
			}
			sb.WriteByte(0)
		case '\n':
			if !allowJSON5 {
				return "", fmt.Errorf("%w: invalid JSON escape", ErrTypeMismatch)
			}
		case '\r':
			if !allowJSON5 {
				return "", fmt.Errorf("%w: invalid JSON escape", ErrTypeMismatch)
			}
			if i < len(src) && src[i] == '\n' {
				i++
			}
		case 'x':
			if !allowJSON5 || i+2 > len(src) {
				return "", fmt.Errorf("%w: invalid JSON hex escape", ErrTypeMismatch)
			}
			v, err := strconv.ParseUint(string(src[i:i+2]), 16, 8)
			if err != nil {
				return "", fmt.Errorf("%w: invalid JSON hex escape", ErrTypeMismatch)
			}
			sb.WriteRune(rune(v))
			i += 2
		case 'u':
			if i+4 > len(src) {
				return "", fmt.Errorf("%w: invalid JSON unicode escape", ErrTypeMismatch)
			}
			u1, err := strconv.ParseUint(string(src[i:i+4]), 16, 16)
			if err != nil {
				return "", fmt.Errorf("%w: invalid JSON unicode escape", ErrTypeMismatch)
			}
			i += 4
			r := rune(u1)
			if utf16.IsSurrogate(r) && i+6 <= len(src) && src[i] == '\\' && src[i+1] == 'u' {
				if u2, err2 := strconv.ParseUint(string(src[i+2:i+6]), 16, 16); err2 == nil {
					comb := utf16.DecodeRune(r, rune(u2))
					if comb != utf8.RuneError {
						r = comb
						i += 6
					}
				}
			}
			sb.WriteRune(r)
		default:
			if allowJSON5 {
				sb.WriteByte(esc)
			} else {
				return "", fmt.Errorf("%w: invalid JSON escape", ErrTypeMismatch)
			}
		}
	}
	return sb.String(), nil
}

func parseJSONBIntPayload(elemType uint8, payload []byte) (int64, float64, bool, error) {
	s := strings.TrimSpace(string(payload))
	if s == "" {
		return 0, 0, false, fmt.Errorf("%w: empty JSONB integer", ErrTypeMismatch)
	}
	base := 10
	if elemType == jsonbInt5 {
		if strings.HasPrefix(s, "+") {
			s = s[1:]
		}
		if strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X") || strings.HasPrefix(s, "-0x") || strings.HasPrefix(s, "-0X") {
			base = 0
		}
	}
	if iv, err := strconv.ParseInt(s, base, 64); err == nil {
		return iv, 0, true, nil
	}
	fv, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(fv) || math.IsInf(fv, 0) {
		return 0, 0, false, fmt.Errorf("%w: invalid JSONB integer %q", ErrTypeMismatch, s)
	}
	return 0, fv, false, nil
}

func parseJSONBFloatPayload(payload []byte) (float64, error) {
	s := strings.TrimSpace(string(payload))
	if strings.HasPrefix(s, "+") {
		s = s[1:]
	}
	if s == "" {
		return 0, fmt.Errorf("%w: empty JSONB float", ErrTypeMismatch)
	}
	fv, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(fv) || math.IsInf(fv, 0) {
		return 0, fmt.Errorf("%w: invalid JSONB float %q", ErrTypeMismatch, s)
	}
	return fv, nil
}

func writeJSONBElemAsText(sb *strings.Builder, elemType uint8, payload []byte, depth int) error {
	if depth > 512 {
		return fmt.Errorf("%w: JSONB nesting too deep", ErrTypeMismatch)
	}
	switch elemType {
	case jsonbNull:
		sb.WriteString("null")
		return nil
	case jsonbTrue:
		sb.WriteString("true")
		return nil
	case jsonbFalse:
		sb.WriteString("false")
		return nil
	case jsonbInt:
		if len(payload) == 0 {
			return fmt.Errorf("%w: empty JSONB INT", ErrTypeMismatch)
		}
		if _, _, _, err := parseJSONBIntPayload(jsonbInt, payload); err != nil {
			return err
		}
		sb.Write(payload)
		return nil
	case jsonbInt5:
		iv, fv, isInt, err := parseJSONBIntPayload(jsonbInt5, payload)
		if err != nil {
			return err
		}
		if isInt {
			sb.WriteString(strconv.FormatInt(iv, 10))
		} else {
			sb.WriteString(strconv.FormatFloat(fv, 'g', -1, 64))
		}
		return nil
	case jsonbFloat:
		fv, err := parseJSONBFloatPayload(payload)
		if err != nil {
			return err
		}
		_ = fv
		sb.Write(payload)
		return nil
	case jsonbFloat5:
		fv, err := parseJSONBFloatPayload(payload)
		if err != nil {
			return err
		}
		s := strconv.FormatFloat(fv, 'g', -1, 64)
		if !strings.ContainsAny(s, ".eE") {
			s += ".0"
		}
		sb.WriteString(s)
		return nil
	case jsonbText:
		for _, c := range payload {
			if c < 0x20 || c == '"' || c == '\\' {
				return fmt.Errorf("%w: invalid unescaped byte in JSONB TEXT", ErrTypeMismatch)
			}
		}
		sb.WriteByte('"')
		sb.Write(payload)
		sb.WriteByte('"')
		return nil
	case jsonbTextJ:
		if _, err := unescapeJSONBodyBytes(payload, false); err != nil {
			return err
		}
		sb.WriteByte('"')
		sb.Write(payload)
		sb.WriteByte('"')
		return nil
	case jsonbText5:
		unesc, err := unescapeJSONBodyBytes(payload, true)
		if err != nil {
			return err
		}
		writeJSONString(sb, unesc)
		return nil
	case jsonbTextRaw:
		writeJSONString(sb, string(payload))
		return nil
	case jsonbArray:
		sb.WriteByte('[')
		pos := 0
		first := true
		for pos < len(payload) {
			cHdr, cType, cLen, ok := readJSONBHeader(payload[pos:])
			if !ok {
				return fmt.Errorf("%w: malformed JSONB array child", ErrTypeMismatch)
			}
			if !first {
				sb.WriteByte(',')
			}
			first = false
			if err := writeJSONBElemAsText(sb, cType, payload[pos+cHdr:pos+cHdr+cLen], depth+1); err != nil {
				return err
			}
			pos += cHdr + cLen
		}
		sb.WriteByte(']')
		return nil
	case jsonbObject:
		sb.WriteByte('{')
		pos := 0
		first := true
		for pos < len(payload) {
			kHdr, kType, kLen, ok := readJSONBHeader(payload[pos:])
			if !ok || !isJSONBStringType(kType) {
				return fmt.Errorf("%w: malformed JSONB object key", ErrTypeMismatch)
			}
			valPos := pos + kHdr + kLen
			if valPos >= len(payload) {
				return fmt.Errorf("%w: truncated JSONB object value", ErrTypeMismatch)
			}
			vHdr, vType, vLen, ok := readJSONBHeader(payload[valPos:])
			if !ok {
				return fmt.Errorf("%w: malformed JSONB object value", ErrTypeMismatch)
			}
			if !first {
				sb.WriteByte(',')
			}
			first = false
			if err := writeJSONBElemAsText(sb, kType, payload[pos+kHdr:valPos], depth+1); err != nil {
				return err
			}
			sb.WriteByte(':')
			if err := writeJSONBElemAsText(sb, vType, payload[valPos+vHdr:valPos+vHdr+vLen], depth+1); err != nil {
				return err
			}
			pos = valPos + vHdr + vLen
		}
		sb.WriteByte('}')
		return nil
	default:
		return fmt.Errorf("%w: unknown JSONB type %d", ErrTypeMismatch, elemType)
	}
}

func validateJSONB(blob []byte, strict bool) bool {
	if len(blob) == 0 {
		return false
	}
	hdrLen, elemType, payloadLen, ok := readJSONBHeader(blob)
	if !ok || hdrLen+payloadLen != len(blob) {
		return false
	}
	return validateJSONBElem(blob, hdrLen, elemType, payloadLen, strict, 0)
}

func isCanonicalJSONBHeader(rawHdrByte uint8, payloadLen int) bool {
	sz := rawHdrByte >> 4
	switch {
	case payloadLen <= 11:
		return int(sz) == payloadLen
	case payloadLen <= 0xFF:
		return sz == 12
	case payloadLen <= 0xFFFF:
		return sz == 13
	case uint64(payloadLen) <= 0xFFFFFFFF:
		return sz == 14
	default:
		return sz == 15
	}
}

func validateJSONBElem(fullSlice []byte, hdrLen int, elemType uint8, payloadLen int, strict bool, depth int) bool {
	if depth > 512 {
		return false
	}
	if strict && !isCanonicalJSONBHeader(fullSlice[0], payloadLen) {
		return false
	}
	payload := fullSlice[hdrLen : hdrLen+payloadLen]
	switch elemType {
	case jsonbNull, jsonbTrue, jsonbFalse:
		return payloadLen == 0
	case jsonbInt:
		if payloadLen == 0 {
			return false
		}
		_, _, _, err := parseJSONBIntPayload(jsonbInt, payload)
		return err == nil
	case jsonbInt5:
		if payloadLen == 0 {
			return false
		}
		_, _, _, err := parseJSONBIntPayload(jsonbInt5, payload)
		return err == nil
	case jsonbFloat, jsonbFloat5:
		if payloadLen == 0 {
			return false
		}
		_, err := parseJSONBFloatPayload(payload)
		return err == nil
	case jsonbText:
		for _, c := range payload {
			if c < 0x20 || c == '"' || c == '\\' {
				return false
			}
		}
		return utf8.Valid(payload)
	case jsonbTextJ:
		_, err := unescapeJSONBodyBytes(payload, false)
		return err == nil
	case jsonbText5:
		_, err := unescapeJSONBodyBytes(payload, true)
		return err == nil
	case jsonbTextRaw:
		return true
	case jsonbArray:
		pos := 0
		for pos < len(payload) {
			cHdr, cType, cLen, ok := readJSONBHeader(payload[pos:])
			if !ok {
				return false
			}
			child := payload[pos : pos+cHdr+cLen]
			if !validateJSONBElem(child, cHdr, cType, cLen, strict, depth+1) {
				return false
			}
			pos += cHdr + cLen
		}
		return pos == len(payload)
	case jsonbObject:
		pos := 0
		for pos < len(payload) {
			kHdr, kType, kLen, ok := readJSONBHeader(payload[pos:])
			if !ok || !isJSONBStringType(kType) {
				return false
			}
			kSlice := payload[pos : pos+kHdr+kLen]
			if !validateJSONBElem(kSlice, kHdr, kType, kLen, strict, depth+1) {
				return false
			}
			valPos := pos + kHdr + kLen
			if valPos >= len(payload) {
				return false
			}
			vHdr, vType, vLen, ok := readJSONBHeader(payload[valPos:])
			if !ok {
				return false
			}
			vSlice := payload[valPos : valPos+vHdr+vLen]
			if !validateJSONBElem(vSlice, vHdr, vType, vLen, strict, depth+1) {
				return false
			}
			pos = valPos + vHdr + vLen
		}
		return pos == len(payload)
	default:
		return false
	}
}

// lookupJSONBPath navigates a binary JSONB document by jumping child element headers
// directly without parsing or allocating untouched sibling subtrees.
func lookupJSONBPath(blob []byte, steps []jsonPathStep) ([]byte, bool, error) {
	hdrLen, elemType, payloadLen, ok := readJSONBHeader(blob)
	if !ok || hdrLen+payloadLen != len(blob) {
		return nil, false, fmt.Errorf("%w: malformed JSONB", ErrTypeMismatch)
	}
	cur := blob
	curHdr := hdrLen
	curType := elemType
	curLen := payloadLen

	for _, st := range steps {
		payload := cur[curHdr : curHdr+curLen]
		switch st.kind {
		case jpObjectKey:
			if curType != jsonbObject {
				return nil, false, nil
			}
			pos := 0
			matched := false
			for pos < len(payload) {
				kHdr, kType, kLen, ok := readJSONBHeader(payload[pos:])
				if !ok || !isJSONBStringType(kType) {
					return nil, false, fmt.Errorf("%w: malformed JSONB object key", ErrTypeMismatch)
				}
				valPos := pos + kHdr + kLen
				if valPos >= len(payload) {
					return nil, false, fmt.Errorf("%w: malformed JSONB object", ErrTypeMismatch)
				}
				vHdr, vType, vLen, ok := readJSONBHeader(payload[valPos:])
				if !ok {
					return nil, false, fmt.Errorf("%w: malformed JSONB object value", ErrTypeMismatch)
				}
				keyBytes := payload[pos+kHdr : valPos]
				keyMatches := false
				if kType == jsonbText || kType == jsonbTextRaw {
					keyMatches = string(keyBytes) == st.key
				} else if bytes.IndexByte(keyBytes, '\\') < 0 {
					keyMatches = string(keyBytes) == st.key
				} else {
					ks, err := unescapeJSONBStringPayload(kType, keyBytes)
					if err != nil {
						return nil, false, err
					}
					keyMatches = ks == st.key
				}
				if keyMatches {
					cur = payload[valPos : valPos+vHdr+vLen]
					curHdr = vHdr
					curType = vType
					curLen = vLen
					matched = true
					break
				}
				pos = valPos + vHdr + vLen
			}
			if !matched {
				return nil, false, nil
			}

		case jpArrayIndex:
			if curType != jsonbArray || st.index < 0 {
				return nil, false, nil
			}
			pos := 0
			idx := 0
			matched := false
			for pos < len(payload) {
				cHdr, cType, cLen, ok := readJSONBHeader(payload[pos:])
				if !ok {
					return nil, false, fmt.Errorf("%w: malformed JSONB array", ErrTypeMismatch)
				}
				if idx == st.index {
					cur = payload[pos : pos+cHdr+cLen]
					curHdr = cHdr
					curType = cType
					curLen = cLen
					matched = true
					break
				}
				pos += cHdr + cLen
				idx++
			}
			if !matched {
				return nil, false, nil
			}

		case jpArrayFromEnd:
			if curType != jsonbArray || st.offsetFromEnd <= 0 {
				return nil, false, nil
			}
			var offsets []int
			pos := 0
			for pos < len(payload) {
				cHdr, _, cLen, ok := readJSONBHeader(payload[pos:])
				if !ok {
					return nil, false, fmt.Errorf("%w: malformed JSONB array", ErrTypeMismatch)
				}
				offsets = append(offsets, pos)
				pos += cHdr + cLen
			}
			targetIdx := len(offsets) - st.offsetFromEnd
			if targetIdx < 0 || targetIdx >= len(offsets) {
				return nil, false, nil
			}
			tPos := offsets[targetIdx]
			cHdr, cType, cLen, _ := readJSONBHeader(payload[tPos:])
			cur = payload[tPos : tPos+cHdr+cLen]
			curHdr = cHdr
			curType = cType
			curLen = cLen
		}
	}
	return cur, true, nil
}

func jsonbElemToSQLValue(elem []byte, containerAsJSONB bool) (Value, error) {
	hdrLen, elemType, payloadLen, ok := readJSONBHeader(elem)
	if !ok || hdrLen+payloadLen != len(elem) {
		return Value{}, fmt.Errorf("%w: malformed JSONB", ErrTypeMismatch)
	}
	payload := elem[hdrLen : hdrLen+payloadLen]
	switch elemType {
	case jsonbNull:
		return NullValue(), nil
	case jsonbTrue:
		return IntValue(1), nil
	case jsonbFalse:
		return IntValue(0), nil
	case jsonbInt, jsonbInt5:
		iv, fv, isInt, err := parseJSONBIntPayload(elemType, payload)
		if err != nil {
			return Value{}, err
		}
		if isInt {
			return IntValue(iv), nil
		}
		return FloatValue(fv), nil
	case jsonbFloat, jsonbFloat5:
		fv, err := parseJSONBFloatPayload(payload)
		if err != nil {
			return Value{}, err
		}
		return FloatValue(fv), nil
	case jsonbText, jsonbTextJ, jsonbText5, jsonbTextRaw:
		s, err := unescapeJSONBStringPayload(elemType, payload)
		if err != nil {
			return Value{}, err
		}
		return TextValue(s), nil
	case jsonbArray, jsonbObject:
		if containerAsJSONB {
			return JSONBBlobValue(elem), nil
		}
		txt, err := DecodeJSONB(elem)
		if err != nil {
			return Value{}, err
		}
		return jsonTextValue(txt), nil
	default:
		return Value{}, fmt.Errorf("%w: malformed JSONB", ErrTypeMismatch)
	}
}

func jsonbTypeString(elemType uint8) string {
	switch elemType {
	case jsonbNull:
		return "null"
	case jsonbTrue:
		return "true"
	case jsonbFalse:
		return "false"
	case jsonbInt, jsonbInt5:
		return "integer"
	case jsonbFloat, jsonbFloat5:
		return "real"
	case jsonbText, jsonbTextJ, jsonbText5, jsonbTextRaw:
		return "text"
	case jsonbArray:
		return "array"
	case jsonbObject:
		return "object"
	default:
		return "null"
	}
}

func decodeJSONBNode(blob []byte) (*jsonNode, error) {
	hdrLen, elemType, payloadLen, ok := readJSONBHeader(blob)
	if !ok || hdrLen+payloadLen != len(blob) {
		return nil, fmt.Errorf("%w: malformed JSONB", ErrTypeMismatch)
	}
	return decodeJSONBElemNode(elemType, blob[hdrLen:hdrLen+payloadLen], 0)
}

func decodeJSONBElemNode(elemType uint8, payload []byte, depth int) (*jsonNode, error) {
	if depth > 512 {
		return nil, fmt.Errorf("%w: JSONB nesting too deep", ErrTypeMismatch)
	}
	switch elemType {
	case jsonbNull:
		return &jsonNode{kind: jnNull}, nil
	case jsonbTrue:
		return &jsonNode{kind: jnBool, bval: true}, nil
	case jsonbFalse:
		return &jsonNode{kind: jnBool, bval: false}, nil
	case jsonbInt, jsonbInt5:
		iv, fv, isInt, err := parseJSONBIntPayload(elemType, payload)
		if err != nil {
			return nil, err
		}
		if isInt {
			return &jsonNode{kind: jnInt, i64: iv}, nil
		}
		return &jsonNode{kind: jnFloat, f64: fv}, nil
	case jsonbFloat, jsonbFloat5:
		fv, err := parseJSONBFloatPayload(payload)
		if err != nil {
			return nil, err
		}
		return &jsonNode{kind: jnFloat, f64: fv}, nil
	case jsonbText, jsonbTextJ, jsonbText5, jsonbTextRaw:
		s, err := unescapeJSONBStringPayload(elemType, payload)
		if err != nil {
			return nil, err
		}
		return &jsonNode{kind: jnString, sval: s}, nil
	case jsonbArray:
		var arr []*jsonNode
		pos := 0
		for pos < len(payload) {
			cHdr, cType, cLen, ok := readJSONBHeader(payload[pos:])
			if !ok {
				return nil, fmt.Errorf("%w: malformed JSONB array", ErrTypeMismatch)
			}
			child, err := decodeJSONBElemNode(cType, payload[pos+cHdr:pos+cHdr+cLen], depth+1)
			if err != nil {
				return nil, err
			}
			arr = append(arr, child)
			pos += cHdr + cLen
		}
		return &jsonNode{kind: jnArray, arr: arr}, nil
	case jsonbObject:
		var obj []jsonObjMember
		pos := 0
		for pos < len(payload) {
			kHdr, kType, kLen, ok := readJSONBHeader(payload[pos:])
			if !ok || !isJSONBStringType(kType) {
				return nil, fmt.Errorf("%w: malformed JSONB object key", ErrTypeMismatch)
			}
			ks, err := unescapeJSONBStringPayload(kType, payload[pos+kHdr:pos+kHdr+kLen])
			if err != nil {
				return nil, err
			}
			valPos := pos + kHdr + kLen
			if valPos >= len(payload) {
				return nil, fmt.Errorf("%w: malformed JSONB object", ErrTypeMismatch)
			}
			vHdr, vType, vLen, ok := readJSONBHeader(payload[valPos:])
			if !ok {
				return nil, fmt.Errorf("%w: malformed JSONB object value", ErrTypeMismatch)
			}
			vn, err := decodeJSONBElemNode(vType, payload[valPos+vHdr:valPos+vHdr+vLen], depth+1)
			if err != nil {
				return nil, err
			}
			obj = append(obj, jsonObjMember{key: ks, val: vn})
			pos = valPos + vHdr + vLen
		}
		return &jsonNode{kind: jnObject, obj: obj}, nil
	default:
		return nil, fmt.Errorf("%w: malformed JSONB", ErrTypeMismatch)
	}
}

func encodeJSONNodeToJSONB(dst []byte, n *jsonNode) []byte {
	if n == nil {
		return appendJSONBHeader(dst, jsonbNull, 0)
	}
	switch n.kind {
	case jnNull:
		return appendJSONBHeader(dst, jsonbNull, 0)
	case jnBool:
		if n.bval {
			return appendJSONBHeader(dst, jsonbTrue, 0)
		}
		return appendJSONBHeader(dst, jsonbFalse, 0)
	case jnInt:
		s := strconv.FormatInt(n.i64, 10)
		dst = appendJSONBHeader(dst, jsonbInt, len(s))
		return append(dst, s...)
	case jnFloat:
		if math.IsNaN(n.f64) || math.IsInf(n.f64, 0) {
			return appendJSONBHeader(dst, jsonbNull, 0)
		}
		s := strconv.FormatFloat(n.f64, 'g', -1, 64)
		if !strings.ContainsAny(s, ".eE") {
			s += ".0"
		}
		dst = appendJSONBHeader(dst, jsonbFloat, len(s))
		return append(dst, s...)
	case jnString:
		return encodeRawStringToJSONB(dst, n.sval)
	case jnArray:
		var child []byte
		for _, el := range n.arr {
			child = encodeJSONNodeToJSONB(child, el)
		}
		dst = appendJSONBHeader(dst, jsonbArray, len(child))
		return append(dst, child...)
	case jnObject:
		var child []byte
		for _, m := range n.obj {
			child = encodeRawStringToJSONB(child, m.key)
			child = encodeJSONNodeToJSONB(child, m.val)
		}
		dst = appendJSONBHeader(dst, jsonbObject, len(child))
		return append(dst, child...)
	default:
		return appendJSONBHeader(dst, jsonbNull, 0)
	}
}

func appendSQLValueAsJSONB(dst []byte, v Value) ([]byte, error) {
	switch v.Kind() {
	case KindNull:
		return appendJSONBHeader(dst, jsonbNull, 0), nil
	case KindInt64:
		s := strconv.FormatInt(v.Int64(), 10)
		dst = appendJSONBHeader(dst, jsonbInt, len(s))
		return append(dst, s...), nil
	case KindFloat64:
		f := v.Float64()
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return appendJSONBHeader(dst, jsonbNull, 0), nil
		}
		s := strconv.FormatFloat(f, 'g', -1, 64)
		if !strings.ContainsAny(s, ".eE") {
			s += ".0"
		}
		dst = appendJSONBHeader(dst, jsonbFloat, len(s))
		return append(dst, s...), nil
	case KindText:
		if v.isJSON {
			enc, err := EncodeJSONB([]byte(v.Text()))
			if err == nil {
				return append(dst, enc...), nil
			}
		}
		return encodeRawStringToJSONB(dst, v.Text()), nil
	case KindBlob:
		if validateJSONB(v.blob, false) {
			return append(dst, v.blob...), nil
		}
		return nil, fmt.Errorf("%w: JSON cannot hold BLOB values", ErrTypeMismatch)
	default:
		return appendJSONBHeader(dst, jsonbNull, 0), nil
	}
}

func parseAnyJSONInputToNode(v Value) (*jsonNode, error) {
	switch v.Kind() {
	case KindText:
		return parseJSONNode(v.Text())
	case KindBlob:
		return decodeJSONBNode(v.blob)
	case KindInt64, KindFloat64:
		return parseJSONNode(v.AsString())
	default:
		return nil, fmt.Errorf("%w: malformed JSON", ErrTypeMismatch)
	}
}

// applyJSONMergePatch implements RFC 7396 JSON Merge Patch for json_patch() and jsonb_patch().
func applyJSONMergePatch(target, patch *jsonNode) *jsonNode {
	if patch == nil || patch.kind != jnObject {
		return cloneJSONNode(patch)
	}
	var baseObj []jsonObjMember
	if target != nil && target.kind == jnObject {
		baseObj = make([]jsonObjMember, len(target.obj))
		for i, m := range target.obj {
			baseObj[i] = jsonObjMember{key: m.key, val: cloneJSONNode(m.val)}
		}
	}
	for _, pm := range patch.obj {
		foundIdx := -1
		for i := range baseObj {
			if baseObj[i].key == pm.key {
				foundIdx = i
				break
			}
		}
		if pm.val == nil || pm.val.kind == jnNull {
			if foundIdx >= 0 {
				baseObj = append(baseObj[:foundIdx], baseObj[foundIdx+1:]...)
			}
			continue
		}
		if foundIdx >= 0 {
			baseObj[foundIdx].val = applyJSONMergePatch(baseObj[foundIdx].val, pm.val)
		} else {
			baseObj = append(baseObj, jsonObjMember{
				key: pm.key,
				val: applyJSONMergePatch(nil, pm.val),
			})
		}
	}
	return &jsonNode{kind: jnObject, obj: baseObj}
}

// isValidJSON5 validates JSON5 text (supporting // and /* */ comments, trailing commas,
// single-quoted strings, unquoted identifier keys, hex ints, leading/trailing decimal points, and +numbers).
func isValidJSON5(s string) bool {
	sc := &json5Validator{src: s}
	sc.skipWSAndComments()
	if sc.err || sc.pos >= len(sc.src) {
		return false
	}
	if !sc.parseVal(0) {
		return false
	}
	sc.skipWSAndComments()
	return !sc.err && sc.pos == len(sc.src)
}

type json5Validator struct {
	src string
	pos int
	err bool
}

func (v *json5Validator) skipWSAndComments() {
	for v.pos < len(v.src) {
		c := v.src[v.pos]
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '\v' || c == '\f' {
			v.pos++
			continue
		}
		if c == '/' && v.pos+1 < len(v.src) {
			if v.src[v.pos+1] == '/' {
				v.pos += 2
				for v.pos < len(v.src) && v.src[v.pos] != '\n' && v.src[v.pos] != '\r' {
					v.pos++
				}
				continue
			}
			if v.src[v.pos+1] == '*' {
				v.pos += 2
				closed := false
				for v.pos+1 < len(v.src) {
					if v.src[v.pos] == '*' && v.src[v.pos+1] == '/' {
						v.pos += 2
						closed = true
						break
					}
					v.pos++
				}
				if !closed {
					v.err = true
					return
				}
				continue
			}
		}
		return
	}
}

func (v *json5Validator) parseVal(depth int) bool {
	if depth > 512 {
		return false
	}
	v.skipWSAndComments()
	if v.err || v.pos >= len(v.src) {
		return false
	}
	c := v.src[v.pos]
	switch c {
	case 'n':
		if strings.HasPrefix(v.src[v.pos:], "null") {
			v.pos += 4
			return true
		}
		return false
	case 't':
		if strings.HasPrefix(v.src[v.pos:], "true") {
			v.pos += 4
			return true
		}
		return false
	case 'f':
		if strings.HasPrefix(v.src[v.pos:], "false") {
			v.pos += 5
			return true
		}
		return false
	case '"', '\'':
		return v.parseQuote(c)
	case '[':
		v.pos++
		for {
			v.skipWSAndComments()
			if v.err || v.pos >= len(v.src) {
				return false
			}
			if v.src[v.pos] == ']' {
				v.pos++
				return true
			}
			if !v.parseVal(depth + 1) {
				return false
			}
			v.skipWSAndComments()
			if v.err || v.pos >= len(v.src) {
				return false
			}
			if v.src[v.pos] == ',' {
				v.pos++
				continue
			}
			if v.src[v.pos] == ']' {
				v.pos++
				return true
			}
			return false
		}
	case '{':
		v.pos++
		for {
			v.skipWSAndComments()
			if v.err || v.pos >= len(v.src) {
				return false
			}
			if v.src[v.pos] == '}' {
				v.pos++
				return true
			}
			kc := v.src[v.pos]
			if kc == '"' || kc == '\'' {
				if !v.parseQuote(kc) {
					return false
				}
			} else if (kc >= 'a' && kc <= 'z') || (kc >= 'A' && kc <= 'Z') || kc == '_' || kc == '$' {
				v.pos++
				for v.pos < len(v.src) {
					ch := v.src[v.pos]
					if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' || ch == '$' {
						v.pos++
					} else {
						break
					}
				}
			} else {
				return false
			}
			v.skipWSAndComments()
			if v.err || v.pos >= len(v.src) || v.src[v.pos] != ':' {
				return false
			}
			v.pos++
			if !v.parseVal(depth + 1) {
				return false
			}
			v.skipWSAndComments()
			if v.err || v.pos >= len(v.src) {
				return false
			}
			if v.src[v.pos] == ',' {
				v.pos++
				continue
			}
			if v.src[v.pos] == '}' {
				v.pos++
				return true
			}
			return false
		}
	default:
		return v.parseNum()
	}
}

func (v *json5Validator) parseQuote(q byte) bool {
	v.pos++
	for v.pos < len(v.src) {
		c := v.src[v.pos]
		if c == q {
			v.pos++
			return true
		}
		if c == '\n' || c == '\r' || c < 0x20 && c != '\t' {
			return false
		}
		if c == '\\' {
			v.pos++
			if v.pos >= len(v.src) {
				return false
			}
			if v.src[v.pos] == '\r' && v.pos+1 < len(v.src) && v.src[v.pos+1] == '\n' {
				v.pos += 2
				continue
			}
		}
		v.pos++
	}
	return false
}

func (v *json5Validator) parseNum() bool {
	start := v.pos
	if v.src[v.pos] == '+' || v.src[v.pos] == '-' {
		v.pos++
		if v.pos >= len(v.src) {
			return false
		}
	}
	if strings.HasPrefix(v.src[v.pos:], "0x") || strings.HasPrefix(v.src[v.pos:], "0X") {
		v.pos += 2
		digits := 0
		for v.pos < len(v.src) && isJSONHexByte(v.src[v.pos]) {
			v.pos++
			digits++
		}
		return digits > 0
	}
	hasDigits := false
	for v.pos < len(v.src) && v.src[v.pos] >= '0' && v.src[v.pos] <= '9' {
		v.pos++
		hasDigits = true
	}
	if v.pos < len(v.src) && v.src[v.pos] == '.' {
		v.pos++
		for v.pos < len(v.src) && v.src[v.pos] >= '0' && v.src[v.pos] <= '9' {
			v.pos++
			hasDigits = true
		}
	}
	if !hasDigits {
		v.pos = start
		return false
	}
	if v.pos < len(v.src) && (v.src[v.pos] == 'e' || v.src[v.pos] == 'E') {
		v.pos++
		if v.pos < len(v.src) && (v.src[v.pos] == '+' || v.src[v.pos] == '-') {
			v.pos++
		}
		expDigits := 0
		for v.pos < len(v.src) && v.src[v.pos] >= '0' && v.src[v.pos] <= '9' {
			v.pos++
			expDigits++
		}
		if expDigits == 0 {
			return false
		}
	}
	return true
}

func evalJSONValidWithFlags(ec *evalContext, fc *FuncCallExpr) (Value, error) {
	if len(fc.Args) < 1 || len(fc.Args) > 2 {
		return Value{}, fmt.Errorf("%w: json_valid() expects 1 or 2 arguments", ErrSyntax)
	}
	v, err := evalExpr(ec, fc.Args[0])
	if err != nil {
		return Value{}, err
	}
	if v.IsNull() {
		return NullValue(), nil
	}
	flags := int64(1)
	if len(fc.Args) == 2 {
		fv, err := evalExpr(ec, fc.Args[1])
		if err != nil {
			return Value{}, err
		}
		if fv.IsNull() {
			return NullValue(), nil
		}
		flags = toNumericValue(fv).Int64()
		if flags < 1 || flags > 15 {
			return Value{}, fmt.Errorf("%w: json_valid() flags must be between 1 and 15", ErrSyntax)
		}
	}

	switch v.Kind() {
	case KindText:
		txt := v.Text()
		if (flags & 0x01) != 0 {
			if _, err := EncodeJSONB([]byte(txt)); err == nil {
				return IntValue(1), nil
			}
		}
		if (flags & 0x02) != 0 {
			if isValidJSON5(txt) {
				return IntValue(1), nil
			}
		}
		return IntValue(0), nil

	case KindBlob:
		if (flags & 0x04) != 0 {
			if validateJSONB(v.blob, false) {
				return IntValue(1), nil
			}
		}
		if (flags & 0x08) != 0 {
			if validateJSONB(v.blob, true) {
				return IntValue(1), nil
			}
		}
		return IntValue(0), nil

	default:
		return IntValue(0), nil
	}
}

func evalJSONBScalarFunc(ec *evalContext, fc *FuncCallExpr) (Value, error) {
	switch fc.Name {
	case "JSONB":
		if len(fc.Args) != 1 {
			return Value{}, fmt.Errorf("%w: jsonb() expects 1 argument", ErrSyntax)
		}
		v, err := evalExpr(ec, fc.Args[0])
		if err != nil {
			return Value{}, err
		}
		if v.IsNull() {
			return NullValue(), nil
		}
		if v.Kind() == KindBlob {
			if !validateJSONB(v.blob, false) {
				return Value{}, fmt.Errorf("%w: malformed JSONB", ErrTypeMismatch)
			}
			return JSONBBlobValue(v.blob), nil
		}
		if v.Kind() != KindText {
			enc, err := EncodeJSONB([]byte(v.AsString()))
			if err != nil {
				return Value{}, err
			}
			return jsonbBlobValueNoCopy(enc), nil
		}
		enc, err := EncodeJSONB([]byte(v.Text()))
		if err != nil {
			return Value{}, err
		}
		return jsonbBlobValueNoCopy(enc), nil

	case "JSONB_ARRAY":
		var payload []byte
		for _, a := range fc.Args {
			v, err := evalExpr(ec, a)
			if err != nil {
				return Value{}, err
			}
			payload, err = appendSQLValueAsJSONB(payload, v)
			if err != nil {
				return Value{}, err
			}
		}
		out := appendJSONBHeader(make([]byte, 0, 9+len(payload)), jsonbArray, len(payload))
		out = append(out, payload...)
		return jsonbBlobValueNoCopy(out), nil

	case "JSONB_OBJECT":
		if len(fc.Args)%2 != 0 {
			return Value{}, fmt.Errorf("%w: jsonb_object() requires an even number of arguments", ErrSyntax)
		}
		var payload []byte
		for i := 0; i < len(fc.Args); i += 2 {
			kv, err := evalExpr(ec, fc.Args[i])
			if err != nil {
				return Value{}, err
			}
			if kv.IsNull() || kv.Kind() == KindBlob {
				return Value{}, fmt.Errorf("%w: jsonb_object() labels must be TEXT", ErrTypeMismatch)
			}
			vv, err := evalExpr(ec, fc.Args[i+1])
			if err != nil {
				return Value{}, err
			}
			payload = encodeRawStringToJSONB(payload, kv.AsString())
			payload, err = appendSQLValueAsJSONB(payload, vv)
			if err != nil {
				return Value{}, err
			}
		}
		out := appendJSONBHeader(make([]byte, 0, 9+len(payload)), jsonbObject, len(payload))
		out = append(out, payload...)
		return jsonbBlobValueNoCopy(out), nil

	case "JSONB_EXTRACT":
		if len(fc.Args) < 2 {
			return Value{}, fmt.Errorf("%w: jsonb_extract() requires at least 2 arguments", ErrSyntax)
		}
		v, err := evalExpr(ec, fc.Args[0])
		if err != nil {
			return Value{}, err
		}
		if v.IsNull() {
			return NullValue(), nil
		}
		var docBlob []byte
		switch v.Kind() {
		case KindBlob:
			docBlob = v.blob
		case KindText:
			docBlob, err = EncodeJSONB([]byte(v.Text()))
			if err != nil {
				return Value{}, err
			}
		default:
			return Value{}, fmt.Errorf("%w: malformed JSON", ErrTypeMismatch)
		}
		if len(fc.Args) == 2 {
			pv, err := evalExpr(ec, fc.Args[1])
			if err != nil {
				return Value{}, err
			}
			if pv.IsNull() {
				return NullValue(), nil
			}
			steps, err := parseJSONPath(pv.AsString())
			if err != nil {
				return Value{}, err
			}
			elem, found, err := lookupJSONBPath(docBlob, steps)
			if err != nil {
				return Value{}, err
			}
			if !found {
				return NullValue(), nil
			}
			return jsonbElemToSQLValue(elem, true)
		}
		var arrPayload []byte
		for _, pa := range fc.Args[1:] {
			pv, err := evalExpr(ec, pa)
			if err != nil {
				return Value{}, err
			}
			if pv.IsNull() {
				return NullValue(), nil
			}
			steps, err := parseJSONPath(pv.AsString())
			if err != nil {
				return Value{}, err
			}
			elem, found, err := lookupJSONBPath(docBlob, steps)
			if err != nil {
				return Value{}, err
			}
			if !found {
				arrPayload = appendJSONBHeader(arrPayload, jsonbNull, 0)
			} else {
				arrPayload = append(arrPayload, elem...)
			}
		}
		out := appendJSONBHeader(make([]byte, 0, 9+len(arrPayload)), jsonbArray, len(arrPayload))
		out = append(out, arrPayload...)
		return jsonbBlobValueNoCopy(out), nil

	case "JSONB_SET", "JSONB_INSERT", "JSONB_REPLACE":
		if len(fc.Args) < 1 || (len(fc.Args)-1)%2 != 0 {
			return Value{}, fmt.Errorf("%w: %s() requires a JSON document followed by path/value pairs", ErrSyntax, strings.ToLower(fc.Name))
		}
		v, err := evalExpr(ec, fc.Args[0])
		if err != nil {
			return Value{}, err
		}
		if v.IsNull() {
			return NullValue(), nil
		}
		root, err := parseAnyJSONInputToNode(v)
		if err != nil {
			return Value{}, err
		}
		mode := jMutSet
		if fc.Name == "JSONB_INSERT" {
			mode = jMutInsert
		} else if fc.Name == "JSONB_REPLACE" {
			mode = jMutReplace
		}
		for i := 1; i < len(fc.Args); i += 2 {
			pv, err := evalExpr(ec, fc.Args[i])
			if err != nil {
				return Value{}, err
			}
			if pv.IsNull() {
				return Value{}, fmt.Errorf("%w: JSON path cannot be NULL", ErrSyntax)
			}
			steps, err := parseJSONPath(pv.AsString())
			if err != nil {
				return Value{}, err
			}
			vv, err := evalExpr(ec, fc.Args[i+1])
			if err != nil {
				return Value{}, err
			}
			jn, err := valueToJSONNode(vv)
			if err != nil {
				return Value{}, err
			}
			root = mutateJSONPath(root, steps, jn, mode)
		}
		return jsonbBlobValueNoCopy(encodeJSONNodeToJSONB(nil, root)), nil

	case "JSONB_REMOVE":
		if len(fc.Args) < 1 {
			return Value{}, fmt.Errorf("%w: jsonb_remove() requires at least 1 argument", ErrSyntax)
		}
		v, err := evalExpr(ec, fc.Args[0])
		if err != nil {
			return Value{}, err
		}
		if v.IsNull() {
			return NullValue(), nil
		}
		root, err := parseAnyJSONInputToNode(v)
		if err != nil {
			return Value{}, err
		}
		for i := 1; i < len(fc.Args); i++ {
			pv, err := evalExpr(ec, fc.Args[i])
			if err != nil {
				return Value{}, err
			}
			if pv.IsNull() {
				return Value{}, fmt.Errorf("%w: JSON path cannot be NULL", ErrSyntax)
			}
			steps, err := parseJSONPath(pv.AsString())
			if err != nil {
				return Value{}, err
			}
			var removedRoot bool
			root, removedRoot = removeJSONPath(root, steps)
			if removedRoot {
				return NullValue(), nil
			}
		}
		return jsonbBlobValueNoCopy(encodeJSONNodeToJSONB(nil, root)), nil

	case "JSONB_PATCH", "JSON_PATCH":
		if len(fc.Args) != 2 {
			return Value{}, fmt.Errorf("%w: %s() expects 2 arguments", ErrSyntax, strings.ToLower(fc.Name))
		}
		tv, err := evalExpr(ec, fc.Args[0])
		if err != nil {
			return Value{}, err
		}
		if tv.IsNull() {
			return NullValue(), nil
		}
		pv, err := evalExpr(ec, fc.Args[1])
		if err != nil {
			return Value{}, err
		}
		if pv.IsNull() {
			return NullValue(), nil
		}
		targetNode, err := parseAnyJSONInputToNode(tv)
		if err != nil {
			return Value{}, err
		}
		patchNode, err := parseAnyJSONInputToNode(pv)
		if err != nil {
			return Value{}, err
		}
		merged := applyJSONMergePatch(targetNode, patchNode)
		if fc.Name == "JSON_PATCH" {
			return jsonTextValue(marshalJSONNode(merged)), nil
		}
		return jsonbBlobValueNoCopy(encodeJSONNodeToJSONB(nil, merged)), nil
	}
	return Value{}, fmt.Errorf("%w: unknown JSONB function %s", ErrSyntax, fc.Name)
}

func evalJSONArrowBlob(blob []byte, rv Value, asSQL bool) (Value, error) {
	var steps []jsonPathStep
	var err error
	switch rv.Kind() {
	case KindInt64:
		iv := int(rv.Int64())
		if iv < 0 {
			steps = []jsonPathStep{{kind: jpArrayFromEnd, offsetFromEnd: -iv}}
		} else {
			steps = []jsonPathStep{{kind: jpArrayIndex, index: iv}}
		}
	default:
		rhs := rv.AsString()
		if strings.HasPrefix(rhs, "$") {
			steps, err = parseJSONPath(rhs)
			if err != nil {
				return Value{}, err
			}
		} else {
			steps = []jsonPathStep{{kind: jpObjectKey, key: rhs}}
		}
	}
	elem, found, err := lookupJSONBPath(blob, steps)
	if err != nil {
		return Value{}, err
	}
	if !found {
		return NullValue(), nil
	}
	if asSQL {
		return jsonbElemToSQLValue(elem, false)
	}
	txt, err := DecodeJSONB(elem)
	if err != nil {
		return Value{}, err
	}
	return jsonTextValue(txt), nil
}

// ============================================================================
// 2. Incremental Auto-Vacuum, Pointer-Map, sqlite_dbpage & Page Checksums
// ============================================================================

const (
	ptrmapRootPage  uint8 = 1
	ptrmapFreePage  uint8 = 2
	ptrmapOverflow1 uint8 = 3
	ptrmapOverflow2 uint8 = 4
	ptrmapBTree     uint8 = 5
)

type ptrmapEntry struct {
	typ    uint8
	parent uint32
}

func (p *pager) ptrmapGroupSize() uint32 {
	usable := p.usableSize()
	if usable < 5 {
		return 2
	}
	return uint32(usable/5 + 1)
}

func (p *pager) isPtrmapPage(pgno uint32) bool {
	if pgno < 2 || p.currentHeader().LargestRootPage == 0 {
		return false
	}
	g := p.ptrmapGroupSize()
	return (pgno-2)%g == 0
}

func (p *pager) isPtrmapPageWithMode(pgno uint32, avEnabled bool) bool {
	if !avEnabled || pgno < 2 {
		return false
	}
	g := p.ptrmapGroupSize()
	return (pgno-2)%g == 0
}

func (p *pager) ptrmapLocation(pgno uint32) (mapPg uint32, byteOffset int, ok bool) {
	if pgno < 3 {
		return 0, 0, false
	}
	g := p.ptrmapGroupSize()
	rem := (pgno - 2) % g
	if rem == 0 {
		return 0, 0, false
	}
	mapPg = pgno - rem
	byteOffset = int(rem-1) * 5
	return mapPg, byteOffset, true
}

func (p *pager) readPtrmapEntry(pgno uint32) (ptrmapEntry, error) {
	mapPg, off, ok := p.ptrmapLocation(pgno)
	if !ok {
		return ptrmapEntry{}, fmt.Errorf("sqlite: page %d has no ptrmap entry", pgno)
	}
	buf, err := p.readPage(mapPg)
	if err != nil {
		return ptrmapEntry{}, err
	}
	if off+5 > len(buf) {
		return ptrmapEntry{}, fmt.Errorf("%w: ptrmap offset %d out of bounds on page %d", ErrCorruptPage, off, mapPg)
	}
	return ptrmapEntry{
		typ:    buf[off],
		parent: binary.BigEndian.Uint32(buf[off+1 : off+5]),
	}, nil
}

// buildAuthoritativePtrmap computes exact 5-byte [type, parent] entries for all pages 1..totalPages
// by traversing sqlite_schema, all live table/index B-Trees, overflow chains, and the freelist.
func (p *pager) buildAuthoritativePtrmap() ([]ptrmapEntry, []uint32, uint32, error) {
	totalPages := p.currentPageCount()
	hdr := p.currentHeader()
	entries := make([]ptrmapEntry, totalPages+1)

	markOvf := func(firstOvf uint32, cellPg uint32) error {
		cur := firstOvf
		parent := cellPg
		typ := ptrmapOverflow1
		steps := uint32(0)
		for cur != 0 {
			if cur > totalPages || steps > totalPages {
				return fmt.Errorf("%w: overflow page %d out of range", ErrCorruptPage, cur)
			}
			entries[cur] = ptrmapEntry{typ: typ, parent: parent}
			pg, err := p.readPage(cur)
			if err != nil {
				return err
			}
			next := binary.BigEndian.Uint32(pg[0:4])
			parent = cur
			cur = next
			typ = ptrmapOverflow2
			steps++
		}
		return nil
	}

	var walkTree func(pgno uint32, parentPg uint32, isRoot bool) error
	walkTree = func(pgno uint32, parentPg uint32, isRoot bool) error {
		if pgno == 0 || pgno > totalPages {
			return fmt.Errorf("%w: btree page %d out of range (1..%d)", ErrCorruptPage, pgno, totalPages)
		}
		if pgno > 1 {
			if isRoot {
				entries[pgno] = ptrmapEntry{typ: ptrmapRootPage, parent: 0}
			} else {
				entries[pgno] = ptrmapEntry{typ: ptrmapBTree, parent: parentPg}
			}
		}
		pg, err := p.parseBTreePage(pgno, false)
		if err != nil {
			return err
		}
		switch pg.pageType {
		case PageTypeLeafTable:
			for _, c := range pg.tableLeaf {
				if c.overflowPage != 0 {
					if err := markOvf(c.overflowPage, pgno); err != nil {
						return err
					}
				}
			}
		case PageTypeInteriorTable:
			for _, c := range pg.tableInterior {
				if err := walkTree(c.leftChild, pgno, false); err != nil {
					return err
				}
			}
			if err := walkTree(pg.rightChild, pgno, false); err != nil {
				return err
			}
		case PageTypeLeafIndex:
			for _, ic := range pg.indexLeaf {
				if ic.overflowPage != 0 {
					if err := markOvf(ic.overflowPage, pgno); err != nil {
						return err
					}
				}
			}
		case PageTypeInteriorIndex:
			for _, ic := range pg.indexInterior {
				if err := walkTree(ic.leftChild, pgno, false); err != nil {
					return err
				}
				if ic.entry.overflowPage != 0 {
					if err := markOvf(ic.entry.overflowPage, pgno); err != nil {
						return err
					}
				}
			}
			if err := walkTree(pg.rightChild, pgno, false); err != nil {
				return err
			}
		}
		return nil
	}

	// 1. Walk sqlite_schema (page 1) and discover all root pages
	if err := walkTree(1, 0, true); err != nil {
		return nil, nil, 0, err
	}

	var roots []uint32
	err := p.tableScan(1, func(_ int64, payload []byte) (bool, error) {
		vals, err := DecodeRecord(payload)
		if err != nil {
			return false, err
		}
		if len(vals) >= 4 && !vals[3].IsNull() {
			rp := uint32(vals[3].Int64())
			if rp >= 2 {
				roots = append(roots, rp)
			}
		}
		return true, nil
	})
	if err != nil {
		return nil, nil, 0, err
	}

	largestRoot := uint32(1)
	for _, rp := range roots {
		if rp > largestRoot {
			largestRoot = rp
		}
		if err := walkTree(rp, 0, true); err != nil {
			return nil, nil, 0, err
		}
	}

	// 2. Walk freelist trunk & leaf pages
	var freePages []uint32
	trunk := hdr.FirstFreelistTrunkPage
	steps := uint32(0)
	for trunk != 0 {
		if trunk > totalPages || steps > totalPages {
			return nil, nil, 0, fmt.Errorf("%w: freelist trunk %d out of range", ErrCorruptPage, trunk)
		}
		entries[trunk] = ptrmapEntry{typ: ptrmapFreePage, parent: 0}
		freePages = append(freePages, trunk)
		pg, err := p.readPage(trunk)
		if err != nil {
			return nil, nil, 0, err
		}
		nextTrunk := binary.BigEndian.Uint32(pg[0:4])
		leafCount := binary.BigEndian.Uint32(pg[4:8])
		maxLeaves := uint32((p.usableSize() - 8) / 4)
		if leafCount > maxLeaves {
			return nil, nil, 0, fmt.Errorf("%w: invalid freelist leaf count %d", ErrCorruptPage, leafCount)
		}
		for i := uint32(0); i < leafCount; i++ {
			pos := 8 + int(i)*4
			leafPg := binary.BigEndian.Uint32(pg[pos : pos+4])
			if leafPg == 0 || leafPg > totalPages {
				return nil, nil, 0, fmt.Errorf("%w: freelist leaf %d out of range", ErrCorruptPage, leafPg)
			}
			entries[leafPg] = ptrmapEntry{typ: ptrmapFreePage, parent: 0}
			freePages = append(freePages, leafPg)
		}
		trunk = nextTrunk
		steps++
	}
	sort.Slice(freePages, func(i, j int) bool { return freePages[i] < freePages[j] })
	return entries, freePages, largestRoot, nil
}

func (p *pager) flushPtrmapEntries(entries []ptrmapEntry, maxPgno uint32) error {
	if p.txHeader.LargestRootPage == 0 || maxPgno < 2 {
		return nil
	}
	ps := p.pageSize()
	g := p.ptrmapGroupSize()
	for mapPg := uint32(2); mapPg <= maxPgno; mapPg += g {
		buf := make([]byte, ps)
		// Preserve any reserved tail bytes if existing page had them.
		if mapPg <= p.txPageCount {
			if existing, err := p.readPage(mapPg); err == nil && len(existing) == ps {
				usable := p.usableSize()
				if usable < ps {
					copy(buf[usable:], existing[usable:])
				}
			}
		}
		maxEntryIdx := g - 1
		for idx := uint32(1); idx <= maxEntryIdx; idx++ {
			targetPg := mapPg + idx
			if targetPg > maxPgno {
				break
			}
			var ent ptrmapEntry
			if int(targetPg) < len(entries) {
				ent = entries[targetPg]
			}
			off := int(idx-1) * 5
			buf[off] = ent.typ
			binary.BigEndian.PutUint32(buf[off+1:off+5], ent.parent)
		}
		if err := p.writePage(mapPg, buf); err != nil {
			return err
		}
	}
	return nil
}

func (p *pager) syncAutoVacuumPtrmap() error {
	if !p.inTx || p.txHeader.LargestRootPage == 0 {
		return nil
	}
	// Strip any trailing orphan ptrmap page with zero covered pages after it.
	for p.txPageCount >= 2 && p.isPtrmapPageWithMode(p.txPageCount, true) {
		delete(p.txDirty, p.txPageCount)
		p.txPageCount--
	}
	p.txHeader.DatabaseSizePages = p.txPageCount

	entries, _, largestRoot, err := p.buildAuthoritativePtrmap()
	if err != nil {
		return err
	}
	p.txHeader.LargestRootPage = largestRoot
	if err := p.flushPtrmapEntries(entries, p.txPageCount); err != nil {
		return err
	}
	return p.syncTxHeaderToPage1()
}

// allocBTreeRootPage allocates a new B-Tree root page while preserving SQLite3's
// dense root-page prefix invariant (all non-ptrmap pages in 3..LargestRootPage are root pages)
// when auto_vacuum is enabled.
func (p *pager) allocBTreeRootPage(cat *catalog) (uint32, error) {
	if !p.inTx {
		return 0, fmt.Errorf("%w: allocBTreeRootPage outside transaction", ErrTransactionState)
	}
	if p.txHeader.LargestRootPage == 0 {
		return p.allocPage()
	}

	nextRoot := p.txHeader.LargestRootPage + 1
	if p.isPtrmapPageWithMode(nextRoot, true) {
		if nextRoot > p.txPageCount {
			p.txPageCount = nextRoot
			p.txHeader.DatabaseSizePages = p.txPageCount
			if err := p.writePage(nextRoot, make([]byte, p.pageSize())); err != nil {
				return 0, err
			}
		}
		nextRoot++
	}

	if nextRoot > p.txPageCount {
		p.txPageCount = nextRoot
		p.txHeader.DatabaseSizePages = p.txPageCount
		p.txHeader.LargestRootPage = nextRoot
		if err := p.writePage(nextRoot, make([]byte, p.pageSize())); err != nil {
			return 0, err
		}
		if err := p.syncTxHeaderToPage1(); err != nil {
			return 0, err
		}
		return nextRoot, nil
	}

	// nextRoot <= p.txPageCount: either a free page or a live non-root page occupies nextRoot.
	entries, freePages, _, err := p.buildAuthoritativePtrmap()
	if err != nil {
		return 0, err
	}
	p.txHeader.LargestRootPage = nextRoot

	if entries[nextRoot].typ == ptrmapFreePage {
		var remaining []uint32
		for _, fp := range freePages {
			if fp != nextRoot {
				remaining = append(remaining, fp)
			}
		}
		if err := p.rebuildFreelistFromPages(remaining); err != nil {
			return 0, err
		}
		if err := p.writePage(nextRoot, make([]byte, p.pageSize())); err != nil {
			return 0, err
		}
		return nextRoot, p.syncTxHeaderToPage1()
	}

	// Relocate the live non-root page currently occupying nextRoot to a freshly allocated page > nextRoot.
	dstPg, err := p.allocPage()
	if err != nil {
		return 0, err
	}
	for int(dstPg) >= len(entries) {
		entries = append(entries, ptrmapEntry{})
	}
	if err := p.relocateLivePageWithEntries(nextRoot, dstPg, entries, cat); err != nil {
		return 0, err
	}
	if err := p.writePage(nextRoot, make([]byte, p.pageSize())); err != nil {
		return 0, err
	}
	entries[nextRoot] = ptrmapEntry{typ: ptrmapRootPage, parent: 0}
	if err := p.flushPtrmapEntries(entries, p.txPageCount); err != nil {
		return 0, err
	}
	return nextRoot, p.syncTxHeaderToPage1()
}

// freeBTreeWithRoot releases all pages of rootPg's B-Tree and, when auto_vacuum is enabled,
// compacts the dense root-page prefix by shifting LargestRootPage into rootPg if rootPg < LargestRootPage.
func (p *pager) freeBTreeWithRoot(rootPg uint32, cat *catalog) error {
	if p.txHeader.LargestRootPage == 0 {
		return p.freeBTree(rootPg)
	}
	// First free all children and overflow chains of rootPg, then re-init rootPg as an empty leaf so
	// buildAuthoritativePtrmap sees a clean tree before we compact the root prefix.
	if err := p.freeBTreeChildrenOnly(rootPg); err != nil {
		return err
	}
	entries, _, largestRoot, err := p.buildAuthoritativePtrmap()
	if err != nil {
		return err
	}
	topRoot := largestRoot
	if rootPg > topRoot {
		topRoot = rootPg
	}
	prevRoot := topRoot - 1
	if p.isPtrmapPageWithMode(prevRoot, true) {
		prevRoot--
	}
	if prevRoot < 3 {
		prevRoot = 1
	}

	if rootPg < topRoot {
		if err := p.relocateLivePageWithEntries(topRoot, rootPg, entries, cat); err != nil {
			return err
		}
		p.txHeader.LargestRootPage = prevRoot
		if err := p.freePage(topRoot); err != nil {
			return err
		}
		return p.syncAutoVacuumPtrmap()
	}

	p.txHeader.LargestRootPage = prevRoot
	if err := p.freePage(rootPg); err != nil {
		return err
	}
	return p.syncAutoVacuumPtrmap()
}

func (p *pager) freeBTreeChildrenOnly(rootPg uint32) error {
	pg, err := p.parseBTreePage(rootPg, false)
	if err != nil {
		return err
	}
	switch pg.pageType {
	case PageTypeLeafTable:
		for _, c := range pg.tableLeaf {
			if c.overflowPage != 0 {
				if err := p.freeOverflowChain(c.overflowPage); err != nil {
					return err
				}
			}
		}
		return p.initBTreeRootPage(rootPg, PageTypeLeafTable)
	case PageTypeInteriorTable:
		for _, c := range pg.tableInterior {
			if err := p.freeBTree(c.leftChild); err != nil {
				return err
			}
		}
		if err := p.freeBTree(pg.rightChild); err != nil {
			return err
		}
		return p.initBTreeRootPage(rootPg, PageTypeLeafTable)
	case PageTypeLeafIndex:
		for _, ic := range pg.indexLeaf {
			if ic.overflowPage != 0 {
				if err := p.freeOverflowChain(ic.overflowPage); err != nil {
					return err
				}
			}
		}
		return p.initBTreeRootPage(rootPg, PageTypeLeafIndex)
	case PageTypeInteriorIndex:
		for _, ic := range pg.indexInterior {
			if ic.entry.overflowPage != 0 {
				if err := p.freeOverflowChain(ic.entry.overflowPage); err != nil {
					return err
				}
			}
			if err := p.freeBTree(ic.leftChild); err != nil {
				return err
			}
		}
		if err := p.freeBTree(pg.rightChild); err != nil {
			return err
		}
		return p.initBTreeRootPage(rootPg, PageTypeLeafIndex)
	}
	return nil
}

// relocateLivePageWithEntries moves live page srcPgno (> 1) to dstPgno (> 1), updating:
//  1. All child pages/overflow chains whose parent was srcPgno in entries,
//  2. The single parent page (B-Tree interior, cell overflow1, prev overflow2, or sqlite_schema rootpage) pointing to srcPgno,
//  3. In-memory catalog RootPage references if srcPgno was a B-Tree root page.
func (p *pager) relocateLivePageWithEntries(srcPgno, dstPgno uint32, entries []ptrmapEntry, cat *catalog) error {
	if srcPgno == dstPgno {
		return nil
	}
	if srcPgno <= 1 || dstPgno <= 1 {
		return fmt.Errorf("sqlite: invalid page relocation %d -> %d", srcPgno, dstPgno)
	}
	srcData, err := p.readPage(srcPgno)
	if err != nil {
		return err
	}
	dstBuf := make([]byte, len(srcData))
	copy(dstBuf, srcData)
	if err := p.writePage(dstPgno, dstBuf); err != nil {
		return err
	}

	ent := entries[srcPgno]

	// 1. Update downward children's parent pointer in entries so subsequent relocations stay consistent.
	switch ent.typ {
	case ptrmapRootPage, ptrmapBTree:
		pg, err := p.parseBTreePage(dstPgno, false)
		if err != nil {
			return err
		}
		switch pg.pageType {
		case PageTypeLeafTable:
			for _, c := range pg.tableLeaf {
				if c.overflowPage != 0 && int(c.overflowPage) < len(entries) {
					entries[c.overflowPage].parent = dstPgno
				}
			}
		case PageTypeInteriorTable:
			for _, c := range pg.tableInterior {
				if int(c.leftChild) < len(entries) {
					entries[c.leftChild].parent = dstPgno
				}
			}
			if int(pg.rightChild) < len(entries) {
				entries[pg.rightChild].parent = dstPgno
			}
		case PageTypeLeafIndex:
			for _, ic := range pg.indexLeaf {
				if ic.overflowPage != 0 && int(ic.overflowPage) < len(entries) {
					entries[ic.overflowPage].parent = dstPgno
				}
			}
		case PageTypeInteriorIndex:
			for _, ic := range pg.indexInterior {
				if int(ic.leftChild) < len(entries) {
					entries[ic.leftChild].parent = dstPgno
				}
				if ic.entry.overflowPage != 0 && int(ic.entry.overflowPage) < len(entries) {
					entries[ic.entry.overflowPage].parent = dstPgno
				}
			}
			if int(pg.rightChild) < len(entries) {
				entries[pg.rightChild].parent = dstPgno
			}
		}

	case ptrmapOverflow1, ptrmapOverflow2:
		nextOvf := binary.BigEndian.Uint32(dstBuf[0:4])
		if nextOvf != 0 && int(nextOvf) < len(entries) {
			entries[nextOvf].parent = dstPgno
		}
	}

	// 2. Update upward pointer in parent -> dstPgno.
	switch ent.typ {
	case ptrmapRootPage:
		if err := p.rewriteSchemaRootPage(srcPgno, dstPgno, cat); err != nil {
			return err
		}

	case ptrmapBTree:
		if err := p.rewriteBTreeChildPointer(ent.parent, srcPgno, dstPgno); err != nil {
			return err
		}

	case ptrmapOverflow1:
		if err := p.rewriteCellOverflowPointer(ent.parent, srcPgno, dstPgno); err != nil {
			return err
		}

	case ptrmapOverflow2:
		parData, err := p.readPage(ent.parent)
		if err != nil {
			return err
		}
		updated := make([]byte, len(parData))
		copy(updated, parData)
		if binary.BigEndian.Uint32(updated[0:4]) != srcPgno {
			return fmt.Errorf("%w: overflow chain parent %d does not point to %d", ErrCorruptPage, ent.parent, srcPgno)
		}
		binary.BigEndian.PutUint32(updated[0:4], dstPgno)
		if err := p.writePage(ent.parent, updated); err != nil {
			return err
		}
	}

	entries[dstPgno] = ent
	entries[srcPgno] = ptrmapEntry{}
	return nil
}

func (p *pager) rewriteBTreeChildPointer(parentPgno, oldChild, newChild uint32) error {
	rawPg, err := p.readPage(parentPgno)
	if err != nil {
		return err
	}
	buf := make([]byte, len(rawPg))
	copy(buf, rawPg)
	hdrOff := pageHeaderOffset(parentPgno)
	pageType := buf[hdrOff]
	if pageType != PageTypeInteriorTable && pageType != PageTypeInteriorIndex {
		return fmt.Errorf("%w: parent page %d is not an interior B-Tree page (0x%02x)", ErrCorruptPage, parentPgno, pageType)
	}
	ncells := int(binary.BigEndian.Uint16(buf[hdrOff+3 : hdrOff+5]))
	replaced := false
	if binary.BigEndian.Uint32(buf[hdrOff+8:hdrOff+12]) == oldChild {
		binary.BigEndian.PutUint32(buf[hdrOff+8:hdrOff+12], newChild)
		replaced = true
	}
	ptrStart := hdrOff + 12
	for i := 0; i < ncells; i++ {
		off := int(binary.BigEndian.Uint16(buf[ptrStart+2*i : ptrStart+2*i+2]))
		if binary.BigEndian.Uint32(buf[off:off+4]) == oldChild {
			binary.BigEndian.PutUint32(buf[off:off+4], newChild)
			replaced = true
		}
	}
	if !replaced {
		return fmt.Errorf("%w: child %d not found in parent page %d", ErrCorruptPage, oldChild, parentPgno)
	}
	return p.writePage(parentPgno, buf)
}

func (p *pager) rewriteCellOverflowPointer(cellPgno, oldOvf, newOvf uint32) error {
	rawPg, err := p.readPage(cellPgno)
	if err != nil {
		return err
	}
	buf := make([]byte, len(rawPg))
	copy(buf, rawPg)
	usable := p.usableSize()
	hdrOff := pageHeaderOffset(cellPgno)
	pageType := buf[hdrOff]
	hdrLen, err := btreeHeaderLen(pageType)
	if err != nil {
		return err
	}
	ncells := int(binary.BigEndian.Uint16(buf[hdrOff+3 : hdrOff+5]))
	ptrStart := hdrOff + hdrLen
	replaced := false

	for i := 0; i < ncells; i++ {
		off := int(binary.BigEndian.Uint16(buf[ptrStart+2*i : ptrStart+2*i+2]))
		switch pageType {
		case PageTypeLeafTable:
			pLenU64, n1 := GetVarint(buf[off:usable])
			_, n2 := GetVarint(buf[off+n1 : usable])
			pLen := int(pLenU64)
			localLen := localPayloadSize(pLen, usable, false)
			if pLen > localLen {
				ovfOff := off + n1 + n2 + localLen
				if binary.BigEndian.Uint32(buf[ovfOff:ovfOff+4]) == oldOvf {
					binary.BigEndian.PutUint32(buf[ovfOff:ovfOff+4], newOvf)
					replaced = true
				}
			}
		case PageTypeLeafIndex:
			pLenU64, n1 := GetVarint(buf[off:usable])
			pLen := int(pLenU64)
			localLen := localPayloadSize(pLen, usable, true)
			if pLen > localLen {
				ovfOff := off + n1 + localLen
				if binary.BigEndian.Uint32(buf[ovfOff:ovfOff+4]) == oldOvf {
					binary.BigEndian.PutUint32(buf[ovfOff:ovfOff+4], newOvf)
					replaced = true
				}
			}
		case PageTypeInteriorIndex:
			icOff := off + 4
			pLenU64, n1 := GetVarint(buf[icOff:usable])
			pLen := int(pLenU64)
			localLen := localPayloadSize(pLen, usable, true)
			if pLen > localLen {
				ovfOff := icOff + n1 + localLen
				if binary.BigEndian.Uint32(buf[ovfOff:ovfOff+4]) == oldOvf {
					binary.BigEndian.PutUint32(buf[ovfOff:ovfOff+4], newOvf)
					replaced = true
				}
			}
		}
	}
	if !replaced {
		return fmt.Errorf("%w: overflow1 %d not found in B-Tree page %d", ErrCorruptPage, oldOvf, cellPgno)
	}
	return p.writePage(cellPgno, buf)
}

func (p *pager) rewriteSchemaRootPage(oldRoot, newRoot uint32, cat *catalog) error {
	type schemaMatch struct {
		rowid int64
		vals  []Value
	}
	var matches []schemaMatch
	err := p.tableScan(1, func(rowid int64, payload []byte) (bool, error) {
		vals, err := DecodeRecord(payload)
		if err != nil {
			return false, err
		}
		if len(vals) >= 5 && !vals[3].IsNull() && uint32(vals[3].Int64()) == oldRoot {
			matches = append(matches, schemaMatch{rowid: rowid, vals: vals})
		}
		return true, nil
	})
	if err != nil {
		return err
	}
	for _, m := range matches {
		if err := p.updateSchemaEntry(
			m.rowid,
			m.vals[0].AsString(),
			m.vals[1].AsString(),
			m.vals[2].AsString(),
			newRoot,
			m.vals[4],
		); err != nil {
			return err
		}
	}
	if cat != nil {
		for i := range cat.objects {
			if cat.objects[i].RootPage == oldRoot {
				cat.objects[i].RootPage = newRoot
			}
		}
		for _, ts := range cat.tables {
			if ts.RootPage == oldRoot {
				ts.RootPage = newRoot
			}
			for _, idx := range ts.Indexes {
				if idx.RootPage == oldRoot {
					idx.RootPage = newRoot
				}
			}
		}
	}
	return nil
}

func (p *pager) rebuildFreelistFromPages(freePages []uint32) error {
	sort.Slice(freePages, func(i, j int) bool { return freePages[i] < freePages[j] })
	if len(freePages) == 0 {
		p.txHeader.FirstFreelistTrunkPage = 0
		p.txHeader.TotalFreelistPages = 0
		return p.syncTxHeaderToPage1()
	}
	ps := p.pageSize()
	maxLeaves := (p.usableSize() - 8) / 4
	if maxLeaves < 1 {
		maxLeaves = 1
	}

	var prevTrunk uint32
	idx := 0
	for idx < len(freePages) {
		trunkPg := freePages[idx]
		idx++
		rem := len(freePages) - idx
		take := rem
		if take > maxLeaves {
			take = maxLeaves
		}
		trunkBuf := make([]byte, ps)
		binary.BigEndian.PutUint32(trunkBuf[0:4], prevTrunk)
		binary.BigEndian.PutUint32(trunkBuf[4:8], uint32(take))
		for j := 0; j < take; j++ {
			leafPg := freePages[idx+j]
			binary.BigEndian.PutUint32(trunkBuf[8+j*4:12+j*4], leafPg)
			// Zero leaf page payload cleanly.
			if err := p.writePage(leafPg, make([]byte, ps)); err != nil {
				return err
			}
		}
		if err := p.writePage(trunkPg, trunkBuf); err != nil {
			return err
		}
		prevTrunk = trunkPg
		idx += take
	}
	p.txHeader.FirstFreelistTrunkPage = prevTrunk
	p.txHeader.TotalFreelistPages = uint32(len(freePages))
	return p.syncTxHeaderToPage1()
}

// incrementalVacuumPages reclaims up to maxPages free pages (or all free pages when maxPages <= 0)
// by relocating live high-numbered pages into low-numbered free page slots and truncating txPageCount.
func (p *pager) incrementalVacuumPages(maxPages int, cat *catalog) (uint32, error) {
	if !p.inTx {
		return 0, fmt.Errorf("%w: incrementalVacuumPages outside transaction", ErrTransactionState)
	}
	if p.txHeader.LargestRootPage == 0 || p.txHeader.TotalFreelistPages == 0 {
		return 0, nil
	}

	entries, freeList, largestRoot, err := p.buildAuthoritativePtrmap()
	if err != nil {
		return 0, err
	}
	p.txHeader.LargestRootPage = largestRoot
	if len(freeList) == 0 {
		return 0, nil
	}

	limit := len(freeList)
	if maxPages > 0 && maxPages < limit {
		limit = maxPages
	}

	isFree := make(map[uint32]bool, len(freeList))
	for _, fp := range freeList {
		isFree[fp] = true
	}

	reclaimed := uint32(0)
	freeIdx := 0

	stripTrailingPtrmaps := func() {
		for p.txPageCount >= 2 && p.isPtrmapPageWithMode(p.txPageCount, true) {
			delete(p.txDirty, p.txPageCount)
			p.txPageCount--
		}
	}

	for reclaimed < uint32(limit) {
		stripTrailingPtrmaps()
		if len(isFree) == 0 || p.txPageCount <= p.txHeader.LargestRootPage {
			break
		}
		lastPg := p.txPageCount
		if isFree[lastPg] {
			delete(isFree, lastPg)
			entries[lastPg] = ptrmapEntry{}
			delete(p.txDirty, lastPg)
			p.txPageCount--
			stripTrailingPtrmaps()
			reclaimed++
			continue
		}

		// Find the lowest still-available free page < lastPg.
		var dstPg uint32
		for freeIdx < len(freeList) {
			cand := freeList[freeIdx]
			freeIdx++
			if isFree[cand] && cand < lastPg {
				dstPg = cand
				break
			}
		}
		if dstPg == 0 {
			break
		}
		delete(isFree, dstPg)
		if err := p.relocateLivePageWithEntries(lastPg, dstPg, entries, cat); err != nil {
			return reclaimed, err
		}
		delete(p.txDirty, lastPg)
		p.txPageCount--
		stripTrailingPtrmaps()
		reclaimed++
	}

	var remainingFree []uint32
	for fp := range isFree {
		if fp <= p.txPageCount {
			remainingFree = append(remainingFree, fp)
			entries[fp] = ptrmapEntry{typ: ptrmapFreePage, parent: 0}
		}
	}
	if err := p.rebuildFreelistFromPages(remainingFree); err != nil {
		return reclaimed, err
	}
	p.txHeader.DatabaseSizePages = p.txPageCount
	if err := p.flushPtrmapEntries(entries, p.txPageCount); err != nil {
		return reclaimed, err
	}
	if err := p.syncTxHeaderToPage1(); err != nil {
		return reclaimed, err
	}
	return reclaimed, nil
}

func (p *pager) validatePtrmapIntegrity(visited []string, addIssue func(string, ...any)) {
	hdr := p.currentHeader()
	if hdr.LargestRootPage == 0 {
		return
	}
	totalPages := p.currentPageCount()
	g := p.ptrmapGroupSize()
	for mapPg := uint32(2); mapPg <= totalPages; mapPg += g {
		if visited[mapPg] != "" {
			addIssue("ptrmap page %d multiply referenced by %s", mapPg, visited[mapPg])
		} else {
			visited[mapPg] = "ptrmap"
		}
	}

	expected, _, wantLargestRoot, err := p.buildAuthoritativePtrmap()
	if err != nil {
		addIssue("ptrmap verification failed: %v", err)
		return
	}
	if hdr.LargestRootPage != wantLargestRoot {
		addIssue("header LargestRootPage %d != actual largest root %d", hdr.LargestRootPage, wantLargestRoot)
	}
	for pgno := uint32(3); pgno <= totalPages; pgno++ {
		if p.isPtrmapPage(pgno) {
			continue
		}
		got, rerr := p.readPtrmapEntry(pgno)
		if rerr != nil {
			addIssue("ptrmap read error for page %d: %v", pgno, rerr)
			continue
		}
		want := expected[pgno]
		if got.typ != want.typ || got.parent != want.parent {
			addIssue("ptrmap mismatch for page %d: got (type=%d, parent=%d), want (type=%d, parent=%d)",
				pgno, got.typ, got.parent, want.typ, want.parent)
		}
	}
}

func parseAutoVacuumModeValue(raw string, isInt bool, iv int64) (int, error) {
	if isInt {
		switch iv {
		case 0, 1, 2:
			return int(iv), nil
		default:
			return 0, fmt.Errorf("%w: invalid auto_vacuum mode %d", ErrSyntax, iv)
		}
	}
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "0", "NONE":
		return 0, nil
	case "1", "FULL":
		return 1, nil
	case "2", "INCREMENTAL":
		return 2, nil
	default:
		return 0, fmt.Errorf("%w: unknown auto_vacuum mode %q", ErrSyntax, raw)
	}
}

func (e *Engine) currentAutoVacuumModeInt() int {
	hdr := e.pager.currentHeader()
	if hdr.LargestRootPage == 0 {
		return 0
	}
	if hdr.IncrementalVacuum != 0 {
		return 2
	}
	return 1
}

func (e *Engine) setAutoVacuumMode(ctx context.Context, reqMode int) error {
	curMode := e.currentAutoVacuumModeInt()
	if reqMode == curMode {
		return nil
	}

	// Fast path 1: fresh 1-page database (only sqlite_schema on page 1, zero other pages).
	if e.pager.currentPageCount() == 1 && len(e.catalog.objects) == 0 {
		if reqMode == 0 {
			e.pager.txHeader.LargestRootPage = 0
			e.pager.txHeader.IncrementalVacuum = 0
		} else if reqMode == 1 {
			e.pager.txHeader.LargestRootPage = 1
			e.pager.txHeader.IncrementalVacuum = 0
		} else {
			e.pager.txHeader.LargestRootPage = 1
			e.pager.txHeader.IncrementalVacuum = 1
		}
		return e.pager.syncTxHeaderToPage1()
	}

	// Fast path 2: toggling FULL (1) <-> INCREMENTAL (2) when ptrmap pages already exist!
	if curMode > 0 && reqMode > 0 {
		if reqMode == 2 {
			e.pager.txHeader.IncrementalVacuum = 1
		} else {
			e.pager.txHeader.IncrementalVacuum = 0
		}
		return e.pager.syncTxHeaderToPage1()
	}

	// Populated multi-page database converting 0 <-> (1|2): rebuild B-Tree pages cleanly in-place
	// so ptrmap pages and dense root-page prefix match SQLite3's binary format 100%.
	return e.rebuildDatabaseWithAutoVacuumInTx(ctx, reqMode)
}

func (e *Engine) rebuildDatabaseWithAutoVacuumInTx(ctx context.Context, targetAVMode int) error {
	if ctx == nil {
		ctx = context.Background()
	}
	tmpPager := &pager{
		path:        ":memory:",
		inMemory:    true,
		journalMode: "memory",
		baseStore:   newBasePageStore(),
	}
	srcHdr := e.pager.currentHeader()
	freshHdr := srcHdr
	freshHdr.DatabaseSizePages = 1
	freshHdr.FirstFreelistTrunkPage = 0
	freshHdr.TotalFreelistPages = 0
	if targetAVMode == 0 {
		freshHdr.LargestRootPage = 0
		freshHdr.IncrementalVacuum = 0
	} else if targetAVMode == 1 {
		freshHdr.LargestRootPage = 1
		freshHdr.IncrementalVacuum = 0
	} else {
		freshHdr.LargestRootPage = 1
		freshHdr.IncrementalVacuum = 1
	}
	p1, err := makeEmptyLeafTablePage1(freshHdr)
	if err != nil {
		return err
	}
	tmpPager.header = freshHdr
	tmpPager.pageCount = 1
	tmpPager.baseStore.put(1, p1)

	if err := tmpPager.beginTx(); err != nil {
		return err
	}
	if err := copyCatalogAndTreesToPager(ctx, e.pager, e.catalog, tmpPager); err != nil {
		return err
	}
	if tmpPager.txHeader.LargestRootPage > 0 {
		if err := tmpPager.syncAutoVacuumPtrmap(); err != nil {
			return err
		}
	}

	// Copy rebuilt pages 1..tmpPager.txPageCount into e.pager's active transaction!
	newCount := tmpPager.txPageCount
	for pgno := uint32(1); pgno <= newCount; pgno++ {
		raw, rerr := tmpPager.readPage(pgno)
		if rerr != nil {
			return rerr
		}
		cp := make([]byte, len(raw))
		copy(cp, raw)
		if err := e.pager.writePage(pgno, cp); err != nil {
			return err
		}
	}
	for pgno := range e.pager.txDirty {
		if pgno > newCount {
			delete(e.pager.txDirty, pgno)
		}
	}
	e.pager.txPageCount = newCount
	e.pager.txHeader.DatabaseSizePages = newCount
	e.pager.txHeader.FirstFreelistTrunkPage = 0
	e.pager.txHeader.TotalFreelistPages = 0
	e.pager.txHeader.LargestRootPage = tmpPager.txHeader.LargestRootPage
	e.pager.txHeader.IncrementalVacuum = tmpPager.txHeader.IncrementalVacuum
	e.pager.txHeader.SchemaCookie++
	if err := e.pager.syncTxHeaderToPage1(); err != nil {
		return err
	}
	cat, err := e.pager.loadCatalog()
	if err != nil {
		return err
	}
	e.catalog = cat
	return nil
}

func copyCatalogAndTreesToPager(ctx context.Context, snapPager *pager, snapCat *catalog, dstPager *pager) error {
	// First allocate ALL root pages up front so root pages occupy 3..LargestRootPage densely without relocation!
	type plannedObj struct {
		obj     SchemaObject
		newRoot uint32
	}
	planned := make([]plannedObj, len(snapCat.objects))
	for i, obj := range snapCat.objects {
		planned[i].obj = obj
		lowType := strings.ToLower(obj.Type)
		if (lowType == "table" || lowType == "index") && obj.RootPage != 0 {
			rp, err := dstPager.allocBTreeRootPage(nil)
			if err != nil {
				return err
			}
			planned[i].newRoot = rp
			rootType := byte(PageTypeLeafIndex)
			if lowType == "table" {
				ts := snapCat.tables[strings.ToLower(obj.Name)]
				if ts == nil || !ts.WithoutRowID {
					rootType = PageTypeLeafTable
				}
			}
			if err := dstPager.initBTreeRootPage(rp, rootType); err != nil {
				return err
			}
		}
	}

	for _, pl := range planned {
		if err := ctx.Err(); err != nil {
			return err
		}
		obj := pl.obj
		sqlVal := NullValue()
		if obj.HasSQL {
			sqlVal = TextValue(obj.SQL)
		}
		switch strings.ToLower(obj.Type) {
		case "table":
			if obj.RootPage == 0 {
				if _, err := dstPager.insertSchemaEntry("table", obj.Name, obj.TblName, 0, sqlVal); err != nil {
					return err
				}
				continue
			}
			newRoot := pl.newRoot
			if _, err := dstPager.insertSchemaEntry("table", obj.Name, obj.TblName, newRoot, sqlVal); err != nil {
				return err
			}
			ts := snapCat.tables[strings.ToLower(obj.Name)]
			if ts != nil && ts.WithoutRowID {
				pkCount := len(ts.PKColIndices)
				pkDesc := ts.PKDesc
				err := snapPager.indexBTreeScan(obj.RootPage, func(keys []Value) (bool, error) {
					if cerr := ctx.Err(); cerr != nil {
						return false, cerr
					}
					if ierr := dstPager.insertIndexKeyCount(newRoot, keys, pkCount, pkDesc); ierr != nil {
						return false, ierr
					}
					return true, nil
				})
				if err != nil {
					return err
				}
			} else {
				err := snapPager.tableScan(obj.RootPage, func(rowid int64, payload []byte) (bool, error) {
					if cerr := ctx.Err(); cerr != nil {
						return false, cerr
					}
					if _, ierr := dstPager.tableInsert(newRoot, rowid, payload, false); ierr != nil {
						return false, ierr
					}
					return true, nil
				})
				if err != nil {
					return err
				}
			}
		case "index":
			newIdxRoot := pl.newRoot
			if _, err := dstPager.insertSchemaEntry("index", obj.Name, obj.TblName, newIdxRoot, sqlVal); err != nil {
				return err
			}
			var fullDesc []bool
			if ts := snapCat.tables[strings.ToLower(obj.TblName)]; ts != nil {
				var matchedIdx *indexSchema
				for _, cand := range ts.Indexes {
					if cand.SchemaRowID == obj.RowID || strings.EqualFold(cand.Name, obj.Name) {
						matchedIdx = cand
						break
					}
				}
				if matchedIdx != nil {
					if ts.WithoutRowID {
						_, fullDesc, _ = withoutRowIDSecondaryLayout(ts, matchedIdx)
					} else {
						fullDesc = make([]bool, len(matchedIdx.Desc)+1)
						copy(fullDesc, matchedIdx.Desc)
					}
				}
			}
			err := snapPager.indexBTreeScan(obj.RootPage, func(keys []Value) (bool, error) {
				if cerr := ctx.Err(); cerr != nil {
					return false, cerr
				}
				if ierr := dstPager.insertIndexKeyCount(newIdxRoot, keys, len(keys), fullDesc); ierr != nil {
					return false, ierr
				}
				return true, nil
			})
			if err != nil {
				return err
			}
		default:
			if _, err := dstPager.insertSchemaEntry(obj.Type, obj.Name, obj.TblName, 0, sqlVal); err != nil {
				return err
			}
		}
	}
	return nil
}

// sqlite_dbpage read-only virtual/system table (`SELECT pgno, data FROM sqlite_dbpage [WHERE pgno = ?]`)

func isSQLiteDbPageTable(name string) bool {
	return strings.EqualFold(name, "sqlite_dbpage")
}

func sqliteDbPageVirtualTable() *tableSchema {
	cols := []columnSchema{
		{Name: "pgno", TypeName: "INTEGER", Affinity: AffinityInteger, PrimaryKeyOrd: 1},
		{Name: "data", TypeName: "BLOB", Affinity: AffinityBlob},
	}
	return &tableSchema{
		Name:        "sqlite_dbpage",
		Columns:     cols,
		ColIndex:    map[string]int{"pgno": 0, "data": 1},
		RowIDColIdx: 0,
	}
}

func (p *pager) readRawDbPage(pgno uint32) ([]byte, error) {
	total := p.currentPageCount()
	if pgno == 0 || pgno > total {
		return nil, nil
	}
	raw, err := p.readPage(pgno)
	if err != nil {
		return nil, err
	}
	cp := make([]byte, len(raw))
	copy(cp, raw)
	if pgno == 1 {
		hdr := p.currentHeader()
		if hb, herr := hdr.MarshalBinary(); herr == nil {
			copy(cp[0:HeaderSize], hb[:])
		}
	}
	return cp, nil
}

func (e *Engine) loadDbPageTableRows(
	ctx context.Context,
	schName string,
	ref TableRef,
	sargWhere Expr,
	postFilter Expr,
	params []NamedParam,
	cteScope map[string]*materializedCTE,
) (tableBinding, []rowSlice, error) {
	ts := sqliteDbPageVirtualTable()
	bind := tableBinding{
		schema:     ts,
		schemaName: schName,
		tableName:  ref.Name,
		alias:      ref.Alias,
		colNames:   []string{"pgno", "data"},
		colIndex:   ts.ColIndex,
	}
	totalPages := e.pager.currentPageCount()

	// Check for direct equality seek on pgno = const/param
	var targetPgnos []uint32
	hasPointSeek := false
	if sargWhere != nil {
		preds := e.extractTableIndexPredicates(ctx, ts, ref.Alias, sargWhere, params)
		if preds.impossible {
			return bind, nil, nil
		}
		if preds.hasRowIDEq {
			hasPointSeek = true
			n := preds.rowIDVal
			if n >= 1 && uint64(n) <= uint64(totalPages) {
				targetPgnos = []uint32{uint32(n)}
			}
		} else if eqVal, ok := preds.eqByCol[0]; ok && !eqVal.IsNull() {
			co := ApplyAffinity(eqVal, AffinityInteger)
			if co.Kind() == KindInt64 {
				hasPointSeek = true
				n := co.Int64()
				if n >= 1 && uint64(n) <= uint64(totalPages) {
					targetPgnos = []uint32{uint32(n)}
				}
			}
		}
	}

	var candidatePgnos []uint32
	if hasPointSeek {
		candidatePgnos = targetPgnos
	} else {
		candidatePgnos = make([]uint32, totalPages)
		for i := uint32(1); i <= totalPages; i++ {
			candidatePgnos[i-1] = i
		}
	}

	filterEC := &evalContext{
		ctx:      ctx,
		engine:   e,
		params:   params,
		bindings: []tableBinding{bind},
		cteScope: cteScope,
	}

	out := make([]rowSlice, 0, len(candidatePgnos))
	for _, pgno := range candidatePgnos {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return bind, nil, err
			}
		}
		raw, err := e.pager.readRawDbPage(pgno)
		if err != nil {
			return bind, nil, err
		}
		if raw == nil {
			continue
		}
		rs := rowSlice{
			rowid:    int64(pgno),
			hasRowID: true,
			values:   []Value{IntValue(int64(pgno)), {kind: KindBlob, blob: raw}},
		}
		if postFilter != nil {
			filterEC.row = &evalRow{slices: []rowSlice{rs}}
			fv, err := evalExpr(filterEC, postFilter)
			if err != nil {
				return bind, nil, err
			}
			if !isTruthyWhere(fv) {
				continue
			}
		}
		out = append(out, rs)
	}
	return bind, out, nil
}

func (e *Engine) explainDbPageTable(
	ctx context.Context,
	b *explainPlanBuilder,
	parentID int64,
	alias string,
	where Expr,
	params []NamedParam,
) {
	ts := sqliteDbPageVirtualTable()
	tblLabel := formatExplainTableLabel("sqlite_dbpage", alias)
	hasRowIDEq, eqCols, _, _, _ := e.extractExplainTablePredicates(ctx, ts, alias, where, params)
	if hasRowIDEq || eqCols[0] {
		b.add(parentID, fmt.Sprintf("SEARCH %s USING INTEGER PRIMARY KEY (pgno=?)", tblLabel))
		return
	}
	b.add(parentID, fmt.Sprintf("SCAN %s", tblLabel))
}

// PageDigest captures deterministic cryptographic and hardware-CRC digests for a single database page.
type PageDigest struct {
	PageNumber uint32
	Role       string
	CRC32C     uint32
	SHA256     [32]byte
}

// PageChecksumReport summarizes full-database page checksums, a deterministic SHA-256 Merkle root,
// and B-Tree / freelist / pointer-map structural verification results.
type PageChecksumReport struct {
	PageSize          uint32
	PageCount         uint32
	LivePageCount     uint32
	FreelistPageCount uint32
	PtrmapPageCount   uint32
	AutoVacuumMode    string
	MerkleRootSHA256  string
	LivePagesCRC32C   uint32
	IntegrityOK       bool
	IntegrityIssues   []string
	Pages             []PageDigest
}

var crc32CastagnoliTable = crc32.MakeTable(crc32.Castagnoli)

// VerifyPageChecksums computes deterministic CRC32C (Castagnoli) and SHA-256 Merkle digests across
// all database pages while verifying header, freelist, pointer-map, and B-Tree structural invariants.
func (e *Engine) VerifyPageChecksums(ctx context.Context) (*PageChecksumReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if e == nil || e.shared == nil {
		return nil, fmt.Errorf("sqlite: database is closed")
	}

	readEng, release, ok, err := e.tryAcquireWALReadSnapshot()
	if err != nil {
		return nil, err
	}
	if ok {
		defer release()
		return computePageChecksumReport(ctx, readEng.pager)
	}

	caller := nextConnID.Add(1)
	if _, err := e.acquireForCaller(ctx, caller); err != nil {
		return nil, err
	}
	defer e.finishForCaller(caller)

	return computePageChecksumReport(ctx, e.pager)
}

func computePageChecksumReport(ctx context.Context, p *pager) (*PageChecksumReport, error) {
	hdr := p.currentHeader()
	totalPages := p.currentPageCount()

	issues, err := p.runIntegrityCheck()
	if err != nil {
		return nil, err
	}
	integrityOK := len(issues) == 1 && issues[0] == "ok"
	var reportedIssues []string
	if !integrityOK {
		reportedIssues = issues
	}

	avMode := "none"
	if hdr.LargestRootPage > 0 {
		if hdr.IncrementalVacuum != 0 {
			avMode = "incremental"
		} else {
			avMode = "full"
		}
	}

	roles := classifyAllPageRoles(p, totalPages, hdr)

	digests := make([]PageDigest, 0, totalPages)
	merkleLeaves := make([][32]byte, 0, totalPages)
	liveCRCHasher := crc32.New(crc32CastagnoliTable)
	var liveCount, freeCount, ptrmapCount uint32

	for pgno := uint32(1); pgno <= totalPages; pgno++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		raw, err := p.readRawDbPage(pgno)
		if err != nil {
			return nil, err
		}
		c32 := crc32.Checksum(raw, crc32CastagnoliTable)
		s256 := sha256.Sum256(raw)

		role := roles[pgno]
		switch {
		case strings.HasPrefix(role, "freelist"):
			freeCount++
		case role == "ptrmap":
			ptrmapCount++
			liveCount++
			_, _ = liveCRCHasher.Write(raw)
		default:
			liveCount++
			_, _ = liveCRCHasher.Write(raw)
		}

		// Domain-separated leaf hash: SHA256(0x00 || pgno_be32 || pageBytes)
		h := sha256.New()
		var leafPrefix [5]byte
		leafPrefix[0] = 0x00
		binary.BigEndian.PutUint32(leafPrefix[1:5], pgno)
		_, _ = h.Write(leafPrefix[:])
		_, _ = h.Write(raw)
		var leafDigest [32]byte
		copy(leafDigest[:], h.Sum(nil))
		merkleLeaves = append(merkleLeaves, leafDigest)

		digests = append(digests, PageDigest{
			PageNumber: pgno,
			Role:       role,
			CRC32C:     c32,
			SHA256:     s256,
		})
	}

	merkleRoot := computeSHA256MerkleRoot(merkleLeaves)

	return &PageChecksumReport{
		PageSize:          hdr.PageSize,
		PageCount:         totalPages,
		LivePageCount:     liveCount,
		FreelistPageCount: freeCount,
		PtrmapPageCount:   ptrmapCount,
		AutoVacuumMode:    avMode,
		MerkleRootSHA256:  hex.EncodeToString(merkleRoot[:]),
		LivePagesCRC32C:   liveCRCHasher.Sum32(),
		IntegrityOK:       integrityOK,
		IntegrityIssues:   reportedIssues,
		Pages:             digests,
	}, nil
}

func classifyAllPageRoles(p *pager, totalPages uint32, hdr Header) []string {
	roles := make([]string, totalPages+1)
	if totalPages >= 1 {
		roles[1] = "schema_root"
	}
	if hdr.LargestRootPage > 0 {
		for pg := uint32(2); pg <= totalPages; pg++ {
			if p.isPtrmapPage(pg) {
				roles[pg] = "ptrmap"
			}
		}
	}
	if entries, _, _, err := p.buildAuthoritativePtrmap(); err == nil {
		for pg := uint32(2); pg <= totalPages && int(pg) < len(entries); pg++ {
			if roles[pg] != "" {
				continue
			}
			switch entries[pg].typ {
			case ptrmapRootPage:
				roles[pg] = "btree_root"
			case ptrmapBTree:
				roles[pg] = "btree_node"
			case ptrmapOverflow1, ptrmapOverflow2:
				roles[pg] = "overflow"
			case ptrmapFreePage:
				roles[pg] = "freelist"
			}
		}
	}
	for pg := uint32(1); pg <= totalPages; pg++ {
		if roles[pg] == "" {
			roles[pg] = "unknown"
		}
	}
	return roles
}

func computeSHA256MerkleRoot(leaves [][32]byte) [32]byte {
	if len(leaves) == 0 {
		return sha256.Sum256(nil)
	}
	level := make([][32]byte, len(leaves))
	copy(level, leaves)
	var nodeBuf [65]byte
	nodeBuf[0] = 0x01
	for len(level) > 1 {
		nextLen := (len(level) + 1) / 2
		next := make([][32]byte, nextLen)
		for i := 0; i < len(level); i += 2 {
			left := level[i]
			right := left
			if i+1 < len(level) {
				right = level[i+1]
			}
			copy(nodeBuf[1:33], left[:])
			copy(nodeBuf[33:65], right[:])
			next[i/2] = sha256.Sum256(nodeBuf[:])
		}
		level = next
	}
	return level[0]
}

// ============================================================================
// 3. Streaming Two-Pointer Sort-Merge Equi-Join (MERGE JOIN)
// ============================================================================

type mergeOrderedAccessKind uint8

const (
	mergeAccessRowIDPK mergeOrderedAccessKind = iota + 1
	mergeAccessWithoutRowIDPK
	mergeAccessSecondaryIndex
)

type mergeSideSpec struct {
	slot       int
	meta       *joinTableMeta
	accessKind mergeOrderedAccessKind
	idx        *indexSchema
	covering   bool
	colIdx     int // -1 for rowid pseudo-column
	colName    string
	affinity   ColumnAffinity
	localWhere Expr
}

type sortMergeJoinPlan struct {
	left  mergeSideSpec
	right mergeSideSpec
}

func mergeAffinitiesOrderIsomorphic(a, b ColumnAffinity) bool {
	fam := func(aff ColumnAffinity) int {
		switch aff {
		case AffinityInteger, AffinityNumeric, AffinityReal:
			return 1
		case AffinityText:
			return 2
		default:
			return 3
		}
	}
	return fam(a) == fam(b)
}

func findOrderedMergeSideAccess(
	ctx context.Context,
	e *Engine,
	m *joinTableMeta,
	colIdx int,
	isRowID bool,
	localWhere Expr,
	params []NamedParam,
) (mergeSideSpec, bool) {
	if m == nil || m.kind != jtRegularTable || m.ts == nil {
		return mergeSideSpec{}, false
	}
	ts := m.ts

	// Resolve column name & affinity
	colName := "rowid"
	aff := AffinityInteger
	if !isRowID {
		if colIdx < 0 || colIdx >= len(ts.Columns) {
			return mergeSideSpec{}, false
		}
		colName = ts.Columns[colIdx].Name
		aff = ts.Columns[colIdx].Affinity
	}

	// 1. Explicit INDEXED BY hint must be honored if set.
	if m.hint.indexedBy != "" {
		if isRowID {
			return mergeSideSpec{}, false
		}
		for _, idx := range ts.Indexes {
			if strings.EqualFold(idx.Name, m.hint.indexedBy) {
				if len(idx.ColIndices) > 0 && idx.ColIndices[0] == colIdx && (len(idx.Desc) == 0 || !idx.Desc[0]) {
					if idx.IsPartial && !queryImpliesPartialPredicate(ts, m.ref.Alias, localWhere, idx.Where) {
						return mergeSideSpec{}, false
					}
					cov := !ts.WithoutRowID && isCoveringRowIDIndex(ts, idx, m.covSpec)
					return mergeSideSpec{
						slot:       m.origIdx,
						meta:       m,
						accessKind: mergeAccessSecondaryIndex,
						idx:        idx,
						covering:   cov,
						colIdx:     colIdx,
						colName:    colName,
						affinity:   aff,
						localWhere: localWhere,
					}, true
				}
				return mergeSideSpec{}, false
			}
		}
		return mergeSideSpec{}, false
	}

	// 2. Rowid / INTEGER PRIMARY KEY ordered B-Tree scan (works even if NOT INDEXED!)
	if !ts.WithoutRowID && (isRowID || colIdx == ts.RowIDColIdx) {
		return mergeSideSpec{
			slot:       m.origIdx,
			meta:       m,
			accessKind: mergeAccessRowIDPK,
			colIdx:     colIdx,
			colName:    colName,
			affinity:   AffinityInteger,
			localWhere: localWhere,
		}, true
	}

	if m.hint.notIndexed {
		return mergeSideSpec{}, false
	}

	// 3. WITHOUT ROWID clustered PRIMARY KEY leading ascending column
	if ts.WithoutRowID && len(ts.PKColIndices) > 0 && ts.PKColIndices[0] == colIdx {
		if len(ts.PKDesc) == 0 || !ts.PKDesc[0] {
			return mergeSideSpec{
				slot:       m.origIdx,
				meta:       m,
				accessKind: mergeAccessWithoutRowIDPK,
				colIdx:     colIdx,
				colName:    colName,
				affinity:   aff,
				localWhere: localWhere,
			}, true
		}
	}

	// 4. Secondary B-Tree index whose leading column is colIdx in ascending order
	var bestIdx *indexSchema
	bestCov := false
	for _, idx := range ts.Indexes {
		if len(idx.ColIndices) == 0 || idx.ColIndices[0] != colIdx {
			continue
		}
		if len(idx.Desc) > 0 && idx.Desc[0] {
			continue
		}
		if idx.IsPartial && !queryImpliesPartialPredicate(ts, m.ref.Alias, localWhere, idx.Where) {
			continue
		}
		cov := !ts.WithoutRowID && isCoveringRowIDIndex(ts, idx, m.covSpec)
		if bestIdx == nil || (cov && !bestCov) || (cov == bestCov && len(idx.ColIndices) < len(bestIdx.ColIndices)) {
			bestIdx = idx
			bestCov = cov
		}
	}
	if bestIdx != nil {
		return mergeSideSpec{
			slot:       m.origIdx,
			meta:       m,
			accessKind: mergeAccessSecondaryIndex,
			idx:        bestIdx,
			covering:   bestCov,
			colIdx:     colIdx,
			colName:    colName,
			affinity:   aff,
			localWhere: localWhere,
		}, true
	}

	_ = e
	_ = params
	return mergeSideSpec{}, false
}

func resolveSimpleSlotColumn(ctx context.Context, bindings []tableBinding, ex Expr) (slot int, colIdx int, isRowID bool, ok bool) {
	id, isID := ex.(*IdentExpr)
	if !isID {
		return -1, -1, false, false
	}
	s, isTrig, resolved := resolveBindingSlotForIdent(ctx, bindings, id)
	if !resolved || isTrig || s < 0 || s >= len(bindings) {
		return -1, -1, false, false
	}
	b := bindings[s]
	if b.schema == nil {
		return -1, -1, false, false
	}
	cLow := strings.ToLower(id.Name)
	if ci, exists := b.schema.ColIndex[cLow]; exists {
		if ci == b.schema.RowIDColIdx && !b.schema.WithoutRowID {
			return s, ci, true, true
		}
		return s, ci, false, true
	}
	if isRowIDPseudoCol(cLow) && !b.schema.WithoutRowID {
		return s, -1, true, true
	}
	return -1, -1, false, false
}

// planSortMergeJoinPair checks whether the leading pair (slotL, slotR) of an inner-join group
// should execute as a streaming two-pointer sort-merge equi-join.
func (e *Engine) planSortMergeJoinPair(
	ctx context.Context,
	metas []*joinTableMeta,
	bindings []tableBinding,
	slotL, slotR int,
	conjExprs []Expr,
	params []NamedParam,
) *sortMergeJoinPlan {
	mL := metas[slotL]
	mR := metas[slotR]
	if mL.kind != jtRegularTable || mR.kind != jtRegularTable {
		return nil
	}

	var localConjsL, localConjsR []Expr
	type eqCandidate struct {
		colL, colR       int
		isRowIDL, isRowIDR bool
	}
	var eqCands []eqCandidate

	for _, ce := range conjExprs {
		info := analyzeExprTableRefs(ctx, bindings, ce)
		if info.volatile {
			continue
		}
		if len(info.tables) == 1 {
			if info.tables[slotL] {
				localConjsL = append(localConjsL, ce)
			} else if info.tables[slotR] {
				localConjsR = append(localConjsR, ce)
			}
			continue
		}
		if len(info.tables) == 2 && info.tables[slotL] && info.tables[slotR] {
			if be, ok := ce.(*BinaryExpr); ok && be.Op == OpEq {
				s1, c1, r1, ok1 := resolveSimpleSlotColumn(ctx, bindings, be.Left)
				s2, c2, r2, ok2 := resolveSimpleSlotColumn(ctx, bindings, be.Right)
				if ok1 && ok2 {
					if s1 == slotL && s2 == slotR {
						eqCands = append(eqCands, eqCandidate{colL: c1, isRowIDL: r1, colR: c2, isRowIDR: r2})
					} else if s1 == slotR && s2 == slotL {
						eqCands = append(eqCands, eqCandidate{colL: c2, isRowIDL: r2, colR: c1, isRowIDR: r1})
					}
				}
			}
		}
	}

	if len(eqCands) == 0 {
		return nil
	}

	localWhereL := combineConjunctSlice(localConjsL)
	localWhereR := combineConjunctSlice(localConjsR)
	prefer := e.preferMergeJoinEnabled()

	for _, cand := range eqCands {
		specL, okL := findOrderedMergeSideAccess(ctx, e, mL, cand.colL, cand.isRowIDL, localWhereL, params)
		if !okL {
			continue
		}
		specR, okR := findOrderedMergeSideAccess(ctx, e, mR, cand.colR, cand.isRowIDR, localWhereR, params)
		if !okR {
			continue
		}
		if !mergeAffinitiesOrderIsomorphic(specL.affinity, specR.affinity) {
			continue
		}

		// If a single-table sargable predicate pins a DIFFERENT index on L or R (when prefer_merge_join is OFF),
		// let the selective index seek win unless prefer_merge_join is explicitly enabled.
		if !prefer {
			if localWhereL != nil || localWhereR != nil {
				continue
			}
			// Cost-based selection when prefer_merge_join == OFF:
			// Choose streaming sort-merge join when both sides are large multi-row non-unique secondary indexes
			// (M:N duplicate-key join with no selective single-table filter, avoiding O(N * log M + N*dup) random seeks).
			leftNonUnique := specL.accessKind == mergeAccessSecondaryIndex && specL.idx != nil && !specL.idx.Unique
			rightNonUnique := specR.accessKind == mergeAccessSecondaryIndex && specR.idx != nil && !specR.idx.Unique
			if !leftNonUnique || !rightNonUnique {
				continue
			}
			if baseTableCardinality(mL) < 256 || baseTableCardinality(mR) < 256 {
				continue
			}
		}

		return &sortMergeJoinPlan{
			left:  specL,
			right: specR,
		}
	}
	return nil
}

type mergeKeyRow struct {
	key   Value
	slice rowSlice
}

// btreeOrderedPullCursor streams (joinKey, rowSlice) tuples lazily page-by-page in ascending key order
// directly from B-Tree leaf pages without materializing the entire table in memory.
type btreeOrderedPullCursor struct {
	ctx        context.Context
	spec       mergeSideSpec
	pager      *pager
	bindings   []tableBinding
	filterEC   *evalContext
	pageStack  []btreeCursorFrame
	batch      []mergeKeyRow
	batchPos   int
	exhausted  bool
	curValid   bool
	curItem    mergeKeyRow
}

type btreeCursorFrame struct {
	pgno      uint32
	parsed    *parsedBTreePage
	cellIdx   int
	didRight  bool
}

func newBTreeOrderedPullCursor(
	ctx context.Context,
	spec mergeSideSpec,
	bindings []tableBinding,
	params []NamedParam,
	cteScope map[string]*materializedCTE,
) (*btreeOrderedPullCursor, error) {
	relEng := spec.meta.relEng
	rootPg := spec.meta.ts.RootPage
	if spec.accessKind == mergeAccessSecondaryIndex && spec.idx != nil {
		rootPg = spec.idx.RootPage
	}
	var fec *evalContext
	if spec.localWhere != nil {
		fec = &evalContext{
			ctx:      ctx,
			engine:   relEng,
			params:   params,
			bindings: bindings,
			cteScope: cteScope,
		}
	}
	cur := &btreeOrderedPullCursor{
		ctx:       ctx,
		spec:      spec,
		pager:     relEng.pager,
		bindings:  bindings,
		filterEC:  fec,
		pageStack: []btreeCursorFrame{{pgno: rootPg}},
	}
	if err := cur.advance(); err != nil {
		return nil, err
	}
	return cur, nil
}

func (c *btreeOrderedPullCursor) advance() error {
	for {
		if c.batchPos < len(c.batch) {
			item := c.batch[c.batchPos]
			c.batchPos++
			if item.key.IsNull() {
				continue
			}
			c.curItem = item
			c.curValid = true
			return nil
		}
		c.batch = c.batch[:0]
		c.batchPos = 0
		if c.exhausted {
			c.curValid = false
			return nil
		}
		if err := c.fillNextBatch(); err != nil {
			c.curValid = false
			return err
		}
	}
}

func (c *btreeOrderedPullCursor) acceptSlice(key Value, rs rowSlice) (bool, error) {
	if key.IsNull() {
		return false, nil
	}
	if c.filterEC != nil && c.spec.localWhere != nil {
		slices := make([]rowSlice, len(c.bindings))
		slices[c.spec.slot] = rs
		c.filterEC.row = &evalRow{slices: slices}
		fv, err := evalExpr(c.filterEC, c.spec.localWhere)
		if err != nil {
			return false, err
		}
		if !isTruthyWhere(fv) {
			return false, nil
		}
	}
	c.batch = append(c.batch, mergeKeyRow{key: key, slice: rs})
	return true, nil
}

func (c *btreeOrderedPullCursor) decodeRowIDSlice(rowid int64, local []byte, totalLen int, ovf uint32) (rowSlice, error) {
	full, err := c.pager.readFullPayload(local, totalLen, ovf)
	if err != nil {
		return rowSlice{}, err
	}
	vals, err := decodeTableRow(c.spec.meta.ts, rowid, full)
	if err != nil {
		return rowSlice{}, err
	}
	return rowSlice{rowid: rowid, hasRowID: true, values: vals}, nil
}

func (c *btreeOrderedPullCursor) materialiseIndexEntry(keys []Value) (Value, rowSlice, bool, error) {
	if len(keys) == 0 {
		return Value{}, rowSlice{}, false, nil
	}
	joinKey := keys[0]
	if joinKey.IsNull() {
		return Value{}, rowSlice{}, false, nil
	}
	ts := c.spec.meta.ts

	if c.spec.accessKind == mergeAccessWithoutRowIDPK {
		vals := decodeClusteredRow(ts, keys)
		return joinKey, rowSlice{values: vals}, true, nil
	}

	idx := c.spec.idx
	if !ts.WithoutRowID && c.spec.covering && c.spec.localWhere == nil {
		rid := keys[len(keys)-1].Int64()
		vals, err := reconstructRowFromCoveringIndex(ts, idx, keys, rid)
		if err != nil {
			return Value{}, rowSlice{}, false, err
		}
		return joinKey, rowSlice{rowid: rid, hasRowID: true, values: vals}, true, nil
	}

	if ts.WithoutRowID {
		pkTuple := extractPKFromWithoutRowIDSecondaryRecord(ts, idx, keys)
		var recVals []Value
		found := false
		err := c.pager.indexLookupEqual(ts.RootPage, pkTuple, ts.PKDesc, func(entryKeys []Value, _ int64) (bool, error) {
			recVals = entryKeys
			found = true
			return false, nil
		})
		if err != nil || !found {
			return Value{}, rowSlice{}, false, err
		}
		vals := decodeClusteredRow(ts, recVals)
		return joinKey, rowSlice{values: vals}, true, nil
	}

	rid := keys[len(keys)-1].Int64()
	payload, found, err := c.pager.tableGet(ts.RootPage, rid)
	if err != nil || !found {
		return Value{}, rowSlice{}, false, err
	}
	vals, err := decodeTableRow(ts, rid, payload)
	if err != nil {
		return Value{}, rowSlice{}, false, err
	}
	return joinKey, rowSlice{rowid: rid, hasRowID: true, values: vals}, true, nil
}

func (c *btreeOrderedPullCursor) fillNextBatch() error {
	isIdxTree := c.spec.accessKind != mergeAccessRowIDPK
	for len(c.pageStack) > 0 && len(c.batch) == 0 {
		if c.ctx != nil {
			if err := c.ctx.Err(); err != nil {
				return err
			}
		}
		top := &c.pageStack[len(c.pageStack)-1]
		if top.parsed == nil {
			pg, err := c.pager.parseBTreePage(top.pgno, isIdxTree)
			if err != nil {
				return err
			}
			top.parsed = pg
		}
		pg := top.parsed
		switch pg.pageType {
		case PageTypeLeafTable:
			for top.cellIdx < len(pg.tableLeaf) {
				cell := pg.tableLeaf[top.cellIdx]
				top.cellIdx++
				rs, err := c.decodeRowIDSlice(cell.rowid, cell.localPayload, cell.payloadLen, cell.overflowPage)
				if err != nil {
					return err
				}
				if _, err := c.acceptSlice(IntValue(cell.rowid), rs); err != nil {
					return err
				}
			}
			c.pageStack = c.pageStack[:len(c.pageStack)-1]

		case PageTypeInteriorTable:
			if top.cellIdx < len(pg.tableInterior) {
				childPg := pg.tableInterior[top.cellIdx].leftChild
				top.cellIdx++
				c.pageStack = append(c.pageStack, btreeCursorFrame{pgno: childPg})
			} else if !top.didRight {
				top.didRight = true
				c.pageStack = append(c.pageStack, btreeCursorFrame{pgno: pg.rightChild})
			} else {
				c.pageStack = c.pageStack[:len(c.pageStack)-1]
			}

		case PageTypeLeafIndex:
			for top.cellIdx < len(pg.indexLeaf) {
				ic := pg.indexLeaf[top.cellIdx]
				top.cellIdx++
				jk, rs, ok, err := c.materialiseIndexEntry(ic.keys)
				if err != nil {
					return err
				}
				if ok {
					if _, err := c.acceptSlice(jk, rs); err != nil {
						return err
					}
				}
			}
			c.pageStack = c.pageStack[:len(c.pageStack)-1]

		case PageTypeInteriorIndex:
			// In-order traversal of SQLite interior index page:
			// before visiting cell[i].entry, descend into cell[i].leftChild; after all cells, descend into rightChild.
			// Encode state using cellIdx: even = descend leftChild[i/2], odd = emit entry[i/2].
			n := len(pg.indexInterior)
			if top.cellIdx < 2*n {
				idx := top.cellIdx / 2
				if top.cellIdx%2 == 0 {
					top.cellIdx++
					c.pageStack = append(c.pageStack, btreeCursorFrame{pgno: pg.indexInterior[idx].leftChild})
				} else {
					top.cellIdx++
					jk, rs, ok, err := c.materialiseIndexEntry(pg.indexInterior[idx].entry.keys)
					if err != nil {
						return err
					}
					if ok {
						if _, err := c.acceptSlice(jk, rs); err != nil {
							return err
						}
					}
				}
			} else if !top.didRight {
				top.didRight = true
				c.pageStack = append(c.pageStack, btreeCursorFrame{pgno: pg.rightChild})
			} else {
				c.pageStack = c.pageStack[:len(c.pageStack)-1]
			}

		default:
			c.pageStack = c.pageStack[:len(c.pageStack)-1]
		}
	}
	if len(c.pageStack) == 0 && len(c.batch) == 0 {
		c.exhausted = true
	}
	return nil
}

func (e *Engine) execSortMergeJoinPair(
	ctx context.Context,
	plan *sortMergeJoinPlan,
	bindings []tableBinding,
	totalSlots int,
	stepFilters []Expr,
	params []NamedParam,
	cteScope map[string]*materializedCTE,
) ([]*evalRow, error) {
	curL, err := newBTreeOrderedPullCursor(ctx, plan.left, bindings, params, cteScope)
	if err != nil {
		return nil, err
	}
	curR, err := newBTreeOrderedPullCursor(ctx, plan.right, bindings, params, cteScope)
	if err != nil {
		return nil, err
	}

	evalEC := &evalContext{
		ctx:      ctx,
		engine:   e,
		params:   params,
		bindings: bindings,
		cteScope: cteScope,
	}

	var out []*evalRow
	var groupL, groupR []rowSlice

	for curL.curValid && curR.curValid {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		cmp := CompareValues(curL.curItem.key, curR.curItem.key)
		if cmp < 0 {
			if err := curL.advance(); err != nil {
				return nil, err
			}
			continue
		}
		if cmp > 0 {
			if err := curR.advance(); err != nil {
				return nil, err
			}
			continue
		}

		// Peer group match on key K (handles 1:1, 1:N, and M:N duplicate runs accurately).
		matchKey := curL.curItem.key
		groupL = groupL[:0]
		for curL.curValid && CompareValues(curL.curItem.key, matchKey) == 0 {
			groupL = append(groupL, curL.curItem.slice)
			if err := curL.advance(); err != nil {
				return nil, err
			}
		}

		groupR = groupR[:0]
		for curR.curValid && CompareValues(curR.curItem.key, matchKey) == 0 {
			groupR = append(groupR, curR.curItem.slice)
			if err := curR.advance(); err != nil {
				return nil, err
			}
		}

		for _, sl := range groupL {
			for _, sr := range groupR {
				slices := make([]rowSlice, totalSlots)
				slices[plan.left.slot] = sl
				slices[plan.right.slot] = sr
				cand := &evalRow{slices: slices}

				okRow := true
				for _, sf := range stepFilters {
					evalEC.row = cand
					fv, err := evalExpr(evalEC, sf)
					if err != nil {
						return nil, err
					}
					if !isTruthyWhere(fv) {
						okRow = false
						break
					}
				}
				if okRow {
					out = append(out, cand)
				}
			}
		}
	}

	return out, nil
}

func emitSortMergeJoinExplain(b *explainPlanBuilder, parentID int64, plan *sortMergeJoinPlan) {
	lblL := formatExplainTableLabel(plan.left.meta.ts.Name, plan.left.meta.ref.Alias)
	switch plan.left.accessKind {
	case mergeAccessRowIDPK:
		b.add(parentID, fmt.Sprintf("SCAN %s USING INTEGER PRIMARY KEY (MERGE JOIN)", lblL))
	case mergeAccessWithoutRowIDPK:
		b.add(parentID, fmt.Sprintf("SCAN %s USING PRIMARY KEY (MERGE JOIN)", lblL))
	case mergeAccessSecondaryIndex:
		cov := ""
		if plan.left.covering {
			cov = "COVERING "
		}
		b.add(parentID, fmt.Sprintf("SCAN %s USING %sINDEX %s (MERGE JOIN)", lblL, cov, plan.left.idx.Name))
	}

	lblR := formatExplainTableLabel(plan.right.meta.ts.Name, plan.right.meta.ref.Alias)
	switch plan.right.accessKind {
	case mergeAccessRowIDPK:
		b.add(parentID, fmt.Sprintf("SEARCH %s USING INTEGER PRIMARY KEY (rowid=?) (MERGE JOIN)", lblR))
	case mergeAccessWithoutRowIDPK:
		b.add(parentID, fmt.Sprintf("SEARCH %s USING PRIMARY KEY (%s=?) (MERGE JOIN)", lblR, plan.right.colName))
	case mergeAccessSecondaryIndex:
		cov := ""
		if plan.right.covering {
			cov = "COVERING "
		}
		b.add(parentID, fmt.Sprintf("SEARCH %s USING %sINDEX %s (%s=?) (MERGE JOIN)", lblR, cov, plan.right.idx.Name, plan.right.colName))
	}
}

// ============================================================================
// 4. 64-bit Split-Block Bloom-Filter + Hash Semi-Join & Null-Aware Anti-Join
// ============================================================================

type outerQueryScopeKey struct{}

type outerQueryScope struct {
	bindings []tableBinding
	row      *evalRow
	parent   *outerQueryScope
}

func withOuterQueryScope(ctx context.Context, ec *evalContext) context.Context {
	if ec == nil || len(ec.bindings) == 0 {
		return ctx
	}
	r := ec.row
	if r == nil && len(ec.groupRows) > 0 {
		r = ec.groupRows[0]
	}
	if r == nil {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	prev, _ := ctx.Value(outerQueryScopeKey{}).(*outerQueryScope)
	scope := &outerQueryScope{
		bindings: ec.bindings,
		row:      r,
		parent:   prev,
	}
	return context.WithValue(ctx, outerQueryScopeKey{}, scope)
}

func resolveIdentFromOuterScope(ctx context.Context, id *IdentExpr) (Value, ColumnAffinity, bool, error) {
	if ctx == nil {
		return Value{}, AffinityBlob, false, nil
	}
	cur, _ := ctx.Value(outerQueryScopeKey{}).(*outerQueryScope)
	for cur != nil {
		subEC := &evalContext{
			bindings: cur.bindings,
			row:      cur.row,
		}
		v, aff, ok, err := resolveIdentInBindingsOnly(subEC, id)
		if err != nil {
			return Value{}, AffinityBlob, false, err
		}
		if ok {
			return v, aff, true, nil
		}
		cur = cur.parent
	}
	return Value{}, AffinityBlob, false, nil
}

func resolveIdentInBindingsOnly(ec *evalContext, id *IdentExpr) (Value, ColumnAffinity, bool, error) {
	colLow := strings.ToLower(id.Name)
	row := ec.row
	if id.Table != "" {
		tLow := strings.ToLower(id.Table)
		for bi, b := range ec.bindings {
			if id.Schema != "" && b.schemaName != "" && !strings.EqualFold(id.Schema, b.schemaName) {
				continue
			}
			matchAlias := id.Schema == "" && b.alias != "" && strings.ToLower(b.alias) == tLow
			matchTable := b.alias == "" && strings.ToLower(b.tableName) == tLow
			if !matchAlias && !matchTable && strings.ToLower(b.tableName) != tLow {
				continue
			}
			if ci, ok := b.colIndex[colLow]; ok {
				if row == nil || bi >= len(row.slices) || row.slices[bi].isNullRow {
					return NullValue(), b.colAffinity(ci), true, nil
				}
				return row.slices[bi].values[ci], b.colAffinity(ci), true, nil
			}
			if isRowIDPseudoCol(colLow) && ((b.schema != nil && !b.schema.WithoutRowID) || b.isFTS || b.isRTree) {
				if row == nil || bi >= len(row.slices) || row.slices[bi].isNullRow || !row.slices[bi].hasRowID {
					return NullValue(), AffinityInteger, true, nil
				}
				return IntValue(row.slices[bi].rowid), AffinityInteger, true, nil
			}
			return Value{}, AffinityBlob, false, fmt.Errorf("%w: %s.%s", ErrNoSuchColumn, id.Table, id.Name)
		}
		return Value{}, AffinityBlob, false, nil
	}

	foundCount := 0
	var foundVal Value
	var foundAff ColumnAffinity
	for bi, b := range ec.bindings {
		if ci, ok := b.colIndex[colLow]; ok {
			foundCount++
			foundAff = b.colAffinity(ci)
			if row == nil || bi >= len(row.slices) || row.slices[bi].isNullRow {
				foundVal = NullValue()
			} else {
				foundVal = row.slices[bi].values[ci]
			}
		}
	}
	if foundCount == 1 {
		return foundVal, foundAff, true, nil
	}
	if foundCount > 1 {
		return Value{}, AffinityBlob, false, fmt.Errorf("sqlite: ambiguous column name: %s", id.Name)
	}
	if isRowIDPseudoCol(colLow) && len(ec.bindings) == 1 && ((ec.bindings[0].schema != nil && !ec.bindings[0].schema.WithoutRowID) || ec.bindings[0].isFTS || ec.bindings[0].isRTree) {
		if row == nil || len(row.slices) == 0 || row.slices[0].isNullRow || !row.slices[0].hasRowID {
			return NullValue(), AffinityInteger, true, nil
		}
		return IntValue(row.slices[0].rowid), AffinityInteger, true, nil
	}
	return Value{}, AffinityBlob, false, nil
}

// splitBlockBloomFilter is a cache-friendly 64-bit split-block Bloom filter:
// the upper 32 bits of the 64-bit key hash pick one 64-bit block, and 4 independent
// multiplicative salts set/probe 4 bit positions within that single 64-bit word.
type splitBlockBloomFilter struct {
	blocks []uint64
	mask   uint64
}

func newSplitBlockBloomFilter(expectedItems int) *splitBlockBloomFilter {
	if expectedItems < 16 {
		expectedItems = 16
	}
	// ~12 bits per item, rounded up to a power-of-2 number of 64-bit words.
	neededWords := (expectedItems*12 + 63) / 64
	if neededWords < 4 {
		neededWords = 4
	}
	pow2 := 4
	for pow2 < neededWords {
		pow2 <<= 1
	}
	return &splitBlockBloomFilter{
		blocks: make([]uint64, pow2),
		mask:   uint64(pow2 - 1),
	}
}

func hashCanonicalBytes64(b []byte) uint64 {
	// Fast FNV-1a + SplitMix64 avalanche finalizer (0 heap allocations).
	h := uint64(14695981039346656037)
	for _, c := range b {
		h ^= uint64(c)
		h *= 1099511628211
	}
	h ^= h >> 30
	h *= 0xbf58476d1ce4e5b9
	h ^= h >> 27
	h *= 0x94d049bb133111eb
	h ^= h >> 31
	return h
}

func bloomWordMask(h uint64) uint64 {
	const (
		c1 = 0x9e3779b97f4a7c15
		c2 = 0xbf58476d1ce4e5b9
		c3 = 0x94d049bb133111eb
		c4 = 0xd6e8feb86659fd93
	)
	b1 := (h * c1) >> 58
	b2 := (h * c2) >> 58
	b3 := (h * c3) >> 58
	b4 := (h * c4) >> 58
	return (uint64(1) << b1) | (uint64(1) << b2) | (uint64(1) << b3) | (uint64(1) << b4)
}

func (bf *splitBlockBloomFilter) insertHash(h uint64) {
	idx := (h >> 32) & bf.mask
	bf.blocks[idx] |= bloomWordMask(h)
}

func (bf *splitBlockBloomFilter) mayContainHash(h uint64) bool {
	idx := (h >> 32) & bf.mask
	m := bloomWordMask(h)
	return (bf.blocks[idx] & m) == m
}

type bloomJoinKind uint8

const (
	bloomSemiJoin          bloomJoinKind = iota + 1 // IN (...) or EXISTS (...)
	bloomAntiJoinNotIn                              // NOT IN (...) — SQL 3VL null-aware!
	bloomAntiJoinNotExists                          // NOT EXISTS (...) — outer NULL -> TRUE, inner NULL ignored!
)

type bloomKeyPair struct {
	outerExpr    Expr
	subExpr      Expr
	subColAff    ColumnAffinity // applied to outerExpr if outerExpr is non-Ident and subExpr is Ident
	outerColAff  ColumnAffinity // applied to subExpr if subExpr is non-Ident and outerExpr is Ident
	label        string
}

type bloomSemiAntiPlan struct {
	kind          bloomJoinKind
	keys          []bloomKeyPair
	execSubSelect *SelectStmt
	subTableLabel string
}

func (e *Engine) extractBloomSemiAntiPlans(
	ctx context.Context,
	outerBindings []tableBinding,
	where Expr,
	cteCols map[string][]string,
) (residualWhere Expr, plans []*bloomSemiAntiPlan) {
	if where == nil || !e.bloomJoinEnabled() || len(outerBindings) == 0 {
		return where, nil
	}

	conjs := splitConjuncts(where)
	var kept []Expr
	for _, conj := range conjs {
		if pl := e.tryBuildBloomSemiAntiPlan(ctx, outerBindings, conj, cteCols); pl != nil {
			plans = append(plans, pl)
		} else {
			kept = append(kept, conj)
		}
	}
	return combineConjunctSlice(kept), plans
}

func unwrapNotExistsExpr(ex Expr) (*SubqueryExpr, bool) {
	switch n := ex.(type) {
	case *SubqueryExpr:
		if n.Exists && n.Select != nil {
			return n, n.Not
		}
	case *UnaryExpr:
		if n.Op == OpNot {
			if sq, ok := n.Expr.(*SubqueryExpr); ok && sq.Exists && sq.Select != nil {
				return sq, !sq.Not
			}
		}
	}
	return nil, false
}

func (e *Engine) tryBuildBloomSemiAntiPlan(
	ctx context.Context,
	outerBindings []tableBinding,
	conj Expr,
	cteCols map[string][]string,
) *bloomSemiAntiPlan {
	// Case 1: `outerExpr [NOT] IN (SELECT subExpr FROM ...)`
	if inEx, ok := conj.(*InExpr); ok && inEx.Subquery != nil {
		if isRowValueExprNode(inEx.Expr) {
			return nil
		}
		sub := inEx.Subquery
		outerInfo := analyzeExprTableRefs(ctx, outerBindings, inEx.Expr)
		if outerInfo.volatile {
			return nil
		}
		// Ensure subquery itself is uncorrelated (does not reference outerBindings).
		subBindings, okSub := e.resolveSubqueryBindingsForDecorrelation(ctx, sub, cteCols)
		if !okSub {
			return nil
		}
		if selectHasOuterRefs(ctx, sub, subBindings, outerBindings) {
			return nil
		}
		kind := bloomSemiJoin
		if inEx.Not {
			kind = bloomAntiJoinNotIn
		}
		lbl := inferSubqueryTargetLabel(sub)
		keyLbl := formatExprSQL(inEx.Expr)
		return &bloomSemiAntiPlan{
			kind: kind,
			keys: []bloomKeyPair{{
				outerExpr: inEx.Expr,
				label:     keyLbl,
			}},
			execSubSelect: sub,
			subTableLabel: lbl,
		}
	}

	// Case 2: `[NOT] EXISTS (SELECT ... FROM sub WHERE sub.k = outer.k [AND <sub_local>])`
	sq, isNot := unwrapNotExistsExpr(conj)
	if sq == nil || sq.Select == nil {
		return nil
	}
	sub := sq.Select
	if len(sub.Compounds) > 0 || len(sub.GroupBy) > 0 || sub.HasGroupingSets || sub.Having != nil || sub.Qualify != nil || sub.Limit != nil || sub.Offset != nil || sub.From == nil {
		return nil
	}
	if sub.With != nil {
		return nil
	}
	for _, it := range sub.Items {
		if !it.Star && it.TableStar == "" && exprContainsAggregateOrWindow(it.Expr) {
			return nil
		}
	}

	subBindings, okSub := e.resolveSubqueryBindingsForDecorrelation(ctx, sub, cteCols)
	if !okSub || len(subBindings) == 0 {
		return nil
	}
	// Check that FROM/JOIN ON clauses inside sub do not reference outerBindings.
	for _, j := range sub.Joins {
		if j.On != nil && exprRefsOuterScope(ctx, j.On, subBindings, outerBindings) {
			return nil
		}
	}
	if sub.From.Subquery != nil && selectHasOuterRefs(ctx, sub.From.Subquery, subBindings, outerBindings) {
		return nil
	}
	for _, exprArg := range sub.From.TableFuncArgs {
		if exprRefsOuterScope(ctx, exprArg, subBindings, outerBindings) {
			return nil
		}
	}

	if sub.Where == nil {
		return nil
	}

	var keys []bloomKeyPair
	var localSubConjs []Expr

	for _, wConj := range splitConjuncts(sub.Where) {
		hasOuter := exprRefsOuterScope(ctx, wConj, subBindings, outerBindings)
		if !hasOuter {
			localSubConjs = append(localSubConjs, wConj)
			continue
		}
		// Must be an equality `subExpr = outerExpr` or `outerExpr = subExpr`
		be, isBin := wConj.(*BinaryExpr)
		if !isBin || be.Op != OpEq {
			return nil
		}
		kp, okKP := classifyCorrelatedEqPair(ctx, be.Left, be.Right, subBindings, outerBindings)
		if !okKP {
			return nil
		}
		keys = append(keys, kp)
	}

	if len(keys) == 0 {
		return nil
	}

	projItems := make([]SelectItem, len(keys))
	for i, kp := range keys {
		projItems[i] = SelectItem{
			Expr:     kp.subExpr,
			RawLabel: fmt.Sprintf("_k%d", i),
		}
	}
	rewritten := *sub
	rewritten.Distinct = false
	rewritten.Items = projItems
	rewritten.Where = combineConjunctSlice(localSubConjs)
	rewritten.OrderBy = nil

	kind := bloomSemiJoin
	if isNot {
		kind = bloomAntiJoinNotExists
	}
	return &bloomSemiAntiPlan{
		kind:          kind,
		keys:          keys,
		execSubSelect: &rewritten,
		subTableLabel: inferSubqueryTargetLabel(sub),
	}
}

func (e *Engine) resolveSubqueryBindingsForDecorrelation(
	ctx context.Context,
	sub *SelectStmt,
	cteCols map[string][]string,
) ([]tableBinding, bool) {
	if sub == nil || sub.From == nil {
		return nil, sub != nil && sub.From == nil
	}
	_, bindings, err := e.buildJoinTableMetas(ctx, sub, nil, nil, cteCols, true)
	if err != nil {
		return nil, false
	}
	return bindings, true
}

func inferSubqueryTargetLabel(sub *SelectStmt) string {
	if sub != nil && sub.From != nil && sub.From.Name != "" {
		return formatExplainTableLabel(sub.From.Name, sub.From.Alias)
	}
	return "subquery"
}

func exprContainsAggregateOrWindow(ex Expr) bool {
	if ex == nil {
		return false
	}
	switch n := ex.(type) {
	case *WindowExpr:
		return true
	case *FuncCallExpr:
		switch n.Name {
		case "COUNT", "SUM", "TOTAL", "AVG", "MIN", "MAX", "GROUP_CONCAT", "STRING_AGG", "JSON_GROUP_ARRAY", "JSON_GROUP_OBJECT":
			if n.Name == "MIN" || n.Name == "MAX" {
				if len(n.Args) <= 1 {
					return true
				}
			} else {
				return true
			}
		}
		for _, a := range n.Args {
			if exprContainsAggregateOrWindow(a) {
				return true
			}
		}
	case *BinaryExpr:
		return exprContainsAggregateOrWindow(n.Left) || exprContainsAggregateOrWindow(n.Right)
	case *UnaryExpr:
		return exprContainsAggregateOrWindow(n.Expr)
	case *CastExpr:
		return exprContainsAggregateOrWindow(n.Expr)
	case *CaseExpr:
		if exprContainsAggregateOrWindow(n.Operand) || exprContainsAggregateOrWindow(n.Else) {
			return true
		}
		for _, w := range n.Whens {
			if exprContainsAggregateOrWindow(w.Cond) || exprContainsAggregateOrWindow(w.Then) {
				return true
			}
		}
	}
	return false
}

func classifyIdentScope(
	ctx context.Context,
	id *IdentExpr,
	subBindings []tableBinding,
	outerBindings []tableBinding,
) (inSub bool, inOuter bool, aff ColumnAffinity) {
	if slot, isTrig, ok := resolveBindingSlotForIdent(ctx, subBindings, id); ok && !isTrig && slot >= 0 {
		return true, false, identAffinityInBinding(subBindings[slot], id.Name)
	}
	if slot, isTrig, ok := resolveBindingSlotForIdent(ctx, outerBindings, id); ok && !isTrig && slot >= 0 {
		return false, true, identAffinityInBinding(outerBindings[slot], id.Name)
	}
	return false, false, AffinityBlob
}

func identAffinityInBinding(b tableBinding, colName string) ColumnAffinity {
	cLow := strings.ToLower(colName)
	if ci, ok := b.colIndex[cLow]; ok {
		return b.colAffinity(ci)
	}
	if isRowIDPseudoCol(cLow) {
		return AffinityInteger
	}
	return AffinityBlob
}

func exprScopeUsage(
	ctx context.Context,
	ex Expr,
	subBindings []tableBinding,
	outerBindings []tableBinding,
) (usesSub, usesOuter, volatileOrSubq bool) {
	var walk func(e Expr)
	walk = func(e Expr) {
		if e == nil || volatileOrSubq {
			return
		}
		switch n := e.(type) {
		case *IdentExpr:
			isS, isO, _ := classifyIdentScope(ctx, n, subBindings, outerBindings)
			if isS {
				usesSub = true
			} else if isO {
				usesOuter = true
			} else {
				// Unresolvable identifier: abort decorrelation safely so normal execution reports any error.
				volatileOrSubq = true
			}
		case *SubqueryExpr:
			volatileOrSubq = true
		case *InExpr:
			if n.Subquery != nil {
				volatileOrSubq = true
				return
			}
			walk(n.Expr)
			for _, it := range n.List {
				walk(it)
			}
		case *RowValueExpr:
			for _, el := range n.Elems {
				walk(el)
			}
		case *BinaryExpr:
			walk(n.Left)
			walk(n.Right)
		case *UnaryExpr:
			walk(n.Expr)
		case *IsNullExpr:
			walk(n.Expr)
		case *BetweenExpr:
			walk(n.Expr)
			walk(n.Low)
			walk(n.High)
		case *LikeExpr:
			walk(n.Expr)
			walk(n.Pattern)
			walk(n.Escape)
		case *CastExpr:
			walk(n.Expr)
		case *FuncCallExpr:
			if n.Name == "RANDOM" || n.Name == "RANDOMBLOB" || n.Name == "CHANGES" || n.Name == "TOTAL_CHANGES" || n.Name == "LAST_INSERT_ROWID" {
				volatileOrSubq = true
				return
			}
			for _, a := range n.Args {
				walk(a)
			}
		case *CaseExpr:
			walk(n.Operand)
			for _, w := range n.Whens {
				walk(w.Cond)
				walk(w.Then)
			}
			walk(n.Else)
		}
	}
	walk(ex)
	return
}

func exprRefsOuterScope(ctx context.Context, ex Expr, subBindings, outerBindings []tableBinding) bool {
	_, usesOuter, vol := exprScopeUsage(ctx, ex, subBindings, outerBindings)
	return usesOuter || vol
}

func selectHasOuterRefs(ctx context.Context, sub *SelectStmt, subBindings, outerBindings []tableBinding) bool {
	if sub == nil {
		return false
	}
	if len(sub.Compounds) > 0 || sub.With != nil {
		return true
	}
	for _, it := range sub.Items {
		if !it.Star && it.TableStar == "" {
			if _, uo, vol := exprScopeUsage(ctx, it.Expr, subBindings, outerBindings); uo || vol {
				return true
			}
		}
	}
	if sub.Where != nil {
		if _, uo, vol := exprScopeUsage(ctx, sub.Where, subBindings, outerBindings); uo || vol {
			return true
		}
	}
	if sub.Having != nil {
		if _, uo, vol := exprScopeUsage(ctx, sub.Having, subBindings, outerBindings); uo || vol {
			return true
		}
	}
	if sub.Qualify != nil {
		if _, uo, vol := exprScopeUsage(ctx, sub.Qualify, subBindings, outerBindings); uo || vol {
			return true
		}
	}
	for _, j := range sub.Joins {
		if j.On != nil {
			if _, uo, vol := exprScopeUsage(ctx, j.On, subBindings, outerBindings); uo || vol {
				return true
			}
		}
	}
	return false
}

func classifyCorrelatedEqPair(
	ctx context.Context,
	left, right Expr,
	subBindings, outerBindings []tableBinding,
) (bloomKeyPair, bool) {
	ls, lo, lvol := exprScopeUsage(ctx, left, subBindings, outerBindings)
	rs, ro, rvol := exprScopeUsage(ctx, right, subBindings, outerBindings)
	if lvol || rvol {
		return bloomKeyPair{}, false
	}

	var subEx, outerEx Expr
	if ls && !lo && !rs && ro {
		subEx, outerEx = left, right
	} else if !ls && lo && rs && !ro {
		subEx, outerEx = right, left
	} else {
		return bloomKeyPair{}, false
	}

	var subAff, outerAff ColumnAffinity
	if sid, ok := subEx.(*IdentExpr); ok {
		_, _, subAff = classifyIdentScope(ctx, sid, subBindings, outerBindings)
	}
	if oid, ok := outerEx.(*IdentExpr); ok {
		_, _, outerAff = classifyIdentScope(ctx, oid, subBindings, outerBindings)
	}

	lbl := formatExprSQL(subEx)
	if sid, ok := subEx.(*IdentExpr); ok {
		lbl = sid.Name
	}
	return bloomKeyPair{
		outerExpr:   outerEx,
		subExpr:     subEx,
		subColAff:   subAff,
		outerColAff: outerAff,
		label:       lbl,
	}, true
}

func (e *Engine) applyBloomSemiAntiPlans(
	ctx context.Context,
	outerBindings []tableBinding,
	workingRows []*evalRow,
	plans []*bloomSemiAntiPlan,
	params []NamedParam,
	cteScope map[string]*materializedCTE,
) ([]*evalRow, error) {
	if len(plans) == 0 || len(workingRows) == 0 {
		return workingRows, nil
	}

	outerEC := &evalContext{
		ctx:      ctx,
		engine:   e,
		params:   params,
		bindings: outerBindings,
		cteScope: cteScope,
	}

	for _, pl := range plans {
		if len(workingRows) == 0 {
			break
		}
		qr, err := e.execSelectWithCTEs(ctx, pl.execSubSelect, params, cteScope)
		if err != nil {
			return nil, err
		}
		if pl.kind != bloomSemiJoin && pl.kind != bloomAntiJoinNotExists && len(qr.Columns) != 1 {
			return nil, fmt.Errorf("%w: subquery in IN must return 1 column, got %d", ErrSyntax, len(qr.Columns))
		}
		if pl.kind == bloomSemiJoin && pl.keys[0].subExpr == nil && len(qr.Columns) != 1 {
			return nil, fmt.Errorf("%w: subquery in IN must return 1 column, got %d", ErrSyntax, len(qr.Columns))
		}

		subEmpty := len(qr.Rows) == 0
		subHasNull := false

		// Fast short-circuits for empty / NULL-containing subqueries:
		if pl.kind == bloomSemiJoin && subEmpty {
			return nil, nil
		}

		if pl.kind == bloomAntiJoinNotIn {
			if subEmpty {
				// SQL rule: `x NOT IN ()` is TRUE for ALL outer rows (even when x IS NULL!).
				// Still evaluate outerExpr to surface any runtime expression errors cleanly.
				for _, r := range workingRows {
					outerEC.row = r
					if _, err := evalExpr(outerEC, pl.keys[0].outerExpr); err != nil {
						return nil, err
					}
				}
				continue
			}
			for _, subRow := range qr.Rows {
				if len(subRow) > 0 && subRow[0].IsNull() {
					subHasNull = true
					break
				}
			}
			if subHasNull {
				// SQL 3VL rule: if subquery has ANY NULL value, `x NOT IN (..., NULL)` is FALSE (if matched)
				// or UNKNOWN (if unmatched) — NEVER TRUE in WHERE!
				for _, r := range workingRows {
					outerEC.row = r
					if _, err := evalExpr(outerEC, pl.keys[0].outerExpr); err != nil {
						return nil, err
					}
				}
				return nil, nil
			}
		}

		if pl.kind == bloomAntiJoinNotExists && subEmpty {
			// `NOT EXISTS (empty)` is TRUE for all outer rows!
			continue
		}

		bloom := newSplitBlockBloomFilter(len(qr.Rows))
		exactSet := make(map[string]struct{}, len(qr.Rows))
		var keyBuf [96]byte

		for _, subRow := range qr.Rows {
			hasNullKey := false
			buf := keyBuf[:0]
			for ki := range pl.keys {
				if ki >= len(subRow) || subRow[ki].IsNull() {
					hasNullKey = true
					break
				}
				val := subRow[ki]
				// Match evalBinaryExpr affinity rule when subExpr is non-Ident and outerExpr is Ident.
				if pl.keys[ki].subExpr != nil {
					if _, subIsID := pl.keys[ki].subExpr.(*IdentExpr); !subIsID && pl.keys[ki].outerColAff != AffinityBlob {
						val = ApplyAffinity(val, pl.keys[ki].outerColAff)
					}
				}
				buf = appendCanonicalEqKey(buf, val)
			}
			if hasNullKey {
				continue
			}
			h := hashCanonicalBytes64(buf)
			bloom.insertHash(h)
			exactSet[string(buf)] = struct{}{}
		}

		if pl.kind == bloomSemiJoin && len(exactSet) == 0 {
			return nil, nil
		}

		kept := make([]*evalRow, 0, len(workingRows))
		for _, r := range workingRows {
			outerEC.row = r
			hasOuterNull := false
			buf := keyBuf[:0]
			for ki, kp := range pl.keys {
				ov, err := evalExpr(outerEC, kp.outerExpr)
				if err != nil {
					return nil, err
				}
				if ov.IsNull() {
					hasOuterNull = true
					// Continue evaluating remaining key exprs only if needed for errors.
					continue
				}
				if kp.subExpr != nil {
					if _, outerIsID := kp.outerExpr.(*IdentExpr); !outerIsID && kp.subColAff != AffinityBlob {
						ov = ApplyAffinity(ov, kp.subColAff)
					}
				}
				_ = ki
				if !hasOuterNull {
					buf = appendCanonicalEqKey(buf, ov)
				}
			}

			switch pl.kind {
			case bloomSemiJoin:
				if hasOuterNull {
					continue
				}
				h := hashCanonicalBytes64(buf)
				if bloom.mayContainHash(h) {
					if _, exists := exactSet[string(buf)]; exists {
						kept = append(kept, r)
					}
				}

			case bloomAntiJoinNotIn:
				// subEmpty and subHasNull already handled above:
				// here sub is non-empty with zero NULLs -> outer NULL evaluates to UNKNOWN (filtered out!).
				if hasOuterNull {
					continue
				}
				h := hashCanonicalBytes64(buf)
				if !bloom.mayContainHash(h) {
					kept = append(kept, r)
				} else if _, exists := exactSet[string(buf)]; !exists {
					kept = append(kept, r)
				}

			case bloomAntiJoinNotExists:
				// SQL rule: if outer key IS NULL, `sub.y = NULL` is UNKNOWN for all sub rows,
				// so 0 rows match the subquery WHERE -> NOT EXISTS evaluates to TRUE!
				if hasOuterNull {
					kept = append(kept, r)
					continue
				}
				h := hashCanonicalBytes64(buf)
				if !bloom.mayContainHash(h) {
					kept = append(kept, r)
				} else if _, exists := exactSet[string(buf)]; !exists {
					kept = append(kept, r)
				}
			}
		}
		workingRows = kept
	}

	return workingRows, nil
}

func (e *Engine) emitBloomSemiAntiExplain(
	ctx context.Context,
	b *explainPlanBuilder,
	parentID int64,
	plans []*bloomSemiAntiPlan,
	params []NamedParam,
	cteScope map[string]bool,
	cteCols map[string][]string,
) error {
	for _, pl := range plans {
		conds := make([]string, len(pl.keys))
		for i, kp := range pl.keys {
			conds[i] = kp.label + "=?"
		}
		joinOp := "USING BLOOM HASH SEMI JOIN"
		if pl.kind != bloomSemiJoin {
			joinOp = "USING BLOOM HASH ANTI JOIN"
		}
		detail := fmt.Sprintf("SEARCH %s %s (%s)", pl.subTableLabel, joinOp, strings.Join(conds, " AND "))
		nodeID := b.add(parentID, detail)
		if pl.execSubSelect != nil {
			if err := e.explainSelectIntoWithCols(ctx, b, nodeID, pl.execSubSelect, params, cteScope, cteCols); err != nil {
				return err
			}
		}
	}
	return nil
}
