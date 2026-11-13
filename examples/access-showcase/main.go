// Package main demonstrates standalone usage of rawgo-access in a standard net/http,
// CLI, and background-worker Go application without importing github.com/ericsonweah/rawgo/mvc or any sibling primitive.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/ericsonweah/rawgo/primitives/access"
)

// Document represents a tenant-scoped document inside a folder hierarchy.
type Document struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	TenantID string `json:"tenant_id"`
	Scope    string `json:"scope"`
	FolderID string `json:"folder_id"`
	OwnerID  string `json:"owner_id"`
}

// ShowcaseApp wires a standalone rawgo-access Engine into standard Go HTTP handlers,
// CLI operations, and background job workers.
type ShowcaseApp struct {
	Engine    *access.Engine
	Guard     *access.OperationGuard
	mu        sync.RWMutex
	documents map[string]Document
}

// NewShowcaseApp initializes a ShowcaseApp with seeded multi-tenant roles, scopes,
// ReBAC folder-to-document relations, ownership rules, and sample documents.
func NewShowcaseApp() (*ShowcaseApp, error) {
	ctx := context.Background()
	eng := access.NewEngine(access.Config{
		Store:          access.NewMemoryStore(),
		SuperAdminRole: "platform-root",
		EnableCache:    true,
		CacheTTL:       5 * time.Minute,
	})

	if err := eng.AllowOwnerActions("document", "document.read", "document.write", "document.share"); err != nil {
		return nil, err
	}

	if err := eng.Transact(ctx, func(tx *access.MutationTx) error {
		for _, role := range []access.RoleDefinition{
			{
				Name:        "viewer",
				TenantID:    "acme",
				Permissions: []string{"document.read"},
			},
			{
				Name:        "editor",
				TenantID:    "acme",
				Parents:     []string{"viewer"},
				Permissions: []string{"document.write", "document.export"},
			},
			{
				Name:        "security-admin",
				TenantID:    "acme",
				Parents:     []string{"editor"},
				Permissions: []string{"access.admin", "document.*"},
			},
		} {
			if err := tx.DefineRole(role); err != nil {
				return err
			}
		}

		// Assign Alice as editor in scope "org:acme/project:alpha"
		if err := tx.AssignRole(access.RoleAssignment{
			ID:        "ra-alice-alpha",
			TenantID:  "acme",
			SubjectID: "usr_alice",
			Role:      "editor",
			Scope:     "org:acme/project:alpha",
		}); err != nil {
			return err
		}

		// Assign Admin as tenant-wide security-admin
		if err := tx.AssignRole(access.RoleAssignment{
			ID:        "ra-admin",
			TenantID:  "acme",
			SubjectID: "usr_admin",
			Role:      "security-admin",
		}); err != nil {
			return err
		}

		// Configure ReBAC folder -> document inheritance
		if err := tx.SetRelationSchema("acme", access.RelationSchema{
			ResourceType: "folder",
			RelationPermissions: map[string][]string{
				"viewer": {"document.read"},
				"editor": {"document.read", "document.write"},
			},
			ParentRelations: []string{"parent"},
		}); err != nil {
			return err
		}
		if err := tx.SetRelationSchema("acme", access.RelationSchema{
			ResourceType: "document",
			RelationPermissions: map[string][]string{
				"viewer": {"document.read"},
				"editor": {"document.read", "document.write"},
			},
			ParentRelations: []string{"parent"},
		}); err != nil {
			return err
		}

		// Link doc_shared to folder_architecture, and grant usr_bob viewer on folder_architecture
		if err := tx.WriteTuple(access.RelationshipTuple{
			TenantID:     "acme",
			ResourceType: "document",
			ResourceID:   "doc_shared",
			Relation:     "parent",
			SubjectType:  "folder",
			SubjectID:    "folder_architecture",
		}); err != nil {
			return err
		}
		return tx.WriteTuple(access.RelationshipTuple{
			TenantID:     "acme",
			ResourceType: "folder",
			ResourceID:   "folder_architecture",
			Relation:     "viewer",
			SubjectType:  "user",
			SubjectID:    "usr_bob",
		})
	}); err != nil {
		return nil, err
	}

	app := &ShowcaseApp{
		Engine: eng,
		Guard:  access.NewOperationGuard(eng),
		documents: map[string]Document{
			"doc_alpha": {
				ID:       "doc_alpha",
				Title:    "Project Alpha Runbook",
				TenantID: "acme",
				Scope:    "org:acme/project:alpha",
				OwnerID:  "usr_admin",
			},
			"doc_beta_alice_owned": {
				ID:       "doc_beta_alice_owned",
				Title:    "Alice Personal Draft in Beta",
				TenantID: "acme",
				Scope:    "org:acme/project:beta",
				OwnerID:  "usr_alice",
			},
			"doc_shared": {
				ID:       "doc_shared",
				Title:    "Shared Architecture RFC",
				TenantID: "acme",
				Scope:    "org:acme/project:shared",
				FolderID: "folder_architecture",
				OwnerID:  "usr_admin",
			},
			"doc_globex": {
				ID:       "doc_globex",
				Title:    "Globex Confidential Plan",
				TenantID: "globex",
				Scope:    "org:globex/project:core",
				OwnerID:  "usr_globex",
			},
		},
	}
	return app, nil
}

