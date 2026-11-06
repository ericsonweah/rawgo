package push

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"fmt"
)

// EncryptedPayload holds the RFC 8291 / RFC 8188 encrypted Web Push body and non-sensitive metadata.
type EncryptedPayload struct {
	// Body is the complete aes128gcm HTTP request payload (86-byte header + ciphertext + 16-byte GCM tag).
	Body []byte
	// ContentEncoding is always "aes128gcm".
	ContentEncoding string
	// RecordSize is the 4-byte RFC 8188 record size (4096 by default).
	RecordSize uint32
	// PlaintextLen is the unpadded plaintext length in bytes.
	PlaintextLen int
	// PaddingLen is the number of zero-padding bytes added before the 0x02 delimiter.
	PaddingLen int
}

// EncryptionIntermediates exposes the intermediate cryptographic values defined in
// RFC 8291 Appendix A and RFC 8188 §2.2–2.3 for deterministic RFC test-vector verification.
type EncryptionIntermediates struct {
	UAPublic   []byte
	AuthSecret []byte
	ASPrivate  []byte
	ASPublic   []byte
	Salt       []byte
	ECDHSecret []byte
	PRKKey     []byte
	KeyInfo    []byte
	IKM        []byte
	PRK        []byte
	CEKInfo    []byte
	CEK        []byte
	NonceInfo  []byte
	Nonce      []byte
}

// RFC8188Header represents the parsed header of an aes128gcm encrypted payload.
type RFC8188Header struct {
	Salt       []byte
	RecordSize uint32
	KeyID      []byte
	HeaderLen  int
}

const (
	webPushInfoPrefix = "WebPush: info\x00"
	cekInfoString     = "Content-Encoding: aes128gcm\x00"
	nonceInfoString   = "Content-Encoding: nonce\x00"
)

// ValidatePayloadSize checks whether plaintext of length plaintextLen with paddingBytes
// fits within maxEncryptedBytes (default 4096 bytes per RFC 8291 §4) after accounting
// for the 103-byte aes128gcm overhead (86-byte header + 1-byte delimiter + 16-byte GCM tag).
func ValidatePayloadSize(plaintextLen, paddingBytes, maxEncryptedBytes int) error {
	if plaintextLen < 0 {
		return fmt.Errorf("%w: negative plaintext length", ErrPayloadTooLarge)
	}
	if paddingBytes < 0 {
		return fmt.Errorf("%w: negative padding length %d", ErrPayloadTooLarge, paddingBytes)
	}
	if maxEncryptedBytes <= 0 || maxEncryptedBytes > MaxEncryptedBodyBytes {
		maxEncryptedBytes = MaxEncryptedBodyBytes
	}
	totalEncrypted := AES128GCMOverheadBytes + plaintextLen + paddingBytes
	if totalEncrypted > maxEncryptedBytes {
		maxPlain := maxEncryptedBytes - AES128GCMOverheadBytes - paddingBytes
		if maxPlain < 0 {
			maxPlain = 0
		}
		return fmt.Errorf(
			"%w: plaintext (%dB) + padding (%dB) + aes128gcm overhead (%dB) = %dB exceeds %dB limit (max plaintext %dB)",
			ErrPayloadTooLarge, plaintextLen, paddingBytes, AES128GCMOverheadBytes, totalEncrypted, maxEncryptedBytes, maxPlain,
		)
	}
	return nil
}

// EncryptWebPush encrypts plaintext for sub using RFC 8291 and RFC 8188 (aes128gcm)
// with a fresh CSPRNG ephemeral P-256 key pair and 16-byte salt.
func EncryptWebPush(plaintext []byte, sub Subscription, paddingBytes int) (*EncryptedPayload, error) {
	uaPubKey, uaPublic, authSecret, err := sub.decodeParsedKeys()
	if err != nil {
		return nil, err
	}
	return encryptWebPushFast(plaintext, uaPubKey, uaPublic, authSecret, paddingBytes)
}

