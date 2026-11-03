package rawmongo

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// URI and configuration sentinel errors.
var (
	ErrInvalidURI             = errors.New("rawmongo: invalid MongoDB connection string")
	ErrSRVValidationFailed    = errors.New("rawmongo: SRV DNS discovery validation failed")
	ErrInvalidReadPreference  = errors.New("rawmongo: invalid read preference configuration")
	ErrInvalidWriteConcern    = errors.New("rawmongo: invalid write concern configuration")
)

// ReadPreferenceMode specifies how the client routes read operations across replica-set members.
type ReadPreferenceMode string

const (
	ReadPrefPrimary            ReadPreferenceMode = "primary"
	ReadPrefPrimaryPreferred   ReadPreferenceMode = "primaryPreferred"
	ReadPrefSecondary          ReadPreferenceMode = "secondary"
	ReadPrefSecondaryPreferred ReadPreferenceMode = "secondaryPreferred"
	ReadPrefNearest            ReadPreferenceMode = "nearest"
)

// ReadPreference configures replica-set read routing, tag sets, and max staleness.
type ReadPreference struct {
	Mode         ReadPreferenceMode
	TagSets      []map[string]string
	MaxStaleness time.Duration
}

// Primary returns the default Primary read preference.
func Primary() ReadPreference { return ReadPreference{Mode: ReadPrefPrimary} }

// PrimaryPreferred returns a PrimaryPreferred read preference.
func PrimaryPreferred(tagSets ...map[string]string) ReadPreference {
	return ReadPreference{Mode: ReadPrefPrimaryPreferred, TagSets: tagSets}
}

// Secondary returns a Secondary read preference.
func Secondary(tagSets ...map[string]string) ReadPreference {
	return ReadPreference{Mode: ReadPrefSecondary, TagSets: tagSets}
}

// SecondaryPreferred returns a SecondaryPreferred read preference.
func SecondaryPreferred(tagSets ...map[string]string) ReadPreference {
	return ReadPreference{Mode: ReadPrefSecondaryPreferred, TagSets: tagSets}
}

// Nearest returns a Nearest read preference.
func Nearest(tagSets ...map[string]string) ReadPreference {
	return ReadPreference{Mode: ReadPrefNearest, TagSets: tagSets}
}

// ToBSON converts rp into the wire `$readPreference` BSON document when needed.
func (rp ReadPreference) ToBSON() (D, bool) {
	mode := rp.Mode
	if mode == "" || mode == ReadPrefPrimary {
		return nil, false
	}
	doc := D{{Key: "mode", Value: string(mode)}}
	if len(rp.TagSets) > 0 {
		tags := make(A, 0, len(rp.TagSets))
		for _, ts := range rp.TagSets {
			d := make(D, 0, len(ts))
			for k, v := range ts {
				d = append(d, E{Key: k, Value: v})
			}
			tags = append(tags, d)
		}
		doc = append(doc, E{Key: "tags", Value: tags})
	}
	if rp.MaxStaleness > 0 {
		doc = append(doc, E{Key: "maxStalenessSeconds", Value: int64(rp.MaxStaleness / time.Second)})
	}
	return doc, true
}

// ReadConcernLevel represents a MongoDB readConcern level.
type ReadConcernLevel string

const (
	ReadConcernLocal        ReadConcernLevel = "local"
	ReadConcernMajority     ReadConcernLevel = "majority"
	ReadConcernLinearizable ReadConcernLevel = "linearizable"
	ReadConcernAvailable    ReadConcernLevel = "available"
	ReadConcernSnapshot     ReadConcernLevel = "snapshot"
)

// ReadConcern specifies the isolation level for read operations.
type ReadConcern struct {
	Level            ReadConcernLevel
	AfterClusterTime Timestamp
}

// ToBSON converts rc into a BSON `readConcern` subdocument.
func (rc ReadConcern) ToBSON() (D, bool) {
	var d D
	if rc.Level != "" {
		d = append(d, E{Key: "level", Value: string(rc.Level)})
	}
	if rc.AfterClusterTime.T > 0 || rc.AfterClusterTime.I > 0 {
		d = append(d, E{Key: "afterClusterTime", Value: rc.AfterClusterTime})
	}
	if len(d) == 0 {
		return nil, false
	}
	return d, true
}

