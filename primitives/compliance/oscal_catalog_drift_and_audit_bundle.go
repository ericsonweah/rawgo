package compliance

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// Version is the semantic version of github.com/ericsonweah/rawgo/primitives/compliance.
const Version = "0.2.0"

// ControlFramework identifies a regulatory or security control catalog in the OSCAL engine.
type ControlFramework string

const (
	FrameworkSOC2TSC     ControlFramework = "SOC2-TSC"
	FrameworkISO27001    ControlFramework = "ISO-27001:2022"
	FrameworkPCIDSSv4    ControlFramework = "PCI-DSS-v4.0"
	FrameworkNIST80053r5 ControlFramework = "NIST-800-53r5"
)

// AllSupportedFrameworks returns the four canonical multi-framework compliance standards.
func AllSupportedFrameworks() []ControlFramework {
	return []ControlFramework{
		FrameworkSOC2TSC,
		FrameworkISO27001,
		FrameworkPCIDSSv4,
		FrameworkNIST80053r5,
	}
}

// EvidenceProbeType identifies an automated technical control probe.
type EvidenceProbeType string

const (
	ProbeEncryptionAtRest        EvidenceProbeType = "encryption_at_rest"
	ProbeMFAPRFEnforcement       EvidenceProbeType = "mfa_prf_enforcement"
	ProbeTLSACMERotation         EvidenceProbeType = "tls_acme_rotation_window"
	ProbeKeyCeremonyQuorum       EvidenceProbeType = "key_ceremony_quorum"
	ProbeImmutableAuditRetention EvidenceProbeType = "immutable_audit_log_retention"
)

var (
	// ErrInvalidAuditBundle indicates a malformed or tampered Merkle/Ed25519 AuditEvidenceBundle.
	ErrInvalidAuditBundle = errors.New("compliance: invalid or tampered Ed25519 + SHA-256 Merkle audit evidence bundle")
)

// ============================================================================
// 1. NIST OSCAL-Style Multi-Framework Control Catalog
// ============================================================================

// OSCALControl represents a single framework control mapped to automated technical evidence probes.
type OSCALControl struct {
	ControlUUID        string              `json:"control_uuid"`
	Framework          ControlFramework    `json:"framework"`
	ControlID          string              `json:"control_id"`
	Title              string              `json:"title"`
	Family             string              `json:"family"`
	RequiredProbes     []EvidenceProbeType `json:"required_probes"`
	MaxEvidenceAge     time.Duration       `json:"max_evidence_age"`
	RequiredParameters map[string]string   `json:"required_parameters,omitempty"`
}

// FrameworkControlRef is a compact "<Framework>:<ControlID>" cross-reference.
type FrameworkControlRef struct {
	Framework ControlFramework `json:"framework"`
	ControlID string           `json:"control_id"`
	Title     string           `json:"title"`
}

// OSCALCatalog stores cross-framework OSCAL control definitions and probe mappings.
type OSCALCatalog struct {
	mu       sync.RWMutex
	Version  string         `json:"version"`
	controls []OSCALControl // maintained in deterministic order
}

