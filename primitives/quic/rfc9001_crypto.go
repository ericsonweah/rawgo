package quic

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"math/bits"
)

const (
	// Version1 is the official IETF RFC 9000 QUIC v1 version identifier.
	Version1 uint32 = 0x00000001

	// MinInitialPacketSize is the RFC 9000 Section 14.1 anti-amplification minimum UDP datagram size.
	MinInitialPacketSize = 1200

	wireFramePadding         uint64 = 0x00
	wireFramePing            uint64 = 0x01
	wireFrameAck             uint64 = 0x02
	wireFrameCrypto          uint64 = 0x06
	wireFrameStreamBase      uint64 = 0x08
	wireFramePathChallenge   uint64 = 0x1a
	wireFramePathResponse    uint64 = 0x1b
	wireFrameConnectionClose uint64 = 0x1c
	wireFrameAppClose        uint64 = 0x1d
	wireFrameDatagram        uint64 = 0x30
	wireFrameDatagramLen     uint64 = 0x31
)

// RFC 9001 Section 5.2 Initial Salt for QUIC v1 (0x38762cf7f55934b34d179ae6a4c80cadccbb7f0a).
var quicV1InitialSalt = []byte{
	0x38, 0x76, 0x2c, 0xf7, 0xf5, 0x59, 0x34, 0xb3,
	0x4d, 0x17, 0x9a, 0xe6, 0xa4, 0xc8, 0x0c, 0xad,
	0xcc, 0xbb, 0x7f, 0x0a,
}

// HeaderProtectMasker computes the 5-byte RFC 9001 Section 5.4 header protection mask from a 16-byte ciphertext sample.
type HeaderProtectMasker interface {
	Mask(sample []byte) ([5]byte, error)
}

type aesHeaderProtector struct {
	block cipher.Block
}

func (p *aesHeaderProtector) Mask(sample []byte) ([5]byte, error) {
	var out [5]byte
	if len(sample) < 16 {
		return out, ErrTruncatedPacket
	}
	var dst [16]byte
	p.block.Encrypt(dst[:], sample[:16])
	copy(out[:], dst[:5])
	return out, nil
}

type chachaHeaderProtector struct {
	key [32]byte
}

func (p *chachaHeaderProtector) Mask(sample []byte) ([5]byte, error) {
	var out [5]byte
	if len(sample) < 16 {
		return out, ErrTruncatedPacket
	}
	counter := binary.LittleEndian.Uint32(sample[0:4])
	var nonce [12]byte
	copy(nonce[:], sample[4:16])
	var block [64]byte
	chacha20Block(&p.key, counter, &nonce, &block)
	copy(out[:], block[:5])
	return out, nil
}

// PacketProtectionKeys holds the AEAD, IV, and header-protection keys derived for a single TLS 1.3 QUIC encryption level.
type PacketProtectionKeys struct {
	Suite uint16
	AEAD  cipher.AEAD
	IV    [12]byte
	HP    HeaderProtectMasker
}

// HKDFExpandLabel implements TLS 1.3 HKDF-Expand-Label (RFC 8446 Section 7.1 & RFC 9001 Section 5.1)
// using Go's standard library crypto/hkdf package.
func HKDFExpandLabel(hashFn func() hash.Hash, secret []byte, label string, context []byte, length int) ([]byte, error) {
	fullLabel := "tls13 " + label
	if len(fullLabel) > 255 || len(context) > 255 || length > 65535 {
		return nil, errors.New("quic: invalid HKDF-Expand-Label lengths")
	}
	info := make([]byte, 0, 2+1+len(fullLabel)+1+len(context))
	info = append(info, byte(length>>8), byte(length))
	info = append(info, byte(len(fullLabel)))
	info = append(info, fullLabel...)
	info = append(info, byte(len(context)))
	info = append(info, context...)
	return hkdf.Expand(hashFn, secret, string(info), length)
}

