package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
)

const (
	// ReBACTuplesTable is the durable system table storing Zanzibar-style relationship tuples.
	ReBACTuplesTable = "_rawgo_rebac_tuples"
	// ReBACSchemasTable is the durable system table storing Zanzibar relation/rewrite schemas per resource type.
	ReBACSchemasTable = "_rawgo_rebac_schemas"
)

var (
	// ErrUnauthorized is returned when a subject is not authorized to perform the requested action on a record.
	ErrUnauthorized = errors.New("store: subject is not authorized for requested action on resource")
	// ErrInvalidReBACTuple is returned when a relationship tuple or tuple string is malformed.
	ErrInvalidReBACTuple = errors.New("store: invalid rebac relationship tuple")
)

// ReBACResourceNamer can be implemented by an Eloquent model struct to customize its ReBAC resource type name.
type ReBACResourceNamer interface {
	ReBACResourceType() string
}

type rebacContextKey int

const (
	rebacSubjectContextKey rebacContextKey = iota + 1
	rebacAuthorizerContextKey
)

// WithSubject returns a derived context carrying the authenticated subject identifier
// (e.g. "usr_alice" or "user:usr_alice") for Eloquent WhereAuthorized query scopes.
func WithSubject(ctx context.Context, subjectID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, rebacSubjectContextKey, strings.TrimSpace(subjectID))
}

// SubjectFromContext extracts the subject identifier bound via WithSubject.
func SubjectFromContext(ctx context.Context) (string, bool) {
	if ctx == nil {
		return "", false
	}
	if v, ok := ctx.Value(rebacSubjectContextKey).(string); ok {
		clean := strings.TrimSpace(v)
		if clean != "" {
			return clean, true
		}
	}
	return "", false
}

// CurrentSubjectID returns the subject identifier from ctx, or "" if none is bound.
func CurrentSubjectID(ctx context.Context) string {
	s, _ := SubjectFromContext(ctx)
	return s
}

// QueryAuthorizer evaluates resource-level authorization for Eloquent WhereAuthorized scopes.
type QueryAuthorizer interface {
	// LookupAuthorizedIDs returns the set of authorized resource IDs for (tenantID, subjectID, resourceType, action),
	// or handled=false if record-by-record CheckRecordAccess should be used.
	LookupAuthorizedIDs(ctx context.Context, tenantID, subjectID, resourceType, action string, candidateIDs []string) (authorizedIDs map[string]bool, handled bool, err error)
	// CheckRecordAccess evaluates whether subjectID in tenantID is authorized to perform action on (resourceType, resourceID, rec).
	CheckRecordAccess(ctx context.Context, tenantID, subjectID, resourceType, resourceID, action string, rec Record) (bool, error)
}

// WithQueryAuthorizer returns a derived context carrying a custom QueryAuthorizer override.
func WithQueryAuthorizer(ctx context.Context, auth QueryAuthorizer) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, rebacAuthorizerContextKey, auth)
}

// QueryAuthorizerFromContext extracts a QueryAuthorizer from ctx if present.
func QueryAuthorizerFromContext(ctx context.Context) (QueryAuthorizer, bool) {
	if ctx == nil {
		return nil, false
	}
	auth, ok := ctx.Value(rebacAuthorizerContextKey).(QueryAuthorizer)
	return auth, ok && auth != nil
}

// SetQueryAuthorizer configures the QueryAuthorizer used by WhereAuthorized on db.
func (db *DB) SetQueryAuthorizer(auth QueryAuthorizer) {
	if db == nil {
		return
	}
	db.eloquentMu.Lock()
	db.queryAuthorizer = auth
	db.eloquentMu.Unlock()
}

// QueryAuthorizer returns the configured QueryAuthorizer on db, if any.
func (db *DB) QueryAuthorizer() QueryAuthorizer {
	if db == nil {
		return nil
	}
	db.eloquentMu.RLock()
	defer db.eloquentMu.RUnlock()
	return db.queryAuthorizer
}

// SetReBACTupleHook registers a callback invoked whenever a ReBAC tuple is written or deleted in db.
func (db *DB) SetReBACTupleHook(fn func(ctx context.Context, op string, tuple ReBACTupleRecord)) {
	if db == nil {
		return
	}
	db.eloquentMu.Lock()
	db.rebacTupleHook = fn
	db.eloquentMu.Unlock()
}

// SetReBACSchemaHook registers a callback invoked whenever a ReBAC schema is saved in db.
func (db *DB) SetReBACSchemaHook(fn func(ctx context.Context, schema ReBACSchemaRecord)) {
	if db == nil {
		return
	}
	db.eloquentMu.Lock()
	db.rebacSchemaHook = fn
	db.eloquentMu.Unlock()
}

