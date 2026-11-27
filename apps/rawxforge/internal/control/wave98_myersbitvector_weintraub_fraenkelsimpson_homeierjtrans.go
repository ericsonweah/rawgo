package control

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/vcs"
	"github.com/ericsonweah/rawgo/primitives/fraenkelsimpson"
	"github.com/ericsonweah/rawgo/primitives/homeierjtrans"
	"github.com/ericsonweah/rawgo/primitives/myersbitvector"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/weintraubcyclecanceling"
)

// ============================================================================
// 1. Gene Myers (1999) Bit-Vector Levenshtein Matcher (613th, /servers + RPC)
// ============================================================================

// RunMyersBitVectorInput configures a Myers (1999) bit-vector scan (613th).
type RunMyersBitVectorInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgMyersBitVectorCertify executes Myers's (1999) bit-vector Levenshtein matcher (613th)
// in-process and co-verifies on the target online HostAgent when available.
func (s *Service) RunOrgMyersBitVectorCertify(ctx context.Context, actor *domain.User, in RunMyersBitVectorInput) (domain.MyersBitVectorProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "myersbitvector.certify")
	if err != nil {
		return domain.MyersBitVectorProofRecord{}, err
	}
	spec := myersbitvector.PresetMyersBitVectorSpec(in.Preset, in.ScannerName)
	rep, err := myersbitvector.CertifyMyersBitVector(spec)
	if err != nil {
		return domain.MyersBitVectorProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	srv, hasSrv := s.pickOnlineTargetServer(ctx, org.OrgID, in.ServerID)
	srvID := ""
	hostVerified := false
	hostID := ""
	recPath := ""
	if hasSrv {
		srvID = srv.ServerID
		if cli, dErr := s.dialServerAgent(ctx, org.OrgID, srv); dErr == nil {
			var aResp agent.CertifyHostMyersBitVectorResp
			cErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostMyersBitVector", agent.CertifyHostMyersBitVectorReq{
				Spec: spec,
			}, &aResp, rpc.CallOptions{Version: agent.AgentContractV2, Idempotent: true})
			_ = cli.Close()
			if cErr == nil && aResp.Report.ProofDigestSHA256 == rep.ProofDigestSHA256 {
				hostVerified = true
				hostID = aResp.HostID
				recPath = aResp.ReceiptPath
			}
		}
	}

	rec := domain.MyersBitVectorProofRecord{
		ProofID:              genID("mbv"),
		OrgID:                org.OrgID,
		ServerID:             srvID,
		PrimitiveOrdinal:     myersbitvector.PrimitiveOrdinal,
		ScannerName:          rep.ScannerName,
		Preset:               rep.Preset,
		RuleCount:            rep.RuleCount,
		MaxConfiguredEdits:   rep.MaxConfiguredEdits,
		TotalBytesScanned:    rep.TotalBytesScanned,
		TotalWordOperations:  rep.TotalWordOperations,
		TotalMatches:         rep.TotalMatches,
		ExactMatches:         rep.ExactMatches,
		EditApproximateHits:  rep.EditApproximateHits,
		WarnMatches:          rep.WarnMatches,
		CriticalMatches:      rep.CriticalMatches,
		ZeroAllocVerified:    rep.ZeroAllocVerified,
		SellersOracleExactOK: rep.SellersOracleExactOK,
		HostAgentVerified:    hostVerified,
		HostID:               hostID,
		ReceiptPath:          recPath,
		Verdict:              rep.Verdict,
		GateMyersSafe:        rep.GateMyersSafe,
		Diagnostic:           rep.Diagnostic,
		ProofDigestSHA256:    rep.ProofDigestSHA256,
		CertifiedBy:          actor.Email,
		CertifiedAt:          time.Now().UTC(),
	}
	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableMyersBitVectorProofs, rec.ProofID, map[string]string{
		"org_id":      rec.OrgID,
		"server_id":   rec.ServerID,
		"record_json": string(raw),
	}); err != nil {
		return domain.MyersBitVectorProofRecord{}, err
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "myersbitvector", rec.ProofID, "servers.myersbitvector.certify", "allow", rec.Diagnostic)
	return rec, nil
}

