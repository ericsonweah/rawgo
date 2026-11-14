package store

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
)

var (
	// ErrTenantRequired is returned when an operation on a `db:"...,rls"` model is executed
	// without an active tenant ID in context (or ForTenant) and without WithRLSBypass / WithoutRLS.
	ErrTenantRequired = errors.New("store: tenant context required for row-level security (rls) model")
	// ErrCrossTenantAccess is returned when a query, mutation, or cryptographic verification
	// attempts to access or modify a record belonging to a different tenant.
	ErrCrossTenantAccess = errors.New("store: cross-tenant row-level security (rls) access denied")
)

type rlsContextKey int

const (
	rlsTenantContextKey rlsContextKey = iota + 1
	rlsBypassContextKey
)

// WithTenant returns a derived context carrying the active multi-tenant identifier for Eloquent RLS enforcement.
func WithTenant(ctx context.Context, tenantID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, rlsTenantContextKey, strings.TrimSpace(tenantID))
}

// TenantFromContext extracts the active tenant ID from ctx, if present and non-empty.
func TenantFromContext(ctx context.Context) (string, bool) {
	if ctx == nil {
		return "", false
	}
	if v, ok := ctx.Value(rlsTenantContextKey).(string); ok {
		clean := strings.TrimSpace(v)
		if clean != "" {
			return clean, true
		}
	}
	return "", false
}

// CurrentTenantID returns the active tenant ID from ctx or "" if none is bound.
func CurrentTenantID(ctx context.Context) string {
	t, _ := TenantFromContext(ctx)
	return t
}

// WithRLSBypass returns a derived context that explicitly bypasses automatic Row-Level Security
// scoping for privileged administrative or background maintenance operations.
func WithRLSBypass(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, rlsBypassContextKey, true)
}

// IsRLSBypassed reports whether ctx has explicit Row-Level Security bypass enabled.
func IsRLSBypassed(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	b, _ := ctx.Value(rlsBypassContextKey).(bool)
	return b
}

// Context returns the context associated with tx (or context.Background() if nil).
func (tx *Tx) Context() context.Context {
	if tx == nil || tx.ctx == nil {
		return context.Background()
	}
	return tx.ctx
}

// ForTenant explicitly scopes this ModelQuery[T] to tenantID for Row-Level Security and per-tenant HKDF encryption.
func (mq *ModelQuery[T]) ForTenant(tenantID string) *ModelQuery[T] {
	mq = mq.cow()
	mq.tenantID = strings.TrimSpace(tenantID)
	return mq
}

// WithoutRLS explicitly disables Row-Level Security enforcement for this specific ModelQuery[T].
func (mq *ModelQuery[T]) WithoutRLS() *ModelQuery[T] {
	mq = mq.cow()
	mq.withoutRLS = true
	return mq
}

func (mq *ModelQuery[T]) resolveRLSTenant(ctx context.Context) (tenantID string, rlsCol string, enforced bool, err error) {
	if mq == nil || mq.meta == nil || mq.meta.RLSField == nil {
		return "", "", false, nil
	}
	rlsCol = mq.meta.RLSField.Column
	qTenant := strings.TrimSpace(mq.tenantID)
	ctxTenant, hasCtx := TenantFromContext(ctx)
	if !hasCtx && mq.tx != nil && mq.tx.ctx != nil {
		ctxTenant, hasCtx = TenantFromContext(mq.tx.ctx)
	}

	if mq.withoutRLS || IsRLSBypassed(ctx) || (mq.tx != nil && IsRLSBypassed(mq.tx.ctx)) {
		if qTenant != "" {
			return qTenant, rlsCol, false, nil
		}
		return ctxTenant, rlsCol, false, nil
	}

	if qTenant != "" && hasCtx && ctxTenant != "" && qTenant != ctxTenant {
		return "", rlsCol, true, fmt.Errorf("%w: query tenant %q conflicts with context tenant %q on %s", ErrCrossTenantAccess, qTenant, ctxTenant, mq.table)
	}
	resolved := qTenant
	if resolved == "" {
		resolved = ctxTenant
	}
	if resolved == "" {
		return "", rlsCol, true, fmt.Errorf("%w: table %s requires tenant (%s)", ErrTenantRequired, mq.table, rlsCol)
	}
	for _, eq := range mq.eqFilters {
		if eq.column == rlsCol && eq.blindCol == "" && eq.value != resolved {
			return "", rlsCol, true, fmt.Errorf("%w: filter %s=%q conflicts with active tenant %q on %s", ErrCrossTenantAccess, rlsCol, eq.value, resolved, mq.table)
		}
	}
	return resolved, rlsCol, true, nil
}

