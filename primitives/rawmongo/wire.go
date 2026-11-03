package rawmongo

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"math"
	"sync/atomic"
	"unicode/utf8"
)

// MongoDB Wire Protocol OpCodes.
const (
	OpReply       int32 = 1
	OpUpdate      int32 = 2001
	OpInsert      int32 = 2002
	OpQuery       int32 = 2004
	OpGetMore     int32 = 2005
	OpDelete      int32 = 2006
	OpKillCursors int32 = 2007
	OpCompressed  int32 = 2012
	OpMsg         int32 = 2013
)

// OP_MSG flag bit constants per the MongoDB Wire Protocol specification.
const (
	OpMsgFlagChecksumPresent uint32 = 1 << 0
	OpMsgFlagMoreToCome      uint32 = 1 << 1
	OpMsgFlagExhaustAllowed  uint32 = 1 << 16
)

// OP_MSG payload section kinds.
const (
	SectionBody             byte = 0
	SectionDocumentSequence byte = 1
)

// Wire protocol compressor IDs for OP_COMPRESSED (opcode 2012).
const (
	CompressorNoop   byte = 0
	CompressorSnappy byte = 1
	CompressorZlib   byte = 2
	CompressorZstd   byte = 3
)

// Default wire protocol limits defined by MongoDB specifications.
const (
	DefaultMaxBSONObjectSize   = 16 * 1024 * 1024 // 16 MiB
	DefaultMaxMessageSizeBytes = 48_000_000       // 48 MB
	DefaultMaxWriteBatchSize   = 100_000
	WireHeaderSize             = 16
)

// Wire protocol sentinel errors.
var (
	ErrWireFrameInvalid     = errors.New("rawmongo: invalid wire protocol message framing")
	ErrWireMessageTooLarge  = errors.New("rawmongo: wire message exceeds maximum allowed byte size")
	ErrWireChecksumMismatch = errors.New("rawmongo: OP_MSG CRC-32C checksum mismatch")
	ErrUnsupportedOpCode    = errors.New("rawmongo: unsupported wire protocol opcode")
	ErrUnsupportedCompressor = errors.New("rawmongo: unsupported OP_COMPRESSED compressor ID")
)

var (
	crc32cTable   = crc32.MakeTable(crc32.Castagnoli)
	globalReqID   atomic.Int32
)

// NextRequestID returns a monotonically increasing positive 32-bit wire request ID.
func NextRequestID() int32 {
	id := globalReqID.Add(1)
	if id <= 0 {
		globalReqID.CompareAndSwap(id, 1)
		return 1
	}
	return id
}

// MsgHeader represents the standard 16-byte MongoDB wire message header.
type MsgHeader struct {
	MessageLength int32
	RequestID     int32
	ResponseTo    int32
	OpCode        int32
}

// Encode writes the 16-byte little-endian header into dst (which must be at least 16 bytes).
func (h MsgHeader) Encode(dst []byte) {
	binary.LittleEndian.PutUint32(dst[0:4], uint32(h.MessageLength))
	binary.LittleEndian.PutUint32(dst[4:8], uint32(h.RequestID))
	binary.LittleEndian.PutUint32(dst[8:12], uint32(h.ResponseTo))
	binary.LittleEndian.PutUint32(dst[12:16], uint32(h.OpCode))
}

// DecodeMsgHeader decodes a 16-byte wire header from b.
func DecodeMsgHeader(b []byte) (MsgHeader, error) {
	if len(b) < WireHeaderSize {
		return MsgHeader{}, ErrWireFrameInvalid
	}
	return MsgHeader{
		MessageLength: int32(binary.LittleEndian.Uint32(b[0:4])),
		RequestID:     int32(binary.LittleEndian.Uint32(b[4:8])),
		ResponseTo:    int32(binary.LittleEndian.Uint32(b[8:12])),
		OpCode:        int32(binary.LittleEndian.Uint32(b[12:16])),
	}, nil
}

// DocumentSequence represents a Kind 1 OP_MSG section containing a command field
// identifier (such as "documents", "updates", or "deletes") and concatenated BSON documents.
type DocumentSequence struct {
	Identifier string
	Documents  []Raw
}

