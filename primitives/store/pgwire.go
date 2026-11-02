package store

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"database/sql"
	"database/sql/driver"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

func init() {
	sql.Register("rawgo-postgres", &PostgresDriver{})
}

// PostgresDriver implements database/sql/driver.Driver over the PostgreSQL v3.0 wire protocol
// using 100% Go standard library packages (net, crypto/tls, crypto/hmac, crypto/sha256, encoding/binary).
type PostgresDriver struct{}

type pgDSN struct {
	Host     string
	Port     string
	User     string
	Password string
	Database string
	SSLMode  string
	Timeout  time.Duration
}

func parsePGDSN(dsn string) (*pgDSN, error) {
	cfg := &pgDSN{
		Host:     "127.0.0.1",
		Port:     "5432",
		User:     "postgres",
		Database: "postgres",
		SSLMode:  "disable",
		Timeout:  5 * time.Second,
	}
	dsn = strings.TrimSpace(dsn)
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		u, err := url.Parse(dsn)
		if err != nil {
			return nil, fmt.Errorf("store/pgwire: invalid DSN URL: %w", err)
		}
		if u.Hostname() != "" {
			cfg.Host = u.Hostname()
		}
		if u.Port() != "" {
			cfg.Port = u.Port()
		}
		if u.User != nil {
			if u.User.Username() != "" {
				cfg.User = u.User.Username()
			}
			if pw, ok := u.User.Password(); ok {
				cfg.Password = pw
			}
		}
		dbName := strings.TrimPrefix(u.Path, "/")
		if dbName != "" {
			cfg.Database = dbName
		}
		q := u.Query()
		if sslMode := q.Get("sslmode"); sslMode != "" {
			cfg.SSLMode = sslMode
		}
		if to := q.Get("connect_timeout"); to != "" {
			if sec, err := strconv.Atoi(to); err == nil && sec > 0 {
				cfg.Timeout = time.Duration(sec) * time.Second
			}
		}
		return cfg, nil
	}

	// Key=value format: "host=127.0.0.1 port=5432 user=postgres password=secret dbname=app sslmode=disable"
	parts := strings.Fields(dsn)
	for _, part := range parts {
		kv := strings.SplitN(part, "=", 2)
		if len(kv) != 2 {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(kv[0]))
		v := strings.Trim(strings.TrimSpace(kv[1]), "'\"")
		switch k {
		case "host":
			cfg.Host = v
		case "port":
			cfg.Port = v
		case "user":
			cfg.User = v
		case "password":
			cfg.Password = v
		case "dbname", "database":
			cfg.Database = v
		case "sslmode":
			cfg.SSLMode = v
		case "connect_timeout":
			if sec, err := strconv.Atoi(v); err == nil && sec > 0 {
				cfg.Timeout = time.Duration(sec) * time.Second
			}
		}
	}
	return cfg, nil
}

// Open connects to a PostgreSQL v3.0 server at the given DSN.
func (d *PostgresDriver) Open(name string) (driver.Conn, error) {
	cfg, err := parsePGDSN(name)
	if err != nil {
		return nil, err
	}
	addr := net.JoinHostPort(cfg.Host, cfg.Port)
	rawConn, err := net.DialTimeout("tcp", addr, cfg.Timeout)
	if err != nil {
		return nil, fmt.Errorf("store/pgwire: dial %s failed: %w", addr, err)
	}
	conn := &pgConn{
		conn: rawConn,
		cfg:  cfg,
	}
	if err := conn.handshake(); err != nil {
		_ = rawConn.Close()
		return nil, err
	}
	return conn, nil
}

type pgConn struct {
	mu     sync.Mutex
	conn   net.Conn
	cfg    *pgDSN
	closed bool
}

