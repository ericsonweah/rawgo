package store

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

const (
	complianceDEKsTable     = "_rawgo_compliance_deks"
	complianceRecordsTable  = "_rawgo_compliance_records"
	complianceErasuresTable = "_rawgo_compliance_erasures"
)

// ErrSubjectCryptoShredded is returned when opening a record whose subject DEK was destroyed.
var ErrSubjectCryptoShredded = errors.New("store: subject DEK has been crypto-shredded (right-to-erasure)")

// ComplianceErasureRecord records a durable GDPR/HIPAA crypto-shredding erasure event in store.DB.
type ComplianceErasureRecord struct {
	TenantID       string    `json:"tenant_id"`
	SubjectID      string    `json:"subject_id"`
	KeyFingerprint string    `json:"key_fingerprint"`
	Reason         string    `json:"reason"`
	Actor          string    `json:"actor"`
	ShreddedAt     time.Time `json:"shredded_at"`
}

// EnsureComplianceTables creates the durable crypto-shredding tables in store.DB if they do not exist.
func (db *DB) EnsureComplianceTables(ctx context.Context) error {
	if db == nil {
		return ErrClosed
	}
	return db.WithTx(ctx, func(tx *Tx) error {
		for _, spec := range []TableSchema{
			{
				Name: complianceDEKsTable,
				Columns: []ColumnDef{
					{Name: "tenant_id", Index: true},
					{Name: "subject_id", Index: true},
					{Name: "shredded", Index: true},
				},
			},
			{
				Name: complianceRecordsTable,
				Columns: []ColumnDef{
					{Name: "tenant_id", Index: true},
					{Name: "subject_id", Index: true},
					{Name: "record_key", Index: true},
				},
			},
			{
				Name: complianceErasuresTable,
				Columns: []ColumnDef{
					{Name: "tenant_id", Index: true},
					{Name: "subject_id", Index: true},
				},
			},
		} {
			if err := tx.CreateTable(spec); err != nil && !errors.Is(err, ErrTableExists) {
				return err
			}
		}
		return nil
	})
}

func resolveComplianceTenant(ctx context.Context, explicit string) (string, error) {
	activeTenant := CurrentTenantID(ctx)
	bypassed := IsRLSBypassed(ctx)
	tenantID := strings.TrimSpace(explicit)
	if activeTenant != "" && !bypassed {
		if tenantID == "" {
			tenantID = activeTenant
		} else if tenantID != activeTenant {
			return "", fmt.Errorf("%w: active tenant %q cannot access compliance keys for tenant %q",
				ErrCrossTenantAccess, activeTenant, tenantID)
		}
	}
	if tenantID == "" {
		tenantID = "default"
	}
	return tenantID, nil
}

// SealSubjectRecord encrypts and persists a subject-bound record under a dedicated per-subject DEK in store.DB.
func (db *DB) SealSubjectRecord(ctx context.Context, tenantID, subjectID, recordKey string, plaintext []byte) error {
	if db == nil {
		return ErrClosed
	}
	resolvedTenant, err := resolveComplianceTenant(ctx, tenantID)
	if err != nil {
		return err
	}
	if err := db.EnsureComplianceTables(ctx); err != nil {
		return err
	}
	sub := strings.TrimSpace(subjectID)
	rkey := strings.TrimSpace(recordKey)
	dekDocID := resolvedTenant + "|" + sub

	var rawKey []byte
	err = db.WithTx(ctx, func(tx *Tx) error {
		rec, getErr := tx.Get(complianceDEKsTable, dekDocID)
		if getErr == nil {
			if fmt.Sprint(rec["shredded"]) == "true" {
				return ErrSubjectCryptoShredded
			}
			decoded, decErr := base64.RawStdEncoding.DecodeString(fmt.Sprint(rec["key_b64"]))
			if decErr != nil || len(decoded) != 32 {
				return ErrSubjectCryptoShredded
			}
			rawKey = decoded
			return nil
		}
		rawKey = make([]byte, 32)
		if _, err := io.ReadFull(rand.Reader, rawKey); err != nil {
			return err
		}
		fp := sha256.Sum256(rawKey)
		_, upErr := tx.Upsert(complianceDEKsTable, Record{
			"id":              dekDocID,
			"tenant_id":       resolvedTenant,
			"subject_id":      sub,
			"key_b64":         base64.RawStdEncoding.EncodeToString(rawKey),
			"key_fingerprint": hex.EncodeToString(fp[:16]),
			"shredded":        "false",
		})
		return upErr
	})
	if err != nil {
		return err
	}

	block, err := aes.NewCipher(rawKey)
	if err != nil {
		return err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return err
	}
	aad := []byte(resolvedTenant + "|" + sub + "|" + rkey)
	ct := aead.Seal(nil, nonce, plaintext, aad)

	recDocID := resolvedTenant + "|" + sub + "|" + rkey
	return db.WithTx(ctx, func(tx *Tx) error {
		_, err := tx.Upsert(complianceRecordsTable, Record{
			"id":             recDocID,
			"tenant_id":      resolvedTenant,
			"subject_id":     sub,
			"record_key":     rkey,
			"nonce_b64":      base64.RawStdEncoding.EncodeToString(nonce),
			"ciphertext_b64": base64.RawStdEncoding.EncodeToString(ct),
		})
		return err
	})
}

