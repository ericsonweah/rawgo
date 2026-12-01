package admin

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ============================================================================
// 1. Settings -> General & Media Native Parity UI (options-general.php, options-media.php)
// ============================================================================

var wpTimezoneOptGroups = []struct {
	Group string
	Zones [][2]string
}{
	{
		Group: "UTC",
		Zones: [][2]string{
			{"UTC", "UTC (Coordinated Universal Time)"},
		},
	},
	{
		Group: "America",
		Zones: [][2]string{
			{"America/New_York", "New York"},
			{"America/Chicago", "Chicago"},
			{"America/Denver", "Denver"},
			{"America/Los_Angeles", "Los Angeles"},
			{"America/Toronto", "Toronto"},
			{"America/Sao_Paulo", "São Paulo"},
		},
	},
	{
		Group: "Europe",
		Zones: [][2]string{
			{"Europe/London", "London"},
			{"Europe/Berlin", "Berlin"},
			{"Europe/Paris", "Paris"},
		},
	},
	{
		Group: "Asia",
		Zones: [][2]string{
			{"Asia/Dubai", "Dubai"},
			{"Asia/Singapore", "Singapore"},
			{"Asia/Tokyo", "Tokyo"},
		},
	},
	{
		Group: "Australia & Pacific",
		Zones: [][2]string{
			{"Australia/Sydney", "Sydney"},
			{"Pacific/Auckland", "Auckland"},
		},
	},
	{
		Group: "Manual Offsets",
		Zones: [][2]string{
			{"UTC-8", "UTC-8"},
			{"UTC-7", "UTC-7"},
			{"UTC-6", "UTC-6"},
			{"UTC-5", "UTC-5"},
			{"UTC+0", "UTC+0"},
			{"UTC+1", "UTC+1"},
			{"UTC+2", "UTC+2"},
			{"UTC+5:30", "UTC+5:30"},
			{"UTC+8", "UTC+8"},
			{"UTC+9", "UTC+9"},
			{"UTC+10", "UTC+10"},
		},
	},
}

func renderFieldValidationAttrs(verr *ValidationError, field string) (attrs string, errHTML string) {
	if verr == nil || len(verr.Errors[field]) == 0 {
		return "", ""
	}
	errID := "err-" + Slugify(field)
	msg := strings.Join(verr.Errors[field], "; ")
	return fmt.Sprintf(` aria-invalid="true" aria-describedby="%s"`, html.EscapeString(errID)),
		fmt.Sprintf(`<p id="%s" class="rg-field-error">%s</p>`, html.EscapeString(errID), html.EscapeString(msg))
}

