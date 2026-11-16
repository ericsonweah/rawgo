// Command admin-showcase demonstrates direct standalone composition of
// github.com/ericsonweah/rawgo/primitives/admin in an ordinary Go net/http
// application with ZERO MVC imports and ZERO third-party dependencies.
package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"html"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/admin"
)

var demoCookieSecret = []byte("standalone-admin-showcase-hmac-cookie-key-2026")

func signRoleCookie(role string) string {
	mac := hmac.New(sha256.New, demoCookieSecret)
	mac.Write([]byte(role))
	return role + "." + hex.EncodeToString(mac.Sum(nil))
}

func verifyRoleCookie(val string) string {
	role, sigHex, ok := strings.Cut(strings.TrimSpace(val), ".")
	if !ok || (role != "admin" && role != "editor") {
		return ""
	}
	gotSig, err := hex.DecodeString(sigHex)
	if err != nil {
		return ""
	}
	mac := hmac.New(sha256.New, demoCookieSecret)
	mac.Write([]byte(role))
	if !hmac.Equal(gotSig, mac.Sum(nil)) {
		return ""
	}
	return role
}

func principalForRole(role string) *admin.Principal {
	switch role {
	case "editor":
		return &admin.Principal{
			ID:          "usr_editor",
			Name:        "Maya Lin (Editor)",
			TenantID:    "tenant_studio",
			Permissions: []string{"cms.publish"},
		}
	case "admin":
		return &admin.Principal{
			ID:           "usr_admin",
			Name:         "Alex Rivera (SuperAdmin)",
			TenantID:     "tenant_studio",
			IsSuperAdmin: true,
		}
	default:
		return nil
	}
}

