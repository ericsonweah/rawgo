package deploy

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// OpsBundleSchemaV1 is the canonical schema identifier for containerless production ops bundles.
const OpsBundleSchemaV1 = "rawgo.ops.bundle/v1"

var (
	// ErrNoCertificateLoaded indicates a TLS handshake was attempted before any certificate was loaded.
	ErrNoCertificateLoaded = errors.New("deploy: no TLS certificate loaded in rotator")
	// ErrExpiredCertificate indicates an X.509 leaf certificate is already past its NotAfter timestamp.
	ErrExpiredCertificate = errors.New("deploy: TLS leaf certificate is already expired")
	// ErrInvalidClientCABundle indicates a non-empty client CA PEM bundle contained invalid or zero certificates.
	ErrInvalidClientCABundle = errors.New("deploy: invalid or empty PEM client CA bundle")
	// ErrInvalidPruneConfig indicates invalid parameters for snapshot retention pruning.
	ErrInvalidPruneConfig = errors.New("deploy: invalid snapshot prune configuration")
	// ErrInvalidBundleSpec indicates an invalid or unsafe production ops bundle specification.
	ErrInvalidBundleSpec = errors.New("deploy: invalid production ops bundle specification")
)

var bundleCanonicalSignedAt = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// ============================================================================
// 1. Zero-Downtime Dynamic TLS & Mutual-TLS (mTLS) Certificate Rotator
// ============================================================================

// CertRotationSnapshot reports immutable metadata about the currently active TLS/mTLS bundle.
type CertRotationSnapshot struct {
	Loaded               bool      `json:"loaded"`
	RotationCount        uint64    `json:"rotation_count"`
	SubjectCN            string    `json:"subject_cn"`
	LeafThumbprintSHA256 string    `json:"leaf_thumbprint_sha256"`
	NotBefore            time.Time `json:"not_before"`
	NotAfter             time.Time `json:"not_after"`
	ClientCACount        int       `json:"client_ca_count"`
	LastRotatedAt        time.Time `json:"last_rotated_at"`
}

type activeCertBundle struct {
	tlsCert         tls.Certificate
	leaf            *x509.Certificate
	clientCAs       *x509.CertPool
	defaultTLS13Cfg *tls.Config
	snapshot        CertRotationSnapshot
	sniExact        map[string]*tls.Certificate
	sniWildcard     map[string]*tls.Certificate // ".example.com" -> *.example.com cert
}

type derivedTLSConfig struct {
	bundle *activeCertBundle
	cfg    *tls.Config
}

// DynamicCertRotator performs lock-free, zero-downtime X.509 server certificate and mTLS client CA rotation
// across live TLS 1.3 listeners using an atomic pointer over immutable certificate bundles.
type DynamicCertRotator struct {
	active atomic.Pointer[activeCertBundle]
}

// NewDynamicCertRotator creates an empty DynamicCertRotator with no background goroutines.
func NewDynamicCertRotator() *DynamicCertRotator {
	return &DynamicCertRotator{}
}

// NewDynamicCertRotatorFromPEM creates a DynamicCertRotator pre-loaded with certPEM, keyPEM, and optional clientCAPEM.
func NewDynamicCertRotatorFromPEM(certPEM, keyPEM, clientCAPEM []byte) (*DynamicCertRotator, error) {
	r := NewDynamicCertRotator()
	if _, err := r.ReloadFromPEM(certPEM, keyPEM, clientCAPEM); err != nil {
		return nil, err
	}
	return r, nil
}

// NewDynamicCertRotatorFromFiles creates a DynamicCertRotator pre-loaded from disk PEM files.
// Pass clientCAPath == "" when mutual TLS client CA verification is not enabled.
func NewDynamicCertRotatorFromFiles(certPath, keyPath, clientCAPath string) (*DynamicCertRotator, error) {
	r := NewDynamicCertRotator()
	if _, err := r.ReloadFromFiles(certPath, keyPath, clientCAPath); err != nil {
		return nil, err
	}
	return r, nil
}

// ReloadFromPEM validates the server X.509 keypair, verifies the leaf certificate is not expired,
// parses any optional mTLS client CA bundle, and atomically swaps the active TLS bundle.
// If validation fails, the previously active certificate bundle remains untouched.
func (r *DynamicCertRotator) ReloadFromPEM(certPEM, keyPEM, clientCAPEM []byte) (CertRotationSnapshot, error) {
	tlsCert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return CertRotationSnapshot{}, fmt.Errorf("deploy: invalid TLS keypair: %w", err)
	}
	if len(tlsCert.Certificate) == 0 {
		return CertRotationSnapshot{}, errors.New("deploy: TLS certificate chain is empty")
	}

	leaf, err := x509.ParseCertificate(tlsCert.Certificate[0])
	if err != nil {
		return CertRotationSnapshot{}, fmt.Errorf("deploy: parse leaf X.509 certificate: %w", err)
	}
	tlsCert.Leaf = leaf

	now := time.Now().UTC()
	if now.After(leaf.NotAfter) {
		return CertRotationSnapshot{}, fmt.Errorf(
			"%w: subject %q expired at %s",
			ErrExpiredCertificate,
			leaf.Subject.CommonName,
			leaf.NotAfter.UTC().Format(time.RFC3339),
		)
	}

	var clientPool *x509.CertPool
	clientCACount := 0
	if len(clientCAPEM) > 0 {
		clientPool = x509.NewCertPool()
		rest := clientCAPEM
		for len(rest) > 0 {
			var block *pem.Block
			block, rest = pem.Decode(rest)
			if block == nil {
				if len(bytes.TrimSpace(rest)) > 0 && clientCACount == 0 {
					return CertRotationSnapshot{}, ErrInvalidClientCABundle
				}
				break
			}
			if block.Type != "CERTIFICATE" {
				continue
			}
			caCert, parseErr := x509.ParseCertificate(block.Bytes)
			if parseErr != nil {
				return CertRotationSnapshot{}, fmt.Errorf("%w: %v", ErrInvalidClientCABundle, parseErr)
			}
			clientPool.AddCert(caCert)
			clientCACount++
		}
		if clientCACount == 0 {
			return CertRotationSnapshot{}, ErrInvalidClientCABundle
		}
	}

	derSum := sha256.Sum256(leaf.Raw)
	thumbprint := base64.RawURLEncoding.EncodeToString(derSum[:])

	for {
		prev := r.active.Load()
		nextCount := uint64(1)
		if prev != nil {
			nextCount = prev.snapshot.RotationCount + 1
		}
		snap := CertRotationSnapshot{
			Loaded:               true,
			RotationCount:        nextCount,
			SubjectCN:            leaf.Subject.CommonName,
			LeafThumbprintSHA256: thumbprint,
			NotBefore:            leaf.NotBefore.UTC(),
			NotAfter:             leaf.NotAfter.UTC(),
			ClientCACount:        clientCACount,
			LastRotatedAt:        now,
		}
		bundle := &activeCertBundle{
			tlsCert:   tlsCert,
			leaf:      leaf,
			clientCAs: clientPool,
			snapshot:  snap,
		}
		if prev != nil {
			bundle.sniExact = prev.sniExact
			bundle.sniWildcard = prev.sniWildcard
		}
		defaultCfg := &tls.Config{
			MinVersion: tls.VersionTLS13,
			GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
				return bundle.selectCert(hello), nil
			},
		}
		if clientPool != nil {
			defaultCfg.ClientCAs = clientPool
			defaultCfg.ClientAuth = tls.RequireAndVerifyClientCert
		}
		bundle.defaultTLS13Cfg = defaultCfg
		if r.active.CompareAndSwap(prev, bundle) {
			return snap, nil
		}
	}
}

