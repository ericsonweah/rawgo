package admin

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// ============================================================================
// V37 Strict-CSP Admin UI & HTTP Handlers (`0` inline styles, `0` inline JS)
// 1. `/admin/pattern-overrides` (`Appearance -> Pattern Overrides & Block Locks`)
// 2. `/admin/network-domains` (`Network -> Domains, Quotas & Allowlists`)
// ============================================================================

func (p *Panel) serveWPPatternOverridesScreenHTTP(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken, flash, flashErr string) bool {
	if len(segs) != 1 || segs[0] != "pattern-overrides" || p.cfg.DisableCMS {
		return false
	}
	ctx := r.Context()
	if err := p.checkCapability(ctx, pr, "appearance.pattern_overrides", "appearance", "edit_theme_options"); err != nil {
		writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
		return true
	}
	tid := effectiveTenantID(pr, true)
	target := p.prefix + "/pattern-overrides"

	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		switch r.FormValue("_intent") {
		case "save_template_lock":
			pol := PostTypeTemplateLockPolicy{
				PostType:         r.FormValue("post_type"),
				TemplateLock:     r.FormValue("template_lock"),
				EnforceForAdmins: r.FormValue("enforce_for_admins") == "true",
			}
			if _, err := p.SavePostTypeTemplateLockPolicy(ctx, pr, pol); err != nil {
				http.Redirect(w, r, target+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, target+"?flash="+url.QueryEscape("Saved post-type templateLock policy."), http.StatusSeeOther)
			return true

		case "create_override_pattern":
			title := strings.TrimSpace(r.FormValue("title"))
			slug := Slugify(firstNonEmpty(r.FormValue("slug"), title))
			headingSlot := Slugify(firstNonEmpty(r.FormValue("heading_slot"), "hero-heading"))
			headingDefault := firstNonEmpty(strings.TrimSpace(r.FormValue("heading_default")), "Default Section Heading")
			ctaSlot := Slugify(firstNonEmpty(r.FormValue("cta_slot"), "cta-button"))
			ctaDefault := firstNonEmpty(strings.TrimSpace(r.FormValue("cta_default")), "Read More")
			ctaURL := firstNonEmpty(strings.TrimSpace(r.FormValue("cta_url")), "/about")
			lockRemove := r.FormValue("lock_remove") == "true"

			hBlk := ContentBlock{
				ID:    "blk_" + headingSlot,
				Type:  "heading",
				Level: 2,
				Text:  headingDefault,
				Attrs: map[string]string{
					"override_key":  headingSlot,
					"metadata_name": headingSlot,
					"bindings":      `{"__default":{"source":"core/pattern-overrides"}}`,
				},
			}
			btnBlk := ContentBlock{
				ID:   "blk_" + ctaSlot,
				Type: "button",
				Text: ctaDefault,
				URL:  ctaURL,
				Attrs: map[string]string{
					"override_key":  ctaSlot,
					"metadata_name": ctaSlot,
					"bindings":      `{"__default":{"source":"core/pattern-overrides"}}`,
				},
			}
			if lockRemove {
				hBlk = WithBlockLock(hBlk, BlockLockSpec{Move: true, Remove: true})
				btnBlk = WithBlockLock(btnBlk, BlockLockSpec{Move: true, Remove: true})
			}

			_, err := p.SaveSyncedBlock(ctx, pr, SyncedBlockInput{
				Title:       title,
				Slug:        slug,
				Description: strings.TrimSpace(r.FormValue("description")),
				SyncStatus:  "synced",
				Blocks:      []ContentBlock{hBlk, btnBlk},
			})
			if err != nil {
				http.Redirect(w, r, target+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, target+"?flash="+url.QueryEscape("Created Synced Pattern with core/pattern-overrides slots."), http.StatusSeeOther)
			return true
		}
	}

	lctx := p.buildV5LayoutContext(r, pr, "appearance:pattern-overrides", "Pattern Overrides & Block Locks", csrfToken, flash, flashErr)
	body := p.renderWPPatternOverridesHTML(tid, csrfToken)
	writeHTML(w, http.StatusOK, renderShellHTML(lctx, body))
	return true
}

func (p *Panel) renderWPPatternOverridesHTML(tid, csrfToken string) string {
	cts := p.ContentTypesForTenant(tid)
	policies := p.ListPostTypeTemplateLockPolicies(tid)
	syncedBlocks := p.ListSyncedBlocks(tid, "")
	usageCounts := p.CountSyncedBlockUsages(tid)

	var b strings.Builder
	b.WriteString(`<div class="wrap rg-v37-pattern-overrides">`)
	b.WriteString(`<h1 class="wp-heading-inline">Synced Pattern Overrides &amp; Block Lock Governance</h1> `)
	fmt.Fprintf(&b, `<a href="%s/site-editor" class="page-title-action">Site Editor</a> `, html.EscapeString(p.prefix))
	fmt.Fprintf(&b, `<a href="%s/block-registry" class="page-title-action">Block Registry</a><hr class="wp-header-end">`, html.EscapeString(p.prefix))
	b.WriteString(`<p class="description">Manage WordPress 6.6+ <code>core/pattern-overrides</code> slot bindings across synced <code>wp_block</code> patterns and enforce container <code>templateLock</code> (<code>contentOnly</code>, <code>insert</code>, <code>all</code>) and per-block <code>lock</code> (<code>move</code>, <code>remove</code>) policies.</p>`)

	// Section 1: Post-Type `templateLock` Governance
	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-v37-tpllock-h"><div class="postbox-header"><h2 id="rg-v37-tpllock-h" class="hndle">Post-Type templateLock Policy</h2></div><div class="inside">`)
	fmt.Fprintf(&b, `<form method="post" action="%s/pattern-overrides" class="rg-v37-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="save_template_lock">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken))
	b.WriteString(`<div class="rg-v37-form-grid">`)
	b.WriteString(`<div class="rg-v37-field"><label for="v37-lock-pt">Post Type</label><span id="v37-lock-pt-hint" class="rg-v37-field-hint">Select a registered post type to govern.</span><select id="v37-lock-pt" name="post_type" aria-describedby="v37-lock-pt-hint">`)
	for _, ct := range cts {
		cur := policies[ct.Slug].TemplateLock
		suffix := ""
		if cur != "" {
			suffix = " [" + cur + "]"
		}
		fmt.Fprintf(&b, `<option value="%s">%s (%s)%s</option>`,
			html.EscapeString(ct.Slug), html.EscapeString(ct.Title), html.EscapeString(ct.Slug), html.EscapeString(suffix))
	}
	b.WriteString(`</select></div>`)

	b.WriteString(`<div class="rg-v37-field"><label for="v37-lock-mode">Template Lock Mode</label><span id="v37-lock-mode-hint" class="rg-v37-field-hint">contentOnly allows text/media/URL edits while freezing block layout.</span><select id="v37-lock-mode" name="template_lock" aria-describedby="v37-lock-mode-hint">`)
	b.WriteString(`<option value="">Unlocked (none)</option>`)
	b.WriteString(`<option value="contentOnly">contentOnly — Text, media &amp; links editable; structure locked</option>`)
	b.WriteString(`<option value="insert">insert — Reordering allowed; inserting/deleting blocks locked</option>`)
	b.WriteString(`<option value="all">all — Inserting, deleting &amp; reordering blocks locked</option>`)
	b.WriteString(`</select></div>`)
	b.WriteString(`</div>`)

	b.WriteString(`<p><label><input type="checkbox" name="enforce_for_admins" value="true"> Enforce strictly for Administrators too (require explicit policy unlock before structural edits)</label></p>`)
	b.WriteString(`<p class="submit"><button type="submit" class="button button-primary">Save templateLock Policy</button></p>`)
	b.WriteString(`</form></div></section>`)

	// Section 2: Create Synced Pattern with Overridable Slots (`validate-input-after-interaction`)
	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-v37-create-pat-h"><div class="postbox-header"><h2 id="rg-v37-create-pat-h" class="hndle">Create Synced Pattern with Overridable Slots</h2></div><div class="inside">`)
	fmt.Fprintf(&b, `<form method="post" action="%s/pattern-overrides" class="rg-v37-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="create_override_pattern">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken))
	b.WriteString(`<div class="rg-v37-form-grid">`)
	b.WriteString(`<div class="rg-v37-field"><label for="v37-pat-title">Pattern Title</label><span id="v37-pat-title-hint" class="rg-v37-field-hint">Human-readable name shown in the Block Inserter.</span><input type="text" id="v37-pat-title" name="title" required minlength="2" aria-invalid="false" aria-describedby="v37-pat-title-hint" data-error="v37-pat-title-err"><div id="v37-pat-title-err" class="rg-v37-error-msg"><span role="img" aria-label="Error">!</span> Enter a pattern title of at least 2 characters.</div></div>`)
	b.WriteString(`<div class="rg-v37-field"><label for="v37-pat-slug">Pattern Slug</label><span id="v37-pat-slug-hint" class="rg-v37-field-hint">Lowercase letters, digits, and hyphens (e.g. hero-banner).</span><input type="text" id="v37-pat-slug" name="slug" required pattern="[a-z0-9]+(-[a-z0-9]+)*" aria-invalid="false" aria-describedby="v37-pat-slug-hint" data-error="v37-pat-slug-err"><div id="v37-pat-slug-err" class="rg-v37-error-msg"><span role="img" aria-label="Error">!</span> Enter a lowercase hyphenated slug such as hero-banner.</div></div>`)
	b.WriteString(`<div class="rg-v37-field"><label for="v37-pat-hslot">Heading Override Slot Key</label><span id="v37-pat-hslot-hint" class="rg-v37-field-hint">Slot key bound to core/pattern-overrides.</span><input type="text" id="v37-pat-hslot" name="heading_slot" value="hero-heading" aria-describedby="v37-pat-hslot-hint"></div>`)
	b.WriteString(`<div class="rg-v37-field"><label for="v37-pat-hdef">Default Heading Copy</label><span id="v37-pat-hdef-hint" class="rg-v37-field-hint">Fallback text when an instance provides no override.</span><input type="text" id="v37-pat-hdef" name="heading_default" value="Independent Publishing Infrastructure" aria-describedby="v37-pat-hdef-hint"></div>`)
	b.WriteString(`<div class="rg-v37-field"><label for="v37-pat-cslot">Button Override Slot Key</label><span id="v37-pat-cslot-hint" class="rg-v37-field-hint">Allows overriding text and URL per instance.</span><input type="text" id="v37-pat-cslot" name="cta_slot" value="cta-button" aria-describedby="v37-pat-cslot-hint"></div>`)
	b.WriteString(`<div class="rg-v37-field"><label for="v37-pat-curl">Default Button URL</label><span id="v37-pat-curl-hint" class="rg-v37-field-hint">Relative /path or https:// destination.</span><input type="text" id="v37-pat-curl" name="cta_url" value="/about" aria-describedby="v37-pat-curl-hint"></div>`)
	b.WriteString(`</div>`)
	b.WriteString(`<p><label><input type="checkbox" name="lock_remove" value="true" checked> Lock inner pattern blocks against accidental removal and reordering (<code>lock: {"move":true,"remove":true}</code>)</label></p>`)
	b.WriteString(`<p class="submit"><button type="submit" class="button button-primary">Create Synced Override Pattern</button></p>`)
	b.WriteString(`</form></div></section>`)

	// Section 3: Non-Exclusive `<details>` Accordion Inspector (`accordion` guide: no headings inside `<summary>`, marker before label)
	b.WriteString(`<section class="postbox rg-v29-card rg-v37-accordion" aria-labelledby="rg-v37-patterns-h"><div class="postbox-header"><h2 id="rg-v37-patterns-h" class="hndle">Registered Synced Patterns &amp; Overridable Slots</h2></div><div class="inside">`)
	if len(syncedBlocks) == 0 {
		b.WriteString(`<p class="description">No synced patterns created yet. Create one above to expose named <code>core/pattern-overrides</code> slots.</p>`)
	} else {
		for i, sb := range syncedBlocks {
			slots := ListSyncedBlockOverridableSlots(sb)
			openAttr := ""
			if i == 0 {
				openAttr = " open"
			}
			fmt.Fprintf(&b, `<details%s><summary>%s — <code>%s</code> (%d slot(s), %d post usage(s))</summary>`,
				openAttr, html.EscapeString(sb.Title), html.EscapeString(sb.Slug), len(slots), usageCounts[sb.ID])
			b.WriteString(`<div class="rg-v37-details-panel">`)
			if sb.Description != "" {
				fmt.Fprintf(&b, `<p class="description">%s</p>`, html.EscapeString(sb.Description))
			}
			if len(slots) == 0 {
				b.WriteString(`<p class="description">This synced pattern has no overridable slots; all blocks render identically across instances.</p>`)
			} else {
				b.WriteString(`<ul>`)
				for _, sl := range slots {
					fmt.Fprintf(&b, `<li><code>%s</code> (%s) — overridable attributes: <code>%s</code> · default: %q</li>`,
						html.EscapeString(sl.Key), html.EscapeString(sl.BlockType), html.EscapeString(strings.Join(sl.AllowedAttrs, ", ")), sl.DefaultText)
				}
				b.WriteString(`</ul>`)
				sampleComment := fmt.Sprintf(`<!-- wp:block {"ref":%q,"content":{%q:{"text":"Custom Headline"}}} /-->`, sb.ID, slots[0].Key)
				fmt.Fprintf(&b, `<p class="description">Gutenberg instance syntax: <code>%s</code></p>`, html.EscapeString(sampleComment))
			}
			b.WriteString(`</div></details>`)
		}
	}
	b.WriteString(`</div></section></div>`)
	return b.String()
}

func (p *Panel) serveWPNetworkDomainsScreenHTTP(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken, flash, flashErr string) bool {
	if len(segs) != 1 || segs[0] != "network-domains" || p.cfg.DisableCMS {
		return false
	}
	ctx := r.Context()
	if err := p.requireNetworkSuperAdmin(pr); err != nil {
		writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
		return true
	}
	target := p.prefix + "/network-domains"

	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		if r.FormValue("_intent") == "update_site_domain_quota" {
			slug := Slugify(r.FormValue("site_slug"))
			primDom := normalizeDomainHostOnly(r.FormValue("domain"))
			aliases := normalizeDomainAliasSlice([]string{r.FormValue("domain_aliases")}, primDom)
			canRedir := r.FormValue("canonical_redirect") == "true"
			quotaMB, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("storage_quota_mb")))
			maxKB, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("max_upload_file_size_kb")))
			var themes, plugins []string
			if rawT := strings.TrimSpace(r.FormValue("allowed_themes")); rawT != "" {
				themes = uniqueNormalizedSlugs(strings.Split(rawT, ","))
			}
			if rawP := strings.TrimSpace(r.FormValue("allowed_plugins")); rawP != "" {
				plugins = uniqueNormalizedSlugs(strings.Split(rawP, ","))
			}
			_, err := p.UpdateNetworkSite(ctx, pr, slug, func(s *NetworkSite) {
				if primDom != "" {
					s.Domain = primDom
				}
				s.DomainAliases = aliases
				s.CanonicalRedirect = canRedir
				s.StorageQuotaMB = max(0, quotaMB)
				s.MaxUploadFileSizeKB = max(0, maxKB)
				s.AllowedThemes = themes
				s.AllowedPlugins = plugins
			})
			if err != nil {
				http.Redirect(w, r, target+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, target+"?flash="+url.QueryEscape("Updated Multisite domain mapping, storage quota, and allowlists."), http.StatusSeeOther)
			return true
		}
	}

	lctx := p.buildV5LayoutContext(r, pr, "network:domains", "Multisite Domains, Quotas & Allowlists", csrfToken, flash, flashErr)
	body := p.renderWPNetworkDomainsHTML(ctx, csrfToken)
	writeHTML(w, http.StatusOK, renderShellHTML(lctx, body))
	return true
}

