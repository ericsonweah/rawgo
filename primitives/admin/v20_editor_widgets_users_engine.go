package admin

import (
	"context"
	"crypto/rand"
	"fmt"
	"math/big"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
)

// ============================================================================
// 1. Post Editor Screen Options, Permalink & Custom Fields Engine (post.php)
// ============================================================================

// BuiltinEditorScreenMetaBoxes returns the canonical WordPress Screen Options panel toggles
// for the Classic & Block Post Editor (`slugdiv`, `postexcerpt`, `postcustom`, `commentstatusdiv`, `authordiv`, `pageparentdiv`, `revisionsdiv`).
func BuiltinEditorScreenMetaBoxes(ct ContentTypeSpec, canEditOthers, isCreate bool) []FieldOption {
	var out []FieldOption
	if ct.Slug == "post" {
		out = append(out, FieldOption{Value: "formatdiv", Label: "Format"})
	}
	out = append(out, FieldOption{Value: "slugdiv", Label: "Slug"})
	if ct.SupportsExcerpt {
		out = append(out, FieldOption{Value: "postexcerpt", Label: "Excerpt"})
	}
	out = append(out, FieldOption{Value: "postcustom", Label: "Custom Fields"})
	out = append(out, FieldOption{Value: "commentstatusdiv", Label: "Discussion"})
	if canEditOthers {
		out = append(out, FieldOption{Value: "authordiv", Label: "Author"})
	}
	if ct.Hierarchical || ct.Slug == "page" {
		out = append(out, FieldOption{Value: "pageparentdiv", Label: "Page Attributes"})
	}
	if !isCreate {
		out = append(out, FieldOption{Value: "revisionsdiv", Label: "Revisions"})
	}
	return out
}

func collectACFFieldNamesRecursive(fields []ACFFieldSpec, dst map[string]bool) {
	for _, af := range fields {
		if af.Name != "" {
			dst[af.Name] = true
		}
		if len(af.SubFields) > 0 {
			collectACFFieldNamesRecursive(af.SubFields, dst)
		}
		for _, ly := range af.Layouts {
			if len(ly.SubFields) > 0 {
				collectACFFieldNamesRecursive(ly.SubFields, dst)
			}
		}
	}
}

// AllModeledContentFieldNames returns every structured CPT, ACF FieldGroup, and MetaBox field key
// registered on Panel regardless of caller role (`ViewRoles` / `EditRoles`), preventing unprivileged
// callers from reading, forging, or deleting RBAC-restricted structured fields via ad-hoc `postcustom` keys.
func (p *Panel) AllModeledContentFieldNames(tenantID string, ct ContentTypeSpec) map[string]bool {
	out := make(map[string]bool, len(ct.Fields)+8)
	for _, f := range ct.Fields {
		if f.Name != "" {
			out[f.Name] = true
		}
	}
	if p == nil {
		return out
	}
	for _, fg := range p.FieldGroups(tenantID) {
		collectACFFieldNamesRecursive(fg.Fields, out)
	}
	p.mu.RLock()
	for _, mb := range p.metaBoxes {
		collectACFFieldNamesRecursive(mb.Fields, out)
	}
	p.mu.RUnlock()
	return out
}

