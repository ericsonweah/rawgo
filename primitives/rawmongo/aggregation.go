package rawmongo

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// AggregateOptions configures Collection.Aggregate and Database.Aggregate.
type AggregateOptions struct {
	AllowDiskUse             bool
	BatchSize                int32
	BypassDocumentValidation bool
	Collation                *Collation
	MaxTime                  time.Duration
	Hint                     any
	Comment                  string
	Let                      any
	ReadPreference           *ReadPreference
	ReadConcern              *ReadConcern
}

// PipelineFragment is a reusable aggregation stage transformation function.
type PipelineFragment func(p *PipelineBuilder) *PipelineBuilder

// LookupStage configures a MongoDB $lookup stage (equality join or correlated/uncorrelated sub-pipeline).
type LookupStage struct {
	From         string
	LocalField   string
	ForeignField string
	Let          D
	Pipeline     []D
	As           string
}

// GraphLookupStage configures a recursive MongoDB $graphLookup stage.
type GraphLookupStage struct {
	From                    string
	StartWith               any
	ConnectFromField        string
	ConnectToField          string
	As                      string
	MaxDepth                *int
	DepthField              string
	RestrictSearchWithMatch any
}

// BucketStage configures a MongoDB $bucket aggregation stage.
type BucketStage struct {
	GroupBy    any
	Boundaries []any
	Default    any
	Output     D
}

// BucketAutoStage configures a MongoDB $bucketAuto aggregation stage.
type BucketAutoStage struct {
	GroupBy     any
	Buckets     int
	Output      D
	Granularity string
}

// MergeStage configures a MongoDB $merge output stage.
type MergeStage struct {
	Into           any
	On             any
	Let            D
	WhenMatched    any
	WhenNotMatched string
}

// PipelineBuilder constructs validated, composable MongoDB aggregation pipelines.
type PipelineBuilder struct {
	stages []D
}

// NewPipeline creates a new empty *PipelineBuilder.
func NewPipeline(initial ...D) *PipelineBuilder {
	cp := make([]D, len(initial))
	copy(cp, initial)
	return &PipelineBuilder{stages: cp}
}

// Stages returns the slice of BSON stage documents.
func (p *PipelineBuilder) Stages() []D {
	if p == nil {
		return nil
	}
	out := make([]D, len(p.stages))
	copy(out, p.stages)
	return out
}

// Stage appends an arbitrary raw BSON stage document (escape hatch for custom server stages).
func (p *PipelineBuilder) Stage(stage D) *PipelineBuilder {
	p.stages = append(p.stages, stage)
	return p
}

// Fragments applies one or more reusable PipelineFragment functions to p.
func (p *PipelineBuilder) Fragments(fragments ...PipelineFragment) *PipelineBuilder {
	cur := p
	for _, fn := range fragments {
		if fn != nil {
			cur = fn(cur)
		}
	}
	return cur
}

// Match appends a $match stage.
func (p *PipelineBuilder) Match(filter any) *PipelineBuilder {
	if fb, ok := filter.(*FilterBuilder); ok && fb != nil {
		filter = fb.Build()
	} else if fb, ok := filter.(FilterBuilder); ok {
		filter = fb.Build()
	}
	p.stages = append(p.stages, D{{Key: "$match", Value: filter}})
	return p
}

// Project appends a $project stage.
func (p *PipelineBuilder) Project(projection any) *PipelineBuilder {
	p.stages = append(p.stages, D{{Key: "$project", Value: projection}})
	return p
}

// AddFields appends an $addFields stage.
func (p *PipelineBuilder) AddFields(fields any) *PipelineBuilder {
	p.stages = append(p.stages, D{{Key: "$addFields", Value: fields}})
	return p
}

// Set appends a $set stage (alias for $addFields in MongoDB 4.2+).
func (p *PipelineBuilder) Set(fields any) *PipelineBuilder {
	p.stages = append(p.stages, D{{Key: "$set", Value: fields}})
	return p
}

// Unset appends an $unset stage removing the specified field paths.
func (p *PipelineBuilder) Unset(fields ...string) *PipelineBuilder {
	if len(fields) == 1 {
		p.stages = append(p.stages, D{{Key: "$unset", Value: fields[0]}})
		return p
	}
	arr := make(A, len(fields))
	for i, f := range fields {
		arr[i] = f
	}
	p.stages = append(p.stages, D{{Key: "$unset", Value: arr}})
	return p
}

