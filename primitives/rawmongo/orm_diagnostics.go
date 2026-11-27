package rawmongo

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
)

type queryTrackerContextKey struct{}
type preloadMarkerContextKey struct{}

// RelationLoadSummary records execution details for a single eager or on-demand relationship load.
type RelationLoadSummary struct {
	Relation         string `json:"relation"`
	Kind             string `json:"kind"`
	TargetCollection string `json:"target_collection"`
	KeyCount         int    `json:"key_count"`
	BatchCount       int    `json:"batch_count"`
	LoadedCount      int    `json:"loaded_count"`
	WithTrashed      bool   `json:"with_trashed"`
}

// QueryCommandRecord records a single executed MongoDB data command observed by QueryTracker.
type QueryCommandRecord struct {
	Command    string `json:"command"`
	Collection string `json:"collection"`
	IsPreload  bool   `json:"is_preload"`
}

// QueryTracker records executed data commands, preload queries, and relationship load summaries
// across a context, and optionally enforces hard query and preload budgets (returning ErrQueryBudgetExceeded).
type QueryTracker struct {
	mu                sync.Mutex
	hasQueryBudget    bool
	maxQueries        int
	hasPreloadBudget  bool
	maxPreloadQueries int
	queryCount        int
	preloadQueryCount int
	commands          []QueryCommandRecord
	relations         []RelationLoadSummary
}

// NewQueryTracker creates a new unbounded *QueryTracker for recording query counts and relation loads.
func NewQueryTracker() *QueryTracker {
	return &QueryTracker{}
}

// WithQueryTracker binds qt to ctx.
func WithQueryTracker(ctx context.Context, qt *QueryTracker) context.Context {
	if qt == nil {
		return ctx
	}
	return context.WithValue(ctx, queryTrackerContextKey{}, qt)
}

// QueryTrackerFromContext extracts the *QueryTracker bound to ctx, or nil if none is present.
func QueryTrackerFromContext(ctx context.Context) *QueryTracker {
	if ctx == nil {
		return nil
	}
	qt, _ := ctx.Value(queryTrackerContextKey{}).(*QueryTracker)
	return qt
}

// WithQueryBudget attaches (or updates) a *QueryTracker on ctx enforcing at most maxQueries total
// data commands before returning ErrQueryBudgetExceeded.
func WithQueryBudget(ctx context.Context, maxQueries int) (context.Context, *QueryTracker) {
	if maxQueries < 0 {
		maxQueries = 0
	}
	if existing := QueryTrackerFromContext(ctx); existing != nil {
		existing.mu.Lock()
		existing.hasQueryBudget = true
		existing.maxQueries = maxQueries
		existing.mu.Unlock()
		return ctx, existing
	}
	qt := &QueryTracker{
		hasQueryBudget: true,
		maxQueries:     maxQueries,
	}
	return WithQueryTracker(ctx, qt), qt
}

// WithPreloadBudget attaches (or updates) a *QueryTracker on ctx enforcing at most maxPreloadQueries
// relationship preload queries before returning ErrQueryBudgetExceeded.
func WithPreloadBudget(ctx context.Context, maxPreloadQueries int) (context.Context, *QueryTracker) {
	if maxPreloadQueries < 0 {
		maxPreloadQueries = 0
	}
	if existing := QueryTrackerFromContext(ctx); existing != nil {
		existing.mu.Lock()
		existing.hasPreloadBudget = true
		existing.maxPreloadQueries = maxPreloadQueries
		existing.mu.Unlock()
		return ctx, existing
	}
	qt := &QueryTracker{
		hasPreloadBudget:  true,
		maxPreloadQueries: maxPreloadQueries,
	}
	return WithQueryTracker(ctx, qt), qt
}

func withPreloadContext(ctx context.Context) context.Context {
	if isPreloadContext(ctx) {
		return ctx
	}
	return context.WithValue(ctx, preloadMarkerContextKey{}, true)
}

