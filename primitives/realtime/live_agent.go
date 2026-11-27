package realtime

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"strings"
	"time"
)

// LiveAgentTraceEvent represents a real-time thought, token delta, tool call, tool result,
// human-in-the-loop approval gate, or checkpoint event streamed over /ws/live.
type LiveAgentTraceEvent struct {
	Sequence   uint64         `json:"sequence"`
	RunID      string         `json:"run_id"`
	GraphID    string         `json:"graph_id"`
	TenantID   string         `json:"tenant_id,omitempty"`
	NodeID     string         `json:"node_id,omitempty"`
	Type       string         `json:"type"`
	Delta      string         `json:"delta,omitempty"`
	Thought    string         `json:"thought,omitempty"`
	Signature  string         `json:"signature,omitempty"`
	ToolCall   map[string]any `json:"tool_call,omitempty"`
	ToolResult map[string]any `json:"tool_result,omitempty"`
	Approval   map[string]any `json:"approval,omitempty"`
	Revision   uint64         `json:"revision"`
	Status     string         `json:"status"`
	State      map[string]any `json:"state,omitempty"`
	Error      string         `json:"error,omitempty"`
	Timestamp  time.Time      `json:"timestamp"`
}

// LiveAgentBridge connects an autonomous AI agent workflow engine (such as mvc.AgentWorkflowEngine
// or ai.AgentRunner) to LiveHub (/ws/live) without coupling primitives/realtime to primitives/ai.
type LiveAgentBridge struct {
	StartRun       func(ctx context.Context, graphID, runID, prompt string, memory map[string]any, async bool) (map[string]any, error)
	SubmitApproval func(ctx context.Context, runID, approvalID string, approved bool, reviewer, comment string, modifiedArgs json.RawMessage) (map[string]any, error)
	GetRunState    func(ctx context.Context, runID string) (map[string]any, error)
}

var liveAgentBridgeMu = make(map[*LiveHub]*LiveAgentBridge)

// SetAgentBridge attaches a LiveAgentBridge to h so /ws/live sessions and DeclarativeAgentComponents
// can start agent runs, stream live thought/tool traces, and resolve human-in-the-loop approval gates.
func (h *LiveHub) SetAgentBridge(bridge LiveAgentBridge) {
	if h == nil {
		return
	}
	h.mu.Lock()
	cp := bridge
	liveAgentBridgeMu[h] = &cp
	h.mu.Unlock()
}

// AgentBridge returns the configured *LiveAgentBridge on h, if any.
func (h *LiveHub) AgentBridge() *LiveAgentBridge {
	if h == nil {
		return nil
	}
	h.mu.RLock()
	b := liveAgentBridgeMu[h]
	h.mu.RUnlock()
	return b
}

