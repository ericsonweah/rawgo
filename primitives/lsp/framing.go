package lsp

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
)

const (
	// DefaultMaxContentLength is the default maximum JSON-RPC payload size (16 MiB)
	// accepted by FrameReader and FrameWriter to prevent unbounded memory allocation.
	DefaultMaxContentLength = 16 * 1024 * 1024

	// DefaultMaxHeaderBytes bounds total header bytes per LSP message (8 KiB).
	DefaultMaxHeaderBytes = 8 * 1024

	maxHeaderLines = 32
)

var (
	// ErrContentLengthExceeded indicates a frame's Content-Length exceeds MaxContentLength.
	ErrContentLengthExceeded = errors.New("lsp: Content-Length exceeds maximum allowed limit")
	// ErrMissingContentLength indicates an LSP header block omitted Content-Length.
	ErrMissingContentLength = errors.New("lsp: missing Content-Length header")
	// ErrInvalidHeader indicates a malformed LSP base-protocol header line.
	ErrInvalidHeader = errors.New("lsp: invalid message header")
	// ErrHeaderTooLarge indicates LSP headers exceeded DefaultMaxHeaderBytes or line limits.
	ErrHeaderTooLarge = errors.New("lsp: message headers exceed maximum allowed size")
)

// FrameReader decodes LSP 3.17 "Content-Length: <N>\r\n\r\n<JSON>" frames from an io.Reader
// with strict header and payload size bounds.
type FrameReader struct {
	br               *bufio.Reader
	MaxContentLength int
	MaxHeaderBytes   int
}

// NewFrameReader wraps r in a bounded LSP FrameReader using DefaultMaxContentLength (16 MiB).
func NewFrameReader(r io.Reader) *FrameReader {
	br, ok := r.(*bufio.Reader)
	if !ok {
		br = bufio.NewReaderSize(r, 8192)
	}
	return &FrameReader{
		br:               br,
		MaxContentLength: DefaultMaxContentLength,
		MaxHeaderBytes:   DefaultMaxHeaderBytes,
	}
}

func (fr *FrameReader) effectiveMaxContent() int {
	if fr.MaxContentLength <= 0 {
		return DefaultMaxContentLength
	}
	return fr.MaxContentLength
}

func (fr *FrameReader) effectiveMaxHeader() int {
	if fr.MaxHeaderBytes <= 0 {
		return DefaultMaxHeaderBytes
	}
	return fr.MaxHeaderBytes
}

// ReadFrame reads a single LSP Content-Length framed payload.
// It returns io.EOF if the underlying stream ends cleanly before a new frame begins.
func (fr *FrameReader) ReadFrame() ([]byte, error) {
	maxContent := fr.effectiveMaxContent()
	maxHdr := fr.effectiveMaxHeader()

	contentLength := -1
	totalHeaderBytes := 0
	linesRead := 0

	for {
		if linesRead >= maxHeaderLines {
			return nil, ErrHeaderTooLarge
		}
		line, err := fr.readBoundedCRLFLine(maxHdr - totalHeaderBytes)
		if err != nil {
			if errors.Is(err, io.EOF) && totalHeaderBytes == 0 && linesRead == 0 && len(line) == 0 {
				return nil, io.EOF
			}
			if errors.Is(err, io.EOF) {
				return nil, io.ErrUnexpectedEOF
			}
			return nil, err
		}

		totalHeaderBytes += len(line)
		linesRead++

		// Require exact CRLF termination per LSP 3.17 base protocol.
		if len(line) < 2 || line[len(line)-2] != '\r' || line[len(line)-1] != '\n' {
			return nil, fmt.Errorf("%w: header line missing CRLF terminator", ErrInvalidHeader)
		}

		trimmed := line[:len(line)-2]
		if len(trimmed) == 0 {
			// Empty "\r\n" terminates the header section.
			break
		}

		colon := bytes.IndexByte(trimmed, ':')
		if colon <= 0 {
			return nil, fmt.Errorf("%w: missing colon separator", ErrInvalidHeader)
		}

		name := string(bytes.TrimSpace(trimmed[:colon]))
		val := string(bytes.TrimSpace(trimmed[colon+1:]))

		if strings.EqualFold(name, "Content-Length") {
			if val == "" || !isDigitsOnly(val) {
				return nil, fmt.Errorf("%w: invalid Content-Length %q", ErrInvalidHeader, val)
			}
			parsed, parseErr := strconv.ParseInt(val, 10, 64)
			if parseErr != nil || parsed < 0 {
				return nil, fmt.Errorf("%w: invalid Content-Length %q", ErrInvalidHeader, val)
			}
			if parsed > int64(maxContent) {
				return nil, fmt.Errorf("%w: %d > %d", ErrContentLengthExceeded, parsed, maxContent)
			}
			n := int(parsed)
			if contentLength != -1 && contentLength != n {
				return nil, fmt.Errorf("%w: conflicting Content-Length headers", ErrInvalidHeader)
			}
			contentLength = n
		}
	}

	if contentLength < 0 {
		return nil, ErrMissingContentLength
	}
	if contentLength == 0 {
		return []byte{}, nil
	}

	payload := make([]byte, contentLength)
	if _, err := io.ReadFull(fr.br, payload); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, io.ErrUnexpectedEOF
		}
		return nil, err
	}
	return payload, nil
}

func (fr *FrameReader) readBoundedCRLFLine(limit int) ([]byte, error) {
	if limit <= 0 {
		return nil, ErrHeaderTooLarge
	}
	var buf []byte
	for {
		b, err := fr.br.ReadByte()
		if err != nil {
			return buf, err
		}
		buf = append(buf, b)
		if len(buf) > limit {
			return nil, ErrHeaderTooLarge
		}
		if b == '\n' {
			return buf, nil
		}
	}
}

func isDigitsOnly(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return len(s) > 0
}

// FrameWriter encodes LSP 3.17 "Content-Length: <N>\r\n\r\n<JSON>" frames onto an io.Writer
// safely across concurrent goroutines.
type FrameWriter struct {
	mu               sync.Mutex
	w                io.Writer
	MaxContentLength int
}

// NewFrameWriter wraps w in a thread-safe LSP FrameWriter using DefaultMaxContentLength (16 MiB).
func NewFrameWriter(w io.Writer) *FrameWriter {
	return &FrameWriter{
		w:                w,
		MaxContentLength: DefaultMaxContentLength,
	}
}

// WriteFrame writes a single Content-Length header block followed by payload atomically.
func (fw *FrameWriter) WriteFrame(payload []byte) error {
	maxContent := fw.MaxContentLength
	if maxContent <= 0 {
		maxContent = DefaultMaxContentLength
	}
	if len(payload) > maxContent {
		return fmt.Errorf("%w: %d > %d", ErrContentLengthExceeded, len(payload), maxContent)
	}

	header := "Content-Length: " + strconv.Itoa(len(payload)) + "\r\n\r\n"

	fw.mu.Lock()
	defer fw.mu.Unlock()

	if _, err := io.WriteString(fw.w, header); err != nil {
		return err
	}
	if len(payload) == 0 {
		return nil
	}
	_, err := fw.w.Write(payload)
	return err
}
