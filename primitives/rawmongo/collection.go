package rawmongo

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"
)

// ReturnDocument specifies whether FindOneAndUpdate / FindOneAndReplace returns
// the document before or after the modification is applied.
type ReturnDocument int

const (
	ReturnBefore ReturnDocument = 0
	ReturnAfter  ReturnDocument = 1
)

// Collation specifies language-specific string comparison rules for queries, updates, and indexes.
type Collation struct {
	Locale          string `bson:"locale" json:"locale"`
	CaseLevel       bool   `bson:"caseLevel,omitempty" json:"case_level,omitempty"`
	CaseFirst       string `bson:"caseFirst,omitempty" json:"case_first,omitempty"`
	Strength        int    `bson:"strength,omitempty" json:"strength,omitempty"`
	NumericOrdering bool   `bson:"numericOrdering,omitempty" json:"numeric_ordering,omitempty"`
	Alternate       string `bson:"alternate,omitempty" json:"alternate,omitempty"`
	MaxVariable     string `bson:"maxVariable,omitempty" json:"max_variable,omitempty"`
	Normalization   bool   `bson:"normalization,omitempty" json:"normalization,omitempty"`
	Backwards       bool   `bson:"backwards,omitempty" json:"backwards,omitempty"`
}

// CollectionOptions configures a Collection handle.
type CollectionOptions struct {
	ReadPreference *ReadPreference
	ReadConcern    *ReadConcern
	WriteConcern   *WriteConcern
}

// Collection represents a MongoDB collection within a Database.
type Collection struct {
	db             *Database
	name           string
	readPreference ReadPreference
	readConcern    ReadConcern
	writeConcern   WriteConcern
}

// Name returns the collection name.
func (c *Collection) Name() string { return c.name }

// Database returns the parent *Database.
func (c *Collection) Database() *Database { return c.db }

// InsertOneResult contains the ID of a newly inserted document.
type InsertOneResult struct {
	InsertedID any `json:"inserted_id"`
}

// InsertManyResult contains the IDs of newly inserted documents in slice order.
type InsertManyResult struct {
	InsertedIDs []any `json:"inserted_ids"`
}

// UpdateResult reports the outcome of UpdateOne, UpdateByID, UpdateMany, or ReplaceOne.
type UpdateResult struct {
	MatchedCount  int64 `json:"matched_count"`
	ModifiedCount int64 `json:"modified_count"`
	UpsertedCount int64 `json:"upserted_count"`
	UpsertedID    any   `json:"upserted_id,omitempty"`
}

// DeleteResult reports the number of documents removed by DeleteOne or DeleteMany.
type DeleteResult struct {
	DeletedCount int64 `json:"deleted_count"`
}

// InsertOneOptions configures Collection.InsertOne.
type InsertOneOptions struct {
	BypassDocumentValidation bool
}

// InsertManyOptions configures Collection.InsertMany.
type InsertManyOptions struct {
	Ordered                  *bool
	BypassDocumentValidation bool
}

// FindOptions configures Collection.Find.
type FindOptions struct {
	Sort           any
	Projection     any
	Limit          int64
	Skip           int64
	BatchSize      int32
	Hint           any
	Collation      *Collation
	MaxTime        time.Duration
	AllowDiskUse   bool
	ReadPreference *ReadPreference
	ReadConcern    *ReadConcern
}

// FindOneOptions configures Collection.FindOne.
type FindOneOptions struct {
	Sort           any
	Projection     any
	Skip           int64
	Hint           any
	Collation      *Collation
	MaxTime        time.Duration
	ReadPreference *ReadPreference
	ReadConcern    *ReadConcern
}

// UpdateOptions configures Collection.UpdateOne, UpdateByID, and UpdateMany.
type UpdateOptions struct {
	Upsert                   bool
	ArrayFilters             []any
	Hint                     any
	Collation                *Collation
	BypassDocumentValidation bool
}

// ReplaceOptions configures Collection.ReplaceOne.
type ReplaceOptions struct {
	Upsert                   bool
	Hint                     any
	Collation                *Collation
	BypassDocumentValidation bool
}

// DeleteOptions configures Collection.DeleteOne and DeleteMany.
type DeleteOptions struct {
	Hint      any
	Collation *Collation
}

// FindOneAndUpdateOptions configures Collection.FindOneAndUpdate.
type FindOneAndUpdateOptions struct {
	ReturnDocument           ReturnDocument
	Upsert                   bool
	Projection               any
	Sort                     any
	ArrayFilters             []any
	Hint                     any
	Collation                *Collation
	MaxTime                  time.Duration
	BypassDocumentValidation bool
}

// FindOneAndReplaceOptions configures Collection.FindOneAndReplace.
type FindOneAndReplaceOptions struct {
	ReturnDocument           ReturnDocument
	Upsert                   bool
	Projection               any
	Sort                     any
	Hint                     any
	Collation                *Collation
	MaxTime                  time.Duration
	BypassDocumentValidation bool
}

// FindOneAndDeleteOptions configures Collection.FindOneAndDelete.
type FindOneAndDeleteOptions struct {
	Projection any
	Sort       any
	Hint       any
	Collation  *Collation
	MaxTime    time.Duration
}

// CountOptions configures Collection.CountDocuments.
type CountOptions struct {
	Limit     int64
	Skip      int64
	Hint      any
	Collation *Collation
	MaxTime   time.Duration
}

// DistinctOptions configures Collection.Distinct.
type DistinctOptions struct {
	Collation *Collation
	MaxTime   time.Duration
}

// Drop drops the collection from the database (ignoring NamespaceNotFound code 26).
func (c *Collection) Drop(ctx context.Context) error {
	_, err := c.db.client.executeCommand(ctx, commandSpec{
		db:              c.db.name,
		cmd:             D{{Key: "drop", Value: c.name}},
		writable:        true,
		writeConcern:    c.writeConcern,
		hasWriteConcern: true,
	})
	var se *ServerError
	if errors.As(err, &se) && se.Code == 26 {
		return nil
	}
	return err
}

