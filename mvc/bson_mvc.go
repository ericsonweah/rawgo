package mvc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/bson"
	"github.com/ericsonweah/rawgo/primitives/cache"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// Standard BSON & Extended JSON HTTP media types.
const (
	MIMEApplicationBSON    = "application/bson"
	MIMEApplicationExtJSON = "application/vnd.mongodb.extjson+json"
)

const bsonScalarEnvelopeKey = "__rawgo_bson_scalar__"

// BSONCacheCodec adapts the standalone rawgo-bson primitive into a cache.Codec
// for L2 / persistent cache tiers (FileBackend, RedisBackend, TieredCache).
// Document values serialize directly as BSON 1.1 documents; standalone scalars or
// slices are transparently wrapped in a single-key BSON envelope so all Go types
// round-trip losslessly (including ObjectID, Decimal128, DateTime, and Binary).
type BSONCacheCodec struct {
	Limits   bson.Limits
	Registry *bson.Registry
}

var _ cache.Codec = BSONCacheCodec{}

// Name returns the codec identifier "bson".
func (BSONCacheCodec) Name() string { return "bson" }

// Marshal encodes v into BSON 1.1 bytes using rawgo-bson's public API.
func (c BSONCacheCodec) Marshal(v any) ([]byte, error) {
	out, err := bson.MarshalWithOptions(v, c.Limits, c.Registry)
	if err == nil {
		return out, nil
	}
	if errors.Is(err, bson.ErrNonDocumentValue) {
		return bson.MarshalWithOptions(bson.D{{Key: bsonScalarEnvelopeKey, Value: v}}, c.Limits, c.Registry)
	}
	return nil, err
}

// Unmarshal decodes BSON 1.1 bytes from data into dst using rawgo-bson's public API.
func (c BSONCacheCodec) Unmarshal(data []byte, dst any) error {
	if err := bson.Raw(data).ValidateWithLimits(c.Limits); err != nil {
		return err
	}
	if rv, err := bson.Raw(data).Lookup(bsonScalarEnvelopeKey); err == nil {
		return bson.UnmarshalValueWithOptions(rv.Type, rv.Value, dst, c.Limits, c.Registry)
	}
	return bson.UnmarshalWithOptions(data, dst, c.Limits, c.Registry)
}

// WriteBSON serializes doc as a BSON 1.1 binary HTTP response with Content-Type: application/bson.
func WriteBSON(w http.ResponseWriter, status int, doc any) error {
	payload, err := bson.Marshal(doc)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", MIMEApplicationBSON)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_, err = w.Write(payload)
	return err
}

// WriteExtJSON serializes doc as Canonical or Relaxed MongoDB Extended JSON v2 over HTTP.
func WriteExtJSON(w http.ResponseWriter, status int, doc any, canonical bool) error {
	payload, err := bson.MarshalExtJSON(doc, canonical)
	if err != nil {
		return err
	}
	if canonical {
		w.Header().Set("Content-Type", MIMEApplicationExtJSON+"; charset=utf-8")
	} else {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_, err = w.Write(payload)
	return err
}

// NegotiateBSON writes wire BSON (application/bson), Canonical Extended JSON
// (application/vnd.mongodb.extjson+json), or Relaxed Extended JSON (default JSON)
// according to the incoming HTTP Accept header.
func NegotiateBSON(w http.ResponseWriter, r *http.Request, status int, doc any) error {
	accept := r.Header.Get("Accept")
	switch {
	case strings.Contains(accept, MIMEApplicationBSON):
		return WriteBSON(w, status, doc)
	case strings.Contains(accept, MIMEApplicationExtJSON):
		return WriteExtJSON(w, status, doc, true)
	default:
		return WriteExtJSON(w, status, doc, false)
	}
}

// BindBSON safely reads, bounds, validates, and unmarshals an HTTP request body
// encoded as application/bson (or Extended JSON when Content-Type contains json)
// into dst using StrictLimits() by default.
func BindBSON(r *http.Request, dst any, customLimits ...bson.Limits) error {
	if r == nil || r.Body == nil {
		return bson.ErrTruncatedInput
	}
	lim := bson.StrictLimits()
	if len(customLimits) > 0 {
		lim = customLimits[0]
	}
	maxBytes := lim.MaxDocumentSize
	if maxBytes <= 0 {
		maxBytes = bson.DefaultMaxDocumentSize
	}

	limited := io.LimitReader(r.Body, int64(maxBytes)+1)
	body, err := io.ReadAll(limited)
	if err != nil {
		return err
	}
	if len(body) > maxBytes {
		return bson.ErrDocumentTooLarge
	}

	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.Contains(ct, "json") {
		return bson.UnmarshalExtJSONWithOptions(body, strings.Contains(ct, "extjson"), dst, lim, nil)
	}
	return bson.UnmarshalWithLimits(body, dst, lim)
}

// ExportTableBSON streams all records in table from app.DB as deterministic sorted-key
// BSON 1.1 documents (compatible with mongodump / bsondump .bson streams).
func (app *App) ExportTableBSON(ctx context.Context, table string, w io.Writer) (int, error) {
	if app == nil || app.DB == nil {
		return 0, errors.New("mvc: App.DB is nil")
	}
	var records []store.Record
	if err := app.DB.WithReadTx(ctx, func(tx *store.Tx) error {
		var err error
		records, err = tx.Find(table, nil, func(a, b store.Record) bool {
			return a.String("id") < b.String("id")
		}, 0)
		return err
	}); err != nil {
		return 0, err
	}

	enc := bson.NewEncoder(w)
	lim := bson.DefaultLimits()
	lim.SortMapKeys = true
	enc.SetLimits(lim)

	for _, rec := range records {
		if err := enc.Encode(map[string]any(rec)); err != nil {
			return 0, fmt.Errorf("mvc: export record %q: %w", rec.String("id"), err)
		}
	}
	return len(records), nil
}

// ImportTableBSON reads concatenated BSON 1.1 documents from r and atomically upserts
// them into table inside a single ACID store transaction.
func (app *App) ImportTableBSON(ctx context.Context, table string, r io.Reader) (int, error) {
	if app == nil || app.DB == nil {
		return 0, errors.New("mvc: App.DB is nil")
	}
	dec := bson.NewDecoder(r)
	var docs []store.Record
	for {
		var m map[string]any
		err := dec.Decode(&m)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return 0, err
		}
		docs = append(docs, store.Record(m))
	}

	if err := app.DB.WithTx(ctx, func(tx *store.Tx) error {
		for _, rec := range docs {
			if _, err := tx.Upsert(table, rec); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return 0, err
	}
	return len(docs), nil
}
