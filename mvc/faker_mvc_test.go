package mvc_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/faker"
	"github.com/ericsonweah/rawgo/primitives/store"
)

type seededCustomerModel struct {
	ID       string `json:"id" orm:"primary_key"`
	FullName string `json:"full_name"`
	Email    string `json:"email" orm:"unique"`
	City     string `json:"city"`
	Tier     string `json:"tier"`
}

func (seededCustomerModel) TableName() string {
	return "seeded_customers"
}

func TestMVCFakerIntegrationSeedingAndProductionGuard(t *testing.T) {
	ctx := context.Background()
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "FakerMVCTest",
		"APP_ENV":    "development",
		"APP_SECRET": "mvc-faker-integration-secret-2026",
		"DATA_DIR":   t.TempDir(),
	}))
	fCfg := faker.DefaultConfig()
	fCfg.Seed = 20260501
	fCfg.Locale = faker.LocaleEnUS

	app, err := mvc.New(mvc.Options{
		Config:      cfg,
		FakerConfig: &fCfg,
	})
	if err != nil {
		t.Fatalf("mvc.New failed: %v", err)
	}
	defer app.DB.Close()

	// 1. Create typed Factory[T] and seed into store.DB via SeedModelWithFaker
	fac, err := mvc.NewFakerFactory(app, func(f *faker.Faker, seq int) (seededCustomerModel, error) {
		p := f.Person()
		return seededCustomerModel{
			FullName: p.FullName,
			Email:    p.Email,
			City:     p.Address.City,
			Tier:     "standard",
		}, nil
	})
	if err != nil {
		t.Fatalf("NewFakerFactory failed: %v", err)
	}
	fac.WithTrait("vip", func(f *faker.Faker, seq int, item *seededCustomerModel) error {
		item.Tier = "vip"
		return nil
	})
	vipFac, err := fac.ApplyTraits("vip")
	if err != nil {
		t.Fatalf("ApplyTraits failed: %v", err)
	}

	seeded, err := mvc.SeedModelWithFaker(ctx, app, vipFac, 6)
	if err != nil {
		t.Fatalf("SeedModelWithFaker failed: %v", err)
	}
	if len(seeded) != 6 {
		t.Fatalf("expected 6 seeded records, got %d", len(seeded))
	}

	persisted, err := store.Model[seededCustomerModel](app.DB).Where("tier", "=", "vip").Get(ctx)
	if err != nil || len(persisted) != 6 {
		t.Fatalf("expected 6 persisted vip records in store.DB, got %d (err=%v)", len(persisted), err)
	}

	// 2. RegisterFakerSeeder idempotency via app.Seeders
	app.RegisterFakerSeeder("seed_fr_customers", 99, faker.LocaleFrFR, func(ctx context.Context, f *faker.Faker, db *store.DB) error {
		p := f.Person()
		rec := seededCustomerModel{
			FullName: p.FullName,
			Email:    p.Email,
			City:     p.Address.City,
			Tier:     "france",
		}
		return store.Model[seededCustomerModel](db).Create(ctx, &rec)
	})
	ran1, err := app.Seeders.Run(ctx)
	if err != nil || ran1 != 1 {
		t.Fatalf("expected 1 seeder run on first invocation, got %d (err=%v)", ran1, err)
	}
	ran2, err := app.Seeders.Run(ctx)
	if err != nil || ran2 != 0 {
		t.Fatalf("expected 0 seeders on second idempotent invocation, got %d (err=%v)", ran2, err)
	}

	// 3. HTTP fixture handler in development mode
	app.Router.Get("/_dev/fixtures", app.NewFakerDatasetHandler(faker.DefaultDatasetSpec())).Name("dev.fixtures")
	req := httptest.NewRequest(http.MethodGet, "/_dev/fixtures?seed=777&locale=de_DE", nil)
	rec := httptest.NewRecorder()
	app.Router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on /_dev/fixtures, got %d: %s", rec.Code, rec.Body.String())
	}
	var ds faker.RelationalDataset
	if err := json.Unmarshal(rec.Body.Bytes(), &ds); err != nil {
		t.Fatalf("unmarshal RelationalDataset failed: %v", err)
	}
	if err := ds.VerifyIntegrity(); err != nil {
		t.Fatalf("VerifyIntegrity failed: %v", err)
	}

	// 4. Production environment guard blocks accidental seeding and fixture exposure
	app.Config.Set("APP_ENV", "production")
	if _, err := mvc.SeedModelWithFaker(ctx, app, vipFac, 2); !errors.Is(err, mvc.ErrProductionSeedingBlocked) {
		t.Fatalf("expected ErrProductionSeedingBlocked in production, got %v", err)
	}
	prodRec := httptest.NewRecorder()
	app.Router.ServeHTTP(prodRec, httptest.NewRequest(http.MethodGet, "/_dev/fixtures", nil))
	if prodRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden on /_dev/fixtures in production, got %d", prodRec.Code)
	}
}
