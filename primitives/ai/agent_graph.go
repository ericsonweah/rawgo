package ai

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Sentinel errors for autonomous AI agent workflows and durable tool-execution graphs.
var (
	ErrAgentGraphNotFound         = errors.New("ai: agent graph not found")
	ErrAgentRunNotFound           = errors.New("ai: agent run not found")
	ErrAgentNodeNotFound          = errors.New("ai: agent graph node not found")
	ErrAgentMaxStepsExceeded      = errors.New("ai: agent graph execution exceeded maximum steps")
	ErrAgentApprovalNotFound      = errors.New("ai: pending approval not found")
	ErrAgentApprovalRejected      = errors.New("ai: human-in-the-loop approval was rejected")
	ErrAgentRunNotWaitingApproval = errors.New("ai: agent run is not waiting for approval")
)

// AgentEndNode is the sentinel node identifier representing clean termination of an AgentGraph.
const AgentEndNode = "__end__"

// AgentRunStatus identifies the lifecycle state of an AgentRunState.
type AgentRunStatus string

const (
	AgentStatusPending         AgentRunStatus = "pending"
	AgentStatusRunning         AgentRunStatus = "running"
	AgentStatusWaitingApproval AgentRunStatus = "waiting_approval"
	AgentStatusCompleted       AgentRunStatus = "completed"
	AgentStatusFailed          AgentRunStatus = "failed"
	AgentStatusCancelled       AgentRunStatus = "cancelled"
)

// AgentNodeKind classifies a node in an AgentGraph.
type AgentNodeKind string

const (
	NodeKindLLM          AgentNodeKind = "llm"
	NodeKindTool         AgentNodeKind = "tool"
	NodeKindCustom       AgentNodeKind = "custom"
	NodeKindRouter       AgentNodeKind = "router"
	NodeKindApprovalGate AgentNodeKind = "approval_gate"
)

// AgentTraceEventType classifies real-time streaming thought, tool, approval, and checkpoint events.
type AgentTraceEventType string

const (
	TraceRunStarted       AgentTraceEventType = "run.started"
	TraceNodeStarted      AgentTraceEventType = "node.started"
	TraceThoughtDelta     AgentTraceEventType = "thought.delta"
	TraceTextDelta        AgentTraceEventType = "text.delta"
	TraceToolCall         AgentTraceEventType = "tool.call"
	TraceToolResult       AgentTraceEventType = "tool.result"
	TraceApprovalRequired AgentTraceEventType = "approval.required"
	TraceApprovalResolved AgentTraceEventType = "approval.resolved"
	TraceCheckpointSaved  AgentTraceEventType = "checkpoint.saved"
	TraceNodeCompleted    AgentTraceEventType = "node.completed"
	TraceRunCompleted     AgentTraceEventType = "run.completed"
	TraceRunFailed        AgentTraceEventType = "run.failed"
)

// ToolApprovalPolicy configures human-in-the-loop approval gating for a tool invocation.
type ToolApprovalPolicy struct {
	RequireApproval bool                                                                               `json:"require_approval"`
	Reason          string                                                                             `json:"reason,omitempty"`
	RejectBehavior  string                                                                             `json:"reject_behavior,omitempty"` // "continue" (default) or "abort"
	Condition       func(ctx context.Context, call ToolCall, memory map[string]any) (bool, string) `json:"-"`
}

// RegisterWithApproval registers a ToolSpec, its handler, and a ToolApprovalPolicy on r.
func (r *ToolRegistry) RegisterWithApproval(spec ToolSpec, policy ToolApprovalPolicy, handler ToolHandler) {
	if r == nil {
		return
	}
	r.Register(spec, handler)
	r.SetApprovalPolicy(spec.Name, policy)
}

// SetApprovalPolicy attaches or updates a human-in-the-loop ToolApprovalPolicy for toolName on r.
func (r *ToolRegistry) SetApprovalPolicy(toolName string, policy ToolApprovalPolicy) {
	name := strings.TrimSpace(toolName)
	if r == nil || name == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.policies == nil {
		r.policies = make(map[string]ToolApprovalPolicy)
	}
	r.policies[name] = policy
}