// StreamAgentTrace broadcasts a LiveAgentTraceEvent over /ws/live to subscribed WebSocket sessions
// and mounted "ai-agent" / "live-agent" / "agent" components.
func (h *LiveHub) StreamAgentTrace(ctx context.Context, ev LiveAgentTraceEvent) int {
	if h == nil {
		return 0
	}
	h.mu.RLock()
	sessions := make([]*liveSession, 0, len(h.sessions))
	for _, sess := range h.sessions {
		sessions = append(sessions, sess)
	}
	h.mu.RUnlock()

	delivered := 0
	runRoom := "agent:" + strings.TrimSpace(ev.RunID)
	graphRoom := "agent-graph:" + strings.TrimSpace(ev.GraphID)

	for _, sess := range sessions {
		sess.mu.RLock()
		inRoom := len(sess.rooms) == 0 || sess.rooms[runRoom] || sess.rooms[graphRoom] || sess.rooms["agents"]
		instances := make([]*mountedInstance, 0, len(sess.components))
		for _, inst := range sess.components {
			if dc, ok := inst.comp.(*DeclarativeAgentComponent); ok {
				if dc.RunID == "" || dc.RunID == ev.RunID || (dc.GraphID != "" && dc.GraphID == ev.GraphID) {
					instances = append(instances, inst)
					inRoom = true
				}
			}
		}
		sess.mu.RUnlock()

		if !inRoom {
			continue
		}

		// 1. Emit LiveProtocol v2 "stream" frame for incremental thoughts, text deltas, and tool events
		switch ev.Type {
		case "thought.delta":
			_ = sess.sendEnvelope(LiveEnvelope{
				Type: "stream",
				Payload: map[string]any{
					"target":    "agent-thoughts",
					"runTarget": "agent-thoughts:" + ev.RunID,
					"runId":     ev.RunID,
					"graphId":   ev.GraphID,
					"nodeId":    ev.NodeID,
					"kind":      "thought",
					"content":   ev.Delta,
					"thought":   ev.Thought,
					"replace":   false,
				},
			})
		case "text.delta":
			_ = sess.sendEnvelope(LiveEnvelope{
				Type: "stream",
				Payload: map[string]any{
					"target":    "agent-output",
					"runTarget": "agent-output:" + ev.RunID,
					"runId":     ev.RunID,
					"graphId":   ev.GraphID,
					"nodeId":    ev.NodeID,
					"kind":      "text",
					"content":   ev.Delta,
					"replace":   false,
				},
			})
		case "tool.call", "tool.result", "approval.required", "approval.resolved":
			rawTrace, _ := json.Marshal(ev)
			_ = sess.sendEnvelope(LiveEnvelope{
				Type: "stream",
				Payload: map[string]any{
					"target":    "agent-tools",
					"runTarget": "agent-tools:" + ev.RunID,
					"runId":     ev.RunID,
					"graphId":   ev.GraphID,
					"nodeId":    ev.NodeID,
					"kind":      ev.Type,
					"content":   string(rawTrace),
					"replace":   false,
				},
			})
		}

		// 2. Emit structured LiveProtocol v2 "event" frame ("raw:agent:trace")
		if err := sess.sendEnvelope(LiveEnvelope{
			Type: "event",
			Payload: map[string]any{
				"event":   "raw:agent:trace",
				"runId":   ev.RunID,
				"graphId": ev.GraphID,
				"type":    ev.Type,
				"payload": ev,
			},
		}); err == nil {
			delivered++
		}

		// 3. Update any mounted DeclarativeAgentComponent instances and push DOM "patch" on state milestones
		for _, inst := range instances {
			inst.mu.Lock()
			dc, ok := inst.comp.(*DeclarativeAgentComponent)
			if !ok || inst.closed {
				inst.mu.Unlock()
				continue
			}
			dc.applyTraceEvent(ev)
			shouldPatch := ev.Type != "thought.delta" && ev.Type != "text.delta"
			if !shouldPatch {
				inst.mu.Unlock()
				continue
			}
			inst.sequence++
			seq := inst.sequence
			gen := inst.generation
			fullHTML, newState, newSnap, newSig, err := h.renderInstance(ctx, inst)
			inst.mu.Unlock()
			if err != nil {
				continue
			}
			h.patchesTotal.Add(1)
			_ = sess.sendEnvelope(LiveEnvelope{
				Type:        "patch",
				ComponentID: inst.id,
				Generation:  &gen,
				Sequence:    &seq,
				Payload: map[string]any{
					"componentId": inst.id,
					"name":        inst.name,
					"html":        fullHTML,
					"state":       newState,
					"snapshot":    newSnap,
					"signature":   newSig,
					"generation":  gen,
					"sequence":    seq,
					"event":       "raw:live:agent-trace",
					"agentTrace":  ev,
				},
			})
		}
	}
	return delivered
}

