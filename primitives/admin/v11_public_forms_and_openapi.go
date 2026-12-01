package admin

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// PublicSubmissionFormSpec defines an ACF `acf_form`-surpassing front-end content submission or self-service edit form.
type PublicSubmissionFormSpec struct {
	Slug              string        `json:"slug"`
	Title             string        `json:"title"`
	Description       string        `json:"description,omitempty"`
	PostType          string        `json:"post_type"`                    // Target CPT slug (e.g. "listing", "event", "post")
	FieldGroupSlugs   []string      `json:"field_group_slugs,omitempty"`  // Attached FieldGroupSpecs rendered & validated on submit
	DefaultStatus     ContentStatus `json:"default_status,omitempty"`     // draft | in_review (default) | published
	RequireAuth       bool          `json:"require_auth,omitempty"`       // Require authenticated Principal
	AllowedRoles      []string      `json:"allowed_roles,omitempty"`      // Optional role allowlist when RequireAuth=true
	AllowEditOwn      bool          `json:"allow_edit_own,omitempty"`     // Allow authenticated authors to edit their own entries
	IncludeTitle      bool          `json:"include_title"`                // Render entry Title input
	TitleLabel        string        `json:"title_label,omitempty"`        // Custom label for Title input
	IncludeExcerpt    bool          `json:"include_excerpt,omitempty"`    // Render Excerpt textarea
	IncludeBody       bool          `json:"include_body,omitempty"`       // Render plain/markdown body textarea -> safe paragraph blocks
	IncludeTaxonomies []string      `json:"include_taxonomies,omitempty"` // Attached taxonomy pickers
	SubmitLabel       string        `json:"submit_label,omitempty"`
	SuccessMessage    string        `json:"success_message,omitempty"`
	RedirectURL       string        `json:"redirect_url,omitempty"`
	HoneypotField     string        `json:"honeypot_field,omitempty"`
	RateLimitPerMin   int           `json:"rate_limit_per_min,omitempty"`
	Active            bool          `json:"active"`
	TenantID          string        `json:"tenant_id,omitempty"`
	UpdatedAt         time.Time     `json:"updated_at"`
}

func normalizePublicSubmissionFormSpec(pf PublicSubmissionFormSpec) PublicSubmissionFormSpec {
	pf.Slug = Slugify(pf.Slug)
	if pf.Slug == "" && pf.Title != "" {
		pf.Slug = Slugify(pf.Title)
	}
	if strings.TrimSpace(pf.Title) == "" {
		pf.Title = pf.Slug
	}
	pf.PostType = Slugify(pf.PostType)
	if pf.PostType == "" {
		pf.PostType = "post"
	}
	switch pf.DefaultStatus {
	case StatusDraft, StatusInReview, StatusPublished:
	default:
		pf.DefaultStatus = StatusInReview
	}
	if strings.TrimSpace(pf.TitleLabel) == "" {
		pf.TitleLabel = "Title"
	}
	if strings.TrimSpace(pf.SubmitLabel) == "" {
		pf.SubmitLabel = "Submit Entry"
	}
	if strings.TrimSpace(pf.SuccessMessage) == "" {
		pf.SuccessMessage = "Thank you — your submission has been received."
	}
	if strings.TrimSpace(pf.HoneypotField) == "" {
		pf.HoneypotField = "_hp_website_url"
	}
	if pf.RateLimitPerMin <= 0 {
		pf.RateLimitPerMin = 15
	}
	if pf.RedirectURL != "" && !IsSafeHrefOrSrc(pf.RedirectURL) {
		pf.RedirectURL = ""
	}
	cleanedGroups := make([]string, 0, len(pf.FieldGroupSlugs))
	for _, g := range pf.FieldGroupSlugs {
		if s := Slugify(g); s != "" && !slices.Contains(cleanedGroups, s) {
			cleanedGroups = append(cleanedGroups, s)
		}
	}
	pf.FieldGroupSlugs = cleanedGroups
	cleanedTax := make([]string, 0, len(pf.IncludeTaxonomies))
	for _, t := range pf.IncludeTaxonomies {
		if s := Slugify(t); s != "" && !slices.Contains(cleanedTax, s) {
			cleanedTax = append(cleanedTax, s)
		}
	}
	pf.IncludeTaxonomies = cleanedTax
	return pf
}

// RegisterPublicSubmissionForm registers a code-first PublicSubmissionFormSpec in memory on Panel.
func (p *Panel) RegisterPublicSubmissionForm(spec PublicSubmissionFormSpec) error {
	if !spec.Active && spec.UpdatedAt.IsZero() {
		spec.Active = true
	}
	if !spec.IncludeTitle && spec.UpdatedAt.IsZero() {
		spec.IncludeTitle = true
	}
	spec = normalizePublicSubmissionFormSpec(spec)
	if spec.Slug == "" {
		return errors.New("admin: public submission form slug is required")
	}
	if spec.UpdatedAt.IsZero() {
		spec.UpdatedAt = time.Now().UTC()
	}
	p.mu.Lock()
	if p.publicForms == nil {
		p.publicForms = make(map[string]PublicSubmissionFormSpec)
	}
	p.publicForms[spec.Slug] = spec
	p.mu.Unlock()
	return nil
}

// SavePublicSubmissionForm validates, persists, registers, and audits a PublicSubmissionFormSpec.
func (p *Panel) SavePublicSubmissionForm(ctx context.Context, pr *Principal, spec PublicSubmissionFormSpec) (PublicSubmissionFormSpec, error) {
	if err := p.checkCapability(ctx, pr, "acf.public_form.save", "acf:forms", "manage_options"); err != nil {
		return PublicSubmissionFormSpec{}, err
	}
	spec = normalizePublicSubmissionFormSpec(spec)
	if spec.Slug == "" {
		return PublicSubmissionFormSpec{}, errors.New("admin: public submission form slug is required")
	}
	p.mu.RLock()
	_, hasCPT := p.contentTypes[spec.PostType]
	p.mu.RUnlock()
	if !hasCPT {
		return PublicSubmissionFormSpec{}, fmt.Errorf("%w: target post type %q is not registered", ErrNotFound, spec.PostType)
	}
	tid := effectiveTenantID(pr, true)
	spec.TenantID = tid
	spec.UpdatedAt = time.Now().UTC()
	key := scopedSchemaKey(tid, spec.Slug)

	p.cms.mu.Lock()
	p.cms.ensureV11MapsLocked()
	prev, hadPrev := p.cms.PublicForms[key]
	p.cms.PublicForms[key] = spec
	if err := p.cms.persistLocked(); err != nil {
		if hadPrev {
			p.cms.PublicForms[key] = prev
		} else {
			delete(p.cms.PublicForms, key)
		}
		p.cms.mu.Unlock()
		return PublicSubmissionFormSpec{}, err
	}
	p.cms.mu.Unlock()

	p.mu.Lock()
	if p.publicForms == nil {
		p.publicForms = make(map[string]PublicSubmissionFormSpec)
	}
	p.publicForms[spec.Slug] = spec
	p.mu.Unlock()

	_ = p.recordAudit(ctx, pr, "acf.public_form.saved", "acf:forms", spec.Slug,
		fmt.Sprintf("Saved front-end submission form %q (-> %s)", spec.Title, spec.PostType), nil)
	return spec, nil
}

// DeletePublicSubmissionForm deletes a persisted/registered PublicSubmissionFormSpec.
func (p *Panel) DeletePublicSubmissionForm(ctx context.Context, pr *Principal, slug string) error {
	if err := p.checkCapability(ctx, pr, "acf.public_form.delete", "acf:forms", "manage_options"); err != nil {
		return err
	}
	clean := Slugify(slug)
	tid := effectiveTenantID(pr, true)
	key := scopedSchemaKey(tid, clean)

	p.cms.mu.Lock()
	p.cms.ensureV11MapsLocked()
	prev, hadDB := p.cms.PublicForms[key]
	if !hadDB {
		if gPrev, okG := p.cms.PublicForms[clean]; okG {
			key = clean
			prev = gPrev
			hadDB = true
		}
	}
	if hadDB {
		delete(p.cms.PublicForms, key)
		if err := p.cms.persistLocked(); err != nil {
			p.cms.PublicForms[key] = prev
			p.cms.mu.Unlock()
			return err
		}
	}
	p.cms.mu.Unlock()

	p.mu.Lock()
	_, hadMem := p.publicForms[clean]
	delete(p.publicForms, clean)
	p.mu.Unlock()
	if !hadDB && !hadMem {
		return ErrNotFound
	}
	return p.recordAudit(ctx, pr, "acf.public_form.deleted", "acf:forms", clean, fmt.Sprintf("Deleted front-end form %q", clean), nil)
}

// PublicSubmissionForms returns all registered/persisted PublicSubmissionFormSpecs sorted by Slug.
func (p *Panel) PublicSubmissionForms(tenantID string) []PublicSubmissionFormSpec {
	tid := strings.TrimSpace(tenantID)
	merged := make(map[string]PublicSubmissionFormSpec)
	p.mu.RLock()
	for k, pf := range p.publicForms {
		if tid == "" || pf.TenantID == "" || pf.TenantID == tid {
			merged[k] = pf
		}
	}
	p.mu.RUnlock()
	if p.cms != nil {
		p.cms.mu.RLock()
		for _, pf := range p.cms.PublicForms {
			if tid == "" || pf.TenantID == "" || pf.TenantID == tid {
				merged[pf.Slug] = normalizePublicSubmissionFormSpec(pf)
			}
		}
		p.cms.mu.RUnlock()
	}
	out := make([]PublicSubmissionFormSpec, 0, len(merged))
	for _, pf := range merged {
		out = append(out, pf)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Slug < out[j].Slug })
	return out
}

// GetPublicSubmissionForm looks up a PublicSubmissionFormSpec by slug.
func (p *Panel) GetPublicSubmissionForm(tenantID, slug string) (PublicSubmissionFormSpec, bool) {
	clean := Slugify(slug)
	for _, pf := range p.PublicSubmissionForms(tenantID) {
		if pf.Slug == clean {
			return pf, true
		}
	}
	return PublicSubmissionFormSpec{}, false
}

type publicFormTokenClaims struct {
	FormSlug  string `json:"f"`
	ContentID string `json:"cid,omitempty"`
	ActorID   string `json:"aid,omitempty"`
	ExpUnix   int64  `json:"exp"`
}

// IssuePublicFormToken mints a signed, time-bounded stateless CSRF/anti-replay token for front-end HTML forms.
func (p *Panel) IssuePublicFormToken(pr *Principal, formSlug, editContentID string) string {
	aid := ""
	if pr != nil {
		aid = pr.ID
	}
	claims := publicFormTokenClaims{
		FormSlug:  Slugify(formSlug),
		ContentID: strings.TrimSpace(editContentID),
		ActorID:   aid,
		ExpUnix:   time.Now().UTC().Add(4 * time.Hour).Unix(),
	}
	raw, _ := json.Marshal(claims)
	b64 := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, p.csrf.secret)
	mac.Write([]byte("rawgo-pubform-v11|" + b64))
	return b64 + "." + hex.EncodeToString(mac.Sum(nil))
}

// VerifyPublicFormToken verifies a signed front-end form token against formSlug and current principal.
func (p *Panel) VerifyPublicFormToken(pr *Principal, token, formSlug string) (string, bool) {
	b64, sigHex, ok := strings.Cut(strings.TrimSpace(token), ".")
	if !ok || b64 == "" || sigHex == "" {
		return "", false
	}
	gotSig, err := hex.DecodeString(sigHex)
	if err != nil {
		return "", false
	}
	mac := hmac.New(sha256.New, p.csrf.secret)
	mac.Write([]byte("rawgo-pubform-v11|" + b64))
	if !hmac.Equal(gotSig, mac.Sum(nil)) {
		return "", false
	}
	raw, err := base64.RawURLEncoding.DecodeString(b64)
	if err != nil {
		return "", false
	}
	var claims publicFormTokenClaims
	if err := json.Unmarshal(raw, &claims); err != nil {
		return "", false
	}
	if claims.FormSlug != Slugify(formSlug) || claims.ExpUnix < time.Now().UTC().Unix() {
		return "", false
	}
	aid := ""
	if pr != nil {
		aid = pr.ID
	}
	if claims.ActorID != "" && claims.ActorID != aid {
		return "", false
	}
	return claims.ContentID, true
}

func (p *Panel) resolveFormFieldGroups(tid string, pf PublicSubmissionFormSpec, pr *Principal) []FieldGroupSpec {
	if len(pf.FieldGroupSlugs) > 0 {
		var out []FieldGroupSpec
		for _, gs := range pf.FieldGroupSlugs {
			if fg, ok := p.GetFieldGroup(tid, gs); ok && fg.Active {
				out = append(out, fg)
			}
		}
		return out
	}
	return p.MatchFieldGroups(FieldGroupMatchContext{
		TenantID:  tid,
		PostType:  pf.PostType,
		Principal: pr,
	})
}

