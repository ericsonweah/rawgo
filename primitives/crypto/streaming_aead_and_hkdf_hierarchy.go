package crypto

import (
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"sync"
)

const (
	// StreamingAEADVersion identifies the streaming AEAD and HKDF key hierarchy capability generation.
	StreamingAEADVersion = "0.2.0"

	// StreamHeaderMagic is the 8-byte wire header prefix for RawGo chunked AEAD streams.
	StreamHeaderMagic = "RGSAEAD1"

	streamHeaderSize    = 16 // 8B magic + 1B suite + 7B nonce prefix
	streamChunkHdrSize  = 5  // 4B uint32BE plaintext length + 1B final flag
	streamNoncePrefSize = 7  // 7B random prefix + 4B chunkIndex + 1B finalFlag = 12B nonce

	// DefaultStreamChunkSize is the default plaintext chunk size (64 KiB) for streaming AEAD.
	DefaultStreamChunkSize = 64 * 1024

	// MaxStreamChunkSize bounds per-chunk memory allocation during streaming decryption (4 MiB).
	MaxStreamChunkSize = 4 * 1024 * 1024
)

// StreamCipherSuite selects the underlying 256-bit AEAD primitive for a chunked stream.
type StreamCipherSuite uint8

const (
	// StreamAES256GCM selects hardware-accelerated AES-256-GCM (default).
	StreamAES256GCM StreamCipherSuite = 1
	// StreamChaCha20Poly1305 selects pure-Go RFC 8439 ChaCha20-Poly1305.
	StreamChaCha20Poly1305 StreamCipherSuite = 2
)

var (
	// ErrStreamAuthFailed is returned when any chunk authentication tag, AAD binding,
	// ordering counter, or trailing-byte check fails.
	ErrStreamAuthFailed = errors.New("crypto: stream AEAD authentication failed")

	// ErrStreamTruncated is returned when a stream ends before a verified final-tagged chunk.
	ErrStreamTruncated = errors.New("crypto: stream AEAD prematurely truncated before final chunk")

	// ErrStreamInvalidHeader is returned when the 16-byte stream header magic or suite is invalid.
	ErrStreamInvalidHeader = errors.New("crypto: invalid stream AEAD header")

	// ErrStreamChunkTooLarge is returned when a frame declares a chunk size > MaxStreamChunkSize.
	ErrStreamChunkTooLarge = errors.New("crypto: stream AEAD chunk exceeds MaxStreamChunkSize")

	// ErrKeyHierarchyZeroed is returned when deriving keys from a zeroized KeyHierarchy.
	ErrKeyHierarchyZeroed = errors.New("crypto: key hierarchy has been zeroized")
)

// StreamAEADConfig configures chunked streaming AEAD encryption.
type StreamAEADConfig struct {
	Suite     StreamCipherSuite
	ChunkSize int
}

func newStreamCipher(suite StreamCipherSuite, key []byte) (cipher.AEAD, StreamCipherSuite, error) {
	if suite == 0 {
		suite = StreamAES256GCM
	}
	switch suite {
	case StreamAES256GCM:
		aead, err := NewAES256GCM(key)
		return aead, suite, err
	case StreamChaCha20Poly1305:
		aead, err := NewChaCha20Poly1305(key)
		return aead, suite, err
	default:
		return nil, 0, fmt.Errorf("%w: unsupported cipher suite %d", ErrStreamInvalidHeader, suite)
	}
}

func buildStreamChunkNonceAndAAD(noncePrefix *[streamNoncePrefSize]byte, suite StreamCipherSuite, chunkIndex uint32, finalByte byte, streamAAD []byte, aadScratch []byte) ([NonceSize]byte, []byte) {
	var nonce [NonceSize]byte
	copy(nonce[0:7], noncePrefix[:])
	binary.BigEndian.PutUint32(nonce[7:11], chunkIndex)
	nonce[11] = finalByte

	needed := 8 + 1 + streamNoncePrefSize + 4 + 1 + 4 + len(streamAAD)
	var aad []byte
	if cap(aadScratch) >= needed {
		aad = aadScratch[:needed]
	} else {
		aad = make([]byte, needed)
	}
	copy(aad[0:8], StreamHeaderMagic)
	aad[8] = byte(suite)
	copy(aad[9:16], noncePrefix[:])
	binary.BigEndian.PutUint32(aad[16:20], chunkIndex)
	aad[20] = finalByte
	binary.BigEndian.PutUint32(aad[21:25], uint32(len(streamAAD)))
	copy(aad[25:], streamAAD)
	return nonce, aad
}