// InsertOne inserts a single document into the collection. If the document has no `_id`
// (or a zero ObjectID `_id`), a new ObjectID is generated and returned in InsertOneResult.InsertedID.
func (c *Collection) InsertOne(ctx context.Context, document any, opts ...InsertOneOptions) (*InsertOneResult, error) {
	lim := c.db.client.opts.Limits
	reg := c.db.client.opts.Registry
	rawDoc, idVal, err := ensureDocumentID(document, lim, reg)
	if err != nil {
		return nil, err
	}

	cmd := D{
		{Key: "insert", Value: c.name},
		{Key: "ordered", Value: true},
	}
	if len(opts) > 0 && opts[0].BypassDocumentValidation {
		cmd = append(cmd, E{Key: "bypassDocumentValidation", Value: true})
	}

	_, err = c.db.client.executeCommand(ctx, commandSpec{
		db:   c.db.name,
		cmd:  cmd,
		sequences: []DocumentSequence{
			{Identifier: "documents", Documents: []Raw{rawDoc}},
		},
		writable:        true,
		writeConcern:    c.writeConcern,
		hasWriteConcern: true,
		retryableWr:     c.writeConcern.IsAcknowledged(),
		unacknowledged:  !c.writeConcern.IsAcknowledged(),
	})
	if err != nil {
		return nil, err
	}
	return &InsertOneResult{InsertedID: idVal}, nil
}

// InsertMany inserts multiple documents into the collection.
func (c *Collection) InsertMany(ctx context.Context, documents []any, opts ...InsertManyOptions) (*InsertManyResult, error) {
	if len(documents) == 0 {
		return &InsertManyResult{}, nil
	}
	ordered := true
	bypass := false
	if len(opts) > 0 {
		if opts[0].Ordered != nil {
			ordered = *opts[0].Ordered
		}
		bypass = opts[0].BypassDocumentValidation
	}

	lim := c.db.client.opts.Limits
	reg := c.db.client.opts.Registry
	rawDocs := make([]Raw, len(documents))
	ids := make([]any, len(documents))
	for i, doc := range documents {
		rawDoc, idVal, err := ensureDocumentID(doc, lim, reg)
		if err != nil {
			return nil, err
		}
		rawDocs[i] = rawDoc
		ids[i] = idVal
	}

	cmd := D{
		{Key: "insert", Value: c.name},
		{Key: "ordered", Value: ordered},
	}
	if bypass {
		cmd = append(cmd, E{Key: "bypassDocumentValidation", Value: true})
	}

	_, err := c.db.client.executeCommand(ctx, commandSpec{
		db:   c.db.name,
		cmd:  cmd,
		sequences: []DocumentSequence{
			{Identifier: "documents", Documents: rawDocs},
		},
		writable:        true,
		writeConcern:    c.writeConcern,
		hasWriteConcern: true,
		retryableWr:     c.writeConcern.IsAcknowledged(),
		unacknowledged:  !c.writeConcern.IsAcknowledged(),
	})
	if err != nil {
		return &InsertManyResult{InsertedIDs: ids}, err
	}
	return &InsertManyResult{InsertedIDs: ids}, nil
}

// Find executes a query against the collection and returns a *Cursor over matching documents.
func (c *Collection) Find(ctx context.Context, filter any, opts ...FindOptions) (*Cursor, error) {
	lim := c.db.client.opts.Limits
	reg := c.db.client.opts.Registry
	filterRaw, err := toBSONDoc(filter, lim, reg)
	if err != nil {
		return nil, err
	}

	cmd := D{
		{Key: "find", Value: c.name},
		{Key: "filter", Value: filterRaw},
	}

	rp := c.readPreference
	rc := c.readConcern
	var batchSize int32
	var maxTime time.Duration

	if len(opts) > 0 {
		o := opts[0]
		if o.Sort != nil {
			sRaw, err := toBSONDoc(o.Sort, lim, reg)
			if err != nil {
				return nil, err
			}
			cmd = append(cmd, E{Key: "sort", Value: sRaw})
		}
		if o.Projection != nil {
			pRaw, err := toBSONDoc(o.Projection, lim, reg)
			if err != nil {
				return nil, err
			}
			cmd = append(cmd, E{Key: "projection", Value: pRaw})
		}
		if o.Limit > 0 {
			cmd = append(cmd, E{Key: "limit", Value: o.Limit})
		} else if o.Limit < 0 {
			cmd = append(cmd, E{Key: "limit", Value: -o.Limit}, E{Key: "singleBatch", Value: true})
		}
		if o.Skip > 0 {
			cmd = append(cmd, E{Key: "skip", Value: o.Skip})
		}
		if o.BatchSize > 0 {
			batchSize = o.BatchSize
			cmd = append(cmd, E{Key: "batchSize", Value: o.BatchSize})
		}
		if o.Hint != nil {
			if s, ok := o.Hint.(string); ok {
				cmd = append(cmd, E{Key: "hint", Value: s})
			} else {
				hRaw, err := toBSONDoc(o.Hint, lim, reg)
				if err != nil {
					return nil, err
				}
				cmd = append(cmd, E{Key: "hint", Value: hRaw})
			}
		}
		if o.Collation != nil {
			cmd = append(cmd, E{Key: "collation", Value: o.Collation})
		}
		if o.MaxTime > 0 {
			maxTime = o.MaxTime
			cmd = append(cmd, E{Key: "maxTimeMS", Value: int64(o.MaxTime / time.Millisecond)})
		}
		if o.AllowDiskUse {
			cmd = append(cmd, E{Key: "allowDiskUse", Value: true})
		}
		if o.ReadPreference != nil {
			rp = *o.ReadPreference
		}
		if o.ReadConcern != nil {
			rc = *o.ReadConcern
		}
	}

	reply, err := c.db.client.executeCommand(ctx, commandSpec{
		db:          c.db.name,
		cmd:         cmd,
		writable:    rp.Mode == "" || rp.Mode == ReadPrefPrimary,
		readPref:    rp,
		readConcern: rc,
		retryableRd: true,
	})
	if err != nil {
		return nil, err
	}
	return newCursorFromReply(c.db.client, c.db.name, c.name, reply, batchSize, maxTime)
}