func (a *ShowcaseApp) docResource(doc Document) access.Resource {
	res := access.Resource{
		Type:     "document",
		ID:       doc.ID,
		TenantID: doc.TenantID,
		Scope:    doc.Scope,
		OwnerID:  doc.OwnerID,
	}
	if doc.FolderID != "" {
		res.ParentType = "folder"
		res.ParentID = doc.FolderID
	}
	return res
}

// Handler returns a standard http.Handler with SubjectMiddleware, RequireActionMiddleware,
// collection filtering, delegation, and RequireAdminMiddleware.
func (a *ShowcaseApp) Handler() http.Handler {
	mux := http.NewServeMux()

	// List authorized documents using FilterAuthorized
	mux.HandleFunc("GET /api/documents", func(w http.ResponseWriter, r *http.Request) {
		subj, ok := access.SubjectFromContext(r.Context())
		if !ok {
			http.Error(w, `{"error":"unauthenticated"}`, http.StatusUnauthorized)
			return
		}
		a.mu.RLock()
		all := make([]Document, 0, len(a.documents))
		for _, d := range a.documents {
			all = append(all, d)
		}
		a.mu.RUnlock()

		visible, err := access.FilterAuthorized(r.Context(), a.Engine, subj, "document.read", all, a.docResource)
		if err != nil {
			http.Error(w, `{"error":"evaluation error"}`, http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subject_id": subj.ID,
			"count":      len(visible),
			"documents":  visible,
		})
	})

	// Update a document protected by RequireActionMiddleware("document.write")
	mux.Handle("POST /api/documents/{id}/write", access.RequireActionMiddleware(
		a.Engine,
		"document.write",
		func(r *http.Request) (access.Resource, error) {
			docID := r.PathValue("id")
			a.mu.RLock()
			doc, ok := a.documents[docID]
			a.mu.RUnlock()
			if !ok {
				return access.Resource{Type: "document", ID: docID, TenantID: "acme"}, nil
			}
			return a.docResource(doc), nil
		},
	)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"updated":     true,
			"document_id": r.PathValue("id"),
		})
	})))

	// Administrative policy endpoint protected by RequireAdminMiddleware
	mux.Handle("POST /api/admin/grants", access.RequireAdminMiddleware(
		a.Engine,
		"access.admin",
	)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var grant access.PermissionGrant
		if err := json.NewDecoder(r.Body).Decode(&grant); err != nil {
			http.Error(w, `{"error":"invalid request body"}`, http.StatusBadRequest)
			return
		}
		if err := a.Engine.GrantPermission(r.Context(), grant); err != nil {
			http.Error(w, fmt.Sprintf(`{"error":%q}`, err.Error()), http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"granted": true, "id": grant.ID})
	})))

	return access.SubjectMiddleware(func(r *http.Request) (access.Subject, bool) {
		uid := strings.TrimSpace(r.Header.Get("X-User-ID"))
		if uid == "" {
			return access.Subject{}, false
		}
		tenant := strings.TrimSpace(r.Header.Get("X-Tenant-ID"))
		if tenant == "" {
			tenant = "acme"
		}
		return access.Subject{
			ID:       uid,
			TenantID: tenant,
		}, true
	})(mux)
}

func main() {
	app, err := NewShowcaseApp()
	if err != nil {
		log.Fatalf("failed to initialize showcase app: %v", err)
	}
	addr := ":8096"
	if envAddr := os.Getenv("PORT"); envAddr != "" {
		addr = ":" + envAddr
	}
	fmt.Printf("rawgo-access standalone showcase listening on %s\n", addr)
	log.Fatal(http.ListenAndServe(addr, app.Handler()))
}