func (p *Panel) renderWPGeneralSettingsScreenHTML(ctx context.Context, tid string, groups []SettingsGroup, draft *GeneralSettings, verr *ValidationError, csrfToken string) string {
	gen := p.GetGeneralSettings(tid)
	if draft != nil {
		gen = *draft
	}
	now := time.Now().UTC()
	prev := FormatGeneralDateTimePreviews(now, gen)

	var imageAssets []MediaItem
	var currentIcon *MediaItem
	if p.media != nil && !p.cfg.DisableCMS {
		if items, err := p.media.List(ctx, tid, ""); err == nil {
			for _, m := range items {
				if strings.HasPrefix(m.MIMEType, "image/") {
					imageAssets = append(imageAssets, m)
					if gen.SiteIconMediaID != "" && m.ID == gen.SiteIconMediaID {
						cp := m
						currentIcon = &cp
					}
				}
			}
		}
	}

	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">General Settings</h1><hr class="wp-header-end">`)
	b.WriteString(renderV18SettingsNavTabs(p.prefix, "general", groups))

	if verr != nil && len(verr.Errors) > 0 {
		keys := make([]string, 0, len(verr.Errors))
		for k := range verr.Errors {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(&b, `<div class="notice notice-error"><p><strong>%s:</strong> %s</p></div>`,
				html.EscapeString(k), html.EscapeString(strings.Join(verr.Errors[k], "; ")))
		}
	}

	fmt.Fprintf(&b, `<form method="post" action="%s/settings/general" id="rg-general-settings-form" data-rg-general-settings="true"><input type="hidden" name="_csrf" value="%s">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken))
	b.WriteString(`<table class="form-table" role="presentation"><tbody>`)

	// 1. Site Title
	titleAttr, titleErr := renderFieldValidationAttrs(verr, "site_title")
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="blogname">Site Title</label></th><td><input name="site_title" type="text" id="blogname" value="%s" class="regular-text" required%s>%s</td></tr>`,
		html.EscapeString(gen.SiteTitle), titleAttr, titleErr)

	// 2. Tagline
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="blogdescription">Tagline</label></th><td><input name="tagline" type="text" id="blogdescription" aria-describedby="tagline-description" value="%s" class="regular-text"><p class="description" id="tagline-description">In a few words, explain what this site is about. Example: &#8220;Just another RawGo site.&#8221;</p></td></tr>`,
		html.EscapeString(gen.Tagline))

	// 3. Site Icon (when CMS/Media is enabled)
	if !p.cfg.DisableCMS {
		b.WriteString(`<tr class="site-icon-section"><th scope="row">Site Icon</th><td>`)
		fmt.Fprintf(&b, `<input type="hidden" name="site_icon_media_id" id="site_icon_media_id" value="%s">`, html.EscapeString(gen.SiteIconMediaID))
		previewHiddenAttr := " hidden"
		iconSrc := ""
		iconAlt := "Site Icon preview"
		chooseLbl := "Choose a Site Icon"
		removeHiddenAttr := " hidden"
		if currentIcon != nil && currentIcon.URL != "" {
			previewHiddenAttr = ""
			iconSrc = currentIcon.URL
			if currentIcon.AltText != "" {
				iconAlt = currentIcon.AltText
			}
			chooseLbl = "Change Site Icon"
			removeHiddenAttr = ""
		}
		fmt.Fprintf(&b, `<div id="site-icon-preview" class="site-icon-preview"%s><div class="rg-site-icon-browser-mock"><img id="rg-site-icon-favicon-img" src="%s" alt="%s" width="24" height="24"><span class="rg-site-icon-tab-label">%s</span></div><div class="rg-site-icon-app-mock"><img id="rg-site-icon-app-img" src="%s" alt="" width="64" height="64"></div></div>`,
			previewHiddenAttr, html.EscapeString(iconSrc), html.EscapeString(iconAlt), html.EscapeString(gen.SiteTitle), html.EscapeString(iconSrc))
		fmt.Fprintf(&b, `<div class="site-icon-action-buttons"><button type="button" id="choose-from-library-button" class="button" data-rg-open-dialog="rg-site-icon-modal">%s</button> <button type="button" id="js-remove-site-icon" class="button button-secondary reset" data-rg-clear-site-icon="true"%s>Remove Site Icon</button></div>`,
			html.EscapeString(chooseLbl), removeHiddenAttr)
		b.WriteString(`<p class="description">The Site Icon is what you see in browser tabs, bookmark bars, and within mobile home-screen shortcuts. It should be square and at least <code>512 &times; 512</code> pixels.</p></td></tr>`)
	}

	// 4. RawGo Address (URL) & Site Address (URL)
	siteURLAttr, siteURLErr := renderFieldValidationAttrs(verr, "site_url")
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="siteurl">RawGo Address (URL)</label></th><td><input name="site_url" type="url" id="siteurl" value="%s" class="regular-text code" placeholder="https://example.org" autocorrect="off" autocapitalize="none" spellcheck="false"%s>%s</td></tr>`,
		html.EscapeString(gen.SiteURL), siteURLAttr, siteURLErr)

	homeURLAttr, homeURLErr := renderFieldValidationAttrs(verr, "home_url")
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="home">Site Address (URL)</label></th><td><input name="home_url" type="url" id="home" aria-describedby="home-description" value="%s" class="regular-text code" placeholder="https://example.org" autocorrect="off" autocapitalize="none" spellcheck="false"%s>%s<p class="description" id="home-description">Enter the same address here unless you want your site homepage to be different from your RawGo installation directory.</p></td></tr>`,
		html.EscapeString(gen.HomeURL), homeURLAttr, homeURLErr)

	// 5. Administration Email Address
	emailAttr, emailErr := renderFieldValidationAttrs(verr, "admin_email")
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="new_admin_email">Administration Email Address</label></th><td><input name="admin_email" type="email" id="new_admin_email" aria-describedby="new-admin-email-description" value="%s" class="regular-text ltr" autocorrect="off" autocapitalize="none" spellcheck="false" required%s>%s<p class="description" id="new-admin-email-description">This address is used for admin purposes. If you change this, an audit event is recorded immediately.</p></td></tr>`,
		html.EscapeString(gen.AdminEmail), emailAttr, emailErr)

	// 6. Membership
	regChk := ""
	if gen.UsersCanRegister {
		regChk = " checked"
	}
	b.WriteString(`<tr><th scope="row">Membership</th><td><fieldset><legend class="screen-reader-text"><span>Membership</span></legend>`)
	fmt.Fprintf(&b, `<label for="users_can_register"><input name="users_can_register" type="checkbox" id="users_can_register" value="1"%s> Anyone can register</label></fieldset></td></tr>`, regChk)

	// 7. New User Default Role
	b.WriteString(`<tr><th scope="row"><label for="default_role">New User Default Role</label></th><td><select name="default_role" id="default_role">`)
	for _, rl := range [][2]string{
		{"subscriber", "Subscriber"},
		{"contributor", "Contributor"},
		{"author", "Author"},
		{"editor", "Editor"},
		{"administrator", "Administrator"},
	} {
		sel := ""
		if gen.DefaultRole == rl[0] {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, rl[0], sel, rl[1])
	}
	b.WriteString(`</select></td></tr>`)

	// 8. Site Language
	b.WriteString(`<tr><th scope="row"><label for="WPLANG">Site Language</label></th><td><select name="site_language" id="WPLANG">`)
	for _, lg := range supportedSiteLanguages {
		sel := ""
		if gen.SiteLanguage == lg[0] {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, lg[0], sel, html.EscapeString(lg[1]))
	}
	b.WriteString(`</select></td></tr>`)

	// 9. Timezone
	tzAttr, tzErr := renderFieldValidationAttrs(verr, "timezone")
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="timezone_string">Timezone</label></th><td><select id="timezone_string" name="timezone" aria-describedby="timezone-description"%s>`, tzAttr)
	foundTZ := false
	for _, grp := range wpTimezoneOptGroups {
		fmt.Fprintf(&b, `<optgroup label="%s">`, html.EscapeString(grp.Group))
		for _, zn := range grp.Zones {
			sel := ""
			if gen.Timezone == zn[0] {
				sel = " selected"
				foundTZ = true
			}
			fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(zn[0]), sel, html.EscapeString(zn[1]))
		}
		b.WriteString(`</optgroup>`)
	}
	if !foundTZ && gen.Timezone != "" {
		fmt.Fprintf(&b, `<optgroup label="Custom"><option value="%s" selected>%s</option></optgroup>`,
			html.EscapeString(gen.Timezone), html.EscapeString(gen.Timezone))
	}
	fmt.Fprintf(&b, `</select>%s`, tzErr)
	b.WriteString(`<p class="description" id="timezone-description">Choose either a city in the same timezone as you or a UTC (Coordinated Universal Time) time offset.</p>`)
	fmt.Fprintf(&b, `<p class="timezone-info"><span id="utc-time">Universal time is <time id="rg-utc-time" datetime="%s"><code>%s</code></time>.</span> `,
		html.EscapeString(prev.UTCISO), html.EscapeString(prev.UTCDisplay))
	fmt.Fprintf(&b, `<span id="local-time">Local time is <time id="rg-local-time" datetime="%s"><code>%s</code></time>.</span></p>`,
		html.EscapeString(prev.LocalISO), html.EscapeString(prev.LocalDisplay))
	fmt.Fprintf(&b, `<p class="timezone-info description" id="rg-tz-dst-summary">%s</p></td></tr>`, html.EscapeString(prev.TZSummary))

	// 10. Date Format
	datePresets := []struct {
		Fmt  string
		Code string
	}{
		{"January 2, 2006", "F j, Y"},
		{"2006-01-02", "Y-m-d"},
		{"01/02/2006", "m/d/Y"},
		{"02/01/2006", "d/m/Y"},
	}
	loc, locErr := ResolveAdminLocation(gen.Timezone)
	if locErr != nil || loc == nil {
		loc = time.UTC
	}
	locNow := now.In(loc)
	matchedDatePreset := false
	for _, dp := range datePresets {
		if gen.DateFormat == dp.Fmt || gen.DateFormat == dp.Code {
			matchedDatePreset = true
			break
		}
	}
	b.WriteString(`<tr><th scope="row">Date Format</th><td><fieldset><legend class="screen-reader-text"><span>Date Format</span></legend>`)
	for idx, dp := range datePresets {
		chk := ""
		if gen.DateFormat == dp.Fmt || gen.DateFormat == dp.Code {
			chk = " checked"
		}
		id := fmt.Sprintf("date_format_preset_%d", idx)
		fmt.Fprintf(&b, `<label for="%s"><input type="radio" id="%s" name="date_format" value="%s" data-rg-date-format-radio="true"%s> <span class="date-time-text format-i18n">%s</span><code>%s</code></label><br>`,
			id, id, html.EscapeString(dp.Fmt), chk, html.EscapeString(locNow.Format(dp.Fmt)), html.EscapeString(dp.Code))
	}
	customDateChk := ""
	if !matchedDatePreset {
		customDateChk = " checked"
	}
	fmt.Fprintf(&b, `<label for="date_format_custom_radio"><input type="radio" id="date_format_custom_radio" name="date_format" value="__custom__" data-rg-date-format-radio="true"%s> <span class="date-time-text date-time-custom-text">Custom:<span class="screen-reader-text"> enter a custom date format in the following field</span></span></label> `, customDateChk)
	fmt.Fprintf(&b, `<label for="date_format_custom" class="screen-reader-text">Custom date format:</label><input type="text" name="date_format_custom" id="date_format_custom" value="%s" class="small-text"><br>`,
		html.EscapeString(gen.DateFormat))
	fmt.Fprintf(&b, `<p><strong>Preview:</strong> <span class="example" id="rg-date-format-preview">%s</span></p></fieldset></td></tr>`,
		html.EscapeString(prev.DatePreview))

	// 11. Time Format
	timePresets := []struct {
		Fmt  string
		Code string
	}{
		{"3:04 pm", "g:i a"},
		{"3:04 PM", "g:i A"},
		{"15:04", "H:i"},
	}
	matchedTimePreset := false
	for _, tp := range timePresets {
		if gen.TimeFormat == tp.Fmt || gen.TimeFormat == tp.Code {
			matchedTimePreset = true
			break
		}
	}
	b.WriteString(`<tr><th scope="row">Time Format</th><td><fieldset><legend class="screen-reader-text"><span>Time Format</span></legend>`)
	for idx, tp := range timePresets {
		chk := ""
		if gen.TimeFormat == tp.Fmt || gen.TimeFormat == tp.Code {
			chk = " checked"
		}
		id := fmt.Sprintf("time_format_preset_%d", idx)
		fmt.Fprintf(&b, `<label for="%s"><input type="radio" id="%s" name="time_format" value="%s" data-rg-time-format-radio="true"%s> <span class="date-time-text format-i18n">%s</span><code>%s</code></label><br>`,
			id, id, html.EscapeString(tp.Fmt), chk, html.EscapeString(locNow.Format(tp.Fmt)), html.EscapeString(tp.Code))
	}
	customTimeChk := ""
	if !matchedTimePreset {
		customTimeChk = " checked"
	}
	fmt.Fprintf(&b, `<label for="time_format_custom_radio"><input type="radio" id="time_format_custom_radio" name="time_format" value="__custom__" data-rg-time-format-radio="true"%s> <span class="date-time-text date-time-custom-text">Custom:<span class="screen-reader-text"> enter a custom time format in the following field</span></span></label> `, customTimeChk)
	fmt.Fprintf(&b, `<label for="time_format_custom" class="screen-reader-text">Custom time format:</label><input type="text" name="time_format_custom" id="time_format_custom" value="%s" class="small-text"><br>`,
		html.EscapeString(gen.TimeFormat))
	fmt.Fprintf(&b, `<p><strong>Preview:</strong> <span class="example" id="rg-time-format-preview">%s</span></p>`,
		html.EscapeString(prev.TimePreview))
	b.WriteString(`<p class="date-time-doc">Supports both WordPress tokens (<code>F j, Y</code>, <code>Y-m-d</code>, <code>g:i a</code>, <code>H:i</code>) and Go reference layouts (<code>2006-01-02</code>, <code>15:04</code>).</p></fieldset></td></tr>`)

	// 12. Week Starts On
	weekdays := []string{"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"}
	b.WriteString(`<tr><th scope="row"><label for="start_of_week">Week Starts On</label></th><td><select name="start_of_week" id="start_of_week">`)
	for dayIdx, dayName := range weekdays {
		sel := ""
		if gen.StartOfWeek == dayIdx {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%d"%s>%s</option>`, dayIdx, sel, dayName)
	}
	b.WriteString(`</select></td></tr>`)

	// 13. Maintenance Mode
	maintChk := ""
	if gen.MaintenanceMode {
		maintChk = " checked"
	}
	b.WriteString(`<tr><th scope="row">Maintenance Mode</th><td><fieldset><legend class="screen-reader-text"><span>Maintenance Mode</span></legend>`)
	fmt.Fprintf(&b, `<label for="maintenance_mode"><input name="maintenance_mode" type="checkbox" id="maintenance_mode" value="1"%s> Display a 503 maintenance notice to unauthenticated public visitors</label></fieldset></td></tr>`, maintChk)

	b.WriteString(`</tbody></table><p class="submit"><button type="submit" id="submit" class="button button-primary">Save Changes</button></p></form>`)

	// Sibling <dialog> for Site Icon selection (placed outside <form> so <form method="dialog"> is never nested!)
	if !p.cfg.DisableCMS {
		b.WriteString(`<dialog id="rg-site-icon-modal" class="rg-wp-modal" closedby="any" aria-labelledby="rg-site-icon-modal-title">`)
		b.WriteString(`<div class="rg-wp-modal-header"><h2 id="rg-site-icon-modal-title">Select a Site Icon</h2><form method="dialog"><button type="submit" class="button-link rg-modal-close" aria-label="Close Site Icon dialog">&times;</button></form></div>`)
		b.WriteString(`<div class="rg-wp-modal-body">`)
		if len(imageAssets) == 0 {
			fmt.Fprintf(&b, `<p>No images uploaded yet. <a href="%s/media">Upload a square image in the Media Library</a> first, then select it here.</p>`, html.EscapeString(p.prefix))
		} else {
			b.WriteString(`<p class="description">Choose an image from your Media Library to serve as your browser favicon and mobile app icon:</p><div class="rg-site-icon-picker-grid">`)
			for _, img := range imageAssets {
				lbl := firstNonEmpty(img.Title, img.Filename)
				fmt.Fprintf(&b, `<button type="button" class="rg-site-icon-choice" data-rg-pick-site-icon="%s" data-rg-pick-site-icon-url="%s" data-rg-pick-site-icon-alt="%s"><img src="%s" alt="%s" width="72" height="72" loading="lazy"><span>%s</span></button>`,
					html.EscapeString(img.ID), html.EscapeString(img.URL), html.EscapeString(firstNonEmpty(img.AltText, lbl)),
					html.EscapeString(img.URL), html.EscapeString(firstNonEmpty(img.AltText, lbl)), html.EscapeString(truncateRunes(lbl, 24)))
			}
			b.WriteString(`</div>`)
		}
		b.WriteString(`</div><div class="rg-wp-modal-footer"><form method="dialog"><button type="submit" class="button">Close</button></form></div></dialog>`)
	}

	return b.String()
}

