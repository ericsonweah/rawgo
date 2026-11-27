package admin

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// ContentStatus represents the explicit editorial publishing workflow state.
type ContentStatus string

const (
	StatusDraft     ContentStatus = "draft"
	StatusInReview  ContentStatus = "in_review"
	StatusScheduled ContentStatus = "scheduled"
	StatusPublished ContentStatus = "published"
	StatusArchived  ContentStatus = "archived"
	StatusTrash     ContentStatus = "trash"
)

// ValidContentStatus reports whether st is a recognized editorial status.
func ValidContentStatus(st ContentStatus) bool {
	switch st {
	case StatusDraft, StatusInReview, StatusScheduled, StatusPublished, StatusArchived, StatusTrash:
		return true
	default:
		return false
	}
}

// CanTransitionContentStatus enforces the editorial workflow state machine:
//   - draft     -> draft, in_review, scheduled, published, archived, trash
//   - in_review -> draft, in_review, scheduled, published, archived, trash
//   - scheduled -> draft, in_review, scheduled, published, archived, trash
//   - published -> draft, published, archived, trash
//   - archived  -> draft, archived, trash
//   - trash     -> draft, in_review, trash
func CanTransitionContentStatus(from, to ContentStatus) bool {
	if !ValidContentStatus(from) || !ValidContentStatus(to) {
		return false
	}
	if from == to {
		return true
	}
	if to == StatusTrash {
		return true
	}
	switch from {
	case StatusDraft, StatusInReview, StatusScheduled:
		return true
	case StatusPublished:
		return to == StatusDraft || to == StatusArchived
	case StatusArchived:
		return to == StatusDraft
	case StatusTrash:
		return to == StatusDraft || to == StatusInReview
	default:
		return false
	}
}

// ContentTypeSpec defines a structured publishing content type (e.g., "post", "page", "changelog").
// Unlike WordPress's untyped wp_postmeta EAV model, custom fields are explicitly typed and validated.
type ContentTypeSpec struct {
	Slug               string      `json:"slug"`
	Title              string      `json:"title"`
	SingularTitle      string      `json:"singular_title"`
	Hierarchical       bool        `json:"hierarchical,omitempty"`
	SupportsBlocks     bool        `json:"supports_blocks"`
	SupportsExcerpt    bool        `json:"supports_excerpt"`
	SupportsMedia      bool        `json:"supports_media"`
	Taxonomies         []string    `json:"taxonomies,omitempty"`
	Fields             []FieldSpec `json:"fields,omitempty"`
	RequiredPermission string      `json:"required_permission,omitempty"`
}

// DefaultContentTypes returns the built-in structured Posts and Pages specs.
func DefaultContentTypes() []ContentTypeSpec {
	return []ContentTypeSpec{
		{
			Slug:            "post",
			Title:           "Posts",
			SingularTitle:   "Post",
			SupportsBlocks:  true,
			SupportsExcerpt: true,
			SupportsMedia:   true,
			Taxonomies:      []string{"category", "tag"},
			Fields: []FieldSpec{
				{Name: "seo_title", Label: "SEO Title", Type: FieldText, Searchable: true},
				{Name: "canonical_url", Label: "Canonical URL", Type: FieldURL},
				{Name: "featured", Label: "Featured Story", Type: FieldBoolean, Filterable: true},
			},
		},
		{
			Slug:            "page",
			Title:           "Pages",
			SingularTitle:   "Page",
			Hierarchical:    true,
			SupportsBlocks:  true,
			SupportsExcerpt: true,
			SupportsMedia:   true,
			Fields: []FieldSpec{
				{
					Name:  "layout_template",
					Label: "Layout Template",
					Type:  FieldSelect,
					Options: []FieldOption{
						{Value: "default", Label: "Default Page"},
						{Value: "landing", Label: "Full-Width Landing"},
						{Value: "docs", Label: "Documentation Article"},
					},
					Default: "default",
				},
				{Name: "seo_title", Label: "SEO Title", Type: FieldText, Searchable: true},
			},
		},
	}
}

// ContentBlock represents a structured editorial block compatible with RawGo Studio (<raw-editor>).
type ContentBlock struct {
	ID       string            `json:"id"`
	Type     string            `json:"type"` // paragraph | heading | quote | code | list | callout | image | divider | table | button | columns | markdown
	Level    int               `json:"level,omitempty"`
	Text     string            `json:"text,omitempty"`
	Items    []string          `json:"items,omitempty"`
	Headers  []string          `json:"headers,omitempty"`
	Rows     [][]string        `json:"rows,omitempty"`
	Ordered  bool              `json:"ordered,omitempty"`
	Language string            `json:"language,omitempty"`
	URL      string            `json:"url,omitempty"`
	Alt      string            `json:"alt,omitempty"`
	Caption  string            `json:"caption,omitempty"`
	Tone     string            `json:"tone,omitempty"`
	Attrs    map[string]string `json:"attrs,omitempty"`
}

