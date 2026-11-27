package admin

import (
	"embed"
	"encoding/json"
	"fmt"
	"html"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

//go:embed assets/*
var embeddedAssets embed.FS

type uiLayoutContext struct {
	BrandTitle      string
	Prefix          string
	SiteURL         string
	CurrentURL      string
	ActiveNav       string
	PageTitle       string
	Subtitle        string
	Principal       *Principal
	CSRFToken       string
	FlashMsg        string
	FlashError      string
	UndoActionURL   string
	UndoLabel       string
	EnableCMS       bool
	PendingComments int
	Resources       []ResourceSpec
	ContentDefs     []ContentTypeSpec
	Breadcrumbs     []uiBreadcrumb
	HelpTabs        []uiHelpTab
	ScreenKey       string
	ScreenColumns   []FieldOption
	ScreenWidgets   []FieldOption
	UserPrefs       ScreenPreference
	CanEditPosts    bool
	CanEditPages    bool
	CanUploadFiles  bool
	CanManageCats   bool
	CanModerateCmts bool
	CanThemeOpts    bool
	CanListUsers    bool
	CanCreateUsers  bool
	CanManageOpts   bool
	CanTools        bool
}

func renderShellHTML(ctx uiLayoutContext, bodyHTML string) string {
	var b strings.Builder
	b.Grow(len(bodyHTML) + 6144)

	escBrand := html.EscapeString(ctx.BrandTitle)
	escTitle := html.EscapeString(ctx.PageTitle)
	escPrefix := html.EscapeString(ctx.Prefix)

	visitHref := strings.TrimSpace(ctx.SiteURL)
	if visitHref == "" {
		visitHref = "/"
	}
	density := ctx.UserPrefs.ListDensity
	if density == "" {
		density = "comfortable"
	}
	foldedAttr := ""
	if ctx.UserPrefs.SidebarFolded {
		foldedAttr = " data-rg-sidebar-folded=\"true\""
	}

	b.WriteString("<!DOCTYPE html>\n<html lang=\"en\">\n<head>\n")
	b.WriteString("  <meta charset=\"utf-8\">\n")
	b.WriteString("  <meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n")
	fmt.Fprintf(&b, "  <title>%s — %s</title>\n", escTitle, escBrand)
	fmt.Fprintf(&b, "  <link rel=\"stylesheet\" href=\"%s/assets/admin.css\">\n", escPrefix)
	b.WriteString("</head>\n")
	fmt.Fprintf(&b, "<body class=\"rg-admin-body\" data-admin-prefix=%q data-rg-csrf=%q data-rg-density=%q%s>\n",
		escPrefix, html.EscapeString(ctx.CSRFToken), html.EscapeString(density), foldedAttr)
	b.WriteString("  <a class=\"rg-skip-link\" href=\"#admin-main\">Skip to main content</a>\n")
	b.WriteString("  <div id=\"rg-form-announcer\" class=\"visually-hidden\" aria-live=\"polite\"></div>\n")
	b.WriteString("  <div class=\"rg-shell\">\n")

	sidebarNavHTML := renderV5SidebarNavHTML(ctx, "desktop")

	// Desktop Sidebar navigation (landmark label omits redundant "navigation" per modern-web-guidance)
	b.WriteString("    <aside class=\"rg-sidebar\" aria-label=\"Admin menu\">\n")
	b.WriteString("      <div class=\"rg-sidebar-head\">\n")
	fmt.Fprintf(&b, "        <a class=\"rg-brand\" href=\"%s\"><span>%s</span><span class=\"rg-brand-badge\">Admin</span></a>\n", escPrefix, escBrand)
	b.WriteString("        <button type=\"button\" class=\"rg-btn rg-btn-sm rg-sidebar-fold-btn\" data-rg-toggle-sidebar=\"true\" aria-label=\"Collapse admin menu\" title=\"Collapse menu\">&laquo;</button>\n")
	b.WriteString("      </div>\n")
	b.WriteString(sidebarNavHTML)
	b.WriteString("    </aside>\n")

	// Main workspace & WordPress-style Top Admin Toolbar
	b.WriteString("    <div class=\"rg-workspace\">\n")
	b.WriteString("      <header class=\"rg-topbar\">\n")
	b.WriteString("        <div class=\"rg-inline-form\">\n")
	b.WriteString("          <button type=\"button\" class=\"rg-btn rg-btn-sm rg-mobile-menu-btn\" data-rg-open-drawer=\"rg-mobile-nav\" aria-haspopup=\"dialog\" aria-label=\"Open admin menu\">Menu</button>\n")
	fmt.Fprintf(&b, "          <a class=\"rg-btn rg-btn-sm\" href=%q>Visit Site</a>\n", html.EscapeString(visitHref))

	if ctx.EnableCMS && (ctx.CanEditPosts || ctx.CanUploadFiles || ctx.CanEditPages || ctx.CanCreateUsers) {
		b.WriteString("          <details class=\"rg-quick-new\">\n")
		b.WriteString("            <summary class=\"rg-btn rg-btn-sm rg-btn-primary\">+ New</summary>\n")
		b.WriteString("            <ul class=\"rg-quick-new-menu rg-card\" role=\"list\">\n")
		if ctx.CanEditPosts {
			fmt.Fprintf(&b, "              <li><a href=\"%s/cms/post/new\">Post</a></li>\n", escPrefix)
		}
		if ctx.CanUploadFiles {
			fmt.Fprintf(&b, "              <li><a href=\"%s/media#upload-asset\">Media</a></li>\n", escPrefix)
		}
		if ctx.CanEditPages {
			fmt.Fprintf(&b, "              <li><a href=\"%s/cms/page/new\">Page</a></li>\n", escPrefix)
		}
		for _, ct := range ctx.ContentDefs {
			if ct.Slug != "post" && ct.Slug != "page" && ctx.CanEditPosts {
				fmt.Fprintf(&b, "              <li><a href=\"%s/cms/%s/new\">%s</a></li>\n",
					escPrefix, html.EscapeString(ct.Slug), html.EscapeString(singularName(ct.SingularTitle, ct.Title)))
			}
		}
		if ctx.CanCreateUsers {
			fmt.Fprintf(&b, "              <li><a href=\"%s/users/new\">User</a></li>\n", escPrefix)
		}
		b.WriteString("            </ul>\n          </details>\n")
	}

	if ctx.EnableCMS && ctx.CanModerateCmts {
		fmt.Fprintf(&b, "          <a class=\"rg-btn rg-btn-sm\" href=\"%s/comments?status=pending\" aria-label=\"%d comments awaiting moderation\">Comments <span class=\"rg-badge\">%d</span></a>\n",
			escPrefix, ctx.PendingComments, ctx.PendingComments)
	}

	fmt.Fprintf(&b, "          <search><form class=\"rg-inline-form\" method=\"get\" action=\"%s\">\n", escPrefix)
	b.WriteString("            <input class=\"rg-input\" type=\"search\" name=\"q\" placeholder=\"Search admin...\" aria-label=\"Global search\" autocorrect=\"off\" autocapitalize=\"none\" spellcheck=\"false\">\n")
	b.WriteString("            <button class=\"rg-btn rg-btn-sm\" type=\"submit\">Search</button>\n")
	b.WriteString("            <button class=\"rg-btn rg-btn-sm\" type=\"button\" data-rg-open-palette=\"true\" aria-haspopup=\"dialog\">Command Palette (Cmd+K)</button>\n")
	b.WriteString("          </form></search>\n")
	b.WriteString("        </div>\n")

	b.WriteString("        <div class=\"rg-topbar-actions\">\n")
	b.WriteString("          <span id=\"rg-conn-status\" class=\"rg-badge rg-badge-success\" data-rg-conn-indicator=\"true\" role=\"status\">Online</span>\n")
	b.WriteString("          <button class=\"rg-btn rg-btn-sm\" type=\"button\" data-rg-cycle-theme=\"true\">Theme: auto</button>\n")
	if ctx.Principal != nil {
		label := ctx.Principal.Name
		if label == "" {
			label = ctx.Principal.ID
		}
		fmt.Fprintf(&b, "          <a class=\"rg-badge rg-badge-info\" href=\"%s/profile\">Operator: %s</a>\n", escPrefix, html.EscapeString(label))
		if ctx.Principal.TenantID != "" {
			fmt.Fprintf(&b, "          <span class=\"rg-badge\">Tenant: %s</span>\n", html.EscapeString(ctx.Principal.TenantID))
		}
	}
	b.WriteString("        </div>\n")
	b.WriteString("      </header>\n")

	b.WriteString("      <main id=\"admin-main\" class=\"rg-main\" data-sdspa-outlet=\"admin-main\" tabindex=\"-1\">\n")
	b.WriteString(renderBreadcrumbsAndScreenMetaHTML(ctx))
	if ctx.FlashMsg != "" {
		b.WriteString("        <div class=\"rg-alert rg-alert-success\" role=\"status\"><div class=\"rg-toolbar\"><span>")
		b.WriteString(html.EscapeString(ctx.FlashMsg))
		b.WriteString("</span>")
		if ctx.UndoActionURL != "" {
			undoLbl := ctx.UndoLabel
			if undoLbl == "" {
				undoLbl = "Undo"
			}
			fmt.Fprintf(&b, "<form class=\"rg-inline-form\" method=\"post\" action=%q><input type=\"hidden\" name=\"_csrf\" value=%q><button class=\"rg-btn rg-btn-sm\" type=\"submit\">%s</button></form>",
				html.EscapeString(ctx.UndoActionURL), html.EscapeString(ctx.CSRFToken), html.EscapeString(undoLbl))
		}
		b.WriteString("</div></div>\n")
	}
	if ctx.FlashError != "" {
		fmt.Fprintf(&b, "        <div class=\"rg-alert rg-alert-error\" role=\"alert\">%s</div>\n", html.EscapeString(ctx.FlashError))
	}
	b.WriteString(bodyHTML)
	b.WriteString("      </main>\n")
	b.WriteString("    </div>\n")
	b.WriteString("  </div>\n")

	// Mobile Navigation Drawer (<dialog closedby="any">)
	b.WriteString("  <dialog id=\"rg-mobile-nav\" class=\"rg-drawer\" closedby=\"any\" aria-label=\"Mobile admin menu\">\n")
	b.WriteString("    <div class=\"rg-toolbar\"><strong>" + escBrand + "</strong><button type=\"button\" class=\"rg-btn rg-btn-sm\" data-rg-close-dialog=\"rg-mobile-nav\">Close</button></div>\n")
	b.WriteString("    <nav aria-label=\"Mobile primary\">\n")
	b.WriteString(sidebarNavHTML)
	b.WriteString("    </nav>\n  </dialog>\n")

	// Command palette modal dialog (native <dialog closedby="any"> without redundant role/aria-modal)
	b.WriteString("  <dialog id=\"rg-cmd-palette\" class=\"rg-dialog\" closedby=\"any\" aria-labelledby=\"rg-cmd-title\">\n")
	b.WriteString("    <div class=\"rg-toolbar\">\n")
	b.WriteString("      <strong id=\"rg-cmd-title\">Quick Jump &amp; Global Search</strong>\n")
	b.WriteString("      <button type=\"button\" class=\"rg-btn rg-btn-sm\" data-rg-close-palette=\"true\">Close (Esc)</button>\n")
	b.WriteString("    </div>\n")
	b.WriteString("    <input id=\"rg-cmd-input\" class=\"rg-input\" type=\"search\" placeholder=\"Type resource, article title, setting, or route...\" aria-label=\"Command palette search\" autocorrect=\"off\" autocapitalize=\"none\" spellcheck=\"false\">\n")
	b.WriteString("    <ul id=\"rg-cmd-results\" class=\"rg-cmd-results\" role=\"list\"></ul>\n")
	b.WriteString("  </dialog>\n")

	// Accessible Destructive Confirmation Dialog (autofocus placed on safe Cancel option per modern-web-guidance)
	b.WriteString("  <dialog id=\"rg-confirm-dialog\" class=\"rg-dialog\" closedby=\"any\" aria-labelledby=\"rg-confirm-title\">\n")
	b.WriteString("    <h2 id=\"rg-confirm-title\" class=\"rg-card-title\">Confirm Action</h2>\n")
	b.WriteString("    <p id=\"rg-confirm-message\" class=\"rg-help\">Are you sure you want to proceed?</p>\n")
	b.WriteString("    <form method=\"dialog\" class=\"rg-inline-form\">\n")
	b.WriteString("      <button type=\"submit\" value=\"cancel\" class=\"rg-btn\" autofocus>Cancel</button>\n")
	b.WriteString("      <button type=\"submit\" value=\"confirm\" class=\"rg-btn rg-btn-danger\">Confirm</button>\n")
	b.WriteString("    </form>\n")
	b.WriteString("  </dialog>\n")

	fmt.Fprintf(&b, "  <script type=\"module\" src=\"%s/assets/admin.js\"></script>\n", escPrefix)
	b.WriteString("</body>\n</html>\n")
	return b.String()
}

func writeNavItem(b *strings.Builder, href, label string, active bool) {
	b.WriteString("          <li><a class=\"rg-nav-link\" href=\"")
	b.WriteString(html.EscapeString(href))
	b.WriteString("\"")
	if active {
		b.WriteString(" aria-current=\"page\"")
	}
	b.WriteString("><span>")
	b.WriteString(html.EscapeString(label))
	b.WriteString("</span></a></li>\n")
}

func renderSparklineSVG(title string, pts []WidgetPoint) string {
	if len(pts) == 0 {
		return ""
	}
	const w, h = 220.0, 48.0
	minV, maxV := pts[0].Value, pts[0].Value
	for _, p := range pts[1:] {
		if p.Value < minV {
			minV = p.Value
		}
		if p.Value > maxV {
			maxV = p.Value
		}
	}
	span := maxV - minV
	if span <= 0 {
		span = 1
	}
	var coords []string
	for i, p := range pts {
		x := 4.0
		if len(pts) > 1 {
			x = 4.0 + (float64(i)/float64(len(pts)-1))*(w-8.0)
		}
		norm := (p.Value - minV) / span
		y := (h - 6.0) - norm*(h-12.0)
		if math.IsNaN(y) || math.IsInf(y, 0) {
			y = h / 2
		}
		coords = append(coords, fmt.Sprintf("%.1f,%.1f", x, y))
	}
	return fmt.Sprintf(
		`<svg role="img" aria-label="%s trend" width="220" height="48" viewBox="0 0 220 48"><title>%s</title><polyline fill="none" stroke="#2563eb" stroke-width="2.2" points="%s"/></svg>`,
		html.EscapeString(title),
		html.EscapeString(title),
		strings.Join(coords, " "),
	)
}

func renderDashboardBody(prefix string, widgets []WidgetData, searchHits []SearchHit, audits []AuditEntry, query string) string {
	var b strings.Builder
	b.WriteString("<div class=\"rg-page-header\"><div><h1 class=\"rg-page-title\">Control Plane Dashboard</h1><p class=\"rg-subtitle\">Unified application back-office, structured publishing studio, and mandatory audit trail.</p></div></div>\n")

	if query != "" {
		b.WriteString("<section class=\"rg-card\" aria-labelledby=\"search-results-heading\">\n")
		fmt.Fprintf(&b, "<h2 id=\"search-results-heading\" class=\"rg-card-title\">Search Results for %q (%d)</h2>\n", html.EscapeString(query), len(searchHits))
		if len(searchHits) == 0 {
			b.WriteString("<p class=\"rg-help\">No matching items found.</p>\n")
		} else {
			b.WriteString("<ul class=\"rg-cmd-results\">\n")
			for _, h := range searchHits {
				fmt.Fprintf(&b, "<li class=\"rg-cmd-item\"><a href=\"%s\"><span>%s <small class=\"rg-help\">%s</small></span><span class=\"rg-badge\">%s</span></a></li>\n",
					html.EscapeString(h.URL), html.EscapeString(h.Title), html.EscapeString(h.Subtitle), html.EscapeString(h.Kind))
			}
			b.WriteString("</ul>\n")
		}
		b.WriteString("</section>\n")
	}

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

	b.WriteString("<section class=\"rg-card\" aria-labelledby=\"recent-audit-heading\">\n")
	b.WriteString("  <div class=\"rg-toolbar\"><h2 id=\"recent-audit-heading\" class=\"rg-card-title\">Recent Audited Activity</h2>")
	fmt.Fprintf(&b, "<a class=\"rg-btn rg-btn-sm\" href=\"%s/audit\">View Full Audit Log</a></div>\n", html.EscapeString(prefix))
	b.WriteString(renderAuditTableHTML(audits))
	b.WriteString("</section>\n")
	return b.String()
}

func renderAuditTableHTML(audits []AuditEntry) string {
	var b strings.Builder
	b.WriteString("<div class=\"rg-table-wrap\" tabindex=\"0\" role=\"region\" aria-label=\"Audit log table\"><table class=\"rg-table\"><caption class=\"visually-hidden\">Immutable audit log</caption><thead><tr><th scope=\"col\">Time (UTC)</th><th scope=\"col\">Actor</th><th scope=\"col\">Event</th><th scope=\"col\">Resource</th><th scope=\"col\">Record</th><th scope=\"col\">Summary</th></tr></thead><tbody>\n")
	if len(audits) == 0 {
		b.WriteString("<tr><td colspan=\"6\" class=\"rg-help\">No audit events recorded yet.</td></tr>\n")
	}
	for _, a := range audits {
		fmt.Fprintf(&b, "<tr><td>%s</td><td>%s</td><td><span class=\"rg-badge\">%s</span></td><td>%s</td><td>%s</td><td>%s</td></tr>\n",
			html.EscapeString(a.Timestamp.UTC().Format("2006-01-02 15:04:05")),
			html.EscapeString(a.ActorID),
			html.EscapeString(a.Event),
			html.EscapeString(a.Resource),
			html.EscapeString(a.RecordID),
			html.EscapeString(a.Summary),
		)
	}
	b.WriteString("</tbody></table></div>\n")
	return b.String()
}

func renderAuditPageBody(prefix string, audits []AuditEntry, resourceFilter, actorFilter string) string {
	var b strings.Builder
	escPrefix := html.EscapeString(prefix)
	exportQ := url.Values{}
	if resourceFilter != "" {
		exportQ.Set("resource", resourceFilter)
	}
	if actorFilter != "" {
		exportQ.Set("actor", actorFilter)
	}
	exportHref := escPrefix + "/api/audit/export.csv"
	if enc := exportQ.Encode(); enc != "" {
		exportHref += "?" + html.EscapeString(enc)
	}

	b.WriteString("<div class=\"rg-page-header\"><div><h1 class=\"rg-page-title\">Immutable Audit Trail</h1><p class=\"rg-subtitle\">Fail-closed mandatory administrative &amp; editorial event log with CRC32 frame verification.</p></div>")
	fmt.Fprintf(&b, "<div class=\"rg-inline-form\"><a class=\"rg-btn\" href=\"%s\">Export Audit CSV</a></div></div>\n", exportHref)

	fmt.Fprintf(&b, "<form class=\"rg-toolbar\" method=\"get\" action=\"%s/audit\"><div class=\"rg-inline-form\">", escPrefix)
	fmt.Fprintf(&b, "<input class=\"rg-input\" type=\"search\" name=\"resource\" value=\"%s\" placeholder=\"Filter resource (e.g. cms:post)...\" aria-label=\"Filter by resource\">", html.EscapeString(resourceFilter))
	fmt.Fprintf(&b, "<input class=\"rg-input\" type=\"search\" name=\"actor\" value=\"%s\" placeholder=\"Filter actor ID...\" aria-label=\"Filter by actor\">", html.EscapeString(actorFilter))
	b.WriteString("<button class=\"rg-btn\" type=\"submit\">Filter</button>")
	if resourceFilter != "" || actorFilter != "" {
		fmt.Fprintf(&b, "<a class=\"rg-btn\" href=\"%s/audit\">Reset</a>", escPrefix)
	}
	fmt.Fprintf(&b, "</div><span class=\"rg-help\">%d matching audit entries</span></form>\n", len(audits))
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
	filterKeys := make([]string, 0, len(q.Filters))
	for k := range q.Filters {
		filterKeys = append(filterKeys, k)
	}
	slices.Sort(filterKeys)
	for _, k := range filterKeys {
		if v := q.Filters[k]; v != "" {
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
	var b strings.Builder
	escPrefix := html.EscapeString(prefix)
	resBase := fmt.Sprintf("%s/resources/%s", escPrefix, html.EscapeString(spec.Slug))
	apiBase := fmt.Sprintf("%s/api/resources/%s", escPrefix, html.EscapeString(spec.Slug))

	b.WriteString("<div class=\"rg-page-header\"><div>")
	fmt.Fprintf(&b, "<h1 id=\"admin-heading\" class=\"rg-page-title\">%s</h1>", html.EscapeString(spec.Title))
	if spec.Description != "" {
		fmt.Fprintf(&b, "<p class=\"rg-subtitle\">%s</p>", html.EscapeString(spec.Description))
	}
	b.WriteString("</div><div class=\"rg-inline-form\">")
	csvHref := buildResourceQueryURL(apiBase+"/export.csv", q, activeView, nil)
	jsonHref := buildResourceQueryURL(apiBase+"/export.json", q, activeView, nil)
	fmt.Fprintf(&b, "<a class=\"rg-btn\" href=\"%s\">Export CSV</a>", html.EscapeString(csvHref))
	fmt.Fprintf(&b, "<a class=\"rg-btn\" href=\"%s\">Export JSON</a>", html.EscapeString(jsonHref))
	if !spec.DisableCreate {
		fmt.Fprintf(&b, "<a class=\"rg-btn rg-btn-primary\" href=\"%s/new\">+ New %s</a>", resBase, html.EscapeString(singularName(spec.SingularTitle, spec.Title)))
	}
	b.WriteString("</div></div>\n")

	if len(spec.SavedViews) > 0 {
		b.WriteString("<div class=\"rg-toolbar\" role=\"tablist\" aria-label=\"Saved resource views\"><div class=\"rg-inline-form\">")
		allCls := "rg-btn rg-btn-sm"
		if activeView == "" {
			allCls += " rg-btn-primary"
		}
		fmt.Fprintf(&b, "<a class=\"%s\" href=\"%s\">All %s</a>", allCls, resBase, html.EscapeString(spec.Title))
		for _, sv := range spec.SavedViews {
			cls := "rg-btn rg-btn-sm"
			if activeView == sv.Slug {
				cls += " rg-btn-primary"
			}
			fmt.Fprintf(&b, "<a class=\"%s\" href=\"%s?view=%s\">%s</a>", cls, resBase, html.EscapeString(url.QueryEscape(sv.Slug)), html.EscapeString(sv.Label))
		}
		b.WriteString("</div></div>\n")
	}

	// Search & Filter bar
	fmt.Fprintf(&b, "<form class=\"rg-toolbar\" method=\"get\" action=\"%s\">\n", resBase)
	if activeView != "" {
		fmt.Fprintf(&b, "  <input type=\"hidden\" name=\"view\" value=\"%s\">\n", html.EscapeString(activeView))
	}
	b.WriteString("  <div class=\"rg-inline-form\">\n")
	fmt.Fprintf(&b, "    <input class=\"rg-input\" type=\"search\" name=\"q\" value=\"%s\" placeholder=\"Search %s...\" aria-label=\"Search %s\">\n",
		html.EscapeString(q.Search), html.EscapeString(spec.Title), html.EscapeString(spec.Title))
	for _, flt := range spec.Filters {
		cur := q.Filters[flt.Field]
		fmt.Fprintf(&b, "    <select class=\"rg-select\" name=\"filter_%s\" aria-label=\"Filter by %s\">\n", html.EscapeString(flt.Field), html.EscapeString(flt.Label))
		fmt.Fprintf(&b, "      <option value=\"\">All %s</option>\n", html.EscapeString(flt.Label))
		for _, opt := range flt.Options {
			sel := ""
			if opt.Value == cur {
				sel = " selected"
			}
			fmt.Fprintf(&b, "      <option value=\"%s\"%s>%s</option>\n", html.EscapeString(opt.Value), sel, html.EscapeString(opt.Label))
		}
		b.WriteString("    </select>\n")
	}
	b.WriteString("    <button class=\"rg-btn\" type=\"submit\">Apply</button>\n")
	if q.Search != "" || len(q.Filters) > 0 || activeView != "" {
		fmt.Fprintf(&b, "    <a class=\"rg-btn\" href=\"%s\">Reset</a>\n", resBase)
	}
	b.WriteString("  </div>\n")
	fmt.Fprintf(&b, "  <span class=\"rg-help\">Showing %d of %d records (Page %d/%d)</span>\n", len(res.Items), res.Total, res.Page, res.TotalPages)
	b.WriteString("</form>\n")

	// Collect bulk actions
	var bulkActions []ActionSpec
	actionNames := make([]string, 0, len(spec.Actions))
	for name := range spec.Actions {
		actionNames = append(actionNames, name)
	}
	slices.Sort(actionNames)
	for _, name := range actionNames {
		act := spec.Actions[name]
		if act.Scope == ActionScopeBulk || act.Scope == ActionScopeBoth {
			bulkActions = append(bulkActions, act)
		}
	}

	var visibleFields []FieldSpec
	for _, f := range spec.Fields {
		if !f.HiddenOnIndex {
			visibleFields = append(visibleFields, f)
		}
	}

	if len(bulkActions) > 0 {
		fmt.Fprintf(&b, "<form method=\"post\" action=\"%s/bulk\">\n", resBase)
		fmt.Fprintf(&b, "  <input type=\"hidden\" name=\"_csrf\" value=\"%s\">\n", html.EscapeString(csrfToken))
		b.WriteString("  <div class=\"rg-toolbar\"><div class=\"rg-inline-form\">")
		b.WriteString("<select class=\"rg-select\" name=\"action\" aria-label=\"Bulk action\">")
		for _, act := range bulkActions {
			fmt.Fprintf(&b, "<option value=\"%s\">%s</option>", html.EscapeString(act.Name), html.EscapeString(act.Label))
		}
		b.WriteString("</select>")
		b.WriteString("<label class=\"rg-inline-form\"><input type=\"checkbox\" name=\"confirm\" value=\"true\"> Confirm bulk action</label>")
		b.WriteString("<button class=\"rg-btn\" type=\"submit\">Run on Selected</button></div></div>\n")
	}

	fmt.Fprintf(&b, "<div class=\"rg-table-wrap\" tabindex=\"0\" role=\"region\" aria-label=%q><table class=\"rg-table\"><caption class=\"visually-hidden\">%s records</caption><thead><tr>",
		html.EscapeString(spec.Title+" table"), html.EscapeString(spec.Title))
	if len(bulkActions) > 0 {
		b.WriteString("<th scope=\"col\"><input type=\"checkbox\" data-rg-select-all=\"true\" aria-label=\"Select all rows\"></th>")
	}
	b.WriteString("<th scope=\"col\">ID</th>")
	for _, f := range visibleFields {
		ariaSortAttr := ""
		nextDir := "asc"
		if q.SortField == f.Name {
			if q.SortDesc {
				ariaSortAttr = " aria-sort=\"descending\""
			} else {
				ariaSortAttr = " aria-sort=\"ascending\""
				nextDir = "desc"
			}
		}
		if f.Sortable {
			sortHref := buildResourceQueryURL(resBase, q, activeView, map[string]string{
				"sort": f.Name,
				"dir":  nextDir,
				"page": "",
			})
			fmt.Fprintf(&b, "<th scope=\"col\"%s><a href=\"%s\">%s</a></th>", ariaSortAttr, html.EscapeString(sortHref), html.EscapeString(fieldLabel(f)))
		} else {
			fmt.Fprintf(&b, "<th scope=\"col\">%s</th>", html.EscapeString(fieldLabel(f)))
		}
	}
	b.WriteString("<th scope=\"col\">Actions</th></tr></thead><tbody>\n")

	if len(res.Items) == 0 {
		colSpan := len(visibleFields) + 2
		if len(bulkActions) > 0 {
			colSpan++
		}
		fmt.Fprintf(&b, "<tr><td colspan=\"%d\" class=\"rg-help\">No records match the current filter.</td></tr>\n", colSpan)
	}

	for _, rec := range res.Items {
		id := fmt.Sprint(rec["id"])
		b.WriteString("<tr>")
		if len(bulkActions) > 0 {
			fmt.Fprintf(&b, "<td><input type=\"checkbox\" name=\"ids\" value=\"%s\" aria-label=\"Select %s\"></td>", html.EscapeString(id), html.EscapeString(id))
		}
		fmt.Fprintf(&b, "<td><code>%s</code></td>", html.EscapeString(id))
		for _, f := range visibleFields {
			var val string
			if f.BelongsTo != nil && rec[f.Name] != nil && strings.TrimSpace(fmt.Sprint(rec[f.Name])) != "" {
				fk := fmt.Sprint(rec[f.Name])
				lbl := fk
				if btLabels != nil && btLabels[f.Name] != nil && btLabels[f.Name][fk] != "" {
					lbl = btLabels[f.Name][fk]
				}
				val = fmt.Sprintf("<a class=\"rg-badge rg-badge-info\" href=\"%s/resources/%s/%s\">%s</a>",
					escPrefix, html.EscapeString(f.BelongsTo.Resource), html.EscapeString(url.PathEscape(fk)), html.EscapeString(lbl))
			} else {
				val = formatRecordCell(f, rec[f.Name])
			}
			b.WriteString("<td>" + val + "</td>")
		}
		fmt.Fprintf(&b, "<td><a class=\"rg-btn rg-btn-sm\" href=\"%s/%s\">Manage</a></td>", resBase, html.EscapeString(url.PathEscape(id)))
		b.WriteString("</tr>\n")
	}
	b.WriteString("</tbody></table></div>\n")

	if len(bulkActions) > 0 {
		b.WriteString("</form>\n")
	}

	// Pagination controls
	if res.TotalPages > 1 {
		b.WriteString("<nav class=\"rg-toolbar\" aria-label=\"Pagination\"><div class=\"rg-inline-form\">")
		if res.Page > 1 {
			prevHref := buildResourceQueryURL(resBase, q, activeView, map[string]string{"page": strconv.Itoa(res.Page - 1)})
			fmt.Fprintf(&b, "<a class=\"rg-btn rg-btn-sm\" href=\"%s\">Previous</a>", html.EscapeString(prevHref))
		}
		if res.Page < res.TotalPages {
			nextHref := buildResourceQueryURL(resBase, q, activeView, map[string]string{"page": strconv.Itoa(res.Page + 1)})
			fmt.Fprintf(&b, "<a class=\"rg-btn rg-btn-sm\" href=\"%s\">Next</a>", html.EscapeString(nextHref))
		}
		b.WriteString("</div></nav>\n")
	}
	return b.String()
}

func formatRecordCell(f FieldSpec, raw any) string {
	if raw == nil {
		return ""
	}
	if f.Type == FieldBoolean {
		if raw == true || fmt.Sprint(raw) == "true" || fmt.Sprint(raw) == "1" {
			return "<span class=\"rg-badge rg-badge-success\">Yes</span>"
		}
		return "<span class=\"rg-badge\">No</span>"
	}
	str := fmt.Sprint(raw)
	if f.Type == FieldBadge {
		tone := "info"
		for _, opt := range f.Options {
			if opt.Value == str && opt.Tone != "" {
				tone = opt.Tone
				break
			}
		}
		return fmt.Sprintf("<span class=\"rg-badge rg-badge-%s\">%s</span>", html.EscapeString(tone), html.EscapeString(str))
	}
	return html.EscapeString(str)
}

type hasManyTableView struct {
	Spec      HasManySpec
	ChildSpec ResourceSpec
	Rows      []Record
}

type resourceFormExtras struct {
	BelongsToOptions map[string][]FieldOption
	HasManyTables    []hasManyTableView
}

func renderResourceFormBody(prefix string, spec ResourceSpec, rec Record, isCreate bool, verr *ValidationError, csrfToken string, extras ...resourceFormExtras) string {
	var ext resourceFormExtras
	if len(extras) > 0 {
		ext = extras[0]
	}
	var b strings.Builder
	escPrefix := html.EscapeString(prefix)
	resBase := fmt.Sprintf("%s/resources/%s", escPrefix, html.EscapeString(spec.Slug))
	sing := singularName(spec.SingularTitle, spec.Title)

	id := ""
	actionURL := resBase
	heading := "Create " + sing
	if !isCreate && rec != nil {
		id = fmt.Sprint(rec["id"])
		actionURL = fmt.Sprintf("%s/%s", resBase, html.EscapeString(url.PathEscape(id)))
		heading = fmt.Sprintf("Edit %s (%s)", sing, id)
	}

	b.WriteString("<div class=\"rg-page-header\"><div>")
	fmt.Fprintf(&b, "<h1 class=\"rg-page-title\">%s</h1></div>", html.EscapeString(heading))
	fmt.Fprintf(&b, "<a class=\"rg-btn\" href=\"%s\">Back to %s</a></div>\n", resBase, html.EscapeString(spec.Title))

	b.WriteString("<div class=\"rg-card\">\n")
	fmt.Fprintf(&b, "<form method=\"post\" action=\"%s\" novalidate>\n", actionURL)
	fmt.Fprintf(&b, "  <input type=\"hidden\" name=\"_csrf\" value=\"%s\">\n", html.EscapeString(csrfToken))

	for _, f := range spec.Fields {
		if f.HiddenOnForm {
			continue
		}
		fRender := f
		if f.BelongsTo != nil && ext.BelongsToOptions != nil {
			if btOpts, ok := ext.BelongsToOptions[f.Name]; ok && len(btOpts) > 0 {
				fRender.Type = FieldSelect
				fRender.Options = btOpts
			}
		}
		var cur any
		if rec != nil && rec[f.Name] != nil {
			cur = rec[f.Name]
		} else if f.Default != nil {
			cur = f.Default
		}
		var fieldErrs []string
		if verr != nil && verr.Errors != nil {
			fieldErrs = verr.Errors[f.Name]
		}
		renderFormFieldHTML(&b, fRender, cur, fieldErrs)
	}

	if (isCreate && !spec.DisableCreate) || (!isCreate && !spec.DisableUpdate) {
		b.WriteString("  <div class=\"rg-inline-form\"><button class=\"rg-btn rg-btn-primary\" type=\"submit\">Save Changes</button></div>\n")
	}
	b.WriteString("</form>\n</div>\n")

	if !isCreate && id != "" {
		if spec.Workflow != nil && spec.Workflow.StateField != "" {
			curState := fmt.Sprint(rec[spec.Workflow.StateField])
			if curState == "" || rec[spec.Workflow.StateField] == nil {
				curState = spec.Workflow.Initial
			}
			nextStates := spec.Workflow.Transitions[curState]
			b.WriteString("<section class=\"rg-card\" aria-label=\"Resource workflow\"><h2 class=\"rg-card-title\">Workflow State Machine</h2>")
			fmt.Fprintf(&b, "<p>Current State (<code>%s</code>): <span class=\"rg-badge rg-badge-info\">%s</span></p>",
				html.EscapeString(spec.Workflow.StateField), html.EscapeString(curState))
			if len(nextStates) > 0 {
				b.WriteString("<div class=\"rg-inline-form\">")
				for _, ns := range nextStates {
					fmt.Fprintf(&b, "<form class=\"rg-inline-form\" method=\"post\" action=\"%s/transition\"><input type=\"hidden\" name=\"_csrf\" value=\"%s\"><input type=\"hidden\" name=\"state\" value=\"%s\"><button class=\"rg-btn rg-btn-sm rg-btn-primary\" type=\"submit\">Transition &rarr; %s</button></form>",
						actionURL, html.EscapeString(csrfToken), html.EscapeString(ns), html.EscapeString(ns))
				}
				b.WriteString("</div>")
			}
			b.WriteString("</section>\n")
		}

		// Row actions & Delete card
		var rowActions []ActionSpec
		names := make([]string, 0, len(spec.Actions))
		for n := range spec.Actions {
			names = append(names, n)
		}
		slices.Sort(names)
		for _, n := range names {
			act := spec.Actions[n]
			if act.Scope == ActionScopeRow || act.Scope == ActionScopeBoth || act.Scope == "" {
				rowActions = append(rowActions, act)
			}
		}
		if len(rowActions) > 0 || !spec.DisableDelete {
			b.WriteString("<section class=\"rg-card\" aria-label=\"Record operations\"><h2 class=\"rg-card-title\">Operations &amp; Lifecycle</h2><div class=\"rg-inline-form\">\n")
			for _, act := range rowActions {
				confirmAttr := ""
				if act.ConfirmDestructive {
					confirmAttr = fmt.Sprintf(" data-rg-confirm=\"Confirm %s?\"", html.EscapeString(act.Label))
				}
				fmt.Fprintf(&b, "<form class=\"rg-inline-form\" method=\"post\" action=\"%s/actions/%s\"%s>",
					actionURL, html.EscapeString(act.Name), confirmAttr)
				fmt.Fprintf(&b, "<input type=\"hidden\" name=\"_csrf\" value=\"%s\">", html.EscapeString(csrfToken))
				if act.ConfirmDestructive {
					b.WriteString("<input type=\"hidden\" name=\"confirm\" value=\"true\">")
				}
				fmt.Fprintf(&b, "<button class=\"rg-btn\" type=\"submit\">%s</button></form>\n", html.EscapeString(act.Label))
			}
			if !spec.DisableDelete {
				fmt.Fprintf(&b, "<form class=\"rg-inline-form\" method=\"post\" action=\"%s/delete\" data-rg-confirm=\"Permanently delete %s?\">",
					actionURL, html.EscapeString(id))
				fmt.Fprintf(&b, "<input type=\"hidden\" name=\"_csrf\" value=\"%s\">", html.EscapeString(csrfToken))
				if spec.ConfirmDelete {
					b.WriteString("<label class=\"rg-inline-form\"><input type=\"checkbox\" name=\"confirm\" value=\"true\" required> Confirm delete</label>")
				}
				b.WriteString("<button class=\"rg-btn rg-btn-danger\" type=\"submit\">Delete Record</button></form>\n")
			}
			b.WriteString("</div></section>\n")
		}

		for _, hm := range ext.HasManyTables {
			secTitle := hm.Spec.Title
			if secTitle == "" {
				secTitle = "Related " + hm.ChildSpec.Title
			}
			childBase := fmt.Sprintf("%s/resources/%s", escPrefix, html.EscapeString(hm.ChildSpec.Slug))
			b.WriteString("<section class=\"rg-card\" aria-label=\"Related records\"><div class=\"rg-toolbar\">")
			fmt.Fprintf(&b, "<h2 class=\"rg-card-title\">%s (%d)</h2>", html.EscapeString(secTitle), len(hm.Rows))
			if !hm.ChildSpec.DisableCreate {
				fmt.Fprintf(&b, "<a class=\"rg-btn rg-btn-sm rg-btn-primary\" href=\"%s/new?prefill_%s=%s\">+ New %s</a>",
					childBase, html.EscapeString(url.QueryEscape(hm.Spec.ForeignKey)), html.EscapeString(url.QueryEscape(id)),
					html.EscapeString(singularName(hm.ChildSpec.SingularTitle, hm.ChildSpec.Title)))
			}
			b.WriteString("</div><div class=\"rg-table-wrap\"><table class=\"rg-table\"><thead><tr><th scope=\"col\">ID</th>")
			var cols []FieldSpec
			for _, cf := range hm.ChildSpec.Fields {
				if !cf.HiddenOnIndex && cf.Name != hm.Spec.ForeignKey {
					cols = append(cols, cf)
					fmt.Fprintf(&b, "<th scope=\"col\">%s</th>", html.EscapeString(fieldLabel(cf)))
				}
			}
			b.WriteString("<th scope=\"col\">Manage</th></tr></thead><tbody>")
			if len(hm.Rows) == 0 {
				fmt.Fprintf(&b, "<tr><td colspan=\"%d\" class=\"rg-help\">No related records yet.</td></tr>", len(cols)+2)
			}
			for _, row := range hm.Rows {
				cid := fmt.Sprint(row["id"])
				fmt.Fprintf(&b, "<tr><td><code>%s</code></td>", html.EscapeString(cid))
				for _, cf := range cols {
					b.WriteString("<td>" + formatRecordCell(cf, row[cf.Name]) + "</td>")
				}
				fmt.Fprintf(&b, "<td><a class=\"rg-btn rg-btn-sm\" href=\"%s/%s\">Open</a></td></tr>",
					childBase, html.EscapeString(url.PathEscape(cid)))
			}
			b.WriteString("</tbody></table></div></section>\n")
		}
	}
	return b.String()
}

func renderFormFieldHTML(b *strings.Builder, f FieldSpec, val any, errs []string) {
	id := "field-" + Slugify(f.Name)
	errID := id + "-err"
	helpID := id + "-help"
	var describedBy []string
	if f.HelpText != "" {
		describedBy = append(describedBy, helpID)
	}
	if len(errs) > 0 {
		describedBy = append(describedBy, errID)
	}
	ariaAttrs := fmt.Sprintf(" data-error=%q", html.EscapeString(errID))
	if len(errs) > 0 {
		ariaAttrs += " aria-invalid=\"true\""
	} else {
		ariaAttrs += " aria-invalid=\"false\""
	}
	if len(describedBy) > 0 {
		ariaAttrs += fmt.Sprintf(" aria-describedby=\"%s\"", strings.Join(describedBy, " "))
	}
	roAttr := ""
	if f.ReadOnly {
		roAttr = " readonly"
	}
	reqAttr := ""
	if f.Required && f.Type != FieldBoolean {
		reqAttr = " required"
	}
	noCorrectAttr := ""
	if f.Type == FieldEmail || f.Type == FieldURL || f.Type == FieldSlug {
		noCorrectAttr = " autocorrect=\"off\" autocapitalize=\"none\" spellcheck=\"false\""
	}
	strVal := ""
	if val != nil {
		strVal = fmt.Sprint(val)
	}

	b.WriteString("  <div class=\"rg-field\">\n")
	if f.Type == FieldBoolean {
		checked := ""
		if val == true || strVal == "true" || strVal == "1" || strVal == "on" {
			checked = " checked"
		}
		fmt.Fprintf(b, "    <label class=\"rg-inline-form\" for=\"%s\"><input id=\"%s\" type=\"checkbox\" name=\"%s\" value=\"true\"%s%s> <span>%s</span></label>\n",
			html.EscapeString(id), html.EscapeString(id), html.EscapeString(f.Name), checked, ariaAttrs, html.EscapeString(fieldLabel(f)))
	} else {
		reqMark := ""
		if f.Required {
			reqMark = " *"
		}
		fmt.Fprintf(b, "    <label class=\"rg-label\" for=\"%s\">%s%s</label>\n",
			html.EscapeString(id), html.EscapeString(fieldLabel(f)), reqMark)
		switch f.Type {
		case FieldTextarea, FieldJSON:
			cls := "rg-textarea"
			if f.Type == FieldJSON {
				cls += " rg-textarea-mono"
			}
			fmt.Fprintf(b, "    <textarea id=\"%s\" class=\"%s\" name=\"%s\" rows=\"4\"%s%s%s>%s</textarea>\n",
				html.EscapeString(id), cls, html.EscapeString(f.Name), roAttr, reqAttr, ariaAttrs, html.EscapeString(strVal))
		case FieldSelect, FieldBadge:
			fmt.Fprintf(b, "    <select id=\"%s\" class=\"rg-select\" name=\"%s\"%s%s>\n",
				html.EscapeString(id), html.EscapeString(f.Name), reqAttr, ariaAttrs)
			if !f.Required {
				b.WriteString("      <option value=\"\">— Select —</option>\n")
			}
			for _, opt := range f.Options {
				sel := ""
				if opt.Value == strVal {
					sel = " selected"
				}
				fmt.Fprintf(b, "      <option value=\"%s\"%s>%s</option>\n",
					html.EscapeString(opt.Value), sel, html.EscapeString(opt.Label))
			}
			b.WriteString("    </select>\n")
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
			}
			fmt.Fprintf(b, "    <input id=\"%s\" class=\"rg-input\" type=\"%s\" name=\"%s\" value=\"%s\" placeholder=\"%s\"%s%s%s%s>\n",
				html.EscapeString(id), inputType, html.EscapeString(f.Name), html.EscapeString(strVal),
				html.EscapeString(f.Placeholder), roAttr, reqAttr, noCorrectAttr, ariaAttrs)
		}
	}

	if f.HelpText != "" {
		fmt.Fprintf(b, "    <p id=\"%s\" class=\"rg-help\">%s</p>\n", html.EscapeString(helpID), html.EscapeString(f.HelpText))
	}
	if len(errs) > 0 {
		fmt.Fprintf(b, "    <p id=\"%s\" class=\"rg-field-error\" role=\"alert\">%s</p>\n",
			html.EscapeString(errID), html.EscapeString(strings.Join(errs, " ")))
	} else {
		fmt.Fprintf(b, "    <p id=\"%s\" class=\"rg-field-error\" hidden></p>\n", html.EscapeString(errID))
	}
	b.WriteString("  </div>\n")
}

func renderCMSIndexBody(prefix string, ct ContentTypeSpec, items []ContentItem, statusFilter, search, csrfToken string) string {
	var b strings.Builder
	escPrefix := html.EscapeString(prefix)
	cmsBase := fmt.Sprintf("%s/cms/%s", escPrefix, html.EscapeString(ct.Slug))

	b.WriteString("<div class=\"rg-page-header\"><div>")
	fmt.Fprintf(&b, "<h1 class=\"rg-page-title\">%s</h1><p class=\"rg-subtitle\">Structured block publishing, workflow states, and immutable revision history.</p></div>", html.EscapeString(ct.Title))
	b.WriteString("<div class=\"rg-inline-form\">")
	fmt.Fprintf(&b, "<form method=\"post\" action=\"%s/cms-publish-scheduled\"><input type=\"hidden\" name=\"_csrf\" value=\"%s\"><button class=\"rg-btn\" type=\"submit\">Run Scheduled Publisher</button></form>", escPrefix, html.EscapeString(csrfToken))
	fmt.Fprintf(&b, "<a class=\"rg-btn rg-btn-primary\" href=\"%s/new\">+ New %s</a>", cmsBase, html.EscapeString(singularName(ct.SingularTitle, ct.Title)))
	b.WriteString("</div></div>\n")

	// Workflow status filter tabs + search
	b.WriteString("<div class=\"rg-toolbar\"><div class=\"rg-inline-form\">")
	for _, st := range []struct{ val, label string }{
		{"", "All"},
		{"draft", "Draft"},
		{"in_review", "In Review"},
		{"scheduled", "Scheduled"},
		{"published", "Published"},
		{"archived", "Archived"},
	} {
		cls := "rg-btn rg-btn-sm"
		if statusFilter == st.val {
			cls += " rg-btn-primary"
		}
		fmt.Fprintf(&b, "<a class=\"%s\" href=\"%s?status=%s\">%s</a>", cls, cmsBase, st.val, st.label)
	}
	b.WriteString("</div>")
	fmt.Fprintf(&b, "<form class=\"rg-inline-form\" method=\"get\" action=\"%s\"><input type=\"hidden\" name=\"status\" value=\"%s\"><input class=\"rg-input\" type=\"search\" name=\"q\" value=\"%s\" placeholder=\"Search %s...\" aria-label=\"Search %s\"><button class=\"rg-btn\" type=\"submit\">Search</button></form></div>\n",
		cmsBase, html.EscapeString(statusFilter), html.EscapeString(search), html.EscapeString(ct.Title), html.EscapeString(ct.Title))

	b.WriteString("<div class=\"rg-table-wrap\"><table class=\"rg-table\"><thead><tr><th scope=\"col\">Title</th><th scope=\"col\">Slug</th><th scope=\"col\">Status</th><th scope=\"col\">Author</th><th scope=\"col\">Rev</th><th scope=\"col\">Updated</th><th scope=\"col\">Studio</th></tr></thead><tbody>\n")
	if len(items) == 0 {
		b.WriteString("<tr><td colspan=\"7\" class=\"rg-help\">No entries yet. Click + New to compose in Block Studio.</td></tr>\n")
	}
	for _, item := range items {
		fmt.Fprintf(&b, "<tr><td><strong>%s</strong></td><td><code>/%s</code></td><td><span class=\"rg-badge rg-badge-%s\">%s</span></td><td>%s</td><td>v%d</td><td>%s</td><td><a class=\"rg-btn rg-btn-sm\" href=\"%s/%s\">Open Studio</a></td></tr>\n",
			html.EscapeString(item.Title),
			html.EscapeString(item.Slug),
			html.EscapeString(string(item.Status)),
			html.EscapeString(string(item.Status)),
			html.EscapeString(item.AuthorID),
			item.CurrentRevision,
			html.EscapeString(item.UpdatedAt.UTC().Format("2006-01-02 15:04")),
			cmsBase,
			html.EscapeString(url.PathEscape(item.ID)),
		)
	}
	b.WriteString("</tbody></table></div>\n")
	return b.String()
}

type cmsEditorViewExtras struct {
	CustomBlockTypes []string
	PreviewLinks     map[string]string // themeTitle -> signed /admin/preview?token=...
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
	mediaItems []MediaItem,
	verr *ValidationError,
	csrfToken string,
	extras ...cmsEditorViewExtras,
) string {
	var ext cmsEditorViewExtras
	if len(extras) > 0 {
		ext = extras[0]
	}
	var b strings.Builder
	escPrefix := html.EscapeString(prefix)
	cmsBase := fmt.Sprintf("%s/cms/%s", escPrefix, html.EscapeString(ct.Slug))
	sing := singularName(ct.SingularTitle, ct.Title)

	actionURL := cmsBase
	heading := "Compose " + sing
	if !isCreate {
		actionURL = fmt.Sprintf("%s/%s", cmsBase, html.EscapeString(url.PathEscape(item.ID)))
		heading = fmt.Sprintf("Editing %s — %s (v%d)", sing, item.Title, item.CurrentRevision)
	}

	blocksJSON := "[\n  {\"type\": \"paragraph\", \"text\": \"\"}\n]"
	if len(item.Blocks) > 0 {
		if raw, err := json.MarshalIndent(item.Blocks, "", "  "); err == nil {
			blocksJSON = string(raw)
		}
	}

	b.WriteString("<div class=\"rg-page-header\"><div>")
	fmt.Fprintf(&b, "<h1 class=\"rg-page-title\">%s</h1></div>", html.EscapeString(heading))
	fmt.Fprintf(&b, "<a class=\"rg-btn\" href=\"%s\">Back to %s</a></div>\n", cmsBase, html.EscapeString(ct.Title))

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
			fmt.Fprintf(&b, "<a class=\"%s\" href=\"%s\">%s (%s)</a>", cls, html.EscapeString(href), html.EscapeString(loc.Label), html.EscapeString(strings.ToUpper(loc.Code)))
		}
		b.WriteString("</div></div>\n")
	}

	b.WriteString("<div class=\"rg-grid-2col\">\n<div>\n")
	fmt.Fprintf(&b, "<form class=\"rg-card\" method=\"post\" action=\"%s\" novalidate>\n", actionURL)
	fmt.Fprintf(&b, "  <input type=\"hidden\" name=\"_csrf\" value=\"%s\">\n", html.EscapeString(csrfToken))
	if ext.ActiveLocale != "" {
		fmt.Fprintf(&b, "  <input type=\"hidden\" name=\"_locale\" value=\"%s\">\n", html.EscapeString(ext.ActiveLocale))
	}

	var titleErrs, slugErrs, blockErrs []string
	if verr != nil && verr.Errors != nil {
		titleErrs = verr.Errors["title"]
		slugErrs = verr.Errors["slug"]
		blockErrs = verr.Errors["blocks"]
	}
	renderFormFieldHTML(&b, FieldSpec{Name: "title", Label: "Title", Type: FieldText, Required: true}, item.Title, titleErrs)
	renderFormFieldHTML(&b, FieldSpec{Name: "slug", Label: "URL Slug", Type: FieldSlug, HelpText: "Auto-generated from title when left blank."}, item.Slug, slugErrs)
	if ct.SupportsExcerpt {
		renderFormFieldHTML(&b, FieldSpec{Name: "excerpt", Label: "Summary / Excerpt", Type: FieldTextarea}, item.Excerpt, nil)
	}

	if ct.SupportsBlocks {
		if !isCreate && item.ID != "" {
			collabURL := fmt.Sprintf("%s/api/cms/%s/%s/collab", escPrefix, html.EscapeString(ct.Slug), html.EscapeString(url.PathEscape(item.ID)))
			fmt.Fprintf(&b, "  <div class=\"rg-collab-bar\" data-rg-collab-endpoint=\"%s\" data-rg-csrf=\"%s\"><span data-rg-collab-peers=\"true\">Collaborative CRDT Session Active</span><span class=\"rg-badge\">Peritext + MoveTree Ready</span></div>\n", collabURL, html.EscapeString(csrfToken))
		}
		words, readMins := CountContentWords(item.Blocks)
		type mediaOpt struct {
			URL   string `json:"url"`
			Alt   string `json:"alt"`
			Label string `json:"label"`
		}
		var imgOpts []mediaOpt
		for _, m := range mediaItems {
			if strings.HasPrefix(m.MIMEType, "image/") {
				imgOpts = append(imgOpts, mediaOpt{
					URL:   m.URL,
					Alt:   m.AltText,
					Label: m.Filename,
				})
			}
		}
		mediaJSONBytes, _ := json.Marshal(imgOpts)

		b.WriteString("  <div class=\"rg-field\">\n")
		fmt.Fprintf(&b, "    <div class=\"rg-toolbar\"><label class=\"rg-label\" for=\"field-blocks-json\">Structured Block Studio</label><span class=\"rg-badge\" data-rg-word-stats=\"true\">%d words · ~%d min read</span></div>\n", words, readMins)
		fmt.Fprintf(&b, "    <div data-rg-block-composer=\"true\" data-rg-custom-blocks=\"%s\" data-rg-media-options=\"%s\"></div>\n",
			html.EscapeString(strings.Join(ext.CustomBlockTypes, ",")),
			html.EscapeString(string(mediaJSONBytes)),
		)
		b.WriteString("    <p class=\"rg-help\">Canonical structured JSON blocks (works directly without JavaScript or via visual Block Studio controls above):</p>\n")
		fmt.Fprintf(&b, "    <textarea id=\"field-blocks-json\" class=\"rg-textarea rg-textarea-mono\" name=\"blocks_json\" rows=\"8\">%s</textarea>\n", html.EscapeString(blocksJSON))
		if len(blockErrs) > 0 {
			fmt.Fprintf(&b, "    <p class=\"rg-field-error\" role=\"alert\">%s</p>\n", html.EscapeString(strings.Join(blockErrs, " ")))
		}
		b.WriteString("  </div>\n")
	}

	for _, cf := range ct.Fields {
		var cur any
		if item.Fields != nil {
			cur = item.Fields[cf.Name]
		}
		var ferrs []string
		if verr != nil && verr.Errors != nil {
			ferrs = verr.Errors[cf.Name]
		}
		renderFormFieldHTML(&b, cf, cur, ferrs)
	}

	if len(terms) > 0 {
		b.WriteString("  <fieldset class=\"rg-field\"><legend class=\"rg-label\">Taxonomies &amp; Terms</legend><div class=\"rg-inline-form\">\n")
		for _, tm := range terms {
			chk := ""
			if slices.Contains(item.TermIDs, tm.ID) {
				chk = " checked"
			}
			fmt.Fprintf(&b, "    <label class=\"rg-inline-form\"><input type=\"checkbox\" name=\"term_ids\" value=\"%s\"%s> %s (%s)</label>\n",
				html.EscapeString(tm.ID), chk, html.EscapeString(tm.Name), html.EscapeString(tm.Taxonomy))
		}
		b.WriteString("  </div></fieldset>\n")
	}

	if ct.SupportsMedia && len(mediaItems) > 0 {
		opts := make([]FieldOption, 0, len(mediaItems))
		for _, m := range mediaItems {
			opts = append(opts, FieldOption{Value: m.ID, Label: fmt.Sprintf("%s (%s)", m.Filename, m.MIMEType)})
		}
		renderFormFieldHTML(&b, FieldSpec{Name: "featured_media_id", Label: "Featured Media Asset", Type: FieldSelect, Options: opts}, item.FeaturedMediaID, nil)
	}

	renderFormFieldHTML(&b, FieldSpec{Name: "change_note", Label: "Revision Note", Type: FieldText, Placeholder: "Describe editorial update..."}, "", nil)

	b.WriteString("  <div class=\"rg-inline-form\"><button class=\"rg-btn rg-btn-primary\" type=\"submit\">Save Revision</button></div>\n")
	b.WriteString("</form>\n")

	if !isCreate && item.RenderedHTML != "" {
		b.WriteString("<section class=\"rg-card\" aria-label=\"Sanitized HTML preview\"><h2 class=\"rg-card-title\">Rendered Semantic HTML Preview</h2>\n")
		b.WriteString(item.RenderedHTML)
		b.WriteString("</section>\n")
	}
	b.WriteString("</div>\n")

	// Right column: Revision Diff + Document Outline + Theme Preview + Editorial Workflow + Revisions + Delete
	b.WriteString("<div>\n")
	if ext.ActiveDiff != nil {
		d := ext.ActiveDiff
		b.WriteString("<section class=\"rg-card\" aria-label=\"Revision diff inspector\">")
		fmt.Fprintf(&b, "<div class=\"rg-toolbar\"><h2 class=\"rg-card-title\">Revision Diff (v%d &rarr; v%d)</h2><a class=\"rg-btn rg-btn-sm\" href=\"%s\">Close Diff</a></div>",
			d.FromRevision, d.ToRevision, actionURL)
		fmt.Fprintf(&b, "<div class=\"rg-inline-form\"><span class=\"rg-badge rg-badge-success\">+%d added</span><span class=\"rg-badge rg-badge-warning\">~%d edited</span><span class=\"rg-badge rg-badge-danger\">-%d removed</span></div>",
			d.BlocksAdded, d.BlocksEdited, d.BlocksRemoved)
		b.WriteString("<ul class=\"rg-diff-list\">")
		for _, ln := range d.SummaryLines {
			fmt.Fprintf(&b, "<li><code>%s</code></li>", html.EscapeString(ln))
		}
		b.WriteString("</ul></section>\n")
	}
	if ct.SupportsBlocks {
		b.WriteString("<section class=\"rg-card\" aria-label=\"AI editorial co-pilot\" data-rg-ai-copilot=\"true\" data-rg-ai-endpoint=\"" + escPrefix + "/api/ai/assist\" data-rg-csrf=\"" + html.EscapeString(csrfToken) + "\">")
		b.WriteString("<h2 class=\"rg-card-title\">Editorial Co-Pilot</h2><p class=\"rg-help\">Generate summaries, SEO metadata, starter outlines, or readability diagnostics:</p>")
		b.WriteString("<div class=\"rg-inline-form\">")
		b.WriteString("<button type=\"button\" class=\"rg-btn rg-btn-sm\" data-rg-ai-task=\"seo_meta\">Suggest Summary &amp; SEO</button>")
		b.WriteString("<button type=\"button\" class=\"rg-btn rg-btn-sm\" data-rg-ai-task=\"critique\">Critique Readability</button>")
		b.WriteString("<button type=\"button\" class=\"rg-btn rg-btn-sm\" data-rg-ai-task=\"outline\">Append Outline</button>")
		b.WriteString("</div><div class=\"rg-help\" data-rg-ai-output=\"true\"></div></section>\n")

		b.WriteString("<section class=\"rg-card\" aria-label=\"Document outline\"><h2 class=\"rg-card-title\">Document Outline</h2><ul class=\"rg-nav-list\" data-rg-block-outline=\"true\">")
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
	if !isCreate && len(ext.PreviewLinks) > 0 {
		b.WriteString("<section class=\"rg-card\" aria-label=\"Visual theme preview\"><h2 class=\"rg-card-title\">Live Theme &amp; Draft Preview</h2><p class=\"rg-help\">HMAC-SHA256 signed shareable preview links (safe for unpublished drafts without mutating live theme):</p><div class=\"rg-inline-form\">")
		themeNames := make([]string, 0, len(ext.PreviewLinks))
		for k := range ext.PreviewLinks {
			themeNames = append(themeNames, k)
		}
		slices.Sort(themeNames)
		for _, tn := range themeNames {
			fmt.Fprintf(&b, "<a class=\"rg-btn rg-btn-sm\" href=\"%s\" target=\"_blank\" rel=\"noopener\">Preview: %s</a>",
				html.EscapeString(ext.PreviewLinks[tn]), html.EscapeString(tn))
		}
		b.WriteString("</div></section>\n")
	}
	if !isCreate {
		b.WriteString("<section class=\"rg-card\" aria-label=\"Publishing workflow\"><h2 class=\"rg-card-title\">Editorial Workflow</h2>\n")
		fmt.Fprintf(&b, "<p>Current Status: <span class=\"rg-badge rg-badge-%s\">%s</span></p>\n",
			html.EscapeString(string(item.Status)), html.EscapeString(string(item.Status)))
		fmt.Fprintf(&b, "<form method=\"post\" action=\"%s/transition\">\n", actionURL)
		fmt.Fprintf(&b, "  <input type=\"hidden\" name=\"_csrf\" value=\"%s\">\n", html.EscapeString(csrfToken))
		b.WriteString("  <div class=\"rg-field\"><label class=\"rg-label\" for=\"wf-status\">Transition To</label><select id=\"wf-status\" class=\"rg-select\" name=\"status\">")
		for _, target := range []ContentStatus{StatusDraft, StatusInReview, StatusScheduled, StatusPublished, StatusArchived} {
			if CanTransitionContentStatus(item.Status, target) {
				sel := ""
				if target == item.Status {
					sel = " selected"
				}
				fmt.Fprintf(&b, "<option value=\"%s\"%s>%s</option>", target, sel, target)
			}
		}
		b.WriteString("</select></div>\n")
		schedVal := ""
		if item.PublishAt != nil {
			schedVal = item.PublishAt.UTC().Format(time.RFC3339)
		}
		b.WriteString("  <div class=\"rg-field\"><label class=\"rg-label\" for=\"wf-pub-at\">Schedule Publish At (RFC3339 UTC)</label>")
		fmt.Fprintf(&b, "<input id=\"wf-pub-at\" class=\"rg-input\" type=\"text\" name=\"publish_at\" value=\"%s\" placeholder=\"2026-12-01T09:00:00Z\"></div>\n", html.EscapeString(schedVal))
		b.WriteString("  <button class=\"rg-btn rg-btn-primary\" type=\"submit\">Update Workflow State</button>\n</form>\n</section>\n")

		b.WriteString("<section class=\"rg-card\" aria-label=\"Revision history\"><h2 class=\"rg-card-title\">Immutable Revisions</h2>\n")
		if len(revs) == 0 {
			b.WriteString("<p class=\"rg-help\">No revisions recorded.</p>")
		} else {
			b.WriteString("<ul class=\"rg-nav-list\">\n")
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
					fmt.Fprintf(&b, "<form method=\"post\" action=\"%s/rollback\" data-rg-confirm=\"Rollback to v%d?\"><input type=\"hidden\" name=\"_csrf\" value=\"%s\"><input type=\"hidden\" name=\"revision\" value=\"%d\"><button class=\"rg-btn rg-btn-sm\" type=\"submit\">Restore v%d</button></form>",
						actionURL, rv.Revision, html.EscapeString(csrfToken), rv.Revision, rv.Revision)
					b.WriteString("</div>")
				}
				b.WriteString("</li>\n")
			}
			b.WriteString("</ul>\n")
		}
		b.WriteString("</section>\n")

		b.WriteString("<section class=\"rg-card\" aria-label=\"Delete entry\"><h2 class=\"rg-card-title\">Danger Zone</h2>")
		fmt.Fprintf(&b, "<form class=\"rg-inline-form\" method=\"post\" action=\"%s/delete\" data-rg-confirm=\"Permanently delete %s?\"><input type=\"hidden\" name=\"_csrf\" value=\"%s\"><label class=\"rg-inline-form\"><input type=\"checkbox\" name=\"confirm\" value=\"true\" required> Confirm delete</label><button class=\"rg-btn rg-btn-sm rg-btn-danger\" type=\"submit\">Delete Entry</button></form></section>\n",
			actionURL, html.EscapeString(item.Title), html.EscapeString(csrfToken))
	}
	b.WriteString("</div>\n</div>\n")
	return b.String()
}

