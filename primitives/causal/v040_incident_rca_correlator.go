package causal

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// SLOBurnPolicy configures multi-window Google SRE-style error-budget burn-rate alerting.
type SLOBurnPolicy struct {
	ServiceName          string  `json:"service_name"`
	TargetAvailability   float64 `json:"target_availability"`    // e.g., 99.9 (0.1% error budget)
	FastBurnThreshold    float64 `json:"fast_burn_threshold"`    // default 14.4x (2% budget in 1h)
	SlowBurnThreshold    float64 `json:"slow_burn_threshold"`    // default 6.0x  (5% budget in 6h)
	LatencySLOP95MS      float64 `json:"latency_slo_p95_ms"`     // e.g., 180ms
}

// SLOBurnWindowObservation supplies multi-window request/error/latency counts for burn-rate calculation.
type SLOBurnWindowObservation struct {
	FastTotalRequests  int64   `json:"fast_total_requests"`
	FastErrorRequests  int64   `json:"fast_error_requests"`
	SlowTotalRequests  int64   `json:"slow_total_requests"`
	SlowErrorRequests  int64   `json:"slow_error_requests"`
	WindowTotalReqs    int64   `json:"window_total_reqs"`
	WindowErrorReqs    int64   `json:"window_error_reqs"`
	ObservedP95MS      float64 `json:"observed_p95_ms"`
	BaselineP95MS      float64 `json:"baseline_p95_ms"`
}

// SLOBurnVerdict summarizes multi-window error-budget consumption and alert severity.
type SLOBurnVerdict struct {
	TargetAvailability    float64 `json:"target_availability"`
	ErrorBudgetFraction   float64 `json:"error_budget_fraction"`
	FastBurnRate          float64 `json:"fast_burn_rate"`
	SlowBurnRate          float64 `json:"slow_burn_rate"`
	BudgetRemainingPct    float64 `json:"budget_remaining_pct"`
	LatencyBreachRatio    float64 `json:"latency_breach_ratio"`
	Severity              string  `json:"severity"` // "page_critical", "ticket_warning", "elevated_watch", "healthy"
	AlertTriggered        bool    `json:"alert_triggered"`
	Summary               string  `json:"summary"`
}

// IncidentChangeEvent represents a topological change or operational event in the platform graph.
type IncidentChangeEvent struct {
	EventID             string    `json:"event_id"`
	NodeID              string    `json:"node_id"`
	Kind                string    `json:"kind"` // "deploy_release", "db_migration", "waf_policy", "traffic_surge", "host_saturation"
	Title               string    `json:"title"`
	TargetEdges         []string  `json:"target_edges"`          // downstream graph nodes affected by this node
	ConfounderFor       []string  `json:"confounder_for,omitempty"`
	OccurredMinutesAgo  float64   `json:"occurred_minutes_ago"`  // > 0 means preceded symptom onset
	PreChangeErrorRate  float64   `json:"pre_change_error_rate"`
	PostChangeErrorRate float64   `json:"post_change_error_rate"`
	PreChangeP95MS      float64   `json:"pre_change_p95_ms"`
	PostChangeP95MS     float64   `json:"post_change_p95_ms"`
}

// CausalRootCauseCandidate ranks a candidate operational event using SCM d-separation & Backdoor causal effect.
type CausalRootCauseCandidate struct {
	Rank                   int      `json:"rank"`
	EventID                string   `json:"event_id"`
	NodeID                 string   `json:"node_id"`
	Kind                   string   `json:"kind"`
	Title                  string   `json:"title"`
	CausalPath             []string `json:"causal_path"`
	DSeparated             bool     `json:"d_separated"`
	TemporalPrecedenceOK   bool     `json:"temporal_precedence_ok"`
	BackdoorAdjustmentSet  []string `json:"backdoor_adjustment_set,omitempty"`
	EstimatedCausalLiftPct float64  `json:"estimated_causal_lift_pct"`
	ConfidencePct          float64  `json:"confidence_pct"`
	Classification         string   `json:"classification"` // "primary_root_cause", "contributing_cause", "spurious_confounded", "d_separated_non_causal"
	CounterfactualAction   string   `json:"counterfactual_action"`
}

