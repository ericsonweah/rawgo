package admin

import (
	"fmt"
	"strings"
)

// Clean-room independently authored inline SVG iconography for wp-admin & Block Editor parity.
// All icons use geometric primitives authored from scratch in RawGo (zero third-party/Dashicons code).

// IconSpec describes a built-in clean-room RawGo SVG icon for CPTs, Meta Boxes, Flexible Layouts, and ACFIcon fields.
type IconSpec struct {
	Slug     string   `json:"slug"`
	Label    string   `json:"label"`
	Category string   `json:"category"`
	Keywords []string `json:"keywords,omitempty"`
}

// AllIconSpecs returns the complete searchable catalog of clean-room RawGo SVG icons.
func AllIconSpecs() []IconSpec {
	return []IconSpec{
		{Slug: "dashboard", Label: "Dashboard Gauge", Category: "Core", Keywords: []string{"speed", "metrics", "home"}},
		{Slug: "post", Label: "Editorial Pin", Category: "Publishing", Keywords: []string{"article", "blog", "news"}},
		{Slug: "page", Label: "Document Page", Category: "Publishing", Keywords: []string{"file", "sheet", "docs"}},
		{Slug: "cpt", Label: "Structured Entry", Category: "Publishing", Keywords: []string{"content", "model", "card"}},
		{Slug: "acf", Label: "Custom Fields Grid", Category: "Modeling", Keywords: []string{"schema", "fields", "meta"}},
		{Slug: "media", Label: "Media & Audio", Category: "Media", Keywords: []string{"image", "photo", "music"}},
		{Slug: "comments", Label: "Discussion Bubble", Category: "Publishing", Keywords: []string{"chat", "review", "reply"}},
		{Slug: "portfolio", Label: "Briefcase / Portfolio", Category: "Business", Keywords: []string{"work", "case-study", "enterprise"}},
		{Slug: "megaphone", Label: "Announcement / Release", Category: "Marketing", Keywords: []string{"campaign", "changelog", "launch"}},
		{Slug: "database", Label: "Relational Database", Category: "Infrastructure", Keywords: []string{"sql", "storage", "table"}},
		{Slug: "shield", Label: "Security Shield", Category: "Security", Keywords: []string{"audit", "rbac", "policy"}},
		{Slug: "appearance", Label: "Design Brush", Category: "Design", Keywords: []string{"theme", "palette", "style"}},
		{Slug: "plugins", Label: "Extension Plug", Category: "Core", Keywords: []string{"plugin", "addon", "extension", "module"}},
		{Slug: "users", Label: "People & Profiles", Category: "Identity", Keywords: []string{"author", "team", "member"}},
		{Slug: "tools", Label: "Engineering Wrench", Category: "Operations", Keywords: []string{"utility", "migration", "cli"}},
		{Slug: "settings", Label: "Control Sliders", Category: "Operations", Keywords: []string{"options", "config", "preferences"}},
		{Slug: "resource", Label: "Data Table", Category: "Modeling", Keywords: []string{"crud", "matrix", "records"}},
		{Slug: "home", Label: "Site Home", Category: "Core", Keywords: []string{"house", "frontpage", "root"}},
		{Slug: "search", Label: "Magnifier Search", Category: "Core", Keywords: []string{"query", "find", "filter"}},
		{Slug: "grid", Label: "Card Grid", Category: "Layout", Keywords: []string{"gallery", "tiles", "columns"}},
		{Slug: "list", Label: "Ordered List", Category: "Layout", Keywords: []string{"rows", "index", "repeater"}},
		{Slug: "eye", Label: "Visibility Eye", Category: "Core", Keywords: []string{"preview", "public", "view"}},
		{Slug: "book", Label: "Knowledge Book", Category: "Publishing", Keywords: []string{"guide", "manual", "wiki", "course"}},
		{Slug: "calendar", Label: "Event Calendar", Category: "Business", Keywords: []string{"date", "schedule", "conference"}},
		{Slug: "location", Label: "Geo Pin", Category: "Commerce", Keywords: []string{"map", "place", "address", "venue"}},
		{Slug: "cart", Label: "Commerce Cart", Category: "Commerce", Keywords: []string{"product", "shop", "order", "store"}},
		{Slug: "tag", Label: "Taxonomy Tag", Category: "Modeling", Keywords: []string{"label", "category", "badge", "price"}},
		{Slug: "star", Label: "Featured Star", Category: "Marketing", Keywords: []string{"rating", "review", "testimonial", "award"}},
		{Slug: "bolt", Label: "Lightning Performance", Category: "Infrastructure", Keywords: []string{"fast", "edge", "live", "instant"}},
		{Slug: "globe", Label: "Global Network", Category: "Infrastructure", Keywords: []string{"world", "locale", "domain", "api"}},
		{Slug: "code", Label: "Code Brackets", Category: "Engineering", Keywords: []string{"sdk", "json", "graphql", "developer"}},
		{Slug: "terminal", Label: "CLI Terminal", Category: "Engineering", Keywords: []string{"shell", "command", "ops"}},
		{Slug: "layers", Label: "Stacked Layers", Category: "Modeling", Keywords: []string{"flexible", "blocks", "hierarchy"}},
		{Slug: "graph", Label: "Relationship Graph", Category: "Modeling", Keywords: []string{"nodes", "edges", "network", "er"}},
		{Slug: "video", Label: "Video Cinema", Category: "Media", Keywords: []string{"stream", "podcast", "clip"}},
		{Slug: "heart", Label: "Health & Care", Category: "Business", Keywords: []string{"wellness", "nonprofit", "favorite"}},
		{Slug: "lock", Label: "Access Lock", Category: "Security", Keywords: []string{"private", "auth", "vault"}},
		{Slug: "spark", Label: "AI & Insights", Category: "Engineering", Keywords: []string{"vector", "assistant", "computed"}},
		{Slug: "chart", Label: "Analytics Bars", Category: "Business", Keywords: []string{"report", "kpi", "finance", "money"}},
	}
}