// CountContentWords computes total word count and estimated reading minutes (~200 wpm) across blocks.
func CountContentWords(blocks []ContentBlock) (words int, readingMinutes int) {
	for _, blk := range blocks {
		words += len(strings.Fields(blk.Text))
		words += len(strings.Fields(blk.Caption))
		for _, it := range blk.Items {
			words += len(strings.Fields(it))
		}
		for _, h := range blk.Headers {
			words += len(strings.Fields(h))
		}
		for _, row := range blk.Rows {
			for _, cell := range row {
				words += len(strings.Fields(cell))
			}
		}
	}
	if words > 0 {
		readingMinutes = max(1, (words+199)/200)
	}
	return words, readingMinutes
}

// NormalizeAndValidateBlocks sanitizes block types, assigns deterministic/random IDs where missing,
// and validates URLs against script-injection schemes.
func NormalizeAndValidateBlocks(blocks []ContentBlock) ([]ContentBlock, error) {
	return NormalizeAndValidateBlocksWithCustom(blocks, nil)
}

// NormalizeAndValidateBlocksWithCustom validates standard and registered custom ContentBlocks.
func NormalizeAndValidateBlocksWithCustom(blocks []ContentBlock, custom map[string]CustomBlockSpec) ([]ContentBlock, error) {
	out := make([]ContentBlock, 0, len(blocks))
	for i, b := range blocks {
		b.Type = strings.ToLower(strings.TrimSpace(b.Type))
		if b.Type == "" {
			b.Type = "paragraph"
		}
		switch b.Type {
		case "paragraph", "heading", "quote", "code", "list", "callout", "image", "divider", "table", "button", "columns", "markdown":
		default:
			if custom == nil {
				return nil, fmt.Errorf("unsupported block type %q at index %d", b.Type, i)
			}
			if _, ok := custom[b.Type]; !ok {
				return nil, fmt.Errorf("unsupported block type %q at index %d", b.Type, i)
			}
		}
		if strings.TrimSpace(b.ID) == "" {
			b.ID = fmt.Sprintf("blk_%d_%s", i+1, newRandomID(""))[:16]
		}
		if b.Type == "heading" && (b.Level < 1 || b.Level > 6) {
			b.Level = 2
		}
		if b.URL != "" && !IsSafeHrefOrSrc(b.URL) {
			return nil, fmt.Errorf("unsafe URL scheme in block %q", b.ID)
		}
		out = append(out, b)
	}
	return out, nil
}

// IsSafeHrefOrSrc allows only http://, https://, mailto:, relative /, or fragment # URLs.
func IsSafeHrefOrSrc(rawURL string) bool {
	u := strings.TrimSpace(rawURL)
	if u == "" {
		return true
	}
	low := strings.ToLower(u)
	if strings.HasPrefix(low, "http://") ||
		strings.HasPrefix(low, "https://") ||
		strings.HasPrefix(low, "mailto:") ||
		(strings.HasPrefix(low, "/") && !strings.HasPrefix(low, "//")) ||
		strings.HasPrefix(low, "#") {
		return true
	}
	return false
}

// RenderBlocksHTML renders structured ContentBlocks into semantic, XSS-safe HTML5.
func RenderBlocksHTML(blocks []ContentBlock) string {
	rendered, _ := RenderBlocksHTMLWithCustom(context.Background(), blocks, nil)
	return rendered
}