// ReloadFromFiles reads certPath, keyPath, and optional clientCAPath from disk and atomically swaps the bundle.
func (r *DynamicCertRotator) ReloadFromFiles(certPath, keyPath, clientCAPath string) (CertRotationSnapshot, error) {
	certBytes, err := os.ReadFile(strings.TrimSpace(certPath))
	if err != nil {
		return CertRotationSnapshot{}, err
	}
	keyBytes, err := os.ReadFile(strings.TrimSpace(keyPath))
	if err != nil {
		return CertRotationSnapshot{}, err
	}
	var caBytes []byte
	if cleanCA := strings.TrimSpace(clientCAPath); cleanCA != "" {
		caBytes, err = os.ReadFile(cleanCA)
		if err != nil {
			return CertRotationSnapshot{}, err
		}
	}
	return r.ReloadFromPEM(certBytes, keyBytes, caBytes)
}

func (b *activeCertBundle) selectCert(hello *tls.ClientHelloInfo) *tls.Certificate {
	if hello != nil && hello.ServerName != "" && (len(b.sniExact) > 0 || len(b.sniWildcard) > 0) {
		sni := hello.ServerName
		// Fast case-sensitive check first (TLS SNI is almost always lowercase DNS); normalize only on uppercase byte.
		for i := 0; i < len(sni); i++ {
			if sni[i] >= 'A' && sni[i] <= 'Z' {
				sni = strings.ToLower(sni)
				break
			}
		}
		if len(b.sniExact) > 0 {
			if c, ok := b.sniExact[sni]; ok {
				return c
			}
		}
		if len(b.sniWildcard) > 0 {
			if dot := strings.IndexByte(sni, '.'); dot > 0 {
				if c, ok := b.sniWildcard[sni[dot:]]; ok {
					return c
				}
			}
		}
	}
	return &b.tlsCert
}

// RegisterSNICertPEM atomically registers an SNI-specific X.509 certificate for exact hostnames or single-label
// wildcards (such as "*.rawgo.dev") without locking or interrupting in-flight TLS handshakes.
func (r *DynamicCertRotator) RegisterSNICertPEM(patterns []string, certPEM, keyPEM []byte) error {
	tlsCert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return fmt.Errorf("deploy: invalid SNI TLS keypair: %w", err)
	}
	if len(tlsCert.Certificate) == 0 {
		return errors.New("deploy: SNI TLS certificate chain is empty")
	}
	leaf, err := x509.ParseCertificate(tlsCert.Certificate[0])
	if err != nil {
		return fmt.Errorf("deploy: parse SNI leaf X.509 certificate: %w", err)
	}
	tlsCert.Leaf = leaf
	if time.Now().UTC().After(leaf.NotAfter) {
		return fmt.Errorf("%w: SNI subject %q expired", ErrExpiredCertificate, leaf.Subject.CommonName)
	}
	names := patterns
	if len(names) == 0 {
		names = leaf.DNSNames
	}
	for {
		prev := r.active.Load()
		if prev == nil {
			return ErrNoCertificateLoaded
		}
		exact := make(map[string]*tls.Certificate, len(prev.sniExact)+len(names))
		for k, v := range prev.sniExact {
			exact[k] = v
		}
		wild := make(map[string]*tls.Certificate, len(prev.sniWildcard)+len(names))
		for k, v := range prev.sniWildcard {
			wild[k] = v
		}
		certPtr := &tlsCert
		for _, rawName := range names {
			n := strings.ToLower(strings.TrimSpace(rawName))
			if n == "" {
				continue
			}
			if strings.HasPrefix(n, "*.") && len(n) > 2 {
				wild[n[1:]] = certPtr // ".example.com"
			} else {
				exact[n] = certPtr
			}
		}
		nextBundle := &activeCertBundle{
			tlsCert:     prev.tlsCert,
			leaf:        prev.leaf,
			clientCAs:   prev.clientCAs,
			snapshot:    prev.snapshot,
			sniExact:    exact,
			sniWildcard: wild,
		}
		defaultCfg := &tls.Config{
			MinVersion: tls.VersionTLS13,
			GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
				return nextBundle.selectCert(hello), nil
			},
		}
		if prev.clientCAs != nil {
			defaultCfg.ClientCAs = prev.clientCAs
			defaultCfg.ClientAuth = tls.RequireAndVerifyClientCert
		}
		nextBundle.defaultTLS13Cfg = defaultCfg
		if r.active.CompareAndSwap(prev, nextBundle) {
			return nil
		}
	}
}

// GetCertificate implements the lock-free tls.Config.GetCertificate callback with zero mutex locks and zero heap allocations.
func (r *DynamicCertRotator) GetCertificate(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
	b := r.active.Load()
	if b == nil {
		return nil, ErrNoCertificateLoaded
	}
	return b.selectCert(hello), nil
}

// GetConfigForClient implements the lock-free tls.Config.GetConfigForClient callback over the active TLS 1.3 bundle.
func (r *DynamicCertRotator) GetConfigForClient(_ *tls.ClientHelloInfo) (*tls.Config, error) {
	b := r.active.Load()
	if b == nil {
		return nil, ErrNoCertificateLoaded
	}
	return b.defaultTLS13Cfg, nil
}