// OpMsgPacket represents a complete OP_MSG (opcode 2013) wire message.
type OpMsgPacket struct {
	FlagBits    uint32
	Body        Raw
	Sequences   []DocumentSequence
	Checksum    uint32
	HasChecksum bool
}

// AllSectionDocuments returns a merged command document view by combining Body with
// any Kind 1 DocumentSequence sections as BSON array elements when needed.
func (p *OpMsgPacket) AllSectionDocuments() (Raw, error) {
	if p == nil || len(p.Body) == 0 {
		return nil, ErrWireFrameInvalid
	}
	if len(p.Sequences) == 0 {
		return p.Body, nil
	}
	// Strip trailing 0x00 from Body and append Kind 1 sequences as BSON arrays.
	if err := p.Body.Validate(); err != nil {
		return nil, err
	}
	out := make([]byte, 0, len(p.Body)+256)
	out = append(out, p.Body[:len(p.Body)-1]...)
	for _, seq := range p.Sequences {
		out = append(out, byte(TypeArray))
		out = append(out, seq.Identifier...)
		out = append(out, 0x00)
		arrMark := len(out)
		out = append(out, 0, 0, 0, 0)
		for idx, doc := range seq.Documents {
			out = append(out, byte(TypeEmbeddedDoc))
			out = append(out, arrayIndexKey(idx)...)
			out = append(out, 0x00)
			out = append(out, doc...)
		}
		out = append(out, 0x00)
		arrLen := len(out) - arrMark
		binary.LittleEndian.PutUint32(out[arrMark:arrMark+4], uint32(int32(arrLen)))
	}
	out = append(out, 0x00)
	if len(out) > math.MaxInt32 {
		return nil, ErrWireMessageTooLarge
	}
	binary.LittleEndian.PutUint32(out[0:4], uint32(int32(len(out))))
	return Raw(out), nil
}

// Encode serializes p into a complete OP_MSG wire frame including the 16-byte header.
func (p *OpMsgPacket) Encode(requestID, responseTo int32) ([]byte, error) {
	if p == nil || len(p.Body) < 5 {
		return nil, ErrWireFrameInvalid
	}
	if err := p.Body.Validate(); err != nil {
		return nil, err
	}

	flags := p.FlagBits
	if p.HasChecksum {
		flags |= OpMsgFlagChecksumPresent
	}
	const knownFlagMask = OpMsgFlagChecksumPresent | OpMsgFlagMoreToCome | OpMsgFlagExhaustAllowed
	if (flags &^ knownFlagMask) != 0 && (flags&0xFFFF) != (flags&knownFlagMask&0xFFFF) {
		// Required bits 0..15 other than bits 0 and 1 must not be set.
		return nil, fmt.Errorf("%w: unknown required OP_MSG flag bits 0x%x", ErrWireFrameInvalid, flags)
	}

	totalLen := WireHeaderSize + 4 + 1 + len(p.Body)
	for _, seq := range p.Sequences {
		if seq.Identifier == "" || !utf8.ValidString(seq.Identifier) {
			return nil, fmt.Errorf("%w: invalid document sequence identifier %q", ErrWireFrameInvalid, seq.Identifier)
		}
		for i := 0; i < len(seq.Identifier); i++ {
			if seq.Identifier[i] == 0 {
				return nil, fmt.Errorf("%w: embedded NUL in sequence identifier", ErrWireFrameInvalid)
			}
		}
		seqDocsLen := 0
		for _, doc := range seq.Documents {
			if err := doc.Validate(); err != nil {
				return nil, err
			}
			seqDocsLen += len(doc)
		}
		// 1 byte kind + 4 byte section size + identifier cstring + docs
		totalLen += 1 + 4 + len(seq.Identifier) + 1 + seqDocsLen
	}
	if (flags & OpMsgFlagChecksumPresent) != 0 {
		totalLen += 4
	}
	if totalLen > DefaultMaxMessageSizeBytes || totalLen > math.MaxInt32 {
		return nil, ErrWireMessageTooLarge
	}

	buf := make([]byte, totalLen)
	hdr := MsgHeader{
		MessageLength: int32(totalLen),
		RequestID:     requestID,
		ResponseTo:    responseTo,
		OpCode:        OpMsg,
	}
	hdr.Encode(buf[0:16])
	binary.LittleEndian.PutUint32(buf[16:20], flags)

	pos := 20
	// Section Kind 0: Body
	buf[pos] = SectionBody
	pos++
	copy(buf[pos:pos+len(p.Body)], p.Body)
	pos += len(p.Body)

	// Section Kind 1: Document Sequences
	for _, seq := range p.Sequences {
		buf[pos] = SectionDocumentSequence
		pos++
		secStart := pos
		pos += 4 // reserve 4-byte section size
		copy(buf[pos:], seq.Identifier)
		pos += len(seq.Identifier)
		buf[pos] = 0x00
		pos++
		for _, doc := range seq.Documents {
			copy(buf[pos:pos+len(doc)], doc)
			pos += len(doc)
		}
		secSize := pos - secStart
		binary.LittleEndian.PutUint32(buf[secStart:secStart+4], uint32(int32(secSize)))
	}

	if (flags & OpMsgFlagChecksumPresent) != 0 {
		sum := crc32.Checksum(buf[:pos], crc32cTable)
		p.Checksum = sum
		binary.LittleEndian.PutUint32(buf[pos:pos+4], sum)
	}

	return buf, nil
}