func (p *Panel) renderWPMediaSettingsScreenHTML(tid string, groups []SettingsGroup, csrfToken string) string {
	md := p.GetMediaLibrarySettings(tid)
	chk := func(on bool) string {
		if on {
			return " checked"
		}
		return ""
	}

	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Media Settings</h1><hr class="wp-header-end">`)
	b.WriteString(renderV18SettingsNavTabs(p.prefix, "media", groups))

	fmt.Fprintf(&b, `<form method="post" action="%s/settings/media"><input type="hidden" name="_csrf" value="%s">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken))

	b.WriteString(`<h2 class="title">Image sizes</h2><p>The sizes listed below determine the maximum dimensions in pixels to use when adding an image to the Media Library.</p>`)
	b.WriteString(`<table class="form-table" role="presentation"><tbody>`)

	// Thumbnail size
	b.WriteString(`<tr><th scope="row">Thumbnail size</th><td><fieldset><legend class="screen-reader-text"><span>Thumbnail size</span></legend>`)
	fmt.Fprintf(&b, `<label for="thumbnail_size_w">Width</label> <input name="thumbnail_size_w" type="number" step="1" min="0" id="thumbnail_size_w" value="%d" class="small-text"> `, md.ThumbnailWidth)
	fmt.Fprintf(&b, `<label for="thumbnail_size_h">Height</label> <input name="thumbnail_size_h" type="number" step="1" min="0" id="thumbnail_size_h" value="%d" class="small-text"><br>`, md.ThumbnailHeight)
	fmt.Fprintf(&b, `<input name="thumbnail_crop" type="checkbox" id="thumbnail_crop" value="1"%s> <label for="thumbnail_crop">Crop thumbnail to exact dimensions (normally thumbnails are proportional)</label></fieldset></td></tr>`,
		chk(md.ThumbnailCrop))

	// Medium size
	b.WriteString(`<tr><th scope="row">Medium size</th><td><fieldset><legend class="screen-reader-text"><span>Medium size</span></legend>`)
	fmt.Fprintf(&b, `<label for="medium_size_w">Max Width</label> <input name="medium_size_w" type="number" step="1" min="0" id="medium_size_w" value="%d" class="small-text"> `, md.MediumMaxWidth)
	fmt.Fprintf(&b, `<label for="medium_size_h">Max Height</label> <input name="medium_size_h" type="number" step="1" min="0" id="medium_size_h" value="%d" class="small-text"></fieldset></td></tr>`, md.MediumMaxHeight)

	// Large size
	b.WriteString(`<tr><th scope="row">Large size</th><td><fieldset><legend class="screen-reader-text"><span>Large size</span></legend>`)
	fmt.Fprintf(&b, `<label for="large_size_w">Max Width</label> <input name="large_size_w" type="number" step="1" min="0" id="large_size_w" value="%d" class="small-text"> `, md.LargeMaxWidth)
	fmt.Fprintf(&b, `<label for="large_size_h">Max Height</label> <input name="large_size_h" type="number" step="1" min="0" id="large_size_h" value="%d" class="small-text"></fieldset></td></tr>`, md.LargeMaxHeight)

	b.WriteString(`</tbody></table>`)

	// Uploading Files
	b.WriteString(`<h2 class="title">Uploading Files</h2><table class="form-table" role="presentation"><tbody>`)
	b.WriteString(`<tr><th scope="row" class="th-full"><fieldset><legend class="screen-reader-text"><span>Uploading Files</span></legend>`)
	fmt.Fprintf(&b, `<label for="uploads_use_yearmonth_folders"><input name="uploads_use_yearmonth_folders" type="checkbox" id="uploads_use_yearmonth_folders" value="1"%s> Organize my uploads into month- and year-based folders</label><br>`,
		chk(md.UploadsUseYearMonthFolder))
	fmt.Fprintf(&b, `<label for="require_alt_text_warning"><input name="require_alt_text_warning" type="checkbox" id="require_alt_text_warning" value="1"%s> Flag images missing Alt Text in Site Health &amp; Media Library</label></fieldset></th></tr>`,
		chk(md.RequireAltTextWarning))
	b.WriteString(`</tbody></table>`)

	b.WriteString(`<p class="submit"><button type="submit" id="submit" class="button button-primary">Save Changes</button></p></form>`)
	return b.String()
}

// ============================================================================
// 2. Taxonomies Inline Quick Edit, Popular Cloud & Hierarchy UI (edit-tags.php)
// ============================================================================

