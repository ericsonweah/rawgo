package admin

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// --- V7 Form Input Extraction (Block Editor + Classic Editor + Options Pages) ---

func (p *Panel) extractCMSFormInputV7(r *http.Request, pr *Principal, tenantID string, ct ContentTypeSpec) (ContentInput, error) {
	in, err := extractCMSFormInputV5(r, ct)
	if err != nil {
		return in, err
	}
	if in.Fields == nil {
		in.Fields = make(map[string]any)
	}
	mctx := FieldGroupMatchContext{
		TenantID:   tenantID,
		PostType:   ct.Slug,
		PostStatus: string(in.Status),
		TermIDs:    in.TermIDs,
		Principal:  pr,
	}
	groups := append(p.MatchFieldGroups(mctx), p.metaBoxFieldGroupsForContext("cms:"+ct.Slug, mctx)...)
	acfVals := extractACFFormValues(r, groups)
	for k, v := range acfVals {
		in.Fields[k] = v
	}
	// Page Attributes Template chooser (`layout_template`)
	if _, hasTpl := r.Form["layout_template"]; hasTpl {
		in.Fields["layout_template"] = strings.TrimSpace(r.FormValue("layout_template"))
	}
	// WordPress `postcustom` Custom Fields meta box (`custom_meta_key[]`, `custom_meta_value[]`, `custom_meta_delete[]`, `new_meta_key`, `new_meta_value`)
	customKeys := r.Form["custom_meta_key"]
	customVals := r.Form["custom_meta_value"]
	delSet := make(map[string]bool)
	for _, dk := range r.Form["custom_meta_delete"] {
		if clean := strings.TrimSpace(dk); clean != "" {
			delSet[clean] = true
			in.DeleteFieldKeys = append(in.DeleteFieldKeys, clean)
		}
	}
	for idx, rawKey := range customKeys {
		k := strings.TrimSpace(rawKey)
		if k == "" || strings.HasPrefix(k, "_") || delSet[k] {
			continue
		}
		val := ""
		if idx < len(customVals) {
			val = customVals[idx]
		}
		in.Fields[k] = val
	}
	if newKey := strings.TrimSpace(r.FormValue("new_meta_key")); newKey != "" && !strings.HasPrefix(newKey, "_") {
		in.Fields[newKey] = r.FormValue("new_meta_value")
	}
	// Optional comma-separated quick tag entry (`new_tag_names`)
	if rawNewTags := strings.TrimSpace(r.FormValue("new_tag_names")); rawNewTags != "" {
		existingTags := p.ListTerms(tenantID, "tag")
		bySlug := make(map[string]string, len(existingTags))
		for _, tm := range existingTags {
			bySlug[Slugify(tm.Slug)] = tm.ID
		}
		for _, part := range strings.Split(rawNewTags, ",") {
			tName := strings.TrimSpace(part)
			tSlug := Slugify(tName)
			if tSlug == "" {
				continue
			}
			if tidExisting, ok := bySlug[tSlug]; ok {
				if !slices.Contains(in.TermIDs, tidExisting) {
					in.TermIDs = append(in.TermIDs, tidExisting)
				}
			} else if createdTag, cErr := p.CreateTerm(r.Context(), pr, "tag", tName, tSlug, "", ""); cErr == nil {
				bySlug[tSlug] = createdTag.ID
				in.TermIDs = append(in.TermIDs, createdTag.ID)
			}
		}
	}
	return in, nil
}

// extractACFFormValues parses structured ACF Pro field inputs from HTML POST forms,
// supporting both the live-serialized `_acf_payload_json` JSON payload AND progressive
// no-JS HTML form controls (`acf[name]`, `acf_multi[name]`, `acf_link[name][url]`, `acf_group[grp][sub]`, `acf_json[name]`).
func extractACFFormValues(r *http.Request, groups []FieldGroupSpec) map[string]any {
	_ = r.ParseForm()
	out := make(map[string]any)

	if rawPayload := strings.TrimSpace(r.FormValue("_acf_payload_json")); rawPayload != "" && strings.HasPrefix(rawPayload, "{") {
		var parsed map[string]any
		if json.Unmarshal([]byte(rawPayload), &parsed) == nil && parsed != nil {
			for k, v := range parsed {
				out[k] = v
			}
		}
	}

	for _, fg := range groups {
		for _, f := range fg.Fields {
			if IsLayoutOnlyFieldType(f.Type) {
				continue
			}
			if extractV11SpecialACFFormValue(r, f, out) {
				continue
			}
			switch f.Type {
			case ACFRepeater, ACFFlexibleContent:
				if rawJ, has := r.Form["acf_json["+f.Name+"]"]; has && len(rawJ) > 0 && strings.TrimSpace(rawJ[0]) != "" {
					var rows []map[string]any
					if json.Unmarshal([]byte(rawJ[0]), &rows) == nil {
						out[f.Name] = rows
					}
				}
			case ACFGroup:
				grpMap := decodeMapAny(out[f.Name])
				foundAny := false
				for _, sf := range f.SubFields {
					key := fmt.Sprintf("acf_group[%s][%s]", f.Name, sf.Name)
					if sf.Type == ACFTrueFalse {
						if _, hasMarker := r.Form[key+"_present"]; hasMarker {
							grpMap[sf.Name] = r.FormValue(key) == "1" || r.FormValue(key) == "true" || r.FormValue(key) == "on"
							foundAny = true
						}
					} else if vals, has := r.Form[key]; has && len(vals) > 0 {
						grpMap[sf.Name] = vals[0]
						foundAny = true
					}
				}
				if foundAny {
					out[f.Name] = grpMap
				}
			case ACFLink:
				uKey := fmt.Sprintf("acf_link[%s][url]", f.Name)
				tKey := fmt.Sprintf("acf_link[%s][title]", f.Name)
				gKey := fmt.Sprintf("acf_link[%s][target]", f.Name)
				if _, has := r.Form[uKey]; has {
					out[f.Name] = map[string]any{
						"url":    r.FormValue(uKey),
						"title":  r.FormValue(tKey),
						"target": r.FormValue(gKey),
					}
				}
			case ACFGallery, ACFMultiSelect, ACFCheckbox, ACFRelationship:
				mKey := "acf_multi[" + f.Name + "]"
				jKey := "acf_json[" + f.Name + "]"
				if vals, hasM := r.Form[mKey]; hasM {
					var clean []string
					for _, v := range vals {
						if s := strings.TrimSpace(v); s != "" {
							clean = append(clean, s)
						}
					}
					out[f.Name] = clean
				} else if rawJ, hasJ := r.Form[jKey]; hasJ && len(rawJ) > 0 {
					out[f.Name] = decodeStringSlice(rawJ[0])
				} else if _, hasMarker := r.Form["acf_present["+f.Name+"]"]; hasMarker {
					if _, already := out[f.Name]; !already {
						out[f.Name] = []string{}
					}
				}
				if f.Type == ACFRelationship && len(f.PivotSubFields) > 0 {
					pivMap := make(map[string]map[string]any)
					if rawPivJ, hasPivJ := r.Form["acf_json["+f.Name+"_pivots]"]; hasPivJ && len(rawPivJ) > 0 && strings.TrimSpace(rawPivJ[0]) != "" {
						_ = json.Unmarshal([]byte(rawPivJ[0]), &pivMap)
					}
					prefix := "acf_pivot[" + f.Name + "]["
					for formK, formVals := range r.Form {
						if !strings.HasPrefix(formK, prefix) || len(formVals) == 0 {
							continue
						}
						rest := strings.TrimPrefix(formK, prefix)
						parts := strings.SplitN(rest, "][", 2)
						if len(parts) != 2 {
							continue
						}
						targetID := parts[0]
						subName := strings.TrimSuffix(parts[1], "]")
						if pivMap[targetID] == nil {
							pivMap[targetID] = make(map[string]any)
						}
						pivMap[targetID][subName] = formVals[0]
					}
					if len(pivMap) > 0 {
						out[f.Name+"_pivots"] = pivMap
					}
				}
			case ACFTrueFalse:
				sKey := "acf[" + f.Name + "]"
				if _, hasMarker := r.Form["acf_present["+f.Name+"]"]; hasMarker {
					v := r.FormValue(sKey)
					out[f.Name] = v == "1" || v == "true" || v == "on"
				}
			default:
				if f.Type == ACFTaxonomy && f.Multiple {
					if vals, hasM := r.Form["acf_multi["+f.Name+"]"]; hasM {
						out[f.Name] = vals
						continue
					}
				}
				sKey := "acf[" + f.Name + "]"
				if vals, has := r.Form[sKey]; has && len(vals) > 0 {
					out[f.Name] = vals[0]
				}
			}
		}
	}
	return out
}

// --- V7 JSON REST API Endpoints (/admin/api/acf/*) ---

func (p *Panel) serveV7APIRoutes(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string) bool {
	if p.cfg.DisableCMS || len(segs) == 0 || segs[0] != "acf" {
		return false
	}
	ctx := r.Context()
	tid := effectiveTenantID(pr, true)
	sub := segs[1:]
	if len(sub) == 0 {
		return false
	}

	switch sub[0] {
	case "post-types":
		if len(sub) == 1 && r.Method == http.MethodGet {
			writeJSON(w, http.StatusOK, map[string]any{"post_types": p.ContentTypes()})
			return true
		}
		if len(sub) == 1 && r.Method == http.MethodPost {
			r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
			var spec ContentTypeSpec
			if err := json.NewDecoder(r.Body).Decode(&spec); err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return true
			}
			saved, err := p.SaveDynamicContentType(ctx, pr, spec)
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusCreated, map[string]any{"post_type": saved})
			return true
		}
		if len(sub) == 2 && r.Method == http.MethodDelete {
			if err := p.DeleteDynamicContentType(ctx, pr, sub[1]); err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "slug": sub[1]})
			return true
		}

	case "taxonomies":
		if len(sub) == 1 && r.Method == http.MethodGet {
			writeJSON(w, http.StatusOK, map[string]any{"taxonomies": p.Taxonomies()})
			return true
		}
		if len(sub) == 1 && r.Method == http.MethodPost {
			r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
			var spec TaxonomySpec
			if err := json.NewDecoder(r.Body).Decode(&spec); err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return true
			}
			saved, err := p.SaveDynamicTaxonomy(ctx, pr, spec)
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusCreated, map[string]any{"taxonomy": saved})
			return true
		}
		if len(sub) == 2 && r.Method == http.MethodDelete {
			if err := p.DeleteDynamicTaxonomy(ctx, pr, sub[1]); err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "slug": sub[1]})
			return true
		}

	case "field-groups":
		if len(sub) == 1 && r.Method == http.MethodGet {
			writeJSON(w, http.StatusOK, map[string]any{"field_groups": p.FieldGroups(tid)})
			return true
		}
		if len(sub) == 1 && r.Method == http.MethodPost {
			r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
			var spec FieldGroupSpec
			if err := json.NewDecoder(r.Body).Decode(&spec); err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return true
			}
			saved, err := p.SaveFieldGroup(ctx, pr, spec, r.URL.Query().Get("note"))
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusCreated, map[string]any{"field_group": saved})
			return true
		}
		if len(sub) == 2 {
			slug := sub[1]
			switch r.Method {
			case http.MethodGet:
				fg, ok := p.GetFieldGroup(tid, slug)
				if !ok {
					writeJSONError(w, http.StatusNotFound, "NOT_FOUND", "field group not found", nil)
					return true
				}
				writeJSON(w, http.StatusOK, map[string]any{
					"field_group": fg,
					"revisions":   p.FieldGroupRevisions(tid, fg.Slug),
				})
				return true
			case http.MethodPut, http.MethodPost:
				r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
				var spec FieldGroupSpec
				if err := json.NewDecoder(r.Body).Decode(&spec); err != nil {
					writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
					return true
				}
				spec.Slug = slug
				saved, err := p.SaveFieldGroup(ctx, pr, spec, r.URL.Query().Get("note"))
				if err != nil {
					writeDomainError(w, err)
					return true
				}
				writeJSON(w, http.StatusOK, map[string]any{"field_group": saved})
				return true
			case http.MethodDelete:
				if err := p.DeleteFieldGroup(ctx, pr, slug); err != nil {
					writeDomainError(w, err)
					return true
				}
				writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "slug": slug})
				return true
			}
		}
		if len(sub) == 3 && sub[2] == "rollback" && r.Method == http.MethodPost {
			body, err := decodeJSONMap(w, r, p.maxReqBytes)
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return true
			}
			ver, _ := strconv.Atoi(strOrEmpty(body["version"]))
			restored, err := p.RollbackFieldGroupRevision(ctx, pr, sub[1], ver)
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"field_group": restored})
			return true
		}

	case "options-pages":
		if len(sub) == 1 && r.Method == http.MethodGet {
			writeJSON(w, http.StatusOK, map[string]any{"options_pages": p.OptionsPages(tid)})
			return true
		}
		if len(sub) == 1 && r.Method == http.MethodPost {
			r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
			var spec OptionsPageSpec
			if err := json.NewDecoder(r.Body).Decode(&spec); err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return true
			}
			saved, err := p.SaveOptionsPage(ctx, pr, spec)
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusCreated, map[string]any{"options_page": saved})
			return true
		}
		if len(sub) == 2 && r.Method == http.MethodDelete {
			if err := p.DeleteOptionsPage(ctx, pr, sub[1]); err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "slug": sub[1]})
			return true
		}

	case "options":
		if len(sub) == 2 {
			slug := sub[1]
			if r.Method == http.MethodGet {
				opSpec, ok := p.GetOptionsPage(tid, slug)
				if !ok {
					writeJSONError(w, http.StatusNotFound, "NOT_FOUND", "options page not found", nil)
					return true
				}
				writeJSON(w, http.StatusOK, map[string]any{
					"options_page": opSpec,
					"values":       p.GetOptionsValues(tid, opSpec.Slug),
				})
				return true
			}
			if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch {
				body, err := decodeJSONMap(w, r, p.maxReqBytes)
				if err != nil {
					writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
					return true
				}
				saved, err := p.SaveOptionsValues(ctx, pr, slug, body)
				if err != nil {
					writeDomainError(w, err)
					return true
				}
				writeJSON(w, http.StatusOK, map[string]any{"slug": slug, "values": saved})
				return true
			}
		}

	case "schema-export":
		if r.Method == http.MethodGet {
			if err := p.checkCapability(ctx, pr, "acf.schema.export", "acf:tools", "manage_options"); err != nil {
				writeDomainError(w, err)
				return true
			}
			raw, err := p.ExportACFSchemaBundle(tid)
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("Content-Disposition", `attachment; filename="rawgo-acf-cpt-schema.json"`)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(raw)
			return true
		}

	case "schema-import":
		if r.Method == http.MethodPost {
			r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
			raw, err := io.ReadAll(r.Body)
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, "READ_ERROR", err.Error(), nil)
				return true
			}
			count, err := p.ImportACFSchemaBundle(ctx, pr, raw)
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"imported_count": count})
			return true
		}

	case "local-json":
		if r.Method == http.MethodGet {
			items, err := p.InspectACFLocalJSON(tid, r.URL.Query().Get("dir"))
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"items": items, "dir": p.resolveACFJSONDir(r.URL.Query().Get("dir"))})
			return true
		}
		if r.Method == http.MethodPost {
			body, _ := decodeJSONMap(w, r, p.maxReqBytes)
			dir := strOrEmpty(body["dir"])
			direction := strOrEmpty(body["direction"])
			if direction == "" {
				direction = "export"
			}
			n, err := p.SyncACFLocalJSON(ctx, pr, dir, direction)
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"synced_count": n, "direction": direction})
			return true
		}

	case "go-types":
		if r.Method == http.MethodGet {
			pkg := r.URL.Query().Get("package")
			grp := r.URL.Query().Get("group")
			code := p.GenerateACFGoStructs(pkg, tid, grp)
			if r.URL.Query().Get("download") == "1" {
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				w.Header().Set("Content-Disposition", `attachment; filename="acf_types_gen.go"`)
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, code)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"code": code})
			return true
		}
	}
	return false
}

// --- V7 wp-admin HTML Routes (/admin/acf/* and /admin/options/*) ---

