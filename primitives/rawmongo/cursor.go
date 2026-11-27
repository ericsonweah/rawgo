package rawmongo

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"time"
)

// SingleResult represents a single BSON document result from FindOne, FindOneAndUpdate,
// FindOneAndReplace, FindOneAndDelete, or RunCommand.
type SingleResult struct {
	raw Raw
	err error
	lim Limits
	reg *Registry
}

// Err returns any error associated with the SingleResult (including ErrNoDocuments).
func (sr *SingleResult) Err() error {
	if sr == nil {
		return ErrNoDocuments
	}
	return sr.err
}

// Raw returns the underlying BSON document bytes or an error.
func (sr *SingleResult) Raw() (Raw, error) {
	if sr == nil {
		return nil, ErrNoDocuments
	}
	if sr.err != nil {
		return nil, sr.err
	}
	if len(sr.raw) == 0 {
		return nil, ErrNoDocuments
	}
	return sr.raw, nil
}

// Decode unmarshals the single document into dst (which must be a non-nil pointer or map).
func (sr *SingleResult) Decode(dst any) error {
	raw, err := sr.Raw()
	if err != nil {
		return err
	}
	return UnmarshalWithOptions(raw, dst, sr.lim, sr.reg)
}

// Cursor iterates over a stream of BSON documents returned by Find, Aggregate,
// ListCollections, or ListIndexes, automatically fetching subsequent batches via getMore
// and releasing server cursor resources via killCursors on Close.
type Cursor struct {
	client     *Client
	dbName     string
	collName   string
	cursorID   int64
	batchSize  int32
	maxTime    time.Duration
	pinnedAddr string
	lim        Limits
	reg        *Registry

	mu                   sync.Mutex
	batch                []Raw
	batchPos             int
	current              Raw
	postBatchResumeToken Raw
	err                  error
	closed               bool
}

func newCursorFromReply(
	client *Client,
	dbName, defaultColl string,
	reply Raw,
	batchSize int32,
	maxTime time.Duration,
) (*Cursor, error) {
	curRV, err := reply.Lookup("cursor")
	if err != nil || curRV.Type != TypeEmbeddedDoc {
		return nil, fmt.Errorf("rawmongo: command reply missing cursor subdocument")
	}
	curDoc := curRV.Document()

	var cursorID int64
	if idRV, err := curDoc.Lookup("id"); err == nil {
		cursorID, _ = idRV.AsInt64()
	}

	collName := defaultColl
	if nsRV, err := curDoc.Lookup("ns"); err == nil {
		if ns, ok := nsRV.StringValueOK(); ok {
			if dot := strings.IndexByte(ns, '.'); dot >= 0 && dot+1 < len(ns) {
				dbName = ns[:dot]
				collName = ns[dot+1:]
			}
		}
	}

	batchDocs, err := extractBatchDocs(curDoc, "firstBatch")
	if err != nil {
		return nil, err
	}

	var pbrt Raw
	if pbRV, err := curDoc.Lookup("postBatchResumeToken"); err == nil && pbRV.Type == TypeEmbeddedDoc {
		pbrt = pbRV.Document().Clone()
	}

	return &Cursor{
		client:               client,
		dbName:               dbName,
		collName:             collName,
		cursorID:             cursorID,
		batchSize:            batchSize,
		maxTime:              maxTime,
		lim:                  client.opts.Limits,
		reg:                  client.opts.Registry,
		batch:                batchDocs,
		batchPos:             0,
		postBatchResumeToken: pbrt,
	}, nil
}

func newSliceCursor(client *Client, docs []Raw) *Cursor {
	lim := DefaultLimits()
	var reg *Registry
	if client != nil {
		lim = client.opts.Limits
		reg = client.opts.Registry
	}
	return &Cursor{
		client:   client,
		lim:      lim,
		reg:      reg,
		batch:    docs,
		batchPos: 0,
	}
}

func extractBatchDocs(curDoc Raw, field string) ([]Raw, error) {
	bRV, err := curDoc.Lookup(field)
	if err != nil || bRV.Type != TypeArray {
		return nil, nil
	}
	elems, err := bRV.Array().Elements()
	if err != nil {
		return nil, err
	}
	out := make([]Raw, 0, len(elems))
	for _, el := range elems {
		if el.Value().Type == TypeEmbeddedDoc {
			out = append(out, el.Value().Document().Clone())
		}
	}
	return out, nil
}

// ID returns the server-side cursor ID (0 if the cursor has been exhausted or closed on the server).
func (c *Cursor) ID() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cursorID
}

// RemainingBatchLength returns the number of unread documents currently buffered in memory.
func (c *Cursor) RemainingBatchLength() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.batchPos >= len(c.batch) {
		return 0
	}
	return len(c.batch) - c.batchPos
}

// PostBatchResumeToken returns the most recent postBatchResumeToken reported by the server.
func (c *Cursor) PostBatchResumeToken() Raw {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.postBatchResumeToken
}

