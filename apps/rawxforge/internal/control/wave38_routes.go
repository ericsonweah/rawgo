package control

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/router"
)

func (s *Service) registerWave38Routes(rt *router.Router) {
	// =========================================================================
	// 1. ADMM Multi-Tenant Power & IOPS Consensus Solver (/servers)
	// =========================================================================
	rt.Post("/servers/admmconvex/solve", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgADMMConvexSolve(r.Context(), u, RunADMMConvexInput{
			OrgID:       orgID,
			ServerID:    r.FormValue("server_id"),
			ClusterName: r.FormValue("cluster_name"),
			Preset:      r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("ADMM Consensus %s on %s (power=%.1fW/%.1fW, rho=%.2f, ||r||=%.1e, host_agent=%v).",
				rec.Verdict, rec.ClusterName, rec.TotalConsensusPowerW, rec.HostBreakerCapW, rec.FinalPenaltyRho, rec.PrimalResidualNorm, rec.HostAgentVerified)
		}
		s.redirectWithSafeFlash(w, r, "/servers", orgID, "", msg, err)
	})

	rt.Get("/api/v1/admmconvex-plans", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgADMMConvexPlans(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"plans": items})
	})

	rt.Post("/api/v1/admmconvex-plans/solve", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunADMMConvexInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgADMMConvexSolve(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 2. Edmonds-Karp & Dinic Max-Flow / Min-Cut Certifier (/networking)
	// =========================================================================
	rt.Post("/networking/edmondskarp/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgEdmondsKarpCertify(r.Context(), u, RunEdmondsKarpInput{
			OrgID:      orgID,
			ServerID:   r.FormValue("server_id"),
			FabricName: r.FormValue("fabric_name"),
			Preset:     r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Edmonds-Karp MaxFlow/MinCut %s on %s (F*=%.1f Gbps, cut=%.1f Gbps, N-1=%.1f Gbps, host_agent=%v).",
				rec.Verdict, rec.FabricName, rec.MaxFlowGbps, rec.MinCutCapacityGbps, rec.WorstNMinus1FlowGbps, rec.HostAgentVerified)
		}
		s.redirectWithSafeFlash(w, r, "/networking", orgID, "", msg, err)
	})

	rt.Get("/api/v1/edmondskarp-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgEdmondsKarpProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/edmondskarp-proofs/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunEdmondsKarpInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgEdmondsKarpCertify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 3. Stochastic Benders Decomposition Failover Planner (/deployments)
	// =========================================================================
	rt.Post("/deployments/bendersdecomp/plan", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgBendersDecompPlan(r.Context(), u, RunBendersDecompInput{
			OrgID:       orgID,
			PlannerName: r.FormValue("planner_name"),
			Preset:      r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Benders Decomposition %s on %s (LB=$%.1f, UB=$%.1f/$%.0f, cuts=%d+%d, shed=%.1f kRPS).",
				rec.Verdict, rec.PlannerName, rec.MasterLowerBoundUSD, rec.IncumbentUpperBoundUSD, rec.HourlyBudgetUSD, rec.OptimalityCutsAdded, rec.FarkasFeasibilityCutsAdded, rec.PeakUnservedShedKRPS)
		}
		s.redirectWithSafeFlash(w, r, "/deployments", orgID, "", msg, err)
	})

	rt.Get("/api/v1/bendersdecomp-plans", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgBendersDecompPlans(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"plans": items})
	})

	rt.Post("/api/v1/bendersdecomp-plans/plan", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunBendersDecompInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgBendersDecompPlan(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 4. Xiao-Nesterov Regularized Primal-Dual Averaging (/billing)
	// =========================================================================
	rt.Post("/billing/dualaveraging/optimize", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgDualAveragingOptimize(r.Context(), u, RunDualAveragingInput{
			OrgID:          orgID,
			ControllerName: r.FormValue("controller_name"),
			Preset:         r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Xiao-Nesterov Dual Averaging %s on %s (primal=$%.1f/$%.0f, d*=$%.1f, -%.1f%% vs Uniform).",
				rec.Verdict, rec.ControllerName, rec.ErgodicPrimalObjUSD, rec.BudgetCapUSD, rec.NesterovDualLowerUSD, rec.SavingsVsUniformPct)
		}
		s.redirectWithSafeFlash(w, r, "/billing", orgID, "", msg, err)
	})

	rt.Get("/api/v1/dualaveraging-plans", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgDualAveragingPlans(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"plans": items})
	})

	rt.Post("/api/v1/dualaveraging-plans/optimize", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunDualAveragingInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgDualAveragingOptimize(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})
}