// RenderBlocksHTMLWithCustom renders standard ContentBlocks plus registered CustomBlockSpecs,
// passing custom block HTML through SanitizeCustomBlockHTML.
func RenderBlocksHTMLWithCustom(ctx context.Context, blocks []ContentBlock, custom map[string]CustomBlockSpec) (string, error) {
	var b strings.Builder
	for _, blk := range blocks {
		if custom != nil {
			if spec, ok := custom[blk.Type]; ok && spec.Render != nil {
				rawCustom, err := spec.Render(ctx, blk)
				if err != nil {
					return "", fmt.Errorf("custom block %q (%s) failed: %w", blk.Type, blk.ID, err)
				}
				b.WriteString(SanitizeCustomBlockHTML(rawCustom))
				b.WriteString("\n")
				continue
			}
		}
		switch blk.Type {
		case "heading":
			lvl := blk.Level
			if lvl < 1 || lvl > 6 {
				lvl = 2
			}
			fmt.Fprintf(&b, "<h%d id=%q>%s</h%d>\n", lvl, html.EscapeString(Slugify(blk.Text)), html.EscapeString(blk.Text), lvl)
		case "quote":
			b.WriteString("<blockquote><p>")
			b.WriteString(html.EscapeString(blk.Text))
			b.WriteString("</p>")
			if blk.Caption != "" {
				b.WriteString("<cite>")
				b.WriteString(html.EscapeString(blk.Caption))
				b.WriteString("</cite>")
			}
			b.WriteString("</blockquote>\n")
		case "code":
			lang := Slugify(blk.Language)
			if lang != "" {
				fmt.Fprintf(&b, "<pre><code class=\"language-%s\">%s</code></pre>\n", html.EscapeString(lang), html.EscapeString(blk.Text))
			} else {
				fmt.Fprintf(&b, "<pre><code>%s</code></pre>\n", html.EscapeString(blk.Text))
			}
		case "list":
			tag := "ul"
			if blk.Ordered {
				tag = "ol"
			}
			b.WriteString("<" + tag + ">")
			for _, item := range blk.Items {
				if strings.TrimSpace(item) == "" {
					continue
				}
				b.WriteString("<li>")
				b.WriteString(html.EscapeString(item))
				b.WriteString("</li>")
			}
			b.WriteString("</" + tag + ">\n")
		case "callout":
			tone := Slugify(blk.Tone)
			if tone == "" {
				tone = "info"
			}
			fmt.Fprintf(&b, "<aside class=\"rg-callout rg-callout-%s\" role=\"note\"><p>%s</p></aside>\n",
				html.EscapeString(tone), html.EscapeString(blk.Text))
		case "image":
			if IsSafeHrefOrSrc(blk.URL) && blk.URL != "" {
				b.WriteString("<figure>")
				fmt.Fprintf(&b, "<img src=%q alt=%q loading=\"lazy\">", html.EscapeString(blk.URL), html.EscapeString(blk.Alt))
				if blk.Caption != "" {
					fmt.Fprintf(&b, "<figcaption>%s</figcaption>", html.EscapeString(blk.Caption))
				}
				b.WriteString("</figure>\n")
			}
		case "divider":
			b.WriteString("<hr>\n")
		case "table":
			capText := blk.Caption
			if capText == "" {
				capText = "Data table"
			}
			fmt.Fprintf(&b, "<div class=\"rg-table-wrap\" tabindex=\"0\" role=\"region\" aria-label=%q><table class=\"rg-table\"><caption>%s</caption>",
				html.EscapeString(capText), html.EscapeString(capText))
			if len(blk.Headers) > 0 {
				b.WriteString("<thead><tr>")
				for _, h := range blk.Headers {
					fmt.Fprintf(&b, "<th scope=\"col\">%s</th>", html.EscapeString(h))
				}
				b.WriteString("</tr></thead>")
			}
			b.WriteString("<tbody>")
			for _, row := range blk.Rows {
				b.WriteString("<tr>")
				for _, cell := range row {
					fmt.Fprintf(&b, "<td>%s</td>", html.EscapeString(cell))
				}
				b.WriteString("</tr>")
			}
			b.WriteString("</tbody></table></div>\n")
		case "button":
			if IsSafeHrefOrSrc(blk.URL) && blk.URL != "" {
				btnCls := "rg-btn rg-btn-primary"
				if blk.Tone == "secondary" || blk.Tone == "neutral" {
					btnCls = "rg-btn"
				}
				lbl := blk.Text
				if strings.TrimSpace(lbl) == "" {
					lbl = blk.URL
				}
				fmt.Fprintf(&b, "<p><a class=%q href=%q>%s</a></p>\n", btnCls, html.EscapeString(blk.URL), html.EscapeString(lbl))
			}
		case "columns":
			b.WriteString("<div class=\"rg-grid-2col\"><div><p>")
			b.WriteString(html.EscapeString(blk.Text))
			b.WriteString("</p></div><div><p>")
			b.WriteString(html.EscapeString(blk.Caption))
			b.WriteString("</p></div></div>\n")
		case "markdown":
			b.WriteString(renderSafeMarkdownSubsetHTML(blk.Text))
		default:
			b.WriteString("<p>")
			b.WriteString(html.EscapeString(blk.Text))
			b.WriteString("</p>\n")
		}
	}
	return b.String(), nil
}

func renderSafeMarkdownSubsetHTML(src string) string {
	var out strings.Builder
	lines := strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n")
	inList := false
	closeList := func() {
		if inList {
			out.WriteString("</ul>\n")
			inList = false
		}
	}
	for _, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			closeList()
			continue
		}
		if strings.HasPrefix(line, "### ") {
			closeList()
			txt := strings.TrimSpace(strings.TrimPrefix(line, "### "))
			fmt.Fprintf(&out, "<h3 id=%q>%s</h3>\n", html.EscapeString(Slugify(txt)), renderSafeInlineMarkdown(txt))
		} else if strings.HasPrefix(line, "## ") {
			closeList()
			txt := strings.TrimSpace(strings.TrimPrefix(line, "## "))
			fmt.Fprintf(&out, "<h2 id=%q>%s</h2>\n", html.EscapeString(Slugify(txt)), renderSafeInlineMarkdown(txt))
		} else if strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* ") {
			if !inList {
				out.WriteString("<ul>")
				inList = true
			}
			out.WriteString("<li>" + renderSafeInlineMarkdown(strings.TrimSpace(line[2:])) + "</li>")
		} else if strings.HasPrefix(line, "> ") {
			closeList()
			out.WriteString("<blockquote><p>" + renderSafeInlineMarkdown(strings.TrimSpace(line[2:])) + "</p></blockquote>\n")
		} else {
			closeList()
			out.WriteString("<p>" + renderSafeInlineMarkdown(line) + "</p>\n")
		}
	}
	closeList()
	return out.String()
}

var (
	mdCodeRe   = regexp.MustCompile("`([^`]+)`")
	mdBoldRe   = regexp.MustCompile(`\*\*([^*]+)\*\*`)
	mdItalicRe = regexp.MustCompile(`\*([^*]+)\*`)
	mdLinkRe   = regexp.MustCompile(`\[([^\]]+)\]\(([^)]+)\)`)
)

