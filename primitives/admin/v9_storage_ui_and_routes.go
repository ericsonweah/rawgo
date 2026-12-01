// Package admin — V9 Storage & CDN settings, Virtual Folders/Versioning workspace, Document Library studio,
// public gated delivery (/dl/*), and the V9 JSON API. All markup is strict-CSP clean: no inline style
// attributes, no <style> elements, and no inline on* handlers (behaviour lives in assets/admin.js).
package admin

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	v9MaxZipEntries    = 200
	v9MaxZipBytes      = 256 << 20
	v9UnlockCookieTTL  = 12 * time.Hour
	v9PresignRedirectT = 5 * time.Minute
)

// ---------------------------------------------------------------------------
// Small request/response helpers
// ---------------------------------------------------------------------------

func v9IsJSONRequest(r *http.Request) bool {
	return strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/json")
}

func v9DecodeJSON(w http.ResponseWriter, r *http.Request, maxBytes int64, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

// v9ReadInput reads a JSON object body or an already-parsed/parsable form into a generic map.
func (p *Panel) v9ReadInput(w http.ResponseWriter, r *http.Request) (map[string]any, bool, error) {
	if v9IsJSONRequest(r) {
		m, err := decodeJSONMap(w, r, p.maxReqBytes)
		return m, true, err
	}
	if r.Form == nil {
		r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
		if err := r.ParseForm(); err != nil {
			return nil, false, err
		}
	}
	out := make(map[string]any, len(r.Form))
	for k, vals := range r.Form {
		if len(vals) == 1 && !strings.HasSuffix(k, "[]") && k != "media_ids" {
			out[k] = vals[0]
			continue
		}
		arr := make([]any, 0, len(vals))
		for _, v := range vals {
			arr = append(arr, v)
		}
		out[strings.TrimSuffix(k, "[]")] = arr
	}
	return out, false, nil
}

func v9Strings(v any) []string {
	switch x := v.(type) {
	case nil:
		return nil
	case string:
		if strings.TrimSpace(x) == "" {
			return nil
		}
		return []string{strings.TrimSpace(x)}
	case []string:
		return x
	case []any:
		out := make([]string, 0, len(x))
		for _, it := range x {
			if s := strings.TrimSpace(fmt.Sprint(it)); s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	return []string{strOrEmpty(v)}
}

func v9Bool(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		s := strings.ToLower(strings.TrimSpace(x))
		return s == "1" || s == "true" || s == "on" || s == "yes"
	case float64:
		return x != 0
	}
	return false
}

func (p *Panel) v9ReturnTo(raw, fallback string) string {
	rt := strings.TrimSpace(raw)
	if rt == "" || strings.HasPrefix(rt, "//") || !strings.HasPrefix(rt, p.prefix+"/") || strings.ContainsAny(rt, "\r\n") {
		return fallback
	}
	return rt
}

func v9WithQuery(target string, kv ...string) string {
	u, err := url.Parse(target)
	if err != nil {
		return target
	}
	q := u.Query()
	for i := 0; i+1 < len(kv); i += 2 {
		if kv[i+1] == "" {
			q.Del(kv[i])
		} else {
			q.Set(kv[i], kv[i+1])
		}
	}
	u.RawQuery = q.Encode()
	return u.String()
}

func (p *Panel) v9Redirect(w http.ResponseWriter, r *http.Request, target, flash, errMsg string) {
	if flash != "" {
		target = v9WithQuery(target, "flash", flash)
	}
	if errMsg != "" {
		target = v9WithQuery(target, "err", errMsg)
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// v9Respond answers JSON clients with payload and plain HTML form posts with a 303 redirect (progressive enhancement).
func (p *Panel) v9Respond(w http.ResponseWriter, r *http.Request, isJSON bool, status int, payload any, returnTo, flash string) {
	if isJSON || wantsJSON(r) || returnTo == "" {
		writeJSON(w, status, payload)
		return
	}
	p.v9Redirect(w, r, returnTo, flash, "")
}

func (p *Panel) v9Fail(w http.ResponseWriter, r *http.Request, isJSON bool, err error, returnTo string) {
	if isJSON || wantsJSON(r) || returnTo == "" {
		writeDomainError(w, err)
		return
	}
	p.v9Redirect(w, r, returnTo, "", err.Error())
}

func v9ClientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err != nil {
		return strings.TrimSpace(r.RemoteAddr)
	}
	return host
}

// ---------------------------------------------------------------------------
// V9 JSON API: /api/storage/*, /api/media-folders/*, /api/document-libraries/*
// ---------------------------------------------------------------------------

func (p *Panel) serveV9APIRoutes(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string) bool {
	if len(segs) == 0 || p.cfg.DisableCMS {
		return false
	}
	switch segs[0] {
	case "storage":
		return p.serveV9StorageAPI(w, r, pr, segs[1:])
	case "media-folders":
		return p.serveV9FoldersAPI(w, r, pr, segs[1:])
	case "document-libraries":
		return p.serveV9LibrariesAPI(w, r, pr, segs[1:])
	}
	return false
}

func (p *Panel) v9ProfilesPayload(tid string) []StorageProfile {
	out := []StorageProfile{p.v9BuiltinProfile().Redacted()}
	for _, sp := range p.ListStorageProfiles(tid) {
		out = append(out, sp.Redacted())
	}
	return out
}

func (p *Panel) serveV9StorageAPI(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string) bool {
	ctx := r.Context()
	tid := effectiveTenantID(pr, true)
	if len(segs) == 0 {
		return false
	}
	switch segs[0] {
	case "profiles":
		if len(segs) == 1 {
			switch r.Method {
			case http.MethodGet:
				if err := p.checkCapability(ctx, pr, "storage.profile.list", "storage", "manage_options"); err != nil {
					writeDomainError(w, err)
					return true
				}
				writeJSON(w, http.StatusOK, map[string]any{"profiles": p.v9ProfilesPayload(tid), "usage": p.GetStorageUsageSummary(ctx, tid)})
				return true
			case http.MethodPost:
				var in StorageProfile
				if err := v9DecodeJSON(w, r, p.maxReqBytes, &in); err != nil {
					writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
					return true
				}
				in.ID = ""
				saved, err := p.SaveStorageProfile(ctx, pr, in)
				if err != nil {
					writeDomainError(w, err)
					return true
				}
				writeJSON(w, http.StatusCreated, map[string]any{"profile": saved.Redacted()})
				return true
			}
		}
		if len(segs) == 2 {
			id := segs[1]
			switch r.Method {
			case http.MethodGet:
				if err := p.checkCapability(ctx, pr, "storage.profile.view", "storage", "manage_options"); err != nil {
					writeDomainError(w, err)
					return true
				}
				prof, err := p.GetStorageProfile(tid, id)
				if err != nil {
					writeDomainError(w, err)
					return true
				}
				writeJSON(w, http.StatusOK, map[string]any{"profile": prof.Redacted()})
				return true
			case http.MethodPut, http.MethodPatch:
				var in StorageProfile
				if err := v9DecodeJSON(w, r, p.maxReqBytes, &in); err != nil {
					writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
					return true
				}
				in.ID = id
				saved, err := p.SaveStorageProfile(ctx, pr, in)
				if err != nil {
					writeDomainError(w, err)
					return true
				}
				writeJSON(w, http.StatusOK, map[string]any{"profile": saved.Redacted()})
				return true
			case http.MethodDelete:
				if err := p.DeleteStorageProfile(ctx, pr, id); err != nil {
					writeDomainError(w, err)
					return true
				}
				writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": id})
				return true
			}
		}
		if len(segs) == 3 && segs[2] == "probe" && r.Method == http.MethodPost {
			in, isJSON, _ := p.v9ReadInput(w, r)
			returnTo := p.v9ReturnTo(strOrEmpty(in["return_to"]), "")
			res, err := p.VerifyStorageProfile(ctx, pr, segs[1])
			if err != nil {
				p.v9Fail(w, r, isJSON, err, returnTo)
				return true
			}
			flash := "Probe OK: " + res.Message
			if !res.OK {
				flash = "Probe failed: " + res.Message
			}
			p.v9Respond(w, r, isJSON, http.StatusOK, map[string]any{"result": res}, returnTo, flash)
			return true
		}
	case "routing-rules":
		if len(segs) == 1 && r.Method == http.MethodGet {
			if err := p.checkCapability(ctx, pr, "storage.rule.list", "storage", "manage_options"); err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"rules": p.ListStorageRoutingRules(tid)})
			return true
		}
		if (len(segs) == 1 && r.Method == http.MethodPost) || (len(segs) == 2 && (r.Method == http.MethodPut || r.Method == http.MethodPatch)) {
			var in StorageRoutingRule
			if err := v9DecodeJSON(w, r, p.maxReqBytes, &in); err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return true
			}
			status := http.StatusCreated
			in.ID = ""
			if len(segs) == 2 {
				in.ID = segs[1]
				status = http.StatusOK
			}
			saved, err := p.SaveStorageRoutingRule(ctx, pr, in)
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, status, map[string]any{"rule": saved})
			return true
		}
		if len(segs) == 2 && r.Method == http.MethodDelete {
			if err := p.DeleteStorageRoutingRule(ctx, pr, segs[1]); err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": segs[1]})
			return true
		}
	case "route":
		if len(segs) == 2 && segs[1] == "evaluate" && r.Method == http.MethodPost {
			if err := p.checkCapability(ctx, pr, "storage.route", "storage", "upload_files"); err != nil {
				writeDomainError(w, err)
				return true
			}
			var in StorageRouteInput
			if err := v9DecodeJSON(w, r, p.maxReqBytes, &in); err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return true
			}
			dec := p.EvaluateStorageRoute(tid, in)
			dec.Profile = dec.Profile.Redacted()
			writeJSON(w, http.StatusOK, map[string]any{"decision": dec})
			return true
		}
	case "jobs":
		if len(segs) == 1 && r.Method == http.MethodPost {
			in, isJSON, err := p.v9ReadInput(w, r)
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_INPUT", err.Error(), nil)
				return true
			}
			returnTo := p.v9ReturnTo(strOrEmpty(in["return_to"]), p.prefix+"/settings-storage?tab=maintenance")
			req := StorageMaintenanceRequest{
				Action:          strOrEmpty(in["action"]),
				SourceProfileID: strOrEmpty(in["source_profile_id"]),
				TargetProfileID: strOrEmpty(in["target_profile_id"]),
				MediaIDs:        v9Strings(in["media_ids"]),
				Concurrency:     int(int64FromAny(in["concurrency"])),
			}
			rep, err := p.RunStorageMaintenance(ctx, pr, req)
			if err != nil {
				p.v9Fail(w, r, isJSON, err, returnTo)
				return true
			}
			p.v9Respond(w, r, isJSON, http.StatusOK, map[string]any{"report": rep}, returnTo, v9JobSummary(rep))
			return true
		}
	case "usage":
		if len(segs) == 1 && r.Method == http.MethodGet {
			if err := p.checkCapability(ctx, pr, "storage.usage", "storage", "manage_options"); err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, p.GetStorageUsageSummary(ctx, tid))
			return true
		}
	case "presigned-upload":
		if len(segs) == 1 && r.Method == http.MethodPost {
			var in PresignedUploadRequest
			if err := v9DecodeJSON(w, r, p.maxReqBytes, &in); err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return true
			}
			grant, err := p.InitPresignedUpload(ctx, pr, in)
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusCreated, map[string]any{"grant": grant})
			return true
		}
		if len(segs) == 3 && segs[2] == "complete" && r.Method == http.MethodPost {
			var in MediaUploadDetails
			if err := v9DecodeJSON(w, r, p.maxReqBytes, &in); err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return true
			}
			item, err := p.CompletePresignedUpload(ctx, pr, segs[1], in)
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusCreated, map[string]any{"item": item})
			return true
		}
	}
	return false
}

// serveV9PresignedPUT receives bytes for a presigned upload grant. The unguessable single-use token is the capability.
func (p *Panel) serveV9PresignedPUT(w http.ResponseWriter, r *http.Request, token string) {
	token = strings.Trim(token, "/")
	if token == "" || strings.Contains(token, "/") {
		writeJSONError(w, http.StatusNotFound, "NOT_FOUND", "upload grant not found", nil)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, p.maxUpBytes+1)
	n, sum, err := p.AcceptPresignedUpload(token, r.Body)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"received_bytes": n,
		"sha256":         sum,
		"complete_url":   p.prefix + "/api/storage/presigned-upload/" + token + "/complete",
	})
}

func (p *Panel) serveV9FoldersAPI(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string) bool {
	ctx := r.Context()
	tid := effectiveTenantID(pr, true)
	if len(segs) == 0 {
		switch r.Method {
		case http.MethodGet:
			if err := p.checkCapability(ctx, pr, "media.folder.list", "media", "upload_files"); err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"folders": p.ListMediaFolders(tid), "counts": p.v9FolderCounts(ctx, tid)})
			return true
		case http.MethodPost:
			var in MediaFolder
			if err := v9DecodeJSON(w, r, p.maxReqBytes, &in); err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return true
			}
			in.ID = ""
			saved, err := p.SaveMediaFolder(ctx, pr, in)
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusCreated, map[string]any{"folder": saved})
			return true
		}
	}
	if len(segs) == 1 && segs[0] == "move" && r.Method == http.MethodPost {
		in, isJSON, err := p.v9ReadInput(w, r)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "INVALID_INPUT", err.Error(), nil)
			return true
		}
		returnTo := p.v9ReturnTo(strOrEmpty(in["return_to"]), p.prefix+"/media-folders")
		ids := v9Strings(in["media_ids"])
		if len(ids) == 0 {
			ids = v9Strings(in["ids"])
		}
		if id := strOrEmpty(in["media_id"]); id != "" {
			ids = append(ids, id)
		}
		n, err := p.MoveMediaToFolder(ctx, pr, ids, strOrEmpty(in["folder_id"]))
		if err != nil {
			p.v9Fail(w, r, isJSON, err, returnTo)
			return true
		}
		p.v9Respond(w, r, isJSON, http.StatusOK, map[string]any{"moved": n, "folder_id": strOrEmpty(in["folder_id"])}, returnTo, fmt.Sprintf("Moved %d media item(s).", n))
		return true
	}
	if len(segs) == 1 {
		id := segs[0]
		switch r.Method {
		case http.MethodPut, http.MethodPatch:
			var in MediaFolder
			if err := v9DecodeJSON(w, r, p.maxReqBytes, &in); err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return true
			}
			in.ID = id
			saved, err := p.SaveMediaFolder(ctx, pr, in)
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"folder": saved})
			return true
		case http.MethodDelete:
			if err := p.DeleteMediaFolder(ctx, pr, id); err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": id})
			return true
		}
	}
	return false
}

func (p *Panel) serveV9LibrariesAPI(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string) bool {
	ctx := r.Context()
	tid := effectiveTenantID(pr, true)
	redactAll := func(in []DocumentLibrary) []DocumentLibrary {
		out := make([]DocumentLibrary, len(in))
		for i, l := range in {
			out[i] = l.Redacted()
		}
		return out
	}
	if len(segs) == 0 {
		switch r.Method {
		case http.MethodGet:
			if err := p.checkCapability(ctx, pr, "doclib.list", "document-libraries", "upload_files"); err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"libraries": redactAll(p.ListDocumentLibraries(tid))})
			return true
		case http.MethodPost:
			var in DocumentLibrary
			if err := v9DecodeJSON(w, r, p.maxReqBytes, &in); err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return true
			}
			in.ID, in.PasswordHash = "", ""
			saved, err := p.SaveDocumentLibrary(ctx, pr, in)
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusCreated, map[string]any{"library": saved.Redacted(), "url": p.prefix + "/dl/" + saved.Slug})
			return true
		}
	}
	if len(segs) == 1 {
		id := segs[0]
		switch r.Method {
		case http.MethodGet:
			if err := p.checkCapability(ctx, pr, "doclib.view", "document-libraries", "upload_files"); err != nil {
				writeDomainError(w, err)
				return true
			}
			lib, err := p.GetDocumentLibrary(tid, id)
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"library": lib.Redacted(), "url": p.prefix + "/dl/" + lib.Slug})
			return true
		case http.MethodPut, http.MethodPatch:
			var in DocumentLibrary
			if err := v9DecodeJSON(w, r, p.maxReqBytes, &in); err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return true
			}
			in.ID, in.PasswordHash = id, ""
			saved, err := p.SaveDocumentLibrary(ctx, pr, in)
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"library": saved.Redacted()})
			return true
		case http.MethodDelete:
			if err := p.DeleteDocumentLibrary(ctx, pr, id); err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": id})
			return true
		}
	}
	if len(segs) == 2 && segs[1] == "items" && r.Method == http.MethodGet {
		if err := p.checkCapability(ctx, pr, "doclib.view", "document-libraries", "upload_files"); err != nil {
			writeDomainError(w, err)
			return true
		}
		res, err := p.QueryDocumentLibraryItems(ctx, tid, segs[0], DocumentLibraryQuery{
			Search: r.URL.Query().Get("q"), SortBy: r.URL.Query().Get("sort"), Desc: strings.EqualFold(r.URL.Query().Get("dir"), "desc"),
		})
		if err != nil {
			writeDomainError(w, err)
			return true
		}
		writeJSON(w, http.StatusOK, res)
		return true
	}
	return false
}