// WriteConcern specifies the acknowledgment level requested from MongoDB for write operations.
type WriteConcern struct {
	W        int // -1 means unset; 0 means unacknowledged; >=1 means node count
	WMajority bool
	WTag     string
	Journal  *bool
	WTimeout time.Duration
}

// MajorityWriteConcern returns a WriteConcern with w: "majority" and j: true.
func MajorityWriteConcern() WriteConcern {
	j := true
	return WriteConcern{W: -1, WMajority: true, Journal: &j}
}

// AcknowledgedWriteConcern returns a WriteConcern with w: n.
func AcknowledgedWriteConcern(n int) WriteConcern {
	return WriteConcern{W: n}
}

// UnacknowledgedWriteConcern returns an unacknowledged WriteConcern (w: 0).
func UnacknowledgedWriteConcern() WriteConcern {
	return WriteConcern{W: 0}
}

// IsAcknowledged reports whether wc requests server acknowledgment.
func (wc WriteConcern) IsAcknowledged() bool {
	if wc.WMajority || wc.WTag != "" {
		return true
	}
	if wc.Journal != nil && *wc.Journal && wc.W == 0 {
		return true
	}
	return wc.W != 0
}

// ToBSON converts wc into a BSON `writeConcern` subdocument.
func (wc WriteConcern) ToBSON() (D, bool) {
	var d D
	if wc.WMajority {
		d = append(d, E{Key: "w", Value: "majority"})
	} else if wc.WTag != "" {
		d = append(d, E{Key: "w", Value: wc.WTag})
	} else if wc.W >= 0 {
		d = append(d, E{Key: "w", Value: int32(wc.W)})
	}
	if wc.Journal != nil {
		d = append(d, E{Key: "j", Value: *wc.Journal})
	}
	if wc.WTimeout > 0 {
		d = append(d, E{Key: "wtimeout", Value: int64(wc.WTimeout / time.Millisecond)})
	}
	if len(d) == 0 {
		return nil, false
	}
	return d, true
}

// AuthMechanism identifies a MongoDB authentication mechanism.
type AuthMechanism string

const (
	AuthSCRAMSHA256 AuthMechanism = "SCRAM-SHA-256"
	AuthSCRAMSHA1   AuthMechanism = "SCRAM-SHA-1"
	AuthMongoDBX509 AuthMechanism = "MONGODB-X509"
	AuthPlain       AuthMechanism = "PLAIN"
)

// Credential holds authentication parameters for MongoDB connections.
type Credential struct {
	AuthMechanism AuthMechanism
	AuthSource    string
	Username      string
	Password      string
	PasswordSet   bool
}

// SRVResolver abstracts DNS SRV and TXT lookups for `mongodb+srv://` seedlist discovery.
type SRVResolver interface {
	LookupSRV(ctx context.Context, service, proto, name string) (cname string, addrs []*net.SRV, err error)
	LookupTXT(ctx context.Context, name string) ([]string, error)
}

type stdlibSRVResolver struct{}

func (stdlibSRVResolver) LookupSRV(ctx context.Context, service, proto, name string) (string, []*net.SRV, error) {
	return net.DefaultResolver.LookupSRV(ctx, service, proto, name)
}

func (stdlibSRVResolver) LookupTXT(ctx context.Context, name string) ([]string, error) {
	return net.DefaultResolver.LookupTXT(ctx, name)
}

// ClientOptions configures a RawMongo Client.
type ClientOptions struct {
	URI                      string
	Hosts                    []string
	IsSRV                    bool
	SRVHost                  string
	SRVServiceName           string
	SRVMaxHosts              int
	SRVResolver              SRVResolver
	DefaultDatabase          string
	AppName                  string
	ReplicaSet               string
	DirectConnection         bool
	DirectConnectionSet      bool
	LoadBalanced             bool
	Credential               *Credential
	TLSEnabled               bool
	TLSInsecure              bool
	TLSCAFile                string
	TLSCertificateKeyFile    string
	TLSConfig                *tls.Config
	ConnectTimeout           time.Duration
	SocketTimeout            time.Duration
	ServerSelectionTimeout   time.Duration
	HeartbeatFrequency       time.Duration
	MaxIdleTime              time.Duration
	WaitQueueTimeout         time.Duration
	MaxPoolSize              int
	MinPoolSize              int
	MaxConnecting            int
	ReadPreference           ReadPreference
	ReadConcern              ReadConcern
	WriteConcern             WriteConcern
	RetryWrites              bool
	RetryWritesSet           bool
	RetryReads               bool
	RetryReadsSet            bool
	Compressors              []string
	ZlibLevel                int
	Limits                   Limits
	Registry                 *Registry
	CommandMonitor           *CommandMonitor
	PoolMonitor              *PoolMonitor
	SlowQueryThreshold       time.Duration
	SlowQueryHandler         func(CommandEvent)
	Dialer                   func(ctx context.Context, network, addr string) (net.Conn, error)
}