// OpenSubjectRecord decrypts a subject-bound record from store.DB. If the subject's DEK has been
// crypto-shredded, it returns ErrSubjectCryptoShredded.
func (db *DB) OpenSubjectRecord(ctx context.Context, tenantID, subjectID, recordKey string) ([]byte, error) {
	if db == nil {
		return nil, ErrClosed
	}
	resolvedTenant, err := resolveComplianceTenant(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	sub := strings.TrimSpace(subjectID)
	rkey := strings.TrimSpace(recordKey)
	dekDocID := resolvedTenant + "|" + sub
	recDocID := resolvedTenant + "|" + sub + "|" + rkey

	var rawKey []byte
	var nonceB64, ctB64 string
	err = db.WithTx(ctx, func(tx *Tx) error {
		dekRec, getErr := tx.Get(complianceDEKsTable, dekDocID)
		if getErr != nil {
			return getErr
		}
		if fmt.Sprint(dekRec["shredded"]) == "true" || fmt.Sprint(dekRec["key_b64"]) == "" {
			return ErrSubjectCryptoShredded
		}
		decoded, decErr := base64.RawStdEncoding.DecodeString(fmt.Sprint(dekRec["key_b64"]))
		if decErr != nil || len(decoded) != 32 {
			return ErrSubjectCryptoShredded
		}
		rawKey = decoded

		dataRec, getErr := tx.Get(complianceRecordsTable, recDocID)
		if getErr != nil {
			return getErr
		}
		nonceB64 = fmt.Sprint(dataRec["nonce_b64"])
		ctB64 = fmt.Sprint(dataRec["ciphertext_b64"])
		return nil
	})
	if err != nil {
		return nil, err
	}

	block, err := aes.NewCipher(rawKey)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce, err := base64.RawStdEncoding.DecodeString(nonceB64)
	if err != nil {
		return nil, err
	}
	ct, err := base64.RawStdEncoding.DecodeString(ctB64)
	if err != nil {
		return nil, err
	}
	aad := []byte(resolvedTenant + "|" + sub + "|" + rkey)
	return aead.Open(nil, nonce, ct, aad)
}

// CryptoShredSubjectInStore permanently erases the subject's DEK in store.DB and logs a ComplianceErasureRecord.
func (db *DB) CryptoShredSubjectInStore(ctx context.Context, tenantID, subjectID, reason, actor string) (ComplianceErasureRecord, error) {
	if db == nil {
		return ComplianceErasureRecord{}, ErrClosed
	}
	resolvedTenant, err := resolveComplianceTenant(ctx, tenantID)
	if err != nil {
		return ComplianceErasureRecord{}, err
	}
	if err := db.EnsureComplianceTables(ctx); err != nil {
		return ComplianceErasureRecord{}, err
	}
	sub := strings.TrimSpace(subjectID)
	dekDocID := resolvedTenant + "|" + sub
	now := time.Now().UTC()

	var erasure ComplianceErasureRecord
	err = db.WithTx(ctx, func(tx *Tx) error {
		fp := "unprovisioned"
		if dekRec, getErr := tx.Get(complianceDEKsTable, dekDocID); getErr == nil {
			fp = fmt.Sprint(dekRec["key_fingerprint"])
		}
		_, err := tx.Upsert(complianceDEKsTable, Record{
			"id":              dekDocID,
			"tenant_id":       resolvedTenant,
			"subject_id":      sub,
			"key_b64":         "",
			"key_fingerprint": fp,
			"shredded":        "true",
		})
		if err != nil {
			return err
		}
		erasure = ComplianceErasureRecord{
			TenantID:       resolvedTenant,
			SubjectID:      sub,
			KeyFingerprint: fp,
			Reason:         strings.TrimSpace(reason),
			Actor:          strings.TrimSpace(actor),
			ShreddedAt:     now,
		}
		_, err = tx.Upsert(complianceErasuresTable, Record{
			"id":              dekDocID,
			"tenant_id":       resolvedTenant,
			"subject_id":      sub,
			"key_fingerprint": fp,
			"reason":          erasure.Reason,
			"actor":           erasure.Actor,
			"shredded_at":     now.Format(time.RFC3339Nano),
		})
		return err
	})
	return erasure, err
}
