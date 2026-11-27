// Provenance: First-party RawGo BSON 1.1 implementation incorporated from primitives/bson/stream.go
// and maintained independently within github.com/ericsonweah/rawgo/primitives/rawmongo per AGENTS.md.
package rawmongo

import (
	"encoding/binary"
	"errors"
	"io"
	"sync"
)

// Encoder writes BSON 1.1 documents sequentially to an underlying io.Writer
// (such as a network connection or mongodump-compatible .bson stream), reusing
// an internal scratch buffer across Encode calls.
//
// Encoder is safe for concurrent use across goroutines via internal synchronization.
type Encoder struct {
	mu      sync.Mutex
	w       io.Writer
	limits  Limits
	reg     *Registry
	scratch []byte
}

// NewEncoder returns a streaming BSON Encoder writing to w with DefaultLimits() and DefaultRegistry.
func NewEncoder(w io.Writer) *Encoder {
	return &Encoder{
		w:       w,
		limits:  DefaultLimits(),
		reg:     DefaultRegistry,
		scratch: make([]byte, 0, 512),
	}
}

// SetLimits configures structural and encoding limits on enc.
func (enc *Encoder) SetLimits(limits Limits) {
	enc.mu.Lock()
	enc.limits = limits.normalized()
	enc.mu.Unlock()
}

// SetRegistry configures the custom codec Registry used by enc.
func (enc *Encoder) SetRegistry(reg *Registry) {
	enc.mu.Lock()
	if reg == nil {
		reg = DefaultRegistry
	}
	enc.reg = reg
	enc.mu.Unlock()
}

// Reset retargets enc to write to w while retaining its allocated scratch buffer, Limits, and Registry.
func (enc *Encoder) Reset(w io.Writer) {
	enc.mu.Lock()
	enc.w = w
	enc.scratch = enc.scratch[:0]
	enc.mu.Unlock()
}

// Encode serializes val as a BSON 1.1 document and writes it completely to the underlying io.Writer.
func (enc *Encoder) Encode(val any) error {
	enc.mu.Lock()
	defer enc.mu.Unlock()

	if enc.w == nil {
		return errors.New("bson: Encoder has nil io.Writer")
	}
	out, err := MarshalAppendWithOptions(enc.scratch[:0], val, enc.limits, enc.reg)
	if err != nil {
		return err
	}
	if cap(out) <= 1024*1024 {
		enc.scratch = out[:0]
	}
	n, werr := enc.w.Write(out)
	if werr != nil {
		return werr
	}
	if n != len(out) {
		return io.ErrShortWrite
	}
	return nil
}

// Decoder reads concatenated BSON 1.1 documents sequentially from an io.Reader
// with strict header size checks prior to payload allocation.
//
// Decoder is safe for concurrent use across goroutines via internal synchronization.
type Decoder struct {
	mu      sync.Mutex
	r       io.Reader
	limits  Limits
	reg     *Registry
	scratch []byte
}

// NewDecoder returns a streaming BSON Decoder reading from r with DefaultLimits() and DefaultRegistry.
func NewDecoder(r io.Reader) *Decoder {
	return &Decoder{
		r:       r,
		limits:  DefaultLimits(),
		reg:     DefaultRegistry,
		scratch: make([]byte, 0, 512),
	}
}

// SetLimits configures security and validation limits on dec.
func (dec *Decoder) SetLimits(limits Limits) {
	dec.mu.Lock()
	dec.limits = limits.normalized()
	dec.mu.Unlock()
}

// SetRegistry configures the custom codec Registry used by dec.
func (dec *Decoder) SetRegistry(reg *Registry) {
	dec.mu.Lock()
	if reg == nil {
		reg = DefaultRegistry
	}
	dec.reg = reg
	dec.mu.Unlock()
}

// Reset retargets dec to read from r while retaining its allocated scratch buffer, Limits, and Registry.
func (dec *Decoder) Reset(r io.Reader) {
	dec.mu.Lock()
	dec.r = r
	dec.scratch = dec.scratch[:0]
	dec.mu.Unlock()
}

func (dec *Decoder) readNextIntoScratch() ([]byte, error) {
	if dec.r == nil {
		return nil, errors.New("bson: Decoder has nil io.Reader")
	}
	var hdr [4]byte
	nHdr, err := io.ReadFull(dec.r, hdr[:])
	if err != nil {
		if err == io.EOF && nHdr == 0 {
			// Clean end of document stream.
			return nil, io.EOF
		}
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, &WireError{Offset: nHdr, Kind: ErrTruncatedInput, Detail: "truncated 4-byte document length header"}
		}
		return nil, err
	}

	rawLen := int32(binary.LittleEndian.Uint32(hdr[:]))
	if rawLen < 5 {
		return nil, &WireError{Offset: 0, Kind: ErrInvalidDocument, Detail: "declared stream document length < 5"}
	}
	docLen := int(rawLen)
	lim := dec.limits.normalized()
	if docLen > lim.MaxDocumentSize {
		return nil, &WireError{Offset: 0, Kind: ErrDocumentTooLarge}
	}
	if docLen > lim.MaxAllocationBytes {
		return nil, &WireError{Offset: 0, Kind: ErrAllocationLimitExceeded}
	}

	// Guard against oversized unbacked headers by growing incrementally for > 64 KiB frames.
	const chunkStep = 64 * 1024
	if docLen <= chunkStep {
		if cap(dec.scratch) < docLen {
			dec.scratch = make([]byte, docLen)
		} else {
			dec.scratch = dec.scratch[:docLen]
		}
		copy(dec.scratch[0:4], hdr[:])
		if _, err := io.ReadFull(dec.r, dec.scratch[4:docLen]); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return nil, &WireError{Offset: 4, Kind: ErrTruncatedInput, Detail: "stream ended before declared document length"}
			}
			return nil, err
		}
		return dec.scratch[:docLen], nil
	}

	buf := make([]byte, 4, chunkStep)
	copy(buf, hdr[:])
	rem := docLen - 4
	var tmp [chunkStep]byte
	for rem > 0 {
		toRead := rem
		if toRead > len(tmp) {
			toRead = len(tmp)
		}
		n, rerr := io.ReadFull(dec.r, tmp[:toRead])
		if n > 0 {
			buf = append(buf, tmp[:n]...)
			rem -= n
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) || errors.Is(rerr, io.ErrUnexpectedEOF) {
				return nil, &WireError{Offset: len(buf), Kind: ErrTruncatedInput, Detail: "stream ended before declared document length"}
			}
			return nil, rerr
		}
	}
	return buf, nil
}

// ReadRaw reads, validates, and returns an owned Raw copy of the next BSON document
// from the stream. Returns io.EOF cleanly when no further documents remain.
func (dec *Decoder) ReadRaw() (Raw, error) {
	dec.mu.Lock()
	defer dec.mu.Unlock()

	docBytes, err := dec.readNextIntoScratch()
	if err != nil {
		return nil, err
	}
	if err := Raw(docBytes).ValidateWithLimits(dec.limits); err != nil {
		return nil, err
	}
	cp := make(Raw, len(docBytes))
	copy(cp, docBytes)
	return cp, nil
}

// Decode reads, validates, and unmarshals the next BSON document from the stream into dst.
// Returns io.EOF cleanly when no further documents remain.
func (dec *Decoder) Decode(dst any) error {
	dec.mu.Lock()
	defer dec.mu.Unlock()

	if dst == nil {
		return ErrNilDecodeTarget
	}
	docBytes, err := dec.readNextIntoScratch()
	if err != nil {
		return err
	}
	return UnmarshalWithOptions(docBytes, dst, dec.limits, dec.reg)
}