// NewClientOptions creates a ClientOptions initialized with production-safe defaults.
func NewClientOptions() *ClientOptions {
	return &ClientOptions{
		Hosts:                  []string{"127.0.0.1:27017"},
		DefaultDatabase:        "test",
		AppName:                "rawgo-rawmongo",
		SRVServiceName:         "mongodb",
		ConnectTimeout:         10 * time.Second,
		SocketTimeout:          30 * time.Second,
		ServerSelectionTimeout: 10 * time.Second,
		HeartbeatFrequency:     10 * time.Second,
		MaxIdleTime:            5 * time.Minute,
		WaitQueueTimeout:       10 * time.Second,
		MaxPoolSize:            100,
		MinPoolSize:            0,
		MaxConnecting:          2,
		ReadPreference:         Primary(),
		WriteConcern:           WriteConcern{W: -1},
		RetryWrites:            true,
		RetryWritesSet:         true,
		RetryReads:             true,
		RetryReadsSet:          true,
		ZlibLevel:              6,
		Limits:                 DefaultLimits(),
	}
}

// RedactedURI returns a sanitized representation of the connection string with any
// password or secret credential replaced by "[REDACTED]".
func (o *ClientOptions) RedactedURI() string {
	if o == nil {
		return ""
	}
	scheme := "mongodb://"
	if o.IsSRV {
		scheme = "mongodb+srv://"
	}
	userPart := ""
	if o.Credential != nil && (o.Credential.Username != "" || o.Credential.PasswordSet) {
		if o.Credential.PasswordSet || o.Credential.Password != "" {
			userPart = url.PathEscape(o.Credential.Username) + ":[REDACTED]@"
		} else {
			userPart = url.PathEscape(o.Credential.Username) + "@"
		}
	}
	hostPart := strings.Join(o.Hosts, ",")
	if o.IsSRV && o.SRVHost != "" && len(o.Hosts) == 0 {
		hostPart = o.SRVHost
	}
	dbPart := "/"
	if o.DefaultDatabase != "" {
		dbPart += o.DefaultDatabase
	}
	return scheme + userPart + hostPart + dbPart
}

// ParseURI parses and validates a `mongodb://` or `mongodb+srv://` connection string.
func ParseURI(rawURI string) (*ClientOptions, error) {
	opts := NewClientOptions()
	if err := opts.ApplyURI(rawURI); err != nil {
		return nil, err
	}
	return opts, nil
}