func encryptWebPushFast(plaintext []byte, uaPubKey *ecdh.PublicKey, uaPublic, authSecret []byte, paddingBytes int) (*EncryptedPayload, error) {
	if err := ValidatePayloadSize(len(plaintext), paddingBytes, MaxEncryptedBodyBytes); err != nil {
		return nil, err
	}
	asPrivKey, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("push: generate ephemeral P-256 key: %w", err)
	}
	asPublic := asPrivKey.PublicKey().Bytes()
	if subtle.ConstantTimeCompare(uaPublic, asPublic) == 1 {
		return nil, fmt.Errorf("%w: ua_public and as_public must be distinct", ErrKeySeparationViolation)
	}
	var salt [16]byte
	if _, err := rand.Read(salt[:]); err != nil {
		return nil, fmt.Errorf("push: generate 16-byte salt: %w", err)
	}

	ecdhSecret, err := asPrivKey.ECDH(uaPubKey)
	if err != nil {
		return nil, fmt.Errorf("%w: ECDH failed: %v", ErrInvalidP256DH, err)
	}
	prkKey, err := hkdf.Extract(sha256.New, ecdhSecret, authSecret)
	if err != nil {
		return nil, fmt.Errorf("push: HKDF-Extract PRK_key: %w", err)
	}

	var keyInfoBuf [144]byte
	copy(keyInfoBuf[0:14], webPushInfoPrefix)
	copy(keyInfoBuf[14:79], uaPublic)
	copy(keyInfoBuf[79:144], asPublic)

	ikm, err := hkdf.Expand(sha256.New, prkKey, string(keyInfoBuf[:]), 32)
	if err != nil {
		return nil, fmt.Errorf("push: HKDF-Expand IKM: %w", err)
	}

	prk, err := hkdf.Extract(sha256.New, ikm, salt[:])
	if err != nil {
		return nil, err
	}
	cek, err := hkdf.Expand(sha256.New, prk, cekInfoString, 16)
	if err != nil {
		return nil, err
	}
	nonce, err := hkdf.Expand(sha256.New, prk, nonceInfoString, 12)
	if err != nil {
		return nil, err
	}

	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}

	plainRecLen := len(plaintext) + 1 + paddingBytes
	totalLen := AES128GCMHeaderBytes + plainRecLen + AES128GCMTagBytes
	out := make([]byte, AES128GCMHeaderBytes+plainRecLen, totalLen)
	copy(out[0:16], salt[:])
	binary.BigEndian.PutUint32(out[16:20], DefaultRecordSize)
	out[20] = 65
	copy(out[21:86], asPublic)
	copy(out[86:86+len(plaintext)], plaintext)
	out[86+len(plaintext)] = 0x02

	out = aead.Seal(out[:AES128GCMHeaderBytes], nonce, out[AES128GCMHeaderBytes:AES128GCMHeaderBytes+plainRecLen], nil)

	return &EncryptedPayload{
		Body:            out,
		ContentEncoding: EncodingAES128GCM,
		RecordSize:      DefaultRecordSize,
		PlaintextLen:    len(plaintext),
		PaddingLen:      paddingBytes,
	}, nil
}