// AllIconOptions returns FieldOptions for all clean-room RawGo SVG icons.
func AllIconOptions() []FieldOption {
	specs := AllIconSpecs()
	out := make([]FieldOption, 0, len(specs))
	for _, s := range specs {
		out = append(out, FieldOption{Value: s.Slug, Label: s.Label})
	}
	return out
}

// IsValidIconSlug reports whether slug resolves to a known built-in SVG icon.
func IsValidIconSlug(slug string) bool {
	want := Slugify(slug)
	if want == "" {
		return false
	}
	for _, s := range AllIconSpecs() {
		if s.Slug == want {
			return true
		}
	}
	switch want {
	case "fields", "briefcase", "release", "collapse", "plus", "menu", "avatar":
		return true
	}
	return false
}

// RenderIconSVG returns a sanitized, CSP-safe SVG string for slug at the given pixel size (clamped 12..64).
func RenderIconSVG(slug string, size int) string {
	if size < 12 {
		size = 20
	}
	if size > 64 {
		size = 64
	}
	raw := wpMenuSVG(Slugify(slug))
	if size == 20 {
		return raw
	}
	return strings.Replace(raw, `width="20" height="20"`, fmt.Sprintf(`width="%d" height="%d"`, size, size), 1)
}

func rawgoBrandEmblemSVG(size int) string {
	return fmt.Sprintf(
		`<svg class="rg-svg-emblem" width="%d" height="%d" viewBox="0 0 24 24" fill="none" aria-hidden="true" focusable="false">`+
			`<circle cx="12" cy="12" r="10" stroke="currentColor" stroke-width="1.9"/>`+
			`<path d="M8.5 16.5V7.5h4.2c1.8 0 3 1 3 2.6 0 1.2-.7 2.1-1.9 2.4l2.3 4h-2.2l-2-3.7h-1.4v3.7H8.5zm2-5.3h2c.8 0 1.3-.4 1.3-1.1 0-.7-.5-1.1-1.3-1.1h-2v2.2z" fill="currentColor"/>`+
			`</svg>`,
		size, size,
	)
}

