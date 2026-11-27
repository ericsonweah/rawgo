package compliance

import (
	"errors"
	"slices"
	"testing"
)

func TestPIIClassifierLineagePolicyAndCryptoShreddingEvidence(t *testing.T) {
	// 1. Classify mixed PII + PHI + PCI payload
	rep := ClassifyPayload(map[string]any{
		"patient_name": "Elena Rostova",
		"email":        "elena.rostova@clinic.internal",
		"ssn":          "123-45-6789",
		"diagnosis":    "J06.9",
		"card_number":  "4532015112830366", // Valid Luhn Visa test number
	})
	if rep.HighestSensitivity != SensitivityCriticalPCI || !rep.ContainsPII || !rep.ContainsPHI || !rep.ContainsPCI {
		t.Fatalf("unexpected classification report: %+v", rep)
	}
	if !slices.Contains(rep.Regulations, RegGDPR) || !slices.Contains(rep.Regulations, RegHIPAA) || !slices.Contains(rep.Regulations, RegPCIDSS) {
		t.Fatalf("expected GDPR, HIPAA, and PCI_DSS regulations, got %v", rep.Regulations)
	}

	// 2. Lineage DAG & Sink Governance Policy Violation detection
	eng, err := NewEngine("sovereign-health-eu")
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	g := eng.Lineage()
	g.RegisterNode(LineageNode{ID: "http.patient_intake", Kind: NodeIngress, Name: "Patient Intake Action", MaxSensitivity: SensitivityCriticalPCI})
	g.RegisterNode(LineageNode{ID: "store.encrypted_ehr", Kind: NodeStorageSink, Name: "Encrypted EHR Store", MaxSensitivity: SensitivityRestrictedPHI, EncryptionAtRest: true})
	g.RegisterNode(LineageNode{ID: "search.unencrypted_analytics", Kind: NodeSearchSink, Name: "Unencrypted Analytics Index", MaxSensitivity: SensitivityInternal, EncryptionAtRest: false})

	// Compliant flow into encrypted EHR store
	if _, viol := g.RecordFlow("http.patient_intake", "store.encrypted_ehr", []string{"patient_id", "diagnosis", "email"}, SensitivityRestrictedPHI); viol != nil {
		t.Fatalf("expected no violation for encrypted EHR store, got %+v", viol)
	}
	// Non-compliant flow of PHI into unencrypted analytics index must trigger violation
	if _, viol := g.RecordFlow("store.encrypted_ehr", "search.unencrypted_analytics", []string{"diagnosis", "ssn"}, SensitivityRestrictedPHI); viol == nil {
		t.Fatalf("expected lineage policy violation for unencrypted analytics sink")
	}
	impacted := g.DownstreamImpact("http.patient_intake")
	if len(impacted) != 2 {
		t.Fatalf("expected 2 downstream impacted nodes, got %v", impacted)
	}

	// 3. Cryptographic Crypto-Shredding (GDPR Art. 17 Right-to-Erasure)
	env, err := eng.EncryptSubjectData("subj-elena-001", "ehr.medical_notes", []byte("Diagnosis J06.9 confidential notes"))
	if err != nil {
		t.Fatalf("EncryptSubjectData: %v", err)
	}
	// Simulate an immutable backup copy of the ciphertext envelope
	backupCopy := env

	pt, err := eng.DecryptSubjectData(env)
	if err != nil || string(pt) != "Diagnosis J06.9 confidential notes" {
		t.Fatalf("DecryptSubjectData before shred failed: %v", err)
	}

	// Execute GDPR Right-to-Erasure crypto-shredding
	cert, err := eng.CryptoShredSubject("subj-elena-001", "GDPR Art. 17 erasure request #9941", "dpo@clinic.internal")
	if err != nil {
		t.Fatalf("CryptoShredSubject: %v", err)
	}
	if cert.CertificateID == "" || cert.SubjectID != "subj-elena-001" {
		t.Fatalf("unexpected ErasureCertificate: %+v", cert)
	}

	// Decrypting the backup copy after crypto-shredding must fail closed with ErrSubjectCryptoShredded
	if _, err := eng.DecryptSubjectData(backupCopy); !errors.Is(err, ErrSubjectCryptoShredded) {
		t.Fatalf("expected ErrSubjectCryptoShredded on backup ciphertext, got %v", err)
	}

	// 4. Generate & verify signed SOC2/HIPAA/GDPR Evidence Bundle
	bundle := eng.GenerateEvidenceBundle()
	if bundle.ShreddedSubjectsCount != 1 || bundle.PolicyViolationCount != 1 {
		t.Fatalf("unexpected bundle counts: %+v", bundle)
	}
	if err := VerifyEvidenceBundle(bundle); err != nil {
		t.Fatalf("VerifyEvidenceBundle failed: %v", err)
	}

	// Tampering with an audit entry must fail VerifyEvidenceBundle
	bundle.AuditEntries[0].Details = "tampered"
	if err := VerifyEvidenceBundle(bundle); !errors.Is(err, ErrTamperedAuditChain) {
		t.Fatalf("expected ErrTamperedAuditChain on tampered bundle, got %v", err)
	}
}