// StreamAEADWriter encrypts an unbounded byte stream in bounded chunks and emits
// an authenticated final chunk upon Close(). Callers MUST call Close() to finalize the stream.
type StreamAEADWriter struct {
	dst         io.Writer
	aead        cipher.AEAD
	suite       StreamCipherSuite
	noncePrefix [streamNoncePrefSize]byte
	streamAAD   []byte
	chunkSize   int

	buf        []byte
	ctScratch  []byte
	aadScratch []byte
	chunkIndex uint32
	hdrWritten bool
	closed     bool
}

// NewStreamAEADWriter constructs an io.WriteCloser that encrypts writes into authenticated chunks.
func NewStreamAEADWriter(dst io.Writer, key, streamAAD []byte, cfg StreamAEADConfig) (*StreamAEADWriter, error) {
	if dst == nil {
		return nil, errors.New("crypto: nil destination writer")
	}
	aead, suite, err := newStreamCipher(cfg.Suite, key)
	if err != nil {
		return nil, err
	}
	chunkSize := cfg.ChunkSize
	if chunkSize <= 0 {
		chunkSize = DefaultStreamChunkSize
	}
	if chunkSize > MaxStreamChunkSize {
		return nil, ErrStreamChunkTooLarge
	}
	w := &StreamAEADWriter{
		dst:       dst,
		aead:      aead,
		suite:     suite,
		streamAAD: append([]byte(nil), streamAAD...),
		chunkSize: chunkSize,
		buf:       make([]byte, 0, chunkSize),
		ctScratch: make([]byte, 0, streamChunkHdrSize+chunkSize+TagSize),
	}
	if _, err := io.ReadFull(rand.Reader, w.noncePrefix[:]); err != nil {
		return nil, err
	}
	return w, nil
}

func (w *StreamAEADWriter) ensureHeader() error {
	if w.hdrWritten {
		return nil
	}
	var hdr [streamHeaderSize]byte
	copy(hdr[0:8], StreamHeaderMagic)
	hdr[8] = byte(w.suite)
	copy(hdr[9:16], w.noncePrefix[:])
	if _, err := w.dst.Write(hdr[:]); err != nil {
		return err
	}
	w.hdrWritten = true
	return nil
}

func (w *StreamAEADWriter) emitChunk(plain []byte, isFinal bool) error {
	if err := w.ensureHeader(); err != nil {
		return err
	}
	if !isFinal && w.chunkIndex == math.MaxUint32 {
		return errors.New("crypto: stream AEAD chunk counter exhausted")
	}
	var finalByte byte
	if isFinal {
		finalByte = 0x01
	}
	nonce, aad := buildStreamChunkNonceAndAAD(&w.noncePrefix, w.suite, w.chunkIndex, finalByte, w.streamAAD, w.aadScratch)
	w.aadScratch = aad

	frameLen := streamChunkHdrSize + len(plain) + TagSize
	if cap(w.ctScratch) < frameLen {
		w.ctScratch = make([]byte, frameLen)
	}
	frame := w.ctScratch[:streamChunkHdrSize]
	binary.BigEndian.PutUint32(frame[0:4], uint32(len(plain)))
	frame[4] = finalByte
	frame = w.aead.Seal(frame, nonce[:], plain, aad)
	if _, err := w.dst.Write(frame); err != nil {
		return err
	}
	w.chunkIndex++
	return nil
}

// Write buffers plaintext and flushes full chunks so that the final chunk can be
// unambiguously marked with finalByte=0x01 when Close() is invoked.
func (w *StreamAEADWriter) Write(p []byte) (int, error) {
	if w.closed {
		return 0, errors.New("crypto: write to closed StreamAEADWriter")
	}
	total := 0
	for len(p) > 0 {
		// Keep at least 1 byte buffered when filling exact multiples so Close() always
		// seals the true final data chunk (or a 0-byte chunk only when the whole stream is empty).
		space := w.chunkSize - len(w.buf)
		if len(w.buf)+len(p) > w.chunkSize {
			take := space
			w.buf = append(w.buf, p[:take]...)
			if err := w.emitChunk(w.buf, false); err != nil {
				return total, err
			}
			w.buf = w.buf[:0]
			p = p[take:]
			total += take
		} else {
			w.buf = append(w.buf, p...)
			total += len(p)
			p = nil
		}
	}
	return total, nil
}

