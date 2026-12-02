package policy

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// FreezeScheduleWindow defines either an explicit UTC window or recurring weekday UTC hours when production mutations are frozen.
type FreezeScheduleWindow struct {
	Name          string         `json:"name"`
	DaysOfWeek    []time.Weekday `json:"days_of_week,omitempty"`
	StartHourUTC  int            `json:"start_hour_utc,omitempty"` // 0..23
	EndHourUTC    int            `json:"end_hour_utc,omitempty"`   // 0..24 (24 = end of day; Start > End wraps midnight)
	ExplicitStart *time.Time     `json:"explicit_start,omitempty"`
	ExplicitEnd   *time.Time     `json:"explicit_end,omitempty"`
}

// EnvironmentGuardrailPolicy defines change-freeze windows, emergency break-glass requirements,
// and N-of-M (e.g. 4-eyes two-person) peer approval gates for high-consequence actions.
type EnvironmentGuardrailPolicy struct {
	PolicyID                string                 `json:"policy_id"`
	Enabled                 bool                   `json:"enabled"`
	ProtectedActions        []string               `json:"protected_actions,omitempty"` // empty = all high-impact actions
	FreezeActive            bool                   `json:"freeze_active"`
	FreezeReason            string                 `json:"freeze_reason,omitempty"`
	FreezeWindows           []FreezeScheduleWindow `json:"freeze_windows,omitempty"`
	AllowBreakGlass         bool                   `json:"allow_break_glass"`
	MinBreakGlassReasonChar int                    `json:"min_break_glass_reason_chars,omitempty"`
	RequirePeerApproval     bool                   `json:"require_peer_approval"`
	RequiredApprovals       int                    `json:"required_approvals,omitempty"` // default 1 distinct peer (2-person / 4-eyes rule)
	ApprovalTTLMinutes      int                    `json:"approval_ttl_minutes,omitempty"`
}

// PeerApprovalVote records an explicit approve or reject decision by an authenticated peer operator.
type PeerApprovalVote struct {
	VoterID  string    `json:"voter_id"`
	Decision string    `json:"decision"` // "approve" or "reject"
	Reason   string    `json:"reason,omitempty"`
	VotedAt  time.Time `json:"voted_at"`
}

// GuardrailGateContext supplies runtime facts for EvaluateGuardrailGate.
type GuardrailGateContext struct {
	Action           string             `json:"action"`
	InitiatorID      string             `json:"initiator_id"`
	Now              time.Time          `json:"now"`
	BreakGlass       bool               `json:"break_glass"`
	BreakGlassReason string             `json:"break_glass_reason,omitempty"`
	Approvals        []PeerApprovalVote `json:"approvals,omitempty"`
}

// GuardrailGateVerdict reports the deterministic admission outcome and diagnostic rationale.
type GuardrailGateVerdict struct {
	Allowed            bool   `json:"allowed"`
	Status             string `json:"status"` // "allowed", "allowed_break_glass", "allowed_quorum_met", "blocked_change_freeze", "pending_peer_approval", "rejected_by_peer"
	ActiveFreeze       bool   `json:"active_freeze"`
	ActiveFreezeLabel  string `json:"active_freeze_label,omitempty"`
	DistinctApprovers  int    `json:"distinct_approvers"`
	RequiredApprovers  int    `json:"required_approvers"`
	BreakGlassUsed     bool   `json:"break_glass_used"`
	Reason             string `json:"reason"`
}

func isWindowActiveAt(w FreezeScheduleWindow, now time.Time) bool {
	u := now.UTC()
	if w.ExplicitStart != nil || w.ExplicitEnd != nil {
		if w.ExplicitStart != nil && u.Before(w.ExplicitStart.UTC()) {
			return false
		}
		if w.ExplicitEnd != nil && !u.Before(w.ExplicitEnd.UTC()) {
			return false
		}
		return true
	}
	if len(w.DaysOfWeek) > 0 && !slices.Contains(w.DaysOfWeek, u.Weekday()) {
		return false
	}
	if w.StartHourUTC == 0 && w.EndHourUTC == 0 && len(w.DaysOfWeek) == 0 {
		return false
	}
	hr := u.Hour()
	endHr := w.EndHourUTC
	if endHr <= 0 {
		endHr = 24
	}
	if w.StartHourUTC < endHr {
		return hr >= w.StartHourUTC && hr < endHr
	}
	if w.StartHourUTC > endHr {
		return hr >= w.StartHourUTC || hr < endHr
	}
	return true
}

func matchesProtectedAction(protected []string, action string) bool {
	act := strings.ToLower(strings.TrimSpace(action))
	if len(protected) == 0 {
		return true
	}
	for _, p := range protected {
		np := strings.ToLower(strings.TrimSpace(p))
		if np == "*" || np == act {
			return true
		}
		if strings.HasSuffix(np, ".*") && strings.HasPrefix(act, strings.TrimSuffix(np, "*")) {
			return true
		}
	}
	return false
}