// DerivePacketProtectionKeys derives QUIC packet protection AEAD, IV, and header protection keys
// from a TLS 1.3 traffic secret for TLS_AES_128_GCM_SHA256, TLS_AES_256_GCM_SHA384, or TLS_CHACHA20_POLY1305_SHA256.
func DerivePacketProtectionKeys(suite uint16, secret []byte) (*PacketProtectionKeys, error) {
	switch suite {
	case tls.TLS_AES_128_GCM_SHA256:
		key, err := HKDFExpandLabel(sha256.New, secret, "quic key", nil, 16)
		if err != nil {
			return nil, err
		}
		ivSlice, err := HKDFExpandLabel(sha256.New, secret, "quic iv", nil, 12)
		if err != nil {
			return nil, err
		}
		hpKey, err := HKDFExpandLabel(sha256.New, secret, "quic hp", nil, 16)
		if err != nil {
			return nil, err
		}
		blk, err := aes.NewCipher(key)
		if err != nil {
			return nil, err
		}
		aead, err := cipher.NewGCM(blk)
		if err != nil {
			return nil, err
		}
		hpBlk, err := aes.NewCipher(hpKey)
		if err != nil {
			return nil, err
		}
		out := &PacketProtectionKeys{Suite: suite, AEAD: aead, HP: &aesHeaderProtector{block: hpBlk}}
		copy(out.IV[:], ivSlice)
		return out, nil

	case tls.TLS_AES_256_GCM_SHA384:
		key, err := HKDFExpandLabel(sha512.New384, secret, "quic key", nil, 32)
		if err != nil {
			return nil, err
		}
		ivSlice, err := HKDFExpandLabel(sha512.New384, secret, "quic iv", nil, 12)
		if err != nil {
			return nil, err
		}
		hpKey, err := HKDFExpandLabel(sha512.New384, secret, "quic hp", nil, 32)
		if err != nil {
			return nil, err
		}
		blk, err := aes.NewCipher(key)
		if err != nil {
			return nil, err
		}
		aead, err := cipher.NewGCM(blk)
		if err != nil {
			return nil, err
		}
		hpBlk, err := aes.NewCipher(hpKey)
		if err != nil {
			return nil, err
		}
		out := &PacketProtectionKeys{Suite: suite, AEAD: aead, HP: &aesHeaderProtector{block: hpBlk}}
		copy(out.IV[:], ivSlice)
		return out, nil

	case tls.TLS_CHACHA20_POLY1305_SHA256:
		key, err := HKDFExpandLabel(sha256.New, secret, "quic key", nil, 32)
		if err != nil {
			return nil, err
		}
		ivSlice, err := HKDFExpandLabel(sha256.New, secret, "quic iv", nil, 12)
		if err != nil {
			return nil, err
		}
		hpKey, err := HKDFExpandLabel(sha256.New, secret, "quic hp", nil, 32)
		if err != nil {
			return nil, err
		}
		aead := newChaCha20Poly1305AEAD(key)
		hp := &chachaHeaderProtector{}
		copy(hp.key[:], hpKey)
		out := &PacketProtectionKeys{Suite: suite, AEAD: aead, HP: hp}
		copy(out.IV[:], ivSlice)
		return out, nil

	default:
		return nil, fmt.Errorf("quic: unsupported TLS 1.3 cipher suite 0x%04x", suite)
	}
}

// DeriveInitialKeyPair derives client and server Initial packet protection keys from clientDstConnID per RFC 9001 Section 5.2.
func DeriveInitialKeyPair(clientDstConnID []byte) (clientKeys, serverKeys *PacketProtectionKeys, err error) {
	initialSecret, err := hkdf.Extract(sha256.New, clientDstConnID, quicV1InitialSalt)
	if err != nil {
		return nil, nil, err
	}
	clientSecret, err := HKDFExpandLabel(sha256.New, initialSecret, "client in", nil, 32)
	if err != nil {
		return nil, nil, err
	}
	serverSecret, err := HKDFExpandLabel(sha256.New, initialSecret, "server in", nil, 32)
	if err != nil {
		return nil, nil, err
	}
	clientKeys, err = DerivePacketProtectionKeys(tls.TLS_AES_128_GCM_SHA256, clientSecret)
	if err != nil {
		return nil, nil, err
	}
	serverKeys, err = DerivePacketProtectionKeys(tls.TLS_AES_128_GCM_SHA256, serverSecret)
	if err != nil {
		return nil, nil, err
	}
	return clientKeys, serverKeys, nil
}

func (k *PacketProtectionKeys) nonceForPN(pn uint64) [12]byte {
	nonce := k.IV
	var pnBytes [8]byte
	binary.BigEndian.PutUint64(pnBytes[:], pn)
	for i := 0; i < 8; i++ {
		nonce[4+i] ^= pnBytes[i]
	}
	return nonce
}

// WireFrame represents a decoded RFC 9000 / RFC 9221 QUIC payload frame.
type WireFrame struct {
	Type       uint64
	CryptoOff  uint64
	CryptoData []byte
	Stream     *StreamFrame
	Ack        *AckFrame
	Datagram   []byte
	PathData   [8]byte
	CloseCode  uint64
	CloseFrame uint64
	CloseMsg   string
}

// EncodeWireFrame appends an RFC 9000 / RFC 9221 wire-encoded frame to dst.
func EncodeWireFrame(dst []byte, f WireFrame) []byte {
	switch f.Type {
	case wireFramePadding:
		return append(dst, 0x00)
	case wireFramePing:
		return append(dst, 0x01)
	case wireFrameCrypto:
		dst = EncodeVarInt(dst, wireFrameCrypto)
		dst = EncodeVarInt(dst, f.CryptoOff)
		dst = EncodeVarInt(dst, uint64(len(f.CryptoData)))
		return append(dst, f.CryptoData...)
	case wireFrameStreamBase:
		sf := f.Stream
		typeByte := uint64(0x08 | 0x02) // LEN bit always set for unambiguous framing
		if sf.Offset > 0 {
			typeByte |= 0x04 // OFF bit
		}
		if sf.Fin {
			typeByte |= 0x01 // FIN bit
		}
		dst = append(dst, byte(typeByte))
		dst = EncodeVarInt(dst, sf.StreamID)
		if sf.Offset > 0 {
			dst = EncodeVarInt(dst, sf.Offset)
		}
		dst = EncodeVarInt(dst, uint64(len(sf.Data)))
		return append(dst, sf.Data...)
	case wireFrameAck:
		af := f.Ack
		dst = EncodeVarInt(dst, wireFrameAck)
		dst = EncodeVarInt(dst, af.LargestAcked)
		dst = EncodeVarInt(dst, uint64(af.AckDelay.Microseconds()/8))
		firstRange := uint64(0)
		if len(af.Ranges) > 0 && af.Ranges[0].Largest >= af.Ranges[0].Smallest {
			firstRange = af.Ranges[0].Largest - af.Ranges[0].Smallest
		}
		dst = EncodeVarInt(dst, 0) // Ack Range Count = 0 (single contiguous range)
		dst = EncodeVarInt(dst, firstRange)
		return dst
	case wireFramePathChallenge, wireFramePathResponse:
		dst = EncodeVarInt(dst, f.Type)
		return append(dst, f.PathData[:]...)
	case wireFrameDatagram:
		dst = EncodeVarInt(dst, wireFrameDatagram)
		return append(dst, f.Datagram...)
	case wireFrameDatagramLen:
		dst = EncodeVarInt(dst, wireFrameDatagramLen)
		dst = EncodeVarInt(dst, uint64(len(f.Datagram)))
		return append(dst, f.Datagram...)
	case wireFrameConnectionClose, wireFrameAppClose:
		dst = EncodeVarInt(dst, f.Type)
		dst = EncodeVarInt(dst, f.CloseCode)
		if f.Type == wireFrameConnectionClose {
			dst = EncodeVarInt(dst, f.CloseFrame)
		}
		dst = EncodeVarInt(dst, uint64(len(f.CloseMsg)))
		return append(dst, f.CloseMsg...)
	case 0x1e:
		return append(dst, 0x1e)
	default:
		return dst
	}
}

