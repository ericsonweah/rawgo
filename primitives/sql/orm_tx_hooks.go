package rawsql

import (
	"context"
	"reflect"
)

// ============================================================================
// Model Lifecycle Hook Contracts (Transaction- and Context-Bound)
// ============================================================================
//
// Hook Execution Order & Transaction Participation:
//   - Create / CreateMany:
//       1. BeforeSave(ctx, exec)
//       2. BeforeCreate(ctx, exec)
//       3. Populate automatic created_at / updated_at timestamps (unless WithoutTimestamps)
//       4. Execute SQL INSERT on exec and assign generated primary key
//       5. AfterCreate(ctx, exec)
//       6. AfterSave(ctx, exec)
//   - ReplaceModel / PatchModel / UpdateColumns:
//       1. BeforeSave(ctx, exec)
//       2. BeforeUpdate(ctx, exec)
//       3. Populate automatic updated_at timestamp (unless WithoutTimestamps)
//       4. Execute SQL UPDATE on exec
//       5. AfterUpdate(ctx, exec)
//       6. AfterSave(ctx, exec)
//   - DeleteModel / ForceDeleteModel:
//       1. BeforeDelete(ctx, exec)
//       2. Execute SQL soft-delete UPDATE or hard-delete DELETE on exec
//       3. AfterDelete(ctx, exec)
//   - Read operations (Get, First, Find, Sole, Paginate, CursorPaginate, ChunkById):
//       1. Execute SQL SELECT and relation preloads on exec
//       2. AfterFind(ctx, exec) on each hydrated model instance
//
// Important:
//   - Every hook receives the active Executor (e.g. *Tx when inside a transaction), so any
//     queries or writes performed inside a hook automatically stay inside the transaction
//     and share the caller's context and query budget.
//   - Returning a non-nil error from any Before* or After* hook aborts the operation (and
//     triggers transaction rollback when running inside WithTx / WithSavepoint).
//   - Set-based bulk operations (UpdateWhere, DeleteWhere) operate directly on SQL predicates
//     without hydrating models, and therefore do not invoke per-struct hooks.
//   - Callers can deliberately bypass hooks on a query branch via q.WithoutHooks().

// BeforeSaveHook may be implemented by a model (commonly on pointer receiver *T)
// to run validation or normalization before both Create and Update operations.
type BeforeSaveHook interface {
	BeforeSave(ctx context.Context, exec Executor) error
}

// BeforeCreateHook may be implemented by a model to run logic before an INSERT.
type BeforeCreateHook interface {
	BeforeCreate(ctx context.Context, exec Executor) error
}

// AfterCreateHook may be implemented by a model to run logic after an INSERT (within the same Executor/Tx).
type AfterCreateHook interface {
	AfterCreate(ctx context.Context, exec Executor) error
}

// BeforeUpdateHook may be implemented by a model to run logic before an UPDATE.
type BeforeUpdateHook interface {
	BeforeUpdate(ctx context.Context, exec Executor) error
}

// AfterUpdateHook may be implemented by a model to run logic after an UPDATE (within the same Executor/Tx).
type AfterUpdateHook interface {
	AfterUpdate(ctx context.Context, exec Executor) error
}

// AfterSaveHook may be implemented by a model to run logic after both Create and Update operations.
type AfterSaveHook interface {
	AfterSave(ctx context.Context, exec Executor) error
}

// BeforeDeleteHook may be implemented by a model to run logic before soft or hard deletion.
type BeforeDeleteHook interface {
	BeforeDelete(ctx context.Context, exec Executor) error
}

// AfterDeleteHook may be implemented by a model to run logic after soft or hard deletion.
type AfterDeleteHook interface {
	AfterDelete(ctx context.Context, exec Executor) error
}

// AfterCommitCreateHook may be implemented by a model to run committed-change side effects
// strictly AFTER the outermost transaction commits durably (or immediately after confirmed
// statement completion when running in auto-commit mode on *DB / *Conn).
type AfterCommitCreateHook interface {
	AfterCommitCreate(ctx context.Context) error
}

// AfterCommitUpdateHook may be implemented by a model to run committed-change side effects
// strictly AFTER an UPDATE commits durably on the outermost transaction.
type AfterCommitUpdateHook interface {
	AfterCommitUpdate(ctx context.Context) error
}

