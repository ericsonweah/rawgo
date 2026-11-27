package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/primitives/raft"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

var ErrQuorumUnavailable = errors.New("raft quorum unreachable")

func (s *Service) closeAllRaftQuorums() {
	s.raftMu.Lock()
	defer s.raftMu.Unlock()
	for id, q := range s.raftQuorums {
		if q != nil {
			_ = q.Close()
		}
		delete(s.raftQuorums, id)
	}
}

// ============================================================================
// Pillar 1: Raft Consensus Multi-Node Control-Plane HA & Leader Election
// ============================================================================

// ConfigureRaftClusterInput configures an organization's multi-node Raft HA consensus group.
type ConfigureRaftClusterInput struct {
	OrgID          string   `json:"org_id"`
	Name           string   `json:"name"`
	VoterSpecsCSV  string   `json:"voter_specs_csv"` // e.g. "cp-iad-1=us-east,cp-ewr-2=us-northeast,cp-sfo-3=us-west"
	ExplicitVoters []string `json:"explicit_voters,omitempty"`
}

// RaftClusterActionInput executes an election, failover, partition simulation, fenced op, or snapshot compaction.
type RaftClusterActionInput struct {
	Action       string `json:"action"` // "elect_leader", "isolate_peer", "reconnect_peer", "propose_fenced_op", "compact_snapshot"
	TargetNodeID string `json:"target_node_id,omitempty"`
	Resource     string `json:"resource,omitempty"`
	Summary      string `json:"summary,omitempty"`
}

func parseRaftVoterSpecs(csv string, explicit []string) ([]string, map[string]string) {
	regions := make(map[string]string)
	var ids []string
	add := func(raw string) {
		for _, tok := range strings.Split(raw, ",") {
			tok = strings.TrimSpace(tok)
			if tok == "" {
				continue
			}
			id, reg, hasReg := strings.Cut(tok, "=")
			id = strings.TrimSpace(id)
			reg = strings.TrimSpace(reg)
			if id == "" {
				continue
			}
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
			if hasReg && reg != "" {
				regions[id] = reg
			} else if regions[id] == "" {
				regions[id] = "iad1"
			}
		}
	}
	if strings.TrimSpace(csv) != "" {
		add(csv)
	}
	for _, e := range explicit {
		add(e)
	}
	if len(ids) < 3 {
		ids = []string{"cp-iad-1", "cp-ewr-2", "cp-sfo-3"}
		regions = map[string]string{
			"cp-iad-1": "us-east",
			"cp-ewr-2": "us-northeast",
			"cp-sfo-3": "us-west",
		}
	}
	sort.Strings(ids)
	return ids, regions
}

func (s *Service) ensureRaftCoordinator(ctx context.Context, rec domain.RaftQuorumClusterRecord) (*raft.ControlPlaneQuorumCoordinator, error) {
	s.raftMu.Lock()
	defer s.raftMu.Unlock()
	if s.raftQuorums == nil {
		s.raftQuorums = make(map[string]*raft.ControlPlaneQuorumCoordinator)
	}
	if existing := s.raftQuorums[rec.OrgID]; existing != nil {
		return existing, nil
	}
	walDir := filepath.Join(s.DataDir, "raft-quorum", rec.OrgID)
	coord, err := raft.OpenControlPlaneQuorumCoordinator(rec.ClusterID, walDir, rec.VoterIDs, rec.PeerRegions)
	if err != nil {
		return nil, err
	}
	for _, iso := range rec.IsolatedPeers {
		_, _ = coord.SetPeerIsolation(ctx, iso, true, true)
	}
	s.raftQuorums[rec.OrgID] = coord
	return coord, nil
}

func applyRaftSummaryToRecord(rec *domain.RaftQuorumClusterRecord, sum raft.QuorumClusterSummary) {
	rec.LeaderID = sum.LeaderID
	rec.Term = sum.Term
	rec.QuorumSize = sum.QuorumSize
	rec.HealthyVoters = sum.HealthyVoters
	rec.QuorumHealthy = sum.QuorumHealthy
	rec.CommitIndex = sum.CommitIndex
	rec.LastApplied = sum.LastApplied
	rec.SnapshotIndex = sum.SnapshotIndex
	rec.MaxFencingToken = sum.MaxFencingToken
	rec.LinearizableReadOK = sum.LinearizableReadOK
	var isolated []string
	peers := make([]domain.RaftPeerNodeItem, 0, len(sum.Peers))
	for _, p := range sum.Peers {
		if p.Isolated {
			isolated = append(isolated, p.NodeID)
		}
		peers = append(peers, domain.RaftPeerNodeItem{
			NodeID:        p.NodeID,
			Region:        defaultStr(p.Region, "global"),
			Role:          string(p.Role),
			Term:          p.Term,
			CommitIndex:   p.CommitIndex,
			LastApplied:   p.LastApplied,
			SnapshotIndex: p.SnapshotIndex,
			HasValidLease: p.HasValidLease,
			Isolated:      p.Isolated,
			Healthy:       p.Healthy,
		})
	}
	rec.IsolatedPeers = isolated
	rec.Peers = peers
}

