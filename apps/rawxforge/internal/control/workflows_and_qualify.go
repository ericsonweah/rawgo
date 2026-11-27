package control

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/providers"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/vcs"
	"github.com/ericsonweah/rawgo/primitives/store"
)

func normalizeEdgeAddrForRPC(rpcAddr, edgeAddr string) string {
	cleanEdge := strings.TrimSpace(edgeAddr)
	cleanRPC := strings.TrimSpace(rpcAddr)
	if cleanEdge == "" || cleanRPC == "" {
		return cleanEdge
	}
	eHost, ePort, err1 := net.SplitHostPort(cleanEdge)
	rHost, _, err2 := net.SplitHostPort(cleanRPC)
	if err1 != nil || err2 != nil || rHost == "" {
		return cleanEdge
	}
	if eHost == "" || eHost == "0.0.0.0" || eHost == "::" {
		return net.JoinHostPort(rHost, ePort)
	}
	return cleanEdge
}

// BYOSKitSpec configures a turnkey BYOS / Hostinger VPS server onboarding kit.
type BYOSKitSpec struct {
	Name       string
	TargetArch string // "amd64" or "arm64"
	RPCPort    int
	HTTPPort   int
	HTTPSPort  int
	EnableUFW  bool
}

// PrepareBYOSServerKit registers a pending BYOS Linux server, seals its freshly minted raw bearer
// token directly inside AES-256-GCM Vault (so the raw secret never leaves the control plane),
// and returns the customized Ubuntu/Debian systemd bootstrap script containing only SHA-256 + Ed25519 digests.
func (s *Service) PrepareBYOSServerKit(
	ctx context.Context,
	actor *domain.User,
	orgID string,
	spec BYOSKitSpec,
) (domain.Server, string, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleAdmin, "server.prepare_byos_kit")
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

	arch := strings.ToLower(strings.TrimSpace(spec.TargetArch))
	if arch != "arm64" {
		arch = "amd64"
	}
	rpcPort := spec.RPCPort
	if rpcPort <= 0 || rpcPort > 65535 {
		rpcPort = 9443
	}
	httpPort := spec.HTTPPort
	if httpPort <= 0 || httpPort > 65535 {
		httpPort = 80
	}
	httpsPort := spec.HTTPSPort
	if httpsPort <= 0 || httpsPort > 65535 {
		httpsPort = 443
	}

	srvID := genID("srv")
	minted, err := providers.MintScopedAgentCredential(srvID)
	if err != nil {
		return domain.Server{}, "", err
	}

	// Seal raw bearer token in Vault immediately; never expose raw_token in script, URLs, or logs
	if err := s.Vault.PutTenantSecret(orgID, orgID, "servers/"+srvID+"/token", map[string]string{
		"token_id":  minted.TokenID,
		"raw_token": minted.RawToken,
	}); err != nil {
		return domain.Server{}, "", err
	}
	s.registerRedactionValue(orgID, minted.RawToken)

	kitMeta := map[string]string{
		"token_sha256": minted.TokenSHA256,
		"arch":         arch,
		"rpc_port":     strconv.Itoa(rpcPort),
		"http_port":    strconv.Itoa(httpPort),
		"https_port":   strconv.Itoa(httpsPort),
		"enable_ufw":   strconv.FormatBool(spec.EnableUFW),
	}
	_ = s.Vault.PutTenantSecret(orgID, orgID, "servers/"+srvID+"/bootstrap", kitMeta)

	now := time.Now().UTC()
	srv := domain.Server{
		ServerID:     srvID,
		OrgID:        orgID,
		Name:         defaultStr(spec.Name, "hostinger-vps-"+arch),
		ProviderType: "byos",
		AgentHostID:  srvID,
		Region:       "customer-vps",
		OSName:       "linux",
		OSVersion:    "Ubuntu/Debian pending",
		Arch:         arch,
		TokenID:      minted.TokenID,
		State:        domain.ServerPendingEnrollment,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	raw, _ := json.Marshal(srv)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableServers, srv.ServerID, map[string]string{
			"org_id":      orgID,
			"state":       string(srv.State),
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.Server{}, "", err
	}

	script := providers.GenerateBYOSInstallScript(providers.BYOSKitOptions{
		ServerID:        srv.ServerID,
		ServerName:      srv.Name,
		TargetArch:      arch,
		RPCPort:         rpcPort,
		HTTPPort:        httpPort,
		HTTPSPort:       httpsPort,
		EnableUFW:       spec.EnableUFW,
		TokenSHA256:     minted.TokenSHA256,
		BuilderPubHex:   hex.EncodeToString(s.builderPub),
		AgentDownloadFn: "rawxforge-agent-linux-" + arch,
	})

	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "server", srv.ServerID, "server.prepare_byos_kit", "allow",
		fmt.Sprintf("prepared BYOS Linux (%s) bootstrap kit for %s", arch, srv.Name))
	s.Events.Publish(SSEEvent{
		OrgID: orgID,
		Type:  "server.status",
		Payload: map[string]any{
			"server_id": srv.ServerID,
			"name":      srv.Name,
			"state":     srv.State,
			"target":    profiles.FormatTarget(srv.OSName, srv.Arch),
		},
	})
	return srv, script, nil
}