func isPreloadContext(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	b, _ := ctx.Value(preloadMarkerContextKey{}).(bool)
	return b
}

func isTrackedDataCommand(cmdName string) bool {
	switch cmdName {
	case "find", "aggregate", "insert", "update", "delete", "findAndModify", "count", "distinct":
		return true
	default:
		return false
	}
}

func checkAndRecordQueryTracker(ctx context.Context, cmdName string, cmd D) error {
	if !isTrackedDataCommand(cmdName) {
		return nil
	}
	qt := QueryTrackerFromContext(ctx)
	if qt == nil {
		return nil
	}
	var collName string
	if len(cmd) > 0 {
		if s, ok := cmd[0].Value.(string); ok {
			collName = s
		}
	}
	return qt.recordCommand(cmdName, collName, isPreloadContext(ctx))
}

func (qt *QueryTracker) recordCommand(cmdName, collName string, isPreload bool) error {
	qt.mu.Lock()
	defer qt.mu.Unlock()

	if qt.hasQueryBudget && qt.queryCount+1 > qt.maxQueries {
		return fmt.Errorf("%w: total query limit %d exceeded on %s (%s)", ErrQueryBudgetExceeded, qt.maxQueries, cmdName, collName)
	}
	if isPreload && qt.hasPreloadBudget && qt.preloadQueryCount+1 > qt.maxPreloadQueries {
		return fmt.Errorf("%w: preload query limit %d exceeded on %s (%s)", ErrQueryBudgetExceeded, qt.maxPreloadQueries, cmdName, collName)
	}

	qt.queryCount++
	if isPreload {
		qt.preloadQueryCount++
	}
	qt.commands = append(qt.commands, QueryCommandRecord{
		Command:    cmdName,
		Collection: collName,
		IsPreload:  isPreload,
	})
	return nil
}

func recordRelationSummary(ctx context.Context, summary RelationLoadSummary) {
	qt := QueryTrackerFromContext(ctx)
	if qt == nil {
		return
	}
	qt.mu.Lock()
	qt.relations = append(qt.relations, summary)
	qt.mu.Unlock()
}

// QueryCount returns the total number of MongoDB data commands recorded so far.
func (qt *QueryTracker) QueryCount() int {
	if qt == nil {
		return 0
	}
	qt.mu.Lock()
	defer qt.mu.Unlock()
	return qt.queryCount
}

// PreloadQueryCount returns the number of relationship preload queries recorded so far.
func (qt *QueryTracker) PreloadQueryCount() int {
	if qt == nil {
		return 0
	}
	qt.mu.Lock()
	defer qt.mu.Unlock()
	return qt.preloadQueryCount
}

// MaxQueries returns the configured total query budget (-1 if unset).
func (qt *QueryTracker) MaxQueries() int {
	if qt == nil {
		return -1
	}
	qt.mu.Lock()
	defer qt.mu.Unlock()
	if !qt.hasQueryBudget {
		return -1
	}
	return qt.maxQueries
}

// MaxPreloadQueries returns the configured preload query budget (-1 if unset).
func (qt *QueryTracker) MaxPreloadQueries() int {
	if qt == nil {
		return -1
	}
	qt.mu.Lock()
	defer qt.mu.Unlock()
	if !qt.hasPreloadBudget {
		return -1
	}
	return qt.maxPreloadQueries
}

// Commands returns a snapshot of all recorded data commands.
func (qt *QueryTracker) Commands() []QueryCommandRecord {
	if qt == nil {
		return nil
	}
	qt.mu.Lock()
	defer qt.mu.Unlock()
	return slices.Clone(qt.commands)
}

// RelationLoads returns a snapshot of all recorded relationship load summaries.
func (qt *QueryTracker) RelationLoads() []RelationLoadSummary {
	if qt == nil {
		return nil
	}
	qt.mu.Lock()
	defer qt.mu.Unlock()
	return slices.Clone(qt.relations)
}