func (c *pgConn) handshake() error {
	// Optional SSLRequest (code 80877103)
	if c.cfg.SSLMode == "require" || c.cfg.SSLMode == "verify-full" || c.cfg.SSLMode == "verify-ca" {
		var sslReq [8]byte
		binary.BigEndian.PutUint32(sslReq[0:4], 8)
		binary.BigEndian.PutUint32(sslReq[4:8], 80877103)
		if _, err := c.conn.Write(sslReq[:]); err != nil {
			return err
		}
		var resp [1]byte
		if _, err := io.ReadFull(c.conn, resp[:]); err != nil {
			return err
		}
		if resp[0] != 'S' {
			return errors.New("store/pgwire: server does not support SSL")
		}
		tlsCfg := &tls.Config{
			ServerName:         c.cfg.Host,
			InsecureSkipVerify: c.cfg.SSLMode == "require",
		}
		tlsConn := tls.Client(c.conn, tlsCfg)
		if err := tlsConn.Handshake(); err != nil {
			return fmt.Errorf("store/pgwire: TLS handshake failed: %w", err)
		}
		c.conn = tlsConn
	}

	// Send StartupMessage (protocol 3.0 = 196608)
	var payload bytes.Buffer
	var proto [4]byte
	binary.BigEndian.PutUint32(proto[:], 196608)
	payload.Write(proto[:])
	writeCString(&payload, "user")
	writeCString(&payload, c.cfg.User)
	writeCString(&payload, "database")
	writeCString(&payload, c.cfg.Database)
	writeCString(&payload, "client_encoding")
	writeCString(&payload, "UTF8")
	payload.WriteByte(0)

	if err := c.writeStartupPacket(payload.Bytes()); err != nil {
		return err
	}

	// Process authentication & startup loop until ReadyForQuery ('Z')
	for {
		typ, body, err := c.readMessage()
		if err != nil {
			return err
		}
		switch typ {
		case 'R': // Authentication request
			if len(body) < 4 {
				return errors.New("store/pgwire: short Authentication message")
			}
			authType := binary.BigEndian.Uint32(body[:4])
			switch authType {
			case 0:
				// AuthenticationOk
			case 3:
				// AuthenticationCleartextPassword
				var pwBuf bytes.Buffer
				writeCString(&pwBuf, c.cfg.Password)
				if err := c.writeMessage('p', pwBuf.Bytes()); err != nil {
					return err
				}
			case 5:
				// AuthenticationMD5Password (4-byte salt at body[4:8])
				if len(body) < 8 {
					return errors.New("store/pgwire: short MD5 salt")
				}
				salt := body[4:8]
				digest := computePGMD5Password(c.cfg.User, c.cfg.Password, salt)
				var pwBuf bytes.Buffer
				writeCString(&pwBuf, digest)
				if err := c.writeMessage('p', pwBuf.Bytes()); err != nil {
					return err
				}
			case 10:
				// AuthenticationSASL (SCRAM-SHA-256)
				if err := c.performSCRAMSHA256(body[4:]); err != nil {
					return err
				}
			default:
				return fmt.Errorf("store/pgwire: unsupported authentication method %d", authType)
			}
		case 'S', 'K', 'N':
			// ParameterStatus, BackendKeyData, NoticeResponse: ignore during startup
		case 'E':
			return parsePGError(body)
		case 'Z':
			// ReadyForQuery
			return nil
		}
	}
}

func computePGMD5Password(user, password string, salt []byte) string {
	h1 := md5.Sum([]byte(password + user))
	hex1 := hex.EncodeToString(h1[:])
	var buf []byte
	buf = append(buf, []byte(hex1)...)
	buf = append(buf, salt...)
	h2 := md5.Sum(buf)
	return "md5" + hex.EncodeToString(h2[:])
}

