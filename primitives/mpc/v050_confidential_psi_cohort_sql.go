package mpc

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
)

var (
	// ErrEmptyCohortQuery indicates that a confidential PSI cohort query had empty cohorts on both sides.
	ErrEmptyCohortQuery = errors.New("mpc/psi-sql: both tenant and partner cohorts are empty")
)

// CohortMemberRecord represents a private member identifier and associated metric held by one party.
type CohortMemberRecord struct {
	MemberID    string `json:"member_id"`
	MetricMinor int64  `json:"metric_minor"`
	Converted   bool   `json:"converted"`
}

// ConfidentialCohortQuery specifies a cross-party Private Set Intersection + SPDZ aggregate SQL query.
type ConfidentialCohortQuery struct {
	QueryID            string               `json:"query_id"`
	TenantCohortLabel  string               `json:"tenant_cohort_label"`
	PartnerCohortLabel string               `json:"partner_cohort_label"`
	SQLProjection      string               `json:"sql_projection"`
	MinKAnonymity      int                  `json:"min_k_anonymity"`
	TenantRecords      []CohortMemberRecord `json:"tenant_records"`
	PartnerRecords     []CohortMemberRecord `json:"partner_records"`
}

// ConfidentialCohortSQLReport contains only cardinality, k-anonymity-gated SPDZ aggregate totals,
// and double-blinded P-256 curve point tags (zero plaintext member identifiers).
type ConfidentialCohortSQLReport struct {
	QueryID                     string   `json:"query_id"`
	TenantCohortLabel           string   `json:"tenant_cohort_label"`
	PartnerCohortLabel          string   `json:"partner_cohort_label"`
	SQLProjection               string   `json:"sql_projection"`
	TenantCohortSize            int      `json:"tenant_cohort_size"`
	PartnerCohortSize           int      `json:"partner_cohort_size"`
	IntersectionCardinality     int      `json:"intersection_cardinality"`
	MinKAnonymity               int      `json:"min_k_anonymity"`
	KAnonymitySatisfied         bool     `json:"k_anonymity_satisfied"`
	JaccardOverlapPct           float64  `json:"jaccard_overlap_pct"`
	TenantOverlapRatePct        float64  `json:"tenant_overlap_rate_pct"`
	PartnerConversionLiftPct    float64  `json:"partner_conversion_lift_pct"`
	JointConvertedCount         int64    `json:"joint_converted_count"`
	ConfidentialTenantSumMinor  int64    `json:"confidential_tenant_sum_minor"`
	ConfidentialPartnerSumMinor int64    `json:"confidential_partner_sum_minor"`
	CombinedAttributedMinor     int64    `json:"combined_attributed_minor"`
	AvgIntersectRevenueMinor    int64    `json:"avg_intersect_revenue_minor"`
	SampleDoubleBlindTags       []string `json:"sample_double_blind_tags"`
	SPDZCommitmentRootHex       string   `json:"spdz_commitment_root_hex"`
	SPDZMACVerified             bool     `json:"spdz_mac_verified"`
	Verdict                     string   `json:"verdict"`
	EvaluatedAt                 string   `json:"evaluated_at"`
}

func normalizeCohortRecords(records []CohortMemberRecord) ([]string, map[string]CohortMemberRecord) {
	byID := make(map[string]CohortMemberRecord, len(records))
	ids := make([]string, 0, len(records))
	for _, rec := range records {
		norm := strings.ToLower(strings.TrimSpace(rec.MemberID))
		if norm == "" {
			continue
		}
		if existing, ok := byID[norm]; ok {
			existing.MetricMinor += rec.MetricMinor
			existing.Converted = existing.Converted || rec.Converted
			byID[norm] = existing
			continue
		}
		byID[norm] = CohortMemberRecord{
			MemberID:    norm,
			MetricMinor: rec.MetricMinor,
			Converted:   rec.Converted,
		}
		ids = append(ids, norm)
	}
	return ids, byID
}

func roundTwoDecimals(v float64) float64 {
	return math.Round(v*100.0) / 100.0
}