// DecodeWireFrames parses RFC 9000 / RFC 9221 wire frames from decrypted QUIC packet plaintext.
func DecodeWireFrames(plaintext []byte) ([]WireFrame, error) {
	var out []WireFrame
	off := 0
	for off < len(plaintext) {
		if plaintext[off] == 0x00 {
			off++
			continue
		}
		ft, n, err := DecodeVarInt(plaintext[off:])
		if err != nil {
			return nil, err
		}
		off += n
		switch {
		case ft == wireFramePing:
			out = append(out, WireFrame{Type: wireFramePing})

		case ft == wireFrameCrypto:
			cOff, n, err := DecodeVarInt(plaintext[off:])
			if err != nil {
				return nil, err
			}
			off += n
			cLen, n, err := DecodeVarInt(plaintext[off:])
			if err != nil {
				return nil, err
			}
			off += n
			if cLen > uint64(len(plaintext)-off) {
				return nil, ErrTruncatedPacket
			}
			buf := make([]byte, int(cLen))
			copy(buf, plaintext[off:off+int(cLen)])
			off += int(cLen)
			out = append(out, WireFrame{Type: wireFrameCrypto, CryptoOff: cOff, CryptoData: buf})

		case ft >= 0x08 && ft <= 0x0f:
			hasOff := (ft & 0x04) != 0
			hasLen := (ft & 0x02) != 0
			hasFin := (ft & 0x01) != 0
			sid, n, err := DecodeVarInt(plaintext[off:])
			if err != nil {
				return nil, err
			}
			off += n
			var sOff uint64
			if hasOff {
				sOff, n, err = DecodeVarInt(plaintext[off:])
				if err != nil {
					return nil, err
				}
				off += n
			}
			var sLen int
			if hasLen {
				rawLen, n, err := DecodeVarInt(plaintext[off:])
				if err != nil {
					return nil, err
				}
				off += n
				if rawLen > uint64(len(plaintext)-off) {
					return nil, ErrTruncatedPacket
				}
				sLen = int(rawLen)
			} else {
				sLen = len(plaintext) - off
			}
			data := make([]byte, sLen)
			copy(data, plaintext[off:off+sLen])
			off += sLen
			out = append(out, WireFrame{
				Type: wireFrameStreamBase,
				Stream: &StreamFrame{
					StreamID: sid,
					Offset:   sOff,
					Fin:      hasFin,
					Data:     data,
				},
			})

		case ft == wireFrameAck || ft == 0x03:
			largest, n, err := DecodeVarInt(plaintext[off:])
			if err != nil {
				return nil, err
			}
			off += n
			ackDelay, n, err := DecodeVarInt(plaintext[off:])
			if err != nil {
				return nil, err
			}
			off += n
			rangeCount, n, err := DecodeVarInt(plaintext[off:])
			if err != nil {
				return nil, err
			}
			off += n
			firstRange, n, err := DecodeVarInt(plaintext[off:])
			if err != nil {
				return nil, err
			}
			off += n
			smallest := uint64(0)
			if largest >= firstRange {
				smallest = largest - firstRange
			}
			ranges := []AckRange{{Smallest: smallest, Largest: largest}}
			curSmallest := smallest
			for i := uint64(0); i < rangeCount; i++ {
				gap, n, err := DecodeVarInt(plaintext[off:])
				if err != nil {
					return nil, err
				}
				off += n
				rLen, n, err := DecodeVarInt(plaintext[off:])
				if err != nil {
					return nil, err
				}
				off += n
				if curSmallest >= gap+2 {
					hi := curSmallest - gap - 2
					lo := uint64(0)
					if hi >= rLen {
						lo = hi - rLen
					}
					ranges = append(ranges, AckRange{Smallest: lo, Largest: hi})
					curSmallest = lo
				}
			}
			if ft == 0x03 {
				for j := 0; j < 3; j++ {
					_, n, err := DecodeVarInt(plaintext[off:])
					if err != nil {
						return nil, err
					}
					off += n
				}
			}
			_ = ackDelay
			out = append(out, WireFrame{
				Type: wireFrameAck,
				Ack:  &AckFrame{LargestAcked: largest, Ranges: ranges},
			})

		case ft == wireFrameDatagram:
			buf := make([]byte, len(plaintext)-off)
			copy(buf, plaintext[off:])
			off = len(plaintext)
			out = append(out, WireFrame{Type: wireFrameDatagram, Datagram: buf})

		case ft == wireFrameDatagramLen:
			dLen, n, err := DecodeVarInt(plaintext[off:])
			if err != nil {
				return nil, err
			}
			off += n
			if dLen > uint64(len(plaintext)-off) {
				return nil, ErrTruncatedPacket
			}
			buf := make([]byte, int(dLen))
			copy(buf, plaintext[off:off+int(dLen)])
			off += int(dLen)
			out = append(out, WireFrame{Type: wireFrameDatagramLen, Datagram: buf})

		case ft == wireFramePathChallenge || ft == wireFramePathResponse:
			if off+8 > len(plaintext) {
				return nil, ErrTruncatedPacket
			}
			var pd [8]byte
			copy(pd[:], plaintext[off:off+8])
			off += 8
			out = append(out, WireFrame{Type: ft, PathData: pd})

		case ft == wireFrameConnectionClose || ft == wireFrameAppClose:
			code, n, err := DecodeVarInt(plaintext[off:])
			if err != nil {
				return nil, err
			}
			off += n
			var ftype uint64
			if ft == wireFrameConnectionClose {
				ftype, n, err = DecodeVarInt(plaintext[off:])
				if err != nil {
					return nil, err
				}
				off += n
			}
			rLen, n, err := DecodeVarInt(plaintext[off:])
			if err != nil {
				return nil, err
			}
			off += n
			if rLen > uint64(len(plaintext)-off) {
				return nil, ErrTruncatedPacket
			}
			msg := string(plaintext[off : off+int(rLen)])
			off += int(rLen)
			out = append(out, WireFrame{Type: ft, CloseCode: code, CloseFrame: ftype, CloseMsg: msg})

		case ft >= 0x10 && ft <= 0x17:
			// Flow-control MAX_DATA / MAX_STREAM_DATA / MAX_STREAMS / DATA_BLOCKED frames
			numVarInts := 1
			if ft == 0x11 || ft == 0x15 {
				numVarInts = 2
			}
			for j := 0; j < numVarInts; j++ {
				_, n, err := DecodeVarInt(plaintext[off:])
				if err != nil {
					return nil, err
				}
				off += n
			}

		case ft == 0x18: // NEW_CONNECTION_ID
			for j := 0; j < 2; j++ {
				_, n, err := DecodeVarInt(plaintext[off:])
				if err != nil {
					return nil, err
				}
				off += n
			}
			if off >= len(plaintext) {
				return nil, ErrTruncatedPacket
			}
			cidLen := int(plaintext[off])
			off++
			if off+cidLen+16 > len(plaintext) {
				return nil, ErrTruncatedPacket
			}
			off += cidLen + 16

		case ft == 0x1e: // HANDSHAKE_DONE
			// 0-byte body

		default:
			return nil, fmt.Errorf("quic: unsupported wire frame 0x%x", ft)
		}
	}
	return out, nil
}

