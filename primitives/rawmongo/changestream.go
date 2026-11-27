package rawmongo

import (
	"context"
	"errors"
	"net"
	"time"
)

// FullDocumentOption configures how change streams return the modified document on update events.
type FullDocumentOption string

const (
	FullDocumentDefault       FullDocumentOption = "default"
	FullDocumentUpdateLookup  FullDocumentOption = "updateLookup"
	FullDocumentWhenAvailable FullDocumentOption = "whenAvailable"
	FullDocumentRequired      FullDocumentOption = "required"
)

// ChangeStreamOptions configures a Collection, Database, or Client ChangeStream.
type ChangeStreamOptions struct {
	FullDocument             FullDocumentOption
	FullDocumentBeforeChange FullDocumentOption
	ResumeAfter              Raw
	StartAfter               Raw
	StartAtOperationTime     *Timestamp
	BatchSize                int32
	MaxAwaitTime             time.Duration
	Collation                *Collation
	ShowExpandedEvents       bool
}

// ChangeNamespace identifies the database and collection of a ChangeEvent.
type ChangeNamespace struct {
	Database   string `bson:"db" json:"db"`
	Collection string `bson:"coll" json:"coll"`
}

// UpdateDescription describes updated and removed fields in an "update" ChangeEvent.
type UpdateDescription struct {
	UpdatedFields   M        `bson:"updatedFields,omitempty" json:"updated_fields,omitempty"`
	RemovedFields   []string `bson:"removedFields,omitempty" json:"removed_fields,omitempty"`
	TruncatedArrays []M      `bson:"truncatedArrays,omitempty" json:"truncated_arrays,omitempty"`
}

// ChangeEvent represents a typed MongoDB change stream notification document.
type ChangeEvent[T any] struct {
	ID                       Raw                `bson:"_id" json:"_id"`
	OperationType            string             `bson:"operationType" json:"operation_type"`
	FullDocument             T                  `bson:"fullDocument,omitempty" json:"full_document,omitempty"`
	FullDocumentBeforeChange *T                 `bson:"fullDocumentBeforeChange,omitempty" json:"full_document_before_change,omitempty"`
	Ns                       ChangeNamespace    `bson:"ns" json:"ns"`
	DocumentKey              M                  `bson:"documentKey,omitempty" json:"document_key,omitempty"`
	UpdateDescription        *UpdateDescription `bson:"updateDescription,omitempty" json:"update_description,omitempty"`
	ClusterTime              Timestamp          `bson:"clusterTime,omitempty" json:"cluster_time,omitempty"`
}

// ChangeStream observes real-time document changes on a Collection, Database, or Client
// and automatically resumes using its latest resume token across transient network or primary stepdown errors.
type ChangeStream[T any] struct {
	db          *Database
	collName    string
	allCluster  bool
	userStages  A
	opts        ChangeStreamOptions
	cur         *Cursor
	resumeToken Raw
	current     Raw
	err         error
	closed      bool
}

// Watch opens a ChangeStream[M] on the collection.
func (c *Collection) Watch(ctx context.Context, pipeline any, opts ...ChangeStreamOptions) (*ChangeStream[M], error) {
	return WatchTyped[M](ctx, c, pipeline, opts...)
}

// WatchTyped opens a typed ChangeStream[T] on coll.
func WatchTyped[T any](ctx context.Context, coll *Collection, pipeline any, opts ...ChangeStreamOptions) (*ChangeStream[T], error) {
	return newChangeStream[T](ctx, coll.db, coll.name, false, pipeline, opts...)
}

// Watch opens a database-wide ChangeStream[M] observing all collections in db.
func (db *Database) Watch(ctx context.Context, pipeline any, opts ...ChangeStreamOptions) (*ChangeStream[M], error) {
	return newChangeStream[M](ctx, db, "", false, pipeline, opts...)
}

// Watch opens a cluster-wide ChangeStream[M] observing all databases on the deployment.
func (c *Client) Watch(ctx context.Context, pipeline any, opts ...ChangeStreamOptions) (*ChangeStream[M], error) {
	return newChangeStream[M](ctx, c.Database("admin"), "", true, pipeline, opts...)
}

func newChangeStream[T any](
	ctx context.Context,
	db *Database,
	collName string,
	allCluster bool,
	pipeline any,
	opts ...ChangeStreamOptions,
) (*ChangeStream[T], error) {
	var userStages A
	if pipeline != nil {
		var err error
		userStages, _, err = normalizePipelineStages(pipeline, db.client.opts.Limits, db.client.opts.Registry)
		if err != nil {
			return nil, err
		}
	}
	var resolved ChangeStreamOptions
	if len(opts) > 0 {
		resolved = opts[0]
	}
	cs := &ChangeStream[T]{
		db:         db,
		collName:   collName,
		allCluster: allCluster,
		userStages: userStages,
		opts:       resolved,
	}
	if len(resolved.StartAfter) > 0 {
		cs.resumeToken = resolved.StartAfter.Clone()
	} else if len(resolved.ResumeAfter) > 0 {
		cs.resumeToken = resolved.ResumeAfter.Clone()
	}
	if err := cs.openCursor(ctx, false); err != nil {
		return nil, err
	}
	return cs, nil
}