// ReBACTupleRecord represents a durable Zanzibar relationship tuple stored in _rawgo_rebac_tuples.
type ReBACTupleRecord struct {
	ID              string    `json:"id" db:"id,primary"`
	TenantID        string    `json:"tenant_id" db:"tenant_id,rls,index"`
	ResourceType    string    `json:"resource_type" db:"resource_type,required,index"`
	ResourceID      string    `json:"resource_id" db:"resource_id,required,index"`
	Relation        string    `json:"relation" db:"relation,required,index"`
	SubjectType     string    `json:"subject_type" db:"subject_type,required,index"`
	SubjectID       string    `json:"subject_id" db:"subject_id,required,index"`
	SubjectRelation string    `json:"subject_relation,omitempty" db:"subject_relation,index"`
	Condition       string    `json:"condition,omitempty" db:"condition"`
	TupleString     string    `json:"tuple_string" db:"tuple_string,index"`
	CreatedAt       time.Time `json:"created_at" db:"created_at,auto_now_add"`
}

// TableName returns the canonical table name for ReBACTupleRecord.
func (ReBACTupleRecord) TableName() string {
	return ReBACTuplesTable
}

// FormatTupleString returns the canonical Zanzibar notation:
// "resourceType:resourceID#relation@subjectType:subjectID[#subjectRelation]".
func (t ReBACTupleRecord) FormatTupleString() string {
	base := strings.TrimSpace(t.ResourceType) + ":" + strings.TrimSpace(t.ResourceID) +
		"#" + strings.TrimSpace(t.Relation) +
		"@" + strings.TrimSpace(t.SubjectType) + ":" + strings.TrimSpace(t.SubjectID)
	if sr := strings.TrimSpace(t.SubjectRelation); sr != "" {
		return base + "#" + sr
	}
	return base
}

// DeterministicID computes the canonical primary key for a ReBACTupleRecord within its tenant.
func (t ReBACTupleRecord) DeterministicID() string {
	tid := strings.TrimSpace(t.TenantID)
	if tid == "" {
		tid = "default"
	}
	return tid + "|" + t.FormatTupleString()
}

// ParseReBACTupleString parses a canonical Zanzibar tuple string such as:
//   - "doc:spec#viewer@user:alice"
//   - "folder:eng#viewer@group:platform#member"
//   - "doc:spec#parent@folder:eng"
func ParseReBACTupleString(tenantID, tupleStr string) (ReBACTupleRecord, error) {
	raw := strings.TrimSpace(tupleStr)
	hashIdx := strings.IndexByte(raw, '#')
	atIdx := strings.IndexByte(raw, '@')
	if hashIdx <= 0 || atIdx <= hashIdx+1 || atIdx >= len(raw)-1 {
		return ReBACTupleRecord{}, fmt.Errorf("%w: %q", ErrInvalidReBACTuple, tupleStr)
	}
	objPart := strings.TrimSpace(raw[:hashIdx])
	relPart := strings.TrimSpace(raw[hashIdx+1 : atIdx])
	subjPart := strings.TrimSpace(raw[atIdx+1:])

	resType, resID, ok := strings.Cut(objPart, ":")
	if !ok || strings.TrimSpace(resType) == "" || strings.TrimSpace(resID) == "" {
		return ReBACTupleRecord{}, fmt.Errorf("%w: invalid object %q", ErrInvalidReBACTuple, objPart)
	}

	var subjRel string
	if mainSubj, sr, hasSR := strings.Cut(subjPart, "#"); hasSR {
		subjPart = strings.TrimSpace(mainSubj)
		subjRel = strings.TrimSpace(sr)
		if subjRel == "" {
			return ReBACTupleRecord{}, fmt.Errorf("%w: empty subject relation in %q", ErrInvalidReBACTuple, tupleStr)
		}
	}

	subjType, subjID, ok := strings.Cut(subjPart, ":")
	if !ok || strings.TrimSpace(subjType) == "" || strings.TrimSpace(subjID) == "" {
		return ReBACTupleRecord{}, fmt.Errorf("%w: invalid subject %q", ErrInvalidReBACTuple, subjPart)
	}

	tid := strings.TrimSpace(tenantID)
	if tid == "" {
		tid = "default"
	}
	rec := ReBACTupleRecord{
		TenantID:        tid,
		ResourceType:    strings.TrimSpace(resType),
		ResourceID:      strings.TrimSpace(resID),
		Relation:        strings.TrimSpace(relPart),
		SubjectType:     strings.TrimSpace(subjType),
		SubjectID:       strings.TrimSpace(subjID),
		SubjectRelation: subjRel,
	}
	rec.TupleString = rec.FormatTupleString()
	rec.ID = rec.DeterministicID()
	return rec, nil
}

// ReBACTupleFilter specifies filter criteria for listing durable ReBAC tuples.
type ReBACTupleFilter struct {
	TenantID        string `json:"tenant_id,omitempty"`
	ResourceType    string `json:"resource_type,omitempty"`
	ResourceID      string `json:"resource_id,omitempty"`
	Relation        string `json:"relation,omitempty"`
	SubjectType     string `json:"subject_type,omitempty"`
	SubjectID       string `json:"subject_id,omitempty"`
	SubjectRelation string `json:"subject_relation,omitempty"`
}