// NeedsRenewal returns true if no certificate is loaded or if now is within renewBefore of the leaf certificate's NotAfter.
func (r *DynamicCertRotator) NeedsRenewal(now time.Time, renewBefore time.Duration) bool {
	b := r.active.Load()
	if b == nil {
		return true
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if renewBefore < 0 {
		renewBefore = 0
	}
	return !now.Add(renewBefore).Before(b.leaf.NotAfter)
}

// Snapshot returns an immutable copy of the active certificate rotation metadata.
func (r *DynamicCertRotator) Snapshot() CertRotationSnapshot {
	b := r.active.Load()
	if b == nil {
		return CertRotationSnapshot{}
	}
	return b.snapshot
}

// TLSConfig clones base (or constructs a TLS 1.3-minimum *tls.Config when base == nil) and wires
// both GetCertificate and GetConfigForClient so server certificates, ClientCAs, and ClientAuth
// rotate atomically per handshake without restarting net.Listener.
func (r *DynamicCertRotator) TLSConfig(base *tls.Config) *tls.Config {
	if base == nil {
		return &tls.Config{
			MinVersion:         tls.VersionTLS13,
			GetCertificate:     r.GetCertificate,
			GetConfigForClient: r.GetConfigForClient,
		}
	}

	template := base.Clone()
	baseClientAuth := base.ClientAuth
	baseHasClientCAs := base.ClientCAs != nil
	if template.MinVersion == 0 {
		template.MinVersion = tls.VersionTLS13
	}

	userGetConfigForClient := template.GetConfigForClient
	template.Certificates = nil
	template.GetCertificate = r.GetCertificate

	var cached atomic.Pointer[derivedTLSConfig]
	buildForBundle := func(connBase *tls.Config, b *activeCertBundle) *tls.Config {
		cfg := connBase.Clone()
		if cfg.MinVersion == 0 {
			cfg.MinVersion = tls.VersionTLS13
		}
		cfg.Certificates = nil
		cfg.GetConfigForClient = nil
		cfg.GetCertificate = func(_ *tls.ClientHelloInfo) (*tls.Certificate, error) {
			return &b.tlsCert, nil
		}
		if b.clientCAs != nil {
			cfg.ClientCAs = b.clientCAs
			if cfg.ClientAuth == tls.NoClientCert {
				cfg.ClientAuth = tls.RequireAndVerifyClientCert
			}
		} else if !baseHasClientCAs {
			cfg.ClientCAs = nil
			if baseClientAuth == tls.NoClientCert {
				cfg.ClientAuth = tls.NoClientCert
			}
		}
		return cfg
	}

	template.GetConfigForClient = func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
		b := r.active.Load()
		if b == nil {
			return nil, ErrNoCertificateLoaded
		}
		if userGetConfigForClient == nil {
			if cur := cached.Load(); cur != nil && cur.bundle == b {
				return cur.cfg, nil
			}
			cfg := buildForBundle(template, b)
			cached.Store(&derivedTLSConfig{bundle: b, cfg: cfg})
			return cfg, nil
		}

		connBase := template
		custom, err := userGetConfigForClient(hello)
		if err != nil {
			return nil, err
		}
		if custom != nil {
			connBase = custom
		}
		return buildForBundle(connBase, b), nil
	}

	return template
}

// ============================================================================
// 2. Online Database Snapshot Retention Pruner
// ============================================================================

// SnapshotPruneResult summarizes snapshot files kept and reclaimed during retention pruning.
type SnapshotPruneResult struct {
	Retained       []string `json:"retained"`
	Removed        []string `json:"removed"`
	BytesReclaimed int64    `json:"bytes_reclaimed"`
}

type snapshotFileCandidate struct {
	name    string
	modTime time.Time
	size    int64
}

// PruneSnapshotFiles scans backupDir for regular files matching suffix (default ".sqlite" when empty),
// ignores symlinks and hidden or ".tmp" staging files, orders snapshots deterministically by modification time
// (tie-broken lexicographically by filename), retains the newest keepLast (keepLast >= 1), and removes older snapshots.
func PruneSnapshotFiles(backupDir string, suffix string, keepLast int) (SnapshotPruneResult, error) {
	if strings.TrimSpace(backupDir) == "" {
		return SnapshotPruneResult{}, fmt.Errorf("%w: backupDir is required", ErrInvalidPruneConfig)
	}
	if keepLast < 1 {
		return SnapshotPruneResult{}, fmt.Errorf("%w: keepLast must be >= 1 (got %d)", ErrInvalidPruneConfig, keepLast)
	}
	cleanDir := filepath.Clean(strings.TrimSpace(backupDir))
	if strings.TrimSpace(suffix) == "" {
		suffix = ".sqlite"
	}

	entries, err := os.ReadDir(cleanDir)
	if err != nil {
		return SnapshotPruneResult{}, err
	}

	candidates := make([]snapshotFileCandidate, 0, len(entries))
	for _, d := range entries {
		name := d.Name()
		if strings.HasPrefix(name, ".") || strings.Contains(name, ".tmp") {
			continue
		}
		if !d.Type().IsRegular() {
			continue
		}
		if !strings.HasSuffix(name, suffix) {
			continue
		}
		info, infoErr := d.Info()
		if infoErr != nil || !info.Mode().IsRegular() {
			continue
		}
		candidates = append(candidates, snapshotFileCandidate{
			name:    name,
			modTime: info.ModTime(),
			size:    info.Size(),
		})
	}

	// Sort ascending from oldest to newest; tie-break lexicographically by filename.
	sort.Slice(candidates, func(i, j int) bool {
		if !candidates[i].modTime.Equal(candidates[j].modTime) {
			return candidates[i].modTime.Before(candidates[j].modTime)
		}
		return candidates[i].name < candidates[j].name
	})

	res := SnapshotPruneResult{
		Retained: []string{},
		Removed:  []string{},
	}
	if len(candidates) <= keepLast {
		for _, c := range candidates {
			res.Retained = append(res.Retained, c.name)
		}
		return res, nil
	}

	cutoff := len(candidates) - keepLast
	for _, old := range candidates[:cutoff] {
		if err := os.Remove(filepath.Join(cleanDir, old.name)); err != nil {
			return res, err
		}
		res.Removed = append(res.Removed, old.name)
		res.BytesReclaimed += old.size
	}
	for _, kept := range candidates[cutoff:] {
		res.Retained = append(res.Retained, kept.name)
	}
	return res, nil
}

// ============================================================================
// 3. Turnkey Containerless Production Ops Bundle Synthesizer & Verifier
// ============================================================================