// serveV9MediaAPIRoutes extends /api/media/<id>/... with extended details, versions, signed links and download logs.
func (p *Panel) serveV9MediaAPIRoutes(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string) bool {
	if len(segs) < 2 {
		return false
	}
	ctx := r.Context()
	tid := effectiveTenantID(pr, true)
	id := segs[0]
	switch segs[1] {
	case "extended":
		if len(segs) == 2 && (r.Method == http.MethodPatch || r.Method == http.MethodPost || r.Method == http.MethodPut) {
			var patch MediaExtendedPatch
			if err := v9DecodeJSON(w, r, p.maxReqBytes, &patch); err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return true
			}
			item, err := p.UpdateMediaExtendedDetails(ctx, pr, id, patch)
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"item": item, "public_url": p.ResolveMediaPublicURL(tid, id)})
			return true
		}
	case "versions":
		if len(segs) == 2 && r.Method == http.MethodGet {
			if err := p.checkCapability(ctx, pr, "media.view", "media", "upload_files"); err != nil {
				writeDomainError(w, err)
				return true
			}
			vs, err := p.ListMediaVersions(ctx, tid, id)
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"versions": vs})
			return true
		}
		if len(segs) == 2 && r.Method == http.MethodPost {
			name, data, note, err := p.v9ReadUploadedFile(w, r)
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			item, err := p.ReplaceMediaFile(ctx, pr, id, name, data, note)
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusCreated, map[string]any{"item": item})
			return true
		}
		if len(segs) == 4 && segs[3] == "restore" && r.Method == http.MethodPost {
			n, convErr := strconv.Atoi(strings.TrimPrefix(segs[2], "v"))
			if convErr != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_VERSION", "version must be an integer", nil)
				return true
			}
			item, err := p.RestoreMediaVersion(ctx, pr, id, n, "")
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"item": item})
			return true
		}
	case "signed-links":
		if len(segs) == 2 && r.Method == http.MethodGet {
			if err := p.checkCapability(ctx, pr, "media.signed_link", "media", "upload_files"); err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"links": p.ListSignedDownloadLinks(tid, id)})
			return true
		}
		if len(segs) == 2 && r.Method == http.MethodPost {
			in, isJSON, err := p.v9ReadInput(w, r)
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_INPUT", err.Error(), nil)
				return true
			}
			returnTo := p.v9ReturnTo(strOrEmpty(in["return_to"]), "")
			ttl := time.Duration(int64FromAny(in["ttl_seconds"])) * time.Second
			if mins := int64FromAny(in["ttl_minutes"]); mins > 0 {
				ttl = time.Duration(mins) * time.Minute
			}
			if hrs := int64FromAny(in["ttl_hours"]); hrs > 0 && ttl == 0 {
				ttl = time.Duration(hrs) * time.Hour
			}
			link, err := p.CreateSignedDownloadLink(ctx, pr, id, strOrEmpty(in["library_id"]), ttl, int(int64FromAny(in["max_downloads"])))
			if err != nil {
				p.v9Fail(w, r, isJSON, err, returnTo)
				return true
			}
			absURL := link.URL
			if base := strings.TrimRight(strings.TrimSpace(p.cfg.SiteURL), "/"); base != "" {
				absURL = base + link.URL
			}
			if returnTo != "" && !isJSON && !wantsJSON(r) {
				p.v9Redirect(w, r, v9WithQuery(returnTo, "signed_url", absURL), "Signed download link created.", "")
				return true
			}
			writeJSON(w, http.StatusCreated, map[string]any{"link": link, "url": absURL})
			return true
		}
		if len(segs) == 3 && r.Method == http.MethodDelete {
			if err := p.RevokeSignedDownloadLink(ctx, pr, segs[2]); err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"revoked": true, "id": segs[2]})
			return true
		}
	case "download-logs":
		if len(segs) == 2 && r.Method == http.MethodGet {
			logs, err := p.ListMediaDownloadLogs(ctx, pr, id, int(int64FromAny(r.URL.Query().Get("limit"))))
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"logs": logs})
			return true
		}
	}
	return false
}

func (p *Panel) v9ReadUploadedFile(w http.ResponseWriter, r *http.Request) (string, []byte, string, error) {
	if r.MultipartForm == nil {
		r.Body = http.MaxBytesReader(w, r.Body, p.maxUpBytes+65536)
		if err := r.ParseMultipartForm(4 * 1024 * 1024); err != nil {
			if strings.Contains(err.Error(), "too large") {
				return "", nil, "", ErrPayloadTooLarge
			}
			return "", nil, "", err
		}
	}
	file, hdr, err := r.FormFile("file")
	if err != nil {
		return "", nil, "", errors.New("admin: multipart field \"file\" is required")
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, p.maxUpBytes+1))
	if err != nil {
		return "", nil, "", err
	}
	if int64(len(data)) > p.maxUpBytes {
		return "", nil, "", ErrPayloadTooLarge
	}
	return hdr.Filename, data, r.FormValue("note"), nil
}

func (p *Panel) v9FolderCounts(ctx context.Context, tid string) map[string]int {
	counts := map[string]int{}
	items, err := p.media.List(ctx, tid, "")
	if err != nil {
		return counts
	}
	for _, it := range p.v9ApplyOverlays(items) {
		counts["_all"]++
		if it.FolderID == "" {
			counts["_unfiled"]++
		} else {
			counts[it.FolderID]++
		}
	}
	return counts
}

// ---------------------------------------------------------------------------
// Public / gated delivery: /dl/<slug>, /dl/<slug>/unlock, /dl/<slug>/zip, /dl/file/<id>
// ---------------------------------------------------------------------------

func (p *Panel) v9OptionalPrincipal(r *http.Request) *Principal {
	pr, err := p.resolvePrincipal(r)
	if err != nil || pr == nil {
		return nil
	}
	if p.enforceAccountActive(pr) != nil {
		return nil
	}
	return pr
}

func (p *Panel) v9IsStaff(pr *Principal, tenantID string) bool {
	return pr != nil && p.PrincipalHasCapability(pr, "upload_files") && v9TenantVisible(tenantID, pr.TenantID)
}

func (p *Panel) v9UnlockCookieName(lib DocumentLibrary) string {
	return "rg_dl_" + strings.ReplaceAll(v9SafeSegment(lib.ID), ".", "_")
}

func (p *Panel) v9UnlockValue(lib DocumentLibrary, exp int64) string {
	mac := hmac.New(sha256.New, p.v9Secret("doclib-unlock"))
	fmt.Fprintf(mac, "%s|%s|%d", lib.ID, lib.PasswordHash, exp)
	return strconv.FormatInt(exp, 10) + "." + hex.EncodeToString(mac.Sum(nil))
}

func (p *Panel) v9HasUnlockCookie(r *http.Request, lib DocumentLibrary) bool {
	c, err := r.Cookie(p.v9UnlockCookieName(lib))
	if err != nil {
		return false
	}
	expStr, _, ok := strings.Cut(c.Value, ".")
	if !ok {
		return false
	}
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || time.Now().Unix() > exp {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(c.Value), []byte(p.v9UnlockValue(lib, exp))) == 1
}

// v9LibraryGate reports whether a request may view lib, and why not ("login" | "roles" | "password" | "signed_only").
func (p *Panel) v9LibraryGate(r *http.Request, pr *Principal, lib DocumentLibrary) (bool, string) {
	if p.v9IsStaff(pr, lib.TenantID) {
		return true, ""
	}
	switch lib.Visibility {
	case "public", "":
		return true, ""
	case "authenticated":
		if pr != nil {
			return true, ""
		}
		return false, "login"
	case "roles":
		if pr == nil {
			return false, "login"
		}
		if pr.IsSuperAdmin {
			return true, ""
		}
		for _, role := range lib.AllowedRoles {
			if pr.HasRole(role) {
				return true, ""
			}
		}
		return false, "roles"
	case "password":
		if p.v9HasUnlockCookie(r, lib) {
			return true, ""
		}
		return false, "password"
	}
	return false, "signed_only"
}

// v9AuthorizeDownload decides whether a file may be delivered and in which mode.
func (p *Panel) v9AuthorizeDownload(r *http.Request, pr *Principal, item MediaItem, link *SignedDownloadLink, libSlug string) (string, string, bool) {
	if link != nil {
		return "signed_link", link.LibraryID, true
	}
	libID := ""
	if libSlug != "" {
		if lib, err := p.GetDocumentLibrary(item.TenantID, libSlug); err == nil {
			libID = lib.ID
		}
	}
	if p.v9IsStaff(pr, item.TenantID) {
		return "staff", libID, true
	}
	if item.Visibility == "private" {
		return "", "", false
	}
	folders := p.v9FolderMap(item.TenantID)
	var containing []DocumentLibrary
	for _, lib := range p.ListDocumentLibraries(item.TenantID) {
		if p.v9LibraryContains(lib, item, folders) {
			containing = append(containing, lib)
		}
	}
	if len(containing) == 0 {
		if item.Visibility == "authenticated" {
			return "authenticated", "", pr != nil
		}
		return "public", "", true
	}
	sort.SliceStable(containing, func(i, j int) bool { return containing[i].ID == libID && containing[j].ID != libID })
	for _, lib := range containing {
		if lib.Visibility == "signed_only" {
			continue
		}
		if ok, _ := p.v9LibraryGate(r, pr, lib); ok && (item.Visibility != "authenticated" || pr != nil) {
			return "library", lib.ID, true
		}
	}
	return "", "", false
}

func (p *Panel) v9DeliveryDenied(w http.ResponseWriter, r *http.Request, pr *Principal, msg string) {
	status := http.StatusForbidden
	if pr == nil {
		status = http.StatusUnauthorized
	}
	if wantsJSON(r) {
		writeJSONError(w, status, "DOWNLOAD_DENIED", msg, nil)
		return
	}
	var b strings.Builder
	b.WriteString(p.v9PublicHead("Access restricted"))
	b.WriteString(`<main id="rg-main-content" class="rg-doclib-page wrap"><div class="postbox"><div class="inside">`)
	fmt.Fprintf(&b, `<h1>Access restricted</h1><p>%s</p>`, html.EscapeString(msg))
	if pr == nil && strings.TrimSpace(p.cfg.LoginURL) != "" {
		fmt.Fprintf(&b, `<p><a class="button button-primary" href="%s">Log in</a></p>`, html.EscapeString(p.cfg.LoginURL))
	}
	b.WriteString(`</div></div></main>`)
	b.WriteString(p.v9PublicFoot())
	writeHTML(w, status, b.String())
}

func (p *Panel) serveV9Delivery(w http.ResponseWriter, r *http.Request, sub string) {
	segs := splitCleanSegments(sub)
	pr := p.v9OptionalPrincipal(r)
	switch {
	case len(segs) == 2 && segs[0] == "file" && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		p.serveV9File(w, r, pr, segs[1])
	case len(segs) == 1 && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		p.serveV9LibraryPage(w, r, pr, segs[0], http.StatusOK, "")
	case len(segs) == 2 && segs[1] == "unlock" && r.Method == http.MethodPost:
		p.serveV9Unlock(w, r, pr, segs[0])
	case len(segs) == 2 && segs[1] == "zip" && r.Method == http.MethodPost:
		p.serveV9Zip(w, r, pr, segs[0])
	default:
		http.NotFound(w, r)
	}
}

func (p *Panel) serveV9File(w http.ResponseWriter, r *http.Request, pr *Principal, mediaID string) {
	ctx := r.Context()
	q := r.URL.Query()
	tid := effectiveTenantID(pr, true)
	var link *SignedDownloadLink
	if tok := strings.TrimSpace(q.Get("token")); tok != "" {
		l, err := p.VerifySignedDownloadToken(tok, mediaID)
		if err != nil {
			p.v9DeliveryDenied(w, r, pr, err.Error())
			return
		}
		link = &l
		tid = l.TenantID
	}
	item, err := p.GetMediaItem(ctx, tid, mediaID)
	if err != nil {
		if pr != nil && tid != "" {
			http.NotFound(w, r)
			return
		}
		item, err = p.GetMediaItem(ctx, "", mediaID)
		if err != nil {
			http.NotFound(w, r)
			return
		}
	}
	_, libID, ok := p.v9AuthorizeDownload(r, pr, item, link, q.Get("lib"))
	if !ok {
		p.v9DeliveryDenied(w, r, pr, "This file is protected. Sign in, unlock its document library, or use a valid signed link.")
		return
	}
	rangeHdr := strings.TrimSpace(r.Header.Get("Range"))
	countable := r.Method == http.MethodGet && (rangeHdr == "" || strings.HasPrefix(rangeHdr, "bytes=0-"))
	ip := v9ClientIP(r)
	record := func(mode string) bool {
		if !countable {
			return true
		}
		if link != nil {
			if err := p.v9ConsumeSignedLink(link.ID); err != nil {
				p.v9DeliveryDenied(w, r, pr, err.Error())
				return false
			}
		}
		if err := p.v9RecordDownload(ctx, pr, item, libID, mode, ip); err != nil {
			writeDomainError(w, err)
			return false
		}
		return true
	}
	if item.Offloaded && !item.Encrypted && item.StorageKey != "" && r.Method == http.MethodGet && q.Get("stream") != "1" {
		if signed, sErr := p.PresignStorageGet(ctx, item.TenantID, item.StorageProfileID, item.StorageKey, v9PresignRedirectT); sErr == nil && signed != "" {
			if !record("presigned_redirect") {
				return
			}
			w.Header().Set("Cache-Control", "private, no-store")
			http.Redirect(w, r, signed, http.StatusFound)
			return
		}
	}
	_, data, err := p.ReadMediaBytes(ctx, item.TenantID, item.ID)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	if !record("stream") {
		return
	}
	h := w.Header()
	ct := item.MIMEType
	if ct == "" {
		ct = "application/octet-stream"
	}
	h.Set("Content-Type", ct)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	disp := "attachment"
	if strings.HasPrefix(ct, "image/") && ct != "image/svg+xml" {
		disp = "inline"
	}
	h.Set("Content-Disposition", fmt.Sprintf("%s; filename=%q; filename*=UTF-8''%s", disp, v9ASCII(item.Filename), url.PathEscape(item.Filename)))
	if item.SHA256 != "" {
		h.Set("ETag", `"`+item.SHA256+`"`)
	}
	if link == nil && item.Visibility == "public" && libID == "" {
		h.Set("Cache-Control", "public, max-age=300")
	} else {
		h.Set("Cache-Control", "private, no-store")
	}
	modTime := item.CreatedAt
	if m, ok := p.v9Meta(item.ID); ok && !m.UpdatedAt.IsZero() && m.Version > 1 {
		modTime = m.UpdatedAt
	}
	http.ServeContent(w, r, item.Filename, modTime, bytes.NewReader(data))
}

