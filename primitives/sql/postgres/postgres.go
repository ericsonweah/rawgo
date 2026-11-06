// Package postgres implements RawGo's pure-Go, zero-third-party-dependency
// PostgreSQL v3.0 Extended Query Protocol (`196608`) database/sql/driver.
//
// Support Status Disclosure:
//   - Protocol & Security Implementation: Extended Query Protocol (`Parse` 'P', `Bind` 'B',
//     `Describe` 'D', `Execute` 'E', `Sync` 'S') with genuine wire-level parameter binding
//     (zero SQL string interpolation), `SCRAM-SHA-256` (RFC 5802), MD5, TLS (`disable`,
//     `verify-ca`, `verify-full`, mTLS; `prefer` rejected to prevent silent downgrade),
//     out-of-band `CancelRequest` (`80877102`), bounded frame allocation, streaming row
//     iteration, exact `NUMERIC` preservation (no float64 coercion), `driver.SessionResetter`,
//     `driver.Validator`, and strict `driver.ErrBadConn` replay safety.
//   - Qualification Scope: Verified against RawGo's Extended Query Protocol & fault-injection
//     simulator; live PostgreSQL server validation is gated on `RAWGO_SQL_TEST_POSTGRES_DSN`
//     and marked UNVERIFIED when a live `postgres` server is absent on the build host.
//
// Provenance Note:
//   - Independent Extended Query implementation written natively for `rawgo.local/primitives/sql`.
//   - Replaces the simple-query string-interpolating approach in `primitives/store/pgwire.go`;
//     zero runtime or build dependency on `primitives/store`.
package postgres