// FindOne executes a query with limit 1 and returns a *SingleResult.
// If no document matches, SingleResult.Decode returns ErrNoDocuments.
func (c *Collection) FindOne(ctx context.Context, filter any, opts ...FindOneOptions) *SingleResult {
	lim := c.db.client.opts.Limits
	reg := c.db.client.opts.Registry
	var findOpts FindOptions
	findOpts.Limit = 1
	findOpts.BatchSize = 1
	if len(opts) > 0 {
		o := opts[0]
		findOpts.Sort = o.Sort
		findOpts.Projection = o.Projection
		findOpts.Skip = o.Skip
		findOpts.Hint = o.Hint
		findOpts.Collation = o.Collation
		findOpts.MaxTime = o.MaxTime
		findOpts.ReadPreference = o.ReadPreference
		findOpts.ReadConcern = o.ReadConcern
	}
	cur, err := c.Find(ctx, filter, findOpts)
	if err != nil {
		return &SingleResult{err: err, lim: lim, reg: reg}
	}
	defer func() { _ = cur.Close(ctx) }()
	if !cur.Next(ctx) {
		if err := cur.Err(); err != nil {
			return &SingleResult{err: err, lim: lim, reg: reg}
		}
		return &SingleResult{err: ErrNoDocuments, lim: lim, reg: reg}
	}
	return &SingleResult{raw: cur.Current().Clone(), lim: lim, reg: reg}
}

// UpdateOne updates a single document matching filter.
func (c *Collection) UpdateOne(ctx context.Context, filter, update any, opts ...UpdateOptions) (*UpdateResult, error) {
	var uo UpdateOptions
	if len(opts) > 0 {
		uo = opts[0]
	}
	return c.executeUpdate(ctx, filter, update, false, false, uo)
}

// UpdateByID updates a single document whose `_id` equals id.
func (c *Collection) UpdateByID(ctx context.Context, id, update any, opts ...UpdateOptions) (*UpdateResult, error) {
	if id == nil {
		return nil, ErrNilDecodeTarget
	}
	return c.UpdateOne(ctx, D{{Key: "_id", Value: id}}, update, opts...)
}

// UpdateMany updates all documents matching filter.
func (c *Collection) UpdateMany(ctx context.Context, filter, update any, opts ...UpdateOptions) (*UpdateResult, error) {
	var uo UpdateOptions
	if len(opts) > 0 {
		uo = opts[0]
	}
	return c.executeUpdate(ctx, filter, update, true, false, uo)
}

// ReplaceOne replaces a single document matching filter with replacement (which must not contain $-prefixed keys).
func (c *Collection) ReplaceOne(ctx context.Context, filter, replacement any, opts ...ReplaceOptions) (*UpdateResult, error) {
	var uo UpdateOptions
	if len(opts) > 0 {
		uo.Upsert = opts[0].Upsert
		uo.Hint = opts[0].Hint
		uo.Collation = opts[0].Collation
		uo.BypassDocumentValidation = opts[0].BypassDocumentValidation
	}
	return c.executeUpdate(ctx, filter, replacement, false, true, uo)
}

func (c *Collection) executeUpdate(
	ctx context.Context,
	filter, update any,
	multi bool,
	isReplace bool,
	opts UpdateOptions,
) (*UpdateResult, error) {
	lim := c.db.client.opts.Limits
	reg := c.db.client.opts.Registry
	qRaw, err := toBSONDoc(filter, lim, reg)
	if err != nil {
		return nil, err
	}

	uVal, err := buildUpdateSpecValue(update, isReplace, lim, reg)
	if err != nil {
		return nil, err
	}

	spec := D{
		{Key: "q", Value: qRaw},
		{Key: "u", Value: uVal},
		{Key: "multi", Value: multi},
		{Key: "upsert", Value: opts.Upsert},
	}
	if len(opts.ArrayFilters) > 0 {
		af := make(A, len(opts.ArrayFilters))
		for i, item := range opts.ArrayFilters {
			afRaw, err := toBSONDoc(item, lim, reg)
			if err != nil {
				return nil, err
			}
			af[i] = afRaw
		}
		spec = append(spec, E{Key: "arrayFilters", Value: af})
	}
	if opts.Collation != nil {
		spec = append(spec, E{Key: "collation", Value: opts.Collation})
	}
	if opts.Hint != nil {
		if s, ok := opts.Hint.(string); ok {
			spec = append(spec, E{Key: "hint", Value: s})
		} else {
			hRaw, err := toBSONDoc(opts.Hint, lim, reg)
			if err != nil {
				return nil, err
			}
			spec = append(spec, E{Key: "hint", Value: hRaw})
		}
	}

	specRaw, err := MarshalWithOptions(spec, lim, reg)
	if err != nil {
		return nil, err
	}

	cmd := D{
		{Key: "update", Value: c.name},
		{Key: "ordered", Value: true},
	}
	if opts.BypassDocumentValidation {
		cmd = append(cmd, E{Key: "bypassDocumentValidation", Value: true})
	}

	reply, err := c.db.client.executeCommand(ctx, commandSpec{
		db:   c.db.name,
		cmd:  cmd,
		sequences: []DocumentSequence{
			{Identifier: "updates", Documents: []Raw{Raw(specRaw)}},
		},
		writable:        true,
		writeConcern:    c.writeConcern,
		hasWriteConcern: true,
		retryableWr:     !multi && c.writeConcern.IsAcknowledged(),
		unacknowledged:  !c.writeConcern.IsAcknowledged(),
	})
	if err != nil {
		return nil, err
	}
	return parseUpdateResult(reply), nil
}