// NewDefaultOSCALCatalog constructs the standard RawGo multi-framework OSCAL catalog covering
// SOC2-TSC, ISO-27001:2022, PCI-DSS-v4.0, and NIST-800-53r5 across encryption-at-rest,
// MFA/PRF enforcement, TLS/ACME rotation windows, key-ceremony quorum, and immutable audit retention.
func NewDefaultOSCALCatalog() *OSCALCatalog {
	const defaultMaxAge = 24 * time.Hour
	defs := []OSCALControl{
		// --- SOC2-TSC ---
		{
			ControlUUID:    "oscal-soc2-cc6.1",
			Framework:      FrameworkSOC2TSC,
			ControlID:      "CC6.1",
			Title:          "Logical Access & Authenticated Encryption at Rest",
			Family:         "Common Criteria — Logical and Physical Access",
			RequiredProbes: []EvidenceProbeType{ProbeEncryptionAtRest},
			MaxEvidenceAge: defaultMaxAge,
		},
		{
			ControlUUID:    "oscal-soc2-cc6.2",
			Framework:      FrameworkSOC2TSC,
			ControlID:      "CC6.2",
			Title:          "Phishing-Resistant MFA / WebAuthn PRF Enforcement",
			Family:         "Common Criteria — Authentication",
			RequiredProbes: []EvidenceProbeType{ProbeMFAPRFEnforcement},
			MaxEvidenceAge: defaultMaxAge,
		},
		{
			ControlUUID:    "oscal-soc2-cc6.6",
			Framework:      FrameworkSOC2TSC,
			ControlID:      "CC6.6",
			Title:          "Boundary TLS & Automated ACME Certificate Rotation Window",
			Family:         "Common Criteria — Transmission Security",
			RequiredProbes: []EvidenceProbeType{ProbeTLSACMERotation},
			MaxEvidenceAge: defaultMaxAge,
		},
		{
			ControlUUID:    "oscal-soc2-cc6.3",
			Framework:      FrameworkSOC2TSC,
			ControlID:      "CC6.3",
			Title:          "Root Cryptographic Key-Ceremony Quorum & Split Custody",
			Family:         "Common Criteria — Key Governance",
			RequiredProbes: []EvidenceProbeType{ProbeKeyCeremonyQuorum},
			MaxEvidenceAge: defaultMaxAge,
		},
		{
			ControlUUID:    "oscal-soc2-cc7.2",
			Framework:      FrameworkSOC2TSC,
			ControlID:      "CC7.2",
			Title:          "Immutable Hash-Chained Audit Log Integrity & Retention",
			Family:         "Common Criteria — System Operations & Monitoring",
			RequiredProbes: []EvidenceProbeType{ProbeImmutableAuditRetention},
			MaxEvidenceAge: defaultMaxAge,
		},

		// --- ISO-27001:2022 ---
		{
			ControlUUID:    "oscal-iso27001-a.8.24",
			Framework:      FrameworkISO27001,
			ControlID:      "A.8.24",
			Title:          "Use of Cryptography for Stored Data Protection",
			Family:         "Annex A.8 — Technological Controls",
			RequiredProbes: []EvidenceProbeType{ProbeEncryptionAtRest},
			MaxEvidenceAge: defaultMaxAge,
		},
		{
			ControlUUID:    "oscal-iso27001-a.8.5",
			Framework:      FrameworkISO27001,
			ControlID:      "A.8.5",
			Title:          "Secure Multi-Factor & Hardware-Bound Authentication",
			Family:         "Annex A.8 — Technological Controls",
			RequiredProbes: []EvidenceProbeType{ProbeMFAPRFEnforcement},
			MaxEvidenceAge: defaultMaxAge,
		},
		{
			ControlUUID:    "oscal-iso27001-a.8.20",
			Framework:      FrameworkISO27001,
			ControlID:      "A.8.20",
			Title:          "Networks Security & Automated X.509/ACME Lifecycle",
			Family:         "Annex A.8 — Technological Controls",
			RequiredProbes: []EvidenceProbeType{ProbeTLSACMERotation},
			MaxEvidenceAge: defaultMaxAge,
		},
		{
			ControlUUID:    "oscal-iso27001-a.5.3",
			Framework:      FrameworkISO27001,
			ControlID:      "A.5.3",
			Title:          "Segregation of Duties & Threshold Key Ceremony Quorum",
			Family:         "Annex A.5 — Organizational Controls",
			RequiredProbes: []EvidenceProbeType{ProbeKeyCeremonyQuorum},
			MaxEvidenceAge: defaultMaxAge,
		},
		{
			ControlUUID:    "oscal-iso27001-a.8.15",
			Framework:      FrameworkISO27001,
			ControlID:      "A.8.15",
			Title:          "Logging & Tamper-Evident Audit Log Retention",
			Family:         "Annex A.8 — Technological Controls",
			RequiredProbes: []EvidenceProbeType{ProbeImmutableAuditRetention},
			MaxEvidenceAge: defaultMaxAge,
		},

		// --- PCI-DSS-v4.0 ---
		{
			ControlUUID:    "oscal-pcidss4-req-3.5.1",
			Framework:      FrameworkPCIDSSv4,
			ControlID:      "Req-3.5.1",
			Title:          "Strong Cryptography Rendering Stored Account Data Unreadable",
			Family:         "Requirement 3 — Protect Stored Account Data",
			RequiredProbes: []EvidenceProbeType{ProbeEncryptionAtRest},
			MaxEvidenceAge: defaultMaxAge,
		},
		{
			ControlUUID:    "oscal-pcidss4-req-8.4.2",
			Framework:      FrameworkPCIDSSv4,
			ControlID:      "Req-8.4.2",
			Title:          "Phishing-Resistant MFA for All CDE & Administrative Access",
			Family:         "Requirement 8 — Identify Users and Authenticate Access",
			RequiredProbes: []EvidenceProbeType{ProbeMFAPRFEnforcement},
			MaxEvidenceAge: defaultMaxAge,
		},
		{
			ControlUUID:    "oscal-pcidss4-req-4.2.1",
			Framework:      FrameworkPCIDSSv4,
			ControlID:      "Req-4.2.1",
			Title:          "Strong TLS Cryptography & Valid Automated Certificates in Transit",
			Family:         "Requirement 4 — Protect Cardholder Data in Transit",
			RequiredProbes: []EvidenceProbeType{ProbeTLSACMERotation},
			MaxEvidenceAge: defaultMaxAge,
		},
		{
			ControlUUID:    "oscal-pcidss4-req-3.6.1",
			Framework:      FrameworkPCIDSSv4,
			ControlID:      "Req-3.6.1",
			Title:          "Split Knowledge & Dual Control Cryptographic Key Ceremony",
			Family:         "Requirement 3 — Cryptographic Key Management",
			RequiredProbes: []EvidenceProbeType{ProbeKeyCeremonyQuorum},
			MaxEvidenceAge: defaultMaxAge,
		},
		{
			ControlUUID:    "oscal-pcidss4-req-10.5.1",
			Framework:      FrameworkPCIDSSv4,
			ControlID:      "Req-10.5.1",
			Title:          "Immutable Audit Trail History & Retention Enforcement",
			Family:         "Requirement 10 — Log and Monitor All Access",
			RequiredProbes: []EvidenceProbeType{ProbeImmutableAuditRetention},
			MaxEvidenceAge: defaultMaxAge,
		},

		// --- NIST-800-53r5 ---
		{
			ControlUUID:    "oscal-nist80053-sc-28",
			Framework:      FrameworkNIST80053r5,
			ControlID:      "SC-28(1)",
			Title:          "Protection of Information at Rest Using Cryptographic Mechanisms",
			Family:         "SC — System and Communications Protection",
			RequiredProbes: []EvidenceProbeType{ProbeEncryptionAtRest},
			MaxEvidenceAge: defaultMaxAge,
		},
		{
			ControlUUID:    "oscal-nist80053-ia-2-6",
			Framework:      FrameworkNIST80053r5,
			ControlID:      "IA-2(6)",
			Title:          "Network Access to Privileged/Non-Privileged Accounts — Replay-Resistant MFA",
			Family:         "IA — Identification and Authentication",
			RequiredProbes: []EvidenceProbeType{ProbeMFAPRFEnforcement},
			MaxEvidenceAge: defaultMaxAge,
		},
		{
			ControlUUID:    "oscal-nist80053-sc-17",
			Framework:      FrameworkNIST80053r5,
			ControlID:      "SC-17",
			Title:          "Public Key Infrastructure Certificates & Automated Renewal Window",
			Family:         "SC — System and Communications Protection",
			RequiredProbes: []EvidenceProbeType{ProbeTLSACMERotation},
			MaxEvidenceAge: defaultMaxAge,
		},
		{
			ControlUUID:    "oscal-nist80053-sc-12",
			Framework:      FrameworkNIST80053r5,
			ControlID:      "SC-12",
			Title:          "Cryptographic Key Establishment, Quorum & Custody Management",
			Family:         "SC — System and Communications Protection",
			RequiredProbes: []EvidenceProbeType{ProbeKeyCeremonyQuorum},
			MaxEvidenceAge: defaultMaxAge,
		},
		{
			ControlUUID:    "oscal-nist80053-au-9",
			Framework:      FrameworkNIST80053r5,
			ControlID:      "AU-9",
			Title:          "Protection of Audit Information &AU-11 Audit Record Retention",
			Family:         "AU — Audit and Accountability",
			RequiredProbes: []EvidenceProbeType{ProbeImmutableAuditRetention},
			MaxEvidenceAge: defaultMaxAge,
		},
	}
	return &OSCALCatalog{
		Version:  "oscal-1.1.2-rawgo-v0.2",
		controls: defs,
	}
}

