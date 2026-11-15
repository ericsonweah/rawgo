package auth

import (
	"bytes"
	"crypto"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math"
	"math/big"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	// MaxCBORBytes bounds untrusted WebAuthn and ISO/IEC 18013-5 CBOR payloads to prevent memory-exhaustion DoS.
	MaxCBORBytes = 64 * 1024
	// MaxCBORDepth bounds nested CBOR arrays, maps, and semantic tags.
	MaxCBORDepth = 16
	// MaxCBORItems bounds elements in any single CBOR array or map.
	MaxCBORItems = 256

	// RFC 8949 / RFC 8943 CBOR semantic tag numbers used by ISO/IEC 18013-5 mdoc credentials.
	CBORTagDateTimeString   uint64 = 0    // RFC 8949 §3.4.1 standard date/time string (RFC 3339)
	CBORTagEncodedCBORBytes uint64 = 24   // RFC 8949 §3.4.5.1 embedded CBOR data item (0xd8 0x18 <bstr>)
	CBORTagFullDate         uint64 = 1004 // RFC 8943 full-date string ("YYYY-MM-DD")

	// COSE algorithm identifiers per IANA COSE Algorithms registry.
	COSEAlgES256 int64 = -7
	COSEAlgEdDSA int64 = -8
	COSEAlgRS256 int64 = -257

	// WebAuthn authenticatorData bit flags (WebAuthn L3 §6.1).
	AuthDataFlagUP byte = 0x01 // User Present
	AuthDataFlagUV byte = 0x04 // User Verified
	AuthDataFlagBE byte = 0x08 // Backup Eligible
	AuthDataFlagBS byte = 0x10 // Backup State
	AuthDataFlagAT byte = 0x40 // Attested Credential Data Included
	AuthDataFlagED byte = 0x80 // Extension Data Included
)

// CBORTag represents an RFC 8949 Major Type 6 tagged data item (for example,
// Tag 24 EncodedCBORBytes `0xd8 0x18 <bstr>`, Tag 0 tdate, or Tag 1004 full-date).
type CBORTag struct {
	Number  uint64
	Content any
}

// CBORMapEntry stores a single key/value pair from a decoded RFC 8949 CBOR map.
// Storing entries in a slice avoids Go runtime panics when adversarial inputs supply
// unhashable map keys (such as byte strings, arrays, or nested maps).
type CBORMapEntry struct {
	Key   any
	Value any
}

// CBORMap represents a decoded RFC 8949 CBOR map with safe typed accessors.
type CBORMap struct {
	Entries []CBORMapEntry
}

// Len returns the number of entries in the CBOR map.
func (m *CBORMap) Len() int {
	if m == nil {
		return 0
	}
	return len(m.Entries)
}

// GetString looks up a text-string key in m.
func (m *CBORMap) GetString(key string) (any, bool) {
	if m == nil {
		return nil, false
	}
	for _, e := range m.Entries {
		if ks, ok := e.Key.(string); ok && ks == key {
			return e.Value, true
		}
	}
	return nil, false
}

// GetInt looks up an integer key in m (used by COSE_Key parameter labels such as 1, 3, -1, -2, -3).
func (m *CBORMap) GetInt(key int64) (any, bool) {
	if m == nil {
		return nil, false
	}
	for _, e := range m.Entries {
		if ki, ok := cborAsInt64(e.Key); ok && ki == key {
			return e.Value, true
		}
	}
	return nil, false
}

func cborAsInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case int64:
		return n, true
	case uint64:
		if n <= math.MaxInt64 {
			return int64(n), true
		}
	case int:
		return int64(n), true
	}
	return 0, false
}

// DecodeCBOR decodes a single RFC 8949 CBOR item and rejects any trailing unparsed bytes.
func DecodeCBOR(data []byte) (any, error) {
	val, consumed, err := DecodeCBORPrefix(data)
	if err != nil {
		return nil, err
	}
	if consumed != len(data) {
		return nil, ErrPasskeyInvalidAttestation
	}
	return val, nil
}

