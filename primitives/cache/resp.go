package cache

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultRESPMaxIdleConns = 16
	defaultRESPMaxBulkBytes = 64 << 20 // 64 MiB hostile-frame OOM guard
)

type pooledRESPConn struct {
	conn net.Conn
	br   *bufio.Reader
	bw   *bufio.Writer
}

// RESPClient is a zero-dependency pooled TCP client for Redis/Valkey-compatible servers
// speaking the RESP2 wire protocol.
type RESPClient struct {
	addr         string
	password     string
	timeout      time.Duration
	maxIdle      int
	maxBulkBytes int

	mu     sync.Mutex
	idle   []*pooledRESPConn
	closed bool
}

// NewRESPClient creates a pooled RESPClient targeting addr (e.g. "127.0.0.1:6379").
func NewRESPClient(addr, password string, timeout time.Duration) *RESPClient {
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	return &RESPClient{
		addr:         addr,
		password:     password,
		timeout:      timeout,
		maxIdle:      defaultRESPMaxIdleConns,
		maxBulkBytes: defaultRESPMaxBulkBytes,
	}
}

// Close closes all pooled idle TCP connections.
func (rc *RESPClient) Close() error {
	rc.mu.Lock()
	if rc.closed {
		rc.mu.Unlock()
		return nil
	}
	rc.closed = true
	conns := rc.idle
	rc.idle = nil
	rc.mu.Unlock()
	for _, pc := range conns {
		_ = pc.conn.Close()
	}
	return nil
}

func (rc *RESPClient) acquire(ctx context.Context) (*pooledRESPConn, bool, error) {
	rc.mu.Lock()
	if rc.closed {
		rc.mu.Unlock()
		return nil, false, ErrClosed
	}
	n := len(rc.idle)
	if n > 0 {
		pc := rc.idle[n-1]
		rc.idle[n-1] = nil
		rc.idle = rc.idle[:n-1]
		rc.mu.Unlock()
		rc.applyDeadline(ctx, pc.conn)
		return pc, true, nil
	}
	rc.mu.Unlock()

	d := net.Dialer{Timeout: rc.timeout}
	conn, err := d.DialContext(ctx, "tcp", rc.addr)
	if err != nil {
		return nil, false, err
	}
	rc.applyDeadline(ctx, conn)
	pc := &pooledRESPConn{
		conn: conn,
		br:   bufio.NewReaderSize(conn, 8192),
		bw:   bufio.NewWriterSize(conn, 4096),
	}
	if rc.password != "" {
		if err := writeRESPBuffered(pc.bw, "AUTH", rc.password); err != nil {
			_ = conn.Close()
			return nil, false, err
		}
		if _, _, err := readRESPValue(pc.br, rc.maxBulkBytes); err != nil {
			_ = conn.Close()
			return nil, false, err
		}
	}
	return pc, false, nil
}

func (rc *RESPClient) applyDeadline(ctx context.Context, conn net.Conn) {
	deadline := time.Now().Add(rc.timeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = conn.SetDeadline(deadline)
}

func (rc *RESPClient) release(pc *pooledRESPConn, broken bool) {
	if pc == nil {
		return
	}
	if broken {
		_ = pc.conn.Close()
		return
	}
	_ = pc.conn.SetDeadline(time.Time{})
	rc.mu.Lock()
	if rc.closed || len(rc.idle) >= rc.maxIdle {
		rc.mu.Unlock()
		_ = pc.conn.Close()
		return
	}
	rc.idle = append(rc.idle, pc)
	rc.mu.Unlock()
}

func writeRESPBuffered(bw *bufio.Writer, args ...string) error {
	var scratch [32]byte
	_ = bw.WriteByte('*')
	_, _ = bw.Write(strconv.AppendInt(scratch[:0], int64(len(args)), 10))
	_, _ = bw.WriteString("\r\n")
	for _, arg := range args {
		_ = bw.WriteByte('$')
		_, _ = bw.Write(strconv.AppendInt(scratch[:0], int64(len(arg)), 10))
		_, _ = bw.WriteString("\r\n")
		_, _ = bw.WriteString(arg)
		_, _ = bw.WriteString("\r\n")
	}
	return bw.Flush()
}

func readRESPValue(r *bufio.Reader, maxBulk int) (string, bool, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return "", false, err
	}
	line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
	if len(line) == 0 {
		return "", false, errors.New("cache: empty RESP response line")
	}
	prefix := line[0]
	body := line[1:]
	switch prefix {
	case '+':
		return body, true, nil
	case '-':
		return "", false, fmt.Errorf("cache: RESP error: %s", body)
	case ':':
		return body, true, nil
	case '$':
		n, err := strconv.Atoi(body)
		if err != nil {
			return "", false, fmt.Errorf("cache: invalid RESP bulk length %q", body)
		}
		if n < 0 {
			return "", false, nil
		}
		if maxBulk > 0 && n > maxBulk {
			return "", false, fmt.Errorf("%w: RESP bulk frame %d exceeds limit %d", ErrEntryTooLarge, n, maxBulk)
		}
		buf := make([]byte, n+2)
		if _, err := io.ReadFull(r, buf); err != nil {
			return "", false, err
		}
		return string(buf[:n]), true, nil
	default:
		return "", false, fmt.Errorf("cache: unsupported RESP prefix %q", prefix)
	}
}