// BootstrapOrUpdateRaftCluster initializes or reconfigures the multi-node Raft HA quorum for an organization.
func (s *Service) BootstrapOrUpdateRaftCluster(
	ctx context.Context,
	actor *domain.User,
	in ConfigureRaftClusterInput,
) (domain.RaftQuorumClusterRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleAdmin, "raft_cluster.configure")
	if err != nil {
		return domain.RaftQuorumClusterRecord{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.RaftQuorumClusterRecord{}, err
	}

	voterIDs, peerRegions := parseRaftVoterSpecs(in.VoterSpecsCSV, in.ExplicitVoters)
	// Reset any existing coordinator for org so voter set updates cleanly
	s.raftMu.Lock()
	if prev := s.raftQuorums[org.OrgID]; prev != nil {
		_ = prev.Close()
		delete(s.raftQuorums, org.OrgID)
	}
	s.raftMu.Unlock()

	rec := domain.RaftQuorumClusterRecord{
		ClusterID:   "raft_" + org.OrgID,
		OrgID:       org.OrgID,
		Name:        defaultStr(strings.TrimSpace(in.Name), org.Name+" HA Quorum"),
		VoterIDs:    voterIDs,
		PeerRegions: peerRegions,
		UpdatedBy:   actor.Email,
		UpdatedAt:   time.Now().UTC(),
	}
	coord, err := s.ensureRaftCoordinator(ctx, rec)
	if err != nil {
		return domain.RaftQuorumClusterRecord{}, err
	}
	sum := coord.Summary(ctx)
	applyRaftSummaryToRecord(&rec, sum)

	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableRaftClusters, org.OrgID, map[string]string{
		"org_id":      org.OrgID,
		"record_json": string(raw),
	}); err != nil {
		return domain.RaftQuorumClusterRecord{}, err
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "raft_cluster", rec.ClusterID, "raft_cluster.configure", "allow",
		fmt.Sprintf("configured %d-voter Raft HA quorum (leader=%s term=%d)", len(rec.VoterIDs), rec.LeaderID, rec.Term))
	s.DispatchAlertWebhooks(ctx, org.OrgID, "raft.leader_elected", map[string]any{
		"cluster_id": rec.ClusterID,
		"leader_id":  rec.LeaderID,
		"term":       rec.Term,
		"voters":     len(rec.VoterIDs),
	})
	return rec, nil
}

// ExecuteRaftClusterAction performs leader election/transfer, peer partition/heal, fenced state proposal, or snapshot compaction.
func (s *Service) ExecuteRaftClusterAction(
	ctx context.Context,
	actor *domain.User,
	orgID string,
	in RaftClusterActionInput,
) (domain.RaftQuorumClusterRecord, uint64, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "raft_cluster.action")
	if err != nil {
		return domain.RaftQuorumClusterRecord{}, 0, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.RaftQuorumClusterRecord{}, 0, err
	}

	rec, err := getScopedByID[domain.RaftQuorumClusterRecord](ctx, s.Core.DB, domain.TableRaftClusters, org.OrgID, org.OrgID)
	if err != nil {
		rec, err = s.BootstrapOrUpdateRaftCluster(ctx, actor, ConfigureRaftClusterInput{OrgID: org.OrgID})
		if err != nil {
			return domain.RaftQuorumClusterRecord{}, 0, err
		}
	}
	coord, err := s.ensureRaftCoordinator(ctx, rec)
	if err != nil {
		return domain.RaftQuorumClusterRecord{}, 0, err
	}

	prevLeader := rec.LeaderID
	var (
		sum          raft.QuorumClusterSummary
		fencingToken uint64
		actErr       error
	)
	action := strings.ToLower(strings.TrimSpace(in.Action))
	switch action {
	case "elect_leader", "transfer_leader":
		sum, actErr = coord.ElectOrTransferLeader(ctx, in.TargetNodeID)
	case "isolate_peer":
		sum, actErr = coord.SetPeerIsolation(ctx, in.TargetNodeID, true, true)
	case "reconnect_peer":
		sum, actErr = coord.SetPeerIsolation(ctx, in.TargetNodeID, false, false)
	case "propose_fenced_op":
		fencingToken, _, sum, actErr = coord.ProposeFencedOperation(ctx, defaultStr(in.Resource, "control_plane:cutover"), defaultStr(in.Summary, "fenced HA quorum proposal"))
	case "compact_snapshot":
		sum, actErr = coord.CompactSnapshot(ctx)
	default:
		return domain.RaftQuorumClusterRecord{}, 0, fmt.Errorf("%w: unsupported raft action %q", ErrInvalidInput, in.Action)
	}

	applyRaftSummaryToRecord(&rec, sum)
	rec.UpdatedBy = actor.Email
	rec.UpdatedAt = time.Now().UTC()
	raw, _ := json.Marshal(rec)
	_ = upsertRow(ctx, s.Core.DB, domain.TableRaftClusters, org.OrgID, map[string]string{
		"org_id":      org.OrgID,
		"record_json": string(raw),
	})

	if actErr != nil {
		if errors.Is(actErr, raft.ErrQuorumUnreachable) {
			return rec, 0, fmt.Errorf("%w: %v", ErrQuorumUnavailable, actErr)
		}
		return rec, 0, fmt.Errorf("%w: %v", ErrInvalidInput, actErr)
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "raft_cluster", rec.ClusterID, "raft_cluster."+action, "allow",
		fmt.Sprintf("action=%s target=%s leader=%s term=%d fence=%d", action, in.TargetNodeID, rec.LeaderID, rec.Term, fencingToken))

	if rec.LeaderID != "" && rec.LeaderID != prevLeader {
		s.DispatchAlertWebhooks(ctx, org.OrgID, "raft.leader_elected", map[string]any{
			"cluster_id":     rec.ClusterID,
			"previous_leader": prevLeader,
			"leader_id":      rec.LeaderID,
			"term":           rec.Term,
		})
	}
	return rec, fencingToken, nil
}

