package control

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/providers"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/vcs"
	"github.com/ericsonweah/rawgo/primitives/acme"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/storage"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// 1. Automated RFC 8555 ACME TLS (HTTP-01 / TLS-ALPN-01 / DNS-01) & Renewal
// ============================================================================

// IssueDomainTLSInput configures X.509 issuance or renewal via RFC 8555 ACME v2.
type IssueDomainTLSInput struct {
	OrgID         string `json:"org_id"`
	EnvID         string `json:"env_id"`
	Domain        string `json:"domain"`
	IssuerMode    string `json:"issuer_mode,omitempty"`    // "acme_local_ca", "acme_directory"
	DirectoryURL  string `json:"directory_url,omitempty"`  // Let's Encrypt Prod/Staging or custom ACME v2 directory
	ChallengeType string `json:"challenge_type,omitempty"` // "http-01", "tls-alpn-01", "dns-01"
	ContactEmail  string `json:"contact_email,omitempty"`
	AutoRenew     *bool  `json:"auto_renew,omitempty"`
	ForceRenew    bool   `json:"force_renew,omitempty"`
}

// clusterACMEChallengeSolver implements acme.DistributedChallengeSolver across all
// enrolled servers in an Environment's cluster pool over pinned mTLS RPC.
type clusterACMEChallengeSolver struct {
	svc     *Service
	orgID   string
	servers []domain.Server
}

func (cs *clusterACMEChallengeSolver) PresentHTTP01(ctx context.Context, domainName, token, keyAuth string) error {
	if len(cs.servers) == 0 {
		return fmt.Errorf("%w: http-01 challenge requires at least one online enrolled server", ErrInvalidInput)
	}
	for _, srv := range cs.servers {
		if srv.RPCAddr == "" {
			continue
		}
		cli, err := cs.svc.dialServerAgent(ctx, cs.orgID, srv)
		if err != nil {
			return fmt.Errorf("stage http-01 on %s: %w", srv.Name, err)
		}
		var resp agent.PresentACMEChallengeResp
		callErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "PresentACMEChallenge", agent.PresentACMEChallengeReq{
			ChallengeType: acme.ChallengeHTTP01,
			Domain:        domainName,
			Token:         token,
			KeyAuth:       keyAuth,
		}, &resp, rpc.CallOptions{Version: agent.AgentContractV2})
		_ = cli.Close()
		if callErr != nil {
			return fmt.Errorf("stage http-01 on %s: %w", srv.Name, callErr)
		}
	}
	return nil
}

func (cs *clusterACMEChallengeSolver) CleanUpHTTP01(ctx context.Context, domainName, token string) error {
	for _, srv := range cs.servers {
		if srv.RPCAddr == "" {
			continue
		}
		if cli, err := cs.svc.dialServerAgent(ctx, cs.orgID, srv); err == nil {
			var resp agent.ClearACMEChallengeResp
			_ = invokeAgentRPC(ctx, cli, agent.AgentServiceName, "ClearACMEChallenge", agent.ClearACMEChallengeReq{
				ChallengeType: acme.ChallengeHTTP01,
				Domain:        domainName,
				Token:         token,
			}, &resp, rpc.CallOptions{Version: agent.AgentContractV2})
			_ = cli.Close()
		}
	}
	return nil
}

func (cs *clusterACMEChallengeSolver) PresentTLSALPN01(ctx context.Context, domainName, keyAuth string, certPEM, keyPEM []byte) error {
	if len(cs.servers) == 0 {
		return fmt.Errorf("%w: tls-alpn-01 challenge requires at least one online enrolled server", ErrInvalidInput)
	}
	for _, srv := range cs.servers {
		if srv.RPCAddr == "" {
			continue
		}
		cli, err := cs.svc.dialServerAgent(ctx, cs.orgID, srv)
		if err != nil {
			return fmt.Errorf("stage tls-alpn-01 on %s: %w", srv.Name, err)
		}
		var resp agent.PresentACMEChallengeResp
		callErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "PresentACMEChallenge", agent.PresentACMEChallengeReq{
			ChallengeType: acme.ChallengeTLSALPN01,
			Domain:        domainName,
			KeyAuth:       keyAuth,
			CertPEM:       string(certPEM),
			KeyPEM:        string(keyPEM),
		}, &resp, rpc.CallOptions{Version: agent.AgentContractV2})
		_ = cli.Close()
		if callErr != nil {
			return fmt.Errorf("stage tls-alpn-01 on %s: %w", srv.Name, callErr)
		}
	}
	return nil
}

func (cs *clusterACMEChallengeSolver) CleanUpTLSALPN01(ctx context.Context, domainName string) error {
	for _, srv := range cs.servers {
		if srv.RPCAddr == "" {
			continue
		}
		if cli, err := cs.svc.dialServerAgent(ctx, cs.orgID, srv); err == nil {
			var resp agent.ClearACMEChallengeResp
			_ = invokeAgentRPC(ctx, cli, agent.AgentServiceName, "ClearACMEChallenge", agent.ClearACMEChallengeReq{
				ChallengeType: acme.ChallengeTLSALPN01,
				Domain:        domainName,
			}, &resp, rpc.CallOptions{Version: agent.AgentContractV2})
			_ = cli.Close()
		}
	}
	return nil
}

var localCAMutex sync.Mutex