func buildUpdateSpecValue(update any, isReplace bool, lim Limits, reg *Registry) (any, error) {
	if isReplace {
		uRaw, err := toBSONDoc(update, lim, reg)
		if err != nil {
			return nil, err
		}
		elems, err := uRaw.Elements()
		if err != nil {
			return nil, err
		}
		for _, el := range elems {
			if strings.HasPrefix(el.Key(), "$") {
				return nil, ErrReplacementHasOperators
			}
		}
		return uRaw, nil
	}

	// Check for aggregation pipeline update ([]D, A, *PipelineBuilder, PipelineBuilder).
	switch p := update.(type) {
	case *PipelineBuilder:
		stages := p.Stages()
		arr := make(A, len(stages))
		for i, st := range stages {
			arr[i] = st
		}
		return arr, nil
	case PipelineBuilder:
		stages := p.Stages()
		arr := make(A, len(stages))
		for i, st := range stages {
			arr[i] = st
		}
		return arr, nil
	case []D:
		arr := make(A, len(p))
		for i, st := range p {
			arr[i] = st
		}
		return arr, nil
	case A:
		return p, nil
	}

	uRaw, err := toBSONDoc(update, lim, reg)
	if err != nil {
		return nil, err
	}
	elems, err := uRaw.Elements()
	if err != nil {
		return nil, err
	}
	if len(elems) == 0 {
		return nil, ErrUpdateNeedsOperators
	}
	for _, el := range elems {
		if !strings.HasPrefix(el.Key(), "$") {
			return nil, ErrUpdateNeedsOperators
		}
	}
	return uRaw, nil
}

func parseUpdateResult(reply Raw) *UpdateResult {
	res := &UpdateResult{}
	if nRV, err := reply.Lookup("n"); err == nil {
		res.MatchedCount, _ = nRV.AsInt64()
	}
	if modRV, err := reply.Lookup("nModified"); err == nil {
		res.ModifiedCount, _ = modRV.AsInt64()
	}
	if upRV, err := reply.Lookup("upserted"); err == nil && upRV.Type == TypeArray {
		if elems, err := upRV.Array().Elements(); err == nil && len(elems) > 0 {
			res.UpsertedCount = int64(len(elems))
			if res.MatchedCount >= res.UpsertedCount {
				res.MatchedCount -= res.UpsertedCount
			}
			if elems[0].Value().Type == TypeEmbeddedDoc {
				if idRV, err := elems[0].Value().Document().Lookup("_id"); err == nil {
					res.UpsertedID = rawValueToGoAny(idRV)
				}
			}
		}
	}
	return res
}

// DeleteOne removes at most one document matching filter.
func (c *Collection) DeleteOne(ctx context.Context, filter any, opts ...DeleteOptions) (*DeleteResult, error) {
	var do DeleteOptions
	if len(opts) > 0 {
		do = opts[0]
	}
	return c.executeDelete(ctx, filter, 1, do)
}

// DeleteMany removes all documents matching filter.
func (c *Collection) DeleteMany(ctx context.Context, filter any, opts ...DeleteOptions) (*DeleteResult, error) {
	var do DeleteOptions
	if len(opts) > 0 {
		do = opts[0]
	}
	return c.executeDelete(ctx, filter, 0, do)
}

func (c *Collection) executeDelete(ctx context.Context, filter any, limit int32, opts DeleteOptions) (*DeleteResult, error) {
	lim := c.db.client.opts.Limits
	reg := c.db.client.opts.Registry
	qRaw, err := toBSONDoc(filter, lim, reg)
	if err != nil {
		return nil, err
	}
	spec := D{
		{Key: "q", Value: qRaw},
		{Key: "limit", Value: limit},
	}
	if opts.Collation != nil {
		spec = append(spec, E{Key: "collation", Value: opts.Collation})
	}
	if opts.Hint != nil {
		if s, ok := opts.Hint.(string); ok {
			spec = append(spec, E{Key: "hint", Value: s})
		} else {
			hRaw, err := toBSONDoc(opts.Hint, lim, reg)
			if err != nil {
				return nil, err
			}
			spec = append(spec, E{Key: "hint", Value: hRaw})
		}
	}
	specRaw, err := MarshalWithOptions(spec, lim, reg)
	if err != nil {
		return nil, err
	}

	cmd := D{
		{Key: "delete", Value: c.name},
		{Key: "ordered", Value: true},
	}
	reply, err := c.db.client.executeCommand(ctx, commandSpec{
		db:   c.db.name,
		cmd:  cmd,
		sequences: []DocumentSequence{
			{Identifier: "deletes", Documents: []Raw{Raw(specRaw)}},
		},
		writable:        true,
		writeConcern:    c.writeConcern,
		hasWriteConcern: true,
		retryableWr:     limit == 1 && c.writeConcern.IsAcknowledged(),
		unacknowledged:  !c.writeConcern.IsAcknowledged(),
	})
	if err != nil {
		return nil, err
	}
	var deleted int64
	if nRV, err := reply.Lookup("n"); err == nil {
		deleted, _ = nRV.AsInt64()
	}
	return &DeleteResult{DeletedCount: deleted}, nil
}

