package admin

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

func (p *Panel) buildV5LayoutContext(r *http.Request, pr *Principal, activeNav, pageTitle, csrfToken, flash, flashErr string) uiLayoutContext {
	ctx := r.Context()
	tid := effectiveTenantID(pr, true)

	var visibleRes []ResourceSpec
	for _, sp := range p.Resources() {
		if p.checkAuthz(ctx, pr, "viewAny", sp.Slug, sp.RequiredPermission, nil) == nil {
			visibleRes = append(visibleRes, sp)
		}
	}

	pendingComments := 0
	if !p.cfg.DisableCMS && p.cms != nil {
		p.cms.mu.RLock()
		for _, cmt := range p.cms.Comments {
			if (tid == "" || cmt.TenantID == "" || cmt.TenantID == tid) && cmt.Status == "pending" {
				pendingComments++
			}
		}
		p.cms.mu.RUnlock()
	}

	curURL := r.URL.Path
	if r.URL.RawQuery != "" {
		curURL += "?" + r.URL.RawQuery
	}

	undoURL := strings.TrimSpace(r.URL.Query().Get("undo"))
	if undoURL != "" && (!strings.HasPrefix(undoURL, p.prefix+"/") || strings.HasPrefix(undoURL, "//")) {
		undoURL = ""
	}

	lctx := uiLayoutContext{
		BrandTitle:      p.cfg.BrandTitle,
		Prefix:          p.prefix,
		SiteURL:         p.cfg.SiteURL,
		CurrentURL:      curURL,
		ActiveNav:       activeNav,
		PageTitle:       pageTitle,
		Principal:       pr,
		CSRFToken:       csrfToken,
		FlashMsg:        flash,
		FlashError:      flashErr,
		UndoActionURL:   undoURL,
		UndoLabel:       r.URL.Query().Get("undo_label"),
		EnableCMS:       !p.cfg.DisableCMS,
		PendingComments: pendingComments,
		Resources:       visibleRes,
		ContentDefs:     p.ContentTypes(),
		Taxonomies:      p.Taxonomies(),
		OptionsPages:    p.OptionsPages(tid),
		UserPrefs:       p.GetScreenPreferences(pr),
		CanEditPosts:    p.PrincipalHasCapability(pr, "edit_posts"),
		CanEditPages:    p.PrincipalHasCapability(pr, "edit_pages"),
		CanUploadFiles:  p.PrincipalHasCapability(pr, "upload_files"),
		CanManageCats:   p.PrincipalHasCapability(pr, "manage_categories"),
		CanModerateCmts: p.PrincipalHasCapability(pr, "moderate_comments"),
		CanThemeOpts:    p.PrincipalHasCapability(pr, "edit_theme_options"),
		CanListUsers:    p.PrincipalHasCapability(pr, "list_users"),
		CanCreateUsers:  p.PrincipalHasCapability(pr, "create_users"),
		CanManageOpts:   p.PrincipalHasCapability(pr, "manage_options"),
		CanTools:        p.PrincipalHasCapability(pr, "view_site_health") || p.PrincipalHasCapability(pr, "export") || p.PrincipalHasCapability(pr, "import"),
		CanPlugins:      p.PrincipalHasCapability(pr, "activate_plugins") || p.PrincipalHasCapability(pr, "manage_options"),
		SessionEpoch:    principalSessionEpoch(p, pr),
	}
	_, plgCounts := p.ListPlugins(tid, "all", "")
	lctx.PluginUpdatesCount = plgCounts.UpdatesAvailable
	lctx.TotalUpdatesCount = p.GetUpdateCoreSummary(tid).TotalUpdates
	lctx.PluginMenus = p.activePluginMenuEntries(tid)
	lctx.PluginAdminNotices = p.activePluginAdminNotices(tid)
	lctx.EnvSlug, lctx.EnvName, lctx.EnvStaging = p.v10LayoutEnv(r, pr)
	lctx.EdgeCacheLabel = p.v10EdgeBadge()
	adminSnap := p.ResolveAdminBackofficeSnapshot(tid)
	lctx.WhiteLabel = adminSnap.WhiteLabel
	lctx.AdminThemeVersion = adminSnap.VersionHash
	lctx.BrandEmblemHTML = p.RenderBrandEmblemHTML(tid, 20)
	lctx.MySitesToolbarHTML = p.renderMySitesToolbarMenuHTML(p.prefix, pr)
	lctx.MaintenanceBarHTML = p.renderAdminBarMaintenanceItemHTML(r, p.prefix, tid)
	if adminSnap.WhiteLabel.BrandTitle != "" {
		lctx.BrandTitle = adminSnap.WhiteLabel.BrandTitle
	}
	if activeNav != "dashboard" {
		lctx.Breadcrumbs = []uiBreadcrumb{
			{Label: "Dashboard", URL: p.prefix},
			{Label: pageTitle},
		}
	}
	return lctx
}

