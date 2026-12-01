package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"html/template"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ericsonweah/rawgo/mvc/core"
	adminpack "github.com/ericsonweah/rawgo/mvc/packs/admin"
	"github.com/ericsonweah/rawgo/primitives/access"
	rawadmin "github.com/ericsonweah/rawgo/primitives/admin"
	"github.com/ericsonweah/rawgo/primitives/config"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/mail"
	"github.com/ericsonweah/rawgo/primitives/queue"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/search"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/session"
	"github.com/ericsonweah/rawgo/primitives/store"
)

const pressTenantID = "press_hq"

// MemberAccount stores a registered Sovereign Press reader, author, editor, or admin.
type MemberAccount struct {
	ID           string
	Email        string
	DisplayName  string
	Role         string // reader | editor | admin
	PasswordHash string
}

// SovereignPressApp composes Core MVC + mvc/packs/admin v0.4.0 + Auth/Session + RBAC + Queue + Mail
// into a turnkey multilingual publication, membership, moderated comments, and newsletter platform.
type SovereignPressApp struct {
	Core      *core.App
	AdminPack *adminpack.Pack
	Outbox    *mail.MemoryTransport
	SiteURL   string

	mu      sync.RWMutex
	members map[string]*MemberAccount // keyed by ID
	byEmail map[string]string         // lowercase email -> ID
}

// PressOptions configures a SovereignPressApp instance.
type PressOptions struct {
	DataDir string
	Secret  string
	SiteURL string
}

// NewSovereignPressApp constructs and seeds a complete SovereignPressApp without opening network sockets.
func NewSovereignPressApp(opts PressOptions) (*SovereignPressApp, error) {
	if strings.TrimSpace(opts.DataDir) == "" {
		return nil, errors.New("sovereign-press: DataDir is required")
	}
	secret := strings.TrimSpace(opts.Secret)
	if len(secret) < 16 {
		secret = "sovereign-press-default-dev-secret-2026"
	}
	siteURL := strings.TrimRight(strings.TrimSpace(opts.SiteURL), "/")
	if siteURL == "" {
		siteURL = "http://127.0.0.1:8096"
	}

	sp := &SovereignPressApp{
		Outbox:  mail.NewMemoryTransport(),
		SiteURL: siteURL,
		members: make(map[string]*MemberAccount),
		byEmail: make(map[string]string),
	}

	cfg := config.New()
	cfg.Set("APP_NAME", "Sovereign Press")
	cfg.Set("APP_ENV", "development")
	cfg.Set("APP_SECRET", secret)
	cfg.Set("DATA_DIR", opts.DataDir)
	cfg.Set("QUEUE_WORKERS", "2")

	pack := adminpack.New(adminpack.Options{
		BrandTitle:      "Sovereign Press Studio",
		Prefix:          "/admin",
		LoginURL:        "/login",
		ActiveThemeID:   "SovereignEditorial",
		ThumbnailMaxDim: 320,
		Locales: []rawadmin.LocaleSpec{
			{Code: "en", Label: "English", Direction: "ltr", IsDefault: true},
			{Code: "es", Label: "Español", Direction: "ltr"},
		},
	})
	sp.AdminPack = pack

	app, err := core.New(core.Options{
		Config:        cfg,
		ViewsFS:       embeddedViewsFS,
		ActiveThemeID: "SovereignEditorial",
		Extensions:    []core.Extension{pack},
		PrincipalResolver: func(ctx context.Context, userID string) (*security.Principal, error) {
			return sp.resolvePrincipal(ctx, userID)
		},
	})
	if err != nil {
		return nil, err
	}
	sp.Core = app

	ctx := context.Background()
	if err := sp.configureResourcesRBACAndQueue(ctx); err != nil {
		_ = app.Shutdown(ctx)
		return nil, err
	}
	if err := sp.seedInitialPublication(ctx); err != nil {
		_ = app.Shutdown(ctx)
		return nil, err
	}
	sp.registerRoutes()
	return sp, nil
}

func (sp *SovereignPressApp) Start(ctx context.Context) error {
	return sp.Core.Start(ctx)
}

func (sp *SovereignPressApp) Shutdown(ctx context.Context) error {
	return sp.Core.Shutdown(ctx)
}

func (sp *SovereignPressApp) Handler() http.Handler {
	return sp.Core.Handler()
}

func (sp *SovereignPressApp) resolvePrincipal(_ context.Context, userID string) (*security.Principal, error) {
	sp.mu.RLock()
	m, ok := sp.members[userID]
	sp.mu.RUnlock()
	if !ok || m == nil {
		return nil, nil
	}
	var perms string
	switch m.Role {
	case "admin":
		perms = "*"
	case "editor":
		perms = "cms.manage comments.moderate forms.manage media.manage"
	default:
		perms = "comments.submit"
	}
	return &security.Principal{
		ID:    m.ID,
		Roles: []string{m.Role},
		Attributes: map[string]string{
			"name":        m.DisplayName,
			"email":       m.Email,
			"tenant_id":   pressTenantID,
			"permissions": perms,
		},
	}, nil
}