// IncidentCausalReport combines multi-window SLO burn evaluation with topological SCM root-cause ranking.
type IncidentCausalReport struct {
	ReportID          string                     `json:"report_id"`
	ServiceName       string                     `json:"service_name"`
	SymptomNode       string                     `json:"symptom_node"`
	DAGNodeCount      int                        `json:"dag_node_count"`
	DAGEdgeCount      int                        `json:"dag_edge_count"`
	SLOBurn           SLOBurnVerdict             `json:"slo_burn"`
	TopRootCauseID    string                     `json:"top_root_cause_id,omitempty"`
	TopRootCauseTitle string                     `json:"top_root_cause_title,omitempty"`
	TopConfidencePct  float64                    `json:"top_confidence_pct"`
	RankedCandidates  []CausalRootCauseCandidate `json:"ranked_candidates"`
	GraphDigestSHA256 string                     `json:"graph_digest_sha256"`
	CorrelatedAt      time.Time                  `json:"correlated_at"`
}

// EvaluateMultiWindowSLOBurn computes fast/slow error-budget burn rates and remaining budget percentage.
func EvaluateMultiWindowSLOBurn(pol SLOBurnPolicy, obs SLOBurnWindowObservation) SLOBurnVerdict {
	target := pol.TargetAvailability
	if target <= 0 || target >= 100 {
		target = 99.9
	}
	fastThresh := pol.FastBurnThreshold
	if fastThresh <= 0 {
		fastThresh = 14.4
	}
	slowThresh := pol.SlowBurnThreshold
	if slowThresh <= 0 {
		slowThresh = 6.0
	}
	latSLO := pol.LatencySLOP95MS
	if latSLO <= 0 {
		latSLO = 180.0
	}

	budgetFrac := (100.0 - target) / 100.0
	if budgetFrac < 1e-6 {
		budgetFrac = 0.001
	}

	calcRate := func(errs, total int64) float64 {
		if total <= 0 || errs <= 0 {
			return 0
		}
		errRatio := float64(errs) / float64(total)
		return math.Round((errRatio/budgetFrac)*100) / 100
	}

	fastBurn := calcRate(obs.FastErrorRequests, obs.FastTotalRequests)
	slowBurn := calcRate(obs.SlowErrorRequests, obs.SlowTotalRequests)

	remPct := 100.0
	if obs.WindowTotalReqs > 0 {
		allowedErrs := float64(obs.WindowTotalReqs) * budgetFrac
		if allowedErrs > 0 {
			consumed := (float64(obs.WindowErrorReqs) / allowedErrs) * 100.0
			remPct = math.Max(0, math.Min(100, math.Round((100.0-consumed)*10)/10))
		}
	}

	latRatio := 0.0
	if obs.ObservedP95MS > 0 {
		latRatio = math.Round((obs.ObservedP95MS/latSLO)*100) / 100
	}

	severity := "healthy"
	alert := false
	summary := fmt.Sprintf("Within %.2f%% availability SLO (fast=%.2fx, slow=%.2fx burn)", target, fastBurn, slowBurn)

	switch {
	case fastBurn >= fastThresh && slowBurn >= (slowThresh*0.5):
		severity = "page_critical"
		alert = true
		summary = fmt.Sprintf("Critical multi-window SLO burn %.2fx fast / %.2fx slow (> %.1fx page threshold)", fastBurn, slowBurn, fastThresh)
	case slowBurn >= slowThresh || latRatio >= 1.5:
		severity = "ticket_warning"
		alert = true
		summary = fmt.Sprintf("Sustained SLO budget burn %.2fx slow (p95 %.1fms vs %.1fms target)", slowBurn, obs.ObservedP95MS, latSLO)
	case fastBurn >= 2.0 || slowBurn >= 1.5 || latRatio >= 1.1:
		severity = "elevated_watch"
		summary = fmt.Sprintf("Elevated error-budget burn %.2fx fast / %.2fx slow (watch window active)", fastBurn, slowBurn)
	}

	return SLOBurnVerdict{
		TargetAvailability:  target,
		ErrorBudgetFraction: budgetFrac,
		FastBurnRate:        fastBurn,
		SlowBurnRate:        slowBurn,
		BudgetRemainingPct:  remPct,
		LatencyBreachRatio:  latRatio,
		Severity:            severity,
		AlertTriggered:      alert,
		Summary:             summary,
	}
}

