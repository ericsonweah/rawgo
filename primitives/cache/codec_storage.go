package cache

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/gob"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	l2EnvelopeV2Prefix       = "__rawgo_l2_v2__:"
	defaultMaxDecompressedB  = 64 << 20 // 64 MiB zip-bomb guard
	fileMagicHeader          = "RGCACHE1"
	fileOpSet               byte = 1
	fileOpDel               byte = 2
	fileOpFlush             byte = 3
)

// Sentinel errors returned by Cache operations and backends.
var (
	// ErrClosed indicates an operation was attempted on a closed Cache or backend.
	ErrClosed = errors.New("cache: cache is closed")
	// ErrInvalidKey indicates an empty, oversized, or control-byte-contaminated cache key.
	ErrInvalidKey = errors.New("cache: invalid key")
	// ErrEntryTooLarge indicates an item's estimated size exceeds MaxEntryBytes or MaxBytes.
	ErrEntryTooLarge = errors.New("cache: entry exceeds maximum allowed byte budget")
	// ErrNotFound can be returned by Remember/ReadThrough loaders to trigger negative caching
	// when NegativeTTL > 0 without treating the miss as a backend failure.
	ErrNotFound = errors.New("cache: resource not found")
	// ErrIntegrityFailure indicates corrupted or tampered L2/persistent ciphertext or checksums.
	ErrIntegrityFailure = errors.New("cache: envelope integrity or authentication failed")
	// ErrWriteBehindFull indicates the bounded write-behind queue is full under Reject policy.
	ErrWriteBehindFull = errors.New("cache: write-behind queue is full")
)

// ZeroizeBytes overwrites b with zeroes in place to reduce secret lifetime in heap memory.
func ZeroizeBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

// Codec serializes and deserializes arbitrary Go values for L2 and persistent cache tiers.
type Codec interface {
	Name() string
	Marshal(v any) ([]byte, error)
	Unmarshal(data []byte, dst any) error
}

// JSONCodec serializes values as UTF-8 JSON (default codec).
type JSONCodec struct{}

func (JSONCodec) Name() string                       { return "json" }
func (JSONCodec) Marshal(v any) ([]byte, error)      { return json.Marshal(v) }
func (JSONCodec) Unmarshal(b []byte, dst any) error  { return json.Unmarshal(b, dst) }

// GobCodec serializes values using Go's native binary encoding/gob format.
type GobCodec struct{}