// Close seals and flushes the final buffered chunk with finalByte=0x01.
func (w *StreamAEADWriter) Close() error {
	if w.closed {
		return nil
	}
	w.closed = true
	err := w.emitChunk(w.buf, true)
	clear(w.buf)
	w.buf = nil
	return err
}

// StreamAEADReader decrypts and authenticates a chunked AEAD stream, releasing
// plaintext for each chunk only after its authentication tag succeeds and enforcing
// clean termination on a verified final-tagged chunk.
type StreamAEADReader struct {
	src         io.Reader
	key         [KeySize]byte
	streamAAD   []byte
	aead        cipher.AEAD
	suite       StreamCipherSuite
	noncePrefix [streamNoncePrefSize]byte

	hdrRead    bool
	chunkIndex uint32
	seenFinal  bool
	plainBuf   []byte
	plainOff   int
	ctScratch  []byte
	aadScratch []byte
}

// NewStreamAEADReader constructs an io.Reader that verifies and decrypts a chunked AEAD stream.
func NewStreamAEADReader(src io.Reader, key, streamAAD []byte) (*StreamAEADReader, error) {
	if src == nil {
		return nil, errors.New("crypto: nil source reader")
	}
	if len(key) != KeySize {
		return nil, fmt.Errorf("%w: got %d bytes", ErrInvalidKeySize, len(key))
	}
	r := &StreamAEADReader{
		src:       src,
		streamAAD: append([]byte(nil), streamAAD...),
	}
	copy(r.key[:], key)
	return r, nil
}

func (r *StreamAEADReader) readHeader() error {
	var hdr [streamHeaderSize]byte
	if _, err := io.ReadFull(r.src, hdr[:]); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return ErrStreamTruncated
		}
		return err
	}
	if string(hdr[0:8]) != StreamHeaderMagic {
		return ErrStreamInvalidHeader
	}
	suite := StreamCipherSuite(hdr[8])
	aead, resolvedSuite, err := newStreamCipher(suite, r.key[:])
	if err != nil {
		return err
	}
	r.aead = aead
	r.suite = resolvedSuite
	copy(r.noncePrefix[:], hdr[9:16])
	r.hdrRead = true
	return nil
}

func (r *StreamAEADReader) readNextVerifiedChunk() error {
	if !r.hdrRead {
		if err := r.readHeader(); err != nil {
			return err
		}
	}
	if r.seenFinal {
		return io.EOF
	}
	var chdr [streamChunkHdrSize]byte
	_, err := io.ReadFull(r.src, chdr[:])
	if err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return ErrStreamTruncated
		}
		return err
	}
	plainLen := binary.BigEndian.Uint32(chdr[0:4])
	if plainLen > MaxStreamChunkSize {
		return ErrStreamChunkTooLarge
	}
	finalByte := chdr[4]
	if finalByte != 0x00 && finalByte != 0x01 {
		return ErrStreamAuthFailed
	}

	ctLen := int(plainLen) + TagSize
	if cap(r.ctScratch) < ctLen {
		r.ctScratch = make([]byte, ctLen)
	}
	ct := r.ctScratch[:ctLen]
	if _, err := io.ReadFull(r.src, ct); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return ErrStreamTruncated
		}
		return err
	}

	nonce, aad := buildStreamChunkNonceAndAAD(&r.noncePrefix, r.suite, r.chunkIndex, finalByte, r.streamAAD, r.aadScratch)
	r.aadScratch = aad

	opened, openErr := r.aead.Open(r.plainBuf[:0], nonce[:], ct, aad)
	if openErr != nil {
		return ErrStreamAuthFailed
	}
	r.plainBuf = opened
	r.plainOff = 0
	r.chunkIndex++

	if finalByte == 0x01 {
		// Verify there is no unauthenticated trailing data appended after the final chunk.
		var extra [1]byte
		n, tailErr := r.src.Read(extra[:])
		if n > 0 {
			clear(r.plainBuf)
			r.plainBuf = nil
			return ErrStreamAuthFailed
		}
		if tailErr != nil && !errors.Is(tailErr, io.EOF) {
			return tailErr
		}
		r.seenFinal = true
	}
	return nil
}

// Read returns verified plaintext bytes from the stream.
func (r *StreamAEADReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for r.plainOff >= len(r.plainBuf) {
		if err := r.readNextVerifiedChunk(); err != nil {
			return 0, err
		}
		if len(r.plainBuf) == 0 && r.seenFinal {
			return 0, io.EOF
		}
	}
	n := copy(p, r.plainBuf[r.plainOff:])
	r.plainOff += n
	return n, nil
}

