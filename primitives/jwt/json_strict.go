package jwt

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
)

// Default resource limits for compact JWT parsing and JSON validation.
const (
	DefaultMaxTokenBytes   = 16 * 1024 // 16 KiB total compact token string
	DefaultMaxHeaderBytes  = 4 * 1024  // 4 KiB decoded JOSE header JSON
	DefaultMaxPayloadBytes = 12 * 1024 // 12 KiB decoded claims payload JSON
	DefaultMaxJSONDepth    = 16        // Maximum nested object/array depth
)

// ParseLimits configures resource bounds enforced before cryptographic or
// claim processing begins. Zero or negative fields fall back to safe defaults.
type ParseLimits struct {
	MaxTokenBytes   int
	MaxHeaderBytes  int
	MaxPayloadBytes int
	MaxJSONDepth    int
}

func (l ParseLimits) effective() ParseLimits {
	out := l
	if out.MaxTokenBytes <= 0 {
		out.MaxTokenBytes = DefaultMaxTokenBytes
	}
	if out.MaxHeaderBytes <= 0 {
		out.MaxHeaderBytes = DefaultMaxHeaderBytes
	}
	if out.MaxPayloadBytes <= 0 {
		out.MaxPayloadBytes = DefaultMaxPayloadBytes
	}
	if out.MaxJSONDepth <= 0 {
		out.MaxJSONDepth = DefaultMaxJSONDepth
	}
	return out
}

// Header represents a JWS JOSE protected header (RFC 7515 Section 4.1).
// Security-sensitive embedded key headers (jwk, jku, x5c, x5u) are parsed so
// that the validator can deterministically detect and reject them unless an
// explicit trust hook is configured.
type Header struct {
	Alg  Algorithm      `json:"alg"`
	Typ  string         `json:"typ,omitempty"`
	Cty  string         `json:"cty,omitempty"`
	KID  string         `json:"kid,omitempty"`
	Crit []string       `json:"crit,omitempty"`
	JKU  string         `json:"jku,omitempty"`
	JWK  map[string]any `json:"jwk,omitempty"`
	X5U  string         `json:"x5u,omitempty"`
	X5C  []string       `json:"x5c,omitempty"`
	X5T  string         `json:"x5t,omitempty"`
	X5TS string         `json:"x5t#S256,omitempty"`

	// Extra holds any additional custom header parameters when preserved.
	Extra map[string]any `json:"-"`
}

// standardJOSEHeaderNames lists standard RFC 7515 / RFC 7519 header parameter
// names that MUST NOT appear inside the "crit" list per RFC 7515 Section 4.1.11.
var standardJOSEHeaderNames = map[string]struct{}{
	"alg":      {},
	"jku":      {},
	"jwk":      {},
	"kid":      {},
	"x5u":      {},
	"x5c":      {},
	"x5t":      {},
	"x5t#S256": {},
	"typ":      {},
	"cty":      {},
	"crit":     {},
}

// splitCompactToken splits a 3-segment JWS Compact Serialization string
// ("header.payload.signature") and enforces token size and segment rules.
// Five-segment JWE tokens are explicitly identified and rejected with
// ErrNestedTokenUnsupported.
func splitCompactToken(token string, limits ParseLimits) (headerB64, payloadB64, sigB64 string, signingInputEnd int, err error) {
	limits = limits.effective()
	if len(token) == 0 {
		return "", "", "", 0, wrapError(ErrMalformedToken, "empty token")
	}
	if len(token) > limits.MaxTokenBytes {
		return "", "", "", 0, wrapError(ErrTokenTooLarge, fmt.Sprintf("token length %d exceeds max %d", len(token), limits.MaxTokenBytes))
	}

	d1 := strings.IndexByte(token, '.')
	if d1 <= 0 {
		return "", "", "", 0, wrapError(ErrMalformedToken, "missing first segment delimiter")
	}
	rest := token[d1+1:]
	d2Rel := strings.IndexByte(rest, '.')
	if d2Rel <= 0 {
		return "", "", "", 0, wrapError(ErrMalformedToken, "missing second segment delimiter")
	}
	d2 := d1 + 1 + d2Rel
	sigPart := token[d2+1:]
	if len(sigPart) == 0 {
		return "", "", "", 0, wrapError(ErrMalformedToken, "empty signature segment")
	}
	if strings.IndexByte(sigPart, '.') >= 0 {
		if strings.Count(token, ".") == 4 {
			return "", "", "", 0, wrapError(ErrNestedTokenUnsupported, "5-segment JWE compact serialization is not supported")
		}
		return "", "", "", 0, wrapError(ErrMalformedToken, "unexpected extra segment delimiter")
	}

	return token[:d1], token[d1+1 : d2], sigPart, d2, nil
}