func renderSafeInlineMarkdown(raw string) string {
	esc := html.EscapeString(raw)
	esc = mdCodeRe.ReplaceAllString(esc, "<code>$1</code>")
	esc = mdBoldRe.ReplaceAllString(esc, "<strong>$1</strong>")
	esc = mdItalicRe.ReplaceAllString(esc, "<em>$1</em>")
	esc = mdLinkRe.ReplaceAllStringFunc(esc, func(m string) string {
		sub := mdLinkRe.FindStringSubmatch(m)
		if len(sub) != 3 {
			return m
		}
		href := html.UnescapeString(sub[2])
		if !IsSafeHrefOrSrc(href) {
			return sub[1]
		}
		return fmt.Sprintf("<a href=%q>%s</a>", html.EscapeString(href), sub[1])
	})
	return esc
}

// ContentItem represents a structured CMS entry (Post, Page, or custom ContentTypeSpec).
type ContentItem struct {
	ID              string                        `json:"id"`
	Type            string                        `json:"type"`
	TenantID        string                        `json:"tenant_id,omitempty"`
	ParentID        string                        `json:"parent_id,omitempty"`
	Title           string                        `json:"title"`
	Slug            string                        `json:"slug"`
	Excerpt         string                        `json:"excerpt,omitempty"`
	Status          ContentStatus                 `json:"status"`
	PreviousStatus  ContentStatus                 `json:"previous_status,omitempty"`
	Visibility      string                        `json:"visibility,omitempty"` // public (default) | private | password
	PasswordHash    string                        `json:"password_hash,omitempty"`
	Sticky          bool                          `json:"sticky,omitempty"`
	CommentStatus   string                        `json:"comment_status,omitempty"` // open (default) | closed
	MenuOrder       int                           `json:"menu_order,omitempty"`
	AuthorID        string                        `json:"author_id"`
	AuthorName      string                        `json:"author_name,omitempty"`
	Blocks          []ContentBlock                `json:"blocks"`
	RenderedHTML    string                        `json:"rendered_html"`
	Fields          Record                        `json:"fields,omitempty"`
	TermIDs         []string                      `json:"term_ids,omitempty"`
	FeaturedMediaID string                        `json:"featured_media_id,omitempty"`
	Locale          string                        `json:"locale,omitempty"`
	Translations    map[string]ContentTranslation `json:"translations,omitempty"`
	PublishAt       *time.Time                    `json:"publish_at,omitempty"`
	PublishedAt     *time.Time                    `json:"published_at,omitempty"`
	TrashedAt       *time.Time                    `json:"trashed_at,omitempty"`
	CurrentRevision int                           `json:"current_revision"`
	CreatedAt       time.Time                     `json:"created_at"`
	UpdatedAt       time.Time                     `json:"updated_at"`
}

// ContentRevision captures an immutable point-in-time snapshot of a ContentItem.
type ContentRevision struct {
	Revision      int            `json:"revision"`
	ContentID     string         `json:"content_id"`
	Title         string         `json:"title"`
	Slug          string         `json:"slug"`
	Excerpt       string         `json:"excerpt,omitempty"`
	Status        ContentStatus  `json:"status"`
	Visibility    string         `json:"visibility,omitempty"`
	Sticky        bool           `json:"sticky,omitempty"`
	CommentStatus string         `json:"comment_status,omitempty"`
	MenuOrder     int            `json:"menu_order,omitempty"`
	Blocks        []ContentBlock `json:"blocks"`
	Fields        Record         `json:"fields,omitempty"`
	TermIDs       []string       `json:"term_ids,omitempty"`
	AuthorID      string         `json:"author_id"`
	ChangeNote    string         `json:"change_note,omitempty"`
	CreatedAt     time.Time      `json:"created_at"`
}

// RevisionDiff summarizes structural differences between two ContentRevisions.
type RevisionDiff struct {
	ContentID      string   `json:"content_id"`
	FromRevision   int      `json:"from_revision"`
	ToRevision     int      `json:"to_revision"`
	TitleChanged   bool     `json:"title_changed"`
	SlugChanged    bool     `json:"slug_changed"`
	ExcerptChanged bool     `json:"excerpt_changed"`
	StatusChanged  bool     `json:"status_changed"`
	FieldsChanged  int      `json:"fields_changed"`
	BlocksAdded    int      `json:"blocks_added"`
	BlocksRemoved  int      `json:"blocks_removed"`
	BlocksEdited   int      `json:"blocks_edited"`
	SummaryLines   []string `json:"summary_lines"`
}

func blocksDiffer(a, b ContentBlock) bool {
	if a.Type != b.Type || a.Text != b.Text || a.Level != b.Level || a.Ordered != b.Ordered ||
		a.Language != b.Language || a.URL != b.URL || a.Alt != b.Alt || a.Caption != b.Caption || a.Tone != b.Tone {
		return true
	}
	if !slices.Equal(a.Items, b.Items) || !slices.Equal(a.Headers, b.Headers) || len(a.Rows) != len(b.Rows) {
		return true
	}
	for i := range a.Rows {
		if !slices.Equal(a.Rows[i], b.Rows[i]) {
			return true
		}
	}
	if len(a.Attrs) != len(b.Attrs) {
		return true
	}
	for k, v := range a.Attrs {
		if b.Attrs[k] != v {
			return true
		}
	}
	return false
}

