// Package postgres implements RawGo's pure-Go, zero-third-party-dependency
// PostgreSQL v3.0 Wire Protocol (`196608`) database/sql/driver, asynchronous
// LISTEN / NOTIFY Listener, and streaming COPY IN / COPY OUT engine.
//
// Capabilities:
//   - Authentication: RFC 5802 / RFC 7677 SCRAM-SHA-256 and SCRAM-SHA-256-PLUS
//     (RFC 5929 tls-server-end-point X.509 certificate channel binding), MD5,
//     and TLS-guarded CleartextPassword, with constant-time ServerSignature
//     verification and secret-redacted DSNs/diagnostics.
//   - Query Execution: Full Extended Query Protocol ('P', 'B', 'D', 'E', 'C', 'H', 'S')
//     with per-connection bounded LRU prepared-statement caching, native network-byte-order
//     binary wire codecs (formatCode = 1) across PostgreSQL scalar, NUMERIC base-10000,
//     UUID, JSON/JSONB, temporal, and 1D array OIDs, plus Simple Query ('Q') execution
//     for multi-statement scripts and aborted-transaction savepoint recovery.
//   - Resilience & Streaming: Out-of-band CancelRequest (80877102) with graceful
//     ReadyForQuery ('Z') resynchronization, real-time NotificationResponse ('A')
//     pub/sub Listener, and streaming COPY FROM STDIN / COPY TO STDOUT (text/CSV
//     and binary PGCOPY).
package postgres

import (
	"bufio"
	"bytes"
	"container/list"
	"context"
	"crypto/md5"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"database/sql/driver"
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
	DefaultMaxMessageBytes     = 32 * 1024 * 1024 // 32 MiB frame allocation cap
	MaxMessageBytesCap         = 64 * 1024 * 1024
	DefaultConnectTimeout      = 10 * time.Second
	DefaultMaxCachedStatements = 128

	cancelDrainGracePeriod = 500 * time.Millisecond

	pgProtocolVersion30 uint32 = 196608   // (3 << 16) | 0
	pgSSLRequestCode    uint32 = 80877103 // (1234 << 16) | 5679
	pgCancelRequestCode uint32 = 80877102 // (1234 << 16) | 5678
)

// Config configures the RawGo PostgreSQL v3.0 wire driver.
type Config struct {
	Host                  string
	Port                  string
	User                  string
	Password              string
	Database              string
	SSLMode               SSLMode
	ChannelBinding        ChannelBindingMode
	TLSConfig             *tls.Config
	CAFile                string
	CertFile              string
	KeyFile               string
	ServerName            string
	AllowCleartextNoTLS   bool
	ConnectTimeout        time.Duration
	ReadTimeout           time.Duration
	WriteTimeout          time.Duration
	MaxMessageBytes       int
	PreferBinaryProtocol  bool
	DisableBinaryProtocol bool
	PreferSimpleProtocol  bool
	MaxCachedStatements   int
	DisableStatementCache bool
	ApplicationName       string
	Loc                   *time.Location
}

func DefaultConfig() Config {
	return Config{
		Host:                 "127.0.0.1",
		Port:                 "5432",
		User:                 "postgres",
		Database:             "postgres",
		SSLMode:              SSLModeVerifyFull,
		ChannelBinding:       ChannelBindingPrefer,
		ConnectTimeout:       DefaultConnectTimeout,
		MaxMessageBytes:      DefaultMaxMessageBytes,
		PreferBinaryProtocol: true,
		MaxCachedStatements:  DefaultMaxCachedStatements,
		Loc:                  time.UTC,
	}
}

// RedactedDSN returns a canonical PostgreSQL URL with Password scrubbed to [REDACTED].
// It never exposes passwords, SASL proofs, or TLS private-key material.
func (c Config) RedactedDSN() string {
	host := c.Host
	if strings.TrimSpace(host) == "" {
		host = "127.0.0.1"
	}
	port := c.Port
	if strings.TrimSpace(port) == "" {
		port = "5432"
	}
	sslMode := c.SSLMode
	if sslMode == "" {
		sslMode = SSLModeVerifyFull
	}
	cb := c.ChannelBinding
	if cb == "" {
		cb = ChannelBindingPrefer
	}

	var userPart string
	if c.User != "" {
		escapedUser := url.PathEscape(c.User)
		if c.Password != "" {
			userPart = escapedUser + ":[REDACTED]@"
		} else {
			userPart = escapedUser + "@"
		}
	} else if c.Password != "" {
		userPart = ":[REDACTED]@"
	}

	q := url.Values{}
	q.Set("sslmode", string(sslMode))
	q.Set("channel_binding", string(cb))
	if c.ApplicationName != "" {
		q.Set("application_name", c.ApplicationName)
	}
	return fmt.Sprintf("postgres://%s%s/%s?%s",
		userPart,
		net.JoinHostPort(host, port),
		url.PathEscape(c.Database),
		q.Encode(),
	)
}

// Redacted is an alias for RedactedDSN matching github.com/ericsonweah/rawgo/primitives/sql/mysql.Config.Redacted.
func (c Config) Redacted() string {
	return c.RedactedDSN()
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
	if c.Loc == nil {
		c.Loc = time.UTC
	}
	if c.DisableBinaryProtocol {
		c.PreferBinaryProtocol = false
	} else if !c.PreferBinaryProtocol {
		// Enable binary wire protocol by default in Extended Query mode unless explicitly disabled.
		c.PreferBinaryProtocol = true
	}
	if c.DisableStatementCache || c.MaxCachedStatements < 0 {
		c.MaxCachedStatements = 0
	} else if c.MaxCachedStatements == 0 {
		c.MaxCachedStatements = DefaultMaxCachedStatements
	}

	switch c.SSLMode {
	case "":
		c.SSLMode = SSLModeVerifyFull
	case SSLModeDisable, SSLModeVerifyCA, SSLModeVerifyFull, SSLModeInsecureSkipVerify:
	default:
		return newPGError("tls", "", false, fmt.Sprintf("unsupported sslmode %q (supported: disable, verify-ca, verify-full, insecure-skip-verify)", c.SSLMode), nil)
	}

	switch c.ChannelBinding {
	case "":
		c.ChannelBinding = ChannelBindingPrefer
	case ChannelBindingPrefer, ChannelBindingRequire, ChannelBindingDisable:
	default:
		return newPGError("config", "", false, fmt.Sprintf("unsupported channel_binding %q (supported: prefer, require, disable)", c.ChannelBinding), nil)
	}
	if c.ChannelBinding == ChannelBindingRequire && c.SSLMode == SSLModeDisable {
		return newPGError("tls", "", false, "channel_binding=require cannot be used with sslmode=disable", nil)
	}
	return nil
}

// ParseDSN parses `postgres://` / `postgresql://` URLs or `host=... port=...` key-value DSNs.
// Note: `sslmode=prefer` and `sslmode=allow` are explicitly rejected to prevent silent TLS downgrade;
// `sslmode=require` without CA verification requires explicit `sslmode=insecure-skip-verify` or `verify-ca`.
// ParseDSN never echoes passwords or secret tokens in returned errors.
func ParseDSN(dsn string) (Config, error) {
	cfg := DefaultConfig()
	s := strings.TrimSpace(dsn)
	if s == "" {
		return cfg, newPGError("config", "", false, "empty PostgreSQL DSN", nil)
	}

	if strings.HasPrefix(s, "postgres://") || strings.HasPrefix(s, "postgresql://") {
		u, err := url.Parse(s)
		if err != nil {
			// Never attach url.Error directly because url.Error echoes the raw URL including password!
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
					cfg.Password = ""
					return cfg, err
				}
			}
		}
	} else {
		tokens, err := splitKeyValueDSN(s)
		if err != nil {
			cfg.Password = ""
			return cfg, err
		}
		for _, kv := range tokens {
			if err := applyPGParam(&cfg, kv[0], kv[1]); err != nil {
				cfg.Password = ""
				return cfg, err
			}
		}
	}

	if err := cfg.Validate(); err != nil {
		cfg.Password = ""
		return cfg, err
	}
	return cfg, nil
}