// Reset clears recorded counts, commands, and relation summaries while keeping configured budgets.
func (qt *QueryTracker) Reset() {
	if qt == nil {
		return
	}
	qt.mu.Lock()
	qt.queryCount = 0
	qt.preloadQueryCount = 0
	qt.commands = nil
	qt.relations = nil
	qt.mu.Unlock()
}

// RelationPlan describes how a single requested relationship will be loaded by a ModelQuery.
type RelationPlan struct {
	Relation         string `json:"relation"`
	Kind             string `json:"kind"`
	Strategy         string `json:"strategy"` // "batch_in" or "lookup_pipeline"
	TargetCollection string `json:"target_collection"`
	LocalKey         string `json:"local_key,omitempty"`
	ForeignKey       string `json:"foreign_key,omitempty"`
	BatchSize        int    `json:"batch_size,omitempty"`
	WithTrashed      bool   `json:"with_trashed"`
	LookupStages     []D    `json:"lookup_stages,omitempty"`
}

// QueryPlan represents the offline-compiled execution plan of a ModelQuery[T] without hitting the network.
type QueryPlan struct {
	Collection        string         `json:"collection"`
	Operation         string         `json:"operation"` // "find" or "aggregate"
	Filter            D              `json:"filter"`
	Projection        D              `json:"projection,omitempty"`
	Sort              D              `json:"sort,omitempty"`
	Limit             int64          `json:"limit"`
	Skip              int64          `json:"skip"`
	Hint              any            `json:"hint,omitempty"`
	PartialProjection bool           `json:"partial_projection"`
	TenantField       string         `json:"tenant_field,omitempty"`
	TenantID          any            `json:"tenant_id,omitempty"`
	SoftDeleteMode    string         `json:"soft_delete_mode"` // "none", "exclude_trashed", "with_trashed", "only_trashed"
	AllowUnrestricted bool           `json:"allow_unrestricted"`
	Pipeline          []D            `json:"pipeline,omitempty"`
	Relations         []RelationPlan `json:"relations,omitempty"`
}

// InspectPlan compiles mq offline (without mutating mq or executing network commands) and returns
// its BSON filter, projection, sort, limit/skip, tenant/soft-delete mode, and relation load strategies.
func (mq *ModelQuery[T]) InspectPlan() (*QueryPlan, error) {
	q := mq.Clone()
	filterDoc, err := q.buildEffectiveFilter()
	if err != nil {
		return nil, err
	}

	sdMode := "none"
	if q.meta != nil && q.meta.SoftDeleteField != nil {
		switch {
		case q.onlyTrashed:
			sdMode = "only_trashed"
		case q.withTrashed:
			sdMode = "with_trashed"
		default:
			sdMode = "exclude_trashed"
		}
	}

	plan := &QueryPlan{
		Collection:        q.collName,
		Operation:         "find",
		Filter:            cloneBSONDoc(filterDoc),
		Projection:        cloneBSONDoc(q.projection),
		Sort:              cloneBSONDoc(q.sort),
		Limit:             q.limit,
		Skip:              q.skip,
		Hint:              cloneBSONElemValue(q.hint),
		PartialProjection: q.isPartialProjection(),
		SoftDeleteMode:    sdMode,
		AllowUnrestricted: q.allowUnrestricted,
	}
	if q.hasTenant {
		plan.TenantField = q.tenantField
		plan.TenantID = cloneBSONElemValue(q.tenantID)
	}

	if len(q.lookups) > 0 {
		plan.Operation = "aggregate"
		pb := NewPipeline()
		if len(filterDoc) > 0 {
			pb.Match(filterDoc)
		}
		if len(q.sort) > 0 {
			pb.Sort(cloneBSONDoc(q.sort))
		}
		if q.skip > 0 {
			pb.Skip(q.skip)
		}
		if q.limit > 0 {
			pb.Limit(q.limit)
		}
		lookupStages, err := q.buildLookupStages()
		if err != nil {
			return nil, err
		}
		for _, st := range lookupStages {
			pb.Stage(st)
		}
		if len(q.projection) > 0 {
			pb.Project(cloneBSONDoc(q.projection))
		}
		plan.Pipeline = pb.Stages()

		for _, relName := range q.lookups {
			relField := findRelationField(q.meta, relName)
			if relField == nil {
				return nil, fmt.Errorf("%w: unknown relationship %q on model %s", ErrInvalidRelationship, relName, q.meta.StructType.Name())
			}
			targetMeta, _, _, err := resolveRelationTargetMeta(relField)
			if err != nil {
				return nil, err
			}
			fromColl := targetMeta.CollectionName
			if relField.RelTargetColl != "" {
				fromColl = relField.RelTargetColl
			}
			localKey, foreignKey := resolveLookupRelationFields(q.meta, relField, targetMeta, fromColl)
			subQ := q.Clone()
			subQ.lookups = []string{relName}
			relStages, _ := subQ.buildLookupStages()
			plan.Relations = append(plan.Relations, RelationPlan{
				Relation:         relName,
				Kind:             string(relField.RelKind),
				Strategy:         "lookup_pipeline",
				TargetCollection: fromColl,
				LocalKey:         localKey,
				ForeignKey:       foreignKey,
				WithTrashed:      true,
				LookupStages:     relStages,
			})
		}
	}

	if len(q.preloads) > 0 {
		rels, err := inspectBatchPreloadPlans(q.meta, q.preloads, "", q.effectivePreloadBatchSize(), q.withTrashed)
		if err != nil {
			return nil, err
		}
		plan.Relations = append(plan.Relations, rels...)
	}

	return plan, nil
}

