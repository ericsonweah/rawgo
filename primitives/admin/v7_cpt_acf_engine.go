package admin

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"math"
	"net/mail"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// ACFFieldType enumerates first-class structured & compound field types modeled after ACF Pro,
// authored 100% clean-room in RawGo with zero external dependencies.
type ACFFieldType string

const (
	ACFText            ACFFieldType = "text"
	ACFTextarea        ACFFieldType = "textarea"
	ACFNumber          ACFFieldType = "number"
	ACFRange           ACFFieldType = "range"
	ACFEmail           ACFFieldType = "email"
	ACFURL             ACFFieldType = "url"
	ACFPassword        ACFFieldType = "password"
	ACFSelect          ACFFieldType = "select"
	ACFMultiSelect     ACFFieldType = "multiselect"
	ACFCheckbox        ACFFieldType = "checkbox"
	ACFRadio           ACFFieldType = "radio"
	ACFButtonGroup     ACFFieldType = "button_group"
	ACFTrueFalse       ACFFieldType = "true_false"
	ACFDate            ACFFieldType = "date"
	ACFDateTime        ACFFieldType = "datetime"
	ACFTime            ACFFieldType = "time"
	ACFColor           ACFFieldType = "color"
	ACFCode            ACFFieldType = "code"
	ACFImage           ACFFieldType = "image"
	ACFGallery         ACFFieldType = "gallery"
	ACFFile            ACFFieldType = "file"
	ACFLink            ACFFieldType = "link"
	ACFPostObject      ACFFieldType = "post_object"
	ACFRelationship    ACFFieldType = "relationship"
	ACFTaxonomy        ACFFieldType = "taxonomy"
	ACFUser            ACFFieldType = "user"
	ACFGroup           ACFFieldType = "group"
	ACFRepeater        ACFFieldType = "repeater"
	ACFFlexibleContent ACFFieldType = "flexible_content"
	ACFClone           ACFFieldType = "clone"
	ACFTab             ACFFieldType = "tab"
	ACFAccordion       ACFFieldType = "accordion"

	// V11 Advanced Native Field Types
	ACFComputed    ACFFieldType = "computed"
	ACFColorToken  ACFFieldType = "color_token"
	ACFIcon        ACFFieldType = "icon"
	ACFMoney       ACFFieldType = "money"
	ACFDateRange   ACFFieldType = "date_range"
	ACFDuration    ACFFieldType = "duration"
	ACFGeoPoint    ACFFieldType = "geo_point"
	ACFKeyValue    ACFFieldType = "key_value"
	ACFMatrixTable ACFFieldType = "matrix_table"
	ACFRating      ACFFieldType = "rating"
	ACFRichBlocks  ACFFieldType = "rich_blocks"
)

// AllACFFieldTypes returns all supported structured field types for UI builders and validation.
func AllACFFieldTypes() []FieldOption {
	return []FieldOption{
		{Value: string(ACFText), Label: "Text"},
		{Value: string(ACFTextarea), Label: "Text Area"},
		{Value: string(ACFNumber), Label: "Number"},
		{Value: string(ACFRange), Label: "Range Slider"},
		{Value: string(ACFEmail), Label: "Email"},
		{Value: string(ACFURL), Label: "URL"},
		{Value: string(ACFPassword), Label: "Password"},
		{Value: string(ACFCode), Label: "Code / JSON"},
		{Value: string(ACFImage), Label: "Image"},
		{Value: string(ACFGallery), Label: "Media Gallery (Sortable)"},
		{Value: string(ACFFile), Label: "File Attachment"},
		{Value: string(ACFSelect), Label: "Select Dropdown"},
		{Value: string(ACFMultiSelect), Label: "Multi-Select"},
		{Value: string(ACFCheckbox), Label: "Checkbox List"},
		{Value: string(ACFRadio), Label: "Radio Button"},
		{Value: string(ACFButtonGroup), Label: "Segmented Button Group"},
		{Value: string(ACFTrueFalse), Label: "True / False Toggle"},
		{Value: string(ACFLink), Label: "Link (URL + Title + Target)"},
		{Value: string(ACFPostObject), Label: "Post Object"},
		{Value: string(ACFRelationship), Label: "Bidirectional Relationship"},
		{Value: string(ACFTaxonomy), Label: "Taxonomy Term Picker"},
		{Value: string(ACFUser), Label: "User Picker"},
		{Value: string(ACFDate), Label: "Date Picker"},
		{Value: string(ACFDateTime), Label: "Date & Time Picker"},
		{Value: string(ACFTime), Label: "Time Picker"},
		{Value: string(ACFDateRange), Label: "Date / Time Range"},
		{Value: string(ACFDuration), Label: "Duration (ISO-8601)"},
		{Value: string(ACFColor), Label: "Color Swatch"},
		{Value: string(ACFColorToken), Label: "Design-System Color Token (WCAG)"},
		{Value: string(ACFIcon), Label: "SVG Icon Picker"},
		{Value: string(ACFMoney), Label: "Money / Currency (Exact Minor Units)"},
		{Value: string(ACFRating), Label: "Star / Score Rating"},
		{Value: string(ACFGeoPoint), Label: "Geo Point & Map Bounds (GeoJSON)"},
		{Value: string(ACFKeyValue), Label: "Key / Value Map"},
		{Value: string(ACFMatrixTable), Label: "Typed Matrix / Specification Table"},
		{Value: string(ACFRichBlocks), Label: "Nested Block Sub-Document"},
		{Value: string(ACFComputed), Label: "Computed / Formula Field"},
		{Value: string(ACFGroup), Label: "Group (Nested Sub-Fields)"},
		{Value: string(ACFRepeater), Label: "Repeater (Sortable Rows)"},
		{Value: string(ACFFlexibleContent), Label: "Flexible Content (Multi-Layout)"},
		{Value: string(ACFClone), Label: "Clone (Reusable Field Group / Field)"},
		{Value: string(ACFTab), Label: "Tab Organizer"},
		{Value: string(ACFAccordion), Label: "Accordion Disclosure"},
	}
}

// ACFLinkValue represents a structured hyperlink value stored by ACFLink fields.
type ACFLinkValue struct {
	URL    string `json:"url"`
	Title  string `json:"title,omitempty"`
	Target string `json:"target,omitempty"` // "" | "_self" | "_blank"
}

// ACFConditionRule defines one predicate inside an OR-of-AND Conditional Logic matrix.
type ACFConditionRule struct {
	Field    string `json:"field"`
	Operator string `json:"operator"` // == | != | contains | > | < | empty | not_empty
	Value    string `json:"value,omitempty"`
}

// ACFLocationRule defines one predicate inside an OR-of-AND Field Group Location matrix.
type ACFLocationRule struct {
	Param    string `json:"param"`    // post_type | page_template | post_taxonomy | post_status | user_role | options_page | block
	Operator string `json:"operator"` // == | !=
	Value    string `json:"value"`
}

// ACFFlexibleLayout defines one named layout variant inside an ACFFlexibleContent field.
type ACFFlexibleLayout struct {
	Name        string         `json:"name"`
	Label       string         `json:"label"`
	Description string         `json:"description,omitempty"`
	Icon        string         `json:"icon,omitempty"`
	Display     string         `json:"display,omitempty"` // block | table | row
	Min         int            `json:"min,omitempty"`
	Max         int            `json:"max,omitempty"`
	SubFields   []ACFFieldSpec `json:"sub_fields"`
}

// ACFFieldSpec defines a rich scalar, relational, media, or compound custom field.
type ACFFieldSpec struct {
	Key               string               `json:"key,omitempty"`
	Name              string               `json:"name"`
	Label             string               `json:"label"`
	Type              ACFFieldType         `json:"type"`
	Instructions      string               `json:"instructions,omitempty"`
	Required          bool                 `json:"required,omitempty"`
	DefaultValue      any                  `json:"default_value,omitempty"`
	Placeholder       string               `json:"placeholder,omitempty"`
	Prepend           string               `json:"prepend,omitempty"`
	Append            string               `json:"append,omitempty"`
	Min               *float64             `json:"min,omitempty"`
	Max               *float64             `json:"max,omitempty"`
	Step              *float64             `json:"step,omitempty"`
	MaxLength         int                  `json:"max_length,omitempty"`
	Rows              int                  `json:"rows,omitempty"`
	Choices           []FieldOption        `json:"choices,omitempty"`
	AllowNull         bool                 `json:"allow_null,omitempty"`
	Multiple          bool                 `json:"multiple,omitempty"`
	UIToggleText      string               `json:"ui_toggle_text,omitempty"`
	WrapperWidth      int                  `json:"wrapper_width,omitempty"` // 25 | 33 | 50 | 66 | 75 | 100
	ConditionalGroups [][]ACFConditionRule `json:"conditional_groups,omitempty"`

	// Relational, Polymorphic, Pivot & Taxonomy / User Picker constraints
	TargetPostTypes          []string       `json:"target_post_types,omitempty"`
	TargetObjectTypes        []string       `json:"target_object_types,omitempty"` // e.g. "post", "user", "term:category", "resource:orders"
	TargetTaxonomy           string         `json:"target_taxonomy,omitempty"`
	TargetRoles              []string       `json:"target_roles,omitempty"`
	MinItems                 int            `json:"min_items,omitempty"`
	MaxItems                 int            `json:"max_items,omitempty"`
	BidirectionalTargetField string         `json:"bidirectional_target_field,omitempty"`
	PivotSubFields           []ACFFieldSpec `json:"pivot_sub_fields,omitempty"`
	AllowQuickCreate         bool           `json:"allow_quick_create,omitempty"`

	// Compound / Repeater / Flexible Content / Clone properties
	SubFields      []ACFFieldSpec      `json:"sub_fields,omitempty"`
	Layouts        []ACFFlexibleLayout `json:"layouts,omitempty"`
	LayoutMode     string              `json:"layout_mode,omitempty"` // table | block | row
	MinRows        int                 `json:"min_rows,omitempty"`
	MaxRows        int                 `json:"max_rows,omitempty"`
	ButtonLabel    string              `json:"button_label,omitempty"`
	CollapsedField string              `json:"collapsed_field,omitempty"`
	CloneTargets   []string            `json:"clone_targets,omitempty"` // group slug(s) or "group_slug:field_name"
	PrefixName     bool                `json:"prefix_name,omitempty"`
	PrefixLabel    bool                `json:"prefix_label,omitempty"`
	AccordionOpen  bool                `json:"accordion_open,omitempty"`

	// V11 Advanced Field Type Configuration, Validation & Indexing
	Unique            string   `json:"unique,omitempty"` // "" | "global" | "cpt" | "tenant"
	Indexed           bool     `json:"indexed,omitempty"`
	DedicatedColumn   bool     `json:"dedicated_column,omitempty"`
	Searchable        bool     `json:"searchable,omitempty"`
	SearchWeight      float64  `json:"search_weight,omitempty"`
	ValidationRegex   string   `json:"validation_regex,omitempty"`
	Formula           string   `json:"formula,omitempty"`
	CurrencyDefault   string   `json:"currency_default,omitempty"`
	AllowedCurrencies []string `json:"allowed_currencies,omitempty"`
	RatingMax         int      `json:"rating_max,omitempty"`
	RatingAllowHalf   bool     `json:"rating_allow_half,omitempty"`
	AllowedBlockTypes []string `json:"allowed_block_types,omitempty"`
	MatrixHeaders     []string `json:"matrix_headers,omitempty"`
	KeyPattern        string   `json:"key_pattern,omitempty"`

	// Enterprise Upgrades: Native Admin Columns, Quick/Bulk Edit, Field RBAC & REST/GraphQL/Theme Governance
	ShowInListTable    bool     `json:"show_in_list_table,omitempty"`
	Sortable           bool     `json:"sortable,omitempty"`
	Filterable         bool     `json:"filterable,omitempty"`
	QuickEditable      bool     `json:"quick_editable,omitempty"`
	BulkEditable       bool     `json:"bulk_editable,omitempty"`
	ViewRoles          []string `json:"view_roles,omitempty"`
	EditRoles          []string `json:"edit_roles,omitempty"`
	ShowInREST         *bool    `json:"show_in_rest,omitempty"`
	ShowInGraphQL      *bool    `json:"show_in_graphql,omitempty"`
	PublicThemeBinding bool     `json:"public_theme_binding,omitempty"`
}

// FieldGroupSpec defines a named collection of structured fields, Location Rules, and display settings.
type FieldGroupSpec struct {
	Slug             string              `json:"slug"`
	Key              string              `json:"key,omitempty"`
	Title            string              `json:"title"`
	Description      string              `json:"description,omitempty"`
	Active           bool                `json:"active"`
	Position         string              `json:"position,omitempty"` // normal | side | acf_after_title | after_title | advanced | inspector_tab | modal_drawer | quick_edit | bulk_edit
	Style            string              `json:"style,omitempty"`    // postbox | seamless
	LabelPlacement   string              `json:"label_placement,omitempty"`
	InstructionPlace string              `json:"instruction_placement,omitempty"`
	Order            int                 `json:"order,omitempty"`
	LocationGroups   [][]ACFLocationRule `json:"location_groups"`
	Fields           []ACFFieldSpec      `json:"fields"`
	HideOnScreen     []string            `json:"hide_on_screen,omitempty"`
	ShowInREST       bool                `json:"show_in_rest,omitempty"`
	ShowInGraphQL    *bool               `json:"show_in_graphql,omitempty"`
	TenantID         string              `json:"tenant_id,omitempty"`
	Version          int                 `json:"version"`
	Checksum         string              `json:"checksum,omitempty"`
	UpdatedAt        time.Time           `json:"updated_at"`
}