// splitKeyValueDSN parses libpq-style `key=value` pairs (supporting single-quoted values with spaces)
// without ever echoing secret token values in syntax errors.
func splitKeyValueDSN(s string) ([][2]string, error) {
	var out [][2]string
	i := 0
	n := len(s)
	for i < n {
		for i < n && (s[i] == ' ' || s[i] == '\t' || s[i] == '\n' || s[i] == '\r') {
			i++
		}
		if i >= n {
			break
		}
		keyStart := i
		for i < n && s[i] != '=' && s[i] != ' ' && s[i] != '\t' {
			i++
		}
		key := strings.TrimSpace(s[keyStart:i])
		for i < n && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if key == "" || i >= n || s[i] != '=' {
			return nil, newPGError("config", "", false, "invalid PostgreSQL key=value DSN syntax (missing '=')", nil)
		}
		i++ // skip '='
		for i < n && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		var val string
		if i < n && (s[i] == '\'' || s[i] == '"') {
			quote := s[i]
			i++
			var sb strings.Builder
			closed := false
			for i < n {
				if s[i] == '\\' && i+1 < n {
					i++
					sb.WriteByte(s[i])
					i++
					continue
				}
				if s[i] == quote {
					closed = true
					i++
					break
				}
				sb.WriteByte(s[i])
				i++
			}
			if !closed {
				return nil, newPGError("config", "", false, fmt.Sprintf("unterminated quoted value for DSN key %q", key), nil)
			}
			val = sb.String()
		} else {
			valStart := i
			for i < n && s[i] != ' ' && s[i] != '\t' && s[i] != '\n' && s[i] != '\r' {
				i++
			}
			val = s[valStart:i]
		}
		out = append(out, [2]string{key, val})
	}
	return out, nil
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
	case "channel_binding":
		switch strings.ToLower(val) {
		case "prefer":
			cfg.ChannelBinding = ChannelBindingPrefer
		case "require":
			cfg.ChannelBinding = ChannelBindingRequire
		case "disable":
			cfg.ChannelBinding = ChannelBindingDisable
		default:
			return newPGError("config", "", false, fmt.Sprintf("unsupported channel_binding %q (supported: prefer, require, disable)", val), nil)
		}
	case "sslrootcert":
		cfg.CAFile = val
	case "sslcert":
		cfg.CertFile = val
	case "sslkey":
		cfg.KeyFile = val
	case "sslservername", "servername":
		cfg.ServerName = val
	case "connect_timeout":
		sec, err := strconv.Atoi(val)
		if err != nil || sec <= 0 {
			return newPGError("config", "", false, "invalid connect_timeout", nil)
		}
		cfg.ConnectTimeout = time.Duration(sec) * time.Second
	case "read_timeout":
		d, err := parseSecondsOrDuration(val)
		if err != nil || d < 0 {
			return newPGError("config", "", false, "invalid read_timeout", nil)
		}
		cfg.ReadTimeout = d
	case "write_timeout":
		d, err := parseSecondsOrDuration(val)
		if err != nil || d < 0 {
			return newPGError("config", "", false, "invalid write_timeout", nil)
		}
		cfg.WriteTimeout = d
	case "allow_cleartext_no_tls":
		b, err := strconv.ParseBool(val)
		if err != nil {
			return newPGError("config", "", false, "invalid allow_cleartext_no_tls", nil)
		}
		cfg.AllowCleartextNoTLS = b
	case "prefer_binary", "binary_parameters":
		b, err := parseYesNoBool(val)
		if err != nil {
			return newPGError("config", "", false, fmt.Sprintf("invalid %s value", key), nil)
		}
		cfg.PreferBinaryProtocol = b
		cfg.DisableBinaryProtocol = !b
	case "prefer_simple_protocol":
		b, err := parseYesNoBool(val)
		if err != nil {
			return newPGError("config", "", false, "invalid prefer_simple_protocol", nil)
		}
		cfg.PreferSimpleProtocol = b
	case "max_cached_statements", "statement_cache_capacity":
		n, err := strconv.Atoi(val)
		if err != nil || n < 0 {
			return newPGError("config", "", false, fmt.Sprintf("invalid %s value", key), nil)
		}
		if n == 0 {
			cfg.MaxCachedStatements = 0
			cfg.DisableStatementCache = true
		} else {
			cfg.MaxCachedStatements = n
			cfg.DisableStatementCache = false
		}
	case "application_name":
		cfg.ApplicationName = val
	case "timezone":
		loc, err := time.LoadLocation(val)
		if err != nil {
			return newPGError("config", "", false, fmt.Sprintf("invalid timezone %q", val), nil)
		}
		cfg.Loc = loc
	}
	return nil
}

func parseYesNoBool(val string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(val)) {
	case "1", "t", "true", "yes", "on":
		return true, nil
	case "0", "f", "false", "no", "off":
		return false, nil
	default:
		return false, errors.New("invalid boolean")
	}
}

func parseSecondsOrDuration(val string) (time.Duration, error) {
	if sec, err := strconv.Atoi(val); err == nil {
		return time.Duration(sec) * time.Second, nil
	}
	return time.ParseDuration(val)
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
	Category   string
	SQLState   string
	Severity   string
	Uncertain  bool
	Message    string
	Detail     string
	Hint       string
	Constraint string
	Table      string
	Column     string
	Cause      error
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

	var cache *pgStmtCache
	if c.cfg.MaxCachedStatements > 0 {
		cache = newPGStmtCache(c.cfg.MaxCachedStatements)
	}

	pc := &pgConn{
		cfg:       c.cfg,
		netConn:   rawConn,
		rd:        bufio.NewReaderSize(rawConn, 32*1024),
		txStatus:  'I',
		stmtCache: cache,
	}
	watch := pc.startWatch(dialCtx, false)
	err = pc.handshake(dialCtx)
	watch.stop()
	if err != nil {
		_ = rawConn.Close()
		return nil, pc.scrubSecretError(err)
	}
	return pc, nil
}

// ============================================================================
// Bounded Per-Connection LRU Prepared-Statement Cache
// ============================================================================

type pgCachedStmt struct {
	query     string
	name      string
	paramOIDs []uint32
	cols      []pgColDesc
}

type pgStmtCache struct {
	capacity int
	order    *list.List
	items    map[string]*list.Element
}

func newPGStmtCache(capacity int) *pgStmtCache {
	return &pgStmtCache{
		capacity: capacity,
		order:    list.New(),
		items:    make(map[string]*list.Element, capacity),
	}
}

func (sc *pgStmtCache) get(query string) (*pgCachedStmt, bool) {
	if sc == nil || sc.capacity <= 0 {
		return nil, false
	}
	el, ok := sc.items[query]
	if !ok {
		return nil, false
	}
	sc.order.MoveToFront(el)
	return el.Value.(*pgCachedStmt), true
}

func (sc *pgStmtCache) evictIfFull() string {
	if sc == nil || sc.capacity <= 0 || sc.order.Len() < sc.capacity {
		return ""
	}
	back := sc.order.Back()
	if back == nil {
		return ""
	}
	victim := back.Value.(*pgCachedStmt)
	sc.order.Remove(back)
	delete(sc.items, victim.query)
	return victim.name
}

func (sc *pgStmtCache) put(entry *pgCachedStmt) {
	if sc == nil || sc.capacity <= 0 {
		return
	}
	if el, exists := sc.items[entry.query]; exists {
		el.Value = entry
		sc.order.MoveToFront(el)
		return
	}
	el := sc.order.PushFront(entry)
	sc.items[entry.query] = el
}

func (sc *pgStmtCache) remove(query string) string {
	if sc == nil {
		return ""
	}
	el, ok := sc.items[query]
	if !ok {
		return ""
	}
	entry := el.Value.(*pgCachedStmt)
	sc.order.Remove(el)
	delete(sc.items, query)
	return entry.name
}

func (sc *pgStmtCache) clear() {
	if sc == nil {
		return
	}
	sc.order.Init()
	clear(sc.items)
}

func (sc *pgStmtCache) len() int {
	if sc == nil {
		return 0
	}
	return sc.order.Len()
}

// CachedStatementCount returns the number of statements currently cached in the
// per-connection LRU statement cache on a pinned *sql.Conn, *rawsql.Conn, or driver.Conn.
func CachedStatementCount(conn any) (int, error) {
	var count int
	err := withPGConn(context.Background(), conn, func(pc *pgConn) error {
		pc.mu.Lock()
		count = pc.stmtCache.len()
		pc.mu.Unlock()
		return nil
	})
	return count, err
}