func (mq *ModelQuery[T]) resolveAndBindModelTenant(ctx context.Context, rv reflect.Value) (string, error) {
	if mq == nil || mq.meta == nil || mq.meta.RLSField == nil {
		return "", nil
	}
	tenantID, rlsCol, enforced, err := mq.resolveRLSTenant(ctx)
	if err != nil {
		return "", err
	}
	for rv.Kind() == reflect.Pointer {
		rv = rv.Elem()
	}
	fv := rv.FieldByIndex(mq.meta.RLSField.Index)
	structTenant := strings.TrimSpace(fmt.Sprint(fv.Interface()))
	if fv.Kind() == reflect.Pointer && fv.IsNil() {
		structTenant = ""
	}
	if enforced {
		if structTenant != "" && structTenant != tenantID {
			return "", fmt.Errorf("%w: model %s.%s=%q conflicts with active tenant %q", ErrCrossTenantAccess, mq.table, rlsCol, structTenant, tenantID)
		}
		if structTenant == "" {
			assignReflectedValue(fv, tenantID)
			structTenant = tenantID
		}
		return structTenant, nil
	}
	if structTenant == "" && tenantID != "" {
		assignReflectedValue(fv, tenantID)
		structTenant = tenantID
	}
	if structTenant == "" {
		return "", fmt.Errorf("%w: model %s.%s is required", ErrTenantRequired, mq.table, rlsCol)
	}
	return structTenant, nil
}

func extractStructRLSTenant(val reflect.Value, meta *modelMeta) string {
	if meta == nil || meta.RLSField == nil || !val.IsValid() {
		return ""
	}
	for val.Kind() == reflect.Pointer {
		if val.IsNil() {
			return ""
		}
		val = val.Elem()
	}
	if val.Kind() != reflect.Struct {
		return ""
	}
	fv := val.FieldByIndex(meta.RLSField.Index)
	if fv.Kind() == reflect.Pointer && fv.IsNil() {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(fv.Interface()))
}

func tenantColumnAAD(tenantID, tableName, colName string) []byte {
	cleanTenant := strings.TrimSpace(tenantID)
	if cleanTenant == "" {
		return columnAAD(tableName, colName)
	}
	return []byte("tenant:" + cleanTenant + "|" + tableName + "." + colName)
}

// TenantKeyRing returns the HKDF-derived per-tenant StoreKeyRing for tenantID on db.
func (db *DB) TenantKeyRing(tenantID string) *StoreKeyRing {
	return db.KeyRing().TenantKeyRing(tenantID)
}

// RotateTenantEncryptionKey rotates the active encryption and blind-index key specifically for tenantID
// without modifying other tenants' keys.
func (db *DB) RotateTenantEncryptionKey(tenantID, newKeyID string, newKey []byte, alg ...string) error {
	if db == nil {
		return ErrClosed
	}
	provider := db.activeCipherProvider()
	if tp, ok := provider.(TenantFieldCipherProvider); ok {
		if _, isStoreRing := provider.(*StoreKeyRing); !isStoreRing {
			_ = db.KeyRing().RotateTenantKey(tenantID, newKeyID, newKey, alg...)
		}
		return tp.RotateTenantKey(tenantID, newKeyID, newKey, alg...)
	}
	return db.KeyRing().RotateTenantKey(tenantID, newKeyID, newKey, alg...)
}

// RotateTenantModelEncryption re-encrypts all encrypted columns and recomputes all blind_index columns
// belonging to tenantID on model T using tenantID's active primary key and algorithm.
func RotateTenantModelEncryption[T any](ctx context.Context, db *DB, tenantID string) (KeyRotationReport, error) {
	if db == nil {
		return KeyRotationReport{}, ErrClosed
	}
	cleanTenant := strings.TrimSpace(tenantID)
	if cleanTenant == "" {
		return KeyRotationReport{}, ErrTenantRequired
	}
	var zero T
	meta, err := inspectModelType(reflect.TypeOf(zero))
	if err != nil || meta == nil {
		return KeyRotationReport{}, ErrSchemaViolation
	}
	return db.rotateTableWithMeta(ctx, meta.TableName, meta, cleanTenant)
}

// RotateTenantTableEncryption re-encrypts all encrypted columns and recomputes all blind_index columns
// belonging to tenantID on tableName using tenantID's active primary key and algorithm.
func (db *DB) RotateTenantTableEncryption(ctx context.Context, tenantID, tableName string) (KeyRotationReport, error) {
	if db == nil {
		return KeyRotationReport{}, ErrClosed
	}
	cleanTenant := strings.TrimSpace(tenantID)
	if cleanTenant == "" {
		return KeyRotationReport{}, ErrTenantRequired
	}
	cleanTable := strings.TrimSpace(tableName)
	meta := lookupTableMeta(cleanTable)
	if meta == nil {
		return KeyRotationReport{}, fmt.Errorf("%w: no registered model metadata for table %q", ErrSchemaViolation, cleanTable)
	}
	return db.rotateTableWithMeta(ctx, cleanTable, meta, cleanTenant)
}

