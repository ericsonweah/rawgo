package mvc

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/compliance"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
)

// ComplianceManager integrates `github.com/ericsonweah/rawgo/primitives/compliance` (PII/PHI/PCI Classification,
// Field-Level Data Lineage DAG, GDPR Art. 17 Crypto-Shredding & Signed Evidence Bundles) with `App.DB`.
type ComplianceManager struct {
	app    *App
	Engine *compliance.Engine
}

func (a *App) configureComplianceIntegration() error {
	eng, err := compliance.NewEngine(a.Config.String("APP_NAME", "rawgo-mvc"))
	if err != nil {
		return err
	}
	// Pre-register standard MVC architectural lineage nodes
	g := eng.Lineage()
	g.RegisterNode(compliance.LineageNode{
		ID:               "mvc.http.ingress",
		Kind:             compliance.NodeIngress,
		Name:             "MVC HTTP / Action Ingress",
		MaxSensitivity:   compliance.SensitivityCriticalPCI,
		EncryptionAtRest: true,
	})
	g.RegisterNode(compliance.LineageNode{
		ID:               "mvc.store.db",
		Kind:             compliance.NodeStorageSink,
		Name:             "MVC Durable Store (AES-256-GCM)",
		MaxSensitivity:   compliance.SensitivityCriticalPCI,
		EncryptionAtRest: true,
	})
	g.RegisterNode(compliance.LineageNode{
		ID:               "mvc.search.index",
		Kind:             compliance.NodeSearchSink,
		Name:             "MVC Full-Text Search Index",
		MaxSensitivity:   compliance.SensitivityInternal,
		EncryptionAtRest: false,
	})

	mgr := &ComplianceManager{
		app:    a,
		Engine: eng,
	}
	a.Compliance = mgr
	mgr.registerRoutesAndOperations()
	return nil
}

// SealSubjectRecord encrypts a subject record in both the Compliance Engine and App.DB.
func (m *ComplianceManager) SealSubjectRecord(ctx context.Context, tenantID, subjectID, recordKey string, plaintext []byte) (compliance.EncryptedSubjectEnvelope, error) {
	env, err := m.Engine.EncryptSubjectData(subjectID, recordKey, plaintext)
	if err != nil {
		return compliance.EncryptedSubjectEnvelope{}, err
	}
	if m.app != nil && m.app.DB != nil {
		if err := m.app.DB.SealSubjectRecord(ctx, tenantID, subjectID, recordKey, plaintext); err != nil {
			return compliance.EncryptedSubjectEnvelope{}, err
		}
	}
	return env, nil
}

// CryptoShredSubject executes GDPR/HIPAA crypto-shredding across both the Compliance Engine and App.DB.
func (m *ComplianceManager) CryptoShredSubject(ctx context.Context, tenantID, subjectID, reason, actor string) (compliance.ErasureCertificate, error) {
	cert, err := m.Engine.CryptoShredSubject(subjectID, reason, actor)
	if err != nil {
		return compliance.ErasureCertificate{}, err
	}
	if m.app != nil && m.app.DB != nil {
		_, _ = m.app.DB.CryptoShredSubjectInStore(ctx, tenantID, subjectID, reason, actor)
	}
	return cert, nil
}

func (m *ComplianceManager) registerRoutesAndOperations() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/compliance/classify", func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		rep := compliance.ClassifyPayload(payload)
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	})

	m.app.Router.Post("/api/compliance/lineage", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			FromID string   `json:"from_id"`
			ToID   string   `json:"to_id"`
			Fields []string `json:"fields"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		edge, viol := m.Engine.Lineage().RecordFlow(req.FromID, req.ToID, req.Fields, compliance.SensitivityPublic)
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"edge":       edge,
			"violation":  viol,
			"downstream": m.Engine.Lineage().DownstreamImpact(req.FromID),
		})
	})

	m.app.Router.Post("/api/compliance/shred", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			TenantID  string `json:"tenant_id,omitempty"`
			SubjectID string `json:"subject_id"`
			Reason    string `json:"reason"`
			Actor     string `json:"actor"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		cert, err := m.CryptoShredSubject(r.Context(), req.TenantID, req.SubjectID, req.Reason, req.Actor)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, cert)
	})

	m.app.Router.Get("/api/compliance/evidence", func(w http.ResponseWriter, r *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, m.Engine.GenerateEvidenceBundle())
	})

	m.app.Router.Get("/_rawgo/compliance/status", func(w http.ResponseWriter, r *http.Request) {
		nodes, edges, viols := m.Engine.Lineage().Counts()
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"engine":            "rawgo-compliance-pii-lineage-cryptoshred",
			"lineage_nodes":     nodes,
			"lineage_edges":     edges,
			"policy_violations": viols,
		})
	})

	m.app.RegisterOperation("compliance.shred", func(ctx context.Context, _ *App, inMap map[string]any) (any, error) {
		cert, err := m.CryptoShredSubject(
			ctx,
			fmt.Sprint(inMap["tenant_id"]),
			fmt.Sprint(inMap["subject_id"]),
			fmt.Sprint(inMap["reason"]),
			fmt.Sprint(inMap["actor"]),
		)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"certificate_id":  cert.CertificateID,
			"subject_id":      cert.SubjectID,
			"key_fingerprint": cert.KeyFingerprint,
			"audit_hash":      cert.AuditEntryHash,
		}, nil
	})
}
