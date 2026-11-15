package raft

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"
)

// Version identifies the current release of primitives/raft.
const Version = "v0.3.0"

var (
	// ErrMembershipChangeInProgress is returned when a cluster reconfiguration is proposed
	// while an uncommitted configuration entry or active joint-consensus transition is already in progress.
	ErrMembershipChangeInProgress = errors.New("raft: joint-consensus membership change already in progress")
	// ErrInvalidMembershipChange is returned when a membership change request is malformed or would leave 0 voters.
	ErrInvalidMembershipChange = errors.New("raft: invalid membership change request")
	// ErrLearnerCannotCampaign is returned when a non-voting learner or removed node attempts to campaign.
	ErrLearnerCannotCampaign = errors.New("raft: non-voting learner cannot campaign for leadership")
)

// PeerAddressRegistrar is an optional interface implemented by network Transports (HTTPTransport, TCPTransport)
// so dynamic cluster membership changes automatically propagate peer addresses.
type PeerAddressRegistrar interface {
	SetPeerAddress(nodeID, addr string)
	RemovePeerAddress(nodeID string)
}

// MembershipChangeType enumerates dynamic cluster membership operations (Ongaro Section 6).
type MembershipChangeType string

const (
	MembershipAddVoter       MembershipChangeType = "add_voter"
	MembershipRemoveServer   MembershipChangeType = "remove_server"
	MembershipAddLearner     MembershipChangeType = "add_learner"
	MembershipPromoteLearner MembershipChangeType = "promote_learner"
	MembershipReconfigure    MembershipChangeType = "reconfigure"
)

// MembershipChangeRequest describes an online Raft cluster membership transition.
type MembershipChangeRequest struct {
	Type      MembershipChangeType `json:"type"`
	NodeID    string               `json:"node_id,omitempty"`
	Addr      string               `json:"addr,omitempty"`
	Voters    []string             `json:"voters,omitempty"`
	Learners  []string             `json:"learners,omitempty"`
	Addresses map[string]string    `json:"addresses,omitempty"`
}

// ClusterConfig captures the active Raft cluster membership configuration.
// During Phase 1 of Ongaro Section 6 two-phase joint consensus, Joint is true and quorums
// require independent majorities of BOTH VotersOld (C_old) and Voters (C_new).
type ClusterConfig struct {
	Voters    []string          `json:"voters"`
	VotersOld []string          `json:"voters_old,omitempty"`
	Learners  []string          `json:"learners,omitempty"`
	Addresses map[string]string `json:"addresses,omitempty"`
	Joint     bool              `json:"joint,omitempty"`
	Index     uint64            `json:"index,omitempty"`
	Term      uint64            `json:"term,omitempty"`
}

