package compliance

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
)

// SensitivityLevel ranks data sensitivity from Public (0) to CriticalPCI (4).
type SensitivityLevel int

const (
	SensitivityPublic SensitivityLevel = iota
	SensitivityInternal
	SensitivityConfidentialPII
	SensitivityRestrictedPHI
	SensitivityCriticalPCI
)

func (s SensitivityLevel) String() string {
	switch s {
	case SensitivityPublic:
		return "PUBLIC"
	case SensitivityInternal:
		return "INTERNAL"
	case SensitivityConfidentialPII:
		return "CONFIDENTIAL_PII"
	case SensitivityRestrictedPHI:
		return "RESTRICTED_PHI"
	case SensitivityCriticalPCI:
		return "CRITICAL_PCI"
	default:
		return "PUBLIC"
	}
}

// RegulationTag identifies a regulatory regime triggered by classified data.
type RegulationTag string

const (
	RegGDPR   RegulationTag = "GDPR"
	RegHIPAA  RegulationTag = "HIPAA"
	RegPCIDSS RegulationTag = "PCI_DSS"
	RegSOC2   RegulationTag = "SOC2"
)

// FieldFinding records a single PII/PHI/PCI classification hit on a field or payload value.
type FieldFinding struct {
	FieldPath    string           `json:"field_path"`
	Category     string           `json:"category"` // e.g. "EMAIL", "SSN", "PAYMENT_CARD", "MEDICAL_ICD10", "PHONE_E164"
	Sensitivity  SensitivityLevel `json:"sensitivity"`
	SensitivityLabel string       `json:"sensitivity_label"`
	Regulations  []RegulationTag  `json:"regulations"`
	SampleMasked string           `json:"sample_masked,omitempty"`
}

// ClassificationReport summarizes all findings across a schema or payload.
type ClassificationReport struct {
	HighestSensitivity      SensitivityLevel `json:"highest_sensitivity"`
	HighestSensitivityLabel string           `json:"highest_sensitivity_label"`
	Regulations             []RegulationTag  `json:"regulations"`
	Findings                []FieldFinding   `json:"findings"`
	ContainsPII             bool             `json:"contains_pii"`
	ContainsPHI             bool             `json:"contains_phi"`
	ContainsPCI             bool             `json:"contains_pci"`
}

var (
	ssnRE   = regexp.MustCompile(`^\d{3}-\d{2}-\d{4}$`)
	emailRE = regexp.MustCompile(`^[a-zA-Z0-9._%+\-]+@[a-zA-Z0-9.\-]+\.[a-zA-Z]{2,}$`)
	phoneRE = regexp.MustCompile(`^\+[1-9]\d{7,14}$`)
	icd10RE = regexp.MustCompile(`^[A-TV-Z][0-9][0-9AB](\.[0-9A-TV-Z]{1,4})?$`)
	mrnRE   = regexp.MustCompile(`(?i)^MRN-[0-9]{4,12}$`)
)

func isValidLuhnCard(s string) bool {
	var digits []int
	for _, r := range s {
		if unicode.IsDigit(r) {
			digits = append(digits, int(r-'0'))
		} else if r != ' ' && r != '-' {
			return false
		}
	}
	if len(digits) < 13 || len(digits) > 19 {
		return false
	}
	sum := 0
	alt := false
	for i := len(digits) - 1; i >= 0; i-- {
		d := digits[i]
		if alt {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
		alt = !alt
	}
	return sum%10 == 0
}

func maskSample(s string) string {
	trimmed := strings.TrimSpace(s)
	if len(trimmed) <= 4 {
		return "****"
	}
	return "***" + trimmed[len(trimmed)-4:]
}

// ClassifyPayload recursively inspects a structured payload for PII, PHI, and PCI attributes and values.
func ClassifyPayload(payload map[string]any) ClassificationReport {
	var findings []FieldFinding
	walkClassify("", payload, &findings)
	return finalizeClassificationReport(findings)
}

// ClassifySchema classifies a slice of column or field names before data ingestion.
func ClassifySchema(columns []string) ClassificationReport {
	var findings []FieldFinding
	for _, col := range columns {
		if f, ok := classifyFieldKeyAndValue(col, ""); ok {
			findings = append(findings, f)
		}
	}
	return finalizeClassificationReport(findings)
}

func walkClassify(prefix string, m map[string]any, findings *[]FieldFinding) {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		path := k
		if prefix != "" {
			path = prefix + "." + k
		}
		v := m[k]
		switch tv := v.(type) {
		case map[string]any:
			walkClassify(path, tv, findings)
		case string:
			if f, ok := classifyFieldKeyAndValue(path, tv); ok {
				*findings = append(*findings, f)
			}
		default:
			if f, ok := classifyFieldKeyAndValue(path, fmt.Sprint(tv)); ok {
				*findings = append(*findings, f)
			}
		}
	}
}