// CompareRevisions computes a structured diff between revA and revB.
func CompareRevisions(a, b ContentRevision) RevisionDiff {
	diff := RevisionDiff{
		ContentID:    b.ContentID,
		FromRevision: a.Revision,
		ToRevision:   b.Revision,
	}
	if a.Title != b.Title {
		diff.TitleChanged = true
		diff.SummaryLines = append(diff.SummaryLines, fmt.Sprintf("Title: %q -> %q", a.Title, b.Title))
	}
	if a.Slug != b.Slug {
		diff.SlugChanged = true
		diff.SummaryLines = append(diff.SummaryLines, fmt.Sprintf("Slug: %q -> %q", a.Slug, b.Slug))
	}
	if a.Excerpt != b.Excerpt {
		diff.ExcerptChanged = true
		diff.SummaryLines = append(diff.SummaryLines, "Excerpt updated")
	}
	if a.Status != b.Status {
		diff.StatusChanged = true
		diff.SummaryLines = append(diff.SummaryLines, fmt.Sprintf("Status: %s -> %s", a.Status, b.Status))
	}
	seenFields := make(map[string]bool)
	for k := range a.Fields {
		seenFields[k] = true
	}
	for k := range b.Fields {
		seenFields[k] = true
	}
	fieldKeys := make([]string, 0, len(seenFields))
	for k := range seenFields {
		fieldKeys = append(fieldKeys, k)
	}
	slices.Sort(fieldKeys)
	for _, k := range fieldKeys {
		va := fmt.Sprint(a.Fields[k])
		vb := fmt.Sprint(b.Fields[k])
		if va != vb {
			diff.FieldsChanged++
			diff.SummaryLines = append(diff.SummaryLines, fmt.Sprintf("Field %s: %q -> %q", k, va, vb))
		}
	}

	aByID := make(map[string]ContentBlock, len(a.Blocks))
	for _, blk := range a.Blocks {
		aByID[blk.ID] = blk
	}
	bByID := make(map[string]ContentBlock, len(b.Blocks))
	for _, blk := range b.Blocks {
		bByID[blk.ID] = blk
		prev, existed := aByID[blk.ID]
		if !existed {
			diff.BlocksAdded++
			diff.SummaryLines = append(diff.SummaryLines, fmt.Sprintf("+ Added %s block (%s)", blk.Type, blk.ID))
		} else if blocksDiffer(prev, blk) {
			diff.BlocksEdited++
			diff.SummaryLines = append(diff.SummaryLines, fmt.Sprintf("~ Updated %s block (%s)", blk.Type, blk.ID))
		}
	}
	for _, blk := range a.Blocks {
		if _, stillPresent := bByID[blk.ID]; !stillPresent {
			diff.BlocksRemoved++
			diff.SummaryLines = append(diff.SummaryLines, fmt.Sprintf("- Removed %s block (%s)", blk.Type, blk.ID))
		}
	}
	if len(diff.SummaryLines) == 0 {
		diff.SummaryLines = []string{"No structural changes between revisions."}
	}
	return diff
}

// TaxonomySpec declares a content classification scheme (e.g., hierarchical "category" or flat "tag").
type TaxonomySpec struct {
	Slug          string `json:"slug"`
	Title         string `json:"title"`
	SingularTitle string `json:"singular_title"`
	Hierarchical  bool   `json:"hierarchical"`
}

// DefaultTaxonomies returns built-in Categories and Tags.
func DefaultTaxonomies() []TaxonomySpec {
	return []TaxonomySpec{
		{Slug: "category", Title: "Categories", SingularTitle: "Category", Hierarchical: true},
		{Slug: "tag", Title: "Tags", SingularTitle: "Tag", Hierarchical: false},
	}
}