// RegisterControl adds or replaces an OSCALControl in the catalog.
func (c *OSCALCatalog) RegisterControl(ctrl OSCALControl) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, existing := range c.controls {
		if existing.Framework == ctrl.Framework && existing.ControlID == ctrl.ControlID {
			c.controls[i] = ctrl
			return
		}
	}
	c.controls = append(c.controls, ctrl)
}

// Controls returns all controls matching frameworks (or all controls when frameworks is empty).
func (c *OSCALCatalog) Controls(frameworks ...ControlFramework) []OSCALControl {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if len(frameworks) == 0 {
		return slices.Clone(c.controls)
	}
	var out []OSCALControl
	for _, ctrl := range c.controls {
		if slices.Contains(frameworks, ctrl.Framework) {
			out = append(out, ctrl)
		}
	}
	return out
}

// ControlsForProbe returns cross-framework control references satisfied or impacted by probe.
func (c *OSCALCatalog) ControlsForProbe(probe EvidenceProbeType) []FrameworkControlRef {
	c.mu.RLock()
	defer c.mu.RUnlock()
	var refs []FrameworkControlRef
	for _, ctrl := range c.controls {
		if slices.Contains(ctrl.RequiredProbes, probe) {
			refs = append(refs, FrameworkControlRef{
				Framework: ctrl.Framework,
				ControlID: ctrl.ControlID,
				Title:     ctrl.Title,
			})
		}
	}
	return refs
}

// ============================================================================
// 2. Continuous Evidence Evaluation & Staleness Posture Engine
// ============================================================================

// TechnicalEvidenceProbeResult captures a point-in-time automated technical compliance check.
type TechnicalEvidenceProbeResult struct {
	EvidenceID string            `json:"evidence_id"`
	Probe      EvidenceProbeType `json:"probe"`
	Component  string            `json:"component"`
	Passed     bool              `json:"passed"`
	ObservedAt time.Time         `json:"observed_at"`
	Parameters map[string]string `json:"parameters,omitempty"`
	Detail     string            `json:"detail,omitempty"`
}

// ControlAssessmentStatus represents the evaluated state of an OSCALControl.
type ControlAssessmentStatus string

const (
	ControlStatusSatisfied       ControlAssessmentStatus = "SATISFIED"
	ControlStatusFailing         ControlAssessmentStatus = "FAILING"
	ControlStatusStale           ControlAssessmentStatus = "STALE"
	ControlStatusMissingEvidence ControlAssessmentStatus = "MISSING_EVIDENCE"
)

// StalenessViolation records an automated probe whose evidence exceeded the maximum freshness window.
type StalenessViolation struct {
	Framework   ControlFramework  `json:"framework"`
	ControlID   string            `json:"control_id"`
	Probe       EvidenceProbeType `json:"probe"`
	EvidenceID  string            `json:"evidence_id"`
	ObservedAt  time.Time         `json:"observed_at"`
	Age         time.Duration     `json:"age"`
	MaxAllowed  time.Duration     `json:"max_allowed"`
}