// EncodeCompressed serializes p as an OP_MSG and wraps it in an OP_COMPRESSED (opcode 2012)
// frame using the specified compressorID (CompressorZlib or CompressorNoop).
func (p *OpMsgPacket) EncodeCompressed(requestID, responseTo int32, compressorID byte, zlibLevel int) ([]byte, error) {
	uncompressedFrame, err := p.Encode(requestID, responseTo)
	if err != nil {
		return nil, err
	}
	innerPayload := uncompressedFrame[WireHeaderSize:]
	uncompressedSize := len(innerPayload)

	var compressedPayload []byte
	switch compressorID {
	case CompressorNoop:
		compressedPayload = innerPayload
	case CompressorZlib:
		var b bytes.Buffer
		lvl := zlibLevel
		if lvl < zlib.HuffmanOnly || lvl > zlib.BestCompression {
			lvl = zlib.DefaultCompression
		}
		zw, err := zlib.NewWriterLevel(&b, lvl)
		if err != nil {
			return nil, err
		}
		if _, err := zw.Write(innerPayload); err != nil {
			_ = zw.Close()
			return nil, err
		}
		if err := zw.Close(); err != nil {
			return nil, err
		}
		compressedPayload = b.Bytes()
	default:
		return nil, fmt.Errorf("%w: %d", ErrUnsupportedCompressor, compressorID)
	}

	// OP_COMPRESSED layout:
	// 16-byte MsgHeader + int32 originalOpCode + int32 uncompressedSize + uint8 compressorID + compressedPayload
	totalLen := WireHeaderSize + 4 + 4 + 1 + len(compressedPayload)
	if totalLen > DefaultMaxMessageSizeBytes || totalLen > math.MaxInt32 {
		return nil, ErrWireMessageTooLarge
	}
	out := make([]byte, totalLen)
	hdr := MsgHeader{
		MessageLength: int32(totalLen),
		RequestID:     requestID,
		ResponseTo:    responseTo,
		OpCode:        OpCompressed,
	}
	hdr.Encode(out[0:16])
	binary.LittleEndian.PutUint32(out[16:20], uint32(OpMsg))
	binary.LittleEndian.PutUint32(out[20:24], uint32(int32(uncompressedSize)))
	out[24] = compressorID
	copy(out[25:], compressedPayload)
	return out, nil
}