// ============================================================================
// pgConn — PostgreSQL v3 Wire Connection
// ============================================================================

type pgConn struct {
	mu            sync.Mutex
	cfg           Config
	netConn       net.Conn
	rd            *bufio.Reader
	isTLS         bool
	backendPID    uint32
	secretKey     uint32
	txStatus      byte // 'I' idle, 'T' in tx, 'E' failed tx
	inTx          bool
	bytesSent     bool
	stmtCounter   uint64
	stmtCache     *pgStmtCache
	activeRows    *pgRows
	notifications []Notification
	poisoned      atomic.Bool
	closed        atomic.Bool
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

// BackendPID returns the PostgreSQL backend process ID reported in BackendKeyData ('K').
func (c *pgConn) BackendPID() uint32 {
	return c.backendPID
}

// DrainNotifications extracts and clears any NotificationResponse ('A') events buffered on c.
func (c *pgConn) DrainNotifications() []Notification {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.drainNotificationsLocked()
}

func (c *pgConn) drainNotificationsLocked() []Notification {
	if len(c.notifications) == 0 {
		return nil
	}
	out := make([]Notification, len(c.notifications))
	copy(out, c.notifications)
	clear(c.notifications)
	c.notifications = c.notifications[:0]
	return out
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
	return checkPGNamedValue(nv)
}

func checkPGNamedValue(nv *driver.NamedValue) error {
	if nv.Name != "" {
		return newPGError("unsupported", "0A000", false, "named SQL parameters are not supported; use $1..$N or Rebind", nil)
	}
	if nv.Value == nil {
		return nil
	}
	// Preserve postgres.UUID as [16]byte for native 16-byte binary UUID encoding.
	if u, isUUID := nv.Value.(UUID); isUUID {
		nv.Value = [16]byte(u)
		return nil
	}
	if uPtr, isUUIDPtr := nv.Value.(*UUID); isUUIDPtr {
		if uPtr == nil {
			nv.Value = nil
			return nil
		}
		nv.Value = [16]byte(*uPtr)
		return nil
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
	case nil, int64, float64, bool, []byte, string, time.Time, [16]byte:
		return nil
	case int:
		nv.Value = int64(v)
		return nil
	case int32:
		nv.Value = int64(v)
		return nil
	case int16:
		nv.Value = int64(v)
		return nil
	case int8:
		nv.Value = int64(v)
		return nil
	case uint32:
		nv.Value = int64(v)
		return nil
	case uint16:
		nv.Value = int64(v)
		return nil
	case uint8:
		nv.Value = int64(v)
		return nil
	case uint:
		nv.Value = strconv.FormatUint(uint64(v), 10)
		return nil
	case uint64:
		nv.Value = strconv.FormatUint(v, 10)
		return nil
	case float32:
		nv.Value = float64(v)
		return nil
	case []bool, []*bool,
		[]int16, []*int16,
		[]int32, []*int32,
		[]int, []*int,
		[]int64, []*int64,
		[]float32, []*float32,
		[]float64, []*float64,
		[]string, []*string:
		return nil
	default:
		return driver.ErrSkip
	}
}

func (c *pgConn) Ping(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.pingLocked(ctx)
}

func (c *pgConn) pingLocked(ctx context.Context) error {
	if !c.IsValid() {
		return driver.ErrBadConn
	}
	c.bytesSent = false
	watch := c.startWatch(ctx, false)
	defer watch.stop()
	// Empty Sync ('S') round-trip -> ReadyForQuery ('Z')
	if err := c.writeMsg('S', nil); err != nil {
		c.poisoned.Store(true)
		return driver.ErrBadConn
	}
	typ, body, err := c.readMsg()
	if err != nil || typ != 'Z' || len(body) < 1 {
		c.poisoned.Store(true)
		if ctx != nil && ctx.Err() != nil {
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
	if c.stmtCache != nil {
		c.stmtCache.clear()
	}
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
	if c.cfg.ApplicationName != "" {
		writeCString(&startup, "application_name")
		writeCString(&startup, sanitizeNoNUL(c.cfg.ApplicationName))
	}
	startup.WriteByte(0)

	var lenHdr [4]byte
	binary.BigEndian.PutUint32(lenHdr[:], uint32(startup.Len()+4))
	if err := c.writeRaw(lenHdr[:]); err != nil {
		return err
	}
	if err := c.writeRaw(startup.Bytes()); err != nil {
		return err
	}

	completedSASLPlus := false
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
				if c.cfg.ChannelBinding == ChannelBindingRequire && !completedSASLPlus {
					return newPGError("auth", "28000", false, "channel_binding=require rejected unauthenticated/non-SCRAM-PLUS server login", nil)
				}
			case 3: // CleartextPassword
				if c.cfg.ChannelBinding == ChannelBindingRequire {
					return newPGError("auth", "28000", false, "channel_binding=require rejected CleartextPassword downgrade", nil)
				}
				if !c.isTLS && !c.cfg.AllowCleartextNoTLS {
					return newPGError("auth", "28000", false, "refusing CleartextPassword authentication over unencrypted TCP", nil)
				}
				var pw bytes.Buffer
				writeCString(&pw, c.cfg.Password)
				err := c.writeMsg('p', pw.Bytes())
				clear(pw.Bytes())
				if err != nil {
					return c.scrubSecretError(err)
				}
			case 5: // MD5Password
				if c.cfg.ChannelBinding == ChannelBindingRequire {
					return newPGError("auth", "28000", false, "channel_binding=require rejected MD5Password downgrade", nil)
				}
				if len(body) < 8 {
					return newPGError("protocol", "08P01", false, "short MD5 salt", nil)
				}
				var pw bytes.Buffer
				writeCString(&pw, computeMD5Password(c.cfg.User, c.cfg.Password, body[4:8]))
				if err := c.writeMsg('p', pw.Bytes()); err != nil {
					return c.scrubSecretError(err)
				}
			case 10: // SASL (SCRAM-SHA-256 / SCRAM-SHA-256-PLUS)
				if err := c.performSCRAM(body[4:]); err != nil {
					return c.scrubSecretError(err)
				}
				if c.cfg.ChannelBinding == ChannelBindingRequire {
					completedSASLPlus = true
				}
			default:
				return newPGError("unsupported", "0A000", false, fmt.Sprintf("unsupported PostgreSQL auth code %d", code), nil)
			}
		case 'K': // BackendKeyData (for out-of-band CancelRequest 80877102!)
			if len(body) >= 8 {
				c.backendPID = binary.BigEndian.Uint32(body[0:4])
				c.secretKey = binary.BigEndian.Uint32(body[4:8])
			}
		case 'S', 'N':
			// ParameterStatus, NoticeResponse
		case 'E':
			return c.scrubSecretError(parsePGServerError(body, "auth"))
		case 'Z':
			c.updateTxStatusLocked(body)
			return nil
		default:
			return newPGError("protocol", "08P01", false, fmt.Sprintf("unexpected startup message '%c'", typ), nil)
		}
	}
}

// ============================================================================
// Extended Query ('P','B','D','E','C','H','S') + Simple Query ('Q') Execution
// ============================================================================

func (c *pgConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.ensureReadyLocked(ctx); err != nil {
		return nil, err
	}
	mutating := isMutatingPGSQL(query)
	if len(args) == 0 && (c.cfg.PreferSimpleProtocol || shouldUseSimpleQuery(query)) {
		if isSessionResetSQL(query) && c.stmtCache != nil {
			c.stmtCache.clear()
		}
		return c.execSimpleLocked(ctx, query, mutating)
	}
	return c.execExtendedLocked(ctx, "", query, args, mutating)
}