func normalizeNodeList(ids []string) []string {
	if len(ids) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(ids))
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, exists := seen[id]; !exists {
			seen[id] = struct{}{}
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

func containsNode(sortedOrUnsorted []string, target string) bool {
	for _, id := range sortedOrUnsorted {
		if id == target {
			return true
		}
	}
	return false
}

// Clone returns a deep copy of ClusterConfig.
func (c ClusterConfig) Clone() ClusterConfig {
	cp := ClusterConfig{
		Voters:    append([]string(nil), c.Voters...),
		VotersOld: append([]string(nil), c.VotersOld...),
		Learners:  append([]string(nil), c.Learners...),
		Addresses: cloneStringMap(c.Addresses),
		Joint:     c.Joint,
		Index:     c.Index,
		Term:      c.Term,
	}
	return cp
}

// ClonePtr returns a heap-allocated deep copy of c, or nil if receiver pointer is nil.
func (c *ClusterConfig) ClonePtr() *ClusterConfig {
	if c == nil {
		return nil
	}
	cp := c.Clone()
	return &cp
}

// IsVoter reports whether nodeID is a voting member in C_new or (while Joint is active) C_old.
func (c ClusterConfig) IsVoter(nodeID string) bool {
	if containsNode(c.Voters, nodeID) {
		return true
	}
	if c.Joint && containsNode(c.VotersOld, nodeID) {
		return true
	}
	return false
}

// IsLearner reports whether nodeID is a non-voting learner in this configuration.
func (c ClusterConfig) IsLearner(nodeID string) bool {
	if c.IsVoter(nodeID) {
		return false
	}
	return containsNode(c.Learners, nodeID)
}

// IsMember reports whether nodeID is either a voter or a learner in this configuration.
func (c ClusterConfig) IsMember(nodeID string) bool {
	return c.IsVoter(nodeID) || containsNode(c.Learners, nodeID)
}

// VotingMembers returns the sorted deduplicated union of active voting members (Voters U VotersOld).
func (c ClusterConfig) VotingMembers() []string {
	if !c.Joint || len(c.VotersOld) == 0 {
		return normalizeNodeList(c.Voters)
	}
	combined := make([]string, 0, len(c.Voters)+len(c.VotersOld))
	combined = append(combined, c.Voters...)
	combined = append(combined, c.VotersOld...)
	return normalizeNodeList(combined)
}

// AllMembers returns the sorted deduplicated union of all voters and learners receiving replication.
func (c ClusterConfig) AllMembers() []string {
	combined := make([]string, 0, len(c.Voters)+len(c.VotersOld)+len(c.Learners))
	combined = append(combined, c.Voters...)
	if c.Joint {
		combined = append(combined, c.VotersOld...)
	}
	combined = append(combined, c.Learners...)
	return normalizeNodeList(combined)
}

// HasQuorum reports whether the predicate granted satisfies the quorum requirement of c:
// - Single configuration (!Joint): a strict majority of Voters.
// - Joint consensus (Joint): BOTH a strict majority of VotersOld AND a strict majority of Voters.
func (c ClusterConfig) HasQuorum(granted func(nodeID string) bool) bool {
	if len(c.Voters) == 0 || granted == nil {
		return false
	}
	needNew := (len(c.Voters) / 2) + 1
	gotNew := 0
	for _, id := range c.Voters {
		if granted(id) {
			gotNew++
		}
	}
	if gotNew < needNew {
		return false
	}
	if !c.Joint {
		return true
	}
	if len(c.VotersOld) == 0 {
		return false
	}
	needOld := (len(c.VotersOld) / 2) + 1
	gotOld := 0
	for _, id := range c.VotersOld {
		if granted(id) {
			gotOld++
		}
	}
	return gotOld >= needOld
}

func buildBootstrapClusterConfig(cfg Config, voters []string) ClusterConfig {
	normVoters := normalizeNodeList(voters)
	var learners []string
	for _, l := range cfg.Learners {
		l = strings.TrimSpace(l)
		if l != "" && !containsNode(normVoters, l) {
			learners = append(learners, l)
		}
	}
	if cfg.NonVoter && !containsNode(normVoters, cfg.NodeID) {
		learners = append(learners, cfg.NodeID)
	}
	normLearners := normalizeNodeList(learners)
	addrs := cloneStringMap(cfg.PeerAddresses)
	return ClusterConfig{
		Voters:    normVoters,
		Learners:  normLearners,
		Addresses: addrs,
	}
}

func decodeConfigChangeEntry(entry LogEntry) (ClusterConfig, bool) {
	if entry.Type != EntryConfigChange || len(entry.Command) == 0 {
		return ClusterConfig{}, false
	}
	var cc ClusterConfig
	if err := json.Unmarshal(entry.Command, &cc); err != nil {
		return ClusterConfig{}, false
	}
	cc.Voters = normalizeNodeList(cc.Voters)
	if cc.Joint {
		cc.VotersOld = normalizeNodeList(cc.VotersOld)
	} else {
		cc.VotersOld = nil
	}
	var cleanLearners []string
	for _, l := range normalizeNodeList(cc.Learners) {
		if !cc.IsVoter(l) {
			cleanLearners = append(cleanLearners, l)
		}
	}
	cc.Learners = cleanLearners
	cc.Index = entry.Index
	cc.Term = entry.Term
	return cc, len(cc.Voters) > 0
}

func (n *Node) clusterConfigAtOrBeforeLocked(maxIdx uint64) ClusterConfig {
	for i := len(n.log) - 1; i >= 0; i-- {
		e := n.log[i]
		if e.Index > maxIdx {
			continue
		}
		if cc, ok := decodeConfigChangeEntry(e); ok {
			return cc
		}
	}
	if n.snapshot.Metadata.ClusterConfig != nil {
		cc := n.snapshot.Metadata.ClusterConfig.Clone()
		cc.Voters = normalizeNodeList(cc.Voters)
		if cc.Joint {
			cc.VotersOld = normalizeNodeList(cc.VotersOld)
		} else {
			cc.VotersOld = nil
		}
		cc.Learners = normalizeNodeList(cc.Learners)
		if cc.Index == 0 {
			cc.Index = n.snapshot.Metadata.LastIncludedIndex
		}
		if cc.Term == 0 {
			cc.Term = n.snapshot.Metadata.LastIncludedTerm
		}
		if len(cc.Voters) > 0 {
			return cc
		}
	}
	if len(n.snapshot.Metadata.Peers) > 0 {
		return ClusterConfig{
			Voters: normalizeNodeList(n.snapshot.Metadata.Peers),
			Index:  n.snapshot.Metadata.LastIncludedIndex,
			Term:   n.snapshot.Metadata.LastIncludedTerm,
		}
	}
	return n.bootstrapCfg.Clone()
}

func (n *Node) recomputeClusterConfigLocked() {
	cc := n.clusterConfigAtOrBeforeLocked(^uint64(0))
	n.clusterCfg = cc
	n.peers = cc.VotingMembers()
	lastIdx := n.lastLogIndexLocked()
	for _, m := range cc.AllMembers() {
		n.ensurePeerSemLocked(m)
		if n.role == RoleLeader && m != n.cfg.NodeID {
			if _, ok := n.nextIndex[m]; !ok || n.nextIndex[m] == 0 {
				n.nextIndex[m] = lastIdx + 1
			}
		}
	}
	n.syncTransportPeersLocked()
}

func (n *Node) syncTransportPeersLocked() {
	reg, ok := n.cfg.Transport.(PeerAddressRegistrar)
	if !ok || reg == nil {
		return
	}
	for id, addr := range n.clusterCfg.Addresses {
		if id != "" && id != n.cfg.NodeID && addr != "" {
			reg.SetPeerAddress(id, addr)
		}
	}
}

func (n *Node) hasUncommittedConfigChangeLocked() bool {
	for i := len(n.log) - 1; i >= 0; i-- {
		e := n.log[i]
		if e.Index <= n.commitIndex {
			break
		}
		if e.Type == EntryConfigChange {
			return true
		}
	}
	return false
}

// ClusterConfiguration returns a snapshot of the Node's active ClusterConfig.
func (n *Node) ClusterConfiguration() ClusterConfig {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.clusterCfg.Clone()
}

// AddVoter adds nodeID as a voting member (or promotes it) via two-phase joint consensus.
func (n *Node) AddVoter(ctx context.Context, nodeID, addr string) (ClusterConfig, error) {
	return n.ProposeMembershipChange(ctx, MembershipChangeRequest{
		Type:   MembershipAddVoter,
		NodeID: nodeID,
		Addr:   addr,
	})
}

// RemoveServer removes nodeID (voter or learner) from the cluster via two-phase joint consensus.
// If the active leader removes itself, it commits C_new across the remaining C_new quorum and steps down cleanly.
func (n *Node) RemoveServer(ctx context.Context, nodeID string) (ClusterConfig, error) {
	return n.ProposeMembershipChange(ctx, MembershipChangeRequest{
		Type:   MembershipRemoveServer,
		NodeID: nodeID,
	})
}

// AddLearner adds nodeID as a non-voting learner that receives AppendEntries/InstallSnapshot replication
// without counting toward election or commit quorums.
func (n *Node) AddLearner(ctx context.Context, nodeID, addr string) (ClusterConfig, error) {
	return n.ProposeMembershipChange(ctx, MembershipChangeRequest{
		Type:   MembershipAddLearner,
		NodeID: nodeID,
		Addr:   addr,
	})
}

// PromoteLearner promotes an existing non-voting learner to a full voting member via two-phase joint consensus.
func (n *Node) PromoteLearner(ctx context.Context, nodeID string) (ClusterConfig, error) {
	return n.ProposeMembershipChange(ctx, MembershipChangeRequest{
		Type:   MembershipPromoteLearner,
		NodeID: nodeID,
	})
}

func computeNextMembership(cur ClusterConfig, req MembershipChangeRequest) (voters []string, learners []string, addrs map[string]string, err error) {
	voters = normalizeNodeList(cur.Voters)
	learners = normalizeNodeList(cur.Learners)
	addrs = cloneStringMap(cur.Addresses)
	if addrs == nil {
		addrs = make(map[string]string)
	}
	for k, v := range req.Addresses {
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k != "" && v != "" {
			addrs[k] = v
		}
	}

	targetID := strings.TrimSpace(req.NodeID)
	targetAddr := strings.TrimSpace(req.Addr)

	switch req.Type {
	case MembershipAddVoter:
		if targetID == "" {
			return nil, nil, nil, ErrInvalidMembershipChange
		}
		if !containsNode(voters, targetID) {
			voters = append(voters, targetID)
		}
		filtered := learners[:0]
		for _, l := range learners {
			if l != targetID {
				filtered = append(filtered, l)
			}
		}
		learners = filtered
		if targetAddr != "" {
			addrs[targetID] = targetAddr
		}

	case MembershipRemoveServer:
		if targetID == "" {
			return nil, nil, nil, ErrInvalidMembershipChange
		}
		filteredV := make([]string, 0, len(voters))
		for _, v := range voters {
			if v != targetID {
				filteredV = append(filteredV, v)
			}
		}
		voters = filteredV
		filteredL := make([]string, 0, len(learners))
		for _, l := range learners {
			if l != targetID {
				filteredL = append(filteredL, l)
			}
		}
		learners = filteredL
		delete(addrs, targetID)

	case MembershipAddLearner:
		if targetID == "" {
			return nil, nil, nil, ErrInvalidMembershipChange
		}
		if containsNode(voters, targetID) {
			return nil, nil, nil, ErrInvalidMembershipChange
		}
		if !containsNode(learners, targetID) {
			learners = append(learners, targetID)
		}
		if targetAddr != "" {
			addrs[targetID] = targetAddr
		}

	case MembershipPromoteLearner:
		if targetID == "" {
			return nil, nil, nil, ErrInvalidMembershipChange
		}
		if !containsNode(learners, targetID) && !containsNode(voters, targetID) {
			return nil, nil, nil, ErrInvalidMembershipChange
		}
		filteredL := make([]string, 0, len(learners))
		for _, l := range learners {
			if l != targetID {
				filteredL = append(filteredL, l)
			}
		}
		learners = filteredL
		if !containsNode(voters, targetID) {
			voters = append(voters, targetID)
		}
		if targetAddr != "" {
			addrs[targetID] = targetAddr
		}

	case MembershipReconfigure:
		voters = normalizeNodeList(req.Voters)
		rawLearners := normalizeNodeList(req.Learners)
		learners = nil
		for _, l := range rawLearners {
			if !containsNode(voters, l) {
				learners = append(learners, l)
			}
		}

	default:
		return nil, nil, nil, ErrInvalidMembershipChange
	}

	voters = normalizeNodeList(voters)
	learners = normalizeNodeList(learners)
	if len(voters) == 0 {
		return nil, nil, nil, ErrInvalidMembershipChange
	}
	if len(addrs) == 0 {
		addrs = nil
	}
	return voters, learners, addrs, nil
}

func (n *Node) ensureCurrentTermCommitted(ctx context.Context) error {
	for attempt := 0; attempt < 3; attempt++ {
		n.mu.Lock()
		if n.closed {
			n.mu.Unlock()
			return ErrNodeClosed
		}
		if n.storageErr != nil {
			err := n.storageErr
			n.mu.Unlock()
			return err
		}
		if n.role != RoleLeader {
			n.mu.Unlock()
			return ErrNotLeader
		}
		if commitTerm, ok := n.termAtLocked(n.commitIndex); ok && commitTerm == n.term && n.commitIndex > 0 {
			n.mu.Unlock()
			return nil
		}
		n.mu.Unlock()

		ok, err := n.broadcastRound(ctx, 0, false)
		if err != nil {
			return err
		}
		if !ok {
			return ErrQuorumUnreachable
		}
	}

	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed {
		return ErrNodeClosed
	}
	if n.role != RoleLeader {
		return ErrNotLeader
	}
	if commitTerm, ok := n.termAtLocked(n.commitIndex); ok && commitTerm == n.term && n.commitIndex > 0 {
		return nil
	}
	return ErrQuorumUnreachable
}

func (n *Node) appendConfigChangeEntryLocked(cc ClusterConfig) (LogEntry, error) {
	idx := n.lastLogIndexLocked() + 1
	cc.Index = idx
	cc.Term = n.term
	raw, err := json.Marshal(cc)
	if err != nil {
		return LogEntry{}, err
	}
	entry := LogEntry{
		Index:             idx,
		Term:              n.term,
		Type:              EntryConfigChange,
		Command:           raw,
		TimestampUnixNano: time.Now().UnixNano(),
	}
	prevLogLen := len(n.log)
	prevMatch := n.matchIndex[n.cfg.NodeID]
	prevNext := n.nextIndex[n.cfg.NodeID]

	n.log = append(n.log, entry)
	n.matchIndex[n.cfg.NodeID] = idx
	n.nextIndex[n.cfg.NodeID] = idx + 1
	// Per Ongaro Section 6, C_old,new and C_new take effect IMMEDIATELY upon log append before commit.
	n.recomputeClusterConfigLocked()

	if err := n.persistLocked(false, []LogEntry{entry}, 0); err != nil {
		n.log = n.log[:prevLogLen]
		n.matchIndex[n.cfg.NodeID] = prevMatch
		n.nextIndex[n.cfg.NodeID] = prevNext
		n.recomputeClusterConfigLocked()
		return LogEntry{}, err
	}
	return entry, nil
}

func (n *Node) replicateConfigEntryUntilCommitted(ctx context.Context, targetIdx, expectedTerm uint64) error {
	for round := 0; round < 5; round++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		n.mu.Lock()
		if n.closed {
			n.mu.Unlock()
			return ErrNodeClosed
		}
		if n.role != RoleLeader || n.term != expectedTerm {
			n.mu.Unlock()
			return ErrNotLeader
		}
		if n.commitIndex >= targetIdx {
			n.mu.Unlock()
			return nil
		}
		n.mu.Unlock()

		ok, err := n.broadcastRound(ctx, 0, false)
		if err != nil {
			return err
		}
		if !ok {
			return ErrQuorumUnreachable
		}

		n.mu.Lock()
		committed := n.commitIndex >= targetIdx
		stillLeader := n.role == RoleLeader && n.term == expectedTerm
		n.mu.Unlock()
		if !stillLeader {
			return ErrNotLeader
		}
		if committed {
			return nil
		}
	}
	return ErrQuorumUnreachable
}

