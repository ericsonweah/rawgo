package rpc

import (
	"encoding/binary"
	"errors"
)

// Origin: RawGo Zero-Copy Binary RPC Envelope Header (synchronized with primitives/wire).
// Maintains standalone independence of primitives/rpc while allowing RPC transports
// to inspect callID, schemaVersion, and method name without full payload deserialization.

var ErrInvalidZeroCopyEnvelope = errors.New("rpc: invalid RGWR zero-copy envelope")

// EncodeZeroCopyEnvelope packs callID, schemaVersion, method, and payload into an indexed binary frame.
func EncodeZeroCopyEnvelope(callID uint64, schemaVersion uint16, method string, payload []byte) []byte {
	mLen := len(method)
	pLen := len(payload)
	buf := make([]byte, 4+8+2+2+4+mLen+pLen)
	copy(buf[0:4], "RGWR")
	binary.LittleEndian.PutUint64(buf[4:12], callID)
	binary.LittleEndian.PutUint16(buf[12:14], schemaVersion)
	binary.LittleEndian.PutUint16(buf[14:16], uint16(mLen))
	binary.LittleEndian.PutUint32(buf[16:20], uint32(pLen))
	copy(buf[20:20+mLen], method)
	copy(buf[20+mLen:], payload)
	return buf
}

// PeekZeroCopyEnvelope extracts (callID, schemaVersion, method, payloadSlice, error) directly from raw bytes.
func PeekZeroCopyEnvelope(raw []byte) (uint64, uint16, string, []byte, error) {
	if len(raw) < 20 || string(raw[0:4]) != "RGWR" {
		return 0, 0, "", nil, ErrInvalidZeroCopyEnvelope
	}
	callID := binary.LittleEndian.Uint64(raw[4:12])
	ver := binary.LittleEndian.Uint16(raw[12:14])
	mLen := int(binary.LittleEndian.Uint16(raw[14:16]))
	pLen := int(binary.LittleEndian.Uint32(raw[16:20]))
	if 20+mLen+pLen > len(raw) {
		return 0, 0, "", nil, ErrInvalidZeroCopyEnvelope
	}
	method := string(raw[20 : 20+mLen])
	payload := raw[20+mLen : 20+mLen+pLen]
	return callID, ver, method, payload, nil
}