// ReadWireMessage reads and validates a single wire protocol message from r.
// Supports OP_MSG (2013), OP_COMPRESSED (2012), OP_REPLY (1), and OP_QUERY (2004).
func ReadWireMessage(r io.Reader, maxMessageBytes int) (MsgHeader, *OpMsgPacket, error) {
	if maxMessageBytes <= 0 {
		maxMessageBytes = DefaultMaxMessageSizeBytes
	}
	var hdrBuf [WireHeaderSize]byte
	if _, err := io.ReadFull(r, hdrBuf[:]); err != nil {
		return MsgHeader{}, nil, err
	}
	hdr, err := DecodeMsgHeader(hdrBuf[:])
	if err != nil {
		return MsgHeader{}, nil, err
	}
	if hdr.MessageLength < WireHeaderSize {
		return hdr, nil, fmt.Errorf("%w: messageLength %d < 16", ErrWireFrameInvalid, hdr.MessageLength)
	}
	if int(hdr.MessageLength) > maxMessageBytes {
		return hdr, nil, fmt.Errorf("%w: messageLength %d > %d", ErrWireMessageTooLarge, hdr.MessageLength, maxMessageBytes)
	}

	frame := make([]byte, int(hdr.MessageLength))
	copy(frame[0:WireHeaderSize], hdrBuf[:])
	if _, err := io.ReadFull(r, frame[WireHeaderSize:]); err != nil {
		if errors.Is(err, io.EOF) {
			return hdr, nil, io.ErrUnexpectedEOF
		}
		return hdr, nil, err
	}
	return DecodeWireFrame(frame, maxMessageBytes)
}

// DecodeWireFrame decodes a complete wire frame (beginning with the 16-byte header).
func DecodeWireFrame(frame []byte, maxMessageBytes int) (MsgHeader, *OpMsgPacket, error) {
	if maxMessageBytes <= 0 {
		maxMessageBytes = DefaultMaxMessageSizeBytes
	}
	hdr, err := DecodeMsgHeader(frame)
	if err != nil {
		return MsgHeader{}, nil, err
	}
	if int(hdr.MessageLength) != len(frame) || hdr.MessageLength < WireHeaderSize {
		return hdr, nil, fmt.Errorf("%w: declared length %d != buffer length %d", ErrWireFrameInvalid, hdr.MessageLength, len(frame))
	}
	if len(frame) > maxMessageBytes {
		return hdr, nil, ErrWireMessageTooLarge
	}

	switch hdr.OpCode {
	case OpMsg:
		pkt, err := decodeOpMsgFrame(frame)
		return hdr, pkt, err
	case OpCompressed:
		return decodeOpCompressedFrame(hdr, frame, maxMessageBytes)
	case OpReply:
		pkt, err := decodeOpReplyFrame(frame)
		return hdr, pkt, err
	case OpQuery:
		pkt, err := decodeOpQueryFrame(frame)
		return hdr, pkt, err
	default:
		return hdr, nil, fmt.Errorf("%w: opcode %d", ErrUnsupportedOpCode, hdr.OpCode)
	}
}

func decodeOpCompressedFrame(outerHdr MsgHeader, frame []byte, maxMessageBytes int) (MsgHeader, *OpMsgPacket, error) {
	if len(frame) < WireHeaderSize+9 {
		return outerHdr, nil, ErrWireFrameInvalid
	}
	origOpCode := int32(binary.LittleEndian.Uint32(frame[16:20]))
	uncompressedSize := int(int32(binary.LittleEndian.Uint32(frame[20:24])))
	compressorID := frame[24]
	compressedData := frame[25:]

	if uncompressedSize < 0 || uncompressedSize+WireHeaderSize > maxMessageBytes {
		return outerHdr, nil, ErrWireMessageTooLarge
	}

	var decompressed []byte
	switch compressorID {
	case CompressorNoop:
		if len(compressedData) != uncompressedSize {
			return outerHdr, nil, ErrWireFrameInvalid
		}
		decompressed = make([]byte, uncompressedSize)
		copy(decompressed, compressedData)
	case CompressorZlib:
		zr, err := zlib.NewReader(bytes.NewReader(compressedData))
		if err != nil {
			return outerHdr, nil, fmt.Errorf("%w: zlib header: %v", ErrWireFrameInvalid, err)
		}
		defer zr.Close()
		limited := io.LimitReader(zr, int64(uncompressedSize)+1)
		out, err := io.ReadAll(limited)
		if err != nil {
			return outerHdr, nil, fmt.Errorf("%w: zlib read: %v", ErrWireFrameInvalid, err)
		}
		if len(out) != uncompressedSize {
			return outerHdr, nil, fmt.Errorf("%w: decompressed length %d != declared %d", ErrWireFrameInvalid, len(out), uncompressedSize)
		}
		decompressed = out
	default:
		return outerHdr, nil, fmt.Errorf("%w: %d", ErrUnsupportedCompressor, compressorID)
	}

	innerFrame := make([]byte, WireHeaderSize+len(decompressed))
	innerHdr := MsgHeader{
		MessageLength: int32(len(innerFrame)),
		RequestID:     outerHdr.RequestID,
		ResponseTo:    outerHdr.ResponseTo,
		OpCode:        origOpCode,
	}
	innerHdr.Encode(innerFrame[0:16])
	copy(innerFrame[16:], decompressed)
	return DecodeWireFrame(innerFrame, maxMessageBytes)
}