// FindOneAndUpdate atomically updates a single document matching filter and returns
// either the original document (ReturnBefore) or the updated document (ReturnAfter).
func (c *Collection) FindOneAndUpdate(ctx context.Context, filter, update any, opts ...FindOneAndUpdateOptions) *SingleResult {
	lim := c.db.client.opts.Limits
	reg := c.db.client.opts.Registry
	qRaw, err := toBSONDoc(filter, lim, reg)
	if err != nil {
		return &SingleResult{err: err, lim: lim, reg: reg}
	}
	uVal, err := buildUpdateSpecValue(update, false, lim, reg)
	if err != nil {
		return &SingleResult{err: err, lim: lim, reg: reg}
	}

	var o FindOneAndUpdateOptions
	if len(opts) > 0 {
		o = opts[0]
	}

	cmd := D{
		{Key: "findAndModify", Value: c.name},
		{Key: "query", Value: qRaw},
		{Key: "update", Value: uVal},
		{Key: "new", Value: o.ReturnDocument == ReturnAfter},
		{Key: "upsert", Value: o.Upsert},
	}
	if o.Projection != nil {
		pRaw, err := toBSONDoc(o.Projection, lim, reg)
		if err != nil {
			return &SingleResult{err: err, lim: lim, reg: reg}
		}
		cmd = append(cmd, E{Key: "fields", Value: pRaw})
	}
	if o.Sort != nil {
		sRaw, err := toBSONDoc(o.Sort, lim, reg)
		if err != nil {
			return &SingleResult{err: err, lim: lim, reg: reg}
		}
		cmd = append(cmd, E{Key: "sort", Value: sRaw})
	}
	if len(o.ArrayFilters) > 0 {
		af := make(A, len(o.ArrayFilters))
		for i, item := range o.ArrayFilters {
			afRaw, err := toBSONDoc(item, lim, reg)
			if err != nil {
				return &SingleResult{err: err, lim: lim, reg: reg}
			}
			af[i] = afRaw
		}
		cmd = append(cmd, E{Key: "arrayFilters", Value: af})
	}
	if o.Collation != nil {
		cmd = append(cmd, E{Key: "collation", Value: o.Collation})
	}
	if o.MaxTime > 0 {
		cmd = append(cmd, E{Key: "maxTimeMS", Value: int64(o.MaxTime / time.Millisecond)})
	}
	if o.BypassDocumentValidation {
		cmd = append(cmd, E{Key: "bypassDocumentValidation", Value: true})
	}
	return c.executeFindAndModify(ctx, cmd)
}

// FindOneAndReplace atomically replaces a single document matching filter and returns
// either the original document (ReturnBefore) or the replacement document (ReturnAfter).
func (c *Collection) FindOneAndReplace(ctx context.Context, filter, replacement any, opts ...FindOneAndReplaceOptions) *SingleResult {
	lim := c.db.client.opts.Limits
	reg := c.db.client.opts.Registry
	qRaw, err := toBSONDoc(filter, lim, reg)
	if err != nil {
		return &SingleResult{err: err, lim: lim, reg: reg}
	}
	uVal, err := buildUpdateSpecValue(replacement, true, lim, reg)
	if err != nil {
		return &SingleResult{err: err, lim: lim, reg: reg}
	}

	var o FindOneAndReplaceOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	cmd := D{
		{Key: "findAndModify", Value: c.name},
		{Key: "query", Value: qRaw},
		{Key: "update", Value: uVal},
		{Key: "new", Value: o.ReturnDocument == ReturnAfter},
		{Key: "upsert", Value: o.Upsert},
	}
	if o.Projection != nil {
		pRaw, err := toBSONDoc(o.Projection, lim, reg)
		if err != nil {
			return &SingleResult{err: err, lim: lim, reg: reg}
		}
		cmd = append(cmd, E{Key: "fields", Value: pRaw})
	}
	if o.Sort != nil {
		sRaw, err := toBSONDoc(o.Sort, lim, reg)
		if err != nil {
			return &SingleResult{err: err, lim: lim, reg: reg}
		}
		cmd = append(cmd, E{Key: "sort", Value: sRaw})
	}
	if o.Collation != nil {
		cmd = append(cmd, E{Key: "collation", Value: o.Collation})
	}
	if o.MaxTime > 0 {
		cmd = append(cmd, E{Key: "maxTimeMS", Value: int64(o.MaxTime / time.Millisecond)})
	}
	if o.BypassDocumentValidation {
		cmd = append(cmd, E{Key: "bypassDocumentValidation", Value: true})
	}
	return c.executeFindAndModify(ctx, cmd)
}

// FindOneAndDelete atomically deletes a single document matching filter and returns the deleted document.
func (c *Collection) FindOneAndDelete(ctx context.Context, filter any, opts ...FindOneAndDeleteOptions) *SingleResult {
	lim := c.db.client.opts.Limits
	reg := c.db.client.opts.Registry
	qRaw, err := toBSONDoc(filter, lim, reg)
	if err != nil {
		return &SingleResult{err: err, lim: lim, reg: reg}
	}
	var o FindOneAndDeleteOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	cmd := D{
		{Key: "findAndModify", Value: c.name},
		{Key: "query", Value: qRaw},
		{Key: "remove", Value: true},
	}
	if o.Projection != nil {
		pRaw, err := toBSONDoc(o.Projection, lim, reg)
		if err != nil {
			return &SingleResult{err: err, lim: lim, reg: reg}
		}
		cmd = append(cmd, E{Key: "fields", Value: pRaw})
	}
	if o.Sort != nil {
		sRaw, err := toBSONDoc(o.Sort, lim, reg)
		if err != nil {
			return &SingleResult{err: err, lim: lim, reg: reg}
		}
		cmd = append(cmd, E{Key: "sort", Value: sRaw})
	}
	if o.Collation != nil {
		cmd = append(cmd, E{Key: "collation", Value: o.Collation})
	}
	if o.MaxTime > 0 {
		cmd = append(cmd, E{Key: "maxTimeMS", Value: int64(o.MaxTime / time.Millisecond)})
	}
	return c.executeFindAndModify(ctx, cmd)
}

func (c *Collection) executeFindAndModify(ctx context.Context, cmd D) *SingleResult {
	lim := c.db.client.opts.Limits
	reg := c.db.client.opts.Registry
	reply, err := c.db.client.executeCommand(ctx, commandSpec{
		db:              c.db.name,
		cmd:             cmd,
		writable:        true,
		writeConcern:    c.writeConcern,
		hasWriteConcern: true,
		retryableWr:     c.writeConcern.IsAcknowledged(),
	})
	if err != nil {
		return &SingleResult{err: err, lim: lim, reg: reg}
	}
	valRV, err := reply.Lookup("value")
	if err != nil || valRV.Type == TypeNull || valRV.Type != TypeEmbeddedDoc {
		return &SingleResult{err: ErrNoDocuments, lim: lim, reg: reg}
	}
	return &SingleResult{raw: valRV.Document().Clone(), lim: lim, reg: reg}
}

