package ai

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const maxSSELineBytes = 1 << 20 // 1 MiB per SSE line cap against unbounded memory allocation

// sseFrame represents a single parsed Server-Sent Events (text/event-stream) dispatch block.
type sseFrame struct {
	Event string
	Data  string
	ID    string
}

// sseDecoder parses W3C Server-Sent Events incrementally over arbitrary TCP chunk boundaries.
type sseDecoder struct {
	br *bufio.Reader
}

func newSSEDecoder(r io.Reader) *sseDecoder {
	return &sseDecoder{
		br: bufio.NewReaderSize(r, 16*1024),
	}
}

func (d *sseDecoder) nextFrame() (sseFrame, error) {
	var eventName string
	var eventID string
	var dataBuf bytes.Buffer
	hasFields := false

	for {
		line, err := d.readBoundedLine()
		if err != nil {
			if errors.Is(err, io.EOF) {
				if hasFields {
					return sseFrame{
						Event: eventName,
						Data:  strings.TrimSuffix(dataBuf.String(), "\n"),
						ID:    eventID,
					}, nil
				}
				return sseFrame{}, io.EOF
			}
			return sseFrame{}, err
		}

		// Empty line dispatches accumulated event block.
		if line == "" {
			if !hasFields {
				continue
			}
			return sseFrame{
				Event: eventName,
				Data:  strings.TrimSuffix(dataBuf.String(), "\n"),
				ID:    eventID,
			}, nil
		}

		// Comment / heartbeat line starting with ':'
		if strings.HasPrefix(line, ":") {
			continue
		}

		field, val, hasColon := strings.Cut(line, ":")
		if hasColon && strings.HasPrefix(val, " ") {
			val = val[1:]
		}

		switch field {
		case "event":
			eventName = val
			hasFields = true
		case "data":
			dataBuf.WriteString(val)
			dataBuf.WriteByte('\n')
			hasFields = true
		case "id":
			eventID = val
			hasFields = true
		}
	}
}

func (d *sseDecoder) readBoundedLine() (string, error) {
	var buf bytes.Buffer
	for {
		chunk, isPrefix, err := d.br.ReadLine()
		if len(chunk) > 0 {
			if buf.Len()+len(chunk) > maxSSELineBytes {
				return "", fmt.Errorf("ai: SSE frame exceeded %d byte limit", maxSSELineBytes)
			}
			buf.Write(chunk)
		}
		if err != nil {
			if errors.Is(err, io.EOF) && buf.Len() > 0 {
				return buf.String(), nil
			}
			return "", err
		}
		if !isPrefix {
			return buf.String(), nil
		}
	}
}

func parseRetryAfterHeader(h string) time.Duration {
	trimmed := strings.TrimSpace(h)
	if trimmed == "" {
		return 0
	}
	if secs, err := strconv.Atoi(trimmed); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(trimmed); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
	}
	return 0
}

func classifyHTTPError(provider string, resp *http.Response, body []byte, secrets ...string) error {
	msg := strings.TrimSpace(string(body))
	var structured struct {
		Error any `json:"error"`
	}
	if json.Unmarshal(body, &structured) == nil && structured.Error != nil {
		switch v := structured.Error.(type) {
		case string:
			if v != "" {
				msg = v
			}
		case map[string]any:
			if m, ok := v["message"].(string); ok && m != "" {
				msg = m
			}
		}
	}
	if len(msg) > 512 {
		msg = msg[:512]
	}
	msg = RedactSecrets(msg, secrets...)
	if msg == "" {
		msg = http.StatusText(resp.StatusCode)
	}

	retryAfter := parseRetryAfterHeader(resp.Header.Get("Retry-After"))
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return &APIError{
			Provider:   provider,
			StatusCode: resp.StatusCode,
			Retryable:  false,
			Message:    msg,
			Err:        ErrAuthenticationFailed,
		}
	case http.StatusTooManyRequests:
		return &APIError{
			Provider:   provider,
			StatusCode: resp.StatusCode,
			RetryAfter: retryAfter,
			Retryable:  true,
			Message:    msg,
			Err:        ErrRateLimited,
		}
	case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return &APIError{
			Provider:   provider,
			StatusCode: resp.StatusCode,
			RetryAfter: retryAfter,
			Retryable:  true,
			Message:    msg,
		}
	default:
		return &APIError{
			Provider:   provider,
			StatusCode: resp.StatusCode,
			Retryable:  false,
			Message:    msg,
		}
	}
}

var sseResponseBufPool = sync.Pool{
	New: func() any {
		return bytes.NewBuffer(make([]byte, 0, 1024))
	},
}

func writeSSEEventBytes(w io.Writer, flush func(), event string, data []byte) error {
	buf := sseResponseBufPool.Get().(*bytes.Buffer)
	buf.Reset()
	buf.Grow(len(event) + len(data) + 16)
	_, _ = buf.WriteString("event: ")
	_, _ = buf.WriteString(event)
	_, _ = buf.WriteString("\ndata: ")
	_, _ = buf.Write(data)
	_, _ = buf.WriteString("\n\n")
	_, err := w.Write(buf.Bytes())
	if buf.Cap() <= 64*1024 {
		sseResponseBufPool.Put(buf)
	}
	if err == nil && flush != nil {
		flush()
	}
	return err
}

// WriteSSEResponse streams a Stream directly to an http.ResponseWriter using standard
// text/event-stream framing (`event: <type>\ndata: <json>\n\n`), flushing after every delta
// through standard ResponseWriter middleware wrappers via http.ResponseController.
func WriteSSEResponse(w http.ResponseWriter, r *http.Request, stream Stream) error {
	defer func() { _ = stream.Close() }()
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	rc := http.NewResponseController(w)
	directFlusher, _ := w.(http.Flusher)
	flush := func() {
		if err := rc.Flush(); err != nil && directFlusher != nil {
			directFlusher.Flush()
		}
	}
	flush()

	for {
		if r != nil && r.Context().Err() != nil {
			return r.Context().Err()
		}
		ev, err := stream.Next()
		if err != nil {
			if errors.Is(err, io.EOF) {
				_ = writeSSEEventBytes(w, flush, "done", []byte("[DONE]"))
				return nil
			}
			errJSON, _ := json.Marshal(map[string]any{"error": err.Error()})
			_ = writeSSEEventBytes(w, flush, "error", errJSON)
			return err
		}
		raw, err := json.Marshal(ev)
		if err != nil {
			return err
		}
		if wErr := writeSSEEventBytes(w, flush, string(ev.Type), raw); wErr != nil {
			return wErr
		}
	}
}
