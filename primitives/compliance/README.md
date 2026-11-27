# `github.com/ericsonweah/rawgo/primitives/compliance` (`v0.2.0`)

Standalone, 100% zero-third-party-dependency **NIST OSCAL-Style Multi-Framework Control & Continuous Evidence Engine**, **Configuration Drift Detector**, **Merkle + Ed25519 Audit Evidence Bundle Sealer**, **PII/PHI/PCI Classifier**, **Field-Level Data-Lineage DAG**, and **GDPR/HIPAA Crypto-Shredding Engine** for Go `1.27+`.

## Capabilities

- **NIST OSCAL-Style Multi-Framework Control & Continuous Evidence Engine (`ControlFramework`, `OSCALCatalog`, `EvaluateCompliancePosture`)**:
  - Cross-maps automated technical evidence probes (`encryption_at_rest`, `mfa_prf_enforcement`, `tls_acme_rotation_window`, `key_ceremony_quorum`, `immutable_audit_log_retention`) onto **`SOC2-TSC`**, **`ISO-27001:2022`**, **`PCI-DSS-v4.0`**, and **`NIST-800-53r5`** controls.
  - Computes per-framework coverage ratios, failing parameter violations, and freshness/staleness alerts (`StalenessViolation`).
- **Configuration Drift Detection (`DetectConfigurationDrift`)**:
  - Evaluates live component settings against approved `ConfigurationBaseline` specifications (`MISSING_COMPONENT`, `MISSING_SETTING`, `MODIFIED_SETTING`, `UNAPPROVED_SETTING`) and maps every drift item onto impacted regulatory controls across all four frameworks.
- **Ed25519 + RFC 6962 SHA-256 Merkle Audit Evidence Bundles (`SealAuditEvidenceBundle`, `VerifyAuditEvidenceBundle`, `VerifyMerkleInclusionProof`)**:
  - Commits control assessments, technical probe observations, and drift records into a domain-separated (`0x00` leaf / `0x01` interior) SHA-256 Merkle tree with per-leaf $O(\log N)$ inclusion proofs signed under Ed25519.
- **Automated PII / PHI / PCI Classifier, Lineage Governance & GDPR Art. 17 Crypto-Shredding (`ClassifyPayload`, `LineageGraph`, `Engine`)**:
  - Classifies structured schemas/payloads (`GDPR`, `HIPAA`, `PCI_DSS`, `SOC2`), enforces sink encryption/masking policies, and performs per-subject AES-256-GCM DEK zeroization (`CryptoShredSubject`) with hash-chained `ErasureCertificate` proofs.