func (p *Panel) serveV9Unlock(w http.ResponseWriter, r *http.Request, pr *Principal, slug string) {
	if err := validateAdminFetchMetadata(r); err != nil {
		writeJSONError(w, http.StatusForbidden, "CROSS_SITE_FORBIDDEN", err.Error(), nil)
		return
	}
	lib, err := p.GetDocumentLibrary(effectiveTenantID(pr, true), slug)
	if err != nil || lib.Visibility != "password" {
		http.NotFound(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		writeJSONError(w, http.StatusBadRequest, "INVALID_FORM", err.Error(), nil)
		return
	}
	if !p.formLimiter.allow("dl-unlock:"+lib.ID+":"+v9ClientIP(r), 10, time.Now()) {
		w.Header().Set("Retry-After", "60")
		p.serveV9LibraryPage(w, r, pr, slug, http.StatusTooManyRequests, "Too many attempts. Please wait a minute and try again.")
		return
	}
	if !VerifyAdminPassword(lib.PasswordHash, r.FormValue("password")) {
		p.serveV9LibraryPage(w, r, pr, slug, http.StatusForbidden, "Incorrect password.")
		return
	}
	exp := time.Now().Add(v9UnlockCookieTTL).Unix()
	http.SetCookie(w, &http.Cookie{
		Name: p.v9UnlockCookieName(lib), Value: p.v9UnlockValue(lib, exp), Path: p.prefix + "/dl",
		Expires: time.Unix(exp, 0), MaxAge: int(v9UnlockCookieTTL / time.Second), HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode,
	})
	http.Redirect(w, r, p.prefix+"/dl/"+url.PathEscape(lib.Slug), http.StatusSeeOther)
}

func v9ZipEntryName(filename string, used map[string]int) string {
	name := filepath.Base(strings.ReplaceAll(strings.TrimSpace(filename), "\\", "/"))
	var b strings.Builder
	for _, r := range name {
		if r < 0x20 || r == 0x7f || r == '/' || r == '\\' || r == ':' {
			b.WriteByte('_')
			continue
		}
		b.WriteRune(r)
	}
	name = strings.TrimLeft(b.String(), ". ")
	if name == "" {
		name = "file.bin"
	}
	if len(name) > 180 {
		name = name[len(name)-180:]
	}
	key := strings.ToLower(name)
	if n := used[key]; n > 0 {
		ext := filepath.Ext(name)
		stem := strings.TrimSuffix(name, ext)
		for {
			n++
			cand := fmt.Sprintf("%s (%d)%s", stem, n, ext)
			if used[strings.ToLower(cand)] == 0 {
				used[key] = n
				used[strings.ToLower(cand)] = 1
				return cand
			}
		}
	}
	used[key] = 1
	return name
}

func (p *Panel) serveV9Zip(w http.ResponseWriter, r *http.Request, pr *Principal, slug string) {
	ctx := r.Context()
	if err := validateAdminFetchMetadata(r); err != nil {
		writeJSONError(w, http.StatusForbidden, "CROSS_SITE_FORBIDDEN", err.Error(), nil)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
	if err := r.ParseForm(); err != nil {
		writeJSONError(w, http.StatusBadRequest, "INVALID_FORM", err.Error(), nil)
		return
	}
	if !p.cfg.DisableCSRF && !p.csrf.Verify(pr, r.FormValue("_csrf")) {
		writeJSONError(w, http.StatusForbidden, "INVALID_CSRF", ErrInvalidCSRF.Error(), nil)
		return
	}
	lib, err := p.GetDocumentLibrary(effectiveTenantID(pr, true), slug)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	staff := p.v9IsStaff(pr, lib.TenantID)
	if ok, _ := p.v9LibraryGate(r, pr, lib); !ok || (!lib.AllowBulkZip && !staff) || (lib.Visibility == "signed_only" && !staff) {
		p.v9DeliveryDenied(w, r, pr, "Bulk ZIP download is not available for this library.")
		return
	}
	res, err := p.QueryDocumentLibraryItems(ctx, lib.TenantID, lib.ID, DocumentLibraryQuery{})
	if err != nil {
		writeDomainError(w, err)
		return
	}
	want := map[string]bool{}
	for _, id := range r.Form["media_ids"] {
		if id = strings.TrimSpace(id); id != "" {
			want[id] = true
		}
	}
	var selected []MediaItem
	var total int64
	for _, it := range res.Items {
		if len(want) > 0 && !want[it.Media.ID] {
			continue
		}
		if it.Media.Visibility == "private" && !staff {
			continue
		}
		if it.Media.Visibility == "authenticated" && pr == nil {
			continue
		}
		selected = append(selected, it.Media)
		total += it.Media.SizeBytes
	}
	if len(selected) == 0 {
		writeJSONError(w, http.StatusUnprocessableEntity, "NOTHING_SELECTED", "no downloadable files selected", nil)
		return
	}
	if len(selected) > v9MaxZipEntries || total > v9MaxZipBytes {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "ZIP_TOO_LARGE",
			fmt.Sprintf("bulk ZIP is limited to %d files and %s (requested %d files, %s)", v9MaxZipEntries, FormatStorageBytes(v9MaxZipBytes), len(selected), FormatStorageBytes(total)), nil)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/zip")
	h.Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.zip"`, v9SafeSegment(lib.Slug)))
	h.Set("Cache-Control", "private, no-store")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	zw := zip.NewWriter(w)
	used := map[string]int{}
	var failures []string
	ip := v9ClientIP(r)
	for _, it := range selected {
		if ctx.Err() != nil {
			break
		}
		_, data, rErr := p.ReadMediaBytes(ctx, it.TenantID, it.ID)
		if rErr != nil {
			failures = append(failures, it.Filename+": "+rErr.Error())
			continue
		}
		method := zip.Deflate
		switch MediaMIMEGroup(it.MIMEType) {
		case "image", "video", "audio", "archive":
			method = zip.Store
		}
		if it.MIMEType == "application/pdf" {
			method = zip.Store
		}
		fh := &zip.FileHeader{Name: v9ZipEntryName(it.Filename, used), Method: method, Modified: it.CreatedAt.UTC()}
		fh.SetMode(0o644)
		ew, cErr := zw.CreateHeader(fh)
		if cErr != nil {
			break
		}
		if _, wErr := ew.Write(data); wErr != nil {
			break
		}
		_ = p.v9RecordDownload(ctx, pr, it, lib.ID, "zip", ip)
	}
	if len(failures) > 0 {
		if ew, cErr := zw.Create("_DOWNLOAD_ERRORS.txt"); cErr == nil {
			_, _ = io.WriteString(ew, strings.Join(failures, "\n")+"\n")
		}
	}
	_ = zw.Close()
}

// ---------------------------------------------------------------------------
// Public document library page
// ---------------------------------------------------------------------------

func (p *Panel) v9PublicHead(title string) string {
	return fmt.Sprintf(`<!DOCTYPE html><html lang="en" class="rg-doclib-html"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>%s &lsaquo; %s</title><link rel="stylesheet" href="%s/assets/admin.css"></head><body class="rg-doclib-public wp-core-ui" data-admin-prefix="%s">`,
		html.EscapeString(title), html.EscapeString(p.cfg.BrandTitle), html.EscapeString(p.prefix), html.EscapeString(p.prefix))
}

func (p *Panel) v9PublicFoot() string {
	return fmt.Sprintf(`<script type="module" src="%s/assets/admin.js"></script></body></html>`, html.EscapeString(p.prefix))
}

func v9SortLink(base, q, col, curSort string, curDesc bool) (string, string) {
	dir := "asc"
	aria := "none"
	if curSort == col {
		if curDesc {
			aria = "descending"
		} else {
			aria = "ascending"
			dir = "desc"
		}
	}
	return v9WithQuery(base, "q", q, "sort", col, "dir", dir), aria
}

func (p *Panel) serveV9LibraryPage(w http.ResponseWriter, r *http.Request, pr *Principal, slug string, status int, errMsg string) {
	lib, err := p.GetDocumentLibrary(effectiveTenantID(pr, true), slug)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	ok, reason := p.v9LibraryGate(r, pr, lib)
	base := p.prefix + "/dl/" + url.PathEscape(lib.Slug)
	var b strings.Builder
	b.WriteString(p.v9PublicHead(lib.Title))
	fmt.Fprintf(&b, `<main id="rg-main-content" class="rg-doclib-page wrap" data-doclib-slug="%s">`, html.EscapeString(lib.Slug))
	fmt.Fprintf(&b, `<header class="rg-doclib-header"><h1>%s</h1>`, html.EscapeString(lib.Title))
	if lib.Description != "" {
		fmt.Fprintf(&b, `<p class="description">%s</p>`, html.EscapeString(lib.Description))
	}
	b.WriteString(`</header>`)
	if errMsg != "" {
		fmt.Fprintf(&b, `<div class="notice notice-error" role="alert"><p>%s</p></div>`, html.EscapeString(errMsg))
	}
	staff := p.v9IsStaff(pr, lib.TenantID)
	if !ok {
		b.WriteString(`<div class="postbox rg-doclib-gate"><div class="inside">`)
		switch reason {
		case "password":
			fmt.Fprintf(&b, `<h2>This library is password protected</h2><form method="post" action="%s/unlock" class="rg-doclib-unlock-form"><p><label for="rg-doclib-password">Password</label> <input id="rg-doclib-password" class="regular-text" type="password" name="password" autocomplete="current-password" required> <button type="submit" class="button button-primary">Unlock</button></p></form>`, html.EscapeString(base))
		case "login":
			b.WriteString(`<h2>Members only</h2><p>Sign in to browse these documents.</p>`)
			if strings.TrimSpace(p.cfg.LoginURL) != "" {
				fmt.Fprintf(&b, `<p><a class="button button-primary" href="%s">Log in</a></p>`, html.EscapeString(p.cfg.LoginURL))
			}
		case "roles":
			b.WriteString(`<h2>Restricted library</h2><p>Your account role does not have access to this library.</p>`)
		default:
			b.WriteString(`<h2>Signed links only</h2><p>Files in this library are shared through expiring signed links. Ask the publisher for a link.</p>`)
		}
		b.WriteString(`</div></div></main>`)
		b.WriteString(p.v9PublicFoot())
		if status == http.StatusOK {
			status = http.StatusUnauthorized
			if pr != nil {
				status = http.StatusForbidden
			}
		}
		writeHTML(w, status, b.String())
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	sortBy := r.URL.Query().Get("sort")
	switch sortBy {
	case "title", "size_bytes", "created_at", "download_count":
	default:
		sortBy = lib.SortBy
	}
	desc := strings.EqualFold(r.URL.Query().Get("dir"), "desc")
	res, err := p.QueryDocumentLibraryItems(r.Context(), lib.TenantID, lib.ID, DocumentLibraryQuery{Search: q, SortBy: sortBy, Desc: desc})
	if err != nil {
		writeDomainError(w, err)
		return
	}
	items := res.Items[:0:0]
	for _, it := range res.Items {
		if it.Media.Visibility == "private" && !staff {
			continue
		}
		items = append(items, it)
	}
	canZip := (lib.AllowBulkZip || staff) && lib.Visibility != "signed_only"
	b.WriteString(`<div class="rg-doclib-toolbar">`)
	fmt.Fprintf(&b, `<form method="get" action="%s" role="search" class="rg-doclib-search-form"><label class="screen-reader-text" for="rg-doclib-search">Search documents</label><input type="search" id="rg-doclib-search" name="q" value="%s" placeholder="Search documents" data-doclib-search>`, html.EscapeString(base), html.EscapeString(q))
	b.WriteString(`<label class="screen-reader-text" for="rg-doclib-sort">Sort by</label><select id="rg-doclib-sort" name="sort">`)
	for _, opt := range [][2]string{{"title", "Title"}, {"created_at", "Date"}, {"size_bytes", "Size"}, {"download_count", "Downloads"}} {
		sel := ""
		if opt[0] == sortBy {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, opt[0], sel, opt[1])
	}
	b.WriteString(`</select><label class="screen-reader-text" for="rg-doclib-dir">Direction</label><select id="rg-doclib-dir" name="dir">`)
	for _, opt := range [][2]string{{"asc", "Ascending"}, {"desc", "Descending"}} {
		sel := ""
		if (opt[0] == "desc") == desc {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, opt[0], sel, opt[1])
	}
	b.WriteString(`</select><button type="submit" class="button">Filter</button></form>`)
	if canZip {
		fmt.Fprintf(&b, `<div class="rg-doclib-zip-actions"><span class="rg-doclib-selected" data-doclib-selected-count aria-live="polite">0 selected</span> <button type="submit" form="rg-doclib-zip-form" class="button button-primary" data-doclib-zip-btn>Download selected (.zip)</button></div>`)
	}
	b.WriteString(`</div>`)
	if canZip {
		fmt.Fprintf(&b, `<form id="rg-doclib-zip-form" method="post" action="%s/zip" data-doclib-zip-form><input type="hidden" name="_csrf" value="%s"></form>`,
			html.EscapeString(base), html.EscapeString(p.csrf.Issue(pr)))
	}
	fmt.Fprintf(&b, `<p class="rg-doclib-count">%d document(s)</p>`, len(items))
	if lib.Layout == "cards" {
		b.WriteString(`<ul class="rg-doclib-cards">`)
		for _, it := range items {
			m := it.Media
			title := m.Title
			if title == "" {
				title = m.Filename
			}
			fmt.Fprintf(&b, `<li class="rg-doclib-card" data-doclib-row data-title="%s" data-size-bytes="%d" data-created-at="%d" data-download-count="%d">`,
				html.EscapeString(strings.ToLower(title)), m.SizeBytes, m.CreatedAt.Unix(), m.DownloadCount)
			if canZip {
				fmt.Fprintf(&b, `<label class="rg-doclib-card-check"><input type="checkbox" name="media_ids" value="%s" form="rg-doclib-zip-form" data-doclib-item-check aria-label="Select %s"></label>`,
					html.EscapeString(m.ID), html.EscapeString(title))
			}
			fmt.Fprintf(&b, `<h2 class="rg-doclib-card-title"><a href="%s">%s</a></h2>`, html.EscapeString(it.DownloadURL), html.EscapeString(title))
			if m.Description != "" {
				fmt.Fprintf(&b, `<p class="description">%s</p>`, html.EscapeString(truncateRunes(m.Description, 220)))
			}
			fmt.Fprintf(&b, `<p class="rg-doclib-card-meta">%s &middot; %s`, html.EscapeString(strings.ToUpper(MediaMIMEGroup(m.MIMEType))), html.EscapeString(FormatStorageBytes(m.SizeBytes)))
			if lib.ShowVersionBadge {
				fmt.Fprintf(&b, ` &middot; <span class="rg-version-badge">v%d</span>`, m.Version)
			}
			if lib.ShowDownloadCount {
				fmt.Fprintf(&b, ` &middot; %d downloads`, m.DownloadCount)
			}
			fmt.Fprintf(&b, `</p><p><a class="button" href="%s">Download</a></p></li>`, html.EscapeString(it.DownloadURL))
		}
		b.WriteString(`</ul>`)
	} else {
		b.WriteString(`<table class="wp-list-table widefat fixed striped rg-doclib-table"><thead><tr>`)
		if canZip {
			b.WriteString(`<td class="manage-column column-cb check-column"><input type="checkbox" data-doclib-select-all aria-label="Select all documents"></td>`)
		}
		for _, col := range [][2]string{{"title", "Document"}, {"size_bytes", "Size"}, {"created_at", "Updated"}} {
			href, aria := v9SortLink(base, q, col[0], sortBy, desc)
			cls := "sortable"
			if aria != "none" {
				cls = "sorted " + map[bool]string{true: "desc", false: "asc"}[desc]
			}
			fmt.Fprintf(&b, `<th scope="col" class="manage-column column-%s %s" aria-sort="%s" data-doclib-sort="%s"><a href="%s"><span>%s</span></a></th>`,
				col[0], cls, aria, col[0], html.EscapeString(href), col[1])
		}
		b.WriteString(`<th scope="col" class="manage-column column-type">Type</th>`)
		if lib.ShowVersionBadge {
			b.WriteString(`<th scope="col" class="manage-column column-version">Version</th>`)
		}
		if lib.ShowDownloadCount {
			href, aria := v9SortLink(base, q, "download_count", sortBy, desc)
			fmt.Fprintf(&b, `<th scope="col" class="manage-column column-downloads num" aria-sort="%s" data-doclib-sort="download_count"><a href="%s"><span>Downloads</span></a></th>`, aria, html.EscapeString(href))
		}
		b.WriteString(`<th scope="col" class="manage-column column-download"><span class="screen-reader-text">Download</span></th></tr></thead><tbody>`)
		if len(items) == 0 {
			b.WriteString(`<tr class="no-items"><td class="colspanchange" colspan="8">No documents found.</td></tr>`)
		}
		for _, it := range items {
			m := it.Media
			title := m.Title
			if title == "" {
				title = m.Filename
			}
			fmt.Fprintf(&b, `<tr data-doclib-row data-title="%s" data-size-bytes="%d" data-created-at="%d" data-download-count="%d">`,
				html.EscapeString(strings.ToLower(title)), m.SizeBytes, m.CreatedAt.Unix(), m.DownloadCount)
			if canZip {
				fmt.Fprintf(&b, `<th scope="row" class="check-column"><input type="checkbox" name="media_ids" value="%s" form="rg-doclib-zip-form" data-doclib-item-check aria-label="Select %s"></th>`,
					html.EscapeString(m.ID), html.EscapeString(title))
			}
			fmt.Fprintf(&b, `<td class="column-title column-primary"><strong><a class="row-title" href="%s">%s</a></strong>`, html.EscapeString(it.DownloadURL), html.EscapeString(title))
			if m.Description != "" {
				fmt.Fprintf(&b, `<p class="description">%s</p>`, html.EscapeString(truncateRunes(m.Description, 160)))
			}
			b.WriteString(`</td>`)
			fmt.Fprintf(&b, `<td class="column-size_bytes" data-colname="Size">%s</td>`, html.EscapeString(FormatStorageBytes(m.SizeBytes)))
			fmt.Fprintf(&b, `<td class="column-created_at" data-colname="Updated"><time datetime="%s">%s</time></td>`, m.CreatedAt.UTC().Format(time.RFC3339), m.CreatedAt.UTC().Format("2006/01/02"))
			fmt.Fprintf(&b, `<td class="column-type" data-colname="Type"><code>%s</code></td>`, html.EscapeString(m.MIMEType))
			if lib.ShowVersionBadge {
				fmt.Fprintf(&b, `<td class="column-version" data-colname="Version"><span class="rg-version-badge">v%d</span></td>`, m.Version)
			}
			if lib.ShowDownloadCount {
				fmt.Fprintf(&b, `<td class="column-downloads num" data-colname="Downloads">%d</td>`, m.DownloadCount)
			}
			fmt.Fprintf(&b, `<td class="column-download"><a class="button button-small" href="%s">Download</a></td></tr>`, html.EscapeString(it.DownloadURL))
		}
		b.WriteString(`</tbody></table>`)
	}
	b.WriteString(`</main>`)
	b.WriteString(p.v9PublicFoot())
	if lib.Visibility == "public" {
		w.Header().Set("Cache-Control", "no-cache")
	}
	writeHTML(w, status, b.String())
}

// renderDocumentLibraryBlockHTML renders the built-in "document_library" block (sanitized by SanitizeCustomBlockHTML).
func (p *Panel) renderDocumentLibraryBlockHTML(ctx context.Context, slug string) string {
	lib, err := p.GetDocumentLibrary("", slug)
	if err != nil {
		return `<aside class="rg-doclib-block rg-doclib-block-missing" role="note"><p>Document library not found.</p></aside>`
	}
	href := p.prefix + "/dl/" + url.PathEscape(lib.Slug)
	var b strings.Builder
	fmt.Fprintf(&b, `<section class="rg-doclib-block" aria-label="%s"><header><h3>%s</h3>`, html.EscapeString(lib.Title), html.EscapeString(lib.Title))
	if lib.Description != "" {
		fmt.Fprintf(&b, `<p>%s</p>`, html.EscapeString(lib.Description))
	}
	b.WriteString(`</header>`)
	if lib.Visibility == "public" {
		if res, qErr := p.QueryDocumentLibraryItems(ctx, lib.TenantID, lib.ID, DocumentLibraryQuery{}); qErr == nil && len(res.Items) > 0 {
			b.WriteString(`<ul class="rg-doclib-block-list">`)
			for i, it := range res.Items {
				if i >= 25 || it.Media.Visibility != "public" {
					continue
				}
				title := it.Media.Title
				if title == "" {
					title = it.Media.Filename
				}
				fmt.Fprintf(&b, `<li><a href="%s">%s</a> <span class="rg-doclib-block-meta">%s &middot; %s</span></li>`,
					html.EscapeString(it.DownloadURL), html.EscapeString(title), html.EscapeString(strings.ToUpper(MediaMIMEGroup(it.Media.MIMEType))), html.EscapeString(FormatStorageBytes(it.Media.SizeBytes)))
			}
			b.WriteString(`</ul>`)
		}
	} else {
		b.WriteString(`<p class="rg-doclib-block-note">This library is access controlled.</p>`)
	}
	fmt.Fprintf(&b, `<p><a class="rg-doclib-block-link" href="%s">Open document library</a></p></section>`, html.EscapeString(href))
	return b.String()
}

// ---------------------------------------------------------------------------
// Admin HTML routes
// ---------------------------------------------------------------------------

func (p *Panel) serveV9HTMLRoutes(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken, flash, flashErr string) bool {
	if len(segs) == 0 || p.cfg.DisableCMS {
		return false
	}
	switch segs[0] {
	case "settings-storage":
		p.serveV9StorageHTML(w, r, pr, segs[1:], csrfToken, flash, flashErr)
		return true
	case "media-folders":
		p.serveV9FoldersHTML(w, r, pr, segs[1:], csrfToken, flash, flashErr)
		return true
	case "document-libraries":
		p.serveV9LibrariesHTML(w, r, pr, segs[1:], csrfToken, flash, flashErr)
		return true
	}
	return false
}

func v9ProfileFromForm(r *http.Request) StorageProfile {
	f := func(k string) string { return strings.TrimSpace(r.FormValue(k)) }
	mib := func(k string) int64 {
		v, err := strconv.ParseFloat(f(k), 64)
		if err != nil || v <= 0 {
			return 0
		}
		return int64(v * 1024 * 1024)
	}
	files, _ := strconv.Atoi(f("max_files_quota"))
	return StorageProfile{
		ID: f("id"), Name: f("name"), Driver: StorageDriverKind(f("driver")), Topology: StorageTopologyMode(f("topology")),
		Endpoint: f("endpoint"), Region: f("region"), Bucket: f("bucket"), AccessKey: f("access_key"), SecretKey: f("secret_key"),
		UseVirtualHost: v9Bool(f("use_virtual_host")), PathPrefix: f("path_prefix"), CDNBaseURL: f("cdn_base_url"), CacheControl: f("cache_control"),
		ReplicaProfileID: f("replica_profile_id"), Encrypted: v9Bool(f("encrypted")), EncryptionKeyHex: f("encryption_key_hex"), KeyID: f("key_id"),
		MaxBytesQuota: mib("max_bytes_quota_mib"), MaxFilesQuota: files, RemoveLocalOnOffload: v9Bool(f("remove_local_on_offload")),
		HotCacheMaxBytes: mib("hot_cache_mib"), IsDefault: v9Bool(f("is_default")),
	}
}

func (p *Panel) serveV9StorageHTML(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken, flash, flashErr string) {
	ctx := r.Context()
	if err := p.checkCapability(ctx, pr, "storage.view", "storage", "manage_options"); err != nil {
		writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
		return
	}
	base := p.prefix + "/settings-storage"
	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		switch {
		case len(segs) == 1 && segs[0] == "profiles":
			saved, err := p.SaveStorageProfile(ctx, pr, v9ProfileFromForm(r))
			if err != nil {
				p.v9Redirect(w, r, base+"?tab=profiles&edit="+url.QueryEscape(r.FormValue("id")), "", err.Error())
				return
			}
			p.v9Redirect(w, r, base+"?tab=profiles#profile-"+saved.ID, "Saved storage profile "+saved.Name+".", "")
			return
		case len(segs) == 3 && segs[0] == "profiles" && segs[2] == "delete":
			if err := p.DeleteStorageProfile(ctx, pr, segs[1]); err != nil {
				p.v9Redirect(w, r, base+"?tab=profiles", "", err.Error())
				return
			}
			p.v9Redirect(w, r, base+"?tab=profiles", "Deleted storage profile.", "")
			return
		case len(segs) == 1 && segs[0] == "rules":
			prio, _ := strconv.Atoi(r.FormValue("priority"))
			minMiB, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("min_size_mib")), 64)
			rule := StorageRoutingRule{ID: r.FormValue("id"), Name: r.FormValue("name"), Priority: prio, MIMEGroup: r.FormValue("mime_group"),
				MinSizeBytes: int64(math64(minMiB) * 1024 * 1024), Visibility: r.FormValue("visibility"), ContentType: r.FormValue("content_type"),
				FolderID: r.FormValue("folder_id"), TargetProfileID: r.FormValue("target_profile_id"), ForceEncrypted: v9Bool(r.FormValue("force_encrypted"))}
			if _, err := p.SaveStorageRoutingRule(ctx, pr, rule); err != nil {
				p.v9Redirect(w, r, base+"?tab=routing", "", err.Error())
				return
			}
			p.v9Redirect(w, r, base+"?tab=routing", "Saved routing rule.", "")
			return
		case len(segs) == 3 && segs[0] == "rules" && segs[2] == "delete":
			if err := p.DeleteStorageRoutingRule(ctx, pr, segs[1]); err != nil {
				p.v9Redirect(w, r, base+"?tab=routing", "", err.Error())
				return
			}
			p.v9Redirect(w, r, base+"?tab=routing", "Deleted routing rule.", "")
			return
		}
		http.NotFound(w, r)
		return
	}
	if len(segs) != 0 || r.Method != http.MethodGet {
		http.NotFound(w, r)
		return
	}
	tid := effectiveTenantID(pr, true)
	tab := r.URL.Query().Get("tab")
	switch tab {
	case "profiles", "routing", "maintenance", "usage":
	default:
		tab = "profiles"
	}
	lctx := p.buildV5LayoutContext(r, pr, "settings:storage", "Storage & CDN", csrfToken, flash, flashErr)
	lctx.Breadcrumbs = []uiBreadcrumb{{Label: "Dashboard", URL: p.prefix}, {Label: "Settings", URL: p.prefix + "/settings?group=general"}, {Label: "Storage & CDN"}}
	lctx.HelpTabs = []uiHelpTab{{ID: "storage-help", Title: "Storage & CDN", BodyHTML: `<p class="rg-help">Storage profiles describe where media bytes live: built-in local disk, process memory, SHA-256 content-addressed (CAS) storage, any S3-compatible bucket signed with AWS Signature V4, or an application-supplied StorageBridge. Routing rules pick a profile for new uploads; maintenance jobs offload, recall, migrate, scrub, and evict caches. Use <strong>Test Connection</strong> to run a live write/read/SHA-256/delete probe.</p>`}}
	editID := r.URL.Query().Get("edit")
	var editing *StorageProfile
	if editID != "" && editID != "new" {
		if prof, err := p.GetStorageProfile(tid, editID); err == nil && prof.ID != BuiltinStorageProfileID {
			editing = &prof
		}
	}
	body := p.renderV9StorageBody(ctx, tid, tab, editID != "", editing, csrfToken)
	writeHTML(w, http.StatusOK, renderShellHTML(lctx, body))
}