// ListOrgRaftClusters returns the live Raft HA consensus cluster state for orgID.
func (s *Service) ListOrgRaftClusters(ctx context.Context, orgID string) []domain.RaftQuorumClusterRecord {
	items := queryByOrg[domain.RaftQuorumClusterRecord](ctx, s.Core.DB, domain.TableRaftClusters, orgID)
	for i := range items {
		if coord, err := s.ensureRaftCoordinator(ctx, items[i]); err == nil {
			applyRaftSummaryToRecord(&items[i], coord.Summary(ctx))
		}
	}
	return items
}

// ============================================================================
// Pillar 2: Deterministic Chaos Fault-Injection & Latency GameDays
// ============================================================================

// StartChaosGameDayInput configures a bounded Chaos GameDay experiment for an Environment.
type StartChaosGameDayInput struct {
	OrgID             string  `json:"org_id"`
	EnvID             string  `json:"env_id"`
	Name              string  `json:"name"`
	Seed              uint64  `json:"seed"`
	FaultType         string  `json:"fault_type"` // "latency", "http_status", "packet_loss"
	RoutePattern      string  `json:"route_pattern,omitempty"`
	Probability       float64 `json:"probability"`
	LatencyMS         int64   `json:"latency_ms,omitempty"`
	JitterMS          int64   `json:"jitter_ms,omitempty"`
	HTTPStatus        int     `json:"http_status,omitempty"`
	DurationSeconds   int     `json:"duration_seconds"`
	MaxInjectedFaults int64   `json:"max_injected_faults"`
}

// StartEnvChaosGameDay launches a bounded, auto-expiring deterministic Chaos GameDay on customer hosts.
func (s *Service) StartEnvChaosGameDay(
	ctx context.Context,
	actor *domain.User,
	in StartChaosGameDayInput,
) (domain.ChaosGameDayRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleOperator, "chaos_gameday.start")
	if err != nil {
		return domain.ChaosGameDayRecord{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.ChaosGameDayRecord{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(in.EnvID), org.OrgID)
	if err != nil {
		return domain.ChaosGameDayRecord{}, ErrNotFound
	}

	ft := strings.ToLower(strings.TrimSpace(in.FaultType))
	if ft != "http_status" && ft != "packet_loss" && ft != "partition" && ft != "clock_skew" {
		ft = "latency"
	}
	prob := in.Probability
	if prob <= 0 || prob > 1.0 {
		prob = 0.5
	}
	durSec := in.DurationSeconds
	if durSec <= 0 {
		durSec = 300
	} else if durSec > 3600 {
		durSec = 3600
	}
	maxFaults := in.MaxInjectedFaults
	if maxFaults <= 0 {
		maxFaults = 25
	}
	seed := in.Seed
	if seed == 0 {
		seed = uint64(time.Now().UnixNano() & 0x7FFFFFFFFFFFFFFF)
	}
	statusHTTP := in.HTTPStatus
	if ft == "http_status" && (statusHTTP < 400 || statusHTTP > 599) {
		statusHTTP = 503
	}
	latMS := in.LatencyMS
	if ft == "latency" && latMS <= 0 {
		latMS = 85
	}

	now := time.Now().UTC()
	gdID := genID("gd")
	name := defaultStr(strings.TrimSpace(in.Name), fmt.Sprintf("%s %s resilience drill", env.Name, ft))
	domains := s.collectShadowEnvDomains(ctx, org.OrgID, env)
	opKey := genID("chaosop")

	for _, srvID := range env.EffectiveServerIDs() {
		srv, sErr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, srvID, org.OrgID)
		if sErr != nil || srv.State != domain.ServerOnline {
			continue
		}
		rpcCli, dErr := s.dialServerAgent(ctx, org.OrgID, srv)
		if dErr != nil {
			return domain.ChaosGameDayRecord{}, dErr
		}
		var resp agent.ConfigureChaosGameDayResp
		cErr := invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "ConfigureChaosGameDay", agent.ConfigureChaosGameDayReq{
			EnvID:             env.EnvID,
			Domains:           domains,
			GameDayID:         gdID,
			Name:              name,
			Enabled:           true,
			Seed:              seed,
			FaultType:         ft,
			RoutePattern:      strings.TrimSpace(in.RoutePattern),
			Probability:       prob,
			LatencyMS:         latMS,
			JitterMS:          max(int64(0), in.JitterMS),
			HTTPStatus:        statusHTTP,
			DurationSeconds:   durSec,
			MaxInjectedFaults: maxFaults,
		}, &resp, rpc.CallOptions{
			Version:        agent.AgentContractV2,
			Idempotent:     true,
			IdempotencyKey: fmt.Sprintf("chaos:%s:%s", env.EnvID, opKey),
		})
		_ = rpcCli.Close()
		if cErr != nil {
			return domain.ChaosGameDayRecord{}, cErr
		}
	}

	rec := domain.ChaosGameDayRecord{
		GameDayID:         gdID,
		OrgID:             org.OrgID,
		EnvID:             env.EnvID,
		Name:              name,
		Status:            "active",
		Seed:              seed,
		FaultType:         ft,
		RoutePattern:      strings.TrimSpace(in.RoutePattern),
		Probability:       prob,
		LatencyMS:         latMS,
		JitterMS:          max(int64(0), in.JitterMS),
		HTTPStatus:        statusHTTP,
		DurationSeconds:   durSec,
		MaxInjectedFaults: maxFaults,
		StartedBy:         actor.Email,
		StartedAt:         now,
		ExpiresAt:         now.Add(time.Duration(durSec) * time.Second),
		UpdatedAt:         now,
	}
	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableChaosGameDays, rec.GameDayID, map[string]string{
		"org_id":      rec.OrgID,
		"env_id":      rec.EnvID,
		"record_json": string(raw),
	}); err != nil {
		return domain.ChaosGameDayRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "chaos_gameday", rec.GameDayID, "chaos_gameday.start", "allow",
		fmt.Sprintf("started Chaos GameDay %q (%s prob=%.2f max_faults=%d seed=%d)", rec.Name, rec.FaultType, rec.Probability, rec.MaxInjectedFaults, rec.Seed))
	s.DispatchAlertWebhooks(ctx, org.OrgID, "chaos.gameday_started", map[string]any{
		"gameday_id":          rec.GameDayID,
		"env_id":              rec.EnvID,
		"fault_type":          rec.FaultType,
		"seed":                rec.Seed,
		"max_injected_faults": rec.MaxInjectedFaults,
	})
	return rec, nil
}