// Group appends a $group stage with `_id: id` and the given accumulator expressions.
func (p *PipelineBuilder) Group(id any, accumulators ...E) *PipelineBuilder {
	spec := make(D, 0, len(accumulators)+1)
	spec = append(spec, E{Key: "_id", Value: id})
	spec = append(spec, accumulators...)
	p.stages = append(p.stages, D{{Key: "$group", Value: spec}})
	return p
}

// Accumulator expression constructors for $group / $bucket stages.
func AccSum(outField string, expr any) E      { return E{Key: outField, Value: D{{Key: "$sum", Value: expr}}} }
func AccAvg(outField string, expr any) E      { return E{Key: outField, Value: D{{Key: "$avg", Value: expr}}} }
func AccMin(outField string, expr any) E      { return E{Key: outField, Value: D{{Key: "$min", Value: expr}}} }
func AccMax(outField string, expr any) E      { return E{Key: outField, Value: D{{Key: "$max", Value: expr}}} }
func AccFirst(outField string, expr any) E    { return E{Key: outField, Value: D{{Key: "$first", Value: expr}}} }
func AccLast(outField string, expr any) E     { return E{Key: outField, Value: D{{Key: "$last", Value: expr}}} }
func AccPush(outField string, expr any) E     { return E{Key: outField, Value: D{{Key: "$push", Value: expr}}} }
func AccAddToSet(outField string, expr any) E { return E{Key: outField, Value: D{{Key: "$addToSet", Value: expr}}} }
func AccCount(outField string) E              { return E{Key: outField, Value: D{{Key: "$sum", Value: int32(1)}}} }

// Sort appends a $sort stage.
func (p *PipelineBuilder) Sort(sortSpec any) *PipelineBuilder {
	p.stages = append(p.stages, D{{Key: "$sort", Value: sortSpec}})
	return p
}

// SortBy appends a single-field $sort stage.
func (p *PipelineBuilder) SortBy(field string, ascending bool) *PipelineBuilder {
	dir := int32(1)
	if !ascending {
		dir = -1
	}
	p.stages = append(p.stages, D{{Key: "$sort", Value: D{{Key: field, Value: dir}}}})
	return p
}

// Limit appends a $limit stage.
func (p *PipelineBuilder) Limit(n int64) *PipelineBuilder {
	p.stages = append(p.stages, D{{Key: "$limit", Value: n}})
	return p
}

// Skip appends a $skip stage.
func (p *PipelineBuilder) Skip(n int64) *PipelineBuilder {
	p.stages = append(p.stages, D{{Key: "$skip", Value: n}})
	return p
}

// Unwind appends an $unwind stage for path (automatically prefixing "$" if omitted).
func (p *PipelineBuilder) Unwind(path string) *PipelineBuilder {
	if !strings.HasPrefix(path, "$") {
		path = "$" + path
	}
	p.stages = append(p.stages, D{{Key: "$unwind", Value: path}})
	return p
}

// UnwindWithOptions appends an $unwind stage with includeArrayIndex and preserveNullAndEmptyArrays.
func (p *PipelineBuilder) UnwindWithOptions(path, includeArrayIndex string, preserveNullAndEmptyArrays bool) *PipelineBuilder {
	if !strings.HasPrefix(path, "$") {
		path = "$" + path
	}
	spec := D{
		{Key: "path", Value: path},
		{Key: "preserveNullAndEmptyArrays", Value: preserveNullAndEmptyArrays},
	}
	if includeArrayIndex != "" {
		spec = append(spec, E{Key: "includeArrayIndex", Value: includeArrayIndex})
	}
	p.stages = append(p.stages, D{{Key: "$unwind", Value: spec}})
	return p
}

// Lookup appends a $lookup join stage.
func (p *PipelineBuilder) Lookup(cfg LookupStage) *PipelineBuilder {
	spec := D{{Key: "from", Value: cfg.From}}
	if cfg.LocalField != "" {
		spec = append(spec, E{Key: "localField", Value: cfg.LocalField})
	}
	if cfg.ForeignField != "" {
		spec = append(spec, E{Key: "foreignField", Value: cfg.ForeignField})
	}
	if len(cfg.Let) > 0 {
		spec = append(spec, E{Key: "let", Value: cfg.Let})
	}
	if len(cfg.Pipeline) > 0 {
		arr := make(A, len(cfg.Pipeline))
		for i, st := range cfg.Pipeline {
			arr[i] = st
		}
		spec = append(spec, E{Key: "pipeline", Value: arr})
	}
	spec = append(spec, E{Key: "as", Value: cfg.As})
	p.stages = append(p.stages, D{{Key: "$lookup", Value: spec}})
	return p
}

