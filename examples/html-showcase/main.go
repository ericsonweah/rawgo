package main

import (
	"context"
	"fmt"
	"html/template"
	"net/http"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/html"
)

// DeploymentRecord represents a row in the server-rendered deployment table.
type DeploymentRecord struct {
	ID          string
	Service     string
	Environment string
	Status      string
	OwnerEmail  string
}

var legacyFooterTmpl = template.Must(template.New("footer").Funcs(html.TemplateFuncs()).Parse(
	`<footer class="site-footer"><p>Rendered via <code>html/template</code> + {{renderHTML .Badge}}</p></footer>`,
))

// StatusBadge is a reusable functional HTML component with explicit inputs and no global registry.
func StatusBadge(status string) html.Node {
	normalized := strings.ToLower(strings.TrimSpace(status))
	return html.Span(
		html.Class("badge"),
		html.ClassMap(map[string]bool{
			"badge-healthy": normalized == "healthy",
			"badge-warning": normalized == "degraded",
			"badge-failed":  normalized == "failed",
		}),
		html.Data("status", normalized),
		html.Text(status),
	)
}

// BuildDashboardDocument constructs a complete HTML5 document combining layout, landmarks,
// accessible forms, data tables, sanitized rich-text notes, and html/template interoperability.
func BuildDashboardDocument(records []DeploymentRecord, formValues map[string]string, fieldErrors map[string][]string, releaseNotesHTML string) html.Node {
	cleanNotes, _ := html.SanitizeFragment(releaseNotesHTML)

	return html.Document(
		html.DocumentConfig{
			Lang:        "en",
			Title:       "RawGo HTML Showcase — Deployments & Incident Form",
			Description: "Standalone ordinary-Go demonstration of rawgo-html.",
			CSPNonce:    "showcase-nonce-1",
			InlineCSS:   `body { font-family: system-ui, sans-serif; margin: 2rem; } .badge-healthy { color: #0a6b2d; } .field-error { color: #b91c1c; }`,
			JSONState: map[string]any{
				"recordCount": len(records),
				"feature":     "rawgo-html-v0.1.0",
			},
		},
		html.Header(
			html.Class("site-header"),
			html.Breadcrumbs("Breadcrumb", []html.BreadcrumbItem{
				{Label: "Home", Href: "/"},
				{Label: "Operations", Href: "/ops"},
				{Label: "Deployments", Current: true},
			}),
			html.H1(html.Text("Service Deployments")),
		),
		html.Main(
			html.ID("main-content"),
			html.AlertBanner("info", "Cluster Status", "All regional control planes are online."),
			html.Card(
				"Active Deployments",
				html.RenderDataTable(html.DataTableConfig[DeploymentRecord]{
					ID:      "deployments-table",
					Caption: "Production and staging service deployments",
					Rows:    records,
					Columns: []html.TableColumn[DeploymentRecord]{
						{
							Header: "Service",
							Cell: func(r DeploymentRecord, _ int) html.Item {
								return html.Code(html.Text(r.Service))
							},
						},
						{
							Header: "Environment",
							Cell: func(r DeploymentRecord, _ int) html.Item {
								return html.Text(r.Environment)
							},
						},
						{
							Header: "Status",
							Cell: func(r DeploymentRecord, _ int) html.Item {
								return StatusBadge(r.Status)
							},
						},
						{
							Header: "Owner",
							Cell: func(r DeploymentRecord, _ int) html.Item {
								return html.A(html.Href("mailto:"+r.OwnerEmail), html.Text(r.OwnerEmail))
							},
						},
					},
				}),
			),
			html.Card(
				"Sanitized Release Notes",
				html.Div(html.Class("release-notes"), html.RawHTML(cleanNotes)),
			),
			html.Card(
				"Register Deployment",
				html.ErrorSummary("Please fix the highlighted errors before continuing", fieldErrors, "service", "owner_email", "environment"),
				html.Form(
					html.Method("POST"),
					html.Action("/deployments"),
					html.Novalidate(true),
					html.CSRFInput("csrf-demo-token-123"),
					html.FormField(html.FieldConfig{
						Name:        "service",
						Label:       "Service Name",
						Value:       formValues["service"],
						Placeholder: "e.g. edge-proxy",
						Required:    true,
						HelpText:    "Lowercase ASCII service identifier.",
						Errors:      fieldErrors["service"],
					}),
					html.FormField(html.FieldConfig{
						Name:         "owner_email",
						Label:        "Owner Email",
						Type:         "email",
						Value:        formValues["owner_email"],
						Autocomplete: "email",
						Required:     true,
						HelpText:     "On-call notification address.",
						Errors:       fieldErrors["owner_email"],
					}),
					html.SelectField(
						html.FieldConfig{
							Name:     "environment",
							Label:    "Target Environment",
							Value:    formValues["environment"],
							Required: true,
							Errors:   fieldErrors["environment"],
						},
						[]html.SelectOption{
							{Value: "production", Label: "Production"},
							{Value: "staging", Label: "Staging"},
							{Value: "dev", Label: "Development"},
						},
					),
					html.Button(html.Type("submit"), html.Class("btn-primary"), html.Text("Deploy Service")),
				),
			),
		),
		html.ExecuteTemplate(legacyFooterTmpl, "footer", map[string]any{
			"Badge": html.Strong(html.Text("rawgo-html v0.1.0")),
		}),
	)
}