// ControlAssessment holds the evaluation result for a single framework control.
type ControlAssessment struct {
	Framework       ControlFramework        `json:"framework"`
	ControlID       string                  `json:"control_id"`
	Title           string                  `json:"title"`
	Status          ControlAssessmentStatus `json:"status"`
	SupportingIDs   []string                `json:"supporting_ids,omitempty"`
	FailureReasons  []string                `json:"failure_reasons,omitempty"`
}

// FrameworkCoverageSummary aggregates control pass/fail/stale/missing counts for one framework.
type FrameworkCoverageSummary struct {
	Framework         ControlFramework `json:"framework"`
	TotalControls     int              `json:"total_controls"`
	SatisfiedControls int              `json:"satisfied_controls"`
	FailingControls   int              `json:"failing_controls"`
	StaleControls     int              `json:"stale_controls"`
	MissingControls   int              `json:"missing_controls"`
	CoveragePercent   float64          `json:"coverage_percent"`
}

// PosturePolicy configures EvaluateCompliancePosture.
type PosturePolicy struct {
	TenantID          string
	Frameworks        []ControlFramework
	EvaluationTime    time.Time
	MaxEvidenceAge    time.Duration // overrides control default when > 0
}

// CompliancePostureReport contains the cross-framework OSCAL control assessments and coverage metrics.
type CompliancePostureReport struct {
	TenantID               string                                        `json:"tenant_id"`
	EvaluatedAt            time.Time                                     `json:"evaluated_at"`
	FullyCompliant         bool                                          `json:"fully_compliant"`
	OverallCoveragePercent float64                                       `json:"overall_coverage_percent"`
	FrameworkSummaries     map[ControlFramework]FrameworkCoverageSummary `json:"framework_summaries"`
	ControlAssessments     []ControlAssessment                           `json:"control_assessments"`
	StalenessViolations    []StalenessViolation                          `json:"staleness_violations,omitempty"`
}

// EvaluateCompliancePosture evaluates automated technical evidence probes against the OSCAL
// multi-framework control catalog (SOC2-TSC, ISO-27001:2022, PCI-DSS-v4.0, NIST-800-53r5),
// computing per-framework control coverage and staleness/failure violations.
func EvaluateCompliancePosture(
	catalog *OSCALCatalog,
	evidence []TechnicalEvidenceProbeResult,
	policy PosturePolicy,
) (*CompliancePostureReport, error) {
	if catalog == nil {
		catalog = NewDefaultOSCALCatalog()
	}
	evalNow := policy.EvaluationTime.UTC()
	if evalNow.IsZero() {
		evalNow = time.Now().UTC()
	}
	fws := policy.Frameworks
	if len(fws) == 0 {
		fws = AllSupportedFrameworks()
	}
	tenant := strings.TrimSpace(policy.TenantID)
	if tenant == "" {
		tenant = "default"
	}

	controls := catalog.Controls(fws...)
	if len(controls) == 0 {
		return nil, errors.New("compliance: no OSCAL controls matched requested frameworks")
	}

	byProbe := make(map[EvidenceProbeType][]TechnicalEvidenceProbeResult)
	for _, ev := range evidence {
		byProbe[ev.Probe] = append(byProbe[ev.Probe], ev)
	}

	summaries := make(map[ControlFramework]FrameworkCoverageSummary, len(fws))
	for _, fw := range fws {
		summaries[fw] = FrameworkCoverageSummary{Framework: fw}
	}

	var assessments []ControlAssessment
	var staleViolations []StalenessViolation
	totalSatisfied := 0

	for _, ctrl := range controls {
		maxAge := ctrl.MaxEvidenceAge
		if policy.MaxEvidenceAge > 0 {
			maxAge = policy.MaxEvidenceAge
		}
		if maxAge <= 0 {
			maxAge = 24 * time.Hour
		}

		ca := ControlAssessment{
			Framework: ctrl.Framework,
			ControlID: ctrl.ControlID,
			Title:     ctrl.Title,
			Status:    ControlStatusSatisfied,
		}

		sawMissing := false
		sawFailing := false
		sawStale := false

		for _, reqProbe := range ctrl.RequiredProbes {
			obsList := byProbe[reqProbe]
			if len(obsList) == 0 {
				sawMissing = true
				ca.FailureReasons = append(ca.FailureReasons, fmt.Sprintf("missing automated probe %q", reqProbe))
				continue
			}
			for _, obs := range obsList {
				ca.SupportingIDs = append(ca.SupportingIDs, obs.EvidenceID)
				if !obs.Passed {
					sawFailing = true
					ca.FailureReasons = append(ca.FailureReasons, fmt.Sprintf("probe %q (%s) failed: %s", reqProbe, obs.Component, obs.Detail))
					continue
				}
				for reqK, reqV := range ctrl.RequiredParameters {
					if obs.Parameters[reqK] != reqV {
						sawFailing = true
						ca.FailureReasons = append(ca.FailureReasons, fmt.Sprintf("probe %q parameter %s=%q (want %q)", reqProbe, reqK, obs.Parameters[reqK], reqV))
					}
				}
				age := evalNow.Sub(obs.ObservedAt.UTC())
				if age > maxAge || age < -5*time.Minute {
					sawStale = true
					staleViolations = append(staleViolations, StalenessViolation{
						Framework:  ctrl.Framework,
						ControlID:  ctrl.ControlID,
						Probe:      reqProbe,
						EvidenceID: obs.EvidenceID,
						ObservedAt: obs.ObservedAt.UTC(),
						Age:        age,
						MaxAllowed: maxAge,
					})
					ca.FailureReasons = append(ca.FailureReasons, fmt.Sprintf("probe %q evidence %q is stale (age %s > max %s)", reqProbe, obs.EvidenceID, age, maxAge))
				}
			}
		}

		sum := summaries[ctrl.Framework]
		sum.TotalControls++
		switch {
		case sawFailing:
			ca.Status = ControlStatusFailing
			sum.FailingControls++
		case sawMissing:
			ca.Status = ControlStatusMissingEvidence
			sum.MissingControls++
		case sawStale:
			ca.Status = ControlStatusStale
			sum.StaleControls++
		default:
			ca.Status = ControlStatusSatisfied
			sum.SatisfiedControls++
			totalSatisfied++
		}
		summaries[ctrl.Framework] = sum
		assessments = append(assessments, ca)
	}

	for fw, sum := range summaries {
		if sum.TotalControls > 0 {
			sum.CoveragePercent = float64(sum.SatisfiedControls) * 100.0 / float64(sum.TotalControls)
		}
		summaries[fw] = sum
	}

	overallPct := float64(totalSatisfied) * 100.0 / float64(len(controls))
	return &CompliancePostureReport{
		TenantID:               tenant,
		EvaluatedAt:            evalNow,
		FullyCompliant:         totalSatisfied == len(controls),
		OverallCoveragePercent: overallPct,
		FrameworkSummaries:     summaries,
		ControlAssessments:     assessments,
		StalenessViolations:    staleViolations,
	}, nil
}

