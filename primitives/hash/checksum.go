package hash

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"hash/adler32"
	"hash/crc32"
	"hash/crc64"
	"hash/fnv"
	"hash/maphash"
	"io"
	"os"
	"strings"
)

// ChecksumAlgorithm identifies a fast, non-cryptographic checksum or hash algorithm.
//
// WARNING: ChecksumAlgorithm values are strictly for non-adversarial error detection,
// hash tables, or partitioning. They provide ZERO collision resistance against
// intentional tampering and must never be used for security, signatures, or passwords.
type ChecksumAlgorithm string

const (
	CRC32IEEE       ChecksumAlgorithm = "crc32-ieee"
	CRC32Castagnoli ChecksumAlgorithm = "crc32c"
	CRC32Koopman    ChecksumAlgorithm = "crc32-koopman"
	CRC64ISO        ChecksumAlgorithm = "crc64-iso"
	CRC64ECMA       ChecksumAlgorithm = "crc64-ecma"
	Adler32         ChecksumAlgorithm = "adler32"
	FNV32           ChecksumAlgorithm = "fnv32"
	FNV32a          ChecksumAlgorithm = "fnv32a"
	FNV64           ChecksumAlgorithm = "fnv64"
	FNV64a          ChecksumAlgorithm = "fnv64a"
	FNV128          ChecksumAlgorithm = "fnv128"
	FNV128a         ChecksumAlgorithm = "fnv128a"
)

var (
	crc32CastagnoliTable = crc32.MakeTable(crc32.Castagnoli)
	crc32KoopmanTable    = crc32.MakeTable(crc32.Koopman)
	crc64ISOTable        = crc64.MakeTable(crc64.ISO)
	crc64ECMATable       = crc64.MakeTable(crc64.ECMA)
)

// AllChecksumAlgorithms returns all supported non-cryptographic checksum algorithms.
func AllChecksumAlgorithms() []ChecksumAlgorithm {
	return []ChecksumAlgorithm{
		CRC32IEEE,
		CRC32Castagnoli,
		CRC32Koopman,
		CRC64ISO,
		CRC64ECMA,
		Adler32,
		FNV32,
		FNV32a,
		FNV64,
		FNV64a,
		FNV128,
		FNV128a,
	}
}

// ParseChecksumAlgorithm parses a non-cryptographic checksum algorithm identifier.
func ParseChecksumAlgorithm(name string) (ChecksumAlgorithm, error) {
	norm := strings.ToLower(strings.TrimSpace(name))
	switch norm {
	case "crc32", "crc32-ieee", "crc32_ieee":
		return CRC32IEEE, nil
	case "crc32c", "crc32-castagnoli", "castagnoli":
		return CRC32Castagnoli, nil
	case "crc32k", "crc32-koopman", "koopman":
		return CRC32Koopman, nil
	case "crc64-iso", "crc64_iso":
		return CRC64ISO, nil
	case "crc64", "crc64-ecma", "crc64_ecma":
		return CRC64ECMA, nil
	case "adler32", "adler-32":
		return Adler32, nil
	case "fnv32", "fnv1-32":
		return FNV32, nil
	case "fnv32a", "fnv1a-32":
		return FNV32a, nil
	case "fnv64", "fnv1-64":
		return FNV64, nil
	case "fnv64a", "fnv1a-64":
		return FNV64a, nil
	case "fnv128", "fnv1-128":
		return FNV128, nil
	case "fnv128a", "fnv1a-128":
		return FNV128a, nil
	default:
		return "", fmt.Errorf("%w: unknown checksum algorithm %q", ErrUnsupportedAlgorithm, name)
	}
}

// Size returns the byte width of the checksum output (4, 8, or 16 bytes), or 0 if unknown.
func (a ChecksumAlgorithm) Size() int {
	switch a {
	case CRC32IEEE, CRC32Castagnoli, CRC32Koopman, Adler32, FNV32, FNV32a:
		return 4
	case CRC64ISO, CRC64ECMA, FNV64, FNV64a:
		return 8
	case FNV128, FNV128a:
		return 16
	default:
		return 0
	}
}