// DecodeCBORPrefix decodes a single RFC 8949 CBOR item from the start of data and returns
// the decoded value alongside the exact byte offset consumed.
func DecodeCBORPrefix(data []byte) (any, int, error) {
	if len(data) == 0 || len(data) > MaxCBORBytes {
		return nil, 0, ErrPasskeyInvalidAttestation
	}
	r := &cborReader{data: data}
	val, err := r.readItem(0)
	if err != nil {
		return nil, 0, err
	}
	return val, r.pos, nil
}

type cborReader struct {
	data       []byte
	pos        int
	totalItems int
}

func (r *cborReader) readByte() (byte, error) {
	if r.pos >= len(r.data) {
		return 0, ErrPasskeyInvalidAttestation
	}
	b := r.data[r.pos]
	r.pos++
	return b, nil
}

func (r *cborReader) readBytes(n int) ([]byte, error) {
	if n < 0 || r.pos+n > len(r.data) {
		return nil, ErrPasskeyInvalidAttestation
	}
	out := make([]byte, n)
	copy(out, r.data[r.pos:r.pos+n])
	r.pos += n
	return out, nil
}

func (r *cborReader) readUintArg(addInfo byte) (uint64, error) {
	switch {
	case addInfo < 24:
		return uint64(addInfo), nil
	case addInfo == 24:
		b, err := r.readByte()
		if err != nil {
			return 0, err
		}
		return uint64(b), nil
	case addInfo == 25:
		raw, err := r.readBytes(2)
		if err != nil {
			return 0, err
		}
		return uint64(binary.BigEndian.Uint16(raw)), nil
	case addInfo == 26:
		raw, err := r.readBytes(4)
		if err != nil {
			return 0, err
		}
		return uint64(binary.BigEndian.Uint32(raw)), nil
	case addInfo == 27:
		raw, err := r.readBytes(8)
		if err != nil {
			return 0, err
		}
		return binary.BigEndian.Uint64(raw), nil
	default:
		// Indefinite-length (31) and reserved values (28..30) are rejected per CTAP2/WebAuthn deterministic CBOR rules.
		return 0, ErrPasskeyInvalidAttestation
	}
}

func (r *cborReader) readItem(depth int) (any, error) {
	if depth > MaxCBORDepth {
		return nil, ErrPasskeyInvalidAttestation
	}
	r.totalItems++
	if r.totalItems > MaxCBORItems*8 {
		return nil, ErrPasskeyInvalidAttestation
	}

	ib, err := r.readByte()
	if err != nil {
		return nil, err
	}
	major := ib >> 5
	addInfo := ib & 0x1f

	switch major {
	case 0: // Unsigned integer
		u, err := r.readUintArg(addInfo)
		if err != nil {
			return nil, err
		}
		if u <= math.MaxInt64 {
			return int64(u), nil
		}
		return u, nil

	case 1: // Negative integer (-1 - u)
		u, err := r.readUintArg(addInfo)
		if err != nil {
			return nil, err
		}
		if u > math.MaxInt64 {
			return nil, ErrPasskeyInvalidAttestation
		}
		return -1 - int64(u), nil

	case 2: // Byte string
		u, err := r.readUintArg(addInfo)
		if err != nil || u > uint64(len(r.data)-r.pos) {
			return nil, ErrPasskeyInvalidAttestation
		}
		return r.readBytes(int(u))

	case 3: // Text string
		u, err := r.readUintArg(addInfo)
		if err != nil || u > uint64(len(r.data)-r.pos) {
			return nil, ErrPasskeyInvalidAttestation
		}
		raw, err := r.readBytes(int(u))
		if err != nil || !utf8.Valid(raw) {
			return nil, ErrPasskeyInvalidAttestation
		}
		return string(raw), nil

	case 4: // Array
		u, err := r.readUintArg(addInfo)
		if err != nil || u > MaxCBORItems {
			return nil, ErrPasskeyInvalidAttestation
		}
		arr := make([]any, int(u))
		for i := 0; i < int(u); i++ {
			item, err := r.readItem(depth + 1)
			if err != nil {
				return nil, err
			}
			arr[i] = item
		}
		return arr, nil

	case 5: // Map
		u, err := r.readUintArg(addInfo)
		if err != nil || u > MaxCBORItems {
			return nil, ErrPasskeyInvalidAttestation
		}
		entries := make([]CBORMapEntry, 0, int(u))
		for i := 0; i < int(u); i++ {
			k, err := r.readItem(depth + 1)
			if err != nil {
				return nil, err
			}
			v, err := r.readItem(depth + 1)
			if err != nil {
				return nil, err
			}
			for _, prev := range entries {
				if cborKeysEqual(prev.Key, k) {
					return nil, ErrPasskeyInvalidAttestation
				}
			}
			entries = append(entries, CBORMapEntry{Key: k, Value: v})
		}
		return &CBORMap{Entries: entries}, nil

	case 6: // Semantic tag (RFC 8949 §3.4)
		tagNum, err := r.readUintArg(addInfo)
		if err != nil {
			return nil, err
		}
		content, err := r.readItem(depth + 1)
		if err != nil {
			return nil, err
		}
		return CBORTag{Number: tagNum, Content: content}, nil

	case 7: // Simple values & booleans
		switch addInfo {
		case 20:
			return false, nil
		case 21:
			return true, nil
		case 22, 23:
			return nil, nil
		default:
			return nil, ErrPasskeyInvalidAttestation
		}

	default:
		return nil, ErrPasskeyInvalidAttestation
	}
}