// AbortEnvChaosGameDay triggers an immediate kill-switch stopping fault injection across all hosts serving the environment.
func (s *Service) AbortEnvChaosGameDay(
	ctx context.Context,
	actor *domain.User,
	orgID, gameDayID string,
) (domain.ChaosGameDayRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "chaos_gameday.abort")
	if err != nil {
		return domain.ChaosGameDayRecord{}, err
	}
	rec, err := getScopedByID[domain.ChaosGameDayRecord](ctx, s.Core.DB, domain.TableChaosGameDays, strings.TrimSpace(gameDayID), org.OrgID)
	if err != nil {
		return domain.ChaosGameDayRecord{}, ErrNotFound
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, rec.EnvID, org.OrgID)
	if err == nil {
		domains := s.collectShadowEnvDomains(ctx, org.OrgID, env)
		opKey := genID("chaosabort")
		for _, srvID := range env.EffectiveServerIDs() {
			srv, sErr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, srvID, org.OrgID)
			if sErr != nil || srv.State != domain.ServerOnline {
				continue
			}
			rpcCli, dErr := s.dialServerAgent(ctx, org.OrgID, srv)
			if dErr != nil {
				continue
			}
			var resp agent.ConfigureChaosGameDayResp
			_ = invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "ConfigureChaosGameDay", agent.ConfigureChaosGameDayReq{
				EnvID:   env.EnvID,
				Domains: domains,
				Enabled: false,
			}, &resp, rpc.CallOptions{
				Version:        agent.AgentContractV2,
				Idempotent:     true,
				IdempotencyKey: fmt.Sprintf("chaos-abort:%s:%s", env.EnvID, opKey),
			})
			_ = rpcCli.Close()
		}
	}

	rec.Status = "aborted"
	rec.UpdatedAt = time.Now().UTC()
	raw, _ := json.Marshal(rec)
	_ = upsertRow(ctx, s.Core.DB, domain.TableChaosGameDays, rec.GameDayID, map[string]string{
		"org_id":      rec.OrgID,
		"env_id":      rec.EnvID,
		"record_json": string(raw),
	})

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "chaos_gameday", rec.GameDayID, "chaos_gameday.abort", "allow",
		fmt.Sprintf("aborted Chaos GameDay %q", rec.Name))
	s.DispatchAlertWebhooks(ctx, org.OrgID, "chaos.gameday_aborted", map[string]any{
		"gameday_id": rec.GameDayID,
		"env_id":     rec.EnvID,
		"status":     rec.Status,
	})
	return rec, nil
}

