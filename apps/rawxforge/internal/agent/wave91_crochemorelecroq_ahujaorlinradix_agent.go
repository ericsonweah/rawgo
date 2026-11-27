package agent

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/ahujaorlinradix"
	"github.com/ericsonweah/rawgo/primitives/crochemorelecroq"
	"github.com/ericsonweah/rawgo/primitives/proxy"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) getActiveRPCCertificate(_ *tls.ClientHelloInfo) (*tls.Certificate, error) {
	ha.rpcCertMu.RLock()
	cert := ha.ServerCert
	ha.rpcCertMu.RUnlock()
	return &cert, nil
}

// ActiveRPCCertSnapshot returns the currently active RPC TLS certificate PEM and SHA-256 fingerprint.
func (ha *HostAgent) ActiveRPCCertSnapshot() (certPEM string, fpSHA256 string) {
	ha.rpcCertMu.RLock()
	defer ha.rpcCertMu.RUnlock()
	return ha.ServerCertPEM, ha.TLSFingerprintSHA
}

func (ha *HostAgent) rpcCertifyHostCrochemoreLecroq(_ context.Context, req CertifyHostCrochemoreLecroqReq) (CertifyHostCrochemoreLecroqResp, error) {
	rep, err := crochemorelecroq.CertifyCrochemoreLecroq(req.Spec)
	if err != nil {
		return CertifyHostCrochemoreLecroqResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "crochemorelecroq certification failed", err)
	}
	procs := len(ha.Supervisor.List())
	recDir := filepath.Join(ha.HostDir, "crochemorelecroq")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostCrochemoreLecroqResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostAhujaOrlinRadix(_ context.Context, req CertifyHostAhujaOrlinRadixReq) (CertifyHostAhujaOrlinRadixResp, error) {
	rep, err := ahujaorlinradix.CertifyAhujaOrlinRadix(req.Spec)
	if err != nil {
		return CertifyHostAhujaOrlinRadixResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "ahujaorlinradix certification failed", err)
	}
	procs := len(ha.Supervisor.List())
	recDir := filepath.Join(ha.HostDir, "ahujaorlinradix")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostAhujaOrlinRadixResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcConfigureSplitHorizonPool(_ context.Context, req ConfigureSplitHorizonPoolReq) (ConfigureSplitHorizonPoolResp, error) {
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return ConfigureSplitHorizonPoolResp{}, err
	}
	if req.RemoteWeightPct < 0 || req.RemoteWeightPct > 100 {
		return ConfigureSplitHorizonPoolResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "remote_weight_pct must be in 0..100 (got %d)", req.RemoteWeightPct)
	}

	ha.mu.Lock()
	es := ha.envStateLocked(req.EnvID, req.Domain)
	localRel := es.ActiveReleaseID
	localProc := es.ActiveProcName
	localHTTP := es.ActiveHTTPAddr
	dom := defaultIfEmpty(req.Domain, es.Domain)
	ha.mu.Unlock()

	if localHTTP == "" {
		return ConfigureSplitHorizonPoolResp{}, rpc.NewError(rpc.CodeConflict, "active local release required for split-horizon routing")
	}

	poolName := "pool-" + sanitizeID(req.EnvID)
	allowWS := true
	var backends []proxy.BackendConfig
	localWeight := 100 - req.RemoteWeightPct
	remoteWeight := req.RemoteWeightPct

	if remoteWeight == 0 {
		backends = []proxy.BackendConfig{
			{
				ID:     defaultIfEmpty(localProc, localRel),
				URL:    "http://" + localHTTP,
				Weight: 100,
			},
		}
	} else {
		trimmedRemote := strings.TrimSpace(req.RemoteTargetURL)
		parsed, err := url.Parse(trimmedRemote)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return ConfigureSplitHorizonPoolResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "invalid remote_target_url %q", req.RemoteTargetURL)
		}
		if localWeight > 0 {
			backends = append(backends, proxy.BackendConfig{
				ID:     defaultIfEmpty(localProc, localRel),
				URL:    "http://" + localHTTP,
				Weight: localWeight,
			})
		}
		backends = append(backends, proxy.BackendConfig{
			ID:     "remote-split-" + sanitizeID(req.EnvID),
			URL:    trimmedRemote,
			Weight: remoteWeight,
		})
	}

	balancer := proxy.BalancerRoundRobin
	if len(backends) > 1 {
		balancer = proxy.BalancerWeighted
	}
	if err := ha.EdgeProxy.UpsertPool(proxy.PoolConfig{
		Name:                  poolName,
		Balancer:              balancer,
		AllowWebSocketUpgrade: true,
		Backends:              backends,
	}); err != nil {
		return ConfigureSplitHorizonPoolResp{}, rpc.WrapError(rpc.CodeInternal, "upsert split-horizon pool failed", err)
	}
	rw := proxy.RewriteConfig{PreserveHost: true}
	if remoteWeight > 0 && strings.TrimSpace(req.RemoteHostHeader) != "" {
		rw = proxy.RewriteConfig{HostOverride: strings.TrimSpace(req.RemoteHostHeader)}
	}
	if err := ha.EdgeProxy.UpsertRoute(proxy.RouteConfig{
		ID:                    "route-" + sanitizeID(req.EnvID),
		Priority:              100,
		Hosts:                 ha.routeHostsForEnv(req.EnvID, dom),
		PathPrefix:            "/",
		Pool:                  poolName,
		AllowWebSocketUpgrade: &allowWS,
		Rewrite:               rw,
	}); err != nil {
		return ConfigureSplitHorizonPoolResp{}, rpc.WrapError(rpc.CodeInternal, "upsert split-horizon route failed", err)
	}

	return ConfigureSplitHorizonPoolResp{
		HostID:          ha.HostID,
		EnvID:           req.EnvID,
		LocalWeightPct:  localWeight,
		RemoteWeightPct: remoteWeight,
		UpdatedAt:       time.Now().UTC(),
	}, nil
}

