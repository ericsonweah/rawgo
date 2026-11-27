package admin

import (
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

type uiBreadcrumb struct {
	Label string
	URL   string
}

type uiHelpTab struct {
	ID       string
	Title    string
	BodyHTML string
}

type dashboardV5Data struct {
	PostCounts      ContentStatusCounts
	PageCounts      ContentStatusCounts
	CommentCounts   CommentStatusCounts
	MediaCount      int
	UserCount       int
	ActiveTheme     ThemeSpec
	MyRecentDrafts  []ContentItem
	ScheduledSoon   []ContentItem
	RecentPublished []ContentItem
	RecentComments  []Comment
	SiteHealth      *SiteHealthReport
	CanEditPosts    bool
	CanModerateCmts bool
	HiddenWidgets   []string
}

type cmsEditorV5Extras struct {
	CustomBlockTypes []string
	PreviewLinks     map[string]string
	DirectPreviewURL string
	ActiveDiff       *RevisionDiff
	Locales          []LocaleSpec
	ActiveLocale     string
	DefaultLocale    string
	Autosave         *ContentAutosave
	Conflict         *EditConflictError
	Authors          []UserAccount
	ParentOptions    []ContentItem
	CanPublish       bool
	CanEditOthers    bool
	AutosaveSec      int
	SiteBaseURL      string
}

func renderV5SidebarNavHTML(ctx uiLayoutContext, navIDPrefix string) string {
	var b strings.Builder
	escPrefix := html.EscapeString(ctx.Prefix)

	writeSubItem := func(href, label string, active bool) {
		b.WriteString("            <li><a class=\"rg-subnav-link\" href=\"")
		b.WriteString(html.EscapeString(href))
		b.WriteString("\"")
		if active {
			b.WriteString(" aria-current=\"page\"")
		}
		b.WriteString(">")
		b.WriteString(html.EscapeString(label))
		b.WriteString("</a></li>\n")
	}

	// 1. Dashboard
	b.WriteString("      <div class=\"rg-nav-group\">\n        <p class=\"rg-nav-section-title\">Overview</p>\n        <ul class=\"rg-nav-list\">\n")
	dashActive := ctx.ActiveNav == "dashboard" || ctx.ActiveNav == "analytics"
	writeNavItem(&b, ctx.Prefix, "Dashboard", ctx.ActiveNav == "dashboard")
	if ctx.EnableCMS && dashActive {
		b.WriteString("          <li><ul class=\"rg-subnav-list\">\n")
		writeSubItem(ctx.Prefix, "Home", ctx.ActiveNav == "dashboard")
		writeSubItem(ctx.Prefix+"/analytics", "Privacy Analytics", ctx.ActiveNav == "analytics")
		b.WriteString("          </ul></li>\n")
	} else if ctx.EnableCMS {
		writeNavItem(&b, ctx.Prefix+"/analytics", "Privacy Analytics", ctx.ActiveNav == "analytics")
	}
	b.WriteString("        </ul>\n      </div>\n")

	// 2. WordPress-ordered Editorial & Content section
	if ctx.EnableCMS {
		b.WriteString("      <div class=\"rg-nav-group\">\n        <p class=\"rg-nav-section-title\">Editorial &amp; Content</p>\n        <ul class=\"rg-nav-list\">\n")

		var hasPost, hasPage bool
		var customTypes []ContentTypeSpec
		for _, ct := range ctx.ContentDefs {
			switch ct.Slug {
			case "post":
				hasPost = true
			case "page":
				hasPage = true
			default:
				customTypes = append(customTypes, ct)
			}
		}

		if hasPost && ctx.CanEditPosts {
			postGroupActive := ctx.ActiveNav == "cms:post" || ctx.ActiveNav == "taxonomies" || strings.HasPrefix(ctx.ActiveNav, "taxonomy:")
			writeNavItem(&b, ctx.Prefix+"/cms/post", "Posts", ctx.ActiveNav == "cms:post")
			if postGroupActive {
				b.WriteString("          <li><ul class=\"rg-subnav-list\">\n")
				writeSubItem(ctx.Prefix+"/cms/post", "All Posts", ctx.ActiveNav == "cms:post")
				writeSubItem(ctx.Prefix+"/cms/post/new", "Add New Post", false)
				if ctx.CanManageCats {
					writeSubItem(ctx.Prefix+"/taxonomies?taxonomy=category", "Categories", ctx.ActiveNav == "taxonomy:category")
					writeSubItem(ctx.Prefix+"/taxonomies?taxonomy=tag", "Tags", ctx.ActiveNav == "taxonomy:tag")
				}
				b.WriteString("          </ul></li>\n")
			}
		}

		if ctx.CanUploadFiles {
			writeNavItem(&b, ctx.Prefix+"/media", "Media Library", ctx.ActiveNav == "media")
			if ctx.ActiveNav == "media" {
				b.WriteString("          <li><ul class=\"rg-subnav-list\">\n")
				writeSubItem(ctx.Prefix+"/media", "Library", true)
				writeSubItem(ctx.Prefix+"/media#upload-asset", "Add New Media File", false)
				b.WriteString("          </ul></li>\n")
			}
		}

		if hasPage && ctx.CanEditPages {
			writeNavItem(&b, ctx.Prefix+"/cms/page", "Pages", ctx.ActiveNav == "cms:page")
			if ctx.ActiveNav == "cms:page" {
				b.WriteString("          <li><ul class=\"rg-subnav-list\">\n")
				writeSubItem(ctx.Prefix+"/cms/page", "All Pages", true)
				writeSubItem(ctx.Prefix+"/cms/page/new", "Add New Page", false)
				b.WriteString("          </ul></li>\n")
			}
		}

		for _, ct := range customTypes {
			if ctx.CanEditPosts {
				writeNavItem(&b, ctx.Prefix+"/cms/"+ct.Slug, ct.Title, ctx.ActiveNav == "cms:"+ct.Slug)
			}
		}

		if ctx.CanModerateCmts {
			b.WriteString("          <li><a class=\"rg-nav-link\" href=\"" + escPrefix + "/comments\"")
			if ctx.ActiveNav == "comments" {
				b.WriteString(" aria-current=\"page\"")
			}
			b.WriteString("><span>Comments</span>")
			if ctx.PendingComments > 0 {
				fmt.Fprintf(&b, "<span class=\"rg-badge rg-badge-warning\" aria-label=\"%d pending comments\">%d</span>", ctx.PendingComments, ctx.PendingComments)
			}
			b.WriteString("</a></li>\n")
		}

		if ctx.CanManageCats && !hasPost {
			writeNavItem(&b, ctx.Prefix+"/taxonomies", "Taxonomies", ctx.ActiveNav == "taxonomies")
		}
		b.WriteString("        </ul>\n      </div>\n")

		// 3. Appearance (Preserved Themes & Menus)
		if ctx.CanThemeOpts {
			b.WriteString("      <div class=\"rg-nav-group\">\n        <p class=\"rg-nav-section-title\">Appearance</p>\n        <ul class=\"rg-nav-list\">\n")
			writeNavItem(&b, ctx.Prefix+"/themes", "Themes & Preview", ctx.ActiveNav == "themes")
			writeNavItem(&b, ctx.Prefix+"/menus", "Navigation Menus", ctx.ActiveNav == "menus")
			b.WriteString("        </ul>\n      </div>\n")
		}
	}

	// 4. Users & Permissions
	b.WriteString("      <div class=\"rg-nav-group\">\n        <p class=\"rg-nav-section-title\">Users &amp; Access</p>\n        <ul class=\"rg-nav-list\">\n")
	if ctx.CanListUsers {
		usersActive := ctx.ActiveNav == "users" || ctx.ActiveNav == "roles" || ctx.ActiveNav == "profile"
		writeNavItem(&b, ctx.Prefix+"/users", "Users", ctx.ActiveNav == "users")
		if usersActive {
			b.WriteString("          <li><ul class=\"rg-subnav-list\">\n")
			writeSubItem(ctx.Prefix+"/users", "All Users", ctx.ActiveNav == "users")
			writeSubItem(ctx.Prefix+"/users/new", "Add New User", false)
			writeSubItem(ctx.Prefix+"/roles", "Roles & Capabilities", ctx.ActiveNav == "roles")
			writeSubItem(ctx.Prefix+"/profile", "Profile", ctx.ActiveNav == "profile")
			b.WriteString("          </ul></li>\n")
		}
	} else {
		writeNavItem(&b, ctx.Prefix+"/profile", "Your Profile", ctx.ActiveNav == "profile")
	}
	b.WriteString("        </ul>\n      </div>\n")

	// 5. Back-Office Resources
	if len(ctx.Resources) > 0 {
		b.WriteString("      <div class=\"rg-nav-group\">\n        <p class=\"rg-nav-section-title\">Back-Office Resources</p>\n        <ul class=\"rg-nav-list\">\n")
		for _, res := range ctx.Resources {
			writeNavItem(&b, ctx.Prefix+"/resources/"+res.Slug, res.Title, ctx.ActiveNav == "resource:"+res.Slug)
		}
		b.WriteString("        </ul>\n      </div>\n")
	}

	// 6. Tools, Settings & Governance
	if ctx.CanManageOpts || ctx.CanTools {
		b.WriteString("      <div class=\"rg-nav-group\">\n        <p class=\"rg-nav-section-title\">Tools &amp; Governance</p>\n        <ul class=\"rg-nav-list\">\n")
		if ctx.CanTools {
			toolsActive := strings.HasPrefix(ctx.ActiveNav, "tools")
			writeNavItem(&b, ctx.Prefix+"/tools", "Tools", toolsActive)
			if toolsActive {
				b.WriteString("          <li><ul class=\"rg-subnav-list\">\n")
				writeSubItem(ctx.Prefix+"/tools", "Available Tools", ctx.ActiveNav == "tools")
				writeSubItem(ctx.Prefix+"/tools/import", "Import", ctx.ActiveNav == "tools:import")
				writeSubItem(ctx.Prefix+"/tools/export", "Export", ctx.ActiveNav == "tools:export")
				writeSubItem(ctx.Prefix+"/tools/site-health", "Site Health", ctx.ActiveNav == "tools:site-health")
				b.WriteString("          </ul></li>\n")
			}
		}
		if ctx.EnableCMS && ctx.CanManageOpts {
			writeNavItem(&b, ctx.Prefix+"/forms", "Forms & Submissions", ctx.ActiveNav == "forms")
			writeNavItem(&b, ctx.Prefix+"/delivery-console", "Headless, Feeds & Export", ctx.ActiveNav == "delivery")
		}
		if ctx.CanManageOpts {
			writeNavItem(&b, ctx.Prefix+"/webhooks", "Webhooks", ctx.ActiveNav == "webhooks")
			writeNavItem(&b, ctx.Prefix+"/settings", "Settings", strings.HasPrefix(ctx.ActiveNav, "settings"))
			if strings.HasPrefix(ctx.ActiveNav, "settings") {
				b.WriteString("          <li><ul class=\"rg-subnav-list\">\n")
				writeSubItem(ctx.Prefix+"/settings?group=general", "General", ctx.ActiveNav == "settings:general" || ctx.ActiveNav == "settings")
				if ctx.EnableCMS {
					writeSubItem(ctx.Prefix+"/settings?group=writing", "Writing", ctx.ActiveNav == "settings:writing")
					writeSubItem(ctx.Prefix+"/settings?group=reading", "Reading", ctx.ActiveNav == "settings:reading")
					writeSubItem(ctx.Prefix+"/settings?group=discussion", "Discussion", ctx.ActiveNav == "settings:discussion")
					writeSubItem(ctx.Prefix+"/settings?group=media", "Media", ctx.ActiveNav == "settings:media")
					writeSubItem(ctx.Prefix+"/settings?group=permalinks", "Permalinks", ctx.ActiveNav == "settings:permalinks")
				}
				b.WriteString("          </ul></li>\n")
			}
		}
		if ctx.CanTools {
			writeNavItem(&b, ctx.Prefix+"/audit", "Audit Trail", ctx.ActiveNav == "audit")
		}
		b.WriteString("        </ul>\n      </div>\n")
	}

	_ = navIDPrefix
	return b.String()
}

func renderBreadcrumbsAndScreenMetaHTML(ctx uiLayoutContext) string {
	var b strings.Builder
	escPrefix := html.EscapeString(ctx.Prefix)

	b.WriteString("        <div class=\"rg-screen-bar\">\n")
	if len(ctx.Breadcrumbs) > 0 {
		b.WriteString("          <nav class=\"rg-breadcrumbs\" aria-label=\"Breadcrumb\"><ol>\n")
		for i, bc := range ctx.Breadcrumbs {
			isLast := i == len(ctx.Breadcrumbs)-1
			if isLast || bc.URL == "" {
				fmt.Fprintf(&b, "            <li aria-current=\"page\">%s</li>\n", html.EscapeString(bc.Label))
			} else {
				fmt.Fprintf(&b, "            <li><a href=%q>%s</a></li>\n", html.EscapeString(bc.URL), html.EscapeString(bc.Label))
			}
		}
		b.WriteString("          </ol></nav>\n")
	} else {
		b.WriteString("          <div></div>\n")
	}

	b.WriteString("          <div class=\"rg-screen-drawers\">\n")
	if ctx.ScreenKey != "" {
		sv := ctx.UserPrefs.Screens[ctx.ScreenKey]
		perPage := sv.PerPage
		if perPage <= 0 {
			perPage = 20
		}
		b.WriteString("            <details class=\"rg-screen-details\">\n")
		b.WriteString("              <summary class=\"rg-btn rg-btn-sm\">Screen Options</summary>\n")
		fmt.Fprintf(&b, "              <form class=\"rg-screen-panel rg-card\" method=\"post\" action=\"%s/preferences\">\n", escPrefix)
		fmt.Fprintf(&b, "                <input type=\"hidden\" name=\"_csrf\" value=%q>\n", html.EscapeString(ctx.CSRFToken))
		fmt.Fprintf(&b, "                <input type=\"hidden\" name=\"screen_key\" value=%q>\n", html.EscapeString(ctx.ScreenKey))
		fmt.Fprintf(&b, "                <input type=\"hidden\" name=\"return_to\" value=%q>\n", html.EscapeString(ctx.CurrentURL))

		if len(ctx.ScreenColumns) > 0 {
			b.WriteString("                <fieldset class=\"rg-field\"><legend class=\"rg-label\">Visible Columns</legend><div class=\"rg-inline-form\">\n")
			for _, col := range ctx.ScreenColumns {
				chk := " checked"
				if slices.Contains(sv.HiddenColumns, col.Value) {
					chk = ""
				}
				fmt.Fprintf(&b, "                  <label class=\"rg-inline-form\"><input type=\"checkbox\" name=\"visible_columns\" value=%q%s> %s</label>\n",
					html.EscapeString(col.Value), chk, html.EscapeString(col.Label))
			}
			for _, col := range ctx.ScreenColumns {
				fmt.Fprintf(&b, "                  <input type=\"hidden\" name=\"all_columns\" value=%q>\n", html.EscapeString(col.Value))
			}
			b.WriteString("                </div></fieldset>\n")
		}

		if len(ctx.ScreenWidgets) > 0 {
			b.WriteString("                <fieldset class=\"rg-field\"><legend class=\"rg-label\">Dashboard Widgets</legend><div class=\"rg-inline-form\">\n")
			for _, wd := range ctx.ScreenWidgets {
				chk := " checked"
				if slices.Contains(sv.HiddenWidgets, wd.Value) {
					chk = ""
				}
				fmt.Fprintf(&b, "                  <label class=\"rg-inline-form\"><input type=\"checkbox\" name=\"visible_widgets\" value=%q%s> %s</label>\n",
					html.EscapeString(wd.Value), chk, html.EscapeString(wd.Label))
			}
			for _, wd := range ctx.ScreenWidgets {
				fmt.Fprintf(&b, "                  <input type=\"hidden\" name=\"all_widgets\" value=%q>\n", html.EscapeString(wd.Value))
			}
			b.WriteString("                </div></fieldset>\n")
		}

		b.WriteString("                <div class=\"rg-inline-form\">\n")
		if len(ctx.ScreenWidgets) == 0 {
			fmt.Fprintf(&b, "                  <label class=\"rg-inline-form\" for=\"so-per-page\">Items per page <input id=\"so-per-page\" class=\"rg-input rg-input-narrow\" type=\"number\" min=\"1\" max=\"200\" name=\"per_page\" value=\"%d\"></label>\n", perPage)
		}
		selComf := " selected"
		selComp := ""
		if ctx.UserPrefs.ListDensity == "compact" {
			selComf = ""
			selComp = " selected"
		}
		fmt.Fprintf(&b, "                  <label class=\"rg-inline-form\" for=\"so-density\">View mode <select id=\"so-density\" class=\"rg-select\" name=\"density\"><option value=\"comfortable\"%s>Comfortable</option><option value=\"compact\"%s>Compact</option></select></label>\n", selComf, selComp)
		b.WriteString("                  <button class=\"rg-btn rg-btn-sm rg-btn-primary\" type=\"submit\">Apply</button>\n")
		b.WriteString("                </div>\n              </form>\n            </details>\n")
	}

	helpTabs := ctx.HelpTabs
	if len(helpTabs) == 0 {
		helpTabs = []uiHelpTab{
			{
				ID:       "shortcuts",
				Title:    "Keyboard & Navigation",
				BodyHTML: "<p class=\"rg-help\">Press <code>Cmd/Ctrl+K</code> from anywhere to launch the Command Palette, <code>Cmd/Ctrl+S</code> inside Block Studio to save, and <code>Alt+ArrowUp/Down</code> to reorder content blocks.</p>",
			},
		}
	}
	b.WriteString("            <details class=\"rg-screen-details\">\n")
	b.WriteString("              <summary class=\"rg-btn rg-btn-sm\">Help</summary>\n")
	b.WriteString("              <div class=\"rg-screen-panel rg-card\">\n")
	for _, ht := range helpTabs {
		fmt.Fprintf(&b, "                <h3 class=\"rg-card-title\">%s</h3>\n                %s\n", html.EscapeString(ht.Title), ht.BodyHTML)
	}
	b.WriteString("              </div>\n            </details>\n")
	b.WriteString("          </div>\n        </div>\n")
	return b.String()
}

func renderDashboardV5Body(prefix string, widgets []WidgetData, searchHits []SearchHit, audits []AuditEntry, query, csrfToken string, d dashboardV5Data) string {
	var b strings.Builder
	escPrefix := html.EscapeString(prefix)
	hidden := func(id string) bool {
		return slices.Contains(d.HiddenWidgets, id)
	}

	b.WriteString("<div class=\"rg-page-header\"><div><h1 class=\"rg-page-title\">Control Plane Dashboard</h1><p class=\"rg-subtitle\">WordPress-familiar editorial workspace, application back-office, and mandatory audit trail.</p></div>")
	if d.CanEditPosts {
		fmt.Fprintf(&b, "<div class=\"rg-inline-form\"><a class=\"rg-btn rg-btn-primary\" href=\"%s/cms/post/new\">+ Write New Post</a></div>", escPrefix)
	}
	b.WriteString("</div>\n")

	if query != "" {
		b.WriteString("<section class=\"rg-card\" aria-labelledby=\"search-results-heading\">\n")
		fmt.Fprintf(&b, "<h2 id=\"search-results-heading\" class=\"rg-card-title\">Search Results for %q (%d)</h2>\n", html.EscapeString(query), len(searchHits))
		if len(searchHits) == 0 {
			b.WriteString("<p class=\"rg-help\">No matching items found.</p>\n")
		} else {
			b.WriteString("<ul class=\"rg-cmd-results\" role=\"list\">\n")
			for _, h := range searchHits {
				fmt.Fprintf(&b, "<li class=\"rg-cmd-item\"><a href=%q><span>%s <small class=\"rg-help\">%s</small></span><span class=\"rg-badge\">%s</span></a></li>\n",
					html.EscapeString(h.URL), html.EscapeString(h.Title), html.EscapeString(h.Subtitle), html.EscapeString(h.Kind))
			}
			b.WriteString("</ul>\n")
		}
		b.WriteString("</section>\n")
	}

	// WordPress-familiar 2-column Dashboard Overview grid
	b.WriteString("<div class=\"rg-grid-2col\">\n<div>\n")

	if !hidden("at_a_glance") {
		b.WriteString("<section class=\"rg-card\" aria-labelledby=\"dash-glance-heading\">\n")
		b.WriteString("  <h2 id=\"dash-glance-heading\" class=\"rg-card-title\">At a Glance</h2>\n")
		b.WriteString("  <ul class=\"rg-glance-grid\" role=\"list\">\n")
		fmt.Fprintf(&b, "    <li><a href=\"%s/cms/post\"><strong>%d</strong> Posts</a> <span class=\"rg-help\">(%d published, %d drafts)</span></li>\n",
			escPrefix, d.PostCounts.All, d.PostCounts.Published, d.PostCounts.Draft)
		fmt.Fprintf(&b, "    <li><a href=\"%s/cms/page\"><strong>%d</strong> Pages</a> <span class=\"rg-help\">(%d published)</span></li>\n",
			escPrefix, d.PageCounts.All, d.PageCounts.Published)
		fmt.Fprintf(&b, "    <li><a href=\"%s/comments\"><strong>%d</strong> Comments</a> <span class=\"rg-badge rg-badge-warning\">%d in moderation</span></li>\n",
			escPrefix, d.CommentCounts.All, d.CommentCounts.Pending)
		fmt.Fprintf(&b, "    <li><a href=\"%s/media\"><strong>%d</strong> Media Assets</a></li>\n", escPrefix, d.MediaCount)
		if d.UserCount > 0 {
			fmt.Fprintf(&b, "    <li><a href=\"%s/users\"><strong>%d</strong> User Accounts</a></li>\n", escPrefix, d.UserCount)
		}
		b.WriteString("  </ul>\n")
		fmt.Fprintf(&b, "  <p class=\"rg-help\">RawGo Admin <code>%s</code> running <strong>%s</strong> theme with zero third-party dependencies.</p>\n",
			html.EscapeString(Version), html.EscapeString(d.ActiveTheme.Title))
		b.WriteString("</section>\n")
	}

	if !hidden("site_health") && d.SiteHealth != nil {
		tone := "success"
		label := "Good"
		if d.SiteHealth.CriticalCount > 0 {
			tone = "danger"
			label = fmt.Sprintf("%d Critical", d.SiteHealth.CriticalCount)
		} else if d.SiteHealth.RecommendedCount > 0 {
			tone = "warning"
			label = fmt.Sprintf("%d Recommended", d.SiteHealth.RecommendedCount)
		}
		b.WriteString("<section class=\"rg-card\" aria-labelledby=\"dash-health-heading\">\n")
		fmt.Fprintf(&b, "  <div class=\"rg-toolbar\"><h2 id=\"dash-health-heading\" class=\"rg-card-title\">Site Health Status</h2><span class=\"rg-badge rg-badge-%s\">%s</span></div>\n", tone, html.EscapeString(label))
		fmt.Fprintf(&b, "  <p class=\"rg-help\">%d passed checks · %d recommended improvements · <a href=\"%s/tools/site-health\">Inspect Site Health &amp; System Info</a></p>\n",
			d.SiteHealth.PassedCount, d.SiteHealth.RecommendedCount, escPrefix)
		b.WriteString("</section>\n")
	}

	if !hidden("activity") {
		b.WriteString("<section class=\"rg-card\" aria-labelledby=\"dash-activity-heading\">\n")
		b.WriteString("  <div class=\"rg-toolbar\"><h2 id=\"dash-activity-heading\" class=\"rg-card-title\">Activity</h2>")
		if len(d.ScheduledSoon) > 0 && d.CanEditPosts {
			fmt.Fprintf(&b, "<form method=\"post\" action=\"%s/cms-publish-scheduled\"><input type=\"hidden\" name=\"_csrf\" value=%q><button class=\"rg-btn rg-btn-sm\" type=\"submit\">Publish Due Now</button></form>",
				escPrefix, html.EscapeString(csrfToken))
		}
		b.WriteString("</div>\n")

		if len(d.ScheduledSoon) > 0 {
			b.WriteString("  <h3 class=\"rg-label\">Publishing Soon</h3><ul class=\"rg-activity-list\" role=\"list\">\n")
			for _, it := range d.ScheduledSoon {
				ts := ""
				if it.PublishAt != nil {
					ts = it.PublishAt.UTC().Format("2006-01-02 15:04 UTC")
				}
				fmt.Fprintf(&b, "    <li><span class=\"rg-help\">%s</span> — <a href=\"%s/cms/%s/%s\">%s</a></li>\n",
					html.EscapeString(ts), escPrefix, html.EscapeString(it.Type), html.EscapeString(url.PathEscape(it.ID)), html.EscapeString(it.Title))
			}
			b.WriteString("  </ul>\n")
		}

		b.WriteString("  <h3 class=\"rg-label\">Recently Published</h3>\n")
		if len(d.RecentPublished) == 0 {
			b.WriteString("  <p class=\"rg-help\">No published content yet.</p>\n")
		} else {
			b.WriteString("  <ul class=\"rg-activity-list\" role=\"list\">\n")
			for _, it := range d.RecentPublished {
				pubAt := it.UpdatedAt
				if it.PublishedAt != nil {
					pubAt = *it.PublishedAt
				}
				fmt.Fprintf(&b, "    <li><span class=\"rg-help\">%s</span> — <a href=\"%s/cms/%s/%s\">%s</a> <span class=\"rg-badge\">%s</span></li>\n",
					html.EscapeString(pubAt.UTC().Format("2006-01-02 15:04")), escPrefix, html.EscapeString(it.Type), html.EscapeString(url.PathEscape(it.ID)), html.EscapeString(it.Title), html.EscapeString(it.Type))
			}
			b.WriteString("  </ul>\n")
		}

		if len(d.RecentComments) > 0 {
			b.WriteString("  <h3 class=\"rg-label\">Recent Comments &amp; Moderation</h3><ul class=\"rg-activity-list\" role=\"list\">\n")
			for _, cmt := range d.RecentComments {
				b.WriteString("    <li class=\"rg-block-card\"><div>")
				fmt.Fprintf(&b, "From <strong>%s</strong> on <a href=\"%s/cms/%s/%s\">%s</a> <span class=\"rg-badge rg-badge-%s\">%s</span><p class=\"rg-help\">%s</p></div>",
					html.EscapeString(cmt.AuthorName), escPrefix, html.EscapeString(cmt.ContentType), html.EscapeString(url.PathEscape(cmt.ContentID)),
					html.EscapeString(cmt.ContentTitle), html.EscapeString(cmt.Status), html.EscapeString(cmt.Status), html.EscapeString(truncateRunes(cmt.Body, 140)))
				if d.CanModerateCmts {
					b.WriteString("<div class=\"rg-inline-form\">")
					if cmt.Status != "approved" {
						fmt.Fprintf(&b, "<form method=\"post\" action=\"%s/comments/%s/moderate\"><input type=\"hidden\" name=\"_csrf\" value=%q><input type=\"hidden\" name=\"action\" value=\"approve\"><input type=\"hidden\" name=\"return_to\" value=%q><button class=\"rg-btn rg-btn-sm rg-btn-primary\" type=\"submit\">Approve</button></form>",
							escPrefix, html.EscapeString(url.PathEscape(cmt.ID)), html.EscapeString(csrfToken), escPrefix)
					} else {
						fmt.Fprintf(&b, "<form method=\"post\" action=\"%s/comments/%s/moderate\"><input type=\"hidden\" name=\"_csrf\" value=%q><input type=\"hidden\" name=\"action\" value=\"unapprove\"><input type=\"hidden\" name=\"return_to\" value=%q><button class=\"rg-btn rg-btn-sm\" type=\"submit\">Unapprove</button></form>",
							escPrefix, html.EscapeString(url.PathEscape(cmt.ID)), html.EscapeString(csrfToken), escPrefix)
					}
					fmt.Fprintf(&b, "<form method=\"post\" action=\"%s/comments/%s/moderate\"><input type=\"hidden\" name=\"_csrf\" value=%q><input type=\"hidden\" name=\"action\" value=\"spam\"><input type=\"hidden\" name=\"return_to\" value=%q><button class=\"rg-btn rg-btn-sm\" type=\"submit\">Spam</button></form>",
						escPrefix, html.EscapeString(url.PathEscape(cmt.ID)), html.EscapeString(csrfToken), escPrefix)
					fmt.Fprintf(&b, "<form method=\"post\" action=\"%s/comments/%s/moderate\"><input type=\"hidden\" name=\"_csrf\" value=%q><input type=\"hidden\" name=\"action\" value=\"trash\"><input type=\"hidden\" name=\"return_to\" value=%q><button class=\"rg-btn rg-btn-sm rg-btn-danger\" type=\"submit\">Trash</button></form>",
						escPrefix, html.EscapeString(url.PathEscape(cmt.ID)), html.EscapeString(csrfToken), escPrefix)
					b.WriteString("</div>")
				}
				b.WriteString("</li>\n")
			}
			b.WriteString("  </ul>\n")
		}
		b.WriteString("</section>\n")
	}

	b.WriteString("</div>\n<div>\n")

	if !hidden("quick_draft") && d.CanEditPosts {
		b.WriteString("<section class=\"rg-card\" aria-labelledby=\"dash-qdraft-heading\">\n")
		b.WriteString("  <h2 id=\"dash-qdraft-heading\" class=\"rg-card-title\">Quick Draft</h2>\n")
		fmt.Fprintf(&b, "  <form method=\"post\" action=\"%s/dashboard/quick-draft\">\n", escPrefix)
		fmt.Fprintf(&b, "    <input type=\"hidden\" name=\"_csrf\" value=%q>\n", html.EscapeString(csrfToken))
		b.WriteString("    <div class=\"rg-field\"><label class=\"rg-label\" for=\"qd-title\">Title *</label><input id=\"qd-title\" class=\"rg-input\" type=\"text\" name=\"title\" placeholder=\"What's on your mind?\" required></div>\n")
		b.WriteString("    <div class=\"rg-field\"><label class=\"rg-label\" for=\"qd-content\">Content</label><textarea id=\"qd-content\" class=\"rg-textarea\" name=\"content\" rows=\"3\" placeholder=\"Capture an idea, outline, or note...\"></textarea></div>\n")
		b.WriteString("    <button class=\"rg-btn rg-btn-primary\" type=\"submit\">Save Draft</button>\n")
		b.WriteString("  </form>\n")
		if len(d.MyRecentDrafts) > 0 {
			b.WriteString("  <hr><h3 class=\"rg-label\">Your Recent Drafts</h3><ul class=\"rg-activity-list\" role=\"list\">\n")
			for _, dr := range d.MyRecentDrafts {
				fmt.Fprintf(&b, "    <li><a href=\"%s/cms/%s/%s\"><strong>%s</strong></a> <span class=\"rg-help\">(%s)</span></li>\n",
					escPrefix, html.EscapeString(dr.Type), html.EscapeString(url.PathEscape(dr.ID)), html.EscapeString(dr.Title), html.EscapeString(dr.UpdatedAt.UTC().Format("Jan 2, 15:04")))
			}
			b.WriteString("  </ul>\n")
		}
		b.WriteString("</section>\n")
	}

	if !hidden("kpi_cards") && len(widgets) > 0 {
		b.WriteString("<section class=\"rg-grid-kpi\" aria-label=\"Key metrics\">\n")
		for _, wd := range widgets {
			b.WriteString("<article class=\"rg-card\">\n")
			fmt.Fprintf(&b, "  <h2 class=\"rg-card-title\">%s</h2>\n", html.EscapeString(wd.Title))
			if wd.Value != "" {
				fmt.Fprintf(&b, "  <div class=\"rg-kpi-value\">%s</div>\n", html.EscapeString(wd.Value))
			}
			if wd.Delta != "" {
				tone := wd.Tone
				if tone == "" {
					tone = "info"
				}
				fmt.Fprintf(&b, "  <span class=\"rg-badge rg-badge-%s\">%s</span>\n", html.EscapeString(tone), html.EscapeString(wd.Delta))
			}
			if wd.Subtitle != "" {
				fmt.Fprintf(&b, "  <p class=\"rg-help\">%s</p>\n", html.EscapeString(wd.Subtitle))
			}
			if len(wd.Series) > 0 {
				b.WriteString("  <div>")
				b.WriteString(renderSparklineSVG(wd.Title, wd.Series))
				b.WriteString("</div>\n")
			}
			b.WriteString("</article>\n")
		}
		b.WriteString("</section>\n")
	}

	b.WriteString("</div>\n</div>\n")

	if !hidden("recent_audit") {
		b.WriteString("<section class=\"rg-card\" aria-labelledby=\"recent-audit-heading\">\n")
		b.WriteString("  <div class=\"rg-toolbar\"><h2 id=\"recent-audit-heading\" class=\"rg-card-title\">Recent Audited Activity</h2>")
		fmt.Fprintf(&b, "<a class=\"rg-btn rg-btn-sm\" href=\"%s/audit\">View Full Audit Log</a></div>\n", escPrefix)
		b.WriteString(renderAuditTableHTML(audits))
		b.WriteString("</section>\n")
	}
	return b.String()
}

func truncateRunes(s string, maxLen int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= maxLen {
		return string(r)
	}
	return string(r[:maxLen]) + "…"
}

func buildCMSListURL(base string, q ContentListQuery, overrides map[string]string) string {
	vals := url.Values{}
	if q.Status != "" {
		vals.Set("status", q.Status)
	}
	if q.Search != "" {
		vals.Set("q", q.Search)
	}
	if q.AuthorID != "" {
		vals.Set("author", q.AuthorID)
	}
	if q.TermID != "" {
		vals.Set("term", q.TermID)
	}
	if q.Month != "" {
		vals.Set("month", q.Month)
	}
	if q.SortField != "" {
		vals.Set("sort", q.SortField)
		if q.SortDesc {
			vals.Set("dir", "desc")
		} else {
			vals.Set("dir", "asc")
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

func renderCMSListV5Body(
	prefix string,
	ct ContentTypeSpec,
	res ContentListResult,
	q ContentListQuery,
	terms []Term,
	authors []UserAccount,
	hiddenCols []string,
	canCreate bool,
	canPublish bool,
	canDeleteOthers bool,
	csrfToken string,
) string {
	var b strings.Builder
	escPrefix := html.EscapeString(prefix)
	cmsBase := fmt.Sprintf("%s/cms/%s", escPrefix, html.EscapeString(ct.Slug))
	sing := singularName(ct.SingularTitle, ct.Title)
	isColHidden := func(c string) bool { return slices.Contains(hiddenCols, c) }

	termByID := make(map[string]Term, len(terms))
	for _, t := range terms {
		termByID[t.ID] = t
	}

	b.WriteString("<div class=\"rg-page-header\"><div>")
	fmt.Fprintf(&b, "<h1 class=\"rg-page-title\">%s</h1><p class=\"rg-subtitle\">Manage %s with WordPress-style status views, inline Quick Edit, Bulk Edit, revisions, and safe Trash recovery.</p></div>",
		html.EscapeString(ct.Title), strings.ToLower(html.EscapeString(ct.Title)))
	b.WriteString("<div class=\"rg-inline-form\">")
	if canPublish {
		fmt.Fprintf(&b, "<form method=\"post\" action=\"%s/cms-publish-scheduled\"><input type=\"hidden\" name=\"_csrf\" value=%q><button class=\"rg-btn\" type=\"submit\">Run Scheduled Publisher</button></form>", escPrefix, html.EscapeString(csrfToken))
	}
	if canCreate {
		fmt.Fprintf(&b, "<a class=\"rg-btn rg-btn-primary\" href=\"%s/new\">Add New %s</a>", cmsBase, html.EscapeString(sing))
	}
	b.WriteString("</div></div>\n")

	// 1. WordPress Status Subsubsub Views + Search
	b.WriteString("<div class=\"rg-toolbar\"><nav aria-label=\"Content status views\"><ul class=\"rg-status-tabs\" role=\"list\">")
	tabs := []struct {
		val   string
		label string
		count int
	}{
		{"", "All", res.Counts.All},
		{"mine", "Mine", res.Counts.Mine},
		{"published", "Published", res.Counts.Published},
		{"draft", "Draft", res.Counts.Draft},
		{"in_review", "Pending", res.Counts.InReview},
		{"scheduled", "Scheduled", res.Counts.Scheduled},
		{"trash", "Trash", res.Counts.Trash},
	}
	if res.Counts.Archived > 0 || q.Status == "archived" {
		tabs = append(tabs, struct {
			val   string
			label string
			count int
		}{"archived", "Archived", res.Counts.Archived})
	}
	for _, tb := range tabs {
		cls := "rg-btn rg-btn-sm"
		curAttr := ""
		if q.Status == tb.val || (q.Status == "all" && tb.val == "") {
			cls += " rg-btn-primary"
			curAttr = " aria-current=\"page\""
		}
		href := buildCMSListURL(cmsBase, q, map[string]string{"status": tb.val, "page": ""})
		fmt.Fprintf(&b, "<li><a class=%q href=%q%s>%s <span class=\"rg-tab-count\">(%d)</span></a></li>",
			cls, html.EscapeString(href), curAttr, html.EscapeString(tb.label), tb.count)
	}
	b.WriteString("</ul></nav>")

	fmt.Fprintf(&b, "<search><form class=\"rg-inline-form\" method=\"get\" action=%q>", cmsBase)
	if q.Status != "" {
		fmt.Fprintf(&b, "<input type=\"hidden\" name=\"status\" value=%q>", html.EscapeString(q.Status))
	}
	fmt.Fprintf(&b, "<input class=\"rg-input\" type=\"search\" name=\"q\" value=%q placeholder=\"Search %s...\" aria-label=\"Search %s\" autocorrect=\"off\" autocapitalize=\"none\" spellcheck=\"false\">",
		html.EscapeString(q.Search), html.EscapeString(ct.Title), html.EscapeString(ct.Title))
	b.WriteString("<button class=\"rg-btn\" type=\"submit\">Search</button></form></search></div>\n")

	// 2. Discrete Filters Toolbar (Date, Category/Term, Author) + Bulk Actions Form (non-nested via HTML5 form= attribute!)
	b.WriteString("<div class=\"rg-toolbar\">\n")
	bulkFormID := "rg-cms-bulk-form"
	fmt.Fprintf(&b, "  <form id=%q class=\"rg-inline-form\" method=\"post\" action=\"%s/bulk\">\n", bulkFormID, cmsBase)
	fmt.Fprintf(&b, "    <input type=\"hidden\" name=\"_csrf\" value=%q>\n", html.EscapeString(csrfToken))
	b.WriteString("    <select class=\"rg-select\" name=\"action\" aria-label=\"Bulk actions\" data-rg-bulk-action-select=\"true\">\n")
	b.WriteString("      <option value=\"\">Bulk actions</option>\n")
	if q.Status == "trash" {
		b.WriteString("      <option value=\"restore\">Restore</option>\n")
		b.WriteString("      <option value=\"delete_permanently\">Delete Permanently</option>\n")
	} else {
		b.WriteString("      <option value=\"bulk_edit\">Edit</option>\n")
		b.WriteString("      <option value=\"trash\">Move to Trash</option>\n")
		if canPublish {
			b.WriteString("      <option value=\"publish\">Publish</option>\n")
		}
		b.WriteString("      <option value=\"draft\">Set to Draft</option>\n")
		b.WriteString("      <option value=\"in_review\">Set to Pending Review</option>\n")
	}
	b.WriteString("    </select>\n")
	if q.Status == "trash" {
		b.WriteString("    <label class=\"rg-inline-form\"><input type=\"checkbox\" name=\"confirm\" value=\"true\"> Confirm permanent delete</label>\n")
	}
	b.WriteString("    <button class=\"rg-btn\" type=\"submit\">Apply</button>\n")

	// Expandable Bulk Edit drawer inside the bulk form (zero nested forms!)
	if q.Status != "trash" {
		b.WriteString("    <div class=\"rg-bulk-edit-drawer rg-card\" data-rg-bulk-edit-panel=\"true\" hidden>\n")
		b.WriteString("      <div class=\"rg-toolbar\"><strong>Bulk Edit Selected Items</strong><button type=\"button\" class=\"rg-btn rg-btn-sm\" data-rg-close-bulk-edit=\"true\">Cancel</button></div>\n")
		b.WriteString("      <div class=\"rg-inline-form\">\n")
		b.WriteString("        <label class=\"rg-inline-form\">Status <select class=\"rg-select\" name=\"bulk_status\"><option value=\"no_change\">— No Change —</option><option value=\"draft\">Draft</option><option value=\"in_review\">Pending Review</option>")
		if canPublish {
			b.WriteString("<option value=\"published\">Published</option>")
		}
		b.WriteString("</select></label>\n")
		b.WriteString("        <label class=\"rg-inline-form\">Comments <select class=\"rg-select\" name=\"bulk_comment_status\"><option value=\"\">— No Change —</option><option value=\"open\">Allow</option><option value=\"closed\">Do not allow</option></select></label>\n")
		if ct.Slug == "post" {
			b.WriteString("        <label class=\"rg-inline-form\">Sticky <select class=\"rg-select\" name=\"bulk_sticky\"><option value=\"\">— No Change —</option><option value=\"sticky\">Sticky</option><option value=\"unsticky\">Not Sticky</option></select></label>\n")
		}
		if len(authors) > 0 {
			b.WriteString("        <label class=\"rg-inline-form\">Author <select class=\"rg-select\" name=\"bulk_author_id\"><option value=\"\">— No Change —</option>")
			for _, u := range authors {
				fmt.Fprintf(&b, "<option value=%q>%s</option>", html.EscapeString(u.ID), html.EscapeString(u.DisplayName))
			}
			b.WriteString("</select></label>\n")
		}
		if len(terms) > 0 {
			b.WriteString("        <fieldset class=\"rg-inline-form\"><legend class=\"rg-help\">Add Terms:</legend>")
			for _, tm := range terms {
				fmt.Fprintf(&b, "<label class=\"rg-inline-form\"><input type=\"checkbox\" name=\"bulk_term_ids\" value=%q> %s</label>",
					html.EscapeString(tm.ID), html.EscapeString(tm.Name))
			}
			b.WriteString("</fieldset>\n")
		}
		b.WriteString("        <button class=\"rg-btn rg-btn-primary\" type=\"submit\">Update Selected</button>\n")
		b.WriteString("      </div>\n    </div>\n")
	}
	b.WriteString("  </form>\n")

	// Discrete filter form
	fmt.Fprintf(&b, "  <form class=\"rg-inline-form\" method=\"get\" action=%q>\n", cmsBase)
	if q.Status != "" {
		fmt.Fprintf(&b, "    <input type=\"hidden\" name=\"status\" value=%q>\n", html.EscapeString(q.Status))
	}
	if q.Search != "" {
		fmt.Fprintf(&b, "    <input type=\"hidden\" name=\"q\" value=%q>\n", html.EscapeString(q.Search))
	}
	if len(res.AvailableMonths) > 0 {
		b.WriteString("    <select class=\"rg-select\" name=\"month\" aria-label=\"Filter by date\"><option value=\"\">All dates</option>")
		for _, mo := range res.AvailableMonths {
			sel := ""
			if q.Month == mo {
				sel = " selected"
			}
			fmt.Fprintf(&b, "<option value=%q%s>%s</option>", html.EscapeString(mo), sel, html.EscapeString(mo))
		}
		b.WriteString("</select>\n")
	}
	if len(terms) > 0 {
		b.WriteString("    <select class=\"rg-select\" name=\"term\" aria-label=\"Filter by category or tag\"><option value=\"\">All categories &amp; tags</option>")
		for _, tm := range terms {
			sel := ""
			if q.TermID == tm.ID {
				sel = " selected"
			}
			fmt.Fprintf(&b, "<option value=%q%s>%s (%s)</option>", html.EscapeString(tm.ID), sel, html.EscapeString(tm.Name), html.EscapeString(tm.Taxonomy))
		}
		b.WriteString("</select>\n")
	}
	if len(authors) > 0 {
		b.WriteString("    <select class=\"rg-select\" name=\"author\" aria-label=\"Filter by author\"><option value=\"\">All authors</option>")
		for _, u := range authors {
			sel := ""
			if q.AuthorID == u.ID {
				sel = " selected"
			}
			fmt.Fprintf(&b, "<option value=%q%s>%s</option>", html.EscapeString(u.ID), sel, html.EscapeString(u.DisplayName))
		}
		b.WriteString("</select>\n")
	}
	b.WriteString("    <button class=\"rg-btn\" type=\"submit\">Filter</button>\n")
	if q.AuthorID != "" || q.TermID != "" || q.Month != "" || q.Search != "" {
		fmt.Fprintf(&b, "    <a class=\"rg-btn\" href=%q>Reset</a>\n", cmsBase)
	}
	b.WriteString("  </form>\n")

	if q.Status == "trash" && res.Counts.Trash > 0 && canDeleteOthers {
		fmt.Fprintf(&b, "  <form method=\"post\" action=\"%s/empty-trash\" data-rg-confirm=\"Permanently delete all trashed %s?\"><input type=\"hidden\" name=\"_csrf\" value=%q><button class=\"rg-btn rg-btn-danger\" type=\"submit\">Empty Trash</button></form>\n",
			cmsBase, html.EscapeString(ct.Title), html.EscapeString(csrfToken))
	}
	fmt.Fprintf(&b, "  <span class=\"rg-help\">%d items</span>\n", res.Total)
	b.WriteString("</div>\n")

	// 3. Responsive Sortable List Table (following modern-web-guidance: tabindex=0 region + caption + aria-sort ONLY on active sorted column)
	writeSortHeader := func(field, label string) {
		nextDir := "asc"
		ariaSortAttr := ""
		if q.SortField == field {
			if q.SortDesc {
				ariaSortAttr = " aria-sort=\"descending\""
			} else {
				ariaSortAttr = " aria-sort=\"ascending\""
				nextDir = "desc"
			}
		}
		href := buildCMSListURL(cmsBase, q, map[string]string{"sort": field, "dir": nextDir, "page": ""})
		fmt.Fprintf(&b, "<th scope=\"col\"%s><a href=%q>%s</a></th>", ariaSortAttr, html.EscapeString(href), html.EscapeString(label))
	}

	colCount := 2 // checkbox + title
	fmt.Fprintf(&b, "<div class=\"rg-table-wrap\" tabindex=\"0\" role=\"region\" aria-label=%q><table class=\"rg-table\"><caption class=\"visually-hidden\">%s list</caption><thead><tr>",
		html.EscapeString(ct.Title+" table"), html.EscapeString(ct.Title))
	fmt.Fprintf(&b, "<th scope=\"col\"><input type=\"checkbox\" data-rg-select-all=%q aria-label=\"Select all items\"></th>", bulkFormID)
	writeSortHeader("title", "Title")
	if !isColHidden("author") {
		writeSortHeader("author", "Author")
		colCount++
	}
	if len(ct.Taxonomies) > 0 && !isColHidden("terms") {
		b.WriteString("<th scope=\"col\">Categories &amp; Tags</th>")
		colCount++
	}
	if !isColHidden("comments") {
		writeSortHeader("comments", "Comments")
		colCount++
	}
	if !isColHidden("date") {
		writeSortHeader("date", "Date &amp; Revision")
		colCount++
	}
	b.WriteString("</tr></thead><tbody>\n")

	if len(res.Items) == 0 {
		if q.Status == "trash" {
			fmt.Fprintf(&b, "<tr><td colspan=\"%d\" class=\"rg-help\">Trash is empty.</td></tr>\n", colCount)
		} else if q.Search != "" || q.TermID != "" || q.AuthorID != "" || q.Month != "" {
			fmt.Fprintf(&b, "<tr><td colspan=\"%d\" class=\"rg-help\">No %s matched your filters. <a href=%q>Reset filters</a>.</td></tr>\n",
				colCount, strings.ToLower(html.EscapeString(ct.Title)), cmsBase)
		} else {
			fmt.Fprintf(&b, "<tr><td colspan=\"%d\" class=\"rg-help\">No %s yet. Click <strong>Add New %s</strong> to compose in Block Studio.</td></tr>\n",
				colCount, strings.ToLower(html.EscapeString(ct.Title)), html.EscapeString(sing))
		}
	}

	for _, item := range res.Items {
		editHref := fmt.Sprintf("%s/%s", cmsBase, html.EscapeString(url.PathEscape(item.ID)))
		previewHref := fmt.Sprintf("%s/preview?type=%s&amp;id=%s", escPrefix, html.EscapeString(url.QueryEscape(ct.Slug)), html.EscapeString(url.QueryEscape(item.ID)))
		qeRowID := "qe-" + Slugify(item.ID)

		b.WriteString("<tr class=\"rg-list-row\">")
		fmt.Fprintf(&b, "<td><input type=\"checkbox\" name=\"ids\" value=%q form=%q aria-label=%q></td>",
			html.EscapeString(item.ID), bulkFormID, html.EscapeString("Select "+item.Title))

		// Title + State badges + WordPress Row Actions
		b.WriteString("<td><div class=\"rg-row-primary\">")
		if item.Status == StatusTrash {
			fmt.Fprintf(&b, "<strong>%s</strong>", html.EscapeString(item.Title))
		} else {
			fmt.Fprintf(&b, "<a class=\"rg-row-title\" href=%q><strong>%s</strong></a>", editHref, html.EscapeString(item.Title))
		}
		if item.Status != StatusPublished {
			fmt.Fprintf(&b, " <span class=\"rg-badge rg-badge-%s\">%s</span>", html.EscapeString(string(item.Status)), html.EscapeString(string(item.Status)))
		}
		if item.Sticky {
			b.WriteString(" <span class=\"rg-badge rg-badge-info\">Sticky</span>")
		}
		if item.Visibility == "private" {
			b.WriteString(" <span class=\"rg-badge rg-badge-warning\">Private</span>")
		} else if item.Visibility == "password" {
			b.WriteString(" <span class=\"rg-badge\">Password protected</span>")
		}
		fmt.Fprintf(&b, " <small class=\"rg-help\"><code>/%s</code></small></div>", html.EscapeString(item.Slug))

		b.WriteString("<div class=\"rg-row-actions\">")
		if item.Status == StatusTrash {
			fmt.Fprintf(&b, "<form class=\"rg-inline-form\" method=\"post\" action=\"%s/restore\"><input type=\"hidden\" name=\"_csrf\" value=%q><button class=\"rg-link-btn\" type=\"submit\">Restore</button></form>",
				editHref, html.EscapeString(csrfToken))
			b.WriteString(" <span aria-hidden=\"true\">|</span> ")
			fmt.Fprintf(&b, "<form class=\"rg-inline-form\" method=\"post\" action=\"%s/delete\" data-rg-confirm=%q><input type=\"hidden\" name=\"_csrf\" value=%q><input type=\"hidden\" name=\"confirm\" value=\"true\"><button class=\"rg-link-btn rg-link-danger\" type=\"submit\">Delete Permanently</button></form>",
				editHref, html.EscapeString("Permanently delete "+item.Title+"?"), html.EscapeString(csrfToken))
		} else {
			fmt.Fprintf(&b, "<a href=%q>Edit</a> <span aria-hidden=\"true\">|</span> ", editHref)
			fmt.Fprintf(&b, "<button type=\"button\" class=\"rg-link-btn\" data-rg-quick-edit-toggle=%q aria-expanded=\"false\" aria-controls=%q>Quick Edit</button> <span aria-hidden=\"true\">|</span> ",
				html.EscapeString(qeRowID), html.EscapeString(qeRowID))
			fmt.Fprintf(&b, "<form class=\"rg-inline-form\" method=\"post\" action=\"%s/trash\"><input type=\"hidden\" name=\"_csrf\" value=%q><button class=\"rg-link-btn rg-link-danger\" type=\"submit\">Trash</button></form> <span aria-hidden=\"true\">|</span> ",
				editHref, html.EscapeString(csrfToken))
			lbl := "Preview"
			if item.Status == StatusPublished {
				lbl = "View / Preview"
			}
			fmt.Fprintf(&b, "<a href=%q target=\"_blank\" rel=\"noopener\">%s</a>", previewHref, lbl)
		}
		b.WriteString("</div></td>")

		if !isColHidden("author") {
			dispAuthor := item.AuthorName
			if dispAuthor == "" {
				dispAuthor = item.AuthorID
			}
			authorFilterHref := buildCMSListURL(cmsBase, q, map[string]string{"author": item.AuthorID, "page": ""})
			fmt.Fprintf(&b, "<td><a href=%q>%s</a></td>", html.EscapeString(authorFilterHref), html.EscapeString(dispAuthor))
		}

		if len(ct.Taxonomies) > 0 && !isColHidden("terms") {
			b.WriteString("<td>")
			if len(item.TermIDs) == 0 {
				b.WriteString("<span class=\"rg-help\">—</span>")
			} else {
				for idx, tidRef := range item.TermIDs {
					if idx > 0 {
						b.WriteString(", ")
					}
					if tm, ok := termByID[tidRef]; ok {
						tHref := buildCMSListURL(cmsBase, q, map[string]string{"term": tm.ID, "page": ""})
						fmt.Fprintf(&b, "<a href=%q>%s</a>", html.EscapeString(tHref), html.EscapeString(tm.Name))
					} else {
						b.WriteString(html.EscapeString(tidRef))
					}
				}
			}
			b.WriteString("</td>")
		}

		if !isColHidden("comments") {
			cCnt := res.CommentCounts[item.ID]
			fmt.Fprintf(&b, "<td><a class=\"rg-badge\" href=\"%s/comments?content_id=%s\">%d</a></td>",
				escPrefix, html.EscapeString(url.QueryEscape(item.ID)), cCnt)
		}

		if !isColHidden("date") {
			datePrefix := "Last Modified"
			ref := item.UpdatedAt
			if item.Status == StatusPublished && item.PublishedAt != nil {
				datePrefix = "Published"
				ref = *item.PublishedAt
			} else if item.Status == StatusScheduled && item.PublishAt != nil {
				datePrefix = "Scheduled"
				ref = *item.PublishAt
			}
			fmt.Fprintf(&b, "<td><small class=\"rg-help\">%s</small><br>%s · <span class=\"rg-badge\">v%d</span></td>",
				datePrefix, html.EscapeString(ref.UTC().Format("2006-01-02 15:04")), item.CurrentRevision)
		}
		b.WriteString("</tr>\n")

		// Inline WordPress Quick Edit Row (standalone form inside colspan cell — zero nested forms!)
		if item.Status != StatusTrash {
			fmt.Fprintf(&b, "<tr id=%q class=\"rg-quick-edit-row\" hidden><td colspan=\"%d\"><form class=\"rg-card rg-quick-edit-form\" method=\"post\" action=\"%s/quick-edit\">\n",
				html.EscapeString(qeRowID), colCount, editHref)
			fmt.Fprintf(&b, "  <input type=\"hidden\" name=\"_csrf\" value=%q>\n", html.EscapeString(csrfToken))
			b.WriteString("  <input type=\"hidden\" name=\"replace_terms\" value=\"true\">\n")
			b.WriteString("  <div class=\"rg-toolbar\"><strong>Quick Edit</strong><button type=\"button\" class=\"rg-btn rg-btn-sm\" data-rg-quick-edit-cancel=\"" + html.EscapeString(qeRowID) + "\">Cancel</button></div>\n")
			b.WriteString("  <div class=\"rg-grid-2col\"><div>\n")
			fmt.Fprintf(&b, "    <div class=\"rg-field\"><label class=\"rg-label\">Title</label><input class=\"rg-input\" type=\"text\" name=\"title\" value=%q required></div>\n", html.EscapeString(item.Title))
			fmt.Fprintf(&b, "    <div class=\"rg-field\"><label class=\"rg-label\">Slug</label><input class=\"rg-input\" type=\"text\" name=\"slug\" value=%q autocorrect=\"off\" autocapitalize=\"none\" spellcheck=\"false\"></div>\n", html.EscapeString(item.Slug))
			b.WriteString("    <div class=\"rg-inline-form\">\n")
			b.WriteString("      <label class=\"rg-inline-form\">Status <select class=\"rg-select\" name=\"status\">")
			for _, stOpt := range []ContentStatus{StatusDraft, StatusInReview, StatusPublished, StatusArchived} {
				if (stOpt == StatusPublished || stOpt == StatusArchived) && !canPublish && item.Status != stOpt {
					continue
				}
				sel := ""
				if item.Status == stOpt {
					sel = " selected"
				}
				fmt.Fprintf(&b, "<option value=%q%s>%s</option>", stOpt, sel, stOpt)
			}
			b.WriteString("</select></label>\n")
			vis := normalizeVisibility(item.Visibility)
			b.WriteString("      <label class=\"rg-inline-form\">Visibility <select class=\"rg-select\" name=\"visibility\">")
			for _, vOpt := range []string{"public", "private", "password"} {
				sel := ""
				if vis == vOpt {
					sel = " selected"
				}
				fmt.Fprintf(&b, "<option value=%q%s>%s</option>", vOpt, sel, vOpt)
			}
			b.WriteString("</select></label>\n")
			cmtSt := normalizeCommentStatus(item.CommentStatus)
			selOpen, selClosed := " selected", ""
			if cmtSt == "closed" {
				selOpen, selClosed = "", " selected"
			}
			fmt.Fprintf(&b, "      <label class=\"rg-inline-form\">Comments <select class=\"rg-select\" name=\"comment_status\"><option value=\"open\"%s>Open</option><option value=\"closed\"%s>Closed</option></select></label>\n", selOpen, selClosed)
			if ct.Slug == "post" {
				chkSticky := ""
				if item.Sticky {
					chkSticky = " checked"
				}
				fmt.Fprintf(&b, "      <label class=\"rg-inline-form\"><input type=\"checkbox\" name=\"sticky\" value=\"true\"%s> Make this post sticky</label>\n", chkSticky)
			}
			if ct.Hierarchical {
				fmt.Fprintf(&b, "      <label class=\"rg-inline-form\">Order <input class=\"rg-input rg-input-narrow\" type=\"number\" name=\"menu_order\" value=\"%d\"></label>\n", item.MenuOrder)
			}
			b.WriteString("    </div>\n  </div><div>\n")
			if len(authors) > 0 {
				b.WriteString("    <div class=\"rg-field\"><label class=\"rg-label\">Author</label><select class=\"rg-select\" name=\"author_id\">")
				for _, u := range authors {
					sel := ""
					if u.ID == item.AuthorID {
						sel = " selected"
					}
					fmt.Fprintf(&b, "<option value=%q%s>%s (%s)</option>", html.EscapeString(u.ID), sel, html.EscapeString(u.DisplayName), html.EscapeString(u.Username))
				}
				b.WriteString("</select></div>\n")
			}
			if len(terms) > 0 {
				b.WriteString("    <fieldset class=\"rg-field\"><legend class=\"rg-label\">Categories &amp; Tags</legend><div class=\"rg-inline-form\">")
				for _, tm := range terms {
					chk := ""
					if slices.Contains(item.TermIDs, tm.ID) {
						chk = " checked"
					}
					fmt.Fprintf(&b, "<label class=\"rg-inline-form\"><input type=\"checkbox\" name=\"term_ids\" value=%q%s> %s</label>",
						html.EscapeString(tm.ID), chk, html.EscapeString(tm.Name))
				}
				b.WriteString("</div></fieldset>\n")
			}
			b.WriteString("    <button class=\"rg-btn rg-btn-primary\" type=\"submit\">Update</button>\n")
			b.WriteString("  </div></div>\n</form></td></tr>\n")
		}
	}
	b.WriteString("</tbody></table></div>\n")

	if res.TotalPages > 1 {
		b.WriteString("<nav class=\"rg-toolbar\" aria-label=\"Content pagination\"><div class=\"rg-inline-form\">")
		if res.Page > 1 {
			prevHref := buildCMSListURL(cmsBase, q, map[string]string{"page": strconv.Itoa(res.Page - 1)})
			fmt.Fprintf(&b, "<a class=\"rg-btn rg-btn-sm\" href=%q>Previous</a>", html.EscapeString(prevHref))
		}
		fmt.Fprintf(&b, "<span class=\"rg-help\">Page %d of %d</span>", res.Page, res.TotalPages)
		if res.Page < res.TotalPages {
			nextHref := buildCMSListURL(cmsBase, q, map[string]string{"page": strconv.Itoa(res.Page + 1)})
			fmt.Fprintf(&b, "<a class=\"rg-btn rg-btn-sm\" href=%q>Next</a>", html.EscapeString(nextHref))
		}
		b.WriteString("</div></nav>\n")
	}
	return b.String()
}

func renderCMSEditorV5Body(
	prefix string,
	ct ContentTypeSpec,
	item ContentItem,
	isCreate bool,
	revs []ContentRevision,
	terms []Term,
	mediaItems []MediaItem,
	verr *ValidationError,
	csrfToken string,
	ext cmsEditorV5Extras,
) string {
	var b strings.Builder
	escPrefix := html.EscapeString(prefix)
	cmsBase := fmt.Sprintf("%s/cms/%s", escPrefix, html.EscapeString(ct.Slug))
	sing := singularName(ct.SingularTitle, ct.Title)

	actionURL := cmsBase
	autosaveEndpoint := fmt.Sprintf("%s/api/cms/%s/autosave", escPrefix, html.EscapeString(ct.Slug))
	autosaveActionBase := fmt.Sprintf("%s/autosave", cmsBase)
	heading := "Add New " + sing
	if !isCreate {
		actionURL = fmt.Sprintf("%s/%s", cmsBase, html.EscapeString(url.PathEscape(item.ID)))
		autosaveEndpoint = fmt.Sprintf("%s/api/cms/%s/%s/autosave", escPrefix, html.EscapeString(ct.Slug), html.EscapeString(url.PathEscape(item.ID)))
		autosaveActionBase = fmt.Sprintf("%s/autosave", actionURL)
		heading = fmt.Sprintf("Edit %s — %s (v%d)", sing, item.Title, item.CurrentRevision)
	}

	blocksJSON := "[\n  {\"type\": \"paragraph\", \"text\": \"\"}\n]"
	if len(item.Blocks) > 0 {
		if raw, err := json.MarshalIndent(item.Blocks, "", "  "); err == nil {
			blocksJSON = string(raw)
		}
	}

	b.WriteString("<div class=\"rg-page-header\"><div>")
	fmt.Fprintf(&b, "<h1 class=\"rg-page-title\">%s</h1></div>", html.EscapeString(heading))
	b.WriteString("<div class=\"rg-inline-form\">")
	if !isCreate && ext.DirectPreviewURL != "" {
		fmt.Fprintf(&b, "<a class=\"rg-btn\" href=%q target=\"_blank\" rel=\"noopener\">Preview %s</a>", html.EscapeString(ext.DirectPreviewURL), html.EscapeString(sing))
	}
	fmt.Fprintf(&b, "<a class=\"rg-btn\" href=%q>All %s</a></div></div>\n", cmsBase, html.EscapeString(ct.Title))

	// Stale-Update Conflict Banner OR Recoverable Autosave Banner
	if ext.Conflict != nil {
		b.WriteString("<section class=\"rg-alert rg-alert-error\" role=\"alert\">\n")
		fmt.Fprintf(&b, "  <strong>Concurrent Edit Conflict Detected (Zero Data Lost):</strong> You edited revision <code>v%d</code>, while <strong>%s</strong> saved revision <code>v%d</code> at %s. Your changes have been safely preserved in your personal autosave.\n",
			ext.Conflict.BaseRevision, html.EscapeString(ext.Conflict.CurrentAuthorID), ext.Conflict.CurrentRevision, html.EscapeString(ext.Conflict.CurrentUpdatedAt.UTC().Format("15:04:05 UTC")))
		if len(ext.Conflict.Diff.SummaryLines) > 0 {
			b.WriteString("  <ul class=\"rg-diff-list\">")
			for _, ln := range ext.Conflict.Diff.SummaryLines {
				fmt.Fprintf(&b, "<li><code>%s</code></li>", html.EscapeString(ln))
			}
			b.WriteString("</ul>\n")
		}
		b.WriteString("  <div class=\"rg-inline-form\">")
		fmt.Fprintf(&b, "<form method=\"post\" action=\"%s/restore\"><input type=\"hidden\" name=\"_csrf\" value=%q><button class=\"rg-btn rg-btn-sm rg-btn-primary\" type=\"submit\">Overwrite with My Saved Copy</button></form>",
			autosaveActionBase, html.EscapeString(csrfToken))
		fmt.Fprintf(&b, "<a class=\"rg-btn rg-btn-sm\" href=%q>Reload Latest Server Version (v%d)</a>", actionURL, ext.Conflict.CurrentRevision)
		b.WriteString("</div>\n</section>\n")
	} else if ext.Autosave != nil {
		tone := "rg-alert-info"
		bannerLead := "A newer autosave of this content exists from your session"
		if ext.Autosave.IsConflictCopy {
			tone = "rg-alert-error"
			bannerLead = "An unresolved conflict autosave copy exists for this entry"
		}
		fmt.Fprintf(&b, "<section class=\"rg-alert %s\" role=\"status\">\n", tone)
		fmt.Fprintf(&b, "  <div class=\"rg-toolbar\"><div><strong>%s</strong> (%s · title: %q).</div><div class=\"rg-inline-form\">",
			bannerLead, html.EscapeString(ext.Autosave.UpdatedAt.UTC().Format("2006-01-02 15:04:05 UTC")), html.EscapeString(ext.Autosave.Title))
		if !isCreate {
			fmt.Fprintf(&b, "<a class=\"rg-btn rg-btn-sm\" href=\"%s/preview?type=%s&amp;id=%s&amp;autosave=1\" target=\"_blank\" rel=\"noopener\">Preview Autosave</a>",
				escPrefix, html.EscapeString(url.QueryEscape(ct.Slug)), html.EscapeString(url.QueryEscape(item.ID)))
		}
		fmt.Fprintf(&b, "<form method=\"post\" action=\"%s/restore\"><input type=\"hidden\" name=\"_csrf\" value=%q><button class=\"rg-btn rg-btn-sm rg-btn-primary\" type=\"submit\">Restore Autosave</button></form>",
			autosaveActionBase, html.EscapeString(csrfToken))
		fmt.Fprintf(&b, "<form method=\"post\" action=\"%s/discard\"><input type=\"hidden\" name=\"_csrf\" value=%q><button class=\"rg-btn rg-btn-sm\" type=\"submit\">Dismiss</button></form>",
			autosaveActionBase, html.EscapeString(csrfToken))
		b.WriteString("</div></div>\n</section>\n")
	}

	if !isCreate && len(ext.Locales) > 1 {
		b.WriteString("<div class=\"rg-toolbar\" role=\"tablist\" aria-label=\"Content language variants\"><div class=\"rg-inline-form\"><span class=\"rg-help\">Locale Variant:</span>")
		for _, loc := range ext.Locales {
			cls := "rg-btn rg-btn-sm"
			if loc.Code == ext.ActiveLocale {
				cls += " rg-btn-primary"
			}
			href := actionURL
			if !loc.IsDefault {
				href += "?locale=" + url.QueryEscape(loc.Code)
			}
			fmt.Fprintf(&b, "<a class=%q href=%q>%s (%s)</a>", cls, html.EscapeString(href), html.EscapeString(loc.Label), html.EscapeString(strings.ToUpper(loc.Code)))
		}
		b.WriteString("</div></div>\n")
	}

	editorFormID := "rg-cms-editor-form"
	autosaveSec := ext.AutosaveSec
	if autosaveSec <= 0 {
		autosaveSec = 30
	}

	// Primary Left Column + Right Metabox Sidebar
	b.WriteString("<div class=\"rg-editor-layout\">\n<div class=\"rg-editor-main\">\n")
	fmt.Fprintf(&b, "<form id=%q class=\"rg-card\" method=\"post\" action=%q novalidate data-rg-autosave-form=\"true\" data-rg-autosave-endpoint=%q data-rg-autosave-interval=\"%d\">\n",
		editorFormID, actionURL, autosaveEndpoint, autosaveSec)
	fmt.Fprintf(&b, "  <input type=\"hidden\" name=\"_csrf\" value=%q>\n", html.EscapeString(csrfToken))
	fmt.Fprintf(&b, "  <input type=\"hidden\" name=\"base_revision\" value=\"%d\">\n", item.CurrentRevision)
	if ext.ActiveLocale != "" {
		fmt.Fprintf(&b, "  <input type=\"hidden\" name=\"_locale\" value=%q>\n", html.EscapeString(ext.ActiveLocale))
	}

	var titleErrs, slugErrs, blockErrs []string
	if verr != nil && verr.Errors != nil {
		titleErrs = verr.Errors["title"]
		slugErrs = verr.Errors["slug"]
		blockErrs = verr.Errors["blocks"]
	}
	renderFormFieldHTML(&b, FieldSpec{Name: "title", Label: "Title", Type: FieldText, Required: true, Placeholder: "Add title"}, item.Title, titleErrs)

	permalinkPrefix := normalizeSiteBaseURL(ext.SiteBaseURL) + "/posts/"
	if ct.Slug == "page" {
		permalinkPrefix = normalizeSiteBaseURL(ext.SiteBaseURL) + "/"
	}
	renderFormFieldHTML(&b, FieldSpec{
		Name:     "slug",
		Label:    "Permalink Slug",
		Type:     FieldSlug,
		HelpText: "Permalink base: " + permalinkPrefix + " (auto-generated from title when left blank).",
	}, item.Slug, slugErrs)

	if ct.SupportsExcerpt {
		renderFormFieldHTML(&b, FieldSpec{Name: "excerpt", Label: "Summary / Excerpt", Type: FieldTextarea, HelpText: "Optional handcrafted summary for archives, RSS feeds, and social cards."}, item.Excerpt, nil)
	}

	if ct.SupportsBlocks {
		if !isCreate && item.ID != "" {
			collabURL := fmt.Sprintf("%s/api/cms/%s/%s/collab", escPrefix, html.EscapeString(ct.Slug), html.EscapeString(url.PathEscape(item.ID)))
			fmt.Fprintf(&b, "  <div class=\"rg-collab-bar\" data-rg-collab-endpoint=%q data-rg-csrf=%q><span data-rg-collab-peers=\"true\">Collaborative CRDT Session Active</span><span class=\"rg-badge\">Peritext + MoveTree Ready</span></div>\n", collabURL, html.EscapeString(csrfToken))
		}
		words, readMins := CountContentWords(item.Blocks)
		type mediaOpt struct {
			ID    string `json:"id"`
			URL   string `json:"url"`
			Alt   string `json:"alt"`
			Label string `json:"label"`
			MIME  string `json:"mime"`
		}
		var imgOpts []mediaOpt
		for _, m := range mediaItems {
			imgOpts = append(imgOpts, mediaOpt{
				ID:    m.ID,
				URL:   m.URL,
				Alt:   m.AltText,
				Label: m.Filename,
				MIME:  m.MIMEType,
			})
		}
		mediaJSONBytes, _ := json.Marshal(imgOpts)

		b.WriteString("  <div class=\"rg-field\">\n")
		b.WriteString("    <div class=\"rg-toolbar\"><label class=\"rg-label\" for=\"field-blocks-json\">Structured Block Studio</label><div class=\"rg-inline-form\">")
		if ct.SupportsMedia {
			b.WriteString("<button type=\"button\" class=\"rg-btn rg-btn-sm\" data-rg-open-media-picker=\"block\" aria-haspopup=\"dialog\">Add Media</button>")
		}
		fmt.Fprintf(&b, "<span class=\"rg-badge\" data-rg-word-stats=\"true\">%d words · ~%d min read</span></div></div>\n", words, readMins)
		fmt.Fprintf(&b, "    <div data-rg-block-composer=\"true\" data-rg-custom-blocks=%q data-rg-media-options=%q></div>\n",
			html.EscapeString(strings.Join(ext.CustomBlockTypes, ",")),
			html.EscapeString(string(mediaJSONBytes)),
		)
		b.WriteString("    <details class=\"rg-raw-blocks-details\"><summary class=\"rg-help\">Canonical JSON Blocks (direct fallback &amp; schema inspector)</summary>\n")
		fmt.Fprintf(&b, "      <textarea id=\"field-blocks-json\" class=\"rg-textarea rg-textarea-mono\" name=\"blocks_json\" rows=\"8\">%s</textarea>\n", html.EscapeString(blocksJSON))
		b.WriteString("    </details>\n")
		if len(blockErrs) > 0 {
			fmt.Fprintf(&b, "    <p class=\"rg-field-error\" role=\"alert\">%s</p>\n", html.EscapeString(strings.Join(blockErrs, " ")))
		}
		b.WriteString("  </div>\n")
	}

	if len(ct.Fields) > 0 {
		b.WriteString("  <fieldset class=\"rg-field\"><legend class=\"rg-label\">Custom Metadata Fields</legend>\n")
		for _, cf := range ct.Fields {
			var cur any
			if item.Fields != nil {
				cur = item.Fields[cf.Name]
			} else {
				cur = cf.Default
			}
			var ferrs []string
			if verr != nil && verr.Errors != nil {
				ferrs = verr.Errors[cf.Name]
			}
			renderFormFieldHTML(&b, cf, cur, ferrs)
		}
		b.WriteString("  </fieldset>\n")
	}

	cmtStatus := normalizeCommentStatus(item.CommentStatus)
	renderFormFieldHTML(&b, FieldSpec{
		Name:  "comment_status",
		Label: "Discussion",
		Type:  FieldSelect,
		Options: []FieldOption{
			{Value: "open", Label: "Allow reader comments"},
			{Value: "closed", Label: "Close comments on this entry"},
		},
	}, cmtStatus, nil)

	renderFormFieldHTML(&b, FieldSpec{Name: "change_note", Label: "Revision Note", Type: FieldText, Placeholder: "Describe editorial update..."}, "", nil)

	b.WriteString("  <div class=\"rg-inline-form\"><button class=\"rg-btn rg-btn-primary\" type=\"submit\" name=\"_intent\" value=\"save\">Save Revision</button></div>\n")
	b.WriteString("</form>\n")

	if !isCreate && item.RenderedHTML != "" {
		b.WriteString("<section class=\"rg-card\" aria-label=\"Sanitized HTML preview\"><h2 class=\"rg-card-title\">Rendered Semantic HTML Preview</h2>\n")
		b.WriteString(item.RenderedHTML)
		b.WriteString("</section>\n")
	}
	b.WriteString("</div>\n")

	// Right Column: WordPress Editorial Metaboxes (connected to #rg-cms-editor-form via HTML5 form= attribute, plus standalone action cards)
	b.WriteString("<aside class=\"rg-editor-sidebar\" aria-label=\"Document settings\">\n")

	// 1. Publish Metabox
	b.WriteString("<section class=\"rg-card\" aria-labelledby=\"metabox-publish-heading\">\n")
	b.WriteString("  <div class=\"rg-toolbar\"><h2 id=\"metabox-publish-heading\" class=\"rg-card-title\">Publish &amp; Status</h2>")
	b.WriteString("  <span class=\"rg-badge\" data-rg-autosave-status=\"true\">Saved</span></div>\n")

	curStatus := item.Status
	if curStatus == "" {
		curStatus = StatusDraft
	}
	fmt.Fprintf(&b, "  <p class=\"rg-help\">Current Status: <span class=\"rg-badge rg-badge-%s\">%s</span>",
		html.EscapeString(string(curStatus)), html.EscapeString(string(curStatus)))
	if !isCreate {
		fmt.Fprintf(&b, " · Revision <strong>v%d</strong>", item.CurrentRevision)
	}
	b.WriteString("</p>\n")

	fmt.Fprintf(&b, "  <div class=\"rg-field\"><label class=\"rg-label\" for=\"mb-status\">Status</label><select id=\"mb-status\" class=\"rg-select\" name=\"status\" form=%q>", editorFormID)
	for _, stOpt := range []ContentStatus{StatusDraft, StatusInReview, StatusScheduled, StatusPublished, StatusArchived} {
		if (stOpt == StatusPublished || stOpt == StatusScheduled || stOpt == StatusArchived) && !ext.CanPublish && curStatus != stOpt {
			continue
		}
		sel := ""
		if curStatus == stOpt {
			sel = " selected"
		}
		fmt.Fprintf(&b, "<option value=%q%s>%s</option>", stOpt, sel, stOpt)
	}
	b.WriteString("</select></div>\n")

	vis := normalizeVisibility(item.Visibility)
	fmt.Fprintf(&b, "  <div class=\"rg-field\"><label class=\"rg-label\" for=\"mb-vis\">Visibility</label><select id=\"mb-vis\" class=\"rg-select\" name=\"visibility\" form=%q data-rg-visibility-select=\"true\">", editorFormID)
	for _, vOpt := range []struct{ val, lbl string }{
		{"public", "Public"},
		{"private", "Private (Editors & Admins only)"},
		{"password", "Password Protected"},
	} {
		sel := ""
		if vis == vOpt.val {
			sel = " selected"
		}
		fmt.Fprintf(&b, "<option value=%q%s>%s</option>", vOpt.val, sel, vOpt.lbl)
	}
	b.WriteString("</select></div>\n")

	pwHidden := " hidden"
	if vis == "password" {
		pwHidden = ""
	}
	fmt.Fprintf(&b, "  <div class=\"rg-field\" data-rg-password-field=\"true\"%s><label class=\"rg-label\" for=\"mb-pw\">Content Password</label><input id=\"mb-pw\" class=\"rg-input\" type=\"password\" name=\"visibility_password\" form=%q placeholder=\"Enter reader password (min 8 chars)\"></div>\n", pwHidden, editorFormID)

	if ct.Slug == "post" {
		chkSticky := ""
		if item.Sticky {
			chkSticky = " checked"
		}
		fmt.Fprintf(&b, "  <div class=\"rg-field\"><label class=\"rg-inline-form\" for=\"mb-sticky\"><input id=\"mb-sticky\" type=\"checkbox\" name=\"sticky\" value=\"true\" form=%q%s> Stick to the top of the blog</label></div>\n", editorFormID, chkSticky)
	}

	schedVal := ""
	if item.PublishAt != nil {
		schedVal = item.PublishAt.UTC().Format(time.RFC3339)
	}
	fmt.Fprintf(&b, "  <div class=\"rg-field\"><label class=\"rg-label\" for=\"mb-pub-at\">Publish Schedule (RFC3339 UTC)</label><input id=\"mb-pub-at\" class=\"rg-input\" type=\"text\" name=\"publish_at\" value=%q placeholder=\"2026-12-01T09:00:00Z\" form=%q autocorrect=\"off\" autocapitalize=\"none\" spellcheck=\"false\"></div>\n",
		html.EscapeString(schedVal), editorFormID)

	if ext.CanEditOthers && len(ext.Authors) > 0 {
		fmt.Fprintf(&b, "  <div class=\"rg-field\"><label class=\"rg-label\" for=\"mb-author\">Author</label><select id=\"mb-author\" class=\"rg-select\" name=\"author_id\" form=%q>", editorFormID)
		for _, u := range ext.Authors {
			sel := ""
			if u.ID == item.AuthorID {
				sel = " selected"
			}
			fmt.Fprintf(&b, "<option value=%q%s>%s (%s)</option>", html.EscapeString(u.ID), sel, html.EscapeString(u.DisplayName), html.EscapeString(u.Username))
		}
		b.WriteString("</select></div>\n")
	}

	b.WriteString("  <div class=\"rg-inline-form\">\n")
	fmt.Fprintf(&b, "    <button class=\"rg-btn\" type=\"submit\" name=\"_intent\" value=\"draft\" form=%q>Save Draft</button>\n", editorFormID)
	primaryLabel := "Publish"
	primaryIntent := "publish"
	if !ext.CanPublish {
		primaryLabel = "Submit for Review"
		primaryIntent = "submit_review"
	} else if curStatus == StatusPublished {
		primaryLabel = "Update"
		primaryIntent = "save"
	}
	fmt.Fprintf(&b, "    <button class=\"rg-btn rg-btn-primary\" type=\"submit\" name=\"_intent\" value=%q form=%q>%s</button>\n", primaryIntent, editorFormID, primaryLabel)
	b.WriteString("  </div>\n")
	if !isCreate {
		b.WriteString("  <hr><div class=\"rg-toolbar\">")
		if item.Status != StatusTrash {
			fmt.Fprintf(&b, "<form method=\"post\" action=\"%s/trash\"><input type=\"hidden\" name=\"_csrf\" value=%q><button class=\"rg-link-btn rg-link-danger\" type=\"submit\">Move to Trash</button></form>",
				actionURL, html.EscapeString(csrfToken))
		}
		if ext.DirectPreviewURL != "" {
			fmt.Fprintf(&b, "<a class=\"rg-btn rg-btn-sm\" href=%q target=\"_blank\" rel=\"noopener\">Open Preview</a>", html.EscapeString(ext.DirectPreviewURL))
		}
		b.WriteString("</div>\n")
	}
	b.WriteString("</section>\n")

	// 2. Categories & Tags Metaboxes (split cleanly like WordPress)
	if len(terms) > 0 {
		var cats, tags, otherTerms []Term
		for _, tm := range terms {
			switch tm.Taxonomy {
			case "category":
				cats = append(cats, tm)
			case "tag":
				tags = append(tags, tm)
			default:
				otherTerms = append(otherTerms, tm)
			}
		}
		writeTermBox := func(boxTitle string, list []Term, manageHref string) {
			if len(list) == 0 {
				return
			}
			b.WriteString("<section class=\"rg-card\"><div class=\"rg-toolbar\"><h2 class=\"rg-card-title\">" + html.EscapeString(boxTitle) + "</h2>")
			if manageHref != "" {
				fmt.Fprintf(&b, "<a class=\"rg-link-btn\" href=%q>Manage</a>", html.EscapeString(manageHref))
			}
			b.WriteString("</div><div class=\"rg-term-checklist\">\n")
			for _, tm := range list {
				chk := ""
				if slices.Contains(item.TermIDs, tm.ID) {
					chk = " checked"
				}
				fmt.Fprintf(&b, "  <label class=\"rg-inline-form\"><input type=\"checkbox\" name=\"term_ids\" value=%q form=%q%s> %s</label>\n",
					html.EscapeString(tm.ID), editorFormID, chk, html.EscapeString(tm.Name))
			}
			b.WriteString("</div></section>\n")
		}
		writeTermBox("Categories", cats, prefix+"/taxonomies?taxonomy=category")
		writeTermBox("Tags", tags, prefix+"/taxonomies?taxonomy=tag")
		writeTermBox("Taxonomies", otherTerms, prefix+"/taxonomies")
	}

	// 3. Featured Image Metabox
	if ct.SupportsMedia {
		b.WriteString("<section class=\"rg-card\" aria-labelledby=\"metabox-featured-heading\">\n")
		b.WriteString("  <h2 id=\"metabox-featured-heading\" class=\"rg-card-title\">Featured Image</h2>\n")
		var selectedMedia *MediaItem
		for i := range mediaItems {
			if mediaItems[i].ID == item.FeaturedMediaID {
				selectedMedia = &mediaItems[i]
				break
			}
		}
		b.WriteString("  <div data-rg-featured-preview=\"true\">")
		if selectedMedia != nil && strings.HasPrefix(selectedMedia.MIMEType, "image/") {
			fmt.Fprintf(&b, "<img class=\"rg-media-thumb\" src=%q alt=%q>", html.EscapeString(selectedMedia.URL), html.EscapeString(selectedMedia.AltText))
		}
		b.WriteString("</div>\n")
		fmt.Fprintf(&b, "  <div class=\"rg-field\"><label class=\"rg-label\" for=\"field-featured-media-id\">Selected Asset</label><select id=\"field-featured-media-id\" class=\"rg-select\" name=\"featured_media_id\" form=%q><option value=\"\">— None —</option>", editorFormID)
		for _, m := range mediaItems {
			sel := ""
			if m.ID == item.FeaturedMediaID {
				sel = " selected"
			}
			fmt.Fprintf(&b, "<option value=%q data-url=%q%s>%s (%s)</option>",
				html.EscapeString(m.ID), html.EscapeString(m.URL), sel, html.EscapeString(m.Filename), html.EscapeString(m.MIMEType))
		}
		b.WriteString("</select></div>\n")
		b.WriteString("  <div class=\"rg-inline-form\"><button type=\"button\" class=\"rg-btn rg-btn-sm\" data-rg-open-media-picker=\"featured\" aria-haspopup=\"dialog\">Set Featured Image</button><button type=\"button\" class=\"rg-btn rg-btn-sm\" data-rg-clear-featured=\"true\">Remove</button></div>\n")
		b.WriteString("</section>\n")
	}

	// 4. Page Attributes Metabox (Hierarchical Content Types such as Pages)
	if ct.Hierarchical {
		b.WriteString("<section class=\"rg-card\" aria-labelledby=\"metabox-page-attrs\"><h2 id=\"metabox-page-attrs\" class=\"rg-card-title\">Page Attributes</h2>\n")
		fmt.Fprintf(&b, "  <div class=\"rg-field\"><label class=\"rg-label\" for=\"mb-parent\">Parent %s</label><select id=\"mb-parent\" class=\"rg-select\" name=\"parent_id\" form=%q><option value=\"\">(no parent)</option>",
			html.EscapeString(sing), editorFormID)
		for _, cand := range ext.ParentOptions {
			if cand.ID == item.ID {
				continue
			}
			sel := ""
			if cand.ID == item.ParentID {
				sel = " selected"
			}
			fmt.Fprintf(&b, "<option value=%q%s>%s</option>", html.EscapeString(cand.ID), sel, html.EscapeString(cand.Title))
		}
		b.WriteString("</select></div>\n")
		fmt.Fprintf(&b, "  <div class=\"rg-field\"><label class=\"rg-label\" for=\"mb-order\">Order</label><input id=\"mb-order\" class=\"rg-input\" type=\"number\" name=\"menu_order\" value=\"%d\" form=%q></div>\n",
			item.MenuOrder, editorFormID)
		b.WriteString("</section>\n")
	}

	// 5. Revision Diff Inspector (preserved V2 contract: "Revision Diff (v1 &rarr; v2)")
	if ext.ActiveDiff != nil {
		d := ext.ActiveDiff
		b.WriteString("<section class=\"rg-card\" aria-label=\"Revision diff inspector\">")
		fmt.Fprintf(&b, "<div class=\"rg-toolbar\"><h2 class=\"rg-card-title\">Revision Diff (v%d &rarr; v%d)</h2><a class=\"rg-btn rg-btn-sm\" href=%q>Close Diff</a></div>",
			d.FromRevision, d.ToRevision, actionURL)
		fmt.Fprintf(&b, "<div class=\"rg-inline-form\"><span class=\"rg-badge rg-badge-success\">+%d added</span><span class=\"rg-badge rg-badge-warning\">~%d edited</span><span class=\"rg-badge rg-badge-danger\">-%d removed</span></div>",
			d.BlocksAdded, d.BlocksEdited, d.BlocksRemoved)
		b.WriteString("<ul class=\"rg-diff-list\" role=\"list\">")
		for _, ln := range d.SummaryLines {
			fmt.Fprintf(&b, "<li><code>%s</code></li>", html.EscapeString(ln))
		}
		b.WriteString("</ul></section>\n")
	}

	// 6. Editorial Co-Pilot & Document Outline
	if ct.SupportsBlocks {
		b.WriteString("<section class=\"rg-card\" aria-label=\"AI editorial co-pilot\" data-rg-ai-copilot=\"true\" data-rg-ai-endpoint=\"" + escPrefix + "/api/ai/assist\" data-rg-csrf=\"" + html.EscapeString(csrfToken) + "\">")
		b.WriteString("<h2 class=\"rg-card-title\">Editorial Co-Pilot</h2><p class=\"rg-help\">Generate summaries, SEO metadata, starter outlines, or readability diagnostics:</p>")
		b.WriteString("<div class=\"rg-inline-form\">")
		b.WriteString("<button type=\"button\" class=\"rg-btn rg-btn-sm\" data-rg-ai-task=\"seo_meta\">Suggest Summary &amp; SEO</button>")
		b.WriteString("<button type=\"button\" class=\"rg-btn rg-btn-sm\" data-rg-ai-task=\"critique\">Critique Readability</button>")
		b.WriteString("<button type=\"button\" class=\"rg-btn rg-btn-sm\" data-rg-ai-task=\"outline\">Append Outline</button>")
		b.WriteString("</div><div class=\"rg-help\" data-rg-ai-output=\"true\"></div></section>\n")

		b.WriteString("<section class=\"rg-card\" aria-label=\"Document outline\"><h2 class=\"rg-card-title\">Document Outline</h2><ul class=\"rg-nav-list\" role=\"list\" data-rg-block-outline=\"true\">")
		hasHeading := false
		for _, blk := range item.Blocks {
			if blk.Type == "heading" && blk.Text != "" {
				hasHeading = true
				fmt.Fprintf(&b, "<li>H%d · %s</li>", max(1, blk.Level), html.EscapeString(blk.Text))
			}
		}
		if !hasHeading {
			b.WriteString("<li class=\"rg-help\">Add Heading blocks to generate an outline.</li>")
		}
		b.WriteString("</ul></section>\n")
	}

	// 7. Signed Theme Preview Links
	if !isCreate && len(ext.PreviewLinks) > 0 {
		b.WriteString("<section class=\"rg-card\" aria-label=\"Visual theme preview\"><h2 class=\"rg-card-title\">Live Theme &amp; Draft Preview</h2><p class=\"rg-help\">HMAC-SHA256 signed shareable preview links:</p><div class=\"rg-inline-form\">")
		themeNames := make([]string, 0, len(ext.PreviewLinks))
		for k := range ext.PreviewLinks {
			themeNames = append(themeNames, k)
		}
		slices.Sort(themeNames)
		for _, tn := range themeNames {
			fmt.Fprintf(&b, "<a class=\"rg-btn rg-btn-sm\" href=%q target=\"_blank\" rel=\"noopener\">Preview: %s</a>",
				html.EscapeString(ext.PreviewLinks[tn]), html.EscapeString(tn))
		}
		b.WriteString("</div></section>\n")
	}

	// 8. Revisions History & Rollback
	if !isCreate {
		b.WriteString("<section class=\"rg-card\" aria-label=\"Revision history\"><h2 class=\"rg-card-title\">Immutable Revisions</h2>\n")
		if len(revs) == 0 {
			b.WriteString("<p class=\"rg-help\">No revisions recorded.</p>")
		} else {
			b.WriteString("<ul class=\"rg-nav-list\" role=\"list\">\n")
			for i := len(revs) - 1; i >= 0; i-- {
				rv := revs[i]
				b.WriteString("<li class=\"rg-block-card\"><div>")
				fmt.Fprintf(&b, "<strong>v%d</strong> — <span class=\"rg-badge\">%s</span> by %s<br><small class=\"rg-help\">%s",
					rv.Revision, html.EscapeString(string(rv.Status)), html.EscapeString(rv.AuthorID), html.EscapeString(rv.CreatedAt.UTC().Format("2006-01-02 15:04:05")))
				if rv.ChangeNote != "" {
					fmt.Fprintf(&b, " · %s", html.EscapeString(rv.ChangeNote))
				}
				b.WriteString("</small></div>")
				if rv.Revision != item.CurrentRevision {
					b.WriteString("<div class=\"rg-inline-form\">")
					fmt.Fprintf(&b, "<a class=\"rg-btn rg-btn-sm\" href=\"%s?diff_from=%d&amp;diff_to=%d\">Diff vs v%d</a>",
						actionURL, rv.Revision, item.CurrentRevision, item.CurrentRevision)
					fmt.Fprintf(&b, "<form method=\"post\" action=\"%s/rollback\" data-rg-confirm=\"Rollback to v%d?\"><input type=\"hidden\" name=\"_csrf\" value=%q><input type=\"hidden\" name=\"revision\" value=\"%d\"><button class=\"rg-btn rg-btn-sm\" type=\"submit\">Restore v%d</button></form>",
						actionURL, rv.Revision, html.EscapeString(csrfToken), rv.Revision, rv.Revision)
					b.WriteString("</div>")
				}
				b.WriteString("</li>\n")
			}
			b.WriteString("</ul>\n")
		}
		b.WriteString("</section>\n")
	}

	b.WriteString("</aside>\n</div>\n")

	// Media Library Picker Modal (<dialog closedby="any"> — native modal semantics, no role="dialog" or aria-modal)
	if ct.SupportsMedia {
		b.WriteString("<dialog id=\"rg-media-modal\" class=\"rg-dialog rg-dialog-wide\" closedby=\"any\" aria-labelledby=\"rg-media-modal-title\">\n")
		b.WriteString("  <div class=\"rg-toolbar\"><strong id=\"rg-media-modal-title\">Select or Upload Media</strong><button type=\"button\" class=\"rg-btn rg-btn-sm\" data-rg-close-dialog=\"rg-media-modal\">Close (Esc)</button></div>\n")
		b.WriteString("  <div class=\"rg-grid-2col\">\n")
		b.WriteString("    <div>\n")
		b.WriteString("      <input class=\"rg-input\" type=\"search\" placeholder=\"Filter library by filename or alt text...\" aria-label=\"Search media in modal\" data-rg-media-modal-search=\"true\" autocorrect=\"off\" autocapitalize=\"none\" spellcheck=\"false\">\n")
		b.WriteString("      <div class=\"rg-media-grid rg-media-modal-grid\" data-rg-media-modal-list=\"true\">\n")
		for _, m := range mediaItems {
			fmt.Fprintf(&b, "        <button type=\"button\" class=\"rg-card rg-media-pick-card\" data-rg-pick-media-id=%q data-rg-pick-media-url=%q data-rg-pick-media-alt=%q data-rg-pick-media-caption=%q data-rg-pick-media-name=%q>",
				html.EscapeString(m.ID), html.EscapeString(m.URL), html.EscapeString(m.AltText), html.EscapeString(m.Caption), html.EscapeString(m.Filename))
			if strings.HasPrefix(m.MIMEType, "image/") {
				fmt.Fprintf(&b, "<img class=\"rg-media-thumb\" src=%q alt=%q loading=\"lazy\">", html.EscapeString(m.URL), html.EscapeString(m.AltText))
			}
			fmt.Fprintf(&b, "<strong>%s</strong><small class=\"rg-help\">%s</small></button>\n",
				html.EscapeString(m.Filename), html.EscapeString(m.MIMEType))
		}
		b.WriteString("      </div>\n    </div>\n")
		b.WriteString("    <div class=\"rg-card\">\n")
		b.WriteString("      <h3 class=\"rg-card-title\">Upload New File</h3>\n")
		fmt.Fprintf(&b, "      <form data-rg-modal-upload-form=\"true\" data-rg-upload-endpoint=\"%s/api/media\" data-rg-csrf=%q>\n", escPrefix, html.EscapeString(csrfToken))
		b.WriteString("        <div class=\"rg-field\"><label class=\"rg-label\" for=\"mm-file\">Choose File *</label><input id=\"mm-file\" class=\"rg-input\" type=\"file\" name=\"file\" required></div>\n")
		b.WriteString("        <div class=\"rg-field\"><label class=\"rg-label\" for=\"mm-alt\">Alternative Text</label><input id=\"mm-alt\" class=\"rg-input\" type=\"text\" name=\"alt_text\" placeholder=\"Describe image for screen readers\"></div>\n")
		b.WriteString("        <div class=\"rg-field\"><label class=\"rg-label\" for=\"mm-cap\">Caption</label><input id=\"mm-cap\" class=\"rg-input\" type=\"text\" name=\"caption\"></div>\n")
		b.WriteString("        <button class=\"rg-btn rg-btn-primary\" type=\"submit\">Upload &amp; Select</button>\n")
		b.WriteString("        <p class=\"rg-help\" data-rg-modal-upload-status=\"true\"></p>\n")
		b.WriteString("      </form>\n    </div>\n  </div>\n</dialog>\n")
	}

	return b.String()
}

func renderTaxonomiesV5Body(prefix string, specs []TaxonomySpec, activeTaxonomy, search string, terms []Term, usageCounts map[string]int, editTerm *Term, csrfToken string) string {
	var b strings.Builder
	escPrefix := html.EscapeString(prefix)

	var activeSpec TaxonomySpec
	if len(specs) > 0 {
		activeSpec = specs[0]
	}
	for _, sp := range specs {
		if sp.Slug == activeTaxonomy {
			activeSpec = sp
			break
		}
	}

	termNames := make(map[string]string, len(terms))
	for _, tm := range terms {
		termNames[tm.ID] = tm.Name
	}

	var filtered []Term
	needle := strings.ToLower(strings.TrimSpace(search))
	for _, tm := range terms {
		if activeSpec.Slug != "" && tm.Taxonomy != activeSpec.Slug {
			continue
		}
		if needle != "" && !strings.Contains(strings.ToLower(tm.Name), needle) && !strings.Contains(strings.ToLower(tm.Slug), needle) {
			continue
		}
		filtered = append(filtered, tm)
	}

	b.WriteString("<div class=\"rg-page-header\"><div>")
	fmt.Fprintf(&b, "<h1 class=\"rg-page-title\">%s</h1><p class=\"rg-subtitle\">Organize content with hierarchical categories (cycle-guarded) and flat tags.</p></div></div>\n",
		html.EscapeString(activeSpec.Title))

	if len(specs) > 1 {
		b.WriteString("<div class=\"rg-toolbar\" role=\"tablist\" aria-label=\"Taxonomies\"><div class=\"rg-inline-form\">")
		for _, sp := range specs {
			cls := "rg-btn rg-btn-sm"
			if sp.Slug == activeSpec.Slug {
				cls += " rg-btn-primary"
			}
			fmt.Fprintf(&b, "<a class=%q href=\"%s/taxonomies?taxonomy=%s\">%s</a>",
				cls, escPrefix, html.EscapeString(url.QueryEscape(sp.Slug)), html.EscapeString(sp.Title))
		}
		b.WriteString("</div>")
		fmt.Fprintf(&b, "<search><form class=\"rg-inline-form\" method=\"get\" action=\"%s/taxonomies\"><input type=\"hidden\" name=\"taxonomy\" value=%q><input class=\"rg-input\" type=\"search\" name=\"q\" value=%q placeholder=\"Search %s...\" aria-label=\"Search terms\" autocorrect=\"off\" autocapitalize=\"none\" spellcheck=\"false\"><button class=\"rg-btn\" type=\"submit\">Search</button></form></search></div>\n",
			escPrefix, html.EscapeString(activeSpec.Slug), html.EscapeString(search), html.EscapeString(activeSpec.Title))
	}

	b.WriteString("<div class=\"rg-grid-2col\">\n")
	// Left column: Add New / Edit Term
	b.WriteString("<section class=\"rg-card\">")
	formAction := escPrefix + "/taxonomies"
	formHeading := "Add New " + singularName(activeSpec.SingularTitle, activeSpec.Title)
	submitLbl := formHeading
	var curName, curSlug, curParent, curDesc string
	if editTerm != nil {
		formAction = fmt.Sprintf("%s/taxonomies/%s/edit", escPrefix, html.EscapeString(url.PathEscape(editTerm.ID)))
		formHeading = "Edit " + editTerm.Name
		submitLbl = "Update Term"
		curName = editTerm.Name
		curSlug = editTerm.Slug
		curParent = editTerm.ParentID
		curDesc = editTerm.Description
	}
	fmt.Fprintf(&b, "<h2 class=\"rg-card-title\">%s</h2><form method=\"post\" action=%q>\n", html.EscapeString(formHeading), formAction)
	fmt.Fprintf(&b, "  <input type=\"hidden\" name=\"_csrf\" value=%q>\n", html.EscapeString(csrfToken))
	fmt.Fprintf(&b, "  <input type=\"hidden\" name=\"taxonomy\" value=%q>\n", html.EscapeString(activeSpec.Slug))
	fmt.Fprintf(&b, "  <div class=\"rg-field\"><label class=\"rg-label\" for=\"tax-name\">Name *</label><input id=\"tax-name\" class=\"rg-input\" type=\"text\" name=\"name\" value=%q required></div>\n", html.EscapeString(curName))
	fmt.Fprintf(&b, "  <div class=\"rg-field\"><label class=\"rg-label\" for=\"tax-slug\">Slug</label><input id=\"tax-slug\" class=\"rg-input\" type=\"text\" name=\"slug\" value=%q autocorrect=\"off\" autocapitalize=\"none\" spellcheck=\"false\"><p class=\"rg-help\">URL-friendly lowercase identifier.</p></div>\n", html.EscapeString(curSlug))
	if activeSpec.Hierarchical {
		b.WriteString("  <div class=\"rg-field\"><label class=\"rg-label\" for=\"tax-parent\">Parent " + html.EscapeString(singularName(activeSpec.SingularTitle, activeSpec.Title)) + "</label><select id=\"tax-parent\" class=\"rg-select\" name=\"parent_id\"><option value=\"\">None (Top-Level)</option>")
		for _, tm := range terms {
			if tm.Taxonomy == activeSpec.Slug && (editTerm == nil || tm.ID != editTerm.ID) {
				sel := ""
				if tm.ID == curParent {
					sel = " selected"
				}
				fmt.Fprintf(&b, "<option value=%q%s>%s</option>", html.EscapeString(tm.ID), sel, html.EscapeString(tm.Name))
			}
		}
		b.WriteString("</select></div>\n")
	}
	fmt.Fprintf(&b, "  <div class=\"rg-field\"><label class=\"rg-label\" for=\"tax-desc\">Description</label><textarea id=\"tax-desc\" class=\"rg-textarea\" name=\"description\" rows=\"3\">%s</textarea></div>\n", html.EscapeString(curDesc))
	b.WriteString("  <div class=\"rg-inline-form\"><button class=\"rg-btn rg-btn-primary\" type=\"submit\">" + html.EscapeString(submitLbl) + "</button>")
	if editTerm != nil {
		fmt.Fprintf(&b, "<a class=\"rg-btn\" href=\"%s/taxonomies?taxonomy=%s\">Cancel</a>", escPrefix, html.EscapeString(url.QueryEscape(activeSpec.Slug)))
	}
	b.WriteString("</div>\n</form></section>\n")

	// Right column: Terms Table + Bulk Delete
	b.WriteString("<div>\n")
	taxBulkID := "rg-tax-bulk-form"
	fmt.Fprintf(&b, "<form id=%q class=\"rg-toolbar\" method=\"post\" action=\"%s/taxonomies/bulk-delete\"><input type=\"hidden\" name=\"_csrf\" value=%q><input type=\"hidden\" name=\"taxonomy\" value=%q><div class=\"rg-inline-form\"><button class=\"rg-btn rg-btn-sm rg-btn-danger\" type=\"submit\">Delete Selected Terms</button></div><span class=\"rg-help\">%d terms</span></form>\n",
		taxBulkID, escPrefix, html.EscapeString(csrfToken), html.EscapeString(activeSpec.Slug), len(filtered))

	fmt.Fprintf(&b, "<div class=\"rg-table-wrap\" tabindex=\"0\" role=\"region\" aria-label=%q><table class=\"rg-table\"><caption class=\"visually-hidden\">%s terms</caption><thead><tr>",
		html.EscapeString(activeSpec.Title), html.EscapeString(activeSpec.Title))
	fmt.Fprintf(&b, "<th scope=\"col\"><input type=\"checkbox\" data-rg-select-all=%q aria-label=\"Select all terms\"></th>", taxBulkID)
	b.WriteString("<th scope=\"col\">Name</th><th scope=\"col\">Description</th><th scope=\"col\">Slug</th><th scope=\"col\">Count</th></tr></thead><tbody>\n")
	if len(filtered) == 0 {
		b.WriteString("<tr><td colspan=\"5\" class=\"rg-help\">No terms found.</td></tr>\n")
	}
	for _, tm := range filtered {
		parentPrefix := ""
		if tm.ParentID != "" && termNames[tm.ParentID] != "" {
			parentPrefix = "— "
		}
		cnt := usageCounts[tm.ID]
		b.WriteString("<tr class=\"rg-list-row\">")
		fmt.Fprintf(&b, "<td><input type=\"checkbox\" name=\"ids\" value=%q form=%q aria-label=%q></td>",
			html.EscapeString(tm.ID), taxBulkID, html.EscapeString("Select "+tm.Name))
		fmt.Fprintf(&b, "<td><strong>%s%s</strong>", parentPrefix, html.EscapeString(tm.Name))
		if tm.ParentID != "" && termNames[tm.ParentID] != "" {
			fmt.Fprintf(&b, " <small class=\"rg-help\">(child of %s)</small>", html.EscapeString(termNames[tm.ParentID]))
		}
		b.WriteString("<div class=\"rg-row-actions\">")
		fmt.Fprintf(&b, "<a href=\"%s/taxonomies?taxonomy=%s&amp;edit=%s\">Edit</a> <span aria-hidden=\"true\">|</span> ",
			escPrefix, html.EscapeString(url.QueryEscape(tm.Taxonomy)), html.EscapeString(url.QueryEscape(tm.ID)))
		fmt.Fprintf(&b, "<form class=\"rg-inline-form\" method=\"post\" action=\"%s/taxonomies/%s/delete\" data-rg-confirm=%q><input type=\"hidden\" name=\"_csrf\" value=%q><button class=\"rg-link-btn rg-link-danger\" type=\"submit\">Delete</button></form>",
			escPrefix, html.EscapeString(url.PathEscape(tm.ID)), html.EscapeString("Delete term "+tm.Name+"?"), html.EscapeString(csrfToken))
		b.WriteString("</div></td>")
		fmt.Fprintf(&b, "<td>%s</td><td><code>%s</code></td>", html.EscapeString(tm.Description), html.EscapeString(tm.Slug))
		fmt.Fprintf(&b, "<td><a class=\"rg-badge\" href=\"%s/cms/post?term=%s\">%d</a></td></tr>\n",
			escPrefix, html.EscapeString(url.QueryEscape(tm.ID)), cnt)
	}
	b.WriteString("</tbody></table></div>\n</div>\n</div>\n")
	return b.String()
}

func renderMediaLibraryV5Body(prefix string, res MediaListResult, q MediaQuery, selected *MediaItem, selectedRefs []MediaUsageRef, canDelete bool, csrfToken string) string {
	var b strings.Builder
	escPrefix := html.EscapeString(prefix)

	b.WriteString("<div class=\"rg-page-header\"><div><h1 class=\"rg-page-title\">Media Library</h1><p class=\"rg-subtitle\">Grid &amp; List views, resumable chunked uploads, attachment metadata, reference tracking, and safe deletion.</p></div></div>\n")

	// Selected Attachment Details Inspector Card (when ?item={id} or /admin/media/{id})
	if selected != nil {
		b.WriteString("<section class=\"rg-card\" aria-labelledby=\"att-details-heading\">\n")
		fmt.Fprintf(&b, "  <div class=\"rg-toolbar\"><h2 id=\"att-details-heading\" class=\"rg-card-title\">Attachment Details — %s</h2><a class=\"rg-btn rg-btn-sm\" href=\"%s/media?mode=%s\">Close Details</a></div>\n",
			html.EscapeString(selected.Filename), escPrefix, html.EscapeString(res.Mode))
		b.WriteString("  <div class=\"rg-grid-2col\"><div>\n")
		if strings.HasPrefix(selected.MIMEType, "image/") {
			fmt.Fprintf(&b, "    <img class=\"rg-media-preview-large\" src=%q alt=%q>\n", html.EscapeString(selected.URL), html.EscapeString(selected.AltText))
		}
		fmt.Fprintf(&b, "    <p class=\"rg-help\"><strong>MIME:</strong> <code>%s</code> · <strong>Size:</strong> %d bytes", html.EscapeString(selected.MIMEType), selected.SizeBytes)
		if selected.Width > 0 && selected.Height > 0 {
			fmt.Fprintf(&b, " · <strong>Dimensions:</strong> %dx%d px", selected.Width, selected.Height)
		}
		b.WriteString("</p>\n")
		fmt.Fprintf(&b, "    <p class=\"rg-help\"><strong>SHA-256:</strong> <code>%s</code></p>\n", html.EscapeString(selected.SHA256))
		fmt.Fprintf(&b, "    <div class=\"rg-field\"><label class=\"rg-label\" for=\"att-file-url\">File URL</label><div class=\"rg-inline-form\"><input id=\"att-file-url\" class=\"rg-input\" type=\"text\" value=%q readonly><button type=\"button\" class=\"rg-btn rg-btn-sm\" data-rg-copy-target=\"att-file-url\">Copy URL</button></div></div>\n",
			html.EscapeString(selected.URL))
		b.WriteString("    <h3 class=\"rg-label\">Used In Content</h3>\n")
		if len(selectedRefs) == 0 {
			b.WriteString("    <p class=\"rg-help\">Unattached — not currently referenced by any post or page.</p>\n")
		} else {
			b.WriteString("    <ul class=\"rg-activity-list\" role=\"list\">\n")
			for _, ref := range selectedRefs {
				fmt.Fprintf(&b, "      <li><a href=\"%s/cms/%s/%s\"><strong>%s</strong></a> <span class=\"rg-badge\">%s · %s</span></li>\n",
					escPrefix, html.EscapeString(ref.ContentType), html.EscapeString(url.PathEscape(ref.ContentID)),
					html.EscapeString(ref.Title), html.EscapeString(ref.ContentType), html.EscapeString(ref.UsageKind))
			}
			b.WriteString("    </ul>\n")
		}
		b.WriteString("  </div><div>\n")
		fmt.Fprintf(&b, "    <form method=\"post\" action=\"%s/media/%s/edit\">\n", escPrefix, html.EscapeString(url.PathEscape(selected.ID)))
		fmt.Fprintf(&b, "      <input type=\"hidden\" name=\"_csrf\" value=%q>\n", html.EscapeString(csrfToken))
		fmt.Fprintf(&b, "      <div class=\"rg-field\"><label class=\"rg-label\" for=\"att-title\">Title</label><input id=\"att-title\" class=\"rg-input\" type=\"text\" name=\"title\" value=%q></div>\n", html.EscapeString(selected.Title))
		fmt.Fprintf(&b, "      <div class=\"rg-field\"><label class=\"rg-label\" for=\"att-alt\">Alternative Text</label><input id=\"att-alt\" class=\"rg-input\" type=\"text\" name=\"alt_text\" value=%q placeholder=\"Describe the purpose of the image\"></div>\n", html.EscapeString(selected.AltText))
		fmt.Fprintf(&b, "      <div class=\"rg-field\"><label class=\"rg-label\" for=\"att-cap\">Caption</label><input id=\"att-cap\" class=\"rg-input\" type=\"text\" name=\"caption\" value=%q></div>\n", html.EscapeString(selected.Caption))
		fmt.Fprintf(&b, "      <div class=\"rg-field\"><label class=\"rg-label\" for=\"att-desc\">Description</label><textarea id=\"att-desc\" class=\"rg-textarea\" name=\"description\" rows=\"3\">%s</textarea></div>\n", html.EscapeString(selected.Description))
		b.WriteString("      <button class=\"rg-btn rg-btn-primary\" type=\"submit\">Save Attachment Details</button>\n    </form>\n")
		if canDelete {
			b.WriteString("    <hr>\n")
			fmt.Fprintf(&b, "    <form method=\"post\" action=\"%s/media/%s/delete\" data-rg-confirm=%q>\n",
				escPrefix, html.EscapeString(url.PathEscape(selected.ID)), html.EscapeString("Delete "+selected.Filename+"?"))
			fmt.Fprintf(&b, "      <input type=\"hidden\" name=\"_csrf\" value=%q>\n      <input type=\"hidden\" name=\"confirm\" value=\"true\">\n", html.EscapeString(csrfToken))
			if len(selectedRefs) > 0 {
				fmt.Fprintf(&b, "      <p class=\"rg-field-error\">Referenced by %d content item(s). Check Force Delete to detach and remove:</p>\n", len(selectedRefs))
				b.WriteString("      <label class=\"rg-inline-form\"><input type=\"checkbox\" name=\"force\" value=\"true\" required> Force detach &amp; delete permanently</label>\n")
			}
			b.WriteString("      <button class=\"rg-btn rg-btn-sm rg-btn-danger\" type=\"submit\">Delete Permanently</button>\n    </form>\n")
		}
		b.WriteString("  </div></div>\n</section>\n")
	}

	// Upload Dropzone + Resumable Chunked Uploader + Multipart Baseline
	fmt.Fprintf(&b, "<section id=\"upload-asset\" class=\"rg-card\" aria-label=\"Upload media\" data-rg-resumable-uploader=\"true\" data-rg-session-endpoint=\"%s/api/media/uploads\" data-rg-csrf=%q>\n",
		escPrefix, html.EscapeString(csrfToken))
	b.WriteString("  <div class=\"rg-toolbar\"><h2 class=\"rg-card-title\">Add New Media File</h2><span class=\"rg-help\">Drag &amp; drop or choose file (supports chunked upload progress, cancel &amp; interrupted resume)</span></div>\n")
	fmt.Fprintf(&b, "  <form method=\"post\" action=\"%s/media\" enctype=\"multipart/form-data\" data-rg-upload-form=\"true\">\n", escPrefix)
	fmt.Fprintf(&b, "    <input type=\"hidden\" name=\"_csrf\" value=%q>\n", html.EscapeString(csrfToken))
	b.WriteString("    <div class=\"rg-grid-2col\"><div>\n")
	b.WriteString("      <div class=\"rg-field\"><label class=\"rg-label\" for=\"media-file\">File *</label><input id=\"media-file\" class=\"rg-input\" type=\"file\" name=\"file\" required></div>\n")
	b.WriteString("      <div class=\"rg-field\"><label class=\"rg-label\" for=\"media-title\">Title</label><input id=\"media-title\" class=\"rg-input\" type=\"text\" name=\"title\"></div>\n")
	b.WriteString("    </div><div>\n")
	b.WriteString("      <div class=\"rg-field\"><label class=\"rg-label\" for=\"media-alt\">Alternative Text</label><input id=\"media-alt\" class=\"rg-input\" type=\"text\" name=\"alt_text\" placeholder=\"Describe the image for screen readers...\"></div>\n")
	b.WriteString("      <div class=\"rg-field\"><label class=\"rg-label\" for=\"media-cap\">Caption</label><input id=\"media-cap\" class=\"rg-input\" type=\"text\" name=\"caption\"></div>\n")
	b.WriteString("    </div></div>\n")
	b.WriteString("    <div class=\"rg-inline-form\"><button class=\"rg-btn rg-btn-primary\" type=\"submit\">Upload to Library</button>")
	b.WriteString("<button type=\"button\" class=\"rg-btn rg-btn-sm\" data-rg-upload-cancel=\"true\" hidden>Cancel Upload</button>")
	b.WriteString("<button type=\"button\" class=\"rg-btn rg-btn-sm rg-btn-primary\" data-rg-upload-resume=\"true\" hidden>Resume Interrupted Upload</button>")
	b.WriteString("<progress class=\"rg-progress\" max=\"100\" value=\"0\" data-rg-upload-progress=\"true\" hidden></progress>")
	b.WriteString("<span class=\"rg-help\" data-rg-upload-status=\"true\" role=\"status\"></span></div>\n")
	b.WriteString("  </form>\n</section>\n")

	// Toolbar: Grid/List mode toggle + MIME group + Month + Search
	b.WriteString("<div class=\"rg-toolbar\">\n  <div class=\"rg-inline-form\">\n")
	gridCls, listCls := "rg-btn rg-btn-sm", "rg-btn rg-btn-sm"
	if res.Mode == "list" {
		listCls += " rg-btn-primary"
	} else {
		gridCls += " rg-btn-primary"
	}
	fmt.Fprintf(&b, "    <a class=%q href=\"%s/media?mode=grid&amp;mime=%s&amp;q=%s\">Grid View</a>",
		gridCls, escPrefix, html.EscapeString(url.QueryEscape(q.MIMEFilter)), html.EscapeString(url.QueryEscape(q.Search)))
	fmt.Fprintf(&b, "    <a class=%q href=\"%s/media?mode=list&amp;mime=%s&amp;q=%s\">List View</a>\n",
		listCls, escPrefix, html.EscapeString(url.QueryEscape(q.MIMEFilter)), html.EscapeString(url.QueryEscape(q.Search)))

	fmt.Fprintf(&b, "    <search><form class=\"rg-inline-form\" method=\"get\" action=\"%s/media\">", escPrefix)
	fmt.Fprintf(&b, "<input type=\"hidden\" name=\"mode\" value=%q>", html.EscapeString(res.Mode))
	b.WriteString("<select class=\"rg-select\" name=\"mime\" aria-label=\"Filter by media type\">")
	for _, mOpt := range []struct{ val, lbl string }{
		{"", "All media items"},
		{"image", "Images"},
		{"document", "Documents"},
		{"audio", "Audio"},
		{"video", "Video"},
		{"unattached", "Unattached"},
	} {
		sel := ""
		if q.MIMEFilter == mOpt.val {
			sel = " selected"
		}
		fmt.Fprintf(&b, "<option value=%q%s>%s</option>", mOpt.val, sel, mOpt.lbl)
	}
	b.WriteString("</select>")
	if len(res.AvailableMonths) > 0 {
		b.WriteString("<select class=\"rg-select\" name=\"month\" aria-label=\"Filter by upload month\"><option value=\"\">All dates</option>")
		for _, mo := range res.AvailableMonths {
			sel := ""
			if q.Month == mo {
				sel = " selected"
			}
			fmt.Fprintf(&b, "<option value=%q%s>%s</option>", html.EscapeString(mo), sel, html.EscapeString(mo))
		}
		b.WriteString("</select>")
	}
	fmt.Fprintf(&b, "<input class=\"rg-input\" type=\"search\" name=\"q\" value=%q placeholder=\"Search media...\" aria-label=\"Search media\" autocorrect=\"off\" autocapitalize=\"none\" spellcheck=\"false\">", html.EscapeString(q.Search))
	b.WriteString("<button class=\"rg-btn\" type=\"submit\">Filter</button></form></search>\n  </div>\n")
	fmt.Fprintf(&b, "  <span class=\"rg-help\">%d items</span>\n</div>\n", res.Total)

	if len(res.Items) == 0 {
		b.WriteString("<section class=\"rg-card\"><p class=\"rg-help\">No media files match your current filter. Upload a file above to get started.</p></section>\n")
		return b.String()
	}

	if res.Mode == "list" {
		mediaBulkID := "rg-media-bulk-form"
		if canDelete {
			fmt.Fprintf(&b, "<form id=%q class=\"rg-toolbar\" method=\"post\" action=\"%s/media/bulk-delete\"><input type=\"hidden\" name=\"_csrf\" value=%q><div class=\"rg-inline-form\"><label class=\"rg-inline-form\"><input type=\"checkbox\" name=\"confirm\" value=\"true\" required> Confirm bulk delete</label><button class=\"rg-btn rg-btn-sm rg-btn-danger\" type=\"submit\">Delete Selected</button></div></form>\n",
				mediaBulkID, escPrefix, html.EscapeString(csrfToken))
		}
		b.WriteString("<div class=\"rg-table-wrap\" tabindex=\"0\" role=\"region\" aria-label=\"Media library table\"><table class=\"rg-table\"><caption class=\"visually-hidden\">Media library</caption><thead><tr>")
		if canDelete {
			fmt.Fprintf(&b, "<th scope=\"col\"><input type=\"checkbox\" data-rg-select-all=%q aria-label=\"Select all media\"></th>", mediaBulkID)
		}
		b.WriteString("<th scope=\"col\">File</th><th scope=\"col\">Author</th><th scope=\"col\">Used In</th><th scope=\"col\">Alt Text</th><th scope=\"col\">Date</th></tr></thead><tbody>\n")
		for _, it := range res.Items {
			detHref := fmt.Sprintf("%s/media?mode=list&amp;item=%s", escPrefix, html.EscapeString(url.QueryEscape(it.ID)))
			b.WriteString("<tr class=\"rg-list-row\">")
			if canDelete {
				fmt.Fprintf(&b, "<td><input type=\"checkbox\" name=\"ids\" value=%q form=%q aria-label=%q></td>",
					html.EscapeString(it.ID), mediaBulkID, html.EscapeString("Select "+it.Filename))
			}
			fmt.Fprintf(&b, "<td><a href=%q><strong>%s</strong></a><br><small class=\"rg-help\">%s · %d B</small><div class=\"rg-row-actions\"><a href=%q>Edit Details</a> <span aria-hidden=\"true\">|</span> <a href=%q target=\"_blank\" rel=\"noopener\">View File</a></div></td>",
				detHref, html.EscapeString(it.Filename), html.EscapeString(it.MIMEType), it.SizeBytes, detHref, html.EscapeString(it.URL))
			fmt.Fprintf(&b, "<td>%s</td>", html.EscapeString(it.UploadedBy))
			uCnt := res.UsageCounts[it.ID]
			if uCnt == 0 {
				b.WriteString("<td><span class=\"rg-help\">Unattached</span></td>")
			} else {
				fmt.Fprintf(&b, "<td><a class=\"rg-badge rg-badge-info\" href=%q>%d item(s)</a></td>", detHref, uCnt)
			}
			if strings.HasPrefix(it.MIMEType, "image/") && it.AltText == "" {
				b.WriteString("<td><span class=\"rg-badge rg-badge-warning\">Missing alt text</span></td>")
			} else {
				fmt.Fprintf(&b, "<td>%s</td>", html.EscapeString(it.AltText))
			}
			fmt.Fprintf(&b, "<td>%s</td></tr>\n", html.EscapeString(it.CreatedAt.UTC().Format("2006-01-02")))
		}
		b.WriteString("</tbody></table></div>\n")
	} else {
		b.WriteString("<div class=\"rg-media-grid\">\n")
		for _, it := range res.Items {
			detHref := fmt.Sprintf("%s/media?mode=grid&amp;item=%s", escPrefix, html.EscapeString(url.QueryEscape(it.ID)))
			b.WriteString("<article class=\"rg-card\">\n")
			if strings.HasPrefix(it.MIMEType, "image/") {
				fmt.Fprintf(&b, "  <a href=%q><img class=\"rg-media-thumb\" src=%q alt=%q loading=\"lazy\"></a>\n",
					detHref, html.EscapeString(it.URL), html.EscapeString(it.AltText))
			}
			fmt.Fprintf(&b, "  <strong><a href=%q>%s</a></strong><p class=\"rg-help\">%s · %d bytes",
				detHref, html.EscapeString(it.Filename), html.EscapeString(it.MIMEType), it.SizeBytes)
			if it.Width > 0 && it.Height > 0 {
				fmt.Fprintf(&b, " · %dx%d", it.Width, it.Height)
			}
			if uCnt := res.UsageCounts[it.ID]; uCnt > 0 {
				fmt.Fprintf(&b, " · Used in %d", uCnt)
			}
			b.WriteString("</p>\n  <div class=\"rg-inline-form\">")
			fmt.Fprintf(&b, "<a class=\"rg-btn rg-btn-sm\" href=%q>Details</a>", detHref)
			if canDelete && res.UsageCounts[it.ID] == 0 {
				fmt.Fprintf(&b, "<form method=\"post\" action=\"%s/media/%s/delete\" data-rg-confirm=%q><input type=\"hidden\" name=\"_csrf\" value=%q><input type=\"hidden\" name=\"confirm\" value=\"true\"><button class=\"rg-btn rg-btn-sm rg-btn-danger\" type=\"submit\">Delete</button></form>",
					escPrefix, html.EscapeString(url.PathEscape(it.ID)), html.EscapeString("Delete "+it.Filename+"?"), html.EscapeString(csrfToken))
			}
			b.WriteString("</div>\n</article>\n")
		}
		b.WriteString("</div>\n")
	}
	return b.String()
}

func renderCommentsV5Body(prefix string, res CommentListResult, q CommentQuery, editComment *Comment, csrfToken string) string {
	var b strings.Builder
	escPrefix := html.EscapeString(prefix)
	base := escPrefix + "/comments"

	b.WriteString("<div class=\"rg-page-header\"><div><h1 class=\"rg-page-title\">Comments &amp; Moderation</h1><p class=\"rg-subtitle\">Approve, reply inline, quarantine spam, or trash reader discussions.</p></div></div>\n")

	if editComment != nil {
		b.WriteString("<section class=\"rg-card\" aria-labelledby=\"edit-cmt-heading\">\n")
		fmt.Fprintf(&b, "  <div class=\"rg-toolbar\"><h2 id=\"edit-cmt-heading\" class=\"rg-card-title\">Edit Comment by %s</h2><a class=\"rg-btn rg-btn-sm\" href=%q>Cancel</a></div>\n",
			html.EscapeString(editComment.AuthorName), base)
		fmt.Fprintf(&b, "  <form method=\"post\" action=\"%s/%s/edit\">\n", base, html.EscapeString(url.PathEscape(editComment.ID)))
		fmt.Fprintf(&b, "    <input type=\"hidden\" name=\"_csrf\" value=%q>\n", html.EscapeString(csrfToken))
		b.WriteString("    <div class=\"rg-grid-2col\"><div>\n")
		fmt.Fprintf(&b, "      <div class=\"rg-field\"><label class=\"rg-label\" for=\"ec-name\">Author Name</label><input id=\"ec-name\" class=\"rg-input\" type=\"text\" name=\"author_name\" value=%q required></div>\n", html.EscapeString(editComment.AuthorName))
		fmt.Fprintf(&b, "      <div class=\"rg-field\"><label class=\"rg-label\" for=\"ec-email\">Author Email</label><input id=\"ec-email\" class=\"rg-input\" type=\"email\" name=\"author_email\" value=%q autocorrect=\"off\" autocapitalize=\"none\" spellcheck=\"false\"></div>\n", html.EscapeString(editComment.AuthorEmail))
		b.WriteString("    </div><div>\n")
		fmt.Fprintf(&b, "      <div class=\"rg-field\"><label class=\"rg-label\" for=\"ec-url\">Author URL</label><input id=\"ec-url\" class=\"rg-input\" type=\"url\" name=\"author_url\" value=%q autocorrect=\"off\" autocapitalize=\"none\" spellcheck=\"false\"></div>\n", html.EscapeString(editComment.AuthorURL))
		b.WriteString("      <div class=\"rg-field\"><label class=\"rg-label\" for=\"ec-status\">Status</label><select id=\"ec-status\" class=\"rg-select\" name=\"status\">")
		for _, st := range []string{"approved", "pending", "spam", "trash"} {
			sel := ""
			if editComment.Status == st {
				sel = " selected"
			}
			fmt.Fprintf(&b, "<option value=%q%s>%s</option>", st, sel, st)
		}
		b.WriteString("</select></div>\n    </div></div>\n")
		fmt.Fprintf(&b, "    <div class=\"rg-field\"><label class=\"rg-label\" for=\"ec-body\">Comment *</label><textarea id=\"ec-body\" class=\"rg-textarea\" name=\"body\" rows=\"4\" required>%s</textarea></div>\n", html.EscapeString(editComment.Body))
		b.WriteString("    <button class=\"rg-btn rg-btn-primary\" type=\"submit\">Update Comment</button>\n  </form>\n</section>\n")
	}

	// Status tabs + Search
	b.WriteString("<div class=\"rg-toolbar\"><nav aria-label=\"Comment moderation views\"><ul class=\"rg-status-tabs\" role=\"list\">")
	for _, tb := range []struct {
		val   string
		label string
		count int
	}{
		{"", "All", res.Counts.All},
		{"mine", "Mine", res.Counts.Mine},
		{"pending", "Pending", res.Counts.Pending},
		{"approved", "Approved", res.Counts.Approved},
		{"spam", "Spam", res.Counts.Spam},
		{"trash", "Trash", res.Counts.Trash},
	} {
		cls := "rg-btn rg-btn-sm"
		cur := ""
		if q.Status == tb.val {
			cls += " rg-btn-primary"
			cur = " aria-current=\"page\""
		}
		fmt.Fprintf(&b, "<li><a class=%q href=\"%s?status=%s\"%s>%s (%d)</a></li>", cls, base, tb.val, cur, tb.label, tb.count)
	}
	b.WriteString("</ul></nav>")
	fmt.Fprintf(&b, "<search><form class=\"rg-inline-form\" method=\"get\" action=%q><input type=\"hidden\" name=\"status\" value=%q><input class=\"rg-input\" type=\"search\" name=\"q\" value=%q placeholder=\"Search comments...\" aria-label=\"Search comments\" autocorrect=\"off\" autocapitalize=\"none\" spellcheck=\"false\"><button class=\"rg-btn\" type=\"submit\">Search</button></form></search></div>\n",
		base, html.EscapeString(q.Status), html.EscapeString(q.Search))

	cmtBulkID := "rg-comments-bulk-form"
	b.WriteString("<div class=\"rg-toolbar\">\n")
	fmt.Fprintf(&b, "  <form id=%q class=\"rg-inline-form\" method=\"post\" action=\"%s/bulk\">\n", cmtBulkID, base)
	fmt.Fprintf(&b, "    <input type=\"hidden\" name=\"_csrf\" value=%q>\n", html.EscapeString(csrfToken))
	b.WriteString("    <select class=\"rg-select\" name=\"action\" aria-label=\"Bulk comment actions\">")
	b.WriteString("<option value=\"\">Bulk actions</option>")
	if q.Status == "trash" || q.Status == "spam" {
		b.WriteString("<option value=\"restore\">Restore</option><option value=\"delete_permanently\">Delete Permanently</option>")
	} else {
		b.WriteString("<option value=\"approve\">Approve</option><option value=\"unapprove\">Unapprove</option><option value=\"spam\">Mark as Spam</option><option value=\"trash\">Move to Trash</option>")
	}
	b.WriteString("</select>\n")
	if q.Status == "trash" || q.Status == "spam" {
		b.WriteString("    <label class=\"rg-inline-form\"><input type=\"checkbox\" name=\"confirm\" value=\"true\"> Confirm delete</label>\n")
	}
	b.WriteString("    <button class=\"rg-btn\" type=\"submit\">Apply</button>\n  </form>\n")
	if (q.Status == "spam" && res.Counts.Spam > 0) || (q.Status == "trash" && res.Counts.Trash > 0) {
		fmt.Fprintf(&b, "  <form method=\"post\" action=\"%s/empty\" data-rg-confirm=%q><input type=\"hidden\" name=\"_csrf\" value=%q><input type=\"hidden\" name=\"bucket\" value=%q><button class=\"rg-btn rg-btn-danger\" type=\"submit\">Empty %s</button></form>\n",
			base, html.EscapeString("Permanently delete all "+q.Status+" comments?"), html.EscapeString(csrfToken), html.EscapeString(q.Status), html.EscapeString(strings.ToUpper(q.Status[:1])+q.Status[1:]))
	}
	fmt.Fprintf(&b, "  <span class=\"rg-help\">%d comments</span>\n</div>\n", res.Total)

	b.WriteString("<div class=\"rg-table-wrap\" tabindex=\"0\" role=\"region\" aria-label=\"Comments moderation table\"><table class=\"rg-table\"><caption class=\"visually-hidden\">Comments</caption><thead><tr>")
	fmt.Fprintf(&b, "<th scope=\"col\"><input type=\"checkbox\" data-rg-select-all=%q aria-label=\"Select all comments\"></th>", cmtBulkID)
	b.WriteString("<th scope=\"col\">Author</th><th scope=\"col\">Comment</th><th scope=\"col\">In Response To</th><th scope=\"col\">Submitted On</th></tr></thead><tbody>\n")
	if len(res.Items) == 0 {
		b.WriteString("<tr><td colspan=\"5\" class=\"rg-help\">No comments match this view.</td></tr>\n")
	}
	for _, cmt := range res.Items {
		b.WriteString("<tr class=\"rg-list-row\">")
		fmt.Fprintf(&b, "<td><input type=\"checkbox\" name=\"ids\" value=%q form=%q aria-label=%q></td>",
			html.EscapeString(cmt.ID), cmtBulkID, html.EscapeString("Select comment by "+cmt.AuthorName))
		fmt.Fprintf(&b, "<td><strong>%s</strong><br><small class=\"rg-help\">%s</small></td>",
			html.EscapeString(cmt.AuthorName), html.EscapeString(cmt.AuthorEmail))
		b.WriteString("<td>")
		if cmt.Status != "approved" {
			fmt.Fprintf(&b, "<span class=\"rg-badge rg-badge-warning\">%s</span> ", html.EscapeString(cmt.Status))
		}
		if cmt.ParentID != "" {
			fmt.Fprintf(&b, "<small class=\"rg-help\">In reply to <code>%s</code></small>", html.EscapeString(cmt.ParentID))
		}
		b.WriteString(cmt.RenderedHTML)
		b.WriteString("<div class=\"rg-row-actions\">")
		if cmt.Status == "trash" || cmt.Status == "spam" {
			fmt.Fprintf(&b, "<form class=\"rg-inline-form\" method=\"post\" action=\"%s/%s/moderate\"><input type=\"hidden\" name=\"_csrf\" value=%q><input type=\"hidden\" name=\"action\" value=\"restore\"><button class=\"rg-link-btn\" type=\"submit\">Restore</button></form> <span aria-hidden=\"true\">|</span> ",
				base, html.EscapeString(url.PathEscape(cmt.ID)), html.EscapeString(csrfToken))
			fmt.Fprintf(&b, "<form class=\"rg-inline-form\" method=\"post\" action=\"%s/%s/delete\" data-rg-confirm=\"Delete comment permanently?\"><input type=\"hidden\" name=\"_csrf\" value=%q><input type=\"hidden\" name=\"confirm\" value=\"true\"><button class=\"rg-link-btn rg-link-danger\" type=\"submit\">Delete Permanently</button></form>",
				base, html.EscapeString(url.PathEscape(cmt.ID)), html.EscapeString(csrfToken))
		} else {
			if cmt.Status != "approved" {
				fmt.Fprintf(&b, "<form class=\"rg-inline-form\" method=\"post\" action=\"%s/%s/moderate\"><input type=\"hidden\" name=\"_csrf\" value=%q><input type=\"hidden\" name=\"action\" value=\"approve\"><button class=\"rg-link-btn\" type=\"submit\">Approve</button></form> <span aria-hidden=\"true\">|</span> ",
					base, html.EscapeString(url.PathEscape(cmt.ID)), html.EscapeString(csrfToken))
			} else {
				fmt.Fprintf(&b, "<form class=\"rg-inline-form\" method=\"post\" action=\"%s/%s/moderate\"><input type=\"hidden\" name=\"_csrf\" value=%q><input type=\"hidden\" name=\"action\" value=\"unapprove\"><button class=\"rg-link-btn\" type=\"submit\">Unapprove</button></form> <span aria-hidden=\"true\">|</span> ",
					base, html.EscapeString(url.PathEscape(cmt.ID)), html.EscapeString(csrfToken))
			}
			fmt.Fprintf(&b, "<a href=\"%s?edit=%s\">Edit</a> <span aria-hidden=\"true\">|</span> ", base, html.EscapeString(url.QueryEscape(cmt.ID)))
			fmt.Fprintf(&b, "<form class=\"rg-inline-form\" method=\"post\" action=\"%s/%s/moderate\"><input type=\"hidden\" name=\"_csrf\" value=%q><input type=\"hidden\" name=\"action\" value=\"spam\"><button class=\"rg-link-btn\" type=\"submit\">Spam</button></form> <span aria-hidden=\"true\">|</span> ",
				base, html.EscapeString(url.PathEscape(cmt.ID)), html.EscapeString(csrfToken))
			fmt.Fprintf(&b, "<form class=\"rg-inline-form\" method=\"post\" action=\"%s/%s/moderate\"><input type=\"hidden\" name=\"_csrf\" value=%q><input type=\"hidden\" name=\"action\" value=\"trash\"><button class=\"rg-link-btn rg-link-danger\" type=\"submit\">Trash</button></form>",
				base, html.EscapeString(url.PathEscape(cmt.ID)), html.EscapeString(csrfToken))
		}
		b.WriteString("</div>")
		if cmt.Status != "trash" && cmt.Status != "spam" {
			b.WriteString("<details class=\"rg-inline-reply\"><summary class=\"rg-link-btn\">Reply</summary>")
			fmt.Fprintf(&b, "<form class=\"rg-inline-form\" method=\"post\" action=\"%s/%s/reply\"><input type=\"hidden\" name=\"_csrf\" value=%q><input type=\"hidden\" name=\"content_id\" value=%q><input class=\"rg-input\" type=\"text\" name=\"body\" placeholder=\"Write an official reply...\" aria-label=\"Reply text\" required><button class=\"rg-btn rg-btn-sm rg-btn-primary\" type=\"submit\">Approve &amp; Reply</button></form></details>",
				base, html.EscapeString(url.PathEscape(cmt.ID)), html.EscapeString(csrfToken), html.EscapeString(cmt.ContentID))
		}
		b.WriteString("</td>")
		fmt.Fprintf(&b, "<td><a href=\"%s/cms/%s/%s\">%s</a></td>",
			escPrefix, html.EscapeString(cmt.ContentType), html.EscapeString(url.PathEscape(cmt.ContentID)), html.EscapeString(cmt.ContentTitle))
		fmt.Fprintf(&b, "<td>%s</td></tr>\n", html.EscapeString(cmt.CreatedAt.UTC().Format("2006-01-02 15:04")))
	}
	b.WriteString("</tbody></table></div>\n")
	return b.String()
}

func renderUsersListV5Body(prefix string, users []UserAccount, roleCounts map[string]int, roles []RoleSpec, postCounts map[string]int, roleFilter, search string, currentUserID string, canCreate, canDelete bool, csrfToken string) string {
	var b strings.Builder
	escPrefix := html.EscapeString(prefix)
	base := escPrefix + "/users"

	b.WriteString("<div class=\"rg-page-header\"><div><h1 class=\"rg-page-title\">Users</h1><p class=\"rg-subtitle\">Role-based accounts, PBKDF2-SHA256 credential security, and content ownership governance.</p></div>")
	b.WriteString("<div class=\"rg-inline-form\">")
	fmt.Fprintf(&b, "<a class=\"rg-btn\" href=\"%s/roles\">Roles &amp; Capabilities</a>", escPrefix)
	if canCreate {
		fmt.Fprintf(&b, "<a class=\"rg-btn rg-btn-primary\" href=\"%s/new\">Add New User</a>", base)
	}
	b.WriteString("</div></div>\n")

	b.WriteString("<div class=\"rg-toolbar\"><nav aria-label=\"Filter users by role\"><ul class=\"rg-status-tabs\" role=\"list\">")
	allCls := "rg-btn rg-btn-sm"
	if roleFilter == "" || roleFilter == "all" {
		allCls += " rg-btn-primary"
	}
	fmt.Fprintf(&b, "<li><a class=%q href=%q>All (%d)</a></li>", allCls, base, roleCounts["all"])
	for _, r := range roles {
		cnt := roleCounts[r.Slug]
		if cnt == 0 && roleFilter != r.Slug {
			continue
		}
		cls := "rg-btn rg-btn-sm"
		if roleFilter == r.Slug {
			cls += " rg-btn-primary"
		}
		fmt.Fprintf(&b, "<li><a class=%q href=\"%s?role=%s\">%s (%d)</a></li>",
			cls, base, html.EscapeString(url.QueryEscape(r.Slug)), html.EscapeString(r.Title), cnt)
	}
	b.WriteString("</ul></nav>")
	fmt.Fprintf(&b, "<search><form class=\"rg-inline-form\" method=\"get\" action=%q><input type=\"hidden\" name=\"role\" value=%q><input class=\"rg-input\" type=\"search\" name=\"q\" value=%q placeholder=\"Search users...\" aria-label=\"Search users\" autocorrect=\"off\" autocapitalize=\"none\" spellcheck=\"false\"><button class=\"rg-btn\" type=\"submit\">Search Users</button></form></search></div>\n",
		base, html.EscapeString(roleFilter), html.EscapeString(search))

	b.WriteString("<div class=\"rg-table-wrap\" tabindex=\"0\" role=\"region\" aria-label=\"Users table\"><table class=\"rg-table\"><caption class=\"visually-hidden\">Users</caption><thead><tr>")
	b.WriteString("<th scope=\"col\">Username</th><th scope=\"col\">Name</th><th scope=\"col\">Email</th><th scope=\"col\">Role</th><th scope=\"col\">Posts</th><th scope=\"col\">Status</th></tr></thead><tbody>\n")
	if len(users) == 0 {
		b.WriteString("<tr><td colspan=\"6\" class=\"rg-help\">No user accounts registered yet.</td></tr>\n")
	}
	for _, u := range users {
		editHref := fmt.Sprintf("%s/%s", base, html.EscapeString(url.PathEscape(u.ID)))
		b.WriteString("<tr class=\"rg-list-row\"><td>")
		fmt.Fprintf(&b, "<a href=%q><strong>%s</strong></a>", editHref, html.EscapeString(u.Username))
		b.WriteString("<div class=\"rg-row-actions\">")
		fmt.Fprintf(&b, "<a href=%q>Edit</a>", editHref)
		if canDelete && u.ID != currentUserID {
			b.WriteString(" <span aria-hidden=\"true\">|</span> ")
			fmt.Fprintf(&b, "<a class=\"rg-link-danger\" href=\"%s/delete\">Delete</a>", editHref)
		}
		b.WriteString("</div></td>")
		fmt.Fprintf(&b, "<td>%s</td><td>%s</td>", html.EscapeString(u.DisplayName), html.EscapeString(u.Email))
		fmt.Fprintf(&b, "<td><span class=\"rg-badge rg-badge-info\">%s</span></td>", html.EscapeString(strings.Join(u.Roles, ", ")))
		fmt.Fprintf(&b, "<td><a class=\"rg-badge\" href=\"%s/cms/post?author=%s\">%d</a></td>",
			escPrefix, html.EscapeString(url.QueryEscape(u.ID)), postCounts[u.ID])
		tone := "success"
		if u.Status == "suspended" {
			tone = "danger"
		}
		fmt.Fprintf(&b, "<td><span class=\"rg-badge rg-badge-%s\">%s</span></td></tr>\n", tone, html.EscapeString(u.Status))
	}
	b.WriteString("</tbody></table></div>\n")
	_ = csrfToken
	return b.String()
}

func renderUserFormV5Body(prefix string, user UserAccount, isCreate bool, roles []RoleSpec, locales []LocaleSpec, verr *ValidationError, csrfToken string) string {
	var b strings.Builder
	escPrefix := html.EscapeString(prefix)
	base := escPrefix + "/users"
	actionURL := base
	heading := "Add New User"
	if !isCreate {
		actionURL = fmt.Sprintf("%s/%s", base, html.EscapeString(url.PathEscape(user.ID)))
		heading = "Edit User — " + user.Username
	}

	b.WriteString("<div class=\"rg-page-header\"><div><h1 class=\"rg-page-title\">" + html.EscapeString(heading) + "</h1></div>")
	fmt.Fprintf(&b, "<a class=\"rg-btn\" href=%q>Back to Users</a></div>\n", base)

	b.WriteString("<section class=\"rg-card\"><form method=\"post\" action=\"" + actionURL + "\" novalidate>\n")
	fmt.Fprintf(&b, "  <input type=\"hidden\" name=\"_csrf\" value=%q>\n", html.EscapeString(csrfToken))

	var uErrs, eErrs, pErrs, rErrs []string
	if verr != nil && verr.Errors != nil {
		uErrs = verr.Errors["username"]
		eErrs = verr.Errors["email"]
		pErrs = verr.Errors["password"]
		rErrs = verr.Errors["roles"]
	}
	renderFormFieldHTML(&b, FieldSpec{Name: "username", Label: "Username", Type: FieldSlug, Required: isCreate, ReadOnly: !isCreate, HelpText: "Usernames cannot be changed after creation."}, user.Username, uErrs)
	renderFormFieldHTML(&b, FieldSpec{Name: "email", Label: "Email", Type: FieldEmail, Required: true}, user.Email, eErrs)
	renderFormFieldHTML(&b, FieldSpec{Name: "display_name", Label: "Display Name", Type: FieldText}, user.DisplayName, nil)
	renderFormFieldHTML(&b, FieldSpec{Name: "website", Label: "Website", Type: FieldURL}, user.Website, nil)
	renderFormFieldHTML(&b, FieldSpec{Name: "bio", Label: "Biographical Info", Type: FieldTextarea}, user.Bio, nil)

	roleOpts := make([]FieldOption, 0, len(roles))
	for _, r := range roles {
		roleOpts = append(roleOpts, FieldOption{Value: r.Slug, Label: fmt.Sprintf("%s — %s", r.Title, r.Description)})
	}
	curRole := "subscriber"
	if len(user.Roles) > 0 {
		curRole = user.Roles[0]
	}
	renderFormFieldHTML(&b, FieldSpec{Name: "role", Label: "Role", Type: FieldSelect, Required: true, Options: roleOpts}, curRole, rErrs)

	if !isCreate {
		curSt := user.Status
		if curSt == "" {
			curSt = "active"
		}
		renderFormFieldHTML(&b, FieldSpec{Name: "status", Label: "Account Status", Type: FieldSelect, Required: true, Options: []FieldOption{
			{Value: "active", Label: "Active"},
			{Value: "suspended", Label: "Suspended (blocks all sign-in & admin actions)"},
		}}, curSt, nil)
	}

	if len(locales) > 0 {
		locOpts := make([]FieldOption, 0, len(locales))
		for _, l := range locales {
			locOpts = append(locOpts, FieldOption{Value: l.Code, Label: l.Label})
		}
		renderFormFieldHTML(&b, FieldSpec{Name: "locale", Label: "Admin Language", Type: FieldSelect, Options: locOpts}, user.Locale, nil)
	}

	pwLabel := "Password (minimum 8 characters)"
	if !isCreate {
		pwLabel = "New Password (leave blank to keep existing)"
	}
	pwReq := ""
	if isCreate {
		pwReq = " required"
	}
	b.WriteString("  <div class=\"rg-field\"><label class=\"rg-label\" for=\"usr-pw\">" + pwLabel + "</label>")
	fmt.Fprintf(&b, "<input id=\"usr-pw\" class=\"rg-input\" type=\"password\" name=\"password\" autocomplete=\"new-password\"%s>", pwReq)
	if len(pErrs) > 0 {
		fmt.Fprintf(&b, "<p class=\"rg-field-error\" role=\"alert\">%s</p>", html.EscapeString(strings.Join(pErrs, " ")))
	}
	b.WriteString("</div>\n")

	submitText := "Add New User"
	if !isCreate {
		submitText = "Update User"
	}
	b.WriteString("  <button class=\"rg-btn rg-btn-primary\" type=\"submit\">" + submitText + "</button>\n</form></section>\n")

	if !isCreate {
		b.WriteString("<section class=\"rg-card\"><h2 class=\"rg-card-title\">Sessions</h2><p class=\"rg-help\">Active session epoch: <code>" + strconv.Itoa(user.SessionEpoch) + "</code>. Revoking sessions immediately invalidates tokens bound to older epochs.</p>")
		fmt.Fprintf(&b, "<form method=\"post\" action=\"%s/revoke-sessions\"><input type=\"hidden\" name=\"_csrf\" value=%q><button class=\"rg-btn rg-btn-sm\" type=\"submit\">Log Out Everywhere</button></form></section>\n",
			actionURL, html.EscapeString(csrfToken))
	}
	return b.String()
}

func renderUserDeleteConfirmV5Body(prefix string, victim UserAccount, otherUsers []UserAccount, postCount int, csrfToken string) string {
	var b strings.Builder
	escPrefix := html.EscapeString(prefix)
	actionURL := fmt.Sprintf("%s/users/%s/delete", escPrefix, html.EscapeString(url.PathEscape(victim.ID)))

	b.WriteString("<div class=\"rg-page-header\"><div><h1 class=\"rg-page-title\">Delete User</h1></div></div>\n")
	b.WriteString("<section class=\"rg-card\"><form method=\"post\" action=\"" + actionURL + "\">\n")
	fmt.Fprintf(&b, "  <input type=\"hidden\" name=\"_csrf\" value=%q>\n  <input type=\"hidden\" name=\"confirm\" value=\"true\">\n", html.EscapeString(csrfToken))
	fmt.Fprintf(&b, "  <p>You have specified this user for deletion: <strong>%s</strong> (%s · %s).</p>\n",
		html.EscapeString(victim.DisplayName), html.EscapeString(victim.Username), html.EscapeString(victim.Email))
	if postCount > 0 && len(otherUsers) > 0 {
		fmt.Fprintf(&b, "  <div class=\"rg-field\"><label class=\"rg-label\" for=\"reassign-sel\">This user owns %d content item(s). Attribute all content to:</label><select id=\"reassign-sel\" class=\"rg-select\" name=\"reassign_to\">", postCount)
		for _, cand := range otherUsers {
			if cand.ID != victim.ID {
				fmt.Fprintf(&b, "<option value=%q>%s (%s)</option>", html.EscapeString(cand.ID), html.EscapeString(cand.DisplayName), html.EscapeString(cand.Username))
			}
		}
		b.WriteString("<option value=\"\">Do not reassign (keep original author ID)</option></select></div>\n")
	}
	b.WriteString("  <div class=\"rg-inline-form\"><button class=\"rg-btn rg-btn-danger\" type=\"submit\">Confirm Deletion</button>")
	fmt.Fprintf(&b, "<a class=\"rg-btn\" href=\"%s/users\">Cancel</a></div>\n</form></section>\n", escPrefix)
	return b.String()
}

func renderProfileV5Body(prefix string, acct UserAccount, locales []LocaleSpec, verr *ValidationError, csrfToken string) string {
	var b strings.Builder
	escPrefix := html.EscapeString(prefix)
	b.WriteString("<div class=\"rg-page-header\"><div><h1 class=\"rg-page-title\">Your Profile</h1><p class=\"rg-subtitle\">Manage your personal display name, biography, password, and active sessions.</p></div></div>\n")

	b.WriteString("<section class=\"rg-card\"><form method=\"post\" action=\"" + escPrefix + "/profile\" novalidate>\n")
	fmt.Fprintf(&b, "  <input type=\"hidden\" name=\"_csrf\" value=%q>\n", html.EscapeString(csrfToken))
	fmt.Fprintf(&b, "  <p class=\"rg-help\">Signed in as <code>%s</code> · Roles: <span class=\"rg-badge rg-badge-info\">%s</span></p>\n",
		html.EscapeString(acct.Username), html.EscapeString(strings.Join(acct.Roles, ", ")))

	var eErrs, curPwErrs, newPwErrs []string
	if verr != nil && verr.Errors != nil {
		eErrs = verr.Errors["email"]
		curPwErrs = verr.Errors["current_password"]
		newPwErrs = verr.Errors["new_password"]
	}
	renderFormFieldHTML(&b, FieldSpec{Name: "display_name", Label: "Display Name Publicly As", Type: FieldText, Required: true}, acct.DisplayName, nil)
	renderFormFieldHTML(&b, FieldSpec{Name: "email", Label: "Email Address", Type: FieldEmail, Required: true}, acct.Email, eErrs)
	renderFormFieldHTML(&b, FieldSpec{Name: "website", Label: "Website", Type: FieldURL}, acct.Website, nil)
	renderFormFieldHTML(&b, FieldSpec{Name: "bio", Label: "Biographical Info", Type: FieldTextarea}, acct.Bio, nil)
	if len(locales) > 0 {
		opts := make([]FieldOption, 0, len(locales))
		for _, l := range locales {
			opts = append(opts, FieldOption{Value: l.Code, Label: l.Label})
		}
		renderFormFieldHTML(&b, FieldSpec{Name: "locale", Label: "Language", Type: FieldSelect, Options: opts}, acct.Locale, nil)
	}

	b.WriteString("  <hr><h2 class=\"rg-card-title\">Account Security &amp; Password</h2>\n")
	b.WriteString("  <div class=\"rg-grid-2col\"><div>\n")
	b.WriteString("    <div class=\"rg-field\"><label class=\"rg-label\" for=\"pf-cur-pw\">Current Password</label><input id=\"pf-cur-pw\" class=\"rg-input\" type=\"password\" name=\"current_password\" autocomplete=\"current-password\">")
	if len(curPwErrs) > 0 {
		fmt.Fprintf(&b, "<p class=\"rg-field-error\" role=\"alert\">%s</p>", html.EscapeString(strings.Join(curPwErrs, " ")))
	}
	b.WriteString("</div>\n  </div><div>\n")
	b.WriteString("    <div class=\"rg-field\"><label class=\"rg-label\" for=\"pf-new-pw\">New Password (min 8 chars)</label><input id=\"pf-new-pw\" class=\"rg-input\" type=\"password\" name=\"new_password\" autocomplete=\"new-password\">")
	if len(newPwErrs) > 0 {
		fmt.Fprintf(&b, "<p class=\"rg-field-error\" role=\"alert\">%s</p>", html.EscapeString(strings.Join(newPwErrs, " ")))
	}
	b.WriteString("</div>\n  </div></div>\n")
	b.WriteString("  <button class=\"rg-btn rg-btn-primary\" type=\"submit\">Update Profile</button>\n</form></section>\n")
	return b.String()
}

func renderRolesV5Body(prefix string, roles []RoleSpec, canPromote bool, csrfToken string) string {
	var b strings.Builder
	escPrefix := html.EscapeString(prefix)
	allCaps := AllKnownCapabilities()

	b.WriteString("<div class=\"rg-page-header\"><div><h1 class=\"rg-page-title\">Roles &amp; Capabilities</h1><p class=\"rg-subtitle\">WordPress-compatible capability matrix enforced server-side across every HTML route and JSON API.</p></div>")
	fmt.Fprintf(&b, "<a class=\"rg-btn\" href=\"%s/users\">Back to Users</a></div>\n", escPrefix)

	b.WriteString("<div class=\"rg-grid-kpi\">\n")
	for _, r := range roles {
		b.WriteString("<article class=\"rg-card\"><div class=\"rg-toolbar\">")
		fmt.Fprintf(&b, "<h2 class=\"rg-card-title\">%s (<code>%s</code>)</h2>", html.EscapeString(r.Title), html.EscapeString(r.Slug))
		if r.IsBuiltIn {
			b.WriteString("<span class=\"rg-badge\">Built-in</span>")
		} else if canPromote {
			fmt.Fprintf(&b, "<form method=\"post\" action=\"%s/roles/%s/delete\" data-rg-confirm=%q><input type=\"hidden\" name=\"_csrf\" value=%q><button class=\"rg-btn rg-btn-sm rg-btn-danger\" type=\"submit\">Delete</button></form>",
				escPrefix, html.EscapeString(url.PathEscape(r.Slug)), html.EscapeString("Delete role "+r.Title+"?"), html.EscapeString(csrfToken))
		}
		b.WriteString("</div>")
		fmt.Fprintf(&b, "<p class=\"rg-help\">%s</p><div class=\"rg-inline-form\">", html.EscapeString(r.Description))
		for _, c := range r.Capabilities {
			fmt.Fprintf(&b, "<span class=\"rg-badge\">%s</span>", html.EscapeString(c))
		}
		b.WriteString("</div></article>\n")
	}
	b.WriteString("</div>\n")

	if canPromote {
		b.WriteString("<section class=\"rg-card\"><h2 class=\"rg-card-title\">Create or Customize Role</h2>")
		fmt.Fprintf(&b, "<form method=\"post\" action=\"%s/roles\">\n  <input type=\"hidden\" name=\"_csrf\" value=%q>\n", escPrefix, html.EscapeString(csrfToken))
		b.WriteString("  <div class=\"rg-grid-2col\"><div><div class=\"rg-field\"><label class=\"rg-label\" for=\"rl-title\">Role Title *</label><input id=\"rl-title\" class=\"rg-input\" type=\"text\" name=\"title\" placeholder=\"Managing Copyeditor\" required></div></div>")
		b.WriteString("  <div><div class=\"rg-field\"><label class=\"rg-label\" for=\"rl-slug\">Role Slug</label><input id=\"rl-slug\" class=\"rg-input\" type=\"text\" name=\"slug\" placeholder=\"copyeditor\" autocorrect=\"off\" autocapitalize=\"none\" spellcheck=\"false\"></div></div></div>\n")
		b.WriteString("  <div class=\"rg-field\"><label class=\"rg-label\" for=\"rl-desc\">Description</label><input id=\"rl-desc\" class=\"rg-input\" type=\"text\" name=\"description\"></div>\n")
		b.WriteString("  <fieldset class=\"rg-field\"><legend class=\"rg-label\">Granted Capabilities</legend><div class=\"rg-glance-grid\">\n")
		for _, capOpt := range allCaps {
			fmt.Fprintf(&b, "    <label class=\"rg-inline-form\"><input type=\"checkbox\" name=\"capabilities\" value=%q> %s (<code>%s</code>)</label>\n",
				html.EscapeString(capOpt.Value), html.EscapeString(capOpt.Label), html.EscapeString(capOpt.Value))
		}
		b.WriteString("  </div></fieldset>\n  <button class=\"rg-btn rg-btn-primary\" type=\"submit\">Save Role</button>\n</form></section>\n")
	}
	return b.String()
}

func renderSettingsTabbedV5Body(prefix string, groups []SettingsGroup, activeSlug string, values map[string]Record, verr *ValidationError, csrfToken string) string {
	var b strings.Builder
	escPrefix := html.EscapeString(prefix)

	if len(groups) == 0 {
		return "<p class=\"rg-help\">No settings groups registered.</p>"
	}
	var activeGrp SettingsGroup
	found := false
	for _, g := range groups {
		if g.Slug == activeSlug {
			activeGrp = g
			found = true
			break
		}
	}
	if !found {
		activeGrp = groups[0]
	}

	b.WriteString("<div class=\"rg-page-header\"><div><h1 class=\"rg-page-title\">Settings — " + html.EscapeString(activeGrp.Title) + "</h1><p class=\"rg-subtitle\">Typed, validated site configuration with automatic audit logging.</p></div></div>\n")

	b.WriteString("<div class=\"rg-toolbar\" role=\"tablist\" aria-label=\"Settings sections\"><div class=\"rg-inline-form\">")
	for _, g := range groups {
		cls := "rg-btn rg-btn-sm"
		cur := ""
		if g.Slug == activeGrp.Slug {
			cls += " rg-btn-primary"
			cur = " aria-current=\"page\""
		}
		fmt.Fprintf(&b, "<a class=%q href=\"%s/settings?group=%s\"%s>%s</a>",
			cls, escPrefix, html.EscapeString(url.QueryEscape(g.Slug)), cur, html.EscapeString(g.Title))
	}
	b.WriteString("</div></div>\n")

	cur := values[activeGrp.Slug]
	b.WriteString("<section class=\"rg-card\">\n")
	fmt.Fprintf(&b, "<h2 class=\"rg-card-title\">%s Settings</h2>", html.EscapeString(activeGrp.Title))
	if activeGrp.Description != "" {
		fmt.Fprintf(&b, "<p class=\"rg-help\">%s</p>", html.EscapeString(activeGrp.Description))
	}
	fmt.Fprintf(&b, "<form method=\"post\" action=\"%s/settings/%s\" novalidate>\n", escPrefix, html.EscapeString(activeGrp.Slug))
	fmt.Fprintf(&b, "  <input type=\"hidden\" name=\"_csrf\" value=%q>\n", html.EscapeString(csrfToken))
	for _, f := range activeGrp.Fields {
		var v any
		if cur != nil && cur[f.Name] != nil {
			v = cur[f.Name]
		} else {
			v = f.Default
		}
		var ferrs []string
		if verr != nil && verr.Errors != nil {
			ferrs = verr.Errors[f.Name]
		}
		renderFormFieldHTML(&b, f, v, ferrs)
	}
	b.WriteString("  <button class=\"rg-btn rg-btn-primary\" type=\"submit\">Save Changes</button>\n</form>\n</section>\n")
	return b.String()
}

func renderToolsV5Body(prefix, activeTool string, contentTypes []ContentTypeSpec, authors []UserAccount, importRep *ImportReport, healthRep *SiteHealthReport, csrfToken string) string {
	var b strings.Builder
	escPrefix := html.EscapeString(prefix)

	b.WriteString("<div class=\"rg-page-header\"><div><h1 class=\"rg-page-title\">Tools &amp; Site Health</h1><p class=\"rg-subtitle\">Portable JSON &amp; WordPress WXR 1.2 migration tools, static site export, and actionable runtime diagnostics.</p></div></div>\n")

	b.WriteString("<div class=\"rg-toolbar\" role=\"tablist\" aria-label=\"Administration tools\"><div class=\"rg-inline-form\">")
	for _, tb := range []struct{ slug, label, href string }{
		{"overview", "Available Tools", escPrefix + "/tools"},
		{"import", "Import", escPrefix + "/tools/import"},
		{"export", "Export", escPrefix + "/tools/export"},
		{"site-health", "Site Health", escPrefix + "/tools/site-health"},
	} {
		cls := "rg-btn rg-btn-sm"
		if activeTool == tb.slug {
			cls += " rg-btn-primary"
		}
		fmt.Fprintf(&b, "<a class=%q href=%q>%s</a>", cls, tb.href, tb.label)
	}
	b.WriteString("</div></div>\n")

	switch activeTool {
	case "import":
		if importRep != nil {
			modeLbl := "Committed Import"
			if importRep.DryRun {
				modeLbl = "Dry-Run Validation Preview (No Changes Written)"
			}
			fmt.Fprintf(&b, "<section class=\"rg-alert rg-alert-success\" role=\"status\"><strong>%s (%s):</strong> %d content items, %d terms, %d comments, %d menus (%d skipped).",
				modeLbl, strings.ToUpper(html.EscapeString(importRep.Format)), importRep.ContentImported, importRep.TermsImported, importRep.CommentsImported, importRep.MenusImported, importRep.ContentSkipped)
			if len(importRep.Warnings) > 0 {
				b.WriteString("<ul>")
				for _, w := range importRep.Warnings {
					fmt.Fprintf(&b, "<li>%s</li>", html.EscapeString(w))
				}
				b.WriteString("</ul>")
			}
			b.WriteString("</section>\n")
		}
		b.WriteString("<section class=\"rg-card\"><h2 class=\"rg-card-title\">Import WordPress WXR 1.2 XML or RawGo Portable JSON</h2>")
		fmt.Fprintf(&b, "<form method=\"post\" action=\"%s/tools/import\" enctype=\"multipart/form-data\">\n", escPrefix)
		fmt.Fprintf(&b, "  <input type=\"hidden\" name=\"_csrf\" value=%q>\n", html.EscapeString(csrfToken))
		b.WriteString("  <div class=\"rg-field\"><label class=\"rg-label\" for=\"imp-fmt\">Import Format</label><select id=\"imp-fmt\" class=\"rg-select\" name=\"format\"><option value=\"auto\">Auto-detect (WXR XML or Portable JSON)</option><option value=\"wxr\">WordPress eXtended RSS (WXR 1.2 XML)</option><option value=\"json\">RawGo Portable Site Bundle (.json)</option></select></div>\n")
		b.WriteString("  <div class=\"rg-field\"><label class=\"rg-label\" for=\"imp-file\">Upload Archive File *</label><input id=\"imp-file\" class=\"rg-input\" type=\"file\" name=\"file\" accept=\".xml,.json,application/xml,text/xml,application/json\" required></div>\n")
		b.WriteString("  <div class=\"rg-inline-form\">\n")
		b.WriteString("    <label class=\"rg-inline-form\"><input type=\"checkbox\" name=\"dry_run\" value=\"true\"> Dry-run validation preview only</label>\n")
		b.WriteString("    <label class=\"rg-inline-form\"><input type=\"checkbox\" name=\"overwrite\" value=\"true\"> Overwrite existing entries with matching slugs</label>\n")
		b.WriteString("  </div>\n  <div class=\"rg-field\"><button class=\"rg-btn rg-btn-primary\" type=\"submit\">Run Importer</button></div>\n</form></section>\n")

	case "export":
		b.WriteString("<div class=\"rg-grid-2col\">\n")
		b.WriteString("<section class=\"rg-card\"><h2 class=\"rg-card-title\">Export Content Archive</h2><p class=\"rg-help\">Download your posts, pages, custom content types, categories, tags, menus, and comments as lossless RawGo JSON or WordPress-compatible WXR 1.2 XML.</p>")
		fmt.Fprintf(&b, "<form method=\"get\" action=\"%s/api/tools/export\">\n", escPrefix)
		b.WriteString("  <div class=\"rg-field\"><label class=\"rg-label\" for=\"exp-fmt\">Export Format</label><select id=\"exp-fmt\" class=\"rg-select\" name=\"format\"><option value=\"json\">RawGo Portable JSON Bundle (.json)</option><option value=\"wxr\">WordPress WXR 1.2 XML (.xml)</option></select></div>\n")
		b.WriteString("  <div class=\"rg-field\"><label class=\"rg-label\" for=\"exp-type\">Content Type</label><select id=\"exp-type\" class=\"rg-select\" name=\"content_type\"><option value=\"\">All content</option>")
		for _, ct := range contentTypes {
			fmt.Fprintf(&b, "<option value=%q>%s</option>", html.EscapeString(ct.Slug), html.EscapeString(ct.Title))
		}
		b.WriteString("</select></div>\n")
		b.WriteString("  <div class=\"rg-field\"><label class=\"rg-label\" for=\"exp-status\">Status</label><select id=\"exp-status\" class=\"rg-select\" name=\"status\"><option value=\"\">All non-trashed statuses</option><option value=\"published\">Published only</option><option value=\"draft\">Drafts only</option><option value=\"scheduled\">Scheduled only</option></select></div>\n")
		if len(authors) > 0 {
			b.WriteString("  <div class=\"rg-field\"><label class=\"rg-label\" for=\"exp-author\">Author</label><select id=\"exp-author\" class=\"rg-select\" name=\"author_id\"><option value=\"\">All authors</option>")
			for _, u := range authors {
				fmt.Fprintf(&b, "<option value=%q>%s</option>", html.EscapeString(u.ID), html.EscapeString(u.DisplayName))
			}
			b.WriteString("</select></div>\n")
		}
		b.WriteString("  <button class=\"rg-btn rg-btn-primary\" type=\"submit\">Download Export File</button>\n</form></section>\n")

		b.WriteString("<section class=\"rg-card\"><h2 class=\"rg-card-title\">Zero-Dependency Static Site Bundle</h2><p class=\"rg-help\">Compile all published pages, posts, media blobs, RSS/Atom/JSON feeds, XML sitemap, and SHA-256 manifest into a ready-to-host <code>.tar.gz</code> archive.</p>")
		fmt.Fprintf(&b, "<a class=\"rg-btn rg-btn-primary\" href=\"%s/api/export/static.tar.gz\">Download Static Site (.tar.gz)</a></section>\n</div>\n", escPrefix)

	case "site-health":
		if healthRep != nil {
			b.WriteString("<section class=\"rg-grid-kpi\" aria-label=\"Site Health summary\">\n")
			fmt.Fprintf(&b, "  <article class=\"rg-card\"><h2 class=\"rg-card-title\">Passed Checks</h2><div class=\"rg-kpi-value\">%d</div><span class=\"rg-badge rg-badge-success\">Healthy</span></article>\n", healthRep.PassedCount)
			fmt.Fprintf(&b, "  <article class=\"rg-card\"><h2 class=\"rg-card-title\">Recommended Improvements</h2><div class=\"rg-kpi-value\">%d</div><span class=\"rg-badge rg-badge-warning\">Advisory</span></article>\n", healthRep.RecommendedCount)
			fmt.Fprintf(&b, "  <article class=\"rg-card\"><h2 class=\"rg-card-title\">Critical Issues</h2><div class=\"rg-kpi-value\">%d</div><span class=\"rg-badge rg-badge-danger\">Action Needed</span></article>\n", healthRep.CriticalCount)
			b.WriteString("</section>\n")

			b.WriteString("<section class=\"rg-card\"><h2 class=\"rg-card-title\">Status Checks</h2><ul class=\"rg-nav-list\" role=\"list\">\n")
			for _, chk := range healthRep.Checks {
				tone := "success"
				if chk.Status == "recommended" {
					tone = "warning"
				} else if chk.Status == "critical" {
					tone = "danger"
				}
				b.WriteString("<li class=\"rg-block-card\"><div>")
				fmt.Fprintf(&b, "<span class=\"rg-badge rg-badge-%s\">%s</span> <span class=\"rg-badge\">%s</span> <strong>%s</strong><p class=\"rg-help\">%s</p></div>",
					tone, html.EscapeString(chk.Status), html.EscapeString(chk.Category), html.EscapeString(chk.Label), html.EscapeString(chk.Detail))
				if chk.ActionURL != "" {
					fmt.Fprintf(&b, "<a class=\"rg-btn rg-btn-sm\" href=%q>Open</a>", html.EscapeString(chk.ActionURL))
				}
				b.WriteString("</li>\n")
			}
			b.WriteString("</ul></section>\n")

			b.WriteString("<section class=\"rg-card\"><div class=\"rg-toolbar\"><h2 class=\"rg-card-title\">Copyable System Info</h2><button type=\"button\" class=\"rg-btn rg-btn-sm\" data-rg-copy-target=\"rg-site-health-info\">Copy Site Info to Clipboard</button></div>")
			fmt.Fprintf(&b, "<textarea id=\"rg-site-health-info\" class=\"rg-textarea rg-textarea-mono\" rows=\"14\" readonly>%s</textarea></section>\n", html.EscapeString(healthRep.InfoText))
		}

	default:
		b.WriteString("<div class=\"rg-grid-kpi\">\n")
		fmt.Fprintf(&b, "<article class=\"rg-card\"><h2 class=\"rg-card-title\">Import Content</h2><p class=\"rg-help\">Migrate posts, pages, categories, tags, and comments from WordPress WXR 1.2 XML or RawGo Portable JSON with dry-run validation.</p><a class=\"rg-btn rg-btn-primary\" href=\"%s/tools/import\">Open Importer</a></article>\n", escPrefix)
		fmt.Fprintf(&b, "<article class=\"rg-card\"><h2 class=\"rg-card-title\">Export Content</h2><p class=\"rg-help\">Export filtered content archives in JSON or WordPress WXR 1.2 XML, or generate a static HTML/Feeds site bundle.</p><a class=\"rg-btn rg-btn-primary\" href=\"%s/tools/export\">Open Exporter</a></article>\n", escPrefix)
		fmt.Fprintf(&b, "<article class=\"rg-card\"><h2 class=\"rg-card-title\">Site Health</h2><p class=\"rg-help\">Inspect security headers, CSRF &amp; audit guards, storage durability, overdue schedules, alt-text coverage, and Go runtime metrics.</p><a class=\"rg-btn rg-btn-primary\" href=\"%s/tools/site-health\">Inspect Site Health</a></article>\n", escPrefix)
		b.WriteString("</div>\n")
	}
	return b.String()
}