func shortestCausalPath(dag *CausalDAG, start, goal string) []string {
	if start == goal {
		return []string{start}
	}
	type item struct {
		node string
		path []string
	}
	visited := map[string]bool{start: true}
	q := []item{{node: start, path: []string{start}}}
	for len(q) > 0 {
		cur := q[0]
		q = q[1:]
		nexts := make([]string, 0, len(dag.Children[cur.node]))
		for ch := range dag.Children[cur.node] {
			nexts = append(nexts, ch)
		}
		sort.Strings(nexts)
		for _, ch := range nexts {
			if visited[ch] {
				continue
			}
			np := append(append([]string(nil), cur.path...), ch)
			if ch == goal {
				return np
			}
			visited[ch] = true
			q = append(q, item{node: ch, path: np})
		}
	}
	return nil
}

// CorrelateIncidentRootCauses builds a Structural Causal Model DAG over operational change events,
// applies Lauritzen-Spiegelhalter d-separation and Pearl Backdoor confounder adjustment, and ranks root causes.
func CorrelateIncidentRootCauses(
	pol SLOBurnPolicy,
	obs SLOBurnWindowObservation,
	events []IncidentChangeEvent,
) IncidentCausalReport {
	svc := strings.TrimSpace(pol.ServiceName)
	if svc == "" {
		svc = "edge-service"
	}
	symptom := "slo_symptom:" + svc
	dag := NewCausalDAG()
	dag.Nodes[symptom] = true
	edgeCnt := 0

	confounders := make([]string, 0)
	for _, ev := range events {
		nid := strings.TrimSpace(ev.NodeID)
		if nid == "" {
			nid = ev.EventID
		}
		dag.Nodes[nid] = true
		for _, dst := range ev.TargetEdges {
			t := strings.TrimSpace(dst)
			if t == "symptom" {
				t = symptom
			}
			if t != "" && t != nid {
				dag.AddEdge(nid, t)
				edgeCnt++
			}
		}
		for _, cTarget := range ev.ConfounderFor {
			ct := strings.TrimSpace(cTarget)
			if ct == "symptom" {
				ct = symptom
			}
			if ct != "" && ct != nid {
				dag.AddEdge(nid, ct)
				edgeCnt++
			}
		}
		if ev.Kind == "traffic_surge" {
			confounders = append(confounders, nid)
		}
	}

	burn := EvaluateMultiWindowSLOBurn(pol, obs)
	candidates := make([]CausalRootCauseCandidate, 0, len(events))

	for _, ev := range events {
		nid := strings.TrimSpace(ev.NodeID)
		if nid == "" {
			nid = ev.EventID
		}
		path := shortestCausalPath(dag, nid, symptom)
		var adjSet []string
		for _, c := range confounders {
			if c != nid {
				adjSet = append(adjSet, c)
			}
		}
		dSep := dag.IsDSeparated(nid, symptom, adjSet)
		precedes := ev.OccurredMinutesAgo >= 0

		errDeltaPct := math.Max(0, (ev.PostChangeErrorRate-ev.PreChangeErrorRate)*100.0)
		latLiftPct := 0.0
		if ev.PreChangeP95MS > 0 && ev.PostChangeP95MS > ev.PreChangeP95MS {
			latLiftPct = ((ev.PostChangeP95MS - ev.PreChangeP95MS) / ev.PreChangeP95MS) * 100.0
		}

		// Backdoor-adjusted causal lift attenuates raw lift when confounded or lacking directed path
		rawLift := errDeltaPct*8.5 + latLiftPct*0.35
		if len(adjSet) > 0 && ev.Kind != "traffic_surge" {
			// Verify backdoor validity on DAG when possible
			if !dag.VerifyBackdoorCriterion(nid, symptom, adjSet) {
				adjSet = nil
			}
		}

		var (
			conf  float64
			class string
			remed string
		)
		switch {
		case len(path) == 0 || dSep:
			conf = 4.0
			rawLift = 0
			class = "d_separated_non_causal"
			remed = fmt.Sprintf("Do not roll back %s: d-separated from %s in causal graph.", ev.Title, symptom)
		case !precedes:
			conf = 9.0
			rawLift *= 0.1
			class = "spurious_confounded"
			remed = fmt.Sprintf("Occurred after symptom onset; treat %s as downstream effect, not root cause.", ev.Title)
		default:
			proximityBoost := math.Max(0.35, 1.0/(1.0+ev.OccurredMinutesAgo/25.0))
			hopFactor := 1.0 / float64(max(1, len(path)-1))
			conf = math.Min(98.5, 32.0+rawLift*proximityBoost*0.65+hopFactor*24.0)
			if ev.Kind == "traffic_surge" && len(events) > 1 {
				conf = math.Min(conf, 54.0)
				class = "contributing_cause"
				remed = "Maintain horizontal autoscaler headroom while remediating primary software/schema root cause."
			} else if conf >= 62.0 {
				class = "primary_root_cause"
				remed = counterfactualActionForKind(ev.Kind, ev.Title)
			} else {
				class = "contributing_cause"
				remed = counterfactualActionForKind(ev.Kind, ev.Title)
			}
		}

		candidates = append(candidates, CausalRootCauseCandidate{
			EventID:                ev.EventID,
			NodeID:                 nid,
			Kind:                   ev.Kind,
			Title:                  ev.Title,
			CausalPath:             path,
			DSeparated:             dSep,
			TemporalPrecedenceOK:   precedes,
			BackdoorAdjustmentSet:  adjSet,
			EstimatedCausalLiftPct: math.Round(rawLift*10) / 10,
			ConfidencePct:          math.Round(conf*10) / 10,
			Classification:         class,
			CounterfactualAction:   remed,
		})
	}

	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].ConfidencePct != candidates[j].ConfidencePct {
			return candidates[i].ConfidencePct > candidates[j].ConfidencePct
		}
		return candidates[i].EventID < candidates[j].EventID
	})
	for i := range candidates {
		candidates[i].Rank = i + 1
	}

	h := sha256.New()
	fmt.Fprintf(h, "rawgo-causal-rca-v1|%s|%.2f|%.2f|", svc, burn.FastBurnRate, burn.SlowBurnRate)
	for _, c := range candidates {
		fmt.Fprintf(h, "%s:%.1f:%t|", c.EventID, c.ConfidencePct, c.DSeparated)
	}
	dig := hex.EncodeToString(h.Sum(nil))

	rep := IncidentCausalReport{
		ReportID:          "rca_" + dig[:16],
		ServiceName:       svc,
		SymptomNode:       symptom,
		DAGNodeCount:      len(dag.Nodes),
		DAGEdgeCount:      edgeCnt,
		SLOBurn:           burn,
		RankedCandidates:  candidates,
		GraphDigestSHA256: dig,
		CorrelatedAt:      time.Now().UTC(),
	}
	if len(candidates) > 0 {
		rep.TopRootCauseID = candidates[0].EventID
		rep.TopRootCauseTitle = candidates[0].Title
		rep.TopConfidencePct = candidates[0].ConfidencePct
	}
	return rep
}

func counterfactualActionForKind(kind, title string) string {
	switch kind {
	case "deploy_release":
		return fmt.Sprintf("Counterfactual do(release=prev): fenced rollback of %s restores pre-deploy error budget.", title)
	case "db_migration":
		return fmt.Sprintf("Counterfactual do(index_lock=0): throttle backfill or revert migration %s.", title)
	case "waf_policy":
		return fmt.Sprintf("Counterfactual do(waf=monitor): relax false-positive rule in %s.", title)
	default:
		return fmt.Sprintf("Inspect & isolate upstream dependency change %s.", title)
	}
}
