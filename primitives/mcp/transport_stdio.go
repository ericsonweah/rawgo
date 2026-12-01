package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
)

type lineReadResult struct {
	line []byte
	err  error
}

var stdioFramePool = sync.Pool{
	New: func() any {
		return bytes.NewBuffer(make([]byte, 0, 1024))
	},
}

// ServeIO serves newline-delimited JSON-RPC 2.0 MCP traffic over an arbitrary
// io.Reader / io.Writer pair (such as os.Stdin / io.Stdout or a MemoryPipe).
func ServeIO(ctx context.Context, srv *Server, in io.Reader, out io.Writer) error {
	if srv == nil {
		return errors.New("mcp: server must not be nil")
	}
	return srv.ServeIO(ctx, in, out)
}

// ServeIO serves a single multiplexed MCP session over in and out until EOF or ctx cancellation.
func (s *Server) ServeIO(ctx context.Context, in io.Reader, out io.Writer) error {
	if in == nil || out == nil {
		return errors.New("mcp: ServeIO requires non-nil reader and writer")
	}

	maxBytes := s.MaxMessageBytes()
	var writeMu sync.Mutex
	writeFrame := func(raw []byte) error {
		if len(raw) > maxBytes {
			return ErrMessageTooLarge
		}
		buf := stdioFramePool.Get().(*bytes.Buffer)
		buf.Reset()
		defer func() {
			if buf.Cap() <= 64*1024 {
				stdioFramePool.Put(buf)
			}
		}()

		// Ensure single-line framing by compacting if raw contains literal newlines.
		if bytes.IndexByte(raw, '\n') != -1 || bytes.IndexByte(raw, '\r') != -1 {
			if err := json.Compact(buf, raw); err != nil {
				buf.Reset()
				_, _ = buf.Write(raw)
			}
		} else {
			_, _ = buf.Write(raw)
		}
		_ = buf.WriteByte('\n')

		writeMu.Lock()
		_, err := out.Write(buf.Bytes())
		writeMu.Unlock()
		return err
	}

	sess := newServerSession(s, "", func(_ ID, rawJSON []byte) error {
		return writeFrame(rawJSON)
	})
	s.registerSession(sess)

	sessionCtx, sessionCancel := context.WithCancel(ctx)
	var reqWG sync.WaitGroup
	defer func() {
		if ctx.Err() != nil {
			sessionCancel()
		}
		reqWG.Wait()
		sessionCancel()
		s.unregisterSession(sess.id)
	}()

	lineCh := make(chan lineReadResult, 16)
	stopRead := make(chan struct{})
	var readWG sync.WaitGroup
	if mp, ok := in.(*MemoryPipe); ok {
		readWG.Add(1)
		go func() {
			defer readWG.Done()
			readLoop(mp, maxBytes, lineCh, stopRead)
		}()
		defer func() {
			close(stopRead)
			mp.rx.closeReader()
			readWG.Wait()
		}()
	} else {
		go readLoop(in, maxBytes, lineCh, stopRead)
		defer close(stopRead)
	}

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case res, ok := <-lineCh:
			if !ok {
				return nil
			}
			if res.err != nil {
				if errors.Is(res.err, ErrMessageTooLarge) {
					errResp := NewErrorResponse(NullID(), NewError(CodeInvalidRequest, ErrMessageTooLarge.Error()))
					if b, mErr := json.Marshal(errResp); mErr == nil {
						_ = writeFrame(b)
					}
					continue
				}
				if errors.Is(res.err, io.EOF) || errors.Is(res.err, io.ErrClosedPipe) {
					return nil
				}
				return res.err
			}

			trimmed := bytes.TrimSpace(res.line)
			if len(trimmed) == 0 {
				continue
			}

			payload := decodePayload(trimmed, maxBytes)
			if payload.fatalErr != nil {
				if b, err := json.Marshal(payload.fatalErr); err == nil {
					_ = writeFrame(b)
				}
				continue
			}

			if payload.isBatch {
				reqWG.Add(1)
				go func(items []decodedItem) {
					defer reqWG.Done()
					responses := executeServerBatch(sessionCtx, sess, items, nil)
					if len(responses) > 0 {
						if b, err := json.Marshal(responses); err == nil {
							_ = writeFrame(b)
						}
					}
				}(payload.items)
				continue
			}

			item := payload.items[0]
			switch item.kind {
			case kindInvalid:
				if item.errRsp != nil {
					if b, err := json.Marshal(item.errRsp); err == nil {
						_ = writeFrame(b)
					}
				}
			case kindNotification:
				sess.handleNotification(item.notif)
			case kindResponse:
				sess.deliverResponse(item.resp)
			case kindRequest:
				reqWG.Add(1)
				go func(r *Request) {
					defer reqWG.Done()
					resp, cancelled := sess.handleRequest(sessionCtx, r, nil)
					if cancelled || resp == nil {
						return
					}
					if b, err := json.Marshal(resp); err == nil {
						_ = writeFrame(b)
					}
				}(item.req)
			}
		}
	}
}