// ListOrgChaosGameDays lists Chaos GameDay experiments enriched with live host counters and safety-stop telemetry.
func (s *Service) ListOrgChaosGameDays(ctx context.Context, orgID string) []domain.ChaosGameDayRecord {
	items := queryByOrg[domain.ChaosGameDayRecord](ctx, s.Core.DB, domain.TableChaosGameDays, orgID)
	sort.Slice(items, func(i, j int) bool { return items[i].StartedAt.After(items[j].StartedAt) })
	for i := range items {
		rec := &items[i]
		env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, rec.EnvID, orgID)
		if err != nil {
			continue
		}
		domains := s.collectShadowEnvDomains(ctx, orgID, env)
		var totReq, inj, lat, errF int64
		var safetyStop bool
		var evs []domain.ChaosFaultEventItem
		matchedHost := false

		for _, srvID := range env.EffectiveServerIDs() {
			srv, sErr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, srvID, orgID)
			if sErr != nil || srv.State != domain.ServerOnline {
				continue
			}
			rpcCli, dErr := s.dialServerAgent(ctx, orgID, srv)
			if dErr != nil {
				continue
			}
			var mResp agent.GetChaosGameDayMetricsResp
			cErr := invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "GetChaosGameDayMetrics", agent.GetChaosGameDayMetricsReq{
				EnvID:   env.EnvID,
				Domains: domains,
			}, &mResp, rpc.CallOptions{Version: agent.AgentContractV2})
			_ = rpcCli.Close()
			if cErr == nil && mResp.Metrics.GameDayID == rec.GameDayID {
				matchedHost = true
				totReq += mResp.Metrics.TotalRequests
				inj += mResp.Metrics.InjectedFaults
				lat += mResp.Metrics.LatencyFaults
				errF += mResp.Metrics.ErrorFaults
				if mResp.Metrics.AutoAbortedSafety {
					safetyStop = true
				}
				for _, e := range mResp.Metrics.RecentEvents {
					if len(evs) < 12 {
						evs = append(evs, domain.ChaosFaultEventItem{
							Sequence:   e.Sequence,
							FaultType:  string(e.FaultType),
							Route:      e.Route,
							DelayMS:    e.DelayMs,
							Reason:     e.Reason,
							OccurredAt: e.OccurredAt,
						})
					}
				}
			}
		}
		if matchedHost {
			rec.TotalRequests = totReq
			rec.InjectedFaults = inj
			rec.LatencyFaults = lat
			rec.ErrorFaults = errF
			rec.AutoAbortedSafety = safetyStop
			rec.RecentEvents = evs
			if rec.Status == "active" {
				if safetyStop {
					rec.Status = "safety_stopped"
				} else if time.Now().UTC().After(rec.ExpiresAt) {
					rec.Status = "completed"
				}
			}
			raw, _ := json.Marshal(*rec)
			_ = upsertRow(ctx, s.Core.DB, domain.TableChaosGameDays, rec.GameDayID, map[string]string{
				"org_id":      rec.OrgID,
				"env_id":      rec.EnvID,
				"record_json": string(raw),
			})
		}
	}
	if len(items) > 12 {
		items = items[:12]
	}
	return items
}

// ============================================================================
// Pillar 3: Zero-Trust Outbound Egress Firewall & DNS Allowlisting
// ============================================================================

// ConfigureEgressFirewallInput configures Zero-Trust Outbound Egress & DNS Allowlisting for an Environment.
type ConfigureEgressFirewallInput struct {
	OrgID                string   `json:"org_id"`
	EnvID                string   `json:"env_id"`
	Enabled              bool     `json:"enabled"`
	Mode                 string   `json:"mode"` // "enforce" or "audit_only"
	AllowedDomains       []string `json:"allowed_domains,omitempty"`
	AllowedPortsCSV      string   `json:"allowed_ports_csv,omitempty"`
	AllowedPorts         []int    `json:"allowed_ports,omitempty"`
	AllowedCIDRs         []string `json:"allowed_cidrs,omitempty"`
	DeniedCIDRs          []string `json:"denied_cidrs,omitempty"`
	BlockPrivateMetadata bool     `json:"block_private_metadata"`
}