func cborKeysEqual(a, b any) bool {
	if ai, ok := cborAsInt64(a); ok {
		if bi, ok2 := cborAsInt64(b); ok2 {
			return ai == bi
		}
		return false
	}
	if as, ok := a.(string); ok {
		if bs, ok2 := b.(string); ok2 {
			return as == bs
		}
		return false
	}
	if ab, ok := a.([]byte); ok {
		if bb, ok2 := b.([]byte); ok2 {
			return bytes.Equal(ab, bb)
		}
		return false
	}
	return false
}

// EncodeCBOR encodes basic Go values (integers, strings, []byte, bool, nil, slices,
// CBORTag, map[string]any, map[int64]any, and *CBORMap) into canonical RFC 8949 deterministic CBOR.
func EncodeCBOR(v any) ([]byte, error) {
	var buf bytes.Buffer
	if err := encodeCBORValue(&buf, v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeCBORHeader(buf *bytes.Buffer, major byte, n uint64) {
	prefix := major << 5
	switch {
	case n < 24:
		buf.WriteByte(prefix | byte(n))
	case n <= math.MaxUint8:
		buf.WriteByte(prefix | 24)
		buf.WriteByte(byte(n))
	case n <= math.MaxUint16:
		buf.WriteByte(prefix | 25)
		var b [2]byte
		binary.BigEndian.PutUint16(b[:], uint16(n))
		buf.Write(b[:])
	case n <= math.MaxUint32:
		buf.WriteByte(prefix | 26)
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], uint32(n))
		buf.Write(b[:])
	default:
		buf.WriteByte(prefix | 27)
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], n)
		buf.Write(b[:])
	}
}