// SubmitPublicContentForm validates anti-abuse guards, auth/ownership rules, and attached Field Groups,
// creating or updating a ContentItem in the form's configured moderation status.
func (p *Panel) SubmitPublicContentForm(
	ctx context.Context,
	pr *Principal,
	tenantID, formSlug, clientKey, editContentID string,
	payload map[string]any,
) (ContentItem, error) {
	pf, ok := p.GetPublicSubmissionForm(tenantID, formSlug)
	if !ok || !pf.Active {
		return ContentItem{}, ErrNotFound
	}
	effTenant := pf.TenantID
	if effTenant == "" {
		effTenant = strings.TrimSpace(tenantID)
	}
	if pf.RequireAuth {
		if pr == nil || strings.TrimSpace(pr.ID) == "" {
			return ContentItem{}, ErrUnauthenticated
		}
		if len(pf.AllowedRoles) > 0 && !p.principalMatchesAnyRole(pr, pf.AllowedRoles) {
			return ContentItem{}, fmt.Errorf("%w: principal role not permitted to submit form %q", ErrForbidden, pf.Slug)
		}
	}

	ck := strings.TrimSpace(clientKey)
	if ck == "" && pr != nil {
		ck = pr.ID
	}
	if ck == "" {
		ck = "anon"
	}
	if !p.formLimiter.allow("pubform:"+effTenant+":"+pf.Slug+":"+ck, pf.RateLimitPerMin, time.Now().UTC()) {
		return ContentItem{}, ErrOverloaded
	}

	// Honeypot check: silently reject spam bots with ValidationError
	hp := pf.HoneypotField
	if hp == "" {
		hp = "_hp_website_url"
	}
	if payload != nil && strings.TrimSpace(fmt.Sprint(payload[hp])) != "" && payload[hp] != nil {
		ve := &ValidationError{}
		ve.Add(hp, "Spam trap triggered")
		return ContentItem{}, ve
	}

	editID := strings.TrimSpace(editContentID)
	var existingItem *ContentItem
	if editID != "" {
		if !pf.AllowEditOwn || pr == nil || strings.TrimSpace(pr.ID) == "" {
			return ContentItem{}, fmt.Errorf("%w: editing existing entries is not enabled on this form", ErrForbidden)
		}
		got, _, err := p.GetContent(effTenant, pf.PostType, editID)
		if err != nil {
			return ContentItem{}, err
		}
		if !pr.IsSuperAdmin && got.AuthorID != pr.ID {
			return ContentItem{}, fmt.Errorf("%w: you may only edit your own submitted entries", ErrForbidden)
		}
		existingItem = &got
	}

	verr := &ValidationError{}
	title := strings.TrimSpace(strOrEmpty(payload["title"]))
	if title == "" && existingItem != nil {
		title = existingItem.Title
	}
	if pf.IncludeTitle && title == "" {
		verr.Add("title", pf.TitleLabel+" is required")
	}
	if title == "" {
		title = fmt.Sprintf("%s Submission %s", pf.Title, time.Now().UTC().Format("2006-01-02 15:04"))
	}

	excerpt := strings.TrimSpace(strOrEmpty(payload["excerpt"]))
	var blocks []ContentBlock
	if existingItem != nil {
		blocks = slices.Clone(existingItem.Blocks)
	}
	if pf.IncludeBody {
		rawBody := strings.TrimSpace(strOrEmpty(payload["body"]))
		if rawBody != "" {
			blocks = nil
			for idx, para := range strings.Split(strings.ReplaceAll(rawBody, "\r\n", "\n"), "\n\n") {
				if pTxt := strings.TrimSpace(para); pTxt != "" {
					blocks = append(blocks, ContentBlock{
						ID:   fmt.Sprintf("pf_blk_%d", idx+1),
						Type: "paragraph",
						Text: pTxt,
					})
				}
			}
		}
	}

	rawFields := make(map[string]any)
	if subMap, okM := payload["fields"].(map[string]any); okM {
		for k, v := range subMap {
			rawFields[k] = v
		}
	} else {
		for k, v := range payload {
			if k == "title" || k == "excerpt" || k == "body" || k == "term_ids" || k == "_form_token" || k == hp {
				continue
			}
			rawFields[strings.TrimPrefix(k, "acf_")] = v
		}
	}

	var existingFields Record
	if existingItem != nil {
		existingFields = existingItem.Fields
	}
	groups := p.resolveFormFieldGroups(effTenant, pf, pr)
	coercedFields := make(Record)
	if len(groups) > 0 {
		// Validate as the submitting Principal (or an anonymous contributor principal for public forms)
		valPr := pr
		if valPr == nil {
			valPr = &Principal{ID: "public_submitter", Roles: []string{"contributor"}, TenantID: effTenant}
		}
		acfNorm, acfVerr := p.ValidateAndNormalizeFieldGroups(ctx, valPr, effTenant, groups, rawFields, existingFields)
		if acfVerr != nil {
			for k, msgs := range acfVerr.Errors {
				for _, m := range msgs {
					verr.Add(k, m)
				}
			}
		} else {
			coercedFields = acfNorm
			p.validateUniqueContentFields(effTenant, pf.PostType, editID, groups, coercedFields, verr)
		}
	}

	termIDs := stringSliceFromAny(payload["term_ids"])
	p.mu.RLock()
	ctSpec := p.contentTypes[pf.PostType]
	p.mu.RUnlock()
	normTerms := p.normalizeContentTermIDs(effTenant, ctSpec.Slug, termIDs, verr)

	if verr.HasAny() {
		return ContentItem{}, verr
	}

	// Persist via controlled system-delegated SaveContent while preserving the real submitter AuthorID!
	authorID := "public_submitter"
	authorName := "Public Submitter"
	if pr != nil && pr.ID != "" {
		authorID = pr.ID
		if pr.Name != "" {
			authorName = pr.Name
		}
	}
	targetStatus := pf.DefaultStatus
	if existingItem != nil {
		targetStatus = existingItem.Status
	}
	sysPr := &Principal{
		ID:           authorID,
		Name:         authorName,
		TenantID:     effTenant,
		IsSuperAdmin: true,
	}
	saved, err := p.SaveContent(ctx, sysPr, pf.PostType, editID, ContentInput{
		Title:          title,
		Excerpt:        excerpt,
		Status:         targetStatus,
		AuthorID:       authorID,
		Blocks:         blocks,
		Fields:         map[string]any(coercedFields),
		TermIDs:        normTerms,
		ChangeNote:     fmt.Sprintf("Submitted via Front-End Form %q", pf.Slug),
		ForceOverwrite: existingItem != nil,
	})
	if err != nil {
		return ContentItem{}, err
	}

	_, _ = p.DispatchWebhooks(ctx, effTenant, "public_form.submitted", map[string]any{
		"form_slug":  pf.Slug,
		"post_type":  pf.PostType,
		"content_id": saved.ID,
		"status":     saved.Status,
	})
	return saved, nil
}

// RenderPublicSubmissionFormHTML renders an embeddable, WCAG 2.2 AA & strict-CSP compliant HTML5 form
// for a PublicSubmissionFormSpec (zero inline styles, zero inline event handlers).
func (p *Panel) RenderPublicSubmissionFormHTML(
	pr *Principal,
	tenantID, slug, actionURL, editContentID string,
	submitted map[string]any,
	verr *ValidationError,
	successNotice string,
) (string, error) {
	pf, ok := p.GetPublicSubmissionForm(tenantID, slug)
	if !ok || !pf.Active {
		return "", ErrNotFound
	}
	effTenant := firstNonEmpty(pf.TenantID, tenantID)
	if actionURL == "" {
		actionURL = p.prefix + "/public-content-forms/" + url.PathEscape(pf.Slug)
	}
	token := p.IssuePublicFormToken(pr, pf.Slug, editContentID)
	groups := p.resolveFormFieldGroups(effTenant, pf, pr)

	var existing *ContentItem
	if editContentID != "" {
		if it, _, err := p.GetContent(effTenant, pf.PostType, editContentID); err == nil {
			existing = &it
		}
	}

	fieldVals := make(Record)
	if existing != nil {
		for k, v := range existing.Fields {
			fieldVals[k] = v
		}
	}
	for k, v := range submitted {
		fieldVals[strings.TrimPrefix(k, "acf_")] = v
	}

	var b strings.Builder
	fmt.Fprintf(&b, `<section class="rg-card rg-pub-content-form" data-rg-pubform=%q aria-labelledby="rg-pf-title-%s">`,
		html.EscapeString(pf.Slug), html.EscapeString(pf.Slug))
	fmt.Fprintf(&b, `<h2 id="rg-pf-title-%s" class="rg-card-title">%s</h2>`,
		html.EscapeString(pf.Slug), html.EscapeString(pf.Title))
	if pf.Description != "" {
		fmt.Fprintf(&b, `<p class="description">%s</p>`, html.EscapeString(pf.Description))
	}

	// Accessible polite live status region for validation or submission feedback
	b.WriteString(`<div class="rg-form-live-region" role="status" aria-live="polite">`)
	if successNotice != "" {
		fmt.Fprintf(&b, `<div class="notice notice-success"><p>%s</p></div>`, html.EscapeString(successNotice))
	} else if verr != nil && verr.HasAny() {
		b.WriteString(`<div class="notice notice-error"><p>Please correct the highlighted fields below before submitting.</p></div>`)
	}
	b.WriteString(`</div>`)

	fmt.Fprintf(&b, `<form method="post" action=%q class="rg-pubform-el" novalidate>`, html.EscapeString(actionURL))
	fmt.Fprintf(&b, `<input type="hidden" name="_form_token" value=%q>`, html.EscapeString(token))
	if editContentID != "" {
		fmt.Fprintf(&b, `<input type="hidden" name="_edit_id" value=%q>`, html.EscapeString(editContentID))
	}
	fmt.Fprintf(&b, `<div class="screen-reader-text" aria-hidden="true"><label for="hp-%s">Leave blank</label><input id="hp-%s" type="text" name=%q tabindex="-1" autocomplete="off"></div>`,
		html.EscapeString(pf.Slug), html.EscapeString(pf.Slug), html.EscapeString(pf.HoneypotField))

	if pf.IncludeTitle {
		titleVal := strOrEmpty(submitted["title"])
		if titleVal == "" && existing != nil {
			titleVal = existing.Title
		}
		var tErrs []string
		if verr != nil {
			tErrs = verr.Errors["title"]
		}
		renderAccessibleScalarInput(&b, "pf-"+pf.Slug+"-title", "title", pf.TitleLabel, "text", titleVal, true, tErrs)
	}

	if pf.IncludeExcerpt {
		exVal := strOrEmpty(submitted["excerpt"])
		if exVal == "" && existing != nil {
			exVal = existing.Excerpt
		}
		renderAccessibleScalarInput(&b, "pf-"+pf.Slug+"-excerpt", "excerpt", "Summary / Excerpt", "textarea", exVal, false, nil)
	}

	if pf.IncludeBody {
		bodyVal := strOrEmpty(submitted["body"])
		renderAccessibleScalarInput(&b, "pf-"+pf.Slug+"-body", "body", "Content", "textarea", bodyVal, false, nil)
	}

	for _, taxSlug := range pf.IncludeTaxonomies {
		p.mu.RLock()
		tx, hasTx := p.taxonomies[taxSlug]
		p.mu.RUnlock()
		if !hasTx {
			continue
		}
		terms := p.listTerms(effTenant, taxSlug)
		if len(terms) == 0 {
			continue
		}
		fmt.Fprintf(&b, `<fieldset class="rg-field-group"><legend class="rg-label">%s</legend><div class="rg-choice-list">`, html.EscapeString(tx.Title))
		inputType := "checkbox"
		if tx.Exclusive {
			inputType = "radio"
		}
		for _, tm := range terms {
			cid := fmt.Sprintf("pf-%s-term-%s", pf.Slug, tm.ID)
			fmt.Fprintf(&b, `<label for=%q class="rg-choice-item"><input id=%q type=%q name="term_ids" value=%q> <span>%s</span></label>`,
				html.EscapeString(cid), html.EscapeString(cid), inputType, html.EscapeString(tm.ID), html.EscapeString(tm.Name))
		}
		b.WriteString(`</div></fieldset>`)
	}

	for _, fg := range groups {
		b.WriteString(`<div class="rg-acf-grid">`)
		for _, f := range fg.Fields {
			if IsLayoutOnlyFieldType(f.Type) {
				continue
			}
			var fErrs []string
			if verr != nil {
				fErrs = verr.Errors[f.Name]
			}
			cur := fieldVals[f.Name]
			if cur == nil {
				cur = f.DefaultValue
			}
			renderPublicACFFieldControl(&b, pf.Slug, f, cur, fErrs)
		}
		b.WriteString(`</div>`)
	}

	fmt.Fprintf(&b, `<div class="rg-form-actions"><button type="submit" class="button button-primary">%s</button></div>`,
		html.EscapeString(pf.SubmitLabel))
	b.WriteString(`</form></section>`)
	return b.String(), nil
}

func renderAccessibleScalarInput(b *strings.Builder, id, name, label, inputType, val string, required bool, errs []string) {
	errID := id + "-err"
	hasErr := len(errs) > 0
	fmt.Fprintf(b, `<div class="rg-form-row"><label class="rg-label" for=%q>%s`, html.EscapeString(id), html.EscapeString(label))
	if required {
		b.WriteString(` <span aria-hidden="true">*</span>`)
	}
	b.WriteString(`</label>`)
	var ariaAttrs strings.Builder
	if required {
		ariaAttrs.WriteString(` required`)
	}
	if hasErr {
		fmt.Fprintf(&ariaAttrs, ` aria-invalid="true" aria-describedby=%q`, html.EscapeString(errID))
	}
	if inputType == "textarea" {
		fmt.Fprintf(b, `<textarea id=%q name=%q class="large-text" rows="4"%s>%s</textarea>`,
			html.EscapeString(id), html.EscapeString(name), ariaAttrs.String(), html.EscapeString(val))
	} else {
		fmt.Fprintf(b, `<input id=%q type=%q name=%q class="regular-text" value=%q%s>`,
			html.EscapeString(id), html.EscapeString(inputType), html.EscapeString(name), html.EscapeString(val), ariaAttrs.String())
	}
	if hasErr {
		fmt.Fprintf(b, `<p id=%q class="rg-field-error" role="alert">%s</p>`, html.EscapeString(errID), html.EscapeString(strings.Join(errs, "; ")))
	}
	b.WriteString(`</div>`)
}