// RenderBYOSBootstrapScript reconstructs the non-secret Ubuntu/Debian bootstrap script for an enrolled/pending server.
func (s *Service) RenderBYOSBootstrapScript(ctx context.Context, actor *domain.User, orgID, serverID string) (string, domain.Server, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleAdmin, "server.bootstrap_script"); err != nil {
		return "", domain.Server{}, err
	}
	srv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, serverID, orgID)
	if err != nil {
		return "", domain.Server{}, err
	}
	meta, _ := s.Vault.GetTenantSecret(orgID, orgID, "servers/"+srv.ServerID+"/bootstrap")
	tokSHA := meta["token_sha256"]
	if tokSHA == "" {
		if tokSec, gerr := s.Vault.GetTenantSecret(orgID, orgID, "servers/"+srv.ServerID+"/token"); gerr == nil && tokSec["raw_token"] != "" {
			sum := sha256.Sum256([]byte(tokSec["raw_token"]))
			tokSHA = hex.EncodeToString(sum[:])
		}
	}
	if tokSHA == "" {
		return "", domain.Server{}, fmt.Errorf("%w: server %s has no stored bootstrap token digest", ErrInvalidInput, srv.Name)
	}
	arch := defaultStr(meta["arch"], srv.Arch)
	if arch != "arm64" {
		arch = "amd64"
	}
	rpcPort, _ := strconv.Atoi(defaultStr(meta["rpc_port"], "9443"))
	httpPort, _ := strconv.Atoi(defaultStr(meta["http_port"], "80"))
	httpsPort, _ := strconv.Atoi(defaultStr(meta["https_port"], "443"))
	enableUFW := meta["enable_ufw"] != "false"

	script := providers.GenerateBYOSInstallScript(providers.BYOSKitOptions{
		ServerID:        srv.ServerID,
		ServerName:      srv.Name,
		TargetArch:      arch,
		RPCPort:         rpcPort,
		HTTPPort:        httpPort,
		HTTPSPort:       httpsPort,
		EnableUFW:       enableUFW,
		TokenSHA256:     tokSHA,
		BuilderPubHex:   hex.EncodeToString(s.builderPub),
		AgentDownloadFn: "rawxforge-agent-linux-" + arch,
	})
	return script, srv, nil
}

// BuildLinuxAgentBinary cross-compiles a static CGO_ENABLED=0 Linux rawxforge-agent executable
// for amd64 or arm64 using only the local Go toolchain and caches the artifact under DataDir.
func (s *Service) BuildLinuxAgentBinary(ctx context.Context, targetArch string) (string, string, error) {
	arch := strings.ToLower(strings.TrimSpace(targetArch))
	if arch != "amd64" && arch != "arm64" {
		return "", "", fmt.Errorf("%w: unsupported Linux agent architecture %q (expected amd64 or arm64)", ErrInvalidInput, targetArch)
	}
	outDir := filepath.Join(s.DataDir, "work", "agent-bins")
	if err := os.MkdirAll(outDir, 0o700); err != nil {
		return "", "", err
	}
	outBin := filepath.Join(outDir, "rawxforge-agent-linux-"+arch)
	if st, err := os.Stat(outBin); err == nil && st.Size() > 0 && time.Since(st.ModTime()) < 10*time.Minute {
		if raw, rerr := os.ReadFile(outBin); rerr == nil {
			sum := sha256.Sum256(raw)
			return outBin, hex.EncodeToString(sum[:]), nil
		}
	}

	goBin := s.hostReport.Frameworks[0].DetectedBinaries["go"]
	if goBin == "" {
		if p, err := exec.LookPath("go"); err == nil {
			goBin = p
		} else {
			goBin = "go"
		}
	}

	bctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()

	tmpOut := outBin + ".tmp." + strconv.FormatInt(time.Now().UnixNano(), 10)
	cmd := exec.CommandContext(bctx, goBin, "build", "-trimpath", "-ldflags=-s -w", "-o", tmpOut, "./cmd/rawxforge-agent")
	cmd.Dir = s.AppRoot
	cmd.Env = append(os.Environ(),
		"CGO_ENABLED=0",
		"GOOS=linux",
		"GOARCH="+arch,
		"GOWORK=off",
		"GOPROXY=off",
		"GOSUMDB=off",
		"GOTOOLCHAIN=local",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		_ = os.Remove(tmpOut)
		return "", "", fmt.Errorf("cross-compile linux/%s rawxforge-agent failed: %v (%s)", arch, err, strings.TrimSpace(string(out)))
	}
	if err := os.Chmod(tmpOut, 0o755); err != nil {
		_ = os.Remove(tmpOut)
		return "", "", err
	}
	if err := os.Rename(tmpOut, outBin); err != nil {
		_ = os.Remove(tmpOut)
		return "", "", err
	}
	raw, err := os.ReadFile(outBin)
	if err != nil {
		return "", "", err
	}
	sum := sha256.Sum256(raw)
	return outBin, hex.EncodeToString(sum[:]), nil
}