func (s *liveSession) handleAgentEnvelope(ctx context.Context, env LiveEnvelope) {
	ackID := env.AckID
	if ackID == "" {
		ackID = env.ID
	}
	payloadMap, _ := env.Payload.(map[string]any)
	bridge := s.hub.AgentBridge()

	switch env.Type {
	case "agent_subscribe", "agent.subscribe", "ai.agent.subscribe":
		runID := firstNonEmptyString(payloadMap, "run_id", "runId")
		graphID := firstNonEmptyString(payloadMap, "graph_id", "graphId")
		s.mu.Lock()
		s.rooms["agents"] = true
		if runID != "" {
			s.rooms["agent:"+runID] = true
		}
		if graphID != "" {
			s.rooms["agent-graph:"+graphID] = true
		}
		s.mu.Unlock()
		var state map[string]any
		if bridge != nil && bridge.GetRunState != nil && runID != "" {
			state, _ = bridge.GetRunState(ctx, runID)
		}
		if ackID != "" {
			_ = s.sendEnvelope(LiveEnvelope{
				Type:  "ack",
				AckID: ackID,
				Payload: map[string]any{
					"ok":       true,
					"run_id":   runID,
					"graph_id": graphID,
					"state":    state,
				},
			})
		}

	case "agent_start", "agent.start", "ai.agent.run":
		if bridge == nil || bridge.StartRun == nil {
			s.sendActionError(env, "", "AGENT_BRIDGE_UNAVAILABLE", 501, "AI agent workflow bridge is not configured")
			return
		}
		graphID := firstNonEmptyString(payloadMap, "graph_id", "graphId", "graph")
		runID := firstNonEmptyString(payloadMap, "run_id", "runId")
		prompt := firstNonEmptyString(payloadMap, "prompt", "input")
		async, _ := payloadMap["async"].(bool)
		mem, _ := payloadMap["memory"].(map[string]any)
		if mem == nil {
			mem, _ = payloadMap["initial_memory"].(map[string]any)
		}
		if runID != "" {
			s.mu.Lock()
			s.rooms["agent:"+runID] = true
			s.mu.Unlock()
		}
		if graphID != "" {
			s.mu.Lock()
			s.rooms["agent-graph:"+graphID] = true
			s.mu.Unlock()
		}
		res, err := bridge.StartRun(ctx, graphID, runID, prompt, mem, async)
		if err != nil {
			s.sendActionError(env, "", "AGENT_RUN_FAILED", 400, err.Error())
			return
		}
		if rID := firstNonEmptyString(res, "run_id", "runId"); rID != "" {
			s.mu.Lock()
			s.rooms["agent:"+rID] = true
			s.mu.Unlock()
		}
		if ackID != "" {
			_ = s.sendEnvelope(LiveEnvelope{
				Type:    "ack",
				AckID:   ackID,
				Payload: map[string]any{"ok": true, "state": res},
			})
		}

	case "agent_approve", "agent.approve", "ai.agent.approve", "agent_reject", "agent.reject", "ai.agent.reject":
		if bridge == nil || bridge.SubmitApproval == nil {
			s.sendActionError(env, "", "AGENT_BRIDGE_UNAVAILABLE", 501, "AI agent workflow bridge is not configured")
			return
		}
		runID := firstNonEmptyString(payloadMap, "run_id", "runId")
		approvalID := firstNonEmptyString(payloadMap, "approval_id", "approvalId")
		reviewer := firstNonEmptyString(payloadMap, "reviewer", "user")
		comment := firstNonEmptyString(payloadMap, "comment", "reason")
		approved := true
		if strings.Contains(env.Type, "reject") {
			approved = false
		} else if v, ok := payloadMap["approved"].(bool); ok {
			approved = v
		}
		var modArgs json.RawMessage
		if rawMod, ok := payloadMap["modified_arguments"]; ok && rawMod != nil {
			if s, ok := rawMod.(string); ok {
				modArgs = json.RawMessage(s)
			} else if b, err := json.Marshal(rawMod); err == nil {
				modArgs = b
			}
		}
		res, err := bridge.SubmitApproval(ctx, runID, approvalID, approved, reviewer, comment, modArgs)
		if err != nil && len(res) == 0 {
			s.sendActionError(env, "", "AGENT_APPROVAL_FAILED", 400, err.Error())
			return
		}
		if ackID != "" {
			_ = s.sendEnvelope(LiveEnvelope{
				Type:    "ack",
				AckID:   ackID,
				Payload: map[string]any{"ok": true, "state": res},
			})
		}

	case "agent_state", "agent.state", "ai.agent.state":
		if bridge == nil || bridge.GetRunState == nil {
			s.sendActionError(env, "", "AGENT_BRIDGE_UNAVAILABLE", 501, "AI agent workflow bridge is not configured")
			return
		}
		runID := firstNonEmptyString(payloadMap, "run_id", "runId")
		res, err := bridge.GetRunState(ctx, runID)
		if err != nil {
			s.sendActionError(env, "", "AGENT_NOT_FOUND", 404, err.Error())
			return
		}
		if ackID != "" {
			_ = s.sendEnvelope(LiveEnvelope{
				Type:    "ack",
				AckID:   ackID,
				Payload: map[string]any{"ok": true, "state": res},
			})
		}
	}
}