func renderPublicACFFieldControl(b *strings.Builder, formSlug string, f ACFFieldSpec, cur any, errs []string) {
	id := fmt.Sprintf("pf-%s-acf-%s", formSlug, f.Name)
	name := "acf_" + f.Name
	errID := id + "-err"
	instID := id + "-inst"
	hasErr := len(errs) > 0
	hasInst := strings.TrimSpace(f.Instructions) != ""

	widthClass := fmt.Sprintf("rg-acf-col-%d", normalizeGridWidth(f.WrapperWidth))
	fmt.Fprintf(b, `<div class="rg-acf-field %s" data-acf-field=%q>`, html.EscapeString(widthClass), html.EscapeString(f.Name))

	var descIDs []string
	if hasInst {
		descIDs = append(descIDs, instID)
	}
	if hasErr {
		descIDs = append(descIDs, errID)
	}
	var ariaAttrs strings.Builder
	if f.Required {
		ariaAttrs.WriteString(` required`)
	}
	if hasErr {
		ariaAttrs.WriteString(` aria-invalid="true"`)
	}
	if len(descIDs) > 0 {
		fmt.Fprintf(&ariaAttrs, ` aria-describedby=%q`, html.EscapeString(strings.Join(descIDs, " ")))
	}

	switch f.Type {
	case ACFTrueFalse:
		checked := ""
		if boolFromAny(cur, false) {
			checked = ` checked`
		}
		fmt.Fprintf(b, `<label class="rg-choice-item" for=%q><input id=%q type="checkbox" name=%q value="1"%s%s> <span>%s</span></label>`,
			html.EscapeString(id), html.EscapeString(id), html.EscapeString(name), checked, ariaAttrs.String(), html.EscapeString(f.Label))
	case ACFSelect:
		fmt.Fprintf(b, `<label class="rg-label" for=%q>%s</label><select id=%q name=%q class="regular-text"%s>`,
			html.EscapeString(id), html.EscapeString(f.Label), html.EscapeString(id), html.EscapeString(name), ariaAttrs.String())
		if f.AllowNull || !f.Required {
			b.WriteString(`<option value="">— Select —</option>`)
		}
		curStr := strOrEmpty(cur)
		for _, opt := range f.Choices {
			sel := ""
			if opt.Value == curStr {
				sel = ` selected`
			}
			fmt.Fprintf(b, `<option value=%q%s>%s</option>`, html.EscapeString(opt.Value), sel, html.EscapeString(opt.Label))
		}
		b.WriteString(`</select>`)
	case ACFTextarea:
		fmt.Fprintf(b, `<label class="rg-label" for=%q>%s</label><textarea id=%q name=%q class="large-text" rows="4"%s>%s</textarea>`,
			html.EscapeString(id), html.EscapeString(f.Label), html.EscapeString(id), html.EscapeString(name), ariaAttrs.String(), html.EscapeString(strOrEmpty(cur)))
	case ACFNumber, ACFRange, ACFRating:
		fmt.Fprintf(b, `<label class="rg-label" for=%q>%s</label><input id=%q type="number" name=%q class="regular-text" value=%q%s>`,
			html.EscapeString(id), html.EscapeString(f.Label), html.EscapeString(id), html.EscapeString(name), html.EscapeString(strOrEmpty(cur)), ariaAttrs.String())
	case ACFEmail:
		fmt.Fprintf(b, `<label class="rg-label" for=%q>%s</label><input id=%q type="email" name=%q class="regular-text" value=%q%s>`,
			html.EscapeString(id), html.EscapeString(f.Label), html.EscapeString(id), html.EscapeString(name), html.EscapeString(strOrEmpty(cur)), ariaAttrs.String())
	case ACFURL:
		fmt.Fprintf(b, `<label class="rg-label" for=%q>%s</label><input id=%q type="url" name=%q class="regular-text" value=%q%s>`,
			html.EscapeString(id), html.EscapeString(f.Label), html.EscapeString(id), html.EscapeString(name), html.EscapeString(strOrEmpty(cur)), ariaAttrs.String())
	case ACFDate:
		fmt.Fprintf(b, `<label class="rg-label" for=%q>%s</label><input id=%q type="date" name=%q class="regular-text" value=%q%s>`,
			html.EscapeString(id), html.EscapeString(f.Label), html.EscapeString(id), html.EscapeString(name), html.EscapeString(strOrEmpty(cur)), ariaAttrs.String())
	default:
		valStr := strOrEmpty(cur)
		if cur != nil && valStr == "" {
			if raw, err := json.Marshal(cur); err == nil {
				valStr = string(raw)
			}
		}
		fmt.Fprintf(b, `<label class="rg-label" for=%q>%s</label><input id=%q type="text" name=%q class="regular-text" value=%q%s>`,
			html.EscapeString(id), html.EscapeString(f.Label), html.EscapeString(id), html.EscapeString(name), html.EscapeString(valStr), ariaAttrs.String())
	}

	if hasInst {
		fmt.Fprintf(b, `<p id=%q class="description">%s</p>`, html.EscapeString(instID), html.EscapeString(f.Instructions))
	}
	if hasErr {
		fmt.Fprintf(b, `<p id=%q class="rg-field-error" role="alert">%s</p>`, html.EscapeString(errID), html.EscapeString(strings.Join(errs, "; ")))
	}
	b.WriteString(`</div>`)
}

func normalizeGridWidth(w int) int {
	switch {
	case w <= 25:
		return 25
	case w <= 34:
		return 33
	case w <= 50:
		return 50
	case w <= 67:
		return 66
	case w <= 75:
		return 75
	default:
		return 100
	}
}

// PublicContentFormHandler returns a mountable http.Handler serving front-end content submission forms by slug.
func (p *Panel) PublicContentFormHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		segs := splitCleanSegments(r.URL.Path)
		if len(segs) == 0 {
			http.NotFound(w, r)
			return
		}
		p.servePublicContentFormBySlug(w, r, r.URL.Query().Get("tenant_id"), segs[len(segs)-1])
	})
}

func (p *Panel) servePublicContentFormBySlug(w http.ResponseWriter, r *http.Request, explicitTenantID, slug string) {
	applyAdminSecurityHeaders(w, p.prefix, false)
	var pr *Principal
	if p.cfg.Authenticator != nil {
		pr, _ = p.cfg.Authenticator.Authenticate(r)
	}
	tid := strings.TrimSpace(explicitTenantID)
	if tid == "" && pr != nil {
		tid = pr.TenantID
	}
	pf, ok := p.GetPublicSubmissionForm(tid, slug)
	if !ok || !pf.Active {
		http.NotFound(w, r)
		return
	}
	clientIP := r.RemoteAddr
	if host, _, sErr := net.SplitHostPort(r.RemoteAddr); sErr == nil && host != "" {
		clientIP = host
	}

	if r.Method == http.MethodGet {
		if wantsJSON(r) {
			writeJSON(w, http.StatusOK, map[string]any{
				"form":         pf,
				"field_groups": p.resolveFormFieldGroups(tid, pf, pr),
				"form_token":   p.IssuePublicFormToken(pr, pf.Slug, r.URL.Query().Get("edit")),
			})
			return
		}
		sentNotice := ""
		if r.URL.Query().Get("submitted") == "1" {
			sentNotice = pf.SuccessMessage
		}
		innerHTML, err := p.RenderPublicSubmissionFormHTML(pr, tid, pf.Slug, r.URL.Path, r.URL.Query().Get("edit"), nil, nil, sentNotice)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		writeHTML(w, http.StatusOK, wrapStandalonePublicFormDocument(p.prefix, pf.Title, innerHTML))
		return
	}

	if r.Method == http.MethodPost {
		isJSON := strings.Contains(strings.ToLower(r.Header.Get("Content-Type")), "application/json") || wantsJSON(r)
		var payload map[string]any
		var editID string
		if isJSON {
			var err error
			payload, err = decodeJSONMap(w, r, p.maxReqBytes)
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return
			}
			editID = strings.TrimSpace(strOrEmpty(payload["_edit_id"]))
			// Require signed _form_token or X-CSRF-Token whenever an authenticated session is present, RequireAuth is set, or editing an item.
			if tok := strOrEmpty(payload["_form_token"]); tok != "" {
				verifiedEditID, okTok := p.VerifyPublicFormToken(pr, tok, pf.Slug)
				if !okTok {
					writeJSONError(w, http.StatusForbidden, "INVALID_FORM_TOKEN", "invalid or expired form token", nil)
					return
				}
				if editID != "" && verifiedEditID != editID {
					writeJSONError(w, http.StatusForbidden, "EDIT_TARGET_MISMATCH", "_edit_id does not match signed form token", nil)
					return
				}
				if editID == "" {
					editID = verifiedEditID
				}
			} else if pr != nil || pf.RequireAuth || editID != "" {
				// Authenticated submission/edit must carry either X-CSRF-Token or _form_token
				if !p.csrf.Verify(pr, r.Header.Get("X-CSRF-Token")) {
					writeJSONError(w, http.StatusForbidden, "CSRF_REQUIRED", "signed _form_token or X-CSRF-Token required", nil)
					return
				}
			}
		} else {
			r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
			if err := r.ParseForm(); err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_FORM", err.Error(), nil)
				return
			}
			tok := r.FormValue("_form_token")
			verifiedEditID, okTok := p.VerifyPublicFormToken(pr, tok, pf.Slug)
			if !okTok {
				writeJSONError(w, http.StatusForbidden, "INVALID_FORM_TOKEN", "invalid or expired form anti-CSRF token", nil)
				return
			}
			rawEdit := strings.TrimSpace(r.FormValue("_edit_id"))
			if rawEdit != "" && verifiedEditID != rawEdit {
				writeJSONError(w, http.StatusForbidden, "EDIT_TARGET_MISMATCH", "_edit_id does not match signed form token", nil)
				return
			}
			editID = firstNonEmpty(rawEdit, verifiedEditID)
			payload = make(map[string]any, len(r.Form))
			for k, vals := range r.Form {
				if k == "term_ids" {
					payload[k] = slices.Clone(vals)
				} else if len(vals) == 1 {
					payload[k] = vals[0]
				} else if len(vals) > 1 {
					payload[k] = slices.Clone(vals)
				}
			}
		}

		saved, err := p.SubmitPublicContentForm(r.Context(), pr, tid, pf.Slug, clientIP, editID, payload)
		if err != nil {
			if errors.Is(err, ErrOverloaded) {
				w.Header().Set("Retry-After", "60")
				writeJSONError(w, http.StatusTooManyRequests, "RATE_LIMITED", "submission rate limit exceeded", nil)
				return
			}
			var verr *ValidationError
			if errors.As(err, &verr) && !isJSON {
				innerHTML, _ := p.RenderPublicSubmissionFormHTML(pr, tid, pf.Slug, r.URL.Path, editID, payload, verr, "")
				writeHTML(w, http.StatusUnprocessableEntity, wrapStandalonePublicFormDocument(p.prefix, pf.Title, innerHTML))
				return
			}
			writeDomainError(w, err)
			return
		}
		if isJSON {
			writeJSON(w, http.StatusCreated, map[string]any{
				"submitted":  true,
				"content_id": saved.ID,
				"status":     saved.Status,
				"message":    pf.SuccessMessage,
			})
			return
		}
		dest := r.URL.Path + "?submitted=1"
		if pf.RedirectURL != "" && IsSafeHrefOrSrc(pf.RedirectURL) {
			dest = pf.RedirectURL
		}
		http.Redirect(w, r, dest, http.StatusSeeOther)
		return
	}
	w.WriteHeader(http.StatusMethodNotAllowed)
}

func wrapStandalonePublicFormDocument(prefix, title, bodyHTML string) string {
	var b strings.Builder
	b.WriteString("<!DOCTYPE html>\n<html lang=\"en\">\n<head>\n  <meta charset=\"utf-8\">\n  <meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n")
	fmt.Fprintf(&b, "  <title>%s</title>\n  <link rel=\"stylesheet\" href=\"%s/assets/admin.css\">\n</head>\n", html.EscapeString(title), html.EscapeString(prefix))
	b.WriteString("<body class=\"rg-admin-body\"><main class=\"rg-main\">")
	b.WriteString(bodyHTML)
	b.WriteString("</main></body>\n</html>\n")
	return b.String()
}

// --- OpenAPI 3.1.0 + JSON Schema 2020-12 Generator & Enhanced Headless Delivery API ---