// ReBACRewriteRule represents a serialized Zanzibar userset rewrite rule stored in _rawgo_rebac_schemas.
type ReBACRewriteRule struct {
	Op                      string             `json:"op"`
	Relation                string             `json:"relation,omitempty"`
	TuplesetRelation        string             `json:"tupleset_relation,omitempty"`
	ComputedUsersetRelation string             `json:"computed_userset_relation,omitempty"`
	Children                []ReBACRewriteRule `json:"children,omitempty"`
	Base                    *ReBACRewriteRule  `json:"base,omitempty"`
	Subtract                *ReBACRewriteRule  `json:"subtract,omitempty"`
}

// ReBACSchemaRecord represents a durable Zanzibar resource schema stored in _rawgo_rebac_schemas.
type ReBACSchemaRecord struct {
	ID                  string                      `json:"id" db:"id,primary"`
	TenantID            string                      `json:"tenant_id" db:"tenant_id,rls,index"`
	ResourceType        string                      `json:"resource_type" db:"resource_type,required,index"`
	Relations           map[string]ReBACRewriteRule `json:"relations,omitempty" db:"relations,cast=json"`
	ComputedPermissions map[string]ReBACRewriteRule `json:"computed_permissions,omitempty" db:"computed_permissions,cast=json"`
	RelationPermissions map[string][]string         `json:"relation_permissions,omitempty" db:"relation_permissions,cast=json"`
	ParentRelations     []string                    `json:"parent_relations,omitempty" db:"parent_relations,cast=json"`
	UpdatedAt           time.Time                   `json:"updated_at" db:"updated_at,auto_now"`
}

// TableName returns the canonical table name for ReBACSchemaRecord.
func (ReBACSchemaRecord) TableName() string {
	return ReBACSchemasTable
}

// EnsureReBACTables idempotently creates the _rawgo_rebac_tuples and _rawgo_rebac_schemas tables.
func (db *DB) EnsureReBACTables(ctx context.Context) error {
	if db == nil {
		return ErrSchemaViolation
	}
	if err := AutoMigrate[ReBACTupleRecord](ctx, db); err != nil {
		return err
	}
	return AutoMigrate[ReBACSchemaRecord](ctx, db)
}

func resolveReBACTenantOperation(ctx context.Context, explicitTenant string) (string, error) {
	exp := strings.TrimSpace(explicitTenant)
	ctxTenant := CurrentTenantID(ctx)
	bypassed := IsRLSBypassed(ctx)
	if !bypassed && ctxTenant != "" && exp != "" && exp != ctxTenant {
		return "", fmt.Errorf("%w: rebac operation tenant %q conflicts with active context tenant %q", ErrCrossTenantAccess, exp, ctxTenant)
	}
	if exp != "" {
		return exp, nil
	}
	if ctxTenant != "" {
		return ctxTenant, nil
	}
	return "default", nil
}

// WriteReBACTuple persists a Zanzibar relationship tuple into _rawgo_rebac_tuples with Multi-Tenant RLS enforcement.
func (db *DB) WriteReBACTuple(ctx context.Context, tuple ReBACTupleRecord) (ReBACTupleRecord, error) {
	if db == nil {
		return ReBACTupleRecord{}, ErrSchemaViolation
	}
	tenantID, err := resolveReBACTenantOperation(ctx, tuple.TenantID)
	if err != nil {
		return ReBACTupleRecord{}, err
	}
	tuple.TenantID = tenantID
	tuple.ResourceType = strings.TrimSpace(tuple.ResourceType)
	tuple.ResourceID = strings.TrimSpace(tuple.ResourceID)
	tuple.Relation = strings.TrimSpace(tuple.Relation)
	tuple.SubjectType = strings.TrimSpace(tuple.SubjectType)
	tuple.SubjectID = strings.TrimSpace(tuple.SubjectID)
	tuple.SubjectRelation = strings.TrimSpace(tuple.SubjectRelation)
	tuple.Condition = strings.TrimSpace(tuple.Condition)
	if tuple.ResourceType == "" || tuple.ResourceID == "" || tuple.Relation == "" || tuple.SubjectType == "" || tuple.SubjectID == "" {
		return ReBACTupleRecord{}, ErrInvalidReBACTuple
	}
	tuple.TupleString = tuple.FormatTupleString()
	tuple.ID = tuple.DeterministicID()
	if tuple.CreatedAt.IsZero() {
		tuple.CreatedAt = time.Now().UTC()
	}

	if err := db.EnsureReBACTables(ctx); err != nil {
		return ReBACTupleRecord{}, err
	}
	writeCtx := WithTenant(ctx, tenantID)
	if err := Model[ReBACTupleRecord](db).ForTenant(tenantID).Save(writeCtx, &tuple); err != nil {
		return ReBACTupleRecord{}, err
	}

	db.eloquentMu.RLock()
	hook := db.rebacTupleHook
	db.eloquentMu.RUnlock()
	if hook != nil {
		hook(writeCtx, "write", tuple)
	}
	return tuple, nil
}