func writeHTMLOrForbidden(w http.ResponseWriter, r *http.Request, p *Panel, pr *Principal, csrfToken string, err error) {
	if errors.Is(err, ErrUnauthenticated) {
		if strings.TrimSpace(p.cfg.LoginURL) != "" {
			http.Redirect(w, r, p.cfg.LoginURL, http.StatusSeeOther)
			return
		}
		writeJSONError(w, http.StatusUnauthorized, "UNAUTHENTICATED", err.Error(), nil)
		return
	}
	if errors.Is(err, ErrForbidden) {
		lctx := p.buildV5LayoutContext(r, pr, "", "Permission Denied", csrfToken, "", err.Error())
		writeHTML(w, http.StatusForbidden, renderShellHTML(lctx,
			`<div class="postbox"><div class="inside"><h1 class="wp-heading-inline">403 &#8212; Permission Denied</h1><p class="description">Your current role does not grant permission to perform this administrative operation.</p></div></div>`))
		return
	}
	if errors.Is(err, ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	writeDomainError(w, err)
}

func (p *Panel) serveAuthenticatedPreview(w http.ResponseWriter, r *http.Request) {
	pr, authErr := p.resolvePrincipal(r)
	if authErr != nil || (pr == nil && !p.cfg.AllowUnauthenticated) {
		if !wantsJSON(r) && strings.TrimSpace(p.cfg.LoginURL) != "" {
			http.Redirect(w, r, p.cfg.LoginURL, http.StatusSeeOther)
			return
		}
		writeJSONError(w, http.StatusUnauthorized, "UNAUTHENTICATED", ErrUnauthenticated.Error(), nil)
		return
	}
	if pr == nil && p.cfg.AllowUnauthenticated {
		pr = &Principal{ID: "local-dev", Name: "Local Operator", IsSuperAdmin: true}
	}

	cType := Slugify(r.URL.Query().Get("type"))
	if cType == "" {
		cType = "post"
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	p.mu.RLock()
	ct, ok := p.contentTypes[cType]
	custom := make(map[string]CustomBlockSpec, len(p.customBlocks))
	for k, v := range p.customBlocks {
		custom[k] = v
	}
	p.mu.RUnlock()
	if !ok || id == "" {
		http.NotFound(w, r)
		return
	}

	tid := effectiveTenantID(pr, true)
	item, revs, err := p.GetContent(tid, ct.Slug, id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := p.checkContentAuthz(r.Context(), pr, "cms.preview", ct, &item, "", ""); err != nil {
		writeJSONError(w, http.StatusForbidden, "FORBIDDEN", err.Error(), nil)
		return
	}

	rev := item.CurrentRevision
	if r.URL.Query().Get("autosave") == "1" {
		if as, hasAS := p.GetAutosave(tid, ct.Slug, item.ID, pr.ID); hasAS {
			if as.Title != "" {
				item.Title = as.Title
			}
			item.Excerpt = as.Excerpt
			rendered, _ := RenderBlocksHTMLWithCustom(r.Context(), as.Blocks, custom)
			item.RenderedHTML = rendered
		}
	} else if revParam, _ := strconv.Atoi(r.URL.Query().Get("rev")); revParam > 0 && revParam != item.CurrentRevision {
		for _, rv := range revs {
			if rv.Revision == revParam {
				item.Title = rv.Title
				item.Excerpt = rv.Excerpt
				item.Status = rv.Status
				rendered, _ := RenderBlocksHTMLWithCustom(r.Context(), rv.Blocks, custom)
				item.RenderedHTML = rendered
				rev = rv.Revision
				break
			}
		}
	}

	th := p.ActiveThemeForTenant(tid)
	if thParam := Slugify(r.URL.Query().Get("theme")); thParam != "" {
		for _, cand := range p.ListInstalledThemes(tid) {
			if cand.ID == thParam {
				th = cand
				break
			}
		}
	}

	allThemes := p.Themes()
	switcher := make(map[string]string, len(allThemes))
	for _, cand := range allThemes {
		switcher[cand.ID] = fmt.Sprintf("%s/preview?type=%s&id=%s&rev=%d&theme=%s",
			p.prefix, url.QueryEscape(ct.Slug), url.QueryEscape(item.ID), rev, url.QueryEscape(cand.ID))
	}
	writeHTML(w, http.StatusOK, renderSignedPreviewHTML(p.prefix, th, item, rev, allThemes, switcher))
}

func (p *Panel) serveDashboardV5HTML(w http.ResponseWriter, r *http.Request, pr *Principal, csrfToken, flash, flashErr string) {
	ctx := r.Context()
	tid := effectiveTenantID(pr, true)
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	var hits []SearchHit
	if q != "" {
		hits, _ = p.SearchGlobal(ctx, pr, q)
	}
	widgets := p.resolveVisibleWidgets(ctx, pr)
	audits, _ := p.audit.List(ctx, tid, 10, "")

	var d dashboardV5Data
	d.SiteTitle, _ = p.resolveSiteIdentity(tid)
	d.Timezone = p.GetGeneralSettings(tid).Timezone
	d.ActiveTheme = p.ActiveThemeForTenant(tid)
	d.CanEditPosts = p.PrincipalHasCapability(pr, "edit_posts")
	d.CanModerateCmts = p.PrincipalHasCapability(pr, "moderate_comments")
	d.CanManageOptions = p.PrincipalHasCapability(pr, "manage_options")
	if !p.cfg.DisableCMS {
		d.DiscourageSearchEngines = p.GetReadingSettings(tid).DiscourageSearchEngines
	}
	fullPrefs := p.GetScreenPreferences(pr)
	viewPref := fullPrefs.Screens["dashboard"]
	d.HiddenWidgets = viewPref.HiddenWidgets
	d.WelcomeDismissed = fullPrefs.WelcomePanelDismissed || slices.Contains(viewPref.HiddenWidgets, "welcome_panel")

	if !p.cfg.DisableCMS {
		postRes := p.QueryContent(pr, ContentListQuery{TenantID: tid, ContentType: "post", PerPage: 5})
		pageRes := p.QueryContent(pr, ContentListQuery{TenantID: tid, ContentType: "page", PerPage: 1})
		cmtRes := p.QueryComments(pr, CommentQuery{TenantID: tid, PerPage: 5})
		d.PostCounts = postRes.Counts
		d.PageCounts = pageRes.Counts
		d.CommentCounts = cmtRes.Counts
		d.RecentComments = cmtRes.Items

		if mediaItems, err := p.media.List(ctx, tid, ""); err == nil {
			d.MediaCount = len(mediaItems)
		}
		p.cms.mu.RLock()
		for _, u := range p.cms.Users {
			if tid == "" || u.TenantID == "" || u.TenantID == tid {
				d.UserCount++
			}
		}
		p.cms.mu.RUnlock()

		if pr != nil && pr.ID != "" {
			myDrafts := p.QueryContent(pr, ContentListQuery{
				TenantID:    tid,
				ContentType: "post",
				Status:      "draft",
				AuthorID:    pr.ID,
				PerPage:     5,
			})
			d.MyRecentDrafts = myDrafts.Items
		}
		sched := p.QueryContent(pr, ContentListQuery{TenantID: tid, ContentType: "", Status: "scheduled", PerPage: 5})
		d.ScheduledSoon = sched.Items
		pub := p.QueryContent(pr, ContentListQuery{TenantID: tid, ContentType: "", Status: "published", PerPage: 5})
		d.RecentPublished = pub.Items
	}
	if p.PrincipalHasCapability(pr, "view_site_health") {
		if hr, err := p.RunSiteHealthReport(ctx, pr); err == nil {
			d.SiteHealth = &hr
		}
	}

	lctx := p.buildV5LayoutContext(r, pr, "dashboard", "Dashboard", csrfToken, flash, flashErr)
	lctx.ScreenKey = "dashboard"
	lctx.ScreenWidgets = []FieldOption{
		{Value: "welcome_panel", Label: "Welcome"},
		{Value: "site_health", Label: "Site Health Status"},
		{Value: "at_a_glance", Label: "At a Glance"},
		{Value: "activity", Label: "Activity & Comments"},
		{Value: "quick_draft", Label: "Quick Draft"},
		{Value: "events_news", Label: "RawGo Events and News"},
		{Value: "kpi_cards", Label: "KPI & Sparkline Cards"},
		{Value: "recent_audit", Label: "Recent Audited Activity"},
	}
	lctx.HelpTabs = []uiHelpTab{
		{
			ID:       "dash-overview",
			Title:    "Control Plane Dashboard Overview",
			BodyHTML: "<p class=\"rg-help\">Welcome to the RawGo Control Plane Dashboard. Use <strong>At a Glance</strong> to jump into content and moderation queues, <strong>Quick Draft</strong> to capture ideas immediately, and <strong>Screen Options</strong> to customize visible dashboard panels.</p>",
		},
	}

	writeHTML(w, http.StatusOK, renderShellHTML(lctx, renderDashboardV5Body(p.prefix, widgets, hits, audits, q, csrfToken, d)))
}

func (p *Panel) serveCMSHTMLV5(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken, flash, flashErr string) {
	ctx := r.Context()
	cType := Slugify(segs[0])
	p.mu.RLock()
	ct, ok := p.contentTypes[cType]
	p.mu.RUnlock()
	if !ok {
		http.NotFound(w, r)
		return
	}
	tid := effectiveTenantID(pr, true)
	cmsBase := p.prefix + "/cms/" + ct.Slug
	sing := singularName(ct.SingularTitle, ct.Title)

	reqListCap := "edit_posts"
	canPublish := p.PrincipalHasCapability(pr, "publish_posts")
	canEditOthers := p.PrincipalHasCapability(pr, "edit_others_posts")
	canDeleteOthers := p.PrincipalHasCapability(pr, "delete_others_posts")
	if ct.Slug == "page" {
		reqListCap = "edit_pages"
		canPublish = p.PrincipalHasCapability(pr, "publish_pages")
		canEditOthers = p.PrincipalHasCapability(pr, "edit_others_pages")
		canDeleteOthers = p.PrincipalHasCapability(pr, "delete_others_pages")
	}

	listAuthorsForUI := func() []UserAccount {
		var out []UserAccount
		p.cms.mu.RLock()
		for _, u := range p.cms.Users {
			if tid == "" || u.TenantID == "" || u.TenantID == tid {
				out = append(out, u.PublicView())
			}
		}
		p.cms.mu.RUnlock()
		sort.Slice(out, func(i, j int) bool { return out[i].Username < out[j].Username })
		return out
	}

	autosaveIntervalSec := 30
	if wr := p.getSettingsValues(tid)["writing"]; wr != nil {
		if v, err := strconv.Atoi(fmt.Sprint(wr["autosave_interval_seconds"])); err == nil && v >= 5 {
			autosaveIntervalSec = v
		}
	}

	classicParam := r.URL.Query().Get("classic")
	editorParam := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("editor")))
	isClassic := classicParam == "1" || editorParam == "classic" || (classicParam == "" && editorParam == "" && p.GetScreenPreferences(pr).DisableVisualEditor)
	isFullscreen := !isClassic && r.URL.Query().Get("fullscreen") != "0"

	buildEditorExtras := func(item ContentItem, isCreate bool, revs []ContentRevision, conflict *EditConflictError, verr *ValidationError) cmsEditorV5Extras {
		pageTpl := ""
		if item.Fields != nil {
			pageTpl = strOrEmpty(item.Fields["layout_template"])
		}
		effSt := string(item.Status)
		if effSt == "" {
			effSt = string(StatusDraft)
		}
		mctx := FieldGroupMatchContext{
			TenantID:     tid,
			PostType:     ct.Slug,
			PostStatus:   effSt,
			PageTemplate: pageTpl,
			TermIDs:      item.TermIDs,
			Principal:    pr,
		}
		formID := "rg-cms-editor-form"
		if isClassic {
			formID = ""
		}
		screenKey := "cms:" + ct.Slug
		viewPref := p.GetScreenViewPref(pr, screenKey)
		hiddenMB := make(map[string]bool, len(viewPref.HiddenMetaBoxes))
		for _, h := range viewPref.HiddenMetaBoxes {
			hiddenMB[Slugify(h)] = true
		}
		permBase, permSlug := p.ResolveContentPublicPermalinkSample(tid, ct, item)
		var tplOpts []FieldOption
		if ct.Hierarchical || ct.Slug == "page" {
			tplOpts = append(tplOpts, FieldOption{Value: "", Label: "Default template"})
			for _, bt := range p.ListThemeTemplates(tid, "") {
				if bt.Slug != "" && bt.Slug != "index" && bt.Slug != "home" && bt.Slug != "archive" && bt.Slug != "404" && bt.Slug != "search" {
					tplOpts = append(tplOpts, FieldOption{Value: bt.Slug, Label: firstNonEmpty(bt.Title, bt.Slug)})
				}
			}
		}
		objTarget := ObjectMetaTarget{Kind: "content", Subtype: ct.Slug, ObjectID: item.ID, TenantID: tid}
		ext := cmsEditorV5Extras{
			CustomBlockTypes:          p.CustomBlockTypes(),
			Patterns:                  p.BlockPatterns(""),
			Locales:                   p.Locales(),
			DefaultLocale:             p.DefaultLocaleCode(),
			Conflict:                  conflict,
			Authors:                   listAuthorsForUI(),
			CanPublish:                canPublish,
			CanEditOthers:             canEditOthers,
			AutosaveSec:               autosaveIntervalSec,
			SiteBaseURL:               p.cfg.SiteURL,
			ClassicMode:               isClassic,
			FullscreenMode:            isFullscreen,
			Taxonomies:                p.TaxonomiesForContentType(ct.Slug),
			FieldGroups:               p.MatchFieldGroups(mctx),
			AllContent:                p.ListContent(tid, "", "", ""),
			Principal:                 pr,
			HideOnScreen:              p.EffectiveHideOnScreen(screenKey, mctx),
			HiddenMetaBoxes:           hiddenMB,
			ReservedFieldKeys:         p.AllModeledContentFieldNames(tid, ct),
			TemplateOptions:           tplOpts,
			PermalinkBase:             permBase,
			PermalinkSlug:             permSlug,
			AfterTitleMetaBoxesHTML:   p.renderUniversalObjectMetaBoxesHTML(ctx, pr, screenKey, objTarget, item.Fields, verr, formID, string(MetaBoxAfterTitle)),
			NormalMetaBoxesHTML:       p.renderUniversalObjectMetaBoxesHTML(ctx, pr, screenKey, objTarget, item.Fields, verr, formID, string(MetaBoxNormal)),
			AdvancedMetaBoxesHTML:     p.renderUniversalObjectMetaBoxesHTML(ctx, pr, screenKey, objTarget, item.Fields, verr, formID, string(MetaBoxAdvanced)),
			SideMetaBoxesHTML:         p.renderUniversalObjectMetaBoxesHTML(ctx, pr, screenKey, objTarget, item.Fields, verr, formID, string(MetaBoxSide)),
			InspectorTabMetaBoxesHTML: p.renderUniversalObjectMetaBoxesHTML(ctx, pr, screenKey, objTarget, item.Fields, verr, formID, string(MetaBoxInspectorTab)),
			ModalDrawerMetaBoxesHTML:  p.renderUniversalObjectMetaBoxesHTML(ctx, pr, screenKey, objTarget, item.Fields, verr, formID, string(MetaBoxModalDrawer)),
		}
		if ct.Hierarchical {
			ext.ParentOptions = p.ListContent(tid, ct.Slug, "", "")
		}
		if pr != nil && pr.ID != "" {
			if as, hasNewer := p.HasNewerAutosave(tid, ct.Slug, item.ID, pr.ID); hasNewer {
				ext.Autosave = &as
			}
		}
		if !isCreate && item.ID != "" {
			ext.DirectPreviewURL = fmt.Sprintf("%s/preview?type=%s&id=%s", p.prefix, url.QueryEscape(ct.Slug), url.QueryEscape(item.ID))
			previewLinks := make(map[string]string)
			for _, th := range p.Themes() {
				if tok, tErr := p.IssuePreviewToken(pr, ct.Slug, item.ID, th.ID, item.CurrentRevision, 2*time.Hour); tErr == nil {
					previewLinks[th.Title] = p.prefix + "/preview?token=" + url.QueryEscape(tok)
				}
			}
			ext.PreviewLinks = previewLinks
			if fromStr := strings.TrimSpace(r.URL.Query().Get("diff_from")); fromStr != "" {
				fromNum, _ := strconv.Atoi(fromStr)
				toNum, _ := strconv.Atoi(r.URL.Query().Get("diff_to"))
				if toNum == 0 {
					toNum = item.CurrentRevision
				}
				var ra, rb *ContentRevision
				for i := range revs {
					if revs[i].Revision == fromNum {
						ra = &revs[i]
					}
					if revs[i].Revision == toNum {
						rb = &revs[i]
					}
				}
				if ra != nil && rb != nil {
					d := CompareRevisions(*ra, *rb)
					ext.ActiveDiff = &d
				}
			}
		}
		return ext
	}

	// /admin/cms/{type}
	if len(segs) == 1 {
		if r.Method == http.MethodGet {
			if err := p.checkCapability(ctx, pr, "cms.list", "cms:"+ct.Slug, reqListCap); err != nil {
				writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
				return
			}
			screenKey := "cms:" + ct.Slug
			sv := p.GetScreenViewPref(pr, screenKey)
			defaultPerPage := 20
			if sv.PerPage > 0 {
				defaultPerPage = sv.PerPage
			}
			acfCols := p.ListTableACFFields(tid, ct.Slug, pr)
			acfQuick := p.QuickOrBulkEditableACFFields(tid, ct.Slug, pr, false)
			acfBulk := p.QuickOrBulkEditableACFFields(tid, ct.Slug, pr, true)
			attachedTxs := p.TaxonomiesForContentType(ct.Slug)
			fieldFilters := make(map[string]string)
			for k, vals := range r.URL.Query() {
				if strings.HasPrefix(k, "acf_") && len(vals) > 0 && strings.TrimSpace(vals[0]) != "" {
					fieldFilters[strings.TrimPrefix(k, "acf_")] = strings.TrimSpace(vals[0])
				}
			}
			q := ContentListQuery{
				TenantID:     tid,
				ContentType:  ct.Slug,
				Status:       r.URL.Query().Get("status"),
				AuthorID:     r.URL.Query().Get("author"),
				TermID:       r.URL.Query().Get("term"),
				Month:        r.URL.Query().Get("month"),
				FieldFilters: fieldFilters,
				Search:       r.URL.Query().Get("q"),
				SortField:    r.URL.Query().Get("sort"),
				SortDesc:     !strings.EqualFold(r.URL.Query().Get("dir"), "asc"),
				Page:         parsePageInt(r.URL.Query().Get("page"), 1),
				PerPage:      parsePageInt(r.URL.Query().Get("per_page"), defaultPerPage),
			}
			res := p.QueryContent(pr, q)
			terms := p.listTerms(tid, "")
			var authors []UserAccount
			if canEditOthers {
				authors = listAuthorsForUI()
			}
			lctx := p.buildV5LayoutContext(r, pr, "cms:"+ct.Slug, ct.Title, csrfToken, flash, flashErr)
			lctx.ScreenKey = screenKey
			lctx.ScreenColumns = []FieldOption{
				{Value: "author", Label: "Author"},
				{Value: "terms", Label: "Categories & Taxonomies"},
				{Value: "comments", Label: "Comments"},
				{Value: "date", Label: "Date & Revision"},
			}
			for _, af := range acfCols {
				lctx.ScreenColumns = append(lctx.ScreenColumns, FieldOption{Value: "acf:" + af.Name, Label: af.Label})
			}
			lctx.HelpTabs = []uiHelpTab{
				{
					ID:       "cms-list-help",
					Title:    "Managing " + ct.Title,
					BodyHTML: "<p class=\"rg-help\">Use status views (All, Mine, Published, Draft, Pending, Scheduled, Trash) to filter entries, <strong>Quick Edit</strong> for inline metadata updates without leaving the list, or select multiple rows and choose <strong>Edit</strong> under Bulk Actions for batch updates.</p>",
				},
			}
			contentTitles := make(map[string]string)
			for _, ci := range p.ListContent(tid, "", "", "") {
				contentTitles[ci.ID] = ci.Title
			}
			curUID := ""
			if pr != nil {
				curUID = pr.ID
			}
			var parentOpts, tplOpts []FieldOption
			if ct.Hierarchical {
				parentOpts = p.HierarchicalParentOptions(tid, ct.Slug)
				tplOpts = p.PageTemplateOptions(tid)
			}
			body := renderCMSListV5Body(p.prefix, ct, res, q, terms, authors, sv.HiddenColumns, p.PrincipalHasCapability(pr, reqListCap), canPublish, canDeleteOthers, csrfToken, cmsListV7Extras{
				Taxonomies:      attachedTxs,
				ACFColumns:      acfCols,
				ACFQuickEdit:    acfQuick,
				ACFBulkEdit:     acfBulk,
				ParentOptions:   parentOpts,
				TemplateOptions: tplOpts,
				ContentTitles:   contentTitles,
				ActiveLocks:     p.ActiveContentLocks(tid, ct.Slug),
				CurrentUserID:   curUID,
			})
			writeHTML(w, http.StatusOK, renderShellHTML(lctx, body))
			return
		}
		if r.Method == http.MethodPost {
			in, parseErr := p.extractCMSFormInputV7(r, pr, tid, ct)
			if parseErr != nil {
				ve := &ValidationError{}
				ve.Add("blocks", parseErr.Error())
				terms := p.listTerms(tid, "")
				media, _ := p.media.List(ctx, tid, "")
				lctx := p.buildV5LayoutContext(r, pr, "cms:"+ct.Slug, "Add New "+sing, csrfToken, "", parseErr.Error())
				lctx.IsBlockEditor = !isClassic
				lctx.EditorFullscreen = isFullscreen
				writeHTML(w, http.StatusUnprocessableEntity, renderShellHTML(lctx, renderCMSEditorV5Body(p.prefix, ct, ContentItem{Title: in.Title, Slug: in.Slug, Excerpt: in.Excerpt, Fields: in.Fields}, true, nil, terms, media, ve, csrfToken, buildEditorExtras(ContentItem{Fields: in.Fields}, true, nil, nil, ve))))
				return
			}
			saved, err := p.SaveContent(ctx, pr, ct.Slug, "", in)
			if err != nil {
				var verr *ValidationError
				if errors.As(err, &verr) {
					terms := p.listTerms(tid, "")
					media, _ := p.media.List(ctx, tid, "")
					lctx := p.buildV5LayoutContext(r, pr, "cms:"+ct.Slug, "Add New "+sing, csrfToken, "", "Please fix the highlighted validation errors.")
					lctx.IsBlockEditor = !isClassic
					lctx.EditorFullscreen = isFullscreen
					draftItem := ContentItem{Title: in.Title, Slug: in.Slug, Excerpt: in.Excerpt, Blocks: in.Blocks, Fields: in.Fields, TermIDs: in.TermIDs}
					writeHTML(w, http.StatusUnprocessableEntity, renderShellHTML(lctx, renderCMSEditorV5Body(p.prefix, ct, draftItem, true, nil, terms, media, verr, csrfToken, buildEditorExtras(draftItem, true, nil, nil, verr))))
					return
				}
				writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
				return
			}
			http.Redirect(w, r, fmt.Sprintf("%s/%s?flash=%s", cmsBase, url.PathEscape(saved.ID), url.QueryEscape(fmt.Sprintf("Saved %s (%s, v%d).", sing, saved.Status, saved.CurrentRevision))), http.StatusSeeOther)
			return
		}
	}

	// GET /admin/cms/{type}/new
	if len(segs) == 2 && segs[1] == "new" && r.Method == http.MethodGet {
		if err := p.checkCapability(ctx, pr, "cms.create", "cms:"+ct.Slug, reqListCap); err != nil {
			writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
			return
		}
		terms := p.listTerms(tid, "")
		media, _ := p.media.List(ctx, tid, "")
		seedItem := ContentItem{}
		if ct.Slug == "post" {
			seedItem.Fields = Record{"post_format": NormalizePostFormat(p.GetWritingSettings(tid).DefaultPostFormat)}
		}
		if ct.DefaultPatternSlug != "" {
			for _, pat := range p.BlockPatterns("") {
				if pat.Slug == ct.DefaultPatternSlug {
					seedItem.Blocks = slices.Clone(pat.Blocks)
					break
				}
			}
		}
		ext := buildEditorExtras(seedItem, true, nil, nil, nil)
		ext.ActiveLocale = ext.DefaultLocale
		lctx := p.buildV5LayoutContext(r, pr, "cms:"+ct.Slug, "Add New "+sing, csrfToken, flash, flashErr)
		lctx.ScreenKey = "cms:" + ct.Slug
		lctx.ScreenMetaBoxes = append(lctx.ScreenMetaBoxes, BuiltinEditorScreenMetaBoxes(ct, canEditOthers, true)...)
		for _, mb := range p.ResolveScreenMetaBoxes(ctx, pr, lctx.ScreenKey, FieldGroupMatchContext{TenantID: tid, PostType: ct.Slug, Principal: pr}, ObjectMetaTarget{Kind: "content", Subtype: ct.Slug, TenantID: tid}, nil) {
			lctx.ScreenMetaBoxes = append(lctx.ScreenMetaBoxes, FieldOption{Value: mb.ID, Label: mb.Title})
		}
		lctx.IsBlockEditor = !isClassic
		lctx.EditorFullscreen = isFullscreen
		lctx.Breadcrumbs = []uiBreadcrumb{
			{Label: "Dashboard", URL: p.prefix},
			{Label: ct.Title, URL: cmsBase},
			{Label: "Add New " + sing},
		}
		writeHTML(w, http.StatusOK, renderShellHTML(lctx, renderCMSEditorV5Body(p.prefix, ct, seedItem, true, nil, terms, media, nil, csrfToken, ext)))
		return
	}

	// POST /admin/cms/{type}/autosave/restore or discard (for unsaved draft)
	if len(segs) == 3 && segs[1] == "autosave" && r.Method == http.MethodPost {
		if segs[2] == "restore" {
			saved, err := p.RestoreAutosave(ctx, pr, ct.Slug, "")
			if err != nil {
				http.Redirect(w, r, cmsBase+"/new?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return
			}
			http.Redirect(w, r, fmt.Sprintf("%s/%s?flash=%s", cmsBase, url.PathEscape(saved.ID), url.QueryEscape("Restored unsaved autosave draft.")), http.StatusSeeOther)
			return
		}
		if segs[2] == "discard" {
			_ = p.DiscardAutosave(ctx, pr, ct.Slug, "")
			http.Redirect(w, r, cmsBase+"/new?flash="+url.QueryEscape("Dismissed autosave."), http.StatusSeeOther)
			return
		}
	}

	// POST /admin/cms/{type}/bulk
	if len(segs) == 2 && segs[1] == "bulk" && r.Method == http.MethodPost {
		_ = r.ParseForm()
		act := strings.TrimSpace(r.FormValue("action"))
		if act == "" {
			act = strings.TrimSpace(r.FormValue("action2"))
		}
		if act == "edit" {
			act = "bulk_edit"
		} else if act == "delete" {
			act = "delete_permanently"
		}
		bulkFields := make(map[string]any)
		for _, bf := range p.QuickOrBulkEditableACFFields(tid, ct.Slug, pr, true) {
			if rawV := strings.TrimSpace(r.FormValue("bulk_acf_" + bf.Name)); rawV != "" && rawV != "__no_change__" {
				bulkFields[bf.Name] = rawV
			}
		}
		var bulkParentPtr *string
		if _, hasP := r.Form["bulk_parent_id"]; hasP {
			pv := r.FormValue("bulk_parent_id")
			if pv != "__no_change__" {
				bulkParentPtr = &pv
			}
		}
		in := BulkEditInput{
			Action:        act,
			IDs:           r.Form["ids"],
			Status:        r.FormValue("bulk_status"),
			AuthorID:      r.FormValue("bulk_author_id"),
			CommentStatus: r.FormValue("bulk_comment_status"),
			Sticky:        r.FormValue("bulk_sticky"),
			ParentID:      bulkParentPtr,
			PageTemplate:  r.FormValue("bulk_page_template"),
			AddTermIDs:    r.Form["bulk_term_ids"],
			TagNames:      r.FormValue("bulk_tag_names"),
			Fields:        bulkFields,
		}
		confirmed := r.FormValue("confirm") == "true"
		n, err := p.BulkContentAction(ctx, pr, ct.Slug, in, confirmed)
		if err != nil {
			if errors.Is(err, ErrForbidden) {
				writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
				return
			}
			http.Redirect(w, r, cmsBase+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, fmt.Sprintf("%s?flash=%s", cmsBase, url.QueryEscape(fmt.Sprintf("Applied %s to %d item(s).", in.Action, n))), http.StatusSeeOther)
		return
	}

	// POST /admin/cms/{type}/empty-trash
	if len(segs) == 2 && segs[1] == "empty-trash" && r.Method == http.MethodPost {
		n, err := p.EmptyTrash(ctx, pr, ct.Slug)
		if err != nil {
			if errors.Is(err, ErrForbidden) {
				writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
				return
			}
			http.Redirect(w, r, cmsBase+"?status=trash&err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, fmt.Sprintf("%s?status=trash&flash=%s", cmsBase, url.QueryEscape(fmt.Sprintf("Permanently deleted %d trashed item(s).", n))), http.StatusSeeOther)
		return
	}

	id := segs[1]
	// GET / POST /admin/cms/{type}/{id}
	if len(segs) == 2 {
		if r.Method == http.MethodGet {
			item, revs, err := p.GetContent(tid, ct.Slug, id)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			if err := p.checkContentAuthz(ctx, pr, "cms.read", ct, &item, "", ""); err != nil {
				writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
				return
			}
			terms := p.listTerms(tid, "")
			media, _ := p.media.List(ctx, tid, "")
			ext := buildEditorExtras(item, false, revs, nil, nil)
			if lk, acquired := p.AcquireContentLock(tid, ct.Slug, id, pr, r.URL.Query().Get("take_over") == "1"); lk.ContentID != "" {
				lkCopy := lk
				ext.ActiveLock = &lkCopy
				ext.LockHeldByOther = !acquired
			}
			activeLoc := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("locale")))
			if activeLoc == "" {
				activeLoc = ext.DefaultLocale
			}
			ext.ActiveLocale = activeLoc
			displayItem := item
			if activeLoc != ext.DefaultLocale {
				displayItem = p.ResolveContentLocalized(item, activeLoc)
			}

			lctx := p.buildV5LayoutContext(r, pr, "cms:"+ct.Slug, displayItem.Title, csrfToken, flash, flashErr)
			lctx.ScreenKey = "cms:" + ct.Slug
			lctx.ScreenMetaBoxes = append(lctx.ScreenMetaBoxes, BuiltinEditorScreenMetaBoxes(ct, canEditOthers, false)...)
			for _, mb := range p.ResolveScreenMetaBoxes(ctx, pr, lctx.ScreenKey, FieldGroupMatchContext{TenantID: tid, PostType: ct.Slug, PostStatus: string(displayItem.Status), TermIDs: displayItem.TermIDs, Principal: pr}, ObjectMetaTarget{Kind: "content", Subtype: ct.Slug, ObjectID: displayItem.ID, TenantID: tid}, displayItem.Fields) {
				lctx.ScreenMetaBoxes = append(lctx.ScreenMetaBoxes, FieldOption{Value: mb.ID, Label: mb.Title})
			}
			lctx.IsBlockEditor = !isClassic
			lctx.EditorFullscreen = isFullscreen
			lctx.Breadcrumbs = []uiBreadcrumb{
				{Label: "Dashboard", URL: p.prefix},
				{Label: ct.Title, URL: cmsBase},
				{Label: displayItem.Title},
			}
			lctx.HelpTabs = []uiHelpTab{
				{
					ID:       "editor-tradeoffs",
					Title:    "Block Studio Shortcuts & Architecture",
					BodyHTML: "<p class=\"rg-help\">Type <code>/</code> inside an empty paragraph to open the Slash Block Inserter, press <code>Alt+ArrowUp/Down</code> to reorder blocks, and press <code>Cmd/Ctrl+S</code> to save. RawGo stores typed JSON blocks rendered server-side into strict-CSP semantic HTML rather than Gutenberg HTML-comment shortcodes.</p>",
				},
			}
			writeHTML(w, http.StatusOK, renderShellHTML(lctx, renderCMSEditorV5Body(p.prefix, ct, displayItem, false, revs, terms, media, nil, csrfToken, ext)))
			return
		}

		if r.Method == http.MethodPost {
			in, parseErr := p.extractCMSFormInputV7(r, pr, tid, ct)
			if parseErr != nil {
				http.Redirect(w, r, fmt.Sprintf("%s/%s?err=%s", cmsBase, url.PathEscape(id), url.QueryEscape(parseErr.Error())), http.StatusSeeOther)
				return
			}
			editLoc := strings.ToLower(strings.TrimSpace(r.FormValue("_locale")))
			defLoc := p.DefaultLocaleCode()
			if editLoc != "" && editLoc != defLoc {
				if _, err := p.SaveContentTranslation(ctx, pr, ct.Slug, id, editLoc, in); err != nil {
					if errors.Is(err, ErrForbidden) {
						writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
						return
					}
					http.Redirect(w, r, fmt.Sprintf("%s/%s?locale=%s&err=%s", cmsBase, url.PathEscape(id), url.QueryEscape(editLoc), url.QueryEscape(err.Error())), http.StatusSeeOther)
					return
				}
				http.Redirect(w, r, fmt.Sprintf("%s/%s?locale=%s&flash=%s", cmsBase, url.PathEscape(id), url.QueryEscape(editLoc), url.QueryEscape("Saved "+strings.ToUpper(editLoc)+" translation.")), http.StatusSeeOther)
				return
			}

			saved, err := p.SaveContent(ctx, pr, ct.Slug, id, in)
			if err != nil {
				var conflictErr *EditConflictError
				if errors.As(err, &conflictErr) {
					item, revs, _ := p.GetContent(tid, ct.Slug, id)
					terms := p.listTerms(tid, "")
					media, _ := p.media.List(ctx, tid, "")
					ext := buildEditorExtras(item, false, revs, conflictErr, nil)
					ext.ActiveLocale = defLoc
					// Keep operator's submitted blocks/title/fields visible in form so nothing is lost on screen either!
					item.Title = in.Title
					item.Slug = in.Slug
					item.Excerpt = in.Excerpt
					item.Blocks = in.Blocks
					if len(in.Fields) > 0 {
						item.Fields = cloneRecord(in.Fields)
					}
					lctx := p.buildV5LayoutContext(r, pr, "cms:"+ct.Slug, item.Title, csrfToken, "", "")
					lctx.IsBlockEditor = !isClassic
					lctx.EditorFullscreen = isFullscreen
					writeHTML(w, http.StatusConflict, renderShellHTML(lctx, renderCMSEditorV5Body(p.prefix, ct, item, false, revs, terms, media, nil, csrfToken, ext)))
					return
				}
				if errors.Is(err, ErrForbidden) {
					writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
					return
				}
				http.Redirect(w, r, fmt.Sprintf("%s/%s?err=%s", cmsBase, url.PathEscape(id), url.QueryEscape(err.Error())), http.StatusSeeOther)
				return
			}
			http.Redirect(w, r, fmt.Sprintf("%s/%s?flash=%s", cmsBase, url.PathEscape(id), url.QueryEscape(fmt.Sprintf("Saved revision v%d (%s).", saved.CurrentRevision, saved.Status))), http.StatusSeeOther)
			return
		}
	}

	// Sub-actions on /admin/cms/{type}/{id}/...
	if len(segs) == 3 && segs[2] == "take-over" && r.Method == http.MethodPost {
		item, _, err := p.GetContent(tid, ct.Slug, id)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		if err := p.checkContentAuthz(ctx, pr, "cms.save", ct, &item, "", ""); err != nil {
			writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
			return
		}
		p.AcquireContentLock(tid, ct.Slug, id, pr, true)
		http.Redirect(w, r, fmt.Sprintf("%s/%s?flash=%s", cmsBase, url.PathEscape(id), url.QueryEscape("You now have editing control of this entry.")), http.StatusSeeOther)
		return
	}

	if len(segs) == 3 && segs[2] == "collab" {
		docKey := cType + ":" + id
		if r.Method == http.MethodGet {
			since, _ := strconv.ParseUint(r.URL.Query().Get("since"), 10, 64)
			if pr != nil && pr.ID != "" {
				_, _ = p.collab.Heartbeat(ctx, docKey, CollabPeer{ActorID: pr.ID, Name: pr.Name})
			}
			snap, err := p.collab.Snapshot(ctx, docKey, since)
			if err != nil {
				writeDomainError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, snap)
			return
		}
		if r.Method == http.MethodPost {
			r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
			var op CollabOperation
			if err := json.NewDecoder(r.Body).Decode(&op); err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return
			}
			if pr != nil && pr.ID != "" {
				op.ActorID = pr.ID
			}
			snap, err := p.collab.ApplyOp(ctx, docKey, op)
			if err != nil {
				writeDomainError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, snap)
			return
		}
	}

	if len(segs) == 3 && segs[2] == "quick-edit" && r.Method == http.MethodPost {
		_ = r.ParseForm()
		sticky := r.FormValue("sticky") == "true"
		var ordPtr *int
		if ordStr := strings.TrimSpace(r.FormValue("menu_order")); ordStr != "" {
			if n, err := strconv.Atoi(ordStr); err == nil {
				ordPtr = &n
			}
		}
		var parentPtr *string
		if _, hasParent := r.Form["parent_id"]; hasParent {
			pv := r.FormValue("parent_id")
			parentPtr = &pv
		}
		_, hasPageTpl := r.Form["page_template"]
		cmtStatus := r.FormValue("comment_status")
		if r.FormValue("has_comment_box") == "1" && strings.TrimSpace(cmtStatus) == "" {
			cmtStatus = "closed"
		}
		qeFields := make(map[string]any)
		for _, qf := range p.QuickOrBulkEditableACFFields(tid, ct.Slug, pr, false) {
			formKey := "qe_acf_" + qf.Name
			if qf.Type == ACFTrueFalse {
				qeFields[qf.Name] = r.FormValue(formKey) == "1" || r.FormValue(formKey) == "true" || r.FormValue(formKey) == "on"
			} else if _, has := r.Form[formKey]; has {
				qeFields[qf.Name] = r.FormValue(formKey)
			}
		}
		_, err := p.QuickUpdateContent(ctx, pr, ct.Slug, id, QuickEditInput{
			Title:           r.FormValue("title"),
			Slug:            r.FormValue("slug"),
			Date:            r.FormValue("publish_date"),
			Status:          r.FormValue("status"),
			Visibility:      r.FormValue("visibility"),
			Password:        r.FormValue("post_password"),
			Sticky:          &sticky,
			CommentStatus:   cmtStatus,
			AuthorID:        r.FormValue("author_id"),
			ParentID:        parentPtr,
			MenuOrder:       ordPtr,
			PageTemplate:    r.FormValue("page_template"),
			HasPageTemplate: hasPageTpl,
			TermIDs:         r.Form["term_ids"],
			ReplaceTerms:    r.FormValue("replace_terms") == "true",
			TagNames:        r.FormValue("tag_names"),
			HasTagNames:     r.FormValue("has_tag_names") == "1",
			Fields:          qeFields,
		})
		if err != nil {
			if errors.Is(err, ErrForbidden) {
				writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
				return
			}
			http.Redirect(w, r, cmsBase+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, cmsBase+"?flash="+url.QueryEscape("Updated via Quick Edit."), http.StatusSeeOther)
		return
	}

	if len(segs) == 3 && segs[2] == "trash" && r.Method == http.MethodPost {
		trashed, err := p.TrashContent(ctx, pr, ct.Slug, id)
		if err != nil {
			if errors.Is(err, ErrForbidden) {
				writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
				return
			}
			http.Redirect(w, r, cmsBase+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
			return
		}
		undoHref := fmt.Sprintf("%s/%s/restore", cmsBase, url.PathEscape(id))
		http.Redirect(w, r, fmt.Sprintf("%s?flash=%s&undo=%s&undo_label=Undo",
			cmsBase, url.QueryEscape(fmt.Sprintf("Moved %q to Trash.", trashed.Title)), url.QueryEscape(undoHref)), http.StatusSeeOther)
		return
	}

	if len(segs) == 3 && segs[2] == "restore" && r.Method == http.MethodPost {
		restored, err := p.RestoreContent(ctx, pr, ct.Slug, id)
		if err != nil {
			if errors.Is(err, ErrForbidden) {
				writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
				return
			}
			http.Redirect(w, r, cmsBase+"?status=trash&err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, fmt.Sprintf("%s?flash=%s", cmsBase, url.QueryEscape(fmt.Sprintf("Restored %q from Trash as %s.", restored.Title, restored.Status))), http.StatusSeeOther)
		return
	}

	if len(segs) == 4 && segs[2] == "autosave" && r.Method == http.MethodPost {
		if segs[3] == "restore" {
			saved, err := p.RestoreAutosave(ctx, pr, ct.Slug, id)
			if err != nil {
				http.Redirect(w, r, fmt.Sprintf("%s/%s?err=%s", cmsBase, url.PathEscape(id), url.QueryEscape(err.Error())), http.StatusSeeOther)
				return
			}
			http.Redirect(w, r, fmt.Sprintf("%s/%s?flash=%s", cmsBase, url.PathEscape(id), url.QueryEscape(fmt.Sprintf("Restored autosave as revision v%d.", saved.CurrentRevision))), http.StatusSeeOther)
			return
		}
		if segs[3] == "discard" {
			_ = p.DiscardAutosave(ctx, pr, ct.Slug, id)
			http.Redirect(w, r, fmt.Sprintf("%s/%s?flash=%s", cmsBase, url.PathEscape(id), url.QueryEscape("Dismissed autosave.")), http.StatusSeeOther)
			return
		}
	}

	if len(segs) == 3 && segs[2] == "transition" && r.Method == http.MethodPost {
		target := ContentStatus(strings.TrimSpace(r.FormValue("status")))
		var pubAt *time.Time
		if rawAt := strings.TrimSpace(r.FormValue("publish_at")); rawAt != "" {
			tm, err := parseFlexibleTime(rawAt)
			if err != nil {
				http.Redirect(w, r, fmt.Sprintf("%s/%s?err=%s", cmsBase, url.PathEscape(id), url.QueryEscape(err.Error())), http.StatusSeeOther)
				return
			}
			pubAt = &tm
		}
		if _, err := p.TransitionContent(ctx, pr, ct.Slug, id, target, pubAt); err != nil {
			if errors.Is(err, ErrForbidden) {
				writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
				return
			}
			http.Redirect(w, r, fmt.Sprintf("%s/%s?err=%s", cmsBase, url.PathEscape(id), url.QueryEscape(err.Error())), http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, fmt.Sprintf("%s/%s?flash=%s", cmsBase, url.PathEscape(id), url.QueryEscape("Workflow updated to "+string(target))), http.StatusSeeOther)
		return
	}

	if len(segs) == 3 && segs[2] == "rollback" && r.Method == http.MethodPost {
		revNum, _ := strconv.Atoi(r.FormValue("revision"))
		saved, err := p.RollbackContent(ctx, pr, ct.Slug, id, revNum)
		if err != nil {
			if errors.Is(err, ErrForbidden) {
				writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
				return
			}
			http.Redirect(w, r, fmt.Sprintf("%s/%s?err=%s", cmsBase, url.PathEscape(id), url.QueryEscape(err.Error())), http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, fmt.Sprintf("%s/%s?flash=%s", cmsBase, url.PathEscape(id), url.QueryEscape(fmt.Sprintf("Restored v%d as v%d.", revNum, saved.CurrentRevision))), http.StatusSeeOther)
		return
	}

	if len(segs) == 3 && segs[2] == "delete" && r.Method == http.MethodPost {
		confirmed := r.FormValue("confirm") == "true"
		if err := p.DeleteContent(ctx, pr, ct.Slug, id, confirmed); err != nil {
			if errors.Is(err, ErrForbidden) {
				writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
				return
			}
			http.Redirect(w, r, fmt.Sprintf("%s/%s?err=%s", cmsBase, url.PathEscape(id), url.QueryEscape(err.Error())), http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, fmt.Sprintf("%s?flash=%s", cmsBase, url.QueryEscape("Permanently deleted entry.")), http.StatusSeeOther)
		return
	}

	http.NotFound(w, r)
}

func extractCMSFormInputV5(r *http.Request, ct ContentTypeSpec) (ContentInput, error) {
	in, err := extractCMSFormInput(r, ct)
	if err != nil {
		return in, err
	}
	if baseStr := strings.TrimSpace(r.FormValue("base_revision")); baseStr != "" {
		in.BaseRevision, _ = strconv.Atoi(baseStr)
	}
	fv := strings.ToLower(strings.TrimSpace(r.FormValue("force_overwrite")))
	in.ForceOverwrite = fv == "true" || fv == "1" || fv == "on"
	in.Visibility = r.FormValue("visibility")
	in.Password = r.FormValue("visibility_password")
	in.CommentStatus = r.FormValue("comment_status")
	in.AuthorID = r.FormValue("author_id")
	if _, hasSticky := r.Form["sticky"]; hasSticky {
		st := r.FormValue("sticky") == "true" || r.FormValue("sticky") == "on" || r.FormValue("sticky") == "1"
		in.Sticky = &st
	} else if r.FormValue("_intent") != "" {
		f := false
		in.Sticky = &f
	}
	if ordStr := strings.TrimSpace(r.FormValue("menu_order")); ordStr != "" {
		if n, oErr := strconv.Atoi(ordStr); oErr == nil {
			in.MenuOrder = &n
		}
	}
	var pubAt *time.Time
	if rawAt := strings.TrimSpace(r.FormValue("publish_at")); rawAt != "" {
		tm, tErr := parseFlexibleTime(rawAt)
		if tErr != nil {
			return ContentInput{}, fmt.Errorf("invalid publish_at schedule timestamp: %w", tErr)
		}
		pubAt = &tm
		in.PublishAt = pubAt
	}

	if rawFmt := strings.TrimSpace(r.FormValue("post_format")); rawFmt != "" {
		if in.Fields == nil {
			in.Fields = make(map[string]any)
		}
		in.Fields["post_format"] = NormalizePostFormat(rawFmt)
	}
	if _, hasPing := r.Form["ping_status"]; hasPing {
		vals := r.Form["ping_status"]
		ps := strings.ToLower(strings.TrimSpace(vals[len(vals)-1]))
		if ps == "open" || ps == "closed" {
			if in.Fields == nil {
				in.Fields = make(map[string]any)
			}
			in.Fields["ping_status"] = ps
		}
	}

	// Merge any exclusive single-term radio taxonomy selections (`term_tax_<slug>`) into TermIDs.
	for formK, formVals := range r.Form {
		if strings.HasPrefix(formK, "term_tax_") {
			for _, v := range formVals {
				if c := strings.TrimSpace(v); c != "" && !slices.Contains(in.TermIDs, c) {
					in.TermIDs = append(in.TermIDs, c)
				}
			}
		}
	}

	intent := strings.ToLower(strings.TrimSpace(r.FormValue("_intent")))
	formStatus := ContentStatus(strings.TrimSpace(r.FormValue("status")))
	switch intent {
	case "draft":
		in.Status = StatusDraft
	case "submit_review":
		in.Status = StatusInReview
	case "publish":
		if pubAt != nil && pubAt.After(time.Now().UTC()) {
			in.Status = StatusScheduled
		} else if formStatus == StatusScheduled && pubAt != nil {
			in.Status = StatusScheduled
		} else {
			in.Status = StatusPublished
		}
	default:
		if ValidContentStatusForType(ct, formStatus) {
			in.Status = formStatus
		}
	}
	return in, nil
}

func (p *Panel) serveV5HTMLRoutes(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken, flash, flashErr string) bool {
	ctx := r.Context()
	tid := effectiveTenantID(pr, true)

	// Canonical WordPress `revision.php`: GET /admin/revisions?revision={id}
	if len(segs) == 1 && segs[0] == "revisions" && r.Method == http.MethodGet {
		return p.serveCanonicalRevisionsScreenHTTP(w, r, pr, csrfToken, flash, flashErr)
	}

	// POST /admin/preferences (Screen Options & Sidebar fold)
	if len(segs) == 1 && segs[0] == "preferences" && r.Method == http.MethodPost {
		_ = r.ParseForm()
		screenKey := r.FormValue("screen_key")
		perPage, _ := strconv.Atoi(r.FormValue("per_page"))
		density := r.FormValue("density")
		var hiddenCols []string
		if allCols := r.Form["all_columns"]; len(allCols) > 0 {
			visCols := r.Form["visible_columns"]
			hiddenCols = make([]string, 0)
			for _, c := range allCols {
				if !slices.Contains(visCols, c) {
					hiddenCols = append(hiddenCols, c)
				}
			}
		}
		var hiddenWidgets []string
		if allWidgets := r.Form["all_widgets"]; len(allWidgets) > 0 {
			visWidgets := r.Form["visible_widgets"]
			hiddenWidgets = make([]string, 0)
			for _, wd := range allWidgets {
				if !slices.Contains(visWidgets, wd) {
					hiddenWidgets = append(hiddenWidgets, wd)
				}
			}
		}
		var foldedPtr *bool
		if fVal := strings.TrimSpace(r.FormValue("sidebar_folded")); fVal != "" {
			bVal := fVal == "true" || fVal == "1"
			foldedPtr = &bVal
		}
		_, err := p.SaveScreenPreferences(ctx, pr, screenKey, perPage, hiddenCols, hiddenWidgets, density, foldedPtr)
		if err == nil {
			if allMB := r.Form["all_metaboxes"]; len(allMB) > 0 {
				visMB := r.Form["visible_metaboxes"]
				hiddenMB := make([]string, 0)
				for _, m := range allMB {
					if !slices.Contains(visMB, m) {
						hiddenMB = append(hiddenMB, m)
					}
				}
				_, err = p.SaveScreenMetaBoxPrefs(ctx, pr, screenKey, hiddenMB, nil, nil)
			}
		}
		ret := strings.TrimSpace(r.FormValue("return_to"))
		if ret == "" || !strings.HasPrefix(ret, p.prefix) || strings.HasPrefix(ret, "//") {
			ret = p.prefix
		}
		if err != nil {
			http.Redirect(w, r, appendQueryParam(ret, "err", err.Error()), http.StatusSeeOther)
			return true
		}
		http.Redirect(w, r, appendQueryParam(ret, "flash", "Screen preferences saved."), http.StatusSeeOther)
		return true
	}

	// POST /admin/dashboard/quick-draft
	if len(segs) == 2 && segs[0] == "dashboard" && segs[1] == "quick-draft" && r.Method == http.MethodPost && !p.cfg.DisableCMS {
		_ = r.ParseForm()
		title := strings.TrimSpace(r.FormValue("title"))
		body := strings.TrimSpace(r.FormValue("content"))
		blocks := []ContentBlock{{Type: "paragraph", Text: body}}
		saved, err := p.SaveContent(ctx, pr, "post", "", ContentInput{
			Title:  title,
			Blocks: blocks,
			Status: StatusDraft,
		})
		if err != nil {
			if errors.Is(err, ErrForbidden) {
				writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
				return true
			}
			http.Redirect(w, r, p.prefix+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
			return true
		}
		http.Redirect(w, r, fmt.Sprintf("%s?flash=%s", p.prefix, url.QueryEscape(fmt.Sprintf("Saved Quick Draft %q.", saved.Title))), http.StatusSeeOther)
		return true
	}

	// /admin/comments...
	if len(segs) >= 1 && segs[0] == "comments" && !p.cfg.DisableCMS {
		if err := p.checkCapability(ctx, pr, "comments.manage", "comments", "moderate_comments"); err != nil {
			writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
			return true
		}
		base := p.prefix + "/comments"
		if len(segs) == 1 && r.Method == http.MethodGet {
			sv := p.GetScreenViewPref(pr, "comments")
			defPP := 20
			if sv.PerPage > 0 {
				defPP = sv.PerPage
			}
			cq := CommentQuery{
				TenantID:  tid,
				Status:    r.URL.Query().Get("status"),
				ContentID: r.URL.Query().Get("content_id"),
				Search:    r.URL.Query().Get("q"),
				Page:      parsePageInt(r.URL.Query().Get("page"), 1),
				PerPage:   parsePageInt(r.URL.Query().Get("per_page"), defPP),
			}
			res := p.QueryComments(pr, cq)
			var editCmt *Comment
			if editID := strings.TrimSpace(r.URL.Query().Get("edit")); editID != "" {
				p.cms.mu.RLock()
				if c, ok := p.cms.Comments[editID]; ok && (tid == "" || c.TenantID == "" || c.TenantID == tid) {
					cp := c
					editCmt = &cp
				}
				p.cms.mu.RUnlock()
			}
			var cmtMetaHTML string
			if editCmt != nil {
				cmtTarget := ObjectMetaTarget{Kind: "comment", Subtype: editCmt.ContentType, ObjectID: editCmt.ID, TenantID: tid}
				cmtMetaHTML = p.renderUniversalObjectMetaBoxesHTML(ctx, pr, "comment", cmtTarget, p.GetObjectMeta(tid, cmtTarget), nil, "", "")
			}
			lctx := p.buildV5LayoutContext(r, pr, "comments", "Comments", csrfToken, flash, flashErr)
			lctx.ScreenKey = "comments"
			writeHTML(w, http.StatusOK, renderShellHTML(lctx, renderCommentsV5Body(p.prefix, res, cq, editCmt, csrfToken, cmtMetaHTML)))
			return true
		}
		if len(segs) == 2 && segs[1] == "bulk" && r.Method == http.MethodPost {
			_ = r.ParseForm()
			n, err := p.BulkModerateComments(ctx, pr, r.Form["ids"], r.FormValue("action"), r.FormValue("confirm") == "true")
			if err != nil {
				http.Redirect(w, r, base+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, fmt.Sprintf("%s?flash=%s", base, url.QueryEscape(fmt.Sprintf("Moderated %d comment(s).", n))), http.StatusSeeOther)
			return true
		}
		if len(segs) == 2 && segs[1] == "empty" && r.Method == http.MethodPost {
			bucket := r.FormValue("bucket")
			n, err := p.EmptySpamOrTrashComments(ctx, pr, bucket)
			if err != nil {
				http.Redirect(w, r, base+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, fmt.Sprintf("%s?status=%s&flash=%s", base, url.QueryEscape(bucket), url.QueryEscape(fmt.Sprintf("Emptied %d %s comment(s).", n, bucket))), http.StatusSeeOther)
			return true
		}
		if len(segs) == 3 && segs[2] == "moderate" && r.Method == http.MethodPost {
			ret := strings.TrimSpace(r.FormValue("return_to"))
			if ret == "" || !strings.HasPrefix(ret, p.prefix) || strings.HasPrefix(ret, "//") {
				ret = base
			}
			cmt, err := p.ModerateComment(ctx, pr, segs[1], r.FormValue("action"))
			if err != nil {
				http.Redirect(w, r, appendQueryParam(ret, "err", err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, appendQueryParam(ret, "flash", "Comment marked "+cmt.Status+"."), http.StatusSeeOther)
			return true
		}
		if len(segs) == 3 && segs[2] == "reply" && r.Method == http.MethodPost {
			_ = r.ParseForm()
			ret := strings.TrimSpace(r.FormValue("return_to"))
			if ret == "" || !strings.HasPrefix(ret, p.prefix) || strings.HasPrefix(ret, "//") {
				ret = base
			}
			_, err := p.CreateAdminCommentReply(ctx, pr, r.FormValue("content_id"), segs[1], r.FormValue("body"))
			if err != nil {
				http.Redirect(w, r, appendQueryParam(ret, "err", err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, appendQueryParam(ret, "flash", "Approved comment and published reply."), http.StatusSeeOther)
			return true
		}
		if len(segs) == 3 && segs[2] == "edit" && r.Method == http.MethodPost {
			updatedCmt, err := p.UpdateComment(ctx, pr, segs[1], r.FormValue("author_name"), r.FormValue("author_email"), r.FormValue("author_url"), r.FormValue("body"), r.FormValue("status"))
			if err != nil {
				http.Redirect(w, r, base+"?edit="+url.QueryEscape(segs[1])+"&err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			cmtTarget := ObjectMetaTarget{Kind: "comment", Subtype: updatedCmt.ContentType, ObjectID: updatedCmt.ID, TenantID: tid}
			if metaVals := p.extractUniversalObjectMetaFromRequest(r, pr, cmtTarget); len(metaVals) > 0 {
				if _, mErr := p.SaveObjectMeta(ctx, pr, cmtTarget, metaVals); mErr != nil {
					http.Redirect(w, r, base+"?edit="+url.QueryEscape(segs[1])+"&err="+url.QueryEscape(mErr.Error()), http.StatusSeeOther)
					return true
				}
			}
			http.Redirect(w, r, base+"?flash="+url.QueryEscape("Comment updated."), http.StatusSeeOther)
			return true
		}
		if len(segs) == 3 && segs[2] == "delete" && r.Method == http.MethodPost {
			if err := p.DeleteComment(ctx, pr, segs[1], r.FormValue("confirm") == "true"); err != nil {
				http.Redirect(w, r, base+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, base+"?flash="+url.QueryEscape("Comment permanently deleted."), http.StatusSeeOther)
			return true
		}
	}

	// /admin/users, /admin/profile, /admin/roles
	if len(segs) == 1 && segs[0] == "profile" {
		if err := p.checkCapability(ctx, pr, "profile.view", "profile", "read"); err != nil {
			writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
			return true
		}
		if r.Method == http.MethodGet {
			acct := p.EnsurePrincipalUserAccount(pr)
			profTarget := ObjectMetaTarget{Kind: "profile", ObjectID: acct.ID, TenantID: tid}
			profMetaHTML := p.renderUniversalObjectMetaBoxesHTML(ctx, pr, "profile", profTarget, p.GetObjectMeta(tid, profTarget), nil, "", "")
			lctx := p.buildV5LayoutContext(r, pr, "profile", "Your Profile", csrfToken, flash, flashErr)
			lctx.ScreenKey = "profile"
			writeHTML(w, http.StatusOK, renderShellHTML(lctx, renderProfileV5Body(p.prefix, acct, p.Locales(), nil, csrfToken, profMetaHTML)))
			return true
		}
		if r.Method == http.MethodPost {
			_ = r.ParseForm()
			profID := ""
			if pr != nil {
				profID = pr.ID
			}
			profTarget := ObjectMetaTarget{Kind: "profile", ObjectID: profID, TenantID: tid}
			in := ProfileInput{
				DisplayName:     r.FormValue("display_name"),
				Email:           r.FormValue("email"),
				Website:         r.FormValue("website"),
				Bio:             r.FormValue("bio"),
				Locale:          r.FormValue("locale"),
				CurrentPassword: r.FormValue("current_password"),
				NewPassword:     r.FormValue("new_password"),
				Meta:            p.extractUniversalObjectMetaFromRequest(r, pr, profTarget),
			}
			acct, err := p.UpdateOwnProfile(ctx, pr, in)
			if err != nil {
				var verr *ValidationError
				if errors.As(err, &verr) {
					cur := p.EnsurePrincipalUserAccount(pr)
					cur.DisplayName = in.DisplayName
					cur.Email = in.Email
					profMetaHTML := p.renderUniversalObjectMetaBoxesHTML(ctx, pr, "profile", profTarget, in.Meta, verr, "", "")
					lctx := p.buildV5LayoutContext(r, pr, "profile", "Your Profile", csrfToken, "", "Please correct the highlighted errors.")
					writeHTML(w, http.StatusUnprocessableEntity, renderShellHTML(lctx, renderProfileV5Body(p.prefix, cur, p.Locales(), verr, csrfToken, profMetaHTML)))
					return true
				}
				writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
				return true
			}
			_ = acct
			http.Redirect(w, r, p.prefix+"/profile?flash="+url.QueryEscape("Profile updated."), http.StatusSeeOther)
			return true
		}
	}

	if len(segs) >= 1 && segs[0] == "roles" {
		if err := p.checkCapability(ctx, pr, "roles.view", "roles", "list_users"); err != nil {
			writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
			return true
		}
		if len(segs) == 1 && r.Method == http.MethodGet {
			lctx := p.buildV5LayoutContext(r, pr, "roles", "Roles & Capabilities", csrfToken, flash, flashErr)
			writeHTML(w, http.StatusOK, renderShellHTML(lctx, renderRolesV5Body(p.prefix, p.ListRoles(tid), p.PrincipalHasCapability(pr, "promote_users"), csrfToken)))
			return true
		}
		if len(segs) == 1 && r.Method == http.MethodPost {
			_ = r.ParseForm()
			saved, err := p.SaveRole(ctx, pr, RoleSpec{
				Slug:         r.FormValue("slug"),
				Title:        r.FormValue("title"),
				Description:  r.FormValue("description"),
				Capabilities: r.Form["capabilities"],
			})
			if err != nil {
				if errors.Is(err, ErrForbidden) {
					writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
					return true
				}
				http.Redirect(w, r, p.prefix+"/roles?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, p.prefix+"/roles?flash="+url.QueryEscape("Saved role "+saved.Title+"."), http.StatusSeeOther)
			return true
		}
		if len(segs) == 3 && segs[2] == "delete" && r.Method == http.MethodPost {
			if err := p.DeleteRole(ctx, pr, segs[1]); err != nil {
				if errors.Is(err, ErrForbidden) {
					writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
					return true
				}
				http.Redirect(w, r, p.prefix+"/roles?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, p.prefix+"/roles?flash="+url.QueryEscape("Deleted custom role."), http.StatusSeeOther)
			return true
		}
	}

	if len(segs) >= 1 && segs[0] == "users" {
		base := p.prefix + "/users"
		if len(segs) == 1 && r.Method == http.MethodGet {
			roleFlt := r.URL.Query().Get("role")
			search := r.URL.Query().Get("q")
			users, counts, err := p.ListUsers(ctx, pr, roleFlt, search)
			if err != nil {
				writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
				return true
			}
			curUID := ""
			if pr != nil {
				curUID = pr.ID
			}
			lctx := p.buildV5LayoutContext(r, pr, "users", "Users", csrfToken, flash, flashErr)
			writeHTML(w, http.StatusOK, renderShellHTML(lctx, renderUsersListV16Body(p.prefix, users, counts, p.ListRoles(tid), p.UserPostCounts(tid), roleFlt, search, curUID, p.PrincipalHasCapability(pr, "create_users"), p.PrincipalHasCapability(pr, "delete_users"), p.PrincipalHasCapability(pr, "promote_users"), csrfToken)))
			return true
		}
		if len(segs) == 2 && segs[1] == "new" && r.Method == http.MethodGet {
			if err := p.checkCapability(ctx, pr, "users.create", "users", "create_users"); err != nil {
				writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
				return true
			}
			uTarget := ObjectMetaTarget{Kind: "user", Subtype: "author", TenantID: tid}
			uMetaHTML := p.renderUniversalObjectMetaBoxesHTML(ctx, pr, "user", uTarget, p.GetObjectMeta(tid, uTarget), nil, "", "")
			lctx := p.buildV5LayoutContext(r, pr, "users", "Add New User", csrfToken, flash, flashErr)
			lctx.ScreenKey = "user"
			writeHTML(w, http.StatusOK, renderShellHTML(lctx, renderUserFormV5Body(p.prefix, UserAccount{}, true, p.ListRoles(tid), p.Locales(), nil, csrfToken, uMetaHTML)))
			return true
		}
		if len(segs) == 2 && segs[1] == "bulk" && r.Method == http.MethodPost {
			_ = r.ParseForm()
			userIDs := r.Form["users"]
			if r.FormValue("changeit") != "" || r.FormValue("changeit2") != "" {
				newRole := strings.TrimSpace(r.FormValue("new_role"))
				if r.FormValue("changeit2") != "" && strings.TrimSpace(r.FormValue("new_role2")) != "" {
					newRole = strings.TrimSpace(r.FormValue("new_role2"))
				} else if newRole == "" {
					newRole = strings.TrimSpace(r.FormValue("new_role2"))
				}
				n, err := p.BulkChangeUserRole(ctx, pr, userIDs, newRole)
				if err != nil {
					if errors.Is(err, ErrForbidden) {
						writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
						return true
					}
					http.Redirect(w, r, base+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
					return true
				}
				http.Redirect(w, r, fmt.Sprintf("%s?flash=%s", base, url.QueryEscape(fmt.Sprintf("Changed roles for %d user(s).", n))), http.StatusSeeOther)
				return true
			}
			act := strings.TrimSpace(r.FormValue("action"))
			if act == "" {
				act = strings.TrimSpace(r.FormValue("action2"))
			}
			if act == "delete" {
				if len(userIDs) == 0 {
					http.Redirect(w, r, base+"?err="+url.QueryEscape("Select at least one user to delete."), http.StatusSeeOther)
					return true
				}
				http.Redirect(w, r, base+"/delete?users="+url.QueryEscape(strings.Join(userIDs, ",")), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, base+"?err="+url.QueryEscape("Select a bulk action or a new role."), http.StatusSeeOther)
			return true
		}
		if len(segs) == 2 && segs[1] == "delete" {
			if r.Method == http.MethodGet {
				if err := p.checkCapability(ctx, pr, "users.delete", "users", "delete_users"); err != nil {
					writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
					return true
				}
				var rawIDs []string
				for _, v := range r.URL.Query()["users"] {
					for _, pID := range strings.Split(v, ",") {
						if clean := strings.TrimSpace(pID); clean != "" {
							rawIDs = append(rawIDs, clean)
						}
					}
				}
				curUID := ""
				if pr != nil {
					curUID = strings.TrimSpace(pr.ID)
				}
				var victims []UserAccount
				skippedSelf := false
				for _, uidItem := range rawIDs {
					if curUID != "" && uidItem == curUID {
						skippedSelf = true
						continue
					}
					if u, gErr := p.GetUser(ctx, pr, uidItem); gErr == nil {
						victims = append(victims, u)
					}
				}
				allUsers, _, _ := p.ListUsers(ctx, pr, "", "")
				ownedCnts := p.UserContentAndMediaCounts(tid)
				lctx := p.buildV5LayoutContext(r, pr, "users", "Delete Users", csrfToken, flash, flashErr)
				writeHTML(w, http.StatusOK, renderShellHTML(lctx, renderUsersDeleteConfirmV16Body(p.prefix, victims, allUsers, ownedCnts, skippedSelf, csrfToken)))
				return true
			}
			if r.Method == http.MethodPost {
				_ = r.ParseForm()
				resDel, err := p.DeleteUsersWithContentOption(ctx, pr, r.Form["users"], r.FormValue("delete_option"), r.FormValue("reassign_to"), r.FormValue("confirm") == "true")
				if err != nil {
					if errors.Is(err, ErrForbidden) {
						writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
						return true
					}
					http.Redirect(w, r, base+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
					return true
				}
				msg := fmt.Sprintf("Deleted %d user(s)", resDel.DeletedUsers)
				if resDel.ReassignedContent > 0 || resDel.ReassignedMedia > 0 {
					msg += fmt.Sprintf(" (%d content item(s) reassigned).", resDel.ReassignedContent)
				} else if resDel.DeletedContent > 0 {
					msg += fmt.Sprintf(" (%d content item(s) deleted).", resDel.DeletedContent)
				} else {
					msg += "."
				}
				http.Redirect(w, r, base+"?flash="+url.QueryEscape(msg), http.StatusSeeOther)
				return true
			}
		}
		if len(segs) == 1 && r.Method == http.MethodPost {
			_ = r.ParseForm()
			uTarget := ObjectMetaTarget{Kind: "user", Subtype: r.FormValue("role"), TenantID: tid}
			in := UserInput{
				Username:    r.FormValue("username"),
				Email:       r.FormValue("email"),
				DisplayName: r.FormValue("display_name"),
				Website:     r.FormValue("website"),
				Bio:         r.FormValue("bio"),
				Locale:      r.FormValue("locale"),
				Roles:       []string{r.FormValue("role")},
				Password:    r.FormValue("password"),
				Meta:        p.extractUniversalObjectMetaFromRequest(r, pr, uTarget),
			}
			created, err := p.CreateUser(ctx, pr, in)
			if err != nil {
				var verr *ValidationError
				if errors.As(err, &verr) {
					uMetaHTML := p.renderUniversalObjectMetaBoxesHTML(ctx, pr, "user", uTarget, in.Meta, verr, "", "")
					lctx := p.buildV5LayoutContext(r, pr, "users", "Add New User", csrfToken, "", "Please fix the validation errors.")
					writeHTML(w, http.StatusUnprocessableEntity, renderShellHTML(lctx, renderUserFormV5Body(p.prefix, UserAccount{Username: in.Username, Email: in.Email, DisplayName: in.DisplayName, Roles: in.Roles, Meta: in.Meta}, true, p.ListRoles(tid), p.Locales(), verr, csrfToken, uMetaHTML)))
					return true
				}
				writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
				return true
			}
			http.Redirect(w, r, base+"?flash="+url.QueryEscape("Created user "+created.Username+"."), http.StatusSeeOther)
			return true
		}
		if len(segs) == 2 {
			uid := segs[1]
			if r.Method == http.MethodGet {
				u, err := p.GetUser(ctx, pr, uid)
				if err != nil {
					writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
					return true
				}
				roleSub := "author"
				if len(u.Roles) > 0 {
					roleSub = u.Roles[0]
				}
				uTarget := ObjectMetaTarget{Kind: "user", Subtype: roleSub, ObjectID: u.ID, TenantID: tid}
				uMetaHTML := p.renderUniversalObjectMetaBoxesHTML(ctx, pr, "user", uTarget, p.GetObjectMeta(tid, uTarget), nil, "", "")
				appPWs, _ := p.ListApplicationPasswordsForUser(ctx, pr, u.ID)
				appPWHTML := p.renderUserApplicationPasswordsSectionHTML(u, appPWs, "", "", csrfToken)
				lctx := p.buildV5LayoutContext(r, pr, "users", "Edit User — "+u.Username, csrfToken, flash, flashErr)
				lctx.ScreenKey = "user"
				writeHTML(w, http.StatusOK, renderShellHTML(lctx, renderUserFormV5Body(p.prefix, u, false, p.ListRoles(tid), p.Locales(), nil, csrfToken, uMetaHTML)+appPWHTML))
				return true
			}
			if r.Method == http.MethodPost {
				_ = r.ParseForm()
				uTarget := ObjectMetaTarget{Kind: "user", Subtype: r.FormValue("role"), ObjectID: uid, TenantID: tid}
				in := UserInput{
					Email:       r.FormValue("email"),
					DisplayName: r.FormValue("display_name"),
					Website:     r.FormValue("website"),
					Bio:         r.FormValue("bio"),
					Locale:      r.FormValue("locale"),
					Status:      r.FormValue("status"),
					Roles:       []string{r.FormValue("role")},
					Password:    r.FormValue("password"),
					Meta:        p.extractUniversalObjectMetaFromRequest(r, pr, uTarget),
				}
				updated, err := p.UpdateUser(ctx, pr, uid, in)
				if err != nil {
					var verr *ValidationError
					if errors.As(err, &verr) {
						u, _ := p.GetUser(ctx, pr, uid)
						uMetaHTML := p.renderUniversalObjectMetaBoxesHTML(ctx, pr, "user", uTarget, in.Meta, verr, "", "")
						lctx := p.buildV5LayoutContext(r, pr, "users", "Edit User", csrfToken, "", "Please fix the validation errors.")
						writeHTML(w, http.StatusUnprocessableEntity, renderShellHTML(lctx, renderUserFormV5Body(p.prefix, u, false, p.ListRoles(tid), p.Locales(), verr, csrfToken, uMetaHTML)))
						return true
					}
					writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
					return true
				}
				http.Redirect(w, r, fmt.Sprintf("%s/%s?flash=%s", base, url.PathEscape(updated.ID), url.QueryEscape("User updated.")), http.StatusSeeOther)
				return true
			}
		}
		if len(segs) == 3 && segs[2] == "revoke-sessions" && r.Method == http.MethodPost {
			if _, err := p.RevokeUserSessions(ctx, pr, segs[1]); err != nil {
				writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
				return true
			}
			http.Redirect(w, r, fmt.Sprintf("%s/%s?flash=%s", base, url.PathEscape(segs[1]), url.QueryEscape("Revoked active sessions.")), http.StatusSeeOther)
			return true
		}
		if len(segs) == 3 && segs[2] == "app-passwords" && r.Method == http.MethodPost {
			_ = r.ParseForm()
			uid := segs[1]
			switch r.FormValue("_intent") {
			case "create":
				secret, rec, err := p.MintApplicationPasswordForUser(ctx, pr, uid, r.FormValue("new_application_password_name"))
				if err != nil {
					http.Redirect(w, r, fmt.Sprintf("%s/%s?err=%s", base, url.PathEscape(uid), url.QueryEscape(err.Error())), http.StatusSeeOther)
					return true
				}
				u, gErr := p.GetUser(ctx, pr, uid)
				if gErr != nil {
					http.Redirect(w, r, base, http.StatusSeeOther)
					return true
				}
				roleSub := "author"
				if len(u.Roles) > 0 {
					roleSub = u.Roles[0]
				}
				uTarget := ObjectMetaTarget{Kind: "user", Subtype: roleSub, ObjectID: u.ID, TenantID: tid}
				uMetaHTML := p.renderUniversalObjectMetaBoxesHTML(ctx, pr, "user", uTarget, p.GetObjectMeta(tid, uTarget), nil, "", "")
				appPWs, _ := p.ListApplicationPasswordsForUser(ctx, pr, u.ID)
				appPWHTML := p.renderUserApplicationPasswordsSectionHTML(u, appPWs, secret, rec.Name, csrfToken)
				lctx := p.buildV5LayoutContext(r, pr, "users", "Edit User — "+u.Username, csrfToken, "Created application password.", "")
				lctx.ScreenKey = "user"
				writeHTML(w, http.StatusOK, renderShellHTML(lctx, renderUserFormV5Body(p.prefix, u, false, p.ListRoles(tid), p.Locales(), nil, csrfToken, uMetaHTML)+appPWHTML))
				return true
			case "revoke":
				if err := p.RevokeApplicationPasswordForUser(ctx, pr, uid, r.FormValue("uuid")); err != nil {
					http.Redirect(w, r, fmt.Sprintf("%s/%s?err=%s", base, url.PathEscape(uid), url.QueryEscape(err.Error())), http.StatusSeeOther)
					return true
				}
				http.Redirect(w, r, fmt.Sprintf("%s/%s?flash=%s", base, url.PathEscape(uid), url.QueryEscape("Revoked application password.")), http.StatusSeeOther)
				return true
			case "revoke_all":
				n, err := p.RevokeAllApplicationPasswordsForUser(ctx, pr, uid)
				if err != nil {
					http.Redirect(w, r, fmt.Sprintf("%s/%s?err=%s", base, url.PathEscape(uid), url.QueryEscape(err.Error())), http.StatusSeeOther)
					return true
				}
				http.Redirect(w, r, fmt.Sprintf("%s/%s?flash=%s", base, url.PathEscape(uid), url.QueryEscape(fmt.Sprintf("Revoked %d application password(s).", n))), http.StatusSeeOther)
				return true
			}
		}
		if len(segs) == 3 && segs[2] == "delete" {
			uid := segs[1]
			if r.Method == http.MethodGet {
				if err := p.checkCapability(ctx, pr, "users.delete", "users", "delete_users"); err != nil {
					writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
					return true
				}
				victim, err := p.GetUser(ctx, pr, uid)
				if err != nil {
					writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
					return true
				}
				others, _, _ := p.ListUsers(ctx, pr, "", "")
				ownedCnts := p.UserContentAndMediaCounts(tid)
				lctx := p.buildV5LayoutContext(r, pr, "users", "Delete Users", csrfToken, flash, flashErr)
				writeHTML(w, http.StatusOK, renderShellHTML(lctx, renderUsersDeleteConfirmV16Body(p.prefix, []UserAccount{victim}, others, ownedCnts, false, csrfToken)))
				return true
			}
			if r.Method == http.MethodPost {
				_ = r.ParseForm()
				delOpt := r.FormValue("delete_option")
				reassignTo := r.FormValue("reassign_to")
				resDel, err := p.DeleteUsersWithContentOption(ctx, pr, []string{uid}, delOpt, reassignTo, r.FormValue("confirm") == "true")
				if err != nil {
					if errors.Is(err, ErrForbidden) {
						writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
						return true
					}
					http.Redirect(w, r, base+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
					return true
				}
				msg := fmt.Sprintf("User deleted (%d item(s) reassigned).", resDel.ReassignedContent)
				if delOpt == "delete" && resDel.ReassignedContent == 0 {
					msg = fmt.Sprintf("User deleted (%d content item(s) deleted).", resDel.DeletedContent)
				}
				http.Redirect(w, r, fmt.Sprintf("%s?flash=%s", base, url.QueryEscape(msg)), http.StatusSeeOther)
				return true
			}
		}
	}

	// /admin/tools, /admin/tools/import, /admin/tools/export, /admin/tools/site-health
	if len(segs) >= 1 && segs[0] == "tools" {
		sub := "overview"
		if len(segs) >= 2 {
			sub = segs[1]
		}
		var authors []UserAccount
		p.cms.mu.RLock()
		for _, u := range p.cms.Users {
			if tid == "" || u.TenantID == "" || u.TenantID == tid {
				authors = append(authors, u.PublicView())
			}
		}
		p.cms.mu.RUnlock()

		switch sub {
		case "cron":
			return p.serveWPCronToolsScreenHTTP(w, r, pr, csrfToken, flash, flashErr)

		case "import":
			if err := p.checkCapability(ctx, pr, "tools.import", "tools", "import"); err != nil {
				writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
				return true
			}
			if r.Method == http.MethodPost {
				r.Body = http.MaxBytesReader(w, r.Body, p.maxUpBytes+65536)
				_ = r.ParseMultipartForm(4 * 1024 * 1024)
				file, hdr, fErr := r.FormFile("file")
				if fErr != nil {
					http.Redirect(w, r, p.prefix+"/tools/import?err="+url.QueryEscape("Archive file is required."), http.StatusSeeOther)
					return true
				}
				rawBytes, readErr := io.ReadAll(io.LimitReader(file, p.maxUpBytes))
				_ = file.Close()
				if readErr != nil {
					http.Redirect(w, r, p.prefix+"/tools/import?err="+url.QueryEscape(readErr.Error()), http.StatusSeeOther)
					return true
				}
				opts := ImportOptions{
					DryRun:            r.FormValue("dry_run") == "true",
					OverwriteExisting: r.FormValue("overwrite") == "true",
				}
				format := strings.ToLower(strings.TrimSpace(r.FormValue("format")))
				trimmed := bytes.TrimSpace(rawBytes)
				isXML := format == "wxr" || (format == "auto" && (strings.HasSuffix(strings.ToLower(hdr.Filename), ".xml") || bytes.HasPrefix(trimmed, []byte("<"))))
				var rep ImportReport
				var impErr error
				if isXML {
					rep, impErr = p.ImportWXR12XML(ctx, pr, rawBytes, opts)
				} else {
					rep, impErr = p.ImportPortableJSON(ctx, pr, rawBytes, opts)
				}
				if impErr != nil {
					http.Redirect(w, r, p.prefix+"/tools/import?err="+url.QueryEscape(impErr.Error()), http.StatusSeeOther)
					return true
				}
				lctx := p.buildV5LayoutContext(r, pr, "tools:import", "Import", csrfToken, "", "")
				writeHTML(w, http.StatusOK, renderShellHTML(lctx, renderToolsV5Body(p.prefix, "import", p.ContentTypes(), authors, &rep, nil, csrfToken)))
				return true
			}
			lctx := p.buildV5LayoutContext(r, pr, "tools:import", "Import", csrfToken, flash, flashErr)
			writeHTML(w, http.StatusOK, renderShellHTML(lctx, renderToolsV5Body(p.prefix, "import", p.ContentTypes(), authors, nil, nil, csrfToken)))
			return true

		case "export":
			if err := p.checkCapability(ctx, pr, "tools.export", "tools", "export"); err != nil {
				writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
				return true
			}
			lctx := p.buildV5LayoutContext(r, pr, "tools:export", "Export", csrfToken, flash, flashErr)
			writeHTML(w, http.StatusOK, renderShellHTML(lctx, renderToolsV5Body(p.prefix, "export", p.ContentTypes(), authors, nil, nil, csrfToken)))
			return true

		case "site-health":
			hr, err := p.RunSiteHealthReport(ctx, pr)
			if err != nil {
				writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
				return true
			}
			lctx := p.buildV5LayoutContext(r, pr, "tools:site-health", "Site Health", csrfToken, flash, flashErr)
			writeHTML(w, http.StatusOK, renderShellHTML(lctx, renderToolsV5Body(p.prefix, "site-health", p.ContentTypes(), authors, nil, &hr, csrfToken)))
			return true

		default:
			if !p.PrincipalHasCapability(pr, "view_site_health") && !p.PrincipalHasCapability(pr, "export") && !p.PrincipalHasCapability(pr, "import") {
				writeHTMLOrForbidden(w, r, p, pr, csrfToken, ErrForbidden)
				return true
			}
			lctx := p.buildV5LayoutContext(r, pr, "tools", "Available Tools", csrfToken, flash, flashErr)
			writeHTML(w, http.StatusOK, renderShellHTML(lctx, renderToolsV5Body(p.prefix, "overview", p.ContentTypes(), authors, nil, nil, csrfToken)))
			return true
		}
	}

	return false
}

func (p *Panel) serveV5APIRoutes(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string) bool {
	ctx := r.Context()
	tid := effectiveTenantID(pr, true)

	// /admin/api/comments...
	if len(segs) >= 1 && segs[0] == "comments" && !p.cfg.DisableCMS {
		if len(segs) == 1 && r.Method == http.MethodGet {
			if err := p.checkCapability(ctx, pr, "comments.list", "comments", "moderate_comments"); err != nil {
				writeDomainError(w, err)
				return true
			}
			res := p.QueryComments(pr, CommentQuery{
				TenantID:  tid,
				Status:    r.URL.Query().Get("status"),
				ContentID: r.URL.Query().Get("content_id"),
				Search:    r.URL.Query().Get("q"),
				Page:      parsePageInt(r.URL.Query().Get("page"), 1),
				PerPage:   parsePageInt(r.URL.Query().Get("per_page"), 20),
			})
			writeJSON(w, http.StatusOK, res)
			return true
		}
		if len(segs) == 1 && r.Method == http.MethodPost {
			body, err := decodeJSONMap(w, r, p.maxReqBytes)
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return true
			}
			reply, err := p.CreateAdminCommentReply(ctx, pr, strOrEmpty(body["content_id"]), strOrEmpty(body["parent_id"]), strOrEmpty(body["body"]))
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusCreated, map[string]any{"comment": reply})
			return true
		}
		if len(segs) == 2 && segs[1] == "bulk" && r.Method == http.MethodPost {
			body, err := decodeJSONMap(w, r, p.maxReqBytes)
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return true
			}
			n, err := p.BulkModerateComments(ctx, pr, anySliceToStrings(body["ids"]), strOrEmpty(body["action"]), body["confirm"] == true)
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"affected": n})
			return true
		}
		if len(segs) == 2 && segs[1] == "empty" && r.Method == http.MethodPost {
			body, err := decodeJSONMap(w, r, p.maxReqBytes)
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return true
			}
			n, err := p.EmptySpamOrTrashComments(ctx, pr, strOrEmpty(body["bucket"]))
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"deleted": n})
			return true
		}
		if len(segs) == 2 {
			id := segs[1]
			if r.Method == http.MethodPatch || r.Method == http.MethodPut {
				body, err := decodeJSONMap(w, r, p.maxReqBytes)
				if err != nil {
					writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
					return true
				}
				updated, err := p.UpdateComment(ctx, pr, id, strOrEmpty(body["author_name"]), strOrEmpty(body["author_email"]), strOrEmpty(body["author_url"]), strOrEmpty(body["body"]), strOrEmpty(body["status"]))
				if err != nil {
					writeDomainError(w, err)
					return true
				}
				writeJSON(w, http.StatusOK, map[string]any{"comment": updated})
				return true
			}
			if r.Method == http.MethodDelete {
				confirmed := r.URL.Query().Get("confirm") == "true"
				if err := p.DeleteComment(ctx, pr, id, confirmed); err != nil {
					writeDomainError(w, err)
					return true
				}
				writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": id})
				return true
			}
		}
		if len(segs) == 3 && segs[2] == "moderate" && r.Method == http.MethodPost {
			body, err := decodeJSONMap(w, r, p.maxReqBytes)
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return true
			}
			cmt, err := p.ModerateComment(ctx, pr, segs[1], strOrEmpty(body["action"]))
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"comment": cmt})
			return true
		}
		if len(segs) == 3 && segs[2] == "reply" && r.Method == http.MethodPost {
			body, err := decodeJSONMap(w, r, p.maxReqBytes)
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return true
			}
			reply, err := p.CreateAdminCommentReply(ctx, pr, strOrEmpty(body["content_id"]), segs[1], strOrEmpty(body["body"]))
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusCreated, map[string]any{"comment": reply})
			return true
		}
	}

	// /admin/api/users, /admin/api/profile, /admin/api/roles, /admin/api/preferences
	if len(segs) >= 1 && segs[0] == "users" {
		if len(segs) == 1 && r.Method == http.MethodGet {
			users, counts, err := p.ListUsers(ctx, pr, r.URL.Query().Get("role"), r.URL.Query().Get("q"))
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"users": users, "role_counts": counts})
			return true
		}
		if len(segs) == 1 && r.Method == http.MethodPost {
			r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
			var in UserInput
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return true
			}
			u, err := p.CreateUser(ctx, pr, in)
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusCreated, map[string]any{"user": u})
			return true
		}
		if len(segs) == 2 {
			uid := segs[1]
			switch r.Method {
			case http.MethodGet:
				u, err := p.GetUser(ctx, pr, uid)
				if err != nil {
					writeDomainError(w, err)
					return true
				}
				writeJSON(w, http.StatusOK, map[string]any{"user": u})
			case http.MethodPut, http.MethodPatch, http.MethodPost:
				r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
				var in UserInput
				if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
					writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
					return true
				}
				u, err := p.UpdateUser(ctx, pr, uid, in)
				if err != nil {
					writeDomainError(w, err)
					return true
				}
				writeJSON(w, http.StatusOK, map[string]any{"user": u})
			case http.MethodDelete:
				confirmed := r.URL.Query().Get("confirm") == "true"
				reassignTo := r.URL.Query().Get("reassign_to")
				if r.ContentLength > 0 {
					if body, err := decodeJSONMap(w, r, p.maxReqBytes); err == nil {
						if body["confirm"] == true {
							confirmed = true
						}
						if rt := strOrEmpty(body["reassign_to"]); rt != "" {
							reassignTo = rt
						}
					}
				}
				n, err := p.DeleteUser(ctx, pr, uid, reassignTo, confirmed)
				if err != nil {
					writeDomainError(w, err)
					return true
				}
				writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": uid, "reassigned_count": n})
			default:
				w.WriteHeader(http.StatusMethodNotAllowed)
			}
			return true
		}
		if len(segs) == 3 && segs[2] == "revoke-sessions" && r.Method == http.MethodPost {
			ep, err := p.RevokeUserSessions(ctx, pr, segs[1])
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"user_id": segs[1], "session_epoch": ep})
			return true
		}
	}

	if len(segs) == 1 && segs[0] == "profile" {
		if r.Method == http.MethodGet {
			if err := p.checkCapability(ctx, pr, "profile.view", "profile", "read"); err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"profile": p.EnsurePrincipalUserAccount(pr)})
			return true
		}
		if r.Method == http.MethodPut || r.Method == http.MethodPatch || r.Method == http.MethodPost {
			r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
			var in ProfileInput
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return true
			}
			u, err := p.UpdateOwnProfile(ctx, pr, in)
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"profile": u})
			return true
		}
	}

	if len(segs) >= 1 && segs[0] == "roles" {
		if len(segs) == 1 && r.Method == http.MethodGet {
			if err := p.checkCapability(ctx, pr, "roles.list", "roles", "list_users"); err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"roles": p.ListRoles(tid)})
			return true
		}
		if len(segs) == 1 && r.Method == http.MethodPost {
			r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
			var spec RoleSpec
			if err := json.NewDecoder(r.Body).Decode(&spec); err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return true
			}
			saved, err := p.SaveRole(ctx, pr, spec)
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusCreated, map[string]any{"role": saved})
			return true
		}
		if len(segs) == 2 && r.Method == http.MethodDelete {
			if err := p.DeleteRole(ctx, pr, segs[1]); err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "slug": segs[1]})
			return true
		}
	}

	if len(segs) == 1 && segs[0] == "preferences" {
		if r.Method == http.MethodGet {
			if err := p.checkCapability(ctx, pr, "preferences.view", "preferences", "read"); err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"preferences": p.GetScreenPreferences(pr)})
			return true
		}
		if r.Method == http.MethodPut || r.Method == http.MethodPost || r.Method == http.MethodPatch {
			body, err := decodeJSONMap(w, r, p.maxReqBytes)
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return true
			}
			perPage, _ := strconv.Atoi(strOrEmpty(body["per_page"]))
			var foldedPtr *bool
			if fv, hasF := body["sidebar_folded"].(bool); hasF {
				foldedPtr = &fv
			}
			var hiddenCols, hiddenWidgets []string
			if body["hidden_columns"] != nil {
				hiddenCols = anySliceToStrings(body["hidden_columns"])
			}
			if body["hidden_widgets"] != nil {
				hiddenWidgets = anySliceToStrings(body["hidden_widgets"])
			}
			saved, err := p.SaveScreenPreferences(ctx, pr, strOrEmpty(body["screen_key"]), perPage, hiddenCols, hiddenWidgets, strOrEmpty(body["list_density"]), foldedPtr)
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"preferences": saved})
			return true
		}
	}

	// /admin/api/tools/site-health, /admin/api/tools/export, /admin/api/tools/import
	if len(segs) == 2 && segs[0] == "tools" {
		switch segs[1] {
		case "site-health":
			if r.Method == http.MethodGet {
				rep, err := p.RunSiteHealthReport(ctx, pr)
				if err != nil {
					writeDomainError(w, err)
					return true
				}
				writeJSON(w, http.StatusOK, rep)
				return true
			}
		case "export":
			if r.Method == http.MethodGet {
				flt := PortableExportFilter{
					ContentType:  r.URL.Query().Get("content_type"),
					Status:       r.URL.Query().Get("status"),
					AuthorID:     r.URL.Query().Get("author_id"),
					CategorySlug: r.URL.Query().Get("category_slug"),
					StartDate:    r.URL.Query().Get("start_date"),
					EndDate:      r.URL.Query().Get("end_date"),
				}
				if strings.EqualFold(r.URL.Query().Get("format"), "wxr") {
					raw, err := p.ExportWXR12XML(ctx, pr, flt)
					if err != nil {
						writeDomainError(w, err)
						return true
					}
					w.Header().Set("Content-Type", "application/xml; charset=utf-8")
					w.Header().Set("Content-Disposition", `attachment; filename="rawgo-wordpress-export.wxr.xml"`)
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write(raw)
					return true
				}
				raw, err := p.ExportPortableJSON(ctx, pr, flt)
				if err != nil {
					writeDomainError(w, err)
					return true
				}
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				w.Header().Set("Content-Disposition", `attachment; filename="rawgo-portable-export.json"`)
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(raw)
				return true
			}
		case "import":
			if r.Method == http.MethodPost {
				r.Body = http.MaxBytesReader(w, r.Body, p.maxUpBytes)
				raw, err := io.ReadAll(r.Body)
				if err != nil {
					writeJSONError(w, http.StatusBadRequest, "READ_ERROR", err.Error(), nil)
					return true
				}
				opts := ImportOptions{
					DryRun:               r.URL.Query().Get("dry_run") == "true",
					OverwriteExisting:    r.URL.Query().Get("overwrite") == "true",
					DefaultAuthorID:      r.URL.Query().Get("default_author_id"),
					CreateMissingAuthors: r.URL.Query().Get("create_missing_authors") == "true",
				}
				fmtParam := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
				trimmed := bytes.TrimSpace(raw)
				var rep ImportReport
				if fmtParam == "wxr" || (fmtParam == "" && bytes.HasPrefix(trimmed, []byte("<"))) {
					rep, err = p.ImportWXR12XML(ctx, pr, raw, opts)
				} else {
					rep, err = p.ImportPortableJSON(ctx, pr, raw, opts)
				}
				if err != nil {
					writeDomainError(w, err)
					return true
				}
				writeJSON(w, http.StatusOK, rep)
				return true
			}
		}
	}

	return false
}