// ============================================================================
// 3. Configuration Drift Detection Engine
// ============================================================================

// DriftKind classifies a baseline configuration drift violation.
type DriftKind string

const (
	DriftMissingComponent  DriftKind = "MISSING_COMPONENT"
	DriftMissingSetting    DriftKind = "MISSING_SETTING"
	DriftModifiedSetting   DriftKind = "MODIFIED_SETTING"
	DriftUnapprovedSetting DriftKind = "UNAPPROVED_SETTING"
)

// ComponentBaselineSpec defines the approved configuration state for a compliance-critical subsystem.
type ComponentBaselineSpec struct {
	Component        string            `json:"component"`
	Probe            EvidenceProbeType `json:"probe"`
	ExpectedSettings map[string]string `json:"expected_settings"`
	ForbidExtraKeys  bool              `json:"forbid_extra_keys,omitempty"`
}

// ConfigurationBaseline represents an approved, versioned security baseline across components.
type ConfigurationBaseline struct {
	BaselineID string                  `json:"baseline_id"`
	Components []ComponentBaselineSpec `json:"components"`
}

// LiveComponentConfig represents the live observed runtime configuration of a subsystem.
type LiveComponentConfig struct {
	Component string            `json:"component"`
	Settings  map[string]string `json:"settings"`
}

// DriftViolation records a single configuration drift item and its cross-framework regulatory impact.
type DriftViolation struct {
	Component        string                `json:"component"`
	Probe            EvidenceProbeType     `json:"probe"`
	Kind             DriftKind             `json:"kind"`
	SettingKey       string                `json:"setting_key,omitempty"`
	ExpectedValue    string                `json:"expected_value,omitempty"`
	ObservedValue    string                `json:"observed_value,omitempty"`
	ImpactedControls []FrameworkControlRef `json:"impacted_controls"`
}

// ConfigurationDriftReport summarizes baseline comparison results and regulatory blast radius.
type ConfigurationDriftReport struct {
	BaselineID     string           `json:"baseline_id"`
	CheckedAt      time.Time        `json:"checked_at"`
	DriftDetected  bool             `json:"drift_detected"`
	Violations     []DriftViolation `json:"violations,omitempty"`
}

// DetectConfigurationDrift compares live runtime component settings against an approved
// ConfigurationBaseline and maps every drift item onto impacted SOC2, ISO-27001, PCI-DSS,
// and NIST 800-53 controls.
func DetectConfigurationDrift(
	catalog *OSCALCatalog,
	baseline ConfigurationBaseline,
	live []LiveComponentConfig,
) (*ConfigurationDriftReport, error) {
	if strings.TrimSpace(baseline.BaselineID) == "" {
		return nil, errors.New("compliance: ConfigurationBaseline.BaselineID is required")
	}
	if catalog == nil {
		catalog = NewDefaultOSCALCatalog()
	}

	liveByComp := make(map[string]map[string]string, len(live))
	for _, lc := range live {
		liveByComp[lc.Component] = lc.Settings
	}

	var violations []DriftViolation
	for _, spec := range baseline.Components {
		impacted := catalog.ControlsForProbe(spec.Probe)
		obsMap, exists := liveByComp[spec.Component]
		if !exists {
			violations = append(violations, DriftViolation{
				Component:        spec.Component,
				Probe:            spec.Probe,
				Kind:             DriftMissingComponent,
				ImpactedControls: impacted,
			})
			continue
		}

		expectedKeys := make([]string, 0, len(spec.ExpectedSettings))
		for k := range spec.ExpectedSettings {
			expectedKeys = append(expectedKeys, k)
		}
		sort.Strings(expectedKeys)

		for _, key := range expectedKeys {
			wantVal := spec.ExpectedSettings[key]
			gotVal, ok := obsMap[key]
			if !ok {
				violations = append(violations, DriftViolation{
					Component:        spec.Component,
					Probe:            spec.Probe,
					Kind:             DriftMissingSetting,
					SettingKey:       key,
					ExpectedValue:    wantVal,
					ImpactedControls: impacted,
				})
			} else if gotVal != wantVal {
				violations = append(violations, DriftViolation{
					Component:        spec.Component,
					Probe:            spec.Probe,
					Kind:             DriftModifiedSetting,
					SettingKey:       key,
					ExpectedValue:    wantVal,
					ObservedValue:    gotVal,
					ImpactedControls: impacted,
				})
			}
		}

		if spec.ForbidExtraKeys {
			extraKeys := make([]string, 0)
			for k := range obsMap {
				if _, approved := spec.ExpectedSettings[k]; !approved {
					extraKeys = append(extraKeys, k)
				}
			}
			sort.Strings(extraKeys)
			for _, k := range extraKeys {
				violations = append(violations, DriftViolation{
					Component:        spec.Component,
					Probe:            spec.Probe,
					Kind:             DriftUnapprovedSetting,
					SettingKey:       k,
					ObservedValue:    obsMap[k],
					ImpactedControls: impacted,
				})
			}
		}
	}

	return &ConfigurationDriftReport{
		BaselineID:    baseline.BaselineID,
		CheckedAt:     time.Now().UTC(),
		DriftDetected: len(violations) > 0,
		Violations:    violations,
	}, nil
}

