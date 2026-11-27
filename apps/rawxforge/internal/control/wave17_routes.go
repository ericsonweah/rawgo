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

func parseBoolFormField(r *http.Request, name string) bool {
	v := strings.ToLower(strings.TrimSpace(r.FormValue(name)))
	return v == "true" || v == "on" || v == "1" || v == "yes"
}

func (s *Service) registerWave17Routes(rt *router.Router) {
	// =========================================================================
	// 1. BFT Transparency Log & Gossip Split-View Detector (/observability)
	// =========================================================================
	rt.Post("/observability/transparency-gossip/append", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		res, err := s.AppendOrgTransparencyEntry(r.Context(), u, AppendTransparencyEntryInput{
			OrgID:     orgID,
			DomainTag: r.FormValue("domain_tag"),
			SubjectID: r.FormValue("subject_id"),
			Payload:   r.FormValue("payload"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Anchored RFC 9162 Merkle leaf #%d (%s:%s) -> tree_size=%d root=%s…",
				res.Entry.LeafIndex, res.Entry.DomainTag, res.Entry.SubjectID, res.Checkpoint.TreeSize, res.Checkpoint.RootHashHex[:16])
		}
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", msg, err)
	})

	rt.Post("/observability/transparency-gossip/audit", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		minQ, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("min_witness_quorum")))
		rec, err := s.RunOrgTransparencyGossipAudit(r.Context(), u, RunTransparencyGossipAuditInput{
			OrgID:            orgID,
			MinWitnessQuorum: minQ,
			InjectSplitView:  parseBoolFormField(r, "inject_split_view"),
		})
		msg := ""
		if err == nil {
			if rec.EquivocationDetected {
				msg = fmt.Sprintf("Byzantine Gossip Detector caught %s (%s vs %s) — proof SHA-256 %s…",
					rec.Verdict, rec.EquivocationObserverA, rec.EquivocationObserverB, rec.EquivocationProofSHA256[:16])
			} else {
				msg = fmt.Sprintf("RFC 9162 witness gossip %s (%d/%d regional witnesses verified, %d consistency proofs valid).",
					rec.Verdict, rec.VerifiedWitnesses, rec.RequiredWitnesses, rec.VerifiedConsistencyProofs)
			}
		}
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", msg, err)
	})

	rt.Get("/api/v1/transparency-gossip", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgTransparencyGossipAudits(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"audits": items})
	})

	rt.Post("/api/v1/transparency-gossip/append", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in AppendTransparencyEntryInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		res, err := s.AppendOrgTransparencyEntry(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, res)
	})

	rt.Get("/api/v1/transparency-gossip/prove", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
		firstSz, _ := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("first_size")))
		secondSz, _ := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("second_size")))
		bundle, err := s.ProveOrgTransparencyConsistency(r.Context(), u, orgID, firstSz, secondSz)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, bundle)
	})

	rt.Post("/api/v1/transparency-gossip/audit", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunTransparencyGossipAuditInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgTransparencyGossipAudit(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 2. Confidential Multi-Party SQL / PSI Cohort Analytics (/billing)
	// =========================================================================
	rt.Post("/billing/psi-cohort/analyze", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		minK, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("min_k_anonymity")))
		rec, err := s.RunOrgPSICohortAnalytics(r.Context(), u, RunPSICohortInput{
			OrgID:              orgID,
			TenantCohortLabel:  r.FormValue("tenant_cohort_label"),
			PartnerCohortLabel: r.FormValue("partner_cohort_label"),
			Preset:             r.FormValue("preset"),
			MinKAnonymity:      minK,
			TenantCohortCSV:    r.FormValue("tenant_cohort_csv"),
			PartnerCohortCSV:   r.FormValue("partner_cohort_csv"),
		})
		msg := ""
		if err == nil {
			if rec.KAnonymitySatisfied {
				msg = fmt.Sprintf("Confidential ECDH-PSI + SPDZ SQL join %s (%d intersecting members, $%.2f attributed, 0 raw IDs exposed).",
					rec.Verdict, rec.IntersectionCardinality, float64(rec.CombinedAttributedMinor)/100.0)
			} else {
				msg = fmt.Sprintf("Confidential PSI join suppressed (%s): intersection %d < k=%d threshold.",
					rec.Verdict, rec.IntersectionCardinality, rec.MinKAnonymity)
			}
		}
		s.redirectWithSafeFlash(w, r, "/billing", orgID, "", msg, err)
	})

	rt.Get("/api/v1/psi-cohorts", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgPSICohortAnalytics(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"queries": items})
	})

	rt.Post("/api/v1/psi-cohorts/analyze", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunPSICohortInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 128*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgPSICohortAnalytics(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 3. Deterministic Discrete-Event Network & Cutover Digital Twin (/deployments)
	// =========================================================================
	rt.Post("/deployments/digital-twin/simulate", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		envID := strings.TrimSpace(r.FormValue("env_id"))
		rps, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("target_rps")), 64)
		latMS, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("base_service_latency_ms")), 64)
		replicas, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("worker_replicas")))
		conc, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("per_replica_concurrency")))
		qDepth, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("max_queue_depth")))
		timeoutMS, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("client_timeout_ms")), 64)
		retries, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("max_retries")))
		partDur, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("partition_duration_ms")), 64)
		partDrop, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("partition_drop_pct")), 64)
		seed, _ := strconv.ParseUint(strings.TrimSpace(r.FormValue("seed")), 10, 64)

		rec, err := s.RunOrgCutoverDigitalTwin(r.Context(), u, RunCutoverDigitalTwinInput{
			OrgID:                  orgID,
			EnvID:                  envID,
			ScenarioLabel:          r.FormValue("scenario_label"),
			TargetRPS:              rps,
			BaseServiceLatencyMS:   latMS,
			WorkerReplicas:         replicas,
			PerReplicaConcurrency:  conc,
			MaxQueueDepth:          qDepth,
			ClientTimeoutMS:        timeoutMS,
			MaxRetries:             retries,
			InjectNetworkPartition: parseBoolFormField(r, "inject_network_partition"),
			PartitionDurationMS:    partDur,
			PartitionDropPct:       partDrop,
			Seed:                   seed,
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Cutover Digital Twin %s (seed=%d) -> %s (p99=%.2fms, retryAmp=%.2fx, drain=%.1fms).",
				rec.ScenarioLabel, rec.Seed, rec.Verdict, rec.P99LatencyMS, rec.RetryAmplificationFactor, rec.DrainCompletionMS)
		}
		s.redirectWithSafeFlash(w, r, "/deployments", orgID, envID, msg, err)
	})

	rt.Get("/api/v1/digital-twins", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgCutoverDigitalTwins(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"runs": items})
	})

	rt.Post("/api/v1/digital-twins/simulate", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunCutoverDigitalTwinInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgCutoverDigitalTwin(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Post("/api/v1/digital-twins/compare", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in CompareCutoverDigitalTwinsInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		cmp, err := s.CompareOrgCutoverDigitalTwins(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, cmp)
	})

	// =========================================================================
	// 4. Supply-Chain Binary Reproducibility & Deterministic Tar/ELF Verifier (/servers)
	// =========================================================================
	rt.Post("/servers/repro-build/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		envID := strings.TrimSpace(r.FormValue("env_id"))
		rec, err := s.RunOrgArtifactReproducibilityVerify(r.Context(), u, VerifyReproducibilityInput{
			OrgID:                  orgID,
			ServerID:               r.FormValue("server_id"),
			EnvID:                  envID,
			ArtifactLabel:          r.FormValue("artifact_label"),
			SourcePath:             r.FormValue("source_path"),
			RequireStrippedSymbols: parseBoolFormField(r, "require_stripped_symbols"),
			InjectTimestampDrift:   parseBoolFormField(r, "inject_timestamp_drift"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Supply-chain reproducibility verification on %s -> %s (identical=%t, %d entries, tar SHA-256 %s…).",
				rec.ServerName, rec.Verdict, rec.BitForBitIdentical, rec.EntryCount, rec.Pass1CanonicalTarSHA256[:16])
		}
		s.redirectWithSafeFlash(w, r, "/servers", orgID, envID, msg, err)
	})

	rt.Get("/api/v1/repro-receipts", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgReproducibilityReceipts(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"receipts": items})
	})

	rt.Post("/api/v1/repro-receipts/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in VerifyReproducibilityInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgArtifactReproducibilityVerify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})
}
