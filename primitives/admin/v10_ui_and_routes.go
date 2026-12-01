// Package admin — V10 wp-admin screens (Tools → Backups & Continuity, Tools → Staging & Cloning,
// Settings → Performance & Edge Cache), the V10 JSON API, the operator environment switcher, staging
// previews, and #wpadminbar environment/cache indicators. All markup is strict-CSP clean: no inline style
// attributes, no <style> elements, and no inline on* handlers (behaviour lives in assets/admin.js).
package admin

import (
	"bytes"
	"context"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

var v10esc = html.EscapeString

// ---------------------------------------------------------------------------
// Environment switcher & request delegation
// ---------------------------------------------------------------------------

// v10LiveOnlyRoute reports admin routes that always run against live production (so operators can manage
// sandboxes and switch back while a staging environment is active).
func v10LiveOnlyRoute(rel string) bool {
	for _, pre := range []string{"/tools-backups", "/tools-staging", "/settings-performance", "/staging/", "/api/backups", "/api/staging", "/api/edge", "/api/events", "/assets/"} {
		if rel == strings.TrimSuffix(pre, "/") || strings.HasPrefix(rel, pre) {
			return true
		}
	}
	return false
}

// v10StagingDelegate routes admin requests to the operator's active staging sandbox (cookie rawgo_admin_env).
func (p *Panel) v10StagingDelegate(w http.ResponseWriter, r *http.Request, rel string) bool {
	if p.v10parent != nil || p.v10 == nil || p.cfg.DisableCMS || v10LiveOnlyRoute(rel) {
		return false
	}
	c, err := r.Cookie(v10EnvCookieName)
	if err != nil || strings.TrimSpace(c.Value) == "" {
		return false
	}
	pr, err := p.resolvePrincipal(r)
	if err != nil || (pr == nil && !p.cfg.AllowUnauthenticated) {
		return false
	}
	child, ok := p.StagingPanel(effectiveTenantID(pr, true), c.Value)
	if !ok {
		return false
	}
	child.ServeHTTP(w, r)
	return true
}

// v10LayoutEnv resolves the operator's active environment for the admin bar indicator.
func (p *Panel) v10LayoutEnv(r *http.Request, pr *Principal) (slug, name string, staging bool) {
	if p.v10 == nil || p.cfg.DisableCMS {
		return "", "", false
	}
	if p.v10parent != nil {
		return p.v10envSlug, p.v10envName, true
	}
	if r == nil {
		return "", "", false
	}
	c, err := r.Cookie(v10EnvCookieName)
	if err != nil || strings.TrimSpace(c.Value) == "" {
		return "", "", false
	}
	env, ok := p.GetStagingEnvironment(effectiveTenantID(pr, true), c.Value)
	if !ok || env.Status == "archived" {
		return "", "", false
	}
	return env.Slug, env.Name, true
}

func (p *Panel) v10EdgeBadge() string {
	if p.v10 == nil || p.cfg.DisableCMS {
		return ""
	}
	st := p.v10root().GetEdgeCacheStats("")
	if !st.Enabled {
		return "Edge off"
	}
	return fmt.Sprintf("Edge %d%% · %d", int(st.HitRatio*100+0.5), st.Entries)
}

// v10AdminBarItemsHTML renders the #wp-admin-bar-rg-env and #wp-admin-bar-rg-cache toolbar items.
func v10AdminBarItemsHTML(ctx uiLayoutContext) string {
	if !ctx.EnableCMS || ctx.EdgeCacheLabel == "" {
		return ""
	}
	return v10AdminBarEnvHTML(ctx) + v10AdminBarCacheHTML(ctx)
}

func v10AdminBarEnvHTML(ctx uiLayoutContext) string {
	cls, label := "rg-adminbar-env is-production", "Production"
	if ctx.EnvStaging {
		cls, label = "rg-adminbar-env is-staging", "Staging: "+ctx.EnvName
	}
	return fmt.Sprintf(`<li id="wp-admin-bar-rg-env" class="%s" data-env-slug="%s"><a class="ab-item" href="%s/tools-staging" aria-label="Active environment: %s"><span class="rg-env-dot" aria-hidden="true"></span><span class="ab-label">%s</span></a></li>`,
		cls, v10esc(ctx.EnvSlug), v10esc(ctx.Prefix), v10esc(label), v10esc(label))
}

func v10AdminBarCacheHTML(ctx uiLayoutContext) string {
	return fmt.Sprintf(`<li id="wp-admin-bar-rg-cache" class="rg-adminbar-cache"><a class="ab-item" href="%s/settings-performance" aria-label="Edge cache status"><span class="ab-label">%s</span></a></li>`,
		v10esc(ctx.Prefix), v10esc(ctx.EdgeCacheLabel))
}

// v10AdminBarOOBHTML refreshes the indicators on SDSPA partial navigations (the admin bar is permanent).
func v10AdminBarOOBHTML(ctx uiLayoutContext) string {
	if !ctx.EnableCMS || ctx.EdgeCacheLabel == "" {
		return ""
	}
	return `<template data-sdspa-oob="#wp-admin-bar-rg-env" data-sdspa-swap="outerHTML">` + v10AdminBarEnvHTML(ctx) + `</template>` +
		`<template data-sdspa-oob="#wp-admin-bar-rg-cache" data-sdspa-swap="outerHTML">` + v10AdminBarCacheHTML(ctx) + `</template>`
}

// ---------------------------------------------------------------------------
// Request helpers
// ---------------------------------------------------------------------------

func v10Str(m map[string]any, k string) string {
	switch x := m[k].(type) {
	case []any:
		if len(x) == 0 {
			return ""
		}
		return strOrEmpty(x[len(x)-1])
	}
	return strOrEmpty(m[k])
}

func v10Bool(m map[string]any, k string, def bool) bool {
	v, ok := m[k]
	if !ok {
		return def
	}
	if arr, isArr := v.([]any); isArr {
		if len(arr) == 0 {
			return def
		}
		return v9Bool(arr[len(arr)-1])
	}
	return v9Bool(v)
}

func v10Int(m map[string]any, k string) int {
	switch x := m[k].(type) {
	case float64:
		return int(x)
	}
	n, _ := strconv.Atoi(v10Str(m, k))
	return n
}

func (p *Panel) v10ReturnTo(m map[string]any, fallback string) string {
	return p.v9ReturnTo(v10Str(m, "return_to"), fallback)
}

// ---------------------------------------------------------------------------
// JSON / progressive-enhancement API: /api/backups/*, /api/staging/*, /api/edge/*
// ---------------------------------------------------------------------------

func (p *Panel) serveV10APIRoutes(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string) bool {
	if len(segs) == 0 || p.cfg.DisableCMS || p.v10 == nil {
		return false
	}
	switch segs[0] {
	case "backups":
		p.serveV10BackupsAPI(w, r, pr, segs[1:])
		return true
	case "staging":
		p.serveV10StagingAPI(w, r, pr, segs[1:])
		return true
	case "edge":
		p.serveV10EdgeAPI(w, r, pr, segs[1:])
		return true
	}
	return false
}

func (p *Panel) serveV10BackupsAPI(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string) {
	ctx := r.Context()
	tid := effectiveTenantID(pr, true)
	page := p.prefix + "/tools-backups"
	if r.Method == http.MethodGet {
		if err := p.checkCapability(ctx, pr, "backup.view", "backups", "manage_options"); err != nil {
			writeDomainError(w, err)
			return
		}
		switch {
		case len(segs) == 0:
			writeJSON(w, http.StatusOK, map[string]any{"snapshots": p.ListBackupSnapshots(tid), "retention": p.GetBackupRetentionPolicy(tid)})
		case len(segs) == 1 && segs[0] == "retention":
			writeJSON(w, http.StatusOK, map[string]any{"retention": p.GetBackupRetentionPolicy(tid)})
		case len(segs) == 1:
			snap, ok := p.GetBackupSnapshot(tid, segs[0])
			if !ok {
				writeJSONError(w, http.StatusNotFound, "NOT_FOUND", "snapshot not found", nil)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"snapshot": snap})
		default:
			writeJSONError(w, http.StatusNotFound, "NOT_FOUND", "admin API endpoint not found", nil)
		}
		return
	}
	if r.Method == http.MethodDelete && len(segs) == 1 {
		if err := p.DeleteBackupSnapshot(ctx, pr, segs[0]); err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": segs[0]})
		return
	}
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed", nil)
		return
	}
	in, isJSON, err := p.v9ReadInput(w, r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "INVALID_INPUT", err.Error(), nil)
		return
	}
	returnTo := p.v10ReturnTo(in, page)
	switch {
	case len(segs) == 0:
		snap, err := p.CreateBackupSnapshot(ctx, pr, BackupCreateRequest{
			Label: v10Str(in, "label"), Note: v10Str(in, "note"), Kind: BackupSnapshotKind(v10Str(in, "kind")),
			StorageProfileID: v10Str(in, "storage_profile_id"), ParentSnapshotID: v10Str(in, "parent_snapshot_id"),
			IncludeMediaBlobs: v10Bool(in, "include_media_blobs", false), IncludeResources: v10Bool(in, "include_resources", false),
		})
		if err != nil {
			p.v9Fail(w, r, isJSON, err, returnTo)
			return
		}
		p.v9Respond(w, r, isJSON, http.StatusCreated, map[string]any{"snapshot": v10SummaryOnly(snap)}, returnTo+"#snapshot-"+snap.ID,
			fmt.Sprintf("Snapshot %q created: %d leaves (%d new, %d reused), %s transferred.", snap.Label, snap.TotalLeaves, snap.NewLeaves, snap.ReusedLeaves, v10HumanBytes(snap.TransferredBytes)))
	case len(segs) == 1 && segs[0] == "restore":
		opts := BackupRestoreOptions{
			SnapshotID: v10Str(in, "snapshot_id"), DryRun: v10Bool(in, "dry_run", false), SkipSafetyCheckpoint: v10Bool(in, "skip_safety_checkpoint", false),
			RestoreContent: v10Bool(in, "restore_content", false), RestoreSchemasAndThemes: v10Bool(in, "restore_schemas_and_themes", false),
			RestoreSettingsAndMenus: v10Bool(in, "restore_settings_and_menus", false), RestoreMedia: v10Bool(in, "restore_media", false),
			RestoreResources: v10Bool(in, "restore_resources", false),
		}
		rep, err := p.RestoreBackupSnapshot(ctx, pr, opts)
		if err != nil {
			p.v9Fail(w, r, isJSON, err, returnTo)
			return
		}
		msg := fmt.Sprintf("Restored snapshot atomically in %dµs (%d content, %d media, %d resources). Safety checkpoint %s.", rep.SwapDurationMicros, rep.RestoredContent, rep.RestoredMedia, rep.RestoredResources, rep.SafetyCheckpointID)
		if rep.DryRun {
			msg = fmt.Sprintf("Dry run: restore would replace %d content items, %d media items, and %d resource records. Nothing was changed.", rep.RestoredContent, rep.RestoredMedia, rep.RestoredResources)
		}
		p.v9Respond(w, r, isJSON, http.StatusOK, map[string]any{"report": rep, "message": msg}, returnTo, msg)
	case len(segs) == 1 && segs[0] == "undo":
		rep, err := p.UndoLastRestore(ctx, pr)
		if err != nil {
			p.v9Fail(w, r, isJSON, err, returnTo)
			return
		}
		p.v9Respond(w, r, isJSON, http.StatusOK, map[string]any{"report": rep}, returnTo, "Undo complete: the pre-restore safety checkpoint was restored.")
	case len(segs) == 1 && segs[0] == "retention":
		pol, err := p.SaveBackupRetentionPolicy(ctx, pr, BackupRetentionPolicy{KeepHourly: v10Int(in, "keep_hourly"), KeepDaily: v10Int(in, "keep_daily"),
			KeepWeekly: v10Int(in, "keep_weekly"), MaxTotalSnapshots: v10Int(in, "max_total_snapshots"), TargetProfileID: v10Str(in, "target_profile_id")})
		if err != nil {
			p.v9Fail(w, r, isJSON, err, returnTo)
			return
		}
		p.v9Respond(w, r, isJSON, http.StatusOK, map[string]any{"retention": pol}, returnTo, "Retention policy saved.")
	case len(segs) == 2 && segs[0] == "retention" && segs[1] == "enforce":
		n, err := p.EnforceBackupRetention(ctx, pr)
		if err != nil {
			p.v9Fail(w, r, isJSON, err, returnTo)
			return
		}
		p.v9Respond(w, r, isJSON, http.StatusOK, map[string]any{"removed": n}, returnTo, fmt.Sprintf("Retention enforced: %d snapshots removed.", n))
	case len(segs) == 2 && segs[1] == "verify":
		rep, err := p.VerifyBackupSnapshot(ctx, pr, segs[0])
		if err != nil {
			p.v9Fail(w, r, isJSON, err, returnTo)
			return
		}
		if !isJSON && !wantsJSON(r) {
			if rep.OK {
				p.v9Redirect(w, r, returnTo, rep.Message, "")
			} else {
				p.v9Redirect(w, r, returnTo, "", rep.Message)
			}
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"report": rep})
	case len(segs) == 2 && segs[1] == "delete":
		if err := p.DeleteBackupSnapshot(ctx, pr, segs[0]); err != nil {
			p.v9Fail(w, r, isJSON, err, returnTo)
			return
		}
		p.v9Respond(w, r, isJSON, http.StatusOK, map[string]any{"deleted": true, "id": segs[0]}, returnTo, "Snapshot deleted; unreferenced chunks were garbage-collected.")
	default:
		writeJSONError(w, http.StatusNotFound, "NOT_FOUND", "admin API endpoint not found", nil)
	}
}

