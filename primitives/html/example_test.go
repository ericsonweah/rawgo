package html_test

import (
	"context"
	"fmt"
	"html/template"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/html"
)

func ExampleDocument() {
	doc := html.Document(
		html.DocumentConfig{
			Lang:        "en",
			Title:       "RawGo HTML",
			Description: "Zero-dependency programmatic HTML5 construction.",
		},
		html.Main(
			html.Class("container"),
			html.H1(html.Text("Hello, RawGo!")),
			html.P(html.Text("Safe & deterministic server-rendered HTML.")),
		),
	)

	out, err := html.RenderString(context.Background(), doc)
	if err != nil {
		panic(err)
	}
	fmt.Println(out)
	// Output:
	// <!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>RawGo HTML</title><meta name="description" content="Zero-dependency programmatic HTML5 construction."></head><body><main class="container"><h1>Hello, RawGo!</h1><p>Safe &amp; deterministic server-rendered HTML.</p></main></body></html>
}

func ExampleFormField() {
	field := html.FormField(html.FieldConfig{
		ID:       "user-email",
		Name:     "email",
		Label:    "Email Address",
		Type:     "email",
		Value:    "not-an-email",
		Required: true,
		HelpText: "Used for security notifications.",
		Errors:   []string{"Please enter a valid email address."},
	})

	out, _ := html.RenderString(context.Background(), field)
	fmt.Println(strings.Contains(out, `aria-invalid="true"`))
	fmt.Println(strings.Contains(out, `aria-describedby="user-email-help user-email-error"`))
	// Output:
	// true
	// true
}

func ExampleRenderDataTable() {
	type Service struct {
		Name   string
		Region string
	}
	services := []Service{
		{Name: "auth-api", Region: "us-east"},
		{Name: "billing-worker", Region: "eu-west"},
	}

	table := html.RenderDataTable(html.DataTableConfig[Service]{
		Caption: "Active Services",
		Rows:    services,
		Columns: []html.TableColumn[Service]{
			{Header: "Service", Cell: func(s Service, _ int) html.Item { return html.Code(html.Text(s.Name)) }},
			{Header: "Region", Cell: func(s Service, _ int) html.Item { return html.Text(s.Region) }},
		},
	})

	out, _ := html.RenderString(context.Background(), table)
	fmt.Println(strings.Contains(out, "<caption>Active Services</caption>"))
	fmt.Println(strings.Contains(out, "<td><code>auth-api</code></td><td>us-east</td>"))
	// Output:
	// true
	// true
}

func ExampleExecuteTemplate() {
	tmpl := template.Must(template.New("banner").Parse(`<div class="banner">Welcome, {{.Name}}!</div>`))
	card := html.Section(
		html.Class("panel"),
		html.ExecuteTemplate(tmpl, "banner", map[string]string{"Name": "Ada <Admin>"}),
	)

	out, _ := html.RenderString(context.Background(), card)
	fmt.Println(out)
	// Output:
	// <section class="panel"><div class="banner">Welcome, Ada &lt;Admin&gt;!</div></section>
}

func ExampleSanitizeFragment() {
	dirty := `<p>Hello <b>World</b>!<script>alert(1)</script><a href="javascript:evil()" onclick="steal()">Link</a></p>`
	clean, err := html.SanitizeFragment(dirty)
	if err != nil {
		panic(err)
	}
	out, _ := html.RenderString(context.Background(), html.RawHTML(clean))
	fmt.Println(out)
	// Output:
	// <p>Hello <b>World</b>!<a rel="noopener noreferrer">Link</a></p>
}