// BuildShowcaseMux constructs an ordinary Go *http.ServeMux mounting a public
// server-rendered storefront ("/"), browser cookie Sign-In ("/login" & "/logout"),
// and the standalone RawGo Admin Panel ("/admin").
func BuildShowcaseMux(dataDir string) (*http.ServeMux, *admin.Panel, error) {
	panel, err := admin.New(admin.Config{
		BrandTitle: "RawGo Studio & Ops",
		Prefix:     "/admin",
		LoginURL:   "/login",
		DataDir:    dataDir,
		CSRFSecret: []byte("standalone-admin-showcase-csrf-key-2026"),
		Authenticator: admin.AuthenticatorFunc(func(r *http.Request) (*admin.Principal, error) {
			if hdr := strings.TrimSpace(r.Header.Get("X-Demo-User")); hdr != "" {
				return principalForRole(hdr), nil
			}
			if c, err := r.Cookie("rawgo_showcase_session"); err == nil {
				if role := verifyRoleCookie(c.Value); role != "" {
					return principalForRole(role), nil
				}
			}
			return nil, nil
		}),
	})
	if err != nil {
		return nil, nil, err
	}

	// Register typed Back-Office Resources alongside built-in CMS Posts & Pages
	if err := panel.RegisterResource(admin.ResourceSpec{
		Slug:               "subscribers",
		Title:              "Newsletter Subscribers",
		SingularTitle:      "Subscriber",
		Description:        "Typed email subscriber roster with tier filters and formula-safe CSV export.",
		RequiredPermission: "subscribers.manage",
		TenantScoped:       true,
		ConfirmDelete:      true,
		Fields: []admin.FieldSpec{
			{Name: "email", Label: "Email Address", Type: admin.FieldEmail, Required: true, Searchable: true, Sortable: true},
			{
				Name:       "plan",
				Label:      "Plan Tier",
				Type:       admin.FieldBadge,
				Filterable: true,
				Sortable:   true,
				Options: []admin.FieldOption{
					{Value: "free", Label: "Free Reader", Tone: "neutral"},
					{Value: "pro", Label: "Pro Member", Tone: "success"},
					{Value: "enterprise", Label: "Enterprise Seat", Tone: "info"},
				},
				Default: "free",
			},
			{Name: "verified", Label: "Verified", Type: admin.FieldBoolean, Filterable: true, Default: true},
		},
		Filters: []admin.FilterSpec{
			{
				Field: "plan",
				Label: "Plan Tier",
				Options: []admin.FieldOption{
					{Value: "free", Label: "Free Reader"},
					{Value: "pro", Label: "Pro Member"},
					{Value: "enterprise", Label: "Enterprise Seat"},
				},
			},
		},
	}); err != nil {
		return nil, nil, err
	}

	// Register a custom structured CMS Content Type ("changelog")
	if err := panel.RegisterContentType(admin.ContentTypeSpec{
		Slug:            "changelog",
		Title:           "Release Changelogs",
		SingularTitle:   "Changelog",
		SupportsBlocks:  true,
		SupportsExcerpt: true,
		Fields: []admin.FieldSpec{
			{Name: "semver", Label: "Semantic Version", Type: admin.FieldText, Required: true, Searchable: true},
		},
	}); err != nil {
		return nil, nil, err
	}

	mux := http.NewServeMux()
	mux.Handle("/admin", panel)
	mux.Handle("/admin/", panel)

	mux.HandleFunc("/login", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			_ = r.ParseForm()
			role := r.FormValue("role")
			if role != "admin" && role != "editor" {
				role = "admin"
			}
			http.SetCookie(w, &http.Cookie{
				Name:     "rawgo_showcase_session",
				Value:    signRoleCookie(role),
				Path:     "/",
				HttpOnly: true,
				SameSite: http.SameSiteLaxMode,
				MaxAge:   86400,
			})
			http.Redirect(w, r, "/admin", http.StatusSeeOther)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>Sign In — RawGo Studio &amp; Ops</title>
  <link rel="stylesheet" href="/admin/assets/admin.css">
</head>
<body class="rg-admin-body">
  <main class="rg-main">
    <section class="rg-card">
      <h1 class="rg-page-title">RawGo Studio &amp; Ops — Demo Sign In</h1>
      <p class="rg-subtitle">Select an operator persona to explore the zero-dependency Back-Office &amp; Publishing Studio:</p>
      <hr>
      <div class="rg-inline-form">
        <form method="post" action="/login">
          <input type="hidden" name="role" value="admin">
          <button class="rg-btn rg-btn-primary" type="submit">Sign In as SuperAdmin (Full Back-Office + CMS)</button>
        </form>
        <form method="post" action="/login">
          <input type="hidden" name="role" value="editor">
          <button class="rg-btn" type="submit">Sign In as Editor (Publishing Studio Only)</button>
        </form>
        <a class="rg-btn" href="/">View Public Storefront</a>
      </div>
    </section>
  </main>
</body>
</html>`)
	})

	mux.HandleFunc("/logout", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{
			Name:     "rawgo_showcase_session",
			Value:    "",
			Path:     "/",
			HttpOnly: true,
			MaxAge:   -1,
		})
		http.Redirect(w, r, "/login", http.StatusSeeOther)
	})

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		published := panel.ListContent("tenant_studio", "post", string(admin.StatusPublished), "")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>RawGo Public Publication</title>
  <link rel="stylesheet" href="/admin/assets/admin.css">
</head>
<body class="rg-admin-body">
  <main class="rg-main">
    <div class="rg-page-header">
      <div>
        <h1 class="rg-page-title">RawGo Public Publication (%d Published)</h1>
        <p class="rg-subtitle">Live server-rendered articles powered by RawGo Admin Block Studio.</p>
      </div>
      <div class="rg-inline-form">
        <a class="rg-btn rg-btn-primary" href="/admin">Open /admin Control Plane</a>
        <a class="rg-btn" href="/login">Switch Persona</a>
      </div>
    </div>
`, len(published))
		for _, p := range published {
			_, _ = fmt.Fprintf(w, "    <article class=\"rg-card\"><h2 class=\"rg-card-title\">%s</h2>%s</article>\n",
				html.EscapeString(p.Title), p.RenderedHTML)
		}
		_, _ = fmt.Fprintln(w, "  </main>\n</body>\n</html>")
	})
	return mux, panel, nil
}