// ListOrgMyersBitVectorProofs returns Myers (1999) proofs sorted newest-first.
func (s *Service) ListOrgMyersBitVectorProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.MyersBitVectorProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "myersbitvector.list"); err != nil {
		return nil, err
	}
	out := queryByOrg[domain.MyersBitVectorProofRecord](ctx, s.Core.DB, domain.TableMyersBitVectorProofs, strings.TrimSpace(orgID))
	sort.Slice(out, func(i, j int) bool { return out[i].CertifiedAt.After(out[j].CertifiedAt) })
	return out, nil
}

// ============================================================================
// 2. Weintraub (1974) Assignment Disjoint Cycle Canceling (614th, /networking)
// ============================================================================

// RunWeintraubCycleInput configures a Weintraub (1974) cycle-canceling certification (614th).
type RunWeintraubCycleInput struct {
	OrgID        string `json:"org_id"`
	ServerID     string `json:"server_id,omitempty"`
	TopologyName string `json:"topology_name"`
	Preset       string `json:"preset"`
}

// RunOrgWeintraubCycleCertify executes Weintraub's (1974) assignment cycle-canceling certifier (614th).
func (s *Service) RunOrgWeintraubCycleCertify(ctx context.Context, actor *domain.User, in RunWeintraubCycleInput) (domain.WeintraubCycleProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "weintraubcycle.certify")
	if err != nil {
		return domain.WeintraubCycleProofRecord{}, err
	}
	spec := weintraubcyclecanceling.PresetWeintraubCycleSpec(in.Preset, in.TopologyName)
	rep, err := weintraubcyclecanceling.CertifyWeintraubCycle(spec)
	if err != nil {
		return domain.WeintraubCycleProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	srv, hasSrv := s.pickOnlineTargetServer(ctx, org.OrgID, in.ServerID)
	srvID := ""
	hostVerified := false
	hostID := ""
	recPath := ""
	if hasSrv {
		srvID = srv.ServerID
		if cli, dErr := s.dialServerAgent(ctx, org.OrgID, srv); dErr == nil {
			var aResp agent.CertifyHostWeintraubCycleResp
			cErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostWeintraubCycle", agent.CertifyHostWeintraubCycleReq{
				Spec: spec,
			}, &aResp, rpc.CallOptions{Version: agent.AgentContractV2, Idempotent: true})
			_ = cli.Close()
			if cErr == nil && aResp.Report.ProofDigestSHA256 == rep.ProofDigestSHA256 {
				hostVerified = true
				hostID = aResp.HostID
				recPath = aResp.ReceiptPath
			}
		}
	}

	rec := domain.WeintraubCycleProofRecord{
		ProofID:                      genID("wcc"),
		OrgID:                        org.OrgID,
		ServerID:                     srvID,
		PrimitiveOrdinal:             weintraubcyclecanceling.PrimitiveOrdinal,
		TopologyName:                 rep.TopologyName,
		Preset:                       rep.Preset,
		NodeCount:                    rep.NodeCount,
		ArcCount:                     rep.ArcCount,
		RequiredFlow:                 rep.RequiredFlow,
		DeliveredFlow:                rep.DeliveredFlow,
		InitialFeasibleCostUSD:       rep.InitialFeasibleCostUSD,
		MinimumTotalCostUSD:          rep.MinimumTotalCostUSD,
		WarnCostCapUSD:               rep.WarnCostCapUSD,
		HardCostCapUSD:               rep.HardCostCapUSD,
		ScalingPhasesRun:             rep.ScalingPhasesRun,
		AssignmentSolvesExecuted:     rep.AssignmentSolvesExecuted,
		NegativeCyclesCanceled:       rep.NegativeCyclesCanceled,
		CostMonotonicityVerified:     rep.CostMonotonicityVerified,
		PrimalConservationVerified:   rep.PrimalConservationVerified,
		DualComplementarySlacknessOK: rep.DualComplementarySlacknessOK,
		HostAgentVerified:            hostVerified,
		HostID:                       hostID,
		ReceiptPath:                  recPath,
		Verdict:                      rep.Verdict,
		GateWeintraubSafe:            rep.GateWeintraubSafe,
		Diagnostic:                   rep.Diagnostic,
		ProofDigestSHA256:            rep.ProofDigestSHA256,
		CertifiedBy:                  actor.Email,
		CertifiedAt:                  time.Now().UTC(),
	}
	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableWeintraubCycleProofs, rec.ProofID, map[string]string{
		"org_id":      rec.OrgID,
		"server_id":   rec.ServerID,
		"record_json": string(raw),
	}); err != nil {
		return domain.WeintraubCycleProofRecord{}, err
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "weintraubcycle", rec.ProofID, "networking.weintraubcycle.certify", "allow", rec.Diagnostic)
	return rec, nil
}