// BuildDeliveryOpenAPISpec generates a complete OpenAPI 3.1.0 specification (with JSON Schema 2020-12 dialect)
// reflecting every ShowInREST CPT, Field Group, Taxonomy, Author Profile, Options Page, and Front-End Form.
func (p *Panel) BuildDeliveryOpenAPISpec(siteURL, tenantID string) map[string]any {
	base := normalizeSiteBaseURL(siteURL)
	siteTitle, tagline := p.resolveSiteIdentity(tenantID)

	schemas := map[string]any{
		"MoneyValue": map[string]any{
			"type":     "object",
			"required": []string{"currency", "amount_minor"},
			"properties": map[string]any{
				"currency":     map[string]any{"type": "string", "pattern": "^[A-Z]{3}$"},
				"amount_minor": map[string]any{"type": "integer"},
				"formatted":    map[string]any{"type": "string"},
			},
		},
		"ColorTokenValue": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"token":          map[string]any{"type": "string"},
				"hex":            map[string]any{"type": "string", "pattern": "^#[0-9a-fA-F]{6}$"},
				"css_var":        map[string]any{"type": "string"},
				"contrast_ratio": map[string]any{"type": "number"},
				"wcag_level":     map[string]any{"type": "string"},
			},
		},
		"GeoPointValue": map[string]any{
			"type":     "object",
			"required": []string{"lat", "lng"},
			"properties": map[string]any{
				"lat":  map[string]any{"type": "number", "minimum": -90, "maximum": 90},
				"lng":  map[string]any{"type": "number", "minimum": -180, "maximum": 180},
				"zoom": map[string]any{"type": "integer"},
			},
		},
		"DateRangeValue": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"start":    map[string]any{"type": "string"},
				"end":      map[string]any{"type": "string"},
				"timezone": map[string]any{"type": "string"},
				"all_day":  map[string]any{"type": "boolean"},
			},
		},
		"DurationValue": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"seconds": map[string]any{"type": "integer"},
				"iso8601": map[string]any{"type": "string"},
				"human":   map[string]any{"type": "string"},
			},
		},
		"Term": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id":          map[string]any{"type": "string"},
				"taxonomy":    map[string]any{"type": "string"},
				"parent_id":   map[string]any{"type": "string"},
				"name":        map[string]any{"type": "string"},
				"slug":        map[string]any{"type": "string"},
				"description": map[string]any{"type": "string"},
				"order":       map[string]any{"type": "integer"},
				"meta":        map[string]any{"type": "object"},
			},
		},
		"PublicAuthor": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id":              map[string]any{"type": "string"},
				"username":        map[string]any{"type": "string"},
				"display_name":    map[string]any{"type": "string"},
				"bio":             map[string]any{"type": "string"},
				"website":         map[string]any{"type": "string"},
				"avatar_media_id": map[string]any{"type": "string"},
				"meta":            map[string]any{"type": "object"},
			},
		},
	}

	paths := map[string]any{
		"/openapi.json": map[string]any{
			"get": map[string]any{
				"summary": "OpenAPI 3.1.0 + JSON Schema 2020-12 specification",
				"responses": map[string]any{
					"200": map[string]any{"description": "OpenAPI 3.1 document"},
				},
			},
		},
		"/query": map[string]any{
			"post": map[string]any{
				"summary": "Execute rich ContentQuery (MetaQuery + TaxQuery + RelQuery + Preload + Facets + Cursor)",
				"responses": map[string]any{
					"200": map[string]any{"description": "Paginated HydratedContentItem result"},
				},
			},
		},
		"/taxonomies": map[string]any{
			"get": map[string]any{
				"summary": "List public ShowInREST taxonomies",
				"responses": map[string]any{
					"200": map[string]any{"description": "Taxonomies list"},
				},
			},
		},
		"/users": map[string]any{
			"get": map[string]any{
				"summary": "List public author profiles with ShowInREST User Meta",
				"responses": map[string]any{
					"200": map[string]any{"description": "Public authors"},
				},
			},
		},
	}

	for _, ct := range p.ContentTypes() {
		if !boolPtrOrTrue(ct.Public) || !boolPtrOrTrue(ct.ShowInREST) {
			continue
		}
		schemaName := toExportedGoIdentifier(ct.Slug) + "Entry"
		groups := p.MatchFieldGroups(FieldGroupMatchContext{
			TenantID: tenantID,
			PostType: ct.Slug,
		})
		fieldProps := make(map[string]any)
		var reqFields []string
		for _, fg := range groups {
			for _, f := range fg.Fields {
				if IsLayoutOnlyFieldType(f.Type) || !boolPtrOrTrue(f.ShowInREST) || len(f.ViewRoles) > 0 {
					continue
				}
				fieldProps[f.Name] = acfFieldJSONSchema(f)
				if f.Required {
					reqFields = append(reqFields, f.Name)
				}
			}
		}
		fieldsSchema := map[string]any{
			"type":       "object",
			"properties": fieldProps,
		}
		if len(reqFields) > 0 {
			fieldsSchema["required"] = reqFields
		}
		schemas[schemaName] = map[string]any{
			"type":     "object",
			"required": []string{"id", "type", "title", "slug", "status"},
			"properties": map[string]any{
				"id":            map[string]any{"type": "string"},
				"type":          map[string]any{"const": ct.Slug},
				"title":         map[string]any{"type": "string"},
				"slug":          map[string]any{"type": "string"},
				"excerpt":       map[string]any{"type": "string"},
				"status":        map[string]any{"type": "string"},
				"rendered_html": map[string]any{"type": "string"},
				"term_ids":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"fields":        fieldsSchema,
			},
		}
		paths["/content/"+ct.Slug] = map[string]any{
			"get": map[string]any{
				"summary": fmt.Sprintf("List published %s entries (supports meta, tax, rel, sort, cursor, preload)", ct.Title),
				"responses": map[string]any{
					"200": map[string]any{
						"description": ct.Title + " collection",
						"content": map[string]any{
							"application/json": map[string]any{
								"schema": map[string]any{
									"type": "object",
									"properties": map[string]any{
										"items": map[string]any{
											"type":  "array",
											"items": map[string]any{"$ref": "#/components/schemas/" + schemaName},
										},
										"total": map[string]any{"type": "integer"},
									},
								},
							},
						},
					},
				},
			},
		}
		paths["/content/"+ct.Slug+"/{slug}"] = map[string]any{
			"get": map[string]any{
				"summary": fmt.Sprintf("Get single %s entry by slug or ID", ct.SingularTitle),
				"responses": map[string]any{
					"200": map[string]any{
						"description": ct.SingularTitle + " detail",
						"content": map[string]any{
							"application/json": map[string]any{
								"schema": map[string]any{"$ref": "#/components/schemas/" + schemaName},
							},
						},
					},
				},
			},
		}
	}

	for _, op := range p.OptionsPages(tenantID) {
		if !op.ShowInREST {
			continue
		}
		paths["/options/"+op.Slug] = map[string]any{
			"get": map[string]any{
				"summary": fmt.Sprintf("Read public %s options", op.PageTitle),
				"responses": map[string]any{
					"200": map[string]any{"description": op.PageTitle + " values"},
				},
			},
		}
	}

	for _, pf := range p.PublicSubmissionForms(tenantID) {
		if !pf.Active {
			continue
		}
		paths["/forms/"+pf.Slug] = map[string]any{
			"post": map[string]any{
				"summary": fmt.Sprintf("Submit %s (-> %s)", pf.Title, pf.PostType),
				"responses": map[string]any{
					"201": map[string]any{"description": "Submission accepted"},
					"422": map[string]any{"description": "Validation error"},
				},
			},
		}
	}

	schemas["BookingService"] = map[string]any{
		"type":     "object",
		"required": []string{"id", "slug", "title", "duration_mins", "currency"},
		"properties": map[string]any{
			"id":            map[string]any{"type": "string"},
			"slug":          map[string]any{"type": "string"},
			"title":         map[string]any{"type": "string"},
			"description":   map[string]any{"type": "string"},
			"duration_mins": map[string]any{"type": "integer", "minimum": 1},
			"price_minor":   map[string]any{"type": "integer"},
			"deposit_mode":  map[string]any{"type": "string"},
			"currency":      map[string]any{"type": "string", "pattern": "^[A-Z]{3}$"},
			"active":        map[string]any{"type": "boolean"},
		},
	}
	schemas["BookingAvailableSlot"] = map[string]any{
		"type":     "object",
		"required": []string{"start_utc", "end_utc", "visitor_local", "visitor_date", "remaining_spots"},
		"properties": map[string]any{
			"start_utc":       map[string]any{"type": "string", "format": "date-time"},
			"end_utc":         map[string]any{"type": "string", "format": "date-time"},
			"visitor_local":   map[string]any{"type": "string"},
			"visitor_date":    map[string]any{"type": "string", "format": "date"},
			"host_local":      map[string]any{"type": "string"},
			"provider_ids":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"room_id":         map[string]any{"type": "string"},
			"remaining_spots": map[string]any{"type": "integer"},
		},
	}
	schemas["BookingCheckoutHold"] = map[string]any{
		"type":     "object",
		"required": []string{"id", "kind", "expires_at"},
		"properties": map[string]any{
			"id":              map[string]any{"type": "string"},
			"kind":            map[string]any{"type": "string", "enum": []string{"appointment", "event_tickets", "waitlist_offer"}},
			"service_id":      map[string]any{"type": "string"},
			"event_id":        map[string]any{"type": "string"},
			"occurrence_key":  map[string]any{"type": "string"},
			"tier_quantities": map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "integer"}},
			"seat_ids":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"start_utc":       map[string]any{"type": "string", "format": "date-time"},
			"end_utc":         map[string]any{"type": "string", "format": "date-time"},
			"expires_at":      map[string]any{"type": "string", "format": "date-time"},
		},
	}
	schemas["BookingAppointment"] = map[string]any{
		"type":     "object",
		"required": []string{"id", "reference", "service_id", "start_utc", "end_utc", "status"},
		"properties": map[string]any{
			"id":               map[string]any{"type": "string"},
			"reference":        map[string]any{"type": "string"},
			"service_id":       map[string]any{"type": "string"},
			"service_title":    map[string]any{"type": "string"},
			"customer_name":    map[string]any{"type": "string"},
			"customer_email":   map[string]any{"type": "string", "format": "email"},
			"start_utc":        map[string]any{"type": "string", "format": "date-time"},
			"end_utc":          map[string]any{"type": "string", "format": "date-time"},
			"total_minor":      map[string]any{"type": "integer"},
			"paid_minor":       map[string]any{"type": "integer"},
			"currency":         map[string]any{"type": "string"},
			"virtual_join_url": map[string]any{"type": "string"},
			"portal_token":     map[string]any{"type": "string"},
			"status":           map[string]any{"type": "string"},
		},
	}
	schemas["BookingTicketTier"] = map[string]any{
		"type":     "object",
		"required": []string{"id", "name", "price_minor", "currency", "capacity"},
		"properties": map[string]any{
			"id":               map[string]any{"type": "string"},
			"name":             map[string]any{"type": "string"},
			"kind":             map[string]any{"type": "string"},
			"price_minor":      map[string]any{"type": "integer"},
			"currency":         map[string]any{"type": "string"},
			"capacity":         map[string]any{"type": "integer"},
			"sold_count":       map[string]any{"type": "integer"},
			"reserved_seating": map[string]any{"type": "boolean"},
		},
	}
	schemas["BookingEventSeries"] = map[string]any{
		"type":     "object",
		"required": []string{"id", "slug", "title", "format", "status"},
		"properties": map[string]any{
			"id":                 map[string]any{"type": "string"},
			"slug":               map[string]any{"type": "string"},
			"title":              map[string]any{"type": "string"},
			"summary":            map[string]any{"type": "string"},
			"format":             map[string]any{"type": "string", "enum": []string{"in_person", "virtual", "hybrid"}},
			"fire_code_capacity": map[string]any{"type": "integer"},
			"allow_rsvp":         map[string]any{"type": "boolean"},
			"allow_waitlist":     map[string]any{"type": "boolean"},
			"ticket_tiers":       map[string]any{"type": "array", "items": map[string]any{"$ref": "#/components/schemas/BookingTicketTier"}},
			"status":             map[string]any{"type": "string"},
		},
	}
	schemas["BookingTicketOrder"] = map[string]any{
		"type":     "object",
		"required": []string{"id", "reference", "event_id", "total_minor", "status"},
		"properties": map[string]any{
			"id":           map[string]any{"type": "string"},
			"reference":    map[string]any{"type": "string"},
			"event_id":     map[string]any{"type": "string"},
			"event_title":  map[string]any{"type": "string"},
			"buyer_name":   map[string]any{"type": "string"},
			"buyer_email":  map[string]any{"type": "string", "format": "email"},
			"total_minor":  map[string]any{"type": "integer"},
			"paid_minor":   map[string]any{"type": "integer"},
			"currency":     map[string]any{"type": "string"},
			"ticket_ids":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"portal_token": map[string]any{"type": "string"},
			"status":       map[string]any{"type": "string"},
		},
	}
	schemas["BookingRSVPEntry"] = map[string]any{
		"type":     "object",
		"required": []string{"id", "event_id", "attendee_name", "attendee_email", "response"},
		"properties": map[string]any{
			"id":             map[string]any{"type": "string"},
			"event_id":       map[string]any{"type": "string"},
			"occurrence_key": map[string]any{"type": "string"},
			"attendee_name":  map[string]any{"type": "string"},
			"attendee_email": map[string]any{"type": "string", "format": "email"},
			"response":       map[string]any{"type": "string", "enum": []string{"going", "maybe", "declined"}},
			"guest_count":    map[string]any{"type": "integer"},
			"portal_token":   map[string]any{"type": "string"},
		},
	}

	paths["/booking/services"] = map[string]any{
		"get": map[string]any{
			"summary": "List active bookable appointment services",
			"responses": map[string]any{
				"200": map[string]any{
					"description": "Bookable service catalog",
					"content": map[string]any{
						"application/json": map[string]any{
							"schema": map[string]any{
								"type":       "object",
								"properties": map[string]any{"services": map[string]any{"type": "array", "items": map[string]any{"$ref": "#/components/schemas/BookingService"}}},
							},
						},
					},
				},
			},
		},
	}
	paths["/booking/slots"] = map[string]any{
		"get": map[string]any{
			"summary": "Query multi-provider & multi-resource available booking slots",
			"parameters": []map[string]any{
				{"name": "service_id", "in": "query", "required": true, "schema": map[string]any{"type": "string"}},
				{"name": "tz", "in": "query", "schema": map[string]any{"type": "string"}},
				{"name": "mode", "in": "query", "schema": map[string]any{"type": "string"}},
				{"name": "start", "in": "query", "schema": map[string]any{"type": "string", "format": "date-time"}},
				{"name": "end", "in": "query", "schema": map[string]any{"type": "string", "format": "date-time"}},
			},
			"responses": map[string]any{
				"200": map[string]any{
					"description": "Available slots in visitor & host IANA timezones",
					"content": map[string]any{
						"application/json": map[string]any{
							"schema": map[string]any{
								"type":       "object",
								"properties": map[string]any{"slots": map[string]any{"type": "array", "items": map[string]any{"$ref": "#/components/schemas/BookingAvailableSlot"}}},
							},
						},
					},
				},
			},
		},
	}
	paths["/booking/holds"] = map[string]any{
		"post": map[string]any{
			"summary": "Create atomic bounded-TTL slot or ticket checkout hold with Idempotency-Key",
			"parameters": []map[string]any{
				{"name": "Idempotency-Key", "in": "header", "schema": map[string]any{"type": "string"}},
			},
			"requestBody": map[string]any{
				"required": true,
				"content": map[string]any{
					"application/json": map[string]any{
						"schema": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"kind":            map[string]any{"type": "string", "enum": []string{"appointment", "event_tickets"}},
								"service_id":      map[string]any{"type": "string"},
								"start_utc":       map[string]any{"type": "string", "format": "date-time"},
								"event_id":        map[string]any{"type": "string"},
								"occurrence_key":  map[string]any{"type": "string"},
								"tier_quantities": map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "integer"}},
								"seat_ids":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
								"customer_email":  map[string]any{"type": "string", "format": "email"},
							},
						},
					},
				},
			},
			"responses": map[string]any{
				"201": map[string]any{
					"description": "Hold locked",
					"content":     map[string]any{"application/json": map[string]any{"schema": map[string]any{"$ref": "#/components/schemas/BookingCheckoutHold"}}},
				},
				"409": map[string]any{"description": "Slot conflict or sold out"},
			},
		},
	}
	paths["/booking/appointments/confirm"] = map[string]any{
		"post": map[string]any{
			"summary": "Confirm an appointment from a bounded-TTL hold or direct atomic reservation",
			"requestBody": map[string]any{
				"required": true,
				"content": map[string]any{
					"application/json": map[string]any{
						"schema": map[string]any{
							"type":     "object",
							"required": []string{"customer_name", "customer_email"},
							"properties": map[string]any{
								"hold_id":           map[string]any{"type": "string"},
								"service_id":        map[string]any{"type": "string"},
								"start_utc":         map[string]any{"type": "string", "format": "date-time"},
								"customer_name":     map[string]any{"type": "string"},
								"customer_email":    map[string]any{"type": "string", "format": "email"},
								"customer_timezone": map[string]any{"type": "string"},
								"payment_ref":       map[string]any{"type": "string"},
								"pass_id":           map[string]any{"type": "string"},
							},
						},
					},
				},
			},
			"responses": map[string]any{
				"201": map[string]any{
					"description": "Appointment confirmed",
					"content":     map[string]any{"application/json": map[string]any{"schema": map[string]any{"$ref": "#/components/schemas/BookingAppointment"}}},
				},
				"409": map[string]any{"description": "Slot conflict or hold expired"},
				"422": map[string]any{"description": "Intake or payment validation error"},
			},
		},
	}
	paths["/booking/events"] = map[string]any{
		"get": map[string]any{
			"summary": "List published Event Series & RFC 5545 recurrence schedules",
			"responses": map[string]any{
				"200": map[string]any{
					"description": "Event series catalog",
					"content": map[string]any{
						"application/json": map[string]any{
							"schema": map[string]any{
								"type":       "object",
								"properties": map[string]any{"events": map[string]any{"type": "array", "items": map[string]any{"$ref": "#/components/schemas/BookingEventSeries"}}},
							},
						},
					},
				},
			},
		},
	}
	paths["/booking/events/{slug}"] = map[string]any{
		"get": map[string]any{
			"summary": "Retrieve a single published Event Series with upcoming recurrence occurrences & SVG seating",
			"parameters": []map[string]any{
				{"name": "slug", "in": "path", "required": true, "schema": map[string]any{"type": "string"}},
			},
			"responses": map[string]any{
				"200": map[string]any{
					"description": "Event series detail and expanded upcoming occurrences",
					"content": map[string]any{
						"application/json": map[string]any{
							"schema": map[string]any{
								"type": "object",
								"properties": map[string]any{
									"event":       map[string]any{"$ref": "#/components/schemas/BookingEventSeries"},
									"occurrences": map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
								},
							},
						},
					},
				},
				"404": map[string]any{"description": "Event not found"},
			},
		},
	}
	paths["/booking/tickets/confirm"] = map[string]any{
		"post": map[string]any{
			"summary": "Confirm a multi-tier or reserved-seat Event Ticket Order and issue signed QR tickets",
			"requestBody": map[string]any{
				"required": true,
				"content": map[string]any{
					"application/json": map[string]any{
						"schema": map[string]any{
							"type":     "object",
							"required": []string{"buyer_name", "buyer_email"},
							"properties": map[string]any{
								"hold_id":         map[string]any{"type": "string"},
								"waitlist_token":  map[string]any{"type": "string"},
								"event_id":        map[string]any{"type": "string"},
								"occurrence_key":  map[string]any{"type": "string"},
								"tier_quantities": map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "integer"}},
								"seat_ids":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
								"promo_code":      map[string]any{"type": "string"},
								"buyer_name":      map[string]any{"type": "string"},
								"buyer_email":     map[string]any{"type": "string", "format": "email"},
								"payment_ref":     map[string]any{"type": "string"},
							},
						},
					},
				},
			},
			"responses": map[string]any{
				"201": map[string]any{
					"description": "Ticket order confirmed and QR tickets issued",
					"content": map[string]any{
						"application/json": map[string]any{
							"schema": map[string]any{
								"type": "object",
								"properties": map[string]any{
									"order":   map[string]any{"$ref": "#/components/schemas/BookingTicketOrder"},
									"tickets": map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
								},
							},
						},
					},
				},
				"409": map[string]any{"description": "Sold out or seat unavailable"},
			},
		},
	}
	paths["/booking/rsvp"] = map[string]any{
		"post": map[string]any{
			"summary": "Submit an Event RSVP (going, maybe, declined) enforcing shared fire-code caps",
			"requestBody": map[string]any{
				"required": true,
				"content": map[string]any{
					"application/json": map[string]any{
						"schema": map[string]any{
							"type":     "object",
							"required": []string{"event_id", "attendee_name", "attendee_email", "response"},
							"properties": map[string]any{
								"event_id":       map[string]any{"type": "string"},
								"occurrence_key": map[string]any{"type": "string"},
								"attendee_name":  map[string]any{"type": "string"},
								"attendee_email": map[string]any{"type": "string", "format": "email"},
								"response":       map[string]any{"type": "string", "enum": []string{"going", "maybe", "declined"}},
								"guest_count":    map[string]any{"type": "integer"},
							},
						},
					},
				},
			},
			"responses": map[string]any{
				"201": map[string]any{
					"description": "RSVP recorded",
					"content":     map[string]any{"application/json": map[string]any{"schema": map[string]any{"$ref": "#/components/schemas/BookingRSVPEntry"}}},
				},
				"409": map[string]any{"description": "Fire-code capacity reached"},
			},
		},
	}

	return map[string]any{
		"openapi":           "3.1.0",
		"jsonSchemaDialect": "https://json-schema.org/draft/2020-12/schema",
		"info": map[string]any{
			"title":       siteTitle + " — RawGo Headless Delivery API",
			"description": tagline,
			"version":     "11.0.0",
		},
		"servers": []map[string]any{
			{"url": base + p.prefix + "/delivery"},
		},
		"paths": paths,
		"components": map[string]any{
			"schemas": schemas,
		},
	}
}

