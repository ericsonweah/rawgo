package mvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/access"
	"github.com/ericsonweah/rawgo/primitives/graphql"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/store"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

// ReBACEngine coordinates Zanzibar-style Relationship-Based Access Control (ReBAC) tuple graphs,
// recursive userset rewrites, durable _rawgo_rebac_tuples storage with Multi-Tenant RLS,
// Eloquent & GraphQL WhereAuthorized query filtering, and multiprotocol routes across HTTP, WS, TCP, and UDP.
type ReBACEngine struct {
	app          *App
	syncingStore atomic.Bool
	schemasMu    sync.RWMutex
	schemas      map[string]access.RelationSchema
}

// ReBACDSLSchemaRequest defines a resource relation schema using Zanzibar DSL rewrite expressions.
type ReBACDSLSchemaRequest struct {
	TenantID            string              `json:"tenant_id,omitempty"`
	ResourceType        string              `json:"resource_type"`
	Relations           map[string]string   `json:"relations,omitempty"`
	ComputedPermissions map[string]string   `json:"computed_permissions,omitempty"`
	RelationPermissions map[string][]string `json:"relation_permissions,omitempty"`
	ParentRelations     []string            `json:"parent_relations,omitempty"`
}

// ReBACTupleWriteRequest represents a tuple write or delete request supporting either a canonical
// Zanzibar tuple string ("doc:spec#viewer@group:eng#member") or structured fields.
type ReBACTupleWriteRequest struct {
	TenantID        string   `json:"tenant_id,omitempty"`
	Tuple           string   `json:"tuple,omitempty"`
	Tuples          []string `json:"tuples,omitempty"`
	ResourceType    string   `json:"resource_type,omitempty"`
	ResourceID      string   `json:"resource_id,omitempty"`
	Relation        string   `json:"relation,omitempty"`
	SubjectType     string   `json:"subject_type,omitempty"`
	SubjectID       string   `json:"subject_id,omitempty"`
	SubjectRelation string   `json:"subject_relation,omitempty"`
	Condition       string   `json:"condition,omitempty"`
}

func (app *App) configureReBACIntegration() error {
	if app == nil || app.DB == nil || app.Access == nil {
		return nil
	}
	eng := &ReBACEngine{
		app:     app,
		schemas: make(map[string]access.RelationSchema),
	}
	app.ReBAC = eng

	sysCtx := store.WithRLSBypass(context.Background())
	if err := app.DB.EnsureReBACTables(sysCtx); err != nil {
		return err
	}

	// Hydrate any persisted schemas and tuples from _rawgo_rebac_schemas and _rawgo_rebac_tuples into app.Access
	if schemas, err := app.DB.ListReBACSchemas(sysCtx); err == nil {
		for _, rec := range schemas {
			as := storeSchemaToAccessSchema(rec)
			eng.cacheSchema(rec.TenantID, as)
			_ = app.Access.SetRelationSchema(sysCtx, rec.TenantID, as)
		}
	}
	if tuples, err := app.DB.ListReBACTuples(sysCtx, store.ReBACTupleFilter{}); err == nil {
		for _, rec := range tuples {
			_ = app.Access.WriteTuple(sysCtx, storeTupleToAccessTuple(rec))
		}
	}

	// Keep app.Access synchronized when tuples or schemas are mutated directly through app.DB
	app.DB.SetReBACTupleHook(func(ctx context.Context, op string, tuple store.ReBACTupleRecord) {
		if eng.syncingStore.Load() {
			return
		}
		at := storeTupleToAccessTuple(tuple)
		switch op {
		case "write":
			_ = app.Access.WriteTuple(ctx, at)
		case "delete":
			_ = app.Access.DeleteTuple(ctx, at)
		}
		eng.broadcastLiveEvent("rebac:tuple", map[string]any{
			"op":           op,
			"tenant_id":    tuple.TenantID,
			"tuple":        tuple.TupleString,
			"resource":     tuple.ResourceType + ":" + tuple.ResourceID,
			"relation":     tuple.Relation,
			"subject_type": tuple.SubjectType,
			"subject_id":   tuple.SubjectID,
		})
	})

	app.DB.SetReBACSchemaHook(func(ctx context.Context, schema store.ReBACSchemaRecord) {
		as := storeSchemaToAccessSchema(schema)
		eng.cacheSchema(schema.TenantID, as)
		if eng.syncingStore.Load() {
			return
		}
		_ = app.Access.SetRelationSchema(ctx, schema.TenantID, as)
		eng.broadcastLiveEvent("rebac:schema", map[string]any{
			"tenant_id":     schema.TenantID,
			"resource_type": schema.ResourceType,
		})
	})

	// Register app.ReBAC as the QueryAuthorizer on app.DB so WhereAuthorized on Eloquent & GraphQL
	// uses the full Zanzibar + RBAC/ABAC/Delegation engine on app.Access.
	app.DB.SetQueryAuthorizer(eng)

	app.registerReBACHTTPAndGraphQLRoutes()
	return nil
}

func (r *ReBACEngine) broadcastLiveEvent(event string, payload map[string]any) {
	if r == nil || r.app == nil || r.app.Live == nil {
		return
	}
	r.app.Live.BroadcastEvent(event, payload)
}

func resolveMVCReBACTenant(ctx context.Context, explicitTenant string) (string, error) {
	exp := strings.TrimSpace(explicitTenant)
	ctxTenant := store.CurrentTenantID(ctx)
	if ctxTenant == "" {
		if subj, ok := AccessSubjectFromContext(ctx); ok && subj.TenantID != "" && subj.TenantID != access.DefaultTenantID {
			ctxTenant = subj.TenantID
		}
	}
	bypassed := store.IsRLSBypassed(ctx)
	if !bypassed && ctxTenant != "" && exp != "" && exp != ctxTenant {
		return "", fmt.Errorf("%w: rebac tenant %q conflicts with active context tenant %q", store.ErrCrossTenantAccess, exp, ctxTenant)
	}
	if exp != "" {
		return access.NormalizeTenant(exp), nil
	}
	if ctxTenant != "" {
		return access.NormalizeTenant(ctxTenant), nil
	}
	if subj, ok := AccessSubjectFromContext(ctx); ok && subj.TenantID != "" {
		return access.NormalizeTenant(subj.TenantID), nil
	}
	return access.DefaultTenantID, nil
}

