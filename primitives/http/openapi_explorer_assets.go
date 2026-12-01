package rawhttp

import (
	"fmt"
	"html"
)

func renderExplorerHTML(title, assetBase, specURL, csrfHeader, csrfCookie string) string {
	cssHref := "./explorer.css"
	jsSrc := "./explorer.js"
	if assetBase != "" {
		cssHref = assetBase + "/explorer.css"
		jsSrc = assetBase + "/explorer.js"
	}
	escTitle := html.EscapeString(title)
	escSpec := html.EscapeString(specURL)
	escCSS := html.EscapeString(cssHref)
	escJS := html.EscapeString(jsSrc)
	escCSRFHdr := html.EscapeString(csrfHeader)
	escCSRFCookie := html.EscapeString(csrfCookie)

	return fmt.Sprintf(`<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <meta name="rawgo-openapi-url" content="%s">
  <meta name="rawgo-csrf-header" content="%s">
  <meta name="rawgo-csrf-cookie" content="%s">
  <title>%s</title>
  <link rel="stylesheet" href="%s">
  <script type="module" src="%s"></script>
</head>
<body>
  <header class="topbar">
    <div class="topbar-brand">
      <span class="badge-oas">OpenAPI 3.1</span>
      <h1 id="api-title">%s</h1>
      <span id="api-version" class="badge-version"></span>
    </div>
    <div class="topbar-controls">
      <label class="auth-field">
        <span>Bearer Token</span>
        <input id="bearer-input" type="password" autocomplete="off" placeholder="Optional JWT / API token">
      </label>
      <a id="raw-spec-link" class="btn-secondary" href="%s" target="_blank" rel="noopener">Raw JSON</a>
    </div>
  </header>

  <div class="workspace">
    <aside class="sidebar" aria-label="API Operations">
      <div class="search-box">
        <input id="filter-input" type="search" placeholder="Filter routes, methods, tags..." aria-label="Filter operations">
      </div>
      <nav id="op-list" class="op-list"></nav>
    </aside>

    <main id="op-detail" class="detail-pane" aria-live="polite">
      <div class="empty-state">Select an operation from the sidebar to inspect its contract, generate client snippets, or send a live request.</div>
    </main>
  </div>
</body>
</html>
`, escSpec, escCSRFHdr, escCSRFCookie, escTitle, escCSS, escJS, escTitle, escSpec)
}

