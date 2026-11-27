package control

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/router"
)

func parseBoolFormSwitch(v string) bool {
	s := strings.ToLower(strings.TrimSpace(v))
	return s == "on" || s == "true" || s == "1" || s == "yes"
}

func (s *Service) registerWave20Routes(rt *router.Router) {
	// =========================================================================
	// 1. Equality Saturation / E-Graph Query & Routing Rule Optimizer (/networking)
	// =========================================================================
	rt.Post("/networking/egraph-optimizer/optimize", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		envID := strings.TrimSpace(r.FormValue("env_id"))
		maxIters, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("max_iters")))
		nodeLimit, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("node_limit")))

		rec, err := s.RunOrgEGraphRoutingOptimize(r.Context(), u, RunEGraphRoutingOptimizeInput{
			OrgID:     orgID,
			EnvID:     envID,
			PlanName:  r.FormValue("plan_name"),
			Preset:    r.FormValue("preset"),
			InputExpr: r.FormValue("input_expr"),
			MaxIters:  maxIters,
			NodeLimit: nodeLimit,
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("E-Graph Equality Saturation %s on %s: %.1f µs -> %.1f µs (-%.1f%% latency, %d e-classes).",
				rec.Verdict, rec.PlanName, rec.OriginalCostUS, rec.OptimizedCostUS, rec.LatencyReductionPct, rec.EClassesCount)
		}
		s.redirectWithSafeFlash(w, r, "/networking", orgID, envID, msg, err)
	})

	rt.Get("/api/v1/egraph-plans", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgEGraphRoutingPlans(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"plans": items})
	})

	rt.Post("/api/v1/egraph-plans/optimize", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunEGraphRoutingOptimizeInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgEGraphRoutingOptimize(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 2. Timed Automata (DBM Clock Zones) SLA & Lease Protocol Verifier (/projects)
	// =========================================================================
	rt.Post("/projects/timedauto-lease/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		hbMS, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("heartbeat_interval_ms")))
		ttlMS, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("leader_lease_ttl_ms")))
		guardMS, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("standby_promote_guard_ms")))
		skewMS, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("max_clock_skew_ms")))
		skewDrill := parseBoolFormSwitch(r.FormValue("inject_clock_skew_drill"))

		rec, err := s.RunOrgTimedAutoLeaseVerify(r.Context(), u, RunTimedAutoLeaseInput{
			OrgID:                 orgID,
			ProjectID:             r.FormValue("project_id"),
			ProtocolName:          r.FormValue("protocol_name"),
			Preset:                r.FormValue("preset"),
			HeartbeatIntervalMS:   hbMS,
			LeaderLeaseTTLMS:      ttlMS,
			StandbyPromoteGuardMS: guardMS,
			MaxClockSkewMS:        skewMS,
			InjectClockSkewDrill:  skewDrill,
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Timed Automaton DBM verifier %s on %s (%d ExtraLU+ clock zones explored, split-brain-free=%v).",
				rec.Verdict, rec.ProtocolName, rec.ExploredClockZones, rec.SplitBrainFree)
		}
		s.redirectWithSafeFlash(w, r, "/projects", orgID, "", msg, err)
	})

	rt.Get("/api/v1/timedauto-certs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgTimedAutoLeaseCerts(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"certs": items})
	})

	rt.Post("/api/v1/timedauto-certs/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunTimedAutoLeaseInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgTimedAutoLeaseVerify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 3. Topological Data Analysis / Persistent Homology Anomaly Detector (/observability)
	// =========================================================================
	rt.Post("/observability/tda-homology/detect", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		maxRad, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("max_filtration_radius")), 64)
		h1Thresh, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("h1_lifetime_threshold")), 64)
		bnThresh, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("bottleneck_threshold")), 64)

		rec, err := s.RunOrgTDAPhaseAnomalyDetect(r.Context(), u, RunTDAPhaseAnomalyInput{
			OrgID:               orgID,
			WindowLabel:         r.FormValue("window_label"),
			Preset:              r.FormValue("preset"),
			MaxFiltrationRadius: maxRad,
			H1LifetimeThreshold: h1Thresh,
			BottleneckThreshold: bnThresh,
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Vietoris-Rips Persistent Homology %s on %s (max H1 loop=%.3f, Bottleneck dB(H1)=%.3f, Landscape L2=%.3f).",
				rec.Verdict, rec.WindowLabel, rec.MaxH1LoopLifetime, rec.BottleneckDistanceH1, rec.LandscapeL2DriftH1)
		}
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", msg, err)
	})

	rt.Get("/api/v1/tda-anomalies", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgTDAPhaseAnomalies(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"anomalies": items})
	})

	rt.Post("/api/v1/tda-anomalies/detect", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunTDAPhaseAnomalyInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgTDAPhaseAnomalyDetect(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 4. Session Types / Multiparty Protocol Fidelity Checker (/deployments)
	// =========================================================================
	rt.Post("/deployments/sessiontype-cutover/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		envID := strings.TrimSpace(r.FormValue("env_id"))
		desyncDrill := parseBoolFormSwitch(r.FormValue("inject_branch_desync_drill"))

		rec, err := s.RunOrgSessionProtocolCheck(r.Context(), u, RunSessionProtocolCheckInput{
			OrgID:                   orgID,
			EnvID:                   envID,
			ProtocolName:            r.FormValue("protocol_name"),
			Preset:                  r.FormValue("preset"),
			InjectBranchDesyncDrill: desyncDrill,
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Multiparty Session Fidelity %s on %s (fidelity %d%%, deadlock-free=%v, linear fencing=%v).",
				rec.Verdict, rec.ProtocolName, rec.FidelityScorePct, rec.DeadlockFree, rec.LinearSingleUseVerified)
		}
		s.redirectWithSafeFlash(w, r, "/deployments", orgID, envID, msg, err)
	})

	rt.Get("/api/v1/sessiontype-checks", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgSessionProtocolChecks(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"checks": items})
	})

	rt.Post("/api/v1/sessiontype-checks/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunSessionProtocolCheckInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgSessionProtocolCheck(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})
}