// IssueDomainTLSWithOptions issues or renews an X.509 certificate using RFC 8555 ACME v2
// ("http-01", "tls-alpn-01", or "dns-01") against either an external ACME directory
// (Let's Encrypt Prod/Staging or custom Pebble/Step-CA) or RawGo's built-in LocalTestCA,
// and installs the resulting SNI certificate across all cluster hosts serving envID.
func (s *Service) IssueDomainTLSWithOptions(ctx context.Context, actor *domain.User, in IssueDomainTLSInput) (domain.DomainTLSRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleOperator, "tls.issue")
	if err != nil {
		return domain.DomainTLSRecord{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.DomainTLSRecord{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, in.EnvID, in.OrgID)
	if err != nil {
		return domain.DomainTLSRecord{}, err
	}
	dom := strings.ToLower(strings.TrimSpace(defaultStr(in.Domain, env.Domain)))
	if dom == "" {
		return domain.DomainTLSRecord{}, fmt.Errorf("%w: domain name is required", ErrInvalidInput)
	}

	issuerMode := strings.ToLower(strings.TrimSpace(in.IssuerMode))
	dirURL := strings.TrimSpace(in.DirectoryURL)
	if dirURL != "" && issuerMode == "" {
		issuerMode = "acme_directory"
	}
	if issuerMode == "" {
		issuerMode = "acme_local_ca"
	}
	if issuerMode != "acme_local_ca" && issuerMode != "acme_directory" {
		return domain.DomainTLSRecord{}, fmt.Errorf("%w: unsupported issuer_mode %q", ErrInvalidInput, in.IssuerMode)
	}

	chalType := strings.ToLower(strings.TrimSpace(in.ChallengeType))
	if chalType == "" {
		if issuerMode == "acme_directory" {
			chalType = acme.ChallengeHTTP01
		} else {
			chalType = acme.ChallengeDNS01
		}
	}
	switch chalType {
	case acme.ChallengeHTTP01, acme.ChallengeTLSALPN01, acme.ChallengeDNS01:
	default:
		return domain.DomainTLSRecord{}, fmt.Errorf("%w: unsupported ACME challenge_type %q", ErrInvalidInput, in.ChallengeType)
	}

	// Gather all cluster servers serving this environment
	var clusterServers []domain.Server
	for _, srvID := range env.EffectiveServerIDs() {
		if srv, serr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, srvID, in.OrgID); serr == nil {
			clusterServers = append(clusterServers, srv)
		}
	}
	if (chalType == acme.ChallengeHTTP01 || chalType == acme.ChallengeTLSALPN01) && len(clusterServers) == 0 {
		return domain.DomainTLSRecord{}, fmt.Errorf("%w: %s validation requires an enrolled host bound to environment %s", ErrInvalidInput, chalType, env.Name)
	}

	s.acmeCAMu.RLock()
	activeLocalCA := s.localACMECA
	s.acmeCAMu.RUnlock()

	effectiveDirURL := activeLocalCA.DirectoryURL()
	if issuerMode == "acme_directory" {
		if dirURL == "" {
			dirURL = acme.LetsEncryptStagingDirectoryURL
		}
		if err := vcs.ValidateRepositoryURL(dirURL, vcs.URLPolicy{AllowLocalFixtures: s.AllowLocalFixtures}); err != nil {
			return domain.DomainTLSRecord{}, fmt.Errorf("%w: ACME directory URL rejected: %v", ErrInvalidInput, err)
		}
		effectiveDirURL = dirURL
	}

	contactEmail := strings.TrimSpace(defaultStr(in.ContactEmail, actor.Email))
	var contacts []string
	if contactEmail != "" {
		if !strings.HasPrefix(strings.ToLower(contactEmail), "mailto:") {
			contacts = []string{"mailto:" + contactEmail}
		} else {
			contacts = []string{contactEmail}
		}
	}

	solver := &clusterACMEChallengeSolver{
		svc:     s,
		orgID:   in.OrgID,
		servers: clusterServers,
	}

	issueCert := func() (*acme.Manager, []byte, []byte, string, *x509.Certificate, error) {
		if issuerMode == "acme_local_ca" && len(clusterServers) > 0 {
			localCAMutex.Lock()
			defer localCAMutex.Unlock()
			activeLocalCA.SetChallengeTargets(clusterServers[0].HTTPAddr, clusterServers[0].HTTPSAddr, s.dns01Solver.Lookup)
		}
		mgr, mErr := acme.NewManager(acme.ManagerConfig{
			DirectoryURL:       effectiveDirURL,
			ContactEmails:      contacts,
			Store:              s.acmeStore,
			HostPolicy:         acme.AllowDomains(dom),
			DNS01Provider:      s.dns01Solver,
			DistributedSolver:  solver,
			PreferredChallenge: chalType,
		})
		if mErr != nil {
			return nil, nil, nil, "", nil, mErr
		}
		defer func() { _ = mgr.Shutdown(context.Background()) }()

		var tlsCert *x509.Certificate
		var certChain [][]byte
		var privKey any
		if in.ForceRenew {
			pair, rErr := mgr.ForceRenew(ctx, dom)
			if rErr != nil {
				return nil, nil, nil, "", nil, rErr
			}
			tlsCert = pair.Leaf
			certChain = pair.Certificate
			privKey = pair.PrivateKey
		} else {
			pair, gErr := mgr.GetOrIssue(ctx, dom)
			if gErr != nil {
				return nil, nil, nil, "", nil, gErr
			}
			tlsCert = pair.Leaf
			certChain = pair.Certificate
			privKey = pair.PrivateKey
		}
		var certPEMBuf bytes.Buffer
		for _, der := range certChain {
			_ = pem.Encode(&certPEMBuf, &pem.Block{Type: "CERTIFICATE", Bytes: der})
		}
		privDER, kErr := x509.MarshalPKCS8PrivateKey(privKey)
		if kErr != nil {
			return nil, nil, nil, "", nil, kErr
		}
		keyPEMBytes := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privDER})
		acctKID, _, _ := s.acmeStore.GetAccount(effectiveDirURL)
		return mgr, certPEMBuf.Bytes(), keyPEMBytes, acctKID, tlsCert, nil
	}

	_, certPEMBytes, keyPEMBytes, acctKID, leaf, err := issueCert()
	if err != nil {
		return domain.DomainTLSRecord{}, err
	}

	// Push issued X.509 certificate across ALL cluster hosts serving this environment
	for _, srv := range clusterServers {
		if srv.RPCAddr == "" {
			continue
		}
		if cli, cerr := s.dialServerAgent(ctx, in.OrgID, srv); cerr == nil {
			var upResp agent.UpdateTLSConfigResp
			_ = invokeAgentRPC(ctx, cli, agent.AgentServiceName, "UpdateTLSConfig", agent.UpdateTLSConfigReq{
				EnvID:   in.EnvID,
				Domain:  dom,
				CertPEM: string(certPEMBytes),
				KeyPEM:  string(keyPEMBytes),
			}, &upResp, rpc.CallOptions{Version: agent.AgentContractV2})
			_ = cli.Close()
		}
	}

	now := time.Now().UTC()
	nb := leaf.NotBefore.UTC()
	na := leaf.NotAfter.UTC()
	vaultKeyPath := fmt.Sprintf("envs/%s/tls/%s", in.EnvID, dom)
	_ = s.Vault.PutTenantSecret(in.OrgID, in.OrgID, vaultKeyPath, map[string]string{"key_pem": string(keyPEMBytes)})

	autoRenew := true
	if in.AutoRenew != nil {
		autoRenew = *in.AutoRenew
	}

	rec := domain.DomainTLSRecord{
		DomainID:      "dom_" + slugify(dom),
		OrgID:         in.OrgID,
		EnvID:         in.EnvID,
		Domain:        dom,
		IssuerMode:    issuerMode,
		DirectoryURL:  effectiveDirURL,
		ContactEmail:  contactEmail,
		AccountKID:    acctKID,
		ChallengeType: chalType,
		Status:        "active",
		CertSerial:    leaf.SerialNumber.Text(16),
		SANs:          leaf.DNSNames,
		NotBefore:     &nb,
		NotAfter:      &na,
		AutoRenew:     autoRenew,
		LastRenewedAt: &now,
		CertPEM:       string(certPEMBytes),
		KeyVaultPath:  vaultKeyPath,
		CreatedAt:     now,
	}
	raw, _ := json.Marshal(rec)
	_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableDomainsTLS, rec.DomainID, map[string]string{
			"org_id":      in.OrgID,
			"env_id":      in.EnvID,
			"domain":      dom,
			"record_json": string(raw),
		})
	})

	env.Domain = dom
	env.TLSMode = issuerMode
	env.HTTPSEnabled = true
	s.persistEnvironmentRecord(ctx, env)

	action := "tls.issue"
	if in.ForceRenew {
		action = "tls.renew"
	}
	s.RecordAudit(ctx, in.OrgID, actor.UserID, actor.Email, "domain_tls", rec.DomainID, action, "allow",
		fmt.Sprintf("%s X.509 certificate for %s via %s (%s, serial=%s)", action, dom, issuerMode, chalType, rec.CertSerial))
	return rec, nil
}