// ProductionBundleSpec configures containerless systemd, backup timer, launchd, and environment templates for a service.
type ProductionBundleSpec struct {
	ServiceName        string             `json:"service_name"`
	Description        string             `json:"description"`
	BinaryPath         string             `json:"binary_path"`
	Args               []string           `json:"args,omitempty"`
	WorkingDir         string             `json:"working_dir"`
	DataDir            string             `json:"data_dir"`
	BackupDir          string             `json:"backup_dir"`
	ListenAddr         string             `json:"listen_addr"`
	ServiceUser        string             `json:"service_user"`
	ServiceGroup       string             `json:"service_group"`
	MemoryMaxMB        int                `json:"memory_max_mb"`
	CPUQuotaPercent    int                `json:"cpu_quota_percent"`
	MaxOpenFiles       int                `json:"max_open_files"`
	EnableMTLS         bool               `json:"enable_mtls"`
	OTLPEndpoint       string             `json:"otlp_endpoint,omitempty"`
	BackupCronSchedule string             `json:"backup_cron_schedule"`
	BackupKeepLast     int                `json:"backup_keep_last"`
	EnvDefaults        map[string]string  `json:"env_defaults,omitempty"`
	SigningPrivateKey  ed25519.PrivateKey `json:"-"`
}

// ProductionBundleResult describes all files and digests synthesized by SynthesizeProductionBundle.
type ProductionBundleResult struct {
	OutputDir                string            `json:"output_dir"`
	SystemdUnitPath          string            `json:"systemd_unit_path"`
	SystemdBackupTimerPath   string            `json:"systemd_backup_timer_path"`
	SystemdBackupServicePath string            `json:"systemd_backup_service_path"`
	LaunchdPlistPath         string            `json:"launchd_plist_path"`
	EnvTemplatePath          string            `json:"env_template_path"`
	ManifestPath             string            `json:"manifest_path"`
	FileDigests              map[string]string `json:"file_digests"`
	ManifestSignatureHex     string            `json:"manifest_signature_hex,omitempty"`
}

// ProductionBundleManifest represents the canonical BUNDLE_MANIFEST.json document.
type ProductionBundleManifest struct {
	SchemaVersion string            `json:"schema_version"`
	ServiceName   string            `json:"service_name"`
	Files         map[string]string `json:"files"`
	PublicKeyHex  string            `json:"public_key_hex,omitempty"`
	SignatureHex  string            `json:"signature_hex,omitempty"`
}

func validateServiceName(name string) error {
	if len(name) < 2 || len(name) > 63 {
		return fmt.Errorf("%w: service_name %q must match ^[a-z0-9][a-z0-9_-]{1,62}$", ErrInvalidBundleSpec, name)
	}
	c0 := name[0]
	if !((c0 >= 'a' && c0 <= 'z') || (c0 >= '0' && c0 <= '9')) {
		return fmt.Errorf("%w: service_name %q must start with [a-z0-9]", ErrInvalidBundleSpec, name)
	}
	for i := 1; i < len(name); i++ {
		c := name[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
			return fmt.Errorf("%w: service_name %q contains invalid character %q", ErrInvalidBundleSpec, name, c)
		}
	}
	return nil
}

func rejectControlChars(field, val string) error {
	for _, r := range val {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("%w: %s contains control or newline character", ErrInvalidBundleSpec, field)
		}
	}
	return nil
}

func validateSafePOSIXIdentifier(field, val string) error {
	if len(val) == 0 || len(val) > 32 {
		return fmt.Errorf("%w: %s %q must be 1..32 characters", ErrInvalidBundleSpec, field, val)
	}
	for i := 0; i < len(val); i++ {
		c := val[i]
		if i == 0 {
			if !((c >= 'a' && c <= 'z') || c == '_') {
				return fmt.Errorf("%w: %s %q must start with [a-z_]", ErrInvalidBundleSpec, field, val)
			}
			continue
		}
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
			return fmt.Errorf("%w: %s %q contains unsafe character %q", ErrInvalidBundleSpec, field, val, c)
		}
	}
	return nil
}

func validateSafeAbsPath(field, p string) (string, error) {
	if err := rejectControlChars(field, p); err != nil {
		return "", err
	}
	trimmed := strings.TrimSpace(p)
	if !strings.HasPrefix(trimmed, "/") {
		return "", fmt.Errorf("%w: %s %q must be an absolute path", ErrInvalidBundleSpec, field, p)
	}
	for _, seg := range strings.Split(trimmed, "/") {
		if seg == ".." {
			return "", fmt.Errorf("%w: %s %q must not contain '..'", ErrPathEscape, field, p)
		}
	}
	return filepath.ToSlash(filepath.Clean(trimmed)), nil
}

func validateEnvKey(key string) error {
	if len(key) == 0 {
		return fmt.Errorf("%w: empty environment variable key", ErrInvalidBundleSpec)
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		if i == 0 && !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '_') {
			return fmt.Errorf("%w: invalid environment variable key %q", ErrInvalidBundleSpec, key)
		}
		if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_') {
			return fmt.Errorf("%w: invalid environment variable key %q", ErrInvalidBundleSpec, key)
		}
	}
	return nil
}