func (sp *SovereignPressApp) configureResourcesRBACAndQueue(ctx context.Context) error {
	_ = sp.Core.Access.DefineRole(ctx, access.RoleDefinition{
		Name:        "admin",
		TenantID:    pressTenantID,
		Permissions: []string{"*"},
	})
	_ = sp.Core.Access.DefineRole(ctx, access.RoleDefinition{
		Name:        "editor",
		TenantID:    pressTenantID,
		Permissions: []string{"viewAny", "view", "create", "update", "cms.translate", "cms.assist", "comments.moderate"},
	})

	// 1. Moderated Reader Comments SQLite Resource with FSM workflow (pending -> approved | rejected)
	if err := sp.AdminPack.RegisterSQLResource(ctx, rawadmin.ResourceSpec{
		Slug:               "comments",
		Title:              "Reader Comments",
		SingularTitle:      "Comment",
		Description:        "Moderated reader discussions attached to published articles.",
		RequiredPermission: "comments.moderate",
		TenantScoped:       true,
		ConfirmDelete:      true,
		Fields: []rawadmin.FieldSpec{
			{Name: "post_slug", Label: "Post Slug", Type: rawadmin.FieldText, Required: true, Searchable: true, Filterable: true},
			{Name: "author_name", Label: "Author", Type: rawadmin.FieldText, Required: true, Searchable: true},
			{Name: "body", Label: "Comment", Type: rawadmin.FieldTextarea, Required: true, Searchable: true},
			{Name: "state", Label: "Moderation State", Type: rawadmin.FieldBadge, Required: true, Filterable: true, Options: []rawadmin.FieldOption{
				{Value: "pending", Label: "Pending Review", Tone: "warning"},
				{Value: "approved", Label: "Approved", Tone: "success"},
				{Value: "rejected", Label: "Rejected", Tone: "danger"},
			}, Default: "pending"},
			{Name: "created_at", Label: "Submitted At", Type: rawadmin.FieldText, Sortable: true},
		},
		SavedViews: []rawadmin.SavedViewSpec{
			{Slug: "pending_queue", Label: "Moderation Queue", Filters: map[string]string{"state": "pending"}},
			{Slug: "approved_live", Label: "Live Comments", Filters: map[string]string{"state": "approved"}},
		},
		Workflow: &rawadmin.ResourceWorkflowSpec{
			StateField: "state",
			Initial:    "pending",
			States: []rawadmin.FieldOption{
				{Value: "pending", Label: "Pending Review", Tone: "warning"},
				{Value: "approved", Label: "Approved", Tone: "success"},
				{Value: "rejected", Label: "Rejected", Tone: "danger"},
			},
			Transitions: map[string][]string{
				"pending":  {"approved", "rejected"},
				"approved": {"rejected"},
				"rejected": {"approved"},
			},
		},
	}); err != nil {
		return err
	}

	// 2. Members SQLite Resource for Back-Office directory management
	if err := sp.AdminPack.RegisterSQLResource(ctx, rawadmin.ResourceSpec{
		Slug:               "members",
		Title:              "Publication Members",
		SingularTitle:      "Member",
		Description:        "Registered readers, authors, editors, and chief administrators.",
		RequiredPermission: "members.manage",
		TenantScoped:       true,
		Fields: []rawadmin.FieldSpec{
			{Name: "email", Label: "Email", Type: rawadmin.FieldEmail, Required: true, Searchable: true, Sortable: true},
			{Name: "display_name", Label: "Display Name", Type: rawadmin.FieldText, Required: true, Searchable: true},
			{Name: "role", Label: "Role", Type: rawadmin.FieldBadge, Required: true, Filterable: true, Options: []rawadmin.FieldOption{
				{Value: "reader", Label: "Reader", Tone: "neutral"},
				{Value: "editor", Label: "Editor", Tone: "info"},
				{Value: "admin", Label: "Chief Admin", Tone: "success"},
			}},
		},
	}); err != nil {
		return err
	}

	// 3. Site Settings Group + V7 Investigative Dossiers CPT, Research Topics Taxonomy &ACF Pro Field Group
	_ = sp.AdminPack.Panel.RegisterSettingsGroup(rawadmin.SettingsGroup{
		Slug:        "press_branding",
		Title:       "Publication Masthead",
		Description: "Live branding, tagline, and storefront palette.",
		Fields: []rawadmin.FieldSpec{
			{Name: "site_title", Label: "Publication Name", Type: rawadmin.FieldText, Required: true},
			{Name: "site_tagline", Label: "Masthead Tagline", Type: rawadmin.FieldText, Required: true},
		},
	})
	pub := true
	_ = sp.AdminPack.Panel.RegisterTaxonomy(rawadmin.TaxonomySpec{
		Slug:            "topic",
		Title:           "Research Topics",
		SingularTitle:   "Topic",
		Hierarchical:    true,
		ObjectTypes:     []string{"dossier", "post"},
		Public:          &pub,
		RewriteSlug:     "topics",
		ShowAdminColumn: true,
	})
	_ = sp.AdminPack.Panel.RegisterContentType(rawadmin.ContentTypeSpec{
		Slug:            "dossier",
		Title:           "Investigative Dossiers",
		SingularTitle:   "Dossier",
		MenuLabel:       "Dossiers",
		MenuIcon:        "portfolio",
		Public:          &pub,
		HasArchive:      true,
		ArchiveSlug:     "dossiers",
		RewriteSlug:     "dossiers",
		SupportsBlocks:  true,
		SupportsExcerpt: true,
		SupportsMedia:   true,
		Taxonomies:      []string{"topic"},
	})
	_ = sp.AdminPack.Panel.RegisterOptionsPage(rawadmin.OptionsPageSpec{
		Slug:      "editorial-standards",
		PageTitle: "Editorial Standards & Colophon",
		MenuTitle: "Editorial Policy",
		Icon:      "shield",
	})
	_ = sp.AdminPack.Panel.RegisterFieldGroup(rawadmin.FieldGroupSpec{
		Slug:   "dossier-evidence",
		Title:  "Investigative Dossier Verification & Primary Sources",
		Active: true,
		LocationGroups: [][]rawadmin.ACFLocationRule{
			{{Param: "post_type", Operator: "==", Value: "dossier"}},
		},
		Fields: []rawadmin.ACFFieldSpec{
			{Name: "lead_investigator", Label: "Lead Investigator", Type: rawadmin.ACFText, Required: true, WrapperWidth: 50, ShowInListTable: true, QuickEditable: true},
			{
				Name:            "verification_tier",
				Label:           "Verification Tier",
				Type:            rawadmin.ACFSelect,
				WrapperWidth:    50,
				ShowInListTable: true,
				Filterable:      true,
				Choices: []rawadmin.FieldOption{
					{Value: "reproduced", Label: "Independently Reproduced"},
					{Value: "primary_docs", Label: "Primary Source Documents"},
				},
			},
			{
				Name:               "primary_sources",
				Label:              "Primary Evidence Artifacts",
				Type:               rawadmin.ACFRepeater,
				PublicThemeBinding: true,
				SubFields: []rawadmin.ACFFieldSpec{
					{Name: "artifact", Label: "Artifact Title", Type: rawadmin.ACFText, Required: true},
					{Name: "sha256_note", Label: "Verification Digest / Note", Type: rawadmin.ACFText},
				},
			},
		},
	})

	// 4. Register Queue Worker for asynchronous Markdown newsletter delivery via primitives/mail
	sp.Core.Queue.Register("press.newsletter.send_email", func(qCtx context.Context, job queue.Job) error {
		toAddr := strings.TrimSpace(job.Payload["to"])
		subject := strings.TrimSpace(job.Payload["subject"])
		mdBody := job.Payload["markdown"]
		locale := job.Payload["locale"]
		if locale == "" {
			locale = "en"
		}
		if toAddr == "" || subject == "" {
			return queue.PermanentError(errors.New("missing recipient or subject"))
		}
		layout := mail.DefaultMailLayout("Sovereign Press")
		layout.Locale = locale
		layout.FooterText = "Sent by Sovereign Press — 100% Zero-Dependency Go Publishing."
		msg, err := mail.ComposeMarkdownMessage(mail.Message{
			From:    "editorial@sovereignpress.example",
			To:      []string{toAddr},
			Subject: subject,
		}, mdBody, &layout)
		if err != nil {
			return queue.PermanentError(err)
		}
		_, sendErr := sp.Outbox.SendMessage(qCtx, &msg)
		return sendErr
	})

	// 5. Register reusable domain operation press.newsletter.broadcast
	sp.Core.RegisterOperation("press.newsletter.broadcast", func(opCtx context.Context, _ *core.App, input map[string]any) (any, error) {
		postID, _ := input["post_id"].(string)
		locale, _ := input["locale"].(string)
		if locale == "" {
			locale = "en"
		}
		item, _, err := sp.AdminPack.Panel.GetContent(pressTenantID, "post", postID)
		if err != nil {
			return nil, err
		}
		locItem := sp.AdminPack.Panel.ResolveContentLocalized(item, locale)
		subs := sp.AdminPack.Panel.ListFormSubmissions(pressTenantID, "newsletter", "")
		enqueued := 0
		seen := make(map[string]bool)
		md := fmt.Sprintf("# %s\n\n%s\n\n%s\n",
			locItem.Title,
			locItem.Excerpt,
			mail.RenderButton("Read Full Article", sp.SiteURL+"/posts/"+locItem.Slug+"?lang="+locale, "primary"),
		)
		for _, sub := range subs {
			if sub.Status == "spam" {
				continue
			}
			email := strings.ToLower(strings.TrimSpace(fmt.Sprint(sub.Data["email"])))
			if email == "" || email == "<nil>" || seen[email] {
				continue
			}
			seen[email] = true
			if _, qErr := sp.Core.Queue.Enqueue(opCtx, queue.Job{
				Type:     "press.newsletter.send_email",
				TenantID: pressTenantID,
				Payload: map[string]string{
					"to":       email,
					"subject":  "[Sovereign Press] " + locItem.Title,
					"markdown": md,
					"locale":   locale,
				},
			}); qErr == nil {
				enqueued++
			}
		}
		return map[string]any{
			"post_id":         item.ID,
			"locale":          locale,
			"enqueued_emails": enqueued,
		}, nil
	})

	return nil
}

func (sp *SovereignPressApp) registerAccount(ctx context.Context, sys *rawadmin.Principal, id, email, displayName, role, plainPassword string) error {
	cleanEmail := strings.ToLower(strings.TrimSpace(email))
	if cleanEmail == "" || len(plainPassword) < 8 {
		return errors.New("valid email and password (>= 8 chars) required")
	}
	sp.mu.RLock()
	_, exists := sp.byEmail[cleanEmail]
	sp.mu.RUnlock()
	if exists {
		return errors.New("email is already registered")
	}
	pwHash, err := sp.Core.Hasher.Hash(plainPassword)
	if err != nil {
		return err
	}
	if id == "" {
		id = fmt.Sprintf("mbr_%d", time.Now().UTC().UnixNano())
	}
	acct := &MemberAccount{
		ID:           id,
		Email:        cleanEmail,
		DisplayName:  displayName,
		Role:         role,
		PasswordHash: pwHash,
	}
	sp.mu.Lock()
	sp.members[id] = acct
	sp.byEmail[cleanEmail] = id
	sp.mu.Unlock()

	if role == "editor" || role == "admin" {
		_ = sp.Core.Access.AssignRole(ctx, access.RoleAssignment{
			ID:        "ra_" + id,
			TenantID:  pressTenantID,
			SubjectID: id,
			Role:      role,
		})
	}
	_, _ = sp.AdminPack.Panel.CreateRecord(ctx, sys, "members", map[string]any{
		"id":           id,
		"email":        cleanEmail,
		"display_name": displayName,
		"role":         role,
	})
	return nil
}