func (cs *ChangeStream[T]) openCursor(ctx context.Context, isResume bool) error {
	spec := D{}
	if cs.allCluster {
		spec = append(spec, E{Key: "allChangesForCluster", Value: true})
	}
	if cs.opts.FullDocument != "" {
		spec = append(spec, E{Key: "fullDocument", Value: string(cs.opts.FullDocument)})
	}
	if cs.opts.FullDocumentBeforeChange != "" {
		spec = append(spec, E{Key: "fullDocumentBeforeChange", Value: string(cs.opts.FullDocumentBeforeChange)})
	}
	if cs.opts.ShowExpandedEvents {
		spec = append(spec, E{Key: "showExpandedEvents", Value: true})
	}

	if isResume && len(cs.resumeToken) > 0 {
		spec = append(spec, E{Key: "resumeAfter", Value: cs.resumeToken})
	} else {
		if len(cs.opts.StartAfter) > 0 {
			spec = append(spec, E{Key: "startAfter", Value: cs.opts.StartAfter})
		} else if len(cs.opts.ResumeAfter) > 0 {
			spec = append(spec, E{Key: "resumeAfter", Value: cs.opts.ResumeAfter})
		} else if cs.opts.StartAtOperationTime != nil {
			spec = append(spec, E{Key: "startAtOperationTime", Value: *cs.opts.StartAtOperationTime})
		}
	}

	stages := make(A, 0, len(cs.userStages)+1)
	stages = append(stages, D{{Key: "$changeStream", Value: spec}})
	stages = append(stages, cs.userStages...)

	aggOpts := AggregateOptions{
		BatchSize: cs.opts.BatchSize,
		Collation: cs.opts.Collation,
		MaxTime:   cs.opts.MaxAwaitTime,
	}
	cur, err := executeAggregate(ctx, cs.db, cs.collName, stages, cs.db.readPreference, cs.db.readConcern, cs.db.writeConcern, aggOpts)
	if err != nil {
		return err
	}
	cs.cur = cur
	if pbrt := cur.PostBatchResumeToken(); len(pbrt) > 0 {
		cs.resumeToken = pbrt.Clone()
	}
	return nil
}

// ResumeToken returns the latest `_id` or `postBatchResumeToken` observed by the ChangeStream.
func (cs *ChangeStream[T]) ResumeToken() Raw {
	return cs.resumeToken
}

// Current returns the raw BSON bytes of the current change event document.
func (cs *ChangeStream[T]) Current() Raw {
	return cs.current
}

// Err returns the terminal error of the ChangeStream, if any.
func (cs *ChangeStream[T]) Err() error {
	return cs.err
}

// Next blocks until the next change event arrives, ctx is canceled, or the stream closes.
// Automatically resumes once if a transient network or resumable server error occurs.
func (cs *ChangeStream[T]) Next(ctx context.Context) bool {
	return cs.advance(ctx, false)
}

// TryNext checks if a change event is immediately available in the current batch or via a single getMore.
func (cs *ChangeStream[T]) TryNext(ctx context.Context) bool {
	return cs.advance(ctx, true)
}

func (cs *ChangeStream[T]) advance(ctx context.Context, tryOnly bool) bool {
	if cs.closed || cs.err != nil || cs.cur == nil {
		return false
	}

	var ok bool
	if tryOnly {
		ok = cs.cur.TryNext(ctx)
	} else {
		ok = cs.cur.Next(ctx)
	}
	if ok {
		cs.updateCurrentFromCursor()
		return true
	}

	curErr := cs.cur.Err()
	if curErr == nil {
		if pbrt := cs.cur.PostBatchResumeToken(); len(pbrt) > 0 {
			cs.resumeToken = pbrt.Clone()
		}
		return false
	}

	if !isResumableError(curErr) || ctx.Err() != nil {
		cs.err = curErr
		return false
	}

	// Attempt automatic resume using the latest resumeToken!
	_ = cs.cur.Close(ctx)
	cs.db.client.metrics.retriesTotal.Add(1)
	if err := cs.openCursor(ctx, true); err != nil {
		cs.err = err
		return false
	}
	if tryOnly {
		ok = cs.cur.TryNext(ctx)
	} else {
		ok = cs.cur.Next(ctx)
	}
	if ok {
		cs.updateCurrentFromCursor()
		return true
	}
	cs.err = cs.cur.Err()
	return false
}

func (cs *ChangeStream[T]) updateCurrentFromCursor() {
	cs.current = cs.cur.Current()
	if idRV, err := cs.current.Lookup("_id"); err == nil && idRV.Type == TypeEmbeddedDoc {
		cs.resumeToken = idRV.Document().Clone()
	} else if pbrt := cs.cur.PostBatchResumeToken(); len(pbrt) > 0 {
		cs.resumeToken = pbrt.Clone()
	}
}

func isResumableError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var se *ServerError
	if errors.As(err, &se) {
		return se.IsResumableChangeStreamError()
	}
	var netErr net.Error
	return errors.As(err, &netErr) || errors.Is(err, net.ErrClosed)
}

// Decode unmarshals the current change stream document into a typed ChangeEvent[T].
func (cs *ChangeStream[T]) Decode() (ChangeEvent[T], error) {
	var evt ChangeEvent[T]
	if cs.err != nil {
		return evt, cs.err
	}
	if len(cs.current) == 0 {
		return evt, ErrCursorClosed
	}
	err := UnmarshalWithOptions(cs.current, &evt, cs.db.client.opts.Limits, cs.db.client.opts.Registry)
	return evt, err
}

// Close closes the underlying cursor and marks the ChangeStream closed.
func (cs *ChangeStream[T]) Close(ctx context.Context) error {
	if cs.closed {
		return nil
	}
	cs.closed = true
	if cs.cur != nil {
		return cs.cur.Close(ctx)
	}
	return nil
}
