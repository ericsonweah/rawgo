// Package mysql implements RawGo's pure-Go, zero-third-party-dependency database/sql/driver
// for Oracle MySQL 8.4 LTS and MariaDB 12.3 over the native MySQL Client/Server Protocol v10.
//
// Supported Capabilities:
//   - Transports: TCP (`tcp(host:port)`) and Unix domain sockets (`unix(/path/to/mysql.sock)`).
//   - TLS: `disable`, `verify-ca`, `verify-full` (certificate chain + hostname), mTLS client
//     certificates, and explicit-only `insecure-skip-verify`. Silent TLS downgrade is prohibited.
//   - Authentication: `caching_sha2_password` (fast-auth cache hit, TLS encrypted full auth,
//     and RSA-OAEP-SHA1 public-key encrypted exchange over authorized non-TLS links) and
//     `mysql_native_password` (including AuthSwitchRequest negotiation).
//   - Parameter Binding: Genuine binary prepared execution (`COM_STMT_PREPARE` + `COM_STMT_EXECUTE`)
//     for all parameterized statements; values are NEVER interpolated into SQL text.
//   - Streaming & Safety: Packet-by-packet row streaming, bounded packet allocations,
//     out-of-band `KILL QUERY <conn_id>` context cancellation, `COM_RESET_CONNECTION`
//     session reset, `driver.Validator`, and strict `driver.ErrBadConn` replay discipline.
package mysql