// EncryptWebPushDeterministic performs RFC 8291 + RFC 8188 encryption using explicit
// sender private key and salt inputs, returning both the encrypted payload and all
// RFC 8291 Appendix A intermediate values.
func EncryptWebPushDeterministic(
	plaintext []byte,
	uaPublic []byte,
	authSecret []byte,
	asPrivate []byte,
	salt []byte,
	rs uint32,
	paddingBytes int,
) (*EncryptedPayload, *EncryptionIntermediates, error) {
	if len(uaPublic) != 65 || uaPublic[0] != 0x04 {
		return nil, nil, fmt.Errorf("%w: ua_public must be 65-byte uncompressed P-256 point", ErrInvalidP256DH)
	}
	uaPubKey, err := ecdh.P256().NewPublicKey(uaPublic)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %v", ErrInvalidP256DH, err)
	}
	if len(authSecret) != 16 {
		return nil, nil, fmt.Errorf("%w: auth_secret must be 16 bytes, got %d", ErrInvalidAuthSecret, len(authSecret))
	}
	if len(asPrivate) != 32 {
		return nil, nil, fmt.Errorf("%w: ephemeral P-256 private scalar must be 32 bytes", ErrInvalidVAPIDKey)
	}
	asPrivKey, err := ecdh.P256().NewPrivateKey(asPrivate)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: invalid ephemeral P-256 private scalar: %v", ErrInvalidVAPIDKey, err)
	}
	asPublic := asPrivKey.PublicKey().Bytes()
	if subtle.ConstantTimeCompare(uaPublic, asPublic) == 1 {
		return nil, nil, fmt.Errorf("%w: ua_public and as_public must be distinct", ErrKeySeparationViolation)
	}
	if len(salt) != 16 {
		return nil, nil, fmt.Errorf("push: RFC 8188 salt must be 16 bytes, got %d", len(salt))
	}
	if rs == 0 {
		rs = DefaultRecordSize
	}
	if rs < MinRecordSize {
		return nil, nil, fmt.Errorf("%w: rs=%d < minimum %d", ErrInvalidRecordSize, rs, MinRecordSize)
	}
	if err := ValidatePayloadSize(len(plaintext), paddingBytes, MaxEncryptedBodyBytes); err != nil {
		return nil, nil, err
	}

	// Step 1 (RFC 8291 §3.3): ECDH shared secret on P-256
	ecdhSecret, err := asPrivKey.ECDH(uaPubKey)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: ECDH failed: %v", ErrInvalidP256DH, err)
	}

	// Step 2 (RFC 8291 §3.3): Combine ecdh_secret and auth_secret via HKDF-SHA256
	// PRK_key = HMAC-SHA-256(auth_secret, ecdh_secret) = HKDF-Extract(secret=ecdh_secret, salt=auth_secret)
	prkKey, err := hkdf.Extract(sha256.New, ecdhSecret, authSecret)
	if err != nil {
		return nil, nil, fmt.Errorf("push: HKDF-Extract PRK_key: %w", err)
	}
	keyInfo := make([]byte, 0, len(webPushInfoPrefix)+65+65)
	keyInfo = append(keyInfo, webPushInfoPrefix...)
	keyInfo = append(keyInfo, uaPublic...)
	keyInfo = append(keyInfo, asPublic...)

	ikm, err := hkdf.Expand(sha256.New, prkKey, string(keyInfo), 32)
	if err != nil {
		return nil, nil, fmt.Errorf("push: HKDF-Expand IKM: %w", err)
	}

	// Step 3 (RFC 8188 §2.2–2.3): Derive CEK (16B) and NONCE (12B) from IKM and salt
	body, rfcInter, err := EncryptRFC8188(plaintext, ikm, salt, asPublic, rs, paddingBytes)
	if err != nil {
		return nil, nil, err
	}

	inter := &EncryptionIntermediates{
		UAPublic:   append([]byte(nil), uaPublic...),
		AuthSecret: append([]byte(nil), authSecret...),
		ASPrivate:  append([]byte(nil), asPrivate...),
		ASPublic:   append([]byte(nil), asPublic...),
		Salt:       append([]byte(nil), salt...),
		ECDHSecret: ecdhSecret,
		PRKKey:     prkKey,
		KeyInfo:    keyInfo,
		IKM:        ikm,
		PRK:        rfcInter.PRK,
		CEKInfo:    []byte(cekInfoString),
		CEK:        rfcInter.CEK,
		NonceInfo:  []byte(nonceInfoString),
		Nonce:      rfcInter.Nonce,
	}

	return &EncryptedPayload{
		Body:            body,
		ContentEncoding: EncodingAES128GCM,
		RecordSize:      rs,
		PlaintextLen:    len(plaintext),
		PaddingLen:      paddingBytes,
	}, inter, nil
}

// RFC8188Intermediates holds the intermediate key derivation outputs for RFC 8188.
type RFC8188Intermediates struct {
	PRK   []byte
	CEK   []byte
	Nonce []byte
}

// DeriveRFC8188Keys derives the PRK (32B), CEK (16B), and base Nonce (12B) from ikm and 16-byte salt
// according to RFC 8188 §2.2 and §2.3.
func DeriveRFC8188Keys(ikm, salt []byte) (*RFC8188Intermediates, error) {
	if len(salt) != 16 {
		return nil, fmt.Errorf("push: RFC 8188 salt must be 16 bytes, got %d", len(salt))
	}
	if len(ikm) == 0 {
		return nil, fmt.Errorf("push: RFC 8188 IKM must not be empty")
	}
	prk, err := hkdf.Extract(sha256.New, ikm, salt)
	if err != nil {
		return nil, err
	}
	cek, err := hkdf.Expand(sha256.New, prk, cekInfoString, 16)
	if err != nil {
		return nil, err
	}
	nonce, err := hkdf.Expand(sha256.New, prk, nonceInfoString, 12)
	if err != nil {
		return nil, err
	}
	return &RFC8188Intermediates{
		PRK:   prk,
		CEK:   cek,
		Nonce: nonce,
	}, nil
}