// ListOrgWeintraubCycleProofs returns Weintraub (1974) proofs sorted newest-first.
func (s *Service) ListOrgWeintraubCycleProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.WeintraubCycleProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "weintraubcycle.list"); err != nil {
		return nil, err
	}
	out := queryByOrg[domain.WeintraubCycleProofRecord](ctx, s.Core.DB, domain.TableWeintraubCycleProofs, strings.TrimSpace(orgID))
	sort.Slice(out, func(i, j int) bool { return out[i].CertifiedAt.After(out[j].CertifiedAt) })
	return out, nil
}

// ============================================================================
// 3. Fraenkel & Simpson (1998) Distinct-Square < 2n Scanner (615th)
// ============================================================================

// RunFraenkelSimpsonInput configures a Fraenkel & Simpson (1998) scan (615th).
type RunFraenkelSimpsonInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgFraenkelSimpsonScan executes Fraenkel & Simpson's (1998) distinct-square scanner (615th).
func (s *Service) RunOrgFraenkelSimpsonScan(ctx context.Context, actor *domain.User, in RunFraenkelSimpsonInput) (domain.FraenkelSimpsonScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "fraenkelsimpson.scan")
	if err != nil {
		return domain.FraenkelSimpsonScanRecord{}, err
	}
	spec := fraenkelsimpson.PresetFraenkelSimpsonSpec(in.Preset, in.ScannerName)
	rep, err := fraenkelsimpson.ScanFraenkelSimpson(spec)
	if err != nil {
		return domain.FraenkelSimpsonScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	rec := domain.FraenkelSimpsonScanRecord{
		ScanID:                    genID("fsp"),
		OrgID:                     org.OrgID,
		PrimitiveOrdinal:          fraenkelsimpson.PrimitiveOrdinal,
		ScannerName:               rep.ScannerName,
		Preset:                    rep.Preset,
		TraceCount:                rep.TraceCount,
		TotalSymbolsScanned:       rep.TotalSymbolsScanned,
		TotalZComparisons:         rep.TotalZComparisons,
		DistinctSquaresFound:      rep.DistinctSquaresFound,
		MaxRightmostPerIndex:      rep.MaxRightmostPerIndex,
		RightmostTwoLemmaVerified: rep.RightmostTwoLemmaVerified,
		TwoNMinusTwoBoundVerified: rep.TwoNMinusTwoBoundVerified,
		Verdict:                   rep.Verdict,
		GateFraenkelSimpsonSafe:   rep.GateFraenkelSimpsonSafe,
		Diagnostic:                rep.Diagnostic,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ScannedBy:                 actor.Email,
		ScannedAt:                 time.Now().UTC(),
	}
	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableFraenkelSimpsonScans, rec.ScanID, map[string]string{
		"org_id":      rec.OrgID,
		"verdict":     rec.Verdict,
		"record_json": string(raw),
	}); err != nil {
		return domain.FraenkelSimpsonScanRecord{}, err
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "fraenkelsimpson", rec.ScanID, "observability.fraenkelsimpson.scan", "allow", rec.Diagnostic)
	return rec, nil
}

// ListOrgFraenkelSimpsonScans returns Fraenkel & Simpson (1998) scans sorted newest-first.
func (s *Service) ListOrgFraenkelSimpsonScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.FraenkelSimpsonScanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "fraenkelsimpson.list"); err != nil {
		return nil, err
	}
	out := queryByOrg[domain.FraenkelSimpsonScanRecord](ctx, s.Core.DB, domain.TableFraenkelSimpsonScans, strings.TrimSpace(orgID))
	sort.Slice(out, func(i, j int) bool { return out[i].ScannedAt.After(out[j].ScannedAt) })
	return out, nil
}