// ============================================================================
// 4. Verifiable Ed25519 + RFC 6962 SHA-256 Merkle Audit Evidence Bundle
// ============================================================================

// AuditMerkleLeaf represents a canonicalized evidence artifact committed into the SHA-256 Merkle tree.
type AuditMerkleLeaf struct {
	Index       int             `json:"index"`
	LeafType    string          `json:"leaf_type"`
	LeafID      string          `json:"leaf_id"`
	PayloadJSON json.RawMessage `json:"payload_json"`
	LeafHashHex string          `json:"leaf_hash_hex"`
}

// MerkleProofStep is one sibling hash in an RFC 6962 binary Merkle inclusion path.
type MerkleProofStep struct {
	SiblingHashHex string `json:"sibling_hash_hex"`
	SiblingOnLeft  bool   `json:"sibling_on_left"`
}

// MerkleInclusionProof proves that a specific AuditMerkleLeaf is committed under MerkleRootHex.
type MerkleInclusionProof struct {
	LeafIndex   int               `json:"leaf_index"`
	LeafHashHex string            `json:"leaf_hash_hex"`
	Steps       []MerkleProofStep `json:"steps"`
}

// AuditEvidenceBundle is an immutable, cryptographically verifiable multi-framework compliance
// evidence package sealed with an RFC 6962 SHA-256 Merkle tree and an Ed25519 manifest signature.
type AuditEvidenceBundle struct {
	BundleID        string                         `json:"bundle_id"`
	TenantID        string                         `json:"tenant_id"`
	SealedAt        time.Time                      `json:"sealed_at"`
	Posture         CompliancePostureReport        `json:"posture"`
	Drift           ConfigurationDriftReport       `json:"drift"`
	EvidenceProbes  []TechnicalEvidenceProbeResult `json:"evidence_probes"`
	Leaves          []AuditMerkleLeaf              `json:"leaves"`
	InclusionProofs []MerkleInclusionProof         `json:"inclusion_proofs"`
	MerkleRootHex   string                         `json:"merkle_root_hex"`
	PublicKeyHex    string                         `json:"public_key_hex"`
	SignatureHex    string                         `json:"signature_hex"`
}