func (p *Panel) renderWPNetworkDomainsHTML(ctx context.Context, csrfToken string) string {
	sites := p.ListNetworkSites()
	netCfg := p.GetNetworkSettings()

	var b strings.Builder
	b.WriteString(`<div class="wrap rg-v37-network-domains">`)
	b.WriteString(`<h1 class="wp-heading-inline">Multisite Domain Mapping, Storage Quotas &amp; Allowlists</h1> `)
	fmt.Fprintf(&b, `<a href="%s/network/sites" class="page-title-action">All Network Sites</a> `, html.EscapeString(p.prefix))
	fmt.Fprintf(&b, `<a href="%s/network/settings" class="page-title-action">Network Settings</a><hr class="wp-header-end">`, html.EscapeString(p.prefix))
	b.WriteString(`<p class="description">Map custom primary domains and 301/308 canonical alias domains to Multisite sub-sites, monitor per-site media quota utilization, and govern per-site theme &amp; plugin allowlists (also manageable via <code>/wp-json/wp/v2/sites</code> and <code>wp site domain</code>).</p>`)

	// Section 1: Responsive Data Table (`responsive-table` guide: tabindex="0" role="region" aria-labelledby, sticky thead + sticky tbody th, @container stacked layout)
	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-v37-table-sec-h"><div class="postbox-header"><h2 id="rg-v37-table-sec-h" class="hndle">Sub-Site Domain &amp; Quota Directory</h2></div><div class="inside">`)
	if len(sites) == 0 {
		b.WriteString(`<p class="description">No Multisite sub-sites provisioned yet. Create a sub-site under Network Sites or via <code>POST /wp-json/wp/v2/sites</code>.</p>`)
	} else {
		b.WriteString(`<div tabindex="0" role="region" aria-labelledby="rg-v37-sites-caption" class="rg-v37-table-wrapper">`)
		b.WriteString(`<table class="rg-v37-table"><caption id="rg-v37-sites-caption">Provisioned Multisite sub-sites, mapped domains, storage usage, and allowlists</caption>`)
		b.WriteString(`<thead><tr><th scope="col">Site</th><th scope="col">Primary Domain &amp; Path</th><th scope="col">Domain Aliases</th><th scope="col">Storage Quota</th><th scope="col">Allowed Themes / Plugins</th></tr></thead><tbody>`)
		for _, s := range sites {
			quotaMB := s.StorageQuotaMB
			if quotaMB <= 0 {
				quotaMB = netCfg.BlogUploadSpaceMB
			}
			usedB := p.SiteStorageUsageBytes(ctx, s.Slug)
			quotaBytes := int64(max(1, quotaMB)) * 1024 * 1024
			aliasText := "—"
			if len(s.DomainAliases) > 0 {
				aliasText = strings.Join(s.DomainAliases, ", ")
				if s.CanonicalRedirect {
					aliasText += " (301 canonical)"
				}
			}
			allowSummary := fmt.Sprintf("Themes: %d · Plugins: %d", len(s.AllowedThemes), len(s.AllowedPlugins))
			if len(s.AllowedThemes) == 0 && len(s.AllowedPlugins) == 0 {
				allowSummary = "Network defaults"
			}
			fmt.Fprintf(&b, `<tr><th scope="row">%s (<code>%s</code>)</th><td><code>%s%s</code></td><td>%s</td><td><progress class="rg-quota-progress" value="%d" max="%d"></progress><span class="description">%d B / %d MiB</span></td><td>%s</td></tr>`,
				html.EscapeString(s.Title), html.EscapeString(s.Slug),
				html.EscapeString(s.Domain), html.EscapeString(s.Path),
				html.EscapeString(aliasText),
				usedB, quotaBytes, usedB, quotaMB,
				html.EscapeString(allowSummary))
		}
		b.WriteString(`</tbody></table></div>`)
	}
	b.WriteString(`</div></section>`)

	// Section 2: Configure Domain Mapping, Quota & Allowlists (`validate-input-after-interaction`)
	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-v37-map-form-h"><div class="postbox-header"><h2 id="rg-v37-map-form-h" class="hndle">Configure Sub-Site Domain Mapping &amp; Allowlists</h2></div><div class="inside">`)
	fmt.Fprintf(&b, `<form method="post" action="%s/network-domains" class="rg-v37-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="update_site_domain_quota">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken))
	b.WriteString(`<div class="rg-v37-form-grid">`)
	b.WriteString(`<div class="rg-v37-field"><label for="v37-site-slug">Target Sub-Site</label><span id="v37-site-slug-hint" class="rg-v37-field-hint">Sub-site slug to update (e.g. docs or engineering).</span>`)
	if len(sites) > 0 {
		b.WriteString(`<select id="v37-site-slug" name="site_slug" aria-describedby="v37-site-slug-hint">`)
		for _, s := range sites {
			fmt.Fprintf(&b, `<option value="%s">%s (%s)</option>`, html.EscapeString(s.Slug), html.EscapeString(s.Title), html.EscapeString(s.Slug))
		}
		b.WriteString(`</select>`)
	} else {
		b.WriteString(`<input type="text" id="v37-site-slug" name="site_slug" required pattern="[a-z0-9]+(-[a-z0-9]+)*" aria-invalid="false" aria-describedby="v37-site-slug-hint" data-error="v37-site-slug-err"><div id="v37-site-slug-err" class="rg-v37-error-msg"><span role="img" aria-label="Error">!</span> Enter a valid lowercase sub-site slug.</div>`)
	}
	b.WriteString(`</div>`)

	b.WriteString(`<div class="rg-v37-field"><label for="v37-site-dom">Primary Custom Domain</label><span id="v37-site-dom-hint" class="rg-v37-field-hint">Hostname without scheme (e.g. docs.example.org).</span><input type="text" id="v37-site-dom" name="domain" required pattern="[a-zA-Z0-9.-]+" aria-invalid="false" aria-describedby="v37-site-dom-hint" data-error="v37-site-dom-err"><div id="v37-site-dom-err" class="rg-v37-error-msg"><span role="img" aria-label="Error">!</span> Enter a valid hostname using letters, digits, dots, or hyphens.</div></div>`)
	b.WriteString(`<div class="rg-v37-field"><label for="v37-site-aliases">Alias Domains (comma-separated)</label><span id="v37-site-aliases-hint" class="rg-v37-field-hint">Optional secondary hostnames (e.g. www.docs.example.org).</span><input type="text" id="v37-site-aliases" name="domain_aliases" aria-describedby="v37-site-aliases-hint"></div>`)
	b.WriteString(`<div class="rg-v37-field"><label for="v37-site-quota">Storage Quota (MiB, 0 = Network Default)</label><span id="v37-site-quota-hint" class="rg-v37-field-hint">Overrides Network Settings BlogUploadSpaceMB for this site.</span><input type="number" id="v37-site-quota" name="storage_quota_mb" min="0" value="0" aria-describedby="v37-site-quota-hint"></div>`)
	b.WriteString(`<div class="rg-v37-field"><label for="v37-site-themes">Allowed Themes (comma-separated slugs)</label><span id="v37-site-themes-hint" class="rg-v37-field-hint">Site-specific theme grants alongside Network-Enabled themes.</span><input type="text" id="v37-site-themes" name="allowed_themes" aria-describedby="v37-site-themes-hint"></div>`)
	b.WriteString(`<div class="rg-v37-field"><label for="v37-site-plugins">Allowed Plugins (comma-separated slugs)</label><span id="v37-site-plugins-hint" class="rg-v37-field-hint">When non-empty, restricts non-Super-Admin plugin activation on this site.</span><input type="text" id="v37-site-plugins" name="allowed_plugins" aria-describedby="v37-site-plugins-hint"></div>`)
	b.WriteString(`</div>`)
	b.WriteString(`<p><label><input type="checkbox" name="canonical_redirect" value="true" checked> Redirect alias domains to the Primary Custom Domain with <code>301 Moved Permanently</code> / <code>308 Permanent Redirect</code></label></p>`)
	b.WriteString(`<p class="submit"><button type="submit" class="button button-primary">Save Site Domain, Quota &amp; Allowlists</button></p>`)
	b.WriteString(`</form></div></section></div>`)
	return b.String()
}