// RenewDueDomainTLS inspects active AutoRenew TLS certificates in orgID and force-renews any
// certificate expiring within renewWithin (default 30 days), pushing updated SNI certs to cluster hosts.
func (s *Service) RenewDueDomainTLS(ctx context.Context, actor *domain.User, orgID string, renewWithin time.Duration) ([]domain.DomainTLSRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "tls.renew_due"); err != nil {
		return nil, err
	}
	if renewWithin <= 0 {
		renewWithin = 30 * 24 * time.Hour
	}
	records := queryByOrg[domain.DomainTLSRecord](ctx, s.Core.DB, domain.TableDomainsTLS, orgID)
	cutoff := time.Now().UTC().Add(renewWithin)
	var renewed []domain.DomainTLSRecord
	for _, rec := range records {
		if !rec.AutoRenew || rec.Status != "active" {
			continue
		}
		if rec.NotAfter != nil && !cutoff.After(*rec.NotAfter) {
			continue
		}
		auto := true
		updated, err := s.IssueDomainTLSWithOptions(ctx, actor, IssueDomainTLSInput{
			OrgID:         orgID,
			EnvID:         rec.EnvID,
			Domain:        rec.Domain,
			IssuerMode:    rec.IssuerMode,
			DirectoryURL:  rec.DirectoryURL,
			ChallengeType: rec.ChallengeType,
			ContactEmail:  rec.ContactEmail,
			AutoRenew:     &auto,
			ForceRenew:    true,
		})
		if err == nil {
			renewed = append(renewed, updated)
		}
	}
	return renewed, nil
}

// runBackgroundACMERenewalSweep runs periodically via the control-plane scheduler across all organizations.
func (s *Service) runBackgroundACMERenewalSweep(ctx context.Context) {
	var orgs []domain.Organization
	_ = s.Core.DB.WithReadTx(ctx, func(tx *store.Tx) error {
		rows, err := txAll(tx, domain.TableOrgs)
		if err != nil {
			return err
		}
		for _, r := range rows {
			var o domain.Organization
			if json.Unmarshal([]byte(r.String("record_json")), &o) == nil {
				orgs = append(orgs, o)
			}
		}
		return nil
	})
	for _, org := range orgs {
		if owner := s.findOrgOwnerUser(ctx, org.OrgID); owner != nil {
			_, _ = s.RenewDueDomainTLS(ctx, owner, org.OrgID, 30*24*time.Hour)
		}
	}
}

// ============================================================================
// 2. Off-Host S3-Compatible Backup Replication (AWS SigV4 via primitives/storage)
// ============================================================================

// ConfigureS3TargetInput specifies customer-owned S3/R2/MinIO/B2/Spaces replication settings.
type ConfigureS3TargetInput struct {
	OrgID                 string `json:"org_id"`
	Enabled               bool   `json:"enabled"`
	Provider              string `json:"provider"` // "s3", "r2", "minio", "b2", "spaces"
	Endpoint              string `json:"endpoint"`
	Region                string `json:"region"`
	Bucket                string `json:"bucket"`
	Prefix                string `json:"prefix"`
	AccessKeyID           string `json:"access_key_id"`
	SecretAccessKey       string `json:"secret_access_key"`
	UseVirtualHostedStyle bool   `json:"use_virtual_hosted_style"`
	AutoReplicate         bool   `json:"auto_replicate"`
}

func s3VaultPath(orgID string) string { return "orgs/" + orgID + "/s3_target" }