// CountDocuments returns the exact count of documents matching filter using an aggregation
// pipeline ($match -> $skip -> $limit -> $group) per the MongoDB CRUD specification.
func (c *Collection) CountDocuments(ctx context.Context, filter any, opts ...CountOptions) (int64, error) {
	lim := c.db.client.opts.Limits
	reg := c.db.client.opts.Registry
	fRaw, err := toBSONDoc(filter, lim, reg)
	if err != nil {
		return 0, err
	}
	pipeline := A{
		D{{Key: "$match", Value: fRaw}},
	}
	var aggOpts AggregateOptions
	if len(opts) > 0 {
		o := opts[0]
		if o.Skip > 0 {
			pipeline = append(pipeline, D{{Key: "$skip", Value: o.Skip}})
		}
		if o.Limit > 0 {
			pipeline = append(pipeline, D{{Key: "$limit", Value: o.Limit}})
		}
		aggOpts.Hint = o.Hint
		aggOpts.Collation = o.Collation
		aggOpts.MaxTime = o.MaxTime
	}
	pipeline = append(pipeline, D{{Key: "$group", Value: D{
		{Key: "_id", Value: int32(1)},
		{Key: "n", Value: D{{Key: "$sum", Value: int32(1)}}},
	}}})

	cur, err := c.Aggregate(ctx, pipeline, aggOpts)
	if err != nil {
		var se *ServerError
		if errors.As(err, &se) && se.Code == 26 {
			return 0, nil
		}
		return 0, err
	}
	defer func() { _ = cur.Close(ctx) }()
	if !cur.Next(ctx) {
		return 0, cur.Err()
	}
	if nRV, err := cur.Current().Lookup("n"); err == nil {
		n, _ := nRV.AsInt64()
		return n, nil
	}
	return 0, nil
}

// EstimatedDocumentCount returns a fast collection metadata count using the `count` command.
func (c *Collection) EstimatedDocumentCount(ctx context.Context) (int64, error) {
	reply, err := c.db.client.executeCommand(ctx, commandSpec{
		db:          c.db.name,
		cmd:         D{{Key: "count", Value: c.name}},
		readPref:    c.readPreference,
		readConcern: c.readConcern,
		retryableRd: true,
	})
	if err != nil {
		var se *ServerError
		if errors.As(err, &se) && se.Code == 26 {
			return 0, nil
		}
		return 0, err
	}
	if nRV, err := reply.Lookup("n"); err == nil {
		n, _ := nRV.AsInt64()
		return n, nil
	}
	return 0, nil
}

// Distinct finds the distinct values for a specified field across a single collection.
func (c *Collection) Distinct(ctx context.Context, field string, filter any, opts ...DistinctOptions) ([]any, error) {
	lim := c.db.client.opts.Limits
	reg := c.db.client.opts.Registry
	cmd := D{
		{Key: "distinct", Value: c.name},
		{Key: "key", Value: field},
	}
	if filter != nil {
		fRaw, err := toBSONDoc(filter, lim, reg)
		if err != nil {
			return nil, err
		}
		cmd = append(cmd, E{Key: "query", Value: fRaw})
	}
	if len(opts) > 0 {
		o := opts[0]
		if o.Collation != nil {
			cmd = append(cmd, E{Key: "collation", Value: o.Collation})
		}
		if o.MaxTime > 0 {
			cmd = append(cmd, E{Key: "maxTimeMS", Value: int64(o.MaxTime / time.Millisecond)})
		}
	}
	reply, err := c.db.client.executeCommand(ctx, commandSpec{
		db:          c.db.name,
		cmd:         cmd,
		writable:    c.readPreference.Mode == "" || c.readPreference.Mode == ReadPrefPrimary,
		readPref:    c.readPreference,
		readConcern: c.readConcern,
		retryableRd: true,
	})
	if err != nil {
		return nil, err
	}
	vRV, err := reply.Lookup("values")
	if err != nil || vRV.Type != TypeArray {
		return nil, nil
	}
	var out []any
	if err := UnmarshalValueWithOptions(TypeArray, vRV.Value, &out, lim, reg); err != nil {
		return nil, err
	}
	return out, nil
}

// DistinctTyped returns distinct values for field decoded into a typed slice []T.
func DistinctTyped[T any](ctx context.Context, c *Collection, field string, filter any, opts ...DistinctOptions) ([]T, error) {
	lim := c.db.client.opts.Limits
	reg := c.db.client.opts.Registry
	cmd := D{
		{Key: "distinct", Value: c.name},
		{Key: "key", Value: field},
	}
	if filter != nil {
		fRaw, err := toBSONDoc(filter, lim, reg)
		if err != nil {
			return nil, err
		}
		cmd = append(cmd, E{Key: "query", Value: fRaw})
	}
	if len(opts) > 0 {
		if opts[0].Collation != nil {
			cmd = append(cmd, E{Key: "collation", Value: opts[0].Collation})
		}
		if opts[0].MaxTime > 0 {
			cmd = append(cmd, E{Key: "maxTimeMS", Value: int64(opts[0].MaxTime / time.Millisecond)})
		}
	}
	reply, err := c.db.client.executeCommand(ctx, commandSpec{
		db:          c.db.name,
		cmd:         cmd,
		writable:    c.readPreference.Mode == "" || c.readPreference.Mode == ReadPrefPrimary,
		readPref:    c.readPreference,
		readConcern: c.readConcern,
		retryableRd: true,
	})
	if err != nil {
		return nil, err
	}
	vRV, err := reply.Lookup("values")
	if err != nil || vRV.Type != TypeArray {
		return nil, nil
	}
	var out []T
	if err := UnmarshalValueWithOptions(TypeArray, vRV.Value, &out, lim, reg); err != nil {
		return nil, err
	}
	return out, nil
}

