package admin

import (
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// ============================================================================
// V38 Strict-CSP Admin UI & HTTP Handler (`0` inline styles, `0` inline JS)
// `/admin/post-meta-registry` (`Custom Fields -> Post Meta Registry`)
// ============================================================================

func (p *Panel) serveWPPostMetaRegistryScreenHTTP(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken, flash, flashErr string) bool {
	if len(segs) != 1 || segs[0] != "post-meta-registry" || p.cfg.DisableCMS {
		return false
	}
	ctx := r.Context()
	if err := p.checkCapability(ctx, pr, "acf.meta_registry", "acf", "manage_options"); err != nil {
		writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
		return true
	}
	tid := effectiveTenantID(pr, true)
	target := p.prefix + "/post-meta-registry"

	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		if r.FormValue("_intent") == "register_rest_meta" {
			var schema MetaValueSchema
			if rawEnum := strings.TrimSpace(r.FormValue("enum_values")); rawEnum != "" {
				for _, part := range strings.Split(rawEnum, ",") {
					if v := strings.TrimSpace(part); v != "" {
						schema.Enum = append(schema.Enum, v)
					}
				}
			}
			if minStr := strings.TrimSpace(r.FormValue("minimum")); minStr != "" {
				if f, err := strconv.ParseFloat(minStr, 64); err == nil {
					schema.Minimum = &f
				}
			}
			if maxStr := strings.TrimSpace(r.FormValue("maximum")); maxStr != "" {
				if f, err := strconv.ParseFloat(maxStr, 64); err == nil {
					schema.Maximum = &f
				}
			}
			schema.MaxLength, _ = strconv.Atoi(strings.TrimSpace(r.FormValue("max_length")))
			schema.Pattern = strings.TrimSpace(r.FormValue("pattern"))
			schema.Format = strings.TrimSpace(r.FormValue("format"))

			var defVal any
			rawDef := strings.TrimSpace(r.FormValue("default_value"))
			valType := firstNonEmpty(strings.TrimSpace(r.FormValue("type")), "string")
			if rawDef != "" {
				switch valType {
				case "integer":
					if n, err := strconv.Atoi(rawDef); err == nil {
						defVal = n
					}
				case "number":
					if f, err := strconv.ParseFloat(rawDef, 64); err == nil {
						defVal = f
					}
				case "boolean":
					defVal = rawDef == "true" || rawDef == "1"
				default:
					defVal = rawDef
				}
			}

			spec := RegisteredMetaSpec{
				ObjectType:       r.FormValue("object_type"),
				ObjectSubtype:    r.FormValue("object_subtype"),
				MetaKey:          r.FormValue("meta_key"),
				Type:             valType,
				Description:      strings.TrimSpace(r.FormValue("description")),
				Single:           true,
				Default:          defVal,
				ShowInREST:       r.FormValue("show_in_rest") == "true",
				RevisionsEnabled: r.FormValue("revisions_enabled") == "true",
				Schema:           schema,
				AuthCapability:   strings.TrimSpace(r.FormValue("auth_capability")),
			}
			if _, err := p.SavePersistedMetaRegistration(ctx, pr, spec); err != nil {
				http.Redirect(w, r, target+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, target+"?flash="+url.QueryEscape("Registered REST object meta schema & Block Bindings contract."), http.StatusSeeOther)
			return true
		}
	}

	objFilter := strings.TrimSpace(r.URL.Query().Get("object_type"))
	searchQ := strings.TrimSpace(r.URL.Query().Get("q"))
	lctx := p.buildV5LayoutContext(r, pr, "acf:post-meta-registry", "Post Meta Registry & REST Schemas", csrfToken, flash, flashErr)
	body := p.renderWPPostMetaRegistryHTML(tid, objFilter, searchQ, csrfToken)
	writeHTML(w, http.StatusOK, renderShellHTML(lctx, body))
	return true
}

func (p *Panel) renderWPPostMetaRegistryHTML(tid, objFilter, searchQ, csrfToken string) string {
	allSpecs := p.ListRegisteredMeta(tid, objFilter, "")
	imgSizes := p.ListImageSizes(tid)
	cronState := p.GetCronLeaseState(tid)

	var filtered []RegisteredMetaSpec
	lowQ := strings.ToLower(searchQ)
	for _, sp := range allSpecs {
		if lowQ != "" && !strings.Contains(strings.ToLower(sp.MetaKey+" "+sp.Description+" "+sp.ObjectSubtype), lowQ) {
			continue
		}
		filtered = append(filtered, sp)
	}

	var b strings.Builder
	b.WriteString(`<div class="wrap rg-v38-meta-registry">`)
	b.WriteString(`<h1 class="wp-heading-inline">Post Meta Registry, REST JSON Schemas &amp; Block Bindings</h1> `)
	fmt.Fprintf(&b, `<a href="%s/acf/field-groups" class="page-title-action">Field Groups</a> `, html.EscapeString(p.prefix))
	fmt.Fprintf(&b, `<a href="%s/tools/regenerate-thumbnails" class="page-title-action">Media Subsizes (%d)</a> `, html.EscapeString(p.prefix), len(imgSizes))
	fmt.Fprintf(&b, `<a href="%s/tools/cron" class="page-title-action">WP-Cron (locked: %v)</a><hr class="wp-header-end">`, html.EscapeString(p.prefix), cronState.Locked)
	b.WriteString(`<p class="description">Register WordPress <code>register_meta</code> definitions exposed in <code>/wp-json/wp/v2/*</code> <code>meta</code> payloads with JSON Schema validation, protected <code>_meta</code> capability guards, and bidirectional <code>core/post-meta</code> Block Bindings.</p>`)

	// Native `<search>` landmark (`html` guide: `<search>` eliminates redundant `role="search"`)
	b.WriteString(`<search class="rg-v38-search-bar">`)
	fmt.Fprintf(&b, `<form method="get" action="%s/post-meta-registry" class="rg-v38-filter-form">`, html.EscapeString(p.prefix))
	b.WriteString(`<label for="v38-meta-q">Filter meta keys:</label> `)
	fmt.Fprintf(&b, `<input type="search" id="v38-meta-q" name="q" value="%s" placeholder="e.g. reading_time or _embargo"> `, html.EscapeString(searchQ))
	b.WriteString(`<label for="v38-meta-obj">Object Type:</label> <select id="v38-meta-obj" name="object_type">`)
	for _, opt := range [][2]string{{"", "All Object Types"}, {"post", "Post / Page / CPT"}, {"term", "Taxonomy Term"}, {"comment", "Comment"}, {"user", "User"}} {
		sel := ""
		if objFilter == opt[0] {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(opt[0]), sel, html.EscapeString(opt[1]))
	}
	b.WriteString(`</select> <button type="submit" class="button">Filter</button></form></search>`)

	// Section 1: Fixed-Layout Meta Registry Table (`single-line-overflow`: `table-layout: fixed`, `overflow: hidden` scroll-reveal on `.rg-v38-trunc-label > span`)
	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-v38-list-h"><div class="postbox-header"><h2 id="rg-v38-list-h" class="hndle">Registered Meta Fields &amp; JSON Schemas</h2></div><div class="inside">`)
	if len(filtered) == 0 {
		b.WriteString(`<p class="description">No matching <code>register_meta</code> entries found. Register a field below or via <code>Panel.RegisterMeta</code>.</p>`)
	} else {
		b.WriteString(`<div tabindex="0" role="region" aria-labelledby="rg-v38-meta-cap" class="rg-v37-table-wrapper">`)
		b.WriteString(`<table class="rg-v38-fixed-table"><caption id="rg-v38-meta-cap">Registered show_in_rest meta schemas and capability guards</caption>`)
		b.WriteString(`<thead><tr><th scope="col">Meta Key</th><th scope="col">Scope</th><th scope="col">Type &amp; Constraints</th><th scope="col">REST &amp; Auth Guard</th></tr></thead><tbody>`)
		for _, sp := range filtered {
			scope := sp.ObjectType
			if sp.ObjectSubtype != "" {
				scope += ":" + sp.ObjectSubtype
			}
			var constraints []string
			constraints = append(constraints, sp.Type)
			if len(sp.Schema.Enum) > 0 {
				constraints = append(constraints, "enum=["+strings.Join(sp.Schema.Enum, "|")+"]")
			}
			if sp.Schema.Minimum != nil {
				constraints = append(constraints, fmt.Sprintf("min=%v", *sp.Schema.Minimum))
			}
			if sp.Schema.Maximum != nil {
				constraints = append(constraints, fmt.Sprintf("max=%v", *sp.Schema.Maximum))
			}
			if sp.Schema.Format != "" {
				constraints = append(constraints, "format="+sp.Schema.Format)
			}
			if sp.Description != "" {
				constraints = append(constraints, sp.Description)
			}
			guard := fmt.Sprintf("show_in_rest=%v", sp.ShowInREST)
			if sp.AuthCapability != "" {
				guard += " · cap=" + sp.AuthCapability
			} else if strings.HasPrefix(sp.MetaKey, "_") {
				guard += " · protected(_meta)"
			}
			if sp.RevisionsEnabled {
				guard += " · revisions"
			}
			fmt.Fprintf(&b, `<tr><th scope="row"><div class="rg-v38-trunc-label" tabindex="0"><span><code>%s</code></span></div></th><td><code>%s</code></td><td><div class="rg-v38-trunc-label" tabindex="0"><span>%s</span></div></td><td>%s</td></tr>`,
				html.EscapeString(sp.MetaKey),
				html.EscapeString(scope),
				html.EscapeString(strings.Join(constraints, " · ")),
				html.EscapeString(guard))
		}
		b.WriteString(`</tbody></table></div>`)

		// Accessible scrollable JSON Schema preview (`html` guide: `<pre role="region" aria-labelledby="..." tabindex="0"><code class="language-json">`)
		sampleJSON, _ := json.MarshalIndent(filtered[0], "", "  ")
		b.WriteString(`<figure class="rg-v38-code-figure"><figcaption id="rg-v38-schema-cap">Active REST JSON Schema Preview (first entry):</figcaption>`)
		fmt.Fprintf(&b, `<pre role="region" aria-labelledby="rg-v38-schema-cap" tabindex="0" class="rg-v38-code-pre"><code class="language-json">%s</code></pre></figure>`,
			html.EscapeString(string(sampleJSON)))
	}
	b.WriteString(`</div></section>`)

	// Section 2: Register New `show_in_rest` Meta Field (`validate-input-after-interaction`)
	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-v38-form-h"><div class="postbox-header"><h2 id="rg-v38-form-h" class="hndle">Register New Meta Key &amp; Schema</h2></div><div class="inside">`)
	fmt.Fprintf(&b, `<form method="post" action="%s/post-meta-registry" class="rg-v37-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="register_rest_meta">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken))
	b.WriteString(`<div class="rg-v37-form-grid">`)
	b.WriteString(`<div class="rg-v37-field"><label for="v38-m-key">Meta Key</label><span id="v38-m-key-hint" class="rg-v37-field-hint">Prefix with _ for protected meta (e.g. reading_difficulty or _embargo_tier).</span><input type="text" id="v38-m-key" name="meta_key" required pattern="[a-zA-Z0-9_:-]+" aria-invalid="false" aria-describedby="v38-m-key-hint" data-error="v38-m-key-err"><div id="v38-m-key-err" class="rg-v37-error-msg"><span role="img" aria-label="Error">!</span> Enter a meta key using letters, numbers, underscores, or hyphens.</div></div>`)
	b.WriteString(`<div class="rg-v37-field"><label for="v38-m-obj">Object Type</label><span id="v38-m-obj-hint" class="rg-v37-field-hint">Target WordPress REST entity family.</span><select id="v38-m-obj" name="object_type" aria-describedby="v38-m-obj-hint"><option value="post">post (Posts, Pages &amp; CPTs)</option><option value="term">term (Categories &amp; Taxonomies)</option><option value="comment">comment (Comments)</option><option value="user">user (Users)</option></select></div>`)
	b.WriteString(`<div class="rg-v37-field"><label for="v38-m-sub">Object Subtype (optional)</label><span id="v38-m-sub-hint" class="rg-v37-field-hint">Leave blank for all subtypes, or enter e.g. post, page, category.</span><input type="text" id="v38-m-sub" name="object_subtype" aria-describedby="v38-m-sub-hint"></div>`)
	b.WriteString(`<div class="rg-v37-field"><label for="v38-m-type">JSON Schema Type</label><span id="v38-m-type-hint" class="rg-v37-field-hint">Enforced on incoming REST POST/PATCH meta payloads.</span><select id="v38-m-type" name="type" aria-describedby="v38-m-type-hint"><option value="string">string</option><option value="integer">integer</option><option value="number">number</option><option value="boolean">boolean</option><option value="array">array</option><option value="object">object</option></select></div>`)
	b.WriteString(`<div class="rg-v37-field"><label for="v38-m-enum">Allowed Enum Values (comma-separated)</label><span id="v38-m-enum-hint" class="rg-v37-field-hint">Optional string allowlist (e.g. beginner, intermediate, advanced).</span><input type="text" id="v38-m-enum" name="enum_values" aria-describedby="v38-m-enum-hint"></div>`)
	b.WriteString(`<div class="rg-v37-field"><label for="v38-m-cap">Auth Capability Guard (optional)</label><span id="v38-m-cap-hint" class="rg-v37-field-hint">Required capability to mutate this key over REST (e.g. manage_options).</span><input type="text" id="v38-m-cap" name="auth_capability" aria-describedby="v38-m-cap-hint"></div>`)
	b.WriteString(`<div class="rg-v37-field"><label for="v38-m-def">Default Value</label><span id="v38-m-def-hint" class="rg-v37-field-hint">Returned in REST meta when unset on an item.</span><input type="text" id="v38-m-def" name="default_value" aria-describedby="v38-m-def-hint"></div>`)
	b.WriteString(`<div class="rg-v37-field"><label for="v38-m-desc">Description</label><span id="v38-m-desc-hint" class="rg-v37-field-hint">Documented in REST schema discovery.</span><input type="text" id="v38-m-desc" name="description" aria-describedby="v38-m-desc-hint"></div>`)
	b.WriteString(`</div>`)
	b.WriteString(`<p><label><input type="checkbox" name="show_in_rest" value="true" checked> Expose in WordPress REST API (<code>show_in_rest: true</code>) &amp; bindable via <code>core/post-meta</code></label></p>`)
	b.WriteString(`<p><label><input type="checkbox" name="revisions_enabled" value="true"> Track meta changes across post revisions (<code>revisions_enabled: true</code>)</label></p>`)
	b.WriteString(`<p class="submit"><button type="submit" class="button button-primary">Register Meta Schema</button></p>`)
	b.WriteString(`</form></div></section></div>`)
	return b.String()
}