func classifyFieldKeyAndValue(fieldPath, val string) (FieldFinding, bool) {
	lowerKey := strings.ToLower(fieldPath)
	trimmedVal := strings.TrimSpace(val)

	// 1. PCI-DSS checks (Payment Card / CVV)
	if strings.Contains(lowerKey, "card_number") || strings.Contains(lowerKey, "pan") || strings.Contains(lowerKey, "cvv") || isValidLuhnCard(trimmedVal) {
		return FieldFinding{
			FieldPath:        fieldPath,
			Category:         "PAYMENT_CARD",
			Sensitivity:      SensitivityCriticalPCI,
			SensitivityLabel: SensitivityCriticalPCI.String(),
			Regulations:      []RegulationTag{RegPCIDSS, RegSOC2},
			SampleMasked:     maskSample(trimmedVal),
		}, true
	}

	// 2. HIPAA PHI checks (ICD-10 diagnosis, Medical Record Number, Patient ID)
	if strings.Contains(lowerKey, "diagnosis") || strings.Contains(lowerKey, "icd10") ||
		strings.Contains(lowerKey, "medical_record") || strings.Contains(lowerKey, "mrn") ||
		strings.Contains(lowerKey, "patient_") || icd10RE.MatchString(trimmedVal) || mrnRE.MatchString(trimmedVal) {
		return FieldFinding{
			FieldPath:        fieldPath,
			Category:         "MEDICAL_PHI",
			Sensitivity:      SensitivityRestrictedPHI,
			SensitivityLabel: SensitivityRestrictedPHI.String(),
			Regulations:      []RegulationTag{RegHIPAA, RegGDPR, RegSOC2},
			SampleMasked:     maskSample(trimmedVal),
		}, true
	}

	// 3. GDPR / PII checks (SSN, Email, Phone, DOB, Passport)
	if strings.Contains(lowerKey, "ssn") || strings.Contains(lowerKey, "tax_id") || ssnRE.MatchString(trimmedVal) {
		return FieldFinding{
			FieldPath:        fieldPath,
			Category:         "GOVERNMENT_ID_SSN",
			Sensitivity:      SensitivityConfidentialPII,
			SensitivityLabel: SensitivityConfidentialPII.String(),
			Regulations:      []RegulationTag{RegGDPR, RegSOC2},
			SampleMasked:     maskSample(trimmedVal),
		}, true
	}
	if strings.Contains(lowerKey, "email") || emailRE.MatchString(trimmedVal) {
		return FieldFinding{
			FieldPath:        fieldPath,
			Category:         "EMAIL",
			Sensitivity:      SensitivityConfidentialPII,
			SensitivityLabel: SensitivityConfidentialPII.String(),
			Regulations:      []RegulationTag{RegGDPR, RegSOC2},
			SampleMasked:     maskSample(trimmedVal),
		}, true
	}
	if strings.Contains(lowerKey, "phone") || phoneRE.MatchString(trimmedVal) {
		return FieldFinding{
			FieldPath:        fieldPath,
			Category:         "PHONE_E164",
			Sensitivity:      SensitivityConfidentialPII,
			SensitivityLabel: SensitivityConfidentialPII.String(),
			Regulations:      []RegulationTag{RegGDPR, RegSOC2},
			SampleMasked:     maskSample(trimmedVal),
		}, true
	}
	if strings.Contains(lowerKey, "dob") || strings.Contains(lowerKey, "date_of_birth") || strings.Contains(lowerKey, "passport") {
		return FieldFinding{
			FieldPath:        fieldPath,
			Category:         "PERSONAL_IDENTIFIER",
			Sensitivity:      SensitivityConfidentialPII,
			SensitivityLabel: SensitivityConfidentialPII.String(),
			Regulations:      []RegulationTag{RegGDPR, RegSOC2},
			SampleMasked:     maskSample(trimmedVal),
		}, true
	}
	return FieldFinding{}, false
}

func finalizeClassificationReport(findings []FieldFinding) ClassificationReport {
	rep := ClassificationReport{
		HighestSensitivity:      SensitivityPublic,
		HighestSensitivityLabel: SensitivityPublic.String(),
		Findings:                findings,
	}
	var regs []RegulationTag
	for _, f := range findings {
		if f.Sensitivity > rep.HighestSensitivity {
			rep.HighestSensitivity = f.Sensitivity
			rep.HighestSensitivityLabel = f.Sensitivity.String()
		}
		switch f.Sensitivity {
		case SensitivityConfidentialPII:
			rep.ContainsPII = true
		case SensitivityRestrictedPHI:
			rep.ContainsPHI = true
			rep.ContainsPII = true
		case SensitivityCriticalPCI:
			rep.ContainsPCI = true
		}
		for _, r := range f.Regulations {
			if !slices.Contains(regs, r) {
				regs = append(regs, r)
			}
		}
	}
	rep.Regulations = regs
	return rep
}

// LineageNodeKind identifies the role of a node in the Data Lineage DAG.
type LineageNodeKind string

const (
	NodeIngress        LineageNodeKind = "INGRESS"
	NodeTransform      LineageNodeKind = "TRANSFORM"
	NodeStorageSink    LineageNodeKind = "STORAGE_SINK"
	NodeSearchSink     LineageNodeKind = "SEARCH_SINK"
	NodeVectorSink     LineageNodeKind = "VECTOR_SINK"
	NodeExternalExport LineageNodeKind = "EXTERNAL_EXPORT"
)