// ApplyURI parses rawURI and applies its settings to o.
func (o *ClientOptions) ApplyURI(rawURI string) error {
	trimmed := strings.TrimSpace(rawURI)
	if trimmed == "" {
		return fmt.Errorf("%w: empty URI", ErrInvalidURI)
	}
	o.URI = trimmed

	var isSRV bool
	var rest string
	switch {
	case strings.HasPrefix(trimmed, "mongodb://"):
		isSRV = false
		rest = strings.TrimPrefix(trimmed, "mongodb://")
	case strings.HasPrefix(trimmed, "mongodb+srv://"):
		isSRV = true
		rest = strings.TrimPrefix(trimmed, "mongodb+srv://")
	default:
		return fmt.Errorf("%w: scheme must be mongodb:// or mongodb+srv://", ErrInvalidURI)
	}
	o.IsSRV = isSRV
	if isSRV {
		o.TLSEnabled = true
	}

	// Split query string first
	var queryStr string
	if qIdx := strings.IndexByte(rest, '?'); qIdx >= 0 {
		queryStr = rest[qIdx+1:]
		rest = rest[:qIdx]
	}

	// Split authority and path
	var authority, pathPart string
	if slashIdx := strings.IndexByte(rest, '/'); slashIdx >= 0 {
		authority = rest[:slashIdx]
		pathPart = rest[slashIdx+1:]
	} else {
		authority = rest
	}

	if authority == "" {
		return fmt.Errorf("%w: missing host in authority", ErrInvalidURI)
	}

	// Extract userinfo if '@' is present
	var hostSection string
	if atIdx := strings.LastIndexByte(authority, '@'); atIdx >= 0 {
		if strings.IndexByte(authority[:atIdx], '@') >= 0 {
			return fmt.Errorf("%w: unescaped '@' in username or password", ErrInvalidURI)
		}
		userInfo := authority[:atIdx]
		hostSection = authority[atIdx+1:]
		cred, err := parseUserInfo(userInfo)
		if err != nil {
			return err
		}
		o.Credential = cred
	} else {
		hostSection = authority
	}

	hosts, err := parseHosts(hostSection, isSRV)
	if err != nil {
		return err
	}
	if isSRV {
		o.SRVHost = hosts[0]
		o.Hosts = nil // populated via ResolveSRV or fallback
	} else {
		o.Hosts = hosts
	}

	if pathPart != "" {
		if strings.ContainsAny(pathPart, "/\\ \"$*<>:|?") {
			return fmt.Errorf("%w: invalid database name in path %q", ErrInvalidURI, pathPart)
		}
		dbName, err := url.PathUnescape(pathPart)
		if err != nil {
			return fmt.Errorf("%w: invalid percent-encoding in database name: %v", ErrInvalidURI, err)
		}
		o.DefaultDatabase = dbName
	}

	var tlsExplicit *bool
	if queryStr != "" {
		var err error
		tlsExplicit, err = o.applyQueryOptions(queryStr, false)
		if err != nil {
			return err
		}
	}

	if o.DirectConnection && len(o.Hosts) > 1 {
		return fmt.Errorf("%w: directConnection=true cannot be used with multiple seed hosts", ErrInvalidURI)
	}
	if o.DirectConnection && isSRV {
		return fmt.Errorf("%w: directConnection=true cannot be used with mongodb+srv://", ErrInvalidURI)
	}
	if o.SRVMaxHosts > 0 && !isSRV {
		return fmt.Errorf("%w: srvMaxHosts is only valid with mongodb+srv://", ErrInvalidURI)
	}
	if o.SRVMaxHosts > 0 && o.ReplicaSet != "" {
		return fmt.Errorf("%w: srvMaxHosts cannot be combined with replicaSet", ErrInvalidURI)
	}
	if o.Credential != nil {
		if err := validateCredentialRules(o.Credential); err != nil {
			return err
		}
	}
	_ = tlsExplicit
	return nil
}

func parseUserInfo(userInfo string) (*Credential, error) {
	colonIdx := strings.IndexByte(userInfo, ':')
	var rawUser, rawPass string
	hasPass := false
	if colonIdx >= 0 {
		rawUser = userInfo[:colonIdx]
		rawPass = userInfo[colonIdx+1:]
		if strings.IndexByte(rawPass, ':') >= 0 {
			return nil, fmt.Errorf("%w: unescaped ':' in password", ErrInvalidURI)
		}
		hasPass = true
	} else {
		rawUser = userInfo
	}
	user, err := url.PathUnescape(rawUser)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid percent-encoding in username: %v", ErrInvalidURI, err)
	}
	pass, err := url.PathUnescape(rawPass)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid percent-encoding in password: %v", ErrInvalidURI, err)
	}
	return &Credential{
		Username:    user,
		Password:    pass,
		PasswordSet: hasPass,
		AuthSource:  "admin",
	}, nil
}