// Current returns the raw BSON document at the current cursor position.
func (c *Cursor) Current() Raw {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.current
}

// Err returns the first error encountered during iteration, if any.
func (c *Cursor) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// Next advances the cursor to the next document, issuing getMore requests as needed.
// Returns false when no more documents remain or an error occurs (check c.Err()).
func (c *Cursor) Next(ctx context.Context) bool {
	c.mu.Lock()
	if c.closed || c.err != nil {
		c.mu.Unlock()
		return false
	}
	if c.batchPos < len(c.batch) {
		c.current = c.batch[c.batchPos]
		c.batchPos++
		if c.batchPos >= len(c.batch) && c.cursorID == 0 {
			c.closed = true
		}
		c.mu.Unlock()
		return true
	}
	if c.cursorID == 0 {
		c.closed = true
		c.mu.Unlock()
		return false
	}
	c.mu.Unlock()

	for {
		if ctx.Err() != nil {
			c.mu.Lock()
			c.err = ctx.Err()
			c.mu.Unlock()
			return false
		}
		hasDocs, err := c.fetchNextBatch(ctx)
		if err != nil {
			c.mu.Lock()
			c.err = err
			c.mu.Unlock()
			return false
		}
		if hasDocs {
			c.mu.Lock()
			c.current = c.batch[0]
			c.batchPos = 1
			if c.batchPos >= len(c.batch) && c.cursorID == 0 {
				c.closed = true
			}
			c.mu.Unlock()
			return true
		}
		c.mu.Lock()
		cid := c.cursorID
		if cid == 0 {
			c.closed = true
		}
		c.mu.Unlock()
		if cid == 0 {
			return false
		}
	}
}

// TryNext advances the cursor if a document is available either in the current batch
// or from a single getMore round trip without looping indefinitely on empty batches.
func (c *Cursor) TryNext(ctx context.Context) bool {
	c.mu.Lock()
	if c.closed || c.err != nil {
		c.mu.Unlock()
		return false
	}
	if c.batchPos < len(c.batch) {
		c.current = c.batch[c.batchPos]
		c.batchPos++
		c.mu.Unlock()
		return true
	}
	if c.cursorID == 0 {
		c.closed = true
		c.mu.Unlock()
		return false
	}
	c.mu.Unlock()

	hasDocs, err := c.fetchNextBatch(ctx)
	if err != nil {
		c.mu.Lock()
		c.err = err
		c.mu.Unlock()
		return false
	}
	if !hasDocs {
		return false
	}
	c.mu.Lock()
	c.current = c.batch[0]
	c.batchPos = 1
	c.mu.Unlock()
	return true
}

func (c *Cursor) fetchNextBatch(ctx context.Context) (bool, error) {
	c.mu.Lock()
	cid := c.cursorID
	collName := c.collName
	dbName := c.dbName
	batchSize := c.batchSize
	maxTime := c.maxTime
	pinned := c.pinnedAddr
	c.mu.Unlock()

	if cid == 0 || c.client == nil {
		return false, nil
	}

	cmd := D{
		{Key: "getMore", Value: cid},
		{Key: "collection", Value: collName},
	}
	if batchSize > 0 {
		cmd = append(cmd, E{Key: "batchSize", Value: batchSize})
	}
	if maxTime > 0 {
		cmd = append(cmd, E{Key: "maxTimeMS", Value: int64(maxTime / time.Millisecond)})
	}

	reply, err := c.client.executeCommand(ctx, commandSpec{
		db:         dbName,
		cmd:        cmd,
		pinnedAddr: pinned,
	})
	if err != nil {
		return false, err
	}

	curRV, err := reply.Lookup("cursor")
	if err != nil || curRV.Type != TypeEmbeddedDoc {
		return false, fmt.Errorf("rawmongo: getMore reply missing cursor subdocument")
	}
	curDoc := curRV.Document()

	var newID int64
	if idRV, err := curDoc.Lookup("id"); err == nil {
		newID, _ = idRV.AsInt64()
	}
	nextDocs, err := extractBatchDocs(curDoc, "nextBatch")
	if err != nil {
		return false, err
	}

	var pbrt Raw
	if pbRV, err := curDoc.Lookup("postBatchResumeToken"); err == nil && pbRV.Type == TypeEmbeddedDoc {
		pbrt = pbRV.Document().Clone()
	}

	c.mu.Lock()
	c.cursorID = newID
	c.batch = nextDocs
	c.batchPos = 0
	if len(pbrt) > 0 {
		c.postBatchResumeToken = pbrt
	}
	c.mu.Unlock()

	return len(nextDocs) > 0, nil
}

