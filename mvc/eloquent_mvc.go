package mvc

import (
	"context"
	"errors"

	"rawgo.local/primitives/store"
)

// Model starts a new Eloquent v2.0 *store.ModelQuery[T] bound to app.DB through the
// standalone rawgo.local/primitives/store public API.
func Model[T any](app *App) *store.ModelQuery[T] {
	if app == nil || app.DB == nil {
		return store.Model[T](nil)
	}
	return store.Model[T](app.DB)
}

// ModelTx starts a new Eloquent v2.0 *store.ModelQuery[T] bound to an active *store.Tx transaction.
func ModelTx[T any](tx *store.Tx) *store.ModelQuery[T] {
	return store.ModelTx[T](tx)
}

// Observe registers a dedicated store.Observer[T] (or store.FuncObserver[T]) on app.DB for model T.
// All 13 lifecycle stages also automatically publish telemetry events ("eloquent.<table>.<stage>")
// onto app.Events and increment rawgo_store_events_total on app.Metrics.
func Observe[T any](app *App, observer store.Observer[T]) {
	if app == nil || app.DB == nil || observer == nil {
		return
	}
	store.Observe[T](app.DB, observer)
}

// RegisterGlobalScope registers a named store.ModelScope[T] on app.DB that is automatically
// applied to all queries for model T unless bypassed with .WithoutGlobalScopes(...).
func RegisterGlobalScope[T any](app *App, name string, scope store.ModelScope[T]) {
	if app == nil || app.DB == nil || scope == nil {
		return
	}
	store.RegisterGlobalScope[T](app.DB, name, scope)
}

// AutoMigrate creates or evolves the database table for struct model T in app.DB based on its `db:"..."` tags.
func AutoMigrate[T any](ctx context.Context, app *App) error {
	if app == nil || app.DB == nil {
		return errors.New("mvc: app.DB is not initialized")
	}
	return store.AutoMigrate[T](ctx, app.DB)
}

// NewFactory creates a deterministic model *store.Factory[T] bound to app.DB.
func NewFactory[T any](app *App, definition func(seq int) T) *store.Factory[T] {
	if app == nil {
		return store.NewFactory[T](nil, definition)
	}
	return store.NewFactory[T](app.DB, definition)
}

// Pivot returns a *store.PivotQuery[T] for managing a BelongsToMany pivot relationship
// (Attach, Detach, Sync, Toggle, UpdateExistingPivot, PivotRecords) on app.DB.
func Pivot[T any](app *App, parentModelOrID any, relation string) *store.PivotQuery[T] {
	if app == nil {
		return store.Pivot[T](nil, parentModelOrID, relation)
	}
	return store.Pivot[T](app.DB, parentModelOrID, relation)
}

// ToMap serializes model T to a map[string]any, omitting `db:"hidden"` fields and merging Appends().
func ToMap[T any](model T) map[string]any {
	return store.ToMap(model)
}

// SliceToMaps serializes a slice of models T to []map[string]any, omitting `db:"hidden"` fields and merging Appends().
func SliceToMaps[T any](models []T) []map[string]any {
	return store.SliceToMaps(models)
}

// ToJSON serializes model T to JSON bytes while omitting `db:"hidden"` fields and merging Appends().
func ToJSON[T any](model T) ([]byte, error) {
	return store.ToJSON(model)
}

// DiffModels computes the column-level *store.DirtyChanges between oldModel and newModel.
func DiffModels[T any](oldModel, newModel T) *store.DirtyChanges {
	return store.DiffModels(oldModel, newModel)
}
