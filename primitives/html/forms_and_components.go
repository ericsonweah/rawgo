package html

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// ============================================================================
// Form & Table Element Primitives
// ============================================================================

func Form(items ...Item) Node     { return El("form", items...) }
func Fieldset(items ...Item) Node { return El("fieldset", items...) }
func Legend(items ...Item) Node   { return El("legend", items...) }
func Label(items ...Item) Node    { return El("label", items...) }
func Input(items ...Item) Node    { return El("input", items...) }
func Select(items ...Item) Node   { return El("select", items...) }
func Optgroup(items ...Item) Node { return El("optgroup", items...) }
func Option(items ...Item) Node   { return El("option", items...) }
func Button(items ...Item) Node   { return El("button", items...) }
func Datalist(items ...Item) Node { return El("datalist", items...) }
func Output(items ...Item) Node   { return El("output", items...) }
func Progress(items ...Item) Node { return El("progress", items...) }
func Meter(items ...Item) Node    { return El("meter", items...) }

// Textarea constructs a <textarea> element whose body text is RCDATA-escaped.
func Textarea(value string, items ...Item) Node {
	all := make([]Item, 0, len(items)+1)
	all = append(all, items...)
	if value != "" {
		all = append(all, Text(value))
	}
	return El("textarea", all...)
}

// CSRFInput constructs a hidden `<input type="hidden" name="_csrf" value="...">` element.
func CSRFInput(token string, fieldName ...string) Node {
	name := "_csrf"
	if len(fieldName) > 0 && strings.TrimSpace(fieldName[0]) != "" {
		name = strings.TrimSpace(fieldName[0])
	}
	return Input(Type("hidden"), Name(name), Value(token))
}

// MethodInput constructs a hidden `<input type="hidden" name="_method" value="...">` element for HTTP method spoofing.
func MethodInput(method string) Node {
	return Input(Type("hidden"), Name("_method"), Value(strings.ToUpper(strings.TrimSpace(method))))
}

func Table(items ...Item) Node    { return El("table", items...) }
func Caption(items ...Item) Node  { return El("caption", items...) }
func Colgroup(items ...Item) Node { return El("colgroup", items...) }
func Col(items ...Item) Node      { return El("col", items...) }
func Thead(items ...Item) Node    { return El("thead", items...) }
func Tbody(items ...Item) Node    { return El("tbody", items...) }
func Tfoot(items ...Item) Node    { return El("tfoot", items...) }
func Tr(items ...Item) Node       { return El("tr", items...) }
func Th(items ...Item) Node       { return El("th", items...) }
func Td(items ...Item) Node       { return El("td", items...) }

// ThScope constructs a `<th scope="...">` header cell ("col", "row", "colgroup", "rowgroup").
func ThScope(scope string, items ...Item) Node {
	all := make([]Item, 0, len(items)+1)
	all = append(all, Attr("scope", scope))
	all = append(all, items...)
	return Th(all...)
}

// ============================================================================
// Accessible Form Field Builders (WCAG / ARIA Conformant)
// ============================================================================

// FieldConfig configures an accessible form control with linked label, help description, and error messages.
type FieldConfig struct {
	// ID is the HTML id of the control (defaults to "field-" + Name if empty).
	ID string
	// Name is the form submission name attribute.
	Name string
	// Label is the visible text label associated with the control via `for`.
	Label string
	// Type is the input type (defaults to "text" for FormField).
	Type string
	// Value is the current or previously submitted ("old") field value.
	Value string
	// Placeholder sets optional placeholder text.
	Placeholder string
	// Autocomplete sets the autocomplete hint (e.g. "email", "current-password").
	Autocomplete string
	// HelpText renders an assistive description linked via aria-describedby.
	HelpText string
	// Errors lists validation error messages for this field; when non-empty, sets aria-invalid="true"
	// and links the error list via aria-describedby.
	Errors []string
	// Required marks the control required and appends an accessible required indicator.
	Required bool
	// Disabled disables the control.
	Disabled bool
	// Readonly marks the control read-only.
	Readonly bool
	// WrapperClass overrides the default wrapper CSS class ("form-field").
	WrapperClass string
	// InputAttrs appends extra attributes (e.g. Data, Class, min, max, pattern) to the control element.
	InputAttrs []Attribute
}