func acfFieldJSONSchema(f ACFFieldSpec) map[string]any {
	switch f.Type {
	case ACFNumber, ACFRange, ACFRating:
		s := map[string]any{"type": "number"}
		if f.Min != nil {
			s["minimum"] = *f.Min
		}
		if f.Max != nil {
			s["maximum"] = *f.Max
		}
		return s
	case ACFTrueFalse:
		return map[string]any{"type": "boolean"}
	case ACFMoney:
		return map[string]any{"$ref": "#/components/schemas/MoneyValue"}
	case ACFColorToken:
		return map[string]any{"$ref": "#/components/schemas/ColorTokenValue"}
	case ACFGeoPoint:
		return map[string]any{"$ref": "#/components/schemas/GeoPointValue"}
	case ACFDateRange:
		return map[string]any{"$ref": "#/components/schemas/DateRangeValue"}
	case ACFDuration:
		return map[string]any{"$ref": "#/components/schemas/DurationValue"}
	case ACFMultiSelect, ACFCheckbox, ACFGallery, ACFRelationship:
		return map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
	case ACFKeyValue:
		return map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}}
	case ACFMatrixTable:
		return map[string]any{"type": "array", "items": map[string]any{"type": "array", "items": map[string]any{"type": "string"}}}
	case ACFGroup:
		props := make(map[string]any)
		for _, sf := range f.SubFields {
			props[sf.Name] = acfFieldJSONSchema(sf)
		}
		return map[string]any{"type": "object", "properties": props}
	case ACFRepeater:
		props := make(map[string]any)
		for _, sf := range f.SubFields {
			props[sf.Name] = acfFieldJSONSchema(sf)
		}
		return map[string]any{
			"type": "array",
			"items": map[string]any{
				"type":       "object",
				"properties": props,
			},
		}
	case ACFFlexibleContent:
		var variants []any
		for _, lay := range f.Layouts {
			props := map[string]any{
				"acf_fc_layout": map[string]any{"const": lay.Name},
			}
			for _, sf := range lay.SubFields {
				props[sf.Name] = acfFieldJSONSchema(sf)
			}
			variants = append(variants, map[string]any{
				"type":       "object",
				"required":   []string{"acf_fc_layout"},
				"properties": props,
			})
		}
		if len(variants) == 0 {
			return map[string]any{"type": "array", "items": map[string]any{"type": "object"}}
		}
		return map[string]any{
			"type":  "array",
			"items": map[string]any{"oneOf": variants},
		}
	default:
		s := map[string]any{"type": "string"}
		if f.Type == ACFSelect || f.Type == ACFRadio || f.Type == ACFButtonGroup {
			if len(f.Choices) > 0 {
				enums := make([]string, 0, len(f.Choices))
				for _, c := range f.Choices {
					enums = append(enums, c.Value)
				}
				s["enum"] = enums
			}
		}
		return s
	}
}

func (p *Panel) verifyDeliveryRequest(w http.ResponseWriter, r *http.Request) (DeliveryTokenClaims, bool) {
	if p.cfg.PublicDeliveryWithoutToken {
		return DeliveryTokenClaims{}, true
	}
	tok := strings.TrimSpace(r.URL.Query().Get("delivery_token"))
	if authHdr := strings.TrimSpace(r.Header.Get("Authorization")); strings.HasPrefix(strings.ToLower(authHdr), "bearer ") {
		tok = strings.TrimSpace(authHdr[7:])
	}
	claims, ok := p.VerifyDeliveryToken(tok)
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "INVALID_DELIVERY_TOKEN", "valid read-only delivery token required", nil)
		return DeliveryTokenClaims{}, false
	}
	return claims, true
}

func (p *Panel) scrubContentForPublicREST(tid string, it ContentItem) ContentItem {
	cp := cloneContentItem(it)
	if len(cp.Fields) == 0 {
		return cp
	}
	groups := p.MatchFieldGroups(FieldGroupMatchContext{
		TenantID: tid,
		PostType: cp.Type,
		TermIDs:  cp.TermIDs,
	})
	for _, fg := range groups {
		for _, f := range fg.Fields {
			if len(f.ViewRoles) > 0 || (f.ShowInREST != nil && !*f.ShowInREST) {
				delete(cp.Fields, f.Name)
			}
		}
	}
	return cp
}

