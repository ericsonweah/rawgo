package admin

import (
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strings"
)

// ============================================================================
// 1. Native Login, Registration & Password Recovery UI (wp-login.php)
// ============================================================================

type wpLoginViewState struct {
	Action           string // login | register | lostpassword | rp
	SiteTitle        string
	SiteHomeURL      string
	AdminPrefix      string
	ActiveLang       string
	UsersCanRegister bool
	RedirectTo       string
	ResetLogin       string
	ResetKey         string
	PrefillLogin     string
	PrefillEmail     string
	GeneratedPW      string
	NoticeMsg        string
	ErrorMsg         string
	CSRFToken        string
}

func (p *Panel) renderWPLoginDocumentHTML(st wpLoginViewState) string {
	loginBase := st.AdminPrefix + "/login"
	langTag := SiteHTMLLangTag(firstNonEmpty(st.ActiveLang, "en_US"))
	pageHeading := "Log In"
	switch st.Action {
	case "register":
		pageHeading = "Registration Form"
	case "lostpassword":
		pageHeading = "Lost Password"
	case "rp":
		pageHeading = "Reset Password"
	}

	var b strings.Builder
	fmt.Fprintf(&b, `<!DOCTYPE html><html lang="%s"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1.0">`,
		html.EscapeString(langTag))
	fmt.Fprintf(&b, `<title>%s &lsaquo; %s &#8212; RawGo</title>`, html.EscapeString(pageHeading), html.EscapeString(st.SiteTitle))
	fmt.Fprintf(&b, `<link rel="stylesheet" href="%s/assets/admin.css">`, html.EscapeString(st.AdminPrefix))
	fmt.Fprintf(&b, `<script src="%s/assets/admin.js" defer></script>`, html.EscapeString(st.AdminPrefix))
	b.WriteString(`</head><body class="login wp-core-ui rg-wp-login-body">`)
	b.WriteString(`<a class="rg-skip-link screen-reader-text" href="#login">Skip to login form</a>`)

	b.WriteString(`<main id="login" class="rg-login-container">`)
	fmt.Fprintf(&b, `<h1 class="wp-login-logo"><a href="%s" title="%s">%s <span class="rg-login-brand-text">%s</span></a></h1>`,
		html.EscapeString(st.SiteHomeURL), html.EscapeString(st.SiteTitle), rawgoBrandEmblemSVG(56), html.EscapeString(st.SiteTitle))

	if st.NoticeMsg != "" {
		fmt.Fprintf(&b, `<div class="message rg-login-notice" role="status"><p>%s</p></div>`, html.EscapeString(st.NoticeMsg))
	}
	if st.ErrorMsg != "" {
		fmt.Fprintf(&b, `<div id="login_error" class="notice notice-error rg-login-error" role="alert"><p><strong>Error:</strong> %s</p></div>`, html.EscapeString(st.ErrorMsg))
	}

	switch st.Action {
	case "register":
		fmt.Fprintf(&b, `<form name="registerform" id="registerform" action="%s?action=register" method="post" data-rg-user-form="true">`, html.EscapeString(loginBase))
		fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s"><input type="hidden" name="redirect_to" value="%s">`,
			html.EscapeString(st.CSRFToken), html.EscapeString(st.RedirectTo))
		fmt.Fprintf(&b, `<p><label for="user_login">Username</label><input type="text" name="user_login" id="user_login" class="input" value="%s" size="20" autocapitalize="none" autocorrect="off" spellcheck="false" autocomplete="username" required></p>`,
			html.EscapeString(st.PrefillLogin))
		fmt.Fprintf(&b, `<p><label for="user_email">Email</label><input type="email" name="user_email" id="user_email" class="input" value="%s" size="25" spellcheck="false" autocomplete="email" required></p>`,
			html.EscapeString(st.PrefillEmail))
		b.WriteString(`<div class="user-pass-wrap"><label for="user_pass">Password</label><div class="wp-pwd">`)
		b.WriteString(`<input type="password" name="user_pass" id="user_pass" class="input password-input" value="" size="20" minlength="8" autocomplete="new-password" spellcheck="false" required>`)
		b.WriteString(`<button type="button" class="button button-secondary wp-hide-pw" data-rg-toggle-pw="user_pass" aria-pressed="false" aria-label="Show password">Show</button>`)
		b.WriteString(`</div></div>`)
		b.WriteString(`<p id="reg_passmail">Choose a password of at least 8 characters to create your account immediately.</p>`)
		b.WriteString(`<p class="submit"><button type="submit" name="wp-submit" id="wp-submit" class="button button-primary button-large">Register</button></p></form>`)

		fmt.Fprintf(&b, `<p id="nav"><a href="%s">Log in</a> | <a href="%s?action=lostpassword">Lost your password?</a></p>`,
			html.EscapeString(loginBase), html.EscapeString(loginBase))

	case "lostpassword":
		b.WriteString(`<div class="message rg-login-notice"><p>Please enter your username or email address. You will receive instructions to create a new password.</p></div>`)
		fmt.Fprintf(&b, `<form name="lostpasswordform" id="lostpasswordform" action="%s?action=lostpassword" method="post">`, html.EscapeString(loginBase))
		fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s">`, html.EscapeString(st.CSRFToken))
		fmt.Fprintf(&b, `<p><label for="user_login">Username or Email Address</label><input type="text" name="user_login" id="user_login" class="input" value="%s" size="20" autocapitalize="none" autocorrect="off" spellcheck="false" autocomplete="username" required></p>`,
			html.EscapeString(st.PrefillLogin))
		b.WriteString(`<p class="submit"><button type="submit" name="wp-submit" id="wp-submit" class="button button-primary button-large">Get New Password</button></p></form>`)

		b.WriteString(`<p id="nav">`)
		fmt.Fprintf(&b, `<a href="%s">Log in</a>`, html.EscapeString(loginBase))
		if st.UsersCanRegister {
			fmt.Fprintf(&b, ` | <a href="%s?action=register">Register</a>`, html.EscapeString(loginBase))
		}
		b.WriteString(`</p>`)

	case "rp":
		fmt.Fprintf(&b, `<form name="resetpassform" id="resetpassform" action="%s?action=rp" method="post" autocomplete="off">`, html.EscapeString(loginBase))
		fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s"><input type="hidden" id="user_login" name="rp_login" value="%s"><input type="hidden" name="rp_key" value="%s">`,
			html.EscapeString(st.CSRFToken), html.EscapeString(st.ResetLogin), html.EscapeString(st.ResetKey))
		b.WriteString(`<div class="user-pass1-wrap"><p><label for="user_pass">New password</label></p><div class="wp-pwd">`)
		b.WriteString(`<div class="rg-pw-generator-actions"><button type="button" class="button wp-generate-pw" data-rg-generate-pw="user_pass">Generate password</button> `)
		b.WriteString(`<button type="button" class="button wp-hide-pw" data-rg-toggle-pw="user_pass" aria-pressed="false" aria-label="Show password">Show</button></div>`)
		fmt.Fprintf(&b, `<input type="password" name="pass1" id="user_pass" class="input password-input code" size="24" value="%s" autocomplete="new-password" minlength="8" spellcheck="false" aria-describedby="pass-strength-result" required>`,
			html.EscapeString(st.GeneratedPW))
		b.WriteString(`<div id="pass-strength-result" class="rg-pw-strength" data-strength="strong" aria-live="polite">Strong</div>`)
		b.WriteString(`</div></div>`)
		b.WriteString(`<p class="description indicator-hint">Hint: The password should be at least twelve characters long. Use upper and lower case letters, numbers, and symbols.</p>`)
		b.WriteString(`<p class="submit"><button type="submit" name="wp-submit" id="wp-submit" class="button button-primary button-large">Save Password</button></p></form>`)
		fmt.Fprintf(&b, `<p id="nav"><a href="%s">Log in</a></p>`, html.EscapeString(loginBase))

	default: // "login"
		fmt.Fprintf(&b, `<form name="loginform" id="loginform" action="%s" method="post" data-rg-login-prefix="%s">`, html.EscapeString(loginBase), html.EscapeString(st.AdminPrefix))
		fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s"><input type="hidden" name="redirect_to" value="%s">`,
			html.EscapeString(st.CSRFToken), html.EscapeString(st.RedirectTo))
		b.WriteString(`<span id="rg-login-passkey-hint" class="screen-reader-text">Enter your username or email address, or select a saved passkey.</span>`)
		fmt.Fprintf(&b, `<p><label for="user_login">Username or Email Address</label><input type="text" name="log" id="user_login" class="input" value="%s" size="20" autocapitalize="none" autocorrect="off" spellcheck="false" autocomplete="username webauthn" autofocus aria-describedby="rg-login-passkey-hint" required></p>`,
			html.EscapeString(st.PrefillLogin))
		b.WriteString(`<div class="user-pass-wrap"><label for="user_pass">Password</label><div class="wp-pwd">`)
		b.WriteString(`<input type="password" name="pwd" id="user_pass" class="input password-input" value="" size="20" autocomplete="current-password" spellcheck="false" required>`)
		b.WriteString(`<button type="button" class="button button-secondary wp-hide-pw" data-rg-toggle-pw="user_pass" aria-pressed="false" aria-label="Show password">Show</button>`)
		b.WriteString(`</div></div>`)
		b.WriteString(`<p class="forgetmenot"><input name="rememberme" type="checkbox" id="rememberme" value="forever"> <label for="rememberme">Remember Me</label></p>`)
		b.WriteString(`<p class="submit"><button type="submit" name="wp-submit" id="wp-submit" class="button button-primary button-large">Log In</button> <button type="button" id="rg-login-passkey-btn" class="button button-secondary button-large" data-rg-passkey-signin="1" hidden>Sign in with a Passkey</button></p>`)
		b.WriteString(`<p id="rg-login-passkey-status" class="description" role="status" aria-live="polite"></p></form>`)

		b.WriteString(`<p id="nav">`)
		if st.UsersCanRegister {
			fmt.Fprintf(&b, `<a href="%s?action=register">Register</a> | `, html.EscapeString(loginBase))
		}
		fmt.Fprintf(&b, `<a href="%s?action=lostpassword">Lost your password?</a></p>`, html.EscapeString(loginBase))
	}

	fmt.Fprintf(&b, `<p id="backtoblog"><a href="%s">&larr; Go to %s</a></p>`,
		html.EscapeString(st.SiteHomeURL), html.EscapeString(st.SiteTitle))

	// WordPress 5.9+ Language Switcher on wp-login.php
	b.WriteString(`<div class="language-switcher"><form id="language-switcher" method="get" action="` + html.EscapeString(loginBase) + `">`)
	if st.Action != "" && st.Action != "login" {
		fmt.Fprintf(&b, `<input type="hidden" name="action" value="%s">`, html.EscapeString(st.Action))
	}
	b.WriteString(`<label for="language-switcher-locales"><span class="screen-reader-text">Language</span></label> `)
	b.WriteString(`<select name="wp_lang" id="language-switcher-locales">`)
	for _, lg := range supportedSiteLanguages {
		sel := ""
		if lg[0] == st.ActiveLang {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(lg[0]), sel, html.EscapeString(lg[1]))
	}
	b.WriteString(`</select> <button type="submit" class="button">Change</button></form></div>`)

	b.WriteString(`</main></body></html>`)
	return b.String()
}