func (cfg FieldConfig) resolvedID() string {
	if id := strings.TrimSpace(cfg.ID); id != "" {
		return id
	}
	cleanName := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			return r
		}
		return '-'
	}, strings.TrimSpace(cfg.Name))
	if cleanName == "" {
		return "field-input"
	}
	return "field-" + cleanName
}

func (cfg FieldConfig) buildControlAttrs(id string, includeTypeAndVal bool) ([]Item, string, string) {
	var describedBy []string
	helpID := id + "-help"
	errID := id + "-error"
	if strings.TrimSpace(cfg.HelpText) != "" {
		describedBy = append(describedBy, helpID)
	}
	hasErr := len(cfg.Errors) > 0
	if hasErr {
		describedBy = append(describedBy, errID)
	}

	var attrs []Item
	attrs = append(attrs, ID(id), Name(cfg.Name))
	if includeTypeAndVal {
		typ := strings.TrimSpace(cfg.Type)
		if typ == "" {
			typ = "text"
		}
		attrs = append(attrs, Type(typ))
		if cfg.Value != "" || typ != "password" {
			attrs = append(attrs, Value(cfg.Value))
		}
	}
	if cfg.Placeholder != "" {
		attrs = append(attrs, Placeholder(cfg.Placeholder))
	}
	if cfg.Autocomplete != "" {
		attrs = append(attrs, Autocomplete(cfg.Autocomplete))
	}
	if cfg.Required {
		attrs = append(attrs, Required(true), AriaBool("required", true))
	}
	if cfg.Disabled {
		attrs = append(attrs, Disabled(true))
	}
	if cfg.Readonly {
		attrs = append(attrs, Readonly(true))
	}
	if hasErr {
		attrs = append(attrs, AriaBool("invalid", true), Class("input-control", "input-invalid"))
	} else {
		attrs = append(attrs, Class("input-control"))
	}
	if len(describedBy) > 0 {
		attrs = append(attrs, Aria("describedby", strings.Join(describedBy, " ")))
	}
	for _, extra := range cfg.InputAttrs {
		attrs = append(attrs, extra)
	}
	return attrs, helpID, errID
}

func buildLabelNode(id, labelText string, required bool) Node {
	if strings.TrimSpace(labelText) == "" {
		return Empty()
	}
	return Label(
		For(id),
		Class("field-label"),
		Text(labelText),
		If(required, Span(Class("field-required"), Aria("hidden", "true"), Text(" *"))),
	)
}

func buildHelpAndErrors(helpID, helpText, errID string, errs []string) Node {
	return Fragment(
		If(strings.TrimSpace(helpText) != "", Div(
			ID(helpID),
			Class("field-help"),
			Text(helpText),
		)),
		FieldErrors(errID, errs),
	)
}

// FieldErrors renders a list of validation errors for a single field with role="alert".
func FieldErrors(id string, errs []string) Node {
	if len(errs) == 0 {
		return Empty()
	}
	if len(errs) == 1 {
		return Div(
			If(id != "", ID(id)),
			Class("field-error"),
			Role("alert"),
			Text(errs[0]),
		)
	}
	return Div(
		If(id != "", ID(id)),
		Class("field-error"),
		Role("alert"),
		Ul(
			Class("field-error-list"),
			Each(errs, func(msg string) Item {
				return Li(Text(msg))
			}),
		),
	)
}

// FormField constructs a complete, accessible `<div class="form-field">` containing a `<label>`,
// `<input>`, optional help text, and ARIA-linked validation error messages.
func FormField(cfg FieldConfig) Node {
	id := cfg.resolvedID()
	controlAttrs, helpID, errID := cfg.buildControlAttrs(id, true)
	wrapClass := cfg.WrapperClass
	if wrapClass == "" {
		wrapClass = "form-field"
	}
	return Div(
		Class(wrapClass),
		ClassIf(len(cfg.Errors) > 0, "form-field-has-error"),
		buildLabelNode(id, cfg.Label, cfg.Required),
		Input(controlAttrs...),
		buildHelpAndErrors(helpID, cfg.HelpText, errID, cfg.Errors),
	)
}