func (c *pgConn) performSCRAMSHA256(mechList []byte) error {
	if !bytes.Contains(mechList, []byte("SCRAM-SHA-256")) {
		return errors.New("store/pgwire: server SASL does not offer SCRAM-SHA-256")
	}
	nonceBytes := make([]byte, 18)
	if _, err := rand.Read(nonceBytes); err != nil {
		return err
	}
	clientNonce := base64.StdEncoding.EncodeToString(nonceBytes)
	clientFirstBare := "n=,r=" + clientNonce
	clientFirstMsg := "n,," + clientFirstBare

	var saslInit bytes.Buffer
	writeCString(&saslInit, "SCRAM-SHA-256")
	var msgLen [4]byte
	binary.BigEndian.PutUint32(msgLen[:], uint32(len(clientFirstMsg)))
	saslInit.Write(msgLen[:])
	saslInit.WriteString(clientFirstMsg)
	if err := c.writeMessage('p', saslInit.Bytes()); err != nil {
		return err
	}

	// Expect AuthenticationSASLContinue (authType = 11)
	typ, body, err := c.readMessage()
	if err != nil {
		return err
	}
	if typ == 'E' {
		return parsePGError(body)
	}
	if typ != 'R' || len(body) < 4 || binary.BigEndian.Uint32(body[:4]) != 11 {
		return errors.New("store/pgwire: expected AuthenticationSASLContinue (11)")
	}
	serverFirstMsg := string(body[4:])
	var combinedNonce, saltB64 string
	var iterations int
	for _, part := range strings.Split(serverFirstMsg, ",") {
		if strings.HasPrefix(part, "r=") {
			combinedNonce = strings.TrimPrefix(part, "r=")
		} else if strings.HasPrefix(part, "s=") {
			saltB64 = strings.TrimPrefix(part, "s=")
		} else if strings.HasPrefix(part, "i=") {
			iterations, _ = strconv.Atoi(strings.TrimPrefix(part, "i="))
		}
	}
	if !strings.HasPrefix(combinedNonce, clientNonce) || saltB64 == "" || iterations <= 0 {
		return errors.New("store/pgwire: invalid server-first-message in SCRAM-SHA-256")
	}
	salt, err := base64.StdEncoding.DecodeString(saltB64)
	if err != nil {
		return err
	}

	saltedPassword := pbkdf2SHA256([]byte(c.cfg.Password), salt, iterations)
	clientKey := hmacSHA256(saltedPassword, []byte("Client Key"))
	storedKey := sha256.Sum256(clientKey)
	clientFinalWithoutProof := "c=biws,r=" + combinedNonce
	authMessage := clientFirstBare + "," + serverFirstMsg + "," + clientFinalWithoutProof
	clientSignature := hmacSHA256(storedKey[:], []byte(authMessage))
	clientProof := make([]byte, len(clientKey))
	for i := range clientKey {
		clientProof[i] = clientKey[i] ^ clientSignature[i]
	}
	clientFinalMsg := clientFinalWithoutProof + ",p=" + base64.StdEncoding.EncodeToString(clientProof)
	if err := c.writeMessage('p', []byte(clientFinalMsg)); err != nil {
		return err
	}

	// Expect AuthenticationSASLFinal (12) then AuthenticationOk (0)
	typ, body, err = c.readMessage()
	if err != nil {
		return err
	}
	if typ == 'E' {
		return parsePGError(body)
	}
	if typ != 'R' || len(body) < 4 {
		return errors.New("store/pgwire: unexpected response after SCRAM client-final")
	}
	code := binary.BigEndian.Uint32(body[:4])
	if code == 12 {
		// Verify server signature
		serverKey := hmacSHA256(saltedPassword, []byte("Server Key"))
		expectedServerSig := hmacSHA256(serverKey, []byte(authMessage))
		expectedVerifier := "v=" + base64.StdEncoding.EncodeToString(expectedServerSig)
		if string(body[4:]) != expectedVerifier {
			return errors.New("store/pgwire: SCRAM-SHA-256 server signature mismatch")
		}
		// Read next AuthenticationOk (0)
		typ2, body2, err := c.readMessage()
		if err != nil {
			return err
		}
		if typ2 == 'E' {
			return parsePGError(body2)
		}
		if typ2 != 'R' || len(body2) < 4 || binary.BigEndian.Uint32(body2[:4]) != 0 {
			return errors.New("store/pgwire: expected AuthenticationOk after SCRAM final")
		}
	} else if code != 0 {
		return fmt.Errorf("store/pgwire: unexpected auth code %d after SCRAM", code)
	}
	return nil
}

func hmacSHA256(key, data []byte) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write(data)
	return mac.Sum(nil)
}

func pbkdf2SHA256(password, salt []byte, iterations int) []byte {
	mac := hmac.New(sha256.New, password)
	mac.Write(salt)
	mac.Write([]byte{0, 0, 0, 1})
	u := mac.Sum(nil)
	out := make([]byte, len(u))
	copy(out, u)
	for i := 2; i <= iterations; i++ {
		mac.Reset()
		mac.Write(u)
		u = mac.Sum(nil)
		for j := range out {
			out[j] ^= u[j]
		}
	}
	return out
}

func writeCString(buf *bytes.Buffer, s string) {
	buf.WriteString(s)
	buf.WriteByte(0)
}

func (c *pgConn) writeStartupPacket(payload []byte) error {
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(payload)+4))
	if _, err := c.conn.Write(hdr[:]); err != nil {
		return err
	}
	_, err := c.conn.Write(payload)
	return err
}

func (c *pgConn) writeMessage(typ byte, payload []byte) error {
	var hdr [5]byte
	hdr[0] = typ
	binary.BigEndian.PutUint32(hdr[1:5], uint32(len(payload)+4))
	if _, err := c.conn.Write(hdr[:]); err != nil {
		return err
	}
	if len(payload) > 0 {
		if _, err := c.conn.Write(payload); err != nil {
			return err
		}
	}
	return nil
}

func (c *pgConn) readMessage() (byte, []byte, error) {
	var hdr [5]byte
	if _, err := io.ReadFull(c.conn, hdr[:]); err != nil {
		return 0, nil, err
	}
	typ := hdr[0]
	length := binary.BigEndian.Uint32(hdr[1:5])
	if length < 4 {
		return 0, nil, fmt.Errorf("store/pgwire: invalid message length %d", length)
	}
	body := make([]byte, length-4)
	if len(body) > 0 {
		if _, err := io.ReadFull(c.conn, body); err != nil {
			return 0, nil, err
		}
	}
	return typ, body, nil
}