// GraphLookup appends a recursive $graphLookup stage.
func (p *PipelineBuilder) GraphLookup(cfg GraphLookupStage) *PipelineBuilder {
	spec := D{
		{Key: "from", Value: cfg.From},
		{Key: "startWith", Value: cfg.StartWith},
		{Key: "connectFromField", Value: cfg.ConnectFromField},
		{Key: "connectToField", Value: cfg.ConnectToField},
		{Key: "as", Value: cfg.As},
	}
	if cfg.MaxDepth != nil {
		spec = append(spec, E{Key: "maxDepth", Value: int32(*cfg.MaxDepth)})
	}
	if cfg.DepthField != "" {
		spec = append(spec, E{Key: "depthField", Value: cfg.DepthField})
	}
	if cfg.RestrictSearchWithMatch != nil {
		spec = append(spec, E{Key: "restrictSearchWithMatch", Value: cfg.RestrictSearchWithMatch})
	}
	p.stages = append(p.stages, D{{Key: "$graphLookup", Value: spec}})
	return p
}

// Facet appends a $facet multi-pipeline stage.
func (p *PipelineBuilder) Facet(facets map[string][]D) *PipelineBuilder {
	spec := make(D, 0, len(facets))
	for name, subStages := range facets {
		arr := make(A, len(subStages))
		for i, st := range subStages {
			arr[i] = st
		}
		spec = append(spec, E{Key: name, Value: arr})
	}
	p.stages = append(p.stages, D{{Key: "$facet", Value: spec}})
	return p
}

// Bucket appends a $bucket stage.
func (p *PipelineBuilder) Bucket(cfg BucketStage) *PipelineBuilder {
	bArr := make(A, len(cfg.Boundaries))
	copy(bArr, cfg.Boundaries)
	spec := D{
		{Key: "groupBy", Value: cfg.GroupBy},
		{Key: "boundaries", Value: bArr},
	}
	if cfg.Default != nil {
		spec = append(spec, E{Key: "default", Value: cfg.Default})
	}
	if len(cfg.Output) > 0 {
		spec = append(spec, E{Key: "output", Value: cfg.Output})
	}
	p.stages = append(p.stages, D{{Key: "$bucket", Value: spec}})
	return p
}

// BucketAuto appends a $bucketAuto stage.
func (p *PipelineBuilder) BucketAuto(cfg BucketAutoStage) *PipelineBuilder {
	spec := D{
		{Key: "groupBy", Value: cfg.GroupBy},
		{Key: "buckets", Value: int32(cfg.Buckets)},
	}
	if len(cfg.Output) > 0 {
		spec = append(spec, E{Key: "output", Value: cfg.Output})
	}
	if cfg.Granularity != "" {
		spec = append(spec, E{Key: "granularity", Value: cfg.Granularity})
	}
	p.stages = append(p.stages, D{{Key: "$bucketAuto", Value: spec}})
	return p
}

// Count appends a $count stage writing the total count into field.
func (p *PipelineBuilder) Count(field string) *PipelineBuilder {
	p.stages = append(p.stages, D{{Key: "$count", Value: field}})
	return p
}

// ReplaceRoot appends a $replaceRoot stage.
func (p *PipelineBuilder) ReplaceRoot(newRoot any) *PipelineBuilder {
	p.stages = append(p.stages, D{{Key: "$replaceRoot", Value: D{{Key: "newRoot", Value: newRoot}}}})
	return p
}

// ReplaceWith appends a $replaceWith stage.
func (p *PipelineBuilder) ReplaceWith(replacement any) *PipelineBuilder {
	p.stages = append(p.stages, D{{Key: "$replaceWith", Value: replacement}})
	return p
}

// Sample appends a $sample stage selecting size random documents.
func (p *PipelineBuilder) Sample(size int64) *PipelineBuilder {
	p.stages = append(p.stages, D{{Key: "$sample", Value: D{{Key: "size", Value: size}}}})
	return p
}

// UnionWith appends a $unionWith stage combining results from coll.
func (p *PipelineBuilder) UnionWith(coll string, subPipeline ...D) *PipelineBuilder {
	if len(subPipeline) == 0 {
		p.stages = append(p.stages, D{{Key: "$unionWith", Value: coll}})
		return p
	}
	arr := make(A, len(subPipeline))
	for i, st := range subPipeline {
		arr[i] = st
	}
	p.stages = append(p.stages, D{{Key: "$unionWith", Value: D{
		{Key: "coll", Value: coll},
		{Key: "pipeline", Value: arr},
	}}})
	return p
}