// EncryptRFC8188 encrypts plaintext using RFC 8188 ("aes128gcm") with the given ikm,
// 16-byte salt, keyID (0..255 bytes), record size rs (>= 18), and optional final-record zero padding.
func EncryptRFC8188(plaintext, ikm, salt, keyID []byte, rs uint32, finalPaddingBytes int) ([]byte, *RFC8188Intermediates, error) {
	if rs < MinRecordSize {
		return nil, nil, fmt.Errorf("%w: rs=%d < %d", ErrInvalidRecordSize, rs, MinRecordSize)
	}
	if len(keyID) > 255 {
		return nil, nil, fmt.Errorf("push: keyid length %d exceeds 255", len(keyID))
	}
	if finalPaddingBytes < 0 {
		return nil, nil, fmt.Errorf("%w: negative padding", ErrPayloadTooLarge)
	}

	keys, err := DeriveRFC8188Keys(ikm, salt)
	if err != nil {
		return nil, nil, err
	}
	block, err := aes.NewCipher(keys.CEK)
	if err != nil {
		return nil, nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, nil, err
	}

	maxChunkData := int(rs) - AES128GCMDelimiterBytes - AES128GCMTagBytes
	if maxChunkData < 1 {
		return nil, nil, ErrInvalidRecordSize
	}

	headerLen := 16 + 4 + 1 + len(keyID)
	out := make([]byte, headerLen, headerLen+len(plaintext)+finalPaddingBytes+32)
	copy(out[0:16], salt)
	binary.BigEndian.PutUint32(out[16:20], rs)
	out[20] = byte(len(keyID))
	copy(out[21:headerLen], keyID)

	remaining := plaintext
	var seq uint64
	for {
		isFinal := len(remaining)+finalPaddingBytes <= maxChunkData
		if isFinal {
			recPlain := make([]byte, len(remaining)+1+finalPaddingBytes)
			copy(recPlain, remaining)
			recPlain[len(remaining)] = 0x02 // final record delimiter
			nonce := xorRecordNonce(keys.Nonce, seq)
			out = aead.Seal(out, nonce[:], recPlain, nil)
			break
		}
		chunkLen := maxChunkData
		if chunkLen > len(remaining) {
			chunkLen = len(remaining)
		}
		recPlain := make([]byte, chunkLen+1)
		copy(recPlain, remaining[:chunkLen])
		recPlain[chunkLen] = 0x01 // non-final record delimiter
		remaining = remaining[chunkLen:]
		nonce := xorRecordNonce(keys.Nonce, seq)
		out = aead.Seal(out, nonce[:], recPlain, nil)
		seq++
	}

	return out, keys, nil
}

// ParseRFC8188Header parses the salt, record size (rs), and keyid from an aes128gcm payload.
func ParseRFC8188Header(body []byte) (*RFC8188Header, error) {
	if len(body) < 21 {
		return nil, fmt.Errorf("%w: body too short (%dB < 21B minimum header)", ErrDecryptionFailed, len(body))
	}
	salt := make([]byte, 16)
	copy(salt, body[0:16])
	rs := binary.BigEndian.Uint32(body[16:20])
	if rs < MinRecordSize {
		return nil, fmt.Errorf("%w: header rs=%d < minimum %d", ErrInvalidRecordSize, rs, MinRecordSize)
	}
	idLen := int(body[20])
	headerLen := 21 + idLen
	if len(body) < headerLen+AES128GCMDelimiterBytes+AES128GCMTagBytes {
		return nil, fmt.Errorf("%w: body too short for keyid (%dB) and minimum record", ErrDecryptionFailed, idLen)
	}
	keyID := make([]byte, idLen)
	copy(keyID, body[21:headerLen])
	return &RFC8188Header{
		Salt:       salt,
		RecordSize: rs,
		KeyID:      keyID,
		HeaderLen:  headerLen,
	}, nil
}