func math64(v float64) float64 {
	if v < 0 || v != v {
		return 0
	}
	return v
}

func v9ProfileBadges(sp StorageProfile) string {
	var b strings.Builder
	switch sp.Driver {
	case StorageDriverS3:
		b.WriteString(`<span class="rg-storage-badge is-s3">S3 · SigV4</span>`)
	case StorageDriverCAS:
		b.WriteString(`<span class="rg-storage-badge is-cas">CAS · SHA-256</span>`)
	case StorageDriverMemory:
		b.WriteString(`<span class="rg-storage-badge is-local">Memory</span>`)
	case StorageDriverWebDAV:
		b.WriteString(`<span class="rg-storage-badge is-webdav">WebDAV bridge</span>`)
	case StorageDriverBridge:
		b.WriteString(`<span class="rg-storage-badge is-webdav">Bridge</span>`)
	default:
		b.WriteString(`<span class="rg-storage-badge is-local">Local disk</span>`)
	}
	switch sp.Topology {
	case StorageTopologyTieredOffload:
		b.WriteString(` <span class="rg-storage-badge is-tiered">Tiered · hot cache</span>`)
	case StorageTopologyDualWrite:
		b.WriteString(` <span class="rg-storage-badge is-tiered">Dual-write</span>`)
	case StorageTopologyReplicatedFailover:
		b.WriteString(` <span class="rg-storage-badge is-tiered">Replicated failover</span>`)
	}
	if sp.Encrypted {
		b.WriteString(` <span class="rg-storage-badge is-encrypted">AES-256-GCM</span>`)
	}
	if sp.CDNBaseURL != "" {
		b.WriteString(` <span class="rg-storage-badge is-s3">CDN</span>`)
	}
	if sp.IsDefault {
		b.WriteString(` <span class="rg-storage-badge is-local">Default</span>`)
	}
	return b.String()
}

func v9MediaBadges(m MediaItem) string {
	var b strings.Builder
	if m.Offloaded {
		b.WriteString(`<span class="rg-storage-badge is-s3">Offloaded</span>`)
	} else {
		b.WriteString(`<span class="rg-storage-badge is-local">Local</span>`)
	}
	if m.Encrypted {
		b.WriteString(` <span class="rg-storage-badge is-encrypted">Encrypted</span>`)
	}
	if m.Deduplicated {
		b.WriteString(` <span class="rg-storage-badge is-cas">Deduplicated</span>`)
	}
	if m.Visibility == "private" || m.Visibility == "authenticated" {
		fmt.Fprintf(&b, ` <span class="rg-storage-badge is-private">%s</span>`, html.EscapeString(m.Visibility))
	}
	if m.Version > 1 {
		fmt.Fprintf(&b, ` <span class="rg-version-badge">v%d</span>`, m.Version)
	}
	return b.String()
}

func v9QuotaProgress(label string, used, quota int64, unit func(int64) string) string {
	if quota <= 0 {
		return fmt.Sprintf(`<span class="rg-quota-unlimited">%s used &middot; no quota</span>`, html.EscapeString(unit(used)))
	}
	cls := "rg-quota-progress"
	pct := float64(used) / float64(quota) * 100
	if pct >= 95 {
		cls += " is-danger"
	} else if pct >= 80 {
		cls += " is-warning"
	}
	shown := min(used, quota)
	return fmt.Sprintf(`<progress class="%s" value="%d" max="%d" aria-label="%s">%.0f%%</progress> <span class="rg-quota-label">%s of %s (%.1f%%)</span>`,
		cls, shown, quota, html.EscapeString(label), pct, html.EscapeString(unit(used)), html.EscapeString(unit(quota)), pct)
}

func v9Count(n int64) string { return strconv.FormatInt(n, 10) + " files" }

func (p *Panel) v9StorageTabs(active string) string {
	var b strings.Builder
	b.WriteString(`<nav class="nav-tab-wrapper wp-clearfix" aria-label="Storage settings sections">`)
	for _, t := range [][2]string{{"profiles", "Profiles & CDN"}, {"routing", "Routing Rules"}, {"maintenance", "Maintenance Jobs"}, {"usage", "Usage & Quotas"}} {
		cls, aria := "nav-tab", ""
		if t[0] == active {
			cls, aria = "nav-tab nav-tab-active", ` aria-current="page"`
		}
		fmt.Fprintf(&b, `<a href="%s/settings-storage?tab=%s" class="%s"%s>%s</a>`, html.EscapeString(p.prefix), t[0], cls, aria, t[1])
	}
	b.WriteString(`</nav>`)
	return b.String()
}

func (p *Panel) v9ProfileSelect(name, id, current string, profiles []StorageProfile, includeBuiltin bool, emptyLabel string) string {
	var b strings.Builder
	fmt.Fprintf(&b, `<select name="%s" id="%s">`, html.EscapeString(name), html.EscapeString(id))
	if emptyLabel != "" {
		fmt.Fprintf(&b, `<option value="">%s</option>`, html.EscapeString(emptyLabel))
	}
	if includeBuiltin {
		sel := ""
		if current == BuiltinStorageProfileID {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>Built-in Local Storage</option>`, BuiltinStorageProfileID, sel)
	}
	for _, sp := range profiles {
		sel := ""
		if sp.ID == current {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s (%s)</option>`, html.EscapeString(sp.ID), sel, html.EscapeString(sp.Name), html.EscapeString(string(sp.Driver)))
	}
	b.WriteString(`</select>`)
	return b.String()
}

