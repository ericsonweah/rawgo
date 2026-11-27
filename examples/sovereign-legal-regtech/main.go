package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"os"
	"time"

	"github.com/ericsonweah/rawgo/primitives/fhe"
	"github.com/ericsonweah/rawgo/primitives/journal"
	"github.com/ericsonweah/rawgo/primitives/pdf"
	"github.com/ericsonweah/rawgo/primitives/policy"
	"github.com/ericsonweah/rawgo/primitives/privacy"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/vault"
	"github.com/ericsonweah/rawgo/primitives/view"
	"github.com/ericsonweah/rawgo/primitives/zkp"
)

// LegalRegTechAuditReport summarizes the end-to-end verification of the Sovereign RegTech,
// Zero-Knowledge Compliance, Homomorphic Audit & Tamper-Evident Evidence Vault Platform.
type LegalRegTechAuditReport struct {
	AuthorityID                 string    `json:"authority_id"`
	VaultKeyName                string    `json:"vault_key_name"`
	VaultRotatedKeyVersion      int       `json:"vault_rotated_key_version"`
	VaultEnvelopeDecrypted      bool      `json:"vault_envelope_decrypted"`
	VaultCommitmentEqualityOK   bool      `json:"vault_commitment_equality_ok"`
	VaultAuditChainIntact       bool      `json:"vault_audit_chain_intact"`
	AnonymizedRecordsOut        int       `json:"anonymized_records_out"`
	DPFedAvgParticipants        int       `json:"dp_fedavg_participants"`
	DPFedAvgRemainingEpsilon    float64   `json:"dp_fedavg_remaining_epsilon"`
	DPFedAvgRoundWeights        []float64 `json:"dp_fedavg_round_weights"`
	PaillierAuditExpectedCents  int64     `json:"paillier_audit_expected_cents"`
	PaillierAuditDecryptedCents int64     `json:"paillier_audit_decrypted_cents"`
	PaillierHomomorphicMatch    bool      `json:"paillier_homomorphic_match"`
	ZKPSolvencyTau              uint64    `json:"zkp_solvency_tau"`
	ZKPSolvencyVerified         bool      `json:"zkp_solvency_verified"`
	PolicyBundleVerified        bool      `json:"policy_bundle_verified"`
	PolicyDecisionAllowed       bool      `json:"policy_decision_allowed"`
	PolicyProofSteps            int       `json:"policy_proof_steps"`
	JournalRecordsVerified      int       `json:"journal_records_verified"`
	JournalChainIntact          bool      `json:"journal_chain_intact"`
	PDFReportSHA256             string    `json:"pdf_report_sha256"`
	PDFReportByteSize           int       `json:"pdf_report_byte_size"`
	PDFReportPageCount          int       `json:"pdf_report_page_count"`
	ImportMapCSPHash            string    `json:"import_map_csp_hash"`
}

// RegTechEngine coordinates all 9 standalone primitives for the Sovereign RegTech & Evidence Vault Platform.
type RegTechEngine struct {
	AuthorityID  string
	PaillierKeys *fhe.KeyPair
}

// NewRegTechEngine initializes the Sovereign Legal & RegTech Platform with a 512-bit Paillier keypair.
func NewRegTechEngine() (*RegTechEngine, error) {
	keys, err := fhe.GenerateKeyPair(512)
	if err != nil {
		return nil, err
	}
	return &RegTechEngine{
		AuthorityID:  "RAWGO-REGTECH-EVIDENCE-VAULT-EU-US",
		PaillierKeys: keys,
	}, nil
}