func parseHosts(hostSection string, isSRV bool) ([]string, error) {
	parts := strings.Split(hostSection, ",")
	if isSRV && len(parts) != 1 {
		return nil, fmt.Errorf("%w: mongodb+srv:// requires exactly one hostname", ErrInvalidURI)
	}
	var out []string
	for _, rawHost := range parts {
		h := strings.TrimSpace(rawHost)
		if h == "" {
			return nil, fmt.Errorf("%w: empty host in seed list", ErrInvalidURI)
		}
		// Check for Unix domain socket (%2F...)
		if strings.Contains(h, "%2F") || strings.Contains(h, "%2f") {
			if isSRV {
				return nil, fmt.Errorf("%w: unix socket not allowed with mongodb+srv://", ErrInvalidURI)
			}
			unescaped, err := url.PathUnescape(h)
			if err != nil {
				return nil, fmt.Errorf("%w: invalid unix socket path: %v", ErrInvalidURI, err)
			}
			out = append(out, unescaped)
			continue
		}
		if isSRV {
			if strings.Contains(h, ":") {
				return nil, fmt.Errorf("%w: port number is not allowed in mongodb+srv:// host %q", ErrInvalidURI, h)
			}
			out = append(out, strings.TrimSuffix(h, "."))
			continue
		}
		// Standard host or host:port or [ipv6]:port
		if strings.HasPrefix(h, "[") {
			if strings.HasSuffix(h, "]") {
				out = append(out, h+":27017")
				continue
			}
			host, portStr, err := net.SplitHostPort(h)
			if err != nil {
				return nil, fmt.Errorf("%w: invalid IPv6 host %q: %v", ErrInvalidURI, h, err)
			}
			port, err := strconv.Atoi(portStr)
			if err != nil || port < 1 || port > 65535 {
				return nil, fmt.Errorf("%w: invalid port %q in host %q", ErrInvalidURI, portStr, h)
			}
			out = append(out, net.JoinHostPort(host, strconv.Itoa(port)))
			continue
		}
		if strings.Count(h, ":") == 1 {
			host, portStr, err := net.SplitHostPort(h)
			if err != nil || host == "" {
				return nil, fmt.Errorf("%w: invalid host:port %q", ErrInvalidURI, h)
			}
			port, err := strconv.Atoi(portStr)
			if err != nil || port < 1 || port > 65535 {
				return nil, fmt.Errorf("%w: invalid port %q in host %q", ErrInvalidURI, portStr, h)
			}
			out = append(out, net.JoinHostPort(host, strconv.Itoa(port)))
		} else if strings.Count(h, ":") == 0 {
			out = append(out, net.JoinHostPort(h, "27017"))
		} else {
			return nil, fmt.Errorf("%w: unbracketed IPv6 or malformed host %q", ErrInvalidURI, h)
		}
	}
	return out, nil
}

func validateCredentialRules(c *Credential) error {
	switch c.AuthMechanism {
	case "", AuthSCRAMSHA256, AuthSCRAMSHA1:
		if c.Username == "" {
			return fmt.Errorf("%w: username is required for %s", ErrInvalidURI, c.AuthMechanism)
		}
	case AuthMongoDBX509:
		if c.PasswordSet && c.Password != "" {
			return fmt.Errorf("%w: password cannot be specified for MONGODB-X509", ErrInvalidURI)
		}
		if c.AuthSource == "" || c.AuthSource == "admin" {
			c.AuthSource = "$external"
		} else if c.AuthSource != "$external" {
			return fmt.Errorf("%w: MONGODB-X509 requires authSource=$external", ErrInvalidURI)
		}
	case AuthPlain:
		if c.Username == "" {
			return fmt.Errorf("%w: username is required for PLAIN", ErrInvalidURI)
		}
	default:
		return fmt.Errorf("%w: unsupported authMechanism %q", ErrInvalidURI, c.AuthMechanism)
	}
	return nil
}