// ConfigureS3BackupTarget validates endpoint SSRF boundaries, seals SigV4 credentials in Vault,
// runs an immediate live write/read/delete probe when Enabled, and persists S3BackupTargetConfig.
func (s *Service) ConfigureS3BackupTarget(ctx context.Context, actor *domain.User, in ConfigureS3TargetInput) (domain.S3BackupTargetConfig, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleAdmin, "backup.s3_configure")
	if err != nil {
		return domain.S3BackupTargetConfig{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.S3BackupTargetConfig{}, err
	}
	prov := strings.ToLower(strings.TrimSpace(defaultStr(in.Provider, "s3")))
	switch prov {
	case "s3", "r2", "minio", "b2", "spaces":
	default:
		return domain.S3BackupTargetConfig{}, fmt.Errorf("%w: unsupported S3 provider %q", ErrInvalidInput, in.Provider)
	}
	endpoint := strings.TrimRight(strings.TrimSpace(in.Endpoint), "/")
	bucket := strings.Trim(strings.TrimSpace(in.Bucket), "/")
	if endpoint == "" || bucket == "" {
		return domain.S3BackupTargetConfig{}, fmt.Errorf("%w: S3 endpoint and bucket are required", ErrInvalidInput)
	}
	if err := vcs.ValidateRepositoryURL(endpoint, vcs.URLPolicy{AllowLocalFixtures: s.AllowLocalFixtures}); err != nil {
		return domain.S3BackupTargetConfig{}, fmt.Errorf("%w: S3 endpoint blocked: %v", ErrInvalidInput, err)
	}

	existingSec, _ := s.Vault.GetTenantSecret(in.OrgID, in.OrgID, s3VaultPath(in.OrgID))
	accessKey := strings.TrimSpace(in.AccessKeyID)
	if accessKey == "" {
		accessKey = existingSec["access_key_id"]
	}
	secretKey := strings.TrimSpace(in.SecretAccessKey)
	if secretKey == "" {
		secretKey = existingSec["secret_access_key"]
	}
	if accessKey == "" || secretKey == "" {
		return domain.S3BackupTargetConfig{}, fmt.Errorf("%w: S3 access_key_id and secret_access_key are required", ErrInvalidInput)
	}

	if err := s.Vault.PutTenantSecret(in.OrgID, in.OrgID, s3VaultPath(in.OrgID), map[string]string{
		"access_key_id":     accessKey,
		"secret_access_key": secretKey,
	}); err != nil {
		return domain.S3BackupTargetConfig{}, err
	}
	s.registerRedactionValue(in.OrgID, secretKey)
	s.registerRedactionValue(in.OrgID, accessKey)

	now := time.Now().UTC()
	cfg := domain.S3BackupTargetConfig{
		OrgID:                 in.OrgID,
		Enabled:               in.Enabled,
		Provider:              prov,
		Endpoint:              endpoint,
		Region:                defaultStr(in.Region, "us-east-1"),
		Bucket:                bucket,
		Prefix:                strings.Trim(strings.TrimSpace(defaultStr(in.Prefix, "rawxforge/"+in.OrgID)), "/"),
		UseVirtualHostedStyle: in.UseVirtualHostedStyle,
		AutoReplicate:         in.AutoReplicate,
		HasCredentials:        true,
		LastStatus:            "configured",
		UpdatedBy:             actor.Email,
		UpdatedAt:             now,
	}

	if cfg.Enabled {
		disk, dErr := s.openOrgS3Disk(in.OrgID, cfg)
		if dErr != nil {
			return domain.S3BackupTargetConfig{}, dErr
		}
		if vErr := disk.VerifyBucketAccess(ctx, "probes"); vErr != nil {
			return domain.S3BackupTargetConfig{}, fmt.Errorf("S3 bucket verification failed: %w", vErr)
		}
		cfg.LastVerifiedAt = &now
		cfg.LastStatus = "verified_rw_ok"
	}

	s.persistS3TargetConfig(ctx, cfg)
	s.RecordAudit(ctx, in.OrgID, actor.UserID, actor.Email, "s3_target", in.OrgID, "backup.s3_configure", "allow",
		fmt.Sprintf("configured %s backup replication target s3://%s/%s (auto=%v)", prov, cfg.Bucket, cfg.Prefix, cfg.AutoReplicate))
	return cfg, nil
}

// GetS3BackupTargetConfig returns the organization's non-secret S3 replication configuration.
func (s *Service) GetS3BackupTargetConfig(ctx context.Context, orgID string) domain.S3BackupTargetConfig {
	var found *domain.S3BackupTargetConfig
	_ = s.Core.DB.WithReadTx(ctx, func(tx *store.Tx) error {
		if r, err := tx.Get(domain.TableS3Targets, orgID); err == nil {
			var c domain.S3BackupTargetConfig
			if json.Unmarshal([]byte(r.String("record_json")), &c) == nil {
				found = &c
			}
		}
		return nil
	})
	if found != nil {
		if sec, err := s.Vault.GetTenantSecret(orgID, orgID, s3VaultPath(orgID)); err == nil && sec["secret_access_key"] != "" {
			found.HasCredentials = true
		}
		return *found
	}
	return domain.S3BackupTargetConfig{
		OrgID:    orgID,
		Provider: "s3",
		Region:   "us-east-1",
		Prefix:   "rawxforge/" + orgID,
	}
}

func (s *Service) persistS3TargetConfig(ctx context.Context, cfg domain.S3BackupTargetConfig) {
	raw, _ := json.Marshal(cfg)
	_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableS3Targets, cfg.OrgID, map[string]string{
			"org_id":      cfg.OrgID,
			"provider":    cfg.Provider,
			"record_json": string(raw),
		})
	})
}

func (s *Service) openOrgS3Disk(orgID string, cfg domain.S3BackupTargetConfig) (*storage.S3Disk, error) {
	sec, err := s.Vault.GetTenantSecret(orgID, orgID, s3VaultPath(orgID))
	if err != nil || sec["access_key_id"] == "" || sec["secret_access_key"] == "" {
		return nil, fmt.Errorf("%w: S3 credentials not configured in Vault", ErrInvalidInput)
	}
	return storage.NewS3Disk(storage.S3Config{
		Endpoint:              cfg.Endpoint,
		Region:                defaultStr(cfg.Region, "us-east-1"),
		Bucket:                cfg.Bucket,
		AccessKeyID:           sec["access_key_id"],
		SecretAccessKey:       sec["secret_access_key"],
		Prefix:                cfg.Prefix,
		UseVirtualHostedStyle: cfg.UseVirtualHostedStyle,
		MaxRetries:            2,
	})
}

// VerifyS3BackupTarget executes a live AWS SigV4 write/read/delete probe against the configured S3 bucket.
func (s *Service) VerifyS3BackupTarget(ctx context.Context, actor *domain.User, orgID string) (domain.S3BackupTargetConfig, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleAdmin, "backup.s3_verify"); err != nil {
		return domain.S3BackupTargetConfig{}, err
	}
	cfg := s.GetS3BackupTargetConfig(ctx, orgID)
	if cfg.Endpoint == "" || cfg.Bucket == "" {
		return domain.S3BackupTargetConfig{}, fmt.Errorf("%w: S3 target not configured yet", ErrInvalidInput)
	}
	disk, err := s.openOrgS3Disk(orgID, cfg)
	if err != nil {
		return domain.S3BackupTargetConfig{}, err
	}
	now := time.Now().UTC()
	if err := disk.VerifyBucketAccess(ctx, "probes"); err != nil {
		cfg.LastStatus = "verify_failed"
		cfg.UpdatedAt = now
		s.persistS3TargetConfig(ctx, cfg)
		return cfg, err
	}
	cfg.LastVerifiedAt = &now
	cfg.LastStatus = "verified_rw_ok"
	cfg.UpdatedAt = now
	s.persistS3TargetConfig(ctx, cfg)
	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "s3_target", orgID, "backup.s3_verify", "allow",
		fmt.Sprintf("verified S3 read/write/delete probe on s3://%s/%s", cfg.Bucket, cfg.Prefix))
	return cfg, nil
}