// SealLongHeaderPacket encrypts and applies RFC 9001 header protection to an Initial (longType=0)
// or Handshake (longType=2) QUIC v1 packet. If padTo >= 1200, Initial packets are padded to padTo bytes.
func SealLongHeaderPacket(longType uint8, dcid, scid []byte, pn uint64, frames []WireFrame, keys *PacketProtectionKeys, padTo int) ([]byte, error) {
	var plain []byte
	for _, f := range frames {
		plain = EncodeWireFrame(plain, f)
	}
	for len(plain) < 4 {
		plain = append(plain, 0x00)
	}

	firstByte := byte(0xC0 | ((longType & 0x03) << 4) | 0x03) // 4-byte packet number
	hdr := make([]byte, 0, 64)
	hdr = append(hdr, firstByte)
	var ver [4]byte
	binary.BigEndian.PutUint32(ver[:], Version1)
	hdr = append(hdr, ver[:]...)
	hdr = append(hdr, byte(len(dcid)))
	hdr = append(hdr, dcid...)
	hdr = append(hdr, byte(len(scid)))
	hdr = append(hdr, scid...)
	if longType == 0x00 {
		hdr = EncodeVarInt(hdr, 0) // Empty Initial token
	}

	// Pad plaintext if padTo > 0 so total datagram size >= padTo
	// Total size = len(hdr) + 2 (2-byte VarInt length) + 4 (PN) + len(plain) + 16 (AEAD tag)
	if padTo > 0 {
		overhead := len(hdr) + 2 + 4 + 16
		if overhead+len(plain) < padTo {
			padBytes := padTo - (overhead + len(plain))
			plain = append(plain, make([]byte, padBytes)...)
		}
	}

	payloadLen := uint64(4 + len(plain) + keys.AEAD.Overhead())
	// Encode Length using 2-byte VarInt if >= 64 (standard for QUIC Long Headers)
	hdr = EncodeVarInt(hdr, payloadLen)
	pnOffset := len(hdr)
	var pnBuf [4]byte
	binary.BigEndian.PutUint32(pnBuf[:], uint32(pn))
	hdr = append(hdr, pnBuf[:]...)

	nonce := keys.nonceForPN(pn)
	ciphertext := keys.AEAD.Seal(nil, nonce[:], plain, hdr)

	out := make([]byte, 0, len(hdr)+len(ciphertext))
	out = append(out, hdr...)
	out = append(out, ciphertext...)

	sampleOffset := pnOffset + 4
	mask, err := keys.HP.Mask(out[sampleOffset : sampleOffset+16])
	if err != nil {
		return nil, err
	}
	out[0] ^= mask[0] & 0x0f
	for i := 0; i < 4; i++ {
		out[pnOffset+i] ^= mask[1+i]
	}
	return out, nil
}