func resolveMVCReBACSubject(ctx context.Context, explicitSubjectID string) (subjType, subjID string, effectiveRoles []string, fullSubj access.Subject) {
	if s, ok := AccessSubjectFromContext(ctx); ok && strings.TrimSpace(s.ID) != "" {
		fullSubj = s
		effectiveRoles = slices.Clone(s.Roles)
	}
	raw := strings.TrimSpace(explicitSubjectID)
	if raw == "" {
		if st, ok := store.SubjectFromContext(ctx); ok && st != "" {
			raw = st
		} else if fullSubj.ID != "" {
			raw = fullSubj.ID
		}
	}
	if raw == "" {
		return "user", "", nil, fullSubj
	}
	if st, sid, ok := strings.Cut(raw, ":"); ok && strings.TrimSpace(st) != "" && strings.TrimSpace(sid) != "" {
		return strings.TrimSpace(st), strings.TrimSpace(sid), effectiveRoles, fullSubj
	}
	return "user", raw, effectiveRoles, fullSubj
}

// LookupAuthorizedIDs implements store.QueryAuthorizer using app.Access.LookupResources.
func (r *ReBACEngine) LookupAuthorizedIDs(ctx context.Context, tenantID, subjectID, resourceType, action string, candidateIDs []string) (map[string]bool, bool, error) {
	if r == nil || r.app == nil || r.app.Access == nil {
		return nil, false, nil
	}
	subjType, subjID, roles, fullSubj := resolveMVCReBACSubject(ctx, subjectID)
	if subjID == "" {
		return map[string]bool{}, true, nil
	}
	// If the subject has direct permissions, ABAC attributes, or active delegations, let CheckRecordAccess
	// evaluate each record so record-level owner_id and ABAC attributes are honored alongside Zanzibar tuples.
	if len(fullSubj.Permissions) > 0 || len(fullSubj.Attributes) > 0 {
		return nil, false, nil
	}
	res, err := r.app.Access.LookupResources(ctx, access.LookupResourcesRequest{
		TenantID:       access.NormalizeTenant(tenantID),
		ResourceType:   resourceType,
		Relation:       action,
		SubjectType:    subjType,
		SubjectID:      subjID,
		EffectiveRoles: roles,
		CandidateIDs:   candidateIDs,
	})
	if err != nil {
		return nil, false, err
	}
	if len(res.ResourceIDs) == 0 {
		// Fall back to CheckRecordAccess in case the record's owner_id column grants access
		return nil, false, nil
	}
	set := make(map[string]bool, len(res.ResourceIDs))
	for _, id := range res.ResourceIDs {
		set[id] = true
	}
	return set, false, nil
}

// CheckRecordAccess implements store.QueryAuthorizer using app.Access.Check and app.Access.Evaluate.
func (r *ReBACEngine) CheckRecordAccess(ctx context.Context, tenantID, subjectID, resourceType, resourceID, action string, rec store.Record) (bool, error) {
	if r == nil || r.app == nil || r.app.Access == nil {
		return false, nil
	}
	subjType, subjID, roles, fullSubj := resolveMVCReBACSubject(ctx, subjectID)
	if subjID == "" {
		return false, nil
	}
	normTenant := access.NormalizeTenant(tenantID)

	var ctxTuples []access.RelationshipTuple
	var ownerID string
	var parentType, parentID string
	if rec != nil {
		ownerID = strings.TrimSpace(rec.String("owner_id"))
		if _, cleanOwner, ok := strings.Cut(ownerID, ":"); ok && cleanOwner != "" {
			ownerID = cleanOwner
		}
		if ownerID != "" {
			ctxTuples = append(ctxTuples, access.RelationshipTuple{
				TenantID:     normTenant,
				ResourceType: resourceType,
				ResourceID:   resourceID,
				Relation:     "owner",
				SubjectType:  "user",
				SubjectID:    ownerID,
			})
		}
		parentType = strings.TrimSpace(rec.String("parent_type"))
		parentID = strings.TrimSpace(rec.String("parent_id"))
		if parentID == "" {
			if folderID := strings.TrimSpace(rec.String("folder_id")); folderID != "" {
				parentType = "folder"
				parentID = folderID
			}
		}
		if parentType != "" && parentID != "" {
			ctxTuples = append(ctxTuples, access.RelationshipTuple{
				TenantID:     normTenant,
				ResourceType: resourceType,
				ResourceID:   resourceID,
				Relation:     "parent",
				SubjectType:  parentType,
				SubjectID:    parentID,
			})
		}
	}

	// 1. Evaluate Zanzibar graph Check (with contextual owner/parent tuples from the Eloquent record)
	chk, err := r.app.Access.Check(ctx, access.CheckRequest{
		TenantID:         normTenant,
		ResourceType:     resourceType,
		ResourceID:       resourceID,
		Relation:         action,
		SubjectType:      subjType,
		SubjectID:        subjID,
		EffectiveRoles:   roles,
		ContextualTuples: ctxTuples,
	})
	if err == nil && chk.Allowed {
		return true, nil
	}

	// 2. If a schema defines an explicit rewrite rule for action on resourceType (e.g., Exclusion / Intersection),
	// the Zanzibar graph Check is authoritative for that permission.
	if r.hasExplicitRewriteRule(ctx, normTenant, resourceType, action) {
		return false, err
	}

	// 3. Otherwise also evaluate RBAC/ABAC/Delegation via app.Access.Evaluate
	if subjType == "user" {
		if fullSubj.ID == "" {
			fullSubj = access.Subject{
				ID:       subjID,
				TenantID: normTenant,
				Roles:    roles,
			}
		} else if fullSubj.TenantID == "" {
			fullSubj.TenantID = normTenant
		}
		attrs := make(map[string]string)
		for k, v := range rec {
			if v != nil {
				attrs[k] = fmt.Sprint(v)
			}
		}
		dec := r.app.Access.Evaluate(ctx, access.Request{
			Subject: fullSubj,
			Action:  action,
			Resource: access.Resource{
				Type:       resourceType,
				ID:         resourceID,
				TenantID:   normTenant,
				OwnerID:    ownerID,
				ParentType: parentType,
				ParentID:   parentID,
				Attributes: attrs,
			},
			TenantID: normTenant,
		})
		if dec.Allowed {
			return true, nil
		}
	}
	return false, nil
}

func (r *ReBACEngine) cacheSchema(tenantID string, schema access.RelationSchema) {
	if r == nil {
		return
	}
	normTenant := access.NormalizeTenant(tenantID)
	resType := strings.TrimSpace(schema.ResourceType)
	if resType == "" {
		return
	}
	r.schemasMu.Lock()
	if r.schemas == nil {
		r.schemas = make(map[string]access.RelationSchema)
	}
	r.schemas[normTenant+"|"+resType] = schema
	r.schemasMu.Unlock()
}