// ProposeMembershipChange executes Ongaro Section 6 two-phase joint consensus (C_old,new -> C_new):
//  1. Rejects concurrent membership changes while a joint configuration or uncommitted config entry is active.
//  2. Appends C_old,new to the log; dual-majority quorums (majority(C_old) && majority(C_new)) activate immediately.
//  3. Once C_old,new commits, automatically appends and commits C_new.
//  4. If the leader itself is removed in C_new, it replicates and commits C_new across C_new's majority and steps down cleanly.
func (n *Node) ProposeMembershipChange(ctx context.Context, req MembershipChangeRequest) (ClusterConfig, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ClusterConfig{}, err
	}

	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return ClusterConfig{}, ErrNodeClosed
	}
	if n.storageErr != nil {
		err := n.storageErr
		n.mu.Unlock()
		return ClusterConfig{}, err
	}
	if n.role != RoleLeader {
		n.mu.Unlock()
		return ClusterConfig{}, ErrNotLeader
	}
	if n.reconfigInProgress || n.clusterCfg.Joint || n.hasUncommittedConfigChangeLocked() {
		n.mu.Unlock()
		return ClusterConfig{}, ErrMembershipChangeInProgress
	}
	n.reconfigInProgress = true
	defer func() {
		n.mu.Lock()
		n.reconfigInProgress = false
		n.mu.Unlock()
	}()
	n.mu.Unlock()

	// Raft Section 6 / 5.4.2: Leader must have committed an entry in its current term before reconfiguring.
	if err := n.ensureCurrentTermCommitted(ctx); err != nil {
		return ClusterConfig{}, err
	}

	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return ClusterConfig{}, ErrNodeClosed
	}
	if n.role != RoleLeader {
		n.mu.Unlock()
		return ClusterConfig{}, ErrNotLeader
	}
	if n.clusterCfg.Joint || n.hasUncommittedConfigChangeLocked() {
		n.mu.Unlock()
		return ClusterConfig{}, ErrMembershipChangeInProgress
	}

	curCfg := n.clusterCfg.Clone()
	nextVoters, nextLearners, nextAddrs, err := computeNextMembership(curCfg, req)
	if err != nil {
		n.mu.Unlock()
		return ClusterConfig{}, err
	}
	if reg, ok := n.cfg.Transport.(PeerAddressRegistrar); ok && reg != nil && strings.TrimSpace(req.NodeID) != "" && strings.TrimSpace(req.Addr) != "" {
		reg.SetPeerAddress(strings.TrimSpace(req.NodeID), strings.TrimSpace(req.Addr))
	}

	// Phase 1: Append C_old,new (Joint = true)
	jointCfg := ClusterConfig{
		Voters:    nextVoters,
		VotersOld: append([]string(nil), curCfg.Voters...),
		Learners:  nextLearners,
		Addresses: cloneStringMap(nextAddrs),
		Joint:     true,
	}
	entry1, err := n.appendConfigChangeEntryLocked(jointCfg)
	if err != nil {
		n.mu.Unlock()
		return ClusterConfig{}, err
	}
	leaderTerm := n.term
	n.mu.Unlock()

	if err := n.replicateConfigEntryUntilCommitted(ctx, entry1.Index, leaderTerm); err != nil {
		return ClusterConfig{}, &UncertainProposalError{Index: entry1.Index, Term: entry1.Term, Cause: err}
	}

	// Phase 2: Automatically append and commit C_new (Joint = false)
	return n.commitPhase2FinalConfig(ctx, leaderTerm, nextVoters, nextLearners, nextAddrs, req)
}