func computeMerkleLeafHash(leafType, leafID string, payloadJSON []byte) [32]byte {
	// RFC 6962 §2.1 domain separation: 0x00 prefix for leaf nodes.
	h := sha256.New()
	_, _ = h.Write([]byte{0x00})
	_, _ = h.Write([]byte(leafType))
	_, _ = h.Write([]byte{'|'})
	_, _ = h.Write([]byte(leafID))
	_, _ = h.Write([]byte{'|'})
	_, _ = h.Write(payloadJSON)
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

func computeMerkleInteriorHash(left, right [32]byte) [32]byte {
	// RFC 6962 §2.1 domain separation: 0x01 prefix for interior nodes.
	var buf [1 + 32 + 32]byte
	buf[0] = 0x01
	copy(buf[1:33], left[:])
	copy(buf[33:65], right[:])
	return sha256.Sum256(buf[:])
}

func buildMerkleTreeAndProofs(leafHashes [][32]byte) ([32]byte, []MerkleInclusionProof) {
	n := len(leafHashes)
	if n == 0 {
		empty := sha256.Sum256([]byte{0x00})
		return empty, nil
	}

	// Build level-by-level binary Merkle tree (duplicating odd trailing node only when pairing?
	// Better: RFC 6962 / CT style promotes odd unpaired node directly without duplication, which prevents
	// duplicate-leaf malleability attacks!).
	levels := [][][32]byte{slices.Clone(leafHashes)}
	cur := levels[0]
	for len(cur) > 1 {
		next := make([][32]byte, 0, (len(cur)+1)/2)
		for i := 0; i < len(cur); i += 2 {
			if i+1 < len(cur) {
				next = append(next, computeMerkleInteriorHash(cur[i], cur[i+1]))
			} else {
				// Promote odd trailing node unaltered (prevents CVE-2012-2459 duplicate-tail collision).
				next = append(next, cur[i])
			}
		}
		levels = append(levels, next)
		cur = next
	}
	root := cur[0]

	proofs := make([]MerkleInclusionProof, n)
	for leafIdx := 0; leafIdx < n; leafIdx++ {
		idx := leafIdx
		var steps []MerkleProofStep
		for lvl := 0; lvl < len(levels)-1; lvl++ {
			layer := levels[lvl]
			if idx%2 == 0 {
				if idx+1 < len(layer) {
					steps = append(steps, MerkleProofStep{
						SiblingHashHex: hex.EncodeToString(layer[idx+1][:]),
						SiblingOnLeft:  false,
					})
				}
			} else {
				steps = append(steps, MerkleProofStep{
					SiblingHashHex: hex.EncodeToString(layer[idx-1][:]),
					SiblingOnLeft:  true,
				})
			}
			idx /= 2
		}
		proofs[leafIdx] = MerkleInclusionProof{
			LeafIndex:   leafIdx,
			LeafHashHex: hex.EncodeToString(leafHashes[leafIdx][:]),
			Steps:       steps,
		}
	}
	return root, proofs
}

// VerifyMerkleInclusionProof verifies that leaf matches proof and hashes up to expectedRootHex.
func VerifyMerkleInclusionProof(leaf AuditMerkleLeaf, proof MerkleInclusionProof, expectedRootHex string) error {
	recomputed := computeMerkleLeafHash(leaf.LeafType, leaf.LeafID, leaf.PayloadJSON)
	recomputedHex := hex.EncodeToString(recomputed[:])
	if recomputedHex != leaf.LeafHashHex || recomputedHex != proof.LeafHashHex {
		return fmt.Errorf("%w: leaf %d hash mismatch", ErrInvalidAuditBundle, leaf.Index)
	}
	acc := recomputed
	for _, st := range proof.Steps {
		sibBytes, err := hex.DecodeString(st.SiblingHashHex)
		if err != nil || len(sibBytes) != sha256.Size {
			return fmt.Errorf("%w: invalid sibling hash in proof for leaf %d", ErrInvalidAuditBundle, leaf.Index)
		}
		var sib [32]byte
		copy(sib[:], sibBytes)
		if st.SiblingOnLeft {
			acc = computeMerkleInteriorHash(sib, acc)
		} else {
			acc = computeMerkleInteriorHash(acc, sib)
		}
	}
	gotRootHex := hex.EncodeToString(acc[:])
	if subtle.ConstantTimeCompare([]byte(gotRootHex), []byte(strings.ToLower(expectedRootHex))) != 1 {
		return fmt.Errorf("%w: Merkle inclusion proof root mismatch for leaf %d", ErrInvalidAuditBundle, leaf.Index)
	}
	return nil
}

func buildCanonicalAuditLeaves(
	posture CompliancePostureReport,
	drift ConfigurationDriftReport,
	probes []TechnicalEvidenceProbeResult,
) ([]AuditMerkleLeaf, [][32]byte, error) {
	var leaves []AuditMerkleLeaf
	var hashes [][32]byte

	appendLeaf := func(leafType, leafID string, val any) error {
		raw, err := json.Marshal(val)
		if err != nil {
			return err
		}
		idx := len(leaves)
		h := computeMerkleLeafHash(leafType, leafID, raw)
		leaves = append(leaves, AuditMerkleLeaf{
			Index:       idx,
			LeafType:    leafType,
			LeafID:      leafID,
			PayloadJSON: json.RawMessage(raw),
			LeafHashHex: hex.EncodeToString(h[:]),
		})
		hashes = append(hashes, h)
		return nil
	}

	for _, ca := range posture.ControlAssessments {
		if err := appendLeaf("oscal_control_assessment", string(ca.Framework)+":"+ca.ControlID, ca); err != nil {
			return nil, nil, err
		}
	}
	for _, pr := range probes {
		if err := appendLeaf("technical_evidence_probe", pr.EvidenceID, pr); err != nil {
			return nil, nil, err
		}
	}
	if len(drift.Violations) == 0 {
		if err := appendLeaf("configuration_drift_clean", drift.BaselineID, map[string]any{
			"baseline_id":    drift.BaselineID,
			"drift_detected": false,
		}); err != nil {
			return nil, nil, err
		}
	} else {
		for i, dv := range drift.Violations {
			id := fmt.Sprintf("%s:%s:%d", drift.BaselineID, dv.Component, i)
			if err := appendLeaf("configuration_drift_violation", id, dv); err != nil {
				return nil, nil, err
			}
		}
	}
	return leaves, hashes, nil
}

func canonicalAuditBundleManifest(b *AuditEvidenceBundle) []byte {
	return []byte(fmt.Sprintf(
		"RAWGO-OSCAL-BUNDLE-V2|id=%s|tenant=%s|sealed=%s|root=%s|leaves=%d|compliant=%t|cov=%.4f|baseline=%s|drift=%t|drift_count=%d",
		b.BundleID,
		b.TenantID,
		b.SealedAt.UTC().Format(time.RFC3339Nano),
		strings.ToLower(b.MerkleRootHex),
		len(b.Leaves),
		b.Posture.FullyCompliant,
		b.Posture.OverallCoveragePercent,
		b.Drift.BaselineID,
		b.Drift.DriftDetected,
		len(b.Drift.Violations),
	))
}

// SealAuditEvidenceBundle seals a CompliancePostureReport, ConfigurationDriftReport, and raw
// TechnicalEvidenceProbeResults into a tamper-evident RFC 6962 SHA-256 Merkle tree signed with Ed25519.
func SealAuditEvidenceBundle(
	posture *CompliancePostureReport,
	drift *ConfigurationDriftReport,
	probes []TechnicalEvidenceProbeResult,
	signerPriv ed25519.PrivateKey,
) (*AuditEvidenceBundle, error) {
	if posture == nil {
		return nil, errors.New("compliance: posture report is required to seal AuditEvidenceBundle")
	}
	if len(signerPriv) != ed25519.PrivateKeySize {
		return nil, errors.New("compliance: valid 64-byte Ed25519 private key is required")
	}
	var driftVal ConfigurationDriftReport
	if drift != nil {
		driftVal = *drift
	} else {
		driftVal = ConfigurationDriftReport{
			BaselineID: "unspecified",
			CheckedAt:  time.Now().UTC(),
		}
	}

	probesCopy := slices.Clone(probes)
	leaves, hashes, err := buildCanonicalAuditLeaves(*posture, driftVal, probesCopy)
	if err != nil {
		return nil, err
	}
	root, proofs := buildMerkleTreeAndProofs(hashes)
	rootHex := hex.EncodeToString(root[:])

	pub := signerPriv.Public().(ed25519.PublicKey)
	sealedAt := time.Now().UTC()
	bundle := &AuditEvidenceBundle{
		BundleID:        "oscal-evid-" + rootHex[:16],
		TenantID:        posture.TenantID,
		SealedAt:        sealedAt,
		Posture:         *posture,
		Drift:           driftVal,
		EvidenceProbes:  probesCopy,
		Leaves:          leaves,
		InclusionProofs: proofs,
		MerkleRootHex:   rootHex,
		PublicKeyHex:    hex.EncodeToString(pub),
	}
	sig := ed25519.Sign(signerPriv, canonicalAuditBundleManifest(bundle))
	bundle.SignatureHex = hex.EncodeToString(sig)
	return bundle, nil
}

// VerifyAuditEvidenceBundle cryptographically verifies an AuditEvidenceBundle:
//  1. Validates the Ed25519 signature against trustedPub (and embedded PublicKeyHex).
//  2. Regenerates all canonical leaves from Posture, Drift, and EvidenceProbes and verifies exact byte equality.
//  3. Rebuilds the domain-separated SHA-256 Merkle root and checks MerkleRootHex in constant time.
//  4. Verifies every individual MerkleInclusionProof against MerkleRootHex.
func VerifyAuditEvidenceBundle(bundle *AuditEvidenceBundle, trustedPub ed25519.PublicKey) error {
	if bundle == nil {
		return fmt.Errorf("%w: nil bundle", ErrInvalidAuditBundle)
	}
	embPub, err := hex.DecodeString(bundle.PublicKeyHex)
	if err != nil || len(embPub) != ed25519.PublicKeySize {
		return fmt.Errorf("%w: invalid embedded Ed25519 public key", ErrInvalidAuditBundle)
	}
	if len(trustedPub) > 0 {
		if len(trustedPub) != ed25519.PublicKeySize || !bytes.Equal(embPub, trustedPub) {
			return fmt.Errorf("%w: bundle signer does not match trustedPub", ErrInvalidAuditBundle)
		}
	}
	sigBytes, err := hex.DecodeString(bundle.SignatureHex)
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		return fmt.Errorf("%w: invalid Ed25519 signature hex", ErrInvalidAuditBundle)
	}
	if !ed25519.Verify(ed25519.PublicKey(embPub), canonicalAuditBundleManifest(bundle), sigBytes) {
		return fmt.Errorf("%w: Ed25519 manifest signature verification failed", ErrInvalidAuditBundle)
	}

	expectedLeaves, expectedHashes, err := buildCanonicalAuditLeaves(bundle.Posture, bundle.Drift, bundle.EvidenceProbes)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidAuditBundle, err)
	}
	if len(expectedLeaves) != len(bundle.Leaves) || len(bundle.InclusionProofs) != len(bundle.Leaves) {
		return fmt.Errorf("%w: leaf/proof count mismatch", ErrInvalidAuditBundle)
	}
	for i := range expectedLeaves {
		if expectedLeaves[i].LeafHashHex != bundle.Leaves[i].LeafHashHex ||
			!bytes.Equal(expectedLeaves[i].PayloadJSON, bundle.Leaves[i].PayloadJSON) {
			return fmt.Errorf("%w: leaf %d content tampered", ErrInvalidAuditBundle, i)
		}
	}

	rebuiltRoot, _ := buildMerkleTreeAndProofs(expectedHashes)
	rebuiltRootHex := hex.EncodeToString(rebuiltRoot[:])
	if subtle.ConstantTimeCompare([]byte(rebuiltRootHex), []byte(strings.ToLower(bundle.MerkleRootHex))) != 1 {
		return fmt.Errorf("%w: SHA-256 Merkle root mismatch", ErrInvalidAuditBundle)
	}

	for i, leaf := range bundle.Leaves {
		if err := VerifyMerkleInclusionProof(leaf, bundle.InclusionProofs[i], bundle.MerkleRootHex); err != nil {
			return err
		}
	}
	return nil
}
