package mcp

import (
	"context"
	"errors"
	"io"
	"sync"
)

const defaultMemoryPipeCapacity = 1 << 20 // 1 MiB buffered per direction

type simplexBuffer struct {
	mu        sync.Mutex
	cond      *sync.Cond
	buf       []byte
	cap       int
	writeShut bool // writer closed: readers drain remaining bytes then observe io.EOF
	readShut  bool // reader closed: writers immediately observe io.ErrClosedPipe
}

func newSimplexBuffer(capacity int) *simplexBuffer {
	if capacity <= 0 {
		capacity = defaultMemoryPipeCapacity
	}
	sb := &simplexBuffer{
		cap: capacity,
	}
	sb.cond = sync.NewCond(&sb.mu)
	return sb
}

func (sb *simplexBuffer) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	sb.mu.Lock()
	defer sb.mu.Unlock()

	for len(sb.buf) == 0 && !sb.writeShut && !sb.readShut {
		sb.cond.Wait()
	}
	if sb.readShut {
		return 0, io.EOF
	}
	if len(sb.buf) == 0 && sb.writeShut {
		return 0, io.EOF
	}
	n := copy(p, sb.buf)
	if n == len(sb.buf) {
		sb.buf = sb.buf[:0]
	} else {
		copy(sb.buf, sb.buf[n:])
		sb.buf = sb.buf[:len(sb.buf)-n]
	}
	sb.cond.Broadcast()
	return n, nil
}

func (sb *simplexBuffer) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	sb.mu.Lock()
	defer sb.mu.Unlock()

	written := 0
	for written < len(p) {
		for len(sb.buf) >= sb.cap && !sb.writeShut && !sb.readShut {
			sb.cond.Wait()
		}
		if sb.writeShut || sb.readShut {
			return written, io.ErrClosedPipe
		}
		avail := sb.cap - len(sb.buf)
		chunk := len(p) - written
		if chunk > avail {
			chunk = avail
		}
		sb.buf = append(sb.buf, p[written:written+chunk]...)
		written += chunk
		sb.cond.Broadcast()
	}
	return written, nil
}

func (sb *simplexBuffer) closeWriter() {
	sb.mu.Lock()
	sb.writeShut = true
	sb.cond.Broadcast()
	sb.mu.Unlock()
}

func (sb *simplexBuffer) closeReader() {
	sb.mu.Lock()
	sb.readShut = true
	sb.buf = nil
	sb.cond.Broadcast()
	sb.mu.Unlock()
}

// MemoryPipe is one endpoint of an in-memory full-duplex stream created by NewMemoryPipePair.
// It implements io.ReadWriteCloser with zero OS sockets and deterministic wakeup on Close.
type MemoryPipe struct {
	rx *simplexBuffer
	tx *simplexBuffer
}

// NewMemoryPipePair creates a connected full-duplex in-memory pipe pair `(clientEnd, serverEnd)`
// suitable for ServeIO/DialIO unit testing and in-process agent tool composition.
func NewMemoryPipePair() (*MemoryPipe, *MemoryPipe) {
	cToS := newSimplexBuffer(defaultMemoryPipeCapacity)
	sToC := newSimplexBuffer(defaultMemoryPipeCapacity)
	clientEnd := &MemoryPipe{rx: sToC, tx: cToS}
	serverEnd := &MemoryPipe{rx: cToS, tx: sToC}
	return clientEnd, serverEnd
}

// Read reads bytes sent by the opposite endpoint.
func (mp *MemoryPipe) Read(p []byte) (int, error) {
	return mp.rx.Read(p)
}

// Write writes bytes to the opposite endpoint.
func (mp *MemoryPipe) Write(p []byte) (int, error) {
	return mp.tx.Write(p)
}

// Close closes both read and write directions of this endpoint, waking any blocked
// Read or Write calls on either side immediately.
func (mp *MemoryPipe) Close() error {
	mp.tx.closeWriter()
	mp.rx.closeReader()
	return nil
}

// ConnectMemory connects a new MCP Client directly to srv over an in-memory duplex pipe pair
// and returns the initialized Client alongside an idempotent cleanup function that drains the
// server loop without leaking goroutines.
func ConnectMemory(ctx context.Context, srv *Server, cfg ...ClientConfig) (*Client, func() error, error) {
	if srv == nil {
		return nil, nil, errors.New("mcp: server must not be nil")
	}
	clientPipe, serverPipe := NewMemoryPipePair()
	serveCtx, serveCancel := context.WithCancel(context.Background())

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = srv.ServeIO(serveCtx, serverPipe, serverPipe)
	}()

	client, err := DialIO(ctx, clientPipe, clientPipe, cfg...)
	if err != nil {
		_ = clientPipe.Close()
		_ = serverPipe.Close()
		serveCancel()
		wg.Wait()
		return nil, nil, err
	}

	var once sync.Once
	cleanup := func() error {
		var closeErr error
		once.Do(func() {
			closeErr = client.Close()
			_ = clientPipe.Close()
			_ = serverPipe.Close()
			serveCancel()
			wg.Wait()
		})
		return closeErr
	}
	return client, cleanup, nil
}