func encodeCBORValue(buf *bytes.Buffer, v any) error {
	switch val := v.(type) {
	case nil:
		buf.WriteByte(0xf6)
	case bool:
		if val {
			buf.WriteByte(0xf5)
		} else {
			buf.WriteByte(0xf4)
		}
	case int:
		return encodeCBORInt64(buf, int64(val))
	case int8:
		return encodeCBORInt64(buf, int64(val))
	case int16:
		return encodeCBORInt64(buf, int64(val))
	case int32:
		return encodeCBORInt64(buf, int64(val))
	case int64:
		return encodeCBORInt64(buf, val)
	case uint:
		writeCBORHeader(buf, 0, uint64(val))
	case uint8:
		writeCBORHeader(buf, 0, uint64(val))
	case uint16:
		writeCBORHeader(buf, 0, uint64(val))
	case uint32:
		writeCBORHeader(buf, 0, uint64(val))
	case uint64:
		writeCBORHeader(buf, 0, val)
	case []byte:
		writeCBORHeader(buf, 2, uint64(len(val)))
		buf.Write(val)
	case string:
		writeCBORHeader(buf, 3, uint64(len(val)))
		buf.WriteString(val)
	case []string:
		writeCBORHeader(buf, 4, uint64(len(val)))
		for _, elem := range val {
			writeCBORHeader(buf, 3, uint64(len(elem)))
			buf.WriteString(elem)
		}
	case []any:
		writeCBORHeader(buf, 4, uint64(len(val)))
		for _, elem := range val {
			if err := encodeCBORValue(buf, elem); err != nil {
				return err
			}
		}
	case [][]byte:
		writeCBORHeader(buf, 4, uint64(len(val)))
		for _, elem := range val {
			writeCBORHeader(buf, 2, uint64(len(elem)))
			buf.Write(elem)
		}
	case CBORTag:
		writeCBORHeader(buf, 6, val.Number)
		return encodeCBORValue(buf, val.Content)
	case *CBORTag:
		if val == nil {
			buf.WriteByte(0xf6)
			return nil
		}
		writeCBORHeader(buf, 6, val.Number)
		return encodeCBORValue(buf, val.Content)
	case *CBORMap:
		if val == nil {
			writeCBORHeader(buf, 5, 0)
			return nil
		}
		return encodeCBOREntries(buf, val.Entries)
	case map[string]any:
		entries := make([]CBORMapEntry, 0, len(val))
		for k, item := range val {
			entries = append(entries, CBORMapEntry{Key: k, Value: item})
		}
		return encodeCBOREntries(buf, entries)
	case map[int64]any:
		entries := make([]CBORMapEntry, 0, len(val))
		for k, item := range val {
			entries = append(entries, CBORMapEntry{Key: k, Value: item})
		}
		return encodeCBOREntries(buf, entries)
	default:
		return fmt.Errorf("cbor: unsupported type %T", v)
	}
	return nil
}

func encodeCBORInt64(buf *bytes.Buffer, n int64) error {
	if n >= 0 {
		writeCBORHeader(buf, 0, uint64(n))
		return nil
	}
	writeCBORHeader(buf, 1, uint64(-1-n))
	return nil
}

func encodeCBOREntries(buf *bytes.Buffer, entries []CBORMapEntry) error {
	type encodedPair struct {
		keyBytes []byte
		valBytes []byte
	}
	pairs := make([]encodedPair, 0, len(entries))
	for _, e := range entries {
		kb, err := EncodeCBOR(e.Key)
		if err != nil {
			return err
		}
		vb, err := EncodeCBOR(e.Value)
		if err != nil {
			return err
		}
		pairs = append(pairs, encodedPair{keyBytes: kb, valBytes: vb})
	}
	// RFC 8949 §4.2.1 deterministic map key ordering: bytewise lexicographic order of encoded keys.
	sort.Slice(pairs, func(i, j int) bool {
		return bytes.Compare(pairs[i].keyBytes, pairs[j].keyBytes) < 0
	})
	writeCBORHeader(buf, 5, uint64(len(pairs)))
	for _, p := range pairs {
		buf.Write(p.keyBytes)
		buf.Write(p.valBytes)
	}
	return nil
}

// ParsedAuthenticatorData holds the parsed fields of a WebAuthn authenticatorData buffer.
type ParsedAuthenticatorData struct {
	Raw                  []byte
	RPIDHash             [32]byte
	Flags                byte
	UserPresent          bool
	UserVerified         bool
	BackupEligible       bool
	BackupState          bool
	HasAttestedCredData  bool
	HasExtensions        bool
	SignCount            uint32
	AAGUID               string
	CredentialID         []byte
	CredentialPublicKey  []byte
	ParsedCOSEPublicKey  *ParsedCOSEKey
}

