// Origin: github.com/ericsonweah/rawgo/primitives/entropy (rANS Entropy-Compressed RGWR Wire Frames)
package wire

import (
	"encoding/binary"
	"errors"
)

const (
	wireRANSScaleBits = 12
	wireRANSScaleM    = 1 << wireRANSScaleBits
	wireRANSStateL    = uint64(1) << 23
)

// EncodeCompressedRecord encodes fields into an RGWR binary frame and compresses it with 64-bit rANS.
func EncodeCompressedRecord(schemaVersion uint16, fields []FieldValue) []byte {
	raw := EncodeRecord(schemaVersion, fields)
	return ransCompressBytes(raw)
}

// OpenCompressedZeroCopyView decompresses an rANS-compressed RGWR binary frame and opens a ZeroCopyView.
func OpenCompressedZeroCopyView(compressed []byte) (ZeroCopyView, error) {
	raw, err := ransDecompressBytes(compressed)
	if err != nil {
		return ZeroCopyView{}, err
	}
	return OpenZeroCopyView(raw)
}

func ransCompressBytes(data []byte) []byte {
	var raw [256]int
	for _, b := range data {
		raw[b]++
	}
	var freqs [256]uint16
	n := len(data)
	total := 0
	maxSym := 0
	maxCount := -1
	for s := 0; s < 256; s++ {
		if raw[s] > 0 {
			scaled := (raw[s] * wireRANSScaleM) / n
			if scaled < 1 {
				scaled = 1
			}
			freqs[s] = uint16(scaled)
			total += scaled
			if raw[s] > maxCount {
				maxCount = raw[s]
				maxSym = s
			}
		}
	}
	diff := wireRANSScaleM - total
	if diff > 0 {
		freqs[maxSym] += uint16(diff)
	} else if diff < 0 {
		need := -diff
		for need > 0 {
			for s := 0; s < 256 && need > 0; s++ {
				if freqs[s] > 1 {
					freqs[s]--
					need--
				}
			}
		}
	}
	var cum [256]uint16
	var acc uint16
	active := 0
	for s := 0; s < 256; s++ {
		cum[s] = acc
		acc += freqs[s]
		if freqs[s] > 0 {
			active++
		}
	}

	state := wireRANSStateL
	var stack []byte
	for i := len(data) - 1; i >= 0; i-- {
		s := data[i]
		f := uint64(freqs[s])
		c := uint64(cum[s])
		xMax := ((wireRANSStateL >> wireRANSScaleBits) << 8) * f
		for state >= xMax {
			stack = append(stack, byte(state&0xFF))
			state >>= 8
		}
		state = ((state / f) << wireRANSScaleBits) + (state % f) + c
	}

	out := make([]byte, 6+active*3+8+len(stack))
	binary.BigEndian.PutUint32(out[0:4], uint32(len(data)))
	binary.BigEndian.PutUint16(out[4:6], uint16(active))
	pos := 6
	for s := 0; s < 256; s++ {
		if freqs[s] > 0 {
			out[pos] = byte(s)
			binary.BigEndian.PutUint16(out[pos+1:pos+3], freqs[s])
			pos += 3
		}
	}
	binary.BigEndian.PutUint64(out[pos:pos+8], state)
	pos += 8
	for i := len(stack) - 1; i >= 0; i-- {
		out[pos] = stack[i]
		pos++
	}
	return out
}

func ransDecompressBytes(encoded []byte) ([]byte, error) {
	if len(encoded) < 6 {
		return nil, errors.New("wire: corrupt rANS frame")
	}
	origLen := int(binary.BigEndian.Uint32(encoded[0:4]))
	active := int(binary.BigEndian.Uint16(encoded[4:6]))
	if active <= 0 || active > 256 || len(encoded) < 6+active*3+8 {
		return nil, errors.New("wire: corrupt rANS header")
	}
	var freqs [256]uint16
	var cum [256]uint16
	var slotToSym [wireRANSScaleM]byte
	pos := 6
	var acc uint16
	for i := 0; i < active; i++ {
		sym := encoded[pos]
		f := binary.BigEndian.Uint16(encoded[pos+1 : pos+3])
		pos += 3
		if f == 0 || int(acc)+int(f) > wireRANSScaleM {
			return nil, errors.New("wire: invalid rANS frequency table")
		}
		freqs[sym] = f
		cum[sym] = acc
		for k := uint16(0); k < f; k++ {
			slotToSym[acc+k] = sym
		}
		acc += f
	}
	if acc != wireRANSScaleM {
		return nil, errors.New("wire: rANS frequencies do not sum to 4096")
	}
	state := binary.BigEndian.Uint64(encoded[pos : pos+8])
	pos += 8
	out := make([]byte, origLen)
	for i := 0; i < origLen; i++ {
		slot := uint16(state & (wireRANSScaleM - 1))
		sym := slotToSym[slot]
		f := uint64(freqs[sym])
		c := uint64(cum[sym])
		state = f*(state>>wireRANSScaleBits) + uint64(slot) - c
		for state < wireRANSStateL && pos < len(encoded) {
			state = (state << 8) | uint64(encoded[pos])
			pos++
		}
		out[i] = sym
	}
	return out, nil
}