func (n *Node) commitPhase2FinalConfig(
	ctx context.Context,
	expectedTerm uint64,
	nextVoters []string,
	nextLearners []string,
	nextAddrs map[string]string,
	req MembershipChangeRequest,
) (ClusterConfig, error) {
	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return ClusterConfig{}, ErrNodeClosed
	}
	if n.role != RoleLeader || n.term != expectedTerm {
		n.mu.Unlock()
		return ClusterConfig{}, ErrNotLeader
	}
	finalCfg := ClusterConfig{
		Voters:    append([]string(nil), nextVoters...),
		Learners:  append([]string(nil), nextLearners...),
		Addresses: cloneStringMap(nextAddrs),
		Joint:     false,
	}
	entry2, err := n.appendConfigChangeEntryLocked(finalCfg)
	if err != nil {
		n.mu.Unlock()
		return ClusterConfig{}, err
	}
	n.mu.Unlock()

	if err := n.replicateConfigEntryUntilCommitted(ctx, entry2.Index, expectedTerm); err != nil {
		return ClusterConfig{}, &UncertainProposalError{Index: entry2.Index, Term: entry2.Term, Cause: err}
	}

	// If this request added a learner and the learner is reachable, perform one best-effort catch-up sync
	// so callers promoting the learner immediately afterward find its log caught up.
	if req.Type == MembershipAddLearner && strings.TrimSpace(req.NodeID) != "" {
		n.bestEffortSyncLearner(ctx, strings.TrimSpace(req.NodeID))
	}

	n.mu.Lock()
	resCfg := n.clusterCfg.Clone()
	removedSelf := !n.clusterCfg.IsVoter(n.cfg.NodeID)
	if removedSelf && n.role == RoleLeader {
		n.transitionLocked(RoleFollower, n.term, "")
		n.electionElapsed = 0
	}
	if req.Type == MembershipRemoveServer && strings.TrimSpace(req.NodeID) != "" && req.NodeID != n.cfg.NodeID {
		if reg, ok := n.cfg.Transport.(PeerAddressRegistrar); ok && reg != nil {
			reg.RemovePeerAddress(strings.TrimSpace(req.NodeID))
		}
	}
	n.mu.Unlock()
	return resCfg, nil
}

