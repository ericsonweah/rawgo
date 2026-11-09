package wire

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"sort"
	"unsafe"
)

var (
	ErrCorruptWireFrame     = errors.New("wire: corrupt or truncated RGWR binary frame")
	ErrSchemaIncompatible   = errors.New("wire: incompatible schema evolution")
	ErrFieldTagNotFound     = errors.New("wire: field tag not present in frame")
	ErrWireTypeMismatch     = errors.New("wire: field wire type mismatch")
)

// FieldType identifies the binary wire representation of a field.
type FieldType uint8

const (
	TypeUint64  FieldType = 1
	TypeFloat64 FieldType = 2
	TypeBytes   FieldType = 3
	TypeString  FieldType = 4
	TypeBool    FieldType = 5
)

// FieldSpec defines a single numbered field in a wire Schema.
type FieldSpec struct {
	Tag      uint16    `json:"tag"`
	Name     string    `json:"name"`
	Type     FieldType `json:"type"`
	Required bool      `json:"required"`
}

// Schema describes a versioned binary message contract.
type Schema struct {
	Name         string      `json:"name"`
	Version      int         `json:"version"`
	Fields       []FieldSpec `json:"fields"`
	ReservedTags []uint16    `json:"reserved_tags,omitempty"`
}

// CheckCompatibility verifies backward and forward compatibility when evolving from oldSchema to newSchema.
func CheckCompatibility(oldSchema, newSchema Schema) []string {
	var violations []string

	reserved := make(map[uint16]bool)
	for _, t := range oldSchema.ReservedTags {
		reserved[t] = true
	}
	for _, t := range newSchema.ReservedTags {
		reserved[t] = true
	}

	oldByTag := make(map[uint16]FieldSpec, len(oldSchema.Fields))
	for _, f := range oldSchema.Fields {
		oldByTag[f.Tag] = f
	}

	newByTag := make(map[uint16]FieldSpec, len(newSchema.Fields))
	for _, f := range newSchema.Fields {
		newByTag[f.Tag] = f
		if reserved[f.Tag] {
			violations = append(violations, fmt.Sprintf("tag %d (%s) uses a reserved tag", f.Tag, f.Name))
		}
		if oldF, exists := oldByTag[f.Tag]; exists {
			if oldF.Type != f.Type {
				violations = append(violations, fmt.Sprintf("tag %d changed wire type from %d to %d", f.Tag, oldF.Type, f.Type))
			}
		} else if f.Required {
			violations = append(violations, fmt.Sprintf("new field tag %d (%s) cannot be marked required", f.Tag, f.Name))
		}
	}

	for tag, oldF := range oldByTag {
		if _, stillExists := newByTag[tag]; !stillExists && oldF.Required {
			violations = append(violations, fmt.Sprintf("required field tag %d (%s) was removed", tag, oldF.Name))
		}
	}
	return violations
}

// FieldValue represents a typed field value to be encoded into an RGWR record.
type FieldValue struct {
	Tag     uint16
	Type    FieldType
	Uint64  uint64
	Float64 float64
	Bytes   []byte
	String  string
	Bool    bool
}

// EncodeRecord serializes fields into an indexed RGWR binary frame with a sorted tag directory
// for O(log N) zero-copy random access.
func EncodeRecord(schemaVersion uint16, fields []FieldValue) []byte {
	sorted := make([]FieldValue, len(fields))
	copy(sorted, fields)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Tag < sorted[j].Tag })

	// Header: 4B magic "RGWR" + 2B schemaVersion + 2B fieldCount = 8 bytes
	// Directory entry: 2B tag + 1B type + 4B payloadOffset + 4B payloadLen = 11 bytes per field
	dirOffset := 8
	dataStart := dirOffset + len(sorted)*11

	totalData := 0
	for _, f := range sorted {
		switch f.Type {
		case TypeUint64, TypeFloat64:
			totalData += 8
		case TypeBool:
			totalData += 1
		case TypeBytes:
			totalData += len(f.Bytes)
		case TypeString:
			totalData += len(f.String)
		}
	}

	buf := make([]byte, dataStart+totalData)
	copy(buf[0:4], "RGWR")
	binary.LittleEndian.PutUint16(buf[4:6], schemaVersion)
	binary.LittleEndian.PutUint16(buf[6:8], uint16(len(sorted)))

	currDataOff := dataStart
	for i, f := range sorted {
		entryPos := dirOffset + i*11
		binary.LittleEndian.PutUint16(buf[entryPos:entryPos+2], f.Tag)
		buf[entryPos+2] = byte(f.Type)
		binary.LittleEndian.PutUint32(buf[entryPos+3:entryPos+7], uint32(currDataOff))

		switch f.Type {
		case TypeUint64:
			binary.LittleEndian.PutUint32(buf[entryPos+7:entryPos+11], 8)
			binary.LittleEndian.PutUint64(buf[currDataOff:currDataOff+8], f.Uint64)
			currDataOff += 8
		case TypeFloat64:
			binary.LittleEndian.PutUint32(buf[entryPos+7:entryPos+11], 8)
			binary.LittleEndian.PutUint64(buf[currDataOff:currDataOff+8], math.Float64bits(f.Float64))
			currDataOff += 8
		case TypeBool:
			binary.LittleEndian.PutUint32(buf[entryPos+7:entryPos+11], 1)
			if f.Bool {
				buf[currDataOff] = 1
			}
			currDataOff++
		case TypeBytes:
			n := len(f.Bytes)
			binary.LittleEndian.PutUint32(buf[entryPos+7:entryPos+11], uint32(n))
			copy(buf[currDataOff:currDataOff+n], f.Bytes)
			currDataOff += n
		case TypeString:
			n := len(f.String)
			binary.LittleEndian.PutUint32(buf[entryPos+7:entryPos+11], uint32(n))
			copy(buf[currDataOff:currDataOff+n], f.String)
			currDataOff += n
		}
	}
	return buf
}