func (p *Panel) serveV11EnhancedDeliveryAPI(w http.ResponseWriter, r *http.Request, subPath string) bool {
	segs := splitCleanSegments(subPath)
	if len(segs) == 0 {
		return false
	}

	// 1. Front-end content submission forms (`/delivery/forms/{slug}`)
	if segs[0] == "forms" && len(segs) == 2 {
		p.servePublicContentFormBySlug(w, r, r.URL.Query().Get("tenant_id"), segs[1])
		return true
	}

	// 2. OpenAPI 3.1.0 + JSON Schema 2020-12 (`/delivery/openapi.json`)
	if segs[0] == "openapi.json" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		claims, ok := p.verifyDeliveryRequest(w, r)
		if !ok {
			return true
		}
		spec := p.BuildDeliveryOpenAPISpec(p.cfg.SiteURL, claims.TenantID)
		raw, _ := json.MarshalIndent(spec, "", "  ")
		writeConditionalBytes(w, r, "application/json; charset=utf-8", raw)
		return true
	}

	// 3. Rich Query Endpoint (`POST /delivery/query` or `GET /delivery/query`)
	if segs[0] == "query" {
		claims, ok := p.verifyDeliveryRequest(w, r)
		if !ok {
			return true
		}
		var q ContentQuery
		if r.Method == http.MethodPost {
			r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
			if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return true
			}
		} else if r.Method == http.MethodGet || r.Method == http.MethodHead {
			q = parseContentQueryFromURL(r.URL.Query())
		} else {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return true
		}
		q.TenantID = claims.TenantID
		q.PublicOnly = true
		if len(claims.AllowedTypes) > 0 {
			if len(q.ContentTypes) == 0 {
				q.ContentTypes = slices.Clone(claims.AllowedTypes)
			} else {
				for _, ct := range q.ContentTypes {
					if !slices.Contains(claims.AllowedTypes, Slugify(ct)) {
						writeJSONError(w, http.StatusForbidden, "TYPE_NOT_ALLOWED", "delivery token not scoped for "+ct, nil)
						return true
					}
				}
			}
		}
		res, err := p.ExecuteContentQuery(r.Context(), nil, q)
		if err != nil {
			writeDomainError(w, err)
			return true
		}
		for i := range res.Items {
			res.Items[i].Item = p.scrubContentForPublicREST(claims.TenantID, res.Items[i].Item)
		}
		raw, _ := json.Marshal(res)
		writeConditionalBytes(w, r, "application/json; charset=utf-8", raw)
		return true
	}

	// 4. Taxonomies & Terms (`/delivery/taxonomies` and `/delivery/taxonomies/{slug}/terms`)
	if segs[0] == "taxonomies" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		claims, ok := p.verifyDeliveryRequest(w, r)
		if !ok {
			return true
		}
		if len(segs) == 1 {
			var list []TaxonomySpec
			for _, tx := range p.Taxonomies() {
				if boolPtrOrTrue(tx.Public) && boolPtrOrTrue(tx.ShowInREST) {
					list = append(list, tx)
				}
			}
			raw, _ := json.Marshal(map[string]any{"taxonomies": list})
			writeConditionalBytes(w, r, "application/json; charset=utf-8", raw)
			return true
		}
		if len(segs) == 3 && segs[2] == "terms" {
			txSlug := Slugify(segs[1])
			p.mu.RLock()
			tx, hasTx := p.taxonomies[txSlug]
			p.mu.RUnlock()
			if !hasTx || !boolPtrOrTrue(tx.Public) || !boolPtrOrTrue(tx.ShowInREST) {
				writeJSONError(w, http.StatusNotFound, "NOT_FOUND", "taxonomy not found", nil)
				return true
			}
			terms := p.listTerms(claims.TenantID, txSlug)
			groups := p.MatchFieldGroups(FieldGroupMatchContext{TenantID: claims.TenantID, Taxonomy: txSlug})
			for i := range terms {
				if len(terms[i].Meta) > 0 {
					terms[i].Meta = scrubObjectMetaForPublicREST(terms[i].Meta, groups)
				}
			}
			raw, _ := json.Marshal(map[string]any{"taxonomy": tx, "terms": terms})
			writeConditionalBytes(w, r, "application/json; charset=utf-8", raw)
			return true
		}
	}

	// 5. Public Authors (`/delivery/users` and `/delivery/users/{id}`)
	if segs[0] == "users" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		claims, ok := p.verifyDeliveryRequest(w, r)
		if !ok {
			return true
		}
		groups := p.MatchFieldGroups(FieldGroupMatchContext{TenantID: claims.TenantID, UserForm: "all"})
		var authors []map[string]any
		if p.cms != nil {
			p.cms.mu.RLock()
			for _, u := range p.cms.Users {
				if (claims.TenantID == "" || u.TenantID == "" || u.TenantID == claims.TenantID) && u.Status == "active" {
					pub := map[string]any{
						"id":              u.ID,
						"username":        u.Username,
						"display_name":    u.DisplayName,
						"bio":             u.Bio,
						"website":         u.Website,
						"avatar_media_id": u.AvatarMedia,
						"meta":            scrubObjectMetaForPublicREST(u.Meta, groups),
					}
					if len(segs) == 2 && (u.ID == segs[1] || u.Username == segs[1]) {
						p.cms.mu.RUnlock()
						raw, _ := json.Marshal(map[string]any{"user": pub})
						writeConditionalBytes(w, r, "application/json; charset=utf-8", raw)
						return true
					}
					authors = append(authors, pub)
				}
			}
			p.cms.mu.RUnlock()
		}
		if len(segs) == 2 {
			writeJSONError(w, http.StatusNotFound, "NOT_FOUND", "author not found", nil)
			return true
		}
		sort.Slice(authors, func(i, j int) bool { return fmt.Sprint(authors[i]["username"]) < fmt.Sprint(authors[j]["username"]) })
		raw, _ := json.Marshal(map[string]any{"users": authors, "total": len(authors)})
		writeConditionalBytes(w, r, "application/json; charset=utf-8", raw)
		return true
	}

	// 6. ShowInREST Options Pages (`/delivery/options/{slug}`)
	if segs[0] == "options" && len(segs) == 2 && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		claims, ok := p.verifyDeliveryRequest(w, r)
		if !ok {
			return true
		}
		op, exists := p.GetOptionsPage(claims.TenantID, segs[1])
		if !exists || !op.ShowInREST {
			writeJSONError(w, http.StatusNotFound, "NOT_FOUND", "public options page not found", nil)
			return true
		}
		vals := p.GetOptionsValues(claims.TenantID, op.Slug)
		groups := p.MatchFieldGroups(FieldGroupMatchContext{TenantID: claims.TenantID, OptionsPage: op.Slug})
		scrubbed := scrubObjectMetaForPublicREST(vals, groups)
		raw, _ := json.Marshal(map[string]any{"slug": op.Slug, "title": op.PageTitle, "values": scrubbed})
		writeConditionalBytes(w, r, "application/json; charset=utf-8", raw)
		return true
	}

	// 7. Enhanced `/delivery/content/{type}` when query parameters use V11 filters/preload/cursor OR when private ViewRoles need scrubbing
	if segs[0] == "content" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		qParams := r.URL.Query()
		hasRichQuery := qParams.Get("cursor") != "" ||
			qParams.Get("preload") != "" ||
			qParams.Get("facets") != "" ||
			qParams.Get("sort") != "" ||
			hasPrefixedParam(qParams, "meta[") ||
			hasPrefixedParam(qParams, "meta_min[") ||
			hasPrefixedParam(qParams, "meta_max[") ||
			hasPrefixedParam(qParams, "tax[") ||
			qParams.Get("rel_target") != ""

		if hasRichQuery && len(segs) <= 2 {
			claims, ok := p.verifyDeliveryRequest(w, r)
			if !ok {
				return true
			}
			cq := parseContentQueryFromURL(qParams)
			cq.TenantID = claims.TenantID
			cq.PublicOnly = true
			if len(segs) == 2 {
				cType := Slugify(segs[1])
				if len(claims.AllowedTypes) > 0 && !slices.Contains(claims.AllowedTypes, cType) {
					writeJSONError(w, http.StatusForbidden, "TYPE_NOT_ALLOWED", "delivery token not scoped for "+cType, nil)
					return true
				}
				cq.ContentTypes = []string{cType}
			} else if len(claims.AllowedTypes) > 0 {
				cq.ContentTypes = slices.Clone(claims.AllowedTypes)
			}
			res, err := p.ExecuteContentQuery(r.Context(), nil, cq)
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			items := make([]ContentItem, 0, len(res.Items))
			for i := range res.Items {
				res.Items[i].Item = p.scrubContentForPublicREST(claims.TenantID, res.Items[i].Item)
				items = append(items, res.Items[i].Item)
			}
			raw, _ := json.Marshal(map[string]any{
				"items":       items,
				"hydrated":    res.Items,
				"total":       res.Total,
				"page":        res.Page,
				"per_page":    res.PerPage,
				"total_pages": res.TotalPages,
				"next_cursor": res.NextCursor,
				"has_more":    res.HasMore,
				"facets":      res.Facets,
			})
			writeConditionalBytes(w, r, "application/json; charset=utf-8", raw)
			return true
		}
	}

	// 8. Headless Booking & Events Delivery API (`/delivery/booking/*`)
	if segs[0] == "booking" {
		return p.serveV12DeliveryBookingAPI(w, r, segs[1:])
	}
	return false
}

func (p *Panel) serveV12DeliveryBookingAPI(w http.ResponseWriter, r *http.Request, segs []string) bool {
	if len(segs) == 0 {
		return false
	}
	claims, ok := p.verifyDeliveryRequest(w, r)
	if !ok {
		return true
	}
	if r.Method == http.MethodPost {
		if strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "cross-site") {
			writeJSONError(w, http.StatusForbidden, "CROSS_SITE_BLOCKED", "cross-site mutation rejected by Fetch Metadata policy", nil)
			return true
		}
		ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
		if strings.HasPrefix(ct, "application/x-www-form-urlencoded") || strings.HasPrefix(ct, "multipart/form-data") || strings.HasPrefix(ct, "text/plain") {
			writeJSONError(w, http.StatusForbidden, "FORM_CSRF_BLOCKED", "HTML form Content-Type rejected; send application/json", nil)
			return true
		}
	}
	ctx := r.Context()
	tid := claims.TenantID

	switch {
	case len(segs) == 1 && segs[0] == "services" && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		var active []BookingService
		for _, svc := range p.ListBookingServices(tid) {
			if svc.Active {
				active = append(active, svc)
			}
		}
		raw, _ := json.Marshal(map[string]any{"services": active})
		writeConditionalBytes(w, r, "application/json; charset=utf-8", raw)
		return true

	case len(segs) == 1 && segs[0] == "slots" && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		q := r.URL.Query()
		tz := firstNonEmpty(q.Get("tz"), firstNonEmpty(q.Get("timezone"), "UTC"))
		var ws, we time.Time
		if s := strings.TrimSpace(q.Get("start")); s != "" {
			ws, _ = time.Parse(time.RFC3339, s)
		}
		if s := strings.TrimSpace(q.Get("end")); s != "" {
			we, _ = time.Parse(time.RFC3339, s)
		}
		slots, err := p.SearchBookingAvailableSlots(BookingAvailabilityQuery{
			TenantID:        tid,
			ServiceID:       q.Get("service_id"),
			Mode:            q.Get("mode"),
			LocationID:      q.Get("location_id"),
			VisitorTimeZone: tz,
			WindowStartUTC:  ws,
			WindowEndUTC:    we,
		})
		if err != nil {
			writeDomainError(w, err)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"slots": slots})
		return true

	case len(segs) == 1 && segs[0] == "events" && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		var published []BookingEventSeries
		for _, ev := range p.ListBookingEvents(tid) {
			if ev.Status == "published" {
				published = append(published, ev)
			}
		}
		raw, _ := json.Marshal(map[string]any{"events": published})
		writeConditionalBytes(w, r, "application/json; charset=utf-8", raw)
		return true

	case len(segs) == 2 && segs[0] == "events" && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		slugOrID := strings.TrimSpace(segs[1])
		for _, ev := range p.ListBookingEvents(tid) {
			if ev.Status == "published" && (ev.Slug == Slugify(slugOrID) || ev.ID == slugOrID) {
				occs, _ := ExpandBookingRecurrenceWindow(ev.Recurrence, time.Now().UTC().Add(-24*time.Hour), time.Now().UTC().Add(365*24*time.Hour), 12)
				raw, _ := json.Marshal(map[string]any{"event": ev, "occurrences": occs})
				writeConditionalBytes(w, r, "application/json; charset=utf-8", raw)
				return true
			}
		}
		writeJSONError(w, http.StatusNotFound, "NOT_FOUND", "published event not found", nil)
		return true

	case len(segs) == 1 && segs[0] == "holds" && r.Method == http.MethodPost:
		body, err := decodeJSONMap(w, r, p.maxReqBytes)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
			return true
		}
		idem := firstNonEmpty(strings.TrimSpace(r.Header.Get("Idempotency-Key")), strOrEmpty(body["idempotency_key"]))
		if evID := strOrEmpty(body["event_id"]); evID != "" {
			tierQty := make(map[string]int)
			if tMap, okM := body["tier_quantities"].(map[string]any); okM {
				for k, v := range tMap {
					tierQty[k] = intFromAny(v, 0)
				}
			}
			hold, hErr := p.CreateBookingTicketHold(ctx, tid, idem, evID, strOrEmpty(body["occurrence_key"]), strOrEmpty(body["customer_email"]), tierQty, stringSliceFromAny(body["seat_ids"]), 10*time.Minute)
			if hErr != nil {
				if errors.Is(hErr, ErrBookingSoldOut) || errors.Is(hErr, ErrBookingSlotConflict) {
					writeJSONError(w, http.StatusConflict, "BOOKING_CONFLICT", hErr.Error(), nil)
					return true
				}
				writeDomainError(w, hErr)
				return true
			}
			writeJSON(w, http.StatusCreated, hold)
			return true
		}
		startUTC, tErr := time.Parse(time.RFC3339, strOrEmpty(body["start_utc"]))
		if tErr != nil {
			writeJSONError(w, http.StatusBadRequest, "INVALID_START_UTC", "valid RFC3339 start_utc is required", nil)
			return true
		}
		hold, hErr := p.CreateBookingSlotHold(ctx, tid, idem, strOrEmpty(body["service_id"]), strOrEmpty(body["mode"]), strOrEmpty(body["location_id"]), strOrEmpty(body["customer_email"]), startUTC, stringSliceFromAny(body["selected_extras"]), 10*time.Minute)
		if hErr != nil {
			if errors.Is(hErr, ErrBookingSlotConflict) {
				writeJSONError(w, http.StatusConflict, "SLOT_CONFLICT", hErr.Error(), nil)
				return true
			}
			writeDomainError(w, hErr)
			return true
		}
		writeJSON(w, http.StatusCreated, hold)
		return true

	case len(segs) == 2 && segs[0] == "appointments" && segs[1] == "confirm" && r.Method == http.MethodPost:
		body, err := decodeJSONMap(w, r, p.maxReqBytes)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
			return true
		}
		var startUTC time.Time
		if s := strOrEmpty(body["start_utc"]); s != "" {
			startUTC, _ = time.Parse(time.RFC3339, s)
		}
		intake, _ := body["intake_fields"].(map[string]any)
		appt, cErr := p.ConfirmBookingAppointment(ctx, ConfirmAppointmentInput{
			TenantID:         tid,
			HoldID:           strOrEmpty(body["hold_id"]),
			ServiceID:        strOrEmpty(body["service_id"]),
			Mode:             strOrEmpty(body["mode"]),
			LocationID:       strOrEmpty(body["location_id"]),
			StartUTC:         startUTC,
			SelectedExtraIDs: stringSliceFromAny(body["selected_extra_ids"]),
			ExtraGuests:      intFromAny(body["extra_guests"], 0),
			CustomerName:     strOrEmpty(body["customer_name"]),
			CustomerEmail:    strOrEmpty(body["customer_email"]),
			CustomerPhone:    strOrEmpty(body["customer_phone"]),
			CustomerTimeZone: firstNonEmpty(strOrEmpty(body["customer_timezone"]), "UTC"),
			IntakeFields:     intake,
			PaymentRef:       strOrEmpty(body["payment_ref"]),
			PassID:           strOrEmpty(body["pass_id"]),
		})
		if cErr != nil {
			if errors.Is(cErr, ErrBookingSlotConflict) {
				writeJSONError(w, http.StatusConflict, "SLOT_CONFLICT", cErr.Error(), nil)
				return true
			}
			writeDomainError(w, cErr)
			return true
		}
		writeJSON(w, http.StatusCreated, appt)
		return true

	case len(segs) == 2 && segs[0] == "tickets" && segs[1] == "confirm" && r.Method == http.MethodPost:
		body, err := decodeJSONMap(w, r, p.maxReqBytes)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
			return true
		}
		tierQty := make(map[string]int)
		if tMap, okM := body["tier_quantities"].(map[string]any); okM {
			for k, v := range tMap {
				tierQty[k] = intFromAny(v, 0)
			}
		}
		intake, _ := body["intake_fields"].(map[string]any)
		ord, tkts, cErr := p.ConfirmBookingTicketOrder(ctx, ConfirmTicketOrderInput{
			TenantID:          tid,
			HoldID:            strOrEmpty(body["hold_id"]),
			WaitlistToken:     strOrEmpty(body["waitlist_token"]),
			EventID:           strOrEmpty(body["event_id"]),
			OccurrenceKey:     strOrEmpty(body["occurrence_key"]),
			TierQuantities:    tierQty,
			SeatIDs:           stringSliceFromAny(body["seat_ids"]),
			PromoCode:         strOrEmpty(body["promo_code"]),
			BuyerName:         strOrEmpty(body["buyer_name"]),
			BuyerEmail:        strOrEmpty(body["buyer_email"]),
			BuyerTimeZone:     firstNonEmpty(strOrEmpty(body["buyer_timezone"]), "UTC"),
			IntakeFields:      intake,
			PersonalAgendaIDs: stringSliceFromAny(body["personal_agenda_ids"]),
			PaymentRef:        strOrEmpty(body["payment_ref"]),
		})
		if cErr != nil {
			if errors.Is(cErr, ErrBookingSoldOut) || errors.Is(cErr, ErrBookingSlotConflict) {
				writeJSONError(w, http.StatusConflict, "BOOKING_CONFLICT", cErr.Error(), nil)
				return true
			}
			writeDomainError(w, cErr)
			return true
		}
		writeJSON(w, http.StatusCreated, map[string]any{"order": ord, "tickets": tkts})
		return true

	case len(segs) == 1 && segs[0] == "rsvp" && r.Method == http.MethodPost:
		body, err := decodeJSONMap(w, r, p.maxReqBytes)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
			return true
		}
		rsvp, rErr := p.SubmitBookingRSVP(
			ctx,
			tid,
			strOrEmpty(body["event_id"]),
			strOrEmpty(body["occurrence_key"]),
			strOrEmpty(body["attendee_name"]),
			strOrEmpty(body["attendee_email"]),
			strOrEmpty(body["response"]),
			intFromAny(body["guest_count"], 0),
			stringSliceFromAny(body["personal_agenda_ids"]),
		)
		if rErr != nil {
			if errors.Is(rErr, ErrBookingSoldOut) {
				writeJSONError(w, http.StatusConflict, "CAPACITY_EXHAUSTED", rErr.Error(), nil)
				return true
			}
			writeDomainError(w, rErr)
			return true
		}
		writeJSON(w, http.StatusCreated, rsvp)
		return true
	}

	knownPath := (len(segs) == 1 && (segs[0] == "services" || segs[0] == "slots" || segs[0] == "events" || segs[0] == "holds" || segs[0] == "rsvp")) ||
		(len(segs) == 2 && segs[0] == "events") ||
		(len(segs) == 2 && segs[0] == "appointments" && segs[1] == "confirm") ||
		(len(segs) == 2 && segs[0] == "tickets" && segs[1] == "confirm")
	if knownPath {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return true
	}
	writeJSONError(w, http.StatusNotFound, "NOT_FOUND", "delivery booking endpoint not found", nil)
	return true
}