// AfterCommitSaveHook may be implemented by a model to run committed-change side effects
// strictly AFTER either a Create or Update commits durably on the outermost transaction.
type AfterCommitSaveHook interface {
	AfterCommitSave(ctx context.Context) error
}

// AfterCommitDeleteHook may be implemented by a model to run committed-change side effects
// strictly AFTER a soft or hard deletion commits durably on the outermost transaction.
type AfterCommitDeleteHook interface {
	AfterCommitDelete(ctx context.Context) error
}

// AfterFindHook may be implemented by a model to run logic after hydration from a SELECT query.
type AfterFindHook interface {
	AfterFind(ctx context.Context, exec Executor) error
}

// ModelObserver defines typed lifecycle callbacks for model T that can be attached
// to a *DB handle (via RegisterModelObserver) or a specific ModelQuery[T] (via WithModelObserver)
// without global mutable state.
type ModelObserver[T any] struct {
	BeforeSave        func(ctx context.Context, exec Executor, model *T) error
	BeforeCreate      func(ctx context.Context, exec Executor, model *T) error
	AfterCreate       func(ctx context.Context, exec Executor, model *T) error
	AfterCommitCreate func(ctx context.Context, model *T) error
	BeforeUpdate      func(ctx context.Context, exec Executor, model *T) error
	AfterUpdate       func(ctx context.Context, exec Executor, model *T) error
	AfterSave         func(ctx context.Context, exec Executor, model *T) error
	AfterCommitUpdate func(ctx context.Context, model *T) error
	AfterCommitSave   func(ctx context.Context, model *T) error
	BeforeDelete      func(ctx context.Context, exec Executor, model *T) error
	AfterDelete       func(ctx context.Context, exec Executor, model *T) error
	AfterCommitDelete func(ctx context.Context, model *T) error
	AfterFind         func(ctx context.Context, exec Executor, model *T) error
}

// RegisterModelObserver registers a typed ModelObserver[T] on db (automatically inherited
// by any *Conn or *Tx started from db). Zero package-level global state is mutated.
func RegisterModelObserver[T any](db *DB, obs ModelObserver[T]) {
	if db == nil || db.settings.modelObservers == nil {
		return
	}
	t := reflect.TypeFor[T]()
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	db.settings.modelObservers.Store(t, obs)
}

func lookupHandleModelObserver[T any](exec Executor) (ModelObserver[T], bool) {
	t := reflect.TypeFor[T]()
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	var obsMap interface{ Load(any) (any, bool) }
	switch e := exec.(type) {
	case *DB:
		if e != nil && e.settings.modelObservers != nil {
			obsMap = e.settings.modelObservers
		}
	case *Conn:
		if e != nil && e.settings.modelObservers != nil {
			obsMap = e.settings.modelObservers
		}
	case *Tx:
		if e != nil && e.settings.modelObservers != nil {
			obsMap = e.settings.modelObservers
		}
	case *NestedTx:
		if e != nil && e.parent != nil && e.parent.settings.modelObservers != nil {
			obsMap = e.parent.settings.modelObservers
		}
	case *ReplicaRouter:
		if e != nil && e.primary != nil && e.primary.settings.modelObservers != nil {
			obsMap = e.primary.settings.modelObservers
		}
	}
	if obsMap == nil {
		return ModelObserver[T]{}, false
	}
	raw, ok := obsMap.Load(t)
	if !ok {
		return ModelObserver[T]{}, false
	}
	typed, ok := raw.(ModelObserver[T])
	return typed, ok
}

func runBeforeCreateHooks[T any](ctx context.Context, exec Executor, model *T, queryObs *ModelObserver[T], skipHooks bool) error {
	if skipHooks || model == nil {
		return nil
	}
	anyPtr := any(model)
	handleObs, hasHandleObs := lookupHandleModelObserver[T](exec)

	// 1. BeforeSave
	if h, ok := anyPtr.(BeforeSaveHook); ok {
		if err := h.BeforeSave(ctx, exec); err != nil {
			return err
		}
	}
	if hasHandleObs && handleObs.BeforeSave != nil {
		if err := handleObs.BeforeSave(ctx, exec, model); err != nil {
			return err
		}
	}
	if queryObs != nil && queryObs.BeforeSave != nil {
		if err := queryObs.BeforeSave(ctx, exec, model); err != nil {
			return err
		}
	}

	// 2. BeforeCreate
	if h, ok := anyPtr.(BeforeCreateHook); ok {
		if err := h.BeforeCreate(ctx, exec); err != nil {
			return err
		}
	}
	if hasHandleObs && handleObs.BeforeCreate != nil {
		if err := handleObs.BeforeCreate(ctx, exec, model); err != nil {
			return err
		}
	}
	if queryObs != nil && queryObs.BeforeCreate != nil {
		if err := queryObs.BeforeCreate(ctx, exec, model); err != nil {
			return err
		}
	}
	return nil
}

