// Command admin-showcase demonstrates direct standalone composition of
// github.com/ericsonweah/rawgo/primitives/admin in an ordinary Go net/http
// application with ZERO MVC imports and ZERO third-party dependencies.
package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"html"
	"image"
	"image/color"
	"image/png"
	"log"
	"net/http"
	"net/http/httptest"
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
		MenuIcon:        "megaphone",
		HasArchive:      true,
		ArchiveSlug:     "changelogs",
		RewriteSlug:     "changelogs",
		SupportsBlocks:  true,
		SupportsExcerpt: true,
		Fields: []admin.FieldSpec{
			{Name: "semver", Label: "Semantic Version", Type: admin.FieldText, Required: true, Searchable: true},
		},
	}); err != nil {
		return nil, nil, err
	}

	// Register V7 Enterprise CPT Pro + ACF Pro Schemas (Taxonomies, CPTs, Bidirectional Relationships, Repeaters, Flexible Content & Options Page)
	if err := registerEnterpriseCPTACFSchemas(panel); err != nil {
		return nil, nil, err
	}

	// Mount in-process SigV4 S3 mock handler (admin.NewS3MockHandler) for zero-account offline S3 offload,
	// live SigV4 connection probes, and presigned 302 downloads on both httptest and live HTTP servers.
	s3Mock := admin.NewS3MockHandler()
	panel.SetStorageHTTPClient(&http.Client{
		Timeout: 15 * time.Second,
		Transport: &inProcessS3RoundTripper{
			mock:     s3Mock,
			fallback: http.DefaultTransport,
		},
	})

	mux := http.NewServeMux()
	mux.Handle("/admin", panel)
	mux.Handle("/admin/", panel)
	mux.Handle("/"+admin.TestS3Bucket+"/", s3Mock)
	mux.Handle("/legal-vault/", s3Mock)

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

	heroPNG := makeShowcaseHeroPNG()
	mux.HandleFunc("/brand-hero.png", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write(heroPNG)
		}
	})

	rawStorefront := showcaseStorefrontWithLCPAndSurrogateKeys(panel, panel.PublicSiteHandler(admin.PublicSiteOptions{
		TenantID:  "tenant_studio",
		LogoutURL: "/logout",
	}))
	edgeStorefront := panel.WrapPublicEdgeCache(rawStorefront)
	mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.TrimSpace(r.Header.Get("X-Demo-User")) != "" {
			w.Header().Set("X-RawGo-Edge-Cache", "BYPASS")
			rawStorefront.ServeHTTP(w, r)
			return
		}
		edgeStorefront.ServeHTTP(w, r)
	}))
	return mux, panel, nil
}

type bufferedStorefrontWriter struct {
	hdr    http.Header
	buf    bytes.Buffer
	status int
}

func (bw *bufferedStorefrontWriter) Header() http.Header { return bw.hdr }
func (bw *bufferedStorefrontWriter) WriteHeader(code int) {
	if bw.status == 0 {
		bw.status = code
	}
}
func (bw *bufferedStorefrontWriter) Write(p []byte) (int, error) {
	if bw.status == 0 {
		bw.status = http.StatusOK
	}
	return bw.buf.Write(p)
}

func showcaseStorefrontWithLCPAndSurrogateKeys(panel *admin.Panel, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if p == "" || p == "/" {
			admin.RecordEdgeSurrogateKeys(w, "archive:home", "theme:active")
		} else {
			admin.RecordEdgeSurrogateKeys(w, "theme:active")
			trimmed := strings.Trim(p, "/")
			if seg, slug, ok := strings.Cut(trimmed, "/"); ok && slug != "" {
				switch seg {
				case "posts":
					admin.RecordEdgeSurrogateKeys(w, "type:post")
					for _, it := range panel.ListContent("tenant_studio", "post", string(admin.StatusPublished), "") {
						if it.Slug == slug {
							admin.RecordEdgeSurrogateKeys(w, "post:"+it.ID)
							break
						}
					}
				case "case-studies":
					admin.RecordEdgeSurrogateKeys(w, "type:case-study")
					for _, it := range panel.ListContent("tenant_studio", "case-study", string(admin.StatusPublished), "") {
						if it.Slug == slug {
							admin.RecordEdgeSurrogateKeys(w, "post:"+it.ID)
							break
						}
					}
				case "customers":
					admin.RecordEdgeSurrogateKeys(w, "type:customer")
					for _, it := range panel.ListContent("tenant_studio", "customer", string(admin.StatusPublished), "") {
						if it.Slug == slug {
							admin.RecordEdgeSurrogateKeys(w, "post:"+it.ID)
							break
						}
					}
				case "changelogs":
					admin.RecordEdgeSurrogateKeys(w, "type:changelog")
				}
			}
		}

		if (p != "" && p != "/") || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
			next.ServeHTTP(w, r)
			return
		}

		rec := &bufferedStorefrontWriter{hdr: make(http.Header)}
		// Propagate any already-recorded surrogate keys onto upstream recorder/response
		next.ServeHTTP(rec, r)
		for k, vs := range rec.hdr {
			for _, v := range vs {
				w.Header().Add(k, v)
			}
		}
		if tags := strings.FieldsFunc(rec.hdr.Get("Cache-Tag"), func(c rune) bool { return c == ',' || c == ' ' }); len(tags) > 0 {
			admin.RecordEdgeSurrogateKeys(w, tags...)
		}
		status := rec.status
		if status == 0 {
			status = http.StatusOK
		}
		body := rec.buf.Bytes()
		if status == http.StatusOK && strings.Contains(strings.ToLower(rec.hdr.Get("Content-Type")), "text/html") {
			heroMarkup := `<figure class="wp-block-constrained rg-storefront-hero"><img src="/brand-hero.png" alt="RawGo Sovereign Studio Hero" width="640" height="360"></figure>`
			if idx := bytes.Index(body, []byte(`<div class="wp-block-query-header">`)); idx >= 0 && !bytes.Contains(body, []byte(`/brand-hero.png`)) {
				var merged bytes.Buffer
				merged.Grow(len(body) + len(heroMarkup))
				merged.Write(body[:idx])
				merged.WriteString(heroMarkup)
				merged.Write(body[idx:])
				body = merged.Bytes()
			}
		}
		w.WriteHeader(status)
		if r.Method != http.MethodHead {
			_, _ = w.Write(body)
		}
	})
}