func (db *DB) encryptFieldValueForTenantErr(tenantID, plaintext, tableName, colName, cipherAlg string) (string, error) {
	cleanTenant := strings.TrimSpace(tenantID)
	if cleanTenant == "" {
		return db.encryptFieldValue(plaintext, tableName, colName, cipherAlg), nil
	}
	if plaintext == "" || strings.HasPrefix(plaintext, encryptedValuePrefix) || strings.HasPrefix(plaintext, "enc:v2:") {
		return plaintext, nil
	}
	aad := tenantColumnAAD(cleanTenant, tableName, colName)
	provider := db.activeCipherProvider()
	if tp, ok := provider.(TenantFieldCipherProvider); ok {
		return tp.EncryptFieldForTenant(cleanTenant, cipherAlg, []byte(plaintext), aad)
	}
	return db.KeyRing().EncryptFieldForTenant(cleanTenant, cipherAlg, []byte(plaintext), aad)
}

func (db *DB) encryptFieldValueForTenant(tenantID, plaintext, tableName, colName, cipherAlg string) string {
	env, err := db.encryptFieldValueForTenantErr(tenantID, plaintext, tableName, colName, cipherAlg)
	if err != nil {
		return plaintext
	}
	return env
}

func (db *DB) decryptFieldValueForTenantErr(tenantID, ciphertext, tableName, colName string) (string, error) {
	cleanTenant := strings.TrimSpace(tenantID)
	if cleanTenant == "" {
		return db.decryptFieldValue(ciphertext, tableName, colName), nil
	}
	if !strings.HasPrefix(ciphertext, encryptedValuePrefix) && !strings.HasPrefix(ciphertext, "enc:v2:") {
		return ciphertext, nil
	}
	aad := tenantColumnAAD(cleanTenant, tableName, colName)
	provider := db.activeCipherProvider()
	if tp, ok := provider.(TenantFieldCipherProvider); ok {
		plain, _, _, err := tp.DecryptFieldForTenant(cleanTenant, ciphertext, aad)
		if err != nil {
			return "", err
		}
		return string(plain), nil
	}
	plain, _, _, err := db.KeyRing().DecryptFieldForTenant(cleanTenant, ciphertext, aad)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

func (db *DB) decryptFieldValueForTenant(tenantID, ciphertext, tableName, colName string) string {
	plain, err := db.decryptFieldValueForTenantErr(tenantID, ciphertext, tableName, colName)
	if err != nil {
		return ""
	}
	return plain
}

func (db *DB) needsFieldRotationForTenant(tenantID, ciphertext, targetAlg string) bool {
	cleanTenant := strings.TrimSpace(tenantID)
	provider := db.activeCipherProvider()
	if cleanTenant == "" {
		return provider.NeedsFieldRotation(ciphertext, targetAlg)
	}
	if tp, ok := provider.(TenantFieldCipherProvider); ok {
		return tp.NeedsFieldRotationForTenant(cleanTenant, ciphertext, targetAlg)
	}
	return db.KeyRing().NeedsFieldRotationForTenant(cleanTenant, ciphertext, targetAlg)
}

// ComputeBlindIndexForTenant computes the active primary-key blind index token isolated to tenantID's HKDF subkey.
func (db *DB) ComputeBlindIndexForTenant(tenantID, tableName, blindCol, plaintext string) string {
	if plaintext == "" {
		return ""
	}
	cleanTenant := strings.TrimSpace(tenantID)
	if cleanTenant == "" {
		return db.ComputeBlindIndex(tableName, blindCol, plaintext)
	}
	scope := blindIndexScopeName(tableName, blindCol)
	provider := db.activeCipherProvider()
	if tp, ok := provider.(TenantFieldCipherProvider); ok {
		return tp.ComputeTenantBlindIndex(cleanTenant, scope, plaintext)
	}
	return db.KeyRing().ComputeTenantBlindIndex(cleanTenant, scope, plaintext)
}

// ComputeBlindIndexCandidatesForTenant returns all candidate blind index tokens across active and historical keys for tenantID.
func (db *DB) ComputeBlindIndexCandidatesForTenant(tenantID, tableName, blindCol, plaintext string) []string {
	if plaintext == "" {
		return nil
	}
	cleanTenant := strings.TrimSpace(tenantID)
	if cleanTenant == "" {
		return db.ComputeBlindIndexCandidates(tableName, blindCol, plaintext)
	}
	scope := blindIndexScopeName(tableName, blindCol)
	provider := db.activeCipherProvider()
	if tp, ok := provider.(TenantFieldCipherProvider); ok {
		return tp.ComputeTenantBlindIndexCandidates(cleanTenant, scope, plaintext)
	}
	return db.KeyRing().ComputeTenantBlindIndexCandidates(cleanTenant, scope, plaintext)
}

func verifyRecordTenantCryptography(rec Record, expectedTenantID string, meta *modelMeta, db *DB) error {
	if meta == nil || meta.RLSField == nil || rec == nil {
		return nil
	}
	rlsCol := meta.RLSField.Column
	rowTenant := strings.TrimSpace(rec.String(rlsCol))
	cleanExpected := strings.TrimSpace(expectedTenantID)
	if cleanExpected != "" && rowTenant != cleanExpected {
		return fmt.Errorf("%w: record %s [%s] tenant %q does not match expected tenant %q", ErrCrossTenantAccess, meta.TableName, rec.String("id"), rowTenant, cleanExpected)
	}
	if rowTenant == "" {
		return fmt.Errorf("%w: record %s [%s] is missing required tenant column %s", ErrTenantRequired, meta.TableName, rec.String("id"), rlsCol)
	}
	verifyTenant := cleanExpected
	if verifyTenant == "" {
		verifyTenant = rowTenant
	}
	for _, fm := range meta.Fields {
		if !fm.Encrypted && fm.Cast != "encrypted" && fm.Cast != "encrypted_json" {
			continue
		}
		rawVal := strings.TrimSpace(rec.String(fm.Column))
		if rawVal == "" {
			continue
		}
		if strings.HasPrefix(rawVal, encryptedValuePrefix) || strings.HasPrefix(rawVal, "enc:v2:") {
			if _, err := db.decryptFieldValueForTenantErr(verifyTenant, rawVal, meta.TableName, fm.Column); err != nil {
				return fmt.Errorf("%w: %w: cryptographic tenant isolation verification failed on %s.%s for tenant %q", ErrCrossTenantAccess, ErrCiphertextTampered, meta.TableName, fm.Column, verifyTenant)
			}
		}
	}
	return nil
}

func applyRLSTargetFilter(tx *Tx, qb *QueryBuilder, targetMeta *modelMeta, parentMeta *modelMeta, parentRecs ...Record) {
	if qb == nil || targetMeta == nil || targetMeta.RLSField == nil {
		return
	}
	if tx != nil && IsRLSBypassed(tx.ctx) {
		return
	}
	prev := qb.mutateInPlace
	qb.mutateInPlace = true
	defer func() { qb.mutateInPlace = prev }()
	rlsCol := targetMeta.RLSField.Column
	if tx != nil {
		if tID, ok := TenantFromContext(tx.ctx); ok && tID != "" {
			qb.WhereEq(rlsCol, tID)
			return
		}
	}
	if parentMeta != nil && parentMeta.RLSField != nil && len(parentRecs) > 0 {
		parentCol := parentMeta.RLSField.Column
		tenants := make(map[string]bool, len(parentRecs))
		var single string
		for _, pr := range parentRecs {
			if t := strings.TrimSpace(pr.String(parentCol)); t != "" {
				tenants[t] = true
				single = t
			}
		}
		if len(tenants) == 1 {
			qb.WhereEq(rlsCol, single)
		} else if len(tenants) > 1 {
			qb.Where(func(r Record) bool {
				return tenants[strings.TrimSpace(r.String(rlsCol))]
			})
		}
	}
}

// ModelTenantID extracts the Row-Level Security tenant identifier from struct model T
// if T declares a `db:"...,rls"` field, or returns "" otherwise.
func ModelTenantID[T any](model T) string {
	meta, err := inspectModelType(reflect.TypeOf(model))
	if err != nil || meta == nil || meta.RLSField == nil {
		return ""
	}
	return extractStructRLSTenant(reflect.ValueOf(model), meta)
}

// RLSTableColumn returns the Row-Level Security column name (e.g. "tenant_id") for a registered
// Eloquent table, or "" if the table does not enforce declarative RLS.
func RLSTableColumn(tableName string) string {
	meta := lookupTableMeta(strings.TrimSpace(tableName))
	if meta == nil || meta.RLSField == nil {
		return ""
	}
	return meta.RLSField.Column
}

// IsRLSTable reports whether the registered Eloquent model for tableName declares a `db:"...,rls"` column.
func IsRLSTable(tableName string) bool {
	return RLSTableColumn(tableName) != ""
}