func (o *ClientOptions) applyQueryOptions(queryStr string, fromTXT bool) (*bool, error) {
	var tlsExplicit *bool
	pairs := strings.Split(queryStr, "&")
	for _, pair := range pairs {
		if pair == "" {
			continue
		}
		eqIdx := strings.IndexByte(pair, '=')
		if eqIdx <= 0 {
			return nil, fmt.Errorf("%w: malformed query parameter %q", ErrInvalidURI, pair)
		}
		rawKey := pair[:eqIdx]
		rawVal := pair[eqIdx+1:]
		key, err := url.QueryUnescape(rawKey)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid key escape %q", ErrInvalidURI, rawKey)
		}
		val, err := url.QueryUnescape(rawVal)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid value escape %q", ErrInvalidURI, rawVal)
		}
		lowerKey := strings.ToLower(strings.TrimSpace(key))

		if fromTXT {
			switch lowerKey {
			case "authsource", "replicaset", "loadbalanced":
			default:
				return nil, fmt.Errorf("%w: option %q is not permitted in DNS TXT records", ErrSRVValidationFailed, key)
			}
		}

		switch lowerKey {
		case "appname":
			o.AppName = val
		case "replicaset":
			o.ReplicaSet = val
		case "directconnection":
			b, err := strconv.ParseBool(val)
			if err != nil {
				return nil, fmt.Errorf("%w: invalid directConnection=%q", ErrInvalidURI, val)
			}
			o.DirectConnection = b
			o.DirectConnectionSet = true
		case "loadbalanced":
			b, err := strconv.ParseBool(val)
			if err != nil {
				return nil, fmt.Errorf("%w: invalid loadBalanced=%q", ErrInvalidURI, val)
			}
			o.LoadBalanced = b
		case "srvservicename":
			if val == "" {
				return nil, fmt.Errorf("%w: srvServiceName cannot be empty", ErrInvalidURI)
			}
			o.SRVServiceName = val
		case "srvmaxhosts":
			n, err := strconv.Atoi(val)
			if err != nil || n < 0 {
				return nil, fmt.Errorf("%w: invalid srvMaxHosts=%q", ErrInvalidURI, val)
			}
			o.SRVMaxHosts = n
		case "authsource":
			if val == "" {
				return nil, fmt.Errorf("%w: authSource cannot be empty", ErrInvalidURI)
			}
			if o.Credential == nil {
				o.Credential = &Credential{}
			}
			o.Credential.AuthSource = val
		case "authmechanism":
			if o.Credential == nil {
				o.Credential = &Credential{AuthSource: "admin"}
			}
			o.Credential.AuthMechanism = AuthMechanism(strings.ToUpper(val))
		case "tls", "ssl":
			b, err := strconv.ParseBool(val)
			if err != nil {
				return nil, fmt.Errorf("%w: invalid %s=%q", ErrInvalidURI, key, val)
			}
			if tlsExplicit != nil && *tlsExplicit != b {
				return nil, fmt.Errorf("%w: conflicting tls/ssl options in URI", ErrInvalidURI)
			}
			tlsExplicit = &b
			o.TLSEnabled = b
		case "tlsinsecure", "tlsallowinvalidcertificates":
			b, err := strconv.ParseBool(val)
			if err != nil {
				return nil, fmt.Errorf("%w: invalid %s=%q", ErrInvalidURI, key, val)
			}
			o.TLSInsecure = b
		case "tlscafile":
			o.TLSCAFile = val
			o.TLSEnabled = true
		case "tlscertificatekeyfile":
			o.TLSCertificateKeyFile = val
			o.TLSEnabled = true
		case "connecttimeoutms":
			d, err := parseMillisOption(key, val)
			if err != nil {
				return nil, err
			}
			o.ConnectTimeout = d
		case "sockettimeoutms":
			d, err := parseMillisOption(key, val)
			if err != nil {
				return nil, err
			}
			o.SocketTimeout = d
		case "serverselectiontimeoutms":
			d, err := parseMillisOption(key, val)
			if err != nil {
				return nil, err
			}
			o.ServerSelectionTimeout = d
		case "heartbeatfrequencyms":
			d, err := parseMillisOption(key, val)
			if err != nil {
				return nil, err
			}
			o.HeartbeatFrequency = d
		case "maxidletimems":
			d, err := parseMillisOption(key, val)
			if err != nil {
				return nil, err
			}
			o.MaxIdleTime = d
		case "waitqueuetimeoutms":
			d, err := parseMillisOption(key, val)
			if err != nil {
				return nil, err
			}
			o.WaitQueueTimeout = d
		case "maxpoolsize":
			n, err := strconv.Atoi(val)
			if err != nil || n < 0 {
				return nil, fmt.Errorf("%w: invalid maxPoolSize=%q", ErrInvalidURI, val)
			}
			o.MaxPoolSize = n
		case "minpoolsize":
			n, err := strconv.Atoi(val)
			if err != nil || n < 0 {
				return nil, fmt.Errorf("%w: invalid minPoolSize=%q", ErrInvalidURI, val)
			}
			o.MinPoolSize = n
		case "maxconnecting":
			n, err := strconv.Atoi(val)
			if err != nil || n <= 0 {
				return nil, fmt.Errorf("%w: invalid maxConnecting=%q", ErrInvalidURI, val)
			}
			o.MaxConnecting = n
		case "readpreference":
			mode, err := parseReadPrefMode(val)
			if err != nil {
				return nil, err
			}
			o.ReadPreference.Mode = mode
		case "readpreferencetags":
			tagSet := make(map[string]string)
			if val != "" {
				for _, kv := range strings.Split(val, ",") {
					kvParts := strings.SplitN(kv, ":", 2)
					if len(kvParts) != 2 {
						return nil, fmt.Errorf("%w: invalid readPreferenceTags %q", ErrInvalidURI, val)
					}
					tagSet[strings.TrimSpace(kvParts[0])] = strings.TrimSpace(kvParts[1])
				}
			}
			o.ReadPreference.TagSets = append(o.ReadPreference.TagSets, tagSet)
		case "maxstalenessseconds":
			sec, err := strconv.Atoi(val)
			if err != nil || (sec != -1 && sec < 90) {
				return nil, fmt.Errorf("%w: maxStalenessSeconds must be >= 90 or -1", ErrInvalidURI)
			}
			if sec > 0 {
				o.ReadPreference.MaxStaleness = time.Duration(sec) * time.Second
			}
		case "readconcernlevel":
			o.ReadConcern.Level = ReadConcernLevel(val)
		case "w":
			if strings.EqualFold(val, "majority") {
				o.WriteConcern.WMajority = true
				o.WriteConcern.W = -1
			} else if n, err := strconv.Atoi(val); err == nil {
				if n < 0 {
					return nil, fmt.Errorf("%w: w cannot be negative", ErrInvalidWriteConcern)
				}
				o.WriteConcern.W = n
				o.WriteConcern.WMajority = false
			} else if val != "" {
				o.WriteConcern.WTag = val
				o.WriteConcern.W = -1
			}
		case "journal", "j":
			b, err := strconv.ParseBool(val)
			if err != nil {
				return nil, fmt.Errorf("%w: invalid journal=%q", ErrInvalidURI, val)
			}
			if b && o.WriteConcern.W == 0 {
				return nil, fmt.Errorf("%w: cannot combine w=0 and journal=true", ErrInvalidWriteConcern)
			}
			o.WriteConcern.Journal = &b
		case "wtimeoutms":
			d, err := parseMillisOption(key, val)
			if err != nil {
				return nil, err
			}
			o.WriteConcern.WTimeout = d
		case "retrywrites":
			b, err := strconv.ParseBool(val)
			if err != nil {
				return nil, fmt.Errorf("%w: invalid retryWrites=%q", ErrInvalidURI, val)
			}
			o.RetryWrites = b
			o.RetryWritesSet = true
		case "retryreads":
			b, err := strconv.ParseBool(val)
			if err != nil {
				return nil, fmt.Errorf("%w: invalid retryReads=%q", ErrInvalidURI, val)
			}
			o.RetryReads = b
			o.RetryReadsSet = true
		case "compressors":
			var comps []string
			for _, c := range strings.Split(val, ",") {
				c = strings.ToLower(strings.TrimSpace(c))
				if c != "" {
					comps = append(comps, c)
				}
			}
			o.Compressors = comps
		case "zlibcompressionlevel":
			lvl, err := strconv.Atoi(val)
			if err != nil || lvl < -1 || lvl > 9 {
				return nil, fmt.Errorf("%w: invalid zlibCompressionLevel=%q", ErrInvalidURI, val)
			}
			o.ZlibLevel = lvl
		}
	}
	return tlsExplicit, nil
}