// TextareaField constructs an accessible `<textarea>` form field with label, help text, and ARIA error linkage.
func TextareaField(cfg FieldConfig, rows int) Node {
	id := cfg.resolvedID()
	controlAttrs, helpID, errID := cfg.buildControlAttrs(id, false)
	if rows > 0 {
		controlAttrs = append(controlAttrs, Attr("rows", strconv.Itoa(rows)))
	}
	wrapClass := cfg.WrapperClass
	if wrapClass == "" {
		wrapClass = "form-field"
	}
	return Div(
		Class(wrapClass),
		ClassIf(len(cfg.Errors) > 0, "form-field-has-error"),
		buildLabelNode(id, cfg.Label, cfg.Required),
		Textarea(cfg.Value, controlAttrs...),
		buildHelpAndErrors(helpID, cfg.HelpText, errID, cfg.Errors),
	)
}

// SelectOption represents an `<option>` inside SelectField.
type SelectOption struct {
	Value    string
	Label    string
	Disabled bool
}

// SelectField constructs an accessible `<select>` form field with `<option>` children, label, help, and error linkage.
func SelectField(cfg FieldConfig, options []SelectOption) Node {
	id := cfg.resolvedID()
	controlAttrs, helpID, errID := cfg.buildControlAttrs(id, false)
	for _, opt := range options {
		controlAttrs = append(controlAttrs, Option(
			Value(opt.Value),
			Selected(opt.Value == cfg.Value),
			Disabled(opt.Disabled),
			Text(opt.Label),
		))
	}
	wrapClass := cfg.WrapperClass
	if wrapClass == "" {
		wrapClass = "form-field"
	}
	return Div(
		Class(wrapClass),
		ClassIf(len(cfg.Errors) > 0, "form-field-has-error"),
		buildLabelNode(id, cfg.Label, cfg.Required),
		Select(controlAttrs...),
		buildHelpAndErrors(helpID, cfg.HelpText, errID, cfg.Errors),
	)
}

// CheckboxField constructs an accessible `<input type="checkbox">` field with label, help, and error linkage.
func CheckboxField(cfg FieldConfig, checked bool) Node {
	id := cfg.resolvedID()
	cfg.Type = "checkbox"
	if cfg.Value == "" {
		cfg.Value = "true"
	}
	controlAttrs, helpID, errID := cfg.buildControlAttrs(id, true)
	controlAttrs = append(controlAttrs, Checked(checked))
	wrapClass := cfg.WrapperClass
	if wrapClass == "" {
		wrapClass = "form-field form-field-checkbox"
	}
	return Div(
		Class(wrapClass),
		ClassIf(len(cfg.Errors) > 0, "form-field-has-error"),
		Div(
			Class("checkbox-row"),
			Input(controlAttrs...),
			buildLabelNode(id, cfg.Label, cfg.Required),
		),
		buildHelpAndErrors(helpID, cfg.HelpText, errID, cfg.Errors),
	)
}