func (rc *RESPClient) doStrings(ctx context.Context, idempotent bool, args ...string) (string, bool, error) {
	for attempt := 0; attempt < 2; attempt++ {
		pc, reused, err := rc.acquire(ctx)
		if err != nil {
			return "", false, err
		}
		if werr := writeRESPBuffered(pc.bw, args...); werr != nil {
			rc.release(pc, true)
			if reused && attempt == 0 {
				continue
			}
			return "", false, werr
		}
		val, found, rerr := readRESPValue(pc.br, rc.maxBulkBytes)
		if rerr != nil {
			isRESPErr := strings.HasPrefix(rerr.Error(), "cache: RESP error:")
			rc.release(pc, !isRESPErr)
			if !isRESPErr && reused && idempotent && attempt == 0 {
				continue
			}
			return "", false, rerr
		}
		rc.release(pc, false)
		return val, found, nil
	}
	return "", false, errors.New("cache: RESP retry limit reached")
}

// Ping sends a RESP PING command to verify server connectivity.
func (rc *RESPClient) Ping(ctx context.Context) error {
	_, _, err := rc.doStrings(ctx, true, "PING")
	return err
}

// Get retrieves key from the remote RESP server.
func (rc *RESPClient) Get(ctx context.Context, key string) (string, bool, error) {
	return rc.doStrings(ctx, true, "GET", key)
}

// PTTL returns the remaining TTL of key on the remote RESP server (-2s missing, -1s persistent).
func (rc *RESPClient) PTTL(ctx context.Context, key string) (time.Duration, error) {
	val, _, err := rc.doStrings(ctx, true, "PTTL", key)
	if err != nil {
		return 0, err
	}
	ms, err := strconv.ParseInt(val, 10, 64)
	if err != nil {
		return 0, err
	}
	if ms == -2 {
		return -2 * time.Second, nil
	}
	if ms == -1 {
		return -1 * time.Second, nil
	}
	return time.Duration(ms) * time.Millisecond, nil
}

// Set stores key and value on the remote RESP server with optional TTL.
func (rc *RESPClient) Set(ctx context.Context, key, value string, ttl time.Duration) error {
	if ttl > 0 {
		ms := ttl.Milliseconds()
		if ms < 1 {
			ms = 1
		}
		_, _, err := rc.doStrings(ctx, true, "SET", key, value, "PX", strconv.FormatInt(ms, 10))
		return err
	}
	_, _, err := rc.doStrings(ctx, true, "SET", key, value)
	return err
}

// Del removes one or more keys from the remote RESP server.
func (rc *RESPClient) Del(ctx context.Context, keys ...string) (int, error) {
	if len(keys) == 0 {
		return 0, nil
	}
	args := make([]string, 0, 1+len(keys))
	args = append(args, "DEL")
	args = append(args, keys...)
	val, _, err := rc.doStrings(ctx, true, args...)
	if err != nil {
		return 0, err
	}
	n, _ := strconv.Atoi(val)
	return n, nil
}

type respEntry struct {
	val       string
	expiresAt time.Time
	hasExpiry bool
}

// TestRESPServer is an in-process TCP RESP2 server fixture for deterministic verification
// of distributed caching over real TCP sockets without external dependencies.
type TestRESPServer struct {
	ln    net.Listener
	mu    sync.RWMutex
	items map[string]respEntry
	wg    sync.WaitGroup

	connsMu sync.Mutex
	conns   map[net.Conn]struct{}
}

// NewTestRESPServer starts a local TCP RESP2 server on 127.0.0.1:0.
func NewTestRESPServer() (*TestRESPServer, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	s := &TestRESPServer{
		ln:    ln,
		items: make(map[string]respEntry),
		conns: make(map[net.Conn]struct{}),
	}
	s.wg.Add(1)
	go s.acceptLoop()
	return s, nil
}