// SealShortHeaderPacket encrypts and applies RFC 9001 header protection to a 1-RTT QUIC Short Header packet.
func SealShortHeaderPacket(dcid []byte, pn uint64, frames []WireFrame, keys *PacketProtectionKeys) ([]byte, error) {
	var plain []byte
	for _, f := range frames {
		plain = EncodeWireFrame(plain, f)
	}
	if len(plain) < 4 {
		pad := make([]byte, 4-len(plain))
		if len(frames) > 0 && frames[len(frames)-1].Type == wireFrameDatagram {
			// Prepend PADDING (0x00) frames so terminal 0x30 DATAGRAM payload is not altered.
			plain = append(pad, plain...)
		} else {
			plain = append(plain, pad...)
		}
	}

	hdr := make([]byte, 0, 1+len(dcid)+4)
	hdr = append(hdr, 0x43) // Fixed bit (0x40) + 4-byte PN (0x03)
	hdr = append(hdr, dcid...)
	pnOffset := len(hdr)
	var pnBuf [4]byte
	binary.BigEndian.PutUint32(pnBuf[:], uint32(pn))
	hdr = append(hdr, pnBuf[:]...)

	nonce := keys.nonceForPN(pn)
	ciphertext := keys.AEAD.Seal(nil, nonce[:], plain, hdr)

	out := make([]byte, 0, len(hdr)+len(ciphertext))
	out = append(out, hdr...)
	out = append(out, ciphertext...)

	sampleOffset := pnOffset + 4
	mask, err := keys.HP.Mask(out[sampleOffset : sampleOffset+16])
	if err != nil {
		return nil, err
	}
	out[0] ^= mask[0] & 0x1f
	for i := 0; i < 4; i++ {
		out[pnOffset+i] ^= mask[1+i]
	}
	return out, nil
}

// OpenedWirePacket contains a decrypted RFC 9000 Long or Short Header packet.
type OpenedWirePacket struct {
	IsLong       bool
	LongType     uint8
	Version      uint32
	DCID         []byte
	SCID         []byte
	PacketNumber uint64
	Frames       []WireFrame
	Consumed     int
}

// PeekWireHeader inspects the unencrypted Connection IDs and packet form of a raw UDP datagram.
func PeekWireHeader(raw []byte, shortDCIDLen int) (isLong bool, longType uint8, dcid, scid []byte, err error) {
	if len(raw) < 7 {
		return false, 0, nil, nil, ErrTruncatedPacket
	}
	if (raw[0] & 0x80) == 0 {
		if len(raw) < 1+shortDCIDLen {
			return false, 0, nil, nil, ErrTruncatedPacket
		}
		return false, 0, append([]byte(nil), raw[1:1+shortDCIDLen]...), nil, nil
	}
	longType = (raw[0] >> 4) & 0x03
	off := 5
	dcidLen := int(raw[off])
	off++
	if off+dcidLen >= len(raw) {
		return true, longType, nil, nil, ErrTruncatedPacket
	}
	dcid = append([]byte(nil), raw[off:off+dcidLen]...)
	off += dcidLen
	scidLen := int(raw[off])
	off++
	if off+scidLen > len(raw) {
		return true, longType, nil, nil, ErrTruncatedPacket
	}
	scid = append([]byte(nil), raw[off:off+scidLen]...)
	return true, longType, dcid, scid, nil
}