func runAfterCreateHooks[T any](ctx context.Context, exec Executor, model *T, queryObs *ModelObserver[T], skipHooks bool) error {
	if skipHooks || model == nil {
		return nil
	}
	anyPtr := any(model)
	handleObs, hasHandleObs := lookupHandleModelObserver[T](exec)

	// 1. AfterCreate
	if h, ok := anyPtr.(AfterCreateHook); ok {
		if err := h.AfterCreate(ctx, exec); err != nil {
			return err
		}
	}
	if hasHandleObs && handleObs.AfterCreate != nil {
		if err := handleObs.AfterCreate(ctx, exec, model); err != nil {
			return err
		}
	}
	if queryObs != nil && queryObs.AfterCreate != nil {
		if err := queryObs.AfterCreate(ctx, exec, model); err != nil {
			return err
		}
	}

	// 2. AfterSave
	if h, ok := anyPtr.(AfterSaveHook); ok {
		if err := h.AfterSave(ctx, exec); err != nil {
			return err
		}
	}
	if hasHandleObs && handleObs.AfterSave != nil {
		if err := handleObs.AfterSave(ctx, exec, model); err != nil {
			return err
		}
	}
	if queryObs != nil && queryObs.AfterSave != nil {
		if err := queryObs.AfterSave(ctx, exec, model); err != nil {
			return err
		}
	}

	// 3. AfterCommitCreate + AfterCommitSave (deferred until outermost Commit on *Tx / *NestedTx,
	// or run immediately after confirmed auto-commit statement completion on *DB / *Conn)
	acCreateHook, hasACCreate := anyPtr.(AfterCommitCreateHook)
	acSaveHook, hasACSave := anyPtr.(AfterCommitSaveHook)
	hasObsACCreate := (hasHandleObs && handleObs.AfterCommitCreate != nil) || (queryObs != nil && queryObs.AfterCommitCreate != nil)
	hasObsACSave := (hasHandleObs && handleObs.AfterCommitSave != nil) || (queryObs != nil && queryObs.AfterCommitSave != nil)
	if hasACCreate || hasACSave || hasObsACCreate || hasObsACSave {
		target := model
		var qObsCopy *ModelObserver[T]
		if queryObs != nil {
			cp := *queryObs
			qObsCopy = &cp
		}
		if err := RegisterAfterCommit(ctx, exec, func(commitCtx context.Context) error {
			if hasACCreate {
				if err := acCreateHook.AfterCommitCreate(commitCtx); err != nil {
					return err
				}
			}
			if hasHandleObs && handleObs.AfterCommitCreate != nil {
				if err := handleObs.AfterCommitCreate(commitCtx, target); err != nil {
					return err
				}
			}
			if qObsCopy != nil && qObsCopy.AfterCommitCreate != nil {
				if err := qObsCopy.AfterCommitCreate(commitCtx, target); err != nil {
					return err
				}
			}
			if hasACSave {
				if err := acSaveHook.AfterCommitSave(commitCtx); err != nil {
					return err
				}
			}
			if hasHandleObs && handleObs.AfterCommitSave != nil {
				if err := handleObs.AfterCommitSave(commitCtx, target); err != nil {
					return err
				}
			}
			if qObsCopy != nil && qObsCopy.AfterCommitSave != nil {
				if err := qObsCopy.AfterCommitSave(commitCtx, target); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

func runBeforeUpdateHooks[T any](ctx context.Context, exec Executor, model *T, queryObs *ModelObserver[T], skipHooks bool) error {
	if skipHooks || model == nil {
		return nil
	}
	anyPtr := any(model)
	handleObs, hasHandleObs := lookupHandleModelObserver[T](exec)

	// 1. BeforeSave
	if h, ok := anyPtr.(BeforeSaveHook); ok {
		if err := h.BeforeSave(ctx, exec); err != nil {
			return err
		}
	}
	if hasHandleObs && handleObs.BeforeSave != nil {
		if err := handleObs.BeforeSave(ctx, exec, model); err != nil {
			return err
		}
	}
	if queryObs != nil && queryObs.BeforeSave != nil {
		if err := queryObs.BeforeSave(ctx, exec, model); err != nil {
			return err
		}
	}

	// 2. BeforeUpdate
	if h, ok := anyPtr.(BeforeUpdateHook); ok {
		if err := h.BeforeUpdate(ctx, exec); err != nil {
			return err
		}
	}
	if hasHandleObs && handleObs.BeforeUpdate != nil {
		if err := handleObs.BeforeUpdate(ctx, exec, model); err != nil {
			return err
		}
	}
	if queryObs != nil && queryObs.BeforeUpdate != nil {
		if err := queryObs.BeforeUpdate(ctx, exec, model); err != nil {
			return err
		}
	}
	return nil
}

func runAfterUpdateHooks[T any](ctx context.Context, exec Executor, model *T, queryObs *ModelObserver[T], skipHooks bool) error {
	if skipHooks || model == nil {
		return nil
	}
	anyPtr := any(model)
	handleObs, hasHandleObs := lookupHandleModelObserver[T](exec)

	// 1. AfterUpdate
	if h, ok := anyPtr.(AfterUpdateHook); ok {
		if err := h.AfterUpdate(ctx, exec); err != nil {
			return err
		}
	}
	if hasHandleObs && handleObs.AfterUpdate != nil {
		if err := handleObs.AfterUpdate(ctx, exec, model); err != nil {
			return err
		}
	}
	if queryObs != nil && queryObs.AfterUpdate != nil {
		if err := queryObs.AfterUpdate(ctx, exec, model); err != nil {
			return err
		}
	}

	// 2. AfterSave
	if h, ok := anyPtr.(AfterSaveHook); ok {
		if err := h.AfterSave(ctx, exec); err != nil {
			return err
		}
	}
	if hasHandleObs && handleObs.AfterSave != nil {
		if err := handleObs.AfterSave(ctx, exec, model); err != nil {
			return err
		}
	}
	if queryObs != nil && queryObs.AfterSave != nil {
		if err := queryObs.AfterSave(ctx, exec, model); err != nil {
			return err
		}
	}

	// 3. AfterCommitUpdate + AfterCommitSave (deferred until outermost Commit on *Tx / *NestedTx,
	// or run immediately after confirmed auto-commit statement completion on *DB / *Conn)
	acUpdateHook, hasACUpdate := anyPtr.(AfterCommitUpdateHook)
	acSaveHook, hasACSave := anyPtr.(AfterCommitSaveHook)
	hasObsACUpdate := (hasHandleObs && handleObs.AfterCommitUpdate != nil) || (queryObs != nil && queryObs.AfterCommitUpdate != nil)
	hasObsACSave := (hasHandleObs && handleObs.AfterCommitSave != nil) || (queryObs != nil && queryObs.AfterCommitSave != nil)
	if hasACUpdate || hasACSave || hasObsACUpdate || hasObsACSave {
		target := model
		var qObsCopy *ModelObserver[T]
		if queryObs != nil {
			cp := *queryObs
			qObsCopy = &cp
		}
		if err := RegisterAfterCommit(ctx, exec, func(commitCtx context.Context) error {
			if hasACUpdate {
				if err := acUpdateHook.AfterCommitUpdate(commitCtx); err != nil {
					return err
				}
			}
			if hasHandleObs && handleObs.AfterCommitUpdate != nil {
				if err := handleObs.AfterCommitUpdate(commitCtx, target); err != nil {
					return err
				}
			}
			if qObsCopy != nil && qObsCopy.AfterCommitUpdate != nil {
				if err := qObsCopy.AfterCommitUpdate(commitCtx, target); err != nil {
					return err
				}
			}
			if hasACSave {
				if err := acSaveHook.AfterCommitSave(commitCtx); err != nil {
					return err
				}
			}
			if hasHandleObs && handleObs.AfterCommitSave != nil {
				if err := handleObs.AfterCommitSave(commitCtx, target); err != nil {
					return err
				}
			}
			if qObsCopy != nil && qObsCopy.AfterCommitSave != nil {
				if err := qObsCopy.AfterCommitSave(commitCtx, target); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

func runBeforeDeleteHooks[T any](ctx context.Context, exec Executor, model *T, queryObs *ModelObserver[T], skipHooks bool) error {
	if skipHooks || model == nil {
		return nil
	}
	anyPtr := any(model)
	handleObs, hasHandleObs := lookupHandleModelObserver[T](exec)

	if h, ok := anyPtr.(BeforeDeleteHook); ok {
		if err := h.BeforeDelete(ctx, exec); err != nil {
			return err
		}
	}
	if hasHandleObs && handleObs.BeforeDelete != nil {
		if err := handleObs.BeforeDelete(ctx, exec, model); err != nil {
			return err
		}
	}
	if queryObs != nil && queryObs.BeforeDelete != nil {
		if err := queryObs.BeforeDelete(ctx, exec, model); err != nil {
			return err
		}
	}
	return nil
}

func runAfterDeleteHooks[T any](ctx context.Context, exec Executor, model *T, queryObs *ModelObserver[T], skipHooks bool) error {
	if skipHooks || model == nil {
		return nil
	}
	anyPtr := any(model)
	handleObs, hasHandleObs := lookupHandleModelObserver[T](exec)

	if h, ok := anyPtr.(AfterDeleteHook); ok {
		if err := h.AfterDelete(ctx, exec); err != nil {
			return err
		}
	}
	if hasHandleObs && handleObs.AfterDelete != nil {
		if err := handleObs.AfterDelete(ctx, exec, model); err != nil {
			return err
		}
	}
	if queryObs != nil && queryObs.AfterDelete != nil {
		if err := queryObs.AfterDelete(ctx, exec, model); err != nil {
			return err
		}
	}

	// 2. AfterCommitDelete
	acDeleteHook, hasACDelete := anyPtr.(AfterCommitDeleteHook)
	hasObsACDelete := (hasHandleObs && handleObs.AfterCommitDelete != nil) || (queryObs != nil && queryObs.AfterCommitDelete != nil)
	if hasACDelete || hasObsACDelete {
		target := model
		var qObsCopy *ModelObserver[T]
		if queryObs != nil {
			cp := *queryObs
			qObsCopy = &cp
		}
		if err := RegisterAfterCommit(ctx, exec, func(commitCtx context.Context) error {
			if hasACDelete {
				if err := acDeleteHook.AfterCommitDelete(commitCtx); err != nil {
					return err
				}
			}
			if hasHandleObs && handleObs.AfterCommitDelete != nil {
				if err := handleObs.AfterCommitDelete(commitCtx, target); err != nil {
					return err
				}
			}
			if qObsCopy != nil && qObsCopy.AfterCommitDelete != nil {
				if err := qObsCopy.AfterCommitDelete(commitCtx, target); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

func runAfterFindHooks[T any](ctx context.Context, exec Executor, items []T, queryObs *ModelObserver[T], skipHooks bool) error {
	if skipHooks || len(items) == 0 {
		return nil
	}
	var zero T
	_, hasStructHook := any(&zero).(AfterFindHook)
	handleObs, hasHandleObs := lookupHandleModelObserver[T](exec)
	hasObsHook := (hasHandleObs && handleObs.AfterFind != nil) || (queryObs != nil && queryObs.AfterFind != nil)
	if !hasStructHook && !hasObsHook {
		return nil
	}
	for i := range items {
		itemPtr := &items[i]
		if hasStructHook {
			if h, ok := any(itemPtr).(AfterFindHook); ok {
				if err := h.AfterFind(ctx, exec); err != nil {
					return err
				}
			}
		}
		if hasHandleObs && handleObs.AfterFind != nil {
			if err := handleObs.AfterFind(ctx, exec, itemPtr); err != nil {
				return err
			}
		}
		if queryObs != nil && queryObs.AfterFind != nil {
			if err := queryObs.AfterFind(ctx, exec, itemPtr); err != nil {
				return err
			}
		}
	}
	return nil
}