// ParseAuthenticatorData parses and validates a binary WebAuthn authenticatorData structure.
func ParseAuthenticatorData(raw []byte) (*ParsedAuthenticatorData, error) {
	if len(raw) < 37 || len(raw) > MaxCBORBytes {
		return nil, ErrPasskeyInvalidAttestation
	}
	out := &ParsedAuthenticatorData{
		Raw:                 bytes.Clone(raw),
		Flags:               raw[32],
		UserPresent:         (raw[32] & AuthDataFlagUP) != 0,
		UserVerified:        (raw[32] & AuthDataFlagUV) != 0,
		BackupEligible:      (raw[32] & AuthDataFlagBE) != 0,
		BackupState:         (raw[32] & AuthDataFlagBS) != 0,
		HasAttestedCredData: (raw[32] & AuthDataFlagAT) != 0,
		HasExtensions:       (raw[32] & AuthDataFlagED) != 0,
		SignCount:           binary.BigEndian.Uint32(raw[33:37]),
	}
	copy(out.RPIDHash[:], raw[:32])

	// WebAuthn L3 §6.1: BS MUST NOT be 1 if BE is 0.
	if !out.BackupEligible && out.BackupState {
		return nil, ErrPasskeyInvalidAttestation
	}

	offset := 37
	if out.HasAttestedCredData {
		if len(raw) < offset+18 {
			return nil, ErrPasskeyInvalidAttestation
		}
		aaguidBytes := raw[offset : offset+16]
		out.AAGUID = formatUUID(aaguidBytes)
		offset += 16

		credIDLen := int(binary.BigEndian.Uint16(raw[offset : offset+2]))
		offset += 2
		if credIDLen <= 0 || credIDLen > 1023 || len(raw) < offset+credIDLen+1 {
			return nil, ErrPasskeyInvalidAttestation
		}
		out.CredentialID = bytes.Clone(raw[offset : offset+credIDLen])
		offset += credIDLen

		coseObj, consumed, err := DecodeCBORPrefix(raw[offset:])
		if err != nil {
			return nil, ErrPasskeyInvalidAttestation
		}
		coseBytes := bytes.Clone(raw[offset : offset+consumed])
		coseMap, ok := coseObj.(*CBORMap)
		if !ok {
			return nil, ErrPasskeyInvalidAttestation
		}
		parsedKey, err := parseCOSEPublicKeyMap(coseMap, coseBytes)
		if err != nil {
			return nil, err
		}
		out.CredentialPublicKey = coseBytes
		out.ParsedCOSEPublicKey = parsedKey
		offset += consumed
	}

	if out.HasExtensions {
		if offset >= len(raw) {
			return nil, ErrPasskeyInvalidAttestation
		}
		extObj, consumed, err := DecodeCBORPrefix(raw[offset:])
		if err != nil {
			return nil, ErrPasskeyInvalidAttestation
		}
		if _, ok := extObj.(*CBORMap); !ok {
			return nil, ErrPasskeyInvalidAttestation
		}
		offset += consumed
	}

	if offset != len(raw) {
		return nil, ErrPasskeyInvalidAttestation
	}
	return out, nil
}