func parsePGError(body []byte) error {
	var severity, code, msg string
	idx := 0
	for idx < len(body) {
		fieldType := body[idx]
		idx++
		if fieldType == 0 {
			break
		}
		end := bytes.IndexByte(body[idx:], 0)
		if end < 0 {
			break
		}
		val := string(body[idx : idx+end])
		idx += end + 1
		switch fieldType {
		case 'S':
			severity = val
		case 'C':
			code = val
		case 'M':
			msg = val
		}
	}
	if msg == "" {
		msg = "postgres error"
	}
	return fmt.Errorf("store/pgwire: %s (%s): %s", severity, code, msg)
}

func (c *pgConn) Prepare(query string) (driver.Stmt, error) {
	return &pgStmt{conn: c, query: query}, nil
}

func (c *pgConn) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	c.closed = true
	_ = c.writeMessage('X', nil)
	return c.conn.Close()
}

func (c *pgConn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}

func (c *pgConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	if _, err := c.ExecContext(ctx, "BEGIN", nil); err != nil {
		return nil, err
	}
	return &pgTx{conn: c}, nil
}

func (c *pgConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	vals := namedValuesToAny(args)
	interpolated := interpolatePGParams(query, vals)
	_, _, tag, err := c.execSimpleQueryLocked(interpolated)
	if err != nil {
		return nil, err
	}
	affected := parseCommandTagRows(tag)
	return driver.RowsAffected(affected), nil
}

func (c *pgConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	vals := namedValuesToAny(args)
	interpolated := interpolatePGParams(query, vals)
	cols, rows, _, err := c.execSimpleQueryLocked(interpolated)
	if err != nil {
		return nil, err
	}
	return &rawgoSQLRows{
		columns: cols,
		rows:    rows,
	}, nil
}

func interpolatePGParams(query string, args []any) string {
	if len(args) == 0 {
		return query
	}
	var sb strings.Builder
	autoIdx := 0
	for i := 0; i < len(query); i++ {
		ch := query[i]
		if ch == '?' && autoIdx < len(args) {
			sb.WriteString(formatPGLiteral(args[autoIdx]))
			autoIdx++
			continue
		}
		if ch == '$' && i+1 < len(query) && query[i+1] >= '1' && query[i+1] <= '9' {
			j := i + 1
			for j < len(query) && query[j] >= '0' && query[j] <= '9' {
				j++
			}
			idx, err := strconv.Atoi(query[i+1 : j])
			if err == nil && idx >= 1 && idx <= len(args) {
				sb.WriteString(formatPGLiteral(args[idx-1]))
				i = j - 1
				continue
			}
		}
		sb.WriteByte(ch)
	}
	return sb.String()
}

func formatPGLiteral(v any) string {
	if v == nil {
		return "NULL"
	}
	switch val := v.(type) {
	case int, int64, int32, float64, float32:
		return fmt.Sprint(val)
	case bool:
		if val {
			return "TRUE"
		}
		return "FALSE"
	default:
		escaped := strings.ReplaceAll(fmt.Sprint(val), "'", "''")
		return "'" + escaped + "'"
	}
}

func (c *pgConn) execSimpleQueryLocked(sqlText string) ([]string, [][]any, string, error) {
	var qBuf bytes.Buffer
	writeCString(&qBuf, sqlText)
	if err := c.writeMessage('Q', qBuf.Bytes()); err != nil {
		return nil, nil, "", err
	}

	var cols []string
	var colOIDs []uint32
	var rows [][]any
	var commandTag string
	var queryErr error

	for {
		typ, body, err := c.readMessage()
		if err != nil {
			return nil, nil, "", err
		}
		switch typ {
		case 'T': // RowDescription
			if len(body) >= 2 {
				numFields := int(binary.BigEndian.Uint16(body[0:2]))
				cols = make([]string, 0, numFields)
				colOIDs = make([]uint32, 0, numFields)
				pos := 2
				for i := 0; i < numFields && pos < len(body); i++ {
					end := bytes.IndexByte(body[pos:], 0)
					if end < 0 {
						break
					}
					colName := string(body[pos : pos+end])
					pos += end + 1
					if pos+18 > len(body) {
						break
					}
					oid := binary.BigEndian.Uint32(body[pos+6 : pos+10])
					cols = append(cols, colName)
					colOIDs = append(colOIDs, oid)
					pos += 18
				}
			}
		case 'D': // DataRow
			if len(body) >= 2 {
				numCols := int(binary.BigEndian.Uint16(body[0:2]))
				row := make([]any, numCols)
				pos := 2
				for i := 0; i < numCols && pos+4 <= len(body); i++ {
					valLen := int(int32(binary.BigEndian.Uint32(body[pos : pos+4])))
					pos += 4
					if valLen < 0 {
						row[i] = nil
						continue
					}
					if pos+valLen > len(body) {
						break
					}
					rawText := string(body[pos : pos+valLen])
					pos += valLen
					var oid uint32
					if i < len(colOIDs) {
						oid = colOIDs[i]
					}
					row[i] = decodePGTextValue(rawText, oid)
				}
				rows = append(rows, row)
			}
		case 'C': // CommandComplete
			end := bytes.IndexByte(body, 0)
			if end >= 0 {
				commandTag = string(body[:end])
			} else {
				commandTag = string(body)
			}
		case 'E': // ErrorResponse
			queryErr = parsePGError(body)
		case 'Z': // ReadyForQuery
			if queryErr != nil {
				return nil, nil, "", queryErr
			}
			return cols, rows, commandTag, nil
		}
	}
}