func (p *Panel) renderTaxonomiesV19Body(
	tid string,
	specs []TaxonomySpec,
	activeTaxonomy string,
	search string,
	prefillParent string,
	terms []Term,
	usageCounts map[string]int,
	editTerm *Term,
	csrfToken string,
	metaBoxesHTML ...string,
) string {
	var activeSpec TaxonomySpec
	for _, sp := range specs {
		if sp.Slug == activeTaxonomy {
			activeSpec = sp
			break
		}
	}
	if activeSpec.Slug == "" && len(specs) > 0 {
		activeSpec = specs[0]
		activeTaxonomy = activeSpec.Slug
	}
	sing := singularName(activeSpec.SingularTitle, activeSpec.Title)
	if activeSpec.Slug == "category" {
		sing = "Category"
	} else if activeSpec.Slug == "tag" {
		sing = "Tag"
	}
	rewriteBase := activeSpec.RewriteSlug
	if rewriteBase == "" {
		rewriteBase = activeSpec.Slug
	}

	orderedAll := HierarchicalTermsOrdered(terms, activeTaxonomy, activeSpec.Hierarchical)
	needle := strings.ToLower(strings.TrimSpace(search))
	var filtered []OrderedTermRow
	for _, row := range orderedAll {
		if needle == "" ||
			strings.Contains(strings.ToLower(row.Term.Name), needle) ||
			strings.Contains(strings.ToLower(row.Term.Slug), needle) ||
			strings.Contains(strings.ToLower(row.Term.Description), needle) {
			filtered = append(filtered, row)
		}
	}

	defCatSlug, _ := p.DefaultCategoryTermForTenant(tid)

	var b strings.Builder
	fmt.Fprintf(&b, `<h1 class="wp-heading-inline">%s</h1>`, html.EscapeString(activeSpec.Title))
	if needle != "" {
		fmt.Fprintf(&b, `<span class="subtitle">Search results for: <strong>%s</strong></span>`, html.EscapeString(search))
	}
	b.WriteString(`<hr class="wp-header-end">`)

	// Taxonomy switcher sub-tabs when custom taxonomies are also registered
	if len(specs) > 1 {
		b.WriteString(`<ul class="subsubsub">`)
		for idx, sp := range specs {
			if idx > 0 {
				b.WriteString(` | </li>`)
			}
			cls := ""
			if sp.Slug == activeTaxonomy {
				cls = ` class="current" aria-current="page"`
			}
			fmt.Fprintf(&b, `<li><a href="%s/taxonomies?taxonomy=%s"%s>%s</a>`,
				html.EscapeString(p.prefix), url.QueryEscape(sp.Slug), cls, html.EscapeString(sp.Title))
		}
		b.WriteString(`</li></ul>`)
	}

	// Semantic <search> box
	fmt.Fprintf(&b, `<search><form method="get" action="%s/taxonomies"><input type="hidden" name="taxonomy" value="%s"><p class="search-box">`,
		html.EscapeString(p.prefix), html.EscapeString(activeTaxonomy))
	fmt.Fprintf(&b, `<label class="screen-reader-text" for="tag-search-input">Search %s:</label>`, html.EscapeString(activeSpec.Title))
	fmt.Fprintf(&b, `<input type="search" id="tag-search-input" name="q" value="%s">`, html.EscapeString(search))
	fmt.Fprintf(&b, `<button type="submit" id="search-submit" class="button">Search %s</button></p></form></search>`, html.EscapeString(activeSpec.Title))

	// #col-container (35% #col-left Popular Cloud + Add/Edit form | 65% #col-right .wp-list-table)
	b.WriteString(`<div id="col-container" class="wp-clearfix"><div id="col-left"><div class="col-wrap">`)

	// Popular Tags Cloud on non-hierarchical taxonomies (WordPress edit-tags.php parity)
	if !activeSpec.Hierarchical && editTerm == nil {
		pop := PopularTerms(terms, activeTaxonomy, usageCounts, 45)
		if len(pop) > 0 {
			fmt.Fprintf(&b, `<div class="tagcloud"><h2>Popular %s</h2><ul class="wp-tag-cloud" role="list">`, html.EscapeString(activeSpec.Title))
			for _, pt := range pop {
				editHref := fmt.Sprintf("%s/taxonomies?taxonomy=%s&edit=%s", p.prefix, url.QueryEscape(activeTaxonomy), url.QueryEscape(pt.Term.ID))
				fmt.Fprintf(&b, `<li><a href="%s" class="tag-cloud-link" data-scale="%d" aria-label="%s (%d items)">%s <span class="tag-link-count">(%d)</span></a></li>`,
					html.EscapeString(editHref), pt.ScaleTier, html.EscapeString(pt.Term.Name), pt.Count, html.EscapeString(pt.Term.Name), pt.Count)
			}
			b.WriteString(`</ul></div>`)
		}
	}

	b.WriteString(`<div class="form-wrap">`)
	if editTerm != nil {
		fmt.Fprintf(&b, `<h2>Edit %s</h2><form method="post" action="%s/taxonomies/%s/edit" data-rg-acf-form-scope="true">`,
			html.EscapeString(sing), html.EscapeString(p.prefix), url.PathEscape(editTerm.ID))
	} else {
		fmt.Fprintf(&b, `<h2>Add New %s</h2><form method="post" action="%s/taxonomies" data-rg-acf-form-scope="true">`,
			html.EscapeString(sing), html.EscapeString(p.prefix))
	}
	fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s"><input type="hidden" name="taxonomy" value="%s">`,
		html.EscapeString(csrfToken), html.EscapeString(activeTaxonomy))

	nameVal, slugVal, descVal, parentVal := "", "", "", strings.TrimSpace(prefillParent)
	orderVal := 0
	if editTerm != nil {
		nameVal = editTerm.Name
		slugVal = editTerm.Slug
		descVal = editTerm.Description
		parentVal = editTerm.ParentID
		orderVal = editTerm.Order
	}
	fmt.Fprintf(&b, `<div class="form-field form-required term-name-wrap"><label for="tag-name">Name</label><input id="tag-name" type="text" name="name" value="%s" required><p>The name is how it appears on your site.</p></div>`,
		html.EscapeString(nameVal))
	fmt.Fprintf(&b, `<div class="form-field term-slug-wrap"><label for="tag-slug">Slug</label><input id="tag-slug" type="text" name="slug" value="%s"><p>The &#8220;slug&#8221; is the URL-friendly version of the name. It is usually all lowercase and contains only letters, numbers, and hyphens.</p></div>`,
		html.EscapeString(slugVal))

	if activeSpec.Hierarchical {
		fmt.Fprintf(&b, `<div class="form-field term-parent-wrap"><label for="parent">Parent %s</label><select id="parent" name="parent_id"><option value="">None</option>`,
			html.EscapeString(sing))
		for _, candRow := range orderedAll {
			cand := candRow.Term
			if editTerm != nil && cand.ID == editTerm.ID {
				continue
			}
			sel := ""
			if cand.ID == parentVal {
				sel = " selected"
			}
			indent := strings.Repeat("&mdash; ", candRow.Depth)
			fmt.Fprintf(&b, `<option value="%s"%s>%s%s</option>`, html.EscapeString(cand.ID), sel, indent, html.EscapeString(cand.Name))
		}
		b.WriteString(`</select><p>Categories, unlike tags, can have a hierarchy. You might have a Jazz category, and under that have children categories for Bebop and Big Band. Totally optional.</p></div>`)
	}
	if activeSpec.SortableTerms {
		fmt.Fprintf(&b, `<div class="form-field"><label for="tag-order">Term Order</label><input id="tag-order" type="number" class="small-text" name="order" value="%d"></div>`, orderVal)
	}
	fmt.Fprintf(&b, `<div class="form-field term-description-wrap"><label for="tag-description">Description</label><textarea id="tag-description" name="description" rows="5">%s</textarea><p>The description is not prominent by default; however, some themes may show it.</p></div>`,
		html.EscapeString(descVal))

	if len(metaBoxesHTML) > 0 && metaBoxesHTML[0] != "" {
		b.WriteString(`<div class="metabox-holder rg-universal-metaboxes">`)
		b.WriteString(metaBoxesHTML[0])
		b.WriteString(`</div>`)
	}
	btnLbl := "Add New " + sing
	cancelHTML := ""
	if editTerm != nil {
		btnLbl = "Update"
		cancelHTML = fmt.Sprintf(` <a class="button" href="%s/taxonomies?taxonomy=%s">Cancel</a>`, html.EscapeString(p.prefix), url.QueryEscape(activeTaxonomy))
	}
	fmt.Fprintf(&b, `<p class="submit"><button type="submit" class="button button-primary">%s</button>%s</p></form></div></div></div>`,
		html.EscapeString(btnLbl), cancelHTML)

	// Right 65% column (#col-right) — standalone bulk form + non-nested row/quick-edit forms
	b.WriteString(`<div id="col-right"><div class="col-wrap">`)
	b.WriteString(`<div class="tablenav top">`)
	fmt.Fprintf(&b, `<form id="rg-tax-bulk-form" method="post" action="%s/taxonomies/bulk-delete" class="actions bulkactions"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="taxonomy" value="%s">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(activeTaxonomy))
	b.WriteString(`<label for="bulk-action-selector-top" class="screen-reader-text">Select bulk action</label><select id="bulk-action-selector-top" name="action"><option value="">Bulk actions</option><option value="delete">Delete</option></select><button type="submit" id="doaction" class="button action">Apply</button></form>`)
	fmt.Fprintf(&b, `<div class="tablenav-pages one-page"><span class="displaying-num">%d items</span></div></div>`, len(filtered))

	taxBaseHref := fmt.Sprintf("%s/taxonomies?taxonomy=%s", html.EscapeString(p.prefix), url.QueryEscape(activeTaxonomy))
	b.WriteString(`<table class="wp-list-table widefat fixed striped table-view-list tags"><caption class="screen-reader-text">` + html.EscapeString(activeSpec.Title) + ` list</caption><thead><tr>`)
	b.WriteString(`<td id="cb" class="manage-column column-cb check-column"><input type="checkbox" data-rg-select-all=".rg-tax-check" aria-label="Select all"></td>`)
	fmt.Fprintf(&b, `<th scope="col" id="name" class="manage-column column-name column-primary sortable asc"><a href="%s"><span>Name</span><span class="sorting-indicators" aria-hidden="true"><span class="sorting-indicator asc">▲</span><span class="sorting-indicator desc">▼</span></span></a></th>`, taxBaseHref)
	fmt.Fprintf(&b, `<th scope="col" id="description" class="manage-column column-description sortable desc"><a href="%s"><span>Description</span><span class="sorting-indicators" aria-hidden="true"><span class="sorting-indicator asc">▲</span><span class="sorting-indicator desc">▼</span></span></a></th>`, taxBaseHref)
	fmt.Fprintf(&b, `<th scope="col" id="slug" class="manage-column column-slug sortable desc"><a href="%s"><span>Slug</span><span class="sorting-indicators" aria-hidden="true"><span class="sorting-indicator asc">▲</span><span class="sorting-indicator desc">▼</span></span></a></th>`, taxBaseHref)
	fmt.Fprintf(&b, `<th scope="col" id="posts" class="manage-column column-posts num sortable desc"><a href="%s"><span>Count</span><span class="sorting-indicators" aria-hidden="true"><span class="sorting-indicator asc">▲</span><span class="sorting-indicator desc">▼</span></span></a></th>`, taxBaseHref)
	b.WriteString(`</tr></thead><tbody id="the-list">`)

	if len(filtered) == 0 {
		fmt.Fprintf(&b, `<tr class="no-items"><td class="colspanchange" colspan="5">No %s found.</td></tr>`, html.EscapeString(strings.ToLower(activeSpec.Title)))
	}

	for _, row := range filtered {
		tm := row.Term
		isDefaultCat := p.IsProtectedDefaultCategory(tid, tm)
		pfx := strings.Repeat("&mdash; ", row.Depth)
		editHref := fmt.Sprintf("%s/taxonomies?taxonomy=%s&edit=%s", p.prefix, url.QueryEscape(activeTaxonomy), url.QueryEscape(tm.ID))
		childHref := fmt.Sprintf("%s/taxonomies?taxonomy=%s&parent=%s", p.prefix, url.QueryEscape(activeTaxonomy), url.QueryEscape(tm.ID))
		viewHref := fmt.Sprintf("/%s/%s", url.PathEscape(rewriteBase), url.PathEscape(tm.Slug))
		qeRowID := "qe-tax-" + Slugify(tm.ID)

		desc := html.EscapeString(tm.Description)
		if desc == "" {
			desc = `<span aria-hidden="true">&#8212;</span><span class="screen-reader-text">No description</span>`
		}

		fmt.Fprintf(&b, `<tr id="tag-%s" class="level-%d">`, html.EscapeString(tm.ID), row.Depth)
		if isDefaultCat {
			b.WriteString(`<th scope="row" class="check-column"></th>`)
		} else {
			fmt.Fprintf(&b, `<th scope="row" class="check-column"><input type="checkbox" form="rg-tax-bulk-form" class="rg-tax-check" name="ids" value="%s" aria-label="Select %s"></th>`,
				html.EscapeString(tm.ID), html.EscapeString(tm.Name))
		}

		defBadge := ""
		if isDefaultCat {
			defBadge = ` <span class="post-state">&mdash; Default</span>`
		}
		fmt.Fprintf(&b, `<td class="name column-name has-row-actions column-primary" data-colname="Name"><strong><a class="row-title" href="%s">%s%s</a>%s</strong>`,
			html.EscapeString(editHref), pfx, html.EscapeString(tm.Name), defBadge)

		b.WriteString(`<div class="row-actions">`)
		fmt.Fprintf(&b, `<span class="edit"><a href="%s" aria-label="Edit &#8220;%s&#8221;">Edit</a> | </span>`,
			html.EscapeString(editHref), html.EscapeString(tm.Name))
		fmt.Fprintf(&b, `<span class="inline hide-if-no-js"><button type="button" class="button-link editinline" data-rg-quick-edit-toggle="%s" aria-expanded="false" aria-controls="%s">Quick&nbsp;Edit</button> | </span>`,
			html.EscapeString(qeRowID), html.EscapeString(qeRowID))
		if activeSpec.Hierarchical {
			fmt.Fprintf(&b, `<span class="inline"><a href="%s">+ Add Child</a> | </span>`, html.EscapeString(childHref))
		}
		if !isDefaultCat {
			fmt.Fprintf(&b, `<span class="delete"><form method="post" action="%s/taxonomies/%s/delete" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="taxonomy" value="%s"><button type="submit" class="button-link button-link-delete">Delete</button></form> | </span>`,
				html.EscapeString(p.prefix), url.PathEscape(tm.ID), html.EscapeString(csrfToken), html.EscapeString(activeTaxonomy))
		}
		fmt.Fprintf(&b, `<span class="view"><a href="%s">View</a></span>`, html.EscapeString(viewHref))
		b.WriteString(`</div><button type="button" class="toggle-row"><span class="screen-reader-text">Show more details</span></button></td>`)

		fmt.Fprintf(&b, `<td class="description column-description" data-colname="Description">%s</td>`, desc)
		fmt.Fprintf(&b, `<td class="slug column-slug" data-colname="Slug">%s</td>`, html.EscapeString(tm.Slug))
		fmt.Fprintf(&b, `<td class="posts column-posts" data-colname="Count"><a href="%s/cms/post?term=%s">%d</a></td>`,
			html.EscapeString(p.prefix), url.QueryEscape(tm.ID), usageCounts[tm.ID])
		b.WriteString(`</tr>`)

		// Inline Quick Edit Row (tr#qe-tax-{id}.inline-edit-row)
		fmt.Fprintf(&b, `<tr id="%s" class="inline-edit-row inline-edit-tax" data-parent-row="tag-%s" hidden><td colspan="5" class="colspanchange">`,
			html.EscapeString(qeRowID), html.EscapeString(tm.ID))
		fmt.Fprintf(&b, `<form method="post" action="%s/taxonomies/%s/quick-edit" class="rg-tax-qe-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="taxonomy" value="%s">`,
			html.EscapeString(p.prefix), url.PathEscape(tm.ID), html.EscapeString(csrfToken), html.EscapeString(activeTaxonomy))
		b.WriteString(`<fieldset><legend class="inline-edit-legend">Quick Edit</legend><div class="inline-edit-col">`)
		fmt.Fprintf(&b, `<label><span class="title">Name</span><span class="input-text-wrap"><input type="text" name="name" class="ptitle" value="%s" required></span></label>`,
			html.EscapeString(tm.Name))
		fmt.Fprintf(&b, `<label><span class="title">Slug</span><span class="input-text-wrap"><input type="text" name="slug" class="ptitle" value="%s"></span></label>`,
			html.EscapeString(tm.Slug))
		b.WriteString(`</div></fieldset>`)
		fmt.Fprintf(&b, `<div class="submit inline-edit-save"><button type="submit" class="button button-primary save">Update %s</button> <button type="button" class="button cancel" data-rg-quick-edit-cancel="%s">Cancel</button></div>`,
			html.EscapeString(sing), html.EscapeString(qeRowID))
		b.WriteString(`</form></td></tr>`)
	}

	b.WriteString(`</tbody><tfoot><tr><td class="manage-column column-cb check-column"><input type="checkbox" data-rg-select-all=".rg-tax-check" aria-label="Select all"></td><th scope="col" class="manage-column column-name column-primary">Name</th><th scope="col" class="manage-column column-description">Description</th><th scope="col" class="manage-column column-slug">Slug</th><th scope="col" class="manage-column column-posts num">Count</th></tr></tfoot></table>`)

	// Bottom .tablenav
	b.WriteString(`<div class="tablenav bottom"><div class="actions bulkactions">`)
	b.WriteString(`<label for="bulk-action-selector-bottom" class="screen-reader-text">Select bulk action</label><select id="bulk-action-selector-bottom" name="action2" form="rg-tax-bulk-form"><option value="">Bulk actions</option><option value="delete">Delete</option></select><button type="submit" id="doaction2" form="rg-tax-bulk-form" class="button action">Apply</button></div>`)
	fmt.Fprintf(&b, `<div class="tablenav-pages one-page"><span class="displaying-num">%d items</span></div></div>`, len(filtered))

	if activeSpec.Slug == "category" {
		fmt.Fprintf(&b, `<div class="form-wrap edit-term-notes"><p>Deleting a category does not delete the posts in that category. Instead, posts that were only assigned to the deleted category are set to the default category <strong>%s</strong>. The default category cannot be deleted.</p></div>`,
			html.EscapeString(defCatSlug))
	} else {
		fmt.Fprintf(&b, `<div class="form-wrap edit-term-notes"><p>Deleting a %s does not delete the posts assigned to it.</p></div>`,
			html.EscapeString(strings.ToLower(sing)))
	}

	b.WriteString(`</div></div></div>`)
	return b.String()
}