func base64URLSixBit(c byte) byte {
	switch {
	case c >= 'A' && c <= 'Z':
		return c - 'A'
	case c >= 'a' && c <= 'z':
		return c - 'a' + 26
	case c >= '0' && c <= '9':
		return c - '0' + 52
	case c == '-':
		return 62
	case c == '_':
		return 63
	default:
		return 0xFF
	}
}

// decodeStrictBase64URL decodes an unpadded RFC 7515 Base64URL string while
// rejecting padding ('='), whitespace, invalid alphabet bytes, invalid
// lengths (len%4 == 1), and non-canonical non-zero trailing pad bits.
func decodeStrictBase64URL(s string, maxDecodedBytes int) ([]byte, error) {
	n := len(s)
	if n == 0 {
		return nil, wrapError(ErrNonCanonicalBase64URL, "empty Base64URL segment")
	}
	rem := n % 4
	if rem == 1 {
		return nil, wrapError(ErrNonCanonicalBase64URL, "invalid Base64URL length (mod 4 == 1)")
	}
	decodedLen := base64.RawURLEncoding.DecodedLen(n)
	if maxDecodedBytes > 0 && decodedLen > maxDecodedBytes {
		return nil, wrapError(ErrTokenTooLarge, fmt.Sprintf("decoded segment length %d exceeds max %d", decodedLen, maxDecodedBytes))
	}

	for i := 0; i < n; i++ {
		if base64URLSixBit(s[i]) == 0xFF {
			return nil, wrapError(ErrNonCanonicalBase64URL, "invalid character or padding in Base64URL segment")
		}
	}

	if rem == 2 {
		if base64URLSixBit(s[n-1])&0x0F != 0 {
			return nil, wrapError(ErrNonCanonicalBase64URL, "non-zero trailing bits in 2-char Base64URL quantum")
		}
	} else if rem == 3 {
		if base64URLSixBit(s[n-1])&0x03 != 0 {
			return nil, wrapError(ErrNonCanonicalBase64URL, "non-zero trailing bits in 3-char Base64URL quantum")
		}
	}

	out := make([]byte, decodedLen)
	written, err := base64.RawURLEncoding.Decode(out, []byte(s))
	if err != nil || written != decodedLen {
		return nil, wrapError(ErrNonCanonicalBase64URL, "Base64URL decode failed")
	}
	return out, nil
}

// checkStrictJSONObject scans data in-place with zero heap allocations in the
// common case (<= 24 keys per object and no backslash escapes in key names) to
// verify that data is a single top-level JSON object within maxDepth and with
// no duplicate keys at any nesting level. If collectTop is true, it returns the
// top-level member map.
func checkStrictJSONObject(data []byte, maxDepth int, collectTop bool) (map[string]json.RawMessage, error) {
	if maxDepth <= 0 {
		maxDepth = DefaultMaxJSONDepth
	}
	pos := skipJSONWS(data, 0)
	if pos >= len(data) || data[pos] != '{' {
		return nil, wrapError(ErrMalformedToken, "JSON segment must start with '{'")
	}

	var topMap map[string]json.RawMessage
	if collectTop {
		topMap = make(map[string]json.RawMessage, 8)
	}

	nextPos, err := scanJSONObjectBytes(data, pos, 1, maxDepth, topMap)
	if err != nil {
		return nil, err
	}
	endPos := skipJSONWS(data, nextPos)
	if endPos != len(data) {
		return nil, wrapError(ErrMalformedToken, "trailing data after top-level JSON object")
	}
	return topMap, nil
}