func (p *Panel) v9FolderSelect(name, id, current string, folders []MediaFolder, emptyLabel string, staticOnly bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, `<select name="%s" id="%s"><option value="">%s</option>`, html.EscapeString(name), html.EscapeString(id), html.EscapeString(emptyLabel))
	fm := map[string]MediaFolder{}
	for _, f := range folders {
		fm[f.ID] = f
	}
	for _, f := range folders {
		if staticOnly && f.SmartFilter != "" {
			continue
		}
		depth := 0
		for cur := f.ParentID; cur != "" && depth < 12; cur = fm[cur].ParentID {
			depth++
		}
		sel := ""
		if f.ID == current {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s%s</option>`, html.EscapeString(f.ID), sel, strings.Repeat("&mdash; ", depth), html.EscapeString(f.Name))
	}
	b.WriteString(`</select>`)
	return b.String()
}

func (p *Panel) renderV9StorageBody(ctx context.Context, tid, tab string, showForm bool, editing *StorageProfile, csrfToken string) string {
	profiles := p.ListStorageProfiles(tid)
	usage := p.GetStorageUsageSummary(ctx, tid)
	usageByID := map[string]StorageProfileUsage{}
	for _, u := range usage.Profiles {
		usageByID[u.ProfileID] = u
	}
	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Storage &amp; CDN</h1>`)
	fmt.Fprintf(&b, `<a class="page-title-action" href="%s/settings-storage?tab=profiles&amp;edit=new#rg-storage-profile-form">Add New Profile</a>`, html.EscapeString(p.prefix))
	b.WriteString(`<hr class="wp-header-end">`)
	b.WriteString(`<p class="description">Offload media to S3-compatible object storage, encrypt at rest with AES-256-GCM envelopes, deduplicate with SHA-256 content addressing, and route uploads by type, size, visibility, or folder &mdash; implemented natively with the Go standard library.</p>`)
	b.WriteString(p.v9StorageTabs(tab))
	fmt.Fprintf(&b, `<div class="rg-storage-layout" data-storage-tab="%s">`, tab)
	switch tab {
	case "profiles":
		b.WriteString(`<h2 class="screen-reader-text">Storage profiles</h2><div class="rg-storage-grid">`)
		all := append([]StorageProfile{p.v9BuiltinProfile()}, profiles...)
		for _, sp := range all {
			u := usageByID[sp.ID]
			fmt.Fprintf(&b, `<div class="postbox rg-storage-card" id="profile-%s" data-storage-profile="%s">`, html.EscapeString(sp.ID), html.EscapeString(sp.ID))
			b.WriteString(renderPostboxHeader(sp.Name))
			b.WriteString(`<div class="inside">`)
			fmt.Fprintf(&b, `<p class="rg-storage-badges">%s</p>`, v9ProfileBadges(sp))
			b.WriteString(`<table class="form-table rg-storage-facts" role="presentation"><tbody>`)
			if sp.Driver == StorageDriverS3 {
				style := "path-style"
				if sp.UseVirtualHost {
					style = "virtual-hosted style"
				}
				ep := sp.Endpoint
				if ep == "" {
					ep = "AWS S3 (" + v9S3Region(sp) + ")"
				}
				fmt.Fprintf(&b, `<tr><th scope="row">Endpoint</th><td><code>%s</code> <span class="description">%s &middot; %s</span></td></tr>`, html.EscapeString(ep), html.EscapeString(v9S3Region(sp)), style)
				fmt.Fprintf(&b, `<tr><th scope="row">Bucket</th><td><code>%s</code>`, html.EscapeString(sp.Bucket))
				if sp.PathPrefix != "" {
					fmt.Fprintf(&b, ` / <code>%s</code>`, html.EscapeString(sp.PathPrefix))
				}
				b.WriteString(`</td></tr>`)
			} else if sp.ID == BuiltinStorageProfileID {
				b.WriteString(`<tr><th scope="row">Location</th><td>Panel data directory (or process memory when no DataDir is configured)</td></tr>`)
			}
			if sp.CDNBaseURL != "" {
				fmt.Fprintf(&b, `<tr><th scope="row">CDN</th><td><code>%s</code></td></tr>`, html.EscapeString(sp.CDNBaseURL))
			}
			topo := string(sp.Topology)
			if sp.ReplicaProfileID != "" {
				if rep, ok := p.v9ProfileByID(tid, sp.ReplicaProfileID); ok {
					topo += " → " + rep.Name
				}
			}
			if sp.Topology == StorageTopologyTieredOffload {
				topo += fmt.Sprintf(" (hot cache %s, %d cached)", FormatStorageBytes(sp.HotCacheMaxBytes), u.HotCacheEntries)
			}
			fmt.Fprintf(&b, `<tr><th scope="row">Topology</th><td>%s</td></tr>`, html.EscapeString(topo))
			fmt.Fprintf(&b, `<tr><th scope="row">Usage</th><td>%s</td></tr>`, v9QuotaProgress(sp.Name+" storage quota", u.Bytes, sp.MaxBytesQuota, FormatStorageBytes))
			if sp.MaxFilesQuota > 0 {
				fmt.Fprintf(&b, `<tr><th scope="row">Objects</th><td>%s</td></tr>`, v9QuotaProgress(sp.Name+" file quota", int64(u.Objects), int64(sp.MaxFilesQuota), v9Count))
			} else {
				fmt.Fprintf(&b, `<tr><th scope="row">Objects</th><td>%d</td></tr>`, u.Objects)
			}
			status := "Never probed"
			if !sp.LastVerifiedAt.IsZero() {
				status = sp.LastVerifyStatus + " · " + sp.LastVerifiedAt.Format("2006/01/02 15:04 MST")
			}
			fmt.Fprintf(&b, `<tr><th scope="row">Last probe</th><td>%s</td></tr>`, html.EscapeString(status))
			b.WriteString(`</tbody></table>`)
			label := "Test Connection"
			if sp.Driver == StorageDriverS3 {
				label = "Test Connection (SigV4 Probe)"
			}
			b.WriteString(`<p class="rg-storage-actions">`)
			fmt.Fprintf(&b, `<button type="button" class="button button-secondary" data-storage-probe-btn data-profile-id="%s" data-probe-endpoint="%s/api/storage/profiles/%s/probe">%s</button>`,
				html.EscapeString(sp.ID), html.EscapeString(p.prefix), url.PathEscape(sp.ID), label)
			if sp.ID != BuiltinStorageProfileID {
				fmt.Fprintf(&b, ` <a class="button-link" href="%s/settings-storage?tab=profiles&amp;edit=%s#rg-storage-profile-form">Edit</a>`, html.EscapeString(p.prefix), url.QueryEscape(sp.ID))
				fmt.Fprintf(&b, ` <form method="post" action="%s/settings-storage/profiles/%s/delete" class="inline-form"><input type="hidden" name="_csrf" value="%s"><button type="submit" class="button-link button-link-delete" data-rg-confirm="Delete storage profile %s?">Delete</button></form>`,
					html.EscapeString(p.prefix), url.PathEscape(sp.ID), html.EscapeString(csrfToken), html.EscapeString(sp.Name))
			}
			b.WriteString(`</p>`)
			fmt.Fprintf(&b, `<p class="rg-storage-probe-result" data-storage-probe-result="%s" role="status" aria-live="polite"></p>`, html.EscapeString(sp.ID))
			b.WriteString(`</div></div>`)
		}
		b.WriteString(`</div>`)
		rules := p.ListStorageRoutingRules(tid)
		b.WriteString(`<div class="postbox rg-storage-rules-summary">`)
		b.WriteString(renderPostboxHeader("CDN & Routing Rules"))
		b.WriteString(`<div class="inside">`)
		b.WriteString(p.renderV9RulesTable(tid, rules, profiles, "", false))
		fmt.Fprintf(&b, `<p><a class="button" href="%s/settings-storage?tab=routing">Manage routing rules</a></p></div></div>`, html.EscapeString(p.prefix))
		if showForm || len(profiles) == 0 {
			b.WriteString(p.renderV9ProfileForm(tid, editing, profiles, csrfToken))
		}
	case "routing":
		rules := p.ListStorageRoutingRules(tid)
		b.WriteString(`<div class="postbox">`)
		b.WriteString(renderPostboxHeader("Routing Rules"))
		b.WriteString(`<div class="inside"><p class="description">Rules are evaluated by ascending priority; the first match decides where new uploads and replacements are written. Without a match the default profile (or built-in local storage) is used.</p>`)
		b.WriteString(p.renderV9RulesTable(tid, rules, profiles, csrfToken, true))
		b.WriteString(`</div></div>`)
		folders := p.ListMediaFolders(tid)
		b.WriteString(`<div class="postbox" id="rg-storage-rule-form">`)
		b.WriteString(renderPostboxHeader("Add Routing Rule"))
		fmt.Fprintf(&b, `<div class="inside"><form method="post" action="%s/settings-storage/rules"><input type="hidden" name="_csrf" value="%s"><table class="form-table" role="presentation"><tbody>`, html.EscapeString(p.prefix), html.EscapeString(csrfToken))
		b.WriteString(`<tr><th scope="row"><label for="rule-name">Name</label></th><td><input id="rule-name" class="regular-text" type="text" name="name" placeholder="Large videos to S3"></td></tr>`)
		b.WriteString(`<tr><th scope="row"><label for="rule-priority">Priority</label></th><td><input id="rule-priority" class="small-text" type="number" name="priority" value="10" min="-1000" max="1000"></td></tr>`)
		b.WriteString(`<tr><th scope="row"><label for="rule-mime">MIME group</label></th><td><select id="rule-mime" name="mime_group"><option value="">Any</option><option value="image">Images</option><option value="video">Video</option><option value="audio">Audio</option><option value="document">Documents</option><option value="archive">Archives</option></select></td></tr>`)
		b.WriteString(`<tr><th scope="row"><label for="rule-ct">Content type</label></th><td><input id="rule-ct" class="regular-text" type="text" name="content_type" placeholder="application/pdf or image/*"></td></tr>`)
		b.WriteString(`<tr><th scope="row"><label for="rule-min">Minimum size (MiB)</label></th><td><input id="rule-min" class="small-text" type="number" name="min_size_mib" min="0" step="0.1" value="0"></td></tr>`)
		b.WriteString(`<tr><th scope="row"><label for="rule-vis">Visibility</label></th><td><select id="rule-vis" name="visibility"><option value="">Any</option><option value="public">Public</option><option value="authenticated">Authenticated</option><option value="private">Private</option></select></td></tr>`)
		fmt.Fprintf(&b, `<tr><th scope="row"><label for="rule-folder">Folder (and subfolders)</label></th><td>%s</td></tr>`, p.v9FolderSelect("folder_id", "rule-folder", "", folders, "Any folder", true))
		fmt.Fprintf(&b, `<tr><th scope="row"><label for="rule-target">Target profile</label></th><td>%s</td></tr>`, p.v9ProfileSelect("target_profile_id", "rule-target", "", profiles, true, ""))
		b.WriteString(`<tr><th scope="row">Encryption</th><td><label><input type="checkbox" name="force_encrypted" value="1"> Force AES-256-GCM envelope encryption for matching objects</label></td></tr>`)
		b.WriteString(`</tbody></table><p class="submit"><button type="submit" class="button button-primary">Add Rule</button></p></form></div></div>`)
	case "maintenance":
		b.WriteString(`<div class="postbox">`)
		b.WriteString(renderPostboxHeader("Run Maintenance Job"))
		fmt.Fprintf(&b, `<div class="inside"><form method="post" action="%s/api/storage/jobs" data-storage-job-form><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="return_to" value="%s/settings-storage?tab=maintenance">`,
			html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(p.prefix))
		b.WriteString(`<table class="form-table" role="presentation"><tbody>`)
		b.WriteString(`<tr><th scope="row"><label for="job-action">Action</label></th><td><select id="job-action" name="action"><option value="offload">Offload media to remote storage</option><option value="recall_to_local">Recall offloaded media to local storage</option><option value="migrate_profile">Migrate all objects between profiles</option><option value="scrub_sha256">Scrub &amp; verify SHA-256 integrity</option><option value="evict_hot_cache">Evict tiered hot caches</option></select></td></tr>`)
		fmt.Fprintf(&b, `<tr><th scope="row"><label for="job-source">Source profile</label></th><td>%s <p class="description">Used by migrations and cache eviction.</p></td></tr>`, p.v9ProfileSelect("source_profile_id", "job-source", "", profiles, true, "—"))
		fmt.Fprintf(&b, `<tr><th scope="row"><label for="job-target">Target profile</label></th><td>%s <p class="description">Offload defaults to the first remote profile; recall defaults to local storage.</p></td></tr>`, p.v9ProfileSelect("target_profile_id", "job-target", "", profiles, true, "Automatic"))
		b.WriteString(`</tbody></table><p class="submit"><button type="submit" class="button button-primary">Run Job</button></p></form>`)
		b.WriteString(`<div class="rg-storage-job-status notice notice-info inline" data-storage-job-status role="status" aria-live="polite"><p>No job running. Progress streams live over Server-Sent Events.</p></div>`)
		b.WriteString(`</div></div>`)
		fallthrough
	case "usage":
		b.WriteString(`<div class="postbox">`)
		b.WriteString(renderPostboxHeader("Usage & Quotas"))
		b.WriteString(`<div class="inside"><table class="wp-list-table widefat fixed striped rg-storage-usage"><thead><tr><th scope="col" class="column-primary">Profile</th><th scope="col">Driver / Topology</th><th scope="col">Objects</th><th scope="col">Bytes</th><th scope="col">Hot cache</th></tr></thead><tbody>`)
		for _, u := range usage.Profiles {
			hot := "&mdash;"
			if u.HotCacheEntries > 0 || u.HotCacheHits > 0 {
				hot = fmt.Sprintf("%d entries &middot; %s &middot; %d hits / %d misses", u.HotCacheEntries, html.EscapeString(FormatStorageBytes(u.HotCacheBytes)), u.HotCacheHits, u.HotCacheMisses)
			}
			fmt.Fprintf(&b, `<tr><td class="column-primary"><strong>%s</strong></td><td>%s / %s</td><td>%d</td><td>%s</td><td>%s</td></tr>`,
				html.EscapeString(u.Name), html.EscapeString(string(u.Driver)), html.EscapeString(string(u.Topology)), u.Objects,
				v9QuotaProgress(u.Name+" quota", u.Bytes, u.MaxBytesQuota, FormatStorageBytes), hot)
		}
		b.WriteString(`</tbody></table>`)
		fmt.Fprintf(&b, `<ul class="rg-storage-usage-totals"><li><strong>%d</strong> media items</li><li><strong>%d</strong> offloaded</li><li><strong>%d</strong> encrypted</li><li><strong>%d</strong> deduplicated</li><li><strong>%d</strong> versioned</li><li><strong>%d</strong> folders</li><li><strong>%d</strong> document libraries</li></ul>`,
			usage.MediaCount, usage.OffloadedMedia, usage.EncryptedMedia, usage.DeduplicatedMedia, usage.VersionedMedia, usage.FolderCount, usage.LibraryCount)
		b.WriteString(`</div></div>`)
	}
	b.WriteString(`</div>`)
	return b.String()
}

func (p *Panel) renderV9RulesTable(tid string, rules []StorageRoutingRule, profiles []StorageProfile, csrfToken string, withActions bool) string {
	names := map[string]string{BuiltinStorageProfileID: "Built-in Local Storage"}
	for _, sp := range profiles {
		names[sp.ID] = sp.Name
	}
	folders := p.v9FolderMap(tid)
	var b strings.Builder
	b.WriteString(`<table class="wp-list-table widefat fixed striped rg-storage-rules"><thead><tr><th scope="col" class="column-primary">Rule</th><th scope="col">Priority</th><th scope="col">Matches</th><th scope="col">Target</th><th scope="col">Encryption</th></tr></thead><tbody>`)
	if len(rules) == 0 {
		b.WriteString(`<tr class="no-items"><td class="colspanchange" colspan="5">No routing rules. New uploads use the default profile.</td></tr>`)
	}
	for _, rule := range rules {
		var conds []string
		if rule.MIMEGroup != "" {
			conds = append(conds, rule.MIMEGroup)
		}
		if rule.ContentType != "" {
			conds = append(conds, rule.ContentType)
		}
		if rule.MinSizeBytes > 0 {
			conds = append(conds, "≥ "+FormatStorageBytes(rule.MinSizeBytes))
		}
		if rule.Visibility != "" {
			conds = append(conds, rule.Visibility)
		}
		if rule.FolderID != "" {
			conds = append(conds, "folder: "+folders[rule.FolderID].Name)
		}
		if len(conds) == 0 {
			conds = append(conds, "all uploads")
		}
		enc := "&mdash;"
		if rule.ForceEncrypted {
			enc = `<span class="rg-storage-badge is-encrypted">Forced</span>`
		}
		fmt.Fprintf(&b, `<tr><td class="column-primary"><strong>%s</strong>`, html.EscapeString(rule.Name))
		if withActions {
			fmt.Fprintf(&b, `<div class="row-actions"><span class="delete"><form method="post" action="%s/settings-storage/rules/%s/delete" class="inline-form"><input type="hidden" name="_csrf" value="%s"><button type="submit" class="button-link button-link-delete">Delete</button></form></span></div>`,
				html.EscapeString(p.prefix), url.PathEscape(rule.ID), html.EscapeString(csrfToken))
		}
		fmt.Fprintf(&b, `</td><td>%d</td><td>%s</td><td>%s</td><td>%s</td></tr>`, rule.Priority, html.EscapeString(strings.Join(conds, " · ")), html.EscapeString(names[rule.TargetProfileID]), enc)
	}
	b.WriteString(`</tbody></table>`)
	return b.String()
}