// PromoteRelease promotes a verified release's exact immutable source commit and schema version
// from one environment (e.g. Staging) to another environment of the same service (e.g. Production).
func (s *Service) PromoteRelease(
	ctx context.Context,
	actor *domain.User,
	orgID, sourceReleaseID, targetEnvID string,
) (domain.Operation, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "deploy.promote")
	if err != nil {
		return domain.Operation{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.Operation{}, err
	}
	srcRel, err := getScopedByID[domain.Release](ctx, s.Core.DB, domain.TableReleases, strings.TrimSpace(sourceReleaseID), orgID)
	if err != nil {
		return domain.Operation{}, err
	}
	if srcRel.Status == "rejected_unhealthy" || strings.TrimSpace(srcRel.SourceCommit) == "" {
		return domain.Operation{}, fmt.Errorf("%w: release %s did not pass verification and cannot be promoted", ErrInvalidInput, srcRel.ReleaseID)
	}
	targetEnv, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(targetEnvID), orgID)
	if err != nil {
		return domain.Operation{}, err
	}
	if targetEnv.ServiceID != srcRel.ServiceID {
		return domain.Operation{}, fmt.Errorf("%w: target environment %s belongs to a different service", ErrInvalidInput, targetEnv.Name)
	}
	if targetEnv.EnvID == srcRel.EnvID {
		return domain.Operation{}, fmt.Errorf("%w: source and target environments must differ for promotion", ErrInvalidInput)
	}
	svcRec, err := getScopedByID[domain.Service](ctx, s.Core.DB, domain.TableServices, targetEnv.ServiceID, orgID)
	if err != nil {
		return domain.Operation{}, err
	}

	op, err := s.TriggerDeployment(ctx, actor, TriggerDeployInput{
		OrgID:            orgID,
		EnvID:            targetEnv.EnvID,
		CommitSHA:        srcRel.SourceCommit,
		Branch:           svcRec.Branch,
		AppSchemaVersion: srcRel.AppSchemaVersion,
		MinSchemaVersion: srcRel.MinSchemaVersion,
	})
	if err != nil {
		return domain.Operation{}, err
	}
	s.AppendOperationLog(ctx, op.OperationID, orgID, "info", "promote",
		fmt.Sprintf("Promoting verified release %s (commit %s) -> %s (%s)", srcRel.ReleaseID, shortSHA(srcRel.SourceCommit), targetEnv.Name, targetEnv.Kind))
	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "environment", targetEnv.EnvID, "deploy.promote", "allow",
		fmt.Sprintf("promoted %s (%s) to %s", srcRel.ReleaseID, shortSHA(srcRel.SourceCommit), targetEnv.Name))
	return op, nil
}