func decodePGTextValue(raw string, oid uint32) any {
	switch oid {
	case 16: // BOOLOID
		return raw == "t" || raw == "true" || raw == "1"
	case 20, 21, 23: // INT8OID, INT2OID, INT4OID
		if iv, err := strconv.ParseInt(raw, 10, 64); err == nil {
			return iv
		}
	case 700, 701, 1700: // FLOAT4OID, FLOAT8OID, NUMERICOID
		if fv, err := strconv.ParseFloat(raw, 64); err == nil {
			return fv
		}
	}
	return raw
}

func parseCommandTagRows(tag string) int64 {
	parts := strings.Fields(tag)
	if len(parts) == 0 {
		return 0
	}
	if n, err := strconv.ParseInt(parts[len(parts)-1], 10, 64); err == nil {
		return n
	}
	return 0
}

type pgStmt struct {
	conn  *pgConn
	query string
}

func (s *pgStmt) Close() error  { return nil }
func (s *pgStmt) NumInput() int { return -1 }

func (s *pgStmt) Exec(args []driver.Value) (driver.Result, error) {
	nv := make([]driver.NamedValue, len(args))
	for i, v := range args {
		nv[i] = driver.NamedValue{Ordinal: i + 1, Value: v}
	}
	return s.conn.ExecContext(context.Background(), s.query, nv)
}

func (s *pgStmt) Query(args []driver.Value) (driver.Rows, error) {
	nv := make([]driver.NamedValue, len(args))
	for i, v := range args {
		nv[i] = driver.NamedValue{Ordinal: i + 1, Value: v}
	}
	return s.conn.QueryContext(context.Background(), s.query, nv)
}

type pgTx struct {
	conn *pgConn
}

func (t *pgTx) Commit() error {
	_, err := t.conn.ExecContext(context.Background(), "COMMIT", nil)
	return err
}

func (t *pgTx) Rollback() error {
	_, err := t.conn.ExecContext(context.Background(), "ROLLBACK", nil)
	return err
}

// ---------------------------------------------------------------------------
// TestPGServer: In-Process PostgreSQL v3.0 Wire-Protocol Server Fixture
// Backed by store.DB's SQL Engine (Supports Trust, MD5, and SCRAM-SHA-256)
// ---------------------------------------------------------------------------

// PGAuthMode configures how TestPGServer authenticates incoming PostgreSQL v3 connections.
type PGAuthMode string

const (
	PGAuthTrust       PGAuthMode = "trust"
	PGAuthCleartext   PGAuthMode = "cleartext"
	PGAuthMD5         PGAuthMode = "md5"
	PGAuthSCRAMSHA256 PGAuthMode = "scram-sha-256"
)

// TestPGServer speaks the PostgreSQL v3.0 wire protocol over a local TCP listener
// and executes queries against a RawGo *DB instance.
type TestPGServer struct {
	db       *DB
	ln       net.Listener
	user     string
	password string
	authMode PGAuthMode
	wg       sync.WaitGroup
	closed   chan struct{}
}

// NewTestPGServer starts an in-process PostgreSQL v3.0 wire-protocol server on 127.0.0.1:0.
func NewTestPGServer(db *DB, user, password string, authMode PGAuthMode) (*TestPGServer, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	if authMode == "" {
		authMode = PGAuthSCRAMSHA256
	}
	srv := &TestPGServer{
		db:       db,
		ln:       ln,
		user:     user,
		password: password,
		authMode: authMode,
		closed:   make(chan struct{}),
	}
	srv.wg.Add(1)
	go srv.acceptLoop()
	return srv, nil
}

// Addr returns the host:port address of the PostgreSQL v3 wire server.
func (s *TestPGServer) Addr() string {
	return s.ln.Addr().String()
}

// DSN returns a connection string suitable for sql.Open("rawgo-postgres", dsn).
func (s *TestPGServer) DSN(database string) string {
	if database == "" {
		database = "rawgo"
	}
	return fmt.Sprintf("postgres://%s:%s@%s/%s?sslmode=disable",
		url.PathEscape(s.user), url.PathEscape(s.password), s.Addr(), url.PathEscape(database))
}