const explorerStylesheet = `:root {
  color-scheme: light dark;
  --bg: #f8fafc;
  --surface: #ffffff;
  --surface-muted: #f1f5f9;
  --border: #cbd5e1;
  --text: #0f172a;
  --text-muted: #475569;
  --accent: #2563eb;
  --accent-contrast: #ffffff;
  --get: #0284c7;
  --post: #16a34a;
  --put: #d97706;
  --patch: #7c3aed;
  --delete: #dc2626;
  --font-sans: system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif;
  --font-mono: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
}

@media (prefers-color-scheme: dark) {
  :root {
    --bg: #0b1120;
    --surface: #111827;
    --surface-muted: #1e293b;
    --border: #334155;
    --text: #f8fafc;
    --text-muted: #94a3b8;
    --accent: #3b82f6;
  }
}

* { box-sizing: border-box; }
body {
  margin: 0;
  font-family: var(--font-sans);
  background: var(--bg);
  color: var(--text);
  line-height: 1.5;
}

.topbar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 1rem;
  padding: 0.75rem 1.25rem;
  background: var(--surface);
  border-bottom: 1px solid var(--border);
}

.topbar-brand {
  display: flex;
  align-items: center;
  gap: 0.65rem;
}

.topbar-brand h1 {
  font-size: 1.05rem;
  margin: 0;
  font-weight: 600;
}

.badge-oas, .badge-version {
  font-family: var(--font-mono);
  font-size: 0.75rem;
  padding: 0.15rem 0.45rem;
  border-radius: 0.35rem;
  background: var(--surface-muted);
  border: 1px solid var(--border);
}

.topbar-controls {
  display: flex;
  align-items: center;
  gap: 0.75rem;
}

.auth-field {
  display: flex;
  align-items: center;
  gap: 0.4rem;
  font-size: 0.82rem;
  color: var(--text-muted);
}

input, textarea, select {
  font-family: inherit;
  font-size: 0.875rem;
  padding: 0.4rem 0.6rem;
  border-radius: 0.375rem;
  border: 1px solid var(--border);
  background: var(--bg);
  color: var(--text);
}

textarea {
  font-family: var(--font-mono);
  width: 100%;
  min-height: 8rem;
  resize: vertical;
}

.workspace {
  display: grid;
  grid-template-columns: 20rem 1fr;
  min-height: calc(100vh - 3.5rem);
}

@media (max-width: 860px) {
  .workspace { grid-template-columns: 1fr; }
}

.sidebar {
  border-right: 1px solid var(--border);
  background: var(--surface);
  display: flex;
  flex-direction: column;
}

.search-box {
  padding: 0.75rem;
  border-bottom: 1px solid var(--border);
}

.search-box input { width: 100%; }

.op-list {
  padding: 0.5rem;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
  gap: 0.25rem;
}

.op-item {
  display: flex;
  align-items: center;
  gap: 0.5rem;
  width: 100%;
  text-align: left;
  padding: 0.5rem 0.6rem;
  border: 1px solid transparent;
  border-radius: 0.375rem;
  background: transparent;
  color: var(--text);
  cursor: pointer;
}

.op-item:hover, .op-item.active {
  background: var(--surface-muted);
  border-color: var(--border);
}

.method-pill {
  font-family: var(--font-mono);
  font-size: 0.7rem;
  font-weight: 700;
  text-transform: uppercase;
  padding: 0.12rem 0.4rem;
  border-radius: 0.25rem;
  color: #fff;
  min-width: 3.4rem;
  text-align: center;
}

.method-get { background: var(--get); }
.method-post { background: var(--post); }
.method-put { background: var(--put); }
.method-patch { background: var(--patch); }
.method-delete { background: var(--delete); }

.op-path {
  font-family: var(--font-mono);
  font-size: 0.8rem;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.detail-pane {
  padding: 1.5rem;
  max-width: 68rem;
}

.card {
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: 0.5rem;
  padding: 1.1rem;
  margin-bottom: 1rem;
}

.card h2, .card h3 {
  margin-top: 0;
  margin-bottom: 0.6rem;
}

.param-grid {
  display: grid;
  grid-template-columns: 11rem 6rem 1fr;
  gap: 0.5rem 0.75rem;
  align-items: center;
  margin-bottom: 0.75rem;
}

.btn-primary, .btn-secondary {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  padding: 0.45rem 0.9rem;
  border-radius: 0.375rem;
  font-size: 0.85rem;
  font-weight: 600;
  text-decoration: none;
  cursor: pointer;
  border: 1px solid var(--border);
}

.btn-primary {
  background: var(--accent);
  color: var(--accent-contrast);
  border-color: var(--accent);
}

.btn-secondary {
  background: var(--surface-muted);
  color: var(--text);
}

.code-block {
  font-family: var(--font-mono);
  font-size: 0.8rem;
  background: var(--surface-muted);
  border: 1px solid var(--border);
  border-radius: 0.375rem;
  padding: 0.75rem;
  overflow-x: auto;
  white-space: pre-wrap;
}

.snippet-tabs {
  display: flex;
  gap: 0.4rem;
  margin-bottom: 0.5rem;
}

.problem-list {
  margin: 0.5rem 0 0;
  padding-left: 1.2rem;
  color: var(--delete);
  font-family: var(--font-mono);
  font-size: 0.82rem;
}

.empty-state {
  color: var(--text-muted);
  padding: 2rem;
}
`