func (r *ReBACEngine) hasExplicitRewriteRule(_ context.Context, tenantID, resourceType, action string) bool {
	if r == nil {
		return false
	}
	normTenant := access.NormalizeTenant(tenantID)
	resType := strings.TrimSpace(resourceType)
	r.schemasMu.RLock()
	s, ok := r.schemas[normTenant+"|"+resType]
	if !ok && normTenant != access.DefaultTenantID {
		s, ok = r.schemas[access.DefaultTenantID+"|"+resType]
	}
	r.schemasMu.RUnlock()
	if !ok {
		return false
	}
	if s.ComputedPermissions != nil {
		if _, found := s.ComputedPermissions[action]; found {
			return true
		}
	}
	if s.Relations != nil {
		if _, found := s.Relations[action]; found {
			return true
		}
	}
	return false
}

// SetSchema persists a Zanzibar RelationSchema to _rawgo_rebac_schemas and updates app.Access.
func (r *ReBACEngine) SetSchema(ctx context.Context, tenantID string, schema access.RelationSchema) error {
	if r == nil || r.app == nil {
		return errors.New("mvc: ReBACEngine is not initialized")
	}
	resolvedTenant, err := resolveMVCReBACTenant(ctx, tenantID)
	if err != nil {
		return err
	}
	if err := r.app.Access.SetRelationSchema(ctx, resolvedTenant, schema); err != nil {
		return err
	}
	r.cacheSchema(resolvedTenant, schema)
	r.syncingStore.Store(true)
	defer r.syncingStore.Store(false)

	storeRec := accessSchemaToStoreSchema(resolvedTenant, schema)
	writeCtx := store.WithTenant(ctx, resolvedTenant)
	if _, err := r.app.DB.SaveReBACSchema(writeCtx, storeRec); err != nil {
		return err
	}
	r.broadcastLiveEvent("rebac:schema", map[string]any{
		"tenant_id":     resolvedTenant,
		"resource_type": schema.ResourceType,
	})
	return nil
}

// DefineDSLSchema parses Zanzibar DSL rewrite expressions and saves the RelationSchema in app.Access and app.DB.
func (r *ReBACEngine) DefineDSLSchema(ctx context.Context, req ReBACDSLSchemaRequest) (access.RelationSchema, error) {
	schema := access.RelationSchema{
		ResourceType:        strings.TrimSpace(req.ResourceType),
		Relations:           make(map[string]access.RewriteRule, len(req.Relations)),
		ComputedPermissions: make(map[string]access.RewriteRule, len(req.ComputedPermissions)),
		RelationPermissions: req.RelationPermissions,
		ParentRelations:     req.ParentRelations,
	}
	for rel, expr := range req.Relations {
		rule, err := access.ParseRewriteExpression(expr)
		if err != nil {
			return access.RelationSchema{}, fmt.Errorf("relation %q: %w", rel, err)
		}
		schema.Relations[strings.TrimSpace(rel)] = rule
	}
	for perm, expr := range req.ComputedPermissions {
		rule, err := access.ParseRewriteExpression(expr)
		if err != nil {
			return access.RelationSchema{}, fmt.Errorf("computed permission %q: %w", perm, err)
		}
		schema.ComputedPermissions[strings.TrimSpace(perm)] = rule
	}
	if err := r.SetSchema(ctx, req.TenantID, schema); err != nil {
		return access.RelationSchema{}, err
	}
	return schema, nil
}

// WriteTuple persists a Zanzibar RelationshipTuple to _rawgo_rebac_tuples (with Multi-Tenant RLS) and updates app.Access.
func (r *ReBACEngine) WriteTuple(ctx context.Context, tuple access.RelationshipTuple) (store.ReBACTupleRecord, error) {
	if r == nil || r.app == nil {
		return store.ReBACTupleRecord{}, errors.New("mvc: ReBACEngine is not initialized")
	}
	resolvedTenant, err := resolveMVCReBACTenant(ctx, tuple.TenantID)
	if err != nil {
		return store.ReBACTupleRecord{}, err
	}
	tuple.TenantID = resolvedTenant
	if err := r.app.Access.WriteTuple(ctx, tuple); err != nil {
		return store.ReBACTupleRecord{}, err
	}

	r.syncingStore.Store(true)
	defer r.syncingStore.Store(false)

	writeCtx := store.WithTenant(ctx, resolvedTenant)
	rec, err := r.app.DB.WriteReBACTuple(writeCtx, accessTupleToStoreTuple(tuple))
	if err != nil {
		_ = r.app.Access.DeleteTuple(ctx, tuple)
		return store.ReBACTupleRecord{}, err
	}
	r.broadcastLiveEvent("rebac:tuple", map[string]any{
		"op":        "write",
		"tenant_id": resolvedTenant,
		"tuple":     rec.TupleString,
	})
	return rec, nil
}

// WriteTupleString parses a canonical Zanzibar tuple string and writes it to _rawgo_rebac_tuples and app.Access.
func (r *ReBACEngine) WriteTupleString(ctx context.Context, tenantID, tupleStr string) (store.ReBACTupleRecord, error) {
	resolvedTenant, err := resolveMVCReBACTenant(ctx, tenantID)
	if err != nil {
		return store.ReBACTupleRecord{}, err
	}
	t, err := access.ParseTupleString(resolvedTenant, tupleStr)
	if err != nil {
		return store.ReBACTupleRecord{}, err
	}
	return r.WriteTuple(ctx, t)
}

// DeleteTuple removes a Zanzibar RelationshipTuple from _rawgo_rebac_tuples (with Multi-Tenant RLS) and app.Access.
func (r *ReBACEngine) DeleteTuple(ctx context.Context, tuple access.RelationshipTuple) error {
	if r == nil || r.app == nil {
		return errors.New("mvc: ReBACEngine is not initialized")
	}
	resolvedTenant, err := resolveMVCReBACTenant(ctx, tuple.TenantID)
	if err != nil {
		return err
	}
	tuple.TenantID = resolvedTenant
	if err := r.app.Access.DeleteTuple(ctx, tuple); err != nil {
		return err
	}

	r.syncingStore.Store(true)
	defer r.syncingStore.Store(false)

	delCtx := store.WithTenant(ctx, resolvedTenant)
	if err := r.app.DB.DeleteReBACTuple(delCtx, accessTupleToStoreTuple(tuple)); err != nil {
		return err
	}
	r.broadcastLiveEvent("rebac:tuple", map[string]any{
		"op":        "delete",
		"tenant_id": resolvedTenant,
		"tuple":     tuple.TupleString(),
	})
	return nil
}