// ============================================================================
// 4. Homeier (2000) Iterative J-Transformation Accelerator (616th · v102)
// ============================================================================

// RunHomeierJTransInput configures a Homeier (2000) J-transformation FinOps solve (616th · Schema v102).
type RunHomeierJTransInput struct {
	OrgID       string `json:"org_id"`
	PlannerName string `json:"planner_name"`
	Preset      string `json:"preset"`
}

// RunOrgHomeierJTransSolve executes Homeier's (2000) J-transformation solver (616th · Schema v102).
func (s *Service) RunOrgHomeierJTransSolve(ctx context.Context, actor *domain.User, in RunHomeierJTransInput) (domain.HomeierJTransPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "homeierjtrans.solve")
	if err != nil {
		return domain.HomeierJTransPlanRecord{}, err
	}
	spec := homeierjtrans.PresetHomeierJSpec(in.Preset, in.PlannerName)
	rep, err := homeierjtrans.SolveHomeierJ(spec)
	if err != nil {
		return domain.HomeierJTransPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	rec := domain.HomeierJTransPlanRecord{
		PlanID:                  genID("hmj"),
		OrgID:                   org.OrgID,
		PrimitiveOrdinal:        homeierjtrans.PrimitiveOrdinal,
		SchemaV102Ready:         rep.SchemaV102Ready,
		PlannerName:             rep.PlannerName,
		Preset:                  rep.Preset,
		TermCount:               rep.TermCount,
		TransformationOrder:     rep.TransformationOrder,
		RawLastPartialSumUSD:    rep.RawLastPartialSumUSD,
		AitkenDelta2EstimateUSD: rep.AitkenDelta2EstimateUSD,
		HomeierJEstimateUSD:     rep.HomeierJEstimateUSD,
		AbsoluteErrorUSD:        rep.AbsoluteErrorUSD,
		PrecisionGainOverRaw:    rep.PrecisionGainOverRaw,
		DividedDiffKernelOK:     rep.DividedDiffKernelOK,
		WarnCapUSD:              rep.WarnCapUSD,
		HardCapUSD:              rep.HardCapUSD,
		Verdict:                 rep.Verdict,
		GateHomeierJSafe:        rep.GateHomeierJSafe,
		Diagnostic:              rep.Diagnostic,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		SolvedBy:                actor.Email,
		SolvedAt:                time.Now().UTC(),
	}
	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableHomeierJTransPlans, rec.PlanID, map[string]string{
		"org_id":      rec.OrgID,
		"verdict":     rec.Verdict,
		"record_json": string(raw),
	}); err != nil {
		return domain.HomeierJTransPlanRecord{}, err
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "homeierjtrans", rec.PlanID, "billing.homeierjtrans.solve", "allow", rec.Diagnostic)
	return rec, nil
}

// ListOrgHomeierJTransPlans returns Homeier (2000) Schema v102 plans sorted newest-first.
func (s *Service) ListOrgHomeierJTransPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.HomeierJTransPlanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "homeierjtrans.list"); err != nil {
		return nil, err
	}
	out := queryByOrg[domain.HomeierJTransPlanRecord](ctx, s.Core.DB, domain.TableHomeierJTransPlans, strings.TrimSpace(orgID))
	sort.Slice(out, func(i, j int) bool { return out[i].SolvedAt.After(out[j].SolvedAt) })
	return out, nil
}

// ============================================================================
// Deliverable 2: Multi-Host L4 TCP + HTTP/TLS 1.3 SNI Coordinated Cutover
// & Unhealthy-Port Atomic Abort
// ============================================================================

// ExecuteCrossHostDualProtocolInput configures a coordinated L4 TCP + HTTP cutover on PrimaryEnvID.
type ExecuteCrossHostDualProtocolInput struct {
	OrgID          string `json:"org_id"`
	PrimaryEnvID   string `json:"primary_env_id"`
	CandidateEnvID string `json:"candidate_env_id,omitempty"`
	HTTPTargetURL  string `json:"http_target_url"`
	HTTPReadyPath  string `json:"http_ready_path,omitempty"`
	TCPTargetAddr  string `json:"tcp_target_addr"`
}