func formatUUID(b []byte) string {
	if len(b) != 16 {
		return "00000000-0000-0000-0000-000000000000"
	}
	h := hex.EncodeToString(b)
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

// ParsedCOSEKey represents a validated COSE_Key public key (ES256, EdDSA, or RS256).
type ParsedCOSEKey struct {
	Alg   int64
	Raw   []byte
	ecdsa *ecdsa.PublicKey
	ed255 ed25519.PublicKey
	rsa   *rsa.PublicKey
}

// ParseCOSEPublicKey decodes and validates a COSE_Key byte slice.
func ParseCOSEPublicKey(raw []byte) (*ParsedCOSEKey, error) {
	decoded, err := DecodeCBOR(raw)
	if err != nil {
		return nil, ErrPasskeyInvalidAttestation
	}
	m, ok := decoded.(*CBORMap)
	if !ok {
		return nil, ErrPasskeyInvalidAttestation
	}
	return parseCOSEPublicKeyMap(m, bytes.Clone(raw))
}

func parseCOSEPublicKeyMap(m *CBORMap, raw []byte) (*ParsedCOSEKey, error) {
	ktyVal, ok := m.GetInt(1)
	if !ok {
		return nil, ErrPasskeyInvalidAttestation
	}
	kty, ok := cborAsInt64(ktyVal)
	if !ok {
		return nil, ErrPasskeyInvalidAttestation
	}
	algVal, ok := m.GetInt(3)
	if !ok {
		return nil, ErrPasskeyInvalidAttestation
	}
	alg, ok := cborAsInt64(algVal)
	if !ok {
		return nil, ErrPasskeyInvalidAttestation
	}

	switch alg {
	case COSEAlgES256:
		// kty=2 (EC2), crv=1 (P-256), -2=x (32B), -3=y (32B)
		if kty != 2 {
			return nil, ErrPasskeyInvalidAttestation
		}
		crvVal, ok := m.GetInt(-1)
		if !ok {
			return nil, ErrPasskeyInvalidAttestation
		}
		crv, ok := cborAsInt64(crvVal)
		if !ok || crv != 1 {
			return nil, ErrPasskeyInvalidAttestation
		}
		xBytes, ok1 := getCBORBytes(m, -2)
		yBytes, ok2 := getCBORBytes(m, -3)
		if !ok1 || !ok2 || len(xBytes) != 32 || len(yBytes) != 32 {
			return nil, ErrPasskeyInvalidAttestation
		}
		uncompressed := make([]byte, 65)
		uncompressed[0] = 0x04
		copy(uncompressed[1:33], xBytes)
		copy(uncompressed[33:65], yBytes)
		// Validate point is on NIST P-256 curve and not infinity via crypto/ecdh.
		if _, err := ecdh.P256().NewPublicKey(uncompressed); err != nil {
			return nil, ErrPasskeyInvalidAttestation
		}
		pub := &ecdsa.PublicKey{
			Curve: elliptic.P256(),
			X:     new(big.Int).SetBytes(xBytes),
			Y:     new(big.Int).SetBytes(yBytes),
		}
		return &ParsedCOSEKey{Alg: alg, Raw: raw, ecdsa: pub}, nil

	case COSEAlgEdDSA:
		// kty=1 (OKP), crv=6 (Ed25519), -2=x (32B)
		if kty != 1 {
			return nil, ErrPasskeyInvalidAttestation
		}
		crvVal, ok := m.GetInt(-1)
		if !ok {
			return nil, ErrPasskeyInvalidAttestation
		}
		crv, ok := cborAsInt64(crvVal)
		if !ok || crv != 6 {
			return nil, ErrPasskeyInvalidAttestation
		}
		xBytes, ok := getCBORBytes(m, -2)
		if !ok || len(xBytes) != ed25519.PublicKeySize {
			return nil, ErrPasskeyInvalidAttestation
		}
		return &ParsedCOSEKey{Alg: alg, Raw: raw, ed255: ed25519.PublicKey(bytes.Clone(xBytes))}, nil

	case COSEAlgRS256:
		// kty=3 (RSA), -1=n (>=256B), -2=e
		if kty != 3 {
			return nil, ErrPasskeyInvalidAttestation
		}
		nBytes, ok1 := getCBORBytes(m, -1)
		eBytes, ok2 := getCBORBytes(m, -2)
		if !ok1 || !ok2 || len(nBytes) < 256 || len(nBytes) > 1024 || len(eBytes) == 0 || len(eBytes) > 4 {
			return nil, ErrPasskeyInvalidAttestation
		}
		eBig := new(big.Int).SetBytes(eBytes)
		if !eBig.IsInt64() {
			return nil, ErrPasskeyInvalidAttestation
		}
		eInt := int(eBig.Int64())
		if eInt < 65537 || eInt%2 == 0 {
			return nil, ErrPasskeyInvalidAttestation
		}
		pub := &rsa.PublicKey{
			N: new(big.Int).SetBytes(nBytes),
			E: eInt,
		}
		return &ParsedCOSEKey{Alg: alg, Raw: raw, rsa: pub}, nil

	default:
		return nil, ErrPasskeyInvalidAttestation
	}
}

func getCBORBytes(m *CBORMap, key int64) ([]byte, bool) {
	v, ok := m.GetInt(key)
	if !ok {
		return nil, false
	}
	b, ok := v.([]byte)
	return b, ok
}

// Verify checks signature over signedData (authenticatorData || sha256(clientDataJSON)) using k.
func (k *ParsedCOSEKey) Verify(signedData, signature []byte) error {
	if k == nil || len(signature) == 0 {
		return ErrPasskeySignatureInvalid
	}
	switch k.Alg {
	case COSEAlgES256:
		sum := sha256.Sum256(signedData)
		if !ecdsa.VerifyASN1(k.ecdsa, sum[:], signature) {
			return ErrPasskeySignatureInvalid
		}
		return nil
	case COSEAlgEdDSA:
		if len(signature) != ed25519.SignatureSize || !ed25519.Verify(k.ed255, signedData, signature) {
			return ErrPasskeySignatureInvalid
		}
		return nil
	case COSEAlgRS256:
		sum := sha256.Sum256(signedData)
		if err := rsa.VerifyPKCS1v15(k.rsa, crypto.SHA256, sum[:], signature); err != nil {
			return ErrPasskeySignatureInvalid
		}
		return nil
	default:
		return ErrPasskeySignatureInvalid
	}
}

// ParsedAttestation holds a verified WebAuthn attestationObject.
type ParsedAttestation struct {
	Format   string
	AuthData *ParsedAuthenticatorData
}

// ParseAndVerifyAttestationObject decodes an attestationObject CBOR map, parses authenticatorData,
// and verifies "none" or "packed" (self or x5c) attestation statements.
func ParseAndVerifyAttestationObject(raw []byte, clientDataHash [32]byte) (*ParsedAttestation, error) {
	decoded, err := DecodeCBOR(raw)
	if err != nil {
		return nil, ErrPasskeyInvalidAttestation
	}
	root, ok := decoded.(*CBORMap)
	if !ok {
		return nil, ErrPasskeyInvalidAttestation
	}
	fmtVal, ok := root.GetString("fmt")
	if !ok {
		return nil, ErrPasskeyInvalidAttestation
	}
	attFmt, ok := fmtVal.(string)
	if !ok {
		return nil, ErrPasskeyInvalidAttestation
	}
	authDataVal, ok := root.GetString("authData")
	if !ok {
		return nil, ErrPasskeyInvalidAttestation
	}
	authDataBytes, ok := authDataVal.([]byte)
	if !ok {
		return nil, ErrPasskeyInvalidAttestation
	}
	attStmtVal, ok := root.GetString("attStmt")
	if !ok {
		return nil, ErrPasskeyInvalidAttestation
	}
	attStmt, ok := attStmtVal.(*CBORMap)
	if !ok {
		return nil, ErrPasskeyInvalidAttestation
	}

	authData, err := ParseAuthenticatorData(authDataBytes)
	if err != nil {
		return nil, err
	}
	if !authData.HasAttestedCredData || authData.ParsedCOSEPublicKey == nil {
		return nil, ErrPasskeyInvalidAttestation
	}

	switch attFmt {
	case "none":
		if attStmt.Len() != 0 {
			return nil, ErrPasskeyInvalidAttestation
		}
	case "packed":
		algVal, ok := attStmt.GetString("alg")
		if !ok {
			return nil, ErrPasskeyInvalidAttestation
		}
		alg, ok := cborAsInt64(algVal)
		if !ok {
			return nil, ErrPasskeyInvalidAttestation
		}
		sigVal, ok := attStmt.GetString("sig")
		if !ok {
			return nil, ErrPasskeyInvalidAttestation
		}
		sigBytes, ok := sigVal.([]byte)
		if !ok || len(sigBytes) == 0 {
			return nil, ErrPasskeyInvalidAttestation
		}
		signed := make([]byte, len(authDataBytes)+len(clientDataHash))
		copy(signed, authDataBytes)
		copy(signed[len(authDataBytes):], clientDataHash[:])

		if x5cVal, hasX5C := attStmt.GetString("x5c"); hasX5C {
			certList, ok := x5cVal.([]any)
			if !ok || len(certList) == 0 {
				return nil, ErrPasskeyInvalidAttestation
			}
			leafDER, ok := certList[0].([]byte)
			if !ok {
				return nil, ErrPasskeyInvalidAttestation
			}
			cert, err := x509.ParseCertificate(leafDER)
			if err != nil {
				return nil, ErrPasskeyInvalidAttestation
			}
			if err := verifyCertSignature(cert, alg, signed, sigBytes); err != nil {
				return nil, err
			}
		} else {
			if alg != authData.ParsedCOSEPublicKey.Alg {
				return nil, ErrPasskeyInvalidAttestation
			}
			if err := authData.ParsedCOSEPublicKey.Verify(signed, sigBytes); err != nil {
				return nil, err
			}
		}
	default:
		// Accept privacy-preserving platform passkey formats where attestation trust anchors are unused
		// ONLY when explicitly configured? No: per WebAuthn L3 when attestation="none" is requested by RP,
		// authenticators return fmt="none" or self-signed "packed". Reject unknown formats cleanly.
		return nil, ErrPasskeyInvalidAttestation
	}

	return &ParsedAttestation{
		Format:   attFmt,
		AuthData: authData,
	}, nil
}

func verifyCertSignature(cert *x509.Certificate, coseAlg int64, signedData, sig []byte) error {
	switch coseAlg {
	case COSEAlgES256:
		pub, ok := cert.PublicKey.(*ecdsa.PublicKey)
		if !ok || pub.Curve != elliptic.P256() {
			return ErrPasskeySignatureInvalid
		}
		sum := sha256.Sum256(signedData)
		if !ecdsa.VerifyASN1(pub, sum[:], sig) {
			return ErrPasskeySignatureInvalid
		}
		return nil
	case COSEAlgEdDSA:
		pub, ok := cert.PublicKey.(ed25519.PublicKey)
		if !ok || len(sig) != ed25519.SignatureSize || !ed25519.Verify(pub, signedData, sig) {
			return ErrPasskeySignatureInvalid
		}
		return nil
	case COSEAlgRS256:
		pub, ok := cert.PublicKey.(*rsa.PublicKey)
		if !ok {
			return ErrPasskeySignatureInvalid
		}
		sum := sha256.Sum256(signedData)
		if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, sum[:], sig); err != nil {
			return ErrPasskeySignatureInvalid
		}
		return nil
	default:
		return ErrPasskeySignatureInvalid
	}
}

