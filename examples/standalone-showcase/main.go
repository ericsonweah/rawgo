// Package main demonstrates an ordinary Go application consuming RawGo standalone
// primitives directly via standard net/http and context.Context contracts without
// importing or adopting the RawGo MVC framework.
package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"time"

	"github.com/ericsonweah/rawgo/primitives/cache"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/validation"
)

// NewStandaloneApp wires an ordinary Go HTTP service using standalone primitives directly.
func NewStandaloneApp(ctx context.Context, dataDir string) (http.Handler, func() error, error) {
	cfg, err := config.Load(config.WithDefaults(map[string]string{
		"SERVICE_NAME": "RawGo Standalone Service",
		"DATA_DIR":     dataDir,
	}))
	if err != nil {
		return nil, nil, err
	}

	db, err := store.Open(cfg.String("DATA_DIR", dataDir))
	if err != nil {
		return nil, nil, err
	}
	err = db.WithTx(ctx, func(tx *store.Tx) error {
		return tx.CreateTableIfNotExists(store.TableSchema{
			Name: "notes",
			Columns: []store.ColumnDef{
				{Name: "title", Required: true},
				{Name: "author", Required: true},
			},
		})
	})
	if err != nil {
		_ = db.Close()
		return nil, nil, err
	}

	memCache := cache.New(256)
	rt := router.New()
	rt.Use(security.SecurityHeadersMiddleware(security.SecurityHeadersOptions{}))

	rt.Get("/notes/:id", func(w http.ResponseWriter, r *http.Request) {
		id := router.Param(r, "id")
		val, err := memCache.Remember(r.Context(), "note:"+id, time.Minute, func(ctx context.Context) (any, error) {
			var rec store.Record
			err := db.WithReadTx(ctx, func(tx *store.Tx) error {
				var gerr error
				rec, gerr = tx.Get("notes", id)
				return gerr
			})
			return rec, err
		}, "notes")
		if err != nil {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		_ = router.JSON(w, http.StatusOK, val)
	})

	rt.Post("/notes", func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			ID     string `json:"id"`
			Title  string `json:"title"`
			Author string `json:"author"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		v := validation.New().
			Required("id", payload.ID, "ID").
			Required("title", payload.Title, "Title").
			MinLen("title", payload.Title, 3, "Title").
			Required("author", payload.Author, "Author")
		if !v.Valid() {
			_ = router.JSON(w, http.StatusUnprocessableEntity, map[string]any{"errors": v.Errors()})
			return
		}

		var created store.Record
		err := db.WithTx(r.Context(), func(tx *store.Tx) error {
			var ierr error
			created, ierr = tx.Insert("notes", store.Record{
				"id":     payload.ID,
				"title":  payload.Title,
				"author": payload.Author,
			})
			return ierr
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		_, _ = memCache.InvalidateTag(r.Context(), "notes")
		_ = router.JSON(w, http.StatusCreated, created)
	})

	return rt, db.Close, nil
}

func main() {
	dir, _ := os.MkdirTemp("", "rawgo-standalone-*")
	h, closeFn, err := NewStandaloneApp(context.Background(), dir)
	if err != nil {
		os.Exit(1)
	}
	defer closeFn()
	_ = http.ListenAndServe("127.0.0.1:8081", h)
}