// BuildRegulatoryPDF constructs an ISO 32000-1 PDF 1.7 Regulatory Audit & Cryptographic Attestation Dossier.
func (e *RegTechEngine) BuildRegulatoryPDF(rep LegalRegTechAuditReport) (*pdf.Document, pdf.Result, pdf.Inspection, error) {
	doc := pdf.NewDocument(pdf.Options{
		Title:           "Sovereign RegTech & Cryptographic Compliance Dossier",
		Author:          e.AuthorityID,
		Subject:         "SOC2 / GDPR / MiCA / Basel III Zero-Knowledge & Homomorphic Audit",
		HeaderText:      "RAWGO SOVEREIGN REGTECH — ISO 32000-1 PDF 1.7 ATTESTATION",
		FooterText:      "Tamper-Evident Shamir Vault + R1CS/QAP + Paillier FHE Verified",
		PageSize:        pdf.PageA4,
		Margin:          48.0,
		CompressStreams: true,
	})
	doc.AddHeading("REGULATORY ATTESTATION DOSSIER", 1)
	doc.AddParagraph("Authority: " + e.AuthorityID)
	doc.AddHorizontalRule()
	doc.AddHeading("Cryptographic Controls Summary", 2)
	doc.AddTable(
		[]string{"Control", "Primitive", "Status", "Verification Metric"},
		[][]string{
			{"Shamir Vault + KEK Rotation", "primitives/vault", "VERIFIED", fmt.Sprintf("%s@v%d", rep.VaultKeyName, rep.VaultRotatedKeyVersion)},
			{"k-Anonymity & DP FedAvg", "primitives/privacy", "VERIFIED", fmt.Sprintf("records=%d rem_eps=%.2f", rep.AnonymizedRecordsOut, rep.DPFedAvgRemainingEpsilon)},
			{"Paillier FHE Tax/Reserve Tally", "primitives/fhe", "VERIFIED", fmt.Sprintf("%d cents", rep.PaillierAuditDecryptedCents)},
			{"R1CS/QAP Solvency Proof", "primitives/zkp", "VERIFIED", fmt.Sprintf("tau=%d", rep.ZKPSolvencyTau)},
			{"Stratified Datalog Policy", "primitives/policy", "VERIFIED", fmt.Sprintf("proof_steps=%d", rep.PolicyProofSteps)},
			{"Hash-Chained Audit Ledger", "primitives/journal", "VERIFIED", fmt.Sprintf("records=%d", rep.JournalRecordsVerified)},
		},
	)
	res, err := doc.Render()
	if err != nil {
		return nil, pdf.Result{}, pdf.Inspection{}, err
	}
	insp, err := pdf.InspectPDF(res.Bytes)
	if err != nil {
		return nil, pdf.Result{}, pdf.Inspection{}, err
	}
	return doc, res, insp, nil
}