func renderMediaLibraryBody(prefix string, items []MediaItem, search, csrfToken string) string {
	var b strings.Builder
	escPrefix := html.EscapeString(prefix)
	b.WriteString("<div class=\"rg-page-header\"><div><h1 class=\"rg-page-title\">Media Library</h1><p class=\"rg-subtitle\">Magic-byte MIME verification, SHA-256 content digests, and accessible alt-text metadata.</p></div></div>\n")

	fmt.Fprintf(&b, "<section class=\"rg-card\" aria-label=\"Upload media\"><h2 class=\"rg-card-title\">Upload Asset</h2><form method=\"post\" action=\"%s/media\" enctype=\"multipart/form-data\">\n", escPrefix)
	fmt.Fprintf(&b, "  <input type=\"hidden\" name=\"_csrf\" value=\"%s\">\n", html.EscapeString(csrfToken))
	b.WriteString("  <div class=\"rg-field\"><label class=\"rg-label\" for=\"media-file\">File *</label><input id=\"media-file\" class=\"rg-input\" type=\"file\" name=\"file\" required></div>\n")
	b.WriteString("  <div class=\"rg-field\"><label class=\"rg-label\" for=\"media-alt\">Accessible Alt Text</label><input id=\"media-alt\" class=\"rg-input\" type=\"text\" name=\"alt_text\" placeholder=\"Describe the image for screen readers...\"></div>\n")
	b.WriteString("  <div class=\"rg-field\"><label class=\"rg-label\" for=\"media-cap\">Caption</label><input id=\"media-cap\" class=\"rg-input\" type=\"text\" name=\"caption\"></div>\n")
	b.WriteString("  <button class=\"rg-btn rg-btn-primary\" type=\"submit\">Upload to Library</button>\n</form></section>\n")

	fmt.Fprintf(&b, "<form class=\"rg-toolbar\" method=\"get\" action=\"%s/media\"><div class=\"rg-inline-form\"><input class=\"rg-input\" type=\"search\" name=\"q\" value=\"%s\" placeholder=\"Search filename or alt text...\" aria-label=\"Search media\"><button class=\"rg-btn\" type=\"submit\">Filter</button></div><span class=\"rg-help\">%d assets</span></form>\n",
		escPrefix, html.EscapeString(search), len(items))

	b.WriteString("<div class=\"rg-media-grid\">\n")
	for _, it := range items {
		b.WriteString("<article class=\"rg-card\">\n")
		if strings.HasPrefix(it.MIMEType, "image/") {
			fmt.Fprintf(&b, "  <img class=\"rg-media-thumb\" src=\"%s\" alt=\"%s\" loading=\"lazy\">\n", html.EscapeString(it.URL), html.EscapeString(it.AltText))
		}
		fmt.Fprintf(&b, "  <strong>%s</strong><p class=\"rg-help\">%s · %d bytes", html.EscapeString(it.Filename), html.EscapeString(it.MIMEType), it.SizeBytes)
		if it.Width > 0 && it.Height > 0 {
			fmt.Fprintf(&b, " · %dx%d", it.Width, it.Height)
		}
		b.WriteString("</p>\n")
		fmt.Fprintf(&b, "  <form method=\"post\" action=\"%s/media/%s/delete\" data-rg-confirm=\"Delete %s?\"><input type=\"hidden\" name=\"_csrf\" value=\"%s\"><input type=\"hidden\" name=\"confirm\" value=\"true\"><button class=\"rg-btn rg-btn-sm rg-btn-danger\" type=\"submit\">Delete</button></form>\n",
			escPrefix, html.EscapeString(url.PathEscape(it.ID)), html.EscapeString(it.Filename), html.EscapeString(csrfToken))
		b.WriteString("</article>\n")
	}
	b.WriteString("</div>\n")
	return b.String()
}