// ExtractAdHocCustomFields returns sorted (key, value) string pairs from item.Fields
// excluding internal keys (`_*`, `layout_template`) and structured CPT/ACF fields so
// WordPress's `postcustom` Custom Fields meta box cleanly manages arbitrary custom metadata.
func ExtractAdHocCustomFields(ct ContentTypeSpec, groups []FieldGroupSpec, extraReserved map[string]bool, fields Record) [][2]string {
	if len(fields) == 0 {
		return nil
	}
	reserved := map[string]bool{
		"layout_template": true,
		"post_format":     true,
		"ping_status":     true,
	}
	for k, v := range extraReserved {
		if v {
			reserved[k] = true
		}
	}
	for _, f := range ct.Fields {
		if f.Name != "" {
			reserved[f.Name] = true
		}
	}
	for _, fg := range groups {
		collectACFFieldNamesRecursive(fg.Fields, reserved)
	}
	keys := make([]string, 0, len(fields))
	for k := range fields {
		if k == "" || strings.HasPrefix(k, "_") || reserved[k] {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([][2]string, 0, len(keys))
	for _, k := range keys {
		val := fields[k]
		if val == nil {
			continue
		}
		out = append(out, [2]string{k, fmt.Sprint(val)})
	}
	return out
}

// ResolveContentPublicPermalinkSample returns the canonical base prefix and editable slug segment
// for displaying `#edit-slug-box` right under the editor title (`https://example.org/posts/<slug>/`).
func (p *Panel) ResolveContentPublicPermalinkSample(tenantID string, ct ContentTypeSpec, item ContentItem) (basePrefix string, slugSample string) {
	siteBase := strings.TrimRight(strings.TrimSpace(p.cfg.SiteURL), "/")
	if gen := p.GetGeneralSettings(tenantID); gen.HomeURL != "" {
		siteBase = strings.TrimRight(gen.HomeURL, "/")
	}
	seg := "posts"
	if ct.Slug == "page" {
		seg = "pages"
	} else if ct.RewriteSlug != "" {
		seg = strings.Trim(ct.RewriteSlug, "/")
	} else if ct.Slug != "post" {
		seg = ct.Slug
	}
	slugSample = Slugify(item.Slug)
	if slugSample == "" && strings.TrimSpace(item.Title) != "" {
		slugSample = Slugify(item.Title)
	}
	if slugSample == "" {
		slugSample = "sample-" + ct.Slug
	}
	return siteBase + "/" + seg + "/", slugSample
}

// ============================================================================
// 2. Appearance -> Widgets Top/Bottom Chooser & Inactive Preservation (widgets.php)
// ============================================================================

// AddWidgetInstanceWithPosition adds a widget to `areaID` at either `"bottom"` (default) or `"top"`.
func (p *Panel) AddWidgetInstanceWithPosition(
	ctx context.Context,
	pr *Principal,
	areaID, kind, title, content string,
	count int,
	menuSlug, position string,
) (WidgetInstance, error) {
	inst, err := p.AddWidgetInstance(ctx, pr, areaID, kind, title, content, count, menuSlug)
	if err != nil {
		return WidgetInstance{}, err
	}
	if strings.EqualFold(strings.TrimSpace(position), "top") {
		tid := effectiveTenantID(pr, true)
		st := p.GetWidgetsState(tid)
		for i := range st.Widgets {
			if st.Widgets[i].AreaID == inst.AreaID {
				if st.Widgets[i].ID == inst.ID {
					st.Widgets[i].Order = 1
					inst = st.Widgets[i]
				} else {
					st.Widgets[i].Order += 1
				}
			}
		}
		st.UpdatedAt = time.Now().UTC()
		if err := p.saveWidgetsState(tid, st); err != nil {
			return WidgetInstance{}, err
		}
	}
	return inst, nil
}

// ============================================================================
// 3. Users -> Add New User Password Generator, Strength Meter & Author Archives
// ============================================================================

// PasswordStrengthResult summarizes the entropy tier of a candidate user password.
type PasswordStrengthResult struct {
	Score int    `json:"score"` // 0..4
	Slug  string `json:"slug"`  // very-weak | weak | medium | strong
	Label string `json:"label"` // Very weak | Weak | Medium | Strong
}

// GenerateStrongAdminPassword generates a 20-character high-entropy password using Go's crypto/rand.
func GenerateStrongAdminPassword(length int) (string, error) {
	if length < 16 {
		length = 20
	}
	if length > 64 {
		length = 64
	}
	const (
		lowers  = "abcdefghijkmnopqrstuvwxyz"
		uppers  = "ABCDEFGHJKLMNPQRSTUVWXYZ"
		digits  = "23456789"
		symbols = "!@#$%^&*()-_=+"
		all     = lowers + uppers + digits + symbols
	)
	pick := func(alphabet string) (byte, error) {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if err != nil {
			return 0, err
		}
		return alphabet[n.Int64()], nil
	}
	buf := make([]byte, length)
	// Guarantee at least one character from each class
	classes := []string{lowers, uppers, digits, symbols}
	for i, cls := range classes {
		ch, err := pick(cls)
		if err != nil {
			return "", err
		}
		buf[i] = ch
	}
	for i := len(classes); i < length; i++ {
		ch, err := pick(all)
		if err != nil {
			return "", err
		}
		buf[i] = ch
	}
	// Fisher-Yates shuffle with crypto/rand
	for i := length - 1; i > 0; i-- {
		jBig, err := rand.Int(rand.Reader, big.NewInt(int64(i+1)))
		if err != nil {
			return "", err
		}
		j := int(jBig.Int64())
		buf[i], buf[j] = buf[j], buf[i]
	}
	return string(buf), nil
}

// EvaluatePasswordStrength evaluates candidate password strength (penalizing username/email substrings and low character diversity).
func EvaluatePasswordStrength(pw, username, email string) PasswordStrengthResult {
	length := len([]rune(pw))
	if length == 0 {
		return PasswordStrengthResult{Score: 0, Slug: "very-weak", Label: "Very weak"}
	}
	var hasLower, hasUpper, hasDigit, hasSymbol bool
	uniqueRunes := make(map[rune]struct{}, length)
	for _, r := range pw {
		uniqueRunes[r] = struct{}{}
		switch {
		case unicode.IsLower(r):
			hasLower = true
		case unicode.IsUpper(r):
			hasUpper = true
		case unicode.IsDigit(r):
			hasDigit = true
		default:
			hasSymbol = true
		}
	}
	classes := 0
	if hasLower {
		classes++
	}
	if hasUpper {
		classes++
	}
	if hasDigit {
		classes++
	}
	if hasSymbol {
		classes++
	}

	lowPW := strings.ToLower(pw)
	penalized := false
	if u := strings.ToLower(strings.TrimSpace(username)); len(u) >= 3 && strings.Contains(lowPW, u) {
		penalized = true
	}
	if em := strings.ToLower(strings.TrimSpace(email)); em != "" {
		localPart := strings.SplitN(em, "@", 2)[0]
		if len(localPart) >= 3 && strings.Contains(lowPW, localPart) {
			penalized = true
		}
	}

	switch {
	case length < 8 || len(uniqueRunes) < 4:
		return PasswordStrengthResult{Score: 1, Slug: "very-weak", Label: "Very weak"}
	case penalized || length < 10 || classes < 2:
		return PasswordStrengthResult{Score: 2, Slug: "weak", Label: "Weak"}
	case length < 14 || classes < 3:
		return PasswordStrengthResult{Score: 3, Slug: "medium", Label: "Medium"}
	default:
		return PasswordStrengthResult{Score: 4, Slug: "strong", Label: "Strong"}
	}
}

// DisplayNameChoicesForUser builds the Native WordPress "Display name publicly as" options list
// from username, nickname, first_name, and last_name.
func DisplayNameChoicesForUser(u UserAccount) []string {
	var candidates []string
	add := func(s string) {
		clean := strings.TrimSpace(s)
		if clean != "" && !slices.Contains(candidates, clean) {
			candidates = append(candidates, clean)
		}
	}
	add(u.DisplayName)
	add(u.Nickname)
	add(u.Username)
	add(u.FirstName)
	add(u.LastName)
	if u.FirstName != "" && u.LastName != "" {
		add(u.FirstName + " " + u.LastName)
		add(u.LastName + " " + u.FirstName)
	}
	if len(candidates) == 0 {
		candidates = append(candidates, "User")
	}
	return candidates
}

// ResolveAuthorArchiveUser resolves a public `/author/{nicename}` slug or user ID to its UserAccount (scrubbed PublicView).
func (p *Panel) ResolveAuthorArchiveUser(tenantID, authorKey string) (UserAccount, bool) {
	if p == nil || p.cms == nil {
		return UserAccount{}, false
	}
	wantRaw := strings.TrimSpace(authorKey)
	wantSlug := Slugify(wantRaw)
	if wantRaw == "" {
		return UserAccount{}, false
	}

	p.cms.mu.RLock()
	defer p.cms.mu.RUnlock()
	for _, u := range p.cms.Users {
		if tenantID != "" && u.TenantID != "" && u.TenantID != tenantID {
			continue
		}
		if u.Status == "suspended" || u.Status == "disabled" {
			continue
		}
		if u.ID == wantRaw ||
			strings.EqualFold(u.Username, wantRaw) ||
			(wantSlug != "" && (Slugify(u.Username) == wantSlug || Slugify(u.Nickname) == wantSlug || Slugify(u.DisplayName) == wantSlug || Slugify(u.ID) == wantSlug)) {
			return u.PublicView(), true
		}
	}
	return UserAccount{}, false
}
