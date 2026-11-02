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

// RESPClient is a zero-dependency TCP client for Redis/Valkey-compatible servers
// speaking the RESP2 wire protocol.
type RESPClient struct {
	addr     string
	password string
	timeout  time.Duration
}

// NewRESPClient creates a RESPClient targeting addr (e.g. "127.0.0.1:6379").
func NewRESPClient(addr, password string, timeout time.Duration) *RESPClient {
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	return &RESPClient{
		addr:     addr,
		password: password,
		timeout:  timeout,
	}
}

func (rc *RESPClient) dial(ctx context.Context) (net.Conn, *bufio.Reader, error) {
	d := net.Dialer{Timeout: rc.timeout}
	conn, err := d.DialContext(ctx, "tcp", rc.addr)
	if err != nil {
		return nil, nil, err
	}
	deadline := time.Now().Add(rc.timeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = conn.SetDeadline(deadline)
	br := bufio.NewReader(conn)
	if rc.password != "" {
		if err := writeRESPCommand(conn, "AUTH", rc.password); err != nil {
			_ = conn.Close()
			return nil, nil, err
		}
		if _, _, err := readRESPValue(br); err != nil {
			_ = conn.Close()
			return nil, nil, err
		}
	}
	return conn, br, nil
}

func writeRESPCommand(w io.Writer, args ...string) error {
	var sb strings.Builder
	sb.WriteString("*")
	sb.WriteString(strconv.Itoa(len(args)))
	sb.WriteString("\r\n")
	for _, arg := range args {
		sb.WriteString("$")
		sb.WriteString(strconv.Itoa(len(arg)))
		sb.WriteString("\r\n")
		sb.WriteString(arg)
		sb.WriteString("\r\n")
	}
	_, err := io.WriteString(w, sb.String())
	return err
}

func readRESPValue(r *bufio.Reader) (string, bool, error) {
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
		buf := make([]byte, n+2)
		if _, err := io.ReadFull(r, buf); err != nil {
			return "", false, err
		}
		return string(buf[:n]), true, nil
	default:
		return "", false, fmt.Errorf("cache: unsupported RESP prefix %q", prefix)
	}
}

// Ping sends a RESP PING command to verify server connectivity.
func (rc *RESPClient) Ping(ctx context.Context) error {
	conn, br, err := rc.dial(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := writeRESPCommand(conn, "PING"); err != nil {
		return err
	}
	_, _, err = readRESPValue(br)
	return err
}

// Get retrieves key from the remote RESP server.
func (rc *RESPClient) Get(ctx context.Context, key string) (string, bool, error) {
	conn, br, err := rc.dial(ctx)
	if err != nil {
		return "", false, err
	}
	defer conn.Close()
	if err := writeRESPCommand(conn, "GET", key); err != nil {
		return "", false, err
	}
	return readRESPValue(br)
}

// Set stores key and value on the remote RESP server with optional TTL.
func (rc *RESPClient) Set(ctx context.Context, key, value string, ttl time.Duration) error {
	conn, br, err := rc.dial(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	var errWrite error
	if ttl > 0 {
		ms := ttl.Milliseconds()
		if ms < 1 {
			ms = 1
		}
		errWrite = writeRESPCommand(conn, "SET", key, value, "PX", strconv.FormatInt(ms, 10))
	} else {
		errWrite = writeRESPCommand(conn, "SET", key, value)
	}
	if errWrite != nil {
		return errWrite
	}
	_, _, err = readRESPValue(br)
	return err
}

// Del removes one or more keys from the remote RESP server.
func (rc *RESPClient) Del(ctx context.Context, keys ...string) (int, error) {
	if len(keys) == 0 {
		return 0, nil
	}
	conn, br, err := rc.dial(ctx)
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	args := append([]string{"DEL"}, keys...)
	if err := writeRESPCommand(conn, args...); err != nil {
		return 0, err
	}
	val, _, err := readRESPValue(br)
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
	}
	s.wg.Add(1)
	go s.acceptLoop()
	return s, nil
}

// Addr returns the "host:port" address of the TestRESPServer.
func (s *TestRESPServer) Addr() string {
	return s.ln.Addr().String()
}

// Close stops the server and waits for active client handlers to finish.
func (s *TestRESPServer) Close() error {
	err := s.ln.Close()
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
		s.wg.Add(1)
		go func(c net.Conn) {
			defer s.wg.Done()
			defer c.Close()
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
			_, _ = fmt.Fprintf(conn, "-ERR unknown command %s\r\n", cmd)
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
	if err != nil || count < 0 || count > 1024 {
		return nil, errors.New("invalid RESP array count")
	}
	args := make([]string, 0, count)
	for i := 0; i < count; i++ {
		val, _, err := readRESPValue(r)
		if err != nil {
			return nil, err
		}
		args = append(args, val)
	}
	return args, nil
}