func renderTaxonomiesBody(prefix string, specs []TaxonomySpec, terms []Term, csrfToken string) string {
	var b strings.Builder
	escPrefix := html.EscapeString(prefix)
	hierSet := make(map[string]bool, len(specs))
	for _, sp := range specs {
		if sp.Hierarchical {
			hierSet[sp.Slug] = true
		}
	}
	termNames := make(map[string]string, len(terms))
	for _, tm := range terms {
		termNames[tm.ID] = tm.Name
	}

	b.WriteString("<div class=\"rg-page-header\"><div><h1 class=\"rg-page-title\">Taxonomies &amp; Terms</h1><p class=\"rg-subtitle\">Hierarchical categories (cycle-guarded) and flat content tags.</p></div></div>\n")

	fmt.Fprintf(&b, "<section class=\"rg-card\"><h2 class=\"rg-card-title\">Create Term</h2><form method=\"post\" action=\"%s/taxonomies\">\n", escPrefix)
	fmt.Fprintf(&b, "  <input type=\"hidden\" name=\"_csrf\" value=\"%s\">\n", html.EscapeString(csrfToken))
	b.WriteString("  <div class=\"rg-field\"><label class=\"rg-label\" for=\"tax-sel\">Taxonomy</label><select id=\"tax-sel\" class=\"rg-select\" name=\"taxonomy\">")
	for _, sp := range specs {
		fmt.Fprintf(&b, "<option value=\"%s\">%s</option>", html.EscapeString(sp.Slug), html.EscapeString(sp.Title))
	}
	b.WriteString("</select></div>\n")
	b.WriteString("  <div class=\"rg-field\"><label class=\"rg-label\" for=\"tax-name\">Name *</label><input id=\"tax-name\" class=\"rg-input\" type=\"text\" name=\"name\" required></div>\n")
	b.WriteString("  <div class=\"rg-field\"><label class=\"rg-label\" for=\"tax-parent\">Parent Term (optional, hierarchical taxonomies)</label><select id=\"tax-parent\" class=\"rg-select\" name=\"parent_id\"><option value=\"\">— Top-Level (No Parent) —</option>")
	for _, tm := range terms {
		if hierSet[tm.Taxonomy] {
			fmt.Fprintf(&b, "<option value=\"%s\">%s (%s · %s)</option>",
				html.EscapeString(tm.ID), html.EscapeString(tm.Name), html.EscapeString(tm.Taxonomy), html.EscapeString(tm.ID))
		}
	}
	b.WriteString("</select></div>\n")
	b.WriteString("  <button class=\"rg-btn rg-btn-primary\" type=\"submit\">Add Term</button>\n</form></section>\n")

	b.WriteString("<div class=\"rg-table-wrap\"><table class=\"rg-table\"><thead><tr><th scope=\"col\">ID</th><th scope=\"col\">Taxonomy</th><th scope=\"col\">Name</th><th scope=\"col\">Slug</th><th scope=\"col\">Parent</th><th scope=\"col\">Actions</th></tr></thead><tbody>\n")
	if len(terms) == 0 {
		b.WriteString("<tr><td colspan=\"6\" class=\"rg-help\">No terms created yet.</td></tr>\n")
	}
	for _, tm := range terms {
		parentDisp := tm.ParentID
		if pName := termNames[tm.ParentID]; pName != "" {
			parentDisp = fmt.Sprintf("%s (%s)", pName, tm.ParentID)
		}
		fmt.Fprintf(&b, "<tr><td><code>%s</code></td><td><span class=\"rg-badge\">%s</span></td><td>%s</td><td><code>%s</code></td><td>%s</td><td><form method=\"post\" action=\"%s/taxonomies/%s/delete\" data-rg-confirm=\"Delete term %s?\"><input type=\"hidden\" name=\"_csrf\" value=\"%s\"><button class=\"rg-btn rg-btn-sm rg-btn-danger\" type=\"submit\">Delete</button></form></td></tr>\n",
			html.EscapeString(tm.ID),
			html.EscapeString(tm.Taxonomy),
			html.EscapeString(tm.Name),
			html.EscapeString(tm.Slug),
			html.EscapeString(parentDisp),
			escPrefix,
			html.EscapeString(url.PathEscape(tm.ID)),
			html.EscapeString(tm.Name),
			html.EscapeString(csrfToken),
		)
	}
	b.WriteString("</tbody></table></div>\n")
	return b.String()
}