// ExecuteConfidentialCohortSQL runs 2-party commutative NIST P-256 ECDH-OPRF Private Set Intersection
// followed by maliciously-secure SPDZ Commit-then-Open secret-shared SUM/AVG/COUNT aggregation over
// intersecting cohort members, gated by k-anonymity suppression and disclosing zero raw identifiers.
func ExecuteConfidentialCohortSQL(q ConfidentialCohortQuery) (*ConfidentialCohortSQLReport, error) {
	tenantIDs, tenantMap := normalizeCohortRecords(q.TenantRecords)
	partnerIDs, partnerMap := normalizeCohortRecords(q.PartnerRecords)
	if len(tenantIDs) == 0 && len(partnerIDs) == 0 {
		return nil, ErrEmptyCohortQuery
	}

	minK := q.MinKAnonymity
	if minK <= 0 {
		minK = 3
	}
	now := time.Now().UTC()
	queryID := strings.TrimSpace(q.QueryID)
	if queryID == "" {
		seed := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d|%d|%d",
			q.TenantCohortLabel, q.PartnerCohortLabel, len(tenantIDs), len(partnerIDs), now.UnixNano())))
		queryID = "psi_" + hex.EncodeToString(seed[:6])
	}
	tenantLabel := strings.TrimSpace(q.TenantCohortLabel)
	if tenantLabel == "" {
		tenantLabel = "tenant_active_subscribers"
	}
	partnerLabel := strings.TrimSpace(q.PartnerCohortLabel)
	if partnerLabel == "" {
		partnerLabel = "partner_attributed_trials"
	}
	sqlProj := strings.TrimSpace(q.SQLProjection)
	if sqlProj == "" {
		sqlProj = "SELECT COUNT(*), SUM(t.revenue_minor), SUM(p.spend_minor), AVG(t.revenue_minor) FROM tenant_cohort t INNER JOIN partner_cohort p ON OPRF_BLIND(t.id) = OPRF_BLIND(p.id)"
	}

	psiRes, err := RunECDHPrivateSetIntersection(tenantIDs, partnerIDs)
	if err != nil {
		return nil, err
	}

	unionSize := len(tenantIDs) + len(partnerIDs) - psiRes.Cardinality
	var jaccardPct, overlapRatePct float64
	if unionSize > 0 {
		jaccardPct = roundTwoDecimals((float64(psiRes.Cardinality) / float64(unionSize)) * 100.0)
	}
	if len(tenantIDs) > 0 {
		overlapRatePct = roundTwoDecimals((float64(psiRes.Cardinality) / float64(len(tenantIDs))) * 100.0)
	}

	report := &ConfidentialCohortSQLReport{
		QueryID:                 queryID,
		TenantCohortLabel:       tenantLabel,
		PartnerCohortLabel:      partnerLabel,
		SQLProjection:           sqlProj,
		TenantCohortSize:        len(tenantIDs),
		PartnerCohortSize:       len(partnerIDs),
		IntersectionCardinality: psiRes.Cardinality,
		MinKAnonymity:           minK,
		JaccardOverlapPct:       jaccardPct,
		TenantOverlapRatePct:    overlapRatePct,
		SampleDoubleBlindTags:   psiRes.SampleDoubleBlind,
		EvaluatedAt:             now.Format(time.RFC3339),
	}

	if psiRes.Cardinality == 0 {
		report.KAnonymitySatisfied = true
		report.Verdict = "EMPTY_INTERSECTION"
		return report, nil
	}

	// Enforce k-anonymity suppression before opening any secret-shared monetary/conversion attributes.
	if psiRes.Cardinality < minK {
		report.KAnonymitySatisfied = false
		report.Verdict = "K_ANONYMITY_SUPPRESSED"
		return report, nil
	}

	// Secret-share intersecting member metrics across a 2-party SPDZ engine (Tenant + Partner)
	// and verify Commit-then-Open MACs before releasing aggregate sums.
	engine, err := NewSPDZEngine(2)
	if err != nil {
		return nil, err
	}
	tenantSumShare, err := engine.ShareSignedInt64(0)
	if err != nil {
		return nil, err
	}
	partnerSumShare, err := engine.ShareSignedInt64(0)
	if err != nil {
		return nil, err
	}
	convertedSumShare, err := engine.ShareSignedInt64(0)
	if err != nil {
		return nil, err
	}

	for _, memberKey := range psiRes.Intersection {
		tRec := tenantMap[memberKey]
		pRec := partnerMap[memberKey]

		tSh, err := engine.ShareSignedInt64(tRec.MetricMinor)
		if err != nil {
			return nil, err
		}
		pSh, err := engine.ShareSignedInt64(pRec.MetricMinor)
		if err != nil {
			return nil, err
		}
		var convFlag int64
		if tRec.Converted || pRec.Converted {
			convFlag = 1
		}
		cSh, err := engine.ShareSignedInt64(convFlag)
		if err != nil {
			return nil, err
		}

		tenantSumShare, err = SPDZAdd(tenantSumShare, tSh)
		if err != nil {
			return nil, err
		}
		partnerSumShare, err = SPDZAdd(partnerSumShare, pSh)
		if err != nil {
			return nil, err
		}
		convertedSumShare, err = SPDZAdd(convertedSumShare, cSh)
		if err != nil {
			return nil, err
		}
	}

	opened, transcript, err := SPDZOpenAndVerify(engine, tenantSumShare, partnerSumShare, convertedSumShare)
	if err != nil {
		return nil, err
	}

	tSum := opened[0].SignedInt64()
	pSum := opened[1].SignedInt64()
	convSum := opened[2].SignedInt64()
	combined := tSum + pSum
	avgRev := tSum / int64(psiRes.Cardinality)

	// Compute baseline non-intersecting conversion rate vs intersecting conversion rate to measure lift %.
	intersectConvPct := (float64(convSum) / float64(psiRes.Cardinality)) * 100.0
	var totalTenantConv int
	for _, r := range tenantMap {
		if r.Converted {
			totalTenantConv++
		}
	}
	var baselineConvPct float64
	if len(tenantIDs) > 0 {
		baselineConvPct = (float64(totalTenantConv) / float64(len(tenantIDs))) * 100.0
	}
	liftPct := roundTwoDecimals(intersectConvPct - baselineConvPct)

	commHash := sha256.New()
	if transcript != nil {
		for _, c := range transcript.Commitments {
			_, _ = commHash.Write(c[:])
		}
	}

	report.KAnonymitySatisfied = true
	report.JointConvertedCount = convSum
	report.ConfidentialTenantSumMinor = tSum
	report.ConfidentialPartnerSumMinor = pSum
	report.CombinedAttributedMinor = combined
	report.AvgIntersectRevenueMinor = avgRev
	report.PartnerConversionLiftPct = liftPct
	report.SPDZCommitmentRootHex = hex.EncodeToString(commHash.Sum(nil))
	report.SPDZMACVerified = true
	report.Verdict = "VERIFIED_CONFIDENTIAL_JOIN"
	return report, nil
}