// WriteModel represents an individual operation within a BulkWrite batch.
type WriteModel interface {
	writeModelKind() string
}

// InsertOneModel specifies an insert operation within a BulkWrite.
type InsertOneModel struct {
	Document any
}

func NewInsertOneModel() *InsertOneModel                  { return &InsertOneModel{} }
func (m *InsertOneModel) SetDocument(d any) *InsertOneModel { m.Document = d; return m }
func (*InsertOneModel) writeModelKind() string            { return "insert" }

// UpdateOneModel specifies a single-document update operation within a BulkWrite.
type UpdateOneModel struct {
	Filter       any
	Update       any
	Upsert       bool
	ArrayFilters []any
	Collation    *Collation
	Hint         any
}

func NewUpdateOneModel() *UpdateOneModel                          { return &UpdateOneModel{} }
func (m *UpdateOneModel) SetFilter(f any) *UpdateOneModel         { m.Filter = f; return m }
func (m *UpdateOneModel) SetUpdate(u any) *UpdateOneModel         { m.Update = u; return m }
func (m *UpdateOneModel) SetUpsert(b bool) *UpdateOneModel        { m.Upsert = b; return m }
func (m *UpdateOneModel) SetArrayFilters(af ...any) *UpdateOneModel { m.ArrayFilters = af; return m }
func (*UpdateOneModel) writeModelKind() string                    { return "update" }

// UpdateManyModel specifies a multi-document update operation within a BulkWrite.
type UpdateManyModel struct {
	Filter       any
	Update       any
	Upsert       bool
	ArrayFilters []any
	Collation    *Collation
	Hint         any
}

func NewUpdateManyModel() *UpdateManyModel                           { return &UpdateManyModel{} }
func (m *UpdateManyModel) SetFilter(f any) *UpdateManyModel          { m.Filter = f; return m }
func (m *UpdateManyModel) SetUpdate(u any) *UpdateManyModel          { m.Update = u; return m }
func (m *UpdateManyModel) SetUpsert(b bool) *UpdateManyModel         { m.Upsert = b; return m }
func (m *UpdateManyModel) SetArrayFilters(af ...any) *UpdateManyModel { m.ArrayFilters = af; return m }
func (*UpdateManyModel) writeModelKind() string                      { return "update" }

// ReplaceOneModel specifies a document replacement operation within a BulkWrite.
type ReplaceOneModel struct {
	Filter      any
	Replacement any
	Upsert      bool
	Collation   *Collation
	Hint        any
}

func NewReplaceOneModel() *ReplaceOneModel                        { return &ReplaceOneModel{} }
func (m *ReplaceOneModel) SetFilter(f any) *ReplaceOneModel       { m.Filter = f; return m }
func (m *ReplaceOneModel) SetReplacement(r any) *ReplaceOneModel  { m.Replacement = r; return m }
func (m *ReplaceOneModel) SetUpsert(b bool) *ReplaceOneModel      { m.Upsert = b; return m }
func (*ReplaceOneModel) writeModelKind() string                   { return "update" }

// DeleteOneModel specifies a single-document delete operation within a BulkWrite.
type DeleteOneModel struct {
	Filter    any
	Collation *Collation
	Hint      any
}

func NewDeleteOneModel() *DeleteOneModel                  { return &DeleteOneModel{} }
func (m *DeleteOneModel) SetFilter(f any) *DeleteOneModel { m.Filter = f; return m }
func (*DeleteOneModel) writeModelKind() string            { return "delete" }

// DeleteManyModel specifies a multi-document delete operation within a BulkWrite.
type DeleteManyModel struct {
	Filter    any
	Collation *Collation
	Hint      any
}

func NewDeleteManyModel() *DeleteManyModel                   { return &DeleteManyModel{} }
func (m *DeleteManyModel) SetFilter(f any) *DeleteManyModel  { m.Filter = f; return m }
func (*DeleteManyModel) writeModelKind() string              { return "delete" }

// BulkWriteOptions configures Collection.BulkWrite.
type BulkWriteOptions struct {
	Ordered                  *bool
	BypassDocumentValidation bool
}

// BulkWriteResult aggregates counts and upserted IDs across a BulkWrite execution.
type BulkWriteResult struct {
	InsertedCount int64       `json:"inserted_count"`
	MatchedCount  int64       `json:"matched_count"`
	ModifiedCount int64       `json:"modified_count"`
	DeletedCount  int64       `json:"deleted_count"`
	UpsertedCount int64       `json:"upserted_count"`
	UpsertedIDs   map[int]any `json:"upserted_ids"`
}