const explorerScriptESM = `const meta = (name) => document.querySelector('meta[name="' + name + '"]')?.getAttribute("content") ?? "";
const specUrl = meta("rawgo-openapi-url") || "./openapi.json";
const csrfHeader = meta("rawgo-csrf-header") || "X-CSRF-Token";
const csrfCookie = meta("rawgo-csrf-cookie") || "csrf_token";

function readCookie(name) {
  const parts = document.cookie ? document.cookie.split("; ") : [];
  for (const part of parts) {
    const idx = part.indexOf("=");
    if (idx > 0 && part.slice(0, idx) === name) {
      return decodeURIComponent(part.slice(idx + 1));
    }
  }
  return "";
}

function resolveRef(schema, doc) {
  if (!schema || !schema.$ref) return schema;
  const prefix = "#/components/schemas/";
  if (schema.$ref.startsWith(prefix)) {
    return doc?.components?.schemas?.[schema.$ref.slice(prefix.length)] ?? schema;
  }
  return schema;
}

function sampleFromSchema(schema, doc, depth = 0) {
  if (!schema || depth > 5) return {};
  const s = resolveRef(schema, doc);
  if (s.example !== undefined) return s.example;
  if (s.default !== undefined) return s.default;
  if (Array.isArray(s.enum) && s.enum.length > 0) return s.enum[0];
  const t = Array.isArray(s.type) ? s.type.find((x) => x !== "null") : s.type;
  if (t === "string") {
    if (s.format === "uuid") return "00000000-0000-4000-8000-000000000001";
    if (s.format === "email") return "dev@example.com";
    if (s.format === "date-time") return "2026-01-01T00:00:00Z";
    return "example";
  }
  if (t === "integer" || t === "number") return s.minimum ?? 1;
  if (t === "boolean") return true;
  if (t === "array") return [sampleFromSchema(s.items, doc, depth + 1)];
  if (t === "object" || s.properties) {
    const out = {};
    for (const [k, prop] of Object.entries(s.properties ?? {})) {
      out[k] = sampleFromSchema(prop, doc, depth + 1);
    }
    return out;
  }
  return {};
}

function el(tag, className, text) {
  const node = document.createElement(tag);
  if (className) node.className = className;
  if (text !== undefined) node.textContent = text;
  return node;
}

async function boot() {
  const listEl = document.getElementById("op-list");
  const detailEl = document.getElementById("op-detail");
  const filterEl = document.getElementById("filter-input");
  const bearerEl = document.getElementById("bearer-input");

  let doc;
  try {
    const res = await fetch(specUrl, { headers: { Accept: "application/json" } });
    doc = await res.json();
  } catch (err) {
    detailEl.textContent = "Failed to load OpenAPI 3.1 document: " + String(err);
    return;
  }

  if (doc?.info?.title) document.getElementById("api-title").textContent = doc.info.title;
  if (doc?.info?.version) document.getElementById("api-version").textContent = "v" + doc.info.version;

  const operations = [];
  for (const [path, methods] of Object.entries(doc.paths ?? {})) {
    for (const [method, op] of Object.entries(methods ?? {})) {
      operations.push({ method: method.toUpperCase(), path, op });
    }
  }

  let activeIdx = operations.length > 0 ? 0 : -1;

  function renderSidebar(filterText = "") {
    listEl.replaceChildren();
    const q = filterText.trim().toLowerCase();
    operations.forEach((entry, idx) => {
      const hay = (entry.method + " " + entry.path + " " + (entry.op.summary ?? "") + " " + (entry.op.tags ?? []).join(" ")).toLowerCase();
      if (q && !hay.includes(q)) return;
      const btn = el("button", "op-item" + (idx === activeIdx ? " active" : ""));
      btn.type = "button";
      const pill = el("span", "method-pill method-" + entry.method.toLowerCase(), entry.method);
      const pathSpan = el("span", "op-path", entry.path);
      btn.append(pill, pathSpan);
      btn.addEventListener("click", () => {
        activeIdx = idx;
        renderSidebar(filterEl.value);
        renderDetail(operations[idx]);
      });
      listEl.appendChild(btn);
    });
  }

  function renderDetail(entry) {
    detailEl.replaceChildren();
    if (!entry) return;

    const headerCard = el("section", "card");
    const titleRow = el("h2", "", entry.method + " " + entry.path);
    headerCard.appendChild(titleRow);
    if (entry.op.summary) headerCard.appendChild(el("p", "", entry.op.summary));
    if (entry.op.description) headerCard.appendChild(el("p", "", entry.op.description));
    detailEl.appendChild(headerCard);

    const formCard = el("section", "card");
    formCard.appendChild(el("h3", "", "Try Request"));
    const paramInputs = new Map();

    for (const p of entry.op.parameters ?? []) {
      const row = el("div", "param-grid");
      const label = el("label", "", p.name + (p.required ? " *" : ""));
      const locBadge = el("span", "badge-version", p.in);
      const input = el("input");
      input.type = "text";
      input.placeholder = p.description || (p.schema?.format ?? p.schema?.type ?? "");
      if (p.schema?.default !== undefined) input.value = String(p.schema.default);
      paramInputs.set(p, input);
      row.append(label, locBadge, input);
      formCard.appendChild(row);
    }

    let bodyArea = null;
    const jsonMedia = entry.op.requestBody?.content?.["application/json"];
    if (jsonMedia?.schema) {
      formCard.appendChild(el("h3", "", "JSON Request Body"));
      bodyArea = el("textarea");
      bodyArea.value = JSON.stringify(sampleFromSchema(jsonMedia.schema, doc), null, 2);
      formCard.appendChild(bodyArea);
    }

    const sendBtn = el("button", "btn-primary", "Send Request");
    sendBtn.type = "button";
    formCard.appendChild(sendBtn);
    detailEl.appendChild(formCard);

    // Code Snippets Card
    const snippetCard = el("section", "card");
    snippetCard.appendChild(el("h3", "", "Code Snippets"));
    const tabs = el("div", "snippet-tabs");
    const snippetPre = el("pre", "code-block");
    let snippetMode = "curl";

    function buildTargetURL() {
      let targetPath = entry.path;
      const qs = new URLSearchParams();
      for (const [p, inp] of paramInputs.entries()) {
        const val = inp.value.trim();
        if (p.in === "path") {
          targetPath = targetPath.replace("{" + p.name + "}", encodeURIComponent(val || ":" + p.name));
        } else if (p.in === "query" && val !== "") {
          qs.set(p.name, val);
        }
      }
      const qStr = qs.toString();
      return targetPath + (qStr ? "?" + qStr : "");
    }

    function updateSnippet() {
      const relUrl = buildTargetURL();
      const fullUrl = window.location.origin + relUrl;
      const bodyStr = bodyArea ? bodyArea.value : "";
      if (snippetMode === "curl") {
        let cmd = "curl -i -X " + entry.method + " " + JSON.stringify(fullUrl);
        cmd += ' \\\n  -H "Accept: application/json, application/problem+json"';
        if (bodyArea) cmd += ' \\\n  -H "Content-Type: application/json" \\\n  --data-raw ' + JSON.stringify(bodyStr);
        snippetPre.textContent = cmd;
      } else if (snippetMode === "esm") {
        snippetPre.textContent =
          "const res = await fetch(" + JSON.stringify(relUrl) + ", {\n" +
          "  method: " + JSON.stringify(entry.method) + ",\n" +
          "  headers: { Accept: \"application/json\"" + (bodyArea ? ", \"Content-Type\": \"application/json\"" : "") + " }" +
          (bodyArea ? ",\n  body: JSON.stringify(" + bodyStr + ")\n" : "\n") +
          "});\nconst data = await res.json();";
      } else {
        snippetPre.textContent =
          "req, err := http.NewRequestWithContext(ctx, " + JSON.stringify(entry.method) + ", " + JSON.stringify(fullUrl) + ", " +
          (bodyArea ? "strings.NewReader(" + JSON.stringify(bodyStr) + ")" : "nil") + ")\n" +
          "req.Header.Set(\"Accept\", \"application/json\")";
      }
    }

    for (const [mode, label] of [["curl", "cURL"], ["esm", "Vanilla ESM"], ["go", "Go net/http"]]) {
      const b = el("button", "btn-secondary", label);
      b.type = "button";
      b.addEventListener("click", () => {
        snippetMode = mode;
        updateSnippet();
      });
      tabs.appendChild(b);
    }
    snippetCard.append(tabs, snippetPre);
    detailEl.appendChild(snippetCard);
    updateSnippet();

    // Live Response Card
    const respCard = el("section", "card");
    respCard.appendChild(el("h3", "", "Live Response"));
    const respStatus = el("p", "", "No request sent yet.");
    const problemList = el("ul", "problem-list");
    const respPre = el("pre", "code-block", "");
    respCard.append(respStatus, problemList, respPre);
    detailEl.appendChild(respCard);

    sendBtn.addEventListener("click", async () => {
      updateSnippet();
      problemList.replaceChildren();
      const url = buildTargetURL();
      const headers = { Accept: "application/json, application/problem+json" };
      for (const [p, inp] of paramInputs.entries()) {
        if (p.in === "header" && inp.value.trim() !== "") headers[p.name] = inp.value.trim();
      }
      const bearer = bearerEl.value.trim();
      if (bearer) headers["Authorization"] = "Bearer " + bearer;
      const csrf = readCookie(csrfCookie);
      if (csrf && entry.method !== "GET" && entry.method !== "HEAD") headers[csrfHeader] = csrf;

      const init = { method: entry.method, headers };
      if (bodyArea && entry.method !== "GET" && entry.method !== "HEAD") {
        headers["Content-Type"] = "application/json";
        init.body = bodyArea.value;
      }

      const t0 = performance.now();
      try {
        const res = await fetch(url, init);
        const elapsed = (performance.now() - t0).toFixed(1);
        respStatus.textContent = "HTTP " + res.status + " " + res.statusText + " (" + elapsed + " ms)";
        const rawText = await res.text();
        try {
          const parsed = JSON.parse(rawText);
          respPre.textContent = JSON.stringify(parsed, null, 2);
          if (parsed?.errors && typeof parsed.errors === "object") {
            for (const [field, msgs] of Object.entries(parsed.errors)) {
              for (const m of Array.isArray(msgs) ? msgs : [msgs]) {
                problemList.appendChild(el("li", "", field + ": " + String(m)));
              }
            }
          }
        } catch {
          respPre.textContent = rawText;
        }
      } catch (err) {
        respStatus.textContent = "Network Error";
        respPre.textContent = String(err);
      }
    });
  }

  filterEl.addEventListener("input", () => renderSidebar(filterEl.value));
  renderSidebar("");
  if (activeIdx >= 0) renderDetail(operations[activeIdx]);
}

boot();
`