func parseMillisOption(key, val string) (time.Duration, error) {
	n, err := strconv.ParseInt(val, 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%w: invalid %s=%q", ErrInvalidURI, key, val)
	}
	return time.Duration(n) * time.Millisecond, nil
}

func parseReadPrefMode(val string) (ReadPreferenceMode, error) {
	switch strings.ToLower(strings.TrimSpace(val)) {
	case "primary":
		return ReadPrefPrimary, nil
	case "primarypreferred":
		return ReadPrefPrimaryPreferred, nil
	case "secondary":
		return ReadPrefSecondary, nil
	case "secondarypreferred":
		return ReadPrefSecondaryPreferred, nil
	case "nearest":
		return ReadPrefNearest, nil
	default:
		return "", fmt.Errorf("%w: %q", ErrInvalidReadPreference, val)
	}
}

// ResolveSRV performs MongoDB Initial DNS Seedlist Discovery (SRV + TXT) when o.IsSRV is true.
func (o *ClientOptions) ResolveSRV(ctx context.Context) error {
	if !o.IsSRV || o.SRVHost == "" {
		return nil
	}
	resolver := o.SRVResolver
	if resolver == nil {
		resolver = stdlibSRVResolver{}
	}
	service := o.SRVServiceName
	if service == "" {
		service = "mongodb"
	}
	_, srvRecords, err := resolver.LookupSRV(ctx, service, "tcp", o.SRVHost)
	if err != nil {
		return fmt.Errorf("%w: LookupSRV(%q): %v", ErrSRVValidationFailed, o.SRVHost, err)
	}
	if len(srvRecords) == 0 {
		return fmt.Errorf("%w: zero SRV records returned for %q", ErrSRVValidationFailed, o.SRVHost)
	}

	// Verify domain suffix matching per MongoDB Initial DNS Seedlist Discovery specification.
	seedParts := strings.Split(strings.ToLower(strings.TrimSuffix(o.SRVHost, ".")), ".")
	if len(seedParts) < 2 {
		return fmt.Errorf("%w: SRV hostname %q must contain at least 2 domain labels", ErrSRVValidationFailed, o.SRVHost)
	}
	parentDomain := strings.Join(seedParts[1:], ".")

	resolvedHosts := make([]string, 0, len(srvRecords))
	for _, rec := range srvRecords {
		target := strings.ToLower(strings.TrimSuffix(rec.Target, "."))
		if len(seedParts) >= 3 {
			if target != parentDomain && !strings.HasSuffix(target, "."+parentDomain) {
				return fmt.Errorf("%w: SRV target %q does not share parent domain %q of %q", ErrSRVValidationFailed, target, parentDomain, o.SRVHost)
			}
		}
		resolvedHosts = append(resolvedHosts, net.JoinHostPort(target, strconv.Itoa(int(rec.Port))))
	}
	if o.SRVMaxHosts > 0 && len(resolvedHosts) > o.SRVMaxHosts {
		resolvedHosts = resolvedHosts[:o.SRVMaxHosts]
	}
	o.Hosts = resolvedHosts

	// Lookup TXT records (optional; NXDOMAIN/not-found is ignored per spec, but multiple TXT records fail).
	txtRecords, txtErr := resolver.LookupTXT(ctx, o.SRVHost)
	if txtErr == nil && len(txtRecords) > 0 {
		if len(txtRecords) > 1 {
			return fmt.Errorf("%w: multiple DNS TXT records (%d) found for %q; at most 1 is permitted", ErrSRVValidationFailed, len(txtRecords), o.SRVHost)
		}
		// Save explicit URI values so URI query parameters take precedence over TXT records.
		origRS := o.ReplicaSet
		origAuthSource := ""
		if o.Credential != nil {
			origAuthSource = o.Credential.AuthSource
		}
		if _, err := o.applyQueryOptions(txtRecords[0], true); err != nil {
			return err
		}
		if origRS != "" {
			o.ReplicaSet = origRS
		}
		if origAuthSource != "" && o.Credential != nil && strings.Contains(strings.ToLower(o.URI), "authsource=") {
			o.Credential.AuthSource = origAuthSource
		}
	}
	return nil
}

