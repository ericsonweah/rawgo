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
	if !ok {
		return ""
	}
	switch role {
	case "admin", "editor", "author", "contributor", "subscriber":
	default:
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
	case "subscriber":
		return &admin.Principal{
			ID:       "usr_subscriber",
			Name:     "Sam Patel (Subscriber)",
			TenantID: "tenant_studio",
			Roles:    []string{"subscriber"},
		}
	case "contributor":
		return &admin.Principal{
			ID:       "usr_contributor",
			Name:     "Casey Wu (Contributor)",
			TenantID: "tenant_studio",
			Roles:    []string{"contributor"},
		}
	case "author":
		return &admin.Principal{
			ID:       "usr_author",
			Name:     "Avery Author",
			TenantID: "tenant_studio",
			Roles:    []string{"author"},
		}
	case "editor":
		return &admin.Principal{
			ID:          "usr_editor",
			Name:        "Eli Editor",
			TenantID:    "tenant_studio",
			Roles:       []string{"editor"},
			Permissions: []string{"cms.publish"},
		}
	case "admin":
		return &admin.Principal{
			ID:           "usr_admin",
			Name:         "Ada Operator",
			TenantID:     "tenant_studio",
			Roles:        []string{"administrator"},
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
		Locales: []admin.LocaleSpec{
			{Code: "en", Label: "English", Direction: "ltr", IsDefault: true},
			{Code: "es", Label: "Español", Direction: "ltr"},
		},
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
		SavedViews: []admin.SavedViewSpec{
			{Slug: "enterprise", Label: "Enterprise Seats", Filters: map[string]string{"plan": "enterprise"}, SortField: "email"},
			{Slug: "pro", Label: "Pro Members", Filters: map[string]string{"plan": "pro"}, SortField: "email"},
			{Slug: "unverified", Label: "Unverified", Filters: map[string]string{"verified": "false"}},
		},
	}); err != nil {
		return nil, nil, err
	}

	// Register parent Service Catalog ("services") with HasMany -> "deployments"
	if err := panel.RegisterResource(admin.ResourceSpec{
		Slug:          "services",
		Title:         "Service Catalog",
		SingularTitle: "Service",
		Description:   "Production services with inline HasMany Release Deployments.",
		TenantScoped:  true,
		Fields: []admin.FieldSpec{
			{Name: "name", Label: "Service Name", Type: admin.FieldText, Required: true, Searchable: true, Sortable: true},
			{Name: "owner_team", Label: "Owner Team", Type: admin.FieldText, Required: true, Searchable: true},
		},
		HasMany: []admin.HasManySpec{
			{Resource: "deployments", ForeignKey: "service_id", Title: "Service Rollout History"},
		},
	}); err != nil {
		return nil, nil, err
	}

	// Register a workflow-governed Back-Office Resource ("deployments") with BelongsTo -> "services" and a typed state machine
	if err := panel.RegisterResource(admin.ResourceSpec{
		Slug:               "deployments",
		Title:              "Release Deployments",
		SingularTitle:      "Deployment",
		Description:        "Production rollout ledger governed by a typed state-machine workflow and relational Service lookup.",
		RequiredPermission: "deployments.manage",
		TenantScoped:       true,
		Fields: []admin.FieldSpec{
			{
				Name:  "service_id",
				Label: "Catalog Service",
				Type:  admin.FieldText,
				BelongsTo: &admin.BelongsToSpec{
					Resource:      "services",
					DisplayField:  "name",
					EnforceExists: true,
				},
			},
			{Name: "service", Label: "Service Slug", Type: admin.FieldText, Required: true, Searchable: true, Sortable: true},
			{Name: "version", Label: "Version", Type: admin.FieldText, Required: true, Searchable: true},
			{Name: "region", Label: "Region", Type: admin.FieldText, Required: true, Filterable: true},
			{
				Name:       "state",
				Label:      "Rollout State",
				Type:       admin.FieldBadge,
				Filterable: true,
				Options: []admin.FieldOption{
					{Value: "queued", Label: "Queued", Tone: "neutral"},
					{Value: "canary", Label: "Canary 10%", Tone: "warning"},
					{Value: "promoted", Label: "Promoted 100%", Tone: "success"},
					{Value: "rolled_back", Label: "Rolled Back", Tone: "danger"},
				},
				Default: "queued",
			},
		},
		SavedViews: []admin.SavedViewSpec{
			{Slug: "canary", Label: "Active Canaries", Filters: map[string]string{"state": "canary"}},
			{Slug: "promoted", Label: "Promoted", Filters: map[string]string{"state": "promoted"}},
		},
		Workflow: &admin.ResourceWorkflowSpec{
			StateField: "state",
			Initial:    "queued",
			States: []admin.FieldOption{
				{Value: "queued", Label: "Queued", Tone: "neutral"},
				{Value: "canary", Label: "Canary 10%", Tone: "warning"},
				{Value: "promoted", Label: "Promoted 100%", Tone: "success"},
				{Value: "rolled_back", Label: "Rolled Back", Tone: "danger"},
			},
			Transitions: map[string][]string{
				"queued":      {"canary", "rolled_back"},
				"canary":      {"promoted", "rolled_back"},
				"promoted":    {"rolled_back"},
				"rolled_back": {"queued"},
			},
		},
	}); err != nil {
		return nil, nil, err
	}

	// Register a CSP-sanitized Custom Block ("pricing_card") into Block Studio
	if err := panel.RegisterCustomBlock(admin.CustomBlockSpec{
		Type:        "pricing_card",
		Label:       "Pricing & SLA Card",
		Description: "Sanitized semantic pricing/SLA card block for product announcements.",
		Render: func(_ context.Context, blk admin.ContentBlock) (string, error) {
			return fmt.Sprintf(
				`<section class="rg-callout" role="region" aria-label="Pricing Tier"><strong>Pricing &amp; SLA Card</strong><p>%s</p></section>`,
				html.EscapeString(blk.Text),
			), nil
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

	synd := panel.PublicSyndicationHandler("http://127.0.0.1:8095", "tenant_studio")
	mux.Handle("/feed.xml", synd)
	mux.Handle("/atom.xml", synd)
	mux.Handle("/feed.json", synd)
	mux.Handle("/sitemap.xml", synd)
	mux.Handle("/forms/", panel.PublicFormHandler("tenant_studio"))
	mux.Handle("/comments", panel.PublicCommentHandler("tenant_studio"))
	mux.Handle("/comments/", panel.PublicCommentHandler("tenant_studio"))

	mux.HandleFunc("/login", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			_ = r.ParseForm()
			role := strings.TrimSpace(r.FormValue("role"))
			if role == "" {
				logUser := strings.ToLower(strings.TrimSpace(r.FormValue("log")))
				pwd := r.FormValue("pwd")
				switch logUser {
				case "admin", "ada", "ada@rawgo.dev":
					if pwd == "wrong-password" || pwd == "invalid" {
						w.Header().Set("Content-Type", "text/html; charset=utf-8")
						w.WriteHeader(http.StatusUnauthorized)
						_, _ = fmt.Fprint(w, admin.RenderLoginPageHTML(admin.LoginViewOptions{
							BrandTitle:       "RawGo Studio & Ops",
							SiteURL:          "/",
							AssetsPrefix:     "/admin",
							ActionURL:        "/login",
							Username:         r.FormValue("log"),
							ErrorMessage:     "The password you entered for the username " + r.FormValue("log") + " is incorrect.",
							ShowDemoPersonas: true,
						}))
						return
					}
					role = "admin"
				case "editor", "eli@rawgo.dev":
					role = "editor"
				case "author", "avery@rawgo.dev":
					role = "author"
				case "contributor":
					role = "contributor"
				case "subscriber":
					role = "subscriber"
				default:
					w.Header().Set("Content-Type", "text/html; charset=utf-8")
					w.WriteHeader(http.StatusUnauthorized)
					_, _ = fmt.Fprint(w, admin.RenderLoginPageHTML(admin.LoginViewOptions{
						BrandTitle:       "RawGo Studio & Ops",
						SiteURL:          "/",
						AssetsPrefix:     "/admin",
						ActionURL:        "/login",
						Username:         r.FormValue("log"),
						ErrorMessage:     "The username " + r.FormValue("log") + " is not registered on this site.",
						ShowDemoPersonas: true,
					}))
					return
				}
			}
			switch role {
			case "admin", "editor", "author", "contributor", "subscriber":
			default:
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
		errMsg := ""
		if r.URL.Query().Get("login_error") != "" {
			errMsg = r.URL.Query().Get("login_error")
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, admin.RenderLoginPageHTML(admin.LoginViewOptions{
			BrandTitle:       "RawGo Studio & Ops",
			SiteURL:          "/",
			AssetsPrefix:     "/admin",
			ActionURL:        "/login",
			ErrorMessage:     errMsg,
			ShowDemoPersonas: true,
		}))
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
		activeTheme := panel.ActiveTheme()
		tone := activeTheme.PaletteTone
		if tone == "" {
			tone = "light"
		}
		general := panel.GetSettingsValues("tenant_studio")["general"]
		siteTitle := "RawGo Public Publication"
		if general != nil && strings.TrimSpace(fmt.Sprint(general["site_title"])) != "" {
			siteTitle = fmt.Sprint(general["site_title"])
		}
		tagline := "Live server-rendered articles powered by RawGo Admin Block Studio."
		if general != nil && strings.TrimSpace(fmt.Sprint(general["tagline"])) != "" {
			tagline = fmt.Sprint(general["tagline"])
		}
		maint := general != nil && general["maintenance_mode"] == true

		published := panel.ListContent("tenant_studio", "post", string(admin.StatusPublished), "")
		lang := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("lang")))
		if lang == "" {
			lang = "en"
		}
		panel.RecordAnalyticsEvent(r.Context(), r.RemoteAddr+"|"+r.Header.Get("User-Agent"), admin.AnalyticsEventInput{
			TenantID: "tenant_studio",
			Path:     "/",
			Title:    siteTitle,
			Event:    "view",
		})
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<!DOCTYPE html>
<html lang="%s" data-rg-theme="%s">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>%s</title>
  <link rel="stylesheet" href="/admin/assets/admin.css">
</head>
<body class="rg-admin-body" data-rg-theme="%s">
  <header class="rg-topbar">
    <nav class="rg-inline-form" aria-label="Primary site navigation">
`, html.EscapeString(lang), html.EscapeString(tone), html.EscapeString(siteTitle), html.EscapeString(tone))
		if mn, ok := panel.GetMenu("tenant_studio", "primary"); ok && len(mn.Items) > 0 {
			for _, it := range mn.Items {
				if admin.IsSafeHrefOrSrc(it.URL) {
					_, _ = fmt.Fprintf(w, "      <a class=\"rg-btn rg-btn-sm\" href=\"%s\">%s</a>\n",
						html.EscapeString(it.URL), html.EscapeString(it.Label))
				}
			}
		} else {
			_, _ = fmt.Fprintln(w, "      <a class=\"rg-btn rg-btn-sm\" href=\"/\">Home</a>")
		}
		_, _ = fmt.Fprintf(w, `    </nav>
    <div class="rg-inline-form">
      <span class="rg-badge">Theme: %s</span>
      <a class="rg-btn rg-btn-sm rg-btn-primary" href="/admin">Open /admin</a>
      <a class="rg-btn rg-btn-sm" href="/login">Switch Persona</a>
    </div>
  </header>
  <main class="rg-main">
`, html.EscapeString(activeTheme.Title))
		if maint {
			_, _ = fmt.Fprintln(w, `    <div class="rg-alert rg-alert-error" role="status">Maintenance Mode is currently enabled in /admin/settings.</div>`)
		}
		_, _ = fmt.Fprintf(w, `    <div class="rg-page-header">
      <div>
        <h1 class="rg-page-title">%s (%d Published)</h1>
        <p class="rg-subtitle">%s</p>
      </div>
    </div>
`, html.EscapeString(siteTitle), len(published), html.EscapeString(tagline))
		for _, rawP := range published {
			p := panel.ResolveContentLocalized(rawP, lang)
			words, mins := admin.CountContentWords(p.Blocks)
			_, _ = fmt.Fprintf(w, "    <article class=\"rg-card\"><div class=\"rg-toolbar\"><h2 class=\"rg-card-title\">%s</h2><span class=\"rg-badge\">%d words · ~%d min read</span></div>%s</article>\n",
				html.EscapeString(p.Title), words, mins, p.RenderedHTML)
		}
		_, _ = fmt.Fprintln(w, "  </main>\n</body>\n</html>")
	})
	return mux, panel, nil
}

func seedShowcaseData(panel *admin.Panel) {
	op := principalForRole("admin")
	ctx := context.Background()
	if _, ok := panel.GetForm("tenant_studio", "contact"); !ok {
		_, _ = panel.SaveForm(ctx, op, admin.FormSpec{
			Slug:           "contact",
			Title:          "Contact Studio & Partnerships",
			Description:    "Send an inquiry to the engineering team (guarded by honeypot & rate limiter).",
			SubmitLabel:    "Send Inquiry",
			SuccessMessage: "Thank you — your message is now in the /admin/forms/contact inbox.",
			Fields: []admin.FieldSpec{
				{Name: "name", Label: "Full Name", Type: admin.FieldText, Required: true},
				{Name: "email", Label: "Work Email", Type: admin.FieldEmail, Required: true},
				{Name: "message", Label: "Project Details", Type: admin.FieldTextarea, Required: true},
			},
		})
	}
	if len(panel.ListContent("tenant_studio", "post", "", "")) > 0 {
		return
	}

	catSys, _ := panel.CreateTerm(ctx, op, "category", "Systems Engineering", "systems", "", "Distributed & compiled Go")
	tagZero, _ := panel.CreateTerm(ctx, op, "tag", "Zero Dependencies", "zero-deps", "", "")

	p1, err := panel.SaveContent(ctx, op, "post", "", admin.ContentInput{
		Title:   "Welcome to RawGo Admin V2",
		Excerpt: "Unified Application Back-Office, Resource Workflows, Saved Views, Theme Switcher, and Collaborative Block Studio.",
		TermIDs: []string{catSys.ID, tagZero.ID},
		Blocks: []admin.ContentBlock{
			{Type: "heading", Level: 2, Text: "Back-Office + Publishing in One Binary"},
			{Type: "paragraph", Text: "Manage typed database resources with Saved View tabs and state-machine Workflows, compose structured blocks with live outline & CRDT collaboration, preview across themes with signed tokens, and audit every mutation with zero node_modules."},
			{Type: "callout", Tone: "info", Text: "Press Cmd+K (or Ctrl+K) anywhere in /admin to launch the global Command Palette, or toggle Light / Dark / Warm workspace themes in the top header."},
			{Type: "pricing_card", Text: "Enterprise Cluster Edition — SQLite/SQL + Linearizable Raft Replication + WASI Custom Blocks included."},
			{Type: "code", Language: "go", Text: "panel, _ := admin.New(admin.Config{BrandTitle: \"RawGo Studio\"})\nmux.Handle(\"/admin/\", panel)"},
		},
		Fields: map[string]any{
			"seo_title": "Welcome to RawGo Admin V2",
			"featured":  true,
		},
		ChangeNote: "Seeded V2 launch post",
	})
	if err == nil {
		_, _ = panel.TransitionContent(ctx, op, "post", p1.ID, admin.StatusPublished, nil)
		_, _ = panel.SaveContentTranslation(ctx, op, "post", p1.ID, "es", admin.ContentInput{
			Title:   "Bienvenido a RawGo Admin V4",
			Slug:    "bienvenido-a-rawgo-admin-v4",
			Excerpt: "Back-Office unificado, publicación multilingüe, analítica privada sin cookies y copiloto editorial.",
			Blocks: []admin.ContentBlock{
				{Type: "heading", Level: 2, Text: "Back-Office + Publicación Multilingüe en un Solo Binario"},
				{Type: "paragraph", Text: "Administra recursos tipados, traduce bloques estructurados sin dependencias externas y mide lecturas sin cookies."},
			},
		})
		for i := range 3 {
			panel.RecordAnalyticsEvent(ctx, fmt.Sprintf("seed-visitor-%d", i), admin.AnalyticsEventInput{
				TenantID:    "tenant_studio",
				ContentID:   p1.ID,
				Path:        "/posts/" + p1.Slug,
				Title:       p1.Title,
				Event:       "complete",
				ReadSeconds: 75,
			})
		}
	}

	_, _ = panel.SaveContent(ctx, op, "post", "", admin.ContentInput{
		Title:   "Draft: Multi-Region SQLite & Raft Playbook",
		Excerpt: "Deep dive into SQLCMSBackend, Raft ReadIndex consensus, and Peritext/MoveTree CRDT convergence.",
		TermIDs: []string{catSys.ID},
		Blocks: []admin.ContentBlock{
			{Type: "heading", Level: 2, Text: "Linearizable Publishing & Signed Previews"},
			{Type: "paragraph", Text: "Open this draft in Block Studio and click 'Preview in Theme' to mint a stateless HMAC-SHA256 preview link across Editorial, Midnight Ops, or Warm Paper themes."},
		},
		ChangeNote: "Initial V2 draft",
	})

	_, _ = panel.SaveContent(ctx, op, "changelog", "", admin.ContentInput{
		Title:   "primitives/admin v0.5.0 Released",
		Excerpt: "V5 WordPress-Familiar Administration Experience: Screen Options, Quick/Bulk Edit, Autosave & Conflict Guard, Resumable Media, Users/Roles, Comments Moderation, and WXR 1.2 Import/Export.",
		Fields:  map[string]any{"semver": "v0.5.0"},
		Blocks: []admin.ContentBlock{
			{Type: "paragraph", Text: "Delivered WordPress-level administrative workflows, per-user Screen Options, autosave & stale-update conflict recovery, resumable chunked uploads, PBKDF2 user/role management, threaded comment moderation, WXR 1.2 XML import/export, and Site Health."},
		},
	})
	if p1.ID != "" {
		if cmt, cErr := panel.SubmitComment(ctx, "tenant_studio", admin.CommentInput{
			ContentID:   p1.ID,
			AuthorName:  "Grace Hopper",
			AuthorEmail: "grace@example.org",
			AuthorIP:    "127.0.0.1",
			Body:        "Refreshing to see a zero-dependency Go admin with familiar editorial ergonomics!",
		}); cErr == nil {
			_, _ = panel.ModerateComment(ctx, op, cmt.ID, "approved")
		}
	}

	_, _ = panel.SaveForm(ctx, op, admin.FormSpec{
		Slug:           "contact",
		Title:          "Contact Studio & Partnerships",
		Description:    "Send an inquiry to the engineering team (guarded by honeypot & rate limiter).",
		SubmitLabel:    "Send Inquiry",
		SuccessMessage: "Thank you — your message is now in the /admin/forms/contact inbox.",
		Fields: []admin.FieldSpec{
			{Name: "name", Label: "Full Name", Type: admin.FieldText, Required: true},
			{Name: "email", Label: "Work Email", Type: admin.FieldEmail, Required: true},
			{Name: "message", Label: "Project Details", Type: admin.FieldTextarea, Required: true},
		},
	})

	_, _ = panel.SaveMenu(ctx, op, "primary", "Primary Header Navigation", []admin.MenuItem{
		{Label: "Home (EN)", URL: "/"},
		{Label: "Español", URL: "/?lang=es"},
		{Label: "Contact Form", URL: "/forms/contact"},
		{Label: "RSS Feed", URL: "/feed.xml"},
		{Label: "JSON Feed", URL: "/feed.json"},
		{Label: "Admin Dashboard", URL: "/admin"},
	})

	for _, sub := range []map[string]any{
		{"email": "cto@acme.example", "plan": "enterprise", "verified": true},
		{"email": "lead@globex.example", "plan": "pro", "verified": true},
		{"email": "reader@indie.example", "plan": "free", "verified": false},
	} {
		_, _ = panel.CreateRecord(ctx, op, "subscribers", sub)
	}

	svcGateway, _ := panel.CreateRecord(ctx, op, "services", map[string]any{"name": "Edge Gateway", "owner_team": "Platform Networking"})
	svcLedger, _ := panel.CreateRecord(ctx, op, "services", map[string]any{"name": "Billing Ledger", "owner_team": "Financial Core"})
	svcSearch, _ := panel.CreateRecord(ctx, op, "services", map[string]any{"name": "Search Indexer", "owner_team": "Discovery"})

	for _, dep := range []map[string]any{
		{"service_id": svcGateway["id"], "service": "edge-gateway", "version": "v2.4.0", "region": "us-east-1", "state": "canary"},
		{"service_id": svcLedger["id"], "service": "billing-ledger", "version": "v1.18.2", "region": "eu-central-1", "state": "promoted"},
		{"service_id": svcSearch["id"], "service": "search-indexer", "version": "v2.5.0-rc1", "region": "ap-northeast-1", "state": "queued"},
	} {
		_, _ = panel.CreateRecord(ctx, op, "deployments", dep)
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

	schedCtx, schedCancel := context.WithCancel(context.Background())
	defer schedCancel()
	_ = panel.StartScheduler(schedCtx, 15*time.Second)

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