func inspectBatchPreloadPlans(parentMeta *modelMeta, relations []string, prefix string, batchSize int, withTrashed bool) ([]RelationPlan, error) {
	if parentMeta == nil || len(relations) == 0 {
		return nil, nil
	}
	var topOrder []string
	nestedMap := make(map[string][]string)
	seenTop := make(map[string]bool)

	for _, rel := range relations {
		top := rel
		sub := ""
		if dot := strings.IndexByte(rel, '.'); dot >= 0 {
			top = strings.TrimSpace(rel[:dot])
			sub = strings.TrimSpace(rel[dot+1:])
		}
		if top == "" {
			continue
		}
		if !seenTop[top] {
			seenTop[top] = true
			topOrder = append(topOrder, top)
		}
		if sub != "" {
			nestedMap[top] = append(nestedMap[top], sub)
		}
	}

	var plans []RelationPlan
	for _, relName := range topOrder {
		fullRel := relName
		if prefix != "" {
			fullRel = prefix + "." + relName
		}
		if fm, ok := parentMeta.ByStructName[relName]; ok && fm.RelKind == relEmbedded {
			plans = append(plans, RelationPlan{
				Relation: fullRel,
				Kind:     string(relEmbedded),
				Strategy: "embedded_inline",
			})
			continue
		}
		if fm, ok := parentMeta.ByBSONName[relName]; ok && fm.RelKind == relEmbedded {
			plans = append(plans, RelationPlan{
				Relation: fullRel,
				Kind:     string(relEmbedded),
				Strategy: "embedded_inline",
			})
			continue
		}

		relField := findRelationField(parentMeta, relName)
		if relField == nil {
			return nil, fmt.Errorf("%w: unknown relationship %q on model %s", ErrInvalidRelationship, relName, parentMeta.StructType.Name())
		}
		targetMeta, _, _, err := resolveRelationTargetMeta(relField)
		if err != nil {
			return nil, err
		}
		targetColl := targetMeta.CollectionName
		if relField.RelTargetColl != "" {
			targetColl = relField.RelTargetColl
		}
		localKey, foreignKey := resolveLookupRelationFields(parentMeta, relField, targetMeta, targetColl)
		plans = append(plans, RelationPlan{
			Relation:         fullRel,
			Kind:             string(relField.RelKind),
			Strategy:         "batch_in",
			TargetCollection: targetColl,
			LocalKey:         localKey,
			ForeignKey:       foreignKey,
			BatchSize:        batchSize,
			WithTrashed:      withTrashed,
		})

		if subs := nestedMap[relName]; len(subs) > 0 {
			childPlans, err := inspectBatchPreloadPlans(targetMeta, subs, fullRel, batchSize, withTrashed)
			if err != nil {
				return nil, err
			}
			plans = append(plans, childPlans...)
		}
	}
	return plans, nil
}