func (p *Panel) serveV5CMSAPIRoutes(w http.ResponseWriter, r *http.Request, pr *Principal, cType string, segs []string) bool {
	ctx := r.Context()
	tid := effectiveTenantID(pr, true)

	// /admin/api/cms/{type}/autosave (for unsaved draft)
	if len(segs) == 2 && segs[1] == "autosave" {
		actorID := ""
		if pr != nil {
			actorID = pr.ID
		}
		switch r.Method {
		case http.MethodGet:
			as, ok := p.GetAutosave(tid, cType, "", actorID)
			if !ok {
				writeJSONError(w, http.StatusNotFound, "NOT_FOUND", "no autosave found", nil)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"autosave": as})
		case http.MethodPost, http.MethodPut:
			r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
			var in ContentInput
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return true
			}
			as, err := p.SaveAutosave(ctx, pr, cType, "", in)
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"autosave": as})
		case http.MethodDelete:
			_ = p.DiscardAutosave(ctx, pr, cType, "")
			writeJSON(w, http.StatusOK, map[string]any{"discarded": true})
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
		return true
	}

	// POST /admin/api/cms/{type}/bulk
	if len(segs) == 2 && segs[1] == "bulk" && r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
		var in BulkEditInput
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
			return true
		}
		confirmed := r.URL.Query().Get("confirm") == "true"
		n, err := p.BulkContentAction(ctx, pr, cType, in, confirmed)
		if err != nil {
			writeDomainError(w, err)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"affected": n, "action": in.Action})
		return true
	}

	// POST /admin/api/cms/{type}/empty-trash
	if len(segs) == 2 && segs[1] == "empty-trash" && r.Method == http.MethodPost {
		n, err := p.EmptyTrash(ctx, pr, cType)
		if err != nil {
			writeDomainError(w, err)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"deleted_count": n})
		return true
	}

	if len(segs) < 3 {
		return false
	}
	id := segs[1]

	// /admin/api/cms/{type}/{id}/autosave and .../autosave/restore
	if segs[2] == "autosave" {
		if len(segs) == 4 && segs[3] == "restore" && r.Method == http.MethodPost {
			saved, err := p.RestoreAutosave(ctx, pr, cType, id)
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"item": saved})
			return true
		}
		if len(segs) == 3 {
			actorID := ""
			if pr != nil {
				actorID = pr.ID
			}
			switch r.Method {
			case http.MethodGet:
				as, ok := p.GetAutosave(tid, cType, id, actorID)
				if !ok {
					writeJSONError(w, http.StatusNotFound, "NOT_FOUND", "no autosave found", nil)
					return true
				}
				writeJSON(w, http.StatusOK, map[string]any{"autosave": as})
			case http.MethodPost, http.MethodPut:
				r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
				var in ContentInput
				if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
					writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
					return true
				}
				as, err := p.SaveAutosave(ctx, pr, cType, id, in)
				if err != nil {
					writeDomainError(w, err)
					return true
				}
				writeJSON(w, http.StatusOK, map[string]any{"autosave": as})
			case http.MethodDelete:
				_ = p.DiscardAutosave(ctx, pr, cType, id)
				writeJSON(w, http.StatusOK, map[string]any{"discarded": true})
			default:
				w.WriteHeader(http.StatusMethodNotAllowed)
			}
			return true
		}
	}

	if len(segs) == 3 && segs[2] == "trash" && r.Method == http.MethodPost {
		it, err := p.TrashContent(ctx, pr, cType, id)
		if err != nil {
			writeDomainError(w, err)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"item": it})
		return true
	}

	if len(segs) == 3 && segs[2] == "restore" && r.Method == http.MethodPost {
		it, err := p.RestoreContent(ctx, pr, cType, id)
		if err != nil {
			writeDomainError(w, err)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"item": it})
		return true
	}

	if len(segs) == 3 && segs[2] == "quick-edit" && (r.Method == http.MethodPost || r.Method == http.MethodPatch) {
		r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
		var in QuickEditInput
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
			return true
		}
		it, err := p.QuickUpdateContent(ctx, pr, cType, id, in)
		if err != nil {
			writeDomainError(w, err)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"item": it})
		return true
	}

	return false
}