func (p *Panel) serveV7HTMLRoutes(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken, flash, flashErr string) bool {
	if p.cfg.DisableCMS || len(segs) == 0 {
		return false
	}
	ctx := r.Context()
	tid := effectiveTenantID(pr, true)

	// 1. Structured Options Page Screen: /admin/options/{slug}
	if segs[0] == "options" && len(segs) == 2 {
		opSpec, ok := p.GetOptionsPage(tid, segs[1])
		if !ok {
			http.NotFound(w, r)
			return true
		}
		reqCap := opSpec.Capability
		if reqCap == "" {
			reqCap = "manage_options"
		}
		if err := p.checkCapability(ctx, pr, "options_page.view", "options:"+opSpec.Slug, reqCap); err != nil {
			writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
			return true
		}
		groups := p.MatchFieldGroups(FieldGroupMatchContext{
			TenantID:    tid,
			OptionsPage: opSpec.Slug,
			Principal:   pr,
		})
		media, _ := p.media.List(ctx, tid, "")
		terms := p.listTerms(tid, "")
		allContent := p.ListContent(tid, "", "", "")
		var authors []UserAccount
		p.cms.mu.RLock()
		for _, u := range p.cms.Users {
			if tid == "" || u.TenantID == "" || u.TenantID == tid {
				authors = append(authors, u.PublicView())
			}
		}
		p.cms.mu.RUnlock()

		if r.Method == http.MethodPost {
			rawMap := extractACFFormValues(r, groups)
			saved, err := p.SaveOptionsValues(ctx, pr, opSpec.Slug, rawMap)
			if err != nil {
				var verr *ValidationError
				if errors.As(err, &verr) {
					curVals := p.GetOptionsValues(tid, opSpec.Slug)
					for k, v := range rawMap {
						curVals[k] = v
					}
					lctx := p.buildV5LayoutContext(r, pr, "options:"+opSpec.Slug, opSpec.PageTitle, csrfToken, "", "Please fix the highlighted validation errors.")
					writeHTML(w, http.StatusUnprocessableEntity, renderShellHTML(lctx, renderACFOptionsPageViewBody(p.prefix, opSpec, groups, curVals, verr, pr, media, terms, allContent, authors, csrfToken)))
					return true
				}
				writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
				return true
			}
			_ = saved
			http.Redirect(w, r, fmt.Sprintf("%s/options/%s?flash=%s", p.prefix, url.PathEscape(opSpec.Slug), url.QueryEscape(opSpec.UpdatedNotice)), http.StatusSeeOther)
			return true
		}

		vals := p.GetOptionsValues(tid, opSpec.Slug)
		lctx := p.buildV5LayoutContext(r, pr, "options:"+opSpec.Slug, opSpec.PageTitle, csrfToken, flash, flashErr)
		writeHTML(w, http.StatusOK, renderShellHTML(lctx, renderACFOptionsPageViewBody(p.prefix, opSpec, groups, vals, nil, pr, media, terms, allContent, authors, csrfToken)))
		return true
	}

	// 2. ACF Pro + CPT Pro Studio Screens: /admin/acf/...
	if segs[0] != "acf" {
		return false
	}
	if err := p.checkCapability(ctx, pr, "acf.studio", "acf", "manage_options"); err != nil {
		writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
		return true
	}
	if len(segs) == 1 {
		http.Redirect(w, r, p.prefix+"/acf/field-groups", http.StatusSeeOther)
		return true
	}

	section := segs[1]
	switch section {
	case "field-groups":
		// GET /admin/acf/field-groups
		if len(segs) == 2 && r.Method == http.MethodGet {
			statusFlt := r.URL.Query().Get("status")
			searchQ := r.URL.Query().Get("q")
			lctx := p.buildV5LayoutContext(r, pr, "acf:field-groups", "Field Groups", csrfToken, flash, flashErr)
			writeHTML(w, http.StatusOK, renderShellHTML(lctx, renderACFFieldGroupsListBody(p.prefix, p.FieldGroups(tid), statusFlt, searchQ, csrfToken)))
			return true
		}
		// POST /admin/acf/field-groups (save new or updated group)
		if len(segs) == 2 && r.Method == http.MethodPost {
			spec, note, parseErr := parseFieldGroupFromAdminForm(r)
			if parseErr != nil {
				http.Redirect(w, r, p.prefix+"/acf/field-groups/new?err="+url.QueryEscape(parseErr.Error()), http.StatusSeeOther)
				return true
			}
			saved, err := p.SaveFieldGroup(ctx, pr, spec, note)
			if err != nil {
				http.Redirect(w, r, p.prefix+"/acf/field-groups/new?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, fmt.Sprintf("%s/acf/field-groups/%s?flash=%s", p.prefix, url.PathEscape(saved.Slug), url.QueryEscape(fmt.Sprintf("Field group %q saved (v%d).", saved.Title, saved.Version))), http.StatusSeeOther)
			return true
		}
		// GET /admin/acf/field-groups/new
		if len(segs) == 3 && segs[2] == "new" && r.Method == http.MethodGet {
			blank := FieldGroupSpec{
				Active:   true,
				Position: "normal",
				Style:    "postbox",
				LocationGroups: [][]ACFLocationRule{
					{{Param: "post_type", Operator: "==", Value: "post"}},
				},
				Fields: []ACFFieldSpec{
					{Name: "subtitle", Label: "Subtitle", Type: ACFText, WrapperWidth: 100},
				},
			}
			lctx := p.buildV5LayoutContext(r, pr, "acf:field-groups:new", "Add New Field Group", csrfToken, flash, flashErr)
			writeHTML(w, http.StatusOK, renderShellHTML(lctx, renderACFFieldGroupEditorBody(p.prefix, blank, true, nil, p.ContentTypes(), p.OptionsPages(tid), "", csrfToken, p.buildACFStudioCatalog(tid, ""))))
			return true
		}
		// GET/POST /admin/acf/field-groups/{slug}
		if len(segs) == 3 {
			gSlug := segs[2]
			if r.Method == http.MethodGet {
				fg, ok := p.GetFieldGroup(tid, gSlug)
				if !ok {
					http.NotFound(w, r)
					return true
				}
				revs := p.FieldGroupRevisions(tid, fg.Slug)
				goTypes := p.GenerateACFGoStructs("contentmodels", tid, fg.Slug)
				lctx := p.buildV5LayoutContext(r, pr, "acf:field-groups", "Edit Field Group — "+fg.Title, csrfToken, flash, flashErr)
				writeHTML(w, http.StatusOK, renderShellHTML(lctx, renderACFFieldGroupEditorBody(p.prefix, fg, false, revs, p.ContentTypes(), p.OptionsPages(tid), goTypes, csrfToken, p.buildACFStudioCatalog(tid, fg.Slug))))
				return true
			}
			if r.Method == http.MethodPost {
				spec, note, parseErr := parseFieldGroupFromAdminForm(r)
				if parseErr != nil {
					http.Redirect(w, r, fmt.Sprintf("%s/acf/field-groups/%s?err=%s", p.prefix, url.PathEscape(gSlug), url.QueryEscape(parseErr.Error())), http.StatusSeeOther)
					return true
				}
				if spec.Slug == "" {
					spec.Slug = gSlug
				}
				saved, err := p.SaveFieldGroup(ctx, pr, spec, note)
				if err != nil {
					http.Redirect(w, r, fmt.Sprintf("%s/acf/field-groups/%s?err=%s", p.prefix, url.PathEscape(gSlug), url.QueryEscape(err.Error())), http.StatusSeeOther)
					return true
				}
				http.Redirect(w, r, fmt.Sprintf("%s/acf/field-groups/%s?flash=%s", p.prefix, url.PathEscape(saved.Slug), url.QueryEscape(fmt.Sprintf("Saved %q (schema v%d).", saved.Title, saved.Version))), http.StatusSeeOther)
				return true
			}
		}
		if len(segs) == 4 && r.Method == http.MethodPost {
			gSlug := segs[2]
			switch segs[3] {
			case "delete":
				if err := p.DeleteFieldGroup(ctx, pr, gSlug); err != nil {
					http.Redirect(w, r, p.prefix+"/acf/field-groups?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
					return true
				}
				http.Redirect(w, r, p.prefix+"/acf/field-groups?flash="+url.QueryEscape("Deleted field group."), http.StatusSeeOther)
				return true
			case "duplicate":
				orig, ok := p.GetFieldGroup(tid, gSlug)
				if !ok {
					http.NotFound(w, r)
					return true
				}
				orig.Slug = orig.Slug + "-copy"
				orig.Key = ""
				orig.Title = orig.Title + " (Copy)"
				dup, err := p.SaveFieldGroup(ctx, pr, orig, "Duplicated from "+gSlug)
				if err != nil {
					http.Redirect(w, r, p.prefix+"/acf/field-groups?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
					return true
				}
				http.Redirect(w, r, fmt.Sprintf("%s/acf/field-groups/%s?flash=%s", p.prefix, url.PathEscape(dup.Slug), url.QueryEscape("Duplicated field group.")), http.StatusSeeOther)
				return true
			case "rollback":
				ver, _ := strconv.Atoi(r.FormValue("version"))
				restored, err := p.RollbackFieldGroupRevision(ctx, pr, gSlug, ver)
				if err != nil {
					http.Redirect(w, r, fmt.Sprintf("%s/acf/field-groups/%s?err=%s", p.prefix, url.PathEscape(gSlug), url.QueryEscape(err.Error())), http.StatusSeeOther)
					return true
				}
				http.Redirect(w, r, fmt.Sprintf("%s/acf/field-groups/%s?flash=%s", p.prefix, url.PathEscape(restored.Slug), url.QueryEscape(fmt.Sprintf("Rolled back schema to v%d (now v%d).", ver, restored.Version))), http.StatusSeeOther)
				return true
			}
		}

	case "post-types":
		if len(segs) == 4 && segs[3] == "delete" && r.Method == http.MethodPost {
			if err := p.DeleteDynamicContentType(ctx, pr, segs[2]); err != nil {
				http.Redirect(w, r, p.prefix+"/acf/post-types?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, p.prefix+"/acf/post-types?flash="+url.QueryEscape("Deleted custom post type."), http.StatusSeeOther)
			return true
		}
		if len(segs) == 2 && r.Method == http.MethodPost {
			_ = r.ParseForm()
			pub := r.FormValue("public") == "true"
			inMenu := r.FormValue("show_in_menu") == "true"
			inREST := r.FormValue("show_in_rest") == "true"
			inGQL := r.FormValue("show_in_graphql") == "true"
			pos, _ := strconv.Atoi(r.FormValue("menu_position"))
			archPerPage, _ := strconv.Atoi(r.FormValue("archive_per_page"))
			supports := r.Form["supports"]

			var facetFields []string
			for _, ff := range strings.Split(r.FormValue("archive_facet_fields"), ",") {
				if c := normalizeFieldName(ff); c != "" {
					facetFields = append(facetFields, c)
				}
			}

			var customStatuses []CustomStatusSpec
			if rawCS := strings.TrimSpace(r.FormValue("custom_statuses_json")); rawCS != "" {
				_ = json.Unmarshal([]byte(rawCS), &customStatuses)
			} else if csvCS := strings.TrimSpace(r.FormValue("custom_statuses_csv")); csvCS != "" {
				for _, part := range strings.Split(csvCS, ",") {
					kv := strings.SplitN(strings.TrimSpace(part), ":", 2)
					sl := Slugify(kv[0])
					if sl == "" {
						continue
					}
					lbl := sl
					if len(kv) == 2 && strings.TrimSpace(kv[1]) != "" {
						lbl = strings.TrimSpace(kv[1])
					}
					customStatuses = append(customStatuses, CustomStatusSpec{Slug: sl, Label: lbl, Tone: "info"})
				}
			}

			var wfTransitions map[string][]string
			if rawWF := strings.TrimSpace(r.FormValue("workflow_transitions_json")); rawWF != "" {
				_ = json.Unmarshal([]byte(rawWF), &wfTransitions)
			}

			labelsOverride := make(map[string]string)
			for _, lk := range []string{"add_new", "add_new_item", "edit_item", "new_item", "view_item", "search_items", "not_found", "all_items", "archives"} {
				if v := strings.TrimSpace(r.FormValue("label_" + lk)); v != "" {
					labelsOverride[lk] = v
				}
			}
			var labelsMap map[string]string
			if len(labelsOverride) > 0 {
				labelsMap = labelsOverride
			}

			spec := ContentTypeSpec{
				Slug:                r.FormValue("slug"),
				Title:               r.FormValue("title"),
				SingularTitle:       r.FormValue("singular_title"),
				MenuLabel:           r.FormValue("menu_label"),
				Labels:              labelsMap,
				Description:         r.FormValue("description"),
				MenuIcon:            r.FormValue("menu_icon"),
				MenuPosition:        pos,
				ShowInMenu:          &inMenu,
				Public:              &pub,
				HasArchive:          r.FormValue("has_archive") == "true",
				ArchiveSlug:         r.FormValue("archive_slug"),
				ArchiveSortField:    r.FormValue("archive_sort_field"),
				ArchiveSortDir:      r.FormValue("archive_sort_dir"),
				ArchivePerPage:      archPerPage,
				ArchiveFacetFields:  facetFields,
				RewriteSlug:         r.FormValue("rewrite_slug"),
				RewritePattern:      r.FormValue("rewrite_pattern"),
				ShowInREST:          &inREST,
				ShowInGraphQL:       &inGQL,
				Hierarchical:        r.FormValue("hierarchical") == "true",
				SupportsBlocks:      slices.Contains(supports, "blocks"),
				SupportsExcerpt:     slices.Contains(supports, "excerpt"),
				SupportsMedia:       slices.Contains(supports, "media"),
				SupportsComments:    slices.Contains(supports, "comments"),
				Taxonomies:          r.Form["taxonomies"],
				CustomStatuses:      customStatuses,
				WorkflowTransitions: wfTransitions,
				DefaultPatternSlug:  r.FormValue("default_pattern_slug"),
				TemplateLock:        r.FormValue("template_lock"),
				TitlePlaceholder:    r.FormValue("title_placeholder"),
				DedicatedTable:      r.FormValue("dedicated_table") == "true",
				CapabilityType:      r.FormValue("capability_type"),
			}
			saved, err := p.SaveDynamicContentType(ctx, pr, spec)
			if err != nil {
				http.Redirect(w, r, p.prefix+"/acf/post-types?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, p.prefix+"/acf/post-types?flash="+url.QueryEscape(fmt.Sprintf("Saved post type %q.", saved.Title)), http.StatusSeeOther)
			return true
		}
		counts := make(map[string]int)
		for _, ct := range p.ContentTypes() {
			counts[ct.Slug] = len(p.ListContent(tid, ct.Slug, "", ""))
		}
		var editCT *ContentTypeSpec
		if editSlug := Slugify(r.URL.Query().Get("edit")); editSlug != "" {
			for _, ct := range p.ContentTypes() {
				if ct.Slug == editSlug {
					cp := ct
					editCT = &cp
					break
				}
			}
		}
		lctx := p.buildV5LayoutContext(r, pr, "acf:post-types", "Post Types", csrfToken, flash, flashErr)
		writeHTML(w, http.StatusOK, renderShellHTML(lctx, renderACFPostTypesBody(p.prefix, p.ContentTypes(), p.Taxonomies(), p.BlockPatterns(""), counts, editCT, csrfToken)))
		return true

	case "taxonomies":
		if len(segs) == 4 && segs[3] == "delete" && r.Method == http.MethodPost {
			if err := p.DeleteDynamicTaxonomy(ctx, pr, segs[2]); err != nil {
				http.Redirect(w, r, p.prefix+"/acf/taxonomies?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, p.prefix+"/acf/taxonomies?flash="+url.QueryEscape("Deleted custom taxonomy."), http.StatusSeeOther)
			return true
		}
		if len(segs) == 2 && r.Method == http.MethodPost {
			_ = r.ParseForm()
			pub := r.FormValue("public") == "true"
			inREST := r.FormValue("show_in_rest") != "false"
			inGQL := r.FormValue("show_in_graphql") == "true"
			spec := TaxonomySpec{
				Slug:            r.FormValue("slug"),
				Title:           r.FormValue("title"),
				SingularTitle:   r.FormValue("singular_title"),
				Description:     r.FormValue("description"),
				Hierarchical:    r.FormValue("hierarchical") == "true",
				Exclusive:       r.FormValue("exclusive") == "true",
				DefaultTermSlug: r.FormValue("default_term_slug"),
				SortableTerms:   r.FormValue("sortable_terms") == "true",
				ObjectTypes:     r.Form["object_types"],
				Public:          &pub,
				ShowInREST:      &inREST,
				ShowInGraphQL:   &inGQL,
				RewriteSlug:     r.FormValue("rewrite_slug"),
				ShowAdminColumn: r.FormValue("show_admin_column") == "true",
			}
			saved, err := p.SaveDynamicTaxonomy(ctx, pr, spec)
			if err != nil {
				http.Redirect(w, r, p.prefix+"/acf/taxonomies?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, p.prefix+"/acf/taxonomies?flash="+url.QueryEscape(fmt.Sprintf("Saved taxonomy %q.", saved.Title)), http.StatusSeeOther)
			return true
		}
		termCounts := make(map[string]int)
		for _, tm := range p.listTerms(tid, "") {
			termCounts[tm.Taxonomy]++
		}
		var editTx *TaxonomySpec
		if editSlug := Slugify(r.URL.Query().Get("edit")); editSlug != "" {
			for _, tx := range p.Taxonomies() {
				if tx.Slug == editSlug {
					cp := tx
					editTx = &cp
					break
				}
			}
		}
		lctx := p.buildV5LayoutContext(r, pr, "acf:taxonomies", "Taxonomies", csrfToken, flash, flashErr)
		writeHTML(w, http.StatusOK, renderShellHTML(lctx, renderACFTaxonomiesBody(p.prefix, p.Taxonomies(), p.ContentTypes(), p.Resources(), termCounts, editTx, csrfToken)))
		return true

	case "options-pages":
		if len(segs) == 4 && segs[3] == "delete" && r.Method == http.MethodPost {
			if err := p.DeleteOptionsPage(ctx, pr, segs[2]); err != nil {
				http.Redirect(w, r, p.prefix+"/acf/options-pages?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, p.prefix+"/acf/options-pages?flash="+url.QueryEscape("Deleted options page."), http.StatusSeeOther)
			return true
		}
		if len(segs) == 2 && r.Method == http.MethodPost {
			_ = r.ParseForm()
			pos, _ := strconv.Atoi(r.FormValue("position"))
			spec := OptionsPageSpec{
				Slug:          r.FormValue("slug"),
				PageTitle:     r.FormValue("page_title"),
				MenuTitle:     r.FormValue("menu_title"),
				Description:   r.FormValue("description"),
				ParentSlug:    r.FormValue("parent_slug"),
				Icon:          r.FormValue("icon"),
				Position:      pos,
				Capability:    r.FormValue("capability"),
				UpdateButton:  r.FormValue("update_button"),
				UpdatedNotice: r.FormValue("updated_notice"),
				Autoload:      r.FormValue("autoload") == "true",
				ShowInREST:    r.FormValue("show_in_rest") == "true",
			}
			saved, err := p.SaveOptionsPage(ctx, pr, spec)
			if err != nil {
				http.Redirect(w, r, p.prefix+"/acf/options-pages?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, p.prefix+"/acf/options-pages?flash="+url.QueryEscape(fmt.Sprintf("Saved options page %q.", saved.PageTitle)), http.StatusSeeOther)
			return true
		}
		var editOP *OptionsPageSpec
		if editSlug := Slugify(r.URL.Query().Get("edit")); editSlug != "" {
			if found, ok := p.GetOptionsPage(tid, editSlug); ok {
				editOP = &found
			}
		}
		lctx := p.buildV5LayoutContext(r, pr, "acf:options-pages", "Options Pages", csrfToken, flash, flashErr)
		writeHTML(w, http.StatusOK, renderShellHTML(lctx, renderACFOptionsPagesBody(p.prefix, p.OptionsPages(tid), p.ContentTypes(), editOP, csrfToken)))
		return true

	case "forms":
		if len(segs) == 4 && segs[3] == "delete" && r.Method == http.MethodPost {
			if err := p.DeletePublicSubmissionForm(ctx, pr, segs[2]); err != nil {
				http.Redirect(w, r, p.prefix+"/acf/forms?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, p.prefix+"/acf/forms?flash="+url.QueryEscape("Deleted front-end submission form."), http.StatusSeeOther)
			return true
		}
		if len(segs) == 2 && r.Method == http.MethodPost {
			_ = r.ParseForm()
			rateLimit, _ := strconv.Atoi(r.FormValue("rate_limit_per_min"))
			spec := PublicSubmissionFormSpec{
				Slug:              r.FormValue("slug"),
				Title:             r.FormValue("title"),
				Description:       r.FormValue("description"),
				PostType:          r.FormValue("post_type"),
				FieldGroupSlugs:   r.Form["field_group_slugs"],
				DefaultStatus:     ContentStatus(r.FormValue("default_status")),
				RequireAuth:       r.FormValue("require_auth") == "true",
				AllowEditOwn:      r.FormValue("allow_edit_own") == "true",
				IncludeTitle:      r.FormValue("include_title") == "true",
				IncludeExcerpt:    r.FormValue("include_excerpt") == "true",
				IncludeBody:       r.FormValue("include_body") == "true",
				IncludeTaxonomies: r.Form["include_taxonomies"],
				SubmitLabel:       r.FormValue("submit_label"),
				SuccessMessage:    r.FormValue("success_message"),
				RateLimitPerMin:   rateLimit,
				Active:            r.FormValue("active") == "true",
			}
			saved, err := p.SavePublicSubmissionForm(ctx, pr, spec)
			if err != nil {
				http.Redirect(w, r, p.prefix+"/acf/forms?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, p.prefix+"/acf/forms?flash="+url.QueryEscape(fmt.Sprintf("Saved front-end form %q.", saved.Title)), http.StatusSeeOther)
			return true
		}
		var editPF *PublicSubmissionFormSpec
		if editSlug := Slugify(r.URL.Query().Get("edit")); editSlug != "" {
			if found, ok := p.GetPublicSubmissionForm(tid, editSlug); ok {
				editPF = &found
			}
		}
		lctx := p.buildV5LayoutContext(r, pr, "acf:forms", "Front-End Submission Forms", csrfToken, flash, flashErr)
		writeHTML(w, http.StatusOK, renderShellHTML(lctx, p.renderACFPublicFormsStudioBody(tid, editPF, csrfToken)))
		return true

	case "schema-graph":
		if len(segs) == 2 && r.Method == http.MethodGet {
			lctx := p.buildV5LayoutContext(r, pr, "acf:schema-graph", "Interactive Schema Graph", csrfToken, flash, flashErr)
			writeHTML(w, http.StatusOK, renderShellHTML(lctx, p.renderACFSchemaGraphBody(tid)))
			return true
		}

	case "tools":
		var migRep *FieldMigrationReport
		var wpImpRep *PluginSchemaImportReport
		if r.Method == http.MethodPost {
			_ = r.ParseForm()
			act := r.FormValue("tool_action")
			switch act {
			case "sync_export", "sync_import":
				dir := "export"
				if act == "sync_import" {
					dir = "import"
				}
				n, err := p.SyncACFLocalJSON(ctx, pr, "", dir)
				if err != nil {
					http.Redirect(w, r, p.prefix+"/acf/tools?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
					return true
				}
				http.Redirect(w, r, p.prefix+"/acf/tools?flash="+url.QueryEscape(fmt.Sprintf("Local JSON %s completed (%d file(s)).", dir, n)), http.StatusSeeOther)
				return true
			case "import_bundle":
				raw := strings.TrimSpace(r.FormValue("bundle_json"))
				n, err := p.ImportACFSchemaBundle(ctx, pr, []byte(raw))
				if err != nil {
					http.Redirect(w, r, p.prefix+"/acf/tools?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
					return true
				}
				http.Redirect(w, r, p.prefix+"/acf/tools?flash="+url.QueryEscape(fmt.Sprintf("Imported %d schema definition(s).", n)), http.StatusSeeOther)
				return true
			case "migrate_field":
				dry := r.FormValue("dry_run") != "false"
				rep, err := p.MigrateFieldSchema(ctx, pr, FieldMigrationRequest{
					GroupSlug: r.FormValue("group_slug"),
					OldName:   r.FormValue("old_name"),
					NewName:   r.FormValue("new_name"),
					NewType:   ACFFieldType(r.FormValue("new_type")),
					DryRun:    dry,
				})
				if err != nil {
					http.Redirect(w, r, p.prefix+"/acf/tools?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
					return true
				}
				migRep = &rep
			case "import_wp_json":
				dry := r.FormValue("dry_run") != "false"
				rep, err := p.ImportWordPressPluginSchemas(ctx, pr, []byte(r.FormValue("wp_schema_json")), dry)
				if err != nil {
					http.Redirect(w, r, p.prefix+"/acf/tools?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
					return true
				}
				wpImpRep = &rep
			}
		}
		var impact *SchemaImpactReport
		if impField := strings.TrimSpace(r.URL.Query().Get("impact_field")); impField != "" {
			rep := p.AnalyzeSchemaImpact(tid, r.URL.Query().Get("impact_group"), impField)
			impact = &rep
		}
		statuses, _ := p.InspectACFLocalJSON(tid, "")
		bundleBytes, _ := p.ExportACFSchemaBundle(tid)
		goStructs := p.GenerateACFGoStructs("contentmodels", tid, "")
		openAPIDoc := p.BuildDeliveryOpenAPISpec(tid, p.cfg.SiteURL)
		openAPIBytes, _ := json.MarshalIndent(openAPIDoc, "", "  ")
		lctx := p.buildV5LayoutContext(r, pr, "acf:tools", "Sync, Migrations & Codegen", csrfToken, flash, flashErr)
		writeHTML(w, http.StatusOK, renderShellHTML(lctx, p.renderACFToolsV11Body(tid, p.resolveACFJSONDir(""), statuses, string(bundleBytes), goStructs, string(openAPIBytes), impact, migRep, wpImpRep, csrfToken)))
		return true
	}

	return false
}

func parseFieldGroupFromAdminForm(r *http.Request) (FieldGroupSpec, string, error) {
	_ = r.ParseForm()
	var fields []ACFFieldSpec
	if rawF := strings.TrimSpace(r.FormValue("fields_json")); rawF != "" {
		if err := json.Unmarshal([]byte(bytes.TrimSpace([]byte(rawF))), &fields); err != nil {
			return FieldGroupSpec{}, "", fmt.Errorf("invalid fields_json: %w", err)
		}
	}
	var locGroups [][]ACFLocationRule
	if rawL := strings.TrimSpace(r.FormValue("location_json")); rawL != "" {
		if err := json.Unmarshal([]byte(bytes.TrimSpace([]byte(rawL))), &locGroups); err != nil {
			return FieldGroupSpec{}, "", fmt.Errorf("invalid location_json: %w", err)
		}
	}
	if len(locGroups) == 0 && r.FormValue("fallback_loc_param") != "" {
		locGroups = [][]ACFLocationRule{{{
			Param:    r.FormValue("fallback_loc_param"),
			Operator: r.FormValue("fallback_loc_op"),
			Value:    r.FormValue("fallback_loc_val"),
		}}}
	}
	ord, _ := strconv.Atoi(r.FormValue("order"))
	showGQL := r.FormValue("show_in_graphql") == "true"
	spec := FieldGroupSpec{
		Slug:           r.FormValue("slug"),
		Key:            r.FormValue("key"),
		Title:          r.FormValue("title"),
		Description:    r.FormValue("description"),
		Active:         r.FormValue("active") == "true" || r.FormValue("active") == "1" || r.FormValue("active") == "on",
		Position:       r.FormValue("position"),
		Style:          r.FormValue("style"),
		LabelPlacement: r.FormValue("label_placement"),
		Order:          ord,
		HideOnScreen:   r.Form["hide_on_screen"],
		ShowInREST:     r.FormValue("show_in_rest") == "true",
		ShowInGraphQL:  &showGQL,
		LocationGroups: locGroups,
		Fields:         fields,
	}
	return spec, r.FormValue("change_note"), nil
}

// --- V7/V11 Studio Top Navigation Tabs ---

func renderACFStudioNavTabs(prefix, activeTab string) string {
	tabs := [][3]string{
		{"field-groups", "Field Groups & Meta Boxes", prefix + "/acf/field-groups"},
		{"post-types", "Post Types", prefix + "/acf/post-types"},
		{"taxonomies", "Taxonomies", prefix + "/acf/taxonomies"},
		{"options-pages", "Options Pages", prefix + "/acf/options-pages"},
		{"forms", "Front-End Forms", prefix + "/acf/forms"},
		{"schema-graph", "Schema Graph", prefix + "/acf/schema-graph"},
		{"tools", "Sync, Migrations & Codegen", prefix + "/acf/tools"},
	}
	var b strings.Builder
	b.WriteString(`<nav class="nav-tab-wrapper wp-clearfix" aria-label="Content Modeling Studio">`)
	for _, tb := range tabs {
		cls := "nav-tab"
		aria := ""
		if tb[0] == activeTab {
			cls += " nav-tab-active"
			aria = ` aria-current="page"`
		}
		fmt.Fprintf(&b, `<a href="%s" class="%s"%s>%s</a>`, html.EscapeString(tb[2]), cls, aria, html.EscapeString(tb[1]))
	}
	b.WriteString(`</nav>`)
	return b.String()
}

func summarizeLocationGroups(groups [][]ACFLocationRule) string {
	if len(groups) == 0 {
		return "—"
	}
	var orParts []string
	for _, g := range groups {
		var andParts []string
		for _, r := range g {
			op := r.Operator
			if op == "" {
				op = "=="
			}
			andParts = append(andParts, fmt.Sprintf("%s %s %s", r.Param, op, r.Value))
		}
		if len(andParts) > 0 {
			orParts = append(orParts, strings.Join(andParts, " AND "))
		}
	}
	return strings.Join(orParts, " OR ")
}

// --- 1. Field Groups List Screen (/admin/acf/field-groups) ---

func renderACFFieldGroupsListBody(prefix string, groups []FieldGroupSpec, statusFilter, search, csrfToken string) string {
	base := prefix + "/acf/field-groups"
	needle := strings.ToLower(strings.TrimSpace(search))
	activeCnt, inactiveCnt := 0, 0
	var filtered []FieldGroupSpec
	for _, fg := range groups {
		if fg.Active {
			activeCnt++
		} else {
			inactiveCnt++
		}
		if statusFilter == "active" && !fg.Active {
			continue
		}
		if statusFilter == "inactive" && fg.Active {
			continue
		}
		if needle != "" && !strings.Contains(strings.ToLower(fg.Title), needle) && !strings.Contains(strings.ToLower(fg.Slug), needle) && !strings.Contains(strings.ToLower(fg.Description), needle) {
			continue
		}
		filtered = append(filtered, fg)
	}

	var b strings.Builder
	b.WriteString(renderACFStudioNavTabs(prefix, "field-groups"))
	b.WriteString(`<h1 class="wp-heading-inline">Field Groups</h1>`)
	fmt.Fprintf(&b, `<a class="page-title-action" href="%s/new">Add New Field Group</a>`, html.EscapeString(base))
	b.WriteString(`<hr class="wp-header-end">`)

	b.WriteString(`<ul class="subsubsub">`)
	for i, tb := range []struct {
		Key   string
		Label string
		Count int
	}{
		{"", "All", len(groups)},
		{"active", "Active", activeCnt},
		{"inactive", "Inactive", inactiveCnt},
	} {
		if i > 0 {
			b.WriteString(` | </li>`)
		}
		cls := ""
		if statusFilter == tb.Key {
			cls = ` class="current" aria-current="page"`
		}
		href := base
		if tb.Key != "" {
			href = base + "?status=" + tb.Key
		}
		fmt.Fprintf(&b, `<li><a href="%s"%s>%s <span class="count">(%d)</span></a>`, html.EscapeString(href), cls, tb.Label, tb.Count)
	}
	b.WriteString(`</li></ul>`)

	fmt.Fprintf(&b, `<search><form method="get" action="%s"><p class="search-box"><label class="screen-reader-text" for="fg-search">Search Field Groups:</label><input type="search" id="fg-search" name="q" value="%s"><button type="submit" class="button">Search Field Groups</button></p></form></search>`,
		html.EscapeString(base), html.EscapeString(search))

	fmt.Fprintf(&b, `<div class="tablenav top"><div class="tablenav-left"><span class="description">Structured schemas with Repeaters, Flexible Content, Bidirectional Relationships, Conditional Logic &amp; Field RBAC.</span></div><div class="tablenav-pages"><span class="displaying-num">%d items</span></div></div>`, len(filtered))

	b.WriteString(`<table class="wp-list-table widefat fixed striped"><thead><tr>`)
	b.WriteString(`<th scope="col" class="manage-column column-title column-primary">Title</th>`)
	b.WriteString(`<th scope="col" class="manage-column">Description</th>`)
	b.WriteString(`<th scope="col" class="manage-column">Key</th>`)
	b.WriteString(`<th scope="col" class="manage-column">Location Rules</th>`)
	b.WriteString(`<th scope="col" class="manage-column num">Fields</th>`)
	b.WriteString(`<th scope="col" class="manage-column">Status</th>`)
	b.WriteString(`</tr></thead><tbody>`)

	if len(filtered) == 0 {
		b.WriteString(`<tr class="no-items"><td colspan="6">No field groups found. Click <strong>Add New Field Group</strong> to build structured fields.</td></tr>`)
	}
	for _, fg := range filtered {
		editHref := base + "/" + url.PathEscape(fg.Slug)
		desc := html.EscapeString(fg.Description)
		if desc == "" {
			desc = "&mdash;"
		}
		stText := "Active"
		if !fg.Active {
			stText = "Inactive"
		}
		b.WriteString(`<tr>`)
		fmt.Fprintf(&b, `<td class="title column-title has-row-actions column-primary"><strong><a class="row-title" href="%s">%s</a></strong>`,
			html.EscapeString(editHref), html.EscapeString(fg.Title))
		b.WriteString(`<div class="row-actions">`)
		fmt.Fprintf(&b, `<span class="edit"><a href="%s">Edit</a> | </span>`, html.EscapeString(editHref))
		fmt.Fprintf(&b, `<span class="inline"><form method="post" action="%s/%s/duplicate" class="inline-form"><input type="hidden" name="_csrf" value="%s"><button type="submit" class="button-link">Duplicate</button></form> | </span>`,
			html.EscapeString(base), url.PathEscape(fg.Slug), html.EscapeString(csrfToken))
		fmt.Fprintf(&b, `<span class="view"><a href="%s/api/acf/go-types?group=%s&amp;download=1">Go Structs</a> | </span>`,
			html.EscapeString(prefix), url.QueryEscape(fg.Slug))
		fmt.Fprintf(&b, `<span class="trash"><form method="post" action="%s/%s/delete" class="inline-form"><input type="hidden" name="_csrf" value="%s"><button type="submit" class="button-link button-link-delete" data-rg-confirm="Delete field group %s?">Delete</button></form></span>`,
			html.EscapeString(base), url.PathEscape(fg.Slug), html.EscapeString(csrfToken), html.EscapeString(fg.Title))
		b.WriteString(`</div></td>`)
		fmt.Fprintf(&b, `<td data-colname="Description">%s</td>`, desc)
		fmt.Fprintf(&b, `<td data-colname="Key"><code>%s</code> <span class="description">(v%d)</span></td>`, html.EscapeString(fg.Key), fg.Version)
		fmt.Fprintf(&b, `<td data-colname="Location"><code>%s</code></td>`, html.EscapeString(summarizeLocationGroups(fg.LocationGroups)))
		fmt.Fprintf(&b, `<td class="num" data-colname="Fields">%d</td>`, len(fg.Fields))
		fmt.Fprintf(&b, `<td data-colname="Status">%s</td>`, stText)
		b.WriteString(`</tr>`)
	}
	b.WriteString(`</tbody><tfoot><tr><th scope="col" class="column-primary">Title</th><th scope="col">Description</th><th scope="col">Key</th><th scope="col">Location Rules</th><th scope="col" class="num">Fields</th><th scope="col">Status</th></tr></tfoot></table>`)
	return b.String()
}

// --- 2. Interactive Field Group Visual Builder (/admin/acf/field-groups/new & /{slug}) ---

func renderACFFieldGroupEditorBody(
	prefix string,
	fg FieldGroupSpec,
	isCreate bool,
	revs []FieldGroupRevision,
	contentTypes []ContentTypeSpec,
	optionsPages []OptionsPageSpec,
	goStructsCode string,
	csrfToken string,
	studioCatalogs ...acfStudioCatalog,
) string {
	base := prefix + "/acf/field-groups"
	actionURL := base
	heading := "Add New Field Group"
	if !isCreate && fg.Slug != "" {
		actionURL = base + "/" + url.PathEscape(fg.Slug)
		heading = "Edit Field Group"
	}
	fieldsJSON, _ := json.MarshalIndent(fg.Fields, "", "  ")
	locJSON, _ := json.MarshalIndent(fg.LocationGroups, "", "  ")
	fieldTypesJSON, _ := json.Marshal(AllACFFieldTypes())

	var catalogJSON []byte
	if len(studioCatalogs) > 0 {
		catalogJSON, _ = json.Marshal(studioCatalogs[0])
	} else {
		catalogJSON = []byte("{}")
	}

	var ptChoices []FieldOption
	for _, ct := range contentTypes {
		ptChoices = append(ptChoices, FieldOption{Value: ct.Slug, Label: ct.Title})
	}
	for _, op := range optionsPages {
		ptChoices = append(ptChoices, FieldOption{Value: "options:" + op.Slug, Label: "Options: " + op.PageTitle})
	}
	ptChoicesJSON, _ := json.Marshal(ptChoices)

	var b strings.Builder
	b.WriteString(renderACFStudioNavTabs(prefix, "field-groups"))
	fmt.Fprintf(&b, `<h1 class="wp-heading-inline">%s</h1>`, html.EscapeString(heading))
	fmt.Fprintf(&b, `<a class="page-title-action" href="%s">Back to Field Groups</a>`, html.EscapeString(base))
	b.WriteString(`<hr class="wp-header-end">`)

	fmt.Fprintf(&b, `<form id="rg-acf-group-form" method="post" action="%s" data-rg-acf-group-builder="true" data-acf-field-types="%s" data-acf-targets="%s" data-acf-studio-context="%s">`,
		html.EscapeString(actionURL), html.EscapeString(string(fieldTypesJSON)), html.EscapeString(string(ptChoicesJSON)), html.EscapeString(string(catalogJSON)))
	fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s">`, html.EscapeString(csrfToken))

	b.WriteString(`<div id="poststuff"><div id="post-body" class="metabox-holder columns-2"><div id="post-body-content">`)

	// Title & Key Bar
	b.WriteString(`<div id="titlediv"><label class="screen-reader-text" for="title">Field Group Title</label>`)
	fmt.Fprintf(&b, `<input type="text" id="title" name="title" value="%s" placeholder="Field Group Title (e.g. Case Study Metrics &amp; Architecture)" required>`, html.EscapeString(fg.Title))
	b.WriteString(`<div class="inside rg-acf-key-row">`)
	fmt.Fprintf(&b, `<label for="fg-slug"><strong>Slug:</strong></label> <input type="text" id="fg-slug" name="slug" class="regular-text" value="%s" placeholder="case-study-metrics" autocorrect="off" autocapitalize="none" spellcheck="false"> `, html.EscapeString(fg.Slug))
	fmt.Fprintf(&b, `<label for="fg-key"><strong>Group Key:</strong></label> <input type="text" id="fg-key" name="key" class="regular-text" value="%s" placeholder="group_case_study_metrics" autocorrect="off" autocapitalize="none" spellcheck="false">`, html.EscapeString(fg.Key))
	b.WriteString(`</div></div>`)

	// Fields Visual Builder Postbox (100% Visual Recursive Studio + Search/Filter + Power-User JSON Toggle)
	b.WriteString(`<div class="postbox">`)
	b.WriteString(renderPostboxHeader(fmt.Sprintf("Fields &amp; Compound Layouts (%d)", len(fg.Fields))))
	b.WriteString(`<div class="inside">`)
	b.WriteString(`<div class="rg-acf-builder-toolbar">`)
	b.WriteString(`<label class="screen-reader-text" for="rg-acf-builder-search">Filter fields</label>`)
	b.WriteString(`<input id="rg-acf-builder-search" type="search" class="regular-text" placeholder="Filter fields by label, name, or type..." data-rg-acf-builder-filter="true">`)
	b.WriteString(`<span class="description">Keyboard: <code>Alt+&uarr;/&darr;</code> reorders fields.</span>`)
	b.WriteString(`</div>`)
	b.WriteString(`<div class="rg-acf-builder-header"><span>#</span><span>Label</span><span>Name</span><span>Type</span><span>Governance</span></div>`)
	b.WriteString(`<div id="rg-acf-builder-mount" class="rg-acf-builder-list" data-rg-acf-builder-mount="true"></div>`)
	b.WriteString(`<div class="rg-acf-builder-footer"><button type="button" class="button button-primary" data-rg-acf-builder-add="true">+ Add Field</button> <button type="button" class="button" data-rg-acf-toggle-preview="rg-acf-live-preview-box">Toggle Live Split-Pane Preview</button> <button type="button" class="button" data-rg-acf-toggle-raw="rg-acf-raw-fields-wrap">Power-User JSON Sync</button></div>`)
	b.WriteString(`<div id="rg-acf-raw-fields-wrap" class="rg-acf-raw-json-wrap" hidden>`)
	b.WriteString(`<label for="rg-acf-fields-json"><strong>Synchronized Fields Schema JSON</strong></label>`)
	fmt.Fprintf(&b, `<textarea id="rg-acf-fields-json" name="fields_json" rows="14" class="large-text code" spellcheck="false">%s</textarea>`, html.EscapeString(string(fieldsJSON)))
	b.WriteString(`</div></div></div>`)

	// Live Split-Pane Interactive Preview Postbox (Desktop / Sidebar / Mobile / Quick Edit / Block Inspector)
	b.WriteString(`<div id="rg-acf-live-preview-box" class="postbox rg-acf-live-preview-postbox" data-rg-acf-live-preview="true">`)
	b.WriteString(renderPostboxHeader("Live Interactive Preview (Test Grid, Repeaters, Formulas &amp; Conditional Logic)"))
	b.WriteString(`<div class="inside">`)
	b.WriteString(`<div class="rg-acf-preview-toolbar" role="tablist" aria-label="Preview viewport mode">`)
	for idx, pm := range [][2]string{
		{"desktop", "Desktop Meta Box"},
		{"sidebar", "Sidebar (280px)"},
		{"mobile", "Mobile"},
		{"quick_edit", "Quick Edit"},
		{"block_inspector", "Block Inspector"},
	} {
		sel := "false"
		if idx == 0 {
			sel = "true"
		}
		fmt.Fprintf(&b, `<button type="button" class="button button-small" role="tab" data-rg-acf-preview-mode="%s" aria-selected="%s">%s</button> `, pm[0], sel, pm[1])
	}
	b.WriteString(`</div>`)
	b.WriteString(`<div id="rg-acf-preview-stage" class="rg-acf-preview-stage rg-acf-preview-desktop" data-rg-acf-preview-stage="true"></div>`)
	b.WriteString(`</div></div>`)

	// Location Rules Visual Builder Postbox
	b.WriteString(`<div class="postbox">`)
	b.WriteString(renderPostboxHeader("Location Rules (Posts, Taxonomies, Users, Media, Comments, Menus, Options, Blocks &amp; Resources)"))
	b.WriteString(`<div class="inside"><p class="description">Create context-aware rule groups (OR of AND) to determine where this Field Group or Meta Box renders.</p>`)
	b.WriteString(`<div id="rg-acf-location-mount" data-rg-acf-location-mount="true"></div>`)
	b.WriteString(`<p><button type="button" class="button" data-rg-acf-location-add-or="true">Add rule group (OR)</button> <button type="button" class="button-link" data-rg-acf-toggle-raw="rg-acf-raw-loc-wrap">Edit Location JSON</button></p>`)
	b.WriteString(`<div id="rg-acf-raw-loc-wrap" class="rg-acf-raw-json-wrap" hidden>`)
	fmt.Fprintf(&b, `<label for="rg-acf-location-json">Location Rules JSON</label><textarea id="rg-acf-location-json" name="location_json" rows="6" class="large-text code" spellcheck="false">%s</textarea>`, html.EscapeString(string(locJSON)))
	b.WriteString(`</div></div></div>`)

	// Presentation, Meta Box Zone & Hide-On-Screen Settings Postbox
	b.WriteString(`<div class="postbox">`)
	b.WriteString(renderPostboxHeader("Presentation, Meta Box Zone &amp; Governance Settings"))
	b.WriteString(`<div class="inside"><table class="form-table" role="presentation"><tbody>`)
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="fg-desc">Description</label></th><td><input id="fg-desc" type="text" name="description" class="large-text" value="%s" placeholder="Displayed in field group list, OpenAPI &amp; GraphQL docs"></td></tr>`, html.EscapeString(fg.Description))
	b.WriteString(`<tr><th scope="row"><label for="fg-pos">Meta Box Context / Zone</label></th><td><select id="fg-pos" name="position">`)
	for _, pOpt := range [][2]string{
		{"normal", "Normal (Main Canvas below Editor)"},
		{"acf_after_title", "After Title (High Priority above Blocks)"},
		{"advanced", "Advanced (Secondary Main Column)"},
		{"side", "Side (Document Inspector Sidebar)"},
		{"inspector_tab", "Dedicated Gutenberg Inspector Tab"},
		{"modal_drawer", "Slide-Over Modal Drawer"},
		{"quick_edit", "Inline Quick Edit Row"},
		{"bulk_edit", "Bulk Edit Drawer"},
	} {
		sel := ""
		if fg.Position == pOpt[0] {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, pOpt[0], sel, pOpt[1])
	}
	b.WriteString(`</select></td></tr>`)
	b.WriteString(`<tr><th scope="row"><label for="fg-style">Style</label></th><td><select id="fg-style" name="style">`)
	for _, sOpt := range [][2]string{{"postbox", "Standard (Collapsible Metabox)"}, {"seamless", "Seamless (No Metabox Chrome)"}} {
		sel := ""
		if fg.Style == sOpt[0] {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, sOpt[0], sel, sOpt[1])
	}
	b.WriteString(`</select></td></tr>`)
	b.WriteString(`<tr><th scope="row"><label for="fg-lbl">Label Placement</label></th><td><select id="fg-lbl" name="label_placement">`)
	for _, lOpt := range [][2]string{{"top", "Top aligned"}, {"left", "Left aligned"}} {
		sel := ""
		if fg.LabelPlacement == lOpt[0] {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, lOpt[0], sel, lOpt[1])
	}
	b.WriteString(`</select></td></tr>`)
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="fg-ord">Order No.</label></th><td><input id="fg-ord" type="number" class="small-text" name="order" value="%d"></td></tr>`, fg.Order)

	b.WriteString(`<tr><th scope="row">Hide on Screen</th><td><fieldset><legend class="screen-reader-text">Hide native editor panels when this group matches</legend>`)
	for _, hs := range [][2]string{
		{"the_content", "Block / Content Editor"},
		{"excerpt", "Excerpt"},
		{"discussion", "Discussion / Comments"},
		{"slug", "Slug / Permalink"},
		{"featured_image", "Featured Image"},
		{"categories", "Categories & Taxonomies"},
		{"revisions", "Revisions"},
	} {
		chk := ""
		if slices.Contains(fg.HideOnScreen, hs[0]) {
			chk = " checked"
		}
		fmt.Fprintf(&b, `<label class="inline-check-label"><input type="checkbox" name="hide_on_screen" value="%s"%s> %s</label> `, hs[0], chk, hs[1])
	}
	b.WriteString(`</fieldset></td></tr>`)

	restChk := ""
	if fg.ShowInREST {
		restChk = " checked"
	}
	gqlChk := ""
	if boolPtrOrTrue(fg.ShowInGraphQL) {
		gqlChk = " checked"
	}
	fmt.Fprintf(&b, `<tr><th scope="row">REST, OpenAPI &amp; GraphQL</th><td><label><input type="checkbox" name="show_in_rest" value="true"%s> Expose in Headless REST &amp; OpenAPI 3.1</label><br><label><input type="checkbox" name="show_in_graphql" value="true"%s> Expose strongly-typed fields &amp; unions in GraphQL</label></td></tr>`, restChk, gqlChk)
	b.WriteString(`</tbody></table></div></div>`)

	if goStructsCode != "" {
		b.WriteString(`<div class="postbox">`)
		b.WriteString(renderPostboxHeader("Generated Go Domain Structs (Zero-Dependency Codegen)"))
		b.WriteString(`<div class="inside"><p class="description">Strongly-typed Go structs generated directly from this Field Group schema for MVC controllers and services:</p>`)
		fmt.Fprintf(&b, `<textarea id="rg-acf-go-preview" rows="10" class="large-text code" readonly>%s</textarea>`, html.EscapeString(goStructsCode))
		b.WriteString(`<p><button type="button" class="button button-small" data-rg-copy-target="rg-acf-go-preview">Copy Go Structs</button></p></div></div>`)
	}
	b.WriteString(`</div>`) // #post-body-content

	// Right Sidebar (#postbox-container-1)
	b.WriteString(`<div id="postbox-container-1" class="postbox-container">`)
	b.WriteString(`<div id="submitdiv" class="postbox">`)
	b.WriteString(renderPostboxHeader("Publish Field Group"))
	b.WriteString(`<div class="inside">`)
	actChk := ""
	if fg.Active {
		actChk = " checked"
	}
	fmt.Fprintf(&b, `<p><label><input type="checkbox" name="active" value="true"%s> <strong>Active</strong> (render on matched screens)</label></p>`, actChk)
	if !isCreate {
		fmt.Fprintf(&b, `<p class="description">Schema Version: <strong>v%d</strong><br>Checksum: <code>%s</code></p>`, fg.Version, html.EscapeString(fg.Checksum))
	}
	b.WriteString(`<p><label for="fg-note"><strong>Change Note</strong></label><br><input id="fg-note" type="text" class="widefat" name="change_note" placeholder="Optional schema audit note..."></p>`)
	b.WriteString(`<div id="major-publishing-actions"><div></div><div><button type="submit" class="button button-primary">Save Changes</button></div></div>`)
	b.WriteString(`</div></div>`)
	b.WriteString(`</div></div></div></form>`)

	if !isCreate && len(revs) > 0 {
		b.WriteString(`<div class="postbox">`)
		b.WriteString(renderPostboxHeader(fmt.Sprintf("Schema Revision History (%d)", len(revs))))
		b.WriteString(`<div class="inside"><ul class="rg-acf-rev-list">`)
		for i := len(revs) - 1; i >= 0; i-- {
			rv := revs[i]
			fmt.Fprintf(&b, `<li><strong>v%d</strong> &mdash; %s <span class="description">by %s (%s)</span> `,
				rv.Version, html.EscapeString(rv.ChangeNote), html.EscapeString(rv.AuthorID), html.EscapeString(rv.CreatedAt.Format("2006-01-02 15:04")))
			if rv.Version != fg.Version {
				fmt.Fprintf(&b, `<form method="post" action="%s/%s/rollback" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="version" value="%d"><button type="submit" class="button button-small">Restore v%d</button></form>`,
					html.EscapeString(base), url.PathEscape(fg.Slug), html.EscapeString(csrfToken), rv.Version, rv.Version)
			}
			b.WriteString(`</li>`)
		}
		b.WriteString(`</ul></div></div>`)
	}
	return b.String()
}

// --- 3. Next-Generation Custom Post Types Studio (/admin/acf/post-types) ---

func renderACFPostTypesBody(prefix string, types []ContentTypeSpec, taxonomies []TaxonomySpec, patterns []BlockPatternSpec, counts map[string]int, edit *ContentTypeSpec, csrfToken string) string {
	base := prefix + "/acf/post-types"
	var b strings.Builder
	b.WriteString(renderACFStudioNavTabs(prefix, "post-types"))
	b.WriteString(`<h1 class="wp-heading-inline">Custom Post Types Studio</h1><hr class="wp-header-end">`)

	b.WriteString(`<div id="col-container" class="wp-clearfix"><div id="col-left"><div class="col-wrap"><div class="form-wrap">`)
	if edit != nil {
		fmt.Fprintf(&b, `<h2>Edit Post Type: %s</h2>`, html.EscapeString(edit.Title))
	} else {
		b.WriteString(`<h2>Add New Post Type</h2>`)
	}
	fmt.Fprintf(&b, `<form method="post" action="%s" data-rg-cpt-studio-form="true"><input type="hidden" name="_csrf" value="%s">`, html.EscapeString(base), html.EscapeString(csrfToken))

	slugVal, titleVal, singVal, menuLbl, descVal, iconVal, archSlug, rewSlug, rewPat, capType := "", "", "", "", "", "portfolio", "", "", "", "post"
	archSortField, archSortDir, archFacets, titlePlaceholder, defPattern, tplLock := "updated_at", "desc", "", "", "", ""
	archPerPage := 12
	var statusesCSV, wfJSON string
	var labelsMap map[string]string
	pubChk, menuChk, restChk, gqlChk := " checked", " checked", " checked", " checked"
	archChk, hierChk, dedTblChk := " checked", "", ""
	blkChk, excChk, medChk, cmtChk := " checked", " checked", " checked", ""
	var attachedTxs []string
	if edit != nil {
		slugVal = edit.Slug
		titleVal = edit.Title
		singVal = edit.SingularTitle
		menuLbl = edit.MenuLabel
		labelsMap = edit.Labels
		descVal = edit.Description
		iconVal = firstNonEmpty(edit.MenuIcon, "cpt")
		archSlug = edit.ArchiveSlug
		if edit.ArchiveSortField != "" {
			archSortField = edit.ArchiveSortField
		}
		if edit.ArchiveSortDir != "" {
			archSortDir = edit.ArchiveSortDir
		}
		if edit.ArchivePerPage > 0 {
			archPerPage = edit.ArchivePerPage
		}
		archFacets = strings.Join(edit.ArchiveFacetFields, ", ")
		rewSlug = edit.RewriteSlug
		rewPat = edit.RewritePattern
		capType = edit.CapabilityType
		titlePlaceholder = edit.TitlePlaceholder
		defPattern = edit.DefaultPatternSlug
		tplLock = edit.TemplateLock
		attachedTxs = edit.Taxonomies
		if len(edit.CustomStatuses) > 0 {
			var parts []string
			for _, cs := range edit.CustomStatuses {
				parts = append(parts, cs.Slug+":"+cs.Label)
			}
			statusesCSV = strings.Join(parts, ", ")
		}
		if len(edit.WorkflowTransitions) > 0 {
			if jb, err := json.Marshal(edit.WorkflowTransitions); err == nil {
				wfJSON = string(jb)
			}
		}
		if !boolPtrOrTrue(edit.Public) {
			pubChk = ""
		}
		if !boolPtrOrTrue(edit.ShowInMenu) {
			menuChk = ""
		}
		if !boolPtrOrTrue(edit.ShowInREST) {
			restChk = ""
		}
		if !boolPtrOrTrue(edit.ShowInGraphQL) {
			gqlChk = ""
		}
		if !edit.HasArchive {
			archChk = ""
		}
		if edit.Hierarchical {
			hierChk = " checked"
		}
		if edit.DedicatedTable {
			dedTblChk = " checked"
		}
		if !edit.SupportsBlocks {
			blkChk = ""
		}
		if !edit.SupportsExcerpt {
			excChk = ""
		}
		if !edit.SupportsMedia {
			medChk = ""
		}
		if edit.SupportsComments {
			cmtChk = " checked"
		}
	}

	fmt.Fprintf(&b, `<div class="form-field form-required"><label for="cpt-title">Plural Label *</label><input id="cpt-title" type="text" name="title" value="%s" placeholder="e.g. Case Studies" data-rg-cpt-plural="true" required></div>`, html.EscapeString(titleVal))
	fmt.Fprintf(&b, `<div class="form-field form-required"><label for="cpt-sing">Singular Label *</label><input id="cpt-sing" type="text" name="singular_title" value="%s" placeholder="e.g. Case Study" data-rg-cpt-singular="true" required></div>`, html.EscapeString(singVal))
	fmt.Fprintf(&b, `<div class="form-field form-required"><label for="cpt-slug">Post Type Key (Slug) *</label><input id="cpt-slug" type="text" name="slug" value="%s" placeholder="e.g. case-study" autocorrect="off" autocapitalize="none" spellcheck="false" data-rg-cpt-slug="true" required></div>`, html.EscapeString(slugVal))
	fmt.Fprintf(&b, `<div class="form-field"><label for="cpt-menu">Menu Label</label><input id="cpt-menu" type="text" name="menu_label" value="%s" placeholder="Auto-populated from Plural Label"></div>`, html.EscapeString(menuLbl))
	fmt.Fprintf(&b, `<div class="form-field"><label for="cpt-placeholder">Editor Title Placeholder</label><input id="cpt-placeholder" type="text" name="title_placeholder" value="%s" placeholder="e.g. Enter client or project title"></div>`, html.EscapeString(titlePlaceholder))

	b.WriteString(`<div class="form-field"><label for="cpt-icon">Menu Icon (38 Geometric SVGs)</label><div class="rg-acf-icon-picker" data-rg-acf-icon-picker="menu_icon">`)
	fmt.Fprintf(&b, `<span class="rg-acf-icon-preview" data-rg-icon-preview="true">%s</span>`, RenderIconSVG(iconVal, 20))
	b.WriteString(`<select id="cpt-icon" name="menu_icon" data-rg-icon-select="true">`)
	for _, ic := range AllIconOptions() {
		sel := ""
		if iconVal == ic.Value {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s (%s)</option>`, html.EscapeString(ic.Value), sel, html.EscapeString(ic.Label), html.EscapeString(ic.Value))
	}
	b.WriteString(`</select></div></div>`)

	// Per-Label Override Drawer
	b.WriteString(`<details class="rg-acf-accordion"><summary>UI Labels Override Drawer (Auto-Generated Defaults)</summary><div class="rg-acf-accordion-content">`)
	resolvedLabels := BuildContentTypeLabels(firstNonEmpty(singVal, "Item"), firstNonEmpty(titleVal, "Items"), labelsMap)
	for _, lk := range [][2]string{
		{"add_new_item", "Add New Item"},
		{"edit_item", "Edit Item"},
		{"view_item", "View Item"},
		{"all_items", "All Items"},
		{"search_items", "Search Items"},
		{"not_found", "Not Found"},
		{"archives", "Archives Heading"},
	} {
		curL := ""
		if labelsMap != nil {
			curL = labelsMap[lk[0]]
		}
		fmt.Fprintf(&b, `<div class="form-field"><label for="cpt-lbl-%s">%s</label><input id="cpt-lbl-%s" type="text" name="label_%s" value="%s" placeholder="%s"></div>`,
			lk[0], lk[1], lk[0], lk[0], html.EscapeString(curL), html.EscapeString(resolvedLabels[lk[0]]))
	}
	b.WriteString(`</div></details>`)

	// URL Rewrites & Archive Query Defaults
	b.WriteString(`<details class="rg-acf-accordion" open><summary>Permalinks, Rewrite Patterns &amp; Faceted Archive Defaults</summary><div class="rg-acf-accordion-content">`)
	fmt.Fprintf(&b, `<div class="form-field"><label for="cpt-rew">URL Rewrite Base</label><input id="cpt-rew" type="text" name="rewrite_slug" value="%s" placeholder="e.g. case-studies" autocorrect="off" autocapitalize="none" spellcheck="false"></div>`, html.EscapeString(rewSlug))
	fmt.Fprintf(&b, `<div class="form-field"><label for="cpt-rew-pat">Custom Permalink Pattern</label><input id="cpt-rew-pat" type="text" name="rewrite_pattern" value="%s" placeholder="e.g. /case-studies/%%industry%%/%%postname%%/" autocorrect="off" autocapitalize="none" spellcheck="false"><p>Supports <code>%%postname%%</code>, <code>%%year%%</code>, <code>%%monthnum%%</code>, <code>%%day%%</code>, and <code>%%&lt;taxonomy&gt;%%</code>.</p></div>`, html.EscapeString(rewPat))
	fmt.Fprintf(&b, `<div class="form-field"><label for="cpt-arch">Archive URL Slug</label><input id="cpt-arch" type="text" name="archive_slug" value="%s" placeholder="e.g. case-studies" autocorrect="off" autocapitalize="none" spellcheck="false"></div>`, html.EscapeString(archSlug))
	fmt.Fprintf(&b, `<div class="form-field"><label for="cpt-arch-sort">Archive Default Sort Field</label><input id="cpt-arch-sort" type="text" name="archive_sort_field" value="%s" placeholder="updated_at, title, menu_order, or meta:&lt;field&gt;"></div>`, html.EscapeString(archSortField))
	b.WriteString(`<div class="form-field"><label for="cpt-arch-dir">Archive Sort Direction</label><select id="cpt-arch-dir" name="archive_sort_dir">`)
	for _, sd := range [][2]string{{"desc", "Descending (Newest / Highest)"}, {"asc", "Ascending (A–Z / Lowest)"}} {
		sel := ""
		if archSortDir == sd[0] {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, sd[0], sel, sd[1])
	}
	b.WriteString(`</select></div>`)
	fmt.Fprintf(&b, `<div class="form-field"><label for="cpt-arch-pp">Archive Items Per Page</label><input id="cpt-arch-pp" type="number" class="small-text" name="archive_per_page" min="1" max="100" value="%d"></div>`, archPerPage)
	fmt.Fprintf(&b, `<div class="form-field"><label for="cpt-facets">Archive Faceted Filter Fields (comma-separated)</label><input id="cpt-facets" type="text" name="archive_facet_fields" value="%s" placeholder="e.g. industry, region, tier"></div>`, html.EscapeString(archFacets))
	b.WriteString(`</div></details>`)

	// Editorial Workflow, Starter Pattern & SQL Storage Mode
	b.WriteString(`<details class="rg-acf-accordion"><summary>Workflow Statuses, Block Template Lock &amp; Dedicated SQL Table</summary><div class="rg-acf-accordion-content">`)
	fmt.Fprintf(&b, `<div class="form-field"><label for="cpt-statuses">Custom Editorial Statuses (<code>slug:Label</code> CSV)</label><input id="cpt-statuses" type="text" name="custom_statuses_csv" value="%s" placeholder="e.g. legal_review:Legal Review, approved:Approved"></div>`, html.EscapeString(statusesCSV))
	fmt.Fprintf(&b, `<div class="form-field"><label for="cpt-wf">Workflow Transitions JSON (optional)</label><input id="cpt-wf" type="text" name="workflow_transitions_json" class="code" value="%s" placeholder="{&quot;draft&quot;:[&quot;legal_review&quot;],&quot;legal_review&quot;:[&quot;published&quot;]}"></div>`, html.EscapeString(wfJSON))
	b.WriteString(`<div class="form-field"><label for="cpt-pat">Default Starter Block Pattern</label><select id="cpt-pat" name="default_pattern_slug"><option value="">— Blank Paragraph —</option>`)
	for _, pat := range patterns {
		sel := ""
		if defPattern == pat.Slug {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s (%s)</option>`, html.EscapeString(pat.Slug), sel, html.EscapeString(pat.Title), html.EscapeString(pat.Slug))
	}
	b.WriteString(`</select></div>`)
	b.WriteString(`<div class="form-field"><label for="cpt-lock">Block Template Lock</label><select id="cpt-lock" name="template_lock">`)
	for _, lk := range [][2]string{{"", "Unlocked"}, {"insert", "Prevent Inserting / Removing Blocks"}, {"all", "Lock All Block Movement & Insertion"}} {
		sel := ""
		if tplLock == lk[0] {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, lk[0], sel, lk[1])
	}
	b.WriteString(`</select></div>`)
	fmt.Fprintf(&b, `<label class="inline-check-label"><input type="checkbox" name="dedicated_table" value="true"%s> Materialize Dedicated SQL Table (<code>admin_cpt_&lt;slug&gt;</code>) for high-volume analytics/BI</label>`, dedTblChk)
	b.WriteString(`</div></details>`)

	fmt.Fprintf(&b, `<div class="form-field"><label for="cpt-desc">Description</label><textarea id="cpt-desc" name="description" rows="2">%s</textarea></div>`, html.EscapeString(descVal))

	b.WriteString(`<fieldset class="rg-acf-fieldset"><legend>Visibility, APIs &amp; Editor Supports</legend>`)
	fmt.Fprintf(&b, `<label class="inline-check-label"><input type="checkbox" name="public" value="true"%s> Publicly Queryable</label><br>`, pubChk)
	fmt.Fprintf(&b, `<label class="inline-check-label"><input type="checkbox" name="show_in_menu" value="true"%s> Show in Admin Sidebar</label><br>`, menuChk)
	fmt.Fprintf(&b, `<label class="inline-check-label"><input type="checkbox" name="has_archive" value="true"%s> Enable Front-End Archive</label><br>`, archChk)
	fmt.Fprintf(&b, `<label class="inline-check-label"><input type="checkbox" name="hierarchical" value="true"%s> Hierarchical (Parent/Child Tree like Pages)</label><br>`, hierChk)
	fmt.Fprintf(&b, `<label class="inline-check-label"><input type="checkbox" name="show_in_rest" value="true"%s> Show in Headless REST &amp; OpenAPI</label><br>`, restChk)
	fmt.Fprintf(&b, `<label class="inline-check-label"><input type="checkbox" name="show_in_graphql" value="true"%s> Show in Dynamic GraphQL Schema</label><br>`, gqlChk)
	fmt.Fprintf(&b, `<label class="inline-check-label"><input type="checkbox" name="supports" value="blocks"%s> Block Editor</label> `, blkChk)
	fmt.Fprintf(&b, `<label class="inline-check-label"><input type="checkbox" name="supports" value="excerpt"%s> Excerpt</label> `, excChk)
	fmt.Fprintf(&b, `<label class="inline-check-label"><input type="checkbox" name="supports" value="media"%s> Featured Image</label> `, medChk)
	fmt.Fprintf(&b, `<label class="inline-check-label"><input type="checkbox" name="supports" value="comments"%s> Comments</label>`, cmtChk)
	b.WriteString(`</fieldset>`)

	if len(taxonomies) > 0 {
		b.WriteString(`<fieldset class="rg-acf-fieldset"><legend>Attached Taxonomies</legend>`)
		for _, tx := range taxonomies {
			chk := ""
			if slices.Contains(attachedTxs, tx.Slug) {
				chk = " checked"
			}
			fmt.Fprintf(&b, `<label class="inline-check-label"><input type="checkbox" name="taxonomies" value="%s"%s> %s (<code>%s</code>)</label><br>`,
				html.EscapeString(tx.Slug), chk, html.EscapeString(tx.Title), html.EscapeString(tx.Slug))
		}
		b.WriteString(`</fieldset>`)
	}
	fmt.Fprintf(&b, `<div class="form-field"><label for="cpt-cap">Capability Base</label><input id="cpt-cap" type="text" name="capability_type" value="%s" autocorrect="off" autocapitalize="none" spellcheck="false"></div>`, html.EscapeString(capType))
	b.WriteString(`<p class="submit"><button type="submit" class="button button-primary">Save Post Type</button></p></form></div></div></div>`)

	b.WriteString(`<div id="col-right"><div class="col-wrap">`)
	b.WriteString(`<table class="wp-list-table widefat fixed striped"><thead><tr><th scope="col" class="column-primary">Post Type</th><th scope="col">Key &amp; Permalink</th><th scope="col">Taxonomies &amp; Storage</th><th scope="col" class="num">Entries</th></tr></thead><tbody>`)
	for _, ct := range types {
		txList := "—"
		if len(ct.Taxonomies) > 0 {
			txList = html.EscapeString(strings.Join(ct.Taxonomies, ", "))
		}
		if ct.DedicatedTable {
			txList += ` <span class="rg-badge">SQL Table</span>`
		}
		originBadge := "Built-in / Code"
		if ct.Dynamic {
			originBadge = "Dynamic (CPT Studio)"
		}
		permPreview := "/" + firstNonEmpty(ct.RewriteSlug, ct.Slug) + "/"
		if ct.RewritePattern != "" {
			permPreview = ct.RewritePattern
		}
		b.WriteString(`<tr>`)
		fmt.Fprintf(&b, `<td class="column-primary">%s <strong><a class="row-title" href="%s/cms/%s">%s</a></strong> <span class="description">(%s)</span>`,
			RenderIconSVG(firstNonEmpty(ct.MenuIcon, "cpt"), 16), html.EscapeString(prefix), url.PathEscape(ct.Slug), html.EscapeString(ct.Title), originBadge)
		b.WriteString(`<div class="row-actions">`)
		fmt.Fprintf(&b, `<span><a href="%s/cms/%s">View Entries</a> | <a href="%s/cms/%s/new">Add New</a></span>`,
			html.EscapeString(prefix), url.PathEscape(ct.Slug), html.EscapeString(prefix), url.PathEscape(ct.Slug))
		if ct.Slug != "post" && ct.Slug != "page" {
			fmt.Fprintf(&b, ` | <span class="edit"><a href="%s?edit=%s">Configure</a></span>`, html.EscapeString(base), url.QueryEscape(ct.Slug))
			if ct.Dynamic {
				fmt.Fprintf(&b, ` | <span class="trash"><form method="post" action="%s/%s/delete" class="inline-form"><input type="hidden" name="_csrf" value="%s"><button type="submit" class="button-link button-link-delete">Delete</button></form></span>`,
					html.EscapeString(base), url.PathEscape(ct.Slug), html.EscapeString(csrfToken))
			}
		}
		b.WriteString(`</div></td>`)
		fmt.Fprintf(&b, `<td><code>%s</code><br><span class="description">%s</span></td>`, html.EscapeString(ct.Slug), html.EscapeString(permPreview))
		fmt.Fprintf(&b, `<td>%s</td>`, txList)
		fmt.Fprintf(&b, `<td class="num"><a href="%s/cms/%s">%d</a></td></tr>`, html.EscapeString(prefix), url.PathEscape(ct.Slug), counts[ct.Slug])
	}
	b.WriteString(`</tbody></table></div></div></div>`)
	return b.String()
}

// --- 4. Next-Generation Custom Taxonomies Studio (/admin/acf/taxonomies) ---

func renderACFTaxonomiesBody(prefix string, taxonomies []TaxonomySpec, contentTypes []ContentTypeSpec, resources []ResourceSpec, termCounts map[string]int, edit *TaxonomySpec, csrfToken string) string {
	base := prefix + "/acf/taxonomies"
	var b strings.Builder
	b.WriteString(renderACFStudioNavTabs(prefix, "taxonomies"))
	b.WriteString(`<h1 class="wp-heading-inline">Custom Taxonomies Studio</h1><hr class="wp-header-end">`)

	b.WriteString(`<div id="col-container" class="wp-clearfix"><div id="col-left"><div class="col-wrap"><div class="form-wrap">`)
	if edit != nil {
		fmt.Fprintf(&b, `<h2>Edit Taxonomy: %s</h2>`, html.EscapeString(edit.Title))
	} else {
		b.WriteString(`<h2>Add New Taxonomy</h2>`)
	}
	fmt.Fprintf(&b, `<form method="post" action="%s"><input type="hidden" name="_csrf" value="%s">`, html.EscapeString(base), html.EscapeString(csrfToken))
	slugVal, titleVal, singVal, descVal, rewSlug, defTerm := "", "", "", "", "", ""
	hierChk, colChk, pubChk, restChk, gqlChk := " checked", " checked", " checked", " checked", " checked"
	exclChk, sortChk := "", " checked"
	var objTypes []string
	if edit != nil {
		slugVal = edit.Slug
		titleVal = edit.Title
		singVal = edit.SingularTitle
		descVal = edit.Description
		rewSlug = edit.RewriteSlug
		defTerm = edit.DefaultTermSlug
		objTypes = edit.ObjectTypes
		if !edit.Hierarchical {
			hierChk = ""
		}
		if edit.Exclusive {
			exclChk = " checked"
		}
		if !edit.SortableTerms {
			sortChk = ""
		}
		if !edit.ShowAdminColumn {
			colChk = ""
		}
		if !boolPtrOrTrue(edit.Public) {
			pubChk = ""
		}
		if !boolPtrOrTrue(edit.ShowInREST) {
			restChk = ""
		}
		if !boolPtrOrTrue(edit.ShowInGraphQL) {
			gqlChk = ""
		}
	}
	fmt.Fprintf(&b, `<div class="form-field form-required"><label for="tx-title">Plural Label *</label><input id="tx-title" type="text" name="title" value="%s" placeholder="e.g. Industries" required></div>`, html.EscapeString(titleVal))
	fmt.Fprintf(&b, `<div class="form-field form-required"><label for="tx-sing">Singular Label *</label><input id="tx-sing" type="text" name="singular_title" value="%s" placeholder="e.g. Industry" required></div>`, html.EscapeString(singVal))
	fmt.Fprintf(&b, `<div class="form-field form-required"><label for="tx-slug">Taxonomy Key *</label><input id="tx-slug" type="text" name="slug" value="%s" placeholder="e.g. industry" autocorrect="off" autocapitalize="none" spellcheck="false" required></div>`, html.EscapeString(slugVal))
	fmt.Fprintf(&b, `<div class="form-field"><label for="tx-rew">Rewrite Slug</label><input id="tx-rew" type="text" name="rewrite_slug" value="%s" placeholder="e.g. industry" autocorrect="off" autocapitalize="none" spellcheck="false"></div>`, html.EscapeString(rewSlug))
	fmt.Fprintf(&b, `<div class="form-field"><label for="tx-def">Default Term Slug (auto-assigned when empty)</label><input id="tx-def" type="text" name="default_term_slug" value="%s" placeholder="e.g. general" autocorrect="off" autocapitalize="none" spellcheck="false"></div>`, html.EscapeString(defTerm))
	fmt.Fprintf(&b, `<div class="form-field"><label for="tx-desc">Description</label><textarea id="tx-desc" name="description" rows="2">%s</textarea></div>`, html.EscapeString(descVal))

	b.WriteString(`<fieldset class="rg-acf-fieldset"><legend>Poly-Object Attachment (Post Types, Media, Users &amp; Resources)</legend>`)
	for _, ct := range contentTypes {
		chk := ""
		if slices.Contains(objTypes, ct.Slug) {
			chk = " checked"
		}
		fmt.Fprintf(&b, `<label class="inline-check-label"><input type="checkbox" name="object_types" value="%s"%s> %s (<code>%s</code>)</label><br>`,
			html.EscapeString(ct.Slug), chk, html.EscapeString(ct.Title), html.EscapeString(ct.Slug))
	}
	for _, sysObj := range [][2]string{{"media", "Media Attachments"}, {"user", "Users & Profiles"}} {
		chk := ""
		if slices.Contains(objTypes, sysObj[0]) {
			chk = " checked"
		}
		fmt.Fprintf(&b, `<label class="inline-check-label"><input type="checkbox" name="object_types" value="%s"%s> %s (<code>%s</code>)</label><br>`,
			sysObj[0], chk, sysObj[1], sysObj[0])
	}
	for _, rs := range resources {
		val := "resource:" + rs.Slug
		chk := ""
		if slices.Contains(objTypes, val) {
			chk = " checked"
		}
		fmt.Fprintf(&b, `<label class="inline-check-label"><input type="checkbox" name="object_types" value="%s"%s> Resource: %s (<code>%s</code>)</label><br>`,
			html.EscapeString(val), chk, html.EscapeString(rs.Title), html.EscapeString(val))
	}
	b.WriteString(`</fieldset>`)

	b.WriteString(`<fieldset class="rg-acf-fieldset"><legend>Selection Mode, Ordering &amp; APIs</legend>`)
	fmt.Fprintf(&b, `<label class="inline-check-label"><input type="checkbox" name="hierarchical" value="true"%s> Hierarchical (Parent/Child Tree)</label><br>`, hierChk)
	fmt.Fprintf(&b, `<label class="inline-check-label"><input type="checkbox" name="exclusive" value="true"%s> Exclusive Single-Term Mode (Radio Picker)</label><br>`, exclChk)
	fmt.Fprintf(&b, `<label class="inline-check-label"><input type="checkbox" name="sortable_terms" value="true"%s> Sortable Custom Term Order</label><br>`, sortChk)
	fmt.Fprintf(&b, `<label class="inline-check-label"><input type="checkbox" name="show_admin_column" value="true"%s> Show Column in List Table</label><br>`, colChk)
	fmt.Fprintf(&b, `<label class="inline-check-label"><input type="checkbox" name="public" value="true"%s> Public Archive Route</label><br>`, pubChk)
	fmt.Fprintf(&b, `<label class="inline-check-label"><input type="checkbox" name="show_in_rest" value="true"%s> Show in REST API</label><br>`, restChk)
	fmt.Fprintf(&b, `<label class="inline-check-label"><input type="checkbox" name="show_in_graphql" value="true"%s> Show in GraphQL</label>`, gqlChk)
	b.WriteString(`</fieldset>`)
	b.WriteString(`<p class="submit"><button type="submit" class="button button-primary">Save Taxonomy</button></p></form></div></div></div>`)

	b.WriteString(`<div id="col-right"><div class="col-wrap">`)
	b.WriteString(`<table class="wp-list-table widefat fixed striped"><thead><tr><th scope="col" class="column-primary">Taxonomy</th><th scope="col">Key &amp; Mode</th><th scope="col">Attached Targets</th><th scope="col" class="num">Terms</th></tr></thead><tbody>`)
	for _, tx := range taxonomies {
		objs := "—"
		if len(tx.ObjectTypes) > 0 {
			objs = html.EscapeString(strings.Join(tx.ObjectTypes, ", "))
		}
		b.WriteString(`<tr>`)
		fmt.Fprintf(&b, `<td class="column-primary"><strong><a class="row-title" href="%s/taxonomies?taxonomy=%s">%s</a></strong>`,
			html.EscapeString(prefix), url.QueryEscape(tx.Slug), html.EscapeString(tx.Title))
		b.WriteString(`<div class="row-actions">`)
		fmt.Fprintf(&b, `<span><a href="%s/taxonomies?taxonomy=%s">Manage Terms</a></span>`, html.EscapeString(prefix), url.QueryEscape(tx.Slug))
		if tx.Slug != "category" && tx.Slug != "tag" {
			fmt.Fprintf(&b, ` | <span class="edit"><a href="%s?edit=%s">Configure</a></span>`, html.EscapeString(base), url.QueryEscape(tx.Slug))
			if tx.Dynamic {
				fmt.Fprintf(&b, ` | <span class="trash"><form method="post" action="%s/%s/delete" class="inline-form"><input type="hidden" name="_csrf" value="%s"><button type="submit" class="button-link button-link-delete">Delete</button></form></span>`,
					html.EscapeString(base), url.PathEscape(tx.Slug), html.EscapeString(csrfToken))
			}
		}
		b.WriteString(`</div></td>`)
		fmt.Fprintf(&b, `<td><code>%s</code></td><td>%s</td><td class="num"><a href="%s/taxonomies?taxonomy=%s">%d</a></td></tr>`,
			html.EscapeString(tx.Slug), objs, html.EscapeString(prefix), url.QueryEscape(tx.Slug), termCounts[tx.Slug])
	}
	b.WriteString(`</tbody></table></div></div></div>`)
	return b.String()
}

// --- 5. Options Pages Studio (/admin/acf/options-pages) & Live Options Page View (/admin/options/{slug}) ---

func renderACFOptionsPagesBody(prefix string, pages []OptionsPageSpec, contentTypes []ContentTypeSpec, edit *OptionsPageSpec, csrfToken string) string {
	base := prefix + "/acf/options-pages"
	var b strings.Builder
	b.WriteString(renderACFStudioNavTabs(prefix, "options-pages"))
	b.WriteString(`<h1 class="wp-heading-inline">Options Pages</h1><hr class="wp-header-end">`)

	b.WriteString(`<div id="col-container" class="wp-clearfix"><div id="col-left"><div class="col-wrap"><div class="form-wrap">`)
	if edit != nil {
		fmt.Fprintf(&b, `<h2>Edit Options Page: %s</h2>`, html.EscapeString(edit.PageTitle))
	} else {
		b.WriteString(`<h2>Add New Options Page</h2>`)
	}
	fmt.Fprintf(&b, `<form method="post" action="%s"><input type="hidden" name="_csrf" value="%s">`, html.EscapeString(base), html.EscapeString(csrfToken))
	pTitle, mTitle, slugVal, parentVal, capVal, btnVal := "", "", "", "", "manage_options", "Save Changes"
	if edit != nil {
		pTitle = edit.PageTitle
		mTitle = edit.MenuTitle
		slugVal = edit.Slug
		parentVal = edit.ParentSlug
		capVal = edit.Capability
		btnVal = edit.UpdateButton
	}
	fmt.Fprintf(&b, `<div class="form-field form-required"><label for="op-ptitle">Page Title *</label><input id="op-ptitle" type="text" name="page_title" value="%s" placeholder="e.g. Brand &amp; Global CTA Settings" required></div>`, html.EscapeString(pTitle))
	fmt.Fprintf(&b, `<div class="form-field"><label for="op-mtitle">Menu Title</label><input id="op-mtitle" type="text" name="menu_title" value="%s" placeholder="e.g. Brand &amp; CTA"></div>`, html.EscapeString(mTitle))
	fmt.Fprintf(&b, `<div class="form-field form-required"><label for="op-slug">Menu Slug *</label><input id="op-slug" type="text" name="slug" value="%s" placeholder="e.g. brand-settings" autocorrect="off" autocapitalize="none" spellcheck="false" required></div>`, html.EscapeString(slugVal))

	b.WriteString(`<div class="form-field"><label for="op-parent">Parent Menu</label><select id="op-parent" name="parent_slug">`)
	parentOpts := [][2]string{{"", "No Parent (Top-Level Sidebar Menu)"}, {"settings", "Settings"}}
	for _, ct := range contentTypes {
		if ct.Slug != "post" && ct.Slug != "page" {
			parentOpts = append(parentOpts, [2]string{"cms:" + ct.Slug, "Post Type: " + ct.Title})
		}
	}
	for _, po := range parentOpts {
		sel := ""
		if parentVal == po[0] {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(po[0]), sel, html.EscapeString(po[1]))
	}
	b.WriteString(`</select></div>`)
	fmt.Fprintf(&b, `<div class="form-field"><label for="op-cap">Required Capability</label><input id="op-cap" type="text" name="capability" value="%s" autocorrect="off" autocapitalize="none" spellcheck="false"></div>`, html.EscapeString(capVal))
	fmt.Fprintf(&b, `<div class="form-field"><label for="op-btn">Update Button Label</label><input id="op-btn" type="text" name="update_button" value="%s"></div>`, html.EscapeString(btnVal))
	b.WriteString(`<p class="submit"><button type="submit" class="button button-primary">Save Options Page</button></p></form></div></div></div>`)

	b.WriteString(`<div id="col-right"><div class="col-wrap">`)
	b.WriteString(`<table class="wp-list-table widefat fixed striped"><thead><tr><th scope="col" class="column-primary">Page Title</th><th scope="col">Slug</th><th scope="col">Location Rule Target</th><th scope="col">Parent</th></tr></thead><tbody>`)
	if len(pages) == 0 {
		b.WriteString(`<tr class="no-items"><td colspan="4">No structured Options Pages registered yet.</td></tr>`)
	}
	for _, op := range pages {
		viewHref := prefix + "/options/" + url.PathEscape(op.Slug)
		parentLbl := op.ParentSlug
		if parentLbl == "" {
			parentLbl = "Top-Level"
		}
		b.WriteString(`<tr>`)
		fmt.Fprintf(&b, `<td class="column-primary"><strong><a class="row-title" href="%s">%s</a></strong><div class="row-actions"><span><a href="%s">Open Options Page</a></span> | <span class="edit"><a href="%s?edit=%s">Configure</a></span>`,
			html.EscapeString(viewHref), html.EscapeString(op.PageTitle), html.EscapeString(viewHref), html.EscapeString(base), url.QueryEscape(op.Slug))
		if op.Dynamic {
			fmt.Fprintf(&b, ` | <span class="trash"><form method="post" action="%s/%s/delete" class="inline-form"><input type="hidden" name="_csrf" value="%s"><button type="submit" class="button-link button-link-delete">Delete</button></form></span>`,
				html.EscapeString(base), url.PathEscape(op.Slug), html.EscapeString(csrfToken))
		}
		b.WriteString(`</div></td>`)
		fmt.Fprintf(&b, `<td><code>%s</code></td><td><code>options_page == %s</code></td><td>%s</td></tr>`,
			html.EscapeString(op.Slug), html.EscapeString(op.Slug), html.EscapeString(parentLbl))
	}
	b.WriteString(`</tbody></table></div></div></div>`)
	return b.String()
}

func renderACFOptionsPageViewBody(
	prefix string,
	op OptionsPageSpec,
	groups []FieldGroupSpec,
	values Record,
	verr *ValidationError,
	pr *Principal,
	media []MediaItem,
	terms []Term,
	allContent []ContentItem,
	authors []UserAccount,
	csrfToken string,
) string {
	actionURL := prefix + "/options/" + url.PathEscape(op.Slug)
	var b strings.Builder
	fmt.Fprintf(&b, `<h1 class="wp-heading-inline">%s</h1>`, html.EscapeString(op.PageTitle))
	if pCan := pr == nil || pr.IsSuperAdmin || pr.HasPermission("manage_options"); pCan {
		fmt.Fprintf(&b, `<a class="page-title-action" href="%s/acf/field-groups">Manage Field Groups</a>`, html.EscapeString(prefix))
	}
	b.WriteString(`<hr class="wp-header-end">`)
	if op.Description != "" {
		fmt.Fprintf(&b, `<p class="description">%s</p>`, html.EscapeString(op.Description))
	}

	fmt.Fprintf(&b, `<form id="rg-acf-options-form" method="post" action="%s" data-rg-acf-form-scope="true" novalidate>`, html.EscapeString(actionURL))
	fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s">`, html.EscapeString(csrfToken))
	b.WriteString(`<div id="poststuff"><div id="post-body" class="metabox-holder columns-2"><div id="post-body-content">`)

	if len(groups) == 0 {
		b.WriteString(`<div class="postbox"><div class="inside"><p>No active Field Groups currently target <code>options_page == ` + html.EscapeString(op.Slug) + `</code>. Create one under <a href="` + html.EscapeString(prefix) + `/acf/field-groups/new">Custom Fields &rarr; Add New</a>.</p></div></div>`)
	} else {
		b.WriteString(renderACFFieldGroupsForPositionHTML(groups, "", values, verr, pr, media, terms, allContent, authors, ""))
	}
	b.WriteString(`</div>`)

	b.WriteString(`<div id="postbox-container-1" class="postbox-container">`)
	b.WriteString(`<div id="submitdiv" class="postbox">`)
	b.WriteString(renderPostboxHeader("Publish Options"))
	b.WriteString(`<div class="inside"><p class="description">Changes apply immediately across templates, REST endpoints, and theme bindings.</p>`)
	fmt.Fprintf(&b, `<div id="major-publishing-actions"><div></div><div><button type="submit" class="button button-primary">%s</button></div></div>`, html.EscapeString(op.UpdateButton))
	b.WriteString(`</div></div>`)
	b.WriteString(renderACFFieldGroupsForPositionHTML(groups, "side", values, verr, pr, media, terms, allContent, authors, ""))
	b.WriteString(`</div></div></div></form>`)
	return b.String()
}

// --- 6. Tools, Local JSON Sync & Go Struct Codegen (/admin/acf/tools) ---

func renderACFToolsBody(prefix, jsonDir string, statuses []ACFLocalJSONItemStatus, bundleJSON, goStructs, csrfToken string) string {
	base := prefix + "/acf/tools"
	var b strings.Builder
	b.WriteString(renderACFStudioNavTabs(prefix, "tools"))
	b.WriteString(`<h1 class="wp-heading-inline">Custom Fields Tools &amp; Local JSON</h1><hr class="wp-header-end">`)

	b.WriteString(`<div class="metabox-holder rg-grid-2">`)

	// Left: Local JSON Git Sync
	b.WriteString(`<div class="postbox">`)
	b.WriteString(renderPostboxHeader("Local JSON Git Synchronization"))
	b.WriteString(`<div class="inside">`)
	if jsonDir != "" {
		fmt.Fprintf(&b, `<p class="description">Active Local JSON directory: <code>%s</code></p>`, html.EscapeString(jsonDir))
	} else {
		b.WriteString(`<p class="description">Configure <code>Config.ACFJSONDir</code> or <code>Config.DataDir</code> to persist individual <code>group_*.json</code> files for Git review.</p>`)
	}
	b.WriteString(`<table class="wp-list-table widefat fixed striped"><thead><tr><th>File</th><th>Title</th><th>Sync Status</th></tr></thead><tbody>`)
	if len(statuses) == 0 {
		b.WriteString(`<tr><td colspan="3">No field groups registered yet.</td></tr>`)
	}
	for _, st := range statuses {
		fmt.Fprintf(&b, `<tr><td><code>%s</code></td><td>%s</td><td><strong>%s</strong></td></tr>`,
			html.EscapeString(st.Filename), html.EscapeString(st.Title), html.EscapeString(st.Status))
	}
	b.WriteString(`</tbody></table>`)
	fmt.Fprintf(&b, `<p class="submit"><form method="post" action="%s" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="tool_action" value="sync_export"><button type="submit" class="button button-primary">Write All to Local JSON</button></form> `,
		html.EscapeString(base), html.EscapeString(csrfToken))
	fmt.Fprintf(&b, `<form method="post" action="%s" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="tool_action" value="sync_import"><button type="submit" class="button">Import from Local JSON</button></form></p>`,
		html.EscapeString(base), html.EscapeString(csrfToken))
	b.WriteString(`</div></div>`)

	// Right: Schema Bundle Export / Import
	b.WriteString(`<div class="postbox">`)
	b.WriteString(renderPostboxHeader("Portable Schema Bundle (Export / Import)"))
	b.WriteString(`<div class="inside">`)
	fmt.Fprintf(&b, `<p><a class="button button-primary" href="%s/api/acf/schema-export">Download Schema JSON Bundle</a> <a class="button" href="%s/api/acf/go-types?download=1">Download Go Structs (<code>.go</code>)</a></p>`,
		html.EscapeString(prefix), html.EscapeString(prefix))
	fmt.Fprintf(&b, `<form method="post" action="%s"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="tool_action" value="import_bundle">`,
		html.EscapeString(base), html.EscapeString(csrfToken))
	fmt.Fprintf(&b, `<label for="acf-bundle-input"><strong>Import or Inspect Schema Bundle JSON</strong></label><textarea id="acf-bundle-input" name="bundle_json" rows="8" class="large-text code" spellcheck="false">%s</textarea>`, html.EscapeString(bundleJSON))
	b.WriteString(`<p class="submit"><button type="submit" class="button">Import Schema Bundle</button></p></form></div></div>`)
	b.WriteString(`</div>`)

	b.WriteString(`<div class="postbox">`)
	b.WriteString(renderPostboxHeader("Generated Go Domain Structs"))
	b.WriteString(`<div class="inside">`)
	fmt.Fprintf(&b, `<textarea id="acf-tools-go-code" rows="12" class="large-text code" readonly>%s</textarea>`, html.EscapeString(goStructs))
	b.WriteString(`<p><button type="button" class="button" data-rg-copy-target="acf-tools-go-code">Copy Go Types to Clipboard</button></p></div></div>`)
	return b.String()
}

// --- Shared Rich ACF Field Groups Renderer (Block Editor, Classic Editor & Options Pages) ---

func renderACFFieldGroupsForPositionHTML(
	groups []FieldGroupSpec,
	position string, // "acf_after_title" | "normal" | "side" | "" (all non-side)
	values Record,
	verr *ValidationError,
	pr *Principal,
	media []MediaItem,
	terms []Term,
	allContent []ContentItem,
	authors []UserAccount,
	formID string,
) string {
	var matched []FieldGroupSpec
	for _, fg := range groups {
		pos := fg.Position
		if pos == "" {
			pos = "normal"
		}
		if position == "" {
			if pos == "side" {
				continue
			}
		} else if pos != position {
			continue
		}
		matched = append(matched, fg)
	}
	if len(matched) == 0 {
		return ""
	}

	formAttr := ""
	if formID != "" {
		formAttr = fmt.Sprintf(` form="%s"`, html.EscapeString(formID))
	}

	var b strings.Builder
	for _, fg := range matched {
		seamless := fg.Style == "seamless"
		if !seamless {
			fmt.Fprintf(&b, `<div id="acf-%s" class="postbox rg-acf-postbox" data-rg-acf-group="%s">`,
				html.EscapeString(fg.Key), html.EscapeString(fg.Slug))
			b.WriteString(renderPostboxHeader(fg.Title))
			b.WriteString(`<div class="inside">`)
		} else {
			fmt.Fprintf(&b, `<div id="acf-%s" class="rg-acf-seamless" data-rg-acf-group="%s">`,
				html.EscapeString(fg.Key), html.EscapeString(fg.Slug))
		}
		if fg.Description != "" {
			fmt.Fprintf(&b, `<p class="description rg-acf-group-desc">%s</p>`, html.EscapeString(fg.Description))
		}
		b.WriteString(renderACFFieldSliceWithOrganizersHTML(fg.Slug, fg.Fields, values, verr, pr, media, terms, allContent, authors, formAttr))
		if !seamless {
			b.WriteString(`</div></div>`)
		} else {
			b.WriteString(`</div>`)
		}
	}
	return b.String()
}

func renderACFFieldSliceWithOrganizersHTML(
	scopePrefix string,
	fields []ACFFieldSpec,
	values Record,
	verr *ValidationError,
	pr *Principal,
	media []MediaItem,
	terms []Term,
	allContent []ContentItem,
	authors []UserAccount,
	formAttr string,
) string {
	// Detect if there are any ACFTab fields to group fields into accessible tabpanels
	hasTabs := false
	for _, f := range fields {
		if f.Type == ACFTab {
			hasTabs = true
			break
		}
	}
	if !hasTabs {
		return renderACFFieldListBodyHTML(scopePrefix, fields, values, verr, pr, media, terms, allContent, authors, formAttr)
	}

	type tabBucket struct {
		ID     string
		Label  string
		Fields []ACFFieldSpec
	}
	var preTab []ACFFieldSpec
	var buckets []tabBucket
	curIdx := -1
	for i, f := range fields {
		if f.Type == ACFTab {
			buckets = append(buckets, tabBucket{
				ID:    fmt.Sprintf("acf-tab-%s-%d", Slugify(scopePrefix), i),
				Label: f.Label,
			})
			curIdx = len(buckets) - 1
			continue
		}
		if curIdx < 0 {
			preTab = append(preTab, f)
		} else {
			buckets[curIdx].Fields = append(buckets[curIdx].Fields, f)
		}
	}

	var b strings.Builder
	if len(preTab) > 0 {
		b.WriteString(renderACFFieldListBodyHTML(scopePrefix, preTab, values, verr, pr, media, terms, allContent, authors, formAttr))
	}
	fmt.Fprintf(&b, `<div class="rg-acf-tabs-container" data-rg-acf-tabs="true"><div class="rg-acf-tablist" role="tablist" aria-label="%s tabs">`, html.EscapeString(scopePrefix))
	for idx, tb := range buckets {
		sel := "false"
		if idx == 0 {
			sel = "true"
		}
		fmt.Fprintf(&b, `<button type="button" class="rg-acf-tab-btn" role="tab" id="%s-btn" data-rg-acf-tab-target="%s" aria-controls="%s" aria-selected="%s">%s</button>`,
			html.EscapeString(tb.ID), html.EscapeString(tb.ID), html.EscapeString(tb.ID), sel, html.EscapeString(tb.Label))
	}
	b.WriteString(`</div>`)
	for idx, tb := range buckets {
		hid := " hidden"
		if idx == 0 {
			hid = ""
		}
		fmt.Fprintf(&b, `<div id="%s" class="rg-acf-tabpanel" role="tabpanel" aria-labelledby="%s-btn"%s>`,
			html.EscapeString(tb.ID), html.EscapeString(tb.ID), hid)
		b.WriteString(renderACFFieldListBodyHTML(tb.ID, tb.Fields, values, verr, pr, media, terms, allContent, authors, formAttr))
		b.WriteString(`</div>`)
	}
	b.WriteString(`</div>`)
	return b.String()
}

func renderACFFieldListBodyHTML(
	scopePrefix string,
	fields []ACFFieldSpec,
	values Record,
	verr *ValidationError,
	pr *Principal,
	media []MediaItem,
	terms []Term,
	allContent []ContentItem,
	authors []UserAccount,
	formAttr string,
) string {
	var b strings.Builder
	inAccordion := false
	closeAccordion := func() {
		if inAccordion {
			b.WriteString(`</div></div></details>`)
			inAccordion = false
		}
	}

	b.WriteString(`<div class="rg-acf-fields-grid" data-rg-acf-scope="true">`)
	for _, f := range fields {
		if f.Type == ACFAccordion {
			closeAccordion()
			b.WriteString(`</div>`)
			openAttr := ""
			if f.AccordionOpen {
				openAttr = " open"
			}
			fmt.Fprintf(&b, `<details class="rg-acf-accordion"%s><summary>%s</summary><div class="rg-acf-accordion-content"><div class="rg-acf-fields-grid" data-rg-acf-scope="true">`,
				openAttr, html.EscapeString(f.Label))
			inAccordion = true
			continue
		}
		b.WriteString(renderSingleACFFieldHTML(scopePrefix, f, values, verr, pr, media, terms, allContent, authors, formAttr, ""))
	}
	if inAccordion {
		closeAccordion()
	} else {
		b.WriteString(`</div>`)
	}
	return b.String()
}

func acfWidthClass(w int) string {
	switch {
	case w > 0 && w <= 25:
		return "rg-acf-w-25"
	case w > 25 && w <= 34:
		return "rg-acf-w-33"
	case w > 34 && w <= 50:
		return "rg-acf-w-50"
	case w > 50 && w <= 67:
		return "rg-acf-w-66"
	case w > 67 && w <= 75:
		return "rg-acf-w-75"
	default:
		return "rg-acf-w-100"
	}
}

func renderSingleACFFieldHTML(
	scopePrefix string,
	f ACFFieldSpec,
	values Record,
	verr *ValidationError,
	pr *Principal,
	media []MediaItem,
	terms []Term,
	allContent []ContentItem,
	authors []UserAccount,
	formAttr string,
	groupParentName string,
) string {
	var val any
	if values != nil {
		val = values[f.Name]
	}
	if val == nil && f.DefaultValue != nil {
		val = f.DefaultValue
	}

	canEdit := PrincipalCanEditACFField(pr, f)
	disabledAttr := ""
	if !canEdit {
		disabledAttr = " disabled"
	}

	visibleInitially := EvaluateACFConditionalGroups(f.ConditionalGroups, values)
	hiddenAttr := ""
	if !visibleInitially {
		hiddenAttr = " hidden"
	}
	condAttr := ""
	if len(f.ConditionalGroups) > 0 {
		condBytes, _ := json.Marshal(f.ConditionalGroups)
		condAttr = fmt.Sprintf(` data-acf-conditions="%s"`, html.EscapeString(string(condBytes)))
	}

	errKey := f.Name
	if groupParentName != "" {
		errKey = groupParentName + "." + f.Name
	}
	var fieldErrs []string
	if verr != nil {
		fieldErrs = verr.Errors[errKey]
	}
	ariaInvalid := ` aria-invalid="false"`
	if len(fieldErrs) > 0 {
		ariaInvalid = ` aria-invalid="true"`
	}

	domID := fmt.Sprintf("acf-%s-%s", Slugify(scopePrefix), f.Name)
	errID := domID + "-err"
	inputName := fmt.Sprintf("acf[%s]", f.Name)
	if groupParentName != "" {
		inputName = fmt.Sprintf("acf_group[%s][%s]", groupParentName, f.Name)
	}

	reqAttr := ""
	if f.Required && visibleInitially && canEdit {
		reqAttr = " required"
	}

	var b strings.Builder
	fmt.Fprintf(&b, `<div class="rg-acf-field %s" data-acf-field-name="%s" data-acf-field-type="%s"%s%s>`,
		acfWidthClass(f.WrapperWidth), html.EscapeString(f.Name), html.EscapeString(string(f.Type)), condAttr, hiddenAttr)

	// Label & Read-only RBAC badge
	b.WriteString(`<div class="rg-acf-label">`)
	fmt.Fprintf(&b, `<label for="%s">%s`, html.EscapeString(domID), html.EscapeString(f.Label))
	if f.Required {
		b.WriteString(` <span class="rg-acf-req" aria-hidden="true">*</span>`)
	}
	b.WriteString(`</label>`)
	if !canEdit {
		b.WriteString(` <span class="rg-acf-readonly-badge">Read-only for your role</span>`)
	}
	if f.Instructions != "" {
		fmt.Fprintf(&b, `<p class="description">%s</p>`, html.EscapeString(f.Instructions))
	}
	b.WriteString(`</div>`)

	b.WriteString(`<div class="rg-acf-input">`)
	if renderV11SpecialACFFieldControl(&b, domID, inputName, errID, formAttr, reqAttr, disabledAttr, ariaInvalid, f, val, values, canEdit) {
		// Handled by V11 advanced field control renderer.
	} else {
		switch f.Type {
		case ACFTextarea, ACFCode:
			rows := f.Rows
			if rows <= 0 {
				rows = 4
			}
			cls := "large-text"
			if f.Type == ACFCode {
				cls = "large-text code"
			}
			fmt.Fprintf(&b, `<textarea id="%s" name="%s" rows="%d" class="%s" placeholder="%s" data-error="%s"%s%s%s%s>%s</textarea>`,
				html.EscapeString(domID), html.EscapeString(inputName), rows, cls, html.EscapeString(f.Placeholder),
				html.EscapeString(errID), formAttr, reqAttr, disabledAttr, ariaInvalid, html.EscapeString(strOrEmpty(val)))

		case ACFTrueFalse:
			markerName := fmt.Sprintf("acf_present[%s]", f.Name)
			if groupParentName != "" {
				markerName = inputName + "_present"
			}
			if canEdit {
				fmt.Fprintf(&b, `<input type="hidden" name="%s" value="1"%s>`, html.EscapeString(markerName), formAttr)
			}
			chk := ""
			if !isACFValueEmpty(val) {
				chk = " checked"
			}
			toggleTxt := f.UIToggleText
			if toggleTxt == "" {
				toggleTxt = "Enabled"
			}
			fmt.Fprintf(&b, `<label class="rg-acf-switch"><input type="checkbox" id="%s" name="%s" value="1" data-acf-control="%s"%s%s%s> <span>%s</span></label>`,
				html.EscapeString(domID), html.EscapeString(inputName), html.EscapeString(f.Name), chk, formAttr, disabledAttr, html.EscapeString(toggleTxt))

		case ACFSelect:
			fmt.Fprintf(&b, `<select id="%s" name="%s" data-acf-control="%s" data-error="%s"%s%s%s%s>`,
				html.EscapeString(domID), html.EscapeString(inputName), html.EscapeString(f.Name), html.EscapeString(errID), formAttr, reqAttr, disabledAttr, ariaInvalid)
			if f.AllowNull || !f.Required {
				b.WriteString(`<option value="">— Select —</option>`)
			}
			cur := strOrEmpty(val)
			for _, ch := range f.Choices {
				sel := ""
				if ch.Value == cur {
					sel = " selected"
				}
				fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(ch.Value), sel, html.EscapeString(ch.Label))
			}
			b.WriteString(`</select>`)

		case ACFRadio, ACFButtonGroup:
			cur := strOrEmpty(val)
			grpCls := "rg-acf-radio-list"
			if f.Type == ACFButtonGroup {
				grpCls = "rg-acf-button-group"
			}
			fmt.Fprintf(&b, `<div class="%s" role="radiogroup" aria-label="%s">`, grpCls, html.EscapeString(f.Label))
			for idx, ch := range f.Choices {
				rID := fmt.Sprintf("%s-%d", domID, idx)
				chk := ""
				if ch.Value == cur {
					chk = " checked"
				}
				fmt.Fprintf(&b, `<label class="rg-acf-choice-item" for="%s"><input type="radio" id="%s" name="%s" value="%s" data-acf-control="%s"%s%s%s><span>%s</span></label>`,
					html.EscapeString(rID), html.EscapeString(rID), html.EscapeString(inputName), html.EscapeString(ch.Value),
					html.EscapeString(f.Name), chk, formAttr, disabledAttr, html.EscapeString(ch.Label))
			}
			b.WriteString(`</div>`)

		case ACFCheckbox, ACFMultiSelect:
			selected := decodeStringSlice(val)
			if canEdit {
				fmt.Fprintf(&b, `<input type="hidden" name="acf_present[%s]" value="1"%s>`, html.EscapeString(f.Name), formAttr)
			}
			b.WriteString(`<div class="rg-acf-checkbox-list">`)
			for idx, ch := range f.Choices {
				cID := fmt.Sprintf("%s-%d", domID, idx)
				chk := ""
				if slices.Contains(selected, ch.Value) {
					chk = " checked"
				}
				fmt.Fprintf(&b, `<label class="inline-check-label" for="%s"><input type="checkbox" id="%s" name="acf_multi[%s]" value="%s" data-acf-control="%s"%s%s%s> %s</label>`,
					html.EscapeString(cID), html.EscapeString(cID), html.EscapeString(f.Name), html.EscapeString(ch.Value),
					html.EscapeString(f.Name), chk, formAttr, disabledAttr, html.EscapeString(ch.Label))
			}
			b.WriteString(`</div>`)

		case ACFLink:
			lnk := decodeACFLink(val)
			b.WriteString(`<div class="rg-acf-link-grid">`)
			fmt.Fprintf(&b, `<label><span>URL</span><input id="%s" type="text" name="acf_link[%s][url]" value="%s" placeholder="https:// or /path" autocorrect="off" autocapitalize="none" spellcheck="false"%s%s></label>`,
				html.EscapeString(domID), html.EscapeString(f.Name), html.EscapeString(lnk.URL), formAttr, disabledAttr)
			fmt.Fprintf(&b, `<label><span>Link Text</span><input type="text" name="acf_link[%s][title]" value="%s" placeholder="Button / anchor label"%s%s></label>`,
				html.EscapeString(f.Name), html.EscapeString(lnk.Title), formAttr, disabledAttr)
			selBlank := ""
			if lnk.Target == "_blank" {
				selBlank = " selected"
			}
			fmt.Fprintf(&b, `<label><span>Target</span><select name="acf_link[%s][target]"%s%s><option value="_self">Same Tab</option><option value="_blank"%s>New Tab (_blank)</option></select></label>`,
				html.EscapeString(f.Name), formAttr, disabledAttr, selBlank)
			b.WriteString(`</div>`)

		case ACFImage, ACFFile:
			curID := strOrEmpty(val)
			fmt.Fprintf(&b, `<select id="%s" name="%s" data-acf-control="%s"%s%s>`, html.EscapeString(domID), html.EscapeString(inputName), html.EscapeString(f.Name), formAttr, disabledAttr)
			b.WriteString(`<option value="">— No media selected —</option>`)
			for _, m := range media {
				if f.Type == ACFImage && !strings.HasPrefix(m.MIMEType, "image/") {
					continue
				}
				sel := ""
				if m.ID == curID || m.URL == curID {
					sel = " selected"
				}
				fmt.Fprintf(&b, `<option value="%s"%s>%s (%s)</option>`, html.EscapeString(m.ID), sel, html.EscapeString(m.Filename), html.EscapeString(m.MIMEType))
			}
			b.WriteString(`</select>`)

		case ACFGallery:
			selectedIDs := decodeStringSlice(val)
			rawJ, _ := json.Marshal(selectedIDs)
			fmt.Fprintf(&b, `<div class="rg-acf-gallery" data-rg-acf-gallery="%s">`, html.EscapeString(f.Name))
			fmt.Fprintf(&b, `<input type="hidden" name="acf_json[%s]" value="%s" data-rg-acf-gallery-input="true"%s>`,
				html.EscapeString(f.Name), html.EscapeString(string(rawJ)), formAttr)
			b.WriteString(`<div class="rg-acf-gallery-checks">`)
			for _, m := range media {
				if !strings.HasPrefix(m.MIMEType, "image/") {
					continue
				}
				chk := ""
				if slices.Contains(selectedIDs, m.ID) {
					chk = " checked"
				}
				fmt.Fprintf(&b, `<label class="rg-acf-gallery-tile"><input type="checkbox" name="acf_multi[%s]" value="%s"%s%s%s><img src="%s" alt="%s"><span>%s</span></label>`,
					html.EscapeString(f.Name), html.EscapeString(m.ID), chk, formAttr, disabledAttr,
					html.EscapeString(m.URL), html.EscapeString(m.AltText), html.EscapeString(m.Filename))
			}
			if len(media) == 0 {
				b.WriteString(`<span class="description">Upload images in Media Library to populate gallery choices.</span>`)
			}
			b.WriteString(`</div></div>`)

		case ACFPostObject:
			curID := strOrEmpty(val)
			qcTarget := "post"
			if len(f.TargetPostTypes) > 0 {
				qcTarget = Slugify(f.TargetPostTypes[0])
			}
			b.WriteString(`<div class="rg-acf-inline-rel-row">`)
			fmt.Fprintf(&b, `<select id="%s" name="%s" data-acf-control="%s"%s%s%s>`,
				html.EscapeString(domID), html.EscapeString(inputName), html.EscapeString(f.Name), formAttr, reqAttr, disabledAttr)
			b.WriteString(`<option value="">— Select entry —</option>`)
			for _, ci := range allContent {
				if len(f.TargetPostTypes) > 0 && !slices.ContainsFunc(f.TargetPostTypes, func(pt string) bool { return Slugify(pt) == ci.Type }) {
					continue
				}
				sel := ""
				if ci.ID == curID {
					sel = " selected"
				}
				fmt.Fprintf(&b, `<option value="%s"%s>%s (%s)</option>`, html.EscapeString(ci.ID), sel, html.EscapeString(ci.Title), html.EscapeString(ci.Type))
			}
			b.WriteString(`</select>`)
			if f.AllowQuickCreate && canEdit {
				fmt.Fprintf(&b, ` <button type="button" class="button button-small" data-rg-acf-quick-create="content" data-rg-qc-target="%s" data-rg-qc-select="%s">+ Quick Create</button>`,
					html.EscapeString(qcTarget), html.EscapeString(domID))
			}
			b.WriteString(`</div>`)

		case ACFRelationship:
			selectedIDs := decodeStringSlice(val)
			rawJ, _ := json.Marshal(selectedIDs)
			var pivotsMap map[string]map[string]any
			if values != nil {
				pivotsMap = decodeNestedPivotMap(values[f.Name+"_pivots"])
			}
			pivSpecsJSON, _ := json.Marshal(f.PivotSubFields)
			qcTarget := "post"
			if len(f.TargetPostTypes) > 0 {
				qcTarget = Slugify(f.TargetPostTypes[0])
			}
			if canEdit {
				fmt.Fprintf(&b, `<input type="hidden" name="acf_present[%s]" value="1"%s>`, html.EscapeString(f.Name), formAttr)
			}
			fmt.Fprintf(&b, `<div class="rg-acf-relationship" data-rg-acf-relationship="%s" data-acf-pivot-specs="%s">`,
				html.EscapeString(f.Name), html.EscapeString(string(pivSpecsJSON)))
			fmt.Fprintf(&b, `<input type="hidden" name="acf_json[%s]" value="%s" data-rg-acf-rel-json="true"%s>`,
				html.EscapeString(f.Name), html.EscapeString(string(rawJ)), formAttr)
			b.WriteString(`<div class="rg-acf-rel-toolbar"><input type="search" class="regular-text" data-rg-acf-rel-filter="true" placeholder="Search entries to link..." aria-label="Filter relationship candidates">`)
			if f.AllowQuickCreate && canEdit {
				fmt.Fprintf(&b, `<button type="button" class="button button-small" data-rg-acf-quick-create="content" data-rg-qc-target="%s" data-rg-qc-rel="%s">+ Quick Create</button>`,
					html.EscapeString(qcTarget), html.EscapeString(f.Name))
			}
			if f.BidirectionalTargetField != "" {
				fmt.Fprintf(&b, `<span class="description">Bidirectional sync &harr; <code>%s</code></span>`, html.EscapeString(f.BidirectionalTargetField))
			}
			b.WriteString(`</div><div class="rg-acf-rel-panes">`)
			b.WriteString(`<ul class="rg-acf-rel-candidates" data-rg-acf-rel-candidates="true">`)
			byID := make(map[string]ContentItem, len(allContent))
			for _, ci := range allContent {
				byID[ci.ID] = ci
				if len(f.TargetPostTypes) > 0 && !slices.ContainsFunc(f.TargetPostTypes, func(pt string) bool { return Slugify(pt) == ci.Type }) {
					continue
				}
				chk := ""
				if slices.Contains(selectedIDs, ci.ID) {
					chk = " checked"
				}
				fmt.Fprintf(&b, `<li data-rel-label="%s"><label><input type="checkbox" name="acf_multi[%s]" value="%s" data-rg-acf-rel-check="true" data-rel-title="%s" data-rel-type="%s"%s%s%s> <strong>%s</strong> <span class="description">(%s)</span></label></li>`,
					html.EscapeString(strings.ToLower(ci.Title+" "+ci.Type)), html.EscapeString(f.Name), html.EscapeString(ci.ID),
					html.EscapeString(ci.Title), html.EscapeString(ci.Type), chk, formAttr, disabledAttr,
					html.EscapeString(ci.Title), html.EscapeString(ci.Type))
			}
			b.WriteString(`</ul><ul class="rg-acf-rel-selected" data-rg-acf-rel-selected="true" aria-label="Selected related items">`)
			for _, sid := range selectedIDs {
				ci, ok := byID[sid]
				lbl := sid
				if ok {
					lbl = fmt.Sprintf("%s (%s)", ci.Title, ci.Type)
				}
				fmt.Fprintf(&b, `<li data-rel-id="%s"><div class="rg-acf-rel-item-main"><span>%s</span><span class="rg-acf-rel-item-btns"><button type="button" class="button-link" data-rg-rel-move="up" aria-label="Move up">&uarr;</button><button type="button" class="button-link" data-rg-rel-move="down" aria-label="Move down">&darr;</button><button type="button" class="button-link button-link-delete" data-rg-rel-remove="%s" aria-label="Remove">&times;</button></span></div>`,
					html.EscapeString(sid), html.EscapeString(lbl), html.EscapeString(sid))
				if len(f.PivotSubFields) > 0 {
					pivRec := pivotsMap[sid]
					b.WriteString(`<div class="rg-acf-rel-pivot-row">`)
					for _, psf := range f.PivotSubFields {
						pVal := ""
						if pivRec != nil {
							pVal = strOrEmpty(pivRec[psf.Name])
						}
						fmt.Fprintf(&b, `<label class="rg-acf-pivot-cell"><span>%s</span><input type="text" name="acf_pivot[%s][%s][%s]" value="%s" placeholder="%s"%s%s></label>`,
							html.EscapeString(psf.Label), html.EscapeString(f.Name), html.EscapeString(sid), html.EscapeString(psf.Name),
							html.EscapeString(pVal), html.EscapeString(psf.Placeholder), formAttr, disabledAttr)
					}
					b.WriteString(`</div>`)
				}
				b.WriteString(`</li>`)
			}
			b.WriteString(`</ul></div></div>`)

		case ACFTaxonomy:
			targetTax := Slugify(f.TargetTaxonomy)
			if targetTax == "" {
				targetTax = "category"
			}
			if f.Multiple {
				selIDs := decodeStringSlice(val)
				b.WriteString(`<div class="rg-acf-checkbox-list">`)
				for _, tm := range terms {
					if f.TargetTaxonomy != "" && tm.Taxonomy != targetTax {
						continue
					}
					chk := ""
					if slices.Contains(selIDs, tm.ID) {
						chk = " checked"
					}
					fmt.Fprintf(&b, `<label class="inline-check-label"><input type="checkbox" name="acf_multi[%s]" value="%s"%s%s%s> %s</label>`,
						html.EscapeString(f.Name), html.EscapeString(tm.ID), chk, formAttr, disabledAttr, html.EscapeString(tm.Name))
				}
				b.WriteString(`</div>`)
			} else {
				cur := strOrEmpty(val)
				b.WriteString(`<div class="rg-acf-inline-rel-row">`)
				fmt.Fprintf(&b, `<select id="%s" name="%s"%s%s><option value="">— Select term —</option>`, html.EscapeString(domID), html.EscapeString(inputName), formAttr, disabledAttr)
				for _, tm := range terms {
					if f.TargetTaxonomy != "" && tm.Taxonomy != targetTax {
						continue
					}
					sel := ""
					if tm.ID == cur {
						sel = " selected"
					}
					fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(tm.ID), sel, html.EscapeString(tm.Name))
				}
				b.WriteString(`</select>`)
				if f.AllowQuickCreate && canEdit {
					fmt.Fprintf(&b, ` <button type="button" class="button button-small" data-rg-acf-quick-create="term" data-rg-qc-target="%s" data-rg-qc-select="%s">+ Quick Create</button>`,
						html.EscapeString(targetTax), html.EscapeString(domID))
				}
				b.WriteString(`</div>`)
			}

		case ACFUser:
			cur := strOrEmpty(val)
			fmt.Fprintf(&b, `<select id="%s" name="%s"%s%s><option value="">— Select user —</option>`, html.EscapeString(domID), html.EscapeString(inputName), formAttr, disabledAttr)
			for _, u := range authors {
				sel := ""
				if u.ID == cur {
					sel = " selected"
				}
				lbl := u.DisplayName
				if lbl == "" {
					lbl = u.Username
				}
				fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(u.ID), sel, html.EscapeString(lbl))
			}
			b.WriteString(`</select>`)

		case ACFGroup:
			subVals := Record(decodeMapAny(val))
			b.WriteString(`<fieldset class="rg-acf-group-box" data-rg-acf-scope="true"><legend class="screen-reader-text">` + html.EscapeString(f.Label) + `</legend><div class="rg-acf-fields-grid">`)
			for _, sf := range f.SubFields {
				b.WriteString(renderSingleACFFieldHTML(domID, sf, subVals, verr, pr, media, terms, allContent, authors, formAttr, f.Name))
			}
			b.WriteString(`</div></fieldset>`)

		case ACFRepeater:
			rows := decodeSliceOfMaps(val)
			if rows == nil {
				rows = []map[string]any{}
			}
			rowsJSON, _ := json.Marshal(rows)
			subSpecsJSON, _ := json.Marshal(f.SubFields)
			btnLbl := f.ButtonLabel
			if btnLbl == "" {
				btnLbl = "Add Row"
			}
			mode := f.LayoutMode
			if mode == "" {
				mode = "table"
			}
			fmt.Fprintf(&b, `<div class="rg-acf-repeater rg-acf-repeater-%s" data-rg-acf-repeater="%s" data-acf-subfields="%s" data-acf-min-rows="%d" data-acf-max-rows="%d" data-acf-layout-mode="%s" data-acf-collapsed-field="%s">`,
				html.EscapeString(mode), html.EscapeString(f.Name), html.EscapeString(string(subSpecsJSON)), f.MinRows, f.MaxRows, html.EscapeString(mode), html.EscapeString(f.CollapsedField))
			fmt.Fprintf(&b, `<textarea hidden name="acf_json[%s]" data-rg-acf-compound-json="%s"%s>%s</textarea>`,
				html.EscapeString(f.Name), html.EscapeString(f.Name), formAttr, html.EscapeString(string(rowsJSON)))
			b.WriteString(`<div class="rg-acf-repeater-rows" data-rg-acf-repeater-rows="true">`)
			for rIdx, rMap := range rows {
				b.WriteString(renderRepeaterRowServerHTML(f, rIdx, rMap, canEdit))
			}
			b.WriteString(`</div>`)
			if canEdit {
				fmt.Fprintf(&b, `<div class="rg-acf-repeater-actions"><button type="button" class="button" data-rg-acf-repeater-add="true">%s</button></div>`, html.EscapeString(btnLbl))
			}
			b.WriteString(`<p class="visually-hidden" role="status" data-rg-acf-sort-status="true"></p></div>`)

		case ACFFlexibleContent:
			blocks := decodeSliceOfMaps(val)
			if blocks == nil {
				blocks = []map[string]any{}
			}
			blocksJSON, _ := json.Marshal(blocks)
			layoutsJSON, _ := json.Marshal(f.Layouts)
			btnLbl := f.ButtonLabel
			if btnLbl == "" {
				btnLbl = "Add Row"
			}
			fmt.Fprintf(&b, `<div class="rg-acf-flexible" data-rg-acf-flexible="%s" data-acf-layouts="%s">`,
				html.EscapeString(f.Name), html.EscapeString(string(layoutsJSON)))
			fmt.Fprintf(&b, `<textarea hidden name="acf_json[%s]" data-rg-acf-compound-json="%s"%s>%s</textarea>`,
				html.EscapeString(f.Name), html.EscapeString(f.Name), formAttr, html.EscapeString(string(blocksJSON)))
			b.WriteString(`<div class="rg-acf-flexible-blocks" data-rg-acf-flexible-blocks="true">`)
			for bIdx, bMap := range blocks {
				b.WriteString(renderFlexibleBlockServerHTML(f, bIdx, bMap, canEdit))
			}
			b.WriteString(`</div>`)
			if canEdit && len(f.Layouts) > 0 {
				b.WriteString(`<div class="rg-acf-flexible-actions"><label class="screen-reader-text" for="` + html.EscapeString(domID) + `-lay">Layout</label><select id="` + html.EscapeString(domID) + `-lay" data-rg-acf-flex-picker="true">`)
				for _, lay := range f.Layouts {
					fmt.Fprintf(&b, `<option value="%s">%s</option>`, html.EscapeString(lay.Name), html.EscapeString(lay.Label))
				}
				fmt.Fprintf(&b, `</select> <button type="button" class="button button-primary" data-rg-acf-flex-add="true">+ %s</button></div>`, html.EscapeString(btnLbl))
			}
			b.WriteString(`<p class="visually-hidden" role="status" data-rg-acf-sort-status="true"></p></div>`)

		default:
			inpType := "text"
			extraAttrs := ""
			switch f.Type {
			case ACFNumber:
				inpType = "number"
			case ACFRange:
				inpType = "range"
			case ACFEmail:
				inpType = "email"
				extraAttrs = ` autocomplete="email" autocorrect="off" autocapitalize="none" spellcheck="false"`
			case ACFURL:
				inpType = "url"
				extraAttrs = ` autocorrect="off" autocapitalize="none" spellcheck="false"`
			case ACFPassword:
				inpType = "password"
				extraAttrs = ` autocomplete="off"`
			case ACFDate:
				inpType = "date"
			case ACFDateTime:
				inpType = "datetime-local"
			case ACFTime:
				inpType = "time"
			case ACFColor:
				inpType = "color"
			}
			if f.Min != nil {
				extraAttrs += fmt.Sprintf(` min="%v"`, *f.Min)
			}
			if f.Max != nil {
				extraAttrs += fmt.Sprintf(` max="%v"`, *f.Max)
			}
			if f.Step != nil {
				extraAttrs += fmt.Sprintf(` step="%v"`, *f.Step)
			}
			if f.MaxLength > 0 {
				extraAttrs += fmt.Sprintf(` maxlength="%d"`, f.MaxLength)
			}
			if f.Prepend != "" || f.Append != "" {
				b.WriteString(`<div class="rg-acf-input-group">`)
				if f.Prepend != "" {
					fmt.Fprintf(&b, `<span class="rg-acf-addon">%s</span>`, html.EscapeString(f.Prepend))
				}
			}
			valStr := strOrEmpty(val)
			if f.Type == ACFColor && valStr == "" {
				valStr = "#2271b1"
			}
			fmt.Fprintf(&b, `<input id="%s" type="%s" name="%s" class="regular-text" value="%s" placeholder="%s" data-acf-control="%s" data-error="%s"%s%s%s%s%s>`,
				html.EscapeString(domID), inpType, html.EscapeString(inputName), html.EscapeString(valStr), html.EscapeString(f.Placeholder),
				html.EscapeString(f.Name), html.EscapeString(errID), extraAttrs, formAttr, reqAttr, disabledAttr, ariaInvalid)
			if f.Prepend != "" || f.Append != "" {
				if f.Append != "" {
					fmt.Fprintf(&b, `<span class="rg-acf-addon">%s</span>`, html.EscapeString(f.Append))
				}
				b.WriteString(`</div>`)
			}
		}
	}

	errText := ""
	if len(fieldErrs) > 0 {
		errText = strings.Join(fieldErrs, "; ")
	}
	fmt.Fprintf(&b, `<span id="%s" class="rg-field-error"%s>%s</span>`,
		html.EscapeString(errID), func() string {
			if errText == "" {
				return " hidden"
			}
			return ""
		}(), html.EscapeString(errText))
	b.WriteString(`</div></div>`)
	return b.String()
}

func renderRepeaterRowServerHTML(f ACFFieldSpec, rIdx int, rMap map[string]any, canEdit bool) string {
	var b strings.Builder
	b.WriteString(`<div class="rg-acf-repeater-row" data-rg-acf-row="true">`)
	fmt.Fprintf(&b, `<div class="rg-acf-row-handle"><span class="rg-acf-row-index">%d</span>`, rIdx+1)
	if f.CollapsedField != "" {
		if sum := strings.TrimSpace(strOrEmpty(rMap[f.CollapsedField])); sum != "" {
			fmt.Fprintf(&b, ` <span class="rg-acf-row-summary" data-rg-acf-row-summary="true">%s</span>`, html.EscapeString(truncateRunes(sum, 28)))
		}
	}
	if canEdit {
		b.WriteString(`<div class="rg-acf-row-btns"><button type="button" class="button-link" data-rg-acf-row-collapse="true" aria-label="Collapse or expand row">&equiv;</button><button type="button" class="button-link" data-rg-acf-row-clone="true" aria-label="Duplicate row">&#10697;</button><button type="button" class="button-link" data-rg-acf-row-move="up" aria-label="Move row up">&uarr;</button><button type="button" class="button-link" data-rg-acf-row-move="down" aria-label="Move row down">&darr;</button><button type="button" class="button-link button-link-delete" data-rg-acf-row-remove="true" aria-label="Remove row">&times;</button></div>`)
	}
	b.WriteString(`</div><div class="rg-acf-row-cells">`)
	for _, sf := range f.SubFields {
		b.WriteString(renderSubFieldCellServerHTML(sf, rMap[sf.Name], canEdit))
	}
	b.WriteString(`</div></div>`)
	return b.String()
}

func renderFlexibleBlockServerHTML(f ACFFieldSpec, bIdx int, bMap map[string]any, canEdit bool) string {
	layName := normalizeFieldName(strOrEmpty(bMap["acf_fc_layout"]))
	var laySpec ACFFlexibleLayout
	for _, l := range f.Layouts {
		if l.Name == layName {
			laySpec = l
			break
		}
	}
	if laySpec.Name == "" && len(f.Layouts) > 0 {
		laySpec = f.Layouts[0]
		layName = laySpec.Name
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<div class="rg-acf-flex-block postbox" data-rg-acf-flex-block="true" data-acf-layout="%s">`, html.EscapeString(layName))
	fmt.Fprintf(&b, `<div class="postbox-header"><h3 class="hndle"><span class="rg-acf-flex-badge">%d</span> %s <code>%s</code></h3>`,
		bIdx+1, html.EscapeString(laySpec.Label), html.EscapeString(layName))
	if canEdit {
		b.WriteString(`<div class="handle-actions"><button type="button" class="button-link" data-rg-acf-flex-clone="true" aria-label="Duplicate layout">Clone</button> <button type="button" class="button-link" data-rg-acf-flex-move="up" aria-label="Move layout up">&uarr;</button> <button type="button" class="button-link" data-rg-acf-flex-move="down" aria-label="Move layout down">&darr;</button> <button type="button" class="button-link button-link-delete" data-rg-acf-flex-remove="true" aria-label="Remove layout">Remove</button></div>`)
	}
	b.WriteString(`</div><div class="inside rg-acf-row-cells">`)
	for _, sf := range laySpec.SubFields {
		b.WriteString(renderSubFieldCellServerHTML(sf, bMap[sf.Name], canEdit))
	}
	b.WriteString(`</div></div>`)
	return b.String()
}

func renderSubFieldCellServerHTML(sf ACFFieldSpec, val any, canEdit bool) string {
	dis := ""
	if !canEdit {
		dis = " disabled"
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<label class="rg-acf-sub-cell"><span>%s</span>`, html.EscapeString(sf.Label))
	switch sf.Type {
	case ACFTextarea, ACFCode:
		fmt.Fprintf(&b, `<textarea rows="2" data-acf-sub-input="%s" data-acf-sub-type="%s"%s>%s</textarea>`,
			html.EscapeString(sf.Name), html.EscapeString(string(sf.Type)), dis, html.EscapeString(strOrEmpty(val)))
	case ACFTrueFalse:
		chk := ""
		if !isACFValueEmpty(val) {
			chk = " checked"
		}
		fmt.Fprintf(&b, `<input type="checkbox" data-acf-sub-input="%s" data-acf-sub-type="true_false"%s%s>`,
			html.EscapeString(sf.Name), chk, dis)
	case ACFSelect:
		cur := strOrEmpty(val)
		fmt.Fprintf(&b, `<select data-acf-sub-input="%s" data-acf-sub-type="select"%s>`, html.EscapeString(sf.Name), dis)
		for _, ch := range sf.Choices {
			sel := ""
			if ch.Value == cur {
				sel = " selected"
			}
			fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(ch.Value), sel, html.EscapeString(ch.Label))
		}
		b.WriteString(`</select>`)
	default:
		inpType := "text"
		if sf.Type == ACFNumber || sf.Type == ACFRange {
			inpType = "number"
		} else if sf.Type == ACFURL {
			inpType = "url"
		} else if sf.Type == ACFDate {
			inpType = "date"
		}
		fmt.Fprintf(&b, `<input type="%s" value="%s" placeholder="%s" data-acf-sub-input="%s" data-acf-sub-type="%s"%s>`,
			inpType, html.EscapeString(strOrEmpty(val)), html.EscapeString(sf.Placeholder),
			html.EscapeString(sf.Name), html.EscapeString(string(sf.Type)), dis)
	}
	b.WriteString(`</label>`)
	return b.String()
}

func formatACFListTableCellHTML(_ string, af ACFFieldSpec, val any, contentTitles map[string]string) string {
	if isACFValueEmpty(val) {
		return "&mdash;"
	}
	if v11Cell, handled := formatV11ACFListTableCellHTML(af, val); handled {
		return v11Cell
	}
	switch af.Type {
	case ACFTrueFalse:
		return "Yes"
	case ACFLink:
		lnk := decodeACFLink(val)
		if lnk.URL == "" || !IsSafeHrefOrSrc(lnk.URL) {
			return "&mdash;"
		}
		lbl := lnk.Title
		if lbl == "" {
			lbl = lnk.URL
		}
		return fmt.Sprintf(`<a href="%s" target="_blank" rel="noopener">%s</a>`, html.EscapeString(lnk.URL), html.EscapeString(lbl))
	case ACFURL:
		u := strOrEmpty(val)
		if IsSafeHrefOrSrc(u) {
			return fmt.Sprintf(`<a href="%s" target="_blank" rel="noopener">%s</a>`, html.EscapeString(u), html.EscapeString(truncateRunes(u, 36)))
		}
		return html.EscapeString(u)
	case ACFSelect, ACFRadio, ACFButtonGroup:
		s := strOrEmpty(val)
		for _, ch := range af.Choices {
			if ch.Value == s {
				return html.EscapeString(ch.Label)
			}
		}
		return html.EscapeString(s)
	case ACFRelationship:
		ids := decodeStringSlice(val)
		var labels []string
		for _, id := range ids {
			if t := contentTitles[id]; t != "" {
				labels = append(labels, html.EscapeString(t))
			} else {
				labels = append(labels, "<code>"+html.EscapeString(id)+"</code>")
			}
		}
		return strings.Join(labels, ", ")
	case ACFPostObject:
		id := strOrEmpty(val)
		if t := contentTitles[id]; t != "" {
			return html.EscapeString(t)
		}
		return "<code>" + html.EscapeString(id) + "</code>"
	case ACFRepeater, ACFFlexibleContent:
		rows := decodeSliceOfMaps(val)
		return fmt.Sprintf("%d item(s)", len(rows))
	case ACFGallery, ACFMultiSelect, ACFCheckbox:
		items := decodeStringSlice(val)
		return html.EscapeString(strings.Join(items, ", "))
	default:
		s := strOrEmpty(val)
		if af.Prepend != "" {
			s = af.Prepend + s
		}
		if af.Append != "" {
			s = s + af.Append
		}
		return html.EscapeString(truncateRunes(s, 64))
	}
}
