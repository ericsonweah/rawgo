package opsboard

import (
	"github.com/ericsonweah/rawgo/primitives/view"
)

func registerTemplates(eng *view.Engine) error {
	// Register reusable Blade components (<x-stat-card>, <x-flash-banner>)
	eng.RegisterComponent("stat-card", `
@props(['label' => '', 'signal' => '', 'statId' => '', 'danger' => false])
<div class="raw-card" style="margin:0;">
  <div>{{ $label }}</div>
  <strong @style(['font-size:1.75rem' => true, 'color:var(--raw-danger)' => $danger]) data-rn-signal="{{ $signal }}" id="{{ $statId }}">{{ $slot }}</strong>
</div>`)

	eng.RegisterComponent("flash-banner", `
@props(['kind' => 'info'])
<div @class(['flash-banner', $kind]) role="status" aria-live="polite">{{ $slot }}</div>`)

	eng.RegisterPartial("live/ops-triage", `
<section class="raw-card" style="border-inline-start: 4px solid var(--raw-primary);" raw:init="incrementPulse(1)">
  <div style="display:flex; flex-wrap:wrap; justify-content:space-between; align-items:center; gap:0.75rem; margin-block-end:0.75rem;">
    <div>
      <h2 style="margin:0;">RawGo Live Triage Console (<span id="live-triage-matching-count">{{ $matchingCount }}</span> matching)</h2>
      <div class="hint" id="live-triage-last-action">
        Status: {{ $lastAction }} · Pulse: <strong id="live-triage-pulse-count">{{ $pulseCount }}</strong>
        · Active Filter Signal: <strong id="live-entangled-severity" @entangle('severityFilter')>{{ $severityFilter }}</strong>
        <span id="live-loading-badge" raw:loading hidden style="margin-inline-start:0.5rem;">Syncing...</span>
        <span id="live-dirty-badge" raw:dirty hidden style="margin-inline-start:0.5rem;">(Unsaved note)</span>
      </div>
    </div>
    <div style="display:flex; flex-wrap:wrap; gap:0.5rem; align-items:center;">
      <button type="button" id="live-btn-pulse" class="secondary" raw:click="incrementPulse(1)" raw:loading.attr="disabled">Send Live Pulse (+1)</button>
      <button type="button" id="live-btn-diag" class="secondary" raw:click="runDiagnostics">Run Diagnostics</button>
      <button type="button" id="live-btn-filter-all" @class(['secondary' => $severityFilter != 'all']) raw:click="filterSeverity('all')">All</button>
      <button type="button" id="live-btn-filter-critical" @class(['secondary' => $severityFilter != 'critical']) raw:click="filterSeverity('critical')">Critical Only</button>
      <button type="button" id="live-btn-toggle-resolved" class="secondary" raw:click="$toggle('showResolved')">
        @if($showResolved)
          Hide Resolved
        @else
          Show Resolved
        @endif
      </button>
    </div>
  </div>
  <form raw:submit="submitQuickNote" style="display:flex; flex-wrap:wrap; gap:0.5rem; align-items:flex-start; margin-block-end:0.75rem;">
    <div style="flex:1; min-inline-size:200px;">
      <input type="text" id="live-quick-title-input" name="quickTitle" raw:model="quickTitle" raw:keydown.escape="$set('quickTitle', '')" value="{{ $quickTitle }}" placeholder="Add live triage note (min 3 chars)..." {{ ariaInvalid('quickTitle') }}>
      @error('quickTitle')
        <small id="live-quick-title-error" class="field-error">{{ $message }}</small>
      @enderror
    </div>
    <button type="submit" id="live-quick-note-submit" class="secondary">Post Live Note</button>
  </form>
  <pre id="live-triage-diag-output" raw:stream="triage-diag-stream" raw:ignore style="margin:0 0 0.5rem 0; font-size:0.8rem;"></pre>
  <ul id="live-triage-list" style="margin:0; padding-inline-start:1.25rem;">
    @forelse($incidents as $item)
      <li raw:key="{{ $item.id }}" data-key="{{ $item.id }}" style="margin-block:0.35rem;">
        <strong>{{ $item.title }}</strong> [{{ $item.severity }}] — <span class="live-status-badge">{{ $item.status }}</span>
        <button type="button" class="secondary" style="padding:0.15rem 0.5rem; font-size:0.8rem; margin-inline-start:0.5rem;" raw:click="toggleIncidentStatus('{{ $item.id }}')">Toggle Status</button>
      </li>
    @empty
      <li>No matching incidents for filter <strong>{{ $severityFilter }}</strong>.</li>
    @endforelse
  </ul>
</section>`)

	eng.SetLayout(`<!DOCTYPE html>
<html lang="en" @sdspa>
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>@yield('title', $Title)</title>
  <link rel="stylesheet" href="{{ asset('rawgo.css') }}">
  <link rel="stylesheet" href="/api/editor/assets/rawgo-editor.css">
  {!! rawgoFrontendImportMap('/_frontend') !!}
  @stack('head')
</head>
<body>
  <header class="raw-nav">
    @persist('global-brand')
      <div id="opsboard-brand-shell">
        <strong>RawGo OpsBoard</strong>
        @if($User)
          <span style="margin-inline-start:1rem;">Signed in as <strong>{{ $User->Username }}</strong> ({{ $User->Email }})</span>
        @endif
      </div>
    @endpersist
    <nav style="display:flex; gap:0.75rem; align-items:center;">
      @if($User)
        <a href="/dashboard" id="nav-link-dashboard" class="raw-btn secondary" @navigate('hover')>Dashboard</a>
        <a href="/incidents/new" id="nav-link-new-incident" class="raw-btn" @navigate('hover')>Report Incident</a>
        <a href="/metrics?format=prometheus" class="raw-btn secondary" data-raw-navigate="false">OpenMetrics</a>
        <button type="button" class="raw-btn secondary" data-raw-dialog-open="#quick-help-dialog">SLA Guide</button>
        <form method="POST" action="/logout" style="margin:0;" data-raw-navigate="false">
          @csrf
          <button type="submit" class="raw-btn secondary">Sign Out</button>
        </form>
      @endif
    </nav>
  </header>

  <main class="raw-container" @spaOutlet>
    @foreach($Flashes as $flash)
      <x-flash-banner :kind="$flash->Kind">{{ $flash->Message }}</x-flash-banner>
    @endforeach
    @yield('content')
  </main>

  <dialog id="quick-help-dialog" closedby="any" aria-labelledby="sla-dialog-title">
    <form method="dialog">
      <h2 id="sla-dialog-title">OpsBoard SLA Response Guide</h2>
      <p>Critical and High severity incidents are automatically assigned to <strong>priority-1</strong> SLA and trigger immediate multi-channel notifications.</p>
      <button type="submit">Close Guide</button>
    </form>
  </dialog>

  <script src="{{ asset('rawgo.js') }}" defer></script>
  <script src="/api/editor/assets/rawgo-editor.js" defer></script>
  <script type="module" src="{{ asset('rawgo-reactive.js') }}"></script>
  <script type="module" src="{{ asset('opsboard-isomorphic.js') }}"></script>
  @stack('scripts')
</body>
</html>`)

	if err := eng.RegisterPage("auth/login", `
@extends('layouts.app')
@section('content')
<section class="raw-card" style="max-inline-size: 460px; margin-inline: auto;">
  <h1>Sign In to OpsBoard</h1>
  <form method="POST" action="/login">
    @csrf
    <div class="field">
      <label for="email">Work Email Address</label>
      <span id="email-hint" class="hint">Format: alice@ops.rawgo.local</span>
      <input
        type="email"
        id="email"
        name="email"
        value="{{ old('email', '') }}"
        autocomplete="username webauthn"
        spellcheck="false"
        enterkeyhint="next"
        required
        aria-describedby="email-hint"
        {{ ariaInvalid('email') }}
      >
      <div id="email-error" @class(['error-msg', 'server-error' => hasError('email')])>
        <span aria-hidden="true">❌</span>
        @error('email')
          {{ $message }}
        @else
          Please enter a valid email address.
        @enderror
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
          {{ ariaInvalid('password') }}
        >
        <button type="button" class="secondary" data-raw-toggle-password="#password" aria-pressed="false">Show password</button>
      </div>
      <div id="password-error" @class(['error-msg', 'server-error' => hasError('password')])>
        <span aria-hidden="true">❌</span>
        @error('password')
          {{ $message }}
        @else
          Password is required.
        @enderror
      </div>
    </div>

    <button type="submit">Sign In</button>
  </form>
  <div id="opsboard-passkey-sso-actions" style="margin-block-start:1rem; padding-block-start:0.75rem; border-block-start:1px solid var(--raw-border, #cbd5e1); display:flex; flex-wrap:wrap; gap:0.5rem;">
    <button type="button" id="btn-passkey-login" class="secondary" hidden>Sign in with a passkey</button>
    <a href="/api/auth/oauth/github/start?return_to=/dashboard" class="raw-btn secondary" data-raw-navigate="false">Continue with GitHub</a>
    <a href="/api/auth/oauth/google/start?return_to=/dashboard" class="raw-btn secondary" data-raw-navigate="false">Continue with Google</a>
  </div>
</section>
@endsection`); err != nil {
		return err
	}

	if err := eng.RegisterPage("incidents/new", `
@extends('layouts.app')
@section('content')
<section class="raw-card">
  <h1>Report Operational Incident</h1>
  <form method="POST" action="/incidents">
    @csrf
    <div class="field">
      <label for="title">Incident Title</label>
      <span id="title-hint" class="hint">4–120 characters describing the operational impact.</span>
      <input
        type="text"
        id="title"
        name="title"
        value="{{ old('title', '') }}"
        minlength="4"
        maxlength="120"
        required
        aria-describedby="title-hint"
        {{ ariaInvalid('title') }}
      >
      <div @class(['error-msg', 'server-error' => hasError('title')])>
        <span aria-hidden="true">❌</span>
        @error('title')
          {{ $message }}
        @else
          Incident Title must be between 4 and 120 characters.
        @enderror
      </div>
    </div>

    <fieldset class="field" style="border:1px solid var(--raw-border); border-radius:0.375rem; padding:1rem;">
      <legend style="font-weight:600; padding-inline:0.4rem;">Severity Level</legend>
      <div style="display:flex; flex-wrap:wrap; gap:1.25rem; margin-block-start:0.25rem;">
        <label><input type="radio" name="severity" value="low" @checked(old('severity', '') == 'low') required> Low</label>
        <label><input type="radio" name="severity" value="medium" @checked(old('severity', 'medium') == 'medium') required> Medium</label>
        <label><input type="radio" name="severity" value="high" @checked(old('severity', '') == 'high') required> High</label>
        <label><input type="radio" name="severity" value="critical" @checked(old('severity', '') == 'critical') required> Critical</label>
      </div>
      @error('severity')
        <div class="error-msg server-error"><span aria-hidden="true">❌</span> {{ $message }}</div>
      @enderror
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
        {{ ariaInvalid('summary') }}
      >{{ old('summary', '') }}</textarea>
      <div @class(['error-msg', 'server-error' => hasError('summary')])>
        <span aria-hidden="true">❌</span>
        @error('summary')
          {{ $message }}
        @else
          Summary must be at least 6 characters.
        @enderror
      </div>
    </div>

    <button type="submit">Create Incident</button>
  </form>
</section>
@endsection`); err != nil {
		return err
	}

	eng.RegisterPartial("partials/incident-preview-card", `<article class="incident-preview-card" data-preview-severity="{{ $severity }}" data-preview-status="{{ $status }}">
  <header style="display:flex; justify-content:space-between; align-items:center; gap:0.75rem; margin-block-end:0.5rem;">
    <strong data-preview-title>{{ $title }}</strong>
    @if($severity == 'critical')
      <span class="preview-badge critical" data-preview-tier>Tier-1 Immediate Pager</span>
    @else
      <span class="preview-badge standard" data-preview-tier>Standard Triage Queue</span>
    @endif
  </header>
  <p data-preview-summary style="margin:0 0 0.5rem 0;">{{ $summary }}</p>
  <footer class="hint" style="margin:0;">
    Severity: <span data-preview-severity-label>{{ $severity }}</span> | Status: <span data-preview-status-label>{{ $status }}</span> | Authorized Owner: <span data-preview-owner>{{ $ownerEmail }}</span>
  </footer>
</article>`)

	if err := eng.RegisterPage("incidents/edit", `
@extends('layouts.app')
@section('content')
<section class="raw-card">
  <h1>Edit Operational Incident</h1>
  <p class="hint">Updating record <code>{{ $Data.ID }}</code> owned by <strong>{{ $Data.OwnerEmail }}</strong>.</p>
  <form method="POST" action="{{ route('incidents.update', 'id', $Data.ID) }}" data-rawgo-edit-form="true" novalidate>
    @csrf
    @method('PUT')
    <div class="field">
      <label for="title">Incident Title</label>
      <span id="title-hint" class="hint">4–120 characters describing the operational impact.</span>
      <input
        type="text"
        id="title"
        name="title"
        value="{{ old('title', $Data.Title) }}"
        minlength="4"
        maxlength="120"
        required
        aria-describedby="title-hint title-error"
        {{ ariaInvalid('title') }}
      >
      <div id="title-error" @class(['error-msg', 'server-error' => hasError('title')])>
        <span aria-hidden="true">❌</span>
        @error('title')
          {{ $message }}
        @else
          Incident Title must be between 4 and 120 characters.
        @enderror
      </div>
    </div>

    <fieldset class="field" aria-describedby="severity-hint severity-error" style="border:1px solid var(--raw-border); border-radius:0.375rem; padding:1rem;">
      <legend style="font-weight:600; padding-inline:0.4rem;">Severity Level</legend>
      <span id="severity-hint" class="hint">Select the operational impact tier (critical pages Tier-1 on-call immediately).</span>
      <div style="display:flex; flex-wrap:wrap; gap:1.25rem; margin-block-start:0.25rem;">
        <label><input type="radio" name="severity" value="low" @checked(old('severity', $Data.Severity) == 'low') required> Low</label>
        <label><input type="radio" name="severity" value="medium" @checked(old('severity', $Data.Severity) == 'medium') required> Medium</label>
        <label><input type="radio" name="severity" value="high" @checked(old('severity', $Data.Severity) == 'high') required> High</label>
        <label><input type="radio" name="severity" value="critical" @checked(old('severity', $Data.Severity) == 'critical') required> Critical</label>
      </div>
      <div id="severity-error" @class(['error-msg', 'server-error' => hasError('severity')])>
        <span aria-hidden="true">❌</span>
        @error('severity')
          {{ $message }}
        @else
          Severity must be one of: low, medium, high, critical.
        @enderror
      </div>
    </fieldset>

    <div class="field">
      <label for="status">Operational Status</label>
      <span id="status-hint" class="hint">Lifecycle state for incident response tracking.</span>
      <select
        id="status"
        name="status"
        required
        aria-describedby="status-hint status-error"
        {{ ariaInvalid('status') }}
      >
        <option value="open" @selected(old('status', $Data.Status) == 'open')>Open</option>
        <option value="investigating" @selected(old('status', $Data.Status) == 'investigating')>Investigating</option>
        <option value="resolved" @selected(old('status', $Data.Status) == 'resolved')>Resolved</option>
      </select>
      <div id="status-error" @class(['error-msg', 'server-error' => hasError('status')])>
        <span aria-hidden="true">❌</span>
        @error('status')
          {{ $message }}
        @else
          Status must be one of: open, investigating, resolved.
        @enderror
      </div>
    </div>

    <div class="field">
      <label for="summary">Impact &amp; Diagnostic Summary</label>
      <span id="summary-hint" class="hint">At least 6 characters detailing affected systems and customer impact.</span>
      <textarea
        id="summary"
        name="summary"
        rows="4"
        minlength="6"
        maxlength="2000"
        required
        aria-describedby="summary-hint summary-error"
        {{ ariaInvalid('summary') }}
      >{{ old('summary', $Data.Summary) }}</textarea>
      <div id="summary-error" @class(['error-msg', 'server-error' => hasError('summary')])>
        <span aria-hidden="true">❌</span>
        @error('summary')
          {{ $message }}
        @else
          Summary must be at least 6 characters.
        @enderror
      </div>
    </div>

    <div class="field">
      <label for="audit_token">Security Audit Passphrase (Optional)</label>
      <span id="audit-token-hint" class="hint">Sensitive verification secret; never repopulated into HTML if validation fails.</span>
      <input
        type="password"
        id="audit_token"
        name="audit_token"
        value=""
        autocomplete="off"
        aria-describedby="audit-token-hint"
      >
    </div>

    <div style="display:flex; gap:0.75rem; align-items:center;">
      <button type="submit" id="save-incident-btn">Save Incident Changes</button>
      <a href="/dashboard" class="raw-btn secondary">Cancel</a>
    </div>
  </form>
</section>

<section class="raw-card" aria-labelledby="live-preview-heading">
  <h2 id="live-preview-heading" style="margin-block-start:0;">Shared Blade-Like View Preview (<code>partials/incident-preview-card</code>)</h2>
  <p class="hint">Rendered on the server by <code>primitives/view</code> and enhanced in the browser by <code>&#64;rawgo/reactive</code> using the exact same Blade template source.</p>
  <div id="incident-live-preview-region" data-rawgo-shared-view="partials/incident-preview-card" aria-live="polite">
    @include('partials/incident-preview-card', ['title' => old('title', $Data.Title), 'summary' => old('summary', $Data.Summary), 'severity' => old('severity', $Data.Severity), 'status' => old('status', $Data.Status), 'ownerEmail' => $Data.OwnerEmail])
  </div>
  <script id="shared-incident-preview-template" type="text/x-rawgo-blade">{!! $Data.PreviewTemplateSource !!}</script>
  <script id="shared-incident-preview-state" type="application/json">{!! $Data.PreviewStateJSON !!}</script>
  {!! $Data.PreviewArtifactScript !!}
</section>
@endsection`); err != nil {
		return err
	}

	return eng.RegisterPage("dashboard/index", `
@extends('layouts.app')
@section('content')
<div id="opsboard-uv-root" data-rawgo-view-root="uv-opsboard-dashboard" data-rn-view-root="uv-opsboard-dashboard">
@reactiveState($Data.ReactiveState, $Data.ReactiveSignals)
<div style="display:grid; grid-template-columns: repeat(auto-fit, minmax(220px, 1fr)); gap:1rem; margin-block-end:1.25rem;" data-rn-hydrate="opsboard-stats">
  <x-stat-card label="Total Incidents" signal="totalIncidents" statId="stat-total-incidents">{{ $Data.Stats.TotalIncidents }}</x-stat-card>
  <x-stat-card label="Critical Incidents" signal="criticalIncidents" statId="stat-critical-incidents" :danger="true">{{ $Data.Stats.CriticalIncidents }}</x-stat-card>
  <x-stat-card label="Generated Digest Exports" signal="totalExports" statId="stat-total-exports">{{ $Data.Stats.TotalExports }}</x-stat-card>
  <div class="raw-card" style="margin:0;" data-raw-sse="/events/stream?topic=incidents">
    <div>Live Realtime Feed (<span data-raw-sse-status>Ready</span>)</div>
    <ul data-raw-sse-list style="margin:0.5rem 0 0 0; padding-inline-start:1.25rem; font-size:0.875rem;"></ul>
  </div>
</div>

<section class="raw-card" data-rn-directives>
  <div style="display:flex; flex-wrap:wrap; justify-content:space-between; align-items:center; gap:1rem; margin-block-end:1rem;">
    <h2 style="margin:0;">Active Incidents (<span id="incident-visible-count">{{ count($Data.Incidents) }}</span>) <span id="opsboard-uv-badge" class="hint" data-uv-verified="false" style="font-size:0.8rem; margin-inline-start:0.5rem;">Universal View SSR Baseline</span></h2>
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
        @forelse($Data.Incidents as $inc)
          <tr data-rn-incident-row data-rn-filter-text="{{ $inc.title }} {{ $inc.severity }} {{ $inc.status }} {{ $inc.sla_tier }}">
            <th scope="row">{{ $inc.title }} <div class="hint">{{ $inc.summary }}</div></th>
            <td><strong>{{ $inc.severity }}</strong></td>
            <td>{{ $inc.status }}</td>
            <td>{{ $inc.sla_tier }}</td>
            <td>
              <a href="{{ route('incidents.edit', 'id', $inc.id) }}" class="raw-btn secondary" style="margin-inline-end:0.5rem;">Edit <span class="sr-only">{{ $inc.title }}</span></a>
              <form method="POST" action="/incidents/{{ $inc.id }}" style="display:inline;">
                @csrf
                @method('PATCH')
                <input type="hidden" name="status" value="resolved">
                <button type="submit" class="secondary">Mark Resolved</button>
              </form>
            </td>
          </tr>
        @empty
          <tr>
            <th scope="row" colspan="5">No incidents recorded yet.</th>
          </tr>
        @endforelse
      </tbody>
    </table>
  </div>
</section>

@live('ops-live-triage', ['id' => 'ops-live-triage-console'])

<section class="raw-card" id="opsboard-isomorphic-postmortem-section">
  <h2>Incident Postmortem Studio, Live Control Plane v5 &amp; Universal Event Fabric</h2>
  <script id="opsboard-incident-validation-schema" type="application/json">{!! $Data.IncidentSchemaJSON !!}</script>
  <div style="margin-block-end:1rem;">
    {!! $Data.LiveControlPlaneRoot !!}
  </div>
  <div class="field">
    <label for="opsboard-postmortem-editor">Collaborative Incident Postmortem Runbook (<code>&lt;raw-editor&gt;</code>)</label>
    <textarea id="opsboard-postmortem-editor" data-rawgo-editor="true" data-mode="markdown" data-language="markdown" data-document-id="opsboard-postmortem"># OpsBoard Incident Postmortem</textarea>
  </div>
  <div style="margin-block-start:1rem;">
    {!! $Data.RunbookCodeBlock !!}
  </div>
  <pre id="opsboard-isomorphic-status" style="margin-block-start:0.75rem; font-size:0.8rem;">SSR_BASELINE</pre>
</section>

<section class="raw-card">
  <h2>Your Notification Inbox</h2>
  <ul>
    @forelse($Data.Notifications as $notif)
      <li>
        <strong>{{ $notif.Title }}</strong> — {{ $notif.Body }}
        @if($notif.Read)
          <span>(Read)</span>
        @else
          <form method="POST" action="/notifications/{{ $notif.ID }}/read" style="display:inline;">
            @csrf
            <button type="submit" class="secondary">Mark Read</button>
          </form>
        @endif
      </li>
    @empty
      <li>No notifications in your inbox.</li>
    @endforelse
  </ul>
</section>

<section class="raw-card">
  <h2>Enterprise TOTP Multi-Factor Security (RFC 6238)</h2>
  <p class="hint">Verify a 6-digit TOTP authenticator code with automatic replay protection.</p>
  <form method="POST" action="/mfa/verify" style="max-inline-size:360px;">
    @csrf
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
</section>
{!! $Data.UniversalViewScripts !!}
</div>
@endsection`)
}