func (GobCodec) Name() string { return "gob" }
func (GobCodec) Marshal(v any) ([]byte, error) {
	var buf bytes.Buffer
	if err := gob.NewEncoder(&buf).Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
func (GobCodec) Unmarshal(b []byte, dst any) error {
	return gob.NewDecoder(bytes.NewReader(b)).Decode(dst)
}

var gzipWriterPool = sync.Pool{
	New: func() any {
		w, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
		return w
	},
}

type envelopeV2 struct {
	Kind       string   `json:"k"`             // "str", "bytes", "int64", "codec"
	Codec      string   `json:"c,omitempty"`   // "json", "gob", etc.
	Compressed bool     `json:"z,omitempty"`   // gzip payload
	Encrypted  bool     `json:"e,omitempty"`   // AES-GCM sealed payload
	Tags       []string `json:"t,omitempty"`   // preserved tags
	Data       []byte   `json:"d"`             // raw/compressed/sealed payload bytes
}

type envelopeTransformer struct {
	codec              Codec
	compressThreshold  int
	maxDecompressed    int64
	aead               cipher.AEAD
}

func newEnvelopeTransformer(codec Codec, compressThreshold int, maxDecompressed int64, encryptionKey []byte) (*envelopeTransformer, error) {
	if codec == nil {
		codec = JSONCodec{}
	}
	if maxDecompressed <= 0 {
		maxDecompressed = defaultMaxDecompressedB
	}
	t := &envelopeTransformer{
		codec:             codec,
		compressThreshold: compressThreshold,
		maxDecompressed:   maxDecompressed,
	}
	if len(encryptionKey) > 0 {
		block, err := aes.NewCipher(encryptionKey)
		if err != nil {
			return nil, fmt.Errorf("cache: invalid EncryptionKey length %d (must be 16, 24, or 32 bytes): %w", len(encryptionKey), err)
		}
		aead, err := cipher.NewGCM(block)
		if err != nil {
			return nil, err
		}
		t.aead = aead
	}
	return t, nil
}

func envelopeAAD(key string, compressed bool, kind, codecName string) []byte {
	zFlag := "0"
	if compressed {
		zFlag = "1"
	}
	return []byte("rawgo-cache:v2:" + kind + ":" + codecName + ":" + zFlag + ":" + key)
}

func (t *envelopeTransformer) encode(key string, val any, tags []string) (string, error) {
	// Fast path: plain untagged string with no compression or encryption enabled
	if t.aead == nil && len(tags) == 0 {
		if s, ok := val.(string); ok && (t.compressThreshold <= 0 || len(s) < t.compressThreshold) {
			if !strings.HasPrefix(s, l2EnvelopePrefix) && !strings.HasPrefix(s, l2EnvelopeV2Prefix) {
				return s, nil
			}
		}
	}

	env := envelopeV2{Tags: tags}
	var payload []byte
	switch v := val.(type) {
	case string:
		env.Kind = "str"
		payload = []byte(v)
	case []byte:
		env.Kind = "bytes"
		payload = make([]byte, len(v))
		copy(payload, v)
	case int64:
		env.Kind = "int64"
		payload = strconv.AppendInt(nil, v, 10)
	case int:
		env.Kind = "int64"
		payload = strconv.AppendInt(nil, int64(v), 10)
	default:
		env.Kind = "codec"
		env.Codec = t.codec.Name()
		b, err := t.codec.Marshal(val)
		if err != nil {
			return "", err
		}
		payload = b
	}

	if t.compressThreshold > 0 && len(payload) >= t.compressThreshold {
		var cbuf bytes.Buffer
		gw := gzipWriterPool.Get().(*gzip.Writer)
		gw.Reset(&cbuf)
		_, werr := gw.Write(payload)
		cerr := gw.Close()
		gzipWriterPool.Put(gw)
		if werr == nil && cerr == nil && cbuf.Len() < len(payload) {
			payload = cbuf.Bytes()
			env.Compressed = true
		}
	}

	if t.aead != nil {
		nonce := make([]byte, t.aead.NonceSize())
		if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
			return "", err
		}
		aad := envelopeAAD(key, env.Compressed, env.Kind, env.Codec)
		payload = t.aead.Seal(nonce, nonce, payload, aad)
		env.Encrypted = true
	}

	env.Data = payload
	jb, err := json.Marshal(env)
	if err != nil {
		return "", err
	}
	return l2EnvelopeV2Prefix + base64.StdEncoding.EncodeToString(jb), nil
}

// rawCodecPayload preserves serialized codec bytes until GetTyped[T] knows the concrete target type T.
type rawCodecPayload struct {
	codec Codec
	data  []byte
}