func (n *Node) bestEffortSyncLearner(ctx context.Context, learnerID string) {
	n.mu.Lock()
	if n.closed || n.role != RoleLeader || learnerID == n.cfg.NodeID {
		n.mu.Unlock()
		return
	}
	alreadySynced := n.matchIndex[learnerID] >= n.commitIndex
	tr := n.cfg.Transport
	selfID := n.cfg.NodeID
	leaseDur := n.cfg.LeaseDuration
	rpcTimeout := n.cfg.RPCTimeout
	sem := n.ensurePeerSemLocked(learnerID)
	n.mu.Unlock()
	if alreadySynced || tr == nil {
		return
	}
	select {
	case sem <- struct{}{}:
		defer func() { <-sem }()
	default:
		return
	}
	sCtx, cancel := context.WithTimeout(ctx, rpcTimeout)
	defer cancel()
	_, _ = n.replicateToSinglePeer(sCtx, tr, selfID, learnerID, 0, leaseDur, time.Now().UnixNano())
	// Send commit notice so learner's commitIndex & state machine catch up too.
	n.mu.Lock()
	if n.closed || n.role != RoleLeader {
		n.mu.Unlock()
		return
	}
	prevIdx := n.matchIndex[learnerID]
	prevTerm, ok := n.termAtLocked(prevIdx)
	req := AppendEntriesRequest{
		Term:           n.term,
		LeaderID:       selfID,
		PrevLogIndex:   prevIdx,
		PrevLogTerm:    prevTerm,
		LeaderCommit:   n.commitIndex,
		SentAtUnixNano: time.Now().UnixNano(),
	}
	n.mu.Unlock()
	if ok {
		_, _ = tr.SendAppendEntries(sCtx, learnerID, req)
	}
}