// ExecuteCrossHostDualProtocolCutover instructs PrimaryEnvID's HostAgent to verify BOTH HTTP readiness
// AND L4 TCP readiness before atomically cutting over both protocols in lockstep.
func (s *Service) ExecuteCrossHostDualProtocolCutover(ctx context.Context, actor *domain.User, in ExecuteCrossHostDualProtocolInput) (domain.DualProtocolCoordinatedCutoverReport, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "environment.dual_protocol.cutover")
	if err != nil {
		return domain.DualProtocolCoordinatedCutoverReport{}, err
	}
	primEnv, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(in.PrimaryEnvID), org.OrgID)
	if err != nil {
		return domain.DualProtocolCoordinatedCutoverReport{}, ErrNotFound
	}
	primSrv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, strings.TrimSpace(primEnv.ServerID), org.OrgID)
	if err != nil {
		return domain.DualProtocolCoordinatedCutoverReport{}, ErrNotFound
	}

	var hostOverride string
	if strings.TrimSpace(in.CandidateEnvID) != "" {
		if candEnv, cErr := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(in.CandidateEnvID), org.OrgID); cErr == nil && candEnv.Domain != "" && candEnv.Domain != primEnv.Domain {
			hostOverride = candEnv.Domain
		}
	}

	cli, err := s.dialServerAgent(ctx, org.OrgID, primSrv)
	if err != nil {
		return domain.DualProtocolCoordinatedCutoverReport{}, err
	}
	defer func() { _ = cli.Close() }()

	var resp agent.ExecuteDualProtocolCutoverResp
	if err := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "ExecuteDualProtocolCutover", agent.ExecuteDualProtocolCutoverReq{
		EnvID:              primEnv.EnvID,
		Domain:             primEnv.Domain,
		HTTPTargetURL:      strings.TrimSpace(in.HTTPTargetURL),
		HTTPReadyPath:      strings.TrimSpace(in.HTTPReadyPath),
		TCPTargetAddr:      strings.TrimSpace(in.TCPTargetAddr),
		HostHeaderOverride: hostOverride,
	}, &resp, rpc.CallOptions{
		Version:        agent.AgentContractV2,
		Idempotent:     true,
		IdempotencyKey: fmt.Sprintf("w98-dual-cut:%s:%d", primEnv.EnvID, time.Now().UnixNano()%100000),
	}); err != nil {
		return domain.DualProtocolCoordinatedCutoverReport{}, err
	}

	verdict := "DUAL_PROTOCOL_CUTOVER_COMMITTED"
	if !resp.Committed {
		verdict = "DUAL_PROTOCOL_ABORTED_UNHEALTHY_PORT"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "environment", primEnv.EnvID, "environment.dual_protocol.cutover", "allow",
		fmt.Sprintf("%s (http_ok=%v tcp_ok=%v active_tcp=%s abort=%s)", verdict, resp.CandidateHTTPReady, resp.CandidateTCPReady, resp.ActiveTCPTargetAddr, resp.AbortReason))

	return domain.DualProtocolCoordinatedCutoverReport{
		OrgID:               org.OrgID,
		PrimaryEnvID:        primEnv.EnvID,
		CandidateEnvID:      in.CandidateEnvID,
		PrimaryServerID:     primSrv.ServerID,
		HTTPTargetURL:       in.HTTPTargetURL,
		TCPTargetAddr:       in.TCPTargetAddr,
		CandidateHTTPReady:  resp.CandidateHTTPReady,
		CandidateTCPReady:   resp.CandidateTCPReady,
		Committed:           resp.Committed,
		ActiveTCPTargetAddr: resp.ActiveTCPTargetAddr,
		TCPEdgeListenAddr:   resp.TCPEdgeListenAddr,
		AbortReason:         resp.AbortReason,
		Verdict:             verdict,
		UpdatedAt:           resp.UpdatedAt,
	}, nil
}

// ============================================================================
// Deliverable 3: Scoped Git Deploy-Key SSH Ed25519 Overlap Rotation,
// Revoked-Key Fetch Reject & Live Rollout
// ============================================================================