func (t *envelopeTransformer) decode(key, raw string) (any, []string, error) {
	if strings.HasPrefix(raw, l2EnvelopeV2Prefix) {
		b64 := strings.TrimPrefix(raw, l2EnvelopeV2Prefix)
		jb, err := base64.StdEncoding.DecodeString(b64)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: invalid base64 envelope", ErrIntegrityFailure)
		}
		var env envelopeV2
		if err := json.Unmarshal(jb, &env); err != nil {
			return nil, nil, fmt.Errorf("%w: invalid envelope metadata", ErrIntegrityFailure)
		}
		payload := env.Data
		if env.Encrypted {
			if t.aead == nil {
				return nil, nil, fmt.Errorf("%w: encrypted cache entry cannot be read without EncryptionKey", ErrIntegrityFailure)
			}
			ns := t.aead.NonceSize()
			if len(payload) < ns {
				return nil, nil, fmt.Errorf("%w: truncated nonce", ErrIntegrityFailure)
			}
			aad := envelopeAAD(key, env.Compressed, env.Kind, env.Codec)
			opened, err := t.aead.Open(nil, payload[:ns], payload[ns:], aad)
			if err != nil {
				return nil, nil, fmt.Errorf("%w: GCM authentication failed (wrong key or cross-key substitution)", ErrIntegrityFailure)
			}
			payload = opened
		} else if t.aead != nil {
			// When EncryptionKey is configured on Cache, reject unencrypted L2 envelopes to prevent downgrade injection!
			return nil, nil, fmt.Errorf("%w: unencrypted envelope rejected while EncryptionKey is enforced", ErrIntegrityFailure)
		}

		if env.Compressed {
			gr, err := gzip.NewReader(bytes.NewReader(payload))
			if err != nil {
				return nil, nil, fmt.Errorf("%w: invalid gzip stream", ErrIntegrityFailure)
			}
			limited := io.LimitReader(gr, t.maxDecompressed+1)
			decomp, rerr := io.ReadAll(limited)
			_ = gr.Close()
			if rerr != nil {
				return nil, nil, fmt.Errorf("%w: gzip read failed", ErrIntegrityFailure)
			}
			if int64(len(decomp)) > t.maxDecompressed {
				return nil, nil, fmt.Errorf("%w: decompressed entry exceeds MaxDecompressedBytes (%d)", ErrEntryTooLarge, t.maxDecompressed)
			}
			payload = decomp
		}

		switch env.Kind {
		case "str":
			return string(payload), env.Tags, nil
		case "bytes":
			return payload, env.Tags, nil
		case "int64":
			n, err := strconv.ParseInt(string(payload), 10, 64)
			if err != nil {
				return string(payload), env.Tags, nil
			}
			return n, env.Tags, nil
		case "codec":
			if t.codec.Name() == "json" && (env.Codec == "" || env.Codec == "json") {
				return rawCodecPayload{codec: t.codec, data: payload}, env.Tags, nil
			}
			return rawCodecPayload{codec: t.codec, data: payload}, env.Tags, nil
		default:
			return string(payload), env.Tags, nil
		}
	}

	// If EncryptionKey is active, reject unauthenticated plaintext or legacy v1 entries
	if t.aead != nil {
		return nil, nil, fmt.Errorf("%w: unauthenticated plaintext L2 value rejected while EncryptionKey is enforced", ErrIntegrityFailure)
	}

	// Backward compatibility with legacy v1 envelopes and plain strings
	val, tags := decodeLegacyL2Value(raw)
	return val, tags, nil
}

func decodeLegacyL2Value(raw string) (any, []string) {
	if !strings.HasPrefix(raw, l2EnvelopePrefix) {
		return raw, nil
	}
	payload := strings.TrimPrefix(raw, l2EnvelopePrefix)
	var env l2Envelope
	if err := json.Unmarshal([]byte(payload), &env); err != nil {
		return raw, nil
	}
	if env.RawString {
		return env.StrVal, env.Tags
	}
	var decoded any
	if err := json.Unmarshal(env.JSONData, &decoded); err != nil {
		return string(env.JSONData), env.Tags
	}
	return decoded, env.Tags
}

// ============================================================================
// Crash-Safe Checksummed Persistent File Backend (FileBackend)
// ============================================================================

// FileBackendOptions configures a zero-dependency persistent disk cache backend.
type FileBackendOptions struct {
	// Path is the file path for the append-only / compacted cache store.
	Path string
	// SyncWrites fsyncs every mutation to disk before returning (default false for high throughput).
	SyncWrites bool
	// AutoCompactOps triggers atomic log compaction after this many mutations (default 4096).
	AutoCompactOps int
	// TrimTornTail truncates an incomplete trailing frame caused by an unclean OS crash on startup
	// while still failing with ErrIntegrityFailure on mid-file CRC32 bitrot (default false).
	TrimTornTail bool
}