func seedShowcaseData(panel *admin.Panel) {
	op := principalForRole("admin")
	if len(panel.ListContent("tenant_studio", "post", "", "")) > 0 {
		return
	}
	ctx := context.Background()

	catSys, _ := panel.CreateTerm(ctx, op, "category", "Systems Engineering", "systems", "", "Distributed & compiled Go")
	tagZero, _ := panel.CreateTerm(ctx, op, "tag", "Zero Dependencies", "zero-deps", "", "")

	p1, err := panel.SaveContent(ctx, op, "post", "", admin.ContentInput{
		Title:   "Welcome to RawGo Admin V1",
		Excerpt: "Unified Application Back-Office and Structured Block Publishing in a single zero-dependency Go binary.",
		TermIDs: []string{catSys.ID, tagZero.ID},
		Blocks: []admin.ContentBlock{
			{Type: "heading", Level: 2, Text: "Back-Office + Publishing in One Binary"},
			{Type: "paragraph", Text: "Manage typed database resources, compose structured blocks, inspect immutable revision diffs, and audit every mutation with zero node_modules."},
			{Type: "callout", Tone: "info", Text: "Press Cmd+K (or Ctrl+K) anywhere in /admin to launch the global Command Palette."},
			{Type: "code", Language: "go", Text: "panel, _ := admin.New(admin.Config{BrandTitle: \"RawGo Studio\"})\nmux.Handle(\"/admin/\", panel)"},
		},
		Fields: map[string]any{
			"seo_title": "Welcome to RawGo Admin V1",
			"featured":  true,
		},
		ChangeNote: "Seeded launch post",
	})
	if err == nil {
		_, _ = panel.TransitionContent(ctx, op, "post", p1.ID, admin.StatusPublished, nil)
	}

	_, _ = panel.SaveContent(ctx, op, "post", "", admin.ContentInput{
		Title:   "Draft: Multi-Region SQLite & Raft Playbook",
		Excerpt: "Upcoming deep dive into ReadIndex and WAL snapshots.",
		TermIDs: []string{catSys.ID},
		Blocks: []admin.ContentBlock{
			{Type: "paragraph", Text: "Currently in editorial draft — open Block Studio to add blocks or transition to Published."},
		},
		ChangeNote: "Initial draft",
	})

	_, _ = panel.SaveContent(ctx, op, "changelog", "", admin.ContentInput{
		Title:   "primitives/admin v0.1.0 Released",
		Excerpt: "Initial standalone + MVC pack release.",
		Fields:  map[string]any{"semver": "v0.1.0"},
		Blocks: []admin.ContentBlock{
			{Type: "paragraph", Text: "Added Resource CRUD, Block Studio, Media Library, Taxonomies, Menus, Settings, and CRC32 Audit Sink."},
		},
	})

	_, _ = panel.SaveMenu(ctx, op, "primary", "Primary Header Navigation", []admin.MenuItem{
		{Label: "Home", URL: "/"},
		{Label: "Admin Dashboard", URL: "/admin"},
		{Label: "Posts Studio", URL: "/admin/cms/post"},
	})

	for _, sub := range []map[string]any{
		{"email": "cto@acme.example", "plan": "enterprise", "verified": true},
		{"email": "lead@globex.example", "plan": "pro", "verified": true},
		{"email": "reader@indie.example", "plan": "free", "verified": false},
	} {
		_, _ = panel.CreateRecord(ctx, op, "subscribers", sub)
	}
}

func main() {
	dir := os.Getenv("ADMIN_SHOWCASE_DATA_DIR")
	if dir == "" {
		dir = "./.admin-showcase-data"
	}
	mux, panel, err := BuildShowcaseMux(dir)
	if err != nil {
		log.Fatalf("BuildShowcaseMux: %v", err)
	}
	seedShowcaseData(panel)

	addr := os.Getenv("ADDR")
	if addr == "" {
		addr = "127.0.0.1:8095"
	}
	srv := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	log.Printf("Standalone RawGo Admin Showcase listening on http://%s/admin", addr)
	log.Fatal(srv.ListenAndServe())
}