func (p *Panel) renderV9ProfileForm(tid string, editing *StorageProfile, profiles []StorageProfile, csrfToken string) string {
	sp := StorageProfile{Driver: StorageDriverS3, Topology: StorageTopologyLocal, Region: "us-east-1"}
	heading := "Add New Storage Profile"
	if editing != nil {
		sp = *editing
		heading = "Edit Storage Profile: " + sp.Name
	}
	var b strings.Builder
	b.WriteString(`<div class="postbox" id="rg-storage-profile-form">`)
	b.WriteString(renderPostboxHeader(heading))
	fmt.Fprintf(&b, `<div class="inside"><form method="post" action="%s/settings-storage/profiles" autocomplete="off"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="id" value="%s">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(sp.ID))
	b.WriteString(`<table class="form-table" role="presentation"><tbody>`)
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="sp-name">Name</label></th><td><input id="sp-name" class="regular-text" type="text" name="name" value="%s" required></td></tr>`, html.EscapeString(sp.Name))
	b.WriteString(`<tr><th scope="row"><label for="sp-driver">Driver</label></th><td><select id="sp-driver" name="driver">`)
	for _, d := range [][2]string{{"s3", "S3-compatible (AWS SigV4)"}, {"local", "Local disk"}, {"memory", "Memory (ephemeral)"}, {"cas", "Content-addressed (SHA-256 dedup)"}, {"webdav", "WebDAV via StorageBridge"}, {"bridge", "Custom StorageBridge"}} {
		sel := ""
		if string(sp.Driver) == d[0] {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, d[0], sel, d[1])
	}
	b.WriteString(`</select></td></tr><tr><th scope="row"><label for="sp-topology">Topology</label></th><td><select id="sp-topology" name="topology">`)
	for _, t := range [][2]string{{"local", "Single target"}, {"tiered_offload", "Tiered offload (hot cache)"}, {"dual_write", "Dual-write (replica must succeed)"}, {"replicated_failover", "Replicated failover"}} {
		sel := ""
		if string(sp.Topology) == t[0] {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, t[0], sel, t[1])
	}
	b.WriteString(`</select></td></tr>`)
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="sp-endpoint">Endpoint</label></th><td><input id="sp-endpoint" class="regular-text code" type="url" name="endpoint" value="%s" placeholder="https://s3.us-east-1.amazonaws.com"></td></tr>`, html.EscapeString(sp.Endpoint))
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="sp-region">Region</label></th><td><input id="sp-region" class="regular-text" type="text" name="region" value="%s"></td></tr>`, html.EscapeString(sp.Region))
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="sp-bucket">Bucket</label></th><td><input id="sp-bucket" class="regular-text code" type="text" name="bucket" value="%s"> <label><input type="checkbox" name="use_virtual_host" value="1"%s> Virtual-hosted style</label></td></tr>`, html.EscapeString(sp.Bucket), checkedAttr(sp.UseVirtualHost))
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="sp-ak">Access key</label></th><td><input id="sp-ak" class="regular-text code" type="text" name="access_key" value="%s" autocomplete="off"></td></tr>`, html.EscapeString(sp.AccessKey))
	secretPh := ""
	if sp.SecretKey != "" {
		secretPh = "(stored — leave blank to keep)"
	}
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="sp-sk">Secret key</label></th><td><input id="sp-sk" class="regular-text code" type="password" name="secret_key" value="" placeholder="%s" autocomplete="new-password"></td></tr>`, html.EscapeString(secretPh))
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="sp-prefix">Path prefix</label></th><td><input id="sp-prefix" class="regular-text code" type="text" name="path_prefix" value="%s" placeholder="uploads/"></td></tr>`, html.EscapeString(sp.PathPrefix))
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="sp-cdn">CDN base URL</label></th><td><input id="sp-cdn" class="regular-text code" type="url" name="cdn_base_url" value="%s" placeholder="https://cdn.example.com"><p class="description">Public, unencrypted media resolve to this URL at render time; stored content is never rewritten.</p></td></tr>`, html.EscapeString(sp.CDNBaseURL))
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="sp-cc">Cache-Control</label></th><td><input id="sp-cc" class="regular-text code" type="text" name="cache_control" value="%s" placeholder="public, max-age=31536000, immutable"></td></tr>`, html.EscapeString(sp.CacheControl))
	others := slices.DeleteFunc(slices.Clone(profiles), func(o StorageProfile) bool { return o.ID == sp.ID })
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="sp-replica">Replica profile</label></th><td>%s</td></tr>`, p.v9ProfileSelect("replica_profile_id", "sp-replica", sp.ReplicaProfileID, others, true, "None"))
	keyPh := "(auto-generated when blank)"
	if sp.EncryptionKeyHex != "" {
		keyPh = "(stored — leave blank to keep)"
	}
	fmt.Fprintf(&b, `<tr><th scope="row">Encryption</th><td><label><input type="checkbox" name="encrypted" value="1"%s> Encrypt objects at rest (AES-256-GCM envelope, HKDF-SHA256 key wrapping)</label><p><label for="sp-key">Master key (64 hex)</label> <input id="sp-key" class="regular-text code" type="password" name="encryption_key_hex" value="" placeholder="%s" autocomplete="new-password"> <label for="sp-keyid">Key ID</label> <input id="sp-keyid" class="small-text code" type="text" name="key_id" value="%s"></p></td></tr>`,
		checkedAttr(sp.Encrypted), html.EscapeString(keyPh), html.EscapeString(sp.KeyID))
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="sp-quota">Quota</label></th><td><input id="sp-quota" class="small-text" type="number" min="0" step="0.1" name="max_bytes_quota_mib" value="%s"> MiB &nbsp; <label for="sp-files">Max files</label> <input id="sp-files" class="small-text" type="number" min="0" name="max_files_quota" value="%d"><p class="description">0 = unlimited.</p></td></tr>`,
		v9MiB(sp.MaxBytesQuota), sp.MaxFilesQuota)
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="sp-hot">Hot cache</label></th><td><input id="sp-hot" class="small-text" type="number" min="0" step="1" name="hot_cache_mib" value="%s"> MiB <span class="description">(tiered offload only)</span></td></tr>`, v9MiB(sp.HotCacheMaxBytes))
	fmt.Fprintf(&b, `<tr><th scope="row">Options</th><td><label><input type="checkbox" name="remove_local_on_offload" value="1"%s> Remove local copies after offload</label><br><label><input type="checkbox" name="is_default" value="1"%s> Default profile for new uploads</label></td></tr>`,
		checkedAttr(sp.RemoveLocalOnOffload), checkedAttr(sp.IsDefault))
	b.WriteString(`</tbody></table><p class="submit"><button type="submit" class="button button-primary">Save Profile</button></p></form></div></div>`)
	return b.String()
}

func v9MiB(n int64) string {
	if n <= 0 {
		return "0"
	}
	return strconv.FormatFloat(float64(n)/1024/1024, 'f', -1, 64)
}

func checkedAttr(b bool) string {
	if b {
		return " checked"
	}
	return ""
}

// ---------------------------------------------------------------------------
// Media → Folders & Smart Views
// ---------------------------------------------------------------------------

func (p *Panel) serveV9FoldersHTML(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken, flash, flashErr string) {
	ctx := r.Context()
	if err := p.checkCapability(ctx, pr, "media.view", "media", "upload_files"); err != nil {
		writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
		return
	}
	base := p.prefix + "/media-folders"
	tid := effectiveTenantID(pr, true)
	if r.Method == http.MethodPost {
		if r.MultipartForm == nil {
			_ = r.ParseForm()
		}
		returnTo := p.v9ReturnTo(r.FormValue("return_to"), base)
		switch {
		case len(segs) == 0:
			f := MediaFolder{ID: r.FormValue("id"), ParentID: r.FormValue("parent_id"), Name: r.FormValue("name"), Color: r.FormValue("color"),
				Description: r.FormValue("description"), SmartFilter: r.FormValue("smart_filter")}
			saved, err := p.SaveMediaFolder(ctx, pr, f)
			if err != nil {
				p.v9Redirect(w, r, returnTo, "", err.Error())
				return
			}
			p.v9Redirect(w, r, base+"?folder="+url.QueryEscape(saved.ID), "Saved folder "+saved.Name+".", "")
			return
		case len(segs) == 2 && segs[1] == "delete":
			if err := p.DeleteMediaFolder(ctx, pr, segs[0]); err != nil {
				p.v9Redirect(w, r, returnTo, "", err.Error())
				return
			}
			p.v9Redirect(w, r, base, "Deleted folder; its contents moved to the parent folder.", "")
			return
		case len(segs) == 3 && segs[0] == "item" && segs[2] == "details":
			patch := MediaExtendedPatch{}
			if v := r.FormValue("folder_id"); r.Form.Has("folder_id") {
				patch.FolderID = &v
			}
			if v := r.FormValue("visibility"); v != "" {
				patch.Visibility = &v
			}
			if r.Form.Has("focal_x") && r.Form.Has("focal_y") {
				fx, e1 := strconv.ParseFloat(r.FormValue("focal_x"), 64)
				fy, e2 := strconv.ParseFloat(r.FormValue("focal_y"), 64)
				if e1 == nil && e2 == nil {
					patch.FocalX, patch.FocalY = &fx, &fy
				}
			}
			if r.Form.Has("tags") {
				tags := []string{r.FormValue("tags")}
				patch.Tags = &tags
			}
			if _, err := p.UpdateMediaExtendedDetails(ctx, pr, segs[1], patch); err != nil {
				p.v9Redirect(w, r, returnTo, "", err.Error())
				return
			}
			p.v9Redirect(w, r, returnTo, "Saved storage, folder & focal point details.", "")
			return
		case len(segs) == 4 && segs[0] == "item" && segs[2] == "restore":
			n, _ := strconv.Atoi(segs[3])
			item, err := p.RestoreMediaVersion(ctx, pr, segs[1], n, r.FormValue("note"))
			if err != nil {
				p.v9Redirect(w, r, returnTo, "", err.Error())
				return
			}
			p.v9Redirect(w, r, returnTo, fmt.Sprintf("Restored v%d as v%d.", n, item.Version), "")
			return
		case len(segs) == 3 && segs[0] == "item" && segs[2] == "replace":
			name, data, note, err := p.v9ReadUploadedFile(w, r)
			if err == nil {
				var item MediaItem
				item, err = p.ReplaceMediaFile(ctx, pr, segs[1], name, data, note)
				if err == nil {
					p.v9Redirect(w, r, returnTo, fmt.Sprintf("Uploaded %s as version v%d.", item.Filename, item.Version), "")
					return
				}
			}
			p.v9Redirect(w, r, returnTo, "", err.Error())
			return
		}
		http.NotFound(w, r)
		return
	}
	if len(segs) != 0 || r.Method != http.MethodGet {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	folderID := strings.TrimSpace(q.Get("folder"))
	smart := strings.TrimSpace(q.Get("smart"))
	if folderID != "" && folderID != "_unfiled" {
		if f, ok := p.v9Folder(tid, folderID); !ok {
			folderID = ""
		} else if f.SmartFilter != "" {
			smart = f.SmartFilter
		}
	}
	if !v9ValidSmartFilter(smart) {
		smart = ""
	}
	mq := MediaQuery{TenantID: tid, Mode: "list", Search: q.Get("q"), Page: parsePageInt(q.Get("page"), 1), PerPage: 50, SmartFilter: smart}
	if folderID != "" {
		if f, ok := p.v9Folder(tid, folderID); !ok || f.SmartFilter == "" {
			mq.FolderID = folderID
			mq.IncludeSubfolders = q.Get("deep") == "1"
		}
	}
	res, _ := p.QueryMedia(ctx, pr, mq)
	var selected *MediaItem
	if selID := strings.TrimSpace(q.Get("item")); selID != "" {
		if m, err := p.GetMediaItem(ctx, tid, selID); err == nil {
			selected = &m
		}
	}
	editFolderID := q.Get("edit_folder")
	lctx := p.buildV5LayoutContext(r, pr, "media-folders", "Folders & Smart Views", csrfToken, flash, flashErr)
	lctx.Breadcrumbs = []uiBreadcrumb{{Label: "Dashboard", URL: p.prefix}, {Label: "Media", URL: p.prefix + "/media"}, {Label: "Folders & Smart Views"}}
	lctx.HelpTabs = []uiHelpTab{{ID: "folders-help", Title: "Virtual Folders", BodyHTML: `<p class="rg-help">Folders are metadata only &mdash; moving media never changes file URLs or embedded content. Drag rows onto a folder (or select rows and use <strong>Move to folder</strong>). Smart views are dynamic filters such as offloaded, encrypted, large, or deduplicated media.</p>`}}
	body := p.renderV9FoldersBody(r, tid, folderID, smart, res, mq, selected, editFolderID, csrfToken)
	writeHTML(w, http.StatusOK, renderShellHTML(lctx, body))
}

var v9SmartViews = [][2]string{{"offloaded", "Offloaded"}, {"encrypted", "Encrypted"}, {"large", "Large files"}, {"deduplicated", "Deduplicated"}, {"unattached", "Unattached"}}

func v9FolderSwatch(color string) string {
	if !v9ValidHexColor(color) {
		color = "#8c8f94"
	}
	return fmt.Sprintf(`<svg class="rg-folder-swatch" viewBox="0 0 16 16" width="16" height="16" aria-hidden="true" focusable="false"><path fill="%s" d="M1 3.5A1.5 1.5 0 0 1 2.5 2h3.6l1.6 1.6h5.8A1.5 1.5 0 0 1 15 5.1v7.4a1.5 1.5 0 0 1-1.5 1.5h-11A1.5 1.5 0 0 1 1 12.5z"/></svg>`, color)
}

func (p *Panel) renderV9FoldersBody(r *http.Request, tid, folderID, smart string, res MediaListResult, mq MediaQuery, selected *MediaItem, editFolderID, csrfToken string) string {
	ctx := r.Context()
	folders := p.ListMediaFolders(tid)
	fm := map[string]MediaFolder{}
	for _, f := range folders {
		fm[f.ID] = f
	}
	counts := p.v9FolderCounts(ctx, tid)
	base := p.prefix + "/media-folders"
	cur := r.URL.RequestURI()
	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Folders &amp; Smart Views</h1>`)
	fmt.Fprintf(&b, `<a class="page-title-action" href="%s/media?upload=1">Add New Media File</a><hr class="wp-header-end">`, html.EscapeString(p.prefix))
	b.WriteString(`<ul class="subsubsub">`)
	views := [][3]string{{"", "All", strconv.Itoa(counts["_all"])}, {"folder=_unfiled", "Unfiled", strconv.Itoa(counts["_unfiled"])}}
	for i, v := range views {
		cls := ""
		if (v[0] == "" && folderID == "" && smart == "") || (v[0] == "folder=_unfiled" && folderID == "_unfiled") {
			cls = ` class="current" aria-current="page"`
		}
		href := base
		if v[0] != "" {
			href += "?" + v[0]
		}
		sep := " |"
		if i == len(views)-1 {
			sep = ""
		}
		fmt.Fprintf(&b, `<li><a href="%s"%s>%s <span class="count">(%s)</span></a>%s</li>`, html.EscapeString(href), cls, v[1], v[2], sep)
	}
	b.WriteString(`</ul><div class="clear"></div>`)

	b.WriteString(`<div class="rg-media-workspace">`)
	// Folder tree pane
	b.WriteString(`<aside class="rg-folder-tree-pane" aria-label="Media folders"><h2 class="rg-folder-tree-title">Folders</h2>`)
	fmt.Fprintf(&b, `<ul class="rg-folder-tree" data-folder-move-endpoint="%s/api/media-folders/move">`, html.EscapeString(p.prefix))
	allCls := "rg-folder-node"
	if folderID == "" && smart == "" {
		allCls += " is-active"
	}
	fmt.Fprintf(&b, `<li class="%s" data-folder-id="_all"><a href="%s">%s<span>All media</span></a> <span class="count">%d</span></li>`, allCls, html.EscapeString(base), v9FolderSwatch("#2271b1"), counts["_all"])
	unfCls := "rg-folder-node"
	if folderID == "_unfiled" {
		unfCls += " is-active"
	}
	fmt.Fprintf(&b, `<li class="%s" data-folder-id="" data-folder-dropzone=""><a href="%s?folder=_unfiled">%s<span>Unfiled</span></a> <span class="count">%d</span></li>`, unfCls, html.EscapeString(base), v9FolderSwatch(""), counts["_unfiled"])
	for _, f := range folders {
		if f.SmartFilter != "" {
			continue
		}
		depth := 0
		for c := f.ParentID; c != "" && depth < 12; c = fm[c].ParentID {
			depth++
		}
		cls := fmt.Sprintf("rg-folder-node rg-folder-depth-%d", depth)
		if f.ID == folderID {
			cls += " is-active"
		}
		fmt.Fprintf(&b, `<li class="%s" data-folder-id="%s" data-folder-dropzone="%s"><a href="%s?folder=%s"%s>%s<span>%s</span></a> <span class="count">%d</span></li>`,
			cls, html.EscapeString(f.ID), html.EscapeString(f.ID), html.EscapeString(base), url.QueryEscape(f.ID), map[bool]string{true: ` aria-current="page"`, false: ""}[f.ID == folderID],
			v9FolderSwatch(f.Color), html.EscapeString(f.Name), counts[f.ID])
	}
	b.WriteString(`</ul><h3 class="rg-folder-tree-title">Smart Views</h3><ul class="rg-folder-tree rg-smart-views">`)
	for _, sv := range v9SmartViews {
		cls := "rg-folder-node is-smart"
		if smart == sv[0] && (folderID == "" || fm[folderID].SmartFilter == sv[0]) {
			cls += " is-active"
		}
		fmt.Fprintf(&b, `<li class="%s" data-smart-filter="%s"><a href="%s?smart=%s">%s</a></li>`, cls, sv[0], html.EscapeString(base), sv[0], sv[1])
	}
	for _, f := range folders {
		if f.SmartFilter == "" {
			continue
		}
		cls := "rg-folder-node is-smart"
		if f.ID == folderID {
			cls += " is-active"
		}
		fmt.Fprintf(&b, `<li class="%s" data-folder-id="%s" data-smart-filter="%s"><a href="%s?folder=%s">%s<span>%s</span></a></li>`,
			cls, html.EscapeString(f.ID), html.EscapeString(f.SmartFilter), html.EscapeString(base), url.QueryEscape(f.ID), v9FolderSwatch(f.Color), html.EscapeString(f.Name))
	}
	b.WriteString(`</ul>`)
	// Add / edit folder
	var ef MediaFolder
	formTitle := "Add Folder"
	if editFolderID != "" {
		if f, ok := fm[editFolderID]; ok {
			ef = f
			formTitle = "Edit Folder"
		}
	} else if folderID != "" && folderID != "_unfiled" && fm[folderID].SmartFilter == "" {
		ef.ParentID = folderID
	}
	b.WriteString(`<div class="postbox rg-folder-form">`)
	b.WriteString(renderPostboxHeader(formTitle))
	fmt.Fprintf(&b, `<div class="inside"><form method="post" action="%s"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="id" value="%s"><input type="hidden" name="return_to" value="%s">`,
		html.EscapeString(base), html.EscapeString(csrfToken), html.EscapeString(ef.ID), html.EscapeString(cur))
	fmt.Fprintf(&b, `<p><label for="fld-name">Name</label><input id="fld-name" class="widefat" type="text" name="name" value="%s" required></p>`, html.EscapeString(ef.Name))
	parents := slices.DeleteFunc(slices.Clone(folders), func(f MediaFolder) bool { return f.ID == ef.ID })
	fmt.Fprintf(&b, `<p><label for="fld-parent">Parent</label>%s</p>`, p.v9FolderSelect("parent_id", "fld-parent", ef.ParentID, parents, "(top level)", true))
	color := ef.Color
	if color == "" {
		color = "#2271b1"
	}
	fmt.Fprintf(&b, `<p><label for="fld-color">Color</label> <input id="fld-color" type="color" name="color" value="%s"></p>`, html.EscapeString(color))
	b.WriteString(`<p><label for="fld-smart">Smart filter</label><select id="fld-smart" name="smart_filter"><option value="">None (static folder)</option>`)
	for _, sv := range v9SmartViews {
		sel := ""
		if ef.SmartFilter == sv[0] {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, sv[0], sel, sv[1])
	}
	fmt.Fprintf(&b, `</select></p><p><label for="fld-desc">Description</label><textarea id="fld-desc" class="widefat" name="description" rows="2">%s</textarea></p><p class="submit"><button type="submit" class="button button-primary">Save Folder</button></p></form></div></div>`, html.EscapeString(ef.Description))
	b.WriteString(`</aside>`)

	// Main pane
	b.WriteString(`<section class="rg-media-main-pane" aria-label="Folder contents">`)
	heading := "All media"
	switch {
	case folderID == "_unfiled":
		heading = "Unfiled"
	case folderID != "":
		heading = fm[folderID].Name
	case smart != "":
		for _, sv := range v9SmartViews {
			if sv[0] == smart {
				heading = sv[1]
			}
		}
	}
	if folderID != "" && folderID != "_unfiled" {
		b.WriteString(`<nav class="rg-folder-breadcrumb" aria-label="Folder path"><ol>`)
		fmt.Fprintf(&b, `<li><a href="%s">All media</a></li>`, html.EscapeString(base))
		for _, f := range p.FolderPath(tid, folderID) {
			fmt.Fprintf(&b, `<li><a href="%s?folder=%s">%s</a></li>`, html.EscapeString(base), url.QueryEscape(f.ID), html.EscapeString(f.Name))
		}
		b.WriteString(`</ol></nav>`)
	}
	fmt.Fprintf(&b, `<h2 class="rg-folder-heading">%s <span class="count">(%d)</span></h2>`, html.EscapeString(heading), res.Total)
	if folderID != "" && folderID != "_unfiled" {
		fmt.Fprintf(&b, `<p class="rg-folder-actions"><a class="button button-small" href="%s?folder=%s&amp;edit_folder=%s">Edit folder</a> <form method="post" action="%s/%s/delete" class="inline-form"><input type="hidden" name="_csrf" value="%s"><button type="submit" class="button button-small button-link-delete" data-rg-confirm="Delete this folder? Its media and subfolders move to the parent.">Delete folder</button></form>`,
			html.EscapeString(base), url.QueryEscape(folderID), url.QueryEscape(folderID), html.EscapeString(base), url.PathEscape(folderID), html.EscapeString(csrfToken))
		if fm[folderID].SmartFilter == "" {
			deep := "1"
			label := "Include subfolders"
			if mq.IncludeSubfolders {
				deep, label = "", "This folder only"
			}
			fmt.Fprintf(&b, ` <a class="button button-small" href="%s">%s</a>`, html.EscapeString(v9WithQuery(cur, "deep", deep, "item", "")), label)
		}
		b.WriteString(`</p>`)
	}
	// Bulk move form + table
	fmt.Fprintf(&b, `<form id="rg-folder-move-form" method="post" action="%s/api/media-folders/move" data-folder-move-form><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="return_to" value="%s">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(cur))
	fmt.Fprintf(&b, `<div class="tablenav top"><div class="alignleft actions bulkactions"><label for="rg-move-target" class="screen-reader-text">Move selected media to folder</label>%s <button type="submit" class="button action">Move to folder</button></div>`,
		p.v9FolderSelect("folder_id", "rg-move-target", "", folders, "Unfiled", true))
	fmt.Fprintf(&b, `<div class="tablenav-pages one-page"><span class="displaying-num">%d items</span></div><br class="clear"></div></form>`, res.Total)
	b.WriteString(`<table class="wp-list-table widefat fixed striped media rg-folder-media-table"><thead><tr><td class="manage-column column-cb check-column"><input type="checkbox" data-rg-select-all=".rg-folder-media-check" aria-label="Select all"></td><th scope="col" class="column-primary">File</th><th scope="col">Folder</th><th scope="col">Storage</th><th scope="col">Size</th><th scope="col">Date</th></tr></thead><tbody>`)
	if len(res.Items) == 0 {
		b.WriteString(`<tr class="no-items"><td class="colspanchange" colspan="6">No media in this view.</td></tr>`)
	}
	for _, m := range res.Items {
		title := m.Title
		if title == "" {
			title = m.Filename
		}
		folderName := "Unfiled"
		if f, ok := fm[m.FolderID]; ok {
			folderName = f.Name
		}
		rowCls := ""
		if selected != nil && selected.ID == m.ID {
			rowCls = ` class="is-selected"`
		}
		href := v9WithQuery(cur, "item", m.ID)
		fmt.Fprintf(&b, `<tr%s data-draggable-media-id="%s" draggable="true">`, rowCls, html.EscapeString(m.ID))
		fmt.Fprintf(&b, `<th scope="row" class="check-column"><input type="checkbox" class="rg-folder-media-check" name="media_ids" value="%s" form="rg-folder-move-form" aria-label="Select %s"></th>`, html.EscapeString(m.ID), html.EscapeString(title))
		b.WriteString(`<td class="column-primary">`)
		if strings.HasPrefix(m.MIMEType, "image/") {
			src := m.URL
			if m.ThumbURL != "" {
				src = m.ThumbURL
			}
			fmt.Fprintf(&b, `<img class="rg-folder-thumb" src="%s" alt="" width="40" height="40" loading="lazy">`, html.EscapeString(src))
		}
		fmt.Fprintf(&b, `<strong><a class="row-title" href="%s">%s</a></strong><div class="row-actions"><span class="edit"><a href="%s">Details</a> | </span><span class="view"><a href="%s">Download</a></span></div></td>`,
			html.EscapeString(href), html.EscapeString(title), html.EscapeString(href), html.EscapeString(p.prefix+"/dl/file/"+url.PathEscape(m.ID)))
		fmt.Fprintf(&b, `<td data-colname="Folder">%s</td><td data-colname="Storage">%s</td><td data-colname="Size">%s</td><td data-colname="Date">%s</td></tr>`,
			html.EscapeString(folderName), v9MediaBadges(m), html.EscapeString(FormatStorageBytes(m.SizeBytes)), html.EscapeString(m.CreatedAt.Format("2006/01/02")))
	}
	b.WriteString(`</tbody></table>`)
	if selected != nil {
		b.WriteString(p.renderV9MediaDetail(r, tid, *selected, folders, csrfToken))
	}
	b.WriteString(`</section></div>`)
	return b.String()
}

func (p *Panel) renderV9MediaDetail(r *http.Request, tid string, m MediaItem, folders []MediaFolder, csrfToken string) string {
	ctx := r.Context()
	base := p.prefix + "/media-folders/item/" + url.PathEscape(m.ID)
	cur := r.URL.RequestURI()
	title := m.Title
	if title == "" {
		title = m.Filename
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<div class="rg-media-detail" id="media-detail-%s">`, html.EscapeString(m.ID))
	// Storage facts
	b.WriteString(`<div class="postbox">`)
	b.WriteString(renderPostboxHeader("Attachment: " + title))
	b.WriteString(`<div class="inside">`)
	fmt.Fprintf(&b, `<p class="rg-storage-badges">%s</p>`, v9MediaBadges(m))
	profName := "Original media store"
	if m.StorageKey != "" {
		if prof, ok := p.v9ProfileByID(tid, m.StorageProfileID); ok {
			profName = prof.Name
		}
	}
	b.WriteString(`<table class="form-table" role="presentation"><tbody>`)
	fmt.Fprintf(&b, `<tr><th scope="row">File</th><td><code>%s</code> &middot; %s &middot; %s</td></tr>`, html.EscapeString(m.Filename), html.EscapeString(m.MIMEType), html.EscapeString(FormatStorageBytes(m.SizeBytes)))
	fmt.Fprintf(&b, `<tr><th scope="row">SHA-256</th><td><code class="rg-sha256-pill">%s</code></td></tr>`, html.EscapeString(m.SHA256))
	fmt.Fprintf(&b, `<tr><th scope="row">Storage</th><td>%s`, html.EscapeString(profName))
	if m.StorageKey != "" {
		fmt.Fprintf(&b, ` &middot; <code>%s</code>`, html.EscapeString(m.StorageKey))
	}
	b.WriteString(`</td></tr>`)
	fmt.Fprintf(&b, `<tr><th scope="row">Delivery URL</th><td><input class="large-text code" type="text" readonly value="%s" id="rg-public-url-%s" aria-label="Delivery URL"></td></tr>`, html.EscapeString(p.ResolveMediaPublicURL(tid, m.ID)), html.EscapeString(m.ID))
	if m.PerceptualHash != "" {
		fmt.Fprintf(&b, `<tr><th scope="row">Perceptual hash</th><td><code>%s</code></td></tr>`, html.EscapeString(m.PerceptualHash))
	}
	if len(m.Variants) > 0 {
		keys := make([]string, 0, len(m.Variants))
		for k := range m.Variants {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		b.WriteString(`<tr><th scope="row">Variants</th><td>`)
		for _, k := range keys {
			fmt.Fprintf(&b, `<a href="%s">%s</a> `, html.EscapeString(m.Variants[k]), html.EscapeString(k))
		}
		b.WriteString(`</td></tr>`)
	}
	fmt.Fprintf(&b, `<tr><th scope="row">Downloads</th><td>%d</td></tr></tbody></table></div></div>`, m.DownloadCount)

	// Focal point + details form
	b.WriteString(`<div class="postbox">`)
	b.WriteString(renderPostboxHeader("Focal Point, Folder & Visibility"))
	fmt.Fprintf(&b, `<div class="inside"><form method="post" action="%s/details" class="rg-media-details-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="return_to" value="%s">`,
		html.EscapeString(base), html.EscapeString(csrfToken), html.EscapeString(cur))
	fx, fy := m.FocalX, m.FocalY
	if fx == 0 && fy == 0 {
		fx, fy = 50, 50
	}
	if strings.HasPrefix(m.MIMEType, "image/") {
		fmt.Fprintf(&b, `<div class="rg-focal-picker" data-focal-picker tabindex="0" role="group" aria-label="Focal point picker: click the image or use the arrow keys"><img src="%s" alt="%s"><svg class="rg-focal-reticle" data-focal-svg viewBox="0 0 100 100" preserveAspectRatio="none" aria-hidden="true" focusable="false"><circle cx="%s" cy="%s" r="4"/></svg></div>`,
			html.EscapeString(m.URL), html.EscapeString(m.AltText), strconv.FormatFloat(fx, 'f', 1, 64), strconv.FormatFloat(fy, 'f', 1, 64))
	} else {
		b.WriteString(`<p class="description">Focal points apply to images; the values are stored for responsive cropping when an image version is uploaded.</p>`)
	}
	fmt.Fprintf(&b, `<p class="rg-focal-inputs"><label for="focal-x-%[1]s">Focal X (%%)</label> <input id="focal-x-%[1]s" class="small-text" type="number" name="focal_x" min="0" max="100" step="0.1" value="%[2]s"> <label for="focal-y-%[1]s">Focal Y (%%)</label> <input id="focal-y-%[1]s" class="small-text" type="number" name="focal_y" min="0" max="100" step="0.1" value="%[3]s"></p>`,
		html.EscapeString(m.ID), strconv.FormatFloat(fx, 'f', 1, 64), strconv.FormatFloat(fy, 'f', 1, 64))
	fmt.Fprintf(&b, `<p><label for="media-folder-%s">Folder</label> %s</p>`, html.EscapeString(m.ID), p.v9FolderSelect("folder_id", "media-folder-"+m.ID, m.FolderID, folders, "Unfiled", true))
	fmt.Fprintf(&b, `<p><label for="media-vis-%s">Visibility</label> <select id="media-vis-%s" name="visibility">`, html.EscapeString(m.ID), html.EscapeString(m.ID))
	for _, v := range [][2]string{{"public", "Public"}, {"authenticated", "Signed-in users"}, {"private", "Private (staff & signed links)"}} {
		sel := ""
		if m.Visibility == v[0] {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, v[0], sel, v[1])
	}
	fmt.Fprintf(&b, `</select></p><p><label for="media-tags-%s">Tags</label> <input id="media-tags-%s" class="regular-text" type="text" name="tags" value="%s" placeholder="brand, press, 2026"></p>`,
		html.EscapeString(m.ID), html.EscapeString(m.ID), html.EscapeString(strings.Join(m.Tags, ", ")))
	b.WriteString(`<p class="submit"><button type="submit" class="button button-primary">Save Details</button></p></form></div></div>`)

	// Version history
	versions, _ := p.ListMediaVersions(ctx, tid, m.ID)
	b.WriteString(`<div class="postbox">`)
	b.WriteString(renderPostboxHeader("Version History"))
	b.WriteString(`<div class="inside"><table class="wp-list-table widefat fixed striped rg-version-list"><thead><tr><th scope="col">Version</th><th scope="col" class="column-primary">File</th><th scope="col">SHA-256</th><th scope="col">Storage</th><th scope="col">Note</th><th scope="col">Uploaded</th><th scope="col"><span class="screen-reader-text">Actions</span></th></tr></thead><tbody>`)
	for i := len(versions) - 1; i >= 0; i-- {
		v := versions[i]
		current := v.Version == m.Version
		rowCls := ""
		if current {
			rowCls = ` class="is-current"`
		}
		storage := "original"
		if v.StorageKey != "" {
			storage = v.StorageProfileID
			if prof, ok := p.v9ProfileByID(tid, v.StorageProfileID); ok {
				storage = prof.Name
			}
		}
		if v.Encrypted {
			storage += " · encrypted"
		}
		sha := v.SHA256
		if len(sha) > 12 {
			sha = sha[:12] + "…"
		}
		fmt.Fprintf(&b, `<tr%s data-version="%d"><td><span class="rg-version-badge">v%d</span>`, rowCls, v.Version, v.Version)
		if current {
			b.WriteString(` <span class="post-state">Current</span>`)
		}
		fmt.Fprintf(&b, `</td><td class="column-primary">%s <span class="description">%s</span></td><td><code class="rg-sha256-pill" title="%s">%s</code></td><td>%s</td><td>%s</td><td>%s</td><td>`,
			html.EscapeString(v.Filename), html.EscapeString(FormatStorageBytes(v.SizeBytes)), html.EscapeString(v.SHA256), html.EscapeString(sha),
			html.EscapeString(storage), html.EscapeString(v.Note), html.EscapeString(v.CreatedAt.Format("2006/01/02 15:04")))
		if !current {
			fmt.Fprintf(&b, `<form method="post" action="%s/restore/%d" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="return_to" value="%s"><button type="submit" class="button button-small">Restore v%d</button></form>`,
				html.EscapeString(base), v.Version, html.EscapeString(csrfToken), html.EscapeString(cur), v.Version)
		}
		b.WriteString(`</td></tr>`)
	}
	b.WriteString(`</tbody></table>`)
	fmt.Fprintf(&b, `<form method="post" action="%s/replace" enctype="multipart/form-data" class="rg-replace-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="return_to" value="%s"><h3>Replace file (new version)</h3><p class="description">The media ID, URLs, and every post that references this file stay intact; earlier versions remain restorable.</p><p><label for="replace-file-%s" class="screen-reader-text">New file</label><input id="replace-file-%s" type="file" name="file" required> <input type="text" name="note" class="regular-text" placeholder="Change note (optional)" aria-label="Change note"> <button type="submit" class="button button-primary">Upload New Version</button></p></form>`,
		html.EscapeString(base), html.EscapeString(csrfToken), html.EscapeString(cur), html.EscapeString(m.ID), html.EscapeString(m.ID))
	b.WriteString(`</div></div>`)

	// Signed links
	b.WriteString(p.renderV9SignedLinkBox(r, tid, m, csrfToken))
	b.WriteString(`</div>`)
	return b.String()
}

