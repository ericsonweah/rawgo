package mvc

import (
	"context"
	"errors"

	"github.com/ericsonweah/rawgo/primitives/bson"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/rawmongo"
)

// ErrMongoNotConfigured is returned when a MongoDB operation is invoked on an App
// that was constructed without MONGO_URI or Options.MongoOptions.
var ErrMongoNotConfigured = errors.New("mvc: MongoDB is not configured on this App instance")

// RegisterMongoMigrations registers versioned MongoDB database evolution migrations
// on app.MongoMigrator to run automatically during app.Start(ctx) or manually via app.MongoMigrator.Up(ctx).
func (app *App) RegisterMongoMigrations(migrations ...rawmongo.Migration) error {
	if app == nil || app.MongoMigrator == nil {
		return ErrMongoNotConfigured
	}
	app.MongoMigrator.Register(migrations...)
	app.mongoMigrationsCount += len(migrations)
	return nil
}

// MongoModel returns a fluent *rawmongo.ModelQuery[T] bound to app.MongoDB.
func MongoModel[T any](app *App) *rawmongo.ModelQuery[T] {
	if app == nil || app.MongoDB == nil {
		return nil
	}
	return rawmongo.Model[T](app.MongoDB)
}

// MongoRepository returns a generic *rawmongo.Repository[T] bound to app.MongoDB.
func MongoRepository[T any](app *App, customCollection ...string) *rawmongo.Repository[T] {
	if app == nil || app.MongoDB == nil {
		return nil
	}
	return rawmongo.NewRepository[T](app.MongoDB, customCollection...)
}

// AutoMigrateMongo ensures the collection for model T exists in app.MongoDB, safely reconciles
// all declared model indexes, and optionally applies the model's $jsonSchema validator.
func AutoMigrateMongo[T any](ctx context.Context, app *App, opts ...rawmongo.AutoMigrateOptions) (*rawmongo.IndexReconcileReport, error) {
	if app == nil || app.MongoDB == nil {
		return nil, ErrMongoNotConfigured
	}
	return rawmongo.AutoMigrate[T](ctx, app.MongoDB, opts...)
}

// WithMongoTransaction executes fn inside a retryable multi-document MongoDB transaction
// on app.MongoClient using rawmongo's public Session & WithTransaction API.
func WithMongoTransaction(
	ctx context.Context,
	app *App,
	fn func(sc rawmongo.SessionContext) (any, error),
	opts ...rawmongo.TransactionOptions,
) (any, error) {
	if app == nil || app.MongoClient == nil {
		return nil, ErrMongoNotConfigured
	}
	return app.MongoClient.WithTransaction(ctx, fn, opts...)
}

// WithMongoTransactionEvents executes fn inside a retryable multi-document MongoDB transaction
// and provides a transactional outbox callback (publishAfterCommit). Events queued via
// publishAfterCommit are discarded if a transaction attempt rolls back or retries, and are
// published to app.Events strictly after the MongoDB transaction commits.
func WithMongoTransactionEvents(
	ctx context.Context,
	app *App,
	fn func(sc rawmongo.SessionContext, publishAfterCommit func(event.Event)) (any, error),
	opts ...rawmongo.TransactionOptions,
) (any, error) {
	if app == nil || app.MongoClient == nil {
		return nil, ErrMongoNotConfigured
	}
	var committedEvents []event.Event
	res, err := app.MongoClient.WithTransaction(ctx, func(sc rawmongo.SessionContext) (any, error) {
		// Reset pending events at the start of each transaction attempt so transient retries never duplicate events.
		var attemptEvents []event.Event
		out, fnErr := fn(sc, func(ev event.Event) {
			attemptEvents = append(attemptEvents, ev)
		})
		if fnErr != nil {
			return nil, fnErr
		}
		committedEvents = attemptEvents
		return out, nil
	}, opts...)
	if err != nil {
		return nil, err
	}
	for _, ev := range committedEvents {
		_ = app.Events.Publish(ctx, ev)
	}
	return res, nil
}

// BSONToMongoRaw performs a zero-copy cast of a rawgo-bson bson.Raw document
// into a rawgo-rawmongo rawmongo.Raw wire document.
func BSONToMongoRaw(doc bson.Raw) rawmongo.Raw {
	return rawmongo.Raw(doc)
}

// MongoRawToBSON performs a zero-copy cast of a rawgo-rawmongo rawmongo.Raw wire document
// into a rawgo-bson bson.Raw document.
func MongoRawToBSON(doc rawmongo.Raw) bson.Raw {
	return bson.Raw(doc)
}

// MarshalBSONForMongo marshals any Go value or rawgo-bson document (bson.D, bson.M, struct)
// via rawgo-bson's public API and returns a rawmongo.Raw document ready for wire transmission.
func MarshalBSONForMongo(v any) (rawmongo.Raw, error) {
	b, err := bson.Marshal(v)
	if err != nil {
		return nil, err
	}
	return rawmongo.Raw(b), nil
}

// UnmarshalMongoRawWithBSON decodes a rawmongo.Raw wire document into dst using rawgo-bson's public API.
func UnmarshalMongoRawWithBSON(doc rawmongo.Raw, dst any) error {
	return bson.Unmarshal(doc, dst)
}