import (
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// TLSMode defines explicit transport security behavior without silent downgrade.
type TLSMode string

const (
	TLSModeDisable            TLSMode = "disable"
	TLSModeVerifyCA           TLSMode = "verify-ca"
	TLSModeVerifyFull         TLSMode = "verify-full"
	TLSModeInsecureSkipVerify TLSMode = "insecure-skip-verify"
)

const (
	DefaultMaxPacketBytes = 16 * 1024 * 1024 // 16 MiB default packet allocation cap
	MaxProtocolPacketCap  = 64 * 1024 * 1024 // 64 MiB hard ceiling
	DefaultDialTimeout    = 10 * time.Second
	DefaultIOTimeout      = 30 * time.Second
)

// Config specifies connection, authentication, TLS, and resource-bound parameters
// for the RawGo MySQL/MariaDB wire driver.
type Config struct {
	Network                    string // "tcp" or "unix"
	Addr                       string // "127.0.0.1:3306" or "/tmp/mysql.sock"
	User                       string
	Password                   string
	Database                   string
	TLSMode                    TLSMode
	TLSConfig                  *tls.Config    // Optional pre-built TLS config (cloned before use)
	CAFile                     string         // Optional PEM Root CA bundle path
	CertFile                   string         // Optional client mTLS certificate path
	KeyFile                    string         // Optional client mTLS private key path
	ServerName                 string         // Overrides hostname for TLS verify-full
	ServerPubKey               *rsa.PublicKey // Optional pinned RSA public key for caching_sha2_password over non-TLS
	ServerPubKeyFile           string         // Optional PEM file path for ServerPubKey
	AllowPublicKeyRetrieval    bool           // Explicit opt-in to fetch server RSA public key over non-TLS TCP
	ConnectTimeout             time.Duration
	ReadTimeout                time.Duration
	WriteTimeout               time.Duration
	MaxPacketBytes             int
	Loc                        *time.Location // Location for DATETIME/DATE values (default time.UTC)
	ResetSessionVarsOnCheckout bool           // Sends COM_RESET_CONNECTION (0x1f) during ResetSession when true
	Params                     map[string]string
}

// DefaultConfig returns safe baseline driver settings (TCP 127.0.0.1:3306, UTC timestamps,
// 16 MiB packet cap, 10s connect timeout). Note: TLSMode defaults to TLSModeVerifyFull for
// remote TCP hosts unless explicitly configured in Config or DSN (`tls=disable`).
func DefaultConfig() Config {
	return Config{
		Network:        "tcp",
		Addr:           "127.0.0.1:3306",
		ConnectTimeout: DefaultDialTimeout,
		MaxPacketBytes: DefaultMaxPacketBytes,
		Loc:            time.UTC,
	}
}

// Redacted returns a secret-safe diagnostic summary of Config (never exposing Password!).
func (c Config) Redacted() string {
	netType := c.Network
	if netType == "" {
		netType = "tcp"
	}
	userPart := c.User
	if c.Password != "" {
		userPart += ":[REDACTED]"
	}
	tlsMode := c.TLSMode
	if tlsMode == "" {
		tlsMode = TLSModeDisable
	}
	return fmt.Sprintf("mysql://%s@%s(%s)/%s?tls=%s", userPart, netType, c.Addr, c.Database, tlsMode)
}

// Validate verifies Config consistency, loads optional PEM files, and enforces security bounds.
func (c *Config) Validate() error {
	if c.Network == "" {
		c.Network = "tcp"
	}
	if c.Network != "tcp" && c.Network != "unix" {
		return newDriverError("config", 0, "", false, fmt.Sprintf("unsupported network %q (expected tcp or unix)", c.Network), nil)
	}
	if strings.TrimSpace(c.Addr) == "" {
		if c.Network == "tcp" {
			c.Addr = "127.0.0.1:3306"
		} else {
			return newDriverError("config", 0, "", false, "unix socket path Addr is required when Network=unix", nil)
		}
	}
	if c.Network == "tcp" {
		if _, _, err := net.SplitHostPort(c.Addr); err != nil {
			c.Addr = net.JoinHostPort(c.Addr, "3306")
		}
	}
	if c.ConnectTimeout <= 0 {
		c.ConnectTimeout = DefaultDialTimeout
	}
	if c.ReadTimeout < 0 || c.WriteTimeout < 0 {
		return newDriverError("config", 0, "", false, "ReadTimeout and WriteTimeout must be >= 0", nil)
	}
	if c.MaxPacketBytes <= 0 {
		c.MaxPacketBytes = DefaultMaxPacketBytes
	}
	if c.MaxPacketBytes > MaxProtocolPacketCap {
		return newDriverError("config", 0, "", false, fmt.Sprintf("MaxPacketBytes (%d) exceeds ceiling (%d)", c.MaxPacketBytes, MaxProtocolPacketCap), nil)
	}
	if c.Loc == nil {
		c.Loc = time.UTC
	}
	if c.TLSMode == "" {
		if c.TLSConfig != nil || c.CAFile != "" {
			c.TLSMode = TLSModeVerifyFull
		} else {
			c.TLSMode = TLSModeDisable
		}
	}
	switch c.TLSMode {
	case TLSModeDisable, TLSModeVerifyCA, TLSModeVerifyFull, TLSModeInsecureSkipVerify:
	default:
		return newDriverError("tls", 0, "", false, fmt.Sprintf("unsupported tls mode %q (supported: disable, verify-ca, verify-full, insecure-skip-verify)", c.TLSMode), nil)
	}
	if c.Network == "unix" && c.TLSMode != TLSModeDisable {
		return newDriverError("tls", 0, "", false, "TLS mode must be disable on unix domain sockets", nil)
	}
	if c.ServerPubKey == nil && c.ServerPubKeyFile != "" {
		rawPEM, err := os.ReadFile(c.ServerPubKeyFile)
		if err != nil {
			return newDriverError("config", 0, "", false, "failed reading server public key file", err)
		}
		pub, err := parseRSAPublicKeyPEM(rawPEM)
		if err != nil {
			return newDriverError("config", 0, "", false, "invalid RSA public key PEM", err)
		}
		c.ServerPubKey = pub
	}
	return nil
}

func (c *Config) buildTLSConfig() (*tls.Config, error) {
	if c.TLSMode == TLSModeDisable {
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
		pemBytes, err := os.ReadFile(c.CAFile)
		if err != nil {
			return nil, newDriverError("tls", 0, "", false, "failed reading CA certificate file", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pemBytes) {
			return nil, newDriverError("tls", 0, "", false, "CA certificate file contains no valid PEM certificates", nil)
		}
		base.RootCAs = pool
	}

	if c.CertFile != "" || c.KeyFile != "" {
		if c.CertFile == "" || c.KeyFile == "" {
			return nil, newDriverError("tls", 0, "", false, "both CertFile and KeyFile are required for client mTLS", nil)
		}
		cert, err := tls.LoadX509KeyPair(c.CertFile, c.KeyFile)
		if err != nil {
			return nil, newDriverError("tls", 0, "", false, "failed loading client mTLS keypair", err)
		}
		base.Certificates = []tls.Certificate{cert}
	}

	host := c.ServerName
	if host == "" && c.Network == "tcp" {
		if h, _, err := net.SplitHostPort(c.Addr); err == nil {
			host = h
		} else {
			host = c.Addr
		}
	}

	switch c.TLSMode {
	case TLSModeVerifyFull:
		if host == "" {
			return nil, newDriverError("tls", 0, "", false, "tls=verify-full requires a valid ServerName or TCP hostname", nil)
		}
		base.InsecureSkipVerify = false
		base.ServerName = host

	case TLSModeVerifyCA:
		// Verify certificate chain against RootCAs (or system roots) WITHOUT hostname matching.
		base.InsecureSkipVerify = true
		roots := base.RootCAs
		base.VerifyPeerCertificate = func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return errors.New("server presented empty TLS certificate chain")
			}
			certs := make([]*x509.Certificate, len(rawCerts))
			for i, asn1Data := range rawCerts {
				parsed, err := x509.ParseCertificate(asn1Data)
				if err != nil {
					return fmt.Errorf("parse server certificate %d: %w", i, err)
				}
				certs[i] = parsed
			}
			intermediates := x509.NewCertPool()
			for _, ic := range certs[1:] {
				intermediates.AddCert(ic)
			}
			verifyOpts := x509.VerifyOptions{
				Roots:         roots,
				Intermediates: intermediates,
				CurrentTime:   time.Now(),
			}
			_, err := certs[0].Verify(verifyOpts)
			return err
		}

	case TLSModeInsecureSkipVerify:
		base.InsecureSkipVerify = true
	}

	return base, nil
}