// FileBackendReport summarizes non-mutating offline verification of an RGCACHE1 FileBackend file.
type FileBackendReport struct {
	Path          string `json:"path"`
	Exists        bool   `json:"exists"`
	Bytes         int64  `json:"bytes"`
	ValidRecords  int    `json:"valid_records"`
	SetOps        int    `json:"set_ops"`
	DelOps        int    `json:"del_ops"`
	FlushOps      int    `json:"flush_ops"`
	LiveKeys      int    `json:"live_keys"`
	ExpiredKeys   int    `json:"expired_keys"`
	TornTailBytes int64  `json:"torn_tail_bytes"`
	CRC32Valid    bool   `json:"crc32_valid"`
}

type fileEntry struct {
	value         string
	expiresAtNano int64
}

func (fe fileEntry) expired(nowNano int64) bool {
	return fe.expiresAtNano > 0 && nowNano >= fe.expiresAtNano
}

// FileBackend is a self-contained, CRC32-checksummed persistent cache store using an append-only
// binary record log with atomic temp-file compaction. It implements DistributedBackend so it can
// serve directly as a durable L2 tier for *Cache without any external infrastructure.
type FileBackend struct {
	mu             sync.RWMutex
	path           string
	syncWrites     bool
	trimTornTail   bool
	autoCompactOps int
	mutOps         int
	items          map[string]fileEntry
	file           *os.File
	bw             *bufio.Writer
	closed         bool
}

// NewFileBackend opens or creates a persistent FileBackend at opts.Path, replaying valid
// non-expired records and verifying CRC32-IEEE frame checksums on startup.
func NewFileBackend(opts FileBackendOptions) (*FileBackend, error) {
	if strings.TrimSpace(opts.Path) == "" {
		return nil, errors.New("cache: FileBackendOptions.Path is required")
	}
	if opts.AutoCompactOps <= 0 {
		opts.AutoCompactOps = 4096
	}
	if err := os.MkdirAll(filepath.Dir(opts.Path), 0o755); err != nil {
		return nil, err
	}

	fb := &FileBackend{
		path:           opts.Path,
		syncWrites:     opts.SyncWrites,
		trimTornTail:   opts.TrimTornTail,
		autoCompactOps: opts.AutoCompactOps,
		items:          make(map[string]fileEntry),
	}

	if err := fb.replayExisting(); err != nil {
		return nil, err
	}

	f, err := os.OpenFile(opts.Path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	stat, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if stat.Size() == 0 {
		if _, err := f.Write([]byte(fileMagicHeader)); err != nil {
			_ = f.Close()
			return nil, err
		}
		if opts.SyncWrites {
			_ = f.Sync()
		}
	}
	fb.file = f
	fb.bw = bufio.NewWriterSize(f, 32*1024)
	return fb, nil
}

func (fb *FileBackend) replayExisting() error {
	f, err := os.Open(fb.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer f.Close()

	r := bufio.NewReader(f)
	var magic [8]byte
	if _, err := io.ReadFull(r, magic[:]); err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		return fmt.Errorf("%w: invalid FileBackend header", ErrIntegrityFailure)
	}
	if string(magic[:]) != fileMagicHeader {
		return fmt.Errorf("%w: unrecognized FileBackend magic %q", ErrIntegrityFailure, string(magic[:]))
	}

	nowNano := time.Now().UnixNano()
	validOffset := int64(len(fileMagicHeader))
	needsTruncate := false

	for {
		// Record wire format:
		// [4B CRC32][1B op][8B expiresAtNano][4B keyLen][4B valLen][key][val]
		var hdr [21]byte
		_, err := io.ReadFull(r, hdr[:])
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			if fb.trimTornTail && errors.Is(err, io.ErrUnexpectedEOF) {
				needsTruncate = true
				break
			}
			return fmt.Errorf("%w: truncated FileBackend record header", ErrIntegrityFailure)
		}
		wantCRC := binary.LittleEndian.Uint32(hdr[0:4])
		op := hdr[4]
		expNano := int64(binary.LittleEndian.Uint64(hdr[5:13]))
		kLen := binary.LittleEndian.Uint32(hdr[13:17])
		vLen := binary.LittleEndian.Uint32(hdr[17:21])
		if kLen > 1<<20 || vLen > uint32(defaultMaxDecompressedB) {
			return fmt.Errorf("%w: oversized FileBackend record (%d, %d)", ErrIntegrityFailure, kLen, vLen)
		}
		body := make([]byte, int(kLen)+int(vLen))
		if _, err := io.ReadFull(r, body); err != nil {
			if fb.trimTornTail && (errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)) {
				needsTruncate = true
				break
			}
			return fmt.Errorf("%w: truncated FileBackend record payload", ErrIntegrityFailure)
		}
		crc := crc32.NewIEEE()
		_, _ = crc.Write(hdr[4:21])
		_, _ = crc.Write(body)
		if crc.Sum32() != wantCRC {
			return fmt.Errorf("%w: FileBackend record CRC32 mismatch", ErrIntegrityFailure)
		}

		key := string(body[:kLen])
		val := string(body[kLen:])
		switch op {
		case fileOpSet:
			if expNano > 0 && nowNano >= expNano {
				delete(fb.items, key)
			} else {
				fb.items[key] = fileEntry{value: val, expiresAtNano: expNano}
			}
		case fileOpDel:
			delete(fb.items, key)
		case fileOpFlush:
			fb.items = make(map[string]fileEntry)
		default:
			return fmt.Errorf("%w: unknown FileBackend op %d", ErrIntegrityFailure, op)
		}
		validOffset += int64(21 + len(body))
	}

	if needsTruncate {
		_ = f.Close()
		_ = os.Truncate(fb.path, validOffset)
	}
	return nil
}