func scrubObjectMetaForPublicREST(rec Record, groups []FieldGroupSpec) Record {
	out := cloneRecord(rec)
	if len(out) == 0 {
		return Record{}
	}
	for _, fg := range groups {
		if !fg.ShowInREST {
			for _, f := range fg.Fields {
				delete(out, f.Name)
			}
			continue
		}
		for _, f := range fg.Fields {
			if len(f.ViewRoles) > 0 || (f.ShowInREST != nil && !*f.ShowInREST) {
				delete(out, f.Name)
			}
		}
	}
	return out
}

func hasPrefixedParam(vals url.Values, prefix string) bool {
	for k := range vals {
		if strings.HasPrefix(k, prefix) {
			return true
		}
	}
	return false
}

func parseContentQueryFromURL(vals url.Values) ContentQuery {
	var cq ContentQuery
	cq.Search = vals.Get("q")
	cq.Cursor = vals.Get("cursor")
	cq.Page = parsePageInt(vals.Get("page"), 1)
	cq.PerPage = parsePageInt(vals.Get("per_page"), 20)

	if types := strings.TrimSpace(vals.Get("type")); types != "" {
		for _, t := range strings.Split(types, ",") {
			if s := Slugify(t); s != "" {
				cq.ContentTypes = append(cq.ContentTypes, s)
			}
		}
	}

	var metaClauses []MetaClause
	var taxClauses []TaxClause
	for k, vList := range vals {
		if len(vList) == 0 || strings.TrimSpace(vList[0]) == "" {
			continue
		}
		val := strings.TrimSpace(vList[0])
		switch {
		case strings.HasPrefix(k, "meta[") && strings.HasSuffix(k, "]"):
			field := k[5 : len(k)-1]
			if strings.Contains(val, ",") {
				parts := strings.Split(val, ",")
				anySlice := make([]any, len(parts))
				for i, p := range parts {
					anySlice[i] = strings.TrimSpace(p)
				}
				metaClauses = append(metaClauses, MetaClause{Field: field, Operator: "IN", Values: anySlice})
			} else {
				metaClauses = append(metaClauses, MetaClause{Field: field, Operator: "=", Value: val})
			}
		case strings.HasPrefix(k, "meta_min[") && strings.HasSuffix(k, "]"):
			field := k[9 : len(k)-1]
			metaClauses = append(metaClauses, MetaClause{Field: field, Operator: ">=", Value: val, Type: "number"})
		case strings.HasPrefix(k, "meta_max[") && strings.HasSuffix(k, "]"):
			field := k[9 : len(k)-1]
			metaClauses = append(metaClauses, MetaClause{Field: field, Operator: "<=", Value: val, Type: "number"})
		case strings.HasPrefix(k, "tax[") && strings.HasSuffix(k, "]"):
			tax := k[4 : len(k)-1]
			var terms []string
			for _, raw := range strings.Split(val, ",") {
				if t := strings.TrimSpace(raw); t != "" {
					terms = append(terms, t)
				}
			}
			taxClauses = append(taxClauses, TaxClause{Taxonomy: tax, Field: "slug", Terms: terms, Operator: "IN", IncludeChildren: true})
		}
	}
	if len(metaClauses) > 0 {
		cq.MetaQuery = &MetaQueryGroup{Relation: "AND", Clauses: metaClauses}
	}
	if len(taxClauses) > 0 {
		cq.TaxQuery = &TaxQueryGroup{Relation: "AND", Clauses: taxClauses}
	}
	if rt := strings.TrimSpace(vals.Get("rel_target")); rt != "" {
		cq.RelQuery = append(cq.RelQuery, RelClause{
			Field:     strings.TrimSpace(vals.Get("rel_field")),
			Direction: firstNonEmpty(vals.Get("rel_dir"), "any"),
			TargetIDs: []string{rt},
		})
	}
	if sortRaw := strings.TrimSpace(vals.Get("sort")); sortRaw != "" {
		for _, part := range strings.Split(sortRaw, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			desc := strings.HasPrefix(part, "-") || strings.EqualFold(vals.Get("dir"), "desc")
			field := strings.TrimPrefix(strings.TrimPrefix(part, "-"), "+")
			cq.Sort = append(cq.Sort, ContentSortSpec{Field: field, Desc: desc})
		}
	}
	if facetsRaw := strings.TrimSpace(vals.Get("facets")); facetsRaw != "" {
		for _, f := range strings.Split(facetsRaw, ",") {
			f = strings.TrimSpace(f)
			if strings.HasPrefix(f, "tax:") {
				cq.FacetTaxonomies = append(cq.FacetTaxonomies, strings.TrimPrefix(f, "tax:"))
			} else if f != "" {
				cq.FacetFields = append(cq.FacetFields, f)
			}
		}
	}
	if preloadRaw := strings.TrimSpace(vals.Get("preload")); preloadRaw != "" {
		for _, tok := range strings.Split(preloadRaw, ",") {
			switch strings.TrimSpace(tok) {
			case "all", "*":
				cq.Preload.Authors = true
				cq.Preload.Terms = true
				cq.Preload.Media = true
				cq.Preload.Relationships = []string{"*"}
			case "authors", "author":
				cq.Preload.Authors = true
			case "terms":
				cq.Preload.Terms = true
			case "media":
				cq.Preload.Media = true
			case "relationships", "related":
				cq.Preload.Relationships = []string{"*"}
			}
		}
		if md, err := strconv.Atoi(vals.Get("max_depth")); err == nil && md > 0 {
			cq.Preload.MaxDepth = md
		}
	}
	return cq
}

// --- Strongly-Typed Go Code Generator (Field Groups, Discriminated Unions, Pivots, CPTs & Options) ---

func (p *Panel) generateEnhancedACFGoStructs(packageName, tenantID, filterGroupSlug string) string {
	pkg := normalizeFieldName(packageName)
	if pkg == "" {
		pkg = "cmsmodels"
	}
	groups := p.FieldGroups(tenantID)
	filterClean := Slugify(filterGroupSlug)

	var b strings.Builder
	b.WriteString("// Code generated by RawGo Admin Content Modeling Studio. DO NOT EDIT.\n")
	fmt.Fprintf(&b, "package %s\n\n", pkg)
	b.WriteString("import (\n\t\"encoding/json\"\n\t\"fmt\"\n)\n\n")

	// Emit shared zero-dependency value helper structs if referenced
	b.WriteString("// Shared structured custom-field value types.\n")
	b.WriteString("type LinkField struct {\n\tURL    string `json:\"url\"`\n\tTitle  string `json:\"title,omitempty\"`\n\tTarget string `json:\"target,omitempty\"`\n}\n\n")
	b.WriteString("type MoneyField struct {\n\tCurrency    string `json:\"currency\"`\n\tAmountMinor int64  `json:\"amount_minor\"`\n\tFormatted   string `json:\"formatted,omitempty\"`\n}\n\n")
	b.WriteString("type ColorTokenField struct {\n\tToken         string  `json:\"token,omitempty\"`\n\tHex           string  `json:\"hex\"`\n\tCSSVar        string  `json:\"css_var,omitempty\"`\n\tContrastRatio float64 `json:\"contrast_ratio,omitempty\"`\n\tWCAGLevel     string  `json:\"wcag_level,omitempty\"`\n}\n\n")
	b.WriteString("type DateRangeField struct {\n\tStart    string `json:\"start\"`\n\tEnd      string `json:\"end\"`\n\tTimezone string `json:\"timezone,omitempty\"`\n\tAllDay   bool   `json:\"all_day,omitempty\"`\n}\n\n")
	b.WriteString("type DurationField struct {\n\tSeconds int64  `json:\"seconds\"`\n\tISO8601 string `json:\"iso8601\"`\n}\n\n")
	b.WriteString("type GeoPointField struct {\n\tLat  float64 `json:\"lat\"`\n\tLng  float64 `json:\"lng\"`\n\tZoom int     `json:\"zoom,omitempty\"`\n}\n\n")

	var nestedDecls strings.Builder
	for _, fg := range groups {
		if filterClean != "" && fg.Slug != filterClean {
			continue
		}
		resolved := p.resolveClonesInFieldSlice(tenantID, fg.Fields, map[string]bool{fg.Slug: true})
		structName := toExportedGoIdentifier(fg.Slug)

		// Field name constants
		fmt.Fprintf(&b, "// Field keys for %s (%s)\n", fg.Title, fg.Slug)
		b.WriteString("const (\n")
		for _, f := range resolved {
			if IsLayoutOnlyFieldType(f.Type) || f.Name == "" {
				continue
			}
			fmt.Fprintf(&b, "\tField%s%s = %q\n", structName, toExportedGoIdentifier(f.Name), f.Name)
		}
		b.WriteString(")\n\n")

		fmt.Fprintf(&b, "// %s represents structured fields from Field Group %q (v%d).\n", structName, fg.Title, max(1, fg.Version))
		fmt.Fprintf(&b, "type %s struct {\n", structName)
		for _, f := range resolved {
			if IsLayoutOnlyFieldType(f.Type) || f.Name == "" {
				continue
			}
			goField := toExportedGoIdentifier(f.Name)
			goType := emitNestedGoFieldTypes(&nestedDecls, structName, f)
			tag := f.Name
			if !f.Required {
				tag += ",omitempty"
			}
			fmt.Fprintf(&b, "\t%s %s `json:%q`\n", goField, goType, tag)
		}
		b.WriteString("}\n\n")

		// Typed Decode / ToRecord mapper helpers
		fmt.Fprintf(&b, "func Decode%s(fields map[string]any) (%s, error) {\n", structName, structName)
		fmt.Fprintf(&b, "\tvar out %s\n\tif len(fields) == 0 {\n\t\treturn out, nil\n\t}\n", structName)
		b.WriteString("\traw, err := json.Marshal(fields)\n\tif err != nil {\n\t\treturn out, err\n\t}\n")
		b.WriteString("\terr = json.Unmarshal(raw, &out)\n\treturn out, err\n}\n\n")

		fmt.Fprintf(&b, "func (v %s) ToRecord() (map[string]any, error) {\n", structName)
		b.WriteString("\traw, err := json.Marshal(v)\n\tif err != nil {\n\t\treturn nil, err\n\t}\n")
		b.WriteString("\tvar out map[string]any\n\terr = json.Unmarshal(raw, &out)\n\treturn out, err\n}\n\n")
	}

	b.WriteString(nestedDecls.String())

	// When generating full-domain models (no single-group filter), emit composite CPT & Options Page structs too!
	if filterClean == "" {
		for _, ct := range p.ContentTypes() {
			matched := p.MatchFieldGroups(FieldGroupMatchContext{TenantID: tenantID, PostType: ct.Slug})
			if len(matched) == 0 {
				continue
			}
			entryName := toExportedGoIdentifier(ct.Slug) + "ContentModel"
			fmt.Fprintf(&b, "// %s composes all Field Groups attached to CPT %q.\n", entryName, ct.Slug)
			fmt.Fprintf(&b, "type %s struct {\n\tID    string `json:\"id\"`\n\tTitle string `json:\"title\"`\n\tSlug  string `json:\"slug\"`\n", entryName)
			for _, fg := range matched {
				fgType := toExportedGoIdentifier(fg.Slug)
				fmt.Fprintf(&b, "\t%s\n", fgType)
			}
			b.WriteString("}\n\n")
		}
		for _, op := range p.OptionsPages(tenantID) {
			matched := p.MatchFieldGroups(FieldGroupMatchContext{TenantID: tenantID, OptionsPage: op.Slug})
			if len(matched) == 0 {
				continue
			}
			optName := toExportedGoIdentifier(op.Slug) + "OptionsModel"
			fmt.Fprintf(&b, "// %s composes all Field Groups attached to Options Page %q.\n", optName, op.Slug)
			fmt.Fprintf(&b, "type %s struct {\n", optName)
			for _, fg := range matched {
				fmt.Fprintf(&b, "\t%s\n", toExportedGoIdentifier(fg.Slug))
			}
			b.WriteString("}\n\n")
		}
	}
	return b.String()
}

