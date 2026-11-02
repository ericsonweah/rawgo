package opsboard

import (
	"rawgo.local/primitives/view"
)

func registerTemplates(eng *view.Engine) error {
	eng.SetLayout(`<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>{{.Title}}</title>
  <link rel="stylesheet" href="{{asset "rawgo.css"}}">
  {{reactiveImportMap}}
</head>
<body>
  <header class="raw-nav">
    <div>
      <strong>RawGo OpsBoard</strong>
      {{if .User}}
        <span style="margin-inline-start:1rem;">Signed in as <strong>{{.User.Username}}</strong> ({{.User.Email}})</span>
      {{end}}
    </div>
    <nav style="display:flex; gap:0.75rem; align-items:center;">
      {{if .User}}
        <a href="/dashboard" class="raw-btn secondary">Dashboard</a>
        <a href="/incidents/new" class="raw-btn">Report Incident</a>
        <a href="/metrics?format=prometheus" class="raw-btn secondary">OpenMetrics</a>
        <button type="button" class="raw-btn secondary" data-raw-dialog-open="#quick-help-dialog">SLA Guide</button>
        <form method="POST" action="/logout" style="margin:0;">
          {{csrfField .CSRFToken}}
          <button type="submit" class="raw-btn secondary">Sign Out</button>
        </form>
      {{end}}
    </nav>
  </header>

  <main class="raw-container">
    {{range .Flashes}}
      <div class="flash-banner {{.Kind}}" role="status" aria-live="polite">{{.Message}}</div>
    {{end}}
    {{template "content" .}}
  </main>

  <dialog id="quick-help-dialog" closedby="any" aria-labelledby="sla-dialog-title">
    <form method="dialog">
      <h2 id="sla-dialog-title">OpsBoard SLA Response Guide</h2>
      <p>Critical and High severity incidents are automatically assigned to <strong>priority-1</strong> SLA and trigger immediate multi-channel notifications.</p>
      <button type="submit">Close Guide</button>
    </form>
  </dialog>

  <script src="{{asset "rawgo.js"}}" defer></script>
  <script type="module" src="{{asset "rawgo-reactive.js"}}"></script>
</body>
</html>`)

	if err := eng.RegisterPage("auth/login", `
<section class="raw-card" style="max-inline-size: 460px; margin-inline: auto;">
  <h1>Sign In to OpsBoard</h1>
  <form method="POST" action="/login">
    {{csrfField .CSRFToken}}
    <div class="field">
      <label for="email">Work Email Address</label>
      <span id="email-hint" class="hint">Format: alice@ops.rawgo.local</span>
      <input
        type="email"
        id="email"
        name="email"
        value="{{oldValue .Old "email" ""}}"
        autocomplete="username"
        spellcheck="false"
        enterkeyhint="next"
        required
        aria-describedby="email-hint"
        {{ariaInvalid .Errors "email"}}
      >
      <div id="email-error" class="error-msg {{if hasError .Errors "email"}}server-error{{end}}">
        <span aria-hidden="true">❌</span> {{if hasError .Errors "email"}}{{fieldError .Errors "email"}}{{else}}Please enter a valid email address.{{end}}
      </div>
    </div>

    <div class="field">
      <label for="password">Password</label>
      <div style="display:flex; gap:0.5rem; align-items:center;">
        <input
          type="password"
          id="password"
          name="password"
          autocomplete="current-password"
          enterkeyhint="done"
          required
          {{ariaInvalid .Errors "password"}}
        >
        <button type="button" class="secondary" data-raw-toggle-password="#password" aria-pressed="false">Show password</button>
      </div>
      <div id="password-error" class="error-msg {{if hasError .Errors "password"}}server-error{{end}}">
        <span aria-hidden="true">❌</span> {{if hasError .Errors "password"}}{{fieldError .Errors "password"}}{{else}}Password is required.{{end}}
      </div>
    </div>

    <button type="submit">Sign In</button>
  </form>
</section>`); err != nil {
		return err
	}

	if err := eng.RegisterPage("incidents/new", `
<section class="raw-card">
  <h1>Report Operational Incident</h1>
  <form method="POST" action="/incidents">
    {{csrfField .CSRFToken}}
    <div class="field">
      <label for="title">Incident Title</label>
      <span id="title-hint" class="hint">4–120 characters describing the operational impact.</span>
      <input
        type="text"
        id="title"
        name="title"
        value="{{oldValue .Old "title" ""}}"
        minlength="4"
        maxlength="120"
        required
        aria-describedby="title-hint"
        {{ariaInvalid .Errors "title"}}
      >
      <div class="error-msg {{if hasError .Errors "title"}}server-error{{end}}">
        <span aria-hidden="true">❌</span> {{if hasError .Errors "title"}}{{fieldError .Errors "title"}}{{else}}Incident Title must be between 4 and 120 characters.{{end}}
      </div>
    </div>

    <fieldset class="field" style="border:1px solid var(--raw-border); border-radius:0.375rem; padding:1rem;">
      <legend style="font-weight:600; padding-inline:0.4rem;">Severity Level</legend>
      <div style="display:flex; flex-wrap:wrap; gap:1.25rem; margin-block-start:0.25rem;">
        <label><input type="radio" name="severity" value="low" {{if eq (oldValue .Old "severity" "") "low"}}checked{{end}} required> Low</label>
        <label><input type="radio" name="severity" value="medium" {{if or (eq (oldValue .Old "severity" "") "medium") (eq (oldValue .Old "severity" "") "")}}checked{{end}} required> Medium</label>
        <label><input type="radio" name="severity" value="high" {{if eq (oldValue .Old "severity" "") "high"}}checked{{end}} required> High</label>
        <label><input type="radio" name="severity" value="critical" {{if eq (oldValue .Old "severity" "") "critical"}}checked{{end}} required> Critical</label>
      </div>
      {{if hasError .Errors "severity"}}
        <div class="error-msg server-error"><span aria-hidden="true">❌</span> {{fieldError .Errors "severity"}}</div>
      {{end}}
    </fieldset>

    <div class="field">
      <label for="summary">Impact & Diagnostic Summary</label>
      <span id="summary-hint" class="hint">At least 6 characters detailing affected systems and customer impact.</span>
      <textarea
        id="summary"
        name="summary"
        rows="4"
        minlength="6"
        maxlength="2000"
        required
        aria-describedby="summary-hint"
        {{ariaInvalid .Errors "summary"}}
      >{{oldValue .Old "summary" ""}}</textarea>
      <div class="error-msg {{if hasError .Errors "summary"}}server-error{{end}}">
        <span aria-hidden="true">❌</span> {{if hasError .Errors "summary"}}{{fieldError .Errors "summary"}}{{else}}Summary must be at least 6 characters.{{end}}
      </div>
    </div>

    <button type="submit">Create Incident</button>
  </form>
</section>`); err != nil {
		return err
	}

	return eng.RegisterPage("dashboard/index", `
{{reactiveState .Data.ReactiveState .Data.ReactiveSignals}}
<div style="display:grid; grid-template-columns: repeat(auto-fit, minmax(220px, 1fr)); gap:1rem; margin-block-end:1.25rem;" data-rn-hydrate="opsboard-stats">
  <div class="raw-card" style="margin:0;">
    <div>Total Incidents</div>
    <strong style="font-size:1.75rem;" data-rn-signal="totalIncidents" id="stat-total-incidents">{{.Data.Stats.TotalIncidents}}</strong>
  </div>
  <div class="raw-card" style="margin:0;">
    <div>Critical Incidents</div>
    <strong style="font-size:1.75rem; color:var(--raw-danger);" data-rn-signal="criticalIncidents" id="stat-critical-incidents">{{.Data.Stats.CriticalIncidents}}</strong>
  </div>
  <div class="raw-card" style="margin:0;">
    <div>Generated Digest Exports</div>
    <strong style="font-size:1.75rem;" data-rn-signal="totalExports" id="stat-total-exports">{{.Data.Stats.TotalExports}}</strong>
  </div>
  <div class="raw-card" style="margin:0;" data-raw-sse="/events/stream?topic=incidents">
    <div>Live Realtime Feed (<span data-raw-sse-status>Ready</span>)</div>
    <ul data-raw-sse-list style="margin:0.5rem 0 0 0; padding-inline-start:1.25rem; font-size:0.875rem;"></ul>
  </div>
</div>

<section class="raw-card" data-rn-directives>
  <div style="display:flex; flex-wrap:wrap; justify-content:space-between; align-items:center; gap:1rem; margin-block-end:1rem;">
    <h2 style="margin:0;">Active Incidents (<span id="incident-visible-count">{{len .Data.Incidents}}</span>)</h2>
    <div style="min-inline-size:260px;">
      <label for="incident-live-filter" class="hint" style="margin:0 0 0.25rem 0;">Instant Reactive Filter (@rawgo/reactive signal)</label>
      <input
        type="search"
        id="incident-live-filter"
        placeholder="Filter by title, severity, status..."
        data-rn-filter-input="tr[data-rn-incident-row]"
        data-rn-filter-count="#incident-visible-count"
        autocomplete="off"
      >
    </div>
  </div>
  <div tabindex="0" role="region" aria-labelledby="incidents-table-caption" class="table-wrapper">
    <table style="--label-2: 'Severity'; --label-3: 'Status'; --label-4: 'SLA Tier';">
      <caption id="incidents-table-caption" style="text-align:start; padding:0.75rem 1rem; font-weight:600;">Current operational incidents across services</caption>
      <thead>
        <tr>
          <th scope="col">Incident Title</th>
          <th scope="col">Severity</th>
          <th scope="col">Status</th>
          <th scope="col">SLA Tier</th>
          <th scope="col">Actions</th>
        </tr>
      </thead>
      <tbody>
        {{range .Data.Incidents}}
          <tr data-rn-incident-row data-rn-filter-text="{{index . "title"}} {{index . "severity"}} {{index . "status"}} {{index . "sla_tier"}}">
            <th scope="row">{{index . "title"}} <div class="hint">{{index . "summary"}}</div></th>
            <td><strong>{{index . "severity"}}</strong></td>
            <td>{{index . "status"}}</td>
            <td>{{index . "sla_tier"}}</td>
            <td>
              <form method="POST" action="/incidents/{{index . "id"}}" style="display:inline;">
                {{csrfField $.CSRFToken}}
                {{methodField "PATCH"}}
                <input type="hidden" name="status" value="resolved">
                <button type="submit" class="secondary">Mark Resolved</button>
              </form>
            </td>
          </tr>
        {{else}}
          <tr>
            <th scope="row" colspan="5">No incidents recorded yet.</th>
          </tr>
        {{end}}
      </tbody>
    </table>
  </div>
</section>

<section class="raw-card">
  <h2>Your Notification Inbox</h2>
  <ul>
    {{range .Data.Notifications}}
      <li>
        <strong>{{.Title}}</strong> — {{.Body}}
        {{if .Read}}<span>(Read)</span>{{else}}
          <form method="POST" action="/notifications/{{.ID}}/read" style="display:inline;">
            {{csrfField $.CSRFToken}}
            <button type="submit" class="secondary">Mark Read</button>
          </form>
        {{end}}
      </li>
    {{else}}
      <li>No notifications in your inbox.</li>
    {{end}}
  </ul>
</section>

<section class="raw-card">
  <h2>Enterprise TOTP Multi-Factor Security (RFC 6238)</h2>
  <p class="hint">Verify a 6-digit TOTP authenticator code with automatic replay protection.</p>
  <form method="POST" action="/mfa/verify" style="max-inline-size:360px;">
    {{csrfField .CSRFToken}}
    <div class="field">
      <label for="mfa-code">6-Digit Authenticator Code</label>
      <input
        type="text"
        id="mfa-code"
        name="code"
        inputmode="numeric"
        pattern="[0-9]{6}"
        maxlength="6"
        autocomplete="one-time-code"
        required
      >
    </div>
    <button type="submit" class="secondary">Verify TOTP Code</button>
  </form>
</section>`)
}