func renderMenusBody(prefix string, menus []NavigationMenu, csrfToken string) string {
	var b strings.Builder
	escPrefix := html.EscapeString(prefix)
	b.WriteString("<div class=\"rg-page-header\"><div><h1 class=\"rg-page-title\">Navigation Menus</h1><p class=\"rg-subtitle\">Manage primary, footer, and custom site navigation hierarchies via visual builder or JSON.</p></div></div>\n")

	fmt.Fprintf(&b, "<section class=\"rg-card\"><h2 class=\"rg-card-title\">Save Navigation Menu</h2><form method=\"post\" action=\"%s/menus\">\n", escPrefix)
	fmt.Fprintf(&b, "  <input type=\"hidden\" name=\"_csrf\" value=\"%s\">\n", html.EscapeString(csrfToken))
	b.WriteString("  <div class=\"rg-field\"><label class=\"rg-label\" for=\"menu-loc\">Location *</label><input id=\"menu-loc\" class=\"rg-input\" type=\"text\" name=\"location\" value=\"primary\" required></div>\n")
	b.WriteString("  <div class=\"rg-field\"><label class=\"rg-label\" for=\"menu-title\">Menu Title *</label><input id=\"menu-title\" class=\"rg-input\" type=\"text\" name=\"title\" value=\"Primary Navigation\" required></div>\n")
	b.WriteString("  <div class=\"rg-field\"><label class=\"rg-label\" for=\"menu-items\">Menu Links</label><div data-rg-menu-builder=\"true\"></div><p class=\"rg-help\">Canonical JSON menu items (synced automatically with visual builder above):</p><textarea id=\"menu-items\" class=\"rg-textarea rg-textarea-mono\" name=\"items_json\" rows=\"5\">[{\"label\": \"Home\", \"url\": \"/\"}]</textarea></div>\n")
	b.WriteString("  <button class=\"rg-btn rg-btn-primary\" type=\"submit\">Save Menu</button>\n</form></section>\n")

	for _, mn := range menus {
		raw, _ := json.MarshalIndent(mn.Items, "", "  ")
		fmt.Fprintf(&b, "<section class=\"rg-card\"><div class=\"rg-toolbar\"><h2 class=\"rg-card-title\">%s (<code>%s</code>)</h2><button type=\"button\" class=\"rg-btn rg-btn-sm\" data-rg-load-menu=\"%s\" data-rg-menu-location=\"%s\" data-rg-menu-title=\"%s\">Load into Visual Builder</button></div><pre><code>%s</code></pre></section>\n",
			html.EscapeString(mn.Title),
			html.EscapeString(mn.Location),
			html.EscapeString(string(raw)),
			html.EscapeString(mn.Location),
			html.EscapeString(mn.Title),
			html.EscapeString(string(raw)),
		)
	}
	return b.String()
}