// validateStrictJSONObject validates data and returns the top-level member map.
func validateStrictJSONObject(data []byte, maxDepth int) (map[string]json.RawMessage, error) {
	return checkStrictJSONObject(data, maxDepth, true)
}

func skipJSONWS(data []byte, i int) int {
	for i < len(data) {
		c := data[i]
		if c != ' ' && c != '\t' && c != '\r' && c != '\n' {
			break
		}
		i++
	}
	return i
}

type jsonKeyEntry struct {
	raw       []byte // Raw inner bytes of string literal (without outer quotes)
	unescaped string // Populated only when raw contains '\\'
}

func scanJSONObjectBytes(data []byte, pos, depth, maxDepth int, topOut map[string]json.RawMessage) (int, error) {
	if depth > maxDepth {
		return 0, wrapError(ErrJSONDepthExceeded, fmt.Sprintf("JSON depth exceeds %d", maxDepth))
	}
	pos = skipJSONWS(data, pos+1) // skip '{'
	if pos < len(data) && data[pos] == '}' {
		return pos + 1, nil
	}

	var stackKeys [24]jsonKeyEntry
	keys := stackKeys[:0]

	for {
		pos = skipJSONWS(data, pos)
		if pos >= len(data) || data[pos] != '"' {
			return 0, wrapError(ErrMalformedToken, "expected JSON object key string")
		}
		strEnd, hasEscape, err := scanJSONStringBytes(data, pos)
		if err != nil {
			return 0, err
		}
		rawKey := data[pos+1 : strEnd-1]
		var unescapedKey string
		if hasEscape {
			if err := json.Unmarshal(data[pos:strEnd], &unescapedKey); err != nil {
				return 0, wrapError(ErrMalformedToken, "invalid escaped JSON key")
			}
		}

		// Check duplicate keys in current object.
		for idx := range keys {
			prev := &keys[idx]
			var dup bool
			if !hasEscape && prev.unescaped == "" {
				dup = bytes.Equal(rawKey, prev.raw)
			} else {
				curStr := unescapedKey
				if curStr == "" {
					curStr = string(rawKey)
				}
				prevStr := prev.unescaped
				if prevStr == "" {
					prevStr = string(prev.raw)
				}
				dup = curStr == prevStr
			}
			if dup {
				keyName := unescapedKey
				if keyName == "" {
					keyName = string(rawKey)
				}
				return 0, wrapClaimError(ErrDuplicateJSONMember, keyName, "duplicate JSON member name")
			}
		}
		keys = append(keys, jsonKeyEntry{raw: rawKey, unescaped: unescapedKey})

		pos = skipJSONWS(data, strEnd)
		if pos >= len(data) || data[pos] != ':' {
			return 0, wrapError(ErrMalformedToken, "expected ':' after JSON object key")
		}
		valStart := skipJSONWS(data, pos+1)
		valEnd, err := scanJSONValueBytes(data, valStart, depth, maxDepth)
		if err != nil {
			return 0, err
		}

		if topOut != nil {
			keyStr := unescapedKey
			if keyStr == "" {
				keyStr = string(rawKey)
			}
			topOut[keyStr] = json.RawMessage(data[valStart:valEnd])
		}

		pos = skipJSONWS(data, valEnd)
		if pos >= len(data) {
			return 0, wrapError(ErrMalformedToken, "unterminated JSON object")
		}
		if data[pos] == '}' {
			return pos + 1, nil
		}
		if data[pos] != ',' {
			return 0, wrapError(ErrMalformedToken, "expected ',' or '}' in JSON object")
		}
		pos++
	}
}