// completeCommittedJointConfigIfNeeded automatically completes Phase 2 (C_new) if a new leader is elected
// while a joint configuration C_old,new is already committed in the log.
func (n *Node) completeCommittedJointConfigIfNeeded(ctx context.Context) {
	n.mu.Lock()
	if n.closed || n.role != RoleLeader || n.reconfigInProgress {
		n.mu.Unlock()
		return
	}
	if !n.clusterCfg.Joint || n.commitIndex < n.clusterCfg.Index || n.hasUncommittedConfigChangeLocked() {
		n.mu.Unlock()
		return
	}
	if commitTerm, ok := n.termAtLocked(n.commitIndex); !ok || commitTerm != n.term {
		n.mu.Unlock()
		return
	}
	n.reconfigInProgress = true
	expectedTerm := n.term
	nextVoters := append([]string(nil), n.clusterCfg.Voters...)
	nextLearners := append([]string(nil), n.clusterCfg.Learners...)
	nextAddrs := cloneStringMap(n.clusterCfg.Addresses)
	n.mu.Unlock()

	defer func() {
		n.mu.Lock()
		n.reconfigInProgress = false
		n.mu.Unlock()
	}()
	_, _ = n.commitPhase2FinalConfig(ctx, expectedTerm, nextVoters, nextLearners, nextAddrs, MembershipChangeRequest{})
}

// ============================================================================
// Ongaro Section 6.4 Lease-Free Linearizable ReadIndex + Caller Coalescing
// ============================================================================

type readIndexBatch struct {
	term    uint64
	readIdx uint64
	waiters int
	doneCh  chan struct{}
	err     error
}

type voterPrevMeta struct {
	peer     string
	prevIdx  uint64
	prevTerm uint64
}

// ReadIndexRounds returns the cumulative number of quorum heartbeat rounds executed by ReadIndex.
func (n *Node) ReadIndexRounds() uint64 {
	return n.readRoundCount.Load()
}

// ReadIndexLeaseFree executes Ongaro Section 6.4 linearizable ReadIndex strictly via a coalesced
// quorum heartbeat barrier (ignoring LeaseReadEnabled) with 0 log appends and 0 WAL disk writes.
func (n *Node) ReadIndexLeaseFree(ctx context.Context) (uint64, error) {
	return n.readIndexImpl(ctx, true)
}