func (ha *HostAgent) rpcPrepareAgentRPCCert(_ context.Context, req PrepareAgentRPCCertReq) (PrepareAgentRPCCertResp, error) {
	dnsNames := []string{"localhost", ha.HostID + ".forge.local"}
	for _, d := range req.DomainNames {
		if c := strings.TrimSpace(d); c != "" {
			dnsNames = append(dnsNames, c)
		}
	}
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return PrepareAgentRPCCertResp{}, rpc.WrapError(rpc.CodeInternal, "generate ECDSA P-256 RPC key failed", err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return PrepareAgentRPCCertResp{}, rpc.WrapError(rpc.CodeInternal, "generate RPC cert serial failed", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: ha.HostID + ".forge.local"},
		NotBefore:             time.Now().Add(-5 * time.Minute),
		NotAfter:              time.Now().Add(365 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		DNSNames:              dnsNames,
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
	}
	derBytes, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		return PrepareAgentRPCCertResp{}, rpc.WrapError(rpc.CodeInternal, "create X.509 RPC certificate failed", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		return PrepareAgentRPCCertResp{}, rpc.WrapError(rpc.CodeInternal, "marshal EC private key failed", err)
	}
	certPEMBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: derBytes})
	keyPEMBytes := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	sum := sha256.Sum256(derBytes)
	nextFP := hex.EncodeToString(sum[:])

	if err := os.WriteFile(filepath.Join(ha.HostDir, "agent_cert_next.pem"), certPEMBytes, 0o600); err != nil {
		return PrepareAgentRPCCertResp{}, rpc.WrapError(rpc.CodeInternal, "write staged agent_cert_next.pem failed", err)
	}
	if err := os.WriteFile(filepath.Join(ha.HostDir, "agent_key_next.pem"), keyPEMBytes, 0o600); err != nil {
		return PrepareAgentRPCCertResp{}, rpc.WrapError(rpc.CodeInternal, "write staged agent_key_next.pem failed", err)
	}

	_, curFP := ha.ActiveRPCCertSnapshot()
	return PrepareAgentRPCCertResp{
		HostID:                   ha.HostID,
		CurrentFingerprintSHA256: curFP,
		NextCertPEM:              string(certPEMBytes),
		NextFingerprintSHA256:    nextFP,
		PreparedAt:               time.Now().UTC(),
	}, nil
}

func (ha *HostAgent) rpcActivateAgentRPCCert(_ context.Context, req ActivateAgentRPCCertReq) (ActivateAgentRPCCertResp, error) {
	nextCertPath := filepath.Join(ha.HostDir, "agent_cert_next.pem")
	nextKeyPath := filepath.Join(ha.HostDir, "agent_key_next.pem")
	certBytes, err := os.ReadFile(nextCertPath)
	if err != nil {
		return ActivateAgentRPCCertResp{}, rpc.WrapError(rpc.CodeNotFound, "no prepared RPC certificate staged on host", err)
	}
	keyBytes, err := os.ReadFile(nextKeyPath)
	if err != nil {
		return ActivateAgentRPCCertResp{}, rpc.WrapError(rpc.CodeNotFound, "no prepared RPC private key staged on host", err)
	}
	pair, err := tls.X509KeyPair(certBytes, keyBytes)
	if err != nil || len(pair.Certificate) == 0 {
		return ActivateAgentRPCCertResp{}, rpc.WrapError(rpc.CodeInternal, "parse staged RPC keypair failed", err)
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return ActivateAgentRPCCertResp{}, rpc.WrapError(rpc.CodeInternal, "parse staged X.509 leaf failed", err)
	}
	pair.Leaf = leaf
	sum := sha256.Sum256(leaf.Raw)
	nextFP := hex.EncodeToString(sum[:])

	if want := strings.TrimSpace(req.ExpectedNextFingerprintSHA256); want != "" && !strings.EqualFold(want, nextFP) {
		return ActivateAgentRPCCertResp{}, rpc.NewErrorf(rpc.CodeConflict, "staged RPC cert fingerprint %s does not match expected %s", nextFP, want)
	}

	if err := os.WriteFile(filepath.Join(ha.HostDir, "agent_cert.pem"), certBytes, 0o600); err != nil {
		return ActivateAgentRPCCertResp{}, rpc.WrapError(rpc.CodeInternal, "persist agent_cert.pem failed", err)
	}
	if err := os.WriteFile(filepath.Join(ha.HostDir, "agent_key.pem"), keyBytes, 0o600); err != nil {
		return ActivateAgentRPCCertResp{}, rpc.WrapError(rpc.CodeInternal, "persist agent_key.pem failed", err)
	}
	_ = os.Remove(nextCertPath)
	_ = os.Remove(nextKeyPath)

	pool := x509.NewCertPool()
	pool.AddCert(leaf)

	ha.rpcCertMu.Lock()
	prevFP := ha.TLSFingerprintSHA
	ha.ServerCert = pair
	ha.ServerCertPEM = string(certBytes)
	ha.TLSFingerprintSHA = nextFP
	ha.RootCAPool = pool
	ha.rpcCertMu.Unlock()

	return ActivateAgentRPCCertResp{
		HostID:                    ha.HostID,
		PreviousFingerprintSHA256: prevFP,
		ActiveFingerprintSHA256:   nextFP,
		ActiveCertPEM:             string(certBytes),
		ActivatedAt:               time.Now().UTC(),
	}, nil
}