func (p *Panel) renderV9SignedLinkBox(r *http.Request, tid string, m MediaItem, csrfToken string) string {
	cur := r.URL.RequestURI()
	signedURL := r.URL.Query().Get("signed_url")
	var b strings.Builder
	b.WriteString(`<div class="postbox rg-signed-link-box">`)
	b.WriteString(renderPostboxHeader("Expiring Signed Link"))
	fmt.Fprintf(&b, `<div class="inside"><form method="post" action="%s/api/media/%s/signed-links" data-signed-link-form><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="return_to" value="%s">`,
		html.EscapeString(p.prefix), url.PathEscape(m.ID), html.EscapeString(csrfToken), html.EscapeString(v9WithQuery(cur, "signed_url", "")))
	fmt.Fprintf(&b, `<p><label for="sl-ttl-%[1]s">Expires in</label> <select id="sl-ttl-%[1]s" name="ttl_minutes"><option value="60">1 hour</option><option value="1440" selected>24 hours</option><option value="10080">7 days</option><option value="43200">30 days</option></select> <label for="sl-max-%[1]s">Max downloads</label> <input id="sl-max-%[1]s" class="small-text" type="number" name="max_downloads" min="0" max="10000" value="5">`, html.EscapeString(m.ID))
	libs := p.ListDocumentLibraries(tid)
	if len(libs) > 0 {
		fmt.Fprintf(&b, ` <label for="sl-lib-%s">Library</label> <select id="sl-lib-%s" name="library_id"><option value="">None</option>`, html.EscapeString(m.ID), html.EscapeString(m.ID))
		for _, l := range libs {
			fmt.Fprintf(&b, `<option value="%s">%s</option>`, html.EscapeString(l.ID), html.EscapeString(l.Title))
		}
		b.WriteString(`</select>`)
	}
	b.WriteString(` <button type="submit" class="button button-primary">Generate Link</button></p></form>`)
	fmt.Fprintf(&b, `<p class="rg-signed-link-result"><output data-signed-link-output for="sl-ttl-%s">%s</output> <button type="button" class="button button-small" data-copy-signed-link>Copy link</button></p>`,
		html.EscapeString(m.ID), html.EscapeString(signedURL))
	links := p.ListSignedDownloadLinks(tid, m.ID)
	if len(links) > 0 {
		b.WriteString(`<table class="wp-list-table widefat fixed striped rg-signed-links"><thead><tr><th scope="col">Link</th><th scope="col">Expires</th><th scope="col">Downloads</th></tr></thead><tbody>`)
		for i, l := range links {
			if i >= 10 {
				break
			}
			max := "∞"
			if l.MaxDownloads > 0 {
				max = strconv.Itoa(l.MaxDownloads)
			}
			fmt.Fprintf(&b, `<tr><td><code>%s</code></td><td>%s</td><td>%d / %s</td></tr>`, html.EscapeString(l.ID), html.EscapeString(l.ExpiresAt.Format("2006/01/02 15:04")), l.Downloads, max)
		}
		b.WriteString(`</tbody></table>`)
	}
	b.WriteString(`</div></div>`)
	return b.String()
}