func (sp *SovereignPressApp) siteIdentity() (string, string) {
	vals := sp.AdminPack.Panel.GetSettingsValues(pressTenantID)["press_branding"]
	title := "Sovereign Press"
	tagline := "Independent engineering journalism, multilingual essays, and community dispatches."
	if vals != nil {
		if s := strings.TrimSpace(fmt.Sprint(vals["site_title"])); s != "" && s != "<nil>" {
			title = s
		}
		if t := strings.TrimSpace(fmt.Sprint(vals["site_tagline"])); t != "" && t != "<nil>" {
			tagline = t
		}
	}
	return title, tagline
}

func (sp *SovereignPressApp) seedInitialPublication(ctx context.Context) error {
	sys := &rawadmin.Principal{ID: "usr_chief", Name: "Elena Vance", TenantID: pressTenantID, IsSuperAdmin: true}

	// Seed accounts if not yet present
	_ = sp.registerAccount(ctx, sys, "usr_chief", "chief@sovereignpress.local", "Elena Vance (Chief Admin)", "admin", "sovereign-chief-2026")
	_ = sp.registerAccount(ctx, sys, "usr_editor", "editor@sovereignpress.local", "Mateo Rios (Managing Editor)", "editor", "sovereign-editor-2026")
	_ = sp.registerAccount(ctx, sys, "usr_reader", "reader@sovereignpress.local", "Clara Chen (Member)", "reader", "sovereign-reader-2026")

	// Seed settings & header navigation menu
	if cur := sp.AdminPack.Panel.GetSettingsValues(pressTenantID)["press_branding"]; cur == nil {
		_, _ = sp.AdminPack.Panel.UpdateSettings(ctx, sys, "press_branding", map[string]any{
			"site_title":   "Sovereign Press",
			"site_tagline": "Independent engineering journalism, multilingual essays, and community dispatches.",
		})
		_, _ = sp.AdminPack.Panel.SetActiveTheme(ctx, sys, "warm-paper")
	}
	if mn, ok := sp.AdminPack.Panel.GetMenu(pressTenantID, "primary_header"); !ok || len(mn.Items) == 0 {
		_, _ = sp.AdminPack.Panel.SaveMenu(ctx, sys, "primary_header", "Primary Masthead Navigation", []rawadmin.MenuItem{
			{ID: "m_home", Label: "Dispatches", URL: "/"},
			{ID: "m_es", Label: "Edición Español", URL: "/?lang=es"},
			{ID: "m_whitepapers", Label: "Whitepapers", URL: "/admin/dl/member-whitepapers"},
			{ID: "m_about", Label: "Manifesto", URL: "/pages/manifesto"},
			{ID: "m_rss", Label: "RSS", URL: "/feed.xml"},
			{ID: "m_admin", Label: "Editorial Studio", URL: "/admin"},
		})
	}

	if err := sp.seedPressDocumentLibrary(ctx, sys); err != nil {
		return err
	}

	// Seed Newsletter intake form
	if _, ok := sp.AdminPack.Panel.GetForm(pressTenantID, "newsletter"); !ok {
		_, _ = sp.AdminPack.Panel.SaveForm(ctx, sys, rawadmin.FormSpec{
			Slug:                    "newsletter",
			Title:                   "Newsletter Subscribers",
			Description:             "Readers subscribed to Sovereign Press Markdown dispatches.",
			HoneypotField:           "company_fax",
			MaxSubmissionsPerMinute: 30,
			SuccessMessage:          "Subscribed to Sovereign Press dispatches!",
			Fields: []rawadmin.FieldSpec{
				{Name: "email", Label: "Email Address", Type: rawadmin.FieldEmail, Required: true},
				{Name: "name", Label: "Reader Name", Type: rawadmin.FieldText},
			},
		})
		_, _ = sp.AdminPack.Panel.SubmitPublicForm(ctx, pressTenantID, "newsletter", "127.0.0.1", map[string]any{
			"email": "clara.subscriber@example.org",
			"name":  "Clara Subscriber",
		})
	}

	if existing := sp.AdminPack.Panel.ListContent(pressTenantID, "post", "", ""); len(existing) > 0 {
		if sp.AdminPack.Panel.ActiveThemeForTenant(pressTenantID).ID == "default-editorial" {
			_, _ = sp.AdminPack.Panel.ActivateThemeForTenant(ctx, sys, "sovereign-editorial")
		}
		for _, it := range existing {
			_ = sp.AdminPack.IndexContentForSearch(ctx, it)
		}
		return sp.seedPressContinuityAndStaging(ctx, sys)
	}
	_, _ = sp.AdminPack.Panel.ActivateThemeForTenant(ctx, sys, "sovereign-editorial")

	// Seed flagship multilingual articles & manifesto page
	post1, err := sp.AdminPack.Panel.SaveContent(ctx, sys, "post", "", rawadmin.ContentInput{
		ID:      "post_sovereign_web",
		Title:   "Why Zero-Dependency Publishing Matters in 2026",
		Slug:    "zero-dependency-publishing-2026",
		Excerpt: "Owning every layer from SQLite storage and BM25 search to WASI custom blocks eliminates supply-chain fragility.",
		Blocks: []rawadmin.ContentBlock{
			{ID: "b1", Type: "heading", Level: 2, Text: "Software Longevity Over Transitive Churn"},
			{ID: "b2", Type: "paragraph", Text: "Modern publishing stacks routinely pull over a thousand external packages before rendering a single paragraph. Sovereign Press compiles into one self-contained Go binary with SQLite persistence, BM25F search, multilingual translations, and privacy-first analytics."},
			{ID: "b3", Type: "quote", Text: "A publication built to endure for decades should not break when a transitive registry package disappears.", Caption: "Elena Vance, Editorial Engineering"},
			{ID: "b4", Type: "callout", Tone: "success", Text: "Includes full RSS 2.0, Atom 1.0, JSON Feed 1.1, OpenGraph/JSON-LD, and one-command static TAR.GZ export."},
			{ID: "b5", Type: "wasi_metric_card", Text: "Supply-Chain Independence Index", Attrs: map[string]string{"input": "8"}},
		},
	})
	if err != nil {
		return err
	}
	_, _ = sp.AdminPack.Panel.TransitionContent(ctx, sys, "post", post1.ID, rawadmin.StatusPublished, nil)
	_, _ = sp.AdminPack.Panel.SaveContentTranslation(ctx, sys, "post", post1.ID, "es", rawadmin.ContentInput{
		Title:   "Por Qué Importa la Publicación Sin Dependencias en 2026",
		Slug:    "publicacion-sin-dependencias-2026",
		Excerpt: "Controlar cada capa desde SQLite y búsqueda BM25 hasta bloques WASI elimina la fragilidad de la cadena de suministro.",
		Blocks: []rawadmin.ContentBlock{
			{ID: "b1_es", Type: "heading", Level: 2, Text: "Longevidad del Software Sobre la Fragilidad Externa"},
			{ID: "b2_es", Type: "paragraph", Text: "Sovereign Press se compila en un único binario Go autocontenido con persistencia SQLite, búsqueda BM25F, traducciones multilingües y analítica privada sin cookies."},
			{ID: "b3_es", Type: "quote", Text: "Una publicación diseñada para durar décadas no debe romperse por paquetes externos.", Caption: "Elena Vance, Ingeniería Editorial"},
		},
	})
	_ = sp.AdminPack.IndexContentForSearch(ctx, post1)

	post2, err := sp.AdminPack.Panel.SaveContent(ctx, sys, "post", "", rawadmin.ContentInput{
		ID:      "post_raft_newsroom",
		Title:   "Collaborative Newsrooms with Peritext CRDTs and Raft",
		Slug:    "collaborative-newsrooms-peritext-raft",
		Excerpt: "How conflict-free rich-text spans and linearizable quorum logs keep distributed editors in sync.",
		Blocks: []rawadmin.ContentBlock{
			{ID: "r1", Type: "heading", Level: 2, Text: "Concurrent Editing Without Formatting Corruption"},
			{ID: "r2", Type: "paragraph", Text: "By pairing Peritext formatting marks with cycle-safe MoveTree block ordering, two editors can refine headlines, bold key findings, and reorganize sections simultaneously."},
			{ID: "r3", Type: "code", Language: "go", Text: "panel.ApplyCollabOp(ctx, editor, \"post\", postID, op)"},
		},
	})
	if err == nil {
		_, _ = sp.AdminPack.Panel.TransitionContent(ctx, sys, "post", post2.ID, rawadmin.StatusPublished, nil)
		_, _ = sp.AdminPack.Panel.SaveContentTranslation(ctx, sys, "post", post2.ID, "es", rawadmin.ContentInput{
			Title:   "Redacciones Colaborativas con CRDTs Peritext y Raft",
			Slug:    "redacciones-colaborativas-peritext-raft",
			Excerpt: "Cómo los textos enriquecidos libres de conflictos mantienen sincronizados a los editores.",
			Blocks: []rawadmin.ContentBlock{
				{ID: "r1_es", Type: "paragraph", Text: "Peritext y MoveTree permiten edición simultánea sin corrupción de formato."},
			},
		})
		_ = sp.AdminPack.IndexContentForSearch(ctx, post2)
	}

	page, err := sp.AdminPack.Panel.SaveContent(ctx, sys, "page", "", rawadmin.ContentInput{
		ID:      "page_manifesto",
		Title:   "The Sovereign Press Manifesto",
		Slug:    "manifesto",
		Excerpt: "Fast server-rendered HTML, progressive vanilla ES2022 enhancement, and zero third-party dependencies.",
		Blocks: []rawadmin.ContentBlock{
			{ID: "p1", Type: "paragraph", Text: "Sovereign Press is the flagship turnkey publishing application built on RawGo Core MVC and mvc/packs/admin v0.4.0."},
			{ID: "p2", Type: "list", Ordered: true, Items: []string{
				"Multilingual content variants with RFC 9110 Accept-Language negotiation and hreflang SEO tags.",
				"Member authentication, RBAC roles, and workflow-moderated reader comments.",
				"Queued Markdown email newsletters and cookie-free SHA-256 privacy analytics.",
			}},
		},
	})
	if err == nil {
		_, _ = sp.AdminPack.Panel.TransitionContent(ctx, sys, "page", page.ID, rawadmin.StatusPublished, nil)
		_ = sp.AdminPack.IndexContentForSearch(ctx, page)
	}

	// Seed an Investigative Dossier CPT entry with structured ACF Repeater evidence
	topicSupply, _ := sp.AdminPack.Panel.CreateTerm(ctx, sys, "topic", "Supply-Chain Security", "supply-chain", "", "")
	if dossier, dErr := sp.AdminPack.Panel.SaveContent(ctx, sys, "dossier", "", rawadmin.ContentInput{
		ID:      "dossier_supply_chain_2026",
		Title:   "Audit of 10,000 Transitive Registry Packages",
		Slug:    "audit-transitive-registry-packages",
		Excerpt: "Empirical measurements of build reproducibility and CVE exposure in zero-dependency Go vs npm/Composer stacks.",
		Status:  rawadmin.StatusPublished,
		TermIDs: []string{topicSupply.ID},
		Fields: map[string]any{
			"lead_investigator": "Elena Vance",
			"verification_tier": "reproduced",
			"primary_sources": []map[string]any{
				{"artifact": "Deterministic Binary Reproducibility Log", "sha256_note": "1,405 Go modules verified offline"},
			},
		},
		Blocks: []rawadmin.ContentBlock{
			{ID: "d1", Type: "paragraph", Text: "Full empirical dossier backed by structured ACF Repeater primary source citations."},
		},
	}); dErr == nil {
		_ = sp.AdminPack.IndexContentForSearch(ctx, dossier)
	}

	// Seed 1 approved comment and 1 pending comment for moderation demo
	_, _ = sp.AdminPack.Panel.CreateRecord(ctx, sys, "comments", map[string]any{
		"id":          "cmt_approved_1",
		"post_slug":   post1.Slug,
		"author_name": "Clara Chen",
		"body":        "Clean typography, instant page loads, and zero tracking cookies—this is how technical publications should feel.",
		"state":       "approved",
		"created_at":  time.Now().UTC().Format(time.RFC3339),
	})
	_, _ = sp.AdminPack.Panel.CreateRecord(ctx, sys, "comments", map[string]any{
		"id":          "cmt_pending_1",
		"post_slug":   post1.Slug,
		"author_name": "Guest Engineer",
		"body":        "Excited to test the static TAR.GZ export on our air-gapped documentation portal!",
		"state":       "pending",
		"created_at":  time.Now().UTC().Format(time.RFC3339),
	})

	// Seed initial privacy analytics engagement
	sp.AdminPack.Panel.RecordAnalyticsEvent(ctx, "seed-reader-1", rawadmin.AnalyticsEventInput{
		TenantID:    pressTenantID,
		ContentID:   post1.ID,
		Path:        "/posts/" + post1.Slug,
		Title:       post1.Title,
		Event:       "complete",
		ReadSeconds: 95,
	})
	return sp.seedPressContinuityAndStaging(ctx, sys)
}