// InspectFileBackend performs a non-mutating offline integrity check of an RGCACHE1 persistent file.
func InspectFileBackend(path string) (FileBackendReport, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		absPath = path
	}
	rep := FileBackendReport{
		Path:       filepath.Clean(absPath),
		CRC32Valid: true,
	}
	st, err := os.Stat(rep.Path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return rep, nil
		}
		rep.CRC32Valid = false
		return rep, err
	}
	rep.Exists = true
	rep.Bytes = st.Size()
	if st.Size() == 0 {
		return rep, nil
	}

	data, err := os.ReadFile(rep.Path)
	if err != nil {
		rep.CRC32Valid = false
		return rep, err
	}
	if len(data) < len(fileMagicHeader) || string(data[:len(fileMagicHeader)]) != fileMagicHeader {
		rep.CRC32Valid = false
		return rep, fmt.Errorf("%w: unrecognized FileBackend magic", ErrIntegrityFailure)
	}

	nowNano := time.Now().UnixNano()
	live := make(map[string]int64)
	pos := len(fileMagicHeader)
	for pos < len(data) {
		if pos+21 > len(data) {
			rep.TornTailBytes = int64(len(data) - pos)
			break
		}
		hdr := data[pos : pos+21]
		wantCRC := binary.LittleEndian.Uint32(hdr[0:4])
		op := hdr[4]
		expNano := int64(binary.LittleEndian.Uint64(hdr[5:13]))
		kLen := int(binary.LittleEndian.Uint32(hdr[13:17]))
		vLen := int(binary.LittleEndian.Uint32(hdr[17:21]))
		if kLen < 0 || vLen < 0 || kLen > 1<<20 || vLen > int(defaultMaxDecompressedB) {
			rep.CRC32Valid = false
			return rep, fmt.Errorf("%w: oversized FileBackend record", ErrIntegrityFailure)
		}
		if pos+21+kLen+vLen > len(data) {
			rep.TornTailBytes = int64(len(data) - pos)
			break
		}
		body := data[pos+21 : pos+21+kLen+vLen]
		crc := crc32.NewIEEE()
		_, _ = crc.Write(hdr[4:21])
		_, _ = crc.Write(body)
		if crc.Sum32() != wantCRC {
			rep.CRC32Valid = false
			return rep, fmt.Errorf("%w: FileBackend record CRC32 mismatch", ErrIntegrityFailure)
		}
		key := string(body[:kLen])
		rep.ValidRecords++
		switch op {
		case fileOpSet:
			rep.SetOps++
			live[key] = expNano
		case fileOpDel:
			rep.DelOps++
			delete(live, key)
		case fileOpFlush:
			rep.FlushOps++
			clear(live)
		default:
			rep.CRC32Valid = false
			return rep, fmt.Errorf("%w: unknown FileBackend op %d", ErrIntegrityFailure, op)
		}
		pos += 21 + kLen + vLen
	}
	for _, exp := range live {
		if exp > 0 && nowNano >= exp {
			rep.ExpiredKeys++
		} else {
			rep.LiveKeys++
		}
	}
	return rep, nil
}