func normalizeProductionBundleSpec(spec ProductionBundleSpec) (ProductionBundleSpec, error) {
	if err := validateServiceName(spec.ServiceName); err != nil {
		return ProductionBundleSpec{}, err
	}
	if len(spec.SigningPrivateKey) > 0 && len(spec.SigningPrivateKey) != ed25519.PrivateKeySize {
		return ProductionBundleSpec{}, fmt.Errorf("%w: invalid ed25519 private key length %d", ErrInvalidSignature, len(spec.SigningPrivateKey))
	}

	if strings.TrimSpace(spec.Description) == "" {
		spec.Description = fmt.Sprintf("RawGo containerless production service (%s)", spec.ServiceName)
	}
	if err := rejectControlChars("description", spec.Description); err != nil {
		return ProductionBundleSpec{}, err
	}

	if strings.TrimSpace(spec.BinaryPath) == "" {
		spec.BinaryPath = "/opt/rawgo/bin/" + spec.ServiceName
	}
	binPath, err := validateSafeAbsPath("binary_path", spec.BinaryPath)
	if err != nil {
		return ProductionBundleSpec{}, err
	}
	spec.BinaryPath = binPath

	for i, arg := range spec.Args {
		if err := rejectControlChars(fmt.Sprintf("args[%d]", i), arg); err != nil {
			return ProductionBundleSpec{}, err
		}
	}

	if strings.TrimSpace(spec.WorkingDir) == "" {
		spec.WorkingDir = "/var/lib/rawgo/" + spec.ServiceName
	}
	workDir, err := validateSafeAbsPath("working_dir", spec.WorkingDir)
	if err != nil {
		return ProductionBundleSpec{}, err
	}
	spec.WorkingDir = workDir

	if strings.TrimSpace(spec.DataDir) == "" {
		spec.DataDir = spec.WorkingDir + "/data"
	}
	dataDir, err := validateSafeAbsPath("data_dir", spec.DataDir)
	if err != nil {
		return ProductionBundleSpec{}, err
	}
	spec.DataDir = dataDir

	if strings.TrimSpace(spec.BackupDir) == "" {
		spec.BackupDir = "/var/backups/rawgo/" + spec.ServiceName
	}
	backupDir, err := validateSafeAbsPath("backup_dir", spec.BackupDir)
	if err != nil {
		return ProductionBundleSpec{}, err
	}
	spec.BackupDir = backupDir

	if strings.TrimSpace(spec.ListenAddr) == "" {
		spec.ListenAddr = ":8443"
	}
	if err := rejectControlChars("listen_addr", spec.ListenAddr); err != nil {
		return ProductionBundleSpec{}, err
	}

	if strings.TrimSpace(spec.ServiceUser) == "" {
		spec.ServiceUser = "rawgo"
	}
	if err := validateSafePOSIXIdentifier("service_user", spec.ServiceUser); err != nil {
		return ProductionBundleSpec{}, err
	}

	if strings.TrimSpace(spec.ServiceGroup) == "" {
		spec.ServiceGroup = "rawgo"
	}
	if err := validateSafePOSIXIdentifier("service_group", spec.ServiceGroup); err != nil {
		return ProductionBundleSpec{}, err
	}

	if spec.MemoryMaxMB <= 0 {
		spec.MemoryMaxMB = 512
	}
	if spec.CPUQuotaPercent <= 0 {
		spec.CPUQuotaPercent = 200
	}
	if spec.MaxOpenFiles <= 0 {
		spec.MaxOpenFiles = 65536
	}

	if err := rejectControlChars("otlp_endpoint", spec.OTLPEndpoint); err != nil {
		return ProductionBundleSpec{}, err
	}

	if strings.TrimSpace(spec.BackupCronSchedule) == "" {
		spec.BackupCronSchedule = "0 */6 * * *"
	}
	if err := rejectControlChars("backup_cron_schedule", spec.BackupCronSchedule); err != nil {
		return ProductionBundleSpec{}, err
	}

	if spec.BackupKeepLast <= 0 {
		spec.BackupKeepLast = 14
	}

	for k, v := range spec.EnvDefaults {
		if err := validateEnvKey(k); err != nil {
			return ProductionBundleSpec{}, err
		}
		if err := rejectControlChars("env_defaults["+k+"]", v); err != nil {
			return ProductionBundleSpec{}, err
		}
	}

	return spec, nil
}