import (
	"bufio"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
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
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type SSLMode string

const (
	SSLModeDisable            SSLMode = "disable"
	SSLModeVerifyCA           SSLMode = "verify-ca"
	SSLModeVerifyFull         SSLMode = "verify-full"
	SSLModeInsecureSkipVerify SSLMode = "insecure-skip-verify"
)

const (
	DefaultMaxMessageBytes = 32 * 1024 * 1024 // 32 MiB frame allocation cap
	MaxMessageBytesCap     = 64 * 1024 * 1024
	DefaultConnectTimeout  = 10 * time.Second

	pgProtocolVersion30 uint32 = 196608   // (3 << 16) | 0
	pgSSLRequestCode    uint32 = 80877103 // (1234 << 16) | 5679
	pgCancelRequestCode uint32 = 80877102 // (1234 << 16) | 5678

	// Common PostgreSQL type OIDs
	oidBool        uint32 = 16
	oidBytea       uint32 = 17
	oidInt8        uint32 = 20
	oidInt2        uint32 = 21
	oidInt4        uint32 = 23
	oidText        uint32 = 25
	oidFloat4      uint32 = 700
	oidFloat8      uint32 = 701
	oidVarchar     uint32 = 1043
	oidDate        uint32 = 1082
	oidTimestamp   uint32 = 1114
	oidTimestampTZ uint32 = 1184
	oidNumeric     uint32 = 1700
)

// Config configures the RawGo PostgreSQL v3.0 Extended Query driver.
type Config struct {
	Host                string
	Port                string
	User                string
	Password            string
	Database            string
	SSLMode             SSLMode
	TLSConfig           *tls.Config
	CAFile              string
	CertFile            string
	KeyFile             string
	ServerName          string
	AllowCleartextNoTLS bool
	ConnectTimeout      time.Duration
	ReadTimeout         time.Duration
	WriteTimeout        time.Duration
	MaxMessageBytes     int
}

func DefaultConfig() Config {
	return Config{
		Host:            "127.0.0.1",
		Port:            "5432",
		User:            "postgres",
		Database:        "postgres",
		SSLMode:         SSLModeVerifyFull,
		ConnectTimeout:  DefaultConnectTimeout,
		MaxMessageBytes: DefaultMaxMessageBytes,
	}
}

func (c *Config) Validate() error {
	if strings.TrimSpace(c.Host) == "" {
		c.Host = "127.0.0.1"
	}
	if strings.TrimSpace(c.Port) == "" {
		c.Port = "5432"
	}
	if c.ConnectTimeout <= 0 {
		c.ConnectTimeout = DefaultConnectTimeout
	}
	if c.MaxMessageBytes <= 0 {
		c.MaxMessageBytes = DefaultMaxMessageBytes
	}
	if c.MaxMessageBytes > MaxMessageBytesCap {
		return newPGError("config", "", false, fmt.Sprintf("MaxMessageBytes (%d) exceeds ceiling (%d)", c.MaxMessageBytes, MaxMessageBytesCap), nil)
	}
	switch c.SSLMode {
	case "":
		c.SSLMode = SSLModeVerifyFull
	case SSLModeDisable, SSLModeVerifyCA, SSLModeVerifyFull, SSLModeInsecureSkipVerify:
	default:
		return newPGError("tls", "", false, fmt.Sprintf("unsupported sslmode %q (supported: disable, verify-ca, verify-full, insecure-skip-verify)", c.SSLMode), nil)
	}
	return nil
}

// ParseDSN parses `postgres://` / `postgresql://` URLs or `host=... port=...` key-value DSNs.
// Note: `sslmode=prefer` and `sslmode=allow` are explicitly rejected to prevent silent TLS downgrade;
// `sslmode=require` without CA verification requires explicit `sslmode=insecure-skip-verify` or `verify-ca`.
func ParseDSN(dsn string) (Config, error) {
	cfg := DefaultConfig()
	s := strings.TrimSpace(dsn)
	if s == "" {
		return cfg, newPGError("config", "", false, "empty PostgreSQL DSN", nil)
	}

	if strings.HasPrefix(s, "postgres://") || strings.HasPrefix(s, "postgresql://") {
		u, err := url.Parse(s)
		if err != nil {
			return cfg, newPGError("config", "", false, "malformed PostgreSQL URL", nil)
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
		if db := strings.TrimPrefix(u.Path, "/"); db != "" {
			cfg.Database = db
		}
		for k, vals := range u.Query() {
			if len(vals) > 0 {
				if err := applyPGParam(&cfg, k, vals[len(vals)-1]); err != nil {
					return cfg, err
				}
			}
		}
	} else {
		for _, field := range strings.Fields(s) {
			kv := strings.SplitN(field, "=", 2)
			if len(kv) != 2 {
				return cfg, newPGError("config", "", false, fmt.Sprintf("invalid DSN token %q", field), nil)
			}
			k := strings.TrimSpace(kv[0])
			v := strings.Trim(strings.TrimSpace(kv[1]), `'"`)
			if err := applyPGParam(&cfg, k, v); err != nil {
				return cfg, err
			}
		}
	}

	if err := cfg.Validate(); err != nil {
		return cfg, err
	}
	return cfg, nil
}

func applyPGParam(cfg *Config, key, val string) error {
	switch strings.ToLower(key) {
	case "host":
		cfg.Host = val
	case "port":
		cfg.Port = val
	case "user":
		cfg.User = val
	case "password":
		cfg.Password = val
	case "dbname", "database":
		cfg.Database = val
	case "sslmode":
		switch strings.ToLower(val) {
		case "disable":
			cfg.SSLMode = SSLModeDisable
		case "verify-ca":
			cfg.SSLMode = SSLModeVerifyCA
		case "verify-full":
			cfg.SSLMode = SSLModeVerifyFull
		case "insecure-skip-verify":
			cfg.SSLMode = SSLModeInsecureSkipVerify
		case "prefer", "allow", "require":
			return newPGError("tls", "", false,
				fmt.Sprintf("sslmode=%s is rejected to prevent silent downgrade or unverified certs; specify disable, verify-ca, verify-full, or insecure-skip-verify", val), nil)
		default:
			return newPGError("tls", "", false, fmt.Sprintf("unsupported sslmode %q", val), nil)
		}
	case "sslrootcert":
		cfg.CAFile = val
	case "sslcert":
		cfg.CertFile = val
	case "sslkey":
		cfg.KeyFile = val
	case "connect_timeout":
		sec, err := strconv.Atoi(val)
		if err != nil || sec <= 0 {
			return newPGError("config", "", false, "invalid connect_timeout", err)
		}
		cfg.ConnectTimeout = time.Duration(sec) * time.Second
	case "allow_cleartext_no_tls":
		b, err := strconv.ParseBool(val)
		if err != nil {
			return newPGError("config", "", false, "invalid allow_cleartext_no_tls", err)
		}
		cfg.AllowCleartextNoTLS = b
	}
	return nil
}

func (c *Config) buildTLSConfig() (*tls.Config, error) {
	if c.SSLMode == SSLModeDisable {
		return nil, nil
	}
	var base *tls.Config
	if c.TLSConfig != nil {
		base = c.TLSConfig.Clone()
	} else {
		base = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	if base.MinVersion == 0 {
		base.MinVersion = tls.VersionTLS12
	}
	if c.CAFile != "" {
		raw, err := os.ReadFile(c.CAFile)
		if err != nil {
			return nil, newPGError("tls", "", false, "failed reading sslrootcert", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(raw) {
			return nil, newPGError("tls", "", false, "sslrootcert contains no valid PEM certificates", nil)
		}
		base.RootCAs = pool
	}
	if c.CertFile != "" || c.KeyFile != "" {
		if c.CertFile == "" || c.KeyFile == "" {
			return nil, newPGError("tls", "", false, "both sslcert and sslkey are required for client mTLS", nil)
		}
		kp, err := tls.LoadX509KeyPair(c.CertFile, c.KeyFile)
		if err != nil {
			return nil, newPGError("tls", "", false, "failed loading client mTLS certificate", err)
		}
		base.Certificates = []tls.Certificate{kp}
	}

	serverName := c.ServerName
	if serverName == "" {
		serverName = c.Host
	}
	switch c.SSLMode {
	case SSLModeVerifyFull:
		base.InsecureSkipVerify = false
		base.ServerName = serverName
	case SSLModeVerifyCA:
		base.InsecureSkipVerify = true
		roots := base.RootCAs
		base.VerifyPeerCertificate = func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return errors.New("empty server certificate chain")
			}
			certs := make([]*x509.Certificate, len(rawCerts))
			for i, b := range rawCerts {
				parsed, err := x509.ParseCertificate(b)
				if err != nil {
					return err
				}
				certs[i] = parsed
			}
			inter := x509.NewCertPool()
			for _, ic := range certs[1:] {
				inter.AddCert(ic)
			}
			_, err := certs[0].Verify(x509.VerifyOptions{Roots: roots, Intermediates: inter})
			return err
		}
	case SSLModeInsecureSkipVerify:
		base.InsecureSkipVerify = true
	}
	return base, nil
}

// DriverError satisfies rawsql.ServerErrorer via structural typing.
type DriverError struct {
	Category  string
	SQLState  string
	Severity  string
	Uncertain bool
	Message   string
	Cause     error
}

func newPGError(category, sqlState string, uncertain bool, msg string, cause error) *DriverError {
	return &DriverError{
		Category:  category,
		SQLState:  sqlState,
		Uncertain: uncertain,
		Message:   msg,
		Cause:     cause,
	}
}

func (e *DriverError) Error() string {
	if e.SQLState != "" {
		return fmt.Sprintf("postgres [%s] (SQLSTATE %s): %s", e.Category, e.SQLState, e.Message)
	}
	if e.Cause != nil {
		return fmt.Sprintf("postgres [%s]: %s: %v", e.Category, e.Message, e.Cause)
	}
	return fmt.Sprintf("postgres [%s]: %s", e.Category, e.Message)
}

func (e *DriverError) Unwrap() error                { return e.Cause }
func (e *DriverError) SQLStateCode() string         { return e.SQLState }
func (e *DriverError) VendorErrorCode() int         { return 0 }
func (e *DriverError) IsUncertainWireOutcome() bool { return e.Uncertain }
func (e *DriverError) ErrorCategory() string        { return e.Category }

var pgRegisterOnce sync.Once

// Register idempotently registers "rawgo-pg" in standard database/sql without colliding
// with legacy "rawgo-postgres" registrations in applications that also import primitives/store.
func Register() {
	pgRegisterOnce.Do(func() {
		if !slices.Contains(sql.Drivers(), "rawgo-pg") {
			sql.Register("rawgo-pg", &Driver{})
		}
	})
}

func init() {
	Register()
}

type Driver struct{}

func (d *Driver) Open(name string) (driver.Conn, error) {
	c, err := d.OpenConnector(name)
	if err != nil {
		return nil, err
	}
	return c.Connect(context.Background())
}

func (d *Driver) OpenConnector(name string) (driver.Connector, error) {
	cfg, err := ParseDSN(name)
	if err != nil {
		return nil, err
	}
	return NewConnector(cfg)
}

type Connector struct {
	cfg Config
}

func NewConnector(cfg Config) (*Connector, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &Connector{cfg: cfg}, nil
}

func OpenDB(cfg Config) (*sql.DB, error) {
	c, err := NewConnector(cfg)
	if err != nil {
		return nil, err
	}
	return sql.OpenDB(c), nil
}

func (c *Connector) Driver() driver.Driver { return &Driver{} }

func (c *Connector) Connect(ctx context.Context) (driver.Conn, error) {
	dialCtx := ctx
	var cancel context.CancelFunc
	if c.cfg.ConnectTimeout > 0 {
		dialCtx, cancel = context.WithTimeout(ctx, c.cfg.ConnectTimeout)
		defer cancel()
	}

	addr := net.JoinHostPort(c.cfg.Host, c.cfg.Port)
	var d net.Dialer
	rawConn, err := d.DialContext(dialCtx, "tcp", addr)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, newPGError("canceled", "", false, "connection dial canceled", err)
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, newPGError("timeout", "", false, "connection dial timed out", err)
		}
		return nil, newPGError("connect", "08001", false, "failed dialing PostgreSQL server", err)
	}

	pc := &pgConn{
		cfg:      c.cfg,
		netConn:  rawConn,
		rd:       bufio.NewReaderSize(rawConn, 32*1024),
		txStatus: 'I',
	}
	stop := pc.startWatch(dialCtx, false)
	err = pc.handshake(dialCtx)
	stop()
	if err != nil {
		_ = rawConn.Close()
		return nil, err
	}
	return pc, nil
}

type pgConn struct {
	mu          sync.Mutex
	cfg         Config
	netConn     net.Conn
	rd          *bufio.Reader
	isTLS       bool
	backendPID  uint32
	secretKey   uint32
	txStatus    byte // 'I' idle, 'T' in tx, 'E' failed tx
	inTx        bool
	bytesSent   bool
	stmtCounter uint64
	activeRows  *pgRows
	poisoned    atomic.Bool
	closed      atomic.Bool
}

var (
	_ driver.Conn               = (*pgConn)(nil)
	_ driver.ConnPrepareContext = (*pgConn)(nil)
	_ driver.ConnBeginTx        = (*pgConn)(nil)
	_ driver.ExecerContext      = (*pgConn)(nil)
	_ driver.QueryerContext     = (*pgConn)(nil)
	_ driver.Pinger             = (*pgConn)(nil)
	_ driver.Validator          = (*pgConn)(nil)
	_ driver.SessionResetter    = (*pgConn)(nil)
	_ driver.NamedValueChecker  = (*pgConn)(nil)
)

func (c *pgConn) IsValid() bool {
	return !c.closed.Load() && !c.poisoned.Load()
}

func (c *pgConn) ResetSession(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.IsValid() {
		return driver.ErrBadConn
	}
	if c.activeRows != nil {
		if err := c.activeRows.closeLocked(); err != nil || !c.IsValid() {
			c.poisoned.Store(true)
			return driver.ErrBadConn
		}
	}
	if c.inTx || c.txStatus != 'I' {
		c.poisoned.Store(true)
		return driver.ErrBadConn
	}
	return ctx.Err()
}

func (c *pgConn) CheckNamedValue(nv *driver.NamedValue) error {
	if nv.Name != "" {
		return newPGError("unsupported", "0A000", false, "named SQL parameters are not supported; use $1..$N or Rebind", nil)
	}
	if valuer, ok := nv.Value.(driver.Valuer); ok {
		rv := reflect.ValueOf(valuer)
		if rv.Kind() == reflect.Pointer && rv.IsNil() {
			nv.Value = nil
			return nil
		}
		v, err := valuer.Value()
		if err != nil {
			return err
		}
		nv.Value = v
	}
	switch v := nv.Value.(type) {
	case nil, int64, float64, bool, []byte, string, time.Time:
		return nil
	case int:
		nv.Value = int64(v)
		return nil
	case uint64:
		nv.Value = strconv.FormatUint(v, 10)
		return nil
	default:
		return driver.ErrSkip
	}
}

func (c *pgConn) Ping(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.IsValid() {
		return driver.ErrBadConn
	}
	c.bytesSent = false
	stop := c.startWatch(ctx, false)
	defer stop()
	// Empty Sync ('S') round-trip -> ReadyForQuery ('Z')
	if err := c.writeMsg('S', nil); err != nil {
		c.poisoned.Store(true)
		return driver.ErrBadConn
	}
	typ, body, err := c.readMsg()
	if err != nil || typ != 'Z' || len(body) < 1 {
		c.poisoned.Store(true)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return driver.ErrBadConn
	}
	c.txStatus = body[0]
	return nil
}

func (c *pgConn) Close() error {
	if !c.closed.CompareAndSwap(false, true) {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.poisoned.Load() && c.netConn != nil {
		_ = c.netConn.SetWriteDeadline(time.Now().Add(250 * time.Millisecond))
		_ = c.writeMsg('X', nil)
	}
	if c.netConn != nil {
		return c.netConn.Close()
	}
	return nil
}

func (c *pgConn) handshake(ctx context.Context) error {
	if c.cfg.SSLMode != SSLModeDisable {
		var sslPkt [8]byte
		binary.BigEndian.PutUint32(sslPkt[0:4], 8)
		binary.BigEndian.PutUint32(sslPkt[4:8], pgSSLRequestCode)
		if err := c.writeRaw(sslPkt[:]); err != nil {
			return err
		}
		var resp [1]byte
		if _, err := io.ReadFull(c.rd, resp[:]); err != nil {
			return newPGError("tls", "08006", false, "failed reading SSLRequest response", err)
		}
		if resp[0] != 'S' {
			return newPGError("tls", "08004", false, "server declined TLS (SSLRequest returned 'N'); refusing silent downgrade", nil)
		}
		tlsCfg, err := c.cfg.buildTLSConfig()
		if err != nil {
			return err
		}
		tlsConn := tls.Client(c.netConn, tlsCfg)
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			return newPGError("tls", "08006", false, "PostgreSQL TLS handshake failed", err)
		}
		c.netConn = tlsConn
		c.rd = bufio.NewReaderSize(tlsConn, 32*1024)
		c.isTLS = true
	}

	var startup bytes.Buffer
	var proto [4]byte
	binary.BigEndian.PutUint32(proto[:], pgProtocolVersion30)
	startup.Write(proto[:])
	writeCString(&startup, "user")
	writeCString(&startup, c.cfg.User)
	writeCString(&startup, "database")
	writeCString(&startup, c.cfg.Database)
	writeCString(&startup, "client_encoding")
	writeCString(&startup, "UTF8")
	writeCString(&startup, "DateStyle")
	writeCString(&startup, "ISO, MDY")
	startup.WriteByte(0)

	var lenHdr [4]byte
	binary.BigEndian.PutUint32(lenHdr[:], uint32(startup.Len()+4))
	if err := c.writeRaw(lenHdr[:]); err != nil {
		return err
	}
	if err := c.writeRaw(startup.Bytes()); err != nil {
		return err
	}

	for {
		typ, body, err := c.readMsg()
		if err != nil {
			return err
		}
		switch typ {
		case 'R':
			if len(body) < 4 {
				return newPGError("protocol", "08P01", false, "short Authentication message", nil)
			}
			code := binary.BigEndian.Uint32(body[0:4])
			switch code {
			case 0: // AuthenticationOk
			case 3: // CleartextPassword
				if !c.isTLS && !c.cfg.AllowCleartextNoTLS {
					return newPGError("auth", "28000", false, "refusing CleartextPassword authentication over unencrypted TCP", nil)
				}
				var pw bytes.Buffer
				writeCString(&pw, c.cfg.Password)
				if err := c.writeMsg('p', pw.Bytes()); err != nil {
					return err
				}
			case 5: // MD5Password
				if len(body) < 8 {
					return newPGError("protocol", "08P01", false, "short MD5 salt", nil)
				}
				var pw bytes.Buffer
				writeCString(&pw, computeMD5Password(c.cfg.User, c.cfg.Password, body[4:8]))
				if err := c.writeMsg('p', pw.Bytes()); err != nil {
					return err
				}
			case 10: // SASL (SCRAM-SHA-256)
				if err := c.performSCRAM(body[4:]); err != nil {
					return err
				}
			default:
				return newPGError("unsupported", "0A000", false, fmt.Sprintf("unsupported PostgreSQL auth code %d", code), nil)
			}
		case 'K': // BackendKeyData (for out-of-band CancelRequest!)
			if len(body) >= 8 {
				c.backendPID = binary.BigEndian.Uint32(body[0:4])
				c.secretKey = binary.BigEndian.Uint32(body[4:8])
			}
		case 'S', 'N':
			// ParameterStatus, NoticeResponse
		case 'E':
			return parsePGServerError(body, "auth")
		case 'Z':
			if len(body) >= 1 {
				c.txStatus = body[0]
			}
			return nil
		default:
			return newPGError("protocol", "08P01", false, fmt.Sprintf("unexpected startup message '%c'", typ), nil)
		}
	}
}

func (c *pgConn) performSCRAM(mechBytes []byte) error {
	if !bytes.Contains(mechBytes, []byte("SCRAM-SHA-256")) {
		return newPGError("auth", "28000", false, "server SASL mechanisms do not include SCRAM-SHA-256", nil)
	}
	var rawNonce [18]byte
	if _, err := rand.Read(rawNonce[:]); err != nil {
		return err
	}
	clientNonce := base64.StdEncoding.EncodeToString(rawNonce[:])
	clientFirstBare := "n=,r=" + clientNonce
	clientFirstMsg := "n,," + clientFirstBare

	var initPkt bytes.Buffer
	writeCString(&initPkt, "SCRAM-SHA-256")
	var l [4]byte
	binary.BigEndian.PutUint32(l[:], uint32(len(clientFirstMsg)))
	initPkt.Write(l[:])
	initPkt.WriteString(clientFirstMsg)
	if err := c.writeMsg('p', initPkt.Bytes()); err != nil {
		return err
	}

	typ, body, err := c.readMsg()
	if err != nil {
		return err
	}
	if typ == 'E' {
		return parsePGServerError(body, "auth")
	}
	if typ != 'R' || len(body) < 4 || binary.BigEndian.Uint32(body[:4]) != 11 {
		return newPGError("protocol", "08P01", false, "expected AuthenticationSASLContinue (11)", nil)
	}

	serverFirst := string(body[4:])
	var combinedNonce, saltB64 string
	var iterations int
	for _, part := range strings.Split(serverFirst, ",") {
		switch {
		case strings.HasPrefix(part, "r="):
			combinedNonce = part[2:]
		case strings.HasPrefix(part, "s="):
			saltB64 = part[2:]
		case strings.HasPrefix(part, "i="):
			iterations, _ = strconv.Atoi(part[2:])
		}
	}
	if !strings.HasPrefix(combinedNonce, clientNonce) || len(combinedNonce) == len(clientNonce) || saltB64 == "" || iterations < 1 || iterations > 1_000_000 {
		return newPGError("auth", "28000", false, "invalid SCRAM-SHA-256 server-first parameters", nil)
	}
	salt, err := base64.StdEncoding.DecodeString(saltB64)
	if err != nil {
		return newPGError("auth", "28000", false, "invalid SCRAM salt encoding", err)
	}

	salted := pbkdf2HMACSHA256([]byte(c.cfg.Password), salt, iterations)
	clientKey := hmacSum256(salted, []byte("Client Key"))
	storedKey := sha256.Sum256(clientKey)
	clientFinalNoProof := "c=biws,r=" + combinedNonce
	authMsg := clientFirstBare + "," + serverFirst + "," + clientFinalNoProof
	clientSig := hmacSum256(storedKey[:], []byte(authMsg))
	proof := make([]byte, len(clientKey))
	for i := range clientKey {
		proof[i] = clientKey[i] ^ clientSig[i]
	}
	clientFinal := clientFinalNoProof + ",p=" + base64.StdEncoding.EncodeToString(proof)
	if err := c.writeMsg('p', []byte(clientFinal)); err != nil {
		return err
	}

	typ, body, err = c.readMsg()
	if err != nil {
		return err
	}
	if typ == 'E' {
		return parsePGServerError(body, "auth")
	}
	if typ != 'R' || len(body) < 4 || binary.BigEndian.Uint32(body[:4]) != 12 {
		return newPGError("protocol", "08P01", false, "expected AuthenticationSASLFinal (12)", nil)
	}
	serverKey := hmacSum256(salted, []byte("Server Key"))
	expectedServerSig := hmacSum256(serverKey, []byte(authMsg))
	if string(body[4:]) != "v="+base64.StdEncoding.EncodeToString(expectedServerSig) {
		return newPGError("auth", "28000", false, "SCRAM-SHA-256 server signature verification failed", nil)
	}

	typ, body, err = c.readMsg()
	if err != nil {
		return err
	}
	if typ == 'E' {
		return parsePGServerError(body, "auth")
	}
	if typ != 'R' || len(body) < 4 || binary.BigEndian.Uint32(body[:4]) != 0 {
		return newPGError("protocol", "08P01", false, "expected AuthenticationOk (0) after SCRAM final", nil)
	}
	return nil
}

// ============================================================================
// Genuine Extended Query Protocol: Parse ('P') + Bind ('B') + Describe ('D')
// + Execute ('E') + Sync ('S') — ZERO SQL String Value Interpolation!
// ============================================================================

func (c *pgConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.ensureReadyLocked(ctx); err != nil {
		return nil, err
	}
	return c.execExtendedLocked(ctx, "", query, args, true)
}

func (c *pgConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.ensureReadyLocked(ctx); err != nil {
		return nil, err
	}
	return c.queryExtendedLocked(ctx, "", query, args)
}

func (c *pgConn) Prepare(query string) (driver.Stmt, error) {
	return c.PrepareContext(context.Background(), query)
}

func (c *pgConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.ensureReadyLocked(ctx); err != nil {
		return nil, err
	}

	c.stmtCounter++
	stmtName := fmt.Sprintf("rawgo_s_%d", c.stmtCounter)
	c.bytesSent = false
	stop := c.startWatch(ctx, true)
	defer stop()

	// Send Parse ('P') + Describe Statement ('D' 'S') + Sync ('S')
	var batch bytes.Buffer
	appendParseMsg(&batch, stmtName, query)
	appendDescribeMsg(&batch, 'S', stmtName)
	appendSyncMsg(&batch)

	if err := c.writeRaw(batch.Bytes()); err != nil {
		if !c.bytesSent && !c.inTx {
			return nil, driver.ErrBadConn
		}
		return nil, err
	}

	numParams := -1
	var serverErr error
	for {
		typ, body, err := c.readMsg()
		if err != nil {
			return nil, err
		}
		switch typ {
		case '1': // ParseComplete
		case 't': // ParameterDescription
			if len(body) >= 2 {
				numParams = int(binary.BigEndian.Uint16(body[0:2]))
			}
		case 'T', 'n': // RowDescription or NoData
		case 'E':
			serverErr = parsePGServerError(body, "")
		case 'Z':
			if len(body) >= 1 {
				c.txStatus = body[0]
			}
			if serverErr != nil {
				return nil, serverErr
			}
			return &pgStmt{conn: c, name: stmtName, numParams: numParams}, nil
		}
	}
}

func (c *pgConn) execExtendedLocked(ctx context.Context, stmtName, query string, args []driver.NamedValue, mutating bool) (driver.Result, error) {
	var batch bytes.Buffer
	if stmtName == "" {
		appendParseMsg(&batch, "", query)
	}
	if err := appendBindMsg(&batch, "", stmtName, args); err != nil {
		return nil, err
	}
	appendExecuteMsg(&batch, "", 0)
	appendSyncMsg(&batch)

	c.bytesSent = false
	stop := c.startWatch(ctx, true)
	defer stop()

	if err := c.writeRaw(batch.Bytes()); err != nil {
		if !c.bytesSent && !c.inTx {
			return nil, driver.ErrBadConn
		}
		return nil, err
	}

	var cmdTag string
	var serverErr error
	for {
		typ, body, err := c.readMsg()
		if err != nil {
			if !mutating {
				if de, ok := err.(*DriverError); ok {
					de.Uncertain = false
				}
			}
			return nil, err
		}
		switch typ {
		case '1', '2', 'D', 'T', 'n', 'N', 'S':
		case 'C': // CommandComplete
			end := bytes.IndexByte(body, 0)
			if end >= 0 {
				cmdTag = string(body[:end])
			} else {
				cmdTag = string(body)
			}
		case 'E':
			serverErr = parsePGServerError(body, "")
		case 'Z':
			if len(body) >= 1 {
				c.txStatus = body[0]
			}
			if serverErr != nil {
				return nil, serverErr
			}
			return driver.RowsAffected(parseTagRows(cmdTag)), nil
		}
	}
}

func (c *pgConn) queryExtendedLocked(ctx context.Context, stmtName, query string, args []driver.NamedValue) (driver.Rows, error) {
	var batch bytes.Buffer
	if stmtName == "" {
		appendParseMsg(&batch, "", query)
	}
	if err := appendBindMsg(&batch, "", stmtName, args); err != nil {
		return nil, err
	}
	appendDescribeMsg(&batch, 'P', "")
	appendExecuteMsg(&batch, "", 0)
	appendSyncMsg(&batch)

	c.bytesSent = false
	stop := c.startWatch(ctx, true)

	if err := c.writeRaw(batch.Bytes()); err != nil {
		stop()
		if !c.bytesSent && !c.inTx {
			return nil, driver.ErrBadConn
		}
		return nil, attachPGCtxOutcome(ctx, isMutatingPGSQL(query), err)
	}

	var cols []pgColDesc
	var serverErr error
	for {
		typ, body, err := c.readMsg()
		if err != nil {
			stop()
			return nil, attachPGCtxOutcome(ctx, isMutatingPGSQL(query), err)
		}
		switch typ {
		case '1', '2', 'N', 'S':
			// ParseComplete, BindComplete, Notice, ParameterStatus
		case 'T': // RowDescription — return streaming pgRows BEFORE buffering DataRows!
			stop()
			cols = parsePGRowDescription(body)
			rows := &pgRows{conn: c, cols: cols}
			c.activeRows = rows
			return rows, nil
		case 'n': // NoData
		case 'C': // CommandComplete with no RowDescription
		case 'E':
			serverErr = parsePGServerError(body, "")
		case 'Z':
			stop()
			if len(body) >= 1 {
				c.txStatus = body[0]
			}
			if serverErr != nil {
				return nil, serverErr
			}
			return &pgRows{conn: c, done: true}, nil
		}
	}
}

func (c *pgConn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}

func (c *pgConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.ensureReadyLocked(ctx); err != nil {
		return nil, err
	}

	beginSQL := "BEGIN"
	switch sql.IsolationLevel(opts.Isolation) {
	case sql.LevelDefault:
	case sql.LevelReadUncommitted:
		beginSQL += " ISOLATION LEVEL READ UNCOMMITTED"
	case sql.LevelReadCommitted:
		beginSQL += " ISOLATION LEVEL READ COMMITTED"
	case sql.LevelRepeatableRead:
		beginSQL += " ISOLATION LEVEL REPEATABLE READ"
	case sql.LevelSerializable:
		beginSQL += " ISOLATION LEVEL SERIALIZABLE"
	default:
		return nil, newPGError("unsupported", "0A000", false, fmt.Sprintf("unsupported isolation level %s", sql.IsolationLevel(opts.Isolation).String()), nil)
	}
	if opts.ReadOnly {
		beginSQL += " READ ONLY"
	}

	if _, err := c.execExtendedLocked(ctx, "", beginSQL, nil, false); err != nil {
		return nil, err
	}
	c.inTx = true
	return &pgTx{conn: c}, nil
}

type pgTx struct {
	conn *pgConn
	done bool
}

func (t *pgTx) Commit() error {
	t.conn.mu.Lock()
	defer t.conn.mu.Unlock()
	if t.done {
		return sql.ErrTxDone
	}
	t.done = true
	if t.conn.activeRows != nil {
		_ = t.conn.activeRows.closeLocked()
	}
	_, err := t.conn.execExtendedLocked(context.Background(), "", "COMMIT", nil, true)
	t.conn.inTx = false
	if err != nil && t.conn.txStatus != 'I' {
		t.conn.poisoned.Store(true)
	}
	return err
}

func (t *pgTx) Rollback() error {
	t.conn.mu.Lock()
	defer t.conn.mu.Unlock()
	if t.done {
		return sql.ErrTxDone
	}
	t.done = true
	if t.conn.activeRows != nil {
		_ = t.conn.activeRows.closeLocked()
	}
	if !t.conn.IsValid() {
		t.conn.inTx = false
		return nil
	}
	_, err := t.conn.execExtendedLocked(context.Background(), "", "ROLLBACK", nil, false)
	t.conn.inTx = false
	if err != nil {
		t.conn.poisoned.Store(true)
	}
	return err
}

type pgStmt struct {
	conn      *pgConn
	name      string
	numParams int
	closed    bool
}

func (s *pgStmt) NumInput() int { return s.numParams }

func (s *pgStmt) Close() error {
	s.conn.mu.Lock()
	defer s.conn.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	if !s.conn.IsValid() {
		return nil
	}
	var batch bytes.Buffer
	var payload bytes.Buffer
	payload.WriteByte('S')
	writeCString(&payload, s.name)
	appendFramedMsg(&batch, 'C', payload.Bytes())
	appendSyncMsg(&batch)
	if err := s.conn.writeRaw(batch.Bytes()); err != nil {
		s.conn.poisoned.Store(true)
		return nil
	}
	for {
		typ, body, err := s.conn.readMsg()
		if err != nil {
			s.conn.poisoned.Store(true)
			return nil
		}
		if typ == 'Z' {
			if len(body) >= 1 {
				s.conn.txStatus = body[0]
			}
			return nil
		}
	}
}

func (s *pgStmt) Exec(args []driver.Value) (driver.Result, error) {
	return s.ExecContext(context.Background(), toPGNamed(args))
}

func (s *pgStmt) Query(args []driver.Value) (driver.Rows, error) {
	return s.QueryContext(context.Background(), toPGNamed(args))
}

func (s *pgStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	s.conn.mu.Lock()
	defer s.conn.mu.Unlock()
	if err := s.conn.ensureReadyLocked(ctx); err != nil {
		return nil, err
	}
	return s.conn.execExtendedLocked(ctx, s.name, "", args, true)
}

func (s *pgStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	s.conn.mu.Lock()
	defer s.conn.mu.Unlock()
	if err := s.conn.ensureReadyLocked(ctx); err != nil {
		return nil, err
	}
	return s.conn.queryExtendedLocked(ctx, s.name, "", args)
}

type pgColDesc struct {
	name   string
	oid    uint32
	format uint16 // 0 text, 1 binary
}

type pgRows struct {
	conn     *pgConn
	cols     []pgColDesc
	colNames []string
	done     bool
}

func (r *pgRows) Columns() []string {
	if r.colNames == nil {
		out := make([]string, len(r.cols))
		for i, c := range r.cols {
			out[i] = c.name
		}
		r.colNames = out
	}
	return r.colNames
}

func (r *pgRows) Next(dest []driver.Value) error {
	r.conn.mu.Lock()
	defer r.conn.mu.Unlock()
	if r.done {
		return io.EOF
	}

	var serverErr error
	for {
		typ, body, err := r.conn.readMsg()
		if err != nil {
			r.done = true
			if r.conn.activeRows == r {
				r.conn.activeRows = nil
			}
			return err
		}
		switch typ {
		case 'D': // DataRow — decoded row-by-row incrementally!
			return decodePGDataRow(body, r.cols, dest)
		case 'C', 'N', 'S':
			// CommandComplete, Notice, ParameterStatus; wait for ReadyForQuery ('Z')
		case 'E':
			serverErr = parsePGServerError(body, "")
		case 'Z':
			if len(body) >= 1 {
				r.conn.txStatus = body[0]
			}
			r.done = true
			if r.conn.activeRows == r {
				r.conn.activeRows = nil
			}
			if serverErr != nil {
				return serverErr
			}
			return io.EOF
		}
	}
}

func (r *pgRows) Close() error {
	r.conn.mu.Lock()
	defer r.conn.mu.Unlock()
	return r.closeLocked()
}

func (r *pgRows) closeLocked() error {
	if r.done {
		return nil
	}
	r.done = true
	if r.conn.IsValid() {
		_ = r.conn.netConn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
		drained := 0
		for {
			typ, body, err := r.conn.readMsg()
			if err != nil {
				r.conn.poisoned.Store(true)
				_ = r.conn.netConn.Close()
				break
			}
			if typ == 'Z' {
				if len(body) >= 1 {
					r.conn.txStatus = body[0]
				}
				break
			}
			drained += len(body)
			if drained > 64*1024 {
				r.conn.poisoned.Store(true)
				_ = r.conn.netConn.Close()
				break
			}
		}
		if r.conn.IsValid() {
			_ = r.conn.netConn.SetReadDeadline(time.Time{})
		}
	}
	if r.conn.activeRows == r {
		r.conn.activeRows = nil
	}
	return nil
}

// ============================================================================
// Wire Message Framing, Encoding, Decoding & CancelRequest
// ============================================================================

func (c *pgConn) ensureReadyLocked(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !c.IsValid() {
		if c.inTx {
			return newPGError("connect", "08003", false, "transaction connection is closed or poisoned", nil)
		}
		return driver.ErrBadConn
	}
	if c.activeRows != nil {
		if err := c.activeRows.closeLocked(); err != nil || !c.IsValid() {
			c.poisoned.Store(true)
			if c.inTx {
				return newPGError("protocol", "08P01", false, "unread rows invalidated transaction connection", err)
			}
			return driver.ErrBadConn
		}
	}
	return nil
}

func (c *pgConn) readMsg() (byte, []byte, error) {
	var hdr [5]byte
	if _, err := io.ReadFull(c.rd, hdr[:]); err != nil {
		c.poisoned.Store(true)
		return 0, nil, c.wrapNetErr("failed reading PG message header", err)
	}
	typ := hdr[0]
	msgLen := int(binary.BigEndian.Uint32(hdr[1:5]))
	if msgLen < 4 || msgLen-4 > c.cfg.MaxMessageBytes {
		c.poisoned.Store(true)
		_ = c.netConn.Close()
		return 0, nil, newPGError("protocol", "08P01", c.bytesSent, fmt.Sprintf("invalid/oversized PG message length %d", msgLen), nil)
	}
	body := make([]byte, msgLen-4)
	if len(body) > 0 {
		if _, err := io.ReadFull(c.rd, body); err != nil {
			c.poisoned.Store(true)
			return 0, nil, c.wrapNetErr("failed reading PG message payload", err)
		}
	}
	return typ, body, nil
}

func (c *pgConn) writeMsg(typ byte, body []byte) error {
	var buf bytes.Buffer
	appendFramedMsg(&buf, typ, body)
	return c.writeRaw(buf.Bytes())
}

func (c *pgConn) writeRaw(b []byte) error {
	if len(b) > c.cfg.MaxMessageBytes {
		return newPGError("protocol", "", false, fmt.Sprintf("outgoing PG message (%d bytes) exceeds MaxMessageBytes (%d)", len(b), c.cfg.MaxMessageBytes), nil)
	}
	for len(b) > 0 {
		n, err := c.netConn.Write(b)
		if n > 0 {
			c.bytesSent = true
			b = b[n:]
		}
		if err != nil {
			c.poisoned.Store(true)
			return c.wrapNetErr("failed writing PG message", err)
		}
	}
	return nil
}

func (c *pgConn) wrapNetErr(msg string, err error) error {
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return newPGError("timeout", "08006", c.bytesSent, msg, err)
	}
	return newPGError("connect", "08006", c.bytesSent, msg, err)
}

