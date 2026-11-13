package main

import (
	"fmt"
	"html"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/js"
)

type Task struct {
	ID       int    `json:"id"`
	Title    string `json:"title"`
	Owner    string `json:"owner"`
	Priority string `json:"priority"`
}

type ShowcaseServer struct {
	mu     sync.Mutex
	nextID int
	tasks  []Task
}

func NewShowcaseServer() *ShowcaseServer {
	return &ShowcaseServer{
		nextID: 3,
		tasks: []Task{
			{ID: 1, Title: "Audit CSP script-src hashes", Owner: "ada@example.com", Priority: "high"},
			{ID: 2, Title: "Verify ARIA live announcements", Owner: "grace@example.com", Priority: "normal"},
		},
	}
}

func (s *ShowcaseServer) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/_js/", js.NewAssetHandler("/_js"))
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/tasks", s.handleCreateTask)
	mux.HandleFunc("/tasks/partial", s.handlePartialFilter)
	mux.HandleFunc("/tasks/reload", s.handleReload)
	return mux
}

func (s *ShowcaseServer) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	s.mu.Lock()
	count := len(s.tasks)
	tasksCopy := make([]Task, len(s.tasks))
	copy(tasksCopy, s.tasks)
	s.mu.Unlock()

	importMap, cspHash, err := js.ImportMapHTML("/_js", "")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	stateScript, err := js.StateScriptHTML("workspace-state", map[string]any{
		"totalCount": count,
		"filter":     "all",
		"detailsOpen": false,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	var listBuf strings.Builder
	for _, t := range tasksCopy {
		listBuf.WriteString(renderTaskHTML(t))
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = fmt.Fprintf(w, `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <meta name="csrf-token" content="showcase-csrf-token">
  <meta name="csp-importmap-hash" content="%s">
  <title>rawgo-js Standalone Showcase</title>
  %s
  <style>
    :root { color-scheme: light dark; font-family: system-ui, sans-serif; }
    body { max-width: 52rem; margin: 2rem auto; padding: 0 1rem; line-height: 1.5; }
    .panel { border: 1px solid #8884; border-radius: 8px; padding: 1.25rem; margin-bottom: 1.25rem; }
    .rg-field-error { color: #c92a2a; font-size: 0.9rem; margin-top: 0.25rem; }
    [aria-invalid="true"] { outline: 2px solid #c92a2a; }
    .active-tab { font-weight: 700; text-decoration: underline; }
  </style>
</head>
<body>
  <main id="workspace-root" class="panel">
    %s
    <h1>Incident &amp; Task Triage (<span id="task-counter" data-rg-text="totalCount">%d</span>)</h1>

    <div role="toolbar" aria-label="Task Filter">
      <button id="btn-inc" type="button" data-rg-on:click="totalCount++">Increment Counter</button>
      <button id="btn-toggle" type="button" data-rg-on:click="detailsOpen = !detailsOpen" data-rg-bind:aria-expanded="detailsOpen">Toggle Details</button>
      <a id="nav-high" href="/tasks/partial?priority=high" data-rg-link data-rg-target="#task-list">Show High Priority Only</a>
      <a id="nav-all" href="/tasks/partial?priority=all" data-rg-link data-rg-target="#task-list">Show All</a>
    </div>

    <p id="details-banner" data-rg-show="detailsOpen">Scoped reactive state is active with zero third-party dependencies.</p>

    <section class="panel" aria-labelledby="form-heading">
      <h2 id="form-heading">Create Task</h2>
      <form id="create-task-form" action="/tasks" method="POST" data-rg-form data-rg-target="#task-list" data-rg-swap="prepend" data-rg-reset>
        <div data-rg-form-summary hidden></div>
        <div>
          <label for="title-input">Task Title</label>
          <input id="title-input" name="title" type="text">
          <div data-rg-error-for="title" hidden></div>
        </div>
        <div>
          <label for="owner-input">Owner Email</label>
          <input id="owner-input" name="owner" type="text">
          <div data-rg-error-for="owner" hidden></div>
        </div>
        <div>
          <label for="priority-input">Priority</label>
          <select id="priority-input" name="priority">
            <option value="normal">Normal</option>
            <option value="high">High</option>
          </select>
        </div>
        <button id="create-submit" type="submit">Add Task</button>
      </form>
    </section>

    <section id="task-list" aria-live="polite">
      %s
    </section>
  </main>

  <script type="module">
    import { mount } from 'rawgo-js';
    window.__workspaceHandle = mount(document.getElementById('workspace-root'));
  </script>
</body>
</html>`, html.EscapeString(cspHash), string(importMap), string(stateScript), count, listBuf.String())
}

func renderTaskHTML(t Task) string {
	return fmt.Sprintf(
		`<article class="task-item" data-task-id="%d"><h3 data-rg-autofocus>%s</h3><p>Owner: %s | Priority: <strong>%s</strong></p></article>`,
		t.ID,
		html.EscapeString(t.Title),
		html.EscapeString(t.Owner),
		html.EscapeString(t.Priority),
	)
}

func (s *ShowcaseServer) handleCreateTask(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form body", http.StatusBadRequest)
		return
	}
	title := strings.TrimSpace(r.FormValue("title"))
	owner := strings.TrimSpace(r.FormValue("owner"))
	priority := strings.TrimSpace(r.FormValue("priority"))
	if priority == "" {
		priority = "normal"
	}

	fieldErrors := make(map[string][]string)
	if len(title) < 4 {
		fieldErrors["title"] = []string{"Task title must be at least 4 characters."}
	}
	if !strings.Contains(owner, "@") {
		fieldErrors["owner"] = []string{"Provide a valid owner email containing '@'."}
	}
	if len(fieldErrors) > 0 {
		_ = js.WriteValidationErrors(w, http.StatusUnprocessableEntity, "Unable to create task: fix highlighted fields.", fieldErrors)
		return
	}

	s.mu.Lock()
	task := Task{
		ID:       s.nextID,
		Title:    title,
		Owner:    owner,
		Priority: priority,
	}
	s.nextID++
	s.tasks = append([]Task{task}, s.tasks...)
	s.mu.Unlock()

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(renderTaskHTML(task)))
}

func (s *ShowcaseServer) handlePartialFilter(w http.ResponseWriter, r *http.Request) {
	priority := strings.TrimSpace(r.URL.Query().Get("priority"))
	s.mu.Lock()
	tasksCopy := make([]Task, len(s.tasks))
	copy(tasksCopy, s.tasks)
	s.mu.Unlock()

	var buf strings.Builder
	buf.WriteString(fmt.Sprintf(`<title>Tasks (%s) — rawgo-js</title>`, html.EscapeString(priority)))
	for _, t := range tasksCopy {
		if priority == "" || priority == "all" || t.Priority == priority {
			buf.WriteString(renderTaskHTML(t))
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(buf.String()))
}

func (s *ShowcaseServer) handleReload(w http.ResponseWriter, r *http.Request) {
	js.TriggerFullPageReload(w, "/?reloaded=1")
	w.WriteHeader(http.StatusConflict)
}

func main() {
	addr := ":8092"
	if envAddr := os.Getenv("PORT"); envAddr != "" {
		addr = ":" + envAddr
	}
	srv := NewShowcaseServer()
	log.Printf("rawgo-js standalone showcase listening on %s", addr)
	log.Fatal(http.ListenAndServe(addr, srv.Handler()))
}