// DecryptRFC8188 decrypts an RFC 8188 aes128gcm payload (single or multiple records) using ikm.
func DecryptRFC8188(body, ikm []byte) ([]byte, *RFC8188Header, error) {
	hdr, err := ParseRFC8188Header(body)
	if err != nil {
		return nil, nil, err
	}
	keys, err := DeriveRFC8188Keys(ikm, hdr.Salt)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %v", ErrDecryptionFailed, err)
	}
	block, err := aes.NewCipher(keys.CEK)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %v", ErrDecryptionFailed, err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %v", ErrDecryptionFailed, err)
	}

	cipherStream := body[hdr.HeaderLen:]
	if len(cipherStream) < AES128GCMDelimiterBytes+AES128GCMTagBytes {
		return nil, nil, fmt.Errorf("%w: empty cipher stream", ErrDecryptionFailed)
	}

	rs := int(hdr.RecordSize)
	var plaintext bytes.Buffer
	var seq uint64
	for offset := 0; offset < len(cipherStream); offset += rs {
		end := offset + rs
		isLast := end >= len(cipherStream)
		if isLast {
			end = len(cipherStream)
		}
		chunk := cipherStream[offset:end]
		if len(chunk) < AES128GCMDelimiterBytes+AES128GCMTagBytes {
			return nil, nil, fmt.Errorf("%w: record %d shorter than 17 octets", ErrDecryptionFailed, seq)
		}
		nonce := xorRecordNonce(keys.Nonce, seq)
		dec, err := aead.Open(nil, nonce[:], chunk, nil)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: GCM authentication failed on record %d: %v", ErrDecryptionFailed, seq, err)
		}
		// Locate padding delimiter by scanning right-to-left past 0x00 bytes
		delimIdx := len(dec) - 1
		for delimIdx >= 0 && dec[delimIdx] == 0x00 {
			delimIdx--
		}
		if delimIdx < 0 {
			return nil, nil, fmt.Errorf("%w: record %d missing delimiter octet", ErrDecryptionFailed, seq)
		}
		delim := dec[delimIdx]
		if isLast {
			if delim != 0x02 {
				return nil, nil, fmt.Errorf("%w: final record %d has delimiter 0x%02x (expected 0x02)", ErrDecryptionFailed, seq, delim)
			}
		} else {
			if delim != 0x01 {
				return nil, nil, fmt.Errorf("%w: non-final record %d has delimiter 0x%02x (expected 0x01)", ErrDecryptionFailed, seq, delim)
			}
		}
		_, _ = plaintext.Write(dec[:delimIdx])
		seq++
	}
	return plaintext.Bytes(), hdr, nil
}

// DecryptWebPush decrypts an RFC 8291 / RFC 8188 Web Push message body using the
// user agent's 32-byte P-256 private scalar (uaPrivate) and 16-byte authSecret.
func DecryptWebPush(body, uaPrivate, authSecret []byte) ([]byte, error) {
	if len(uaPrivate) != 32 {
		return nil, fmt.Errorf("%w: ua_private must be 32 bytes", ErrInvalidP256DH)
	}
	uaPrivKey, err := ecdh.P256().NewPrivateKey(uaPrivate)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidP256DH, err)
	}
	if len(authSecret) != 16 {
		return nil, fmt.Errorf("%w: auth_secret must be 16 bytes", ErrInvalidAuthSecret)
	}
	hdr, err := ParseRFC8188Header(body)
	if err != nil {
		return nil, err
	}
	if len(hdr.KeyID) != 65 || hdr.KeyID[0] != 0x04 {
		return nil, fmt.Errorf("%w: header keyid must be 65-byte uncompressed P-256 point, got %d bytes", ErrDecryptionFailed, len(hdr.KeyID))
	}
	asPubKey, err := ecdh.P256().NewPublicKey(hdr.KeyID)
	if err != nil {
		return nil, fmt.Errorf("%w: header keyid not on P-256 curve: %v", ErrDecryptionFailed, err)
	}
	ecdhSecret, err := uaPrivKey.ECDH(asPubKey)
	if err != nil {
		return nil, fmt.Errorf("%w: ECDH failed: %v", ErrDecryptionFailed, err)
	}
	prkKey, err := hkdf.Extract(sha256.New, ecdhSecret, authSecret)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDecryptionFailed, err)
	}
	uaPublic := uaPrivKey.PublicKey().Bytes()
	keyInfo := make([]byte, 0, len(webPushInfoPrefix)+65+65)
	keyInfo = append(keyInfo, webPushInfoPrefix...)
	keyInfo = append(keyInfo, uaPublic...)
	keyInfo = append(keyInfo, hdr.KeyID...)

	ikm, err := hkdf.Expand(sha256.New, prkKey, string(keyInfo), 32)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDecryptionFailed, err)
	}
	plain, _, err := DecryptRFC8188(body, ikm)
	return plain, err
}

func xorRecordNonce(baseNonce []byte, seq uint64) [12]byte {
	var out [12]byte
	copy(out[:], baseNonce)
	var seqBytes [8]byte
	binary.BigEndian.PutUint64(seqBytes[:], seq)
	for i := 0; i < 8; i++ {
		out[4+i] ^= seqBytes[i]
	}
	return out
}