func emitNestedGoFieldTypes(nested *strings.Builder, parentPrefix string, f ACFFieldSpec) string {
	fieldIdent := toExportedGoIdentifier(f.Name)
	switch f.Type {
	case ACFNumber, ACFRange, ACFRating, ACFComputed:
		if f.Type == ACFComputed && strings.Contains(f.Formula, "concat(") {
			return "string"
		}
		return "float64"
	case ACFTrueFalse:
		return "bool"
	case ACFMultiSelect, ACFCheckbox, ACFGallery:
		return "[]string"
	case ACFRelationship:
		if len(f.PivotSubFields) > 0 {
			pivName := parentPrefix + fieldIdent + "Edge"
			fmt.Fprintf(nested, "type %s struct {\n\tTargetType string `json:\"target_type,omitempty\"`\n\tTargetID   string `json:\"target_id\"`\n", pivName)
			for _, pf := range f.PivotSubFields {
				if IsLayoutOnlyFieldType(pf.Type) || pf.Name == "" {
					continue
				}
				pGo := emitNestedGoFieldTypes(nested, pivName, pf)
				fmt.Fprintf(nested, "\t%s %s `json:%q`\n", toExportedGoIdentifier(pf.Name), pGo, pf.Name+",omitempty")
			}
			nested.WriteString("}\n\n")
			return "[]" + pivName
		}
		return "[]string"
	case ACFPostObject, ACFUser, ACFTaxonomy:
		if f.Multiple {
			return "[]string"
		}
		return "string"
	case ACFLink:
		return "LinkField"
	case ACFMoney:
		return "MoneyField"
	case ACFColorToken:
		return "ColorTokenField"
	case ACFDateRange:
		return "DateRangeField"
	case ACFDuration:
		return "DurationField"
	case ACFGeoPoint:
		return "GeoPointField"
	case ACFKeyValue:
		return "map[string]string"
	case ACFMatrixTable:
		return "[][]string"
	case ACFRichBlocks:
		return "[]map[string]any"
	case ACFGroup:
		grpName := parentPrefix + fieldIdent + "Group"
		fmt.Fprintf(nested, "type %s struct {\n", grpName)
		for _, sf := range f.SubFields {
			if IsLayoutOnlyFieldType(sf.Type) || sf.Name == "" {
				continue
			}
			sfType := emitNestedGoFieldTypes(nested, grpName, sf)
			fmt.Fprintf(nested, "\t%s %s `json:%q`\n", toExportedGoIdentifier(sf.Name), sfType, sf.Name+",omitempty")
		}
		nested.WriteString("}\n\n")
		return grpName
	case ACFRepeater:
		// Preserve exact V7 row naming convention: `<GroupStruct><FieldStruct>Row`!
		rowName := parentPrefix + fieldIdent + "Row"
		fmt.Fprintf(nested, "type %s struct {\n", rowName)
		for _, sf := range f.SubFields {
			if IsLayoutOnlyFieldType(sf.Type) || sf.Name == "" {
				continue
			}
			sfType := emitNestedGoFieldTypes(nested, rowName, sf)
			fmt.Fprintf(nested, "\t%s %s `json:%q`\n", toExportedGoIdentifier(sf.Name), sfType, sf.Name+",omitempty")
		}
		nested.WriteString("}\n\n")
		return "[]" + rowName
	case ACFFlexibleContent:
		unionName := parentPrefix + fieldIdent + "Block"
		var layoutStructs []struct {
			rawName   string
			identName string
			typeName  string
		}
		for _, lay := range f.Layouts {
			lIdent := toExportedGoIdentifier(lay.Name)
			lType := unionName + lIdent + "Layout"
			layoutStructs = append(layoutStructs, struct {
				rawName   string
				identName string
				typeName  string
			}{rawName: lay.Name, identName: lIdent, typeName: lType})
			fmt.Fprintf(nested, "type %s struct {\n\tACFFCLayout string `json:\"acf_fc_layout\"`\n", lType)
			for _, sf := range lay.SubFields {
				if IsLayoutOnlyFieldType(sf.Type) || sf.Name == "" {
					continue
				}
				sfType := emitNestedGoFieldTypes(nested, lType, sf)
				fmt.Fprintf(nested, "\t%s %s `json:%q`\n", toExportedGoIdentifier(sf.Name), sfType, sf.Name+",omitempty")
			}
			nested.WriteString("}\n\n")
		}
		fmt.Fprintf(nested, "// %s is a discriminated union over acf_fc_layout variants.\n", unionName)
		fmt.Fprintf(nested, "type %s struct {\n\tLayout string `json:\"acf_fc_layout\"`\n", unionName)
		for _, ls := range layoutStructs {
			fmt.Fprintf(nested, "\t%s *%s `json:\"-\"`\n", ls.identName, ls.typeName)
		}
		nested.WriteString("}\n\n")
		fmt.Fprintf(nested, "func (u *%s) UnmarshalJSON(data []byte) error {\n", unionName)
		nested.WriteString("\tvar disc struct {\n\t\tLayout string `json:\"acf_fc_layout\"`\n\t}\n")
		nested.WriteString("\tif err := json.Unmarshal(data, &disc); err != nil {\n\t\treturn err\n\t}\n")
		nested.WriteString("\tu.Layout = disc.Layout\n\tswitch disc.Layout {\n")
		for _, ls := range layoutStructs {
			fmt.Fprintf(nested, "\tcase %q:\n\t\tvar v %s\n\t\tif err := json.Unmarshal(data, &v); err != nil {\n\t\t\treturn err\n\t\t}\n\t\tu.%s = &v\n\t\treturn nil\n",
				ls.rawName, ls.typeName, ls.identName)
		}
		fmt.Fprintf(nested, "\tdefault:\n\t\treturn fmt.Errorf(\"unknown flexible_content layout %%q\", disc.Layout)\n\t}\n}\n\n")
		return "[]" + unionName
	default:
		return "string"
	}
}

// --- V11 Admin JSON API Routes ---

func (p *Panel) serveV11APIRoutes(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string) bool {
	ctx := r.Context()
	tid := effectiveTenantID(pr, true)

	// POST /admin/api/cms-query
	if len(segs) == 1 && segs[0] == "cms-query" && r.Method == http.MethodPost {
		if err := p.checkCapability(ctx, pr, "cms.query", "cms", "edit_posts"); err != nil {
			writeDomainError(w, err)
			return true
		}
		r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
		var q ContentQuery
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
			writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
			return true
		}
		q.TenantID = tid
		res, err := p.ExecuteContentQuery(ctx, pr, q)
		if err != nil {
			writeDomainError(w, err)
			return true
		}
		writeJSON(w, http.StatusOK, res)
		return true
	}

	// POST /admin/api/taxonomies/{slug}/reorder
	if len(segs) == 3 && segs[0] == "taxonomies" && segs[2] == "reorder" && r.Method == http.MethodPost {
		body, err := decodeJSONMap(w, r, p.maxReqBytes)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
			return true
		}
		var updates []TermOrderUpdate
		if rawUpdates, ok := body["updates"].([]any); ok {
			for idx, ru := range rawUpdates {
				if m, okM := ru.(map[string]any); okM {
					updates = append(updates, TermOrderUpdate{
						ID:       strOrEmpty(m["id"]),
						ParentID: strOrEmpty(m["parent_id"]),
						Order:    intFromAny(m["order"], idx+1),
					})
				}
			}
		} else {
			for idx, id := range stringSliceFromAny(body["ordered_ids"]) {
				updates = append(updates, TermOrderUpdate{ID: id, Order: idx + 1})
			}
		}
		if err := p.ReorderTerms(ctx, pr, segs[1], updates); err != nil {
			writeDomainError(w, err)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"reordered": true, "taxonomy": Slugify(segs[1]), "count": len(updates)})
		return true
	}

	if len(segs) < 2 || segs[0] != "acf" {
		return false
	}

	switch segs[1] {
	case "schema-graph":
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return true
		}
		if err := p.checkCapability(ctx, pr, "acf.schema_graph", "acf", "edit_posts"); err != nil {
			writeDomainError(w, err)
			return true
		}
		writeJSON(w, http.StatusOK, p.BuildSchemaGraph(tid))
		return true

	case "impact":
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return true
		}
		if err := p.checkCapability(ctx, pr, "acf.impact", "acf", "manage_options"); err != nil {
			writeDomainError(w, err)
			return true
		}
		writeJSON(w, http.StatusOK, p.AnalyzeSchemaImpact(tid, r.URL.Query().Get("group"), r.URL.Query().Get("field")))
		return true

	case "migrate-field":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return true
		}
		r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
		var req FieldMigrationRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
			return true
		}
		rep, err := p.MigrateFieldSchema(ctx, pr, req)
		if err != nil {
			writeDomainError(w, err)
			return true
		}
		writeJSON(w, http.StatusOK, rep)
		return true

	case "import-wp-schemas":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return true
		}
		body, err := decodeJSONMap(w, r, p.maxReqBytes)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
			return true
		}
		dryRun := boolFromAny(body["dry_run"], false)
		var rawBytes []byte
		switch v := body["schema"].(type) {
		case string:
			rawBytes = []byte(v)
		case nil:
			rawBytes, _ = json.Marshal(body)
		default:
			rawBytes, _ = json.Marshal(v)
		}
		rep, err := p.ImportWordPressPluginSchemas(ctx, pr, rawBytes, dryRun)
		if err != nil {
			writeDomainError(w, err)
			return true
		}
		writeJSON(w, http.StatusOK, rep)
		return true

	case "public-forms":
		if len(segs) == 2 && r.Method == http.MethodGet {
			if err := p.checkCapability(ctx, pr, "acf.public_form.list", "acf:forms", "manage_options"); err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"forms": p.PublicSubmissionForms(tid)})
			return true
		}
		if len(segs) == 2 && r.Method == http.MethodPost {
			r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
			var spec PublicSubmissionFormSpec
			if err := json.NewDecoder(r.Body).Decode(&spec); err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return true
			}
			saved, err := p.SavePublicSubmissionForm(ctx, pr, spec)
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusCreated, map[string]any{"form": saved})
			return true
		}
		if len(segs) == 3 && r.Method == http.MethodDelete {
			if err := p.DeletePublicSubmissionForm(ctx, pr, segs[2]); err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "slug": Slugify(segs[2])})
			return true
		}

	case "quick-create":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return true
		}
		r.Body = http.MaxBytesReader(w, r.Body, p.maxReqBytes)
		var in QuickCreateRelationalRequest
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
			return true
		}
		created, err := p.QuickCreateRelationalTarget(ctx, pr, in)
		if err != nil {
			writeDomainError(w, err)
			return true
		}
		writeJSON(w, http.StatusCreated, created)
		return true

	case "object-meta":
		if r.Method == http.MethodGet {
			if err := p.checkCapability(ctx, pr, "acf.object_meta.read", "acf", "read"); err != nil {
				writeDomainError(w, err)
				return true
			}
			target := ObjectMetaTarget{
				Kind:     r.URL.Query().Get("kind"),
				Subtype:  r.URL.Query().Get("subtype"),
				ObjectID: r.URL.Query().Get("id"),
				MenuLoc:  r.URL.Query().Get("menu_location"),
				TenantID: tid,
			}
			rec := p.GetObjectMeta(tid, target)
			// Scrub any fields gated by ViewRoles for the requesting Principal
			for _, fg := range p.FieldGroups(tid) {
				if !fg.Active {
					continue
				}
				for _, f := range fg.Fields {
					if !PrincipalCanViewACFField(pr, f) {
						delete(rec, f.Name)
					}
				}
			}
			writeJSON(w, http.StatusOK, map[string]any{"target": target, "meta": rec})
			return true
		}
		if r.Method == http.MethodPost || r.Method == http.MethodPut {
			body, err := decodeJSONMap(w, r, p.maxReqBytes)
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return true
			}
			target := ObjectMetaTarget{
				Kind:     strOrEmpty(body["kind"]),
				Subtype:  strOrEmpty(body["subtype"]),
				ObjectID: strOrEmpty(body["object_id"]),
				MenuLoc:  strOrEmpty(body["menu_location"]),
				TenantID: tid,
			}
			rawMeta, _ := body["meta"].(map[string]any)
			saved, err := p.SaveObjectMeta(ctx, pr, target, rawMeta)
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"target": target, "meta": saved})
			return true
		}

	case "metabox-prefs":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return true
		}
		body, err := decodeJSONMap(w, r, p.maxReqBytes)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
			return true
		}
		screenID := strOrEmpty(body["screen_id"])
		hidden := stringSliceFromAny(body["hidden_meta_boxes"])
		collapsed := stringSliceFromAny(body["collapsed_meta_boxes"])
		order := stringSliceFromAny(body["meta_box_order"])
		pref, err := p.SaveScreenMetaBoxPrefs(ctx, pr, screenID, hidden, collapsed, order)
		if err != nil {
			writeDomainError(w, err)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"screen_id": screenID, "pref": pref})
		return true

	case "openapi.json":
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return true
		}
		if err := p.checkCapability(ctx, pr, "acf.openapi", "acf", "manage_options"); err != nil {
			writeDomainError(w, err)
			return true
		}
		writeJSON(w, http.StatusOK, p.BuildDeliveryOpenAPISpec(p.cfg.SiteURL, tid))
		return true
	}
	return false
}