func renderSettingsBody(prefix string, groups []SettingsGroup, values map[string]Record, verr *ValidationError, csrfToken string) string {
	var b strings.Builder
	escPrefix := html.EscapeString(prefix)
	b.WriteString("<div class=\"rg-page-header\"><div><h1 class=\"rg-page-title\">Application &amp; Site Settings</h1><p class=\"rg-subtitle\">Typed, validated, RBAC-protected configuration groups with full audit logging.</p></div></div>\n")

	for _, grp := range groups {
		cur := values[grp.Slug]
		b.WriteString("<section class=\"rg-card\">\n")
		fmt.Fprintf(&b, "<h2 class=\"rg-card-title\">%s</h2>", html.EscapeString(grp.Title))
		if grp.Description != "" {
			fmt.Fprintf(&b, "<p class=\"rg-help\">%s</p>", html.EscapeString(grp.Description))
		}
		fmt.Fprintf(&b, "<form method=\"post\" action=\"%s/settings/%s\" novalidate>\n", escPrefix, html.EscapeString(grp.Slug))
		fmt.Fprintf(&b, "  <input type=\"hidden\" name=\"_csrf\" value=\"%s\">\n", html.EscapeString(csrfToken))
		for _, f := range grp.Fields {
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
		b.WriteString("  <button class=\"rg-btn rg-btn-primary\" type=\"submit\">Save Settings</button>\n</form>\n</section>\n")
	}
	return b.String()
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
	escPrefix := html.EscapeString(prefix)
	b.WriteString("<div class=\"rg-page-header\"><div><h1 class=\"rg-page-title\">Visual Themes &amp; Signed Preview Switcher</h1><p class=\"rg-subtitle\">Switch active publication theme or generate signed, non-destructive stakeholder preview URLs for any draft or published page.</p></div></div>\n")

	b.WriteString("<div class=\"rg-grid-kpi\">\n")
	for _, th := range themes {
		b.WriteString("<article class=\"rg-card\">\n")
		fmt.Fprintf(&b, "  <h2 class=\"rg-card-title\">%s</h2>\n", html.EscapeString(th.Title))
		fmt.Fprintf(&b, "  <p class=\"rg-help\">%s · Palette: <code>%s</code></p>\n", html.EscapeString(th.Description), html.EscapeString(th.PaletteTone))
		if th.ID == activeThemeID {
			b.WriteString("  <span class=\"rg-badge rg-badge-success\">Active Production Theme</span>\n")
		} else {
			fmt.Fprintf(&b, "  <form method=\"post\" action=\"%s/themes\"><input type=\"hidden\" name=\"_csrf\" value=\"%s\"><input type=\"hidden\" name=\"theme_id\" value=\"%s\"><button class=\"rg-btn rg-btn-sm rg-btn-primary\" type=\"submit\">Activate Theme</button></form>\n",
				escPrefix, html.EscapeString(csrfToken), html.EscapeString(th.ID))
		}
		if len(sampleItems) > 0 && previewBuilder != nil {
			pURL := previewBuilder(sampleItems[0].Type, sampleItems[0].ID, th.ID)
			fmt.Fprintf(&b, "  <p><a class=\"rg-btn rg-btn-sm\" href=\"%s\" target=\"_blank\" rel=\"noopener\">Preview %q in %s</a></p>\n",
				html.EscapeString(pURL), html.EscapeString(sampleItems[0].Title), html.EscapeString(th.Title))
		}
		b.WriteString("</article>\n")
	}
	b.WriteString("</div>\n")
	return b.String()
}

func renderSignedPreviewHTML(prefix string, theme ThemeSpec, item ContentItem, rev int, allThemes []ThemeSpec, switcherLinks map[string]string) string {
	var b strings.Builder
	escPrefix := html.EscapeString(prefix)
	tone := theme.PaletteTone
	if tone == "" {
		tone = "light"
	}
	b.WriteString("<!DOCTYPE html>\n")
	fmt.Fprintf(&b, "<html lang=\"en\" data-rg-theme=\"%s\">\n<head>\n  <meta charset=\"utf-8\">\n  <meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n", html.EscapeString(tone))
	fmt.Fprintf(&b, "  <title>Preview: %s (%s)</title>\n", html.EscapeString(item.Title), html.EscapeString(theme.Title))
	b.WriteString(RenderContentSEOHeadHTML("http://localhost:8095", "RawGo Publication", item))
	fmt.Fprintf(&b, "  <link rel=\"stylesheet\" href=\"%s/assets/admin.css\">\n</head>\n", escPrefix)
	fmt.Fprintf(&b, "<body class=\"rg-admin-body\" data-rg-theme=\"%s\">\n", html.EscapeString(tone))
	b.WriteString("  <header class=\"rg-preview-banner\" role=\"region\" aria-label=\"Theme preview controls\">\n")
	fmt.Fprintf(&b, "    <div><strong>Signed Theme Preview</strong> · Content: <em>%s</em> (v%d, status: %s) · Theme: <span class=\"rg-badge\">%s</span></div>\n",
		html.EscapeString(item.Title), rev, html.EscapeString(string(item.Status)), html.EscapeString(theme.Title))
	b.WriteString("    <div class=\"rg-inline-form\">")
	for _, cand := range allThemes {
		if link := switcherLinks[cand.ID]; link != "" {
			cls := "rg-btn rg-btn-sm"
			if cand.ID == theme.ID {
				cls += " rg-btn-primary"
			}
			fmt.Fprintf(&b, "<a class=\"%s\" href=\"%s\">%s</a>", cls, html.EscapeString(link), html.EscapeString(cand.Title))
		}
	}
	b.WriteString("</div>\n  </header>\n")
	b.WriteString("  <main class=\"rg-main\"><article class=\"rg-card\">\n")
	fmt.Fprintf(&b, "    <h1 class=\"rg-page-title\">%s</h1>\n", html.EscapeString(item.Title))
	if item.Excerpt != "" {
		fmt.Fprintf(&b, "    <p class=\"rg-subtitle\">%s</p>\n", html.EscapeString(item.Excerpt))
	}
	b.WriteString("    <hr>\n")
	b.WriteString(item.RenderedHTML)
	b.WriteString("  </article></main>\n</body>\n</html>\n")
	return b.String()
}

func renderFormsIndexBody(prefix string, forms []FormSpec, counts map[string]int, csrfToken string) string {
	var b strings.Builder
	escPrefix := html.EscapeString(prefix)
	b.WriteString("<div class=\"rg-page-header\"><div><h1 class=\"rg-page-title\">Form Builder &amp; Submissions Inbox</h1><p class=\"rg-subtitle\">Create public intake/lead/contact forms with built-in honeypot anti-spam, sliding-window rate limits, and CSV export.</p></div></div>\n")

	defaultSchema := "[\n  {\"name\": \"name\", \"label\": \"Full Name\", \"type\": \"text\", \"required\": true},\n  {\"name\": \"email\", \"label\": \"Work Email\", \"type\": \"email\", \"required\": true},\n  {\"name\": \"message\", \"label\": \"Message\", \"type\": \"textarea\", \"required\": true}\n]"
	fmt.Fprintf(&b, "<section class=\"rg-card\"><h2 class=\"rg-card-title\">Create or Update Form</h2><form method=\"post\" action=\"%s/forms\">\n", escPrefix)
	fmt.Fprintf(&b, "  <input type=\"hidden\" name=\"_csrf\" value=\"%s\">\n", html.EscapeString(csrfToken))
	b.WriteString("  <div class=\"rg-grid-2col\"><div>")
	b.WriteString("    <div class=\"rg-field\"><label class=\"rg-label\" for=\"fm-title\">Form Title *</label><input id=\"fm-title\" class=\"rg-input\" type=\"text\" name=\"title\" placeholder=\"Contact Engineering\" required></div>")
	b.WriteString("    <div class=\"rg-field\"><label class=\"rg-label\" for=\"fm-slug\">Slug</label><input id=\"fm-slug\" class=\"rg-input\" type=\"text\" name=\"slug\" placeholder=\"contact\"></div>")
	b.WriteString("  </div><div>")
	b.WriteString("    <div class=\"rg-field\"><label class=\"rg-label\" for=\"fm-submit\">Submit Button Label</label><input id=\"fm-submit\" class=\"rg-input\" type=\"text\" name=\"submit_label\" value=\"Send Message\"></div>")
	b.WriteString("    <div class=\"rg-field\"><label class=\"rg-label\" for=\"fm-msg\">Success Message</label><input id=\"fm-msg\" class=\"rg-input\" type=\"text\" name=\"success_message\" value=\"Thank you — we received your submission.\"></div>")
	b.WriteString("  </div></div>\n")
	fmt.Fprintf(&b, "  <div class=\"rg-field\"><label class=\"rg-label\" for=\"fm-fields\">Typed Field Schema JSON</label><textarea id=\"fm-fields\" class=\"rg-textarea rg-textarea-mono\" name=\"fields_json\" rows=\"6\">%s</textarea></div>\n", html.EscapeString(defaultSchema))
	b.WriteString("  <button class=\"rg-btn rg-btn-primary\" type=\"submit\">Save Form</button>\n</form></section>\n")

	b.WriteString("<div class=\"rg-table-wrap\"><table class=\"rg-table\"><thead><tr><th scope=\"col\">Title</th><th scope=\"col\">Slug</th><th scope=\"col\">Fields</th><th scope=\"col\">Submissions</th><th scope=\"col\">Public URL</th><th scope=\"col\">Actions</th></tr></thead><tbody>\n")
	if len(forms) == 0 {
		b.WriteString("<tr><td colspan=\"6\" class=\"rg-help\">No forms created yet.</td></tr>\n")
	}
	for _, fm := range forms {
		pubHref := fmt.Sprintf("%s/public-forms/%s", escPrefix, html.EscapeString(url.PathEscape(fm.Slug)))
		if fm.TenantID != "" {
			pubHref += "?tenant_id=" + html.EscapeString(url.QueryEscape(fm.TenantID))
		}
		fmt.Fprintf(&b, "<tr><td><strong>%s</strong></td><td><code>%s</code></td><td>%d</td><td><span class=\"rg-badge rg-badge-info\">%d</span></td><td><a href=\"%s\" target=\"_blank\" rel=\"noopener\">Open Form</a></td><td class=\"rg-inline-form\"><a class=\"rg-btn rg-btn-sm\" href=\"%s/forms/%s\">Inbox</a><form method=\"post\" action=\"%s/forms/%s/delete\" data-rg-confirm=\"Delete form %s?\"><input type=\"hidden\" name=\"_csrf\" value=\"%s\"><button class=\"rg-btn rg-btn-sm rg-btn-danger\" type=\"submit\">Delete</button></form></td></tr>\n",
			html.EscapeString(fm.Title),
			html.EscapeString(fm.Slug),
			len(fm.Fields),
			counts[fm.Slug],
			pubHref,
			escPrefix,
			html.EscapeString(url.PathEscape(fm.Slug)),
			escPrefix,
			html.EscapeString(url.PathEscape(fm.Slug)),
			html.EscapeString(fm.Title),
			html.EscapeString(csrfToken),
		)
	}
	b.WriteString("</tbody></table></div>\n")
	return b.String()
}

func renderFormSubmissionsBody(prefix string, form FormSpec, subs []FormSubmission, statusFilter, csrfToken string) string {
	var b strings.Builder
	escPrefix := html.EscapeString(prefix)
	formBase := fmt.Sprintf("%s/forms/%s", escPrefix, html.EscapeString(url.PathEscape(form.Slug)))
	csvHref := fmt.Sprintf("%s/api/forms/%s/submissions/export.csv", escPrefix, html.EscapeString(url.PathEscape(form.Slug)))

	b.WriteString("<div class=\"rg-page-header\"><div>")
	fmt.Fprintf(&b, "<h1 class=\"rg-page-title\">%s — Submissions (%d)</h1></div>", html.EscapeString(form.Title), len(subs))
	fmt.Fprintf(&b, "<div class=\"rg-inline-form\"><a class=\"rg-btn\" href=\"%s\">Export CSV</a><a class=\"rg-btn\" href=\"%s/forms\">Back to Forms</a></div></div>\n", csvHref, escPrefix)

	b.WriteString("<div class=\"rg-toolbar\"><div class=\"rg-inline-form\">")
	for _, st := range []struct{ val, label string }{{"", "All"}, {"unread", "Unread"}, {"reviewed", "Reviewed"}, {"spam", "Spam"}} {
		cls := "rg-btn rg-btn-sm"
		if statusFilter == st.val {
			cls += " rg-btn-primary"
		}
		fmt.Fprintf(&b, "<a class=\"%s\" href=\"%s?status=%s\">%s</a>", cls, formBase, st.val, st.label)
	}
	b.WriteString("</div></div>\n")

	b.WriteString("<div class=\"rg-table-wrap\"><table class=\"rg-table\"><thead><tr><th scope=\"col\">Time (UTC)</th><th scope=\"col\">Status</th>")
	for _, f := range form.Fields {
		fmt.Fprintf(&b, "<th scope=\"col\">%s</th>", html.EscapeString(fieldLabel(f)))
	}
	b.WriteString("<th scope=\"col\">Moderate</th></tr></thead><tbody>\n")
	if len(subs) == 0 {
		fmt.Fprintf(&b, "<tr><td colspan=\"%d\" class=\"rg-help\">No submissions match this filter.</td></tr>\n", len(form.Fields)+3)
	}
	for _, sub := range subs {
		tone := "info"
		if sub.Status == "reviewed" {
			tone = "success"
		} else if sub.Status == "spam" {
			tone = "danger"
		}
		fmt.Fprintf(&b, "<tr><td>%s</td><td><span class=\"rg-badge rg-badge-%s\">%s</span></td>",
			html.EscapeString(sub.CreatedAt.UTC().Format("2006-01-02 15:04:05")), tone, html.EscapeString(sub.Status))
		for _, f := range form.Fields {
			b.WriteString("<td>" + formatRecordCell(f, sub.Data[f.Name]) + "</td>")
		}
		fmt.Fprintf(&b, "<td class=\"rg-inline-form\"><form method=\"post\" action=\"%s/forms/submissions/%s/status\"><input type=\"hidden\" name=\"_csrf\" value=\"%s\"><input type=\"hidden\" name=\"status\" value=\"reviewed\"><button class=\"rg-btn rg-btn-sm\" type=\"submit\">Mark Reviewed</button></form></td></tr>\n",
			escPrefix, html.EscapeString(url.PathEscape(sub.ID)), html.EscapeString(csrfToken))
	}
	b.WriteString("</tbody></table></div>\n")
	return b.String()
}

func renderWebhooksBody(prefix string, hooks []WebhookEndpoint, csrfToken string) string {
	var b strings.Builder
	escPrefix := html.EscapeString(prefix)
	b.WriteString("<div class=\"rg-page-header\"><div><h1 class=\"rg-page-title\">Signed Outbound Webhooks</h1><p class=\"rg-subtitle\">HMAC-SHA256 signed event notifications (`X-RawGo-Webhook-Signature`) with SSRF loopback/private-IP protection.</p></div></div>\n")

	fmt.Fprintf(&b, "<section class=\"rg-card\"><h2 class=\"rg-card-title\">Register Webhook Endpoint</h2><form method=\"post\" action=\"%s/webhooks\">\n", escPrefix)
	fmt.Fprintf(&b, "  <input type=\"hidden\" name=\"_csrf\" value=\"%s\">\n", html.EscapeString(csrfToken))
	b.WriteString("  <div class=\"rg-grid-2col\"><div>")
	b.WriteString("    <div class=\"rg-field\"><label class=\"rg-label\" for=\"wh-name\">Endpoint Name *</label><input id=\"wh-name\" class=\"rg-input\" type=\"text\" name=\"name\" placeholder=\"CDN Cache Purge\" required></div>")
	b.WriteString("    <div class=\"rg-field\"><label class=\"rg-label\" for=\"wh-url\">Target HTTPS URL *</label><input id=\"wh-url\" class=\"rg-input\" type=\"url\" name=\"target_url\" placeholder=\"https://hooks.example.org/rawgo\" required></div>")
	b.WriteString("  </div><div>")
	b.WriteString("    <div class=\"rg-field\"><label class=\"rg-label\" for=\"wh-ev\">Subscribed Events (comma-separated)</label><input id=\"wh-ev\" class=\"rg-input\" type=\"text\" name=\"events\" value=\"cms.published,form.submitted,resource.*\"></div>")
	b.WriteString("    <div class=\"rg-field\"><label class=\"rg-label\" for=\"wh-sec\">HMAC Secret (auto-generated if blank)</label><input id=\"wh-sec\" class=\"rg-input\" type=\"text\" name=\"secret\"></div>")
	b.WriteString("  </div></div>\n")
	b.WriteString("  <button class=\"rg-btn rg-btn-primary\" type=\"submit\">Register Webhook</button>\n</form></section>\n")

	for _, wh := range hooks {
		b.WriteString("<section class=\"rg-card\"><div class=\"rg-toolbar\">")
		fmt.Fprintf(&b, "<div><strong>%s</strong> · <code>%s</code><p class=\"rg-help\">Events: <code>%s</code></p></div>",
			html.EscapeString(wh.Name), html.EscapeString(wh.TargetURL), html.EscapeString(strings.Join(wh.Events, ", ")))
		fmt.Fprintf(&b, "<div class=\"rg-inline-form\"><form method=\"post\" action=\"%s/webhooks/%s/ping\"><input type=\"hidden\" name=\"_csrf\" value=\"%s\"><button class=\"rg-btn rg-btn-sm\" type=\"submit\">Send Test Ping</button></form><form method=\"post\" action=\"%s/webhooks/%s/delete\" data-rg-confirm=\"Delete webhook %s?\"><input type=\"hidden\" name=\"_csrf\" value=\"%s\"><button class=\"rg-btn rg-btn-sm rg-btn-danger\" type=\"submit\">Delete</button></form></div></div>\n",
			escPrefix, html.EscapeString(url.PathEscape(wh.ID)), html.EscapeString(csrfToken),
			escPrefix, html.EscapeString(url.PathEscape(wh.ID)), html.EscapeString(wh.Name), html.EscapeString(csrfToken))
		if len(wh.RecentDeliveries) > 0 {
			b.WriteString("<div class=\"rg-table-wrap\"><table class=\"rg-table\"><thead><tr><th scope=\"col\">Time</th><th scope=\"col\">Event</th><th scope=\"col\">HTTP Status</th><th scope=\"col\">Latency</th><th scope=\"col\">Result</th></tr></thead><tbody>")
			for _, d := range wh.RecentDeliveries {
				resBadge := "<span class=\"rg-badge rg-badge-success\">Delivered</span>"
				if !d.Success {
					resBadge = fmt.Sprintf("<span class=\"rg-badge rg-badge-danger\">Failed (%s)</span>", html.EscapeString(d.Error))
				}
				fmt.Fprintf(&b, "<tr><td>%s</td><td><code>%s</code></td><td>%d</td><td>%d ms</td><td>%s</td></tr>",
					html.EscapeString(d.Timestamp.UTC().Format("15:04:05")), html.EscapeString(d.Event), d.StatusCode, d.DurationMs, resBadge)
			}
			b.WriteString("</tbody></table></div>")
		}
		b.WriteString("</section>\n")
	}
	return b.String()
}

func renderDeliveryConsoleBody(prefix, tenantID, mintedTok, csrfToken string) string {
	var b strings.Builder
	escPrefix := html.EscapeString(prefix)
	qSuffix := ""
	if tenantID != "" {
		qSuffix = "?tenant_id=" + html.EscapeString(url.QueryEscape(tenantID))
	}

	b.WriteString("<div class=\"rg-page-header\"><div><h1 class=\"rg-page-title\">Headless Delivery, Syndication Feeds &amp; Static Site Exporter</h1><p class=\"rg-subtitle\">Read-only ETag-cached Content Delivery API, RSS 2.0 / Atom 1.0 / JSON Feed 1.1 / XML Sitemap, and 1-click `.tar.gz` static site export.</p></div>")
	fmt.Fprintf(&b, "<div class=\"rg-inline-form\"><a class=\"rg-btn rg-btn-primary\" href=\"%s/api/export/static.tar.gz\">Download Static Site (.tar.gz)</a></div></div>\n", escPrefix)

	if mintedTok != "" {
		fmt.Fprintf(&b, "<div class=\"rg-alert rg-alert-success\" role=\"status\"><strong>Minted Scoped Delivery Token:</strong> <code>%s</code><br><small>Pass via <code>Authorization: Bearer ...</code> to <code>%s/delivery/content</code></small></div>\n",
			html.EscapeString(mintedTok), escPrefix)
	}

	b.WriteString("<div class=\"rg-grid-2col\">\n")
	fmt.Fprintf(&b, "<section class=\"rg-card\"><h2 class=\"rg-card-title\">Mint Read-Only Delivery Token</h2><form method=\"post\" action=\"%s/delivery-console\">\n", escPrefix)
	fmt.Fprintf(&b, "  <input type=\"hidden\" name=\"_csrf\" value=\"%s\">\n", html.EscapeString(csrfToken))
	b.WriteString("  <div class=\"rg-field\"><label class=\"rg-label\" for=\"dlv-name\">Client / App Name *</label><input id=\"dlv-name\" class=\"rg-input\" type=\"text\" name=\"name\" placeholder=\"Mobile App / Edge Worker\" required></div>\n")
	b.WriteString("  <div class=\"rg-field\"><label class=\"rg-label\" for=\"dlv-types\">Allowed Content Types (comma-separated, blank = all published)</label><input id=\"dlv-types\" class=\"rg-input\" type=\"text\" name=\"allowed_types\" placeholder=\"post,page,changelog\"></div>\n")
	b.WriteString("  <button class=\"rg-btn rg-btn-primary\" type=\"submit\">Generate 30-Day Token</button>\n</form></section>\n")

	b.WriteString("<section class=\"rg-card\"><h2 class=\"rg-card-title\">Live Syndication &amp; SEO Endpoints</h2><ul class=\"rg-nav-list\">")
	fmt.Fprintf(&b, "<li><a class=\"rg-btn rg-btn-sm\" href=\"%s/feeds/rss.xml%s\" target=\"_blank\" rel=\"noopener\">RSS 2.0 XML Feed</a></li>", escPrefix, qSuffix)
	fmt.Fprintf(&b, "<li><a class=\"rg-btn rg-btn-sm\" href=\"%s/feeds/atom.xml%s\" target=\"_blank\" rel=\"noopener\">Atom 1.0 XML Feed</a></li>", escPrefix, qSuffix)
	fmt.Fprintf(&b, "<li><a class=\"rg-btn rg-btn-sm\" href=\"%s/feeds/feed.json%s\" target=\"_blank\" rel=\"noopener\">JSON Feed 1.1</a></li>", escPrefix, qSuffix)
	fmt.Fprintf(&b, "<li><a class=\"rg-btn rg-btn-sm\" href=\"%s/feeds/sitemap.xml%s\" target=\"_blank\" rel=\"noopener\">XML Sitemap 0.9</a></li>", escPrefix, qSuffix)
	b.WriteString("</ul></section>\n</div>\n")
	return b.String()
}

func renderAnalyticsBody(prefix string, rep AnalyticsReport) string {
	var b strings.Builder
	b.WriteString("<div class=\"rg-page-header\"><div><h1 class=\"rg-page-title\">Privacy-First Content Analytics</h1><p class=\"rg-subtitle\">Zero-cookie, zero-PII daily truncated SHA-256 engagement &amp; read-completion telemetry.</p></div></div>\n")

	b.WriteString("<section class=\"rg-grid-kpi\" aria-label=\"Analytics KPIs\">\n")
	fmt.Fprintf(&b, "<article class=\"rg-card\"><h2 class=\"rg-card-title\">Total Pageviews</h2><div class=\"rg-kpi-value\">%d</div><div>%s</div></article>\n",
		rep.TotalViews, renderSparklineSVG("7-Day Pageviews", rep.DailySeries))
	fmt.Fprintf(&b, "<article class=\"rg-card\"><h2 class=\"rg-card-title\">Unique Daily Visitors</h2><div class=\"rg-kpi-value\">%d</div><p class=\"rg-help\">Ephemeral daily SHA-256 hash (zero cookies)</p></article>\n",
		rep.TotalUniqueVisitors)
	fmt.Fprintf(&b, "<article class=\"rg-card\"><h2 class=\"rg-card-title\">Read Completions</h2><div class=\"rg-kpi-value\">%d</div><span class=\"rg-badge rg-badge-success\">%.1f%% completion rate</span></article>\n",
		rep.TotalReadCompletions, rep.CompletionRatePct)
	b.WriteString("</section>\n")

	b.WriteString("<section class=\"rg-card\"><h2 class=\"rg-card-title\">Top Content &amp; Paths</h2>")
	b.WriteString("<div class=\"rg-table-wrap\"><table class=\"rg-table\"><thead><tr><th scope=\"col\">Path</th><th scope=\"col\">Title</th><th scope=\"col\">Views</th><th scope=\"col\">Unique</th><th scope=\"col\">Completions</th><th scope=\"col\">Avg Read Time</th></tr></thead><tbody>\n")
	if len(rep.TopPages) == 0 {
		b.WriteString("<tr><td colspan=\"6\" class=\"rg-help\">No beacon events recorded yet.</td></tr>\n")
	}
	for _, pg := range rep.TopPages {
		avgSec := int64(0)
		if pg.Views > 0 {
			avgSec = pg.TotalReadSeconds / pg.Views
		}
		fmt.Fprintf(&b, "<tr><td><code>%s</code></td><td>%s</td><td>%d</td><td>%d</td><td>%d</td><td>%ds</td></tr>\n",
			html.EscapeString(pg.Path), html.EscapeString(pg.Title), pg.Views, pg.UniqueVisitors, pg.ReadCompletions, avgSec)
	}
	b.WriteString("</tbody></table></div></section>\n")
	return b.String()
}