func parseAllowedPorts(csv string, explicit []int) []int {
	var out []int
	for _, p := range explicit {
		if p >= 1 && p <= 65535 && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	for _, tok := range strings.Split(csv, ",") {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		if p, err := strconv.Atoi(tok); err == nil && p >= 1 && p <= 65535 && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		out = []int{80, 443}
	}
	sort.Ints(out)
	return out
}

// ConfigureEnvEgressFirewall pushes Zero-Trust outbound DNS & CIDR egress rules onto customer hosts.
func (s *Service) ConfigureEnvEgressFirewall(
	ctx context.Context,
	actor *domain.User,
	in ConfigureEgressFirewallInput,
) (domain.EgressFirewallPolicyRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleOperator, "egress_firewall.configure")
	if err != nil {
		return domain.EgressFirewallPolicyRecord{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.EgressFirewallPolicyRecord{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(in.EnvID), org.OrgID)
	if err != nil {
		return domain.EgressFirewallPolicyRecord{}, ErrNotFound
	}

	mode := strings.ToLower(strings.TrimSpace(in.Mode))
	if mode != "audit_only" {
		mode = "enforce"
	}
	ports := parseAllowedPorts(in.AllowedPortsCSV, in.AllowedPorts)
	var cleanDoms []string
	for _, raw := range in.AllowedDomains {
		for _, tok := range strings.Split(raw, ",") {
			d := strings.ToLower(strings.TrimSpace(tok))
			if d != "" && !slices.Contains(cleanDoms, d) {
				cleanDoms = append(cleanDoms, d)
			}
		}
	}
	var cleanAllowCIDR, cleanDenyCIDR []string
	for _, raw := range in.AllowedCIDRs {
		for _, tok := range strings.Split(raw, ",") {
			if c := strings.TrimSpace(tok); c != "" {
				cleanAllowCIDR = append(cleanAllowCIDR, c)
			}
		}
	}
	for _, raw := range in.DeniedCIDRs {
		for _, tok := range strings.Split(raw, ",") {
			if c := strings.TrimSpace(tok); c != "" {
				cleanDenyCIDR = append(cleanDenyCIDR, c)
			}
		}
	}

	opKey := genID("egressop")
	var agg domain.EgressFirewallPolicyRecord
	for _, srvID := range env.EffectiveServerIDs() {
		srv, sErr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, srvID, org.OrgID)
		if sErr != nil || srv.State != domain.ServerOnline {
			continue
		}
		rpcCli, dErr := s.dialServerAgent(ctx, org.OrgID, srv)
		if dErr != nil {
			return domain.EgressFirewallPolicyRecord{}, dErr
		}
		var resp agent.ConfigureEgressFirewallResp
		cErr := invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "ConfigureEgressFirewall", agent.ConfigureEgressFirewallReq{
			EnvID:                env.EnvID,
			Enabled:              in.Enabled,
			Mode:                 mode,
			AllowedDomains:       cleanDoms,
			AllowedPorts:         ports,
			AllowedCIDRs:         cleanAllowCIDR,
			DeniedCIDRs:          cleanDenyCIDR,
			BlockPrivateMetadata: in.BlockPrivateMetadata,
		}, &resp, rpc.CallOptions{
			Version:        agent.AgentContractV2,
			Idempotent:     true,
			IdempotencyKey: fmt.Sprintf("egress:%s:%s", env.EnvID, opKey),
		})
		_ = rpcCli.Close()
		if cErr != nil {
			return domain.EgressFirewallPolicyRecord{}, cErr
		}
		agg.EvaluatedCount += resp.Metrics.EvaluatedCount
		agg.AllowedCount += resp.Metrics.AllowedCount
		agg.BlockedCount += resp.Metrics.BlockedCount
		agg.AuditedCount += resp.Metrics.AuditedCount
		agg.MetadataBlockedCount += resp.Metrics.MetadataBlockedCount
	}

	rec := domain.EgressFirewallPolicyRecord{
		PolicyID:             "egr_" + env.EnvID,
		OrgID:                org.OrgID,
		EnvID:                env.EnvID,
		Enabled:              in.Enabled,
		Mode:                 mode,
		AllowedDomains:       cleanDoms,
		AllowedPorts:         ports,
		AllowedCIDRs:         cleanAllowCIDR,
		DeniedCIDRs:          cleanDenyCIDR,
		BlockPrivateMetadata: in.BlockPrivateMetadata,
		EvaluatedCount:       agg.EvaluatedCount,
		AllowedCount:         agg.AllowedCount,
		BlockedCount:         agg.BlockedCount,
		AuditedCount:         agg.AuditedCount,
		MetadataBlockedCount: agg.MetadataBlockedCount,
		UpdatedBy:            actor.Email,
		UpdatedAt:            time.Now().UTC(),
	}
	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableEgressPolicies, rec.EnvID, map[string]string{
		"env_id":      rec.EnvID,
		"org_id":      rec.OrgID,
		"record_json": string(raw),
	}); err != nil {
		return domain.EgressFirewallPolicyRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "environment", env.EnvID, "egress_firewall.configure", "allow",
		fmt.Sprintf("configured Zero-Trust egress firewall mode=%s domains=%v", rec.Mode, rec.AllowedDomains))
	return rec, nil
}

