package mvc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/faker"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ErrProductionSeedingBlocked is returned when synthetic database seeding or fixture endpoints
// are invoked in a production environment without explicit opt-in.
var ErrProductionSeedingBlocked = errors.New("mvc: synthetic data seeding is blocked when APP_ENV=production unless ALLOW_PRODUCTION_SEEDING=true")

// IsSeedingAllowed reports whether synthetic database seeding and fixture endpoints are permitted
// in the current application environment.
func (app *App) IsSeedingAllowed() bool {
	if app == nil || app.Config == nil {
		return false
	}
	if strings.EqualFold(app.Config.String("APP_ENV", "development"), "production") {
		raw, ok := app.Config.Get("ALLOW_PRODUCTION_SEEDING")
		return ok && (strings.EqualFold(raw, "true") || raw == "1")
	}
	return true
}

// NewFakerFactory creates a typed faker.Factory[T] bound to app.Faker.
func NewFakerFactory[T any](app *App, builder faker.BuilderFunc[T]) (*faker.Factory[T], error) {
	if app == nil || app.Faker == nil {
		return nil, faker.ErrInvalidFactory
	}
	return faker.NewFactory(app.Faker, builder)
}

// SeedModelWithFaker generates count synthetic models via fac, auto-migrates table T in app.DB,
// persists all generated records, updates observability metrics, and emits a "faker.seeded" event.
func SeedModelWithFaker[T any](ctx context.Context, app *App, fac *faker.Factory[T], count int) ([]T, error) {
	if app == nil || app.DB == nil || fac == nil {
		return nil, faker.ErrInvalidFactory
	}
	if !app.IsSeedingAllowed() {
		return nil, ErrProductionSeedingBlocked
	}
	items, err := fac.Make(ctx, count)
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return items, nil
	}
	if err := store.AutoMigrate[T](ctx, app.DB); err != nil {
		return nil, err
	}
	mq := store.Model[T](app.DB)
	for i := range items {
		if err := mq.Create(ctx, &items[i]); err != nil {
			return nil, err
		}
	}
	if app.Metrics != nil {
		app.Metrics.Counter("rawgo_faker_records_seeded_total").Add(int64(len(items)))
	}
	if app.Events != nil {
		meta := map[string]any{
			"count":  len(items),
			"seed":   app.Faker.InitialSeed(),
			"locale": app.Faker.Locale(),
		}
		_ = app.Events.Publish(ctx, event.Event{
			Name:     "faker.seeded",
			Source:   "faker",
			Payload:  meta,
			Metadata: meta,
		})
	}
	return items, nil
}

// RegisterFakerSeeder registers an idempotent named database seeder on app.Seeders that supplies
// a deterministically forked, locale-scoped *faker.Faker to fn.
func (app *App) RegisterFakerSeeder(name string, streamIndex uint64, locale string, fn func(ctx context.Context, f *faker.Faker, db *store.DB) error) {
	if app == nil || app.Seeders == nil || fn == nil {
		return
	}
	app.Seeders.Register(name, func(ctx context.Context, db *store.DB) error {
		if !app.IsSeedingAllowed() {
			return ErrProductionSeedingBlocked
		}
		f := app.Faker.Fork(streamIndex)
		if strings.TrimSpace(locale) != "" {
			f = f.WithLocale(locale)
		}
		if err := fn(ctx, f, db); err != nil {
			return err
		}
		if app.Metrics != nil {
			app.Metrics.Counter("rawgo_faker_seeders_executed_total").Inc()
		}
		return nil
	})
}

// NewFakerDatasetHandler returns a development/test HTTP handler that serves a deterministic
// RelationalDataset (JSON by default, or CSV/JSONL via ?format=csv|jsonl) and blocks execution
// in production unless ALLOW_PRODUCTION_SEEDING=true.
func (app *App) NewFakerDatasetHandler(spec faker.DatasetSpec) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !app.IsSeedingAllowed() {
			http.Error(w, ErrProductionSeedingBlocked.Error(), http.StatusForbidden)
			return
		}
		q := r.URL.Query()
		f := app.Faker.Fork(0)
		if rawSeed := strings.TrimSpace(q.Get("seed")); rawSeed != "" {
			if parsed, err := strconv.ParseUint(rawSeed, 10, 64); err == nil && parsed > 0 {
				cfg := faker.DefaultConfig()
				cfg.Seed = parsed
				cfg.Locale = app.Faker.Locale()
				f = faker.NewWithConfig(cfg)
			}
		}
		if rawLoc := strings.TrimSpace(q.Get("locale")); rawLoc != "" {
			f = f.WithLocale(rawLoc)
		}

		format := strings.ToLower(strings.TrimSpace(q.Get("format")))
		switch format {
		case "jsonl", "ndjson":
			w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
			_ = faker.StreamJSONLines(r.Context(), w, spec.Products, func(seq int) (faker.ProductRecord, error) {
				return f.Fork(uint64(seq)).Product(), nil
			})
		case "csv":
			w.Header().Set("Content-Type", "text/csv; charset=utf-8")
			headers := []string{"seq", "sku", "name", "category", "price_cents", "currency"}
			_ = faker.StreamCSV(r.Context(), w, headers, spec.Products, func(seq int) ([]string, error) {
				p := f.Fork(uint64(seq)).Product()
				return []string{
					strconv.Itoa(seq),
					p.SKU,
					p.Name,
					p.Category,
					strconv.FormatInt(p.PriceCents, 10),
					p.Currency,
				}, nil
			})
		default:
			ds, err := faker.BuildRelationalDataset(r.Context(), f, spec)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_ = json.NewEncoder(w).Encode(ds)
		}
	}
}
