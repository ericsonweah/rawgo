package admin

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"html"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed assets/*
var embeddedAssets embed.FS

var embeddedAssetVerOnce = sync.OnceValues(func() (string, string) {
	hashOf := func(path string) string {
		raw, err := embeddedAssets.ReadFile(path)
		if err != nil {
			return "v14"
		}
		sum := sha256.Sum256(raw)
		return hex.EncodeToString(sum[:6])
	}
	return hashOf("assets/admin.css"), hashOf("assets/admin.js")
})

func adminCSSHref(prefix string) string {
	cssVer, _ := embeddedAssetVerOnce()
	return fmt.Sprintf("%s/assets/admin.css?ver=%s", html.EscapeString(prefix), cssVer)
}

func adminJSSrc(prefix string) string {
	_, jsVer := embeddedAssetVerOnce()
	return fmt.Sprintf("%s/assets/admin.js?ver=%s", html.EscapeString(prefix), jsVer)
}

type uiBreadcrumb struct {
	Label string
	URL   string
}

type uiHelpTab struct {
	ID       string
	Title    string
	BodyHTML string
}

type uiLayoutContext struct {
	BrandTitle       string
	Prefix           string
	SiteURL          string
	CurrentURL       string
	ActiveNav        string
	PageTitle        string
	Breadcrumbs      []uiBreadcrumb
	Principal        *Principal
	CSRFToken        string
	FlashMsg         string
	FlashError       string
	UndoActionURL    string
	UndoLabel        string
	EnableCMS        bool
	PendingComments  int
	Resources        []ResourceSpec
	ContentDefs      []ContentTypeSpec
	Taxonomies       []TaxonomySpec
	OptionsPages     []OptionsPageSpec
	UserPrefs        ScreenPreference
	ScreenKey        string
	ScreenColumns    []FieldOption
	ScreenWidgets    []FieldOption
	ScreenMetaBoxes  []FieldOption
	HelpTabs         []uiHelpTab
	CanEditPosts     bool
	CanEditPages     bool
	CanUploadFiles   bool
	CanManageCats    bool
	CanModerateCmts  bool
	CanThemeOpts     bool
	CanListUsers     bool
	CanCreateUsers   bool
	CanManageOpts    bool
	CanTools         bool
	CanPlugins       bool
	IsBlockEditor    bool
	EditorFullscreen bool
	SessionEpoch     int
	// V10 operator environment + edge cache indicators (#wp-admin-bar-rg-env / #wp-admin-bar-rg-cache).
	EnvSlug        string
	EnvName        string
	EnvStaging     bool
	EdgeCacheLabel string
	// V13 & V14 Native WordPress Updates, Plugins badge, dynamic menus, and admin proverb notices.
	TotalUpdatesCount  int
	PluginUpdatesCount int
	PluginMenus        []PluginMenuEntry
	PluginAdminNotices []string
	// V16 Admin Back-Office White-Labeling & Accessibility Mode
	WhiteLabel         AdminWhiteLabelConfig
	AdminThemeVersion  string
	BrandEmblemHTML    string
	MySitesToolbarHTML string
	MaintenanceBarHTML string
}

// LoginDemoPersona describes a 1-click sign-in persona button rendered below wp-login.php in showcase/demo apps.
type LoginDemoPersona struct {
	Label  string
	Fields map[string]string
}

// LoginViewOptions configures the clean-room wp-login.php sign-in screen.
type LoginViewOptions struct {
	BrandTitle        string
	SiteURL           string
	AssetsPrefix      string
	ActionURL         string
	RegisterURL       string
	Username          string
	ErrorMessage      string
	InfoMessage       string
	CSRFToken         string
	CSRFTokenField    string // Defaults to "_csrf"
	ShowDemoPersonas  bool
	DemoPersonas      []LoginDemoPersona
	BrandEmblemSVG    string // Optional white-label emblem SVG
	HideRawGoBranding bool
}

// RenderLoginPageHTML renders a standalone clean-room wp-login.php 1:1 sign-in document.
func RenderLoginPageHTML(opts LoginViewOptions) string {
	brand := strings.TrimSpace(opts.BrandTitle)
	if brand == "" {
		brand = "RawGo Admin"
	}
	siteURL := strings.TrimSpace(opts.SiteURL)
	if siteURL == "" {
		siteURL = "/"
	}
	assetsPrefix := strings.TrimRight(strings.TrimSpace(opts.AssetsPrefix), "/")
	if assetsPrefix == "" {
		assetsPrefix = "/admin"
	}
	actionURL := strings.TrimSpace(opts.ActionURL)
	if actionURL == "" {
		actionURL = "/login"
	}

	var b strings.Builder
	b.WriteString(`<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><meta name="color-scheme" content="light dark">`)
	if opts.HideRawGoBranding {
		fmt.Fprintf(&b, `<title>Log In &lsaquo; %s</title>`, html.EscapeString(brand))
	} else {
		fmt.Fprintf(&b, `<title>Log In &lsaquo; %s &mdash; RawGo</title>`, html.EscapeString(brand))
	}
	fmt.Fprintf(&b, `<link rel="stylesheet" href="%s">`, adminCSSHref(assetsPrefix))
	fmt.Fprintf(&b, `<link rel="stylesheet" href="%s/assets/admin-theme.css">`, html.EscapeString(assetsPrefix))
	b.WriteString(`</head><body class="login wp-core-ui">`)
	b.WriteString(`<div id="login">`)
	emblem := SanitizeBrandSVG(opts.BrandEmblemSVG)
	if emblem == "" {
		emblem = rawgoBrandEmblemSVG(84)
	}
	fmt.Fprintf(&b, `<h1><a href="%s" aria-label="%s">%s</a></h1>`,
		html.EscapeString(siteURL), html.EscapeString(brand), emblem)

	if strings.TrimSpace(opts.ErrorMessage) != "" {
		fmt.Fprintf(&b, `<div id="login_error" role="alert"><strong>Error:</strong> %s</div>`, html.EscapeString(opts.ErrorMessage))
	}
	if strings.TrimSpace(opts.InfoMessage) != "" {
		fmt.Fprintf(&b, `<p class="message">%s</p>`, html.EscapeString(opts.InfoMessage))
	}

	csrfField := strings.TrimSpace(opts.CSRFTokenField)
	if csrfField == "" {
		csrfField = "_csrf"
	}
	fmt.Fprintf(&b, `<form name="loginform" id="loginform" action="%s" method="post">`, html.EscapeString(actionURL))
	if opts.CSRFToken != "" {
		fmt.Fprintf(&b, `<input type="hidden" name="%s" value="%s">`, html.EscapeString(csrfField), html.EscapeString(opts.CSRFToken))
	}
	b.WriteString(`<p><label for="user_login">Username or Email Address</label>`)
	fmt.Fprintf(&b, `<input type="text" name="log" id="user_login" class="input" value="%s" size="20" autocapitalize="off" autocomplete="username" required></p>`,
		html.EscapeString(opts.Username))
	b.WriteString(`<div class="user-pass-wrap"><label for="user_pass">Password</label><div class="wp-pwd">`)
	b.WriteString(`<input type="password" name="pwd" id="user_pass" class="input password-input" value="" size="20" autocomplete="current-password" required>`)
	fmt.Fprintf(&b, `<button type="button" class="wp-hide-pw" data-rg-toggle-pw="user_pass" aria-label="Show password">%s</button>`, wpMenuSVG("eye"))
	b.WriteString(`</div></div>`)
	b.WriteString(`<p class="forgetmenot"><input name="rememberme" type="checkbox" id="rememberme" value="forever"> <label for="rememberme">Remember Me</label></p>`)
	b.WriteString(`<p class="submit"><input type="submit" name="wp-submit" id="wp-submit" class="button button-primary button-large" value="Log In"></p>`)
	b.WriteString(`</form>`)

	if strings.TrimSpace(opts.RegisterURL) != "" {
		fmt.Fprintf(&b, `<p id="nav"><a href="%s">Register</a></p>`, html.EscapeString(opts.RegisterURL))
	}
	fmt.Fprintf(&b, `<p id="backtoblog"><a href="%s">&larr; Go to %s</a></p>`,
		html.EscapeString(siteURL), html.EscapeString(brand))

	if len(opts.DemoPersonas) > 0 {
		b.WriteString(`<details class="rg-login-personas"><summary>Demo Operator Personas</summary><div class="rg-login-persona-row">`)
		for _, dp := range opts.DemoPersonas {
			fmt.Fprintf(&b, `<form method="post" action="%s">`, html.EscapeString(actionURL))
			if opts.CSRFToken != "" {
				fmt.Fprintf(&b, `<input type="hidden" name="%s" value="%s">`, html.EscapeString(csrfField), html.EscapeString(opts.CSRFToken))
			}
			keys := make([]string, 0, len(dp.Fields))
			for k := range dp.Fields {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			for _, k := range keys {
				fmt.Fprintf(&b, `<input type="hidden" name="%s" value="%s">`, html.EscapeString(k), html.EscapeString(dp.Fields[k]))
			}
			fmt.Fprintf(&b, `<button type="submit" class="button button-small">%s</button></form>`, html.EscapeString(dp.Label))
		}
		b.WriteString(`</div></details>`)
	} else if opts.ShowDemoPersonas {
		b.WriteString(`<details class="rg-login-personas"><summary>Demo Operator Personas</summary><div class="rg-login-persona-row">`)
		for _, pair := range [][2]string{
			{"admin", "Administrator"},
			{"editor", "Editor"},
			{"author", "Author"},
			{"contributor", "Contributor"},
			{"subscriber", "Subscriber"},
		} {
			fmt.Fprintf(&b, `<form method="post" action="%s"><input type="hidden" name="role" value="%s"><button type="submit" class="button button-small">%s</button></form>`,
				html.EscapeString(actionURL), pair[0], pair[1])
		}
		b.WriteString(`</div></details>`)
	}

	b.WriteString(`</div>`)
	fmt.Fprintf(&b, `<script type="module" src="%s"></script>`, adminJSSrc(assetsPrefix))
	b.WriteString(`</body></html>`)
	return b.String()
}

type wpSubItem struct {
	Label   string
	URL     string
	Current bool
	Badge   int
}

func writeWPMenuGroup(b *strings.Builder, id, iconKind, label, href string, parentActive bool, badge int, subs []wpSubItem) {
	hasSubs := len(subs) > 0
	var liCls []string
	liCls = append(liCls, "menu-top")
	if hasSubs {
		liCls = append(liCls, "wp-has-submenu")
		if parentActive {
			liCls = append(liCls, "wp-has-current-submenu", "wp-menu-open")
		} else {
			liCls = append(liCls, "wp-not-current-submenu")
		}
	} else if parentActive {
		liCls = append(liCls, "current")
	}

	aCls := "menu-top"
	if hasSubs && parentActive {
		aCls = "wp-has-submenu wp-has-current-submenu wp-menu-open menu-top"
	} else if hasSubs {
		aCls = "wp-has-submenu wp-not-current-submenu menu-top"
	}

	ariaCur := ""
	if parentActive && !hasSubs {
		ariaCur = ` aria-current="page"`
	}

	fmt.Fprintf(b, `<li id="%s" class="%s"><a href="%s" class="%s"%s><span class="wp-menu-image">%s</span><span class="wp-menu-name"><span>%s</span>`,
		html.EscapeString(id), strings.Join(liCls, " "), html.EscapeString(href), aCls, ariaCur, wpMenuSVG(iconKind), html.EscapeString(label))
	if badge > 0 {
		fmt.Fprintf(b, `<span class="awaiting-mod">%d</span>`, badge)
	}
	b.WriteString(`</span></a>`)

	if hasSubs {
		b.WriteString(`<ul class="wp-submenu wp-submenu-wrap">`)
		fmt.Fprintf(b, `<li class="wp-submenu-head" aria-hidden="true">%s</li>`, html.EscapeString(label))
		for _, sub := range subs {
			curCls := ""
			subAria := ""
			if sub.Current {
				curCls = ` class="current"`
				subAria = ` aria-current="page"`
			}
			fmt.Fprintf(b, `<li%s><a href="%s"%s><span>%s</span>`, curCls, html.EscapeString(sub.URL), subAria, html.EscapeString(sub.Label))
			if sub.Badge > 0 {
				fmt.Fprintf(b, `<span class="update-plugins">%d</span>`, sub.Badge)
			}
			b.WriteString(`</a></li>`)
		}
		b.WriteString(`</ul>`)
	}
	b.WriteString(`</li>`)
}

func buildWPMenuItems(ctx uiLayoutContext) (desktopHTML string, mobileHTML string) {
	var d, m strings.Builder
	hasCaps := ctx.CanEditPosts || ctx.CanEditPages || ctx.CanUploadFiles || ctx.CanManageOpts || ctx.CanListUsers || ctx.Principal == nil || ctx.Principal.IsSuperAdmin

	canPosts := ctx.CanEditPosts || !hasCaps
	canPages := ctx.CanEditPages || !hasCaps
	canMedia := ctx.CanUploadFiles || !hasCaps
	canCats := ctx.CanManageCats || !hasCaps
	canCmts := ctx.CanModerateCmts || !hasCaps
	canTheme := ctx.CanThemeOpts || !hasCaps
	canPlugins := ctx.CanPlugins || !hasCaps
	canUsers := ctx.CanListUsers || !hasCaps
	canTools := ctx.CanTools || !hasCaps
	canOpts := ctx.CanManageOpts || !hasCaps

	addGroup := func(id, icon, label, href string, active bool, badge int, subs []wpSubItem) {
		writeWPMenuGroup(&d, id, icon, label, href, active, badge, subs)
		aria := ""
		if active {
			aria = ` aria-current="page"`
		}
		fmt.Fprintf(&m, `<li><a href="%s"%s>%s <span>%s</span></a>`, html.EscapeString(href), aria, wpMenuSVG(icon), html.EscapeString(label))
		if len(subs) > 0 && active {
			m.WriteString(`<ul class="wp-submenu-mobile">`)
			for _, sb := range subs {
				fmt.Fprintf(&m, `<li><a href="%s">%s</a></li>`, html.EscapeString(sb.URL), html.EscapeString(sb.Label))
			}
			m.WriteString(`</ul>`)
		}
		m.WriteString(`</li>`)
	}

	// 1. Dashboard (Home + My Sites + Network Domains + Updates)
	dashActive := ctx.ActiveNav == "dashboard" || ctx.ActiveNav == "dashboard:my-sites" || ctx.ActiveNav == "network:domains" || ctx.ActiveNav == "network:search-replace" || ctx.ActiveNav == "update-core" || ctx.ActiveNav == "analytics"
	dashSubs := []wpSubItem{{Label: "Home", URL: ctx.Prefix, Current: ctx.ActiveNav == "dashboard"}}
	if ctx.EnableCMS {
		dashSubs = append(dashSubs, wpSubItem{Label: "My Sites", URL: ctx.Prefix + "/my-sites", Current: ctx.ActiveNav == "dashboard:my-sites"})
		if canOpts {
			dashSubs = append(dashSubs, wpSubItem{Label: "Network Domains", URL: ctx.Prefix + "/network-domains", Current: ctx.ActiveNav == "network:domains"})
			dashSubs = append(dashSubs, wpSubItem{Label: "Network Search & Replace", URL: ctx.Prefix + "/network-search-replace", Current: ctx.ActiveNav == "network:search-replace"})
		}
		if canOpts {
			dashSubs = append(dashSubs, wpSubItem{
				Label:   "Updates",
				URL:     ctx.Prefix + "/update-core",
				Current: ctx.ActiveNav == "update-core",
				Badge:   ctx.TotalUpdatesCount,
			})
		}
		dashSubs = append(dashSubs, wpSubItem{Label: "Privacy Analytics", URL: ctx.Prefix + "/analytics", Current: ctx.ActiveNav == "analytics"})
	}
	addGroup("menu-dashboard", "dashboard", "Dashboard", ctx.Prefix, dashActive, 0, dashSubs)

	if ctx.EnableCMS {
		d.WriteString(`<li class="wp-menu-separator" aria-hidden="true"></li>`)

		// 2. Posts
		if canPosts {
			postsActive := ctx.ActiveNav == "cms:post" || ctx.ActiveNav == "dataviews" || ctx.ActiveNav == "taxonomy:category" || ctx.ActiveNav == "taxonomy:tag"
			postSubs := []wpSubItem{
				{Label: "All Posts", URL: ctx.Prefix + "/cms/post", Current: ctx.ActiveNav == "cms:post" && !strings.HasSuffix(ctx.CurrentURL, "/new")},
				{Label: "DataViews", URL: ctx.Prefix + "/dataviews?dataset=cms:post", Current: ctx.ActiveNav == "dataviews"},
				{Label: "Add New Post", URL: ctx.Prefix + "/cms/post/new", Current: strings.Contains(ctx.CurrentURL, "/cms/post/new")},
			}
			if canCats {
				postSubs = append(postSubs,
					wpSubItem{Label: "Categories", URL: ctx.Prefix + "/taxonomies?taxonomy=category", Current: ctx.ActiveNav == "taxonomy:category"},
					wpSubItem{Label: "Tags", URL: ctx.Prefix + "/taxonomies?taxonomy=tag", Current: ctx.ActiveNav == "taxonomy:tag"},
				)
				for _, tx := range ctx.Taxonomies {
					if tx.Slug != "category" && tx.Slug != "tag" && slices.Contains(tx.ObjectTypes, "post") {
						if ctx.ActiveNav == "taxonomy:"+tx.Slug {
							postsActive = true
						}
						postSubs = append(postSubs, wpSubItem{
							Label:   tx.Title,
							URL:     ctx.Prefix + "/taxonomies?taxonomy=" + url.QueryEscape(tx.Slug),
							Current: ctx.ActiveNav == "taxonomy:"+tx.Slug,
						})
					}
				}
			}
			addGroup("menu-posts", "post", "Posts", ctx.Prefix+"/cms/post", postsActive, 0, postSubs)
		}

		// 3. Media
		if canMedia {
			mediaActive := ctx.ActiveNav == "media" || ctx.ActiveNav == "media:new" || ctx.ActiveNav == "media-folders" || ctx.ActiveNav == "document-libraries"
			libActive := ctx.ActiveNav == "media"
			newMediaActive := ctx.ActiveNav == "media:new" || (libActive && strings.Contains(ctx.CurrentURL, "upload=1"))
			addGroup("menu-media", "media", "Media", ctx.Prefix+"/media", mediaActive, 0, []wpSubItem{
				{Label: "Library", URL: ctx.Prefix + "/media", Current: libActive && !strings.Contains(ctx.CurrentURL, "upload=1")},
				{Label: "Add New Media File", URL: ctx.Prefix + "/media/new", Current: newMediaActive},
				{Label: "Folders & Smart Views", URL: ctx.Prefix + "/media-folders", Current: ctx.ActiveNav == "media-folders"},
				{Label: "Document Libraries", URL: ctx.Prefix + "/document-libraries", Current: ctx.ActiveNav == "document-libraries"},
			})
		}

		// 4. Pages
		if canPages {
			pagesActive := ctx.ActiveNav == "cms:page"
			addGroup("menu-pages", "page", "Pages", ctx.Prefix+"/cms/page", pagesActive, 0, []wpSubItem{
				{Label: "All Pages", URL: ctx.Prefix + "/cms/page", Current: pagesActive && !strings.HasSuffix(ctx.CurrentURL, "/new")},
				{Label: "Add New Page", URL: ctx.Prefix + "/cms/page/new", Current: strings.Contains(ctx.CurrentURL, "/cms/page/new")},
			})
		}

		// 5. Custom Post Types (with custom icons, attached taxonomies & CPT sub-options pages)
		for _, ct := range ctx.ContentDefs {
			if ct.Slug == "post" || ct.Slug == "page" || !boolPtrOrTrue(ct.ShowInMenu) {
				continue
			}
			if !canPosts {
				continue
			}
			sing := singularName(ct.SingularTitle, ct.Title)
			menuLbl := ct.MenuLabel
			if strings.TrimSpace(menuLbl) == "" {
				menuLbl = ct.Title
			}
			iconKind := ct.MenuIcon
			if strings.TrimSpace(iconKind) == "" {
				iconKind = "cpt"
			}
			cptActive := ctx.ActiveNav == "cms:"+ct.Slug
			cptSubs := []wpSubItem{
				{Label: "All " + ct.Title, URL: ctx.Prefix + "/cms/" + ct.Slug, Current: cptActive && !strings.HasSuffix(ctx.CurrentURL, "/new")},
				{Label: "Add New " + sing, URL: ctx.Prefix + "/cms/" + ct.Slug + "/new", Current: strings.Contains(ctx.CurrentURL, "/cms/"+ct.Slug+"/new")},
			}
			if canCats {
				for _, tx := range ctx.Taxonomies {
					if slices.Contains(tx.ObjectTypes, ct.Slug) || slices.Contains(ct.Taxonomies, tx.Slug) {
						if tx.Slug != "category" && tx.Slug != "tag" && ctx.ActiveNav == "taxonomy:"+tx.Slug {
							cptActive = true
						}
						cptSubs = append(cptSubs, wpSubItem{
							Label:   tx.Title,
							URL:     ctx.Prefix + "/taxonomies?taxonomy=" + url.QueryEscape(tx.Slug),
							Current: ctx.ActiveNav == "taxonomy:"+tx.Slug,
						})
					}
				}
			}
			if canOpts {
				for _, op := range ctx.OptionsPages {
					if op.ParentSlug == "cms:"+ct.Slug || op.ParentSlug == ct.Slug {
						if ctx.ActiveNav == "options:"+op.Slug {
							cptActive = true
						}
						cptSubs = append(cptSubs, wpSubItem{
							Label:   op.MenuTitle,
							URL:     ctx.Prefix + "/options/" + op.Slug,
							Current: ctx.ActiveNav == "options:"+op.Slug,
						})
					}
				}
			}
			addGroup("menu-posts-"+ct.Slug, iconKind, menuLbl, ctx.Prefix+"/cms/"+ct.Slug, cptActive, 0, cptSubs)
		}

		// 6. Comments
		if canCmts {
			cmtActive := ctx.ActiveNav == "comments" || ctx.ActiveNav == "comments:spam-shield" || ctx.ActiveNav == "comments:mentions"
			addGroup("menu-comments", "comments", "Comments", ctx.Prefix+"/comments", cmtActive, ctx.PendingComments, []wpSubItem{
				{Label: "All Comments", URL: ctx.Prefix + "/comments", Current: ctx.ActiveNav == "comments"},
				{Label: "Spam Shield & Rules", URL: ctx.Prefix + "/comment-spam-shield", Current: ctx.ActiveNav == "comments:spam-shield"},
				{Label: "Mentions & XML-RPC", URL: ctx.Prefix + "/discussion-mentions", Current: ctx.ActiveNav == "comments:mentions"},
			})
		}

		// 6b. Bookings, Appointments, Calendars & Events OS
		if canPosts {
			bkActive := strings.HasPrefix(ctx.ActiveNav, "booking:")
			addGroup("menu-booking", "calendar", "Bookings & Events", ctx.Prefix+"/booking", bkActive, 0, []wpSubItem{
				{Label: "Calendar Workspace", URL: ctx.Prefix + "/booking", Current: ctx.ActiveNav == "booking:calendar"},
				{Label: "Availability & Shifts", URL: ctx.Prefix + "/booking/availability", Current: ctx.ActiveNav == "booking:availability"},
				{Label: "Services & Links", URL: ctx.Prefix + "/booking/services", Current: ctx.ActiveNav == "booking:services"},
				{Label: "Events & Seating", URL: ctx.Prefix + "/booking/events", Current: ctx.ActiveNav == "booking:events"},
				{Label: "QR Check-In Desk", URL: ctx.Prefix + "/booking/checkin", Current: ctx.ActiveNav == "booking:checkin"},
				{Label: "Analytics", URL: ctx.Prefix + "/booking/analytics", Current: ctx.ActiveNav == "booking:analytics"},
			})
		}
	}

	d.WriteString(`<li class="wp-menu-separator" aria-hidden="true"></li>`)

	// 7. Appearance
	if ctx.EnableCMS && canTheme {
		appActive := ctx.ActiveNav == "themes" || ctx.ActiveNav == "site-editor" || ctx.ActiveNav == "global-styles" || ctx.ActiveNav == "customize" || ctx.ActiveNav == "appearance:starter-content" ||
			ctx.ActiveNav == "widgets" || ctx.ActiveNav == "menus" || ctx.ActiveNav == "navigation" || ctx.ActiveNav == "patterns" || ctx.ActiveNav == "patterns:directory" || ctx.ActiveNav == "appearance:pattern-overrides" || ctx.ActiveNav == "appearance:block-registry" || ctx.ActiveNav == "appearance:block-hooks" || ctx.ActiveNav == "synced-blocks" || ctx.ActiveNav == "fonts" ||
			ctx.ActiveNav == "theme-editor" || ctx.ActiveNav == "white-label" || strings.HasPrefix(ctx.ActiveNav, "appearance:plugin:")
		appSubs := []wpSubItem{
			{Label: "Themes", URL: ctx.Prefix + "/themes", Current: ctx.ActiveNav == "themes"},
			{Label: "Editor", URL: ctx.Prefix + "/site-editor", Current: ctx.ActiveNav == "site-editor"},
			{Label: "Global Styles", URL: ctx.Prefix + "/global-styles", Current: ctx.ActiveNav == "global-styles"},
			{Label: "Customize", URL: ctx.Prefix + "/customize", Current: ctx.ActiveNav == "customize"},
			{Label: "Starter Content", URL: ctx.Prefix + "/starter-content", Current: ctx.ActiveNav == "appearance:starter-content"},
			{Label: "Widgets", URL: ctx.Prefix + "/widgets", Current: ctx.ActiveNav == "widgets"},
			{Label: "Menus", URL: ctx.Prefix + "/menus", Current: ctx.ActiveNav == "menus"},
			{Label: "Navigation", URL: ctx.Prefix + "/navigation", Current: ctx.ActiveNav == "navigation"},
			{Label: "Patterns", URL: ctx.Prefix + "/patterns", Current: ctx.ActiveNav == "patterns"},
			{Label: "Pattern Directory", URL: ctx.Prefix + "/pattern-directory", Current: ctx.ActiveNav == "patterns:directory"},
			{Label: "Pattern Overrides", URL: ctx.Prefix + "/pattern-overrides", Current: ctx.ActiveNav == "appearance:pattern-overrides"},
			{Label: "Block Registry", URL: ctx.Prefix + "/block-registry", Current: ctx.ActiveNav == "appearance:block-registry"},
			{Label: "Block Hooks", URL: ctx.Prefix + "/block-hooks", Current: ctx.ActiveNav == "appearance:block-hooks"},
			{Label: "Synced Blocks", URL: ctx.Prefix + "/synced-blocks", Current: ctx.ActiveNav == "synced-blocks"},
			{Label: "Fonts", URL: ctx.Prefix + "/fonts", Current: ctx.ActiveNav == "fonts"},
		}
		if canOpts {
			appSubs = append(appSubs,
				wpSubItem{Label: "Theme File Editor", URL: ctx.Prefix + "/theme-editor", Current: ctx.ActiveNav == "theme-editor"},
				wpSubItem{Label: "Admin Branding", URL: ctx.Prefix + "/white-label", Current: ctx.ActiveNav == "white-label"},
			)
		}
		for _, pm := range ctx.PluginMenus {
			if pm.ParentSlug == "appearance" {
				cur := ctx.ActiveNav == "appearance:plugin:"+pm.PluginSlug
				if cur {
					appActive = true
				}
				appSubs = append(appSubs, wpSubItem{Label: pm.Title, URL: pm.URL, Current: cur})
			}
		}
		addGroup("menu-appearance", "appearance", "Appearance", ctx.Prefix+"/themes", appActive, 0, appSubs)
	}

	// 8. Plugins (Native WordPress position: directly below Appearance and above Users)
	if canPlugins {
		plgActive := ctx.ActiveNav == "plugins" || ctx.ActiveNav == "plugins:install" || ctx.ActiveNav == "plugin-editor" || ctx.ActiveNav == "plugin-dependencies"
		plgSubs := []wpSubItem{
			{Label: "Installed Plugins", URL: ctx.Prefix + "/plugins", Current: ctx.ActiveNav == "plugins"},
			{Label: "Add New Plugin", URL: ctx.Prefix + "/plugins/install", Current: ctx.ActiveNav == "plugins:install"},
			{Label: "Plugin Dependencies", URL: ctx.Prefix + "/plugin-dependencies", Current: ctx.ActiveNav == "plugin-dependencies"},
		}
		if canOpts {
			plgSubs = append(plgSubs, wpSubItem{Label: "Plugin File Editor", URL: ctx.Prefix + "/plugin-editor", Current: ctx.ActiveNav == "plugin-editor"})
		}
		addGroup("menu-plugins", "plugins", "Plugins", ctx.Prefix+"/plugins", plgActive, ctx.PluginUpdatesCount, plgSubs)
	}

	// 8. Users / Profile
	if canUsers {
		uActive := ctx.ActiveNav == "users" || ctx.ActiveNav == "profile" || ctx.ActiveNav == "roles"
		uSubs := []wpSubItem{
			{Label: "All Users", URL: ctx.Prefix + "/users", Current: ctx.ActiveNav == "users" && !strings.HasSuffix(ctx.CurrentURL, "/new")},
		}
		if ctx.CanCreateUsers || !hasCaps {
			uSubs = append(uSubs, wpSubItem{Label: "Add New User", URL: ctx.Prefix + "/users/new", Current: strings.Contains(ctx.CurrentURL, "/users/new")})
		}
		uSubs = append(uSubs,
			wpSubItem{Label: "Profile", URL: ctx.Prefix + "/profile", Current: ctx.ActiveNav == "profile"},
			wpSubItem{Label: "Roles", URL: ctx.Prefix + "/roles", Current: ctx.ActiveNav == "roles"},
		)
		addGroup("menu-users", "users", "Users", ctx.Prefix+"/users", uActive, 0, uSubs)
	} else {
		addGroup("menu-users", "users", "Profile", ctx.Prefix+"/profile", ctx.ActiveNav == "profile", 0, nil)
	}

	// 9. Tools
	if canTools {
		tActive := strings.HasPrefix(ctx.ActiveNav, "tools") || ctx.ActiveNav == "revisions-studio" || ctx.ActiveNav == "audit" || ctx.ActiveNav == "forms" || ctx.ActiveNav == "webhooks" || ctx.ActiveNav == "delivery"
		tSubs := []wpSubItem{
			{Label: "Available Tools", URL: ctx.Prefix + "/tools", Current: ctx.ActiveNav == "tools"},
			{Label: "Import", URL: ctx.Prefix + "/tools/import", Current: ctx.ActiveNav == "tools:import"},
			{Label: "Export", URL: ctx.Prefix + "/tools/export", Current: ctx.ActiveNav == "tools:export"},
			{Label: "Site Health", URL: ctx.Prefix + "/tools/site-health", Current: ctx.ActiveNav == "tools:site-health"},
			{Label: "Site Health Async", URL: ctx.Prefix + "/site-health-diagnostics", Current: ctx.ActiveNav == "tools:site-health-diagnostics"},
			{Label: "Cron Events", URL: ctx.Prefix + "/tools/cron", Current: ctx.ActiveNav == "tools:cron"},
			{Label: "Maintenance & Recovery", URL: ctx.Prefix + "/tools/maintenance", Current: ctx.ActiveNav == "tools:maintenance"},
			{Label: "Search & Replace", URL: ctx.Prefix + "/tools/search-replace", Current: ctx.ActiveNav == "tools:search-replace"},
			{Label: "Regenerate Thumbnails", URL: ctx.Prefix + "/tools/regenerate-thumbnails", Current: ctx.ActiveNav == "tools:regenerate-thumbnails"},
			{Label: "Revisions Studio", URL: ctx.Prefix + "/revisions-studio", Current: ctx.ActiveNav == "revisions-studio"},
			{Label: "Redirects & 404 Monitor", URL: ctx.Prefix + "/redirects", Current: ctx.ActiveNav == "tools:redirects"},
			{Label: "Object Cache & Transients", URL: ctx.Prefix + "/object-cache", Current: ctx.ActiveNav == "tools:object-cache"},
			{Label: "REST Rate Limits", URL: ctx.Prefix + "/rest-rate-limits", Current: ctx.ActiveNav == "tools:rest-rate-limits"},
			{Label: "Abilities", URL: ctx.Prefix + "/abilities", Current: ctx.ActiveNav == "tools:abilities"},
		}
		if canOpts && ctx.EnableCMS {
			tSubs = append(tSubs,
				wpSubItem{Label: "Export Personal Data", URL: ctx.Prefix + "/tools/export-personal-data", Current: ctx.ActiveNav == "tools:export-personal-data"},
				wpSubItem{Label: "Erase Personal Data", URL: ctx.Prefix + "/tools/erase-personal-data", Current: ctx.ActiveNav == "tools:erase-personal-data"},
			)
		}
		tSubs = append(tSubs, wpSubItem{Label: "Audit Trail", URL: ctx.Prefix + "/audit", Current: ctx.ActiveNav == "audit"})
		if canOpts && ctx.EnableCMS {
			tSubs = append(tSubs,
				wpSubItem{Label: "Backups & Continuity", URL: ctx.Prefix + "/tools-backups", Current: ctx.ActiveNav == "tools:backups"},
				wpSubItem{Label: "Staging & Cloning", URL: ctx.Prefix + "/tools-staging", Current: ctx.ActiveNav == "tools:staging"},
			)
		}
		if canOpts {
			if ctx.EnableCMS {
				tSubs = append(tSubs,
					wpSubItem{Label: "Forms", URL: ctx.Prefix + "/forms", Current: ctx.ActiveNav == "forms"},
					wpSubItem{Label: "Headless & Export", URL: ctx.Prefix + "/delivery-console", Current: ctx.ActiveNav == "delivery"},
				)
			}
			tSubs = append(tSubs, wpSubItem{Label: "Webhooks", URL: ctx.Prefix + "/webhooks", Current: ctx.ActiveNav == "webhooks"})
		}
		for _, pm := range ctx.PluginMenus {
			if pm.ParentSlug == "tools" {
				cur := ctx.ActiveNav == "tools:plugin:"+pm.PluginSlug
				if cur {
					tActive = true
				}
				tSubs = append(tSubs, wpSubItem{Label: pm.Title, URL: pm.URL, Current: cur})
			}
		}
		addGroup("menu-tools", "tools", "Tools", ctx.Prefix+"/tools", tActive, 0, tSubs)
	}

	// 10. Settings + sub-menu Options Pages + Active Plugin Settings Pages + Top-Level Custom Fields (ACF/CPT Studio)
	if canOpts {
		sActive := strings.HasPrefix(ctx.ActiveNav, "settings")
		sSubs := []wpSubItem{
			{Label: "General", URL: ctx.Prefix + "/settings?group=general", Current: ctx.ActiveNav == "settings:general" || ctx.ActiveNav == "settings"},
			{Label: "Writing", URL: ctx.Prefix + "/settings?group=writing", Current: ctx.ActiveNav == "settings:writing"},
			{Label: "Reading", URL: ctx.Prefix + "/settings?group=reading", Current: ctx.ActiveNav == "settings:reading"},
			{Label: "Discussion", URL: ctx.Prefix + "/settings?group=discussion", Current: ctx.ActiveNav == "settings:discussion"},
			{Label: "Media", URL: ctx.Prefix + "/settings?group=media", Current: ctx.ActiveNav == "settings:media"},
			{Label: "Permalinks", URL: ctx.Prefix + "/settings?group=permalinks", Current: ctx.ActiveNav == "settings:permalinks"},
		}
		if ctx.EnableCMS {
			sSubs = append(sSubs,
				wpSubItem{Label: "Privacy", URL: ctx.Prefix + "/privacy", Current: ctx.ActiveNav == "settings:privacy"},
				wpSubItem{Label: "Storage & CDN", URL: ctx.Prefix + "/settings-storage", Current: ctx.ActiveNav == "settings:storage"},
				wpSubItem{Label: "Performance & Edge Cache", URL: ctx.Prefix + "/settings-performance", Current: ctx.ActiveNav == "settings:performance"},
				wpSubItem{Label: "Speculative Loading", URL: ctx.Prefix + "/speculative-loading", Current: ctx.ActiveNav == "settings:speculative-loading"},
				wpSubItem{Label: "Password & Token Security", URL: ctx.Prefix + "/password-security", Current: ctx.ActiveNav == "settings:password-security"},
			)
		}
		for _, op := range ctx.OptionsPages {
			if op.ParentSlug == "settings" {
				if ctx.ActiveNav == "options:"+op.Slug {
					sActive = true
				}
				sSubs = append(sSubs, wpSubItem{
					Label:   op.MenuTitle,
					URL:     ctx.Prefix + "/options/" + op.Slug,
					Current: ctx.ActiveNav == "options:"+op.Slug,
				})
			}
		}
		for _, pm := range ctx.PluginMenus {
			if pm.ParentSlug == "settings" {
				cur := ctx.ActiveNav == "settings:plugin:"+pm.PluginSlug
				if cur {
					sActive = true
				}
				sSubs = append(sSubs, wpSubItem{Label: pm.Title, URL: pm.URL, Current: cur})
			}
		}
		addGroup("menu-settings", "settings", "Settings", ctx.Prefix+"/settings?group=general", sActive, 0, sSubs)

		for _, pm := range ctx.PluginMenus {
			if pm.ParentSlug == "" {
				pCur := ctx.ActiveNav == "plugin:"+pm.PluginSlug
				addGroup("menu-plugin-"+pm.PluginSlug, pm.Icon, pm.Title, pm.URL, pCur, 0, nil)
			}
		}

		if ctx.EnableCMS {
			for _, op := range ctx.OptionsPages {
				if op.ParentSlug == "" {
					opActive := ctx.ActiveNav == "options:"+op.Slug
					addGroup("menu-options-"+op.Slug, op.Icon, op.MenuTitle, ctx.Prefix+"/options/"+op.Slug, opActive, 0, nil)
				}
			}

			acfActive := strings.HasPrefix(ctx.ActiveNav, "acf:")
			addGroup("menu-acf", "acf", "Custom Fields", ctx.Prefix+"/acf/field-groups", acfActive, 0, []wpSubItem{
				{Label: "Field Groups", URL: ctx.Prefix + "/acf/field-groups", Current: ctx.ActiveNav == "acf:field-groups"},
				{Label: "Add New", URL: ctx.Prefix + "/acf/field-groups/new", Current: ctx.ActiveNav == "acf:field-groups:new"},
				{Label: "Post Types", URL: ctx.Prefix + "/acf/post-types", Current: ctx.ActiveNav == "acf:post-types"},
				{Label: "Taxonomies", URL: ctx.Prefix + "/acf/taxonomies", Current: ctx.ActiveNav == "acf:taxonomies"},
				{Label: "Options Pages", URL: ctx.Prefix + "/acf/options-pages", Current: ctx.ActiveNav == "acf:options-pages"},
				{Label: "Post Meta Registry", URL: ctx.Prefix + "/post-meta-registry", Current: ctx.ActiveNav == "acf:post-meta-registry"},
				{Label: "Front-End Forms", URL: ctx.Prefix + "/acf/forms", Current: ctx.ActiveNav == "acf:forms"},
				{Label: "Schema Graph", URL: ctx.Prefix + "/acf/schema-graph", Current: ctx.ActiveNav == "acf:schema-graph"},
				{Label: "Tools & Migrations", URL: ctx.Prefix + "/acf/tools", Current: ctx.ActiveNav == "acf:tools"},
			})
		}
	}

	// 11. Registered Nova-style Back-Office Resources
	if len(ctx.Resources) > 0 {
		d.WriteString(`<li class="wp-menu-separator" aria-hidden="true"></li>`)
		for _, sp := range ctx.Resources {
			rActive := ctx.ActiveNav == "resource:"+sp.Slug
			sing := singularName(sp.SingularTitle, sp.Title)
			rSubs := []wpSubItem{
				{Label: "All " + sp.Title, URL: ctx.Prefix + "/resources/" + sp.Slug, Current: rActive && !strings.HasSuffix(ctx.CurrentURL, "/new")},
			}
			if !sp.DisableCreate {
				rSubs = append(rSubs, wpSubItem{Label: "Add New " + sing, URL: ctx.Prefix + "/resources/" + sp.Slug + "/new", Current: strings.Contains(ctx.CurrentURL, "/resources/"+sp.Slug+"/new")})
			}
			addGroup("menu-resource-"+sp.Slug, "resource", sp.Title, ctx.Prefix+"/resources/"+sp.Slug, rActive, 0, rSubs)
		}
	}

	// 12. Collapse menu button
	expandedStr := "true"
	if ctx.UserPrefs.SidebarFolded {
		expandedStr = "false"
	}
	fmt.Fprintf(&d, `<li id="collapse-menu" class="hide-if-no-js"><button type="button" id="collapse-button" data-rg-toggle-sidebar="true" aria-label="Collapse Main menu" aria-expanded="%s"><span class="collapse-button-icon">%s</span><span class="collapse-button-label">Collapse menu</span></button></li>`,
		expandedStr, wpMenuSVG("collapse"))

	return d.String(), m.String()
}

func renderNoticesHTML(ctx uiLayoutContext) string {
	var b strings.Builder
	for _, proverb := range ctx.PluginAdminNotices {
		fmt.Fprintf(&b, `<p class="rg-hello-rawgo-proverb" role="note">%s</p>`, html.EscapeString(proverb))
	}
	if ctx.FlashMsg != "" {
		b.WriteString(`<div class="notice notice-success is-dismissible" role="status"><p>`)
		b.WriteString(html.EscapeString(ctx.FlashMsg))
		if ctx.UndoActionURL != "" {
			lbl := ctx.UndoLabel
			if lbl == "" {
				lbl = "Undo"
			}
			fmt.Fprintf(&b, ` <form method="post" action="%s" class="inline-form"><input type="hidden" name="_csrf" value="%s"><button type="submit" class="button-link">%s</button></form>`,
				html.EscapeString(ctx.UndoActionURL), html.EscapeString(ctx.CSRFToken), html.EscapeString(lbl))
		}
		b.WriteString(`</p><button type="button" class="notice-dismiss" data-rg-dismiss-notice="true" aria-label="Dismiss this notice">&times;</button></div>`)
	}
	if ctx.FlashError != "" {
		fmt.Fprintf(&b, `<div class="notice notice-error is-dismissible" role="alert"><p>%s</p><button type="button" class="notice-dismiss" data-rg-dismiss-notice="true" aria-label="Dismiss this notice">&times;</button></div>`,
			html.EscapeString(ctx.FlashError))
	}
	return b.String()
}

func renderScreenMetaHTML(ctx uiLayoutContext) string {
	hasScreenOpts := ctx.ScreenKey != "" && (len(ctx.ScreenColumns) > 0 || len(ctx.ScreenWidgets) > 0 || len(ctx.ScreenMetaBoxes) > 0 || ctx.ScreenKey != "dashboard")
	hasHelp := len(ctx.HelpTabs) > 0
	if !hasScreenOpts && !hasHelp {
		// Provide lightweight contextual Help tab by default matching WordPress screens
		ctx.HelpTabs = []uiHelpTab{{
			ID:       "default-help",
			Title:    "Overview",
			BodyHTML: "<p>This screen provides administration controls for " + html.EscapeString(ctx.PageTitle) + ".</p>",
		}}
		hasHelp = true
	}

	var b strings.Builder
	b.WriteString(`<div id="screen-meta" class="metabox-prefs" hidden>`)
	if hasScreenOpts {
		viewPref := ScreenViewPref{PerPage: 20}
		if ctx.UserPrefs.Screens != nil {
			if sv, ok := ctx.UserPrefs.Screens[ctx.ScreenKey]; ok {
				if sv.PerPage > 0 {
					viewPref.PerPage = sv.PerPage
				}
				viewPref.HiddenColumns = sv.HiddenColumns
				viewPref.HiddenWidgets = sv.HiddenWidgets
				viewPref.HiddenMetaBoxes = sv.HiddenMetaBoxes
			}
		}
		b.WriteString(`<div id="screen-options-wrap" class="rg-screen-meta-panel" hidden>`)
		fmt.Fprintf(&b, `<form method="post" action="%s/preferences">`, html.EscapeString(ctx.Prefix))
		fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s"><input type="hidden" name="screen_key" value="%s"><input type="hidden" name="return_to" value="%s">`,
			html.EscapeString(ctx.CSRFToken), html.EscapeString(ctx.ScreenKey), html.EscapeString(ctx.CurrentURL))
		if len(ctx.ScreenColumns) > 0 {
			b.WriteString(`<h5>Columns</h5><div class="metabox-prefs">`)
			for _, col := range ctx.ScreenColumns {
				chk := " checked"
				if slices.Contains(viewPref.HiddenColumns, col.Value) {
					chk = ""
				}
				fmt.Fprintf(&b, `<input type="hidden" name="all_columns" value="%s"><label><input type="checkbox" name="visible_columns" value="%s"%s> %s</label>`,
					html.EscapeString(col.Value), html.EscapeString(col.Value), chk, html.EscapeString(col.Label))
			}
			b.WriteString(`</div>`)
		}
		if len(ctx.ScreenWidgets) > 0 {
			b.WriteString(`<h5>Screen elements</h5><div class="metabox-prefs">`)
			for _, wd := range ctx.ScreenWidgets {
				chk := " checked"
				if slices.Contains(viewPref.HiddenWidgets, wd.Value) {
					chk = ""
				}
				fmt.Fprintf(&b, `<input type="hidden" name="all_widgets" value="%s"><label><input type="checkbox" name="visible_widgets" value="%s"%s> %s</label>`,
					html.EscapeString(wd.Value), html.EscapeString(wd.Value), chk, html.EscapeString(wd.Label))
			}
			b.WriteString(`</div>`)
		}
		if len(ctx.ScreenMetaBoxes) > 0 {
			b.WriteString(`<h5>Meta Boxes</h5><div class="metabox-prefs">`)
			for _, mb := range ctx.ScreenMetaBoxes {
				chk := " checked"
				if slices.Contains(viewPref.HiddenMetaBoxes, mb.Value) {
					chk = ""
				}
				fmt.Fprintf(&b, `<input type="hidden" name="all_metaboxes" value="%s"><label><input type="checkbox" name="visible_metaboxes" value="%s"%s> %s</label>`,
					html.EscapeString(mb.Value), html.EscapeString(mb.Value), chk, html.EscapeString(mb.Label))
			}
			b.WriteString(`</div>`)
		}
		if ctx.ScreenKey != "dashboard" && len(ctx.ScreenMetaBoxes) == 0 {
			b.WriteString(`<h5>Pagination</h5><div class="metabox-prefs">`)
			fmt.Fprintf(&b, `<label for="rg-screen-per-page">Number of items per page:</label> <input type="number" class="small-text" id="rg-screen-per-page" name="per_page" min="1" max="200" value="%d">`,
				viewPref.PerPage)
			b.WriteString(`</div>`)
		}
		b.WriteString(`<p class="submit"><button type="submit" class="button button-primary">Apply</button></p></form></div>`)
	}
	if hasHelp {
		b.WriteString(`<div id="contextual-help-wrap" class="rg-screen-meta-panel" hidden>`)
		for _, ht := range ctx.HelpTabs {
			fmt.Fprintf(&b, `<h5>%s</h5><div>%s</div>`, html.EscapeString(ht.Title), ht.BodyHTML)
		}
		b.WriteString(`</div>`)
	}
	b.WriteString(`</div>`)

	b.WriteString(`<div id="screen-meta-links">`)
	if hasHelp {
		b.WriteString(`<div id="contextual-help-link-wrap" class="hide-if-no-js screen-meta-toggle"><button type="button" id="contextual-help-link" class="button show-settings" data-rg-screen-tab="contextual-help-wrap" aria-controls="contextual-help-wrap" aria-expanded="false">Help</button></div>`)
	}
	if hasScreenOpts {
		b.WriteString(`<div id="screen-options-link-wrap" class="hide-if-no-js screen-meta-toggle"><button type="button" id="show-settings-link" class="button show-settings" data-rg-screen-tab="screen-options-wrap" aria-controls="screen-options-wrap" aria-expanded="false">Screen Options</button></div>`)
	}
	b.WriteString(`</div>`)
	return b.String()
}

func renderShellHTML(ctx uiLayoutContext, bodyHTML string) string {
	sdspaLayout := "wp-admin"
	bodyClasses := "rg-admin-body wp-admin wp-core-ui"
	if ctx.IsBlockEditor && ctx.EditorFullscreen {
		sdspaLayout = "wp-fullscreen-editor"
		bodyClasses += " is-fullscreen-mode"
	}
	adminMode := ctx.UserPrefs.AdminThemeMode
	if adminMode == "" {
		adminMode = ctx.WhiteLabel.DefaultThemeMode
	}
	adminMode = normalizeAdminThemeMode(adminMode)
	colorSchemeMeta := "light"
	switch adminMode {
	case "dark":
		colorSchemeMeta = "dark"
	case "system":
		colorSchemeMeta = "light dark"
	}
	density := "comfortable"
	if ctx.UserPrefs.ListDensity == "compact" {
		density = "compact"
	}

	var b strings.Builder
	fmt.Fprintf(&b, `<!DOCTYPE html><html lang="en" class="wp-toolbar" data-sdspa="true" data-sdspa-layout="%s" data-rg-admin-mode="%s"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">`,
		html.EscapeString(sdspaLayout), html.EscapeString(adminMode))
	fmt.Fprintf(&b, `<meta name="color-scheme" content="%s">`, html.EscapeString(colorSchemeMeta))
	if ctx.WhiteLabel.HideRawGoBranding {
		fmt.Fprintf(&b, `<title>%s &lsaquo; %s</title>`, html.EscapeString(ctx.PageTitle), html.EscapeString(ctx.BrandTitle))
	} else {
		fmt.Fprintf(&b, `<title>%s &lsaquo; %s &mdash; RawGo</title>`, html.EscapeString(ctx.PageTitle), html.EscapeString(ctx.BrandTitle))
	}
	fmt.Fprintf(&b, `<meta name="sdspa-epoch" content="%d">`, ctx.SessionEpoch)
	fmt.Fprintf(&b, `<link rel="stylesheet" href="%s">`, adminCSSHref(ctx.Prefix))
	adminThemeHref := ctx.Prefix + "/assets/admin-theme.css"
	themeSep := "?"
	if ctx.Principal != nil && strings.TrimSpace(ctx.Principal.TenantID) != "" {
		adminThemeHref += themeSep + "tenant=" + url.QueryEscape(strings.TrimSpace(ctx.Principal.TenantID))
		themeSep = "&"
	} else if strings.TrimSpace(ctx.WhiteLabel.TenantID) != "" {
		adminThemeHref += themeSep + "tenant=" + url.QueryEscape(strings.TrimSpace(ctx.WhiteLabel.TenantID))
		themeSep = "&"
	}
	if ctx.AdminThemeVersion != "" {
		adminThemeHref += themeSep + "ver=" + url.QueryEscape(ctx.AdminThemeVersion)
	}
	fmt.Fprintf(&b, `<link rel="stylesheet" href="%s">`, html.EscapeString(adminThemeHref))
	b.WriteString(`</head>`)

	foldedAttr := ""
	if ctx.UserPrefs.SidebarFolded {
		foldedAttr = ` data-rg-sidebar-folded="true"`
	}
	uidAttr := ""
	if ctx.Principal != nil && ctx.Principal.ID != "" {
		uidAttr = fmt.Sprintf(` data-rg-user-id="%s"`, html.EscapeString(ctx.Principal.ID))
	}
	schemeAttr := ""
	if sc := normalizeWPColorScheme(ctx.UserPrefs.AdminColorScheme); sc != "" && sc != "default" {
		schemeAttr = fmt.Sprintf(` data-wp-color-scheme="%s"`, html.EscapeString(sc))
	}
	fmt.Fprintf(&b, `<body class="%s" data-admin-prefix="%s" data-rg-csrf="%s" data-rg-epoch="%d" data-sdspa-version="%s" data-rg-admin-mode="%s" data-rg-density="%s"%s%s%s>`,
		bodyClasses, html.EscapeString(ctx.Prefix), html.EscapeString(ctx.CSRFToken), ctx.SessionEpoch, AdminSPAVersionValue, html.EscapeString(adminMode), html.EscapeString(density), uidAttr, foldedAttr, schemeAttr)
	b.WriteString(`<a class="rg-skip-link" href="#rg-main-content">Skip to main content</a>`)

	siteHref := strings.TrimSpace(ctx.SiteURL)
	if siteHref == "" {
		siteHref = "/"
	}
	displayName := "Operator"
	if ctx.Principal != nil {
		if strings.TrimSpace(ctx.Principal.Name) != "" {
			displayName = ctx.Principal.Name
		} else if ctx.Principal.ID != "" {
			displayName = ctx.Principal.ID
		}
	}

	// Top Admin Bar (#wpadminbar — permanent across same-layout SDSPA swaps)
	b.WriteString(`<div id="wpadminbar" role="navigation" aria-label="Toolbar" data-sdspa-permanent="wpadminbar">`)
	b.WriteString(`<ul id="wp-admin-bar-root-default" class="ab-top-menu">`)
	fmt.Fprintf(&b, `<li class="rg-mobile-menu-li"><button type="button" class="ab-item" data-rg-open-drawer="rg-mobile-nav" aria-controls="rg-mobile-nav" aria-expanded="false" aria-label="Menu">%s</button></li>`,
		wpMenuSVG("menu"))
	emblemHTML := ctx.BrandEmblemHTML
	if emblemHTML == "" {
		emblemHTML = rawgoBrandEmblemSVG(20)
	}
	if ctx.WhiteLabel.HideRawGoBranding {
		fmt.Fprintf(&b, `<li id="wp-admin-bar-wp-logo"><a class="ab-item" href="%s" aria-label="%s">%s</a><ul class="ab-sub-wrapper"><li><a href="%s/privacy">Privacy</a></li><li><a href="%s/tools/site-health">Site Health</a></li></ul></li>`,
			html.EscapeString(ctx.Prefix), html.EscapeString(ctx.BrandTitle), emblemHTML, html.EscapeString(ctx.Prefix), html.EscapeString(ctx.Prefix))
	} else {
		fmt.Fprintf(&b, `<li id="wp-admin-bar-wp-logo"><a class="ab-item" href="%s/about" aria-label="About RawGo">%s</a><ul class="ab-sub-wrapper"><li><a href="%s/about">About RawGo</a></li><li><a href="%s/about?tab=credits">Credits</a></li><li><a href="%s/about?tab=freedoms">Freedoms</a></li><li><a href="%s/privacy">Privacy</a></li><li><a href="%s/tools/site-health">Site Health</a></li></ul></li>`,
			html.EscapeString(ctx.Prefix), emblemHTML, html.EscapeString(ctx.Prefix), html.EscapeString(ctx.Prefix), html.EscapeString(ctx.Prefix), html.EscapeString(ctx.Prefix), html.EscapeString(ctx.Prefix))
	}
	if ctx.MySitesToolbarHTML != "" {
		b.WriteString(ctx.MySitesToolbarHTML)
	}
	fmt.Fprintf(&b, `<li id="wp-admin-bar-site-name"><a class="ab-item" href="%s">%s<span class="ab-label">%s</span></a><ul class="ab-sub-wrapper"><li><a href="%s">Visit Site</a></li></ul></li>`,
		html.EscapeString(siteHref), wpMenuSVG("home"), html.EscapeString(ctx.BrandTitle), html.EscapeString(siteHref))

	if ctx.EnableCMS {
		if ctx.CanManageOpts || ctx.Principal == nil || ctx.Principal.IsSuperAdmin {
			if ctx.TotalUpdatesCount > 0 {
				fmt.Fprintf(&b, `<li id="wp-admin-bar-updates"><a class="ab-item" href="%s/update-core" aria-label="%d updates available">%s<span class="ab-pending-count has-updates">%d</span></a></li>`,
					html.EscapeString(ctx.Prefix), ctx.TotalUpdatesCount, wpMenuSVG("update"), ctx.TotalUpdatesCount)
			} else {
				fmt.Fprintf(&b, `<li id="wp-admin-bar-updates" hidden><a class="ab-item" href="%s/update-core" aria-label="0 updates available">%s<span class="ab-pending-count">0</span></a></li>`,
					html.EscapeString(ctx.Prefix), wpMenuSVG("update"))
			}
		}
		fmt.Fprintf(&b, `<li id="wp-admin-bar-comments"><a class="ab-item" href="%s/comments" aria-label="%d comments awaiting moderation">%s<span class="ab-pending-count">%d</span></a></li>`,
			html.EscapeString(ctx.Prefix), ctx.PendingComments, wpMenuSVG("comments"), ctx.PendingComments)

		fmt.Fprintf(&b, `<li id="wp-admin-bar-new-content"><a class="ab-item" href="%s/cms/post/new">%s<span class="ab-label">New</span></a><ul class="ab-sub-wrapper">`,
			html.EscapeString(ctx.Prefix), wpMenuSVG("plus"))
		fmt.Fprintf(&b, `<li><a href="%s/cms/post/new">Post</a></li>`, html.EscapeString(ctx.Prefix))
		fmt.Fprintf(&b, `<li><a href="%s/media?upload=1">Media</a></li>`, html.EscapeString(ctx.Prefix))
		fmt.Fprintf(&b, `<li><a href="%s/cms/page/new">Page</a></li>`, html.EscapeString(ctx.Prefix))
		for _, ct := range ctx.ContentDefs {
			if ct.Slug != "post" && ct.Slug != "page" {
				fmt.Fprintf(&b, `<li><a href="%s/cms/%s/new">%s</a></li>`,
					html.EscapeString(ctx.Prefix), html.EscapeString(ct.Slug), html.EscapeString(singularName(ct.SingularTitle, ct.Title)))
			}
		}
		if ctx.CanCreateUsers {
			fmt.Fprintf(&b, `<li><a href="%s/users/new">User</a></li>`, html.EscapeString(ctx.Prefix))
		}
		for _, sp := range ctx.Resources {
			if !sp.DisableCreate {
				fmt.Fprintf(&b, `<li><a href="%s/resources/%s/new">%s</a></li>`,
					html.EscapeString(ctx.Prefix), html.EscapeString(sp.Slug), html.EscapeString(singularName(sp.SingularTitle, sp.Title)))
			}
		}
		b.WriteString(`</ul></li>`)
	}
	fmt.Fprintf(&b, `<li id="wp-admin-bar-search"><search><button type="button" class="ab-item" data-rg-open-palette="rg-cmd-palette" aria-label="Search Command Palette">%s<span class="ab-label">&#8984;K</span></button></search></li>`,
		wpMenuSVG("search"))
	b.WriteString(`</ul>`)

	b.WriteString(`<ul id="wp-admin-bar-top-secondary" class="ab-top-menu ab-top-secondary">`)
	if ctx.MaintenanceBarHTML != "" {
		b.WriteString(ctx.MaintenanceBarHTML)
	}
	b.WriteString(v10AdminBarItemsHTML(ctx))
	fmt.Fprintf(&b, `<li id="wp-admin-bar-my-account"><a class="ab-item" href="%s/profile"><span class="ab-label">Howdy, %s</span>%s</a><ul class="ab-sub-wrapper"><li><a href="%s/profile">%s</a></li><li><a href="%s/profile">Edit Profile</a></li><li><a href="/logout">Log Out</a></li></ul></li>`,
		html.EscapeString(ctx.Prefix), html.EscapeString(displayName), wpMenuSVG("avatar"),
		html.EscapeString(ctx.Prefix), html.EscapeString(displayName), html.EscapeString(ctx.Prefix))
	b.WriteString(`</ul></div>`)

	// Left Admin Menu (#adminmenuback & #adminmenuwrap)
	desktopMenuHTML, mobileMenuHTML := buildWPMenuItems(ctx)
	b.WriteString(`<div id="adminmenuback" aria-hidden="true"></div>`)
	b.WriteString(`<nav id="adminmenuwrap" aria-label="Main menu"><ul id="adminmenu" data-sdspa-outlet="adminmenu">`)
	b.WriteString(desktopMenuHTML)
	b.WriteString(`</ul></nav>`)

	// Main Workspace (#wpcontent -> #wpbody -> #wpbody-content)
	b.WriteString(`<div id="wpcontent"><div id="wpbody" role="main"><div id="wpbody-content" data-sdspa-outlet="wpbody-content">`)
	noticesHTML := renderNoticesHTML(ctx)
	if ctx.IsBlockEditor {
		b.WriteString(`<div id="rg-main-content" tabindex="-1">`)
		b.WriteString(bodyHTML)
		b.WriteString(`</div>`)
	} else {
		b.WriteString(renderScreenMetaHTML(ctx))
		b.WriteString(`<div id="rg-main-content" class="wrap" tabindex="-1">`)
		if noticesHTML != "" {
			if strings.Contains(bodyHTML, `<hr class="wp-header-end">`) {
				bodyHTML = strings.Replace(bodyHTML, `<hr class="wp-header-end">`, `<hr class="wp-header-end">`+noticesHTML, 1)
			} else {
				b.WriteString(noticesHTML)
			}
		}
		b.WriteString(bodyHTML)
		b.WriteString(`</div>`)
	}
	b.WriteString(`<div class="clear"></div></div></div></div>`)

	// Footer (#wpfooter)
	footerLeft := fmt.Sprintf(`Thank you for creating with <a href="%s">%s</a>.`, html.EscapeString(ctx.Prefix), html.EscapeString(ctx.BrandTitle))
	if strings.TrimSpace(ctx.WhiteLabel.FooterLeftText) != "" {
		footerLeft = html.EscapeString(ctx.WhiteLabel.FooterLeftText)
	}
	footerRight := "RawGo Admin"
	if strings.TrimSpace(ctx.WhiteLabel.FooterRightText) != "" {
		footerRight = html.EscapeString(ctx.WhiteLabel.FooterRightText)
	} else if ctx.WhiteLabel.HideRawGoBranding {
		footerRight = html.EscapeString(ctx.BrandTitle)
	}
	fmt.Fprintf(&b, `<div id="wpfooter" role="contentinfo"><p id="footer-left">%s</p><p id="footer-upgrade">%s</p></div>`,
		footerLeft, footerRight)

	// Mobile Off-Canvas Drawer (<dialog id="rg-mobile-nav" closedby="any"> — native modal, no redundant role/aria-modal)
	b.WriteString(`<dialog id="rg-mobile-nav" class="rg-drawer" aria-label="Mobile navigation" closedby="any">`)
	fmt.Fprintf(&b, `<div class="rg-drawer-head"><strong>%s</strong><button type="button" class="button button-small" data-rg-close-dialog="rg-mobile-nav">Close</button></div>`,
		html.EscapeString(ctx.BrandTitle))
	b.WriteString(`<ul id="adminmenu-mobile">`)
	b.WriteString(mobileMenuHTML)
	b.WriteString(`</ul></dialog>`)

	// Global Command Palette Dialog
	b.WriteString(`<dialog id="rg-cmd-palette" class="rg-palette-dialog" aria-label="Global Command Palette" closedby="any">`)
	fmt.Fprintf(&b, `<div class="rg-palette-head">%s<input id="rg-palette-input" type="search" placeholder="Type a command or search posts, pages, users, resources..." autocomplete="off"><button type="button" class="button button-small" data-rg-close-palette="rg-cmd-palette">Esc</button></div>`,
		wpMenuSVG("search"))
	b.WriteString(`<ul id="rg-palette-results" class="rg-palette-results" role="listbox" aria-label="Search results"></ul>`)
	b.WriteString(`</dialog>`)

	// Destructive Action Confirmation Dialog (native modal <dialog>, no redundant role/aria-modal)
	b.WriteString(`<dialog id="rg-confirm-dialog" class="rg-confirm-modal" aria-label="Confirm destructive action" closedby="any">`)
	b.WriteString(`<div class="postbox-header"><h2 class="hndle">Confirm Action</h2></div>`)
	b.WriteString(`<div class="inside"><p id="rg-confirm-message">Are you sure you want to proceed?</p><div class="rg-confirm-actions"><button type="button" id="rg-confirm-cancel" class="button" data-rg-close-dialog="rg-confirm-dialog">Cancel</button><button type="button" id="rg-confirm-accept" class="button rg-btn-danger">Delete Permanently</button></div></div>`)
	b.WriteString(`</dialog>`)
	if ctx.EnableCMS {
		b.WriteString(RenderQuickCreateRelationalDialogHTML(ctx.Prefix, ctx.CSRFToken))
	}

	// Top-layer toast region (popover="manual" items) & polite screen-reader live region
	b.WriteString(`<div id="rg-toast-region" class="rg-toast-region" role="region" aria-label="Notifications" data-sdspa-permanent="toasts"></div>`)
	b.WriteString(`<p class="visually-hidden">Screen reader announcements</p>`)
	b.WriteString(`<div id="rg-a11y-announcer" class="visually-hidden" role="status" aria-live="polite" data-sdspa-permanent="announcer"></div>`)
	if ctx.EnableCMS {
		if ctx.CanManageOpts || ctx.Principal == nil || ctx.Principal.IsSuperAdmin {
			if ctx.TotalUpdatesCount > 0 {
				fmt.Fprintf(&b, `<template data-sdspa-oob="#wp-admin-bar-updates" data-sdspa-swap="outerHTML"><li id="wp-admin-bar-updates"><a class="ab-item" href="%s/update-core" aria-label="%d updates available">%s<span class="ab-pending-count has-updates">%d</span></a></li></template>`,
					html.EscapeString(ctx.Prefix), ctx.TotalUpdatesCount, wpMenuSVG("update"), ctx.TotalUpdatesCount)
			} else {
				fmt.Fprintf(&b, `<template data-sdspa-oob="#wp-admin-bar-updates" data-sdspa-swap="outerHTML"><li id="wp-admin-bar-updates" hidden><a class="ab-item" href="%s/update-core" aria-label="0 updates available">%s<span class="ab-pending-count">0</span></a></li></template>`,
					html.EscapeString(ctx.Prefix), wpMenuSVG("update"))
			}
		}
		fmt.Fprintf(&b, `<template data-sdspa-oob="#wp-admin-bar-comments" data-sdspa-swap="outerHTML"><li id="wp-admin-bar-comments"><a class="ab-item" href="%s/comments" aria-label="%d comments awaiting moderation">%s<span class="ab-pending-count">%d</span></a></li></template>`,
			html.EscapeString(ctx.Prefix), ctx.PendingComments, wpMenuSVG("comments"), ctx.PendingComments)
	}
	fmt.Fprintf(&b, `<template data-sdspa-oob="#adminmenu-mobile" data-sdspa-swap="innerHTML">%s</template>`, mobileMenuHTML)
	b.WriteString(v10AdminBarOOBHTML(ctx))

	fmt.Fprintf(&b, `<script type="module" src="%s"></script>`, adminJSSrc(ctx.Prefix))
	b.WriteString(`</body></html>`)
	return b.String()
}

func writeNavItem(b *strings.Builder, href, label string, active bool) {
	aria := ""
	if active {
		aria = ` aria-current="page"`
	}
	fmt.Fprintf(b, `<li><a href="%s"%s>%s</a></li>`, html.EscapeString(href), aria, html.EscapeString(label))
}

func renderSparklineSVG(title string, pts []WidgetPoint) string {
	if len(pts) == 0 {
		return ""
	}
	var maxV float64
	for _, p := range pts {
		if p.Value > maxV {
			maxV = p.Value
		}
	}
	if maxV <= 0 {
		maxV = 1
	}
	var coords []string
	w := 180.0
	h := 32.0
	for i, p := range pts {
		x := 0.0
		if len(pts) > 1 {
			x = (float64(i) / float64(len(pts)-1)) * w
		}
		y := h - ((p.Value / maxV) * (h - 6)) - 3
		coords = append(coords, fmt.Sprintf("%.1f,%.1f", x, y))
	}
	return fmt.Sprintf(
		`<svg width="180" height="34" viewBox="0 0 180 34" role="img" aria-label="%s trend"><polyline fill="none" stroke="#2271b1" stroke-width="2" points="%s"/></svg>`,
		html.EscapeString(title), strings.Join(coords, " "),
	)
}

func renderDashboardBody(prefix string, widgets []WidgetData, searchHits []SearchHit, audits []AuditEntry, query string) string {
	return renderDashboardV5Body(prefix, widgets, searchHits, audits, query, "", dashboardV5Data{})
}

func renderAuditTableHTML(audits []AuditEntry) string {
	var b strings.Builder
	b.WriteString(`<table class="wp-list-table widefat fixed striped"><thead><tr>`)
	b.WriteString(`<th scope="col" class="column-primary">Event</th><th scope="col">Actor</th><th scope="col">Resource</th><th scope="col">Summary</th><th scope="col" class="column-date">Timestamp</th>`)
	b.WriteString(`</tr></thead><tbody>`)
	if len(audits) == 0 {
		b.WriteString(`<tr><td colspan="5">No audit entries recorded yet.</td></tr>`)
	}
	for _, a := range audits {
		b.WriteString(`<tr>`)
		fmt.Fprintf(&b, `<td class="column-primary"><strong>%s</strong><button type="button" class="toggle-row"><span class="screen-reader-text">Show more details</span></button></td>`, html.EscapeString(a.Event))
		fmt.Fprintf(&b, `<td data-colname="Actor">%s</td>`, html.EscapeString(a.ActorID))
		fmt.Fprintf(&b, `<td data-colname="Resource"><code>%s</code> <code>%s</code></td>`, html.EscapeString(a.Resource), html.EscapeString(a.RecordID))
		fmt.Fprintf(&b, `<td data-colname="Summary">%s</td>`, html.EscapeString(a.Summary))
		fmt.Fprintf(&b, `<td class="column-date" data-colname="Timestamp">%s</td>`, html.EscapeString(a.Timestamp.Format("2006-01-02 15:04:05")))
		b.WriteString(`</tr>`)
	}
	b.WriteString(`</tbody><tfoot><tr>`)
	b.WriteString(`<th scope="col" class="column-primary">Event</th><th scope="col">Actor</th><th scope="col">Resource</th><th scope="col">Summary</th><th scope="col" class="column-date">Timestamp</th>`)
	b.WriteString(`</tr></tfoot></table>`)
	return b.String()
}

func renderAuditPageBody(prefix string, audits []AuditEntry, resourceFilter, actorFilter string) string {
	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Audit Trail</h1>`)
	fmt.Fprintf(&b, `<a class="page-title-action" href="%s/api/audit/export.csv">Export CSV</a>`, html.EscapeString(prefix))
	b.WriteString(`<hr class="wp-header-end">`)
	fmt.Fprintf(&b, `<form method="get" action="%s/audit"><div class="tablenav top"><div class="actions">`, html.EscapeString(prefix))
	fmt.Fprintf(&b, `<input type="text" name="resource" placeholder="Filter resource..." value="%s" aria-label="Filter by resource">`, html.EscapeString(resourceFilter))
	fmt.Fprintf(&b, `<input type="text" name="actor" placeholder="Filter actor..." value="%s" aria-label="Filter by actor">`, html.EscapeString(actorFilter))
	b.WriteString(`<button type="submit" class="button">Filter</button>`)
	if resourceFilter != "" || actorFilter != "" {
		fmt.Fprintf(&b, `<a class="button" href="%s/audit">Reset</a>`, html.EscapeString(prefix))
	}
	fmt.Fprintf(&b, `</div><div class="tablenav-pages"><span class="displaying-num">%d items</span></div></div></form>`, len(audits))
	b.WriteString(renderAuditTableHTML(audits))
	return b.String()
}

func buildResourceQueryURL(base string, q ListQuery, activeView string, overrides map[string]string) string {
	vals := url.Values{}
	if activeView != "" {
		vals.Set("view", activeView)
	}
	if q.Search != "" {
		vals.Set("q", q.Search)
	}
	if q.SortField != "" {
		vals.Set("sort", q.SortField)
		if q.SortDesc {
			vals.Set("dir", "desc")
		} else {
			vals.Set("dir", "asc")
		}
	}
	for k, v := range q.Filters {
		if v != "" {
			vals.Set("filter_"+k, v)
		}
	}
	for k, v := range overrides {
		if v == "" {
			vals.Del(k)
		} else {
			vals.Set(k, v)
		}
	}
	enc := vals.Encode()
	if enc == "" {
		return base
	}
	return base + "?" + enc
}

func renderResourceIndexBody(prefix string, spec ResourceSpec, res ListResult, q ListQuery, activeView, csrfToken string, belongsTo ...map[string]map[string]string) string {
	var btLabels map[string]map[string]string
	if len(belongsTo) > 0 {
		btLabels = belongsTo[0]
	}
	base := prefix + "/resources/" + spec.Slug
	sing := singularName(spec.SingularTitle, spec.Title)

	var b strings.Builder
	fmt.Fprintf(&b, `<h1 class="wp-heading-inline">%s</h1>`, html.EscapeString(spec.Title))
	if !spec.DisableCreate {
		fmt.Fprintf(&b, `<a class="page-title-action" href="%s/new">Add New %s</a>`, html.EscapeString(base), html.EscapeString(sing))
	}
	fmt.Fprintf(&b, `<a class="page-title-action" href="%s/api/resources/%s/export.csv">Export CSV</a>`, html.EscapeString(prefix), html.EscapeString(spec.Slug))
	b.WriteString(`<hr class="wp-header-end">`)

	// .subsubsub views + .search-box
	b.WriteString(`<ul class="subsubsub">`)
	allCls := ""
	if activeView == "" {
		allCls = ` class="current" aria-current="page"`
	}
	fmt.Fprintf(&b, `<li><a href="%s"%s>All <span class="count">(%d)</span></a>`, html.EscapeString(base), allCls, res.Total)
	for _, sv := range spec.SavedViews {
		b.WriteString(` | </li><li>`)
		cls := ""
		if activeView == sv.Slug {
			cls = ` class="current" aria-current="page"`
		}
		fmt.Fprintf(&b, `<a href="%s?view=%s"%s>%s</a>`, html.EscapeString(base), url.QueryEscape(sv.Slug), cls, html.EscapeString(sv.Label))
	}
	b.WriteString(`</li></ul>`)

	fmt.Fprintf(&b, `<search><form method="get" action="%s" data-rg-reactive-search="true"><p class="search-box">`, html.EscapeString(base))
	if activeView != "" {
		fmt.Fprintf(&b, `<input type="hidden" name="view" value="%s">`, html.EscapeString(activeView))
	}
	fmt.Fprintf(&b, `<label class="screen-reader-text" for="resource-search-input">Search %s:</label>`, html.EscapeString(spec.Title))
	fmt.Fprintf(&b, `<input type="search" id="resource-search-input" name="q" value="%s">`, html.EscapeString(q.Search))
	fmt.Fprintf(&b, `<button type="submit" id="search-submit" class="button">Search %s</button>`, html.EscapeString(spec.Title))
	b.WriteString(`</p></form></search>`)

	// Filter form & Bulk actions .tablenav.top
	var bulkActions []ActionSpec
	for _, act := range spec.Actions {
		if act.Scope == ActionScopeBulk || act.Scope == ActionScopeBoth || act.Scope == "" {
			bulkActions = append(bulkActions, act)
		}
	}

	b.WriteString(`<div class="tablenav top"><div class="tablenav-left">`)
	if len(bulkActions) > 0 {
		fmt.Fprintf(&b, `<form id="rg-res-bulk-form" method="post" action="%s/bulk" class="actions bulkactions">`, html.EscapeString(base))
		fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s"><input type="hidden" name="confirm" value="true">`, html.EscapeString(csrfToken))
		b.WriteString(`<label for="bulk-action-selector-top" class="screen-reader-text">Select bulk action</label><select name="action" id="bulk-action-selector-top"><option value="">Bulk actions</option>`)
		for _, act := range bulkActions {
			fmt.Fprintf(&b, `<option value="%s">%s</option>`, html.EscapeString(act.Name), html.EscapeString(act.Label))
		}
		b.WriteString(`</select><button type="submit" id="doaction" class="button action">Apply</button></form>`)
	}
	if len(spec.Filters) > 0 {
		fmt.Fprintf(&b, `<form method="get" action="%s" class="actions">`, html.EscapeString(base))
		if q.Search != "" {
			fmt.Fprintf(&b, `<input type="hidden" name="q" value="%s">`, html.EscapeString(q.Search))
		}
		for _, flt := range spec.Filters {
			cur := q.Filters[flt.Field]
			fmt.Fprintf(&b, `<label class="screen-reader-text" for="flt-%s">%s</label><select id="flt-%s" name="filter_%s"><option value="">All %s</option>`,
				html.EscapeString(flt.Field), html.EscapeString(flt.Label), html.EscapeString(flt.Field), html.EscapeString(flt.Field), html.EscapeString(flt.Label))
			for _, opt := range flt.Options {
				sel := ""
				if cur == opt.Value {
					sel = " selected"
				}
				fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(opt.Value), sel, html.EscapeString(opt.Label))
			}
			b.WriteString(`</select>`)
		}
		b.WriteString(`<button type="submit" class="button">Filter</button></form>`)
	}
	b.WriteString(`</div>`)
	renderTablenavPagination(&b, res.Total, res.Page, res.TotalPages, func(pg int) string {
		return buildResourceQueryURL(base, q, activeView, map[string]string{"page": strconv.Itoa(pg)})
	})
	b.WriteString(`</div>`)

	var cols []FieldSpec
	for _, f := range spec.Fields {
		if !f.HiddenOnIndex {
			cols = append(cols, f)
		}
	}

	writeHeaders := func(isTfoot bool) {
		b.WriteString(`<tr>`)
		if len(bulkActions) > 0 {
			cbID := "cb-select-all-1"
			if isTfoot {
				cbID = "cb-select-all-2"
			}
			fmt.Fprintf(&b, `<td class="manage-column column-cb check-column"><input id="%s" type="checkbox" data-rg-select-all=".rg-row-check" aria-label="Select all"></td>`, cbID)
		}
		for idx, f := range cols {
			colCls := "manage-column"
			if idx == 0 {
				colCls += " column-primary"
			}
			if f.Sortable {
				nextDir := "asc"
				ariaSort := ""
				sortStateCls := "sortable desc"
				if q.SortField == f.Name {
					if q.SortDesc {
						sortStateCls = "sorted desc"
						if !isTfoot {
							ariaSort = ` aria-sort="descending"`
						}
					} else {
						nextDir = "desc"
						sortStateCls = "sorted asc"
						if !isTfoot {
							ariaSort = ` aria-sort="ascending"`
						}
					}
				}
				href := buildResourceQueryURL(base, q, activeView, map[string]string{"sort": f.Name, "dir": nextDir})
				fmt.Fprintf(&b, `<th scope="col" class="%s %s"%s><a href="%s"><span>%s</span><span class="sorting-indicators" aria-hidden="true"><span class="sorting-indicator asc">▲</span><span class="sorting-indicator desc">▼</span></span></a></th>`,
					colCls, sortStateCls, ariaSort, html.EscapeString(href), html.EscapeString(f.Label))
			} else {
				fmt.Fprintf(&b, `<th scope="col" class="%s">%s</th>`, colCls, html.EscapeString(f.Label))
			}
		}
		b.WriteString(`</tr>`)
	}

	b.WriteString(`<table class="wp-list-table widefat fixed striped"><thead>`)
	writeHeaders(false)
	b.WriteString(`</thead><tbody>`)

	colSpan := len(cols)
	if len(bulkActions) > 0 {
		colSpan++
	}
	if len(res.Items) == 0 {
		fmt.Fprintf(&b, `<tr class="no-items"><td class="colspanchange" colspan="%d">No %s found.</td></tr>`, max(colSpan, 1), strings.ToLower(html.EscapeString(spec.Title)))
	}
	for _, row := range res.Items {
		id := fmt.Sprint(row["id"])
		editHref := base + "/" + url.PathEscape(id)
		b.WriteString(`<tr>`)
		if len(bulkActions) > 0 {
			fmt.Fprintf(&b, `<th scope="row" class="check-column"><input type="checkbox" class="rg-row-check" form="rg-res-bulk-form" name="ids" value="%s" aria-label="Select %s"></th>`,
				html.EscapeString(id), html.EscapeString(id))
		}
		for idx, f := range cols {
			cellHTML := formatRecordCell(f, row[f.Name])
			if f.BelongsTo != nil && btLabels != nil {
				rawID := strings.TrimSpace(fmt.Sprint(row[f.Name]))
				if lbl, ok := btLabels[f.Name][rawID]; ok && lbl != "" {
					cellHTML = fmt.Sprintf(`<a href="%s/resources/%s/%s">%s</a>`,
						html.EscapeString(prefix), html.EscapeString(Slugify(f.BelongsTo.Resource)), url.PathEscape(rawID), html.EscapeString(lbl))
				}
			}
			if idx == 0 {
				plainPrimary := strings.TrimSpace(fmt.Sprint(row[f.Name]))
				if plainPrimary == "" || plainPrimary == "<nil>" {
					plainPrimary = id
				}
				fmt.Fprintf(&b, `<td class="column-primary"><strong><a class="row-title" href="%s">%s</a></strong>`,
					html.EscapeString(editHref), html.EscapeString(plainPrimary))
				b.WriteString(`<div class="row-actions">`)
				fmt.Fprintf(&b, `<span class="edit"><a href="%s">Edit</a></span>`, html.EscapeString(editHref))
				if !spec.DisableDelete {
					fmt.Fprintf(&b, ` | <span class="delete"><form method="post" action="%s/%s/delete" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="confirm" value="true"><button type="submit" class="button-link button-link-delete" data-rg-confirm="Delete record %s permanently?">Delete</button></form></span>`,
						html.EscapeString(base), url.PathEscape(id), html.EscapeString(csrfToken), html.EscapeString(plainPrimary))
				}
				b.WriteString(`</div><button type="button" class="toggle-row"><span class="screen-reader-text">Show more details</span></button></td>`)
			} else {
				fmt.Fprintf(&b, `<td data-colname="%s">%s</td>`, html.EscapeString(f.Label), cellHTML)
			}
		}
		b.WriteString(`</tr>`)
	}
	b.WriteString(`</tbody><tfoot>`)
	writeHeaders(true)
	b.WriteString(`</tfoot></table>`)

	b.WriteString(`<div class="tablenav bottom"><div class="tablenav-left"></div>`)
	renderTablenavPagination(&b, res.Total, res.Page, res.TotalPages, func(pg int) string {
		return buildResourceQueryURL(base, q, activeView, map[string]string{"page": strconv.Itoa(pg)})
	})
	b.WriteString(`</div>`)
	return b.String()
}

func formatRecordCell(f FieldSpec, raw any) string {
	if raw == nil {
		return "&mdash;"
	}
	s := fmt.Sprint(raw)
	switch f.Type {
	case FieldBoolean:
		if raw == true || s == "true" {
			return `<span class="rg-wp-status" data-tone="success">Yes</span>`
		}
		return `<span class="rg-wp-status">No</span>`
	case FieldBadge, FieldSelect:
		for _, opt := range f.Options {
			if opt.Value == s {
				tone := opt.Tone
				if tone == "" {
					tone = "neutral"
				}
				return fmt.Sprintf(`<span class="rg-wp-status" data-tone="%s">%s</span>`, html.EscapeString(tone), html.EscapeString(opt.Label))
			}
		}
		return fmt.Sprintf(`<span class="rg-wp-status">%s</span>`, html.EscapeString(s))
	default:
		if len(s) > 96 {
			s = s[:96] + "..."
		}
		return html.EscapeString(s)
	}
}

type hasManyTableView struct {
	Spec      HasManySpec
	ChildSpec ResourceSpec
	Rows      []Record
}

type resourceFormExtras struct {
	BelongsToOptions  map[string][]FieldOption
	HasManyTables     []hasManyTableView
	MetaBoxesHTML     string
	SideMetaBoxesHTML string
}

func renderResourceFormBody(prefix string, spec ResourceSpec, rec Record, isCreate bool, verr *ValidationError, csrfToken string, extras ...resourceFormExtras) string {
	var ext resourceFormExtras
	if len(extras) > 0 {
		ext = extras[0]
	}
	base := prefix + "/resources/" + spec.Slug
	sing := singularName(spec.SingularTitle, spec.Title)
	actionURL := base
	id := ""
	heading := "Add New " + sing
	if !isCreate && rec != nil {
		id = fmt.Sprint(rec["id"])
		actionURL = base + "/" + url.PathEscape(id)
		heading = "Edit " + sing
	}

	var b strings.Builder
	fmt.Fprintf(&b, `<h1 class="wp-heading-inline">%s</h1>`, html.EscapeString(heading))
	fmt.Fprintf(&b, `<a class="page-title-action" href="%s">Back to %s</a>`, html.EscapeString(base), html.EscapeString(spec.Title))
	b.WriteString(`<hr class="wp-header-end">`)

	b.WriteString(`<div id="poststuff"><div id="post-body" class="metabox-holder columns-2"><div id="post-body-content">`)
	fmt.Fprintf(&b, `<form id="rg-resource-edit-form" method="post" action="%s" data-rg-acf-form-scope="true" novalidate>`, html.EscapeString(actionURL))
	fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s">`, html.EscapeString(csrfToken))
	b.WriteString(`<table class="form-table" role="presentation"><tbody>`)
	for _, f := range spec.Fields {
		if f.HiddenOnForm {
			continue
		}
		if f.BelongsTo != nil && ext.BelongsToOptions != nil {
			fCopy := f
			fCopy.Type = FieldSelect
			fCopy.Options = append([]FieldOption{{Value: "", Label: "— Select —"}}, ext.BelongsToOptions[f.Name]...)
			f = fCopy
		}
		var val any
		if rec != nil {
			val = rec[f.Name]
		}
		if isCreate && val == nil && f.Default != nil {
			val = f.Default
		}
		var fieldErrs []string
		if verr != nil {
			fieldErrs = verr.Errors[f.Name]
		}
		renderFormTableRowHTML(&b, f, val, fieldErrs)
	}
	b.WriteString(`</tbody></table>`)
	if ext.MetaBoxesHTML != "" {
		b.WriteString(`<div class="metabox-holder rg-universal-metaboxes">`)
		b.WriteString(ext.MetaBoxesHTML)
		b.WriteString(`</div>`)
	}
	if isCreate || !spec.DisableUpdate {
		lbl := "Save Changes"
		if isCreate {
			lbl = "Create " + sing
		}
		fmt.Fprintf(&b, `<p class="submit"><button type="submit" class="button button-primary">%s</button></p>`, html.EscapeString(lbl))
	}
	b.WriteString(`</form>`)

	// HasMany related tables rendered in authentic .postbox + .wp-list-table
	for _, hm := range ext.HasManyTables {
		title := hm.Spec.Title
		if title == "" {
			title = hm.ChildSpec.Title
		}
		childBase := prefix + "/resources/" + hm.ChildSpec.Slug
		b.WriteString(`<div class="postbox"><div class="postbox-header">`)
		fmt.Fprintf(&b, `<h2 class="hndle">%s (%d)</h2>`, html.EscapeString(title), len(hm.Rows))
		if !hm.ChildSpec.DisableCreate && id != "" {
			fmt.Fprintf(&b, `<div class="handle-actions"><a class="button button-small" href="%s/new?prefill_%s=%s">Add %s</a></div>`,
				html.EscapeString(childBase), url.QueryEscape(hm.Spec.ForeignKey), url.QueryEscape(id), html.EscapeString(singularName(hm.ChildSpec.SingularTitle, hm.ChildSpec.Title)))
		}
		b.WriteString(`</div><div class="inside">`)
		if len(hm.Rows) == 0 {
			b.WriteString(`<p>No related records yet.</p>`)
		} else {
			var cCols []FieldSpec
			for _, cf := range hm.ChildSpec.Fields {
				if !cf.HiddenOnIndex && cf.Name != hm.Spec.ForeignKey {
					cCols = append(cCols, cf)
				}
			}
			b.WriteString(`<table class="wp-list-table widefat fixed striped"><thead><tr>`)
			for _, cf := range cCols {
				fmt.Fprintf(&b, `<th scope="col">%s</th>`, html.EscapeString(cf.Label))
			}
			b.WriteString(`<th scope="col">Actions</th></tr></thead><tbody>`)
			for _, cr := range hm.Rows {
				cid := fmt.Sprint(cr["id"])
				b.WriteString(`<tr>`)
				for _, cf := range cCols {
					fmt.Fprintf(&b, `<td>%s</td>`, formatRecordCell(cf, cr[cf.Name]))
				}
				fmt.Fprintf(&b, `<td><a href="%s/%s">Edit</a></td></tr>`, html.EscapeString(childBase), url.PathEscape(cid))
			}
			b.WriteString(`</tbody></table>`)
		}
		b.WriteString(`</div></div>`)
	}
	b.WriteString(`</div>`)

	// Right sidebar #postbox-container-1
	b.WriteString(`<div id="postbox-container-1" class="postbox-container">`)
	b.WriteString(`<div id="submitdiv" class="postbox"><div class="postbox-header"><h2 class="hndle">Record Details</h2></div><div class="inside">`)
	if !isCreate && id != "" {
		fmt.Fprintf(&b, `<p><strong>ID:</strong> <code>%s</code></p>`, html.EscapeString(id))
	} else {
		b.WriteString(`<p>Complete required fields and save to audit and persist this record.</p>`)
	}
	if !isCreate && !spec.DisableDelete && id != "" {
		b.WriteString(`<div id="major-publishing-actions"><div>`)
		fmt.Fprintf(&b, `<form method="post" action="%s/%s/delete"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="confirm" value="true"><button type="submit" class="button-link button-link-delete" data-rg-confirm="Delete %s permanently?">Delete Permanently</button></form>`,
			html.EscapeString(base), url.PathEscape(id), html.EscapeString(csrfToken), html.EscapeString(id))
		b.WriteString(`</div><div><button type="submit" form="rg-resource-edit-form" class="button button-primary">Update</button></div></div>`)
	}
	b.WriteString(`</div></div>`)
	if ext.SideMetaBoxesHTML != "" {
		b.WriteString(ext.SideMetaBoxesHTML)
	}

	if !isCreate && spec.Workflow != nil && rec != nil {
		curState := strings.TrimSpace(fmt.Sprint(rec[spec.Workflow.StateField]))
		if curState == "" {
			curState = spec.Workflow.Initial
		}
		allowedNext := spec.Workflow.Transitions[curState]
		b.WriteString(`<div class="postbox"><div class="postbox-header"><h2 class="hndle">Workflow State</h2></div><div class="inside">`)
		fmt.Fprintf(&b, `<p>Current: <strong>%s</strong></p><div class="actions">`, html.EscapeString(curState))
		for _, nxt := range allowedNext {
			lbl := nxt
			for _, st := range spec.Workflow.States {
				if st.Value == nxt && st.Label != "" {
					lbl = st.Label
				}
			}
			fmt.Fprintf(&b, `<form method="post" action="%s/%s/transition" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="state" value="%s"><button type="submit" class="button button-small">&rarr; %s</button></form> `,
				html.EscapeString(base), url.PathEscape(id), html.EscapeString(csrfToken), html.EscapeString(nxt), html.EscapeString(lbl))
		}
		b.WriteString(`</div></div></div>`)
	}
	b.WriteString(`</div></div></div>`)
	return b.String()
}

func renderFormTableRowHTML(b *strings.Builder, f FieldSpec, val any, errs []string) {
	id := "field-" + f.Name
	errID := "err-" + f.Name
	b.WriteString(`<tr><th scope="row">`)
	if f.Type == FieldBoolean {
		b.WriteString(html.EscapeString(f.Label))
	} else {
		fmt.Fprintf(b, `<label for="%s">%s`, html.EscapeString(id), html.EscapeString(f.Label))
		if f.Required {
			b.WriteString(` <span class="description">(required)</span>`)
		}
		b.WriteString(`</label>`)
	}
	b.WriteString(`</th><td>`)
	renderFormControlOnlyHTML(b, f, id, errID, val, errs)
	b.WriteString(`</td></tr>`)
}

func renderFormFieldHTML(b *strings.Builder, f FieldSpec, val any, errs []string) {
	id := "field-" + f.Name
	errID := "err-" + f.Name
	b.WriteString(`<div class="form-field">`)
	if f.Type != FieldBoolean {
		fmt.Fprintf(b, `<label for="%s">%s</label>`, html.EscapeString(id), html.EscapeString(f.Label))
	}
	renderFormControlOnlyHTML(b, f, id, errID, val, errs)
	b.WriteString(`</div>`)
}

func renderFormControlOnlyHTML(b *strings.Builder, f FieldSpec, id, errID string, val any, errs []string) {
	ariaInvalid := ` aria-invalid="false"`
	ariaDesc := ""
	if len(errs) > 0 {
		ariaInvalid = ` aria-invalid="true"`
		ariaDesc = fmt.Sprintf(` aria-describedby="%s"`, html.EscapeString(errID))
	}
	ro := ""
	if f.ReadOnly {
		ro = " readonly"
	}
	req := ""
	if f.Required {
		req = " required"
	}
	sVal := ""
	if val != nil {
		sVal = fmt.Sprint(val)
	}

	switch f.Type {
	case FieldBoolean:
		checked := ""
		if val == true || sVal == "true" {
			checked = " checked"
		}
		fmt.Fprintf(b, `<label for="%s"><input id="%s" type="checkbox" name="%s" value="true"%s%s> %s</label>`,
			html.EscapeString(id), html.EscapeString(id), html.EscapeString(f.Name), checked, ro, html.EscapeString(f.Label))
	case FieldTextarea, FieldJSON:
		fmt.Fprintf(b, `<textarea id="%s" class="large-text" name="%s" rows="4" data-error="%s"%s%s%s%s>%s</textarea>`,
			html.EscapeString(id), html.EscapeString(f.Name), html.EscapeString(errID), req, ro, ariaInvalid, ariaDesc, html.EscapeString(sVal))
	case FieldSelect, FieldBadge:
		fmt.Fprintf(b, `<select id="%s" name="%s" data-error="%s"%s%s%s>`,
			html.EscapeString(id), html.EscapeString(f.Name), html.EscapeString(errID), req, ariaInvalid, ariaDesc)
		if !f.Required {
			b.WriteString(`<option value="">— Select —</option>`)
		}
		for _, opt := range f.Options {
			sel := ""
			if sVal == opt.Value {
				sel = " selected"
			}
			fmt.Fprintf(b, `<option value="%s"%s>%s</option>`, html.EscapeString(opt.Value), sel, html.EscapeString(opt.Label))
		}
		b.WriteString(`</select>`)
	default:
		inputType := "text"
		switch f.Type {
		case FieldEmail:
			inputType = "email"
		case FieldURL:
			inputType = "url"
		case FieldNumber:
			inputType = "number"
		case FieldDate:
			inputType = "date"
		case FieldDateTime:
			inputType = "datetime-local"
		}
		fmt.Fprintf(b, `<input id="%s" class="regular-text" type="%s" name="%s" value="%s" placeholder="%s" data-error="%s"%s%s%s%s>`,
			html.EscapeString(id), inputType, html.EscapeString(f.Name), html.EscapeString(sVal), html.EscapeString(f.Placeholder), html.EscapeString(errID), req, ro, ariaInvalid, ariaDesc)
	}
	if f.HelpText != "" {
		fmt.Fprintf(b, `<p class="description">%s</p>`, html.EscapeString(f.HelpText))
	}
	if len(errs) > 0 {
		fmt.Fprintf(b, `<span id="%s" class="rg-field-error">%s</span>`, html.EscapeString(errID), html.EscapeString(strings.Join(errs, "; ")))
	}
}

func renderTablenavPagination(b *strings.Builder, total, page, totalPages int, pageURL func(int) string) {
	itemWord := "items"
	if total == 1 {
		itemWord = "item"
	}
	b.WriteString(`<div class="tablenav-pages">`)
	fmt.Fprintf(b, `<span class="displaying-num">%d %s</span>`, total, itemWord)
	if totalPages > 1 {
		b.WriteString(`<span class="pagination-links">`)
		if page > 1 {
			fmt.Fprintf(b, `<a class="first-page button" href="%s" aria-label="First page">&laquo;</a>`, html.EscapeString(pageURL(1)))
			fmt.Fprintf(b, `<a class="prev-page button" href="%s" aria-label="Previous page">&lsaquo;</a>`, html.EscapeString(pageURL(page-1)))
		} else {
			b.WriteString(`<span class="tablenav-pages-navspan button disabled" aria-hidden="true">&laquo;</span><span class="tablenav-pages-navspan button disabled" aria-hidden="true">&lsaquo;</span>`)
		}
		fmt.Fprintf(b, `<span class="paging-input">%d of <span class="total-pages">%d</span></span>`, page, totalPages)
		if page < totalPages {
			fmt.Fprintf(b, `<a class="next-page button" href="%s" aria-label="Next page">&rsaquo;</a>`, html.EscapeString(pageURL(page+1)))
			fmt.Fprintf(b, `<a class="last-page button" href="%s" aria-label="Last page">&raquo;</a>`, html.EscapeString(pageURL(totalPages)))
		} else {
			b.WriteString(`<span class="tablenav-pages-navspan button disabled" aria-hidden="true">&rsaquo;</span><span class="tablenav-pages-navspan button disabled" aria-hidden="true">&raquo;</span>`)
		}
		b.WriteString(`</span>`)
	}
	b.WriteString(`</div>`)
}

func renderCMSIndexBody(prefix string, ct ContentTypeSpec, items []ContentItem, statusFilter, search, csrfToken string) string {
	res := ContentListResult{Items: items, Total: len(items), Page: 1, PerPage: max(20, len(items)), TotalPages: 1, Counts: ContentStatusCounts{All: len(items)}}
	return renderCMSListV5Body(prefix, ct, res, ContentListQuery{ContentType: ct.Slug, Status: statusFilter, Search: search, Page: 1, PerPage: 20}, nil, nil, nil, true, true, true, csrfToken)
}

type cmsEditorViewExtras struct {
	CustomBlockTypes []string
	PreviewLinks     map[string]string
	ActiveDiff       *RevisionDiff
	Locales          []LocaleSpec
	ActiveLocale     string
	DefaultLocale    string
}

func renderCMSEditorBody(
	prefix string,
	ct ContentTypeSpec,
	item ContentItem,
	isCreate bool,
	revs []ContentRevision,
	terms []Term,
	media []MediaItem,
	verr *ValidationError,
	csrfToken string,
	extras ...cmsEditorViewExtras,
) string {
	var ext cmsEditorV5Extras
	if len(extras) > 0 {
		e := extras[0]
		ext.CustomBlockTypes = e.CustomBlockTypes
		ext.PreviewLinks = e.PreviewLinks
		ext.ActiveDiff = e.ActiveDiff
		ext.Locales = e.Locales
		ext.ActiveLocale = e.ActiveLocale
		ext.DefaultLocale = e.DefaultLocale
	}
	ext.CanPublish = true
	ext.FullscreenMode = true
	return renderCMSEditorV5Body(prefix, ct, item, isCreate, revs, terms, media, verr, csrfToken, ext)
}

func renderMediaLibraryBody(prefix string, items []MediaItem, search, csrfToken string) string {
	res := MediaListResult{Items: items, Total: len(items), Page: 1, PerPage: max(24, len(items)), TotalPages: 1}
	return renderMediaLibraryV5Body(prefix, res, MediaQuery{Search: search, Mode: "grid"}, nil, nil, true, csrfToken)
}

func renderTaxonomiesBody(prefix string, specs []TaxonomySpec, terms []Term, csrfToken string) string {
	active := "category"
	if len(specs) > 0 {
		active = specs[0].Slug
	}
	return renderTaxonomiesV5Body(prefix, specs, active, "", terms, map[string]int{}, nil, csrfToken)
}

func renderMenusBody(prefix string, menus []NavigationMenu, csrfToken string, metaBoxesHTML ...string) string {
	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Menus</h1><hr class="wp-header-end">`)
	b.WriteString(`<div id="col-container"><div id="col-left"><div class="col-wrap"><div class="form-wrap"><h2>Edit Menu Structure</h2>`)
	fmt.Fprintf(&b, `<form method="post" action="%s/menus" data-rg-menu-builder="true" data-rg-acf-form-scope="true">`, html.EscapeString(prefix))
	fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s">`, html.EscapeString(csrfToken))
	b.WriteString(`<div class="form-field"><label for="menu-loc">Display Location</label><input id="menu-loc" type="text" name="location" value="primary" required></div>`)
	b.WriteString(`<div class="form-field"><label for="menu-title">Menu Name</label><input id="menu-title" type="text" name="title" value="Primary Navigation" required></div>`)
	b.WriteString(`<div class="form-field"><label for="rg-menu-json">Menu Items JSON</label><textarea id="rg-menu-json" name="items_json" rows="6">[{"label":"Home","url":"/"},{"label":"Articles","url":"/blog"}]</textarea></div>`)
	if len(metaBoxesHTML) > 0 && metaBoxesHTML[0] != "" {
		b.WriteString(`<div class="metabox-holder rg-universal-metaboxes">`)
		b.WriteString(metaBoxesHTML[0])
		b.WriteString(`</div>`)
	}
	b.WriteString(`<p class="submit"><button type="submit" class="button button-primary">Save Menu</button></p></form></div></div></div>`)

	b.WriteString(`<div id="col-right"><div class="col-wrap"><table class="wp-list-table widefat fixed striped"><thead><tr><th scope="col">Location</th><th scope="col">Menu Name</th><th scope="col">Links</th><th scope="col">Updated</th></tr></thead><tbody>`)
	if len(menus) == 0 {
		b.WriteString(`<tr><td colspan="4">No navigation menus saved yet.</td></tr>`)
	}
	for _, m := range menus {
		fmt.Fprintf(&b, `<tr><td><code>%s</code></td><td><strong>%s</strong></td><td>%d</td><td>%s</td></tr>`,
			html.EscapeString(m.Location), html.EscapeString(m.Title), len(m.Items), html.EscapeString(m.UpdatedAt.Format(time.RFC3339)))
	}
	b.WriteString(`</tbody></table></div></div></div>`)
	return b.String()
}

func renderSettingsBody(prefix string, groups []SettingsGroup, values map[string]Record, verr *ValidationError, csrfToken string) string {
	return renderSettingsTabbedV5Body(prefix, groups, "general", values, verr, csrfToken)
}

func singularName(singular, plural string) string {
	if strings.TrimSpace(singular) != "" {
		return singular
	}
	if strings.HasSuffix(plural, "s") && len(plural) > 1 {
		return strings.TrimSuffix(plural, "s")
	}
	return plural
}

func parsePageInt(s string, def int) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n <= 0 {
		return def
	}
	return n
}

func renderThemesBody(prefix string, themes []ThemeSpec, activeThemeID string, sampleItems []ContentItem, previewBuilder func(cType, cID, themeID string) string, csrfToken string) string {
	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Themes</h1> `)
	fmt.Fprintf(&b, `<a class="page-title-action" href="%s/site-editor">Open Site Editor</a><hr class="wp-header-end">`, html.EscapeString(prefix))
	b.WriteString(`<div class="rg-grid-2">`)
	for _, th := range themes {
		isActive := th.ID == activeThemeID
		b.WriteString(`<div class="postbox"><div class="postbox-header">`)
		if isActive {
			fmt.Fprintf(&b, `<h2 class="hndle">Active: %s</h2>`, html.EscapeString(th.Title))
		} else {
			fmt.Fprintf(&b, `<h2 class="hndle">%s</h2>`, html.EscapeString(th.Title))
		}
		b.WriteString(`</div><div class="inside">`)
		fmt.Fprintf(&b, `<p>%s</p>`, html.EscapeString(th.Description))
		b.WriteString(`<div class="actions">`)
		if isActive {
			fmt.Fprintf(&b, `<a class="button button-primary" href="%s/site-editor?theme=%s">Customize</a> `,
				html.EscapeString(prefix), url.QueryEscape(th.ID))
		} else {
			fmt.Fprintf(&b, `<form method="post" action="%s/themes" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="theme_id" value="%s"><button type="submit" class="button button-primary">Activate</button></form> `,
				html.EscapeString(prefix), html.EscapeString(csrfToken), html.EscapeString(th.ID))
			fmt.Fprintf(&b, `<a class="button" href="%s/site-editor?theme=%s">Customize</a> `,
				html.EscapeString(prefix), url.QueryEscape(th.ID))
		}
		if len(sampleItems) > 0 && previewBuilder != nil {
			s0 := sampleItems[0]
			fmt.Fprintf(&b, `<a class="button" href="%s" target="_blank" rel="noopener">Live Preview</a>`,
				html.EscapeString(previewBuilder(s0.Type, s0.ID, th.ID)))
		}
		b.WriteString(`</div></div></div>`)
	}
	b.WriteString(`</div>`)
	return b.String()
}

func renderSignedPreviewHTML(prefix string, theme ThemeSpec, item ContentItem, rev int, allThemes []ThemeSpec, switcherLinks map[string]string) string {
	tone := theme.PaletteTone
	if tone == "" {
		tone = "light"
	}
	var b strings.Builder
	b.WriteString(`<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><meta name="color-scheme" content="light dark">`)
	fmt.Fprintf(&b, `<title>Preview: %s (%s)</title>`, html.EscapeString(item.Title), html.EscapeString(theme.Title))
	fmt.Fprintf(&b, `<link rel="stylesheet" href="%s/assets/admin.css">`, html.EscapeString(prefix))
	fmt.Fprintf(&b, `<link rel="stylesheet" href="%s/assets/public-theme.css?theme=%s">`, html.EscapeString(prefix), url.QueryEscape(theme.ID))
	b.WriteString(`</head>`)
	fmt.Fprintf(&b, `<body class="rg-preview-doc wp-block-theme-body" data-rg-theme="%s" data-raw-theme="%s" data-theme-id="%s">`, html.EscapeString(tone), html.EscapeString(tone), html.EscapeString(theme.ID))
	b.WriteString(`<header class="rg-preview-bar"><div>`)
	fmt.Fprintf(&b, `<strong>Preview</strong> &middot; Theme: %s &middot; v%d (%s)`, html.EscapeString(theme.Title), rev, html.EscapeString(string(item.Status)))
	b.WriteString(`</div><nav aria-label="Switch preview theme">`)
	for _, th := range allThemes {
		if href, ok := switcherLinks[th.ID]; ok {
			fmt.Fprintf(&b, `<a href="%s">%s</a>`, html.EscapeString(href), html.EscapeString(th.Title))
		}
	}
	b.WriteString(`</nav></header><main class="rg-preview-article">`)
	fmt.Fprintf(&b, `<h1>%s</h1>`, html.EscapeString(item.Title))
	if item.Excerpt != "" {
		fmt.Fprintf(&b, `<p><em>%s</em></p>`, html.EscapeString(item.Excerpt))
	}
	b.WriteString(item.RenderedHTML)
	b.WriteString(`</main></body></html>`)
	return b.String()
}

func renderFormsIndexBody(prefix string, forms []FormSpec, counts map[string]int, csrfToken string) string {
	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Forms</h1><hr class="wp-header-end">`)
	b.WriteString(`<div id="col-container"><div id="col-left"><div class="col-wrap"><div class="form-wrap"><h2>Add New Form</h2>`)
	fmt.Fprintf(&b, `<form method="post" action="%s/forms"><input type="hidden" name="_csrf" value="%s">`, html.EscapeString(prefix), html.EscapeString(csrfToken))
	b.WriteString(`<div class="form-field"><label for="fm-slug">Slug</label><input id="fm-slug" type="text" name="slug" placeholder="contact" required></div>`)
	b.WriteString(`<div class="form-field"><label for="fm-title">Title</label><input id="fm-title" type="text" name="title" placeholder="Contact Us" required></div>`)
	b.WriteString(`<div class="form-field"><label for="fm-fields">Fields JSON</label><textarea id="fm-fields" name="fields_json" rows="5">[{"name":"name","label":"Full Name","type":"text","required":true},{"name":"email","label":"Email","type":"email","required":true},{"name":"message","label":"Message","type":"textarea","required":true}]</textarea></div>`)
	b.WriteString(`<p class="submit"><button type="submit" class="button button-primary">Save Form</button></p></form></div></div></div>`)

	b.WriteString(`<div id="col-right"><div class="col-wrap"><table class="wp-list-table widefat fixed striped"><thead><tr><th scope="col" class="column-primary">Form</th><th scope="col">Endpoint</th><th scope="col">Submissions</th></tr></thead><tbody>`)
	if len(forms) == 0 {
		b.WriteString(`<tr><td colspan="3">No forms configured yet.</td></tr>`)
	}
	for _, fm := range forms {
		href := prefix + "/forms/" + url.PathEscape(fm.Slug)
		fmt.Fprintf(&b, `<tr><td class="column-primary"><strong><a class="row-title" href="%s">%s</a></strong><div class="row-actions"><span class="edit"><a href="%s">Inbox</a></span> | <span class="delete"><form method="post" action="%s/forms/%s/delete" class="inline-form"><input type="hidden" name="_csrf" value="%s"><button type="submit" class="button-link button-link-delete">Delete</button></form></span></div></td><td><code>/forms/%s</code></td><td>%d</td></tr>`,
			html.EscapeString(href), html.EscapeString(fm.Title), html.EscapeString(href), html.EscapeString(prefix), url.PathEscape(fm.Slug), html.EscapeString(csrfToken), html.EscapeString(fm.Slug), counts[fm.Slug])
	}
	b.WriteString(`</tbody></table></div></div></div>`)
	return b.String()
}

func renderFormSubmissionsBody(prefix string, form FormSpec, subs []FormSubmission, statusFilter, csrfToken string) string {
	var b strings.Builder
	fmt.Fprintf(&b, `<h1 class="wp-heading-inline">%s &mdash; Submissions</h1>`, html.EscapeString(form.Title))
	fmt.Fprintf(&b, `<a class="page-title-action" href="%s/forms">All Forms</a>`, html.EscapeString(prefix))
	fmt.Fprintf(&b, `<a class="page-title-action" href="%s/api/forms/%s/submissions/export.csv">Export CSV</a>`, html.EscapeString(prefix), url.PathEscape(form.Slug))
	b.WriteString(`<hr class="wp-header-end">`)
	b.WriteString(`<table class="wp-list-table widefat fixed striped"><thead><tr><th scope="col">ID</th><th scope="col">Status</th><th scope="col">Payload</th><th scope="col">Submitted</th><th scope="col">Actions</th></tr></thead><tbody>`)
	if len(subs) == 0 {
		b.WriteString(`<tr><td colspan="5">No submissions found.</td></tr>`)
	}
	for _, sb := range subs {
		var kv []string
		for k, v := range sb.Data {
			kv = append(kv, fmt.Sprintf("%s=%v", k, v))
		}
		slices.Sort(kv)
		fmt.Fprintf(&b, `<tr><td><code>%s</code></td><td>%s</td><td>%s</td><td>%s</td><td><form method="post" action="%s/forms/submissions/%s/status" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="status" value="reviewed"><button type="submit" class="button button-small">Mark Reviewed</button></form></td></tr>`,
			html.EscapeString(sb.ID), html.EscapeString(sb.Status), html.EscapeString(strings.Join(kv, "; ")), html.EscapeString(sb.CreatedAt.Format("2006-01-02 15:04")), html.EscapeString(prefix), url.PathEscape(sb.ID), html.EscapeString(csrfToken))
	}
	b.WriteString(`</tbody></table>`)
	return b.String()
}

func renderWebhooksBody(prefix string, hooks []WebhookEndpoint, csrfToken string) string {
	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Webhooks</h1>`)
	fmt.Fprintf(&b, `<form method="post" action="%s/webhooks/test/ping" class="inline-form"><input type="hidden" name="_csrf" value="%s"><button type="submit" class="page-title-action">Send Test Ping</button></form>`,
		html.EscapeString(prefix), html.EscapeString(csrfToken))
	b.WriteString(`<hr class="wp-header-end">`)
	b.WriteString(`<div id="col-container"><div id="col-left"><div class="col-wrap"><div class="form-wrap"><h2>Add Webhook Endpoint</h2>`)
	fmt.Fprintf(&b, `<form method="post" action="%s/webhooks"><input type="hidden" name="_csrf" value="%s">`, html.EscapeString(prefix), html.EscapeString(csrfToken))
	b.WriteString(`<div class="form-field"><label for="wh-name">Name</label><input id="wh-name" type="text" name="name" required></div>`)
	b.WriteString(`<div class="form-field"><label for="wh-url">Target URL</label><input id="wh-url" type="url" name="target_url" placeholder="https://hooks.example.com/cms" required></div>`)
	b.WriteString(`<div class="form-field"><label for="wh-sec">HMAC Secret</label><input id="wh-sec" type="text" name="secret" required></div>`)
	b.WriteString(`<div class="form-field"><label for="wh-ev">Events</label><input id="wh-ev" type="text" name="events" value="*"></div>`)
	b.WriteString(`<p class="submit"><button type="submit" class="button button-primary">Add Webhook</button></p></form></div></div></div>`)

	b.WriteString(`<div id="col-right"><div class="col-wrap"><table class="wp-list-table widefat fixed striped"><thead><tr><th scope="col">Name</th><th scope="col">Target URL</th><th scope="col">Events</th><th scope="col">Actions</th></tr></thead><tbody>`)
	if len(hooks) == 0 {
		b.WriteString(`<tr><td colspan="4">No webhooks registered.</td></tr>`)
	}
	for _, h := range hooks {
		fmt.Fprintf(&b, `<tr><td><strong>%s</strong></td><td><code>%s</code></td><td><code>%s</code></td><td><form method="post" action="%s/webhooks/%s/delete" class="inline-form"><input type="hidden" name="_csrf" value="%s"><button type="submit" class="button-link button-link-delete">Delete</button></form></td></tr>`,
			html.EscapeString(h.Name), html.EscapeString(h.TargetURL), html.EscapeString(strings.Join(h.Events, ",")), html.EscapeString(prefix), url.PathEscape(h.ID), html.EscapeString(csrfToken))
	}
	b.WriteString(`</tbody></table></div></div></div>`)
	return b.String()
}

func renderDeliveryConsoleBody(prefix, tenantID, mintedTok, csrfToken string) string {
	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Headless, Feeds &amp; Static Export</h1><hr class="wp-header-end">`)
	if mintedTok != "" {
		fmt.Fprintf(&b, `<div class="notice notice-success"><p><strong>Delivery Token:</strong> <code>%s</code></p></div>`, html.EscapeString(mintedTok))
	}
	b.WriteString(`<div class="rg-grid-2"><div class="postbox"><div class="postbox-header"><h2 class="hndle">Mint Read-Only Delivery Token</h2></div><div class="inside">`)
	fmt.Fprintf(&b, `<form method="post" action="%s/delivery-console"><input type="hidden" name="_csrf" value="%s">`, html.EscapeString(prefix), html.EscapeString(csrfToken))
	b.WriteString(`<p><label for="dlv-name">Consumer Name</label><br><input id="dlv-name" class="regular-text" type="text" name="name" value="Frontend Reader" required></p>`)
	b.WriteString(`<p><label for="dlv-types">Allowed Content Types</label><br><input id="dlv-types" class="regular-text" type="text" name="allowed_types" placeholder="post,page"></p>`)
	b.WriteString(`<p><button type="submit" class="button button-primary">Mint Token</button></p></form></div></div>`)

	b.WriteString(`<div class="postbox"><div class="postbox-header"><h2 class="hndle">Syndication Endpoints</h2></div><div class="inside"><ul>`)
	for _, ep := range []string{"/delivery/content?type=post", "/feeds/rss.xml", "/feeds/atom.xml", "/feeds/feed.json", "/sitemap.xml"} {
		fmt.Fprintf(&b, `<li><code>%s%s</code></li>`, html.EscapeString(prefix), ep)
	}
	b.WriteString(`</ul></div></div></div>`)
	return b.String()
}

func renderAnalyticsBody(prefix string, rep AnalyticsReport) string {
	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Privacy Analytics</h1><hr class="wp-header-end">`)
	b.WriteString(`<div class="rg-grid-2">`)
	b.WriteString(`<div class="postbox"><div class="postbox-header"><h2 class="hndle">Traffic &amp; Reading Summary</h2></div><div class="inside">`)
	fmt.Fprintf(&b, `<p><strong>Total Views:</strong> %d &middot; <strong>Unique Visitors:</strong> %d &middot; <strong>Read Completions:</strong> %d (%.1f%% completion rate)</p>`,
		rep.TotalViews, rep.TotalUniqueVisitors, rep.TotalReadCompletions, rep.CompletionRatePct)
	b.WriteString(`</div></div></div>`)
	b.WriteString(`<table class="wp-list-table widefat fixed striped"><thead><tr><th scope="col" class="column-primary">Content / Path</th><th scope="col">Views</th><th scope="col">Uniques</th><th scope="col">Completions</th><th scope="col">Avg Read (s)</th></tr></thead><tbody>`)
	if len(rep.TopPages) == 0 {
		b.WriteString(`<tr><td colspan="5">No analytics events recorded yet.</td></tr>`)
	}
	for _, row := range rep.TopPages {
		lbl := row.Title
		if lbl == "" {
			lbl = row.Path
		}
		avgSecs := int64(0)
		if row.Views > 0 {
			avgSecs = row.TotalReadSeconds / row.Views
		}
		fmt.Fprintf(&b, `<tr><td class="column-primary"><strong>%s</strong> <code>%s</code></td><td>%d</td><td>%d</td><td>%d</td><td>%ds</td></tr>`,
			html.EscapeString(lbl), html.EscapeString(row.Path), row.Views, row.UniqueVisitors, row.ReadCompletions, avgSecs)
	}
	b.WriteString(`</tbody></table>`)
	return b.String()
}