// BulkWrite executes a batch of Insert, Update, Replace, and Delete operations in
// either ordered (stopping at the first error) or unordered (continuing across errors) mode.
func (c *Collection) BulkWrite(ctx context.Context, models []WriteModel, opts ...BulkWriteOptions) (*BulkWriteResult, error) {
	if len(models) == 0 {
		return &BulkWriteResult{UpsertedIDs: make(map[int]any)}, nil
	}
	ordered := true
	if len(opts) > 0 && opts[0].Ordered != nil {
		ordered = *opts[0].Ordered
	}

	res := &BulkWriteResult{
		UpsertedIDs: make(map[int]any),
	}
	var allWriteErrs []WriteError
	var firstWCError *WriteConcernError
	var allLabels []string

	for idx, model := range models {
		var opErr error
		switch m := model.(type) {
		case *InsertOneModel:
			_, opErr = c.InsertOne(ctx, m.Document)
			if opErr == nil {
				res.InsertedCount++
			}
		case *UpdateOneModel:
			ur, err := c.UpdateOne(ctx, m.Filter, m.Update, UpdateOptions{
				Upsert:       m.Upsert,
				ArrayFilters: m.ArrayFilters,
				Collation:    m.Collation,
				Hint:         m.Hint,
			})
			opErr = err
			if ur != nil {
				res.MatchedCount += ur.MatchedCount
				res.ModifiedCount += ur.ModifiedCount
				res.UpsertedCount += ur.UpsertedCount
				if ur.UpsertedID != nil {
					res.UpsertedIDs[idx] = ur.UpsertedID
				}
			}
		case *UpdateManyModel:
			ur, err := c.UpdateMany(ctx, m.Filter, m.Update, UpdateOptions{
				Upsert:       m.Upsert,
				ArrayFilters: m.ArrayFilters,
				Collation:    m.Collation,
				Hint:         m.Hint,
			})
			opErr = err
			if ur != nil {
				res.MatchedCount += ur.MatchedCount
				res.ModifiedCount += ur.ModifiedCount
				res.UpsertedCount += ur.UpsertedCount
				if ur.UpsertedID != nil {
					res.UpsertedIDs[idx] = ur.UpsertedID
				}
			}
		case *ReplaceOneModel:
			ur, err := c.ReplaceOne(ctx, m.Filter, m.Replacement, ReplaceOptions{
				Upsert:    m.Upsert,
				Collation: m.Collation,
				Hint:      m.Hint,
			})
			opErr = err
			if ur != nil {
				res.MatchedCount += ur.MatchedCount
				res.ModifiedCount += ur.ModifiedCount
				res.UpsertedCount += ur.UpsertedCount
				if ur.UpsertedID != nil {
					res.UpsertedIDs[idx] = ur.UpsertedID
				}
			}
		case *DeleteOneModel:
			dr, err := c.DeleteOne(ctx, m.Filter, DeleteOptions{
				Collation: m.Collation,
				Hint:      m.Hint,
			})
			opErr = err
			if dr != nil {
				res.DeletedCount += dr.DeletedCount
			}
		case *DeleteManyModel:
			dr, err := c.DeleteMany(ctx, m.Filter, DeleteOptions{
				Collation: m.Collation,
				Hint:      m.Hint,
			})
			opErr = err
			if dr != nil {
				res.DeletedCount += dr.DeletedCount
			}
		default:
			return res, fmt.Errorf("rawmongo: unsupported WriteModel %T", model)
		}

		if opErr != nil {
			var bwe *BulkWriteException
			var se *ServerError
			if errors.As(opErr, &bwe) {
				for _, we := range bwe.WriteErrors {
					we.Index = idx
					allWriteErrs = append(allWriteErrs, we)
				}
				if bwe.WriteConcernError != nil && firstWCError == nil {
					firstWCError = bwe.WriteConcernError
				}
				allLabels = append(allLabels, bwe.Labels...)
			} else if errors.As(opErr, &se) {
				allWriteErrs = append(allWriteErrs, WriteError{
					Index:    idx,
					Code:     se.Code,
					CodeName: se.CodeName,
					Message:  se.Message,
					ErrInfo:  se.ErrInfo,
				})
				allLabels = append(allLabels, se.Labels...)
			} else {
				return res, opErr
			}
			if ordered {
				break
			}
		}
	}

	if len(allWriteErrs) > 0 || firstWCError != nil {
		return res, &BulkWriteException{
			WriteErrors:       allWriteErrs,
			WriteConcernError: firstWCError,
			Labels:            allLabels,
		}
	}
	return res, nil
}

// ensureDocumentID serializes doc to Raw BSON and ensures it has a top-level `_id` element.
// If doc is a pointer to a struct with an unset `_id` ObjectID field, it populates that field in-place.
func ensureDocumentID(doc any, lim Limits, reg *Registry) (Raw, any, error) {
	if doc == nil {
		return nil, nil, ErrNilDecodeTarget
	}

	// If doc is a pointer to a struct, check if it has an _id field that is currently zero ObjectID.
	rv := reflect.ValueOf(doc)
	if rv.Kind() == reflect.Pointer && !rv.IsNil() && rv.Elem().Kind() == reflect.Struct {
		elem := rv.Elem()
		if plan, err := getStructPlan(elem.Type()); err == nil {
			if fp, ok := plan.byExactName["_id"]; ok && fp.typ == oidType {
				fv := fieldByIndexAlloc(elem, fp.index)
				if fv.CanSet() && fv.Interface().(ObjectID).IsZero() {
					newID := NewObjectID()
					fv.Set(reflect.ValueOf(newID))
				}
			}
		}
	}

	raw, err := toBSONDoc(doc, lim, reg)
	if err != nil {
		return nil, nil, err
	}

	if idRV, err := raw.Lookup("_id"); err == nil && idRV.Type != TypeNull {
		if idRV.Type == TypeObjectID {
			if oid, err := idRV.ObjectID(); err == nil && !oid.IsZero() {
				return raw, oid, nil
			}
		} else {
			return raw, rawValueToGoAny(idRV), nil
		}
	}

	// Prepend generated _id: NewObjectID() at the front of the BSON document.
	newID := NewObjectID()
	// Strip any existing null/zero _id if present or prepend directly if absent.
	if _, err := raw.Lookup("_id"); err != nil {
		// Fast path: insert 17-byte element (TypeObjectID + "_id\x00" + 12-byte oid) right after 4-byte size!
		const idElemLen = 1 + 4 + 12
		out := make(Raw, len(raw)+idElemLen)
		binary.LittleEndian.PutUint32(out[0:4], uint32(int32(len(out))))
		out[4] = byte(TypeObjectID)
		copy(out[5:9], "_id\x00")
		copy(out[9:21], newID[:])
		copy(out[21:], raw[4:])
		return out, newID, nil
	}

	var d D
	if err := UnmarshalWithOptions(raw, &d, lim, reg); err != nil {
		return nil, nil, err
	}
	d.Set("_id", newID)
	marshaled, err := MarshalWithOptions(d, lim, reg)
	if err != nil {
		return nil, nil, err
	}
	return Raw(marshaled), newID, nil
}

func rawValueToGoAny(rv RawValue) any {
	var out any
	if err := UnmarshalValue(rv.Type, rv.Value, &out); err != nil {
		return nil
	}
	return out
}