// Close stops accepting connections and waits for active client handlers to exit.
func (s *TestPGServer) Close() error {
	select {
	case <-s.closed:
		return nil
	default:
		close(s.closed)
	}
	err := s.ln.Close()
	s.wg.Wait()
	return err
}

func (s *TestPGServer) acceptLoop() {
	defer s.wg.Done()
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			select {
			case <-s.closed:
				return
			default:
				continue
			}
		}
		s.wg.Add(1)
		go func(c net.Conn) {
			defer s.wg.Done()
			defer c.Close()
			s.handleClient(c)
		}(conn)
	}
}

func (s *TestPGServer) handleClient(conn net.Conn) {
	// Read StartupMessage or SSLRequest
	var lenBuf [4]byte
	if _, err := io.ReadFull(conn, lenBuf[:]); err != nil {
		return
	}
	pktLen := binary.BigEndian.Uint32(lenBuf[:])
	if pktLen < 8 || pktLen > 65536 {
		return
	}
	body := make([]byte, pktLen-4)
	if _, err := io.ReadFull(conn, body); err != nil {
		return
	}
	proto := binary.BigEndian.Uint32(body[0:4])
	if proto == 80877103 {
		// SSLRequest -> decline with 'N' in plain TCP mode, then read actual StartupMessage
		_, _ = conn.Write([]byte{'N'})
		if _, err := io.ReadFull(conn, lenBuf[:]); err != nil {
			return
		}
		pktLen = binary.BigEndian.Uint32(lenBuf[:])
		body = make([]byte, pktLen-4)
		if _, err := io.ReadFull(conn, body); err != nil {
			return
		}
	}

	params := parseStartupParams(body[4:])
	clientUser := params["user"]
	if s.user != "" && clientUser != s.user {
		_ = writePGError(conn, "FATAL", "28P01", "password authentication failed for user "+clientUser)
		return
	}

	if !s.authenticateClient(conn, clientUser) {
		return
	}

	// Send ParameterStatus + ReadyForQuery
	_ = writePGParamStatus(conn, "server_version", "16.0 (RawGo-PGWire)")
	_ = writePGParamStatus(conn, "client_encoding", "UTF8")
	_ = writePGReadyForQuery(conn, 'I')

	sqlSession := &rawgoSQLConn{db: s.db}
	defer func() {
		_ = sqlSession.Close()
	}()

	for {
		var hdr [5]byte
		if _, err := io.ReadFull(conn, hdr[:]); err != nil {
			return
		}
		msgType := hdr[0]
		msgLen := binary.BigEndian.Uint32(hdr[1:5])
		if msgLen < 4 {
			return
		}
		msgBody := make([]byte, msgLen-4)
		if len(msgBody) > 0 {
			if _, err := io.ReadFull(conn, msgBody); err != nil {
				return
			}
		}

		switch msgType {
		case 'X': // Terminate
			return
		case 'Q': // Simple Query
			sqlText := strings.TrimRight(string(msgBody), "\x00")
			s.handleSimpleQuery(conn, sqlText, sqlSession)
		}
	}
}