func (c *pgConn) startWatch(ctx context.Context, sendCancelRequest bool) func() {
	var dl time.Time
	ioTO := max(c.cfg.ReadTimeout, c.cfg.WriteTimeout)
	if ioTO > 0 {
		dl = time.Now().Add(ioTO)
	}
	_ = c.netConn.SetDeadline(dl)

	if ctx == nil || ctx.Done() == nil {
		return func() {
			if c.IsValid() {
				_ = c.netConn.SetDeadline(time.Time{})
			}
		}
	}

	done := make(chan struct{})
	var triggered atomic.Bool
	go func() {
		select {
		case <-done:
			return
		case <-ctx.Done():
			if triggered.CompareAndSwap(false, true) {
				c.poisoned.Store(true)
				_ = c.netConn.SetDeadline(time.Now())
				if sendCancelRequest && c.backendPID != 0 {
					c.sendOutOfBandCancel(c.backendPID, c.secretKey)
				}
			}
		}
	}()

	return func() {
		if triggered.CompareAndSwap(false, true) {
			close(done)
			if c.IsValid() {
				_ = c.netConn.SetDeadline(time.Time{})
			}
			return
		}
		close(done)
	}
}

func attachPGCtxOutcome(ctx context.Context, mutating bool, err error) error {
	if err == nil {
		return nil
	}
	var de *DriverError
	if errors.As(err, &de) {
		if !mutating {
			de.Uncertain = false
		}
		if ctx != nil && ctx.Err() != nil {
			de.Cause = errors.Join(de.Cause, ctx.Err())
			if !de.Uncertain && errors.Is(ctx.Err(), context.Canceled) {
				de.Category = "canceled"
			}
		}
	}
	return err
}