// ZeroCopyView reads fields directly from an RGWR byte slice without heap allocation or full decoding.
type ZeroCopyView struct {
	raw        []byte
	version    uint16
	fieldCount int
}

// OpenZeroCopyView validates the RGWR header and directory bounds and returns a ZeroCopyView.
func OpenZeroCopyView(raw []byte) (ZeroCopyView, error) {
	if len(raw) < 8 || string(raw[0:4]) != "RGWR" {
		return ZeroCopyView{}, ErrCorruptWireFrame
	}
	ver := binary.LittleEndian.Uint16(raw[4:6])
	count := int(binary.LittleEndian.Uint16(raw[6:8]))
	if 8+count*11 > len(raw) {
		return ZeroCopyView{}, ErrCorruptWireFrame
	}
	return ZeroCopyView{
		raw:        raw,
		version:    ver,
		fieldCount: count,
	}, nil
}

// SchemaVersion returns the schema version recorded in the frame header.
func (v ZeroCopyView) SchemaVersion() uint16 {
	return v.version
}

func (v ZeroCopyView) locateTag(tag uint16) (FieldType, uint32, uint32, bool) {
	lo, hi := 0, v.fieldCount-1
	for lo <= hi {
		mid := (lo + hi) >> 1
		pos := 8 + mid*11
		midTag := binary.LittleEndian.Uint16(v.raw[pos : pos+2])
		if midTag == tag {
			ft := FieldType(v.raw[pos+2])
			off := binary.LittleEndian.Uint32(v.raw[pos+3 : pos+7])
			length := binary.LittleEndian.Uint32(v.raw[pos+7 : pos+11])
			if int(off)+int(length) > len(v.raw) {
				return 0, 0, 0, false
			}
			return ft, off, length, true
		}
		if midTag < tag {
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	return 0, 0, 0, false
}

// GetUint64 reads a TypeUint64 field by tag in O(log F) time.
func (v ZeroCopyView) GetUint64(tag uint16) (uint64, error) {
	ft, off, length, ok := v.locateTag(tag)
	if !ok {
		return 0, ErrFieldTagNotFound
	}
	if ft != TypeUint64 || length != 8 {
		return 0, ErrWireTypeMismatch
	}
	return binary.LittleEndian.Uint64(v.raw[off : off+8]), nil
}

// GetFloat64 reads a TypeFloat64 field by tag in O(log F) time.
func (v ZeroCopyView) GetFloat64(tag uint16) (float64, error) {
	ft, off, length, ok := v.locateTag(tag)
	if !ok {
		return 0, ErrFieldTagNotFound
	}
	if ft != TypeFloat64 || length != 8 {
		return 0, ErrWireTypeMismatch
	}
	return math.Float64frombits(binary.LittleEndian.Uint64(v.raw[off : off+8])), nil
}

// GetBytes returns a zero-copy slice into the underlying frame buffer for a TypeBytes field.
func (v ZeroCopyView) GetBytes(tag uint16) ([]byte, error) {
	ft, off, length, ok := v.locateTag(tag)
	if !ok {
		return nil, ErrFieldTagNotFound
	}
	if ft != TypeBytes {
		return nil, ErrWireTypeMismatch
	}
	return v.raw[off : off+length], nil
}

// GetString returns a zero-copy string backed directly by the frame slice for a TypeString field.
func (v ZeroCopyView) GetString(tag uint16) (string, error) {
	ft, off, length, ok := v.locateTag(tag)
	if !ok {
		return "", ErrFieldTagNotFound
	}
	if ft != TypeString {
		return "", ErrWireTypeMismatch
	}
	if length == 0 {
		return "", nil
	}
	slice := v.raw[off : off+length]
	return unsafe.String(unsafe.SliceData(slice), len(slice)), nil
}