// ============================================================================
// 3. Dashboard At-a-Glance & Activity Live Moderation Helpers (index.php)
// ============================================================================

func renderDashboardAtAGlanceV19HTML(prefix string, d dashboardV5Data) string {
	postsTotal := d.PostCounts.Published
	if postsTotal == 0 {
		postsTotal = d.PostCounts.All
	}
	pagesTotal := d.PageCounts.Published
	if pagesTotal == 0 {
		pagesTotal = d.PageCounts.All
	}
	cmtsTotal := d.CommentCounts.All
	cmtsPending := d.CommentCounts.Pending
	postWord := "Posts"
	if postsTotal == 1 {
		postWord = "Post"
	}
	pageWord := "Pages"
	if pagesTotal == 1 {
		pageWord = "Page"
	}
	cmtWord := "Comments"
	if cmtsTotal == 1 {
		cmtWord = "Comment"
	}
	modWord := "Comments in moderation"
	if cmtsPending == 1 {
		modWord = "Comment in moderation"
	}

	var b strings.Builder
	b.WriteString(`<div id="dashboard_right_now" class="postbox">`)
	b.WriteString(renderPostboxHeader("At a Glance"))
	b.WriteString(`<div class="inside"><div class="main"><ul class="rg-glance-grid">`)
	fmt.Fprintf(&b, `<li class="post-count">%s <a href="%s/cms/post">%d %s</a></li>`, wpMenuSVG("post"), html.EscapeString(prefix), postsTotal, postWord)
	fmt.Fprintf(&b, `<li class="page-count">%s <a href="%s/cms/page">%d %s</a></li>`, wpMenuSVG("page"), html.EscapeString(prefix), pagesTotal, pageWord)
	fmt.Fprintf(&b, `<li class="comment-count">%s <a href="%s/comments">%d %s</a></li>`, wpMenuSVG("comments"), html.EscapeString(prefix), cmtsTotal, cmtWord)
	fmt.Fprintf(&b, `<li class="comment-mod-count">%s <a href="%s/comments?status=pending">%d %s</a></li>`, wpMenuSVG("comments"), html.EscapeString(prefix), cmtsPending, modWord)
	b.WriteString(`</ul>`)

	themeTitle := d.ActiveTheme.Title
	if themeTitle == "" {
		themeTitle = "Default Editorial"
	}
	fmt.Fprintf(&b, `<p id="wp-version-message" class="rg-glance-footer">RawGo Admin running <a href="%s/themes">%s</a> theme.</p>`,
		html.EscapeString(prefix), html.EscapeString(themeTitle))

	if d.DiscourageSearchEngines {
		if d.CanManageOptions {
			fmt.Fprintf(&b, `<p class="search-engines-info"><a href="%s/settings?group=reading">Search engines are discouraged</a></p>`,
				html.EscapeString(prefix))
		} else {
			b.WriteString(`<p class="search-engines-info">Search engines are discouraged</p>`)
		}
	}
	b.WriteString(`</div></div></div>`)
	return b.String()
}

