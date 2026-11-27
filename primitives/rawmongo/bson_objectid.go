// Provenance: First-party RawGo BSON 1.1 implementation incorporated from primitives/bson/objectid.go
// and maintained independently within github.com/ericsonweah/rawgo/primitives/rawmongo per AGENTS.md.
package rawmongo

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"sync"
	"sync/atomic"
	"time"
)

// ObjectID is a 12-byte MongoDB BSON ObjectId (type 0x07):
//   - Bytes 0..3: 4-byte big-endian unsigned Unix timestamp in seconds
//   - Bytes 4..8: 5-byte CSPRNG process-unique random value
//   - Bytes 9..11: 3-byte big-endian unsigned monotonically incrementing counter
type ObjectID [12]byte

// ZeroObjectID is the all-zero ObjectID ("000000000000000000000000").
var ZeroObjectID ObjectID

var (
	oidOnce    sync.Once
	oidProcess [5]byte
	oidCounter atomic.Uint32
)

func ensureOIDState() {
	oidOnce.Do(func() {
		var seed [9]byte
		if _, err := rand.Read(seed[:]); err != nil {
			// Fallback mixing current nanosecond clock if OS entropy source ever fails.
			ns := uint64(time.Now().UnixNano())
			binary.LittleEndian.PutUint64(seed[:8], ns)
			seed[8] = byte(ns >> 32)
		}
		copy(oidProcess[:], seed[:5])
		oidCounter.Store(binary.BigEndian.Uint32(seed[5:9]))
	})
}

// unhexTable maps ASCII byte -> hex nibble (0..15) or 0xFF if invalid.
var unhexTable = [256]byte{
	0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF,
	0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF,
	0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF,
	0x00, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF,
	0xFF, 0x0A, 0x0B, 0x0C, 0x0D, 0x0E, 0x0F, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF,
	0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF,
	0xFF, 0x0A, 0x0B, 0x0C, 0x0D, 0x0E, 0x0F, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF,
	0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF,
	0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF,
	0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF,
	0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF,
	0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF,
	0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF,
	0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF,
	0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF,
	0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF,
}

// NewObjectID generates a unique 12-byte ObjectID using the current UTC timestamp,
// lazily initialized CSPRNG process-unique bytes, and an atomic 24-bit counter.
func NewObjectID() ObjectID {
	return NewObjectIDFromTimestamp(time.Now())
}

// NewObjectIDFromTimestamp generates a 12-byte ObjectID whose leading 4 bytes encode
// uint32(timestamp.Unix()) in big-endian byte order.
func NewObjectIDFromTimestamp(timestamp time.Time) ObjectID {
	ensureOIDState()
	var id ObjectID
	binary.BigEndian.PutUint32(id[0:4], uint32(timestamp.Unix()))
	copy(id[4:9], oidProcess[:])
	c := oidCounter.Add(1)
	id[9] = byte(c >> 16)
	id[10] = byte(c >> 8)
	id[11] = byte(c)
	return id
}

// ObjectIDFromHex parses a 24-character hexadecimal string into an ObjectID without heap allocations.
func ObjectIDFromHex(s string) (ObjectID, error) {
	var id ObjectID
	if len(s) != 24 {
		return id, ErrInvalidHexObjectID
	}
	for i := 0; i < 12; i++ {
		hi := unhexTable[s[i*2]]
		lo := unhexTable[s[i*2+1]]
		if hi == 0xFF || lo == 0xFF {
			return ObjectID{}, ErrInvalidHexObjectID
		}
		id[i] = (hi << 4) | lo
	}
	return id, nil
}

// MustObjectIDFromHex parses s via ObjectIDFromHex and panics if s is invalid.
// Intended solely for compile-time/test fixture initialization.
func MustObjectIDFromHex(s string) ObjectID {
	id, err := ObjectIDFromHex(s)
	if err != nil {
		panic(err)
	}
	return id
}

// Hex returns the lowercase 24-character hexadecimal representation of id.
func (id ObjectID) Hex() string {
	var buf [24]byte
	hex.Encode(buf[:], id[:])
	return string(buf[:])
}

// String formats id as `ObjectID("<24-hex>")`.
func (id ObjectID) String() string {
	var buf [36]byte
	copy(buf[0:10], `ObjectID("`)
	hex.Encode(buf[10:34], id[:])
	copy(buf[34:36], `")`)
	return string(buf[:])
}

// Timestamp extracts the UTC time encoded in the leading 4 big-endian bytes of id.
func (id ObjectID) Timestamp() time.Time {
	sec := binary.BigEndian.Uint32(id[0:4])
	return time.Unix(int64(sec), 0).UTC()
}

// ProcessUnique returns the 5-byte process-unique random segment (bytes 4..8) of id.
func (id ObjectID) ProcessUnique() [5]byte {
	var p [5]byte
	copy(p[:], id[4:9])
	return p
}

// Counter returns the 24-bit big-endian counter encoded in bytes 9..11 of id.
func (id ObjectID) Counter() uint32 {
	return uint32(id[9])<<16 | uint32(id[10])<<8 | uint32(id[11])
}

// IsZero reports whether id equals ZeroObjectID (all 12 bytes are 0x00).
func (id ObjectID) IsZero() bool {
	return id == ZeroObjectID
}

// Compare performs lexicographical byte comparison between id and other (-1, 0, +1).
func (id ObjectID) Compare(other ObjectID) int {
	return bytes.Compare(id[:], other[:])
}

// MarshalText encodes id as 24 lowercase hexadecimal ASCII bytes.
func (id ObjectID) MarshalText() ([]byte, error) {
	buf := make([]byte, 24)
	hex.Encode(buf, id[:])
	return buf, nil
}

// UnmarshalText decodes a 24-character hex slice (or empty slice as ZeroObjectID) into id.
func (id *ObjectID) UnmarshalText(b []byte) error {
	if len(b) == 0 {
		*id = ZeroObjectID
		return nil
	}
	parsed, err := ObjectIDFromHex(string(b))
	if err != nil {
		return err
	}
	*id = parsed
	return nil
}

// MarshalBinary implements encoding.BinaryMarshaler (12-byte ObjectID wire format).
func (id ObjectID) MarshalBinary() ([]byte, error) {
	b := make([]byte, 12)
	copy(b, id[:])
	return b, nil
}

// UnmarshalBinary implements encoding.BinaryUnmarshaler.
func (id *ObjectID) UnmarshalBinary(b []byte) error {
	if len(b) != 12 {
		return ErrInvalidHexObjectID
	}
	copy(id[:], b)
	return nil
}

// MarshalJSON encodes id as a JSON string `"<24-hex>"`.
func (id ObjectID) MarshalJSON() ([]byte, error) {
	var buf [26]byte
	buf[0] = '"'
	hex.Encode(buf[1:25], id[:])
	buf[25] = '"'
	return buf[:], nil
}

// UnmarshalJSON decodes a JSON string `"<24-hex>"` or `null` into id.
func (id *ObjectID) UnmarshalJSON(b []byte) error {
	if bytes.Equal(b, []byte("null")) {
		*id = ZeroObjectID
		return nil
	}
	if len(b) == 2 && b[0] == '"' && b[1] == '"' {
		*id = ZeroObjectID
		return nil
	}
	if len(b) != 26 || b[0] != '"' || b[25] != '"' {
		return ErrInvalidHexObjectID
	}
	parsed, err := ObjectIDFromHex(string(b[1:25]))
	if err != nil {
		return err
	}
	*id = parsed
	return nil
}