// WriteReBACTupleString parses a Zanzibar tuple string and persists it into _rawgo_rebac_tuples with Multi-Tenant RLS.
func (db *DB) WriteReBACTupleString(ctx context.Context, tupleStr string, tenantID ...string) (ReBACTupleRecord, error) {
	explicitTenant := ""
	if len(tenantID) > 0 {
		explicitTenant = tenantID[0]
	}
	resolvedTenant, err := resolveReBACTenantOperation(ctx, explicitTenant)
	if err != nil {
		return ReBACTupleRecord{}, err
	}
	tuple, err := ParseReBACTupleString(resolvedTenant, tupleStr)
	if err != nil {
		return ReBACTupleRecord{}, err
	}
	return db.WriteReBACTuple(ctx, tuple)
}

// DeleteReBACTuple removes a relationship tuple from _rawgo_rebac_tuples with Multi-Tenant RLS enforcement.
func (db *DB) DeleteReBACTuple(ctx context.Context, tuple ReBACTupleRecord) error {
	if db == nil {
		return ErrSchemaViolation
	}
	tenantID, err := resolveReBACTenantOperation(ctx, tuple.TenantID)
	if err != nil {
		return err
	}
	tuple.TenantID = tenantID
	tuple.ResourceType = strings.TrimSpace(tuple.ResourceType)
	tuple.ResourceID = strings.TrimSpace(tuple.ResourceID)
	tuple.Relation = strings.TrimSpace(tuple.Relation)
	tuple.SubjectType = strings.TrimSpace(tuple.SubjectType)
	tuple.SubjectID = strings.TrimSpace(tuple.SubjectID)
	tuple.SubjectRelation = strings.TrimSpace(tuple.SubjectRelation)
	tuple.TupleString = tuple.FormatTupleString()
	id := tuple.DeterministicID()
	tuple.ID = id

	if err := db.EnsureReBACTables(ctx); err != nil {
		return err
	}
	delCtx := WithTenant(ctx, tenantID)
	if err := Model[ReBACTupleRecord](db).ForTenant(tenantID).Delete(delCtx, id); err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}

	db.eloquentMu.RLock()
	hook := db.rebacTupleHook
	db.eloquentMu.RUnlock()
	if hook != nil {
		hook(delCtx, "delete", tuple)
	}
	return nil
}

// DeleteReBACTupleString parses a Zanzibar tuple string and deletes it from _rawgo_rebac_tuples with Multi-Tenant RLS.
func (db *DB) DeleteReBACTupleString(ctx context.Context, tupleStr string, tenantID ...string) error {
	explicitTenant := ""
	if len(tenantID) > 0 {
		explicitTenant = tenantID[0]
	}
	resolvedTenant, err := resolveReBACTenantOperation(ctx, explicitTenant)
	if err != nil {
		return err
	}
	tuple, err := ParseReBACTupleString(resolvedTenant, tupleStr)
	if err != nil {
		return err
	}
	return db.DeleteReBACTuple(ctx, tuple)
}