// Term represents an entry inside a TaxonomySpec.
type Term struct {
	ID          string    `json:"id"`
	Taxonomy    string    `json:"taxonomy"`
	TenantID    string    `json:"tenant_id,omitempty"`
	ParentID    string    `json:"parent_id,omitempty"`
	Name        string    `json:"name"`
	Slug        string    `json:"slug"`
	Description string    `json:"description,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

// MenuItem represents a single link or nested node in a NavigationMenu.
type MenuItem struct {
	ID        string     `json:"id"`
	Label     string     `json:"label"`
	URL       string     `json:"url"`
	ContentID string     `json:"content_id,omitempty"`
	Target    string     `json:"target,omitempty"` // _self | _blank
	Children  []MenuItem `json:"children,omitempty"`
}

// NavigationMenu represents a named site navigation menu (e.g., "primary", "footer").
type NavigationMenu struct {
	Location  string     `json:"location"`
	TenantID  string     `json:"tenant_id,omitempty"`
	Title     string     `json:"title"`
	Items     []MenuItem `json:"items"`
	UpdatedAt time.Time  `json:"updated_at"`
}

// CMSState holds in-memory/SQL/replicated/file-persisted CMS entities (content, revisions, autosaves, terms, menus, comments, users, roles, preferences, settings, forms, webhooks).
type CMSState struct {
	mu              sync.RWMutex
	path            string
	backend         CMSBackend
	replicator      ClusterReplicator
	Content         map[string]ContentItem            `json:"content"`
	Revisions       map[string][]ContentRevision      `json:"revisions"`
	Autosaves       map[string]ContentAutosave        `json:"autosaves,omitempty"`
	Terms           map[string]Term                   `json:"terms"`
	Menus           map[string]NavigationMenu         `json:"menus"`
	Settings        map[string]Record                 `json:"settings"`
	Comments        map[string]Comment                `json:"comments,omitempty"`
	Users           map[string]UserAccount            `json:"users,omitempty"`
	Roles           map[string]RoleSpec               `json:"roles,omitempty"`
	UserPrefs       map[string]ScreenPreference       `json:"user_prefs,omitempty"`
	Forms           map[string]FormSpec               `json:"forms,omitempty"`
	FormSubmissions map[string]FormSubmission         `json:"form_submissions,omitempty"`
	Webhooks        map[string]WebhookEndpoint        `json:"webhooks,omitempty"`
	Analytics       map[string]ContentAnalyticsMetric `json:"analytics,omitempty"`
}

// NewCMSState creates an in-memory CMSState, optionally persisted atomically to jsonPath when non-empty.
func NewCMSState(jsonPath string) (*CMSState, error) {
	st := &CMSState{
		Content:         make(map[string]ContentItem),
		Revisions:       make(map[string][]ContentRevision),
		Autosaves:       make(map[string]ContentAutosave),
		Terms:           make(map[string]Term),
		Menus:           make(map[string]NavigationMenu),
		Settings:        make(map[string]Record),
		Comments:        make(map[string]Comment),
		Users:           make(map[string]UserAccount),
		Roles:           make(map[string]RoleSpec),
		UserPrefs:       make(map[string]ScreenPreference),
		Forms:           make(map[string]FormSpec),
		FormSubmissions: make(map[string]FormSubmission),
		Webhooks:        make(map[string]WebhookEndpoint),
		Analytics:       make(map[string]ContentAnalyticsMetric),
	}
	if strings.TrimSpace(jsonPath) != "" {
		clean := filepath.Clean(strings.TrimSpace(jsonPath))
		if err := os.MkdirAll(filepath.Dir(clean), 0o700); err != nil {
			return nil, err
		}
		st.path = clean
		if raw, err := os.ReadFile(clean); err == nil && len(bytes.TrimSpace(raw)) > 0 {
			if err := json.Unmarshal(raw, st); err != nil {
				return nil, fmt.Errorf("admin: corrupt CMSState file %q: %w", clean, err)
			}
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	return st, nil
}

func (s *CMSState) persistLocked() error {
	if s.backend != nil {
		if err := s.backend.PersistCMSState(context.Background(), s); err != nil {
			return err
		}
	}
	if s.replicator != nil {
		raw, err := json.Marshal(s)
		if err != nil {
			return err
		}
		if err := s.replicator.ProposeAdminState(context.Background(), "admin/cms_state", raw); err != nil {
			return err
		}
	}
	if s.path == "" {
		return nil
	}
	raw, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(s.path, raw, 0o600)
}

// MediaItem describes an uploaded media asset managed by the Media Library.
type MediaItem struct {
	ID          string    `json:"id"`
	TenantID    string    `json:"tenant_id,omitempty"`
	Filename    string    `json:"filename"`
	Title       string    `json:"title,omitempty"`
	MIMEType    string    `json:"mime_type"`
	SizeBytes   int64     `json:"size_bytes"`
	SHA256      string    `json:"sha256"`
	Width       int       `json:"width,omitempty"`
	Height      int       `json:"height,omitempty"`
	AltText     string    `json:"alt_text,omitempty"`
	Caption     string    `json:"caption,omitempty"`
	Description string    `json:"description,omitempty"`
	UploadedBy  string    `json:"uploaded_by,omitempty"`
	URL         string    `json:"url"`
	ThumbURL    string    `json:"thumb_url,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

// MediaStore manages safe binary media uploads, metadata updates, and blob retrieval.
type MediaStore interface {
	Put(ctx context.Context, tenantID, filename, altText, caption, actorID string, data []byte) (MediaItem, error)
	List(ctx context.Context, tenantID, search string) ([]MediaItem, error)
	Get(ctx context.Context, tenantID, id string) (MediaItem, []byte, error)
	UpdateMeta(ctx context.Context, tenantID, id, altText, caption string) (MediaItem, error)
	Delete(ctx context.Context, tenantID, id string) error
}

var defaultAllowedMediaMIMEs = []string{
	"image/png",
	"image/jpeg",
	"image/gif",
	"image/webp",
	"application/pdf",
	"text/plain",
}

// DetectAndValidateMediaMIME inspects magic bytes and enforces the permitted MIME allowlist.
func DetectAndValidateMediaMIME(filename string, data []byte, allowedMIMEs []string) (string, int, int, error) {
	if len(data) == 0 {
		return "", 0, 0, errors.New("admin: empty media upload")
	}
	if len(allowedMIMEs) == 0 {
		allowedMIMEs = defaultAllowedMediaMIMEs
	}
	sniffed := http.DetectContentType(data)
	if semi := strings.IndexByte(sniffed, ';'); semi >= 0 {
		sniffed = strings.TrimSpace(sniffed[:semi])
	}
	// Block HTML/script/SVG payloads disguised as text or images unless explicitly permitted
	if sniffed == "text/html" || sniffed == "text/xml" || sniffed == "application/xml" {
		return "", 0, 0, fmt.Errorf("%w: %s", ErrUnsupportedMediaType, sniffed)
	}
	if !slices.Contains(allowedMIMEs, sniffed) {
		return "", 0, 0, fmt.Errorf("%w: %s", ErrUnsupportedMediaType, sniffed)
	}
	var width, height int
	if strings.HasPrefix(sniffed, "image/") && sniffed != "image/webp" {
		if cfg, _, err := image.DecodeConfig(bytes.NewReader(data)); err == nil {
			width = cfg.Width
			height = cfg.Height
		}
	}
	_ = filename
	return sniffed, width, height, nil
}

// MemoryMediaStore stores media metadata and bytes in memory (with optional directory persistence via LocalMediaStore).
type MemoryMediaStore struct {
	mu           sync.RWMutex
	maxBytes     int64
	allowedMIMEs []string
	urlPrefix    string
	items        map[string]MediaItem
	blobs        map[string][]byte
	dir          string
}

// NewMemoryMediaStore creates a MediaStore enforcing maxBytes (default 16 MiB) and magic-byte MIME validation.
func NewMemoryMediaStore(maxBytes int64, allowedMIMEs []string, urlPrefix string) *MemoryMediaStore {
	if maxBytes <= 0 {
		maxBytes = 16 * 1024 * 1024
	}
	if urlPrefix == "" {
		urlPrefix = "/admin/api/media"
	}
	return &MemoryMediaStore{
		maxBytes:     maxBytes,
		allowedMIMEs: slices.Clone(allowedMIMEs),
		urlPrefix:    strings.TrimRight(urlPrefix, "/"),
		items:        make(map[string]MediaItem),
		blobs:        make(map[string][]byte),
	}
}

// NewLocalMediaStore creates a disk-backed MediaStore persisting blobs and metadata under dir.
func NewLocalMediaStore(dir string, maxBytes int64, allowedMIMEs []string, urlPrefix string) (*MemoryMediaStore, error) {
	clean := filepath.Clean(strings.TrimSpace(dir))
	if clean == "" || clean == "." {
		return nil, errors.New("admin: invalid LocalMediaStore directory")
	}
	if err := os.MkdirAll(filepath.Join(clean, "blobs"), 0o700); err != nil {
		return nil, err
	}
	st := NewMemoryMediaStore(maxBytes, allowedMIMEs, urlPrefix)
	st.dir = clean
	indexPath := filepath.Join(clean, "index.json")
	if raw, err := os.ReadFile(indexPath); err == nil && len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &st.items); err != nil {
			return nil, err
		}
	}
	return st, nil
}