func writeFileRecord(w io.Writer, op byte, expNano int64, key, val string) error {
	var hdr [21]byte
	hdr[4] = op
	binary.LittleEndian.PutUint64(hdr[5:13], uint64(expNano))
	binary.LittleEndian.PutUint32(hdr[13:17], uint32(len(key)))
	binary.LittleEndian.PutUint32(hdr[17:21], uint32(len(val)))

	crc := crc32.NewIEEE()
	_, _ = crc.Write(hdr[4:21])
	if len(key) > 0 {
		_, _ = io.WriteString(crc, key)
	}
	if len(val) > 0 {
		_, _ = io.WriteString(crc, val)
	}
	binary.LittleEndian.PutUint32(hdr[0:4], crc.Sum32())

	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	if len(key) > 0 {
		if _, err := io.WriteString(w, key); err != nil {
			return err
		}
	}
	if len(val) > 0 {
		if _, err := io.WriteString(w, val); err != nil {
			return err
		}
	}
	return nil
}

func (fb *FileBackend) appendLocked(op byte, expNano int64, key, val string) error {
	if err := writeFileRecord(fb.bw, op, expNano, key, val); err != nil {
		return err
	}
	if err := fb.bw.Flush(); err != nil {
		return err
	}
	if fb.syncWrites {
		if err := fb.file.Sync(); err != nil {
			return err
		}
	}
	fb.mutOps++
	if fb.mutOps >= fb.autoCompactOps {
		_ = fb.compactLocked()
	}
	return nil
}

// Get retrieves key from the persistent store if present and unexpired.
func (fb *FileBackend) Get(ctx context.Context, key string) (string, bool, error) {
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	nowNano := time.Now().UnixNano()
	fb.mu.RLock()
	if fb.closed {
		fb.mu.RUnlock()
		return "", false, ErrClosed
	}
	ent, ok := fb.items[key]
	fb.mu.RUnlock()
	if !ok || ent.expired(nowNano) {
		return "", false, nil
	}
	return ent.value, true, nil
}

// PTTL returns the remaining TTL for key (-2s if missing, -1s if non-expiring).
func (fb *FileBackend) PTTL(ctx context.Context, key string) (time.Duration, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	nowNano := time.Now().UnixNano()
	fb.mu.RLock()
	defer fb.mu.RUnlock()
	if fb.closed {
		return 0, ErrClosed
	}
	ent, ok := fb.items[key]
	if !ok || ent.expired(nowNano) {
		return -2 * time.Second, nil
	}
	if ent.expiresAtNano <= 0 {
		return -1 * time.Second, nil
	}
	return time.Duration(ent.expiresAtNano - nowNano), nil
}

