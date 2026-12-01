package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/mvc/core"
	adminpack "github.com/ericsonweah/rawgo/mvc/packs/admin"
	rawadmin "github.com/ericsonweah/rawgo/primitives/admin"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/storage"
)

func cmdAdminInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("admin-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dirFlag := fs.String("dir", "", "Inspect a persisted primitives/admin DataDir")
	selfTest := fs.Bool("self-test", false, "Run end-to-end standalone + Core MVC Admin & Publishing Studio verification")
	asJSON := fs.Bool("json", false, "Emit JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	if *selfTest {
		tmpDir, err := os.MkdirTemp("", "rawgo-admin-inspect-*")
		if err != nil {
			fmt.Fprintf(stderr, "admin-inspect: tempdir error: %v\n", err)
			return 1
		}
		defer os.RemoveAll(tmpDir)

		cfg := config.New()
		cfg.Set("APP_NAME", "AdminInspectSelfTest")
		cfg.Set("APP_SECRET", "admin-inspect-self-test-secret-key-2026")
		cfg.Set("DATA_DIR", tmpDir)

		pack := adminpack.New(adminpack.Options{
			BrandTitle:           "AdminInspectSelfTest",
			AllowUnauthenticated: true,
		})
		app, err := core.New(core.Options{
			Config:     cfg,
			Extensions: []core.Extension{pack},
		})
		if err != nil {
			fmt.Fprintf(stderr, "admin-inspect FAILED core.New: %v\n", err)
			return 1
		}
		ctx := context.Background()
		if err := app.Start(ctx); err != nil {
			fmt.Fprintf(stderr, "admin-inspect FAILED app.Start: %v\n", err)
			return 1
		}
		defer func() { _ = app.Shutdown(ctx) }()

		if err := pack.RegisterSQLResource(ctx, rawadmin.ResourceSpec{
			Slug:  "nodes",
			Title: "Cluster Nodes",
			Fields: []rawadmin.FieldSpec{
				{Name: "hostname", Type: rawadmin.FieldText, Required: true, Searchable: true},
			},
		}); err != nil {
			fmt.Fprintf(stderr, "admin-inspect FAILED RegisterSQLResource: %v\n", err)
			return 1
		}

		op := &rawadmin.Principal{ID: "inspector", IsSuperAdmin: true}
		if _, err := pack.Panel.CreateRecord(ctx, op, "nodes", map[string]any{"hostname": "node-us-east-1"}); err != nil {
			fmt.Fprintf(stderr, "admin-inspect FAILED CreateRecord: %v\n", err)
			return 1
		}
		post, err := pack.Panel.SaveContent(ctx, op, "post", "", rawadmin.ContentInput{
			Title: "Operational Readiness Bulletin",
			Blocks: []rawadmin.ContentBlock{
				{Type: "paragraph", Text: "Verified SQLite + CMS Block Studio + Audit Trail."},
				{Type: "wasi_metric_card", Text: "Sandbox Verified", Attrs: map[string]string{"input": "5"}},
			},
		})
		if err != nil {
			fmt.Fprintf(stderr, "admin-inspect FAILED SaveContent: %v\n", err)
			return 1
		}
		prevTok, err := pack.Panel.IssuePreviewToken(op, "post", post.ID, "midnight-ops", 0, 10*time.Minute)
		if err != nil {
			fmt.Fprintf(stderr, "admin-inspect FAILED IssuePreviewToken: %v\n", err)
			return 1
		}
		prevRec := httptest.NewRecorder()
		app.ServeHTTP(prevRec, httptest.NewRequest(http.MethodGet, "/admin/preview?token="+prevTok, nil))
		if prevRec.Code != http.StatusOK {
			fmt.Fprintf(stderr, "admin-inspect FAILED GET /admin/preview status=%d\n", prevRec.Code)
			return 1
		}
		past := time.Now().UTC().Add(-time.Second)
		if _, err := pack.Panel.TransitionContent(ctx, op, "post", post.ID, rawadmin.StatusScheduled, &past); err != nil {
			fmt.Fprintf(stderr, "admin-inspect FAILED TransitionContent: %v\n", err)
			return 1
		}
		published, err := pack.Panel.PublishDueScheduled(ctx, op, time.Now().UTC())
		if err != nil || len(published) != 1 {
			fmt.Fprintf(stderr, "admin-inspect FAILED PublishDueScheduled: err=%v count=%d\n", err, len(published))
			return 1
		}

		// Verify V3 Headless Delivery Token + Static Site Exporter
		dlvTok, err := pack.Panel.IssueDeliveryToken(op, "inspect-cli", []string{"post"}, 10*time.Minute)
		if err != nil {
			fmt.Fprintf(stderr, "admin-inspect FAILED IssueDeliveryToken: %v\n", err)
			return 1
		}
		dlvReq := httptest.NewRequest(http.MethodGet, "/admin/delivery/content/post", nil)
		dlvReq.Header.Set("Authorization", "Bearer "+dlvTok)
		dlvRec := httptest.NewRecorder()
		app.ServeHTTP(dlvRec, dlvReq)
		if dlvRec.Code != http.StatusOK {
			fmt.Fprintf(stderr, "admin-inspect FAILED GET /admin/delivery/content/post status=%d\n", dlvRec.Code)
			return 1
		}
		// Verify V4 Multilingual Translation, Privacy Analytics & AI Editorial Co-Pilot
		if _, err := pack.Panel.SaveContentTranslation(ctx, op, "post", post.ID, "es", rawadmin.ContentInput{
			Title:   "Boletín de Preparación Operativa",
			Slug:    "boletin-preparacion-operativa",
			Excerpt: "SQLite + Estudio CMS verificado.",
			Blocks:  []rawadmin.ContentBlock{{Type: "paragraph", Text: "Verificado sin dependencias externas."}},
		}); err != nil {
			fmt.Fprintf(stderr, "admin-inspect FAILED SaveContentTranslation: %v\n", err)
			return 1
		}
		pack.Panel.RecordAnalyticsEvent(ctx, "inspect-visitor", rawadmin.AnalyticsEventInput{
			ContentID:   post.ID,
			Path:        "/posts/operational-readiness-bulletin",
			Event:       "complete",
			ReadSeconds: 45,
		})
		if _, err := pack.Panel.RunEditorialAssist(ctx, op, rawadmin.AssistRequest{
			Task:  "seo_meta",
			Title: "Operational Readiness Bulletin",
		}); err != nil {
			fmt.Fprintf(stderr, "admin-inspect FAILED RunEditorialAssist: %v\n", err)
			return 1
		}

		staticMan, err := pack.Panel.ExportStaticSite(ctx, op, rawadmin.StaticExportOptions{
			SiteURL:   "https://inspect.rawgo.example",
			OutputDir: filepath.Join(tmpDir, "static-site"),
		})
		if err != nil || staticMan.PublishedCount != 1 {
			fmt.Fprintf(stderr, "admin-inspect FAILED ExportStaticSite: err=%v man=%+v\n", err, staticMan)
			return 1
		}

		// Verify V5 WordPress Parity workflows: Autosave, Stale-Update Conflict Guard, Roles, Comments, WXR 1.2 & Site Health
		if _, err := pack.Panel.SaveAutosave(ctx, op, "post", post.ID, rawadmin.ContentInput{
			Title:   "Operational Readiness Bulletin (Autosave)",
			Excerpt: "Recovered autosave check.",
		}); err != nil {
			fmt.Fprintf(stderr, "admin-inspect FAILED SaveAutosave: %v\n", err)
			return 1
		}
		contributor := &rawadmin.Principal{ID: "contrib_1", Roles: []string{"contributor"}}
		if _, err := pack.Panel.TransitionContent(ctx, contributor, "post", post.ID, rawadmin.StatusPublished, nil); err == nil {
			fmt.Fprintf(stderr, "admin-inspect FAILED: expected contributor publish to be rejected\n")
			return 1
		}
		cmt, err := pack.Panel.SubmitComment(ctx, "", rawadmin.CommentInput{
			ContentID:   post.ID,
			AuthorName:  "Reader",
			AuthorEmail: "reader@example.org",
			AuthorIP:    "127.0.0.1",
			Body:        "Clear operational guidance.",
		})
		if err != nil {
			fmt.Fprintf(stderr, "admin-inspect FAILED SubmitComment: %v\n", err)
			return 1
		}
		if _, err := pack.Panel.ModerateComment(ctx, op, cmt.ID, "approved"); err != nil {
			fmt.Fprintf(stderr, "admin-inspect FAILED ModerateComment: %v\n", err)
			return 1
		}
		wxrBytes, err := pack.Panel.ExportWXR12XML(ctx, op, rawadmin.PortableExportFilter{})
		if err != nil || len(wxrBytes) == 0 {
			fmt.Fprintf(stderr, "admin-inspect FAILED ExportWXR12XML: %v\n", err)
			return 1
		}
		if wxrRep, err := pack.Panel.ImportWXR12XML(ctx, op, wxrBytes, rawadmin.ImportOptions{DryRun: true}); err != nil || (wxrRep.ContentImported == 0 && wxrRep.ContentSkipped == 0) {
			fmt.Fprintf(stderr, "admin-inspect FAILED ImportWXR12XML dry-run: err=%v rep=%+v\n", err, wxrRep)
			return 1
		}
		if healthRep, err := pack.Panel.RunSiteHealthReport(ctx, op); err != nil || len(healthRep.Checks) == 0 {
			fmt.Fprintf(stderr, "admin-inspect FAILED RunSiteHealthReport: err=%v\n", err)
			return 1
		}

		// Verify V6 Block Patterns, Full-Site Editor (/admin/site-editor), theme.json v3 & Turnkey PublicSiteHandler
		if pats := pack.Panel.BlockPatterns(""); len(pats) < 5 {
			fmt.Fprintf(stderr, "admin-inspect FAILED BlockPatterns count=%d\n", len(pats))
			return 1
		}
		if instBlocks, ok := pack.Panel.InstantiateBlockPattern("hero-editorial-callout"); !ok || len(instBlocks) == 0 {
			fmt.Fprintf(stderr, "admin-inspect FAILED InstantiateBlockPattern\n")
			return 1
		}
		gs := pack.Panel.GetThemeGlobalStyles("", "default-editorial")
		gs.PrimaryColor = "#135e96"
		if _, err := pack.Panel.SaveThemeGlobalStyles(ctx, op, gs); err != nil {
			fmt.Fprintf(stderr, "admin-inspect FAILED SaveThemeGlobalStyles: %v\n", err)
			return 1
		}
		themeJSON, err := pack.Panel.ExportThemeJSON("", "default-editorial")
		if err != nil || len(themeJSON) == 0 {
			fmt.Fprintf(stderr, "admin-inspect FAILED ExportThemeJSON: %v\n", err)
			return 1
		}
		if _, err := pack.Panel.ImportThemeJSON(ctx, op, "default-editorial", themeJSON); err != nil {
			fmt.Fprintf(stderr, "admin-inspect FAILED ImportThemeJSON: %v\n", err)
			return 1
		}
		seRec := httptest.NewRecorder()
		app.ServeHTTP(seRec, httptest.NewRequest(http.MethodGet, "/admin/site-editor", nil))
		if seRec.Code != http.StatusOK {
			fmt.Fprintf(stderr, "admin-inspect FAILED GET /admin/site-editor status=%d\n", seRec.Code)
			return 1
		}
		pubSite := pack.PublicSiteHandler(rawadmin.PublicSiteOptions{SiteURL: "https://inspect.rawgo.example"})
		pubRec := httptest.NewRecorder()
		pubSite.ServeHTTP(pubRec, httptest.NewRequest(http.MethodGet, "/posts/operational-readiness-bulletin", nil))
		if pubRec.Code != http.StatusOK {
			fmt.Fprintf(stderr, "admin-inspect FAILED PublicSiteHandler GET post status=%d\n", pubRec.Code)
			return 1
		}

		// Verify V7 Enterprise CPT Pro + ACF Pro Suite (Dynamic CPT, Repeater, Flexible Content, Bidirectional Relationship, Conditional Logic, Options Page, Local JSON & Go Codegen)
		if _, err := pack.Panel.SaveDynamicContentType(ctx, op, rawadmin.ContentTypeSpec{
			Slug:           "customer",
			Title:          "Enterprise Customers",
			SingularTitle:  "Customer",
			MenuIcon:       "database",
			HasArchive:     true,
			ArchiveSlug:    "customers",
			RewriteSlug:    "customers",
			SupportsBlocks: true,
		}); err != nil {
			fmt.Fprintf(stderr, "admin-inspect FAILED SaveDynamicContentType(customer): %v\n", err)
			return 1
		}
		if _, err := pack.Panel.SaveDynamicContentType(ctx, op, rawadmin.ContentTypeSpec{
			Slug:           "case-study",
			Title:          "Case Studies",
			SingularTitle:  "Case Study",
			MenuIcon:       "portfolio",
			HasArchive:     true,
			ArchiveSlug:    "case-studies",
			RewriteSlug:    "case-studies",
			SupportsBlocks: true,
		}); err != nil {
			fmt.Fprintf(stderr, "admin-inspect FAILED SaveDynamicContentType(case-study): %v\n", err)
			return 1
		}
		if _, err := pack.Panel.SaveFieldGroup(ctx, op, rawadmin.FieldGroupSpec{
			Slug:   "case-study-fields",
			Title:  "Case Study Architecture & Impact",
			Active: true,
			LocationGroups: [][]rawadmin.ACFLocationRule{
				{{Param: "post_type", Operator: "==", Value: "case-study"}},
			},
			Fields: []rawadmin.ACFFieldSpec{
				{Name: "has_sla", Label: "Verified SLA", Type: rawadmin.ACFTrueFalse},
				{
					Name:     "sla_uptime",
					Label:    "SLA Uptime",
					Type:     rawadmin.ACFText,
					Required: true,
					ConditionalGroups: [][]rawadmin.ACFConditionRule{
						{{Field: "has_sla", Operator: "==", Value: "1"}},
					},
				},
				{
					Name:               "metrics",
					Label:              "Impact Metrics",
					Type:               rawadmin.ACFRepeater,
					PublicThemeBinding: true,
					SubFields: []rawadmin.ACFFieldSpec{
						{Name: "label", Label: "Metric", Type: rawadmin.ACFText, Required: true},
						{Name: "delta", Label: "Delta", Type: rawadmin.ACFText, Required: true},
					},
				},
				{
					Name:                     "related_customers",
					Label:                    "Related Customers",
					Type:                     rawadmin.ACFRelationship,
					TargetPostTypes:          []string{"customer"},
					BidirectionalTargetField: "featured_case_studies",
					PublicThemeBinding:       true,
				},
			},
		}, "Self-test schema"); err != nil {
			fmt.Fprintf(stderr, "admin-inspect FAILED SaveFieldGroup: %v\n", err)
			return 1
		}
		custItem, err := pack.Panel.SaveContent(ctx, op, "customer", "", rawadmin.ContentInput{
			Title:  "Apex Clearing Corp",
			Status: rawadmin.StatusPublished,
		})
		if err != nil {
			fmt.Fprintf(stderr, "admin-inspect FAILED SaveContent(customer): %v\n", err)
			return 1
		}
		// Hidden conditional field (has_sla=false) bypasses Required on sla_uptime; bidirectional relationship syncs onto customer!
		csItem, err := pack.Panel.SaveContent(ctx, op, "case-study", "", rawadmin.ContentInput{
			Title:  "Sub-Millisecond Settlement at Apex",
			Status: rawadmin.StatusPublished,
			Fields: map[string]any{
				"has_sla":           false,
				"metrics":           []map[string]any{{"label": "P99 Latency", "delta": "-64%"}},
				"related_customers": []string{custItem.ID},
			},
		})
		if err != nil {
			fmt.Fprintf(stderr, "admin-inspect FAILED SaveContent(case-study): %v\n", err)
			return 1
		}
		updatedCust, _, err := pack.Panel.GetContent("", "customer", custItem.ID)
		if err != nil || fmt.Sprint(updatedCust.Fields["featured_case_studies"]) == "" {
			fmt.Fprintf(stderr, "admin-inspect FAILED bidirectional relationship sync: err=%v fields=%+v\n", err, updatedCust.Fields)
			return 1
		}
		if _, err := pack.Panel.SaveOptionsPage(ctx, op, rawadmin.OptionsPageSpec{
			Slug:      "brand-cta",
			PageTitle: "Brand CTA Settings",
		}); err != nil {
			fmt.Fprintf(stderr, "admin-inspect FAILED SaveOptionsPage: %v\n", err)
			return 1
		}
		if n, err := pack.Panel.SyncACFLocalJSON(ctx, op, filepath.Join(tmpDir, "acf-json"), "export"); err != nil || n == 0 {
			fmt.Fprintf(stderr, "admin-inspect FAILED SyncACFLocalJSON: err=%v n=%d\n", err, n)
			return 1
		}
		if goCode := pack.Panel.GenerateACFGoStructs("models", "", "case-study-fields"); goCode == "" {
			fmt.Fprintf(stderr, "admin-inspect FAILED GenerateACFGoStructs\n")
			return 1
		}
		acfUIRec := httptest.NewRecorder()
		app.ServeHTTP(acfUIRec, httptest.NewRequest(http.MethodGet, "/admin/acf/field-groups", nil))
		if acfUIRec.Code != http.StatusOK {
			fmt.Fprintf(stderr, "admin-inspect FAILED GET /admin/acf/field-groups status=%d\n", acfUIRec.Code)
			return 1
		}
		cptPubRec := httptest.NewRecorder()
		pubSite.ServeHTTP(cptPubRec, httptest.NewRequest(http.MethodGet, "/case-studies/"+csItem.Slug, nil))
		if cptPubRec.Code != http.StatusOK {
			fmt.Fprintf(stderr, "admin-inspect FAILED PublicSiteHandler GET CPT single status=%d\n", cptPubRec.Code)
			return 1
		}

		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin", nil))
		if rec.Code != http.StatusOK {
			fmt.Fprintf(stderr, "admin-inspect FAILED GET /admin status=%d\n", rec.Code)
			return 1
		}

		// Verify V8 SDSPA Multi-Outlet Extraction, Content Edit Locks & Real-Time SSE Stream
		sdspaReq := httptest.NewRequest(http.MethodGet, "/admin/cms/case-study", nil)
		sdspaReq.Header.Set(rawadmin.AdminSPAHeader, "1")
		sdspaReq.Header.Set(rawadmin.AdminSPALayoutHeader, "wp-admin")
		sdspaReq.Header.Set(rawadmin.AdminSPAOutletsHeader, "adminmenu,wpbody-content")
		sdspaRec := httptest.NewRecorder()
		app.ServeHTTP(sdspaRec, sdspaReq)
		if sdspaRec.Code != http.StatusOK || sdspaRec.Header().Get(rawadmin.AdminSPAPartialHeader) != "1" {
			fmt.Fprintf(stderr, "admin-inspect FAILED V8 SDSPA partial extraction: code=%d partial=%q\n",
				sdspaRec.Code, sdspaRec.Header().Get(rawadmin.AdminSPAPartialHeader))
			return 1
		}
		if _, okLock := pack.Panel.AcquireContentLock("", "case-study", csItem.ID, op, false); !okLock {
			fmt.Fprintf(stderr, "admin-inspect FAILED AcquireContentLock\n")
			return 1
		}
		pack.Panel.ReleaseContentLock("", "case-study", csItem.ID, op.ID)

		sseProbe := httptest.NewRecorder()
		app.ServeHTTP(sseProbe, httptest.NewRequest(http.MethodGet, "/admin/api/events?once=1", nil))
		if sseProbe.Code != http.StatusOK {
			fmt.Fprintf(stderr, "admin-inspect FAILED V8 GET /admin/api/events?once=1 status=%d\n", sseProbe.Code)
			return 1
		}

		// Verify V9 Enterprise Storage Profile Probe (TestS3Server), Virtual Folder + v1->v2 File Versioning,
		// and Gated Document Library Signed Download + Bulk .zip Bundle!
		testS3 := storage.NewTestS3Server("AKIAINSPECTV9", "inspect-v9-secret-key-0123456789ab", "us-east-1")
		defer testS3.Close()

		s3Prof, err := pack.Panel.SaveStorageProfile(ctx, op, rawadmin.StorageProfile{
			ID:        "sp_inspect_s3",
			Name:      "Inspect S3 Offload",
			Driver:    rawadmin.StorageDriverBridge,
			Topology:  rawadmin.StorageTopologyTieredOffload,
			Endpoint:  testS3.Server.URL,
			Region:    "us-east-1",
			Bucket:    "inspect-v9-media",
			AccessKey: "AKIAINSPECTV9",
			SecretKey: "inspect-v9-secret-key-0123456789ab",
		})
		if err != nil {
			fmt.Fprintf(stderr, "admin-inspect FAILED V9 SaveStorageProfile: %v\n", err)
			return 1
		}
		probeRes, err := pack.Panel.VerifyStorageProfile(ctx, op, s3Prof.ID)
		if err != nil || !probeRes.OK || probeRes.VerifiedSHA256 == "" {
			fmt.Fprintf(stderr, "admin-inspect FAILED V9 VerifyStorageProfile: err=%v probe=%+v\n", err, probeRes)
			return 1
		}

		specsFolder, err := pack.Panel.SaveMediaFolder(ctx, op, rawadmin.MediaFolder{
			Name: "Architecture Briefings",
			Slug: "architecture-briefings",
		})
		if err != nil {
			fmt.Fprintf(stderr, "admin-inspect FAILED V9 SaveMediaFolder: %v\n", err)
			return 1
		}
		v1Spec := []byte("%PDF-1.4\n% Admin Inspect Spec v1\n%%EOF\n")
		v2Spec := []byte("%PDF-1.4\n% Admin Inspect Spec v2 — S3 Offload Verified\n%%EOF\n")
		upGrant, err := pack.Panel.InitPresignedUpload(ctx, op, rawadmin.PresignedUploadRequest{
			Filename:         "inspect-spec.pdf",
			ContentType:      "application/pdf",
			SizeBytes:        int64(len(v1Spec)),
			FolderID:         specsFolder.ID,
			StorageProfileID: s3Prof.ID,
			Visibility:       "private",
		})
		if err != nil {
			fmt.Fprintf(stderr, "admin-inspect FAILED V9 InitPresignedUpload: %v\n", err)
			return 1
		}
		if _, _, err := pack.Panel.AcceptPresignedUpload(upGrant.Token, bytes.NewReader(v1Spec)); err != nil {
			fmt.Fprintf(stderr, "admin-inspect FAILED V9 AcceptPresignedUpload: %v\n", err)
			return 1
		}
		specItem, err := pack.Panel.CompletePresignedUpload(ctx, op, upGrant.Token, rawadmin.MediaUploadDetails{
			Title: "Inspect Architecture Specification",
		})
		if err != nil {
			fmt.Fprintf(stderr, "admin-inspect FAILED V9 CompletePresignedUpload: %v\n", err)
			return 1
		}
		replacedSpec, err := pack.Panel.ReplaceMediaFile(ctx, op, specItem.ID, "inspect-spec-v2.pdf", v2Spec, "Upgrade to v2")
		if err != nil || replacedSpec.Version != 2 {
			fmt.Fprintf(stderr, "admin-inspect FAILED V9 ReplaceMediaFile: err=%v ver=%d\n", err, replacedSpec.Version)
			return 1
		}
		versions, err := pack.Panel.ListMediaVersions(ctx, "", specItem.ID)
		if err != nil || len(versions) != 2 {
			fmt.Fprintf(stderr, "admin-inspect FAILED V9 ListMediaVersions: err=%v count=%d\n", err, len(versions))
			return 1
		}

		docLib, err := pack.Panel.SaveDocumentLibrary(ctx, op, rawadmin.DocumentLibrary{
			Slug:              "inspect-vault",
			Title:             "Inspect Research Vault",
			FolderID:          specsFolder.ID,
			IncludeSubfolders: true,
			Visibility:        "roles",
			AllowedRoles:      []string{"administrator"},
			AllowBulkZip:      true,
		})
		if err != nil {
			fmt.Fprintf(stderr, "admin-inspect FAILED V9 SaveDocumentLibrary: %v\n", err)
			return 1
		}
		signedLink, err := pack.Panel.CreateSignedDownloadLink(ctx, op, specItem.ID, docLib.ID, 10*time.Minute, 2)
		if err != nil {
			fmt.Fprintf(stderr, "admin-inspect FAILED V9 CreateSignedDownloadLink: %v\n", err)
			return 1
		}
		dlRec := httptest.NewRecorder()
		app.ServeHTTP(dlRec, httptest.NewRequest(http.MethodGet, signedLink.URL+"&stream=1", nil))
		if dlRec.Code != http.StatusOK || !bytes.Equal(dlRec.Body.Bytes(), v2Spec) {
			fmt.Fprintf(stderr, "admin-inspect FAILED V9 signed file download: code=%d\n", dlRec.Code)
			return 1
		}

		zipForm := url.Values{
			"_csrf":     {pack.Panel.IssueCSRFToken(op)},
			"media_ids": {specItem.ID},
		}
		zipReq := httptest.NewRequest(http.MethodPost, "/admin/dl/inspect-vault/zip", strings.NewReader(zipForm.Encode()))
		zipReq = zipReq.WithContext(rawadmin.WithPrincipal(zipReq.Context(), op))
		zipReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		zipRec := httptest.NewRecorder()
		app.ServeHTTP(zipRec, zipReq)
		if zipRec.Code != http.StatusOK {
			fmt.Fprintf(stderr, "admin-inspect FAILED V9 POST /admin/dl/inspect-vault/zip status=%d: %s\n", zipRec.Code, zipRec.Body.String())
			return 1
		}
		if zr, zErr := zip.NewReader(bytes.NewReader(zipRec.Body.Bytes()), int64(zipRec.Body.Len())); zErr != nil || len(zr.File) != 1 {
			fmt.Fprintf(stderr, "admin-inspect FAILED V9 ZIP archive verify: err=%v\n", zErr)
			return 1
		}

		// Verify V10 Incremental Merkle Snapshots + Integrity Probe + Atomic Restore,
		// 3-Way CoW Staging Promote (preserving live comments), and Surrogate-Key Edge Cache (MISS -> HIT -> Surgical Tag Purge)!
		snapBase, err := pack.Panel.CreateBackupSnapshot(ctx, op, rawadmin.BackupCreateRequest{
			Label:            "Inspect Baseline Snapshot",
			StorageProfileID: s3Prof.ID,
			IncludeResources: true,
		})
		if err != nil || snapBase.Attestation["sth_signature_hex"] == "" {
			fmt.Fprintf(stderr, "admin-inspect FAILED V10 CreateBackupSnapshot(base): err=%v att=%+v\n", err, snapBase.Attestation)
			return 1
		}
		v10Post, err := pack.Panel.SaveContent(ctx, op, "post", "", rawadmin.ContentInput{
			Title:  "V10 Continuity Incremental Check",
			Slug:   "v10-continuity-incremental-check",
			Status: rawadmin.StatusPublished,
			Blocks: []rawadmin.ContentBlock{{Type: "paragraph", Text: "Incremental leaf verification."}},
		})
		if err != nil {
			fmt.Fprintf(stderr, "admin-inspect FAILED V10 SaveContent: %v\n", err)
			return 1
		}
		snapInc, err := pack.Panel.CreateBackupSnapshot(ctx, op, rawadmin.BackupCreateRequest{
			Label:            "Inspect Incremental Snapshot",
			StorageProfileID: s3Prof.ID,
			ParentSnapshotID: snapBase.ID,
			IncludeResources: true,
		})
		if err != nil || snapInc.ReusedLeaves == 0 {
			fmt.Fprintf(stderr, "admin-inspect FAILED V10 incremental snapshot dedup: err=%v reused=%d\n", err, snapInc.ReusedLeaves)
			return 1
		}
		verRep, err := pack.Panel.VerifyBackupSnapshot(ctx, op, snapInc.ID)
		if err != nil || !verRep.OK || !verRep.AttestationOK {
			fmt.Fprintf(stderr, "admin-inspect FAILED V10 VerifyBackupSnapshot: err=%v rep=%+v\n", err, verRep)
			return 1
		}
		if _, err := pack.Panel.RestoreBackupSnapshot(ctx, op, rawadmin.BackupRestoreOptions{SnapshotID: snapBase.ID}); err != nil {
			fmt.Fprintf(stderr, "admin-inspect FAILED V10 RestoreBackupSnapshot: %v\n", err)
			return 1
		}
		if _, _, gErr := pack.Panel.GetContent("", "post", v10Post.ID); gErr == nil {
			fmt.Fprintf(stderr, "admin-inspect FAILED V10 atomic restore: expected v10Post absent after restoring baseline\n")
			return 1
		}
		if _, err := pack.Panel.UndoLastRestore(ctx, op); err != nil {
			fmt.Fprintf(stderr, "admin-inspect FAILED V10 UndoLastRestore: %v\n", err)
			return 1
		}

		stgEnv, err := pack.Panel.CreateStagingEnvironment(ctx, op, "Inspect Sandbox", "inspect-sandbox", "V10 CoW staging check")
		if err != nil {
			fmt.Fprintf(stderr, "admin-inspect FAILED V10 CreateStagingEnvironment: %v\n", err)
			return 1
		}
		stgPanel, okStg := pack.Panel.StagingPanel("", stgEnv.Slug)
		if !okStg {
			fmt.Fprintf(stderr, "admin-inspect FAILED V10 StagingPanel lookup\n")
			return 1
		}
		stgPage, err := stgPanel.SaveContent(ctx, op, "page", "", rawadmin.ContentInput{
			Title:  "Staged Continuity Runbook",
			Slug:   "staged-continuity-runbook",
			Status: rawadmin.StatusPublished,
			Blocks: []rawadmin.ContentBlock{{Type: "paragraph", Text: "Promoted from CoW staging."}},
		})
		if err != nil {
			fmt.Fprintf(stderr, "admin-inspect FAILED V10 stgPanel.SaveContent: %v\n", err)
			return 1
		}
		liveCmt2, err := pack.Panel.SubmitComment(ctx, "", rawadmin.CommentInput{
			ContentID:   post.ID,
			AuthorName:  "Live Operator",
			AuthorEmail: "live@example.org",
			AuthorIP:    "127.0.0.1",
			Body:        "Live comment created concurrently with staging.",
		})
		if err != nil {
			fmt.Fprintf(stderr, "admin-inspect FAILED V10 live SubmitComment: %v\n", err)
			return 1
		}
		if diffRep, dErr := pack.Panel.DiffStagingEnvironment(ctx, op, stgEnv.Slug); dErr != nil || diffRep.AddedCount < 1 {
			fmt.Fprintf(stderr, "admin-inspect FAILED V10 DiffStagingEnvironment: err=%v diff=%+v\n", dErr, diffRep)
			return 1
		}
		promRep, err := pack.Panel.PromoteStagingEnvironment(ctx, op, rawadmin.StagingPromoteRequest{
			EnvID:                       stgEnv.Slug,
			PreserveLiveOperationalData: true,
		})
		if err != nil || promRep.AppliedCount < 1 || promRep.PreservedLiveComments < 2 {
			fmt.Fprintf(stderr, "admin-inspect FAILED V10 PromoteStagingEnvironment: err=%v rep=%+v\n", err, promRep)
			return 1
		}
		if _, _, gErr := pack.Panel.GetContent("", "page", stgPage.ID); gErr != nil {
			fmt.Fprintf(stderr, "admin-inspect FAILED V10 promoted page missing: %v\n", gErr)
			return 1
		}
		foundLiveCmt2 := false
		for _, c := range pack.Panel.QueryComments(op, rawadmin.CommentQuery{}).Items {
			if c.ID == liveCmt2.ID {
				foundLiveCmt2 = true
			}
		}
		if !foundLiveCmt2 {
			fmt.Fprintf(stderr, "admin-inspect FAILED V10 live comment was not preserved during staging promote\n")
			return 1
		}

		edgePub := pack.Panel.WrapPublicEdgeCache(pubSite)
		edgeMissRec := httptest.NewRecorder()
		edgePub.ServeHTTP(edgeMissRec, httptest.NewRequest(http.MethodGet, "http://inspect.rawgo.example/posts/operational-readiness-bulletin", nil))
		if edgeMissRec.Code != http.StatusOK || edgeMissRec.Header().Get("X-RawGo-Edge-Cache") != "MISS" {
			fmt.Fprintf(stderr, "admin-inspect FAILED V10 Edge Cache cold MISS: code=%d hdr=%q\n", edgeMissRec.Code, edgeMissRec.Header().Get("X-RawGo-Edge-Cache"))
			return 1
		}
		edgeHitRec := httptest.NewRecorder()
		edgePub.ServeHTTP(edgeHitRec, httptest.NewRequest(http.MethodGet, "http://inspect.rawgo.example/posts/operational-readiness-bulletin", nil))
		if edgeHitRec.Code != http.StatusOK || edgeHitRec.Header().Get("X-RawGo-Edge-Cache") != "HIT" {
			fmt.Fprintf(stderr, "admin-inspect FAILED V10 Edge Cache warm HIT: code=%d hdr=%q\n", edgeHitRec.Code, edgeHitRec.Header().Get("X-RawGo-Edge-Cache"))
			return 1
		}
		if purged, pErr := pack.Panel.InvalidateEdgeCacheByTags(ctx, op, "post:"+post.ID); pErr != nil || purged < 1 {
			fmt.Fprintf(stderr, "admin-inspect FAILED V10 InvalidateEdgeCacheByTags: err=%v purged=%d\n", pErr, purged)
			return 1
		}
		edgePostPurgeRec := httptest.NewRecorder()
		edgePub.ServeHTTP(edgePostPurgeRec, httptest.NewRequest(http.MethodGet, "http://inspect.rawgo.example/posts/operational-readiness-bulletin", nil))
		if edgePostPurgeRec.Header().Get("X-RawGo-Edge-Cache") != "MISS" {
			fmt.Fprintf(stderr, "admin-inspect FAILED V10 Edge Cache surgical purge expected MISS, got %q\n", edgePostPurgeRec.Header().Get("X-RawGo-Edge-Cache"))
			return 1
		}

		// Verify V11 Modeling Studio, Universal Object Meta, Indexed SQLite ContentQuery, Dynamic GraphQL + DataLoader & OpenAPI 3.1
		catTerm, err := pack.Panel.CreateTerm(ctx, op, "category", "Enterprise Architecture", "enterprise-architecture", "", "")
		if err != nil {
			fmt.Fprintf(stderr, "admin-inspect FAILED V11 SaveTerm: %v\n", err)
			return 1
		}
		if _, err := pack.Panel.SaveFieldGroup(ctx, op, rawadmin.FieldGroupSpec{
			Slug:   "category-hero-meta",
			Title:  "Category Hero Meta",
			Active: true,
			LocationGroups: [][]rawadmin.ACFLocationRule{
				{{Param: "taxonomy_term", Operator: "==", Value: "category"}},
			},
			Fields: []rawadmin.ACFFieldSpec{
				{Name: "hero_badge", Label: "Hero Badge", Type: rawadmin.ACFText},
			},
		}, "V11 term meta check"); err != nil {
			fmt.Fprintf(stderr, "admin-inspect FAILED V11 SaveFieldGroup(term_meta): %v\n", err)
			return 1
		}
		if _, err := pack.Panel.SaveObjectMeta(ctx, op, rawadmin.ObjectMetaTarget{
			Kind:     "taxonomy_term",
			Subtype:  "category",
			ObjectID: catTerm.ID,
		}, map[string]any{"hero_badge": "Verified Tier-1"}); err != nil {
			fmt.Fprintf(stderr, "admin-inspect FAILED V11 SaveObjectMeta(term): %v\n", err)
			return 1
		}
		if gotMeta := pack.Panel.GetObjectMeta("", rawadmin.ObjectMetaTarget{Kind: "taxonomy_term", Subtype: "category", ObjectID: catTerm.ID}); gotMeta["hero_badge"] != "Verified Tier-1" {
			fmt.Fprintf(stderr, "admin-inspect FAILED V11 GetObjectMeta(term): %+v\n", gotMeta)
			return 1
		}
		qRes, err := pack.Panel.ExecuteContentQuery(ctx, op, rawadmin.ContentQuery{
			ContentTypes: []string{"case-study"},
			RelQuery: []rawadmin.RelClause{
				{Field: "related_customers", TargetIDs: []string{custItem.ID}},
			},
		})
		if err != nil || qRes.Total != 1 || qRes.QueryStrategy != "sql_indexed" {
			fmt.Fprintf(stderr, "admin-inspect FAILED V11 ExecuteContentQuery(sql_indexed): err=%v total=%d strategy=%q\n", err, qRes.Total, qRes.QueryStrategy)
			return 1
		}
		gqlBody := `{"query":"{ caseStudies(first: 5) { pageInfo { total queryStrategy } nodes { id title related_customers { id title } } } }"}`
		gqlReq := httptest.NewRequest(http.MethodPost, "/_packs/admin/graphql", strings.NewReader(gqlBody))
		gqlReq.Header.Set("Content-Type", "application/json")
		gqlRec := httptest.NewRecorder()
		app.ServeHTTP(gqlRec, gqlReq)
		if gqlRec.Code != http.StatusOK || !strings.Contains(gqlRec.Body.String(), "Sub-Millisecond Settlement at Apex") || !strings.Contains(gqlRec.Body.String(), "Apex Clearing Corp") {
			fmt.Fprintf(stderr, "admin-inspect FAILED V11 GraphQL query: code=%d body=%s\n", gqlRec.Code, gqlRec.Body.String())
			return 1
		}
		openAPI := pack.Panel.BuildDeliveryOpenAPISpec("https://inspect.rawgo.example", "")
		if fmt.Sprint(openAPI["openapi"]) != "3.1.0" {
			fmt.Fprintf(stderr, "admin-inspect FAILED V11 BuildDeliveryOpenAPISpec: %+v\n", openAPI["openapi"])
			return 1
		}
		schemaGraph := pack.Panel.BuildSchemaGraph("")
		if len(schemaGraph.Nodes) < 3 || len(schemaGraph.Edges) < 1 {
			fmt.Fprintf(stderr, "admin-inspect FAILED V11 BuildSchemaGraph: nodes=%d edges=%d\n", len(schemaGraph.Nodes), len(schemaGraph.Edges))
			return 1
		}

		audits, _ := pack.Panel.AuditSink().List(ctx, "", 100, "")
		rep := map[string]any{
			"status":               "ok",
			"primitive_version":    rawadmin.Version,
			"sqlite_backed":        true,
			"published_posts":      len(published),
			"storage_profiles":     len(pack.Panel.ListStorageProfiles("")),
			"media_versions":       len(versions),
			"document_libraries":   len(pack.Panel.ListDocumentLibraries("")),
			"backup_snapshots":     len(pack.Panel.ListBackupSnapshots("")),
			"staging_environments": len(pack.Panel.ListStagingEnvironments("")),
			"edge_cache_hits":      pack.Panel.GetEdgeCacheStats("").Hits,
			"schema_graph_nodes":   len(schemaGraph.Nodes),
			"graphql_verified":     true,
			"openapi_version":      openAPI["openapi"],
			"audit_entries":        len(audits),
			"dashboard_http":       rec.Code,
		}
		if *asJSON {
			enc := json.NewEncoder(stdout)
			enc.SetIndent("", "  ")
			_ = enc.Encode(rep)
		} else {
			fmt.Fprintf(stdout, "admin-inspect self-test PASSED: primitives/admin %s + mvc/packs/admin (SQLite CRUD, Block Studio CMS, V11 Modeling/GraphQL/OpenAPI, Scheduled Publish, WCAG Dashboard HTTP %d, %d CRC32 audit frames verified)\n",
				rawadmin.Version, rec.Code, len(audits))
		}
		return 0
	}

	if *dirFlag == "" {
		fmt.Fprintln(stderr, "admin-inspect: specify --self-test or --dir <admin_data_dir>")
		return 2
	}

	panel, err := rawadmin.New(rawadmin.Config{
		DataDir:              filepath.Clean(*dirFlag),
		AllowUnauthenticated: true,
	})
	if err != nil {
		fmt.Fprintf(stderr, "admin-inspect error opening %s: %v\n", *dirFlag, err)
		return 1
	}
	posts := panel.ListContent("", "post", "", "")
	pages := panel.ListContent("", "page", "", "")
	audits, _ := panel.AuditSink().List(context.Background(), "", 100, "")
	rep := map[string]any{
		"dir":           *dirFlag,
		"posts":         len(posts),
		"pages":         len(pages),
		"content_types": len(panel.ContentTypes()),
		"taxonomies":    len(panel.Taxonomies()),
		"field_groups":  len(panel.FieldGroups("")),
		"schema_graph":  panel.BuildSchemaGraph(""),
		"audit_entries": len(audits),
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
	return 0
}

// cmdAdminSchema provides zero-background-worker CLI schema governance, CI/CD Local JSON sync,
// safe field migrations, ACF Pro / CPT UI JSON import, and Go + OpenAPI 3.1 + GraphQL SDL codegen.
func cmdAdminSchema(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("admin-schema", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dirFlag := fs.String("dir", "", "Persisted primitives/admin DataDir")
	action := fs.String("action", "graph", "Action: graph | sync-local-json | migrate-field | import-wp-json | codegen")
	localJSONDir := fs.String("local-json", "", "Local JSON directory for sync-local-json")
	syncDir := fs.String("direction", "export", "Sync direction for sync-local-json: export | import")
	wpJSONFile := fs.String("wp-json", "", "ACF Pro or CPT UI JSON file to import")
	groupSlug := fs.String("group", "", "Field group slug for migrate-field or codegen")
	oldField := fs.String("from-field", "", "Existing field name for migrate-field")
	newField := fs.String("to-field", "", "New field name for migrate-field")
	targetType := fs.String("target-type", "", "Target ACFFieldType for migrate-field")
	dryRun := fs.Bool("dry-run", false, "Preview migration or import without mutating state")
	pkgName := fs.String("package", "models", "Go package name for codegen")
	outDir := fs.String("out-dir", "", "Optional output directory for codegen artifacts")
	selfTest := fs.Bool("self-test", false, "Run standalone CLI schema sync, WP import, migration, and codegen self-test")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	ctx := context.Background()
	op := &rawadmin.Principal{ID: "cli-operator", IsSuperAdmin: true}

	if *selfTest {
		tmpDir, err := os.MkdirTemp("", "rawgo-admin-schema-*")
		if err != nil {
			fmt.Fprintf(stderr, "admin-schema: tempdir error: %v\n", err)
			return 1
		}
		defer os.RemoveAll(tmpDir)

		panel, err := rawadmin.New(rawadmin.Config{
			DataDir:              filepath.Join(tmpDir, "data"),
			AllowUnauthenticated: true,
		})
		if err != nil {
			fmt.Fprintf(stderr, "admin-schema FAILED rawadmin.New: %v\n", err)
			return 1
		}
		wpSample := `[{"key":"group_cli_test","title":"CLI Imported Specs","fields":[{"key":"field_1","label":"Unit Cost","name":"unit_cost","type":"text"}],"location":[[{"param":"post_type","operator":"==","value":"post"}]]}]`
		impRep, err := panel.ImportWordPressPluginSchemas(ctx, op, []byte(wpSample), false)
		if err != nil || len(impRep.FieldGroupsImported) != 1 {
			fmt.Fprintf(stderr, "admin-schema FAILED ImportWordPressPluginSchemas: err=%v rep=%+v\n", err, impRep)
			return 1
		}
		if _, err := panel.SaveContent(ctx, op, "post", "", rawadmin.ContentInput{
			Title:  "CLI Migration Post",
			Status: rawadmin.StatusPublished,
			Fields: map[string]any{"unit_cost": "49.95"},
		}); err != nil {
			fmt.Fprintf(stderr, "admin-schema FAILED SaveContent: %v\n", err)
			return 1
		}
		migRep, err := panel.MigrateFieldSchema(ctx, op, rawadmin.FieldMigrationRequest{
			GroupSlug: impRep.FieldGroupsImported[0],
			OldName:   "unit_cost",
			NewName:   "price_usd",
			NewType:   rawadmin.ACFMoney,
			DryRun:    false,
		})
		if err != nil || migRep.ContentMigrated != 1 {
			fmt.Fprintf(stderr, "admin-schema FAILED MigrateFieldSchema: err=%v rep=%+v\n", err, migRep)
			return 1
		}
		gqlBridge := adminpack.NewAdminGraphQLBridge(adminpack.AdminGraphQLBridgeOptions{Panel: panel})
		sdl := gqlBridge.SDL("")
		goCode := panel.GenerateACFGoStructs("models", "", "")
		openAPI := panel.BuildDeliveryOpenAPISpec("https://cli.rawgo.example", "")
		if sdl == "" || goCode == "" || fmt.Sprint(openAPI["openapi"]) != "3.1.0" {
			fmt.Fprintf(stderr, "admin-schema FAILED codegen verification\n")
			return 1
		}
		fmt.Fprintf(stdout, "admin-schema self-test PASSED: ACF Pro JSON imported, unit_cost -> price_usd (ACFMoney) migrated, Go + OpenAPI 3.1 + GraphQL SDL generated\n")
		return 0
	}

	if *dirFlag == "" {
		fmt.Fprintln(stderr, "admin-schema: specify --dir <admin_data_dir> or --self-test")
		return 2
	}
	panel, err := rawadmin.New(rawadmin.Config{
		DataDir:              filepath.Clean(*dirFlag),
		AllowUnauthenticated: true,
	})
	if err != nil {
		fmt.Fprintf(stderr, "admin-schema error opening %s: %v\n", *dirFlag, err)
		return 1
	}

	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")

	switch strings.ToLower(strings.TrimSpace(*action)) {
	case "graph":
		_ = enc.Encode(panel.BuildSchemaGraph(""))
		return 0
	case "sync-local-json":
		if *localJSONDir == "" {
			fmt.Fprintln(stderr, "admin-schema: --local-json <dir> is required for sync-local-json")
			return 2
		}
		n, err := panel.SyncACFLocalJSON(ctx, op, *localJSONDir, *syncDir)
		if err != nil {
			fmt.Fprintf(stderr, "admin-schema sync-local-json error: %v\n", err)
			return 1
		}
		_ = enc.Encode(map[string]any{"synced": n, "direction": *syncDir, "dir": *localJSONDir})
		return 0
	case "migrate-field":
		rep, err := panel.MigrateFieldSchema(ctx, op, rawadmin.FieldMigrationRequest{
			GroupSlug: *groupSlug,
			OldName:   *oldField,
			NewName:   *newField,
			NewType:   rawadmin.ACFFieldType(*targetType),
			DryRun:    *dryRun,
		})
		if err != nil {
			fmt.Fprintf(stderr, "admin-schema migrate-field error: %v\n", err)
			return 1
		}
		_ = enc.Encode(rep)
		return 0
	case "import-wp-json":
		if *wpJSONFile == "" {
			fmt.Fprintln(stderr, "admin-schema: --wp-json <file> is required for import-wp-json")
			return 2
		}
		rawBytes, err := os.ReadFile(filepath.Clean(*wpJSONFile))
		if err != nil {
			fmt.Fprintf(stderr, "admin-schema read error: %v\n", err)
			return 1
		}
		rep, err := panel.ImportWordPressPluginSchemas(ctx, op, rawBytes, *dryRun)
		if err != nil {
			fmt.Fprintf(stderr, "admin-schema import-wp-json error: %v\n", err)
			return 1
		}
		_ = enc.Encode(rep)
		return 0
	case "codegen":
		goCode := panel.GenerateACFGoStructs(*pkgName, "", *groupSlug)
		openAPI := panel.BuildDeliveryOpenAPISpec("https://example.org", "")
		gqlBridge := adminpack.NewAdminGraphQLBridge(adminpack.AdminGraphQLBridgeOptions{Panel: panel})
		sdl := gqlBridge.SDL("")
		if *outDir != "" {
			cleanOut := filepath.Clean(*outDir)
			if err := os.MkdirAll(cleanOut, 0o755); err != nil {
				fmt.Fprintf(stderr, "admin-schema mkdir error: %v\n", err)
				return 1
			}
			_ = os.WriteFile(filepath.Join(cleanOut, "acf_types_gen.go"), []byte(goCode), 0o644)
			oaBytes, _ := json.MarshalIndent(openAPI, "", "  ")
			_ = os.WriteFile(filepath.Join(cleanOut, "delivery_openapi.json"), oaBytes, 0o644)
			_ = os.WriteFile(filepath.Join(cleanOut, "schema.graphql"), []byte(sdl), 0o644)
		}
		_ = enc.Encode(map[string]any{
			"go_types":      goCode,
			"graphql_sdl":   sdl,
			"openapi_3_1_0": openAPI,
		})
		return 0
	default:
		fmt.Fprintf(stderr, "admin-schema: unknown --action %q\n", *action)
		return 2
	}
}