func decodeOpMsgFrame(frame []byte) (*OpMsgPacket, error) {
	if len(frame) < WireHeaderSize+4+1+5 {
		return nil, ErrWireFrameInvalid
	}
	flags := binary.LittleEndian.Uint32(frame[16:20])
	// Check that unknown required flag bits (bits 0..15 other than 0 and 1) are not set.
	if (flags & 0xFFFC) != 0 {
		return nil, fmt.Errorf("%w: unknown required OP_MSG flag bits 0x%x", ErrWireFrameInvalid, flags)
	}

	endPos := len(frame)
	var checksum uint32
	hasChecksum := (flags & OpMsgFlagChecksumPresent) != 0
	if hasChecksum {
		if endPos < WireHeaderSize+4+1+5+4 {
			return nil, ErrWireFrameInvalid
		}
		checksum = binary.LittleEndian.Uint32(frame[endPos-4 : endPos])
		computed := crc32.Checksum(frame[:endPos-4], crc32cTable)
		if checksum != computed {
			return nil, fmt.Errorf("%w: wire=0x%08x computed=0x%08x", ErrWireChecksumMismatch, checksum, computed)
		}
		endPos -= 4
	}

	pkt := &OpMsgPacket{
		FlagBits:    flags,
		Checksum:    checksum,
		HasChecksum: hasChecksum,
	}

	pos := 20
	for pos < endPos {
		kind := frame[pos]
		pos++
		switch kind {
		case SectionBody:
			if pos+4 > endPos {
				return nil, ErrWireFrameInvalid
			}
			docLen := int(int32(binary.LittleEndian.Uint32(frame[pos : pos+4])))
			if docLen < 5 || pos+docLen > endPos {
				return nil, ErrWireFrameInvalid
			}
			docBytes := make(Raw, docLen)
			copy(docBytes, frame[pos:pos+docLen])
			if err := docBytes.Validate(); err != nil {
				return nil, err
			}
			if pkt.Body == nil {
				pkt.Body = docBytes
			}
			pos += docLen

		case SectionDocumentSequence:
			if pos+4 > endPos {
				return nil, ErrWireFrameInvalid
			}
			secSize := int(int32(binary.LittleEndian.Uint32(frame[pos : pos+4])))
			if secSize < 5 || pos+secSize > endPos {
				return nil, ErrWireFrameInvalid
			}
			secEnd := pos + secSize
			pos += 4
			// Read C-string identifier
			nulIdx := bytes.IndexByte(frame[pos:secEnd], 0x00)
			if nulIdx <= 0 {
				return nil, ErrWireFrameInvalid
			}
			ident := string(frame[pos : pos+nulIdx])
			if !utf8.ValidString(ident) {
				return nil, ErrInvalidUTF8
			}
			pos += nulIdx + 1
			var docs []Raw
			for pos < secEnd {
				if pos+4 > secEnd {
					return nil, ErrWireFrameInvalid
				}
				dLen := int(int32(binary.LittleEndian.Uint32(frame[pos : pos+4])))
				if dLen < 5 || pos+dLen > secEnd {
					return nil, ErrWireFrameInvalid
				}
				dCopy := make(Raw, dLen)
				copy(dCopy, frame[pos:pos+dLen])
				if err := dCopy.Validate(); err != nil {
					return nil, err
				}
				docs = append(docs, dCopy)
				pos += dLen
			}
			pkt.Sequences = append(pkt.Sequences, DocumentSequence{
				Identifier: ident,
				Documents:  docs,
			})

		default:
			return nil, fmt.Errorf("%w: unknown OP_MSG section kind %d", ErrWireFrameInvalid, kind)
		}
	}

	if pkt.Body == nil {
		return nil, fmt.Errorf("%w: OP_MSG missing Kind 0 body section", ErrWireFrameInvalid)
	}
	return pkt, nil
}