// IsCryptographic always returns false for ChecksumAlgorithm.
func (a ChecksumAlgorithm) IsCryptographic() bool {
	return false
}

// NewChecksum constructs a standard hash.Hash for the specified ChecksumAlgorithm.
func NewChecksum(alg ChecksumAlgorithm) (Hash, error) {
	switch alg {
	case CRC32IEEE:
		return crc32.NewIEEE(), nil
	case CRC32Castagnoli:
		return crc32.New(crc32CastagnoliTable), nil
	case CRC32Koopman:
		return crc32.New(crc32KoopmanTable), nil
	case CRC64ISO:
		return crc64.New(crc64ISOTable), nil
	case CRC64ECMA:
		return crc64.New(crc64ECMATable), nil
	case Adler32:
		return adler32.New(), nil
	case FNV32:
		return fnv.New32(), nil
	case FNV32a:
		return fnv.New32a(), nil
	case FNV64:
		return fnv.New64(), nil
	case FNV64a:
		return fnv.New64a(), nil
	case FNV128:
		return fnv.New128(), nil
	case FNV128a:
		return fnv.New128a(), nil
	default:
		return nil, fmt.Errorf("%w: %q", ErrUnsupportedAlgorithm, alg)
	}
}

// NewChecksum32 constructs a standard hash.Hash32 for 32-bit checksum algorithms.
func NewChecksum32(alg ChecksumAlgorithm) (Hash32, error) {
	switch alg {
	case CRC32IEEE:
		return crc32.NewIEEE(), nil
	case CRC32Castagnoli:
		return crc32.New(crc32CastagnoliTable), nil
	case CRC32Koopman:
		return crc32.New(crc32KoopmanTable), nil
	case Adler32:
		return adler32.New(), nil
	case FNV32:
		return fnv.New32(), nil
	case FNV32a:
		return fnv.New32a(), nil
	default:
		return nil, fmt.Errorf("%w: %q is not a 32-bit checksum algorithm", ErrUnsupportedAlgorithm, alg)
	}
}

// NewChecksum64 constructs a standard hash.Hash64 for 64-bit checksum algorithms.
func NewChecksum64(alg ChecksumAlgorithm) (Hash64, error) {
	switch alg {
	case CRC64ISO:
		return crc64.New(crc64ISOTable), nil
	case CRC64ECMA:
		return crc64.New(crc64ECMATable), nil
	case FNV64:
		return fnv.New64(), nil
	case FNV64a:
		return fnv.New64a(), nil
	default:
		return nil, fmt.Errorf("%w: %q is not a 64-bit checksum algorithm", ErrUnsupportedAlgorithm, alg)
	}
}

// Checksum represents a non-cryptographic checksum value paired with its algorithm.
type Checksum struct {
	alg ChecksumAlgorithm
	raw []byte
}

// Algorithm returns the ChecksumAlgorithm that produced this checksum.
func (c Checksum) Algorithm() ChecksumAlgorithm {
	return c.alg
}

// Bytes returns a copy of the big-endian checksum bytes.
func (c Checksum) Bytes() []byte {
	out := make([]byte, len(c.raw))
	copy(out, c.raw)
	return out
}

// Hex returns the lowercase hexadecimal representation of the checksum.
func (c Checksum) Hex() string {
	return hex.EncodeToString(c.raw)
}

// Prefixed returns "<algorithm>:<hex>".
func (c Checksum) Prefixed() string {
	return string(c.alg) + ":" + c.Hex()
}

// String returns the Prefixed representation.
func (c Checksum) String() string {
	return c.Prefixed()
}

// Uint32 returns the 32-bit unsigned value for 4-byte checksums, or 0 if not 32-bit.
func (c Checksum) Uint32() uint32 {
	if len(c.raw) != 4 {
		return 0
	}
	return binary.BigEndian.Uint32(c.raw)
}