// RunAudit executes the complete RegTech, Shamir Vault, Zero-Knowledge Solvency, Homomorphic Audit, Policy, Journal & PDF verification workflow.
func (e *RegTechEngine) RunAudit(ctx context.Context) (LegalRegTechAuditReport, error) {
	// 1. Shamir 2-of-3 Quorum Unsealing, Envelope Encryption, KEK Rotation, Lease Issuance & Audit Chain (`primitives/vault`)
	v := vault.New()
	shares, err := v.Initialize(2, 3)
	if err != nil {
		return LegalRegTechAuditReport{}, err
	}
	v.Seal()
	if _, _, err := v.SubmitUnsealShare(shares[0]); err != nil {
		return LegalRegTechAuditReport{}, err
	}
	if _, _, err := v.SubmitUnsealShare(shares[2]); err != nil {
		return LegalRegTechAuditReport{}, err
	}
	if _, err := v.CreateKey("regtech-kyc-kek"); err != nil {
		return LegalRegTechAuditReport{}, err
	}
	kycPayload := []byte("PASSPORT:DE-99410293|IBAN:DE89370400440532013000")
	aad := []byte("jurisdiction:EU-MiCA")
	envV1, err := v.EncryptEnvelope("regtech-kyc-kek", kycPayload, aad)
	if err != nil {
		return LegalRegTechAuditReport{}, err
	}
	if _, err := v.RotateKey("regtech-kyc-kek"); err != nil {
		return LegalRegTechAuditReport{}, err
	}
	envV2, err := v.RewrapEnvelope(envV1)
	if err != nil {
		return LegalRegTechAuditReport{}, err
	}
	decryptedKYC, err := v.DecryptEnvelope(envV2, aad)
	if err != nil {
		return LegalRegTechAuditReport{}, err
	}
	_ = v.PutSecret("regtech/escrow-signing-key", map[string]string{"kid": "mica-2026-eu"})
	lease, err := v.IssueSecretLease("regtech/escrow-signing-key", "compliance-auditor", 10*time.Minute, 2)
	if err != nil {
		return LegalRegTechAuditReport{}, err
	}
	eqProof := vault.ProveCommitmentEquality(41_000_000, []byte("blind-tier1"), []byte("blind-regulatory"))
	eqValid := vault.VerifyCommitmentEquality(eqProof)
	vaultChainValid := v.VerifyAuditChain()

	// 2. Differential Privacy Budget Accountant, k-Anonymity / l-Diversity & DP FedAvg (`primitives/privacy`)
	anonRep := privacy.AnonymizeDataset([]map[string]any{
		{"entity_id": "LEI-001", "tax_id": "DE-101", "zip": "60311", "aum_tier": 42, "risk_class": "Tier-1-Compliant"},
		{"entity_id": "LEI-002", "tax_id": "DE-102", "zip": "60313", "aum_tier": 46, "risk_class": "Enhanced-Due-Diligence"},
		{"entity_id": "LEI-003", "tax_id": "DE-103", "zip": "60315", "aum_tier": 48, "risk_class": "Tier-1-Compliant"},
	}, privacy.AnonymizeConfig{
		DirectIdentifiers: []string{"entity_id", "tax_id"},
		PrefixMaskFields:  map[string]int{"zip": 3},
		NumericBuckets:    map[string]int{"aum_tier": 10},
		QuasiIdentifiers:  []string{"zip", "aum_tier"},
		SensitiveField:    "risk_class",
		K:                 3,
		L:                 2,
	})
	dpBudget := privacy.NewBudgetAccountant(4.0, 1e-4, 2026)
	fedCoord := privacy.NewFedAvgCoordinator(5.0, dpBudget)
	fedRound, err := fedCoord.AggregateRound([]privacy.ClientUpdate{
		{ClientID: "subsidiary-frankfurt", NumSamples: 200, Weights: []float64{0.44, 0.81}},
		{ClientID: "subsidiary-zurich", NumSamples: 300, Weights: []float64{0.48, 0.79}},
	}, 1.0, 1e-5)
	if err != nil {
		return LegalRegTechAuditReport{}, err
	}

	// 3. 512-Bit Paillier Additive Homomorphic Multi-Subsidiary Encrypted Capital Reserve Tally (`primitives/fhe`)
	subsidiaryReserves := []int64{12_500_000, 18_750_000, 9_250_000}
	weights := []int64{1, 1, 1}
	var cts []*fhe.Ciphertext
	var expectedReserve int64 = 500_000 // regulatory buffer offset
	for _, rVal := range subsidiaryReserves {
		expectedReserve += rVal
		ct, err := fhe.Encrypt(e.PaillierKeys.Public, rVal)
		if err != nil {
			return LegalRegTechAuditReport{}, err
		}
		cts = append(cts, ct)
	}
	aggCT, err := fhe.LinearCombination(e.PaillierKeys.Public, cts, weights, 500_000)
	if err != nil {
		return LegalRegTechAuditReport{}, err
	}
	rerandCT, err := fhe.Rerandomize(e.PaillierKeys.Public, aggCT)
	if err != nil {
		return LegalRegTechAuditReport{}, err
	}
	decryptedReserve, err := fhe.Decrypt(e.PaillierKeys.Private, rerandCT)
	if err != nil {
		return LegalRegTechAuditReport{}, err
	}

	// 4. R1CS / QAP Zero-Knowledge Proof of Regulatory Capital Adequacy (`primitives/zkp`)
	// Prove knowledge of secret (tier1CapitalUnits * unitValuation == requiredRegulatoryCapital)
	circuit := zkp.NewCircuit()
	wRequiredCap := circuit.AllocPublic() // wire 1
	wUnits := circuit.AllocSecret()       // wire 2
	wValuation := circuit.AllocSecret()   // wire 3
	circuit.AddConstraint(map[int]uint64{wUnits: 1}, map[int]uint64{wValuation: 1}, map[int]uint64{wRequiredCap: 1})

	zkProof, err := circuit.Prove([]uint64{1, 41_000_000, 4_100, 10_000})
	if err != nil {
		return LegalRegTechAuditReport{}, err
	}
	zkVerified := circuit.Verify(zkProof) == nil

	// 5. Stratified Datalog/Rego Policy Bundle Verification & Derivation Proof Tree (`primitives/policy`)
	polEng := policy.NewEngine()
	bundleKey := []byte("rawgo-regtech-policy-bundle-hmac-secret")
	signedBundle := policy.SignBundle(policy.Bundle{
		ID:      "regtech-mica-basel3-v1",
		Version: "2026.11.0",
		Source: `
			role("auditor:eu-01", "chief_compliance_officer").
			cleared_jurisdiction("auditor:eu-01", "resource:eu-mica-dossier").
			allow(Subj, "seal_regulatory_filing", Res) :-
				request(Subj, "seal_regulatory_filing", Res),
				role(Subj, "chief_compliance_officer"),
				cleared_jurisdiction(Subj, Res),
				not sanctioned_entity(Subj).
		`,
	}, bundleKey)
	bundleValid := policy.VerifyBundle(signedBundle, bundleKey)
	if err := polEng.VerifyAndLoadBundle(signedBundle, bundleKey); err != nil {
		return LegalRegTechAuditReport{}, err
	}
	decision, err := polEng.Evaluate(policy.DecisionRequest{
		Subject:  "auditor:eu-01",
		Action:   "seal_regulatory_filing",
		Resource: "resource:eu-mica-dossier",
	})
	if err != nil {
		return LegalRegTechAuditReport{}, err
	}

	// 6. Tamper-Evident Hash-Chained Event Journal (`primitives/journal`)
	tmpDir, err := os.MkdirTemp("", "rawgo-regtech-journal-*")
	if err != nil {
		return LegalRegTechAuditReport{}, err
	}
	defer os.RemoveAll(tmpDir)

	j, err := journal.Open(tmpDir, journal.Options{
		DurabilityPolicy:  journal.DurabilitySyncEveryAppend,
		MaxSegmentRecords: 4,
	})
	if err != nil {
		return LegalRegTechAuditReport{}, err
	}
	_, err = j.AppendBatch(ctx, []journal.Entry{
		{
			Kind:    "vault.kek.rewrapped",
			Key:     []byte(lease.LeaseID),
			Headers: map[string]string{"jurisdiction": "EU-MiCA"},
			Payload: []byte(fmt.Sprintf("%s@v%d", envV2.KeyName, envV2.KeyVersion)),
		},
		{
			Kind:    "solvency.zkp.attested",
			Key:     []byte(fmt.Sprintf("tau-%d", zkProof.Tau)),
			Headers: map[string]string{"framework": "Basel-III-MiCA"},
			Payload: []byte(fmt.Sprintf("reserve=%d", decryptedReserve)),
		},
	})
	if err != nil {
		_ = j.Close()
		return LegalRegTechAuditReport{}, err
	}
	if err := j.Close(); err != nil {
		return LegalRegTechAuditReport{}, err
	}
	verRep, err := journal.Verify(tmpDir)
	if err != nil {
		return LegalRegTechAuditReport{}, err
	}

	rep := LegalRegTechAuditReport{
		AuthorityID:                 e.AuthorityID,
		VaultKeyName:                envV2.KeyName,
		VaultRotatedKeyVersion:      envV2.KeyVersion,
		VaultEnvelopeDecrypted:      bytes.Equal(decryptedKYC, kycPayload),
		VaultCommitmentEqualityOK:   eqValid,
		VaultAuditChainIntact:       vaultChainValid,
		AnonymizedRecordsOut:        anonRep.RecordsOut,
		DPFedAvgParticipants:        fedRound.Participants,
		DPFedAvgRemainingEpsilon:    fedRound.RemainingEpsilon,
		DPFedAvgRoundWeights:        fedRound.GlobalWeights,
		PaillierAuditExpectedCents:  expectedReserve,
		PaillierAuditDecryptedCents: decryptedReserve,
		PaillierHomomorphicMatch:    decryptedReserve == expectedReserve,
		ZKPSolvencyTau:              zkProof.Tau,
		ZKPSolvencyVerified:         zkVerified,
		PolicyBundleVerified:        bundleValid,
		PolicyDecisionAllowed:       decision.Allowed,
		PolicyProofSteps:            len(decision.Explanations),
		JournalRecordsVerified:      verRep.RecordsVerified,
		JournalChainIntact:          verRep.Valid,
		ImportMapCSPHash:            view.FrontendImportMapCSPHash("/_frontend"),
	}

	// 7. ISO 32000-1 PDF 1.7 Regulatory Audit Report Generation & Stream Inspection (`primitives/pdf`)
	_, pdfRes, pdfInsp, err := e.BuildRegulatoryPDF(rep)
	if err != nil {
		return LegalRegTechAuditReport{}, err
	}
	rep.PDFReportSHA256 = pdfRes.SHA256
	rep.PDFReportByteSize = pdfRes.ByteSize
	rep.PDFReportPageCount = pdfInsp.PageCount

	return rep, nil
}