// VerifyEnvEgressDestination evaluates a live candidate outbound URL on HostAgent and dispatches signed
// security.egress_blocked webhooks when unauthorized or SSRF destinations are blocked.
func (s *Service) VerifyEnvEgressDestination(
	ctx context.Context,
	actor *domain.User,
	orgID, envID, targetURL string,
	resolveDNS bool,
) (domain.EgressAuditItem, domain.EgressFirewallPolicyRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "egress_firewall.verify")
	if err != nil {
		return domain.EgressAuditItem{}, domain.EgressFirewallPolicyRecord{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(envID), org.OrgID)
	if err != nil {
		return domain.EgressAuditItem{}, domain.EgressFirewallPolicyRecord{}, ErrNotFound
	}
	pol, err := getScopedByID[domain.EgressFirewallPolicyRecord](ctx, s.Core.DB, domain.TableEgressPolicies, env.EnvID, org.OrgID)
	if err != nil {
		return domain.EgressAuditItem{}, domain.EgressFirewallPolicyRecord{}, ErrNotFound
	}

	var outDec domain.EgressAuditItem
	evaluated := false
	for _, srvID := range env.EffectiveServerIDs() {
		srv, sErr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, srvID, org.OrgID)
		if sErr != nil || srv.State != domain.ServerOnline {
			continue
		}
		rpcCli, dErr := s.dialServerAgent(ctx, org.OrgID, srv)
		if dErr != nil {
			return domain.EgressAuditItem{}, pol, dErr
		}
		var vResp agent.VerifyEgressDestinationResp
		cErr := invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "VerifyEgressDestination", agent.VerifyEgressDestinationReq{
			EnvID:      env.EnvID,
			TargetURL:  strings.TrimSpace(targetURL),
			ResolveDNS: resolveDNS,
		}, &vResp, rpc.CallOptions{Version: agent.AgentContractV2})
		_ = rpcCli.Close()
		if cErr != nil {
			return domain.EgressAuditItem{}, pol, cErr
		}
		evaluated = true
		outDec = domain.EgressAuditItem{
			Allowed:     vResp.Decision.Allowed,
			Action:      vResp.Decision.Action,
			TargetURL:   vResp.Decision.TargetURL,
			Host:        vResp.Decision.Host,
			Port:        vResp.Decision.Port,
			ResolvedIPs: vResp.Decision.ResolvedIPs,
			MatchedRule: vResp.Decision.MatchedRule,
			Reason:      vResp.Decision.Reason,
			EvaluatedAt: vResp.Decision.EvaluatedAt,
		}
		break
	}
	if !evaluated {
		return domain.EgressAuditItem{}, pol, fmt.Errorf("%w: no online host available to evaluate egress target", ErrInvalidInput)
	}

	refreshed := s.ListOrgEgressPolicies(ctx, org.OrgID)
	for _, item := range refreshed {
		if item.EnvID == env.EnvID {
			pol = item
			break
		}
	}

	if !outDec.Allowed {
		s.DispatchAlertWebhooks(ctx, org.OrgID, "security.egress_blocked", map[string]any{
			"env_id":       env.EnvID,
			"target_url":   outDec.TargetURL,
			"host":         outDec.Host,
			"port":         outDec.Port,
			"matched_rule": outDec.MatchedRule,
			"reason":       outDec.Reason,
		})
	}
	return outDec, pol, nil
}

// ListOrgEgressPolicies returns outbound egress policies enriched with live HostAgent telemetry and forensic verdicts.
func (s *Service) ListOrgEgressPolicies(ctx context.Context, orgID string) []domain.EgressFirewallPolicyRecord {
	items := queryByOrg[domain.EgressFirewallPolicyRecord](ctx, s.Core.DB, domain.TableEgressPolicies, orgID)
	sort.Slice(items, func(i, j int) bool { return items[i].UpdatedAt.After(items[j].UpdatedAt) })
	for i := range items {
		rec := &items[i]
		env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, rec.EnvID, orgID)
		if err != nil {
			continue
		}
		var evalCnt, allowCnt, blkCnt, audCnt, metaCnt int64
		var evs []domain.EgressAuditItem
		polled := false
		for _, srvID := range env.EffectiveServerIDs() {
			srv, sErr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, srvID, orgID)
			if sErr != nil || srv.State != domain.ServerOnline {
				continue
			}
			rpcCli, dErr := s.dialServerAgent(ctx, orgID, srv)
			if dErr != nil {
				continue
			}
			var mResp agent.GetEgressFirewallMetricsResp
			cErr := invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "GetEgressFirewallMetrics", agent.GetEgressFirewallMetricsReq{
				EnvID: env.EnvID,
			}, &mResp, rpc.CallOptions{Version: agent.AgentContractV2})
			_ = rpcCli.Close()
			if cErr == nil {
				polled = true
				evalCnt += mResp.Metrics.EvaluatedCount
				allowCnt += mResp.Metrics.AllowedCount
				blkCnt += mResp.Metrics.BlockedCount
				audCnt += mResp.Metrics.AuditedCount
				metaCnt += mResp.Metrics.MetadataBlockedCount
				for _, d := range mResp.Metrics.RecentEvents {
					if len(evs) < 12 {
						evs = append(evs, domain.EgressAuditItem{
							Allowed:     d.Allowed,
							Action:      d.Action,
							TargetURL:   d.TargetURL,
							Host:        d.Host,
							Port:        d.Port,
							ResolvedIPs: d.ResolvedIPs,
							MatchedRule: d.MatchedRule,
							Reason:      d.Reason,
							EvaluatedAt: d.EvaluatedAt,
						})
					}
				}
			}
		}
		if polled {
			rec.EvaluatedCount = evalCnt
			rec.AllowedCount = allowCnt
			rec.BlockedCount = blkCnt
			rec.AuditedCount = audCnt
			rec.MetadataBlockedCount = metaCnt
			rec.RecentEvents = evs
		}
	}
	return items
}

// ============================================================================
// Pillar 4: Live Continuous CPU/Heap Flamegraph & Goroutine Inspector
// ============================================================================

// CaptureRuntimeProfileInput requests an on-demand or continuous folded flamegraph snapshot from an enrolled Server.
type CaptureRuntimeProfileInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id"`
	Focus       string `json:"focus"` // "goroutine", "heap", "cpu"
	CPUSampleMS int    `json:"cpu_sample_ms,omitempty"`
	MaxDepth    int    `json:"max_depth,omitempty"`
}