// ReplicateBackupToS3 uploads a verified BackupRecord archive to the organization's S3-compatible bucket
// using AWS SigV4 and SHA-256 end-to-end integrity verification.
func (s *Service) ReplicateBackupToS3(ctx context.Context, actor *domain.User, orgID, backupID string) (domain.BackupRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "backup.s3_replicate"); err != nil {
		return domain.BackupRecord{}, err
	}
	bk, err := getScopedByID[domain.BackupRecord](ctx, s.Core.DB, domain.TableBackups, backupID, orgID)
	if err != nil {
		return domain.BackupRecord{}, err
	}
	return s.replicateBackupRecordInternal(ctx, actor.UserID, actor.Email, orgID, bk)
}

func (s *Service) maybeAutoReplicateBackup(ctx context.Context, actorID, actorEmail, orgID string, bk domain.BackupRecord) domain.BackupRecord {
	cfg := s.GetS3BackupTargetConfig(ctx, orgID)
	if !cfg.Enabled || !cfg.AutoReplicate || cfg.Endpoint == "" || cfg.Bucket == "" {
		return bk
	}
	if updated, err := s.replicateBackupRecordInternal(ctx, actorID, actorEmail, orgID, bk); err == nil {
		return updated
	}
	return bk
}

func (s *Service) replicateBackupRecordInternal(ctx context.Context, actorID, actorEmail, orgID string, bk domain.BackupRecord) (domain.BackupRecord, error) {
	cfg := s.GetS3BackupTargetConfig(ctx, orgID)
	if !cfg.Enabled || cfg.Endpoint == "" || cfg.Bucket == "" {
		return domain.BackupRecord{}, fmt.Errorf("%w: enable and configure an S3 backup target first", ErrInvalidInput)
	}
	rawBytes, err := os.ReadFile(bk.ArchivePath)
	if err != nil {
		return domain.BackupRecord{}, fmt.Errorf("read local backup archive: %w", err)
	}
	disk, err := s.openOrgS3Disk(orgID, cfg)
	if err != nil {
		return domain.BackupRecord{}, err
	}
	ext := filepath.Ext(bk.ArchivePath)
	if strings.HasSuffix(strings.ToLower(bk.ArchivePath), ".tar.gz") {
		ext = ".tar.gz"
	} else if ext == "" {
		ext = ".bin"
	}
	vpath := fmt.Sprintf("backups/%s/%s%s", defaultStr(bk.EnvID, "host"), bk.BackupID, ext)
	if _, err := disk.PutVerified(ctx, vpath, rawBytes, bk.SHA256); err != nil {
		return domain.BackupRecord{}, err
	}
	now := time.Now().UTC()
	bk.S3Bucket = cfg.Bucket
	bk.S3ObjectKey = vpath
	bk.S3ReplicatedAt = &now
	raw, _ := json.Marshal(bk)
	_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableBackups, bk.BackupID, map[string]string{
			"org_id":      orgID,
			"env_id":      bk.EnvID,
			"record_json": string(raw),
		})
	})
	s.RecordAudit(ctx, orgID, actorID, actorEmail, "backup", bk.BackupID, "backup.s3_replicate", "allow",
		fmt.Sprintf("replicated backup %s to s3://%s/%s/%s (sha256=%s)", bk.BackupID, cfg.Bucket, cfg.Prefix, vpath, shortSHA(bk.SHA256)))
	return bk, nil
}

// fetchVerifiedBackupFromS3 retrieves and SHA-256-verifies a backup archive from off-host S3 storage
// when the local control-plane archive file is absent (disaster recovery fallback).
func (s *Service) fetchVerifiedBackupFromS3(ctx context.Context, orgID string, bk domain.BackupRecord) ([]byte, error) {
	if strings.TrimSpace(bk.S3ObjectKey) == "" {
		return nil, fmt.Errorf("backup %s has no off-host S3 replica", bk.BackupID)
	}
	cfg := s.GetS3BackupTargetConfig(ctx, orgID)
	if cfg.Endpoint == "" || cfg.Bucket == "" {
		return nil, fmt.Errorf("S3 backup target is not configured for org %s", orgID)
	}
	disk, err := s.openOrgS3Disk(orgID, cfg)
	if err != nil {
		return nil, err
	}
	data, _, err := disk.GetVerified(ctx, bk.S3ObjectKey, bk.SHA256)
	if err != nil {
		return nil, err
	}
	if bk.ArchivePath != "" {
		_ = os.MkdirAll(filepath.Dir(bk.ArchivePath), 0o700)
		_ = os.WriteFile(bk.ArchivePath, data, 0o600)
	}
	return data, nil
}

// ReplicateControlPlaneDRToS3 captures an AES-256-GCM encrypted `.rfdr` control-plane snapshot
// and uploads it to the organization's S3-compatible bucket with SigV4 + SHA-256 verification.
func (s *Service) ReplicateControlPlaneDRToS3(ctx context.Context, actor *domain.User, orgID, passphrase string) (string, string, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOwner, "dr.s3_replicate"); err != nil {
		return "", "", err
	}
	snapBytes, shaHex, err := s.ExportControlPlaneSnapshot(ctx, actor, passphrase)
	if err != nil {
		return "", "", err
	}
	cfg := s.GetS3BackupTargetConfig(ctx, orgID)
	if !cfg.Enabled || cfg.Endpoint == "" || cfg.Bucket == "" {
		return "", "", fmt.Errorf("%w: enable and configure an S3 backup target first", ErrInvalidInput)
	}
	disk, err := s.openOrgS3Disk(orgID, cfg)
	if err != nil {
		return "", "", err
	}
	vpath := fmt.Sprintf("dr/rawxforge-%s.rfdr", time.Now().UTC().Format("20060102T150405Z"))
	if _, err := disk.PutVerified(ctx, vpath, snapBytes, shaHex); err != nil {
		return "", "", err
	}
	if sum := sha256.Sum256(snapBytes); hex.EncodeToString(sum[:]) != shaHex {
		return "", "", storage.ErrChecksumMismatch
	}
	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "control_plane", orgID, "dr.s3_replicate", "allow",
		fmt.Sprintf("uploaded encrypted .rfdr snapshot to s3://%s/%s/%s", cfg.Bucket, cfg.Prefix, vpath))
	return vpath, shaHex, nil
}