func (p *Panel) serveWPLoginAndLogoutHTTP(w http.ResponseWriter, r *http.Request, rel string) bool {
	if rel != "/login" && rel != "/wp-login" && rel != "/logout" {
		return false
	}
	ctx := r.Context()
	tid := strings.TrimSpace(r.URL.Query().Get("tenant_id"))
	clientIP := extractRemoteClientIP(r)
	loginBase := p.prefix + "/login"

	// /admin/logout or /admin/login?action=logout
	if rel == "/logout" || r.URL.Query().Get("action") == "logout" {
		if r.Method == http.MethodPost {
			_ = r.ParseForm()
			if !p.cfg.DisableCSRF {
				pr, _ := p.resolvePrincipal(r)
				tok := firstNonEmpty(r.FormValue("_csrf"), r.Header.Get("X-CSRF-Token"))
				if !p.VerifyPublicAuthCSRFToken(tok) && (pr == nil || !p.csrf.Verify(pr, tok)) {
					writeJSONError(w, http.StatusForbidden, "INVALID_CSRF", ErrInvalidCSRF.Error(), nil)
					return true
				}
			}
			p.ClearLoginSessionCookie(w, r)
			http.Redirect(w, r, loginBase+"?loggedout=true", http.StatusSeeOther)
			return true
		}
		if r.URL.Query().Get("action") == "logout" && p.VerifyPublicAuthCSRFToken(r.URL.Query().Get("_wpnonce")) {
			p.ClearLoginSessionCookie(w, r)
			http.Redirect(w, r, loginBase+"?loggedout=true", http.StatusSeeOther)
			return true
		}
		http.Redirect(w, r, loginBase, http.StatusSeeOther)
		return true
	}

	gen := p.GetGeneralSettings(tid)
	siteTitle, _ := p.resolveSiteIdentity(tid)
	homeURL := firstNonEmpty(gen.HomeURL, firstNonEmpty(p.cfg.SiteURL, "/"))
	activeLang := gen.SiteLanguage
	if qLang := strings.TrimSpace(r.URL.Query().Get("wp_lang")); qLang != "" {
		for _, lg := range supportedSiteLanguages {
			if lg[0] == qLang {
				activeLang = qLang
				break
			}
		}
	}

	action := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("action")))
	if action == "resetpass" {
		action = "rp"
	}
	if action != "register" && action != "lostpassword" && action != "rp" {
		action = "login"
	}

	view := wpLoginViewState{
		Action:           action,
		SiteTitle:        siteTitle,
		SiteHomeURL:      homeURL,
		AdminPrefix:      p.prefix,
		ActiveLang:       activeLang,
		UsersCanRegister: gen.UsersCanRegister,
		RedirectTo:       SanitizeLoginRedirectTo(p.prefix, r.URL.Query().Get("redirect_to")),
		CSRFToken:        p.IssuePublicAuthCSRFToken(),
	}

	// Flash query banners on GET
	if r.URL.Query().Get("loggedout") == "true" {
		view.NoticeMsg = "You are now logged out."
	} else if r.URL.Query().Get("registered") == "true" {
		view.NoticeMsg = "Registration complete. You may now sign in below."
	} else if r.URL.Query().Get("checkemail") == "confirm" {
		view.NoticeMsg = "Check your email for the confirmation link, then visit the login page."
	} else if r.URL.Query().Get("reset") == "true" {
		view.NoticeMsg = "Your password has been reset. You may now sign in with your new password."
	} else if r.URL.Query().Get("registration") == "disabled" {
		view.ErrorMsg = "User registration is currently not allowed."
	} else if r.URL.Query().Get("error") == "invalidkey" {
		view.ErrorMsg = "Your password reset link appears to be invalid or expired. Please request a new link below."
	}

	if action == "register" && !gen.UsersCanRegister {
		http.Redirect(w, r, loginBase+"?registration=disabled", http.StatusSeeOther)
		return true
	}

	if action == "rp" && r.Method == http.MethodGet {
		rpLogin := r.URL.Query().Get("login")
		rpKey := r.URL.Query().Get("key")
		if _, ok := p.VerifyPasswordResetToken(tid, rpLogin, rpKey); !ok {
			http.Redirect(w, r, loginBase+"?action=lostpassword&error=invalidkey", http.StatusSeeOther)
			return true
		}
		view.ResetLogin = Slugify(rpLogin)
		view.ResetKey = rpKey
		view.GeneratedPW, _ = GenerateStrongAdminPassword(20)
		writeHTML(w, http.StatusOK, p.renderWPLoginDocumentHTML(view))
		return true
	}

	if r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, 32768)
		_ = r.ParseForm()
		if !p.cfg.DisableCSRF && !p.VerifyPublicAuthCSRFToken(r.FormValue("_csrf")) {
			view.ErrorMsg = "Your login form session expired. Please submit again."
			writeHTML(w, http.StatusForbidden, p.renderWPLoginDocumentHTML(view))
			return true
		}

		switch action {
		case "login":
			view.RedirectTo = SanitizeLoginRedirectTo(p.prefix, r.FormValue("redirect_to"))
			view.PrefillLogin = strings.TrimSpace(r.FormValue("log"))
			acct, err := p.AuthenticateUserCredentials(ctx, tid, view.PrefillLogin, r.FormValue("pwd"), clientIP)
			if err != nil {
				if errors.Is(err, ErrOverloaded) {
					view.ErrorMsg = "Too many login attempts. Please wait a minute before trying again."
					writeHTML(w, http.StatusTooManyRequests, p.renderWPLoginDocumentHTML(view))
					return true
				}
				if errors.Is(err, ErrForbidden) {
					view.ErrorMsg = "This user account has been suspended."
					writeHTML(w, http.StatusForbidden, p.renderWPLoginDocumentHTML(view))
					return true
				}
				view.ErrorMsg = "The username/email or password you entered is incorrect."
				writeHTML(w, http.StatusUnauthorized, p.renderWPLoginDocumentHTML(view))
				return true
			}
			remember := r.FormValue("rememberme") == "forever" || r.FormValue("rememberme") == "1" || r.FormValue("rememberme") == "true"
			if _, err := p.IssueLoginSessionCookie(w, r, acct, remember); err != nil {
				view.ErrorMsg = "Could not establish session cookie."
				writeHTML(w, http.StatusInternalServerError, p.renderWPLoginDocumentHTML(view))
				return true
			}
			http.Redirect(w, r, view.RedirectTo, http.StatusSeeOther)
			return true

		case "register":
			view.RedirectTo = SanitizeLoginRedirectTo(p.prefix, r.FormValue("redirect_to"))
			view.PrefillLogin = strings.TrimSpace(r.FormValue("user_login"))
			view.PrefillEmail = strings.TrimSpace(r.FormValue("user_email"))
			_, err := p.RegisterPublicUserAccount(ctx, tid, view.PrefillLogin, view.PrefillEmail, r.FormValue("user_pass"), clientIP)
			if err != nil {
				var verr *ValidationError
				if errors.As(err, &verr) {
					var msgs []string
					for _, list := range verr.Errors {
						msgs = append(msgs, list...)
					}
					view.ErrorMsg = strings.Join(msgs, " ")
					writeHTML(w, http.StatusUnprocessableEntity, p.renderWPLoginDocumentHTML(view))
					return true
				}
				view.ErrorMsg = err.Error()
				writeHTML(w, http.StatusForbidden, p.renderWPLoginDocumentHTML(view))
				return true
			}
			http.Redirect(w, r, loginBase+"?registered=true", http.StatusSeeOther)
			return true

		case "lostpassword":
			view.PrefillLogin = strings.TrimSpace(r.FormValue("user_login"))
			_, _, _, err := p.IssuePasswordResetToken(ctx, tid, view.PrefillLogin, clientIP)
			if err != nil {
				var verr *ValidationError
				if errors.As(err, &verr) {
					view.ErrorMsg = "Please enter a username or email address."
					writeHTML(w, http.StatusUnprocessableEntity, p.renderWPLoginDocumentHTML(view))
					return true
				}
				view.ErrorMsg = err.Error()
				writeHTML(w, http.StatusTooManyRequests, p.renderWPLoginDocumentHTML(view))
				return true
			}
			http.Redirect(w, r, loginBase+"?checkemail=confirm", http.StatusSeeOther)
			return true

		case "rp":
			view.ResetLogin = Slugify(r.FormValue("rp_login"))
			view.ResetKey = strings.TrimSpace(r.FormValue("rp_key"))
			_, err := p.CompletePasswordReset(ctx, tid, view.ResetLogin, view.ResetKey, r.FormValue("pass1"))
			if err != nil {
				var verr *ValidationError
				if errors.As(err, &verr) {
					var msgs []string
					for _, list := range verr.Errors {
						msgs = append(msgs, list...)
					}
					view.ErrorMsg = strings.Join(msgs, " ")
					writeHTML(w, http.StatusUnprocessableEntity, p.renderWPLoginDocumentHTML(view))
					return true
				}
				http.Redirect(w, r, loginBase+"?action=lostpassword&error=invalidkey", http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, loginBase+"?reset=true", http.StatusSeeOther)
			return true
		}
	}

	writeHTML(w, http.StatusOK, p.renderWPLoginDocumentHTML(view))
	return true
}