// EvaluateGuardrailGate evaluates change-freeze windows, emergency break-glass justification,
// and non-self N-of-M peer approval quorum (with forbid-overrides-permit on peer rejection).
func EvaluateGuardrailGate(pol EnvironmentGuardrailPolicy, req GuardrailGateContext) GuardrailGateVerdict {
	if !pol.Enabled || !matchesProtectedAction(pol.ProtectedActions, req.Action) {
		return GuardrailGateVerdict{
			Allowed: true,
			Status:  "allowed",
			Reason:  "guardrail policy inactive or action outside protected set",
		}
	}

	now := req.Now
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}

	freezeActive := pol.FreezeActive
	freezeLabel := strings.TrimSpace(pol.FreezeReason)
	if !freezeActive {
		for _, w := range pol.FreezeWindows {
			if isWindowActiveAt(w, now) {
				freezeActive = true
				freezeLabel = w.Name
				if freezeLabel == "" {
					freezeLabel = "scheduled change-freeze window"
				}
				break
			}
		}
	} else if freezeLabel == "" {
		freezeLabel = "manual change freeze"
	}

	minBGChars := pol.MinBreakGlassReasonChar
	if minBGChars <= 0 {
		minBGChars = 12
	}

	breakGlassValid := false
	if req.BreakGlass {
		bgText := strings.TrimSpace(req.BreakGlassReason)
		if pol.AllowBreakGlass && len(bgText) >= minBGChars {
			breakGlassValid = true
		}
	}

	if freezeActive && !breakGlassValid {
		msg := fmt.Sprintf("mutation %q blocked by active change freeze (%s)", req.Action, freezeLabel)
		if pol.AllowBreakGlass {
			msg += fmt.Sprintf("; emergency break-glass requires >= %d char incident justification", minBGChars)
		}
		return GuardrailGateVerdict{
			Allowed:           false,
			Status:            "blocked_change_freeze",
			ActiveFreeze:      true,
			ActiveFreezeLabel: freezeLabel,
			Reason:            msg,
		}
	}

	if !pol.RequirePeerApproval {
		if freezeActive && breakGlassValid {
			return GuardrailGateVerdict{
				Allowed:           true,
				Status:            "allowed_break_glass",
				ActiveFreeze:      true,
				ActiveFreezeLabel: freezeLabel,
				BreakGlassUsed:    true,
				Reason:            fmt.Sprintf("change freeze (%s) overridden via audited break-glass", freezeLabel),
			}
		}
		return GuardrailGateVerdict{
			Allowed: true,
			Status:  "allowed",
			Reason:  "no active change freeze or peer approval gate",
		}
	}

	reqPeers := pol.RequiredApprovals
	if reqPeers <= 0 {
		reqPeers = 1
	}
	var maxAge time.Duration
	if pol.ApprovalTTLMinutes > 0 {
		maxAge = time.Duration(pol.ApprovalTTLMinutes) * time.Minute
	}

	initiator := strings.TrimSpace(req.InitiatorID)
	approvedPeers := make(map[string]bool)
	for _, v := range req.Approvals {
		voter := strings.TrimSpace(v.VoterID)
		if voter == "" {
			continue
		}
		if maxAge > 0 && !v.VotedAt.IsZero() && now.Sub(v.VotedAt.UTC()) > maxAge {
			continue
		}
		dec := strings.ToLower(strings.TrimSpace(v.Decision))
		if dec == "reject" || dec == "deny" {
			return GuardrailGateVerdict{
				Allowed:           false,
				Status:            "rejected_by_peer",
				ActiveFreeze:      freezeActive,
				ActiveFreezeLabel: freezeLabel,
				RequiredApprovers: reqPeers,
				Reason:            fmt.Sprintf("rejected by peer %s: %s", voter, strings.TrimSpace(v.Reason)),
			}
		}
		// 4-eyes invariant: initiator cannot self-approve their own protected mutation!
		if dec == "approve" && voter != initiator {
			approvedPeers[voter] = true
		}
	}

	distinct := len(approvedPeers)
	if distinct < reqPeers {
		// Allow emergency break-glass to bypass peer wait ONLY when freeze/emergency break-glass is explicitly permitted & invoked
		if breakGlassValid {
			return GuardrailGateVerdict{
				Allowed:           true,
				Status:            "allowed_break_glass",
				ActiveFreeze:      freezeActive,
				ActiveFreezeLabel: freezeLabel,
				DistinctApprovers: distinct,
				RequiredApprovers: reqPeers,
				BreakGlassUsed:    true,
				Reason:            "peer approval bypassed via audited emergency break-glass justification",
			}
		}
		return GuardrailGateVerdict{
			Allowed:           false,
			Status:            "pending_peer_approval",
			ActiveFreeze:      freezeActive,
			ActiveFreezeLabel: freezeLabel,
			DistinctApprovers: distinct,
			RequiredApprovers: reqPeers,
			Reason:            fmt.Sprintf("awaiting non-initiator peer approval (%d/%d distinct approvers)", distinct, reqPeers),
		}
	}

	status := "allowed_quorum_met"
	if breakGlassValid {
		status = "allowed_break_glass"
	}
	return GuardrailGateVerdict{
		Allowed:           true,
		Status:            status,
		ActiveFreeze:      freezeActive,
		ActiveFreezeLabel: freezeLabel,
		DistinctApprovers: distinct,
		RequiredApprovers: reqPeers,
		BreakGlassUsed:    breakGlassValid,
		Reason:            fmt.Sprintf("peer approval quorum satisfied (%d/%d distinct approvers)", distinct, reqPeers),
	}
}