func isMutatingPGSQL(query string) bool {
	fields := strings.Fields(strings.TrimSpace(query))
	if len(fields) == 0 {
		return false
	}
	switch strings.ToUpper(fields[0]) {
	case "SELECT", "SHOW", "EXPLAIN", "VALUES":
		return false
	default:
		return true
	}
}

// sendOutOfBandCancel sends PostgreSQL's official 16-byte CancelRequest (80877102)
// over a dedicated short-lived TCP connection using BackendKeyData (PID + SecretKey).
func (c *pgConn) sendOutOfBandCancel(pid, secret uint32) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(c.cfg.Host, c.cfg.Port))
	if err != nil {
		return
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	var pkt [16]byte
	binary.BigEndian.PutUint32(pkt[0:4], 16)
	binary.BigEndian.PutUint32(pkt[4:8], pgCancelRequestCode)
	binary.BigEndian.PutUint32(pkt[8:12], pid)
	binary.BigEndian.PutUint32(pkt[12:16], secret)
	_, _ = conn.Write(pkt[:])
}

func appendFramedMsg(dst *bytes.Buffer, typ byte, payload []byte) {
	dst.WriteByte(typ)
	var l [4]byte
	binary.BigEndian.PutUint32(l[:], uint32(len(payload)+4))
	dst.Write(l[:])
	dst.Write(payload)
}

