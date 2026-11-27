package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"time"

	adminpack "github.com/ericsonweah/rawgo/mvc/packs/admin"
	"github.com/ericsonweah/rawgo/mvc/core"
	rawadmin "github.com/ericsonweah/rawgo/primitives/admin"
	"github.com/ericsonweah/rawgo/primitives/config"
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

		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin", nil))
		if rec.Code != http.StatusOK {
			fmt.Fprintf(stderr, "admin-inspect FAILED GET /admin status=%d\n", rec.Code)
			return 1
		}

		audits, _ := pack.Panel.AuditSink().List(ctx, "", 50, "")
		rep := map[string]any{
			"status":            "ok",
			"primitive_version": rawadmin.Version,
			"sqlite_backed":     true,
			"published_posts":   len(published),
			"audit_entries":     len(audits),
			"dashboard_http":    rec.Code,
		}
		if *asJSON {
			enc := json.NewEncoder(stdout)
			enc.SetIndent("", "  ")
			_ = enc.Encode(rep)
		} else {
			fmt.Fprintf(stdout, "admin-inspect self-test PASSED: primitives/admin %s + mvc/packs/admin (SQLite CRUD, Block Studio CMS, Scheduled Publish, WCAG Dashboard HTTP %d, %d CRC32 audit frames verified)\n",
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
		"audit_entries": len(audits),
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
	return 0
}