// Addr returns the "host:port" address of the TestRESPServer.
func (s *TestRESPServer) Addr() string {
	return s.ln.Addr().String()
}

// Close stops the server, closes active client sockets, and waits for handlers to finish.
func (s *TestRESPServer) Close() error {
	err := s.ln.Close()
	s.connsMu.Lock()
	for c := range s.conns {
		_ = c.Close()
	}
	s.connsMu.Unlock()
	s.wg.Wait()
	return err
}

func (s *TestRESPServer) acceptLoop() {
	defer s.wg.Done()
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.connsMu.Lock()
		s.conns[conn] = struct{}{}
		s.connsMu.Unlock()
		s.wg.Add(1)
		go func(c net.Conn) {
			defer s.wg.Done()
			defer func() {
				s.connsMu.Lock()
				delete(s.conns, c)
				s.connsMu.Unlock()
				_ = c.Close()
			}()
			s.handleConn(c)
		}(conn)
	}
}

func (s *TestRESPServer) handleConn(conn net.Conn) {
	r := bufio.NewReader(conn)
	for {
		args, err := readRESPArray(r)
		if err != nil {
			return
		}
		if len(args) == 0 {
			continue
		}
		cmd := strings.ToUpper(args[0])
		switch cmd {
		case "PING":
			_, _ = io.WriteString(conn, "+PONG\r\n")
		case "AUTH":
			_, _ = io.WriteString(conn, "+OK\r\n")
		case "GET":
			if len(args) < 2 {
				_, _ = io.WriteString(conn, "-ERR wrong number of arguments for GET\r\n")
				continue
			}
			key := args[1]
			now := time.Now()
			s.mu.RLock()
			ent, ok := s.items[key]
			s.mu.RUnlock()
			if !ok || (ent.hasExpiry && !now.Before(ent.expiresAt)) {
				_, _ = io.WriteString(conn, "$-1\r\n")
				continue
			}
			_, _ = fmt.Fprintf(conn, "$%d\r\n%s\r\n", len(ent.val), ent.val)
		case "PTTL":
			if len(args) < 2 {
				_, _ = io.WriteString(conn, "-ERR wrong number of arguments for PTTL\r\n")
				continue
			}
			key := args[1]
			now := time.Now()
			s.mu.RLock()
			ent, ok := s.items[key]
			s.mu.RUnlock()
			if !ok || (ent.hasExpiry && !now.Before(ent.expiresAt)) {
				_, _ = io.WriteString(conn, ":-2\r\n")
				continue
			}
			if !ent.hasExpiry {
				_, _ = io.WriteString(conn, ":-1\r\n")
				continue
			}
			ms := ent.expiresAt.Sub(now).Milliseconds()
			if ms < 1 {
				ms = 1
			}
			_, _ = fmt.Fprintf(conn, ":%d\r\n", ms)
		case "SET":
			if len(args) < 3 {
				_, _ = io.WriteString(conn, "-ERR wrong number of arguments for SET\r\n")
				continue
			}
			key, val := args[1], args[2]
			ent := respEntry{val: val}
			if len(args) >= 5 && strings.ToUpper(args[3]) == "PX" {
				if ms, err := strconv.ParseInt(args[4], 10, 64); err == nil && ms > 0 {
					ent.hasExpiry = true
					ent.expiresAt = time.Now().Add(time.Duration(ms) * time.Millisecond)
				}
			}
			s.mu.Lock()
			s.items[key] = ent
			s.mu.Unlock()
			_, _ = io.WriteString(conn, "+OK\r\n")
		case "DEL":
			removed := 0
			s.mu.Lock()
			for _, k := range args[1:] {
				if _, exists := s.items[k]; exists {
					delete(s.items, k)
					removed++
				}
			}
			s.mu.Unlock()
			_, _ = fmt.Fprintf(conn, ":%d\r\n", removed)
		default:
			_, _ = io.WriteString(conn, "-ERR unknown command\r\n")
		}
	}
}

func readRESPArray(r *bufio.Reader) ([]string, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return nil, err
	}
	line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
	if len(line) == 0 || line[0] != '*' {
		return nil, errors.New("expected RESP array")
	}
	count, err := strconv.Atoi(line[1:])
	if err != nil || count < 0 || count > 65536 {
		return nil, errors.New("invalid RESP array count")
	}
	out := make([]string, 0, count)
	for i := 0; i < count; i++ {
		val, _, err := readRESPValue(r, defaultRESPMaxBulkBytes)
		if err != nil {
			return nil, err
		}
		out = append(out, val)
	}
	return out, nil
}