// ============================================================================
// 3. Multi-VCS Signed Webhooks (GitHub, GitLab, Gitea) & PR Preview Policy
// ============================================================================

// ConfigureServicePRPreviewPolicy updates ephemeral PR/MR preview settings for a Service.
func (s *Service) ConfigureServicePRPreviewPolicy(
	ctx context.Context,
	actor *domain.User,
	orgID, serviceID string,
	enabled bool,
	domainTemplate string,
	autoTLS bool,
	copyEnvVars bool,
) (domain.Service, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "service.preview_policy"); err != nil {
		return domain.Service{}, err
	}
	sv, err := getScopedByID[domain.Service](ctx, s.Core.DB, domain.TableServices, serviceID, orgID)
	if err != nil {
		return domain.Service{}, err
	}
	sv.PRPreviewsDisabled = !enabled
	sv.PreviewDomainTemplate = strings.TrimSpace(domainTemplate)
	sv.PreviewAutoTLS = autoTLS
	sv.PreviewCopyEnvVars = copyEnvVars
	sv.UpdatedAt = time.Now().UTC()
	raw, _ := json.Marshal(sv)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableServices, sv.ServiceID, map[string]string{
			"org_id":      sv.OrgID,
			"project_id":  sv.ProjectID,
			"framework":   sv.Framework,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.Service{}, err
	}
	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "service", sv.ServiceID, "service.preview_policy", "allow",
		fmt.Sprintf("updated PR preview policy for %s (enabled=%v, auto_tls=%v, copy_vars=%v)", sv.Name, enabled, autoTLS, copyEnvVars))
	return sv, nil
}

// HandleGitWebhook verifies and processes GitHub, GitLab, and Gitea / Forgejo push and
// pull/merge-request webhooks, driving automatic branch deployments and ephemeral PR previews.
func (s *Service) HandleGitWebhook(
	ctx context.Context,
	repoIDHint string,
	headers http.Header,
	rawBody []byte,
) (domain.WebhookDelivery, error) {
	var matchedRepo *domain.RepositoryConnection
	_ = s.Core.DB.WithReadTx(ctx, func(tx *store.Tx) error {
		if strings.TrimSpace(repoIDHint) != "" {
			if r, gerr := tx.Get(domain.TableRepos, strings.TrimSpace(repoIDHint)); gerr == nil {
				var rc domain.RepositoryConnection
				if json.Unmarshal([]byte(r.String("record_json")), &rc) == nil {
					matchedRepo = &rc
					return nil
				}
			}
		}
		// Match by repository full_name / path_with_namespace when repo_id query param is omitted
		var probe struct {
			Repository struct {
				FullName string `json:"full_name"`
			} `json:"repository"`
			Project struct {
				PathWithNamespace string `json:"path_with_namespace"`
			} `json:"project"`
		}
		_ = json.Unmarshal(rawBody, &probe)
		wantName := strings.TrimSpace(defaultStr(probe.Repository.FullName, probe.Project.PathWithNamespace))
		if wantName != "" {
			if rows, ferr := tx.FindByIndex(domain.TableRepos, "repo_full_name", wantName); ferr == nil && len(rows) > 0 {
				var rc domain.RepositoryConnection
				if json.Unmarshal([]byte(rows[0].String("record_json")), &rc) == nil {
					matchedRepo = &rc
				}
			}
		}
		return nil
	})
	if matchedRepo == nil {
		return domain.WebhookDelivery{}, ErrNotFound
	}
	rc := *matchedRepo

	var secretBytes []byte
	if rc.WebhookVaultPath != "" {
		if sec, err := s.Vault.GetTenantSecret(rc.OrgID, rc.OrgID, rc.WebhookVaultPath); err == nil && sec["secret"] != "" {
			secretBytes = []byte(sec["secret"])
		}
	}

	norm, err := vcs.VerifyAndParseGitWebhook(rc.Provider, headers, rawBody, secretBytes)
	if err != nil {
		s.RecordAudit(ctx, rc.OrgID, "webhook", "", "repository", rc.RepoID, "webhook.verify", "deny", err.Error())
		return domain.WebhookDelivery{}, err
	}

	scopedDelKey := rc.RepoID + ":" + norm.DeliveryID
	var existing domain.WebhookDelivery
	dupFound := false
	_ = s.Core.DB.WithReadTx(ctx, func(tx *store.Tx) error {
		if rec, gerr := tx.Get(domain.TableWebhooks, scopedDelKey); gerr == nil {
			if json.Unmarshal([]byte(rec.String("record_json")), &existing) == nil {
				dupFound = true
			}
		}
		return nil
	})
	if dupFound {
		existing.Duplicate = true
		return existing, nil
	}

	if norm.EventName == "pull_request" && norm.PullRequest != nil {
		return s.processNormalizedPullRequestWebhook(ctx, rc, norm.Provider, norm.DeliveryID, scopedDelKey, *norm.PullRequest)
	}
	if norm.Push == nil {
		return domain.WebhookDelivery{}, vcs.ErrInvalidWebhookEvent
	}
	return s.processNormalizedPushWebhook(ctx, rc, norm.Provider, norm.EventName, norm.DeliveryID, scopedDelKey, *norm.Push)
}