// DeleteTupleString parses a canonical Zanzibar tuple string and deletes it from _rawgo_rebac_tuples and app.Access.
func (r *ReBACEngine) DeleteTupleString(ctx context.Context, tenantID, tupleStr string) error {
	resolvedTenant, err := resolveMVCReBACTenant(ctx, tenantID)
	if err != nil {
		return err
	}
	t, err := access.ParseTupleString(resolvedTenant, tupleStr)
	if err != nil {
		return err
	}
	return r.DeleteTuple(ctx, t)
}

// ListTuples lists durable Zanzibar tuples from _rawgo_rebac_tuples with Multi-Tenant RLS enforcement.
func (r *ReBACEngine) ListTuples(ctx context.Context, filter store.ReBACTupleFilter) ([]store.ReBACTupleRecord, error) {
	if r == nil || r.app == nil || r.app.DB == nil {
		return nil, errors.New("mvc: ReBACEngine is not initialized")
	}
	if !store.IsRLSBypassed(ctx) || strings.TrimSpace(filter.TenantID) != "" {
		resolvedTenant, err := resolveMVCReBACTenant(ctx, filter.TenantID)
		if err != nil {
			return nil, err
		}
		filter.TenantID = resolvedTenant
		ctx = store.WithTenant(ctx, resolvedTenant)
	}
	return r.app.DB.ListReBACTuples(ctx, filter)
}

// Check executes a Zanzibar graph Check query with Multi-Tenant RLS enforcement and live event telemetry.
func (r *ReBACEngine) Check(ctx context.Context, req access.CheckRequest) (access.CheckResult, error) {
	if r == nil || r.app == nil || r.app.Access == nil {
		return access.CheckResult{}, errors.New("mvc: ReBACEngine is not initialized")
	}
	resolvedTenant, err := resolveMVCReBACTenant(ctx, req.TenantID)
	if err != nil {
		return access.CheckResult{}, err
	}
	req.TenantID = resolvedTenant
	if strings.TrimSpace(req.SubjectID) == "" {
		st, sid, roles, _ := resolveMVCReBACSubject(ctx, "")
		req.SubjectType = st
		req.SubjectID = sid
		if len(req.EffectiveRoles) == 0 {
			req.EffectiveRoles = roles
		}
	} else if strings.Contains(req.SubjectID, ":") && req.SubjectType == "" {
		st, sid, _, _ := resolveMVCReBACSubject(ctx, req.SubjectID)
		req.SubjectType = st
		req.SubjectID = sid
	}
	res, err := r.app.Access.Check(ctx, req)
	if err == nil {
		r.broadcastLiveEvent("rebac:check", map[string]any{
			"tenant_id":       resolvedTenant,
			"resource":        req.ResourceType + ":" + req.ResourceID,
			"relation":        req.Relation,
			"subject":         req.SubjectID,
			"allowed":         res.Allowed,
			"matched_rule":    res.MatchedRule,
			"resolution_path": res.ResolutionPath,
			"zookie":          res.Zookie,
		})
	}
	return res, err
}