// decodeOpReplyFrame decodes a legacy OP_REPLY (opcode 1) frame into an OpMsgPacket.
func decodeOpReplyFrame(frame []byte) (*OpMsgPacket, error) {
	// Header(16) + responseFlags(4) + cursorID(8) + startingFrom(4) + numberReturned(4) = 36 bytes
	if len(frame) < 36 {
		return nil, ErrWireFrameInvalid
	}
	numReturned := int(int32(binary.LittleEndian.Uint32(frame[32:36])))
	pos := 36
	if numReturned <= 0 || pos >= len(frame) {
		emptyDoc, _ := Marshal(D{{Key: "ok", Value: int32(1)}})
		return &OpMsgPacket{Body: Raw(emptyDoc)}, nil
	}
	if pos+4 > len(frame) {
		return nil, ErrWireFrameInvalid
	}
	docLen := int(int32(binary.LittleEndian.Uint32(frame[pos : pos+4])))
	if docLen < 5 || pos+docLen > len(frame) {
		return nil, ErrWireFrameInvalid
	}
	doc := make(Raw, docLen)
	copy(doc, frame[pos:pos+docLen])
	if err := doc.Validate(); err != nil {
		return nil, err
	}
	return &OpMsgPacket{Body: doc}, nil
}

// decodeOpQueryFrame decodes a legacy OP_QUERY (opcode 2004, e.g. admin.$cmd hello/isMaster) into an OpMsgPacket.
func decodeOpQueryFrame(frame []byte) (*OpMsgPacket, error) {
	// Header(16) + flags(4) + fullCollectionName(cstring) + numberToSkip(4) + numberToReturn(4) + query(BSON)
	if len(frame) < 20+1+8+5 {
		return nil, ErrWireFrameInvalid
	}
	pos := 20
	nulIdx := bytes.IndexByte(frame[pos:], 0x00)
	if nulIdx <= 0 {
		return nil, ErrWireFrameInvalid
	}
	ns := string(frame[pos : pos+nulIdx])
	pos += nulIdx + 1
	if pos+8+5 > len(frame) {
		return nil, ErrWireFrameInvalid
	}
	pos += 8 // skip numberToSkip + numberToReturn
	docLen := int(int32(binary.LittleEndian.Uint32(frame[pos : pos+4])))
	if docLen < 5 || pos+docLen > len(frame) {
		return nil, ErrWireFrameInvalid
	}
	rawDoc := Raw(frame[pos : pos+docLen])
	if err := rawDoc.Validate(); err != nil {
		return nil, err
	}
	dbName := "admin"
	if dot := bytes.IndexByte([]byte(ns), '.'); dot > 0 {
		dbName = ns[:dot]
	}
	// Inject $db if not present
	if _, err := rawDoc.Lookup("$db"); err != nil {
		var d D
		if err := Unmarshal(rawDoc, &d); err != nil {
			return nil, err
		}
		d = append(d, E{Key: "$db", Value: dbName})
		marshaled, err := Marshal(d)
		if err != nil {
			return nil, err
		}
		rawDoc = Raw(marshaled)
	} else {
		rawDoc = rawDoc.Clone()
	}
	return &OpMsgPacket{Body: rawDoc}, nil
}

// EncodeOpReply encodes a legacy OP_REPLY (opcode 1) frame for handshake compatibility.
func EncodeOpReply(requestID, responseTo int32, doc Raw) ([]byte, error) {
	if err := doc.Validate(); err != nil {
		return nil, err
	}
	totalLen := 36 + len(doc)
	buf := make([]byte, totalLen)
	hdr := MsgHeader{
		MessageLength: int32(totalLen),
		RequestID:     requestID,
		ResponseTo:    responseTo,
		OpCode:        OpReply,
	}
	hdr.Encode(buf[0:16])
	// responseFlags = 0, cursorID = 0, startingFrom = 0, numberReturned = 1
	binary.LittleEndian.PutUint32(buf[32:36], 1)
	copy(buf[36:], doc)
	return buf, nil
}