func extractRemoteClientIP(r *http.Request) string {
	if r == nil {
		return "local"
	}
	addr := strings.TrimSpace(r.RemoteAddr)
	if idx := strings.LastIndex(addr, ":"); idx > 0 {
		return addr[:idx]
	}
	if addr == "" {
		return "local"
	}
	return addr
}

// ============================================================================
// 2. Media -> Add New Media Multi-File Uploader UI (media-new.php)
// ============================================================================

func (p *Panel) renderWPMediaNewScreenHTML(tid string, browserMode bool, uploaded []MediaItem, csrfToken string) string {
	maxHuman := FormatMaxUploadSizeHuman(p.maxUpBytes)
	actionURL := p.prefix + "/media/new"

	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Upload New Media</h1><hr class="wp-header-end">`)

	fmt.Fprintf(&b, `<form enctype="multipart/form-data" method="post" action="%s" class="media-upload-form type-form validate" id="file-form" data-rg-media-new-uploader="true" data-rg-upload-init="%s/api/media/uploads">`,
		html.EscapeString(actionURL), html.EscapeString(p.prefix))
	fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s">`, html.EscapeString(csrfToken))

	if browserMode {
		b.WriteString(`<div id="html-upload-ui" class="rg-browser-upload-box">`)
		b.WriteString(`<p id="async-upload-wrap"><label class="screen-reader-text" for="async-upload">Upload</label>`)
		b.WriteString(`<input type="file" name="files" id="async-upload" multiple required> `)
		b.WriteString(`<button type="submit" name="html-upload" id="html-upload" class="button button-primary">Upload</button> `)
		fmt.Fprintf(&b, `<a class="button" href="%s/media">Cancel</a></p>`, html.EscapeString(p.prefix))
		fmt.Fprintf(&b, `<p class="upload-html-bypass">You are using the browser&#8217;s built-in file uploader. The RawGo uploader includes multiple file drag and drop capability. <a href="%s">Switch to the multi-file uploader</a>.</p>`,
			html.EscapeString(actionURL))
		b.WriteString(`</div>`)
	} else {
		b.WriteString(`<div id="plupload-upload-ui" class="drag-drop"><div id="drag-drop-area" class="rg-media-dropzone" data-rg-dropzone="true"><div class="drag-drop-inside">`)
		b.WriteString(`<p class="drag-drop-info">Drop files to upload</p><p>or</p>`)
		b.WriteString(`<p class="drag-drop-buttons"><label for="plupload-browse-button" class="button button-hero">Select Files</label><input id="plupload-browse-button" class="screen-reader-text" type="file" name="files" multiple required></p>`)
		b.WriteString(`<p class="rg-media-new-submit-fallback"><button type="submit" class="button button-primary">Upload Selected Files</button></p>`)
		b.WriteString(`</div></div>`)
		fmt.Fprintf(&b, `<p class="upload-flash-bypass">You are using the multi-file uploader. Problems? Try the <a href="%s?browser-uploader=1">browser uploader</a> instead.</p></div>`,
			html.EscapeString(actionURL))
	}

	fmt.Fprintf(&b, `<p class="max-upload-size">Maximum upload file size: <strong>%s</strong>.</p>`, html.EscapeString(maxHuman))
	b.WriteString(`</form>`)

	// Live & Server-Completed Upload Queue (`#media-items`)
	b.WriteString(`<div id="media-items" class="rg-media-new-items" aria-live="polite">`)
	for _, m := range uploaded {
		isImg := strings.HasPrefix(m.MIMEType, "image/")
		b.WriteString(`<div class="media-item rg-media-new-row">`)
		if isImg && m.URL != "" {
			fmt.Fprintf(&b, `<img class="pinkynail" src="%s" alt="%s" width="48" height="48">`,
				html.EscapeString(m.URL), html.EscapeString(firstNonEmpty(m.AltText, m.Filename)))
		} else {
			fmt.Fprintf(&b, `<div class="rg-media-file-icon" aria-hidden="true">%s</div>`, wpMenuSVG("media"))
		}
		fmt.Fprintf(&b, `<div class="filename new"><span class="media-list-title"><strong>%s</strong></span> <span class="description">(%s)</span></div>`,
			html.EscapeString(firstNonEmpty(m.Title, m.Filename)), html.EscapeString(m.MIMEType))
		b.WriteString(`<div class="rg-media-new-item-actions">`)
		fmt.Fprintf(&b, `<span class="rg-copy-wrap"><button type="button" class="button button-small copy-attachment-url" data-rg-copy-url="%s">Copy URL to clipboard</button><span class="rg-copy-tip" role="status"></span></span> `,
			html.EscapeString(m.URL))
		fmt.Fprintf(&b, `<a class="edit-attachment button button-small" href="%s/media?item=%s">Edit</a>`,
			html.EscapeString(p.prefix), url.QueryEscape(m.ID))
		b.WriteString(`</div></div>`)
	}
	b.WriteString(`</div>`)
	return b.String()
}