// LineageNode represents an ingress point, transformation stage, or data sink in the LineageGraph.
type LineageNode struct {
	ID                 string           `json:"id"`
	Kind               LineageNodeKind  `json:"kind"`
	Name               string           `json:"name"`
	MaxSensitivity     SensitivityLevel `json:"max_sensitivity"`
	EncryptionAtRest   bool             `json:"encryption_at_rest"`
	MaskingApplied     bool             `json:"masking_applied"`
}

// LineageEdge represents a directed field-level data flow between two LineageNodes.
type LineageEdge struct {
	FromNodeID  string           `json:"from_node_id"`
	ToNodeID    string           `json:"to_node_id"`
	Fields      []string         `json:"fields"`
	Sensitivity SensitivityLevel `json:"sensitivity"`
	Regulations []RegulationTag  `json:"regulations"`
	RecordedAt  time.Time        `json:"recorded_at"`
}

// LineagePolicyViolation describes an unauthorized or unencrypted flow of regulated data into a sink.
type LineagePolicyViolation struct {
	FromNodeID  string          `json:"from_node_id"`
	ToNodeID    string          `json:"to_node_id"`
	Sensitivity string          `json:"sensitivity"`
	Regulations []RegulationTag `json:"regulations"`
	Reason      string          `json:"reason"`
}

// LineageGraph tracks field-level data lineage across application subsystems and enforces sink governance policies.
type LineageGraph struct {
	mu         sync.RWMutex
	nodes      map[string]LineageNode
	edges      []LineageEdge
	violations []LineagePolicyViolation
}

// NewLineageGraph creates an empty LineageGraph.
func NewLineageGraph() *LineageGraph {
	return &LineageGraph{
		nodes: make(map[string]LineageNode),
	}
}

// RegisterNode registers or updates a LineageNode in the graph.
func (g *LineageGraph) RegisterNode(n LineageNode) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.nodes[n.ID] = n
}

// RecordFlow records a field-level data flow from fromID to toID, classifying fields and checking sink policies.
func (g *LineageGraph) RecordFlow(fromID, toID string, fields []string, explicitSensitivity SensitivityLevel) (LineageEdge, *LineagePolicyViolation) {
	schemaRep := ClassifySchema(fields)
	sens := schemaRep.HighestSensitivity
	if explicitSensitivity > sens {
		sens = explicitSensitivity
	}
	regs := schemaRep.Regulations

	edge := LineageEdge{
		FromNodeID:  fromID,
		ToNodeID:    toID,
		Fields:      slices.Clone(fields),
		Sensitivity: sens,
		Regulations: regs,
		RecordedAt:  time.Now().UTC(),
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.edges = append(g.edges, edge)

	toNode, exists := g.nodes[toID]
	if !exists {
		return edge, nil
	}
	// Check sink policy constraints
	if sens > toNode.MaxSensitivity && !toNode.MaskingApplied {
		v := LineagePolicyViolation{
			FromNodeID:  fromID,
			ToNodeID:    toID,
			Sensitivity: sens.String(),
			Regulations: regs,
			Reason:      fmt.Sprintf("sink %q max sensitivity %s exceeded by unmasked %s flow", toID, toNode.MaxSensitivity.String(), sens.String()),
		}
		g.violations = append(g.violations, v)
		return edge, &v
	}
	if sens >= SensitivityConfidentialPII && isSinkKind(toNode.Kind) && !toNode.EncryptionAtRest && !toNode.MaskingApplied {
		v := LineagePolicyViolation{
			FromNodeID:  fromID,
			ToNodeID:    toID,
			Sensitivity: sens.String(),
			Regulations: regs,
			Reason:      fmt.Sprintf("sink %q lacks encryption-at-rest for %s data", toID, sens.String()),
		}
		g.violations = append(g.violations, v)
		return edge, &v
	}
	return edge, nil
}

func isSinkKind(k LineageNodeKind) bool {
	return k == NodeStorageSink || k == NodeSearchSink || k == NodeVectorSink || k == NodeExternalExport
}

// DownstreamImpact returns all transitive downstream node IDs reachable from startNodeID.
func (g *LineageGraph) DownstreamImpact(startNodeID string) []string {
	g.mu.RLock()
	defer g.mu.RUnlock()
	visited := make(map[string]bool)
	queue := []string{startNodeID}
	var impacted []string

	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]
		for _, e := range g.edges {
			if e.FromNodeID == curr && !visited[e.ToNodeID] {
				visited[e.ToNodeID] = true
				impacted = append(impacted, e.ToNodeID)
				queue = append(queue, e.ToNodeID)
			}
		}
	}
	sort.Strings(impacted)
	return impacted
}

// Violations returns a copy of all recorded lineage policy violations.
func (g *LineageGraph) Violations() []LineagePolicyViolation {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return slices.Clone(g.violations)
}

// Counts returns (nodes, edges, violations) counts.
func (g *LineageGraph) Counts() (int, int, int) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return len(g.nodes), len(g.edges), len(g.violations)
}