// Out appends a terminal $out stage writing results to targetColl.
func (p *PipelineBuilder) Out(targetColl string) *PipelineBuilder {
	p.stages = append(p.stages, D{{Key: "$out", Value: targetColl}})
	return p
}

// Merge appends a terminal $merge stage.
func (p *PipelineBuilder) Merge(cfg MergeStage) *PipelineBuilder {
	spec := D{{Key: "into", Value: cfg.Into}}
	if cfg.On != nil {
		spec = append(spec, E{Key: "on", Value: cfg.On})
	}
	if len(cfg.Let) > 0 {
		spec = append(spec, E{Key: "let", Value: cfg.Let})
	}
	if cfg.WhenMatched != nil {
		spec = append(spec, E{Key: "whenMatched", Value: cfg.WhenMatched})
	}
	if cfg.WhenNotMatched != "" {
		spec = append(spec, E{Key: "whenNotMatched", Value: cfg.WhenNotMatched})
	}
	p.stages = append(p.stages, D{{Key: "$merge", Value: spec}})
	return p
}

// Validate checks that the pipeline stages satisfy MongoDB structural rules:
//   - Every stage must be a single-key document whose key starts with '$'.
//   - $changeStream and $geoNear, if present, must be the first stage (index 0).
//   - $out and $merge, if present, must be the final stage.
func (p *PipelineBuilder) Validate() error {
	if p == nil || len(p.stages) == 0 {
		return fmt.Errorf("%w: pipeline cannot be empty", ErrInvalidPipeline)
	}
	for i, st := range p.stages {
		if len(st) != 1 {
			return fmt.Errorf("%w: stage %d must have exactly 1 operator key, got %d", ErrInvalidPipeline, i, len(st))
		}
		op := st[0].Key
		if !strings.HasPrefix(op, "$") {
			return fmt.Errorf("%w: stage %d operator %q must start with '$'", ErrInvalidPipeline, i, op)
		}
		if (op == "$changeStream" || op == "$geoNear") && i != 0 {
			return fmt.Errorf("%w: %s must be the first stage in a pipeline (found at index %d)", ErrInvalidPipeline, op, i)
		}
		if (op == "$out" || op == "$merge") && i != len(p.stages)-1 {
			return fmt.Errorf("%w: %s must be the last stage in a pipeline (found at index %d of %d)", ErrInvalidPipeline, op, i, len(p.stages))
		}
	}
	return nil
}

// Aggregate executes an aggregation pipeline against the collection and returns a *Cursor.
func (c *Collection) Aggregate(ctx context.Context, pipeline any, opts ...AggregateOptions) (*Cursor, error) {
	return executeAggregate(ctx, c.db, c.name, pipeline, c.readPreference, c.readConcern, c.writeConcern, opts...)
}

// Aggregate executes a database-level aggregation pipeline (with `aggregate: 1`).
func (db *Database) Aggregate(ctx context.Context, pipeline any, opts ...AggregateOptions) (*Cursor, error) {
	return executeAggregate(ctx, db, "", pipeline, db.readPreference, db.readConcern, db.writeConcern, opts...)
}

// AggregateTyped executes an aggregation pipeline on c and returns a generic *TypedCursor[T].
func AggregateTyped[T any](ctx context.Context, c *Collection, pipeline any, opts ...AggregateOptions) (*TypedCursor[T], error) {
	cur, err := c.Aggregate(ctx, pipeline, opts...)
	if err != nil {
		return nil, err
	}
	return NewTypedCursor[T](cur), nil
}