// LinearizableGetReadIndex serves a strictly linearizable state-machine read using the Ongaro Section 6.4
// lease-free coalesced ReadIndex quorum barrier (never relying on wall-clock leases).
func (n *Node) LinearizableGetReadIndex(ctx context.Context, key string) ([]byte, uint64, bool, error) {
	readIdx, err := n.ReadIndexLeaseFree(ctx)
	if err != nil {
		return nil, 0, false, err
	}
	if n.defaultSM == nil {
		return nil, readIdx, false, nil
	}
	val, ok := n.defaultSM.GetKV(key)
	return val, readIdx, ok, nil
}

func (n *Node) readIndexImpl(ctx context.Context, forceLeaseFree bool) (uint64, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}

	// Ongaro Section 6.4: Leader must have committed at least one entry in its current term
	// before its commitIndex is known to reflect all committed entries from prior terms.
	if err := n.ensureCurrentTermCommitted(ctx); err != nil {
		return 0, err
	}

	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return 0, ErrNodeClosed
	}
	if n.storageErr != nil {
		err := n.storageErr
		n.mu.Unlock()
		return 0, err
	}
	if n.role != RoleLeader {
		n.mu.Unlock()
		return 0, ErrNotLeader
	}

	if !forceLeaseFree && n.hasValidLeaseLocked(time.Now()) {
		readIdx := n.commitIndex
		term := n.term
		n.mu.Unlock()
		return n.waitAppliedAtLeast(ctx, readIdx, term)
	}

	// Single-voter cluster requires no network round-trip once current-term noop is committed.
	voters := n.clusterCfg.VotingMembers()
	if len(voters) == 1 && voters[0] == n.cfg.NodeID && n.clusterCfg.HasQuorum(func(id string) bool { return id == n.cfg.NodeID }) {
		readIdx := n.commitIndex
		term := n.term
		n.mu.Unlock()
		return n.waitAppliedAtLeast(ctx, readIdx, term)
	}

	var batch *readIndexBatch
	isBatchLeader := false
	coalesceWin := n.cfg.ReadIndexCoalesceWindow
	if n.pendingReadBatch == nil || n.pendingReadBatch.term != n.term {
		batch = &readIndexBatch{
			term:    n.term,
			readIdx: n.commitIndex,
			waiters: 1,
			doneCh:  make(chan struct{}),
		}
		n.pendingReadBatch = batch
		isBatchLeader = true
	} else {
		batch = n.pendingReadBatch
		if n.commitIndex > batch.readIdx {
			batch.readIdx = n.commitIndex
		}
		batch.waiters++
	}
	n.mu.Unlock()

	if isBatchLeader {
		n.driveReadIndexBatch(batch, coalesceWin)
	}

	select {
	case <-batch.doneCh:
	case <-ctx.Done():
		return 0, ctx.Err()
	case <-n.closeCh:
		return 0, ErrNodeClosed
	}
	if batch.err != nil {
		return 0, batch.err
	}
	return n.waitAppliedAtLeast(ctx, batch.readIdx, batch.term)
}

func (n *Node) driveReadIndexBatch(batch *readIndexBatch, coalesceWin time.Duration) {
	n.readHeartbeatMu.Lock()
	defer n.readHeartbeatMu.Unlock()

	if coalesceWin > 0 {
		t := time.NewTimer(coalesceWin)
		select {
		case <-t.C:
		case <-n.closeCh:
			t.Stop()
		}
	}

	n.mu.Lock()
	if n.pendingReadBatch == batch {
		n.pendingReadBatch = nil
	}
	if n.closed {
		batch.err = ErrNodeClosed
		close(batch.doneCh)
		n.mu.Unlock()
		return
	}
	if n.storageErr != nil {
		batch.err = n.storageErr
		close(batch.doneCh)
		n.mu.Unlock()
		return
	}
	if n.role != RoleLeader || n.term != batch.term {
		batch.err = ErrNotLeader
		close(batch.doneCh)
		n.mu.Unlock()
		return
	}
	// Refresh readIdx at exact seal time so every coalesced caller sees commitIndex >= arrival time.
	if n.commitIndex > batch.readIdx {
		batch.readIdx = n.commitIndex
	}
	n.readIndexSeq++
	seq := n.readIndexSeq
	cfgSnap := n.clusterCfg.Clone()
	selfID := n.cfg.NodeID
	tr := n.cfg.Transport
	rpcTimeout := n.cfg.RPCTimeout
	leaseDur := n.cfg.LeaseDuration
	leaderCommit := n.commitIndex

	voters := cfgSnap.VotingMembers()
	remoteVoters := make([]voterPrevMeta, 0, len(voters))
	for _, v := range voters {
		if v == selfID {
			continue
		}
		prevIdx := n.matchIndex[v]
		if prevIdx == 0 {
			prevIdx = n.lastLogIndexLocked()
		}
		prevTerm, ok := n.termAtLocked(prevIdx)
		if !ok {
			prevIdx = n.snapshot.Metadata.LastIncludedIndex
			prevTerm = n.snapshot.Metadata.LastIncludedTerm
		}
		remoteVoters = append(remoteVoters, voterPrevMeta{
			peer:     v,
			prevIdx:  prevIdx,
			prevTerm: prevTerm,
		})
	}
	n.mu.Unlock()

	batch.err = n.sendReadIndexHeartbeatQuorum(cfgSnap, selfID, batch.term, seq, leaderCommit, remoteVoters, tr, rpcTimeout, leaseDur)
	close(batch.doneCh)
}

