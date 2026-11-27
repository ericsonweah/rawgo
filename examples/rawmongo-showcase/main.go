package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/ericsonweah/rawgo/primitives/rawmongo"
)

// Organization represents a tenant organization persisted in MongoDB.
type Organization struct {
	ID        rawmongo.ObjectID `bson:"_id,omitempty" mongo:"primary" json:"id"`
	Slug      string            `bson:"slug" mongo:"required,unique,trim,lowercase" json:"slug"`
	Name      string            `bson:"name" mongo:"required,trim,min=2,max=80" json:"name"`
	Plan      string            `bson:"plan" mongo:"default=pro,in=starter|pro|enterprise" json:"plan"`
	Projects  []Project         `bson:"projects,omitempty" mongo:"has_many=projects,foreign_key=org_id,local_key=_id" json:"projects,omitempty"`
	CreatedAt time.Time         `bson:"created_at" mongo:"auto_now_add" json:"created_at"`
	UpdatedAt time.Time         `bson:"updated_at" mongo:"auto_now" json:"updated_at"`
}

func (Organization) CollectionName() string { return "organizations" }

// Project represents an engineering project belonging to an Organization.
type Project struct {
	ID        rawmongo.ObjectID  `bson:"_id,omitempty" mongo:"primary" json:"id"`
	OrgID     rawmongo.ObjectID  `bson:"org_id" mongo:"required,index" json:"org_id"`
	Code      string             `bson:"code" mongo:"required,unique,trim,uppercase" json:"code"`
	Title     string             `bson:"title" mongo:"required" json:"title"`
	Budget    rawmongo.Decimal128 `bson:"budget" json:"budget"`
	CreatedAt time.Time          `bson:"created_at" mongo:"auto_now_add" json:"created_at"`
}

func (Project) CollectionName() string { return "projects" }

// RunShowcase executes a complete standalone RawMongo workflow (schema migration,
// model creation, relationship eager loading, aggregation, and ACID transaction)
// against db and returns a summary map.
func RunShowcase(ctx context.Context, client *rawmongo.Client, dbName string) (map[string]any, error) {
	db := client.Database(dbName)
	if _, err := rawmongo.AutoMigrate[Organization](ctx, db, rawmongo.AutoMigrateOptions{ApplyValidator: true}); err != nil {
		return nil, err
	}
	if _, err := rawmongo.AutoMigrate[Project](ctx, db, rawmongo.AutoMigrateOptions{ApplyValidator: true}); err != nil {
		return nil, err
	}

	org := &Organization{
		Slug: "  RawGo-Cloud  ",
		Name: "RawGo Cloud Platform",
		Plan: "enterprise",
	}
	if err := rawmongo.Model[Organization](db).Create(ctx, org); err != nil {
		return nil, err
	}

	budget1, _ := rawmongo.ParseDecimal128("150000.00")
	budget2, _ := rawmongo.ParseDecimal128("85000.50")

	err := client.UseSession(ctx, func(sc rawmongo.SessionContext) error {
		_, txErr := sc.Session().WithTransaction(sc, func(txCtx rawmongo.SessionContext) (any, error) {
			p1 := &Project{OrgID: org.ID, Code: "rm-core", Title: "RawMongo Core Engine", Budget: budget1}
			p2 := &Project{OrgID: org.ID, Code: "rm-orm", Title: "RawMongo Generic ORM", Budget: budget2}
			_, err := rawmongo.Model[Project](db).CreateMany(txCtx, []*Project{p1, p2})
			return nil, err
		})
		return txErr
	})
	if err != nil {
		return nil, err
	}

	loadedOrg, err := rawmongo.Model[Organization](db).
		WhereEq("_id", org.ID).
		With("Projects").
		First(ctx)
	if err != nil {
		return nil, err
	}

	return map[string]any{
		"organization_slug": loadedOrg.Slug,
		"organization_plan": loadedOrg.Plan,
		"project_count":     len(loadedOrg.Projects),
		"projects":          loadedOrg.Projects,
	}, nil
}

// NewHandler returns a standard net/http Handler exposing the standalone RawMongo showcase.
func NewHandler(client *rawmongo.Client, dbName string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/showcase", func(w http.ResponseWriter, r *http.Request) {
		summary, err := RunShowcase(r.Context(), client, dbName)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(summary)
	})
	return mux
}

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	uri := os.Getenv("RAWGO_MONGO_URI")
	var srv *rawmongo.MiniMongoServer
	if uri == "" {
		var err error
		srv, err = rawmongo.StartMiniMongo()
		if err != nil {
			log.Fatalf("StartMiniMongo: %v", err)
		}
		defer func() { _ = srv.Close() }()
		uri = srv.URI()
	}

	client, err := rawmongo.Connect(ctx, uri)
	if err != nil {
		log.Fatalf("Connect: %v", err)
	}
	defer func() { _ = client.Close(ctx) }()

	summary, err := RunShowcase(ctx, client, "standalone_showcase")
	if err != nil {
		log.Fatalf("RunShowcase: %v", err)
	}
	out, _ := json.MarshalIndent(summary, "", "  ")
	fmt.Println(string(out))
}