func appendParseMsg(dst *bytes.Buffer, stmtName, query string) {
	var p bytes.Buffer
	writeCString(&p, stmtName)
	writeCString(&p, query)
	p.Write([]byte{0, 0}) // 0 prespecified parameter OIDs
	appendFramedMsg(dst, 'P', p.Bytes())
}

func appendBindMsg(dst *bytes.Buffer, portalName, stmtName string, args []driver.NamedValue) error {
	var p bytes.Buffer
	writeCString(&p, portalName)
	writeCString(&p, stmtName)

	var u16 [2]byte
	binary.BigEndian.PutUint16(u16[:], uint16(len(args)))
	p.Write(u16[:]) // N parameter format codes
	for _, a := range args {
		if _, isBytes := a.Value.([]byte); isBytes {
			binary.BigEndian.PutUint16(u16[:], 1) // binary format for bytea!
		} else {
			binary.BigEndian.PutUint16(u16[:], 0) // text format for exact scalar/decimal/timestamp fidelity
		}
		p.Write(u16[:])
	}

	binary.BigEndian.PutUint16(u16[:], uint16(len(args)))
	p.Write(u16[:]) // N parameter values

	var i32 [4]byte
	for _, a := range args {
		if a.Value == nil {
			binary.BigEndian.PutUint32(i32[:], 0xffffffff) // -1 NULL
			p.Write(i32[:])
			continue
		}
		rawBytes, err := encodePGParam(a.Value)
		if err != nil {
			return err
		}
		binary.BigEndian.PutUint32(i32[:], uint32(len(rawBytes)))
		p.Write(i32[:])
		p.Write(rawBytes)
	}

	// Request text format (0) for result columns (bytea hex `\x...` is decoded cleanly into fresh []byte)
	p.Write([]byte{0, 1, 0, 0})
	appendFramedMsg(dst, 'B', p.Bytes())
	return nil
}