// ApprovalPolicy returns the configured ToolApprovalPolicy for toolName on r, if any.
func (r *ToolRegistry) ApprovalPolicy(toolName string) (ToolApprovalPolicy, bool) {
	if r == nil {
		return ToolApprovalPolicy{}, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.policies == nil {
		return ToolApprovalPolicy{}, false
	}
	p, exists := r.policies[strings.TrimSpace(toolName)]
	return p, exists
}

// ShouldRequireApproval evaluates whether call requires human-in-the-loop approval given memory.
func (r *ToolRegistry) ShouldRequireApproval(ctx context.Context, call ToolCall, memory map[string]any) (bool, string, ToolApprovalPolicy) {
	policy, ok := r.ApprovalPolicy(call.Name)
	if !ok {
		return false, "", ToolApprovalPolicy{}
	}
	if policy.Condition != nil {
		req, reason := policy.Condition(ctx, call, memory)
		if strings.TrimSpace(reason) == "" {
			reason = policy.Reason
		}
		if strings.TrimSpace(reason) == "" {
			reason = fmt.Sprintf("Tool %q requires human-in-the-loop approval", call.Name)
		}
		return req, reason, policy
	}
	if policy.RequireApproval {
		reason := strings.TrimSpace(policy.Reason)
		if reason == "" {
			reason = fmt.Sprintf("Tool %q requires human-in-the-loop approval", call.Name)
		}
		return true, reason, policy
	}
	return false, "", policy
}

// Execute invokes a single ToolCall against r with panic recovery and timeout protection.
func (r *ToolRegistry) Execute(ctx context.Context, call ToolCall, timeout time.Duration) Step {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	return executeSingleToolSafely(ctx, r, call, timeout)
}

// Merge copies all tools and approval policies from other into r.
func (r *ToolRegistry) Merge(other *ToolRegistry) {
	if r == nil || other == nil {
		return
	}
	other.mu.RLock()
	specs := slices.Clone(other.specs)
	handlers := make(map[string]ToolHandler, len(other.handlers))
	for k, v := range other.handlers {
		handlers[k] = v
	}
	policies := make(map[string]ToolApprovalPolicy, len(other.policies))
	for k, v := range other.policies {
		policies[k] = v
	}
	other.mu.RUnlock()

	for _, spec := range specs {
		if h, ok := handlers[spec.Name]; ok {
			r.Register(spec, h)
		}
		if pol, ok := policies[spec.Name]; ok {
			r.SetApprovalPolicy(spec.Name, pol)
		}
	}
}

// Clone returns a shallow copy of r including its registered ToolSpecs, handlers, and approval policies.
func (r *ToolRegistry) Clone() *ToolRegistry {
	out := NewToolRegistry()
	if r != nil {
		out.Merge(r)
	}
	return out
}

// RegisterTool binds a strongly typed Go function fn(ctx, In) (Out, error) into r, automatically
// deriving its JSON Schema draft-2020-12 Parameters via SchemaFor[In]().
func RegisterTool[In, Out any](r *ToolRegistry, name, description string, fn func(ctx context.Context, input In) (Out, error)) error {
	if r == nil || strings.TrimSpace(name) == "" || fn == nil {
		return ErrInvalidRequest
	}
	schema, err := SchemaFor[In]()
	if err != nil {
		return err
	}
	r.Register(ToolSpec{
		Name:        strings.TrimSpace(name),
		Description: strings.TrimSpace(description),
		Parameters:  schema,
	}, func(ctx context.Context, rawArgs json.RawMessage) (any, error) {
		var in In
		if len(rawArgs) > 0 && string(rawArgs) != "null" {
			if err := json.Unmarshal(rawArgs, &in); err != nil {
				return nil, fmt.Errorf("invalid arguments for tool %s: %w", name, err)
			}
		}
		return fn(ctx, in)
	})
	return nil
}

// RegisterApprovedTool binds a strongly typed Go function fn(ctx, In) (Out, error) into r with a human-in-the-loop ToolApprovalPolicy.
func RegisterApprovedTool[In, Out any](r *ToolRegistry, name, description string, policy ToolApprovalPolicy, fn func(ctx context.Context, input In) (Out, error)) error {
	if err := RegisterTool(r, name, description, fn); err != nil {
		return err
	}
	r.SetApprovalPolicy(name, policy)
	return nil
}

// PendingApproval represents a human-in-the-loop approval gate pausing an AgentRunState.
type PendingApproval struct {
	ApprovalID        string          `json:"approval_id"`
	RunID             string          `json:"run_id"`
	GraphID           string          `json:"graph_id"`
	NodeID            string          `json:"node_id"`
	Kind              string          `json:"kind"` // "tool_call" or "node_gate"
	ToolCall          *ToolCall       `json:"tool_call,omitempty"`
	Reason            string          `json:"reason"`
	Status            string          `json:"status"` // "pending", "approved", "rejected"
	RejectBehavior    string          `json:"reject_behavior,omitempty"`
	Reviewer          string          `json:"reviewer,omitempty"`
	Comment           string          `json:"comment,omitempty"`
	ModifiedArguments json.RawMessage `json:"modified_arguments,omitempty"`
	CreatedAt         time.Time       `json:"created_at"`
	DecidedAt         *time.Time      `json:"decided_at,omitempty"`
}

// ApprovalDecision submits a human operator's approval or rejection for a paused AgentRunState.
type ApprovalDecision struct {
	RunID             string          `json:"run_id"`
	ApprovalID        string          `json:"approval_id,omitempty"`
	Approved          bool            `json:"approved"`
	Reviewer          string          `json:"reviewer,omitempty"`
	Comment           string          `json:"comment,omitempty"`
	ModifiedArguments json.RawMessage `json:"modified_arguments,omitempty"`
}

// AgentTraceEvent represents a single streaming thought, text delta, tool call, tool result,
// approval gate, or checkpoint event emitted during an AgentGraph execution.
type AgentTraceEvent struct {
	Sequence   uint64              `json:"sequence"`
	RunID      string              `json:"run_id"`
	GraphID    string              `json:"graph_id"`
	TenantID   string              `json:"tenant_id,omitempty"`
	NodeID     string              `json:"node_id,omitempty"`
	Type       AgentTraceEventType `json:"type"`
	Delta      string              `json:"delta,omitempty"`
	Thought    string              `json:"thought,omitempty"`
	Signature  string              `json:"signature,omitempty"`
	ToolCall   *ToolCall           `json:"tool_call,omitempty"`
	ToolResult *ToolResult         `json:"tool_result,omitempty"`
	Approval   *PendingApproval    `json:"approval,omitempty"`
	Revision   uint64              `json:"revision"`
	Status     AgentRunStatus      `json:"status"`
	Memory     map[string]any      `json:"memory,omitempty"`
	Usage      *Usage              `json:"usage,omitempty"`
	Error      string              `json:"error,omitempty"`
	Timestamp  time.Time           `json:"timestamp"`
}

// AgentRunState holds the complete, serializable, checkpointed state of a stateful agent workflow run.
type AgentRunState struct {
	RunID             string            `json:"run_id"`
	GraphID           string            `json:"graph_id"`
	TenantID          string            `json:"tenant_id,omitempty"`
	Status            AgentRunStatus    `json:"status"`
	CurrentNode       string            `json:"current_node"`
	NextNode          string            `json:"next_node,omitempty"`
	Revision          uint64            `json:"revision"`
	StepCount         int               `json:"step_count"`
	TurnCount         int               `json:"turn_count"`
	Prompt            string            `json:"prompt"`
	FinalOutput       string            `json:"final_output"`
	Memory            map[string]any    `json:"memory"`
	Steps             []Step            `json:"steps"`
	VisitedNodes      []string          `json:"visited_nodes"`
	PendingApprovals  []PendingApproval `json:"pending_approvals,omitempty"`
	ApprovalHistory   []PendingApproval `json:"approval_history,omitempty"`
	PendingToolCalls  []ToolCall        `json:"pending_tool_calls,omitempty"`
	TraceLog          []AgentTraceEvent `json:"trace_log,omitempty"`
	Usage             Usage             `json:"usage"`
	Error             string            `json:"error,omitempty"`
	CreatedAt         time.Time         `json:"created_at"`
	UpdatedAt         time.Time         `json:"updated_at"`
}

func cloneToolCallPtr(tc *ToolCall) *ToolCall {
	if tc == nil {
		return nil
	}
	cp := *tc
	cp.Arguments = slices.Clone(tc.Arguments)
	return &cp
}

func cloneToolResultPtr(tr *ToolResult) *ToolResult {
	if tr == nil {
		return nil
	}
	cp := *tr
	cp.Content = slices.Clone(tr.Content)
	return &cp
}

func clonePendingApproval(pa PendingApproval) PendingApproval {
	cp := pa
	cp.ToolCall = cloneToolCallPtr(pa.ToolCall)
	cp.ModifiedArguments = slices.Clone(pa.ModifiedArguments)
	if pa.DecidedAt != nil {
		t := *pa.DecidedAt
		cp.DecidedAt = &t
	}
	return cp
}

func cloneMemoryAny(v any) any {
	switch tv := v.(type) {
	case nil, string, bool, int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64, float32, float64, json.Number, time.Time:
		return tv
	case []string:
		return slices.Clone(tv)
	case []byte:
		return slices.Clone(tv)
	case json.RawMessage:
		return slices.Clone(tv)
	case []any:
		out := make([]any, len(tv))
		for i, elem := range tv {
			out[i] = cloneMemoryAny(elem)
		}
		return out
	case map[string]string:
		out := make(map[string]string, len(tv))
		for k, val := range tv {
			out[k] = val
		}
		return out
	case map[string]any:
		return cloneMemoryMap(tv)
	default:
		raw, err := json.Marshal(tv)
		if err != nil {
			return tv
		}
		var decoded any
		if err := json.Unmarshal(raw, &decoded); err != nil {
			return tv
		}
		return decoded
	}
}

func cloneMemoryMap(src map[string]any) map[string]any {
	out := make(map[string]any, len(src))
	for k, v := range src {
		out[k] = cloneMemoryAny(v)
	}
	return out
}

// Clone returns a deep JSON-safe copy of s without marshaling the entire struct to JSON.
func (s *AgentRunState) Clone() *AgentRunState {
	if s == nil {
		return nil
	}
	out := *s
	out.Memory = cloneMemoryMap(s.Memory)

	if len(s.Steps) > 0 {
		out.Steps = make([]Step, len(s.Steps))
		for i, st := range s.Steps {
			stCopy := st
			stCopy.FunctionCall = cloneToolCallPtr(st.FunctionCall)
			stCopy.FunctionResult = cloneToolResultPtr(st.FunctionResult)
			out.Steps[i] = stCopy
		}
	} else if s.Steps != nil {
		out.Steps = []Step{}
	}

	if s.VisitedNodes != nil {
		out.VisitedNodes = slices.Clone(s.VisitedNodes)
	}
	if len(s.PendingApprovals) > 0 {
		out.PendingApprovals = make([]PendingApproval, len(s.PendingApprovals))
		for i, pa := range s.PendingApprovals {
			out.PendingApprovals[i] = clonePendingApproval(pa)
		}
	}
	if len(s.ApprovalHistory) > 0 {
		out.ApprovalHistory = make([]PendingApproval, len(s.ApprovalHistory))
		for i, pa := range s.ApprovalHistory {
			out.ApprovalHistory[i] = clonePendingApproval(pa)
		}
	}
	if len(s.PendingToolCalls) > 0 {
		out.PendingToolCalls = make([]ToolCall, len(s.PendingToolCalls))
		for i, tc := range s.PendingToolCalls {
			out.PendingToolCalls[i] = ToolCall{
				ID:        tc.ID,
				Name:      tc.Name,
				Arguments: slices.Clone(tc.Arguments),
			}
		}
	}
	if len(s.TraceLog) > 0 {
		out.TraceLog = make([]AgentTraceEvent, len(s.TraceLog))
		for i, ev := range s.TraceLog {
			evCopy := ev
			evCopy.ToolCall = cloneToolCallPtr(ev.ToolCall)
			evCopy.ToolResult = cloneToolResultPtr(ev.ToolResult)
			if ev.Approval != nil {
				ap := clonePendingApproval(*ev.Approval)
				evCopy.Approval = &ap
			}
			if ev.Memory != nil {
				evCopy.Memory = cloneMemoryMap(ev.Memory)
			}
			if ev.Usage != nil {
				u := *ev.Usage
				evCopy.Usage = &u
			}
			out.TraceLog[i] = evCopy
		}
	}
	return &out
}

// AgentCheckpoint represents a durable point-in-time snapshot of an AgentRunState.
type AgentCheckpoint struct {
	CheckpointID string        `json:"checkpoint_id"`
	RunID        string        `json:"run_id"`
	GraphID      string        `json:"graph_id"`
	TenantID     string        `json:"tenant_id,omitempty"`
	Revision     uint64        `json:"revision"`
	NodeID       string        `json:"node_id"`
	Reason       string        `json:"reason"`
	State        AgentRunState `json:"state"`
	CreatedAt    time.Time     `json:"created_at"`
}

// CheckpointStore persists and loads durable agent run states and historical checkpoints.
type CheckpointStore interface {
	SaveCheckpoint(ctx context.Context, cp AgentCheckpoint) error
	LoadLatestRunState(ctx context.Context, runID string) (*AgentRunState, error)
	LoadCheckpoint(ctx context.Context, runID string, revision uint64) (*AgentCheckpoint, error)
	ListCheckpoints(ctx context.Context, runID string) ([]AgentCheckpoint, error)
	ListRuns(ctx context.Context, graphID string) ([]AgentRunState, error)
}

// MemoryCheckpointStore is a thread-safe in-memory CheckpointStore for standalone agent workflows.
type MemoryCheckpointStore struct {
	mu          sync.RWMutex
	runs        map[string]AgentRunState
	checkpoints map[string][]AgentCheckpoint
}

// NewMemoryCheckpointStore creates a new in-memory CheckpointStore.
func NewMemoryCheckpointStore() *MemoryCheckpointStore {
	return &MemoryCheckpointStore{
		runs:        make(map[string]AgentRunState),
		checkpoints: make(map[string][]AgentCheckpoint),
	}
}

func (s *MemoryCheckpointStore) SaveCheckpoint(_ context.Context, cp AgentCheckpoint) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cloned := cp.State.Clone()
	cp.State = *cloned
	s.runs[cp.RunID] = *cloned
	list := s.checkpoints[cp.RunID]
	replaced := false
	for i := range list {
		if list[i].Revision == cp.Revision {
			list[i] = cp
			replaced = true
			break
		}
	}
	if !replaced {
		list = append(list, cp)
		sort.Slice(list, func(i, j int) bool { return list[i].Revision < list[j].Revision })
	}
	s.checkpoints[cp.RunID] = list
	return nil
}