func (s *Service) processNormalizedPushWebhook(
	ctx context.Context,
	rc domain.RepositoryConnection,
	provider, eventType, delID, scopedDelKey string,
	pushEv vcs.ParsedPushEvent,
) (domain.WebhookDelivery, error) {
	rec := domain.WebhookDelivery{
		DeliveryID:        delID,
		OrgID:             rc.OrgID,
		RepoID:            rc.RepoID,
		Provider:          provider,
		EventType:         defaultStr(eventType, "push"),
		Branch:            pushEv.Branch,
		CommitSHA:         pushEv.CommitSHA,
		CommitTimestamp:   pushEv.CommitTimestamp,
		SignatureVerified: true,
		ReceivedAt:        time.Now().UTC(),
	}
	if pushEv.Deleted || (rec.EventType != "push" && !strings.Contains(strings.ToLower(rec.EventType), "push")) {
		rec.Outcome = "ignored_non_deployable_event"
	} else if rc.LastWebhookAt != nil && !pushEv.CommitTimestamp.IsZero() && pushEv.CommitTimestamp.Before(*rc.LastWebhookAt) {
		rec.OutOfOrderIgnored = true
		rec.Outcome = "ignored_out_of_order_commit"
	} else {
		ts := pushEv.CommitTimestamp
		rc.LastWebhookAt = &ts
		rc.LastResolvedCommit = pushEv.CommitSHA
		rcRaw, _ := json.Marshal(rc)
		_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
			return txUpsertMap(tx, domain.TableRepos, rc.RepoID, map[string]string{
				"org_id":         rc.OrgID,
				"repo_full_name": rc.RepoFullName,
				"record_json":    string(rcRaw),
			})
		})
		rec.Outcome = "recorded"
		if rc.AutoDeployOnPush {
			svcs := queryByOrg[domain.Service](ctx, s.Core.DB, domain.TableServices, rc.OrgID)
			envs := queryByOrg[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, rc.OrgID)
			sysActor := s.findOrgOwnerUser(ctx, rc.OrgID)
			for _, sv := range svcs {
				if sv.RepoID == rc.RepoID && sv.Branch == pushEv.Branch && sysActor != nil {
					for _, ev := range envs {
						if ev.ServiceID == sv.ServiceID && ev.Kind != "preview" && ev.ServerID != "" {
							if op, derr := s.TriggerDeployment(ctx, sysActor, TriggerDeployInput{
								OrgID:          rc.OrgID,
								EnvID:          ev.EnvID,
								CommitSHA:      pushEv.CommitSHA,
								Branch:         pushEv.Branch,
								IdempotencyKey: provider + ":" + scopedDelKey + ":" + ev.EnvID,
							}); derr == nil {
								rec.OperationID = op.OperationID
								rec.Outcome = "deployment_queued"
							}
						}
					}
				}
			}
		}
	}
	rawRec, _ := json.Marshal(rec)
	_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableWebhooks, scopedDelKey, map[string]string{
			"org_id":      rc.OrgID,
			"repo_id":     rc.RepoID,
			"record_json": string(rawRec),
		})
	})
	return rec, nil
}

func (s *Service) processNormalizedPullRequestWebhook(
	ctx context.Context,
	rc domain.RepositoryConnection,
	provider, delID, scopedDelKey string,
	prEv vcs.ParsedPullRequestEvent,
) (domain.WebhookDelivery, error) {
	rec := domain.WebhookDelivery{
		DeliveryID:        delID,
		OrgID:             rc.OrgID,
		RepoID:            rc.RepoID,
		Provider:          provider,
		EventType:         "pull_request",
		Branch:            prEv.HeadBranch,
		CommitSHA:         prEv.HeadSHA,
		CommitTimestamp:   prEv.UpdatedAt,
		SignatureVerified: true,
		ReceivedAt:        time.Now().UTC(),
	}
	sysActor := s.findOrgOwnerUser(ctx, rc.OrgID)
	svcs := queryByOrg[domain.Service](ctx, s.Core.DB, domain.TableServices, rc.OrgID)

	switch prEv.Action {
	case "opened", "synchronize", "reopened":
		rec.Outcome = "recorded"
		for _, sv := range svcs {
			if sv.RepoID == rc.RepoID && !sv.PRPreviewsDisabled && sysActor != nil {
				_, op, lerr := s.LaunchPRPreviewEnvironment(ctx, sysActor, rc.OrgID, sv.ServiceID, prEv.Number, prEv.HeadBranch, prEv.HeadSHA, prEv.Title)
				if lerr == nil {
					rec.OperationID = op.OperationID
					rec.Outcome = "preview_deployment_queued"
				}
			}
		}
	case "closed":
		rec.Outcome = "preview_closed_noop"
		envs := queryByOrg[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, rc.OrgID)
		for _, ev := range envs {
			if ev.Kind == "preview" && ev.PullRequestNumber == prEv.Number && sysActor != nil {
				for _, sv := range svcs {
					if sv.ServiceID == ev.ServiceID && sv.RepoID == rc.RepoID {
						if terr := s.TeardownPreviewEnvironment(ctx, sysActor, rc.OrgID, ev.EnvID); terr == nil {
							rec.Outcome = "preview_torn_down"
						}
					}
				}
			}
		}
	default:
		rec.Outcome = "ignored_pr_action_" + prEv.Action
	}

	rawRec, _ := json.Marshal(rec)
	_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableWebhooks, scopedDelKey, map[string]string{
			"org_id":      rc.OrgID,
			"repo_id":     rc.RepoID,
			"record_json": string(rawRec),
		})
	})
	return rec, nil
}

func formatPreviewDomain(templateStr string, prNumber int, serviceSlug, branch, baseDomain string) string {
	cleanBase := strings.TrimPrefix(strings.TrimSpace(baseDomain), "pr-")
	if strings.TrimSpace(templateStr) != "" {
		r := strings.NewReplacer(
			"{number}", strconv.Itoa(prNumber),
			"{pr}", strconv.Itoa(prNumber),
			"{service}", defaultStr(serviceSlug, "app"),
			"{branch}", slugify(branch),
			"{base_domain}", defaultStr(cleanBase, "preview.local"),
		)
		out := strings.ToLower(strings.Trim(r.Replace(strings.TrimSpace(templateStr)), "."))
		if out != "" {
			return out
		}
	}
	if cleanBase != "" && !strings.HasPrefix(cleanBase, "pr-") {
		return fmt.Sprintf("pr-%d.%s", prNumber, cleanBase)
	}
	return fmt.Sprintf("pr-%d.%s.preview.local", prNumber, defaultStr(serviceSlug, "app"))
}

// ============================================================================
// 4. Unified Cloud VPS Provisioning (DigitalOcean, Hetzner Cloud, Vultr)
// ============================================================================

// ListProviderConnections returns cloud provider connections for orgID sorted newest-first.
func (s *Service) ListProviderConnections(ctx context.Context, orgID string) []domain.ProviderConnection {
	items := queryByOrg[domain.ProviderConnection](ctx, s.Core.DB, domain.TableProviders, orgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CreatedAt.After(items[j].CreatedAt) })
	return items
}