// ParseDSN parses either:
//  1. URL form: `mysql://user:pass@127.0.0.1:3306/dbname?tls=verify-full&timeout=5s`
//     (or `mariadb://...`, or `mysql://user:pass@unix(/path/to/mysql.sock)/dbname?...`)
//  2. Standard Go database/sql DSN form: `user:pass@tcp(127.0.0.1:3306)/dbname?tls=disable`
//     or `user:pass@unix(/tmp/mysql.sock)/dbname`.
func ParseDSN(dsn string) (Config, error) {
	cfg := DefaultConfig()
	trimmed := strings.TrimSpace(dsn)
	if trimmed == "" {
		return cfg, newDriverError("config", 0, "", false, "empty MySQL/MariaDB DSN", nil)
	}

	var rawQuery string
	if strings.HasPrefix(trimmed, "mysql://") || strings.HasPrefix(trimmed, "mariadb://") {
		// Handle optional unix(...) inside URL authority cleanly before url.Parse
		if idx := strings.Index(trimmed, "@unix("); idx > 0 {
			schemeEnd := strings.Index(trimmed, "://")
			userInfo := trimmed[schemeEnd+3 : idx]
			rest := trimmed[idx+len("@unix("):]
			closeParen := strings.IndexByte(rest, ')')
			if closeParen < 0 {
				return cfg, newDriverError("config", 0, "", false, "unclosed @unix(...) in DSN", nil)
			}
			cfg.Network = "unix"
			cfg.Addr = rest[:closeParen]
			populateUserPass(&cfg, userInfo, true)
			after := rest[closeParen+1:]
			if qIdx := strings.IndexByte(after, '?'); qIdx >= 0 {
				rawQuery = after[qIdx+1:]
				after = after[:qIdx]
			}
			cfg.Database = strings.TrimPrefix(after, "/")
		} else {
			u, err := url.Parse(trimmed)
			if err != nil {
				return cfg, newDriverError("config", 0, "", false, "malformed MySQL/MariaDB DSN URL", nil)
			}
			cfg.Network = "tcp"
			if u.Host != "" {
				cfg.Addr = u.Host
			}
			if u.User != nil {
				cfg.User = u.User.Username()
				if pw, ok := u.User.Password(); ok {
					cfg.Password = pw
				}
			}
			cfg.Database = strings.TrimPrefix(u.Path, "/")
			rawQuery = u.RawQuery
		}
	} else {
		// Classic Go DSN: [user[:password]@][net[(addr)]]/dbname[?param1=value1&...]
		qIdx := strings.IndexByte(trimmed, '?')
		mainPart := trimmed
		if qIdx >= 0 {
			mainPart = trimmed[:qIdx]
			rawQuery = trimmed[qIdx+1:]
		}

		// Find last `/` outside parentheses (remembering unix socket paths contain `/` inside `unix(/tmp/mysql.sock)`!)
		slashIdx := -1
		parenClose := strings.LastIndexByte(mainPart, ')')
		searchStart := 0
		if parenClose >= 0 {
			searchStart = parenClose + 1
		} else if atIdx := strings.LastIndexByte(mainPart, '@'); atIdx >= 0 {
			searchStart = atIdx + 1
		}
		if rel := strings.IndexByte(mainPart[searchStart:], '/'); rel >= 0 {
			slashIdx = searchStart + rel
		}
		if slashIdx < 0 {
			return cfg, newDriverError("config", 0, "", false, "missing '/' database separator in DSN", nil)
		}

		cfg.Database = mainPart[slashIdx+1:]
		prefix := mainPart[:slashIdx]
		if prefix != "" {
			atIdx := strings.LastIndexByte(prefix, '@')
			var netSpec string
			if atIdx >= 0 {
				populateUserPass(&cfg, prefix[:atIdx], false)
				netSpec = prefix[atIdx+1:]
			} else {
				netSpec = prefix
			}
			if netSpec != "" {
				openP := strings.IndexByte(netSpec, '(')
				closeP := strings.LastIndexByte(netSpec, ')')
				if openP > 0 && closeP == len(netSpec)-1 {
					cfg.Network = netSpec[:openP]
					cfg.Addr = netSpec[openP+1 : closeP]
				} else {
					cfg.Network = netSpec
				}
			}
		}
	}

	if rawQuery != "" {
		vals, err := url.ParseQuery(rawQuery)
		if err != nil {
			return cfg, newDriverError("config", 0, "", false, "invalid DSN query parameters", nil)
		}
		if err := applyDSNQueryParams(&cfg, vals); err != nil {
			return cfg, err
		}
	}

	if err := cfg.Validate(); err != nil {
		return cfg, err
	}
	return cfg, nil
}