// CaptureServerRuntimeProfile dials a customer host via CaptureHostRuntimeProfile RPC and persists the folded flamegraph.
func (s *Service) CaptureServerRuntimeProfile(
	ctx context.Context,
	actor *domain.User,
	in CaptureRuntimeProfileInput,
) (domain.RuntimeProfileSnapshotRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleOperator, "profiler.capture")
	if err != nil {
		return domain.RuntimeProfileSnapshotRecord{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.RuntimeProfileSnapshotRecord{}, err
	}

	srvID := strings.TrimSpace(in.ServerID)
	var srv domain.Server
	if srvID != "" {
		srv, err = getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, srvID, org.OrgID)
		if err != nil {
			return domain.RuntimeProfileSnapshotRecord{}, ErrNotFound
		}
	} else {
		servers := queryByOrg[domain.Server](ctx, s.Core.DB, domain.TableServers, org.OrgID)
		for _, cand := range servers {
			if cand.State == domain.ServerOnline {
				srv = cand
				break
			}
		}
		if srv.ServerID == "" {
			return domain.RuntimeProfileSnapshotRecord{}, ErrNotFound
		}
	}

	rpcCli, err := s.dialServerAgent(ctx, org.OrgID, srv)
	if err != nil {
		return domain.RuntimeProfileSnapshotRecord{}, err
	}
	var pResp agent.CaptureHostRuntimeProfileResp
	cErr := invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "CaptureHostRuntimeProfile", agent.CaptureHostRuntimeProfileReq{
		Focus:       strings.TrimSpace(in.Focus),
		CPUSampleMS: in.CPUSampleMS,
		MaxDepth:    in.MaxDepth,
	}, &pResp, rpc.CallOptions{Version: agent.AgentContractV2})
	_ = rpcCli.Close()
	if cErr != nil {
		return domain.RuntimeProfileSnapshotRecord{}, cErr
	}

	snap := pResp.Snapshot
	frames := make([]domain.FlamegraphFrameItem, 0, len(snap.Frames))
	for _, fr := range snap.Frames {
		frames = append(frames, domain.FlamegraphFrameItem{
			FrameID:      fr.FrameID,
			Depth:        fr.Depth,
			Symbol:       fr.Symbol,
			Function:     fr.Function,
			FileLine:     fr.FileLine,
			SelfSamples:  fr.SelfSamples,
			TotalSamples: fr.TotalSamples,
			OffsetPct:    fr.OffsetPct,
			WidthPct:     fr.WidthPct,
			SelfPct:      fr.SelfPct,
			TotalPct:     fr.TotalPct,
			Hot:          fr.Hot,
		})
	}
	groups := make([]domain.GoroutineGroupItem, 0, len(snap.GoroutineGroups))
	for _, g := range snap.GoroutineGroups {
		groups = append(groups, domain.GoroutineGroupItem{
			State:          g.State,
			TopFunction:    g.TopFunction,
			Count:          g.Count,
			MaxWaitMinutes: g.MaxWaitMinutes,
		})
	}

	rec := domain.RuntimeProfileSnapshotRecord{
		SnapshotID:      genID("prof"),
		OrgID:           org.OrgID,
		ServerID:        srv.ServerID,
		ServerName:      srv.Name,
		Focus:           snap.Focus,
		NumGoroutine:    snap.NumGoroutine,
		NumCPU:          snap.NumCPU,
		HeapAllocMB:     math.Round((float64(snap.HeapAllocBytes)/(1024*1024))*100) / 100,
		HeapInuseMB:     math.Round((float64(snap.HeapInuseBytes)/(1024*1024))*100) / 100,
		HeapObjects:     snap.HeapObjects,
		StackInuseMB:    math.Round((float64(snap.StackInuseBytes)/(1024*1024))*100) / 100,
		NumGC:           snap.NumGC,
		TotalSamples:    snap.TotalSamples,
		MaxDepth:        snap.MaxDepth,
		TopHotSymbol:    snap.TopHotSymbol,
		Frames:          frames,
		GoroutineGroups: groups,
		CapturedBy:      actor.Email,
		CapturedAt:      snap.CapturedAt,
	}
	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableProfileSnapshots, rec.SnapshotID, map[string]string{
		"org_id":      rec.OrgID,
		"server_id":   rec.ServerID,
		"record_json": string(raw),
	}); err != nil {
		return domain.RuntimeProfileSnapshotRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "server", srv.ServerID, "profiler.capture", "allow",
		fmt.Sprintf("captured %s flamegraph on %s (%d goroutines, %.2f MB heap)", rec.Focus, srv.Name, rec.NumGoroutine, rec.HeapAllocMB))
	return rec, nil
}

// ListOrgProfileSnapshots returns captured host flamegraph snapshots ordered newest-first.
func (s *Service) ListOrgProfileSnapshots(ctx context.Context, orgID string) []domain.RuntimeProfileSnapshotRecord {
	items := queryByOrg[domain.RuntimeProfileSnapshotRecord](ctx, s.Core.DB, domain.TableProfileSnapshots, orgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CapturedAt.After(items[j].CapturedAt) })
	if len(items) > 6 {
		items = items[:6]
	}
	return items
}