func (s *MemoryCheckpointStore) LoadLatestRunState(_ context.Context, runID string) (*AgentRunState, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st, ok := s.runs[strings.TrimSpace(runID)]
	if !ok {
		return nil, ErrAgentRunNotFound
	}
	return st.Clone(), nil
}

func (s *MemoryCheckpointStore) LoadCheckpoint(_ context.Context, runID string, revision uint64) (*AgentCheckpoint, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	list := s.checkpoints[strings.TrimSpace(runID)]
	for i := range list {
		if list[i].Revision == revision {
			cp := list[i]
			cp.State = *cp.State.Clone()
			return &cp, nil
		}
	}
	return nil, ErrAgentRunNotFound
}

func (s *MemoryCheckpointStore) ListCheckpoints(_ context.Context, runID string) ([]AgentCheckpoint, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	list := s.checkpoints[strings.TrimSpace(runID)]
	out := make([]AgentCheckpoint, len(list))
	for i := range list {
		out[i] = list[i]
		out[i].State = *list[i].State.Clone()
	}
	return out, nil
}

func (s *MemoryCheckpointStore) ListRuns(_ context.Context, graphID string) ([]AgentRunState, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	graphID = strings.TrimSpace(graphID)
	out := make([]AgentRunState, 0, len(s.runs))
	for _, st := range s.runs {
		if graphID == "" || st.GraphID == graphID {
			out = append(out, *st.Clone())
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	return out, nil
}

// AgentNode defines one execution vertex in a multi-step AgentGraph.
type AgentNode struct {
	ID                 string
	Kind               AgentNodeKind
	Description        string
	Provider           string
	Model              string
	SystemInstruction  string
	ThinkingLevel      string
	PromptBuilder      func(ctx context.Context, state *AgentRunState) string
	Tools              *ToolRegistry
	ToolName           string
	ToolArgsBuilder    func(ctx context.Context, state *AgentRunState) (json.RawMessage, error)
	MaxToolTurns       int
	MaxToolConcurrency int
	PerToolTimeout     time.Duration
	DeadlineReserve    time.Duration
	StoreOutputKey     string
	RequireApproval    bool
	ApprovalReason     string
	RejectBehavior     string
	Handler            func(ctx context.Context, state *AgentRunState, emit func(AgentTraceEvent)) (nextNode string, err error)
}

// AgentEdgeCondition dynamically selects the next node ID given the current AgentRunState.
type AgentEdgeCondition func(ctx context.Context, state *AgentRunState) string

// AgentGraph defines a stateful, multi-step directed graph (supporting cycles, tool loops, and human approval gates).
type AgentGraph struct {
	mu               sync.RWMutex
	id               string
	description      string
	entryPoint       string
	maxSteps         int
	defaultProvider  string
	defaultModel     string
	systemPrompt     string
	tools            *ToolRegistry
	nodes            map[string]AgentNode
	nodeOrder        []string
	staticEdges      map[string]string
	conditionalEdges map[string]AgentEdgeCondition
}

// NewAgentGraph creates a new stateful AgentGraph with the given ID.
func NewAgentGraph(id string) *AgentGraph {
	clean := strings.TrimSpace(id)
	if clean == "" {
		clean = "default-agent"
	}
	return &AgentGraph{
		id:               clean,
		maxSteps:         24,
		tools:            NewToolRegistry(),
		nodes:            make(map[string]AgentNode),
		staticEdges:      make(map[string]string),
		conditionalEdges: make(map[string]AgentEdgeCondition),
	}
}

// ID returns the graph's unique identifier.
func (g *AgentGraph) ID() string {
	return g.id
}

// SetDescription sets a human-readable description on g.
func (g *AgentGraph) SetDescription(desc string) *AgentGraph {
	g.mu.Lock()
	g.description = strings.TrimSpace(desc)
	g.mu.Unlock()
	return g
}

// Description returns the graph's description.
func (g *AgentGraph) Description() string {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.description
}

// SetMaxSteps configures the maximum node transitions permitted in a single run (default 24).
func (g *AgentGraph) SetMaxSteps(max int) *AgentGraph {
	if max > 0 {
		g.mu.Lock()
		g.maxSteps = max
		g.mu.Unlock()
	}
	return g
}

// SetDefaults configures default provider, model, and system prompt for LLM nodes on g.
func (g *AgentGraph) SetDefaults(provider, model, systemInstruction string) *AgentGraph {
	g.mu.Lock()
	g.defaultProvider = strings.TrimSpace(provider)
	g.defaultModel = strings.TrimSpace(model)
	g.systemPrompt = strings.TrimSpace(systemInstruction)
	g.mu.Unlock()
	return g
}

// Tools returns the graph-wide ToolRegistry available to all LLM and Tool nodes.
func (g *AgentGraph) Tools() *ToolRegistry {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.tools
}

// SetTools replaces or merges a ToolRegistry onto g.
func (g *AgentGraph) SetTools(reg *ToolRegistry) *AgentGraph {
	if reg == nil {
		return g
	}
	g.mu.Lock()
	g.tools = reg
	g.mu.Unlock()
	return g
}

// AddNode adds or replaces a node in g. The first added node automatically becomes the entry point if unset.
func (g *AgentGraph) AddNode(node AgentNode) *AgentGraph {
	id := strings.TrimSpace(node.ID)
	if id == "" {
		return g
	}
	node.ID = id
	if node.Kind == "" {
		if node.Handler != nil {
			node.Kind = NodeKindCustom
		} else {
			node.Kind = NodeKindLLM
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, exists := g.nodes[id]; !exists {
		g.nodeOrder = append(g.nodeOrder, id)
	}
	g.nodes[id] = node
	if g.entryPoint == "" {
		g.entryPoint = id
	}
	return g
}

// SetEntryPoint sets the starting node ID for g.
func (g *AgentGraph) SetEntryPoint(nodeID string) *AgentGraph {
	g.mu.Lock()
	g.entryPoint = strings.TrimSpace(nodeID)
	g.mu.Unlock()
	return g
}

// AddEdge adds a deterministic transition from -> to (use AgentEndNode or "" to terminate).
func (g *AgentGraph) AddEdge(from, to string) *AgentGraph {
	from = strings.TrimSpace(from)
	to = strings.TrimSpace(to)
	if to == "" {
		to = AgentEndNode
	}
	g.mu.Lock()
	g.staticEdges[from] = to
	g.mu.Unlock()
	return g
}

// AddConditionalEdge registers a dynamic routing function determining the next node after from.
func (g *AgentGraph) AddConditionalEdge(from string, cond AgentEdgeCondition) *AgentGraph {
	from = strings.TrimSpace(from)
	if from == "" || cond == nil {
		return g
	}
	g.mu.Lock()
	g.conditionalEdges[from] = cond
	g.mu.Unlock()
	return g
}

// NodeNames returns all node IDs in registration order.
func (g *AgentGraph) NodeNames() []string {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return slices.Clone(g.nodeOrder)
}

// AgentRunRequest configures a new or resumed execution of an AgentGraph.
type AgentRunRequest struct {
	RunID         string                  `json:"run_id,omitempty"`
	GraphID       string                  `json:"graph_id"`
	TenantID      string                  `json:"tenant_id,omitempty"`
	Prompt        string                  `json:"prompt"`
	InitialMemory map[string]any          `json:"initial_memory,omitempty"`
	Steps         []Step                  `json:"steps,omitempty"`
	OnTrace       func(AgentTraceEvent)   `json:"-"`
}

// AgentRunner coordinates AgentGraph registration, durable checkpointing, human-in-the-loop
// approval gates, and live trace streaming.
type AgentRunner struct {
	mu          sync.RWMutex
	client      *Client
	store       CheckpointStore
	graphs      map[string]*AgentGraph
	subscribers map[uint64]agentTraceSubscriber
	nextSubID   atomic.Uint64
	nextSeq     atomic.Uint64
}

type agentTraceSubscriber struct {
	runID string // "" matches all runs
	fn    func(AgentTraceEvent)
}

// NewAgentRunner creates an AgentRunner backed by client and store (defaults to NewMemoryCheckpointStore if nil).
func NewAgentRunner(client *Client, store CheckpointStore) *AgentRunner {
	if store == nil {
		store = NewMemoryCheckpointStore()
	}
	return &AgentRunner{
		client:      client,
		store:       store,
		graphs:      make(map[string]*AgentGraph),
		subscribers: make(map[uint64]agentTraceSubscriber),
	}
}

// SetCheckpointStore swaps the backing CheckpointStore (e.g., to bind a persistent store.DB).
func (r *AgentRunner) SetCheckpointStore(store CheckpointStore) {
	if r == nil || store == nil {
		return
	}
	r.mu.Lock()
	r.store = store
	r.mu.Unlock()
}

// CheckpointStore returns the active CheckpointStore.
func (r *AgentRunner) CheckpointStore() CheckpointStore {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.store
}

// RegisterGraph registers an AgentGraph on r.
func (r *AgentRunner) RegisterGraph(g *AgentGraph) {
	if r == nil || g == nil || strings.TrimSpace(g.ID()) == "" {
		return
	}
	r.mu.Lock()
	r.graphs[g.ID()] = g
	r.mu.Unlock()
}

// Graph retrieves a registered AgentGraph by ID.
func (r *AgentRunner) Graph(id string) (*AgentGraph, bool) {
	if r == nil {
		return nil, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	g, ok := r.graphs[strings.TrimSpace(id)]
	return g, ok
}

// GraphIDs returns sorted IDs of all registered AgentGraphs.
func (r *AgentRunner) GraphIDs() []string {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	ids := make([]string, 0, len(r.graphs))
	for k := range r.graphs {
		ids = append(ids, k)
	}
	sort.Strings(ids)
	return ids
}

// Subscribe traces all AgentTraceEvents for runID (or all runs if runID == "").
func (r *AgentRunner) Subscribe(runID string, fn func(AgentTraceEvent)) (unsubscribe func()) {
	if r == nil || fn == nil {
		return func() {}
	}
	id := r.nextSubID.Add(1)
	r.mu.Lock()
	r.subscribers[id] = agentTraceSubscriber{
		runID: strings.TrimSpace(runID),
		fn:    fn,
	}
	r.mu.Unlock()
	return func() {
		r.mu.Lock()
		delete(r.subscribers, id)
		r.mu.Unlock()
	}
}

// PrepareRun initializes and persists an initial AgentRunState (Status = AgentStatusPending)
// before background queue execution begins so callers immediately receive a durable RunID.
func (r *AgentRunner) PrepareRun(ctx context.Context, req AgentRunRequest) (*AgentRunState, error) {
	if r == nil {
		return nil, ErrInvalidRequest
	}
	graph, ok := r.Graph(req.GraphID)
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrAgentGraphNotFound, req.GraphID)
	}
	graph.mu.RLock()
	entry := graph.entryPoint
	graph.mu.RUnlock()
	if entry == "" {
		return nil, fmt.Errorf("%w: empty entry point on graph %s", ErrAgentNodeNotFound, req.GraphID)
	}

	runID := strings.TrimSpace(req.RunID)
	if runID == "" {
		runID = newAgentID("run")
	}
	now := time.Now().UTC()
	mem := make(map[string]any, len(req.InitialMemory))
	for k, v := range req.InitialMemory {
		mem[k] = v
	}
	steps := slices.Clone(req.Steps)
	if strings.TrimSpace(req.Prompt) != "" {
		steps = append(steps, Step{
			Type: StepUserInput,
			Text: req.Prompt,
		})
	}
	state := &AgentRunState{
		RunID:        runID,
		GraphID:      graph.ID(),
		TenantID:     strings.TrimSpace(req.TenantID),
		Status:       AgentStatusPending,
		CurrentNode:  entry,
		Revision:     1,
		Prompt:       req.Prompt,
		Memory:       mem,
		Steps:        steps,
		VisitedNodes: []string{},
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := r.saveCheckpoint(ctx, state, entry, "init", req.OnTrace); err != nil {
		return nil, err
	}
	return state.Clone(), nil
}

// Run executes (or resumes) an AgentRunRequest synchronously until completion or until a
// human-in-the-loop approval gate pauses execution (returning AgentStatusWaitingApproval).
func (r *AgentRunner) Run(ctx context.Context, req AgentRunRequest) (*AgentRunState, error) {
	if r == nil {
		return nil, ErrInvalidRequest
	}
	graph, ok := r.Graph(req.GraphID)
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrAgentGraphNotFound, req.GraphID)
	}

	var state *AgentRunState
	if strings.TrimSpace(req.RunID) != "" {
		existing, err := r.CheckpointStore().LoadLatestRunState(ctx, req.RunID)
		if err == nil && existing != nil {
			state = existing
			for k, v := range req.InitialMemory {
				if state.Memory == nil {
					state.Memory = make(map[string]any)
				}
				state.Memory[k] = v
			}
			if state.Prompt == "" && req.Prompt != "" {
				state.Prompt = req.Prompt
			}
		}
	}
	if state == nil {
		var err error
		state, err = r.PrepareRun(ctx, req)
		if err != nil {
			return nil, err
		}
	}

	return r.driveGraph(ctx, graph, state, false, req.OnTrace)
}

// SubmitApproval applies a human-in-the-loop ApprovalDecision to a paused AgentRunState and
// automatically resumes execution of the graph.
func (r *AgentRunner) SubmitApproval(ctx context.Context, decision ApprovalDecision, onTrace func(AgentTraceEvent)) (*AgentRunState, error) {
	if r == nil || strings.TrimSpace(decision.RunID) == "" {
		return nil, ErrInvalidRequest
	}
	state, err := r.CheckpointStore().LoadLatestRunState(ctx, decision.RunID)
	if err != nil {
		return nil, err
	}
	if state.Status != AgentStatusWaitingApproval || len(state.PendingApprovals) == 0 {
		return state, ErrAgentRunNotWaitingApproval
	}
	graph, ok := r.Graph(state.GraphID)
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrAgentGraphNotFound, state.GraphID)
	}

	idx := -1
	targetID := strings.TrimSpace(decision.ApprovalID)
	for i := range state.PendingApprovals {
		if state.PendingApprovals[i].Status == "pending" && (targetID == "" || state.PendingApprovals[i].ApprovalID == targetID) {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil, ErrAgentApprovalNotFound
	}

	now := time.Now().UTC()
	pa := state.PendingApprovals[idx]
	pa.Reviewer = strings.TrimSpace(decision.Reviewer)
	pa.Comment = strings.TrimSpace(decision.Comment)
	pa.DecidedAt = &now
	if len(decision.ModifiedArguments) > 0 {
		pa.ModifiedArguments = decision.ModifiedArguments
	}
	if decision.Approved {
		pa.Status = "approved"
	} else {
		pa.Status = "rejected"
	}
	state.PendingApprovals = append(state.PendingApprovals[:idx], state.PendingApprovals[idx+1:]...)
	state.ApprovalHistory = append(state.ApprovalHistory, pa)
	state.UpdatedAt = now

	paCopy := pa
	r.emitTrace(state, pa.NodeID, AgentTraceEvent{
		Type:     TraceApprovalResolved,
		Approval: &paCopy,
	}, onTrace)

	graph.mu.RLock()
	node, nodeExists := graph.nodes[pa.NodeID]
	graph.mu.RUnlock()
	if !nodeExists {
		return nil, fmt.Errorf("%w: %s", ErrAgentNodeNotFound, pa.NodeID)
	}
	registry := r.effectiveRegistry(graph, node)

	if pa.Kind == "tool_call" && pa.ToolCall != nil {
		tc := *pa.ToolCall
		if decision.Approved {
			if len(decision.ModifiedArguments) > 0 {
				tc.Arguments = decision.ModifiedArguments
				for i := len(state.Steps) - 1; i >= 0; i-- {
					if state.Steps[i].Type == StepFunctionCall && state.Steps[i].FunctionCall != nil && state.Steps[i].FunctionCall.ID == tc.ID {
						state.Steps[i].FunctionCall.Arguments = decision.ModifiedArguments
						break
					}
				}
			}
			resStep := registry.Execute(ctx, tc, node.PerToolTimeout)
			state.Steps = append(state.Steps, resStep)
			state.recordToolResultInMemory(tc.Name, resStep.FunctionResult)
			r.emitTrace(state, node.ID, AgentTraceEvent{
				Type:       TraceToolResult,
				ToolCall:   &tc,
				ToolResult: resStep.FunctionResult,
			}, onTrace)
		} else {
			if strings.EqualFold(pa.RejectBehavior, "abort") {
				state.Status = AgentStatusFailed
				reason := pa.Comment
				if reason == "" {
					reason = "rejected by reviewer"
				}
				state.Error = fmt.Sprintf("%s: %s", ErrAgentApprovalRejected.Error(), reason)
				_ = r.saveCheckpoint(ctx, state, node.ID, "failed", onTrace)
				r.emitTrace(state, node.ID, AgentTraceEvent{
					Type:  TraceRunFailed,
					Error: state.Error,
				}, onTrace)
				return state.Clone(), ErrAgentApprovalRejected
			}
			rejPayload, _ := json.Marshal(map[string]any{
				"error":    "tool execution rejected by human-in-the-loop reviewer",
				"tool":     tc.Name,
				"reviewer": pa.Reviewer,
				"comment":  pa.Comment,
			})
			rejRes := &ToolResult{
				CallID:  tc.ID,
				Name:    tc.Name,
				Content: rejPayload,
				IsError: true,
			}
			state.Steps = append(state.Steps, Step{
				Type:           StepFunctionResult,
				FunctionResult: rejRes,
			})
			state.Memory["last_rejected_tool"] = tc.Name
			r.emitTrace(state, node.ID, AgentTraceEvent{
				Type:       TraceToolResult,
				ToolCall:   &tc,
				ToolResult: rejRes,
			}, onTrace)
		}

		// Process any remaining PendingToolCalls from the same turn.
		for len(state.PendingToolCalls) > 0 {
			nextTC := state.PendingToolCalls[0]
			state.PendingToolCalls = state.PendingToolCalls[1:]
			reqApp, reason, pol := registry.ShouldRequireApproval(ctx, nextTC, state.Memory)
			if reqApp {
				newPA := PendingApproval{
					ApprovalID:     newAgentID("apr"),
					RunID:          state.RunID,
					GraphID:        state.GraphID,
					NodeID:         node.ID,
					Kind:           "tool_call",
					ToolCall:       &nextTC,
					Reason:         reason,
					Status:         "pending",
					RejectBehavior: pol.RejectBehavior,
					CreatedAt:      time.Now().UTC(),
				}
				state.PendingApprovals = append(state.PendingApprovals, newPA)
				state.Status = AgentStatusWaitingApproval
				r.emitTrace(state, node.ID, AgentTraceEvent{
					Type:     TraceApprovalRequired,
					ToolCall: &nextTC,
					Approval: &newPA,
				}, onTrace)
				_ = r.saveCheckpoint(ctx, state, node.ID, "waiting_approval", onTrace)
				return state.Clone(), nil
			}
			resStep := registry.Execute(ctx, nextTC, node.PerToolTimeout)
			state.Steps = append(state.Steps, resStep)
			state.recordToolResultInMemory(nextTC.Name, resStep.FunctionResult)
			r.emitTrace(state, node.ID, AgentTraceEvent{
				Type:       TraceToolResult,
				ToolCall:   &nextTC,
				ToolResult: resStep.FunctionResult,
			}, onTrace)
		}

		state.Status = AgentStatusRunning
		_ = r.saveCheckpoint(ctx, state, node.ID, "approval_resolved", onTrace)
		// If the paused node was a NodeKindTool, advance to the next node; if NodeKindLLM, continue its LLM loop.
		resumingMidLLM := node.Kind == NodeKindLLM
		if !resumingMidLLM {
			state.CurrentNode = r.resolveNextNode(ctx, graph, node.ID, "", state)
		}
		return r.driveGraph(ctx, graph, state, resumingMidLLM, onTrace)
	}

	// Node-level gate approval ("node_gate")
	if !decision.Approved {
		state.Status = AgentStatusFailed
		reason := pa.Comment
		if reason == "" {
			reason = "approval gate rejected"
		}
		state.Error = fmt.Sprintf("%s: %s", ErrAgentApprovalRejected.Error(), reason)
		_ = r.saveCheckpoint(ctx, state, node.ID, "failed", onTrace)
		r.emitTrace(state, node.ID, AgentTraceEvent{
			Type:  TraceRunFailed,
			Error: state.Error,
		}, onTrace)
		return state.Clone(), ErrAgentApprovalRejected
	}

	state.Status = AgentStatusRunning
	if state.Memory == nil {
		state.Memory = make(map[string]any)
	}
	state.Memory["approved:"+node.ID] = true
	if pa.Comment != "" {
		state.Memory["approval_comment:"+node.ID] = pa.Comment
	}
	_ = r.saveCheckpoint(ctx, state, node.ID, "approval_resolved", onTrace)
	if node.Kind == NodeKindApprovalGate {
		state.CurrentNode = r.resolveNextNode(ctx, graph, node.ID, "", state)
	}
	return r.driveGraph(ctx, graph, state, true, onTrace)
}

func (r *AgentRunner) driveGraph(ctx context.Context, graph *AgentGraph, state *AgentRunState, skipNodeGateOnFirst bool, onTrace func(AgentTraceEvent)) (*AgentRunState, error) {
	if state.Memory == nil {
		state.Memory = make(map[string]any)
	}
	state.Status = AgentStatusRunning
	state.Error = ""
	r.emitTrace(state, state.CurrentNode, AgentTraceEvent{
		Type: TraceRunStarted,
	}, onTrace)

	graph.mu.RLock()
	maxSteps := graph.maxSteps
	graph.mu.RUnlock()
	if maxSteps <= 0 {
		maxSteps = 24
	}

	firstIteration := true
	for state.StepCount < maxSteps {
		if err := ctx.Err(); err != nil {
			state.Status = AgentStatusCancelled
			state.Error = err.Error()
			_ = r.saveCheckpoint(ctx, state, state.CurrentNode, "cancelled", onTrace)
			return state.Clone(), err
		}

		currID := strings.TrimSpace(state.CurrentNode)
		if currID == "" || currID == AgentEndNode {
			state.CurrentNode = AgentEndNode
			state.Status = AgentStatusCompleted
			_ = r.saveCheckpoint(ctx, state, AgentEndNode, "completed", onTrace)
			r.emitTrace(state, AgentEndNode, AgentTraceEvent{
				Type:  TraceRunCompleted,
				Usage: &state.Usage,
			}, onTrace)
			return state.Clone(), nil
		}

		graph.mu.RLock()
		node, ok := graph.nodes[currID]
		graph.mu.RUnlock()
		if !ok {
			state.Status = AgentStatusFailed
			state.Error = fmt.Sprintf("%s: %s", ErrAgentNodeNotFound.Error(), currID)
			_ = r.saveCheckpoint(ctx, state, currID, "failed", onTrace)
			r.emitTrace(state, currID, AgentTraceEvent{
				Type:  TraceRunFailed,
				Error: state.Error,
			}, onTrace)
			return state.Clone(), fmt.Errorf("%w: %s", ErrAgentNodeNotFound, currID)
		}

		resumingNode := firstIteration && skipNodeGateOnFirst
		firstIteration = false

		if !resumingNode {
			state.VisitedNodes = append(state.VisitedNodes, node.ID)
			r.emitTrace(state, node.ID, AgentTraceEvent{
				Type: TraceNodeStarted,
			}, onTrace)

			if node.Kind == NodeKindApprovalGate || node.RequireApproval {
				reason := strings.TrimSpace(node.ApprovalReason)
				if reason == "" {
					reason = fmt.Sprintf("Approval gate %q requires human confirmation", node.ID)
				}
				pa := PendingApproval{
					ApprovalID:     newAgentID("apr"),
					RunID:          state.RunID,
					GraphID:        state.GraphID,
					NodeID:         node.ID,
					Kind:           "node_gate",
					Reason:         reason,
					Status:         "pending",
					RejectBehavior: node.RejectBehavior,
					CreatedAt:      time.Now().UTC(),
				}
				state.PendingApprovals = append(state.PendingApprovals, pa)
				state.Status = AgentStatusWaitingApproval
				r.emitTrace(state, node.ID, AgentTraceEvent{
					Type:     TraceApprovalRequired,
					Approval: &pa,
				}, onTrace)
				_ = r.saveCheckpoint(ctx, state, node.ID, "waiting_approval", onTrace)
				return state.Clone(), nil
			}
		}

		explicitNext, paused, execErr := r.executeNode(ctx, graph, node, state, resumingNode, onTrace)
		if execErr != nil {
			state.Status = AgentStatusFailed
			state.Error = execErr.Error()
			_ = r.saveCheckpoint(ctx, state, node.ID, "failed", onTrace)
			r.emitTrace(state, node.ID, AgentTraceEvent{
				Type:  TraceRunFailed,
				Error: state.Error,
			}, onTrace)
			return state.Clone(), execErr
		}
		if paused {
			return state.Clone(), nil
		}

		state.StepCount++
		nextNode := r.resolveNextNode(ctx, graph, node.ID, explicitNext, state)
		state.NextNode = nextNode
		r.emitTrace(state, node.ID, AgentTraceEvent{
			Type: TraceNodeCompleted,
		}, onTrace)
		state.CurrentNode = nextNode
		_ = r.saveCheckpoint(ctx, state, node.ID, "node_completed", onTrace)

		if nextNode == AgentEndNode {
			state.Status = AgentStatusCompleted
			_ = r.saveCheckpoint(ctx, state, AgentEndNode, "completed", onTrace)
			r.emitTrace(state, AgentEndNode, AgentTraceEvent{
				Type:  TraceRunCompleted,
				Usage: &state.Usage,
			}, onTrace)
			return state.Clone(), nil
		}
	}

	state.Status = AgentStatusFailed
	state.Error = ErrAgentMaxStepsExceeded.Error()
	_ = r.saveCheckpoint(ctx, state, state.CurrentNode, "failed", onTrace)
	r.emitTrace(state, state.CurrentNode, AgentTraceEvent{
		Type:  TraceRunFailed,
		Error: state.Error,
	}, onTrace)
	return state.Clone(), ErrAgentMaxStepsExceeded
}

func (r *AgentRunner) executeNode(ctx context.Context, graph *AgentGraph, node AgentNode, state *AgentRunState, resumingMidLLM bool, onTrace func(AgentTraceEvent)) (explicitNext string, paused bool, err error) {
	switch node.Kind {
	case NodeKindApprovalGate:
		return "", false, nil

	case NodeKindCustom, NodeKindRouter:
		if node.Handler == nil {
			return "", false, nil
		}
		next, err := node.Handler(ctx, state, func(ev AgentTraceEvent) {
			r.emitTrace(state, node.ID, ev, onTrace)
		})
		return next, false, err

	case NodeKindTool:
		registry := r.effectiveRegistry(graph, node)
		toolName := strings.TrimSpace(node.ToolName)
		if toolName == "" {
			return "", false, fmt.Errorf("ai: tool node %q missing ToolName", node.ID)
		}
		var rawArgs json.RawMessage
		if node.ToolArgsBuilder != nil {
			rawArgs, err = node.ToolArgsBuilder(ctx, state)
			if err != nil {
				return "", false, err
			}
		} else {
			b, _ := json.Marshal(state.Memory)
			rawArgs = b
		}
		tc := ToolCall{
			ID:        newAgentID("call"),
			Name:      toolName,
			Arguments: rawArgs,
		}
		state.Steps = append(state.Steps, Step{
			Type:         StepFunctionCall,
			FunctionCall: &tc,
		})
		r.emitTrace(state, node.ID, AgentTraceEvent{
			Type:     TraceToolCall,
			ToolCall: &tc,
		}, onTrace)

		reqApp, reason, pol := registry.ShouldRequireApproval(ctx, tc, state.Memory)
		if reqApp {
			pa := PendingApproval{
				ApprovalID:     newAgentID("apr"),
				RunID:          state.RunID,
				GraphID:        state.GraphID,
				NodeID:         node.ID,
				Kind:           "tool_call",
				ToolCall:       &tc,
				Reason:         reason,
				Status:         "pending",
				RejectBehavior: pol.RejectBehavior,
				CreatedAt:      time.Now().UTC(),
			}
			state.PendingApprovals = append(state.PendingApprovals, pa)
			state.Status = AgentStatusWaitingApproval
			r.emitTrace(state, node.ID, AgentTraceEvent{
				Type:     TraceApprovalRequired,
				ToolCall: &tc,
				Approval: &pa,
			}, onTrace)
			_ = r.saveCheckpoint(ctx, state, node.ID, "waiting_approval", onTrace)
			return "", true, nil
		}

		resStep := registry.Execute(ctx, tc, node.PerToolTimeout)
		state.Steps = append(state.Steps, resStep)
		state.recordToolResultInMemory(tc.Name, resStep.FunctionResult)
		r.emitTrace(state, node.ID, AgentTraceEvent{
			Type:       TraceToolResult,
			ToolCall:   &tc,
			ToolResult: resStep.FunctionResult,
		}, onTrace)
		return "", false, nil

	case NodeKindLLM:
		if r.client == nil {
			return "", false, ErrInvalidRequest
		}
		if !resumingMidLLM && node.PromptBuilder != nil {
			if built := strings.TrimSpace(node.PromptBuilder(ctx, state)); built != "" {
				state.Steps = append(state.Steps, Step{
					Type: StepUserInput,
					Text: built,
				})
			}
		}

		registry := r.effectiveRegistry(graph, node)
		maxTurns := node.MaxToolTurns
		if maxTurns <= 0 {
			maxTurns = 6
		}
		graph.mu.RLock()
		prov := firstNonEmpty(node.Provider, graph.defaultProvider)
		model := firstNonEmpty(node.Model, graph.defaultModel)
		sys := firstNonEmpty(node.SystemInstruction, graph.systemPrompt)
		graph.mu.RUnlock()

		for turn := 0; turn < maxTurns; turn++ {
			state.TurnCount++
			llmReq := &Request{
				Provider:          prov,
				Model:             model,
				SystemInstruction: sys,
				ThinkingLevel:     node.ThinkingLevel,
				Steps:             slices.Clone(state.Steps),
				Tools:             registry.Specs(),
			}

			resp, err := r.streamOrGenerateTurn(ctx, node.ID, llmReq, state, onTrace)
			if err != nil {
				return "", false, err
			}

			state.Usage.InputTokens += resp.Usage.InputTokens
			state.Usage.OutputTokens += resp.Usage.OutputTokens
			state.Usage.ThoughtTokens += resp.Usage.ThoughtTokens
			state.Usage.TotalTokens += resp.Usage.TotalTokens

			if len(resp.Steps) > 0 {
				state.Steps = append(state.Steps, resp.Steps...)
			} else {
				for i, th := range resp.Thoughts {
					sig := ""
					if i < len(resp.ThoughtSignatures) {
						sig = resp.ThoughtSignatures[i]
					}
					state.Steps = append(state.Steps, Step{
						Type:           StepThought,
						ThoughtSummary: th,
						Signature:      sig,
					})
				}
				for _, tc := range resp.ToolCalls {
					tcCopy := tc
					state.Steps = append(state.Steps, Step{
						Type:         StepFunctionCall,
						FunctionCall: &tcCopy,
					})
				}
				if resp.Text != "" {
					state.Steps = append(state.Steps, Step{
						Type: StepModelOutput,
						Text: resp.Text,
					})
				}
			}

			if strings.TrimSpace(resp.Text) != "" {
				state.FinalOutput = resp.Text
				if node.StoreOutputKey != "" {
					state.Memory[node.StoreOutputKey] = resp.Text
				}
			}

			if len(resp.ToolCalls) == 0 {
				return "", false, nil
			}

			// Partition the contiguous approval-free prefix so unapproved tools pause cleanly
			// while approval-free multi-tool batches execute concurrently in deterministic order.
			approvalIdx := -1
			var approvalReason string
			var approvalPol ToolApprovalPolicy
			for i, tc := range resp.ToolCalls {
				if reqApp, reason, pol := registry.ShouldRequireApproval(ctx, tc, state.Memory); reqApp {
					approvalIdx = i
					approvalReason = reason
					approvalPol = pol
					break
				}
			}

			execSlice := resp.ToolCalls
			if approvalIdx >= 0 {
				execSlice = resp.ToolCalls[:approvalIdx]
			}
			if len(execSlice) > 0 {
				for i := range execSlice {
					tcCopy := execSlice[i]
					r.emitTrace(state, node.ID, AgentTraceEvent{
						Type:     TraceToolCall,
						ToolCall: &tcCopy,
					}, onTrace)
				}
				batchSteps := registry.ExecuteBatch(ctx, execSlice, BatchToolOptions{
					MaxConcurrency:  node.MaxToolConcurrency,
					PerToolTimeout:  node.PerToolTimeout,
					DeadlineReserve: node.DeadlineReserve,
				})
				for i, resStep := range batchSteps {
					tcCopy := execSlice[i]
					state.Steps = append(state.Steps, resStep)
					state.recordToolResultInMemory(tcCopy.Name, resStep.FunctionResult)
					r.emitTrace(state, node.ID, AgentTraceEvent{
						Type:       TraceToolResult,
						ToolCall:   &tcCopy,
						ToolResult: resStep.FunctionResult,
					}, onTrace)
				}
				_ = r.saveCheckpoint(ctx, state, node.ID, "tool_executed", onTrace)
			}

			if approvalIdx >= 0 {
				tcCopy := resp.ToolCalls[approvalIdx]
				r.emitTrace(state, node.ID, AgentTraceEvent{
					Type:     TraceToolCall,
					ToolCall: &tcCopy,
				}, onTrace)
				pa := PendingApproval{
					ApprovalID:     newAgentID("apr"),
					RunID:          state.RunID,
					GraphID:        state.GraphID,
					NodeID:         node.ID,
					Kind:           "tool_call",
					ToolCall:       &tcCopy,
					Reason:         approvalReason,
					Status:         "pending",
					RejectBehavior: approvalPol.RejectBehavior,
					CreatedAt:      time.Now().UTC(),
				}
				state.PendingApprovals = append(state.PendingApprovals, pa)
				if approvalIdx+1 < len(resp.ToolCalls) {
					state.PendingToolCalls = slices.Clone(resp.ToolCalls[approvalIdx+1:])
				} else {
					state.PendingToolCalls = nil
				}
				state.Status = AgentStatusWaitingApproval
				r.emitTrace(state, node.ID, AgentTraceEvent{
					Type:     TraceApprovalRequired,
					ToolCall: &tcCopy,
					Approval: &pa,
				}, onTrace)
				_ = r.saveCheckpoint(ctx, state, node.ID, "waiting_approval", onTrace)
				return "", true, nil
			}
		}
		return "", false, ErrToolLoopMaxTurns
	default:
		return "", false, fmt.Errorf("ai: unsupported node kind %q", node.Kind)
	}
}

func (r *AgentRunner) streamOrGenerateTurn(ctx context.Context, nodeID string, req *Request, state *AgentRunState, onTrace func(AgentTraceEvent)) (*Response, error) {
	stream, err := r.client.Stream(ctx, req)
	if err != nil {
		return nil, err
	}
	defer stream.Close()

	resp := &Response{
		Provider: req.Provider,
		Model:    req.Model,
	}
	var textBuf strings.Builder
	var currentThought strings.Builder

	for {
		ev, err := stream.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if ev.InteractionID != "" {
			resp.ID = ev.InteractionID
		}
		if ev.Model != "" {
			resp.Model = ev.Model
		}
		switch ev.Type {
		case EventThoughtDelta:
			currentThought.WriteString(ev.Delta)
			r.emitTrace(state, nodeID, AgentTraceEvent{
				Type:    TraceThoughtDelta,
				Delta:   ev.Delta,
				Thought: currentThought.String(),
			}, onTrace)
		case EventThoughtSignature:
			th := currentThought.String()
			currentThought.Reset()
			resp.Thoughts = append(resp.Thoughts, th)
			resp.ThoughtSignatures = append(resp.ThoughtSignatures, ev.Signature)
			resp.Steps = append(resp.Steps, Step{
				Type:           StepThought,
				ThoughtSummary: th,
				Signature:      ev.Signature,
			})
		case EventTextDelta:
			textBuf.WriteString(ev.Delta)
			r.emitTrace(state, nodeID, AgentTraceEvent{
				Type:  TraceTextDelta,
				Delta: ev.Delta,
			}, onTrace)
		case EventToolCall:
			if currentThought.Len() > 0 {
				th := currentThought.String()
				currentThought.Reset()
				resp.Thoughts = append(resp.Thoughts, th)
				resp.Steps = append(resp.Steps, Step{
					Type:           StepThought,
					ThoughtSummary: th,
				})
			}
			if ev.ToolCall != nil {
				tcCopy := *ev.ToolCall
				resp.ToolCalls = append(resp.ToolCalls, tcCopy)
				resp.Steps = append(resp.Steps, Step{
					Type:         StepFunctionCall,
					FunctionCall: &tcCopy,
				})
			}
		case EventCompleted:
			if ev.Usage != nil {
				resp.Usage = *ev.Usage
			}
		}
	}

	if currentThought.Len() > 0 {
		th := currentThought.String()
		resp.Thoughts = append(resp.Thoughts, th)
		resp.Steps = append(resp.Steps, Step{
			Type:           StepThought,
			ThoughtSummary: th,
		})
	}
	if textBuf.Len() > 0 {
		resp.Text = textBuf.String()
		resp.Steps = append(resp.Steps, Step{
			Type: StepModelOutput,
			Text: resp.Text,
		})
	}
	return resp, nil
}

func (s *AgentRunState) recordToolResultInMemory(toolName string, res *ToolResult) {
	if s.Memory == nil {
		s.Memory = make(map[string]any)
	}
	if res == nil || len(res.Content) == 0 {
		return
	}
	var decoded any
	if err := json.Unmarshal(res.Content, &decoded); err == nil {
		s.Memory["last_tool_result"] = decoded
		s.Memory["tool:"+toolName] = decoded
	} else {
		s.Memory["last_tool_result"] = string(res.Content)
		s.Memory["tool:"+toolName] = string(res.Content)
	}
}

func (r *AgentRunner) effectiveRegistry(graph *AgentGraph, node AgentNode) *ToolRegistry {
	reg := NewToolRegistry()
	if graph != nil && graph.tools != nil {
		reg.Merge(graph.tools)
	}
	if node.Tools != nil {
		reg.Merge(node.Tools)
	}
	return reg
}

func (r *AgentRunner) resolveNextNode(ctx context.Context, graph *AgentGraph, currentNode, explicitNext string, state *AgentRunState) string {
	if strings.TrimSpace(explicitNext) != "" {
		return strings.TrimSpace(explicitNext)
	}
	graph.mu.RLock()
	cond := graph.conditionalEdges[currentNode]
	static := graph.staticEdges[currentNode]
	graph.mu.RUnlock()

	if cond != nil {
		if target := strings.TrimSpace(cond(ctx, state)); target != "" {
			return target
		}
	}
	if static != "" {
		return static
	}
	return AgentEndNode
}

func (r *AgentRunner) saveCheckpoint(ctx context.Context, state *AgentRunState, nodeID, reason string, onTrace func(AgentTraceEvent)) error {
	state.Revision++
	state.UpdatedAt = time.Now().UTC()
	cp := AgentCheckpoint{
		CheckpointID: fmt.Sprintf("cp_%s_%d", state.RunID, state.Revision),
		RunID:        state.RunID,
		GraphID:      state.GraphID,
		TenantID:     state.TenantID,
		Revision:     state.Revision,
		NodeID:       nodeID,
		Reason:       reason,
		State:        *state.Clone(),
		CreatedAt:    state.UpdatedAt,
	}
	if err := r.CheckpointStore().SaveCheckpoint(ctx, cp); err != nil {
		return err
	}
	r.emitTrace(state, nodeID, AgentTraceEvent{
		Type:     TraceCheckpointSaved,
		Revision: state.Revision,
	}, onTrace)
	return nil
}

func (r *AgentRunner) emitTrace(state *AgentRunState, nodeID string, ev AgentTraceEvent, onTrace func(AgentTraceEvent)) {
	ev.Sequence = r.nextSeq.Add(1)
	ev.RunID = state.RunID
	ev.GraphID = state.GraphID
	ev.TenantID = state.TenantID
	if ev.NodeID == "" {
		ev.NodeID = nodeID
	}
	if ev.Revision == 0 {
		ev.Revision = state.Revision
	}
	ev.Status = state.Status
	ev.Timestamp = time.Now().UTC()

	// Append non-delta summary events and thought/tool events to TraceLog
	state.TraceLog = append(state.TraceLog, ev)

	if onTrace != nil {
		onTrace(ev)
	}
	r.mu.RLock()
	subs := make([]agentTraceSubscriber, 0, len(r.subscribers))
	for _, sub := range r.subscribers {
		if sub.runID == "" || sub.runID == state.RunID {
			subs = append(subs, sub)
		}
	}
	r.mu.RUnlock()
	for _, sub := range subs {
		sub.fn(ev)
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func newAgentID(prefix string) string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("%s_%s", prefix, hex.EncodeToString(b[:]))
}