// NewShowcaseHandler returns an ordinary net/http handler serving full documents and partial table-row fragments.
func NewShowcaseHandler() http.Handler {
	records := []DeploymentRecord{
		{ID: "dep-1", Service: "rawgo-proxy", Environment: "production", Status: "Healthy", OwnerEmail: "netops@example.com"},
		{ID: "dep-2", Service: "rawgo-auth", Environment: "staging", Status: "Degraded", OwnerEmail: "secops@example.com"},
	}

	mux := http.NewServeMux()

	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		doc := BuildDashboardDocument(
			records,
			map[string]string{"environment": "production"},
			nil,
			`<p>Release <strong>v0.1.0</strong> deployed cleanly. <script>alert("xss")</script><a href="https://example.com/changelog">View Changelog</a></p>`,
		)
		_ = html.WriteHTTP(r.Context(), w, http.StatusOK, doc)
	})

	mux.HandleFunc("POST /deployments", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		values := map[string]string{
			"service":     strings.TrimSpace(r.FormValue("service")),
			"owner_email": strings.TrimSpace(r.FormValue("owner_email")),
			"environment": strings.TrimSpace(r.FormValue("environment")),
		}
		errs := make(map[string][]string)
		if values["service"] == "" {
			errs["service"] = []string{"Service Name is required."}
		}
		if !strings.Contains(values["owner_email"], "@") {
			errs["owner_email"] = []string{"Enter a valid Owner Email address."}
		}
		if values["environment"] == "" {
			errs["environment"] = []string{"Select a Target Environment."}
		}

		if len(errs) > 0 {
			doc := BuildDashboardDocument(records, values, errs, `<p>Please correct validation errors.</p>`)
			_ = html.WriteHTTP(r.Context(), w, http.StatusUnprocessableEntity, doc)
			return
		}

		row := DeploymentRecord{
			ID:          fmt.Sprintf("dep-%d", len(records)+1),
			Service:     values["service"],
			Environment: values["environment"],
			Status:      "Healthy",
			OwnerEmail:  values["owner_email"],
		}
		all := append([]DeploymentRecord{}, records...)
		all = append(all, row)
		doc := BuildDashboardDocument(all, map[string]string{"environment": "production"}, nil, `<p>Deployment registered.</p>`)
		_ = html.WriteHTTP(r.Context(), w, http.StatusCreated, doc)
	})

	// Partial fragment endpoint returning a validated <tr> row for ContextTableSection
	mux.HandleFunc("GET /fragments/row", func(w http.ResponseWriter, r *http.Request) {
		rowNode := html.Tr(
			html.ID("dep-partial-3"),
			html.Td(html.Code(html.Text("rawgo-html"))),
			html.Td(html.Text("production")),
			html.Td(StatusBadge("Healthy")),
			html.Td(html.A(html.Href("mailto:web@example.com"), html.Text("web@example.com"))),
		)
		_ = html.WriteHTTP(r.Context(), w, http.StatusOK, rowNode, html.RenderOptions{
			FragmentContext:       html.ContextTableSection,
			StrictFragmentContext: true,
		})
	})

	return mux
}

func main() {
	doc := BuildDashboardDocument(
		[]DeploymentRecord{
			{ID: "dep-1", Service: "rawgo-proxy", Environment: "production", Status: "Healthy", OwnerEmail: "netops@example.com"},
		},
		map[string]string{"service": "edge-gw", "owner_email": "invalid-email", "environment": "staging"},
		map[string][]string{"owner_email": {"Enter a valid Owner Email address."}},
		`<p>Rich text with <b>bold</b> and stripped <script>evil()</script> script.</p>`,
	)
	rendered, err := html.RenderString(context.Background(), doc)
	if err != nil {
		panic(err)
	}
	fmt.Printf("rawgo-html showcase rendered %d bytes cleanly.\n", len(rendered))
}
