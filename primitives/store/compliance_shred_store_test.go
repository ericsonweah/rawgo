package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func TestComplianceCryptoShredStoreWithMultiTenantRLS(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "compliance.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	ctxTenantA := WithTenant(context.Background(), "tenant-eu")
	ctxTenantB := WithTenant(context.Background(), "tenant-us")

	if err := db.SealSubjectRecord(ctxTenantA, "tenant-eu", "patient-42", "medical_summary", []byte("ICD-10 J06.9")); err != nil {
		t.Fatalf("SealSubjectRecord: %v", err)
	}

	// Cross-tenant access must be blocked by RLS
	if _, err := db.OpenSubjectRecord(ctxTenantB, "tenant-eu", "patient-42", "medical_summary"); !errors.Is(err, ErrCrossTenantAccess) {
		t.Fatalf("expected ErrCrossTenantAccess across tenants, got %v", err)
	}

	// Tenant A can open before crypto-shredding
	pt, err := db.OpenSubjectRecord(ctxTenantA, "tenant-eu", "patient-42", "medical_summary")
	if err != nil || string(pt) != "ICD-10 J06.9" {
		t.Fatalf("OpenSubjectRecord before shred: %v (%q)", err, string(pt))
	}

	// Crypto-shred patient-42 in store
	erasure, err := db.CryptoShredSubjectInStore(ctxTenantA, "tenant-eu", "patient-42", "GDPR Art. 17 erasure", "dpo@eu.internal")
	if err != nil {
		t.Fatalf("CryptoShredSubjectInStore: %v", err)
	}
	if erasure.SubjectID != "patient-42" || erasure.KeyFingerprint == "" {
		t.Fatalf("unexpected erasure record: %+v", erasure)
	}

	// Opening after crypto-shredding must fail with ErrSubjectCryptoShredded
	if _, err := db.OpenSubjectRecord(ctxTenantA, "tenant-eu", "patient-42", "medical_summary"); !errors.Is(err, ErrSubjectCryptoShredded) {
		t.Fatalf("expected ErrSubjectCryptoShredded after erasure, got %v", err)
	}
}