func readLoop(in io.Reader, maxBytes int, out chan<- lineReadResult, stop <-chan struct{}) {
	defer close(out)
	br := bufio.NewReaderSize(in, 32*1024)
	for {
		line, err := readBoundedLine(br, maxBytes)
		if err != nil {
			if errors.Is(err, ErrMessageTooLarge) {
				select {
				case out <- lineReadResult{err: err}:
					continue
				case <-stop:
					return
				}
			}
			select {
			case out <- lineReadResult{err: err}:
			case <-stop:
			}
			return
		}
		select {
		case out <- lineReadResult{line: line}:
		case <-stop:
			return
		}
	}
}

func executeServerBatch(ctx context.Context, sess *serverSession, items []decodedItem, auth *AuthInfo) []*Response {
	maxBatch := DefaultMaxBatchSize
	maxConc := DefaultMaxConcurrentBatchCalls
	if sess != nil && sess.server != nil {
		maxBatch = sess.server.MaxBatchSize()
		maxConc = sess.server.MaxConcurrentBatchCalls()
	}
	if len(items) > maxBatch {
		return []*Response{
			NewErrorResponse(NullID(), NewError(CodeInvalidRequest, fmt.Sprintf("mcp: json-rpc batch size %d exceeds maximum %d", len(items), maxBatch))),
		}
	}

	type slot struct {
		resp *Response
	}
	slots := make([]slot, len(items))
	reqCount := 0
	for _, item := range items {
		if item.kind == kindRequest {
			reqCount++
		}
	}

	// Fast serial path when batch contains at most 1 request or concurrency limit is 1.
	if reqCount <= 1 || maxConc <= 1 {
		for i, item := range items {
			switch item.kind {
			case kindInvalid:
				slots[i].resp = item.errRsp
			case kindNotification:
				sess.handleNotification(item.notif)
			case kindResponse:
				sess.deliverResponse(item.resp)
			case kindRequest:
				resp, cancelled := sess.handleRequest(ctx, item.req, auth)
				if !cancelled && resp != nil {
					slots[i].resp = resp
				}
			}
		}
	} else {
		limit := maxConc
		if reqCount < limit {
			limit = reqCount
		}
		sem := make(chan struct{}, limit)
		var wg sync.WaitGroup

		for i, item := range items {
			switch item.kind {
			case kindInvalid:
				slots[i].resp = item.errRsp
			case kindNotification:
				sess.handleNotification(item.notif)
			case kindResponse:
				sess.deliverResponse(item.resp)
			case kindRequest:
				select {
				case sem <- struct{}{}:
				case <-ctx.Done():
					slots[i].resp = NewErrorResponse(item.req.ID, NewError(CodeInternalError, ctx.Err().Error()))
					continue
				}
				wg.Add(1)
				go func(idx int, r *Request) {
					defer func() {
						<-sem
						wg.Done()
					}()
					resp, cancelled := sess.handleRequest(ctx, r, auth)
					if !cancelled && resp != nil {
						slots[idx].resp = resp
					}
				}(i, item.req)
			}
		}
		wg.Wait()
	}

	responses := make([]*Response, 0, len(items))
	for _, s := range slots {
		if s.resp != nil {
			responses = append(responses, s.resp)
		}
	}
	return responses
}