func renderDashboardActivityV19HTML(prefix, csrfToken string, d dashboardV5Data) string {
	loc, err := ResolveAdminLocation(d.Timezone)
	if err != nil || loc == nil {
		loc = time.UTC
	}

	var b strings.Builder
	b.WriteString(`<div id="dashboard_activity" class="postbox">`)
	b.WriteString(renderPostboxHeader("Activity"))
	b.WriteString(`<div class="inside">`)

	hasAnyActivity := false
	if len(d.ScheduledSoon) > 0 {
		hasAnyActivity = true
		b.WriteString(`<div id="future-posts" class="activity-block"><h3>Publishing Soon</h3><ul>`)
		for _, it := range d.ScheduledSoon {
			ts := ""
			if it.PublishAt != nil {
				ts = it.PublishAt.In(loc).Format("Jan 2, 2006, 15:04")
			}
			fmt.Fprintf(&b, `<li><span>%s</span> <a href="%s/cms/%s/%s">%s</a></li>`,
				html.EscapeString(ts), html.EscapeString(prefix), url.PathEscape(it.Type), url.PathEscape(it.ID), html.EscapeString(it.Title))
		}
		b.WriteString(`</ul></div>`)
	}

	if len(d.RecentPublished) > 0 {
		hasAnyActivity = true
		b.WriteString(`<div id="published-posts" class="activity-block"><h3>Recently Published</h3><ul>`)
		for _, it := range d.RecentPublished {
			tVal := it.UpdatedAt
			if it.PublishedAt != nil {
				tVal = *it.PublishedAt
			}
			ts := tVal.In(loc).Format("Jan 2, 15:04")
			fmt.Fprintf(&b, `<li><span>%s</span> <a href="%s/cms/%s/%s">%s</a></li>`,
				html.EscapeString(ts), html.EscapeString(prefix), url.PathEscape(it.Type), url.PathEscape(it.ID), html.EscapeString(it.Title))
		}
		b.WriteString(`</ul></div>`)
	}

	if len(d.RecentComments) > 0 {
		hasAnyActivity = true
		b.WriteString(`<div id="latest-comments" class="activity-block table-view-list"><h3>Recent Comments</h3><div id="the-comment-list">`)
		for _, c := range d.RecentComments {
			cls := "comment-item"
			pendingTag := ""
			if c.Status == "pending" {
				cls += " unapproved"
				pendingTag = ` <span class="approve">[Pending]</span>`
			}
			replyPanelID := "dash-reply-" + Slugify(c.ID)

			fmt.Fprintf(&b, `<div id="dashboard-comment-%s" class="%s"><div class="comment-avatar">%s</div><div class="dashboard-comment-wrap has-row-actions">`,
				html.EscapeString(c.ID), cls, wpMenuSVG("avatar"))
			fmt.Fprintf(&b, `<p class="comment-meta">From <cite class="comment-author">%s</cite> on <a href="%s/cms/%s/%s">%s</a> <a class="comment-link" href="/posts/%s#comment-%s" aria-label="View comment on %s">#</a>%s</p>`,
				html.EscapeString(c.AuthorName), html.EscapeString(prefix), url.PathEscape(c.ContentType), url.PathEscape(c.ContentID),
				html.EscapeString(c.ContentTitle), url.PathEscape(c.ContentSlug), url.QueryEscape(c.ID), html.EscapeString(c.ContentTitle), pendingTag)
			fmt.Fprintf(&b, `<blockquote class="comment-excerpt"><p>%s</p></blockquote>`, html.EscapeString(truncateRunes(c.Body, 160)))

			if d.CanModerateCmts {
				b.WriteString(`<p class="row-actions">`)
				if c.Status != "approved" {
					fmt.Fprintf(&b, `<span class="approve"><form method="post" action="%s/comments/%s/moderate" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="action" value="approved"><input type="hidden" name="return_to" value="%s"><button type="submit" class="button-link">Approve</button></form></span> | `,
						html.EscapeString(prefix), url.PathEscape(c.ID), html.EscapeString(csrfToken), html.EscapeString(prefix))
				} else {
					fmt.Fprintf(&b, `<span class="unapprove"><form method="post" action="%s/comments/%s/moderate" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="action" value="pending"><input type="hidden" name="return_to" value="%s"><button type="submit" class="button-link">Unapprove</button></form></span> | `,
						html.EscapeString(prefix), url.PathEscape(c.ID), html.EscapeString(csrfToken), html.EscapeString(prefix))
				}
				fmt.Fprintf(&b, `<span class="reply hide-if-no-js"><button type="button" class="button-link" data-rg-quick-edit-toggle="%s" aria-expanded="false" aria-controls="%s">Reply</button> | </span>`,
					html.EscapeString(replyPanelID), html.EscapeString(replyPanelID))
				fmt.Fprintf(&b, `<span class="edit"><a href="%s/comments?edit=%s">Edit</a></span> | `,
					html.EscapeString(prefix), url.QueryEscape(c.ID))
				fmt.Fprintf(&b, `<span class="spam"><form method="post" action="%s/comments/%s/moderate" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="action" value="spam"><input type="hidden" name="return_to" value="%s"><button type="submit" class="button-link">Spam</button></form></span> | `,
					html.EscapeString(prefix), url.PathEscape(c.ID), html.EscapeString(csrfToken), html.EscapeString(prefix))
				fmt.Fprintf(&b, `<span class="trash"><form method="post" action="%s/comments/%s/moderate" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="action" value="trash"><input type="hidden" name="return_to" value="%s"><button type="submit" class="button-link">Trash</button></form></span>`,
					html.EscapeString(prefix), url.PathEscape(c.ID), html.EscapeString(csrfToken), html.EscapeString(prefix))
				b.WriteString(`</p>`)

				replyBtnText := "Submit Reply"
				if c.Status == "pending" {
					replyBtnText = "Approve and Reply"
				}
				fmt.Fprintf(&b, `<div id="%s" class="rg-dash-comment-reply" hidden><form method="post" action="%s/comments/%s/reply" class="rg-dash-reply-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="content_id" value="%s"><input type="hidden" name="return_to" value="%s">`,
					html.EscapeString(replyPanelID), html.EscapeString(prefix), url.PathEscape(c.ID),
					html.EscapeString(csrfToken), html.EscapeString(c.ContentID), html.EscapeString(prefix))
				fmt.Fprintf(&b, `<label for="dash-reply-body-%s" class="screen-reader-text">Reply to %s</label><textarea id="dash-reply-body-%s" name="body" rows="3" placeholder="Reply to %s&#8230;" required></textarea>`,
					html.EscapeString(c.ID), html.EscapeString(c.AuthorName), html.EscapeString(c.ID), html.EscapeString(c.AuthorName))
				fmt.Fprintf(&b, `<div class="rg-dash-reply-actions"><button type="submit" class="button button-primary button-small">%s</button> <button type="button" class="button button-small" data-rg-quick-edit-cancel="%s">Cancel</button></div></form></div>`,
					replyBtnText, html.EscapeString(replyPanelID))
			}
			b.WriteString(`</div></div>`)
		}
		b.WriteString(`</div>`)

		// Full 6-bucket status navigation links right inside #dashboard_activity
		b.WriteString(`<ul class="subsubsub">`)
		fmt.Fprintf(&b, `<li class="all"><a href="%s/comments">All <span class="count">(%d)</span></a> | </li>`, html.EscapeString(prefix), d.CommentCounts.All)
		fmt.Fprintf(&b, `<li class="mine"><a href="%s/comments?status=mine">Mine <span class="count">(%d)</span></a> | </li>`, html.EscapeString(prefix), d.CommentCounts.Mine)
		fmt.Fprintf(&b, `<li class="moderated"><a href="%s/comments?status=pending">Pending <span class="count">(%d)</span></a> | </li>`, html.EscapeString(prefix), d.CommentCounts.Pending)
		fmt.Fprintf(&b, `<li class="approved"><a href="%s/comments?status=approved">Approved <span class="count">(%d)</span></a> | </li>`, html.EscapeString(prefix), d.CommentCounts.Approved)
		fmt.Fprintf(&b, `<li class="spam"><a href="%s/comments?status=spam">Spam <span class="count">(%d)</span></a> | </li>`, html.EscapeString(prefix), d.CommentCounts.Spam)
		fmt.Fprintf(&b, `<li class="trash"><a href="%s/comments?status=trash">Trash <span class="count">(%d)</span></a></li>`, html.EscapeString(prefix), d.CommentCounts.Trash)
		b.WriteString(`</ul><div class="clear"></div></div>`)
	}

	if !hasAnyActivity {
		b.WriteString(`<div class="no-activity"><p>No activity yet! Publish a post or moderate comments to see live activity here.</p></div>`)
	}

	b.WriteString(`</div></div>`)
	return b.String()
}