func executeAggregate(
	ctx context.Context,
	db *Database,
	collName string,
	pipeline any,
	defaultRP ReadPreference,
	defaultRC ReadConcern,
	defaultWC WriteConcern,
	opts ...AggregateOptions,
) (*Cursor, error) {
	lim := db.client.opts.Limits
	reg := db.client.opts.Registry

	stages, hasWriteStage, err := normalizePipelineStages(pipeline, lim, reg)
	if err != nil {
		return nil, err
	}

	var targetVal any = int32(1)
	if collName != "" {
		targetVal = collName
	}

	cursorSpec := D{}
	rp := defaultRP
	rc := defaultRC
	var batchSize int32
	var maxTime time.Duration

	var extraFields D
	if len(opts) > 0 {
		o := opts[0]
		if o.BatchSize > 0 {
			batchSize = o.BatchSize
			cursorSpec = append(cursorSpec, E{Key: "batchSize", Value: o.BatchSize})
		}
		if o.AllowDiskUse {
			extraFields = append(extraFields, E{Key: "allowDiskUse", Value: true})
		}
		if o.BypassDocumentValidation {
			extraFields = append(extraFields, E{Key: "bypassDocumentValidation", Value: true})
		}
		if o.Collation != nil {
			extraFields = append(extraFields, E{Key: "collation", Value: o.Collation})
		}
		if o.MaxTime > 0 {
			maxTime = o.MaxTime
			extraFields = append(extraFields, E{Key: "maxTimeMS", Value: int64(o.MaxTime / time.Millisecond)})
		}
		if o.Hint != nil {
			if s, ok := o.Hint.(string); ok {
				extraFields = append(extraFields, E{Key: "hint", Value: s})
			} else {
				hRaw, err := toBSONDoc(o.Hint, lim, reg)
				if err != nil {
					return nil, err
				}
				extraFields = append(extraFields, E{Key: "hint", Value: hRaw})
			}
		}
		if o.Comment != "" {
			extraFields = append(extraFields, E{Key: "comment", Value: o.Comment})
		}
		if o.Let != nil {
			letRaw, err := toBSONDoc(o.Let, lim, reg)
			if err != nil {
				return nil, err
			}
			extraFields = append(extraFields, E{Key: "let", Value: letRaw})
		}
		if o.ReadPreference != nil {
			rp = *o.ReadPreference
		}
		if o.ReadConcern != nil {
			rc = *o.ReadConcern
		}
	}

	cmd := D{
		{Key: "aggregate", Value: targetVal},
		{Key: "pipeline", Value: stages},
		{Key: "cursor", Value: cursorSpec},
	}
	cmd = append(cmd, extraFields...)

	writable := hasWriteStage || rp.Mode == "" || rp.Mode == ReadPrefPrimary
	reply, err := db.client.executeCommand(ctx, commandSpec{
		db:              db.name,
		cmd:             cmd,
		writable:        writable,
		readPref:        rp,
		readConcern:     rc,
		writeConcern:    defaultWC,
		hasWriteConcern: hasWriteStage,
		retryableRd:     !hasWriteStage,
	})
	if err != nil {
		return nil, err
	}
	return newCursorFromReply(db.client, db.name, collName, reply, batchSize, maxTime)
}

func normalizePipelineStages(pipeline any, lim Limits, reg *Registry) (A, bool, error) {
	var rawStages []any
	switch p := pipeline.(type) {
	case *PipelineBuilder:
		if err := p.Validate(); err != nil {
			return nil, false, err
		}
		for _, st := range p.Stages() {
			rawStages = append(rawStages, st)
		}
	case PipelineBuilder:
		if err := p.Validate(); err != nil {
			return nil, false, err
		}
		for _, st := range p.Stages() {
			rawStages = append(rawStages, st)
		}
	case []D:
		for _, st := range p {
			rawStages = append(rawStages, st)
		}
	case []M:
		for _, st := range p {
			rawStages = append(rawStages, st)
		}
	case []Raw:
		for _, st := range p {
			rawStages = append(rawStages, st)
		}
	case A:
		rawStages = []any(p)
	case []any:
		rawStages = p
	default:
		return nil, false, fmt.Errorf("%w: unsupported pipeline type %T", ErrInvalidPipeline, pipeline)
	}

	out := make(A, len(rawStages))
	hasWriteStage := false
	for i, st := range rawStages {
		rawDoc, err := toBSONDoc(st, lim, reg)
		if err != nil {
			return nil, false, err
		}
		elems, err := rawDoc.Elements()
		if err != nil || len(elems) == 0 {
			return nil, false, fmt.Errorf("%w: stage %d is empty or invalid", ErrInvalidPipeline, i)
		}
		op := elems[0].Key()
		if !strings.HasPrefix(op, "$") {
			return nil, false, fmt.Errorf("%w: stage %d operator %q must start with '$'", ErrInvalidPipeline, i, op)
		}
		if op == "$out" || op == "$merge" {
			hasWriteStage = true
			if i != len(rawStages)-1 {
				return nil, false, fmt.Errorf("%w: %s must be the final stage", ErrInvalidPipeline, op)
			}
		}
		out[i] = rawDoc
	}
	return out, hasWriteStage, nil
}