func (m *MemoryMediaStore) Put(_ context.Context, tenantID, filename, altText, caption, actorID string, data []byte) (MediaItem, error) {
	if int64(len(data)) > m.maxBytes {
		return MediaItem{}, ErrPayloadTooLarge
	}
	mimeType, w, h, err := DetectAndValidateMediaMIME(filename, data, m.allowedMIMEs)
	if err != nil {
		return MediaItem{}, err
	}
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	id := newRandomID("med")
	safeName := filepath.Base(strings.TrimSpace(filename))
	if safeName == "" || safeName == "." || safeName == "/" {
		safeName = id
	}
	item := MediaItem{
		ID:         id,
		TenantID:   tenantID,
		Filename:   safeName,
		MIMEType:   mimeType,
		SizeBytes:  int64(len(data)),
		SHA256:     digest,
		Width:      w,
		Height:     h,
		AltText:    strings.TrimSpace(altText),
		Caption:    strings.TrimSpace(caption),
		UploadedBy: actorID,
		URL:        fmt.Sprintf("%s/%s/blob", m.urlPrefix, id),
		CreatedAt:  time.Now().UTC(),
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.dir != "" {
		blobPath := filepath.Join(m.dir, "blobs", id+".bin")
		if err := writeFileAtomic(blobPath, data, 0o600); err != nil {
			return MediaItem{}, err
		}
		m.items[id] = item
		if err := m.persistIndexLocked(); err != nil {
			delete(m.items, id)
			_ = os.Remove(blobPath)
			return MediaItem{}, err
		}
	} else {
		m.items[id] = item
		m.blobs[id] = bytes.Clone(data)
	}
	return item, nil
}

func (m *MemoryMediaStore) List(_ context.Context, tenantID, search string) ([]MediaItem, error) {
	needle := strings.ToLower(strings.TrimSpace(search))
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]MediaItem, 0, len(m.items))
	for _, it := range m.items {
		if tenantID != "" && it.TenantID != "" && it.TenantID != tenantID {
			continue
		}
		if needle != "" &&
			!strings.Contains(strings.ToLower(it.Filename), needle) &&
			!strings.Contains(strings.ToLower(it.AltText), needle) &&
			!strings.Contains(strings.ToLower(it.Caption), needle) {
			continue
		}
		out = append(out, it)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

func (m *MemoryMediaStore) Get(_ context.Context, tenantID, id string) (MediaItem, []byte, error) {
	m.mu.RLock()
	item, ok := m.items[id]
	var blob []byte
	if ok && m.dir == "" {
		blob = bytes.Clone(m.blobs[id])
	}
	dir := m.dir
	m.mu.RUnlock()
	if !ok || (tenantID != "" && item.TenantID != "" && item.TenantID != tenantID) {
		return MediaItem{}, nil, ErrNotFound
	}
	if dir != "" {
		raw, err := os.ReadFile(filepath.Join(dir, "blobs", id+".bin"))
		if err != nil {
			return MediaItem{}, nil, ErrNotFound
		}
		blob = raw
	}
	return item, blob, nil
}

func (m *MemoryMediaStore) UpdateMeta(_ context.Context, tenantID, id, altText, caption string) (MediaItem, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	item, ok := m.items[id]
	if !ok || (tenantID != "" && item.TenantID != "" && item.TenantID != tenantID) {
		return MediaItem{}, ErrNotFound
	}
	item.AltText = strings.TrimSpace(altText)
	item.Caption = strings.TrimSpace(caption)
	m.items[id] = item
	if m.dir != "" {
		if err := m.persistIndexLocked(); err != nil {
			return MediaItem{}, err
		}
	}
	return item, nil
}

// DetailedMediaStore optionally extends MediaStore with full WordPress-style attachment metadata updates.
type DetailedMediaStore interface {
	MediaStore
	UpdateDetails(ctx context.Context, tenantID, id, title, altText, caption, description string) (MediaItem, error)
}

func (m *MemoryMediaStore) UpdateDetails(_ context.Context, tenantID, id, title, altText, caption, description string) (MediaItem, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	item, ok := m.items[id]
	if !ok || (tenantID != "" && item.TenantID != "" && item.TenantID != tenantID) {
		return MediaItem{}, ErrNotFound
	}
	item.Title = strings.TrimSpace(title)
	item.AltText = strings.TrimSpace(altText)
	item.Caption = strings.TrimSpace(caption)
	item.Description = strings.TrimSpace(description)
	m.items[id] = item
	if m.dir != "" {
		if err := m.persistIndexLocked(); err != nil {
			return MediaItem{}, err
		}
	}
	return item, nil
}

func (m *MemoryMediaStore) Delete(_ context.Context, tenantID, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	item, ok := m.items[id]
	if !ok || (tenantID != "" && item.TenantID != "" && item.TenantID != tenantID) {
		return ErrNotFound
	}
	delete(m.items, id)
	delete(m.blobs, id)
	if m.dir != "" {
		_ = os.Remove(filepath.Join(m.dir, "blobs", id+".bin"))
		return m.persistIndexLocked()
	}
	return nil
}

func (m *MemoryMediaStore) persistIndexLocked() error {
	raw, err := json.MarshalIndent(m.items, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(m.dir, "index.json"), raw, 0o600)
}

func validateTaxonomyParentNoCycle(terms map[string]Term, termID, candidateParentID, taxonomy, tenantID string) error {
	if candidateParentID == "" {
		return nil
	}
	if candidateParentID == termID {
		return errors.New("admin: taxonomy term cannot be its own parent")
	}
	seen := map[string]bool{termID: true}
	cur := candidateParentID
	for cur != "" {
		if seen[cur] {
			return errors.New("admin: cycle detected in taxonomy hierarchy")
		}
		seen[cur] = true
		parent, ok := terms[cur]
		if !ok || parent.Taxonomy != taxonomy || (tenantID != "" && parent.TenantID != "" && parent.TenantID != tenantID) {
			return errors.New("admin: parent taxonomy term not found")
		}
		cur = parent.ParentID
	}
	return nil
}

func validateMenuDepthAndURLs(items []MenuItem, depth int, seenIDs map[string]bool) error {
	if depth > 5 {
		return errors.New("admin: navigation menu nesting exceeds maximum depth 5")
	}
	for i := range items {
		it := &items[i]
		if strings.TrimSpace(it.ID) == "" {
			it.ID = newRandomID("mitem")
		}
		if seenIDs[it.ID] {
			return fmt.Errorf("admin: duplicate menu item id %q", it.ID)
		}
		seenIDs[it.ID] = true
		if strings.TrimSpace(it.Label) == "" {
			return errors.New("admin: menu item label is required")
		}
		if !IsSafeHrefOrSrc(it.URL) {
			return fmt.Errorf("admin: unsafe menu item URL %q", it.URL)
		}
		if len(it.Children) > 0 {
			if err := validateMenuDepthAndURLs(it.Children, depth+1, seenIDs); err != nil {
				return err
			}
		}
	}
	return nil
}