// Uint64 returns the 64-bit unsigned value for 8-byte checksums (or zero-extended 4-byte checksums).
func (c Checksum) Uint64() uint64 {
	if len(c.raw) == 8 {
		return binary.BigEndian.Uint64(c.raw)
	}
	if len(c.raw) == 4 {
		return uint64(binary.BigEndian.Uint32(c.raw))
	}
	return 0
}

// Equal reports whether c and other have the same algorithm and bytes.
func (c Checksum) Equal(other Checksum) bool {
	if c.alg != other.alg {
		return false
	}
	return EqualBytes(c.raw, other.raw)
}

// ChecksumBytes computes a non-cryptographic checksum over data.
func ChecksumBytes(alg ChecksumAlgorithm, data []byte) (Checksum, error) {
	h, err := NewChecksum(alg)
	if err != nil {
		return Checksum{}, err
	}
	_, _ = h.Write(data)
	return Checksum{alg: alg, raw: h.Sum(nil)}, nil
}

// ChecksumString computes a non-cryptographic checksum over s.
func ChecksumString(alg ChecksumAlgorithm, s string) (Checksum, error) {
	return ChecksumBytes(alg, []byte(s))
}

// ChecksumReader streams r and computes a non-cryptographic checksum with context cancellation.
func ChecksumReader(ctx context.Context, alg ChecksumAlgorithm, r io.Reader) (Checksum, int64, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	h, err := NewChecksum(alg)
	if err != nil {
		return Checksum{}, 0, err
	}
	buf := make([]byte, 32*1024)
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return Checksum{}, total, err
		}
		n, readErr := r.Read(buf)
		if n > 0 {
			total += int64(n)
			_, _ = h.Write(buf[:n])
		}
		if readErr != nil {
			if readErr == io.EOF {
				break
			}
			return Checksum{}, total, readErr
		}
	}
	return Checksum{alg: alg, raw: h.Sum(nil)}, total, nil
}

// ChecksumFile computes a non-cryptographic checksum over a file on disk.
func ChecksumFile(ctx context.Context, alg ChecksumAlgorithm, path string) (Checksum, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return Checksum{}, 0, err
	}
	defer f.Close()
	return ChecksumReader(ctx, alg, f)
}

// VerifyChecksum verifies that data matches expected.
func VerifyChecksum(data []byte, expected Checksum) error {
	actual, err := ChecksumBytes(expected.alg, data)
	if err != nil {
		return err
	}
	if !actual.Equal(expected) {
		return &VerificationError{
			Algorithm: string(expected.alg),
			Reason:    "checksum mismatch",
			Err:       ErrDigestMismatch,
		}
	}
	return nil
}

// MapHasher wraps Go's standard hash/maphash for fast, per-process randomized
// 64-bit hashing of byte slices and strings (suitable for in-memory hash tables
// and sharding within a single process execution).
type MapHasher struct {
	seed maphash.Seed
}

// NewMapHasher creates a new MapHasher with a fresh random process seed.
func NewMapHasher() MapHasher {
	return MapHasher{seed: maphash.MakeSeed()}
}

// NewMapHasherWithSeed creates a MapHasher using an existing maphash.Seed.
func NewMapHasherWithSeed(seed maphash.Seed) MapHasher {
	return MapHasher{seed: seed}
}

// Seed returns the underlying maphash.Seed.
func (m MapHasher) Seed() maphash.Seed {
	return m.seed
}

// Sum64 computes a fast 64-bit hash of data using the MapHasher's seed.
func (m MapHasher) Sum64(data []byte) uint64 {
	return maphash.Bytes(m.seed, data)
}

// Sum64String computes a fast 64-bit hash of s without allocating a byte slice.
func (m MapHasher) Sum64String(s string) uint64 {
	return maphash.String(m.seed, s)
}