func encodePGParam(val any) ([]byte, error) {
	switch v := val.(type) {
	case []byte:
		return v, nil // Sent with format=1 binary!
	case string:
		return []byte(v), nil
	case int64:
		return strconv.AppendInt(nil, v, 10), nil
	case float64:
		return strconv.AppendFloat(nil, v, 'g', -1, 64), nil
	case bool:
		if v {
			return []byte("t"), nil
		}
		return []byte("f"), nil
	case time.Time:
		return []byte(v.UTC().Format(time.RFC3339Nano)), nil
	default:
		return nil, newPGError("unsupported", "0A000", false, fmt.Sprintf("unsupported PG parameter type %T", val), nil)
	}
}

func appendDescribeMsg(dst *bytes.Buffer, kind byte, name string) {
	var p bytes.Buffer
	p.WriteByte(kind)
	writeCString(&p, name)
	appendFramedMsg(dst, 'D', p.Bytes())
}

func appendExecuteMsg(dst *bytes.Buffer, portalName string, maxRows uint32) {
	var p bytes.Buffer
	writeCString(&p, portalName)
	var m [4]byte
	binary.BigEndian.PutUint32(m[:], maxRows)
	p.Write(m[:])
	appendFramedMsg(dst, 'E', p.Bytes())
}

func appendSyncMsg(dst *bytes.Buffer) {
	appendFramedMsg(dst, 'S', nil)
}