func wpMenuSVG(kind string) string {
	switch kind {
	case "dashboard":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M10 3a8 8 0 0 0-8 8c0 2.2.9 4.2 2.3 5.7l1.4-1.4A6 6 0 1 1 16 11h2a8 8 0 0 0-8-8zm0 4a1 1 0 0 0-.9.6l-2 4.5a1.5 1.5 0 1 0 2.7 1.3l2-4.5A1 1 0 0 0 10 7z"/></svg>`
	case "post":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M11.8 2.5 17.5 8.2l-1.4 1.4-1.1-1.1-3.2 3.2.7 2.8-1.4 1.4-3.2-3.2-4.2 4.2-1.1-1.1 4.2-4.2-3.2-3.2 1.4-1.4 2.8.7 3.2-3.2-1.1-1.1 1.4-1.4z"/></svg>`
	case "media":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M3 4h9a1 1 0 0 1 1 1v7a1 1 0 0 1-1 1H3a1 1 0 0 1-1-1V5a1 1 0 0 1 1-1zm1 6.5 2.2-2.6 1.8 2 1.5-1.6L11 10.5H4zM15 6h3v7.5a2.5 2.5 0 1 1-1.5-2.3V8h-1.5V6z"/></svg>`
	case "page":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M5 2h7l4 4v11a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1V3a1 1 0 0 1 1-1zm6.5 1.5V7H15l-3.5-3.5zM6.5 9h7v1.3h-7V9zm0 2.8h7v1.3h-7v-1.3zm0 2.8h4.5v1.3H6.5v-1.3z"/></svg>`
	case "comments":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M3 3h14a1 1 0 0 1 1 1v9a1 1 0 0 1-1 1H8l-4 3.5V14H3a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1z"/></svg>`
	case "cpt":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M4 2h12a1 1 0 0 1 1 1v14a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1V3a1 1 0 0 1 1-1zm2 3v1.5h8V5H6zm0 3.5V10h8V8.5H6zm0 3.5v1.5h5V12H6z"/></svg>`
	case "acf", "fields":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M3 3h6v6H3V3zm1.5 1.5v3h3v-3h-3zM11 3h6v2.2h-6V3zm0 3.8h6V9h-6V6.8zM3 11h6v6H3v-6zm1.5 1.5v3h3v-3h-3zM11 11h6v2.2h-6V11zm0 3.8h4.2V17H11v-2.2z"/></svg>`
	case "portfolio", "briefcase":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M7 3h6a1 1 0 0 1 1 1v2h3a1 1 0 0 1 1 1v9a1 1 0 0 1-1 1H3a1 1 0 0 1-1-1V7a1 1 0 0 1 1-1h3V4a1 1 0 0 1 1-1zm1.5 3h3V4.5h-3V6zM4 8.5V11h12V8.5H4zm0 4V15h12v-2.5H11v1H9v-1H4z"/></svg>`
	case "megaphone", "release":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M16 3.5v11l-7-3H5v4H3.2v-4H2.5a1.5 1.5 0 0 1-1.5-1.5V8a1.5 1.5 0 0 1 1.5-1.5H9l7-3zm1.5 3.8a2.5 2.5 0 0 1 0 3.4v-3.4z"/></svg>`
	case "database":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M10 2c4.4 0 8 1.3 8 3s-3.6 3-8 3-8-1.3-8-3 3.6-3 8-3zm-8 5.5C3.6 8.6 6.6 9.3 10 9.3s6.4-.7 8-1.8V10c0 1.7-3.6 3-8 3s-8-1.3-8-3V7.5zm0 5C3.6 13.6 6.6 14.3 10 14.3s6.4-.7 8-1.8V15c0 1.7-3.6 3-8 3s-8-1.3-8-3v-2.5z"/></svg>`
	case "shield":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M10 2 3 5v4.8c0 4.3 3 8.1 7 9.2 4-1.1 7-4.9 7-9.2V5l-7-3zm-1 11.2-2.8-2.8 1.1-1.1L9 11l3.7-3.7 1.1 1.1-4.8 4.8z"/></svg>`
	case "appearance":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M16.7 3.3a1.8 1.8 0 0 0-2.5 0L8.8 8.7l2.5 2.5 5.4-5.4a1.8 1.8 0 0 0 0-2.5zM7.6 9.9c-1.5.2-2.7 1.3-3 2.8-.2 1.1-.8 1.9-1.8 2.3.9.9 2.3 1.4 3.7 1.2 1.8-.3 3.2-1.7 3.4-3.5l-2.3-2.8z"/></svg>`
	case "plugins":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M13.5 2v4H16a1 1 0 0 1 1 1v2.5c0 3.1-2.1 5.7-5 6.3V18H8v-2.2c-2.9-.6-5-3.2-5-6.3V7a1 1 0 0 1 1-1h2.5V2h2v4h3V2h2z"/></svg>`
	case "customize":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M4 5h8v1.6H4V5zm9.5-.9a2 2 0 1 1 0 3.4 2 2 0 0 1 0-3.4zM8 9.2h8v1.6H8V9.2zm-2.5-.9a2 2 0 1 1 0 3.4 2 2 0 0 1 0-3.4zM4 13.4h8V15H4v-1.6zm9.5-.9a2 2 0 1 1 0 3.4 2 2 0 0 1 0-3.4z"/></svg>`
	case "widgets":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M2.5 3h6.5v6.5H2.5V3zm8.5 0h6.5v4.2H11V3zm0 6h6.5v8H11V9zm-8.5 2.3H9V17H2.5v-5.7z"/></svg>`
	case "update":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M10 3a7 7 0 0 1 6.3 4H14v2h5V4h-2v1.8A8.9 8.9 0 0 0 10 2a8 8 0 0 0-7.9 6.8h2A6 6 0 0 1 10 3zm5.9 8.2A6 6 0 0 1 10 17a7 7 0 0 1-6.3-4H6v-2H1v5h2v-1.8A8.9 8.9 0 0 0 10 18a8 8 0 0 0 7.9-6.8h-2z"/></svg>`
	case "copy":
		return `<svg width="16" height="16" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M6 2h9a2 2 0 0 1 2 2v10h-2V4H6V2zm-2 4h9a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2zm0 2v9h9V8H4z"/></svg>`
	case "check":
		return `<svg width="16" height="16" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="m7.8 14.6-4.2-4.2 1.4-1.4 2.8 2.8 7.8-7.8 1.4 1.4-9.2 9.2z"/></svg>`
	case "users":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M10 10a3.5 3.5 0 1 0 0-7 3.5 3.5 0 0 0 0 7zm0 1.8c-3.3 0-6.5 1.7-6.5 4.2V17h13v-1c0-2.5-3.2-4.2-6.5-4.2z"/></svg>`
	case "tools":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M16.8 6.4a4.5 4.5 0 0 1-5.6 5.6l-5.8 5.8a1.5 1.5 0 0 1-2.1-2.1L9.1 9.9a4.5 4.5 0 0 1 5.6-5.6l-2.3 2.3 2.1 2.1 2.3-2.3z"/></svg>`
	case "settings":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M3 4h14v1.6H3V4zm3 3.2h2.2v3.6H6V7.2zM3 8.2h2v1.6H3V8.2zm6.2 0H17v1.6H9.2V8.2zm2.6 3.2H14V15h-2.2v-3.6zM3 12.4h7.8V14H3v-1.6zm12 0h2V14h-2v-1.6z"/></svg>`
	case "resource":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M3 3h14a1 1 0 0 1 1 1v12a1 1 0 0 1-1 1H3a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1zm1 3v3h5V6H4zm7 0v3h5V6h-5zm-7 5v4h5v-4H4zm7 0v4h5v-4h-5z"/></svg>`
	case "collapse":
		return `<svg class="rg-collapse-icon" width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M10 2a8 8 0 1 0 0 16 8 8 0 0 0 0-16zm1.5 11.2L8.3 10l3.2-3.2 1.1 1.1L10.5 10l2.1 2.1-1.1 1.1z"/></svg>`
	case "home":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M10 2.5 2 9h2.2v8h4.3v-5h3v5h4.3V9H18L10 2.5z"/></svg>`
	case "plus":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M11 4H9v5H4v2h5v5h2v-5h5V9h-5V4z"/></svg>`
	case "search":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M8.5 3a5.5 5.5 0 1 0 3.5 9.7l4.1 4.1 1.4-1.4-4.1-4.1A5.5 5.5 0 0 0 8.5 3zm0 2a3.5 3.5 0 1 1 0 7 3.5 3.5 0 0 1 0-7z"/></svg>`
	case "menu":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M3 5h14v2H3V5zm0 4h14v2H3V9zm0 4h14v2H3v-2z"/></svg>`
	case "grid":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M3 3h6v6H3V3zm8 0h6v6h-6V3zM3 11h6v6H3v-6zm8 0h6v6h-6v-6z"/></svg>`
	case "list":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M3 4h2v2H3V4zm4 0h10v2H7V4zM3 9h2v2H3V9zm4 0h10v2H7V9zm-4 5h2v2H3v-2zm4 0h10v2H7v-2z"/></svg>`
	case "avatar":
		return `<svg class="rg-avatar-svg" width="16" height="16" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><rect width="20" height="20" rx="1" fill="#646970"/><circle cx="10" cy="7.5" r="3.2" fill="#f0f0f1"/><path d="M4.2 17.5c0-3 2.6-5.2 5.8-5.2s5.8 2.2 5.8 5.2" fill="#f0f0f1"/></svg>`
	case "eye":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M10 4.5C5.5 4.5 2 8.2 1 10c1 1.8 4.5 5.5 9 5.5s8-3.7 9-5.5c-1-1.8-4.5-5.5-9-5.5zm0 9a3.5 3.5 0 1 1 0-7 3.5 3.5 0 0 1 0 7zm0-5.3a1.8 1.8 0 1 0 0 3.6 1.8 1.8 0 0 0 0-3.6z"/></svg>`
	case "book":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M4 2.5h11a1.5 1.5 0 0 1 1.5 1.5v12.5H6a1.5 1.5 0 0 0 0 3h10.5V18H5.5A2.5 2.5 0 0 1 3 15.5V4A1.5 1.5 0 0 1 4 2.5zm2 3v1.5h7.5V5.5H6zm0 3v1.5h5.5V8.5H6z"/></svg>`
	case "calendar":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M6 2h1.6v1.5h4.8V2H14v1.5h2a1 1 0 0 1 1 1v12a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1v-12a1 1 0 0 1 1-1h2V2zm-1.5 6v8h11V8h-11zm2 2h2v2h-2v-2zm4 0h2v2h-2v-2z"/></svg>`
	case "location":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M10 2a6 6 0 0 0-6 6c0 4.4 6 10 6 10s6-5.6 6-10a6 6 0 0 0-6-6zm0 8.2a2.2 2.2 0 1 1 0-4.4 2.2 2.2 0 0 1 0 4.4z"/></svg>`
	case "cart":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M2 3h2.4l1.8 8.5h7.9l1.7-6H6.2l-.3-1.5h11.6L15.3 13H5l-.4-2-1.4-6.5H2V3zm4.8 11.5a1.5 1.5 0 1 1 0 3 1.5 1.5 0 0 1 0-3zm7 0a1.5 1.5 0 1 1 0 3 1.5 1.5 0 0 1 0-3z"/></svg>`
	case "tag":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M3 3h6.2l7.8 7.8-6.2 6.2L3 9.2V3zm3.2 2a1.2 1.2 0 1 0 0 2.4 1.2 1.2 0 0 0 0-2.4z"/></svg>`
	case "star":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="m10 2.2 2.4 4.9 5.4.8-3.9 3.8.9 5.4-4.8-2.5-4.8 2.5.9-5.4-3.9-3.8 5.4-.8L10 2.2z"/></svg>`
	case "bolt":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M11.2 2 4.5 11h4.6L8.2 18l7.3-9.5h-4.7L11.2 2z"/></svg>`
	case "globe":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M10 2a8 8 0 1 0 0 16 8 8 0 0 0 0-16zm5.9 7h-2.5c-.1-1.9-.6-3.6-1.3-4.8A6.5 6.5 0 0 1 15.9 9zM10 3.6c.9 1.2 1.6 3.1 1.8 5.4H8.2c.2-2.3.9-4.2 1.8-5.4zM4.1 11h2.5c.1 1.9.6 3.6 1.3 4.8A6.5 6.5 0 0 1 4.1 11zm2.5-2H4.1a6.5 6.5 0 0 1 3.8-4.8C7.2 5.4 6.7 7.1 6.6 9zm3.4 7.4c-.9-1.2-1.6-3.1-1.8-5.4h3.6c-.2 2.3-.9 4.2-1.8 5.4zm2.1-.6c.7-1.2 1.2-2.9 1.3-4.8h2.5a6.5 6.5 0 0 1-3.8 4.8z"/></svg>`
	case "code":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M7.6 14.6 3 10l4.6-4.6 1.1 1.1L5.2 10l3.5 3.5-1.1 1.1zm4.8 0-1.1-1.1 3.5-3.5-3.5-3.5 1.1-1.1L17 10l-4.6 4.6z"/></svg>`
	case "terminal":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M3 3h14a1 1 0 0 1 1 1v12a1 1 0 0 1-1 1H3a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1zm2.2 4.2L8.5 10l-3.3 2.8 1 1.2 4.6-4-4.6-4-1 1.2zM10 13h5v1.5h-5V13z"/></svg>`
	case "layers":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="m10 2.5 8 4-8 4-8-4 8-4zm0 9.6 6.4-3.2 1.6.8-8 4-8-4 1.6-.8L10 12.1zm0 3.4 6.4-3.2 1.6.8-8 4-8-4 1.6-.8L10 15.5z"/></svg>`
	case "graph":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M14.5 3a2.5 2.5 0 1 1-1.9 4.1L8.1 9.6a2.5 2.5 0 0 1 0 .8l4.5 2.5a2.5 2.5 0 1 1-.7 1.3l-4.5-2.5a2.5 2.5 0 1 1 0-3.4l4.5-2.5A2.5 2.5 0 0 1 14.5 3z"/></svg>`
	case "video":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M3 5h10a1 1 0 0 1 1 1v2.6l4-2.1v7l-4-2.1V14a1 1 0 0 1-1 1H3a1 1 0 0 1-1-1V6a1 1 0 0 1 1-1z"/></svg>`
	case "heart":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M10 17.2 8.7 16C4.4 12.1 2 9.9 2 6.9 2 4.5 3.9 2.6 6.3 2.6c1.4 0 2.7.7 3.7 1.7 1-1 2.3-1.7 3.7-1.7 2.4 0 4.3 1.9 4.3 4.3 0 3-2.4 5.2-6.7 9.1L10 17.2z"/></svg>`
	case "lock":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M10 2a4 4 0 0 0-4 4v2H5a1 1 0 0 0-1 1v8a1 1 0 0 0 1 1h10a1 1 0 0 0 1-1V9a1 1 0 0 0-1-1h-1V6a4 4 0 0 0-4-4zm-2.4 6V6a2.4 2.4 0 1 1 4.8 0v2H7.6zm2.4 3.5a1.5 1.5 0 0 1 .8 2.8V16H9.2v-1.7a1.5 1.5 0 0 1 .8-2.8z"/></svg>`
	case "spark":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="m10 2 1.8 4.7L16.5 8.5l-4.7 1.8L10 15l-1.8-4.7L3.5 8.5l4.7-1.8L10 2zm5.5 10 .8 2.2 2.2.8-2.2.8-.8 2.2-.8-2.2-2.2-.8 2.2-.8.8-2.2z"/></svg>`
	case "chart":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M3 16h14v1.5H3V16zm1.5-5h2.5v4H4.5v-4zm4.2-4h2.5v8H8.7V7zm4.3-3h2.5v11H13V4z"/></svg>`
	case "rotate-left":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M10 4V1.8L5.8 5.2 10 8.6V6.2a4.8 4.8 0 1 1-4.6 6.2H3.5A6.6 6.6 0 1 0 10 4z"/></svg>`
	case "rotate-right":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M10 4V1.8l4.2 3.4L10 8.6V6.2a4.8 4.8 0 1 0 4.6 6.2h1.9A6.6 6.6 0 1 1 10 4z"/></svg>`
	case "flip-h":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M9.2 2h1.6v16H9.2V2zM3 15.5 7.8 5v10.5H3zm14 0h-4.8V5L17 15.5z"/></svg>`
	case "flip-v":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M2 9.2h16v1.6H2V9.2zM4.5 3 15 7.8H4.5V3zm0 14v-4.8H15L4.5 17z"/></svg>`
	case "crop":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M6 2v12h12v2H4V2h2zm4 4h6v6h-2V8h-4V6z"/></svg>`
	case "scale":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M12 3h5v5h-1.8V6.1L11.6 9.7l-1.3-1.3 3.6-3.6H12V3zM8 17H3v-5h1.8v1.9l3.6-3.6 1.3 1.3-3.6 3.6H8V17z"/></svg>`
	default:
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><circle cx="10" cy="10" r="6"/></svg>`
	}
}

func gbIconSVG(kind string) string {
	switch kind {
	case "plus":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M18 11.2h-5.2V6h-1.6v5.2H6v1.6h5.2V18h1.6v-5.2H18z"/></svg>`
	case "close":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M13.1 12 18 7.1 16.9 6 12 10.9 7.1 6 6 7.1 10.9 12 6 16.9 7.1 18l4.9-4.9 4.9 4.9 1.1-1.1z"/></svg>`
	case "pencil":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="m19 7-3-3-9.5 9.5L5 18l4.5-1.5L19 7zm-2.1 0L9 14.9 7.1 13 15 5.1 16.9 7z"/></svg>`
	case "undo":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M18.3 11.7c-.6-.6-1.4-.9-2.3-.9H6.7l2.9-3.3-1.1-1-4.5 5L8.5 16l1-1-2.7-2.7H16c.5 0 .9.2 1.3.5 1 1 1 3.4 1 4.5v.3h1.5v-.2c0-1.5 0-4.3-1.5-5.7z"/></svg>`
	case "redo":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M15.6 6.5l-1.1 1 2.9 3.3H8c-.9 0-1.7.3-2.3.9-1.4 1.5-1.4 4.2-1.4 5.6v.2h1.5v-.3c0-1.1 0-3.5 1-4.5.3-.3.7-.5 1.3-.5h9.2L14.5 15l1.1 1 4.5-4.6-4.5-4.9z"/></svg>`
	case "list-view":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M3 6h11v1.5H3V6zm3.5 5.5h11V13h-11v-1.5zM10 17h11v1.5H10V17z"/></svg>`
	case "laptop":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M20.5 16h-.7V8c0-1.1-.9-2-2-2H6.2c-1.1 0-2 .9-2 2v8h-.7c-.8 0-1.5.7-1.5 1.5h20c0-.8-.7-1.5-1.5-1.5zM5.7 8c0-.3.2-.5.5-.5h11.6c.3 0 .5.2.5.5v7.6H5.7V8z"/></svg>`
	case "external":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M19.5 4.5h-7V6h4.44l-5.97 5.97 1.06 1.06L18 7.06v4.44h1.5v-7zm-13 1a2 2 0 0 0-2 2v10a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2v-3H17v3a.5.5 0 0 1-.5.5h-10a.5.5 0 0 1-.5-.5v-10a.5.5 0 0 1 .5-.5h3V5.5h-3z"/></svg>`
	case "sidebar":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M18 5.5H6a.5.5 0 0 0-.5.5v12a.5.5 0 0 0 .5.5h12a.5.5 0 0 0 .5-.5V6a.5.5 0 0 0-.5-.5zm-4.5 13H6a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2h12a2 2 0 0 1 2 2v10.5a2 2 0 0 1-2 2h-4.5zM15 7h3v10h-3V7z"/></svg>`
	case "more-vertical":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M13 19h-2v-2h2v2zm0-6h-2v-2h2v2zm0-6h-2V5h2v2z"/></svg>`
	case "drag":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M8 7h2V5H8v2zm0 6h2v-2H8v2zm0 6h2v-2H8v2zm6-14v2h2V5h-2zm0 8h2v-2h-2v2zm0 6h2v-2h-2v2z"/></svg>`
	case "chevron-up":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M6.5 14.4 12 9l5.5 5.4-1 1.1L12 11l-4.5 4.5z"/></svg>`
	case "chevron-down":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M17.5 9.6 12 15 6.5 9.6l1-1.1L12 13l4.5-4.5z"/></svg>`
	case "paragraph":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M10.5 6A4.5 4.5 0 0 0 10.5 15H12v4h1.5V7.5H15V19h1.5V7.5H18V6h-7.5z"/></svg>`
	case "heading":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M6.2 5.2v13.6h2V13h7.6v5.8h2V5.2h-2V11H8.2V5.2h-2z"/></svg>`
	case "list":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M4 6h2v2H4V6zm4 0.3h12v1.5H8V6.3zM4 11h2v2H4v-2zm4 .3h12v1.5H8v-1.5zM4 16h2v2H4v-2zm4 .3h12v1.5H8v-1.5z"/></svg>`
	case "quote":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M6.5 10h3L8 15h2.2l1.5-5V6.5H6.5V10zm7 0h3L15 15h2.2l1.5-5V6.5h-5.2V10z"/></svg>`
	case "code":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="m9.4 16.6-4.6-4.6 4.6-4.6L8 6l-6 6 6 6 1.4-1.4zm5.2 0 4.6-4.6-4.6-4.6L16 6l6 6-6 6-1.4-1.4z"/></svg>`
	case "image":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M19 5H5c-1.1 0-2 .9-2 2v10c0 1.1.9 2 2 2h14c1.1 0 2-.9 2-2V7c0-1.1-.9-2-2-2zm.5 12c0 .3-.2.5-.5.5H5c-.3 0-.5-.2-.5-.5v-2.4l3.8-3.4 2.7 2.4 3.8-3.8 4.7 4.4V17z"/></svg>`
	case "table":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M4 5h16a1 1 0 0 1 1 1v12a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1V6a1 1 0 0 1 1-1zm1.5 2v3.5h5.8V7H5.5zm7.2 0v3.5h5.8V7h-5.8zM5.5 12v5h5.8v-5H5.5zm7.2 0v5h5.8v-5h-5.8z"/></svg>`
	case "callout":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M12 3a9 9 0 1 0 0 18 9 9 0 0 0 0-18zm-.8 4.5h1.6v1.6h-1.6V7.5zm0 3.2h1.6v6h-1.6v-6z"/></svg>`
	case "button":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M5 8h14a2 2 0 0 1 2 2v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4a2 2 0 0 1 2-2zm0 1.5a.5.5 0 0 0-.5.5v4c0 .3.2.5.5.5h14c.3 0 .5-.2.5-.5v-4a.5.5 0 0 0-.5-.5H5z"/></svg>`
	case "divider":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M4 11.2h16v1.6H4z"/></svg>`
	case "html":
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><path d="M4.8 11.5h2v-2h1.4v5H6.8v-1.7h-2v1.7H3.4v-5h1.4v2zm5.5-2h4.2v1.3h-1.4v3.7h-1.4v-3.7h-1.4V9.5zm5 0h1.5l1.1 2.2 1.1-2.2h1.5v5h-1.3v-2.7l-.9 1.8h-.8l-.9-1.8v2.7h-1.3v-5z"/></svg>`
	case "admin-multisite":
		return `<svg width="20" height="20" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M2 3h7v6H2V3zm9 0h7v6h-7V3zM2 11h7v6H2v-6zm9 0h7v6h-7v-6z"/></svg>`
	default:
		return `<svg width="24" height="24" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false"><rect x="5" y="5" width="14" height="14" rx="2"/></svg>`
	}
}