func (sp *SovereignPressApp) seedPressContinuityAndStaging(ctx context.Context, sys *rawadmin.Principal) error {
	if len(sp.AdminPack.Panel.ListBackupSnapshots(pressTenantID)) > 0 {
		return nil
	}
	snap, err := sp.AdminPack.Panel.CreateBackupSnapshot(ctx, sys, rawadmin.BackupCreateRequest{
		Label:             "Initial Edition Baseline",
		Note:              "Merkle-verified newsroom baseline snapshot with Ed25519 STH, asset SRI, and consistent SQLite hot backup.",
		Kind:              rawadmin.BackupKindManual,
		StorageProfileID:  "sp_press_research_vault",
		IncludeMediaBlobs: true,
		IncludeResources:  true,
	})
	if err != nil {
		return err
	}
	if _, err := sp.AdminPack.Panel.VerifyBackupSnapshot(ctx, sys, snap.ID); err != nil {
		return err
	}

	stgEnv, err := sp.AdminPack.Panel.CreateStagingEnvironment(ctx, sys,
		"Next Edition Editorial Desk",
		"next-edition-desk",
		"Copy-on-write newsroom staging desk for upcoming investigative dispatches and masthead updates.",
	)
	if err != nil {
		return err
	}
	if stgPanel, ok := sp.AdminPack.Panel.StagingPanel(pressTenantID, stgEnv.Slug); ok {
		_, _ = stgPanel.SaveContent(ctx, sys, "post", "", rawadmin.ContentInput{
			ID:      "post_staged_edge_edition",
			Title:   "Sub-Millisecond Newsroom Edge Caching Without Third-Party CDNs",
			Slug:    "sub-millisecond-newsroom-edge-caching",
			Excerpt: "How 32-shard surrogate keys and Web-Cache-Deception session guards protect member publications.",
			Status:  rawadmin.StatusPublished,
			Blocks: []rawadmin.ContentBlock{
				{ID: "se1", Type: "heading", Level: 2, Text: "Surgical Surrogate-Key Purges"},
				{ID: "se2", Type: "paragraph", Text: "Publishing a breaking dispatch invalidates archive:home and post:<id> while keeping unrelated manifesto and dossier pages warm in RAM."},
			},
		})
	}
	return nil
}