// DeclarativeAgentComponent is the built-in LiveComponent backing @agent('graph-id', [...])
// and "ai-agent" / "live-agent" / "agent" mounts over /ws/live.
type DeclarativeAgentComponent struct {
	LiveComponentBase `json:"-" live:"-"`
	GraphID           string           `json:"graph_id"`
	RunID             string           `json:"run_id"`
	Prompt            string           `json:"prompt"`
	Status            string           `json:"status"`
	CurrentNode       string           `json:"current_node"`
	Revision          uint64           `json:"revision"`
	FinalOutput       string           `json:"final_output"`
	StreamedText      string           `json:"streamed_text"`
	Thoughts          []string         `json:"thoughts"`
	ToolCalls         []map[string]any `json:"tool_calls"`
	PendingApprovals  []map[string]any `json:"pending_approvals"`
	Memory            map[string]any   `json:"memory"`
	Error             string           `json:"error,omitempty"`
	Template          string           `json:"template,omitempty"`
	hub               *LiveHub
}

func (c *DeclarativeAgentComponent) View() string {
	if strings.TrimSpace(c.Template) != "" {
		return c.Template
	}
	return "__rawgo_declarative_agent__"
}

func (c *DeclarativeAgentComponent) Mount(ctx context.Context, props map[string]any) error {
	if g := firstNonEmptyString(props, "graph_id", "graphId", "graph"); g != "" {
		c.GraphID = g
	}
	if r := firstNonEmptyString(props, "run_id", "runId"); r != "" {
		c.RunID = r
	}
	if p := firstNonEmptyString(props, "prompt"); p != "" {
		c.Prompt = p
	}
	if tpl := firstNonEmptyString(props, "template", "__slot"); tpl != "" {
		c.Template = tpl
	}
	if c.Status == "" {
		c.Status = "idle"
	}
	if c.Memory == nil {
		c.Memory = make(map[string]any)
	}
	if c.hub != nil && c.RunID != "" {
		if b := c.hub.AgentBridge(); b != nil && b.GetRunState != nil {
			if st, err := b.GetRunState(ctx, c.RunID); err == nil && st != nil {
				c.hydrateFromStateMap(st)
			}
		}
	}
	return nil
}

func (c *DeclarativeAgentComponent) StartRun(ctx context.Context, prompt string) (map[string]any, error) {
	if strings.TrimSpace(prompt) != "" {
		c.Prompt = strings.TrimSpace(prompt)
	}
	if c.hub == nil || c.hub.AgentBridge() == nil || c.hub.AgentBridge().StartRun == nil {
		return nil, fmt.Errorf("realtime/live: agent bridge not configured")
	}
	st, err := c.hub.AgentBridge().StartRun(ctx, c.GraphID, c.RunID, c.Prompt, c.Memory, false)
	if st != nil {
		c.hydrateFromStateMap(st)
	}
	return st, err
}

func (c *DeclarativeAgentComponent) Approve(ctx context.Context, approvalID, reviewer, comment string) (map[string]any, error) {
	if c.hub == nil || c.hub.AgentBridge() == nil || c.hub.AgentBridge().SubmitApproval == nil {
		return nil, fmt.Errorf("realtime/live: agent bridge not configured")
	}
	st, err := c.hub.AgentBridge().SubmitApproval(ctx, c.RunID, approvalID, true, reviewer, comment, nil)
	if st != nil {
		c.hydrateFromStateMap(st)
	}
	return st, err
}

func (c *DeclarativeAgentComponent) Reject(ctx context.Context, approvalID, reviewer, comment string) (map[string]any, error) {
	if c.hub == nil || c.hub.AgentBridge() == nil || c.hub.AgentBridge().SubmitApproval == nil {
		return nil, fmt.Errorf("realtime/live: agent bridge not configured")
	}
	st, err := c.hub.AgentBridge().SubmitApproval(ctx, c.RunID, approvalID, false, reviewer, comment, nil)
	if st != nil {
		c.hydrateFromStateMap(st)
	}
	return st, err
}