// OpenWirePacket removes RFC 9001 header protection, verifies the AEAD tag, and decodes the QUIC frames.
func OpenWirePacket(raw []byte, shortDCIDLen int, keys *PacketProtectionKeys) (*OpenedWirePacket, error) {
	if keys == nil || len(raw) < 21 {
		return nil, ErrTruncatedPacket
	}
	buf := make([]byte, len(raw))
	copy(buf, raw)

	if (buf[0] & 0x80) != 0 {
		// Long Header
		longType := (buf[0] >> 4) & 0x03
		ver := binary.BigEndian.Uint32(buf[1:5])
		off := 5
		dcidLen := int(buf[off])
		off++
		if off+dcidLen >= len(buf) {
			return nil, ErrTruncatedPacket
		}
		dcid := append([]byte(nil), buf[off:off+dcidLen]...)
		off += dcidLen
		scidLen := int(buf[off])
		off++
		if off+scidLen > len(buf) {
			return nil, ErrTruncatedPacket
		}
		scid := append([]byte(nil), buf[off:off+scidLen]...)
		off += scidLen

		if longType == 0x00 {
			tokLen, n, err := DecodeVarInt(buf[off:])
			if err != nil {
				return nil, err
			}
			off += n
			if tokLen >= uint64(len(buf)-off) {
				return nil, ErrTruncatedPacket
			}
			off += int(tokLen)
		}

		remLen, n, err := DecodeVarInt(buf[off:])
		if err != nil {
			return nil, err
		}
		off += n
		pnOffset := off
		if remLen < 17 || remLen > uint64(len(buf)-pnOffset) || pnOffset+4+16 > len(buf) {
			return nil, ErrTruncatedPacket
		}
		totalLen := pnOffset + int(remLen)

		sample := buf[pnOffset+4 : pnOffset+20]
		mask, err := keys.HP.Mask(sample)
		if err != nil {
			return nil, err
		}
		buf[0] ^= mask[0] & 0x0f
		pnLen := int(buf[0]&0x03) + 1
		if pnOffset+pnLen+16 > totalLen {
			return nil, ErrTruncatedPacket
		}
		var pn uint64
		for i := 0; i < pnLen; i++ {
			buf[pnOffset+i] ^= mask[1+i]
			pn = (pn << 8) | uint64(buf[pnOffset+i])
		}

		aad := buf[:pnOffset+pnLen]
		ct := buf[pnOffset+pnLen : totalLen]
		nonce := keys.nonceForPN(pn)
		plain, err := keys.AEAD.Open(nil, nonce[:], ct, aad)
		if err != nil {
			return nil, ErrAuthFailed
		}
		frames, err := DecodeWireFrames(plain)
		if err != nil {
			return nil, err
		}
		return &OpenedWirePacket{
			IsLong:       true,
			LongType:     longType,
			Version:      ver,
			DCID:         dcid,
			SCID:         scid,
			PacketNumber: pn,
			Frames:       frames,
			Consumed:     totalLen,
		}, nil
	}

	// Short Header (1-RTT)
	pnOffset := 1 + shortDCIDLen
	if pnOffset+4+16 > len(buf) {
		return nil, ErrTruncatedPacket
	}
	dcid := append([]byte(nil), buf[1:pnOffset]...)
	sample := buf[pnOffset+4 : pnOffset+20]
	mask, err := keys.HP.Mask(sample)
	if err != nil {
		return nil, err
	}
	buf[0] ^= mask[0] & 0x1f
	pnLen := int(buf[0]&0x03) + 1
	var pn uint64
	for i := 0; i < pnLen; i++ {
		buf[pnOffset+i] ^= mask[1+i]
		pn = (pn << 8) | uint64(buf[pnOffset+i])
	}

	aad := buf[:pnOffset+pnLen]
	ct := buf[pnOffset+pnLen:]
	nonce := keys.nonceForPN(pn)
	plain, err := keys.AEAD.Open(nil, nonce[:], ct, aad)
	if err != nil {
		return nil, ErrAuthFailed
	}
	frames, err := DecodeWireFrames(plain)
	if err != nil {
		return nil, err
	}
	return &OpenedWirePacket{
		IsLong:       false,
		DCID:         dcid,
		PacketNumber: pn,
		Frames:       frames,
		Consumed:     len(buf),
	}, nil
}

// MarshalTransportParameters encodes RFC 9000 Section 18.2 + RFC 9221 QUIC transport parameters.
func MarshalTransportParameters(initialSCID, origDCID []byte, enableDatagrams bool) []byte {
	var b []byte
	appendVarParam := func(id, val uint64) {
		var valBuf []byte
		valBuf = EncodeVarInt(valBuf, val)
		b = EncodeVarInt(b, id)
		b = EncodeVarInt(b, uint64(len(valBuf)))
		b = append(b, valBuf...)
	}
	appendBytesParam := func(id uint64, raw []byte) {
		b = EncodeVarInt(b, id)
		b = EncodeVarInt(b, uint64(len(raw)))
		b = append(b, raw...)
	}

	if len(origDCID) > 0 {
		appendBytesParam(0x00, origDCID) // original_destination_connection_id
	}
	appendVarParam(0x01, 30000)   // max_idle_timeout (30s)
	appendVarParam(0x04, 1<<20)   // initial_max_data (1 MiB)
	appendVarParam(0x05, 512<<10) // initial_max_stream_data_bidi_local
	appendVarParam(0x06, 512<<10) // initial_max_stream_data_bidi_remote
	appendVarParam(0x07, 256<<10) // initial_max_stream_data_uni
	appendVarParam(0x08, 128)     // initial_max_streams_bidi
	appendVarParam(0x09, 64)      // initial_max_streams_uni
	if len(initialSCID) > 0 {
		appendBytesParam(0x0f, initialSCID) // initial_source_connection_id
	}
	if enableDatagrams {
		appendVarParam(0x20, 65535) // max_datagram_frame_size (RFC 9221)
	}
	return b
}

// --- Pure-Go RFC 8439 ChaCha20-Poly1305 AEAD (zero external / golang.org/x dependencies) ---

type chacha20Poly1305AEAD struct {
	key [32]byte
}

func newChaCha20Poly1305AEAD(key []byte) cipher.AEAD {
	var a chacha20Poly1305AEAD
	copy(a.key[:], key)
	return &a
}