func parsePGRowDescription(body []byte) []pgColDesc {
	if len(body) < 2 {
		return nil
	}
	count := int(binary.BigEndian.Uint16(body[0:2]))
	cols := make([]pgColDesc, 0, count)
	pos := 2
	for i := 0; i < count && pos < len(body); i++ {
		end := bytes.IndexByte(body[pos:], 0)
		if end < 0 {
			break
		}
		name := string(body[pos : pos+end])
		pos += end + 1
		if pos+18 > len(body) {
			break
		}
		oid := binary.BigEndian.Uint32(body[pos+6 : pos+10])
		fmtCode := binary.BigEndian.Uint16(body[pos+16 : pos+18])
		cols = append(cols, pgColDesc{name: name, oid: oid, format: fmtCode})
		pos += 18
	}
	return cols
}

func decodePGDataRow(body []byte, cols []pgColDesc, dest []driver.Value) error {
	if len(body) < 2 {
		return io.ErrUnexpectedEOF
	}
	count := int(binary.BigEndian.Uint16(body[0:2]))
	pos := 2
	for i := 0; i < count && i < len(dest); i++ {
		if pos+4 > len(body) {
			return io.ErrUnexpectedEOF
		}
		valLen := int(int32(binary.BigEndian.Uint32(body[pos : pos+4])))
		pos += 4
		if valLen < 0 {
			dest[i] = nil
			continue
		}
		if pos+valLen > len(body) {
			return io.ErrUnexpectedEOF
		}
		raw := body[pos : pos+valLen]
		pos += valLen

		var oid uint32
		if i < len(cols) {
			oid = cols[i].oid
		}
		val, err := decodePGColValue(raw, oid)
		if err != nil {
			return err
		}
		dest[i] = val
	}
	return nil
}