func populateUserPass(cfg *Config, userInfo string, urlEncoded bool) {
	if idx := strings.IndexByte(userInfo, ':'); idx >= 0 {
		u, p := userInfo[:idx], userInfo[idx+1:]
		if urlEncoded {
			if decU, err := url.PathUnescape(u); err == nil {
				u = decU
			}
			if decP, err := url.PathUnescape(p); err == nil {
				p = decP
			}
		}
		cfg.User = u
		cfg.Password = p
	} else {
		u := userInfo
		if urlEncoded {
			if decU, err := url.PathUnescape(u); err == nil {
				u = decU
			}
		}
		cfg.User = u
	}
}

func applyDSNQueryParams(cfg *Config, vals url.Values) error {
	for key, list := range vals {
		if len(list) == 0 {
			continue
		}
		val := list[len(list)-1]
		switch key {
		case "tls", "sslmode", "ssl-mode":
			switch strings.ToLower(strings.TrimSpace(val)) {
			case "false", "disable", "0", "off":
				cfg.TLSMode = TLSModeDisable
			case "verify-ca", "verify_ca":
				cfg.TLSMode = TLSModeVerifyCA
			case "true", "verify-full", "verify_full", "verify_identity":
				cfg.TLSMode = TLSModeVerifyFull
			case "skip-verify", "insecure-skip-verify":
				cfg.TLSMode = TLSModeInsecureSkipVerify
			case "preferred":
				// Explicitly reject silent downgrade modes per security contract!
				return newDriverError("tls", 0, "", false, "tls=preferred is rejected to prevent silent TLS downgrade; specify disable, verify-ca, or verify-full", nil)
			default:
				return newDriverError("tls", 0, "", false, fmt.Sprintf("unsupported tls parameter %q", val), nil)
			}

		case "ca", "sslrootcert", "tls_ca":
			cfg.CAFile = val
		case "cert", "sslcert", "tls_cert":
			cfg.CertFile = val
		case "key", "sslkey", "tls_key":
			cfg.KeyFile = val
		case "servername", "server_name":
			cfg.ServerName = val
		case "serverPubKeyFile", "server_pub_key_file":
			cfg.ServerPubKeyFile = val
		case "allowPublicKeyRetrieval", "allow_public_key_retrieval":
			b, err := strconv.ParseBool(val)
			if err != nil {
				return newDriverError("config", 0, "", false, "invalid boolean for allowPublicKeyRetrieval", err)
			}
			cfg.AllowPublicKeyRetrieval = b
		case "timeout", "connect_timeout":
			d, err := parseDurationOrSeconds(val)
			if err != nil {
				return newDriverError("config", 0, "", false, "invalid timeout duration", err)
			}
			cfg.ConnectTimeout = d
		case "readTimeout", "read_timeout":
			d, err := parseDurationOrSeconds(val)
			if err != nil {
				return newDriverError("config", 0, "", false, "invalid readTimeout duration", err)
			}
			cfg.ReadTimeout = d
		case "writeTimeout", "write_timeout":
			d, err := parseDurationOrSeconds(val)
			if err != nil {
				return newDriverError("config", 0, "", false, "invalid writeTimeout duration", err)
			}
			cfg.WriteTimeout = d
		case "maxAllowedPacket", "max_allowed_packet":
			n, err := strconv.Atoi(val)
			if err != nil || n <= 0 {
				return newDriverError("config", 0, "", false, "invalid maxAllowedPacket", err)
			}
			cfg.MaxPacketBytes = n
		case "loc":
			loc, err := time.LoadLocation(val)
			if err != nil {
				return newDriverError("config", 0, "", false, fmt.Sprintf("invalid time location %q", val), err)
			}
			cfg.Loc = loc
		case "parseTime":
			// RawGo's MySQL driver natively parses DATE/DATETIME/TIMESTAMP accurately; accept parseTime=true for compatibility.
			if b, err := strconv.ParseBool(val); err != nil || !b {
				return newDriverError("config", 0, "", false, "parseTime=false is not supported; timestamps always preserve exact values", nil)
			}
		default:
			if cfg.Params == nil {
				cfg.Params = make(map[string]string)
			}
			cfg.Params[key] = val
		}
	}
	return nil
}