type ioClientTransport struct {
	in       io.Reader
	out      io.Writer
	maxBytes int
	client   *Client

	writeMu   sync.Mutex
	closeOnce sync.Once
	done      chan struct{}
	readWG    sync.WaitGroup
}

// DialIO connects an MCP Client over a newline-delimited JSON-RPC 2.0 stream
// (`in` and `out`) and completes the MCP `initialize` -> `notifications/initialized`
// handshake unless ClientConfig.SkipHandshake is set.
func DialIO(ctx context.Context, in io.Reader, out io.Writer, cfg ...ClientConfig) (*Client, error) {
	if in == nil || out == nil {
		return nil, errors.New("mcp: DialIO requires non-nil reader and writer")
	}
	var ccfg ClientConfig
	if len(cfg) > 0 {
		ccfg = cfg[0]
	}
	maxBytes := ccfg.MaxMessageBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxMessageBytes
	}

	tr := &ioClientTransport{
		in:       in,
		out:      out,
		maxBytes: maxBytes,
		done:     make(chan struct{}),
	}
	client := newClient(ccfg, tr)
	tr.client = client
	tr.startReader()

	if !ccfg.SkipHandshake {
		if _, err := client.Handshake(ctx); err != nil {
			_ = client.Close()
			return nil, err
		}
	}
	return client, nil
}

func (t *ioClientTransport) startReader() {
	_, isMemPipe := t.in.(*MemoryPipe)
	if isMemPipe {
		t.readWG.Add(1)
	}
	go func() {
		if isMemPipe {
			defer t.readWG.Done()
		}
		br := bufio.NewReaderSize(t.in, 32*1024)
		for {
			line, err := readBoundedLine(br, t.maxBytes)
			if err != nil {
				if errors.Is(err, ErrMessageTooLarge) {
					continue
				}
				t.signalClosed()
				return
			}
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) == 0 {
				continue
			}
			payload := decodePayload(trimmed, t.maxBytes)
			if payload.fatalErr != nil {
				continue
			}
			for _, item := range payload.items {
				t.client.handleIncomingItem(item)
			}
		}
	}()
}

func (t *ioClientTransport) writeJSON(v any) error {
	select {
	case <-t.done:
		return ErrSessionClosed
	default:
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(raw) > t.maxBytes {
		return ErrMessageTooLarge
	}
	frame := make([]byte, len(raw)+1)
	copy(frame, raw)
	frame[len(raw)] = '\n'

	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	_, err = t.out.Write(frame)
	return err
}

func (t *ioClientTransport) RoundTrip(ctx context.Context, req *Request) (*Response, error) {
	respCh, cleanup := t.client.registerPending(req.ID)
	defer cleanup()

	if err := t.writeJSON(req); err != nil {
		return nil, err
	}

	select {
	case resp := <-respCh:
		return resp, nil
	case <-ctx.Done():
		// Propagate real MCP cancellation notification over the wire.
		if notif, err := NewNotification(NotificationCancelled, CancelledNotification{
			RequestID: req.ID,
			Reason:    ctx.Err().Error(),
		}); err == nil {
			_ = t.writeJSON(notif)
		}
		return nil, ctx.Err()
	case <-t.done:
		return nil, fmt.Errorf("%w: connection closed while awaiting response", ErrSessionClosed)
	}
}

func (t *ioClientTransport) SendNotification(_ context.Context, notif *Notification) error {
	return t.writeJSON(notif)
}

func (t *ioClientTransport) SendResponse(_ context.Context, resp *Response) error {
	return t.writeJSON(resp)
}

func (t *ioClientTransport) SessionID() string {
	return ""
}

func (t *ioClientTransport) signalClosed() {
	t.closeOnce.Do(func() {
		close(t.done)
		if mp, ok := t.in.(*MemoryPipe); ok {
			_ = mp.Close()
		}
		if mp, ok := t.out.(*MemoryPipe); ok && any(t.out) != any(t.in) {
			_ = mp.Close()
		}
	})
}

func (t *ioClientTransport) Close() error {
	t.signalClosed()
	t.readWG.Wait()
	return nil
}