func (p *Panel) serveV5MediaAPIRoutes(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string) bool {
	ctx := r.Context()
	tid := effectiveTenantID(pr, true)

	// POST /admin/api/media/bulk-delete
	if len(segs) == 1 && segs[0] == "bulk-delete" && r.Method == http.MethodPost {
		body, err := decodeJSONMap(w, r, p.maxReqBytes)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
			return true
		}
		confirmed := body["confirm"] == true || r.URL.Query().Get("confirm") == "true"
		force := body["force"] == true || r.URL.Query().Get("force") == "true"
		n, err := p.BulkDeleteMedia(ctx, pr, anySliceToStrings(body["ids"]), confirmed, force)
		if err != nil {
			writeDomainError(w, err)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"deleted_count": n})
		return true
	}

	// Resumable chunked uploads: /admin/api/media/uploads...
	if len(segs) >= 1 && segs[0] == "uploads" {
		if len(segs) == 1 && r.Method == http.MethodPost {
			body, err := decodeJSONMap(w, r, p.maxReqBytes)
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return true
			}
			totalBytes := int64FromAny(body["total_bytes"])
			sess, err := p.InitMediaUploadSession(ctx, pr,
				strOrEmpty(body["filename"]),
				strOrEmpty(body["title"]),
				strOrEmpty(body["alt_text"]),
				strOrEmpty(body["caption"]),
				strOrEmpty(body["description"]),
				totalBytes,
			)
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusCreated, map[string]any{"session": sess})
			return true
		}
		if len(segs) == 2 {
			sid := segs[1]
			if r.Method == http.MethodGet {
				sess, err := p.GetMediaUploadSession(ctx, pr, sid)
				if err != nil {
					writeDomainError(w, err)
					return true
				}
				writeJSON(w, http.StatusOK, map[string]any{"session": sess})
				return true
			}
			if r.Method == http.MethodDelete {
				if err := p.AbortMediaUploadSession(ctx, pr, sid); err != nil {
					writeDomainError(w, err)
					return true
				}
				writeJSON(w, http.StatusOK, map[string]any{"aborted": true, "id": sid})
				return true
			}
		}
		if len(segs) == 3 && segs[2] == "chunk" && (r.Method == http.MethodPatch || r.Method == http.MethodPost) {
			sid := segs[1]
			offset, _ := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
			r.Body = http.MaxBytesReader(w, r.Body, p.maxUpBytes+4096)
			chunk, err := io.ReadAll(r.Body)
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, "READ_ERROR", err.Error(), nil)
				return true
			}
			sess, err := p.AppendMediaUploadChunk(ctx, pr, sid, offset, chunk)
			if err != nil {
				if errors.Is(err, ErrConflict) {
					writeJSON(w, http.StatusConflict, map[string]any{
						"status":  http.StatusConflict,
						"code":    "OFFSET_CONFLICT",
						"detail":  err.Error(),
						"session": sess,
					})
					return true
				}
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"session": sess})
			return true
		}
		if len(segs) == 3 && segs[2] == "complete" && r.Method == http.MethodPost {
			item, err := p.CompleteMediaUploadSession(ctx, pr, segs[1])
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusCreated, map[string]any{"item": item})
			return true
		}
		return false
	}

	// GET / PATCH / PUT /admin/api/media/{id}
	if len(segs) == 1 && segs[0] != "uploads" && segs[0] != "bulk-delete" {
		id := segs[0]
		if r.Method == http.MethodGet {
			item, err := p.GetMediaItem(ctx, tid, id)
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"item":       item,
				"usage_refs": p.FindMediaUsage(tid, id),
			})
			return true
		}
		if r.Method == http.MethodPatch || r.Method == http.MethodPut || r.Method == http.MethodPost {
			body, err := decodeJSONMap(w, r, p.maxReqBytes)
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return true
			}
			updated, err := p.UpdateMediaDetails(ctx, pr, id,
				strOrEmpty(body["title"]),
				strOrEmpty(body["alt_text"]),
				strOrEmpty(body["caption"]),
				strOrEmpty(body["description"]),
			)
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"item": updated})
			return true
		}
	}

	return false
}

func int64FromAny(v any) int64 {
	switch x := v.(type) {
	case nil:
		return 0
	case int64:
		return x
	case int:
		return int64(x)
	case float64:
		return int64(x)
	case json.Number:
		n, _ := x.Int64()
		return n
	case string:
		n, _ := strconv.ParseInt(strings.TrimSpace(x), 10, 64)
		return n
	default:
		n, _ := strconv.ParseInt(strOrEmpty(v), 10, 64)
		return n
	}
}

func anySliceToStrings(v any) []string {
	raw, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, elem := range raw {
		if s := strings.TrimSpace(fmt.Sprint(elem)); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func appendQueryParam(rawURL, key, val string) string {
	sep := "?"
	if strings.Contains(rawURL, "?") {
		sep = "&"
	}
	return rawURL + sep + url.QueryEscape(key) + "=" + url.QueryEscape(val)
}