// ExplainResult summarizes the MongoDB query execution plan and ORM preload cost for a query.
type ExplainResult struct {
	Namespace           string   `json:"namespace"`
	Collection          string   `json:"collection"`
	Operation           string   `json:"operation"`
	WinningStage        string   `json:"winning_stage"`
	IndexUsed           bool     `json:"index_used"`
	FullCollectionScan  bool     `json:"full_collection_scan"`
	IndexName           string   `json:"index_name,omitempty"`
	IndexKeyPattern     D        `json:"index_key_pattern,omitempty"`
	NReturned           int64    `json:"n_returned"`
	TotalKeysExamined   int64    `json:"total_keys_examined"`
	TotalDocsExamined   int64    `json:"total_docs_examined"`
	ExecutionTimeMillis int64    `json:"execution_time_millis"`
	PreloadRelations    []string `json:"preload_relations,omitempty"`
	LookupRelations     []string `json:"lookup_relations,omitempty"`
	EstimatedQueries    int      `json:"estimated_queries"`
	Raw                 Raw      `json:"-"`
}

// ExplainFind executes MongoDB `explain` (verbosity: "executionStats") for a Find query on c
// and returns a structured ExplainResult.
func (c *Collection) ExplainFind(ctx context.Context, filter any, opts ...FindOptions) (*ExplainResult, error) {
	lim := c.db.client.opts.Limits
	reg := c.db.client.opts.Registry
	filterRaw, err := toBSONDoc(filter, lim, reg)
	if err != nil {
		return nil, err
	}

	findCmd := D{
		{Key: "find", Value: c.name},
		{Key: "filter", Value: filterRaw},
	}
	if len(opts) > 0 {
		o := opts[0]
		if o.Sort != nil {
			sRaw, err := toBSONDoc(o.Sort, lim, reg)
			if err != nil {
				return nil, err
			}
			findCmd = append(findCmd, E{Key: "sort", Value: sRaw})
		}
		if o.Projection != nil {
			pRaw, err := toBSONDoc(o.Projection, lim, reg)
			if err != nil {
				return nil, err
			}
			findCmd = append(findCmd, E{Key: "projection", Value: pRaw})
		}
		if o.Limit > 0 {
			findCmd = append(findCmd, E{Key: "limit", Value: o.Limit})
		} else if o.Limit < 0 {
			findCmd = append(findCmd, E{Key: "limit", Value: -o.Limit}, E{Key: "singleBatch", Value: true})
		}
		if o.Skip > 0 {
			findCmd = append(findCmd, E{Key: "skip", Value: o.Skip})
		}
		if o.Hint != nil {
			if s, ok := o.Hint.(string); ok {
				findCmd = append(findCmd, E{Key: "hint", Value: s})
			} else {
				hRaw, err := toBSONDoc(o.Hint, lim, reg)
				if err != nil {
					return nil, err
				}
				findCmd = append(findCmd, E{Key: "hint", Value: hRaw})
			}
		}
		if o.Collation != nil {
			cRaw, err := MarshalWithOptions(o.Collation, lim, reg)
			if err != nil {
				return nil, err
			}
			findCmd = append(findCmd, E{Key: "collation", Value: Raw(cRaw)})
		}
	}

	explainCmd := D{
		{Key: "explain", Value: findCmd},
		{Key: "verbosity", Value: "executionStats"},
	}
	rawReply, err := c.db.RunCommand(ctx, explainCmd).Raw()
	if err != nil {
		return nil, err
	}
	return parseExplainReply(c.db.name+"."+c.name, c.name, "find", rawReply, lim, reg)
}