// ============================================================================
// 3. Public Single Post Prev/Next Navigation Helper
// ============================================================================

func (p *Panel) renderPublicAdjacentPostNavHTML(tid, currentPostID string, pr *Principal, pathHref func(string) string) string {
	older, newer := p.AdjacentPublishedPosts(tid, currentPostID, pr)
	if older == nil && newer == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString(`<nav class="navigation post-navigation wp-post-navigation" aria-label="Post navigation"><div class="nav-links">`)
	if older != nil {
		olderHref := pathHref(p.publicRelativePermalink(*older))
		fmt.Fprintf(&b, `<div class="nav-previous"><a href="%s" rel="prev"><span class="nav-subtitle">&larr; Previous Post</span><span class="nav-title">%s</span></a></div>`,
			html.EscapeString(olderHref), html.EscapeString(older.Title))
	}
	if newer != nil {
		newerHref := pathHref(p.publicRelativePermalink(*newer))
		fmt.Fprintf(&b, `<div class="nav-next"><a href="%s" rel="next"><span class="nav-subtitle">Next Post &rarr;</span><span class="nav-title">%s</span></a></div>`,
			html.EscapeString(newerHref), html.EscapeString(newer.Title))
	}
	b.WriteString(`</div></nav>`)
	return b.String()
}