// ---------------------------------------------------------------------------
// Media → Document Libraries
// ---------------------------------------------------------------------------

func (p *Panel) serveV9LibrariesHTML(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken, flash, flashErr string) {
	ctx := r.Context()
	if err := p.checkCapability(ctx, pr, "doclib.view", "document-libraries", "upload_files"); err != nil {
		writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
		return
	}
	base := p.prefix + "/document-libraries"
	tid := effectiveTenantID(pr, true)
	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		switch {
		case len(segs) == 0:
			lib := DocumentLibrary{
				ID: r.FormValue("id"), Title: r.FormValue("title"), Slug: r.FormValue("slug"), Description: r.FormValue("description"),
				FolderID: r.FormValue("folder_id"), IncludeSubfolders: v9Bool(r.FormValue("include_subfolders")), Layout: r.FormValue("layout"),
				Visibility: r.FormValue("visibility"), AllowedRoles: r.Form["allowed_roles"], Password: r.FormValue("password"),
				AllowBulkZip: v9Bool(r.FormValue("allow_bulk_zip")), ShowVersionBadge: v9Bool(r.FormValue("show_version_badge")),
				ShowDownloadCount: v9Bool(r.FormValue("show_download_count")), SortBy: r.FormValue("sort_by"), MediaIDs: r.Form["media_ids"],
			}
			saved, err := p.SaveDocumentLibrary(ctx, pr, lib)
			if err != nil {
				p.v9Redirect(w, r, base+"?edit="+url.QueryEscape(lib.ID)+"#rg-doclib-form", "", err.Error())
				return
			}
			p.v9Redirect(w, r, base+"?view="+url.QueryEscape(saved.ID), "Saved document library "+saved.Title+".", "")
			return
		case len(segs) == 2 && segs[1] == "delete":
			if err := p.DeleteDocumentLibrary(ctx, pr, segs[0]); err != nil {
				p.v9Redirect(w, r, base, "", err.Error())
				return
			}
			p.v9Redirect(w, r, base, "Deleted document library.", "")
			return
		}
		http.NotFound(w, r)
		return
	}
	if len(segs) != 0 || r.Method != http.MethodGet {
		http.NotFound(w, r)
		return
	}
	lctx := p.buildV5LayoutContext(r, pr, "document-libraries", "Document Libraries", csrfToken, flash, flashErr)
	lctx.Breadcrumbs = []uiBreadcrumb{{Label: "Dashboard", URL: p.prefix}, {Label: "Media", URL: p.prefix + "/media"}, {Label: "Document Libraries"}}
	lctx.HelpTabs = []uiHelpTab{{ID: "doclib-help", Title: "Document Libraries", BodyHTML: `<p class="rg-help">Publish searchable document listings at <code>/dl/&lt;slug&gt;</code>. Libraries can be public, members-only, role-restricted, password-protected (HttpOnly HMAC unlock cookie), or signed-link only. Downloads support HTTP Range requests, are counted, logged, and audited, and can be bundled into a streaming ZIP. Embed a library in any post with the <strong>Document Library</strong> block.</p>`}}
	writeHTML(w, http.StatusOK, renderShellHTML(lctx, p.renderV9LibrariesBody(r, tid, csrfToken)))
}

func (p *Panel) renderV9LibrariesBody(r *http.Request, tid, csrfToken string) string {
	ctx := r.Context()
	q := r.URL.Query()
	base := p.prefix + "/document-libraries"
	libs := p.ListDocumentLibraries(tid)
	folders := p.ListMediaFolders(tid)
	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Document Libraries</h1>`)
	fmt.Fprintf(&b, `<a class="page-title-action" href="%s?edit=new#rg-doclib-form">Add New Library</a><hr class="wp-header-end">`, html.EscapeString(base))
	fmt.Fprintf(&b, `<ul class="subsubsub"><li><a href="%s" class="current" aria-current="page">All <span class="count">(%d)</span></a></li></ul><div class="clear"></div>`, html.EscapeString(base), len(libs))
	b.WriteString(`<div class="tablenav top"><div class="tablenav-pages one-page">`)
	fmt.Fprintf(&b, `<span class="displaying-num">%d items</span></div><br class="clear"></div>`, len(libs))
	b.WriteString(`<table class="wp-list-table widefat fixed striped rg-doclib-admin-table"><thead><tr><th scope="col" class="column-primary">Library</th><th scope="col">Public URL</th><th scope="col">Access</th><th scope="col">Layout</th><th scope="col" class="num">Files</th><th scope="col" class="num">Downloads</th></tr></thead><tbody>`)
	if len(libs) == 0 {
		b.WriteString(`<tr class="no-items"><td class="colspanchange" colspan="6">No document libraries yet.</td></tr>`)
	}
	for _, l := range libs {
		res, _ := p.QueryDocumentLibraryItems(ctx, tid, l.ID, DocumentLibraryQuery{})
		var dls int64
		for _, it := range res.Items {
			dls += it.DownloadCount
		}
		pub := p.prefix + "/dl/" + url.PathEscape(l.Slug)
		fmt.Fprintf(&b, `<tr><td class="column-primary"><strong><a class="row-title" href="%s?view=%s">%s</a></strong><div class="row-actions"><span class="edit"><a href="%s?edit=%s#rg-doclib-form">Edit</a> | </span><span class="view"><a href="%s">View</a> | </span><span class="delete"><form method="post" action="%s/%s/delete" class="inline-form"><input type="hidden" name="_csrf" value="%s"><button type="submit" class="button-link button-link-delete" data-rg-confirm="Delete library %s? Files are kept.">Delete</button></form></span></div></td>`,
			html.EscapeString(base), url.QueryEscape(l.ID), html.EscapeString(l.Title), html.EscapeString(base), url.QueryEscape(l.ID), html.EscapeString(pub),
			html.EscapeString(base), url.PathEscape(l.ID), html.EscapeString(csrfToken), html.EscapeString(l.Title))
		access := l.Visibility
		if l.Visibility == "roles" {
			access += ": " + strings.Join(l.AllowedRoles, ", ")
		}
		badgeCls := "is-local"
		if l.Visibility != "public" {
			badgeCls = "is-private"
		}
		zip := ""
		if l.AllowBulkZip {
			zip = ` <span class="rg-storage-badge is-cas">ZIP</span>`
		}
		fmt.Fprintf(&b, `<td><a href="%s"><code>%s</code></a></td><td><span class="rg-storage-badge %s">%s</span>%s</td><td>%s</td><td class="num">%d</td><td class="num">%d</td></tr>`,
			html.EscapeString(pub), html.EscapeString(pub), badgeCls, html.EscapeString(access), zip, html.EscapeString(l.Layout), res.Total, dls)
	}
	b.WriteString(`</tbody></table>`)

	if viewID := q.Get("view"); viewID != "" {
		if lib, err := p.GetDocumentLibrary(tid, viewID); err == nil {
			res, _ := p.QueryDocumentLibraryItems(ctx, tid, lib.ID, DocumentLibraryQuery{Search: q.Get("q"), SortBy: q.Get("sort"), Desc: q.Get("dir") == "desc"})
			b.WriteString(`<div class="postbox rg-doclib-preview">`)
			b.WriteString(renderPostboxHeader("Library Studio: " + lib.Title))
			fmt.Fprintf(&b, `<div class="inside"><div class="rg-doclib-toolbar"><form method="get" action="%s" role="search"><input type="hidden" name="view" value="%s"><label class="screen-reader-text" for="rg-doclib-admin-search">Search documents</label><input type="search" id="rg-doclib-admin-search" name="q" value="%s" data-doclib-search placeholder="Search documents"> <button type="submit" class="button">Search</button></form> <a class="button" href="%s">Open public page</a></div>`,
				html.EscapeString(base), html.EscapeString(lib.ID), html.EscapeString(q.Get("q")), html.EscapeString(p.prefix+"/dl/"+url.PathEscape(lib.Slug)))
			b.WriteString(`<table class="wp-list-table widefat fixed striped rg-doclib-table"><thead><tr><td class="manage-column column-cb check-column"><input type="checkbox" data-doclib-select-all aria-label="Select all"></td><th scope="col" class="column-primary" data-doclib-sort="title" aria-sort="none">Document</th><th scope="col" data-doclib-sort="size_bytes" aria-sort="none">Size</th><th scope="col">Version</th><th scope="col" data-doclib-sort="download_count" aria-sort="none" class="num">Downloads</th><th scope="col">Signed link</th></tr></thead><tbody>`)
			if len(res.Items) == 0 {
				b.WriteString(`<tr class="no-items"><td class="colspanchange" colspan="6">This library has no files yet. Add files to its folder or select them below.</td></tr>`)
			}
			for _, it := range res.Items {
				m := it.Media
				title := m.Title
				if title == "" {
					title = m.Filename
				}
				fmt.Fprintf(&b, `<tr data-doclib-row data-title="%s" data-size-bytes="%d" data-created-at="%d" data-download-count="%d"><th scope="row" class="check-column"><input type="checkbox" value="%s" data-doclib-item-check aria-label="Select %s"></th>`,
					html.EscapeString(strings.ToLower(title)), m.SizeBytes, m.CreatedAt.Unix(), m.DownloadCount, html.EscapeString(m.ID), html.EscapeString(title))
				fmt.Fprintf(&b, `<td class="column-primary"><strong><a href="%s/media-folders?item=%s">%s</a></strong> %s</td><td>%s</td><td><span class="rg-version-badge">v%d</span></td><td class="num">%d</td>`,
					html.EscapeString(p.prefix), url.QueryEscape(m.ID), html.EscapeString(title), v9MediaBadges(m), html.EscapeString(FormatStorageBytes(m.SizeBytes)), m.Version, m.DownloadCount)
				fmt.Fprintf(&b, `<td><form method="post" action="%s/api/media/%s/signed-links" data-signed-link-form class="rg-inline-signed-link"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="library_id" value="%s"><input type="hidden" name="ttl_minutes" value="1440"><input type="hidden" name="max_downloads" value="5"><input type="hidden" name="return_to" value="%s"><button type="submit" class="button button-small">24h link</button></form><output data-signed-link-output></output></td></tr>`,
					html.EscapeString(p.prefix), url.PathEscape(m.ID), html.EscapeString(csrfToken), html.EscapeString(lib.ID), html.EscapeString(base+"?view="+url.QueryEscape(lib.ID)))
			}
			b.WriteString(`</tbody></table>`)
			if su := q.Get("signed_url"); su != "" {
				fmt.Fprintf(&b, `<p class="rg-signed-link-result"><output data-signed-link-output>%s</output> <button type="button" class="button button-small" data-copy-signed-link>Copy link</button></p>`, html.EscapeString(su))
			}
			logs := []MediaDownloadLog{}
			p.cms.mu.RLock()
			for i := len(p.cms.MediaDownloadLogs) - 1; i >= 0 && len(logs) < 15; i-- {
				if l := p.cms.MediaDownloadLogs[i]; l.LibraryID == lib.ID {
					logs = append(logs, l)
				}
			}
			p.cms.mu.RUnlock()
			b.WriteString(`<h3>Recent downloads</h3><table class="wp-list-table widefat fixed striped rg-download-logs"><thead><tr><th scope="col">When</th><th scope="col">Media</th><th scope="col">Version</th><th scope="col">Mode</th><th scope="col">Actor</th></tr></thead><tbody>`)
			if len(logs) == 0 {
				b.WriteString(`<tr class="no-items"><td colspan="5">No downloads recorded yet.</td></tr>`)
			}
			for _, l := range logs {
				actor := l.ActorID
				if actor == "" {
					actor = "anonymous"
				}
				fmt.Fprintf(&b, `<tr><td>%s</td><td><code>%s</code></td><td>v%d</td><td>%s</td><td>%s</td></tr>`, html.EscapeString(l.CreatedAt.Format("2006/01/02 15:04:05")), html.EscapeString(l.MediaID), l.Version, html.EscapeString(l.DeliveryMode), html.EscapeString(actor))
			}
			b.WriteString(`</tbody></table></div></div>`)
		}
	}

	editID := q.Get("edit")
	var lib DocumentLibrary
	heading := "Add New Library"
	if editID != "" && editID != "new" {
		if l, err := p.GetDocumentLibrary(tid, editID); err == nil {
			lib = l
			heading = "Edit Library: " + l.Title
		}
	}
	if lib.Layout == "" {
		lib.Layout, lib.Visibility, lib.SortBy, lib.AllowBulkZip, lib.ShowVersionBadge = "table", "public", "title", true, true
	}
	b.WriteString(`<div class="postbox" id="rg-doclib-form">`)
	b.WriteString(renderPostboxHeader(heading))
	fmt.Fprintf(&b, `<div class="inside"><form method="post" action="%s"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="id" value="%s"><table class="form-table" role="presentation"><tbody>`,
		html.EscapeString(base), html.EscapeString(csrfToken), html.EscapeString(lib.ID))
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="dl-title">Title</label></th><td><input id="dl-title" class="regular-text" type="text" name="title" value="%s" required></td></tr>`, html.EscapeString(lib.Title))
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="dl-slug">Slug</label></th><td><code>%s/dl/</code><input id="dl-slug" class="regular-text code" type="text" name="slug" value="%s"></td></tr>`, html.EscapeString(p.prefix), html.EscapeString(lib.Slug))
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="dl-desc">Description</label></th><td><textarea id="dl-desc" class="large-text" name="description" rows="3">%s</textarea></td></tr>`, html.EscapeString(lib.Description))
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="dl-folder">Source folder</label></th><td>%s <label><input type="checkbox" name="include_subfolders" value="1"%s> Include subfolders</label></td></tr>`,
		p.v9FolderSelect("folder_id", "dl-folder", lib.FolderID, folders, "None", true), checkedAttr(lib.IncludeSubfolders))
	if items, err := p.media.List(ctx, tid, ""); err == nil && len(items) > 0 {
		b.WriteString(`<tr><th scope="row">Pinned files</th><td><fieldset class="rg-doclib-media-picker"><legend class="screen-reader-text">Pinned files</legend><ul class="cat-checklist">`)
		for i, it := range p.v9ApplyOverlays(items) {
			if i >= 200 {
				break
			}
			label := it.Title
			if label == "" {
				label = it.Filename
			}
			fmt.Fprintf(&b, `<li><label><input type="checkbox" name="media_ids" value="%s"%s> %s <span class="description">(%s)</span></label></li>`,
				html.EscapeString(it.ID), checkedAttr(slices.Contains(lib.MediaIDs, it.ID)), html.EscapeString(label), html.EscapeString(it.MIMEType))
		}
		b.WriteString(`</ul></fieldset></td></tr>`)
	}
	b.WriteString(`<tr><th scope="row"><label for="dl-layout">Layout</label></th><td><select id="dl-layout" name="layout">`)
	for _, o := range [][2]string{{"table", "Table"}, {"cards", "Cards"}} {
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, o[0], map[bool]string{true: " selected", false: ""}[lib.Layout == o[0]], o[1])
	}
	b.WriteString(`</select> <label for="dl-sort">Default sort</label> <select id="dl-sort" name="sort_by">`)
	for _, o := range [][2]string{{"title", "Title"}, {"created_at", "Date"}, {"size_bytes", "Size"}, {"download_count", "Downloads"}} {
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, o[0], map[bool]string{true: " selected", false: ""}[lib.SortBy == o[0]], o[1])
	}
	b.WriteString(`</select></td></tr><tr><th scope="row"><label for="dl-vis">Access</label></th><td><select id="dl-vis" name="visibility">`)
	for _, o := range [][2]string{{"public", "Public"}, {"authenticated", "Signed-in users"}, {"roles", "Specific roles"}, {"password", "Password protected"}, {"signed_only", "Signed links only"}} {
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, o[0], map[bool]string{true: " selected", false: ""}[lib.Visibility == o[0]], o[1])
	}
	b.WriteString(`</select><fieldset class="rg-doclib-roles"><legend>Allowed roles</legend>`)
	for _, role := range p.ListRoles(tid) {
		fmt.Fprintf(&b, `<label><input type="checkbox" name="allowed_roles" value="%s"%s> %s</label> `, html.EscapeString(role.Slug), checkedAttr(slices.Contains(lib.AllowedRoles, role.Slug)), html.EscapeString(role.Title))
	}
	pwPh := "Minimum 8 characters"
	if lib.PasswordHash != "" {
		pwPh = "(stored — leave blank to keep)"
	}
	fmt.Fprintf(&b, `</fieldset><p><label for="dl-pw">Password</label> <input id="dl-pw" class="regular-text" type="password" name="password" value="" placeholder="%s" autocomplete="new-password"></p></td></tr>`, html.EscapeString(pwPh))
	fmt.Fprintf(&b, `<tr><th scope="row">Display</th><td><label><input type="checkbox" name="allow_bulk_zip" value="1"%s> Allow bulk .zip downloads</label><br><label><input type="checkbox" name="show_version_badge" value="1"%s> Show version badges</label><br><label><input type="checkbox" name="show_download_count" value="1"%s> Show download counts</label></td></tr>`,
		checkedAttr(lib.AllowBulkZip), checkedAttr(lib.ShowVersionBadge), checkedAttr(lib.ShowDownloadCount))
	b.WriteString(`</tbody></table><p class="submit"><button type="submit" class="button button-primary">Save Library</button></p></form></div></div>`)
	return b.String()
}