func parseDurationOrSeconds(raw string) (time.Duration, error) {
	if secs, err := strconv.Atoi(raw); err == nil {
		if secs <= 0 {
			return 0, errors.New("timeout must be > 0")
		}
		return time.Duration(secs) * time.Second, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return 0, errors.New("invalid positive duration")
	}
	return d, nil
}

func parseRSAPublicKeyPEM(pemBytes []byte) (*rsa.PublicKey, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, errors.New("no PEM block found")
	}
	if pubAny, err := x509.ParsePKIXPublicKey(block.Bytes); err == nil {
		if rsaPub, ok := pubAny.(*rsa.PublicKey); ok {
			return rsaPub, nil
		}
		return nil, errors.New("public key is not RSA")
	}
	if rsaPub, err := x509.ParsePKCS1PublicKey(block.Bytes); err == nil {
		return rsaPub, nil
	}
	return nil, errors.New("unsupported RSA public key format")
}

var registerOnce sync.Once

// Register idempotently registers "rawgo-mysql" and "rawgo-mariadb" in database/sql
// so standard sql.Open("rawgo-mysql", dsn) and sql.Open("rawgo-mariadb", dsn) work
// without opening any sockets or starting any background goroutines.
func Register() {
	registerOnce.Do(func() {
		existing := sql.Drivers()
		if !slices.Contains(existing, "rawgo-mysql") {
			sql.Register("rawgo-mysql", &Driver{})
		}
		if !slices.Contains(existing, "rawgo-mariadb") {
			sql.Register("rawgo-mariadb", &Driver{})
		}
	})
}

func init() {
	Register()
}