// EncryptStreamAEAD encrypts all bytes from src into dst using authenticated chunked AEAD.
func EncryptStreamAEAD(dst io.Writer, src io.Reader, key, streamAAD []byte, cfg StreamAEADConfig) (int64, error) {
	w, err := NewStreamAEADWriter(dst, key, streamAAD, cfg)
	if err != nil {
		return 0, err
	}
	n, copyErr := io.Copy(w, src)
	closeErr := w.Close()
	if copyErr != nil {
		return n, copyErr
	}
	return n, closeErr
}

// DecryptStreamAEAD verifies and decrypts an authenticated chunked AEAD stream from src into dst.
func DecryptStreamAEAD(dst io.Writer, src io.Reader, key, streamAAD []byte) (int64, error) {
	r, err := NewStreamAEADReader(src, key, streamAAD)
	if err != nil {
		return 0, err
	}
	return io.Copy(dst, r)
}

// =============================================================================
// HKDF-SHA256 Domain-Separated Key Hierarchy (RFC 5869 via stdlib crypto/hkdf)
// =============================================================================

// KeyHierarchy derives cryptographically isolated tenant-, purpose-, and epoch-scoped
// symmetric keys and Ed25519 keypairs from a root master key using RFC 5869 HKDF-SHA256.
type KeyHierarchy struct {
	mu     sync.RWMutex
	prk    []byte
	zeroed bool
}

// NewKeyHierarchy extracts a pseudorandom root key (PRK) from masterKey (minimum 16 bytes)
// and optional salt using stdlib crypto/hkdf with SHA-256.
func NewKeyHierarchy(masterKey, salt []byte) (*KeyHierarchy, error) {
	if len(masterKey) < 16 {
		return nil, errors.New("crypto: KeyHierarchy masterKey must be at least 16 bytes")
	}
	prk, err := hkdf.Extract(sha256.New, masterKey, salt)
	if err != nil {
		return nil, err
	}
	return &KeyHierarchy{prk: prk}, nil
}

func formatHierarchyInfo(tenant, purpose string, epoch uint64) string {
	// Length-prefixed canonical domain label prevents ambiguity like ("a:b", "c") vs ("a", "b:c").
	return fmt.Sprintf("rawgo-kdf-v1|t=%d:%s|p=%d:%s|e=%d", len(tenant), tenant, len(purpose), purpose, epoch)
}

// DerivePurposeKey expands a deterministic, domain-isolated subkey of length bytes (1..8160)
// bound to (tenant, purpose, epoch).
func (kh *KeyHierarchy) DerivePurposeKey(tenant, purpose string, epoch uint64, length int) ([]byte, error) {
	if kh == nil {
		return nil, errors.New("crypto: nil KeyHierarchy")
	}
	if purpose == "" {
		return nil, errors.New("crypto: purpose must not be empty")
	}
	if length <= 0 || length > 255*sha256.Size {
		return nil, fmt.Errorf("crypto: invalid derived key length %d", length)
	}
	kh.mu.RLock()
	defer kh.mu.RUnlock()
	if kh.zeroed {
		return nil, ErrKeyHierarchyZeroed
	}
	info := formatHierarchyInfo(tenant, purpose, epoch)
	return hkdf.Expand(sha256.New, kh.prk, info, length)
}

// DeriveEd25519KeyPair deterministically derives an Ed25519 signing keypair for (tenant, purpose, epoch).
func (kh *KeyHierarchy) DeriveEd25519KeyPair(tenant, purpose string, epoch uint64) (ed25519.PublicKey, ed25519.PrivateKey, error) {
	seed, err := kh.DerivePurposeKey(tenant, "ed25519:"+purpose, epoch, ed25519.SeedSize)
	if err != nil {
		return nil, nil, err
	}
	defer clear(seed)
	priv := ed25519.NewKeyFromSeed(seed)
	pub := priv.Public().(ed25519.PublicKey)
	return pub, priv, nil
}

// Zeroize wipes the extracted root PRK in memory and disables future derivations.
func (kh *KeyHierarchy) Zeroize() {
	if kh == nil {
		return
	}
	kh.mu.Lock()
	clear(kh.prk)
	kh.zeroed = true
	kh.mu.Unlock()
}