// Set persists key and value with optional ttl.
func (fb *FileBackend) Set(ctx context.Context, key, value string, ttl time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var expNano int64
	if ttl > 0 {
		expNano = time.Now().Add(ttl).UnixNano()
	}
	fb.mu.Lock()
	defer fb.mu.Unlock()
	if fb.closed {
		return ErrClosed
	}
	if err := fb.appendLocked(fileOpSet, expNano, key, value); err != nil {
		return err
	}
	fb.items[key] = fileEntry{value: value, expiresAtNano: expNano}
	return nil
}

// Del removes one or more keys from the persistent store.
func (fb *FileBackend) Del(ctx context.Context, keys ...string) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	fb.mu.Lock()
	defer fb.mu.Unlock()
	if fb.closed {
		return 0, ErrClosed
	}
	var removed int64
	for _, k := range keys {
		if _, ok := fb.items[k]; ok {
			if err := fb.appendLocked(fileOpDel, 0, k, ""); err != nil {
				return removed, err
			}
			delete(fb.items, k)
			removed++
		}
	}
	return removed, nil
}

// Flush clears all keys from the persistent store.
func (fb *FileBackend) Flush(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	fb.mu.Lock()
	defer fb.mu.Unlock()
	if fb.closed {
		return ErrClosed
	}
	if err := fb.appendLocked(fileOpFlush, 0, "", ""); err != nil {
		return err
	}
	fb.items = make(map[string]fileEntry)
	return nil
}

// Publish is a no-op for local single-process disk persistence (satisfies DistributedBackend).
func (fb *FileBackend) Publish(_ context.Context, _, _ string) error { return nil }

// Subscribe returns a no-op closer for local single-process disk persistence (satisfies DistributedBackend).
func (fb *FileBackend) Subscribe(_ context.Context, _ string, _ func(string)) (io.Closer, error) {
	return nopCloser{}, nil
}

type nopCloser struct{}

func (nopCloser) Close() error { return nil }

// Compact rewrites the persistent log atomically via a temporary sibling file, purging
// deleted and expired entries and syncing before rename.
func (fb *FileBackend) Compact() error {
	fb.mu.Lock()
	defer fb.mu.Unlock()
	if fb.closed {
		return ErrClosed
	}
	return fb.compactLocked()
}

func (fb *FileBackend) compactLocked() error {
	tmpPath := fb.path + ".compact.tmp"
	tf, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	tw := bufio.NewWriterSize(tf, 32*1024)
	if _, err := tw.Write([]byte(fileMagicHeader)); err != nil {
		_ = tf.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	nowNano := time.Now().UnixNano()
	for k, ent := range fb.items {
		if ent.expired(nowNano) {
			delete(fb.items, k)
			continue
		}
		if err := writeFileRecord(tw, fileOpSet, ent.expiresAtNano, k, ent.value); err != nil {
			_ = tf.Close()
			_ = os.Remove(tmpPath)
			return err
		}
	}
	if err := tw.Flush(); err != nil {
		_ = tf.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tf.Sync(); err != nil {
		_ = tf.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tf.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}

	_ = fb.bw.Flush()
	_ = fb.file.Close()
	if err := os.Rename(tmpPath, fb.path); err != nil {
		return err
	}
	nf, err := os.OpenFile(fb.path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	fb.file = nf
	fb.bw = bufio.NewWriterSize(nf, 32*1024)
	fb.mutOps = 0
	return nil
}

// Close flushes buffered writes and closes the underlying file handle.
func (fb *FileBackend) Close() error {
	fb.mu.Lock()
	defer fb.mu.Unlock()
	if fb.closed {
		return nil
	}
	fb.closed = true
	var firstErr error
	if fb.bw != nil {
		if err := fb.bw.Flush(); err != nil {
			firstErr = err
		}
	}
	if fb.file != nil {
		if fb.syncWrites {
			_ = fb.file.Sync()
		}
		if err := fb.file.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

var _ DistributedBackend = (*FileBackend)(nil)