func scanJSONArrayBytes(data []byte, pos, depth, maxDepth int) (int, error) {
	if depth > maxDepth {
		return 0, wrapError(ErrJSONDepthExceeded, fmt.Sprintf("JSON depth exceeds %d", maxDepth))
	}
	pos = skipJSONWS(data, pos+1) // skip '['
	if pos < len(data) && data[pos] == ']' {
		return pos + 1, nil
	}
	for {
		pos = skipJSONWS(data, pos)
		valEnd, err := scanJSONValueBytes(data, pos, depth, maxDepth)
		if err != nil {
			return 0, err
		}
		pos = skipJSONWS(data, valEnd)
		if pos >= len(data) {
			return 0, wrapError(ErrMalformedToken, "unterminated JSON array")
		}
		if data[pos] == ']' {
			return pos + 1, nil
		}
		if data[pos] != ',' {
			return 0, wrapError(ErrMalformedToken, "expected ',' or ']' in JSON array")
		}
		pos++
	}
}

func scanJSONValueBytes(data []byte, pos, depth, maxDepth int) (int, error) {
	if pos >= len(data) {
		return 0, wrapError(ErrMalformedToken, "unexpected end of JSON input")
	}
	switch data[pos] {
	case '{':
		return scanJSONObjectBytes(data, pos, depth+1, maxDepth, nil)
	case '[':
		return scanJSONArrayBytes(data, pos, depth+1, maxDepth)
	case '"':
		end, _, err := scanJSONStringBytes(data, pos)
		return end, err
	case 't':
		if pos+4 <= len(data) && string(data[pos:pos+4]) == "true" {
			return pos + 4, nil
		}
		return 0, wrapError(ErrMalformedToken, "invalid JSON literal")
	case 'f':
		if pos+5 <= len(data) && string(data[pos:pos+5]) == "false" {
			return pos + 5, nil
		}
		return 0, wrapError(ErrMalformedToken, "invalid JSON literal")
	case 'n':
		if pos+4 <= len(data) && string(data[pos:pos+4]) == "null" {
			return pos + 4, nil
		}
		return 0, wrapError(ErrMalformedToken, "invalid JSON literal")
	default:
		if (data[pos] >= '0' && data[pos] <= '9') || data[pos] == '-' {
			return scanJSONNumberBytes(data, pos)
		}
		return 0, wrapError(ErrMalformedToken, "unexpected character in JSON value")
	}
}

func scanJSONStringBytes(data []byte, pos int) (endPos int, hasEscape bool, err error) {
	i := pos + 1
	for i < len(data) {
		c := data[i]
		if c == '"' {
			return i + 1, hasEscape, nil
		}
		if c == '\\' {
			hasEscape = true
			i += 2
			continue
		}
		if c < 0x20 {
			return 0, false, wrapError(ErrMalformedToken, "unescaped control character in JSON string")
		}
		i++
	}
	return 0, false, wrapError(ErrMalformedToken, "unterminated JSON string")
}

func scanJSONNumberBytes(data []byte, pos int) (int, error) {
	i := pos
	if data[i] == '-' {
		i++
		if i >= len(data) || data[i] < '0' || data[i] > '9' {
			return 0, wrapError(ErrMalformedToken, "invalid negative JSON number")
		}
	}
	for i < len(data) {
		c := data[i]
		if (c >= '0' && c <= '9') || c == '.' || c == 'e' || c == 'E' || c == '+' || c == '-' {
			i++
		} else {
			break
		}
	}
	return i, nil
}