func quoteSystemdArg(arg string) string {
	if arg != "" && !strings.ContainsAny(arg, " \t\"\\$") {
		return arg
	}
	escaped := strings.ReplaceAll(arg, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	escaped = strings.ReplaceAll(escaped, `$`, `$$`)
	return `"` + escaped + `"`
}

func cronToSystemdOnCalendar(schedule string) string {
	s := strings.TrimSpace(schedule)
	switch s {
	case "@hourly", "0 * * * *":
		return "*-*-* *:00:00"
	case "@daily", "0 0 * * *":
		return "*-*-* 00:00:00"
	case "@weekly", "0 0 * * 0":
		return "Sun *-*-* 00:00:00"
	case "@monthly", "0 0 1 * *":
		return "*-*-01 00:00:00"
	}
	fields := strings.Fields(s)
	if len(fields) == 5 && fields[2] == "*" && fields[3] == "*" && fields[4] == "*" {
		minField, hourField := fields[0], fields[1]
		if strings.HasPrefix(minField, "*/") && hourField == "*" {
			if step, err := strconv.Atoi(strings.TrimPrefix(minField, "*/")); err == nil && step > 0 {
				return fmt.Sprintf("*-*-* *:00/%d:00", step)
			}
		}
		if minVal, mErr := strconv.Atoi(minField); mErr == nil && minVal >= 0 && minVal < 60 {
			if strings.HasPrefix(hourField, "*/") {
				if step, err := strconv.Atoi(strings.TrimPrefix(hourField, "*/")); err == nil && step > 0 {
					return fmt.Sprintf("*-*-* 00/%d:%02d:00", step, minVal)
				}
			}
			if hourVal, hErr := strconv.Atoi(hourField); hErr == nil && hourVal >= 0 && hourVal < 24 {
				return fmt.Sprintf("*-*-* %02d:%02d:00", hourVal, minVal)
			}
		}
	}
	return s
}

func xmlEscape(s string) string {
	var buf bytes.Buffer
	_ = xml.EscapeText(&buf, []byte(s))
	return buf.String()
}

func buildBundleEnvMap(spec ProductionBundleSpec) map[string]string {
	m := map[string]string{
		"APP_ENV":                        "production",
		"APP_SECRET":                     "CHANGE_ME_GENERATE_WITH_OPENSSL_RAND_HEX_32",
		"BACKUP_DIR":                     spec.BackupDir,
		"BACKUP_KEEP_LAST":               strconv.Itoa(spec.BackupKeepLast),
		"DATA_DIR":                       spec.DataDir,
		"LISTEN_ADDR":                    spec.ListenAddr,
		"OAUTH_TLS_BOUND_ACCESS_TOKENS":  strconv.FormatBool(spec.EnableMTLS),
		"OAUTH_TRUSTED_CLIENT_CA_FILE":   "",
		"OTLP_ENDPOINT":                  strings.TrimSpace(spec.OTLPEndpoint),
		"SQLITE_BUSY_TIMEOUT_MS":         "5000",
		"SQLITE_JOURNAL_MODE":            "WAL",
		"TLS_CERT_FILE":                  fmt.Sprintf("/etc/rawgo/%s/tls/server.crt", spec.ServiceName),
		"TLS_KEY_FILE":                   fmt.Sprintf("/etc/rawgo/%s/tls/server.key", spec.ServiceName),
	}
	if spec.EnableMTLS {
		m["OAUTH_TRUSTED_CLIENT_CA_FILE"] = fmt.Sprintf("/etc/rawgo/%s/tls/client-ca.pem", spec.ServiceName)
	}
	for k, v := range spec.EnvDefaults {
		m[k] = v
	}
	if strings.TrimSpace(m["APP_SECRET"]) == "" {
		m["APP_SECRET"] = "CHANGE_ME_GENERATE_WITH_OPENSSL_RAND_HEX_32"
	}
	return m
}

func renderSystemdServiceUnit(spec ProductionBundleSpec) []byte {
	execParts := make([]string, 0, 1+len(spec.Args))
	execParts = append(execParts, quoteSystemdArg(spec.BinaryPath))
	for _, a := range spec.Args {
		execParts = append(execParts, quoteSystemdArg(a))
	}

	var b strings.Builder
	b.WriteString("[Unit]\n")
	b.WriteString("Description=" + spec.Description + "\n")
	b.WriteString("After=network-online.target\n")
	b.WriteString("Wants=network-online.target\n\n")
	b.WriteString("[Service]\n")
	b.WriteString("Type=simple\n")
	b.WriteString("User=" + spec.ServiceUser + "\n")
	b.WriteString("Group=" + spec.ServiceGroup + "\n")
	b.WriteString("WorkingDirectory=" + spec.WorkingDir + "\n")
	b.WriteString("EnvironmentFile=/etc/rawgo/" + spec.ServiceName + ".env\n")
	b.WriteString("ExecStart=" + strings.Join(execParts, " ") + "\n")
	b.WriteString("ExecReload=/bin/kill -HUP $MAINPID\n")
	b.WriteString("Restart=on-failure\n")
	b.WriteString("RestartSec=3s\n")
	b.WriteString("TimeoutStopSec=30s\n")
	b.WriteString("KillMode=control-group\n")
	b.WriteString(fmt.Sprintf("LimitNOFILE=%d\n", spec.MaxOpenFiles))
	b.WriteString(fmt.Sprintf("MemoryMax=%dM\n", spec.MemoryMaxMB))
	b.WriteString(fmt.Sprintf("CPUQuota=%d%%\n", spec.CPUQuotaPercent))
	b.WriteString("NoNewPrivileges=yes\n")
	b.WriteString("ProtectSystem=strict\n")
	b.WriteString("ProtectHome=yes\n")
	b.WriteString("PrivateTmp=yes\n")
	b.WriteString("PrivateDevices=yes\n")
	b.WriteString("ProtectKernelTunables=yes\n")
	b.WriteString("ProtectControlGroups=yes\n")
	b.WriteString("ProtectKernelModules=yes\n")
	b.WriteString("RestrictSUIDSGID=yes\n")
	b.WriteString("LockPersonality=yes\n")
	b.WriteString("ReadWritePaths=" + spec.DataDir + " " + spec.BackupDir + "\n\n")
	b.WriteString("[Install]\n")
	b.WriteString("WantedBy=multi-user.target\n")
	return []byte(b.String())
}

func renderSystemdBackupServiceUnit(spec ProductionBundleSpec) []byte {
	var b strings.Builder
	b.WriteString("[Unit]\n")
	b.WriteString("Description=Online SQLite hot-backup and snapshot pruning for " + spec.ServiceName + "\n")
	b.WriteString("After=" + spec.ServiceName + ".service\n\n")
	b.WriteString("[Service]\n")
	b.WriteString("Type=oneshot\n")
	b.WriteString("User=" + spec.ServiceUser + "\n")
	b.WriteString("Group=" + spec.ServiceGroup + "\n")
	b.WriteString("WorkingDirectory=" + spec.WorkingDir + "\n")
	b.WriteString("EnvironmentFile=/etc/rawgo/" + spec.ServiceName + ".env\n")
	b.WriteString(fmt.Sprintf(
		"ExecStart=%s backup --data-dir %s --backup-dir %s --keep-last %d\n",
		quoteSystemdArg(spec.BinaryPath),
		quoteSystemdArg(spec.DataDir),
		quoteSystemdArg(spec.BackupDir),
		spec.BackupKeepLast,
	))
	b.WriteString("NoNewPrivileges=yes\n")
	b.WriteString("ProtectSystem=strict\n")
	b.WriteString("ProtectHome=yes\n")
	b.WriteString("PrivateTmp=yes\n")
	b.WriteString("PrivateDevices=yes\n")
	b.WriteString("ReadWritePaths=" + spec.DataDir + " " + spec.BackupDir + "\n")
	return []byte(b.String())
}

func renderSystemdBackupTimerUnit(spec ProductionBundleSpec) []byte {
	onCalendar := cronToSystemdOnCalendar(spec.BackupCronSchedule)
	var b strings.Builder
	b.WriteString("[Unit]\n")
	b.WriteString("Description=Scheduled online SQLite snapshot timer for " + spec.ServiceName + "\n\n")
	b.WriteString("[Timer]\n")
	b.WriteString("# Cron schedule: " + spec.BackupCronSchedule + "\n")
	b.WriteString("OnCalendar=" + onCalendar + "\n")
	b.WriteString("Persistent=true\n")
	b.WriteString("RandomizedDelaySec=30s\n")
	b.WriteString("Unit=" + spec.ServiceName + "-backup.service\n\n")
	b.WriteString("[Install]\n")
	b.WriteString("WantedBy=timers.target\n")
	return []byte(b.String())
}

func renderLaunchdPlist(spec ProductionBundleSpec, envMap map[string]string) []byte {
	keys := make([]string, 0, len(envMap))
	for k := range envMap {
		if k == "APP_SECRET" {
			continue // Never embed secret placeholders directly into plist EnvironmentVariables when env file is used
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	b.WriteString(`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` + "\n")
	b.WriteString(`<plist version="1.0">` + "\n")
	b.WriteString("<dict>\n")
	b.WriteString("  <key>Label</key>\n")
	b.WriteString("  <string>com.rawgo." + xmlEscape(spec.ServiceName) + "</string>\n")
	b.WriteString("  <key>ProgramArguments</key>\n")
	b.WriteString("  <array>\n")
	b.WriteString("    <string>" + xmlEscape(spec.BinaryPath) + "</string>\n")
	for _, arg := range spec.Args {
		b.WriteString("    <string>" + xmlEscape(arg) + "</string>\n")
	}
	b.WriteString("  </array>\n")
	b.WriteString("  <key>WorkingDirectory</key>\n")
	b.WriteString("  <string>" + xmlEscape(spec.WorkingDir) + "</string>\n")
	b.WriteString("  <key>UserName</key>\n")
	b.WriteString("  <string>" + xmlEscape(spec.ServiceUser) + "</string>\n")
	b.WriteString("  <key>GroupName</key>\n")
	b.WriteString("  <string>" + xmlEscape(spec.ServiceGroup) + "</string>\n")
	b.WriteString("  <key>RunAtLoad</key>\n")
	b.WriteString("  <true/>\n")
	b.WriteString("  <key>KeepAlive</key>\n")
	b.WriteString("  <true/>\n")
	b.WriteString("  <key>ThrottleInterval</key>\n")
	b.WriteString("  <integer>5</integer>\n")
	b.WriteString("  <key>SoftResourceLimits</key>\n")
	b.WriteString("  <dict>\n")
	b.WriteString("    <key>NumberOfFiles</key>\n")
	b.WriteString(fmt.Sprintf("    <integer>%d</integer>\n", spec.MaxOpenFiles))
	b.WriteString("  </dict>\n")
	b.WriteString("  <key>HardResourceLimits</key>\n")
	b.WriteString("  <dict>\n")
	b.WriteString("    <key>NumberOfFiles</key>\n")
	b.WriteString(fmt.Sprintf("    <integer>%d</integer>\n", spec.MaxOpenFiles))
	b.WriteString("  </dict>\n")
	b.WriteString("  <key>EnvironmentVariables</key>\n")
	b.WriteString("  <dict>\n")
	for _, k := range keys {
		b.WriteString("    <key>" + xmlEscape(k) + "</key>\n")
		b.WriteString("    <string>" + xmlEscape(envMap[k]) + "</string>\n")
	}
	b.WriteString("  </dict>\n")
	b.WriteString("  <key>StandardOutPath</key>\n")
	b.WriteString("  <string>/var/log/rawgo/" + xmlEscape(spec.ServiceName) + ".stdout.log</string>\n")
	b.WriteString("  <key>StandardErrorPath</key>\n")
	b.WriteString("  <string>/var/log/rawgo/" + xmlEscape(spec.ServiceName) + ".stderr.log</string>\n")
	b.WriteString("</dict>\n")
	b.WriteString("</plist>\n")
	return []byte(b.String())
}

func renderEnvTemplate(spec ProductionBundleSpec, envMap map[string]string) []byte {
	keys := make([]string, 0, len(envMap))
	for k := range envMap {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var b strings.Builder
	b.WriteString("# RawGo production environment configuration template (" + spec.ServiceName + ")\n")
	b.WriteString("# Copy to /etc/rawgo/" + spec.ServiceName + ".env (chmod 0600) and generate real secrets before starting.\n")
	for _, k := range keys {
		b.WriteString(k + "=" + envMap[k] + "\n")
	}
	return []byte(b.String())
}

func sha256HexBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func computeBundleManifestDigest(schemaVersion, serviceName string, files map[string]string) string {
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)

	var b strings.Builder
	b.WriteString(schemaVersion)
	b.WriteByte('|')
	b.WriteString(serviceName)
	for _, p := range paths {
		b.WriteByte('|')
		b.WriteString(p)
		b.WriteByte('=')
		b.WriteString(files[p])
	}
	return computeSHA256Digest([]byte(b.String()))
}

func buildBundleAttestation(manifest ProductionBundleManifest, keyID string) ArtifactAttestation {
	inputs := make(map[string]string, len(manifest.Files))
	for k, v := range manifest.Files {
		inputs[k] = v
	}
	return ArtifactAttestation{
		ManifestDigest: computeBundleManifestDigest(manifest.SchemaVersion, manifest.ServiceName, manifest.Files),
		ProfileName:    manifest.ServiceName,
		ProfileSchema:  manifest.SchemaVersion,
		SourceRevision: "ops-bundle",
		BuilderID:      "rawgo-deploy",
		BuildInputs:    inputs,
		Algorithm:      "ed25519",
		KeyID:          keyID,
		SignedAt:       bundleCanonicalSignedAt,
		SignatureHex:   manifest.SignatureHex,
	}
}

func writeBundleFileWithPerm(destPath string, data []byte, perm os.FileMode) error {
	if err := writeFileAtomicSync(destPath, data, perm); err != nil {
		return err
	}
	return os.Chmod(destPath, perm)
}

// SynthesizeProductionBundle generates hardened systemd service/backup/timer units, a macOS launchd plist,
// a 0600 environment template with zero hardcoded secrets, and a canonical (optionally Ed25519-signed) BUNDLE_MANIFEST.json.
func SynthesizeProductionBundle(outDir string, spec ProductionBundleSpec) (*ProductionBundleResult, error) {
	if strings.TrimSpace(outDir) == "" {
		return nil, fmt.Errorf("%w: outDir is required", ErrInvalidBundleSpec)
	}
	normSpec, err := normalizeProductionBundleSpec(spec)
	if err != nil {
		return nil, err
	}
	cleanOut := filepath.Clean(strings.TrimSpace(outDir))
	if err := os.MkdirAll(cleanOut, 0o755); err != nil {
		return nil, err
	}

	envMap := buildBundleEnvMap(normSpec)

	relService := "systemd/" + normSpec.ServiceName + ".service"
	relBackupSvc := "systemd/" + normSpec.ServiceName + "-backup.service"
	relBackupTimer := "systemd/" + normSpec.ServiceName + "-backup.timer"
	relPlist := "launchd/com.rawgo." + normSpec.ServiceName + ".plist"
	relEnv := "config/" + normSpec.ServiceName + ".env.example"

	type generatedEntry struct {
		relPath string
		content []byte
		perm    os.FileMode
	}
	generated := []generatedEntry{
		{relPath: relEnv, content: renderEnvTemplate(normSpec, envMap), perm: 0o600},
		{relPath: relPlist, content: renderLaunchdPlist(normSpec, envMap), perm: 0o644},
		{relPath: relBackupSvc, content: renderSystemdBackupServiceUnit(normSpec), perm: 0o644},
		{relPath: relBackupTimer, content: renderSystemdBackupTimerUnit(normSpec), perm: 0o644},
		{relPath: relService, content: renderSystemdServiceUnit(normSpec), perm: 0o644},
	}

	fileDigests := make(map[string]string, len(generated))
	for _, g := range generated {
		dest := filepath.Join(cleanOut, filepath.FromSlash(g.relPath))
		if err := writeBundleFileWithPerm(dest, g.content, g.perm); err != nil {
			return nil, err
		}
		fileDigests[g.relPath] = sha256HexBytes(g.content)
	}

	manifest := ProductionBundleManifest{
		SchemaVersion: OpsBundleSchemaV1,
		ServiceName:   normSpec.ServiceName,
		Files:         fileDigests,
	}

	if len(normSpec.SigningPrivateKey) == ed25519.PrivateKeySize {
		pub := normSpec.SigningPrivateKey.Public().(ed25519.PublicKey)
		manifest.PublicKeyHex = hex.EncodeToString(pub)
		att, signErr := SignArtifactEd25519(buildBundleAttestation(manifest, manifest.PublicKeyHex), manifest.PublicKeyHex, normSpec.SigningPrivateKey)
		if signErr != nil {
			return nil, signErr
		}
		manifest.SignatureHex = att.SignatureHex
	}

	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, err
	}
	manifestBytes = append(manifestBytes, '\n')
	manifestPath := filepath.Join(cleanOut, "BUNDLE_MANIFEST.json")
	if err := writeBundleFileWithPerm(manifestPath, manifestBytes, 0o644); err != nil {
		return nil, err
	}

	digestsCopy := make(map[string]string, len(fileDigests))
	for k, v := range fileDigests {
		digestsCopy[k] = v
	}

	return &ProductionBundleResult{
		OutputDir:                cleanOut,
		SystemdUnitPath:          filepath.Join(cleanOut, filepath.FromSlash(relService)),
		SystemdBackupTimerPath:   filepath.Join(cleanOut, filepath.FromSlash(relBackupTimer)),
		SystemdBackupServicePath: filepath.Join(cleanOut, filepath.FromSlash(relBackupSvc)),
		LaunchdPlistPath:         filepath.Join(cleanOut, filepath.FromSlash(relPlist)),
		EnvTemplatePath:          filepath.Join(cleanOut, filepath.FromSlash(relEnv)),
		ManifestPath:             manifestPath,
		FileDigests:              digestsCopy,
		ManifestSignatureHex:     manifest.SignatureHex,
	}, nil
}

// VerifyProductionBundle verifies that every file listed in BUNDLE_MANIFEST.json exists as a regular file,
// matches its recorded SHA-256 digest, that no unexpected files were injected into bundleDir,
// and verifies the Ed25519 signature via VerifyArtifactEd25519 when pubKey != nil.
func VerifyProductionBundle(bundleDir string, pubKey ed25519.PublicKey) error {
	if strings.TrimSpace(bundleDir) == "" {
		return fmt.Errorf("%w: bundleDir is required", ErrInvalidBundleSpec)
	}
	cleanDir := filepath.Clean(strings.TrimSpace(bundleDir))
	manifestPath := filepath.Join(cleanDir, "BUNDLE_MANIFEST.json")

	manifestInfo, err := os.Lstat(manifestPath)
	if err != nil {
		return err
	}
	if !manifestInfo.Mode().IsRegular() {
		return fmt.Errorf("%w: BUNDLE_MANIFEST.json is not a regular file", ErrDigestMismatch)
	}

	rawManifest, err := os.ReadFile(manifestPath)
	if err != nil {
		return err
	}
	var manifest ProductionBundleManifest
	if err := json.Unmarshal(rawManifest, &manifest); err != nil {
		return fmt.Errorf("%w: corrupt BUNDLE_MANIFEST.json: %v", ErrInvalidBundleSpec, err)
	}
	if manifest.SchemaVersion != OpsBundleSchemaV1 {
		return fmt.Errorf("%w: unsupported schema_version %q (expected %q)", ErrInvalidBundleSpec, manifest.SchemaVersion, OpsBundleSchemaV1)
	}
	if err := validateServiceName(manifest.ServiceName); err != nil {
		return err
	}
	if len(manifest.Files) == 0 {
		return fmt.Errorf("%w: BUNDLE_MANIFEST.json lists zero files", ErrInvalidBundleSpec)
	}

	for relPath, expectedSHA := range manifest.Files {
		cleanRel := filepath.ToSlash(filepath.Clean(relPath))
		if cleanRel != relPath || cleanRel == "" || cleanRel == "." || cleanRel == ".." ||
			strings.HasPrefix(cleanRel, "/") || strings.HasPrefix(cleanRel, "../") || cleanRel == "BUNDLE_MANIFEST.json" {
			return fmt.Errorf("%w: invalid manifest file path %q", ErrPathEscape, relPath)
		}
		fullPath := filepath.Join(cleanDir, filepath.FromSlash(cleanRel))
		st, statErr := os.Lstat(fullPath)
		if statErr != nil {
			return fmt.Errorf("%w: missing bundle file %q: %v", ErrDigestMismatch, relPath, statErr)
		}
		if !st.Mode().IsRegular() {
			return fmt.Errorf("%w: bundle entry %q is not a regular file", ErrDigestMismatch, relPath)
		}
		content, readErr := os.ReadFile(fullPath)
		if readErr != nil {
			return readErr
		}
		actualSHA := sha256HexBytes(content)
		if actualSHA != expectedSHA {
			return fmt.Errorf("%w: %q sha256 mismatch (expected %s, got %s)", ErrDigestMismatch, relPath, expectedSHA, actualSHA)
		}
	}

	err = filepath.WalkDir(cleanDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		rel, relErr := filepath.Rel(cleanDir, p)
		if relErr != nil {
			return relErr
		}
		relSlash := filepath.ToSlash(rel)
		if relSlash == "BUNDLE_MANIFEST.json" {
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("%w: unexpected non-regular entry %q in bundle", ErrDigestMismatch, relSlash)
		}
		if _, ok := manifest.Files[relSlash]; !ok {
			return fmt.Errorf("%w: unexpected unlisted file %q in bundle", ErrDigestMismatch, relSlash)
		}
		return nil
	})
	if err != nil {
		return err
	}

	if pubKey != nil {
		if len(pubKey) != ed25519.PublicKeySize {
			return fmt.Errorf("%w: invalid ed25519 public key length %d", ErrInvalidSignature, len(pubKey))
		}
		if strings.TrimSpace(manifest.SignatureHex) == "" {
			return fmt.Errorf("%w: bundle manifest is unsigned", ErrInvalidSignature)
		}
		expectedPubHex := hex.EncodeToString(pubKey)
		if manifest.PublicKeyHex != "" && manifest.PublicKeyHex != expectedPubHex {
			return fmt.Errorf("%w: public_key_hex mismatch", ErrInvalidSignature)
		}
		att := buildBundleAttestation(manifest, expectedPubHex)
		if err := VerifyArtifactEd25519(att, att.ManifestDigest, pubKey); err != nil {
			return err
		}
	}

	return nil
}