var knownAAGUIDNames = map[string]string{
	"fbfc3007-154e-4ecc-8c0b-6e020557d7bd": "iCloud Keychain",
	"dd4ec289-e01d-41c9-bb89-70fa845d4bf2": "iCloud Keychain (Managed)",
	"ea9b8d66-4d01-1d21-3ce4-b6b48cb575d4": "Google Password Manager",
	"bada5566-a7aa-401f-bd96-45619a55120d": "1Password",
	"9ddd1817-af5a-4672-a2b9-3e3dd95000a9": "Windows Hello",
	"6028b017-b1d4-4c02-b4b3-afcdafc96bb2": "Windows Hello",
	"d548826e-79b4-db40-a3d8-11116f7e8349": "Bitwarden",
	"b5397666-4885-aa6b-cebf-e52262a439a2": "Dashlane",
	"53414d53-554e-4720-4761-6c6178792050": "Samsung Pass",
	"82c85648-22c4-4c7b-8c78-2f73b4f7c143": "Proton Pass",
	"2fc0579f-8113-47ea-b116-bb5a8db9202a": "YubiKey 5 Series",
}

// KnownAuthenticatorName maps a 16-byte AAGUID UUID string to a friendly passkey manager display name.
// Per WebAuthn best practices, AAGUID is strictly a UX hint and MUST NEVER be used for security enforcement.
func KnownAuthenticatorName(aaguid string) string {
	norm := strings.ToLower(strings.TrimSpace(aaguid))
	if name, ok := knownAAGUIDNames[norm]; ok {
		return name
	}
	return "Passkey"
}