func (sp *SovereignPressApp) seedPressDocumentLibrary(ctx context.Context, sys *rawadmin.Principal) error {
	if _, err := sp.AdminPack.Panel.GetDocumentLibrary(pressTenantID, "member-whitepapers"); err == nil {
		return nil
	}

	vaultProf, err := sp.AdminPack.Panel.SaveStorageProfile(ctx, sys, rawadmin.StorageProfile{
		ID:            "sp_press_research_vault",
		TenantID:      pressTenantID,
		Name:          "Press Encrypted Research Vault",
		Driver:        rawadmin.StorageDriverBridge,
		Topology:      rawadmin.StorageTopologyTieredOffload,
		Encrypted:     true,
		MaxBytesQuota: 256 << 20,
		MaxFilesQuota: 5000,
	})
	if err != nil {
		return err
	}

	pressFolder, err := sp.AdminPack.Panel.SaveMediaFolder(ctx, sys, rawadmin.MediaFolder{
		ID:          "fld_press_media",
		TenantID:    pressTenantID,
		Name:        "Press Media & Briefings",
		Slug:        "press-media-briefings",
		Color:       "#9a3412",
		Description: "Editorial graphics and member research publications.",
	})
	if err != nil {
		return err
	}
	wpFolder, err := sp.AdminPack.Panel.SaveMediaFolder(ctx, sys, rawadmin.MediaFolder{
		ID:          "fld_research_whitepapers",
		TenantID:    pressTenantID,
		ParentID:    pressFolder.ID,
		Name:        "Research Whitepapers",
		Slug:        "research-whitepapers",
		Color:       "#2271b1",
		Description: "Versioned whitepapers and primary-source briefings for registered members.",
	})
	if err != nil {
		return err
	}

	// Seed masthead cover PNG (exercising PackStorageBridge + WaveletPHash + responsive Variants)
	coverImg := image.NewRGBA(image.Rect(0, 0, 800, 450))
	for y := range 450 {
		for x := range 800 {
			coverImg.Set(x, y, color.RGBA{
				R: uint8(154 - (x*40)/800),
				G: uint8(52 + (y*50)/450),
				B: 28,
				A: 255,
			})
		}
	}
	var pngBuf bytes.Buffer
	_ = png.Encode(&pngBuf, coverImg)
	coverBytes := pngBuf.Bytes()

	imgGrant, err := sp.AdminPack.Panel.InitPresignedUpload(ctx, sys, rawadmin.PresignedUploadRequest{
		Filename:         "sovereign-press-cover-2026.png",
		ContentType:      "image/png",
		SizeBytes:        int64(len(coverBytes)),
		FolderID:         pressFolder.ID,
		StorageProfileID: vaultProf.ID,
		Visibility:       "authenticated",
	})
	if err != nil {
		return err
	}
	if _, _, err := sp.AdminPack.Panel.AcceptPresignedUpload(imgGrant.Token, bytes.NewReader(coverBytes)); err != nil {
		return err
	}
	coverItem, err := sp.AdminPack.Panel.CompletePresignedUpload(ctx, sys, imgGrant.Token, rawadmin.MediaUploadDetails{
		Title:       "Sovereign Press 2026 Annual Cover",
		AltText:     "Sovereign Press 2026 Annual Research Briefing Cover",
		Description: "High-resolution editorial cover graphic.",
	})
	if err != nil {
		return err
	}

	// Seed multi-version (v1 -> v2) Research Whitepaper PDF
	wpV1 := []byte("%PDF-1.4\n1 0 obj << /Type /Catalog >> endobj\n% Sovereign Press Whitepaper v1.0: Zero-Dependency Publishing Systems\n%%EOF\n")
	wpV2 := []byte("%PDF-1.4\n1 0 obj << /Type /Catalog >> endobj\n% Sovereign Press Whitepaper v2.0: Zero-Dependency Publishing, Raft Replication & V9 Document Vaults\n%%EOF\n")
	wpGrant, err := sp.AdminPack.Panel.InitPresignedUpload(ctx, sys, rawadmin.PresignedUploadRequest{
		Filename:         "zero-dependency-whitepaper.pdf",
		ContentType:      "application/pdf",
		SizeBytes:        int64(len(wpV1)),
		FolderID:         wpFolder.ID,
		StorageProfileID: vaultProf.ID,
		Visibility:       "authenticated",
	})
	if err != nil {
		return err
	}
	if _, _, err := sp.AdminPack.Panel.AcceptPresignedUpload(wpGrant.Token, bytes.NewReader(wpV1)); err != nil {
		return err
	}
	wpItem, err := sp.AdminPack.Panel.CompletePresignedUpload(ctx, sys, wpGrant.Token, rawadmin.MediaUploadDetails{
		Title:       "Zero-Dependency Publishing Architecture Whitepaper",
		Description: "Empirical newsroom architecture whitepaper for Sovereign Press members.",
	})
	if err != nil {
		return err
	}
	if _, err := sp.AdminPack.Panel.ReplaceMediaFile(ctx, sys, wpItem.ID, "zero-dependency-whitepaper.pdf", wpV2, "Published v2.0 edition with V9 encrypted vault benchmarks"); err != nil {
		return err
	}

	_, err = sp.AdminPack.Panel.SaveDocumentLibrary(ctx, sys, rawadmin.DocumentLibrary{
		ID:                "dlib_member_whitepapers",
		TenantID:          pressTenantID,
		Slug:              "member-whitepapers",
		Title:             "Member Whitepapers & Briefings",
		Description:       "Exclusive versioned whitepapers, primary-source research briefings, and press assets for registered Sovereign Press readers and editors.",
		FolderID:          pressFolder.ID,
		IncludeSubfolders: true,
		Layout:            "table",
		Visibility:        "roles",
		AllowedRoles:      []string{"reader", "editor", "admin", "administrator"},
		AllowBulkZip:      true,
		ShowVersionBadge:  true,
		ShowDownloadCount: true,
		SortBy:            "title",
		MediaIDs:          []string{coverItem.ID, wpItem.ID},
	})
	return err
}

func (sp *SovereignPressApp) wrapPublicRouteWithEdgeCache(fn http.HandlerFunc) http.HandlerFunc {
	wrapped := sp.AdminPack.Panel.WrapPublicEdgeCache(fn)
	return func(w http.ResponseWriter, r *http.Request) {
		if sp.activeMember(r) != nil {
			w.Header().Set("X-RawGo-Edge-Cache", "BYPASS")
			fn(w, r)
			return
		}
		wrapped.ServeHTTP(w, r)
	}
}