func (p *Panel) serveV10StagingAPI(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string) {
	ctx := r.Context()
	tid := effectiveTenantID(pr, true)
	page := p.prefix + "/tools-staging"
	if r.Method == http.MethodGet {
		switch {
		case len(segs) == 1 && segs[0] == "clone-export":
			var buf bytes.Buffer
			root, err := p.ExportPortableCloneBundle(ctx, pr, &buf, v9Bool(r.URL.Query().Get("include_media")))
			if err != nil {
				writeDomainError(w, err)
				return
			}
			w.Header().Set("Content-Type", "application/zip")
			w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="rawgo-clone-%s.zip"`, root[:12]))
			w.Header().Set("X-RawGo-Clone-Merkle-Root", root)
			w.Header().Set("Content-Length", strconv.Itoa(buf.Len()))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(buf.Bytes())
			return
		case len(segs) == 0:
			if err := p.checkCapability(ctx, pr, "staging.view", "staging", "manage_options"); err != nil {
				writeDomainError(w, err)
				return
			}
			slug, _, _ := p.v10LayoutEnv(r, pr)
			writeJSON(w, http.StatusOK, map[string]any{"environments": p.ListStagingEnvironments(tid), "active_env": slug})
			return
		case len(segs) == 2 && segs[1] == "diff":
			rep, err := p.DiffStagingEnvironment(ctx, pr, segs[0])
			if err != nil {
				writeDomainError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"diff": rep})
			return
		case len(segs) == 1:
			if err := p.checkCapability(ctx, pr, "staging.view", "staging", "manage_options"); err != nil {
				writeDomainError(w, err)
				return
			}
			env, ok := p.GetStagingEnvironment(tid, segs[0])
			if !ok {
				writeJSONError(w, http.StatusNotFound, "NOT_FOUND", "staging environment not found", nil)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"environment": env})
			return
		}
		writeJSONError(w, http.StatusNotFound, "NOT_FOUND", "admin API endpoint not found", nil)
		return
	}
	if r.Method == http.MethodDelete && len(segs) == 1 {
		if err := p.DeleteStagingEnvironment(ctx, pr, segs[0]); err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
		return
	}
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed", nil)
		return
	}
	if len(segs) == 1 && segs[0] == "clone-import" {
		p.serveV10CloneImport(w, r, pr)
		return
	}
	in, isJSON, err := p.v9ReadInput(w, r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "INVALID_INPUT", err.Error(), nil)
		return
	}
	returnTo := p.v10ReturnTo(in, page)
	switch {
	case len(segs) == 0:
		env, err := p.CreateStagingEnvironment(ctx, pr, v10Str(in, "name"), v10Str(in, "slug"), v10Str(in, "description"))
		if err != nil {
			p.v9Fail(w, r, isJSON, err, returnTo)
			return
		}
		p.v9Respond(w, r, isJSON, http.StatusCreated, map[string]any{"environment": env}, page+"?tab=diff&env="+url.QueryEscape(env.Slug),
			fmt.Sprintf("Staging environment %q created instantly (copy-on-write; media shared).", env.Name))
	case len(segs) == 1 && segs[0] == "switch":
		p.serveV10Switch(w, r, pr, in, isJSON, returnTo)
	case len(segs) == 2 && segs[1] == "promote":
		req := StagingPromoteRequest{EnvID: segs[0], EntityKeys: v9Strings(in["entity_keys"]),
			AllowOverwriteConflicts:     v10Bool(in, "allow_overwrite_conflicts", false),
			PreserveLiveOperationalData: v10Bool(in, "preserve_live_operational_data", true)}
		rep, err := p.PromoteStagingEnvironment(ctx, pr, req)
		if err != nil {
			p.v9Fail(w, r, isJSON, err, returnTo)
			return
		}
		msg := fmt.Sprintf("Promoted %d staged changes to production (%d conflicts skipped). Live comments (%d), users (%d), and submissions (%d) preserved. Safety checkpoint %s.",
			rep.AppliedCount, len(rep.SkippedConflicts), rep.PreservedLiveComments, rep.PreservedLiveUsers, rep.PreservedLiveSubmissions, rep.SafetyCheckpointID)
		p.v9Respond(w, r, isJSON, http.StatusOK, map[string]any{"report": rep, "message": msg}, returnTo, msg)
	case len(segs) == 2 && segs[1] == "sync":
		rep, err := p.SyncLiveIntoStaging(ctx, pr, segs[0])
		if err != nil {
			p.v9Fail(w, r, isJSON, err, returnTo)
			return
		}
		p.v9Respond(w, r, isJSON, http.StatusOK, map[string]any{"diff": rep}, returnTo, fmt.Sprintf("Rebased %q on production; %d staged changes remain.", rep.EnvName, len(rep.Changes)))
	case len(segs) == 2 && segs[1] == "delete":
		if err := p.DeleteStagingEnvironment(ctx, pr, segs[0]); err != nil {
			p.v9Fail(w, r, isJSON, err, returnTo)
			return
		}
		if c, err := r.Cookie(v10EnvCookieName); err == nil && c.Value == segs[0] {
			p.v10SetEnvCookie(w, "")
		}
		p.v9Respond(w, r, isJSON, http.StatusOK, map[string]any{"deleted": true}, page, "Staging environment deleted.")
	default:
		writeJSONError(w, http.StatusNotFound, "NOT_FOUND", "admin API endpoint not found", nil)
	}
}

func (p *Panel) v10SetEnvCookie(w http.ResponseWriter, slug string) {
	ck := &http.Cookie{Name: v10EnvCookieName, Value: slug, Path: p.prefix, HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: strings.HasPrefix(strings.ToLower(p.cfg.SiteURL), "https://")}
	if slug == "" {
		ck.MaxAge = -1
		ck.Expires = time.Unix(0, 0)
	} else {
		ck.MaxAge = 12 * 3600
	}
	http.SetCookie(w, ck)
}

func (p *Panel) serveV10Switch(w http.ResponseWriter, r *http.Request, pr *Principal, in map[string]any, isJSON bool, returnTo string) {
	ctx := r.Context()
	if err := p.checkCapability(ctx, pr, "staging.switch", "staging", "manage_options"); err != nil {
		p.v9Fail(w, r, isJSON, err, returnTo)
		return
	}
	target := v10Str(in, "env")
	if target == "production" || target == "live" {
		target = ""
	}
	if target == "" {
		p.v10SetEnvCookie(w, "")
		p.v9Respond(w, r, isJSON, http.StatusOK, map[string]any{"env": "", "name": "Production"}, returnTo, "Switched to Live Production.")
		return
	}
	env, ok := p.GetStagingEnvironment(effectiveTenantID(pr, true), target)
	if !ok || env.Status == "archived" {
		p.v9Fail(w, r, isJSON, fmt.Errorf("%w: staging environment %q", ErrNotFound, target), returnTo)
		return
	}
	p.v10SetEnvCookie(w, env.Slug)
	_ = p.recordAudit(ctx, pr, "staging.switched", "staging", env.ID, "Operator switched to staging "+env.Slug, nil)
	p.v9Respond(w, r, isJSON, http.StatusOK, map[string]any{"env": env.Slug, "name": env.Name}, returnTo, fmt.Sprintf("Now editing Staging: %s. Production is untouched until you promote.", env.Name))
}

func (p *Panel) serveV10CloneImport(w http.ResponseWriter, r *http.Request, pr *Principal) {
	ctx := r.Context()
	page := p.prefix + "/tools-staging?tab=clone"
	var body io.Reader
	size := r.ContentLength
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	q := r.URL.Query()
	target, dry := q.Get("target_site_url"), v9Bool(q.Get("dry_run"))
	isForm := strings.HasPrefix(ct, "multipart/form-data")
	if isForm {
		if r.MultipartForm == nil {
			r.Body = http.MaxBytesReader(w, r.Body, v10MaxBundleBytes)
			if err := r.ParseMultipartForm(32 << 20); err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_INPUT", err.Error(), nil)
				return
			}
		}
		f, hdr, err := r.FormFile("bundle")
		if err != nil {
			p.v9Fail(w, r, false, fmt.Errorf("%w: choose a clone bundle (.zip) to import", ErrNotFound), page)
			return
		}
		defer f.Close()
		body, size = f, hdr.Size
		if v := r.FormValue("target_site_url"); v != "" {
			target = v
		}
		dry = dry || v9Bool(r.FormValue("dry_run"))
	} else {
		r.Body = http.MaxBytesReader(w, r.Body, v10MaxBundleBytes)
		body = r.Body
	}
	rep, err := p.ImportPortableCloneBundle(ctx, pr, body, size, target, dry)
	jsonMode := !isForm || wantsJSON(r)
	if err != nil {
		p.v9Fail(w, r, jsonMode, err, page)
		return
	}
	msg := fmt.Sprintf("Clone bundle imported atomically (%d content, %d media, %d resources). Safety checkpoint %s.", rep.RestoredContent, rep.RestoredMedia, rep.RestoredResources, rep.SafetyCheckpointID)
	if rep.DryRun {
		msg = fmt.Sprintf("Dry run: bundle verified; import would replace %d content items, %d media, %d resources.", rep.RestoredContent, rep.RestoredMedia, rep.RestoredResources)
	}
	p.v9Respond(w, r, jsonMode, http.StatusOK, map[string]any{"report": rep, "message": msg}, page, msg)
}

func (p *Panel) serveV10EdgeAPI(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string) {
	ctx := r.Context()
	tid := effectiveTenantID(pr, true)
	page := p.prefix + "/settings-performance"
	if r.Method == http.MethodGet {
		if err := p.checkCapability(ctx, pr, "edge.view", "performance", "manage_options"); err != nil {
			writeDomainError(w, err)
			return
		}
		switch {
		case len(segs) == 0 || (len(segs) == 1 && segs[0] == "stats"):
			writeJSON(w, http.StatusOK, map[string]any{"stats": p.GetEdgeCacheStats(tid), "config": p.GetEdgePerformanceConfig(tid)})
		case len(segs) == 1 && segs[0] == "config":
			writeJSON(w, http.StatusOK, map[string]any{"config": p.GetEdgePerformanceConfig(tid)})
		default:
			writeJSONError(w, http.StatusNotFound, "NOT_FOUND", "admin API endpoint not found", nil)
		}
		return
	}
	if r.Method != http.MethodPost || len(segs) != 1 {
		writeJSONError(w, http.StatusNotFound, "NOT_FOUND", "admin API endpoint not found", nil)
		return
	}
	in, isJSON, err := p.v9ReadInput(w, r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "INVALID_INPUT", err.Error(), nil)
		return
	}
	returnTo := p.v10ReturnTo(in, page)
	switch segs[0] {
	case "config":
		maxMiB, _ := strconv.ParseFloat(v10Str(in, "max_mib"), 64)
		maxBytes := int64(math64(maxMiB) * 1024 * 1024)
		if mb := v10Int(in, "max_bytes"); mb > 0 {
			maxBytes = int64(mb)
		}
		var params []string
		for _, s := range v9Strings(in["bypass_query_params"]) {
			params = append(params, strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' })...)
		}
		cfg, err := p.SaveEdgePerformanceConfig(ctx, pr, EdgePerformanceConfig{
			Enabled: v10Bool(in, "enabled", false), DefaultTTLSeconds: v10Int(in, "default_ttl_seconds"),
			StaleWhileRevalidateSeconds: v10Int(in, "stale_while_revalidate_seconds"), MaxEntries: v10Int(in, "max_entries"), MaxBytes: maxBytes,
			EnableGzip: v10Bool(in, "enable_gzip", false), EnableETag304: v10Bool(in, "enable_etag_304", false),
			EnableCWVImageHints: v10Bool(in, "enable_cwv_image_hints", false), EnableSpeculationPrefetch: v10Bool(in, "enable_speculation_prefetch", false),
			BypassQueryParams: params,
		})
		if err != nil {
			p.v9Fail(w, r, isJSON, err, returnTo)
			return
		}
		p.v9Respond(w, r, isJSON, http.StatusOK, map[string]any{"config": cfg}, returnTo, "Edge performance settings saved.")
	case "purge-tags":
		var tags []string
		for _, s := range v9Strings(in["tags"]) {
			tags = append(tags, strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' })...)
		}
		if len(tags) == 0 {
			p.v9Fail(w, r, isJSON, &ValidationError{Errors: map[string][]string{"tags": {"Enter at least one surrogate key"}}}, returnTo)
			return
		}
		n, err := p.InvalidateEdgeCacheByTags(ctx, pr, tags...)
		if err != nil {
			p.v9Fail(w, r, isJSON, err, returnTo)
			return
		}
		p.v9Respond(w, r, isJSON, http.StatusOK, map[string]any{"purged": n, "tags": v10UniqueTags(tags)}, returnTo, fmt.Sprintf("Purged %d cached entries tagged %s.", n, strings.Join(v10UniqueTags(tags), ", ")))
	case "purge-url":
		ok, err := p.InvalidateEdgeCacheURL(ctx, pr, v10Str(in, "url"))
		if err != nil {
			p.v9Fail(w, r, isJSON, err, returnTo)
			return
		}
		p.v9Respond(w, r, isJSON, http.StatusOK, map[string]any{"purged": ok}, returnTo, map[bool]string{true: "URL purged from the edge cache.", false: "URL was not cached."}[ok])
	case "purge-all":
		n, err := p.PurgeAllEdgeCache(ctx, pr)
		if err != nil {
			p.v9Fail(w, r, isJSON, err, returnTo)
			return
		}
		p.v9Respond(w, r, isJSON, http.StatusOK, map[string]any{"purged": n}, returnTo, fmt.Sprintf("Purged all %d edge cache entries.", n))
	case "warm":
		var extra []string
		for _, s := range v9Strings(in["paths"]) {
			extra = append(extra, strings.Fields(strings.ReplaceAll(s, ",", " "))...)
		}
		rep, err := p.WarmEdgeCache(ctx, pr, nil, extra...)
		if err != nil {
			p.v9Fail(w, r, isJSON, err, returnTo)
			return
		}
		p.v9Respond(w, r, isJSON, http.StatusOK, map[string]any{"report": rep}, returnTo, fmt.Sprintf("Edge cache warmed: %d routes rendered, %d skipped in %dms.", rep.Warmed, rep.Skipped, rep.DurationMs))
	default:
		writeJSONError(w, http.StatusNotFound, "NOT_FOUND", "admin API endpoint not found", nil)
	}
}

// ---------------------------------------------------------------------------
// HTML routes
// ---------------------------------------------------------------------------

func (p *Panel) serveV10HTMLRoutes(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken, flash, flashErr string) bool {
	if len(segs) == 0 || p.cfg.DisableCMS || p.v10 == nil {
		return false
	}
	switch segs[0] {
	case "tools-backups":
		if len(segs) != 1 || r.Method != http.MethodGet {
			http.NotFound(w, r)
			return true
		}
		p.serveV10BackupsHTML(w, r, pr, csrfToken, flash, flashErr)
		return true
	case "tools-staging":
		if len(segs) != 1 || r.Method != http.MethodGet {
			http.NotFound(w, r)
			return true
		}
		p.serveV10StagingHTML(w, r, pr, csrfToken, flash, flashErr)
		return true
	case "settings-performance":
		if len(segs) != 1 || r.Method != http.MethodGet {
			http.NotFound(w, r)
			return true
		}
		p.serveV10PerformanceHTML(w, r, pr, csrfToken, flash, flashErr)
		return true
	case "staging":
		if len(segs) >= 3 && segs[2] == "preview" {
			p.serveV10StagingPreview(w, r, pr, segs[1])
			return true
		}
	}
	return false
}

func (p *Panel) serveV10StagingPreview(w http.ResponseWriter, r *http.Request, pr *Principal, slug string) {
	if err := p.checkCapability(r.Context(), pr, "staging.preview", "staging", "edit_posts"); err != nil {
		writeHTMLOrForbidden(w, r, p, pr, "", err)
		return
	}
	child, ok := p.StagingPanel(effectiveTenantID(pr, true), slug)
	if !ok {
		http.NotFound(w, r)
		return
	}
	env, _ := p.GetStagingEnvironment(effectiveTenantID(pr, true), slug)
	base := p.prefix + "/staging/" + url.PathEscape(env.Slug) + "/preview"
	w.Header().Set("X-RawGo-Environment", "staging:"+env.Slug)
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	child.PublicSiteHandler(PublicSiteOptions{BasePath: base, SiteURL: strings.TrimRight(p.cfg.SiteURL, "/") + base}).ServeHTTP(w, r)
}

func v10Time(t time.Time) string {
	if t.IsZero() {
		return "—"
	}
	return t.UTC().Format("Jan 2, 2006 15:04 UTC")
}

func v10TimeTag(t time.Time) string {
	if t.IsZero() {
		return "—"
	}
	return fmt.Sprintf(`<time datetime="%s">%s</time>`, t.UTC().Format(time.RFC3339), v10esc(v10Time(t)))
}

func v10KindLabel(k BackupSnapshotKind) string {
	switch k {
	case BackupKindScheduled:
		return "Scheduled"
	case BackupKindPreRestoreSafety:
		return "Pre-restore safety"
	case BackupKindPreMergeSafety:
		return "Pre-merge safety"
	}
	return "Manual"
}

// v10JobStatusHTML renders the most recent continuity job relevant to the screen (falling back to the most
// recent job of any kind); assets/admin.js keeps it live from continuity_job SSE events.
func (p *Panel) v10JobStatusHTML(kinds ...string) string {
	kind, msg := p.v10root().v10LastJob(kinds...)
	if msg == "" {
		msg, kind = "Idle — no continuity jobs are running.", "idle"
	}
	return fmt.Sprintf(`<div class="notice notice-info inline rg-continuity-job" data-job-kind="%s"><p data-continuity-job-status role="status" aria-live="polite">%s</p></div>`, v10esc(kind), v10esc(msg))
}

func (p *Panel) v10ProfileName(tid, id string) string {
	if id == "" || id == BuiltinStorageProfileID {
		return "Built-in Local Storage"
	}
	if prof, ok := p.v9ProfileByID(tid, id); ok {
		return prof.Name
	}
	return id
}

func (p *Panel) serveV10BackupsHTML(w http.ResponseWriter, r *http.Request, pr *Principal, csrfToken, flash, flashErr string) {
	ctx := r.Context()
	if err := p.checkCapability(ctx, pr, "backup.view", "backups", "manage_options"); err != nil {
		writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
		return
	}
	lctx := p.buildV5LayoutContext(r, pr, "tools:backups", "Backups & Continuity", csrfToken, flash, flashErr)
	lctx.Breadcrumbs = []uiBreadcrumb{{Label: "Dashboard", URL: p.prefix}, {Label: "Tools", URL: p.prefix + "/tools"}, {Label: "Backups & Continuity"}}
	lctx.HelpTabs = []uiHelpTab{{ID: "backups-help", Title: "Backups & Continuity", BodyHTML: `<p class="rg-help">Snapshots split site state into content-addressed leaves (SHA-256) and ship only new leaves to the selected storage profile, so unchanged content transfers zero bytes. Each snapshot carries an RFC 9162 Merkle root; <strong>Verify Integrity</strong> re-downloads every chunk and recomputes the root. Restores are staged off-lock, protected by an automatic safety checkpoint, swapped atomically, and can be undone.</p>`}}
	writeHTML(w, http.StatusOK, renderShellHTML(lctx, p.renderV10BackupsBody(r, effectiveTenantID(pr, true), csrfToken)))
}

func (p *Panel) renderV10BackupsBody(r *http.Request, tid, csrfToken string) string {
	var b strings.Builder
	snaps := p.ListBackupSnapshots(tid)
	kind := r.URL.Query().Get("kind")
	pre := v10esc(p.prefix)
	b.WriteString(`<h1 class="wp-heading-inline">Backups &amp; Continuity</h1> <a href="#rg-backup-create" class="page-title-action">Create Snapshot</a><hr class="wp-header-end">`)
	b.WriteString(p.v10JobStatusHTML("backup", "restore"))

	counts := map[string]int{}
	for _, s := range snaps {
		switch s.Kind {
		case BackupKindPreRestoreSafety, BackupKindPreMergeSafety:
			counts["safety"]++
		default:
			counts[string(s.Kind)]++
		}
	}
	link := func(k, label string, n int) string {
		cur := ""
		if kind == k {
			cur = ` class="current" aria-current="page"`
		}
		href := p.prefix + "/tools-backups"
		if k != "" {
			href += "?kind=" + url.QueryEscape(k)
		}
		return fmt.Sprintf(`<a href="%s"%s>%s <span class="count">(%d)</span></a>`, v10esc(href), cur, v10esc(label), n)
	}
	fmt.Fprintf(&b, `<ul class="subsubsub"><li class="all">%s |</li><li class="manual">%s |</li><li class="scheduled">%s |</li><li class="safety">%s</li></ul>`,
		link("", "All", len(snaps)), link("manual", "Manual", counts["manual"]), link("scheduled", "Scheduled", counts["scheduled"]), link("safety", "Safety checkpoints", counts["safety"]))

	b.WriteString(`<div class="rg-continuity-layout"><div class="rg-continuity-main">`)
	if len(snaps) > 0 {
		s := snaps[0]
		pct := 0
		if s.TotalLeaves > 0 {
			pct = s.ReusedLeaves * 100 / s.TotalLeaves
		}
		fmt.Fprintf(&b, `<div class="postbox rg-snapshot-card" id="rg-latest-snapshot"><div class="postbox-header"><h2 class="hndle">Latest snapshot</h2></div><div class="inside">`)
		fmt.Fprintf(&b, `<p class="rg-snapshot-title"><strong>%s</strong> <span class="rg-badge rg-kind-%s">%s</span></p>`, v10esc(s.Label), v10esc(string(s.Kind)), v10esc(v10KindLabel(s.Kind)))
		fmt.Fprintf(&b, `<p class="rg-merkle-line">Merkle root <code class="rg-merkle-pill" title="RFC 9162 SHA-256 Merkle root">%s</code></p>`, v10esc(s.MerkleRoot))
		fmt.Fprintf(&b, `<ul class="rg-snapshot-stats"><li><strong>%d</strong> leaves</li><li><strong>%d</strong> new</li><li><strong>%d</strong> reused</li><li><strong>%s</strong> logical</li><li><strong>%s</strong> transferred</li></ul>`,
			s.TotalLeaves, s.NewLeaves, s.ReusedLeaves, v10esc(v10HumanBytes(s.LogicalBytes)), v10esc(v10HumanBytes(s.TransferredBytes)))
		fmt.Fprintf(&b, `<p class="rg-dedup-meter"><label for="rg-dedup-%s">Incremental deduplication: %d%% of leaves reused</label> <progress class="rg-quota-progress" id="rg-dedup-%s" value="%d" max="%d">%d%%</progress></p>`,
			v10esc(s.ID), pct, v10esc(s.ID), s.ReusedLeaves, max(s.TotalLeaves, 1), pct)
		fmt.Fprintf(&b, `<p class="description">Stored on <strong>%s</strong> under <code>%s/</code> · %s · by %s</p></div></div>`,
			v10esc(p.v10ProfileName(tid, s.StorageProfileID)), v10esc(s.StoragePrefix), v10TimeTag(s.CreatedAt), v10esc(s.CreatedBy))
	}

	b.WriteString(`<h2 class="screen-reader-text">Snapshots list</h2><table class="wp-list-table widefat fixed striped rg-snapshot-table"><thead><tr>`)
	b.WriteString(`<th scope="col" class="column-primary">Snapshot</th><th scope="col">Kind</th><th scope="col">Leaves (new / reused)</th><th scope="col">Transferred</th><th scope="col">Storage</th><th scope="col">Created</th><th scope="col">Integrity</th><th scope="col">Actions</th></tr></thead><tbody>`)
	shown := 0
	for _, s := range snaps {
		isSafety := s.Kind == BackupKindPreRestoreSafety || s.Kind == BackupKindPreMergeSafety
		if kind != "" && !((kind == "safety" && isSafety) || string(s.Kind) == kind) {
			continue
		}
		shown++
		verify := `<span class="rg-verify-chip is-unknown">Not verified</span>`
		if !s.LastVerifiedAt.IsZero() {
			if s.LastVerifyOK {
				verify = `<span class="rg-verify-chip is-ok">Verified ` + v10esc(v10Time(s.LastVerifiedAt)) + `</span>`
			} else {
				verify = `<span class="rg-verify-chip is-failed">Failed ` + v10esc(v10Time(s.LastVerifiedAt)) + `</span>`
			}
		}
		fmt.Fprintf(&b, `<tr id="snapshot-%s" class="rg-snapshot-row" data-snapshot-id="%s">`, v10esc(s.ID), v10esc(s.ID))
		fmt.Fprintf(&b, `<td class="column-primary" data-colname="Snapshot"><strong>%s</strong>`, v10esc(s.Label))
		if s.Note != "" {
			fmt.Fprintf(&b, `<br><span class="description">%s</span>`, v10esc(s.Note))
		}
		fmt.Fprintf(&b, `<br><code class="rg-merkle-pill" title="Merkle root">%s</code></td>`, v10esc(s.MerkleRoot))
		fmt.Fprintf(&b, `<td data-colname="Kind"><span class="rg-badge rg-kind-%s">%s</span></td>`, v10esc(string(s.Kind)), v10esc(v10KindLabel(s.Kind)))
		fmt.Fprintf(&b, `<td data-colname="Leaves">%d <span class="description">(%d new / %d reused)</span></td>`, s.TotalLeaves, s.NewLeaves, s.ReusedLeaves)
		fmt.Fprintf(&b, `<td data-colname="Transferred">%s <span class="description">of %s</span></td>`, v10esc(v10HumanBytes(s.TransferredBytes)), v10esc(v10HumanBytes(s.LogicalBytes)))
		fmt.Fprintf(&b, `<td data-colname="Storage">%s</td><td data-colname="Created">%s</td>`, v10esc(p.v10ProfileName(tid, s.StorageProfileID)), v10TimeTag(s.CreatedAt))
		verifyURL := p.prefix + "/api/backups/" + url.PathEscape(s.ID) + "/verify"
		fmt.Fprintf(&b, `<td data-colname="Integrity"><form method="post" action="%s" class="inline-form rg-verify-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="return_to" value="%s/tools-backups#snapshot-%s"><button type="submit" class="button button-small" data-backup-verify-btn data-snapshot-id="%s" data-verify-endpoint="%s">Verify Integrity</button></form> <span class="rg-verify-result" data-backup-verify-result="%s" role="status" aria-live="polite">%s</span></td>`,
			v10esc(verifyURL), v10esc(csrfToken), pre, v10esc(s.ID), v10esc(s.ID), v10esc(verifyURL), v10esc(s.ID), verify)
		fmt.Fprintf(&b, `<td data-colname="Actions"><a class="button button-small" href="%s/tools-backups?restore=%s#rg-backup-restore">Restore…</a> <form method="post" action="%s/api/backups/%s/delete" class="inline-form"><input type="hidden" name="_csrf" value="%s"><button type="submit" class="button-link button-link-delete" data-rg-confirm="Delete snapshot %s? Unreferenced chunks are garbage-collected.">Delete</button></form></td></tr>`,
			pre, url.QueryEscape(s.ID), pre, url.PathEscape(s.ID), v10esc(csrfToken), v10esc(s.Label))
	}
	if shown == 0 {
		b.WriteString(`<tr class="no-items"><td class="colspanchange" colspan="8">No snapshots yet. Create the first snapshot to start a Merkle-verified backup chain.</td></tr>`)
	}
	b.WriteString(`</tbody></table></div>`)

	// Sidebar: create, restore, undo, retention.
	b.WriteString(`<div class="rg-continuity-side">`)
	profiles := p.v9ProfilesPayload(tid)
	profileSelect := func(name, id, current string, includeDefault bool) string {
		var s strings.Builder
		fmt.Fprintf(&s, `<select name="%s" id="%s">`, name, id)
		if includeDefault {
			s.WriteString(`<option value="">Default profile</option>`)
		}
		for _, sp := range profiles {
			sel := ""
			if sp.ID == current {
				sel = " selected"
			}
			fmt.Fprintf(&s, `<option value="%s"%s>%s (%s)</option>`, v10esc(sp.ID), sel, v10esc(sp.Name), v10esc(string(sp.Driver)))
		}
		s.WriteString(`</select>`)
		return s.String()
	}
	fmt.Fprintf(&b, `<div class="postbox" id="rg-backup-create"><div class="postbox-header"><h2 class="hndle">Create Snapshot</h2></div><div class="inside"><form method="post" action="%s/api/backups" data-backup-create-form class="rg-backup-create-form"><input type="hidden" name="_csrf" value="%s">`, pre, v10esc(csrfToken))
	b.WriteString(`<p><label for="rg-backup-label">Label</label><br><input type="text" id="rg-backup-label" name="label" class="regular-text" maxlength="160" placeholder="e.g. Before pricing launch"></p>`)
	b.WriteString(`<p><label for="rg-backup-note">Note</label><br><textarea id="rg-backup-note" name="note" rows="2" class="large-text"></textarea></p>`)
	fmt.Fprintf(&b, `<p><label for="rg-backup-profile">Storage profile</label><br>%s</p>`, profileSelect("storage_profile_id", "rg-backup-profile", "", true))
	b.WriteString(`<fieldset><legend class="screen-reader-text">Snapshot scope</legend><label><input type="checkbox" name="include_media_blobs" value="1" checked> Include media blobs</label><br><label><input type="checkbox" name="include_resources" value="1" checked> Include back-office resources</label></fieldset>`)
	b.WriteString(`<p class="submit"><button type="submit" class="button button-primary">Create Snapshot</button></p></form></div></div>`)

	selected := r.URL.Query().Get("restore")
	fmt.Fprintf(&b, `<div class="postbox" id="rg-backup-restore"><div class="postbox-header"><h2 class="hndle">Restore</h2></div><div class="inside"><form method="post" action="%s/api/backups/restore" data-backup-restore-form class="rg-backup-restore-form"><input type="hidden" name="_csrf" value="%s">`, pre, v10esc(csrfToken))
	b.WriteString(`<p><label for="rg-restore-snapshot">Snapshot</label><br><select id="rg-restore-snapshot" name="snapshot_id" required>`)
	for _, s := range snaps {
		sel := ""
		if s.ID == selected {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s — %s</option>`, v10esc(s.ID), sel, v10esc(s.Label), v10esc(v10Time(s.CreatedAt)))
	}
	b.WriteString(`</select></p><fieldset class="rg-restore-domains"><legend>Restore domains <span class="description">(none selected = full restore)</span></legend>`)
	for _, d := range [][2]string{{"restore_content", "Posts, pages, terms &amp; comments"}, {"restore_schemas_and_themes", "Post types, fields &amp; theme styles"}, {"restore_settings_and_menus", "Settings, menus, users &amp; roles"}, {"restore_media", "Media library"}, {"restore_resources", "Back-office resources"}} {
		fmt.Fprintf(&b, `<label><input type="checkbox" name="%s" value="1"> %s</label><br>`, d[0], d[1])
	}
	b.WriteString(`</fieldset><p><label><input type="checkbox" name="skip_safety_checkpoint" value="1"> Skip the automatic safety checkpoint</label></p>`)
	disabled := ""
	if len(snaps) == 0 {
		disabled = " disabled"
	}
	fmt.Fprintf(&b, `<p class="submit rg-restore-actions"><button type="submit" name="dry_run" value="1" class="button" data-restore-dryrun-btn%s>Dry-Run Restore</button> <button type="submit" class="button button-primary" data-rg-confirm="Restore this snapshot? A safety checkpoint is taken first."%s>Restore Atomically</button></p>`, disabled, disabled)
	b.WriteString(`<div class="rg-restore-result" data-restore-result role="status" aria-live="polite"></div></form>`)
	undoID, canUndo := p.LastRestoreUndoAvailable(tid)
	undoDisabled, undoNote := " disabled", "No restore to undo."
	if canUndo {
		undoDisabled, undoNote = "", "Rolls back to safety checkpoint "+undoID+"."
	}
	fmt.Fprintf(&b, `<form method="post" action="%s/api/backups/undo" class="rg-backup-undo-form"><input type="hidden" name="_csrf" value="%s"><p><button type="submit" class="button" data-backup-undo-btn%s>Undo Last Restore</button> <span class="description">%s</span></p></form></div></div>`,
		pre, v10esc(csrfToken), undoDisabled, v10esc(undoNote))

	pol := p.GetBackupRetentionPolicy(tid)
	fmt.Fprintf(&b, `<div class="postbox" id="rg-backup-retention"><div class="postbox-header"><h2 class="hndle">Retention Policy</h2></div><div class="inside"><form method="post" action="%s/api/backups/retention" class="rg-retention-form"><input type="hidden" name="_csrf" value="%s"><table class="form-table" role="presentation"><tbody>`, pre, v10esc(csrfToken))
	for _, f := range []struct {
		name, label string
		val         int
	}{{"keep_hourly", "Hourly snapshots kept", pol.KeepHourly}, {"keep_daily", "Daily snapshots kept", pol.KeepDaily}, {"keep_weekly", "Weekly snapshots kept", pol.KeepWeekly}, {"max_total_snapshots", "Maximum snapshots", pol.MaxTotalSnapshots}} {
		fmt.Fprintf(&b, `<tr><th scope="row"><label for="rg-ret-%s">%s</label></th><td><input type="number" min="0" max="10000" class="small-text" id="rg-ret-%s" name="%s" value="%d"></td></tr>`, f.name, f.label, f.name, f.name, f.val)
	}
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="rg-ret-target">Default target</label></th><td>%s</td></tr></tbody></table><p class="description">0 disables a tier; all zero keeps every snapshot. The newest snapshot and the active undo checkpoint are always kept.</p><p class="submit"><button type="submit" class="button button-primary">Save Policy</button></p></form>`,
		profileSelect("target_profile_id", "rg-ret-target", pol.TargetProfileID, true))
	fmt.Fprintf(&b, `<form method="post" action="%s/api/backups/retention/enforce" class="inline-form"><input type="hidden" name="_csrf" value="%s"><button type="submit" class="button">Enforce Now</button></form></div></div>`, pre, v10esc(csrfToken))
	b.WriteString(`</div></div>`)
	return b.String()
}

// --- Staging & Cloning -------------------------------------------------------

func (p *Panel) serveV10StagingHTML(w http.ResponseWriter, r *http.Request, pr *Principal, csrfToken, flash, flashErr string) {
	ctx := r.Context()
	if err := p.checkCapability(ctx, pr, "staging.view", "staging", "manage_options"); err != nil {
		writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
		return
	}
	lctx := p.buildV5LayoutContext(r, pr, "tools:staging", "Staging & Cloning", csrfToken, flash, flashErr)
	lctx.Breadcrumbs = []uiBreadcrumb{{Label: "Dashboard", URL: p.prefix}, {Label: "Tools", URL: p.prefix + "/tools"}, {Label: "Staging & Cloning"}}
	lctx.HelpTabs = []uiHelpTab{{ID: "staging-help", Title: "Staging & Cloning", BodyHTML: `<p class="rg-help">A staging environment is an instant copy-on-write clone of the site that shares the media library. Switch the admin to a sandbox to edit safely, review the 3-way diff (Base, Staging, Production), and promote selected changes. Conflicts are flagged when production also changed the same entity. Promotion never overwrites live comments, users, form submissions, or analytics.</p>`}}
	writeHTML(w, http.StatusOK, renderShellHTML(lctx, p.renderV10StagingBody(ctx, r, pr, csrfToken)))
}

func (p *Panel) renderV10StagingBody(ctx context.Context, r *http.Request, pr *Principal, csrfToken string) string {
	var b strings.Builder
	tid := effectiveTenantID(pr, true)
	pre := v10esc(p.prefix)
	envs := p.ListStagingEnvironments(tid)
	activeSlug, activeName, staging := p.v10LayoutEnv(r, pr)
	tab := r.URL.Query().Get("tab")
	switch tab {
	case "environments", "diff", "clone":
	default:
		tab = "environments"
		if len(envs) > 0 && r.URL.Query().Get("env") != "" {
			tab = "diff"
		}
	}
	b.WriteString(`<h1 class="wp-heading-inline">Staging &amp; Cloning</h1> <a href="` + pre + `/tools-staging?tab=environments#rg-staging-create" class="page-title-action">Create Staging Site</a><hr class="wp-header-end">`)
	b.WriteString(p.v10JobStatusHTML("staging_promote"))
	if staging {
		fmt.Fprintf(&b, `<div class="notice notice-warning rg-staging-active-banner" role="status"><p><strong>You are editing Staging: %s.</strong> Content, theme, menu, and settings changes stay in this sandbox until you promote them. <a href="%s/staging/%s/preview/" target="_blank" rel="noopener">Preview sandbox</a></p></div>`,
			v10esc(activeName), pre, url.PathEscape(activeSlug))
	}
	// Environment switcher bar.
	fmt.Fprintf(&b, `<div class="rg-staging-env-bar"><form method="post" action="%s/api/staging/switch" data-staging-switch-form class="rg-staging-switch-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="return_to" value="%s"><label for="rg-env-switch">Active environment</label> <select id="rg-env-switch" name="env"><option value="">Live Production</option>`,
		pre, v10esc(csrfToken), v10esc(p.prefix+"/tools-staging?tab="+tab))
	for _, e := range envs {
		if e.Status == "archived" {
			continue
		}
		sel := ""
		if e.Slug == activeSlug {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>Staging: %s</option>`, v10esc(e.Slug), sel, v10esc(e.Name))
	}
	cur := "Live Production"
	if staging {
		cur = "Staging: " + activeName
	}
	fmt.Fprintf(&b, `</select> <button type="submit" class="button">Switch Environment</button> <span class="rg-env-current">Currently: <strong>%s</strong></span></form></div>`, v10esc(cur))

	tabs := []struct{ id, label string }{{"environments", "Environments"}, {"diff", "Diff &amp; Promote"}, {"clone", "Clone &amp; Migrate"}}
	b.WriteString(`<nav class="nav-tab-wrapper wp-clearfix" aria-label="Staging sections">`)
	for _, t := range tabs {
		cls, aria := "nav-tab", ""
		if t.id == tab {
			cls, aria = "nav-tab nav-tab-active", ` aria-current="page"`
		}
		href := p.prefix + "/tools-staging?tab=" + t.id
		if t.id == "diff" && r.URL.Query().Get("env") != "" {
			href += "&env=" + url.QueryEscape(r.URL.Query().Get("env"))
		}
		fmt.Fprintf(&b, `<a href="%s" class="%s"%s>%s</a>`, v10esc(href), cls, aria, t.label)
	}
	b.WriteString(`</nav>`)

	switch tab {
	case "diff":
		b.WriteString(p.renderV10DiffTab(ctx, r, pr, envs, csrfToken))
	case "clone":
		b.WriteString(p.renderV10CloneTab(csrfToken))
	default:
		b.WriteString(p.renderV10EnvironmentsTab(envs, activeSlug, csrfToken))
	}
	return b.String()
}

func (p *Panel) renderV10EnvironmentsTab(envs []StagingEnvironment, activeSlug, csrfToken string) string {
	var b strings.Builder
	pre := v10esc(p.prefix)
	b.WriteString(`<div class="rg-continuity-layout"><div class="rg-continuity-main"><table class="wp-list-table widefat fixed striped rg-staging-table"><thead><tr><th scope="col" class="column-primary">Environment</th><th scope="col">Status</th><th scope="col">Base</th><th scope="col">Created</th><th scope="col">Last promoted</th><th scope="col">Actions</th></tr></thead><tbody>`)
	if len(envs) == 0 {
		b.WriteString(`<tr class="no-items"><td class="colspanchange" colspan="6">No staging environments yet. Create one to clone production instantly.</td></tr>`)
	}
	for _, e := range envs {
		active := ""
		if e.Slug == activeSlug {
			active = ` <span class="rg-badge rg-env-active">Active</span>`
		}
		fmt.Fprintf(&b, `<tr id="env-%s" class="rg-staging-row is-%s"><td class="column-primary" data-colname="Environment"><strong><a href="%s/tools-staging?tab=diff&amp;env=%s">%s</a></strong>%s<br><code>%s</code>`,
			v10esc(e.Slug), v10esc(e.Status), pre, url.QueryEscape(e.Slug), v10esc(e.Name), active, v10esc(e.Slug))
		if e.Description != "" {
			fmt.Fprintf(&b, `<br><span class="description">%s</span>`, v10esc(e.Description))
		}
		fmt.Fprintf(&b, `</td><td data-colname="Status"><span class="rg-badge rg-env-status-%s">%s</span></td><td data-colname="Base"><code class="rg-merkle-pill">%s</code></td><td data-colname="Created">%s</td><td data-colname="Last promoted">%s</td>`,
			v10esc(e.Status), v10esc(e.Status), v10esc(e.BaseSnapshotID), v10TimeTag(e.CreatedAt), v10TimeTag(e.PromotedAt))
		fmt.Fprintf(&b, `<td data-colname="Actions"><a class="button button-small" href="%s/tools-staging?tab=diff&amp;env=%s">View diff</a> <a class="button button-small" href="%s/staging/%s/preview/" target="_blank" rel="noopener">Preview</a> `,
			pre, url.QueryEscape(e.Slug), pre, url.PathEscape(e.Slug))
		fmt.Fprintf(&b, `<form method="post" action="%s/api/staging/switch" class="inline-form" data-staging-switch-form><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="env" value="%s"><input type="hidden" name="return_to" value="%s/tools-staging"><button type="submit" class="button button-small">Switch to</button></form> `,
			pre, v10esc(csrfToken), v10esc(e.Slug), pre)
		fmt.Fprintf(&b, `<form method="post" action="%s/api/staging/%s/sync" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="return_to" value="%s/tools-staging?tab=diff&amp;env=%s"><button type="submit" class="button button-small">Sync from production</button></form> `,
			pre, url.PathEscape(e.Slug), v10esc(csrfToken), pre, url.QueryEscape(e.Slug))
		fmt.Fprintf(&b, `<form method="post" action="%s/api/staging/%s/delete" class="inline-form"><input type="hidden" name="_csrf" value="%s"><button type="submit" class="button-link button-link-delete" data-rg-confirm="Delete staging environment %s?">Delete</button></form></td></tr>`,
			pre, url.PathEscape(e.Slug), v10esc(csrfToken), v10esc(e.Name))
	}
	b.WriteString(`</tbody></table></div><div class="rg-continuity-side">`)
	fmt.Fprintf(&b, `<div class="postbox" id="rg-staging-create"><div class="postbox-header"><h2 class="hndle">Create Staging Site</h2></div><div class="inside"><form method="post" action="%s/api/staging" class="rg-staging-create-form"><input type="hidden" name="_csrf" value="%s">`, pre, v10esc(csrfToken))
	b.WriteString(`<p><label for="rg-stg-name">Name</label><br><input type="text" id="rg-stg-name" name="name" class="regular-text" required maxlength="120" placeholder="Q4 Launch Sandbox"></p>`)
	b.WriteString(`<p><label for="rg-stg-slug">Slug</label><br><input type="text" id="rg-stg-slug" name="slug" class="regular-text" maxlength="64" pattern="[a-z0-9-]*" placeholder="q4-launch-sandbox"></p>`)
	b.WriteString(`<p><label for="rg-stg-desc">Description</label><br><textarea id="rg-stg-desc" name="description" rows="2" class="large-text"></textarea></p>`)
	b.WriteString(`<p class="description">Cloning is instant: site state is copied while media blobs and storage stay shared.</p><p class="submit"><button type="submit" class="button button-primary">Create Staging Site</button></p></form></div></div></div></div>`)
	return b.String()
}

func (p *Panel) renderV10DiffTab(ctx context.Context, r *http.Request, pr *Principal, envs []StagingEnvironment, csrfToken string) string {
	var b strings.Builder
	pre := v10esc(p.prefix)
	if len(envs) == 0 {
		return `<div class="notice notice-info inline"><p>Create a staging environment to see a 3-way diff.</p></div>`
	}
	slug := r.URL.Query().Get("env")
	if slug == "" {
		slug = envs[0].Slug
	}
	rep, err := p.DiffStagingEnvironment(ctx, pr, slug)
	if err != nil {
		return `<div class="notice notice-error inline"><p>` + v10esc(err.Error()) + `</p></div>`
	}
	b.WriteString(`<div class="rg-diff-viewer" data-env-slug="` + v10esc(rep.EnvSlug) + `">`)
	fmt.Fprintf(&b, `<h2>3-way diff: <span class="rg-diff-env-name">%s</span> → Production</h2>`, v10esc(rep.EnvName))
	if len(envs) > 1 {
		b.WriteString(`<form method="get" action="` + pre + `/tools-staging" class="rg-diff-env-picker"><input type="hidden" name="tab" value="diff"><label for="rg-diff-env">Environment</label> <select id="rg-diff-env" name="env">`)
		for _, e := range envs {
			sel := ""
			if e.Slug == rep.EnvSlug {
				sel = " selected"
			}
			fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, v10esc(e.Slug), sel, v10esc(e.Name))
		}
		b.WriteString(`</select> <button type="submit" class="button">Show diff</button></form>`)
	}
	filter := r.URL.Query().Get("change")
	flink := func(k, label string, n int) string {
		cur := ""
		if filter == k {
			cur = ` class="current" aria-current="page"`
		}
		href := p.prefix + "/tools-staging?tab=diff&env=" + url.QueryEscape(rep.EnvSlug)
		if k != "" {
			href += "&change=" + k
		}
		return fmt.Sprintf(`<a href="%s"%s>%s <span class="count">(%d)</span></a>`, v10esc(href), cur, label, n)
	}
	fmt.Fprintf(&b, `<ul class="subsubsub"><li class="all">%s |</li><li class="added">%s |</li><li class="modified">%s |</li><li class="deleted">%s |</li><li class="conflict">%s</li></ul><br class="clear">`,
		flink("", "All", len(rep.Changes)), flink("added", "Added", rep.AddedCount), flink("modified", "Modified", rep.ModifiedCount), flink("deleted", "Deleted", rep.DeletedCount), flink("conflict", "Conflicts", rep.ConflictCount))

	b.WriteString(`<div class="postbox rg-preserved-live"><div class="postbox-header"><h2 class="hndle">Preserved live operational data</h2></div><div class="inside"><ul class="rg-preserved-counts">`)
	for _, k := range []struct{ key, label string }{{"comments", "Comments"}, {"users", "Users"}, {"form_submissions", "Form submissions"}, {"analytics", "Analytics records"}, {"bookings", "Bookings & tickets"}} {
		fmt.Fprintf(&b, `<li data-preserved="%s"><strong>%d</strong> %s</li>`, k.key, rep.PreservedLiveCounts[k.key], k.label)
	}
	b.WriteString(`</ul><p class="description">Promotion never overwrites these production records while “Preserve live operational data” is checked.</p></div></div>`)

	if len(rep.Changes) == 0 {
		b.WriteString(`<div class="notice notice-success inline"><p>Staging matches production — nothing to promote.</p></div></div>`)
		return b.String()
	}
	fmt.Fprintf(&b, `<form method="post" action="%s/api/staging/%s/promote" data-staging-promote-form class="rg-staging-promote-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="return_to" value="%s/tools-staging?tab=diff&amp;env=%s">`,
		pre, url.PathEscape(rep.EnvSlug), v10esc(csrfToken), pre, url.QueryEscape(rep.EnvSlug))
	b.WriteString(`<div class="tablenav top rg-diff-toolbar"><div class="alignleft actions"><label><input type="checkbox" data-staging-select-all> Select all non-conflicting</label> <span class="rg-selected-count" data-staging-selected-count aria-live="polite">0 selected</span></div><br class="clear"></div>`)
	for _, ch := range rep.Changes {
		if filter != "" && !((filter == "conflict" && ch.Conflict) || ch.ChangeType == filter) {
			continue
		}
		cls := "postbox rg-diff-entity-card is-" + ch.ChangeType
		if ch.Conflict {
			cls += " is-conflict"
		}
		id := "chg-" + strings.NewReplacer("/", "-", ":", "-", ".", "-").Replace(ch.EntityKey)
		conflictAttr := "false"
		if ch.Conflict {
			conflictAttr = "true"
		}
		fmt.Fprintf(&b, `<div class="%s" id="%s" data-entity-key="%s" data-domain="%s">`, cls, v10esc(id), v10esc(ch.EntityKey), v10esc(ch.Domain))
		fmt.Fprintf(&b, `<div class="postbox-header rg-diff-entity-head"><label class="rg-diff-entity-select"><input type="checkbox" name="entity_keys" value="%s" data-staging-entity-check data-conflict="%s" aria-describedby="%s-summary"> <span class="rg-diff-entity-title">%s</span></label>`,
			v10esc(ch.EntityKey), conflictAttr, v10esc(id), v10esc(ch.Title))
		fmt.Fprintf(&b, ` <span class="rg-badge rg-domain-%s">%s</span> <span class="rg-badge rg-change-%s">%s</span>`, v10esc(ch.Domain), v10esc(strings.ReplaceAll(ch.Domain, "_", " / ")), v10esc(ch.ChangeType), v10esc(ch.ChangeType))
		if ch.Conflict {
			b.WriteString(` <span class="rg-badge rg-change-conflict">conflict</span>`)
		}
		b.WriteString(`</div><div class="inside">`)
		fmt.Fprintf(&b, `<p class="description" id="%s-summary">%s · <code>%s</code></p>`, v10esc(id), v10esc(ch.Summary), v10esc(ch.EntityKey))
		if ch.Conflict {
			fmt.Fprintf(&b, `<p class="rg-conflict-reason">%s</p>`, v10esc(ch.ConflictReason))
		}
		b.WriteString(`<details class="rg-diff-details"`)
		if len(ch.Hunks) <= 40 {
			b.WriteString(` open`)
		}
		b.WriteString(`><summary>Line diff (production → staging)</summary>`)
		b.WriteString(renderV10HunkTable(ch.Hunks))
		b.WriteString(`</details></div></div>`)
	}
	b.WriteString(`<div class="rg-promote-options postbox"><div class="inside"><p><label><input type="hidden" name="preserve_live_operational_data" value="0"><input type="checkbox" name="preserve_live_operational_data" value="1" checked> Preserve live operational data (comments, users, submissions, analytics)</label></p>`)
	b.WriteString(`<p><label><input type="checkbox" name="allow_overwrite_conflicts" value="1"> Allow overwriting conflicting production changes</label></p><p class="rg-promote-guard" data-staging-promote-guard role="status" aria-live="polite"></p>`)
	b.WriteString(`<p class="submit"><button type="submit" class="button button-primary" data-staging-promote-btn data-rg-confirm="Promote the selected staged changes to production? A pre-merge safety snapshot is taken first.">Promote Selected to Production</button> <span class="description">Leave everything unchecked to promote all non-conflicting changes.</span></p></div></div></form></div>`)
	return b.String()
}

// renderV10HunkTable renders a WordPress-revisions-style diff table with 3 lines of context around changes.
func renderV10HunkTable(hunks []TextDiffHunk) string {
	var b strings.Builder
	b.WriteString(`<table class="rg-diff-hunk-table widefat"><caption class="screen-reader-text">Line diff</caption><thead><tr><th scope="col" class="rg-diff-gutter">±</th><th scope="col">Line</th></tr></thead><tbody>`)
	keep := make([]bool, len(hunks))
	for i, h := range hunks {
		if h.Op != "equal" {
			for j := max(0, i-3); j <= min(len(hunks)-1, i+3); j++ {
				keep[j] = true
			}
		}
	}
	skipped := 0
	flush := func() {
		if skipped > 0 {
			fmt.Fprintf(&b, `<tr class="is-equal rg-diff-skip"><td class="rg-diff-gutter">⋯</td><td><span class="description">%d unchanged lines</span></td></tr>`, skipped)
			skipped = 0
		}
	}
	for i, h := range hunks {
		if !keep[i] {
			skipped++
			continue
		}
		flush()
		sign, cls, label := " ", "is-equal", "unchanged"
		switch h.Op {
		case "insert":
			sign, cls, label = "+", "is-insert", "added"
		case "delete":
			sign, cls, label = "−", "is-delete", "removed"
		}
		fmt.Fprintf(&b, `<tr class="%s"><td class="rg-diff-gutter"><span aria-hidden="true">%s</span><span class="screen-reader-text">%s</span></td><td><code>%s</code></td></tr>`, cls, sign, label, v10esc(h.Line))
	}
	flush()
	if len(hunks) == 0 {
		b.WriteString(`<tr class="is-equal"><td class="rg-diff-gutter"></td><td><span class="description">No textual differences.</span></td></tr>`)
	}
	b.WriteString(`</tbody></table>`)
	return b.String()
}

func (p *Panel) renderV10CloneTab(csrfToken string) string {
	var b strings.Builder
	pre := v10esc(p.prefix)
	b.WriteString(`<div class="rg-continuity-layout"><div class="rg-continuity-main">`)
	fmt.Fprintf(&b, `<div class="postbox rg-clone-export"><div class="postbox-header"><h2 class="hndle">Export portable clone bundle</h2></div><div class="inside"><p>Download a self-verifying zip (content-addressed leaves + Merkle root) of the whole site to migrate or clone it into another RawGo deployment.</p><p><a class="button button-primary" href="%s/api/staging/clone-export" download data-sdspa-ignore>Download bundle</a> <a class="button" href="%s/api/staging/clone-export?include_media=1" download data-sdspa-ignore>Download with media</a></p></div></div>`, pre, pre)
	fmt.Fprintf(&b, `<div class="postbox rg-clone-import"><div class="postbox-header"><h2 class="hndle">Import clone bundle</h2></div><div class="inside"><form method="post" action="%s/api/staging/clone-import" enctype="multipart/form-data" class="rg-clone-import-form"><input type="hidden" name="_csrf" value="%s">`, pre, v10esc(csrfToken))
	b.WriteString(`<p><label for="rg-clone-file">Bundle (.zip)</label><br><input type="file" id="rg-clone-file" name="bundle" accept=".zip,application/zip" required></p>`)
	fmt.Fprintf(&b, `<p><label for="rg-clone-url">Rewrite site URL to</label><br><input type="url" id="rg-clone-url" name="target_site_url" class="regular-text" value="%s" placeholder="https://new.example.com"></p>`, v10esc(p.cfg.SiteURL))
	b.WriteString(`<p><label><input type="checkbox" name="dry_run" value="1" checked> Dry run (verify only)</label></p><p class="description">Every leaf is SHA-256 verified and the Merkle root recomputed before anything changes. A real import takes a safety checkpoint and can be undone from Backups &amp; Continuity.</p>`)
	b.WriteString(`<p class="submit"><button type="submit" class="button button-primary">Import Bundle</button></p></form></div></div></div></div>`)
	return b.String()
}

// --- Performance & Edge Cache ------------------------------------------------

func (p *Panel) serveV10PerformanceHTML(w http.ResponseWriter, r *http.Request, pr *Principal, csrfToken, flash, flashErr string) {
	ctx := r.Context()
	if err := p.checkCapability(ctx, pr, "edge.view", "performance", "manage_options"); err != nil {
		writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
		return
	}
	lctx := p.buildV5LayoutContext(r, pr, "settings:performance", "Performance & Edge Cache", csrfToken, flash, flashErr)
	lctx.Breadcrumbs = []uiBreadcrumb{{Label: "Dashboard", URL: p.prefix}, {Label: "Settings", URL: p.prefix + "/settings?group=general"}, {Label: "Performance & Edge Cache"}}
	lctx.HelpTabs = []uiHelpTab{{ID: "perf-help", Title: "Edge Cache", BodyHTML: `<p class="rg-help">The edge cache stores anonymous public pages in a 32-shard memory cache indexed by surrogate keys (for example <code>post:42</code>, <code>type:post</code>, <code>archive:home</code>, <code>theme:active</code>). Saving content purges only the affected keys. Concurrent misses collapse into one render (singleflight) and stale entries are served while revalidating. Requests with sessions, authorization, previews, or admin paths always bypass the cache.</p>`}}
	writeHTML(w, http.StatusOK, renderShellHTML(lctx, p.renderV10PerformanceBody(effectiveTenantID(pr, true), csrfToken)))
}

func v10Micros(us int64) string {
	switch {
	case us >= 1_000_000:
		return fmt.Sprintf("%.2f s", float64(us)/1e6)
	case us >= 1000:
		return fmt.Sprintf("%.2f ms", float64(us)/1000)
	}
	return fmt.Sprintf("%d µs", us)
}

func (p *Panel) renderV10PerformanceBody(tid, csrfToken string) string {
	var b strings.Builder
	pre := v10esc(p.prefix)
	st := p.GetEdgeCacheStats(tid)
	cfg := p.GetEdgePerformanceConfig(tid)
	b.WriteString(`<h1 class="wp-heading-inline">Performance &amp; Edge Cache</h1><hr class="wp-header-end">`)
	b.WriteString(p.v10JobStatusHTML("cache_warm"))
	if !cfg.Enabled {
		b.WriteString(`<div class="notice notice-warning inline"><p>The edge cache is disabled. Public requests are served directly by the origin.</p></div>`)
	}
	hitPct := int(st.HitRatio*100 + 0.5)
	b.WriteString(`<div class="rg-perf-kpi-grid">`)
	kpi := func(key, label, value, detail string) {
		fmt.Fprintf(&b, `<div class="postbox rg-perf-kpi" data-kpi="%s"><div class="inside"><p class="rg-perf-kpi-label">%s</p><p class="rg-perf-kpi-value">%s</p><p class="rg-perf-kpi-detail description">%s</p></div></div>`, key, v10esc(label), v10esc(value), detail)
	}
	kpi("hit_ratio", "Hit ratio", fmt.Sprintf("%d%%", hitPct), fmt.Sprintf(`<progress class="rg-quota-progress" value="%d" max="100" aria-label="Hit ratio">%d%%</progress> %d hits · %d stale · %d misses`, hitPct, hitPct, st.Hits, st.StaleHits, st.Misses))
	kpi("p50", "p50 latency", v10Micros(st.P50LatencyMicros), "Median edge response time")
	kpi("p95", "p95 latency", v10Micros(st.P95LatencyMicros), "95th percentile")
	kpi("p99", "p99 latency", v10Micros(st.P99LatencyMicros), "99th percentile tail")
	bytesPct := 0
	if st.MaxBytes > 0 {
		bytesPct = int(st.BytesUsed * 100 / st.MaxBytes)
	}
	kpi("entries", "Cached entries", strconv.Itoa(st.Entries), fmt.Sprintf(`<progress class="rg-quota-progress" value="%d" max="%d" aria-label="Memory used">%d%%</progress> %s of %s`, st.BytesUsed, max(st.MaxBytes, 1), bytesPct, v10esc(v10HumanBytes(st.BytesUsed)), v10esc(v10HumanBytes(st.MaxBytes))))
	kpi("coalesced", "Coalesced misses", strconv.FormatInt(st.CoalescedWaiters, 10), "Requests that waited on a single in-flight render (stampede shield)")
	kpi("bypassed", "Bypassed (unsafe)", strconv.FormatInt(st.BypassedUnsafe, 10), "Sessions, auth, previews, admin, non-200, Set-Cookie")
	kpi("tags", "Surrogate tags", strconv.Itoa(len(st.TagCounts)), fmt.Sprintf("%d surgical invalidations", st.Invalidations))
	b.WriteString(`</div>`)

	b.WriteString(`<div class="rg-continuity-layout"><div class="rg-continuity-main">`)
	b.WriteString(`<h2>Cached entries</h2><table class="wp-list-table widefat fixed striped rg-edge-entries-table"><thead><tr>`)
	for _, c := range []struct{ key, label, typ string }{{"url", "URL", "text"}, {"status", "Status", "number"}, {"hits", "Hits", "number"}, {"bytes", "Size", "number"}, {"render", "Render", "number"}, {"tags", "Surrogate keys", "text"}, {"expires", "Expires", "number"}} {
		fmt.Fprintf(&b, `<th scope="col" data-edge-sort="%s" data-sort-type="%s" aria-sort="none"><button type="button" class="rg-sort-button">%s</button></th>`, c.key, c.typ, v10esc(c.label))
	}
	b.WriteString(`</tr></thead><tbody>`)
	if len(st.TopEntries) == 0 {
		b.WriteString(`<tr class="no-items"><td class="colspanchange" colspan="7">The cache is empty. Warm it or visit public pages anonymously.</td></tr>`)
	}
	for _, e := range st.TopEntries {
		fmt.Fprintf(&b, `<tr><td data-colname="URL" data-sort-value="%s"><code>%s</code></td><td data-colname="Status" data-sort-value="%d">%d</td><td data-colname="Hits" data-sort-value="%d">%d</td><td data-colname="Size" data-sort-value="%d">%s</td><td data-colname="Render" data-sort-value="%d">%s</td><td data-colname="Surrogate keys" data-sort-value="%s">`,
			v10esc(e.URL), v10esc(e.URL), e.StatusCode, e.StatusCode, e.Hits, e.Hits, e.Bytes, v10esc(v10HumanBytes(e.Bytes)), e.RenderMicros, v10esc(v10Micros(e.RenderMicros)), v10esc(strings.Join(e.SurrogateKeys, " ")))
		for _, t := range e.SurrogateKeys {
			fmt.Fprintf(&b, `<code class="rg-tag-chip">%s</code> `, v10esc(t))
		}
		fmt.Fprintf(&b, `</td><td data-colname="Expires" data-sort-value="%d">%s</td></tr>`, e.ExpiresAt.Unix(), v10TimeTag(e.ExpiresAt))
	}
	b.WriteString(`</tbody></table>`)

	tags := make([]string, 0, len(st.TagCounts))
	for t := range st.TagCounts {
		tags = append(tags, t)
	}
	sort.Slice(tags, func(i, j int) bool {
		if st.TagCounts[tags[i]] != st.TagCounts[tags[j]] {
			return st.TagCounts[tags[i]] > st.TagCounts[tags[j]]
		}
		return tags[i] < tags[j]
	})
	b.WriteString(`<h2>Surrogate key index</h2><table class="wp-list-table widefat fixed striped rg-edge-tags-table"><thead><tr><th scope="col">Surrogate key</th><th scope="col">Cached entries</th></tr></thead><tbody>`)
	if len(tags) == 0 {
		b.WriteString(`<tr class="no-items"><td colspan="2">No surrogate keys indexed yet.</td></tr>`)
	}
	for i, t := range tags {
		if i >= 60 {
			break
		}
		fmt.Fprintf(&b, `<tr><td><code>%s</code></td><td>%d</td></tr>`, v10esc(t), st.TagCounts[t])
	}
	b.WriteString(`</tbody></table></div><div class="rg-continuity-side">`)

	fmt.Fprintf(&b, `<div class="postbox rg-edge-actions"><div class="postbox-header"><h2 class="hndle">Cache actions</h2></div><div class="inside">`)
	fmt.Fprintf(&b, `<form method="post" action="%s/api/edge/warm" class="rg-edge-warm-form"><input type="hidden" name="_csrf" value="%s"><p><label for="rg-warm-paths">Extra paths</label><br><input type="text" id="rg-warm-paths" name="paths" class="regular-text" placeholder="/pricing /docs"></p><p><button type="submit" class="button button-primary" data-edge-warm-btn>Warm Edge Cache</button></p></form>`, pre, v10esc(csrfToken))
	fmt.Fprintf(&b, `<form method="post" action="%s/api/edge/purge-tags" data-edge-purge-tag-form class="rg-edge-purge-tag-form"><input type="hidden" name="_csrf" value="%s"><p><label for="rg-purge-tags">Purge surrogate keys</label><br><input type="text" id="rg-purge-tags" name="tags" class="regular-text" placeholder="post:42, archive:home" required></p><p><button type="submit" class="button">Purge Tags</button></p></form>`, pre, v10esc(csrfToken))
	fmt.Fprintf(&b, `<form method="post" action="%s/api/edge/purge-url" class="rg-edge-purge-url-form"><input type="hidden" name="_csrf" value="%s"><p><label for="rg-purge-url">Purge one URL</label><br><input type="text" id="rg-purge-url" name="url" class="regular-text" placeholder="/posts/hello-world" required></p><p><button type="submit" class="button">Purge URL</button></p></form>`, pre, v10esc(csrfToken))
	fmt.Fprintf(&b, `<form method="post" action="%s/api/edge/purge-all" class="rg-edge-purge-all-form"><input type="hidden" name="_csrf" value="%s"><p><button type="submit" class="button rg-btn-danger" data-edge-purge-all-btn data-rg-confirm="Purge every cached page?">Purge All</button></p></form></div></div>`, pre, v10esc(csrfToken))

	fmt.Fprintf(&b, `<div class="postbox rg-edge-config"><div class="postbox-header"><h2 class="hndle">Edge settings</h2></div><div class="inside"><form method="post" action="%s/api/edge/config" class="rg-edge-config-form"><input type="hidden" name="_csrf" value="%s"><fieldset><legend class="screen-reader-text">Features</legend>`, pre, v10esc(csrfToken))
	for _, f := range []struct {
		name, label string
		on          bool
	}{{"enabled", "Enable edge cache", cfg.Enabled}, {"enable_gzip", "Gzip compression (Vary: Accept-Encoding)", cfg.EnableGzip}, {"enable_etag_304", "Strong ETags with 304 Not Modified", cfg.EnableETag304}, {"enable_cwv_image_hints", "Core Web Vitals image hints (LCP fetchpriority, lazy images)", cfg.EnableCWVImageHints}, {"enable_speculation_prefetch", "Speculation Rules prefetch (conservative, same-origin)", cfg.EnableSpeculationPrefetch}} {
		fmt.Fprintf(&b, `<label><input type="checkbox" name="%s" value="1"%s> %s</label><br>`, f.name, checkedAttr(f.on), v10esc(f.label))
	}
	b.WriteString(`</fieldset><table class="form-table" role="presentation"><tbody>`)
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="rg-edge-ttl">TTL (seconds)</label></th><td><input type="number" min="1" class="small-text" id="rg-edge-ttl" name="default_ttl_seconds" value="%d"></td></tr>`, cfg.DefaultTTLSeconds)
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="rg-edge-swr">Stale-while-revalidate (s)</label></th><td><input type="number" min="0" class="small-text" id="rg-edge-swr" name="stale_while_revalidate_seconds" value="%d"></td></tr>`, cfg.StaleWhileRevalidateSeconds)
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="rg-edge-max">Max entries</label></th><td><input type="number" min="1" class="small-text" id="rg-edge-max" name="max_entries" value="%d"></td></tr>`, cfg.MaxEntries)
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="rg-edge-mib">Max memory (MiB)</label></th><td><input type="number" min="1" class="small-text" id="rg-edge-mib" name="max_mib" value="%d"></td></tr>`, cfg.MaxBytes>>20)
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="rg-edge-bypass">Bypass query params</label></th><td><input type="text" class="regular-text" id="rg-edge-bypass" name="bypass_query_params" value="%s" placeholder="s, add-to-cart"></td></tr>`, v10esc(strings.Join(cfg.BypassQueryParams, ", ")))
	b.WriteString(`</tbody></table><p class="submit"><button type="submit" class="button button-primary">Save Settings</button></p></form></div></div></div></div>`)
	return b.String()
}