// BuildTLSConfig constructs the *tls.Config for connections when o.TLSEnabled is true.
func (o *ClientOptions) BuildTLSConfig(serverName string) (*tls.Config, error) {
	if !o.TLSEnabled && o.TLSConfig == nil {
		return nil, nil
	}
	var cfg *tls.Config
	if o.TLSConfig != nil {
		cfg = o.TLSConfig.Clone()
	} else {
		cfg = &tls.Config{
			MinVersion: tls.VersionTLS12,
		}
	}
	if o.TLSInsecure {
		cfg.InsecureSkipVerify = true
	}
	if cfg.ServerName == "" && serverName != "" {
		host := serverName
		if h, _, err := net.SplitHostPort(serverName); err == nil {
			host = h
		}
		cfg.ServerName = host
	}
	if o.TLSCAFile != "" {
		pemBytes, err := os.ReadFile(o.TLSCAFile)
		if err != nil {
			return nil, fmt.Errorf("rawmongo: read tlsCAFile %q: %w", o.TLSCAFile, err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pemBytes) {
			return nil, fmt.Errorf("rawmongo: no valid certificates in tlsCAFile %q", o.TLSCAFile)
		}
		cfg.RootCAs = pool
	}
	if o.TLSCertificateKeyFile != "" {
		cert, err := tls.LoadX509KeyPair(o.TLSCertificateKeyFile, o.TLSCertificateKeyFile)
		if err != nil {
			return nil, fmt.Errorf("rawmongo: load tlsCertificateKeyFile %q: %w", o.TLSCertificateKeyFile, err)
		}
		cfg.Certificates = append(cfg.Certificates, cert)
	}
	return cfg, nil
}