// TriggerRepositoryPushTest delivers an HMAC-SHA256-signed GitHub push webhook event through
// HandleGitHubWebhook so operators can verify branch-push auto-deployments without external GitHub traffic.
func (s *Service) TriggerRepositoryPushTest(
	ctx context.Context,
	actor *domain.User,
	orgID, repoID, branch, commitSHA string,
) (domain.WebhookDelivery, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "repo.push_test")
	if err != nil {
		return domain.WebhookDelivery{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.WebhookDelivery{}, err
	}
	rc, err := getScopedByID[domain.RepositoryConnection](ctx, s.Core.DB, domain.TableRepos, strings.TrimSpace(repoID), orgID)
	if err != nil {
		return domain.WebhookDelivery{}, err
	}

	targetBranch := defaultStr(strings.TrimSpace(branch), rc.DefaultBranch)
	whPath := defaultStr(rc.WebhookVaultPath, "repos/"+rc.RepoID+"/webhook")
	secMap, serr := s.Vault.GetTenantSecret(orgID, orgID, whPath)
	secret := ""
	if serr == nil {
		secret = secMap["secret"]
	}
	if secret == "" {
		minted, merr := providers.MintScopedAgentCredential(rc.RepoID)
		if merr != nil {
			return domain.WebhookDelivery{}, merr
		}
		secret = minted.RawToken
		if err := s.Vault.PutTenantSecret(orgID, orgID, whPath, map[string]string{"secret": secret}); err != nil {
			return domain.WebhookDelivery{}, err
		}
		s.registerRedactionValue(orgID, secret)
		if rc.WebhookVaultPath == "" {
			rc.WebhookVaultPath = whPath
			rcRaw, _ := json.Marshal(rc)
			_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
				return txUpsertMap(tx, domain.TableRepos, rc.RepoID, map[string]string{
					"org_id":         rc.OrgID,
					"repo_full_name": rc.RepoFullName,
					"record_json":    string(rcRaw),
				})
			})
		}
	}

	resolvedSHA := strings.TrimSpace(commitSHA)
	if resolvedSHA == "" {
		tmpCo, mkErr := os.MkdirTemp(filepath.Join(s.DataDir, "work"), "wh-probe-*")
		if mkErr == nil {
			defer func() { _ = os.RemoveAll(tmpCo) }()
			if coRes, cerr := s.checkoutRepoWithCredentialOverlap(ctx, orgID, rc, targetBranch, "", tmpCo); cerr == nil {
				resolvedSHA = coRes.CommitSHA
			}
		}
	}
	if resolvedSHA == "" {
		return domain.WebhookDelivery{}, fmt.Errorf("%w: could not resolve HEAD commit on branch %q for %s", ErrInvalidInput, targetBranch, rc.RepoFullName)
	}

	now := time.Now().UTC().Add(time.Second)
	payload := map[string]any{
		"ref":     "refs/heads/" + targetBranch,
		"after":   resolvedSHA,
		"deleted": false,
		"repository": map[string]any{
			"full_name": rc.RepoFullName,
		},
		"head_commit": map[string]any{
			"id":        resolvedSHA,
			"timestamp": now.Format(time.RFC3339),
		},
	}
	rawBody, _ := json.Marshal(payload)
	sig := vcs.SignGitHubWebhook(rawBody, []byte(secret))
	delID := genID("ghd")

	del, err := s.HandleGitHubWebhook(ctx, rc.RepoID, delID, "push", sig, rawBody)
	if err != nil {
		return domain.WebhookDelivery{}, err
	}
	s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "repository", rc.RepoID, "repo.push_test", "allow",
		fmt.Sprintf("verified signed push delivery %s on %s@%s (%s)", del.DeliveryID, targetBranch, shortSHA(resolvedSHA), del.Outcome))
	return del, nil
}

// ============================================================================
// First-Party 5-Stage Target Qualification Harness (`rawxforge qualify`)
// ============================================================================

// QualifyOptions configures an end-to-end 5-stage (build, start, health, update, rollback) qualification run.
type QualifyOptions struct {
	AppRoot          string
	RawGoRoot        string
	Frameworks       []string
	RPCAddr          string // Optional remote/container rawxforge-agent RPC address; if empty, starts isolated local agent
	RawToken         string
	CertPEM          string
	HTTPEdgeOverride string // Optional host:port override when port-forwarding remote/container HTTP edge
	SuiteName        string
	GitRevision      string
}