func generateScopedSSHEd25519Keypair(comment string) (privPEM, pubLine, fpHex string, err error) {
	tmpDir, err := os.MkdirTemp("", "rf-ssh-deploykey-*")
	if err != nil {
		return "", "", "", err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	keyPath := filepath.Join(tmpDir, "id_ed25519")
	if out, gErr := exec.Command("ssh-keygen", "-t", "ed25519", "-N", "", "-C", comment, "-f", keyPath, "-q").CombinedOutput(); gErr != nil {
		return "", "", "", fmt.Errorf("ssh-keygen ed25519 failed: %w (%s)", gErr, string(out))
	}
	privBytes, err := os.ReadFile(keyPath)
	if err != nil {
		return "", "", "", err
	}
	pubBytes, err := os.ReadFile(keyPath + ".pub")
	if err != nil {
		return "", "", "", err
	}
	pubStr := strings.TrimSpace(string(pubBytes))
	sum := sha256.Sum256([]byte(pubStr))
	return strings.TrimSpace(string(privBytes)), pubStr, hex.EncodeToString(sum[:]), nil
}

// InitScopedSSHDeployKey mints an isolated Ed25519 SSH deploy keypair in Vault for an ssh:// repository.
func (s *Service) InitScopedSSHDeployKey(ctx context.Context, actor *domain.User, orgID, repoID, keyID, sshKnownHostLine string) (domain.ScopedSSHDeployKeyRotationReport, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleAdmin, "repo_ssh_deploy_key.init")
	if err != nil {
		return domain.ScopedSSHDeployKeyRotationReport{}, err
	}
	rc, err := getScopedByID[domain.RepositoryConnection](ctx, s.Core.DB, domain.TableRepos, strings.TrimSpace(repoID), org.OrgID)
	if err != nil {
		return domain.ScopedSSHDeployKeyRotationReport{}, ErrNotFound
	}
	kid := strings.TrimSpace(keyID)
	if kid == "" {
		kid = "ssh-deploy-v1"
	}
	privPEM, pubLine, fpHex, err := generateScopedSSHEd25519Keypair("rawxforge:" + rc.RepoID + ":" + kid)
	if err != nil {
		return domain.ScopedSSHDeployKeyRotationReport{}, err
	}
	if rc.TokenVaultPath == "" {
		rc.TokenVaultPath = "vcs/repo/" + rc.RepoID
		rawRC, _ := json.Marshal(rc)
		_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
			return txUpsertMap(tx, domain.TableRepos, rc.RepoID, map[string]string{
				"org_id":         rc.OrgID,
				"repo_full_name": rc.RepoFullName,
				"record_json":    string(rawRC),
			})
		})
	}
	sec := map[string]string{
		"ssh_key_id":      kid,
		"ssh_private_key": privPEM,
		"ssh_public_key":  pubLine,
		"ssh_known_host":  strings.TrimSpace(sshKnownHostLine),
	}
	if err := s.Vault.PutTenantSecret(org.OrgID, org.OrgID, rc.TokenVaultPath, sec); err != nil {
		return domain.ScopedSSHDeployKeyRotationReport{}, err
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "repository", rc.RepoID, "repo_ssh_deploy_key.init", "allow", "minted SSH Ed25519 deploy key "+kid)
	return domain.ScopedSSHDeployKeyRotationReport{
		OrgID:                     org.OrgID,
		RepoID:                    rc.RepoID,
		ActiveKeyID:               kid,
		ActivePublicKeyAuthorized: pubLine,
		ActiveFingerprintSHA256:   fpHex,
		OverlapActive:             false,
		Verdict:                   "SCOPED_SSH_DEPLOY_KEY_INITIALIZED",
		UpdatedAt:                 time.Now().UTC(),
	}, nil
}