func (c *pgConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.ensureReadyLocked(ctx); err != nil {
		return nil, err
	}
	if len(args) == 0 && (c.cfg.PreferSimpleProtocol || shouldUseSimpleQuery(query)) {
		return c.querySimpleLocked(ctx, query)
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
	paramOIDs, cols, err := c.parseAndDescribeLocked(ctx, "", stmtName, query)
	if err != nil {
		return nil, err
	}
	numParams := -1
	if paramOIDs != nil {
		numParams = len(paramOIDs)
	}
	return &pgStmt{
		conn:      c,
		name:      stmtName,
		query:     query,
		numParams: numParams,
		paramOIDs: paramOIDs,
		cols:      cols,
	}, nil
}

func (c *pgConn) getOrPrepareCachedLocked(ctx context.Context, query string) (*pgCachedStmt, error) {
	if c.stmtCache == nil || c.stmtCache.capacity <= 0 {
		return nil, nil
	}
	// If inside a failed transaction block ('E'), never attempt Parse; let caller receive 25P02 cleanly.
	if c.txStatus == 'E' {
		return nil, nil
	}
	if entry, ok := c.stmtCache.get(query); ok {
		return entry, nil
	}

	c.stmtCounter++
	stmtName := fmt.Sprintf("rawgo_c_%d", c.stmtCounter)
	evictedName := c.stmtCache.evictIfFull()

	paramOIDs, cols, err := c.parseAndDescribeLocked(ctx, evictedName, stmtName, query)
	if err != nil {
		return nil, err
	}
	entry := &pgCachedStmt{
		query:     query,
		name:      stmtName,
		paramOIDs: paramOIDs,
		cols:      cols,
	}
	c.stmtCache.put(entry)
	return entry, nil
}

func (c *pgConn) parseAndDescribeLocked(ctx context.Context, closeEvictedName, stmtName, query string) ([]uint32, []pgColDesc, error) {
	var batch bytes.Buffer
	if closeEvictedName != "" {
		appendCloseMsg(&batch, 'S', closeEvictedName)
	}
	appendParseMsg(&batch, stmtName, query)
	appendDescribeMsg(&batch, 'S', stmtName)
	appendSyncMsg(&batch)

	c.bytesSent = false
	watch := c.startWatch(ctx, true)

	if err := c.writeRaw(batch.Bytes()); err != nil {
		watch.stop()
		if !c.bytesSent && !c.inTx {
			return nil, nil, driver.ErrBadConn
		}
		return nil, nil, attachPGCtxOutcome(ctx, false, err)
	}

	var paramOIDs []uint32
	var cols []pgColDesc
	var serverErr error
	for {
		typ, body, err := c.readMsg()
		if err != nil {
			drainedErr := c.finishWatchOrDrainLocked(ctx, watch)
			if drainedErr != nil {
				return nil, nil, attachPGCtxOutcome(ctx, false, drainedErr)
			}
			return nil, nil, attachPGCtxOutcome(ctx, false, err)
		}
		switch typ {
		case '3': // CloseComplete
		case '1': // ParseComplete
		case 't': // ParameterDescription
			paramOIDs = parsePGParameterDescription(body)
		case 'T': // RowDescription
			cols = parsePGRowDescription(body)
		case 'n': // NoData
		case 'N', 'S':
		case 'E':
			srvErr := parsePGServerError(body, "")
			c.maybePoisonOnServerError(srvErr)
			serverErr = srvErr
		case 'Z':
			watch.stop()
			c.updateTxStatusLocked(body)
			if serverErr != nil {
				return nil, nil, attachPGCtxOutcome(ctx, false, serverErr)
			}
			if watch.canceled.Load() && ctx != nil && ctx.Err() != nil {
				return nil, nil, ctx.Err()
			}
			return paramOIDs, cols, nil
		}
	}
}

func (c *pgConn) execExtendedLocked(ctx context.Context, stmtName, query string, args []driver.NamedValue, mutating bool) (driver.Result, error) {
	var paramOIDs []uint32
	var cols []pgColDesc
	cachedQueryKey := ""

	if stmtName == "" && c.stmtCache != nil && c.stmtCache.capacity > 0 && c.txStatus != 'E' {
		entry, err := c.getOrPrepareCachedLocked(ctx, query)
		if err != nil {
			return nil, err
		}
		if entry != nil {
			stmtName = entry.name
			paramOIDs = entry.paramOIDs
			cols = entry.cols
			cachedQueryKey = query
		}
	}

	res, err := c.execExtendedWithMetaLocked(ctx, stmtName, query, args, paramOIDs, cols, mutating)
	if err != nil && cachedQueryKey != "" && shouldEvictCachedPlan(err) {
		c.stmtCache.remove(cachedQueryKey)
	}
	return res, err
}

func (c *pgConn) execExtendedWithMetaLocked(
	ctx context.Context,
	stmtName, query string,
	args []driver.NamedValue,
	paramOIDs []uint32,
	cols []pgColDesc,
	mutating bool,
) (driver.Result, error) {
	var batch bytes.Buffer
	if stmtName == "" {
		appendParseMsg(&batch, "", query)
	}
	resFormats := buildResultFormatCodes(cols, c.cfg.PreferBinaryProtocol)
	if err := appendBindMsgWithMeta(&batch, "", stmtName, args, paramOIDs, resFormats, c.cfg.PreferBinaryProtocol, c.cfg.Loc); err != nil {
		return nil, err
	}
	appendExecuteMsg(&batch, "", 0)
	appendSyncMsg(&batch)

	c.bytesSent = false
	watch := c.startWatch(ctx, true)

	if err := c.writeRaw(batch.Bytes()); err != nil {
		watch.stop()
		if !c.bytesSent && !c.inTx {
			return nil, driver.ErrBadConn
		}
		return nil, attachPGCtxOutcome(ctx, mutating, err)
	}

	var cmdTag string
	var serverErr error
	for {
		typ, body, err := c.readMsg()
		if err != nil {
			drainedErr := c.finishWatchOrDrainLocked(ctx, watch)
			if drainedErr != nil {
				return nil, attachPGCtxOutcome(ctx, mutating, drainedErr)
			}
			return nil, attachPGCtxOutcome(ctx, mutating, err)
		}
		switch typ {
		case '1', '2', 'D', 'T', 'n', 'N', 'S':
		case 'C': // CommandComplete
			cmdTag = extractCString(body)
		case 'E':
			srvErr := parsePGServerError(body, "")
			c.maybePoisonOnServerError(srvErr)
			serverErr = srvErr
		case 'Z':
			watch.stop()
			c.updateTxStatusLocked(body)
			if serverErr != nil {
				return nil, attachPGCtxOutcome(ctx, mutating, serverErr)
			}
			if watch.canceled.Load() && ctx != nil && ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return driver.RowsAffected(parseTagRows(cmdTag)), nil
		}
	}
}

func (c *pgConn) queryExtendedLocked(ctx context.Context, stmtName, query string, args []driver.NamedValue) (driver.Rows, error) {
	var paramOIDs []uint32
	var cols []pgColDesc
	cachedQueryKey := ""

	if stmtName == "" && c.stmtCache != nil && c.stmtCache.capacity > 0 && c.txStatus != 'E' {
		entry, err := c.getOrPrepareCachedLocked(ctx, query)
		if err != nil {
			return nil, err
		}
		if entry != nil {
			stmtName = entry.name
			paramOIDs = entry.paramOIDs
			cols = entry.cols
			cachedQueryKey = query
		}
	}

	rows, err := c.queryExtendedWithMetaLocked(ctx, stmtName, query, args, paramOIDs, cols)
	if err != nil && cachedQueryKey != "" && shouldEvictCachedPlan(err) {
		c.stmtCache.remove(cachedQueryKey)
	}
	return rows, err
}

func (c *pgConn) queryExtendedWithMetaLocked(
	ctx context.Context,
	stmtName, query string,
	args []driver.NamedValue,
	paramOIDs []uint32,
	knownCols []pgColDesc,
) (driver.Rows, error) {
	mutating := isMutatingPGSQL(query)
	var batch bytes.Buffer
	if stmtName == "" {
		appendParseMsg(&batch, "", query)
	}
	resFormats := buildResultFormatCodes(knownCols, c.cfg.PreferBinaryProtocol)
	if err := appendBindMsgWithMeta(&batch, "", stmtName, args, paramOIDs, resFormats, c.cfg.PreferBinaryProtocol, c.cfg.Loc); err != nil {
		return nil, err
	}
	appendDescribeMsg(&batch, 'P', "")
	appendExecuteMsg(&batch, "", 0)
	appendSyncMsg(&batch)

	c.bytesSent = false
	watch := c.startWatch(ctx, true)

	if err := c.writeRaw(batch.Bytes()); err != nil {
		watch.stop()
		if !c.bytesSent && !c.inTx {
			return nil, driver.ErrBadConn
		}
		return nil, attachPGCtxOutcome(ctx, mutating, err)
	}

	var serverErr error
	for {
		typ, body, err := c.readMsg()
		if err != nil {
			drainedErr := c.finishWatchOrDrainLocked(ctx, watch)
			if drainedErr != nil {
				return nil, attachPGCtxOutcome(ctx, mutating, drainedErr)
			}
			return nil, attachPGCtxOutcome(ctx, mutating, err)
		}
		switch typ {
		case '1', '2', 'N', 'S':
			// ParseComplete, BindComplete, Notice, ParameterStatus
		case 'T': // RowDescription — return streaming pgRows unless ctx already canceled!
			if watch.canceled.Load() && ctx != nil && ctx.Err() != nil {
				// Context canceled right as RowDescription arrived; drain portal to ReadyForQuery cleanly.
				drainedErr := c.drainCanceledStreamLocked(watch)
				watch.stop()
				if drainedErr != nil {
					return nil, attachPGCtxOutcome(ctx, mutating, drainedErr)
				}
				return nil, ctx.Err()
			}
			watch.stop()
			cols := parsePGRowDescription(body)
			rows := &pgRows{conn: c, cols: cols, queryCtx: ctx, mutating: mutating}
			c.activeRows = rows
			return rows, nil
		case 'n': // NoData
		case 'C': // CommandComplete with no RowDescription
		case 'E':
			srvErr := parsePGServerError(body, "")
			c.maybePoisonOnServerError(srvErr)
			serverErr = srvErr
		case 'Z':
			watch.stop()
			c.updateTxStatusLocked(body)
			if serverErr != nil {
				return nil, attachPGCtxOutcome(ctx, mutating, serverErr)
			}
			if watch.canceled.Load() && ctx != nil && ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return &pgRows{conn: c, done: true}, nil
		}
	}
}

// execSimpleLocked executes a zero-parameter SQL command using PostgreSQL's Simple Query ('Q')
// protocol. Used for transaction/savepoint control (allowing ROLLBACK TO SAVEPOINT when txStatus == 'E'),
// LISTEN / UNLISTEN, multi-statement DDL scripts, and PreferSimpleProtocol mode.
func (c *pgConn) execSimpleLocked(ctx context.Context, query string, mutating bool) (driver.Result, error) {
	if strings.IndexByte(query, 0) >= 0 {
		return nil, newPGError("protocol", "22021", false, "PostgreSQL query cannot contain NUL byte", nil)
	}
	var payload bytes.Buffer
	writeCString(&payload, query)

	c.bytesSent = false
	watch := c.startWatch(ctx, true)

	if err := c.writeMsg('Q', payload.Bytes()); err != nil {
		watch.stop()
		if !c.bytesSent && !c.inTx {
			return nil, driver.ErrBadConn
		}
		return nil, attachPGCtxOutcome(ctx, mutating, err)
	}

	var cmdTag string
	var serverErr error
	for {
		typ, body, err := c.readMsg()
		if err != nil {
			drainedErr := c.finishWatchOrDrainLocked(ctx, watch)
			if drainedErr != nil {
				return nil, attachPGCtxOutcome(ctx, mutating, drainedErr)
			}
			return nil, attachPGCtxOutcome(ctx, mutating, err)
		}
		switch typ {
		case 'I', 'T', 'D', 'N', 'S':
		case 'C':
			cmdTag = extractCString(body)
		case 'E':
			srvErr := parsePGServerError(body, "")
			c.maybePoisonOnServerError(srvErr)
			if serverErr == nil {
				serverErr = srvErr
			}
		case 'Z':
			watch.stop()
			c.updateTxStatusLocked(body)
			if serverErr != nil {
				return nil, attachPGCtxOutcome(ctx, mutating, serverErr)
			}
			if watch.canceled.Load() && ctx != nil && ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return driver.RowsAffected(parseTagRows(cmdTag)), nil
		}
	}
}

func (c *pgConn) querySimpleLocked(ctx context.Context, query string) (driver.Rows, error) {
	if strings.IndexByte(query, 0) >= 0 {
		return nil, newPGError("protocol", "22021", false, "PostgreSQL query cannot contain NUL byte", nil)
	}
	mutating := isMutatingPGSQL(query)
	var payload bytes.Buffer
	writeCString(&payload, query)

	c.bytesSent = false
	watch := c.startWatch(ctx, true)

	if err := c.writeMsg('Q', payload.Bytes()); err != nil {
		watch.stop()
		if !c.bytesSent && !c.inTx {
			return nil, driver.ErrBadConn
		}
		return nil, attachPGCtxOutcome(ctx, mutating, err)
	}

	var serverErr error
	for {
		typ, body, err := c.readMsg()
		if err != nil {
			drainedErr := c.finishWatchOrDrainLocked(ctx, watch)
			if drainedErr != nil {
				return nil, attachPGCtxOutcome(ctx, mutating, drainedErr)
			}
			return nil, attachPGCtxOutcome(ctx, mutating, err)
		}
		switch typ {
		case 'I', 'C', 'N', 'S':
		case 'T':
			if watch.canceled.Load() && ctx != nil && ctx.Err() != nil {
				drainedErr := c.drainCanceledStreamLocked(watch)
				watch.stop()
				if drainedErr != nil {
					return nil, attachPGCtxOutcome(ctx, mutating, drainedErr)
				}
				return nil, ctx.Err()
			}
			watch.stop()
			cols := parsePGRowDescription(body)
			rows := &pgRows{conn: c, cols: cols, queryCtx: ctx, mutating: mutating}
			c.activeRows = rows
			return rows, nil
		case 'E':
			srvErr := parsePGServerError(body, "")
			c.maybePoisonOnServerError(srvErr)
			if serverErr == nil {
				serverErr = srvErr
			}
		case 'Z':
			watch.stop()
			c.updateTxStatusLocked(body)
			if serverErr != nil {
				return nil, attachPGCtxOutcome(ctx, mutating, serverErr)
			}
			if watch.canceled.Load() && ctx != nil && ctx.Err() != nil {
				return nil, ctx.Err()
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

	if _, err := c.execSimpleLocked(ctx, beginSQL, false); err != nil {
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
	_, err := t.conn.execSimpleLocked(context.Background(), "COMMIT", true)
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
	_, err := t.conn.execSimpleLocked(context.Background(), "ROLLBACK", false)
	t.conn.inTx = false
	if err != nil && t.conn.txStatus != 'I' {
		t.conn.poisoned.Store(true)
	}
	return err
}

type pgStmt struct {
	conn      *pgConn
	name      string
	query     string
	numParams int
	paramOIDs []uint32
	cols      []pgColDesc
	closed    bool
}

var (
	_ driver.Stmt              = (*pgStmt)(nil)
	_ driver.StmtExecContext   = (*pgStmt)(nil)
	_ driver.StmtQueryContext  = (*pgStmt)(nil)
	_ driver.NamedValueChecker = (*pgStmt)(nil)
)

func (s *pgStmt) NumInput() int { return s.numParams }

func (s *pgStmt) CheckNamedValue(nv *driver.NamedValue) error {
	return checkPGNamedValue(nv)
}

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
	if s.conn.activeRows != nil {
		if err := s.conn.activeRows.closeLocked(); err != nil || !s.conn.IsValid() {
			s.conn.poisoned.Store(true)
			return nil
		}
	}
	var batch bytes.Buffer
	appendCloseMsg(&batch, 'S', s.name)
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
			s.conn.updateTxStatusLocked(body)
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
	return s.conn.execExtendedWithMetaLocked(ctx, s.name, s.query, args, s.paramOIDs, s.cols, isMutatingPGSQL(s.query))
}

func (s *pgStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	s.conn.mu.Lock()
	defer s.conn.mu.Unlock()
	if err := s.conn.ensureReadyLocked(ctx); err != nil {
		return nil, err
	}
	return s.conn.queryExtendedWithMetaLocked(ctx, s.name, s.query, args, s.paramOIDs, s.cols)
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
	queryCtx context.Context
	mutating bool
	done     bool
}

var (
	_ driver.Rows                           = (*pgRows)(nil)
	_ driver.RowsColumnTypeDatabaseTypeName = (*pgRows)(nil)
	_ driver.RowsColumnTypeScanType         = (*pgRows)(nil)
)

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

func (r *pgRows) ColumnTypeDatabaseTypeName(index int) string {
	if index < 0 || index >= len(r.cols) {
		return ""
	}
	switch r.cols[index].oid {
	case OIDBool:
		return "BOOL"
	case OIDBytea:
		return "BYTEA"
	case OIDName:
		return "NAME"
	case OIDInt8:
		return "INT8"
	case OIDInt2:
		return "INT2"
	case OIDInt4:
		return "INT4"
	case OIDText:
		return "TEXT"
	case OIDOID:
		return "OID"
	case OIDJSON:
		return "JSON"
	case OIDFloat4:
		return "FLOAT4"
	case OIDFloat8:
		return "FLOAT8"
	case OIDBoolArray:
		return "_BOOL"
	case OIDInt2Array:
		return "_INT2"
	case OIDInt4Array:
		return "_INT4"
	case OIDTextArray:
		return "_TEXT"
	case OIDInt8Array:
		return "_INT8"
	case OIDFloat8Array:
		return "_FLOAT8"
	case OIDBpchar:
		return "BPCHAR"
	case OIDVarchar:
		return "VARCHAR"
	case OIDDate:
		return "DATE"
	case OIDTimestamp:
		return "TIMESTAMP"
	case OIDTimestampTZ:
		return "TIMESTAMPTZ"
	case OIDNumeric:
		return "NUMERIC"
	case OIDUUID:
		return "UUID"
	case OIDJSONB:
		return "JSONB"
	default:
		return fmt.Sprintf("OID_%d", r.cols[index].oid)
	}
}

func (r *pgRows) ColumnTypeScanType(index int) reflect.Type {
	if index < 0 || index >= len(r.cols) {
		return reflect.TypeFor[any]()
	}
	switch r.cols[index].oid {
	case OIDBool:
		return reflect.TypeFor[bool]()
	case OIDBytea, OIDNumeric:
		return reflect.TypeFor[[]byte]()
	case OIDInt2, OIDInt4, OIDInt8, OIDOID:
		return reflect.TypeFor[int64]()
	case OIDFloat4, OIDFloat8:
		return reflect.TypeFor[float64]()
	case OIDDate, OIDTimestamp, OIDTimestampTZ:
		return reflect.TypeFor[time.Time]()
	default:
		return reflect.TypeFor[string]()
	}
}

func (r *pgRows) Next(dest []driver.Value) error {
	r.conn.mu.Lock()
	defer r.conn.mu.Unlock()
	if r.done {
		return io.EOF
	}

	watch := r.conn.startWatch(r.queryCtx, true)
	var serverErr error
	for {
		typ, body, err := r.conn.readMsg()
		if err != nil {
			drainedErr := r.conn.finishWatchOrDrainLocked(r.queryCtx, watch)
			r.done = true
			if r.conn.activeRows == r {
				r.conn.activeRows = nil
			}
			if drainedErr != nil {
				return attachPGCtxOutcome(r.queryCtx, r.mutating, drainedErr)
			}
			return attachPGCtxOutcome(r.queryCtx, r.mutating, err)
		}
		switch typ {
		case 'D': // DataRow — decoded row-by-row incrementally in binary or text format!
			watch.stop()
			return decodePGDataRow(body, r.cols, dest, r.conn.cfg.Loc)
		case 'T': // Subsequent result set RowDescription in Simple Query multi-statement
			r.cols = parsePGRowDescription(body)
			r.colNames = nil
		case 'C', 'I', 'N', 'S':
			// CommandComplete, EmptyQuery, Notice, ParameterStatus; wait for ReadyForQuery ('Z')
		case 'E':
			srvErr := parsePGServerError(body, "")
			r.conn.maybePoisonOnServerError(srvErr)
			serverErr = srvErr
		case 'Z':
			watch.stop()
			r.conn.updateTxStatusLocked(body)
			r.done = true
			if r.conn.activeRows == r {
				r.conn.activeRows = nil
			}
			if serverErr != nil {
				return attachPGCtxOutcome(r.queryCtx, r.mutating, serverErr)
			}
			if watch.canceled.Load() && r.queryCtx != nil && r.queryCtx.Err() != nil {
				return r.queryCtx.Err()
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
		if r.queryCtx != nil && r.queryCtx.Err() != nil && r.conn.backendPID != 0 {
			r.conn.sendOutOfBandCancelWithFallback(nil, r.conn.backendPID, r.conn.secretKey)
		}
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
				r.conn.updateTxStatusLocked(body)
				break
			}
			drained += len(body)
			if drained > 256*1024 {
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
// Wire Message Framing, Encoding, Decoding & Out-of-Band CancelRequest
// ============================================================================

func (c *pgConn) ensureReadyLocked(ctx context.Context) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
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

func (c *pgConn) updateTxStatusLocked(body []byte) {
	if len(body) >= 1 {
		switch body[0] {
		case 'I', 'T', 'E':
			c.txStatus = body[0]
		}
	}
}

func (c *pgConn) maybePoisonOnServerError(de *DriverError) {
	if de == nil {
		return
	}
	if de.Severity == "FATAL" || de.Severity == "PANIC" ||
		strings.HasPrefix(de.SQLState, "08") ||
		de.SQLState == "57P01" || de.SQLState == "57P02" || de.SQLState == "57P03" {
		c.poisoned.Store(true)
	}
}

// readMsg reads the next non-notification PostgreSQL backend message, transparently
// buffering any asynchronous NotificationResponse ('A') frames in c.notifications.
func (c *pgConn) readMsg() (byte, []byte, error) {
	for {
		typ, body, err := c.readRawFrame()
		if err != nil {
			return 0, nil, err
		}
		if typ == 'A' {
			notif, parseErr := parsePGNotification(body)
			if parseErr != nil {
				c.poisoned.Store(true)
				return 0, nil, parseErr
			}
			if len(c.notifications) < maxQueuedNotifications {
				c.notifications = append(c.notifications, notif)
			}
			continue
		}
		return typ, body, nil
	}
}

func (c *pgConn) readRawFrame() (byte, []byte, error) {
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

type cancelWatch struct {
	canceled atomic.Bool
	stopFn   func()
}

func (w *cancelWatch) stop() {
	if w != nil && w.stopFn != nil {
		w.stopFn()
	}
}

// startWatch monitors ctx during a synchronous wire round-trip.
//
// When sendCancelRequest is true and BackendKeyData (PID + SecretKey) is recorded,
// cancellation does NOT immediately tear the in-flight frame read; instead it transmits
// PostgreSQL's 16-byte out-of-band CancelRequest (80877102) and sets a short grace deadline
// so the connection drains ErrorResponse (57014) + ReadyForQuery ('Z') cleanly and stays healthy
// in the pool (or poisons with driver.ErrBadConn if the server fails to respond within the grace deadline).
func (c *pgConn) startWatch(ctx context.Context, sendCancelRequest bool) *cancelWatch {
	var dl time.Time
	ioTO := max(c.cfg.ReadTimeout, c.cfg.WriteTimeout)
	if ioTO > 0 {
		dl = time.Now().Add(ioTO)
	}
	_ = c.netConn.SetDeadline(dl)

	w := &cancelWatch{}
	if ctx == nil || ctx.Done() == nil {
		w.stopFn = func() {
			if c.IsValid() {
				_ = c.netConn.SetDeadline(time.Time{})
			}
		}
		return w
	}

	done := make(chan struct{})
	var stopOnce sync.Once
	var triggered atomic.Bool

	go func() {
		select {
		case <-done:
			return
		case <-ctx.Done():
			if !triggered.CompareAndSwap(false, true) {
				return
			}
			w.canceled.Store(true)
			if sendCancelRequest && c.backendPID != 0 {
				// Set a bounded grace deadline to drain 57014 + ReadyForQuery ('Z') without tearing frames!
				_ = c.netConn.SetDeadline(time.Now().Add(cancelDrainGracePeriod))
				c.sendOutOfBandCancelWithFallback(done, c.backendPID, c.secretKey)
			} else {
				c.poisoned.Store(true)
				_ = c.netConn.SetDeadline(time.Now())
			}
		}
	}()

	w.stopFn = func() {
		stopOnce.Do(func() {
			triggered.Store(true)
			close(done)
			if c.IsValid() {
				_ = c.netConn.SetDeadline(time.Time{})
			}
		})
	}
	return w
}

func (c *pgConn) finishWatchOrDrainLocked(ctx context.Context, watch *cancelWatch) error {
	watch.stop()
	if watch.canceled.Load() && ctx != nil && ctx.Err() != nil {
		// readMsg timed out after cancelDrainGracePeriod -> c.poisoned is already true!
		_ = c.netConn.Close()
		return newPGError("canceled", "57014", c.bytesSent, "query canceled and backend did not reach ReadyForQuery before grace deadline", ctx.Err())
	}
	return nil
}

func (c *pgConn) drainCanceledStreamLocked(watch *cancelWatch) error {
	_ = c.netConn.SetReadDeadline(time.Now().Add(cancelDrainGracePeriod))
	drainedBytes := 0
	var serverErr error
	for {
		typ, body, err := c.readMsg()
		if err != nil {
			c.poisoned.Store(true)
			_ = c.netConn.Close()
			return err
		}
		switch typ {
		case 'E':
			srvErr := parsePGServerError(body, "")
			c.maybePoisonOnServerError(srvErr)
			serverErr = srvErr
		case 'Z':
			c.updateTxStatusLocked(body)
			return serverErr
		default:
			drainedBytes += len(body)
			if drainedBytes > 1024*1024 {
				c.poisoned.Store(true)
				_ = c.netConn.Close()
				return newPGError("canceled", "57014", true, "aborted draining oversized canceled result stream", nil)
			}
		}
	}
}

func (c *pgConn) drainToReadyLocked(timeout time.Duration) error {
	_ = c.netConn.SetReadDeadline(time.Now().Add(timeout))
	for {
		typ, body, err := c.readMsg()
		if err != nil {
			c.poisoned.Store(true)
			_ = c.netConn.Close()
			return err
		}
		if typ == 'Z' {
			_ = c.netConn.SetReadDeadline(time.Time{})
			c.updateTxStatusLocked(body)
			return nil
		}
	}
}

// sendOutOfBandCancel sends PostgreSQL's 16-byte CancelRequest (80877102) over a dedicated
// short-lived socket (using TLS SSLRequest upgrade first when c.isTLS is active, or TCP).
func (c *pgConn) sendOutOfBandCancel(pid, secret uint32) {
	if c.isTLS {
		if c.sendCancelPacket(pid, secret, true) {
			return
		}
	}
	_ = c.sendCancelPacket(pid, secret, false)
}

func (c *pgConn) sendOutOfBandCancelWithFallback(done <-chan struct{}, pid, secret uint32) {
	if !c.isTLS {
		_ = c.sendCancelPacket(pid, secret, false)
		return
	}
	// First transmit CancelRequest encrypted over TLS (matching libpq PQcancel over SSL).
	_ = c.sendCancelPacket(pid, secret, true)

	// If a minimal non-SSL-cancel listener only accepts CancelRequest prior to SSLRequest,
	// send a plaintext CancelRequest fallback if ReadyForQuery has not arrived within 20ms.
	timer := time.NewTimer(20 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-done:
		return
	case <-timer.C:
		_ = c.sendCancelPacket(pid, secret, false)
	}
}

func (c *pgConn) sendCancelPacket(pid, secret uint32, useTLS bool) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	var d net.Dialer
	rawConn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(c.cfg.Host, c.cfg.Port))
	if err != nil {
		return false
	}
	defer func() { _ = rawConn.Close() }()
	_ = rawConn.SetDeadline(time.Now().Add(1500 * time.Millisecond))

	conn := rawConn
	if useTLS {
		var sslPkt [8]byte
		binary.BigEndian.PutUint32(sslPkt[0:4], 8)
		binary.BigEndian.PutUint32(sslPkt[4:8], pgSSLRequestCode)
		if _, err := rawConn.Write(sslPkt[:]); err != nil {
			return false
		}
		var resp [1]byte
		if _, err := io.ReadFull(rawConn, resp[:]); err != nil || resp[0] != 'S' {
			return false
		}
		tlsCfg, err := c.cfg.buildTLSConfig()
		if err != nil {
			return false
		}
		tlsConn := tls.Client(rawConn, tlsCfg)
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			return false
		}
		conn = tlsConn
	}

	var pkt [16]byte
	binary.BigEndian.PutUint32(pkt[0:4], 16)
	binary.BigEndian.PutUint32(pkt[4:8], pgCancelRequestCode)
	binary.BigEndian.PutUint32(pkt[8:12], pid)
	binary.BigEndian.PutUint32(pkt[12:16], secret)
	if _, err := conn.Write(pkt[:]); err != nil {
		return false
	}
	// Wait briefly for server EOF confirming CancelRequest receipt before closing TCP socket.
	var eofBuf [1]byte
	_, _ = conn.Read(eofBuf[:])
	return true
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
			if !errors.Is(de.Cause, ctx.Err()) {
				de.Cause = errors.Join(de.Cause, ctx.Err())
			}
			if de.SQLState == "57014" || (!de.Uncertain && errors.Is(ctx.Err(), context.Canceled)) {
				de.Category = "canceled"
				de.Uncertain = false
			}
		}
	}
	return err
}

func shouldEvictCachedPlan(err error) bool {
	var de *DriverError
	if !errors.As(err, &de) {
		return false
	}
	// 0A000: cached plan must not change result type; 26000: invalid_sql_statement_name
	return de.SQLState == "0A000" || de.SQLState == "26000"
}

func isMutatingPGSQL(query string) bool {
	kw := leadingPGKeyword(query)
	switch kw {
	case "", "SELECT", "SHOW", "EXPLAIN", "VALUES":
		return false
	default:
		return true
	}
}

func shouldUseSimpleQuery(query string) bool {
	if hasMultiplePGStatements(query) {
		return true
	}
	switch leadingPGKeyword(query) {
	case "BEGIN", "START", "COMMIT", "END", "ROLLBACK", "ABORT",
		"SAVEPOINT", "RELEASE", "LISTEN", "UNLISTEN",
		"DISCARD", "SET", "RESET", "DEALLOCATE",
		"CREATE", "ALTER", "DROP", "VACUUM", "REINDEX", "CLUSTER", "TRUNCATE", "GRANT", "REVOKE":
		return true
	default:
		return false
	}
}

func isSessionResetSQL(query string) bool {
	switch leadingPGKeyword(query) {
	case "DISCARD", "DEALLOCATE":
		return true
	default:
		return false
	}
}

func leadingPGKeyword(query string) string {
	s := strings.TrimSpace(query)
	for len(s) > 0 {
		if strings.HasPrefix(s, "--") {
			nl := strings.IndexByte(s, '\n')
			if nl < 0 {
				return ""
			}
			s = strings.TrimSpace(s[nl+1:])
			continue
		}
		if strings.HasPrefix(s, "/*") {
			end := strings.Index(s[2:], "*/")
			if end < 0 {
				return ""
			}
			s = strings.TrimSpace(s[2+end+2:])
			continue
		}
		break
	}
	i := 0
	for i < len(s) && ((s[i] >= 'a' && s[i] <= 'z') || (s[i] >= 'A' && s[i] <= 'Z') || s[i] == '_') {
		i++
	}
	return strings.ToUpper(s[:i])
}

// hasMultiplePGStatements detects whether query contains more than one SQL statement
// separated by ';' outside single/double/dollar quotes and SQL comments.
func hasMultiplePGStatements(query string) bool {
	s := strings.TrimSpace(query)
	if !strings.Contains(s, ";") {
		return false
	}
	inSingle := false
	inDouble := false
	dollarTag := ""

	for i := 0; i < len(s); i++ {
		ch := s[i]

		if dollarTag != "" {
			if strings.HasPrefix(s[i:], dollarTag) {
				i += len(dollarTag) - 1
				dollarTag = ""
			}
			continue
		}
		if inSingle {
			if ch == '\'' {
				if i+1 < len(s) && s[i+1] == '\'' {
					i++
				} else {
					inSingle = false
				}
			}
			continue
		}
		if inDouble {
			if ch == '"' {
				if i+1 < len(s) && s[i+1] == '"' {
					i++
				} else {
					inDouble = false
				}
			}
			continue
		}

		// Line comment
		if ch == '-' && i+1 < len(s) && s[i+1] == '-' {
			nl := strings.IndexByte(s[i+2:], '\n')
			if nl < 0 {
				return false
			}
			i += 2 + nl
			continue
		}
		// Block comment
		if ch == '/' && i+1 < len(s) && s[i+1] == '*' {
			end := strings.Index(s[i+2:], "*/")
			if end < 0 {
				return false
			}
			i += 2 + end + 1
			continue
		}

		if ch == '\'' {
			inSingle = true
			continue
		}
		if ch == '"' {
			inDouble = true
			continue
		}
		if ch == '$' {
			if tag := extractDollarQuoteTag(s[i:]); tag != "" {
				dollarTag = tag
				i += len(tag) - 1
				continue
			}
		}
		if ch == ';' {
			// Check whether non-whitespace/non-comment tokens follow this semicolon!
			if leadingPGKeyword(s[i+1:]) != "" || strings.TrimSpace(stripLeadingSQLComments(s[i+1:])) != "" {
				return true
			}
		}
	}
	return false
}

func stripLeadingSQLComments(s string) string {
	s = strings.TrimSpace(s)
	for len(s) > 0 {
		if strings.HasPrefix(s, ";") {
			s = strings.TrimSpace(s[1:])
			continue
		}
		if strings.HasPrefix(s, "--") {
			nl := strings.IndexByte(s, '\n')
			if nl < 0 {
				return ""
			}
			s = strings.TrimSpace(s[nl+1:])
			continue
		}
		if strings.HasPrefix(s, "/*") {
			end := strings.Index(s[2:], "*/")
			if end < 0 {
				return ""
			}
			s = strings.TrimSpace(s[2+end+2:])
			continue
		}
		break
	}
	return s
}

func extractDollarQuoteTag(s string) string {
	if len(s) < 2 || s[0] != '$' {
		return ""
	}
	if s[1] == '$' {
		return "$$"
	}
	first := s[1]
	if !((first >= 'a' && first <= 'z') || (first >= 'A' && first <= 'Z') || first == '_') {
		return ""
	}
	for i := 2; i < len(s); i++ {
		c := s[i]
		if c == '$' {
			return s[:i+1]
		}
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_') {
			return ""
		}
	}
	return ""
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
	p.Write([]byte{0, 0}) // 0 prespecified parameter OIDs (server resolves & reports in 't')
	appendFramedMsg(dst, 'P', p.Bytes())
}

func appendCloseMsg(dst *bytes.Buffer, kind byte, name string) {
	var p bytes.Buffer
	p.WriteByte(kind)
	writeCString(&p, name)
	appendFramedMsg(dst, 'C', p.Bytes())
}

func appendFlushMsg(dst *bytes.Buffer) {
	appendFramedMsg(dst, 'H', nil)
}

func buildResultFormatCodes(cols []pgColDesc, preferBinary bool) []uint16 {
	if !preferBinary || len(cols) == 0 {
		return []uint16{0}
	}
	allBinary := true
	anyBinary := false
	formats := make([]uint16, len(cols))
	for i, col := range cols {
		if supportsBinaryDecodeOID(col.oid) {
			formats[i] = 1
			anyBinary = true
		} else {
			formats[i] = 0
			allBinary = false
		}
	}
	if allBinary {
		return []uint16{1}
	}
	if !anyBinary {
		return []uint16{0}
	}
	return formats
}

func appendBindMsgWithMeta(
	dst *bytes.Buffer,
	portalName, stmtName string,
	args []driver.NamedValue,
	paramOIDs []uint32,
	resultFormats []uint16,
	preferBinary bool,
	loc *time.Location,
) error {
	type encodedArg struct {
		isNull bool
		format uint16
		raw    []byte
	}
	encoded := make([]encodedArg, len(args))
	for i, a := range args {
		if a.Value == nil {
			encoded[i] = encodedArg{isNull: true, format: 0}
			continue
		}
		var pOID uint32
		if i < len(paramOIDs) {
			pOID = paramOIDs[i]
		}
		fmtCode, rawBytes, err := encodePGParamForOID(a.Value, pOID, preferBinary, loc)
		if err != nil {
			return err
		}
		encoded[i] = encodedArg{format: fmtCode, raw: rawBytes}
	}

	var p bytes.Buffer
	writeCString(&p, portalName)
	writeCString(&p, stmtName)

	var u16 [2]byte
	binary.BigEndian.PutUint16(u16[:], uint16(len(encoded)))
	p.Write(u16[:]) // N parameter format codes
	for _, ea := range encoded {
		binary.BigEndian.PutUint16(u16[:], ea.format)
		p.Write(u16[:])
	}

	binary.BigEndian.PutUint16(u16[:], uint16(len(encoded)))
	p.Write(u16[:]) // N parameter values

	var i32 [4]byte
	for _, ea := range encoded {
		if ea.isNull {
			binary.BigEndian.PutUint32(i32[:], 0xffffffff) // -1 NULL
			p.Write(i32[:])
			continue
		}
		binary.BigEndian.PutUint32(i32[:], uint32(len(ea.raw)))
		p.Write(i32[:])
		p.Write(ea.raw)
	}

	if len(resultFormats) == 0 {
		resultFormats = []uint16{0}
	}
	binary.BigEndian.PutUint16(u16[:], uint16(len(resultFormats)))
	p.Write(u16[:])
	for _, rf := range resultFormats {
		binary.BigEndian.PutUint16(u16[:], rf)
		p.Write(u16[:])
	}

	appendFramedMsg(dst, 'B', p.Bytes())
	return nil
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

func parsePGParameterDescription(body []byte) []uint32 {
	if len(body) < 2 {
		return nil
	}
	count := int(binary.BigEndian.Uint16(body[0:2]))
	if count < 0 || 2+count*4 > len(body) {
		return nil
	}
	oids := make([]uint32, count)
	for i := 0; i < count; i++ {
		oids[i] = binary.BigEndian.Uint32(body[2+i*4 : 2+(i+1)*4])
	}
	return oids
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

func decodePGDataRow(body []byte, cols []pgColDesc, dest []driver.Value, loc *time.Location) error {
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
		var fmtCode uint16
		if i < len(cols) {
			oid = cols[i].oid
			fmtCode = cols[i].format
		}
		val, err := decodePGColValueWithFormat(raw, oid, fmtCode, loc)
		if err != nil {
			return err
		}
		dest[i] = val
	}
	return nil
}

func parsePGServerError(body []byte, fallbackCat string) *DriverError {
	var sev, vSev, code, msg, detail, hint, constraint, table, column string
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
		case 'V':
			vSev = val
		case 'C':
			code = val
		case 'M':
			msg = val
		case 'D':
			detail = val
		case 'H':
			hint = val
		case 'n':
			constraint = val
		case 't':
			table = val
		case 'c':
			column = val
		}
	}
	if vSev != "" {
		sev = vSev
	}
	if msg == "" {
		msg = "PostgreSQL server error"
	}
	cat := fallbackCat
	if cat == "" {
		switch {
		case strings.HasPrefix(code, "28"):
			cat = "auth"
		case code == "57014":
			cat = "canceled"
		case strings.HasPrefix(code, "08") || code == "57P01" || code == "57P02" || code == "57P03":
			cat = "connect"
		case code == "40001":
			cat = "serialization"
		case code == "40P01":
			cat = "deadlock"
		case strings.HasPrefix(code, "23"):
			cat = "constraint"
		case strings.HasPrefix(code, "0A"):
			cat = "unsupported"
		default:
			cat = "server"
		}
	}
	return &DriverError{
		Category:   cat,
		SQLState:   code,
		Severity:   sev,
		Message:    msg,
		Detail:     detail,
		Hint:       hint,
		Constraint: constraint,
		Table:      table,
		Column:     column,
	}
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

func toPGNamed(args []driver.Value) []driver.NamedValue {
	nv := make([]driver.NamedValue, len(args))
	for i, v := range args {
		nv[i] = driver.NamedValue{Ordinal: i + 1, Value: v}
	}
	return nv
}