// Explain inspects the server query execution plan and ORM eager-loading plan for mq without mutating mq.
func (mq *ModelQuery[T]) Explain(ctx context.Context) (*ExplainResult, error) {
	q := mq.Clone()
	ctx = q.effectiveContext(ctx)
	filterDoc, err := q.buildEffectiveFilter()
	if err != nil {
		return nil, err
	}
	coll := q.db.Collection(q.collName)

	if len(q.lookups) > 0 {
		pb := NewPipeline()
		if len(filterDoc) > 0 {
			pb.Match(filterDoc)
		}
		if len(q.sort) > 0 {
			pb.Sort(cloneBSONDoc(q.sort))
		}
		if q.skip > 0 {
			pb.Skip(q.skip)
		}
		if q.limit > 0 {
			pb.Limit(q.limit)
		}
		lookupStages, err := q.buildLookupStages()
		if err != nil {
			return nil, err
		}
		for _, st := range lookupStages {
			pb.Stage(st)
		}
		if len(q.projection) > 0 {
			pb.Project(cloneBSONDoc(q.projection))
		}
		aggCmd := D{
			{Key: "aggregate", Value: q.collName},
			{Key: "pipeline", Value: pb.Stages()},
			{Key: "cursor", Value: D{}},
		}
		if q.hint != nil {
			aggCmd = append(aggCmd, E{Key: "hint", Value: q.hint})
		}
		explainCmd := D{
			{Key: "explain", Value: aggCmd},
			{Key: "verbosity", Value: "executionStats"},
		}
		rawReply, err := q.db.RunCommand(ctx, explainCmd).Raw()
		if err != nil {
			return nil, err
		}
		res, err := parseExplainReply(
			q.db.name+"."+q.collName,
			q.collName,
			"aggregate",
			rawReply,
			q.db.client.opts.Limits,
			q.db.client.opts.Registry,
		)
		if err != nil {
			return nil, err
		}
		res.PreloadRelations = slices.Clone(q.preloads)
		res.LookupRelations = slices.Clone(q.lookups)
		res.EstimatedQueries = 1 + len(q.preloads)
		return res, nil
	}

	findOpts := FindOptions{
		Limit:     q.limit,
		Skip:      q.skip,
		Hint:      q.hint,
		Collation: q.collation,
	}
	if len(q.sort) > 0 {
		findOpts.Sort = cloneBSONDoc(q.sort)
	}
	if len(q.projection) > 0 {
		findOpts.Projection = cloneBSONDoc(q.projection)
	}
	res, err := coll.ExplainFind(ctx, filterDoc, findOpts)
	if err != nil {
		return nil, err
	}
	res.PreloadRelations = slices.Clone(q.preloads)
	res.LookupRelations = slices.Clone(q.lookups)
	res.EstimatedQueries = 1 + len(q.preloads)
	return res, nil
}