func (c *DeclarativeAgentComponent) applyTraceEvent(ev LiveAgentTraceEvent) {
	if ev.RunID != "" {
		c.RunID = ev.RunID
	}
	if ev.GraphID != "" {
		c.GraphID = ev.GraphID
	}
	if ev.NodeID != "" {
		c.CurrentNode = ev.NodeID
	}
	if ev.Status != "" {
		c.Status = ev.Status
	}
	if ev.Revision > 0 {
		c.Revision = ev.Revision
	}
	switch ev.Type {
	case "thought.delta":
		if ev.Thought != "" {
			if len(c.Thoughts) == 0 {
				c.Thoughts = []string{ev.Thought}
			} else {
				c.Thoughts[len(c.Thoughts)-1] = ev.Thought
			}
		} else if ev.Delta != "" {
			c.Thoughts = append(c.Thoughts, ev.Delta)
		}
	case "text.delta":
		c.StreamedText += ev.Delta
		c.FinalOutput = c.StreamedText
	case "tool.call":
		if ev.ToolCall != nil {
			c.ToolCalls = append(c.ToolCalls, ev.ToolCall)
		}
	case "approval.required":
		if ev.Approval != nil {
			c.PendingApprovals = append(c.PendingApprovals, ev.Approval)
		}
	case "approval.resolved":
		if ev.Approval != nil {
			aprID := firstNonEmptyString(ev.Approval, "approval_id", "approvalId")
			filtered := make([]map[string]any, 0, len(c.PendingApprovals))
			for _, pa := range c.PendingApprovals {
				if firstNonEmptyString(pa, "approval_id", "approvalId") != aprID {
					filtered = append(filtered, pa)
				}
			}
			c.PendingApprovals = filtered
		}
	}
	if ev.State != nil {
		c.hydrateFromStateMap(ev.State)
	}
}

func (c *DeclarativeAgentComponent) hydrateFromStateMap(st map[string]any) {
	if v := firstNonEmptyString(st, "run_id", "runId"); v != "" {
		c.RunID = v
	}
	if v := firstNonEmptyString(st, "graph_id", "graphId"); v != "" {
		c.GraphID = v
	}
	if v := firstNonEmptyString(st, "status"); v != "" {
		c.Status = v
	}
	if v := firstNonEmptyString(st, "current_node", "currentNode"); v != "" {
		c.CurrentNode = v
	}
	if v := firstNonEmptyString(st, "final_output", "finalOutput"); v != "" {
		c.FinalOutput = v
	}
	if v := firstNonEmptyString(st, "error"); v != "" {
		c.Error = v
	}
	if mem, ok := st["memory"].(map[string]any); ok {
		c.Memory = mem
	}
	if rawApps, ok := st["pending_approvals"].([]any); ok {
		c.PendingApprovals = make([]map[string]any, 0, len(rawApps))
		for _, item := range rawApps {
			if m, ok := item.(map[string]any); ok {
				c.PendingApprovals = append(c.PendingApprovals, m)
			}
		}
	}
}

func (c *DeclarativeAgentComponent) FallbackRender(_ map[string]any) string {
	var b strings.Builder
	b.WriteString(`<section class="raw-agent-panel" data-raw-agent-graph="`)
	b.WriteString(html.EscapeString(c.GraphID))
	b.WriteString(`" data-raw-agent-run="`)
	b.WriteString(html.EscapeString(c.RunID))
	b.WriteString(`" data-raw-agent-status="`)
	b.WriteString(html.EscapeString(c.Status))
	b.WriteString(`">`)
	b.WriteString(`<header class="raw-agent-header"><span class="raw-agent-title">Agent: `)
	b.WriteString(html.EscapeString(c.GraphID))
	b.WriteString(`</span><span class="raw-agent-badge">`)
	b.WriteString(html.EscapeString(c.Status))
	b.WriteString(`</span></header>`)
	b.WriteString(`<div class="raw-agent-thoughts" raw:stream="agent-thoughts">`)
	for _, th := range c.Thoughts {
		b.WriteString(`<p class="raw-agent-thought">`)
		b.WriteString(html.EscapeString(th))
		b.WriteString(`</p>`)
	}
	b.WriteString(`</div>`)
	if len(c.PendingApprovals) > 0 {
		b.WriteString(`<div class="raw-agent-approvals" data-raw-agent-approvals="true">`)
		for _, pa := range c.PendingApprovals {
			aprID := firstNonEmptyString(pa, "approval_id", "approvalId")
			reason := firstNonEmptyString(pa, "reason")
			b.WriteString(`<div class="raw-agent-approval-gate" data-approval-id="`)
			b.WriteString(html.EscapeString(aprID))
			b.WriteString(`"><span>`)
			b.WriteString(html.EscapeString(reason))
			b.WriteString(`</span></div>`)
		}
		b.WriteString(`</div>`)
	}
	b.WriteString(`<div class="raw-agent-output" raw:stream="agent-output">`)
	b.WriteString(html.EscapeString(c.FinalOutput))
	b.WriteString(`</div></section>`)
	return b.String()
}