// BeginScopedSSHDeployKeyOverlap mints a fresh Ed25519 SSH deploy key while retaining the superseded
// private key in Vault during overlap grace so zero-downtime Git fetches succeed before and during remote rotation.
func (s *Service) BeginScopedSSHDeployKeyOverlap(ctx context.Context, actor *domain.User, orgID, repoID, newKeyID string, overlapSeconds int) (domain.ScopedSSHDeployKeyRotationReport, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleAdmin, "repo_ssh_deploy_key.rotate_begin")
	if err != nil {
		return domain.ScopedSSHDeployKeyRotationReport{}, err
	}
	rc, err := getScopedByID[domain.RepositoryConnection](ctx, s.Core.DB, domain.TableRepos, strings.TrimSpace(repoID), org.OrgID)
	if err != nil {
		return domain.ScopedSSHDeployKeyRotationReport{}, ErrNotFound
	}
	curSec, err := s.Vault.GetTenantSecret(org.OrgID, org.OrgID, rc.TokenVaultPath)
	if err != nil || strings.TrimSpace(curSec["ssh_private_key"]) == "" {
		return domain.ScopedSSHDeployKeyRotationReport{}, fmt.Errorf("%w: active SSH deploy key not initialized", ErrNotFound)
	}
	nkid := strings.TrimSpace(newKeyID)
	if nkid == "" || nkid == curSec["ssh_key_id"] {
		nkid = curSec["ssh_key_id"] + "-next"
	}
	if overlapSeconds <= 0 {
		overlapSeconds = 600
	}
	privPEM, pubLine, fpHex, err := generateScopedSSHEd25519Keypair("rawxforge:" + rc.RepoID + ":" + nkid)
	if err != nil {
		return domain.ScopedSSHDeployKeyRotationReport{}, err
	}
	expAt := time.Now().UTC().Add(time.Duration(overlapSeconds) * time.Second).Format(time.RFC3339Nano)
	nextSec := map[string]string{
		"ssh_key_id":               nkid,
		"ssh_private_key":          privPEM,
		"ssh_public_key":           pubLine,
		"previous_ssh_key_id":      curSec["ssh_key_id"],
		"previous_ssh_private_key": curSec["ssh_private_key"],
		"previous_ssh_public_key":  curSec["ssh_public_key"],
		"ssh_known_host":           curSec["ssh_known_host"],
		"overlap_expires_at":       expAt,
	}
	if err := s.Vault.PutTenantSecret(org.OrgID, org.OrgID, rc.TokenVaultPath, nextSec); err != nil {
		return domain.ScopedSSHDeployKeyRotationReport{}, err
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "repository", rc.RepoID, "repo_ssh_deploy_key.rotate_begin", "allow",
		fmt.Sprintf("overlap active=%s previous=%s", nkid, curSec["ssh_key_id"]))
	return domain.ScopedSSHDeployKeyRotationReport{
		OrgID:                     org.OrgID,
		RepoID:                    rc.RepoID,
		ActiveKeyID:               nkid,
		ActivePublicKeyAuthorized: pubLine,
		ActiveFingerprintSHA256:   fpHex,
		PreviousKeyID:             curSec["ssh_key_id"],
		PreviousPublicKey:         curSec["ssh_public_key"],
		OverlapActive:             true,
		PreviousKeyRetired:        false,
		Verdict:                   "SCOPED_SSH_DEPLOY_KEY_OVERLAP_ACTIVE",
		UpdatedAt:                 time.Now().UTC(),
	}, nil
}