func (a *chacha20Poly1305AEAD) NonceSize() int { return 12 }
func (a *chacha20Poly1305AEAD) Overhead() int  { return 16 }

func (a *chacha20Poly1305AEAD) Seal(dst, nonce, plaintext, additionalData []byte) []byte {
	var n [12]byte
	copy(n[:], nonce)
	var otkBlock [64]byte
	chacha20Block(&a.key, 0, &n, &otkBlock)
	var polyKey [32]byte
	copy(polyKey[:], otkBlock[:32])

	ciphertext := make([]byte, len(plaintext))
	chacha20XOR(&a.key, 1, &n, plaintext, ciphertext)
	tag := poly1305AEADTag(&polyKey, additionalData, ciphertext)

	out := make([]byte, len(dst)+len(ciphertext)+16)
	copy(out, dst)
	copy(out[len(dst):], ciphertext)
	copy(out[len(dst)+len(ciphertext):], tag[:])
	return out
}

func (a *chacha20Poly1305AEAD) Open(dst, nonce, ciphertextWithTag, additionalData []byte) ([]byte, error) {
	if len(ciphertextWithTag) < 16 {
		return nil, ErrAuthFailed
	}
	ct := ciphertextWithTag[:len(ciphertextWithTag)-16]
	tag := ciphertextWithTag[len(ciphertextWithTag)-16:]

	var n [12]byte
	copy(n[:], nonce)
	var otkBlock [64]byte
	chacha20Block(&a.key, 0, &n, &otkBlock)
	var polyKey [32]byte
	copy(polyKey[:], otkBlock[:32])

	expected := poly1305AEADTag(&polyKey, additionalData, ct)
	if subtle.ConstantTimeCompare(tag, expected[:]) != 1 {
		return nil, ErrAuthFailed
	}

	plain := make([]byte, len(ct))
	chacha20XOR(&a.key, 1, &n, ct, plain)
	out := make([]byte, len(dst)+len(plain))
	copy(out, dst)
	copy(out[len(dst):], plain)
	return out, nil
}

func chachaQuarterRound(s *[16]uint32, a, b, c, d int) {
	s[a] += s[b]
	s[d] = bits.RotateLeft32(s[d]^s[a], 16)
	s[c] += s[d]
	s[b] = bits.RotateLeft32(s[b]^s[c], 12)
	s[a] += s[b]
	s[d] = bits.RotateLeft32(s[d]^s[a], 8)
	s[c] += s[d]
	s[b] = bits.RotateLeft32(s[b]^s[c], 7)
}

func chacha20Block(key *[32]byte, counter uint32, nonce *[12]byte, out *[64]byte) {
	var st [16]uint32
	st[0] = 0x61707865
	st[1] = 0x3320646e
	st[2] = 0x79622d32
	st[3] = 0x6b206574
	for i := 0; i < 8; i++ {
		st[4+i] = binary.LittleEndian.Uint32(key[i*4 : (i+1)*4])
	}
	st[12] = counter
	st[13] = binary.LittleEndian.Uint32(nonce[0:4])
	st[14] = binary.LittleEndian.Uint32(nonce[4:8])
	st[15] = binary.LittleEndian.Uint32(nonce[8:12])

	w := st
	for i := 0; i < 10; i++ {
		chachaQuarterRound(&w, 0, 4, 8, 12)
		chachaQuarterRound(&w, 1, 5, 9, 13)
		chachaQuarterRound(&w, 2, 6, 10, 14)
		chachaQuarterRound(&w, 3, 7, 11, 15)
		chachaQuarterRound(&w, 0, 5, 10, 15)
		chachaQuarterRound(&w, 1, 6, 11, 12)
		chachaQuarterRound(&w, 2, 7, 8, 13)
		chachaQuarterRound(&w, 3, 4, 9, 14)
	}
	for i := 0; i < 16; i++ {
		binary.LittleEndian.PutUint32(out[i*4:(i+1)*4], w[i]+st[i])
	}
}

func chacha20XOR(key *[32]byte, startCounter uint32, nonce *[12]byte, src, dst []byte) {
	var block [64]byte
	ctr := startCounter
	for off := 0; off < len(src); off += 64 {
		chacha20Block(key, ctr, nonce, &block)
		ctr++
		rem := len(src) - off
		if rem > 64 {
			rem = 64
		}
		for i := 0; i < rem; i++ {
			dst[off+i] = src[off+i] ^ block[i]
		}
	}
}

func poly1305AEADTag(otk *[32]byte, aad, ct []byte) [16]byte {
	var macData []byte
	macData = append(macData, aad...)
	if rem := len(aad) % 16; rem != 0 {
		macData = append(macData, make([]byte, 16-rem)...)
	}
	macData = append(macData, ct...)
	if rem := len(ct) % 16; rem != 0 {
		macData = append(macData, make([]byte, 16-rem)...)
	}
	var lens [16]byte
	binary.LittleEndian.PutUint64(lens[0:8], uint64(len(aad)))
	binary.LittleEndian.PutUint64(lens[8:16], uint64(len(ct)))
	macData = append(macData, lens[:]...)
	return poly1305Sum(macData, otk)
}

func poly1305Sum(msg []byte, key *[32]byte) [16]byte {
	return poly1305Sum26(msg, key)
}