func decodePGColValue(raw []byte, oid uint32) (driver.Value, error) {
	s := string(raw)
	switch oid {
	case oidBool:
		return s == "t" || s == "true" || s == "1", nil
	case oidInt2, oidInt4, oidInt8:
		return strconv.ParseInt(s, 10, 64)
	case oidFloat4, oidFloat8:
		return strconv.ParseFloat(s, 64)
	case oidNumeric:
		// NEVER convert NUMERIC to float64! Return fresh []byte of exact digits.
		cp := make([]byte, len(raw))
		copy(cp, raw)
		return cp, nil
	case oidBytea:
		if bytes.HasPrefix(raw, []byte(`\x`)) {
			decoded := make([]byte, hex.DecodedLen(len(raw)-2))
			n, err := hex.Decode(decoded, raw[2:])
			if err != nil {
				return nil, err
			}
			return decoded[:n], nil
		}
		cp := make([]byte, len(raw))
		copy(cp, raw)
		return cp, nil
	case oidDate, oidTimestamp, oidTimestampTZ:
		for _, layout := range []string{
			time.RFC3339Nano,
			"2006-01-02 15:04:05.999999999Z07:00",
			"2006-01-02 15:04:05.999999999-07",
			"2006-01-02 15:04:05-07",
			"2006-01-02 15:04:05.999999999",
			"2006-01-02 15:04:05",
			"2006-01-02",
		} {
			if tm, err := time.Parse(layout, s); err == nil {
				return tm, nil
			}
		}
		return s, nil
	default:
		return s, nil
	}
}

func parsePGServerError(body []byte, fallbackCat string) *DriverError {
	var sev, code, msg string
	pos := 0
	for pos < len(body) {
		f := body[pos]
		pos++
		if f == 0 {
			break
		}
		end := bytes.IndexByte(body[pos:], 0)
		if end < 0 {
			break
		}
		val := string(body[pos : pos+end])
		pos += end + 1
		switch f {
		case 'S':
			sev = val
		case 'C':
			code = val
		case 'M':
			msg = val
		}
	}
	if msg == "" {
		msg = "PostgreSQL server error"
	}
	cat := fallbackCat
	if cat == "" {
		if strings.HasPrefix(code, "28") {
			cat = "auth"
		} else if code == "57014" {
			cat = "canceled"
		} else {
			cat = "server"
		}
	}
	return &DriverError{Category: cat, SQLState: code, Severity: sev, Message: msg}
}

func parseTagRows(tag string) int64 {
	fields := strings.Fields(tag)
	if len(fields) == 0 {
		return 0
	}
	n, err := strconv.ParseInt(fields[len(fields)-1], 10, 64)
	if err != nil {
		return 0
	}
	return n
}

func writeCString(b *bytes.Buffer, s string) {
	b.WriteString(s)
	b.WriteByte(0)
}

func computeMD5Password(user, password string, salt []byte) string {
	h1 := md5.Sum([]byte(password + user))
	hex1 := hex.EncodeToString(h1[:])
	var combined []byte
	combined = append(combined, hex1...)
	combined = append(combined, salt...)
	h2 := md5.Sum(combined)
	return "md5" + hex.EncodeToString(h2[:])
}

func hmacSum256(key, msg []byte) []byte {
	m := hmac.New(sha256.New, key)
	m.Write(msg)
	return m.Sum(nil)
}

func pbkdf2HMACSHA256(password, salt []byte, iter int) []byte {
	m := hmac.New(sha256.New, password)
	m.Write(salt)
	m.Write([]byte{0, 0, 0, 1})
	u := m.Sum(nil)
	out := make([]byte, len(u))
	copy(out, u)
	for i := 2; i <= iter; i++ {
		m.Reset()
		m.Write(u)
		u = m.Sum(nil)
		for j := range out {
			out[j] ^= u[j]
		}
	}
	return out
}

func toPGNamed(args []driver.Value) []driver.NamedValue {
	nv := make([]driver.NamedValue, len(args))
	for i, v := range args {
		nv[i] = driver.NamedValue{Ordinal: i + 1, Value: v}
	}
	return nv
}