// parseAndValidateHeader decodes and strictly validates a JWS protected header.
func parseAndValidateHeader(headerB64 string, limits ParseLimits, supportedCrit []string) (Header, error) {
	limits = limits.effective()
	rawHeader, err := decodeStrictBase64URL(headerB64, limits.MaxHeaderBytes)
	if err != nil {
		return Header{}, err
	}
	topMap, err := checkStrictJSONObject(rawHeader, limits.MaxJSONDepth, true)
	if err != nil {
		return Header{}, err
	}

	var hdr Header
	if err := json.Unmarshal(rawHeader, &hdr); err != nil {
		return Header{}, wrapError(ErrInvalidHeader, "unable to decode JOSE header fields")
	}

	algRaw, hasAlg := topMap["alg"]
	if !hasAlg || len(algRaw) < 2 || algRaw[0] != '"' {
		return Header{}, wrapError(ErrInvalidHeader, "missing or non-string 'alg' header parameter")
	}
	if hdr.Alg.IsNone() {
		return Header{}, ErrNoneAlgorithmDisallowed
	}
	if !hdr.Alg.Valid() {
		return Header{}, wrapError(ErrUnsupportedAlgorithm, string(hdr.Alg))
	}

	if strings.EqualFold(strings.TrimSpace(hdr.Cty), "JWT") {
		return Header{}, wrapError(ErrNestedTokenUnsupported, "nested JWTs (cty=JWT) are not supported")
	}

	if hdr.JKU != "" || hdr.JWK != nil || hdr.X5U != "" || len(hdr.X5C) > 0 {
		return Header{}, ErrEmbeddedKeyDisallowed
	}
	if _, hasJWK := topMap["jwk"]; hasJWK {
		return Header{}, ErrEmbeddedKeyDisallowed
	}
	if _, hasJKU := topMap["jku"]; hasJKU {
		return Header{}, ErrEmbeddedKeyDisallowed
	}
	if _, hasX5C := topMap["x5c"]; hasX5C {
		return Header{}, ErrEmbeddedKeyDisallowed
	}
	if _, hasX5U := topMap["x5u"]; hasX5U {
		return Header{}, ErrEmbeddedKeyDisallowed
	}

	if _, hasCrit := topMap["crit"]; hasCrit {
		if len(hdr.Crit) == 0 {
			return Header{}, wrapError(ErrUnsupportedCriticalHeader, "'crit' header array must not be empty")
		}
		seenCrit := make(map[string]struct{}, len(hdr.Crit))
		for _, ext := range hdr.Crit {
			if ext == "" {
				return Header{}, wrapError(ErrUnsupportedCriticalHeader, "'crit' header contains empty parameter name")
			}
			if _, isStd := standardJOSEHeaderNames[ext]; isStd {
				return Header{}, wrapError(ErrUnsupportedCriticalHeader, fmt.Sprintf("'crit' must not contain standard header parameter %q", ext))
			}
			if _, dup := seenCrit[ext]; dup {
				return Header{}, wrapError(ErrUnsupportedCriticalHeader, fmt.Sprintf("duplicate 'crit' entry %q", ext))
			}
			seenCrit[ext] = struct{}{}
			if _, presentInHeader := topMap[ext]; !presentInHeader {
				return Header{}, wrapError(ErrUnsupportedCriticalHeader, fmt.Sprintf("'crit' parameter %q is not present in header", ext))
			}
			if !containsString(supportedCrit, ext) {
				return Header{}, wrapError(ErrUnsupportedCriticalHeader, fmt.Sprintf("unsupported critical header extension %q", ext))
			}
		}
	}

	for k, v := range topMap {
		if _, isStd := standardJOSEHeaderNames[k]; !isStd {
			if hdr.Extra == nil {
				hdr.Extra = make(map[string]any)
			}
			var decoded any
			if err := json.Unmarshal(v, &decoded); err == nil {
				hdr.Extra[k] = decoded
			}
		}
	}

	return hdr, nil
}

func containsString(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}