// ProvisionCloudServer provisions a customer-controlled Linux VPS via DigitalOcean, Hetzner Cloud,
// or Vultr using Vault-sealed API credentials, injects an idempotent systemd + UFW cloud-init bootstrap,
// and enforces subscription server quotas.
func (s *Service) ProvisionCloudServer(
	ctx context.Context,
	actor *domain.User,
	orgID, providerConnID, name, region, sizeSlug, imageSlug string,
) (domain.Server, string, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleAdmin, "server.provision_cloud")
	if err != nil {
		return domain.Server{}, "", err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.Server{}, "", err
	}
	existing := queryByOrg[domain.Server](ctx, s.Core.DB, domain.TableServers, orgID)
	if err := s.Billing.CheckResourceQuota(org, "server", len(existing)); err != nil {
		return domain.Server{}, "", err
	}
	pc, err := getScopedByID[domain.ProviderConnection](ctx, s.Core.DB, domain.TableProviders, providerConnID, orgID)
	if err != nil {
		return domain.Server{}, "", err
	}
	sec, err := s.Vault.GetTenantSecret(orgID, orgID, pc.VaultSecretPath)
	if err != nil {
		return domain.Server{}, "", err
	}
	apiTok := sec["api_token"]

	srvID := genID("srv")
	minted, err := providers.MintScopedAgentCredential(srvID)
	if err != nil {
		return domain.Server{}, "", err
	}
	hostName := defaultStr(name, srvID)
	cloudInit := providers.GenerateLinuxBootstrapCloudInit(srvID, minted.TokenSHA256, hex.EncodeToString(s.builderPub))

	var extID, pubIP, effRegion, effSize, arch string
	osName, osVer := "ubuntu", "24.04"
	if strings.Contains(strings.ToLower(imageSlug), "debian") {
		osName, osVer = "debian", "12"
	}
	arch = "amd64"

	switch pc.ProviderType {
	case "digitalocean":
		doCli, cErr := providers.NewDigitalOceanClient(providers.DigitalOceanOptions{
			BaseURL:  pc.APIBaseURL,
			APIToken: apiTok,
		})
		if cErr != nil {
			return domain.Server{}, "", cErr
		}
		effRegion = defaultStr(region, "nyc3")
		effSize = defaultStr(sizeSlug, "s-2vcpu-4gb")
		drop, pErr := doCli.CreateDroplet(ctx, providers.DODropletCreateReq{
			Name:       hostName,
			Region:     effRegion,
			Size:       effSize,
			Image:      defaultStr(imageSlug, "ubuntu-24-04-x64"),
			Monitoring: true,
			Tags:       []string{"rawxforge", org.Slug},
			UserData:   cloudInit,
		})
		if pErr != nil {
			return domain.Server{}, "", pErr
		}
		extID = strconv.Itoa(drop.ID)
		pubIP = defaultStr(drop.PublicIPv4, "203.0.113.10")
		effRegion = defaultStr(drop.RegionSlug, effRegion)

	case "hetzner":
		htzCli, cErr := providers.NewHetznerClient(providers.HetznerOptions{
			BaseURL:  pc.APIBaseURL,
			APIToken: apiTok,
		})
		if cErr != nil {
			return domain.Server{}, "", cErr
		}
		effRegion = defaultStr(region, "nbg1")
		effSize = defaultStr(sizeSlug, "cx22")
		hsrv, pErr := htzCli.CreateServer(ctx, providers.HetznerCreateServerReq{
			Name:       hostName,
			ServerType: effSize,
			Image:      defaultStr(imageSlug, "ubuntu-24.04"),
			Location:   effRegion,
			UserData:   cloudInit,
			Labels: map[string]string{
				"managed_by": "rawxforge",
				"org":        org.Slug,
			},
		})
		if pErr != nil {
			return domain.Server{}, "", pErr
		}
		extID = strconv.FormatInt(hsrv.ID, 10)
		pubIP = defaultStr(hsrv.PublicIPv4, "198.51.100.21")
		effRegion = defaultStr(hsrv.Location, effRegion)
		effSize = defaultStr(hsrv.ServerType, effSize)
		arch = defaultStr(hsrv.Arch, "amd64")

	case "vultr":
		vltrCli, cErr := providers.NewVultrClient(providers.VultrOptions{
			BaseURL:  pc.APIBaseURL,
			APIToken: apiTok,
		})
		if cErr != nil {
			return domain.Server{}, "", cErr
		}
		effRegion = defaultStr(region, "ewr")
		effSize = defaultStr(sizeSlug, "vc2-2c-4gb")
		inst, pErr := vltrCli.CreateInstance(ctx, providers.VultrCreateInstanceReq{
			Label:    hostName,
			Region:   effRegion,
			Plan:     effSize,
			Image:    defaultStr(imageSlug, "ubuntu-24-04-x64"),
			UserData: cloudInit,
			Tags:     []string{"rawxforge", org.Slug},
		})
		if pErr != nil {
			return domain.Server{}, "", pErr
		}
		extID = inst.ID
		pubIP = defaultStr(inst.MainIP, "203.0.113.77")
		effRegion = defaultStr(inst.Region, effRegion)
		effSize = defaultStr(inst.Plan, effSize)

	default:
		return domain.Server{}, "", fmt.Errorf("%w: unsupported cloud provider type %q", ErrInvalidInput, pc.ProviderType)
	}

	if err := s.Vault.PutTenantSecret(orgID, orgID, "servers/"+srvID+"/token", map[string]string{
		"token_id":  minted.TokenID,
		"raw_token": minted.RawToken,
	}); err != nil {
		return domain.Server{}, "", err
	}
	s.registerRedactionValue(orgID, minted.RawToken)

	now := time.Now().UTC()
	srv := domain.Server{
		ServerID:           srvID,
		OrgID:              orgID,
		Name:               hostName,
		ProviderType:       pc.ProviderType,
		ProviderConnID:     providerConnID,
		ExternalInstanceID: extID,
		AgentHostID:        srvID,
		Region:             effRegion,
		SizeSlug:           effSize,
		PublicIP:           pubIP,
		OSName:             osName,
		OSVersion:          osVer,
		Arch:               arch,
		TokenID:            minted.TokenID,
		State:              domain.ServerProvisioning,
		CreatedAt:          now,
		UpdatedAt:          now,
	}
	s.persistServerRecord(ctx, srv)

	auditAction := "server.provision_" + pc.ProviderType
	if pc.ProviderType == "digitalocean" {
		auditAction = "server.provision_do"
	}
	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "server", srv.ServerID, auditAction, "allow",
		fmt.Sprintf("provisioned %s server %s (%s, %s, ip=%s)", pc.ProviderType, srv.Name, effRegion, effSize, pubIP))
	return srv, cloudInit, nil
}