func (s *TestPGServer) authenticateClient(conn net.Conn, clientUser string) bool {
	switch s.authMode {
	case PGAuthTrust:
		_ = writePGAuthOk(conn)
		return true
	case PGAuthCleartext:
		var req [4]byte
		binary.BigEndian.PutUint32(req[:], 3)
		_ = writePGServerMsg(conn, 'R', req[:])
		typ, body, err := readPGClientMsg(conn)
		if err != nil || typ != 'p' {
			return false
		}
		pw := strings.TrimRight(string(body), "\x00")
		if pw != s.password {
			_ = writePGError(conn, "FATAL", "28P01", "password authentication failed")
			return false
		}
		_ = writePGAuthOk(conn)
		return true
	case PGAuthMD5:
		salt := []byte{0x12, 0x34, 0x56, 0x78}
		var req [8]byte
		binary.BigEndian.PutUint32(req[0:4], 5)
		copy(req[4:8], salt)
		_ = writePGServerMsg(conn, 'R', req[:])
		typ, body, err := readPGClientMsg(conn)
		if err != nil || typ != 'p' {
			return false
		}
		got := strings.TrimRight(string(body), "\x00")
		expected := computePGMD5Password(clientUser, s.password, salt)
		if got != expected {
			_ = writePGError(conn, "FATAL", "28P01", "MD5 password authentication failed")
			return false
		}
		_ = writePGAuthOk(conn)
		return true
	default: // PGAuthSCRAMSHA256
		var saslReq bytes.Buffer
		var code [4]byte
		binary.BigEndian.PutUint32(code[:], 10)
		saslReq.Write(code[:])
		writeCString(&saslReq, "SCRAM-SHA-256")
		saslReq.WriteByte(0)
		_ = writePGServerMsg(conn, 'R', saslReq.Bytes())

		typ, body, err := readPGClientMsg(conn)
		if err != nil || typ != 'p' {
			return false
		}
		mechEnd := bytes.IndexByte(body, 0)
		if mechEnd < 0 || mechEnd+5 > len(body) {
			return false
		}
		clientFirstMsg := string(body[mechEnd+5:])
		clientFirstBare := strings.TrimPrefix(clientFirstMsg, "n,,")
		var clientNonce string
		for _, part := range strings.Split(clientFirstBare, ",") {
			if strings.HasPrefix(part, "r=") {
				clientNonce = strings.TrimPrefix(part, "r=")
			}
		}
		salt := []byte("rawgo-scram-salt")
		iterations := 4096
		combinedNonce := clientNonce + "serverNonce99"
		serverFirstMsg := fmt.Sprintf("r=%s,s=%s,i=%d",
			combinedNonce, base64.StdEncoding.EncodeToString(salt), iterations)

		var contBuf bytes.Buffer
		binary.BigEndian.PutUint32(code[:], 11)
		contBuf.Write(code[:])
		contBuf.WriteString(serverFirstMsg)
		_ = writePGServerMsg(conn, 'R', contBuf.Bytes())

		typ2, body2, err := readPGClientMsg(conn)
		if err != nil || typ2 != 'p' {
			return false
		}
		clientFinalMsg := string(body2)
		idxP := strings.LastIndex(clientFinalMsg, ",p=")
		if idxP < 0 {
			_ = writePGError(conn, "FATAL", "28P01", "malformed SCRAM client-final")
			return false
		}
		clientFinalWithoutProof := clientFinalMsg[:idxP]
		gotProofB64 := clientFinalMsg[idxP+3:]

		saltedPassword := pbkdf2SHA256([]byte(s.password), salt, iterations)
		clientKey := hmacSHA256(saltedPassword, []byte("Client Key"))
		storedKey := sha256.Sum256(clientKey)
		authMessage := clientFirstBare + "," + serverFirstMsg + "," + clientFinalWithoutProof
		clientSig := hmacSHA256(storedKey[:], []byte(authMessage))
		expectedProof := make([]byte, len(clientKey))
		for i := range clientKey {
			expectedProof[i] = clientKey[i] ^ clientSig[i]
		}
		if gotProofB64 != base64.StdEncoding.EncodeToString(expectedProof) {
			_ = writePGError(conn, "FATAL", "28P01", "SCRAM-SHA-256 authentication failed")
			return false
		}

		serverKey := hmacSHA256(saltedPassword, []byte("Server Key"))
		serverSig := hmacSHA256(serverKey, []byte(authMessage))
		serverFinal := "v=" + base64.StdEncoding.EncodeToString(serverSig)

		var finalBuf bytes.Buffer
		binary.BigEndian.PutUint32(code[:], 12)
		finalBuf.Write(code[:])
		finalBuf.WriteString(serverFinal)
		_ = writePGServerMsg(conn, 'R', finalBuf.Bytes())
		_ = writePGAuthOk(conn)
		return true
	}
}

func (s *TestPGServer) handleSimpleQuery(conn net.Conn, sqlText string, sqlSession *rawgoSQLConn) {
	trimmed := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(sqlText), ";"))
	upper := strings.ToUpper(trimmed)

	ctx := context.Background()
	isQuery := strings.HasPrefix(upper, "SELECT") || strings.HasPrefix(upper, "SHOW") || strings.Contains(upper, "RETURNING")

	var cols []string
	var rows [][]any
	var cmdTag string
	var rowsAffected int64
	var err error

	if isQuery {
		var qRes SQLQueryResult
		qRes, err = sqlSession.queryInternal(ctx, trimmed, nil)
		cols = qRes.Columns
		rows = qRes.Rows
		cmdTag = qRes.CommandTag
	} else {
		var eRes SQLExecResult
		eRes, err = sqlSession.execInternal(ctx, trimmed, nil)
		cmdTag = eRes.CommandTag
		rowsAffected = eRes.RowsAffected
	}

	txStatus := byte('I')
	if sqlSession.inTx {
		txStatus = 'T'
	}

	if err != nil {
		_ = writePGError(conn, "ERROR", "42000", err.Error())
		_ = writePGReadyForQuery(conn, txStatus)
		return
	}

	if len(cols) > 0 {
		_ = writePGRowDescription(conn, cols, rows)
		for _, row := range rows {
			_ = writePGDataRow(conn, row)
		}
		_ = writePGCommandComplete(conn, fmt.Sprintf("SELECT %d", len(rows)))
	} else {
		if cmdTag == "BEGIN" || cmdTag == "COMMIT" || cmdTag == "ROLLBACK" || strings.HasPrefix(cmdTag, "CREATE") || strings.HasPrefix(cmdTag, "ALTER") || strings.HasPrefix(cmdTag, "DROP") {
			_ = writePGCommandComplete(conn, cmdTag)
		} else {
			verb := cmdTag
			if verb == "" {
				verb = "OK"
			}
			_ = writePGCommandComplete(conn, fmt.Sprintf("%s %d", verb, rowsAffected))
		}
	}
	_ = writePGReadyForQuery(conn, txStatus)
}