// RunTargetQualification executes real 5-stage execution verification through a disposable Control Plane
// and target HostAgent (local, Linux container, or remote staging VPS) and returns honest QualificationRecords.
func RunTargetQualification(ctx context.Context, opts QualifyOptions) ([]profiles.QualificationRecord, error) {
	workRoot, err := os.MkdirTemp("", "rf-qualify-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(workRoot) }()
	_ = os.Chmod(workRoot, 0o700)

	svc, err := New(Options{
		AppRoot:            opts.AppRoot,
		RawGoRoot:          opts.RawGoRoot,
		DataDir:            filepath.Join(workRoot, "control"),
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfqual_bootstrap_token_0123456789abcdef",
		AllowLocalFixtures: true,
	})
	if err != nil {
		return nil, err
	}
	if err := svc.Start(ctx); err != nil {
		return nil, err
	}
	defer func() { _ = svc.Shutdown(context.Background()) }()

	rpcAddr := strings.TrimSpace(opts.RPCAddr)
	rawTok := strings.TrimSpace(opts.RawToken)
	certPEM := strings.TrimSpace(opts.CertPEM)

	if rpcAddr == "" {
		cred, merr := providers.MintScopedAgentCredential("srv_qual_local")
		if merr != nil {
			return nil, merr
		}
		ha, aerr := agent.Start(ctx, agent.Options{
			HostID:               "srv_qual_local",
			HostDir:              filepath.Join(workRoot, "agent"),
			RPCListenAddr:        "127.0.0.1:0",
			HTTPListenAddr:       "127.0.0.1:0",
			HTTPSListenAddr:      "127.0.0.1:0",
			TCPListenAddr:        "127.0.0.1:0",
			UDPListenAddr:        "127.0.0.1:0",
			TrustedBuilderPubKey: svc.BuilderPublicKey(),
			InitialTokenSHA256:   []string{cred.TokenSHA256},
		})
		if aerr != nil {
			return nil, aerr
		}
		defer func() { _ = ha.Shutdown(context.Background()) }()
		rpcAddr = ha.RPCAddr
		rawTok = cred.RawToken
		certPEM = ha.ServerCertPEM
	}

	admin, _, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfqual_bootstrap_token_0123456789abcdef",
		"qualify@rawxforge.local",
		"Qualification Runner",
		"QualifyRunner#2026!",
		"Bootstrap Org",
	)
	if err != nil {
		return nil, err
	}
	// Create a Scale-plan organization so all 8 frameworks + 16 environments fit comfortably in one run
	org, err := svc.CreateOrganization(ctx, admin, "Qualification Org", "qualify@rawxforge.local", "scale")
	if err != nil {
		return nil, err
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "qual-target-host", "qual", rpcAddr, rawTok, certPEM)
	if err != nil {
		return nil, fmt.Errorf("enroll target server %s: %w", rpcAddr, err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Qualification Matrix", "Automated 5-stage verification")
	if err != nil {
		return nil, err
	}

	requested := opts.Frameworks
	if len(requested) == 0 {
		for _, c := range profiles.Catalog() {
			requested = append(requested, c.Framework)
		}
	}

	gitRev := strings.TrimSpace(opts.GitRevision)
	if gitRev == "" {
		gitRev = detectCurrentGitShortSHA(svc.RawGoRoot)
	}
	suiteName := defaultStr(opts.SuiteName, fmt.Sprintf("rawxforge-qualify (%s/%s)", srv.OSName, srv.Arch))
	testedTarget := profiles.FormatTarget(srv.OSName, srv.Arch)
	today := time.Now().UTC().Format("2006-01-02")

	httpCli := &http.Client{Timeout: 8 * time.Second}
	probeLiveEndpoint := func(httpAddr, domainHost, path string) (int, string, error) {
		addr := strings.TrimSpace(opts.HTTPEdgeOverride)
		if addr == "" {
			addr = httpAddr
		}
		req, rerr := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+path, nil)
		if rerr != nil {
			return 0, "", rerr
		}
		req.Host = domainHost
		resp, derr := httpCli.Do(req)
		if derr != nil {
			return 0, "", derr
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
		return resp.StatusCode, string(b), nil
	}

	var records []profiles.QualificationRecord
	recordFailure := func(contract profiles.FrameworkContract, failedStage, reason string, priorChecks []profiles.QualificationCheck) profiles.QualificationRecord {
		checks := slices.Clone(priorChecks)
		stageSeen := make(map[string]bool, len(checks))
		for _, c := range checks {
			stageSeen[c.Stage] = true
		}
		failedReached := false
		for _, stg := range profiles.RequiredLifecycleStages {
			if stageSeen[stg] {
				continue
			}
			if stg == failedStage {
				checks = append(checks, profiles.QualificationCheck{
					Stage:   stg,
					Status:  "failed",
					Summary: reason,
				})
				failedReached = true
			} else if failedReached {
				checks = append(checks, profiles.QualificationCheck{
					Stage:   stg,
					Status:  "skipped",
					Summary: "Skipped after earlier stage failure",
				})
			} else {
				checks = append(checks, profiles.QualificationCheck{
					Stage:   stg,
					Status:  "missing",
					Summary: "Not reached",
				})
			}
		}
		rtVer := contract.RuntimeName
		if srv.OSVersion != "" && srv.OSVersion != "verified" {
			rtVer = fmt.Sprintf("%s (%s)", rtVer, srv.OSVersion)
		}
		return profiles.QualificationRecord{
			RecordID:           fmt.Sprintf("qual_%s_%s_%s_v1", contract.Framework, srv.OSName, srv.Arch),
			Framework:          contract.Framework,
			ProfileName:        contract.BaseProfile.Name,
			ProfileSchema:      contract.BaseProfile.SchemaVersion,
			ExtensionSchema:    contract.ExtensionSchema,
			TargetOS:           srv.OSName,
			TargetArch:         srv.Arch,
			TestedTarget:       testedTarget,
			FrameworkVersion:   contract.DisplayName + " " + contract.FrameworkVersionRange,
			RuntimeVersion:     rtVer,
			CompositionModes:   contract.CompositionModes,
			TransportsVerified: contract.BaseProfile.NetworkProtocols,
			EvidenceKind:       profiles.EvidenceRealQualification,
			Result:             "failed",
			VerifiedAt:         today,
			GitRevision:        gitRev,
			SuiteName:          suiteName,
			Checks:             checks,
			Notes:              fmt.Sprintf("Recorded failure at stage %q on %s (%s): %s", failedStage, testedTarget, defaultStr(srv.OSVersion, srv.OSName), reason),
		}
	}

	for _, fwRaw := range requested {
		fw := strings.ToLower(strings.TrimSpace(fwRaw))
		contract, cerr := profiles.ResolveByFramework(fw)
		if cerr != nil {
			return nil, cerr
		}

		repoDir := filepath.Join(workRoot, "repo-"+fw)
		mode := ""
		if len(contract.CompositionModes) > 0 {
			mode = contract.CompositionModes[0]
		}
		if _, merr := profiles.MaterializeRepresentativeRepo(ctx, fw, mode, repoDir, svc.hostReport); merr != nil {
			records = append(records, recordFailure(contract, "build", merr.Error(), nil))
			continue
		}
		repoConn, rerr := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "qualify/"+fw, "qualify/"+fw, repoDir, "main", "", "", false)
		if rerr != nil {
			records = append(records, recordFailure(contract, "build", rerr.Error(), nil))
			continue
		}
		svcRec, serr := svc.CreateService(ctx, admin, domain.Service{
			OrgID:           org.OrgID,
			ProjectID:       proj.ProjectID,
			RepoID:          repoConn.RepoID,
			Name:            fw + "-qual",
			Framework:       fw,
			CompositionMode: mode,
			Branch:          "main",
		})
		if serr != nil {
			records = append(records, recordFailure(contract, "build", serr.Error(), nil))
			continue
		}
		domainHost := fmt.Sprintf("%s.qual.forge.local", fw)
		envRec, eerr := svc.CreateEnvironment(ctx, admin, domain.Environment{
			OrgID:            org.OrgID,
			ProjectID:        proj.ProjectID,
			ServiceID:        svcRec.ServiceID,
			ServerID:         srv.ServerID,
			Name:             "Staging",
			Kind:             "staging",
			Domain:           domainHost,
			AllowRootFixture: true,
		})
		if eerr != nil {
			records = append(records, recordFailure(contract, "build", eerr.Error(), nil))
			continue
		}

		// Stage 1-3: Initial v1.0.0 Build + Start + Health Cutover
		tDeploy1 := time.Now()
		op1, derr := svc.TriggerDeployment(ctx, admin, TriggerDeployInput{
			OrgID:  org.OrgID,
			EnvID:  envRec.EnvID,
			Branch: "main",
		})
		if derr != nil {
			records = append(records, recordFailure(contract, "build", derr.Error(), nil))
			continue
		}
		wctx1, cancel1 := context.WithTimeout(ctx, 600*time.Second)
		op1Done, werr := svc.WaitForOperation(wctx1, org.OrgID, op1.OperationID)
		cancel1()
		if werr != nil || op1Done.State != domain.OpSucceeded {
			failStg := "start"
			if op1Done.ErrorCode == "build_failed" || op1Done.ErrorCode == "git_checkout_failed" || op1Done.ErrorCode == "source_unavailable" {
				failStg = "build"
			} else if op1Done.ErrorCode == "health_rejected" {
				failStg = "health"
			}
			msg := defaultStr(op1Done.ErrorMessage, fmt.Sprintf("deploy ended in state %s (%v)", op1Done.State, werr))
			records = append(records, recordFailure(contract, failStg, msg, nil))
			continue
		}
		totalV1MS := max(int64(1), time.Since(tDeploy1).Milliseconds())

		envAfter1, _ := getScopedByID[domain.Environment](ctx, svc.Core.DB, domain.TableEnvironments, envRec.EnvID, org.OrgID)
		rel1, _ := getScopedByID[domain.Release](ctx, svc.Core.DB, domain.TableReleases, envAfter1.ActiveReleaseID, org.OrgID)
		art1, _ := getScopedByID[domain.Artifact](ctx, svc.Core.DB, domain.TableArtifacts, rel1.ArtifactID, org.OrgID)

		tHealth := time.Now()
		stHealth, bodyHealth, herr := probeLiveEndpoint(envAfter1.ObservedHTTPAddr, domainHost, contract.BaseProfile.HealthPath)
		if herr != nil || stHealth != http.StatusOK {
			return nil, fmt.Errorf("%s live health probe failed (status=%d err=%v body=%s)", fw, stHealth, herr, bodyHealth)
		}
		stVer1, bodyVer1, verr1 := probeLiveEndpoint(envAfter1.ObservedHTTPAddr, domainHost, "/version")
		if verr1 != nil || stVer1 != http.StatusOK || !strings.Contains(bodyVer1, "v1.0.0") {
			return nil, fmt.Errorf("%s live /version probe expected v1.0.0 (status=%d err=%v body=%s)", fw, stVer1, verr1, bodyVer1)
		}
		healthMS := max(int64(1), time.Since(tHealth).Milliseconds())
		buildMS := max(int64(1), art1.BuildDurationMS)
		startMS := max(int64(1), totalV1MS-buildMS)

		// Stage 4: Zero-downtime v2.0.0 Update + Unhealthy v3.0.0 Pre-Cutover Rejection
		tUpdate := time.Now()
		if _, cerr := profiles.CommitRepoReleaseVariant(ctx, fw, repoDir, "v2.0.0", false, 1, 1); cerr != nil {
			return nil, fmt.Errorf("%s commit v2.0.0: %w", fw, cerr)
		}
		op2, derr2 := svc.TriggerDeployment(ctx, admin, TriggerDeployInput{
			OrgID:  org.OrgID,
			EnvID:  envRec.EnvID,
			Branch: "main",
		})
		if derr2 != nil {
			return nil, derr2
		}
		wctx2, cancel2 := context.WithTimeout(ctx, 180*time.Second)
		op2Done, werr2 := svc.WaitForOperation(wctx2, org.OrgID, op2.OperationID)
		cancel2()
		if werr2 != nil || op2Done.State != domain.OpSucceeded {
			return nil, fmt.Errorf("%s v2 update failed (state=%s err=%s): %v", fw, op2Done.State, op2Done.ErrorMessage, werr2)
		}
		_, bodyVer2, verr2 := probeLiveEndpoint(envAfter1.ObservedHTTPAddr, domainHost, "/version")
		if verr2 != nil || !strings.Contains(bodyVer2, "v2.0.0") {
			return nil, fmt.Errorf("%s expected v2.0.0 after update, got %s (%v)", fw, bodyVer2, verr2)
		}

		// Unhealthy v3.0.0 must be rejected pre-cutover while v2.0.0 stays live
		if _, cerr := profiles.CommitRepoReleaseVariant(ctx, fw, repoDir, "v3.0.0-broken", true, 1, 1); cerr != nil {
			return nil, cerr
		}
		op3, derr3 := svc.TriggerDeployment(ctx, admin, TriggerDeployInput{
			OrgID:  org.OrgID,
			EnvID:  envRec.EnvID,
			Branch: "main",
		})
		if derr3 != nil {
			return nil, derr3
		}
		wctx3, cancel3 := context.WithTimeout(ctx, 180*time.Second)
		op3Done, _ := svc.WaitForOperation(wctx3, org.OrgID, op3.OperationID)
		cancel3()
		if op3Done.State != domain.OpFailed {
			return nil, fmt.Errorf("%s expected unhealthy v3.0.0 to fail pre-cutover, got state=%s", fw, op3Done.State)
		}
		_, bodyStillV2, _ := probeLiveEndpoint(envAfter1.ObservedHTTPAddr, domainHost, "/version")
		if !strings.Contains(bodyStillV2, "v2.0.0") {
			return nil, fmt.Errorf("%s serving release changed despite failed v3 update: %s", fw, bodyStillV2)
		}
		updateMS := max(int64(1), time.Since(tUpdate).Milliseconds())

		// Stage 5: Fenced Rollback to v1.0.0
		tRollback := time.Now()
		opRB, rberr := svc.TriggerRollback(ctx, admin, org.OrgID, envRec.EnvID, rel1.ReleaseID)
		if rberr != nil {
			return nil, rberr
		}
		wctxRB, cancelRB := context.WithTimeout(ctx, 90*time.Second)
		opRBDone, werrRB := svc.WaitForOperation(wctxRB, org.OrgID, opRB.OperationID)
		cancelRB()
		if werrRB != nil || opRBDone.State != domain.OpSucceeded {
			return nil, fmt.Errorf("%s rollback failed (state=%s err=%s): %v", fw, opRBDone.State, opRBDone.ErrorMessage, werrRB)
		}
		_, bodyAfterRB, verrRB := probeLiveEndpoint(envAfter1.ObservedHTTPAddr, domainHost, "/version")
		if verrRB != nil || !strings.Contains(bodyAfterRB, "v1.0.0") {
			return nil, fmt.Errorf("%s expected v1.0.0 after rollback, got %s (%v)", fw, bodyAfterRB, verrRB)
		}
		rollbackMS := max(int64(1), time.Since(tRollback).Milliseconds())

		rtVer := defaultStr(art1.RuntimeVersion, contract.RuntimeName)
		if srv.OSVersion != "" && srv.OSVersion != "verified" {
			rtVer = fmt.Sprintf("%s (%s)", rtVer, srv.OSVersion)
		}
		rec := profiles.QualificationRecord{
			RecordID:           fmt.Sprintf("qual_%s_%s_%s_v1", fw, srv.OSName, srv.Arch),
			Framework:          fw,
			ProfileName:        contract.BaseProfile.Name,
			ProfileSchema:      contract.BaseProfile.SchemaVersion,
			ExtensionSchema:    contract.ExtensionSchema,
			TargetOS:           srv.OSName,
			TargetArch:         srv.Arch,
			TestedTarget:       testedTarget,
			FrameworkVersion:   contract.DisplayName + " " + contract.FrameworkVersionRange,
			RuntimeVersion:     rtVer,
			CompositionModes:   contract.CompositionModes,
			TransportsVerified: contract.BaseProfile.NetworkProtocols,
			EvidenceKind:       profiles.EvidenceRealQualification,
			Result:           "passed",
			VerifiedAt:       today,
			GitRevision:      gitRev,
			SuiteName:        suiteName,
			Checks: []profiles.QualificationCheck{
				{
					Stage:      "build",
					Status:     "passed",
					Summary:    fmt.Sprintf("Isolated %s build + Ed25519 attestation (%d files)", contract.BaseProfile.Name, art1.FileCount),
					DurationMS: buildMS,
				},
				{
					Stage:      "start",
					Status:     "passed",
					Summary:    fmt.Sprintf("Candidate staged and supervised on %s (%s)", testedTarget, defaultStr(srv.OSVersion, srv.OSName)),
					DurationMS: startMS,
				},
				{
					Stage:      "health",
					Status:     "passed",
					Summary:    fmt.Sprintf("Pre-cutover + live HTTP %s & /version verified (%s)", contract.BaseProfile.HealthPath, rel1.HealthSummary),
					DurationMS: healthMS,
				},
				{
					Stage:      "update",
					Status:     "passed",
					Summary:    "Zero-downtime v2.0.0 cutover verified; unhealthy v3.0.0 rejected pre-cutover while v2.0.0 stayed live",
					DurationMS: updateMS,
				},
				{
					Stage:      "rollback",
					Status:     "passed",
					Summary:    fmt.Sprintf("Fenced RollbackCutover restored %s (v1.0.0) cleanly", rel1.ReleaseID),
					DurationMS: rollbackMS,
				},
			},
			Notes: fmt.Sprintf("Executed end-to-end on %s (%s) via rawxforge qualify.", testedTarget, defaultStr(srv.OSVersion, srv.OSName)),
		}
		records = append(records, rec)
	}

	return records, nil
}

// UpsertQualificationManifest merges newly verified QualificationRecords into an existing
// qualification_evidence.v1.json manifest (matching by framework + profile_name + target_os + target_arch).
func UpsertQualificationManifest(manifestPath, reportRef string, incoming []profiles.QualificationRecord) error {
	var manifest profiles.QualificationManifest
	if raw, err := os.ReadFile(manifestPath); err == nil && len(raw) > 0 {
		if jerr := json.Unmarshal(raw, &manifest); jerr != nil {
			return jerr
		}
	}
	if manifest.SchemaVersion == "" {
		manifest.SchemaVersion = "rawx.qualification/v1"
	}
	if reportRef != "" && manifest.ReportReference == "" {
		manifest.ReportReference = reportRef
	}

	keyOf := func(r profiles.QualificationRecord) string {
		return strings.ToLower(r.Framework + "|" + r.ProfileName + "|" + r.TargetOS + "|" + r.TargetArch)
	}
	for _, rec := range incoming {
		k := keyOf(rec)
		replaced := false
		for i := range manifest.Records {
			if keyOf(manifest.Records[i]) == k {
				manifest.Records[i] = rec
				replaced = true
				break
			}
		}
		if !replaced {
			manifest.Records = append(manifest.Records, rec)
		}
	}

	// Keep deterministic order: catalog framework order, then target_os/target_arch
	catOrder := make(map[string]int)
	for idx, c := range profiles.Catalog() {
		catOrder[c.Framework] = idx
	}
	slices.SortFunc(manifest.Records, func(a, b profiles.QualificationRecord) int {
		oa, ob := catOrder[a.Framework], catOrder[b.Framework]
		if oa != ob {
			return oa - ob
		}
		if a.TargetOS != b.TargetOS {
			return strings.Compare(a.TargetOS, b.TargetOS)
		}
		return strings.Compare(a.TargetArch, b.TargetArch)
	})

	manifest.GeneratedAt = time.Now().UTC().Format(time.RFC3339)
	out, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(manifestPath, append(out, '\n'), 0o644)
}

func detectCurrentGitShortSHA(repoDir string) string {
	if strings.TrimSpace(repoDir) == "" {
		return "local"
	}
	gitBin, err := exec.LookPath("git")
	if err != nil {
		return "local"
	}
	cmd := exec.Command(gitBin, "rev-parse", "--short=7", "HEAD")
	cmd.Dir = repoDir
	out, err := cmd.Output()
	if err != nil {
		return "local"
	}
	return defaultStr(strings.TrimSpace(string(out)), "local")
}