// Expand expands the Zanzibar userset tree for resourceType:resourceID#relation within tenantID.
func (r *ReBACEngine) Expand(ctx context.Context, tenantID, resourceType, resourceID, relation string) (*access.UsersetTreeNode, error) {
	if r == nil || r.app == nil || r.app.Access == nil {
		return nil, errors.New("mvc: ReBACEngine is not initialized")
	}
	resolvedTenant, err := resolveMVCReBACTenant(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	return r.app.Access.Expand(ctx, resolvedTenant, resourceType, resourceID, relation)
}

// LookupResources finds all resource IDs of req.ResourceType on which req.SubjectID has req.Relation.
func (r *ReBACEngine) LookupResources(ctx context.Context, req access.LookupResourcesRequest) (access.LookupResourcesResult, error) {
	if r == nil || r.app == nil || r.app.Access == nil {
		return access.LookupResourcesResult{}, errors.New("mvc: ReBACEngine is not initialized")
	}
	resolvedTenant, err := resolveMVCReBACTenant(ctx, req.TenantID)
	if err != nil {
		return access.LookupResourcesResult{}, err
	}
	req.TenantID = resolvedTenant
	if strings.TrimSpace(req.SubjectID) == "" {
		st, sid, roles, _ := resolveMVCReBACSubject(ctx, "")
		req.SubjectType = st
		req.SubjectID = sid
		if len(req.EffectiveRoles) == 0 {
			req.EffectiveRoles = roles
		}
	} else if strings.Contains(req.SubjectID, ":") && req.SubjectType == "" {
		st, sid, _, _ := resolveMVCReBACSubject(ctx, req.SubjectID)
		req.SubjectType = st
		req.SubjectID = sid
	}
	return r.app.Access.LookupResources(ctx, req)
}

// LookupSubjects finds all subjects of req.SubjectType that possess req.Relation on req.ResourceType:req.ResourceID.
func (r *ReBACEngine) LookupSubjects(ctx context.Context, req access.LookupSubjectsRequest) (access.LookupSubjectsResult, error) {
	if r == nil || r.app == nil || r.app.Access == nil {
		return access.LookupSubjectsResult{}, errors.New("mvc: ReBACEngine is not initialized")
	}
	resolvedTenant, err := resolveMVCReBACTenant(ctx, req.TenantID)
	if err != nil {
		return access.LookupSubjectsResult{}, err
	}
	req.TenantID = resolvedTenant
	return r.app.Access.LookupSubjects(ctx, req)
}

func (r *ReBACEngine) handleTupleWriteRequest(ctx context.Context, req ReBACTupleWriteRequest) ([]store.ReBACTupleRecord, error) {
	var out []store.ReBACTupleRecord
	if strings.TrimSpace(req.Tuple) != "" {
		rec, err := r.WriteTupleString(ctx, req.TenantID, req.Tuple)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	for _, ts := range req.Tuples {
		if strings.TrimSpace(ts) == "" {
			continue
		}
		rec, err := r.WriteTupleString(ctx, req.TenantID, ts)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	if len(out) == 0 && req.ResourceType != "" {
		rec, err := r.WriteTuple(ctx, access.RelationshipTuple{
			TenantID:        req.TenantID,
			ResourceType:    req.ResourceType,
			ResourceID:      req.ResourceID,
			Relation:        req.Relation,
			SubjectType:     req.SubjectType,
			SubjectID:       req.SubjectID,
			SubjectRelation: req.SubjectRelation,
			Condition:       req.Condition,
		})
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	if len(out) == 0 {
		return nil, access.ErrInvalidInput
	}
	return out, nil
}

func (r *ReBACEngine) handleTupleDeleteRequest(ctx context.Context, req ReBACTupleWriteRequest) (int, error) {
	deleted := 0
	if strings.TrimSpace(req.Tuple) != "" {
		if err := r.DeleteTupleString(ctx, req.TenantID, req.Tuple); err != nil {
			return deleted, err
		}
		deleted++
	}
	for _, ts := range req.Tuples {
		if strings.TrimSpace(ts) == "" {
			continue
		}
		if err := r.DeleteTupleString(ctx, req.TenantID, ts); err != nil {
			return deleted, err
		}
		deleted++
	}
	if deleted == 0 && req.ResourceType != "" {
		if err := r.DeleteTuple(ctx, access.RelationshipTuple{
			TenantID:        req.TenantID,
			ResourceType:    req.ResourceType,
			ResourceID:      req.ResourceID,
			Relation:        req.Relation,
			SubjectType:     req.SubjectType,
			SubjectID:       req.SubjectID,
			SubjectRelation: req.SubjectRelation,
			Condition:       req.Condition,
		}); err != nil {
			return 0, err
		}
		deleted++
	}
	if deleted == 0 {
		return 0, access.ErrInvalidInput
	}
	return deleted, nil
}

// ============================================================================
// HTTP, GraphQL, WebSocket, TCP & UDP Routes for Zanzibar ReBAC
// ============================================================================

func (app *App) registerReBACHTTPAndGraphQLRoutes() {
	if app.Router != nil {
		handleSetSchema := func(w http.ResponseWriter, r *http.Request) {
			if !app.requireSystemAdminIfConfigured(w, r, "rebac.schema.write") {
				return
			}
			var req ReBACDSLSchemaRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			schema, err := app.ReBAC.DefineDSLSchema(r.Context(), req)
			if err != nil {
				status := http.StatusBadRequest
				if errors.Is(err, store.ErrCrossTenantAccess) {
					status = http.StatusForbidden
				}
				_ = rawhttp.JSON(w, status, map[string]any{"error": err.Error()})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"status": "ok", "schema": schema})
		}
		app.Router.Post("/api/rebac/schemas", handleSetSchema)
		app.Router.Post("/_rawgo/rebac/schemas", handleSetSchema)

		handleListSchemas := func(w http.ResponseWriter, r *http.Request) {
			if !app.requireSystemAdminIfConfigured(w, r, "rebac.schema.read") {
				return
			}
			tenantID := strings.TrimSpace(r.URL.Query().Get("tenant_id"))
			schemas, err := app.DB.ListReBACSchemas(r.Context(), tenantID)
			if err != nil {
				status := http.StatusBadRequest
				if errors.Is(err, store.ErrCrossTenantAccess) {
					status = http.StatusForbidden
				}
				_ = rawhttp.JSON(w, status, map[string]any{"error": err.Error()})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"schemas": schemas, "count": len(schemas)})
		}
		app.Router.Get("/api/rebac/schemas", handleListSchemas)
		app.Router.Get("/_rawgo/rebac/schemas", handleListSchemas)

		handleWriteTuple := func(w http.ResponseWriter, r *http.Request) {
			if !app.requireSystemAdminIfConfigured(w, r, "rebac.tuple.write") {
				return
			}
			var req ReBACTupleWriteRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			written, err := app.ReBAC.handleTupleWriteRequest(r.Context(), req)
			if err != nil {
				status := http.StatusBadRequest
				if errors.Is(err, store.ErrCrossTenantAccess) {
					status = http.StatusForbidden
				}
				_ = rawhttp.JSON(w, status, map[string]any{"error": err.Error()})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"status": "written", "tuples": written, "count": len(written)})
		}
		app.Router.Post("/api/rebac/tuples", handleWriteTuple)
		app.Router.Post("/_rawgo/rebac/tuples", handleWriteTuple)

		handleDeleteTuple := func(w http.ResponseWriter, r *http.Request) {
			if !app.requireSystemAdminIfConfigured(w, r, "rebac.tuple.write") {
				return
			}
			var req ReBACTupleWriteRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			deleted, err := app.ReBAC.handleTupleDeleteRequest(r.Context(), req)
			if err != nil {
				status := http.StatusBadRequest
				if errors.Is(err, store.ErrCrossTenantAccess) {
					status = http.StatusForbidden
				}
				_ = rawhttp.JSON(w, status, map[string]any{"error": err.Error()})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"status": "deleted", "deleted": deleted})
		}
		app.Router.Post("/api/rebac/tuples/delete", handleDeleteTuple)
		app.Router.Post("/_rawgo/rebac/tuples/delete", handleDeleteTuple)

		handleListTuples := func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			tuples, err := app.ReBAC.ListTuples(r.Context(), store.ReBACTupleFilter{
				TenantID:        q.Get("tenant_id"),
				ResourceType:    q.Get("resource_type"),
				ResourceID:      q.Get("resource_id"),
				Relation:        q.Get("relation"),
				SubjectType:     q.Get("subject_type"),
				SubjectID:       q.Get("subject_id"),
				SubjectRelation: q.Get("subject_relation"),
			})
			if err != nil {
				status := http.StatusBadRequest
				if errors.Is(err, store.ErrCrossTenantAccess) {
					status = http.StatusForbidden
				}
				_ = rawhttp.JSON(w, status, map[string]any{"error": err.Error()})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"tuples": tuples, "count": len(tuples)})
		}
		app.Router.Get("/api/rebac/tuples", handleListTuples)
		app.Router.Get("/_rawgo/rebac/tuples", handleListTuples)

		handleCheck := func(w http.ResponseWriter, r *http.Request) {
			var req access.CheckRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			res, err := app.ReBAC.Check(r.Context(), req)
			if err != nil {
				status := http.StatusBadRequest
				if errors.Is(err, store.ErrCrossTenantAccess) || errors.Is(err, access.ErrTenantMismatch) {
					status = http.StatusForbidden
				}
				_ = rawhttp.JSON(w, status, map[string]any{"error": err.Error()})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, res)
		}
		app.Router.Post("/api/rebac/check", handleCheck)
		app.Router.Post("/_rawgo/rebac/check", handleCheck)

		handleExpand := func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				TenantID     string `json:"tenant_id,omitempty"`
				ResourceType string `json:"resource_type"`
				ResourceID   string `json:"resource_id"`
				Relation     string `json:"relation"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			tree, err := app.ReBAC.Expand(r.Context(), req.TenantID, req.ResourceType, req.ResourceID, req.Relation)
			if err != nil {
				status := http.StatusBadRequest
				if errors.Is(err, store.ErrCrossTenantAccess) {
					status = http.StatusForbidden
				}
				_ = rawhttp.JSON(w, status, map[string]any{"error": err.Error()})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, tree)
		}
		app.Router.Post("/api/rebac/expand", handleExpand)
		app.Router.Post("/_rawgo/rebac/expand", handleExpand)

		handleLookupResources := func(w http.ResponseWriter, r *http.Request) {
			var req access.LookupResourcesRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			res, err := app.ReBAC.LookupResources(r.Context(), req)
			if err != nil {
				status := http.StatusBadRequest
				if errors.Is(err, store.ErrCrossTenantAccess) {
					status = http.StatusForbidden
				}
				_ = rawhttp.JSON(w, status, map[string]any{"error": err.Error()})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, res)
		}
		app.Router.Post("/api/rebac/lookup-resources", handleLookupResources)
		app.Router.Post("/_rawgo/rebac/lookup-resources", handleLookupResources)

		handleLookupSubjects := func(w http.ResponseWriter, r *http.Request) {
			var req access.LookupSubjectsRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			res, err := app.ReBAC.LookupSubjects(r.Context(), req)
			if err != nil {
				status := http.StatusBadRequest
				if errors.Is(err, store.ErrCrossTenantAccess) {
					status = http.StatusForbidden
				}
				_ = rawhttp.JSON(w, status, map[string]any{"error": err.Error()})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, res)
		}
		app.Router.Post("/api/rebac/lookup-subjects", handleLookupSubjects)
		app.Router.Post("/_rawgo/rebac/lookup-subjects", handleLookupSubjects)
	}

	// Register GraphQL Query and Mutation fields for Zanzibar ReBAC
	if app.GraphQL != nil && app.GraphQL.Schema != nil {
		qt := app.GraphQL.Schema.QueryType()
		qt.AddField("rebacCheck", &graphql.FieldDefinition{
			Name:        "rebacCheck",
			Description: "Evaluates a Zanzibar ReBAC graph Check with resolution proof path and Zookie.",
			Type:        graphql.NewNonNull(graphql.GraphQLJSON),
			Args: graphql.ArgumentConfigMap{
				"resourceType": {Type: graphql.NewNonNull(graphql.GraphQLString)},
				"resourceId":   {Type: graphql.NewNonNull(graphql.GraphQLString)},
				"relation":     {Type: graphql.NewNonNull(graphql.GraphQLString)},
				"subject":      {Type: graphql.GraphQLString, DefaultValue: ""},
				"tenantId":     {Type: graphql.GraphQLString, DefaultValue: ""},
			},
			Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
				return app.ReBAC.Check(ctx, access.CheckRequest{
					TenantID:     fmt.Sprint(p.Args["tenantId"]),
					ResourceType: fmt.Sprint(p.Args["resourceType"]),
					ResourceID:   fmt.Sprint(p.Args["resourceId"]),
					Relation:     fmt.Sprint(p.Args["relation"]),
					SubjectID:    fmt.Sprint(p.Args["subject"]),
				})
			},
		})
		qt.AddField("rebacLookupResources", &graphql.FieldDefinition{
			Name:        "rebacLookupResources",
			Description: "Finds all resource IDs of resourceType on which subject holds relation.",
			Type:        graphql.NewNonNull(graphql.GraphQLJSON),
			Args: graphql.ArgumentConfigMap{
				"resourceType": {Type: graphql.NewNonNull(graphql.GraphQLString)},
				"relation":     {Type: graphql.NewNonNull(graphql.GraphQLString)},
				"subject":      {Type: graphql.GraphQLString, DefaultValue: ""},
				"tenantId":     {Type: graphql.GraphQLString, DefaultValue: ""},
			},
			Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
				return app.ReBAC.LookupResources(ctx, access.LookupResourcesRequest{
					TenantID:     fmt.Sprint(p.Args["tenantId"]),
					ResourceType: fmt.Sprint(p.Args["resourceType"]),
					Relation:     fmt.Sprint(p.Args["relation"]),
					SubjectID:    fmt.Sprint(p.Args["subject"]),
				})
			},
		})
		qt.AddField("rebacExpand", &graphql.FieldDefinition{
			Name:        "rebacExpand",
			Description: "Expands the Zanzibar userset tree for resourceType:resourceId#relation.",
			Type:        graphql.NewNonNull(graphql.GraphQLJSON),
			Args: graphql.ArgumentConfigMap{
				"resourceType": {Type: graphql.NewNonNull(graphql.GraphQLString)},
				"resourceId":   {Type: graphql.NewNonNull(graphql.GraphQLString)},
				"relation":     {Type: graphql.NewNonNull(graphql.GraphQLString)},
				"tenantId":     {Type: graphql.GraphQLString, DefaultValue: ""},
			},
			Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
				return app.ReBAC.Expand(ctx,
					fmt.Sprint(p.Args["tenantId"]),
					fmt.Sprint(p.Args["resourceType"]),
					fmt.Sprint(p.Args["resourceId"]),
					fmt.Sprint(p.Args["relation"]),
				)
			},
		})

		mt := app.GraphQL.Schema.EnsureMutationType()
		mt.AddField("rebacWriteTuple", &graphql.FieldDefinition{
			Name:        "rebacWriteTuple",
			Description: "Writes a canonical Zanzibar relationship tuple string to _rawgo_rebac_tuples.",
			Type:        graphql.NewNonNull(graphql.GraphQLJSON),
			Args: graphql.ArgumentConfigMap{
				"tuple":    {Type: graphql.NewNonNull(graphql.GraphQLString)},
				"tenantId": {Type: graphql.GraphQLString, DefaultValue: ""},
			},
			Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
				return app.ReBAC.WriteTupleString(ctx, fmt.Sprint(p.Args["tenantId"]), fmt.Sprint(p.Args["tuple"]))
			},
		})
		mt.AddField("rebacDeleteTuple", &graphql.FieldDefinition{
			Name:        "rebacDeleteTuple",
			Description: "Deletes a canonical Zanzibar relationship tuple string from _rawgo_rebac_tuples.",
			Type:        graphql.NewNonNull(graphql.GraphQLBoolean),
			Args: graphql.ArgumentConfigMap{
				"tuple":    {Type: graphql.NewNonNull(graphql.GraphQLString)},
				"tenantId": {Type: graphql.GraphQLString, DefaultValue: ""},
			},
			Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
				if err := app.ReBAC.DeleteTupleString(ctx, fmt.Sprint(p.Args["tenantId"]), fmt.Sprint(p.Args["tuple"])); err != nil {
					return false, err
				}
				return true, nil
			},
		})
	}
}

func (app *App) configureReBACUnifiedRoutes(srv *rawunified.Server) {
	if app == nil || srv == nil {
		return
	}

	// WebSocket routes
	srv.WS().On("rebac.schema.set", func(c *rawunified.WSContext) error {
		var req ReBACDSLSchemaRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		schema, err := app.ReBAC.DefineDSLSchema(c.Context(), req)
		if err != nil {
			return c.ReplyError(400, "REBAC_SCHEMA_FAILED", err.Error())
		}
		return c.Reply(200, map[string]any{"status": "ok", "schema": schema})
	})

	srv.WS().On("rebac.tuple.write", func(c *rawunified.WSContext) error {
		var req ReBACTupleWriteRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		written, err := app.ReBAC.handleTupleWriteRequest(c.Context(), req)
		if err != nil {
			return c.ReplyError(400, "REBAC_WRITE_FAILED", err.Error())
		}
		return c.Reply(200, map[string]any{"status": "written", "tuples": written, "count": len(written)})
	})

	srv.WS().On("rebac.tuple.delete", func(c *rawunified.WSContext) error {
		var req ReBACTupleWriteRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		deleted, err := app.ReBAC.handleTupleDeleteRequest(c.Context(), req)
		if err != nil {
			return c.ReplyError(400, "REBAC_DELETE_FAILED", err.Error())
		}
		return c.Reply(200, map[string]any{"status": "deleted", "deleted": deleted})
	})

	srv.WS().On("rebac.tuple.list", func(c *rawunified.WSContext) error {
		var filter store.ReBACTupleFilter
		if len(c.Envelope().Payload) > 0 {
			_ = c.Bind(&filter)
		}
		tuples, err := app.ReBAC.ListTuples(c.Context(), filter)
		if err != nil {
			return c.ReplyError(403, "REBAC_LIST_FAILED", err.Error())
		}
		return c.Reply(200, map[string]any{"tuples": tuples, "count": len(tuples)})
	})

	srv.WS().On("rebac.check", func(c *rawunified.WSContext) error {
		var req access.CheckRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		res, err := app.ReBAC.Check(c.Context(), req)
		if err != nil {
			return c.ReplyError(400, "REBAC_CHECK_FAILED", err.Error())
		}
		return c.Reply(200, res)
	})

	srv.WS().On("rebac.expand", func(c *rawunified.WSContext) error {
		var req struct {
			TenantID     string `json:"tenant_id,omitempty"`
			ResourceType string `json:"resource_type"`
			ResourceID   string `json:"resource_id"`
			Relation     string `json:"relation"`
		}
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		tree, err := app.ReBAC.Expand(c.Context(), req.TenantID, req.ResourceType, req.ResourceID, req.Relation)
		if err != nil {
			return c.ReplyError(400, "REBAC_EXPAND_FAILED", err.Error())
		}
		return c.Reply(200, tree)
	})

	srv.WS().On("rebac.lookup_resources", func(c *rawunified.WSContext) error {
		var req access.LookupResourcesRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		res, err := app.ReBAC.LookupResources(c.Context(), req)
		if err != nil {
			return c.ReplyError(400, "REBAC_LOOKUP_RESOURCES_FAILED", err.Error())
		}
		return c.Reply(200, res)
	})

	srv.WS().On("rebac.lookup_subjects", func(c *rawunified.WSContext) error {
		var req access.LookupSubjectsRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		res, err := app.ReBAC.LookupSubjects(c.Context(), req)
		if err != nil {
			return c.ReplyError(400, "REBAC_LOOKUP_SUBJECTS_FAILED", err.Error())
		}
		return c.Reply(200, res)
	})

	// TCP Envelope v1 routes
	srv.TCP().Route("REBAC.SCHEMA.SET", func(c *rawunified.TCPContext) error {
		var req ReBACDSLSchemaRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		schema, err := app.ReBAC.DefineDSLSchema(c.Context(), req)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, map[string]any{"status": "ok", "schema": schema})
	})

	srv.TCP().Route("REBAC.TUPLE.WRITE", func(c *rawunified.TCPContext) error {
		var req ReBACTupleWriteRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		written, err := app.ReBAC.handleTupleWriteRequest(c.Context(), req)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, map[string]any{"status": "written", "tuples": written, "count": len(written)})
	})

	srv.TCP().Route("REBAC.TUPLE.DELETE", func(c *rawunified.TCPContext) error {
		var req ReBACTupleWriteRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		deleted, err := app.ReBAC.handleTupleDeleteRequest(c.Context(), req)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, map[string]any{"status": "deleted", "deleted": deleted})
	})

	srv.TCP().Route("REBAC.TUPLE.LIST", func(c *rawunified.TCPContext) error {
		var filter store.ReBACTupleFilter
		if len(c.Envelope.Payload) > 0 {
			_ = c.Bind(&filter)
		}
		tuples, err := app.ReBAC.ListTuples(c.Context(), filter)
		if err != nil {
			return c.ReplyString(403, err.Error())
		}
		return c.ReplyJSON(200, map[string]any{"tuples": tuples, "count": len(tuples)})
	})

	srv.TCP().Route("REBAC.CHECK", func(c *rawunified.TCPContext) error {
		var req access.CheckRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		res, err := app.ReBAC.Check(c.Context(), req)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, res)
	})

	srv.TCP().Route("REBAC.EXPAND", func(c *rawunified.TCPContext) error {
		var req struct {
			TenantID     string `json:"tenant_id,omitempty"`
			ResourceType string `json:"resource_type"`
			ResourceID   string `json:"resource_id"`
			Relation     string `json:"relation"`
		}
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		tree, err := app.ReBAC.Expand(c.Context(), req.TenantID, req.ResourceType, req.ResourceID, req.Relation)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, tree)
	})

	srv.TCP().Route("REBAC.LOOKUP.RESOURCES", func(c *rawunified.TCPContext) error {
		var req access.LookupResourcesRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		res, err := app.ReBAC.LookupResources(c.Context(), req)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, res)
	})

	srv.TCP().Route("REBAC.LOOKUP.SUBJECTS", func(c *rawunified.TCPContext) error {
		var req access.LookupSubjectsRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		res, err := app.ReBAC.LookupSubjects(c.Context(), req)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, res)
	})

	// UDP Envelope v1 routes
	srv.UDP().Route("REBAC.TUPLE.WRITE", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req ReBACTupleWriteRequest
		if err := c.BindJSON(&req); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		written, err := app.ReBAC.handleTupleWriteRequest(c.Context(), req)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{"status": "written", "tuples": written, "count": len(written)})
	})

	srv.UDP().Route("REBAC.TUPLE.DELETE", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req ReBACTupleWriteRequest
		if err := c.BindJSON(&req); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		deleted, err := app.ReBAC.handleTupleDeleteRequest(c.Context(), req)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{"status": "deleted", "deleted": deleted})
	})

	srv.UDP().Route("REBAC.TUPLE.LIST", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var filter store.ReBACTupleFilter
		if len(c.Payload) > 0 {
			_ = c.BindJSON(&filter)
		}
		tuples, err := app.ReBAC.ListTuples(c.Context(), filter)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeUnauthorized, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{"tuples": tuples, "count": len(tuples)})
	})

	srv.UDP().Route("REBAC.CHECK", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req access.CheckRequest
		if err := c.BindJSON(&req); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		res, err := app.ReBAC.Check(c.Context(), req)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, res)
	})

	srv.UDP().Route("REBAC.EXPAND", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req struct {
			TenantID     string `json:"tenant_id,omitempty"`
			ResourceType string `json:"resource_type"`
			ResourceID   string `json:"resource_id"`
			Relation     string `json:"relation"`
		}
		if err := c.BindJSON(&req); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		tree, err := app.ReBAC.Expand(c.Context(), req.TenantID, req.ResourceType, req.ResourceID, req.Relation)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, tree)
	})

	srv.UDP().Route("REBAC.LOOKUP.RESOURCES", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req access.LookupResourcesRequest
		if err := c.BindJSON(&req); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		res, err := app.ReBAC.LookupResources(c.Context(), req)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, res)
	})

	srv.UDP().Route("REBAC.LOOKUP.SUBJECTS", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req access.LookupSubjectsRequest
		if err := c.BindJSON(&req); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		res, err := app.ReBAC.LookupSubjects(c.Context(), req)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, res)
	})
}

// ============================================================================
// Conversion Helpers between store ReBAC records and access Zanzibar types
// ============================================================================

func accessTupleToStoreTuple(t access.RelationshipTuple) store.ReBACTupleRecord {
	rec := store.ReBACTupleRecord{
		TenantID:        access.NormalizeTenant(t.TenantID),
		ResourceType:    strings.TrimSpace(t.ResourceType),
		ResourceID:      strings.TrimSpace(t.ResourceID),
		Relation:        strings.TrimSpace(t.Relation),
		SubjectType:     strings.TrimSpace(t.SubjectType),
		SubjectID:       strings.TrimSpace(t.SubjectID),
		SubjectRelation: strings.TrimSpace(t.SubjectRelation),
		Condition:       strings.TrimSpace(t.Condition),
	}
	rec.TupleString = rec.FormatTupleString()
	rec.ID = rec.DeterministicID()
	return rec
}

func storeTupleToAccessTuple(rec store.ReBACTupleRecord) access.RelationshipTuple {
	return access.RelationshipTuple{
		TenantID:        access.NormalizeTenant(rec.TenantID),
		ResourceType:    strings.TrimSpace(rec.ResourceType),
		ResourceID:      strings.TrimSpace(rec.ResourceID),
		Relation:        strings.TrimSpace(rec.Relation),
		SubjectType:     strings.TrimSpace(rec.SubjectType),
		SubjectID:       strings.TrimSpace(rec.SubjectID),
		SubjectRelation: strings.TrimSpace(rec.SubjectRelation),
		Condition:       strings.TrimSpace(rec.Condition),
	}
}

func accessRewriteToStoreRewrite(r access.RewriteRule) store.ReBACRewriteRule {
	out := store.ReBACRewriteRule{
		Op:                      string(r.Op),
		Relation:                r.Relation,
		TuplesetRelation:        r.TuplesetRelation,
		ComputedUsersetRelation: r.ComputedUsersetRelation,
	}
	if len(r.Children) > 0 {
		out.Children = make([]store.ReBACRewriteRule, len(r.Children))
		for i, ch := range r.Children {
			out.Children[i] = accessRewriteToStoreRewrite(ch)
		}
	}
	if r.Base != nil {
		b := accessRewriteToStoreRewrite(*r.Base)
		out.Base = &b
	}
	if r.Subtract != nil {
		s := accessRewriteToStoreRewrite(*r.Subtract)
		out.Subtract = &s
	}
	return out
}

func storeRewriteToAccessRewrite(r store.ReBACRewriteRule) access.RewriteRule {
	out := access.RewriteRule{
		Op:                      access.RewriteOp(r.Op),
		Relation:                r.Relation,
		TuplesetRelation:        r.TuplesetRelation,
		ComputedUsersetRelation: r.ComputedUsersetRelation,
	}
	if len(r.Children) > 0 {
		out.Children = make([]access.RewriteRule, len(r.Children))
		for i, ch := range r.Children {
			out.Children[i] = storeRewriteToAccessRewrite(ch)
		}
	}
	if r.Base != nil {
		b := storeRewriteToAccessRewrite(*r.Base)
		out.Base = &b
	}
	if r.Subtract != nil {
		s := storeRewriteToAccessRewrite(*r.Subtract)
		out.Subtract = &s
	}
	return out
}

func accessSchemaToStoreSchema(tenantID string, s access.RelationSchema) store.ReBACSchemaRecord {
	rec := store.ReBACSchemaRecord{
		TenantID:            access.NormalizeTenant(tenantID),
		ResourceType:        strings.TrimSpace(s.ResourceType),
		RelationPermissions: s.RelationPermissions,
		ParentRelations:     s.ParentRelations,
	}
	if len(s.Relations) > 0 {
		rec.Relations = make(map[string]store.ReBACRewriteRule, len(s.Relations))
		for k, v := range s.Relations {
			rec.Relations[k] = accessRewriteToStoreRewrite(v)
		}
	}
	if len(s.ComputedPermissions) > 0 {
		rec.ComputedPermissions = make(map[string]store.ReBACRewriteRule, len(s.ComputedPermissions))
		for k, v := range s.ComputedPermissions {
			rec.ComputedPermissions[k] = accessRewriteToStoreRewrite(v)
		}
	}
	return rec
}

func storeSchemaToAccessSchema(rec store.ReBACSchemaRecord) access.RelationSchema {
	out := access.RelationSchema{
		ResourceType:        strings.TrimSpace(rec.ResourceType),
		RelationPermissions: rec.RelationPermissions,
		ParentRelations:     rec.ParentRelations,
	}
	if len(rec.Relations) > 0 {
		out.Relations = make(map[string]access.RewriteRule, len(rec.Relations))
		for k, v := range rec.Relations {
			out.Relations[k] = storeRewriteToAccessRewrite(v)
		}
	}
	if len(rec.ComputedPermissions) > 0 {
		out.ComputedPermissions = make(map[string]access.RewriteRule, len(rec.ComputedPermissions))
		for k, v := range rec.ComputedPermissions {
			out.ComputedPermissions[k] = storeRewriteToAccessRewrite(v)
		}
	}
	return out
}
