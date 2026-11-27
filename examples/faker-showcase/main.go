package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/faker"
)

// ShowcaseServer demonstrates using rawgo-faker directly with Go's standard net/http
// and context packages without importing github.com/ericsonweah/rawgo/mvc or any sibling primitive.
type ShowcaseServer struct {
	baseFaker *faker.Faker
	mux       *http.ServeMux
}

// NewShowcaseServer constructs a standalone HTTP fixture & synthetic dataset server.
func NewShowcaseServer(seed uint64, locale string) *ShowcaseServer {
	cfg := faker.DefaultConfig()
	cfg.Seed = seed
	cfg.Locale = locale
	s := &ShowcaseServer{
		baseFaker: faker.NewWithConfig(cfg),
		mux:       http.NewServeMux(),
	}
	s.routes()
	return s
}

func (s *ShowcaseServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}

func (s *ShowcaseServer) requestFaker(r *http.Request) *faker.Faker {
	q := r.URL.Query()
	seed := s.baseFaker.InitialSeed()
	if rawSeed := strings.TrimSpace(q.Get("seed")); rawSeed != "" {
		if parsed, err := strconv.ParseUint(rawSeed, 10, 64); err == nil && parsed > 0 {
			seed = parsed
		}
	}
	loc := s.baseFaker.Locale()
	if rawLoc := strings.TrimSpace(q.Get("locale")); rawLoc != "" {
		loc = rawLoc
	}
	cfg := faker.DefaultConfig()
	cfg.Seed = seed
	cfg.Locale = loc
	return faker.NewWithConfig(cfg)
}

func (s *ShowcaseServer) routes() {
	s.mux.HandleFunc("GET /api/profiles", s.handleProfiles)
	s.mux.HandleFunc("GET /api/dataset", s.handleRelationalDataset)
	s.mux.HandleFunc("GET /api/export.jsonl", s.handleExportJSONL)
	s.mux.HandleFunc("GET /api/export.csv", s.handleExportCSV)
}

func (s *ShowcaseServer) handleProfiles(w http.ResponseWriter, r *http.Request) {
	f := s.requestFaker(r)
	count := 5
	if rawCount := r.URL.Query().Get("count"); rawCount != "" {
		if n, err := strconv.Atoi(rawCount); err == nil && n > 0 && n <= 100 {
			count = n
		}
	}

	fac, err := faker.NewFactory(f, func(rf *faker.Faker, seq int) (faker.PersonProfile, error) {
		return rf.Person(), nil
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	profiles, err := fac.MakeParallel(r.Context(), count, 4)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"seed":     f.InitialSeed(),
		"locale":   f.Locale(),
		"count":    len(profiles),
		"profiles": profiles,
	})
}

func (s *ShowcaseServer) handleRelationalDataset(w http.ResponseWriter, r *http.Request) {
	f := s.requestFaker(r)
	ds, err := faker.BuildRelationalDataset(r.Context(), f, faker.DefaultDatasetSpec())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := ds.VerifyIntegrity(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(ds)
}

func (s *ShowcaseServer) handleExportJSONL(w http.ResponseWriter, r *http.Request) {
	f := s.requestFaker(r)
	w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	_ = faker.StreamJSONLines(r.Context(), w, 10, func(seq int) (faker.ProductRecord, error) {
		return f.Fork(uint64(seq)).Product(), nil
	})
}

func (s *ShowcaseServer) handleExportCSV(w http.ResponseWriter, r *http.Request) {
	f := s.requestFaker(r)
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	headers := []string{"seq", "id", "full_name", "email", "city", "country_code"}
	_ = faker.StreamCSV(r.Context(), w, headers, 10, func(seq int) ([]string, error) {
		p := f.Fork(uint64(seq)).Person()
		return []string{
			strconv.Itoa(seq),
			p.ID,
			p.FullName,
			p.Email,
			p.Address.City,
			p.Address.CountryCode,
		}, nil
	})
}

func main() {
	f := faker.NewSeeded(2026)
	ds, err := faker.BuildRelationalDataset(context.Background(), f, faker.DefaultDatasetSpec())
	if err != nil {
		fmt.Fprintf(os.Stderr, "dataset build error: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("rawgo-faker standalone showcase: seed=%d locale=%s companies=%d employees=%d orders=%d invoices=%d\n",
		ds.Seed, ds.Locale, len(ds.Companies), len(ds.Employees), len(ds.Orders), len(ds.Invoices))
}
