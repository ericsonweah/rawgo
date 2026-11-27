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

func (s *Service) registerWave16Routes(rt *router.Router) {
	// =========================================================================
	// 1. Erasure-Coded Reed-Solomon Multi-Cloud Geo-Dispersed Backup Vault (/networking)
	// =========================================================================
	rt.Post("/networking/erasure-vault/encode", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		envID := strings.TrimSpace(r.FormValue("env_id"))
		k, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("data_shards")))
		m, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("parity_shards")))
		rec, err := s.EncodeOrgErasureBackupVault(r.Context(), u, EncodeErasureVaultInput{
			OrgID:        orgID,
			EnvID:        envID,
			ArchiveLabel: r.FormValue("archive_label"),
			DataShards:   k,
			ParityShards: m,
			SnapshotText: r.FormValue("snapshot_text"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Dispersed Reed-Solomon (%d+%d) backup archive %s across %d cloud regions (%.2fx overhead).",
				rec.DataShards, rec.ParityShards, rec.ArchiveLabel, rec.TotalShards, rec.StorageOverheadRatio)
		}
		s.redirectWithSafeFlash(w, r, "/networking", orgID, envID, msg, err)
	})

	rt.Post("/networking/erasure-vault/fault", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.InjectOrgErasureVaultFault(r.Context(), u, FaultErasureVaultInput{
			OrgID:           orgID,
			VaultID:         r.FormValue("vault_id"),
			ShardIndicesCSV: r.FormValue("shard_indices_csv"),
			FaultMode:       r.FormValue("fault_mode"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Simulated regional %s on %s -> %s (%d/%d healthy shards).",
				defaultStr(r.FormValue("fault_mode"), "bitrot"), rec.ArchiveLabel, rec.QuorumStatus, rec.HealthyShards, rec.TotalShards)
		}
		s.redirectWithSafeFlash(w, r, "/networking", orgID, "", msg, err)
	})

	rt.Post("/networking/erasure-vault/heal", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.HealOrgErasureBackupVault(r.Context(), u, HealErasureVaultInput{
			OrgID:   orgID,
			VaultID: r.FormValue("vault_id"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Self-healed %s via Gauss-Jordan GF(2^8) reconstruction (%d/%d healthy shards, SHA-256 verified).",
				rec.ArchiveLabel, rec.HealthyShards, rec.TotalShards)
		}
		s.redirectWithSafeFlash(w, r, "/networking", orgID, "", msg, err)
	})

	rt.Get("/api/v1/erasure-vaults", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgErasureVaults(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"vaults": items})
	})

	rt.Post("/api/v1/erasure-vaults/encode", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in EncodeErasureVaultInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 128*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.EncodeOrgErasureBackupVault(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Post("/api/v1/erasure-vaults/fault", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in FaultErasureVaultInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.InjectOrgErasureVaultFault(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Post("/api/v1/erasure-vaults/heal", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in HealErasureVaultInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.HealOrgErasureBackupVault(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 2. Formal Temporal Logic (LTL / Büchi) Deployment Safety Model Checker (/deployments)
	// =========================================================================
	rt.Post("/deployments/buchi-ltl/check", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		envID := strings.TrimSpace(r.FormValue("env_id"))
		maxR, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("max_canary_retries")))
		rec, err := s.RunEnvBuchiSafetyCheck(r.Context(), u, RunBuchiSafetyCheckInput{
			OrgID:                orgID,
			EnvID:                envID,
			ReleaseName:          r.FormValue("release_name"),
			Preset:               r.FormValue("preset"),
			RequireAuthGate:      r.FormValue("require_auth_gate") == "true" || r.FormValue("require_auth_gate") == "on",
			RequireEpochFencing:  r.FormValue("require_epoch_fencing") == "true" || r.FormValue("require_epoch_fencing") == "on",
			BoundedRetryRollback: r.FormValue("bounded_retry_rollback") == "true" || r.FormValue("bounded_retry_rollback") == "on",
			MaxCanaryRetries:     maxR,
		})
		msg := ""
		if err == nil {
			if rec.AllInvariantsHold {
				msg = fmt.Sprintf("Büchi LTL safety proof APPROVED %s (%d Kripke states, %d Blue Nested-DFS product states).",
					rec.ReleaseName, rec.KripkeStateCount, rec.TotalBlueStates)
			} else {
				msg = fmt.Sprintf("Büchi LTL gate BLOCKED %s — counterexample lasso: %s",
					rec.ReleaseName, rec.FirstLassoFormatted)
			}
		}
		s.redirectWithSafeFlash(w, r, "/deployments", orgID, envID, msg, err)
	})

	rt.Get("/api/v1/buchi-safety-checks", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgBuchiSafetyChecks(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"checks": items})
	})

	rt.Post("/api/v1/buchi-safety-checks/run", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunBuchiSafetyCheckInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunEnvBuchiSafetyCheck(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 3. Private Information Retrieval (PIR) & Oblivious Credential Breach Screening (/profiles)
	// =========================================================================
	rt.Post("/profiles/pir-screening/screen", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.ScreenOrgSecretViaPIR(r.Context(), u, ScreenPIRInput{
			OrgID:           orgID,
			SecretID:        r.FormValue("secret_id"),
			ScreenedLabel:   r.FormValue("screened_label"),
			SubjectKind:     r.FormValue("subject_kind"),
			ProtocolMode:    r.FormValue("protocol_mode"),
			CandidateSecret: r.FormValue("candidate_secret"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Oblivious PIR screening (%s) for %q -> %s (0 server leak bits, ZK=%t).",
				rec.ProtocolMode, rec.ScreenedLabel, rec.ActionVerdict, rec.ZeroKnowledgeVerified)
		}
		s.redirectWithSafeFlash(w, r, "/profiles", orgID, "", msg, err)
	})

	rt.Get("/api/v1/pir-screenings", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgPIRScreenings(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"screenings": items})
	})

	rt.Post("/api/v1/pir-screenings/screen", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in ScreenPIRInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.ScreenOrgSecretViaPIR(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Post("/api/v1/pir-screenings/corpus", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in AddPIRCompromisedDigestInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		res, err := s.AddOrgPIRCompromisedEntry(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, res)
	})

	// =========================================================================
	// 4. Game-Theoretic Auction & Spot-Capacity Multi-Host Placement Solver (/servers)
	// =========================================================================
	rt.Post("/servers/spot-auction/run", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		reqSlots, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("custom_required_slots")))
		minCPU, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("custom_min_cpu")))
		minMem, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("custom_min_memory_gb")))
		valUSD, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("custom_valuation_hourly")), 64)
		rec, err := s.RunOrgSpotVCGAuction(r.Context(), u, RunSpotAuctionInput{
			OrgID:                 orgID,
			RoundLabel:            r.FormValue("round_label"),
			CustomTenantID:        r.FormValue("custom_tenant_id"),
			CustomWorkloadName:    r.FormValue("custom_workload_name"),
			CustomRequiredSlots:   reqSlots,
			CustomMinCPU:          minCPU,
			CustomMinMemoryGB:     minMem,
			CustomAntiAffinity:    r.FormValue("custom_anti_affinity") == "true" || r.FormValue("custom_anti_affinity") == "on",
			CustomValuationHourly: valUSD,
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Cleared Combinatorial VCG spot round %s: %d/%d slots (%.0f%%), $%.2f/hr VCG revenue, DSIC=%t (%d deviations tested).",
				rec.RoundLabel, rec.AllocatedSlots, rec.TotalSlots, rec.SlotUtilizationPct, rec.TotalVCGRevenueUSD, rec.IncentiveCompatible, rec.TestedDeviations)
		}
		s.redirectWithSafeFlash(w, r, "/servers", orgID, "", msg, err)
	})

	rt.Get("/api/v1/spot-auctions", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgSpotAuctions(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"auctions": items})
	})

	rt.Post("/api/v1/spot-auctions/run", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunSpotAuctionInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgSpotVCGAuction(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})
}
