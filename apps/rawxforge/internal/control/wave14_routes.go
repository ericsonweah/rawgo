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

func (s *Service) registerWave14Routes(rt *router.Router) {
	// =========================================================================
	// 1. Zero-Knowledge Proof (ZKP) Schnorr / Pedersen Audit & Solvency (/billing)
	// =========================================================================
	rt.Post("/billing/zkp-audits/generate", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		minBuf, _ := strconv.ParseInt(strings.TrimSpace(r.FormValue("min_buffer_minor")), 10, 64)
		bits, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("range_bits")))
		rec, err := s.GenerateOrgZKPSolvencyAudit(r.Context(), u, GenerateZKPAuditInput{
			OrgID:          orgID,
			MinBufferMinor: minBuf,
			RangeBits:      bits,
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Generated & verified ZKP Pedersen/Schnorr Quota & Solvency proof %s (Merkle %s).",
				rec.AuditID, rec.LiabilityMerkleRootHex[:12])
		}
		s.redirectWithSafeFlash(w, r, "/billing", orgID, "", msg, err)
	})

	rt.Post("/billing/zkp-audits/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		auditID := strings.TrimSpace(r.FormValue("audit_id"))
		rep, err := s.VerifyOrgZKPSolvencyAudit(r.Context(), u, orgID, auditID)
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Independently verified ZKP bundle %s (%d quota commitments + Merkle root + Schnorr anchor).",
				rep.AuditID, rep.QuotaMetricsVerified)
		}
		s.redirectWithSafeFlash(w, r, "/billing", orgID, "", msg, err)
	})

	rt.Get("/api/v1/zkp-audits", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgZKPSolvencyAudits(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"audits": items})
	})

	rt.Post("/api/v1/zkp-audits", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in GenerateZKPAuditInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.GenerateOrgZKPSolvencyAudit(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Post("/api/v1/zkp-audits/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in struct {
			OrgID   string `json:"org_id"`
			AuditID string `json:"audit_id"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rep, err := s.VerifyOrgZKPSolvencyAudit(r.Context(), u, in.OrgID, in.AuditID)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	})

	// =========================================================================
	// 2. BFT + MPC Multi-Party Threshold Key & Vault Ceremony (/profiles)
	// =========================================================================
	rt.Post("/profiles/threshold-ceremonies/start", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		thresh, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("threshold")))
		total, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("total_custodians")))
		rec, err := s.StartOrgThresholdCeremony(r.Context(), u, StartThresholdCeremonyInput{
			OrgID:           orgID,
			Name:            r.FormValue("name"),
			Threshold:       thresh,
			TotalCustodians: total,
			ChallengeTag:    r.FormValue("challenge_tag"),
			CustodiansCSV:   r.FormValue("custodians_csv"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Initialized %d-of-%d Feldman VSS + BFT Threshold Ceremony %s.", rec.Threshold, rec.TotalCustodians, rec.Name)
		}
		s.redirectWithSafeFlash(w, r, "/profiles", orgID, "", msg, err)
	})

	rt.Post("/profiles/threshold-ceremonies/contribute", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.ContributeOrgThresholdCeremony(r.Context(), u, ContributeThresholdCeremonyInput{
			OrgID:               orgID,
			CeremonyID:          r.FormValue("ceremony_id"),
			CustodianID:         r.FormValue("custodian_id"),
			SimulateEquivocator: r.FormValue("simulate_equivocator"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Ceremony %s at %d/%d DLEQ shares (quorum=%t, BFT finalized=%t).",
				rec.Name, rec.PartialsSubmitted, rec.Threshold, rec.QuorumReached, rec.BFTFinalized)
		}
		s.redirectWithSafeFlash(w, r, "/profiles", orgID, "", msg, err)
	})

	rt.Get("/api/v1/threshold-ceremonies", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgThresholdCeremonies(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ceremonies": items})
	})

	rt.Post("/api/v1/threshold-ceremonies/start", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in StartThresholdCeremonyInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.StartOrgThresholdCeremony(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Post("/api/v1/threshold-ceremonies/contribute", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in ContributeThresholdCeremonyInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.ContributeOrgThresholdCeremony(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 3. Deterministic Temporal Workflow Saga & Durable Compensation (/deployments)
	// =========================================================================
	rt.Post("/deployments/sagas/execute", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		envID := strings.TrimSpace(r.FormValue("env_id"))
		rec, err := s.ExecuteEnvWorkflowSaga(r.Context(), u, ExecuteWorkflowSagaInput{
			OrgID:      orgID,
			EnvID:      envID,
			SagaName:   r.FormValue("saga_name"),
			FailStepID: r.FormValue("fail_step_id"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Saga %s -> %s (%d/%d forward steps, %d reverse compensations).",
				rec.SagaName, strings.ToUpper(rec.Outcome), rec.CompletedSteps, rec.TotalSteps, rec.CompensatedSteps)
		}
		s.redirectWithSafeFlash(w, r, "/deployments", orgID, envID, msg, err)
	})

	rt.Post("/deployments/sagas/replay", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.ReplayEnvWorkflowSaga(r.Context(), u, orgID, r.FormValue("saga_id"))
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Deterministically replayed saga %s (%d replay hits, journal SHA-256 %s).",
				rec.SagaName, rec.ReplayHits, rec.JournalDigestSHA256[:12])
		}
		s.redirectWithSafeFlash(w, r, "/deployments", orgID, rec.EnvID, msg, err)
	})

	rt.Get("/api/v1/workflow-sagas", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgWorkflowSagas(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"sagas": items})
	})

	rt.Post("/api/v1/workflow-sagas/execute", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in ExecuteWorkflowSagaInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.ExecuteEnvWorkflowSaga(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Post("/api/v1/workflow-sagas/replay", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in struct {
			OrgID  string `json:"org_id"`
			SagaID string `json:"saga_id"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.ReplayEnvWorkflowSaga(r.Context(), u, in.OrgID, in.SagaID)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 4. Columnar OLAP Telemetry Lakehouse & Vectorized Rollups (/observability)
	// =========================================================================
	rt.Post("/observability/olap/ingest", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		cnt, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("synthetic_count")))
		rec, err := s.IngestOrgOLAPLakehouse(r.Context(), u, IngestOLAPLakehouseInput{
			OrgID:          orgID,
			ServerID:       r.FormValue("server_id"),
			SyntheticCount: cnt,
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Ingested dictionary/RLE columnar block (%d total rows, %.2fx compression, %dµs rollup).",
				rec.TotalRowsStored, rec.CompressionRatio, rec.LastExecMicros)
		}
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", msg, err)
	})

	rt.Post("/observability/olap/query", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		minLat, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("min_latency_ms")), 64)
		rec, err := s.QueryOrgOLAPLakehouse(r.Context(), u, QueryOLAPLakehouseInput{
			OrgID:            orgID,
			GroupByDimension: r.FormValue("group_by_dimension"),
			FilterService:    r.FormValue("filter_service"),
			FilterRegion:     r.FormValue("filter_region"),
			MinLatencyMS:     minLat,
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Vectorized OLAP scan completed in %dµs (%d scanned / %d zone-map pruned blocks, %d rows).",
				rec.LastExecMicros, rec.ScannedBlocks, rec.PrunedBlocks, rec.MatchedRows)
		}
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", msg, err)
	})

	rt.Get("/api/v1/olap-lakehouse", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		rec, err := s.GetOrgOLAPLakehouse(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Post("/api/v1/olap-lakehouse/ingest", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in IngestOLAPLakehouseInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 256*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.IngestOrgOLAPLakehouse(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Post("/api/v1/olap-lakehouse/query", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in QueryOLAPLakehouseInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.QueryOrgOLAPLakehouse(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})
}