// ============================================================================
// 4. V21 Authenticated HTML Route Dispatcher (`/admin/media/new`, `/admin/media-new`)
// ============================================================================

func (p *Panel) serveV21HTMLRoutes(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken, flash, flashErr string) bool {
	if len(segs) == 0 || p.cfg.DisableCMS {
		return false
	}
	ctx := r.Context()
	tid := effectiveTenantID(pr, true)

	if (len(segs) == 1 && segs[0] == "media-new") || (len(segs) == 2 && segs[0] == "media" && segs[1] == "new") {
		if err := p.checkCapability(ctx, pr, "media.upload", "media", "upload_files"); err != nil {
			writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
			return true
		}
		browserMode := r.URL.Query().Get("browser-uploader") == "1"
		var uploaded []MediaItem

		if r.Method == http.MethodPost {
			items, err := p.HandleMultipartMultiFileUpload(w, r, pr)
			if err != nil {
				if errors.Is(err, ErrForbidden) {
					writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
					return true
				}
				lctx := p.buildV5LayoutContext(r, pr, "media:new", "Upload New Media", csrfToken, "", err.Error())
				writeHTML(w, http.StatusUnprocessableEntity, renderShellHTML(lctx, p.renderWPMediaNewScreenHTML(tid, browserMode, items, csrfToken)))
				return true
			}
			uploaded = items
			flash = fmt.Sprintf("Uploaded %d media file(s).", len(uploaded))
		} else if idsParam := strings.TrimSpace(r.URL.Query().Get("uploaded")); idsParam != "" && p.media != nil {
			for _, idPart := range strings.Split(idsParam, ",") {
				if m, _, gErr := p.media.Get(ctx, tid, strings.TrimSpace(idPart)); gErr == nil {
					uploaded = append(uploaded, m)
				}
			}
		}

		lctx := p.buildV5LayoutContext(r, pr, "media:new", "Upload New Media", csrfToken, flash, flashErr)
		writeHTML(w, http.StatusOK, renderShellHTML(lctx, p.renderWPMediaNewScreenHTML(tid, browserMode, uploaded, csrfToken)))
		return true
	}

	return false
}