func makePressHeroPNG() []byte {
	img := image.NewRGBA(image.Rect(0, 0, 640, 280))
	for y := range 280 {
		for x := range 640 {
			img.Set(x, y, color.RGBA{
				R: uint8(154 - (x*36)/640),
				G: uint8(52 + (y*48)/280),
				B: 28,
				A: 255,
			})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func (sp *SovereignPressApp) registerRoutes() {
	rt := sp.Core.Router
	synd := sp.AdminPack.Panel.PublicSyndicationHandler(sp.SiteURL, pressTenantID)
	heroPNG := makePressHeroPNG()

	rt.Get("/assets/press-hero.png", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		if r.Method != http.MethodHead {
			_, _ = w.Write(heroPNG)
		}
	})

	rt.Get("/assets/press.css", func(w http.ResponseWriter, r *http.Request) {
		r2 := r.WithContext(store.WithTenant(r.Context(), pressTenantID))
		sp.AdminPack.ThemeBridge.ServeStylesheetHTTP(w, r2)
	})

	rt.Get("/assets/press.js", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		_, _ = w.Write([]byte(pressClientJS))
	})

	// Public Syndication Feeds & XML Sitemap
	rt.Get("/feed.xml", synd.ServeHTTP)
	rt.Get("/atom.xml", synd.ServeHTTP)
	rt.Get("/feed.json", synd.ServeHTTP)
	rt.Get("/sitemap.xml", synd.ServeHTTP)

	rt.Get("/", sp.wrapPublicRouteWithEdgeCache(sp.handleHome))
	rt.Get("/search", sp.handleSearch)
	rt.Get("/posts/:slug", sp.wrapPublicRouteWithEdgeCache(sp.handlePostDetail))
	rt.Post("/posts/:slug/comments", sp.handleSubmitComment)
	rt.Get("/pages/:slug", sp.wrapPublicRouteWithEdgeCache(sp.handlePageDetail))
	rt.Post("/subscribe", sp.handleSubscribe)

	rt.Get("/login", sp.handleLoginPage)
	rt.Post("/login", sp.handleLoginSubmit)
	rt.Get("/register", sp.handleRegisterPage)
	rt.Post("/register", sp.handleRegisterSubmit)
	rt.Post("/logout", sp.handleLogout)

	rt.Post("/api/press/newsletter/broadcast", sp.handleNewsletterBroadcastAPI)
}

func (sp *SovereignPressApp) activeMember(r *http.Request) *MemberAccount {
	pr, ok := security.PrincipalFromContext(r.Context())
	if !ok || pr == nil {
		return nil
	}
	sp.mu.RLock()
	defer sp.mu.RUnlock()
	return sp.members[pr.ID]
}

func (sp *SovereignPressApp) findPublishedBySlug(contentType, slug, locale string) (rawadmin.ContentItem, rawadmin.ContentItem, bool) {
	want := rawadmin.Slugify(slug)
	items := sp.AdminPack.Panel.ListContent(pressTenantID, contentType, string(rawadmin.StatusPublished), "")
	for _, it := range items {
		loc := sp.AdminPack.Panel.ResolveContentLocalized(it, locale)
		if it.Slug == want || loc.Slug == want {
			return it, loc, true
		}
		for _, tr := range it.Translations {
			if tr.Slug == want {
				return it, loc, true
			}
		}
	}
	return rawadmin.ContentItem{}, rawadmin.ContentItem{}, false
}

func (sp *SovereignPressApp) handleHome(w http.ResponseWriter, r *http.Request) {
	locale := adminpack.NegotiateRequestLocale(r, sp.AdminPack.Panel)
	rawadmin.RecordEdgeSurrogateKeys(w, "archive:home", "type:post", "theme:active")
	if locale != "en" && r.URL.Query().Get("lang") == "" {
		w.Header().Set("X-RawGo-Edge-Cache-Control", "bypass")
	}
	posts := sp.AdminPack.Panel.ListContent(pressTenantID, "post", string(rawadmin.StatusPublished), "")
	subscribed := r.URL.Query().Get("subscribed") == "1"

	var b strings.Builder
	if subscribed {
		b.WriteString(`<div class="sp-banner sp-banner-ok" role="status">Thank you for subscribing to Sovereign Press dispatches!</div>`)
	}
	b.WriteString(`<section class="sp-hero">`)
	b.WriteString(`<figure class="sp-hero-figure"><img src="/assets/press-hero.png" alt="Sovereign Press Masthead" width="640" height="280"></figure>`)
	if locale == "es" {
		b.WriteString(`<p class="sp-eyebrow">Edición Multilingüe · Cero Dependencias</p>`)
	} else {
		b.WriteString(`<p class="sp-eyebrow">Sovereign Publishing · Zero Third-Party Dependencies</p>`)
	}
	_, tagline := sp.siteIdentity()
	b.WriteString(`<h1>` + html.EscapeString(tagline) + `</h1>`)
	b.WriteString(`<form class="sp-search-bar" method="get" action="/search">`)
	b.WriteString(`<input type="search" name="q" placeholder="Search articles via BM25F..." aria-label="Search articles">`)
	b.WriteString(`<button type="submit" class="sp-btn">Search</button></form></section>`)

	b.WriteString(`<section class="sp-grid">`)
	for _, rawPost := range posts {
		p := sp.AdminPack.Panel.ResolveContentLocalized(rawPost, locale)
		words, mins := rawadmin.CountContentWords(p.Blocks)
		postURL := "/posts/" + html.EscapeString(rawPost.Slug)
		if locale != "en" {
			postURL += "?lang=" + html.EscapeString(locale)
		}
		b.WriteString(`<article class="sp-card">`)
		b.WriteString(fmt.Sprintf(`<div class="sp-meta"><span>%s</span> · <span>%d words (%d min read)</span></div>`,
			rawPost.UpdatedAt.Format("Jan 02, 2006"), words, mins))
		b.WriteString(fmt.Sprintf(`<h2><a href="%s">%s</a></h2>`, postURL, html.EscapeString(p.Title)))
		b.WriteString(`<p>` + html.EscapeString(p.Excerpt) + `</p>`)
		b.WriteString(fmt.Sprintf(`<a class="sp-read-more" href="%s">Read dispatch &rarr;</a>`, postURL))
		b.WriteString(`</article>`)
	}
	b.WriteString(`</section>`)

	csrfTok := security.CSRFTokenFromContext(r.Context())
	b.WriteString(`<section class="sp-newsletter"><h2>Subscribe to Markdown Dispatches</h2>`)
	b.WriteString(`<p>Delivered directly via RawGo Queue + Markdown Mail with zero third-party trackers.</p>`)
	b.WriteString(`<form method="post" action="/subscribe" class="sp-inline-form">`)
	b.WriteString(`<input type="hidden" name="_token" value="` + html.EscapeString(csrfTok) + `">`)
	b.WriteString(`<input type="text" name="name" placeholder="Your name" aria-label="Your name">`)
	b.WriteString(`<input type="email" name="email" required placeholder="you@domain.example" aria-label="Email address">`)
	b.WriteString(`<input type="text" name="company_fax" tabindex="-1" autocomplete="off" class="sp-hp" aria-hidden="true">`)
	b.WriteString(`<button type="submit" class="sp-btn">Subscribe</button></form></section>`)

	sp.renderLayout(w, r, locale, "Home", "", b.String())
}

func (sp *SovereignPressApp) handleSearch(w http.ResponseWriter, r *http.Request) {
	locale := adminpack.NegotiateRequestLocale(r, sp.AdminPack.Panel)
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	var b strings.Builder
	b.WriteString(`<section class="sp-section"><h1>Search Dispatches</h1>`)
	b.WriteString(`<form class="sp-search-bar" method="get" action="/search">`)
	b.WriteString(`<input type="search" name="q" value="` + html.EscapeString(q) + `" aria-label="Search query">`)
	b.WriteString(`<button type="submit" class="sp-btn">Search</button></form>`)

	if q != "" && sp.AdminPack.Search != nil {
		sr, err := sp.AdminPack.Search.Search(r.Context(), search.SearchRequest{
			Query: q,
			Limit: 12,
		})
		if err == nil && sr != nil && len(sr.Hits) > 0 {
			b.WriteString(`<ul class="sp-hit-list">`)
			for _, h := range sr.Hits {
				postID := strings.TrimPrefix(h.ID, "cms:")
				if item, _, gErr := sp.AdminPack.Panel.GetContent(pressTenantID, "post", postID); gErr == nil && item.Status == rawadmin.StatusPublished {
					loc := sp.AdminPack.Panel.ResolveContentLocalized(item, locale)
					b.WriteString(fmt.Sprintf(`<li><a href="/posts/%s"><strong>%s</strong></a> <span class="sp-badge">BM25 %.2f</span><p>%s</p></li>`,
						html.EscapeString(item.Slug), html.EscapeString(loc.Title), h.Score, html.EscapeString(loc.Excerpt)))
				}
			}
			b.WriteString(`</ul>`)
		} else {
			b.WriteString(`<p class="sp-muted">No matching dispatches found for "` + html.EscapeString(q) + `".</p>`)
		}
	}
	b.WriteString(`</section>`)
	sp.renderLayout(w, r, locale, "Search", "", b.String())
}

func (sp *SovereignPressApp) handlePostDetail(w http.ResponseWriter, r *http.Request) {
	locale := adminpack.NegotiateRequestLocale(r, sp.AdminPack.Panel)
	slug := router.Param(r, "slug")
	rawPost, locPost, ok := sp.findPublishedBySlug("post", slug, locale)
	if !ok {
		http.NotFound(w, r)
		return
	}
	rawadmin.RecordEdgeSurrogateKeys(w, "post:"+rawPost.ID, "type:post", "theme:active", "resource:comments")
	if locale != "en" && r.URL.Query().Get("lang") == "" {
		w.Header().Set("X-RawGo-Edge-Cache-Control", "bypass")
	}

	// Record server-side anonymized view in zero-cookie Privacy Analytics
	visitorMat := r.RemoteAddr + "|" + r.Header.Get("User-Agent")
	sp.AdminPack.Panel.RecordAnalyticsEvent(r.Context(), visitorMat, rawadmin.AnalyticsEventInput{
		TenantID:  pressTenantID,
		ContentID: rawPost.ID,
		Path:      "/posts/" + rawPost.Slug,
		Title:     rawPost.Title,
		Event:     "view",
	})

	siteTitle, _ := sp.siteIdentity()
	seoHead := rawadmin.RenderContentSEOHeadHTML(sp.SiteURL, siteTitle, locPost) +
		sp.AdminPack.Panel.RenderHreflangLinksHTML(sp.SiteURL, rawPost)

	var b strings.Builder
	if r.URL.Query().Get("comment_submitted") == "1" {
		b.WriteString(`<div class="sp-banner sp-banner-ok" role="status">Your comment has been submitted to the editorial moderation queue.</div>`)
	}
	b.WriteString(fmt.Sprintf(`<article class="sp-article" data-press-beacon="true" data-tenant-id="%s" data-content-id="%s" data-path="/posts/%s">`,
		html.EscapeString(pressTenantID), html.EscapeString(rawPost.ID), html.EscapeString(rawPost.Slug)))
	b.WriteString(`<header class="sp-article-header">`)
	b.WriteString(`<div class="sp-locale-pills">`)
	b.WriteString(fmt.Sprintf(`<a class="sp-pill" href="/posts/%s?lang=en">EN</a> `, html.EscapeString(rawPost.Slug)))
	if len(rawPost.Translations) > 0 {
		for code := range rawPost.Translations {
			b.WriteString(fmt.Sprintf(`<a class="sp-pill" href="/posts/%s?lang=%s">%s</a> `,
				html.EscapeString(rawPost.Slug), html.EscapeString(code), html.EscapeString(strings.ToUpper(code))))
		}
	}
	b.WriteString(`</div>`)
	b.WriteString(`<h1>` + html.EscapeString(locPost.Title) + `</h1>`)
	if locPost.Excerpt != "" {
		b.WriteString(`<p class="sp-lead">` + html.EscapeString(locPost.Excerpt) + `</p>`)
	}
	b.WriteString(`</header>`)
	b.WriteString(`<div class="sp-prose">` + locPost.RenderedHTML + `</div>`)
	b.WriteString(`</article>`)

	// Approved Comments section
	qr, _ := sp.AdminPack.SQLStore.List(r.Context(), "comments", rawadmin.ListQuery{
		TenantID:  pressTenantID,
		Filters:   map[string]string{"post_slug": rawPost.Slug, "state": "approved"},
		SortField: "created_at",
		SortDesc:  false,
		Page:      1,
		PerPage:   50,
	})
	b.WriteString(`<section class="sp-comments" id="comments"><h2>Reader Discussion (` + fmt.Sprintf("%d", qr.Total) + `)</h2>`)
	for _, rec := range qr.Items {
		author, _ := rec["author_name"].(string)
		body, _ := rec["body"].(string)
		b.WriteString(`<div class="sp-comment"><strong>` + html.EscapeString(author) + `</strong>`)
		b.WriteString(`<p>` + html.EscapeString(body) + `</p></div>`)
	}

	csrfTok := security.CSRFTokenFromContext(r.Context())
	defaultAuthor := ""
	if m := sp.activeMember(r); m != nil {
		defaultAuthor = m.DisplayName
	}
	b.WriteString(`<form method="post" action="/posts/` + html.EscapeString(rawPost.Slug) + `/comments" class="sp-stack-form">`)
	b.WriteString(`<h3>Contribute a Response (Moderated)</h3>`)
	b.WriteString(`<input type="hidden" name="_token" value="` + html.EscapeString(csrfTok) + `">`)
	b.WriteString(`<label>Name <input type="text" name="author_name" required value="` + html.EscapeString(defaultAuthor) + `"></label>`)
	b.WriteString(`<label>Comment <textarea name="body" rows="3" required placeholder="Share constructive technical feedback..."></textarea></label>`)
	b.WriteString(`<button type="submit" class="sp-btn">Submit for Moderation</button></form></section>`)

	sp.renderLayout(w, r, locale, locPost.Title, seoHead, b.String(), "post", rawPost.ID)
}

func (sp *SovereignPressApp) handleSubmitComment(w http.ResponseWriter, r *http.Request) {
	slug := router.Param(r, "slug")
	rawPost, _, ok := sp.findPublishedBySlug("post", slug, "en")
	if !ok {
		http.NotFound(w, r)
		return
	}
	_ = r.ParseForm()
	author := strings.TrimSpace(r.FormValue("author_name"))
	body := strings.TrimSpace(r.FormValue("body"))
	if author == "" || body == "" {
		http.Error(w, "Author and comment body are required", http.StatusBadRequest)
		return
	}
	sys := &rawadmin.Principal{ID: "public-comment-intake", TenantID: pressTenantID, IsSuperAdmin: true}
	_, err := sp.AdminPack.Panel.CreateRecord(r.Context(), sys, "comments", map[string]any{
		"post_slug":   rawPost.Slug,
		"author_name": author,
		"body":        body,
		"state":       "pending",
		"created_at":  time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/posts/"+rawPost.Slug+"?comment_submitted=1#comments", http.StatusSeeOther)
}

func (sp *SovereignPressApp) handlePageDetail(w http.ResponseWriter, r *http.Request) {
	locale := adminpack.NegotiateRequestLocale(r, sp.AdminPack.Panel)
	slug := router.Param(r, "slug")
	rawPage, locPage, ok := sp.findPublishedBySlug("page", slug, locale)
	if !ok {
		http.NotFound(w, r)
		return
	}
	rawadmin.RecordEdgeSurrogateKeys(w, "post:"+rawPage.ID, "type:page", "theme:active")
	if locale != "en" && r.URL.Query().Get("lang") == "" {
		w.Header().Set("X-RawGo-Edge-Cache-Control", "bypass")
	}
	siteTitle, _ := sp.siteIdentity()
	seoHead := rawadmin.RenderContentSEOHeadHTML(sp.SiteURL, siteTitle, locPage)
	body := `<article class="sp-article"><h1>` + html.EscapeString(locPage.Title) + `</h1><div class="sp-prose">` + locPage.RenderedHTML + `</div></article>`
	sp.renderLayout(w, r, locale, locPage.Title, seoHead, body, "page", rawPage.ID)
}

func (sp *SovereignPressApp) handleSubscribe(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	vals := map[string]any{
		"email":       strings.TrimSpace(r.FormValue("email")),
		"name":        strings.TrimSpace(r.FormValue("name")),
		"company_fax": r.FormValue("company_fax"),
	}
	if _, err := sp.AdminPack.Panel.SubmitPublicForm(r.Context(), pressTenantID, "newsletter", r.RemoteAddr, vals); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/?subscribed=1", http.StatusSeeOther)
}

func (sp *SovereignPressApp) handleLoginPage(w http.ResponseWriter, r *http.Request) {
	siteTitle, _ := sp.siteIdentity()
	csrfTok := security.CSRFTokenFromContext(r.Context())
	errMsg := strings.TrimSpace(r.URL.Query().Get("err"))
	htmlDoc := sp.AdminPack.RenderLoginPageHTML(rawadmin.LoginViewOptions{
		BrandTitle:     siteTitle,
		SiteURL:        "/",
		AssetsPrefix:   "/admin",
		ActionURL:      "/login",
		RegisterURL:    "/register",
		ErrorMessage:   errMsg,
		CSRFToken:      csrfTok,
		CSRFTokenField: "_token",
		DemoPersonas: []rawadmin.LoginDemoPersona{
			{Label: "Elena Vance (Chief Admin)", Fields: map[string]string{"email": "chief@sovereignpress.local", "password": "sovereign-chief-2026"}},
			{Label: "Mateo Rios (Editor)", Fields: map[string]string{"email": "editor@sovereignpress.local", "password": "sovereign-editor-2026"}},
			{Label: "Clara Chen (Member)", Fields: map[string]string{"email": "reader@sovereignpress.local", "password": "sovereign-reader-2026"}},
		},
	})
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(htmlDoc))
}

func (sp *SovereignPressApp) handleLoginSubmit(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	email := strings.ToLower(strings.TrimSpace(r.FormValue("email")))
	if email == "" {
		email = strings.ToLower(strings.TrimSpace(r.FormValue("log")))
	}
	pw := r.FormValue("password")
	if pw == "" {
		pw = r.FormValue("pwd")
	}

	sp.mu.RLock()
	id := sp.byEmail[email]
	acct := sp.members[id]
	sp.mu.RUnlock()
	if acct == nil {
		http.Redirect(w, r, "/login?err=Invalid+credentials", http.StatusSeeOther)
		return
	}
	ok, err := sp.Core.Hasher.Verify(acct.PasswordHash, pw)
	if err != nil || !ok {
		http.Redirect(w, r, "/login?err=Invalid+credentials", http.StatusSeeOther)
		return
	}
	if sess := session.FromContext(r.Context()); sess != nil {
		_ = sess.Regenerate(r.Context())
		sess.SetUserID(acct.ID)
		sess.MarkAuthenticatedNow()
	}
	if acct.Role == "admin" || acct.Role == "editor" {
		http.Redirect(w, r, "/admin", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (sp *SovereignPressApp) handleRegisterPage(w http.ResponseWriter, r *http.Request) {
	csrfTok := security.CSRFTokenFromContext(r.Context())
	var b strings.Builder
	b.WriteString(`<section class="sp-auth-box"><h1>Join Sovereign Press</h1>`)
	b.WriteString(`<form method="post" action="/register" class="sp-stack-form">`)
	b.WriteString(`<input type="hidden" name="_token" value="` + html.EscapeString(csrfTok) + `">`)
	b.WriteString(`<label>Display Name <input type="text" name="display_name" required></label>`)
	b.WriteString(`<label>Email <input type="email" name="email" required></label>`)
	b.WriteString(`<label>Password (min 8 chars) <input type="password" name="password" minlength="8" required></label>`)
	b.WriteString(`<button type="submit" class="sp-btn">Create Member Account</button></form></section>`)
	sp.renderViewWithLayout(w, r, "pages/register", "en", "Register", "", b.String())
}

func (sp *SovereignPressApp) handleRegisterSubmit(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	name := strings.TrimSpace(r.FormValue("display_name"))
	email := strings.TrimSpace(r.FormValue("email"))
	pw := r.FormValue("password")
	sys := &rawadmin.Principal{ID: "self-register", TenantID: pressTenantID, IsSuperAdmin: true}
	if err := sp.registerAccount(r.Context(), sys, "", email, name, "reader", pw); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	sp.mu.RLock()
	id := sp.byEmail[strings.ToLower(email)]
	sp.mu.RUnlock()
	if sess := session.FromContext(r.Context()); sess != nil && id != "" {
		_ = sess.Regenerate(r.Context())
		sess.SetUserID(id)
		sess.MarkAuthenticatedNow()
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (sp *SovereignPressApp) handleLogout(w http.ResponseWriter, r *http.Request) {
	if sess := session.FromContext(r.Context()); sess != nil {
		_ = sess.Destroy(r.Context())
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (sp *SovereignPressApp) handleNewsletterBroadcastAPI(w http.ResponseWriter, r *http.Request) {
	m := sp.activeMember(r)
	if m == nil || !slices.Contains([]string{"admin", "editor"}, m.Role) {
		_ = rawhttp.JSON(w, http.StatusForbidden, map[string]any{"error": "editor or admin role required"})
		return
	}
	var req struct {
		PostID string `json:"post_id"`
		Locale string `json:"locale"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	res, err := sp.Core.ExecuteOperation(r.Context(), "press.newsletter.broadcast", map[string]any{
		"post_id": req.PostID,
		"locale":  req.Locale,
	})
	if err != nil {
		_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	_ = rawhttp.JSON(w, http.StatusAccepted, res)
}

type pressLayoutProps struct {
	Locale        string
	SiteTitle     string
	ExtraHeadHTML template.HTML
	AdminBarHTML  template.HTML
	MenuLinksHTML template.HTML
	AuthNavHTML   template.HTML
	MainHTML      template.HTML
	FooterText    string
}

func (sp *SovereignPressApp) renderLayout(w http.ResponseWriter, r *http.Request, locale, pageTitle, extraHead, mainHTML string, editMeta ...string) {
	sp.renderViewWithLayout(w, r, "pages/storefront", locale, pageTitle, extraHead, mainHTML, editMeta...)
}

func (sp *SovereignPressApp) renderViewWithLayout(w http.ResponseWriter, r *http.Request, viewPage, locale, pageTitle, extraHead, mainHTML string, editMeta ...string) {
	siteTitle, _ := sp.siteIdentity()
	menu, _ := sp.AdminPack.Panel.GetMenu(pressTenantID, "primary_header")
	member := sp.activeMember(r)
	csrfTok := security.CSRFTokenFromContext(r.Context())

	var editType, editID string
	if len(editMeta) >= 2 {
		editType, editID = editMeta[0], editMeta[1]
	}
	var adminBar string
	if member != nil && (member.Role == "admin" || member.Role == "editor") {
		adminBar = sp.AdminPack.RenderFrontendAdminBarHTML(rawadmin.FrontendAdminBarOptions{
			SiteTitle: siteTitle,
			Principal: &rawadmin.Principal{
				ID:           member.ID,
				Name:         member.DisplayName,
				TenantID:     pressTenantID,
				Roles:        []string{member.Role},
				IsSuperAdmin: member.Role == "admin",
			},
			EditContentType: editType,
			EditContentID:   editID,
			LogoutURL:       "/logout",
			LogoutCSRFToken: csrfTok,
			LogoutCSRFName:  "_token",
		})
	}

	var menuLinks strings.Builder
	for _, it := range menu.Items {
		menuLinks.WriteString(`<a href="` + html.EscapeString(it.URL) + `">` + html.EscapeString(it.Label) + `</a>`)
	}
	var authNav strings.Builder
	if member != nil {
		authNav.WriteString(`<span class="sp-badge">` + html.EscapeString(member.DisplayName) + `</span>`)
		authNav.WriteString(`<form method="post" action="/logout"><input type="hidden" name="_token" value="` + html.EscapeString(csrfTok) + `"><button type="submit" class="sp-btn sp-btn-outline">Sign Out</button></form>`)
	} else {
		authNav.WriteString(`<a href="/login">Sign In</a>`)
	}

	rScoped := r.WithContext(store.WithTenant(r.Context(), pressTenantID))
	if ro, ok := sp.AdminPack.ThemeBridge.ResolveRequestRenderOptions(rScoped, ""); ok {
		rScoped = rScoped.WithContext(sp.Core.Themes.WithBoundRenderOptions(rScoped, ro))
	}
	props := pressLayoutProps{
		Locale:        locale,
		SiteTitle:     siteTitle,
		ExtraHeadHTML: template.HTML(extraHead),
		AdminBarHTML:  template.HTML(adminBar),
		MenuLinksHTML: template.HTML(menuLinks.String()),
		AuthNavHTML:   template.HTML(authNav.String()),
		MainHTML:      template.HTML(mainHTML),
		FooterText:    "Powered by RawGo Core MVC + mvc/packs/admin " + rawadmin.Version + " · 100% Zero Third-Party Dependencies.",
	}
	if err := sp.AdminPack.RenderThemeView(w, rScoped, http.StatusOK, viewPage, pageTitle, props); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

const pressClientJS = `(() => {
  const art = document.querySelector('[data-press-beacon="true"]');
  if (!art) return;
  const started = Date.now();
  let sentComplete = false;
  const sendComplete = () => {
    if (sentComplete) return;
    sentComplete = true;
    const payload = JSON.stringify({
      tenant_id: art.getAttribute('data-tenant-id') || '',
      content_id: art.getAttribute('data-content-id') || '',
      path: art.getAttribute('data-path') || window.location.pathname,
      event: 'complete',
      read_seconds: Math.max(5, Math.round((Date.now() - started) / 1000))
    });
    if (navigator.sendBeacon) {
      navigator.sendBeacon('/admin/beacon', new Blob([payload], { type: 'application/json' }));
    } else {
      fetch('/admin/beacon', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: payload, keepalive: true }).catch(() => {});
    }
  };
  window.addEventListener('scroll', () => {
    const scrolled = window.scrollY + window.innerHeight;
    if (scrolled >= document.documentElement.scrollHeight - 120) {
      sendComplete();
    }
  }, { passive: true });
})();
`