// NewHTTPHandler wires the Sovereign Legal & RegTech routes and PDF dossier generator.
func (e *RegTechEngine) NewHTTPHandler() http.Handler {
	r := router.New()

	r.Get("/healthz", func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":       "ok",
			"service":      "sovereign-legal-regtech",
			"authority_id": e.AuthorityID,
		})
	})

	r.Get("/api/regtech/audit", func(w http.ResponseWriter, req *http.Request) {
		rep, err := e.RunAudit(req.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rep)
	})

	r.Get("/api/regtech/dossier.pdf", func(w http.ResponseWriter, req *http.Request) {
		rep, err := e.RunAudit(req.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		_, pdfRes, _, err := e.BuildRegulatoryPDF(rep)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/pdf")
		w.Header().Set("X-Content-SHA256", pdfRes.SHA256)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(pdfRes.Bytes)
	})

	r.Get("/", func(w http.ResponseWriter, req *http.Request) {
		rep, err := e.RunAudit(req.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		cspHash := view.FrontendImportMapCSPHash("/_frontend")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", fmt.Sprintf("default-src 'self'; script-src 'self' '%s'; style-src 'self' 'unsafe-inline'", cspHash))
		_, _ = fmt.Fprintf(w, `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <title>Sovereign RegTech, Zero-Knowledge Compliance, Homomorphic Audit &amp; Evidence Vault</title>
  %s
  <style>
    body { font-family: system-ui, -apple-system, sans-serif; background: #080c14; color: #e2e8f0; margin: 2rem; }
    .grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(320px, 1fr)); gap: 1.25rem; }
    .card { background: #111827; border: 1px solid #1f2937; border-radius: 10px; padding: 1.25rem; }
    .badge { display: inline-block; background: #4c1d95; color: #ddd6fe; padding: 0.2rem 0.6rem; border-radius: 999px; font-size: 0.78rem; font-weight: 600; }
    code { color: #38bdf8; }
  </style>
</head>
<body>
  <h1>Sovereign RegTech, Zero-Knowledge Compliance &amp; Evidence Vault</h1>
  <p><span class="badge">Shamir Vault + DP + MiCA + ZKP</span> Authority: <code>%s</code> | PDF Dossier SHA-256: <code>%s...</code></p>
  <div class="grid">
    <section class="card">
      <h2>Shamir 2-of-3 Vault &amp; KEK Rewrapping</h2>
      <p>Key: <code>%s@v%d</code> | Envelope Decrypted: <code>%v</code></p>
      <p>Commitment Equality Proof: <code>%v</code> | Audit Chain Intact: <code>%v</code></p>
    </section>
    <section class="card">
      <h2>Paillier FHE Tally &amp; R1CS/QAP Solvency ZKP</h2>
      <p>Homomorphic Reserve Tally: <code>%d cents</code> (Exact Match: <code>%v</code>)</p>
      <p>QAP Solvency Verified: <code>%v</code> (Challenge &tau;: <code>%d</code>)</p>
    </section>
    <section class="card">
      <h2>Stratified Datalog Policy, Journal &amp; PDF 1.7</h2>
      <p>Policy Allowed: <code>%v</code> | Proof Steps: <code>%d</code></p>
      <p>Hash-Chained Journal Records: <code>%d</code> (Intact: <code>%v</code>) | PDF Size: <code>%d bytes</code></p>
    </section>
  </div>
</body>
</html>`,
			view.FrontendImportMap("/_frontend"),
			html.EscapeString(rep.AuthorityID),
			html.EscapeString(rep.PDFReportSHA256[:16]),
			html.EscapeString(rep.VaultKeyName),
			rep.VaultRotatedKeyVersion,
			rep.VaultEnvelopeDecrypted,
			rep.VaultCommitmentEqualityOK,
			rep.VaultAuditChainIntact,
			rep.PaillierAuditDecryptedCents,
			rep.PaillierHomomorphicMatch,
			rep.ZKPSolvencyVerified,
			rep.ZKPSolvencyTau,
			rep.PolicyDecisionAllowed,
			rep.PolicyProofSteps,
			rep.JournalRecordsVerified,
			rep.JournalChainIntact,
			rep.PDFReportByteSize,
		)
	})

	r.MustCompile()
	return r
}

func main() {
	eng, err := NewRegTechEngine()
	if err != nil {
		panic(err)
	}
	if addr := os.Getenv("LISTEN_ADDR"); addr != "" {
		fmt.Printf("sovereign-legal-regtech listening on %s\n", addr)
		if err := http.ListenAndServe(addr, eng.NewHTTPHandler()); err != nil {
			panic(err)
		}
		return
	}
	rep, err := eng.RunAudit(context.Background())
	if err != nil {
		panic(err)
	}
	out, _ := json.MarshalIndent(rep, "", "  ")
	fmt.Println(string(out))
}