func parseExplainReply(defaultNS, collName, op string, rawReply Raw, lim Limits, reg *Registry) (*ExplainResult, error) {
	var doc D
	if err := UnmarshalWithOptions(rawReply, &doc, lim, reg); err != nil {
		return nil, err
	}

	res := &ExplainResult{
		Namespace:        defaultNS,
		Collection:       collName,
		Operation:        op,
		EstimatedQueries: 1,
		Raw:              rawReply.Clone(),
	}

	qpDoc, hasQP := lookupSubDoc(doc, "queryPlanner")
	esDoc, hasES := lookupSubDoc(doc, "executionStats")
	if !hasQP {
		if stagesVal, ok := doc.Lookup("stages"); ok {
			if stagesArr, ok := stagesVal.(A); ok && len(stagesArr) > 0 {
				if firstStage, ok := stagesArr[0].(D); ok {
					if curDoc, ok := lookupSubDoc(firstStage, "$cursor"); ok {
						qpDoc, hasQP = lookupSubDoc(curDoc, "queryPlanner")
						esDoc, hasES = lookupSubDoc(curDoc, "executionStats")
					}
				}
			}
		}
	}

	if hasQP {
		if nsVal, ok := qpDoc.Lookup("namespace"); ok {
			if s, isStr := nsVal.(string); isStr && s != "" {
				res.Namespace = s
			}
		}
		if wpDoc, ok := lookupSubDoc(qpDoc, "winningPlan"); ok {
			inspectExplainStage(wpDoc, res)
		}
	}
	if hasES {
		if v, ok := esDoc.Lookup("nReturned"); ok {
			res.NReturned = explainAsInt64(v)
		}
		if v, ok := esDoc.Lookup("totalKeysExamined"); ok {
			res.TotalKeysExamined = explainAsInt64(v)
		}
		if v, ok := esDoc.Lookup("totalDocsExamined"); ok {
			res.TotalDocsExamined = explainAsInt64(v)
		}
		if v, ok := esDoc.Lookup("executionTimeMillis"); ok {
			res.ExecutionTimeMillis = explainAsInt64(v)
		}
	}

	if res.WinningStage == "" {
		res.WinningStage = "UNKNOWN"
	}
	res.FullCollectionScan = !res.IndexUsed && (res.WinningStage == "COLLSCAN" || strings.Contains(res.WinningStage, "SCAN"))
	return res, nil
}

func inspectExplainStage(stageDoc D, res *ExplainResult) {
	if stageVal, ok := stageDoc.Lookup("stage"); ok {
		if st, isStr := stageVal.(string); isStr && st != "" {
			if res.WinningStage == "" || isLeafAccessStage(st) {
				res.WinningStage = st
			}
			switch st {
			case "IXSCAN", "IDHACK", "EXPRESS_IXSCAN", "COUNT_SCAN", "DISTINCT_SCAN", "TEXT_MATCH", "GEO_NEAR_2DSPHERE", "GEO_NEAR_2D":
				res.IndexUsed = true
			case "COLLSCAN":
				res.FullCollectionScan = true
			}
		}
	}
	if idxVal, ok := stageDoc.Lookup("indexName"); ok {
		if idxStr, isStr := idxVal.(string); isStr && idxStr != "" {
			res.IndexUsed = true
			res.IndexName = idxStr
		}
	}
	if kpDoc, ok := lookupSubDoc(stageDoc, "keyPattern"); ok && len(kpDoc) > 0 {
		res.IndexKeyPattern = cloneBSONDoc(kpDoc)
	}

	if qpSub, ok := lookupSubDoc(stageDoc, "queryPlan"); ok {
		inspectExplainStage(qpSub, res)
	}
	if inSub, ok := lookupSubDoc(stageDoc, "inputStage"); ok {
		inspectExplainStage(inSub, res)
	}
	if insVal, ok := stageDoc.Lookup("inputStages"); ok {
		if arr, isArr := insVal.(A); isArr {
			for _, item := range arr {
				if sub, isD := item.(D); isD {
					inspectExplainStage(sub, res)
				}
			}
		}
	}
}

func isLeafAccessStage(stage string) bool {
	switch stage {
	case "IXSCAN", "IDHACK", "EXPRESS_IXSCAN", "COLLSCAN", "COUNT_SCAN", "DISTINCT_SCAN":
		return true
	default:
		return false
	}
}

func lookupSubDoc(d D, key string) (D, bool) {
	v, ok := d.Lookup(key)
	if !ok {
		return nil, false
	}
	sub, isD := v.(D)
	return sub, isD
}

func explainAsInt64(v any) int64 {
	switch n := v.(type) {
	case int:
		return int64(n)
	case int32:
		return int64(n)
	case int64:
		return n
	case float64:
		return int64(n)
	default:
		return 0
	}
}