// ErrorSummary renders an accessible page/form-level validation error summary box with anchor links
// to each invalid field (`#field-<name>`).
func ErrorSummary(title string, fieldErrors map[string][]string, fieldOrder ...string) Node {
	if len(fieldErrors) == 0 {
		return Empty()
	}
	var keys []string
	seen := make(map[string]bool, len(fieldErrors))
	for _, k := range fieldOrder {
		if msgs := fieldErrors[k]; len(msgs) > 0 && !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	var extraKeys []string
	for k, msgs := range fieldErrors {
		if len(msgs) > 0 && !seen[k] {
			extraKeys = append(extraKeys, k)
		}
	}
	sort.Strings(extraKeys)
	keys = append(keys, extraKeys...)
	if len(keys) == 0 {
		return Empty()
	}

	if strings.TrimSpace(title) == "" {
		title = "There is a problem with your submission"
	}

	var listItems []Item
	for _, field := range keys {
		targetID := FieldConfig{Name: field}.resolvedID()
		for _, msg := range fieldErrors[field] {
			listItems = append(listItems, Li(
				A(Href("#"+targetID), Text(msg)),
			))
		}
	}

	return Div(
		Class("error-summary"),
		Role("alert"),
		Aria("labelledby", "error-summary-title"),
		TabIndex(-1),
		H2(ID("error-summary-title"), Class("error-summary-title"), Text(title)),
		Ul(Class("error-summary-list"), Fragment(listItems...)),
	)
}

// ============================================================================
// Semantic Data Table & Navigation Components
// ============================================================================

// TableColumn defines a typed column in DataTableConfig.
type TableColumn[T any] struct {
	Header string
	Class  string
	Cell   func(row T, index int) Item
}

// DataTableConfig configures a typed semantic HTML `<table>`.
type DataTableConfig[T any] struct {
	ID         string
	Class      string
	Caption    string
	Columns    []TableColumn[T]
	Rows       []T
	EmptyText  string
	RowAttrs   func(row T, index int) []Attribute
}

// RenderDataTable renders a semantic `<table>` with `<caption>`, `<thead>`, `<th scope="col">`, and `<tbody>`.
func RenderDataTable[T any](cfg DataTableConfig[T]) Node {
	tableClass := cfg.Class
	if tableClass == "" {
		tableClass = "data-table"
	}
	colCount := len(cfg.Columns)
	if colCount == 0 {
		colCount = 1
	}

	var bodyRows []Item
	if len(cfg.Rows) == 0 {
		emptyMsg := cfg.EmptyText
		if emptyMsg == "" {
			emptyMsg = "No records available."
		}
		bodyRows = append(bodyRows, Tr(
			Class("data-table-empty"),
			Td(Attr("colspan", strconv.Itoa(colCount)), Text(emptyMsg)),
		))
	} else {
		for idx, r := range cfg.Rows {
			var rowItems []Item
			if cfg.RowAttrs != nil {
				for _, a := range cfg.RowAttrs(r, idx) {
					rowItems = append(rowItems, a)
				}
			}
			for _, col := range cfg.Columns {
				var cellContent Item = Empty()
				if col.Cell != nil {
					cellContent = col.Cell(r, idx)
				}
				rowItems = append(rowItems, Td(
					ClassIf(col.Class != "", col.Class),
					cellContent,
				))
			}
			bodyRows = append(bodyRows, Tr(rowItems...))
		}
	}

	return Table(
		If(cfg.ID != "", ID(cfg.ID)),
		Class(tableClass),
		If(cfg.Caption != "", Caption(Text(cfg.Caption))),
		Thead(
			Tr(
				Each(cfg.Columns, func(col TableColumn[T]) Item {
					return ThScope("col", ClassIf(col.Class != "", col.Class), Text(col.Header))
				}),
			),
		),
		Tbody(bodyRows...),
	)
}

// BreadcrumbItem represents a link in a Breadcrumbs navigation trail.
type BreadcrumbItem struct {
	Label   string
	Href    string
	Current bool
}

// Breadcrumbs constructs an accessible `<nav aria-label="Breadcrumb">` ordered list.
func Breadcrumbs(ariaLabel string, items []BreadcrumbItem) Node {
	if len(items) == 0 {
		return Empty()
	}
	if strings.TrimSpace(ariaLabel) == "" {
		ariaLabel = "Breadcrumb"
	}
	return Nav(
		Aria("label", ariaLabel),
		Class("breadcrumbs"),
		Ol(
			Class("breadcrumb-list"),
			Map(items, func(item BreadcrumbItem, idx int) Item {
				isCurrent := item.Current || idx == len(items)-1
				if isCurrent || strings.TrimSpace(item.Href) == "" {
					return Li(
						Class("breadcrumb-item", "breadcrumb-current"),
						Span(If(isCurrent, Aria("current", "page")), Text(item.Label)),
					)
				}
				return Li(
					Class("breadcrumb-item"),
					A(Href(item.Href), Text(item.Label)),
				)
			}),
		),
	)
}

// PaginationConfig configures an accessible pagination landmark.
type PaginationConfig struct {
	AriaLabel   string
	CurrentPage int
	TotalPages  int
	PageURL     func(page int) string
}

// Pagination constructs an accessible `<nav aria-label="Pagination">` component.
func Pagination(cfg PaginationConfig) Node {
	if cfg.TotalPages <= 1 {
		return Empty()
	}
	label := strings.TrimSpace(cfg.AriaLabel)
	if label == "" {
		label = "Pagination"
	}
	cur := cfg.CurrentPage
	if cur < 1 {
		cur = 1
	}
	if cur > cfg.TotalPages {
		cur = cfg.TotalPages
	}
	urlFor := cfg.PageURL
	if urlFor == nil {
		urlFor = func(p int) string { return fmt.Sprintf("?page=%d", p) }
	}

	var listItems []Item
	if cur > 1 {
		listItems = append(listItems, Li(
			Class("pagination-item", "pagination-prev"),
			A(Href(urlFor(cur-1)), Rel("prev"), Aria("label", "Previous page"), Text("Previous")),
		))
	} else {
		listItems = append(listItems, Li(
			Class("pagination-item", "pagination-prev", "pagination-disabled"),
			Span(Aria("disabled", "true"), Text("Previous")),
		))
	}

	for p := 1; p <= cfg.TotalPages; p++ {
		pageNum := p
		if pageNum == cur {
			listItems = append(listItems, Li(
				Class("pagination-item", "pagination-active"),
				A(
					Href(urlFor(pageNum)),
					Aria("current", "page"),
					Aria("label", fmt.Sprintf("Page %d, current page", pageNum)),
					Text(strconv.Itoa(pageNum)),
				),
			))
		} else {
			listItems = append(listItems, Li(
				Class("pagination-item"),
				A(
					Href(urlFor(pageNum)),
					Aria("label", fmt.Sprintf("Page %d", pageNum)),
					Text(strconv.Itoa(pageNum)),
				),
			))
		}
	}

	if cur < cfg.TotalPages {
		listItems = append(listItems, Li(
			Class("pagination-item", "pagination-next"),
			A(Href(urlFor(cur+1)), Rel("next"), Aria("label", "Next page"), Text("Next")),
		))
	} else {
		listItems = append(listItems, Li(
			Class("pagination-item", "pagination-next", "pagination-disabled"),
			Span(Aria("disabled", "true"), Text("Next")),
		))
	}

	return Nav(
		Aria("label", label),
		Class("pagination"),
		Ul(Class("pagination-list"), Fragment(listItems...)),
	)
}

// AlertBanner constructs an accessible status or alert banner (`role="alert"` for error/warning, `role="status"` otherwise).
func AlertBanner(kind, title, message string, extra ...Item) Node {
	k := strings.ToLower(strings.TrimSpace(kind))
	if k == "" {
		k = "info"
	}
	role := "status"
	if k == "error" || k == "danger" || k == "warning" {
		role = "alert"
	}
	items := []Item{
		Class("alert", "alert-"+k),
		Role(role),
		If(title != "", Strong(Class("alert-title"), Text(title))),
		If(message != "", P(Class("alert-message"), Text(message))),
	}
	items = append(items, extra...)
	return Div(items...)
}

// Card constructs a semantic `<section class="card">` component.
func Card(title string, body ...Item) Node {
	items := make([]Item, 0, len(body)+2)
	items = append(items, Class("card"))
	if strings.TrimSpace(title) != "" {
		items = append(items, Header(Class("card-header"), H2(Class("card-title"), Text(title))))
	}
	items = append(items, Div( append([]Item{Class("card-body")}, body...)...))
	return Section(items...)
}