func parseStartupParams(b []byte) map[string]string {
	out := make(map[string]string)
	parts := bytes.Split(b, []byte{0})
	for i := 0; i+1 < len(parts); i += 2 {
		k := string(parts[i])
		v := string(parts[i+1])
		if k != "" {
			out[k] = v
		}
	}
	return out
}

func readPGClientMsg(conn net.Conn) (byte, []byte, error) {
	var hdr [5]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		return 0, nil, err
	}
	length := binary.BigEndian.Uint32(hdr[1:5])
	if length < 4 {
		return 0, nil, errors.New("short message")
	}
	body := make([]byte, length-4)
	if len(body) > 0 {
		if _, err := io.ReadFull(conn, body); err != nil {
			return 0, nil, err
		}
	}
	return hdr[0], body, nil
}

func writePGServerMsg(conn net.Conn, typ byte, payload []byte) error {
	var hdr [5]byte
	hdr[0] = typ
	binary.BigEndian.PutUint32(hdr[1:5], uint32(len(payload)+4))
	if _, err := conn.Write(hdr[:]); err != nil {
		return err
	}
	if len(payload) > 0 {
		_, err := conn.Write(payload)
		return err
	}
	return nil
}

func writePGAuthOk(conn net.Conn) error {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], 0)
	return writePGServerMsg(conn, 'R', b[:])
}

func writePGParamStatus(conn net.Conn, k, v string) error {
	var buf bytes.Buffer
	writeCString(&buf, k)
	writeCString(&buf, v)
	return writePGServerMsg(conn, 'S', buf.Bytes())
}

func writePGReadyForQuery(conn net.Conn, status byte) error {
	return writePGServerMsg(conn, 'Z', []byte{status})
}

func writePGCommandComplete(conn net.Conn, tag string) error {
	var buf bytes.Buffer
	writeCString(&buf, tag)
	return writePGServerMsg(conn, 'C', buf.Bytes())
}

func writePGError(conn net.Conn, severity, code, msg string) error {
	var buf bytes.Buffer
	buf.WriteByte('S')
	writeCString(&buf, severity)
	buf.WriteByte('C')
	writeCString(&buf, code)
	buf.WriteByte('M')
	writeCString(&buf, msg)
	buf.WriteByte(0)
	return writePGServerMsg(conn, 'E', buf.Bytes())
}

func writePGRowDescription(conn net.Conn, cols []string, rows [][]any) error {
	var buf bytes.Buffer
	var count [2]byte
	binary.BigEndian.PutUint16(count[:], uint16(len(cols)))
	buf.Write(count[:])

	for i, col := range cols {
		writeCString(&buf, col)
		var meta [18]byte
		oid := uint32(25) // TEXTOID default
		if len(rows) > 0 && i < len(rows[0]) {
			switch rows[0][i].(type) {
			case int, int64:
				oid = 20 // INT8OID
			case float64:
				oid = 701 // FLOAT8OID
			case bool:
				oid = 16 // BOOLOID
			}
		}
		binary.BigEndian.PutUint32(meta[6:10], oid)
		binary.BigEndian.PutUint16(meta[10:12], 0xFFFF)
		binary.BigEndian.PutUint32(meta[12:16], 0xFFFFFFFF)
		binary.BigEndian.PutUint16(meta[16:18], 0) // text format
		buf.Write(meta[:])
	}
	return writePGServerMsg(conn, 'T', buf.Bytes())
}

func writePGDataRow(conn net.Conn, row []any) error {
	var buf bytes.Buffer
	var count [2]byte
	binary.BigEndian.PutUint16(count[:], uint16(len(row)))
	buf.Write(count[:])
	for _, val := range row {
		if val == nil {
			var nullLen [4]byte
			binary.BigEndian.PutUint32(nullLen[:], 0xFFFFFFFF)
			buf.Write(nullLen[:])
			continue
		}
		var text string
		switch v := val.(type) {
		case bool:
			if v {
				text = "t"
			} else {
				text = "f"
			}
		default:
			text = fmt.Sprint(v)
		}
		var l [4]byte
		binary.BigEndian.PutUint32(l[:], uint32(len(text)))
		buf.Write(l[:])
		buf.WriteString(text)
	}
	return writePGServerMsg(conn, 'D', buf.Bytes())
}