func poly1305Sum26(msg []byte, key *[32]byte) [16]byte {
	t0 := binary.LittleEndian.Uint32(key[0:4])
	t1 := binary.LittleEndian.Uint32(key[4:8])
	t2 := binary.LittleEndian.Uint32(key[8:12])
	t3 := binary.LittleEndian.Uint32(key[12:16])

	r0 := uint64(t0 & 0x3ffffff)
	r1 := uint64(((t0 >> 26) | (t1 << 6)) & 0x3ffff03)
	r2 := uint64(((t1 >> 20) | (t2 << 12)) & 0x3ffc0ff)
	r3 := uint64(((t2 >> 14) | (t3 << 18)) & 0x3f03fff)
	r4 := uint64((t3 >> 8) & 0x00fffff)

	s1 := r1 * 5
	s2 := r2 * 5
	s3 := r3 * 5
	s4 := r4 * 5

	var h0, h1, h2, h3, h4 uint64

	for off := 0; off < len(msg); off += 16 {
		var block [17]byte
		rem := len(msg) - off
		if rem >= 16 {
			copy(block[:16], msg[off:off+16])
			block[16] = 1
		} else {
			copy(block[:rem], msg[off:])
			block[rem] = 1
		}
		b0 := binary.LittleEndian.Uint32(block[0:4])
		b1 := binary.LittleEndian.Uint32(block[4:8])
		b2 := binary.LittleEndian.Uint32(block[8:12])
		b3 := binary.LittleEndian.Uint32(block[12:16])
		hibit := uint64(block[16]) << 24

		h0 += uint64(b0 & 0x3ffffff)
		h1 += uint64(((b0 >> 26) | (b1 << 6)) & 0x3ffffff)
		h2 += uint64(((b1 >> 20) | (b2 << 12)) & 0x3ffffff)
		h3 += uint64(((b2 >> 14) | (b3 << 18)) & 0x3ffffff)
		h4 += uint64(b3>>8) | hibit

		d0 := h0*r0 + h1*s4 + h2*s3 + h3*s2 + h4*s1
		d1 := h0*r1 + h1*r0 + h2*s4 + h3*s3 + h4*s2
		d2 := h0*r2 + h1*r1 + h2*r0 + h3*s4 + h4*s3
		d3 := h0*r3 + h1*r2 + h2*r1 + h3*r0 + h4*s4
		d4 := h0*r4 + h1*r3 + h2*r2 + h3*r1 + h4*r0

		var c uint64
		c = d0 >> 26
		h0 = d0 & 0x3ffffff
		d1 += c
		c = d1 >> 26
		h1 = d1 & 0x3ffffff
		d2 += c
		c = d2 >> 26
		h2 = d2 & 0x3ffffff
		d3 += c
		c = d3 >> 26
		h3 = d3 & 0x3ffffff
		d4 += c
		c = d4 >> 26
		h4 = d4 & 0x3ffffff
		h0 += c * 5
		c = h0 >> 26
		h0 &= 0x3ffffff
		h1 += c
	}

	var c uint64
	c = h1 >> 26
	h1 &= 0x3ffffff
	h2 += c
	c = h2 >> 26
	h2 &= 0x3ffffff
	h3 += c
	c = h3 >> 26
	h3 &= 0x3ffffff
	h4 += c
	c = h4 >> 26
	h4 &= 0x3ffffff
	h0 += c * 5
	c = h0 >> 26
	h0 &= 0x3ffffff
	h1 += c

	// Compute h + -(2^130 - 5) = h + 5 - 2^130
	g0 := h0 + 5
	c = g0 >> 26
	g0 &= 0x3ffffff
	g1 := h1 + c
	c = g1 >> 26
	g1 &= 0x3ffffff
	g2 := h2 + c
	c = g2 >> 26
	g2 &= 0x3ffffff
	g3 := h3 + c
	c = g3 >> 26
	g3 &= 0x3ffffff
	g4 := h4 + c - (1 << 26)

	mask := (g4 >> 63) - 1 // all 1s if h >= 2^130 - 5, else 0
	h0 = (h0 & ^mask) | (g0 & mask)
	h1 = (h1 & ^mask) | (g1 & mask)
	h2 = (h2 & ^mask) | (g2 & mask)
	h3 = (h3 & ^mask) | (g3 & mask)
	h4 = (h4 & ^mask) | (g4 & mask)

	f0 := uint64(uint32(h0) | (uint32(h1) << 26))
	f1 := uint64((uint32(h1) >> 6) | (uint32(h2) << 20))
	f2 := uint64((uint32(h2) >> 12) | (uint32(h3) << 14))
	f3 := uint64((uint32(h3) >> 18) | (uint32(h4) << 8))

	f0 += uint64(binary.LittleEndian.Uint32(key[16:20]))
	f1 += uint64(binary.LittleEndian.Uint32(key[20:24])) + (f0 >> 32)
	f2 += uint64(binary.LittleEndian.Uint32(key[24:28])) + (f1 >> 32)
	f3 += uint64(binary.LittleEndian.Uint32(key[28:32])) + (f2 >> 32)

	var out [16]byte
	binary.LittleEndian.PutUint32(out[0:4], uint32(f0))
	binary.LittleEndian.PutUint32(out[4:8], uint32(f1))
	binary.LittleEndian.PutUint32(out[8:12], uint32(f2))
	binary.LittleEndian.PutUint32(out[12:16], uint32(f3))
	return out
}