// FieldGroupRevision stores an immutable point-in-time schema snapshot for rollback and auditability.
type FieldGroupRevision struct {
	Version    int            `json:"version"`
	GroupSlug  string         `json:"group_slug"`
	AuthorID   string         `json:"author_id"`
	ChangeNote string         `json:"change_note,omitempty"`
	Checksum   string         `json:"checksum"`
	Snapshot   FieldGroupSpec `json:"snapshot"`
	CreatedAt  time.Time      `json:"created_at"`
}

// OptionsPageSpec defines an ACF Pro-class structured global or sub-menu settings screen backed by Field Groups.
type OptionsPageSpec struct {
	Slug          string    `json:"slug"`
	PageTitle     string    `json:"page_title"`
	MenuTitle     string    `json:"menu_title"`
	Description   string    `json:"description,omitempty"`
	ParentSlug    string    `json:"parent_slug,omitempty"` // "" (top-level) | "settings" | "tools" | "appearance" | "cms:<cpt>"
	Icon          string    `json:"icon,omitempty"`
	Position      int       `json:"position,omitempty"`
	Capability    string    `json:"capability,omitempty"` // Default: "manage_options"
	UpdateButton  string    `json:"update_button,omitempty"`
	UpdatedNotice string    `json:"updated_notice,omitempty"`
	Autoload      bool      `json:"autoload,omitempty"`
	ShowInREST    bool      `json:"show_in_rest,omitempty"`
	Dynamic       bool      `json:"dynamic,omitempty"`
	TenantID      string    `json:"tenant_id,omitempty"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// FieldGroupMatchContext supplies screen/document attributes evaluated against FieldGroupSpec.LocationGroups.
type FieldGroupMatchContext struct {
	TenantID        string
	PostType        string
	PageTemplate    string
	PostStatus      string
	TermIDs         []string
	OptionsPage     string
	BlockName       string
	UserRole        string
	Taxonomy        string // Universal Object Meta: Term add/edit screen (e.g., "category")
	UserForm        string // Universal Object Meta: "all" | "edit" | "profile" | "register"
	IsAttachment    bool   // Universal Object Meta: Media attachment details screen
	AttachmentMIME  string // e.g., "image/png" or "application/pdf"
	IsComment       bool   // Universal Object Meta: Comment moderation/edit screen
	CommentPostType string
	IsNavMenuItem   bool   // Universal Object Meta: Navigation Menu item
	MenuLocation    string // e.g., "primary"
	ResourceSlug    string // Universal Object Meta: Back-Office ResourceSpec slug
	Principal       *Principal
}

// ACFSchemaBundle represents a deterministic Git-friendly JSON schema export of CPTs, Taxonomies, Field Groups, Options Pages, and Front-End Forms.
type ACFSchemaBundle struct {
	SchemaVersion string                     `json:"schema_version"`
	ExportedAt    time.Time                  `json:"exported_at"`
	ContentTypes  []ContentTypeSpec          `json:"content_types,omitempty"`
	Taxonomies    []TaxonomySpec             `json:"taxonomies,omitempty"`
	FieldGroups   []FieldGroupSpec           `json:"field_groups,omitempty"`
	OptionsPages  []OptionsPageSpec          `json:"options_pages,omitempty"`
	PublicForms   []PublicSubmissionFormSpec `json:"public_forms,omitempty"`
}

// ACFLocalJSONItemStatus reports synchronization status between in-memory/DB schemas and on-disk Local JSON files.
type ACFLocalJSONItemStatus struct {
	Kind         string `json:"kind"` // field_group | post_type | taxonomy | options_page
	Slug         string `json:"slug"`
	Title        string `json:"title"`
	Filename     string `json:"filename"`
	DBChecksum   string `json:"db_checksum,omitempty"`
	DiskChecksum string `json:"disk_checksum,omitempty"`
	Status       string `json:"status"` // synced | modified_in_db | modified_on_disk | db_only | disk_only
}

func boolPtrOrTrue(b *bool) bool {
	if b == nil {
		return true
	}
	return *b
}

func computeCanonicalChecksum(v any) string {
	raw, _ := json.Marshal(v)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:16])
}

func scopedSchemaKey(tenantID, slug string) string {
	s := Slugify(slug)
	t := strings.TrimSpace(tenantID)
	if t != "" {
		return t + ":" + s
	}
	return s
}

func (p *Panel) hydratePersistedV7Schemas() {
	if p == nil || p.cms == nil {
		return
	}
	p.cms.mu.RLock()
	dynCTs := make([]ContentTypeSpec, 0, len(p.cms.DynamicContentTypes))
	for _, ct := range p.cms.DynamicContentTypes {
		dynCTs = append(dynCTs, ct)
	}
	dynTxs := make([]TaxonomySpec, 0, len(p.cms.DynamicTaxonomies))
	for _, tx := range p.cms.DynamicTaxonomies {
		dynTxs = append(dynTxs, tx)
	}
	fgs := make([]FieldGroupSpec, 0, len(p.cms.FieldGroups))
	for _, fg := range p.cms.FieldGroups {
		fgs = append(fgs, fg)
	}
	ops := make([]OptionsPageSpec, 0, len(p.cms.OptionsPages))
	for _, op := range p.cms.OptionsPages {
		ops = append(ops, op)
	}
	pfs := make([]PublicSubmissionFormSpec, 0, len(p.cms.PublicForms))
	for _, pf := range p.cms.PublicForms {
		pfs = append(pfs, pf)
	}
	p.cms.mu.RUnlock()

	p.mu.Lock()
	for _, ct := range dynCTs {
		if ct.Slug != "" {
			p.contentTypes[ct.Slug] = normalizeContentTypeSpec(ct)
		}
	}
	for _, tx := range dynTxs {
		if tx.Slug != "" {
			p.taxonomies[tx.Slug] = normalizeTaxonomySpec(tx)
		}
	}
	for _, fg := range fgs {
		if fg.Slug != "" {
			p.fieldGroups[fg.Slug] = normalizeFieldGroupSpec(fg)
		}
	}
	for _, op := range ops {
		if op.Slug != "" {
			p.optionsPages[op.Slug] = normalizeOptionsPageSpec(op)
		}
	}
	if p.publicForms == nil {
		p.publicForms = make(map[string]PublicSubmissionFormSpec)
	}
	for _, pf := range pfs {
		if pf.Slug != "" {
			p.publicForms[pf.Slug] = normalizePublicSubmissionFormSpec(pf)
		}
	}
	p.mu.Unlock()
	p.syncACFCustomBlocks()
	p.syncTaxonomyAttachmentsToContentTypes()
}

func normalizeContentTypeSpec(ct ContentTypeSpec) ContentTypeSpec {
	ct.Slug = Slugify(ct.Slug)
	if strings.TrimSpace(ct.Title) == "" {
		ct.Title = ct.Slug
	}
	if strings.TrimSpace(ct.SingularTitle) == "" {
		ct.SingularTitle = singularName("", ct.Title)
	}
	if strings.TrimSpace(ct.MenuLabel) == "" {
		ct.MenuLabel = ct.Title
	}
	ct.Labels = BuildContentTypeLabels(ct.SingularTitle, ct.Title, ct.Labels)
	if strings.TrimSpace(ct.MenuIcon) == "" {
		switch ct.Slug {
		case "post":
			ct.MenuIcon = "post"
		case "page":
			ct.MenuIcon = "page"
		default:
			ct.MenuIcon = "cpt"
		}
	}
	if strings.TrimSpace(ct.RewriteSlug) == "" {
		switch ct.Slug {
		case "post":
			ct.RewriteSlug = "posts"
		case "page":
			ct.RewriteSlug = "pages"
		default:
			ct.RewriteSlug = ct.Slug
		}
	} else {
		ct.RewriteSlug = Slugify(ct.RewriteSlug)
	}
	if ct.HasArchive && strings.TrimSpace(ct.ArchiveSlug) == "" {
		ct.ArchiveSlug = ct.RewriteSlug
	} else if ct.ArchiveSlug != "" {
		ct.ArchiveSlug = Slugify(ct.ArchiveSlug)
	}
	switch strings.ToLower(strings.TrimSpace(ct.ArchiveSortDir)) {
	case "asc":
		ct.ArchiveSortDir = "asc"
	case "desc":
		ct.ArchiveSortDir = "desc"
	default:
		ct.ArchiveSortDir = ""
	}
	switch strings.ToLower(strings.TrimSpace(ct.TemplateLock)) {
	case "all", "insert", "none":
		ct.TemplateLock = strings.ToLower(strings.TrimSpace(ct.TemplateLock))
	default:
		ct.TemplateLock = ""
	}
	if strings.TrimSpace(ct.CapabilityType) == "" {
		if ct.Slug == "page" {
			ct.CapabilityType = "page"
		} else {
			ct.CapabilityType = "post"
		}
	}
	return ct
}

func normalizeTaxonomySpec(tx TaxonomySpec) TaxonomySpec {
	tx.Slug = Slugify(tx.Slug)
	if strings.TrimSpace(tx.Title) == "" {
		tx.Title = tx.Slug
	}
	if strings.TrimSpace(tx.SingularTitle) == "" {
		tx.SingularTitle = singularName("", tx.Title)
	}
	tx.Labels = BuildTaxonomyLabels(tx.SingularTitle, tx.Title, tx.Labels)
	if strings.TrimSpace(tx.RewriteSlug) == "" {
		tx.RewriteSlug = tx.Slug
	} else {
		tx.RewriteSlug = Slugify(tx.RewriteSlug)
	}
	if tx.DefaultTermSlug != "" {
		tx.DefaultTermSlug = Slugify(tx.DefaultTermSlug)
	}
	var cleanObjs []string
	for _, o := range tx.ObjectTypes {
		raw := strings.ToLower(strings.TrimSpace(o))
		var norm string
		if rest, ok := strings.CutPrefix(raw, "resource:"); ok {
			if rs := Slugify(rest); rs != "" {
				norm = "resource:" + rs
			}
		} else {
			norm = Slugify(raw)
		}
		if norm != "" && !slices.Contains(cleanObjs, norm) {
			cleanObjs = append(cleanObjs, norm)
		}
	}
	tx.ObjectTypes = cleanObjs
	return tx
}

func (p *Panel) syncTaxonomyAttachmentsToContentTypes() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, tx := range p.taxonomies {
		for _, objSlug := range tx.ObjectTypes {
			if ct, ok := p.contentTypes[objSlug]; ok {
				if !slices.Contains(ct.Taxonomies, tx.Slug) {
					ct.Taxonomies = append(ct.Taxonomies, tx.Slug)
					p.contentTypes[objSlug] = ct
				}
			}
		}
	}
}

func normalizeFieldName(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	lastUnderscore := false
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastUnderscore = false
		} else if !lastUnderscore && b.Len() > 0 {
			b.WriteByte('_')
			lastUnderscore = true
		}
	}
	return strings.Trim(b.String(), "_")
}

func normalizeACFFieldSpec(f ACFFieldSpec, groupSlug string, idx int) ACFFieldSpec {
	f.Name = normalizeFieldName(f.Name)
	if f.Name == "" && f.Label != "" {
		f.Name = normalizeFieldName(f.Label)
	}
	if f.Name == "" {
		f.Name = fmt.Sprintf("field_%d", idx+1)
	}
	if strings.TrimSpace(f.Label) == "" {
		f.Label = f.Name
	}
	if strings.TrimSpace(f.Key) == "" {
		f.Key = "field_" + normalizeFieldName(groupSlug) + "_" + f.Name
	}
	if f.Type == "" {
		f.Type = ACFText
	}
	if f.WrapperWidth <= 0 || f.WrapperWidth > 100 {
		f.WrapperWidth = 100
	}
	if f.Type == ACFRepeater {
		switch f.LayoutMode {
		case "table", "block", "row":
		default:
			f.LayoutMode = "table"
		}
		if strings.TrimSpace(f.ButtonLabel) == "" {
			f.ButtonLabel = "Add Row"
		}
	}
	if f.Type == ACFMoney && strings.TrimSpace(f.CurrencyDefault) == "" {
		f.CurrencyDefault = "USD"
	} else if f.CurrencyDefault != "" {
		f.CurrencyDefault = strings.ToUpper(strings.TrimSpace(f.CurrencyDefault))
	}
	if f.Type == ACFRating && f.RatingMax <= 0 {
		f.RatingMax = 5
	}
	switch strings.ToLower(strings.TrimSpace(f.Unique)) {
	case "global", "cpt", "tenant":
		f.Unique = strings.ToLower(strings.TrimSpace(f.Unique))
	default:
		f.Unique = ""
	}
	for i := range f.SubFields {
		f.SubFields[i] = normalizeACFFieldSpec(f.SubFields[i], f.Key, i)
	}
	for i := range f.PivotSubFields {
		f.PivotSubFields[i] = normalizeACFFieldSpec(f.PivotSubFields[i], f.Key+"_pivot", i)
	}
	for li := range f.Layouts {
		lay := f.Layouts[li]
		lay.Name = normalizeFieldName(lay.Name)
		if lay.Name == "" {
			lay.Name = normalizeFieldName(lay.Label)
		}
		if lay.Name == "" {
			lay.Name = fmt.Sprintf("layout_%d", li+1)
		}
		if strings.TrimSpace(lay.Label) == "" {
			lay.Label = lay.Name
		}
		if lay.Icon != "" {
			lay.Icon = Slugify(lay.Icon)
		}
		for si := range lay.SubFields {
			lay.SubFields[si] = normalizeACFFieldSpec(lay.SubFields[si], f.Key+"_"+lay.Name, si)
		}
		f.Layouts[li] = lay
	}
	return f
}

func normalizeFieldGroupSpec(fg FieldGroupSpec) FieldGroupSpec {
	fg.Slug = Slugify(fg.Slug)
	if fg.Slug == "" && fg.Title != "" {
		fg.Slug = Slugify(fg.Title)
	}
	if strings.TrimSpace(fg.Key) == "" {
		fg.Key = "group_" + strings.ReplaceAll(fg.Slug, "-", "_")
	}
	if strings.TrimSpace(fg.Title) == "" {
		fg.Title = fg.Slug
	}
	switch fg.Position {
	case "normal", "side", "acf_after_title", "after_title", "advanced", "inspector_tab", "modal_drawer", "quick_edit", "bulk_edit":
	default:
		fg.Position = "normal"
	}
	switch fg.Style {
	case "postbox", "seamless":
	default:
		fg.Style = "postbox"
	}
	switch fg.LabelPlacement {
	case "top", "left":
	default:
		fg.LabelPlacement = "top"
	}
	for i := range fg.Fields {
		fg.Fields[i] = normalizeACFFieldSpec(fg.Fields[i], fg.Slug, i)
	}
	cp := fg
	cp.Checksum = ""
	cp.UpdatedAt = time.Time{}
	cp.Version = 0
	fg.Checksum = computeCanonicalChecksum(cp)
	return fg
}

func normalizeOptionsPageSpec(op OptionsPageSpec) OptionsPageSpec {
	op.Slug = Slugify(op.Slug)
	if op.Slug == "" && op.PageTitle != "" {
		op.Slug = Slugify(op.PageTitle)
	}
	if strings.TrimSpace(op.PageTitle) == "" {
		op.PageTitle = op.Slug
	}
	if strings.TrimSpace(op.MenuTitle) == "" {
		op.MenuTitle = op.PageTitle
	}
	if strings.TrimSpace(op.Icon) == "" {
		op.Icon = "settings"
	}
	if strings.TrimSpace(op.Capability) == "" {
		op.Capability = "manage_options"
	}
	if strings.TrimSpace(op.UpdateButton) == "" {
		op.UpdateButton = "Save Changes"
	}
	if strings.TrimSpace(op.UpdatedNotice) == "" {
		op.UpdatedNotice = "Options updated."
	}
	return op
}

// --- Dynamic CPT Pro & Custom Taxonomy Registration & CRUD ---

// SaveDynamicContentType validates, persists, registers, and audits a CPT Pro ContentTypeSpec.
func (p *Panel) SaveDynamicContentType(ctx context.Context, pr *Principal, spec ContentTypeSpec) (ContentTypeSpec, error) {
	if err := p.checkCapability(ctx, pr, "cpt.save", "cpt", "manage_options"); err != nil {
		return ContentTypeSpec{}, err
	}
	spec = normalizeContentTypeSpec(spec)
	if spec.Slug == "" {
		return ContentTypeSpec{}, errors.New("admin: post type slug is required")
	}
	if spec.Slug == "post" || spec.Slug == "page" || spec.Slug == "media" || spec.Slug == "attachment" || spec.Slug == "revision" {
		return ContentTypeSpec{}, fmt.Errorf("%w: %q is a reserved built-in content type slug", ErrConflict, spec.Slug)
	}
	tid := effectiveTenantID(pr, true)
	spec.Dynamic = true
	spec.TenantID = tid
	spec.UpdatedAt = time.Now().UTC()

	key := scopedSchemaKey(tid, spec.Slug)
	p.cms.mu.Lock()
	if p.cms.DynamicContentTypes == nil {
		p.cms.DynamicContentTypes = make(map[string]ContentTypeSpec)
	}
	prev, hadPrev := p.cms.DynamicContentTypes[key]
	p.cms.DynamicContentTypes[key] = spec
	if err := p.cms.persistLocked(); err != nil {
		if hadPrev {
			p.cms.DynamicContentTypes[key] = prev
		} else {
			delete(p.cms.DynamicContentTypes, key)
		}
		p.cms.mu.Unlock()
		return ContentTypeSpec{}, err
	}
	p.cms.mu.Unlock()

	p.mu.Lock()
	p.contentTypes[spec.Slug] = spec
	p.mu.Unlock()
	p.syncTaxonomyAttachmentsToContentTypes()

	if err := p.recordAudit(ctx, pr, "cpt.saved", "cpt", spec.Slug, fmt.Sprintf("Saved custom post type %q (%s)", spec.Title, spec.Slug), nil); err != nil {
		return ContentTypeSpec{}, err
	}
	return spec, nil
}

// DeleteDynamicContentType removes a dynamic CPT definition (leaving any historical ContentItems intact unless explicitly purged).
func (p *Panel) DeleteDynamicContentType(ctx context.Context, pr *Principal, slug string) error {
	if err := p.checkCapability(ctx, pr, "cpt.delete", "cpt", "manage_options"); err != nil {
		return err
	}
	clean := Slugify(slug)
	if clean == "post" || clean == "page" {
		return fmt.Errorf("%w: built-in content type %q cannot be deleted", ErrConflict, clean)
	}
	tid := effectiveTenantID(pr, true)
	key := scopedSchemaKey(tid, clean)

	p.cms.mu.Lock()
	_, ok := p.cms.DynamicContentTypes[key]
	if !ok {
		if _, okGlobal := p.cms.DynamicContentTypes[clean]; okGlobal {
			key = clean
			ok = true
		}
	}
	if !ok {
		p.cms.mu.Unlock()
		return ErrNotFound
	}
	prev := p.cms.DynamicContentTypes[key]
	delete(p.cms.DynamicContentTypes, key)
	if err := p.cms.persistLocked(); err != nil {
		p.cms.DynamicContentTypes[key] = prev
		p.cms.mu.Unlock()
		return err
	}
	p.cms.mu.Unlock()

	p.mu.Lock()
	delete(p.contentTypes, clean)
	p.mu.Unlock()

	return p.recordAudit(ctx, pr, "cpt.deleted", "cpt", clean, fmt.Sprintf("Deleted custom post type %q", clean), nil)
}

// Taxonomies returns all registered TaxonomySpecs sorted deterministically by Slug.
func (p *Panel) Taxonomies() []TaxonomySpec {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make([]TaxonomySpec, 0, len(p.taxonomies))
	for _, tx := range p.taxonomies {
		cp := tx
		cp.ObjectTypes = slices.Clone(tx.ObjectTypes)
		out = append(out, cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Slug < out[j].Slug })
	return out
}

// TaxonomiesForContentType returns all TaxonomySpecs attached to contentTypeSlug.
func (p *Panel) TaxonomiesForContentType(contentTypeSlug string) []TaxonomySpec {
	cSlug := Slugify(contentTypeSlug)
	p.mu.RLock()
	ct := p.contentTypes[cSlug]
	all := make([]TaxonomySpec, 0, len(p.taxonomies))
	for _, tx := range p.taxonomies {
		if slices.Contains(tx.ObjectTypes, cSlug) || slices.Contains(ct.Taxonomies, tx.Slug) {
			cp := tx
			cp.ObjectTypes = slices.Clone(tx.ObjectTypes)
			all = append(all, cp)
		}
	}
	p.mu.RUnlock()
	sort.Slice(all, func(i, j int) bool { return all[i].Slug < all[j].Slug })
	return all
}

// SaveDynamicTaxonomy validates, persists, registers, and audits a custom TaxonomySpec.
func (p *Panel) SaveDynamicTaxonomy(ctx context.Context, pr *Principal, spec TaxonomySpec) (TaxonomySpec, error) {
	if err := p.checkCapability(ctx, pr, "taxonomy_spec.save", "taxonomies", "manage_options"); err != nil {
		return TaxonomySpec{}, err
	}
	spec = normalizeTaxonomySpec(spec)
	if spec.Slug == "" {
		return TaxonomySpec{}, errors.New("admin: taxonomy slug is required")
	}
	if spec.Slug == "category" || spec.Slug == "tag" {
		return TaxonomySpec{}, fmt.Errorf("%w: %q is a reserved built-in taxonomy slug", ErrConflict, spec.Slug)
	}
	tid := effectiveTenantID(pr, true)
	spec.Dynamic = true
	spec.TenantID = tid
	spec.UpdatedAt = time.Now().UTC()

	key := scopedSchemaKey(tid, spec.Slug)
	p.cms.mu.Lock()
	if p.cms.DynamicTaxonomies == nil {
		p.cms.DynamicTaxonomies = make(map[string]TaxonomySpec)
	}
	prev, hadPrev := p.cms.DynamicTaxonomies[key]
	p.cms.DynamicTaxonomies[key] = spec
	if err := p.cms.persistLocked(); err != nil {
		if hadPrev {
			p.cms.DynamicTaxonomies[key] = prev
		} else {
			delete(p.cms.DynamicTaxonomies, key)
		}
		p.cms.mu.Unlock()
		return TaxonomySpec{}, err
	}
	p.cms.mu.Unlock()

	p.mu.Lock()
	p.taxonomies[spec.Slug] = spec
	p.mu.Unlock()
	p.syncTaxonomyAttachmentsToContentTypes()

	if err := p.recordAudit(ctx, pr, "taxonomy_spec.saved", "taxonomies", spec.Slug, fmt.Sprintf("Saved custom taxonomy %q (%s)", spec.Title, spec.Slug), nil); err != nil {
		return TaxonomySpec{}, err
	}
	return spec, nil
}

// DeleteDynamicTaxonomy removes a dynamic custom TaxonomySpec.
func (p *Panel) DeleteDynamicTaxonomy(ctx context.Context, pr *Principal, slug string) error {
	if err := p.checkCapability(ctx, pr, "taxonomy_spec.delete", "taxonomies", "manage_options"); err != nil {
		return err
	}
	clean := Slugify(slug)
	if clean == "category" || clean == "tag" {
		return fmt.Errorf("%w: built-in taxonomy %q cannot be deleted", ErrConflict, clean)
	}
	tid := effectiveTenantID(pr, true)
	key := scopedSchemaKey(tid, clean)

	p.cms.mu.Lock()
	if _, ok := p.cms.DynamicTaxonomies[key]; !ok {
		if _, okG := p.cms.DynamicTaxonomies[clean]; okG {
			key = clean
		} else {
			p.cms.mu.Unlock()
			return ErrNotFound
		}
	}
	prev := p.cms.DynamicTaxonomies[key]
	delete(p.cms.DynamicTaxonomies, key)
	if err := p.cms.persistLocked(); err != nil {
		p.cms.DynamicTaxonomies[key] = prev
		p.cms.mu.Unlock()
		return err
	}
	p.cms.mu.Unlock()

	p.mu.Lock()
	delete(p.taxonomies, clean)
	for cSlug, ct := range p.contentTypes {
		if slices.Contains(ct.Taxonomies, clean) {
			ct.Taxonomies = slices.DeleteFunc(slices.Clone(ct.Taxonomies), func(s string) bool { return s == clean })
			p.contentTypes[cSlug] = ct
		}
	}
	p.mu.Unlock()

	return p.recordAudit(ctx, pr, "taxonomy_spec.deleted", "taxonomies", clean, fmt.Sprintf("Deleted custom taxonomy %q", clean), nil)
}

// --- ACF Pro Field Groups, Revisions, Clone Resolution & Custom Blocks ---

// RegisterFieldGroup registers a code-first FieldGroupSpec in memory on Panel without requiring a Principal.
func (p *Panel) RegisterFieldGroup(spec FieldGroupSpec) error {
	if Slugify(spec.Slug) == "" && strings.TrimSpace(spec.Title) == "" {
		return errors.New("admin: field group slug or title is required")
	}
	if !spec.Active && spec.Version == 0 {
		spec.Active = true
	}
	spec = normalizeFieldGroupSpec(spec)
	if spec.Version <= 0 {
		spec.Version = 1
	}
	if spec.UpdatedAt.IsZero() {
		spec.UpdatedAt = time.Now().UTC()
	}
	p.mu.Lock()
	p.fieldGroups[spec.Slug] = spec
	p.mu.Unlock()
	p.syncACFCustomBlocks()
	return nil
}

// SaveFieldGroup validates, versions, persists, registers, and audits a FieldGroupSpec.
func (p *Panel) SaveFieldGroup(ctx context.Context, pr *Principal, spec FieldGroupSpec, changeNote string) (FieldGroupSpec, error) {
	if err := p.checkCapability(ctx, pr, "acf.field_group.save", "acf:field_groups", "manage_options"); err != nil {
		return FieldGroupSpec{}, err
	}
	spec = normalizeFieldGroupSpec(spec)
	if spec.Slug == "" {
		return FieldGroupSpec{}, errors.New("admin: field group slug is required")
	}
	tid := effectiveTenantID(pr, true)
	actorID := "system"
	if pr != nil && pr.ID != "" {
		actorID = pr.ID
	}
	now := time.Now().UTC()
	key := scopedSchemaKey(tid, spec.Slug)

	p.cms.mu.Lock()
	if p.cms.FieldGroups == nil {
		p.cms.FieldGroups = make(map[string]FieldGroupSpec)
	}
	if p.cms.FieldGroupRevisions == nil {
		p.cms.FieldGroupRevisions = make(map[string][]FieldGroupRevision)
	}
	prev, hadPrev := p.cms.FieldGroups[key]
	prevRevs := slices.Clone(p.cms.FieldGroupRevisions[key])

	nextVer := 1
	if hadPrev {
		nextVer = prev.Version + 1
	} else {
		p.mu.RLock()
		if existingMem, okM := p.fieldGroups[spec.Slug]; okM && existingMem.Version >= nextVer {
			nextVer = existingMem.Version + 1
		}
		p.mu.RUnlock()
	}
	spec.TenantID = tid
	spec.Version = nextVer
	spec.UpdatedAt = now
	spec = normalizeFieldGroupSpec(spec)
	spec.Version = nextVer
	spec.UpdatedAt = now

	if strings.TrimSpace(changeNote) == "" {
		if hadPrev {
			changeNote = fmt.Sprintf("Updated field group %q (v%d)", spec.Title, nextVer)
		} else {
			changeNote = fmt.Sprintf("Created field group %q (v1)", spec.Title)
		}
	}

	p.cms.FieldGroups[key] = spec
	p.cms.FieldGroupRevisions[key] = append(p.cms.FieldGroupRevisions[key], FieldGroupRevision{
		Version:    nextVer,
		GroupSlug:  spec.Slug,
		AuthorID:   actorID,
		ChangeNote: strings.TrimSpace(changeNote),
		Checksum:   spec.Checksum,
		Snapshot:   spec,
		CreatedAt:  now,
	})
	if err := p.cms.persistLocked(); err != nil {
		if hadPrev {
			p.cms.FieldGroups[key] = prev
		} else {
			delete(p.cms.FieldGroups, key)
		}
		p.cms.FieldGroupRevisions[key] = prevRevs
		p.cms.mu.Unlock()
		return FieldGroupSpec{}, err
	}
	p.cms.mu.Unlock()

	p.mu.Lock()
	p.fieldGroups[spec.Slug] = spec
	p.mu.Unlock()
	p.syncACFCustomBlocks()

	if err := p.recordAudit(ctx, pr, "acf.field_group.saved", "acf:field_groups", spec.Slug,
		fmt.Sprintf("Saved field group %q (v%d, %d top-level fields)", spec.Title, spec.Version, len(spec.Fields)), nil); err != nil {
		return FieldGroupSpec{}, err
	}
	return spec, nil
}

// RollbackFieldGroupRevision restores a FieldGroupSpec to a previous immutable schema version (as version N+1).
func (p *Panel) RollbackFieldGroupRevision(ctx context.Context, pr *Principal, groupSlug string, targetVersion int) (FieldGroupSpec, error) {
	if err := p.checkCapability(ctx, pr, "acf.field_group.rollback", "acf:field_groups", "manage_options"); err != nil {
		return FieldGroupSpec{}, err
	}
	tid := effectiveTenantID(pr, true)
	revs := p.FieldGroupRevisions(tid, groupSlug)
	for _, rv := range revs {
		if rv.Version == targetVersion {
			restored := rv.Snapshot
			return p.SaveFieldGroup(ctx, pr, restored, fmt.Sprintf("Rolled back schema to v%d", targetVersion))
		}
	}
	return FieldGroupSpec{}, ErrNotFound
}

// DeleteFieldGroup deletes a persisted/registered FieldGroupSpec.
func (p *Panel) DeleteFieldGroup(ctx context.Context, pr *Principal, slug string) error {
	if err := p.checkCapability(ctx, pr, "acf.field_group.delete", "acf:field_groups", "manage_options"); err != nil {
		return err
	}
	clean := Slugify(slug)
	tid := effectiveTenantID(pr, true)
	key := scopedSchemaKey(tid, clean)

	p.cms.mu.Lock()
	prev, hadDB := p.cms.FieldGroups[key]
	if !hadDB {
		if gPrev, okG := p.cms.FieldGroups[clean]; okG {
			key = clean
			prev = gPrev
			hadDB = true
		}
	}
	if hadDB {
		delete(p.cms.FieldGroups, key)
		if err := p.cms.persistLocked(); err != nil {
			p.cms.FieldGroups[key] = prev
			p.cms.mu.Unlock()
			return err
		}
	}
	p.cms.mu.Unlock()

	p.mu.Lock()
	_, hadMem := p.fieldGroups[clean]
	delete(p.fieldGroups, clean)
	p.mu.Unlock()
	if !hadDB && !hadMem {
		return ErrNotFound
	}
	p.syncACFCustomBlocks()
	return p.recordAudit(ctx, pr, "acf.field_group.deleted", "acf:field_groups", clean, fmt.Sprintf("Deleted field group %q", clean), nil)
}

// FieldGroups returns all registered/persisted FieldGroupSpecs sorted by Order then Title.
func (p *Panel) FieldGroups(tenantID string) []FieldGroupSpec {
	tid := strings.TrimSpace(tenantID)
	merged := make(map[string]FieldGroupSpec)
	p.mu.RLock()
	for k, fg := range p.fieldGroups {
		if tid == "" || fg.TenantID == "" || fg.TenantID == tid {
			merged[k] = fg
		}
	}
	p.mu.RUnlock()
	if p.cms != nil {
		p.cms.mu.RLock()
		for _, fg := range p.cms.FieldGroups {
			if tid == "" || fg.TenantID == "" || fg.TenantID == tid {
				merged[fg.Slug] = normalizeFieldGroupSpec(fg)
			}
		}
		p.cms.mu.RUnlock()
	}
	out := make([]FieldGroupSpec, 0, len(merged))
	for _, fg := range merged {
		out = append(out, fg)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Order != out[j].Order {
			return out[i].Order < out[j].Order
		}
		return out[i].Slug < out[j].Slug
	})
	return out
}

// GetFieldGroup looks up a single FieldGroupSpec by slug.
func (p *Panel) GetFieldGroup(tenantID, slug string) (FieldGroupSpec, bool) {
	clean := Slugify(slug)
	for _, fg := range p.FieldGroups(tenantID) {
		if fg.Slug == clean || fg.Key == slug {
			return fg, true
		}
	}
	return FieldGroupSpec{}, false
}

// FieldGroupRevisions returns immutable schema revisions for groupSlug.
func (p *Panel) FieldGroupRevisions(tenantID, groupSlug string) []FieldGroupRevision {
	if p.cms == nil {
		return nil
	}
	clean := Slugify(groupSlug)
	key := scopedSchemaKey(tenantID, clean)
	p.cms.mu.RLock()
	defer p.cms.mu.RUnlock()
	if revs, ok := p.cms.FieldGroupRevisions[key]; ok {
		return slices.Clone(revs)
	}
	return slices.Clone(p.cms.FieldGroupRevisions[clean])
}

// syncACFCustomBlocks inspects all active FieldGroupSpecs for LocationRule{Param: "block"} and registers
// corresponding sanitized server-rendered CustomBlockSpecs into Block Studio automatically.
func (p *Panel) syncACFCustomBlocks() {
	groups := p.FieldGroups("")
	for _, fg := range groups {
		if !fg.Active {
			continue
		}
		for _, andGroup := range fg.LocationGroups {
			for _, rule := range andGroup {
				if rule.Param == "block" && (rule.Operator == "" || rule.Operator == "==") && strings.TrimSpace(rule.Value) != "" {
					rawBlock := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(rule.Value)), "acf/")
					blockType := "acf_" + strings.ReplaceAll(Slugify(rawBlock), "-", "_")
					groupCopy := fg
					_ = p.RegisterCustomBlock(CustomBlockSpec{
						Type:        blockType,
						Label:       fg.Title,
						Description: fg.Description,
						Render: func(_ context.Context, blk ContentBlock) (string, error) {
							return renderACFCustomBlockHTML(groupCopy, blk), nil
						},
					})
				}
			}
		}
	}
}

func renderACFCustomBlockHTML(fg FieldGroupSpec, blk ContentBlock) string {
	var b strings.Builder
	fmt.Fprintf(&b, `<section class="rg-callout" role="region" aria-label="%s"><h3>%s</h3>`,
		html.EscapeString(fg.Title), html.EscapeString(fg.Title))
	if strings.TrimSpace(blk.Text) != "" {
		fmt.Fprintf(&b, `<p>%s</p>`, html.EscapeString(blk.Text))
	}
	if len(blk.Attrs) > 0 {
		b.WriteString(`<dl>`)
		for _, f := range fg.Fields {
			if f.Type == ACFTab || f.Type == ACFAccordion {
				continue
			}
			if v := strings.TrimSpace(blk.Attrs[f.Name]); v != "" {
				fmt.Fprintf(&b, `<dt><strong>%s</strong></dt><dd>%s</dd>`, html.EscapeString(f.Label), html.EscapeString(v))
			}
		}
		b.WriteString(`</dl>`)
	}
	b.WriteString(`</section>`)
	return b.String()
}

// --- Options Pages Registration & Values ---

// RegisterOptionsPage registers a code-first OptionsPageSpec.
func (p *Panel) RegisterOptionsPage(spec OptionsPageSpec) error {
	spec = normalizeOptionsPageSpec(spec)
	if spec.Slug == "" {
		return errors.New("admin: options page slug is required")
	}
	if spec.UpdatedAt.IsZero() {
		spec.UpdatedAt = time.Now().UTC()
	}
	p.mu.Lock()
	p.optionsPages[spec.Slug] = spec
	p.mu.Unlock()
	return nil
}

// SaveOptionsPage validates, persists, registers, and audits an OptionsPageSpec.
func (p *Panel) SaveOptionsPage(ctx context.Context, pr *Principal, spec OptionsPageSpec) (OptionsPageSpec, error) {
	if err := p.checkCapability(ctx, pr, "acf.options_page.save", "acf:options_pages", "manage_options"); err != nil {
		return OptionsPageSpec{}, err
	}
	spec = normalizeOptionsPageSpec(spec)
	if spec.Slug == "" {
		return OptionsPageSpec{}, errors.New("admin: options page slug is required")
	}
	tid := effectiveTenantID(pr, true)
	spec.Dynamic = true
	spec.TenantID = tid
	spec.UpdatedAt = time.Now().UTC()

	key := scopedSchemaKey(tid, spec.Slug)
	p.cms.mu.Lock()
	if p.cms.OptionsPages == nil {
		p.cms.OptionsPages = make(map[string]OptionsPageSpec)
	}
	prev, hadPrev := p.cms.OptionsPages[key]
	p.cms.OptionsPages[key] = spec
	if err := p.cms.persistLocked(); err != nil {
		if hadPrev {
			p.cms.OptionsPages[key] = prev
		} else {
			delete(p.cms.OptionsPages, key)
		}
		p.cms.mu.Unlock()
		return OptionsPageSpec{}, err
	}
	p.cms.mu.Unlock()

	p.mu.Lock()
	p.optionsPages[spec.Slug] = spec
	p.mu.Unlock()

	if err := p.recordAudit(ctx, pr, "acf.options_page.saved", "acf:options_pages", spec.Slug,
		fmt.Sprintf("Saved options page %q (%s)", spec.PageTitle, spec.Slug), nil); err != nil {
		return OptionsPageSpec{}, err
	}
	return spec, nil
}

// DeleteOptionsPage removes a dynamic OptionsPageSpec.
func (p *Panel) DeleteOptionsPage(ctx context.Context, pr *Principal, slug string) error {
	if err := p.checkCapability(ctx, pr, "acf.options_page.delete", "acf:options_pages", "manage_options"); err != nil {
		return err
	}
	clean := Slugify(slug)
	tid := effectiveTenantID(pr, true)
	key := scopedSchemaKey(tid, clean)

	p.cms.mu.Lock()
	prev, hadDB := p.cms.OptionsPages[key]
	if !hadDB {
		if gPrev, okG := p.cms.OptionsPages[clean]; okG {
			key = clean
			prev = gPrev
			hadDB = true
		}
	}
	if hadDB {
		delete(p.cms.OptionsPages, key)
		if err := p.cms.persistLocked(); err != nil {
			p.cms.OptionsPages[key] = prev
			p.cms.mu.Unlock()
			return err
		}
	}
	p.cms.mu.Unlock()

	p.mu.Lock()
	_, hadMem := p.optionsPages[clean]
	delete(p.optionsPages, clean)
	p.mu.Unlock()
	if !hadDB && !hadMem {
		return ErrNotFound
	}
	return p.recordAudit(ctx, pr, "acf.options_page.deleted", "acf:options_pages", clean, fmt.Sprintf("Deleted options page %q", clean), nil)
}

// OptionsPages returns all registered/persisted OptionsPageSpecs sorted by Position then Slug.
func (p *Panel) OptionsPages(tenantID string) []OptionsPageSpec {
	tid := strings.TrimSpace(tenantID)
	merged := make(map[string]OptionsPageSpec)
	p.mu.RLock()
	for k, op := range p.optionsPages {
		if tid == "" || op.TenantID == "" || op.TenantID == tid {
			merged[k] = op
		}
	}
	p.mu.RUnlock()
	if p.cms != nil {
		p.cms.mu.RLock()
		for _, op := range p.cms.OptionsPages {
			if tid == "" || op.TenantID == "" || op.TenantID == tid {
				merged[op.Slug] = normalizeOptionsPageSpec(op)
			}
		}
		p.cms.mu.RUnlock()
	}
	out := make([]OptionsPageSpec, 0, len(merged))
	for _, op := range merged {
		out = append(out, op)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Position != out[j].Position {
			return out[i].Position < out[j].Position
		}
		return out[i].Slug < out[j].Slug
	})
	return out
}

// GetOptionsPage retrieves an OptionsPageSpec by slug.
func (p *Panel) GetOptionsPage(tenantID, slug string) (OptionsPageSpec, bool) {
	clean := Slugify(slug)
	for _, op := range p.OptionsPages(tenantID) {
		if op.Slug == clean {
			return op, true
		}
	}
	return OptionsPageSpec{}, false
}

// GetOptionsValues returns persisted structured values (merged over FieldGroup defaults) for an OptionsPageSpec.
func (p *Panel) GetOptionsValues(tenantID, pageSlug string) Record {
	clean := Slugify(pageSlug)
	out := make(Record)
	groups := p.MatchFieldGroups(FieldGroupMatchContext{
		TenantID:    tenantID,
		OptionsPage: clean,
	})
	for _, fg := range groups {
		for _, f := range fg.Fields {
			if f.DefaultValue != nil && f.Type != ACFTab && f.Type != ACFAccordion {
				out[f.Name] = cloneAnyValue(f.DefaultValue)
			}
		}
	}
	if p.cms == nil {
		return out
	}
	key := scopedSchemaKey(tenantID, clean)
	p.cms.mu.RLock()
	saved, ok := p.cms.OptionsValues[key]
	if !ok && tenantID != "" {
		saved, ok = p.cms.OptionsValues[clean]
	}
	p.cms.mu.RUnlock()
	if ok {
		for k, v := range saved {
			out[k] = cloneAnyValue(v)
		}
	}
	return out
}

// SaveOptionsValues validates input against all FieldGroups bound to pageSlug, enforces field RBAC, persists, and audits.
func (p *Panel) SaveOptionsValues(ctx context.Context, pr *Principal, pageSlug string, raw map[string]any) (Record, error) {
	tid := effectiveTenantID(pr, true)
	opSpec, ok := p.GetOptionsPage(tid, pageSlug)
	if !ok {
		return nil, ErrNotFound
	}
	reqCap := opSpec.Capability
	if reqCap == "" {
		reqCap = "manage_options"
	}
	if err := p.checkCapability(ctx, pr, "options_page.save", "options:"+opSpec.Slug, reqCap); err != nil {
		return nil, err
	}
	existing := p.GetOptionsValues(tid, opSpec.Slug)
	groups := p.MatchFieldGroups(FieldGroupMatchContext{
		TenantID:    tid,
		OptionsPage: opSpec.Slug,
		Principal:   pr,
	})
	normalized, verr := p.ValidateAndNormalizeFieldGroups(ctx, pr, tid, groups, raw, existing)
	if verr != nil {
		return nil, verr
	}
	merged := cloneRecord(existing)
	if merged == nil {
		merged = make(Record)
	}
	for k, v := range normalized {
		merged[k] = v
	}

	key := scopedSchemaKey(tid, opSpec.Slug)
	p.cms.mu.Lock()
	if p.cms.OptionsValues == nil {
		p.cms.OptionsValues = make(map[string]Record)
	}
	prev, hadPrev := p.cms.OptionsValues[key]
	p.cms.OptionsValues[key] = merged
	if err := p.cms.persistLocked(); err != nil {
		if hadPrev {
			p.cms.OptionsValues[key] = prev
		} else {
			delete(p.cms.OptionsValues, key)
		}
		p.cms.mu.Unlock()
		return nil, err
	}
	p.cms.mu.Unlock()

	if err := p.recordAudit(ctx, pr, "options_page.updated", "options:"+opSpec.Slug, opSpec.Slug,
		fmt.Sprintf("Updated options page %q", opSpec.PageTitle), nil); err != nil {
		return nil, err
	}
	return cloneRecord(merged), nil
}

// --- Location Rules, Clone Expansion, Field RBAC & Isomorphic Conditional Logic ---

// MatchFieldGroups evaluates all active FieldGroupSpecs against mctx (OR-of-AND LocationGroups),
// expands any ACFClone fields cycle-safely, and filters fields by Principal ViewRoles when Principal is non-nil.
func (p *Panel) MatchFieldGroups(mctx FieldGroupMatchContext) []FieldGroupSpec {
	all := p.FieldGroups(mctx.TenantID)
	byKeyOrSlug := make(map[string]FieldGroupSpec, len(all)*2)
	for _, fg := range all {
		byKeyOrSlug[fg.Slug] = fg
		if fg.Key != "" {
			byKeyOrSlug[fg.Key] = fg
		}
	}

	var termTokens []string
	if len(mctx.TermIDs) > 0 && p.cms != nil {
		p.cms.mu.RLock()
		for _, tidRef := range mctx.TermIDs {
			termTokens = append(termTokens, strings.ToLower(tidRef))
			if tm, ok := p.cms.Terms[tidRef]; ok {
				termTokens = append(termTokens, strings.ToLower(tm.Slug), strings.ToLower(tm.Taxonomy+":"+tm.Slug), strings.ToLower(tm.Taxonomy+":"+tm.ID))
			}
		}
		p.cms.mu.RUnlock()
	}

	var out []FieldGroupSpec
	for _, fg := range all {
		if !fg.Active {
			continue
		}
		if !evaluateLocationGroups(fg.LocationGroups, mctx, termTokens) {
			continue
		}
		expanded := fg
		expanded.Fields = expandCloneFields(fg.Fields, byKeyOrSlug, map[string]bool{fg.Slug: true, fg.Key: true})
		if mctx.Principal != nil {
			expanded.Fields = filterFieldsByViewRoles(expanded.Fields, mctx.Principal)
		}
		out = append(out, expanded)
	}
	return out
}

func evaluateLocationGroups(groups [][]ACFLocationRule, mctx FieldGroupMatchContext, termTokens []string) bool {
	if len(groups) == 0 {
		return false
	}
	for _, andGroup := range groups {
		if len(andGroup) == 0 {
			continue
		}
		allMatch := true
		for _, rule := range andGroup {
			if !evaluateSingleLocationRule(rule, mctx, termTokens) {
				allMatch = false
				break
			}
		}
		if allMatch {
			return true
		}
	}
	return false
}

func evaluateSingleLocationRule(rule ACFLocationRule, mctx FieldGroupMatchContext, termTokens []string) bool {
	op := strings.TrimSpace(rule.Operator)
	if op == "" {
		op = "=="
	}
	want := strings.ToLower(strings.TrimSpace(rule.Value))
	var eq bool

	switch strings.ToLower(strings.TrimSpace(rule.Param)) {
	case "post_type":
		got := strings.ToLower(Slugify(mctx.PostType))
		eq = got != "" && (got == Slugify(want) || (want == "all" && got != ""))
	case "page_template":
		got := strings.ToLower(strings.TrimSpace(mctx.PageTemplate))
		if got == "" {
			got = "default"
		}
		eq = mctx.PostType != "" && got == want
	case "post_status":
		got := strings.ToLower(strings.TrimSpace(mctx.PostStatus))
		if got == "" {
			got = string(StatusDraft)
		}
		eq = mctx.PostType != "" && got == want
	case "post_taxonomy":
		eq = slices.Contains(termTokens, want)
	case "options_page":
		got := strings.ToLower(Slugify(mctx.OptionsPage))
		eq = got != "" && got == Slugify(want)
	case "block":
		got := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(mctx.BlockName)), "acf/")
		cleanWant := strings.TrimPrefix(want, "acf/")
		eq = got != "" && Slugify(got) == Slugify(cleanWant)
	case "user_role", "current_user_role":
		if mctx.UserRole != "" {
			eq = strings.EqualFold(mctx.UserRole, want)
		} else if mctx.Principal != nil {
			if mctx.Principal.IsSuperAdmin && (want == "administrator" || want == "admin" || want == "super_admin") {
				eq = true
			} else {
				eq = mctx.Principal.HasRole(want)
			}
		}
	case "taxonomy", "taxonomy_term":
		got := Slugify(mctx.Taxonomy)
		eq = got != "" && (want == "all" || got == Slugify(want))
	case "user_form":
		got := strings.ToLower(strings.TrimSpace(mctx.UserForm))
		eq = got != "" && (want == "all" || got == want)
	case "attachment", "media":
		if mctx.IsAttachment || mctx.AttachmentMIME != "" {
			if want == "all" || want == "" {
				eq = true
			} else {
				mimeLow := strings.ToLower(strings.TrimSpace(mctx.AttachmentMIME))
				eq = mimeLow == want || strings.HasPrefix(mimeLow, want+"/")
			}
		}
	case "comment":
		if mctx.IsComment {
			eq = want == "all" || want == "" || Slugify(mctx.CommentPostType) == Slugify(want)
		}
	case "nav_menu_item", "nav_menu":
		if mctx.IsNavMenuItem {
			eq = want == "all" || want == "" || Slugify(mctx.MenuLocation) == Slugify(want)
		}
	case "resource":
		got := Slugify(mctx.ResourceSlug)
		eq = got != "" && (want == "all" || got == Slugify(want))
	default:
		eq = false
	}

	if op == "!=" {
		return !eq
	}
	return eq
}

func expandCloneFields(fields []ACFFieldSpec, registry map[string]FieldGroupSpec, visited map[string]bool) []ACFFieldSpec {
	var out []ACFFieldSpec
	for _, f := range fields {
		if f.Type != ACFClone {
			cp := f
			if len(f.SubFields) > 0 {
				cp.SubFields = expandCloneFields(f.SubFields, registry, visited)
			}
			if len(f.Layouts) > 0 {
				cp.Layouts = slices.Clone(f.Layouts)
				for li := range cp.Layouts {
					cp.Layouts[li].SubFields = expandCloneFields(cp.Layouts[li].SubFields, registry, visited)
				}
			}
			out = append(out, cp)
			continue
		}
		for _, target := range f.CloneTargets {
			grpRef, fieldRef, hasSpecificField := strings.Cut(strings.TrimSpace(target), ":")
			grp, ok := registry[grpRef]
			if !ok {
				grp, ok = registry[Slugify(grpRef)]
			}
			if !ok || visited[grp.Slug] {
				continue
			}
			nextVisited := make(map[string]bool, len(visited)+2)
			for k, v := range visited {
				nextVisited[k] = v
			}
			nextVisited[grp.Slug] = true
			nextVisited[grp.Key] = true

			resolved := expandCloneFields(grp.Fields, registry, nextVisited)
			for _, rf := range resolved {
				if hasSpecificField && rf.Name != normalizeFieldName(fieldRef) && rf.Key != fieldRef {
					continue
				}
				cloned := rf
				if f.PrefixName && f.Name != "" {
					cloned.Name = f.Name + "_" + rf.Name
				}
				if f.PrefixLabel && f.Label != "" {
					cloned.Label = f.Label + " — " + rf.Label
				}
				out = append(out, cloned)
			}
		}
	}
	return out
}

// PrincipalCanViewACFField reports whether pr is allowed to view field f.
func PrincipalCanViewACFField(pr *Principal, f ACFFieldSpec) bool {
	if len(f.ViewRoles) == 0 {
		return true
	}
	if pr == nil {
		return false
	}
	if pr.IsSuperAdmin || pr.HasRole("administrator") || pr.HasRole("admin") || pr.HasRole("super_admin") {
		return true
	}
	for _, role := range f.ViewRoles {
		if pr.HasRole(role) {
			return true
		}
	}
	return false
}

// PrincipalCanEditACFField reports whether pr is allowed to modify field f.
func PrincipalCanEditACFField(pr *Principal, f ACFFieldSpec) bool {
	if !PrincipalCanViewACFField(pr, f) {
		return false
	}
	if len(f.EditRoles) == 0 {
		return true
	}
	if pr == nil {
		return false
	}
	if pr.IsSuperAdmin || pr.HasRole("administrator") || pr.HasRole("admin") || pr.HasRole("super_admin") {
		return true
	}
	for _, role := range f.EditRoles {
		if pr.HasRole(role) {
			return true
		}
	}
	return false
}

func filterFieldsByViewRoles(fields []ACFFieldSpec, pr *Principal) []ACFFieldSpec {
	var out []ACFFieldSpec
	for _, f := range fields {
		if !PrincipalCanViewACFField(pr, f) {
			continue
		}
		cp := f
		if len(f.SubFields) > 0 {
			cp.SubFields = filterFieldsByViewRoles(f.SubFields, pr)
		}
		if len(f.Layouts) > 0 {
			cp.Layouts = slices.Clone(f.Layouts)
			for li := range cp.Layouts {
				cp.Layouts[li].SubFields = filterFieldsByViewRoles(cp.Layouts[li].SubFields, pr)
			}
		}
		out = append(out, cp)
	}
	return out
}

// EvaluateACFConditionalGroups evaluates OR-of-AND conditional logic groups against sibling field values.
// An empty slice of conditional groups always returns true (visible/enabled).
func EvaluateACFConditionalGroups(groups [][]ACFConditionRule, values map[string]any) bool {
	if len(groups) == 0 {
		return true
	}
	for _, andGroup := range groups {
		if len(andGroup) == 0 {
			continue
		}
		allPass := true
		for _, rule := range andGroup {
			if !evaluateSingleConditionRule(rule, values) {
				allPass = false
				break
			}
		}
		if allPass {
			return true
		}
	}
	return false
}

func evaluateSingleConditionRule(rule ACFConditionRule, values map[string]any) bool {
	var raw any
	if values != nil {
		raw = values[rule.Field]
	}
	isEmpty := isACFValueEmpty(raw)
	op := strings.ToLower(strings.TrimSpace(rule.Operator))
	if op == "" {
		op = "=="
	}
	switch op {
	case "empty":
		return isEmpty
	case "not_empty":
		return !isEmpty
	}

	want := strings.TrimSpace(rule.Value)
	switch op {
	case "==":
		return acfValueMatchesString(raw, want)
	case "!=":
		return !acfValueMatchesString(raw, want)
	case "contains":
		return acfValueContainsSubstring(raw, want)
	case "in":
		return acfValueInSet(raw, want)
	case "matches_regex", "regex":
		return acfValueMatchesRegex(raw, want)
	case ">", "<", ">=", "<=":
		gotNum, okGot := acfValueAsFloat(raw)
		wantNum, errWant := strconv.ParseFloat(want, 64)
		if !okGot || errWant != nil {
			return false
		}
		switch op {
		case ">":
			return gotNum > wantNum
		case "<":
			return gotNum < wantNum
		case ">=":
			return gotNum >= wantNum
		default:
			return gotNum <= wantNum
		}
	default:
		return false
	}
}

func isACFValueEmpty(v any) bool {
	if v == nil {
		return true
	}
	switch tv := v.(type) {
	case bool:
		return !tv
	case string:
		return strings.TrimSpace(tv) == "" || tv == "false" || tv == "0"
	case []string:
		return len(tv) == 0
	case []any:
		return len(tv) == 0
	case []map[string]any:
		return len(tv) == 0
	case map[string]any:
		if u, hasU := tv["url"]; hasU {
			return strings.TrimSpace(fmt.Sprint(u)) == ""
		}
		return len(tv) == 0
	case ACFLinkValue:
		return strings.TrimSpace(tv.URL) == ""
	default:
		return strings.TrimSpace(fmt.Sprint(v)) == ""
	}
}

func acfValueMatchesString(v any, want string) bool {
	if v == nil {
		return want == "" || want == "0" || strings.EqualFold(want, "false")
	}
	switch tv := v.(type) {
	case bool:
		if tv {
			return want == "1" || strings.EqualFold(want, "true") || strings.EqualFold(want, "yes") || strings.EqualFold(want, "on")
		}
		return want == "0" || want == "" || strings.EqualFold(want, "false") || strings.EqualFold(want, "no")
	case []string:
		for _, item := range tv {
			if strings.EqualFold(strings.TrimSpace(item), want) {
				return true
			}
		}
		return false
	case []any:
		for _, item := range tv {
			if strings.EqualFold(strings.TrimSpace(fmt.Sprint(item)), want) {
				return true
			}
		}
		return false
	case float64:
		if wn, err := strconv.ParseFloat(want, 64); err == nil {
			return tv == wn
		}
		return strconv.FormatFloat(tv, 'f', -1, 64) == want
	case int:
		return strconv.Itoa(tv) == want
	default:
		got := strings.TrimSpace(fmt.Sprint(v))
		if strings.EqualFold(got, want) {
			return true
		}
		if (got == "true" && want == "1") || (got == "1" && strings.EqualFold(want, "true")) {
			return true
		}
		if (got == "false" && want == "0") || (got == "0" && strings.EqualFold(want, "false")) {
			return true
		}
		return false
	}
}

func acfValueContainsSubstring(v any, want string) bool {
	lowWant := strings.ToLower(want)
	if lowWant == "" {
		return true
	}
	switch tv := v.(type) {
	case []string:
		for _, item := range tv {
			if strings.Contains(strings.ToLower(item), lowWant) {
				return true
			}
		}
		return false
	case []any:
		for _, item := range tv {
			if strings.Contains(strings.ToLower(fmt.Sprint(item)), lowWant) {
				return true
			}
		}
		return false
	default:
		return strings.Contains(strings.ToLower(fmt.Sprint(v)), lowWant)
	}
}

func acfValueAsFloat(v any) (float64, bool) {
	switch tv := v.(type) {
	case float64:
		return tv, !math.IsNaN(tv) && !math.IsInf(tv, 0)
	case int:
		return float64(tv), true
	case int64:
		return float64(tv), true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(tv), 64)
		return f, err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
	default:
		f, err := strconv.ParseFloat(strings.TrimSpace(fmt.Sprint(v)), 64)
		return f, err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
	}
}

// --- Server-Side Validation, Coercion & Field-Level RBAC Enforcement ---

// ValidateAndNormalizeFieldGroups validates and coerces rawInput across all matched FieldGroupSpecs,
// enforcing Field-Level EditRoles (preserving existing values on restricted fields) and skipping
// Required checks on fields hidden by ConditionalGroups.
func (p *Panel) ValidateAndNormalizeFieldGroups(
	ctx context.Context,
	pr *Principal,
	tenantID string,
	groups []FieldGroupSpec,
	rawInput map[string]any,
	existing Record,
) (Record, *ValidationError) {
	out := make(Record)
	if existing != nil {
		for k, v := range existing {
			out[k] = cloneAnyValue(v)
		}
	}
	if rawInput == nil {
		rawInput = map[string]any{}
	}

	// Build a merged evaluation scope so conditional logic sees both submitted and pre-existing values
	evalScope := make(map[string]any, len(out)+len(rawInput))
	for k, v := range out {
		evalScope[k] = v
	}
	for k, v := range rawInput {
		evalScope[k] = v
	}

	verr := &ValidationError{}
	for _, fg := range groups {
		p.validateACFFieldSlice(ctx, pr, tenantID, "", fg.Fields, rawInput, existing, evalScope, out, verr)
	}
	if verr.HasAny() {
		return nil, verr
	}
	return out, nil
}

func (p *Panel) validateACFFieldSlice(
	ctx context.Context,
	pr *Principal,
	tenantID string,
	errPrefix string,
	fields []ACFFieldSpec,
	rawInput map[string]any,
	existing map[string]any,
	evalScope map[string]any,
	dst map[string]any,
	verr *ValidationError,
) {
	for _, f := range fields {
		if f.Type == ACFTab || f.Type == ACFAccordion || f.Type == ACFClone || f.Type == ACFComputed {
			continue
		}
		errKey := f.Name
		if errPrefix != "" {
			errKey = errPrefix + "." + f.Name
		}

		// Enforce Field-Level EditRoles: unauthorized principals cannot overwrite restricted fields
		if !PrincipalCanEditACFField(pr, f) {
			if existing != nil {
				if prevVal, hasPrev := existing[f.Name]; hasPrev {
					dst[f.Name] = cloneAnyValue(prevVal)
					evalScope[f.Name] = dst[f.Name]
				}
			}
			continue
		}

		visible := EvaluateACFConditionalGroups(f.ConditionalGroups, evalScope)
		rawVal, present := rawInput[f.Name]
		if !present && f.DefaultValue != nil && (existing == nil || existing[f.Name] == nil) {
			rawVal = f.DefaultValue
			present = true
		}

		// When hidden by Conditional Logic, never fail Required; store sanitized value if present or preserve empty/existing
		if !visible {
			if present && !isACFValueEmpty(rawVal) {
				coerced, cErr := p.coerceSingleACFField(ctx, pr, tenantID, errKey, f, rawVal, existingMapForSub(existing, f.Name), false)
				if cErr == nil {
					dst[f.Name] = coerced
					evalScope[f.Name] = coerced
				}
			} else if f.Type == ACFTrueFalse {
				dst[f.Name] = false
				evalScope[f.Name] = false
			}
			continue
		}

		coerced, fieldVerr := p.coerceSingleACFField(ctx, pr, tenantID, errKey, f, rawVal, existingMapForSub(existing, f.Name), f.Required)
		if fieldVerr != nil {
			for k, msgs := range fieldVerr.Errors {
				for _, m := range msgs {
					verr.Add(k, m)
				}
			}
			continue
		}
		dst[f.Name] = coerced
		evalScope[f.Name] = coerced
		if f.Type == ACFRelationship && len(f.PivotSubFields) > 0 {
			p.extractAndValidateRelationshipPivots(ctx, pr, tenantID, errKey, f, rawVal, rawInput, existing, dst, verr)
		}
	}
	// Second pass: deterministically evaluate ACFComputed fields once sibling fields have been normalized
	for _, f := range fields {
		if f.Type != ACFComputed || f.Name == "" {
			continue
		}
		val, cErr := EvaluateComputedFormula(f.Formula, evalScope)
		if cErr != nil {
			errKey := f.Name
			if errPrefix != "" {
				errKey = errPrefix + "." + f.Name
			}
			verr.Add(errKey, fmt.Sprintf("%s formula error: %v", f.Label, cErr))
			continue
		}
		dst[f.Name] = val
		evalScope[f.Name] = val
	}
}

func existingMapForSub(existing map[string]any, key string) map[string]any {
	if existing == nil {
		return nil
	}
	if m, ok := existing[key].(map[string]any); ok {
		return m
	}
	if r, ok := existing[key].(Record); ok {
		return r
	}
	return nil
}

func (p *Panel) coerceSingleACFField(
	ctx context.Context,
	pr *Principal,
	tenantID string,
	errKey string,
	f ACFFieldSpec,
	rawVal any,
	existingSub map[string]any,
	enforceRequired bool,
) (any, *ValidationError) {
	ve := &ValidationError{}
	lbl := f.Label
	if strings.TrimSpace(lbl) == "" {
		lbl = f.Name
	}

	// V11 Advanced Native Field Types
	switch f.Type {
	case ACFComputed, ACFColorToken, ACFIcon, ACFMoney, ACFDateRange, ACFDuration, ACFGeoPoint, ACFKeyValue, ACFMatrixTable, ACFRating, ACFRichBlocks:
		return p.coerceV11FieldType(ctx, pr, tenantID, errKey, f, rawVal, enforceRequired)
	}

	switch f.Type {
	case ACFTrueFalse:
		if rawVal == nil {
			return false, nil
		}
		switch tv := rawVal.(type) {
		case bool:
			return tv, nil
		default:
			low := strings.ToLower(strings.TrimSpace(fmt.Sprint(rawVal)))
			return low == "true" || low == "1" || low == "on" || low == "yes", nil
		}

	case ACFGroup:
		rawMap := decodeMapAny(rawVal)
		subOut := make(Record)
		if existingSub != nil {
			for k, v := range existingSub {
				subOut[k] = cloneAnyValue(v)
			}
		}
		subEval := make(map[string]any, len(subOut)+len(rawMap))
		for k, v := range subOut {
			subEval[k] = v
		}
		for k, v := range rawMap {
			subEval[k] = v
		}
		p.validateACFFieldSlice(ctx, pr, tenantID, errKey, f.SubFields, rawMap, existingSub, subEval, subOut, ve)
		if ve.HasAny() {
			return nil, ve
		}
		return map[string]any(subOut), nil

	case ACFRepeater:
		rows := decodeSliceOfMaps(rawVal)
		if enforceRequired && len(rows) == 0 {
			ve.Add(errKey, fmt.Sprintf("%s requires at least 1 row", lbl))
			return nil, ve
		}
		if f.MinRows > 0 && len(rows) < f.MinRows && (enforceRequired || len(rows) > 0) {
			ve.Add(errKey, fmt.Sprintf("%s requires at least %d row(s)", lbl, f.MinRows))
			return nil, ve
		}
		if f.MaxRows > 0 && len(rows) > f.MaxRows {
			ve.Add(errKey, fmt.Sprintf("%s allows at most %d row(s)", lbl, f.MaxRows))
			return nil, ve
		}
		normRows := make([]map[string]any, 0, len(rows))
		for idx, rMap := range rows {
			rowOut := make(Record)
			rowEval := make(map[string]any, len(rMap))
			for k, v := range rMap {
				rowEval[k] = v
			}
			rowPrefix := fmt.Sprintf("%s[%d]", errKey, idx)
			p.validateACFFieldSlice(ctx, pr, tenantID, rowPrefix, f.SubFields, rMap, nil, rowEval, rowOut, ve)
			normRows = append(normRows, map[string]any(rowOut))
		}
		if ve.HasAny() {
			return nil, ve
		}
		return normRows, nil

	case ACFFlexibleContent:
		blocks := decodeSliceOfMaps(rawVal)
		if enforceRequired && len(blocks) == 0 {
			ve.Add(errKey, fmt.Sprintf("%s requires at least 1 layout block", lbl))
			return nil, ve
		}
		layoutSpecs := make(map[string]ACFFlexibleLayout, len(f.Layouts))
		layoutCounts := make(map[string]int, len(f.Layouts))
		for _, lay := range f.Layouts {
			layoutSpecs[lay.Name] = lay
		}
		normBlocks := make([]map[string]any, 0, len(blocks))
		for idx, bMap := range blocks {
			layName := normalizeFieldName(strOrEmpty(bMap["acf_fc_layout"]))
			if layName == "" {
				layName = normalizeFieldName(strOrEmpty(bMap["layout"]))
			}
			laySpec, ok := layoutSpecs[layName]
			if !ok {
				ve.Add(fmt.Sprintf("%s[%d]", errKey, idx), fmt.Sprintf("Unsupported flexible layout %q", layName))
				continue
			}
			layoutCounts[layName]++
			blkOut := Record{"acf_fc_layout": layName}
			blkEval := make(map[string]any, len(bMap))
			for k, v := range bMap {
				blkEval[k] = v
			}
			p.validateACFFieldSlice(ctx, pr, tenantID, fmt.Sprintf("%s[%d]", errKey, idx), laySpec.SubFields, bMap, nil, blkEval, blkOut, ve)
			normBlocks = append(normBlocks, map[string]any(blkOut))
		}
		for _, lay := range f.Layouts {
			cnt := layoutCounts[lay.Name]
			if lay.Min > 0 && cnt < lay.Min && (enforceRequired || len(normBlocks) > 0) {
				ve.Add(errKey, fmt.Sprintf("Layout %q requires at least %d instance(s)", lay.Label, lay.Min))
			}
			if lay.Max > 0 && cnt > lay.Max {
				ve.Add(errKey, fmt.Sprintf("Layout %q allows at most %d instance(s)", lay.Label, lay.Max))
			}
		}
		if ve.HasAny() {
			return nil, ve
		}
		return normBlocks, nil

	case ACFLink:
		lnk := decodeACFLink(rawVal)
		if strings.TrimSpace(lnk.URL) == "" {
			if enforceRequired {
				ve.Add(errKey, fmt.Sprintf("%s URL is required", lbl))
				return nil, ve
			}
			return map[string]any{"url": "", "title": "", "target": ""}, nil
		}
		if !IsSafeHrefOrSrc(lnk.URL) {
			ve.Add(errKey, fmt.Sprintf("%s must use a safe URL scheme (http, https, mailto, /, or #)", lbl))
			return nil, ve
		}
		target := "_self"
		if lnk.Target == "_blank" {
			target = "_blank"
		}
		return map[string]any{
			"url":    strings.TrimSpace(lnk.URL),
			"title":  strings.TrimSpace(lnk.Title),
			"target": target,
		}, nil

	case ACFGallery, ACFMultiSelect, ACFCheckbox, ACFRelationship:
		ids := decodeRelationshipTargetIDs(rawVal)
		if enforceRequired && len(ids) == 0 {
			ve.Add(errKey, fmt.Sprintf("%s is required", lbl))
			return nil, ve
		}
		if f.MinItems > 0 && len(ids) < f.MinItems && (enforceRequired || len(ids) > 0) {
			ve.Add(errKey, fmt.Sprintf("%s requires at least %d item(s)", lbl, f.MinItems))
			return nil, ve
		}
		if f.MaxItems > 0 && len(ids) > f.MaxItems {
			ve.Add(errKey, fmt.Sprintf("%s allows at most %d item(s)", lbl, f.MaxItems))
			return nil, ve
		}
		if (f.Type == ACFMultiSelect || f.Type == ACFCheckbox) && len(f.Choices) > 0 {
			for _, v := range ids {
				if !slices.ContainsFunc(f.Choices, func(opt FieldOption) bool { return opt.Value == v }) {
					ve.Add(errKey, fmt.Sprintf("%s contains unsupported choice %q", lbl, v))
				}
			}
		}
		if f.Type == ACFRelationship && len(ids) > 0 && p != nil {
			p.validatePolymorphicRelationshipTargets(ctx, tenantID, errKey, lbl, f, ids, ve)
		}
		if ve.HasAny() {
			return nil, ve
		}
		return ids, nil

	case ACFTaxonomy:
		if f.Multiple {
			ids := decodeStringSlice(rawVal)
			if enforceRequired && len(ids) == 0 {
				ve.Add(errKey, fmt.Sprintf("%s is required", lbl))
				return nil, ve
			}
			return ids, nil
		}
	}

	// Scalar types
	strVal := strOrEmpty(rawVal)
	if strVal == "" {
		if enforceRequired {
			ve.Add(errKey, fmt.Sprintf("%s is required", lbl))
			return nil, ve
		}
		return "", nil
	}

	switch f.Type {
	case ACFNumber, ACFRange:
		num, ok := acfValueAsFloat(rawVal)
		if !ok {
			ve.Add(errKey, fmt.Sprintf("%s must be a valid number", lbl))
			return nil, ve
		}
		if f.Min != nil && num < *f.Min {
			ve.Add(errKey, fmt.Sprintf("%s must be at least %v", lbl, *f.Min))
			return nil, ve
		}
		if f.Max != nil && num > *f.Max {
			ve.Add(errKey, fmt.Sprintf("%s must be at most %v", lbl, *f.Max))
			return nil, ve
		}
		return num, nil

	case ACFEmail:
		addr, err := mail.ParseAddress(strVal)
		if err != nil || addr.Address != strVal {
			ve.Add(errKey, fmt.Sprintf("%s must be a valid email address", lbl))
			return nil, ve
		}
		return strings.ToLower(strVal), nil

	case ACFURL:
		u, err := url.Parse(strVal)
		if err != nil || ((u.Scheme != "http" && u.Scheme != "https") || u.Host == "") && !strings.HasPrefix(strVal, "/") {
			ve.Add(errKey, fmt.Sprintf("%s must be an http://, https://, or relative / URL", lbl))
			return nil, ve
		}
		return strVal, nil

	case ACFSelect, ACFRadio, ACFButtonGroup:
		if len(f.Choices) > 0 && !slices.ContainsFunc(f.Choices, func(opt FieldOption) bool { return opt.Value == strVal }) {
			ve.Add(errKey, fmt.Sprintf("%s has an unsupported option %q", lbl, strVal))
			return nil, ve
		}
		return strVal, nil

	case ACFDate:
		if _, err := time.Parse("2006-01-02", strVal); err != nil {
			ve.Add(errKey, fmt.Sprintf("%s must be YYYY-MM-DD", lbl))
			return nil, ve
		}
		return strVal, nil

	case ACFDateTime:
		if _, err := parseFlexibleTime(strVal); err != nil {
			ve.Add(errKey, fmt.Sprintf("%s must be a valid date/time", lbl))
			return nil, ve
		}
		return strVal, nil

	case ACFColor:
		if !strings.HasPrefix(strVal, "#") || (len(strVal) != 4 && len(strVal) != 7) {
			ve.Add(errKey, fmt.Sprintf("%s must be a hex color (#RGB or #RRGGBB)", lbl))
			return nil, ve
		}
		return strings.ToLower(strVal), nil

	case ACFPostObject:
		if p != nil && p.cms != nil {
			p.cms.mu.RLock()
			it, ok := p.cms.Content[strVal]
			p.cms.mu.RUnlock()
			if !ok || (tenantID != "" && it.TenantID != "" && it.TenantID != tenantID) {
				ve.Add(errKey, fmt.Sprintf("%s references non-existent content ID %q", lbl, strVal))
				return nil, ve
			}
			if len(f.TargetPostTypes) > 0 && !slices.ContainsFunc(f.TargetPostTypes, func(pt string) bool { return Slugify(pt) == it.Type }) {
				ve.Add(errKey, fmt.Sprintf("%s item %q has post type %q", lbl, strVal, it.Type))
				return nil, ve
			}
		}
		return strVal, nil

	default:
		if f.MaxLength > 0 && len([]rune(strVal)) > f.MaxLength {
			ve.Add(errKey, fmt.Sprintf("%s must be at most %d characters", lbl, f.MaxLength))
			return nil, ve
		}
		if strings.TrimSpace(f.ValidationRegex) != "" {
			if !acfStringMatchesPattern(strVal, f.ValidationRegex) {
				ve.Add(errKey, fmt.Sprintf("%s does not match required format %s", lbl, f.ValidationRegex))
				return nil, ve
			}
		}
		return strVal, nil
	}
}

func decodeMapAny(v any) map[string]any {
	if v == nil {
		return map[string]any{}
	}
	switch tv := v.(type) {
	case map[string]any:
		return tv
	case Record:
		return tv
	case string:
		s := strings.TrimSpace(tv)
		if strings.HasPrefix(s, "{") {
			var out map[string]any
			if json.Unmarshal([]byte(s), &out) == nil && out != nil {
				return out
			}
		}
	}
	return map[string]any{}
}

func decodeSliceOfMaps(v any) []map[string]any {
	if v == nil {
		return nil
	}
	switch tv := v.(type) {
	case []map[string]any:
		return tv
	case []any:
		out := make([]map[string]any, 0, len(tv))
		for _, elem := range tv {
			if m, ok := elem.(map[string]any); ok {
				out = append(out, m)
			} else if r, ok := elem.(Record); ok {
				out = append(out, r)
			}
		}
		return out
	case string:
		s := strings.TrimSpace(tv)
		if strings.HasPrefix(s, "[") {
			var out []map[string]any
			if json.Unmarshal([]byte(s), &out) == nil {
				return out
			}
		}
	}
	return nil
}

func decodeACFLink(v any) ACFLinkValue {
	if v == nil {
		return ACFLinkValue{}
	}
	switch tv := v.(type) {
	case ACFLinkValue:
		return tv
	case map[string]any:
		return ACFLinkValue{
			URL:    strOrEmpty(tv["url"]),
			Title:  strOrEmpty(tv["title"]),
			Target: strOrEmpty(tv["target"]),
		}
	case Record:
		return ACFLinkValue{
			URL:    strOrEmpty(tv["url"]),
			Title:  strOrEmpty(tv["title"]),
			Target: strOrEmpty(tv["target"]),
		}
	case string:
		s := strings.TrimSpace(tv)
		if strings.HasPrefix(s, "{") {
			var lnk ACFLinkValue
			if json.Unmarshal([]byte(s), &lnk) == nil {
				return lnk
			}
		}
		return ACFLinkValue{URL: s}
	default:
		return ACFLinkValue{}
	}
}

func decodeStringSlice(v any) []string {
	if v == nil {
		return nil
	}
	var raw []string
	switch tv := v.(type) {
	case []string:
		raw = tv
	case []any:
		for _, elem := range tv {
			raw = append(raw, fmt.Sprint(elem))
		}
	case string:
		s := strings.TrimSpace(tv)
		if s == "" {
			return nil
		}
		if strings.HasPrefix(s, "[") {
			if json.Unmarshal([]byte(s), &raw) != nil {
				raw = strings.Split(s, ",")
			}
		} else {
			raw = strings.Split(s, ",")
		}
	default:
		raw = []string{fmt.Sprint(v)}
	}
	var out []string
	for _, item := range raw {
		clean := strings.TrimSpace(item)
		if clean != "" && !slices.Contains(out, clean) {
			out = append(out, clean)
		}
	}
	return out
}

// --- Bidirectional Post Relationship Synchronization ---

func (p *Panel) syncBidirectionalRelationships(
	ctx context.Context,
	tenantID string,
	groups []FieldGroupSpec,
	saved ContentItem,
	prev ContentItem,
) {
	p.syncPolymorphicBidirectionalRelationships(ctx, tenantID, groups, saved, prev)
}

// --- List Table Column Helpers, Filtering, Search & Quick/Bulk Edit ---

// ListTableACFFields returns all flattened top-level ACFFieldSpecs configured with ShowInListTable
// across active FieldGroupSpecs targeting postType (filtered by pr ViewRoles).
func (p *Panel) ListTableACFFields(tenantID, postType string, pr *Principal) []ACFFieldSpec {
	groups := p.MatchFieldGroups(FieldGroupMatchContext{
		TenantID:  tenantID,
		PostType:  postType,
		Principal: pr,
	})
	seen := make(map[string]bool)
	var out []ACFFieldSpec
	for _, fg := range groups {
		for _, f := range fg.Fields {
			if f.ShowInListTable && !seen[f.Name] {
				seen[f.Name] = true
				out = append(out, f)
			}
		}
	}
	return out
}

// QuickOrBulkEditableACFFields returns top-level ACFFieldSpecs enabled for inline Quick Edit or Bulk Edit.
func (p *Panel) QuickOrBulkEditableACFFields(tenantID, postType string, pr *Principal, bulk bool) []ACFFieldSpec {
	groups := p.MatchFieldGroups(FieldGroupMatchContext{
		TenantID:  tenantID,
		PostType:  postType,
		Principal: pr,
	})
	seen := make(map[string]bool)
	var out []ACFFieldSpec
	for _, fg := range groups {
		for _, f := range fg.Fields {
			ok := f.QuickEditable
			if bulk {
				ok = f.BulkEditable
			}
			if ok && PrincipalCanEditACFField(pr, f) && !seen[f.Name] {
				seen[f.Name] = true
				out = append(out, f)
			}
		}
	}
	return out
}

func (p *Panel) prepareQuickOrBulkACFFields(ctx context.Context, pr *Principal, postType, tenantID string, rawFields map[string]any) map[string]any {
	groups := p.MatchFieldGroups(FieldGroupMatchContext{
		TenantID:  tenantID,
		PostType:  postType,
		Principal: pr,
	})
	allowed := make(map[string]ACFFieldSpec)
	for _, fg := range groups {
		for _, f := range fg.Fields {
			if (f.QuickEditable || f.BulkEditable) && PrincipalCanEditACFField(pr, f) {
				allowed[f.Name] = f
			}
		}
	}
	out := make(map[string]any)
	for k, rawV := range rawFields {
		f, ok := allowed[k]
		if !ok {
			continue
		}
		if coerced, ve := p.coerceSingleACFField(ctx, pr, tenantID, k, f, rawV, nil, false); ve == nil {
			out[k] = coerced
		}
	}
	return out
}

func contentMatchesACFFieldFilters(it ContentItem, filters map[string]string) bool {
	for fk, want := range filters {
		want = strings.TrimSpace(want)
		if want == "" {
			continue
		}
		if it.Fields == nil || !acfValueMatchesString(it.Fields[fk], want) {
			return false
		}
	}
	return true
}

func compareACFFieldValues(a, b any) int {
	na, oka := acfValueAsFloat(a)
	nb, okb := acfValueAsFloat(b)
	if oka && okb {
		if na < nb {
			return -1
		}
		if na > nb {
			return 1
		}
		return 0
	}
	return strings.Compare(strings.ToLower(strOrEmpty(a)), strings.ToLower(strOrEmpty(b)))
}

func acfValueContainsNeedle(v any, needle string) bool {
	if v == nil {
		return false
	}
	switch tv := v.(type) {
	case string:
		return strings.Contains(strings.ToLower(tv), needle)
	case []string:
		for _, s := range tv {
			if strings.Contains(strings.ToLower(s), needle) {
				return true
			}
		}
	case map[string]any:
		for _, mv := range tv {
			if acfValueContainsNeedle(mv, needle) {
				return true
			}
		}
	case Record:
		for _, mv := range tv {
			if acfValueContainsNeedle(mv, needle) {
				return true
			}
		}
	case []map[string]any:
		for _, row := range tv {
			if acfValueContainsNeedle(row, needle) {
				return true
			}
		}
	case []any:
		for _, elem := range tv {
			if acfValueContainsNeedle(elem, needle) {
				return true
			}
		}
	default:
		return strings.Contains(strings.ToLower(fmt.Sprint(v)), needle)
	}
	return false
}

// --- Enterprise Schema Portability: Export/Import Bundle, Local JSON Sync & Go Struct Codegen ---

// ExportACFSchemaBundle exports deterministic JSON for all dynamic CPTs, dynamic Taxonomies, Field Groups, and Options Pages.
func (p *Panel) ExportACFSchemaBundle(tenantID string) ([]byte, error) {
	var dynCTs []ContentTypeSpec
	for _, ct := range p.ContentTypes() {
		if ct.Dynamic || (ct.Slug != "post" && ct.Slug != "page") {
			dynCTs = append(dynCTs, ct)
		}
	}
	var dynTxs []TaxonomySpec
	for _, tx := range p.Taxonomies() {
		if tx.Dynamic || (tx.Slug != "category" && tx.Slug != "tag") {
			dynTxs = append(dynTxs, tx)
		}
	}
	bundle := ACFSchemaBundle{
		SchemaVersion: "rawgo-acf-cpt-v2",
		ExportedAt:    time.Now().UTC(),
		ContentTypes:  dynCTs,
		Taxonomies:    dynTxs,
		FieldGroups:   p.FieldGroups(tenantID),
		OptionsPages:  p.OptionsPages(tenantID),
		PublicForms:   p.PublicSubmissionForms(tenantID),
	}
	return json.MarshalIndent(bundle, "", "  ")
}

// ImportACFSchemaBundle validates and imports an ACFSchemaBundle into the Panel.
func (p *Panel) ImportACFSchemaBundle(ctx context.Context, pr *Principal, raw []byte) (int, error) {
	if err := p.checkCapability(ctx, pr, "acf.schema.import", "acf:tools", "manage_options"); err != nil {
		return 0, err
	}
	var bundle ACFSchemaBundle
	if err := json.Unmarshal(raw, &bundle); err != nil {
		return 0, fmt.Errorf("admin: invalid ACF schema bundle JSON: %w", err)
	}
	imported := 0
	for _, tx := range bundle.Taxonomies {
		if tx.Slug == "category" || tx.Slug == "tag" {
			continue
		}
		if _, err := p.SaveDynamicTaxonomy(ctx, pr, tx); err != nil {
			return imported, err
		}
		imported++
	}
	for _, ct := range bundle.ContentTypes {
		if ct.Slug == "post" || ct.Slug == "page" {
			continue
		}
		if _, err := p.SaveDynamicContentType(ctx, pr, ct); err != nil {
			return imported, err
		}
		imported++
	}
	for _, op := range bundle.OptionsPages {
		if _, err := p.SaveOptionsPage(ctx, pr, op); err != nil {
			return imported, err
		}
		imported++
	}
	for _, fg := range bundle.FieldGroups {
		if _, err := p.SaveFieldGroup(ctx, pr, fg, "Imported via Schema Bundle"); err != nil {
			return imported, err
		}
		imported++
	}
	for _, pf := range bundle.PublicForms {
		if _, err := p.SavePublicSubmissionForm(ctx, pr, pf); err != nil {
			return imported, err
		}
		imported++
	}
	return imported, nil
}

func (p *Panel) resolveACFJSONDir(explicitDir string) string {
	if strings.TrimSpace(explicitDir) != "" {
		return filepath.Clean(strings.TrimSpace(explicitDir))
	}
	if strings.TrimSpace(p.cfg.ACFJSONDir) != "" {
		return filepath.Clean(strings.TrimSpace(p.cfg.ACFJSONDir))
	}
	if strings.TrimSpace(p.cfg.DataDir) != "" {
		return filepath.Join(filepath.Clean(p.cfg.DataDir), "acf-json")
	}
	return ""
}

// InspectACFLocalJSON compares active Field Groups, Dynamic CPTs, Taxonomies, and Options Pages against on-disk JSON files.
func (p *Panel) InspectACFLocalJSON(tenantID, explicitDir string) ([]ACFLocalJSONItemStatus, error) {
	dir := p.resolveACFJSONDir(explicitDir)
	var statuses []ACFLocalJSONItemStatus
	seenFiles := make(map[string]bool)

	readDiskChecksum := func(fname string, decodeInto any) (string, bool) {
		if dir == "" {
			return "", false
		}
		raw, err := os.ReadFile(filepath.Join(dir, fname))
		if err != nil {
			return "", false
		}
		if json.Unmarshal(raw, decodeInto) != nil {
			return "", false
		}
		switch v := decodeInto.(type) {
		case *FieldGroupSpec:
			norm := normalizeFieldGroupSpec(*v)
			return norm.Checksum, true
		default:
			return computeCanonicalChecksum(decodeInto), true
		}
	}

	for _, fg := range p.FieldGroups(tenantID) {
		fname := "group_" + fg.Slug + ".json"
		seenFiles[fname] = true
		var diskFG FieldGroupSpec
		diskCS, onDisk := readDiskChecksum(fname, &diskFG)
		st := "db_only"
		if onDisk {
			if diskCS == fg.Checksum {
				st = "synced"
			} else {
				st = "modified_in_db"
			}
		}
		statuses = append(statuses, ACFLocalJSONItemStatus{
			Kind:         "field_group",
			Slug:         fg.Slug,
			Title:        fg.Title,
			Filename:     fname,
			DBChecksum:   fg.Checksum,
			DiskChecksum: diskCS,
			Status:       st,
		})
	}

	if dir != "" {
		if entries, err := os.ReadDir(dir); err == nil {
			for _, ent := range entries {
				if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".json") || seenFiles[ent.Name()] {
					continue
				}
				if strings.HasPrefix(ent.Name(), "group_") {
					var diskFG FieldGroupSpec
					if cs, ok := readDiskChecksum(ent.Name(), &diskFG); ok {
						statuses = append(statuses, ACFLocalJSONItemStatus{
							Kind:         "field_group",
							Slug:         Slugify(diskFG.Slug),
							Title:        diskFG.Title,
							Filename:     ent.Name(),
							DiskChecksum: cs,
							Status:       "disk_only",
						})
					}
				}
			}
		}
	}
	sort.Slice(statuses, func(i, j int) bool { return statuses[i].Filename < statuses[j].Filename })
	return statuses, nil
}

// SyncACFLocalJSON writes active schemas to dir ("export") or loads disk JSON files into the Panel ("import").
func (p *Panel) SyncACFLocalJSON(ctx context.Context, pr *Principal, explicitDir, direction string) (int, error) {
	if err := p.checkCapability(ctx, pr, "acf.local_json.sync", "acf:tools", "manage_options"); err != nil {
		return 0, err
	}
	dir := p.resolveACFJSONDir(explicitDir)
	if dir == "" {
		return 0, errors.New("admin: ACFJSONDir or DataDir must be configured for Local JSON sync")
	}
	tid := effectiveTenantID(pr, true)
	if strings.EqualFold(direction, "import") {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return 0, err
		}
		count := 0
		for _, ent := range entries {
			if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".json") {
				continue
			}
			raw, err := os.ReadFile(filepath.Join(dir, ent.Name()))
			if err != nil {
				return count, err
			}
			switch {
			case strings.HasPrefix(ent.Name(), "group_"):
				var fg FieldGroupSpec
				if err := json.Unmarshal(raw, &fg); err != nil {
					return count, err
				}
				if _, err := p.SaveFieldGroup(ctx, pr, fg, "Synced from Local JSON "+ent.Name()); err != nil {
					return count, err
				}
				count++
			case strings.HasPrefix(ent.Name(), "post_type_"):
				var ct ContentTypeSpec
				if err := json.Unmarshal(raw, &ct); err != nil {
					return count, err
				}
				if _, err := p.SaveDynamicContentType(ctx, pr, ct); err != nil {
					return count, err
				}
				count++
			case strings.HasPrefix(ent.Name(), "taxonomy_"):
				var tx TaxonomySpec
				if err := json.Unmarshal(raw, &tx); err != nil {
					return count, err
				}
				if _, err := p.SaveDynamicTaxonomy(ctx, pr, tx); err != nil {
					return count, err
				}
				count++
			case strings.HasPrefix(ent.Name(), "options_page_"):
				var op OptionsPageSpec
				if err := json.Unmarshal(raw, &op); err != nil {
					return count, err
				}
				if _, err := p.SaveOptionsPage(ctx, pr, op); err != nil {
					return count, err
				}
				count++
			}
		}
		return count, nil
	}

	if err := os.MkdirAll(dir, 0o700); err != nil {
		return 0, err
	}
	written := 0
	for _, fg := range p.FieldGroups(tid) {
		raw, _ := json.MarshalIndent(fg, "", "  ")
		if err := writeFileAtomic(filepath.Join(dir, "group_"+fg.Slug+".json"), raw, 0o600); err != nil {
			return written, err
		}
		written++
	}
	for _, ct := range p.ContentTypes() {
		if !ct.Dynamic {
			continue
		}
		raw, _ := json.MarshalIndent(ct, "", "  ")
		if err := writeFileAtomic(filepath.Join(dir, "post_type_"+ct.Slug+".json"), raw, 0o600); err != nil {
			return written, err
		}
		written++
	}
	for _, tx := range p.Taxonomies() {
		if !tx.Dynamic {
			continue
		}
		raw, _ := json.MarshalIndent(tx, "", "  ")
		if err := writeFileAtomic(filepath.Join(dir, "taxonomy_"+tx.Slug+".json"), raw, 0o600); err != nil {
			return written, err
		}
		written++
	}
	for _, op := range p.OptionsPages(tid) {
		if !op.Dynamic {
			continue
		}
		raw, _ := json.MarshalIndent(op, "", "  ")
		if err := writeFileAtomic(filepath.Join(dir, "options_page_"+op.Slug+".json"), raw, 0o600); err != nil {
			return written, err
		}
		written++
	}
	return written, nil
}

// GenerateACFGoStructs emits strongly-typed, zero-dependency Go struct definitions, discriminated Flexible Content
// union types, typed Pivot structs, field constants, and Record mapper helpers for FieldGroupSpecs, CPTs, and Options Pages.
func (p *Panel) GenerateACFGoStructs(packageName, tenantID, filterGroupSlug string) string {
	return p.generateEnhancedACFGoStructs(packageName, tenantID, filterGroupSlug)
}

func toExportedGoIdentifier(raw string) string {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	if len(parts) == 0 {
		return "Field"
	}
	acronyms := map[string]string{
		"id": "ID", "ids": "IDs", "url": "URL", "urls": "URLs",
		"api": "API", "seo": "SEO", "cta": "CTA", "arr": "ARR",
		"sla": "SLA", "json": "JSON", "html": "HTML", "css": "CSS", "acf": "ACF",
	}
	var b strings.Builder
	for _, pt := range parts {
		low := strings.ToLower(pt)
		if up, ok := acronyms[low]; ok {
			b.WriteString(up)
			continue
		}
		runes := []rune(low)
		runes[0] = unicode.ToUpper(runes[0])
		b.WriteString(string(runes))
	}
	res := b.String()
	if len(res) > 0 && unicode.IsDigit(rune(res[0])) {
		res = "F" + res
	}
	return res
}