// ============================================================================
// 4. V19 Route Dispatcher (General & Media Settings + Taxonomies Quick Edit)
// ============================================================================

func (p *Panel) serveV19HTMLRoutes(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken, flash, flashErr string) bool {
	if len(segs) == 0 {
		return false
	}
	ctx := r.Context()
	tid := effectiveTenantID(pr, true)

	// 1. Settings -> General & Media (GET /admin/settings?group=general|media, POST /admin/settings/general|media, /admin/options-general, /admin/options-media)
	targetGroup := ""
	if segs[0] == "options-general" {
		targetGroup = "general"
	} else if segs[0] == "options-media" && !p.cfg.DisableCMS {
		targetGroup = "media"
	} else if segs[0] == "settings" {
		if len(segs) == 1 && r.Method == http.MethodGet {
			g := Slugify(r.URL.Query().Get("group"))
			if g == "" || g == "general" {
				targetGroup = "general"
			} else if g == "media" && !p.cfg.DisableCMS {
				targetGroup = "media"
			}
		} else if len(segs) == 2 && r.Method == http.MethodPost {
			g := Slugify(segs[1])
			if g == "general" {
				targetGroup = "general"
			} else if g == "media" && !p.cfg.DisableCMS {
				targetGroup = "media"
			}
		}
	}

	if targetGroup != "" {
		if err := p.checkCapability(ctx, pr, "settings.view", "settings", "manage_options"); err != nil {
			writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
			return true
		}
		groups := p.SettingsGroupsOrdered()
		switch targetGroup {
		case "general":
			if r.Method == http.MethodPost {
				_ = r.ParseForm()
				cur := p.GetGeneralSettings(tid)
				dateFmt := strings.TrimSpace(r.FormValue("date_format"))
				if dateFmt == "__custom__" {
					dateFmt = strings.TrimSpace(r.FormValue("date_format_custom"))
				}
				if dateFmt == "" {
					dateFmt = cur.DateFormat
				}
				timeFmt := strings.TrimSpace(r.FormValue("time_format"))
				if timeFmt == "__custom__" {
					timeFmt = strings.TrimSpace(r.FormValue("time_format_custom"))
				}
				if timeFmt == "" {
					timeFmt = cur.TimeFormat
				}
				sow := cur.StartOfWeek
				if sowStr := strings.TrimSpace(r.FormValue("start_of_week")); sowStr != "" {
					if parsed, sErr := strconv.Atoi(sowStr); sErr == nil {
						sow = parsed
					}
				}
				role := strings.TrimSpace(r.FormValue("default_role"))
				if role == "" {
					role = cur.DefaultRole
				}
				lang := strings.TrimSpace(r.FormValue("site_language"))
				if lang == "" {
					lang = cur.SiteLanguage
				}
				tz := strings.TrimSpace(r.FormValue("timezone"))
				if tz == "" {
					tz = cur.Timezone
				}
				iconID := cur.SiteIconMediaID
				if _, hasIcon := r.Form["site_icon_media_id"]; hasIcon {
					iconID = strings.TrimSpace(r.FormValue("site_icon_media_id"))
				}
				tagline := cur.Tagline
				if _, hasTag := r.Form["tagline"]; hasTag {
					tagline = r.FormValue("tagline")
				}

				in := GeneralSettings{
					SiteTitle:        r.FormValue("site_title"),
					Tagline:          tagline,
					SiteIconMediaID:  iconID,
					SiteURL:          r.FormValue("site_url"),
					HomeURL:          r.FormValue("home_url"),
					AdminEmail:       r.FormValue("admin_email"),
					UsersCanRegister: r.FormValue("users_can_register") == "1" || r.FormValue("users_can_register") == "true" || r.FormValue("users_can_register") == "on",
					DefaultRole:      role,
					SiteLanguage:     lang,
					Timezone:         tz,
					DateFormat:       dateFmt,
					TimeFormat:       timeFmt,
					StartOfWeek:      sow,
					MaintenanceMode:  r.FormValue("maintenance_mode") == "1" || r.FormValue("maintenance_mode") == "true" || r.FormValue("maintenance_mode") == "on",
				}
				if _, err := p.SaveGeneralSettings(ctx, pr, in); err != nil {
					var verr *ValidationError
					if errors.As(err, &verr) {
						lctx := p.buildV5LayoutContext(r, pr, "settings:general", "General Settings", csrfToken, "", "Please fix the highlighted validation errors.")
						writeHTML(w, http.StatusUnprocessableEntity, renderShellHTML(lctx, p.renderWPGeneralSettingsScreenHTML(ctx, tid, groups, &in, verr, csrfToken)))
						return true
					}
					if errors.Is(err, ErrForbidden) {
						writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
						return true
					}
					http.Redirect(w, r, p.prefix+"/settings?group=general&err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
					return true
				}
				http.Redirect(w, r, p.prefix+"/settings?group=general&flash="+url.QueryEscape("Settings saved."), http.StatusSeeOther)
				return true
			}
			lctx := p.buildV5LayoutContext(r, pr, "settings:general", "General Settings", csrfToken, flash, flashErr)
			writeHTML(w, http.StatusOK, renderShellHTML(lctx, p.renderWPGeneralSettingsScreenHTML(ctx, tid, groups, nil, nil, csrfToken)))
			return true

		case "media":
			if r.Method == http.MethodPost {
				_ = r.ParseForm()
				tw, _ := strconv.Atoi(r.FormValue("thumbnail_size_w"))
				th, _ := strconv.Atoi(r.FormValue("thumbnail_size_h"))
				mw, _ := strconv.Atoi(r.FormValue("medium_size_w"))
				mh, _ := strconv.Atoi(r.FormValue("medium_size_h"))
				lw, _ := strconv.Atoi(r.FormValue("large_size_w"))
				lh, _ := strconv.Atoi(r.FormValue("large_size_h"))
				_, err := p.SaveMediaLibrarySettings(ctx, pr, MediaLibrarySettings{
					ThumbnailWidth:            tw,
					ThumbnailHeight:           th,
					ThumbnailCrop:             r.FormValue("thumbnail_crop") != "",
					MediumMaxWidth:            mw,
					MediumMaxHeight:           mh,
					LargeMaxWidth:             lw,
					LargeMaxHeight:            lh,
					UploadsUseYearMonthFolder: r.FormValue("uploads_use_yearmonth_folders") != "",
					RequireAltTextWarning:     r.FormValue("require_alt_text_warning") != "",
				})
				if err != nil {
					if errors.Is(err, ErrForbidden) {
						writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
						return true
					}
					http.Redirect(w, r, p.prefix+"/settings?group=media&err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
					return true
				}
				http.Redirect(w, r, p.prefix+"/settings?group=media&flash="+url.QueryEscape("Settings saved."), http.StatusSeeOther)
				return true
			}
			lctx := p.buildV5LayoutContext(r, pr, "settings:media", "Media Settings", csrfToken, flash, flashErr)
			writeHTML(w, http.StatusOK, renderShellHTML(lctx, p.renderWPMediaSettingsScreenHTML(tid, groups, csrfToken)))
			return true
		}
	}

	// 2. Taxonomies Inline Quick Edit, Popular Cloud & Default Category Guard (edit-tags.php)
	if segs[0] == "taxonomies" && !p.cfg.DisableCMS {
		if len(segs) == 3 && segs[2] == "quick-edit" && r.Method == http.MethodPost {
			_ = r.ParseForm()
			tax := Slugify(r.FormValue("taxonomy"))
			tm, err := p.QuickUpdateTerm(ctx, pr, segs[1], r.FormValue("name"), r.FormValue("slug"))
			if err != nil {
				if errors.Is(err, ErrForbidden) {
					writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
					return true
				}
				http.Redirect(w, r, p.prefix+"/taxonomies?taxonomy="+url.QueryEscape(tax)+"&err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, fmt.Sprintf("%s/taxonomies?taxonomy=%s&flash=%s",
				p.prefix, url.QueryEscape(tm.Taxonomy), url.QueryEscape(fmt.Sprintf("Updated %q via Quick Edit.", tm.Name))), http.StatusSeeOther)
			return true
		}
		if len(segs) == 2 && segs[1] == "bulk-delete" && r.Method == http.MethodPost {
			_ = r.ParseForm()
			tax := Slugify(r.FormValue("taxonomy"))
			act := strings.TrimSpace(r.FormValue("action"))
			if act == "" {
				act = strings.TrimSpace(r.FormValue("action2"))
			}
			if act != "" && act != "delete" {
				http.Redirect(w, r, p.prefix+"/taxonomies?taxonomy="+url.QueryEscape(tax)+"&err="+url.QueryEscape("Select a bulk action."), http.StatusSeeOther)
				return true
			}
			n, err := p.BulkDeleteTerms(ctx, pr, r.Form["ids"])
			if err != nil {
				if errors.Is(err, ErrForbidden) {
					writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
					return true
				}
				http.Redirect(w, r, p.prefix+"/taxonomies?taxonomy="+url.QueryEscape(tax)+"&err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, fmt.Sprintf("%s/taxonomies?taxonomy=%s&flash=%s",
				p.prefix, url.QueryEscape(tax), url.QueryEscape(fmt.Sprintf("Deleted %d term(s).", n))), http.StatusSeeOther)
			return true
		}
		if len(segs) == 3 && segs[2] == "delete" && r.Method == http.MethodPost {
			_ = r.ParseForm()
			tax := Slugify(r.FormValue("taxonomy"))
			if err := p.DeleteTerm(ctx, pr, segs[1]); err != nil {
				if errors.Is(err, ErrForbidden) {
					writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
					return true
				}
				http.Redirect(w, r, p.prefix+"/taxonomies?taxonomy="+url.QueryEscape(tax)+"&err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, p.prefix+"/taxonomies?taxonomy="+url.QueryEscape(tax)+"&flash="+url.QueryEscape("Term deleted."), http.StatusSeeOther)
			return true
		}
		if len(segs) == 1 && r.Method == http.MethodGet {
			if err := p.checkCapability(ctx, pr, "taxonomy.view", "taxonomies", "manage_categories"); err != nil {
				writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
				return true
			}
			p.mu.RLock()
			var specs []TaxonomySpec
			for _, sp := range p.taxonomies {
				specs = append(specs, sp)
			}
			p.mu.RUnlock()
			sort.Slice(specs, func(i, j int) bool { return specs[i].Slug < specs[j].Slug })

			activeTax := Slugify(r.URL.Query().Get("taxonomy"))
			if activeTax == "" && len(specs) > 0 {
				activeTax = specs[0].Slug
			}
			terms := p.listTerms(tid, "")
			var editTm *Term
			prefillParent := strings.TrimSpace(r.URL.Query().Get("parent"))
			if editID := strings.TrimSpace(r.URL.Query().Get("edit")); editID != "" {
				for i := range terms {
					if terms[i].ID == editID {
						cp := terms[i]
						editTm = &cp
						activeTax = cp.Taxonomy
						break
					}
				}
			}
			var tTarget ObjectMetaTarget
			if editTm != nil {
				tTarget = ObjectMetaTarget{Kind: "taxonomy_term", Subtype: activeTax, ObjectID: editTm.ID, TenantID: tid}
			} else {
				tTarget = ObjectMetaTarget{Kind: "taxonomy_term", Subtype: activeTax, TenantID: tid}
			}
			termMetaHTML := p.renderUniversalObjectMetaBoxesHTML(ctx, pr, "taxonomy:"+activeTax, tTarget, p.GetObjectMeta(tid, tTarget), nil, "", "")
			navKey := "taxonomy:" + activeTax
			title := "Categories & Tags"
			for _, sp := range specs {
				if sp.Slug == activeTax && sp.Title != "" {
					title = sp.Title
					break
				}
			}
			lctx := p.buildV5LayoutContext(r, pr, navKey, title, csrfToken, flash, flashErr)
			lctx.ScreenKey = "taxonomy:" + activeTax
			writeHTML(w, http.StatusOK, renderShellHTML(lctx, p.renderTaxonomiesV19Body(tid, specs, activeTax, r.URL.Query().Get("q"), prefillParent, terms, p.CountTermUsage(tid), editTm, csrfToken, termMetaHTML)))
			return true
		}
	}

	return false
}