// Decode unmarshals the current document into dst.
func (c *Cursor) Decode(dst any) error {
	c.mu.Lock()
	cur := c.current
	err := c.err
	c.mu.Unlock()
	if err != nil {
		return err
	}
	if len(cur) == 0 {
		return ErrCursorClosed
	}
	return UnmarshalWithOptions(cur, dst, c.lim, c.reg)
}

// All iterates through all remaining documents in the cursor, decodes them into
// resultsPtr (which must be a non-nil pointer to a slice), and closes the cursor.
func (c *Cursor) All(ctx context.Context, resultsPtr any) error {
	if resultsPtr == nil {
		return ErrNilDecodeTarget
	}
	rv := reflect.ValueOf(resultsPtr)
	if rv.Kind() != reflect.Pointer || rv.IsNil() || rv.Elem().Kind() != reflect.Slice {
		return fmt.Errorf("%w: Cursor.All requires a non-nil pointer to a slice", ErrNilDecodeTarget)
	}
	sliceVal := rv.Elem()
	elemType := sliceVal.Type().Elem()

	defer func() { _ = c.Close(ctx) }()

	for c.Next(ctx) {
		elemPtr := reflect.New(elemType)
		if err := c.Decode(elemPtr.Interface()); err != nil {
			return err
		}
		sliceVal = reflect.Append(sliceVal, elemPtr.Elem())
	}
	if err := c.Err(); err != nil {
		return err
	}
	rv.Elem().Set(sliceVal)
	return nil
}

// Close releases any server-side cursor resources via killCursors and marks the cursor closed.
func (c *Cursor) Close(ctx context.Context) error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	cid := c.cursorID
	c.cursorID = 0
	c.batch = nil
	dbName := c.dbName
	collName := c.collName
	pinned := c.pinnedAddr
	c.mu.Unlock()

	if cid == 0 || c.client == nil {
		return nil
	}
	cmd := D{
		{Key: "killCursors", Value: collName},
		{Key: "cursors", Value: A{cid}},
	}
	_, err := c.client.executeCommand(ctx, commandSpec{
		db:         dbName,
		cmd:        cmd,
		pinnedAddr: pinned,
	})
	return err
}

// TypedCursor wraps *Cursor with compile-time generic decoding for model type T.
type TypedCursor[T any] struct {
	cur      *Cursor
	onDecode func(item *T)
	postLoad func(ctx context.Context, item *T) error
}

// NewTypedCursor wraps an untyped *Cursor into a TypedCursor[T].
func NewTypedCursor[T any](cur *Cursor) *TypedCursor[T] {
	return &TypedCursor[T]{cur: cur}
}

// Next advances to the next document.
func (tc *TypedCursor[T]) Next(ctx context.Context) bool {
	if tc == nil || tc.cur == nil {
		return false
	}
	return tc.cur.Next(ctx)
}

// Current returns the raw BSON bytes of the current document.
func (tc *TypedCursor[T]) Current() Raw {
	if tc == nil || tc.cur == nil {
		return nil
	}
	return tc.cur.Current()
}

// Decode unmarshals and returns the current document as T.
func (tc *TypedCursor[T]) Decode(ctx ...context.Context) (T, error) {
	var out T
	if tc == nil || tc.cur == nil {
		return out, ErrCursorClosed
	}
	if err := tc.cur.Decode(&out); err != nil {
		return out, err
	}
	if tc.onDecode != nil {
		tc.onDecode(&out)
	}
	if tc.postLoad != nil {
		c := context.Background()
		if len(ctx) > 0 && ctx[0] != nil {
			c = ctx[0]
		}
		if err := tc.postLoad(c, &out); err != nil {
			return out, err
		}
	}
	return out, nil
}

// All consumes the entire cursor and returns a typed slice []T.
func (tc *TypedCursor[T]) All(ctx context.Context) ([]T, error) {
	if tc == nil || tc.cur == nil {
		return nil, nil
	}
	defer func() { _ = tc.cur.Close(ctx) }()
	var out []T
	for tc.cur.Next(ctx) {
		item, err := tc.Decode(ctx)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	if err := tc.cur.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// ForEach streams every document through fn without buffering the entire result set in memory.
func (tc *TypedCursor[T]) ForEach(ctx context.Context, fn func(T) error) error {
	if tc == nil || tc.cur == nil {
		return nil
	}
	defer func() { _ = tc.cur.Close(ctx) }()
	for tc.cur.Next(ctx) {
		item, err := tc.Decode(ctx)
		if err != nil {
			return err
		}
		if err := fn(item); err != nil {
			return err
		}
	}
	return tc.cur.Err()
}

// Err returns any error encountered during cursor iteration.
func (tc *TypedCursor[T]) Err() error {
	if tc == nil || tc.cur == nil {
		return nil
	}
	return tc.cur.Err()
}

// Close closes the underlying cursor.
func (tc *TypedCursor[T]) Close(ctx context.Context) error {
	if tc == nil || tc.cur == nil {
		return nil
	}
	return tc.cur.Close(ctx)
}