// FinalizeScopedSSHDeployKeyRotation scrubs the superseded SSH private key from Vault fail-closed
// and archives its PEM only in retired_ssh_private_key_for_probe for negative revocation testing.
func (s *Service) FinalizeScopedSSHDeployKeyRotation(ctx context.Context, actor *domain.User, orgID, repoID string) (domain.ScopedSSHDeployKeyRotationReport, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleAdmin, "repo_ssh_deploy_key.rotate_finalize")
	if err != nil {
		return domain.ScopedSSHDeployKeyRotationReport{}, err
	}
	rc, err := getScopedByID[domain.RepositoryConnection](ctx, s.Core.DB, domain.TableRepos, strings.TrimSpace(repoID), org.OrgID)
	if err != nil {
		return domain.ScopedSSHDeployKeyRotationReport{}, ErrNotFound
	}
	curSec, err := s.Vault.GetTenantSecret(org.OrgID, org.OrgID, rc.TokenVaultPath)
	if err != nil || strings.TrimSpace(curSec["ssh_private_key"]) == "" {
		return domain.ScopedSSHDeployKeyRotationReport{}, fmt.Errorf("%w: active SSH deploy key not initialized", ErrNotFound)
	}
	retiredID := curSec["previous_ssh_key_id"]
	retiredPriv := curSec["previous_ssh_private_key"]
	nextSec := map[string]string{
		"ssh_key_id":      curSec["ssh_key_id"],
		"ssh_private_key": curSec["ssh_private_key"],
		"ssh_public_key":  curSec["ssh_public_key"],
		"ssh_known_host":  curSec["ssh_known_host"],
	}
	if retiredPriv != "" {
		nextSec["retired_ssh_key_id"] = retiredID
		nextSec["retired_ssh_private_key_for_probe"] = retiredPriv
	}
	if err := s.Vault.PutTenantSecret(org.OrgID, org.OrgID, rc.TokenVaultPath, nextSec); err != nil {
		return domain.ScopedSSHDeployKeyRotationReport{}, err
	}
	sum := sha256.Sum256([]byte(curSec["ssh_public_key"]))
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "repository", rc.RepoID, "repo_ssh_deploy_key.rotate_finalize", "allow",
		fmt.Sprintf("retired previous SSH deploy key %s; active=%s", retiredID, curSec["ssh_key_id"]))
	return domain.ScopedSSHDeployKeyRotationReport{
		OrgID:                     org.OrgID,
		RepoID:                    rc.RepoID,
		ActiveKeyID:               curSec["ssh_key_id"],
		ActivePublicKeyAuthorized: curSec["ssh_public_key"],
		ActiveFingerprintSHA256:   hex.EncodeToString(sum[:]),
		OverlapActive:             false,
		PreviousKeyRetired:        true,
		Verdict:                   "SCOPED_SSH_PREVIOUS_KEY_RETIRED",
		UpdatedAt:                 time.Now().UTC(),
	}, nil
}

// ProbeRepoSSHDeployKeyCheckout exercises isolated git clone/fetch over ssh:// using either
// "active" (through checkoutRepoWithCredentialOverlap) or "retired" (to verify remote SSH rejection).
func (s *Service) ProbeRepoSSHDeployKeyCheckout(ctx context.Context, actor *domain.User, orgID, repoID, mode string) (vcs.CheckoutResult, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleOperator, "repo_ssh_deploy_key.probe")
	if err != nil {
		return vcs.CheckoutResult{}, err
	}
	rc, err := getScopedByID[domain.RepositoryConnection](ctx, s.Core.DB, domain.TableRepos, strings.TrimSpace(repoID), org.OrgID)
	if err != nil {
		return vcs.CheckoutResult{}, ErrNotFound
	}
	tmpDest, err := os.MkdirTemp("", "rf-ssh-probe-*")
	if err != nil {
		return vcs.CheckoutResult{}, err
	}
	defer func() { _ = os.RemoveAll(tmpDest) }()

	if strings.EqualFold(strings.TrimSpace(mode), "retired") {
		sec, sErr := s.Vault.GetTenantSecret(org.OrgID, org.OrgID, rc.TokenVaultPath)
		if sErr != nil || strings.TrimSpace(sec["retired_ssh_private_key_for_probe"]) == "" {
			return vcs.CheckoutResult{}, fmt.Errorf("%w: no retired SSH deploy key recorded", ErrNotFound)
		}
		res, cErr := vcs.CheckoutFixedRevision(ctx, vcs.CheckoutInput{
			CloneURL:         rc.CloneURL,
			Branch:           rc.DefaultBranch,
			SSHPrivateKeyPEM: sec["retired_ssh_private_key_for_probe"],
			SSHKnownHostLine: sec["ssh_known_host"],
			DestDir:          filepath.Join(tmpDest, "work"),
			URLPolicy:        vcs.URLPolicy{AllowLocalFixtures: s.AllowLocalFixtures},
		})
		if cErr != nil {
			return vcs.CheckoutResult{}, fmt.Errorf("%w: %v", ErrUnauthenticated, cErr)
		}
		return res, nil
	}
	return s.checkoutRepoWithCredentialOverlap(ctx, org.OrgID, rc, rc.DefaultBranch, "", filepath.Join(tmpDest, "work"))
}