func seedShowcaseData(panel *admin.Panel, siteOrigin ...string) {
	origin := "http://127.0.0.1:8095"
	if len(siteOrigin) > 0 && strings.TrimSpace(siteOrigin[0]) != "" {
		origin = strings.TrimRight(strings.TrimSpace(siteOrigin[0]), "/")
	}
	seedV9StorageFoldersAndDocumentLibraries(panel, origin)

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
		seedV10ContinuityStagingAndEdge(panel)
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
		{Label: "Home (EN)", URL: "/", Type: "custom"},
		{Label: "Español", URL: "/?lang=es", Type: "custom"},
		{Label: "Press Kit Library", URL: "/admin/dl/public-press-kit", Type: "custom"},
		{Label: "Contact Form", URL: "/forms/contact", Type: "custom"},
		{Label: "RSS Feed", URL: "/feed.xml", Type: "custom"},
		{Label: "JSON Feed", URL: "/feed.json", Type: "custom"},
		{Label: "Admin Dashboard", URL: "/admin", Type: "custom"},
	})
	_, _ = panel.SaveMenu(ctx, op, "footer", "Footer Colophon Links", []admin.MenuItem{
		{Label: "Privacy Analytics", URL: "/admin/analytics", Type: "custom"},
		{Label: "Sitemap", URL: "/sitemap.xml", Type: "custom"},
	})
	_ = panel.RegisterPlugin(admin.PluginSpec{
		PluginManifest: admin.PluginManifest{
			Slug:          "studio-sla-badge",
			Name:          "Studio SLA & Cluster Status Extension",
			Description:   "Showcase plugin demonstrating code-registered RawGo plugins with Settings integration and [sla_status] public shortcode.",
			Version:       "1.2.0",
			Author:        "RawGo Showcase Team",
			DefaultActive: true,
			IconSlug:      "chart",
			MenuParent:    "appearance",
			MenuTitle:     "SLA Banner Badge",
			SettingsFields: []admin.FieldSpec{
				{Name: "sla_target", Label: "Published SLA Target", Type: admin.FieldText, Default: "99.99% Multi-Region"},
			},
			Shortcodes: map[string]string{
				"[sla_status]": `<span class="rg-wp-pill">99.99% Verified Uptime</span>`,
			},
		},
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

	// Seed Enterprise CPTs (Customers <-> Case Studies bidirectional relationship) & Brand Options Page
	indFin, _ := panel.CreateTerm(ctx, op, "industry", "Financial Infrastructure", "fintech", "", "Regulated low-latency financial systems")
	indCloud, _ := panel.CreateTerm(ctx, op, "industry", "Sovereign Cloud & AI", "sovereign-cloud", "", "Self-hosted sovereign compute fleets")

	custApex, _ := panel.SaveContent(ctx, op, "customer", "", admin.ContentInput{
		Title:   "Apex Clearing Global",
		Slug:    "apex-clearing-global",
		Excerpt: "Multi-region deterministic settlement engine built on RawGo.",
		Status:  admin.StatusPublished,
		TermIDs: []string{indFin.ID},
		Fields: map[string]any{
			"tier":             "sovereign",
			"headquarters":     "New York & Zurich",
			"contract_arr_usd": 480000,
		},
		Blocks: []admin.ContentBlock{
			{Type: "paragraph", Text: "Apex Clearing Global runs mission-critical settlement clusters across three continents with zero external runtime dependencies."},
		},
	})
	custOrbital, _ := panel.SaveContent(ctx, op, "customer", "", admin.ContentInput{
		Title:   "Orbital Telemetry Labs",
		Slug:    "orbital-telemetry-labs",
		Excerpt: "High-throughput satellite downlink ingestion and observability.",
		Status:  admin.StatusPublished,
		TermIDs: []string{indCloud.ID},
		Fields: map[string]any{
			"tier":             "enterprise",
			"headquarters":     "Munich",
			"contract_arr_usd": 220000,
		},
		Blocks: []admin.ContentBlock{
			{Type: "paragraph", Text: "Orbital Telemetry Labs ingests 1.4M telemetry frames per second into zero-dependency Go storage."},
		},
	})

	if custApex.ID != "" {
		_, _ = panel.SaveContent(ctx, op, "case-study", "", admin.ContentInput{
			Title:   "How Apex Cut P99 Settlement Latency by 64% with RawGo",
			Slug:    "apex-settlement-latency-case-study",
			Excerpt: "Replacing 1,200 transitive dependencies with compiled RawGo primitives and Raft replication.",
			Status:  admin.StatusPublished,
			TermIDs: []string{indFin.ID},
			Fields: map[string]any{
				"client_sector":     "Capital Markets",
				"has_sla":           true,
				"sla_uptime_target": "99.999%",
				"cta_link": map[string]any{
					"url":    "/forms/contact",
					"title":  "Request Architecture Briefing",
					"target": "_self",
				},
				"impact_metrics": []map[string]any{
					{"metric_label": "P99 Settlement Latency", "delta": "-64% (1.8ms -> 0.65ms)"},
					{"metric_label": "Container Image Footprint", "delta": "14 MB static binary"},
					{"metric_label": "Third-Party CVEs", "delta": "0 (100% stdlib + RawGo)"},
				},
				"architecture_sections": []map[string]any{
					{"acf_fc_layout": "executive_quote", "quote_text": "Moving to RawGo eliminated supply-chain audit freezes overnight.", "speaker": "VP of Core Clearing, Apex"},
					{"acf_fc_layout": "benchmark_callout", "headline": "Zero-Allocation Hot Path", "summary": "Sustained 420,000 RPS per node with deterministic tail latency."},
				},
				"related_customers": []string{custApex.ID, custOrbital.ID},
			},
			Blocks: []admin.ContentBlock{
				{Type: "heading", Level: 2, Text: "Deterministic Infrastructure at Global Scale"},
				{Type: "paragraph", Text: "Apex consolidated its control plane, customer portal, and editorial publishing onto a single compiled Go deployment."},
			},
		})
	}

	_, _ = panel.SaveOptionsValues(ctx, op, "brand-settings", map[string]any{
		"announcement_banner": "RawGo Enterprise CPT Pro + ACF Pro Suite — Zero Third-Party Dependencies",
		"enable_global_cta":   true,
		"global_cta_link": map[string]any{
			"url":    "/case-studies",
			"title":  "Explore Customer Case Studies",
			"target": "_self",
		},
		"trust_highlights": []map[string]any{
			{"badge": "SOC2 Type II Ready", "detail": "CRC32 tamper-evident audit logs"},
			{"badge": "Strict CSP", "detail": "Zero inline styles or scripts"},
		},
	})

	seedV10ContinuityStagingAndEdge(panel)
}

func seedV10ContinuityStagingAndEdge(panel *admin.Panel) {
	if len(panel.ListBackupSnapshots("tenant_studio")) > 0 {
		return
	}
	ctx := context.Background()
	op := principalForRole("admin")

	// 1. Seed two Merkle-verified incremental snapshots shipped to the S3 profile ("sp_s3_cdn")
	snapBaseline, err := panel.CreateBackupSnapshot(ctx, op, admin.BackupCreateRequest{
		Label:             "Initial Launch Baseline",
		Note:              "Full Merkle-verified baseline snapshot of published CMS posts, CPTs, ACF schemas, media, and relational resources.",
		Kind:              admin.BackupKindManual,
		StorageProfileID:  "sp_s3_cdn",
		IncludeMediaBlobs: true,
		IncludeResources:  true,
	})
	if err == nil {
		_, _ = panel.VerifyBackupSnapshot(ctx, op, snapBaseline.ID)
	}

	v10DocPost, err := panel.SaveContent(ctx, op, "post", "", admin.ContentInput{
		Title:   "RawGo Admin V10: Merkle Continuity, CoW Staging & Edge OS",
		Slug:    "rawgo-admin-v10-continuity-edge-os",
		Excerpt: "Incremental RFC 9162 Merkle S3 snapshots, 3-way structural staging diffs, and 32-shard surrogate-key edge caching.",
		Status:  admin.StatusPublished,
		Blocks: []admin.ContentBlock{
			{Type: "heading", Level: 2, Text: "Zero-Downtime Continuity & Sub-Millisecond Edge Delivery"},
			{Type: "paragraph", Text: "Unchanged content-addressed backup leaves transfer zero bytes across incremental snapshots while atomic off-lock swaps keep restore latency under a millisecond."},
		},
		ChangeNote: "Added V10 Continuity & Edge documentation dispatch",
	})
	if err == nil {
		_, _ = panel.TransitionContent(ctx, op, "post", v10DocPost.ID, admin.StatusPublished, nil)
	}

	snapInc, err := panel.CreateBackupSnapshot(ctx, op, admin.BackupCreateRequest{
		Label:             "V9 Storage & Docs Incremental",
		Note:              "Incremental S3 snapshot shipping only modified delta chunks while reusing unchanged baseline leaves.",
		Kind:              admin.BackupKindManual,
		StorageProfileID:  "sp_s3_cdn",
		ParentSnapshotID:  snapBaseline.ID,
		IncludeMediaBlobs: true,
		IncludeResources:  true,
	})
	if err == nil {
		_, _ = panel.VerifyBackupSnapshot(ctx, op, snapInc.ID)
	}

	// 2. Seed active "q4-launch-sandbox" CoW Staging Environment with 3-way diffs across post, landing page, theme & menu
	stgEnv, err := panel.CreateStagingEnvironment(ctx, op,
		"Q4 Launch Sandbox",
		"q4-launch-sandbox",
		"Copy-on-write sandbox staging Q4 launch headline updates, a new enterprise landing page, Midnight Ops theme, and primary navigation.",
	)
	if err == nil {
		if stgPanel, ok := panel.StagingPanel("tenant_studio", stgEnv.Slug); ok {
			posts := stgPanel.ListContent("tenant_studio", "post", string(admin.StatusPublished), "")
			if len(posts) > 0 {
				target := posts[0]
				updatedBlocks := append([]admin.ContentBlock{}, target.Blocks...)
				updatedBlocks = append(updatedBlocks, admin.ContentBlock{
					Type: "callout",
					Tone: "success",
					Text: "Q4 Staged Callout: Verified inside q4-launch-sandbox with zero V9 media blob duplication.",
				})
				_, _ = stgPanel.SaveContent(ctx, op, "post", target.ID, admin.ContentInput{
					Title:      target.Title + " (Q4 Edition)",
					Slug:       target.Slug,
					Excerpt:    "Staged Q4 edition featuring Merkle-verified S3 continuity, 3-way CoW sandboxes, and surrogate-key edge caching.",
					Status:     admin.StatusPublished,
					TermIDs:    target.TermIDs,
					Blocks:     updatedBlocks,
					Fields:     target.Fields,
					ChangeNote: "Staged Q4 headline and callout update",
				})
			}

			_, _ = stgPanel.SaveContent(ctx, op, "page", "", admin.ContentInput{
				Title:   "Q4 Enterprise Continuity & Edge Platform",
				Slug:    "q4-enterprise-continuity",
				Excerpt: "Dedicated Q4 launch landing page staged for selective one-click promotion to production.",
				Status:  admin.StatusPublished,
				Blocks: []admin.ContentBlock{
					{Type: "heading", Level: 2, Text: "Built for Mission-Critical Publishing"},
					{Type: "paragraph", Text: "Preview, diff, and selectively promote content, ACF schemas, themes, and navigation menus without overwriting live comments or subscribers."},
				},
			})

			_, _ = stgPanel.SetActiveTheme(ctx, op, "midnight-ops")
			_, _ = stgPanel.SaveMenu(ctx, op, "primary", "Primary Header Navigation", []admin.MenuItem{
				{Label: "Home (EN)", URL: "/"},
				{Label: "Q4 Continuity Launch", URL: "/q4-enterprise-continuity"},
				{Label: "Case Studies", URL: "/case-studies"},
				{Label: "Press Kit Library", URL: "/admin/dl/public-press-kit"},
				{Label: "Contact Form", URL: "/forms/contact"},
				{Label: "Admin Dashboard", URL: "/admin"},
			})
		}

		// Record a live production comment after sandbox creation so PreservedLiveCounts["comments"] is populated!
		livePosts := panel.ListContent("tenant_studio", "post", string(admin.StatusPublished), "")
		if len(livePosts) > 0 {
			if cmt, cErr := panel.SubmitComment(ctx, "tenant_studio", admin.CommentInput{
				ContentID:   livePosts[0].ID,
				AuthorName:  "Ken Thompson",
				AuthorEmail: "ken@example.org",
				AuthorIP:    "127.0.0.1",
				Body:        "Live production comment posted while Q4 Launch Sandbox is active — preserved across staging promotions.",
			}); cErr == nil {
				_, _ = panel.ModerateComment(ctx, op, cmt.ID, "approved")
			}
		}
	}

	// 3. Warm Edge Cache routes ("localhost" host) and record warm HITs so /admin/settings-performance
	// displays real HIT, MISS, HitRatio, latency percentiles, and surrogate tag counts on first load!
	_, _ = panel.WarmEdgeCache(ctx, op, nil, "/case-studies", "/customers")
	warmTarget := panel.WrapPublicEdgeCache(showcaseStorefrontWithLCPAndSurrogateKeys(panel, panel.PublicSiteHandler(admin.PublicSiteOptions{
		TenantID:  "tenant_studio",
		LogoutURL: "/logout",
	})))
	for _, warmPath := range []string{"/", "/case-studies"} {
		req := httptest.NewRequest(http.MethodGet, "http://localhost"+warmPath, nil)
		req.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()
		warmTarget.ServeHTTP(rec, req)
	}
}

func registerEnterpriseCPTACFSchemas(panel *admin.Panel) error {
	pub := true
	if err := panel.RegisterTaxonomy(admin.TaxonomySpec{
		Slug:            "industry",
		Title:           "Industries",
		SingularTitle:   "Industry",
		Hierarchical:    true,
		ObjectTypes:     []string{"case-study", "customer"},
		Public:          &pub,
		RewriteSlug:     "industry",
		ShowAdminColumn: true,
	}); err != nil {
		return err
	}
	if err := panel.RegisterContentType(admin.ContentTypeSpec{
		Slug:            "customer",
		Title:           "Enterprise Customers",
		SingularTitle:   "Customer",
		MenuLabel:       "Customers",
		MenuIcon:        "database",
		MenuPosition:    21,
		Public:          &pub,
		HasArchive:      true,
		ArchiveSlug:     "customers",
		RewriteSlug:     "customers",
		SupportsBlocks:  true,
		SupportsExcerpt: true,
		SupportsMedia:   true,
		Taxonomies:      []string{"industry"},
	}); err != nil {
		return err
	}
	if err := panel.RegisterContentType(admin.ContentTypeSpec{
		Slug:            "case-study",
		Title:           "Case Studies",
		SingularTitle:   "Case Study",
		MenuLabel:       "Case Studies",
		MenuIcon:        "portfolio",
		MenuPosition:    20,
		Public:          &pub,
		HasArchive:      true,
		ArchiveSlug:     "case-studies",
		RewriteSlug:     "case-studies",
		SupportsBlocks:  true,
		SupportsExcerpt: true,
		SupportsMedia:   true,
		Taxonomies:      []string{"industry"},
	}); err != nil {
		return err
	}
	if err := panel.RegisterOptionsPage(admin.OptionsPageSpec{
		Slug:          "brand-settings",
		PageTitle:     "Brand & Global CTA Settings",
		MenuTitle:     "Brand & CTA",
		Description:   "Global announcement banner, primary storefront CTA, and enterprise compliance badges.",
		Icon:          "shield",
		Capability:    "manage_options",
		UpdateButton:  "Save Brand Options",
		UpdatedNotice: "Brand & Global CTA options saved.",
	}); err != nil {
		return err
	}

	if err := panel.RegisterFieldGroup(admin.FieldGroupSpec{
		Slug:        "customer-profile",
		Title:       "Enterprise Customer Account Dossier",
		Description: "Structured customer metadata with Field-Level RBAC on confidential ARR and bidirectional Case Study sync.",
		Active:      true,
		Position:    "normal",
		Style:       "postbox",
		LocationGroups: [][]admin.ACFLocationRule{
			{{Param: "post_type", Operator: "==", Value: "customer"}},
		},
		Fields: []admin.ACFFieldSpec{
			{
				Name:            "tier",
				Label:           "Account Tier",
				Type:            admin.ACFSelect,
				Required:        true,
				WrapperWidth:    50,
				ShowInListTable: true,
				Sortable:        true,
				Filterable:      true,
				QuickEditable:   true,
				BulkEditable:    true,
				Choices: []admin.FieldOption{
					{Value: "sovereign", Label: "Sovereign Cluster"},
					{Value: "enterprise", Label: "Enterprise"},
					{Value: "growth", Label: "Growth"},
				},
			},
			{
				Name:            "headquarters",
				Label:           "Global Headquarters",
				Type:            admin.ACFText,
				WrapperWidth:    50,
				ShowInListTable: true,
				QuickEditable:   true,
			},
			{
				Name:         "contract_arr_usd",
				Label:        "Annual Recurring Revenue (Confidential)",
				Type:         admin.ACFNumber,
				Prepend:      "$",
				Append:       "USD",
				WrapperWidth: 50,
				ViewRoles:    []string{"administrator"},
				EditRoles:    []string{"administrator"},
				Instructions: "Restricted to Administrators via Field-Level RBAC.",
			},
			{
				Name:                     "featured_case_studies",
				Label:                    "Featured Case Studies",
				Type:                     admin.ACFRelationship,
				TargetPostTypes:          []string{"case-study"},
				BidirectionalTargetField: "related_customers",
				ShowInListTable:          true,
				PublicThemeBinding:       true,
			},
		},
	}); err != nil {
		return err
	}

	if err := panel.RegisterFieldGroup(admin.FieldGroupSpec{
		Slug:        "case-study-dossier",
		Title:       "Case Study Metrics, Flexible Layouts & Relationships",
		Description: "ACF Pro-class Tabs, Conditional Logic, Sortable Repeater, Flexible Content, and Bidirectional Customer Relationships.",
		Active:      true,
		Position:    "normal",
		Style:       "postbox",
		ShowInREST:  true,
		LocationGroups: [][]admin.ACFLocationRule{
			{{Param: "post_type", Operator: "==", Value: "case-study"}},
		},
		Fields: []admin.ACFFieldSpec{
			{Name: "tab_overview", Label: "Overview & SLA", Type: admin.ACFTab},
			{
				Name:            "client_sector",
				Label:           "Client Sector",
				Type:            admin.ACFText,
				Required:        true,
				WrapperWidth:    50,
				ShowInListTable: true,
				Sortable:        true,
				QuickEditable:   true,
			},
			{
				Name:          "has_sla",
				Label:         "Contractual Production SLA",
				Type:          admin.ACFTrueFalse,
				UIToggleText:  "Backed by contractual uptime SLA",
				WrapperWidth:  50,
				QuickEditable: true,
			},
			{
				Name:               "sla_uptime_target",
				Label:              "Verified SLA Uptime Target",
				Type:               admin.ACFText,
				Required:           true,
				Placeholder:        "e.g. 99.999%",
				WrapperWidth:       50,
				PublicThemeBinding: true,
				ConditionalGroups: [][]admin.ACFConditionRule{
					{{Field: "has_sla", Operator: "==", Value: "1"}},
				},
			},
			{
				Name:               "cta_link",
				Label:              "Primary Call-to-Action Link",
				Type:               admin.ACFLink,
				WrapperWidth:       50,
				PublicThemeBinding: true,
			},
			{Name: "tab_architecture", Label: "Impact Repeater & Flexible Layouts", Type: admin.ACFTab},
			{
				Name:               "impact_metrics",
				Label:              "Verified Impact Metrics",
				Type:               admin.ACFRepeater,
				LayoutMode:         "table",
				ButtonLabel:        "Add Metric Row",
				ShowInListTable:    true,
				PublicThemeBinding: true,
				SubFields: []admin.ACFFieldSpec{
					{Name: "metric_label", Label: "Metric Name", Type: admin.ACFText, Required: true},
					{Name: "delta", Label: "Measured Improvement", Type: admin.ACFText, Required: true},
				},
			},
			{
				Name:               "architecture_sections",
				Label:              "Flexible Architecture Sections",
				Type:               admin.ACFFlexibleContent,
				ButtonLabel:        "Add Section Layout",
				PublicThemeBinding: true,
				Layouts: []admin.ACFFlexibleLayout{
					{
						Name:  "executive_quote",
						Label: "Executive Testimonial",
						SubFields: []admin.ACFFieldSpec{
							{Name: "quote_text", Label: "Quote", Type: admin.ACFTextarea, Required: true},
							{Name: "speaker", Label: "Speaker & Title", Type: admin.ACFText},
						},
					},
					{
						Name:  "benchmark_callout",
						Label: "Benchmark Callout",
						SubFields: []admin.ACFFieldSpec{
							{Name: "headline", Label: "Headline", Type: admin.ACFText, Required: true},
							{Name: "summary", Label: "Technical Summary", Type: admin.ACFTextarea},
						},
					},
				},
			},
			{
				Name:                     "related_customers",
				Label:                    "Linked Enterprise Customers",
				Type:                     admin.ACFRelationship,
				TargetPostTypes:          []string{"customer"},
				BidirectionalTargetField: "featured_case_studies",
				ShowInListTable:          true,
				PublicThemeBinding:       true,
			},
		},
	}); err != nil {
		return err
	}

	return panel.RegisterFieldGroup(admin.FieldGroupSpec{
		Slug:        "global-brand-cta",
		Title:       "Global Masthead & Compliance Badges",
		Description: "Bound to the Brand & CTA Options Page.",
		Active:      true,
		Position:    "normal",
		Style:       "postbox",
		LocationGroups: [][]admin.ACFLocationRule{
			{{Param: "options_page", Operator: "==", Value: "brand-settings"}},
		},
		Fields: []admin.ACFFieldSpec{
			{Name: "announcement_banner", Label: "Top Announcement Banner", Type: admin.ACFText, WrapperWidth: 66},
			{Name: "enable_global_cta", Label: "Show Global CTA Button", Type: admin.ACFTrueFalse, UIToggleText: "Display header CTA", WrapperWidth: 33},
			{
				Name:  "global_cta_link",
				Label: "Global CTA Destination",
				Type:  admin.ACFLink,
				ConditionalGroups: [][]admin.ACFConditionRule{
					{{Field: "enable_global_cta", Operator: "==", Value: "1"}},
				},
			},
			{
				Name:        "trust_highlights",
				Label:       "Enterprise Trust & Compliance Badges",
				Type:        admin.ACFRepeater,
				ButtonLabel: "Add Trust Badge",
				SubFields: []admin.ACFFieldSpec{
					{Name: "badge", Label: "Badge Label", Type: admin.ACFText, Required: true},
					{Name: "detail", Label: "Verification Detail", Type: admin.ACFText},
				},
			},
		},
	})
}

type inProcessS3RoundTripper struct {
	mock     http.Handler
	fallback http.RoundTripper
}

func (rt *inProcessS3RoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req != nil && req.URL != nil {
		p := req.URL.Path
		if strings.HasPrefix(p, "/"+admin.TestS3Bucket+"/") || strings.HasPrefix(p, "/legal-vault/") || strings.EqualFold(req.URL.Hostname(), "s3.showcase.local") {
			rec := httptest.NewRecorder()
			rt.mock.ServeHTTP(rec, req)
			return rec.Result(), nil
		}
	}
	if rt.fallback != nil {
		return rt.fallback.RoundTrip(req)
	}
	return http.DefaultTransport.RoundTrip(req)
}

func makeShowcaseHeroPNG() []byte {
	img := image.NewRGBA(image.Rect(0, 0, 320, 180))
	for y := range 180 {
		for x := range 320 {
			img.Set(x, y, color.RGBA{
				R: uint8(29 + (x*40)/320),
				G: uint8(85 + (y*60)/180),
				B: 177,
				A: 255,
			})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func uploadShowcaseAsset(ctx context.Context, panel *admin.Panel, op *admin.Principal, filename, ctype, title, desc, folderID, profileID, vis string, data []byte) (admin.MediaItem, error) {
	grant, err := panel.InitPresignedUpload(ctx, op, admin.PresignedUploadRequest{
		Filename:         filename,
		ContentType:      ctype,
		SizeBytes:        int64(len(data)),
		FolderID:         folderID,
		StorageProfileID: profileID,
		Visibility:       vis,
	})
	if err != nil {
		return admin.MediaItem{}, err
	}
	if _, _, err := panel.AcceptPresignedUpload(grant.Token, bytes.NewReader(data)); err != nil {
		return admin.MediaItem{}, err
	}
	return panel.CompletePresignedUpload(ctx, op, grant.Token, admin.MediaUploadDetails{
		Title:       title,
		AltText:     title,
		Description: desc,
	})
}

func seedV9StorageFoldersAndDocumentLibraries(panel *admin.Panel, siteOrigin string) {
	ctx := context.Background()
	op := principalForRole("admin")

	// Update S3 profile endpoints if siteOrigin changed (e.g. ephemeral ADDR port on live server startup)
	existingProfiles := panel.ListStorageProfiles("tenant_studio")
	if len(existingProfiles) > 0 {
		for _, sp := range existingProfiles {
			if sp.Driver == admin.StorageDriverS3 && sp.Endpoint != siteOrigin {
				sp.Endpoint = siteOrigin
				if sp.ID == "sp_s3_cdn" {
					sp.CDNBaseURL = siteOrigin + "/" + admin.TestS3Bucket
				}
				_, _ = panel.SaveStorageProfile(ctx, op, sp)
			}
		}
		return
	}

	// 1. Seed Storage Profiles (Local Primary, Cloud S3 Offload + CDN, AES-256-GCM Encrypted Legal Vault)
	localProf, _ := panel.SaveStorageProfile(ctx, op, admin.StorageProfile{
		ID:            "sp_local_primary",
		Name:          "Local Primary",
		Driver:        admin.StorageDriverLocal,
		Topology:      admin.StorageTopologyLocal,
		MaxBytesQuota: 256 << 20,
		MaxFilesQuota: 5000,
		IsDefault:     true,
	})
	s3Prof, _ := panel.SaveStorageProfile(ctx, op, admin.StorageProfile{
		ID:               "sp_s3_cdn",
		Name:             "Cloud S3 Offload + CDN",
		Driver:           admin.StorageDriverS3,
		Topology:         admin.StorageTopologyTieredOffload,
		Endpoint:         siteOrigin,
		Region:           admin.TestS3Region,
		Bucket:           admin.TestS3Bucket,
		AccessKey:        admin.TestS3AccessKey,
		SecretKey:        admin.TestS3SecretKey,
		CDNBaseURL:       siteOrigin + "/" + admin.TestS3Bucket,
		CacheControl:     "public, max-age=31536000, immutable",
		HotCacheMaxBytes: 32 << 20,
		MaxBytesQuota:    1024 << 20,
		MaxFilesQuota:    20000,
	})
	vaultProf, _ := panel.SaveStorageProfile(ctx, op, admin.StorageProfile{
		ID:            "sp_encrypted_vault",
		Name:          "AES-256-GCM Encrypted Legal Vault",
		Driver:        admin.StorageDriverS3,
		Topology:      admin.StorageTopologyLocal,
		Endpoint:      siteOrigin,
		Region:        admin.TestS3Region,
		Bucket:        "legal-vault",
		AccessKey:     admin.TestS3AccessKey,
		SecretKey:     admin.TestS3SecretKey,
		Encrypted:     true,
		KeyID:         "legal-kek-2026",
		MaxBytesQuota: 512 << 20,
		MaxFilesQuota: 10000,
	})

	_, _ = panel.VerifyStorageProfile(ctx, op, localProf.ID)
	_, _ = panel.VerifyStorageProfile(ctx, op, s3Prof.ID)
	_, _ = panel.VerifyStorageProfile(ctx, op, vaultProf.ID)

	// 2. Seed Hierarchical Virtual MediaFolders + Smart Views
	fldBrand, _ := panel.SaveMediaFolder(ctx, op, admin.MediaFolder{
		ID:          "fld_brand_assets",
		Name:        "Brand Assets",
		Slug:        "brand-assets",
		Color:       "#2271b1",
		Description: "Official logos, masthead hero imagery, and responsive art direction.",
	})
	fldPress, _ := panel.SaveMediaFolder(ctx, op, admin.MediaFolder{
		ID:          "fld_press_kits",
		ParentID:    fldBrand.ID,
		Name:        "Press Kits",
		Slug:        "press-kits",
		Color:       "#135e96",
		Description: "Public press releases and downloadable media kits.",
	})
	fldLegal, _ := panel.SaveMediaFolder(ctx, op, admin.MediaFolder{
		ID:          "fld_legal_arch",
		Name:        "Legal & Architecture",
		Slug:        "legal-architecture",
		Color:       "#00a32a",
		Description: "Versioned architecture specifications and encrypted compliance dossiers.",
	})
	_, _ = panel.SaveMediaFolder(ctx, op, admin.MediaFolder{
		ID:          "fld_smart_offloaded",
		Name:        "Cloud Offloaded Media",
		Slug:        "cloud-offloaded",
		SmartFilter: "offloaded",
		Description: "Dynamic smart view of all S3/CDN offloaded media assets.",
	})
	_, _ = panel.SaveMediaFolder(ctx, op, admin.MediaFolder{
		ID:          "fld_smart_encrypted",
		Name:        "Encrypted Vault Files",
		Slug:        "encrypted-vault-files",
		SmartFilter: "encrypted",
		Description: "Dynamic smart view of AES-256-GCM envelope-encrypted files.",
	})

	// 3. Seed Storage Routing Rules
	_, _ = panel.SaveStorageRoutingRule(ctx, op, admin.StorageRoutingRule{
		ID:              "rule_legal_vault",
		Name:            "Route Legal & Private Documents to Encrypted Vault",
		Priority:        10,
		FolderID:        fldLegal.ID,
		TargetProfileID: vaultProf.ID,
		ForceEncrypted:  true,
	})
	_, _ = panel.SaveStorageRoutingRule(ctx, op, admin.StorageRoutingRule{
		ID:              "rule_press_s3",
		Name:            "Offload Press Kits & PDFs to S3 + CDN",
		Priority:        20,
		FolderID:        fldPress.ID,
		TargetProfileID: s3Prof.ID,
	})

	// 4. Seed Brand Hero PNG (with interactive focal point), Public Press Kit PDF, and Multi-Version (v1 -> v2) Architecture Spec
	heroImg, err := uploadShowcaseAsset(ctx, panel, op,
		"rawgo-brand-hero.png", "image/png",
		"RawGo Sovereign Studio Hero", "Primary brand hero graphic with focal-point art direction.",
		fldBrand.ID, localProf.ID, "public", makeShowcaseHeroPNG(),
	)
	if err == nil {
		fx, fy := 48.0, 42.0
		tags := []string{"brand", "hero", "wp-admin"}
		_, _ = panel.UpdateMediaExtendedDetails(ctx, op, heroImg.ID, admin.MediaExtendedPatch{
			FocalX: &fx,
			FocalY: &fy,
			Tags:   &tags,
		})
	}

	pressPDFBytes := []byte("%PDF-1.4\n1 0 obj << /Type /Catalog >> endobj\n% RawGo Public Press Kit & Fact Sheet (2026 Edition)\n%%EOF\n")
	pressDoc, _ := uploadShowcaseAsset(ctx, panel, op,
		"rawgo-press-kit-2026.pdf", "application/pdf",
		"RawGo 2026 Media & Press Fact Sheet", "Public company overview, zero-dependency architecture summary, and media guidelines.",
		fldPress.ID, s3Prof.ID, "public", pressPDFBytes,
	)

	archV1 := []byte("%PDF-1.4\n1 0 obj << /Type /Catalog >> endobj\n% RawGo Enterprise Architecture Specification v1.0 (Initial Baseline)\n%%EOF\n")
	archV2 := []byte("%PDF-1.4\n1 0 obj << /Type /Catalog >> endobj\n% RawGo Enterprise Architecture Specification v2.0 (Added V9 Multi-Disk S3 Offload & AES-256-GCM Envelope Encryption)\n%%EOF\n")
	archDoc, err := uploadShowcaseAsset(ctx, panel, op,
		"rawgo-architecture-spec.pdf", "application/pdf",
		"RawGo Enterprise Architecture Specification", "Multi-version technical specification with immutable v1->v2 revision history in the Encrypted Legal Vault.",
		fldLegal.ID, vaultProf.ID, "authenticated", archV1,
	)
	if err == nil {
		archTags := []string{"architecture", "security", "v9-storage"}
		_, _ = panel.UpdateMediaExtendedDetails(ctx, op, archDoc.ID, admin.MediaExtendedPatch{
			Tags: &archTags,
		})
		_, _ = panel.ReplaceMediaFile(ctx, op, archDoc.ID, "rawgo-architecture-spec.pdf", archV2, "Published v2.0 with V9 Multi-Disk S3 Offload & Document Libraries")
	}

	// 5. Seed Document Libraries (Public Press Kit + Role/Signed-Link Gated Subscriber Research Vault)
	var publicIDs []string
	if heroImg.ID != "" {
		publicIDs = append(publicIDs, heroImg.ID)
	}
	if pressDoc.ID != "" {
		publicIDs = append(publicIDs, pressDoc.ID)
	}
	_, _ = panel.SaveDocumentLibrary(ctx, op, admin.DocumentLibrary{
		ID:                "dlib_public_press_kit",
		Slug:              "public-press-kit",
		Title:             "Public Press Kit",
		Description:       "Official RawGo press briefings, brand graphics, and public fact sheets with one-click ZIP download.",
		FolderID:          fldBrand.ID,
		IncludeSubfolders: true,
		Layout:            "table",
		Visibility:        "public",
		AllowBulkZip:      true,
		ShowVersionBadge:  true,
		ShowDownloadCount: true,
		SortBy:            "title",
		MediaIDs:          publicIDs,
	})

	var researchIDs []string
	if archDoc.ID != "" {
		researchIDs = append(researchIDs, archDoc.ID)
	}
	_, _ = panel.SaveDocumentLibrary(ctx, op, admin.DocumentLibrary{
		ID:                "dlib_subscriber_vault",
		Slug:              "subscriber-research-vault",
		Title:             "Subscriber Research Vault",
		Description:       "Role-gated and expiring-signed-link protected engineering specifications and encrypted compliance dossiers.",
		FolderID:          fldLegal.ID,
		IncludeSubfolders: true,
		Layout:            "table",
		Visibility:        "roles",
		AllowedRoles:      []string{"subscriber", "contributor", "author", "editor", "administrator"},
		AllowBulkZip:      true,
		ShowVersionBadge:  true,
		ShowDownloadCount: true,
		SortBy:            "title",
		MediaIDs:          researchIDs,
	})
}

func main() {
	dir := os.Getenv("ADMIN_SHOWCASE_DATA_DIR")
	if dir == "" {
		dir = "./.admin-showcase-data"
	}
	addr := os.Getenv("ADDR")
	if addr == "" {
		addr = "127.0.0.1:8095"
	}
	mux, panel, err := BuildShowcaseMux(dir)
	if err != nil {
		log.Fatalf("BuildShowcaseMux: %v", err)
	}
	seedShowcaseData(panel, "http://"+addr)

	schedCtx, schedCancel := context.WithCancel(context.Background())
	defer schedCancel()
	_ = panel.StartScheduler(schedCtx, 15*time.Second)

	srv := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	log.Printf("Standalone RawGo Admin Showcase listening on http://%s/admin", addr)
	log.Fatal(srv.ListenAndServe())
}
