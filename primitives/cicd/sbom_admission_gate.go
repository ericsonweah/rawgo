package cicd

import (
	"slices"
	"sync"
	"time"
)

// SupplyChainAdmissionRecord records the result of an SBOM & SLSA v1.0 release admission gate check in CI/CD.
type SupplyChainAdmissionRecord struct {
	PipelineName      string    `json:"pipeline_name"`
	ReleaseID         string    `json:"release_id"`
	BuilderID         string    `json:"builder_id"`
	ComponentCount    int       `json:"component_count"`
	ZeroThirdPartyOK  bool      `json:"zero_third_party_ok"`
	ProvenanceValid   bool      `json:"provenance_valid"`
	Admitted          bool      `json:"admitted"`
	EvaluatedAt       time.Time `json:"evaluated_at"`
}

// SupplyChainAdmissionGate tracks SBOM & SLSA v1.0 release admission gate verdicts across CI/CD pipelines.
type SupplyChainAdmissionGate struct {
	mu      sync.RWMutex
	records []SupplyChainAdmissionRecord
}

// NewSupplyChainAdmissionGate creates a new SupplyChainAdmissionGate.
func NewSupplyChainAdmissionGate() *SupplyChainAdmissionGate {
	return &SupplyChainAdmissionGate{}
}

// RecordAdmission records a SupplyChainAdmissionRecord and returns it.
func (g *SupplyChainAdmissionGate) RecordAdmission(pipelineName, releaseID, builderID string, componentCount int, zeroThirdPartyOK, provenanceValid bool) SupplyChainAdmissionRecord {
	g.mu.Lock()
	defer g.mu.Unlock()
	rec := SupplyChainAdmissionRecord{
		PipelineName:     pipelineName,
		ReleaseID:        releaseID,
		BuilderID:        builderID,
		ComponentCount:   componentCount,
		ZeroThirdPartyOK: zeroThirdPartyOK,
		ProvenanceValid:  provenanceValid,
		Admitted:         zeroThirdPartyOK && provenanceValid && componentCount > 0,
		EvaluatedAt:      time.Now().UTC(),
	}
	g.records = append(g.records, rec)
	return rec
}

// Records returns a copy of all recorded SupplyChainAdmissionRecords.
func (g *SupplyChainAdmissionGate) Records() []SupplyChainAdmissionRecord {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return slices.Clone(g.records)
}