// ListReBACTuples queries durable relationship tuples in _rawgo_rebac_tuples with Multi-Tenant RLS enforcement.
func (db *DB) ListReBACTuples(ctx context.Context, filter ReBACTupleFilter) ([]ReBACTupleRecord, error) {
	if db == nil {
		return nil, ErrSchemaViolation
	}
	bypassed := IsRLSBypassed(ctx)
	var q *ModelQuery[ReBACTupleRecord]
	if bypassed && strings.TrimSpace(filter.TenantID) == "" {
		q = Model[ReBACTupleRecord](db).WithoutRLS()
	} else {
		tenantID, err := resolveReBACTenantOperation(ctx, filter.TenantID)
		if err != nil {
			return nil, err
		}
		ctx = WithTenant(ctx, tenantID)
		q = Model[ReBACTupleRecord](db).ForTenant(tenantID)
	}
	if rt := strings.TrimSpace(filter.ResourceType); rt != "" {
		q = q.WhereEq("resource_type", rt)
	}
	if rid := strings.TrimSpace(filter.ResourceID); rid != "" {
		q = q.WhereEq("resource_id", rid)
	}
	if rel := strings.TrimSpace(filter.Relation); rel != "" {
		q = q.WhereEq("relation", rel)
	}
	if st := strings.TrimSpace(filter.SubjectType); st != "" {
		q = q.WhereEq("subject_type", st)
	}
	if sid := strings.TrimSpace(filter.SubjectID); sid != "" {
		q = q.WhereEq("subject_id", sid)
	}
	if sr := strings.TrimSpace(filter.SubjectRelation); sr != "" {
		q = q.WhereEq("subject_relation", sr)
	}
	items, err := q.OrderBy("tuple_string", false).Get(ctx)
	if err != nil {
		if errors.Is(err, ErrTableNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return items, nil
}

// SaveReBACSchema persists a Zanzibar relation/rewrite schema for a resource type in _rawgo_rebac_schemas.
func (db *DB) SaveReBACSchema(ctx context.Context, schema ReBACSchemaRecord) (ReBACSchemaRecord, error) {
	if db == nil {
		return ReBACSchemaRecord{}, ErrSchemaViolation
	}
	tenantID, err := resolveReBACTenantOperation(ctx, schema.TenantID)
	if err != nil {
		return ReBACSchemaRecord{}, err
	}
	resType := strings.TrimSpace(schema.ResourceType)
	if resType == "" {
		return ReBACSchemaRecord{}, ErrSchemaViolation
	}
	schema.TenantID = tenantID
	schema.ResourceType = resType
	schema.ID = tenantID + "|" + resType
	schema.UpdatedAt = time.Now().UTC()

	if err := db.EnsureReBACTables(ctx); err != nil {
		return ReBACSchemaRecord{}, err
	}
	saveCtx := WithTenant(ctx, tenantID)
	if err := Model[ReBACSchemaRecord](db).ForTenant(tenantID).Save(saveCtx, &schema); err != nil {
		return ReBACSchemaRecord{}, err
	}

	db.eloquentMu.RLock()
	hook := db.rebacSchemaHook
	db.eloquentMu.RUnlock()
	if hook != nil {
		hook(saveCtx, schema)
	}
	return schema, nil
}

// ListReBACSchemas returns all persisted ReBAC resource schemas for the active tenant (or all tenants if RLS bypassed).
func (db *DB) ListReBACSchemas(ctx context.Context, tenantID ...string) ([]ReBACSchemaRecord, error) {
	if db == nil {
		return nil, ErrSchemaViolation
	}
	explicitTenant := ""
	if len(tenantID) > 0 {
		explicitTenant = tenantID[0]
	}
	if IsRLSBypassed(ctx) && strings.TrimSpace(explicitTenant) == "" {
		items, err := Model[ReBACSchemaRecord](db).WithoutRLS().OrderBy("id", false).Get(ctx)
		if errors.Is(err, ErrTableNotFound) {
			return nil, nil
		}
		return items, err
	}
	resolvedTenant, err := resolveReBACTenantOperation(ctx, explicitTenant)
	if err != nil {
		return nil, err
	}
	readCtx := WithTenant(ctx, resolvedTenant)
	items, err := Model[ReBACSchemaRecord](db).ForTenant(resolvedTenant).OrderBy("id", false).Get(readCtx)
	if errors.Is(err, ErrTableNotFound) {
		return nil, nil
	}
	return items, err
}

// ============================================================================
// Declarative Policy-Enforced Eloquent Scopes: WhereAuthorized & WhereAuthorizedFor
// ============================================================================

// AuthorizedScope returns a reusable ModelScope[T] that restricts query results to records
// the subject in ctx is authorized to access with action.
func AuthorizedScope[T any](ctx context.Context, action string) ModelScope[T] {
	return func(q *ModelQuery[T]) *ModelQuery[T] {
		return q.WhereAuthorized(ctx, action)
	}
}

// WhereAuthorized restricts the ModelQuery[T] to records that the subject in ctx
// (bound via store.WithSubject or MVC's AccessSubjectFromContext) is authorized to perform action on.
//
// If no subject is present in ctx, WhereAuthorized fails closed and matches zero records.
func (mq *ModelQuery[T]) WhereAuthorized(ctx context.Context, action string) *ModelQuery[T] {
	subjID := CurrentSubjectID(ctx)
	return mq.addAuthorizationPredicate(ctx, subjID, action, true)
}

// WhereAuthorizedFor restricts the ModelQuery[T] to records that subjectID is authorized to perform action on.
func (mq *ModelQuery[T]) WhereAuthorizedFor(ctx context.Context, subjectID, action string) *ModelQuery[T] {
	return mq.addAuthorizationPredicate(ctx, strings.TrimSpace(subjectID), action, false)
}

func (mq *ModelQuery[T]) resolveResourceTypeCandidates() []string {
	var out []string
	add := func(s string) {
		clean := strings.TrimSpace(s)
		if clean != "" && !slices.Contains(out, clean) {
			out = append(out, clean)
		}
	}
	if mq.meta != nil {
		add(mq.meta.ReBACResourceType)
		add(toSnakeCase(mq.meta.StructType.Name()))
	}
	add(singularSnake(mq.table))
	add(mq.table)
	return out
}

func parseSubjectTypeAndID(raw string) (string, string) {
	clean := strings.TrimSpace(raw)
	if clean == "" {
		return "user", ""
	}
	if st, sid, ok := strings.Cut(clean, ":"); ok && strings.TrimSpace(st) != "" && strings.TrimSpace(sid) != "" {
		return strings.TrimSpace(st), strings.TrimSpace(sid)
	}
	return "user", clean
}

func (mq *ModelQuery[T]) addAuthorizationPredicate(boundCtx context.Context, explicitSubjectID, action string, allowDynamicCtx bool) *ModelQuery[T] {
	mq = mq.cow()
	cleanAction := strings.TrimSpace(action)
	mq.hasAuthFilter = true

	// Per-execution cache keyed by (tx pointer, tenantID, subjectID) so LookupAuthorizedIDs
	// runs at most once per query execution when supported by QueryAuthorizer.
	mq.txPredicates = append(mq.txPredicates, func(tx *Tx, r Record) bool {
		if cleanAction == "" || r == nil {
			return false
		}
		recID := strings.TrimSpace(r.String("id"))
		if recID == "" && mq.meta != nil && mq.meta.PrimaryField != nil {
			recID = strings.TrimSpace(r.String(mq.meta.PrimaryField.Column))
		}
		if recID == "" {
			return false
		}

		// Merge context: prefer active tx.Context() if it carries subject/tenant, falling back to boundCtx
		evalCtx := boundCtx
		if evalCtx == nil {
			evalCtx = context.Background()
		}
		if tx != nil && tx.ctx != nil {
			if CurrentTenantID(tx.ctx) != "" && CurrentTenantID(evalCtx) == "" {
				evalCtx = WithTenant(evalCtx, CurrentTenantID(tx.ctx))
			}
			if CurrentSubjectID(tx.ctx) != "" && CurrentSubjectID(evalCtx) == "" {
				evalCtx = WithSubject(evalCtx, CurrentSubjectID(tx.ctx))
			}
		}

		subj := strings.TrimSpace(explicitSubjectID)
		if subj == "" && allowDynamicCtx {
			subj = CurrentSubjectID(evalCtx)
		}

		tenantID := strings.TrimSpace(mq.tenantID)
		if tenantID == "" {
			tenantID = CurrentTenantID(evalCtx)
		}
		if tenantID == "" && mq.meta != nil && mq.meta.RLSField != nil {
			tenantID = strings.TrimSpace(r.String(mq.meta.RLSField.Column))
		}
		if tenantID == "" {
			tenantID = "default"
		}

		db := mq.effectiveDB()
		var authorizer QueryAuthorizer
		if ctxAuth, ok := QueryAuthorizerFromContext(evalCtx); ok {
			authorizer = ctxAuth
		} else if db != nil {
			authorizer = db.QueryAuthorizer()
		}

		resTypes := mq.resolveResourceTypeCandidates()

		// 1. Check external QueryAuthorizer (e.g., MVC's Zanzibar Engine bridge) if registered.
		// Note: QueryAuthorizer may also resolve subject from its own context keys (e.g. mvc.AccessSubjectFromContext)
		// when subj is empty!
		if authorizer != nil {
			for _, rt := range resTypes {
				if ids, handled, err := authorizer.LookupAuthorizedIDs(evalCtx, tenantID, subj, rt, cleanAction, []string{recID}); err == nil && handled {
					if ids[recID] {
						return true
					}
				}
				if ok, err := authorizer.CheckRecordAccess(evalCtx, tenantID, subj, rt, recID, cleanAction, r); err == nil && ok {
					return true
				}
			}
		}

		// 2. Evaluate against durable _rawgo_rebac_tuples & _rawgo_rebac_schemas (and owner_id) inside tx!
		if subj == "" {
			return false
		}
		subjType, subjID := parseSubjectTypeAndID(subj)
		if subjID == "" {
			return false
		}

		// Check model owner column if action is owner-permitted or default ownership applies
		if mq.meta != nil && mq.meta.OwnerField != nil && subjType == "user" {
			ownerVal := strings.TrimSpace(r.String(mq.meta.OwnerField.Column))
			_, normOwner := parseSubjectTypeAndID(ownerVal)
			if normOwner != "" && normOwner == subjID {
				// Confirm subject is not explicitly excluded in _rawgo_rebac_tuples (e.g., blocked/suspended)
				if !mq.isSubjectExcludedInTx(tx, tenantID, resTypes, recID, cleanAction, subjType, subjID) {
					return true
				}
			}
		}

		for _, rt := range resTypes {
			if evaluateTxReBAC(tx, tenantID, rt, recID, cleanAction, subjType, subjID, r, 0, make(map[string]bool)) {
				return true
			}
		}
		return false
	})
	return mq
}

func (mq *ModelQuery[T]) isSubjectExcludedInTx(tx *Tx, tenantID string, resTypes []string, recID, action, subjType, subjID string) bool {
	if tx == nil || !tx.HasTable(ReBACTuplesTable) {
		return false
	}
	for _, rt := range resTypes {
		if schema, ok := loadTxReBACSchema(tx, tenantID, rt); ok {
			if rule, hasRule := resolveTxRewriteRule(schema, action); hasRule && strings.EqualFold(rule.Op, "exclusion") {
				// Evaluate the full rewrite rule rather than assuming owner bypasses exclusion
				return !evaluateTxReBAC(tx, tenantID, rt, recID, action, subjType, subjID, nil, 0, make(map[string]bool))
			}
		}
	}
	return false
}

// ============================================================================
// Built-in Standalone Recursive Zanzibar Evaluator over _rawgo_rebac_tuples
// ============================================================================

func loadTxReBACSchema(tx *Tx, tenantID, resourceType string) (ReBACSchemaRecord, bool) {
	if tx == nil || !tx.HasTable(ReBACSchemasTable) {
		return ReBACSchemaRecord{}, false
	}
	id := tenantID + "|" + resourceType
	rec, err := tx.Get(ReBACSchemasTable, id)
	if err != nil {
		return ReBACSchemaRecord{}, false
	}
	var out ReBACSchemaRecord
	out.ID = rec.String("id")
	out.TenantID = rec.String("tenant_id")
	out.ResourceType = rec.String("resource_type")
	if raw := strings.TrimSpace(rec.String("relations")); raw != "" {
		_ = json.Unmarshal([]byte(raw), &out.Relations)
	}
	if raw := strings.TrimSpace(rec.String("computed_permissions")); raw != "" {
		_ = json.Unmarshal([]byte(raw), &out.ComputedPermissions)
	}
	if raw := strings.TrimSpace(rec.String("relation_permissions")); raw != "" {
		_ = json.Unmarshal([]byte(raw), &out.RelationPermissions)
	}
	if raw := strings.TrimSpace(rec.String("parent_relations")); raw != "" {
		_ = json.Unmarshal([]byte(raw), &out.ParentRelations)
	}
	return out, true
}

func resolveTxRewriteRule(schema ReBACSchemaRecord, relOrPerm string) (ReBACRewriteRule, bool) {
	if schema.ComputedPermissions != nil {
		if r, ok := schema.ComputedPermissions[relOrPerm]; ok {
			return r, true
		}
	}
	if schema.Relations != nil {
		if r, ok := schema.Relations[relOrPerm]; ok {
			return r, true
		}
	}
	if len(schema.RelationPermissions) > 0 {
		var children []ReBACRewriteRule
		children = append(children, ReBACRewriteRule{Op: "this"})
		for relName, perms := range schema.RelationPermissions {
			for _, p := range perms {
				if p == "*" || p == relOrPerm || (strings.HasSuffix(p, ".*") && strings.HasPrefix(relOrPerm, strings.TrimSuffix(p, "*"))) {
					children = append(children, ReBACRewriteRule{Op: "computed_userset", Relation: relName})
					break
				}
			}
		}
		if len(children) > 1 {
			parentRels := slices.Clone(schema.ParentRelations)
			if !slices.Contains(parentRels, "parent") {
				parentRels = append(parentRels, "parent")
			}
			for _, pr := range parentRels {
				children = append(children, ReBACRewriteRule{
					Op:                      "tuple_to_userset",
					TuplesetRelation:        pr,
					ComputedUsersetRelation: relOrPerm,
				})
			}
			return ReBACRewriteRule{Op: "union", Children: children}, true
		}
	}
	return ReBACRewriteRule{}, false
}

func evaluateTxReBAC(tx *Tx, tenantID, resType, resID, rel, subjType, subjID string, rec Record, depth int, visited map[string]bool) bool {
	if tx == nil || depth > 32 || !tx.HasTable(ReBACTuplesTable) {
		return false
	}
	visitKey := resType + ":" + resID + "#" + rel
	if visited[visitKey] {
		return false
	}
	visited[visitKey] = true
	defer delete(visited, visitKey)

	schema, hasSchema := loadTxReBACSchema(tx, tenantID, resType)
	if hasSchema {
		if rule, hasRule := resolveTxRewriteRule(schema, rel); hasRule {
			return evalTxRewriteRule(tx, tenantID, resType, resID, rel, rule, subjType, subjID, rec, depth, visited)
		}
	}

	// Default Zanzibar conventions when no explicit schema rewrite exists for rel:
	// 1. Direct or userset tuple matching rel (or convencional implied relations: owner -> edit/view/delete, editor -> edit/view, viewer -> view/read)
	candidateRels := []string{rel}
	switch strings.ToLower(rel) {
	case "view", "read":
		candidateRels = append(candidateRels, "viewer", "editor", "owner")
	case "edit", "update", "write":
		candidateRels = append(candidateRels, "editor", "owner")
	case "delete", "manage":
		candidateRels = append(candidateRels, "owner")
	}
	for _, cr := range candidateRels {
		if evalTxDirectThis(tx, tenantID, resType, resID, cr, subjType, subjID, depth, visited) {
			return true
		}
	}

	// 2. Follow parent tuples in _rawgo_rebac_tuples
	tuples := queryObjectTuplesInTx(tx, tenantID, resType, resID)
	for _, t := range tuples {
		tRel := t.String("relation")
		if tRel == "parent" || (hasSchema && slices.Contains(schema.ParentRelations, tRel)) {
			if evaluateTxReBAC(tx, tenantID, t.String("subject_type"), t.String("subject_id"), rel, subjType, subjID, nil, depth+1, visited) {
				return true
			}
		}
	}
	return false
}

func evalTxRewriteRule(tx *Tx, tenantID, resType, resID, rel string, rule ReBACRewriteRule, subjType, subjID string, rec Record, depth int, visited map[string]bool) bool {
	switch strings.ToLower(strings.TrimSpace(rule.Op)) {
	case "", "this":
		return evalTxDirectThis(tx, tenantID, resType, resID, rel, subjType, subjID, depth, visited)
	case "computed_userset":
		targetRel := strings.TrimSpace(rule.Relation)
		if targetRel == "" {
			return false
		}
		if targetRel == "owner" && rec != nil && subjType == "user" {
			if ownerVal := strings.TrimSpace(rec.String("owner_id")); ownerVal != "" {
				_, normOwner := parseSubjectTypeAndID(ownerVal)
				if normOwner == subjID {
					return true
				}
			}
		}
		return evaluateTxReBAC(tx, tenantID, resType, resID, targetRel, subjType, subjID, rec, depth+1, visited)
	case "tuple_to_userset":
		tuplesetRel := strings.TrimSpace(rule.TuplesetRelation)
		computedRel := strings.TrimSpace(rule.ComputedUsersetRelation)
		tuples := queryObjectTuplesInTx(tx, tenantID, resType, resID)
		for _, t := range tuples {
			if t.String("relation") == tuplesetRel {
				if evaluateTxReBAC(tx, tenantID, t.String("subject_type"), t.String("subject_id"), computedRel, subjType, subjID, nil, depth+1, visited) {
					return true
				}
			}
		}
		return false
	case "union":
		for _, ch := range rule.Children {
			if evalTxRewriteRule(tx, tenantID, resType, resID, rel, ch, subjType, subjID, rec, depth+1, visited) {
				return true
			}
		}
		return false
	case "intersection":
		if len(rule.Children) == 0 {
			return false
		}
		for _, ch := range rule.Children {
			if !evalTxRewriteRule(tx, tenantID, resType, resID, rel, ch, subjType, subjID, rec, depth+1, visited) {
				return false
			}
		}
		return true
	case "exclusion":
		var baseRule, subRule ReBACRewriteRule
		if rule.Base != nil && rule.Subtract != nil {
			baseRule = *rule.Base
			subRule = *rule.Subtract
		} else if len(rule.Children) >= 2 {
			baseRule = rule.Children[0]
			subRule = rule.Children[1]
		} else {
			return false
		}
		if !evalTxRewriteRule(tx, tenantID, resType, resID, rel, baseRule, subjType, subjID, rec, depth+1, visited) {
			return false
		}
		if evalTxRewriteRule(tx, tenantID, resType, resID, rel, subRule, subjType, subjID, rec, depth+1, visited) {
			return false
		}
		return true
	default:
		return false
	}
}

func evalTxDirectThis(tx *Tx, tenantID, resType, resID, rel, subjType, subjID string, depth int, visited map[string]bool) bool {
	tuples := queryObjectTuplesInTx(tx, tenantID, resType, resID)
	for _, t := range tuples {
		if t.String("relation") != rel {
			continue
		}
		tSubjType := t.String("subject_type")
		tSubjID := t.String("subject_id")
		tSubjRel := t.String("subject_relation")

		// 1. Direct match (including wildcard subject_id="*")
		if tSubjType == subjType && (tSubjID == subjID || tSubjID == "*") && tSubjRel == "" {
			return true
		}
		// 2. Explicit userset tuple (object#rel@group:eng#member)
		if tSubjRel != "" {
			if evaluateTxReBAC(tx, tenantID, tSubjType, tSubjID, tSubjRel, subjType, subjID, nil, depth+1, visited) {
				return true
			}
		}
		// 3. Implicit group membership shorthand (object#rel@group:eng)
		if tSubjType == "group" && tSubjRel == "" {
			if evaluateTxReBAC(tx, tenantID, "group", tSubjID, "member", subjType, subjID, nil, depth+1, visited) {
				return true
			}
		}
	}
	return false
}

func queryObjectTuplesInTx(tx *Tx, tenantID, resType, resID string) []Record {
	if tx == nil || !tx.HasTable(ReBACTuplesTable) {
		return nil
	}
	recs, err := tx.Query(ReBACTuplesTable).
		WhereEq("tenant_id", tenantID).
		WhereEq("resource_type", resType).
		WhereEq("resource_id", resID).
		All()
	if err != nil {
		return nil
	}
	sort.Slice(recs, func(i, j int) bool {
		return recs[i].String("id") < recs[j].String("id")
	})
	return recs
}