func (n *Node) sendReadIndexHeartbeatQuorum(
	cfgSnap ClusterConfig,
	selfID string,
	term uint64,
	seq uint64,
	leaderCommit uint64,
	remoteVoters []voterPrevMeta,
	tr Transport,
	rpcTimeout time.Duration,
	leaseDur time.Duration,
) error {
	ackedVoters := make(map[string]bool, len(remoteVoters)+1)
	ackedVoters[selfID] = true
	if cfgSnap.HasQuorum(func(id string) bool { return ackedVoters[id] }) {
		return nil
	}
	if tr == nil || len(remoteVoters) == 0 {
		return ErrQuorumUnreachable
	}

	n.readRoundCount.Add(1)
	sentAt := time.Now().UnixNano()

	type hbResult struct {
		peer       string
		confirmed  bool
		higherTerm uint64
	}

	roundCtx, cancelRound := n.newNodeBoundContext(rpcTimeout)
	defer cancelRound()

	resCh := make(chan hbResult, len(remoteVoters))
	var wg sync.WaitGroup
	n.bgWG.Add(len(remoteVoters))
	for _, vm := range remoteVoters {
		vm := vm
		wg.Add(1)
		go func() {
			defer n.bgWG.Done()
			defer wg.Done()
			req := AppendEntriesRequest{
				Term:              term,
				LeaderID:          selfID,
				PrevLogIndex:      vm.prevIdx,
				PrevLogTerm:       vm.prevTerm,
				LeaderCommit:      leaderCommit,
				ReadIndexSeq:      seq,
				LeaseDurationNano: int64(leaseDur),
				SentAtUnixNano:    sentAt,
			}
			resp, err := tr.SendAppendEntries(roundCtx, vm.peer, req)
			if err != nil {
				resCh <- hbResult{peer: vm.peer}
				return
			}
			if resp.Term > term {
				resCh <- hbResult{peer: vm.peer, higherTerm: resp.Term}
				return
			}
			if resp.Term == term {
				peerID := resp.From
				if peerID == "" {
					peerID = vm.peer
				}
				resCh <- hbResult{peer: peerID, confirmed: true}
				return
			}
			resCh <- hbResult{peer: vm.peer}
		}()
	}

	for i := 0; i < len(remoteVoters); i++ {
		select {
		case <-n.closeCh:
			cancelRound()
			return ErrNodeClosed
		case r := <-resCh:
			if r.higherTerm > 0 {
				cancelRound()
				n.mu.Lock()
				if r.higherTerm > n.term {
					n.transitionLocked(RoleFollower, r.higherTerm, "")
					_ = n.persistLocked(true, nil, 0)
				}
				n.mu.Unlock()
				return ErrNotLeader
			}
			if r.confirmed {
				ackedVoters[r.peer] = true
				if cfgSnap.HasQuorum(func(id string) bool { return ackedVoters[id] }) {
					n.mu.Lock()
					if n.closed {
						n.mu.Unlock()
						cancelRound()
						return ErrNodeClosed
					}
					if n.role != RoleLeader || n.term != term {
						n.mu.Unlock()
						cancelRound()
						return ErrNotLeader
					}
					if !n.clusterCfg.HasQuorum(func(id string) bool { return ackedVoters[id] }) {
						n.mu.Unlock()
						// Configuration expanded mid-flight; keep collecting remaining responses!
						continue
					}
					n.mu.Unlock()
					cancelRound()
					return nil
				}
			}
		}
	}

	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed {
		return ErrNodeClosed
	}
	if n.role != RoleLeader || n.term != term {
		return ErrNotLeader
	}
	if n.clusterCfg.HasQuorum(func(id string) bool { return ackedVoters[id] }) {
		return nil
	}
	return ErrQuorumUnreachable
}

func (n *Node) waitAppliedAtLeast(ctx context.Context, targetIdx, expectedTerm uint64) (uint64, error) {
	for {
		n.mu.Lock()
		if n.closed {
			n.mu.Unlock()
			return 0, ErrNodeClosed
		}
		if n.storageErr != nil {
			err := n.storageErr
			n.mu.Unlock()
			return 0, err
		}
		if n.role != RoleLeader || n.term != expectedTerm {
			n.mu.Unlock()
			return 0, ErrNotLeader
		}
		n.applyCommittedLocked()
		if n.lastApplied >= targetIdx {
			n.mu.Unlock()
			return targetIdx, nil
		}
		waitCh := n.applyNotifyCh
		n.mu.Unlock()

		select {
		case <-waitCh:
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-n.closeCh:
			return 0, ErrNodeClosed
		}
	}
}
